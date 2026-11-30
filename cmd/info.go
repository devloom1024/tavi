package cmd

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"tavi/internal/i18n"
	"tavi/internal/toolchain"
)

func handleInfo(cmd *cobra.Command) error {
	t := i18n.FromContext(cmd.Root().Context())
	ctx, env, dir, err := loadSharedConfig()
	if err != nil {
		return err
	}
	java, err := ctx.Java(env)
	if err != nil {
		return err
	}
	maven, err := toolchain.ResolveMaven(ctx.Project.Maven, ctx.Global, env)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s\n%s %s\n%s %s\n%s %s\n%s\n  %s %s  %s\n  %s %s  %s\n",
		styledHeader("tavi "+t.Text("Toolchain resolution")),
		styledLabel("JDK       "), selectedTool(t, java.JavaCmd, java.Source),
		styledLabel("Maven     "), selectedTool(t, maven.Home, maven.Source),
		styledLabel(t.Text("Project Dir")), dir,
		styledHeader(t.Text("Config Files:")),
		styledLabel(t.Text("Global:")+" "), ctx.GlobalPath, styledStatus(t, fileExists(ctx.GlobalPath)),
		styledLabel(t.Text("Project:")+" "), ctx.ProjectPath, styledStatus(t, fileExists(ctx.ProjectPath)),
	)
	return err
}

func selectedTool(t i18n.Translator, path, source string) string {
	if path == "" {
		return t.Text("not configured")
	}
	if source == "env" {
		source = "environment"
	}
	return fmt.Sprintf("%s [%s]", path, t.Text(source))
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
