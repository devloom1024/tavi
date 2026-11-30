# Changelog

## 未发布

### Features

* 新增简体中文/英文界面，支持系统 locale 自动选择和 `JTOOLS_LANG` 覆盖，统一帮助、选项说明、初始化、工具链及 MCP 文本提示；JSON、错误码和外部工具输出保持原样。

* 新增 `jtools toolchain init/info/list` 和共享 `config.toolchain.toml`，集中管理 JDK/Maven 注册及版本选择，Maven 执行设置保留在 `config.mvn.toml`。
* 统一 Cobra 子命令树和帮助，支持 `jtools help mcp call`、`jtools toolchain init --help`，保持 Maven 参数完整透传。

* 新增 `jtools mcp`：stdio/Streamable HTTP 工具发现、Schema、搜索和 JSON 调用。
* 支持项目级和用户级 MCP 配置、工具过滤、自动 worker 复用、空闲回收、状态查询及停止。
* 完善 MCP 连接管理：实例 ID、跨项目查询/停止、配置路径筛选、详细状态和逐项停止结果；新增幂等 `start`、等待式 `restart` 及显式取消在途请求选项。


### BREAKING CHANGES

* 原根层 `init/info/list` 改为 `toolchain init/info/list`；工具链初始化不再写入 Maven settings/local_repo。新共享文件存在时不再读取同作用域旧 Maven 工具链字段，缺失时继续回退。

* `jtools mcp stop --json` 改为逐实例 `{state, result, error?}` 结果数组，用于区分成功、已退出和失败。

* 构建最低 Go 版本提高到 1.25，以使用官方 MCP Go SDK。

* 将命令和 Go module 更名为 `jtools`，旧的 `jmvn` 命令不再提供。
* Maven 调整为显式工具入口：使用 `jtools mvn ...`。
* 配置按职责放在项目和用户级 `.jtools/configs/` 下；旧 `.jtools.toml` 与 `~/.jtools/config.toml` 继续作为迁移输入。环境变量使用 `JTOOLS_*`。

### Architecture

* 将 Maven launcher、JDK 检测和通用进程执行拆分到独立内部包，为后续 Java 工具扩展预留边界。

### Fixes

* Windows IDEA 发现和保存路径增加安装描述及启动布局校验，跳过旧安装残留的启动器；继续检查 PATH 后续目录，避免错误候选屏蔽有效安装。

## [0.4.0](https://github.com/devloom1024/jmvn/compare/v0.3.0...v0.4.0) (2026-06-08)

### ⚠ BREAKING CHANGES

* CLI flags (--jdk, --dry-run, --verbose) replaced by environment variables (JMVN_JDK, etc.) and colon-prefix commands (:info, :dry-run, :init, :list, :version, :help). The `jmvn run` subcommand is removed; the root command is now the Maven entry point.

### Features

* redesign CLI with colon-prefix commands for transparent Maven passthrough ([d46857c](https://github.com/devloom1024/jmvn/commit/d46857cf01b633934ad53f0d35283a530e46856a))


### BREAKING CHANGES

* 重构 CLI 设计：以 `:` 前缀区分 jmvn 命令，其余参数全透传 Maven
  * jmvn 命令：`:init`, `:info`, `:list`, `:version`, `:dry-run`, `:help`
  * CLI flag（`--jdk`, `--dry-run` 等）替换为环境变量（`JMVN_JDK` 等）
  * Maven 参数零冲突，`jmvn -pl module test` 开箱即用
  * 移除 `jmvn run` 子命令（根命令即 run）

## [0.3.0](https://github.com/devloom1024/jmvn/compare/v0.2.1...v0.3.0) (2026-05-19)


### Features

* add explicit 'jmvn run' subcommand ([#9](https://github.com/devloom1024/jmvn/issues/9)) ([60811dd](https://github.com/devloom1024/jmvn/commit/60811dd8fc34cc9925373ba22b39e41e422b1ac2))

## [0.2.1](https://github.com/devloom1024/jmvn/compare/v0.2.0...v0.2.1) (2026-05-12)


### Bug Fixes

* add checkout step to release job for gh CLI ([#7](https://github.com/devloom1024/jmvn/issues/7)) ([e385f5a](https://github.com/devloom1024/jmvn/commit/e385f5a5aa839d61a21bcdd903cea0ba249f7027))
* resolve Maven property placeholders & refactor build scripts ([#8](https://github.com/devloom1024/jmvn/issues/8)) ([224fdb6](https://github.com/devloom1024/jmvn/commit/224fdb66ce616dd7e1a4f94ad01759cee4493021))
* trigger release workflow on release published event ([#5](https://github.com/devloom1024/jmvn/issues/5)) ([7778d05](https://github.com/devloom1024/jmvn/commit/7778d05e7821f9b4fd240f633ecddafe34df5ff5))

## [0.2.0](https://github.com/devloom1024/jmvn/compare/v0.1.0...v0.2.0) (2026-05-08)


### Features

* MVP 版本——跨平台 Maven CLI 包装器 ([#1](https://github.com/devloom1024/jmvn/issues/1)) ([b05881b](https://github.com/devloom1024/jmvn/commit/b05881b30f58a256fb1bc247f21401906ccb0d23))
* 初始化工程 ([ae942a2](https://github.com/devloom1024/jmvn/commit/ae942a2ddaa2c8bbbb403767908b273df9fd5d7f))


### Bug Fixes

* add release-please config and checkout step ([#3](https://github.com/devloom1024/jmvn/issues/3)) ([0714b9d](https://github.com/devloom1024/jmvn/commit/0714b9d19ec4aeae4d8b48d6fa693c718ebe6e5f))
