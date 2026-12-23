---
name: skill-distill
description: Distill reusable workflows from corrections, repeated failures, or complex verified procedures into `SKILL.md` files. Enforces deduplication (`discard` / `improve` / `merge` / `create`), keeps skills language-consistent (CN/EN), and routes project-specific skills to `<repo>/.agents/skills/` rather than bloating global skills.
---

# Skill Distill

## 1. Extraction Gate (Filter Noise First)

Distill **only** when the session produced at least one durable, repeatable pattern:
- Explicit user correction or convention enforced across turns
- Non-obvious failure -> verified fix sequence that took multiple steps
- Multi-step build, migration, release, or verification workflow likely to recur

Do **not** create a skill for one-off bug fixes or generic advice. Store one-off troubleshooting notes in `playbooks/<name>.md` via `memory_write` instead.

## 2. Similarity Search & Decision (`discard` / `improve` / `merge` / `create`)

Before drafting anything, inspect existing skills in:
1. `<repo>/.agents/skills/` (current project)
2. `~/.agents/skills/` and `<data_dir>/skills/` (global custom skills)

Choose exactly one action:
- **`discard`**: Trivial, one-off, or already covered cleanly.
- **`improve`**: An existing skill covers the same workflow but missed a flag, edge case, or updated path — edit it in place.
- **`merge`**: Two overlapping skills cover the same task family — consolidate them into one clean skill.
- **`create`**: Genuinely new repeatable capability with clear trigger conditions.

## 3. Placement Routing (Prevent Global Prompt Bloat)

- **Project-specific** (ties to this repo's build/test/deploy/schema): write to `<repo>/.agents/skills/<skill-name>/SKILL.md` (lazy-create only when writing the first skill). If Claude Code is used on this repo, ensure `<repo>/.claude/skills` symlinks to `../.agents/skills`.
- **Cross-project universal** (useful across multiple repos): propose writing to `<data_dir>/skills/<skill-name>/SKILL.md` (default `~/agent-brain/skills/`) and run `agent-brain doctor --fix` after user approval.

## 4. Authoring & Approval Rules

- Match the dominant language of the user's evidence (Chinese evidence -> Chinese skill; English evidence -> English skill).
- Keep `SKILL.md` concise, imperative, and grounded in verified commands, paths, and failure modes.
- Present the proposed target path and diff/draft to the user for confirmation before creating or modifying a global skill.
