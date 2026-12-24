package mcp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/sondertara/agent-brain-cli/internal/config"
	"github.com/sondertara/agent-brain-cli/internal/harvest"
	"github.com/sondertara/agent-brain-cli/internal/index"
	"github.com/sondertara/agent-brain-cli/internal/project"
	"github.com/sondertara/agent-brain-cli/internal/vault"
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      any       `json:"id"`
	Result  any       `json:"result,omitempty"`
	Error   *rpcError `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Server serves the 7-tool Agent Brain v2 MCP protocol over stdio.
type Server struct {
	Env *config.RuntimeEnv
	Cfg config.AppConfig
}

func NewServer(env *config.RuntimeEnv, cfg config.AppConfig) *Server {
	return &Server{Env: env, Cfg: cfg}
}

func (s *Server) ServeStdio(in io.Reader, out io.Writer) error {
	reader := bufio.NewReaderSize(in, 1024*1024)
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)

	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := strings.TrimSpace(string(line))
			if trimmed == "" {
				if err == io.EOF {
					return nil
				}
				continue
			}
			// Support optional Content-Length header framing gracefully.
			if strings.HasPrefix(strings.ToLower(trimmed), "content-length:") {
				var n int
				_, _ = fmt.Sscanf(trimmed[len("content-length:"):], "%d", &n)
				// Read remaining headers until blank line.
				for {
					hdr, herr := reader.ReadString('\n')
					if herr != nil || strings.TrimSpace(hdr) == "" {
						break
					}
				}
				if n > 0 {
					body := make([]byte, n)
					if _, rerr := io.ReadFull(reader, body); rerr != nil {
						return rerr
					}
					if resp := s.handleRaw(body); resp != nil {
						_ = enc.Encode(resp)
					}
				}
				continue
			}
			if resp := s.handleRaw([]byte(trimmed)); resp != nil {
				if werr := enc.Encode(resp); werr != nil {
					return werr
				}
			}
		}
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}

func (s *Server) handleRaw(raw []byte) *rpcResponse {
	var req rpcRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return &rpcResponse{
			JSONRPC: "2.0",
			Error:   &rpcError{Code: -32700, Message: "parse error: " + err.Error()},
		}
	}
	// Notifications have no ID and expect no response.
	if req.ID == nil && strings.HasPrefix(req.Method, "notifications/") {
		return nil
	}
	switch req.Method {
	case "initialize":
		proto := "2024-11-05"
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if json.Unmarshal(req.Params, &p) == nil && p.ProtocolVersion != "" {
			proto = p.ProtocolVersion
		}
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": proto,
				"capabilities": map[string]any{
					"tools": map[string]any{"listChanged": false},
				},
				"serverInfo": map[string]any{
					"name":    "agent-brain",
					"version": config.Version,
				},
				"instructions": "L0/L1 memory baseline is injected at SessionStart. Use memory_search/session_search/session_read/session_sql only when cross-project notes or archived L2 session details are needed; use memory_write/memory_supersede for durable rules, decisions, and pitfalls (secrets are blocked by Memory Defense); use harvest_candidates during /learn or periodic consolidation.",
			},
		}
	case "ping":
		return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}
	case "tools/list":
		return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"tools": toolDefinitions()}}
	case "tools/call":
		return s.handleToolCall(req)
	default:
		if req.ID == nil {
			return nil
		}
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: "method not found: " + req.Method},
		}
	}
}

func toolDefinitions() []map[string]any {
	return []map[string]any{
		{
			"name":        "memory_search",
			"description": "Search curated L1 Markdown memory observations (domains, playbooks, project pitfalls/decisions) with staged 3-rung FTS5 BM25 (exact -> relaxed -> fuzzy), evidence reporting (corpus_missing/related_terms), 1-hop wikilinks, and automatic superseded_by redirection.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query":              map[string]any{"type": "string", "description": "Keywords, symbols, error message, or topic to search"},
					"scope":              map[string]any{"type": "string", "description": "Optional filter: all (default), global, project, or a specific project slug"},
					"cwd":                map[string]any{"type": "string", "description": "Optional working directory to resolve active project boost"},
					"include_superseded": map[string]any{"type": "boolean", "description": "Include superseded historical observations (default false)"},
					"limit":              map[string]any{"type": "integer", "description": "Max results (default 8, max 30)"},
					"explain":            map[string]any{"type": "boolean", "description": "Include BM25 score breakdown and matched terms"},
				},
				"required": []string{"query"},
			},
		},
		{
			"name":        "memory_write",
			"description": "Write a new atomic, self-contained observation to a Markdown note under ~/agent-brain/memory/ (enforces Memory Defense secret check and updates FTS5 index).",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"file_path": map[string]any{"type": "string", "description": "Relative path under memory/, e.g. domains/go.md, playbooks/foo.md, projects/<slug>/pitfalls.md"},
					"category":  map[string]any{"type": "string", "description": "Observation category, e.g. pitfall, decision, preference, environment, runbook"},
					"content":   map[string]any{"type": "string", "description": "Single-line self-contained factual statement (no secrets)"},
					"title":     map[string]any{"type": "string", "description": "Optional note title when creating a new file"},
					"tags":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional frontmatter tags when creating a new file"},
					"keywords":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional 2-5 bilingual/colloquial search keywords stored inline as kw:... for zero-embedding recall"},
					"anchor":    map[string]any{"type": "string", "description": "Optional Git code anchor path@sha (e.g. src/server.go@40ba5a3) for staleness detection"},
					"rests_on":  map[string]any{"type": "string", "description": "Optional assumption this decision rests on"},
				},
				"required": []string{"file_path", "category", "content"},
			},
		},
		{
			"name":        "memory_supersede",
			"description": "Replace an outdated or contradicted observation by ID: marks the old entry [superseded:<new_id> | rationale:...] and records the new active observation.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"old_id":        map[string]any{"type": "string", "description": "Existing 8-char observation ID from memory_search"},
					"new_content":   map[string]any{"type": "string", "description": "Replacement self-contained observation content"},
					"rationale":     map[string]any{"type": "string", "description": "Why the old observation was superseded"},
					"category":      map[string]any{"type": "string", "description": "Optional new category (defaults to old category)"},
					"keywords":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional updated search keywords (inherits existing kw:... if omitted)"},
					"anchor":        map[string]any{"type": "string", "description": "Optional updated Git code anchor path@sha"},
					"rests_on":      map[string]any{"type": "string", "description": "Optional updated assumption"},
					"drop_rests_on": map[string]any{"type": "boolean", "description": "Set true to clear inherited rests_on assumption"},
				},
				"required": []string{"old_id", "new_content", "rationale"},
			},
		},
		{
			"name":        "session_search",
			"description": "Search L2 lossless multi-agent raw session archives (Antigravity, OMP, OpenCode, Claude Code) via SQLite FTS5 BM25.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query":   map[string]any{"type": "string", "description": "Keywords, symbols, error strings, or Chinese/English phrases"},
					"agent":   map[string]any{"type": "string", "description": "Optional filter: antigravity, omp, opencode, claude"},
					"project": map[string]any{"type": "string", "description": "Optional project slug filter"},
					"limit":   map[string]any{"type": "integer", "description": "Max hits (default 8, max 25)"},
				},
				"required": []string{"query"},
			},
		},
		{
			"name":        "session_read",
			"description": "Read a verbatim turn window [from_turn..to_turn] from an L2 archived session returned by session_search.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"session_id": map[string]any{"type": "string", "description": "Session ID from session_search (prefixed like agy:<id> or bare UUID)"},
					"from_turn":  map[string]any{"type": "integer", "description": "Start turn index (0-based, inclusive)"},
					"to_turn":    map[string]any{"type": "integer", "description": "End turn index (0-based, inclusive)"},
					"max_chars":  map[string]any{"type": "integer", "description": "Max total characters to return (default 16000)"},
				},
				"required": []string{"session_id"},
			},
		},
		{
			"name":        "harvest_candidates",
			"description": "Deterministically mine L2 cross-agent sessions & telemetry (zero LLM) for post-skill error repairs (CODESKILL), recurring non-standard workflow candidates (SkillsBench Negative-Delta gated), novel user rules/pivots (incl. wrap-up style), high-friction debug sessions, positive-vs-negative session contrasts, and global skill hygiene/pruning advisories.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"days":            map[string]any{"type": "integer", "description": "Optional lookback window in days (0 = since last_harvest_at or 14d)"},
					"project":         map[string]any{"type": "string", "description": "Optional project slug filter"},
					"include_covered": map[string]any{"type": "boolean", "description": "Include already-covered workflows and rules (default false)"},
					"mark_reviewed":   map[string]any{"type": "boolean", "description": "Advance last_harvest_at watermark to now after consolidation (default false)"},
				},
			},
		},
		{
			"name":        "session_sql",
			"description": "Run a restricted read-only SQL query (SELECT/WITH/EXPLAIN only; mode=ro + query_only=ON + 3s timeout) over the derived SQLite FTS5 index to compose ad-hoc cross-session retrieval algorithms (e.g., wrap-up style sweeps, pos/neg error contrasts). Tables: sessions(session_id,agent,title,cwd,project_slug,source_path,updated_at,turn_count), session_turns(session_id,turn_idx,role,created_at,content), session_telemetry(session_id,skills_loaded,cmd_stems,edited_dirs,tool_errors,post_skill_errors), sessions_fts(session_id,turn_idx,agent,project_slug,title_tok,content_tok), memory_obs(obs_id,file_path,scope,project_slug,title,tags,keywords,category,content,anchor,rests_on,status,superseded_by,rationale,line_num), note_links(src_file,dst_file).",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query":     map[string]any{"type": "string", "description": "Single read-only SELECT/WITH/EXPLAIN SQL statement"},
					"max_rows":  map[string]any{"type": "integer", "description": "Max rows returned (default 50, max 200)"},
					"max_chars": map[string]any{"type": "integer", "description": "Max JSON output chars (default 16000, max 32000)"},
				},
				"required": []string{"query"},
			},
		},
	}
}

func (s *Server) handleToolCall(req rpcRequest) *rpcResponse {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil {
		return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32602, Message: err.Error()}}
	}

	result, err := s.dispatchTool(p.Name, p.Arguments)
	if err != nil {
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content": []map[string]any{{"type": "text", "text": "Error: " + err.Error()}},
				"isError": true,
			},
		}
	}
	b, _ := json.MarshalIndent(result, "", "  ")
	return &rpcResponse{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result: map[string]any{
			"content": []map[string]any{{"type": "text", "text": string(b)}},
		},
	}
}

func (s *Server) dispatchTool(name string, rawArgs json.RawMessage) (any, error) {
	dataDir := s.Cfg.Storage.ResolvedDataDir(s.Env)

	switch name {
	case "memory_search":
		var args struct {
			Query             string `json:"query"`
			Scope             string `json:"scope"`
			CWD               string `json:"cwd"`
			IncludeSuperseded bool   `json:"include_superseded"`
			Limit             int    `json:"limit"`
			Explain           bool   `json:"explain"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return nil, err
		}
		st, err := index.Open(s.Env.IndexDBFile())
		if err != nil {
			return nil, err
		}
		defer st.Close()
		if _, err := st.SyncMemory(dataDir, false); err != nil {
			return nil, err
		}
		activeSlug := ""
		if args.CWD != "" {
			if m := project.Resolve(args.CWD, nil, dataDir, s.Env); m != nil {
				activeSlug = m.Slug
			}
		}
		res, err := st.SearchMemory(index.MemorySearchOpts{
			Query:             args.Query,
			Scope:             args.Scope,
			ActiveProject:     activeSlug,
			IncludeSuperseded: args.IncludeSuperseded,
			Limit:             args.Limit,
			Explain:           args.Explain,
		})
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"memory_root":      filepath.Join(dataDir, "memory"),
			"query":            res.Query,
			"search_rung":      res.SearchRung,
			"corpus_missing":   res.CorpusMissing,
			"term_frequencies": res.TermFrequencies,
			"related_terms":    res.RelatedTerms,
			"elapsed_ms":       res.ElapsedMs,
			"total_active":     res.TotalActive,
			"hits":             res.Hits,
		}, nil

	case "memory_write":
		var args struct {
			FilePath string   `json:"file_path"`
			Category string   `json:"category"`
			Content  string   `json:"content"`
			Title    string   `json:"title"`
			Tags     []string `json:"tags"`
			Keywords []string `json:"keywords"`
			Anchor   string   `json:"anchor"`
			RestsOn  string   `json:"rests_on"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return nil, err
		}
		obs, created, err := vault.WriteObservation(dataDir, vault.WriteRequest{
			RelPath:  args.FilePath,
			Category: args.Category,
			Content:  args.Content,
			Title:    args.Title,
			Tags:     args.Tags,
			Keywords: args.Keywords,
			Anchor:   args.Anchor,
			RestsOn:  args.RestsOn,
		})
		if err != nil {
			return nil, err
		}
		if st, serr := index.Open(s.Env.IndexDBFile()); serr == nil {
			_, _ = st.SyncMemory(dataDir, false)
			_ = st.Close()
		}
		return map[string]any{
			"id":        obs.ID,
			"file_path": obs.RelPath,
			"abs_path":  filepath.Join(dataDir, "memory", filepath.FromSlash(obs.RelPath)),
			"category":  obs.Category,
			"created":   created,
		}, nil

	case "memory_supersede":
		var args struct {
			OldID       string   `json:"old_id"`
			NewContent  string   `json:"new_content"`
			Rationale   string   `json:"rationale"`
			Category    string   `json:"category"`
			Keywords    []string `json:"keywords"`
			Anchor      string   `json:"anchor"`
			RestsOn     string   `json:"rests_on"`
			DropRestsOn bool     `json:"drop_rests_on"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return nil, err
		}
		oldObs, newObs, err := vault.SupersedeObservation(dataDir, vault.SupersedeRequest{
			OldID:      args.OldID,
			NewContent: args.NewContent,
			Rationale:  args.Rationale,
			Category:   args.Category,
			Keywords:   args.Keywords,
			Anchor:     args.Anchor,
			RestsOn:    args.RestsOn,
			DropRests:  args.DropRestsOn,
		})
		if err != nil {
			return nil, err
		}
		if st, serr := index.Open(s.Env.IndexDBFile()); serr == nil {
			_, _ = st.SyncMemory(dataDir, false)
			_ = st.Close()
		}
		return map[string]any{
			"old_id":    oldObs.ID,
			"new_id":    newObs.ID,
			"file_path": newObs.RelPath,
			"rationale": oldObs.Rationale,
		}, nil

	case "session_search":
		var args struct {
			Query   string `json:"query"`
			Agent   string `json:"agent"`
			Project string `json:"project"`
			Limit   int    `json:"limit"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return nil, err
		}
		st, err := index.Open(s.Env.IndexDBFile())
		if err != nil {
			return nil, err
		}
		defer st.Close()
		if _, err := st.SyncSessions(s.Cfg, s.Env, false); err != nil {
			fmt.Fprintf(os.Stderr, "[agent-brain] session sync warning: %v\n", err)
		}
		return st.SearchSessions(index.SessionSearchOpts{
			Query:       args.Query,
			Agent:       args.Agent,
			ProjectSlug: args.Project,
			Limit:       args.Limit,
		})

	case "session_read":
		var args struct {
			SessionID string `json:"session_id"`
			FromTurn  int    `json:"from_turn"`
			ToTurn    int    `json:"to_turn"`
			MaxChars  int    `json:"max_chars"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return nil, err
		}
		st, err := index.Open(s.Env.IndexDBFile())
		if err != nil {
			return nil, err
		}
		defer st.Close()
		return st.ReadSession(args.SessionID, args.FromTurn, args.ToTurn, args.MaxChars)

	case "harvest_candidates":
		var args struct {
			Days           int    `json:"days"`
			Project        string `json:"project"`
			IncludeCovered bool   `json:"include_covered"`
			MarkReviewed   bool   `json:"mark_reviewed"`
		}
		if len(rawArgs) > 0 {
			if err := json.Unmarshal(rawArgs, &args); err != nil {
				return nil, err
			}
		}
		st, err := index.Open(s.Env.IndexDBFile())
		if err != nil {
			return nil, err
		}
		defer st.Close()
		_, _ = st.SyncMemory(dataDir, false)
		_, _ = st.SyncSessions(s.Cfg, s.Env, false)
		return harvest.Run(st, s.Cfg, s.Env, harvest.Options{
			Days:           args.Days,
			Project:        args.Project,
			IncludeCovered: args.IncludeCovered,
			MarkReviewed:   args.MarkReviewed,
		})

	case "session_sql":
		var args struct {
			Query    string `json:"query"`
			MaxRows  int    `json:"max_rows"`
			MaxChars int    `json:"max_chars"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return nil, err
		}
		st, err := index.Open(s.Env.IndexDBFile())
		if err != nil {
			return nil, err
		}
		defer st.Close()
		return st.QueryReadOnly(index.SQLQueryOpts{
			Query:    args.Query,
			MaxRows:  args.MaxRows,
			MaxChars: args.MaxChars,
		})

	default:
		return nil, fmt.Errorf("unknown tool: %s", name)
	}
}
