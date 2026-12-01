package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"tavi/internal/logging"
)

func newLogsCommand() *cobra.Command {
	root := &cobra.Command{Use: "logs", Short: "Configure and inspect Tavi logs", Args: cobra.NoArgs}
	root.RunE = func(cmd *cobra.Command, _ []string) error { return cmd.Help() }
	root.AddCommand(newLogsViewCommand(), newLogsFollowCommand(), newLogsConfigCommand())
	return root
}

type logQueryFlags struct {
	since, until, level, component, command, requestID, sessionID string
	jsonOutput                                                    bool
	limit                                                         int
}

func (f *logQueryFlags) query() (logging.Query, error) {
	since, err := parseLogTime(f.since, false)
	if err != nil {
		return logging.Query{}, fmt.Errorf("invalid --since: %w", err)
	}
	until, err := parseLogTime(f.until, true)
	if err != nil {
		return logging.Query{}, fmt.Errorf("invalid --until: %w", err)
	}
	if f.level != "" {
		switch strings.ToLower(f.level) {
		case "debug", "info", "warn", "error":
		default:
			return logging.Query{}, fmt.Errorf("invalid log level %q", f.level)
		}
	}
	if f.limit < 0 {
		return logging.Query{}, fmt.Errorf("--limit must be non-negative")
	}
	return logging.Query{Since: since, Until: until, Level: f.level, Component: f.component, Command: f.command, RequestID: f.requestID, SessionID: f.sessionID, Limit: f.limit}, nil
}

func addLogQueryFlags(cmd *cobra.Command, flags *logQueryFlags) {
	cmd.Flags().StringVar(&flags.since, "since", "", "show logs since a duration or RFC3339 time")
	cmd.Flags().StringVar(&flags.until, "until", "", "show logs until an RFC3339 time")
	cmd.Flags().StringVar(&flags.level, "level", "", "minimum level: debug, info, warn, error")
	cmd.Flags().StringVar(&flags.component, "component", "", "filter by component")
	cmd.Flags().StringVar(&flags.command, "command", "", "filter by command")
	cmd.Flags().StringVar(&flags.requestID, "request-id", "", "filter by request ID")
	cmd.Flags().StringVar(&flags.sessionID, "session-id", "", "filter by session ID")
	cmd.Flags().IntVar(&flags.limit, "limit", 100, "maximum records to show; 0 means unlimited")
	cmd.Flags().BoolVar(&flags.jsonOutput, "json", false, "output JSON Lines")
}

func newLogsViewCommand() *cobra.Command {
	var flags logQueryFlags
	cmd := &cobra.Command{Use: "view", Short: "View historical logs", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		loaded, err := loadLogConfig()
		if err != nil {
			return err
		}
		query, err := flags.query()
		if err != nil {
			return err
		}
		records, readErr := logging.Read(logDirectory(loaded), query)
		if err := writeLogRecords(cmd.OutOrStdout(), records, flags.jsonOutput); err != nil {
			return err
		}
		return readErr
	}}
	addLogQueryFlags(cmd, &flags)
	return cmd
}

func newLogsFollowCommand() *cobra.Command {
	var flags logQueryFlags
	cmd := &cobra.Command{Use: "follow", Short: "Follow new log records", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		loaded, err := loadLogConfig()
		if err != nil {
			return err
		}
		query, err := flags.query()
		if err != nil {
			return err
		}
		return logging.Follow(cmd.Context(), logDirectory(loaded), query, func(record logging.Record) error {
			return writeLogRecord(cmd.OutOrStdout(), record, flags.jsonOutput)
		})
	}}
	addLogQueryFlags(cmd, &flags)
	return cmd
}

func newLogsConfigCommand() *cobra.Command {
	root := &cobra.Command{Use: "config", Short: "Show or change logging configuration", Args: cobra.NoArgs}
	root.RunE = func(cmd *cobra.Command, _ []string) error { return showLogConfig(cmd.OutOrStdout(), false) }
	show := &cobra.Command{Use: "show", Short: "Show effective logging configuration", Args: cobra.NoArgs}
	show.Flags().Bool("json", false, "output JSON")
	show.RunE = func(cmd *cobra.Command, _ []string) error {
		jsonMode, _ := cmd.Flags().GetBool("json")
		return showLogConfig(cmd.OutOrStdout(), jsonMode)
	}
	root.AddCommand(
		show,
		newLogsConfigSetCommand(),
		&cobra.Command{Use: "reset", Short: "Reset logging configuration to defaults", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
			home, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			return logging.Save(home, logging.DefaultConfig())
		}},
	)
	return root
}

func newLogsConfigSetCommand() *cobra.Command {
	return &cobra.Command{Use: "set KEY VALUE", Short: "Set a logging configuration value", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		loaded, err := logging.LoadPersistent(home)
		if err != nil {
			return err
		}
		cfg := loaded.Config
		switch args[0] {
		case "enabled":
			cfg.Enabled, err = strconv.ParseBool(args[1])
		case "level":
			cfg.Level = strings.ToLower(args[1])
		case "directory":
			cfg.Directory = args[1]
		case "retention-days":
			cfg.RetentionDays, err = strconv.Atoi(args[1])
		case "max-file-size-mb":
			cfg.MaxFileSizeMB, err = strconv.Atoi(args[1])
		case "max-files":
			cfg.MaxFiles, err = strconv.Atoi(args[1])
		case "format":
			cfg.Format = args[1]
		default:
			return fmt.Errorf("unsupported logging configuration key %q", args[0])
		}
		if err != nil {
			return fmt.Errorf("invalid value for %s: %w", args[0], err)
		}
		if err := logging.Save(home, cfg); err != nil {
			return err
		}
		return showLogConfig(cmd.OutOrStdout(), false)
	}}
}

func loadLogConfig() (logging.LoadedConfig, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return logging.LoadedConfig{}, err
	}
	return logging.Load(home)
}

func logDirectory(loaded logging.LoadedConfig) string {
	if loaded.Config.Directory != "" {
		return loaded.Config.Directory
	}
	home, _ := os.UserHomeDir()
	return logging.DefaultDirectory(home)
}

func showLogConfig(w io.Writer, jsonMode bool) error {
	loaded, err := loadLogConfig()
	if err != nil {
		return err
	}
	value := map[string]any{"config_path": loaded.Path, "source": loaded.Source, "directory": logDirectory(loaded), "config": loaded.Config}
	if jsonMode {
		return json.NewEncoder(w).Encode(value)
	}
	_, err = fmt.Fprintf(w, "config_path: %s\nsource: %s\ndirectory: %s\nenabled: %t\nlevel: %s\nformat: %s\nretention_days: %d\nmax_file_size_mb: %d\nmax_files: %d\n", loaded.Path, loaded.Source, logDirectory(loaded), loaded.Config.Enabled, loaded.Config.Level, loaded.Config.Format, loaded.Config.RetentionDays, loaded.Config.MaxFileSizeMB, loaded.Config.MaxFiles)
	return err
}

func parseLogTime(value string, end bool) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
	}
	if duration, err := time.ParseDuration(value); err == nil {
		if end {
			return time.Now().Add(duration), nil
		}
		return time.Now().Add(-duration), nil
	}
	return time.Parse(time.RFC3339, value)
}

func writeLogRecords(w io.Writer, records []logging.Record, jsonMode bool) error {
	for _, record := range records {
		if err := writeLogRecord(w, record, jsonMode); err != nil {
			return err
		}
	}
	return nil
}

func writeLogRecord(w io.Writer, record logging.Record, jsonMode bool) error {
	if jsonMode {
		return json.NewEncoder(w).Encode(record)
	}
	profile := ""
	if record.Attributes != nil {
		if value, ok := record.Attributes["profile"].(string); ok {
			profile = " profile=" + value
		}
	}
	_, err := fmt.Fprintf(w, "%s %-5s %-18s %-28s %s%s", record.Timestamp.Local().Format(time.RFC3339), record.Level, record.Component, record.Event, record.Message, profile)
	if record.DurationMS > 0 {
		_, _ = fmt.Fprintf(w, " duration_ms=%d", record.DurationMS)
	}
	if record.Error != nil {
		_, _ = fmt.Fprintf(w, " code=%s", record.Error.Code)
	}
	_, err2 := fmt.Fprintln(w)
	if err != nil {
		return err
	}
	return err2
}
