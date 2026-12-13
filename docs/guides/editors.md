# 用编辑器打开目录

## 打开目录

`tavi open <vscode|idea> [目录]` 用已安装的编辑器打开目录。`code` 是 `vscode` 的别名。目录可以是绝对路径，也可以相对于当前工作目录。省略目录时打开当前工作目录。路径含空格时加引号。命令启动编辑器后返回，无需 JDK 或 Maven。

```powershell
tavi open vscode .
tavi open idea 'D:\projects\my app'
tavi open config idea --exe 'D:\apps\IDEA\bin\idea64.exe'
```

## 定位和保存启动器

Tavi 按以下顺序查找编辑器。

1. `--exe` 指定的可执行文件。Windows 使用 `.exe`，macOS 和 Linux 可使用可执行启动脚本。指定的文件无效时，命令会直接报错。
2. 用户配置或系统默认配置中的绝对路径，文件名称为 `config.open.toml`。查找位置见[配置文件](configuration.md#配置文件)。路径失效时，命令会提示并继续查找。
3. 自动发现。依次检查 `PATH`、Windows 安装注册表以及常见安装目录。Windows 上，`code.cmd` 用于定位同一安装目录中的 `Code.exe`。常见目录包括 Windows 的 Program Files 和 `%LOCALAPPDATA%\Programs`、macOS 的 `~/Applications` 和 `/Applications`，以及 Linux 的系统命令目录、Snap、部分 `/opt` 安装和 JetBrains Toolbox 默认脚本目录。

`tavi open config <vscode|idea>` 保存自动发现的启动器。加上 `--exe` 可保存自定义安装，后续打开目录无需再次传入路径。Linux 手动解压的 IntelliJ IDEA 通常使用安装目录下的 `bin/idea.sh`，macOS 可指定应用包内的 `Contents/MacOS/idea`。普通启动只读取配置。要恢复自动发现，可删除配置文件中对应的 `vscode` 或 `idea` 字段。

## 排查 Windows 上的 IntelliJ IDEA

Windows 的 IDEA 启动器会校验安装根目录的 `product-info.json`、Windows 启动文件及声明的 vmoptions 文件，避免把旧安装残留的单个 `idea64.exe` 当成可用安装。自动查找会跳过不完整候选；保存的路径失效或安装不完整时提示后继续查找；显式 `--exe` 无效时直接报错。该校验用于确认基本启动布局，不代替 IDE 自身的运行环境检查。

Tavi 可以从注册表发现自定义盘符上的安装。对于未注册的手动解压安装，可以配置完整的可执行文件路径。

```powershell
tavi open config idea --exe 'D:\Program Files\JetBrains\IntelliJ IDEA 2026.2.2\bin\idea64.exe'
tavi open idea .
```

如果 IDEA 提示 “Cannot detect a launch configuration” 或找不到 product descriptor，先确认报错中的可执行文件属于实际安装目录。不要单独复制或移动 `idea64.exe`；应保留整个 IDEA 目录结构，并重新保存正确的启动路径。

用 `tavi config open` 查看已保存和自动发现的启动器。具体查询方式见[查看配置](configuration.md#查看配置)。
