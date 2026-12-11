package javarun

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"tavi/internal/i18n"
)

//go:embed TaviMainDiscovery.java
var mainDiscoverySource []byte

func (p Project) Discover(ctx context.Context, java string) ([]Target, error) {
	roots, err := p.sourceRoots()
	if err != nil {
		return nil, err
	}
	files := make(map[string][]string)
	for _, root := range roots {
		err = filepath.WalkDir(root.Dir, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				if path == root.Dir && errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if entry.IsDir() {
				if path != root.Dir && skipSourceDirectory(entry.Name()) {
					return filepath.SkipDir
				}
				return nil
			}
			if entry.Type().IsRegular() && filepath.Ext(path) == ".java" &&
				entry.Name() != "module-info.java" && entry.Name() != "package-info.java" {
				files[path] = append(files[path], root.Module)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	if len(files) == 0 {
		return nil, nil
	}

	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	output, err := findMainClasses(ctx, java, p.Kind, paths)
	if err != nil {
		return nil, err
	}
	if len(output) == 0 {
		return nil, nil
	}
	values := strings.Split(string(output), "\x00")
	if len(values)%2 != 1 || values[len(values)-1] != "" {
		return nil, i18n.Errorf("invalid Java entry discovery output")
	}
	var result []Target
	for i := 0; i < len(values)-1; i += 2 {
		path, main := filepath.Clean(values[i]), values[i+1]
		if p.Kind == Source {
			file, err := filepath.Rel(p.Root, path)
			if err != nil {
				return nil, err
			}
			result = append(result, Target{File: file, Main: main})
			continue
		}
		for _, module := range files[path] {
			result = append(result, Target{Module: module, Main: main})
		}
	}
	sort.SliceStable(result, func(i, j int) bool {
		left, right := result[i], result[j]
		if left.Module != right.Module {
			return left.Module < right.Module
		}
		if left.Main != right.Main {
			return left.Main < right.Main
		}
		return left.File < right.File
	})
	return result, nil
}

func skipSourceDirectory(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	switch name {
	case "target", "build", "out", "node_modules":
		return true
	}
	return false
}

func findMainClasses(ctx context.Context, java string, kind Kind, paths []string) ([]byte, error) {
	dir, err := os.MkdirTemp("", "tavi-java-discovery-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	source := filepath.Join(dir, "TaviMainDiscovery.java")
	if err := os.WriteFile(source, mainDiscoverySource, 0600); err != nil {
		return nil, err
	}
	command := exec.CommandContext(ctx, java, source, string(kind))
	command.Dir = dir
	command.Stdin = strings.NewReader(strings.Join(paths, "\x00"))
	var diagnostics bytes.Buffer
	command.Stderr = &diagnostics
	output, err := command.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, i18n.Errorf("Java entry discovery requires JDK 11 or later: %w\n%s", err, strings.TrimSpace(diagnostics.String()))
	}
	return output, nil
}
