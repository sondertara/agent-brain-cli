---
name: skill-distill
description: Unified 4-phase consolidation skill (`Orient -> Gather Signal -> Consolidate Memory -> Evolve & Prune Skills`). Handles `/learn`, periodic L2 harvest (`harvest_candidates`), memory defrag/supersession, reactive skill repair, Negative-Delta gated skill creation, and dead-skill pruning.
---

# Skill Distill (AutoDream 4-Phase Consolidation)

## 1. Operating Modes

- **Single-session mode** (`/learn`, explicit user correction, or milestone wrap-up): inspect the current session's corrections, verified fixes, and decisions.
- **Cross-session L2 Harvest mode** ("整理记忆 / 复盘 / harvest"): call MCP tool `harvest_candidates` (or run `agent-brain harvest`) to gather deterministic telemetry signals across all agents, then inspect high-value evidence turns via `session_read`.

## 2. Phase 1 & 2 — Orient & Gather Signal

1. Review current `harvest_candidates` sections (or run `agent-brain status` / `agent-brain doctor`):
   - `skill_repairs`: skills loaded before tool errors/retries (`CODESKILL` reactive repair — **highest ROI**).
   - `workflow_candidates`: open-vocabulary recurring command clusters passing the Negative-Delta Gate.
   - `correction_candidates`: novel explicit user rules/pivots (including trailing wrap-up style preferences) with closest L1 match (`memory_write` vs `memory_supersede`).
   - `high_friction_sessions`: multi-turn debug sessions resolved after errors whose `pitfalls.md` wasn't updated.
   - `session_contrasts`: per-project command diffs between high-error (`tool_errors >= 2`) and clean (`tool_errors = 0`) sessions.
   - `skill_hygiene`: global skill budget (`<= 30`), 0-load vault skills, and Playbook/Skill overlap hints.
2. For ad-hoc cross-session investigations that fixed search misses (e.g., scanning trailing user wrap-up turns by phrasing style, or comparing error vs clean session tails), use `session_sql` (read-only `SELECT`/`WITH` over `index.db`); delegate large multi-slice scans to a host subagent or script to keep the root context compact.
3. Read the exact target Markdown notes or `SKILL.md` files before drafting edits.

## 3. Phase 3 — Consolidate Memory (Facts, Rules, ADRs)

- **Deduplicate & supersede**: call `memory_supersede` for contradicted facts or changed decisions instead of leaving conflicting bullets active.
- **Verify stale anchors**: re-check any observation flagged `(⚠ anchor ... modified since <sha>)` against current code.
- **Keep L0 budgets tight**: `core/profile.md` (`<= 2000` chars), `domains/*.md` (`<= 1800` chars), `projects/*/pitfalls.md` (`<= 4200` chars).
- **Drop transient noise**: omit one-off debug chatter, repo trees, and secrets (`Memory Defense`). Attach 2–5 bilingual `keywords` on `memory_write`.

## 4. Phase 4 — Evolve & Prune Skills (`SkillsBench` Negative-Delta Gate)

- **Negative-Delta Gate (CRITICAL)**: Do **not** create a `SKILL.md` for routine 1–2 line standard build/test/service commands that foundation models already know (e.g. plain `go test`, `mvn test`, `pytest`, `pnpm build`). Put repo gate one-liners in `AGENTS.md` or `projects/<slug>/pitfalls.md` (`[environment]`) instead.
- **Create a skill only when**: the workflow recurs across `>= 2` sessions (or is a complex verified procedure) AND has `>= 3` non-obvious steps, repo-private scripts, environment quirks, or verification gates.
- **Playbook vs Skill boundary**:
  - Static diagnostic facts / troubleshooting checklists -> `memory/playbooks/<slug>.md`.
  - Executable step-by-step procedures with exact commands and gates -> `SKILL.md` (40–120 concise lines; never duplicate both).
- **Choose exactly one action per candidate**:
  - **`repair` / `improve`**: existing skill triggered post-skill errors or missed a flag/edge case — patch it in place.
  - **`merge`**: two overlapping skills cover the same task family — consolidate into one.
  - **`create`**: genuinely new repeatable capability passing the Negative-Delta Gate.
  - **`prune`**: 0-load single-repo global skill -> demote to `<repo>/.agents/skills/` or propose removal.
  - **`discard`**: trivial, one-off, or standard baseline command.
- **Placement routing**:
  - **Project-specific** (default for repo workflows): `<repo>/.agents/skills/<name>/SKILL.md` (symlink `<repo>/.claude/skills -> ../.agents/skills` only if Claude Code is used there).
  - **Cross-project universal**: `<data_dir>/skills/<name>/SKILL.md` (default `~/agent-brain/skills/`; cap global skills `<= 30`).
- Match the dominant language of the user's evidence (CN -> CN, EN -> EN).

## 5. Approval & Watermark Closeout

1. Present the proposed target paths and diffs for user confirmation before creating, modifying, or pruning global skills (or making bulk memory edits).
2. After applying approved changes, call `harvest_candidates(mark_reviewed: true)` (or `agent-brain harvest --mark-reviewed`) to reset the watermark, then run `agent-brain doctor --fix`.
