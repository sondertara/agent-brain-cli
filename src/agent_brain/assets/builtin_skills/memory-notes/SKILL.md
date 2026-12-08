---
name: memory-notes
description: Standards for writing and updating Markdown notes in Basic Memory (`~/agent-brain/memory/`). Use when creating or editing global profiles, project ADRs, pitfalls, or playbooks so graph links, observations, and hybrid vector retrieval stay accurate.
---

# Memory Notes Standard

## 1. File Structure & Frontmatter

Every note must include concise YAML frontmatter:
```yaml
---
title: Descriptive Note Title
type: profile | preferences | project-index | architecture | decisions | pitfalls | playbook
tier: L0 | L1 | L2
tags: [kebab-case, keywords]
---
```

## 2. Semantic Observations & Relations

Use Basic Memory's structured bullet conventions so both FTS5 and `Qwen3-Embedding` retrieve crisp chunks:
- **Observations**: `- [category] Concise, self-contained factual statement (no vague pronouns).`
  - Common categories: `[environment]`, `[stack]`, `[preference]`, `[decision]`, `[pitfall]`, `[fix]`, `[constraint]`.
- **Relations**: link related notes with standard wikilinks under `## Relations`:
  - `- part_of [[projects/<slug>/index]]`
  - `- relates_to [[global/preferences]]`

## 3. Sizing & Hygiene

- Keep **L0 (`index.md`)** files strictly under ~300 tokens: short summary + pointer list only.
- Keep **L1** notes scannable; if a topic exceeds ~150 lines, split deep details into an **L2** sub-note and link it via `[[wikilink]]`.
- Update or replace contradicted facts in place instead of appending conflicting history.
