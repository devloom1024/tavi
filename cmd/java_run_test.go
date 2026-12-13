package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tavi/internal/util"
)

func TestRunJavaConfiguredDefaultPreviewsProgramArguments(t *testing.T) {
	original := deps
	t.Cleanup(func() { deps = original })
	dir, jdk, home := t.TempDir(), t.TempDir(), t.TempDir()
	deps.getwd = func() (string, error) { return dir, nil }
	deps.userHomeDir = func() string { return home }
	deps.lookupEnv = func() map[string]string { return map[string]string{"JAVA_HOME": jdk} }
	t.Setenv("TAVI_LANG", "en")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	java := util.ResolveJavaBinary(jdk)
	configDir := filepath.Join(dir, ".tavi", "configs")
	for _, folder := range []string{filepath.Dir(java), configDir} {
		if err := os.MkdirAll(folder, 0755); err != nil {
			t.Fatal(err)
		}
	}
	config := `type = "source"
default = "hello"
[targets.hello]
file = "Hello.java"
args = ["configured argument"]
jvm_args = ["-Xmx128m"]
[targets.other]
file = "Other.java"
`
	for path, data := range map[string]string{java: "", filepath.Join(dir, "Hello.java"): "", filepath.Join(configDir, "config.run.toml"): config} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "Hello.java configured argument"},
		{[]string{"--", "--mode", "cli argument"}, "Hello.java --mode cli argument"},
		{[]string{"--"}, "Hello.java"},
	} {
		root := NewRootCmd()
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetArgs(append([]string{"run", "java", "--dry-run"}, tc.args...))
		if err := root.Execute(); err != nil {
			t.Fatal(err)
		}
		if preview := strings.TrimSpace(out.String()); !strings.HasSuffix(preview, tc.want) || !strings.Contains(preview, "-Xmx128m") {
			t.Fatalf("args=%v preview=%q, want suffix %q", tc.args, preview, tc.want)
		}
	}
}
