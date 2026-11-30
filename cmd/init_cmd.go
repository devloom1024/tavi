package cmd

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"tavi/internal/config"
	"tavi/internal/i18n"
	"tavi/internal/toolchain"
)

func handleInit(cmd *cobra.Command, global bool) error {
	dir, err := deps.getwd()
	if err != nil {
		return err
	}
	home := deps.userHomeDir()
	if global {
		dir = home
	} else if config.IsHome(dir, home) {
		return i18n.Errorf("run tavi toolchain init from a project directory or use --global")
	}
	if dir == "" {
		return i18n.Errorf("configuration directory is unavailable")
	}
	path := config.Path(dir, config.ToolchainFile)
	if exists, err := config.Exists(path); err != nil {
		return err
	} else if exists {
		return i18n.Errorf("configuration already exists: %s", path)
	}
	var legacy string
	if global {
		legacy, err = config.FirstExisting(config.GlobalPath(home), config.LegacyGlobalPath(home))
	} else {
		legacy, _, err = config.MavenProjectPath(dir, home)
	}
	if err != nil {
		return err
	}
	if has, err := toolchain.HasLegacySelection(legacy, global); err != nil {
		return err
	} else if has {
		return i18n.Errorf("toolchain configuration already exists in %s; migrate its toolchain fields to %s", legacy, path)
	}
	answers, err := deps.promptInit(cmd, global)
	if err != nil {
		return err
	}
	content := toolchain.RenderProject(toolchain.Project{JDK: answers.JDK, Maven: answers.Maven})
	if global {
		if (answers.JDK == "") != (answers.JDKHome == "") || (answers.Maven == "") != (answers.MavenHome == "") {
			return i18n.Errorf("each default version requires its installation path")
		}
		g := toolchain.Global{Defaults: toolchain.Defaults{JDK: answers.JDK, Maven: answers.Maven}, JDKs: map[string]string{}, Mavens: map[string]string{}}
		if answers.JDK != "" {
			g.JDKs[answers.JDK] = answers.JDKHome
		}
		if answers.Maven != "" {
			g.Mavens[answers.Maven] = answers.MavenHome
		}
		content, err = toolchain.RenderGlobal(g)
		if err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err = toolchain.WriteNew(path, content); err != nil {
		return err
	}
	_, err = fmt.Fprintln(cmd.OutOrStdout(), path)
	return err
}

func defaultPromptInit(cmd *cobra.Command, global bool) (promptAnswers, error) {
	t := i18n.FromContext(cmd.Root().Context())
	reader := bufio.NewReader(cmd.InOrStdin())
	ask := func(label string) (string, error) {
		if _, err := fmt.Fprint(cmd.OutOrStdout(), t.Text(label)); err != nil {
			return "", err
		}
		value, err := reader.ReadString('\n')
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(value), nil
	}

	answers := promptAnswers{}
	var err error
	if answers.JDK, err = ask("JDK version: "); err != nil {
		return promptAnswers{}, err
	}
	if global {
		if answers.JDKHome, err = ask("JDK home for that version: "); err != nil {
			return promptAnswers{}, err
		}
		if answers.Maven, err = ask("Default Maven version: "); err != nil {
			return promptAnswers{}, err
		}
		if answers.MavenHome, err = ask("Default Maven home: "); err != nil {
			return promptAnswers{}, err
		}
	} else {
		if answers.Maven, err = ask("Maven version: "); err != nil {
			return promptAnswers{}, err
		}
	}
	return answers, nil
}
