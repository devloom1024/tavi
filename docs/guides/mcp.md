# MCP Client 使用指南

`tavi mcp` 可以发现和调用本地 stdio 或远程 Streamable HTTP Server 的工具。使用本地 Server 前，先准备它要求的 Node、Python、Java 等运行环境。Tavi 使用已有的 Server。安装 Tavi 的步骤见[安装指南](installation.md)。

## 快速接入

在项目目录创建 `.tavi/configs/config.mcp.json`。按已有 Server 的传输方式选择其中一个示例，替换程序、脚本路径、URL 和认证值。

### 本地 stdio

```json
{
  "mcpServers": {
    "local": {
      "command": "node",
      "args": ["./server.js"],
      "cwd": "."
    }
  }
}
```

### 远程 Streamable HTTP

```json
{
  "mcpServers": {
    "remote": {
      "url": "https://example.com/mcp",
      "headers": {"Authorization": "Bearer ${MCP_TOKEN}"}
    }
  }
}
```

在当前终端设置 `MCP_TOKEN`。若实际 Server 无需该认证头，可省略 `headers`。

### 发现并调用工具

以下使用 Server 名 `local`。使用远程示例时改为 `remote`。从列表中选择实际工具名替换 `tool_name`，根据 Schema 构造 `arguments`。使用文件时，把方法参数对象 `{"name":"tool_name","arguments":{}}` 写入 `request.json`。

```text
tavi mcp info local
tavi mcp info local tool_name
tavi mcp request local tools/call --args-file request.json
```

默认在首次连接时自动创建后台 worker，后续命令可以复用连接。没有在途请求且空闲 60 秒后自动关闭。

## 配置文件

按以下顺序查找并使用第一份符合条件的 JSON 文件。

1. `tavi mcp --config <path> ...`（简写 `-c`）
2. `TAVI_MCP_CONFIG` 环境变量
3. 最近的项目或模块配置 `.tavi/configs/config.mcp.json`
4. 用户和系统配置中的 `config.mcp.json`。[XDG 配置路径](configuration.md#配置文件)

项目配置从当前目录向上查找，在最近的 Git 根目录停止并包含根目录本身。没有 Git 时，到最近的 `.tavi/configs/` 所在目录为止。每次调用只使用选中的一份配置。显式路径不存在或选中的配置无法读取或解析时会报告文件路径。

客户端条目从 `command`、`url`、`profile` 选择一项。本地 `profile` 引用 `mcpServerProfiles`，由 Tavi 自动启动 stdio 服务。HTTP 服务使用 `url`。发布配置见 [MCP 服务与技能指南](mcp-skills.md)。只在访问某 Server 时展开和验证它的环境变量引用，另一个 Server 缺少变量不会阻止指定调用；全量发现则逐个记录失败。

`tavi config mcp` 显示选中的配置文件和各 Server 声明的传输方式。`tavi config mcp <server> --config <path>` 可指定配置文件并验证一个 Server；省略 `--config` 时沿用上面的自动查找顺序。查询在本地完成，显示空闲超时及可展示的工作目录。环境变量值、HTTP 请求头、URL 和启动参数省略。

### stdio 字段

支持 `command`、`args`、`env`、`cwd`。command 和 args 分开配置，不把完整 shell 命令放入 command。env 覆盖继承的环境；`${NAME}` 在读取选中 Server 时展开，未设置的变量报错。

项目配置中的相对 `cwd` 以配置所属的项目或模块目录为基准。用户文件、系统文件和其他显式文件中的相对 `cwd` 以文件所在目录为基准。省略 `cwd` 时使用调用目录。Server 按有效工作目录解释参数中的相对路径。裸 `command` 按 Server 的 `PATH` 查找。macOS 和 Linux 上，stdio Server 的 `PWD` 默认取有效工作目录，也可在 Server 的 `env` 中显式覆盖。

Windows 支持常见 `.cmd` / `.bat` 启动器，但参数或脚本路径包含双引号、百分号或换行时会拒绝启动，因为 cmd 无法透明传递这些值。此时直接配置 `node.exe` / `python.exe` 和脚本参数。

### Streamable HTTP 字段

支持 `url`、`headers` 和可选的 `oauth`；不接受本地的 args/env/cwd。URL 仅接受 http/https，不接受 userinfo 或片段。不会自动跟随 HTTP 重定向。

- **免认证或静态认证头**：直接配置 `url`（以及可选 `headers` + `${ENV_VAR}`）。
- **标准 MCP OAuth 2.1 服务**：只需配置 `url`（默认自动支持 RFC 9728/8414 发现、DCR 动态客户端注册与 PKCE `S256`），无需填写 `oauth` 字段即可通过 `tavi mcp auth login <server>` 完成登录。
- **高级 OAuth 配置（可选）**：如需接入预注册客户端、指定 scope、固定回调端口或显式禁用 OAuth，可配置 `oauth` 对象（支持 `enabled`、`clientId`、`clientSecret`、`clientIdMetadataDocument`、`scopes`、`callbackPort`，字符串字段支持 `${ENV_VAR}` 展开）。不能同时配置静态 `Authorization` 请求头和启用的 `oauth`。

### 工具过滤

```json
{
  "mcpServers": {
    "readonly": {
      "url": "https://example.com/mcp",
      "allowedTools": ["read_*", "list_*"],
      "disabledTools": ["read_secret"],
      "idleTimeout": "60s"
    }
  }
}
```

匹配区分大小写，仅支持 `*`、`?` 和普通字符。disabledTools 优先；规则同时用于列表、Schema 查询和真实调用。空的 allowedTools 表示未限制。

## 命令与选项

| 命令 | 行为 |
| --- | --- |
| `tavi mcp` / `tavi mcp info` | 并发发现已配置 Server 和工具 |
| `tavi mcp info <server>` | 只访问指定 Server，列出可用工具 |
| `tavi mcp info <server> <tool>` | 输出该工具完整定义与 inputSchema |
| `tavi mcp grep "*search*"` | 按工具名或 server/tool 名称搜索 |
| `tavi mcp request <server> <method> [json]` | 发送一条 MCP 请求，输出结果 JSON |
| `tavi mcp status [server]` | 查看当前项目已存在的 worker，不启动 Server |
| `tavi mcp stop [server]` | 停止当前项目 worker 并取消其在途请求 |
| `tavi mcp start <server>` | 建立或复用当前配置与 cwd 对应的连接，不调用业务工具 |
| `tavi mcp restart <server>` | 等待在途请求完成，关闭旧连接并按当前配置建立新连接 |
| `tavi mcp auth login <server>` | 通过浏览器与本地回环回调完成 HTTP MCP Server 的 OAuth 登录 |
| `tavi mcp auth status [server]` | 查看已保存的 OAuth 凭据状态（不发起网络连接，不输出明文令牌） |
| `tavi mcp auth logout [server]` | 清除指定 Server 或全部（`--all`）已保存的 OAuth 凭据 |

全部 MCP 选项在 `tavi mcp` 命令组内使用，不影响 `tavi mvn` 参数透传。

| 选项 | 默认值 | 说明 |
| --- | --- | --- |
| `--config`, `-c` | 自动查找 | JSON 配置文件 |
| `--json` | 关闭 | 发现和管理命令输出 JSON |
| `--no-daemon` | 关闭 | 本次使用新连接，结束后关闭 |
| `--timeout` | `120s` | 工具/列表请求、stdin 读取或管理操作的总期限 |
| `--connect-timeout` | `30s` | MCP 连接期限 |
| `--start-timeout` | `45s` | worker 启动及锁等待期限；显式 start/restart 的锁等待和启动阶段分别计时 |
| `--idle-timeout` | Server 配置或 `60s` | 覆盖 worker 空闲回收期限，`0` 禁用 |
| `--concurrency` | `5` | 全量发现并发上限，范围 1–64 |
| `request --args-file` | 未设置 | 从文件读取 MCP 方法参数 |
| `status/stop --id` | 未设置 | 精确选择一个 worker 实例 ID，与 Server 名互斥 |
| `status/stop --all-projects` | 关闭 | 显式扩大到当前 runtime 目录内的所有项目 |
| `restart --drain-timeout` | `30s` | 等待在途请求完成的最长时间，必须大于 0 |
| `restart --cancel-active` | 关闭 | 取消在途请求后重建连接 |
| `auth login --no-browser` | 关闭 | 仅打印授权链接，不自动打开浏览器（适用于 SSH/无头环境） |
| `auth login --callback-port` | `0` | 本地回环回调端口（`0` 自动选择空闲端口） |
| `auth login --force` | 关闭 | 忽略已有有效凭据，强制重新授权 |
| `auth logout --all` | 关闭 | 清除所有已保存的 MCP OAuth 凭据 |

### 渐进式工具发现

先搜索摘要，再读取单个工具的完整定义。

~~~bash
tavi mcp grep "*search*" --cached
tavi mcp grep "*search*" --server local
tavi mcp info local search
~~~

`--cached` 只读取本地目录，报告目录缺失、过期或不可用的 Server。`--server` 将实时查询限定到指定 Server，两项可组合。实时搜索及列表刷新目录，完整 Schema 由 `info <server> <tool>` 返回。

### OAuth 认证管理

针对需要 MCP OAuth 2.1 认证的远程 HTTP Server，先使用 `tavi mcp auth login <server>` 完成交互式授权：

```bash
tavi mcp auth login espressif-docs
tavi mcp auth status
tavi mcp auth logout espressif-docs
```

- 凭据按规范化后的服务端 URL 跨项目共享，保存在私有用户状态目录（`XDG_STATE_HOME/tavi/mcp-oauth`，默认 `~/.local/state/tavi/mcp-oauth`，可用 `TAVI_MCP_OAUTH_DIR` 覆盖）。
- 后续 `info` / `grep` / `request` 及后台 worker 会自动附带令牌并在过期时并发安全地自动刷新；若未登录或令牌失效，命令会立即返回 `AUTH_REQUIRED`（退出码 `3`），不会在后台或 Agent 调用中静默弹出浏览器。

## 参数、输出与退出码

### 参数输入

```powershell
# PowerShell：复杂输入推荐文件或管道，避免外部命令参数转义
Get-Content -Raw request.json | tavi mcp request local tools/call
tavi mcp request local tools/call --args-file request.json
```

```bash
tavi mcp request local tools/call '{"name":"tool_name","arguments":{"key":"value"}}'
cat request.json | tavi mcp request local tools/call
```

内联 JSON 和 `--args-file` 互斥，二者都未指定时从 stdin 读取。终端中无参数或管道为空时使用空对象。方法参数必须是 JSON 对象，工具参数保留输入中的数字精度。配置、输入和 IPC 请求上限为 16 MiB（IPC 包含元数据开销），`request` 的 IPC 响应上限为 32 MiB。

### 输出和退出码

`request` 的 stdout 输出 MCP 结果。工具结果保留 `content`、`structuredContent`、`isError` 和非文本数据，`info` 和 `grep` 的 `--json` 返回分组结构。日志和诊断写入 stderr。

面向人的 worker 状态和错误提示支持中英文，使用 `TAVI_LANG=zh-CN` 或 `TAVI_LANG=en` 切换；完整选择规则见 [显示语言](configuration.md#显示语言)。JSON 结果、JSON 诊断、错误码以及 Server 返回的内容与工具定义不翻译。`TAVI_LANG` 不自动继承到 stdio Server，也不影响 worker 身份；显式配置的 Server env/header 引用仍按配置生效。

| 退出码 | 含义 |
| --- | --- |
| 0 | 成功 |
| 1 | 内部异常 |
| 2 | 命令、输入、配置或禁用工具错误 |
| 3 | 连接/协议错误、结果未知或发现部分失败 |
| 4 | 工具返回 isError，仍输出原始结果 |
| 124 | 超时 |
| 130 | 取消 |

全量发现即使部分失败也保留成功结果；JSON 输出的 errors 列表记录每个失败 Server，退出码为 3。

## 管理连接

### 查看和选择实例

```bash
tavi mcp status
tavi mcp status --all-projects
tavi mcp status --id <worker-id>
tavi mcp --json status
tavi mcp stop --id <worker-id>
tavi mcp stop local
```

`status` 已提供运行列表，不另设 `list`。`status` 和 `stop` 默认只选择当前项目；即使使用 ID，跨项目操作仍须显式传 `--all-projects`。同一个 Server 名可对应多个配置文件或 cwd，按名称停止会影响当前范围内全部同名实例；用 `--id` 可精确选择一次 worker 生命周期，重启后 ID 改变。PID 仅供诊断，不接受裸 PID 作为操作目标。

状态包含 ID、项目、配置路径、有效 cwd、传输方式、PID、运行秒数、在途请求数、最后活动时间、空闲期限及预计回收时间。`health` 的 `responsive`、`draining`、`retiring`、`unavailable` 表示本地 worker 的响应或生命周期状态，不代表业务工具健康。最后活动时间在连接就绪及请求结束时更新，`status` 不续期；有在途请求、正在关闭或禁用空闲回收时，`expiresAt` 为 null。JSON 中 `idleTimeout` 的单位为纳秒，`uptimeSeconds` 为秒。

`status/stop` 不加载配置内容，也不使用自动配置查找或 `TAVI_MCP_CONFIG` 过滤实例。显式 `--config` 按配置文件路径过滤，仍受项目范围约束。指向同一位置的符号链接路径可以匹配同一实例。配置损坏或删除后也可以查看、停止实例。没有匹配实例时返回空列表并成功退出。损坏的运行元数据会报告错误，其他有效实例仍继续处理。响应失败且 PID 仍存活的实例显示 `unavailable`，不会强制按 PID 杀进程。

### 启动、停止与重启

```bash
tavi mcp start local
tavi mcp restart local
tavi mcp restart local --drain-timeout 2m --timeout 3m
tavi mcp restart local --cancel-active
```

`start` 幂等：相同连接已运行时返回 `already_running`，否则返回 `started`。它完成 MCP 协议连接，不执行工具，也不将连接永久保活，仍遵循 `idleTimeout`。`start/restart` 必须指定一个 Server，按普通配置优先级选择文件和当前有效 cwd，不支持跨项目或 ID 选择，不接受 `--no-daemon`。

`stop` 取消目标实例的在途请求，等待自有连接和本地 Server 清理完成后才返回 `stopped`；发现实例已经退出时返回 `already_stopped`；关闭失败或未能确认清理完成时返回 `failed`。JSON 输出为逐实例的 `{state, result, error?}` 数组，部分失败仍保留其他结果，并以非零状态退出。

`restart` 只重建当前项目、配置文件、Server 和有效 cwd 对应的连接槽位。默认先暂停接收新请求，等待已有请求结束，再清理并建立新连接，成功返回 `restarted`；实例尚未运行时直接建立连接。等待超过 `--drain-timeout` 返回 `WORKER_BUSY`（退出码 3），恢复接收请求并保留原连接。等待过程中取消命令也会恢复原连接；若已开始关闭，取消不能撤回已经发生的关闭。操作总时间仍受 `--timeout` 限制。

只有 `--cancel-active` 主动取消请求。旧实例关闭无法确认时不启动替代实例；旧实例已关闭但新连接启动失败时返回失败，不自动回滚或重放工具调用。`start/restart --json` 输出单个 `{state, result, error?}` 对象。旧版本 worker 的新增状态字段可能为空；它不支持等待式重启时会报错，可先显式停止再启动。

### 连接复用与回收

默认复用 worker。连接身份包含项目、配置路径、Server key、有效 cwd、连接参数、有效环境/认证指纹、客户端与二进制版本信息。不同项目的同名 Server 不共享 worker；同一项目在不同 cwd 下也可能产生不同连接。项目配置中设置 cwd 为 `.` 可统一工作目录。

配置或认证变化后创建新连接，旧连接完成在途请求后回收。正常空闲计时从最后一个请求结束时开始；正在运行的长请求不会被空闲回收打断。

```bash
# 需要较长的工具请求
tavi mcp --timeout 10m request local tools/call '{"name":"slow_tool","arguments":{}}'

# 保留进程内状态，直到显式停止
tavi mcp --idle-timeout 0 info local
tavi mcp stop local
```

若需要跨调用保留状态，应在后续命令中保持相同的连接配置，包括 idle-timeout。也可以把 idleTimeout 写入 Server 配置，避免每次传递覆盖选项。服务自身的 handle/token 仍有自己的生命周期，客户端不承诺永久保存业务状态。

stdio 回收关闭输入流、等待退出，必要时清理自有进程树；HTTP 只关闭客户端连接，不停止远程服务。Windows 使用命名管道和 Job Object，macOS/Linux 使用 Unix socket 和进程组。`TAVI_MCP_RUNTIME_DIR` 可直接指定运行时目录。否则 Tavi 优先在有效的 `XDG_RUNTIME_DIR` 下创建私有子目录，变量缺失或无效时使用系统临时目录。macOS 和 Linux 要求 XDG 目录为当前用户所有、权限为 `0700`，Windows 要求目录为有效的绝对路径，并限制 Tavi 子目录的访问权限。Unix socket 路径受系统长度限制。

工具调用发出后不会自动重放。遇到响应丢失返回 CALL_OUTCOME_UNKNOWN；超时和取消也可能已在远端产生效果，不能据此认定工具没有执行。Server 退出时 worker 回收，之后的新请求可建立新连接。

## 故障排查与支持边界

连接前可以用 `tavi config mcp <server>` 核对选中的配置文件、传输方式和空闲超时。

- 支持 stdio 和 Streamable HTTP，以及 SDK 支持的对应新旧协议版本；不提供已弃用的独立 HTTP+SSE 传输。
- `request` 支持资源、提示词和技能等 MCP 方法，握手及会话管理由客户端负责。需要额外交互的工具返回 `INPUT_REQUIRED`。HTTP 支持请求头认证。
- Server 的 stdout 必须仅包含 MCP 协议。为防止 Server 输出污染结果或泄露配置，本版不转发其 stderr；连接失败时可用 --no-daemon 缩小问题范围，并独立检查 Server。
- WORKER_UNAVAILABLE 表示已有进程无法确认健康；不会按一个陈旧 PID 盲目终止进程或自动重放调用。
- 管理范围限于本机当前 runtime 目录内由 tavi 建立的 worker；跨项目须显式选择。停止 HTTP 连接不停止远程 Server，也不停止此前通过 IDE 工具启动的业务应用。

自动化验证和实现边界见 [MCP Client 技术设计](../designs/mcp-client-design.md)。
