# 运行 Java 程序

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

在项目根目录创建 `.tavi/configs/config.run.toml` 并提交到仓库。例如：

```toml
type = "maven"
default = "api"

[targets.api]
module = "apps/api"
main = "com.example.api.ApiApplication"
args = ["--port", "8080"]
jvm_args = ["-Xmx512m"]

[targets.worker]
module = "apps/worker"
main = "com.example.worker.WorkerApplication"
```

| 字段 | 含义 |
| --- | --- |
| `type` | `maven` 或 `source`。省略时按配置所在项目根目录是否包含 `pom.xml` 推断。 |
| `default` | `targets` 中默认启动目标的名称。 |
| `module` | Maven 模块相对于项目根目录的路径。根项目使用 `.`，也可省略。 |
| `main` | Maven 主类的完整类名。 |
| `file` | 源码目标的 `.java` 文件路径，用于 `type = "source"`。相对路径以项目根目录为基准。 |
| `args` | 默认程序参数。命令行的 `--` 及其后参数替换该列表。 |
| `jvm_args` | 启动 JVM 时传入的选项。 |
| `workdir` | 已配置目标的程序工作目录，默认为项目根目录。直接传入和自动发现的源码文件使用文件所在目录。 |

同一个 Maven 模块可以配置多个启动目标。只有已配置的目标或发现了入口的模块才会出现在可启动列表。

## 自动发现和执行

- 源码目录递归查找可直接启动的 Java 文件，跳过隐藏目录和常见构建输出目录。每个文件按 JDK 源码启动规则检查第一个类。
- Maven 项目沿 POM 中声明的模块扫描生产源码，默认读取 `src/main/java`，也识别模块 POM 中直接声明的源码目录。由构建插件添加的源码目录或在 profile 中声明的入口可以配置为显式启动目标。
- Maven 构建目标模块和它依赖的 reactor 模块，并计算运行时 classpath。Tavi 另行启动 Java 进程，保留程序的输入、输出和退出码。Maven 构建日志写到标准错误流。
- `--dry-run` 打印计划使用的命令。Maven 运行时 classpath 在实际构建时解析。
