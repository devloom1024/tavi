package config

import (
	"os"
	"path/filepath"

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

// MavenPaths selects execution settings and the legacy toolchain fallback.
func MavenPaths(dir, home string) (globalPath, projectPath, projectBase string, err error) {
	globalPath, err = FirstExisting(GlobalPath(home), LegacyGlobalPath(home))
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
	projectPath = LegacyProjectPath(dir)
	if !IsHome(dir, home) {
		projectPath, err = FirstExisting(ProjectPath(dir), projectPath)
	}
	return
}

func GlobalPath(home string) string {
	return Path(home, MavenFile)
}

func ProjectPath(dir string) string {
	return Path(dir, MavenFile)
}

func LegacyGlobalPath(home string) string {
	return filepath.Join(home, ".tavi", "config.toml")
}

func LegacyProjectPath(dir string) string {
	return filepath.Join(dir, ".tavi.toml")
}

// FirstExisting selects the primary file, then the legacy file. If both are
// absent it returns the primary path for display or creation.
func FirstExisting(primary, legacy string) (string, error) {
	for _, path := range []string{primary, legacy} {
		if exists, err := Exists(path); exists || err != nil {
			return path, err
		}
	}
	return primary, nil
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
