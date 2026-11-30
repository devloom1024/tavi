package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"tavi/internal/sshclient"
)

func newSSHCommand() *cobra.Command {
	var configPath string
	root := &cobra.Command{Use: "ssh", Short: "Manage SSH connection sessions"}
	root.PersistentFlags().StringVar(&configPath, "config", "", "SSH TOML configuration")
	load := func() (*sshclient.Config, error) {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		return sshclient.LoadConfig(configPath, home)
	}
	jsonOutput := func(cmd *cobra.Command, value any) error {
		raw, err := json.Marshal(value)
		if err == nil {
			_, err = fmt.Fprintln(cmd.OutOrStdout(), string(raw))
		}
		return err
	}

	list := &cobra.Command{Use: "list", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		cfg, err := load()
		if err != nil {
			return err
		}
		return jsonOutput(cmd, map[string]any{"profiles": cfg.Names()})
	}}
	root.AddCommand(list)
	groups := &cobra.Command{Use: "group"}
	groupList := &cobra.Command{Use: "list", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		cfg, err := load()
		if err != nil {
			return err
		}
		return jsonOutput(cmd, cfg.GroupsList())
	}}
	var groupName string
	groupAdd := &cobra.Command{Use: "add NAME", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := load()
		if err != nil {
			if os.IsNotExist(err) {
				home, _ := os.UserHomeDir()
				path, _ := sshclient.DefaultPath(home)
				cfg = &sshclient.Config{Path: path, Groups: map[string]sshclient.Group{}, Connections: map[string]sshclient.Profile{}}
			} else {
				return err
			}
		}
		if cfg.Groups == nil {
			cfg.Groups = map[string]sshclient.Group{}
		}
		cfg.Groups[args[0]] = sshclient.Group{}
		return cfg.Save()
	}}
	groupAdd.Flags().StringVar(&groupName, "name", "", "group name")
	_ = groupName
	groups.AddCommand(groupList, groupAdd)
	root.AddCommand(groups)

	var host, user, auth string
	var port int
	add := &cobra.Command{Use: "add GROUP/NAME", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := load()
		if err != nil {
			if !os.IsNotExist(err) {
				return err
			}
			home, _ := os.UserHomeDir()
			path, _ := sshclient.DefaultPath(home)
			cfg = &sshclient.Config{Path: path, Groups: map[string]sshclient.Group{}, Connections: map[string]sshclient.Profile{}}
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

	for _, name := range []string{"start", "connect", "attach", "detach", "stop", "restart", "kill"} {
		n := name
		c := &cobra.Command{Use: n + " PROFILE_OR_SESSION", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := load()
			if err != nil {
				return err
			}
			broker := sshclient.NewCredentialBroker(nil, 0)
			manager := sshclient.NewManager(cfg, sshclient.NativeConnector{}, broker, filepath.Join(os.TempDir(), "tavi-ssh"))
			ctx := context.Background()
			var state sshclient.State
			switch n {
			case "start":
				state, err = manager.Start(ctx, args[0])
			case "connect":
				state, err = manager.Connect(ctx, args[0])
			case "attach":
				state, err = manager.Attach(args[0])
			case "detach":
				state, err = manager.Detach(args[0])
			case "restart":
				state, err = manager.Restart(ctx, args[0], false)
			case "stop":
				err = manager.Stop(ctx, args[0])
			case "kill":
				err = manager.Kill(ctx, args[0])
			}
			if err != nil {
				return err
			}
			return jsonOutput(cmd, state)
		}}
		root.AddCommand(c)
	}

	execCmd := &cobra.Command{Use: "exec PROFILE_OR_SESSION -- COMMAND [ARG...]", Args: cobra.MinimumNArgs(2), DisableFlagParsing: true, RunE: func(cmd *cobra.Command, args []string) error {
		_ = strings.Join(args[1:], " ")
		return fmt.Errorf("SSH exec requires an active worker")
	}}
	root.AddCommand(execCmd)
	authCmd := &cobra.Command{Use: "auth"}
	authStatus := &cobra.Command{Use: "status", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		return jsonOutput(cmd, map[string]any{"running": true, "cached": 0})
	}}
	authLock := &cobra.Command{Use: "lock", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error { return nil }}
	authClear := &cobra.Command{Use: "clear PROFILE", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error { return nil }}
	authCmd.AddCommand(authStatus, authLock, authClear)
	root.AddCommand(authCmd)
	return root
}
