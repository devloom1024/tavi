package config

import (
	"os"
	"path/filepath"
	"runtime"

	"tavi/internal/i18n"
)

const (
	MavenFile     = "config.mvn.toml"
	MCPFile       = "config.mcp.json"
	OpenFile      = "config.open.toml"
	ToolchainFile = "config.toolchain.toml"
)

func Path(dir, name string) string {
	return filepath.Join(dir, ".tavi", "configs", name)
}

// UserPath is the destination for new user settings.
func UserPath(dir, name string) string {
	base := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(base) {
		if !filepath.IsAbs(dir) {
			return ""
		}
		base = filepath.Join(dir, ".config")
	}
	return filepath.Join(base, "tavi", name)
}

// UserStatePath is the destination for user-scoped persistent state.
// Tavi applies the XDG state directory convention on every platform.
func UserStatePath(dir, name string) string {
	base := os.Getenv("XDG_STATE_HOME")
	if !filepath.IsAbs(base) {
		if !filepath.IsAbs(dir) {
			return ""
		}
		base = filepath.Join(dir, ".local", "state")
	}
	return filepath.Join(base, "tavi", name)
}

// UserConfig selects the user settings file or the first system default.
func UserConfig(dir, name string) (string, error) {
	primary := UserPath(dir, name)
	if primary != "" {
		if exists, err := Exists(primary); exists || err != nil {
			return primary, err
		}
	}
	systemDirs := os.Getenv("XDG_CONFIG_DIRS")
	if systemDirs == "" && runtime.GOOS != "windows" {
		systemDirs = "/etc/xdg"
	}
	for _, base := range filepath.SplitList(systemDirs) {
		if filepath.IsAbs(base) {
			candidate := filepath.Join(base, "tavi", name)
			if exists, err := Exists(candidate); exists || err != nil {
				return candidate, err
			}
		}
	}
	return primary, nil
}

// MavenPaths locates execution settings at each scope.
func MavenPaths(dir, home string) (globalPath, projectPath, projectBase string, err error) {
	globalPath, err = UserConfig(home, MavenFile)
	if err != nil {
		return
	}
	projectPath, projectBase, err = MavenProjectPath(dir, home)
	return
}

func MavenProjectPath(dir, home string) (projectPath, projectBase string, err error) {
	projectPath, projectBase, err = FindProject(dir, home, MavenFile)
	if err != nil || projectPath != "" {
		return
	}
	if !IsHome(dir, home) {
		projectPath = ProjectPath(dir)
	}
	return
}

func GlobalPath(home string) string {
	return UserPath(home, MavenFile)
}

func ProjectPath(dir string) string {
	return Path(dir, MavenFile)
}

func Exists(path string) (bool, error) {
	_, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, i18n.Errorf("检查配置 %q: %w", path, err)
	}
	return true, nil
}

func GitRoot(dir string) string {
	for p := dir; ; p = filepath.Dir(p) {
		if _, err := os.Stat(filepath.Join(p, ".git")); err == nil {
			return p
		}
		if filepath.Dir(p) == p {
			return ""
		}
	}
}

func IsHome(dir, home string) bool {
	relative, err := filepath.Rel(home, dir)
	return home != "" && err == nil && relative == "."
}

// FindProject searches the Git work tree or, outside Git, the nearest
// directory marked by .tavi/configs. The home configuration is user-scoped.
func FindProject(dir, home, name string) (path, base string, err error) {
	root := GitRoot(dir)
	for p := dir; ; p = filepath.Dir(p) {
		if IsHome(p, home) {
			break
		}
		candidate := Path(p, name)
		if exists, err := Exists(candidate); exists || err != nil {
			return candidate, p, err
		}
		if root == "" {
			info, err := os.Stat(filepath.Dir(candidate))
			if err == nil && info.IsDir() {
				break
			}
			if err != nil && !os.IsNotExist(err) {
				return "", "", err
			}
		}
		if p == root || filepath.Dir(p) == p {
			break
		}
	}
	return "", "", nil
}
