package vault

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/sondertara/agent-brain-cli/internal/assets"
	"github.com/sondertara/agent-brain-cli/internal/config"
	"github.com/sondertara/agent-brain-cli/internal/defense"
)

// Frontmatter represents YAML frontmatter at the top of a vault Markdown note.
type Frontmatter struct {
	Title      string
	Type       string
	Tags       []string
	Aliases    []string
	MatchFiles []string
	Permalink  string
}

// Observation is a single atomic `- [category ...]` line in a note.
type Observation struct {
	ID           string   `json:"id"`
	RelPath      string   `json:"file_path"`
	Category     string   `json:"category"`
	Content      string   `json:"content"`
	Keywords     []string `json:"keywords,omitempty"`
	Anchor       string   `json:"anchor,omitempty"`
	SupersededBy string   `json:"superseded_by,omitempty"`
	Rationale    string   `json:"rationale,omitempty"`
	RestsOn      string   `json:"rests_on,omitempty"`
	Status       string   `json:"status"` // "active" | "superseded"
	LineNum      int      `json:"line_num"`
	RawLine      string   `json:"-"`
}

// Note is a parsed Markdown memory file inside `<data_dir>/memory/`.
type Note struct {
	RelPath      string
	AbsPath      string
	Meta         Frontmatter
	Body         string
	Observations []Observation
	Links        []string // 1-hop explicit [[wikilink]] and relative memory/*.md references
}

var (
	obsLineRe  = regexp.MustCompile(`^\s*-\s*\[([^\]]+)\]\s*(.+?)\s*$`)
	wikiLinkRe = regexp.MustCompile(`\[\[([^\]|#]+)(?:[#|][^\]]*)?\]\]`)
	relNoteRe  = regexp.MustCompile(`\b((?:core|domains|playbooks|projects)/[A-Za-z0-9_./-]+\.md)\b`)
)

// ParseFrontmatter extracts minimal YAML frontmatter (scalars and string lists).
func ParseFrontmatter(text string) (Frontmatter, string) {
	var fm Frontmatter
	if !strings.HasPrefix(text, "---") {
		return fm, text
	}
	lines := strings.Split(text, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return fm, text
	}
	endIdx := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			endIdx = i
			break
		}
	}
	if endIdx < 0 {
		return fm, text
	}

	curList := ""
	for _, raw := range lines[1:endIdx] {
		s := strings.TrimSpace(raw)
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		if strings.HasPrefix(s, "- ") && curList != "" {
			val := trimQuotes(strings.TrimSpace(s[2:]))
			if val != "" {
				switch curList {
				case "tags":
					fm.Tags = append(fm.Tags, val)
				case "aliases", "keywords":
					fm.Aliases = append(fm.Aliases, val)
				case "match_files":
					fm.MatchFiles = append(fm.MatchFiles, val)
				}
			}
			continue
		}
		curList = ""
		k, v, ok := strings.Cut(s, ":")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if v == "" {
			curList = k
			continue
		}
		if strings.HasPrefix(v, "[") && strings.HasSuffix(v, "]") {
			inner := strings.TrimSpace(v[1 : len(v)-1])
			var items []string
			if inner != "" {
				for _, part := range strings.Split(inner, ",") {
					if it := trimQuotes(strings.TrimSpace(part)); it != "" {
						items = append(items, it)
					}
				}
			}
			switch k {
			case "tags":
				fm.Tags = items
			case "aliases", "keywords":
				fm.Aliases = items
			case "match_files":
				fm.MatchFiles = items
			}
			continue
		}
		val := trimQuotes(v)
		switch k {
		case "title":
			fm.Title = val
		case "type":
			fm.Type = val
		case "permalink":
			fm.Permalink = val
		}
	}
	body := strings.TrimLeft(strings.Join(lines[endIdx+1:], "\n"), "\r\n")
	return fm, body
}

func trimQuotes(s string) string {
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return s[1 : len(s)-1]
	}
	return s
}

// StripRelations drops trailing `## Relations` metadata block.
func StripRelations(body string) string {
	lines := strings.Split(body, "\n")
	out := make([]string, 0, len(lines))
	for _, ln := range lines {
		if strings.EqualFold(strings.TrimSpace(ln), "## relations") {
			break
		}
		out = append(out, ln)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// MakeObsID computes a stable 8-hex ID for an observation.
func MakeObsID(relPath, category, content string) string {
	sum := sha1.Sum([]byte(relPath + "\n" + strings.ToLower(strings.TrimSpace(category)) + "\n" + strings.TrimSpace(content)))
	return hex.EncodeToString(sum[:4])
}

func parseBracketMeta(header string) (cat, id, anchor, supersededBy, rationale, restsOn string, keywords []string) {
	parts := strings.Split(header, "|")
	cat = strings.TrimSpace(parts[0])
	if cat == "" {
		cat = "note"
	}
	for _, raw := range parts[1:] {
		p := strings.TrimSpace(raw)
		k, v, ok := strings.Cut(p, ":")
		if !ok {
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		v = strings.TrimSpace(v)
		switch k {
		case "id":
			id = v
		case "kw", "keywords":
			for _, kw := range strings.Split(v, ",") {
				if kw = strings.TrimSpace(kw); kw != "" {
					keywords = append(keywords, kw)
				}
			}
		case "anchor":
			anchor = v
		case "superseded", "superseded_by":
			supersededBy = v
		case "rationale":
			rationale = v
		case "rests_on":
			restsOn = v
		}
	}
	return
}

func formatObsLine(obs Observation) string {
	meta := []string{obs.Category}
	if obs.ID != "" {
		meta = append(meta, "id:"+obs.ID)
	}
	if len(obs.Keywords) > 0 {
		var clean []string
		for _, kw := range obs.Keywords {
			kw = strings.TrimSpace(strings.ReplaceAll(kw, "|", "/"))
			if kw != "" {
				clean = append(clean, kw)
			}
		}
		if len(clean) > 0 {
			meta = append(meta, "kw:"+strings.Join(clean, ","))
		}
	}
	if obs.Anchor != "" {
		meta = append(meta, "anchor:"+obs.Anchor)
	}
	if obs.RestsOn != "" {
		meta = append(meta, "rests_on:"+obs.RestsOn)
	}
	if obs.SupersededBy != "" {
		meta = append(meta, "superseded:"+obs.SupersededBy)
	}
	if obs.Rationale != "" {
		meta = append(meta, "rationale:"+obs.Rationale)
	}
	return fmt.Sprintf("- [%s] %s", strings.Join(meta, " | "), strings.TrimSpace(obs.Content))
}

func extractNoteLinks(raw, selfRel string) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(target string) {
		target = strings.TrimSpace(filepath.ToSlash(target))
		target = strings.TrimPrefix(target, "brain/")
		target = strings.TrimPrefix(target, "memory/")
		target = strings.TrimPrefix(target, "/")
		if target == "" || strings.Contains(target, "..") {
			return
		}
		if !strings.HasSuffix(strings.ToLower(target), ".md") {
			target += ".md"
		}
		if !(strings.HasPrefix(target, "core/") || strings.HasPrefix(target, "domains/") ||
			strings.HasPrefix(target, "playbooks/") || strings.HasPrefix(target, "projects/")) {
			return
		}
		if target == selfRel || seen[target] {
			return
		}
		seen[target] = true
		out = append(out, target)
	}
	for _, m := range wikiLinkRe.FindAllStringSubmatch(raw, -1) {
		if len(m) >= 2 {
			add(m[1])
		}
	}
	for _, m := range relNoteRe.FindAllStringSubmatch(raw, -1) {
		if len(m) >= 2 {
			add(m[1])
		}
	}
	sort.Strings(out)
	return out
}

// ParseNote parses a vault Markdown file and its atomic observations.
func ParseNote(relPath, absPath, raw string) Note {
	relPath = filepath.ToSlash(relPath)
	meta, body := ParseFrontmatter(raw)
	if meta.Title == "" {
		meta.Title = strings.TrimSuffix(filepath.Base(relPath), filepath.Ext(relPath))
	}
	cleanBody := StripRelations(body)
	lines := strings.Split(raw, "\n")
	var obs []Observation
	inRelations := false
	for idx, ln := range lines {
		if strings.EqualFold(strings.TrimSpace(ln), "## relations") {
			inRelations = true
			continue
		}
		if inRelations {
			continue
		}
		m := obsLineRe.FindStringSubmatch(ln)
		if m == nil {
			continue
		}
		cat, id, anchor, sup, rat, rests, kws := parseBracketMeta(m[1])
		content := strings.TrimSpace(m[2])
		if id == "" {
			id = MakeObsID(relPath, cat, content)
		}
		status := "active"
		if sup != "" {
			status = "superseded"
		}
		obs = append(obs, Observation{
			ID:           id,
			RelPath:      relPath,
			Category:     cat,
			Content:      content,
			Keywords:     kws,
			Anchor:       anchor,
			SupersededBy: sup,
			Rationale:    rat,
			RestsOn:      rests,
			Status:       status,
			LineNum:      idx + 1,
			RawLine:      ln,
		})
	}
	return Note{
		RelPath:      relPath,
		AbsPath:      absPath,
		Meta:         meta,
		Body:         cleanBody,
		Observations: obs,
		Links:        extractNoteLinks(raw, relPath),
	}
}

// ShouldSkipRel returns true for non-note files like README.md or _template/.
func ShouldSkipRel(rel string) bool {
	norm := strings.TrimPrefix(filepath.ToSlash(rel), "/")
	if norm == "README.md" || strings.HasSuffix(norm, "/README.md") {
		return true
	}
	if strings.HasPrefix(norm, "projects/_") {
		return true
	}
	return false
}

// LoadAllNotes walks `<dataDir>/memory/` and parses all Markdown memory notes.
func LoadAllNotes(dataDir string) ([]Note, error) {
	memDir := filepath.Join(dataDir, "memory")
	if _, err := os.Stat(memDir); os.IsNotExist(err) {
		return nil, nil
	}
	var notes []Note
	err := filepath.WalkDir(memDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(d.Name()), ".md") {
			return nil
		}
		rel, err := filepath.Rel(memDir, path)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if ShouldSkipRel(rel) {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		notes = append(notes, ParseNote(rel, path, string(b)))
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(notes, func(i, j int) bool { return notes[i].RelPath < notes[j].RelPath })
	return notes, nil
}

// WriteRequest describes a new atomic observation write into the vault.
type WriteRequest struct {
	RelPath  string // e.g. "domains/go.md", "playbooks/foo.md", "projects/myproj/pitfalls.md"
	Category string // e.g. "pitfall", "decision", "preference"
	Content  string
	Title    string   // used only when creating a new file
	Tags     []string // used only when creating a new file
	Keywords []string // optional write-time search keywords/aliases (stored as kw:a,b)
	Anchor   string   // optional "path/to/file@<git-sha>"
	RestsOn  string   // optional assumption this decision rests on
}

func sanitizeRelNotePath(rel string) (string, error) {
	rel = strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(rel)), "/")
	rel = strings.TrimPrefix(rel, "memory/")
	if rel == "" || strings.Contains(rel, "..") {
		return "", fmt.Errorf("invalid note path: %q", rel)
	}
	if !strings.HasSuffix(rel, ".md") {
		rel += ".md"
	}
	allowed := strings.HasPrefix(rel, "core/") ||
		strings.HasPrefix(rel, "domains/") ||
		strings.HasPrefix(rel, "playbooks/") ||
		strings.HasPrefix(rel, "projects/")
	if !allowed {
		return "", fmt.Errorf("note path must be under core/, domains/, playbooks/, or projects/: %q", rel)
	}
	return rel, nil
}

// WriteObservation validates content with Memory Defense and appends an atomic observation.
// Returns the created (or deduplicated existing) Observation and whether the file changed.
func WriteObservation(dataDir string, req WriteRequest) (Observation, bool, error) {
	rel, err := sanitizeRelNotePath(req.RelPath)
	if err != nil {
		return Observation{}, false, err
	}
	content := strings.TrimSpace(strings.ReplaceAll(req.Content, "\n", " "))
	if content == "" {
		return Observation{}, false, fmt.Errorf("observation content must not be empty")
	}
	if err := defense.CheckWrite(content); err != nil {
		return Observation{}, false, err
	}
	if req.RestsOn != "" {
		if err := defense.CheckWrite(req.RestsOn); err != nil {
			return Observation{}, false, err
		}
	}
	if len(req.Keywords) > 0 {
		if err := defense.CheckWrite(strings.Join(req.Keywords, " ")); err != nil {
			return Observation{}, false, err
		}
	}
	cat := strings.TrimSpace(req.Category)
	if cat == "" {
		cat = "note"
	}
	absPath := filepath.Join(dataDir, "memory", filepath.FromSlash(rel))

	var raw string
	if b, err := os.ReadFile(absPath); err == nil {
		raw = string(b)
	} else if !os.IsNotExist(err) {
		return Observation{}, false, err
	}

	if raw != "" {
		note := ParseNote(rel, absPath, raw)
		for _, existing := range note.Observations {
			if existing.Status == "active" && strings.EqualFold(existing.Category, cat) && strings.TrimSpace(existing.Content) == content {
				return existing, false, nil
			}
		}
	}

	obs := Observation{
		ID:       MakeObsID(rel, cat, content),
		RelPath:  rel,
		Category: cat,
		Content:  content,
		Keywords: req.Keywords,
		Anchor:   strings.TrimSpace(req.Anchor),
		RestsOn:  strings.TrimSpace(req.RestsOn),
		Status:   "active",
	}
	line := formatObsLine(obs)

	if strings.TrimSpace(raw) == "" {
		title := req.Title
		if title == "" {
			title = strings.TrimSuffix(filepath.Base(rel), ".md")
		}
		noteType := inferNoteType(rel)
		var b strings.Builder
		b.WriteString("---\n")
		b.WriteString("title: " + title + "\n")
		b.WriteString("type: " + noteType + "\n")
		if len(req.Tags) > 0 {
			b.WriteString("tags:\n")
			for _, t := range req.Tags {
				if strings.TrimSpace(t) != "" {
					b.WriteString("- " + strings.TrimSpace(t) + "\n")
				}
			}
		}
		b.WriteString("---\n")
		b.WriteString("# " + title + "\n\n")
		b.WriteString("## Observations\n")
		b.WriteString(line + "\n")
		if err := config.WriteFileAtomic(absPath, []byte(b.String()), 0o644); err != nil {
			return Observation{}, false, err
		}
		return obs, true, nil
	}

	updated := insertObservationLine(raw, line)
	if err := config.WriteFileAtomic(absPath, []byte(updated), 0o644); err != nil {
		return Observation{}, false, err
	}
	return obs, true, nil
}

func inferNoteType(rel string) string {
	switch {
	case strings.HasPrefix(rel, "core/"):
		return "core"
	case strings.HasPrefix(rel, "domains/"):
		return "domain"
	case strings.HasPrefix(rel, "playbooks/"):
		return "playbook"
	case strings.HasSuffix(rel, "/decisions.md"):
		return "decisions"
	default:
		return "pitfalls"
	}
}

func insertObservationLine(raw, line string) string {
	lines := strings.Split(strings.TrimRight(raw, "\n"), "\n")
	// Insert right before `## Relations` if present, otherwise append at end.
	relIdx := -1
	for i, ln := range lines {
		if strings.EqualFold(strings.TrimSpace(ln), "## relations") {
			relIdx = i
			break
		}
	}
	if relIdx >= 0 {
		before := append([]string{}, lines[:relIdx]...)
		for len(before) > 0 && strings.TrimSpace(before[len(before)-1]) == "" {
			before = before[:len(before)-1]
		}
		before = append(before, line, "")
		out := append(before, lines[relIdx:]...)
		return strings.Join(out, "\n") + "\n"
	}
	// Ensure `## Observations` exists if no bullets yet.
	hasObsHeader := false
	for _, ln := range lines {
		if strings.EqualFold(strings.TrimSpace(ln), "## observations") {
			hasObsHeader = true
			break
		}
	}
	if !hasObsHeader {
		lines = append(lines, "", "## Observations")
	}
	lines = append(lines, line)
	return strings.Join(lines, "\n") + "\n"
}

// SupersedeRequest replaces an existing observation by ID while preserving lineage & rationale.
type SupersedeRequest struct {
	OldID      string
	NewContent string
	Category   string   // optional; defaults to old category
	Keywords   []string // optional updated write-time search keywords (inherits old if empty)
	Rationale  string   // why the old rule/decision was replaced
	Anchor     string   // optional updated anchor
	RestsOn    string   // optional updated assumption (defaults to old RestsOn if empty and KeepRestsOn)
	DropRests  bool
}

// SupersedeObservation marks the old observation as `[superseded:<new_id> | rationale:...]`
// and appends the new active observation right below it.
func SupersedeObservation(dataDir string, req SupersedeRequest) (oldObs Observation, newObs Observation, err error) {
	oldID := strings.TrimSpace(req.OldID)
	if oldID == "" {
		return Observation{}, Observation{}, fmt.Errorf("old_id is required")
	}
	newContent := strings.TrimSpace(strings.ReplaceAll(req.NewContent, "\n", " "))
	if newContent == "" {
		return Observation{}, Observation{}, fmt.Errorf("new_content is required")
	}
	if err := defense.CheckWrite(newContent); err != nil {
		return Observation{}, Observation{}, err
	}
	if req.Rationale != "" {
		if err := defense.CheckWrite(req.Rationale); err != nil {
			return Observation{}, Observation{}, err
		}
	}

	notes, err := LoadAllNotes(dataDir)
	if err != nil {
		return Observation{}, Observation{}, err
	}
	var targetNote *Note
	var targetObs *Observation
	for i := range notes {
		for j := range notes[i].Observations {
			if notes[i].Observations[j].ID == oldID {
				targetNote = &notes[i]
				targetObs = &notes[i].Observations[j]
				break
			}
		}
		if targetObs != nil {
			break
		}
	}
	if targetObs == nil || targetNote == nil {
		return Observation{}, Observation{}, fmt.Errorf("observation id %q not found in vault", oldID)
	}
	if targetObs.Status == "superseded" {
		return Observation{}, Observation{}, fmt.Errorf("observation %q is already superseded by %q", oldID, targetObs.SupersededBy)
	}

	cat := strings.TrimSpace(req.Category)
	if cat == "" {
		cat = targetObs.Category
	}
	anchor := strings.TrimSpace(req.Anchor)
	if anchor == "" {
		anchor = targetObs.Anchor
	}
	restsOn := strings.TrimSpace(req.RestsOn)
	if restsOn == "" && !req.DropRests {
		restsOn = targetObs.RestsOn
	}
	kws := req.Keywords
	if len(kws) == 0 {
		kws = targetObs.Keywords
	}
	if len(kws) > 0 {
		if err := defense.CheckWrite(strings.Join(kws, " ")); err != nil {
			return Observation{}, Observation{}, err
		}
	}
	newID := MakeObsID(targetNote.RelPath, cat, newContent)
	if newID == oldID {
		return Observation{}, Observation{}, fmt.Errorf("new_content produces the same observation as %q", oldID)
	}

	oldUpdated := *targetObs
	oldUpdated.SupersededBy = newID
	oldUpdated.Status = "superseded"
	if strings.TrimSpace(req.Rationale) != "" {
		oldUpdated.Rationale = strings.ReplaceAll(strings.TrimSpace(req.Rationale), "|", "/")
	}

	newObs = Observation{
		ID:       newID,
		RelPath:  targetNote.RelPath,
		Category: cat,
		Content:  newContent,
		Keywords: kws,
		Anchor:   anchor,
		RestsOn:  restsOn,
		Status:   "active",
	}

	b, err := os.ReadFile(targetNote.AbsPath)
	if err != nil {
		return Observation{}, Observation{}, err
	}
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	idx := targetObs.LineNum - 1
	if idx < 0 || idx >= len(lines) {
		return Observation{}, Observation{}, fmt.Errorf("internal line offset mismatch for %s:%d", targetNote.RelPath, targetObs.LineNum)
	}
	lines[idx] = formatObsLine(oldUpdated)
	// Insert the new active observation immediately after the superseded line.
	nextLines := make([]string, 0, len(lines)+1)
	nextLines = append(nextLines, lines[:idx+1]...)
	nextLines = append(nextLines, formatObsLine(newObs))
	nextLines = append(nextLines, lines[idx+1:]...)

	if err := config.WriteFileAtomic(targetNote.AbsPath, []byte(strings.Join(nextLines, "\n")+"\n"), 0o644); err != nil {
		return Observation{}, Observation{}, err
	}
	return oldUpdated, newObs, nil
}

// StaleInfo holds Git staleness status for an anchored observation.
type StaleInfo struct {
	Path string
	SHA  string
}

// CheckGitAnchors inspects observations with `anchor:<path>@<sha>` against repoRoot
// using a single batched `git diff --name-only <sha>..HEAD` per distinct SHA.
// Returns a map of obs.ID -> StaleInfo for any anchor whose path changed since <sha>.
func CheckGitAnchors(repoRoot string, obsList []Observation) map[string]StaleInfo {
	if repoRoot == "" || len(obsList) == 0 {
		return nil
	}
	if _, err := os.Stat(filepath.Join(repoRoot, ".git")); err != nil {
		return nil
	}
	type anchorRef struct {
		obsID string
		path  string
		sha   string
	}
	bySHA := make(map[string][]anchorRef)
	for _, o := range obsList {
		if o.Status != "active" || o.Anchor == "" {
			continue
		}
		p, sha, ok := strings.Cut(o.Anchor, "@")
		p = strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(p)), "./")
		sha = strings.TrimSpace(sha)
		if !ok || p == "" || len(sha) < 6 {
			continue
		}
		bySHA[sha] = append(bySHA[sha], anchorRef{obsID: o.ID, path: p, sha: sha})
	}
	if len(bySHA) == 0 {
		return nil
	}

	stale := make(map[string]StaleInfo)
	for sha, refs := range bySHA {
		cmd := exec.Command("git", "-C", repoRoot, "diff", "--name-only", sha+"..HEAD")
		out, err := cmd.Output()
		if err != nil {
			continue
		}
		changed := make(map[string]bool)
		for _, ln := range strings.Split(string(out), "\n") {
			if f := strings.TrimSpace(ln); f != "" {
				changed[filepath.ToSlash(f)] = true
			}
		}
		for _, ref := range refs {
			if changed[ref.path] {
				stale[ref.obsID] = StaleInfo{Path: ref.path, SHA: ref.sha}
			}
		}
	}
	return stale
}

// EnsureVault initializes `<dataDir>` skeleton non-destructively.
func EnsureVault(dataDir string, dryRun bool) error {
	dirs := []string{
		filepath.Join(dataDir, "memory", "core"),
		filepath.Join(dataDir, "memory", "domains"),
		filepath.Join(dataDir, "memory", "playbooks"),
		filepath.Join(dataDir, "memory", "projects"),
		filepath.Join(dataDir, "skills"),
	}
	if !dryRun {
		for _, d := range dirs {
			if err := os.MkdirAll(d, 0o755); err != nil {
				return err
			}
		}
	}

	copyIfMissing := func(embedPath, dstPath string) error {
		if _, err := os.Stat(dstPath); err == nil {
			return nil
		}
		if dryRun {
			return nil
		}
		b, err := assets.FS.ReadFile(embedPath)
		if err != nil {
			return err
		}
		return config.WriteFileAtomic(dstPath, b, 0o644)
	}

	if err := copyIfMissing("files/vault_skeleton/vault_gitignore", filepath.Join(dataDir, ".gitignore")); err != nil {
		return err
	}
	if err := copyIfMissing("files/vault_skeleton/vault_readme.md", filepath.Join(dataDir, "README.md")); err != nil {
		return err
	}
	if err := copyIfMissing("files/vault_skeleton/memory/core/profile.md", filepath.Join(dataDir, "memory", "core", "profile.md")); err != nil {
		return err
	}
	// Only seed domains/general.md if domains/ has no markdown files at all.
	domEntries, _ := filepath.Glob(filepath.Join(dataDir, "memory", "domains", "*.md"))
	if len(domEntries) == 0 {
		if err := copyIfMissing("files/vault_skeleton/memory/domains/general.md", filepath.Join(dataDir, "memory", "domains", "general.md")); err != nil {
			return err
		}
	}
	return nil
}

// SyncBuiltinSkills extracts embedded builtin skills into `~/.local/share/agent-brain/builtin-skills/`.
func SyncBuiltinSkills(env *config.RuntimeEnv, dryRun bool) ([]string, error) {
	dstRoot := env.BuiltinSkillsDir()
	entries, err := fs.ReadDir(assets.FS, "files/builtin_skills")
	if err != nil {
		return nil, err
	}
	active := make(map[string]bool)
	var names []string
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		name := ent.Name()
		active[name] = true
		names = append(names, name)
		if dryRun {
			continue
		}
		src := "files/builtin_skills/" + name + "/SKILL.md"
		b, err := assets.FS.ReadFile(src)
		if err != nil {
			return nil, err
		}
		dst := filepath.Join(dstRoot, name, "SKILL.md")
		if cur, err := os.ReadFile(dst); err == nil && string(cur) == string(b) {
			continue
		}
		if err := config.WriteFileAtomic(dst, b, 0o644); err != nil {
			return nil, err
		}
	}
	if !dryRun {
		if existing, err := os.ReadDir(dstRoot); err == nil {
			for _, ent := range existing {
				if !active[ent.Name()] {
					_ = os.RemoveAll(filepath.Join(dstRoot, ent.Name()))
				}
			}
		}
	}
	sort.Strings(names)
	return names, nil
}
