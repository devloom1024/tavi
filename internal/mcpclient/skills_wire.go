package mcpclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	skillsExtension = "io.modelcontextprotocol/skills"
	skillsList      = "skills/list"
	skillsGet       = "skills/get"
)

type SkillEntry struct {
	URI         string                     `json:"uri"`
	Frontmatter map[string]json.RawMessage `json:"frontmatter"`
	Resources   json.RawMessage            `json:"resources"`
}

type SkillResource struct {
	URI    string `json:"uri"`
	Digest string `json:"digest"`
	Size   *int   `json:"size"`
}

type SkillSummary struct {
	URI         string `json:"uri"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

func (entry SkillEntry) Summary() SkillSummary {
	summary := SkillSummary{URI: entry.URI}
	_ = json.Unmarshal(entry.Frontmatter["name"], &summary.Name)
	_ = json.Unmarshal(entry.Frontmatter["description"], &summary.Description)
	return summary
}

type SkillSummaryPage struct {
	Skills     []SkillSummary `json:"skills"`
	NextCursor string         `json:"nextCursor,omitempty"`
}

type listSkillsParams struct {
	mcp.ParamsBase
	Cursor string `json:"cursor,omitempty"`
}

type getSkillParams struct {
	mcp.ParamsBase
	URI string `json:"uri"`
}

type skillReply struct {
	mcp.ResultBase
	mcp.Cacheable
	ResultType string `json:"resultType"`
}

type listSkillsResult struct {
	skillReply
	Skills     []SkillEntry `json:"skills"`
	NextCursor string       `json:"nextCursor,omitempty"`
}

type getSkillResult struct {
	skillReply
	Skill SkillEntry `json:"skill"`
}

type SkillFile struct {
	MIMEType string `json:"mimeType,omitempty"`
	Data     []byte `json:"data"`
}

func registerSkillClient(client *mcp.Client) error {
	if err := mcp.AddSendingCustomMethod[*listSkillsParams, *listSkillsResult](client, skillsList); err != nil {
		return err
	}
	return mcp.AddSendingCustomMethod[*getSkillParams, *getSkillResult](client, skillsGet)
}

func (d *direct) supportsSkills() error {
	capabilities := d.session.InitializeResult().Capabilities
	if capabilities != nil && capabilities.Resources != nil {
		if _, ok := capabilities.Extensions[skillsExtension]; ok {
			return nil
		}
	}
	return failure("SKILLS_UNSUPPORTED", "server does not declare the MCP Skills extension", 2)
}

func (d *direct) ListSkillPage(ctx context.Context, cursor string) (SkillSummaryPage, error) {
	if err := d.supportsSkills(); err != nil {
		return SkillSummaryPage{}, err
	}
	page, err := mcp.CallCustomMethod[*listSkillsParams, *listSkillsResult](ctx, d.session, skillsList, &listSkillsParams{Cursor: cursor})
	if err != nil {
		return SkillSummaryPage{}, skillRPCError(ctx, "SKILLS_LIST_FAILED", "MCP skills/list failed")
	}
	if page.ResultType != "complete" || page.Skills == nil {
		return SkillSummaryPage{}, failure("SKILLS_RESPONSE_INVALID", "invalid skills/list result", 3)
	}
	out := SkillSummaryPage{Skills: make([]SkillSummary, 0, len(page.Skills)), NextCursor: page.NextCursor}
	for _, entry := range page.Skills {
		out.Skills = append(out.Skills, entry.Summary())
	}
	return out, nil
}

func walkSkillCatalog(ctx context.Context, connection Connection, visit func(SkillSummary)) error {
	seenCursors, seenURIs := map[string]bool{}, map[string]bool{}
	cursor := ""
	for {
		page, err := connection.ListSkillPage(ctx, cursor)
		if err != nil {
			return err
		}
		for _, skill := range page.Skills {
			if seenURIs[skill.URI] || skill.URI == "" {
				return failure("SKILLS_RESPONSE_INVALID", "invalid or repeated skill URI", 3)
			}
			seenURIs[skill.URI] = true
			visit(skill)
		}
		cursor = page.NextCursor
		if cursor == "" {
			return nil
		}
		if seenCursors[cursor] {
			return failure("INVALID_PAGINATION", "server repeated skill pagination cursor", 3)
		}
		seenCursors[cursor] = true
	}
}

func ListSkillSummaries(ctx context.Context, connection Connection) ([]SkillSummary, error) {
	out := []SkillSummary{}
	err := walkSkillCatalog(ctx, connection, func(skill SkillSummary) { out = append(out, skill) })
	return out, err
}

func (d *direct) GetSkillEntry(ctx context.Context, uri string) (SkillEntry, error) {
	if err := d.supportsSkills(); err != nil {
		return SkillEntry{}, err
	}
	reply, err := mcp.CallCustomMethod[*getSkillParams, *getSkillResult](ctx, d.session, skillsGet, &getSkillParams{URI: uri})
	if err != nil {
		var rpcErr *jsonrpc.Error
		if errors.As(err, &rpcErr) && rpcErr.Code == jsonrpc.CodeInvalidParams {
			return SkillEntry{}, failure("SKILL_NOT_FOUND", "server does not serve that skill URI", 2)
		}
		return SkillEntry{}, skillRPCError(ctx, "SKILL_GET_FAILED", "MCP skills/get failed")
	}
	if reply.ResultType != "complete" || reply.Skill.URI != uri {
		return SkillEntry{}, failure("SKILLS_RESPONSE_INVALID", "skill entry does not match the requested URI", 3)
	}
	return reply.Skill, nil
}

func (d *direct) ReadSkillResource(ctx context.Context, uri string) (SkillFile, error) {
	if err := d.supportsSkills(); err != nil {
		return SkillFile{}, err
	}
	reply, err := d.session.ReadResource(ctx, &mcp.ReadResourceParams{URI: uri})
	if err != nil {
		return SkillFile{}, skillRPCError(ctx, "SKILL_READ_FAILED", "MCP resources/read failed")
	}
	if len(reply.Contents) != 1 || reply.Contents[0] == nil || reply.Contents[0].URI != uri {
		return SkillFile{}, failure("SKILL_INTEGRITY", "resource response does not match the requested URI", 3)
	}
	content := reply.Contents[0]
	data := content.Blob
	if data == nil {
		data = []byte(content.Text)
	} else if content.Text != "" {
		return SkillFile{}, failure("SKILL_INTEGRITY", "resource included both text and binary content", 3)
	}
	return SkillFile{MIMEType: content.MIMEType, Data: data}, nil
}

func skillRPCError(ctx context.Context, code, message string) error {
	if ctx.Err() != nil {
		return ContextError(ctx, false)
	}
	return failure(code, message, 3)
}

func FindSkillEntry(ctx context.Context, connection Connection, selector string) (SkillEntry, error) {
	u, err := url.Parse(selector)
	if err == nil && u.IsAbs() {
		return connection.GetSkillEntry(ctx, selector)
	}
	matches := []string{}
	err = walkSkillCatalog(ctx, connection, func(skill SkillSummary) {
		if skill.Name == selector {
			matches = append(matches, skill.URI)
		}
	})
	if err != nil {
		return SkillEntry{}, err
	}
	switch len(matches) {
	case 0:
		return SkillEntry{}, failure("SKILL_NOT_FOUND", "skill is not listed: "+selector, 2)
	case 1:
		return connection.GetSkillEntry(ctx, matches[0])
	default:
		sort.Strings(matches)
		return SkillEntry{}, failure("SKILL_AMBIGUOUS", "select a skill URI: "+strings.Join(matches, ", "), 2)
	}
}

// SkillManifest binds the CLI revision and file paths to one originating server.
type SkillManifest struct {
	Revision string
	Files    map[string]SkillResource
	entry    SkillEntry
}

func ValidateSkillManifest(origin Resolved, entry SkillEntry) (SkillManifest, error) {
	summary := entry.Summary()
	main, err := url.Parse(entry.URI)
	if err != nil || !usableSkillURI(main) || path.Base(main.Path) != skillMain || !validSkillName(summary.Name) ||
		strings.TrimSpace(summary.Description) == "" || utf8.RuneCountInString(summary.Description) > 1024 {
		return SkillManifest{}, invalidManifest("invalid skill URI, name or description")
	}
	root := path.Dir(main.Path)
	directory := path.Base(root)
	if root == "/" {
		directory = main.Host
	}
	if directory != summary.Name {
		return SkillManifest{}, invalidManifest("skill name does not match the URI directory")
	}
	if bytes.Equal(bytes.TrimSpace(entry.Resources), []byte(`"dynamic"`)) {
		return SkillManifest{}, failure("SKILL_DYNAMIC_UNSUPPORTED", "this skill does not publish a verifiable file manifest", 2)
	}
	var resources []SkillResource
	if json.Unmarshal(entry.Resources, &resources) != nil || len(resources) == 0 || len(resources) > maxSkillFiles {
		return SkillManifest{}, invalidManifest("invalid skill file manifest")
	}
	files := make(map[string]SkillResource, len(resources))
	size := 0
	for _, resource := range resources {
		filename, valid := skillResourcePath(main, resource.URI)
		if !valid || resource.Size == nil || *resource.Size < 0 || *resource.Size > maxSkillBytes-size ||
			!strings.HasPrefix(resource.Digest, "sha256:") || !hashPattern.MatchString(strings.TrimPrefix(resource.Digest, "sha256:")) {
			return SkillManifest{}, invalidManifest("invalid skill file entry")
		}
		if _, exists := files[filename]; exists {
			return SkillManifest{}, invalidManifest("duplicate skill file entry")
		}
		files[filename] = resource
		size += *resource.Size
	}
	if files[skillMain].URI != entry.URI {
		return SkillManifest{}, invalidManifest("manifest does not include the requested SKILL.md")
	}
	revision := digest([]any{origin.Slot(), origin.Server, entry.URI, entry.Frontmatter, files})
	return SkillManifest{Revision: revision, Files: files, entry: entry}, nil
}

func usableSkillURI(uri *url.URL) bool {
	return uri.IsAbs() && uri.Opaque == "" && uri.User == nil && uri.Fragment == "" &&
		strings.HasPrefix(uri.Path, "/") && uri.Path == path.Clean(uri.Path)
}

func skillResourcePath(main *url.URL, uri string) (string, bool) {
	member, err := url.Parse(uri)
	if err != nil || !usableSkillURI(member) || main.Scheme != member.Scheme ||
		main.Host != member.Host || main.RawQuery != member.RawQuery {
		return "", false
	}
	name, ok := strings.CutPrefix(member.Path, strings.TrimSuffix(path.Dir(main.Path), "/")+"/")
	return name, ok && skillFilePath(name)
}

func invalidManifest(reason string) error {
	return failure("SKILL_INTEGRITY", reason, 3)
}

func (manifest SkillManifest) Read(ctx context.Context, connection Connection, filename string) (SkillFile, error) {
	resource, ok := manifest.Files[filename]
	if !ok {
		return SkillFile{}, failure("SKILL_FILE_NOT_FOUND", "file is outside the skill manifest: "+filename, 2)
	}
	file, err := connection.ReadSkillResource(ctx, resource.URI)
	if err != nil {
		return SkillFile{}, err
	}
	if len(file.Data) != *resource.Size || "sha256:"+skillDigest(file.Data) != resource.Digest {
		return SkillFile{}, invalidManifest("resource bytes do not match the manifest: " + filename)
	}
	if filename == skillMain {
		meta, err := parseSkillFrontmatter(file.Data)
		if err != nil {
			return SkillFile{}, invalidManifest(err.Error())
		}
		got, gotErr := json.Marshal(meta)
		want, wantErr := canonicalFrontmatter(manifest.entry.Frontmatter)
		if gotErr != nil || wantErr != nil || !bytes.Equal(got, want) {
			return SkillFile{}, invalidManifest("SKILL.md frontmatter does not match the manifest")
		}
	}
	return file, nil
}

func canonicalFrontmatter(meta map[string]json.RawMessage) ([]byte, error) {
	raw, err := json.Marshal(meta)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var fields map[string]any
	if err := decoder.Decode(&fields); err != nil {
		return nil, fmt.Errorf("invalid skill frontmatter: %w", err)
	}
	return json.Marshal(fields)
}
