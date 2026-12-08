# MCP 工具渐进式加载与 Skills over MCP

## 工具发现、详情和调用

保留 `tavi mcp grep <pattern>` 的实时搜索及通配符语义。新增 `--server <name>` 将实时查询限定到一个 Server，新增 `--cached` 仅搜索本地目录。两项可组合。缓存搜索报告目录已过期、缺失或不可用的 Server，零匹配可与目录未准备好区分。

`info` 和实时 `grep` 用完整成功的分页结果刷新本地目录。`info <server> <tool>` 输出指定工具的完整定义。`call` 仍执行配置的工具过滤，持有有效目录时复用工具存在性检查。目录缺失或过期时只刷新目标 Server。已发出的工具调用仍按现有失败语义处理。

按项目、配置、有效工作目录和连接身份隔离目录。使用当前用户的私有存储，记录工具定义和有效期，连接头和环境值不写入目录。尊重上游缓存期限与授权范围，旧协议使用短期限。旧版 Streamable HTTP 通过可选的 GET SSE 流接收清单变更通知。CLI 在启动 worker 前确定缓存目录。缓存快照与跨进程失效代次一起原子替换，开始于失效之前的查询不能重新发布旧目录。

## 技能库和配置

共享库位于 `$XDG_DATA_HOME/tavi/skills`，默认 `~/.local/share/tavi/skills`。以内容摘要存储不可变目录，技能的不同版本可以同时存在。继续使用 `config.mcp.json`，`mcpServers.<name>.skills` 声明由 Tavi 发布的技能名列表。与该配置同目录的 `skills.lock.json` 记录技能名、来源、源目录、跟踪引用、实际 Git commit 和内容摘要。日常由 CLI 将更改写入两个 JSON 文件。

~~~json
{
  "mcpServers": {
    "java": { "skills": ["java-project-check", "maven-release"] },
    "review": { "skills": ["review-pr"] }
  }
}
~~~

| `tavi mcp skills` 子命令 | 契约 |
| --- | --- |
| `add <source> [--skill <name>] [--ref <ref>] [--server <name>]` | 从 Git 仓库下载或从本地导入，验证后登记。指定 Server 时同时分配 |
| `install [--server <name>]` | 按锁文件补齐缺失内容。可限定到某个 Tavi 发布端 |
| `update <skill>` | 重新解析原来源，验证新快照后更新锁定版本 |
| `list [--server <name>]` | 列出本地登记，或查询指定 Server 实际发布的技能 |
| `enable <skill> --server <name>` | 为 Server 分配已登记技能 |
| `disable <skill> --server <name>` | 从 Server 取消分配 |
| `remove <skill>` | 删除当前配置范围的登记，仍有引用时显示引用的 Server |
| `show <name-or-uri> --server <name>` | 返回校验后的正文、文件路径及版本标识 |
| `read <name-or-uri> <path> --server <name> --revision <revision>` | 从同一版本读取并验证一个附件 |

变更默认为项目级，`--global` 选择用户配置。显式 `--config` 可选择独立配置文件。自定义文件名使用 `<文件名>.skills.lock.json`，便于同一目录存放多份独立配置。本地导入保留源路径，方便有源文件的环境恢复。扫描排除 Tavi 的配置目录、该项目的锁与运行时锁，以及托管的技能库。Git 来源使用系统 Git，把指定引用抓取到临时仓库并读取 commit 对应的普通文件。首次安装和更新解析跟踪引用，恢复按锁定的 commit 取回。先校验并发布快照，再更新锁和配置。项目配置、技能锁的写入和组合读取共享同目录的本地锁，独立于用户技能库的位置。同一来源和跟踪引用的添加重试沿用已经锁定的版本补齐分配。源文件缺失或校验失败时保留现有版本。设计参考 [npx skills 的命令与锁文件](https://github.com/vercel-labs/skills/blob/main/docs/commands.md)。

## MCP 发布与读取

`tavi mcp serve --stdio --server <name>` 发布 Server 配置中选中的已安装技能。可用 `--install-missing` 在启动前按锁恢复，或用 `--skills-dir <dir>` 临时发布本地技能目录。首版 stdio 发布端在进程内保留一致的技能快照。

在现有 Go SDK 上实现 [SEP-2640](https://modelcontextprotocol.io/extensions/skills/overview)。发布端声明 `io.modelcontextprotocol/skills` 和 Resources 能力，提供 `skills/list`、`skills/get` 和 `resources/read`。目录在 MCP 上按页返回元数据和完整文件清单。Worker 按页向 CLI 返回摘要，按名称加载时从匹配到的 URI 单独获取完整文件清单。正文和附件由客户端按需读取。来源由配置 Server 与技能 URI 共同标识，同名时可用 URI 消歧。正文的 frontmatter 必须与声明一致，每份文件验证原始大小及 SHA-256，附件限定在同一版本的清单与来源中。版本变化要求重新读取正文。加载的文件由调用方按其权限处理。

## 验收

验证缓存查询完全本地、定向查询只连接目标 Server、目录更新以及旧命令行为。用本地 Git 测试仓库验证下载、精确恢复、更新和失败后保留原版本。用真实的 Tavi stdio 进程执行列表、正文和附件读取，覆盖同名技能、清单外路径、内容摘要和版本变化。
