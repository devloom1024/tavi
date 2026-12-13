package mcpclient

import (
	"encoding/json"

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
