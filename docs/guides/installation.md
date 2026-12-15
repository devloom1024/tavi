# 安装、更新与构建

## 一键安装（推荐）

从 GitHub Releases 下载对应平台的静态发布产物，校验 `checksums.txt` 的 SHA-256 后安装到 `~/.local/bin`（Windows 对应 `%USERPROFILE%\.local\bin`），并自动将安装目录加入用户 `PATH`。

### macOS 和 Linux

```bash
curl -fsSL https://raw.githubusercontent.com/devloom1024/tavi/main/install.sh | bash
```

### Windows PowerShell

```powershell
irm https://raw.githubusercontent.com/devloom1024/tavi/main/install.ps1 | iex
```

### Windows CMD

```cmd
curl -fsSL https://raw.githubusercontent.com/devloom1024/tavi/main/install.cmd -o install.cmd && install.cmd && del install.cmd
```

安装脚本支持以下环境变量：

| 变量 | 说明 | 默认值 |
| --- | --- | --- |
| `TAVI_VERSION` | 指定安装版本（如 `v0.1.0`） | `latest` |
| `TAVI_INSTALL_DIR` | 自定义安装目录（兼容 `INSTALL_DIR`） | `~/.local/bin` / `%USERPROFILE%\.local\bin` |
| `TAVI_NO_MODIFY_PATH` | 设为 `1` 时不自动修改 shell 配置或用户 `PATH` | `0` |
| `TAVI_GITHUB_BASE_URL` | 自定义 GitHub 下载地址（如镜像/代理） | `https://github.com` |
| `GH_TOKEN` / `GITHUB_TOKEN` | 私有仓库拉取 Release 时的鉴权 Token（可选） | 空 |

## 在线更新

安装后可直接使用 `tavi update` 从 GitHub Releases 检查并更新当前可执行文件：

```bash
tavi update                               # 检查并更新到最新版本（自动识别环境变量与系统代理）
tavi update --check                       # 仅检查是否有新版本
tavi update --version v0.5.0              # 安装或切换到指定版本
tavi update --proxy http://127.0.0.1:7890 # 显式指定代理（支持 http、https、socks5）
tavi update --no-proxy                    # 禁用所有代理设置并直连
tavi update --force                       # 强制覆盖（含相同版本或 dev 开发构建）
```

代理优先级为：`--no-proxy` > `--proxy` > 环境变量（`HTTPS_PROXY` / `HTTP_PROXY` / `ALL_PROXY` / `NO_PROXY`）> 系统代理自动发现（macOS `scutil --proxy`、Windows Internet Settings 注册表、Linux GNOME 手动代理）> 直连。更新过程会通过 `checksums.txt` 验证 SHA-256，并在同目录原子替换可执行文件（Windows 会先重命名运行中的 `tavi.exe` 再落盘新文件）。

## 从源码安装并验证

从源码构建需要 Go 1.25 或更高版本。在仓库根目录执行当前平台的命令。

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
