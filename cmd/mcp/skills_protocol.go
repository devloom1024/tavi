package mcpcli

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"tavi/internal/mcpclient"
)

func addSkillPublisher(root *cobra.Command, o *options) {
	var stdio, installMissing bool
	var server, directory string
	cmd := &cobra.Command{Use: "serve", Short: "Publish Agent Skills over MCP on stdio", Args: count(0, 0)}
	cmd.Flags().BoolVar(&stdio, "stdio", false, "Serve MCP using standard input and output")
	cmd.Flags().StringVar(&server, "server", "", "Publish skills assigned to this server")
	cmd.Flags().StringVar(&directory, "skills-dir", "", "Publish a local skill directory or collection")
	cmd.Flags().BoolVar(&installMissing, "install-missing", false, "Restore missing pinned skills before serving")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		if !stdio || (server == "") == (directory == "") {
			return invalid("serve requires --stdio and exactly one of --server or --skills-dir")
		}
		if directory != "" {
			if installMissing {
				return invalid("--install-missing requires --server")
			}
			return mcpclient.ServeSkillDirectory(cmd.Context(), directory, cmd.InOrStdin(), cmd.OutOrStdout())
		}
		cfg, err := o.loadConfig()
		if err != nil {
			return err
		}
		selected := *o
		selected.config = cfg.Path
		library, err := selected.skillLibrary(false)
		if err != nil {
			return err
		}
		if installMissing {
			ctx, cancel := context.WithTimeout(cmd.Context(), o.timeout)
			_, err := library.Install(ctx, server)
			cancel()
			if err != nil {
				return err
			}
		}
		return library.Serve(cmd.Context(), server, cmd.InOrStdin(), cmd.OutOrStdout())
	}
	root.AddCommand(cmd)
}

func (o options) skillConnection(ctx context.Context, server string, global bool) (mcpclient.Connection, mcpclient.Resolved, error) {
	if global {
		library, err := o.skillLibrary(true)
		if err != nil {
			return nil, mcpclient.Resolved{}, err
		}
		o.config = library.ConfigPath
	}
	cfg, p, err := o.load()
	if err != nil {
		return nil, mcpclient.Resolved{}, err
	}
	r, err := o.resolve(cfg, server)
	if err != nil {
		return nil, mcpclient.Resolved{}, err
	}
	conn, err := p.Acquire(ctx, r)
	return conn, r, err
}

func (o options) listPublishedSkills(cmd *cobra.Command, ctx context.Context, server string, global bool) error {
	conn, _, err := o.skillConnection(ctx, server, global)
	if err != nil {
		return err
	}
	defer conn.Close()
	summaries, err := mcpclient.ListSkillSummaries(ctx, conn)
	if err != nil {
		return err
	}
	if o.json {
		return writeJSON(cmd.OutOrStdout(), struct {
			Server string                   `json:"server"`
			Skills []mcpclient.SkillSummary `json:"skills"`
		}{server, summaries})
	}
	for _, summary := range summaries {
		if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\n", summary.Name, summary.URI, summary.Description); err != nil {
			return err
		}
	}
	return nil
}

func readSkillManifest(ctx context.Context, conn mcpclient.Connection, origin mcpclient.Resolved, selector string) (mcpclient.SkillManifest, mcpclient.SkillSummary, error) {
	entry, err := mcpclient.FindSkillEntry(ctx, conn, selector)
	if err != nil {
		return mcpclient.SkillManifest{}, mcpclient.SkillSummary{}, err
	}
	manifest, err := mcpclient.ValidateSkillManifest(origin, entry)
	return manifest, entry.Summary(), err
}

func (o options) showPublishedSkill(cmd *cobra.Command, ctx context.Context, server, selector string, global bool) error {
	conn, origin, err := o.skillConnection(ctx, server, global)
	if err != nil {
		return err
	}
	defer conn.Close()
	manifest, summary, err := readSkillManifest(ctx, conn, origin, selector)
	if err != nil {
		return err
	}
	file, err := manifest.Read(ctx, conn, "SKILL.md")
	if err != nil {
		return err
	}
	files := make([]string, 0, len(manifest.Files)-1)
	for name := range manifest.Files {
		if name != "SKILL.md" {
			files = append(files, name)
		}
	}
	sort.Strings(files)
	if o.json {
		return writeJSON(cmd.OutOrStdout(), struct {
			mcpclient.SkillSummary
			Server   string   `json:"server"`
			Revision string   `json:"revision"`
			Markdown string   `json:"markdown"`
			Files    []string `json:"files"`
		}{summary, server, manifest.Revision, string(file.Data), files})
	}
	if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%s\nServer: %s\nRevision: %s\n", summary.URI, server, manifest.Revision); err != nil {
		return err
	}
	if len(files) != 0 {
		if _, err := fmt.Fprintf(cmd.OutOrStdout(), "Files: %s\n", strings.Join(files, ", ")); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "\n%s", file.Data)
	return err
}

func (o options) readPublishedSkill(cmd *cobra.Command, ctx context.Context, server, selector, filename, revision string, global bool) error {
	conn, origin, err := o.skillConnection(ctx, server, global)
	if err != nil {
		return err
	}
	defer conn.Close()
	manifest, summary, err := readSkillManifest(ctx, conn, origin, selector)
	if err != nil {
		return err
	}
	if revision != manifest.Revision {
		return &mcpclient.Error{Code: "SKILL_CHANGED", Message: "skill revision changed; run tavi mcp skills show again", Exit: 3}
	}
	file, err := manifest.Read(ctx, conn, filename)
	if err != nil {
		return err
	}
	if o.json {
		data := map[string]any{"server": server, "uri": summary.URI, "path": filename, "mimeType": file.MIMEType, "revision": revision}
		if utf8.Valid(file.Data) {
			data["text"] = string(file.Data)
		} else {
			data["blob"] = file.Data
		}
		return writeJSON(cmd.OutOrStdout(), data)
	}
	_, err = cmd.OutOrStdout().Write(file.Data)
	return err
}
