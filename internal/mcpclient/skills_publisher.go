package mcpclient

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func (l *SkillLibrary) Serve(ctx context.Context, server string, in io.Reader, out io.Writer) error {
	names, sources, err := l.publisherSources(ctx, server)
	if err != nil {
		return err
	}
	snapshots := make([]skillSnapshot, 0, len(names))
	for _, name := range names {
		source := sources[name]
		snapshot, err := l.snapshot(name, source)
		if err != nil {
			return err
		}
		snapshots = append(snapshots, snapshot)
	}
	return serveSkillSnapshots(ctx, snapshots, in, out)
}

func ServeSkillDirectory(ctx context.Context, dir string, in io.Reader, out io.Writer) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if main, err := os.Lstat(filepath.Join(dir, skillMain)); err == nil && main.Mode().IsRegular() {
		snapshot, err := readSkillDirectory(dir, filepath.Base(filepath.Clean(dir)))
		if err != nil {
			return failure("SKILL_INVALID", err.Error(), 2)
		}
		return serveSkillSnapshots(ctx, []skillSnapshot{snapshot}, in, out)
	}
	children, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var snapshots []skillSnapshot
	for _, child := range children {
		if !child.IsDir() || child.Name() == ".git" {
			continue
		}
		childDir := filepath.Join(dir, child.Name())
		if _, err := os.Lstat(filepath.Join(childDir, skillMain)); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return err
		}
		snapshot, err := readSkillDirectory(childDir, child.Name())
		if err != nil {
			return failure("SKILL_INVALID", err.Error(), 2)
		}
		snapshots = append(snapshots, snapshot)
	}
	return serveSkillSnapshots(ctx, snapshots, in, out)
}

type publisherWriter struct{ io.Writer }

func (publisherWriter) Close() error { return nil }

func serveSkillSnapshots(ctx context.Context, snapshots []skillSnapshot, in io.Reader, out io.Writer) error {
	server, err := skillPublisher(snapshots)
	if err != nil {
		return err
	}
	reader, ok := in.(io.ReadCloser)
	if !ok {
		reader = io.NopCloser(in)
	}
	return server.Run(ctx, &mcp.IOTransport{Reader: reader, Writer: publisherWriter{out}, MaxLineLength: MaxMessage})
}

func skillPublisher(snapshots []skillSnapshot) (*mcp.Server, error) {
	server := mcp.NewServer(&mcp.Implementation{Name: "tavi-skills", Version: ClientVersion}, &mcp.ServerOptions{
		Capabilities: &mcp.ServerCapabilities{
			Resources:  &mcp.ResourceCapabilities{},
			Extensions: map[string]any{skillsExtension: map[string]any{}},
		},
	})
	entries := make([]SkillEntry, 0, len(snapshots))
	byURI := map[string]SkillEntry{}
	reply := skillReply{ResultType: "complete", Cacheable: mcp.Cacheable{CacheScope: "private"}}
	for _, snapshot := range snapshots {
		entry, err := addPublishedSkill(server, snapshot)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
		byURI[entry.URI] = entry
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].URI < entries[j].URI })
	if err := mcp.AddReceivingCustomMethod(server, skillsList, func(_ context.Context, _ *mcp.ServerSession, params *listSkillsParams) (*listSkillsResult, error) {
		start := 0
		if params != nil && params.Cursor != "" {
			var err error
			start, err = strconv.Atoi(params.Cursor)
			if err != nil || start < 0 || start >= len(entries) {
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "invalid skill catalog cursor"}
			}
		}
		end := min(start+20, len(entries))
		page := &listSkillsResult{skillReply: reply, Skills: entries[start:end]}
		if end < len(entries) {
			page.NextCursor = strconv.Itoa(end)
		}
		return page, nil
	}); err != nil {
		return nil, err
	}
	err := mcp.AddReceivingCustomMethod(server, skillsGet, func(_ context.Context, _ *mcp.ServerSession, params *getSkillParams) (*getSkillResult, error) {
		if params != nil {
			if entry, ok := byURI[params.URI]; ok {
				return &getSkillResult{skillReply: reply, Skill: entry}, nil
			}
		}
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "unknown skill URI"}
	})
	return server, err
}

func addPublishedSkill(server *mcp.Server, snapshot skillSnapshot) (SkillEntry, error) {
	main := url.URL{Scheme: "skill", Host: snapshot.name, Path: "/" + skillMain}
	summary := snapshot.frontmatter["description"].(string)
	entry := SkillEntry{URI: main.String(), Frontmatter: map[string]json.RawMessage{}}
	for key, value := range snapshot.frontmatter {
		raw, err := json.Marshal(value)
		if err != nil {
			return SkillEntry{}, failure("SKILL_INVALID", "frontmatter cannot be represented in JSON: "+snapshot.name, 2)
		}
		entry.Frontmatter[key] = raw
	}
	names := make([]string, 0, len(snapshot.files))
	for name := range snapshot.files {
		names = append(names, name)
	}
	sort.Strings(names)
	files := make([]SkillResource, 0, len(names))
	for _, name := range names {
		u := url.URL{Scheme: "skill", Host: snapshot.name, Path: "/" + name}
		uri := u.String()
		data := snapshot.files[name]
		size := len(data)
		files = append(files, SkillResource{URI: uri, Digest: "sha256:" + skillDigest(data), Size: &size})
		mimeType := mime.TypeByExtension(path.Ext(name))
		if name == skillMain {
			mimeType = "text/markdown"
		}
		resource := &mcp.Resource{URI: uri, Name: path.Base(name), MIMEType: mimeType}
		if name == skillMain {
			resource.Name, resource.Description = snapshot.name, summary
		}
		server.AddResource(resource, func(_ context.Context, _ *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			content := &mcp.ResourceContents{URI: uri, MIMEType: mimeType}
			if len(data) > 0 && len(data) <= 512*1024 && utf8.Valid(data) && strings.HasPrefix(mimeType, "text/") {
				content.Text = string(data)
			} else {
				content.Blob = data
			}
			return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{content}, Cacheable: mcp.Cacheable{CacheScope: "private"}}, nil
		})
	}
	var err error
	entry.Resources, err = json.Marshal(files)
	return entry, err
}
