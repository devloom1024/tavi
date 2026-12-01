package sshclient

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
	"strings"
)

// SystemKeychain uses the platform credential store without putting secrets in
// argv, environment, state files, or logs. macOS uses `security`; other
// platforms return a typed missing result for their platform adapter.
type SystemKeychain struct{ Service string }

func (k SystemKeychain) Get(profile string) (string, error) {
	if runtime.GOOS != "darwin" {
		return "", ErrCredentialMissing
	}
	service := k.Service
	if service == "" {
		service = "tavi-ssh"
	}
	cmd := exec.CommandContext(context.Background(), "security", "find-generic-password", "-a", profile, "-s", service, "-w")
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			message := strings.ToLower(string(exit.Stderr))
			if strings.Contains(message, "could not be found") || strings.Contains(message, "item not found") || strings.Contains(message, "no matching") {
				return "", ErrCredentialMissing
			}
		}
		return "", ErrKeychainDenied
	}
	if len(out) == 0 {
		return "", ErrCredentialMissing
	}
	for len(out) > 0 && (out[len(out)-1] == '\n' || out[len(out)-1] == '\r') {
		out = out[:len(out)-1]
	}
	return string(out), nil
}
func (k SystemKeychain) Delete(profile string) error {
	if runtime.GOOS != "darwin" {
		return ErrCredentialMissing
	}
	service := k.Service
	if service == "" {
		service = "tavi-ssh"
	}
	if err := exec.Command("security", "delete-generic-password", "-a", profile, "-s", service).Run(); err != nil {
		return ErrCredentialMissing
	}
	return nil
}
