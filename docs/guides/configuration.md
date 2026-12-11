# 配置与诊断

## 配置文件

XDG 基础目录规范为配置、数据、缓存、持久状态和会话运行文件指定了不同的位置。Tavi 在 Windows、macOS 和 Linux 上使用这套目录约定。用户配置目录为 `$XDG_CONFIG_HOME/tavi`。变量未设置、为空或为相对路径时，使用 `~/.config/tavi`。Windows 的 `~` 对应 `%USERPROFILE%`。[XDG 基础目录规范](https://specifications.freedesktop.org/basedir/0.8/#basics)

| 配置 | 项目级路径 | 用户级路径 |
| --- | --- | --- |
| [JDK/Maven 工具链](maven.md#配置文件) | `.tavi/configs/config.toolchain.toml` | `$XDG_CONFIG_HOME/tavi/config.toolchain.toml` |
| [Maven 执行设置](maven.md#配置文件) | `.tavi/configs/config.mvn.toml` | `$XDG_CONFIG_HOME/tavi/config.mvn.toml` |
| [MCP Server](mcp.md#配置文件) | `.tavi/configs/config.mcp.json` | `$XDG_CONFIG_HOME/tavi/config.mcp.json` |
| SSH 连接和分组 | 仅用户级 | `$XDG_CONFIG_HOME/tavi/ssh/config.toml` |
| [编辑器启动器](editors.md#定位和保存启动器) | 仅用户级 | `$XDG_CONFIG_HOME/tavi/config.open.toml` |
| [全局日志](logging.md#日志配置文件) | 仅用户级 | `$XDG_CONFIG_HOME/tavi/config.log.toml` |

除 SSH 外，用户文件缺失时，按 `XDG_CONFIG_DIRS` 的顺序查找各目录的 `tavi/` 子目录，并使用找到的第一份文件。macOS 和 Linux 用冒号分隔目录，变量为空时默认为 `/etc/xdg`。Windows 用分号分隔目录，变量为空时跳过系统目录。无论平台都只采用绝对路径。工具链初始化和编辑器保存写入用户目录。

项目配置仍按各工具的项目查找规则定位。MCP 还可以显式选择配置文件。[Maven 配置查找](maven.md#配置文件) · [MCP 配置查找](mcp.md#配置文件)

默认 SSH 配置缺失时，`tavi ssh list` 和 `tavi ssh group list` 显示空列表。首次执行 `tavi ssh add` 或 `tavi ssh group add` 时写入配置文件。MCP 自动查找不到配置时，`tavi mcp` 返回空的 Server 列表。显式指定的配置文件缺失时，读取命令会报告其路径。

## 日志配置文件

日志配置使用 `$XDG_CONFIG_HOME/tavi/config.log.toml`，未设置时使用 `~/.config/tavi/config.log.toml`。文件缺失时使用内置默认值，不影响业务命令执行。

~~~bash
tavi logs config show
tavi logs config set level debug
tavi logs config set retention-days 7
~~~

日志内容通过根级命令查看：

~~~bash
tavi logs view
tavi logs follow
~~~

业务命令自己产生日志；`tavi logs` 只负责日志配置和查看。

## 查看配置

在项目或模块目录执行 `tavi config`，可以查看 Maven、MCP、编辑器和工具链选中的配置文件，并标记缺失的配置。某一项读取失败时，总览仍会显示其余项，并以非零状态退出。查询只读取本地信息，无需启动 Maven、编辑器或 MCP Server。

| 命令 | 显示内容 |
| --- | --- |
| `tavi config toolchain` | 所选 JDK 和 Maven 安装路径。按版本选择时，会分别显示版本与注册路径的来源。 |
| `tavi config mvn` | 工作目录、工具链、tavi 准备传入的 settings 路径和本地仓库，以及 `.mvn/jvm.config` 的位置与参数数量。 |
| `tavi config mcp [server]` | 所用配置文件、Server 名称和传输方式。指定 Server 可查看解析详情。见 [MCP 配置文件](mcp.md#配置文件)。 |
| `tavi config open [vscode\|idea]` | 已保存的启动器、保存路径是否可用，以及实际找到的启动器和来源。省略编辑器名时查看两种编辑器。 |

`tavi config mvn` 将未设置的 settings 和本地仓库标为“交由 Maven 解析”。`.mvn/maven.config` 一栏显示当前目录下的候选文件。要查看带临时参数的启动命令，使用 `tavi --dry-run mvn ...`。配置查询只显示 settings 路径和 JVM 参数数量。

`tavi config open` 用于查看；保存路径使用 `tavi open config <vscode|idea>`。

## 显示语言

帮助、选项说明、初始化提示、配置查询、工具链信息、worker 文本状态及 tavi 自身的常见错误支持简体中文 `zh-CN` 和英文 `en`。每次执行独立选择语言，按以下优先级选择。

`TAVI_LANG` → `LC_ALL` → `LC_MESSAGES` → `LANG` → Windows 用户区域设置 → 英文。

空值忽略。`zh`、`zh_CN.UTF-8`、`zh-Hans-CN` 等中文 locale 使用简体中文；英文 locale 使用英文。`C`、`POSIX` 和其他不支持的语言回退英文，不继续尝试低优先级设置。macOS/Linux 使用上述 locale 环境变量；未设置时使用英文。

```powershell
# PowerShell：仅改变当前终端及其后续进程的显示语言
$env:TAVI_LANG = 'zh-CN'
tavi help mcp request
$env:TAVI_LANG = 'en'
tavi toolchain info
Remove-Item Env:TAVI_LANG  # 恢复自动选择
```

```bash
TAVI_LANG=zh-CN tavi --help
TAVI_LANG=en tavi mcp status
```

语言只影响 tavi 拥有的展示文本。命令名、选项名、配置字段、路径、工具名称、JSON 输出和错误码不变；JSON 诊断保留原始消息，自动化应使用稳定的 code/exitCode。Maven、编辑器、MCP 工具结果与 Server 提供的 Schema、描述和 instructions 保持原样。底层系统或第三方库的错误详情可能仍使用其自身语言。

`TAVI_LANG` 不自动传给 MCP stdio Server，也不参与继承环境的连接指纹，因此用它切换界面语言可继续复用 worker。若在 Server 的 `env` 中显式配置它，或通过 `${TAVI_LANG}` 影响连接参数，则该显式配置仍会生效并参与身份计算。`LANG/LC_*` 可能改变 Server 行为，继续按原规则继承并参与连接指纹。
