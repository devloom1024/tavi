package maven

import (
	"tavi/internal/config"
	"path/filepath"
	"runtime"
	"testing"
)

func TestResolve_PrefersEnvThenProjectThenGlobal(t *testing.T) {
	globalCfg := config.GlobalConfig{
		Defaults: config.DefaultsConfig{
			JDK:       "17",
			MavenHome: `/global/maven-default`,
			Settings:  `~/global-settings.xml`,
			LocalRepo: `~/global-repo`,
		},
		JDKs: map[string]string{
			"11": `/jdks/jdk-11`,
			"17": `/jdks/jdk-17`,
		},
		Mavens: map[string]string{
			"3.6": `/mavens/apache-maven-3.6`,
			"3.9": `/mavens/apache-maven-3.9`,
		},
	}
	projectCfg := config.ProjectConfig{
		JDK:       "11",
		Maven:     "3.6",
		Settings:  `./project-settings.xml`,
		LocalRepo: `./project-repo`,
	}
	env := map[string]string{
		"TAVI_JDK": "17",
	}

	resolved, err := Resolve(projectCfg, globalCfg, env, `D:/work/demo`)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if resolved.JavaCmd != expectedJavaCmd(`/jdks/jdk-17`) {
		t.Fatalf("unexpected java command: %q", resolved.JavaCmd)
	}
	if resolved.JavaCmdSource != "env" {
		t.Fatalf("expected java source env, got %q", resolved.JavaCmdSource)
	}
	if resolved.MavenHome != filepath.Clean(`/mavens/apache-maven-3.6`) {
		t.Fatalf("unexpected maven home: %q", resolved.MavenHome)
	}
	if resolved.MavenHomeSource != "project" {
		t.Fatalf("expected maven source project, got %q", resolved.MavenHomeSource)
	}
	if resolved.Settings != filepath.Clean(`D:/work/demo/project-settings.xml`) {
		t.Fatalf("unexpected settings path: %q", resolved.Settings)
	}
	if resolved.SettingsSource != "project" {
		t.Fatalf("expected settings source project, got %q", resolved.SettingsSource)
	}
	if resolved.LocalRepo != filepath.Clean(`D:/work/demo/project-repo`) {
		t.Fatalf("unexpected local repo path: %q", resolved.LocalRepo)
	}
	if resolved.LocalRepoSource != "project" {
		t.Fatalf("expected local repo source project, got %q", resolved.LocalRepoSource)
	}
}

func TestResolve_FallsBackToEnvWhenConfigMissing(t *testing.T) {
	resolved, err := Resolve(config.ProjectConfig{}, config.GlobalConfig{}, map[string]string{
		"JAVA_HOME":  `/env/jdk-21`,
		"MAVEN_HOME": `/env/maven-3.9`,
	}, `D:/work/demo`)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if resolved.JavaCmd != expectedJavaCmd(`/env/jdk-21`) {
		t.Fatalf("unexpected java command: %q", resolved.JavaCmd)
	}
	if resolved.JavaCmdSource != "env" {
		t.Fatalf("expected java source env, got %q", resolved.JavaCmdSource)
	}
	if resolved.MavenHome != filepath.Clean(`/env/maven-3.9`) {
		t.Fatalf("unexpected maven home: %q", resolved.MavenHome)
	}
	if resolved.MavenHomeSource != "env" {
		t.Fatalf("expected maven source env, got %q", resolved.MavenHomeSource)
	}
}

func TestResolve_TaviEnvOverridesProject(t *testing.T) {
	globalCfg := config.GlobalConfig{
		JDKs:   map[string]string{"21": `/jdks/jdk-21`},
		Mavens: map[string]string{"3.9": `/mavens/maven-3.9`},
	}
	projectCfg := config.ProjectConfig{
		JDK:       "17",
		Maven:     "3.6",
		Settings:  `./project-settings.xml`,
		LocalRepo: `./project-repo`,
	}
	env := map[string]string{
		"TAVI_JDK":        "21",
		"TAVI_MAVEN":      "3.9",
		"TAVI_SETTINGS":   `/env/settings.xml`,
		"TAVI_LOCAL_REPO": `/env/repo`,
	}

	resolved, err := Resolve(projectCfg, globalCfg, env, `D:/work/demo`)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if resolved.JavaCmdSource != "env" {
		t.Fatalf("expected java source env, got %q", resolved.JavaCmdSource)
	}
	if resolved.MavenHomeSource != "env" {
		t.Fatalf("expected maven source env, got %q", resolved.MavenHomeSource)
	}
	if resolved.SettingsSource != "env" {
		t.Fatalf("expected settings source env, got %q", resolved.SettingsSource)
	}
	if resolved.LocalRepoSource != "env" {
		t.Fatalf("expected local repo source env, got %q", resolved.LocalRepoSource)
	}
}

func TestResolve_TaviMavenHomeEnv(t *testing.T) {
	resolved, err := Resolve(config.ProjectConfig{}, config.GlobalConfig{}, map[string]string{
		"TAVI_MAVEN_HOME": `/env/custom-maven`,
	}, `D:/work/demo`)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if resolved.MavenHome != filepath.Clean(`/env/custom-maven`) {
		t.Fatalf("unexpected maven home: %q", resolved.MavenHome)
	}
	if resolved.MavenHomeSource != "env" {
		t.Fatalf("expected maven source env, got %q", resolved.MavenHomeSource)
	}
}

func expectedJavaCmd(jdkHome string) string {
	javaName := "java"
	if runtime.GOOS == "windows" {
		javaName = "java.exe"
	}
	return filepath.Clean(filepath.Join(jdkHome, "bin", javaName))
}

func TestResolvePreservesProjectMavenVersionBeforeHomeOverride(t *testing.T) {
	got, err := Resolve(config.ProjectConfig{Maven: "3.9"}, config.GlobalConfig{
		Mavens: map[string]string{"3.9": "/registered-maven"},
	}, map[string]string{"TAVI_MAVEN_HOME": "/other-maven"}, "/project")
	if err != nil {
		t.Fatal(err)
	}
	if got.MavenHome != filepath.Clean("/registered-maven") || got.MavenHomeSource != "project" {
		t.Fatalf("changed existing version/home precedence: %#v", got)
	}
}

func TestResolveIgnoresLegacyEnvironmentVariables(t *testing.T) {
	got, err := Resolve(config.ProjectConfig{}, config.GlobalConfig{}, map[string]string{
		"JMVN_JDK": "17", "JMVN_MAVEN": "3.9", "JMVN_MAVEN_HOME": "/old-maven",
		"JMVN_SETTINGS": "/old-settings", "JMVN_LOCAL_REPO": "/old-repo",
	}, "/project")
	if err != nil {
		t.Fatal(err)
	}
	if got.JavaCmd != "" || got.MavenHome != "" || got.Settings != "" || got.LocalRepo != "" {
		t.Fatalf("legacy environment still used: %#v", got)
	}
}
