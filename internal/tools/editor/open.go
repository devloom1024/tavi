package editor

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"tavi/internal/i18n"
)

// Open starts the chosen editor with the given directory and returns after startup.
func Open(ctx context.Context, name, directory, override string, diagnostics io.Writer) error {
	name, err := editorName(name)
	if err != nil {
		return err
	}
	if directory == "" {
		return i18n.Errorf("目录路径不能为空")
	}
	target, err := filepath.Abs(directory)
	if err != nil {
		return i18n.Errorf("解析目录 %q 失败: %w", directory, err)
	}
	info, err := os.Stat(target)
	if err != nil {
		return i18n.Errorf("无法访问目录 %q: %w", target, err)
	}
	if !info.IsDir() {
		return i18n.Errorf("%q 不是目录", target)
	}

	path, err := resolveForOpen(ctx, name, override, diagnostics)
	if err != nil {
		return err
	}
	command := exec.Command(path, target)
	if err := command.Start(); err != nil {
		return i18n.Errorf("启动 %s (%q) 失败: %w", name, path, err)
	}
	return command.Process.Release()
}

func editorName(name string) (string, error) {
	switch strings.ToLower(name) {
	case "vscode", "code":
		return "vscode", nil
	case "idea":
		return "idea", nil
	default:
		return "", i18n.Errorf("不支持的编辑器 %q，请使用 vscode 或 idea", name)
	}
}

func resolve(name, override string) (string, error) {
	path, _, err := resolveLauncher(name, override)
	return path, err
}

func resolveLauncher(name, override string) (path, source string, err error) {
	if override != "" {
		path, err := filepath.Abs(override)
		if err != nil {
			return "", "--exe", i18n.Errorf("解析 --exe 路径 %q 失败: %w", override, err)
		}
		path, err = lookupEditorLauncher(name, path)
		if err != nil {
			return "", "--exe", i18n.Errorf("指定的 --exe 路径 %q 无法运行: %w", override, err)
		}
		return path, "--exe", nil
	}
	if path := firstEditorExecutable(name, pathCandidates(name)); path != "" {
		return path, "PATH", nil
	}
	if path := firstEditorExecutable(name, registeredInstalls(name)); path != "" {
		return path, "system registry", nil
	}
	if path := firstEditorExecutable(name, installCandidates(name)); path != "" {
		return path, "standard installation directories", nil
	}
	return "", "", i18n.Errorf("未找到 %s，请安装编辑器或用 tavi open config %s --exe <路径> 保存启动路径", name, name)
}

func lookupLauncher(path string) (string, error) {
	if runtime.GOOS == "windows" && !strings.EqualFold(filepath.Ext(path), ".exe") {
		return "", i18n.Errorf("Windows 启动路径需要指向 .exe 文件")
	}
	return exec.LookPath(path)
}

func lookupEditorLauncher(name, path string) (string, error) {
	resolved, err := lookupLauncher(path)
	if err != nil {
		return "", err
	}
	if err = validateInstallation(name, resolved); err != nil {
		return "", err
	}
	return resolved, nil
}

func firstEditorExecutable(name string, candidates []string) string {
	for _, candidate := range candidates {
		if path, err := lookupEditorLauncher(name, candidate); err == nil && filepath.IsAbs(path) {
			return path
		}
	}
	return ""
}
