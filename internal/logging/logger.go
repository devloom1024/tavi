package logging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type codedError interface {
	LoggingCode() string
}

func ErrorDetails(err error) map[string]any {
	if err == nil {
		return nil
	}
	var coded codedError
	if errors.As(err, &coded) {
		return map[string]any{"code": coded.LoggingCode(), "retryable": false}
	}
	return map[string]any{"retryable": false}
}

type Logger struct {
	logger    *slog.Logger
	closer    io.Closer
	component string
	command   string
	requestID string
	enabled   bool
}

func (l *Logger) WithComponent(component string) *Logger {
	if l == nil {
		return nil
	}
	copy := *l
	copy.component = component
	return &copy
}

func Open(home string, cfg Config, component, command, requestID string) (*Logger, error) {
	if !cfg.Enabled {
		return &Logger{enabled: false}, nil
	}
	if cfg.Directory == "" {
		cfg.Directory = DefaultDirectory(home)
	}
	if err := os.MkdirAll(cfg.Directory, 0700); err != nil {
		return nil, err
	}
	_ = os.Chmod(cfg.Directory, 0700)
	if err := Prune(cfg.Directory, cfg.RetentionDays); err != nil {
		return nil, err
	}
	name := fmt.Sprintf("tavi-%s-p%d-%s.jsonl", time.Now().Format("20060102-150405"), os.Getpid(), safeName(component))
	writer, err := newRotatingWriter(filepath.Join(cfg.Directory, name), cfg.MaxFileSizeMB, cfg.MaxFiles)
	if err != nil {
		return nil, err
	}
	handler := slog.NewJSONHandler(writer, &slog.HandlerOptions{
		Level: parseSlogLevel(cfg.Level),
		ReplaceAttr: func(_ []string, attr slog.Attr) slog.Attr {
			if attr.Key == slog.TimeKey {
				attr.Key = "timestamp"
			}
			if attr.Key == slog.MessageKey {
				return slog.Attr{}
			}
			return attr
		},
	})
	return &Logger{
		logger: slog.New(handler), closer: writer, component: component, command: command, requestID: requestID, enabled: true,
	}, nil
}

func NewDiscard(component, command, requestID string) *Logger {
	return &Logger{logger: slog.New(slog.NewTextHandler(io.Discard, nil)), component: component, command: command, requestID: requestID, enabled: false}
}

func (l *Logger) Event(ctx context.Context, level, event, message, status string, attrs map[string]any) {
	if l == nil || !l.enabled || l.logger == nil {
		return
	}
	slogLevel := parseSlogLevel(level)
	fields := []any{
		slog.Int("schema_version", 1),
		slog.String("component", l.component),
		slog.String("event", event),
		slog.String("message", message),
		slog.String("status", status),
	}
	if l.command != "" {
		fields = append(fields, slog.String("command", l.command))
	}
	if l.requestID != "" {
		fields = append(fields, slog.String("request_id", l.requestID))
	}
	if pid := os.Getpid(); pid > 0 {
		fields = append(fields, slog.Int("pid", pid))
	}
	if attrs != nil {
		remaining := make(map[string]any, len(attrs))
		for key, value := range attrs {
			switch key {
			case "duration_ms":
				switch duration := value.(type) {
				case int:
					fields = append(fields, slog.Int("duration_ms", duration))
				case int64:
					fields = append(fields, slog.Int64("duration_ms", duration))
				case time.Duration:
					fields = append(fields, slog.Int64("duration_ms", duration.Milliseconds()))
				}
			case "session_id", "request_id":
				if text, ok := value.(string); ok && text != "" {
					fields = append(fields, slog.String(key, text))
				}
			case "error":
				fields = append(fields, slog.Any("error", value))
			default:
				remaining[key] = value
			}
		}
		if len(remaining) > 0 {
			fields = append(fields, slog.Any("attributes", remaining))
		}
	}
	l.logger.LogAttrs(ctx, slogLevel, "", toAttrs(fields)...)
}

func (l *Logger) Close() error {
	if l == nil || l.closer == nil {
		return nil
	}
	return l.closer.Close()
}

func parseSlogLevel(level string) slog.Level {
	switch strings.ToLower(level) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

func toAttrs(values []any) []slog.Attr {
	attrs := make([]slog.Attr, 0, len(values))
	for _, value := range values {
		if attr, ok := value.(slog.Attr); ok {
			attrs = append(attrs, attr)
		}
	}
	return attrs
}

func safeName(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "process"
	}
	var b strings.Builder
	for _, r := range value {
		if (r >= rune('a') && r <= rune('z')) || (r >= rune('A') && r <= rune('Z')) || (r >= rune('0') && r <= rune('9')) || r == rune('-') || r == rune('_') {
			b.WriteRune(r)
		} else {
			b.WriteByte("_"[0])
		}
	}
	return b.String()
}

type rotatingWriter struct {
	mu       sync.Mutex
	file     *os.File
	path     string
	size     int64
	maxBytes int64
	maxFiles int
}

func newRotatingWriter(path string, maxMB, maxFiles int) (*rotatingWriter, error) {
	if maxMB < 1 {
		maxMB = 10
	}
	if maxFiles < 1 {
		maxFiles = 1
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return nil, err
	}
	_ = file.Chmod(0600)
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	return &rotatingWriter{file: file, path: path, size: info.Size(), maxBytes: int64(maxMB) * 1024 * 1024, maxFiles: maxFiles}, nil
}

func (w *rotatingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.size > 0 && w.size+int64(len(p)) > w.maxBytes {
		if err := w.rotate(); err != nil {
			return 0, err
		}
	}
	n, err := w.file.Write(p)
	w.size += int64(n)
	return n, err
}

func (w *rotatingWriter) rotate() error {
	if err := w.file.Close(); err != nil {
		return err
	}
	for i := w.maxFiles - 1; i >= 1; i-- {
		old := w.path + "." + strconv.Itoa(i)
		next := w.path + "." + strconv.Itoa(i+1)
		if i+1 >= w.maxFiles {
			_ = os.Remove(next)
		}
		_ = os.Rename(old, next)
	}
	_ = os.Rename(w.path, w.path+".1")
	file, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	_ = file.Chmod(0600)
	w.file, w.size = file, 0
	return nil
}

func (w *rotatingWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	return err
}

func Prune(directory string, retentionDays int) error {
	if retentionDays < 1 {
		retentionDays = 7
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return err
	}
	cutoff := time.Now().Add(-time.Duration(retentionDays) * 24 * time.Hour)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), "tavi-") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(directory, entry.Name()))
		}
	}
	return nil
}

func EncodeRecord(w io.Writer, record map[string]any) error { return json.NewEncoder(w).Encode(record) }
