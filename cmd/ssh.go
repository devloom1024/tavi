package cmd

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"
	"tavi/internal/sshclient"
)

var sshIsInteractive = defaultSSHInteractive
var startSSHCredentialBroker = sshclient.EnsureCredentialBroker

func defaultSSHInteractive(cmd *cobra.Command, jsonMode bool) bool {
	if jsonMode {
		return false
	}
	inFile, okIn := cmd.InOrStdin().(*os.File)
	outFile, okOut := cmd.OutOrStdout().(*os.File)
	if !okIn || !okOut {
		return false
	}
	inTTY := isatty.IsTerminal(inFile.Fd()) || isatty.IsCygwinTerminal(inFile.Fd())
	outTTY := isatty.IsTerminal(outFile.Fd()) || isatty.IsCygwinTerminal(outFile.Fd())
	return inTTY && outTTY
}

func newSSHCommand() *cobra.Command {
	var configPath string
	var jsonMode bool
	runtimeDir := os.Getenv("TAVI_SSH_RUNTIME_DIR")
	if runtimeDir == "" {
		runtimeDir = filepath.Join(os.TempDir(), "tavi-ssh")
	}
	broker := sshclient.NewRemoteCredentialBroker(sshclient.SystemKeychain{}, 0, runtimeDir)
	ensureBroker := func(ctx context.Context) {
		binary, _ := os.Executable()
		_ = startSSHCredentialBroker(ctx, runtimeDir, binary)
	}
	root := &cobra.Command{Use: "ssh", Short: "Manage SSH profiles and sessions"}
	root.PersistentFlags().StringVar(&configPath, "config", "", "SSH TOML configuration")
	root.PersistentFlags().BoolVar(&jsonMode, "json", false, "Output structured JSON")

	loadConfig := func(loader func(string, string) (*sshclient.Config, error)) (*sshclient.Config, error) {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		return loader(configPath, home)
	}
	load := func() (*sshclient.Config, error) {
		return loadConfig(sshclient.LoadConfig)
	}
	manager := func(ctx context.Context, cfg *sshclient.Config) *sshclient.RuntimeManager {
		ensureBroker(ctx)
		return sshclient.NewRuntimeManager(cfg, broker, runtimeDir, "")
	}
	outputJSON := func(cmd *cobra.Command, value any) error {
		data, err := json.Marshal(value)
		if err == nil {
			_, err = fmt.Fprintln(cmd.OutOrStdout(), string(data))
		}
		return err
	}

	// 1. Profile and group management.
	var listGroup string
	list := &cobra.Command{
		Use:   "list",
		Short: "List saved SSH profiles",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := load()
			if err != nil {
				return err
			}
			var entries []sshclient.ProfileEntry
			var normalizedGroup string
			if cmd.Flags().Changed("group") {
				normalizedGroup, err = sshclient.ValidateGroupName(listGroup)
				if err != nil {
					return err
				}
				entries, err = cfg.EntriesInGroup(normalizedGroup)
				if err != nil {
					return err
				}
			} else {
				entries = cfg.Entries()
			}
			m := sshclient.NewRuntimeManager(cfg, nil, runtimeDir, "")
			sessions, stateErr := m.ActiveSessions(cmd.Context(), "")
			if normalizedGroup != "" {
				filtered := make([]sshclient.State, 0, len(sessions))
				for _, s := range sessions {
					if sshclient.MatchGroupPrefix(s.Profile, normalizedGroup) {
						filtered = append(filtered, s)
					}
				}
				sessions = filtered
			}
			counts := map[string]int{}
			for _, s := range sessions {
				if s.Status != sshclient.StatusStopped {
					counts[s.Profile]++
				}
			}
			if jsonMode {
				type profileRow struct {
					ID             int    `json:"id"`
					Profile        string `json:"profile"`
					Host           string `json:"host"`
					Port           int    `json:"port"`
					User           string `json:"user"`
					Auth           string `json:"auth,omitempty"`
					ActiveSessions int    `json:"activeSessions"`
					Notes          string `json:"notes,omitempty"`
				}
				rows := make([]profileRow, 0, len(entries))
				for _, e := range entries {
					rows = append(rows, profileRow{
						ID:             e.ID,
						Profile:        e.Name,
						Host:           e.Profile.Host,
						Port:           e.Profile.Port,
						User:           e.Profile.User,
						Auth:           e.Profile.Auth,
						ActiveSessions: counts[e.Name],
						Notes:          e.Profile.Notes,
					})
				}
				if err := outputJSON(cmd, map[string]any{"profiles": rows, "sessions": sessions, "error": stateErr}); err != nil {
					return err
				}
				return stateErr
			}
			if len(entries) == 0 && normalizedGroup != "" {
				_, err := fmt.Fprintf(cmd.OutOrStdout(), "No SSH profiles in group %s.\n", normalizedGroup)
				if err != nil {
					return err
				}
				return stateErr
			}
			if err := renderProfilesTable(cmd.OutOrStdout(), entries, counts); err != nil {
				return err
			}
			return stateErr
		},
	}
	list.Flags().StringVar(&listGroup, "group", "", "filter profiles by group prefix")
	root.AddCommand(list)

	var psProfile string
	ps := &cobra.Command{
		Use:   "ps",
		Short: "List running SSH sessions",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := load()
			if err != nil {
				return err
			}
			m := sshclient.NewRuntimeManager(cfg, nil, runtimeDir, "")
			sessions, stateErr := m.ActiveSessions(cmd.Context(), psProfile)
			if jsonMode {
				if err := outputJSON(cmd, map[string]any{"sessions": sessions, "error": stateErr}); err != nil {
					return err
				}
				return stateErr
			}
			if err := renderSessionsTable(cmd.OutOrStdout(), sessions, time.Now()); err != nil {
				return err
			}
			return stateErr
		},
	}
	ps.Flags().StringVar(&psProfile, "profile", "", "filter sessions by profile ID or group/name")
	root.AddCommand(ps)

	groups := &cobra.Command{Use: "group", Short: "Manage SSH profile groups"}
	groups.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List SSH profile groups",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := load()
			if err != nil {
				return err
			}
			list := cfg.GroupsList()
			if jsonMode {
				return outputJSON(cmd, list)
			}
			if len(list) == 0 {
				_, err := fmt.Fprintln(cmd.OutOrStdout(), "No SSH groups configured.")
				return err
			}
			for _, g := range list {
				if _, err := fmt.Fprintln(cmd.OutOrStdout(), g); err != nil {
					return err
				}
			}
			return nil
		},
	})
	groups.AddCommand(&cobra.Command{
		Use:   "add GROUP",
		Short: "Add an SSH profile group",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := loadConfig(sshclient.LoadConfigForAdd)
			if err != nil {
				return err
			}
			group, err := cfg.AddGroup(args[0])
			if err != nil {
				return err
			}
			if err := cfg.Save(); err != nil {
				return err
			}
			if jsonMode {
				return outputJSON(cmd, map[string]any{"group": group})
			}
			return nil
		},
	})
	root.AddCommand(groups)

	var addHost, addUser, addAuth, addNotes string
	var addPort int
	add := &cobra.Command{
		Use:   "add GROUP/NAME",
		Short: "Add an SSH connection profile",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := loadConfig(sshclient.LoadConfigForAdd)
			if err != nil {
				return err
			}
			if err = cfg.Add(args[0], sshclient.Profile{Host: addHost, Port: addPort, User: addUser, Auth: addAuth, Notes: addNotes}); err != nil {
				return err
			}
			if err = cfg.Save(); err != nil {
				return err
			}
			canonical, profile, _ := cfg.ResolveProfile(args[0])
			if jsonMode {
				return outputJSON(cmd, map[string]any{"id": profile.ID, "profile": canonical})
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Added %s (id: %d)\n", canonical, profile.ID)
			return err
		},
	}
	add.Flags().StringVar(&addHost, "host", "", "remote host")
	add.Flags().IntVar(&addPort, "port", sshclient.DefaultPort, "remote port")
	add.Flags().StringVar(&addUser, "user", "", "remote user")
	add.Flags().StringVar(&addAuth, "auth", "", "authentication method")
	add.Flags().StringVar(&addNotes, "notes", "", "profile notes")
	root.AddCommand(add)

	var updateHost, updateUser, updateAuth, updateNotes string
	var updatePort int
	update := &cobra.Command{
		Use:   "update PROFILE",
		Short: "Update an SSH connection profile",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := load()
			if err != nil {
				return err
			}
			canonical, _, err := cfg.ResolveProfile(args[0])
			if err != nil {
				return err
			}
			p := cfg.Connections[canonical]
			if updateHost != "" {
				p.Host = updateHost
			}
			if updateUser != "" {
				p.User = updateUser
			}
			if updateAuth != "" {
				p.Auth = updateAuth
			}
			if updatePort != 0 {
				p.Port = updatePort
			}
			if cmd.Flags().Changed("notes") {
				p.Notes = updateNotes
			}
			cfg.Connections[canonical] = p
			if err := cfg.Save(); err != nil {
				return err
			}
			if jsonMode {
				return outputJSON(cmd, map[string]any{"id": p.ID, "profile": canonical})
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Updated %s (id: %d)\n", canonical, p.ID)
			return err
		},
	}
	update.Flags().StringVar(&updateHost, "host", "", "remote host")
	update.Flags().IntVar(&updatePort, "port", 0, "remote port")
	update.Flags().StringVar(&updateUser, "user", "", "remote user")
	update.Flags().StringVar(&updateAuth, "auth", "", "authentication method")
	update.Flags().StringVar(&updateNotes, "notes", "", "profile notes")
	root.AddCommand(update)

	remove := &cobra.Command{
		Use:   "remove PROFILE",
		Short: "Remove an SSH connection profile",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := load()
			if err != nil {
				return err
			}
			canonical, err := cfg.ResolveName(args[0])
			if err != nil {
				return err
			}
			if active, _ := manager(cmd.Context(), cfg).ActiveSessions(cmd.Context(), canonical); len(active) > 0 {
				for _, x := range active {
					if x.Profile == canonical && x.Status != sshclient.StatusStopped {
						return &sshclient.Error{Code: sshclient.CodeSessionBusy, Message: "session is active", Exit: 3}
					}
				}
			}
			if err = cfg.Remove(canonical); err != nil {
				return err
			}
			if err := cfg.Save(); err != nil {
				return err
			}
			if jsonMode {
				return outputJSON(cmd, map[string]any{"removed": canonical})
			}
			return nil
		},
	}
	root.AddCommand(remove)

	// 2. Connection creation commands (profile-scoped).
	var startName string
	var startReuse, startNoForward bool
	startCmd := &cobra.Command{
		Use:   "start PROFILE",
		Short: "Start a background SSH session for a profile",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := load()
			if err != nil {
				return err
			}
			state, err := manager(cmd.Context(), cfg).StartWithOptions(cmd.Context(), args[0], sshclient.StartOptions{
				Name:      startName,
				Reuse:     startReuse,
				NoForward: startNoForward,
			})
			if err != nil {
				return err
			}
			if jsonMode {
				return outputJSON(cmd, state)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Started session %s (%s)\n", formatSessionLabel(state), state.Profile)
			return err
		},
	}
	startCmd.Flags().StringVar(&startName, "name", "", "optional alias for the new session")
	startCmd.Flags().BoolVar(&startReuse, "reuse", false, "reuse an existing active session for the profile if available")
	startCmd.Flags().BoolVar(&startNoForward, "no-forward", false, "disable configured port forwardings for this session")
	root.AddCommand(startCmd)

	var connectName string
	var connectNoForward bool
	connectCmd := &cobra.Command{
		Use:   "connect PROFILE",
		Short: "Create a new SSH session and attach an interactive terminal",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := load()
			if err != nil {
				return err
			}
			m := manager(cmd.Context(), cfg)
			state, err := m.StartWithOptions(cmd.Context(), args[0], sshclient.StartOptions{
				Name:      connectName,
				NoForward: connectNoForward,
			})
			if err != nil {
				return err
			}
			if err = m.AttachStream(cmd.Context(), state.ID, stdioStream{Reader: cmd.InOrStdin(), Writer: cmd.OutOrStdout()}, 80, 24); err != nil {
				return err
			}
			if jsonMode {
				finalState, err := m.AttachState(cmd.Context(), state.ID)
				if err != nil {
					state.Attached = false
					state.Status = sshclient.StatusStopped
					return outputJSON(cmd, state)
				}
				return outputJSON(cmd, finalState)
			}
			return nil
		},
	}
	connectCmd.Flags().StringVar(&connectName, "name", "", "optional alias for the new session")
	connectCmd.Flags().BoolVar(&connectNoForward, "no-forward", false, "disable configured port forwardings for this session")
	root.AddCommand(connectCmd)

	// 3. Session management commands (session-scoped, --profile for batch).
	attachCmd := &cobra.Command{
		Use:   "attach [SESSION]",
		Short: "Attach an interactive terminal to an existing SSH session",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := load()
			if err != nil {
				return err
			}
			m := manager(cmd.Context(), cfg)
			var target sshclient.State
			if len(args) == 0 {
				target, err = selectAttachableSession(cmd, m, jsonMode)
				if err != nil {
					return err
				}
			} else {
				target, err = resolveSessionForCLI(cmd, m, args[0], "attach", jsonMode)
				if err != nil {
					return err
				}
			}
			if err = m.AttachStream(cmd.Context(), target.ID, stdioStream{Reader: cmd.InOrStdin(), Writer: cmd.OutOrStdout()}, 80, 24); err != nil {
				return err
			}
			if jsonMode {
				finalState, err := m.AttachState(cmd.Context(), target.ID)
				if err != nil {
					target.Attached = false
					target.Status = sshclient.StatusStopped
					return outputJSON(cmd, target)
				}
				return outputJSON(cmd, finalState)
			}
			return nil
		},
	}
	root.AddCommand(attachCmd)

	detachCmd := &cobra.Command{
		Use:   "detach SESSION",
		Short: "Detach the active terminal from an SSH session",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := load()
			if err != nil {
				return err
			}
			m := manager(cmd.Context(), cfg)
			target, err := resolveSessionForCLI(cmd, m, args[0], "detach", jsonMode)
			if err != nil {
				return err
			}
			state, err := m.Detach(cmd.Context(), target.ID)
			if err != nil {
				return err
			}
			if jsonMode {
				return outputJSON(cmd, state)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Detached session %s (%s)\n", formatSessionLabel(state), state.Profile)
			return err
		},
	}
	root.AddCommand(detachCmd)

	addShutdownCommand := func(use, short string, force bool) {
		var byProfile string
		c := &cobra.Command{
			Use:   use + " [SESSION]",
			Short: short,
			Args:  cobra.MaximumNArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				if (len(args) == 0 && byProfile == "") || (len(args) > 0 && byProfile != "") {
					return &sshclient.Error{Code: sshclient.CodeConfigInvalid, Message: fmt.Sprintf("specify either a SESSION or --profile for %s", use), Exit: 2}
				}
				cfg, err := load()
				if err != nil {
					return err
				}
				m := manager(cmd.Context(), cfg)
				if byProfile != "" {
					canonical, err := cfg.ResolveName(byProfile)
					if err != nil {
						return err
					}
					var stopped []sshclient.State
					if force {
						stopped, err = m.KillByProfile(cmd.Context(), canonical)
					} else {
						stopped, err = m.StopByProfile(cmd.Context(), canonical)
					}
					if err != nil {
						return err
					}
					if jsonMode {
						return outputJSON(cmd, map[string]any{"profile": canonical, "sessions": stopped})
					}
					verb := "Stopped"
					if force {
						verb = "Killed"
					}
					_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s %d session(s) for %s\n", verb, len(stopped), canonical)
					return err
				}
				target, err := resolveSessionForCLI(cmd, m, args[0], use, jsonMode)
				if err != nil {
					return err
				}
				if force {
					err = m.Kill(cmd.Context(), target.ID)
				} else {
					err = m.Stop(cmd.Context(), target.ID)
				}
				if err != nil {
					return err
				}
				target.Attached = false
				target.Status = sshclient.StatusStopped
				if jsonMode {
					return outputJSON(cmd, target)
				}
				verb := "Stopped"
				if force {
					verb = "Killed"
				}
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s session %s (%s)\n", verb, formatSessionLabel(target), target.Profile)
				return err
			},
		}
		c.Flags().StringVar(&byProfile, "profile", "", "target all active sessions for a profile ID or group/name")
		root.AddCommand(c)
	}
	addShutdownCommand("stop", "Gracefully stop an SSH session", false)
	addShutdownCommand("kill", "Forcefully terminate an SSH session", true)

	restartCmd := &cobra.Command{
		Use:   "restart SESSION",
		Short: "Restart an SSH session",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := load()
			if err != nil {
				return err
			}
			m := manager(cmd.Context(), cfg)
			target, err := resolveSessionForCLI(cmd, m, args[0], "restart", jsonMode)
			if err != nil {
				return err
			}
			state, err := m.Restart(cmd.Context(), target.ID, false)
			if err != nil {
				return err
			}
			if jsonMode {
				return outputJSON(cmd, state)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Restarted session -> %s (%s)\n", formatSessionLabel(state), state.Profile)
			return err
		},
	}
	root.AddCommand(restartCmd)

	// 4. Remote command execution (preserves raw argument boundaries).
	execCmd := &cobra.Command{
		Use:                "exec [PROFILE | --session SESSION] -- COMMAND [ARG...]",
		Short:              "Execute a remote command over an active SSH session",
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
				return cmd.Help()
			}
			sessionRef, profileRef, commandArgs, err := parseExecCLIArgs(args)
			if err != nil {
				return err
			}
			cfg, err := load()
			if err != nil {
				return err
			}
			m := manager(cmd.Context(), cfg)
			var result sshclient.ExecResult
			if sessionRef != "" {
				target, rerr := resolveSessionForCLI(cmd, m, sessionRef, "exec", jsonMode)
				if rerr != nil {
					return rerr
				}
				result, err = m.ExecSessionArgs(cmd.Context(), target.ID, commandArgs)
			} else {
				result, err = m.ExecProfileArgs(cmd.Context(), profileRef, commandArgs)
			}
			if err != nil {
				return err
			}
			if jsonMode {
				if err = outputJSON(cmd, result); err != nil {
					return err
				}
			} else {
				if len(result.Stdout) > 0 {
					if _, err = cmd.OutOrStdout().Write(result.Stdout); err != nil {
						return err
					}
				}
				if len(result.Stderr) > 0 {
					if _, err = cmd.ErrOrStderr().Write(result.Stderr); err != nil {
						return err
					}
				}
			}
			if result.ExitCode != 0 {
				return &sshclient.Error{Code: sshclient.CodeRemoteExit, Message: fmt.Sprintf("remote command exited with status %d", result.ExitCode), Exit: result.ExitCode}
			}
			return nil
		},
	}
	root.AddCommand(execCmd)

	// 5. Credential management.
	authCmd := &cobra.Command{Use: "auth", Short: "Manage SSH credential broker cache"}
	authCmd.AddCommand(&cobra.Command{
		Use:   "status",
		Short: "Show credential broker status",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ensureBroker(cmd.Context())
			status := broker.Status()
			if jsonMode {
				return outputJSON(cmd, map[string]any{"running": true, "credentials": status})
			}
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "Broker running (%d cached credential(s))\n", len(status))
			return err
		},
	})
	var unlockProfileFlag string
	authUnlock := &cobra.Command{
		Use:   "unlock PROFILE",
		Short: "Unlock and cache credentials for a profile",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ensureBroker(cmd.Context())
			ref := unlockProfileFlag
			if len(args) == 1 {
				ref = args[0]
			}
			if strings.TrimSpace(ref) == "" {
				return &sshclient.Error{Code: sshclient.CodeCredentialRequired, Message: "profile is required", Exit: 2}
			}
			canonical := sshclient.NormalizeName(ref)
			if cfg, err := load(); err == nil {
				if resolved, rerr := cfg.ResolveName(ref); rerr == nil {
					canonical = resolved
				} else {
					return rerr
				}
			}
			if _, err := broker.Unlock(canonical); err != nil {
				return err
			}
			if jsonMode {
				return outputJSON(cmd, map[string]any{"unlocked": true, "profile": canonical})
			}
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "Unlocked credentials for %s\n", canonical)
			return err
		},
	}
	authUnlock.Flags().StringVar(&unlockProfileFlag, "profile", "", "profile to unlock (deprecated; pass PROFILE as positional argument)")
	_ = authUnlock.Flags().MarkHidden("profile")
	authCmd.AddCommand(authUnlock)

	authCmd.AddCommand(&cobra.Command{
		Use:   "lock",
		Short: "Clear all cached credentials from memory",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ensureBroker(cmd.Context())
			broker.Lock()
			if jsonMode {
				return outputJSON(cmd, map[string]any{"locked": true})
			}
			_, err := fmt.Fprintln(cmd.OutOrStdout(), "Cleared all cached SSH credentials.")
			return err
		},
	})
	authCmd.AddCommand(&cobra.Command{
		Use:   "clear PROFILE",
		Short: "Remove stored credentials for a profile",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ensureBroker(cmd.Context())
			cfg, err := load()
			if err != nil {
				return err
			}
			canonical, err := cfg.ResolveName(args[0])
			if err != nil {
				return err
			}
			if err := broker.Clear(canonical); err != nil {
				return err
			}
			if jsonMode {
				return outputJSON(cmd, map[string]any{"cleared": canonical})
			}
			return nil
		},
	})
	root.AddCommand(authCmd)
	return root
}

func parseExecCLIArgs(args []string) (sessionRef, profileRef string, commandArgs []string, err error) {
	if len(args) == 0 {
		return "", "", nil, &sshclient.Error{Code: sshclient.CodeConfigInvalid, Message: "profile or --session and a remote command are required", Exit: 2}
	}
	if args[0] == "--session" {
		if len(args) < 3 {
			return "", "", nil, &sshclient.Error{Code: sshclient.CodeConfigInvalid, Message: "--session requires a session identifier and remote command", Exit: 2}
		}
		sessionRef = args[1]
		commandArgs = args[2:]
	} else if strings.HasPrefix(args[0], "--session=") {
		sessionRef = strings.TrimPrefix(args[0], "--session=")
		if sessionRef == "" || len(args) < 2 {
			return "", "", nil, &sshclient.Error{Code: sshclient.CodeConfigInvalid, Message: "--session requires a session identifier and remote command", Exit: 2}
		}
		commandArgs = args[1:]
	} else {
		if len(args) < 2 {
			return "", "", nil, &sshclient.Error{Code: sshclient.CodeConfigInvalid, Message: "profile and a remote command are required", Exit: 2}
		}
		profileRef = args[0]
		commandArgs = args[1:]
	}
	if len(commandArgs) > 0 && commandArgs[0] == "--" {
		commandArgs = commandArgs[1:]
	}
	if len(commandArgs) == 0 {
		return "", "", nil, &sshclient.Error{Code: sshclient.CodeConfigInvalid, Message: "command is required", Exit: 2}
	}
	return sessionRef, profileRef, commandArgs, nil
}

func resolveSessionForCLI(cmd *cobra.Command, m *sshclient.RuntimeManager, ref, action string, jsonMode bool) (sshclient.State, error) {
	state, err := m.ResolveSession(ref)
	if err == nil {
		return state, nil
	}
	var typed *sshclient.Error
	if errors.As(err, &typed) && typed.Code == sshclient.CodeSessionAmbiguous && len(typed.Candidates) > 0 && sshIsInteractive(cmd, jsonMode) {
		return promptSelectSession(cmd, typed.Candidates, fmt.Sprintf("Multiple active sessions match %q. Select a target for %s:", ref, action))
	}
	return sshclient.State{}, err
}

func selectAttachableSession(cmd *cobra.Command, m *sshclient.RuntimeManager, jsonMode bool) (sshclient.State, error) {
	sessions, err := m.ActiveSessions(cmd.Context(), "")
	if err != nil && len(sessions) == 0 {
		return sshclient.State{}, err
	}
	var attachable []sshclient.State
	hasAttached := false
	for _, s := range sessions {
		if s.Attached {
			hasAttached = true
			continue
		}
		if s.Status == sshclient.StatusLost || s.Status == sshclient.StatusDraining || s.Status == sshclient.StatusStopped || s.Health == "unavailable" {
			continue
		}
		attachable = append(attachable, s)
	}
	if len(attachable) == 0 {
		if hasAttached {
			return sshclient.State{}, &sshclient.Error{Code: sshclient.CodeSessionAttached, Message: "all active sessions are already attached", Exit: 3}
		}
		return sshclient.State{}, &sshclient.Error{Code: sshclient.CodeWorkerUnavailable, Message: "no active SSH sessions available to attach", Exit: 3}
	}
	if len(attachable) == 1 {
		return attachable[0], nil
	}
	if sshIsInteractive(cmd, jsonMode) {
		return promptSelectSession(cmd, attachable, "Select an SSH session to attach:")
	}
	parts := make([]string, 0, len(attachable))
	for _, c := range attachable {
		label := sshclient.ShortID(c.ID)
		if c.Name != "" {
			label += " (" + c.Profile + ", " + c.Name + ", " + string(c.Status) + ")"
		} else {
			label += " (" + c.Profile + ", " + string(c.Status) + ")"
		}
		parts = append(parts, label)
	}
	return sshclient.State{}, &sshclient.Error{
		Code:       sshclient.CodeSessionAmbiguous,
		Message:    fmt.Sprintf("multiple attachable sessions available: %s; specify a session ID or alias", strings.Join(parts, ", ")),
		Exit:       2,
		Candidates: attachable,
	}
}

func promptSelectSession(cmd *cobra.Command, candidates []sshclient.State, header string) (sshclient.State, error) {
	out := cmd.OutOrStdout()
	now := time.Now()
	if _, err := fmt.Fprintln(out, header); err != nil {
		return sshclient.State{}, err
	}
	for i, s := range candidates {
		name := "-"
		if s.Name != "" {
			name = s.Name
		}
		uptime := formatCompactDuration(now.Sub(s.StartedAt))
		extra := ""
		if s.ExpiresAt != nil {
			extra = fmt.Sprintf(" (expires in %s)", formatCompactDuration(s.ExpiresAt.Sub(now)))
		}
		if _, err := fmt.Fprintf(out, "  %d) %s  %s  %s  %s  up %s%s\n", i+1, sshclient.ShortID(s.ID), name, s.Profile, s.Status, uptime, extra); err != nil {
			return sshclient.State{}, err
		}
	}
	if _, err := fmt.Fprint(out, "  q) Cancel\nSelect [q]: "); err != nil {
		return sshclient.State{}, err
	}
	reader := bufio.NewReader(cmd.InOrStdin())
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return sshclient.State{}, err
	}
	choice := strings.TrimSpace(line)
	if choice == "" || strings.EqualFold(choice, "q") {
		return sshclient.State{}, &sshclient.Error{Code: sshclient.CodeCancelled, Message: "selection cancelled", Exit: 130}
	}
	idx, err := strconv.Atoi(choice)
	if err != nil || idx < 1 || idx > len(candidates) {
		return sshclient.State{}, &sshclient.Error{Code: sshclient.CodeConfigInvalid, Message: fmt.Sprintf("invalid selection: %q", choice), Exit: 2}
	}
	return candidates[idx-1], nil
}

func renderProfilesTable(w io.Writer, entries []sshclient.ProfileEntry, counts map[string]int) error {
	if len(entries) == 0 {
		_, err := fmt.Fprintln(w, "No SSH profiles configured.")
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tPROFILE\tTARGET\tAUTH\tSESSIONS\tNOTES")
	for _, e := range entries {
		target := fmt.Sprintf("%s@%s:%d", e.Profile.User, e.Profile.Host, e.Profile.Port)
		auth := e.Profile.Auth
		if auth == "" {
			auth = "auto"
		}
		sess := "-"
		if n := counts[e.Name]; n > 0 {
			sess = fmt.Sprintf("%d active", n)
		}
		notes := e.Profile.Notes
		if notes == "" {
			notes = "-"
		}
		_, _ = fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\n", e.ID, e.Name, target, auth, sess, notes)
	}
	return tw.Flush()
}

func renderSessionsTable(w io.Writer, sessions []sshclient.State, now time.Time) error {
	if len(sessions) == 0 {
		_, err := fmt.Fprintln(w, "No active SSH sessions.")
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "SESSION\tNAME\tPROFILE\tSTATUS\tUPTIME\tEXPIRES\tPID")
	for _, s := range sessions {
		name := s.Name
		if name == "" {
			name = "-"
		}
		status := string(s.Status)
		if s.Health == "unavailable" {
			status = "unavailable"
		}
		uptime := "-"
		if !s.StartedAt.IsZero() {
			uptime = formatCompactDuration(now.Sub(s.StartedAt))
		}
		expires := "-"
		if s.ExpiresAt != nil {
			expires = formatCompactDuration(s.ExpiresAt.Sub(now))
		}
		pid := "-"
		if s.PID > 0 {
			pid = strconv.Itoa(s.PID)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", sshclient.ShortID(s.ID), name, s.Profile, status, uptime, expires, pid)
	}
	return tw.Flush()
}

func formatCompactDuration(d time.Duration) string {
	if d < 0 {
		return "0s"
	}
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		h := int(d.Hours())
		m := int(d.Minutes()) % 60
		if m == 0 {
			return fmt.Sprintf("%dh", h)
		}
		return fmt.Sprintf("%dh%dm", h, m)
	}
	days := int(d.Hours()) / 24
	hours := int(d.Hours()) % 24
	if hours == 0 {
		return fmt.Sprintf("%dd", days)
	}
	return fmt.Sprintf("%dd%dh", days, hours)
}

func formatSessionLabel(s sshclient.State) string {
	if s.Name != "" {
		return fmt.Sprintf("%s (%s)", sshclient.ShortID(s.ID), s.Name)
	}
	return sshclient.ShortID(s.ID)
}

type stdioStream struct {
	io.Reader
	io.Writer
}

func (stdioStream) Close() error { return nil }
