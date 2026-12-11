package javarun

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"

	"tavi/internal/config"
	"tavi/internal/i18n"
)

const ConfigFile = "config.run.toml"

type Kind string

const (
	Source Kind = "source"
	Maven  Kind = "maven"
)

type Target struct {
	Name    string   `toml:"-"`
	File    string   `toml:"file"`
	Module  string   `toml:"module"`
	Main    string   `toml:"main"`
	Args    []string `toml:"args"`
	JVMArgs []string `toml:"jvm_args"`
	WorkDir string   `toml:"workdir"`
}

type Project struct {
	Root    string            `toml:"-"`
	Kind    Kind              `toml:"type"`
	Default string            `toml:"default"`
	Targets map[string]Target `toml:"targets"`
}

func LoadProject(dir, home string) (Project, error) {
	project := Project{Root: dir, Kind: Source}
	configPath, base, err := config.FindProject(dir, home, ConfigFile)
	if err != nil {
		return project, err
	}
	if configPath == "" {
		root, err := findMavenRoot(dir, config.GitRoot(dir))
		if root != "" {
			project.Root, project.Kind = root, Maven
		}
		return project, err
	}

	project.Root = base
	metadata, err := toml.DecodeFile(configPath, &project)
	if err != nil {
		return project, i18n.Errorf("read Java run configuration %q: %w", configPath, err)
	}
	if keys := metadata.Undecoded(); len(keys) > 0 {
		return project, i18n.Errorf("unknown field %s in Java run configuration %q", keys[0], configPath)
	}
	if !metadata.IsDefined("type") {
		_, err := os.Stat(filepath.Join(base, "pom.xml"))
		switch {
		case err == nil:
			project.Kind = Maven
		case !errors.Is(err, os.ErrNotExist):
			return project, err
		}
	}
	switch project.Kind {
	case Source:
	case Maven:
		if _, err := os.Stat(filepath.Join(base, "pom.xml")); err != nil {
			return project, i18n.Errorf("Maven project at %q requires pom.xml: %w", base, err)
		}
	default:
		return project, i18n.Errorf("unsupported Java project type %q", project.Kind)
	}
	for _, target := range project.ConfiguredTargets() {
		if err := target.validate(project.Kind); err != nil {
			return project, i18n.Errorf("invalid Java target %q: %w", target.Name, err)
		}
	}
	if project.Default != "" {
		if _, ok := project.Targets[project.Default]; !ok {
			return project, i18n.Errorf("default Java target %q is not configured", project.Default)
		}
	}
	return project, nil
}

func (p Project) ConfiguredTarget(name string) (Target, bool) {
	target, ok := p.Targets[name]
	target.Name = name
	if p.Kind == Maven {
		target.Module = filepath.Clean(target.Module)
	}
	return target, ok
}

func (p Project) ConfiguredTargets() []Target {
	names := make([]string, 0, len(p.Targets))
	for name := range p.Targets {
		names = append(names, name)
	}
	sort.Strings(names)
	targets := make([]Target, 0, len(names))
	for _, name := range names {
		target, _ := p.ConfiguredTarget(name)
		targets = append(targets, target)
	}
	return targets
}

func (t Target) validate(kind Kind) error {
	if strings.TrimSpace(t.Name) == "" {
		return i18n.Errorf("Java target name is empty")
	}
	if kind == Source {
		if filepath.Ext(t.File) != ".java" || t.Module != "" || t.Main != "" {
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
