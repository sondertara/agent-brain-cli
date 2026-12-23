#!/usr/bin/env bash
# Build a tiny, zero-dependency static offline bundle for Agent Brain v2.
# Works on any Linux distro (including Kylin V10 / glibc 2.31, CentOS/RHEL 7+, Alpine, Ubuntu, Arch).
# Usage:
#   bash scripts/build-offline-bundle.sh [--arch amd64|arm64] [--output <tar.gz>]
set -euo pipefail

REPO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ARCH="amd64"
OUTPUT=""
WORK_DIR=""

while (($#)); do
  case "$1" in
    --arch) ARCH="${2:?missing arch}"; shift 2 ;;
    --output) OUTPUT="${2:?missing path}"; shift 2 ;;
    --work-dir) WORK_DIR="${2:?missing path}"; shift 2 ;;
    -h|--help) sed -n '2,5p' "$0"; exit 0 ;;
    *) echo "Unknown option: $1" >&2; exit 2 ;;
  esac
done

case "$ARCH" in
  amd64|arm64) ;;
  *) echo "Unsupported --arch '$ARCH' (expected amd64 or arm64)" >&2; exit 2 ;;
esac

if [[ -z "$OUTPUT" ]]; then
  OUTPUT="$REPO_DIR/dist/agent-brain-bundle-$(date +%Y%m%d)-linux-${ARCH}.tar.gz"
fi

if ! command -v go >/dev/null 2>&1; then
  export PATH="$HOME/.local/bin:/usr/local/go/bin:$PATH"
fi
command -v go >/dev/null 2>&1 || { echo "Error: Go toolchain not found." >&2; exit 1; }

cleanup() {
  if [[ -z "${KEEP_WORK:-}" && -n "${TMP_WORK:-}" && -d "$TMP_WORK" ]]; then
    rm -rf "$TMP_WORK"
  fi
}
trap cleanup EXIT

if [[ -z "$WORK_DIR" ]]; then
  TMP_WORK="$(mktemp -d /tmp/agent-brain-bundle-build.XXXXXX)"
  WORK_DIR="$TMP_WORK"
fi

STAGE="$WORK_DIR/agent-brain-bundle"
rm -rf "$STAGE"
mkdir -p "$STAGE/bin"

echo "==> [1/3] Building static agent-brain binary (linux/${ARCH}, CGO_ENABLED=0)"
(
  cd "$REPO_DIR"
  CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" \
    go build -trimpath -ldflags="-s -w" -o "$STAGE/bin/agent-brain" ./cmd/agent-brain
)
chmod 0755 "$STAGE/bin/agent-brain"
file "$STAGE/bin/agent-brain"
ls -lh "$STAGE/bin/agent-brain"

echo "==> [2/3] Generating offline install.sh, uninstall.sh, doctor.sh, README.md, V2_MIGRATION_FOR_AGENTS.md"
cp -f "$REPO_DIR/docs/V2_MIGRATION_FOR_AGENTS.md" "$STAGE/V2_MIGRATION_FOR_AGENTS.md"
cat > "$STAGE/install.sh" <<'INSTALL_EOF'
#!/usr/bin/env bash
# Air-gapped offline installer & uninstaller for Agent Brain v2.
# Usage:
#   bash install.sh [options]
#   bash install.sh --uninstall [--purge-data]
#
# Options:
#   --uninstall           Uninstall agent-brain (delegates to uninstall.sh)
#   --data-dir <dir>      Pure-text data vault path (default: ~/agent-brain)
#   --agents <csv>        Comma-separated agents or 'auto' (default: auto)
#   --no-hooks            Disable SessionStart hook registration in config.toml
#   --no-rules            Disable global rule block injection in config.toml
#   --keep-omp-memory     Keep omp built-in memory.backend / autolearn enabled
#   --skip-checksum       Skip SHA256SUMS verification
#   --dry-run             Print planned actions without modifying disk
#   -h, --help            Show this help
set -euo pipefail

SRC="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DATA_HOME="${XDG_DATA_HOME:-$HOME/.local/share}"
CLI_BIN="$HOME/.local/bin/agent-brain"

DATA_DIR=""
AGENTS=""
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
    --no-hooks) NO_HOOKS=1; shift ;;
    --no-rules) NO_RULES=1; shift ;;
    --keep-omp-memory) KEEP_OMP_MEMORY=1; shift ;;
    --skip-checksum) SKIP_CHECKSUM=1; shift ;;
    --dry-run) DRY=1; UNINSTALL_ARGS+=("$1"); shift ;;
    --purge-data|--unlink-skills|--no-restore-omp) UNINSTALL_ARGS+=("$1"); shift ;;
    -h|--help) sed -n '2,16p' "$0"; exit 0 ;;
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
  say "==> [1/3] Verifying bundle checksums"
  (cd "$SRC" && sha256sum -c SHA256SUMS)
fi

say "==> [2/3] Installing static binary to $CLI_BIN"
run mkdir -p "$HOME/.local/bin"
if ((DRY)); then
  say "[dry-run] atomic copy $SRC/bin/agent-brain -> $CLI_BIN"
else
  cp -f "$SRC/bin/agent-brain" "$CLI_BIN.tmp.$$"
  chmod 0755 "$CLI_BIN.tmp.$$"
  mv -f "$CLI_BIN.tmp.$$" "$CLI_BIN"
fi

# Clean legacy v1 Python runtime remnants if upgrading from v1.
for legacy in "$HOME/.local/bin/basic-memory" "$HOME/.local/bin/bm"; do
  [[ -L "$legacy" ]] && run rm -f "$legacy"
done
if [[ -d "$DATA_HOME/agent-brain/venv" || -d "$DATA_HOME/agent-brain/python" ]]; then
  run rm -rf "$DATA_HOME/agent-brain/venv" "$DATA_HOME/agent-brain/python" "$DATA_HOME/agent-brain/bin"
fi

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

say "==> [3/3] Converging vault, FTS5 index, and agent integrations"
SET_PAIRS=()
((NO_HOOKS)) && SET_PAIRS+=(agents.hooks=false)
((NO_RULES)) && SET_PAIRS+=(agents.rules=false)
((KEEP_OMP_MEMORY)) && SET_PAIRS+=(agents.disable_omp_builtin_memory=false)
if ((${#SET_PAIRS[@]})) && (( ! DRY )); then
  "$CLI_BIN" config set --no-apply "${SET_PAIRS[@]}" >/dev/null
fi

FIX_ARGS=(--fix --no-check)
[[ -n "$DATA_DIR" ]] && FIX_ARGS+=(--data-dir "$DATA_DIR")
[[ -n "$AGENTS" ]] && FIX_ARGS+=(--agents "$AGENTS")
((DRY)) && FIX_ARGS+=(--dry-run)
if ((DRY)) && [[ ! -x "$CLI_BIN" ]]; then
  say "[dry-run] $CLI_BIN doctor ${FIX_ARGS[*]}"
else
  "$CLI_BIN" doctor "${FIX_ARGS[@]}"
fi
INSTALL_EOF
chmod 0755 "$STAGE/install.sh"

cat > "$STAGE/uninstall.sh" <<'UNINSTALL_EOF'
#!/usr/bin/env bash
set -euo pipefail
CLI_BIN="$HOME/.local/bin/agent-brain"
[[ -x "$CLI_BIN" ]] || { echo "agent-brain is not installed at $CLI_BIN" >&2; exit 1; }
exec "$CLI_BIN" uninstall "$@"
UNINSTALL_EOF
chmod 0755 "$STAGE/uninstall.sh"

cat > "$STAGE/doctor.sh" <<'DOCTOR_EOF'
#!/usr/bin/env bash
set -euo pipefail
exec "$HOME/.local/bin/agent-brain" doctor "$@"
DOCTOR_EOF
chmod 0755 "$STAGE/doctor.sh"

cat > "$STAGE/README.md" <<'README_EOF'
# Agent Brain v2 离线一键部署包

零外部依赖的纯静态单二进制离线包（`CGO_ENABLED=0`，内嵌纯 Go SQLite FTS5，无需 Python、无需 `llama-server`、无 glibc 版本门槛）：
- `bin/agent-brain`（静态可执行文件，支持麒麟 V10 / glibc 2.31 及任意 Linux 发行版）
- `install.sh` / `uninstall.sh` / `doctor.sh` / `SHA256SUMS`
- `V2_MIGRATION_FOR_AGENTS.md`（供内网 Agent 直接执行的 v1 → v2 宿主清理与 `~/agent-brain` 资产转换手册）

## 1. 离线安装与体检
```bash
tar -xzf agent-brain-bundle-*.tar.gz
cd agent-brain-bundle
bash install.sh
agent-brain doctor
```
常用参数：
- `--data-dir <path>`：自定义纯文本记忆与 Skill 数据仓路径（默认 `~/agent-brain`）
- `--agents antigravity,claude`：仅接入指定 Agent

## 2. 内网存量 `~/agent-brain` 资产转换（交给 Agent 执行）
若内网机器原本跑过 v1，可直接把随包附带的 `V2_MIGRATION_FOR_AGENTS.md` 交给任意已接入的 Coding Agent 执行：
```text
请阅读 agent-brain-bundle/V2_MIGRATION_FOR_AGENTS.md，按 Step 1 到 Step 5 逐步检查并转换本机环境与 ~/agent-brain 记忆资产，完成后给出核验结果。
```

## 3. 卸载
```bash
# 默认保留 ~/agent-brain 纯文本数据仓，并将用户自定义全局 Skill 实体拷贝回标准目录
bash uninstall.sh

# 如需连同数据仓一起彻底清除：
bash uninstall.sh --purge-data
```
README_EOF

echo "==> [3/3] Generating SHA256SUMS and packing $OUTPUT"
(
  cd "$STAGE"
  sha256sum bin/agent-brain install.sh uninstall.sh doctor.sh V2_MIGRATION_FOR_AGENTS.md > SHA256SUMS
)
mkdir -p "$(dirname "$OUTPUT")"
tar -czf "$OUTPUT" -C "$WORK_DIR" agent-brain-bundle
sha256sum "$OUTPUT" > "${OUTPUT}.sha256"
ls -lh "$OUTPUT"
echo "Built offline bundle: $OUTPUT"
