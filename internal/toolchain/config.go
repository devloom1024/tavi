package toolchain

import (
	"fmt"
	"os"
	"strings"

	"github.com/BurntSushi/toml"

	"tavi/internal/config"
	"tavi/internal/i18n"
)

type Project struct {
	JDK   string `toml:"jdk"`
	Maven string `toml:"maven"`
}

type Defaults struct {
	JDK   string `toml:"jdk"`
	Maven string `toml:"maven"`
	// MavenHome is populated only by the legacy configuration adapter.
	MavenHome string `toml:"-"`
}

type Global struct {
	Defaults Defaults          `toml:"defaults"`
	JDKs     map[string]string `toml:"jdks"`
	Mavens   map[string]string `toml:"mavens"`
}

type Context struct {
	Project                 Project
	Global                  Global
	ProjectPath, GlobalPath string
	DetectedJDK             bool
	DetectionPath           string
}

// Loader is independent of Maven execution settings. Legacy readers are used
// only when a toolchain file is absent in that scope.
type Loader struct {
	LoadLegacyGlobal  func(string) (config.GlobalConfig, error)
	LoadLegacyProject func(string) (config.ProjectConfig, error)
	DetectJDK         func(string) string
	DetectJDKSource   func(string) (string, string)
}

func decode(path string, v any) error {
	metadata, err := toml.DecodeFile(path, v)
	if err != nil {
		return i18n.Errorf("读取工具链配置 %q: %w", path, err)
	}
	if keys := metadata.Undecoded(); len(keys) > 0 {
		return i18n.Errorf("工具链配置 %q 含不支持的字段 %s", path, keys[0])
	}
	return nil
}

func (l Loader) LoadGlobal(home string) (Global, string, error) {
	path := config.Path(home, config.ToolchainFile)
	if exists, err := config.Exists(path); err != nil {
		return Global{}, path, err
	} else if exists {
		var g Global
		err := decode(path, &g)
		return g, path, err
	}
	legacy, err := config.FirstExisting(config.GlobalPath(home), config.LegacyGlobalPath(home))
	if err != nil {
		return Global{}, path, err
	}
	read := l.LoadLegacyGlobal
	if read == nil {
		read = config.LoadGlobal
	}
	g, err := read(legacy)
	if config.IsNotExist(err) {
		err = nil
	}
	// Report the new path when no legacy file exists.
	if exists, _ := config.Exists(legacy); exists {
		path = legacy
	}
	return Global{Defaults: Defaults{JDK: g.Defaults.JDK, Maven: g.Defaults.Maven, MavenHome: g.Defaults.MavenHome}, JDKs: g.JDKs, Mavens: g.Mavens}, path, err
}

func (l Loader) Load(dir, home string, env map[string]string) (Context, error) {
	var c Context
	var err error
	c.Global, c.GlobalPath, err = l.LoadGlobal(home)
	if err != nil {
		return c, err
	}
	path, _, err := config.FindProject(dir, home, config.ToolchainFile)
	if err != nil {
		return c, err
	}
	if path != "" {
		c.ProjectPath = path
		if err = decode(path, &c.Project); err != nil {
			return c, err
		}
	} else {
		legacy, _, err := config.MavenProjectPath(dir, home)
		if err != nil {
			return c, err
		}
		read := l.LoadLegacyProject
		if read == nil {
			read = config.LoadProject
		}
		p, err := read(legacy)
		if err != nil && !config.IsNotExist(err) {
			return c, err
		}
		c.Project = Project{JDK: p.JDK, Maven: p.Maven}
		c.ProjectPath = config.Path(dir, config.ToolchainFile)
		if exists, _ := config.Exists(legacy); exists {
			c.ProjectPath = legacy
		}
	}
	if c.Project.JDK == "" && env["TAVI_JDK"] == "" {
		if l.DetectJDK != nil {
			c.Project.JDK = l.DetectJDK(dir)
		} else if l.DetectJDKSource != nil {
			c.Project.JDK, c.DetectionPath = l.DetectJDKSource(dir)
		}
		c.DetectedJDK = c.Project.JDK != ""
	}
	return c, nil
}

func (c Context) Java(env map[string]string) (Java, error) {
	java, err := Resolve(c.Project.JDK, c.Global.Defaults.JDK, c.Global.JDKs, env)
	if c.DetectedJDK && java.Source == "project" {
		java.Source = "detected"
	}
	return java, err
}

// RenderProject and RenderGlobal initialize toolchain files only.
func RenderProject(p Project) string {
	var lines []string
	if p.JDK != "" {
		lines = append(lines, fmt.Sprintf("jdk = %q", p.JDK))
	}
	if p.Maven != "" {
		lines = append(lines, fmt.Sprintf("maven = %q", p.Maven))
	}
	return strings.Join(lines, "\n") + "\n"
}

func RenderGlobal(g Global) (string, error) {
	var b strings.Builder
	if err := toml.NewEncoder(&b).Encode(g); err != nil {
		return "", err
	}
	return b.String(), nil
}

// HasLegacySelection prevents init from masking a still-active configuration.
func HasLegacySelection(path string, global bool) (bool, error) {
	if exists, err := config.Exists(path); err != nil || !exists {
		return false, err
	}
	if global {
		g, err := config.LoadGlobal(path)
		return g.Defaults.JDK != "" || g.Defaults.Maven != "" || g.Defaults.MavenHome != "" || len(g.JDKs) > 0 || len(g.Mavens) > 0, err
	}
	p, err := config.LoadProject(path)
	return p.JDK != "" || p.Maven != "", err
}

// WriteNew never overwrites a toolchain file, even if init races another writer.
func WriteNew(path, content string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(content)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(path)
	}
	return err
}
