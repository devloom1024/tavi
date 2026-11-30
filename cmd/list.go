package cmd

import (
	"fmt"
	"os"
	"sort"

	"github.com/spf13/cobra"

	"tavi/internal/i18n"
)

func handleList(cmd *cobra.Command) error {
	t := i18n.FromContext(cmd.Root().Context())
	home := deps.userHomeDir()
	globalCfg, _, err := sharedLoader().LoadGlobal(home)
	if err != nil {
		return err
	}

	if _, err := fmt.Fprintln(cmd.OutOrStdout(), styledHeader(t.Text("Registered JDKs:"))); err != nil {
		return err
	}
	for _, version := range sortedKeys(globalCfg.JDKs) {
		line := fmt.Sprintf("  %s  %s  %s", styledLabel(version), globalCfg.JDKs[version], styledMarker(pathExists(globalCfg.JDKs[version])))
		if _, err := fmt.Fprintln(cmd.OutOrStdout(), line); err != nil {
			return err
		}
	}

	if _, err := fmt.Fprintln(cmd.OutOrStdout(), "\n"+styledHeader(t.Text("Registered Maven installations:"))); err != nil {
		return err
	}
	for _, version := range sortedKeys(globalCfg.Mavens) {
		line := fmt.Sprintf("  %s  %s  %s", styledLabel(version), globalCfg.Mavens[version], styledMarker(pathExists(globalCfg.Mavens[version])))
		if _, err := fmt.Fprintln(cmd.OutOrStdout(), line); err != nil {
			return err
		}
	}
	return nil
}

func sortedKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
