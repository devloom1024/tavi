package editor

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"tavi/internal/i18n"
)

// JetBrains' native launcher needs the product descriptor beside its install.
// A leftover executable is launchable by Windows but cannot start the IDE.
func validateInstallation(name, path string) error {
	if name != "idea" {
		return nil
	}
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	root := filepath.Dir(filepath.Dir(canonical))
	descriptor := filepath.Join(root, "product-info.json")
	invalid := func() error {
		return i18n.Errorf("IntelliJ IDEA installation is incomplete near %q; choose bin/idea64.exe from a complete installation with product-info.json", path)
	}
	file, err := os.Open(descriptor)
	if err != nil {
		return invalid()
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 1024*1024+1))
	if err != nil || len(data) > 1024*1024 {
		return invalid()
	}
	var product struct {
		Name   string `json:"name"`
		Launch []struct {
			OS                string `json:"os"`
			LauncherPath      string `json:"launcherPath"`
			VMOptionsFilePath string `json:"vmOptionsFilePath"`
		} `json:"launch"`
	}
	if json.Unmarshal(data, &product) != nil || !strings.HasPrefix(product.Name, "IntelliJ IDEA") {
		return invalid()
	}
	for _, launch := range product.Launch {
		if launch.OS != "Windows" || launch.LauncherPath == "" {
			continue
		}
		launcher := filepath.Join(root, filepath.FromSlash(launch.LauncherPath))
		if filepath.IsAbs(filepath.FromSlash(launch.LauncherPath)) {
			continue
		}
		if !strings.EqualFold(filepath.Dir(launcher), filepath.Dir(canonical)) {
			continue
		}
		if info, err := os.Stat(launcher); err != nil || !info.Mode().IsRegular() {
			continue
		}
		if launch.VMOptionsFilePath != "" {
			if filepath.IsAbs(filepath.FromSlash(launch.VMOptionsFilePath)) {
				continue
			}
			options := filepath.Join(root, filepath.FromSlash(launch.VMOptionsFilePath))
			relative, err := filepath.Rel(root, options)
			if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
				continue
			}
			if info, err := os.Stat(options); err != nil || !info.Mode().IsRegular() {
				continue
			}
		}
		return nil
	}
	return invalid()
}

func lockSettings(file *os.File) error {
	return windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &windows.Overlapped{})
}

func registeredInstalls(name string) []string {
	const appPaths = `Software\Microsoft\Windows\CurrentVersion\App Paths`
	const uninstall = `Software\Microsoft\Windows\CurrentVersion\Uninstall`
	executables := []string{"Code.exe"}
	displayName := "Microsoft Visual Studio Code"
	binDir := ""
	if name == "idea" {
		executables = []string{"idea64.exe", "idea.exe"}
		displayName = "IntelliJ IDEA"
		binDir = "bin"
	}
	var candidates []string
	for _, root := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		for _, view := range []uint32{registry.WOW64_64KEY, registry.WOW64_32KEY} {
			for _, executable := range executables {
				if path := registryValue(root, appPaths+`\`+executable, "", view); filepath.IsAbs(path) {
					candidates = append(candidates, path)
				}
			}
			key, err := registry.OpenKey(root, uninstall, registry.ENUMERATE_SUB_KEYS|view)
			if err != nil {
				continue
			}
			candidates = append(candidates, uninstallLaunchers(key, displayName, binDir, executables)...)
			key.Close()
		}
	}
	return candidates
}

func uninstallLaunchers(key registry.Key, displayName, binDir string, executables []string) []string {
	entries, err := key.ReadSubKeyNames(-1)
	if err != nil {
		return nil
	}
	var candidates []string
	for _, entry := range entries {
		label := registryValue(key, entry, "DisplayName", 0)
		if label != displayName && !strings.HasPrefix(label, displayName+" ") {
			continue
		}
		location := registryValue(key, entry, "InstallLocation", 0)
		if !filepath.IsAbs(location) {
			continue
		}
		for _, executable := range executables {
			candidates = append(candidates, filepath.Join(location, binDir, executable))
		}
	}
	return candidates
}

func registryValue(root registry.Key, subkey, entry string, view uint32) string {
	key, err := registry.OpenKey(root, subkey, registry.QUERY_VALUE|view)
	if err != nil {
		return ""
	}
	defer key.Close()
	value, kind, err := key.GetStringValue(entry)
	if err != nil {
		return ""
	}
	if kind == registry.EXPAND_SZ {
		value, err = registry.ExpandString(value)
		if err != nil {
			return ""
		}
	}
	return strings.Trim(strings.TrimSpace(value), `"`)
}
