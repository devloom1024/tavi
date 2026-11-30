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

## 按当前路径设置配置

- 用户级配置放在 `$XDG_CONFIG_HOME/tavi/`，未设置时放在 `~/.config/tavi/`。项目级配置放在项目或模块的 `.tavi/configs/`。[配置路径](configuration.md#配置文件)
- 把 JDK 和 Maven 的注册表与版本选择写入 `config.toolchain.toml`。若手头只有 Maven 安装路径，在 `[mavens]` 注册一个版本键，再用 `defaults.maven` 选择它。`settings` 和 `local_repo` 写入 `config.mvn.toml`。[Maven 配置示例](maven.md#配置文件)
- MCP 配置写入 `config.mcp.json`。移动文件时按当前规则核对相对 `cwd`。[MCP 配置指南](mcp.md#stdio-字段)
- 编辑器配置写入用户目录的 `config.open.toml`，也可用 `tavi open config` 重新保存。[编辑器配置](editors.md#定位和保存启动器)

## 验证迁移

1. 在原项目或模块目录运行 `tavi config`，确认实际读取的是预期文件。
2. 用 `tavi toolchain info`、`tavi config mvn` 和 `tavi --dry-run mvn clean test` 核对工具链和启动命令。
3. 用 `tavi config mcp` 或 `tavi config open` 核对已设置的 MCP 或编辑器配置。
