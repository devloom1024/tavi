//go:build darwin

package updater

import (
	"context"
	"os/exec"
	"time"
)

func detectSystemProxy(ctx context.Context) systemProxyConfig {
	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	out, err := exec.CommandContext(probeCtx, "scutil", "--proxy").Output()
	if err != nil {
		return systemProxyConfig{}
	}
	return parseScutilProxy(string(out))
}
