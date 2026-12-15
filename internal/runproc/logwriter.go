package runproc

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultMaxLogBytes caps output.log at 10MB before rotating to output.log.1 (20MB total per instance).
	DefaultMaxLogBytes int64 = 10 * 1024 * 1024
	tailReadChunkSize  int64 = 32 * 1024
)

// RotatingWriter writes merged stdout/stderr lines to output.log and rotates to output.log.1
// once the active file exceeds maxBytes.
type RotatingWriter struct {
	mu       sync.Mutex
	path     string
	maxBytes int64
	file     *os.File
	size     int64
	closed   bool
}

// NewRotatingWriter opens (or creates) the active log file for appending.
func NewRotatingWriter(path string, maxBytes int64) (*RotatingWriter, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxLogBytes
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	var size int64
	if info, statErr := f.Stat(); statErr == nil {
		size = info.Size()
	}
	return &RotatingWriter{
		path:     path,
		maxBytes: maxBytes,
		file:     f,
		size:     size,
	}, nil
}

func (w *RotatingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, os.ErrClosed
	}
	if w.size > 0 && w.size+int64(len(p)) > w.maxBytes {
		if err := w.rotateLocked(); err != nil {
			// Continue writing even if rotation fails transiently on Windows.
			if w.file == nil {
				return 0, err
			}
		}
	}
	n, err := w.file.Write(p)
	w.size += int64(n)
	return n, err
}

func (w *RotatingWriter) rotateLocked() error {
	if w.file != nil {
		_ = w.file.Close()
		w.file = nil
	}
	backup := w.path + ".1"
	_ = os.Remove(backup)
	if err := os.Rename(w.path, backup); err != nil && !os.IsNotExist(err) {
		// Reopen current file if rename failed.
		f, openErr := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if openErr != nil {
			return openErr
		}
		w.file = f
		if info, statErr := f.Stat(); statErr == nil {
			w.size = info.Size()
		}
		return err
	}
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	w.file = f
	w.size = 0
	return nil
}

func (w *RotatingWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	w.closed = true
	if w.file != nil {
		err := w.file.Close()
		w.file = nil
		return err
	}
	return nil
}

// ReadTail returns the last n lines across output.log.1 and output.log.
// If n <= 0, all retained lines are returned.
func ReadTail(logPath string, n int) ([]string, error) {
	if n <= 0 {
		return readAllLines(logPath)
	}
	current, err := readFileTailLines(logPath, n)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if len(current) >= n {
		return current[len(current)-n:], nil
	}
	need := n - len(current)
	backup, bErr := readFileTailLines(logPath+".1", need)
	if bErr != nil && !os.IsNotExist(bErr) {
		return nil, bErr
	}
	if len(backup) == 0 {
		return current, nil
	}
	combined := make([]string, 0, len(backup)+len(current))
	combined = append(combined, backup...)
	combined = append(combined, current...)
	return combined, nil
}

func readAllLines(logPath string) ([]string, error) {
	var all []string
	for _, p := range []string{logPath + ".1", logPath} {
		data, err := os.ReadFile(p)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		all = append(all, splitLines(data)...)
	}
	return all, nil
}

func readFileTailLines(path string, n int) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := info.Size()
	if size == 0 {
		return nil, nil
	}

	var buf []byte
	offset := size
	for offset > 0 {
		chunkSize := tailReadChunkSize
		if offset < chunkSize {
			chunkSize = offset
		}
		offset -= chunkSize
		chunk := make([]byte, chunkSize)
		if _, err := f.ReadAt(chunk, offset); err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		buf = append(chunk, buf...)
		// Need n+1 newlines to be certain we captured the full start of the first of the last n lines.
		if bytes.Count(buf, []byte{'\n'}) >= n+1 {
			break
		}
	}
	lines := splitLines(buf)
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines, nil
}

func splitLines(data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	s := strings.ReplaceAll(string(data), "\r\n", "\n")
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// FollowLogs streams the initial tail of logPath and then follows newly appended bytes
// until ctx is cancelled or isActive() returns false and all trailing bytes are drained.
func FollowLogs(ctx context.Context, logPath string, tail int, isActive func() bool, out io.Writer) error {
	// Capture current file info/size before printing tail so we resume cleanly at the boundary.
	var offset int64
	var curInfo os.FileInfo
	if info, err := os.Stat(logPath); err == nil {
		curInfo = info
		offset = info.Size()
	}

	initial, err := ReadTail(logPath, tail)
	if err != nil {
		return err
	}
	for _, line := range initial {
		if _, err := io.WriteString(out, line+"\n"); err != nil {
			return err
		}
	}

	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	readFrom := func(path string, start int64) (int64, error) {
		f, openErr := os.Open(path)
		if openErr != nil {
			if os.IsNotExist(openErr) {
				return start, nil
			}
			return start, openErr
		}
		defer f.Close()
		info, statErr := f.Stat()
		if statErr != nil {
			return start, statErr
		}
		if info.Size() <= start {
			return info.Size(), nil
		}
		if _, seekErr := f.Seek(start, io.SeekStart); seekErr != nil {
			return start, seekErr
		}
		n, copyErr := io.Copy(out, f)
		return start + n, copyErr
	}

	for {
		active := isActive != nil && isActive()
		info, statErr := os.Stat(logPath)
		if statErr == nil {
			rotated := curInfo != nil && !os.SameFile(curInfo, info)
			truncated := curInfo != nil && os.SameFile(curInfo, info) && info.Size() < offset
			if rotated {
				// Drain any remaining bytes from the rotated backup file before resetting to 0 on the new file.
				_, _ = readFrom(logPath+".1", offset)
				offset = 0
			} else if truncated {
				offset = 0
			}
			curInfo = info
			if info.Size() > offset {
				nextOffset, readErr := readFrom(logPath, offset)
				if readErr != nil {
					return readErr
				}
				offset = nextOffset
			}
		}

		if !active {
			// Final drain check in case the worker flushed a final line right before exiting.
			if info, statErr := os.Stat(logPath); statErr == nil && info.Size() > offset {
				_, _ = readFrom(logPath, offset)
			}
			return nil
		}

		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}
