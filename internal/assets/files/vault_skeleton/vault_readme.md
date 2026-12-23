# Agent Brain Vault

Pure-text, Git-syncable personal memory & cross-project skill vault managed by `agent-brain` (v2).

- `memory/core/profile.md` — L0 core workstation & universal preferences (`<= 2000` chars).
- `memory/domains/*.md` — L0/L1 language & domain preferences (add `match_files:` for workspace auto-attach).
- `memory/playbooks/*.md` — L1 cross-project troubleshooting runbooks.
- `memory/projects/<slug>/{pitfalls,decisions}.md` — workspace-isolated project pitfalls & ADRs.
- `skills/<name>/SKILL.md` — user-authored cross-project skills synced via `agent-brain doctor --fix`.
