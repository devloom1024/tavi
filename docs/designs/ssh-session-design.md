# SSH 会话与连接管理设计

## 1. 范围

Tavi 增加原生 SSH 客户端、持久化连接配置、会话生命周期和凭据缓存。用户可以按名称管理连接，启动后台会话，附着到交互式 Shell，执行远程命令，并在终端退出后重新附着。

执行层使用 golang.org/x/crypto/ssh。该模块提供远程 Shell、远程进程、TCP 转发、Unix Socket 转发和隧道连接，并提供 SSH Agent、密钥解析、known_hosts 与终端相关组件。

系统 ssh 作为后续兼容入口保留。SSH 会话管理、认证缓存和连接状态由 Tavi 负责。SFTP、文件传输和更多终端功能复用同一会话 Worker 继续扩展。

参考资料

- [Go SSH package](https://pkg.go.dev/golang.org/x/crypto/ssh)
- [Go SSH Agent package](https://pkg.go.dev/golang.org/x/crypto/ssh/agent)
- [WindTerm features](https://github.com/kingToolbox/WindTerm#features)

## 2. 产品模型

连接配置和运行会话分开管理。

连接配置（Profile）描述用户想连接到哪里以及如何认证，具备持久化自增数字 ID（`1, 2, 3...`，删除后不复用）和分组路径名（`group/name`，支持多级分组，例如 `production/api` 或 `测试/B端/109`）。运行会话（Session）表示一次实际建立的 SSH 连接，拥有独立的随机 Session ID 以及可选的人类可读别名（`--name`）。

同一个连接配置默认允许建立多个独立的并行会话（各自独立 Session Worker 和 `*ssh.Client`，故障隔离），多个会话共享 Credential Broker 的内存凭据缓存。单条会话内部继续复用连接执行远程命令、端口转发和后续 SFTP。连接复用（类似 OpenSSH `ControlMaster`）保留为后续可选能力。

~~~mermaid
flowchart LR
  A[连接配置] --> B[Session Worker]
  B --> C[SSH Client]
  C --> D[远程 Shell]
  C --> E[远程命令 Channel]
  C --> F[端口转发]
~~~

## 3. 命令模型

### 3.1 连接和会话

命令采用扁平风格，并严格区分两类位置参数：

- `<profile>`：永远指连接配置，支持持久化自增数字 ID（如 `1`）或分组路径名（支持单级或多级分组，如 `production/api`、`测试/B端/109`）。
- `<session>`：永远指运行中的会话，支持完整 Session ID、唯一短 ID 前缀（如 `3f8a1c2d` 或 `3f`）或创建时通过 `--name` 指定的会话别名。
- 需要按配置批量筛选会话时，使用显式选项 `--profile <profile>`。

~~~text
tavi ssh list [--group <group>]
tavi ssh ps [--profile <profile>]
tavi ssh start <profile> [--name <alias>] [--reuse] [--no-forward]
tavi ssh connect <profile> [--name <alias>] [--no-forward]
tavi ssh attach [<session>]
tavi ssh detach <session>
tavi ssh exec <profile> -- uname -a
tavi ssh exec --session <session> -- uname -a
tavi ssh stop <session> | --profile <profile>
tavi ssh restart <session>
tavi ssh kill <session> | --profile <profile>
~~~

命令语义如下。

- list 以表格展示所有连接配置（含持久化数字 ID、路径名、目标地址、认证方式、当前活跃会话数和备注），支持 `--group` 按分组前缀过滤
- ps 以表格展示运行中的会话（含 8 位短 Session ID、别名、所属配置、状态、运行时长、过期倒计时和 PID），支持 `--profile` 过滤
- start 默认在后台新建独立会话并返回会话信息；仅在显式指定 `--reuse` 时复用已有活跃会话
- connect 默认新建独立会话并立即附着交互式终端；远端正常 `exit` 退出 Shell 后自动停止并清理该会话，主动 detach 时保留后台运行
- attach 附着已有会话的交互式 Shell；目标已被占用返回 `SESSION_ATTACHED`；交互终端下不传参时弹出可附着会话列表供选择
- detach 退出本地终端，保留远程 Shell 和 Worker
- exec 在已有 SSH 连接上创建独立远程 Channel；传 `<profile>` 自动复用该配置最近活跃的健康会话，传 `--session <session>` 在指定会话执行
- stop 等待活动任务结束后正常关闭指定会话（或配合 `--profile` 关闭某配置下全部会话）
- restart 关闭指定会话并按相同配置和别名建立新会话
- kill 强制结束指定会话的 Worker、Shell、命令和端口转发（或配合 `--profile` 强制关闭某配置下全部会话）

当 `<session>` 短前缀命中多条会话，或非交互模式下省略必要参数时：
- 交互式终端（TTY 且非 `--json`）：现场展示编号列表供用户选择，默认回车取消。
- 非交互 / 脚本 / `--json` / Agent 调用：不等待输入，立即返回结构化错误 `SESSION_AMBIGUOUS`（退出码 2）并附带候选会话信息。

### 3.2 连接配置管理

~~~text
tavi ssh add production/api --host 10.0.0.8 --user deploy
tavi ssh update <profile>
tavi ssh remove <profile>
tavi ssh group list
tavi ssh group add production
~~~

连接名称使用分组路径，例如 production/api，新增时自动分配持久化自增数字 ID。一次性连接可以使用独立的 tavi ssh direct 入口，不与已保存连接名称混用。

### 3.3 凭据管理

~~~text
tavi ssh auth status
tavi ssh auth unlock <profile>
tavi ssh auth lock
tavi ssh auth clear <profile>
~~~

- status 显示 Credential Broker 是否运行、缓存数量和剩余时间
- unlock 主动读取并缓存指定配置的凭据
- lock 立即清除内存凭据
- clear 删除指定连接在系统密钥链中的凭据引用

## 4. 连接配置

默认用户配置文件为：

~~~text
~/.config/tavi/ssh/config.toml
~~~

实际路径遵循当前 Tavi 的用户配置目录规则。

配置示例：

~~~toml
next_id = 2

[[groups]]
name = "production"

[[connections]]
id = 1
name = "api"
group = "production"
host = "10.0.0.8"
port = 22
user = "deploy"
auth = "agent"
identity_file = "~/.ssh/id_ed25519"
known_hosts_file = "~/.ssh/known_hosts"
idle_timeout = "10m"
credential_cache_ttl = "10m"
auto_reconnect = false
~~~

连接配置支持以下字段。

- 连接名称和分组
- 主机地址和端口
- 用户名
- SSH Agent 或私钥路径
- known_hosts 路径
- 主机密钥校验策略
- 本地、远程和动态端口转发
- 自动重连策略
- 空闲超时
- 标签和备注

配置文件不保存密码、私钥内容或私钥口令。`proxy_jump` 和 `startup` 字段暂未实现，当前会在配置校验阶段明确返回不支持错误。

## 5. 凭据管理

### 5.1 Credential Broker

每个 Tavi 用户运行一个 Credential Broker。它负责读取系统密钥链、缓存凭据，并为 SSH Session Worker 提供受保护的认证能力。

~~~mermaid
flowchart TD
  A[tavi ssh connect] --> B[Credential Broker]
  B --> C{内存缓存}
  C -->|命中| D[返回认证能力]
  C -->|未命中| E[系统密钥链授权]
  E --> F[仅在内存中缓存]
  F --> D
  D --> G[SSH Session Worker]
~~~

Session Worker 不直接访问系统密钥链。这样多个 Session 可以复用同一次授权，避免每个 Worker 单独触发系统授权窗口。

### 5.2 缓存规则

默认凭据缓存时间为 10 分钟，通过 credential_cache_ttl 配置。

- 系统密钥链成功读取后开始计时
- 新 Session 使用凭据时刷新计时
- 没有活跃使用时超过 TTL 自动清除
- tavi ssh auth lock 立即清除内存缓存
- Broker 重启后需要重新授权
- 已建立的 SSH 连接不因凭据缓存过期而断开
- 新建连接或断线重连在缓存失效后重新获取凭据

系统密钥链的访问控制优先级高于 Tavi 的缓存设置。对于要求每次读取都进行用户确认的密钥链项目，Tavi 不能绕过该授权策略。内存缓存只能减少后续密钥链读取次数。

### 5.3 SSH Agent

私钥认证优先使用 SSH Agent。Credential Broker 可以运行内存 Agent，Session Worker 只请求签名操作，私钥内容不复制到每个 Worker。

Agent 支持密钥生命周期和按次确认策略。系统 SSH Agent 可用时优先复用系统 Agent，Tavi Agent 作为没有可用系统 Agent 时的补充。

密码认证通过 Credential Broker 的私有 IPC 获取。密码只存在于 Broker 和当前认证流程的内存中，不进入命令参数、环境变量、状态文件或日志。

### 5.4 认证失败

后台 start 缺少凭据时返回 CREDENTIAL_REQUIRED。前台 connect 可以通过终端安全输入密码或私钥口令，然后把一次性凭据通过私有启动管道交给 Broker 或 Worker。

## 6. Session Worker

新增内部入口：

~~~text
tavi __ssh_worker
~~~

Worker 负责持有 SSH 连接及其子资源。

- *ssh.Client
- 交互式 Shell
- 远程命令 Channel
- 端口转发 Listener 和连接
- 终端大小
- 自动重连状态
- Session 状态和错误

Worker 运行时复用 internal/mcpclient 的安全模型。

- 私有 runtime 目录
- Unix Socket 或 Windows Named Pipe
- 0600 状态文件或当前用户 ACL
- 随机 Session ID
- 随机 IPC Token
- 每个连接配置的启动锁
- PID 存活检查
- 异常退出后的 stale state 清理
- stop、drain 和替换保护

SSH Worker 使用独立的 internal/sshclient，不直接复用 MCP 的 Connection 接口。MCP 是一次请求一次响应，SSH attach 是持续双向字节流，两者的 IPC 载荷和生命周期不同。

## 7. Attach 通道

~~~mermaid
flowchart LR
  A[本地终端] <--> B[tavi ssh attach]
  B <--> C[Unix Socket 或 Named Pipe]
  C <--> D[SSH Worker]
  D <--> E[远程 SSH PTY]
~~~

Attach 通道支持以下消息。

- 双向终端数据
- 终端大小变化
- detach
- 心跳
- 通道关闭
- 有限输出缓冲

同一会话默认只允许一个交互式终端附着。其他终端收到 SESSION_ATTACHED。后续可以增加 --takeover，让新终端接管本地附着通道，同时保留远程 Shell。

远程 Shell 在 detach 后继续运行。Worker 可以保留有限大小的内存输出缓冲，默认不写入磁盘，防止命令输出中的敏感信息进入日志文件。

## 8. 会话状态

~~~text
starting
connecting
ready
attached
detached
reconnecting
draining
stopped
failed
lost
~~~

~~~mermaid
stateDiagram-v2
  [*] --> starting
  starting --> connecting
  connecting --> ready
  connecting --> failed
  ready --> attached
  attached --> detached
  detached --> attached
  ready --> reconnecting
  reconnecting --> ready
  reconnecting --> lost
  ready --> draining
  draining --> stopped
  attached --> lost
  lost --> connecting
  failed --> starting
~~~

状态文件只保存运行元数据：

~~~json
{
  "id": "3f8a1c2d...",
  "name": "logs",
  "profile": "production/api",
  "pid": 12345,
  "status": "attached",
  "startedAt": "...",
  "lastUsedAt": "...",
  "attached": true,
  "activeExecs": 0,
  "forwardings": [],
  "lastError": null
}
~~~

状态文件不包含密码、私钥内容、密钥链数据或 IPC Token 的明文展示值。

## 9. 空闲回收

默认 Session 空闲超时为 10 分钟，通过连接配置的 idle_timeout 设置。设置为 0 时禁用自动回收。

只有以下条件同时满足时才开始计时：

- 没有终端附着
- 没有运行中的远程命令
- 没有活动端口转发
- 没有文件传输任务

因此，用户仍然附着在终端时，即使没有键盘输入也不会自动断开。detach 后开始倒计时，重新 attach 后取消倒计时。

list 显示会话的预计过期时间：

~~~text
production/api  detached  expires in 6m12s
~~~

Worker 在空闲期限到达时先进入 draining，停止接收新的操作，确认没有活动任务后关闭 SSH 连接并删除状态文件。并发的 attach、stop 和过期处理使用同一会话锁，避免在 attach 成功的同时误删会话。

## 10. 断线和重连

### 10.1 交互式 Shell

交互式 Shell 断线后进入 lost。默认不自动重建 Shell，用户显式执行 restart，避免用户误以为远程进程仍然存在。

### 10.2 端口转发

端口转发可以启用自动重连：

~~~toml
auto_reconnect = true
reconnect_limit = 10
reconnect_backoff = "2s"
~~~

### 10.3 远程命令

连接建立前失败可以重试。远程命令已经发送后连接断开时返回 EXEC_OUTCOME_UNKNOWN，不自动重试。

## 11. 错误模型

错误至少分为以下类别。

- PROFILE_NOT_FOUND 连接配置不存在
- CREDENTIAL_REQUIRED 缺少凭据
- CREDENTIAL_DENIED 系统密钥链拒绝访问
- HOST_KEY_REJECTED 主机密钥校验失败
- AUTH_FAILED SSH 认证失败
- CONNECT_FAILED 网络或 SSH 握手失败
- SESSION_ATTACHED 会话已经被占用
- SESSION_AMBIGUOUS 会话标识符匹配到多个活跃会话
- SESSION_LOST 已建立会话失联
- SESSION_BUSY 会话仍有活动任务
- EXEC_OUTCOME_UNKNOWN 远程命令结果未知
- WORKER_UNAVAILABLE Worker 无法响应

连接失败和认证失败可以直接重试。远程命令结果未知时不自动重放。Worker 无响应时只有确认原实例已清理，才能报告 stop 或 restart 成功。

## 12. 目录结构

建议新增以下模块。

~~~text
cmd/ssh_cmd.go

internal/sshclient/
  model.go
  config.go
  store.go
  client.go
  worker.go
  attach.go
  auth.go
  broker.go
  knownhosts.go
  forwarding.go
  state.go
  ipc.go
  platform_unix.go
  platform_windows.go
~~~

internal/mcpclient 中的 runtime 目录、状态文件、跨平台端点、文件锁和进程清理逻辑可以抽取为共享内部包，或者在 SSH 模块中按相同契约实现。抽取前需要保持 MCP 现有行为不变。

## 13. 实施阶段

### 阶段一

- 连接配置和分组
- Session Worker
- 状态文件和 IPC
- start、list、stop
- 原生 SSH 连接和 Agent 认证

### 阶段二

- 交互式 Shell
- connect、attach、detach
- PTY 和终端大小变化
- 默认 10 分钟空闲回收

### 阶段三

- Credential Broker
- 系统密钥链
- 内存凭据缓存
- 密码和私钥口令认证
- ssh auth 命令组

### 阶段四

- 远程命令
- 端口转发
- 自动重连
- drain、restart 和结果未知处理

### 阶段五

- SFTP 和 SCP
- 会话日志
- 多会话并行
- 会话导入导出
- 启动时恢复会话

## 14. 测试组织

测试覆盖以下方面。

- 配置解析、分组和连接身份
- 凭据缓存命中、过期、清除和并发读取
- Keychain 拒绝和凭据缺失
- Worker 唯一启动、复用、替换和 stale state 清理
- attach、detach、重复 attach 和终端断开
- PTY 输入输出和 resize
- 空闲回收、活动任务保护和并发过期处理
- SSH 认证、known_hosts 和主机密钥拒绝
- 远程命令退出码和结果未知
- 端口转发生命周期
- 断线、重连和显式 restart
- Unix Socket、Windows Named Pipe 和进程树清理

常规验证命令：

~~~bash
go test ./... -count=1
go vet ./...
~~~

