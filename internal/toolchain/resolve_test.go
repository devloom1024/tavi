package toolchain

import (
	"path/filepath"
	"testing"

	"tavi/internal/util"
)

func TestResolveJDKWithoutMaven(t *testing.T) {
	for _, test := range []struct {
		name, project, fallback, home, source string
		env                                   map[string]string
	}{
		{"environment", "17", "11", "/jdk21", "env", map[string]string{"TAVI_JDK": "21"}},
		{"project", "17", "11", "/jdk17", "project", nil},
		{"global", "", "11", "/jdk11", "global", nil},
		{"java home", "", "", "/jdk21", "env", map[string]string{"JAVA_HOME": "/jdk21"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := Resolve(test.project, test.fallback, map[string]string{"11": "/jdk11", "17": "/jdk17", "21": "/jdk21"}, test.env)
			if err != nil {
				t.Fatal(err)
			}
			if got.Home != filepath.Clean(test.home) || got.JavaCmd != util.ResolveJavaBinary(test.home) || got.Source != test.source {
				t.Fatalf("unexpected JDK: %#v", got)
			}
		})
	}
}

func TestResolveDoesNotFallBackWhenExplicitJDKIsUnregistered(t *testing.T) {
	_, err := Resolve("17", "", nil, map[string]string{"JAVA_HOME": "/other-jdk"})
	if err == nil {
		t.Fatal("unregistered explicit JDK was ignored")
	}
}
