package config

import (
	"errors"
	"os"

	"github.com/BurntSushi/toml"

	"tavi/internal/i18n"
)

func LoadGlobal(path string) (GlobalConfig, error) {
	var cfg GlobalConfig
	if _, err := os.Lstat(path); err != nil {
		return GlobalConfig{}, err
	}
	if _, err := toml.DecodeFile(path, &cfg); err != nil {
		return GlobalConfig{}, i18n.Errorf("读取 Maven 配置 %q: %v", path, err)
	}
	if cfg.JDKs == nil {
		cfg.JDKs = map[string]string{}
	}
	if cfg.Mavens == nil {
		cfg.Mavens = map[string]string{}
	}
	return cfg, nil
}

func LoadProject(path string) (ProjectConfig, error) {
	var cfg ProjectConfig
	if _, err := os.Lstat(path); err != nil {
		return ProjectConfig{}, err
	}
	if _, err := toml.DecodeFile(path, &cfg); err != nil {
		return ProjectConfig{}, i18n.Errorf("读取 Maven 配置 %q: %v", path, err)
	}
	return cfg, nil
}

func IsNotExist(err error) bool {
	return errors.Is(err, os.ErrNotExist)
}
