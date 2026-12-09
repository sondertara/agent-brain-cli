## Agent Brain Memory & Skill Protocol

- **自动召回与按需深查**：当前工作区基线与提问相关偏好/踩坑已由 Hook 自动注入；日常任务直接聚焦仓内代码与权威文档，勿在开局例行调用记忆工具。仅在需主动深挖跨项目历史方案或查看 Playbook 全文时，直接 `read_file` 物理路径、执行 `agent-brain recall "<query>"` 或调用 `basic-memory` 的 `bm_search`。
- **低噪沉淀与边界**：仅当用户明确纠正偏好、敲定关键取舍（ADR）或解决高成本隐性踩坑时，遵循 `brain-protocol` 更新 `~/agent-brain/memory/`（禁抄仓内可推导架构文档）；可复用工作流走 `skill-distill`（项目专属写 `.agents/skills/`，跨项目通用写数据仓 `skills/` 并执行 `agent-brain doctor --fix`）。
