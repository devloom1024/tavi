package javarun

import (
	"path/filepath"
	"strings"

	"tavi/internal/i18n"
)

type CommandTarget struct {
	Command string            `toml:"command"`
	Args    []string          `toml:"args"`
	WorkDir string            `toml:"workdir"`
	Env     map[string]string `toml:"env"`
}

type CommandConfig struct {
	Root    string                   `toml:"-"`
	Default string                   `toml:"-"`
	Targets map[string]CommandTarget `toml:"targets"`
}

func LoadCommands(dir, home string) (CommandConfig, error) {
	file, root, err := loadRunConfig(dir, home)
	commands := file.Cmd
	commands.Root, commands.Default = root, file.Defaults.Cmd
	if err != nil {
		return commands, err
	}
	if commands.Default != "" {
		if _, ok := commands.Targets[commands.Default]; !ok {
			return commands, i18n.Errorf("default command target %q is not configured", commands.Default)
		}
	}
	return commands, nil
}

func (t CommandTarget) Validate() error {
	if strings.TrimSpace(t.Command) == "" || strings.ContainsRune(t.Command, 0) {
		return i18n.Errorf("a command target requires an executable name or path")
	}
	if t.WorkDir != "" && !filepath.IsLocal(t.WorkDir) {
		return i18n.Errorf("command working directory must be relative to the run configuration: %q", t.WorkDir)
	}
	for name, value := range t.Env {
		if strings.TrimSpace(name) == "" || strings.ContainsAny(name, "=\x00\r\n") || strings.ContainsRune(value, 0) {
			return i18n.Errorf("invalid environment entry for %q", name)
		}
	}
	return nil
}
