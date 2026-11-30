package mcpclient

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"tavi/internal/i18n"
)

func TestLanguageSelectionDoesNotChangeConnectionIdentity(t *testing.T) {
	project := t.TempDir()
	path := filepath.Join(project, "mcp_servers.json")
	put(t, path, `{"mcpServers":{"test":{"command":"node"}}}`)
	cfg, err := LoadConfig(path, project, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TAVI_LANG", "en")
	en, err := cfg.Resolve("test")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TAVI_LANG", "zh-CN")
	zh, err := cfg.Resolve("test")
	if err != nil {
		t.Fatal(err)
	}
	if en.Key("binary") != zh.Key("binary") {
		t.Fatal("UI language invalidated worker")
	}
	for _, entry := range zh.Environment {
		if strings.HasPrefix(strings.ToUpper(entry), "TAVI_LANG=") {
			t.Fatal("UI override leaked into server environment")
		}
	}
}

func TestMCPErrorLocalizationPreservesCodeAndUnknownOutcome(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := ContextError(ctx, true)
	zh := (i18n.Translator{Language: i18n.Chinese}).Error(err)
	if !strings.Contains(zh.Error(), "CANCELLED") || !strings.Contains(zh.Error(), "结果可能未知") || !strings.Contains(zh.Error(), "请勿自动重试") {
		t.Fatal(zh)
	}
}
