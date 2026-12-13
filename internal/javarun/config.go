package javarun

import (
	"github.com/BurntSushi/toml"

	"tavi/internal/config"
	"tavi/internal/i18n"
)

const ConfigFile = "config.run.toml"

type runConfig struct {
	Kind          Kind              `toml:"type"`
	LegacyDefault string            `toml:"default"`
	Targets       map[string]Target `toml:"targets"`
	Java          *javaConfig       `toml:"java"`
	HasJava       bool              `toml:"-"`
	Cmd           CommandConfig     `toml:"cmd"`
	Defaults      struct {
		Java string `toml:"java"`
		Cmd  string `toml:"cmd"`
	} `toml:"defaults"`
}

func loadRunConfig(dir, home string) (runConfig, string, error) {
	var file runConfig
	path, base, err := config.FindProject(dir, home, ConfigFile)
	if err != nil || path == "" {
		return file, dir, err
	}
	metadata, err := toml.DecodeFile(path, &file)
	if err != nil {
		return file, base, i18n.Errorf("read run configuration %q: %w", path, err)
	}
	if keys := metadata.Undecoded(); len(keys) > 0 {
		return file, base, i18n.Errorf("unknown field %s in run configuration %q", keys[0], path)
	}
	legacy := metadata.IsDefined("type") || metadata.IsDefined("targets") || metadata.IsDefined("default")
	file.HasJava = legacy || metadata.IsDefined("java") || metadata.IsDefined("defaults", "java")
	if (file.Java != nil && legacy) || (metadata.IsDefined("default") && metadata.IsDefined("defaults", "java")) {
		return file, base, i18n.Errorf("conflicting Java configuration in %q", path)
	}
	return file, base, nil
}
