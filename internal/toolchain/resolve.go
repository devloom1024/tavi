package toolchain

import (
	"path/filepath"

	"tavi/internal/i18n"
	"tavi/internal/util"
)

// Java is the shared JDK selection. It does not depend on a build tool.
type Java struct {
	Home    string
	JavaCmd string
	Source  string
	Key     string
	Version string
}

// Resolve preserves the existing selection order. Project detection is supplied
// by the application before resolution so it retains project precedence.
func Resolve(project, fallback string, registered, env map[string]string) (Java, error) {
	for _, candidate := range []struct{ version, source, key string }{
		{env["TAVI_JDK"], "env", "TAVI_JDK"}, {project, "project", "jdk"}, {fallback, "global", "defaults.jdk"},
	} {
		if candidate.version == "" {
			continue
		}
		java := Java{Source: candidate.source, Key: candidate.key, Version: candidate.version}
		home, ok := registered[candidate.version]
		if !ok {
			return java, i18n.Errorf("jdk %s is not registered", candidate.version)
		}
		java.Home, java.JavaCmd = filepath.Clean(home), util.ResolveJavaBinary(home)
		return java, nil
	}
	if home := env["JAVA_HOME"]; home != "" {
		return Java{Home: filepath.Clean(home), JavaCmd: util.ResolveJavaBinary(home), Source: "env", Key: "JAVA_HOME"}, nil
	}
	return Java{}, nil
}
