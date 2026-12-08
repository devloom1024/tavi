# MCP 服务、Gateway 与技能

`tavi mcp-server run` 按 profile 发布技能和上游工具。使用同一份 `config.mcp.json` 配置发布内容和客户端连接。

## 准备配置

~~~json
{
  "mcpServers": {
    "docs": { "url": "https://docs.example.com/mcp" },
    "team-local": { "profile": "team" },
    "team-http": {
      "url": "http://127.0.0.1:8765/mcp",
      "headers": { "Authorization": "Bearer ${TAVI_MCP_TOKEN}" }
    }
  },
  "mcpServerProfiles": {
    "team": {
      "skills": [],
      "upstreams": {
        "docs": { "allowedTools": ["search_*", "read_*"] }
      }
    }
  }
}
~~~

Profile 的 `skills` 选择发布的技能。`upstreams` 选择网关可以访问的 Server 和工具。省略其中一项即可只提供另一项能力。

## 导入和维护技能

~~~bash
tavi mcp-server skills add ./skills/review-pr --profile team
tavi mcp-server skills add owner/repository --skill maven-release --profile team
tavi mcp-server skills list --profile team
tavi mcp-server skills install --profile team
tavi mcp-server skills update review-pr --profile team
tavi mcp-server skills remove review-pr --profile team
~~~

本地目录包含 `SKILL.md`，可附带参考资料、模板和脚本。Git 来源接受 `owner/repository`、HTTPS、SSH 和 `file://` URL，可用 `--ref` 指定跟踪引用。源仓库有多个技能时，用 `--skill` 指定技能名称或相对目录。下载和更新使用系统 Git。

`skills.lock.json` 与配置文件同目录，按 profile 记录技能的来源和精确版本。项目可以提交两个 JSON 文件，其他机器用 `install` 按锁恢复。文件内容存放于 `$XDG_DATA_HOME/tavi/skills`，默认 `~/.local/share/tavi/skills`，相同内容可供多个 profile 使用。本地来源需要能访问原目录。

## 启动和访问

~~~bash
tavi mcp-server run team --transport stdio
tavi mcp-server run team --transport streamable-http --token-env TAVI_MCP_TOKEN
~~~

`stdio` 通常由客户端拉起，连接配置中的 `{"profile":"team"}` 会自动使用该传输。HTTP 命令持续监听 `/mcp`，默认地址为 `127.0.0.1:8765`。可用 `--listen` 指定地址，使用 `--token-env` 时先设置对应的环境变量。若省略 HTTP 认证，同时在客户端配置省略对应的认证头。跨机器部署应启用认证，并经 HTTPS 访问。

服务在启动时读取技能快照。技能分配或锁文件更新后，重启服务即可发布新版本。HTTP 服务空闲时持续运行，可以由系统服务管理器或容器托管。

~~~bash
tavi mcp request team-http skills/list '{}'
tavi mcp request team-http skills/get '{"uri":"skill://review-pr/SKILL.md"}'
tavi mcp request team-http resources/read '{"uri":"skill://review-pr/SKILL.md"}'
tavi mcp request team-http resources/read '{"uri":"skill://review-pr/references/checklist.md"}'
~~~

从列表取得技能 URI。使用 `skills/get` 获取文件清单，再通过 `resources/read` 读取正文或附件。调用方可以按清单校验文件的大小和摘要，同名技能由来源 Server 和 URI 区分。

## 通过 Gateway 按需发现工具

~~~bash
tavi mcp request team-http tools/call '{"name":"search_tools","arguments":{"query":"search","server":"docs"}}'
tavi mcp request team-http tools/call '{"name":"describe_tool","arguments":{"server":"docs","tool":"search_docs"}}'
tavi mcp request team-http tools/call '{"name":"invoke_tool","arguments":{"server":"docs","tool":"search_docs","arguments":{"query":"release notes"}}}'
~~~

示例中的工具名和参数以实际搜索、查看结果为准。首次搜索时，Gateway 查询范围内的上游。后续可复用有效目录，每次调用都验证 profile 和上游的工具过滤规则。

技术细节见 [MCP 服务、渐进式工具发现与 Skills over MCP](../designs/mcp-progressive-loading-and-skills.md)。
