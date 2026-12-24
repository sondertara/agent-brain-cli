package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/sondertara/agent-brain-cli/internal/brief"
	"github.com/sondertara/agent-brain-cli/internal/config"
	"github.com/sondertara/agent-brain-cli/internal/doctor"
	"github.com/sondertara/agent-brain-cli/internal/harvest"
	"github.com/sondertara/agent-brain-cli/internal/index"
	"github.com/sondertara/agent-brain-cli/internal/mcp"
	"github.com/sondertara/agent-brain-cli/internal/project"
	"github.com/sondertara/agent-brain-cli/internal/vault"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func printUsage() {
	fmt.Fprintf(os.Stderr, `agent-brain v%s — L0/L1/L2 local-first multi-agent memory & skill CLI

Usage:
  agent-brain <command> [flags]

Commands:
  status      Show config, vault stats, L1/L2 index counts, integrated agents, and projects
  doctor      Verify health, or converge config/index/integrations with --fix (alias: verify)
  search      Search curated L1 memory notes via FTS5 BM25 (alias: recall)
  write       Write an atomic observation into a vault note (enforces Memory Defense)
  supersede   Replace an outdated observation by ID with rationale
  sessions    Index, search, and read L2 archived sessions (Antigravity/OMP/OpenCode/Claude)
  harvest     Mine L2 telemetry for skill repairs, recurring workflows, rules, & pruning (alias: distill)
  project     Manage project memory folders and local path bindings (init/list/rm)
  config      View or update ~/.config/agent-brain/config.toml (show/path/set/edit)
  mcp         Run the 7-tool stdio MCP server
  uninstall   Surgically remove agent integrations and runtime (preserves vault by default)
`, config.Version)
}

func run(args []string) int {
	if len(args) == 0 {
		printUsage()
		return 2
	}
	cmd := args[0]
	rest := args[1:]
	if cmd == "-h" || cmd == "--help" || cmd == "help" {
		printUsage()
		return 0
	}
	if cmd == "-v" || cmd == "--version" || cmd == "version" {
		fmt.Printf("agent-brain %s\n", config.Version)
		return 0
	}

	env := config.FromSystem()
	switch cmd {
	case "status":
		return cmdStatus(rest, env)
	case "doctor", "verify":
		return cmdDoctor(rest, env)
	case "search", "recall":
		return cmdSearch(rest, env)
	case "write":
		return cmdWrite(rest, env)
	case "supersede":
		return cmdSupersede(rest, env)
	case "sessions":
		return cmdSessions(rest, env)
	case "harvest", "distill":
		return cmdHarvest(rest, env)
	case "project":
		return cmdProject(rest, env)
	case "config":
		return cmdConfig(rest, env)
	case "mcp":
		return cmdMCP(env)
	case "hook":
		return cmdHook(rest, env)
	case "uninstall":
		return cmdUninstall(rest, env)
	default:
		fmt.Fprintf(os.Stderr, "Unknown command: %s\n\n", cmd)
		printUsage()
		return 2
	}
}

func cmdStatus(args []string, env *config.RuntimeEnv) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "Output JSON")
	if err := parseFlexible(fs, args); err != nil {
		return 2
	}
	return doctor.RunStatus(env, *asJSON)
}

func cmdDoctor(args []string, env *config.RuntimeEnv) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fix := fs.Bool("fix", false, "Converge vault, config, index, and agent integrations")
	reindex := fs.Bool("reindex", false, "Force full L1/L2 FTS5 reindex (with --fix)")
	asJSON := fs.Bool("json", false, "Output JSON")
	dryRun := fs.Bool("dry-run", false, "Print actions without modifying disk")
	noCheck := fs.Bool("no-check", false, "Skip verification checks after --fix")
	dataDir := fs.String("data-dir", "", "Override vault data_dir")
	agents := fs.String("agents", "", "Override agent targets (auto or csv)")
	if err := parseFlexible(fs, args); err != nil {
		return 2
	}
	if *fix {
		if err := doctor.Reconcile(env, doctor.ReconcileOpts{
			DataDir:      *dataDir,
			Agents:       *agents,
			ForceReindex: *reindex,
			DryRun:       *dryRun,
		}); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			return 1
		}
		if *noCheck || *dryRun {
			return 0
		}
	}
	return doctor.RunDoctor(env, *asJSON)
}

func cmdSearch(args []string, env *config.RuntimeEnv) int {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	scope := fs.String("scope", "all", "Scope filter: all, global, project, or slug")
	cwdFlag := fs.String("cwd", "", "Workspace directory for active project boost")
	limit := fs.Int("limit", 8, "Max hits")
	includeSup := fs.Bool("include-superseded", false, "Include superseded observations")
	explain := fs.Bool("explain", false, "Show BM25 score breakdown and matched terms")
	asJSON := fs.Bool("json", false, "Output JSON")
	if err := parseFlexible(fs, args); err != nil {
		return 2
	}
	query := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if query == "" {
		fmt.Fprintln(os.Stderr, "Usage: agent-brain search [flags] <query>")
		return 2
	}
	cfg, err := config.Load(env)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}
	dataDir := cfg.Storage.ResolvedDataDir(env)
	st, err := index.Open(env.IndexDBFile())
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}
	defer st.Close()
	_, _ = st.SyncMemory(dataDir, false)

	cwd := *cwdFlag
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	activeSlug := ""
	if m := project.Resolve(cwd, nil, dataDir, env); m != nil {
		activeSlug = m.Slug
	}
	res, err := st.SearchMemory(index.MemorySearchOpts{
		Query:             query,
		Scope:             *scope,
		ActiveProject:     activeSlug,
		IncludeSuperseded: *includeSup,
		Limit:             *limit,
		Explain:           *explain,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}
	if *asJSON {
		b, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(b))
		return 0
	}
	fmt.Printf("[search] project=%s | rung=%s | active_obs=%d | hits=%d | %.2fms\n", orDash(activeSlug), res.SearchRung, res.TotalActive, len(res.Hits), res.ElapsedMs)
	if len(res.CorpusMissing) > 0 {
		fmt.Printf("  corpus_missing: %v\n", res.CorpusMissing)
	}
	if len(res.RelatedTerms) > 0 {
		fmt.Printf("  related_terms:  %v\n", res.RelatedTerms)
	}
	if len(res.Hits) == 0 {
		fmt.Println("No matching observations found.")
		return 0
	}
	for _, h := range res.Hits {
		statusTag := ""
		if h.Status == "superseded" {
			statusTag = fmt.Sprintf(" [SUPERSEDED->%s]", h.SupersededBy)
		} else if h.ResolvedFromSuperseded != "" {
			statusTag = fmt.Sprintf(" [via superseded:%s]", h.ResolvedFromSuperseded)
		}
		fmt.Printf("- [%s | id:%s%s] (%s) %s\n", h.FilePath, h.ObsID, statusTag, h.Category, h.Content)
		if *explain {
			fmt.Printf("    score=%.3f bm25=%.3f boost=%.3f matched=%v missing=%v links=%v\n", h.Score, h.BM25Raw, h.ScopeBoost, h.MatchedTerms, h.MissingTerms, h.RelatedNotes)
		}
	}
	return 0
}

func cmdWrite(args []string, env *config.RuntimeEnv) int {
	fs := flag.NewFlagSet("write", flag.ContinueOnError)
	filePath := fs.String("file", "", "Relative note path under memory/ (e.g. domains/go.md)")
	category := fs.String("category", "note", "Observation category")
	content := fs.String("content", "", "Atomic self-contained observation")
	title := fs.String("title", "", "Optional note title if creating new file")
	tags := fs.String("tags", "", "Optional comma-separated tags if creating new file")
	keywords := fs.String("keywords", "", "Optional comma-separated write-time search keywords/aliases")
	anchor := fs.String("anchor", "", "Optional Git code anchor path@sha")
	restsOn := fs.String("rests-on", "", "Optional assumption this observation rests on")
	asJSON := fs.Bool("json", false, "Output JSON")
	if err := parseFlexible(fs, args); err != nil {
		return 2
	}
	cfg, err := config.Load(env)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}
	dataDir := cfg.Storage.ResolvedDataDir(env)
	var tagList []string
	for _, t := range strings.Split(*tags, ",") {
		if t = strings.TrimSpace(t); t != "" {
			tagList = append(tagList, t)
		}
	}
	var kwList []string
	for _, k := range strings.Split(*keywords, ",") {
		if k = strings.TrimSpace(k); k != "" {
			kwList = append(kwList, k)
		}
	}
	obs, created, err := vault.WriteObservation(dataDir, vault.WriteRequest{
		RelPath:  *filePath,
		Category: *category,
		Content:  *content,
		Title:    *title,
		Tags:     tagList,
		Keywords: kwList,
		Anchor:   *anchor,
		RestsOn:  *restsOn,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}
	if st, err := index.Open(env.IndexDBFile()); err == nil {
		_, _ = st.SyncMemory(dataDir, false)
		_ = st.Close()
	}
	if *asJSON {
		b, _ := json.MarshalIndent(map[string]any{"id": obs.ID, "file_path": obs.RelPath, "created": created}, "", "  ")
		fmt.Println(string(b))
		return 0
	}
	action := "already present"
	if created {
		action = "written"
	}
	fmt.Printf("Observation %s: id=%s file=%s\n", action, obs.ID, obs.RelPath)
	return 0
}

func cmdSupersede(args []string, env *config.RuntimeEnv) int {
	fs := flag.NewFlagSet("supersede", flag.ContinueOnError)
	oldID := fs.String("old-id", "", "Existing observation ID to supersede")
	content := fs.String("content", "", "Replacement observation content")
	rationale := fs.String("rationale", "", "Reason for superseding")
	category := fs.String("category", "", "Optional new category")
	keywords := fs.String("keywords", "", "Optional comma-separated updated search keywords")
	anchor := fs.String("anchor", "", "Optional updated Git code anchor")
	restsOn := fs.String("rests-on", "", "Optional updated assumption")
	dropRests := fs.Bool("drop-rests-on", false, "Drop inherited rests_on")
	asJSON := fs.Bool("json", false, "Output JSON")
	if err := parseFlexible(fs, args); err != nil {
		return 2
	}
	cfg, err := config.Load(env)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}
	dataDir := cfg.Storage.ResolvedDataDir(env)
	var kwList []string
	for _, k := range strings.Split(*keywords, ",") {
		if k = strings.TrimSpace(k); k != "" {
			kwList = append(kwList, k)
		}
	}
	oldObs, newObs, err := vault.SupersedeObservation(dataDir, vault.SupersedeRequest{
		OldID:      *oldID,
		NewContent: *content,
		Rationale:  *rationale,
		Category:   *category,
		Keywords:   kwList,
		Anchor:     *anchor,
		RestsOn:    *restsOn,
		DropRests:  *dropRests,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}
	if st, err := index.Open(env.IndexDBFile()); err == nil {
		_, _ = st.SyncMemory(dataDir, false)
		_ = st.Close()
	}
	if *asJSON {
		b, _ := json.MarshalIndent(map[string]any{"old_id": oldObs.ID, "new_id": newObs.ID, "file_path": newObs.RelPath}, "", "  ")
		fmt.Println(string(b))
		return 0
	}
	fmt.Printf("Superseded %s -> %s in %s\n", oldObs.ID, newObs.ID, newObs.RelPath)
	return 0
}

func cmdSessions(args []string, env *config.RuntimeEnv) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "Usage: agent-brain sessions <sync|search|read|sql> [flags]")
		return 2
	}
	sub := args[0]
	rest := args[1:]
	cfg, err := config.Load(env)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}
	st, err := index.Open(env.IndexDBFile())
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}
	defer st.Close()

	switch sub {
	case "sync":
		fs := flag.NewFlagSet("sessions sync", flag.ContinueOnError)
		force := fs.Bool("force", false, "Force full rescan of all session archives")
		if err := parseFlexible(fs, rest); err != nil {
			return 2
		}
		stats, err := st.SyncSessions(cfg, env, *force)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			return 1
		}
		fmt.Printf("[sessions sync] sources=%d updated=%d total_sessions=%d total_turns=%d (%.1fms)\n",
			stats.SourcesScanned, stats.SourcesUpdated, stats.SessionsTotal, stats.TurnsTotal, stats.ElapsedMs)
		return 0

	case "search":
		fs := flag.NewFlagSet("sessions search", flag.ContinueOnError)
		agent := fs.String("agent", "", "Filter by agent: antigravity, omp, opencode, claude")
		proj := fs.String("project", "", "Filter by project slug")
		limit := fs.Int("limit", 8, "Max hits")
		noSync := fs.Bool("no-sync", false, "Skip incremental session sync before searching")
		asJSON := fs.Bool("json", false, "Output JSON")
		if err := parseFlexible(fs, rest); err != nil {
			return 2
		}
		query := strings.TrimSpace(strings.Join(fs.Args(), " "))
		if query == "" {
			fmt.Fprintln(os.Stderr, "Usage: agent-brain sessions search [flags] <query>")
			return 2
		}
		if !*noSync {
			_, _ = st.SyncSessions(cfg, env, false)
		}
		res, err := st.SearchSessions(index.SessionSearchOpts{
			Query:       query,
			Agent:       *agent,
			ProjectSlug: *proj,
			Limit:       *limit,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			return 1
		}
		if *asJSON {
			b, _ := json.MarshalIndent(res, "", "  ")
			fmt.Println(string(b))
			return 0
		}
		fmt.Printf("[sessions search] rung=%s | hits=%d | %.2fms\n", res.SearchRung, len(res.Hits), res.ElapsedMs)
		if len(res.CorpusMissing) > 0 {
			fmt.Printf("  corpus_missing: %v\n", res.CorpusMissing)
		}
		if len(res.RelatedTerms) > 0 {
			fmt.Printf("  related_terms:  %v\n", res.RelatedTerms)
		}
		for _, h := range res.Hits {
			fmt.Printf("- [%s | turn:%d | %s | proj:%s] %s\n  %s\n",
				h.SessionID, h.TurnIdx, h.Role, orDash(h.ProjectSlug), h.Title, h.Snippet)
		}
		return 0

	case "read":
		fs := flag.NewFlagSet("sessions read", flag.ContinueOnError)
		from := fs.Int("from", 0, "Start turn index (0-based)")
		to := fs.Int("to", 10, "End turn index (inclusive)")
		maxChars := fs.Int("max-chars", 16000, "Max output characters")
		asJSON := fs.Bool("json", false, "Output JSON")
		if err := parseFlexible(fs, rest); err != nil {
			return 2
		}
		if fs.NArg() < 1 {
			fmt.Fprintln(os.Stderr, "Usage: agent-brain sessions read [flags] <session_id>")
			return 2
		}
		res, err := st.ReadSession(fs.Arg(0), *from, *to, *maxChars)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			return 1
		}
		if *asJSON {
			b, _ := json.MarshalIndent(res, "", "  ")
			fmt.Println(string(b))
			return 0
		}
		fmt.Printf("Session %s (%s | proj=%s | total_turns=%d)\nTitle: %s\n", res.SessionID, res.Agent, orDash(res.ProjectSlug), res.TotalTurns, res.Title)
		for _, t := range res.Turns {
			fmt.Printf("\n--- Turn %d [%s] %s ---\n%s\n", t.TurnIdx, t.Role, t.CreatedAt, t.Content)
		}
		return 0

	case "sql":
		fs := flag.NewFlagSet("sessions sql", flag.ContinueOnError)
		maxRows := fs.Int("max-rows", 50, "Max rows to return (max 200)")
		maxChars := fs.Int("max-chars", 16000, "Max output characters (max 32000)")
		noSync := fs.Bool("no-sync", false, "Skip incremental session sync before querying")
		asJSON := fs.Bool("json", false, "Output JSON")
		if err := parseFlexible(fs, rest); err != nil {
			return 2
		}
		query := strings.TrimSpace(strings.Join(fs.Args(), " "))
		if query == "" {
			if stat, serr := os.Stdin.Stat(); serr == nil && (stat.Mode()&os.ModeCharDevice) == 0 {
				if b, rerr := io.ReadAll(io.LimitReader(os.Stdin, 64*1024)); rerr == nil {
					query = strings.TrimSpace(string(b))
				}
			}
		}
		if query == "" {
			fmt.Fprintln(os.Stderr, "Usage: agent-brain sessions sql [flags] \"<SELECT ...>\"")
			return 2
		}
		if !*noSync {
			_, _ = st.SyncSessions(cfg, env, false)
		}
		res, err := st.QueryReadOnly(index.SQLQueryOpts{
			Query:    query,
			MaxRows:  *maxRows,
			MaxChars: *maxChars,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			return 1
		}
		if *asJSON {
			b, _ := json.MarshalIndent(res, "", "  ")
			fmt.Println(string(b))
			return 0
		}
		fmt.Printf("[sql] rows=%d truncated=%v %.2fms\n", res.RowCount, res.Truncated, res.ElapsedMs)
		if len(res.Columns) > 0 {
			fmt.Println(strings.Join(res.Columns, "\t"))
			for _, row := range res.Rows {
				parts := make([]string, len(row))
				for i, v := range row {
					parts[i] = strings.ReplaceAll(fmt.Sprint(v), "\n", " ")
				}
				fmt.Println(strings.Join(parts, "\t"))
			}
		}
		return 0

	default:
		fmt.Fprintf(os.Stderr, "Unknown sessions subcommand: %s\n", sub)
		return 2
	}
}

func cmdHarvest(args []string, env *config.RuntimeEnv) int {
	fs := flag.NewFlagSet("harvest", flag.ContinueOnError)
	days := fs.Int("days", 0, "Lookback window in days (0 = since last_harvest_at or 14d)")
	proj := fs.String("project", "", "Optional project slug filter")
	includeCovered := fs.Bool("include-covered", false, "Include already-covered workflows and rules")
	markReviewed := fs.Bool("mark-reviewed", false, "Advance last_harvest_at watermark to now")
	noSync := fs.Bool("no-sync", false, "Skip incremental L1/L2 sync before harvesting")
	asJSON := fs.Bool("json", false, "Output JSON")
	if err := parseFlexible(fs, args); err != nil {
		return 2
	}
	cfg, err := config.Load(env)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}
	dataDir := cfg.Storage.ResolvedDataDir(env)
	st, err := index.Open(env.IndexDBFile())
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}
	defer st.Close()
	if !*noSync {
		_, _ = st.SyncMemory(dataDir, false)
		_, _ = st.SyncSessions(cfg, env, false)
	}
	rep, err := harvest.Run(st, cfg, env, harvest.Options{
		Days:           *days,
		Project:        *proj,
		IncludeCovered: *includeCovered,
		MarkReviewed:   *markReviewed,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}
	if *asJSON {
		b, _ := json.MarshalIndent(rep, "", "  ")
		fmt.Println(string(b))
		return 0
	}
	fmt.Print(harvest.FormatReport(rep))
	return 0
}

func cmdProject(args []string, env *config.RuntimeEnv) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "Usage: agent-brain project <init|list|rm> [flags]")
		return 2
	}
	sub := args[0]
	rest := args[1:]
	cfg, err := config.Load(env)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}
	switch sub {
	case "init":
		fs := flag.NewFlagSet("project init", flag.ContinueOnError)
		slug := fs.String("slug", "", "Explicit project slug")
		dryRun := fs.Bool("dry-run", false, "Dry run")
		if err := parseFlexible(fs, rest); err != nil {
			return 2
		}
		dir := ""
		if fs.NArg() > 0 {
			dir = fs.Arg(0)
		}
		if _, _, err := project.Init(cfg, dir, *slug, env, *dryRun); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			return 1
		}
		if !*dryRun {
			if st, err := index.Open(env.IndexDBFile()); err == nil {
				_, _ = st.SyncMemory(cfg.Storage.ResolvedDataDir(env), false)
				_ = st.Close()
			}
		}
		return 0
	case "list":
		fs := flag.NewFlagSet("project list", flag.ContinueOnError)
		asJSON := fs.Bool("json", false, "Output JSON")
		if err := parseFlexible(fs, rest); err != nil {
			return 2
		}
		rows := project.List(cfg, env)
		if *asJSON {
			b, _ := json.MarshalIndent(rows, "", "  ")
			fmt.Println(string(b))
			return 0
		}
		if len(rows) == 0 {
			fmt.Println("No projects registered yet.")
			return 0
		}
		for _, r := range rows {
			status := "empty"
			if r.HasMemory {
				status = "ready"
			}
			bp := strings.Join(r.BoundPaths, ", ")
			if bp == "" {
				bp = "(unbound)"
			}
			fmt.Printf("%s [%s] -> %s\n", r.Slug, status, bp)
		}
		return 0
	case "rm":
		fs := flag.NewFlagSet("project rm", flag.ContinueOnError)
		purge := fs.Bool("purge", false, "Also delete memory/projects/<slug>/")
		dryRun := fs.Bool("dry-run", false, "Dry run")
		if err := parseFlexible(fs, rest); err != nil {
			return 2
		}
		if fs.NArg() < 1 {
			fmt.Fprintln(os.Stderr, "Usage: agent-brain project rm [--purge] <slug-or-path>")
			return 2
		}
		if err := project.Remove(cfg, fs.Arg(0), env, *purge, *dryRun); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			return 1
		}
		return 0
	default:
		fmt.Fprintf(os.Stderr, "Unknown project subcommand: %s\n", sub)
		return 2
	}
}

func cmdConfig(args []string, env *config.RuntimeEnv) int {
	sub := "show"
	var rest []string
	if len(args) > 0 {
		sub = args[0]
		rest = args[1:]
	}
	switch sub {
	case "path":
		fmt.Println(env.ConfigFile())
		return 0
	case "show":
		cfg, err := config.Load(env)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			return 1
		}
		if _, err := os.Stat(env.ConfigFile()); os.IsNotExist(err) {
			fmt.Printf("# %s does not exist yet (showing defaults):\n\n", env.ConfigFile())
		}
		out, _ := config.RenderTOML(cfg)
		fmt.Print(out)
		return 0
	case "set":
		fs := flag.NewFlagSet("config set", flag.ContinueOnError)
		noApply := fs.Bool("no-apply", false, "Save without running doctor --fix")
		if err := parseFlexible(fs, rest); err != nil {
			return 2
		}
		cfg, err := config.Load(env)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			return 1
		}
		cfg, err = config.SetValues(cfg, fs.Args())
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			return 1
		}
		p, err := config.Save(cfg, env, false)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			return 1
		}
		fmt.Printf("Updated %s.\n", p)
		if !*noApply {
			if err := doctor.Reconcile(env, doctor.ReconcileOpts{}); err != nil {
				fmt.Fprintf(os.Stderr, "Error applying changes: %v\n", err)
				return 1
			}
		}
		return 0
	case "edit":
		fs := flag.NewFlagSet("config edit", flag.ContinueOnError)
		noApply := fs.Bool("no-apply", false, "Save without running doctor --fix")
		if err := parseFlexible(fs, rest); err != nil {
			return 2
		}
		cfg, _ := config.Load(env)
		if _, err := os.Stat(env.ConfigFile()); os.IsNotExist(err) {
			_, _ = config.Save(cfg, env, false)
		}
		editor := env.Environ["EDITOR"]
		if editor == "" {
			editor = env.Environ["VISUAL"]
		}
		if editor == "" {
			editor = "vi"
		}
		c := exec.Command(editor, env.ConfigFile())
		c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := c.Run(); err != nil {
			return 1
		}
		if _, err := config.Load(env); err != nil {
			fmt.Fprintf(os.Stderr, "Config invalid: %v\n", err)
			return 1
		}
		if !*noApply {
			_ = doctor.Reconcile(env, doctor.ReconcileOpts{})
		}
		return 0
	default:
		fmt.Fprintf(os.Stderr, "Unknown config subcommand: %s\n", sub)
		return 2
	}
}

func cmdMCP(env *config.RuntimeEnv) int {
	cfg, err := config.Load(env)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error loading config: %v\n", err)
		return 1
	}
	srv := mcp.NewServer(env, cfg)
	if err := srv.ServeStdio(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "MCP server error: %v\n", err)
		return 1
	}
	return 0
}

func cmdHook(args []string, env *config.RuntimeEnv) int {
	if len(args) == 0 {
		return 0
	}
	sub := args[0]
	fs := flag.NewFlagSet("hook", flag.ContinueOnError)
	harness := fs.String("harness", "plain", "antigravity, claude, cursor, or plain")
	_ = parseFlexible(fs, args[1:])

	// v2 fails open & silent on any legacy prompt-submit invocation if an old host hasn't reloaded yet.
	if sub != "session-start" {
		if *harness != "plain" {
			fmt.Println("{}")
		}
		return 0
	}

	var payload brief.HookPayload
	if stat, err := os.Stdin.Stat(); err == nil && (stat.Mode()&os.ModeCharDevice) == 0 {
		if b, err := io.ReadAll(io.LimitReader(os.Stdin, 512*1024)); err == nil && len(b) > 0 {
			_ = json.Unmarshal(b, &payload)
		}
	}
	cfg, err := config.Load(env)
	if err != nil {
		if *harness != "plain" {
			fmt.Println("{}")
		}
		return 0
	}
	text := brief.BuildSessionStart(payload, cfg, env)
	out, err := brief.FormatOutput(*harness, text)
	if err != nil {
		if *harness != "plain" {
			fmt.Println("{}")
		}
		return 0
	}
	if out != "" {
		fmt.Println(out)
	}
	return 0
}

func cmdUninstall(args []string, env *config.RuntimeEnv) int {
	fs := flag.NewFlagSet("uninstall", flag.ContinueOnError)
	purgeData := fs.Bool("purge-data", false, "Also delete data_dir vault")
	unlinkSkills := fs.Bool("unlink-skills", false, "Unlink custom skills instead of materializing")
	noRestoreOMP := fs.Bool("no-restore-omp", false, "Do not restore previous OMP config")
	dryRun := fs.Bool("dry-run", false, "Dry run")
	if err := parseFlexible(fs, args); err != nil {
		return 2
	}
	return doctor.RunUninstall(env, doctor.UninstallOpts{
		PurgeData:    *purgeData,
		UnlinkSkills: *unlinkSkills,
		NoRestoreOMP: *noRestoreOMP,
		DryRun:       *dryRun,
	})
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

// parseFlexible allows flags to appear before or after positional arguments
// (e.g. `agent-brain search "glibc" --explain --json`).
func parseFlexible(fs *flag.FlagSet, args []string) error {
	var flagArgs, posArgs []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			posArgs = append(posArgs, args[i+1:]...)
			break
		}
		if len(a) > 1 && a[0] == '-' {
			name := strings.TrimLeft(a, "-")
			if strings.Contains(name, "=") {
				flagArgs = append(flagArgs, a)
				continue
			}
			flagArgs = append(flagArgs, a)
			if f := fs.Lookup(name); f != nil {
				isBool := false
				if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
					isBool = true
				}
				if !isBool && i+1 < len(args) {
					i++
					flagArgs = append(flagArgs, args[i])
				}
			}
			continue
		}
		posArgs = append(posArgs, a)
	}
	return fs.Parse(append(flagArgs, posArgs...))
}
