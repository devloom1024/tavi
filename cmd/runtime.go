package cmd

import (
	"tavi/internal/application"
	"tavi/internal/toolchain"
	"tavi/internal/tools/maven"
)

func loadMavenConfig() (application.Context, error) {
	return loadMavenConfigWith(deps.getwd)
}

func loadMavenConfigWith(getwd func() (string, error)) (application.Context, error) {
	environment := application.Environment{
		Getwd: getwd, HomeDir: deps.userHomeDir,
		LoadGlobal: deps.loadGlobal, LoadProject: deps.loadProject,
		LookupEnv: deps.lookupEnv, DetectJDK: deps.detectJDKVersion, DetectJDKSource: toolchain.DetectJDK,
	}
	return environment.Load()
}

func resolveCommandConfig() (application.Context, maven.Config, error) {
	ctx, err := loadMavenConfig()
	if err != nil {
		return ctx, maven.Config{}, err
	}
	resolved, err := deps.resolve(ctx.Project, ctx.Global, ctx.Env, ctx.Dir)
	resolved.ProjectDir = ctx.Dir
	if ctx.Toolchain.DetectedJDK && resolved.JavaCmdSource == "project" {
		resolved.JavaCmdSource = "detected"
	}
	return ctx, resolved, err
}

func sharedLoader() toolchain.Loader {
	return toolchain.Loader{DetectJDK: deps.detectJDKVersion, DetectJDKSource: toolchain.DetectJDK}
}

func loadSharedConfig() (toolchain.Context, map[string]string, string, error) {
	dir, err := deps.getwd()
	if err != nil {
		return toolchain.Context{}, nil, "", err
	}
	env := deps.lookupEnv()
	shared, err := sharedLoader().Load(dir, deps.userHomeDir(), env)
	return shared, env, dir, err
}
