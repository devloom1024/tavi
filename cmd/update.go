package cmd

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"tavi/internal/i18n"
	"tavi/internal/updater"
)

var runUpdate = updater.Run

func newUpdateCommand() *cobra.Command {
	var checkOnly, force, noProxy bool
	var targetVersion, proxyURL string

	command := &cobra.Command{
		Use:     "update",
		Short:   "Update tavi to the latest GitHub release",
		Long:    "Download the matching release archive from GitHub Releases, verify its SHA-256 checksum, and replace the current tavi executable.",
		Example: "  tavi update\n  tavi update --check\n  tavi update --version v0.5.0\n  tavi update --proxy http://127.0.0.1:7890\n  tavi update --no-proxy\n  tavi update --force",
		Args:    cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			return handleUpdate(c, checkOnly, force, noProxy, targetVersion, proxyURL)
		},
	}
	command.Flags().BoolVar(&checkOnly, "check", false, "Check for a newer version without installing")
	command.Flags().StringVar(&targetVersion, "version", "", "Install a specific release version (for example v0.1.0)")
	command.Flags().BoolVar(&force, "force", false, "Force replacement even if already up to date or running a dev build")
	command.Flags().StringVar(&proxyURL, "proxy", "", "Use a specific proxy URL (http, https, socks5)")
	command.Flags().BoolVar(&noProxy, "no-proxy", false, "Disable all proxy settings and connect directly")
	return command
}

func updateBaseURL() string {
	if value := strings.TrimSpace(os.Getenv("TAVI_UPDATE_BASE_URL")); value != "" {
		return value
	}
	if value := strings.TrimSpace(os.Getenv("TAVI_GITHUB_BASE_URL")); value != "" {
		return value
	}
	return updater.DefaultBaseURL
}

func handleUpdate(c *cobra.Command, checkOnly, force, noProxy bool, targetVersion, proxyURL string) error {
	ctx := c.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	t := i18n.FromContext(ctx)

	if noProxy && strings.TrimSpace(proxyURL) != "" {
		return i18n.Errorf("--proxy cannot be combined with --no-proxy")
	}

	opts := updater.Options{
		CurrentVersion: buildVersion,
		TargetVersion:  targetVersion,
		CheckOnly:      checkOnly,
		Force:          force,
		ProxyURL:       proxyURL,
		NoProxy:        noProxy,
		Repo:           strings.TrimSpace(os.Getenv("TAVI_UPDATE_REPO")),
		BaseURL:        updateBaseURL(),
		APIBaseURL:     strings.TrimSpace(os.Getenv("TAVI_UPDATE_API_URL")),
	}
	result, err := runUpdate(ctx, opts)
	if err != nil {
		return err
	}

	out := c.OutOrStdout()
	if result.ProxyURL != "" {
		sourceLabel := formatProxySource(t, result.ProxySource)
		_, _ = fmt.Fprint(out, t.Sprintf("Proxy: %s (%s)\n", result.ProxyURL, sourceLabel))
	}
	if checkOnly {
		_, _ = fmt.Fprint(out, t.Sprintf("Current version: %s\n", result.CurrentVersion))
		if targetVersion != "" {
			_, _ = fmt.Fprint(out, t.Sprintf("Target version: %s\n", result.TargetVersion))
		} else {
			_, _ = fmt.Fprint(out, t.Sprintf("Latest version: %s\n", result.TargetVersion))
		}
		if result.UpdateAvailable {
			_, _ = fmt.Fprint(out, t.Sprintf("Update available: %s -> %s\n", result.CurrentVersion, result.TargetVersion))
		} else {
			_, _ = fmt.Fprint(out, t.Sprintf("tavi is already up to date (%s)\n", result.CurrentVersion))
		}
		return nil
	}

	if result.UpToDate {
		_, _ = fmt.Fprint(out, t.Sprintf("tavi is already up to date (%s)\n", result.CurrentVersion))
		return nil
	}

	_, _ = fmt.Fprint(out, t.Sprintf("Updated tavi: %s -> %s (%s)\n", result.CurrentVersion, result.TargetVersion, result.ExecutablePath))
	return nil
}

func formatProxySource(t i18n.Translator, source string) string {
	switch source {
	case updater.ProxySourceFlag:
		return t.Text("command line")
	case updater.ProxySourceEnv:
		return t.Text("environment")
	case updater.ProxySourceSystem:
		return t.Text("system proxy")
	default:
		return source
	}
}
