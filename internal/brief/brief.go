package brief

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/sondertara/agent-brain-cli/internal/config"
	"github.com/sondertara/agent-brain-cli/internal/harvest"
	"github.com/sondertara/agent-brain-cli/internal/index"
	"github.com/sondertara/agent-brain-cli/internal/project"
	"github.com/sondertara/agent-brain-cli/internal/vault"
)

const (
	MaxCoreChars            = 2000
	MaxDomainChars          = 1800
	MaxProjectPitfallsChars = 4200
	MaxDomainAttach         = 4
	MaxL1IndexItems         = 24
)

// HookPayload is the stdin JSON sent by Antigravity, Claude Code, Cursor, OMP, or OpenCode.
type HookPayload struct {
	CWD            string   `json:"cwd"`
	WorkspacePaths []string `json:"workspacePaths"`
	WorkspaceRoots []string `json:"workspace_roots"`
	SessionID      string   `json:"session_id"`
	ConversationID string   `json:"conversationId"`
}

func extractStarts(p HookPayload, env *config.RuntimeEnv) (cwd string, wsList []string, starts []string) {
	if len(p.WorkspacePaths) > 0 {
		wsList = p.WorkspacePaths
	} else if len(p.WorkspaceRoots) > 0 {
		wsList = p.WorkspaceRoots
	}
	cwd = strings.TrimSpace(p.CWD)
	if cwd == "" && len(wsList) > 0 {
		cwd = strings.TrimSpace(wsList[0])
	}
	if cwd == "" {
		if wd, err := os.Getwd(); err == nil {
			cwd = wd
		}
	}
	if cwd != "" {
		starts = append(starts, env.ExpandPath(cwd))
	}
	for _, w := range wsList {
		exp := env.ExpandPath(w)
		found := false
		for _, s := range starts {
			if s == exp {
				found = true
				break
			}
		}
		if !found && exp != "" {
			starts = append(starts, exp)
		}
	}
	return cwd, wsList, starts
}

func renderActiveNoteBody(note vault.Note, stale map[string]vault.StaleInfo, maxChars int) string {
	// Render only active observations (skip superseded entries cleanly) while preserving headings.
	var lines []string
	if note.Meta.Title != "" {
		lines = append(lines, "# "+note.Meta.Title, "")
	}
	activeCount := 0
	for _, obs := range note.Observations {
		if obs.Status == "superseded" {
			continue
		}
		activeCount++
		prefix := fmt.Sprintf("- [%s] ", obs.Category)
		suffix := ""
		if st, ok := stale[obs.ID]; ok {
			suffix = fmt.Sprintf(" (⚠ anchor `%s` modified since `%s`; verify before citing)", st.Path, st.SHA)
		}
		lines = append(lines, prefix+obs.Content+suffix)
	}
	if activeCount == 0 {
		// Fall back to clean raw body for notes without bullet observations.
		clean := strings.TrimSpace(note.Body)
		return capChars(clean, maxChars)
	}
	return capChars(strings.Join(lines, "\n"), maxChars)
}

func capChars(text string, maxChars int) string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) <= maxChars {
		return string(runes)
	}
	cut := string(runes[:maxChars])
	if nl := strings.LastIndex(cut, "\n"); nl >= len(cut)/2 {
		cut = cut[:nl]
	}
	return strings.TrimRight(cut, "\r\n ") + "\n... (truncated; use `read_file` for full note)"
}

// BuildSessionStart produces the L0 (Hot Cache) + L1 (High-Scent Index) SessionStart brief.
// Runs in <10ms with zero LLM/Embedding calls and preserves Prompt Cache across turns.
func BuildSessionStart(p HookPayload, cfg config.AppConfig, env *config.RuntimeEnv) string {
	dataDir := cfg.Storage.ResolvedDataDir(env)
	memDir := filepath.Join(dataDir, "memory")
	cwd, wsList, starts := extractStarts(p, env)

	var sections []string
	loadedFiles := make(map[string]bool)

	// --- L0.1: Core profile ---
	corePath := filepath.Join(memDir, "core", "profile.md")
	if b, err := os.ReadFile(corePath); err == nil {
		coreNote := vault.ParseNote("core/profile.md", corePath, string(b))
		if body := renderActiveNoteBody(coreNote, nil, MaxCoreChars); body != "" {
			sections = append(sections, fmt.Sprintf("## Core Environment (`%s`)\n%s", corePath, body))
			loadedFiles["core/profile.md"] = true
		}
	}

	// --- L0.2: Workspace-matched domain preferences ---
	for _, dom := range project.MatchDomainFiles(dataDir, starts, env, MaxDomainAttach) {
		if body := renderActiveNoteBody(dom, nil, MaxDomainChars); body != "" {
			sections = append(sections, fmt.Sprintf("## Domain Preferences (`%s`)\n%s", dom.AbsPath, body))
			loadedFiles[dom.RelPath] = true
		}
	}

	// --- L0.3: Active project pitfalls (with Git code-anchor staleness check) ---
	activeSlug := ""
	if match := project.Resolve(cwd, wsList, dataDir, env); match != nil {
		activeSlug = match.Slug
		pitPath := filepath.Join(match.MemDir, "pitfalls.md")
		mdEntries, _ := filepath.Glob(filepath.Join(match.MemDir, "*.md"))
		sort.Strings(mdEntries)
		var noteLinks []string
		for _, p := range mdEntries {
			noteLinks = append(noteLinks, "`"+p+"`")
		}
		header := fmt.Sprintf("## Active Project: `%s`", match.Slug)
		if len(noteLinks) > 0 {
			header += "\nNotes (use `read_file` if needed): " + strings.Join(noteLinks, ", ")
		}
		if b, err := os.ReadFile(pitPath); err == nil {
			pitNote := vault.ParseNote("projects/"+match.Slug+"/pitfalls.md", pitPath, string(b))
			stale := vault.CheckGitAnchors(match.RepoRoot, pitNote.Observations)
			if body := renderActiveNoteBody(pitNote, stale, MaxProjectPitfallsChars); body != "" {
				sections = append(sections, header+"\n\n"+body)
				loadedFiles[pitNote.RelPath] = true
			} else if len(noteLinks) > 0 {
				sections = append(sections, header)
			}
		} else if len(noteLinks) > 0 {
			sections = append(sections, header)
		}
	}

	// --- L1: High-Scent Index (1 line per unloaded domain/playbook + 1-line projects list) ---
	l1Lines := buildL1Index(dataDir, loadedFiles, activeSlug, cfg, env)
	if len(l1Lines) > 0 {
		sections = append(sections, fmt.Sprintf("## Memory Index (`%s`, read_file or agent-brain MCP only when relevant)\n%s", memDir, strings.Join(l1Lines, "\n")))
	}

	if len(sections) == 0 {
		return ""
	}
	footer := "L0 baseline + L1 index loaded once for this session. Focus on repo code and docs first; call `read_file` or `agent-brain` MCP (`memory_search`, `session_search`, `session_read`) only when cross-project notes or archived sessions (L2) are genuinely needed."
	// Dual-gate consolidation notice (never create index.db on SessionStart if missing).
	if _, err := os.Stat(env.IndexDBFile()); err == nil {
		if st, oerr := index.Open(env.IndexDBFile()); oerr == nil {
			wm := harvest.CheckWatermark(st)
			_ = st.Close()
			if wm.Due {
				footer += fmt.Sprintf("\n[Consolidation notice: %d unreviewed sessions over %dd since last harvest — do NOT interrupt the user's current task; suggest \"/learn\" or \"harvest_candidates\" only at milestone end or when asked to reflect.]", wm.UnreviewedSessions, wm.DaysSpan)
			}
		}
	}
	return "<agent-brain-context mode=\"l0-l1-static\">\n" +
		strings.Join(sections, "\n\n") +
		"\n</agent-brain-context>\n" +
		footer
}

func buildL1Index(dataDir string, loadedFiles map[string]bool, activeSlug string, cfg config.AppConfig, env *config.RuntimeEnv) []string {
	memDir := filepath.Join(dataDir, "memory")
	var lines []string

	for _, dirName := range []string{"domains", "playbooks"} {
		dirPath := filepath.Join(memDir, dirName)
		entries, err := os.ReadDir(dirPath)
		if err != nil {
			continue
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, ent := range entries {
			if ent.IsDir() || !strings.HasSuffix(strings.ToLower(ent.Name()), ".md") {
				continue
			}
			rel := dirName + "/" + ent.Name()
			if loadedFiles[rel] {
				continue
			}
			abs := filepath.Join(dirPath, ent.Name())
			b, err := os.ReadFile(abs)
			if err != nil {
				continue
			}
			note := vault.ParseNote(rel, abs, string(b))
			tagPart := ""
			if len(note.Meta.Tags) > 0 {
				tags := note.Meta.Tags
				if len(tags) > 6 {
					tags = tags[:6]
				}
				tagPart = " [" + strings.Join(tags, ", ") + "]"
			}
			lines = append(lines, fmt.Sprintf("- `%s`: %s%s", rel, note.Meta.Title, tagPart))
			if len(lines) >= MaxL1IndexItems {
				break
			}
		}
	}

	var otherProjects []string
	for _, info := range project.List(cfg, env) {
		if !info.HasMemory || strings.EqualFold(info.Slug, activeSlug) {
			continue
		}
		otherProjects = append(otherProjects, info.Slug)
	}
	if len(otherProjects) > 0 {
		lines = append(lines, "- `projects/*`: "+strings.Join(otherProjects, ", "))
	}
	return lines
}

// FormatOutput formats the SessionStart brief for the target agent harness.
func FormatOutput(harness, text string) (string, error) {
	if harness == "plain" {
		return text, nil
	}
	if strings.TrimSpace(text) == "" {
		return "{}", nil
	}
	var payload any
	switch harness {
	case "antigravity":
		payload = map[string]any{
			"injectSteps": []map[string]any{
				{"systemMessage": map[string]any{"systemMessage": text}},
			},
		}
	case "claude":
		payload = map[string]any{
			"hookSpecificOutput": map[string]any{
				"hookEventName":     "SessionStart",
				"additionalContext": text,
			},
		}
	case "cursor":
		payload = map[string]any{
			"additional_context": text,
		}
	default:
		return "{}", nil
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return "{}", err
	}
	return string(b), nil
}
