package mcpcli

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"tavi/internal/mcpclient"
)

func addSkills(root *cobra.Command, configPath *string) {
	group := &cobra.Command{Use: "skills", Short: "Manage skills published by an MCP server profile", Args: count(0, 0)}
	var profile, selected, ref string
	var jsonOutput bool
	group.PersistentFlags().StringVar(&profile, "profile", "", "MCP server profile")
	group.PersistentFlags().BoolVar(&jsonOutput, "json", false, "Output structured JSON")
	_ = group.MarkPersistentFlagRequired("profile")

	command := func(use, short string, nargs int, run func(context.Context, *mcpclient.SkillLibrary, []string) (any, error)) *cobra.Command {
		cmd := &cobra.Command{Use: use, Short: short, Args: count(nargs, nargs)}
		cmd.RunE = func(cmd *cobra.Command, args []string) error {
			if profile == "" {
				return invalid("--profile requires a name")
			}
			cfg, home, err := loadServerConfig(*configPath)
			if err != nil {
				return err
			}
			library, err := mcpclient.OpenSkillLibrary(cfg, home)
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 120*time.Second)
			defer cancel()
			result, err := run(ctx, library, args)
			if err != nil {
				return err
			}
			if jsonOutput {
				return writeJSON(cmd.OutOrStdout(), result)
			}
			switch records := result.(type) {
			case []mcpclient.SkillRegistration:
				for _, record := range records {
					if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\n", record.Name, record.Source.Source, record.Source.Digest); err != nil {
						return err
					}
				}
			case mcpclient.SkillRegistration:
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\n", records.Name, records.Source.Source, records.Source.Digest)
			default:
				_, err = fmt.Fprintln(cmd.OutOrStdout(), args[0])
			}
			return err
		}
		group.AddCommand(cmd)
		return cmd
	}

	add := command("add <source>", "Import and assign a skill from a local directory or Git", 1, func(ctx context.Context, library *mcpclient.SkillLibrary, args []string) (any, error) {
		return library.Add(ctx, args[0], selected, ref, profile)
	})
	add.Flags().StringVar(&selected, "skill", "", "Select a skill by name or repository path")
	add.Flags().StringVar(&ref, "ref", "", "Track a Git branch, tag or commit")
	command("list", "List skills and locked versions for the profile", 0, func(ctx context.Context, library *mcpclient.SkillLibrary, _ []string) (any, error) {
		return library.List(ctx, profile)
	})
	command("install", "Restore the profile's skills from the lock file", 0, func(ctx context.Context, library *mcpclient.SkillLibrary, _ []string) (any, error) {
		return library.Install(ctx, profile)
	})
	command("update <skill>", "Fetch and lock a new version for the profile", 1, func(ctx context.Context, library *mcpclient.SkillLibrary, args []string) (any, error) {
		return library.Update(ctx, profile, args[0])
	})
	command("remove <skill>", "Remove a skill assignment and lock from the profile", 1, func(ctx context.Context, library *mcpclient.SkillLibrary, args []string) (any, error) {
		err := library.Remove(ctx, profile, args[0])
		return map[string]string{"profile": profile, "removed": args[0]}, err
	})
	root.AddCommand(group)
}
