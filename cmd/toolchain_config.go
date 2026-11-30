package cmd

import (
	"path/filepath"

	"tavi/internal/config"
	"tavi/internal/configview"
	"tavi/internal/i18n"
	"tavi/internal/toolchain"
)

func newToolchainModule() commandModule {
	return commandModule{
		command: newToolchainCommand(),
		config:  newConfigQuery("toolchain", "Show shared toolchain configuration", inspectToolchain),
	}
}

func inspectToolchain(detail bool) (configview.Report, error) {
	ctx, env, dir, err := loadSharedConfig()
	var report configview.Report
	addToolchainFiles(&report, ctx)
	if err != nil || !detail {
		return report, err
	}
	report.Add("Working directory", dir, "")
	java, javaErr := ctx.Java(env)
	maven, mavenErr := toolchain.ResolveMaven(ctx.Project.Maven, ctx.Global, env)
	addToolchainSelection(&report, ctx, java, maven)
	report.Warn(javaErr)
	report.Warn(mavenErr)
	if javaErr != nil || mavenErr != nil {
		return report, i18n.Errorf("some configuration could not be resolved")
	}
	return report, nil
}

func addToolchainFiles(report *configview.Report, ctx toolchain.Context) {
	report.File("User toolchain config", ctx.GlobalPath, "", filepath.Base(ctx.GlobalPath) != config.ToolchainFile)
	report.File("Project toolchain config", ctx.ProjectPath, "", filepath.Base(ctx.ProjectPath) != config.ToolchainFile)
}

func addToolchainSelection(report *configview.Report, ctx toolchain.Context, java toolchain.Java, maven toolchain.Maven) {
	if ctx.DetectedJDK && java.Source == "project" {
		java.Source = "detected"
	}
	addToolSelection(report, "JDK version", "Java executable", "jdks", ctx, java.Version, java.JavaCmd, java.Source, java.Key)
	addToolSelection(report, "Maven version", "Maven home", "mavens", ctx, maven.Version, maven.Home, maven.Source, maven.Key)
}

func addToolSelection(report *configview.Report, versionLabel, pathLabel, registry string, ctx toolchain.Context, version, path, scope, key string) {
	var source string
	switch scope {
	case "env":
		source = key
	case "project":
		source = fileKey(ctx.ProjectPath, key)
	case "global":
		source = fileKey(ctx.GlobalPath, key)
	case "detected":
		source = ctx.DetectionPath
	}
	if version != "" {
		report.Add(versionLabel, version, source)
		source = fileKey(ctx.GlobalPath, registry+"."+version)
	}
	if path == "" {
		report.Status(pathLabel, "", source, "not configured")
		return
	}
	report.Add(pathLabel, path, source)
}

func fileKey(path, key string) string {
	if path == "" {
		return key
	}
	return path + " → " + key
}
