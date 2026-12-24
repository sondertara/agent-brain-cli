package index

import (
	"database/sql"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/sondertara/agent-brain-cli/internal/tokenize"
	"github.com/sondertara/agent-brain-cli/internal/vault"
)

const schemaVersion = "4"

// Store wraps the derived SQLite FTS5 index (~/.local/state/agent-brain/index.db).
type Store struct {
	db     *sql.DB
	dbPath string
}

// Open opens or initializes the derived index database.
func Open(dbPath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, err
	}
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(3000)&_pragma=synchronous(NORMAL)", dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, dbPath: dbPath}
	if err := s.initSchema(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) initSchema() error {
	// Check if schema version matches; if old or corrupted, recreate derived tables cleanly
	// while preserving non-schema meta keys (e.g. last_harvest_at).
	var ver string
	err := s.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&ver)
	if err == nil && ver == schemaVersion {
		return nil
	}
	savedMeta := make(map[string]string)
	if mrows, merr := s.db.Query(`SELECT key, value FROM meta WHERE key != 'schema_version'`); merr == nil {
		for mrows.Next() {
			var k, v string
			if mrows.Scan(&k, &v) == nil && k != "" {
				savedMeta[k] = v
			}
		}
		_ = mrows.Close()
	}
	stmts := []string{
		`DROP TABLE IF EXISTS memory_fts`,
		`DROP TABLE IF EXISTS memory_obs`,
		`DROP TABLE IF EXISTS note_links`,
		`DROP TABLE IF EXISTS session_telemetry`,
		`DROP TABLE IF EXISTS sessions_fts`,
		`DROP TABLE IF EXISTS session_turns`,
		`DROP TABLE IF EXISTS sessions`,
		`DROP TABLE IF EXISTS sync_state`,
		`DROP TABLE IF EXISTS meta`,
		`CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
		`CREATE TABLE sync_state (
			source_key TEXT PRIMARY KEY,
			kind TEXT NOT NULL,
			mtime_ns INTEGER NOT NULL,
			size_bytes INTEGER NOT NULL,
			extra TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE memory_obs (
			obs_id TEXT PRIMARY KEY,
			file_path TEXT NOT NULL,
			scope TEXT NOT NULL,
			project_slug TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL,
			tags TEXT NOT NULL DEFAULT '',
			keywords TEXT NOT NULL DEFAULT '',
			category TEXT NOT NULL,
			content TEXT NOT NULL,
			anchor TEXT NOT NULL DEFAULT '',
			rests_on TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'active',
			superseded_by TEXT NOT NULL DEFAULT '',
			rationale TEXT NOT NULL DEFAULT '',
			line_num INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX idx_memory_obs_file ON memory_obs(file_path)`,
		`CREATE INDEX idx_memory_obs_status ON memory_obs(status)`,
		`CREATE TABLE note_links (
			src_file TEXT NOT NULL,
			dst_file TEXT NOT NULL,
			PRIMARY KEY (src_file, dst_file)
		)`,
		`CREATE INDEX idx_note_links_src ON note_links(src_file)`,
		`CREATE VIRTUAL TABLE memory_fts USING fts5(
			obs_id UNINDEXED,
			file_path UNINDEXED,
			title_tok,
			tags_tok,
			category_tok,
			content_tok,
			tokenize = 'unicode61 tokenchars ''._-'''
		)`,
		`CREATE TABLE sessions (
			session_id TEXT PRIMARY KEY,
			agent TEXT NOT NULL,
			title TEXT NOT NULL DEFAULT '',
			cwd TEXT NOT NULL DEFAULT '',
			project_slug TEXT NOT NULL DEFAULT '',
			source_path TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL DEFAULT '',
			turn_count INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX idx_sessions_agent ON sessions(agent)`,
		`CREATE INDEX idx_sessions_project ON sessions(project_slug)`,
		`CREATE TABLE session_turns (
			session_id TEXT NOT NULL,
			turn_idx INTEGER NOT NULL,
			role TEXT NOT NULL,
			created_at TEXT NOT NULL DEFAULT '',
			content TEXT NOT NULL,
			PRIMARY KEY (session_id, turn_idx)
		)`,
		`CREATE VIRTUAL TABLE sessions_fts USING fts5(
			session_id UNINDEXED,
			turn_idx UNINDEXED,
			agent UNINDEXED,
			project_slug UNINDEXED,
			title_tok,
			content_tok,
			tokenize = 'unicode61 tokenchars ''._-'''
		)`,
		`CREATE TABLE session_telemetry (
			session_id TEXT PRIMARY KEY,
			skills_loaded TEXT NOT NULL DEFAULT '[]',
			cmd_stems TEXT NOT NULL DEFAULT '[]',
			edited_dirs TEXT NOT NULL DEFAULT '[]',
			tool_errors INTEGER NOT NULL DEFAULT 0,
			post_skill_errors TEXT NOT NULL DEFAULT '[]'
		)`,
		`INSERT INTO meta(key, value) VALUES ('schema_version', '` + schemaVersion + `')`,
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("init schema (%s): %w", stmt[:min(len(stmt), 40)], err)
		}
	}
	for k, v := range savedMeta {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO meta(key, value) VALUES (?, ?)`, k, v); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// GetMeta retrieves a persisted metadata value from the index database.
func (s *Store) GetMeta(key string) string {
	var val string
	if err := s.db.QueryRow(`SELECT value FROM meta WHERE key = ?`, key).Scan(&val); err != nil {
		return ""
	}
	return val
}

// SetMeta persists a metadata key/value pair into the index database.
func (s *Store) SetMeta(key, value string) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO meta(key, value) VALUES (?, ?)`, key, value)
	return err
}

// MemorySyncStats summarizes a vault sync pass.
type MemorySyncStats struct {
	FilesScanned int
	FilesUpdated int
	FilesDeleted int
	ObsTotal     int
	ElapsedMs    float64
}

// SyncMemory incrementally indexes `<dataDir>/memory/**/*.md` into SQLite FTS5.
func (s *Store) SyncMemory(dataDir string, force bool) (MemorySyncStats, error) {
	t0 := time.Now()
	var stats MemorySyncStats
	memDir := filepath.Join(dataDir, "memory")

	existing := make(map[string][2]int64)
	if !force {
		rows, err := s.db.Query(`SELECT source_key, mtime_ns, size_bytes FROM sync_state WHERE kind = 'memory'`)
		if err == nil {
			for rows.Next() {
				var k string
				var mt, sz int64
				if rows.Scan(&k, &mt, &sz) == nil {
					existing[k] = [2]int64{mt, sz}
				}
			}
			_ = rows.Close()
		}
	}

	present := make(map[string]bool)
	type pendingFile struct {
		rel   string
		abs   string
		mtime int64
		size  int64
	}
	var toUpdate []pendingFile

	if _, err := os.Stat(memDir); err == nil {
		_ = filepath.WalkDir(memDir, func(path string, d os.DirEntry, err error) error {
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
			if vault.ShouldSkipRel(rel) {
				return nil
			}
			stats.FilesScanned++
			present[rel] = true
			info, err := d.Info()
			if err != nil {
				return nil
			}
			mt := info.ModTime().UnixNano()
			sz := info.Size()
			if !force {
				if prev, ok := existing[rel]; ok && prev[0] == mt && prev[1] == sz {
					return nil
				}
			}
			toUpdate = append(toUpdate, pendingFile{rel: rel, abs: path, mtime: mt, size: sz})
			return nil
		})
	}

	var toDelete []string
	if force {
		// Clear all memory rows on force rebuild.
	} else {
		for k := range existing {
			if !present[k] {
				toDelete = append(toDelete, k)
			}
		}
	}

	if force || len(toUpdate) > 0 || len(toDelete) > 0 {
		tx, err := s.db.Begin()
		if err != nil {
			return stats, err
		}
		if force {
			for _, q := range []string{
				`DELETE FROM memory_fts`,
				`DELETE FROM memory_obs`,
				`DELETE FROM note_links`,
				`DELETE FROM sync_state WHERE kind = 'memory'`,
			} {
				if _, err := tx.Exec(q); err != nil {
					_ = tx.Rollback()
					return stats, err
				}
			}
		}
		for _, rel := range toDelete {
			_, _ = tx.Exec(`DELETE FROM memory_fts WHERE file_path = ?`, rel)
			_, _ = tx.Exec(`DELETE FROM memory_obs WHERE file_path = ?`, rel)
			_, _ = tx.Exec(`DELETE FROM note_links WHERE src_file = ?`, rel)
			_, _ = tx.Exec(`DELETE FROM sync_state WHERE source_key = ? AND kind = 'memory'`, rel)
			stats.FilesDeleted++
		}
		for _, pf := range toUpdate {
			b, err := os.ReadFile(pf.abs)
			if err != nil {
				continue
			}
			note := vault.ParseNote(pf.rel, pf.abs, string(b))
			scope, slug := scopeForRelPath(pf.rel)
			tagsStr := strings.Join(note.Meta.Tags, ", ")
			aliasStr := strings.Join(note.Meta.Aliases, " ")
			titleTok := tokenize.IndexText(note.Meta.Title + " " + slug + " " + aliasStr)

			_, _ = tx.Exec(`DELETE FROM memory_fts WHERE file_path = ?`, pf.rel)
			_, _ = tx.Exec(`DELETE FROM memory_obs WHERE file_path = ?`, pf.rel)
			_, _ = tx.Exec(`DELETE FROM note_links WHERE src_file = ?`, pf.rel)

			for _, dst := range note.Links {
				_, _ = tx.Exec(`INSERT OR IGNORE INTO note_links(src_file, dst_file) VALUES (?, ?)`, pf.rel, dst)
			}

			for _, obs := range note.Observations {
				kwStr := strings.Join(obs.Keywords, ", ")
				_, err := tx.Exec(
					`INSERT OR REPLACE INTO memory_obs
					(obs_id, file_path, scope, project_slug, title, tags, keywords, category, content, anchor, rests_on, status, superseded_by, rationale, line_num)
					VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					obs.ID, obs.RelPath, scope, slug, note.Meta.Title, tagsStr, kwStr,
					obs.Category, obs.Content, obs.Anchor, obs.RestsOn,
					obs.Status, obs.SupersededBy, obs.Rationale, obs.LineNum,
				)
				if err != nil {
					_ = tx.Rollback()
					return stats, err
				}
				tagsTok := tokenize.IndexText(tagsStr + " " + kwStr + " " + aliasStr)
				catTok := tokenize.IndexText(obs.Category)
				contentTok := tokenize.IndexText(obs.Content + " " + obs.RestsOn + " " + obs.Anchor + " " + kwStr)
				_, err = tx.Exec(
					`INSERT INTO memory_fts(obs_id, file_path, title_tok, tags_tok, category_tok, content_tok) VALUES (?, ?, ?, ?, ?, ?)`,
					obs.ID, obs.RelPath, titleTok, tagsTok, catTok, contentTok,
				)
				if err != nil {
					_ = tx.Rollback()
					return stats, err
				}
			}
			_, err = tx.Exec(
				`INSERT OR REPLACE INTO sync_state(source_key, kind, mtime_ns, size_bytes, extra) VALUES (?, 'memory', ?, ?, '')`,
				pf.rel, pf.mtime, pf.size,
			)
			if err != nil {
				_ = tx.Rollback()
				return stats, err
			}
			stats.FilesUpdated++
		}
		if err := tx.Commit(); err != nil {
			return stats, err
		}
	}

	_ = s.db.QueryRow(`SELECT COUNT(*) FROM memory_obs WHERE status = 'active'`).Scan(&stats.ObsTotal)
	stats.ElapsedMs = float64(time.Since(t0).Microseconds()) / 1000.0
	return stats, nil
}

func scopeForRelPath(rel string) (scope, projectSlug string) {
	rel = filepath.ToSlash(rel)
	if strings.HasPrefix(rel, "projects/") {
		parts := strings.SplitN(rel, "/", 3)
		if len(parts) >= 2 {
			return "project", parts[1]
		}
	}
	if strings.HasPrefix(rel, "core/") {
		return "core", ""
	}
	if strings.HasPrefix(rel, "domains/") {
		return "domain", ""
	}
	if strings.HasPrefix(rel, "playbooks/") {
		return "playbook", ""
	}
	return "global", ""
}

// MemorySearchOpts configures a curated memory search.
type MemorySearchOpts struct {
	Query             string
	Scope             string // "" (all), "global", "project", or specific project slug
	ActiveProject     string // current workspace project slug for mild boost
	IncludeSuperseded bool
	Limit             int
	Explain           bool
}

// MemoryHit is a ranked observation match from L1 memory_fts.
type MemoryHit struct {
	ObsID                  string   `json:"id"`
	FilePath               string   `json:"file_path"`
	Scope                  string   `json:"scope"`
	ProjectSlug            string   `json:"project_slug,omitempty"`
	Title                  string   `json:"title"`
	Category               string   `json:"category"`
	Content                string   `json:"content"`
	Anchor                 string   `json:"anchor,omitempty"`
	RestsOn                string   `json:"rests_on,omitempty"`
	Status                 string   `json:"status"`
	SupersededBy           string   `json:"superseded_by,omitempty"`
	Rationale              string   `json:"rationale,omitempty"`
	ResolvedFromSuperseded string   `json:"resolved_from_superseded,omitempty"`
	RelatedNotes           []string `json:"related_notes,omitempty"`
	MissingTerms           []string `json:"missing_terms,omitempty"`
	Score                  float64  `json:"score"`
	BM25Raw                float64  `json:"bm25_raw,omitempty"`
	ScopeBoost             float64  `json:"scope_boost,omitempty"`
	MatchedTerms           []string `json:"matched_terms,omitempty"`
}

// MemorySearchResult wraps search output with timing, ladder rung, & evidence telemetry.
type MemorySearchResult struct {
	Query           string         `json:"query"`
	QueryTerms      []string       `json:"query_terms"`
	SearchRung      string         `json:"search_rung"`
	CorpusMissing   []string       `json:"corpus_missing,omitempty"`
	TermFrequencies map[string]int `json:"term_frequencies,omitempty"`
	RelatedTerms    []string       `json:"related_terms,omitempty"`
	ElapsedMs       float64        `json:"elapsed_ms"`
	TotalActive     int            `json:"total_active"`
	Hits            []MemoryHit    `json:"hits"`
}

type rawMemoryRow struct {
	obs      MemoryHit
	tags     string
	keywords string
	bm25Mag  float64
}

// SearchMemory runs staged 3-rung FTS5 BM25 retrieval (exact -> relaxed -> fuzzy)
// with evidence reporting, automatic superseded_by resolution, 1-hop wikilinks,
// and non-active project attenuation.
func (s *Store) SearchMemory(opts MemorySearchOpts) (MemorySearchResult, error) {
	t0 := time.Now()
	if opts.Limit <= 0 {
		opts.Limit = 8
	}
	if opts.Limit > 30 {
		opts.Limit = 30
	}
	var res MemorySearchResult
	res.Query = opts.Query
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM memory_obs WHERE status = 'active'`).Scan(&res.TotalActive)

	baseTerms := tokenize.QueryTerms(opts.Query)
	res.QueryTerms = baseTerms
	if len(baseTerms) == 0 {
		res.ElapsedMs = float64(time.Since(t0).Microseconds()) / 1000.0
		return res, nil
	}

	// Evidence: term frequencies and corpus_missing across indexed L1 observations.
	res.TermFrequencies = make(map[string]int, min(len(baseTerms), 12))
	for i, qt := range baseTerms {
		if i >= 12 {
			break
		}
		expr := tokenize.BuildFTSExprFromTerms([]string{qt}, true)
		if expr == "" {
			continue
		}
		var cnt int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM memory_fts WHERE memory_fts MATCH ?`, expr).Scan(&cnt); err == nil {
			res.TermFrequencies[qt] = cnt
			if cnt == 0 {
				res.CorpusMissing = append(res.CorpusMissing, qt)
			}
		}
	}

	minDesired := min(opts.Limit, 3)

	// --- Rung 1: Exact (strict AND for focused 2..5-term queries; OR for 1-term or long queries) ---
	res.SearchRung = "exact"
	strictAnd := len(baseTerms) >= 2 && len(baseTerms) <= 5
	expr1 := tokenize.BuildFTSExprFromTerms(baseTerms, strictAnd)
	rawRows, err := s.queryMemoryFTS(expr1, opts, opts.Limit*5)
	if err != nil {
		return res, err
	}

	// --- Rung 2: Relaxed OR + deterministic engineering alias expansion ---
	// Run Rung 2 when Rung 1 returned too few hits, OR when some query terms were
	// missing from the corpus and deterministic aliases exist to bridge the gap.
	expanded := tokenize.ExpandAliases(opts.Query, baseTerms)
	needRelaxed := len(rawRows) < minDesired || (len(res.CorpusMissing) > 0 && len(expanded) > len(baseTerms))
	if needRelaxed {
		expr2 := tokenize.BuildFTSExprFromTerms(expanded, false)
		if expr2 != "" && expr2 != expr1 {
			rows2, err2 := s.queryMemoryFTS(expr2, opts, opts.Limit*5)
			if err2 == nil && len(rows2) > 0 {
				rawRows = mergeRawMemoryRows(rawRows, rows2)
				res.SearchRung = "relaxed"
			}
		}
	}

	// --- Rung 3: Fuzzy (ASCII stems + 1-edit-distance against corpus ASCII vocab) ---
	if len(rawRows) < min(opts.Limit, 2) {
		fuzzyTerms := s.expandMemoryFuzzyTerms(baseTerms)
		if len(fuzzyTerms) > 0 {
			expr3 := tokenize.BuildFTSExprFromTerms(fuzzyTerms, false)
			if expr3 != "" {
				rows3, err3 := s.queryMemoryFTS(expr3, opts, opts.Limit*5)
				if err3 == nil && len(rows3) > 0 {
					rawRows = mergeRawMemoryRows(rawRows, rows3)
					res.SearchRung = "fuzzy"
				}
			}
		}
	}

	// Score, attenuate unrelated projects, and transparently follow superseded_by chains.
	scopeIsAll := strings.TrimSpace(opts.Scope) == "" || strings.TrimSpace(opts.Scope) == "all"
	linksCache := make(map[string][]string)

	type scoredEntry struct {
		hit    MemoryHit
		direct bool // true if matched directly (not via superseded redirect)
		docTxt string
	}
	byObsID := make(map[string]*scoredEntry, len(rawRows))

	for _, rr := range rawRows {
		h := rr.obs
		direct := true
		resolvedFrom := ""

		// Brain4Agent pattern: when caller wants active memories and a superseded entry matches
		// (e.g. queried with old wording), automatically follow superseded_by to the current active obs!
		if !opts.IncludeSuperseded && h.Status == "superseded" {
			if h.SupersededBy == "" {
				continue
			}
			activeObs, ok := s.resolveSupersededToActive(h.SupersededBy)
			if !ok {
				continue
			}
			resolvedFrom = h.ObsID
			h = activeObs.obs
			rr.tags = activeObs.tags
			rr.keywords = activeObs.keywords
			direct = false
		}

		bm25Mag := rr.bm25Mag
		mult := 1.0
		if scopeIsAll && opts.ActiveProject != "" {
			if strings.EqualFold(h.ProjectSlug, opts.ActiveProject) {
				mult = 1.25
			} else if h.Scope == "project" {
				// Attenuate unrelated projects when searching inside an active workspace.
				mult = 0.65
			} else {
				mult = 1.05
			}
		} else if h.Scope != "project" {
			mult = 1.05
		}
		if h.Status == "superseded" {
			mult *= 0.40
		}
		if !direct {
			// Slight discount for indirect superseded redirect so direct matches win ties.
			mult *= 0.92
		}

		score := bm25Mag * mult
		scopeDelta := score - bm25Mag

		docTxt := h.Title + " " + rr.tags + " " + rr.keywords + " " + h.Category + " " + h.Content + " " + h.ProjectSlug
		docToks := make(map[string]bool)
		for _, tok := range tokenize.Extract(docTxt, true) {
			docToks[tok] = true
		}
		var matched, missing []string
		for _, qt := range baseTerms {
			if docToks[qt] {
				matched = append(matched, qt)
			} else {
				missing = append(missing, qt)
			}
		}

		h.Score = math.Round(score*1000) / 1000
		if len(missing) > 0 && len(missing) < len(baseTerms) {
			h.MissingTerms = missing
		}
		if !direct {
			h.ResolvedFromSuperseded = resolvedFrom
		}
		if links, ok := linksCache[h.FilePath]; ok {
			h.RelatedNotes = links
		} else {
			links = s.loadNoteLinks(h.FilePath)
			linksCache[h.FilePath] = links
			h.RelatedNotes = links
		}
		if opts.Explain {
			h.BM25Raw = math.Round(bm25Mag*1000) / 1000
			h.ScopeBoost = math.Round(scopeDelta*1000) / 1000
			h.MatchedTerms = matched
		}

		if existing, exists := byObsID[h.ObsID]; exists {
			// Keep direct hit when scores are close; allow a much stronger superseded redirect
			// (e.g. exact old-wording match vs weak file-tag match) to lift the active replacement.
			if h.Score > existing.hit.Score && (existing.direct == direct || h.Score > existing.hit.Score*1.25) {
				byObsID[h.ObsID] = &scoredEntry{hit: h, direct: direct, docTxt: docTxt}
			} else if !existing.direct && direct && h.Score*1.25 >= existing.hit.Score {
				byObsID[h.ObsID] = &scoredEntry{hit: h, direct: direct, docTxt: docTxt}
			}
		} else {
			byObsID[h.ObsID] = &scoredEntry{hit: h, direct: direct, docTxt: docTxt}
		}
	}

	entries := make([]*scoredEntry, 0, len(byObsID))
	for _, e := range byObsID {
		entries = append(entries, e)
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].hit.Score != entries[j].hit.Score {
			return entries[i].hit.Score > entries[j].hit.Score
		}
		return entries[i].hit.FilePath < entries[j].hit.FilePath
	})
	if len(entries) > opts.Limit {
		entries = entries[:opts.Limit]
	}

	hits := make([]MemoryHit, 0, len(entries))
	topTexts := make([]string, 0, 3)
	for i, e := range entries {
		hits = append(hits, e.hit)
		if i < 3 {
			topTexts = append(topTexts, e.docTxt)
		}
	}
	res.Hits = hits
	res.RelatedTerms = extractRelatedTerms(topTexts, baseTerms, 5)
	res.ElapsedMs = float64(time.Since(t0).Microseconds()) / 1000.0
	return res, nil
}

func (s *Store) queryMemoryFTS(ftsExpr string, opts MemorySearchOpts, maxRows int) ([]rawMemoryRow, error) {
	if ftsExpr == "" {
		return nil, nil
	}
	// Column weights: title=3.0, tags/keywords=2.5, category=1.2, content=1.5
	sqlStr := `
		SELECT o.obs_id, o.file_path, o.scope, o.project_slug, o.title, o.tags, o.keywords,
		       o.category, o.content, o.anchor, o.rests_on, o.status, o.superseded_by, o.rationale,
		       bm25(memory_fts, 0.0, 0.0, 3.0, 2.5, 1.2, 1.5) AS rank
		FROM memory_fts
		JOIN memory_obs o ON o.obs_id = memory_fts.obs_id
		WHERE memory_fts MATCH ?`
	args := []any{ftsExpr}
	if scope := strings.TrimSpace(opts.Scope); scope != "" && scope != "all" {
		switch scope {
		case "global":
			sqlStr += ` AND o.scope IN ('core', 'domain', 'playbook', 'global')`
		case "project":
			if opts.ActiveProject != "" {
				sqlStr += ` AND o.project_slug = ?`
				args = append(args, opts.ActiveProject)
			} else {
				sqlStr += ` AND o.scope = 'project'`
			}
		default:
			if strings.HasPrefix(scope, "project:") {
				sqlStr += ` AND o.project_slug = ?`
				args = append(args, strings.TrimPrefix(scope, "project:"))
			} else {
				sqlStr += ` AND (o.scope = ? OR o.project_slug = ?)`
				args = append(args, scope, scope)
			}
		}
	}
	sqlStr += ` ORDER BY rank LIMIT ?`
	args = append(args, maxRows)

	rows, err := s.db.Query(sqlStr, args...)
	if err != nil {
		return nil, fmt.Errorf("memory_fts query: %w", err)
	}
	defer rows.Close()

	var out []rawMemoryRow
	for rows.Next() {
		var rr rawMemoryRow
		var rank float64
		if err := rows.Scan(
			&rr.obs.ObsID, &rr.obs.FilePath, &rr.obs.Scope, &rr.obs.ProjectSlug,
			&rr.obs.Title, &rr.tags, &rr.keywords,
			&rr.obs.Category, &rr.obs.Content, &rr.obs.Anchor, &rr.obs.RestsOn,
			&rr.obs.Status, &rr.obs.SupersededBy, &rr.obs.Rationale,
			&rank,
		); err != nil {
			continue
		}
		rr.bm25Mag = math.Abs(rank)
		out = append(out, rr)
	}
	return out, nil
}

func mergeRawMemoryRows(a, b []rawMemoryRow) []rawMemoryRow {
	seen := make(map[string]int, len(a)+len(b))
	out := make([]rawMemoryRow, 0, len(a)+len(b))
	for _, r := range a {
		seen[r.obs.ObsID] = len(out)
		out = append(out, r)
	}
	for _, r := range b {
		if idx, ok := seen[r.obs.ObsID]; ok {
			if r.bm25Mag > out[idx].bm25Mag {
				out[idx] = r
			}
			continue
		}
		seen[r.obs.ObsID] = len(out)
		out = append(out, r)
	}
	return out
}

func (s *Store) resolveSupersededToActive(nextID string) (rawMemoryRow, bool) {
	visited := make(map[string]bool, 6)
	cur := nextID
	for hop := 0; hop < 5 && cur != ""; hop++ {
		if visited[cur] {
			return rawMemoryRow{}, false
		}
		visited[cur] = true
		var rr rawMemoryRow
		err := s.db.QueryRow(`
			SELECT obs_id, file_path, scope, project_slug, title, tags, keywords,
			       category, content, anchor, rests_on, status, superseded_by, rationale
			FROM memory_obs WHERE obs_id = ?`, cur,
		).Scan(
			&rr.obs.ObsID, &rr.obs.FilePath, &rr.obs.Scope, &rr.obs.ProjectSlug,
			&rr.obs.Title, &rr.tags, &rr.keywords,
			&rr.obs.Category, &rr.obs.Content, &rr.obs.Anchor, &rr.obs.RestsOn,
			&rr.obs.Status, &rr.obs.SupersededBy, &rr.obs.Rationale,
		)
		if err != nil {
			return rawMemoryRow{}, false
		}
		if rr.obs.Status == "active" {
			return rr, true
		}
		cur = rr.obs.SupersededBy
	}
	return rawMemoryRow{}, false
}

func (s *Store) loadNoteLinks(srcFile string) []string {
	rows, err := s.db.Query(`SELECT dst_file FROM note_links WHERE src_file = ? ORDER BY dst_file`, srcFile)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var dst string
		if rows.Scan(&dst) == nil && dst != "" {
			out = append(out, dst)
		}
	}
	return out
}

func (s *Store) expandMemoryFuzzyTerms(baseTerms []string) []string {
	var asciiTargets []string
	for _, qt := range baseTerms {
		if tokenize.IsPureASCIIWord(qt) {
			asciiTargets = append(asciiTargets, qt)
		}
	}
	if len(asciiTargets) == 0 {
		return nil
	}
	// Collect unique ASCII vocabulary from L1 notes (~180 rows, sub-ms).
	rows, err := s.db.Query(`SELECT title, tags, keywords, content FROM memory_obs`)
	if err != nil {
		return nil
	}
	defer rows.Close()

	vocab := make(map[string]struct{}, 512)
	for rows.Next() {
		var title, tags, kw, content string
		if rows.Scan(&title, &tags, &kw, &content) != nil {
			continue
		}
		for _, tok := range tokenize.Extract(title+" "+tags+" "+kw+" "+content, true) {
			if tokenize.IsPureASCIIWord(tok) {
				vocab[tok] = struct{}{}
			}
		}
	}

	seen := make(map[string]bool)
	var out []string
	add := func(t string) {
		if t == "" || seen[t] {
			return
		}
		seen[t] = true
		out = append(out, t)
	}
	for _, qt := range baseTerms {
		add(qt)
	}
	foundNew := false
	for _, qt := range asciiTargets {
		if st := tokenize.StemASCII(qt); st != qt {
			if _, ok := vocab[st]; ok {
				add(st)
				foundNew = true
			}
		}
		if _, exact := vocab[qt]; exact {
			continue
		}
		matches := 0
		for vw := range vocab {
			if tokenize.DamerauLevenshtein1(qt, vw) {
				add(vw)
				foundNew = true
				matches++
				if matches >= 4 {
					break
				}
			}
		}
	}
	if !foundNew {
		return nil
	}
	return out
}

func extractRelatedTerms(topTexts []string, queryTerms []string, maxTerms int) []string {
	if len(topTexts) == 0 || maxTerms <= 0 {
		return nil
	}
	qSet := make(map[string]bool, len(queryTerms))
	for _, t := range queryTerms {
		qSet[strings.ToLower(t)] = true
	}
	df := make(map[string]int, 64)
	tf := make(map[string]int, 64)
	for _, txt := range topTexts {
		seenDoc := make(map[string]bool)
		for _, tok := range tokenize.QueryTerms(txt) {
			low := strings.ToLower(tok)
			if qSet[low] || len(low) < 2 || isAllDigits(low) {
				continue
			}
			// Skip super generic code/markdown noise.
			if isGenericRelatedNoise(low) {
				continue
			}
			tf[low]++
			if !seenDoc[low] {
				seenDoc[low] = true
				df[low]++
			}
		}
	}
	type cand struct {
		tok string
		df  int
		tf  int
	}
	var cands []cand
	for tok, d := range df {
		cands = append(cands, cand{tok: tok, df: d, tf: tf[tok]})
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].df != cands[j].df {
			return cands[i].df > cands[j].df
		}
		if cands[i].tf != cands[j].tf {
			return cands[i].tf > cands[j].tf
		}
		if len(cands[i].tok) != len(cands[j].tok) {
			return len(cands[i].tok) > len(cands[j].tok)
		}
		return cands[i].tok < cands[j].tok
	})
	var out []string
	for _, c := range cands {
		out = append(out, c.tok)
		if len(out) >= maxTerms {
			break
		}
	}
	return out
}

func isAllDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}

func isGenericRelatedNoise(tok string) bool {
	switch tok {
	case "pitfall", "decision", "environment", "preference", "rule", "note", "md", "src", "docs", "true", "false", "null", "none", "http", "https", "com", "org", "file", "path", "line", "test", "code", "json", "yaml", "toml":
		return true
	}
	return false
}

// Counts returns basic index health metrics for `status` and `doctor`.
type Counts struct {
	ActiveObs     int `json:"active_observations"`
	SupersededObs int `json:"superseded_observations"`
	Sessions      int `json:"indexed_sessions"`
	SessionTurns  int `json:"indexed_turns"`
}

func (s *Store) Counts() Counts {
	var c Counts
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM memory_obs WHERE status = 'active'`).Scan(&c.ActiveObs)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM memory_obs WHERE status = 'superseded'`).Scan(&c.SupersededObs)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&c.Sessions)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM session_turns`).Scan(&c.SessionTurns)
	return c
}
