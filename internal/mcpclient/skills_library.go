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
	Profile string      `json:"profile"`
}

type skillLock struct {
	Version  int                               `json:"version"`
	Profiles map[string]map[string]skillSource `json:"profiles"`
}

const skillLockVersion = 2

func OpenSkillLibrary(cfg *Config, home string) (*SkillLibrary, error) {
	base := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(base) {
		if !filepath.IsAbs(home) {
			return nil, failure("SKILL_STORE", "user data directory is unavailable", 2)
		}
		base = filepath.Join(home, ".local", "share")
	}
	lockName := "skills.lock.json"
	if filepath.Base(cfg.Path) != config.MCPFile {
		lockName = filepath.Base(cfg.Path) + ".skills.lock.json"
	}
	return &SkillLibrary{ConfigPath: cfg.Path, lockPath: filepath.Join(filepath.Dir(cfg.Path), lockName),
		root: canonicalSkillPath(filepath.Join(base, "tavi", "skills")), dir: cfg.Dir}, nil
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
	var lock skillLock
	raw, err := os.ReadFile(l.lockPath)
	if os.IsNotExist(err) {
		return skillLock{Version: skillLockVersion, Profiles: map[string]map[string]skillSource{}}, nil
	}
	if err != nil {
		return lock, err
	}
	if len(raw) > MaxMessage || json.Unmarshal(raw, &lock) != nil || lock.Version != skillLockVersion || lock.Profiles == nil {
		return lock, failure("SKILL_LOCK_INVALID", "invalid skill lock: "+l.lockPath, 2)
	}
	for _, pins := range lock.Profiles {
		for name, source := range pins {
			if err := l.validateSource(name, source); err != nil {
				return lock, err
			}
		}
	}
	return lock, nil
}

func (l *SkillLibrary) validateSource(name string, source skillSource) error {
	if !validSkillName(name) || !hashPattern.MatchString(source.Digest) ||
		(source.Path != "." && !skillFilePath(source.Path)) || source.Source == "" {
		return failure("SKILL_LOCK_INVALID", "invalid locked skill: "+name, 2)
	}
	switch source.Kind {
	case "local":
		return nil
	case "git":
		checked, err := parseSkillSource(source.Source, source.Ref, l.dir)
		if err == nil && checked.Kind == "git" && checked.Source == source.Source && gitCommit.MatchString(source.Commit) {
			return nil
		}
	}
	return failure("SKILL_LOCK_INVALID", "invalid locked source: "+name, 2)
}

func saveSkillJSON(path string, data any) error {
	raw, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	return replaceFile(path, append(raw, '\n'))
}

func (l *SkillLibrary) readProfiles() (map[string]json.RawMessage, map[string]json.RawMessage, error) {
	document := map[string]json.RawMessage{}
	profiles := map[string]json.RawMessage{}
	raw, err := os.ReadFile(l.ConfigPath)
	if os.IsNotExist(err) {
		return document, profiles, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if len(raw) > MaxMessage || json.Unmarshal(bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf}), &document) != nil ||
		document == nil || (document["mcpServers"] == nil && document["mcpServerProfiles"] == nil) {
		return nil, nil, failure("CONFIG_INVALID", "invalid MCP configuration: "+l.ConfigPath, 2)
	}
	if raw := document["mcpServerProfiles"]; raw != nil && (json.Unmarshal(raw, &profiles) != nil || profiles == nil) {
		return nil, nil, failure("CONFIG_INVALID", "invalid MCP server profiles: "+l.ConfigPath, 2)
	}
	return document, profiles, nil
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
	case l.ConfigPath, l.lockPath, l.guardPath(), l.root,
		canonicalSkillPath(l.ConfigPath), canonicalSkillPath(l.lockPath), canonicalSkillPath(l.guardPath()):
		return true
	}
	return excludeSkillMetadata(filename, entry)
}

func (l *SkillLibrary) readProject(ctx context.Context) (skillLock, map[string]json.RawMessage, error) {
	read := func() (skillLock, map[string]json.RawMessage, error) {
		_, profiles, err := l.readProfiles()
		if err != nil {
			return skillLock{}, nil, err
		}
		lock, err := l.readLock()
		return lock, profiles, err
	}
	guard := l.guardPath()
	release, err := withFileLock(ctx, guard, os.O_RDONLY)
	if errors.Is(err, os.ErrNotExist) {
		// A first writer creates a permanent guard before changing either file.
		lock, profiles, readErr := read()
		if _, statErr := os.Lstat(guard); errors.Is(statErr, os.ErrNotExist) {
			return lock, profiles, readErr
		}
		release, err = withFileLock(ctx, guard, os.O_RDONLY)
	}
	if err != nil {
		return skillLock{}, nil, err
	}
	defer release()
	return read()
}

func (l *SkillLibrary) edit(ctx context.Context, configFirst bool, fn func(*skillLock, map[string]json.RawMessage) (bool, bool, error)) error {
	if err := l.prepareStore(); err != nil {
		return err
	}
	guard, err := withLock(ctx, l.guardPath())
	if err != nil {
		return err
	}
	defer guard()
	document, profiles, err := l.readProfiles()
	if err != nil {
		return err
	}
	lock, err := l.readLock()
	if err != nil {
		return err
	}
	writeLock, writeConfig, err := fn(&lock, profiles)
	if err != nil {
		return err
	}
	saveConfig := func() error {
		value, err := json.Marshal(profiles)
		if err != nil {
			return err
		}
		document["mcpServerProfiles"] = value
		return saveSkillJSON(l.ConfigPath, document)
	}
	// Add the pin before publishing a skill. Withdraw the skill before
	// deleting its pin, so an interrupted edit leaves a usable profile.
	if configFirst && writeConfig {
		if err := saveConfig(); err != nil {
			return err
		}
	}
	if writeLock {
		if err := saveSkillJSON(l.lockPath, lock); err != nil {
			return err
		}
	}
	if !configFirst && writeConfig {
		return saveConfig()
	}
	return nil
}

func (l *SkillLibrary) snapshot(name string, source skillSource) (skillSnapshot, error) {
	snapshot, err := readSkillDirectory(filepath.Join(l.root, "objects", source.Digest, name), name)
	if os.IsNotExist(err) {
		return skillSnapshot{}, failure("SKILL_NOT_INSTALLED", "run tavi mcp-server skills install --profile <name> to restore "+name, 2)
	}
	if err != nil || snapshot.digest != source.Digest {
		return skillSnapshot{}, failure("SKILL_INTEGRITY", "invalid installed content for "+name+"; run tavi mcp-server skills install --profile <name>", 3)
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

func (l *SkillLibrary) Add(ctx context.Context, input, selected, ref, profile string) (SkillRegistration, error) {
	source, err := parseSkillSource(input, ref, l.dir)
	if err != nil {
		return SkillRegistration{}, err
	}
	source = l.portableSource(source)
	var record SkillRegistration
	err = l.edit(ctx, false, func(lock *skillLock, profiles map[string]json.RawMessage) (bool, bool, error) {
		entry, err := parseServerProfile(profile, profiles[profile])
		if err != nil {
			return false, false, err
		}
		pins := lock.Profiles[profile]
		if pins == nil {
			pins = map[string]skillSource{}
			lock.Profiles[profile] = pins
		}
		registered, err := registeredSkill(pins, source, selected)
		if err != nil {
			return false, false, err
		}
		name, version := registered, pins[registered]
		if registered == "" {
			snapshot, resolved, err := l.fetch(ctx, source, selected, false)
			if err != nil {
				return false, false, err
			}
			name, version = snapshot.name, resolved
			if _, exists := pins[name]; exists {
				return false, false, failure("SKILL_EXISTS", "skill is already registered; use update for "+name, 2)
			}
			if err := l.store(ctx, snapshot); err != nil {
				return false, false, err
			}
		} else if err := l.ensureInstalled(ctx, name, version); err != nil {
			return false, false, err
		}
		bind := !slices.Contains(entry.Skills, name)
		if bind {
			err := setProfileSkills(profiles, profile, append(entry.Skills, name))
			if err != nil {
				return false, false, err
			}
		}
		pins[name] = version
		record = SkillRegistration{name, version, profile}
		return registered == "" || bind, bind, nil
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

func (l *SkillLibrary) Update(ctx context.Context, profile, name string) (SkillRegistration, error) {
	var record SkillRegistration
	err := l.edit(ctx, false, func(lock *skillLock, profiles map[string]json.RawMessage) (bool, bool, error) {
		entry, err := parseServerProfile(profile, profiles[profile])
		if err != nil {
			return false, false, err
		}
		source, ok := lock.Profiles[profile][name]
		if !ok || !slices.Contains(entry.Skills, name) {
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
		lock.Profiles[profile][name] = next
		record = SkillRegistration{name, next, profile}
		return next != source, false, nil
	})
	return record, err
}

func (l *SkillLibrary) Install(ctx context.Context, profile string) ([]SkillRegistration, error) {
	records, err := l.List(ctx, profile)
	if err != nil {
		return nil, err
	}
	if len(records) > 0 {
		if err := l.prepareStore(); err != nil {
			return nil, err
		}
	}
	for _, record := range records {
		if err := l.ensureInstalled(ctx, record.Name, record.Source); err != nil {
			return nil, err
		}
	}
	return records, nil
}

func (l *SkillLibrary) List(ctx context.Context, profile string) ([]SkillRegistration, error) {
	entry, sources, err := l.publication(ctx, profile)
	if err != nil {
		return nil, err
	}
	sort.Strings(entry.Skills)
	out := make([]SkillRegistration, 0, len(entry.Skills))
	for _, name := range entry.Skills {
		out = append(out, SkillRegistration{name, sources[name], profile})
	}
	return out, nil
}

func (l *SkillLibrary) Remove(ctx context.Context, profile, name string) error {
	return l.edit(ctx, true, func(lock *skillLock, profiles map[string]json.RawMessage) (bool, bool, error) {
		entry, err := parseServerProfile(profile, profiles[profile])
		if err != nil {
			return false, false, err
		}
		pins := lock.Profiles[profile]
		_, pinned := pins[name]
		bound := slices.Contains(entry.Skills, name)
		if !pinned && !bound {
			return false, false, skillNotRegistered(name)
		}
		if bound {
			names := slices.DeleteFunc(entry.Skills, func(old string) bool { return name == old })
			if err := setProfileSkills(profiles, profile, names); err != nil {
				return false, false, err
			}
		}
		delete(pins, name)
		return pinned, bound, nil
	})
}

func skillNotRegistered(name string) error {
	return failure("SKILL_NOT_REGISTERED", "skill is not registered: "+name, 2)
}

func setProfileSkills(profiles map[string]json.RawMessage, profile string, names []string) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(profiles[profile], &fields); err != nil {
		return err
	}
	sort.Strings(names)
	fields["skills"], _ = json.Marshal(names)
	var err error
	profiles[profile], err = json.Marshal(fields)
	return err
}

func (l *SkillLibrary) publication(ctx context.Context, name string) (ServerProfile, map[string]skillSource, error) {
	lock, profiles, err := l.readProject(ctx)
	if err != nil {
		return ServerProfile{}, nil, err
	}
	profile, err := parseServerProfile(name, profiles[name])
	if err != nil {
		return ServerProfile{}, nil, err
	}
	sources := make(map[string]skillSource, len(profile.Skills))
	pins := lock.Profiles[name]
	for _, skill := range profile.Skills {
		source, ok := pins[skill]
		if !ok {
			return ServerProfile{}, nil, skillNotRegistered(skill)
		}
		sources[skill] = source
	}
	return profile, sources, nil
}
