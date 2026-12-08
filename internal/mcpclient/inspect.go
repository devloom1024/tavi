package mcpclient

import (
	"tavi/internal/configview"
	"tavi/internal/i18n"
)

func InspectConfig(explicit, dir, home, name string, detail bool) (configview.Report, error) {
	var report configview.Report
	cfg, file, err := loadConfig(explicit, dir, home)
	report.File("MCP config", file.path, file.source)
	if file.missing && name == "" {
		return report, nil
	}
	if err != nil || !detail {
		return report, err
	}
	if name == "" {
		names := cfg.Names()
		if len(names) == 0 {
			report.Status("MCP server", "", "", "not configured")
		}
		var invalid error
		for _, name := range names {
			server, err := cfg.readServer(name)
			if err == nil {
				report.Add("MCP server", name, transport(server))
				continue
			}
			report.Warn(err)
			invalid = i18n.Errorf("some configuration could not be resolved")
		}
		return report, invalid
	}
	raw, err := cfg.readServer(name)
	if err != nil {
		return report, err
	}
	resolved, err := cfg.Resolve(name)
	if err != nil {
		report.Add("MCP server", name, transport(raw))
		return report, err
	}
	report.Add("MCP server", name, transport(resolved.Server))
	if resolved.Server.Command != "" {
		if variable.MatchString(raw.Cwd) {
			report.Status("Working directory", "", "", "uses environment variables")
		} else {
			report.Add("Working directory", resolved.Server.Cwd, "")
		}
	}
	report.Add("Worker idle timeout", resolved.Idle.String(), "")
	return report, nil
}

func transport(server ServerConfig) string {
	if server.URL == "" && (server.Command != "" || server.Skills != nil) {
		return "stdio"
	}
	if server.URL != "" && server.Command == "" {
		return "HTTP"
	}
	return ""
}
