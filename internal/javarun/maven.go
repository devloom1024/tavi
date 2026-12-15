package javarun

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"tavi/internal/i18n"
	"tavi/internal/process"
	"tavi/internal/tools/maven"
)

const (
	mavenDependencyPluginGoal = "org.apache.maven.plugins:maven-dependency-plugin:3.8.1:build-classpath@tavi-runtime-classpath"
	mavenOutputFilePrefix     = "-Dmdep.outputFile="
	mavenOutputPlaceholder    = "<classpath file>"
)

// Ask Maven to compile the target module and its reactor dependencies and write
// the runtime dependency classpath directly to a file inside Maven's JVM.
// Avoiding a child-process callback prevents Windows command-line overflow.
func MavenBuildCommand(ctx context.Context, cfg maven.Config, module string) (*exec.Cmd, error) {
	if !filepath.IsLocal(module) {
		return nil, i18n.Errorf("Maven module must be a path relative to the project root: %q", module)
	}
	selector := filepath.ToSlash(module)
	if selector != "." {
		selector = "./" + selector
	}
	if _, err := os.Stat(filepath.Join(cfg.ProjectDir, module, "pom.xml")); err != nil {
		return nil, i18n.Errorf("Maven module %q requires pom.xml: %w", module, err)
	}
	if resolved, err := filepath.EvalSymlinks(cfg.ProjectDir); err == nil {
		cfg.ProjectDir = resolved
	}
	return maven.BuildCommandContext(ctx, cfg, []string{
		"--batch-mode", "--no-transfer-progress", "--projects", selector, "--also-make",
		"-Dmdep.includeScope=runtime",
		mavenOutputFilePrefix + mavenOutputPlaceholder,
		"compile", mavenDependencyPluginGoal,
	})
}

func MavenClasspath(command *exec.Cmd, module string, diagnostics io.Writer) ([]string, error) {
	return MavenClasspathContext(context.Background(), command, module, diagnostics)
}

func MavenClasspathContext(ctx context.Context, command *exec.Cmd, module string, diagnostics io.Writer) ([]string, error) {
	dir, err := os.MkdirTemp("", "tavi-java-classpath-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)

	moduleDir := filepath.Join(command.Dir, module)
	meta, err := readMavenModuleMeta(moduleDir)
	if err != nil {
		return nil, err
	}
	outputArg, outputPath := mavenClasspathOutputPaths(dir, meta)
	setMavenOutputFileArg(command, outputArg)

	command.Stdout, command.Stderr = diagnostics, diagnostics
	if err := process.ExecManaged(ctx, command, process.ExecOptions{}); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(outputPath)
	if err != nil {
		return nil, i18n.Errorf("Maven did not export a runtime classpath for module %q: %w", module, err)
	}
	entries := assembleClasspath(meta.OutputDir, string(data), string(os.PathListSeparator))
	if len(entries) == 0 {
		return nil, i18n.Errorf("Maven returned an empty runtime classpath for module %q", module)
	}
	return entries, nil
}

func mavenClasspathOutputPaths(dir string, meta mavenModuleMeta) (argPath, readPath string) {
	if isSafeMavenCoord(meta.GroupID) && isSafeMavenCoord(meta.ArtifactID) {
		return filepath.Join(dir, "${project.groupId}_${project.artifactId}.cp"),
			filepath.Join(dir, meta.GroupID+"_"+meta.ArtifactID+".cp")
	}
	fallback := filepath.Join(dir, "classpath.txt")
	return fallback, fallback
}

func isSafeMavenCoord(value string) bool {
	if value == "" || value == "." || value == ".." {
		return false
	}
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}

func setMavenOutputFileArg(command *exec.Cmd, outputArg string) {
	replacement := mavenOutputFilePrefix + outputArg
	for i, arg := range command.Args {
		if strings.HasPrefix(arg, mavenOutputFilePrefix) {
			command.Args[i] = replacement
			return
		}
	}
	command.Args = append(command.Args, replacement)
}

func assembleClasspath(outputDir, rawDeps, listSeparator string) []string {
	var entries []string
	seen := make(map[string]bool)
	add := func(entry string) {
		entry = strings.TrimSpace(entry)
		if entry == "" || seen[entry] {
			return
		}
		seen[entry] = true
		entries = append(entries, entry)
	}
	if outputDir != "" {
		if info, err := os.Stat(outputDir); err == nil && info.IsDir() {
			add(outputDir)
		}
	}
	if listSeparator == "" {
		listSeparator = string(os.PathListSeparator)
	}
	for _, entry := range strings.Split(strings.TrimSpace(rawDeps), listSeparator) {
		add(entry)
	}
	return entries
}
