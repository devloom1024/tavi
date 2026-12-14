//go:build windows

package mcpclient

import (
	"os"
	"os/exec"
	"path/filepath"
)

func openBrowser(targetURL string) error {
	rundll := filepath.Join(os.Getenv("SystemRoot"), "System32", "rundll32.exe")
	if os.Getenv("SystemRoot") == "" {
		rundll = "rundll32.exe"
	}
	return exec.Command(rundll, "url.dll,FileProtocolHandler", targetURL).Start()
}
