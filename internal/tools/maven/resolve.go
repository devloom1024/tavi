package maven

import (
	"tavi/internal/config"
	"tavi/internal/toolchain"
	"tavi/internal/util"
)

func Resolve(projectCfg config.ProjectConfig, globalCfg config.GlobalConfig, env map[string]string, projectDir string) (Config, error) {
	resolved := Config{ProjectDir: projectDir}

	java, javaErr := toolchain.Resolve(projectCfg.JDK, globalCfg.Defaults.JDK, globalCfg.JDKs, env)
	resolved.JavaSelection = java
	resolved.JDKHome = java.Home
	resolved.JavaCmd = java.JavaCmd
	resolved.JavaCmdSource = java.Source

	maven, mavenErr := toolchain.ResolveMaven(projectCfg.Maven, toolchain.Global{
		Defaults: toolchain.Defaults{Maven: globalCfg.Defaults.Maven, MavenHome: globalCfg.Defaults.MavenHome}, Mavens: globalCfg.Mavens,
	}, env)
	resolved.MavenSelection = maven
	resolved.MavenHome, resolved.MavenHomeSource = maven.Home, maven.Source

	if settings, source := firstNonEmpty(
		env["TAVI_SETTINGS"], "env",
		projectCfg.Settings, "project",
		globalCfg.Defaults.Settings, "global",
	); settings != "" {
		resolved.Settings = util.ResolvePath(settings, projectDir)
		resolved.SettingsSource = source
	}
	if repo, source := firstNonEmpty(
		env["TAVI_LOCAL_REPO"], "env",
		projectCfg.LocalRepo, "project",
		globalCfg.Defaults.LocalRepo, "global",
	); repo != "" {
		resolved.LocalRepo = util.ResolvePath(repo, projectDir)
		resolved.LocalRepoSource = source
	}

	if javaErr != nil {
		return resolved, javaErr
	}
	return resolved, mavenErr
}

func firstNonEmpty(values ...string) (string, string) {
	for i := 0; i+1 < len(values); i += 2 {
		if values[i] != "" {
			return values[i], values[i+1]
		}
	}
	return "", ""
}
