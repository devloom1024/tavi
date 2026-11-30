package maven

import (
	"os"
	"path/filepath"

	"tavi/internal/i18n"
)

func Validate(cfg Config) error {
	if cfg.JavaCmd == "" {
		return i18n.Errorf("java command is empty")
	}
	if _, err := os.Stat(cfg.JavaCmd); err != nil {
		return i18n.Errorf("java executable not found: %s", cfg.JavaCmd)
	}
	if cfg.MavenHome == "" {
		return i18n.Errorf("maven home is empty")
	}
	if info, err := os.Stat(cfg.MavenHome); err != nil || !info.IsDir() {
		return i18n.Errorf("maven home not found: %s", cfg.MavenHome)
	}
	if _, err := os.Stat(filepath.Join(cfg.MavenHome, "bin", "m2.conf")); err != nil {
		return i18n.Errorf("m2.conf not found under maven home: %s", cfg.MavenHome)
	}
	matches, err := filepath.Glob(filepath.Join(cfg.MavenHome, "boot", "plexus-classworlds-*.jar"))
	if err != nil {
		return err
	}
	if len(matches) == 0 {
		return i18n.Errorf("plexus-classworlds jar not found under maven home: %s", cfg.MavenHome)
	}
	if cfg.Settings != "" {
		if _, err := os.Stat(cfg.Settings); err != nil {
			return i18n.Errorf("settings.xml not found: %s", cfg.Settings)
		}
	}
	return nil
}
