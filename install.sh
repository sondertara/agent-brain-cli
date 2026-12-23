#!/usr/bin/env bash
# Agent Brain v2 online/local installer & uninstaller.
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/sondertara/agent-brain-cli/main/install.sh | bash
#   curl -fsSL https://raw.githubusercontent.com/sondertara/agent-brain-cli/main/install.sh | bash -s -- --uninstall [--purge-data]
#   bash install.sh [options]
#
# Options:
#   --uninstall             Uninstall agent-brain (also supports leading `uninstall` arg)
#   --version <tag>         GitHub Release tag to download (default: latest)
#   --repo <owner/repo>     GitHub repository for release downloads (default: sondertara/agent-brain-cli)
#   --binary <path>         Install from an existing local agent-brain binary
#   --data-dir <dir>        Pure-text data vault path (default: ~/agent-brain)
#   --agents <csv>          Comma-separated agents or 'auto' (default: auto)
#   --purge-data            (with --uninstall) Delete data_dir vault
#   --unlink-skills         (with --uninstall) Unlink custom user skills instead of materializing
#   --no-restore-omp        (with --uninstall) Keep current omp settings
#   --dry-run               Print planned actions without modifying disk
#   -h, --help              Show this help
set -euo pipefail

DATA_HOME="${XDG_DATA_HOME:-$HOME/.local/share}"
CONFIG_HOME="${XDG_CONFIG_HOME:-$HOME/.config}"
STATE_HOME="${XDG_STATE_HOME:-$HOME/.local/state}"

REPO="${AGENT_BRAIN_REPO:-sondertara/agent-brain-cli}"
VERSION="latest"
LOCAL_BIN=""
DATA_DIR=""
AGENTS=""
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
    --version) VERSION="${2:?missing version}"; shift 2 ;;
    --repo) REPO="${2:?missing owner/repo}"; shift 2 ;;
    --binary) LOCAL_BIN="${2:?missing binary path}"; shift 2 ;;
    --data-dir) DATA_DIR="${2:?missing dir}"; shift 2 ;;
    --agents) AGENTS="${2:?missing agents}"; shift 2 ;;
    --dry-run) DRY=1; UNINSTALL_ARGS+=("$1"); shift ;;
    --purge-data|--unlink-skills|--no-restore-omp)
      UNINSTALL_ARGS+=("$1"); shift ;;
    -h|--help) sed -n '2,20p' "$0"; exit 0 ;;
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

if ((UNINSTALL_MODE)); then
  if [[ -x "$CLI_BIN" ]]; then
    exec "$CLI_BIN" uninstall "${UNINSTALL_ARGS[@]}"
  fi
  say "agent-brain binary not found at $CLI_BIN; cleaning residual runtime files..."
  run rm -f "$CLI_BIN" "$HOME/.local/bin/basic-memory" "$HOME/.local/bin/bm"
  run rm -rf "$CONFIG_HOME/agent-brain" "$STATE_HOME/agent-brain" "$DATA_HOME/agent-brain"
  say "Cleanup complete."
  exit 0
fi

detect_arch() {
  local m
  m="$(uname -m)"
  case "$m" in
    x86_64|amd64) echo "amd64" ;;
    aarch64|arm64) echo "arm64" ;;
    *) echo "Unsupported architecture: $m" >&2; exit 1 ;;
  esac
}

detect_os() {
  local s
  s="$(uname -s | tr '[:upper:]' '[:lower:]')"
  case "$s" in
    linux|darwin) echo "$s" ;;
    *) echo "Unsupported OS: $s" >&2; exit 1 ;;
  esac
}

SELF_DIR=""
if [[ -n "${BASH_SOURCE[0]:-}" && -f "${BASH_SOURCE[0]:-}" ]]; then
  SELF_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
fi

TMP_DIR=""
cleanup() {
  if [[ -n "$TMP_DIR" && -d "$TMP_DIR" ]]; then
    rm -rf "$TMP_DIR"
  fi
}
trap cleanup EXIT

OS="$(detect_os)"
ARCH="$(detect_arch)"
STAGE_BIN=""

if [[ -n "$LOCAL_BIN" ]]; then
  [[ -f "$LOCAL_BIN" ]] || { echo "Error: --binary not found: $LOCAL_BIN" >&2; exit 1; }
  STAGE_BIN="$LOCAL_BIN"
elif [[ -n "$SELF_DIR" && -f "$SELF_DIR/go.mod" && -f "$SELF_DIR/cmd/agent-brain/main.go" ]]; then
  if ! command -v go >/dev/null 2>&1; then
    export PATH="$HOME/.local/bin:/usr/local/go/bin:$PATH"
  fi
  command -v go >/dev/null 2>&1 || { echo "Error: Go toolchain not found to build from local source. Install Go or pass --binary." >&2; exit 1; }
  TMP_DIR="$(mktemp -d /tmp/agent-brain-install.XXXXXX)"
  STAGE_BIN="$TMP_DIR/agent-brain"
  say "==> Building static agent-brain v2 binary from local checkout ($SELF_DIR)"
  if ((DRY)); then
    say "[dry-run] (cd $SELF_DIR && CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o $STAGE_BIN ./cmd/agent-brain)"
  else
    (cd "$SELF_DIR" && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "$STAGE_BIN" ./cmd/agent-brain)
  fi
else
  command -v curl >/dev/null 2>&1 || { echo "Error: curl is required for release download." >&2; exit 1; }
  TMP_DIR="$(mktemp -d /tmp/agent-brain-install.XXXXXX)"
  STAGE_BIN="$TMP_DIR/agent-brain"
  ASSET="agent-brain-bundle-${OS}-${ARCH}.tar.gz"
  if [[ "$VERSION" == "latest" ]]; then
    BASE_URL="https://github.com/${REPO}/releases/latest/download"
  else
    BASE_URL="https://github.com/${REPO}/releases/download/${VERSION}"
  fi
  URL="${BASE_URL}/${ASSET}"
  SUMS_URL="${BASE_URL}/SHA256SUMS"
  say "==> Downloading $ASSET ($VERSION) from $REPO"
  if ((DRY)); then
    say "[dry-run] curl -fsSL $URL -o $TMP_DIR/$ASSET && tar -xzf -> $STAGE_BIN"
  else
    curl -fsSL --retry 3 "$URL" -o "$TMP_DIR/$ASSET"
    if curl -fsSL --retry 2 "$SUMS_URL" -o "$TMP_DIR/SHA256SUMS" 2>/dev/null; then
      EXPECTED="$(awk -v f="$ASSET" '$2 == f || $2 == ("*" f) {print $1; exit}' "$TMP_DIR/SHA256SUMS")"
      ACTUAL="$(sha256sum "$TMP_DIR/$ASSET" | awk '{print $1}')"
      if [[ -n "$EXPECTED" && "$EXPECTED" != "$ACTUAL" ]]; then
        echo "Error: SHA-256 mismatch for $ASSET (expected $EXPECTED, got $ACTUAL)" >&2
        exit 1
      fi
      say "    [ok] SHA-256 verified"
    fi
    tar -xzf "$TMP_DIR/$ASSET" -C "$TMP_DIR" "agent-brain-bundle/bin/agent-brain"
    mv -f "$TMP_DIR/agent-brain-bundle/bin/agent-brain" "$STAGE_BIN"
  fi
fi

say "==> Installing static binary to $CLI_BIN"
run mkdir -p "$HOME/.local/bin"
if ((DRY)); then
  say "[dry-run] install -m 0755 $STAGE_BIN $CLI_BIN"
else
  rm -f "$CLI_BIN.tmp.$$"
  cp -f "$STAGE_BIN" "$CLI_BIN.tmp.$$"
  chmod 0755 "$CLI_BIN.tmp.$$"
  mv -f "$CLI_BIN.tmp.$$" "$CLI_BIN"
fi

# Clean legacy v1 Python runtime remnants if present (vault ~/agent-brain is untouched).
for legacy in "$HOME/.local/bin/basic-memory" "$HOME/.local/bin/bm"; do
  if [[ -L "$legacy" ]]; then
    say "==> Removing legacy v1 symlink $legacy"
    run rm -f "$legacy"
  fi
done
if [[ -d "$DATA_HOME/agent-brain/venv" || -d "$DATA_HOME/agent-brain/python" ]]; then
  say "==> Removing legacy v1 Python runtime under $DATA_HOME/agent-brain"
  run rm -rf "$DATA_HOME/agent-brain/venv" "$DATA_HOME/agent-brain/python" "$DATA_HOME/agent-brain/bin"
fi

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
[[ -n "$AGENTS" ]] && FIX_ARGS+=(--agents "$AGENTS")
((DRY)) && FIX_ARGS+=(--dry-run)

if ((DRY)) && [[ ! -x "$CLI_BIN" ]]; then
  say "[dry-run] $CLI_BIN doctor ${FIX_ARGS[*]}"
else
  "$CLI_BIN" doctor "${FIX_ARGS[@]}"
fi
