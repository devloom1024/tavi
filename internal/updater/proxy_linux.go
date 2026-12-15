//go:build !darwin && !windows

package updater

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

func detectSystemProxy(ctx context.Context) systemProxyConfig {
	if _, err := exec.LookPath("gsettings"); err != nil {
		return systemProxyConfig{}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	get := func(schema, key string) string {
		probeCtx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		out, err := exec.CommandContext(probeCtx, "gsettings", "get", schema, key).Output()
		if err != nil {
			return ""
		}
		return strings.Trim(strings.TrimSpace(string(out)), `"'`)
	}

	if get("org.gnome.system.proxy", "mode") != "manual" {
		return systemProxyConfig{}
	}

	var cfg systemProxyConfig
	if host := get("org.gnome.system.proxy.https", "host"); host != "" {
		cfg.HTTPS = formatHostPortURL("http", host, get("org.gnome.system.proxy.https", "port"))
	}
	if host := get("org.gnome.system.proxy.http", "host"); host != "" {
		cfg.HTTP = formatHostPortURL("http", host, get("org.gnome.system.proxy.http", "port"))
	}
	if host := get("org.gnome.system.proxy.socks", "host"); host != "" {
		cfg.SOCKS = formatHostPortURL("socks5", host, get("org.gnome.system.proxy.socks", "port"))
	}

	rawIgnore := get("org.gnome.system.proxy", "ignore-hosts")
	rawIgnore = strings.Trim(rawIgnore, "[]")
	for _, item := range strings.Split(rawIgnore, ",") {
		cleaned := strings.Trim(strings.TrimSpace(item), `"'`)
		if cleaned != "" {
			cfg.Bypass = append(cfg.Bypass, cleaned)
		}
	}
	return cfg
}
