---
name: memory-notes
description: Standards for writing and updating atomic Markdown notes in Basic Memory (`~/agent-brain/memory/`). Use when creating or editing core profiles, domain preference cards, project pitfalls/decisions, or playbooks so FTS5 and `Qwen3-Embedding` recall crisp self-contained facts.
---

# Memory Notes Standard

## 1. File Structure & Frontmatter

Every note must include concise YAML frontmatter:
```yaml
---
title: Descriptive Note Title
type: core | domain | decisions | pitfalls | playbook
tags: [kebab-case, keywords]
match_files: [go.mod] # optional, only for `domains/*.md` deterministic SessionStart attach
---
```

## 2. Self-Contained Atomic Observations

Both FTS5 and `Qwen3-Embedding` chunk and retrieve individual `- [category]` lines:
- Format: `- [category] Self-contained factual statement naming the concrete tool, module, flag, or constraint (no vague pronouns like "it" or "this service").`
- Common categories: `[environment]`, `[stack]`, `[preference]`, `[decision]`, `[pitfall]`, `[fix]`, `[constraint]`, `[runbook]`.
- Only add `## Relations` when a real cross-note link (`- relates_to [[playbooks/...]]`) adds value; never link to hollow index files.

## 3. Scope & Hygiene Rules

- **Never duplicate repo docs**: do not write `architecture.md` files summarizing directories already documented in the project's `AGENTS.md` / `README.md` / `docs/`.
- **Update in place**: use `bm_edit` / `edit_file` to replace contradicted or superseded observations rather than appending conflicting history.
