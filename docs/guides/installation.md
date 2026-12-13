# 构建与安装

从源码构建需要 Go 1.25 或更高版本。运行构建产物时，按所使用的子命令准备对应的工具或运行环境。

## 安装并验证

在仓库根目录执行当前平台的命令。

Windows

```powershell
.\run.bat install
```

macOS 和 Linux

```bash
bash ./run.sh install
```

`install` 会先构建，再创建安装目录并复制可执行文件。默认目录为 `~/.local/bin`，Windows 对应 `%USERPROFILE%\.local\bin`。配置位置见[配置指南](configuration.md#配置文件)。

如果终端找不到 `tavi`，或者解析到了旧版本，按脚本提示把安装目录放到 `PATH` 的前面。运行 `tavi --help` 查看命令列表，运行 `tavi version` 确认版本。PowerShell 可用 `Get-Command tavi` 检查实际使用的路径，Bash 和 Zsh 可用 `command -v tavi`。

## 自定义安装目录

在运行安装脚本前设置环境变量 `INSTALL_DIR`，或复制仓库根目录的 `.env.example` 为 `.env` 并修改该值。脚本优先使用 `.env` 中的 `INSTALL_DIR`。相对路径以仓库根目录为基准。

## 单独构建和测试

Windows

```powershell
.\run.bat build
.\run.bat test
```

macOS 和 Linux

```bash
bash ./run.sh build
bash ./run.sh test
```

也可以从仓库根目录直接运行构建产物。Windows 使用 `.\bin\tavi.exe --help`，macOS 和 Linux 使用 `./bin/tavi --help`。

本地和 CI 共用平台测试脚本，每个测试包的超时为 180 秒。Windows 串行测试各包，并使用 Job Object 管理本轮进程树。测试入口退出时，Windows 会回收仍在运行的子进程。编写集成测试时，在 worker 启动成功后立即注册清理，并通过明确的测试子进程入口调用 worker。

## 命令与别名

脚本和 agent 使用正式命令 `tavi`。在个人终端中可以把 `ta` 设为别名。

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
