package mcpcli

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"tavi/internal/mcpclient"
)

func (o options) skillLibrary(global bool) (*mcpclient.SkillLibrary, error) {
	dir, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return mcpclient.OpenSkillLibrary(o.config, global, dir, home)
}

func addSkills(root *cobra.Command, o *options) {
	group := &cobra.Command{Use: "skills", Short: "Install and read MCP skills", Args: count(0, 0)}
	var global bool
	group.PersistentFlags().BoolVarP(&global, "global", "g", false, "Use the user-level skill configuration")
	newCommand := func(use, short string, nargs int, run func(*cobra.Command, context.Context, []string) error) *cobra.Command {
		command := &cobra.Command{Use: use, Short: short, Args: count(nargs, nargs)}
		command.RunE = func(cmd *cobra.Command, args []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), o.timeout)
			defer cancel()
			return run(cmd, ctx, args)
		}
		group.AddCommand(command)
		return command
	}

	var selected, ref, assign string
	add := newCommand("add <source>", "Import a skill from a local directory or Git", 1, func(cmd *cobra.Command, ctx context.Context, args []string) error {
		library, err := o.skillLibrary(global)
		if err != nil {
			return err
		}
		record, err := library.Add(ctx, args[0], selected, ref, assign)
		if err != nil {
			return err
		}
		return printSkillRegistrations(cmd, o.json, library.ConfigPath, []mcpclient.SkillRegistration{record})
	})
	add.Flags().StringVar(&selected, "skill", "", "Select a skill by name or repository path")
	add.Flags().StringVar(&ref, "ref", "", "Track a Git branch, tag or commit")
	add.Flags().StringVar(&assign, "server", "", "Assign the skill to a Tavi publisher")

	var installServer string
	install := newCommand("install", "Restore skills from the lock file", 0, func(cmd *cobra.Command, ctx context.Context, _ []string) error {
		library, err := o.skillLibrary(global)
		if err != nil {
			return err
		}
		records, err := library.Install(ctx, installServer)
		if err != nil {
			return err
		}
		return printSkillRegistrations(cmd, o.json, library.ConfigPath, records)
	})
	install.Flags().StringVar(&installServer, "server", "", "Restore only the skills assigned to this server")

	newCommand("update <skill>", "Fetch and lock the current version of a skill", 1, func(cmd *cobra.Command, ctx context.Context, args []string) error {
		library, err := o.skillLibrary(global)
		if err != nil {
			return err
		}
		record, err := library.Update(ctx, args[0])
		if err != nil {
			return err
		}
		return printSkillRegistrations(cmd, o.json, library.ConfigPath, []mcpclient.SkillRegistration{record})
	})

	for _, action := range []string{"enable", "disable", "remove"} {
		var server string
		command := newCommand(action+" <skill>", map[string]string{
			"enable": "Assign a registered skill to a server", "disable": "Unassign a skill from a server",
			"remove": "Remove an unused skill registration",
		}[action], 1, func(cmd *cobra.Command, ctx context.Context, args []string) error {
			library, err := o.skillLibrary(global)
			if err != nil {
				return err
			}
			if action == "remove" {
				err = library.Remove(ctx, args[0])
			} else {
				err = library.Bind(ctx, server, args[0], action == "enable")
			}
			if err != nil {
				return err
			}
			return printSkillAction(cmd, o.json, action, library.ConfigPath, server, args[0])
		})
		if action != "remove" {
			command.Flags().StringVar(&server, "server", "", "Select the Tavi skill publisher")
			_ = command.MarkFlagRequired("server")
		}
	}
	var listServer string
	list := newCommand("list", "List registered skills or skills published by an MCP server", 0, func(cmd *cobra.Command, ctx context.Context, _ []string) error {
		if listServer != "" {
			return o.listPublishedSkills(cmd, ctx, listServer, global)
		}
		library, err := o.skillLibrary(global)
		if err != nil {
			return err
		}
		records, err := library.List(ctx)
		if err != nil {
			return err
		}
		return printSkillRegistrations(cmd, o.json, library.ConfigPath, records)
	})
	list.Flags().StringVar(&listServer, "server", "", "List the skills published by this server")

	var showServer, readServer, revision string
	show := newCommand("show <name-or-uri>", "Read and verify the main skill instructions", 1, func(cmd *cobra.Command, ctx context.Context, args []string) error {
		return o.showPublishedSkill(cmd, ctx, showServer, args[0], global)
	})
	show.Flags().StringVar(&showServer, "server", "", "Select the originating MCP server")
	_ = show.MarkFlagRequired("server")
	read := newCommand("read <name-or-uri> <path>", "Read and verify a file from a skill revision", 2, func(cmd *cobra.Command, ctx context.Context, args []string) error {
		return o.readPublishedSkill(cmd, ctx, readServer, args[0], args[1], revision, global)
	})
	read.Flags().StringVar(&readServer, "server", "", "Select the originating MCP server")
	read.Flags().StringVar(&revision, "revision", "", "Use the revision returned by skills show")
	_ = read.MarkFlagRequired("server")
	_ = read.MarkFlagRequired("revision")
	root.AddCommand(group)
}

func printSkillRegistrations(cmd *cobra.Command, jsonOutput bool, configPath string, records []mcpclient.SkillRegistration) error {
	if jsonOutput {
		return writeJSON(cmd.OutOrStdout(), struct {
			Config string                        `json:"config"`
			Skills []mcpclient.SkillRegistration `json:"skills"`
		}{configPath, records})
	}
	if _, err := fmt.Fprintln(cmd.OutOrStdout(), configPath); err != nil {
		return err
	}
	for _, item := range records {
		if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\n", item.Name, item.Source.Source, strings.Join(item.Servers, ", ")); err != nil {
			return err
		}
	}
	return nil
}

func printSkillAction(cmd *cobra.Command, jsonOutput bool, action, configPath, server, name string) error {
	if jsonOutput {
		return writeJSON(cmd.OutOrStdout(), map[string]string{"action": action, "config": configPath, "server": server, "skill": name})
	}
	_, err := fmt.Fprintln(cmd.OutOrStdout(), action, name, server, configPath)
	return err
}
