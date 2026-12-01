package logging

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/BurntSushi/toml"
	"tavi/internal/config"
)

const ConfigFile = "config.log.toml"

type Config struct {
	Enabled       bool   `toml:"enabled" json:"enabled"`
	Level         string `toml:"level" json:"level"`
	Format        string `toml:"format" json:"format"`
	Directory     string `toml:"directory" json:"directory"`
	RetentionDays int    `toml:"retention_days" json:"retentionDays"`
	MaxFileSizeMB int    `toml:"max_file_size_mb" json:"maxFileSizeMB"`
	MaxFiles      int    `toml:"max_files" json:"maxFiles"`
}

type Source string

const (
	SourceDefault Source = "default"
	SourceFile    Source = "file"
	SourceEnv     Source = "environment"
)

type LoadedConfig struct {
	Config Config
	Path   string
	Source Source
}

func DefaultConfig() Config {
	return Config{Enabled: true, Level: "info", Format: "jsonl", RetentionDays: 7, MaxFileSizeMB: 10, MaxFiles: 7}
}

func ConfigPath(home string) string {
	path, _ := config.UserConfig(home, ConfigFile)
	return path
}
func UserConfigPath(home string) string { return config.UserPath(home, ConfigFile) }

func Load(home string) (LoadedConfig, error) {
	path := ConfigPath(home)
	loaded := LoadedConfig{Config: DefaultConfig(), Path: path, Source: SourceDefault}
	if path == "" {
		return loaded, errors.New("user configuration directory is unavailable")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			applyEnv(&loaded.Config)
			if hasEnv() {
				loaded.Source = SourceEnv
			}
			if err := Validate(loaded.Config); err != nil {
				return loaded, err
			}
			return loaded, nil
		}
		return loaded, err
	}
	if _, err := toml.Decode(string(data), &loaded.Config); err != nil {
		return loaded, fmt.Errorf("invalid logging configuration: %w", err)
	}
	loaded.Source = SourceFile
	applyEnv(&loaded.Config)
	if hasEnv() {
		loaded.Source = SourceEnv
	}
	if err := Validate(loaded.Config); err != nil {
		return loaded, err
	}
	return loaded, nil
}

// LoadPersistent reads only the user configuration for editing. Temporary
// environment overrides must not be written back by logs config set.
func LoadPersistent(home string) (LoadedConfig, error) {
	path := ConfigPath(home)
	loaded := LoadedConfig{Config: DefaultConfig(), Path: path, Source: SourceDefault}
	if path == "" {
		return loaded, errors.New("user configuration directory is unavailable")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return loaded, nil
		}
		return loaded, err
	}
	if _, err := toml.Decode(string(data), &loaded.Config); err != nil {
		return loaded, fmt.Errorf("invalid logging configuration: %w", err)
	}
	loaded.Source = SourceFile
	if err := Validate(loaded.Config); err != nil {
		return loaded, err
	}
	return loaded, nil
}

func Validate(c Config) error {
	switch c.Level {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("invalid log level %q", c.Level)
	}
	if c.Format != "jsonl" {
		return fmt.Errorf("unsupported log format %q", c.Format)
	}
	if c.RetentionDays < 1 {
		return errors.New("retention_days must be positive")
	}
	if c.MaxFileSizeMB < 1 {
		return errors.New("max_file_size_mb must be positive")
	}
	if c.MaxFiles < 1 {
		return errors.New("max_files must be positive")
	}
	return nil
}

func Save(home string, c Config) error {
	if err := Validate(c); err != nil {
		return err
	}
	path := UserConfigPath(home)
	if path == "" {
		return errors.New("user configuration directory is unavailable")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tavi-log-config-")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := toml.NewEncoder(tmp).Encode(c); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func DefaultDirectory(home string) string {
	if v := os.Getenv("TAVI_LOG_DIR"); v != "" {
		return v
	}
	return config.UserStatePath(home, "logs")
}

func applyEnv(c *Config) {
	if v := os.Getenv("TAVI_LOG_LEVEL"); v != "" {
		c.Level = v
	}
	if v := os.Getenv("TAVI_LOG_DIR"); v != "" {
		c.Directory = v
	}
	if v := os.Getenv("TAVI_LOG_ENABLED"); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			c.Enabled = b
		}
	}
}

func hasEnv() bool {
	return os.Getenv("TAVI_LOG_LEVEL") != "" || os.Getenv("TAVI_LOG_DIR") != "" || os.Getenv("TAVI_LOG_ENABLED") != ""
}
