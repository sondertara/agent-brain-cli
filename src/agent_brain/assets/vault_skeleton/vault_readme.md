# Agent Brain Data Vault

纯文本个人记忆与跨项目通用 Skill 仓库（与 `agent-brain` CLI 工具代码完全解耦，可直接推送私有 Git 跨设备同步）。

## 目录结构

- `memory/core/profile.md`：通用环境与跨任务个人画像基线（保持跨项目通用，上限 ~2000 字符，每会话前缀固定注入）
- `memory/domains/`：按领域拆分的用户画像与工程偏好卡（含 `match_files:` 的卡片按工作区特征确定性挂载，其余按问题混合召回）
- `memory/projects/<slug>/`：严格按当前工作区隔离的项目隐性踩坑（`pitfalls.md`）与架构取舍（`decisions.md`），路径映射存于 `~/.local/state/agent-brain/projects.json`
- `memory/playbooks/`：按需混合召回的跨项目长篇排障 Runbook（零常驻成本）
- `skills/`：仅存放**你自己沉淀的跨项目通用 `SKILL.md`**（新增后执行 `agent-brain doctor --fix` 刷新软链）
