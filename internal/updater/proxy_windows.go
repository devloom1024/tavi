//go:build windows

package updater

import (
	"context"

	"golang.org/x/sys/windows/registry"
)

func detectSystemProxy(context.Context) systemProxyConfig {
	key, err := registry.OpenKey(
		registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Internet Settings`,
		registry.QUERY_VALUE,
	)
	if err != nil {
		return systemProxyConfig{}
	}
	defer key.Close()

	enabled, _, err := key.GetIntegerValue("ProxyEnable")
	if err != nil || enabled == 0 {
		return systemProxyConfig{}
	}
	server, _, err := key.GetStringValue("ProxyServer")
	if err != nil || server == "" {
		return systemProxyConfig{}
	}
	override, _, _ := key.GetStringValue("ProxyOverride")
	return parseWindowsProxySettings(server, override)
}
