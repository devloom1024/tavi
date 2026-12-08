package mcpclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestToolCatalogRejectsSnapshotFromBeforeInvalidation(t *testing.T) {
	ctx := context.Background()
	filename := filepath.Join(t.TempDir(), "tools.json")
	expires := time.Now().Add(time.Minute)
	stale := ToolList{Tools: []Tool{{Name: "old"}}}
	start := catalogGeneration(filename)
	saveToolCatalog(ctx, filename, start, stale, expires)
	if _, status := readToolCatalog(filename); status != "ready" {
		t.Fatal(status)
	}

	inFlight := catalogGeneration(filename)
	invalidateToolCatalog(ctx, filename)
	saveToolCatalog(ctx, filename, inFlight, stale, expires)
	if list, status := readToolCatalog(filename); status != "missing" || len(list.Tools) != 0 {
		t.Fatalf("stale refresh replaced the invalidation: %s, %+v", status, list)
	}

	current := catalogGeneration(filename)
	saveToolCatalog(ctx, filename, current, ToolList{Tools: []Tool{{Name: "new"}}}, expires)
	got, status := readToolCatalog(filename)
	if status != "ready" || len(got.Tools) != 1 || got.Tools[0].Name != "new" {
		t.Fatalf("current refresh was not saved: %s, %+v", status, got)
	}
}

func TestLegacyHTTPToolNotificationsAndOptionalStream(t *testing.T) {
	for _, supportsStream := range []bool{true, false} {
		name := "with stream"
		if !supportsStream {
			name = "without stream"
		}
		t.Run(name, func(t *testing.T) {
			server := mcp.NewServer(&mcp.Implementation{Name: "catalog-test", Version: "1"}, &mcp.ServerOptions{
				SupportedProtocolVersions: []string{"2025-11-25"},
				SetCacheable: func(_ context.Context, _ mcp.Request, cache *mcp.Cacheable) {
					*cache = mcp.Cacheable{TTLMs: 30000, CacheScope: "private"}
				},
			})
			addTool := func(name string) {
				server.AddTool(&mcp.Tool{Name: name, InputSchema: json.RawMessage(`{"type":"object"}`)},
					func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
						return &mcp.CallToolResult{}, nil
					})
			}
			addTool("old")
			handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
			var offered atomic.Bool
			httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					offered.Store(true)
					if !supportsStream {
						w.WriteHeader(http.StatusMethodNotAllowed)
						return
					}
				}
				handler.ServeHTTP(w, r)
			}))
			t.Cleanup(httpServer.Close)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			connection, err := Connect(ctx, Resolved{
				Name:       "legacy",
				Server:     ServerConfig{URL: httpServer.URL},
				CatalogDir: t.TempDir(),
			})
			if err != nil {
				t.Fatal(err)
			}
			defer connection.Close()
			if !offered.Load() {
				t.Fatal("client did not try the optional stream")
			}
			list, err := connection.List(ctx)
			if err != nil || len(list.Tools) != 1 || list.Tools[0].Name != "old" {
				t.Fatal(list, err)
			}
			direct := connection.(*direct)
			if _, status := readToolCatalog(direct.catalog); status != "ready" {
				t.Fatal(status)
			}
			if supportsStream {
				server.RemoveTools("old")
				waitFor(t, time.Second, func() bool {
					_, status := readToolCatalog(direct.catalog)
					return status == "missing"
				})
			}
		})
	}
}
