# Tavi

Tavi（读作「塔维」）是供 agent 调用的命令行工具集。它可以发现和调用 MCP 工具、按项目选择 Maven 工具链，以及用 VS Code 或 IntelliJ IDEA 打开目录。

## 安装

在仓库目录执行安装命令。安装会使用 Go 1.25 或更高版本构建 Tavi，并自动创建目标目录。

在 Windows 上运行。

```bat
.\run.bat install
```

在 macOS 或 Linux 上运行。

```bash
bash ./run.sh install
```

Windows 默认安装到 `%LOCALAPPDATA%\Tavi\bin`，macOS 和 Linux 默认安装到 `~/.local/bin`。如果终端还无法通过 `PATH` 找到刚安装的版本，按脚本提示添加目录，再运行 `tavi --help` 确认。自定义目录、单独构建和测试命令见 [构建与安装](docs/tavi-usage-guide.md#5-构建与安装)。

脚本和 agent 使用正式命令 `tavi`，个人终端可以配置 [`ta` 别名](docs/tavi-usage-guide.md#1-命令名与别名)。

首次使用 Maven 时，需提前安装 JDK 和 Maven。运行 `tavi toolchain init --global` 注册它们，再在项目中运行 `tavi toolchain init` 选择版本，最后用 `tavi --dry-run mvn clean test` 检查解析结果。已有配置的用户先阅读 [迁移说明](docs/tavi-usage-guide.md#6-从旧版本迁移)。

也可以直接运行构建产物，Windows 路径为 `.\bin\tavi.exe`，macOS 和 Linux 路径为 `./bin/tavi`。

## 当前用法

```bash
# 执行 Maven，参数原样透传
tavi mvn clean install
tavi mvn -pl service -am -DskipTests package

# 预览最终 Java 命令，不执行
tavi --dry-run mvn clean test

# 管理配置和查看解析结果
tavi config                   # 查看各命令的配置文件
tavi config mvn               # 查看 Maven 启动配置与来源
tavi toolchain init
tavi toolchain init --global
tavi toolchain info
tavi toolchain list
tavi version
tavi help mcp
```

`tavi` 必须显式指定工具。当前工具入口为 `mvn`、`mcp` 和 `open`。直接执行 `tavi clean install` 会被拒绝。

排查配置时，在项目或模块目录运行 `tavi config`。各命令的详情入口见 [查看配置](docs/tavi-usage-guide.md#35-查看配置)。

帮助和面向人的提示支持简体中文与英文，默认按系统语言环境选择。可用 `TAVI_LANG=zh-CN` 或 `TAVI_LANG=en` 覆盖；PowerShell 示例：

```powershell
$env:TAVI_LANG = 'zh-CN'
tavi --help
```

命令名和 JSON 输出不随显示语言切换，Maven、编辑器和 MCP Server 的输出不翻译。完整优先级及作用范围见 [显示语言](docs/tavi-usage-guide.md#25-显示语言)。

## 打开目录

安装 VS Code 或 IntelliJ IDEA 后，可以运行：

```bash
tavi open vscode .
tavi open idea "./my project"
```

省略目录时打开当前目录。`tavi` 会自动查找已安装的编辑器。自定义安装路径可用 `tavi open config <vscode|idea> --exe <路径>` 保存一次。完整用法见 [打开目录](docs/tavi-usage-guide.md#24-打开目录)。

## MCP Client

在项目的 `.tavi/configs/config.mcp.json` 或用户级的 `~/.tavi/configs/config.mcp.json` 配置已有 Server 后，可以运行以下命令。

```bash
tavi mcp info
tavi mcp info <server> <tool>
tavi mcp call <server> <tool> --args-file request.json
tavi mcp status
tavi mcp status --all-projects
tavi mcp start <server>
tavi mcp restart <server>
tavi mcp stop
```

支持本地 stdio 与远程 Streamable HTTP。默认按项目隔离并复用连接，空闲 60 秒回收；支持按实例 ID 查询、停止，以及等待在途请求完成后重启。MCP 不需要 Maven/JDK。配置查找、认证、输入输出和连接管理细节见 [MCP Client 使用说明](docs/mcp-usage-guide.md)。

## 工具链与 Maven 配置

用户配置放在 `~/.tavi/configs/`，项目配置放在 `<project>/.tavi/configs/`。`config.toolchain.toml` 维护共享的 JDK/Maven 注册和版本选择，`config.mvn.toml` 只维护 Maven settings、本地仓库等执行设置。MCP 和编辑器分别使用 `config.mcp.json`、`config.open.toml`。

JDK 按环境覆盖、项目显式值、项目检测、全局默认值、`JAVA_HOME` 选择；Maven 版本选择优先于直接目录。各字段的完整优先级见 [配置解析顺序](docs/tavi-usage-guide.md#4-解析顺序)。

用户级 `config.toolchain.toml` 示例：

```toml
[defaults]
jdk = "17"
maven = "3.9"

[jdks]
"11" = "D:/jdks/jdk-11"
"17" = "D:/jdks/jdk-17"

[mavens]
"3.9" = "D:/mavens/apache-maven-3.9.6"
```

项目级 `config.toolchain.toml` 示例：

```toml
jdk = "17"
maven = "3.9"
```

需要 Maven 专用设置时，创建项目级 `config.mvn.toml`：

```toml
settings = "./maven/settings.xml"
local_repo = "./.m2/repository"
```

一次性覆盖配置：

```bash
TAVI_JDK=21 tavi mvn clean test
TAVI_SETTINGS=/path/to/settings.xml tavi mvn clean test
TAVI_MAVEN_HOME=/path/to/maven tavi mvn clean install
```

JDK 自动检测顺序为 `.java-version`、`pom.xml` 和 `.mvn/jdk.config`。项目配置中的相对路径以所属项目或模块为基准。

## 架构

```text
cmd/                    # tavi 入口、参数边界和管理命令
internal/application/   # 共享环境加载、工具注册和执行流程
internal/config/        # 标准路径、Maven 文件读取和迁移输入
internal/i18n/          # 语言检测、内嵌中英文词条和诊断渲染
internal/toolchain/     # 共享工具链配置、JDK 检测和 JDK/Maven 解析
internal/tools/maven/   # Maven 配置合并、校验和 launcher 构造
internal/tools/editor/  # 编辑器定位和目录打开
internal/process/       # 通用子进程执行和退出码
internal/mcpclient/     # MCP 协议、配置、私有 IPC 和后台连接池
```

Maven 仍然通过目标 JDK 直接启动 Maven launcher，不调用 `mvn` 脚本。`tavi mvn` 后的参数逐项传递给 Maven。

更详细的行为说明见 [Tavi 使用说明](docs/tavi-usage-guide.md)，架构说明见 [Tavi 技术方案](docs/designs/tavi-technical-design-1.0.0.md)。
