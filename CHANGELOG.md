# Changelog

## [0.7.2](https://github.com/devloom1024/tavi/compare/v0.7.1...v0.7.2) (2026-12-23)


### Bug Fixes

* **logging:** resume follow from consumed history offsets ([#20](https://github.com/devloom1024/tavi/issues/20)) ([201ff69](https://github.com/devloom1024/tavi/commit/201ff69a2cf08de5846484433105f5b23aeba7e4))

## [0.7.1](https://github.com/devloom1024/tavi/compare/v0.7.0...v0.7.1) (2026-12-22)


### Bug Fixes

* **run:** resolve exact instance IDs across projects and explain scoped misses ([e8e41b9](https://github.com/devloom1024/tavi/commit/e8e41b960a55d1e76a780b124fcc6e09128d4453))
* **run:** 修复跨项目按实例 ID 查看 Java 和 cmd 后台日志失败 ([15d2823](https://github.com/devloom1024/tavi/commit/15d282374b1f62c7e68cb272d90a9cfaf4fb2e4d))

## [0.7.0](https://github.com/devloom1024/tavi/compare/v0.6.0...v0.7.0) (2026-12-17)


### Features

* **run:** track foreground processes in ps and allow cross-terminal stop/kill ([#15](https://github.com/devloom1024/tavi/issues/15)) ([f6f8e9c](https://github.com/devloom1024/tavi/commit/f6f8e9cd251e995be690cae43909b5ff332b0226))

## [0.6.0](https://github.com/devloom1024/tavi/compare/v0.5.0...v0.6.0) (2026-12-15)


### Features

* **update:** add automatic system proxy discovery and --proxy/--no-proxy flags ([38f6077](https://github.com/devloom1024/tavi/commit/38f6077b6b81c2e8f335bca414ec4b8994ed155d))
* **update:** add automatic system proxy discovery and --proxy/--no-proxy flags ([a8c3410](https://github.com/devloom1024/tavi/commit/a8c34109101df484d7982824e495d37663ce038c))

## [0.5.0](https://github.com/devloom1024/tavi/compare/v0.4.0...v0.5.0) (2026-12-15)


### Features

* add managed run processes, Java classpath shortening, SSH nested groups, and MCP OAuth 2.1 ([77dc063](https://github.com/devloom1024/tavi/commit/77dc06305aa989c272279689ce5c2ed1052c8d75))
* **run:** add managed background process lifecycle and foreground process-tree cleanup ([c30ab3b](https://github.com/devloom1024/tavi/commit/c30ab3b4a9867a5e5224b1ff7a77382daf4d03f2))


### Bug Fixes

* **run:** close log writer before terminal state notification for Windows prune ([cc87204](https://github.com/devloom1024/tavi/commit/cc87204d22aa9498630d40b51dacc1bfe577bee5))

## [0.4.0](https://github.com/devloom1024/tavi/compare/v0.3.0...v0.4.0) (2026-12-14)


### Features

* **java:** shorten long Java command lines and export Maven classpath to file ([828cef8](https://github.com/devloom1024/tavi/commit/828cef88f197822e6226e7217c3be5e82fae791c))
* **java:** shorten long Java command lines and export Maven classpath to file ([7915527](https://github.com/devloom1024/tavi/commit/7915527dbea4323e5c5f34d40c9cc667b824d4e0))


### Bug Fixes

* **java:** resolve canonical project paths and Windows CI test issues ([b5b479b](https://github.com/devloom1024/tavi/commit/b5b479b3bf97b87b38cbc3c0133635c06590d1ee))

## [0.3.0](https://github.com/devloom1024/tavi/compare/v0.2.0...v0.3.0) (2026-12-14)


### Features

* **mcp:** add OAuth 2.1 support for remote HTTP MCP servers ([d688a50](https://github.com/devloom1024/tavi/commit/d688a504e67f20ef1a9494046a7c893922514b2f))
* **mcp:** add OAuth 2.1 support for remote HTTP MCP servers ([7c39365](https://github.com/devloom1024/tavi/commit/7c39365ba5eeb08da0a6e012bc8e3ae07f73a870))
* **ssh:** support nested groups and list group prefix filtering ([27dd991](https://github.com/devloom1024/tavi/commit/27dd991f9b4ff546d0a622438a450f5b72f90bcb))
* **ssh:** support nested groups and list group prefix filtering ([837dff7](https://github.com/devloom1024/tavi/commit/837dff7cf7a0a3dbe6d59a7fee5a7b4b0551c243))

## [0.2.0](https://github.com/devloom1024/tavi/compare/v0.1.0...v0.2.0) (2026-12-13)


### Features

* add one-line install scripts, self-update command, and static release archives ([6a6bcdb](https://github.com/devloom1024/tavi/commit/6a6bcdb8bde26ac1fcf290bf5f841ac598ceb47a))
* add one-line install scripts, self-update command, and static release archives ([f649050](https://github.com/devloom1024/tavi/commit/f649050aa8d28ed3af1fd0e8ecce35762af56be4))

## 0.1.0 (2026-12-13)


### ⚠ BREAKING CHANGES

* Use mcp request for client RPCs and mcp-server for publishing. Server skills use profile-scoped configuration and locks.

### Features

* add native SSH session management ([0858c48](https://github.com/devloom1024/tavi/commit/0858c48d9bad45a34296e33e4b4dc1d9a70ba2f6))
* add progressive MCP discovery and skills ([8e6b6ac](https://github.com/devloom1024/tavi/commit/8e6b6ac39f3af46d4339807589c9e6d9cd9d76bf))
* add resident SSH credential broker ([b64d0a0](https://github.com/devloom1024/tavi/commit/b64d0a021a1c58859e74b0c93382f4cb7f71cf4f))
* add SSH sessions, standalone MCP server, skills, and project runners ([fd7fdcd](https://github.com/devloom1024/tavi/commit/fd7fdcd754e6c4ed376a7a0b7302745da8f0e8ff))
* add standalone MCP server and unified requests ([b11b266](https://github.com/devloom1024/tavi/commit/b11b266321feacc1ab5f0d802f6a634550c104a1))
* add unified command logging ([1e6988d](https://github.com/devloom1024/tavi/commit/1e6988de2db1d5dfec933ef4661ac5cfa5c12520))
* adopt XDG paths for Tavi installation and configuration ([0295795](https://github.com/devloom1024/tavi/commit/02957950974105e3f656b3728379ba1e5cbee9c4))
* initial Tavi MVP ([199c1e4](https://github.com/devloom1024/tavi/commit/199c1e435ff4facd42b25d36379d0de6d9acc368))
* **java:** add source and Maven application runs ([367f8f7](https://github.com/devloom1024/tavi/commit/367f8f7b842c3c7dd9d7ac12d52ba98c65ff1ed4))
* **run:** add command targets, project_dir support, and Windows test fixes ([02c4159](https://github.com/devloom1024/tavi/commit/02c41597855bd3c1bed7174bfaea3bbe8b73770c))
* **ssh:** support multi-session connections, persistent profile IDs, and refined CLI ([fbe2428](https://github.com/devloom1024/tavi/commit/fbe2428a772827470912da589a2654b268302d4f))


### Bug Fixes

* complete SSH forwarding and session cleanup ([707d34f](https://github.com/devloom1024/tavi/commit/707d34ff3884ac94c46dc3f611bb13c591234037))
* complete SSH lifecycle contract implementation ([186e28f](https://github.com/devloom1024/tavi/commit/186e28f82eb5ac4032c84e9ed02731ba43848380))
* complete SSH worker lifecycle semantics ([cfb584b](https://github.com/devloom1024/tavi/commit/cfb584b1fa5d3e41e0fa8118bbe24e7d29867d93))
* handle MCP worker path aliases and IPC deadlines ([63f7cbe](https://github.com/devloom1024/tavi/commit/63f7cbec08203d3167a1b5621d4b22aba5b364af))
* handle missing default SSH and MCP configs ([64f323a](https://github.com/devloom1024/tavi/commit/64f323a7704f7ea93a528388df86b42708b35fa2))
* harden SSH attach cancellation and forwarding ([bbeb39e](https://github.com/devloom1024/tavi/commit/bbeb39e7558124b7e423dd0f73ad446ee34e01dc))
* harden ssh session runtime ([7dc76af](https://github.com/devloom1024/tavi/commit/7dc76afb11eb89dc04e2085e79252960c86d93f5))
* make SSH sessions persistent and secure ([2e449af](https://github.com/devloom1024/tavi/commit/2e449af8a7eeb805bbe17e0f33bff866a3ba6408))
* **mcp:** narrow worker identity environment fingerprinting ([1c3077c](https://github.com/devloom1024/tavi/commit/1c3077cdb180b09ee644bc307bfe48e8f0c1947a))
* resolve cross-platform CI test failures ([048e7b5](https://github.com/devloom1024/tavi/commit/048e7b50e5591dcf480471c80f24fe4602eb9930))
* reuse stdio MCP workers across caller directories ([e1676d3](https://github.com/devloom1024/tavi/commit/e1676d391c1348e5c65a43275a7f8a0c81b08f74))
* satisfy executable SSH contract coverage ([1368080](https://github.com/devloom1024/tavi/commit/1368080d792adc56a4a4b73d606610c529fbb553))

## Changelog

## 未发布

Tavi 首版提供面向 agent 和终端用户的跨平台命令行工具集。

- **Maven 工具链**　用 `tavi toolchain` 注册 JDK 和 Maven，并按项目选择版本。`tavi mvn` 使用选定的工具链执行 Maven，支持参数透传和 `--dry-run` 预览。
- **MCP 客户端**　用 `tavi mcp` 发现、筛选和调用本地 stdio 或远程 Streamable HTTP Server 的工具。支持查看参数 Schema、输出 JSON，以及按项目复用和管理连接。
- **编辑器启动**　用 `tavi open` 在 VS Code 或 IntelliJ IDEA 中打开目录。支持自动发现和保存自定义启动器路径。
- **配置与诊断**　用户配置采用 XDG 目录，项目配置支持按目录查找。用 `tavi config` 查看实际读取的文件和配置来源。命令帮助和面向用户的提示支持简体中文与英文。
- **构建与安装**　提供 Windows、macOS 和 Linux 的构建、测试与安装脚本，默认安装到用户的 `.local/bin`。从源码构建需要 Go 1.25 或更高版本。

上手步骤和各工具的完整用法见 [Tavi 使用指南](docs/guides/index.md)。
