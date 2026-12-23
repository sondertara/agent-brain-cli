---
name: memory-notes
description: Standards for writing and updating atomic Markdown notes in Agent Brain (`~/agent-brain/memory/`). Use when creating or editing core profiles, domain cards, project pitfalls/decisions, or playbooks so L1 scent index, FTS5 search, and Git staleness anchors stay crisp.
---

# Memory Notes Standard

## 1. File Structure & Frontmatter

Every note must include concise YAML frontmatter (used directly to build the SessionStart L1 high-scent index):
```yaml
---
title: Descriptive Note Title
type: core | domain | decisions | pitfalls | playbook
tags: [kebab-case, keywords]
match_files: [go.mod] # optional, only for `domains/*.md` deterministic SessionStart attach
---
```

## 2. Self-Contained Atomic Observations

Write each fact as a single `- [category ...]` line:
- Standard: `- [pitfall] Self-contained factual statement naming the concrete tool, module, flag, or constraint.`
- With ID, write-time keywords, & Git code anchor (written automatically by `memory_write`):
  `- [pitfall | id:a1b2c3d4 | kw:kylin,glibc,离线兼容 | anchor:src/server.go@40ba5a3] ...`
  *(Pass 2–5 bilingual or colloquial `keywords` on `memory_write` when a fact has common alternate phrasings — zero runtime cost for vectorless recall.)*
- Superseded (written automatically by `memory_supersede`; excluded from L0 and default search):
  `- [decision | id:a1b2c3d4 | superseded:e5f6a7b8 | rationale:why replaced] ...`
- Common categories: `environment`, `stack`, `preference`, `decision`, `pitfall`, `fix`, `constraint`, `runbook`.

## 3. Scope & Hygiene Rules

- **No secrets or credentials**: `Memory Defense` rejects tokens, private keys, and inline passwords.
- **Never duplicate repo docs**: do not mirror `AGENTS.md` or directory trees.
- **Supersede instead of contradicting**: use `memory_supersede` when a rule or decision changes.
