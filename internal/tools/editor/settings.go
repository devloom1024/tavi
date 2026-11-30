package editor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"

	"tavi/internal/config"
	"tavi/internal/i18n"
)

type settings struct {
	VSCode string `toml:"vscode,omitempty"`
	IDEA   string `toml:"idea,omitempty"`
}

func (s *settings) executable(name string) *string {
	if name == "vscode" {
		return &s.VSCode
	}
	return &s.IDEA
}

func readSettings(path string) (settings, error) {
	var cfg settings
	exists, err := config.Exists(path)
	if err != nil || !exists {
		return cfg, err
	}
	if _, err := toml.DecodeFile(path, &cfg); err != nil {
		return settings{}, i18n.Errorf("读取编辑器配置 %q: %w", path, err)
	}
	return cfg, nil
}

func resolveForOpen(ctx context.Context, name, override string, diagnostics io.Writer) (string, error) {
	if override != "" {
		return resolve(name, override)
	}
	path, err := userSettingsPath()
	if err != nil {
		return "", err
	}
	if path == "" {
		return resolve(name, "")
	}
	cfg, err := readSettings(path)
	if err != nil {
		return "", err
	}
	selection, err := resolveSavedLauncher(name, path, *cfg.executable(name))
	if selection.savedErr != nil && diagnostics != nil {
		t := i18n.FromContext(ctx)
		fmt.Fprint(diagnostics, t.Sprintf("Saved %s launcher %q is unavailable; searching again: %v\n", name, selection.saved, t.ErrorText(selection.savedErr)))
	}
	return selection.path, err
}

func userSettingsPath() (string, error) {
	home, _ := os.UserHomeDir()
	return config.UserConfig(home, config.OpenFile)
}

type launcherSelection struct {
	path, source, saved string
	savedErr            error
}

func resolveSavedLauncher(name, configPath, saved string) (launcherSelection, error) {
	selection := launcherSelection{saved: saved}
	if saved != "" {
		if !filepath.IsAbs(saved) {
			return selection, i18n.Errorf("编辑器配置 %q 中的 %s 路径需要是绝对路径: %q", configPath, name, saved)
		}
		selection.path, selection.savedErr = lookupEditorLauncher(name, saved)
		if selection.savedErr == nil {
			selection.source = "saved configuration"
			return selection, nil
		}
	}
	var err error
	selection.path, selection.source, err = resolveLauncher(name, "")
	return selection, err
}

// Save validates an explicit or discovered launcher and updates that editor's setting.
func Save(name, override string) (string, error) {
	name, err := editorName(name)
	if err != nil {
		return "", err
	}
	home, _ := os.UserHomeDir()
	path := config.UserPath(home, config.OpenFile)
	if path == "" {
		return "", i18n.Errorf("configuration directory is unavailable")
	}
	executable, err := resolve(name, override)
	if err != nil {
		return "", err
	}
	if err := updateSettings(home, path, name, executable); err != nil {
		return "", i18n.Errorf("保存编辑器配置 %q: %w", path, err)
	}
	return executable, nil
}

func updateSettings(home, path, name, executable string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := lockSettings(lock); err != nil {
		return i18n.Errorf("无法锁定编辑器配置: %w", err)
	}
	source, err := config.UserConfig(home, config.OpenFile)
	if err != nil {
		return err
	}
	cfg, err := readSettings(source)
	if err != nil {
		return err
	}
	*cfg.executable(name) = executable

	file, err := os.CreateTemp(dir, ".open-*.toml")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	encodeErr := toml.NewEncoder(file).Encode(cfg)
	closeErr := file.Close()
	if err := errors.Join(encodeErr, closeErr); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
