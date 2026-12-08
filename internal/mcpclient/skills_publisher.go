package mcpclient

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func (l *SkillLibrary) snapshots(names []string, sources map[string]skillSource) ([]skillSnapshot, error) {
	snapshots := make([]skillSnapshot, 0, len(names))
	for _, name := range names {
		source := sources[name]
		snapshot, err := l.snapshot(name, source)
		if err != nil {
			return nil, err
		}
		snapshots = append(snapshots, snapshot)
	}
	return snapshots, nil
}

type publisherWriter struct{ io.Writer }

func (publisherWriter) Close() error { return nil }

func serveStdio(ctx context.Context, server *mcp.Server, in io.Reader, out io.Writer) error {
	reader, ok := in.(io.ReadCloser)
	if !ok {
		reader = io.NopCloser(in)
	}
	return server.Run(ctx, &mcp.IOTransport{Reader: reader, Writer: publisherWriter{out}, MaxLineLength: MaxMessage})
}

func newPublisher(name string, snapshots []skillSnapshot) (*mcp.Server, error) {
	options := &mcp.ServerOptions{}
	if snapshots != nil {
		options.Capabilities = &mcp.ServerCapabilities{
			Resources:  &mcp.ResourceCapabilities{},
			Extensions: map[string]any{skillsExtension: map[string]any{}},
		}
	}
	server := mcp.NewServer(&mcp.Implementation{Name: name, Version: ClientVersion}, options)
	if snapshots == nil {
		return server, nil
	}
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
		extension := path.Ext(name)
		mimeType := mime.TypeByExtension(extension)
		if strings.EqualFold(extension, ".md") {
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
