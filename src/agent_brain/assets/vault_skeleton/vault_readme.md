# Agent Brain Data Vault

纯文本个人记忆与跨项目通用 Skill 仓库（与 `agent-brain` CLI 工具代码完全解耦，可直接推送私有 Git 跨设备同步）。

## 目录结构

- `memory/global/`：L0 路由索引（`index.md`）、用户画像与偏好
- `memory/projects/`：各项目隔离的 L0/L1/L2 记忆（通过 `agent-brain project init` 或 Agent 懒创建）
- `memory/playbooks/`：按需语义检索的单次/低频排障 Runbook（不占用全局 System Prompt）
- `skills/`：仅存放**你自己沉淀的跨项目通用 `SKILL.md`**（新增后执行 `agent-brain doctor --fix` 刷新软链）
