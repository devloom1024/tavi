package editor

import (
	"tavi/internal/configview"
	"tavi/internal/i18n"
)

func Inspect(name string, detail bool) (configview.Report, error) {
	var report configview.Report
	names := []string{"vscode", "idea"}
	if name != "" {
		canonical, err := editorName(name)
		if err != nil {
			return report, err
		}
		names = []string{canonical}
	}
	path, err := userSettingsPath()
	report.File("User editor config", path, "")
	if err != nil {
		return report, err
	}
	var cfg settings
	if path != "" {
		cfg, err = readSettings(path)
		if err != nil {
			return report, err
		}
	}
	if !detail {
		return report, nil
	}
	var configErr error
	for _, name := range names {
		saved := *cfg.executable(name)
		selection, err := resolveSavedLauncher(name, path, saved)
		switch {
		case saved == "":
			report.Status(name+" saved launcher", "", "", "not configured")
		case selection.savedErr != nil:
			report.Status(name+" saved launcher", saved, "", "unavailable")
			report.Warn(i18n.Errorf("Saved %s launcher %q is unavailable; searching again: %v", name, saved, selection.savedErr))
		default:
			report.Add(name+" saved launcher", saved, "")
		}
		if err != nil {
			report.Status(name+" launcher", "", "", "unavailable")
			report.Warn(err)
			if saved != "" && selection.savedErr == nil {
				configErr = i18n.Errorf("some configuration could not be resolved")
			}
			continue
		}
		report.Add(name+" launcher", selection.path, selection.source)
	}
	return report, configErr
}
