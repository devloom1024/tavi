package mcpclient

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const legacyCatalogTTL = 30 * time.Second

type toolCatalog struct {
	Generation string    `json:"generation"`
	Expires    time.Time `json:"expires"`
	List       ToolList  `json:"list"`
}

func hostCatalogDir() string {
	base := os.Getenv("XDG_CACHE_HOME")
	if !filepath.IsAbs(base) {
		home, err := os.UserHomeDir()
		if err != nil || !filepath.IsAbs(home) {
			return ""
		}
		base = filepath.Join(home, ".cache")
	}
	return filepath.Join(base, "tavi", "mcp-tools")
}

func catalogPath(r Resolved, binary string) string {
	if r.CatalogDir == "" {
		return ""
	}
	// Shell bookkeeping can differ between consecutive invocations of the
	// same configuration. Keep connection inputs, including inherited auth.
	env := make([]string, 0, len(r.Environment))
	for _, entry := range r.Environment {
		key, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(key) {
		case "_", "SHLVL", "OLDPWD", "PWD":
			continue
		}
		env = append(env, entry)
	}
	r.Environment = env
	return filepath.Join(r.CatalogDir, r.Key(binary)+".json")
}

// CachedTools reads the catalog without starting a worker or opening a connection.
func CachedTools(r Resolved, binary string) (ToolList, string) {
	return readToolCatalog(catalogPath(r, binary))
}

func readToolCatalog(path string) (ToolList, string) {
	catalog, status := readCatalogState(path)
	if status != "ready" {
		return ToolList{}, status
	}
	if catalog.List.Tools == nil {
		return ToolList{}, "missing"
	}
	if !time.Now().Before(catalog.Expires) {
		return ToolList{}, "expired"
	}
	return catalog.List, "ready"
}

func readCatalogState(path string) (toolCatalog, string) {
	if path == "" {
		return toolCatalog{}, "unavailable"
	}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return toolCatalog{}, "missing"
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > MaxMessage {
		return toolCatalog{}, "unavailable"
	}
	f, err := os.Open(path)
	if err != nil {
		return toolCatalog{}, "unavailable"
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, MaxMessage+1))
	var catalog toolCatalog
	if err != nil || len(raw) > MaxMessage || json.Unmarshal(raw, &catalog) != nil {
		return toolCatalog{}, "unavailable"
	}
	return catalog, "ready"
}

func catalogGeneration(path string) string {
	catalog, _ := readCatalogState(path)
	return catalog.Generation
}

func invalidateToolCatalog(ctx context.Context, path string) {
	changeToolCatalog(ctx, path, func(toolCatalog) (toolCatalog, bool) {
		return toolCatalog{}, true
	})
}

func saveToolCatalog(ctx context.Context, path, generation string, list ToolList, expires time.Time) {
	changeToolCatalog(ctx, path, func(current toolCatalog) (toolCatalog, bool) {
		if current.Generation != generation {
			return toolCatalog{}, false
		}
		if !time.Now().Before(expires) {
			return toolCatalog{}, true
		}
		return toolCatalog{Expires: expires, List: list}, true
	})
}

// Keep the generation and payload in the same atomic snapshot. An empty list
// with no tool array is an invalidation record, so other processes can observe
// it even when there are no cached tools to delete.
func changeToolCatalog(ctx context.Context, path string, change func(toolCatalog) (toolCatalog, bool)) {
	if path == "" {
		return
	}
	dir := filepath.Dir(path)
	if os.MkdirAll(dir, 0700) != nil || protectDir(dir) != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	release, err := withLock(ctx, path+".lock")
	if err != nil {
		return
	}
	defer release()
	current, _ := readCatalogState(path)
	next, changed := change(current)
	if !changed {
		return
	}
	next.Generation = randomID()
	raw, err := json.Marshal(next)
	if err == nil && len(raw) > MaxMessage {
		raw, err = json.Marshal(toolCatalog{Generation: next.Generation})
	}
	if err == nil {
		_ = replaceFile(path, raw)
	}
}

func replaceFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tavi-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func (l ToolList) Find(name string) (Tool, bool) {
	for _, tool := range l.Tools {
		if tool.Name == name {
			return tool, true
		}
	}
	return Tool{}, false
}
