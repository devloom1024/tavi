package editor

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func pathCandidates(name string) []string {
	if runtime.GOOS != "windows" {
		if name == "vscode" {
			return []string{"code"}
		}
		return []string{"idea", "idea.sh"}
	}
	if name == "idea" {
		// Inspect each PATH directory so a stale first match cannot hide a
		// healthy installation later in PATH.
		var candidates []string
		for _, directory := range filepath.SplitList(os.Getenv("PATH")) {
			directory = strings.Trim(directory, `"`)
			if !filepath.IsAbs(directory) {
				continue
			}
			for _, file := range []string{"idea64.exe", "idea.exe"} {
				candidates = append(candidates, filepath.Join(directory, file))
			}
		}
		return candidates
	}

	candidates := []string{"Code.exe"}
	// The official Windows launcher is bin/code.cmd, one level below Code.exe.
	if shim, err := exec.LookPath("code.cmd"); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(shim), "..", "Code.exe"))
	}
	return candidates
}

func installCandidates(name string) []string {
	switch runtime.GOOS {
	case "windows":
		return windowsInstalls(name)
	case "darwin":
		var roots []string
		if userDir, err := os.UserHomeDir(); err == nil {
			roots = append(roots, filepath.Join(userDir, "Applications"))
		}
		roots = append(roots, "/Applications")
		var candidates []string
		for _, root := range roots {
			if name == "vscode" {
				candidates = append(candidates, filepath.Join(root, "Visual Studio Code.app", "Contents", "Resources", "app", "bin", "code"))
			} else {
				candidates = append(candidates, installations(root, "IntelliJ IDEA", "Contents/MacOS/idea")...)
			}
		}
		return candidates
	case "linux":
		if name == "vscode" {
			return []string{"/usr/bin/code", "/usr/local/bin/code", "/snap/bin/code", "/usr/share/code/bin/code", "/opt/visual-studio-code/bin/code"}
		}
		var candidates []string
		if userDir, err := os.UserHomeDir(); err == nil {
			candidates = append(candidates, filepath.Join(userDir, ".local", "share", "JetBrains", "Toolbox", "scripts", "idea"))
		}
		candidates = append(candidates, "/usr/bin/idea", "/usr/local/bin/idea", "/usr/bin/idea.sh", "/usr/local/bin/idea.sh",
			"/snap/bin/intellij-idea", "/snap/bin/intellij-idea-ultimate", "/snap/bin/intellij-idea-community")
		return append(candidates, installations("/opt", "idea", "bin/idea.sh")...)
	default:
		return nil
	}
}

func windowsInstalls(name string) []string {
	var candidates []string
	if local := os.Getenv("LOCALAPPDATA"); filepath.IsAbs(local) {
		programs := filepath.Join(local, "Programs")
		if name == "vscode" {
			candidates = append(candidates, filepath.Join(programs, "Microsoft VS Code", "Code.exe"))
		} else {
			candidates = append(candidates, installations(programs, "IntelliJ IDEA", "bin/idea64.exe")...)
		}
	}
	for _, env := range []string{"ProgramW6432", "ProgramFiles", "ProgramFiles(x86)"} {
		if root := os.Getenv(env); filepath.IsAbs(root) {
			if name == "vscode" {
				candidates = append(candidates, filepath.Join(root, "Microsoft VS Code", "Code.exe"))
			} else {
				candidates = append(candidates, installations(filepath.Join(root, "JetBrains"), "IntelliJ IDEA", "bin/idea64.exe")...)
			}
		}
	}
	return candidates
}

func installations(root, prefix, launcher string) []string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var candidates []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), prefix) {
			candidates = append(candidates, filepath.Join(root, entry.Name(), launcher))
		}
	}
	return candidates
}
