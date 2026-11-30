# Tavi 使用说明

## 1. 命令名与别名

Tavi 是供 agent 调用的命令行工具集，正式命令为 `tavi`。调用时显式指定工具，脚本和 agent 使用完整命令名。

在 PowerShell 中为当前会话添加 `ta` 别名。

```powershell
Set-Alias -Name ta -Value tavi
ta --help
```

在 Bash 或 Zsh 中可以这样设置。

```bash
alias ta=tavi
ta --help
```

可以将别名写入相应的 shell 启动配置，以便在新会话中使用。

## 2. 命令

### 2.1 Maven

`tavi mvn` 后的参数会按原顺序传给 Maven：

```bash
tavi mvn clean install
tavi mvn -pl module -am test
tavi mvn -DskipTests package
tavi mvn --help
```

### 2.2 工具链管理与帮助

```bash
tavi toolchain init            # 在当前目录初始化 JDK/Maven 版本选择
tavi toolchain init --global   # 初始化用户级工具注册和默认版本
tavi toolchain info            # 显示工具链解析结果和来源
tavi toolchain list            # 列出用户级注册的 JDK 和 Maven
tavi version                   # 显示 tavi 版本
tavi help                      # 显示根帮助
tavi help mvn                  # 显示 tavi Maven 包装器说明
tavi help mcp call             # 显示多级命令帮助
tavi toolchain init --help      # 显示初始化选项，不读取配置或提示输入
```

`toolchain init` 只写入 `config.toolchain.toml`，不生成 Maven settings 或仓库配置。用户级初始化会询问版本和安装路径；两者须同时填写或同时留空。项目级只询问版本。已有同作用域工具链文件或正在使用的旧工具链字段时，初始化会在提示输入前拒绝覆盖，并报告文件路径。仅有 Maven settings/local_repo 的文件不会阻止独立初始化工具链。

原根层 `init/info/list` 已移到 `toolchain` 下，不再提供原命令。`toolchain info` 显示 JDK、Maven 安装位置、来源及配置文件；不校验安装完整性，不显示 Maven settings。只有需要旧字段回退时才读取 Maven 文件。`toolchain list` 只读取用户级注册表，不要求项目配置有效。

### 2.3 预览

```bash
tavi --dry-run mvn clean test
```

`--dry-run` 必须放在工具名前面。它只打印目标 Java 命令，不启动 Maven。

### 2.4 打开目录

`tavi open <vscode|idea> [目录]` 用已安装的编辑器打开目录。`code` 是 `vscode` 的别名。目录可以是绝对路径，也可以相对于当前工作目录。省略目录时打开当前工作目录。路径含空格时加引号。命令启动编辑器后返回，无需 JDK 或 Maven。

```powershell
tavi open vscode .
tavi open idea 'D:\projects\my app'
tavi open config idea --exe 'D:\apps\IDEA\bin\idea64.exe'
```

编辑器按以下顺序定位。

1. `--exe` 指定的可执行文件。Windows 使用 `.exe`，macOS 和 Linux 可使用可执行启动脚本。指定的文件无效时，命令会直接报错。
2. 用户配置 `~/.tavi/configs/config.open.toml` 中保存的绝对路径。路径失效时，命令会提示并继续查找。
3. 自动发现。依次检查 `PATH`、Windows 安装注册表以及常见安装目录。Windows 上，`code.cmd` 用于定位同一安装目录中的 `Code.exe`。常见目录包括 Windows 的 Program Files 和 `%LOCALAPPDATA%\Programs`、macOS 的 `~/Applications` 和 `/Applications`，以及 Linux 的系统命令目录、Snap、部分 `/opt` 安装和 JetBrains Toolbox 默认脚本目录。

`tavi open config <vscode|idea>` 保存自动发现的启动器。加上 `--exe` 可保存自定义安装，后续打开目录无需再次传入路径。Linux 手动解压的 IntelliJ IDEA 通常使用安装目录下的 `bin/idea.sh`，macOS 可指定应用包内的 `Contents/MacOS/idea`。普通启动只读取配置。要恢复自动发现，可删除配置文件中对应的 `vscode` 或 `idea` 字段。

Windows 的 IDEA 启动器会校验安装根目录的 `product-info.json`、Windows 启动文件及声明的 vmoptions 文件，避免把旧安装残留的单个 `idea64.exe` 当成可用安装。自动查找会跳过不完整候选；保存的路径失效或安装不完整时提示后继续查找；显式 `--exe` 无效时直接报错。该校验用于确认基本启动布局，不代替 IDE 自身的运行环境检查。

自定义盘符安装可从注册表发现；未注册的手动解压位置不保证自动找到，可固定完整可执行文件路径，例如：

```powershell
tavi open config idea --exe 'D:\Program Files\JetBrains\IntelliJ IDEA 2026.2.2\bin\idea64.exe'
tavi open idea .
```

如果 IDEA 提示 “Cannot detect a launch configuration” 或找不到 product descriptor，先确认报错中的可执行文件属于实际安装目录。不要单独复制或移动 `idea64.exe`；应保留整个 IDEA 目录结构，并重新保存正确的启动路径。

### 2.5 显示语言

帮助、选项说明、初始化提示、配置查询、工具链信息、worker 文本状态及 tavi 自身的常见错误支持简体中文 `zh-CN` 和英文 `en`。每次执行独立选择语言，优先级为：

`TAVI_LANG` → `LC_ALL` → `LC_MESSAGES` → `LANG` → Windows 用户区域设置 → 英文。

空值忽略。`zh`、`zh_CN.UTF-8`、`zh-Hans-CN` 等中文 locale 使用简体中文；英文 locale 使用英文。`C`、`POSIX` 和其他不支持的语言回退英文，不继续尝试低优先级设置。macOS/Linux 使用上述 locale 环境变量；未设置时使用英文。

```powershell
# PowerShell：仅改变当前终端及其后续进程的显示语言
$env:TAVI_LANG = 'zh-CN'
tavi help mcp call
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

## 3. 配置

### 3.1 文件位置

| 内容 | 项目级 | 用户级 |
| --- | --- | --- |
| 共享 JDK/Maven | `.tavi/configs/config.toolchain.toml` | `~/.tavi/configs/config.toolchain.toml` |
| Maven 执行设置 | `.tavi/configs/config.mvn.toml` | `~/.tavi/configs/config.mvn.toml` |

工具链和 Maven 文件分别查找。在 Git 仓库中，从当前目录向上查找最近的目标文件，到最近的 Git 根目录结束；没有 Git 时，到最近的 `.tavi/configs/` 所在目录停止。用户目录不作为项目配置目录。每类配置同时读取一份用户文件，按字段优先级解析。MCP 的独立加载顺序见 [MCP 配置查找](mcp-usage-guide.md#3-配置查找)。

### 3.2 项目配置

`.tavi/configs/config.toolchain.toml`：

```toml
jdk = "17"
maven = "3.9"
```

`jdk` 和 `maven` 是用户级注册表中的 key。安装路径主要在用户级注册，项目文件只选版本。

`.tavi/configs/config.mvn.toml`（可选）：

```toml
settings = "./maven/settings.xml"
local_repo = "./.m2/repository"
```

### 3.3 全局配置

`~/.tavi/configs/config.toolchain.toml`：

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

`~/.tavi/configs/config.mvn.toml`（可选）：

```toml
[defaults]
settings = "D:/users/demo/.m2/settings.xml"
local_repo = "D:/users/demo/.m2/repository"
```

共享工具链文件仅接受上面的工具链字段，未知字段会报错；`settings`、`local_repo` 放在 Maven 文件。工具链文件中的注册路径沿用现有解析方式，建议使用绝对路径。

### 3.4 环境变量

环境变量只对当前进程生效：

```bash
TAVI_JDK=21 tavi mvn clean test
TAVI_MAVEN=3.9 tavi mvn clean install
TAVI_MAVEN_HOME=/path/to/maven tavi mvn clean install
TAVI_SETTINGS=/path/to/settings.xml tavi mvn clean test
TAVI_LOCAL_REPO=/tmp/m2-repository tavi mvn clean test
```

JDK 也支持标准的 `JAVA_HOME`，Maven 也支持 `MAVEN_HOME` 和 `M2_HOME`。

### 3.5 查看配置

在项目或模块目录执行 `tavi config`，可以查看 Maven、MCP、编辑器和工具链选中的配置文件，包括缺失和旧路径回退的情况。某一项读取失败时，总览仍会显示其余项，并以非零状态退出。查询只读取本地信息，无需启动 Maven、编辑器或 MCP Server。

| 命令 | 显示内容 |
| --- | --- |
| `tavi config toolchain` | 所选 JDK 和 Maven 安装路径。按版本选择时，会分别显示版本与注册路径的来源。 |
| `tavi config mvn` | 工作目录、工具链、tavi 准备传入的 settings 路径和本地仓库，以及 `.mvn/jvm.config` 的位置与参数数量。 |
| `tavi config mcp [server]` | 所用配置文件、Server 名称和传输方式。指定 Server 可查看解析详情。见 [MCP 配置查找](mcp-usage-guide.md#3-配置查找)。 |
| `tavi config open [vscode\|idea]` | 已保存的启动器、保存路径是否可用，以及实际找到的启动器和来源。省略编辑器名时查看两种编辑器。 |

`tavi config mvn` 将未设置的 settings 和本地仓库标为“交由 Maven 解析”。`.mvn/maven.config` 一栏显示当前目录下的候选文件。要查看带临时参数的启动命令，使用 `tavi --dry-run mvn ...`。配置查询只显示 settings 路径和 JVM 参数数量。

`tavi config open` 用于查看；保存路径使用 `tavi open config <vscode|idea>`。

## 4. 解析顺序

保持原实现的逐字段优先级（从高到低）：

| 字段 | 选择顺序 |
| --- | --- |
| JDK | `TAVI_JDK` → 项目 `jdk` → 项目自动检测 → 全局 `defaults.jdk` → `JAVA_HOME` |
| Maven home | `TAVI_MAVEN` 对应注册路径 → 项目 `maven` 对应注册路径 → `TAVI_MAVEN_HOME` → 工具链用户文件的 `defaults.maven` 对应注册路径 → 旧配置回退的 `defaults.maven_home` → `MAVEN_HOME` → `M2_HOME` |
| settings | `TAVI_SETTINGS` → 项目 `settings` → 全局 `defaults.settings` |
| 本地仓库 | `TAVI_LOCAL_REPO` → 项目 `local_repo` → 全局 `defaults.local_repo` |

自动检测依次读取 `.java-version`、`pom.xml` 中的编译版本属性、`.mvn/jdk.config`。检测结果按项目值处理，因此优先于全局默认 JDK；这是延续的现有行为。显式或检测得到的 JDK/Maven key 未注册时会报错，不继续回退。

新项目配置中的 `settings` 和 `local_repo` 相对路径以配置所属的项目或模块目录为基准。旧项目配置、用户配置和环境变量中的对应相对路径以调用目录为基准。JDK 自动检测和 Maven 执行也使用调用目录。

`tavi toolchain info` 显示工具链位置、来源和文件路径，自动检测 JDK 标为 `detected`。配置明细与诊断入口见 [查看配置](#35-查看配置)。

## 5. 构建与安装

```bash
# Windows
.\run.bat build
.\run.bat test
.\run.bat install

# macOS / Linux
bash ./run.sh build
bash ./run.sh test
bash ./run.sh install
```

构建需要 Go 1.25 或更高版本；执行 Maven 需要已安装的 JDK 和 Maven。

`install` 会先构建，再创建目标目录并复制可执行文件。Windows 默认目录为 `%LOCALAPPDATA%\Tavi\bin`，macOS 和 Linux 默认为 `~/.local/bin`。可以在环境变量中设置 `INSTALL_DIR`，或复制 `.env.example` 为 `.env` 后设置该值。`.env` 中的 `INSTALL_DIR` 优先于环境变量，相对路径以仓库根目录为基准。

安装脚本会显示可执行文件路径。如果当前 `PATH` 解析到的版本与刚安装的文件不同，脚本会提示如何设置 `PATH`。添加目录后运行 `tavi --help` 验证。跨平台发布脚本会生成 `tavi-*` 二进制文件。

## 6. 从旧版本迁移

### 从 jtools 升级

构建并安装 Tavi 后，将脚本、agent 配置和终端别名中的 `jtools` 改成 `tavi`。把用户目录和项目目录中的 `.jtools/` 配置文件复制到对应的 `.tavi/` 目录。若项目使用旧的 `.jtools.toml`，将它复制为 `.tavi.toml`。把已设置的 `JTOOLS_*` 改为 `TAVI_*`，然后运行 `tavi config` 核对读取位置。

### 迁移旧版工具链配置

迁移按项目、用户两个作用域独立进行。某作用域没有 `config.toolchain.toml` 时，工具链继续读取该作用域原 Maven 文件中的字段；新工具链文件存在后，该作用域仅使用新文件，不混入旧工具链字段。空的新文件也会屏蔽旧字段；JDK 检测、另一作用域和环境回退仍按第 4 节执行。新文件损坏或含未知字段直接报错。

Maven 文件仍优先采用标准 `config.mvn.toml`；项目标准文件未找到时读取调用目录 `.tavi.toml`，用户标准文件缺失时读取 `~/.tavi/config.toml`。选中的文件损坏不会回退。工具链通过旧字段回退时也遵循此文件选择规则。

手动迁移时保留原件，按以下内容拆分，参考第 3 节示例：

| 旧 Maven 字段 | 新位置 |
| --- | --- |
| 项目 `jdk`、`maven` | 项目 `config.toolchain.toml` 同名字段 |
| 用户 `[jdks]`、`[mavens]`、`defaults.jdk` | 用户 `config.toolchain.toml` 同名字段 |
| 用户 `defaults.maven_home` | 在新 `[mavens]` 中注册该路径，并用 `defaults.maven` 选择相应 key |
| 项目 `settings/local_repo`、用户 `defaults.settings/local_repo` | 留在对应作用域的 `config.mvn.toml` |

`toolchain init` 保护已有工具链选择，不自动迁移或删除文件。若仅有旧位置配置，先按上表拆分，不要直接把整份旧文件复制成工具链文件。

脚本中的旧根命令 `jtools init/info/list` 和旧冒号命令改用 `tavi toolchain init/info/list`。预览使用 `tavi --dry-run mvn ...`。来自原始 jmvn 的 `.jmvn.toml`、`~/.jmvn/config.toml` 需要手动迁移，环境变量从 `JMVN_*` 改为 `TAVI_*`。

## 7. 工作原理

命令通过同一棵 Cobra 命令树解析并生成帮助。共享工具链模块负责配置读取、JDK 检测及 JDK/Maven 选择；Maven 适配器再组合专用设置、构造 Java launcher，由 `internal/process` 执行或预览。`mvn` 是关闭参数解析的叶子命令，`mvn --help` 仍交给 Maven。MCP 和编辑器正常操作不加载工具链；本版未新增 `java` 执行命令。
