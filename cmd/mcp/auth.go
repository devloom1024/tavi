package mcpcli

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"tavi/internal/i18n"
	"tavi/internal/mcpclient"
)

func addAuth(root *cobra.Command, o *options) {
	authCmd := &cobra.Command{
		Use:   "auth",
		Short: "Manage OAuth credentials for remote HTTP MCP servers",
		Args:  count(0, 0),
	}

	var noBrowser bool
	var callbackPort int
	var force bool
	login := &cobra.Command{
		Use:   "login <server>",
		Short: "Authenticate with an OAuth-protected HTTP MCP server",
		Args:  count(1, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if callbackPort < 0 || callbackPort > 65535 {
				return invalid("callback-port must be between 0 and 65535")
			}
			cfg, err := o.loadConfig()
			if err != nil {
				return err
			}
			r, err := o.resolve(cfg, args[0])
			if err != nil {
				return err
			}
			t := i18n.FromContext(cmd.Root().Context())
			ctx, cancel := context.WithTimeout(cmd.Context(), o.timeout)
			defer cancel()
			res, err := mcpclient.Login(ctx, r, mcpclient.LoginOptions{
				NoBrowser:    noBrowser,
				CallbackPort: callbackPort,
				Force:        force,
				Prompt: func(authURL string) {
					fmt.Fprintf(cmd.ErrOrStderr(), t.Text("Open the following URL in your browser to authorize %s:\n  %s\n"), r.Name, authURL)
				},
			})
			if err != nil {
				return err
			}
			if res.Status == "authenticated" {
				refreshServerWorkersAfterAuthChange(cmd.Context(), r)
			}
			if o.json {
				return writeJSON(cmd.OutOrStdout(), res)
			}
			printLoginResult(cmd, res)
			return nil
		},
	}
	login.Flags().BoolVar(&noBrowser, "no-browser", false, "Print the authorization URL without opening a browser")
	login.Flags().IntVar(&callbackPort, "callback-port", 0, "Local loopback port for OAuth callback (0 selects a random port)")
	login.Flags().BoolVar(&force, "force", false, "Force a new OAuth authorization even if stored credentials are valid")

	status := &cobra.Command{
		Use:   "status [server]",
		Short: "Show stored OAuth credential status without connecting",
		Args:  count(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := o.loadConfig()
			if err != nil {
				return err
			}
			names := cfg.Names()
			if len(args) == 1 {
				names = []string{args[0]}
			}
			statuses := make([]mcpclient.AuthServerStatus, 0, len(names))
			for _, name := range names {
				r, err := o.resolve(cfg, name)
				if err != nil {
					return err
				}
				statuses = append(statuses, mcpclient.AuthStatus(r))
			}
			if o.json {
				return writeJSON(cmd.OutOrStdout(), statuses)
			}
			t := i18n.FromContext(cmd.Root().Context())
			if len(statuses) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), t.Text("No configured MCP servers"))
				return nil
			}
			for _, st := range statuses {
				printAuthStatus(cmd, st)
			}
			return nil
		},
	}

	var logoutAll bool
	logout := &cobra.Command{
		Use:   "logout [server]",
		Short: "Remove stored OAuth credentials",
		Args:  count(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if logoutAll && len(args) > 0 {
				return invalid("--all and server name are mutually exclusive")
			}
			if !logoutAll && len(args) == 0 {
				return invalid("specify a server name or pass --all")
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), o.timeout)
			defer cancel()
			var res mcpclient.LogoutResult
			var err error
			if logoutAll {
				res, err = mcpclient.LogoutAll(ctx, "")
				if err != nil {
					return err
				}
				stopAllHTTPWorkers(cmd.Context())
			} else {
				cfg, loadErr := o.loadConfig()
				if loadErr != nil {
					return loadErr
				}
				r, resolveErr := o.resolve(cfg, args[0])
				if resolveErr != nil {
					return resolveErr
				}
				res, err = mcpclient.Logout(ctx, r)
				if err != nil {
					return err
				}
				refreshServerWorkersAfterAuthChange(cmd.Context(), r)
			}
			if o.json {
				return writeJSON(cmd.OutOrStdout(), res)
			}
			printLogoutResult(cmd, res, logoutAll)
			return nil
		},
	}
	logout.Flags().BoolVar(&logoutAll, "all", false, "Remove all stored MCP OAuth credentials")

	authCmd.AddCommand(login, status, logout)
	root.AddCommand(authCmd)
}

func refreshServerWorkersAfterAuthChange(ctx context.Context, r mcpclient.Resolved) {
	cleanupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	binary, _ := os.Executable()
	if binary != "" {
		mcpclient.InvalidateToolCatalog(cleanupCtx, r, binary)
	}
	p, err := mcpclient.NewProvider()
	if err != nil {
		return
	}
	_, _ = p.Stop(cleanupCtx, mcpclient.Selector{
		Project:    r.Project,
		Name:       r.Name,
		ConfigPath: r.ConfigPath,
	})
}

func stopAllHTTPWorkers(ctx context.Context) {
	cleanupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	p, err := mcpclient.NewProvider()
	if err != nil {
		return
	}
	states, _ := p.Inspect(cleanupCtx, mcpclient.Selector{AllProjects: true})
	for _, s := range states {
		if s.Transport == "streamable-http" {
			_, _ = p.Stop(cleanupCtx, mcpclient.Selector{AllProjects: true, ID: s.ID})
		}
	}
}

func printLoginResult(cmd *cobra.Command, res mcpclient.LoginResult) {
	t := i18n.FromContext(cmd.Root().Context())
	switch res.Status {
	case "already_authenticated":
		fmt.Fprintf(cmd.OutOrStdout(), t.Text("Already authenticated with %s (%s)\n"), res.Server, res.Endpoint)
	case "not_required":
		fmt.Fprintf(cmd.OutOrStdout(), t.Text("Server %s (%s) does not require OAuth authentication\n"), res.Server, res.Endpoint)
	default:
		fmt.Fprintf(cmd.OutOrStdout(), t.Text("Authenticated with %s (%s)\n"), res.Server, res.Endpoint)
	}
	if res.ExpiresAt != nil {
		fmt.Fprintf(cmd.OutOrStdout(), t.Text("  expires_at=%s refresh_token=%t\n"), res.ExpiresAt.Format(time.RFC3339), res.HasRefreshToken)
	}
	if len(res.Scopes) > 0 {
		fmt.Fprintf(cmd.OutOrStdout(), t.Text("  scopes=%s\n"), strings.Join(res.Scopes, " "))
	}
}

func printAuthStatus(cmd *cobra.Command, s mcpclient.AuthServerStatus) {
	t := i18n.FromContext(cmd.Root().Context())
	fmt.Fprintf(cmd.OutOrStdout(), "%s mode=%s status=%s", s.Server, t.Text(s.AuthMode), t.Text(s.Status))
	if s.Endpoint != "" {
		fmt.Fprintf(cmd.OutOrStdout(), " endpoint=%s", s.Endpoint)
	}
	fmt.Fprintln(cmd.OutOrStdout())
	if s.AuthMode == "oauth" && (s.ExpiresAt != nil || s.HasRefreshToken || len(s.Scopes) > 0) {
		expires := t.Text("none")
		if s.ExpiresAt != nil {
			expires = s.ExpiresAt.Format(time.RFC3339)
		}
		fmt.Fprintf(cmd.OutOrStdout(), t.Text("  expires_at=%s refresh_token=%t"), expires, s.HasRefreshToken)
		if len(s.Scopes) > 0 {
			fmt.Fprintf(cmd.OutOrStdout(), " scopes=%s", strings.Join(s.Scopes, " "))
		}
		fmt.Fprintln(cmd.OutOrStdout())
	}
}

func printLogoutResult(cmd *cobra.Command, res mcpclient.LogoutResult, all bool) {
	t := i18n.FromContext(cmd.Root().Context())
	if all {
		fmt.Fprintf(cmd.OutOrStdout(), t.Text("Removed %d stored OAuth credential(s)\n"), res.Removed)
		return
	}
	if res.Removed == 0 {
		fmt.Fprintf(cmd.OutOrStdout(), t.Text("No stored OAuth credentials found for %s\n"), res.Server)
		return
	}
	fmt.Fprintf(cmd.OutOrStdout(), t.Text("Removed stored OAuth credentials for %s (%s)\n"), res.Server, res.Endpoint)
}
