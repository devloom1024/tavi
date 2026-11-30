package application

import (
	"tavi/internal/config"
	"tavi/internal/toolchain"
	"tavi/internal/util"
)

// Environment loads Maven configuration without resolving or validating its toolchain.
type Environment struct {
	Getwd           func() (string, error)
	HomeDir         func() string
	LoadGlobal      func(string) (config.GlobalConfig, error)
	LoadProject     func(string) (config.ProjectConfig, error)
	LookupEnv       func() map[string]string
	DetectJDK       func(string) string
	DetectJDKSource func(string) (string, string)
}

type Context struct {
	Dir         string
	GlobalPath  string
	ProjectPath string
	Global      config.GlobalConfig
	Project     config.ProjectConfig
	Env         map[string]string
	Toolchain   toolchain.Context
}

func (e Environment) Load() (Context, error) {
	dir, err := e.Getwd()
	if err != nil {
		return Context{}, err
	}
	home := e.HomeDir()
	globalPath, projectPath, projectBase, err := config.MavenPaths(dir, home)
	ctx := Context{Dir: dir, GlobalPath: globalPath, ProjectPath: projectPath}
	if err != nil {
		return ctx, err
	}
	global, err := e.LoadGlobal(globalPath)
	if err != nil {
		return ctx, err
	}
	project, err := e.LoadProject(projectPath)
	if err != nil {
		return ctx, err
	}
	if projectBase != "" {
		project.Settings = util.ResolvePath(project.Settings, projectBase)
		project.LocalRepo = util.ResolvePath(project.LocalRepo, projectBase)
	}
	env := e.LookupEnv()
	loader := toolchain.Loader{
		LoadLegacyGlobal:  func(string) (config.GlobalConfig, error) { return global, nil },
		LoadLegacyProject: func(string) (config.ProjectConfig, error) { return project, nil },
		DetectJDK:         e.DetectJDK,
		DetectJDKSource:   e.DetectJDKSource,
	}
	shared, err := loader.Load(dir, home, env)
	ctx.Toolchain = shared
	if err != nil {
		return ctx, err
	}
	project.JDK, project.Maven = shared.Project.JDK, shared.Project.Maven
	global.Defaults.JDK, global.Defaults.Maven, global.Defaults.MavenHome = shared.Global.Defaults.JDK, shared.Global.Defaults.Maven, shared.Global.Defaults.MavenHome
	global.JDKs, global.Mavens = shared.Global.JDKs, shared.Global.Mavens
	ctx.Global, ctx.Project, ctx.Env = global, project, env
	return ctx, nil
}
