package mcpclient

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

const wireVersion = 1

type wireRequest struct {
	Version int             `json:"version"`
	ID      string          `json:"id"`
	Token   string          `json:"token"`
	Method  string          `json:"method"`
	Tool    string          `json:"tool,omitempty"`
	Args    json.RawMessage `json:"args,omitempty"`
	Timeout time.Duration   `json:"timeout"`
}
type wireResponse struct {
	Version int             `json:"version"`
	ID      string          `json:"id"`
	Data    json.RawMessage `json:"data,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}
type State struct {
	ID            string        `json:"id"`
	Key           string        `json:"key"`
	Slot          string        `json:"slot"`
	Name          string        `json:"server"`
	Project       string        `json:"project"`
	ConfigPath    string        `json:"configPath"`
	Endpoint      string        `json:"endpoint"`
	Token         string        `json:"-"`
	PID           int           `json:"pid"`
	Started       time.Time     `json:"started"`
	Active        int           `json:"active"`
	Retiring      bool          `json:"retiring"`
	Cwd           string        `json:"cwd"`
	Transport     string        `json:"transport"`
	Draining      bool          `json:"draining"`
	Health        string        `json:"health"`
	LastActivity  time.Time     `json:"lastActivity"`
	IdleTimeout   time.Duration `json:"idleTimeout"`
	ExpiresAt     *time.Time    `json:"expiresAt"`
	UptimeSeconds int64         `json:"uptimeSeconds"`
}

// Token is only serialized in the protected state file, never in status output.
type diskState struct {
	State
	Secret string `json:"secret"`
}

func randomID() string {
	var b [24]byte
	if _, e := rand.Read(b[:]); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b[:])
}

const maxSkillTransportMessage = 2 * MaxMessage

func workerResponseLimit(method string) int {
	if method == "request" {
		return maxSkillTransportMessage
	}
	return MaxMessage
}

func writeFrame(w io.Writer, v any) error {
	return writeFrameLimit(w, v, MaxMessage)
}
func writeFrameLimit(w io.Writer, v any, limit int) error {
	data, e := json.Marshal(v)
	if e != nil {
		return e
	}
	if len(data) > limit {
		return fmt.Errorf("IPC message exceeds %d MiB", limit/(1024*1024))
	}
	var size [4]byte
	binary.BigEndian.PutUint32(size[:], uint32(len(data)))
	for _, buf := range [][]byte{size[:], data} {
		for len(buf) > 0 {
			n, e := w.Write(buf)
			if e != nil {
				return e
			}
			if n == 0 {
				return io.ErrShortWrite
			}
			buf = buf[n:]
		}
	}
	return nil
}
func readFrame(r io.Reader, v any) error {
	return readFrameLimit(r, v, MaxMessage)
}
func readFrameLimit(r io.Reader, v any, limit int) error {
	var size [4]byte
	if _, e := io.ReadFull(r, size[:]); e != nil {
		return e
	}
	n := binary.BigEndian.Uint32(size[:])
	if n == 0 || n > uint32(limit) {
		return fmt.Errorf("invalid IPC frame length")
	}
	data := make([]byte, n)
	if _, e := io.ReadFull(r, data); e != nil {
		return e
	}
	return json.Unmarshal(data, v)
}
func rpc(ctx context.Context, state State, method, tool string, args json.RawMessage) (json.RawMessage, error) {
	conn, err := dialLocal(ctx, state.Endpoint)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ContextError(ctx, false)
		}
		return nil, failure("WORKER_UNAVAILABLE", "cannot connect to MCP worker; inspect tavi mcp status", 3)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	timeout := 120 * time.Second
	if d, ok := ctx.Deadline(); ok {
		timeout = time.Until(d)
		conn.SetDeadline(d)
	}
	operation := method
	if method == "request" && tool == "tools/call" {
		operation = "call"
	}
	request := wireRequest{Version: wireVersion, ID: randomID(), Token: state.Token, Method: method, Tool: tool, Args: args, Timeout: timeout}
	if err = writeFrame(conn, request); err != nil {
		return nil, rpcFailure(ctx, operation, err)
	}
	var response wireResponse
	if err = readFrameLimit(conn, &response, workerResponseLimit(method)); err != nil {
		return nil, rpcFailure(ctx, operation, err)
	}
	if response.ID != request.ID || response.Version != wireVersion {
		return nil, failure("IPC_PROTOCOL_ERROR", "invalid worker response", 3)
	}
	if response.Error != nil {
		return response.Data, response.Error
	}
	return response.Data, nil
}
func rpcFailure(ctx context.Context, method string, err error) error {
	if ctx.Err() != nil {
		return ContextError(ctx, method == "call")
	}
	// The socket deadline can wake up an I/O operation before the context timer fires.
	if os.IsTimeout(err) {
		return contextFailure(context.DeadlineExceeded, method == "call")
	}
	if method == "call" {
		return failure("CALL_OUTCOME_UNKNOWN", "worker response lost; tool outcome may be unknown; do not retry automatically", 3)
	}
	return failure("IPC_ERROR", "worker connection failed", 3)
}
func statePath(dir, key string) string { return filepath.Join(dir, key+".json") }
func readState(dir, key string) (State, error) {
	var s diskState
	path := statePath(dir, key)
	st, e := os.Lstat(path)
	if e != nil {
		return State{}, e
	}
	if !st.Mode().IsRegular() {
		return State{}, fmt.Errorf("invalid worker metadata")
	}
	b, e := os.ReadFile(path)
	if e != nil {
		return State{}, e
	}
	if len(b) > 65536 {
		return State{}, fmt.Errorf("invalid worker metadata size")
	}
	if e = json.Unmarshal(b, &s); e != nil {
		return State{}, e
	}
	s.Token = s.Secret
	if s.ID == "" {
		s.ID = s.Key // Older workers can still be inspected and stopped.
	}
	if s.Key != key || s.Token == "" || s.Endpoint != endpoint(dir, key) {
		return State{}, fmt.Errorf("invalid worker identity")
	}
	return s.State, nil
}
func saveState(dir string, s State) error {
	b, e := json.Marshal(diskState{State: s, Secret: s.Token})
	if e != nil {
		return e
	}
	temp := statePath(dir, s.Key) + "." + randomID()
	if e = os.WriteFile(temp, b, 0600); e != nil {
		return e
	}
	defer os.Remove(temp)
	return os.Rename(temp, statePath(dir, s.Key))
}
func withLock(ctx context.Context, path string) (func(), error) {
	return withFileLock(ctx, path, os.O_CREATE|os.O_RDWR)
}

func withFileLock(ctx context.Context, path string, flags int) (func(), error) {
	f, e := os.OpenFile(path, flags, 0600)
	if e != nil {
		return nil, e
	}
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		ok, e := lockFile(f)
		if e != nil {
			f.Close()
			return nil, e
		}
		if ok {
			return func() { unlockFile(f); f.Close() }, nil
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, ContextError(ctx, false)
		case <-ticker.C:
		}
	}
}
