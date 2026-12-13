# 日志

Tavi 的所有业务命令使用统一日志系统。`ssh`、`mvn`、`mcp`、`open`、`toolchain` 以及后台 Worker/Broker 都写入结构化 JSON Lines 日志。

## 查看日志

~~~bash
tavi logs view
tavi logs view --since 10m
tavi logs view --level error
tavi logs view --component ssh-worker
tavi logs view --json
tavi logs follow
~~~

`logs` 不执行或包装其他业务命令，只负责日志配置和查看。普通命令的业务输出仍然写入标准输出，日志写入独立文件，不会污染 `--json` 输出。

## 配置日志

配置文件为 `$XDG_CONFIG_HOME/tavi/config.log.toml`，未设置时使用 `~/.config/tavi/config.log.toml`。

~~~bash
tavi logs config show
tavi logs config set level debug
tavi logs config set retention-days 7
tavi logs config set max-file-size-mb 10
tavi logs config set max-files 7
tavi logs config reset
~~~

默认配置：

~~~toml
enabled = true
level = "info"
format = "jsonl"
directory = ""
retention_days = 7
max_file_size_mb = 10
max_files = 7
~~~

日志默认写入 `$XDG_STATE_HOME/tavi/logs/`；`XDG_STATE_HOME` 未设置、为空或为相对路径时，使用 `~/.local/state/tavi/logs/`。该规则在所有平台一致。按进程生成文件并在达到大小上限后轮转。日志目录和文件只允许当前用户访问。

## 日志记录

每条日志包含 `timestamp`、`level`、`component`、`command`、`event`、`message`、`request_id` 和 `status` 等公共字段。失败记录包含 `error.code`；模块专用数据放在 `attributes` 中。

`view --json` 和 `follow --json` 输出 JSON Lines。调用方应使用 `event`、`status` 和 `error.code` 判断结果，不应依赖 `message` 文本。

日志不记录密码、私钥、token、完整命令参数、环境变量或 PTY 输入输出。日志系统不可用时，业务命令继续执行并向标准错误输出一次警告。
