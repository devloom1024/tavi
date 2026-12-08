package mcpclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"tavi/internal/config"
)

type SkillLibrary struct {
	ConfigPath string
	lockPath   string
	root       string
	dir        string
}

type SkillRegistration struct {
	Name    string      `json:"name"`
	Source  skillSource `json:"source"`
	Servers []string    `json:"servers"`
}

type skillLock struct {
	Version int                    `json:"version"`
	Skills  map[string]skillSource `json:"skills"`
}

func OpenSkillLibrary(explicit string, global bool, dir, home string) (*SkillLibrary, error) {
	if global && explicit != "" {
		return nil, failure("INVALID_COMMAND", "--global cannot be combined with --config", 2)
	}
	if global {
		explicit = config.UserPath(home, config.MCPFile)
	} else if explicit == "" {
		explicit = os.Getenv("TAVI_MCP_CONFIG")
	}
	if explicit == "" {
		var err error
		explicit, _, err = config.FindProject(dir, home, config.MCPFile)
		if err != nil {
			return nil, err
		}
		if explicit == "" {
			if config.IsHome(dir, home) {
				explicit = config.UserPath(home, config.MCPFile)
			} else {
				explicit = config.Path(ProjectRoot(dir), config.MCPFile)
			}
		}
	}
	if !filepath.IsAbs(explicit) {
		explicit = filepath.Join(dir, explicit)
	}
	explicit = canonicalSkillPath(explicit)
	base := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(base) {
		if !filepath.IsAbs(home) {
			return nil, failure("SKILL_STORE", "user data directory is unavailable", 2)
		}
		base = filepath.Join(home, ".local", "share")
	}
	lockName := "skills.lock.json"
	if filepath.Base(explicit) != config.MCPFile {
		lockName = filepath.Base(explicit) + ".skills.lock.json"
	}
	return &SkillLibrary{ConfigPath: explicit, lockPath: filepath.Join(filepath.Dir(explicit), lockName),
		root: canonicalSkillPath(filepath.Join(base, "tavi", "skills")), dir: dir}, nil
}

// Resolve the existing portion of a path even when a project has not
// created its configuration directory yet.
func canonicalSkillPath(filename string) string {
	filename = filepath.Clean(filename)
	for current := filename; ; current = filepath.Dir(current) {
		resolved, err := filepath.EvalSymlinks(current)
		if err == nil {
			if relative, err := filepath.Rel(current, filename); err == nil {
				return filepath.Join(resolved, relative)
			}
		}
		if !os.IsNotExist(err) || filepath.Dir(current) == current {
			return filename
		}
	}
}

func (l *SkillLibrary) readLock() (skillLock, error) {
	lock := skillLock{Version: 1, Skills: map[string]skillSource{}}
	raw, err := os.ReadFile(l.lockPath)
	if os.IsNotExist(err) {
		return lock, nil
	}
	if err != nil {
		return lock, err
	}
	if len(raw) > MaxMessage || json.Unmarshal(raw, &lock) != nil || lock.Version != 1 || lock.Skills == nil {
		return lock, failure("SKILL_LOCK_INVALID", "invalid skill lock: "+l.lockPath, 2)
	}
	for name, source := range lock.Skills {
		if !validSkillName(name) || !hashPattern.MatchString(source.Digest) ||
			(source.Path != "." && !skillFilePath(source.Path)) || source.Source == "" {
			return lock, failure("SKILL_LOCK_INVALID", "invalid locked skill: "+name, 2)
		}
		switch source.Kind {
		case "local":
		case "git":
			checked, err := parseSkillSource(source.Source, source.Ref, l.dir)
			if err != nil || checked.Kind != "git" || checked.Source != source.Source || !gitCommit.MatchString(source.Commit) {
				return lock, failure("SKILL_LOCK_INVALID", "invalid locked Git source: "+name, 2)
			}
		default:
			return lock, failure("SKILL_LOCK_INVALID", "invalid skill source type: "+name, 2)
		}
	}
	return lock, nil
}

func saveSkillJSON(path string, data any) error {
	raw, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	return replaceFile(path, append(raw, '\n'))
}

func (l *SkillLibrary) readServers() (map[string]json.RawMessage, map[string]json.RawMessage, error) {
	document := map[string]json.RawMessage{}
	servers := map[string]json.RawMessage{}
	raw, err := os.ReadFile(l.ConfigPath)
	if os.IsNotExist(err) {
		return document, servers, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if len(raw) > MaxMessage || json.Unmarshal(bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf}), &document) != nil ||
		document == nil || json.Unmarshal(document["mcpServers"], &servers) != nil || servers == nil {
		return nil, nil, failure("CONFIG_INVALID", "invalid MCP configuration: "+l.ConfigPath, 2)
	}
	return document, servers, nil
}

func (l *SkillLibrary) guardPath() string {
	return filepath.Join(filepath.Dir(l.lockPath), "."+filepath.Base(l.lockPath)+".guard")
}

const skillStoreMarker = ".tavi-skill-store"

func (l *SkillLibrary) prepareStore() error {
	if err := os.MkdirAll(l.root, 0700); err != nil {
		return err
	}
	if err := protectDir(l.root); err != nil {
		return err
	}
	marker := filepath.Join(l.root, skillStoreMarker)
	f, err := os.OpenFile(marker, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return f.Close()
}

func (l *SkillLibrary) excludeSourceFile(filename string, entry fs.DirEntry) bool {
	filename = filepath.Clean(filename)
	switch filename {
	case l.ConfigPath, l.lockPath, l.guardPath(), l.root:
		return true
	}
	return excludeSkillMetadata(filename, entry)
}

func (l *SkillLibrary) readProject(ctx context.Context) (skillLock, map[string]json.RawMessage, error) {
	read := func() (skillLock, map[string]json.RawMessage, error) {
		lock, err := l.readLock()
		if err != nil {
			return lock, nil, err
		}
		_, servers, err := l.readServers()
		return lock, servers, err
	}

	guard := l.guardPath()
	release, err := withFileLock(ctx, guard, os.O_RDONLY)
	if errors.Is(err, os.ErrNotExist) {
		// A checkout may be read-only and have no guard yet. A first writer
		// creates a permanent guard before changing either file.
		lock, servers, readErr := read()
		if _, statErr := os.Lstat(guard); errors.Is(statErr, os.ErrNotExist) {
			return lock, servers, readErr
		}
		release, err = withFileLock(ctx, guard, os.O_RDONLY)
	}
	if err != nil {
		return skillLock{}, nil, err
	}
	defer release()
	return read()
}

func (l *SkillLibrary) edit(ctx context.Context, fn func(*skillLock, map[string]json.RawMessage) (bool, bool, error)) error {
	if err := l.prepareStore(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(l.ConfigPath), 0700); err != nil {
		return err
	}
	guard, err := withLock(ctx, l.guardPath())
	if err != nil {
		return err
	}
	defer guard()
	lock, err := l.readLock()
	if err != nil {
		return err
	}
	document, servers, err := l.readServers()
	if err != nil {
		return err
	}
	writeLock, writeConfig, err := fn(&lock, servers)
	if err != nil {
		return err
	}
	// Publishing the registration before the server binding keeps both usable
	// after interruption. Retrying an add reuses the registered version.
	if writeLock {
		if err := saveSkillJSON(l.lockPath, lock); err != nil {
			return err
		}
	}
	if writeConfig {
		value, err := json.Marshal(servers)
		if err != nil {
			return err
		}
		document["mcpServers"] = value
		return saveSkillJSON(l.ConfigPath, document)
	}
	return nil
}

func (l *SkillLibrary) snapshot(name string, source skillSource) (skillSnapshot, error) {
	snapshot, err := readSkillDirectory(filepath.Join(l.root, "objects", source.Digest, name), name)
	if os.IsNotExist(err) {
		return skillSnapshot{}, failure("SKILL_NOT_INSTALLED", "run tavi mcp skills install to restore "+name, 2)
	}
	if err != nil || snapshot.digest != source.Digest {
		return skillSnapshot{}, failure("SKILL_INTEGRITY", "invalid installed content for "+name+"; run tavi mcp skills install", 3)
	}
	return snapshot, nil
}

func (l *SkillLibrary) store(ctx context.Context, snapshot skillSnapshot) error {
	source := skillSource{Digest: snapshot.digest}
	if _, err := l.snapshot(snapshot.name, source); err == nil {
		return nil
	}
	dir := filepath.Join(l.root, "objects")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	guard, err := withLock(ctx, filepath.Join(l.root, "object-"+snapshot.digest+".lock"))
	if err != nil {
		return err
	}
	defer guard()
	if _, err := l.snapshot(snapshot.name, source); err == nil {
		return nil
	}
	temp, err := os.MkdirTemp(dir, ".skill-*")
	if err != nil {
		return err
	}
	defer func() {
		if temp != "" {
			_ = os.RemoveAll(temp)
		}
	}()
	staged := filepath.Join(temp, "new")
	for name, data := range snapshot.files {
		filename := filepath.Join(staged, snapshot.name, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(filename), 0700); err != nil {
			return err
		}
		f, err := os.OpenFile(filename, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, writeErr := f.Write(data)
		if err := errors.Join(writeErr, f.Close()); err != nil {
			return err
		}
	}
	target, old := filepath.Join(dir, snapshot.digest), filepath.Join(temp, "old")
	if err := os.Rename(target, old); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(staged, target); err != nil {
		if restore := os.Rename(old, target); restore != nil && !os.IsNotExist(restore) {
			// Retain the backup when a concurrent filesystem change prevents rollback.
			temp = ""
			return errors.Join(err, restore)
		}
		return err
	}
	return nil
}

func (l *SkillLibrary) absoluteSource(source skillSource) skillSource {
	if source.Kind == "local" {
		if !filepath.IsAbs(source.Source) {
			source.Source = filepath.Join(filepath.Dir(l.ConfigPath), source.Source)
		}
		source.Source = canonicalSkillPath(source.Source)
	}
	return source
}

func (l *SkillLibrary) portableSource(source skillSource) skillSource {
	if source.Kind == "local" {
		if relative, err := filepath.Rel(filepath.Dir(l.ConfigPath), source.Source); err == nil {
			source.Source = filepath.ToSlash(relative)
		}
	}
	return source
}

func (l *SkillLibrary) Add(ctx context.Context, input, selected, ref, server string) (SkillRegistration, error) {
	source, err := parseSkillSource(input, ref, l.dir)
	if err != nil {
		return SkillRegistration{}, err
	}
	source = l.portableSource(source)
	var record SkillRegistration
	err = l.edit(ctx, func(lock *skillLock, servers map[string]json.RawMessage) (bool, bool, error) {
		registered, err := registeredSkill(lock.Skills, source, selected)
		if err != nil {
			return false, false, err
		}
		name, version := registered, lock.Skills[registered]
		if registered == "" {
			snapshot, resolved, err := l.fetch(ctx, source, selected, false)
			if err != nil {
				return false, false, err
			}
			name, version = snapshot.name, resolved
			if _, exists := lock.Skills[name]; exists {
				return false, false, failure("SKILL_EXISTS", "skill is already registered; use update for "+name, 2)
			}
			if err := l.store(ctx, snapshot); err != nil {
				return false, false, err
			}
		} else if err := l.ensureInstalled(ctx, name, version); err != nil {
			return false, false, err
		}
		if server != "" {
			if err := changeSkillBinding(servers, server, name, true); err != nil {
				return false, false, err
			}
		}
		lock.Skills[name] = version
		record = SkillRegistration{name, version, boundServers(servers, name)}
		return registered == "", server != "", nil
	})
	return record, err
}

func registeredSkill(skills map[string]skillSource, source skillSource, selected string) (string, error) {
	var matches []string
	for name, old := range skills {
		if old.Kind == source.Kind && old.Source == source.Source && old.Ref == source.Ref &&
			(selected == "" || selected == name || selected == old.Path) {
			matches = append(matches, name)
		}
	}
	switch len(matches) {
	case 0:
		return "", nil
	case 1:
		return matches[0], nil
	default:
		sort.Strings(matches)
		return "", failure("SKILL_AMBIGUOUS", "select one skill with --skill: "+strings.Join(matches, ", "), 2)
	}
}

func (l *SkillLibrary) fetch(ctx context.Context, source skillSource, selected string, locked bool) (skillSnapshot, skillSource, error) {
	snapshot, resolved, err := fetchSkill(ctx, l.absoluteSource(source), selected, locked, l.excludeSourceFile)
	return snapshot, l.portableSource(resolved), err
}

func (l *SkillLibrary) ensureInstalled(ctx context.Context, name string, source skillSource) error {
	if _, err := l.snapshot(name, source); err == nil {
		return nil
	}
	snapshot, _, err := l.fetch(ctx, source, "", true)
	if err != nil {
		return err
	}
	if snapshot.name != name {
		return failure("SKILL_INTEGRITY", "skill name does not match the lock: "+name, 3)
	}
	return l.store(ctx, snapshot)
}

func (l *SkillLibrary) Update(ctx context.Context, name string) (SkillRegistration, error) {
	var record SkillRegistration
	err := l.edit(ctx, func(lock *skillLock, servers map[string]json.RawMessage) (bool, bool, error) {
		source, ok := lock.Skills[name]
		if !ok {
			return false, false, skillNotRegistered(name)
		}
		snapshot, next, err := l.fetch(ctx, source, "", false)
		if err != nil {
			return false, false, err
		}
		if snapshot.name != name {
			return false, false, failure("SKILL_CHANGED", "source skill was renamed: "+name, 3)
		}
		if err := l.store(ctx, snapshot); err != nil {
			return false, false, err
		}
		lock.Skills[name] = next
		record = SkillRegistration{name, next, boundServers(servers, name)}
		return next != source, false, nil
	})
	return record, err
}

func (l *SkillLibrary) Install(ctx context.Context, server string) ([]SkillRegistration, error) {
	records := []SkillRegistration{}
	err := l.edit(ctx, func(lock *skillLock, servers map[string]json.RawMessage) (bool, bool, error) {
		names := sortedSkillNames(lock.Skills)
		if server != "" {
			var err error
			names, err = serverSkillNames(servers, server)
			if err != nil {
				return false, false, err
			}
		}
		for _, name := range names {
			source, ok := lock.Skills[name]
			if !ok {
				return false, false, skillNotRegistered(name)
			}
			if err := l.ensureInstalled(ctx, name, source); err != nil {
				return false, false, err
			}
			records = append(records, SkillRegistration{name, source, boundServers(servers, name)})
		}
		return false, false, nil
	})
	return records, err
}

func (l *SkillLibrary) List(ctx context.Context) ([]SkillRegistration, error) {
	lock, servers, err := l.readProject(ctx)
	if err != nil {
		return nil, err
	}
	out := []SkillRegistration{}
	for _, name := range sortedSkillNames(lock.Skills) {
		out = append(out, SkillRegistration{name, lock.Skills[name], boundServers(servers, name)})
	}
	return out, nil
}

func (l *SkillLibrary) Bind(ctx context.Context, server, name string, enable bool) error {
	return l.edit(ctx, func(lock *skillLock, servers map[string]json.RawMessage) (bool, bool, error) {
		if _, ok := lock.Skills[name]; enable && !ok {
			return false, false, skillNotRegistered(name)
		}
		err := changeSkillBinding(servers, server, name, enable)
		return false, err == nil, err
	})
}

func (l *SkillLibrary) Remove(ctx context.Context, name string) error {
	return l.edit(ctx, func(lock *skillLock, servers map[string]json.RawMessage) (bool, bool, error) {
		if _, ok := lock.Skills[name]; !ok {
			return false, false, skillNotRegistered(name)
		}
		if bound := boundServers(servers, name); len(bound) != 0 {
			return false, false, failure("SKILL_IN_USE", "skill is assigned to: "+strings.Join(bound, ", "), 2)
		}
		delete(lock.Skills, name)
		return true, false, nil
	})
}

func skillNotRegistered(name string) error {
	return failure("SKILL_NOT_REGISTERED", "skill is not registered: "+name, 2)
}

func sortedSkillNames(skills map[string]skillSource) []string {
	names := make([]string, 0, len(skills))
	for name := range skills {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func serverSkillNames(servers map[string]json.RawMessage, server string) ([]string, error) {
	raw, ok := servers[server]
	if !ok {
		return nil, failure("SERVER_NOT_FOUND", "unknown server: "+server, 2)
	}
	var entry ServerConfig
	if json.Unmarshal(raw, &entry) != nil || entry.Skills == nil || entry.Command != "" || entry.URL != "" {
		return nil, failure("SKILL_SERVER_INVALID", "server is not a Tavi skill publisher: "+server, 2)
	}
	seen := map[string]bool{}
	for _, name := range entry.Skills {
		if !validSkillName(name) || seen[name] {
			return nil, failure("CONFIG_INVALID", "invalid or duplicate skill in server: "+server, 2)
		}
		seen[name] = true
	}
	return entry.Skills, nil
}

func boundServers(servers map[string]json.RawMessage, name string) []string {
	out := []string{}
	for server := range servers {
		names, _ := serverSkillNames(servers, server)
		if slices.Contains(names, name) {
			out = append(out, server)
		}
	}
	sort.Strings(out)
	return out
}

func changeSkillBinding(servers map[string]json.RawMessage, server, name string, enable bool) error {
	if strings.TrimSpace(server) == "" || !validSkillName(name) {
		return failure("INVALID_COMMAND", "expected a server and a valid skill name", 2)
	}
	fields := map[string]json.RawMessage{}
	names := []string{}
	if raw, ok := servers[server]; ok {
		var err error
		names, err = serverSkillNames(servers, server)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &fields); err != nil {
			return err
		}
	} else if !enable {
		return failure("SERVER_NOT_FOUND", "unknown server: "+server, 2)
	}
	if enable && !slices.Contains(names, name) {
		names = append(names, name)
	} else if !enable {
		names = slices.DeleteFunc(names, func(old string) bool { return name == old })
	}
	sort.Strings(names)
	fields["skills"], _ = json.Marshal(names)
	var err error
	servers[server], err = json.Marshal(fields)
	return err
}

func (l *SkillLibrary) publisherSources(ctx context.Context, server string) ([]string, map[string]skillSource, error) {
	lock, servers, err := l.readProject(ctx)
	if err != nil {
		return nil, nil, err
	}
	names, err := serverSkillNames(servers, server)
	if err != nil {
		return nil, nil, err
	}
	sources := make(map[string]skillSource, len(names))
	for _, name := range names {
		source, ok := lock.Skills[name]
		if !ok {
			return nil, nil, skillNotRegistered(name)
		}
		sources[name] = source
	}
	return names, sources, nil
}
