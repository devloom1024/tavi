package mcpclient

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMCPWorkerListsLargeSkillCatalogWithPages(t *testing.T) {
	entries := largeSkillCatalog(t)
	server := mcp.NewServer(&mcp.Implementation{Name: "paged-skills", Version: "1"}, &mcp.ServerOptions{
		Capabilities: &mcp.ServerCapabilities{
			Resources:  &mcp.ResourceCapabilities{},
			Extensions: map[string]any{skillsExtension: map[string]any{}},
		},
	})
	reply := skillReply{ResultType: "complete", Cacheable: mcp.Cacheable{CacheScope: "private"}}
	err := mcp.AddReceivingCustomMethod(server, skillsList, func(_ context.Context, _ *mcp.ServerSession, params *listSkillsParams) (*listSkillsResult, error) {
		start := 0
		if params != nil && params.Cursor != "" {
			var err error
			start, err = strconv.Atoi(params.Cursor)
			if err != nil || start < 0 || start >= len(entries) {
				return nil, fmt.Errorf("invalid fixture page cursor")
			}
		}
		end := min(start+20, len(entries))
		result := &listSkillsResult{skillReply: reply, Skills: entries[start:end]}
		if end < len(entries) {
			result.NextCursor = strconv.Itoa(end)
		}
		return result, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	err = mcp.AddReceivingCustomMethod(server, skillsGet, func(_ context.Context, _ *mcp.ServerSession, params *getSkillParams) (*getSkillResult, error) {
		for _, entry := range entries {
			if entry.URI == params.URI {
				return &getSkillResult{skillReply: reply, Skill: entry}, nil
			}
		}
		return nil, fmt.Errorf("unexpected fixture skill URI")
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
	httpServer := httptest.NewServer(handler)
	t.Cleanup(httpServer.Close)
	provider := fixtureProvider(t)
	project := t.TempDir()
	cleanupWorkers(t, provider, project)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	connection, err := provider.Acquire(ctx, Resolved{
		Name:    "paged",
		Project: project,
		Server:  ServerConfig{URL: httpServer.URL, Cwd: project},
		Idle:    time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	summaries, err := ListSkillSummaries(ctx, connection)
	if err != nil || len(summaries) != len(entries) {
		t.Fatalf("large catalog could not cross worker IPC: %d summaries, %v", len(summaries), err)
	}
	last := entries[len(entries)-1].Summary()
	entry, err := FindSkillEntry(ctx, connection, last.Name)
	if err != nil || entry.URI != last.URI || len(entry.Resources) == 0 {
		t.Fatalf("last skill was not resolved through the paged worker: %s, %v", entry.URI, err)
	}
}

func largeSkillCatalog(t *testing.T) []SkillEntry {
	t.Helper()
	entries := make([]SkillEntry, 160)
	wireBytes := 0
	size := 0
	digest := "sha256:" + skillDigest(nil)
	for i := range entries {
		name := fmt.Sprintf("skill-%03d", i)
		prefix := "skill://" + name + "/"
		main := prefix + skillMain
		files := make([]SkillResource, maxSkillFiles)
		files[0] = SkillResource{URI: main, Digest: digest, Size: &size}
		for j := 1; j < len(files); j++ {
			files[j] = SkillResource{URI: fmt.Sprintf("%sreferences/%s%03d.md", prefix, strings.Repeat("section-", 12), j), Digest: digest, Size: &size}
		}
		raw, err := json.Marshal(files)
		if err != nil {
			t.Fatal(err)
		}
		wireBytes += len(raw)
		entries[i] = SkillEntry{
			URI: main, Resources: raw,
			Frontmatter: map[string]json.RawMessage{"name": json.RawMessage(strconv.Quote(name)), "description": json.RawMessage(`"A fixture skill"`)},
		}
	}
	if wireBytes <= MaxMessage {
		t.Fatalf("fixture does not exceed a single IPC frame: %d bytes", wireBytes)
	}
	return entries
}
