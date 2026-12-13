package mcpclient

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

type skillSource struct {
	Kind   string `json:"kind"`
	Source string `json:"source"`
	Path   string `json:"path"`
	Ref    string `json:"ref,omitempty"`
	Commit string `json:"commit,omitempty"`
	Digest string `json:"digest"`
}

var githubRepository = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
var gitCommit = regexp.MustCompile(`^[a-f0-9]{40}([a-f0-9]{24})?$`)

func parseSkillSource(input, ref, dir string) (skillSource, error) {
	filename := input
	if !filepath.IsAbs(filename) {
		filename = filepath.Join(dir, filename)
	}
	if info, err := os.Stat(filename); err == nil {
		if ref != "" || !info.IsDir() {
			return skillSource{}, failure("SKILL_SOURCE", "local sources must be directories and do not accept --ref", 2)
		}
		return skillSource{Kind: "local", Source: canonicalSkillPath(filename)}, nil
	}
	if githubRepository.MatchString(input) && !strings.HasPrefix(input, ".") {
		input = "https://github.com/" + input
	}
	if u, err := url.Parse(input); err == nil && (u.Scheme == "https" || u.Scheme == "ssh") && u.Host != "" && u.Fragment == "" && u.RawQuery == "" {
		if u.User != nil {
			if _, password := u.User.Password(); password || u.Scheme == "https" {
				return skillSource{}, failure("SKILL_SOURCE", "use system Git credential configuration for repository authentication", 2)
			}
		}
	} else if u, err := url.Parse(input); err != nil || u.Scheme != "file" || u.Host != "" || u.Path == "" {
		return skillSource{}, failure("SKILL_SOURCE", "use a local directory, owner/repo, or an HTTPS, SSH or file Git URL", 2)
	}
	if ref == "" {
		ref = "HEAD"
	}
	if strings.HasPrefix(ref, "-") || strings.ContainsAny(ref, " :*?~^\\\x00\r\n\t") {
		return skillSource{}, failure("SKILL_SOURCE", "invalid Git ref", 2)
	}
	return skillSource{Kind: "git", Source: input, Ref: ref}, nil
}

func fetchSkill(ctx context.Context, source skillSource, selected string, locked bool, exclude skillExclusion) (skillSnapshot, skillSource, error) {
	switch source.Kind {
	case "local":
		if source.Path == "" {
			path, err := findLocalSkill(source.Source, selected, exclude)
			if err != nil {
				return skillSnapshot{}, source, err
			}
			source.Path = path
		}
		if source.Path != "." && !skillFilePath(source.Path) {
			return skillSnapshot{}, source, failure("SKILL_SOURCE", "invalid local skill directory", 2)
		}
		dir := filepath.Join(source.Source, filepath.FromSlash(source.Path))
		root, err := os.OpenRoot(source.Source)
		if err != nil {
			return skillSnapshot{}, source, failure("SKILL_SOURCE", "cannot read local skill source", 2)
		}
		defer root.Close()
		child, err := root.OpenRoot(filepath.FromSlash(source.Path))
		if err != nil {
			return skillSnapshot{}, source, failure("SKILL_SOURCE", "cannot open local skill directory", 2)
		}
		defer child.Close()
		snapshot, err := readSkillRoot(child, dir, filepath.Base(dir), exclude)
		return checkedSkill(snapshot, source, locked, err)
	case "git":
		return fetchGitSkill(ctx, source, selected, locked)
	default:
		return skillSnapshot{}, source, failure("SKILL_SOURCE", "unknown skill source type", 2)
	}
}

func checkedSkill(snapshot skillSnapshot, source skillSource, locked bool, err error) (skillSnapshot, skillSource, error) {
	if err != nil {
		return skillSnapshot{}, source, failure("SKILL_INVALID", err.Error(), 2)
	}
	if locked && snapshot.digest != source.Digest {
		return skillSnapshot{}, source, failure("SKILL_INTEGRITY", "skill files do not match the locked content", 3)
	}
	source.Digest = snapshot.digest
	return snapshot, source, nil
}

func findLocalSkill(dir, selected string, exclude skillExclusion) (string, error) {
	if info, err := os.Lstat(filepath.Join(dir, skillMain)); err == nil && info.Mode().IsRegular() &&
		(selected == "" || selected == "." || selected == filepath.Base(dir)) {
		return ".", nil
	}
	var paths []string
	err := filepath.WalkDir(dir, func(filename string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && filename != dir && (entry.Name() == ".git" || (exclude != nil && exclude(filename, entry))) {
			return filepath.SkipDir
		}
		if entry.Type().IsRegular() && entry.Name() == skillMain {
			parent, err := filepath.Rel(dir, filepath.Dir(filename))
			if err != nil {
				return err
			}
			paths = append(paths, filepath.ToSlash(parent))
		}
		return nil
	})
	if err != nil {
		return "", failure("SKILL_SOURCE", "cannot inspect local skill source", 2)
	}
	return chooseSkillPath(paths, selected)
}

type gitRunner struct {
	binary string
	dir    string
	env    []string
}

func newSkillGit(dir string) (gitRunner, error) {
	binary, err := exec.LookPath("git")
	if err != nil {
		return gitRunner{}, failure("GIT_NOT_FOUND", "install system Git to fetch skills from a repository", 2)
	}
	cmd := exec.Command(binary)
	cmd.Env = slices.DeleteFunc(cmd.Environ(), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(key) {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_COMMON_DIR", "GIT_NAMESPACE", "GIT_TERMINAL_PROMPT":
			return true
		}
		return false
	})
	return gitRunner{binary: binary, dir: dir, env: append(cmd.Env, "GIT_TERMINAL_PROMPT=0")}, nil
}

var errGitOutputLimit = errors.New("Git output exceeds the allowed size")

type boundedGitOutput struct {
	buf   bytes.Buffer
	limit int
}

func (b *boundedGitOutput) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.buf.Len() {
		return 0, errGitOutputLimit
	}
	return b.buf.Write(p)
}

func (g gitRunner) run(ctx context.Context, limit int, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, g.binary, append([]string{"-c", "protocol.ext.allow=never", "-c", "core.hooksPath=" + filepath.Join(g.dir, "empty-hooks")}, args...)...)
	cmd.Dir, cmd.Env = g.dir, g.env
	output := boundedGitOutput{limit: limit}
	cmd.Stdout, cmd.Stderr = &output, io.Discard
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ContextError(ctx, false)
		}
		return nil, failure("SKILL_GIT_FAILED", "Git "+args[0]+" failed while reading the skill source", 3)
	}
	return output.buf.Bytes(), nil
}

func fetchGitSkill(ctx context.Context, source skillSource, selected string, locked bool) (skillSnapshot, skillSource, error) {
	dir, err := os.MkdirTemp("", "tavi-skill-git-*")
	if err != nil {
		return skillSnapshot{}, source, err
	}
	defer os.RemoveAll(dir)
	git, err := newSkillGit(dir)
	if err != nil {
		return skillSnapshot{}, source, err
	}
	if _, err = git.run(ctx, 8192, "init", "--bare", "--template="); err != nil {
		return skillSnapshot{}, source, err
	}
	target := source.Ref
	if locked {
		target = source.Commit
		if !gitCommit.MatchString(target) {
			return skillSnapshot{}, source, failure("SKILL_LOCK_INVALID", "invalid locked Git commit", 2)
		}
	}
	if _, err = git.run(ctx, 8192, "fetch", "--depth=1", "--no-tags", "--", source.Source, target); err != nil {
		if !locked || ctx.Err() != nil || source.Ref == target {
			return skillSnapshot{}, source, err
		}
		// Some hosts only allow fetching an advertised ref. Fetch its history
		// and still read the exact locked commit, even if the ref has moved.
		if _, err = git.run(ctx, 8192, "fetch", "--no-tags", "--", source.Source, source.Ref); err != nil {
			return skillSnapshot{}, source, err
		}
	} else if !locked {
		target = "FETCH_HEAD"
	}
	resolved, err := git.run(ctx, 256, "rev-parse", "--verify", "--end-of-options", target+"^{commit}")
	if err != nil {
		return skillSnapshot{}, source, err
	}
	source.Commit = strings.TrimSpace(string(resolved))
	tree, err := git.run(ctx, MaxMessage, "ls-tree", "-rz", "--full-tree", source.Commit)
	if err != nil {
		return skillSnapshot{}, source, err
	}
	snapshot, skillPath, err := readGitSkill(ctx, git, tree, source.Path, selected)
	if err != nil {
		return skillSnapshot{}, source, err
	}
	source.Path = skillPath
	return checkedSkill(snapshot, source, locked, nil)
}

func readGitSkill(ctx context.Context, git gitRunner, tree []byte, skillPath, selected string) (skillSnapshot, string, error) {
	entries := bytes.Split(tree, []byte{0})
	if skillPath == "" {
		var paths []string
		for _, entry := range entries {
			_, name, ok := strings.Cut(string(entry), "\t")
			if ok && path.Base(name) == skillMain {
				paths = append(paths, path.Dir(name))
			}
		}
		var err error
		skillPath, err = chooseSkillPath(paths, selected)
		if err != nil && selected != "" && len(paths) == 1 && paths[0] == "." {
			skillPath, err = ".", nil
		}
		if err != nil {
			return skillSnapshot{}, "", err
		}
	}
	var prefix, directoryName string
	if skillPath != "." {
		if !skillFilePath(skillPath) {
			return skillSnapshot{}, "", failure("SKILL_SOURCE", "invalid Git skill directory", 2)
		}
		prefix, directoryName = skillPath+"/", path.Base(skillPath)
	}
	files := map[string][]byte{}
	remaining := maxSkillBytes
	for _, entry := range entries {
		if len(entry) == 0 {
			continue
		}
		header, name, ok := strings.Cut(string(entry), "\t")
		if !ok || !strings.HasPrefix(name, prefix) {
			continue
		}
		filename := strings.TrimPrefix(name, prefix)
		fields := strings.Fields(header)
		if !skillFilePath(filename) || len(fields) != 3 || fields[1] != "blob" || (fields[0] != "100644" && fields[0] != "100755") {
			return skillSnapshot{}, "", failure("SKILL_INVALID", fmt.Sprintf("expected a regular skill file: %q", filename), 2)
		}
		if len(files) >= maxSkillFiles {
			return skillSnapshot{}, "", failure("SKILL_INVALID", "skill exceeds the 512 file limit", 2)
		}
		data, err := git.run(ctx, remaining, "cat-file", "blob", fields[2])
		if err != nil {
			return skillSnapshot{}, "", err
		}
		files[filename] = data
		remaining -= len(data)
	}
	snapshot, err := newSkillSnapshot(files, directoryName)
	if err != nil {
		return skillSnapshot{}, "", failure("SKILL_INVALID", err.Error(), 2)
	}
	if prefix == "" && selected != "" && selected != "." && selected != snapshot.name {
		return skillSnapshot{}, "", failure("SKILL_NOT_FOUND", "no matching SKILL.md in the source", 2)
	}
	return snapshot, skillPath, nil
}
