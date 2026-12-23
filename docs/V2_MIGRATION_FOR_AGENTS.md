# Agent Brain v1 → v2 Intranet Migration Playbook (For Agents)

Executable runbook for an AI coding agent upgrading an intranet Linux machine and its existing `~/agent-brain` vault from **v1 (Python + `basic-memory` + `llama-server`)** to **v2 (pure Go static binary + SQLite FTS5 L0/L1/L2 + vectorless retrieval)**.

Execute Steps 1–5 in order. Do not skip a step's **Done when** check.

---

## Guardrails

- **Vault is canonical truth**: preserve every technical fact, API name, CLI flag, and constraint in `~/agent-brain/memory/` and every custom skill in `~/agent-brain/skills/`.
- **Confirm before destructive shared cleanup**: before stopping `llama-embed.service` or deleting `~/.local/share/models/qwen3-embed` / archive tarballs, verify no other local tool requires port `38080` (or ask the user once).
- **Zero secrets**: never write tokens, passwords, private keys, or private URLs into any vault note (`Memory Defense` blocks secret writes).
- **Single-purpose edits**: update notes in place; do not invent duplicate index files (v2 builds L1 index dynamically from YAML frontmatter at `SessionStart`).

---

## Step 1 — Install v2 Static Binary & Snapshot Vault

1. If `~/agent-brain` is a Git repo with uncommitted changes, check `git -C ~/agent-brain status --short` first (or create a backup tarball `/tmp/agent-brain-vault-backup.tar.gz` before editing notes).
2. From the extracted offline bundle directory (or local `agent-brain-cli` repo), run:
   ```bash
   bash install.sh
   agent-brain doctor --fix
   ```
   `install.sh` atomically installs `~/.local/bin/agent-brain`, removes legacy `~/.local/bin/{basic-memory,bm}` symlinks and `~/.local/share/agent-brain/venv`, migrates host MCP/Hooks/Rules to v2 (`SessionStart`-only, removing `PreInvocation`/`UserPromptSubmit`), and builds `~/.local/state/agent-brain/index.db`.

**Done when**:
- `agent-brain --version` prints `agent-brain 2.0.0` (or newer)
- `agent-brain doctor` ends with `Result: ALL CHECKS PASSED`

---

## Step 2 — Clean Up Legacy Local Embedding & v1 Runtime

Ask the user once if any other local service relies on `127.0.0.1:38080` (`llama-embed.service`). Once confirmed safe:

1. Stop and disable the systemd user service and remove obsolete runtime caches:
   ```bash
   systemctl --user disable --now llama-embed.service 2>/dev/null || true
   rm -f ~/.config/systemd/user/llama-embed.service
   systemctl --user daemon-reload 2>/dev/null || true
   rm -rf ~/.basic-memory ~/.local/opt/llama.cpp ~/.local/share/llama.cpp ~/.local/share/models/qwen3-embed
   ```
2. Inspect `~/.omp/agent/config.yml`, `~/.bashrc`, `~/.zshrc`, and `~/.profile` for obsolete `38080`, `llama-embed`, `BASIC_MEMORY`, `AGENT_BRAIN_EMBED`, or `mnemopi:` sections.
   - Remove the obsolete `mnemopi:` block from `~/.omp/agent/config.yml` while keeping `memory: backend: off`, `autolearn: enabled: false`, `modelRoles`, and `compaction` intact.
   - Leave user-archived tarballs (e.g. `~/local/storage/omp-embed-bundle-*.tar.gz`) untouched unless the user explicitly asks to delete them.

**Done when**:
- `ss -tlnp | grep 38080` returns empty
- `~/.basic-memory` no longer exists
- `grep -rnE "38080|llama-embed|BASIC_MEMORY|AGENT_BRAIN_EMBED|mnemopi" ~/.bashrc ~/.zshrc ~/.profile ~/.omp/agent/config.yml ~/.config/agent-brain/ 2>/dev/null` returns empty

---

## Step 3 — Audit `~/agent-brain` for v1 Sediment & v2 Gaps

Run this read-only audit script to produce the exact worklist for Step 4:

```bash
python3 - <<'PY'
import pathlib, re

ROOT = pathlib.Path.home() / "agent-brain"
MEM = ROOT / "memory"

readme = ROOT / "README.md"
if readme.is_file():
    txt = readme.read_text(encoding="utf-8", errors="ignore")
    hits = re.findall(r"(?i)(basic-memory|llama-embed|qwen3-embedding|mnemopi|preinvocation|per prompt|hybrid recall|38080)", txt)
    if hits:
        print(f"[README.md] stale v1 wording: {sorted(set(hits))}")

for md in sorted(MEM.rglob("*.md")):
    rel = md.relative_to(MEM).as_posix()
    if rel.endswith("README.md") or rel.startswith("projects/_"):
        continue
    txt = md.read_text(encoding="utf-8", errors="ignore")
    fm = txt.split("---", 2)[1] if txt.startswith("---") and len(txt.split("---", 2)) >= 3 else ""
    obs = [l for l in txt.splitlines() if re.match(r"^\s*-\s*\[", l)]
    flags = []
    if not ("title:" in fm and "type:" in fm and "tags:" in fm):
        flags.append("missing_frontmatter")
    if rel.startswith(("core/", "domains/", "playbooks/")) and "aliases:" not in fm:
        flags.append("no_aliases")
    if rel.startswith("domains/") and "match_files:" not in fm:
        flags.append("check_match_files")
    if rel.startswith(("domains/", "playbooks/", "projects/")) and "[[" not in txt:
        flags.append("no_wikilink")
    if rel.endswith("pitfalls.md") and len(txt) > 4200:
        flags.append(f"pitfalls_len={len(txt)}>4200")
    v1 = re.findall(r"(?i)(basic-memory|llama-embed|qwen3-embedding|mnemopi|preinvocation|38080)", txt)
    if v1 and rel != "projects/agent-brain-cli/decisions.md":
        flags.append(f"v1_refs={sorted(set(x.lower() for x in v1))}")
    if flags:
        print(f"  {rel:52s} chars={len(txt):4d} obs={len(obs):2d} {flags}")
PY
```

**Done when**: every flagged file from the audit output is accounted for and classified for Step 4.

---

## Step 4 — Transform Vault Assets to v2 Standard

Apply the following exact transformations to every file flagged in Step 3:

### 4.1 `~/agent-brain/README.md`
Update descriptions to v2 architecture:
- `memory/core/profile.md`: always attached on `SessionStart` L0.
- `memory/domains/`: auto-attached by `match_files:` on `SessionStart`, or listed in L1 index for on-demand `read_file` / MCP `memory_search`.
- `memory/projects/`: isolated by active workspace; supports Git `anchor:<path>@<sha>` staleness checks.
- `memory/playbooks/`: indexed in L1 and searchable via local SQLite FTS5 MCP.
- `skills/`: cross-project custom `SKILL.md` skills synced via `agent-brain doctor --fix`.

### 4.2 Remove Stale v1 Embedding / Hook References
- **`memory/core/profile.md`**: replace any `127.0.0.1:38080/v1` / `Qwen3-Embedding` infrastructure line with the v2 baseline (`agent-brain` pure Go static binary + SQLite FTS5, no resident embedding daemon).
- **`memory/domains/*.md`**: update tooling notes to reflect active agents and `agent-brain doctor --fix` (v2).
- **`memory/playbooks/*.md`**: remove obsolete `mnemopi` / `llama-embed.service` host deployment wiring; **keep** reusable technical procedures (ELF `objdump -T`, `llama.cpp` static CMake flags, PyInstaller glibc checks, OMP compaction/GUI tips, offline skill backup runbooks).

### 4.3 Add Write-Time Semantic Indexing (`aliases:` and `kw:`)
v2 uses vectorless FTS5 BM25 + 3-rung search ladder; write-time keywords replace query-time embeddings at zero runtime cost:
- Add `aliases:` (3–6 bilingual or colloquial retrieval terms) to frontmatter of `core/profile.md`, every `domains/*.md`, and key `playbooks/*.md`:
  ```yaml
  ---
  title: Go Engineering Preferences
  type: domain
  tags: [go, static-build, architecture]
  aliases: [golang, 静态编译, 零cgo, sqlite]
  match_files: [go.mod]
  ---
  ```
- On high-value observations whose terminology differs from colloquial phrasing (e.g. `glibc 2.31` ↔ `麒麟,kylin,动态库,离线兼容`; `密钥` ↔ `秘钥,口令,密码`; `WebKitGTK` ↔ `麒麟浏览器`), add inline `kw:` inside the bracket header:
  ```markdown
  - [pitfall | kw:麒麟,kylin,glibc,动态库,离线兼容] ...
  ```
- Keep `match_files:` ONLY on stack-specific `domains/*.md` (`go.mod`, `pyproject.toml`, `svelte.config.js`, `package.json:svelte`, `pom.xml`, etc.) so unrelated workspaces never pull stack-specific cards into L0.

### 4.4 Complete Bidirectional `[[wikilink]]` Relations (1-Hop Graph)
v2 indexes explicit `[[...]]` links into `note_links` and returns `related_notes` on every `memory_search` hit. Append a `## Relations` section at the bottom of every note missing one:
- Each `projects/<slug>/pitfalls.md` ↔ `[[projects/<slug>/decisions]]` (bidirectional!).
- Each `projects/<slug>/decisions.md` → `[[projects/<slug>/pitfalls]]` plus its primary tech-stack domain (e.g. `[[domains/go]]`, `[[domains/python]]`, `[[domains/frontend-svelte]]`).
- Each `domains/<topic>.md` ↔ its matching `[[playbooks/<runbook>]]` (bidirectional!).
- Format (paths relative to `memory/`, no `.md` suffix required):
  ```markdown
  ## Relations
  - relates_to [[projects/<slug>/pitfalls]]
  - relates_to [[domains/go]]
  ```
- Verify every `[[target]]` resolves to an existing file `~/agent-brain/memory/<target>.md`.

### 4.5 Fit Every `pitfalls.md` Inside L0 Budget (`<= 4200` Rendered Chars)
`SessionStart` injects active `projects/<slug>/pitfalls.md` up to `4200` chars (`MaxProjectPitfallsChars`).
- For any `pitfalls.md` that triggers `(truncated; use read_file for full note)` in Step 5: tighten redundant phrasing and merge duplicate prose **without deleting any API name, flag, error code, or technical constraint**, or move pure architectural trade-offs to `decisions.md`.

### 4.6 Add Git Code Anchors & Bind Local Workspaces (Optional, High Value)
- Bind any active local repositories not yet registered: `agent-brain project init /path/to/repo`.
- For project observations tied to a specific source file, attach `anchor:<rel/path>@<7-char-sha>` (from `git -C <repo> rev-parse --short=7 HEAD`) so `SessionStart` flags `⚠ anchor ... modified` automatically if that file changes later.

**Done when**: re-running the Step 3 audit script prints **0** stale `v1_refs`, **0** `missing_frontmatter`, **0** `no_wikilink`, and **0** `no_aliases` on `core/`/`domains/`/`playbooks/`.

---

## Step 5 — Reindex & Run Exhaustive Verification Gate

Run all four verification gates and confirm every single one passes:

```bash
# 1. Reindex FTS5 (L1 + L2) and run full health + Memory Defense check
agent-brain doctor --fix

# 2. Verify 0 L0 truncations across ALL registered projects
python3 - <<'PY'
import json, subprocess
projs = json.loads(subprocess.run(["agent-brain", "project", "list", "--json"], text=True, capture_output=True).stdout)
failed = []
for p in projs:
    cwd = (p.get("bound_paths") or [""])[0]
    if not cwd:
        continue
    out = subprocess.run(["agent-brain", "hook", "session-start", "--harness", "plain"],
                         input=json.dumps({"cwd": cwd}), text=True, capture_output=True).stdout
    trunc = "(truncated;" in out
    print(f"  {p['slug']:24s} chars={len(out):4d} trunc={trunc}")
    if trunc:
        failed.append(p["slug"])
assert not failed, f"L0 truncated projects: {failed}"
print("[ok] 0 L0 truncations across all bound projects")
PY

# 3. Verify 1-hop wikilinks populated in SQLite index
sqlite3 ~/.local/state/agent-brain/index.db "SELECT COUNT(*) AS total_links, COUNT(DISTINCT src_file) AS linked_notes FROM note_links;"

# 4. Smoke-test L1 search (evidence + related_notes) and L2 session search
agent-brain search "国产老系统 动态库" --explain --limit 3
agent-brain sessions search "skills" --no-sync --limit 3
```

If `~/agent-brain` is a Git repository, review `git -C ~/agent-brain diff --stat` and commit the clean v2 baseline snapshot:
```bash
git -C ~/agent-brain add -A && git -C ~/agent-brain commit -m "chore(vault): migrate memory vault to agent-brain v2 standard"
```

**Done when**:
- `agent-brain doctor --fix` reports `Result: ALL CHECKS PASSED` and `0 secrets detected`
- Zero bound projects truncate at `SessionStart`
- `linked_notes` covers all `domains/`, `playbooks/`, and `projects/` notes (`total_notes - 1`, excluding standalone `core/profile.md`)
- L1 search returns relevant hits with `related_notes` and L2 search returns real indexed host sessions
- `~/agent-brain` Git working tree is clean (if Git-managed)
