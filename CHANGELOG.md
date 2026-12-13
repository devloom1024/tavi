# Changelog

## [0.5.0](https://github.com/devloom1024/tavi/compare/v0.4.0...v0.5.0) (2026-12-13)


### Features

* initial Tavi MVP ([199c1e4](https://github.com/devloom1024/tavi/commit/199c1e435ff4facd42b25d36379d0de6d9acc368))


### Bug Fixes

* handle MCP worker path aliases and IPC deadlines ([63f7cbe](https://github.com/devloom1024/tavi/commit/63f7cbec08203d3167a1b5621d4b22aba5b364af))
* reuse stdio MCP workers across caller directories ([e1676d3](https://github.com/devloom1024/tavi/commit/e1676d391c1348e5c65a43275a7f8a0c81b08f74))

## Changelog

## 未发布

Tavi 首版提供面向 agent 和终端用户的跨平台命令行工具集。

- **Maven 工具链**　用 `tavi toolchain` 注册 JDK 和 Maven，并按项目选择版本。`tavi mvn` 使用选定的工具链执行 Maven，支持参数透传和 `--dry-run` 预览。
- **MCP 客户端**　用 `tavi mcp` 发现、筛选和调用本地 stdio 或远程 Streamable HTTP Server 的工具。支持查看参数 Schema、输出 JSON，以及按项目复用和管理连接。
- **编辑器启动**　用 `tavi open` 在 VS Code 或 IntelliJ IDEA 中打开目录。支持自动发现和保存自定义启动器路径。
- **配置与诊断**　支持项目级和用户级配置，用 `tavi config` 查看实际读取的文件和配置来源。命令帮助和面向用户的提示支持简体中文与英文。
- **构建与安装**　提供 Windows、macOS 和 Linux 的构建、测试与安装脚本。从源码构建需要 Go 1.25 或更高版本。

上手步骤和各工具的完整用法见 [Tavi 使用指南](docs/guides/index.md)。
