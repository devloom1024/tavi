# 运行 Java 程序与项目命令

```text
tavi run java Hello.java -- --name Alice
tavi run java
tavi run java ./example --list
tavi run java --target api
tavi run java --module apps/api --class com.example.api.ApiApplication
tavi run java --dry-run
```

直接传入 `.java` 文件时，Tavi 使用 JDK 的源码启动模式。指定目录或省略路径时，Tavi 先读取项目启动配置。默认目标或唯一配置目标可直接运行。没有配置目标时，Tavi 查找入口并运行唯一的候选。存在多个候选时会显示可复制的选择命令。`--list` 同时显示已配置和自动发现的目标，并标出默认目标。

源码模式和入口发现使用 JDK 11 或更高版本。Tavi 按[共享 JDK 工具链的顺序](maven.md#解析顺序)选择 Java，也可使用 `PATH` 上的 Java。Maven 项目运行使用现有的 Maven 工具链、settings 和本地仓库配置。

## 共享启动配置

将 `.tavi/configs/config.run.toml` 放在仓库根目录。从该目录运行以下示例的默认目标时，Tavi 在 `backend/` 构建并运行 Java 程序，在 `frontend/` 执行 `pnpm dev`。

```toml
[defaults]
java = "api"
cmd = "frontend-dev"

[java]
type = "maven"

[java.targets.api]
project_dir = "backend"
module = "."
main = "com.example.api.ApiApplication"
jvm_args = ["-Xmx512m"]

[cmd.targets.frontend-dev]
command = "pnpm"
args = ["dev"]
workdir = "frontend"
```

### Java 目标

| 字段 | 含义 |
| --- | --- |
| `java.type` | `maven` 或 `source`。省略时，有 `project_dir` 或配置根目录有 `pom.xml` 即选用 Maven。 |
| `defaults.java` | `java.targets` 中默认启动目标的名称。 |
| `project_dir` | Maven 项目目录，相对于运行配置根目录，默认为 `.`。该目录须有 `pom.xml`。 |
| `module` | 相对于 `project_dir` 的 Maven 模块路径。根模块使用 `.`，也可省略。 |
| `main` | Maven 主类的完整类名。 |
| `file` | 源码目标的 `.java` 文件路径，用于 `type = "source"`。相对路径以运行配置根目录为基准。 |
| `args` | 默认程序参数。命令行的 `--` 及其后参数替换该列表。 |
| `jvm_args` | 启动 JVM 时传入的选项。 |
| `workdir` | Java 进程的工作目录，相对路径以运行配置根目录为基准。Maven 目标默认使用 `project_dir`，已配置的源码目标默认使用运行配置根目录。直接传入和自动发现的源码文件使用文件所在目录。 |
| `shorten` | 可选的命令行缩短策略：`auto`（默认）、`none`、`argfile` 或 `manifest`（仅 Maven 目标）。默认超长时自动启用：JDK 9+ 且路径为纯 ASCII 时优先 `@argfile`，JDK 8 或 Windows 含非 ASCII 路径时回退为 `JAR manifest`。 |

同一个 Maven 模块可以配置多个启动目标。`--module` 接受相对于运行配置根目录的模块路径，例如 `--module backend`。现有的顶层 `type`、`default` 和 `[targets.*]` Java 配置可继续使用，也可与 `[cmd.targets.*]` 共存。

### 通用命令目标

```text
tavi run cmd
tavi run cmd --list
tavi run cmd --target frontend-dev --dry-run
tavi run cmd --target frontend-dev -- --host 127.0.0.1
tavi run cmd -- pnpm --version
```

`defaults.cmd` 选择默认命令目标。只有一个目标时可省略默认设置。有多个目标时可用 `--target` 选择。显式选择目标后，`--` 后的参数追加到 `args`。直接使用 `tavi run cmd --` 时，后续第一个参数是可执行文件，进程在调用目录运行。

| 字段 | 含义 |
| --- | --- |
| `command` | PATH 中的可执行文件名、绝对路径或相对于目标工作目录的路径。 |
| `args` | 按顺序传给进程的参数。 |
| `workdir` | 相对于运行配置根目录的工作目录，默认为 `.`。 |
| `env` | 启动时覆盖或追加的环境变量，如 `env = { NODE_ENV = "development" }`。 |

命令在前台运行，使用当前终端的输入输出，并传递退出码。`--dry-run` 显示工作目录和参数。参数按列表传递。Windows 通过 `cmd.exe` 启动 `.cmd` 和 `.bat`，这些脚本的参数不能含双引号、百分号或换行。

## 自动发现和执行

- 源码目录递归查找可直接启动的 Java 文件，跳过隐藏目录和常见构建输出目录。每个文件按 JDK 源码启动规则检查第一个类。
- Maven 项目沿 POM 中声明的模块扫描生产源码，默认读取 `src/main/java`，也识别模块 POM 中直接声明的源码目录。由构建插件添加的源码目录或在 profile 中声明的入口可以配置为显式启动目标。
- Maven 构建目标模块和它依赖的 reactor 模块，并将运行时依赖 classpath 直接写入临时文件。Tavi 另行启动 Java 进程，在命令行超长时按 JDK 版本与路径编码自动缩短参数（`@argfile` 或 `JAR manifest`），保留程序的输入、输出和退出码。Maven 构建日志写到标准错误流。
- `--dry-run` 打印计划使用的命令。Maven 运行时 classpath 在实际构建时解析。

## 进程管理（前台与后台）

前台直接运行的 `tavi run java` 与 `tavi run cmd` 在运行期间同样会显示在 `tavi run ps` 中（`Mode` 为 `fg`），支持从其他终端执行 `tavi run stop` / `tavi run kill` 终止，退出后自动清理记录且保持原生终端交互体验。

对开发服务器和后端服务，可以在 `tavi run java` 或 `tavi run cmd` 后加上 `-d`（`--detach`）以后台受管模式（`Mode` 为 `bg`）启动，并使用统一子命令查看状态、日志与启停：

```text
tavi run java --target api -d
tavi run java --target api -d --wait
tavi run cmd --target frontend-dev -d --replace
tavi run ps
tavi run logs api -f
tavi run restart api --wait
tavi run stop api
tavi run stop --all
tavi run prune
```

- **同项目同名互斥**：同一项目下默认不允许重复启动同名活跃实例，需显式使用 `--replace` 或 `tavi run restart`。
- **Maven 目标异步构建**：`tavi run java -d` 校验配置后立即返回（状态为 `building`），由后台 Supervisor 执行 Maven 编译与运行；需要等待构建完成并进入 `running` 时可加 `--wait`（默认 30s，支持如 `--wait=60s`）。
- **合并日志与滚动**：后台实例的 `stdout` 和 `stderr` 合并写入受管日志文件，单文件达到 10MB 自动滚动保留 1 份备份；`tavi run logs <instance> -f` 在进程退出后会自动结束。
- **结构化输出**：后台启动与 `ps`、`logs`、`stop`、`kill`、`restart`、`prune` 均支持 `--json`，便于 Agent 与脚本调用。
- **按 ID 操作**。在任意目录都可以用完整 ID 或唯一的 8 位短 ID 执行 `logs`、`stop`、`kill` 和 `restart`。例如，从父目录启动子项目后，可直接执行启动提示中的 `tavi run logs <短 ID> -f`。短 ID 冲突时，命令会列出完整 ID 和项目路径，请改用完整 ID。
- **按名称或其他 ID 前缀操作**。默认只查当前项目。若只有其他项目匹配，命令会提示如何跨项目查找。`logs` 和 `restart` 可加 `--all`，`stop` 和 `kill` 可加 `--global`。用 `tavi run ps --all --status all` 可查看所有项目的活跃实例和保留的退出记录。
- **列表与批量操作**。`ps`、`prune`、`stop --all` 和 `kill --all` 默认只作用于当前项目。跨项目列出或清理记录时给 `ps` 或 `prune` 加 `--all`，跨项目批量停止时给 `stop --all` 或 `kill --all` 加 `--global`。
