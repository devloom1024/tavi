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

// Loader reads toolchain files independently of Maven execution settings.
type Loader struct {
	DetectJDK       func(string) string
	DetectJDKSource func(string) (string, string)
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
	path, err := config.UserConfig(home, config.ToolchainFile)
	if err != nil {
		return Global{}, path, err
	}
	if exists, err := config.Exists(path); err != nil {
		return Global{}, path, err
	} else if exists {
		var g Global
		err := decode(path, &g)
		return g, path, err
	}
	return Global{}, path, nil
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
	} else if !config.IsHome(dir, home) {
		c.ProjectPath = config.Path(dir, config.ToolchainFile)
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
