package cmd

import (
	"path/filepath"
	"strconv"

	"tavi/internal/application"
	"tavi/internal/config"
	"tavi/internal/configview"
	"tavi/internal/tools/maven"
)

func newMavenConfigQuery() *configQuery {
	return newConfigQuery("mvn", "Show Maven launch configuration", inspectMaven)
}

func inspectMaven(detail bool) (configview.Report, error) {
	var report configview.Report
	if !detail {
		ctx, err := loadMavenConfig()
		addMavenFiles(&report, ctx)
		return report, err
	}

	ctx, resolved, err := resolveCommandConfig()
	addMavenFiles(&report, ctx)
	addToolchainFiles(&report, ctx.Toolchain)
	if ctx.Dir == "" {
		return report, err
	}
	report.Add("Working directory", ctx.Dir, "")
	if resolved.ProjectDir != "" {
		addToolchainSelection(&report, ctx.Toolchain, resolved.JavaSelection, resolved.MavenSelection)
		addMavenSetting(&report, ctx, "Maven settings", resolved.Settings, resolved.SettingsSource, "settings", "TAVI_SETTINGS")
		addMavenSetting(&report, ctx, "Local repository", resolved.LocalRepo, resolved.LocalRepoSource, "local_repo", "TAVI_LOCAL_REPO")
		if err == nil {
			report.Warn(deps.validateResolved(resolved))
		}
	}
	path, args, jvmErr := maven.ReadJVMConfig(ctx.Dir)
	report.File(".mvn/jvm.config", path, "", false)
	if args != nil {
		report.Add("JVM argument count", strconv.Itoa(len(args)), "")
	}
	report.File(".mvn/maven.config candidate", filepath.Join(ctx.Dir, ".mvn", "maven.config"), "", false)
	if err != nil {
		report.Warn(jvmErr)
		return report, err
	}
	return report, jvmErr
}

func addMavenFiles(report *configview.Report, ctx application.Context) {
	report.File("User Maven config", ctx.GlobalPath, "", filepath.Base(ctx.GlobalPath) != config.MavenFile)
	report.File("Project Maven config", ctx.ProjectPath, "", filepath.Base(ctx.ProjectPath) != config.MavenFile)
}

func addMavenSetting(report *configview.Report, ctx application.Context, label, value, scope, key, env string) {
	switch scope {
	case "env":
		report.Add(label, value, env)
	case "project":
		report.Add(label, value, fileKey(ctx.ProjectPath, key))
	case "global":
		report.Add(label, value, fileKey(ctx.GlobalPath, "defaults."+key))
	default:
		report.Status(label, "", "", "resolved by Maven")
	}
}
