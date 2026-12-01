package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"tavi/internal/sshclient"
)

func newSSHCommand() *cobra.Command {
	var configPath string
	var jsonMode bool
	runtimeDir := os.Getenv("TAVI_SSH_RUNTIME_DIR")
	if runtimeDir == "" {
		runtimeDir = filepath.Join(os.TempDir(), "tavi-ssh")
	}
	broker := sshclient.NewRemoteCredentialBroker(sshclient.SystemKeychain{}, 0, runtimeDir)
	ensureBroker := func(ctx context.Context) {
		if strings.HasSuffix(os.Args[0], ".test") {
			return
		}
		binary, _ := os.Executable()
		_ = sshclient.EnsureCredentialBroker(ctx, runtimeDir, binary)
	}
	root := &cobra.Command{Use: "ssh", Short: "Manage SSH connection sessions"}
	root.PersistentFlags().StringVar(&configPath, "config", "", "SSH TOML configuration")
	root.PersistentFlags().BoolVar(&jsonMode, "json", false, "Output structured JSON")
	load := func() (*sshclient.Config, error) {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		return sshclient.LoadConfig(configPath, home)
	}
	loadOrCreate := func() (*sshclient.Config, error) {
		cfg, err := load()
		if err == nil {
			return cfg, nil
		}
		if !os.IsNotExist(err) {
			return nil, err
		}
		home, e := os.UserHomeDir()
		if e != nil {
			return nil, e
		}
		path, e := sshclient.DefaultPath(home)
		if e != nil {
			return nil, e
		}
		return &sshclient.Config{Path: path, Groups: map[string]sshclient.Group{}, Connections: map[string]sshclient.Profile{}}, nil
	}
	manager := func(ctx context.Context, cfg *sshclient.Config) *sshclient.RuntimeManager {
		ensureBroker(ctx)
		return sshclient.NewRuntimeManager(cfg, broker, os.Getenv("TAVI_SSH_RUNTIME_DIR"), "")
	}
	output := func(cmd *cobra.Command, value any) error {
		if !jsonMode {
			_, err := fmt.Fprintln(cmd.OutOrStdout(), value)
			return err
		}
		data, err := json.Marshal(value)
		if err == nil {
			_, err = fmt.Fprintln(cmd.OutOrStdout(), string(data))
		}
		return err
	}

	list := &cobra.Command{Use: "list", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		cfg, err := load()
		if err != nil {
			return err
		}
		sessions, stateErr := manager(cmd.Context(), cfg).List(cmd.Context())
		if err := output(cmd, map[string]any{"profiles": cfg.Names(), "sessions": sessions, "error": stateErr}); err != nil {
			return err
		}
		return stateErr
	}}
	root.AddCommand(list)
	groups := &cobra.Command{Use: "group"}
	groups.AddCommand(&cobra.Command{Use: "list", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		cfg, err := load()
		if err != nil {
			return err
		}
		return output(cmd, cfg.GroupsList())
	}})
	var groupName string
	groupAdd := &cobra.Command{Use: "add NAME", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := loadOrCreate()
		if err != nil {
			return err
		}
		if cfg.Groups == nil {
			cfg.Groups = map[string]sshclient.Group{}
		}
		cfg.Groups[args[0]] = sshclient.Group{}
		return cfg.Save()
	}}
	groupAdd.Flags().StringVar(&groupName, "name", "", "group name")
	groups.AddCommand(groupAdd)
	root.AddCommand(groups)

	var host, user, auth string
	var port int
	add := &cobra.Command{Use: "add GROUP/NAME", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := loadOrCreate()
		if err != nil {
			return err
		}
		if err = cfg.Add(args[0], sshclient.Profile{Host: host, Port: port, User: user, Auth: auth}); err != nil {
			return err
		}
		return cfg.Save()
	}}
	add.Flags().StringVar(&host, "host", "", "remote host")
	add.Flags().IntVar(&port, "port", sshclient.DefaultPort, "remote port")
	add.Flags().StringVar(&user, "user", "", "remote user")
	add.Flags().StringVar(&auth, "auth", "", "authentication method")
	root.AddCommand(add)

	update := &cobra.Command{Use: "update GROUP/NAME", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := load()
		if err != nil {
			return err
		}
		if _, err = cfg.Profile(args[0]); err != nil {
			return err
		}
		p := cfg.Connections[sshclient.NormalizeName(args[0])]
		if host != "" {
			p.Host = host
		}
		if user != "" {
			p.User = user
		}
		if auth != "" {
			p.Auth = auth
		}
		if port != 0 {
			p.Port = port
		}
		cfg.Connections[sshclient.NormalizeName(args[0])] = p
		return cfg.Save()
	}}
	update.Flags().StringVar(&host, "host", "", "remote host")
	update.Flags().IntVar(&port, "port", 0, "remote port")
	update.Flags().StringVar(&user, "user", "", "remote user")
	update.Flags().StringVar(&auth, "auth", "", "authentication method")
	root.AddCommand(update)
	remove := &cobra.Command{Use: "remove GROUP/NAME", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := load()
		if err != nil {
			return err
		}
		if s, _ := manager(cmd.Context(), cfg).List(cmd.Context()); len(s) > 0 {
			for _, x := range s {
				if x.Profile == sshclient.NormalizeName(args[0]) && x.Status != sshclient.StatusStopped {
					return &sshclient.Error{Code: sshclient.CodeSessionBusy, Message: "session is active", Exit: 3}
				}
			}
		}
		if err = cfg.Remove(args[0]); err != nil {
			return err
		}
		return cfg.Save()
	}}
	root.AddCommand(remove)

	for _, name := range []string{"start", "connect", "attach", "detach", "stop", "restart", "kill"} {
		n := name
		c := &cobra.Command{Use: n + " PROFILE_OR_SESSION", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := load()
			if err != nil {
				return err
			}
			m := manager(cmd.Context(), cfg)
			var state sshclient.State
			switch n {
			case "start":
				state, err = m.Start(cmd.Context(), args[0])
			case "connect":
				state, err = m.Start(cmd.Context(), args[0])
				if err == nil {
					err = m.AttachStream(cmd.Context(), state.ID, stdioStream{Reader: cmd.InOrStdin(), Writer: cmd.OutOrStdout()}, 80, 24)
				}
			case "attach":
				state, err = m.AttachState(cmd.Context(), args[0])
				if err == nil {
					err = m.AttachStream(cmd.Context(), state.ID, stdioStream{Reader: cmd.InOrStdin(), Writer: cmd.OutOrStdout()}, 80, 24)
				}
			case "detach":
				state, err = m.Detach(cmd.Context(), args[0])
			case "restart":
				state, err = m.Restart(cmd.Context(), args[0], false)
			case "stop":
				err = m.Stop(cmd.Context(), args[0])
			case "kill":
				err = m.Kill(cmd.Context(), args[0])
			}
			if err != nil {
				return err
			}
			return output(cmd, state)
		}}
		root.AddCommand(c)
	}
	execCmd := &cobra.Command{Use: "exec PROFILE_OR_SESSION -- COMMAND [ARG...]", Args: cobra.MinimumNArgs(2), DisableFlagParsing: true, RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := load()
		if err != nil {
			return err
		}
		commandArgs := args[1:]
		if len(commandArgs) > 0 && commandArgs[0] == "--" {
			commandArgs = commandArgs[1:]
		}
		result, err := manager(cmd.Context(), cfg).ExecArgs(cmd.Context(), args[0], commandArgs)
		if err != nil {
			return err
		}
		if err = output(cmd, result); err != nil {
			return err
		}
		if result.ExitCode != 0 {
			return &sshclient.Error{Code: sshclient.CodeRemoteExit, Message: fmt.Sprintf("remote command exited with status %d", result.ExitCode), Exit: result.ExitCode}
		}
		return nil
	}}
	root.AddCommand(execCmd)

	authCmd := &cobra.Command{Use: "auth"}
	authCmd.AddCommand(&cobra.Command{Use: "status", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		ensureBroker(cmd.Context())
		return output(cmd, map[string]any{"running": true, "credentials": broker.Status()})
	}})
	var unlockProfile string
	authUnlock := &cobra.Command{Use: "unlock", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		ensureBroker(cmd.Context())
		if unlockProfile == "" {
			return &sshclient.Error{Code: sshclient.CodeCredentialRequired, Message: "--profile is required", Exit: 2}
		}
		if _, err := broker.Unlock(unlockProfile); err != nil {
			return err
		}
		return output(cmd, map[string]any{"unlocked": true, "profile": unlockProfile})
	}}
	authUnlock.Flags().StringVar(&unlockProfile, "profile", "", "profile to unlock")
	authCmd.AddCommand(authUnlock)
	authCmd.AddCommand(&cobra.Command{Use: "lock", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		ensureBroker(cmd.Context())
		broker.Lock()
		return output(cmd, map[string]any{"locked": true})
	}})
	authCmd.AddCommand(&cobra.Command{Use: "clear PROFILE", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		ensureBroker(cmd.Context())
		cfg, err := load()
		if err != nil {
			return err
		}
		if _, err = cfg.Profile(args[0]); err != nil {
			return err
		}
		return broker.Clear(args[0])
	}})
	root.AddCommand(authCmd)
	return root
}

type stdioStream struct {
	io.Reader
	io.Writer
}

func (stdioStream) Close() error { return nil }
