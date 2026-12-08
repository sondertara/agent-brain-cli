## Agent Brain Memory & Skill Protocol

- **按需检索**：任务开始时先参考 SessionStart 注入的 L0 索引（或调用 `basic-memory` MCP 查看 `global/index` / `projects/<slug>/index`），仅按需读取相关 L1/L2 笔记，勿全量倾倒目录。
- **沉淀与边界**：用户明确纠正、确认架构决策或解决非平凡问题时，遵循 `brain-protocol` 更新 `basic-memory`（`brain` 项目）；可复用工作流通过 `skill-distill` 处理——项目专属流程写入当前项目 `.agents/skills/`，跨项目通用流程才提议写入数据仓 `skills/` 并执行 `agent-brain doctor --fix`。
