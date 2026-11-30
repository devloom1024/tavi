package cmd

import "github.com/spf13/cobra"

func newToolchainCommand() *cobra.Command {
	root := &cobra.Command{Use: "toolchain", Short: "Manage shared JDK and Maven installations", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error { return c.Help() },
	}
	var global bool
	init := &cobra.Command{Use: "init", Short: "Initialize project selection or the user installation registry", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error { return handleInit(c, global) },
	}
	init.Flags().BoolVar(&global, "global", false, "Initialize the user registry and default versions")
	root.AddCommand(init, &cobra.Command{Use: "info", Short: "Show selected toolchains and configuration sources", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error { return handleInfo(c) },
	}, &cobra.Command{Use: "list", Short: "List registered JDK and Maven installations", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error { return handleList(c) },
	})
	return root
}
