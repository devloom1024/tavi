package runproc

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"tavi/internal/config"
	"tavi/internal/javarun"
	"tavi/internal/process"
)

const (
	EnvStateDir   = "TAVI_RUN_STATE_DIR"
	EnvRuntimeDir = "TAVI_RUN_RUNTIME_DIR"
)

// DefaultStateDir returns the directory for persisted managed-process state and logs.
func DefaultStateDir(home string) string {
	if override := strings.TrimSpace(os.Getenv(EnvStateDir)); override != "" {
		return override
	}
	if state := config.UserStatePath(home, "run"); state != "" {
		return state
	}
	return filepath.Join(os.TempDir(), "tavi-run-state")
}

// DefaultRuntimeDir returns the short directory used for local IPC sockets.
func DefaultRuntimeDir() string {
	if override := strings.TrimSpace(os.Getenv(EnvRuntimeDir)); override != "" {
		return override
	}
	return process.DefaultRuntimeDir("tavi-run")
}

// ResolveProjectRoot normalizes the project scope for a directory:
// 1. Directory containing .tavi/configs/config.run.toml (via config.FindProject)
// 2. Git repository root (via config.GitRoot)
// 3. The directory itself.
func ResolveProjectRoot(dir, home string) string {
	resolved := normalizePath(dir)
	if cfgPath, base, err := config.FindProject(resolved, home, javarun.ConfigFile); err == nil && cfgPath != "" && base != "" {
		return normalizePath(base)
	}
	if root := config.GitRoot(resolved); root != "" {
		return normalizePath(root)
	}
	return resolved
}

func normalizePath(path string) string {
	if path == "" {
		return ""
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	if realPath, err := filepath.EvalSymlinks(path); err == nil {
		path = realPath
	}
	return filepath.Clean(path)
}

func sameProject(a, b string) bool {
	na, nb := normalizePath(a), normalizePath(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(na, nb)
	}
	return na == nb
}

type store struct {
	stateDir string
}

func (s store) instancesDir() string {
	return filepath.Join(s.stateDir, "instances")
}

func (s store) instanceDir(id string) string {
	return filepath.Join(s.instancesDir(), id)
}

func (s store) statePath(id string) string {
	return filepath.Join(s.instanceDir(id), "state.json")
}

func (s store) specPath(id string) string {
	return filepath.Join(s.instanceDir(id), "spec.json")
}

func (s store) logPath(id string) string {
	return filepath.Join(s.instanceDir(id), "output.log")
}

func (s store) lockPath(projectRoot, name string) string {
	key := normalizePath(projectRoot)
	if runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	sum := sha256.Sum256([]byte(key + "\x00" + name))
	return filepath.Join(s.stateDir, "locks", hex.EncodeToString(sum[:12])+".lock")
}

func (s store) saveState(st diskState) error {
	dir := s.instanceDir(st.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if st.ShortID == "" {
		st.ShortID = shortIDOf(st.ID)
	}
	if st.UpdatedAt.IsZero() {
		st.UpdatedAt = time.Now().UTC()
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(s.statePath(st.ID), data, 0o600)
}

func (s store) loadState(id string) (diskState, error) {
	var st diskState
	data, err := os.ReadFile(s.statePath(id))
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return st, err
	}
	if st.ShortID == "" {
		st.ShortID = shortIDOf(st.ID)
	}
	reconciled, keep := s.reconcile(st)
	if !keep {
		return diskState{}, os.ErrNotExist
	}
	return reconciled, nil
}

func (s store) saveSpec(id string, spec LaunchSpec) error {
	dir := s.instanceDir(id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(spec, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(s.specPath(id), data, 0o600)
}

func (s store) loadSpec(id string) (LaunchSpec, error) {
	var spec LaunchSpec
	data, err := os.ReadFile(s.specPath(id))
	if err != nil {
		return spec, err
	}
	if err := json.Unmarshal(data, &spec); err != nil {
		return spec, err
	}
	return spec, nil
}

func (s store) listStates() ([]diskState, error) {
	entries, err := os.ReadDir(s.instancesDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var results []diskState
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		st, err := s.loadState(entry.Name())
		if err != nil {
			continue
		}
		results = append(results, st)
	}
	sort.Slice(results, func(i, j int) bool {
		ai, aj := results[i].Status.Active(), results[j].Status.Active()
		if ai != aj {
			return ai
		}
		return results[i].CreatedAt.After(results[j].CreatedAt)
	})
	return results, nil
}

// reconcile marks stale active background instances as failed if their supervisor worker PID
// is no longer alive, and cleans up stale dead foreground instances automatically.
func (s store) reconcile(st diskState) (diskState, bool) {
	if !st.Status.Active() {
		return st, true
	}
	// Give a brand-new starting record a brief window before its worker PID is populated.
	if st.WorkerPID <= 0 {
		if time.Since(st.CreatedAt) < 5*time.Second {
			return st, true
		}
	} else if process.IsAlive(st.WorkerPID) {
		return st, true
	}
	if st.Endpoint != "" {
		process.RemoveEndpoint(st.Endpoint)
	}
	if st.IsForeground() {
		_ = s.removeInstance(st.ID)
		return st, false
	}
	now := time.Now().UTC()
	st.Status = StatusFailed
	if st.Error == "" {
		st.Error = "supervisor exited unexpectedly"
	}
	st.FinishedAt = &now
	st.UpdatedAt = now
	_ = s.saveState(st)
	return st, true
}

func (s store) removeInstance(id string) error {
	dir := s.instanceDir(id)
	var err error
	attempts := 1
	if runtime.GOOS == "windows" {
		attempts = 20
	}
	for i := 0; i < attempts; i++ {
		err = os.RemoveAll(dir)
		if err == nil || os.IsNotExist(err) {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return err
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Chmod(perm); err != nil && runtime.GOOS != "windows" {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}

	var renameErr error
	for attempt := 0; attempt < 5; attempt++ {
		renameErr = os.Rename(tmpName, path)
		if renameErr == nil {
			return nil
		}
		if runtime.GOOS == "windows" {
			_ = os.Remove(path)
		}
		time.Sleep(15 * time.Millisecond)
	}
	cleanup()
	return renameErr
}
