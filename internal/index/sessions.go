package index

import (
	"bufio"
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/sondertara/agent-brain-cli/internal/config"
	"github.com/sondertara/agent-brain-cli/internal/defense"
	"github.com/sondertara/agent-brain-cli/internal/project"
	"github.com/sondertara/agent-brain-cli/internal/tokenize"
)

// SessionSyncStats reports incremental L2 session indexing progress.
type SessionSyncStats struct {
	SourcesScanned int     `json:"sources_scanned"`
	SourcesUpdated int     `json:"sources_updated"`
	SessionsTotal  int     `json:"sessions_total"`
	TurnsTotal     int     `json:"turns_total"`
	ElapsedMs      float64 `json:"elapsed_ms"`
}

type parsedTurn struct {
	TurnIdx   int
	Role      string
	CreatedAt string
	Content   string
}

type parsedSession struct {
	SessionID   string
	Agent       string
	Title       string
	CWD         string
	ProjectSlug string
	SourcePath  string
	UpdatedAt   string
	Turns       []parsedTurn
	Telemetry   SessionTelemetry
}

// SyncSessions incrementally indexes L2 raw sessions from enabled host agents.
func (s *Store) SyncSessions(cfg config.AppConfig, env *config.RuntimeEnv, force bool) (SessionSyncStats, error) {
	t0 := time.Now()
	var stats SessionSyncStats
	if !cfg.Sessions.IndexEnabled {
		stats.ElapsedMs = float64(time.Since(t0).Microseconds()) / 1000.0
		return stats, nil
	}
	maxChars := cfg.Sessions.MaxTurnChars
	if maxChars <= 0 {
		maxChars = 4000
	}
	dataDir := cfg.Storage.ResolvedDataDir(env)
	projMap := project.LoadProjectsMap(env)

	existing := make(map[string][2]int64)
	if !force {
		rows, err := s.db.Query(`SELECT source_key, mtime_ns, size_bytes FROM sync_state WHERE kind = 'session'`)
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
	} else {
		_, _ = s.db.Exec(`DELETE FROM session_telemetry`)
		_, _ = s.db.Exec(`DELETE FROM sessions_fts`)
		_, _ = s.db.Exec(`DELETE FROM session_turns`)
		_, _ = s.db.Exec(`DELETE FROM sessions`)
		_, _ = s.db.Exec(`DELETE FROM sync_state WHERE kind = 'session'`)
	}

	knownProjects := project.List(cfg, env)
	resolveSlug := func(sess *parsedSession) string {
		cwd := sess.CWD
		if cwd != "" {
			for bp, sl := range projMap {
				if cwd == bp || strings.HasPrefix(cwd, bp+string(filepath.Separator)) {
					return sl
				}
			}
			if m := project.Resolve(cwd, nil, dataDir, env); m != nil {
				return m.Slug
			}
		}
		// Fallback for unscoped / tmp cwds: count known project slug mentions across cwd, edits, and first 10 turns.
		if len(knownProjects) > 0 {
			var sb strings.Builder
			sb.WriteString(strings.ToLower(sess.CWD))
			sb.WriteByte(' ')
			sb.WriteString(strings.ToLower(sess.Title))
			sb.WriteByte(' ')
			for _, ed := range sess.Telemetry.EditedDirs {
				sb.WriteString(strings.ToLower(ed))
				sb.WriteByte(' ')
			}
			for i, t := range sess.Turns {
				if i >= 10 {
					break
				}
				sb.WriteString(strings.ToLower(truncateChars(t.Content, 800)))
				sb.WriteByte(' ')
			}
			hay := sb.String()
			bestSlug := ""
			bestHits := 2 // require >= 3 mentions
			for _, kp := range knownProjects {
				slugLow := strings.ToLower(kp.Slug)
				if len(slugLow) < 4 {
					continue
				}
				hits := strings.Count(hay, slugLow)
				if hits > bestHits {
					bestHits = hits
					bestSlug = kp.Slug
				}
			}
			if bestSlug != "" {
				return bestSlug
			}
		}
		return ""
	}

	// 1. Antigravity transcripts
	if slices.Contains(cfg.Sessions.Sources, "antigravity") {
		pattern := filepath.Join(env.Home, ".gemini", "antigravity", "brain", "*", ".system_generated", "logs", "transcript.jsonl")
		matches, _ := filepath.Glob(pattern)
		for _, path := range matches {
			stats.SourcesScanned++
			st, err := os.Stat(path)
			if err != nil || st.Size() == 0 {
				continue
			}
			key := "antigravity:" + path
			mt, sz := st.ModTime().UnixNano(), st.Size()
			if !force {
				if prev, ok := existing[key]; ok && prev[0] == mt && prev[1] == sz {
					continue
				}
			}
			sess := parseAntigravityTranscript(path, maxChars)
			if sess != nil && len(sess.Turns) > 0 {
				if sess.ProjectSlug == "" {
					sess.ProjectSlug = resolveSlug(sess)
				}
				if err := s.upsertSession(sess, key, mt, sz); err == nil {
					stats.SourcesUpdated++
				}
			}
		}
	}

	// 2. OMP sessions
	if slices.Contains(cfg.Sessions.Sources, "omp") {
		pattern := filepath.Join(env.Home, ".omp", "agent", "sessions", "*", "*.jsonl")
		matches, _ := filepath.Glob(pattern)
		for _, path := range matches {
			stats.SourcesScanned++
			st, err := os.Stat(path)
			if err != nil || st.Size() == 0 {
				continue
			}
			key := "omp:" + path
			mt, sz := st.ModTime().UnixNano(), st.Size()
			if !force {
				if prev, ok := existing[key]; ok && prev[0] == mt && prev[1] == sz {
					continue
				}
			}
			sess := parseOMPSession(path, maxChars)
			if sess != nil && len(sess.Turns) > 0 {
				sess.ProjectSlug = resolveSlug(sess)
				if err := s.upsertSession(sess, key, mt, sz); err == nil {
					stats.SourcesUpdated++
				}
			}
		}
	}

	// 3. Claude Code sessions
	if slices.Contains(cfg.Sessions.Sources, "claude") {
		pattern := filepath.Join(env.Home, ".claude", "projects", "*", "*.jsonl")
		matches, _ := filepath.Glob(pattern)
		for _, path := range matches {
			stats.SourcesScanned++
			st, err := os.Stat(path)
			if err != nil || st.Size() == 0 {
				continue
			}
			key := "claude:" + path
			mt, sz := st.ModTime().UnixNano(), st.Size()
			if !force {
				if prev, ok := existing[key]; ok && prev[0] == mt && prev[1] == sz {
					continue
				}
			}
			sess := parseClaudeSession(path, maxChars)
			if sess != nil && len(sess.Turns) > 0 {
				sess.ProjectSlug = resolveSlug(sess)
				if err := s.upsertSession(sess, key, mt, sz); err == nil {
					stats.SourcesUpdated++
				}
			}
		}
	}

	// 4. OpenCode SQLite DB (read-only)
	if slices.Contains(cfg.Sessions.Sources, "opencode") {
		ocDB := filepath.Join(env.DataHome, "opencode", "opencode.db")
		if st, err := os.Stat(ocDB); err == nil && st.Size() > 0 {
			stats.SourcesScanned++
			key := "opencode:" + ocDB
			mt, sz := st.ModTime().UnixNano(), st.Size()
			// Also check WAL mtime since SQLite WAL writes update -wal first.
			if wst, werr := os.Stat(ocDB + "-wal"); werr == nil {
				if wst.ModTime().UnixNano() > mt {
					mt = wst.ModTime().UnixNano()
				}
				sz += wst.Size()
			}
			if force || existing[key][0] != mt || existing[key][1] != sz {
				sessions := parseOpenCodeDB(ocDB, maxChars)
				updated := false
				for _, sess := range sessions {
					if len(sess.Turns) == 0 {
						continue
					}
					sess.ProjectSlug = resolveSlug(sess)
					if err := s.upsertSession(sess, "", 0, 0); err == nil {
						updated = true
					}
				}
				_, _ = s.db.Exec(
					`INSERT OR REPLACE INTO sync_state(source_key, kind, mtime_ns, size_bytes, extra) VALUES (?, 'session', ?, ?, '')`,
					key, mt, sz,
				)
				if updated {
					stats.SourcesUpdated++
				}
			}
		}
	}

	_ = s.db.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&stats.SessionsTotal)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM session_turns`).Scan(&stats.TurnsTotal)
	stats.ElapsedMs = float64(time.Since(t0).Microseconds()) / 1000.0
	return stats, nil
}

func (s *Store) upsertSession(sess *parsedSession, syncKey string, mt, sz int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	_, _ = tx.Exec(`DELETE FROM session_telemetry WHERE session_id = ?`, sess.SessionID)
	_, _ = tx.Exec(`DELETE FROM sessions_fts WHERE session_id = ?`, sess.SessionID)
	_, _ = tx.Exec(`DELETE FROM session_turns WHERE session_id = ?`, sess.SessionID)
	_, err = tx.Exec(
		`INSERT OR REPLACE INTO sessions(session_id, agent, title, cwd, project_slug, source_path, updated_at, turn_count)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		sess.SessionID, sess.Agent, sess.Title, sess.CWD, sess.ProjectSlug, sess.SourcePath, sess.UpdatedAt, len(sess.Turns),
	)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	skJSON, _ := json.Marshal(nonNilSlice(sess.Telemetry.SkillsLoaded))
	cmdJSON, _ := json.Marshal(nonNilSlice(sess.Telemetry.CmdStems))
	edJSON, _ := json.Marshal(nonNilSlice(sess.Telemetry.EditedDirs))
	peJSON, _ := json.Marshal(nonNilSlice(sess.Telemetry.PostSkillErrors))
	if _, err := tx.Exec(
		`INSERT OR REPLACE INTO session_telemetry(session_id, skills_loaded, cmd_stems, edited_dirs, tool_errors, post_skill_errors)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		sess.SessionID, string(skJSON), string(cmdJSON), string(edJSON), sess.Telemetry.ToolErrors, string(peJSON),
	); err != nil {
		_ = tx.Rollback()
		return err
	}
	titleTok := tokenize.IndexText(sess.Title + " " + sess.ProjectSlug)
	for _, t := range sess.Turns {
		clean := defense.Redact(t.Content)
		_, err := tx.Exec(
			`INSERT INTO session_turns(session_id, turn_idx, role, created_at, content) VALUES (?, ?, ?, ?, ?)`,
			sess.SessionID, t.TurnIdx, t.Role, t.CreatedAt, clean,
		)
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		tok := tokenize.IndexText(clean)
		_, err = tx.Exec(
			`INSERT INTO sessions_fts(session_id, turn_idx, agent, project_slug, title_tok, content_tok) VALUES (?, ?, ?, ?, ?, ?)`,
			sess.SessionID, t.TurnIdx, sess.Agent, sess.ProjectSlug, titleTok, tok,
		)
		if err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	if syncKey != "" {
		_, err = tx.Exec(
			`INSERT OR REPLACE INTO sync_state(source_key, kind, mtime_ns, size_bytes, extra) VALUES (?, 'session', ?, ?, '')`,
			syncKey, mt, sz,
		)
		if err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

func truncateChars(s string, maxChars int) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) <= maxChars {
		return s
	}
	return strings.TrimSpace(string(runes[:maxChars])) + " …"
}

var (
	userReqRe   = regexp.MustCompile(`(?s)<USER_REQUEST>\s*(.*?)\s*</USER_REQUEST>`)
	wsSnapRe    = regexp.MustCompile(`Workspace:\s*(/[^\s\n]+)`)
	activeProRe = regexp.MustCompile("Active Project:\\s*`([^`]+)`")
)

func parseAntigravityTranscript(path string, maxChars int) *parsedSession {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	// path = .../.gemini/antigravity/brain/<cid>/.system_generated/logs/transcript.jsonl
	cid := filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(path))))
	sess := &parsedSession{
		SessionID:  "agy:" + cid,
		Agent:      "antigravity",
		SourcePath: path,
	}

	reader := bufio.NewReaderSize(f, 256*1024)
	tel := newTelemetryCollector()
	turnIdx := 0
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			// Fast byte check for non-zero shell exit codes in tool responses.
			if bytes.Contains(line, []byte(`"GENERIC"`)) &&
				bytes.Contains(line, []byte("Command exited with code ")) &&
				!bytes.Contains(line, []byte("Command exited with code 0")) {
				tel.RecordError()
			}
			// Fast pre-check before JSON unmarshal.
			if bytes.Contains(line, []byte(`"USER_INPUT"`)) ||
				bytes.Contains(line, []byte(`"PLANNER_RESPONSE"`)) ||
				(sess.CWD == "" && bytes.Contains(line, []byte(`"SYSTEM_MESSAGE"`))) {
				var row struct {
					Type      string `json:"type"`
					CreatedAt string `json:"created_at"`
					Content   string `json:"content"`
					ToolCalls []struct {
						Name string         `json:"name"`
						Args map[string]any `json:"args"`
					} `json:"tool_calls"`
				}
				if json.Unmarshal(line, &row) == nil {
					switch row.Type {
					case "SYSTEM_MESSAGE":
						if sess.CWD == "" {
							if m := wsSnapRe.FindStringSubmatch(row.Content); m != nil {
								sess.CWD = m[1]
							}
						}
						if sess.ProjectSlug == "" {
							if m := activeProRe.FindStringSubmatch(row.Content); m != nil {
								sess.ProjectSlug = m[1]
							}
						}
					case "USER_INPUT":
						txt := row.Content
						if m := userReqRe.FindStringSubmatch(txt); m != nil {
							txt = m[1]
						}
						txt = truncateChars(txt, maxChars)
						if txt != "" {
							if sess.Title == "" {
								sess.Title = truncateChars(strings.Split(txt, "\n")[0], 80)
							}
							sess.UpdatedAt = row.CreatedAt
							sess.Turns = append(sess.Turns, parsedTurn{
								TurnIdx:   turnIdx,
								Role:      "user",
								CreatedAt: row.CreatedAt,
								Content:   txt,
							})
							turnIdx++
						}
					case "PLANNER_RESPONSE":
						for _, tc := range row.ToolCalls {
							switch tc.Name {
							case "read_file":
								tel.RecordSkillRef(unquoteMaybeJSON(tc.Args["Path"]))
							case "run_command":
								tel.RecordShellCommand(unquoteMaybeJSON(tc.Args["CommandLine"]))
							case "mcp_agy-fast_fast_run_checks":
								for _, item := range parseMapSliceMaybeJSON(tc.Args["commands"]) {
									if c, ok := item["command"].(string); ok {
										tel.RecordShellCommand(c)
									}
								}
							case "edit_file", "write_file":
								tel.RecordEditPath(unquoteMaybeJSON(tc.Args["Path"]))
							case "mcp_agy-fast_fast_apply_edits":
								for _, item := range parseMapSliceMaybeJSON(tc.Args["edits"]) {
									if p, ok := item["path"].(string); ok {
										tel.RecordEditPath(p)
									}
								}
							}
						}
						txt := truncateChars(row.Content, maxChars)
						if txt != "" {
							sess.UpdatedAt = row.CreatedAt
							sess.Turns = append(sess.Turns, parsedTurn{
								TurnIdx:   turnIdx,
								Role:      "assistant",
								CreatedAt: row.CreatedAt,
								Content:   txt,
							})
							turnIdx++
						}
					}
				}
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			break
		}
	}
	sess.Telemetry = tel.Build()
	return sess
}

func parseOMPSession(path string, maxChars int) *parsedSession {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	base := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	sess := &parsedSession{
		SessionID:  "omp:" + base,
		Agent:      "omp",
		SourcePath: path,
	}

	reader := bufio.NewReaderSize(f, 512*1024)
	tel := newTelemetryCollector()
	turnIdx := 0
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			if bytes.Contains(line, []byte(`"role":"toolResult"`)) &&
				(bytes.Contains(line, []byte(`"isError":true`)) ||
					(bytes.Contains(line, []byte("exited with code ")) && !bytes.Contains(line, []byte("exited with code 0")))) {
				tel.RecordError()
			}
			isHeader := bytes.Contains(line, []byte(`"type":"session"`)) || bytes.Contains(line, []byte(`"type":"title"`))
			isMsg := bytes.Contains(line, []byte(`"type":"message"`)) &&
				(bytes.Contains(line, []byte(`"role":"user"`)) || bytes.Contains(line, []byte(`"role":"assistant"`)))
			if isHeader || isMsg {
				var row struct {
					Type      string `json:"type"`
					ID        string `json:"id"`
					Title     string `json:"title"`
					CWD       string `json:"cwd"`
					Timestamp string `json:"timestamp"`
					Message   *struct {
						Role    string          `json:"role"`
						Content json.RawMessage `json:"content"`
					} `json:"message"`
				}
				if json.Unmarshal(line, &row) == nil {
					switch row.Type {
					case "title":
						if row.Title != "" {
							sess.Title = row.Title
						}
					case "session":
						if row.ID != "" {
							sess.SessionID = "omp:" + row.ID
						}
						if row.CWD != "" {
							sess.CWD = row.CWD
						}
						if row.Timestamp != "" {
							sess.UpdatedAt = row.Timestamp
						}
					case "message":
						if row.Message != nil && (row.Message.Role == "user" || row.Message.Role == "assistant") {
							if row.Message.Role == "assistant" {
								extractOMPToolCalls(row.Message.Content, tel)
							}
							txt := truncateChars(extractTextContent(row.Message.Content), maxChars)
							if txt != "" {
								if sess.Title == "" && row.Message.Role == "user" {
									sess.Title = truncateChars(strings.Split(txt, "\n")[0], 80)
								}
								if row.Timestamp != "" {
									sess.UpdatedAt = row.Timestamp
								}
								sess.Turns = append(sess.Turns, parsedTurn{
									TurnIdx:   turnIdx,
									Role:      row.Message.Role,
									CreatedAt: row.Timestamp,
									Content:   txt,
								})
								turnIdx++
							}
						}
					}
				}
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			break
		}
	}
	sess.Telemetry = tel.Build()
	return sess
}

func parseClaudeSession(path string, maxChars int) *parsedSession {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	base := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	sess := &parsedSession{
		SessionID:  "claude:" + base,
		Agent:      "claude",
		SourcePath: path,
	}

	reader := bufio.NewReaderSize(f, 512*1024)
	tel := newTelemetryCollector()
	turnIdx := 0
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			if bytes.Contains(line, []byte(`"is_error":true`)) {
				tel.RecordError()
			}
			if bytes.Contains(line, []byte(`"user"`)) || bytes.Contains(line, []byte(`"assistant"`)) {
				var row struct {
					Type      string `json:"type"`
					SessionID string `json:"sessionId"`
					CWD       string `json:"cwd"`
					Timestamp string `json:"timestamp"`
					Message   *struct {
						Role    string          `json:"role"`
						Content json.RawMessage `json:"content"`
					} `json:"message"`
				}
				if json.Unmarshal(line, &row) == nil {
					if row.SessionID != "" {
						sess.SessionID = "claude:" + row.SessionID
					}
					if row.CWD != "" && sess.CWD == "" {
						sess.CWD = row.CWD
					}
					if row.Message != nil && (row.Message.Role == "user" || row.Message.Role == "assistant") {
						if row.Message.Role == "assistant" {
							extractClaudeToolUses(row.Message.Content, tel)
						}
						txt := truncateChars(extractTextContent(row.Message.Content), maxChars)
						if txt != "" {
							if sess.Title == "" && row.Message.Role == "user" {
								sess.Title = truncateChars(strings.Split(txt, "\n")[0], 80)
							}
							if row.Timestamp != "" {
								sess.UpdatedAt = row.Timestamp
							}
							sess.Turns = append(sess.Turns, parsedTurn{
								TurnIdx:   turnIdx,
								Role:      row.Message.Role,
								CreatedAt: row.Timestamp,
								Content:   txt,
							})
							turnIdx++
						}
					}
				}
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			break
		}
	}
	sess.Telemetry = tel.Build()
	return sess
}

func parseOpenCodeDB(dbPath string, maxChars int) []*parsedSession {
	dsn := fmt.Sprintf("file:%s?mode=ro&_pragma=busy_timeout(2000)", dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil
	}
	defer db.Close()

	// Query OpenCode v2 tables (`session_v2` + `session_message`).
	rows, err := db.Query(`SELECT id, COALESCE(title, ''), COALESCE(directory, ''), time_updated FROM session_v2 ORDER BY time_updated DESC`)
	if err != nil {
		return nil
	}
	defer rows.Close()

	sessMap := make(map[string]*parsedSession)
	var ordered []*parsedSession
	for rows.Next() {
		var id, title, dir string
		var updatedMs int64
		if rows.Scan(&id, &title, &dir, &updatedMs) != nil {
			continue
		}
		ts := ""
		if updatedMs > 0 {
			ts = time.UnixMilli(updatedMs).UTC().Format(time.RFC3339)
		}
		ps := &parsedSession{
			SessionID:  "opencode:" + id,
			Agent:      "opencode",
			Title:      title,
			CWD:        dir,
			SourcePath: dbPath,
			UpdatedAt:  ts,
		}
		sessMap[id] = ps
		ordered = append(ordered, ps)
	}
	if len(ordered) == 0 {
		return nil
	}

	mrows, err := db.Query(`SELECT session_id, type, time_created, data FROM session_message WHERE type IN ('user', 'assistant') ORDER BY session_id, seq`)
	if err != nil {
		return nil
	}
	defer mrows.Close()

	telBySID := make(map[string]*telemetryCollector, len(ordered))
	for _, ps := range ordered {
		telBySID[ps.SessionID] = newTelemetryCollector()
	}

	for mrows.Next() {
		var sid, mtype, rawData string
		var createdMs int64
		if mrows.Scan(&sid, &mtype, &createdMs, &rawData) != nil {
			continue
		}
		ps := sessMap[sid]
		if ps == nil {
			continue
		}
		var payload struct {
			Text    string          `json:"text"`
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal([]byte(rawData), &payload) != nil {
			continue
		}
		if mtype == "assistant" && len(payload.Content) > 0 {
			extractOpenCodeTools(payload.Content, telBySID[ps.SessionID])
		}
		txt := payload.Text
		if txt == "" && len(payload.Content) > 0 {
			txt = extractTextContent(payload.Content)
		}
		txt = truncateChars(txt, maxChars)
		if txt == "" {
			continue
		}
		ts := ""
		if createdMs > 0 {
			ts = time.UnixMilli(createdMs).UTC().Format(time.RFC3339)
		}
		ps.Turns = append(ps.Turns, parsedTurn{
			TurnIdx:   len(ps.Turns),
			Role:      mtype,
			CreatedAt: ts,
			Content:   txt,
		})
	}
	for _, ps := range ordered {
		if tc := telBySID[ps.SessionID]; tc != nil {
			ps.Telemetry = tc.Build()
		}
	}
	return ordered
}

func nonNilSlice(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func extractOMPToolCalls(raw json.RawMessage, tel *telemetryCollector) {
	if tel == nil || !bytes.Contains(raw, []byte(`"toolCall"`)) {
		return
	}
	var blocks []struct {
		Type      string         `json:"type"`
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return
	}
	for _, b := range blocks {
		if b.Type != "toolCall" {
			continue
		}
		switch b.Name {
		case "read":
			if p, ok := b.Arguments["path"].(string); ok {
				tel.RecordSkillRef(p)
			}
		case "bash":
			if c, ok := b.Arguments["command"].(string); ok {
				tel.RecordShellCommand(c)
			}
		case "edit", "write":
			if p, ok := b.Arguments["path"].(string); ok {
				tel.RecordEditPath(p)
			}
		}
	}
}

func extractClaudeToolUses(raw json.RawMessage, tel *telemetryCollector) {
	if tel == nil || !bytes.Contains(raw, []byte(`"tool_use"`)) {
		return
	}
	var blocks []struct {
		Type  string         `json:"type"`
		Name  string         `json:"name"`
		Input map[string]any `json:"input"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return
	}
	for _, b := range blocks {
		if b.Type != "tool_use" {
			continue
		}
		switch b.Name {
		case "Read":
			if p, ok := b.Input["file_path"].(string); ok {
				tel.RecordSkillRef(p)
			}
		case "Skill":
			if sk, ok := b.Input["skill"].(string); ok {
				tel.RecordSkillRef(sk)
			}
		case "Bash":
			if c, ok := b.Input["command"].(string); ok {
				tel.RecordShellCommand(c)
			}
		case "Edit", "Write", "MultiEdit":
			if p, ok := b.Input["file_path"].(string); ok {
				tel.RecordEditPath(p)
			}
		}
	}
}

func extractOpenCodeTools(raw json.RawMessage, tel *telemetryCollector) {
	if tel == nil || !bytes.Contains(raw, []byte(`"tool"`)) {
		return
	}
	var blocks []struct {
		Type  string `json:"type"`
		Name  string `json:"name"`
		State *struct {
			Status string         `json:"status"`
			Input  map[string]any `json:"input"`
		} `json:"state"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return
	}
	for _, b := range blocks {
		if b.Type != "tool" || b.State == nil {
			continue
		}
		switch b.Name {
		case "skill":
			if id, ok := b.State.Input["id"].(string); ok {
				tel.RecordSkillRef(id)
			}
		case "read":
			if p, ok := b.State.Input["path"].(string); ok {
				tel.RecordSkillRef(p)
			}
		case "shell":
			if c, ok := b.State.Input["command"].(string); ok {
				tel.RecordShellCommand(c)
			}
		case "edit", "write":
			if p, ok := b.State.Input["path"].(string); ok {
				tel.RecordEditPath(p)
			}
		}
		if b.State.Status == "error" {
			tel.RecordError()
		}
	}
}

func extractTextContent(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return ""
	}
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return s
		}
		return ""
	}
	if raw[0] == '[' {
		var blocks []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(raw, &blocks) == nil {
			var parts []string
			for _, b := range blocks {
				if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
					parts = append(parts, b.Text)
				}
			}
			return strings.Join(parts, "\n")
		}
	}
	return ""
}

// SessionSearchOpts configures L2 raw session search.
type SessionSearchOpts struct {
	Query       string
	Agent       string // optional filter: antigravity, omp, opencode, claude
	ProjectSlug string // optional filter
	Limit       int
}

// SessionHit is a single ranked turn match in an archived session.
type SessionHit struct {
	SessionID    string   `json:"session_id"`
	Agent        string   `json:"agent"`
	Title        string   `json:"title"`
	CWD          string   `json:"cwd,omitempty"`
	ProjectSlug  string   `json:"project_slug,omitempty"`
	TurnIdx      int      `json:"turn_idx"`
	Role         string   `json:"role"`
	CreatedAt    string   `json:"created_at,omitempty"`
	Snippet      string   `json:"snippet"`
	MissingTerms []string `json:"missing_terms,omitempty"`
	Score        float64  `json:"score"`
}

// SessionSearchResult wraps L2 session search output with ladder rung & evidence.
type SessionSearchResult struct {
	Query         string       `json:"query"`
	QueryTerms    []string     `json:"query_terms"`
	SearchRung    string       `json:"search_rung"`
	CorpusMissing []string     `json:"corpus_missing,omitempty"`
	RelatedTerms  []string     `json:"related_terms,omitempty"`
	ElapsedMs     float64      `json:"elapsed_ms"`
	Hits          []SessionHit `json:"hits"`
}

type rawSessionTurn struct {
	hit         SessionHit
	fullContent string
	updatedAt   string
	score       float64
}

// SearchSessions searches L2 raw multi-agent session logs using a 2-rung search ladder
// (exact -> relaxed+aliases), 40-token ASCII proximity bonus, gentle recency boost,
// and per-session Top-3 turn folding (Brain4Agent D-037/D-042 + deja-vu).
func (s *Store) SearchSessions(opts SessionSearchOpts) (SessionSearchResult, error) {
	t0 := time.Now()
	if opts.Limit <= 0 {
		opts.Limit = 8
	}
	if opts.Limit > 25 {
		opts.Limit = 25
	}
	var res SessionSearchResult
	res.Query = opts.Query
	baseTerms := tokenize.QueryTerms(opts.Query)
	res.QueryTerms = baseTerms
	if len(baseTerms) == 0 {
		res.ElapsedMs = float64(time.Since(t0).Microseconds()) / 1000.0
		return res, nil
	}

	// O(1) EXISTS check per query term for corpus_missing evidence.
	for i, qt := range baseTerms {
		if i >= 10 {
			break
		}
		expr := tokenize.BuildFTSExprFromTerms([]string{qt}, true)
		if expr == "" {
			continue
		}
		var exists int
		if err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM sessions_fts WHERE sessions_fts MATCH ?)`, expr).Scan(&exists); err == nil && exists == 0 {
			res.CorpusMissing = append(res.CorpusMissing, qt)
		}
	}

	// Rung 1: Exact AND for focused 2..5-term queries; OR for 1-term or long queries.
	res.SearchRung = "exact"
	strictAnd := len(baseTerms) >= 2 && len(baseTerms) <= 5
	expr1 := tokenize.BuildFTSExprFromTerms(baseTerms, strictAnd)
	rawTurns, err := s.querySessionsFTS(expr1, opts, baseTerms, opts.Limit*12)
	if err != nil {
		return res, err
	}

	// Rung 2: Relaxed OR + deterministic engineering alias expansion if distinct sessions < minDesired.
	if countDistinctSessions(rawTurns) < min(opts.Limit, 3) {
		expanded := tokenize.ExpandAliases(opts.Query, baseTerms)
		expr2 := tokenize.BuildFTSExprFromTerms(expanded, false)
		if expr2 != "" && expr2 != expr1 {
			turns2, err2 := s.querySessionsFTS(expr2, opts, baseTerms, opts.Limit*12)
			if err2 == nil && len(turns2) > 0 {
				rawTurns = mergeRawSessionTurns(rawTurns, turns2)
				res.SearchRung = "relaxed"
			}
		}
	}

	// Session Folding (Brain4Agent D-037): group candidate turns by session_id, keep the
	// best turn for snippet display, and fold 2nd (+0.20x) and 3rd (+0.10x) best turns
	// into the session score so sessions focused on the topic outrank passing mentions.
	grouped := make(map[string][]rawSessionTurn)
	for _, rt := range rawTurns {
		grouped[rt.hit.SessionID] = append(grouped[rt.hit.SessionID], rt)
	}

	type foldedSession struct {
		best   rawSessionTurn
		folded float64
	}
	folded := make([]foldedSession, 0, len(grouped))
	now := time.Now()
	for _, turns := range grouped {
		sort.Slice(turns, func(i, j int) bool { return turns[i].score > turns[j].score })
		total := turns[0].score
		if len(turns) > 1 {
			total += 0.20 * turns[1].score
		}
		if len(turns) > 2 {
			total += 0.10 * turns[2].score
		}
		// Gentle L2-only recency boost (1.0 + 0.15/(1 + ageDays/30)): recent sessions win ties,
		// older sessions floor at 1.0x and are never filtered out.
		total *= recencyBoostFactor(turns[0].updatedAt, turns[0].hit.CreatedAt, now)
		best := turns[0]
		best.hit.Score = math.Round(total*1000) / 1000
		folded = append(folded, foldedSession{best: best, folded: total})
	}
	sort.Slice(folded, func(i, j int) bool { return folded[i].folded > folded[j].folded })
	if len(folded) > opts.Limit {
		folded = folded[:opts.Limit]
	}

	hits := make([]SessionHit, 0, len(folded))
	topTexts := make([]string, 0, 3)
	for i, f := range folded {
		h := f.best.hit
		// Compute missing_terms evidence for this session's best turn + title.
		docToks := make(map[string]bool)
		for _, tok := range tokenize.Extract(h.Title+" "+f.best.fullContent, true) {
			docToks[tok] = true
		}
		var missing []string
		for _, qt := range baseTerms {
			if !docToks[qt] {
				missing = append(missing, qt)
			}
		}
		if len(missing) > 0 && len(missing) < len(baseTerms) {
			h.MissingTerms = missing
		}
		hits = append(hits, h)
		if i < 3 {
			topTexts = append(topTexts, h.Title+" "+h.Snippet)
		}
	}
	res.Hits = hits
	res.RelatedTerms = extractRelatedTerms(topTexts, baseTerms, 5)
	res.ElapsedMs = float64(time.Since(t0).Microseconds()) / 1000.0
	return res, nil
}

func (s *Store) querySessionsFTS(ftsExpr string, opts SessionSearchOpts, baseTerms []string, maxRows int) ([]rawSessionTurn, error) {
	if ftsExpr == "" {
		return nil, nil
	}
	sqlStr := `
		SELECT st.session_id, s.agent, s.title, s.cwd, s.project_slug, s.updated_at,
		       st.turn_idx, st.role, st.created_at, st.content,
		       bm25(sessions_fts, 0.0, 0.0, 0.0, 0.0, 0.6, 2.5) AS rank
		FROM sessions_fts
		JOIN session_turns st ON st.session_id = sessions_fts.session_id AND st.turn_idx = sessions_fts.turn_idx
		JOIN sessions s ON s.session_id = st.session_id
		WHERE sessions_fts MATCH ?`
	args := []any{ftsExpr}
	if a := strings.TrimSpace(opts.Agent); a != "" {
		sqlStr += ` AND s.agent = ?`
		args = append(args, a)
	}
	if p := strings.TrimSpace(opts.ProjectSlug); p != "" {
		sqlStr += ` AND s.project_slug = ?`
		args = append(args, p)
	}
	sqlStr += ` ORDER BY rank LIMIT ?`
	args = append(args, maxRows)

	rows, err := s.db.Query(sqlStr, args...)
	if err != nil {
		return nil, fmt.Errorf("sessions_fts query: %w", err)
	}
	defer rows.Close()

	var out []rawSessionTurn
	for rows.Next() {
		var rt rawSessionTurn
		var rank float64
		if rows.Scan(
			&rt.hit.SessionID, &rt.hit.Agent, &rt.hit.Title, &rt.hit.CWD, &rt.hit.ProjectSlug, &rt.updatedAt,
			&rt.hit.TurnIdx, &rt.hit.Role, &rt.hit.CreatedAt, &rt.fullContent, &rank,
		) != nil {
			continue
		}
		score := math.Abs(rank)
		lowBody := strings.ToLower(rt.fullContent)
		bodyMatched := false
		for _, t := range baseTerms {
			if strings.Contains(lowBody, strings.ToLower(t)) {
				bodyMatched = true
				break
			}
		}
		if !bodyMatched {
			// Demote pure title-only turns (e.g. "hello" / "可以") below actual body matches.
			score *= 0.35
		} else {
			// 40-token ASCII proximity bonus (Brain4Agent D-042) for long turns.
			if prox := tokenize.ProximityScore(rt.fullContent, baseTerms, 40); prox > 0 {
				score *= (1.0 + 0.25*prox)
			}
		}
		rt.hit.Snippet = makeFocusedSnippet(rt.fullContent, baseTerms, 320)
		rt.score = score
		out = append(out, rt)
	}
	return out, nil
}

func countDistinctSessions(turns []rawSessionTurn) int {
	seen := make(map[string]struct{}, len(turns))
	for _, t := range turns {
		seen[t.hit.SessionID] = struct{}{}
	}
	return len(seen)
}

func mergeRawSessionTurns(a, b []rawSessionTurn) []rawSessionTurn {
	type key struct {
		sid  string
		turn int
	}
	seen := make(map[key]int, len(a)+len(b))
	out := make([]rawSessionTurn, 0, len(a)+len(b))
	for _, t := range a {
		k := key{t.hit.SessionID, t.hit.TurnIdx}
		seen[k] = len(out)
		out = append(out, t)
	}
	for _, t := range b {
		k := key{t.hit.SessionID, t.hit.TurnIdx}
		if idx, ok := seen[k]; ok {
			if t.score > out[idx].score {
				out[idx] = t
			}
			continue
		}
		seen[k] = len(out)
		out = append(out, t)
	}
	return out
}

func recencyBoostFactor(updatedAt, createdAt string, now time.Time) float64 {
	tsStr := strings.TrimSpace(updatedAt)
	if tsStr == "" {
		tsStr = strings.TrimSpace(createdAt)
	}
	if tsStr == "" {
		return 1.0
	}
	var parsed time.Time
	var err error
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		parsed, err = time.Parse(layout, tsStr)
		if err == nil {
			break
		}
	}
	if err != nil {
		return 1.0
	}
	ageDays := now.Sub(parsed).Hours() / 24.0
	if ageDays < 0 {
		ageDays = 0
	}
	return 1.0 + 0.15/(1.0+ageDays/30.0)
}

func makeFocusedSnippet(content string, terms []string, maxRunes int) string {
	flat := strings.Join(strings.Fields(content), " ")
	runes := []rune(flat)
	if len(runes) <= maxRunes {
		return flat
	}
	low := strings.ToLower(flat)
	bestByte := -1
	for _, t := range terms {
		if idx := strings.Index(low, strings.ToLower(t)); idx >= 0 {
			if bestByte < 0 || idx < bestByte {
				bestByte = idx
			}
		}
	}
	if bestByte < 0 {
		return string(runes[:maxRunes]) + " …"
	}
	// Convert byte offset to rune offset
	runePos := len([]rune(flat[:bestByte]))
	start := runePos - maxRunes/4
	if start < 0 {
		start = 0
	}
	end := start + maxRunes
	if end > len(runes) {
		end = len(runes)
		start = max(0, end-maxRunes)
	}
	prefix := ""
	if start > 0 {
		prefix = "… "
	}
	suffix := ""
	if end < len(runes) {
		suffix = " …"
	}
	return prefix + string(runes[start:end]) + suffix
}

// SessionTurnView is a single verbatim turn returned by ReadSession.
type SessionTurnView struct {
	TurnIdx   int    `json:"turn_idx"`
	Role      string `json:"role"`
	CreatedAt string `json:"created_at,omitempty"`
	Content   string `json:"content"`
}

// SessionReadResult returns metadata plus a bounded verbatim turn window.
type SessionReadResult struct {
	SessionID   string            `json:"session_id"`
	Agent       string            `json:"agent"`
	Title       string            `json:"title"`
	CWD         string            `json:"cwd,omitempty"`
	ProjectSlug string            `json:"project_slug,omitempty"`
	TotalTurns  int               `json:"total_turns"`
	FromTurn    int               `json:"from_turn"`
	ToTurn      int               `json:"to_turn"`
	Truncated   bool              `json:"truncated"`
	Turns       []SessionTurnView `json:"turns"`
}

// ReadSession reads a bounded verbatim window `[fromTurn..toTurn]` from an archived session.
func (s *Store) ReadSession(sessionID string, fromTurn, toTurn, maxChars int) (SessionReadResult, error) {
	var res SessionReadResult
	if maxChars <= 0 {
		maxChars = 16000
	}
	if fromTurn < 0 {
		fromTurn = 0
	}
	if toTurn < fromTurn {
		toTurn = fromTurn + 10
	}
	// Support passing bare UUID or prefixed `agy:<id>` / `omp:<id>` / `opencode:<id>`.
	resolvedID := sessionID
	err := s.db.QueryRow(
		`SELECT session_id, agent, title, cwd, project_slug, turn_count FROM sessions WHERE session_id = ?`,
		sessionID,
	).Scan(&res.SessionID, &res.Agent, &res.Title, &res.CWD, &res.ProjectSlug, &res.TotalTurns)
	if err != nil {
		err2 := s.db.QueryRow(
			`SELECT session_id, agent, title, cwd, project_slug, turn_count FROM sessions WHERE session_id LIKE ? ORDER BY updated_at DESC LIMIT 1`,
			"%:"+sessionID,
		).Scan(&res.SessionID, &res.Agent, &res.Title, &res.CWD, &res.ProjectSlug, &res.TotalTurns)
		if err2 != nil {
			return res, fmt.Errorf("session %q not found in L2 index", sessionID)
		}
		resolvedID = res.SessionID
	}
	res.FromTurn = fromTurn
	res.ToTurn = toTurn

	rows, err := s.db.Query(
		`SELECT turn_idx, role, created_at, content FROM session_turns WHERE session_id = ? AND turn_idx BETWEEN ? AND ? ORDER BY turn_idx`,
		resolvedID, fromTurn, toTurn,
	)
	if err != nil {
		return res, err
	}
	defer rows.Close()

	used := 0
	for rows.Next() {
		var tv SessionTurnView
		if rows.Scan(&tv.TurnIdx, &tv.Role, &tv.CreatedAt, &tv.Content) != nil {
			continue
		}
		cost := len([]rune(tv.Content))
		if len(res.Turns) > 0 && used+cost > maxChars {
			res.Truncated = true
			break
		}
		if cost > maxChars {
			tv.Content = truncateChars(tv.Content, maxChars)
			res.Truncated = true
		}
		res.Turns = append(res.Turns, tv)
		used += len([]rune(tv.Content))
	}
	return res, nil
}
