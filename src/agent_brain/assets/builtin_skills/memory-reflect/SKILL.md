---
name: memory-reflect
description: End-of-milestone or explicit review workflow to extract durable user preferences, architectural decisions, and pitfalls from recent work into Basic Memory without recording session noise.
---

# Memory Reflect

## 1. Gather Evidence

1. Review the current session's corrections, confirmed technical choices, environment discoveries, and resolved failures.
2. Read `global/index.md`, `global/preferences.md`, and the active `projects/<slug>/index.md` (if working in a project) to see what is already recorded.

## 2. Filter for Durability

Keep only facts that will still matter in future sessions:
- **Global (`global/user-profile.md`, `global/preferences.md`)**: OS/toolchain setup, communication/coding standards, recurring constraints.
- **Project (`projects/<slug>/{architecture,decisions,pitfalls}.md`)**: module boundaries, chosen design trade-offs (with *why*), non-obvious build/test/runtime gotchas.
- **Playbook (`playbooks/<slug>.md`)**: multi-step diagnostics that worked after trial and error.

Drop transient debugging chatter, temporary file paths, and unverified hypotheses.

## 3. Apply Minimal Diffs

1. Edit existing notes in place following `memory-notes` formatting (avoid creating duplicate notes for the same topic).
2. If a reusable multi-step procedure emerged, hand off to `skill-distill` instead of duplicating procedural prose inside memory notes.
3. Briefly report which notes were updated (or confirm nothing new needed persistence).
