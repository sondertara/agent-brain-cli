"""4-tier project root and Unicode-safe slug resolution (Git & non-Git directories)."""

from __future__ import annotations

import re
import shutil
from pathlib import Path

from .config import AppConfig
from .core.env import RuntimeEnv, read_json_dict, write_json_atomic, write_text_atomic


VCS_MARKERS = (".git", ".hg", ".jj", ".svn")
AGENT_MARKERS = (".agents", ".agent", ".claude")


def excluded_roots(env: RuntimeEnv | None = None) -> set[Path]:
    runtime = env or RuntimeEnv.from_system()
    roots = {Path("/"), Path("/tmp")}
    try:
        roots.add(Path("/tmp").resolve())
    except OSError:
        pass
    try:
        roots.add(runtime.home.resolve())
    except OSError:
        pass
    return roots


def sanitize_slug(name: str) -> str:
    cleaned = re.sub(r'[\s/\\:*?"<>|\x00-\x1f]+', "-", name.strip())
    cleaned = re.sub(r"-{2,}", "-", cleaned).strip("-.")
    if not cleaned or cleaned in {".", "..", "_template"}:
        raise ValueError(f"Invalid project slug derived from {name!r}")
    return cleaned


def load_projects_map(env: RuntimeEnv | None = None) -> dict[str, str]:
    runtime = env or RuntimeEnv.from_system()
    raw = read_json_dict(runtime.projects_file)
    return {str(k): str(v) for k, v in raw.items()}


def save_projects_map(
    mapping: dict[str, str],
    *,
    env: RuntimeEnv | None = None,
    dry_run: bool = False,
) -> None:
    if dry_run:
        return
    runtime = env or RuntimeEnv.from_system()
    write_json_atomic(runtime.projects_file, dict(sorted(mapping.items())))


def _match_bound_project(start: Path, mapping: dict[str, str]) -> tuple[str, Path] | None:
    try:
        resolved = start.resolve()
    except OSError:
        resolved = start

    best_path: Path | None = None
    best_slug: str | None = None
    for bound_str, slug in mapping.items():
        bound = Path(bound_str)
        if resolved == bound or resolved.is_relative_to(bound):
            if best_path is None or len(bound.parts) > len(best_path.parts):
                best_path = bound
                best_slug = slug
    if best_path is not None and best_slug is not None:
        return best_slug, best_path
    return None


def _walk_up_for_markers(start: Path, markers: tuple[str, ...], excluded: set[Path]) -> Path | None:
    try:
        cur = start.resolve()
    except OSError:
        cur = start
    if cur.is_file():
        cur = cur.parent

    while True:
        if cur in excluded:
            return None
        for marker in markers:
            if (cur / marker).exists():
                return cur
        if cur.parent == cur:
            return None
        cur = cur.parent


def _lookup_existing_project_index(projects_dir: Path, slug: str) -> tuple[str, Path] | None:
    if not projects_dir.is_dir():
        return None
    direct = projects_dir / slug / "index.md"
    if direct.is_file():
        return slug, direct
    target_lower = slug.lower()
    try:
        for entry in sorted(projects_dir.iterdir()):
            if not entry.is_dir() or entry.name.startswith("_"):
                continue
            if entry.name.lower() == target_lower:
                idx = entry / "index.md"
                if idx.is_file():
                    return entry.name, idx
    except OSError:
        return None
    return None


def resolve_project(
    cwd: Path | None,
    workspace_paths: list[str] | None,
    projects_dir: Path,
    *,
    env: RuntimeEnv | None = None,
) -> tuple[str, Path] | None:
    """Resolve active project index using 4-tier fallback without requiring Git."""
    runtime = env or RuntimeEnv.from_system()
    excluded = excluded_roots(runtime)
    mapping = load_projects_map(runtime)

    starts: list[Path] = []
    if cwd is not None:
        starts.append(cwd)
    for ws in workspace_paths or []:
        ws_path = runtime.expand_path(ws)
        if ws_path not in starts:
            starts.append(ws_path)

    # Tier 1: Longest-prefix match in local projects.json bindings
    for st in starts:
        bound = _match_bound_project(st, mapping)
        if bound is not None:
            slug, _ = bound
            found = _lookup_existing_project_index(projects_dir, slug)
            if found is not None:
                return found

    # Tier 2: Walk up for .agents / .agent / .claude marker
    for st in starts:
        root = _walk_up_for_markers(st, AGENT_MARKERS, excluded)
        if root is not None:
            try:
                found = _lookup_existing_project_index(projects_dir, sanitize_slug(root.name))
                if found is not None:
                    return found
            except ValueError:
                pass

    # Tier 3: Walk up for VCS root (.git, .hg, .jj, .svn)
    for st in starts:
        root = _walk_up_for_markers(st, VCS_MARKERS, excluded)
        if root is not None:
            try:
                found = _lookup_existing_project_index(projects_dir, sanitize_slug(root.name))
                if found is not None:
                    return found
            except ValueError:
                pass

    # Tier 4: Explicit workspace root or cwd basename fallback
    for st in starts:
        try:
            resolved = st.resolve()
        except OSError:
            resolved = st
        if resolved in excluded:
            continue
        try:
            found = _lookup_existing_project_index(projects_dir, sanitize_slug(resolved.name))
            if found is not None:
                return found
        except ValueError:
            pass

    return None


def _detect_root_for_init(target: Path, excluded: set[Path]) -> Path:
    resolved = target.resolve()
    if resolved in excluded:
        raise ValueError(f"Refusing to bind root/home/tmp directory as a project: {resolved}")
    return resolved


def init_project(
    cfg: AppConfig,
    target_dir: str | None,
    slug_override: str | None,
    *,
    env: RuntimeEnv | None = None,
    dry_run: bool = False,
) -> tuple[str, Path]:
    runtime = env or RuntimeEnv.from_system()
    raw_target = runtime.expand_path(target_dir) if target_dir else Path.cwd()
    if not raw_target.exists():
        raise FileNotFoundError(f"Target directory does not exist: {raw_target}")
    if not raw_target.is_dir():
        raise NotADirectoryError(f"Target path is not a directory: {raw_target}")

    excluded = excluded_roots(runtime)
    root_dir = _detect_root_for_init(raw_target, excluded)
    if target_dir is None:
        vcs_root = _walk_up_for_markers(root_dir, VCS_MARKERS, excluded)
        if vcs_root is not None:
            root_dir = vcs_root

    slug = sanitize_slug(slug_override or root_dir.name)
    data_dir = cfg.storage.resolved_data_dir(runtime)
    proj_mem_dir = data_dir / "memory" / "projects" / slug
    template_dir = runtime.assets_dir / "vault_skeleton" / "memory" / "projects" / "_template"
    global_index = data_dir / "memory" / "global" / "index.md"

    if proj_mem_dir.exists():
        print(f"Project memory already exists: {proj_mem_dir}")
    else:
        print(f"Creating project memory: {proj_mem_dir}")
        if not dry_run:
            proj_mem_dir.mkdir(parents=True, exist_ok=True)
            for tmpl in sorted(template_dir.glob("*.md")):
                text = tmpl.read_text(encoding="utf-8").replace("<Project Name>", slug)
                if tmpl.name == "index.md":
                    text = text.replace(
                        "**仓库路径 / 技术栈**：待补充",
                        f"**仓库路径 / 技术栈**：`{root_dir}`",
                    )
                write_text_atomic(proj_mem_dir / tmpl.name, text)

    pointer = f"- [[projects/{slug}/index]] — `{root_dir}`"
    if global_index.is_file():
        gi_text = global_index.read_text(encoding="utf-8")
        if f"projects/{slug}/index" not in gi_text:
            print(f"Registering pointer in {global_index}")
            if not dry_run:
                sep = "" if gi_text.endswith("\n") else "\n"
                write_text_atomic(global_index, f"{gi_text}{sep}{pointer}\n")

    mapping = load_projects_map(runtime)
    mapping[str(root_dir)] = slug
    save_projects_map(mapping, env=runtime, dry_run=dry_run)
    print(f"Bound path {root_dir} -> projects/{slug}")

    if not dry_run and runtime.bm_bin.is_file():
        from .backends.basic_memory import BasicMemoryClient

        BasicMemoryClient(runtime).reindex_search_quiet(dry_run=dry_run)

    return slug, proj_mem_dir


def list_projects(cfg: AppConfig, *, env: RuntimeEnv | None = None) -> list[dict[str, object]]:
    runtime = env or RuntimeEnv.from_system()
    data_dir = cfg.storage.resolved_data_dir(runtime)
    projects_dir = data_dir / "memory" / "projects"
    mapping = load_projects_map(runtime)

    paths_by_slug: dict[str, list[str]] = {}
    for p_str, slug in mapping.items():
        paths_by_slug.setdefault(slug, []).append(p_str)

    slugs: set[str] = set(paths_by_slug.keys())
    if projects_dir.is_dir():
        for entry in projects_dir.iterdir():
            if entry.is_dir() and not entry.name.startswith("_"):
                slugs.add(entry.name)

    rows: list[dict[str, object]] = []
    for slug in sorted(slugs):
        mem_dir = projects_dir / slug
        rows.append(
            {
                "slug": slug,
                "has_memory": (mem_dir / "index.md").is_file(),
                "bound_paths": sorted(paths_by_slug.get(slug, [])),
            }
        )
    return rows


def remove_project(
    cfg: AppConfig,
    target: str,
    *,
    env: RuntimeEnv | None = None,
    purge: bool = False,
    dry_run: bool = False,
) -> None:
    runtime = env or RuntimeEnv.from_system()
    mapping = load_projects_map(runtime)
    candidate_path: str | None = None
    p = runtime.expand_path(target)
    if p.exists() or target.startswith(("/", "~", ".")):
        try:
            candidate_path = str(p.resolve())
        except OSError:
            candidate_path = str(p)

    removed_bindings: list[tuple[str, str]] = []
    new_mapping: dict[str, str] = {}
    affected_slugs: set[str] = set()

    for bound_path, slug in mapping.items():
        if (candidate_path and bound_path == candidate_path) or slug == target:
            removed_bindings.append((bound_path, slug))
            affected_slugs.add(slug)
        else:
            new_mapping[bound_path] = slug

    if not candidate_path:
        affected_slugs.add(target)

    if removed_bindings:
        save_projects_map(new_mapping, env=runtime, dry_run=dry_run)
        for bp, sl in removed_bindings:
            print(f"Unbound {bp} (slug={sl})")
    else:
        print(f"No local path binding matched {target!r}")

    if purge:
        data_dir = cfg.storage.resolved_data_dir(runtime)
        global_index = data_dir / "memory" / "global" / "index.md"
        for slug in sorted(affected_slugs):
            if slug == "_template":
                continue
            proj_mem_dir = data_dir / "memory" / "projects" / slug
            if proj_mem_dir.is_dir():
                if not dry_run:
                    shutil.rmtree(proj_mem_dir)
                print(f"Purged project memory directory: {proj_mem_dir}")
            if global_index.is_file():
                lines = global_index.read_text(encoding="utf-8").splitlines(keepends=True)
                filtered = [ln for ln in lines if f"projects/{slug}/index" not in ln]
                if len(filtered) != len(lines):
                    if not dry_run:
                        write_text_atomic(global_index, "".join(filtered))
                    print(f"Removed pointer for {slug} from {global_index}")
