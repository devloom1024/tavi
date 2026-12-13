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
	ClasspathWorker = "__java_classpath"
	classpathDirEnv = "_TAVI_JAVA_CLASSPATH_MODULE"
	classpathOutEnv = "_TAVI_JAVA_CLASSPATH_OUTPUT"
)

// Ask Maven for the same runtime classpath it would use to launch Java.
// The worker runs once per reactor module and only the selected module exports.
func MavenBuildCommand(ctx context.Context, cfg maven.Config, module string) (*exec.Cmd, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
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
	return maven.BuildCommandContext(ctx, cfg, []string{
		"--batch-mode", "--no-transfer-progress", "--projects", selector, "--also-make",
		"-Dexec.executable=" + executable,
		"-Dexec.args=" + ClasspathWorker + " %classpath",
		"-Dexec.classpathScope=runtime",
		"compile", "org.codehaus.mojo:exec-maven-plugin:3.5.0:exec@tavi-runtime-classpath",
	})
}

func MavenClasspath(command *exec.Cmd, module string, diagnostics io.Writer) (string, error) {
	dir, err := os.MkdirTemp("", "tavi-java-classpath-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	output := filepath.Join(dir, "classpath")
	command.Env = append(command.Environ(),
		classpathDirEnv+"="+filepath.Join(command.Dir, module),
		classpathOutEnv+"="+output,
	)
	command.Stdout, command.Stderr = diagnostics, diagnostics
	if err := process.Exec(command); err != nil {
		return "", err
	}
	data, err := os.ReadFile(output)
	if err != nil {
		return "", i18n.Errorf("Maven did not export a runtime classpath for module %q: %w", module, err)
	}
	if len(data) == 0 {
		return "", i18n.Errorf("Maven returned an empty runtime classpath for module %q", module)
	}
	return string(data), nil
}

func ExportMavenClasspath(args []string) error {
	module, output := os.Getenv(classpathDirEnv), os.Getenv(classpathOutEnv)
	if module == "" || output == "" || len(args) != 1 {
		return i18n.Errorf("invalid Maven classpath worker invocation")
	}
	current, err := os.Stat(".")
	if err != nil {
		return err
	}
	target, err := os.Stat(module)
	if err != nil {
		return err
	}
	if !os.SameFile(current, target) {
		return nil
	}
	if strings.TrimSpace(args[0]) == "" {
		return i18n.Errorf("Maven returned an empty runtime classpath for module %q", module)
	}
	return os.WriteFile(output, []byte(args[0]), 0600)
}
