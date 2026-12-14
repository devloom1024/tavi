# MCP OAuth 2.1 技术设计

## 1. 范围与原则

Tavi 为远程 Streamable HTTP MCP Server 提供符合 MCP OAuth 2.1 规范（RFC 9728 / RFC 8414 / RFC 7591 DCR / PKCE `S256` / RFC 8707 `resource`）的客户端认证能力，复用了官方 Go MCP SDK v1.8.0 的 `auth` 与 `oauthex` 包。

核心约束：
- **交互与连接解耦**：交互式浏览器登录统一收敛于 `tavi mcp auth login <server>`；日常发现、工具调用与后台 worker 永不自动弹窗阻塞，未认证或无法自动刷新时快速失败并返回 `AUTH_REQUIRED`（退出码 `3`）。
- **零配置接入与零开销兼容**：遵循规范的 OAuth 服务（如 `https://mcp.espressif.com/docs`）仅配置 `{"url": "..."}` 即可自动完成发现与动态客户端注册；免认证 HTTP 服务无额外 `.well-known` 请求；已配置静态 `headers.Authorization` 的服务保持原有行为。
- **跨项目共享凭据**：凭据以规范化 Endpoint URL（及可选静态 OAuth 身份参数）为键，保存在用户私有状态目录中，同一远程服务在多个项目间只需登录一次。

## 2. 架构与模块职责

```mermaid
flowchart TD
  CLI["CLI / Agent 调用"] --> AuthCmd["tavi mcp auth login / status / logout"]
  CLI --> OpsCmd["tavi mcp info / grep / request / start"]

  AuthCmd --> Login["交互式 Login (go-sdk/auth + Loopback 回调)"]
  Login --> Store["私有凭据库 (XDG_STATE_HOME/tavi/mcp-oauth)"]

  OpsCmd --> Provider["Provider (Direct / Worker)"]
  Provider --> StoredHandler["StreamableClientTransport + storedOAuthHandler"]
  StoredHandler --> Store
  StoredHandler --> Remote["远程 Streamable HTTP MCP Server"]
```

| 文件 | 职责 |
| --- | --- |
| `internal/mcpclient/oauth_store.go` | Endpoint 规范化、跨项目凭据 Key、私有目录原子读写、带跨平台文件锁的并发安全刷新 `persistentTokenSource`（支持 RFC 8707 `resource`） |
| `internal/mcpclient/oauth_handler.go` | 非交互 `storedOAuthHandler`、交互式 `Login`（`go-sdk/auth.AuthorizationCodeHandler` + 本地 Loopback 回调）、`AuthStatus`、`Logout` / `LogoutAll` |
| `internal/mcpclient/browser_unix.go` / `browser_windows.go` | 跨平台启动系统默认浏览器（不阻塞，失败可降级为手工复制 URL） |
| `internal/mcpclient/config.go` | 可选 `oauth` 配置结构、校验及 `${ENV_VAR}` 展开 |
| `internal/mcpclient/direct.go` / `request.go` | HTTP Transport 接入 `storedOAuthHandler`，透传 `AUTH_REQUIRED` 不被吞没为 `CONNECT_FAILED` / `CALL_OUTCOME_UNKNOWN` |
| `internal/mcpclient/provider.go` / `worker.go` | Worker 启动阶段私有错误文件（`startup-<token>.err`）透传机制，将 `AUTH_REQUIRED` 精确返回给 CLI |
| `cmd/mcp/auth.go` | `tavi mcp auth login / status / logout` 子命令与文本/JSON 展示 |

## 3. 凭据存储、刷新与安全

1. **存储目录与权限**：默认存放在 `config.UserStatePath(home, "mcp-oauth")`（可通过 `TAVI_MCP_OAUTH_DIR` 覆盖）。目录通过 `protectDir` 保护（Unix `0700` + UID 校验，Windows 当前用户独占 DACL）；凭据文件经临时文件 `0600` + 原子重命名写入。
2. **凭据 Key 推导**：规范化 Endpoint（scheme/host 小写、去默认端口 `:80`/`:443`、保留路径）并结合显式静态配置（`clientId`、`clientIdMetadataDocument`、排序后的 `scopes`）计算 SHA-256。动态 token 不参与 worker `Resolved.Key`。
3. **并发刷新防竞争**：`persistentTokenSource.Token()` 在获取跨平台文件锁 `<key>.lock` 后执行二次磁盘读取（Double-Check）。若其他进程已完成刷新，直接复用磁盘上的新 token；仅在确实过期时调用 `/token`（附带 `resource` 与客户端认证信息）并原子更新 `access_token` 与旋转后的 `refresh_token`。
4. **Header 隔离**：OAuth 发现、DCR、换取与刷新 token 使用独立 `*http.Client`，不经过 `headerTransport`，防止将 MCP 自定义请求头泄露给第三方授权服务器。
5. **脱敏与联动**：`tavi mcp auth status`（含 `--json`）绝不输出 token、refresh token 或 client secret。`login` 与 `logout` 完成后主动停止对应运行中的 worker 并失效本地工具目录缓存；同时运行中的 worker 收到 401 时会先尝试重读磁盘凭据实现跨进程热恢复，失败则返回 `AUTH_REQUIRED`。

## 4. 错误码契约

| 错误码 | 退出码 | 说明 |
| --- | --- | --- |
| `AUTH_REQUIRED` | 3 | 远端服务需要 OAuth 认证、登录已过期或需要扩展 scope，提示运行 `tavi mcp auth login <server>` |
| `AUTH_FAILED` | 3 | OAuth 发现、注册、回调校验或换取 token 失败 |
| `AUTH_NOT_APPLICABLE` | 2 | 对 stdio / profile、已禁用 OAuth 或已配置静态 `Authorization` 头的 Server 执行 `auth login` |
