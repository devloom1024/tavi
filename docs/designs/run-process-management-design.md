# `tavi run` 进程管理设计（Phase 0 & Phase 1）

## 1. 背景与目标

`tavi run` 当前提供 `tavi run java` 与 `tavi run cmd` 两个入口，支持运行 Java 源码、Maven 项目主类及前端开发服务器等项目命令，但底层采用最简单的同步前台执行（`exec.Cmd.Run`）。在 Agent 自动化联调与本地开发场景下存在三个明显短板：

1. **缺少前台进程树保护**：当 `tavi` 被外部超时、取消或信号终止时，派生出的多层子进程（例如 Windows 下 `cmd.exe -> node -> vite` 或 Unix 下的后台子进程）可能残留并持续占用端口。
2. **无法托管后台长驻服务**：后端 Java API 与前端 dev server 本质上是常驻服务。Agent 的单次命令调用通常有超时限制，前台阻塞会导致卡死，而让 Agent 自行拼装 `nohup ... &` 跨平台极不稳定且无法收集状态和日志。
3. **缺少统一的生命周期管理**：缺少查看运行状态、追踪合并日志、优雅停机、重启（含 Maven 重新编译）以及清理退出记录的标准命令。

本设计覆盖两个阶段：
- **Phase 0**：下沉跨平台进程树托管原语至 `internal/process`，为前台运行提供进程树级联清理保护。
- **Phase 1**：基于独立隐藏 Supervisor Worker（`tavi __run_worker`）实现面向本地开发与 Agent 工作流的轻量级受管进程生命周期管理。

### 明确边界（非目标）
- 不做系统服务注册或开机自启（不属于本地开发工具职责）。
- 不做无限自动拉起守护（开发场景默认不自动重启，防止编译/运行错误时死循环刷爆 CPU）。
- 不做后台交互式 PTY 附着（后台模式通过 pipe 收集日志，前台直连终端体验保持 100% 不变）。

---

## 2. 已确认的关键决策

1. **Maven 目标后台启动默认异步返回**：`tavi run java -d` 在完成配置校验并拉起 Worker 后默认立即返回（状态为 `building`），不卡住 Agent；提供 `--wait[=<duration>]` 供需要等待构建完成并进入 `running` 的场景使用。
2. **合并日志流与滚动上限**：后台受管进程的 `stdout` 与 `stderr` 默认合并写入单一 `output.log`，保留时间先后顺序；单文件上限 `10MB`，最多保留 `1` 份滚动备份 `output.log.1`（单实例总日志上限 `20MB`）。
3. **同项目同名实例互斥（后台模式）**：同一项目根目录（或当前目录）下不允许同时运行两个同名活跃后台实例，重复启动报错（`INSTANCE_ALREADY_RUNNING`，退出码 `2`）并提示使用 `--replace` 或 `tavi run restart`。前台实例不做同名互斥，也不与后台实例的 `--replace` 互相干扰。
4. **前台轻量受管模式（`mode = fg`）**：前台运行（不带 `-d`）不再是“不可见”的孤立执行，而是在当前 CLI 进程内复用 `workerRuntime` 注册临时 `state.json` 与本地 IPC 端点，使另一终端可通过 `tavi run ps` 观测并通过 `tavi run stop` / `tavi run kill` 终止；同时保持直连终端 TTY（不写 `output.log`）、退出自动清理记录，且明确拒绝 `logs` 与 `restart`。

---

## 3. Phase 0：前台进程树保护

### 3.1 设计原语

在 `internal/process` 新增跨平台托管执行能力：

```go
type ExecOptions struct {
    GracePeriod time.Duration // 默认 5s
    IsolatePgid bool          // 强制独立进程组（后台与非 TTY 场景）
}

func ExecManaged(ctx context.Context, cmd *exec.Cmd, opts ExecOptions) error
```

### 3.2 跨平台行为与 TTY 保护

| 平台与场景 | 托管机制 | 取消/退出清理流程 |
| --- | --- | --- |
| **Windows（所有场景）** | `CreateJobObject` + `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`；以 `CREATE_SUSPENDED` 创建子进程并加入 Job 后再恢复主线程（保留控制台交互） | 取消时等待短暂退出机会，随后关闭 Job 句柄 / `TerminateJobObject` 终止整棵进程树 |
| **Unix（非 TTY：Agent / 管道 / CI）** | `SysProcAttr{Setpgid: true}` | `ctx.Done()` 时向 `-pgid` 发送 `SIGTERM`，等待 `GracePeriod`（默认 5s），超时后向 `-pgid` 发送 `SIGKILL` |
| **Unix（交互式 TTY）** | 保持与终端同一前台进程组（避免子进程读 stdin 触发 `SIGTTIN` 挂起，并保留原生 `Ctrl+C` 分发） | 捕获取消或 IPC `stop`/`kill` 时先收集子孙进程 PID，向直接子进程及其子孙进程转发 `SIGTERM`，并在 `GracePeriod` 后强杀 |

### 3.3 接入点
- `cmd/command_run.go`：`launchCommandTarget` 经由 `runproc.Manager.RunForeground`（底层使用 `process.StartManaged`）执行前台命令，在保留原生 TTY 与退出码的同时提供跨终端观测与停杀。
- `cmd/java_run.go`：非 `--dry-run` 前台执行经由 `runproc.Manager.RunForeground` 执行（含 Maven 构建阶段与 JVM 运行阶段）。
- `internal/javarun/maven.go`：`MavenClasspath` 执行 Maven 构建时使用 `process.ExecManaged`。

---

## 4. Phase 1：CLI 命令设计

### 4.1 命令树

```text
tavi run
  ├── java [file or directory] [--target ...] [--module ...] [--class ...] [--list] [--dry-run]
  │        [-d|--detach] [--name <alias>] [--replace] [--wait[=<duration>]] [--json]
  │        [-- program arguments...]
  ├── cmd  [--target ...] [--list] [--dry-run]
  │        [-d|--detach] [--name <alias>] [--replace] [--wait[=<duration>]] [--json]
  │        [-- executable or additional arguments...]
  ├── ps      [--all] [--status running|exited|all] [--json]
  ├── logs    <instance> [-n|--tail <lines>] [-f|--follow] [--all] [--json]
  ├── stop    [<instance>] [--all] [--global] [--timeout <duration>] [--json]
  ├── kill    [<instance>] [--all] [--global] [--json]
  ├── restart <instance> [--all] [--wait[=<duration>]] [--json]
  └── prune   [--all] [--json]
```

> 所有新增子命令与选项均不读取运行配置作为帮助渲染前提，遵守命令树帮助无副作用契约，并提供完整中英文翻译。

### 4.2 关键选项与语义

- **后台启动（`tavi run java` / `tavi run cmd`）**
  - `-d, --detach`：后台受管运行。与 `--list`、`--dry-run` 互斥。
  - `--name <alias>`：指定实例名称；未指定时按目标名、Java 主类简名、源文件名或可执行文件名自动推导并规范化。
  - `--replace`：若同项目已有同名活跃实例，先优雅停止再启动新实例。
  - `--wait[=<duration>]`：等待实例进入 `running` 状态（默认超时 `30s`；不带值时默认为 `30s`）。仅与 `-d` 组合使用。若等待期间构建失败或进程立即退出，直接返回非零错误并附带末尾日志诊断。
  - `--json`：输出结构化 JSON（仅后台模式或管理命令使用）。
- **实例定位 `<instance>`**
  - 优先跨项目精确匹配完整 ID 或 8 位短 ID。短 ID 冲突时返回 `INSTANCE_AMBIGUOUS`（退出码 `2`），列出完整 ID 与项目路径。
  - 再按精确名称、唯一 ID 前缀的顺序匹配。默认限定当前工作目录所属项目（依次查找 `config.run.toml` 根目录、Git 根目录、当前目录）。`logs` 和 `restart` 加 `--all`、`stop` 和 `kill` 加 `--global` 时跨项目匹配。
  - 找不到返回 `INSTANCE_NOT_FOUND`（退出码 `1`）。若只有其他项目匹配，单个候选给出项目路径和完整 ID 命令，多个候选提示通过 `tavi run ps --all --status all` 查看。匹配有歧义时返回 `INSTANCE_AMBIGUOUS`，不等待交互输入。
- **状态列表（`tavi run ps`）**
  - 输出包含 `Mode` 列（`fg` / `bg`），同时展示运行中的前台实例与后台受管实例（及后台历史退出记录）。
- **日志查看（`tavi run logs <instance>`）**
  - `-n, --tail <lines>`：默认输出末尾 `100` 行，`0` 表示输出当前保留的全部日志。
  - `-f, --follow`：持续跟随新输出；当目标实例进入终态（`exited` / `failed` / `stopped`）且剩余日志读取完毕后自动退出。
  - 对前台实例（`mode = fg`）执行时直接返回明确提示，说明日志输出在其前台终端、未落盘。
- **停止与强杀（`tavi run stop` / `tavi run kill`）**
  - 传入 `<instance>` 停止单个实例（前后台均可）；传入 `--all` 停止当前项目下全部活跃实例；`--all --global` 停止本机所有项目下的活跃实例。
  - `stop` 支持 `--timeout`（默认 `5s`），Unix 先发 `SIGTERM` 超时再 `SIGKILL` 整棵进程树；Windows 通过 Job Object 终止整棵进程树。
- **重启（`tavi run restart <instance>`）**
  - 读取后台实例持久化保存的 `spec.json`，停止旧实例后以原配置、原参数、原名称拉起新实例；Maven Java 目标自动重新编译运行最新代码。
  - 对前台实例（`mode = fg`）执行时明确拒绝，提示使用 `--detach` 后台启动以支持重启。
- **清理（`tavi run prune`）**
  - 删除当前项目（加 `--all` 为全局）所有已处于终态（`exited` / `failed` / `stopped`）的实例目录与日志。

---

## 5. Phase 1：技术架构与运行时实现

### 5.1 Supervisor Worker 模式

在 `main.go` 入口拦截隐藏命令 `tavi __run_worker`（与 `__mcp_worker` 保持一致，不进入 Cobra 树）。

```mermaid
flowchart LR
  CLI["tavi run (CLI)"] -->|spawn detached + bootstrap JSON| W["tavi __run_worker"]
  W -->|IPC handshake / control| CLI
  W -->|Process Group / Job Object| Child["Maven build -> Java / Command"]
  W -->|10MB rotating writer| Log["output.log (+ output.log.1)"]
  W -->|atomic rename| State["state.json"]
```

### 5.2 Java 后台执行的生命周期归属

1. **配置与目标校验在 CLI 侧同步完成**：非法目标、缺失文件、错误工作目录在拉起 Worker 前立即失败返回。
2. **Maven 构建、Classpath 导出、`PrepareLaunch` 与 `Cleanup` 全部在 Worker 内完成**：
   - 避免 CLI 退出时过早删掉后台 JVM 运行期依赖的 `@argfile` 或 `Pathing JAR`；
   - Maven 编译输出写入同一份 `output.log`，可在 `tavi run logs` 完整排查；
   - 编译阶段处于 `building` 状态，可随时被 `tavi run stop` / `kill` 干净中断。

### 5.3 状态机与自愈

- 状态枚举：`starting`、`building`、`running`、`stopping`、`stopped`、`exited`、`failed`。
- **Reconcile（异常死亡自愈）**：读取 `state.json` 时若记录仍为活跃态但 `process.IsAlive(worker_pid)` 为 `false`，后台实例自动修正为 `failed`（附带说明 `supervisor exited unexpectedly`）并清理残留 IPC socket；前台实例（`mode = fg`）直接清理残留状态目录与 IPC socket，避免历史垃圾堆积。

### 5.4 目录布局、IPC 与并发安全

```text
# 持久化状态与日志（默认 ~/.local/state/tavi/run，支持 TAVI_RUN_STATE_DIR 覆盖）
<state_dir>/
  ├── locks/
  │   └── <project_hash>-<name_hash>.lock   # 启动/替换互斥锁
  └── instances/
      └── <id>/                             # 16位随机 hex
          ├── state.json                    # 原子写（tmp + rename）
          ├── spec.json                     # 0600，保存原始启动规格供 restart 复用
          ├── output.log                    # 当前合并日志
          └── output.log.1                  # 滚动备份（最多 1 份，10MB）

# IPC 端点（默认 $XDG_RUNTIME_DIR/tavi-run 或 /tmp/tavi-run-<uid>，支持 TAVI_RUN_RUNTIME_DIR 覆盖）
Unix:    <runtime_dir>/<short_id>.sock      (目录 0700，路径极短满足 104B 限制)
Windows: \\.\pipe\tavi-run-<sid_hash>-<short_id>  (仅当前用户 SID ACL)
```

IPC 采用行分隔 JSON 请求/响应协议，支持方法：
- `status`：返回实时实例状态；
- `wait_running`：阻塞直到进入 `running` 或终态（供 `--wait` 使用）；
- `stop`（带 `timeout_ms`）：触发优雅停止整棵进程树；
- `kill`：立即强杀整棵进程树。

### 5.5 滚动日志与 Tail / Follow

- `RotatingWriter`：并发安全地将子进程 stdout/stderr 写入 `output.log`，单文件达到 `10MB` 时原子切分为 `output.log.1` 并重建 `output.log`。
- `ReadTail`：优先从 `output.log` 末尾反向按块读取最近 N 行；若不足且存在 `output.log.1` 则从旧文件末尾补足。
- `Follow`：先输出初始 tail，随后每 `100ms` 轮询文件大小与重命名/截断（跨平台无额外依赖）；每轮检测实例状态，一旦实例进入终态且读完剩余字节即自动结束。

### 5.6 前台轻量受管模式（In-Process Foreground Supervision）

前台运行与后台运行共享同一套 `workerRuntime` 状态机与 IPC 协议，但在运行形态和语义上按归属权做了清晰分层：

| 维度 | 前台轻托管（`mode = fg`） | 后台全托管（`mode = bg`，`-d`） |
| --- | --- | --- |
| 托管载体 | 当前 CLI 进程内直接运行 `workerRuntime`（`WorkerPID = 当前 CLI PID`） | 脱离终端的独立子进程 `tavi __run_worker` |
| I/O 与日志 | 直连当前终端 `stdin/stdout/stderr`，保留原生 TTY 与退出码，不写 `output.log` | Pipe 合并重定向至滚动日志 `output.log`（+ `.1`），支持 `tavi run logs` |
| 生命周期记录 | 仅运行期间在 `ps` 可见；正常退出、`stop`/`kill` 或异常死亡后自动清理 | 退出后保留 `exited`/`failed`/`stopped` 记录供排错，由 `prune` 清理 |
| 同名并发 | 允许同项目同名并发，且不阻塞或被后台 `--replace` 误杀 | 同项目同名后台实例严格互斥 |
| `ps` / `stop` / `kill` | 完全支持（含 Maven `building` 阶段中断与跨终端终止） | 完全支持 |
| `logs` / `restart` | 明确报错提示（不引入跨平台 PTY 代理层，也不擅自变更模式） | 完全支持 |

> **退出排空优化**：`workerRuntime` 使用 `WaitGroup` 追踪在途 IPC 连接。前台正常退出（无 IPC 客户端）时监听关闭后立即返回，零额外等待；若由另一终端的 `stop`/`kill` 触发终止，则短暂等待在途响应刷出后再删除状态目录与 socket。

---

## 6. 包结构规划

- `internal/process/`：跨平台进程树托管（`ExecManaged` / `StartManaged`，含 Unix 交互式 TTY 子孙进程清理）、`IsAlive`、后台脱离启动（`ConfigureDetached`）、跨平台本地 IPC（Unix Socket / Windows Named Pipe）与文件锁。
- `internal/runproc/`：受管进程模型（含 `Mode`）、持久化存储与 Reconcile、滚动日志与 Tail/Follow、`__run_worker` 与进程内前台共享运行时、高层 `Manager`（Start / RunForeground / List / Resolve / Stop / Kill / Restart / Prune）。
- `cmd/`：`run_cmd.go`（`tavi run` 管理子命令）、更新 `java_run.go` 与 `command_run.go`。
- `main.go`：顶层拦截 `__run_worker`。
- `internal/i18n/locales/`：补齐全部中英文词条。
