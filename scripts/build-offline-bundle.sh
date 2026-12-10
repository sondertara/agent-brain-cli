#!/usr/bin/env bash
# Build a self-contained air-gapped offline bundle for agent-brain + basic-memory + llama-server + Qwen3-Embedding.
# Usage:
#   bash scripts/build-offline-bundle.sh [--embed-bundle <tar.gz> | --download-embed] [--manylinux <major_minor>] [--output <tar.gz>]
set -euo pipefail

REPO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DATA_HOME="${XDG_DATA_HOME:-$HOME/.local/share}"
EMBED_BUNDLE="${AGENT_BRAIN_EMBED_BUNDLE:-$HOME/local/storage/omp-embed-bundle-20261127.tar.gz}"
MANYLINUX_FLOOR="${AGENT_BRAIN_MANYLINUX:-2_28}"
DOWNLOAD_EMBED=0
LLAMA_TAG="latest"
MODEL_URL="https://huggingface.co/Qwen/Qwen3-Embedding-0.6B-GGUF/resolve/main/Qwen3-Embedding-0.6B-Q8_0.gguf"
OUTPUT="$REPO_DIR/dist/agent-brain-bundle-$(date +%Y%m%d).tar.gz"
WORK_DIR=""

while (($#)); do
  case "$1" in
    --embed-bundle) EMBED_BUNDLE="${2:?missing path}"; shift 2 ;;
    --download-embed) DOWNLOAD_EMBED=1; shift ;;
    --manylinux) MANYLINUX_FLOOR="${2:?missing major_minor}"; shift 2 ;;
    --llama-tag) LLAMA_TAG="${2:?missing tag}"; shift 2 ;;
    --model-url) MODEL_URL="${2:?missing url}"; shift 2 ;;
    --output) OUTPUT="${2:?missing path}"; shift 2 ;;
    --work-dir) WORK_DIR="${2:?missing path}"; shift 2 ;;
    -h|--help) sed -n '2,4p' "$0"; exit 0 ;;
    *) echo "Unknown option: $1" >&2; exit 2 ;;
  esac
done

if [[ ! "$MANYLINUX_FLOOR" =~ ^([0-9]+)_([0-9]+)$ ]] || [[ "${BASH_REMATCH[1]}" != "2" ]]; then
  echo "Invalid --manylinux value '$MANYLINUX_FLOOR': expected 2_<minor> (e.g. 2_28)" >&2
  exit 2
fi
MANYLINUX_MINOR="${BASH_REMATCH[2]}"

cleanup() {
  if [[ -z "${KEEP_WORK:-}" && -n "${TMP_WORK:-}" && -d "$TMP_WORK" ]]; then
    rm -rf "$TMP_WORK"
  fi
}
trap cleanup EXIT

if [[ -z "$WORK_DIR" ]]; then
  TMP_WORK="$(mktemp -d /tmp/agent-brain-build.XXXXXX)"
  WORK_DIR="$TMP_WORK"
fi

STAGE="$WORK_DIR/agent-brain-bundle"
rm -rf "$STAGE"
mkdir -p "$STAGE/bin/llama.cpp" "$STAGE/models/qwen3-embed" "$STAGE/python" "$STAGE/wheels" "$STAGE/config"

echo "==> [1/6] Staging uv binary (preferring static musl x86_64)"
UV_STAGE_DL="$WORK_DIR/uv-musl.tar.gz"
if [[ -n "${AGENT_BRAIN_UV_BIN:-}" && -x "$AGENT_BRAIN_UV_BIN" ]]; then
  cp -a "$AGENT_BRAIN_UV_BIN" "$STAGE/bin/uv"
  echo "    [ok] Bundled uv from AGENT_BRAIN_UV_BIN: $(file "$STAGE/bin/uv")"
elif command -v curl >/dev/null 2>&1 && curl -fsSL --retry 3 --max-time 60 "https://github.com/astral-sh/uv/releases/latest/download/uv-x86_64-unknown-linux-musl.tar.gz" -o "$UV_STAGE_DL"; then
  mkdir -p "$WORK_DIR/uv-extract"
  tar -xzf "$UV_STAGE_DL" -C "$WORK_DIR/uv-extract"
  UV_EXTRACTED="$(find "$WORK_DIR/uv-extract" -type f -name uv | head -n1)"
  cp -a "$UV_EXTRACTED" "$STAGE/bin/uv"
  echo "    [ok] Bundled static musl uv: $(file "$STAGE/bin/uv")"
else
  echo "    [warn] Could not download musl uv; copying local $(command -v uv)"
  cp -a "$(readlink -f "$(command -v uv)")" "$STAGE/bin/uv"
fi
chmod +x "$STAGE/bin/uv"
UV_BIN="$STAGE/bin/uv"

echo "==> [2/6] Staging llama-server and Qwen3-Embedding model"
if (( DOWNLOAD_EMBED )); then
  command -v curl >/dev/null 2>&1 || { echo "curl is required for --download-embed" >&2; exit 1; }
  GH_AUTH_HEADER=()
  if [[ -n "${GITHUB_TOKEN:-}" ]]; then
    GH_AUTH_HEADER=(-H "Authorization: Bearer $GITHUB_TOKEN")
  fi
  if [[ "$LLAMA_TAG" == "latest" ]]; then
    LLAMA_API="https://api.github.com/repos/ggml-org/llama.cpp/releases?per_page=10"
  else
    LLAMA_API="https://api.github.com/repos/ggml-org/llama.cpp/releases/tags/${LLAMA_TAG}"
  fi
  LLAMA_JSON="$WORK_DIR/llama-release.json"
  curl -fsSL --retry 3 "${GH_AUTH_HEADER[@]}" -H "Accept: application/vnd.github+json" "$LLAMA_API" -o "$LLAMA_JSON"
  LLAMA_URL="$(python3 -c 'import json, sys; raw = json.load(open(sys.argv[1])); rels = raw if isinstance(raw, list) else [raw]; urls = [a["browser_download_url"] for r in rels for a in r.get("assets", []) if a["name"].startswith("llama-") and a["name"].endswith("-bin-ubuntu-x64.tar.gz")]; print(urls[0] if urls else "")' "$LLAMA_JSON")"
  [[ -n "$LLAMA_URL" ]] || { echo "Failed to resolve llama.cpp bin-ubuntu-x64.tar.gz asset URL" >&2; exit 1; }
  echo "    Downloading $LLAMA_URL"
  curl -fL --retry 5 --max-time 300 "$LLAMA_URL" -o "$WORK_DIR/llama-bin.tar.gz"
  mkdir -p "$WORK_DIR/llama-extract"
  tar -xzf "$WORK_DIR/llama-bin.tar.gz" -C "$WORK_DIR/llama-extract"
  LLAMA_SERVER_SRC="$(find "$WORK_DIR/llama-extract" -type f -name 'llama-server' | head -n1)"
  [[ -x "$LLAMA_SERVER_SRC" ]] || chmod +x "$LLAMA_SERVER_SRC"
  LLAMA_BIN_DIR="$(dirname "$LLAMA_SERVER_SRC")"
  shopt -s nullglob
  SO_FILES=("$LLAMA_BIN_DIR"/*.so*)
  shopt -u nullglob
  if ((${#SO_FILES[@]})); then
    cp -a "$LLAMA_SERVER_SRC" "${SO_FILES[@]}" "$STAGE/bin/llama.cpp/"
  else
    cp -a "$LLAMA_SERVER_SRC" "$STAGE/bin/llama.cpp/"
  fi
  echo "    Downloading $MODEL_URL"
  curl -fL --retry 5 --max-time 600 "$MODEL_URL" -o "$STAGE/models/qwen3-embed/Qwen3-Embedding-0.6B-Q8_0.gguf"
elif [[ -f "$EMBED_BUNDLE" ]]; then
  tar -xzf "$EMBED_BUNDLE" -C "$WORK_DIR" --wildcards \
    '*/bin/llama.cpp/*' \
    '*/models/qwen3-embed/*'
  EMBED_SRC="$(find "$WORK_DIR" -maxdepth 2 -type d -name 'omp-embed-bundle*' | head -n1)"
  cp -a "$EMBED_SRC/bin/llama.cpp/." "$STAGE/bin/llama.cpp/"
  cp -a "$EMBED_SRC/models/qwen3-embed/." "$STAGE/models/qwen3-embed/"
else
  echo "    [warn] $EMBED_BUNDLE not found; copying from local install"
  cp -a "${DATA_HOME}/llama.cpp/." "$STAGE/bin/llama.cpp/" 2>/dev/null || cp -a "$HOME/.local/opt/llama.cpp/." "$STAGE/bin/llama.cpp/"
  cp -a "${DATA_HOME}/models/qwen3-embed/." "$STAGE/models/qwen3-embed/"
fi
chmod +x "$STAGE/bin/llama.cpp/llama-server"
cp -a "$REPO_DIR/src/agent_brain/assets/systemd/llama-embed.service" "$STAGE/config/llama-embed.service"

echo "==> [3/6] Packaging standalone CPython 3.12"
shopt -s nullglob
PY_312_CANDS=("$DATA_HOME/uv/python"/cpython-3.12*-linux-x86_64-gnu)
shopt -u nullglob
if ((${#PY_312_CANDS[@]} == 0)); then
  export UV_PYTHON_INSTALL_DIR="$WORK_DIR/uv-python"
  "$UV_BIN" python install 3.12
  shopt -s nullglob
  PY_312_CANDS=("$UV_PYTHON_INSTALL_DIR"/cpython-3.12*-linux-x86_64-gnu)
  shopt -u nullglob
fi
PY_312_REAL="$(readlink -f "${PY_312_CANDS[0]}")"
[[ -d "$PY_312_REAL" ]] || { echo "Missing uv standalone Python 3.12" >&2; exit 1; }
tar -czf "$STAGE/python/cpython-3.12-linux-x86_64.tar.gz" -C "$(dirname "$PY_312_REAL")" --transform='s|^[^/]*|cpython-3.12|' "$(basename "$PY_312_REAL")"

echo "==> [4/6] Building offline wheelhouse (agent-brain + basic-memory, manylinux_${MANYLINUX_FLOOR})"
mkdir -p "$WORK_DIR/pkg-src"
tar -C "$REPO_DIR" --exclude='.git' --exclude='dist' --exclude='build' --exclude='*.egg-info' --exclude='__pycache__' --exclude='.venv' -cf - . | tar -C "$WORK_DIR/pkg-src" -xf -

TOOL_VENV="$WORK_DIR/tool-venv"
"$UV_BIN" venv --no-python-downloads --seed --python "$PY_312_REAL/bin/python3.12" "$TOOL_VENV"
"$UV_BIN" pip install --python "$TOOL_VENV/bin/python" setuptools wheel
TOOL_PY="$TOOL_VENV/bin/python"

PY_312_VER="$("$PY_312_REAL/bin/python3.12" -c 'import sys; print(f"{sys.version_info.major}.{sys.version_info.minor}.{sys.version_info.micro}")')"
INDEX_URL="${PIP_INDEX_URL:-}"
if [[ -z "$INDEX_URL" ]]; then
  INDEX_URL="$("$TOOL_PY" -m pip config get global.index-url 2>/dev/null || true)"
fi
UV_INDEX_FLAGS=()
PIP_INDEX_FLAGS=()
if [[ -n "$INDEX_URL" ]]; then
  UV_INDEX_FLAGS=(--default-index "$INDEX_URL")
  PIP_INDEX_FLAGS=(--index-url "$INDEX_URL")
fi

"$UV_BIN" pip compile \
  --python-version "$PY_312_VER" \
  --python-platform "x86_64-manylinux_${MANYLINUX_FLOOR}" \
  --only-binary :all: \
  "${UV_INDEX_FLAGS[@]}" \
  "$WORK_DIR/pkg-src/pyproject.toml" \
  -o "$WORK_DIR/requirements.lock"

PIP_PLATFORM_FLAGS=()
for ((minor = MANYLINUX_MINOR; minor >= 17; minor--)); do
  PIP_PLATFORM_FLAGS+=(--platform "manylinux_2_${minor}_x86_64")
done
PIP_PLATFORM_FLAGS+=(
  --platform "manylinux_2_12_x86_64"
  --platform "manylinux_2_5_x86_64"
  --platform "manylinux2014_x86_64"
  --platform "manylinux2010_x86_64"
  --platform "manylinux1_x86_64"
  --platform "linux_x86_64"
)

"$TOOL_PY" -m pip wheel --no-deps --wheel-dir "$STAGE/wheels" "$WORK_DIR/pkg-src"
"$TOOL_PY" -m pip download \
  --no-deps \
  --only-binary=:all: \
  --python-version "$PY_312_VER" \
  --implementation cp \
  "${PIP_INDEX_FLAGS[@]}" \
  "${PIP_PLATFORM_FLAGS[@]}" \
  --dest "$STAGE/wheels" \
  -r "$WORK_DIR/requirements.lock"

"$PY_312_REAL/bin/python3.12" - "$STAGE/wheels" "$MANYLINUX_MINOR" <<'PY'
import pathlib, re, sys

wheels_dir = pathlib.Path(sys.argv[1])
max_minor = int(sys.argv[2])
bad = []
for whl in sorted(wheels_dir.glob("*.whl")):
    minors = [int(m.group(1)) for m in re.finditer(r"manylinux_2_(\d+)_", whl.name)]
    if minors and min(minors) > max_minor:
        bad.append(f"{whl.name} (min glibc 2.{min(minors)} > 2.{max_minor})")
if bad:
    print("ERROR: wheels exceed target manylinux floor:", *bad, sep="\n  ", file=sys.stderr)
    sys.exit(1)
print(f"    [ok] Verified all wheels comply with manylinux_2_{max_minor} floor")
PY

if ! "$UV_BIN" pip install --dry-run --offline --no-index \
  --find-links "$STAGE/wheels" \
  --python "$PY_312_REAL/bin/python3.12" \
  --python-platform "x86_64-manylinux_${MANYLINUX_FLOOR}" \
  agent-brain >/dev/null 2>&1; then
  "$UV_BIN" pip compile \
    --offline --no-index \
    --find-links "$STAGE/wheels" \
    --python-version 3.12 \
    --python-platform "x86_64-manylinux_${MANYLINUX_FLOOR}" \
    "$WORK_DIR/pkg-src/pyproject.toml" \
    -o "$WORK_DIR/offline-check.lock" >/dev/null
fi
WHEEL_COUNT="$(find "$STAGE/wheels" -maxdepth 1 -name '*.whl' | wc -l)"
echo "    [ok] Wheelhouse ready: $WHEEL_COUNT .whl files"

echo "==> [5/6] Generating offline install.sh, uninstall.sh, doctor.sh, run-embed.sh, README.md"
cat > "$STAGE/run-embed.sh" <<'RUN_EMBED_EOF'
#!/usr/bin/env bash
# Foreground runner for Qwen3-Embedding-0.6B when systemd --user is unavailable.
set -euo pipefail
SRC="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
export LD_LIBRARY_PATH="$SRC/bin/llama.cpp${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"

exec "$SRC/bin/llama.cpp/llama-server" \
  -m "$SRC/models/qwen3-embed/Qwen3-Embedding-0.6B-Q8_0.gguf" \
  --embedding --pooling last --embd-normalize 2 \
  -c 4096 -b 1024 -ub 1024 --parallel 1 -t 2 \
  --cache-type-k q8_0 --cache-type-v q8_0 \
  --host 127.0.0.1 --port 38080
RUN_EMBED_EOF
chmod +x "$STAGE/run-embed.sh"

cat > "$STAGE/install.sh" <<'INSTALL_EOF'
#!/usr/bin/env bash
# Air-gapped offline installer & uninstaller for Agent Brain.
# Usage:
#   bash install.sh [options]
#   bash install.sh --uninstall [--purge-data]
#
# Options:
#   --uninstall           Uninstall agent-brain (delegates to uninstall.sh)
#   --data-dir <dir>      Pure-text data vault path (default: ~/agent-brain)
#   --agents <csv>        Comma-separated agents or 'auto' (default: auto)
#   --no-embed            Skip installing llama-server + Qwen3-Embedding-0.6B
#   --upgrade-embed       Force in-place upgrade of managed llama-server + model
#   --no-service          Copy embed files without registering/starting systemd --user service
#   --no-hooks            Disable SessionStart hook registration in config.toml
#   --no-rules            Disable global rule block injection in config.toml
#   --keep-omp-memory     Keep omp built-in memory.backend / autolearn enabled
#   --skip-checksum       Skip SHA256SUMS verification
#   --dry-run             Print planned actions without modifying disk
#   -h, --help            Show this help
set -euo pipefail

SRC="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DATA_HOME="${XDG_DATA_HOME:-$HOME/.local/share}"
CONFIG_HOME="${XDG_CONFIG_HOME:-$HOME/.config}"
STATE_HOME="${XDG_STATE_HOME:-$HOME/.local/state}"

DATA_DIR=""
AGENTS=""
NO_EMBED=0
UPGRADE_EMBED=0
NO_SERVICE=0
NO_HOOKS=0
NO_RULES=0
KEEP_OMP_MEMORY=0
SKIP_CHECKSUM=0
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
    --data-dir) DATA_DIR="${2:?missing dir}"; shift 2 ;;
    --agents) AGENTS="${2:?missing agents}"; shift 2 ;;
    --no-embed) NO_EMBED=1; shift ;;
    --upgrade-embed) UPGRADE_EMBED=1; shift ;;
    --no-service) NO_SERVICE=1; UNINSTALL_ARGS+=("$1"); shift ;;
    --no-hooks) NO_HOOKS=1; shift ;;
    --no-rules) NO_RULES=1; shift ;;
    --keep-omp-memory) KEEP_OMP_MEMORY=1; shift ;;
    --skip-checksum) SKIP_CHECKSUM=1; shift ;;
    --dry-run) DRY=1; UNINSTALL_ARGS+=("$1"); shift ;;
    --purge-data|--remove-embed|--keep-embed|--unlink-skills|--no-restore-omp) UNINSTALL_ARGS+=("$1"); shift ;;
    -h|--help) sed -n '2,18p' "$0"; exit 0 ;;
    *) echo "Unknown option: $1" >&2; exit 2 ;;
  esac
done

if ((UNINSTALL_MODE)); then
  exec bash "$SRC/uninstall.sh" "${UNINSTALL_ARGS[@]}"
fi

say() { printf '%s\n' "$*"; }
run() {
  if ((DRY)); then
    printf '[dry-run] %s\n' "$*"
  else
    "$@"
  fi
}

if (( ! SKIP_CHECKSUM )) && [[ -f "$SRC/SHA256SUMS" ]]; then
  say "==> [1/4] Verifying bundle checksums"
  (cd "$SRC" && sha256sum -c SHA256SUMS)
fi

INSTALLED_EMBED="false"
EMBED_UP=0
if command -v curl >/dev/null 2>&1 && curl -fsS --max-time 2 http://127.0.0.1:38080/health >/dev/null 2>&1; then
  EMBED_UP=1
fi

REAL_HOME="$(getent passwd "$(id -u)" | cut -d: -f6 2>/dev/null || printf '%s' "$HOME")"
systemd_ready() {
  (( ! NO_SERVICE )) && [[ "$HOME" == "$REAL_HOME" ]] && command -v systemctl >/dev/null 2>&1 && systemctl --user show-environment >/dev/null 2>&1
}

PREV_MANAGED_EMBED=0
STATE_FILE="$STATE_HOME/agent-brain/state.json"
PY_STATE_PROBE="$(command -v python3 || true)"
for cand in "$DATA_HOME/agent-brain/venv/bin/python" "$DATA_HOME/agent-brain/python/cpython-3.12/bin/python3.12"; do
  [[ -x "$cand" ]] && { PY_STATE_PROBE="$cand"; break; }
done
if [[ -f "$STATE_FILE" && -n "$PY_STATE_PROBE" ]]; then
  if "$PY_STATE_PROBE" -c "import json,pathlib,sys; d=json.loads(pathlib.Path(sys.argv[1]).read_text()); sys.exit(0 if d.get('installed_embed_service') else 1)" "$STATE_FILE" 2>/dev/null; then
    PREV_MANAGED_EMBED=1
  fi
fi

if (( ! NO_EMBED )); then
  NEED_EMBED_INSTALL=0
  if (( EMBED_UP )) && { [[ -x "$DATA_HOME/llama.cpp/llama-server" ]] || [[ -x "$HOME/.local/opt/llama.cpp/llama-server" ]]; }; then
    if (( UPGRADE_EMBED )); then
      if [[ -x "$DATA_HOME/llama.cpp/llama-server" ]] || (( PREV_MANAGED_EMBED )); then
        NEED_EMBED_INSTALL=1
      else
        say "==> [2/4] External embedding service on :38080 detected; preserving untouched"
      fi
    elif (( PREV_MANAGED_EMBED )); then
      if ! cmp -s "$SRC/bin/llama.cpp/llama-server" "$DATA_HOME/llama.cpp/llama-server" \
         || ! cmp -s "$SRC/models/qwen3-embed/Qwen3-Embedding-0.6B-Q8_0.gguf" "$DATA_HOME/models/qwen3-embed/Qwen3-Embedding-0.6B-Q8_0.gguf" \
         || ! cmp -s "$SRC/config/llama-embed.service" "$CONFIG_HOME/systemd/user/llama-embed.service"; then
        say "==> [2/4] Managed embedding service update detected; upgrading in-place"
        NEED_EMBED_INSTALL=1
      else
        say "==> [2/4] Managed embedding service on :38080 already up to date"
      fi
    else
      say "==> [2/4] Existing external embedding service on :38080 detected; preserving it"
    fi
  else
    NEED_EMBED_INSTALL=1
  fi

  if (( NEED_EMBED_INSTALL )); then
    say "==> [2/4] Installing/upgrading llama-server + Qwen3-Embedding-0.6B into $DATA_HOME"
    if systemd_ready; then
      run systemctl --user stop llama-embed.service >/dev/null 2>&1 || true
    fi
    run mkdir -p "$DATA_HOME/models" "$CONFIG_HOME/systemd/user"
    run rm -rf "$DATA_HOME/llama.cpp"
    run cp -a "$SRC/bin/llama.cpp" "$DATA_HOME/llama.cpp"
    run rm -rf "$DATA_HOME/models/qwen3-embed"
    run cp -a "$SRC/models/qwen3-embed" "$DATA_HOME/models/qwen3-embed"
    run cp -a "$SRC/config/llama-embed.service" "$CONFIG_HOME/systemd/user/llama-embed.service"
    INSTALLED_EMBED="true"

    if (( ! NO_SERVICE )); then
      if systemd_ready; then
        run systemctl --user daemon-reload
        run systemctl --user enable llama-embed.service
        run systemctl --user restart llama-embed.service
        if (( ! DRY )); then
          for _ in $(seq 1 60); do
            if curl -fsS http://127.0.0.1:38080/health >/dev/null 2>&1; then
              EMBED_UP=1
              break
            fi
            sleep 0.5
          done
        fi
        if command -v loginctl >/dev/null 2>&1; then
          run loginctl enable-linger "$USER" >/dev/null 2>&1 || true
        fi
      else
        say "    [warn] systemd --user unavailable; start manually with 'bash $SRC/run-embed.sh'"
      fi
    fi
  fi
else
  say "==> [2/4] Skipping embedding install (--no-embed)"
fi

say "==> [3/4] Installing/upgrading portable CPython 3.12, uv, and offline agent-brain venv"
APP_DIR="$DATA_HOME/agent-brain"
UV_LOCAL="$APP_DIR/bin/uv"
PY_LOCAL_DIR="$APP_DIR/python"
VENV_DIR="$APP_DIR/venv"
CLI_BIN="$HOME/.local/bin/agent-brain"
BM_BIN="$HOME/.local/bin/basic-memory"
BM_ALIAS="$HOME/.local/bin/bm"

run mkdir -p "$APP_DIR/bin" "$PY_LOCAL_DIR" "$HOME/.local/bin"
if ((DRY)); then
  say "[dry-run] atomic update $UV_LOCAL"
else
  cp -a "$SRC/bin/uv" "$UV_LOCAL.tmp.$$"
  chmod +x "$UV_LOCAL.tmp.$$"
  mv -f "$UV_LOCAL.tmp.$$" "$UV_LOCAL"
fi
PY_BIN="$PY_LOCAL_DIR/cpython-3.12/bin/python3.12"
if ((DRY)); then
  say "[dry-run] tar -xzf $SRC/python/cpython-3.12-linux-x86_64.tar.gz -> atomic swap $PY_LOCAL_DIR/cpython-3.12"
else
  PY_STAGE="$PY_LOCAL_DIR/.cpython-3.12.stage.$$"
  rm -rf "$PY_STAGE" "$PY_LOCAL_DIR/.cpython-3.12.old.$$"
  mkdir -p "$PY_STAGE"
  tar -xzf "$SRC/python/cpython-3.12-linux-x86_64.tar.gz" -C "$PY_STAGE"
  if [[ -d "$PY_LOCAL_DIR/cpython-3.12" ]]; then
    mv "$PY_LOCAL_DIR/cpython-3.12" "$PY_LOCAL_DIR/.cpython-3.12.old.$$"
  fi
  mv "$PY_STAGE/cpython-3.12" "$PY_LOCAL_DIR/cpython-3.12"
  rm -rf "$PY_STAGE" "$PY_LOCAL_DIR/.cpython-3.12.old.$$"
fi

if ((DRY)); then
  say "[dry-run] $UV_LOCAL in-place upgrade or recreate $VENV_DIR from $SRC/wheels"
else
  HOT_OK=0
  if [[ -x "$VENV_DIR/bin/python" ]] && "$VENV_DIR/bin/python" -c "import sys; raise SystemExit(0 if sys.version_info[:2] == (3, 12) else 1)" >/dev/null 2>&1; then
    if "$UV_LOCAL" pip install --offline --no-index --find-links "$SRC/wheels" --python "$VENV_DIR/bin/python" --upgrade --reinstall-package agent-brain agent-brain; then
      HOT_OK=1
    fi
  fi
  if (( ! HOT_OK )); then
    rm -rf "$VENV_DIR"
    "$UV_LOCAL" venv --no-python-downloads --python "$PY_BIN" "$VENV_DIR"
    "$UV_LOCAL" pip install --offline --no-index --find-links "$SRC/wheels" --python "$VENV_DIR/bin/python" agent-brain
  fi
fi
run ln -sf "$VENV_DIR/bin/agent-brain" "$CLI_BIN"
run ln -sf "$VENV_DIR/bin/basic-memory" "$BM_BIN"
run ln -sf "$VENV_DIR/bin/bm" "$BM_ALIAS"

RC_FILES=("$HOME/.bashrc" "$HOME/.profile")
if command -v zsh >/dev/null 2>&1 || [[ -f "$HOME/.zshrc" ]]; then
  RC_FILES+=("$HOME/.zshrc")
fi
for RC_FILE in "${RC_FILES[@]}"; do
  grep -qF "# >>> agent-brain >>>" "$RC_FILE" 2>/dev/null && continue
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

say "==> [4/4] Converging vault, Basic Memory, and agent integrations"
SET_PAIRS=()
((NO_HOOKS)) && SET_PAIRS+=(agents.hooks=false)
((NO_RULES)) && SET_PAIRS+=(agents.rules=false)
((KEEP_OMP_MEMORY)) && SET_PAIRS+=(agents.disable_omp_builtin_memory=false)
if ((${#SET_PAIRS[@]})) && (( ! DRY )); then
  "$CLI_BIN" config set --no-apply "${SET_PAIRS[@]}" >/dev/null
fi

FIX_ARGS=(--fix --no-check --installed-embed-service "$INSTALLED_EMBED")
[[ -n "$DATA_DIR" ]] && FIX_ARGS+=(--data-dir "$DATA_DIR")
[[ -n "$AGENTS" ]] && FIX_ARGS+=(--agents "$AGENTS")
((DRY)) && FIX_ARGS+=(--dry-run)
if ((DRY)) && [[ ! -x "$CLI_BIN" ]]; then
  say "[dry-run] $CLI_BIN doctor ${FIX_ARGS[*]}"
else
  "$CLI_BIN" doctor "${FIX_ARGS[@]}"
fi
INSTALL_EOF
chmod +x "$STAGE/install.sh"

cat > "$STAGE/uninstall.sh" <<'UNINSTALL_EOF'
#!/usr/bin/env bash
# Offline bundle uninstaller.
set -euo pipefail

STATE_HOME="${XDG_STATE_HOME:-$HOME/.local/state}"
STATE_FILE="$STATE_HOME/agent-brain/state.json"
CLI_BIN="$HOME/.local/bin/agent-brain"
REMOVE_EMBED=0
KEEP_EMBED=0
PASSTHROUGH=()

while (($#)); do
  case "$1" in
    --remove-embed) REMOVE_EMBED=1; PASSTHROUGH+=("$1"); shift ;;
    --keep-embed) KEEP_EMBED=1; shift ;;
    *) PASSTHROUGH+=("$1"); shift ;;
  esac
done

PY_CHECK="$(command -v python3 || true)"
DATA_HOME="${XDG_DATA_HOME:-$HOME/.local/share}"
for cand in "$DATA_HOME/agent-brain/venv/bin/python" "$DATA_HOME/agent-brain/python/cpython-3.12/bin/python3.12"; do
  [[ -x "$cand" ]] && { PY_CHECK="$cand"; break; }
done

if (( ! REMOVE_EMBED && ! KEEP_EMBED )) && [[ -f "$STATE_FILE" && -n "$PY_CHECK" ]]; then
  if "$PY_CHECK" -c "import json,pathlib,sys; d=json.loads(pathlib.Path(sys.argv[1]).read_text()); sys.exit(0 if d.get('installed_embed_service') else 1)" "$STATE_FILE" 2>/dev/null; then
    PASSTHROUGH+=(--remove-embed)
  fi
fi

[[ -x "$CLI_BIN" ]] || { echo "agent-brain is not installed at $CLI_BIN" >&2; exit 1; }
exec "$CLI_BIN" uninstall "${PASSTHROUGH[@]}"
UNINSTALL_EOF
chmod +x "$STAGE/uninstall.sh"

cat > "$STAGE/doctor.sh" <<'DOCTOR_EOF'
#!/usr/bin/env bash
set -euo pipefail
exec "$HOME/.local/bin/agent-brain" doctor "$@"
DOCTOR_EOF
chmod +x "$STAGE/doctor.sh"

cat > "$STAGE/README.md" <<'README_EOF'
# Agent Brain 离线一键部署包

内网 / 离线环境全量部署包，包含：
- `bin/llama.cpp/llama-server` + `models/qwen3-embed/Qwen3-Embedding-0.6B-Q8_0.gguf`（1024 维中英混合本地语义模型）
- `bin/uv` + `python/cpython-3.12-linux-x86_64.tar.gz` + `wheels/`（`agent-brain` 与 `basic-memory` 全量离线 `.whl` 依赖）
- `install.sh` / `uninstall.sh` / `doctor.sh` / `run-embed.sh`

## 1. 环境要求
- x86_64 Linux（glibc >= 2.34，如 Ubuntu 22.04+ / Debian 12+ / RHEL 9+ / Arch；CPU 支持 AVX2）
- 内存建议 >= 2 GiB 空闲（`llama-server` 约 333–540 MB）
- 端口 `127.0.0.1:38080` 未被冲突程序占用（若已有运行服务会自动复用）

## 2. 离线安装与体检
```bash
tar -xzf agent-brain-bundle-*.tar.gz
cd agent-brain-bundle
bash install.sh
agent-brain doctor
```
常用参数：
- `--data-dir <path>`：自定义纯文本记忆与 Skill 数据仓路径（默认 `~/agent-brain`）
- `--no-service`：无 `systemd --user`（如容器）时跳过服务注册，改用 `bash run-embed.sh` 前台启动
- `--agents antigravity,claude`：仅接入指定 Agent

## 3. 卸载
```bash
# 默认保留数据仓，并将用户自定义全局 Skill 实体拷贝回 ~/.agents/skills/ 等标准目录
bash uninstall.sh

# 如需连同数据仓与本地索引彻底清除：
bash uninstall.sh --purge-data --remove-embed
```
README_EOF

echo "==> [6/6] Generating SHA256SUMS and packing $OUTPUT"
(
  cd "$STAGE"
  sha256sum \
    bin/llama.cpp/llama-server \
    bin/uv \
    models/qwen3-embed/Qwen3-Embedding-0.6B-Q8_0.gguf \
    python/cpython-3.12-linux-x86_64.tar.gz \
    config/llama-embed.service \
    install.sh \
    uninstall.sh \
    doctor.sh \
    run-embed.sh > SHA256SUMS
)
mkdir -p "$(dirname "$OUTPUT")"
tar -czf "$OUTPUT" -C "$WORK_DIR" agent-brain-bundle
sha256sum "$OUTPUT" > "${OUTPUT}.sha256"
ls -lh "$OUTPUT"
echo "Built offline bundle: $OUTPUT"
