# 从旧版迁移

先按[安装指南](installation.md)安装 Tavi。迁移时保留旧配置原件，按项目级和用户级分别处理。

## 更新命令和环境变量

| 旧用法 | Tavi 用法 |
| --- | --- |
| `jmvn <Maven 参数>`、`jmvn run <Maven 参数>` 或 `jtools mvn <Maven 参数>` | `tavi mvn <Maven 参数>` |
| `jmvn :init`、`:info`、`:list` 或 `jtools init`、`info`、`list` | `tavi toolchain init`、`tavi toolchain info`、`tavi toolchain list` |
| `jmvn :dry-run <Maven 参数>` 或 `jtools --dry-run mvn <Maven 参数>` | `tavi --dry-run mvn <Maven 参数>` |
| `jmvn :version` 或 `jtools version` | `tavi version` |
| `jtools mcp …` 或 `jtools open …` | `tavi mcp …` 或 `tavi open …` |

更新脚本、agent 配置和终端别名。把仍在使用的 `JMVN_*` 或 `JTOOLS_*` 环境变量改为对应的 `TAVI_*`，例如 `JMVN_JDK` 改为 `TAVI_JDK`，`JTOOLS_LANG` 改为 `TAVI_LANG`。旧版冒号预览命令改成上表的 `--dry-run` 写法。

## 迁移配置文件

- **从 jtools 升级**　将项目和用户目录中的 `.jtools/` 配置文件复制到对应的 `.tavi/` 下。项目如果使用 `.jtools.toml`，可复制为 `.tavi.toml` 作为过渡输入。用户目录中的 `.jtools/config.toml` 对应 `~/.tavi/config.toml`。
- **从 jmvn 升级**　手动迁移项目的 `.jmvn.toml` 和用户的 `~/.jmvn/config.toml`。按下一节的字段表，将工具链选择和 Maven 执行设置写到各自的文件。
- **MCP Server**　旧 `mcp_servers.json` 的新位置和 `cwd` 调整方式见[迁移旧版 MCP 配置](mcp.md#迁移旧版-mcp-配置)。
- **编辑器**　复制旧启动器配置后，用 `tavi config open` 核对路径。若安装位置已经变更，按[编辑器指南](editors.md#定位和保存启动器)重新保存。

## 迁移工具链与 Maven 配置

某个作用域没有 `config.toolchain.toml` 时，工具链会读取该作用域原 Maven 文件中的工具链字段。该作用域有了新工具链文件后，旧字段停止生效，空的新文件也遵循这个规则。JDK 自动检测、另一作用域及环境变量仍按[解析顺序](maven.md#解析顺序)处理。新工具链文件损坏或包含未知字段时会报错。

Maven 优先读取该作用域标准的 `config.mvn.toml`。项目标准文件缺失时尝试调用目录下的 `.tavi.toml`，用户标准文件缺失时尝试 `~/.tavi/config.toml`。文件一经选中，读取或解析失败时会直接报错。工具链读取旧字段时沿用同一文件选择规则。

按下表拆分，完整文件示例见 [Maven 配置文件](maven.md#配置文件)。

| 旧 Maven 字段 | 新位置 |
| --- | --- |
| 项目 `jdk`、`maven` | 项目 `config.toolchain.toml` 同名字段 |
| 用户 `[jdks]`、`[mavens]`、`defaults.jdk` | 用户 `config.toolchain.toml` 同名字段 |
| 用户 `defaults.maven_home` | 在新 `[mavens]` 中注册路径，用 `defaults.maven` 选择对应 key |
| 项目 `settings`、`local_repo`，用户 `defaults.settings`、`defaults.local_repo` | 对应作用域的 `config.mvn.toml` |

`tavi toolchain init` 会保护现有工具链选择。已有旧字段时，按表手动拆分。将项目 Maven 设置移入标准路径时，检查 `settings` 和 `local_repo` 的相对路径基准是否变化。规则见 [Maven 解析顺序](maven.md#解析顺序)。

## 验证迁移

1. 在原项目或模块目录运行 `tavi config`，确认实际读取的是预期文件。
2. 运行 `tavi toolchain info`、`tavi config mvn` 和 `tavi --dry-run mvn clean test`，核对工具链、Maven 设置和启动命令。
3. 如果迁移了 MCP 或编辑器配置，运行 `tavi config mcp` 或 `tavi config open` 检查对应配置。
