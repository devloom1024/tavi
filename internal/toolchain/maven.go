package toolchain

import (
	"path/filepath"

	"tavi/internal/i18n"
)

type Maven struct {
	Home    string
	Source  string
	Key     string
	Version string
}

// ResolveMaven preserves version selection before direct home overrides.
func ResolveMaven(project string, global Global, env map[string]string) (Maven, error) {
	version, source, key := env["TAVI_MAVEN"], "env", "TAVI_MAVEN"
	if version == "" {
		version, source, key = project, "project", "maven"
	}
	if version != "" {
		return registeredMaven(version, source, key, global.Mavens)
	}
	if home := env["TAVI_MAVEN_HOME"]; home != "" {
		return Maven{Home: filepath.Clean(home), Source: "env", Key: "TAVI_MAVEN_HOME"}, nil
	}
	if version = global.Defaults.Maven; version != "" {
		return registeredMaven(version, "global", "defaults.maven", global.Mavens)
	}
	if home := global.Defaults.MavenHome; home != "" {
		return Maven{Home: filepath.Clean(home), Source: "global", Key: "defaults.maven_home"}, nil
	}
	for _, key := range []string{"MAVEN_HOME", "M2_HOME"} {
		if home := env[key]; home != "" {
			return Maven{Home: filepath.Clean(home), Source: "env", Key: key}, nil
		}
	}
	return Maven{}, nil
}

func registeredMaven(version, source, key string, registered map[string]string) (Maven, error) {
	maven := Maven{Source: source, Key: key, Version: version}
	home, ok := registered[version]
	if !ok || home == "" {
		return maven, i18n.Errorf("maven %s is not registered", version)
	}
	maven.Home = filepath.Clean(home)
	return maven, nil
}
