package project

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/sondertara/agent-brain-cli/internal/assets"
	"github.com/sondertara/agent-brain-cli/internal/config"
	"github.com/sondertara/agent-brain-cli/internal/vault"
)

var (
	VCSMarkers   = []string{".git", ".hg", ".jj", ".svn"}
	AgentMarkers = []string{".agents", ".agent", ".claude"}
	badSlugRe    = regexp.MustCompile(`[\s/\\:*?"<>|\x00-\x1f]+`)
	multiDashRe  = regexp.MustCompile(`-{2,}`)
)

// Match represents a resolved project directory and its repo root (if any).
type Match struct {
	Slug     string
	MemDir   string
	RepoRoot string
}

// Info describes a registered project for `project list` / `status`.
type Info struct {
	Slug       string   `json:"slug"`
	HasMemory  bool     `json:"has_memory"`
	BoundPaths []string `json:"bound_paths"`
}

func ExcludedRoots(env *config.RuntimeEnv) map[string]bool {
	roots := map[string]bool{
		"/":    true,
		"/tmp": true,
	}
	if r, err := filepath.EvalSymlinks("/tmp"); err == nil {
		roots[r] = true
	}
	if env != nil && env.Home != "" {
		roots[filepath.Clean(env.Home)] = true
		if r, err := filepath.EvalSymlinks(env.Home); err == nil {
			roots[r] = true
		}
	}
	return roots
}

func SanitizeSlug(name string) (string, error) {
	cleaned := badSlugRe.ReplaceAllString(strings.TrimSpace(name), "-")
	cleaned = multiDashRe.ReplaceAllString(cleaned, "-")
	cleaned = strings.Trim(cleaned, "-.")
	if cleaned == "" || cleaned == "." || cleaned == ".." || cleaned == "_template" {
		return "", fmt.Errorf("invalid project slug derived from %q", name)
	}
	return cleaned, nil
}

func LoadProjectsMap(env *config.RuntimeEnv) map[string]string {
	raw, err := config.ReadJSONMap(env.ProjectsFile())
	if err != nil {
		return map[string]string{}
	}
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			out[k] = s
		}
	}
	return out
}

func SaveProjectsMap(env *config.RuntimeEnv, mapping map[string]string, dryRun bool) error {
	if dryRun {
		return nil
	}
	return config.WriteJSONAtomic(env.ProjectsFile(), mapping, 0o600)
}

func resolveClean(p string) string {
	if p == "" {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = filepath.Clean(p)
	}
	if r, err := filepath.EvalSymlinks(abs); err == nil {
		return r
	}
	return abs
}

func isWithin(path, base string) bool {
	if path == base {
		return true
	}
	rel, err := filepath.Rel(base, path)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func walkUpForMarkers(start string, markers []string, excluded map[string]bool) string {
	cur := resolveClean(start)
	if st, err := os.Stat(cur); err == nil && !st.IsDir() {
		cur = filepath.Dir(cur)
	}
	for {
		if excluded[cur] {
			return ""
		}
		for _, m := range markers {
			if _, err := os.Stat(filepath.Join(cur, m)); err == nil {
				return cur
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		cur = parent
	}
}

func lookupExistingProjectDir(projectsDir, slug string) (string, string) {
	if _, err := os.Stat(projectsDir); err != nil {
		return "", ""
	}
	direct := filepath.Join(projectsDir, slug)
	if hasMarkdown(direct) && !strings.HasPrefix(slug, "_") {
		return slug, direct
	}
	entries, err := os.ReadDir(projectsDir)
	if err != nil {
		return "", ""
	}
	for _, ent := range entries {
		if !ent.IsDir() || strings.HasPrefix(ent.Name(), "_") {
			continue
		}
		if strings.EqualFold(ent.Name(), slug) {
			cand := filepath.Join(projectsDir, ent.Name())
			if hasMarkdown(cand) {
				return ent.Name(), cand
			}
		}
	}
	return "", ""
}

func hasMarkdown(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".md") {
			return true
		}
	}
	return false
}

// Resolve finds the active project using 4-tier fallback without requiring Git.
func Resolve(cwd string, workspacePaths []string, dataDir string, env *config.RuntimeEnv) *Match {
	projectsDir := filepath.Join(dataDir, "memory", "projects")
	excluded := ExcludedRoots(env)
	mapping := LoadProjectsMap(env)

	var starts []string
	addStart := func(p string) {
		if strings.TrimSpace(p) == "" {
			return
		}
		exp := p
		if env != nil {
			exp = env.ExpandPath(p)
		}
		c := resolveClean(exp)
		for _, existing := range starts {
			if existing == c {
				return
			}
		}
		starts = append(starts, c)
	}
	addStart(cwd)
	for _, ws := range workspacePaths {
		addStart(ws)
	}

	// Tier 1: Longest-prefix match in projects.json
	for _, st := range starts {
		bestPath := ""
		bestSlug := ""
		for boundStr, slug := range mapping {
			bound := resolveClean(boundStr)
			if isWithin(st, bound) && len(bound) > len(bestPath) {
				bestPath = bound
				bestSlug = slug
			}
		}
		if bestSlug != "" {
			if slug, memDir := lookupExistingProjectDir(projectsDir, bestSlug); slug != "" {
				return &Match{Slug: slug, MemDir: memDir, RepoRoot: bestPath}
			}
		}
	}

	// Tier 2: Walk up for .agents / .agent / .claude
	for _, st := range starts {
		if root := walkUpForMarkers(st, AgentMarkers, excluded); root != "" {
			if s, err := SanitizeSlug(filepath.Base(root)); err == nil {
				if slug, memDir := lookupExistingProjectDir(projectsDir, s); slug != "" {
					return &Match{Slug: slug, MemDir: memDir, RepoRoot: root}
				}
			}
		}
	}

	// Tier 3: Walk up for VCS marker (.git, .hg, .jj, .svn)
	for _, st := range starts {
		if root := walkUpForMarkers(st, VCSMarkers, excluded); root != "" {
			if s, err := SanitizeSlug(filepath.Base(root)); err == nil {
				if slug, memDir := lookupExistingProjectDir(projectsDir, s); slug != "" {
					return &Match{Slug: slug, MemDir: memDir, RepoRoot: root}
				}
			}
		}
	}

	// Tier 4: Explicit basename fallback
	for _, st := range starts {
		if excluded[st] {
			continue
		}
		if s, err := SanitizeSlug(filepath.Base(st)); err == nil {
			if slug, memDir := lookupExistingProjectDir(projectsDir, s); slug != "" {
				return &Match{Slug: slug, MemDir: memDir, RepoRoot: st}
			}
		}
	}
	return nil
}

// MatchDomainFiles deterministically attaches `domains/*.md` whose `match_files:` matches workspace files.
func MatchDomainFiles(dataDir string, startDirs []string, env *config.RuntimeEnv, limit int) []vault.Note {
	if limit <= 0 {
		limit = 4
	}
	domainsDir := filepath.Join(dataDir, "memory", "domains")
	entries, err := os.ReadDir(domainsDir)
	if err != nil || len(startDirs) == 0 {
		return nil
	}
	excluded := ExcludedRoots(env)
	var roots []string
	addRoot := func(r string) {
		if r == "" || excluded[r] {
			return
		}
		for _, ex := range roots {
			if ex == r {
				return
			}
		}
		roots = append(roots, r)
	}
	for _, s := range startDirs {
		c := resolveClean(s)
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			c = filepath.Dir(c)
		}
		addRoot(c)
		if vcs := walkUpForMarkers(c, VCSMarkers, excluded); vcs != "" {
			addRoot(vcs)
		}
	}
	if len(roots) == 0 {
		return nil
	}

	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	var matched []vault.Note
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(strings.ToLower(ent.Name()), ".md") {
			continue
		}
		abs := filepath.Join(domainsDir, ent.Name())
		b, err := os.ReadFile(abs)
		if err != nil {
			continue
		}
		note := vault.ParseNote("domains/"+ent.Name(), abs, string(b))
		if len(note.Meta.MatchFiles) == 0 {
			continue
		}
		ok := false
		for _, root := range roots {
			for _, pat := range note.Meta.MatchFiles {
				if patternMatchesRoot(root, pat) {
					ok = true
					break
				}
			}
			if ok {
				break
			}
		}
		if ok {
			matched = append(matched, note)
			if len(matched) >= limit {
				break
			}
		}
	}
	return matched
}

func patternMatchesRoot(root, pattern string) bool {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return false
	}
	if rel, substr, ok := strings.Cut(pattern, ":"); ok {
		target := filepath.Join(root, filepath.FromSlash(rel))
		f, err := os.Open(target)
		if err != nil {
			return false
		}
		defer f.Close()
		buf := make([]byte, 65536)
		n, _ := f.Read(buf)
		return strings.Contains(strings.ToLower(string(buf[:n])), strings.ToLower(substr))
	}
	_, err := os.Stat(filepath.Join(root, filepath.FromSlash(pattern)))
	return err == nil
}

// Init scaffolds project memory and binds targetDir in projects.json.
func Init(cfg config.AppConfig, targetDir, slugOverride string, env *config.RuntimeEnv, dryRun bool) (string, string, error) {
	raw := targetDir
	if strings.TrimSpace(raw) == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", "", err
		}
		raw = wd
	} else {
		raw = env.ExpandPath(raw)
	}
	st, err := os.Stat(raw)
	if err != nil {
		return "", "", fmt.Errorf("target directory does not exist: %s", raw)
	}
	if !st.IsDir() {
		return "", "", fmt.Errorf("target path is not a directory: %s", raw)
	}
	excluded := ExcludedRoots(env)
	rootDir := resolveClean(raw)
	if excluded[rootDir] {
		return "", "", fmt.Errorf("refusing to bind root/home/tmp directory as project: %s", rootDir)
	}
	if strings.TrimSpace(targetDir) == "" {
		if vcs := walkUpForMarkers(rootDir, VCSMarkers, excluded); vcs != "" {
			rootDir = vcs
		}
	}
	slugSrc := slugOverride
	if strings.TrimSpace(slugSrc) == "" {
		slugSrc = filepath.Base(rootDir)
	}
	slug, err := SanitizeSlug(slugSrc)
	if err != nil {
		return "", "", err
	}
	dataDir := cfg.Storage.ResolvedDataDir(env)
	projMemDir := filepath.Join(dataDir, "memory", "projects", slug)
	if _, err := os.Stat(projMemDir); err == nil {
		fmt.Printf("Project memory already exists: %s\n", projMemDir)
	} else {
		fmt.Printf("Creating project memory: %s\n", projMemDir)
		if !dryRun {
			if err := os.MkdirAll(projMemDir, 0o755); err != nil {
				return "", "", err
			}
			for _, name := range []string{"decisions.md", "pitfalls.md"} {
				b, err := assets.FS.ReadFile("files/project_templates/" + name)
				if err != nil {
					return "", "", err
				}
				rendered := strings.ReplaceAll(string(b), "<Project Name>", slug)
				if err := config.WriteFileAtomic(filepath.Join(projMemDir, name), []byte(rendered), 0o644); err != nil {
					return "", "", err
				}
			}
		}
	}

	mapping := LoadProjectsMap(env)
	mapping[rootDir] = slug
	if err := SaveProjectsMap(env, mapping, dryRun); err != nil {
		return "", "", err
	}
	fmt.Printf("Bound path %s -> projects/%s\n", rootDir, slug)
	return slug, projMemDir, nil
}

func List(cfg config.AppConfig, env *config.RuntimeEnv) []Info {
	dataDir := cfg.Storage.ResolvedDataDir(env)
	projectsDir := filepath.Join(dataDir, "memory", "projects")
	mapping := LoadProjectsMap(env)

	bySlug := make(map[string][]string)
	slugs := make(map[string]bool)
	for p, s := range mapping {
		bySlug[s] = append(bySlug[s], p)
		slugs[s] = true
	}
	if entries, err := os.ReadDir(projectsDir); err == nil {
		for _, e := range entries {
			if e.IsDir() && !strings.HasPrefix(e.Name(), "_") {
				slugs[e.Name()] = true
			}
		}
	}
	var sortedSlugs []string
	for s := range slugs {
		sortedSlugs = append(sortedSlugs, s)
	}
	sort.Strings(sortedSlugs)
	out := make([]Info, 0, len(sortedSlugs))
	for _, s := range sortedSlugs {
		paths := bySlug[s]
		sort.Strings(paths)
		out = append(out, Info{
			Slug:       s,
			HasMemory:  hasMarkdown(filepath.Join(projectsDir, s)),
			BoundPaths: paths,
		})
	}
	return out
}

func Remove(cfg config.AppConfig, target string, env *config.RuntimeEnv, purge, dryRun bool) error {
	mapping := LoadProjectsMap(env)
	candPath := ""
	exp := env.ExpandPath(target)
	if _, err := os.Stat(exp); err == nil || strings.HasPrefix(target, "/") || strings.HasPrefix(target, "~") || strings.HasPrefix(target, ".") {
		candPath = resolveClean(exp)
	}
	newMap := make(map[string]string)
	affected := make(map[string]bool)
	removedCount := 0
	for bp, sl := range mapping {
		if (candPath != "" && resolveClean(bp) == candPath) || sl == target {
			affected[sl] = true
			removedCount++
			fmt.Printf("Unbound %s (slug=%s)\n", bp, sl)
		} else {
			newMap[bp] = sl
		}
	}
	if candPath == "" {
		affected[target] = true
	}
	if removedCount > 0 {
		if err := SaveProjectsMap(env, newMap, dryRun); err != nil {
			return err
		}
	} else {
		fmt.Printf("No local path binding matched %q\n", target)
	}
	if purge {
		dataDir := cfg.Storage.ResolvedDataDir(env)
		var sorted []string
		for s := range affected {
			if !strings.HasPrefix(s, "_") {
				sorted = append(sorted, s)
			}
		}
		sort.Strings(sorted)
		for _, s := range sorted {
			dir := filepath.Join(dataDir, "memory", "projects", s)
			if _, err := os.Stat(dir); err == nil {
				if !dryRun {
					if err := os.RemoveAll(dir); err != nil {
						return err
					}
				}
				fmt.Printf("Purged project memory directory: %s\n", dir)
			}
		}
	}
	return nil
}
