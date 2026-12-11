package javarun

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestDiscoverMavenEntriesInProductionSources(t *testing.T) {
	java, err := exec.LookPath("java")
	if err != nil {
		t.Skip("Java launcher is unavailable")
	}
	output, err := exec.Command(java, "--version").Output()
	versionFields := strings.Fields(string(output))
	if err != nil || len(versionFields) < 2 {
		t.Skip("JDK 11 or later is unavailable")
	}
	major, _ := strconv.Atoi(strings.SplitN(versionFields[1], ".", 2)[0])
	if major < 11 {
		t.Skip("JDK 11 or later is unavailable")
	}

	root := t.TempDir()
	files := map[string]string{
		"pom.xml":          `<project><packaging>pom</packaging><modules><module>apps/api</module><module>lib</module></modules></project>`,
		"apps/api/pom.xml": `<project><build><sourceDirectory>${project.basedir}/code</sourceDirectory></build></project>`,
		"apps/api/code/Main.java": `package example;
			class Main {
				public static void main(java.lang.String... args) {}
				static class Worker { public static void main(String args[]) {} }
			}
			class Decoy {
				// public static void main(String[] args) {}
				String text = "public static void main(String[] args) {}";
			}`,
		"apps/api/src/test/java/Test.java": `class Test { public static void main(String[] args) {} }`,
		"lib/pom.xml":                      `<project/>`,
		"lib/src/main/java/Helper.java":    `class Helper { public static void main(int[] args) {} }`,
	}
	for name, contents := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	project, err := LoadProject(filepath.Join(root, "apps", "api", "code"), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if project.Kind != Maven || project.Root != root {
		t.Fatalf("expected reactor root, got %+v", project)
	}
	targets, err := project.Discover(t.Context(), java)
	if err != nil {
		t.Fatal(err)
	}
	want := []Target{
		{Module: filepath.Join("apps", "api"), Main: "example.Main"},
		{Module: filepath.Join("apps", "api"), Main: "example.Main$Worker"},
	}
	if !reflect.DeepEqual(targets, want) {
		t.Fatalf("got %+v, want %+v", targets, want)
	}
}
