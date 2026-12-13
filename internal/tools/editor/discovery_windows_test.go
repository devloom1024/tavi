package editor

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"tavi/internal/config"
	"tavi/internal/i18n"
)

func TestResolveWithoutEditorInPath(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PATH", "")
	t.Setenv("LOCALAPPDATA", filepath.Join(root, "Local AppData"))
	t.Setenv("ProgramFiles", filepath.Join(root, "Program Files"))
	t.Setenv("ProgramW6432", "")
	t.Setenv("ProgramFiles(x86)", "")

	for name, path := range map[string]string{
		"vscode": filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Microsoft VS Code", "Code.exe"),
		"idea":   filepath.Join(os.Getenv("ProgramFiles"), "JetBrains", "IntelliJ IDEA 2025.2", "bin", "idea64.exe"),
	} {
		t.Run(name, func(t *testing.T) {
			writeTestLauncher(t, path)
			if name == "idea" {
				writeIdeaDescriptor(t, path)
			}
			got := firstEditorExecutable(name, installCandidates(name))
			if got != path {
				t.Fatalf("installation candidate for %q = %q; want %q", name, got, path)
			}
		})
	}
}

func TestResolveWindowsCodeShim(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	t.Setenv("PATH", bin)
	executable := filepath.Join(root, "Code.exe")
	writeTestLauncher(t, filepath.Join(bin, "code.cmd"))
	writeTestLauncher(t, executable)

	got, err := resolve("vscode", "")
	if err != nil || got != executable {
		t.Fatalf("resolve(vscode) = %q, %v; want %q", got, err, executable)
	}
	if _, err := resolve("vscode", filepath.Join(root, "missing.exe")); err == nil {
		t.Fatal("invalid explicit launcher should return an error even when automatic discovery would succeed")
	}
}

func writeTestLauncher(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0644); err != nil {
		t.Fatal(err)
	}
}

func writeIdeaDescriptor(t *testing.T, launcher string) {
	t.Helper()
	root := filepath.Dir(filepath.Dir(launcher))
	writeTestLauncher(t, filepath.Join(root, "bin", "idea64.exe"))
	writeTestLauncher(t, filepath.Join(root, "bin", "idea64.exe.vmoptions"))
	content := `{"name":"IntelliJ IDEA","launch":[{"os":"Windows","launcherPath":"bin/idea64.exe","vmOptionsFilePath":"bin/idea64.exe.vmoptions"}]}`
	if err := os.WriteFile(filepath.Join(root, "product-info.json"), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestIdeaDiscoverySkipsIncompleteInstallation(t *testing.T) {
	root := t.TempDir()
	stale := filepath.Join(root, "Old IDEA", "bin", "idea64.exe")
	good := filepath.Join(root, "Custom install", "bin", "idea64.exe")
	writeTestLauncher(t, stale)
	writeTestLauncher(t, good)
	writeIdeaDescriptor(t, good)
	t.Setenv("PATH", filepath.Dir(stale)+string(os.PathListSeparator)+filepath.Dir(good))
	got, err := resolve("idea", "")
	if err != nil || got != good {
		t.Fatalf("stale PATH candidate won: %q %v", got, err)
	}
	if _, err = resolve("idea", stale); err == nil {
		t.Fatal("incomplete explicit installation accepted")
	}
	if got, err = resolve("idea", good); err != nil || got != good {
		t.Fatal(got, err)
	}
	// The secondary official launcher shares the descriptor of idea64.exe.
	alias := filepath.Join(filepath.Dir(good), "idea.exe")
	writeTestLauncher(t, alias)
	if _, err = lookupEditorLauncher("idea", alias); err != nil {
		t.Fatal("official alias rejected", err)
	}
}

func TestSavedIncompleteIdeaFallsBackWithoutRewritingSettings(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_DIRS", t.TempDir())
	stale := filepath.Join(root, "old", "bin", "idea64.exe")
	good := filepath.Join(root, "custom", "bin", "idea64.exe")
	writeTestLauncher(t, stale)
	writeTestLauncher(t, good)
	writeIdeaDescriptor(t, good)
	t.Setenv("PATH", filepath.Dir(good))
	if err := updateSettings(home, config.UserPath(home, config.OpenFile), "idea", stale); err != nil {
		t.Fatal(err)
	}
	var diagnostics bytes.Buffer
	ctx := i18n.WithTranslator(context.Background(), i18n.Translator{Language: i18n.Chinese})
	got, err := resolveForOpen(ctx, "idea", "", &diagnostics)
	if err != nil || got != good || !bytes.Contains(diagnostics.Bytes(), []byte("安装不完整")) {
		t.Fatal(got, err, diagnostics.String())
	}
	saved, err := readSettings(config.UserPath(home, config.OpenFile))
	if err != nil || saved.IDEA != stale {
		t.Fatal("normal discovery rewrote settings", saved, err)
	}
}

func TestIdeaDescriptorValidationRejectsBrokenLayouts(t *testing.T) {
	for _, test := range []struct {
		name, descriptor string
		removeOptions    bool
	}{
		{"invalid JSON", `{`, false},
		{"other product", `{"name":"Other IDE","launch":[{"os":"Windows","launcherPath":"bin/idea64.exe"}]}`, false},
		{"missing Windows launch", `{"name":"IntelliJ IDEA","launch":[{"os":"Linux","launcherPath":"bin/idea64.exe"}]}`, false},
		{"missing launcher", `{"name":"IntelliJ IDEA","launch":[{"os":"Windows","launcherPath":"bin/missing.exe"}]}`, false},
		{"missing vmoptions", "", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			launcher := filepath.Join(root, "bin", "idea64.exe")
			writeIdeaDescriptor(t, launcher)
			if test.descriptor != "" {
				if err := os.WriteFile(filepath.Join(root, "product-info.json"), []byte(test.descriptor), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if test.removeOptions {
				if err := os.Remove(filepath.Join(root, "bin", "idea64.exe.vmoptions")); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := lookupEditorLauncher("idea", launcher); err == nil {
				t.Fatal("broken layout accepted")
			}
		})
	}
}
