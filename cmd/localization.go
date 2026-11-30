package cmd

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"tavi/internal/i18n"
)

func init() {
	cobra.AddTemplateFunc("taviFlagUsages", flagUsages)
	cobra.AddTemplateFunc("taviUseLine", localizedUseLine)
}

func commandTranslator(command *cobra.Command) i18n.Translator {
	return i18n.FromContext(command.Root().Context())
}

// applyLocalization translates only command metadata and installs an inherited usage
// template. It never examines arguments, output payloads or configuration.
func applyLocalization(root *cobra.Command, t i18n.Translator) {
	root.SetContext(i18n.WithTranslator(root.Context(), t))
	root.InitDefaultHelpCmd()
	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		c.InitDefaultHelpFlag()
		c.Short = t.Text(c.Short)
		c.Long = t.Text(c.Long)
		localize := func(flag *pflag.Flag) {
			if flag.Name == "help" {
				flag.Usage = t.Sprintf("help for %s", c.CommandPath())
			} else {
				flag.Usage = t.Text(flag.Usage)
			}
		}
		c.LocalNonPersistentFlags().VisitAll(localize)
		c.PersistentFlags().VisitAll(localize)
		for _, child := range c.Commands() {
			walk(child)
		}
	}
	walk(root)
	usage := root.UsageTemplate()
	for _, label := range []string{"Usage:", "Aliases:", "Examples:", "Available Commands:", "Additional Commands:", "Global Flags:", "Flags:", "Additional help topics:"} {
		usage = strings.ReplaceAll(usage, label, t.Text(label))
	}
	usage = strings.ReplaceAll(usage, `.LocalFlags.FlagUsages`, `taviFlagUsages . .LocalFlags`)
	usage = strings.ReplaceAll(usage, `.InheritedFlags.FlagUsages`, `taviFlagUsages . .InheritedFlags`)
	usage = strings.ReplaceAll(usage, `{{.UseLine}}`, `{{taviUseLine .}}`)
	usage = strings.ReplaceAll(usage, `Use "{{.CommandPath}} [command] --help" for more information about a command.`, t.Text(`Use "{{.CommandPath}} [command] --help" for more information about a command.`))
	usage = strings.ReplaceAll(usage, `[command]`, t.Text("[command]"))
	root.SetUsageTemplate(usage)
}

func localizedUseLine(command *cobra.Command) string {
	return strings.ReplaceAll(command.UseLine(), "[flags]", commandTranslator(command).Text("[flags]"))
}

func flagUsages(command *cobra.Command, flags *pflag.FlagSet) string {
	t := commandTranslator(command)
	type row struct{ name, usage string }
	var rows []row
	width := 0
	flags.VisitAll(func(flag *pflag.Flag) {
		if flag.Hidden {
			return
		}
		name := "    --" + flag.Name
		if flag.Shorthand != "" {
			name = "-" + flag.Shorthand + ", --" + flag.Name
		}
		value, usage := pflag.UnquoteUsage(flag)
		if value != "" {
			name += " " + value
		}
		if flag.DefValue != "" && flag.DefValue != "false" && flag.DefValue != "0" && flag.DefValue != "0s" && flag.DefValue != "[]" {
			value := flag.DefValue
			if flag.Value.Type() == "string" {
				value = fmt.Sprintf("%q", value)
			}
			usage += " " + t.Sprintf("(default %s)", value)
		}
		if len(name) > width {
			width = len(name)
		}
		rows = append(rows, row{name, usage})
	})
	var out strings.Builder
	for _, row := range rows {
		fmt.Fprintf(&out, "  %-*s   %s\n", width, row.name, row.usage)
	}
	return out.String()
}
