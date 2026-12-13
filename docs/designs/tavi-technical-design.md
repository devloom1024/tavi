# Tavi 技术方案

## 范围

Tavi 是供 agent 调用的命令行工具集，CLI 入口为 `tavi`。Maven 和编辑器分别使用独立适配器，MCP Client 使用独立协议执行路径。

## 命令模型

Cobra 根命令注册 `mvn`、`mcp`、`open`、`toolchain`、`config` 和 `version`，并从命令树生成帮助。工具命令占用明确的入口，未知命令由 CLI 拒绝。

`registerModules` 将各模块的操作命令挂到根命令，把注册了配置检查的模块挂到 `config` 下。`internal/configview` 定义查询使用的配置文件、来源和值的报告结构。查询在本地读取各模块信息，完整入口见[查看配置](../guides/configuration.md#查看配置)。

`mvn` 关闭 Cobra 参数解析，后续参数由 Maven 接收。根层 `--dry-run` 在 `mvn` 前使用。`tavi help mvn` 显示包装器帮助，`tavi mvn --help` 将帮助参数交给 Maven。

## 分层结构

```text
cmd/
  root.go              # 统一命令树、参数边界和诊断入口
  toolchain_cmd.go     # 共享工具链管理命令组
  init_cmd.go          # 工具链配置初始化
  info.go              # 工具链解析结果
  list.go              # 工具链注册表
  version.go           # 版本信息

internal/
  application/         # 环境加载、注册表和执行流程
  config/              # XDG 路径、项目路径及 Maven 执行设置读取
  configview/          # 配置查询共用的报告结构
  i18n/                # 语言检测、内嵌词条与本地化错误
  toolchain/           # 共享配置、JDK 检测和 JDK/Maven 解析
  tools/maven/         # Maven 配置合并、校验和 launcher 构造
  tools/editor/        # 编辑器发现与启动
  mcpclient/           # MCP 配置、协议、私有 IPC 和后台连接池
  process/             # 子进程和退出码
  util/                # 路径等基础工具
```

### `cmd`

根入口负责注册命令、绑定上下文和标准流、执行及错误格式化。`cmd/mcp.NewCommand` 和编辑器构造函数返回可挂载的命令，不独立执行另一棵根命令树，不再拼接帮助前缀。CLI 边界保留 MCP 的 typed error、JSON 诊断和退出码，包括在进入业务回调之前发生的解析失败。帮助只读取命令元数据。MCP 的具体设计见 [MCP Client 技术设计](mcp-client-design.md)。

每次构造命令树时选择不可变 Translator，并通过 context 传给动态文本渲染。`cmd/localization.go` 在展示层翻译命令元数据，统一生成本地化帮助标题和选项默认值。Cobra 模板函数只注册一次，不捕获某次执行的语言；`internal/i18n` 不依赖 Cobra，因此配置、工具链、MCP 协议层无需依赖 CLI 框架。

中英文词条经 go:embed 编入二进制，语言选择无需加载配置。Windows 在无环境覆盖时调用用户区域设置 API；POSIX 平台依靠 locale 环境变量。tavi 自有格式化错误保留消息模板和独立参数，在 CLI 边界渲染并保留原始错误链/退出码；第三方解析错误只匹配已知完整格式，不在任意输出或路径中做子串替换。MCP JSON 诊断、业务结果和外部进程输出不翻译。详细语言契约集中维护在 [显示语言](../guides/configuration.md#显示语言)。

### `config`

共享配置与子命令配置共用标准路径定位。工具链决定工具安装和版本；Maven 文件维护执行设置。

```text
项目：.tavi/configs/config.toolchain.toml + config.mvn.toml
用户：$XDG_CONFIG_HOME/tavi/config.toolchain.toml + config.mvn.toml
环境变量：TAVI_*
```

`config` 维护 XDG 路径和 Maven 输入模型。`toolchain` 负责共享文件的模型、严格解码、模板及读取逻辑。用户和系统目录规则见[配置指南](../guides/configuration.md#配置文件)。

`application.Environment` 为 Maven 组合独立查找的执行设置与共享工具链，再把共享版本和注册表交给 Maven resolver。`tools/maven.Config` 保存最终执行值及来源。`application.Runner` 负责执行或预览；MCP 使用自己的配置模型和 Connection Provider。

### `toolchain`

该层负责共享文件选择、JDK/Maven 安装选择和来源追踪。`Loader.Load` 分别查找用户和项目工具链文件。损坏的文件或未知字段会报错。`LoadGlobal` 提供用户级注册表，供 `toolchain list` 使用。

JDK 检测继续读取 `.java-version`、`pom.xml` 和 `.mvn/jdk.config`。`Context.Java` 使用独立的 JDK resolver，并标识 detected 来源；`ResolveMaven` 统一执行 Maven 安装路径的选择规则。它们可由其他 Java 子命令复用，不要求 Maven 设置或实际安装有效。当前不新增 java 执行入口。

### `tools/maven`

该层负责：

- 使用共享的 JDK/Maven 解析规则并合并 Maven 专用配置；
- 校验 Java 可执行文件、Maven home、`m2.conf` 和 classworlds jar；
- 读取 `.mvn/jvm.config`；
- 构造目标 JDK 启动 Maven launcher 的参数；
- 注入 settings 和本地仓库参数。

### `process`

只处理通用子进程运行、失败退出码和 `exec.Cmd` 预览。标准流由入口装配层绑定。该包不依赖 Maven。

### `tools/editor`

启动前验证目录并转换为绝对路径。编辑器适配器按平台查找启动文件，用单个目录参数直接启动进程，启动后释放进程句柄。`open config` 在用户配置目录保存选中的启动器，通过文件锁保护写入并使用同目录临时文件替换配置。查找顺序见 [打开目录](../guides/editors.md#定位和保存启动器)。

Windows 的 IDEA 候选在执行文件检查后还会校验实际安装根目录的 product-info.json、Windows launcher 和描述中声明的 vmoptions。PATH 各目录独立检查，残留的首个同名启动器不会屏蔽后续有效安装。显式路径错误立即失败；自动候选跳过，保存的错误路径发出提示并回退。该布局检查不启动 IDE，也不保证全部运行依赖健康。

## 执行流程

### Maven

`toolchain.Java` 和 `toolchain.Maven` 返回解析后的安装信息及来源。Maven 适配器把这些结果与执行设置组合成 `tools/maven.Config`。逐字段的优先级及相对路径规则见 [Maven 解析顺序](../guides/maven.md#解析顺序)。

```mermaid
flowchart TD
  A[读取 tavi 参数] --> B[Cobra 定位 mvn 叶子命令]
  B --> C[application 组合共享配置与 Maven 设置]
  C --> D[toolchain 解析 JDK 和 Maven]
  D --> E[Maven 适配器合并配置并校验]
  E --> F[构造 Java launcher 命令]
  F --> G{dry-run}
  G -->|是| H[process 渲染预览]
  G -->|否| I[process 执行并传递退出码]
```

### 编辑器与 MCP

`open` 从命令层进入编辑器适配器，解析目录和启动器后直接启动子进程。`mcp` 从自己的命令组进入客户端的连接提供者。连接复用、进程管理和 IPC 见 [MCP Client 技术设计](mcp-client-design.md)。

## 构建、发布与验证

### 构建产物

本机构建生成 `tavi.exe`（Windows）或 `tavi`（macOS/Linux）；跨平台构建和 CI 生成：

```text
tavi-windows-amd64.exe
tavi-windows-arm64.exe
tavi-linux-amd64
tavi-linux-arm64
tavi-darwin-amd64
tavi-darwin-arm64
```

安装路径、自定义目录和测试脚本见[安装指南](../guides/installation.md)。

### 发布流程

- 推送到 `main` 会运行 Release Please。首次发布候选版本为 `0.1.0`，后续版本根据已发布版本及提交推导。仓库须允许 GitHub Actions 创建 PR。[Release Please 工作流](../../.github/workflows/release-please.yml)
- 准备发布时，审查 Release Please 生成的发布 PR，核对版本和变更日志，并将手写的未发布说明归入对应版本。合并发布 PR 后，Release Please 创建标签和 GitHub Release，并直接调用二进制工作流。
- 二进制工作流检出发布标签，运行三平台测试、以 `CGO_ENABLED=0 -trimpath` 构建六平台静态归档（`tavi-<os>-<arch>.tar.gz` / `.zip`）、生成 `checksums.txt` 并上传到同一 Release。手动发布 GitHub Release 也会触发此工作流。需要补传资产时，可以手动运行 `release` 并填写已有 Release 的标签。[二进制发布工作流](../../.github/workflows/release.yml)

### 验证入口

本地通过[平台测试脚本](../guides/installation.md#单独构建和测试)运行测试，并执行 `go vet ./...`。[PR 测试工作流](../../.github/workflows/pr-test.yml) 在 Windows、Linux 和 macOS 上验证，另在 Linux 上运行 race 检测。

- 命令层测试覆盖命令树和多级帮助、Maven 参数透传、配置查询及中英文输出。
- 工具链与 Maven 测试覆盖配置查找、安装选择、启动参数和预览。
- 编辑器测试覆盖 Windows 启动器识别。MCP 黑盒与连接管理测试见 [MCP 测试组织](mcp-client-design.md#5-测试组织)。
