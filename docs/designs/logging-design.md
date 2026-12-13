# Tavi 全局日志设计

## 1. 目标和范围

Tavi 日志是所有子命令共用的基础能力，不属于 SSH 专用功能。`ssh`、`mvn`、`mcp`、`open`、`toolchain` 以及隐藏的 Worker/Broker 进程使用同一套日志配置、记录格式和查看命令。

业务命令自己产生日志。日志初始化、配置加载、请求 ID 创建和 logger 注入由 Tavi 根命令负责。`tavi logs` 只负责日志配置和查看，不负责执行或包装其他业务命令。

设计目标：

- 定位一次命令执行经过的阶段、耗时和最终结果。
- 关联 CLI、后台 Worker 和 Broker 的同一次请求。
- 使用统一格式，兼顾人工查看和脚本消费。
- 配置文件缺失时使用默认配置，不影响业务命令。
- 不记录密码、token、私钥、完整命令参数或终端内容。
- 日志查看不会污染业务命令的标准输出和 JSON 输出。

## 2. 总体架构

业务结果和诊断日志使用两条独立通道：

- 标准输出：命令定义的业务结果，例如 Maven 输出、JSON 状态和 MCP 结果。
- 日志文件：结构化诊断记录，不混入标准输出。

普通执行不在终端额外打印 INFO 日志。命令失败时仍返回原有错误和退出码，同时将失败阶段写入日志。

隐藏的 `__ssh_worker` 和 `__ssh_broker` 进程继承日志目录、级别和 `request_id`，各自直接写入日志文件。

## 3. 命令设计

`logs` 是根级命令，不接受其他业务命令作为参数：

~~~text
tavi logs
├── view
├── follow
└── config
    ├── show
    ├── set
    └── reset
~~~

### 3.1 查看历史日志

~~~bash
tavi logs view
tavi logs view --since 10m
tavi logs view --until 2026-12-01T15:00:00Z
tavi logs view --level error
tavi logs view --component ssh-worker
tavi logs view --command mvn
tavi logs view --request-id req-123
tavi logs view --session-id session-456
tavi logs view --json
~~~

默认显示最近 100 条记录，按时间升序输出。未指定 `--since` 时只读取最近的日志文件。

### 3.2 实时查看日志

~~~bash
tavi logs follow
tavi logs follow --component ssh-worker
tavi logs follow --level warn
tavi logs follow --json
~~~

`follow` 只读取已有日志和新追加的日志，不执行其他 Tavi 命令。

### 3.3 查看和修改配置

~~~bash
tavi logs config
tavi logs config show
tavi logs config show --json
tavi logs config set level debug
tavi logs config set retention-days 7
tavi logs config set max-file-size-mb 10
tavi logs config set max-files 7
tavi logs config set directory /tmp/tavi-logs
tavi logs config set enabled false
tavi logs config reset
~~~

不带子命令的 `tavi logs config` 等价于 `show`。`set` 只允许修改明确支持的配置键，并在写入后重新读取和校验配置。

日志命令本身不记录普通的查看行为，避免 `tavi logs follow` 产生自循环。只有读取失败、配置解析失败或配置写入失败时，才通过标准错误返回诊断信息。

## 4. 配置文件

日志使用独立的用户级配置文件：

~~~text
$XDG_CONFIG_HOME/tavi/config.log.toml
~~~

当 `XDG_CONFIG_HOME` 未设置、为空或不是绝对路径时，沿用 Tavi 当前规则使用 `~/.config/tavi/config.log.toml`。配置查找复用现有 `internal/config` 的用户配置和系统配置目录规则。日志不使用项目级配置。

### 4.1 默认配置

配置文件不存在时使用内置默认值：

~~~toml
enabled = true
level = "info"
format = "jsonl"
directory = ""
retention_days = 7
max_file_size_mb = 10
max_files = 7
~~~

字段含义：

- `enabled`：是否写入日志，默认 `true`。
- `level`：`debug`、`info`、`warn`、`error`，默认 `info`。
- `format`：持久化格式，第一版固定为 `jsonl`。
- `directory`：日志目录，空值表示平台默认目录。
- `retention_days`：日志保留天数，默认 7 天。
- `max_file_size_mb`：单个进程日志文件大小上限，默认 10 MB。
- `max_files`：单个进程最多保留的轮转文件数量，默认 7 个。

配置优先级：

1. `TAVI_LOG_*` 环境变量，仅用于临时诊断和测试。
2. `config.log.toml` 用户配置。
3. 内置默认值。

支持的环境变量：`TAVI_LOG_LEVEL`、`TAVI_LOG_DIR`、`TAVI_LOG_ENABLED`。环境变量只影响当前进程及其子进程，不修改配置文件。

### 4.2 配置错误处理

- `tavi logs config show` 对解析错误返回非零状态，并显示路径和字段错误。
- 普通业务命令遇到配置错误时回退到默认配置后继续运行。
- 无法创建日志目录或打开日志文件时向标准错误输出一次警告。
- 不能因为日志系统不可用而让 Maven、MCP、SSH 等业务命令失败。

## 5. 日志存储

默认日志目录：

- 所有平台：`$XDG_STATE_HOME/tavi/logs/`。
- `XDG_STATE_HOME` 未设置、为空或为相对路径时，使用 `~/.local/state/tavi/logs/`。

Tavi 在所有平台统一采用 XDG 状态目录约定，不根据操作系统切换到 macOS 的 `Library/Logs` 或 Windows 的 `LOCALAPPDATA`。`directory` 配置和 `TAVI_LOG_DIR` 环境变量仍可显式指定其他目录。

日志按进程分文件，避免 CLI、Worker 和 Broker 多进程同时写入同一个文件时产生跨平台文件锁和写入竞争：

~~~text
tavi-20261201-134500-p12345-cli.jsonl
tavi-20261201-134501-p12346-ssh-worker.jsonl
tavi-20261201-134502-p12347-credential-broker.jsonl
~~~

`tavi logs view` 和 `tavi logs follow` 将多个文件按 `timestamp` 合并后输出。文件名只用于发现和清理，查询不能依赖文件名中的时间或 PID。

每个文件达到 `max_file_size_mb` 后轮转。超过 `retention_days` 或 `max_files` 的文件清理。清理失败只记录警告，不影响业务命令。

## 6. 日志记录模型

日志使用 JSON Lines，每行一条完整记录。公共字段如下：

~~~json
{
  "schema_version": 1,
  "timestamp": "2026-12-01T14:00:00.123Z",
  "level": "INFO",
  "component": "ssh-worker",
  "command": "ssh",
  "event": "session.ready",
  "message": "SSH session is ready",
  "request_id": "req-123",
  "session_id": "session-456",
  "pid": 12345,
  "duration_ms": 842,
  "status": "success",
  "error": null,
  "attributes": {
    "profile": "production/api"
  }
}
~~~

公共字段：

- `schema_version`：日志结构版本，当前为 `1`。
- `timestamp`：UTC 时间，RFC 3339 格式。
- `level`：`DEBUG`、`INFO`、`WARN` 或 `ERROR`。
- `component`：产生日志的模块。
- `command`：顶层 Tavi 命令，例如 `ssh`、`mvn`、`mcp`。
- `event`：稳定的机器可识别事件名。
- `message`：面向人的简短、安全摘要，所有记录都应有该字段。
- `request_id`：一次 CLI 调用的关联 ID。
- `session_id`：SSH Session 使用的会话 ID，其他命令省略。
- `pid`：产生日志的进程 ID。
- `duration_ms`：操作耗时，只有存在明确开始时间的事件填写。
- `status`：`started`、`success`、`failed` 或 `cancelled`。
- `error`：失败时的结构化错误，成功时为 `null` 或省略。
- `attributes`：模块专用扩展字段。

`message` 是公共字段，但不参与程序判断。脚本和日志查询应使用 `event`、`status` 和 `error.code`。

错误对象至少包含：

~~~json
{
  "code": "AUTH_FAILED",
  "retryable": false
}
~~~

- `error.code`：稳定错误码，复用现有错误码体系。
- `error.retryable`：是否适合重试。

错误详情放在公共 `message` 中，必须是经过脱敏的摘要，不能直接写入底层库返回的完整错误字符串。

字段规则：

- 公共字段名称使用 `snake_case`。
- 未知字段读取方必须忽略。
- `attributes` 不能覆盖公共字段。
- 时间统一记录 UTC，查看命令的人类输出按本地时区展示。
- `message` 使用稳定的安全文本，不包含密码、token、完整命令或原始终端输入。

## 7. 事件和组件

通用事件：`command.started`、`command.finished`、`command.failed`、`config.loaded`、`config.invalid`、`process.started`、`process.finished`、`process.failed`。

SSH 事件：`session.starting`、`session.ready`、`session.attached`、`session.detached`、`session.stopping`、`session.stopped`、`session.expired`、`session.lost`、`session.failed`、`exec.started`、`exec.finished`、`exec.failed`、`worker.started`、`worker.ready`、`worker.timeout`、`worker.protocol_error`、`broker.started`、`broker.cache_hit`、`broker.cache_miss`、`broker.authorization_required`、`broker.authorization_failed`、`forward.started`、`forward.reconnecting`、`forward.lost`。

其他组件事件：`maven.toolchain.selected`、`maven.process.started`、`maven.process.finished`、`maven.process.failed`、`mcp.server.connecting`、`mcp.server.connected`、`mcp.server.failed`、`editor.launch.started`、`editor.launch.finished`、`editor.launch.failed`、`toolchain.selected`、`toolchain.not_found`。

同一个耗时操作使用成对事件，例如 `ssh.session.starting` 和 `ssh.session.ready`；失败时使用 `ssh.session.failed`。

## 8. 各命令记录内容

- 根命令记录命令开始、结束、配置加载失败、参数数量、退出码和总耗时，不记录完整 argv。
- Maven 记录 JDK、Maven 版本、工具链解析结果、进程开始和结束、退出码和耗时，不记录完整参数、环境变量和 Maven 输出。
- MCP 记录 Server 名称、传输类型、连接、重启、断开、请求方法、耗时和错误码，不记录完整工具参数和环境变量。
- 编辑器和工具链记录名称、解析结果和退出码；路径默认只记录摘要或是否存在。
- SSH 记录配置加载、凭据获取、Worker 生命周期、连接阶段、attach/detach、exec、转发、超时、重连和清理。

SSH 可以记录 `profile`、`session_id`、Worker PID、错误码和耗时，但不得记录密码、私钥、token、完整远程命令或 PTY 输入输出。`exec` 只记录命令数量、命令摘要或不可逆 hash、退出码和耗时。

## 9. 查看结果格式

默认输出为人类可读文本：

~~~text
2026-12-01T14:00:00Z INFO  ssh-worker session.ready profile=production/api duration_ms=842
2026-12-01T14:00:02Z ERROR ssh-worker session.failed profile=production/api code=AUTH_FAILED
~~~

`view --json` 和 `follow --json` 输出 JSON Lines，而不是等待所有结果后生成的 JSON 数组，调用方可以逐行消费。

`tavi logs config show --json` 返回配置路径、来源、有效配置和默认值：

~~~json
{
  "config_path": "/Users/user/.config/tavi/config.log.toml",
  "source": "default",
  "config": {
    "enabled": true,
    "level": "info",
    "format": "jsonl",
    "directory": "",
    "retention_days": 7,
    "max_file_size_mb": 10,
    "max_files": 7
  }
}
~~~

## 10. 安全、失败和降级

日志禁止记录密码、私钥、私钥口令、Worker/Broker token、完整远程命令参数、PTY 输入输出、完整环境变量和未过滤的第三方库错误文本。

日志目录使用 `0700`，日志文件和日志配置文件使用 `0600`。日志查看只读取本地日志文件，不向远程主机发送数据。

日志系统不可用时不应阻断业务命令：配置错误使用默认配置；目录或文件不可写时向 stderr 警告并继续；轮转或清理失败只记录警告。日志记录不能阻塞 SSH、Maven 或 MCP，使用带界限的异步队列，队列满时优先丢弃 DEBUG/INFO，保留 WARN/ERROR。

## 11. 实现拆分和验收

第一阶段新增 `internal/logging` 包，定义配置、默认值、文件权限、公共记录结构、脱敏规则、request ID 和基础轮转，并在根命令初始化 logger、注入 context。

第二阶段新增根级 `logs` 命令，实现 `view`、`follow`、`config show`、`config set` 和 `config reset`，支持时间、级别、组件、命令、request ID 和 session ID 过滤，以及人类可读和 JSON Lines 输出。

第三阶段接入 Maven、MCP、编辑器、工具链、SSH Runtime、Worker、Broker 和转发，为跨进程操作传递 `request_id`，并为关键失败路径补充测试。

验收标准：

- 所有顶层业务命令使用统一日志配置。
- 配置文件缺失时按默认配置运行。
- `tavi logs` 不执行其他业务命令。
- `view` 能合并多个进程日志，`follow` 能实时显示新记录。
- 业务命令的 `--json` 输出不包含日志记录。
- 每条记录包含 `message`、`event`、`status`，失败记录包含 `error.code`。
- 日志中不存在密码、私钥、token、完整命令参数和 PTY 内容。
- 日志目录和文件权限符合用户私有要求。
- 日志不可用时不阻断业务命令。
- 日志查看和配置命令具有稳定退出码和机器可读输出。
