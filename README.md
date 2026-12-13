# Tavi

Tavi（读作「塔维」）是供 agent 和终端用户使用的命令行工具集。它可以按项目选择 Maven 工具链、发现、调用和发布 MCP 工具，以及用 VS Code 或 IntelliJ IDEA 打开目录。

## 安装并验证

从源码安装需要 Go 1.25 或更高版本。在仓库根目录运行对应的命令。

Windows

```powershell
.\run.bat install
```

macOS 和 Linux

```bash
bash ./run.sh install
```

各平台默认安装到用户主目录的 `.local/bin`。按脚本提示将安装目录加入 `PATH`，再运行 `tavi --help` 确认能够看到命令列表。自定义目录和 `PATH` 排查见[安装指南](docs/guides/installation.md)。

## 快速开始

### 运行 Java 程序

```text
tavi run java Hello.java -- --name Alice
tavi run java --list
tavi run java --target api
tavi run cmd --target frontend-dev
```

`tavi run java` 可运行配置目标或自动发现的 Java 入口。`tavi run cmd` 可运行前端开发服务器等项目命令。团队可在仓库根目录共享这两类目标。[项目运行指南](docs/guides/java.md)

### 运行 Maven

提前安装 JDK 和 Maven。首次使用时先注册安装路径，再到 Maven 项目目录选择版本。

```text
tavi toolchain init --global
tavi toolchain init
tavi --dry-run mvn clean test
tavi mvn clean test
```

预览会打印实际使用的 Java 启动命令。已有工具链配置或需要临时覆盖参数时，参阅 [Maven 指南](docs/guides/maven.md)。

### 调用 MCP 工具

配置已有 Server 后，先查看可用工具，再用实际工具名和方法参数发起调用。示例中的 Server 名为 `local`。配置示例见 [MCP 快速接入](docs/guides/mcp.md#快速接入)。

```text
tavi mcp info local
tavi mcp request local tools/call '{"name":"tool_name","arguments":{}}'
```

Tavi 也可以启动 stdio 或 Streamable HTTP 服务，发布技能和 Gateway 工具。[MCP 服务与技能指南](docs/guides/mcp-skills.md)

### 打开项目目录

安装 VS Code 后运行以下命令，即可打开当前目录。IntelliJ IDEA 的用法和自定义启动路径见[编辑器指南](docs/guides/editors.md)。

```text
tavi open vscode .
```

## 配置排查与文档

- 用 `tavi config` 查看当前目录实际选中的配置及来源。[配置与诊断](docs/guides/configuration.md)
- 从 jmvn 或 jtools 升级时，按新路径配置 Tavi。[迁移指南](docs/guides/migration.md)
- 按任务查阅 [Tavi 使用指南](docs/guides/index.md)。维护者参阅 [Tavi 技术方案](docs/designs/tavi-technical-design.md)。
