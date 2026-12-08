# 通过 MCP 管理和发布技能

Tavi 将 Agent Skills 安装到用户级共享目录，按 MCP Server 分配，并通过 Skills over MCP 扩展发布。技能目录包含 `SKILL.md`，也可包含参考资料、模板和脚本。Git 来源使用系统 Git。导入本地目录、读取和发布已安装技能可以离线执行。

## 添加和分配

在项目目录运行以下命令。首次分配时，Tavi 可以创建对应的发布配置。

~~~bash
tavi mcp skills add ./skills/review-pr --server review
tavi mcp skills add owner/repository --skill maven-release --server java
tavi mcp skills list
tavi mcp skills enable review-pr --server java
tavi mcp skills disable review-pr --server java
~~~

Git 来源接受 `owner/repository`、HTTPS、SSH 和 `file://` URL。可以用 `--ref` 选择要跟踪的 Git 引用。源仓库有多个技能时，用 `--skill` 指定技能名或源仓库相对目录。配置使用 `config.mcp.json`，其中 `mcpServers.<name>.skills` 是该发布端的技能名称列表，例如 `"review": {"skills": ["review-pr"]}`。命令自动更新配置与同目录下的 `skills.lock.json`。用户级技能使用 `--global`，也可以用 MCP 的 `--config` 指定单独的文件。

技能文件存储在 `$XDG_DATA_HOME/tavi/skills`，默认 `~/.local/share/tavi/skills`。项目可提交配置和锁文件。对于本地来源，其他机器恢复时也需要对应的源目录。Tavi 生成的配置、锁和托管技能库会从本地技能扫描中排除。同目录的隐藏 `.guard` 文件用于本机并发协调，项目只需提交 JSON 配置和锁文件。

## 恢复与更新

~~~bash
tavi mcp skills install
tavi mcp skills install --server review
tavi mcp skills update review-pr
tavi mcp skills remove review-pr
~~~

`install` 按锁恢复精确版本，`update` 获取原来源的当前版本并更新锁。重试同一来源的 `add --server` 会使用已有锁定版本补齐分配。已有 Server 引用的技能先用 `disable` 取消分配，再用 `remove` 移除当前配置中的登记。

## 发布和读取

~~~bash
tavi mcp serve --stdio --server review
tavi mcp serve --stdio --server review --install-missing
tavi mcp serve --stdio --skills-dir ./skills
~~~

相关 MCP 客户端也可以直接选择配置中的 `review` Server，由 Tavi 启动 stdio 发布端。手动启动的发布进程在启动时读取快照，更新后重新启动即可发布新版本。

~~~bash
tavi mcp --json skills list --server review
tavi mcp --json skills show review-pr --server review
tavi mcp skills read review-pr references/checklist.md --server review --revision <REV>
~~~

`show` 返回正文、附件路径和 `revision`。将返回的 `revision` 传入 `read`。技能版本发生变化时，重新运行 `show` 取得新的正文和版本。若一个 Server 发布了同名技能，可以使用 `list` 输出的完整 URI。技能来源绑定到指定 Server，每次文件读取按清单校验大小和内容摘要。

技术细节见 [渐进式加载与 Skills over MCP 设计](../designs/mcp-progressive-loading-and-skills.md)。
