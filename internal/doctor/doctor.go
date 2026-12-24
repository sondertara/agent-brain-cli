package doctor

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/sondertara/agent-brain-cli/internal/brief"
	"github.com/sondertara/agent-brain-cli/internal/config"
	"github.com/sondertara/agent-brain-cli/internal/defense"
	"github.com/sondertara/agent-brain-cli/internal/harvest"
	"github.com/sondertara/agent-brain-cli/internal/index"
	"github.com/sondertara/agent-brain-cli/internal/integrations"
	"github.com/sondertara/agent-brain-cli/internal/project"
	"github.com/sondertara/agent-brain-cli/internal/vault"
)

type ReconcileOpts struct {
	DataDir      string
	Agents       string
	ForceReindex bool
	DryRun       bool
}

func Reconcile(env *config.RuntimeEnv, opts ReconcileOpts) error {
	cfg, err := config.Load(env)
	if err != nil {
		return err
	}
	if strings.TrimSpace(opts.DataDir) != "" {
		cfg.Storage.DataDir = strings.TrimSpace(opts.DataDir)
	}
	if strings.TrimSpace(opts.Agents) != "" {
		cfg, err = config.SetValues(cfg, []string{"agents.targets=" + opts.Agents})
		if err != nil {
			return err
		}
	}
	dataDir := cfg.Storage.ResolvedDataDir(env)

	fmt.Printf("==> [1/4] Converging pure-text vault (%s) & builtin skills\n", dataDir)
	if err := vault.EnsureVault(dataDir, opts.DryRun); err != nil {
		return err
	}
	if _, err := vault.SyncBuiltinSkills(env, opts.DryRun); err != nil {
		return err
	}

	fmt.Println("==> [2/4] Writing config.toml & runtime env")
	if _, err := config.Save(cfg, env, opts.DryRun); err != nil {
		return err
	}
	if !opts.DryRun {
		envContent := fmt.Sprintf("# Managed by agent-brain v2\nexport AGENT_BRAIN_DATA_DIR=%q\n", dataDir)
		_ = config.WriteFileAtomic(env.EnvFile(), []byte(envContent), 0o600)
	}

	fmt.Println("==> [3/4] Updating SQLite FTS5 L1 memory & L2 session archive index")
	if !opts.DryRun {
		st, err := index.Open(env.IndexDBFile())
		if err != nil {
			return err
		}
		mStats, err := st.SyncMemory(dataDir, opts.ForceReindex)
		if err != nil {
			_ = st.Close()
			return err
		}
		fmt.Printf("  [L1 memory] scanned=%d updated=%d active_obs=%d (%.1fms)\n",
			mStats.FilesScanned, mStats.FilesUpdated, mStats.ObsTotal, mStats.ElapsedMs)
		sStats, err := st.SyncSessions(cfg, env, opts.ForceReindex)
		if err != nil {
			fmt.Printf("  [L2 sessions] warning: %v\n", err)
		} else {
			fmt.Printf("  [L2 sessions] sources=%d updated=%d sessions=%d turns=%d (%.1fms)\n",
				sStats.SourcesScanned, sStats.SourcesUpdated, sStats.SessionsTotal, sStats.TurnsTotal, sStats.ElapsedMs)
		}
		_ = st.Close()
	}

	fmt.Println("==> [4/4] Integrating coding agents")
	if _, err := integrations.SyncAll(cfg, env, opts.Agents, opts.DryRun); err != nil {
		return err
	}
	return nil
}

func CollectChecks(env *config.RuntimeEnv) []config.CheckResult {
	cfg, cfgErr := config.Load(env)
	dataDir := cfg.Storage.ResolvedDataDir(env)
	var results []config.CheckResult

	secCore := "Runtime & SQLite FTS5 Index (L1 Memory + L2 Sessions)"
	if cfgErr != nil {
		results = append(results, config.CheckResult{Status: "fail", Section: secCore, Message: fmt.Sprintf("config.toml invalid: %v", cfgErr)})
	}
	if st, err := os.Stat(env.CLIBin); err == nil && !st.IsDir() && (st.Mode()&0o111) != 0 {
		results = append(results, config.CheckResult{Status: "ok", Section: secCore, Message: fmt.Sprintf("agent-brain binary present: %s (v%s)", env.CLIBin, config.Version)})
	} else {
		results = append(results, config.CheckResult{Status: "fail", Section: secCore, Message: fmt.Sprintf("agent-brain binary missing or not executable: %s", env.CLIBin)})
	}
	if _, err1 := os.Stat(env.ConfigFile()); err1 == nil {
		if _, err2 := os.Stat(env.StateFile()); err2 == nil {
			results = append(results, config.CheckResult{Status: "ok", Section: secCore, Message: fmt.Sprintf("XDG layout verified (config=%s, state=%s)", env.ConfigFile(), env.StateFile())})
		} else {
			results = append(results, config.CheckResult{Status: "fail", Section: secCore, Message: "state.json missing; run `agent-brain doctor --fix`"})
		}
	} else {
		results = append(results, config.CheckResult{Status: "fail", Section: secCore, Message: "config.toml missing; run `agent-brain doctor --fix`"})
	}

	if st, err := index.Open(env.IndexDBFile()); err != nil {
		results = append(results, config.CheckResult{Status: "fail", Section: secCore, Message: fmt.Sprintf("cannot open index.db: %v", err)})
	} else {
		_, _ = st.SyncMemory(dataDir, false)
		cnt := st.Counts()
		results = append(results, config.CheckResult{
			Status:  "ok",
			Section: secCore,
			Message: fmt.Sprintf("FTS5 index healthy: %d active obs (%d superseded), %d L2 sessions (%d turns)", cnt.ActiveObs, cnt.SupersededObs, cnt.Sessions, cnt.SessionTurns),
		})
		probeRes, err := st.SearchMemory(index.MemorySearchOpts{Query: "Linux glibc 离线", Limit: 3})
		if err != nil {
			results = append(results, config.CheckResult{Status: "fail", Section: secCore, Message: fmt.Sprintf("FTS5 search probe failed: %v", err)})
		} else {
			results = append(results, config.CheckResult{
				Status:  "ok",
				Section: secCore,
				Message: fmt.Sprintf("L1 FTS5 probe: %d hit(s) in %.2fms", len(probeRes.Hits), probeRes.ElapsedMs),
			})
		}
		_ = st.Close()
	}

	// 2. SessionStart L0+L1 Hooks
	secHook := "SessionStart L0+L1 Static Injection"
	for _, harness := range []string{"antigravity", "claude", "cursor"} {
		t0 := time.Now()
		p := brief.HookPayload{CWD: env.Home}
		if harness == "cursor" {
			p = brief.HookPayload{WorkspaceRoots: []string{env.Home}}
		}
		txt := brief.BuildSessionStart(p, cfg, env)
		out, err := brief.FormatOutput(harness, txt)
		ms := float64(time.Since(t0).Microseconds()) / 1000.0
		if err != nil || !strings.Contains(out, "l0-l1-static") || strings.Contains(out, "Active Project:") {
			results = append(results, config.CheckResult{Status: "fail", Section: secHook, Message: fmt.Sprintf("session-start (%s) invalid or leaked project", harness)})
		} else {
			results = append(results, config.CheckResult{Status: "ok", Section: secHook, Message: fmt.Sprintf("session-start (%s) valid L0+L1 brief without project leak (%.1f ms)", harness, ms)})
		}
	}

	// 3. Multi-Agent Integrations
	results = append(results, integrations.VerifyAll(cfg, env)...)

	// 3b. Global Skill Budget Check (SkillsBench / anti-bloat cap <= 30)
	globalSkillDir := filepath.Join(env.Home, ".agents", "skills")
	globalSkillTotal := countSkillsDir(globalSkillDir)
	if globalSkillTotal > harvest.GlobalSkillBudgetMax {
		results = append(results, config.CheckResult{
			Status:  "warn",
			Section: integrations.VerifySection,
			Message: fmt.Sprintf("Global ~/.agents/skills has %d skills (exceeds recommended <=%d budget; run `agent-brain harvest` to prune)", globalSkillTotal, harvest.GlobalSkillBudgetMax),
		})
	} else {
		results = append(results, config.CheckResult{
			Status:  "ok",
			Section: integrations.VerifySection,
			Message: fmt.Sprintf("Global skill budget healthy: %d/%d in ~/.agents/skills", globalSkillTotal, harvest.GlobalSkillBudgetMax),
		})
	}

	// 4. Vault Hygiene & Memory Defense
	secVault := "Pure Data Vault Hygiene & Memory Defense"
	notes, _ := vault.LoadAllNotes(dataDir)
	secretCount := 0
	for _, n := range notes {
		for _, o := range n.Observations {
			if findings := defense.Scan(o.Content); len(findings) > 0 {
				secretCount++
				results = append(results, config.CheckResult{
					Status:  "fail",
					Section: secVault,
					Message: fmt.Sprintf("Memory Defense flagged %s:%d (%s)", o.RelPath, o.LineNum, findings[0].Rule),
				})
			}
		}
	}
	if secretCount == 0 {
		results = append(results, config.CheckResult{Status: "ok", Section: secVault, Message: fmt.Sprintf("Memory Defense scanned %d vault notes: 0 secrets detected", len(notes))})
	}

	if _, err := os.Stat(filepath.Join(dataDir, ".git")); err == nil && env.Which("git") != "" {
		out, _ := exec.Command(env.Which("git"), "-C", dataDir, "status", "--porcelain").Output()
		var bad []string
		for _, ln := range strings.Split(string(out), "\n") {
			for _, ext := range []string{".env", ".db", ".sqlite", ".tar.gz", ".key", ".pem", ".cred"} {
				if strings.Contains(ln, ext) {
					bad = append(bad, strings.TrimSpace(ln))
					break
				}
			}
		}
		if len(bad) > 0 {
			results = append(results, config.CheckResult{Status: "fail", Section: secVault, Message: fmt.Sprintf("Sensitive/DB files in %s: %s", dataDir, strings.Join(bad, ", "))})
		} else {
			results = append(results, config.CheckResult{Status: "ok", Section: secVault, Message: fmt.Sprintf("Data vault git hygiene clean (%s)", dataDir)})
		}
	}
	return results
}

func RunDoctor(env *config.RuntimeEnv, asJSON bool) int {
	results := CollectChecks(env)
	passed := true
	for _, r := range results {
		if r.Status == "fail" {
			passed = false
		}
	}
	if asJSON {
		b, _ := json.MarshalIndent(map[string]any{"passed": passed, "checks": results}, "", "  ")
		fmt.Println(string(b))
		if passed {
			return 0
		}
		return 1
	}

	var sections []string
	bySec := map[string][]config.CheckResult{}
	for _, r := range results {
		if _, ok := bySec[r.Section]; !ok {
			sections = append(sections, r.Section)
		}
		bySec[r.Section] = append(bySec[r.Section], r)
	}
	tags := map[string]string{"ok": "[ok]  ", "warn": "[warn]", "fail": "[fail]"}
	for idx, sec := range sections {
		fmt.Printf("== %d. %s\n", idx+1, sec)
		for _, item := range bySec[sec] {
			fmt.Printf("  %s %s\n", tags[item.Status], item.Message)
		}
	}
	fmt.Println()
	if passed {
		fmt.Println("Result: ALL CHECKS PASSED")
		return 0
	}
	fmt.Println("Result: SOME CHECKS FAILED")
	return 1
}

func RunStatus(env *config.RuntimeEnv, asJSON bool) int {
	cfg, err := config.Load(env)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error loading config: %v\n", err)
		return 1
	}
	dataDir := cfg.Storage.ResolvedDataDir(env)
	state, _ := config.ReadJSONMap(env.StateFile())
	notes, _ := vault.LoadAllNotes(dataDir)
	projects := project.List(cfg, env)

	var counts index.Counts
	var wm harvest.WatermarkStatus
	if st, err := index.Open(env.IndexDBFile()); err == nil {
		counts = st.Counts()
		wm = harvest.CheckWatermark(st)
		_ = st.Close()
	}

	builtinSkills := listSkillNames(env.BuiltinSkillsDir())
	customSkills := listSkillNames(filepath.Join(dataDir, "skills"))
	globalSkillTotal := countSkillsDir(filepath.Join(env.Home, ".agents", "skills"))
	projectSkillTotal := 0
	for _, p := range projects {
		if len(p.BoundPaths) > 0 {
			projectSkillTotal += countSkillsDir(filepath.Join(p.BoundPaths[0], ".agents", "skills"))
		}
	}

	var agents []string
	if arr, ok := state["agents"].([]any); ok {
		for _, a := range arr {
			if s, ok := a.(string); ok {
				agents = append(agents, s)
			}
		}
	}

	summary := map[string]any{
		"version":     config.Version,
		"config_file": env.ConfigFile(),
		"data_dir":    dataDir,
		"index_db":    env.IndexDBFile(),
		"notes_count": len(notes),
		"index":       counts,
		"harvest":     wm,
		"skills": map[string]any{
			"builtin":       builtinSkills,
			"custom":        customSkills,
			"global_total":  globalSkillTotal,
			"global_budget": harvest.GlobalSkillBudgetMax,
			"project_total": projectSkillTotal,
			"on_uninstall":  cfg.Skills.OnUninstall,
		},
		"agents":   agents,
		"projects": projects,
	}
	if asJSON {
		b, _ := json.MarshalIndent(summary, "", "  ")
		fmt.Println(string(b))
		return 0
	}

	fmt.Printf("Version  : agent-brain v%s (pure Go static binary + SQLite FTS5)\n", config.Version)
	fmt.Printf("Config   : %s\n", env.ConfigFile())
	fmt.Printf("Data Dir : %s (%d markdown notes)\n", dataDir, len(notes))
	fmt.Printf("Index DB : %s (%d active obs, %d superseded; %d L2 sessions / %d turns)\n",
		env.IndexDBFile(), counts.ActiveObs, counts.SupersededObs, counts.Sessions, counts.SessionTurns)
	lastH := wm.LastHarvestAt
	if lastH == "" {
		lastH = "(never)"
	}
	fmt.Printf("Harvest  : unreviewed=%d (%dd span), last=%s, due=%v\n", wm.UnreviewedSessions, wm.DaysSpan, lastH, wm.Due)
	fmt.Printf("Skills   : %d builtin, %d custom, %d/%d global, %d project (on_uninstall=%s)\n",
		len(builtinSkills), len(customSkills), globalSkillTotal, harvest.GlobalSkillBudgetMax, projectSkillTotal, cfg.Skills.OnUninstall)
	if len(agents) > 0 {
		fmt.Printf("Agents   : %s\n", strings.Join(agents, ", "))
	} else {
		fmt.Println("Agents   : (not synced)")
	}
	fmt.Printf("Projects : %d registered\n", len(projects))
	for _, p := range projects {
		bp := strings.Join(p.BoundPaths, ", ")
		if bp == "" {
			bp = "(no bound local path)"
		}
		fmt.Printf("  - %s: %s\n", p.Slug, bp)
	}
	return 0
}

func listSkillNames(dir string) []string {
	var out []string
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			if _, err := os.Stat(filepath.Join(dir, e.Name(), "SKILL.md")); err == nil {
				out = append(out, e.Name())
			}
		}
	}
	return out
}

func countSkillsDir(dir string) int {
	return len(listSkillNames(dir))
}

type UninstallOpts struct {
	PurgeData    bool
	UnlinkSkills bool
	NoRestoreOMP bool
	DryRun       bool
}

func RunUninstall(env *config.RuntimeEnv, opts UninstallOpts) int {
	cfg, _ := config.Load(env)
	policy := cfg.Skills.OnUninstall
	if opts.UnlinkSkills {
		policy = "unlink"
	}
	state, _ := integrations.UninstallAll(cfg, env, policy, opts.NoRestoreOMP, opts.DryRun)
	dataDir := cfg.Storage.ResolvedDataDir(env)
	if dd, ok := state["data_dir"].(string); ok && dd != "" {
		dataDir = env.ExpandPath(dd)
	}

	fmt.Println("==> Removing shell rc blocks")
	patcher := &config.FilePatcher{Env: env, DryRun: opts.DryRun}
	for _, rc := range []string{".bashrc", ".profile", ".zshrc"} {
		p := filepath.Join(env.Home, rc)
		if changed, _ := patcher.RemoveMarkedBlock(p, config.SHBegin, config.SHEnd, false); changed {
			fmt.Printf("  [rc] cleaned %s\n", p)
		}
	}

	fmt.Println("==> Removing CLI binary & XDG runtime dirs")
	if !opts.DryRun {
		_ = os.Remove(env.CLIBin)
		_ = os.RemoveAll(env.ConfigDir())
		_ = os.RemoveAll(env.StateDir())
		_ = os.RemoveAll(env.AppDataDir())
		if opts.PurgeData {
			_ = os.RemoveAll(dataDir)
			fmt.Printf("  Purged data vault %s\n", dataDir)
		} else {
			fmt.Printf("  Preserved data vault %s (pass --purge-data to remove)\n", dataDir)
		}
	}
	fmt.Println("Uninstall complete.")
	return 0
}
