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
	var checkOnly, force bool
	var targetVersion string

	command := &cobra.Command{
		Use:     "update",
		Short:   "Update tavi to the latest GitHub release",
		Long:    "Download the matching release archive from GitHub Releases, verify its SHA-256 checksum, and replace the current tavi executable.",
		Example: "  tavi update\n  tavi update --check\n  tavi update --version v0.1.0\n  tavi update --force",
		Args:    cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			return handleUpdate(c, checkOnly, force, targetVersion)
		},
	}
	command.Flags().BoolVar(&checkOnly, "check", false, "Check for a newer version without installing")
	command.Flags().StringVar(&targetVersion, "version", "", "Install a specific release version (for example v0.1.0)")
	command.Flags().BoolVar(&force, "force", false, "Force replacement even if already up to date or running a dev build")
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

func handleUpdate(c *cobra.Command, checkOnly, force bool, targetVersion string) error {
	ctx := c.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	t := i18n.FromContext(ctx)

	opts := updater.Options{
		CurrentVersion: buildVersion,
		TargetVersion:  targetVersion,
		CheckOnly:      checkOnly,
		Force:          force,
		Repo:           strings.TrimSpace(os.Getenv("TAVI_UPDATE_REPO")),
		BaseURL:        updateBaseURL(),
		APIBaseURL:     strings.TrimSpace(os.Getenv("TAVI_UPDATE_API_URL")),
	}
	result, err := runUpdate(ctx, opts)
	if err != nil {
		return err
	}

	out := c.OutOrStdout()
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
