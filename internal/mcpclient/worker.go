package mcpclient

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"
)

// RunWorker is an internal entrypoint. Bootstrap data is read only from stdin.
func RunWorker(reader io.Reader) error {
	var b bootstrap
	decoder := json.NewDecoder(io.LimitReader(reader, MaxMessage+1))
	if e := decoder.Decode(&b); e != nil {
		return failure("WORKER_BOOTSTRAP", "invalid worker input", 2)
	}
	if len(b.State.Key) != 64 || b.Secret == "" || b.State.Endpoint != endpoint(b.Runtime, b.State.Key) || b.ConnectTimeout <= 0 {
		return failure("WORKER_BOOTSTRAP", "invalid worker identity", 2)
	}
	b.State.Token = b.Secret
	b.State.PID = os.Getpid()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	connectionCtx, done := context.WithTimeout(ctx, b.ConnectTimeout)
	conn, e := Connect(connectionCtx, b.Resolved)
	done()
	if e != nil {
		writeStartupError(b.StartupErrorPath, e)
		return e
	}
	defer conn.Close()
	listener, e := listenLocal(b.State.Endpoint)
	if e != nil {
		err := failure("WORKER_LISTEN", "cannot create private IPC endpoint", 3)
		writeStartupError(b.StartupErrorPath, err)
		return err
	}
	defer listener.Close()
	defer removeEndpoint(b.State.Endpoint)
	b.State.LastActivity = time.Now()
	if e = saveState(b.Runtime, b.State); e != nil {
		writeStartupError(b.StartupErrorPath, e)
		return e
	}
	defer func() {
		// Metadata remains until the owned server tree and its streams are closed.
		conn.Close()
		listener.Close()
		removeEndpoint(b.State.Endpoint)
		if s, e := readState(b.Runtime, b.State.Key); e == nil && s.Token == b.Secret {
			os.Remove(statePath(b.Runtime, b.State.Key))
		}
	}()
	var mu sync.Mutex
	active := 0
	retiring := false
	draining := false
	last := b.State.LastActivity
	var wg sync.WaitGroup
	// Retire a worker whose MCP peer exits, without replaying an in-flight call.
	if d, ok := conn.(*direct); ok {
		go func() { d.session.Wait(); mu.Lock(); retiring = true; mu.Unlock() }()
	}
	stopped := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
		case <-stopped:
		}
		listener.Close()
	}()
	defer close(stopped)
	go func() {
		ticker := time.NewTicker(25 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopped:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				mu.Lock()
				expired := active == 0 && (retiring || (!draining && b.Resolved.Idle > 0 && time.Since(last) >= b.Resolved.Idle))
				if expired {
					retiring = true
				}
				mu.Unlock()
				if expired {
					cancel()
					return
				}
			}
		}
	}()
	for {
		client, err := listener.Accept()
		if err != nil {
			break
		}
		wg.Add(1)
		go func(client net.Conn) {
			defer wg.Done()
			defer client.Close()
			client.SetReadDeadline(time.Now().Add(5 * time.Second))
			var req wireRequest
			if readFrame(client, &req) != nil {
				return
			}
			if req.Version != wireVersion || subtle.ConstantTimeCompare([]byte(req.Token), []byte(b.Secret)) != 1 {
				return
			}
			client.SetReadDeadline(time.Time{})
			response := wireResponse{Version: wireVersion, ID: req.ID}
			if req.Method == "ping" {
				mu.Lock()
				s := b.State
				s.Active = active
				s.Retiring = retiring
				s.Draining = draining
				s.LastActivity = last
				if active == 0 && !retiring && !draining && b.Resolved.Idle > 0 {
					expires := last.Add(b.Resolved.Idle)
					s.ExpiresAt = &expires
				}
				mu.Unlock()
				response.Data, _ = json.Marshal(s)
				writeFrame(client, response)
				return
			}
			if req.Method == "drain" {
				var options struct {
					Timeout time.Duration `json:"timeout"`
				}
				if json.Unmarshal(req.Args, &options) != nil || options.Timeout <= 0 {
					response.Error = failure("IPC_ARGUMENTS", "invalid drain timeout", 2)
					writeFrame(client, response)
					return
				}
				mu.Lock()
				if draining || retiring {
					mu.Unlock()
					response.Error = failure("WORKER_BUSY", "worker is already draining or retiring", 3)
					writeFrame(client, response)
					return
				}
				draining = true
				mu.Unlock()
				defer func() { mu.Lock(); draining = false; mu.Unlock() }()
				drainCtx, finish := context.WithTimeout(ctx, req.Timeout)
				defer finish()
				go func() { var one [1]byte; client.Read(one[:]); finish() }()
				timer := time.NewTimer(options.Timeout)
				defer timer.Stop()
				tick := time.NewTicker(10 * time.Millisecond)
				defer tick.Stop()
				for {
					mu.Lock()
					if active == 0 && drainCtx.Err() == nil {
						retiring = true
						mu.Unlock()
						response.Data = json.RawMessage(`{"stopping":true}`)
						writeFrame(client, response)
						return
					}
					mu.Unlock()
					select {
					case <-drainCtx.Done():
						return
					case <-timer.C:
						// Restore admission before reporting busy; no active call is cancelled.
						mu.Lock()
						draining = false
						mu.Unlock()
						response.Error = failure("WORKER_BUSY", "active requests did not finish before drain timeout; existing connection preserved", 3)
						writeFrame(client, response)
						return
					case <-tick.C:
					}
				}
			}
			if req.Method == "stop" || req.Method == "retire" {
				mu.Lock()
				retiring = true
				mu.Unlock()
				response.Data = json.RawMessage(`{"stopping":true}`)
				writeFrame(client, response)
				if req.Method == "stop" {
					cancel()
				}
				return
			}
			mu.Lock()
			if retiring || draining {
				mu.Unlock()
				response.Error = failure("WORKER_BUSY", "worker is draining or retiring; no tool call was sent", 3)
				writeFrame(client, response)
				return
			}
			active++
			mu.Unlock()
			defer func() { mu.Lock(); active--; last = time.Now(); mu.Unlock() }()
			if req.Timeout <= 0 {
				req.Timeout = 120 * time.Second
			}
			requestCtx, finish := context.WithTimeout(ctx, req.Timeout)
			defer finish()
			// Each IPC connection carries one request. A disconnect cancels its work.
			go func() { var one [1]byte; client.Read(one[:]); finish() }()
			var result any
			var err error
			switch req.Method {
			case "list":
				result, err = conn.List(requestCtx)
			case "request":
				result, err = conn.Request(requestCtx, req.Tool, req.Args)
			case "call":
				var args json.RawMessage
				args, err = ParseArguments(bytesReader(req.Args))
				if err == nil {
					result, err = conn.Call(requestCtx, req.Tool, args)
				}
			default:
				err = failure("IPC_METHOD", "unknown worker operation", 2)
			}
			if result != nil {
				response.Data, _ = json.Marshal(result)
			}
			if err != nil {
				var local *Error
				if errors.As(err, &local) {
					response.Error = local
				} else {
					response.Error = failure("WORKER_ERROR", "worker operation failed", 3)
				}
			}
			if e := writeFrameLimit(client, response, workerResponseLimit(req.Method)); e != nil {
				return
			}
		}(client)
	}
	cancel()
	wg.Wait()
	return nil
}

// A small reader wrapper avoids converting JSON to a string during validation.
type rawReader struct{ b []byte }

func (r *rawReader) Read(p []byte) (int, error) {
	if len(r.b) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.b)
	r.b = r.b[n:]
	return n, nil
}
func bytesReader(b []byte) io.Reader { return &rawReader{b} }

func writeStartupError(path string, err error) {
	if path == "" || err == nil {
		return
	}
	var local *Error
	if !errors.As(err, &local) {
		return
	}
	data, marshalErr := json.Marshal(local)
	if marshalErr != nil {
		return
	}
	tmp := path + ".tmp"
	if os.WriteFile(tmp, data, 0600) != nil {
		return
	}
	if os.Rename(tmp, path) != nil {
		os.Remove(tmp)
	}
}

func readStartupError(path string) *Error {
	if path == "" {
		return nil
	}
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 65536 {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var local Error
	if json.Unmarshal(data, &local) != nil || local.Code == "" {
		return nil
	}
	if local.Exit == 0 {
		local.Exit = 3
	}
	return &local
}
