# MCP 服务、渐进式工具发现与 Skills over MCP

## 命令边界

`tavi mcp` 提供 MCP 客户端。命令 `tavi mcp request <server> <method> [json]` 向目标服务发出一次 MCP 请求，支持内联 JSON、stdin 和 `--args-file`，stdout 输出协议结果。`info`、`grep` 和连接管理命令提供目录查询与 worker 管理。

`tavi mcp-server run <profile> --transport <transport>` 在前台提供 MCP 服务。`tavi mcp-server skills … --profile <name>` 管理发布配置和锁定版本。

## 配置与传输

`config.mcp.json` 中的 `mcpServers` 定义客户端连接，`mcpServerProfiles` 定义发布内容。客户端连接可以使用外部 stdio 的 `command`、HTTP 的 `url`，或本地服务的 `profile`。每次使用同一份配置中的条目，按显式 `--config`、`TAVI_MCP_CONFIG`、项目、用户的现有顺序选取配置。Profile 的内容独立于传输。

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
      "skills": ["review-pr"],
      "upstreams": {
        "docs": { "allowedTools": ["search_*", "read_*"] }
      }
    }
  }
}
~~~

~~~bash
tavi mcp-server run team --transport stdio
tavi mcp-server run team --transport streamable-http --listen 127.0.0.1:8765 --token-env TAVI_MCP_TOKEN
~~~

本地 `profile` 连接由 Tavi 拉起对应的 `run --transport stdio`，服务随客户端管道关闭。HTTP 端点为 `/mcp`，默认监听 `127.0.0.1:8765`，`--listen` 和 `--token-env` 仅用于 HTTP。HTTP 服务独立于连接寿命，空闲时持续监听，收到停止信号后限时关闭。跨机器访问使用 HTTPS 入口和认证。上游 worker 独立回收，默认空闲 60 秒，可为需要保留进程内状态的上游设置 `idleTimeout: "0"`。

## Skills over MCP

技能的登记和锁定版本属于发布 profile。与配置同目录的 `skills.lock.json` 按 profile 和技能名记录来源、跟踪引用、Git commit、源目录和内容摘要。配置目录的写入锁协调配置和锁文件。技能内容存放在用户数据目录的共享内容寻址库，可跨 profile 去重。Git 下载与精确恢复使用系统 Git。

| `tavi mcp-server skills` 子命令 | 契约 |
| --- | --- |
| `add <source> --profile <name> [--skill <name-or-path>] [--ref <ref>]` | 导入技能并分配给 profile |
| `list --profile <name>` | 查看该 profile 的技能和锁定版本 |
| `install --profile <name>` | 按锁文件恢复该 profile 的技能 |
| `update <skill> --profile <name>` | 更新该 profile 中指定技能的锁定版本 |
| `remove <skill> --profile <name>` | 移除该 profile 的技能分配和锁定记录 |

运行时读取一致的启动快照，配置和版本更新在下次启动时生效。按 [MCP Skills 扩展](https://skills.extensions.modelcontextprotocol.io/specification/beta/skills) 发布 `skills/list`、`skills/get` 和 `resources/read`。客户端用 `request` 读取协议结果，以来源 Server 和技能 URI 标识技能，并可按清单校验正文及附件。

## Gateway 与渐进式工具发现

Profile 配置 `upstreams` 时，通过标准 `tools/list` 暴露 `search_tools`、`describe_tool` 和 `invoke_tool`。同一个 profile 可以发布技能、上游工具，或两者。

搜索按名称和描述筛选，支持指定上游和结果上限。优先复用有效目录，冷缓存只刷新搜索范围内的上游，部分失败随结果返回。详情返回选中工具的完整定义。调用执行 profile 和上游两层过滤，保留结构化结果和 `isError`。调用结果未知时返回既有错误，由调用方决定后续处理。渐进式披露发生在从 Tavi 到 Agent 的一侧。

## 交付与验收

1. 交付独立服务命令、统一 `request`、两种传输和按 profile 发布技能。验证 stdio 启停、HTTP 鉴权及持续监听、技能版本独立、正文和附件读取。
2. 交付 Gateway。验证按范围发现工具、按需加载定义、两层权限、原协议结果和未知调用结果。验证上游 worker 回收后 HTTP 服务仍可用。
