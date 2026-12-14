# MCP Client 技术设计

## 1. 范围与架构

工具目录缓存、渐进式加载和技能发布的增量设计见 [MCP 服务、渐进式工具发现与 Skills over MCP](mcp-progressive-loading-and-skills.md)；远程 HTTP Server 的 OAuth 2.1 认证设计见 [MCP OAuth 2.1 技术设计](mcp-oauth-design.md)。

tavi 通过 `cmd/mcp.NewCommand` 提供发现、详情、搜索、工具调用和 worker 状态管理，命令组挂载到统一的 tavi 命令树，继承上下文与标准流；CLI 边界统一保留 MCP 的 JSON 诊断和退出码。该命令组不加载 Java 工具链。`internal/mcpclient` 使用官方 Go MCP SDK v1.8.0，最低 Go 版本为 1.25。

```mermaid
flowchart TD
  A[AI 或用户] --> B[tavi mcp]
  B --> C[选择项目或用户 JSON 配置]
  C --> D{连接模式}
  D -->|默认| E[私有 IPC 与后台 worker]
  D -->|no-daemon| F[直连 Provider]
  E --> G[官方 MCP SDK]
  F --> G
  G --> H[本地 stdio Server]
  G --> I[远程 Streamable HTTP Server]
```

MCP 不使用 Maven 的配置解析或 `Prepare -> exec.Cmd` 执行接口，也不要求 Maven/JDK。原有 Maven 分层和透传规则不变。

| 文件 | 职责 |
| --- | --- |
| config.go | JSON 文件选择、项目边界、环境替换、工具过滤与连接身份 |
| direct.go | SDK 接入、分页、工具调用和完整结果编码 |
| request.go | MCP 请求分派、标准 SDK 方法和扩展请求 |
| provider.go | 直连/worker 获取、创建、复用和失效 |
| management.go | 独立的 Inspect/Start/Stop/Restart、实例选择和逐项结果 |
| worker.go | 后台进程、并发请求、取消与空闲回收 |
| ipc.go | 私有状态、令牌、启动锁和长度前缀消息分帧 |
| platform_windows.go | 当前用户命名管道、ACL、文件锁和 Job Object |
| platform_unix.go | 私有目录、Unix socket、文件锁和进程组 |
| errors.go | 稳定错误标识与退出码 |

## 2. 配置契约

文件格式、选择优先级、cwd 与输入规则集中维护在 [使用说明](../guides/mcp.md#配置文件)。选择一份文件，不隐式合并；只在访问目标 Server 时展开其配置。Maven 的 TOML 配置不承载 MCP 字段。

worker 身份摘要包括项目、配置文件、Server、有效 cwd、展开后的连接配置、有效环境指纹，以及当前可执行文件版本信息。其中远程 Streamable HTTP 连接仅对代理与 TLS 证书相关环境变量（如 `HTTP_PROXY`、`HTTPS_PROXY`、`NO_PROXY`、`ALL_PROXY`、`SSL_CERT_FILE`、`SSL_CERT_DIR`、`GODEBUG`）计算环境指纹（URL 与请求头已在展开后直接参与摘要）；本地 stdio 连接保留继承环境，但排除易变的 shell/终端/Agent 会话元数据（如 `_`、`SHLVL`、`OLDPWD`、`PWD`、终端或 Agent 会话标识与 `TAVI_REQUEST_ID`），显式配置在 Server `env` 中的覆盖值仍正常参与身份计算。状态文件不包含展开后的认证信息；worker bootstrap 经继承 stdin 传递，不进入 argv。

界面语言覆盖 `TAVI_LANG` 从自动继承的环境中排除，因此它不进入默认 stdio 子进程环境或连接指纹。显式 Server env 或参数引用仍正常参与身份计算。worker 和 IPC 的消息保持原始形式，由每次 CLI 的 Translator 在文本展示端渲染，JSON 输出不受影响。

## 3. 生命周期

启动锁使用操作系统文件锁，不靠 PID 判断锁归属。锁按项目、配置文件、Server 和 cwd 的槽位划分，同槽位的获取、启动、停止、重启串行执行；重启持锁直到旧实例清理和新实例就绪，避免并发创建替代连接。连接 Key 仍包含完整配置指纹；独立随机 ID 标识一次 worker 生命周期，不使用 PID 或可重复的 Key 作为精确实例选择器。旧配置 worker 经认证 IPC 标记 retiring，完成现有请求后关闭。元数据在自有 Server、流和监听端点关闭后清理。

worker 只在没有在途请求时判断空闲期限；ping/status 不延长服务保活。CLI 结束不关闭共享连接，--no-daemon 则关闭自己创建的连接。显式 stop 取消请求并等待清理，远程服务进程不受控制。

管理 API 分为只读 Inspect 和 Start/Stop/Restart。选择器默认受项目限制，显式 AllProjects 才跨项目；ConfigPath 可进一步过滤，ID 只匹配该次生命周期。无响应且进程存活时保留元数据并返回失败，不按 PID 强杀或创建替代。Stop 逐实例返回操作结果，只有确认原实例清理完成才报告成功。损坏元数据通过聚合错误报告，其他有效实例可继续处理。命令契约集中维护于 [管理连接](../guides/mcp.md#管理连接)。

等待式重启通过认证的 drain IPC 暂停业务请求接收；已有请求继续执行，空闲回收在等待期间暂停。在途计数归零后提交 retiring 并关闭；drain 超时恢复接收并报告 WORKER_BUSY，CLI 断开在提交关闭前也会撤销 draining。强制重启通过 stop 显式取消请求。控制操作不更新业务活动时间，不自动重放任何工具调用。旧协议 worker 不理解 drain 时失败退出，允许显式 stop 后 start。

本地 stdio 进程在 Windows 以挂起方式创建，加入设置 KILL_ON_JOB_CLOSE 的 Job Object 后再恢复，避免子进程先于归属建立而逃逸。Unix 使用独立进程组，正常关闭后清理组内后代；这不控制服务刻意脱离进程组的外部进程。

## 4. IPC 与失败语义

IPC 使用 4 字节大端长度前缀、版本号、随机请求 ID 和随机访问令牌。每个连接一个请求，支持半包、粘包、大响应和并发调用。普通帧大小限制为 16 MiB，`request` 响应允许 32 MiB，以容纳 16 MiB 原始文件的 Base64 编码。目录和端点仅当前用户可访问。

CLI 断开会取消对应请求。调用期限、连接期限、worker 启动期限彼此独立。worker 启动前失败可以重新发起新的命令，但工具调用发出后不做自动重放；失联返回结果未知，而非断言工具未执行。

工具过滤在发现与调用端统一执行。SDK 请求使用 json.RawMessage，避免 CLI 对输入大整数做浮点转换。返回完整 SDK MCP 结果，不只抽取 text。工具 isError 经 IPC 传递退出码 4，不能被误报为成功。

## 5. 测试组织

`internal/mcpclient` 的测试进程包含专用 stdio Mock Server、worker 测试入口和子进程夹具。HTTP 测试使用本地 httptest Server，不依赖公网或账号。CLI 黑盒测试另行编译真正的 tavi，并以临时项目和配置调用。

测试覆盖项目查找与用户回退、非法配置不回退、选中 Server 延迟校验、过滤、原始 JSON、大整数输入、分页、完整非文本结果、错误退出码、CLI 管道与文件输入、并发唯一启动、复用、空闲回收、长请求、项目隔离、环境/HTTP 认证变化、超时、取消、进程树清理、失联不重放、大 IPC 响应及非法访问令牌。

连接管理测试补充幂等启动且不调用工具、项目/配置/cwd/ID 选择、旧 ID 隔离、逐项停止与清理确认、无响应和损坏元数据、等待式重启与并发启动、等待超时/取消保留连接、强制重启不重放，以及 status 不延长空闲期限。CLI 黑盒验证管理参数、JSON 结构和配置损坏后的状态查询。

国际化黑盒测试在同一临时项目内切换 TAVI_LANG，确认仅启动一个 Server、工具发现和调用 JSON 完全一致、JSON 诊断与退出码一致，中文文本诊断按语言渲染。

```bash
go test ./... -count=1
go vet ./...
```

CI 对 Windows、Linux、macOS 执行测试，并对 Linux 增加 race 检查。交叉编译只能验证目标编译，不等于目标平台运行通过；交付说明记录实际执行的平台与真实服务联调情况。
