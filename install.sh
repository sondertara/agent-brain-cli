#!/usr/bin/env bash
# Agent Brain online installer & uninstaller (supports `curl -fsSL <url>/install.sh | bash` and local checkout).
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/sondertara/agent-brain-cli/main/install.sh | bash
#   curl -fsSL https://raw.githubusercontent.com/sondertara/agent-brain-cli/main/install.sh | bash -s -- --uninstall [--purge-data] [--remove-embed]
#   bash install.sh [options]
#
# Options:
#   --uninstall             Uninstall agent-brain (also supports leading `uninstall` arg)
#   --repo-url <url>        Git repository URL used when bootstrapping via curl | bash
#   --data-dir <dir>        Pure-text data vault path (default: ~/agent-brain)
#   --embed-url <url>       OpenAI-compatible embedding URL (default: http://127.0.0.1:38080/v1)
#   --embed-model <id>      Embedding model id (default: Qwen/Qwen3-Embedding-0.6B)
#   --embed-dim <int>       Embedding dimensions (default: 1024)
#   --agents <csv>          Comma-separated agents or 'auto' (default: auto)
#   --fallback-fastembed    Fall back to fastembed if --embed-url is unreachable
#   --purge-data            (with --uninstall) Delete ~/.basic-memory and data_dir
#   --remove-embed          (with --uninstall) Stop & delete llama-embed.service and model
#   --unlink-skills         (with --uninstall) Unlink custom user skills instead of materializing
#   --no-service            (with --uninstall) Do not invoke systemctl --user
#   --no-restore-omp        (with --uninstall) Keep current omp settings
#   --dry-run               Print planned actions without modifying disk
#   -h, --help              Show this help
set -euo pipefail

DATA_HOME="${XDG_DATA_HOME:-$HOME/.local/share}"
CONFIG_HOME="${XDG_CONFIG_HOME:-$HOME/.config}"
STATE_HOME="${XDG_STATE_HOME:-$HOME/.local/state}"

DEFAULT_REPO_URL="${AGENT_BRAIN_REPO_URL:-https://github.com/sondertara/agent-brain-cli.git}"
REPO_URL="$DEFAULT_REPO_URL"
DATA_DIR=""
EMBED_URL=""
EMBED_MODEL=""
EMBED_DIM=""
AGENTS=""
FALLBACK_FASTEMBED=0
UNINSTALL_MODE=0
DRY=0
UNINSTALL_ARGS=()

if [[ "${1:-}" == "uninstall" ]]; then
  UNINSTALL_MODE=1
  shift
fi

while (($#)); do
  case "$1" in
    --uninstall) UNINSTALL_MODE=1; shift ;;
    --repo-url) REPO_URL="${2:?missing url}"; shift 2 ;;
    --data-dir) DATA_DIR="${2:?missing dir}"; shift 2 ;;
    --embed-url) EMBED_URL="${2:?missing url}"; shift 2 ;;
    --embed-model) EMBED_MODEL="${2:?missing model}"; shift 2 ;;
    --embed-dim) EMBED_DIM="${2:?missing dim}"; shift 2 ;;
    --agents) AGENTS="${2:?missing agents}"; shift 2 ;;
    --fallback-fastembed) FALLBACK_FASTEMBED=1; shift ;;
    --dry-run) DRY=1; UNINSTALL_ARGS+=("$1"); shift ;;
    --purge-data|--remove-embed|--unlink-skills|--no-service|--no-restore-omp)
      UNINSTALL_ARGS+=("$1"); shift ;;
    -h|--help) sed -n '2,23p' "$0"; exit 0 ;;
    *) echo "Unknown option: $1" >&2; exit 2 ;;
  esac
done

say() { printf '%s\n' "$*"; }
run() {
  if ((DRY)); then
    printf '[dry-run] %s\n' "$*"
  else
    "$@"
  fi
}

CLI_BIN="$HOME/.local/bin/agent-brain"
BM_BIN="$HOME/.local/bin/basic-memory"
BM_ALIAS="$HOME/.local/bin/bm"
VENV_DIR="$DATA_HOME/agent-brain/venv"

if ((UNINSTALL_MODE)); then
  if [[ -x "$CLI_BIN" ]]; then
    exec "$CLI_BIN" uninstall "${UNINSTALL_ARGS[@]}"
  fi

  # Zero-binary self-contained cleanup fallback
  PY_BIN="$(command -v python3 || true)"
  for cand in "$VENV_DIR/bin/python" "$DATA_HOME/agent-brain/python/cpython-3.12/bin/python3.12"; do
    [[ -x "$cand" ]] && { PY_BIN="$cand"; break; }
  done
  [[ -n "$PY_BIN" ]] || { echo "Error: python3 not found for uninstall." >&2; exit 1; }

  PURGE_DATA=0; REMOVE_EMBED=0; NO_SERVICE=0; NO_RESTORE_OMP=0; UNLINK_SKILLS=0
  for arg in "${UNINSTALL_ARGS[@]}"; do
    case "$arg" in
      --purge-data) PURGE_DATA=1 ;;
      --remove-embed) REMOVE_EMBED=1 ;;
      --no-service) NO_SERVICE=1 ;;
      --no-restore-omp) NO_RESTORE_OMP=1 ;;
      --unlink-skills) UNLINK_SKILLS=1 ;;
    esac
  done

  STATE_FILE="$STATE_HOME/agent-brain/state.json"
  CFG_FILE="$CONFIG_HOME/agent-brain/config.toml"
  "$PY_BIN" - "$STATE_FILE" "$CFG_FILE" "$DATA_HOME/agent-brain/builtin-skills" "$DRY" "$NO_RESTORE_OMP" "$UNLINK_SKILLS" "$PURGE_DATA" "$CONFIG_HOME" <<'PY'
import json, os, pathlib, re, shutil, subprocess, sys, tempfile, tomllib

state_file, cfg_file = pathlib.Path(sys.argv[1]), pathlib.Path(sys.argv[2])
builtin_root = pathlib.Path(sys.argv[3]).resolve()
dry, no_restore_omp, unlink_skills, purge_data = map(int, sys.argv[4:8])
config_home = pathlib.Path(sys.argv[8])
home = pathlib.Path.home()

state = json.loads(state_file.read_text(encoding="utf-8")) if state_file.is_file() else {}
data_dir = pathlib.Path(state["data_dir"]).expanduser() if state.get("data_dir") else (home / "agent-brain")
policy = "unlink" if unlink_skills else "materialize"
if cfg_file.is_file():
    try:
        raw_cfg = tomllib.loads(cfg_file.read_text(encoding="utf-8"))
        if raw_cfg.get("storage", {}).get("data_dir") and not state.get("data_dir"):
            data_dir = pathlib.Path(raw_cfg["storage"]["data_dir"]).expanduser()
        if not unlink_skills and raw_cfg.get("skills", {}).get("on_uninstall"):
            policy = str(raw_cfg["skills"]["on_uninstall"]).lower()
    except Exception:
        pass

def write_atomic(path: pathlib.Path, content: str) -> None:
    if dry:
        print(f"[dry-run] update {path}")
        return
    fd, tmp = tempfile.mkstemp(prefix=f".{path.name}.", dir=str(path.parent))
    with os.fdopen(fd, "w", encoding="utf-8") as fh:
        fh.write(content)
    os.replace(tmp, path)

def strip_jsonc(raw: str) -> str:
    out, n, i, in_str = [], len(raw), 0, False
    while i < n:
        ch = raw[i]
        if in_str:
            out.append(ch)
            if ch == "\\" and i + 1 < n:
                out.append(raw[i + 1]); i += 2; continue
            if ch == '"': in_str = False
            i += 1; continue
        if ch == '"': in_str = True; out.append(ch); i += 1; continue
        if ch == "/" and i + 1 < n and raw[i + 1] == "/":
            i += 2
            while i < n and raw[i] not in ("\n", "\r"): i += 1
            continue
        if ch == "/" and i + 1 < n and raw[i + 1] == "*":
            i += 2
            while i + 1 < n and not (raw[i] == "*" and raw[i + 1] == "/"): i += 1
            i = min(n, i + 2); continue
        out.append(ch); i += 1
    s = "".join(out)
    res, m, j, in_str = [], len(s), 0, False
    while j < m:
        ch = s[j]
        if in_str:
            res.append(ch)
            if ch == "\\" and j + 1 < m:
                res.append(s[j + 1]); j += 2; continue
            if ch == '"': in_str = False
            j += 1; continue
        if ch == '"': in_str = True; res.append(ch); j += 1; continue
        if ch == ",":
            k = j + 1
            while k < m and s[k] in (" ", "\t", "\r", "\n"): k += 1
            if k < m and s[k] in ("}", "]"): j += 1; continue
        res.append(ch); j += 1
    return "".join(res)

for p in [home / ".gemini/config/mcp_config.json", home / ".claude.json", home / ".cursor/mcp.json", home / ".omp/agent/mcp.json"]:
    if p.is_file():
        d = json.loads(p.read_text(encoding="utf-8") or "{}")
        s = d.get("mcpServers")
        if isinstance(s, dict) and "basic-memory" in s:
            del s["basic-memory"]
            write_atomic(p, json.dumps(d, indent=2, ensure_ascii=False) + "\n")

for oc_cfg in (config_home / "opencode/opencode.json", config_home / "opencode/opencode.jsonc"):
    if oc_cfg.is_file():
        try:
            d = json.loads(strip_jsonc(oc_cfg.read_text(encoding="utf-8")) or "{}")
        except Exception:
            continue
        mcp = d.get("mcp")
        if isinstance(mcp, dict):
            ch = False
            if "basic-memory" in mcp:
                del mcp["basic-memory"]; ch = True
            srv = mcp.get("servers")
            if isinstance(srv, dict) and "basic-memory" in srv:
                del srv["basic-memory"]; ch = True
            if ch:
                write_atomic(oc_cfg, json.dumps(d, indent=2, ensure_ascii=False) + "\n")

for plugin_file in (config_home / "opencode/plugins/agent-brain.js", home / ".omp/agent/extensions/agent-brain.js"):
    if plugin_file.is_file():
        try:
            if "// Managed by agent-brain" in plugin_file.read_text(encoding="utf-8") and not dry:
                plugin_file.unlink()
        except OSError:
            pass

cursor_hooks = home / ".cursor/hooks.json"
if cursor_hooks.is_file():
    d = json.loads(cursor_hooks.read_text(encoding="utf-8") or "{}")
    h = d.get("hooks")
    if isinstance(h, dict) and isinstance(h.get("sessionStart"), list):
        arr = h["sessionStart"]
        flt = [x for x in arr if not (isinstance(x, dict) and "hook session-start" in str(x.get("command", "")) and "--harness cursor" in str(x.get("command", "")))]
        if len(flt) != len(arr):
            if flt: h["sessionStart"] = flt
            else: del h["sessionStart"]
            if not h: del d["hooks"]
            if not d or list(d.keys()) == ["version"]:
                if not dry: cursor_hooks.unlink()
            else:
                write_atomic(cursor_hooks, json.dumps(d, indent=2, ensure_ascii=False) + "\n")

agy_hooks = home / ".gemini/config/hooks.json"
if agy_hooks.is_file():
    d = json.loads(agy_hooks.read_text(encoding="utf-8") or "{}")
    changed = False
    for key in ("agent-brain-memory", "agent-brain-session-start"):
        if key in d:
            del d[key]
            changed = True
    h = d.get("hooks")
    if isinstance(h, dict) and "agent-brain-session-start" in h:
        del h["agent-brain-session-start"]
        if not h:
            del d["hooks"]
        changed = True
    if changed:
        if not d:
            if not dry: agy_hooks.unlink()
        else:
            write_atomic(agy_hooks, json.dumps(d, indent=2, ensure_ascii=False) + "\n")

cs = home / ".claude/settings.json"
if cs.is_file():
    d = json.loads(cs.read_text(encoding="utf-8") or "{}")
    h = d.get("hooks")
    if isinstance(h, dict):
        changed = False
        for ev, sub in (("SessionStart", "hook session-start"), ("UserPromptSubmit", "hook prompt-submit")):
            if isinstance(h.get(ev), list):
                arr = h[ev]
                flt = [x for x in arr if not ((sub in json.dumps(x) or "hooks/session-start.py" in json.dumps(x)) and "--harness claude" in json.dumps(x))]
                if len(flt) != len(arr):
                    changed = True
                    if flt: h[ev] = flt
                    else: del h[ev]
        if changed:
            if not h: del d["hooks"]
            write_atomic(cs, json.dumps(d, indent=2, ensure_ascii=False) + "\n")

for p, b, e in [
    (home / ".gemini/GEMINI.md", "<!-- >>> agent-brain >>> -->", "<!-- <<< agent-brain <<< -->"),
    (home / ".claude/CLAUDE.md", "<!-- >>> agent-brain >>> -->", "<!-- <<< agent-brain <<< -->"),
    (home / ".omp/agent/AGENTS.md", "<!-- >>> agent-brain >>> -->", "<!-- <<< agent-brain <<< -->"),
    (home / ".codex/AGENTS.md", "<!-- >>> agent-brain >>> -->", "<!-- <<< agent-brain <<< -->"),
    (config_home / "opencode/AGENTS.md", "<!-- >>> agent-brain >>> -->", "<!-- <<< agent-brain <<< -->"),
    (home / ".codex/config.toml", "# >>> agent-brain >>>", "# <<< agent-brain <<<"),
]:
    if p.is_file():
        txt = p.read_text(encoding="utf-8")
        pat = re.compile(rf"\n?{re.escape(b)}.*?{re.escape(e)}\n?", re.DOTALL)
        if pat.search(txt):
            upd = pat.sub("\n", txt).strip("\n")
            if not upd:
                if not dry: p.unlink()
            else:
                write_atomic(p, upd + "\n")

user_skills_root = (data_dir / "skills").resolve()
tracked_builtin = set(state.get("builtin_links") or [])
tracked_user = set(state.get("user_skill_links") or [])
for sdir in [home / ".agents/skills", home / ".claude/skills", home / ".cursor/skills", home / ".codex/skills", config_home / "opencode/skills"]:
    if not sdir.is_dir():
        continue
    for entry in sdir.iterdir():
        if not entry.is_symlink():
            continue
        raw = str(os.readlink(entry))
        try:
            res = entry.resolve()
        except OSError:
            res = pathlib.Path(raw)
        if str(entry) in tracked_builtin or res.is_relative_to(builtin_root) or raw.startswith(str(builtin_root)):
            if not dry: entry.unlink()
        elif str(entry) in tracked_user or res.is_relative_to(user_skills_root) or raw.startswith(str(user_skills_root)):
            if policy == "materialize" and res.is_dir() and (res / "SKILL.md").is_file():
                if not dry:
                    entry.unlink()
                    shutil.copytree(res, entry)
            else:
                if not dry: entry.unlink()

if not no_restore_omp and state.get("omp_prev") and shutil.which("omp"):
    for k in ("memory.backend", "autolearn.enabled"):
        v = state["omp_prev"].get(k)
        if v is not None and not dry:
            subprocess.run(["omp", "config", "set", k, str(v)], check=False)

if purge_data and not dry:
    for d in (home / ".basic-memory", data_dir):
        if d.exists():
            shutil.rmtree(d)
PY

  for RC_FILE in "$HOME/.bashrc" "$HOME/.profile" "$HOME/.zshrc"; do
    [[ -f "$RC_FILE" ]] || continue
    if grep -qF "# >>> agent-brain >>>" "$RC_FILE" 2>/dev/null; then
      ((DRY)) && say "[dry-run] clean $RC_FILE" || "$PY_BIN" - "$RC_FILE" <<'PY'
import pathlib, re, sys
p = pathlib.Path(sys.argv[1])
u = re.sub(r"\n?# >>> agent-brain >>>.*?# <<< agent-brain <<<\n?", "\n", p.read_text(encoding="utf-8"), flags=re.DOTALL).strip("\n")
p.write_text(u + ("\n" if u else ""), encoding="utf-8")
PY
    fi
  done

  for link in "$CLI_BIN" "$BM_BIN" "$BM_ALIAS"; do
    [[ -L "$link" || -f "$link" ]] && run rm -f "$link"
  done
  if ((REMOVE_EMBED)); then
    REAL_HOME="$(getent passwd "$(id -u)" | cut -d: -f6 2>/dev/null || printf '%s' "$HOME")"
    if (( ! NO_SERVICE )) && [[ "$HOME" == "$REAL_HOME" ]] && command -v systemctl >/dev/null 2>&1; then
      run systemctl --user disable --now llama-embed.service >/dev/null 2>&1 || true
    fi
    run rm -f "$CONFIG_HOME/systemd/user/llama-embed.service"
    if (( ! NO_SERVICE )) && [[ "$HOME" == "$REAL_HOME" ]] && command -v systemctl >/dev/null 2>&1; then
      run systemctl --user daemon-reload >/dev/null 2>&1 || true
    fi
    run rm -rf "$DATA_HOME/llama.cpp" "$DATA_HOME/models/qwen3-embed"
  fi
  run rm -rf "$CONFIG_HOME/agent-brain" "$STATE_HOME/agent-brain" "$DATA_HOME/agent-brain"
  say "Uninstall complete."
  exit 0
fi

# Install path
SELF_DIR=""
if [[ -n "${BASH_SOURCE[0]:-}" && -f "${BASH_SOURCE[0]:-}" ]]; then
  SELF_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
fi

PKG_SRC=""
TMP_CLONE=""
TMP_BUILD=""
cleanup() {
  if [[ -n "$TMP_CLONE" && -d "$TMP_CLONE" ]]; then
    rm -rf "$TMP_CLONE"
  fi
  if [[ -n "$TMP_BUILD" && -d "$TMP_BUILD" ]]; then
    rm -rf "$TMP_BUILD"
  fi
}
trap cleanup EXIT

RECORDED_REPO_URL="$REPO_URL"
if [[ -n "$SELF_DIR" && -f "$SELF_DIR/pyproject.toml" && -d "$SELF_DIR/src/agent_brain" ]]; then
  PKG_SRC="$SELF_DIR"
  if [[ -z "$RECORDED_REPO_URL" ]]; then
    if command -v git >/dev/null 2>&1 && git -C "$SELF_DIR" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
      RECORDED_REPO_URL="$(git -C "$SELF_DIR" remote get-url origin 2>/dev/null || true)"
    fi
    if [[ -z "$RECORDED_REPO_URL" ]]; then
      RECORDED_REPO_URL="$SELF_DIR"
    fi
  fi
else
  command -v git >/dev/null 2>&1 || { echo "Error: git is required for remote install." >&2; exit 1; }
  if [[ -z "$REPO_URL" ]]; then
    cat >&2 <<'EOF'
Error: No repository URL specified for piped install.
Run with --repo-url or AGENT_BRAIN_REPO_URL, e.g.:
  curl -fsSL <raw-url>/install.sh | bash -s -- --repo-url <git-repo-url>
EOF
    exit 2
  fi
  TMP_CLONE="$(mktemp -d /tmp/agent-brain-cli.XXXXXX)"
  say "==> Cloning agent-brain-cli from $REPO_URL"
  run git clone --depth 1 "$REPO_URL" "$TMP_CLONE"
  PKG_SRC="$TMP_CLONE"
  RECORDED_REPO_URL="$REPO_URL"
fi

export PATH="$HOME/.local/bin:$PATH"
if ! command -v uv >/dev/null 2>&1; then
  command -v curl >/dev/null 2>&1 || { echo "Error: curl is required to install uv." >&2; exit 1; }
  say "==> Installing uv"
  if ((DRY)); then
    say "[dry-run] curl -LsSf https://astral.sh/uv/install.sh | sh"
  else
    curl -LsSf https://astral.sh/uv/install.sh | sh
  fi
fi

say "==> Installing agent-brain + basic-memory into $VENV_DIR (Python 3.12)"
run mkdir -p "$DATA_HOME/agent-brain" "$HOME/.local/bin"
NEED_VENV=1
if [[ -x "$VENV_DIR/bin/python" ]] && "$VENV_DIR/bin/python" -c "import sys; raise SystemExit(0 if sys.version_info >= (3, 12) else 1)" >/dev/null 2>&1; then
  NEED_VENV=0
fi
if ((NEED_VENV)); then
  run rm -rf "$VENV_DIR"
  run uv venv --python 3.12 "$VENV_DIR"
fi

if ((DRY)); then
  say "[dry-run] uv pip install --python $VENV_DIR/bin/python --upgrade --reinstall-package agent-brain $PKG_SRC"
else
  TMP_BUILD="$(mktemp -d /tmp/agent-brain-src.XXXXXX)"
  tar -C "$PKG_SRC" --exclude='.git' --exclude='dist' --exclude='build' --exclude='*.egg-info' --exclude='__pycache__' --exclude='.venv' -cf - . | tar -C "$TMP_BUILD" -xf -
  uv pip install --python "$VENV_DIR/bin/python" --upgrade --reinstall-package agent-brain "$TMP_BUILD"
fi
run ln -sf "$VENV_DIR/bin/agent-brain" "$CLI_BIN"
run ln -sf "$VENV_DIR/bin/basic-memory" "$BM_BIN"
run ln -sf "$VENV_DIR/bin/bm" "$BM_ALIAS"

RC_FILES=("$HOME/.bashrc" "$HOME/.profile")
if command -v zsh >/dev/null 2>&1 || [[ -f "$HOME/.zshrc" ]]; then
  RC_FILES+=("$HOME/.zshrc")
fi
for RC_FILE in "${RC_FILES[@]}"; do
  if grep -qF "# >>> agent-brain >>>" "$RC_FILE" 2>/dev/null; then
    continue
  fi
  if ((DRY)); then
    say "[dry-run] append # >>> agent-brain >>> block to $RC_FILE"
  else
    {
      printf '\n'
      cat <<'BLOCK'
# >>> agent-brain >>>
if [ -f "${XDG_CONFIG_HOME:-$HOME/.config}/agent-brain/env" ]; then
  . "${XDG_CONFIG_HOME:-$HOME/.config}/agent-brain/env"
fi
case ":$PATH:" in
  *":$HOME/.local/bin:"*) ;;
  *) export PATH="$HOME/.local/bin:$PATH" ;;
esac
# <<< agent-brain <<<
BLOCK
    } >> "$RC_FILE"
  fi
done

FIX_ARGS=(--fix --no-check)
[[ -n "$DATA_DIR" ]] && FIX_ARGS+=(--data-dir "$DATA_DIR")
[[ -n "$EMBED_URL" ]] && FIX_ARGS+=(--embed-url "$EMBED_URL")
[[ -n "$EMBED_MODEL" ]] && FIX_ARGS+=(--embed-model "$EMBED_MODEL")
[[ -n "$EMBED_DIM" ]] && FIX_ARGS+=(--embed-dim "$EMBED_DIM")
[[ -n "$AGENTS" ]] && FIX_ARGS+=(--agents "$AGENTS")
[[ -n "$RECORDED_REPO_URL" ]] && FIX_ARGS+=(--repo-url "$RECORDED_REPO_URL")
((FALLBACK_FASTEMBED)) && FIX_ARGS+=(--fallback-fastembed)
((DRY)) && FIX_ARGS+=(--dry-run)

if ((DRY)) && [[ ! -x "$CLI_BIN" ]]; then
  say "[dry-run] $CLI_BIN doctor ${FIX_ARGS[*]}"
else
  "$CLI_BIN" doctor "${FIX_ARGS[@]}"
fi
