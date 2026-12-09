---
name: memory-reflect
description: End-of-milestone or explicit review workflow to extract durable user preferences, architectural decisions, and pitfalls from recent work into Basic Memory without recording session noise.
---

# Memory Reflect

## 1. Gather Evidence

1. Review the current session's corrections, confirmed technical choices, environment discoveries, and resolved failures.
2. Read the relevant domain file under `domains/` and the active `projects/<slug>/{pitfalls,decisions}.md` directly with `read_file` (or search via `bm_search`) to see what is already recorded.

## 2. Filter for Durability

Keep only facts that will still matter in future sessions and cannot be trivially derived from reading the repository:
- **Core (`core/profile.md`)**: universal workstation/OS facts and cross-task preferences (~15-20 observations / <= 2000 chars).
- **Domains (`domains/<domain>.md`)**: language/stack/packaging/desktop preferences and rules.
- **Project (`projects/<slug>/{decisions,pitfalls}.md`)**: non-obvious trade-offs (with *why*), runtime deployment topology (`systemd` port/service conflicts), and hard-won build/test/runtime gotchas.
- **Playbook (`playbooks/<slug>.md`)**: multi-step diagnostics that worked after trial and error.

Drop transient debugging chatter, temporary file paths, and routine repo structure summaries.

## 3. Apply Minimal Diffs

1. Edit existing notes in place (`bm_edit` / `edit_file`) following `memory-notes` atomic self-contained observation formatting.
2. If a reusable multi-step procedure emerged, hand off to `skill-distill` instead of duplicating procedural prose inside memory notes.
3. Briefly report which notes were updated (or confirm nothing new needed persistence).
