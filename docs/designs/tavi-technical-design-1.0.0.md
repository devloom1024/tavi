# Tavi 技术方案

## 1. 目标

Tavi 是供 agent 调用的命令行工具集，CLI 入口为 `tavi`。Maven 和编辑器分别使用独立适配器，MCP Client 使用独立协议执行路径。

## 2. 命令模型

```text
tavi toolchain <init|info|list>
tavi help [command...]
tavi mvn <Maven 参数...>
tavi --dry-run mvn <Maven 参数...>
tavi open <vscode|idea> [目录]
```

根入口用 Cobra 注册真实子命令：`mvn`、`mcp`、`open`、`toolchain`、`version`。命令列表和完整帮助路径由命令树生成，根层原 `init/info/list` 已收拢到 `toolchain`。`mvn` 是关闭参数解析的叶子，后续参数全部透传；根层 `--dry-run` 只在 `mvn` 前有效。`tavi help mvn` 查看包装器说明，`tavi mvn --help` 查看 Maven 帮助。

当前允许的工具入口：

```text
mvn
mcp
open
```

未知工具、`tavi clean ...` 和以冒号开头的旧命令都会返回错误。

## 3. 分层结构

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
  config/              # 标准路径、Maven 文件读取和旧字段模型
  i18n/                # 语言检测、内嵌词条与本地化错误
  toolchain/           # 共享配置、JDK 检测和 JDK/Maven 解析
  tools/maven/         # Maven 配置合并、校验和 launcher 构造
  tools/editor/        # 编辑器发现与启动
  mcpclient/           # MCP 配置、协议、私有 IPC 和后台连接池
  process/             # 子进程和退出码
  util/                # 路径等基础工具
```

### 3.1 `cmd`

根入口负责注册命令、绑定上下文和标准流、执行及错误格式化。`cmd/mcp.NewCommand` 和编辑器构造函数返回可挂载的命令，不独立执行另一棵根命令树，不再拼接帮助前缀。CLI 边界保留 MCP 的 typed error、JSON 诊断和退出码，包括在进入业务回调之前发生的解析失败。帮助只读取命令元数据。MCP 的具体设计见 [MCP Client 技术设计](mcp-client-design.md)。

每次构造命令树时选择不可变 Translator，并通过 context 传给动态文本渲染。`cmd/localization.go` 在展示层翻译命令元数据，统一生成本地化帮助标题和选项默认值。Cobra 模板函数只注册一次，不捕获某次执行的语言；`internal/i18n` 不依赖 Cobra，因此配置、工具链、MCP 协议层无需依赖 CLI 框架。

中英文词条经 go:embed 编入二进制，语言选择无需加载配置。Windows 在无环境覆盖时调用用户区域设置 API；POSIX 平台依靠 locale 环境变量。tavi 自有格式化错误保留消息模板和独立参数，在 CLI 边界渲染并保留原始错误链/退出码；第三方解析错误只匹配已知完整格式，不在任意输出或路径中做子串替换。MCP JSON 诊断、业务结果和外部进程输出不翻译。详细语言契约集中维护在 [显示语言](../tavi-usage-guide.md#25-显示语言)。

### 3.2 `config`

共享配置与子命令配置共用标准路径定位。工具链决定工具安装和版本；Maven 文件维护执行设置。

```text
项目：.tavi/configs/config.toolchain.toml + config.mvn.toml
用户：~/.tavi/configs/config.toolchain.toml + config.mvn.toml
环境变量：TAVI_*
```

`config` 维护标准路径和 Maven 输入模型，其中旧工具链字段只承担迁移输入。`toolchain` 拥有新共享文件的模型、严格解码、模板及读取逻辑。新旧文件切换按作用域处理，具体规则集中维护在 [迁移说明](../tavi-usage-guide.md#6-从旧版本迁移)。

`application.Environment` 为 Maven 组合独立查找的执行设置与共享工具链；通过兼容输入适配将共享版本/注册表交给 Maven resolver，避免改动 launcher 行为。`tools/maven.Config` 保存最终执行值及来源。`application.Runner` 负责执行或预览；MCP 使用自己的配置模型和 Connection Provider。

### 3.3 `toolchain`

该层负责共享文件选择、迁移回退、JDK/Maven 安装选择和来源追踪。`Loader.Load` 独立查找用户与项目工具链文件；只有对应作用域的新文件缺失时才调用旧 Maven 读取器。新文件存在时不混入旧字段，损坏或未知字段报错。`LoadGlobal` 可只读取用户注册表，供 list 使用。

JDK 检测继续读取 `.java-version`、`pom.xml` 和 `.mvn/jdk.config`。`Context.Java` 使用独立的 JDK resolver，并标识 detected 来源；`ResolveMaven` 统一维护版本优先于直接 home 的选择规则。它们可由其他 Java 子命令复用，不要求 Maven 设置或实际安装有效。当前不新增 java 执行入口。

### 3.4 `tools/maven`

该层负责：

- 使用共享的 JDK/Maven 解析规则并合并 Maven 专用配置；
- 校验 Java 可执行文件、Maven home、`m2.conf` 和 classworlds jar；
- 读取 `.mvn/jvm.config`；
- 构造目标 JDK 启动 Maven launcher 的参数；
- 注入 settings 和本地仓库参数。

### 3.5 `process`

只处理通用子进程运行、失败退出码和 `exec.Cmd` 预览。标准流由入口装配层绑定。该包不依赖 Maven。

### 3.6 `tools/editor`

启动前验证目录并转换为绝对路径。编辑器适配器按平台查找启动文件，用单个目录参数直接启动进程，启动后释放进程句柄。`open config` 在用户配置目录保存选中的启动器，通过文件锁保护写入并使用同目录临时文件替换配置。查找顺序见 [打开目录](../tavi-usage-guide.md#24-打开目录)。

Windows 的 IDEA 候选在执行文件检查后还会校验实际安装根目录的 product-info.json、Windows launcher 和描述中声明的 vmoptions。PATH 各目录独立检查，残留的首个同名启动器不会屏蔽后续有效安装。显式路径错误立即失败；自动候选跳过，保存的错误路径发出提示并回退。该布局检查不启动 IDE，也不保证全部运行依赖健康。

## 4. 配置解析

公共工具链结果：

```go
type Java struct {
    Home    string
    JavaCmd string
    Source  string
}
```

Maven 的运行配置位于适配器内部：

```go
type Config struct {
    JDKHome    string
    JavaCmd    string
    MavenHome  string
    Settings   string
    LocalRepo  string
    ProjectDir string
    // 另有各字段的来源记录
}
```

字段合并和 JDK 检测的现有行为保留，准确的逐字段优先级集中维护在 [使用说明](../tavi-usage-guide.md#4-解析顺序)，不使用统一的优先级表掩盖版本与路径的先后关系。

## 5. 执行流程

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

## 6. 发布产物

本机构建生成 `tavi.exe`（Windows）或 `tavi`（macOS/Linux）；跨平台构建和 CI 生成：

```text
tavi-windows-amd64.exe
tavi-windows-arm64.exe
tavi-linux-amd64
tavi-linux-arm64
tavi-darwin-amd64
tavi-darwin-arm64
```

安装脚本构建本机产物、创建目标目录并复制二进制文件。默认目录、覆盖方式和 `PATH` 提示见 [构建与安装](../tavi-usage-guide.md#5-构建与安装)。个人别名由 shell 管理，见 [命令名与别名](../tavi-usage-guide.md#1-命令名与别名)。

## 7. 验收标准

- `tavi mvn` 与原 Maven 执行结果一致；
- Maven 参数逐项透传，包括 `-D`、`--help` 和 `--`；
- `tavi --dry-run mvn` 只预览不执行；
- `tavi clean ...`、冒号命令和未注册工具均被拒绝；
- 工具链文件不承载 Maven settings 或仓库设置；Maven launcher 与执行设置逻辑不进入共享工具链层；
- 根和多级帮助无配置、提示输入、连接或启动副作用，MCP JSON 错误和退出码保持一致；
- 中英文词条 key 与格式占位符保持一致，常用提示和错误覆盖两种语言；独立调用不共享可变语言状态，切换 TAVI_LANG 不重建 MCP 连接；
- 新旧配置按作用域切换、坏文件不回退；toolchain info/list 在无需旧字段时不加载 Maven 文件；
- Windows、macOS 和 Linux 构建脚本输出统一的 `tavi` 产物。
