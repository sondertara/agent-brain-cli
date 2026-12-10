"""Scoped observation-level hybrid recall engine (SQLite + sqlite-vec + lexical fallback)."""

from __future__ import annotations

import hashlib
import json
import math
import os
import re
import sqlite3
import struct
import subprocess
import time
import urllib.request
from collections import Counter
from dataclasses import dataclass, field
from pathlib import Path

from .config import AppConfig, load_config
from .core.env import RuntimeEnv
from .project import VCS_MARKERS, excluded_roots, resolve_project

TRIVIAL_PROMPTS = frozenset(
    {
        "开始",
        "开始吧",
        "继续",
        "好的",
        "好",
        "嗯",
        "确认",
        "可以",
        "行",
        "没问题",
        "谢谢",
        "谢了",
        "收到",
        "你好",
        "您好",
        "嗨",
        "在吗",
        "测试",
        "再试一次",
        "运行测试",
        "提交吧",
        "push下吧",
        "ok",
        "okay",
        "yes",
        "yep",
        "go",
        "proceed",
        "continue",
        "push",
        "done",
        "thanks",
        "thank you",
        "lgtm",
        "hello",
        "hi",
        "hey",
        "yo",
        "ping",
        "/compact",
        "/handoff",
    }
)

_ASCII_STOPWORDS = frozenset(
    {
        # paths / extensions / generic repo dirs
        "home", "sondertara", "user", "users", "workspace", "docs", "doc", "reference", "src", "pkg",
        "internal", "cmd", "main", "test", "tests", "testing", "spec", "lib", "bin", "opt", "var",
        "tmp", "etc", "usr", "dev", "prod", "dist", "out", "build", "builds", "scripts", "script",
        "assets", "static", "public", "web", "app", "apps", "core", "base", "common", "utils", "util",
        "helper", "helpers", "types", "models", "model", "config", "configs", "settings", "setting",
        "md", "txt", "json", "jsonc", "toml", "yaml", "yml", "xml", "csv", "log", "logs", "tar", "gz",
        "zip", "tgz", "whl", "py", "go", "ts", "tsx", "js", "jsx", "mjs", "cjs", "css", "scss", "html",
        "htm", "vue", "sql", "sh", "bash", "zsh", "env", "lock", "bak", "orig", "localhost",
        # English function words & common dev verbs/nouns
        "the", "and", "for", "with", "this", "that", "from", "into", "onto", "over", "under", "about",
        "when", "where", "what", "which", "while", "after", "before", "between", "without", "within",
        "have", "has", "had", "will", "would", "should", "could", "must", "need", "needs", "make",
        "file", "files", "code", "path", "paths", "line", "lines", "dir", "dirs", "folder", "root",
        "use", "used", "using", "run", "runs", "running", "check", "checks", "fix", "fixes", "fixed",
        "add", "added", "update", "updated", "read", "write", "edit", "delete", "remove", "removed",
        "clean", "create", "init", "list", "show", "get", "set", "put", "post", "load", "save", "open",
        "close", "start", "stop", "reset", "retry", "sync", "async", "wait", "send", "call", "pass",
        "fail", "error", "errors", "err", "warn", "info", "debug", "trace", "print", "parse", "format",
        "data", "type", "name", "names", "value", "values", "item", "items", "key", "keys", "map",
        "array", "slice", "string", "number", "bool", "boolean", "object", "struct", "class", "func",
        "function", "method", "module", "package", "import", "export", "return", "param", "params",
        "arg", "args", "flag", "flags", "option", "options", "default", "status", "state", "result",
        "output", "input", "event", "events", "handler", "handle", "hook", "hooks", "plugin", "plugins",
        "tool", "tools", "skill", "skills", "agent", "agents", "brain", "memory", "memories", "recall",
        "antigravity", "claude", "codex", "cursor", "omp", "opencode", "hello", "hey",
        "note", "notes", "domain", "domains", "project", "projects", "playbook", "playbooks",
        "pitfall", "pitfalls", "decision", "decisions", "session", "sessions", "context", "prompt",
        "local", "remote", "global", "server", "servers", "service", "services", "client", "clients",
        "api", "cli", "mcp", "http", "https", "url", "urls", "port", "host", "auth", "token", "cache",
        "store", "storage", "db", "database", "table", "index", "query", "queue", "stream", "worker",
        "thread", "lock", "mutex", "race", "time", "timeout", "timer", "limit", "count", "size",
        "mode", "version", "release", "bundle", "install", "uninstall", "upgrade", "deploy", "git",
        "github", "repo", "branch", "commit", "push", "pull", "merge", "diff", "patch", "true", "false",
        "null", "none", "todo", "bug", "issue", "feature", "refactor", "style", "ui", "ux", "form",
        "page", "view", "panel", "modal", "button", "link", "text", "icon", "font", "color", "theme",
        "action", "actions", "adapter", "adapters", "address", "adopt", "allow", "block", "change",
        "changes", "clear", "copy", "custom", "detail", "details", "disable", "enable", "enabled",
        "entry", "entries", "exec", "exit", "extra", "field", "fields", "filter", "first", "force",
        "full", "group", "header", "headers", "image", "images", "inline", "keep", "label", "last",
        "layer", "level", "match", "message", "messages", "meta", "mount", "move", "next", "node",
        "only", "order", "other", "owner", "part", "parts", "plain", "prefix", "prev", "probe",
        "process", "profile", "proxy", "pure", "raw", "ready", "record", "records", "render", "reply",
        "request", "response", "restore", "role", "route", "routes", "rule", "rules", "safe", "sample",
        "scan", "schema", "scope", "search", "section", "select", "setup", "share", "shared", "shell",
        "short", "single", "skip", "slug", "sort", "source", "split", "stack", "stage", "step", "steps",
        "strip", "sub", "summary", "support", "switch", "system", "target", "targets", "task", "tasks",
        "temp", "template", "term", "terminal", "title", "track", "tree", "trim", "turn", "turns",
        "unit", "valid", "verify", "watch", "window", "work", "wrap", "wrapper", "zero",
    }
)

_ZH_FILLER_BIGRAMS = frozenset(
    {
        "请评", "评审", "这个", "方案", "问题", "设计", "修改", "帮我", "一下", "如何", "怎么", "可以",
        "需要", "应该", "什么", "没有", "已经", "一个", "我们", "你的", "现在", "看看", "识别", "潜在",
        "实施", "确认", "检查", "这里", "那个", "为什么", "因为", "如果", "或者", "以及", "顺便", "删掉",
        "没用", "局部", "变量", "函数", "方法", "模块", "文件", "目录", "代码", "逻辑", "接口", "参数",
        "返回", "状态", "错误", "处理", "增加", "添加", "删除", "更新", "重命", "命名", "拆成", "两个",
        "保持", "保留", "职责", "单一", "最佳", "这套", "玩法", "是否", "希望", "出现", "达到", "目标",
        "反而", "带来", "负担", "情况", "优化", "重构", "调整", "修复", "排查", "原因", "报错", "异常",
        "日志", "打印", "超时", "重试", "配置", "设置", "启动", "停止", "运行", "执行", "调用", "读取",
        "写入", "读写", "单元", "测试", "一组", "并发", "列表", "字段", "类型", "结构", "对象", "实现",
        "支持", "使用", "通过", "进行", "当前", "直接", "默认", "自动", "手动", "所有", "全部", "部分",
    }
)

_OBS_LINE_RE = re.compile(r"^\s*-\s*\[([^\]]+)\]\s*(.+?)\s*$")
_ASCII_TOKEN_RE = re.compile(r"[A-Za-z0-9][A-Za-z0-9._-]*[A-Za-z0-9]|[A-Za-z0-9]{2,}")
_HAN_RUN_RE = re.compile(r"[\u4e00-\u9fff]{2,}")
_PUNCT_STRIP_RE = re.compile(r"^[\s.,!?;:，。！？；：'\"`]+|[\s.,!?;:，。！？；：'\"`]+$")
_PATH_SPAN_RE = re.compile(r"(?:~|/|\./|\.\./)[A-Za-z0-9._/-]+")
_UNIT_NUM_RE = re.compile(r"^\d+(?:[._-]\d+)*(?:ms|s|m|h|d|b|kb|mb|gb|tb|px|rem|em|vh|vw|x\d+)?$")
_DATE_STAMP_RE = re.compile(r"20\d{6}")
_UUID_RE = re.compile(r"\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b", re.IGNORECASE)
_HEX_CHARS = frozenset("0123456789abcdef")
_PATH_EXTS = (
    ".tar.gz", ".tar.xz", ".tar.zst", ".tgz", ".zip", ".whl", ".md",
    ".json", ".jsonc", ".toml", ".yaml", ".yml", ".go", ".py", ".ts", ".js",
)

MAX_DOMAIN_ATTACH = 4
MAX_RECALL_CHARS = 1400
MAX_CROSS_PROJECT_HITS = 2
SCORE_DROPOFF_MAX = 0.16


@dataclass(frozen=True)
class ObservationRecord:
    """Single atomic fact parsed from Basic Memory SQLite or Markdown."""

    obs_id: str
    db_obs_id: int | None
    file_path: str
    category: str
    content: str
    title: str = ""


@dataclass(frozen=True)
class RecallHit:
    """Scored observation selected for prompt injection or inspection."""

    obs_id: str
    file_path: str
    category: str
    content: str
    scope: str
    cosine: float
    lex_score: float
    score: float
    rare_terms: list[str]
    reason: str

    def to_dict(self) -> dict[str, object]:
        return {
            "obs_id": self.obs_id,
            "file_path": self.file_path,
            "category": self.category,
            "content": self.content,
            "scope": self.scope,
            "cosine": round(self.cosine, 4),
            "lex_score": round(self.lex_score, 3),
            "score": round(self.score, 4),
            "rare_terms": self.rare_terms,
            "reason": self.reason,
        }


@dataclass(frozen=True)
class RecallResult:
    """Output of a single scoped observation recall pass."""

    hits: list[RecallHit]
    elapsed_ms: float
    used_vector: bool
    current_project: str | None
    sync_triggered: bool
    skipped_reason: str = ""
    candidates_considered: int = 0
    filtered_out: list[dict[str, object]] = field(default_factory=list)


def make_obs_id(file_path: str, category: str, content: str) -> str:
    digest = hashlib.sha1(f"{file_path}\n{category}\n{content}".encode("utf-8")).hexdigest()[:12]
    return f"{file_path}#{digest}"


def parse_frontmatter(text: str) -> tuple[dict[str, object], str]:
    """Parse minimal YAML frontmatter (scalars and string lists) using stdlib only."""
    if not text.startswith("---"):
        return {}, text
    lines = text.splitlines(keepends=True)
    if not lines or lines[0].strip() != "---":
        return {}, text
    end_idx = None
    for idx in range(1, len(lines)):
        if lines[idx].strip() == "---":
            end_idx = idx
            break
    if end_idx is None:
        return {}, text

    meta: dict[str, object] = {}
    current_list_key: str | None = None
    for raw in lines[1:end_idx]:
        stripped = raw.strip()
        if not stripped or stripped.startswith("#"):
            continue
        if stripped.startswith("- ") and current_list_key is not None:
            val = stripped[2:].strip().strip("\"'")
            if val:
                lst = meta.setdefault(current_list_key, [])
                if isinstance(lst, list):
                    lst.append(val)
            continue
        current_list_key = None
        if ":" not in stripped:
            continue
        key, val = stripped.split(":", 1)
        key = key.strip()
        val = val.strip()
        if not val:
            meta[key] = []
            current_list_key = key
        elif val.startswith("[") and val.endswith("]"):
            inner = val[1:-1].strip()
            meta[key] = [item.strip().strip("\"'") for item in inner.split(",") if item.strip()] if inner else []
        else:
            meta[key] = val.strip("\"'")

    body = "".join(lines[end_idx + 1 :]).lstrip("\r\n")
    return meta, body


def strip_relations_section(body: str) -> str:
    """Drop trailing `## Relations` metadata block so injected notes stay compact."""
    out: list[str] = []
    for line in body.splitlines():
        if line.strip().lower() == "## relations":
            break
        out.append(line)
    return "\n".join(out).strip()


def _candidate_workspace_roots(start_dirs: list[Path], excluded: set[Path]) -> list[Path]:
    roots: list[Path] = []
    for st in start_dirs:
        try:
            cur = st.resolve()
        except OSError:
            cur = st
        if cur.is_file():
            cur = cur.parent
        if cur not in excluded and cur not in roots:
            roots.append(cur)
        # Walk up to nearest VCS marker if nested inside a repository.
        probe = cur
        while True:
            if probe in excluded:
                break
            if any((probe / m).exists() for m in VCS_MARKERS):
                if probe not in roots:
                    roots.append(probe)
                break
            if probe.parent == probe:
                break
            probe = probe.parent
    return roots


def _pattern_matches_root(root: Path, pattern: str) -> bool:
    if ":" in pattern:
        rel_path, substr = pattern.split(":", 1)
        target = root / rel_path
        if not target.is_file():
            return False
        try:
            with target.open("r", encoding="utf-8", errors="ignore") as fh:
                chunk = fh.read(65536)
            return substr.lower() in chunk.lower()
        except OSError:
            return False
    return (root / pattern).exists()


def match_domain_files(
    data_dir: Path,
    start_dirs: list[Path],
    *,
    excluded: set[Path] | None = None,
    limit: int = MAX_DOMAIN_ATTACH,
) -> list[tuple[str, Path]]:
    """Deterministically attach `domains/*.md` whose `match_files:` matches workspace files."""
    domains_dir = data_dir / "memory" / "domains"
    if not domains_dir.is_dir() or not start_dirs:
        return []
    excl = excluded if excluded is not None else excluded_roots()
    roots = _candidate_workspace_roots(start_dirs, excl)
    if not roots:
        return []

    matched: list[tuple[str, Path]] = []
    for path in sorted(domains_dir.glob("*.md")):
        try:
            meta, _ = parse_frontmatter(path.read_text(encoding="utf-8"))
        except OSError:
            continue
        rules = meta.get("match_files")
        if not isinstance(rules, list) or not rules:
            continue
        if any(_pattern_matches_root(root, str(rule)) for root in roots for rule in rules if str(rule).strip()):
            matched.append((f"domains/{path.name}", path))
            if len(matched) >= limit:
                break
    return matched


def is_trivial_prompt(query: str) -> bool:
    """Fast check (<1ms) skipping empty, confirmation-only, or contentless prompts."""
    stripped = _PUNCT_STRIP_RE.sub("", query.strip())
    if not stripped:
        return True
    low = stripped.lower()
    if low in TRIVIAL_PROMPTS:
        return True
    has_ascii_tech = any(len(tok) >= 3 and tok.lower() not in _ASCII_STOPWORDS for tok in _ASCII_TOKEN_RE.findall(low))
    if len(stripped) < 6 and not has_ascii_tech:
        return True
    return False


def maybe_trigger_background_sync(
    data_dir: Path,
    env: RuntimeEnv,
    *,
    allow_sync: bool = True,
) -> bool:
    """Detect newer vault Markdown edits vs `memory.db` and launch non-blocking reindex."""
    if not allow_sync or not env.bm_bin.is_file():
        return False
    mem_dir = data_dir / "memory"
    db_file = env.bm_db_file
    if not mem_dir.is_dir() or not db_file.is_file():
        return False

    db_mtime_ns = 0
    for cand in (db_file, Path(f"{db_file}-wal")):
        try:
            st = cand.stat()
            if st.st_mtime_ns > db_mtime_ns:
                db_mtime_ns = st.st_mtime_ns
        except OSError:
            pass

    md_mtime_ns = 0
    try:
        for md in mem_dir.rglob("*.md"):
            try:
                st = md.stat()
                if st.st_mtime_ns > md_mtime_ns:
                    md_mtime_ns = st.st_mtime_ns
            except OSError:
                continue
    except OSError:
        return False

    if md_mtime_ns <= db_mtime_ns + 1_000_000_000:
        return False

    stamp = env.state_dir / "bg_reindex.stamp"
    now = time.time()
    try:
        if stamp.is_file() and (now - stamp.stat().st_mtime) < 30.0:
            return False
        stamp.parent.mkdir(parents=True, exist_ok=True)
        stamp.write_text(str(int(now)), encoding="utf-8")
    except OSError:
        pass

    sub_env = dict(os.environ)
    sub_env.update(env.environ)
    sub_env["HOME"] = str(env.home)
    sub_env["BASIC_MEMORY_NO_PROMOS"] = "1"
    try:
        subprocess.Popen(
            [str(env.bm_bin), "reindex", "--project", "brain"],
            env=sub_env,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
            start_new_session=True,
        )
        return True
    except OSError:
        return False


def _should_skip_file(file_path: str) -> bool:
    norm = file_path.replace("\\", "/").lstrip("/")
    if norm.startswith("core/") or norm.startswith("projects/_"):
        return True
    if norm.endswith("/README.md") or norm == "README.md":
        return True
    return False


def _load_observations_from_fs(data_dir: Path) -> list[ObservationRecord]:
    mem_dir = data_dir / "memory"
    if not mem_dir.is_dir():
        return []
    records: list[ObservationRecord] = []
    for folder in ("domains", "playbooks", "projects"):
        base = mem_dir / folder
        if not base.is_dir():
            continue
        for md in sorted(base.rglob("*.md")):
            rel = md.relative_to(mem_dir).as_posix()
            if _should_skip_file(rel):
                continue
            try:
                raw = md.read_text(encoding="utf-8")
            except OSError:
                continue
            meta, body = parse_frontmatter(raw)
            title = str(meta.get("title") or md.stem)
            for line in body.splitlines():
                m = _OBS_LINE_RE.match(line)
                if not m:
                    continue
                cat, content = m.group(1).strip(), m.group(2).strip()
                records.append(
                    ObservationRecord(
                        obs_id=make_obs_id(rel, cat, content),
                        db_obs_id=None,
                        file_path=rel,
                        category=cat,
                        content=content,
                        title=title,
                    )
                )
    return records


def _connect_db_readonly(db_path: Path) -> sqlite3.Connection:
    try:
        return sqlite3.connect(f"file:{db_path}?mode=ro", uri=True, timeout=0.5)
    except sqlite3.Error:
        conn = sqlite3.connect(str(db_path), timeout=0.5)
        conn.execute("PRAGMA query_only = ON")
        return conn


def _query_embedding(query: str, cfg: AppConfig, env: RuntimeEnv) -> list[float] | None:
    if cfg.embedding.provider not in {"openai", "litellm"} or not cfg.embedding.api_base:
        return None
    url = cfg.embedding.api_base.rstrip("/") + "/embeddings"
    api_key = env.environ.get(cfg.embedding.api_key_env, "") if cfg.embedding.api_key_env else cfg.embedding.api_key
    prompt = f"{cfg.embedding.query_prefix}{query}" if cfg.embedding.query_prefix else query
    payload = json.dumps({"input": prompt, "model": cfg.embedding.model}).encode("utf-8")
    headers = {"Content-Type": "application/json"}
    if api_key:
        headers["Authorization"] = f"Bearer {api_key}"
    req = urllib.request.Request(url, data=payload, headers=headers, method="POST")
    try:
        with urllib.request.urlopen(req, timeout=0.8) as resp:
            parsed = json.loads(resp.read().decode("utf-8"))
            vec = parsed["data"][0]["embedding"]
            if isinstance(vec, list) and vec:
                return [float(x) for x in vec]
    except Exception:
        return None
    return None


def _load_db_observations_and_vectors(
    query: str,
    cfg: AppConfig,
    env: RuntimeEnv,
) -> tuple[list[ObservationRecord], dict[int, float], bool] | None:
    db_path = env.bm_db_file
    if not db_path.is_file():
        return None
    try:
        conn = _connect_db_readonly(db_path)
    except sqlite3.Error:
        return None

    try:
        rows = conn.execute(
            """
            SELECT o.id, o.category, o.content, ent.file_path, COALESCE(ent.title, '')
            FROM observation o
            JOIN entity ent ON ent.id = o.entity_id
            """
        ).fetchall()
        records: list[ObservationRecord] = []
        for oid, cat, content, fp, title in rows:
            fp_norm = str(fp).replace("\\", "/")
            if _should_skip_file(fp_norm):
                continue
            records.append(
                ObservationRecord(
                    obs_id=make_obs_id(fp_norm, str(cat or "note"), str(content)),
                    db_obs_id=int(oid),
                    file_path=fp_norm,
                    category=str(cat or "note"),
                    content=str(content),
                    title=str(title),
                )
            )
        if not records:
            return None

        cos_by_obs: dict[int, float] = {}
        used_vector = False
        emb = _query_embedding(query, cfg, env)
        if emb is not None:
            try:
                import sqlite_vec  # type: ignore

                conn.enable_load_extension(True)
                sqlite_vec.load(conn)
                blob = struct.pack(f"{len(emb)}f", *emb)
                vrows = conn.execute(
                    """
                    SELECT e.distance, c.source_type, c.source_row_id
                    FROM search_vector_embeddings e
                    JOIN search_vector_chunks c ON c.rowid = e.rowid
                    WHERE e.embedding MATCH ? AND k = 60
                    ORDER BY e.distance
                    """,
                    (blob,),
                ).fetchall()
                used_vector = True
                for dist, src_type, src_row_id in vrows:
                    if src_type != "observation" or src_row_id is None:
                        continue
                    cos = 1.0 - (float(dist) * float(dist)) / 2.0
                    prev = cos_by_obs.get(int(src_row_id))
                    if prev is None or cos > prev:
                        cos_by_obs[int(src_row_id)] = cos
            except Exception:
                used_vector = False
                cos_by_obs.clear()

        return records, cos_by_obs, used_vector
    except sqlite3.Error:
        return None
    finally:
        conn.close()


def _strip_path_dirs(text: str) -> str:
    """Replace path-like spans with their bare basename so parent dirs (e.g. `storage`) do not leak."""
    def _repl(m: re.Match[str]) -> str:
        raw = m.group(0).rstrip("/")
        if raw.startswith("--"):
            return raw
        base = raw.rsplit("/", 1)[-1]
        low = base.lower()
        for ext in _PATH_EXTS:
            if low.endswith(ext):
                base = base[: -len(ext)]
                break
        return f" {base} "

    return _PATH_SPAN_RE.sub(_repl, text)


def _is_hex_hash(tok: str) -> bool:
    """Return True for hex digest/ID chunks (>=6 hex chars containing both digits and a-f)."""
    return (
        len(tok) >= 6
        and all(c in _HEX_CHARS for c in tok)
        and any(c.isdigit() for c in tok)
        and any("a" <= c <= "f" for c in tok)
    )


def _is_tech_entity(tok: str) -> bool:
    if tok in _ASCII_STOPWORDS or len(tok) < 3 or _UNIT_NUM_RE.match(tok) or _is_hex_hash(tok):
        return False
    if sum(1 for c in tok if "a" <= c <= "z") < 2:
        return False
    parts = [p for p in re.split(r"[-_.]+", tok) if p]
    return any(
        p not in _ASCII_STOPWORDS
        and not _UNIT_NUM_RE.match(p)
        and not _DATE_STAMP_RE.fullmatch(p)
        and not _is_hex_hash(p)
        for p in parts
    )


def _extract_ascii_tokens(text: str, *, exclude: set[str] | None = None) -> tuple[set[str], set[str]]:
    """Return `(normal_tokens, tech_entities)` after stripping directory prefixes and boilerplate."""
    excl = exclude or set()
    cleaned_text = _UUID_RE.sub(" ", _strip_path_dirs(text.lower()))
    normal: set[str] = set()
    tech: set[str] = set()
    for raw in _ASCII_TOKEN_RE.findall(cleaned_text):
        cleaned = raw.strip("._-")
        if (
            len(cleaned) < 2
            or cleaned in _ASCII_STOPWORDS
            or cleaned in excl
            or cleaned.isdigit()
            or _DATE_STAMP_RE.fullmatch(cleaned)
            or _is_hex_hash(cleaned)
        ):
            continue
        normal.add(cleaned)
        if _is_tech_entity(cleaned):
            tech.add(cleaned)
        if "-" in cleaned or "_" in cleaned:
            for part in re.split(r"[-_]+", cleaned):
                if (
                    len(part) >= 3
                    and part not in _ASCII_STOPWORDS
                    and part not in excl
                    and not part.isdigit()
                    and not _DATE_STAMP_RE.fullmatch(part)
                    and not _is_hex_hash(part)
                ):
                    normal.add(part)
                    if len(part) >= 4 and _is_tech_entity(part):
                        tech.add(part)
    return normal, tech


def _extract_zh_bigrams(text: str) -> set[str]:
    bigrams: set[str] = set()
    for run in _HAN_RUN_RE.findall(text):
        for i in range(len(run) - 1):
            bg = run[i : i + 2]
            if bg not in _ZH_FILLER_BIGRAMS:
                bigrams.add(bg)
    return bigrams


def _scope_for_file(file_path: str, current_project: str | None) -> tuple[str, str]:
    """Return `(scope_kind, display_scope)` for `global`, `active_project`, or `other_project`."""
    if file_path.startswith("projects/"):
        parts = file_path.split("/", 2)
        slug = parts[1] if len(parts) > 1 else ""
        if current_project and slug.lower() == current_project.lower():
            return "active_project", f"project:{slug}"
        return "other_project", f"cross-project:{slug}"
    return "global", "global"


def recall_observations(
    query: str,
    *,
    cwd: Path | None = None,
    workspace_paths: list[str] | None = None,
    exclude_files: set[str] | None = None,
    exclude_ids: set[str] | None = None,
    limit: int = 3,
    allow_sync: bool = True,
    env: RuntimeEnv | None = None,
    cfg: AppConfig | None = None,
) -> RecallResult:
    """Run fast scoped observation-level recall (hybrid vector+lexical or lexical fallback)."""
    t0 = time.perf_counter()
    runtime = env or RuntimeEnv.from_system()
    app_cfg = cfg or load_config(env=runtime)
    data_dir = app_cfg.storage.resolved_data_dir(runtime)

    proj_match = resolve_project(cwd, workspace_paths, data_dir / "memory" / "projects", env=runtime)
    current_project = proj_match[0] if proj_match is not None else None

    if is_trivial_prompt(query):
        return RecallResult(
            hits=[],
            elapsed_ms=(time.perf_counter() - t0) * 1000,
            used_vector=False,
            current_project=current_project,
            sync_triggered=False,
            skipped_reason="trivial_prompt",
        )

    sync_triggered = maybe_trigger_background_sync(data_dir, runtime, allow_sync=allow_sync)
    loaded = _load_db_observations_and_vectors(query, app_cfg, runtime)
    if loaded is not None:
        records, cos_by_obs, used_vector = loaded
    else:
        records = _load_observations_from_fs(data_dir)
        cos_by_obs = {}
        used_vector = False

    if not records:
        return RecallResult(
            hits=[],
            elapsed_ms=(time.perf_counter() - t0) * 1000,
            used_vector=used_vector,
            current_project=current_project,
            sync_triggered=sync_triggered,
            skipped_reason="no_observations",
        )

    slug_tokens = _extract_ascii_tokens(current_project)[0] if current_project else set()
    q_ascii, q_tech = _extract_ascii_tokens(query, exclude=slug_tokens)
    q_zh = _extract_zh_bigrams(query)

    # Precompute document frequencies on title + observation content for IDF and rare-term detection.
    ascii_df: Counter[str] = Counter()
    zh_df: Counter[str] = Counter()
    obs_tokens: list[tuple[set[str], set[str], set[str]]] = []
    for rec in records:
        text = f"{rec.title} {rec.content}".strip()
        a_set, t_set = _extract_ascii_tokens(text, exclude=slug_tokens)
        z_set = _extract_zh_bigrams(rec.content)
        obs_tokens.append((a_set, t_set, z_set))
        for tok in a_set:
            ascii_df[tok] += 1
        for bg in z_set:
            zh_df[bg] += 1

    n_docs = len(records)
    rare_query_terms = {tok for tok in q_tech if 0 < ascii_df[tok] <= 6}

    excl_files = exclude_files or set()
    excl_ids = exclude_ids or set()

    passed_hits: list[RecallHit] = []
    filtered_out: list[dict[str, object]] = []
    considered = 0
    zh_damp = math.sqrt(6.0 / len(q_zh)) if len(q_zh) > 6 else 1.0

    for rec, (a_set, t_set, z_set) in zip(records, obs_tokens):
        if rec.file_path in excl_files or rec.obs_id in excl_ids:
            continue
        considered += 1
        scope_kind, scope_label = _scope_for_file(rec.file_path, current_project)

        matched_ascii = sorted(q_ascii & a_set)
        matched_zh = sorted(q_zh & z_set)
        rare_hits = sorted(rare_query_terms & t_set)

        lex_ascii = 0.0
        for tok in matched_ascii:
            df = ascii_df[tok]
            idf = math.log((n_docs + 1.0) / (df + 0.5))
            lex_ascii += max(0.2, idf) * (1.8 if len(tok) >= 4 else 1.1)
        lex_zh = 0.0
        for bg in matched_zh:
            df = zh_df[bg]
            idf = math.log((n_docs + 1.0) / (df + 0.5))
            lex_zh += max(0.1, idf) * 0.55
        lex_score = lex_ascii + lex_zh * zh_damp

        cos = cos_by_obs.get(rec.db_obs_id, 0.0) if rec.db_obs_id is not None else 0.0

        ok = False
        reason = ""
        scope_boost = 0.0
        if scope_kind == "global":
            if used_vector and cos >= 0.55:
                ok, reason = True, "vector_high"
            elif used_vector and cos >= 0.48 and (lex_ascii >= 2.2 or lex_score >= 3.2):
                ok, reason = True, "hybrid_match"
            elif rare_hits and (not used_vector or cos >= 0.42):
                ok, reason = True, f"rare_term({','.join(rare_hits)})"
            elif not used_vector and (lex_ascii >= 2.5 or lex_score >= 4.0):
                ok, reason = True, "lexical_fallback"
        elif scope_kind == "active_project":
            scope_boost = 0.04
            if used_vector and cos >= 0.53:
                ok, reason = True, "project_vector"
            elif used_vector and cos >= 0.46 and (lex_ascii >= 2.0 or lex_score >= 2.8):
                ok, reason = True, "project_hybrid"
            elif rare_hits and (not used_vector or cos >= 0.40):
                ok, reason = True, f"project_rare({','.join(rare_hits)})"
            elif not used_vector and (lex_ascii >= 2.2 or lex_score >= 3.4):
                ok, reason = True, "project_lexical_fallback"
        else:
            # Strict cross-project gate: requires rare technical entity + strong vector or lexical corroboration.
            if rare_hits and ((used_vector and cos >= 0.44) or (not used_vector and lex_ascii >= 1.8)):
                ok, reason = True, f"cross_project_rare({','.join(rare_hits)})"

        total_score = cos + min(lex_score * 0.04, 0.28) + scope_boost
        if ok:
            passed_hits.append(
                RecallHit(
                    obs_id=rec.obs_id,
                    file_path=rec.file_path,
                    category=rec.category,
                    content=rec.content,
                    scope=scope_label,
                    cosine=cos,
                    lex_score=lex_score,
                    score=total_score,
                    rare_terms=rare_hits,
                    reason=reason,
                )
            )
        elif cos >= 0.42 or lex_score >= 2.2:
            filtered_out.append(
                {
                    "file_path": rec.file_path,
                    "scope": scope_label,
                    "cosine": round(cos, 4),
                    "lex_score": round(lex_score, 3),
                    "rare_terms": rare_hits,
                    "preview": rec.content[:80],
                }
            )

    passed_hits.sort(key=lambda h: (h.score, h.lex_score, h.cosine), reverse=True)

    selected: list[RecallHit] = []
    cross_count = 0
    used_chars = 0
    top_score = passed_hits[0].score if passed_hits else 0.0
    for hit in passed_hits:
        if selected and (top_score - hit.score > SCORE_DROPOFF_MAX) and hit.cosine < 0.56:
            continue
        if hit.scope.startswith("cross-project:") and cross_count >= MAX_CROSS_PROJECT_HITS:
            continue
        line_cost = len(hit.scope) + len(hit.file_path) + len(hit.category) + len(hit.content) + 16
        if selected and (used_chars + line_cost > MAX_RECALL_CHARS):
            continue
        selected.append(hit)
        used_chars += line_cost
        if hit.scope.startswith("cross-project:"):
            cross_count += 1
        if len(selected) >= max(1, limit):
            break

    elapsed_ms = (time.perf_counter() - t0) * 1000
    filtered_out.sort(key=lambda x: (float(x["cosine"]), float(x["lex_score"])), reverse=True)
    return RecallResult(
        hits=selected,
        elapsed_ms=elapsed_ms,
        used_vector=used_vector,
        current_project=current_project,
        sync_triggered=sync_triggered,
        candidates_considered=considered,
        filtered_out=filtered_out[:5],
    )


def format_recall_block(result: RecallResult, data_dir: Path) -> str:
    """Format recalled observations into a compact `<agent-brain-recall>` prompt block."""
    if not result.hits:
        return ""
    lines = ['<agent-brain-recall mode="scoped-hybrid">']
    for h in result.hits:
        lines.append(f"- [{h.scope} | {h.file_path}] ({h.category}) {h.content}")
    lines.append("</agent-brain-recall>")
    lines.append(
        f"Recalled automatically ({result.elapsed_ms:.0f}ms). Use `read_file` on `{data_dir / 'memory'}` paths only if full context/playbook details are needed."
    )
    return "\n".join(lines)
