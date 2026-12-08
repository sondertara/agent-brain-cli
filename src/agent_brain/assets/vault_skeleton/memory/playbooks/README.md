---
title: Playbooks Index
type: guide
tier: L0
tags:
- playbooks
- runbooks
---
# Playbooks (On-Demand Semantic Runbooks)

此处存放**特定问题排障记录、一次性复杂迁移操作或低频长步骤手册**（通过 `basic-memory` 混合向量检索按需召回，**不占用任何 Agent 的全局 System Prompt**）。

## Placement Rule
- 仅在某个排障经验可能再次遇到但还不值得变成全局常驻 `SKILL.md` 时写入本目录，文件名使用 `kebab-case.md`。
- 若同一流程在同一个代码库内高频复用，请直接沉淀到该仓库的 `.agents/skills/<skill-name>/SKILL.md`。
- 若跨多个项目高频复用，再由 `skill-distill` 晋升至 `~/agent-brain/skills/`。
