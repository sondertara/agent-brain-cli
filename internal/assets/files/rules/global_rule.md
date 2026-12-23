## Agent Brain Memory & Skill Protocol

- **零噪音按需深查（L0/L1/L2）**：`SessionStart` 已一次性注入工作区基线（L0）与全库主题目录（L1）；日常任务直接聚焦仓内代码与权威文档，勿在开局例行查库。仅当确实需要跨项目笔记、Playbook 细节或历史会话原文（L2）时，直接 `read_file` 物理路径或调用 `agent-brain` MCP（`memory_search` / `session_search` / `session_read`）。
- **低噪沉淀与边界**：仅当用户明确纠正偏好、敲定关键取舍（ADR）或解决高成本隐性踩坑时，遵循 `brain-protocol` 用 `memory_write` / `memory_supersede` 更新 `~/agent-brain/memory/`（禁抄仓内可推导架构，禁存密钥/口令）；可复用工作流走 `skill-distill`（项目专属写 `.agents/skills/`，跨项目通用写数据仓 `skills/` 并执行 `agent-brain doctor --fix`）。
