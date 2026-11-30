# Maven 与工具链

使用 Maven 前先安装 JDK 和 Maven。Tavi 可以按项目选版本，并用选中的 JDK 直接启动 Maven。

## 注册与选择工具链

```bash
tavi toolchain init            # 在当前目录初始化 JDK/Maven 版本选择
tavi toolchain init --global   # 初始化用户级工具注册和默认版本
tavi toolchain info            # 显示工具链解析结果和来源
tavi toolchain list            # 列出用户级注册的 JDK 和 Maven
```

`toolchain init` 只写入 `config.toolchain.toml`。用户级初始化会询问版本和安装路径，两项须同时填写或同时留空。项目级只询问版本。该作用域已有工具链文件或正在使用旧工具链字段时，初始化会在提示输入前报告文件路径并退出。仅有 Maven 执行设置时，仍可单独初始化工具链。

`toolchain info` 显示 JDK、Maven 安装位置、来源及配置文件，仅在回退到旧字段时读取 Maven 文件。`toolchain list` 只读取用户级注册表。用 `tavi --dry-run mvn clean test` 校验安装并预览启动命令，用 `tavi config mvn` 查看 Maven settings。

## 运行与预览

`tavi mvn` 按原顺序向 Maven 传递参数。

```bash
tavi mvn clean install
tavi mvn -pl module -am test
tavi mvn -DskipTests package
tavi mvn --help
```

用 `tavi help mvn` 查看 Tavi 的包装器说明。`tavi mvn --help` 将 `--help` 交给 Maven。

```bash
tavi --dry-run mvn clean test
```

`--dry-run` 必须放在工具名前面。它只打印目标 Java 命令，不启动 Maven。

## 配置文件

工具链和 Maven 文件分别查找。在 Git 仓库中，从当前目录向上查找最近的目标文件，到最近的 Git 根目录结束；没有 Git 时，到最近的 `.tavi/configs/` 所在目录停止。用户目录不作为项目配置目录。每类配置同时读取一份用户文件，按字段优先级解析。

标准配置路径见[配置总览](configuration.md#配置文件)。旧文件和字段的兼容规则见[迁移工具链与 Maven 配置](migration.md#迁移工具链与-maven-配置)。

### 项目级配置

`.tavi/configs/config.toolchain.toml`

```toml
jdk = "17"
maven = "3.9"
```

`jdk` 和 `maven` 是用户级注册表中的 key。安装路径主要在用户级注册，项目文件只选版本。

`.tavi/configs/config.mvn.toml`（可选）

```toml
settings = "./maven/settings.xml"
local_repo = "./.m2/repository"
```

### 用户级配置

`~/.tavi/configs/config.toolchain.toml`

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

`~/.tavi/configs/config.mvn.toml`（可选）

```toml
[defaults]
settings = "D:/users/demo/.m2/settings.xml"
local_repo = "D:/users/demo/.m2/repository"
```

共享工具链文件仅接受上面的工具链字段，未知字段会报错。`settings` 和 `local_repo` 放在 Maven 文件。工具链文件中的注册路径沿用现有解析方式，建议使用绝对路径。

## 环境变量

在 Bash 和 Zsh 中，可以给单次调用传入环境变量。

```bash
TAVI_JDK=21 tavi mvn clean test
TAVI_MAVEN=3.9 tavi mvn clean install
TAVI_MAVEN_HOME=/path/to/maven tavi mvn clean install
TAVI_SETTINGS=/path/to/settings.xml tavi mvn clean test
TAVI_LOCAL_REPO=/tmp/m2-repository tavi mvn clean test
```

`TAVI_JDK` 与 `TAVI_MAVEN` 使用已注册的版本。`TAVI_MAVEN_HOME` 是否生效取决于下节的解析顺序。JDK 也支持 `JAVA_HOME`，Maven 也支持 `MAVEN_HOME` 和 `M2_HOME`。

## 解析顺序

各字段按下表从左到右解析。

| 字段 | 选择顺序 |
| --- | --- |
| JDK | `TAVI_JDK` → 项目 `jdk` → 项目自动检测 → 全局 `defaults.jdk` → `JAVA_HOME` |
| Maven home | `TAVI_MAVEN` 对应注册路径 → 项目 `maven` 对应注册路径 → `TAVI_MAVEN_HOME` → 工具链用户文件的 `defaults.maven` 对应注册路径 → 旧配置回退的 `defaults.maven_home` → `MAVEN_HOME` → `M2_HOME` |
| settings | `TAVI_SETTINGS` → 项目 `settings` → 全局 `defaults.settings` |
| 本地仓库 | `TAVI_LOCAL_REPO` → 项目 `local_repo` → 全局 `defaults.local_repo` |

自动检测依次读取 `.java-version`、`pom.xml` 中的编译版本属性、`.mvn/jdk.config`。检测结果按项目值处理，因此优先于全局默认 JDK。显式或检测得到的 JDK/Maven key 未注册时会报错，不继续回退。

新项目配置中的 `settings` 和 `local_repo` 相对路径以配置所属的项目或模块目录为基准。旧项目配置、用户配置和环境变量中的对应相对路径以调用目录为基准。JDK 自动检测和 Maven 执行也使用调用目录。

`tavi toolchain info` 显示工具链位置、来源和文件路径，自动检测 JDK 标为 `detected`。配置明细与诊断入口见 [查看配置](configuration.md#查看配置)。
