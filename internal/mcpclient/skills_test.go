package mcpclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestSkillLibraryRestoresLockedGitCommit(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("system Git is unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	source := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		command := exec.CommandContext(ctx, git, args...)
		command.Dir = source
		if out, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", args[0], err, out)
		}
	}
	run("init", "--quiet", "--template=")
	main := filepath.Join(source, "review-pr", skillMain)
	file := filepath.Join(source, "review-pr", "references", "check.md")
	put(t, main, "---\nname: review-pr\ndescription: Review a PR\n---\nRead references/check.md.\n")
	put(t, file, "first")
	commit := func() {
		run("add", ".")
		run("-c", "user.name=Tavi", "-c", "user.email=tavi@example.test", "-c", "commit.gpgsign=false", "commit", "--quiet", "-m", "fixture")
	}
	commit()
	gitPath := filepath.ToSlash(source)
	if runtime.GOOS == "windows" {
		gitPath = "/" + gitPath
	}
	remote := (&url.URL{Scheme: "file", Path: gitPath}).String()
	project := t.TempDir()
	configFile := filepath.Join(project, "config.mcp.json")
	open := func() *SkillLibrary {
		t.Helper()
		library, err := OpenSkillLibrary(configFile, false, project, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return library
	}
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	first := open()
	registered, err := first.Add(ctx, remote, "review-pr", "", "")
	if err != nil || !gitCommit.MatchString(registered.Source.Commit) {
		t.Fatal(registered, err)
	}
	put(t, file, "second")
	commit()

	// Model a retry after the lock was saved but the server was not yet
	// assigned. Advancing HEAD must not make the retry update the pin.
	retried, err := first.Add(ctx, remote, "review-pr", "", "review")
	if err != nil || retried.Source != registered.Source || len(retried.Servers) != 1 || retried.Servers[0] != "review" {
		t.Fatal(retried, err)
	}

	t.Setenv("XDG_DATA_HOME", t.TempDir())
	restored := open()
	installed, err := restored.Install(ctx, "review")
	if err != nil || len(installed) != 1 || installed[0].Source != registered.Source {
		t.Fatal(installed, err)
	}
	check := func(reg SkillRegistration, want string) {
		t.Helper()
		got, err := restored.snapshot(reg.Name, reg.Source)
		if err != nil || string(got.files["references/check.md"]) != want {
			t.Fatal(got, err)
		}
	}
	check(registered, "first")
	updated, err := restored.Update(ctx, "review-pr")
	if err != nil || updated.Source.Commit == registered.Source.Commit {
		t.Fatal(updated, err)
	}
	check(updated, "second")
	put(t, main, "broken skill")
	commit()
	if _, err = restored.Update(ctx, "review-pr"); err == nil {
		t.Fatal("updated the lock with an invalid skill")
	}
	current, err := restored.List(ctx)
	if err != nil || len(current) != 1 || current[0].Source != updated.Source {
		t.Fatal(current, err)
	}
	check(updated, "second")
}

func TestSkillLibraryRestoresSkillFromProjectRoot(t *testing.T) {
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "review-pr")
	put(t, filepath.Join(root, skillMain), "---\nname: review-pr\ndescription: Review changes\n---\nRead notes.\n")
	put(t, filepath.Join(root, "notes.md"), "notes")
	// Keep the previous object store inside the source, to verify that an
	// install with a different XDG_DATA_HOME still ignores it.
	t.Setenv("XDG_DATA_HOME", filepath.Join(root, "data"))
	library, err := OpenSkillLibrary("", false, root, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	first, err := library.Add(ctx, ".", "", "", "review")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	restored, err := OpenSkillLibrary("", false, root, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := restored.Install(ctx, "review"); err != nil {
		t.Fatal(err)
	}
	updated, err := restored.Update(ctx, first.Name)
	if err != nil || updated.Source.Digest != first.Source.Digest {
		t.Fatal(updated, err)
	}
	snapshot, err := restored.snapshot(first.Name, first.Source)
	if err != nil || len(snapshot.files) != 2 || string(snapshot.files["notes.md"]) != "notes" {
		t.Fatal(snapshot.files, err)
	}
}

func TestSkillLibraryProjectGuardSpansDataDirectories(t *testing.T) {
	ctx := context.Background()
	project := t.TempDir()
	configFile := filepath.Join(project, "config.mcp.json")
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	first, err := OpenSkillLibrary(configFile, false, project, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	release, err := withLock(ctx, first.guardPath())
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	t.Setenv("XDG_DATA_HOME", t.TempDir())
	second, err := OpenSkillLibrary(configFile, false, project, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	deadline, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, _, err := second.publisherSources(deadline, "review"); !isErrorCode(err, "TIMEOUT") {
		t.Fatalf("publication read did not wait on the project guard: %v", err)
	}
	deadline, cancelWrite := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancelWrite()
	if err := second.Bind(deadline, "review", "review-pr", true); !isErrorCode(err, "TIMEOUT") {
		t.Fatalf("write did not wait on the project guard: %v", err)
	}
}

func isErrorCode(err error, code string) bool {
	var typed *Error
	return errors.As(err, &typed) && typed.Code == code
}

func TestMCPCLISkillsAndToolCatalog(t *testing.T) {
	p := fixtureProvider(t)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("MCP_FIXTURE_TOOL_CATALOG", "1")
	project := t.TempDir()
	if err := os.Mkdir(filepath.Join(project, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	cfg, _ := fixtureConfig(t, p, project, "60s")
	var a map[string]any
	if err := json.Unmarshal(cfg.Servers["fixture"], &a); err != nil {
		t.Fatal(err)
	}
	serverCache := filepath.Join(project, "server-cache")
	a["env"] = map[string]string{
		"MCP_FIXTURE_STARTS": filepath.Join(project, "starts"),
		"MCP_FIXTURE_LISTS":  filepath.Join(project, "lists"),
		"XDG_CACHE_HOME":     serverCache,
	}
	raw, err := json.Marshal(map[string]any{"mcpServers": map[string]any{"fixture": a, "other": map[string]string{"command": "no-such-mcp-fixture"}}})
	if err != nil {
		t.Fatal(err)
	}
	put(t, cfg.Path, string(raw))
	cleanupWorkers(t, p, project)
	binary := buildMCPTestCLI(t)
	run := func(want string, args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		command := exec.CommandContext(ctx, binary, append([]string{"mcp", "--json"}, args...)...)
		command.Dir = project
		var stderr bytes.Buffer
		command.Stderr = &stderr
		output, err := command.Output()
		if want == "" {
			if err != nil {
				t.Fatalf("%s: %s, %s %v", strings.Join(args, " "), output, stderr.String(), err)
			}
		} else if err == nil || !strings.Contains(stderr.String(), fmt.Sprintf(`"code":"%s"`, want)) {
			t.Fatalf("want %s: %s, %s %v", want, output, stderr.String(), err)
		}
		return string(output)
	}
	cold := run("", "grep", "*echo*", "--cached")
	if !strings.Contains(cold, `"catalog": "missing"`) {
		t.Fatal(cold)
	}
	if _, err := os.Stat(filepath.Join(project, "starts")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("cached search started a server", err)
	}
	scoped := run("", "grep", "*echo*", "--server", "fixture")
	if !strings.Contains(scoped, `"name": "echo"`) || strings.Contains(scoped, "other") {
		t.Fatal(scoped)
	}
	cached := run("", "grep", "*echo*", "--cached")
	if !strings.Contains(cached, `"name": "echo"`) || !strings.Contains(cached, `"catalog": "ready"`) || strings.Contains(cached, "inputSchema") {
		t.Fatal(cached)
	}
	if _, err := os.Stat(serverCache); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("worker placed the catalog in the server's cache directory", err)
	}
	before, _ := os.ReadFile(filepath.Join(project, "lists"))
	if len(before) == 0 {
		t.Fatal("fixture did not record live tool listing")
	}
	if detail := run("", "info", "fixture", "echo"); !strings.Contains(detail, "inputSchema") {
		t.Fatal(detail)
	}
	run("", "call", "fixture", "echo", "{}")
	after, _ := os.ReadFile(filepath.Join(project, "lists"))
	if !bytes.Equal(before, after) {
		t.Fatal("warm detail or call fetched the tool list again", string(before), string(after))
	}

	dir := filepath.Join(project, "review-pr")
	put(t, filepath.Join(dir, skillMain), "---\nname: review-pr\ndescription: Review a PR\n---\nRead references/check.md.\n")
	file := filepath.Join(dir, "references", "check.md")
	put(t, file, "check")
	run("", "skills", "add", "./review-pr", "--server", "review")
	inspect := exec.Command(binary, "config", "mcp")
	inspect.Dir = project
	if output, err := inspect.CombinedOutput(); err != nil || !bytes.Contains(output, []byte("review (stdio)")) {
		t.Fatalf("configuration summary did not identify the skill publisher: %s, %v", output, err)
	}

	listed := run("", "skills", "list", "--server", "review")
	if !strings.Contains(listed, "skill://review-pr/SKILL.md") || strings.Contains(listed, "check.md") {
		t.Fatal(listed)
	}
	shown := run("", "skills", "show", "review-pr", "--server", "review")
	var show struct {
		Revision string `json:"revision"`
		Markdown string `json:"markdown"`
	}
	if json.Unmarshal([]byte(shown), &show) != nil || show.Revision == "" || !strings.Contains(show.Markdown, "Read references/check.md") {
		t.Fatal(shown)
	}
	read := func(want, filename string) string {
		return run(want, "skills", "read", "review-pr", filename, "--server", "review", "--revision", show.Revision)
	}
	if result := read("", "references/check.md"); !strings.Contains(result, `"text": "check"`) {
		t.Fatal(result)
	}
	read("SKILL_FILE_NOT_FOUND", "../config.mcp.json")
	put(t, file, "changed")
	run("", "skills", "update", "review-pr")
	read("SKILL_CHANGED", "references/check.md")
}
