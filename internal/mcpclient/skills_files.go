package mcpclient

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

const skillMain = "SKILL.md"

const (
	maxSkillFiles = 512
	maxSkillBytes = 16 * 1024 * 1024
)

var skillNamePattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
var hashPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

type skillSnapshot struct {
	name        string
	frontmatter map[string]any
	files       map[string][]byte
	digest      string
}

func skillDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func validSkillName(name string) bool {
	return len(name) <= 64 && skillNamePattern.MatchString(name)
}

func skillFilePath(name string) bool {
	if name == "." || !fs.ValidPath(name) || strings.ContainsAny(name, "\\:\x00") {
		return false
	}
	_, err := filepath.Localize(name)
	return err == nil
}

func parseSkillFrontmatter(data []byte) (map[string]any, error) {
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("SKILL.md must be UTF-8")
	}
	first, rest, ok := bytes.Cut(data, []byte("\n"))
	if !ok || string(bytes.TrimSuffix(first, []byte("\r"))) != "---" {
		return nil, fmt.Errorf("SKILL.md must start with YAML frontmatter")
	}
	offset := 0
	for offset < len(rest) {
		line, _, hasNL := bytes.Cut(rest[offset:], []byte("\n"))
		if string(bytes.TrimSuffix(line, []byte("\r"))) == "---" {
			var meta map[string]any
			if err := yaml.Unmarshal(rest[:offset], &meta); err != nil {
				return nil, fmt.Errorf("invalid SKILL.md YAML frontmatter")
			}
			name, _ := meta["name"].(string)
			description, _ := meta["description"].(string)
			if !validSkillName(name) || strings.TrimSpace(description) == "" || utf8.RuneCountInString(description) > 1024 {
				return nil, fmt.Errorf("SKILL.md requires a valid name and a description of at most 1024 characters")
			}
			if _, err := json.Marshal(meta); err != nil {
				return nil, fmt.Errorf("SKILL.md frontmatter cannot be represented in JSON")
			}
			return meta, nil
		}
		if !hasNL {
			break
		}
		offset += len(line) + 1
	}
	return nil, fmt.Errorf("SKILL.md YAML frontmatter has no closing delimiter")
}

func newSkillSnapshot(files map[string][]byte, directoryName string) (skillSnapshot, error) {
	meta, err := parseSkillFrontmatter(files[skillMain])
	if err != nil {
		return skillSnapshot{}, err
	}
	name := meta["name"].(string)
	if directoryName != "" && directoryName != name {
		return skillSnapshot{}, fmt.Errorf("skill name %q must match directory %q", name, directoryName)
	}
	hashes := make(map[string]string, len(files))
	for filename, data := range files {
		hashes[filename] = skillDigest(data)
	}
	return skillSnapshot{name: name, frontmatter: meta, files: files, digest: digest(hashes)}, nil
}

func readSkillDirectory(dir, directoryName string) (skillSnapshot, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return skillSnapshot{}, err
	}
	defer root.Close()
	return readSkillRoot(root, dir, directoryName, excludeSkillMetadata)
}

type skillExclusion func(string, fs.DirEntry) bool

func excludeSkillMetadata(filename string, entry fs.DirEntry) bool {
	if !entry.IsDir() {
		return false
	}
	if entry.Name() == "configs" && filepath.Base(filepath.Dir(filename)) == ".tavi" {
		return true
	}
	_, err := os.Lstat(filepath.Join(filename, skillStoreMarker))
	return err == nil
}

func readSkillRoot(root *os.Root, rootDir, directoryName string, exclude skillExclusion) (skillSnapshot, error) {
	files := map[string][]byte{}
	remaining := maxSkillBytes
	err := fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name != "." && (entry.Name() == ".git" || (exclude != nil && exclude(filepath.Join(rootDir, filepath.FromSlash(name)), entry))) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		if !skillFilePath(name) || !entry.Type().IsRegular() {
			return fmt.Errorf("expected a regular skill file: %q", name)
		}
		if len(files) >= maxSkillFiles {
			return fmt.Errorf("skill exceeds the %d file limit", maxSkillFiles)
		}
		f, err := root.Open(filepath.FromSlash(name))
		if err != nil {
			return err
		}
		data, readErr := io.ReadAll(io.LimitReader(f, int64(remaining)+1))
		f.Close()
		if readErr != nil {
			return readErr
		}
		if len(data) > remaining {
			return fmt.Errorf("skill exceeds the 16 MiB content limit")
		}
		files[name] = data
		remaining -= len(data)
		return nil
	})
	if err != nil {
		return skillSnapshot{}, err
	}
	return newSkillSnapshot(files, directoryName)
}

func chooseSkillPath(paths []string, selected string) (string, error) {
	var matches []string
	for _, candidate := range paths {
		if selected == "" || candidate == selected || path.Base(candidate) == selected {
			matches = append(matches, candidate)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return "", failure("SKILL_NOT_FOUND", "no matching SKILL.md in the source", 2)
	default:
		return "", failure("SKILL_AMBIGUOUS", "select one skill with --skill: "+strings.Join(matches, ", "), 2)
	}
}
