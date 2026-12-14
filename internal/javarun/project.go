package javarun

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"tavi/internal/config"
	"tavi/internal/i18n"
)

type Kind string

const (
	Source Kind = "source"
	Maven  Kind = "maven"
)

type Target struct {
	Name       string      `toml:"-"`
	File       string      `toml:"file"`
	ProjectDir string      `toml:"project_dir"`
	Module     string      `toml:"module"`
	Main       string      `toml:"main"`
	Args       []string    `toml:"args"`
	JVMArgs    []string    `toml:"jvm_args"`
	WorkDir    string      `toml:"workdir"`
	Shorten    ShortenMode `toml:"shorten"`
}

type Project struct {
	Root    string
	Kind    Kind
	Default string
	Targets map[string]Target
}

type javaConfig struct {
	Kind    Kind              `toml:"type"`
	Targets map[string]Target `toml:"targets"`
}

func LoadProject(dir, home string) (Project, error) {
	file, base, err := loadRunConfig(dir, home)
	if err != nil {
		return Project{}, err
	}
	project := Project{Root: base, Kind: Source}
	if !file.HasJava {
		root, err := findMavenRoot(dir, config.GitRoot(dir))
		if root != "" {
			project.Root, project.Kind = root, Maven
		}
		return project, err
	}

	project.Kind, project.Default, project.Targets = file.Kind, file.LegacyDefault, file.Targets
	if file.Java != nil {
		project.Kind, project.Targets = file.Java.Kind, file.Java.Targets
	}
	if file.Defaults.Java != "" {
		project.Default = file.Defaults.Java
	}
	if project.Kind == "" {
		project.Kind = Source
		if _, err := os.Stat(filepath.Join(base, "pom.xml")); err == nil {
			project.Kind = Maven
		} else if !errors.Is(err, os.ErrNotExist) {
			return project, err
		}
		for _, target := range project.Targets {
			if target.ProjectDir != "" {
				project.Kind = Maven
				break
			}
		}
	}
	for _, target := range project.ConfiguredTargets() {
		if err := target.validate(project.Kind); err != nil {
			return project, i18n.Errorf("invalid Java target %q: %w", target.Name, err)
		}
	}
	switch project.Kind {
	case Source:
	case Maven:
		for _, dir := range project.MavenDirs() {
			if err := requirePOM(filepath.Join(base, dir)); err != nil {
				return project, err
			}
		}
	default:
		return project, i18n.Errorf("unsupported Java project type %q", project.Kind)
	}
	if project.Default != "" {
		if _, ok := project.Targets[project.Default]; !ok {
			return project, i18n.Errorf("default Java target %q is not configured", project.Default)
		}
	}
	return project, nil
}

func requirePOM(dir string) error {
	path := filepath.Join(dir, "pom.xml")
	info, err := os.Stat(path)
	if err != nil {
		return i18n.Errorf("Maven project at %q requires pom.xml: %w", dir, err)
	}
	if !info.Mode().IsRegular() {
		return i18n.Errorf("Maven POM is not a regular file: %q", path)
	}
	return nil
}

func (p Project) MavenDirs() []string {
	if len(p.Targets) == 0 {
		return []string{"."}
	}
	dirs := make(map[string]struct{})
	for _, target := range p.Targets {
		dirs[filepath.Clean(target.ProjectDir)] = struct{}{}
	}
	return slices.Sorted(maps.Keys(dirs))
}

func (p Project) ConfiguredTarget(name string) (Target, bool) {
	target, ok := p.Targets[name]
	target.Name = name
	if p.Kind == Maven {
		target.Module = filepath.Clean(target.Module)
		if target.ProjectDir != "" {
			target.ProjectDir = filepath.Clean(target.ProjectDir)
		}
	}
	return target, ok
}

func (p Project) ConfiguredTargets() []Target {
	targets := make([]Target, 0, len(p.Targets))
	for _, name := range slices.Sorted(maps.Keys(p.Targets)) {
		target, _ := p.ConfiguredTarget(name)
		targets = append(targets, target)
	}
	return targets
}

func (t Target) validate(kind Kind) error {
	if strings.TrimSpace(t.Name) == "" {
		return i18n.Errorf("Java target name is empty")
	}
	if !ValidShortenMode(t.Shorten, kind) {
		return i18n.Errorf("unsupported Java command-line shorten mode %q", t.Shorten)
	}
	if kind == Source {
		if filepath.Ext(t.File) != ".java" || t.ProjectDir != "" || t.Module != "" || t.Main != "" {
			return i18n.Errorf("a source target requires file ending in .java")
		}
		return nil
	}
	if t.File != "" || !ValidMainClass(t.Main) {
		return i18n.Errorf("a Maven target requires a valid main class")
	}
	if !filepath.IsLocal(t.Module) {
		return i18n.Errorf("Maven module must be a path relative to the project root: %q", t.Module)
	}
	if t.ProjectDir != "" && !filepath.IsLocal(t.ProjectDir) {
		return i18n.Errorf("Maven project directory must be relative to the run configuration: %q", t.ProjectDir)
	}
	return nil
}

func ValidMainClass(main string) bool {
	return main != "" && !strings.HasPrefix(main, "-") && !strings.HasPrefix(main, "@") &&
		!strings.ContainsAny(main, " /\\\t\r\n\x00")
}

func (t Target) DisplayEntry() string {
	if t.File != "" {
		return t.File
	}
	return t.Main
}
