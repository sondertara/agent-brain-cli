---
title: Projects Registry Guide
type: guide
tier: L0
tags:
- projects
- guide
---
# Projects Memory Guide

## Naming & Slug Convention
- 目录名使用小写短横线 slug（如 `my-service`），尽量与代码仓库目录名一致，方便 `hooks/session-start.py` 按当前工作区名自动匹配并注入 L0 索引。
- 新增项目请执行：
  ```bash
  bash ~/agent-brain/agent-brain project init [dir] [--slug <name>]
  ```

## Tiered Context Budget (L0 / L1 / L2)
- **L0 (`index.md`)**：控制在 300 tokens 以内，只放一句话定位、仓库/技术栈摘要和指向 L1 笔记的 `[[wikilink]]`。
- **L1 (`architecture.md`, `decisions.md`, `pitfalls.md`)**：结构化事实与结论，保持条目简洁、去重。
- **L2 (细分专题笔记 / 图谱关系)**：复杂模块或深度专题按需拆出子笔记，由 L1 链接过去，避免单文件膨胀。
