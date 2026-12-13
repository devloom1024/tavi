package logging

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type ErrorRecord struct {
	Code      string `json:"code"`
	Retryable bool   `json:"retryable"`
}

type Record struct {
	SchemaVersion int            `json:"schema_version"`
	Timestamp     time.Time      `json:"timestamp"`
	Level         string         `json:"level"`
	Component     string         `json:"component"`
	Command       string         `json:"command,omitempty"`
	Event         string         `json:"event"`
	Message       string         `json:"message"`
	RequestID     string         `json:"request_id,omitempty"`
	SessionID     string         `json:"session_id,omitempty"`
	PID           int            `json:"pid,omitempty"`
	DurationMS    int64          `json:"duration_ms,omitempty"`
	Status        string         `json:"status,omitempty"`
	Error         *ErrorRecord   `json:"error,omitempty"`
	Attributes    map[string]any `json:"attributes,omitempty"`
}

type Query struct {
	Since     time.Time
	Until     time.Time
	Level     string
	Component string
	Command   string
	RequestID string
	SessionID string
	Limit     int
}

func Read(directory string, query Query) ([]Record, error) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		if os.IsNotExist(err) {
			return []Record{}, nil
		}
		return nil, err
	}
	paths := make([]string, 0)
	for _, entry := range entries {
		if entry.IsDir() || !strings.Contains(entry.Name(), ".jsonl") {
			continue
		}
		paths = append(paths, filepath.Join(directory, entry.Name()))
	}
	sort.Strings(paths)
	records := make([]Record, 0)
	var problems []string
	for _, path := range paths {
		file, err := os.Open(path)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", path, err))
			continue
		}
		scanner := bufio.NewScanner(file)
		scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
		line := 0
		for scanner.Scan() {
			line++
			var record Record
			if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
				problems = append(problems, fmt.Sprintf("%s:%d: invalid JSON: %v", path, line, err))
				continue
			}
			if matches(record, query) {
				records = append(records, record)
			}
		}
		if err := scanner.Err(); err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", path, err))
		}
		_ = file.Close()
	}
	sort.SliceStable(records, func(i, j int) bool { return records[i].Timestamp.Before(records[j].Timestamp) })
	if query.Limit > 0 && len(records) > query.Limit {
		records = records[len(records)-query.Limit:]
	}
	if len(problems) > 0 {
		return records, fmt.Errorf("log read problems: %s", strings.Join(problems, "; "))
	}
	return records, nil
}

func matches(r Record, q Query) bool {
	if !q.Since.IsZero() && r.Timestamp.Before(q.Since) {
		return false
	}
	if !q.Until.IsZero() && r.Timestamp.After(q.Until) {
		return false
	}
	if q.Level != "" && levelRank(r.Level) < levelRank(q.Level) {
		return false
	}
	if q.Component != "" && r.Component != q.Component {
		return false
	}
	if q.Command != "" && r.Command != q.Command {
		return false
	}
	if q.RequestID != "" && r.RequestID != q.RequestID {
		return false
	}
	if q.SessionID != "" && r.SessionID != q.SessionID {
		return false
	}
	return true
}

func levelRank(level string) int {
	switch strings.ToLower(level) {
	case "debug":
		return 0
	case "info":
		return 1
	case "warn", "warning":
		return 2
	case "error":
		return 3
	default:
		return 1
	}
}

func Follow(ctx context.Context, directory string, query Query, emit func(Record) error) error {
	if err := os.MkdirAll(directory, 0700); err != nil {
		return err
	}
	initialQuery := query
	initialQuery.Limit = 100
	initial, initialErr := Read(directory, initialQuery)
	for _, record := range initial {
		if err := emit(record); err != nil {
			return err
		}
	}
	if initialErr != nil {
		return initialErr
	}
	offsets := map[string]int64{}
	paths, err := logPaths(directory)
	if err != nil {
		return err
	}
	for _, path := range paths {
		if info, err := os.Stat(path); err == nil {
			offsets[path] = info.Size()
		}
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			paths, err := logPaths(directory)
			if err != nil {
				return err
			}
			for _, path := range paths {
				if err := readNew(path, &offsets, query, emit); err != nil {
					return err
				}
			}
		}
	}
}

func logPaths(directory string) ([]string, error) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0)
	for _, entry := range entries {
		if !entry.IsDir() && strings.Contains(entry.Name(), ".jsonl") {
			paths = append(paths, filepath.Join(directory, entry.Name()))
		}
	}
	sort.Strings(paths)
	return paths, nil
}

func readNew(path string, offsets *map[string]int64, query Query, emit func(Record) error) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	offset := (*offsets)[path]
	if info, err := file.Stat(); err == nil && info.Size() < offset {
		offset = 0
	}
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return err
	}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		var record Record
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			continue
		}
		if matches(record, query) {
			if err := emit(record); err != nil {
				return err
			}
		}
	}
	position, err := file.Seek(0, io.SeekCurrent)
	if err == nil {
		(*offsets)[path] = position
	}
	return err
}
