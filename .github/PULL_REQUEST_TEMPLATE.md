## 变更说明

<!-- 说明改动、原因和受影响的使用场景。 -->

## 兼容性与文档

<!-- 如有命令、配置或输出变化，说明升级影响并链接更新的文档。 -->

## 验证结果

<!-- 记录已执行的自动化测试、手动验证、平台和结果。 -->

## PR 标题提示

使用 Conventional Commits 格式，例如 `feat: 添加新功能`、`fix: 修复配置解析`、`docs: 更新使用指南`。破坏性变更可使用 `feat!: ...` 或 `fix!: ...`。

推送到 `main` 会触发 [Release Please 工作流](workflows/release-please.yml)。合并 Release Please 创建的发布 PR 后，工作流会创建 Release 并构建上传二进制。操作步骤见[发布流程](../docs/designs/tavi-technical-design.md#发布流程)。
