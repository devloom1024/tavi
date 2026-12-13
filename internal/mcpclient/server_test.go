package mcpclient

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMCPServerProfileHTTP(t *testing.T) {
	provider := fixtureProvider(t)
	directory := t.TempDir()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("MCP_FIXTURE_TOOL_CATALOG", "1")
	t.Setenv("TEST_TAVI_PROFILE_TOKEN", "http-test-token")
	cfg, _ := fixtureConfig(t, provider, directory, "1s")
	cleanupWorkers(t, provider, cfg.Project)
	var upstream ServerConfig
	if err := json.Unmarshal(cfg.Servers["fixture"], &upstream); err != nil {
		t.Fatal(err)
	}
	upstream.DisabledTools = []string{"sleep"}
	if err := os.MkdirAll(filepath.Dir(cfg.Path), 0700); err != nil {
		t.Fatal(err)
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	if err := saveSkillJSON(cfg.Path, map[string]any{
		"mcpServers": map[string]ServerConfig{"fixture": upstream},
		"mcpServerProfiles": map[string]ServerProfile{
			"review": {
				Skills:    []string{"review-pr"},
				Upstreams: map[string]serverUpstream{"fixture": {AllowedTools: []string{"echo", "fail", "sleep"}}},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	library, err := OpenSkillLibrary(cfg, home)
	if err != nil {
		t.Fatal(err)
	}
	skillDir := filepath.Join(directory, "review-pr")
	put(t, filepath.Join(skillDir, skillMain), "---\nname: review-pr\ndescription: Review a PR\n---\nReview local changes.\n")
	put(t, filepath.Join(skillDir, "check.md"), "check")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := library.Add(ctx, skillDir, "", "", "review"); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadConfig(cfg.Path, directory, home)
	if err != nil {
		t.Fatal(err)
	}
	serveCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		done <- ServeProfile(serveCtx, cfg, home, "review", ServerTransport{Type: "streamable-http", Listen: address, TokenEnv: "TEST_TAVI_PROFILE_TOKEN"}, nil, nil)
	}()
	t.Cleanup(func() {
		stop()
		if err := <-done; err != nil {
			t.Errorf("profile server: %v", err)
		}
	})
	endpoint := "http://" + address + "/mcp"
	httpClient := &http.Client{Timeout: time.Second}
	for {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		res, err := httpClient.Do(req)
		if err == nil {
			_ = res.Body.Close()
			if res.StatusCode != http.StatusUnauthorized {
				t.Fatalf("unauthenticated HTTP request returned %d", res.StatusCode)
			}
			break
		}
		if ctx.Err() != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader("{}"))
	req.Header.Set("Origin", "https://other.example")
	req.Header.Set("Authorization", "Bearer http-test-token")
	res, err := httpClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin HTTP request returned %d", res.StatusCode)
	}

	r := Resolved{Name: "review-http", Server: ServerConfig{
		URL: endpoint, Headers: map[string]string{"Authorization": "Bearer http-test-token"},
	}}
	connection, err := Connect(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	list, err := connection.List(ctx)
	if err != nil || len(list.Tools) != 3 {
		t.Fatalf("tools: %+v, %v", list, err)
	}
	if _, err := os.Stat(filepath.Join(directory, "starts")); !os.IsNotExist(err) {
		t.Fatal("initial tool discovery reached the upstream", err)
	}
	raw, err := connection.Request(ctx, skillsList, json.RawMessage(`{}`))
	var skills listSkillsResult
	if err != nil || json.Unmarshal(raw, &skills) != nil || len(skills.Skills) != 1 || skills.Skills[0].URI != "skill://review-pr/SKILL.md" {
		t.Fatalf("skills: %s, %v", raw, err)
	}
	raw, err = connection.Request(ctx, skillsGet, json.RawMessage(`{"uri":"skill://review-pr/SKILL.md"}`))
	var entry getSkillResult
	if err != nil || json.Unmarshal(raw, &entry) != nil || entry.Skill.URI != skills.Skills[0].URI {
		t.Fatalf("skill entry: %s, %v", raw, err)
	}
	raw, err = connection.Request(ctx, "resources/read", json.RawMessage(`{"uri":"skill://review-pr/check.md"}`))
	var file mcp.ReadResourceResult
	if err != nil || json.Unmarshal(raw, &file) != nil || len(file.Contents) != 1 || file.Contents[0].Text != "check" {
		t.Fatalf("attachment: %s, %v", raw, err)
	}
	if !bytes.Contains(entry.Skill.Resources, []byte("sha256:"+skillDigest([]byte(file.Contents[0].Text)))) {
		t.Fatalf("attachment digest missing from manifest: %s", entry.Skill.Resources)
	}
	call := func(tool, params string, wanted ...string) {
		t.Helper()
		raw, err := connection.Call(ctx, tool, json.RawMessage(params))
		if err != nil && !isErrorCode(err, "TOOL_ERROR") {
			t.Fatal(err)
		}
		for _, want := range wanted {
			if !bytes.Contains(raw, []byte(want)) {
				t.Fatalf("%s did not contain %q: %s", tool, want, raw)
			}
		}
	}
	call("search_tools", `{"query":"","server":"fixture"}`, `"tool":"echo"`, `"tool":"fail"`, `"errors":[]`)
	call("describe_tool", `{"server":"fixture","tool":"echo"}`, `"inputSchema"`)
	call("invoke_tool", `{"server":"fixture","tool":"sleep"}`, "TOOL_DISABLED", `"isError":true`)
	call("invoke_tool", `{"server":"fixture","tool":"instance"}`, "TOOL_DISABLED", `"isError":true`)
	call("invoke_tool", `{"server":"fixture","tool":"echo","arguments":{"value":9007199254740993}}`, "9007199254740993")
	call("invoke_tool", `{"server":"fixture","tool":"fail"}`, `"isError":true`)

	for {
		states, err := provider.selected(Selector{Project: cfg.Project, Name: "fixture"})
		if err != nil {
			t.Fatal(err)
		}
		if len(states) == 0 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("upstream worker did not finish idle cleanup")
		case <-time.After(25 * time.Millisecond):
		}
	}
	call("invoke_tool", `{"server":"fixture","tool":"echo","arguments":{"value":"after idle"}}`, "after idle")
	starts, err := os.ReadFile(filepath.Join(directory, "starts"))
	if err != nil || len(strings.Fields(string(starts))) != 2 {
		t.Fatalf("upstream was not reopened after idle: %s, %v", starts, err)
	}

	legacy, err := mcp.NewClient(&mcp.Implementation{Name: "legacy", Version: "1"}, nil).Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: endpoint, HTTPClient: &http.Client{
			Transport: headerTransport{base: http.DefaultTransport, headers: r.Server.Headers},
		},
	}, &mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	if legacyList, err := legacy.ListTools(ctx, nil); err != nil || len(legacyList.Tools) != 3 {
		t.Fatalf("legacy tools: %+v, %v", legacyList, err)
	}
}
