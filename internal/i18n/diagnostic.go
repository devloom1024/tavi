package i18n

import (
	"regexp"
	"strings"
)

// Anchored patterns handle only known Cobra/pflag diagnostics and native MCP
// configuration messages. Captured user data is inserted unchanged.
var diagnosticPatterns = []struct {
	pattern *regexp.Regexp
	id      string
}{
	{regexp.MustCompile(`^unknown command ("(?:[^"\\]|\\.)*") for ("(?:[^"\\]|\\.)*")$`), "unknown command %s for %s"},
	{regexp.MustCompile(`^unknown flag: (.+)$`), "unknown flag: %s"},
	{regexp.MustCompile(`^unknown shorthand flag: (.+)$`), "unknown shorthand flag: %s"},
	{regexp.MustCompile(`^unknown command ("(?:[^"\\]|\\.)*") for ("(?:[^"\\]|\\.)*")\n\nDid you mean this\?\n([\s\S]*)$`), "unknown command %s for %s\n\nDid you mean this?\n%s"},
	{regexp.MustCompile(`^accepts (\d+) arg\(s\), received (\d+)$`), "accepts %s arg(s), received %s"},
	{regexp.MustCompile(`^accepts between (\d+) and (\d+) arg\(s\), received (\d+)$`), "accepts between %s and %s arg(s), received %s"},
	{regexp.MustCompile(`^expected (\d+)\.\.(\d+) arguments$`), "expected %s..%s arguments"},
	{regexp.MustCompile(`^flag needs an argument: (.+)$`), "flag needs an argument: %s"},
	{regexp.MustCompile(`^invalid argument (.+) for (.+) flag: ([\s\S]*)$`), "invalid argument %s for %s flag: %s"},
	{regexp.MustCompile(`^cannot read configuration: (.+)$`), "cannot read configuration: %s"},
	{regexp.MustCompile(`^invalid server configuration: (.+)$`), "invalid server configuration: %s"},
	{regexp.MustCompile(`^server must specify exactly one of command, url or profile: (.+)$`), "server must specify exactly one of command, url or profile: %s"},
	{regexp.MustCompile(`^missing environment variable (.+) for (.+)$`), "missing environment variable %s for %s"},
	{regexp.MustCompile(`^unknown server ("(?:[^"\\]|\\.)*"); available: ([\s\S]*)$`), "unknown server %s; available: %s"},
	{regexp.MustCompile(`^configuration ("(?:[^"\\]|\\.)*") exceeds 16 MiB$`), "configuration %s exceeds 16 MiB"},
	{regexp.MustCompile(`^configuration ("(?:[^"\\]|\\.)*"): expected JSON object with mcpServers object$`), "configuration %s: expected JSON object with mcpServers object"},
	{regexp.MustCompile(`^a profile reference cannot specify command, url, args, env, headers or oauth: (.+)$`), "a profile reference cannot specify command, url, args, env, headers or oauth: %s"},
	{regexp.MustCompile(`^MCP server ("(?:[^"\\]|\\.)*") requires OAuth authentication; run: tavi mcp auth login (.+)$`), "MCP server %s requires OAuth authentication; run: tavi mcp auth login %s"},
	{regexp.MustCompile(`^MCP server ("(?:[^"\\]|\\.)*") requires additional OAuth scopes; run: tavi mcp auth login (.+) --force$`), "MCP server %s requires additional OAuth scopes; run: tavi mcp auth login %s --force"},
	{regexp.MustCompile(`^OAuth login failed: ([\s\S]+)$`), "OAuth login failed: %s"},
	{regexp.MustCompile(`^invalid OAuth configuration: ([\s\S]+)$`), "invalid OAuth configuration: %s"},
	{regexp.MustCompile(`^cannot start local OAuth callback listener: ([\s\S]+)$`), "cannot start local OAuth callback listener: %s"},
}

func (t Translator) Diagnostic(message string) string {
	if text := t.Text(message); text != message {
		return text
	}
	for _, entry := range diagnosticPatterns {
		if captures := entry.pattern.FindStringSubmatch(message); captures != nil {
			args := make([]any, len(captures)-1)
			for i, text := range captures[1:] {
				args[i] = text
			}
			return t.Sprintf(entry.id, args...)
		}
	}
	const suffix = "; tool outcome may be unknown; do not retry automatically"
	if strings.HasSuffix(message, suffix) {
		return t.Text(strings.TrimSuffix(message, suffix)) + t.Text(suffix)
	}
	return message
}
