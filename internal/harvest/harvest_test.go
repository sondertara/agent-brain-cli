package harvest

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sondertara/agent-brain-cli/internal/config"
	"github.com/sondertara/agent-brain-cli/internal/index"
	"github.com/sondertara/agent-brain-cli/internal/integrations"
	"github.com/sondertara/agent-brain-cli/internal/vault"
)

func TestExtractCommandStems_OpenVocabAndHeredocStrip(t *testing.T) {
	cmd := "FOO=1 sudo env -u x ./scripts/build_opencv5.sh && ls -la | rg foo && git -C repo status && git tag -a v1.0 -m ok && pnpm run typecheck && appship uninstall foo && objdump -T app && gh release create v1 && python3 - <<'PY'\nimport os\nrm -rf /fake\ncargo build\nPY"
	got := index.ExtractCommandStems(cmd)
	want := []string{
		"./scripts/build_opencv5.sh",
		"git tag",
		"pnpm run typecheck",
		"appship uninstall",
		"objdump -T",
		"gh release",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ExtractCommandStems mismatch:\ngot:  %v\nwant: %v", got, want)
	}
}

func TestHarvest_RepairsNegativeDeltaCorrectionsAndPrune(t *testing.T) {
	root := t.TempDir()
	env := config.ForRoot(root)
	cfg := config.DefaultConfig()
	dataDir := cfg.Storage.ResolvedDataDir(env)
	if err := vault.EnsureVault(dataDir, false); err != nil {
		t.Fatal(err)
	}
	_, _, err := vault.WriteObservation(dataDir, vault.WriteRequest{
		RelPath:  "domains/linux.md",
		Category: "rule",
		Content:  "不要在离线打包中使用 --enable-wayland-ime 参数避免启动失败。",
		Title:    "Linux",
		Tags:     []string{"linux", "wayland"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Register a project `lumendrop`
	repoDir := filepath.Join(root, "ws", "lumendrop")
	_ = os.MkdirAll(repoDir, 0o755)
	_ = os.MkdirAll(env.StateDir(), 0o755)
	regBytes, _ := json.Marshal(map[string]string{repoDir: "lumendrop"})
	_ = os.WriteFile(env.ProjectsFile(), regBytes, 0o644)

	now := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)

	writeAgy := func(cid string, lines []map[string]any) {
		p := filepath.Join(env.Home, ".gemini", "antigravity", "brain", cid, ".system_generated", "logs", "transcript.jsonl")
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		var b strings.Builder
		for _, ln := range lines {
			raw, _ := json.Marshal(ln)
			b.Write(raw)
			b.WriteByte('\n')
		}
		if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeAgy("s1-repair", []map[string]any{
		{"type": "SYSTEM_MESSAGE", "created_at": now.Add(-48 * time.Hour).Format(time.RFC3339), "content": "Workspace: " + repoDir},
		{"type": "USER_INPUT", "created_at": now.Add(-48 * time.Hour).Format(time.RFC3339), "content": "<USER_REQUEST>以后前端依赖统一用 pnpm 管理，不要再用 npm 装包了。</USER_REQUEST>"},
		{"type": "PLANNER_RESPONSE", "created_at": now.Add(-47 * time.Hour).Format(time.RFC3339), "content": "", "tool_calls": []map[string]any{
			{"name": "read_file", "args": map[string]any{"Path": `"/home/user/.agents/skills/custom-repair-skill/SKILL.md"`}},
		}},
		{"type": "PLANNER_RESPONSE", "created_at": now.Add(-47 * time.Hour).Format(time.RFC3339), "content": "building", "tool_calls": []map[string]any{
			{"name": "run_command", "args": map[string]any{"CommandLine": `"./scripts/build_opencv5.sh && objdump -T out"`}},
		}},
		{"type": "GENERIC", "created_at": now.Add(-47 * time.Hour).Format(time.RFC3339), "content": "Command exited with code 2.\nerror"},
		{"type": "USER_INPUT", "created_at": now.Add(-46 * time.Hour).Format(time.RFC3339), "content": "<USER_REQUEST>要不要把项目里的 yarn 换成 pnpm 吗？</USER_REQUEST>"},
		{"type": "USER_INPUT", "created_at": now.Add(-45 * time.Hour).Format(time.RFC3339), "content": "<USER_REQUEST>不要在离线打包中使用 --enable-wayland-ime 参数，直接去掉。</USER_REQUEST>"},
		{"type": "PLANNER_RESPONSE", "created_at": now.Add(-45 * time.Hour).Format(time.RFC3339), "content": "已修复完成。"},
	})

	writeAgy("s2-late", []map[string]any{
		{"type": "SYSTEM_MESSAGE", "created_at": now.Add(-24 * time.Hour).Format(time.RFC3339), "content": "Workspace: " + repoDir},
		{"type": "USER_INPUT", "created_at": now.Add(-24 * time.Hour).Format(time.RFC3339), "content": "<USER_REQUEST>继续构建 lumendrop 离线包</USER_REQUEST>"},
		{"type": "GENERIC", "created_at": now.Add(-23 * time.Hour).Format(time.RFC3339), "content": "Command exited with code 1.\nboom"},
		{"type": "PLANNER_RESPONSE", "created_at": now.Add(-23 * time.Hour).Format(time.RFC3339), "content": "", "tool_calls": []map[string]any{
			{"name": "read_file", "args": map[string]any{"Path": `"/home/user/.agents/skills/late-skill/SKILL.md"`}},
			{"name": "run_command", "args": map[string]any{"CommandLine": `"./scripts/build_opencv5.sh && objdump -T out"`}},
		}},
		{"type": "PLANNER_RESPONSE", "created_at": now.Add(-22 * time.Hour).Format(time.RFC3339), "content": "验证通过。"},
	})

	// 2. Seed 2 OMP sessions running ONLY plain `go test` with 0 errors (must be suppressed by Negative-Delta Gate!).
	plainRepo := filepath.Join(root, "ws", "plain-go")
	_ = os.MkdirAll(plainRepo, 0o755)
	_ = os.WriteFile(filepath.Join(plainRepo, "go.mod"), []byte("module plain\n"), 0o644)
	ompDir := filepath.Join(env.Home, ".omp", "agent", "sessions", "-plain")
	_ = os.MkdirAll(ompDir, 0o755)
	for i := 1; i <= 2; i++ {
		ts := now.Add(time.Duration(-12*i) * time.Hour).Format(time.RFC3339)
		raw := strings.Join([]string{
			fmt.Sprintf(`{"type":"session","id":"omp-plain-%d","cwd":"%s","timestamp":"%s"}`, i, plainRepo, ts),
			fmt.Sprintf(`{"type":"message","timestamp":"%s","message":{"role":"user","content":[{"type":"text","text":"run tests %d"}]}}`, ts, i),
			fmt.Sprintf(`{"type":"message","timestamp":"%s","message":{"role":"assistant","content":[{"type":"toolCall","name":"bash","arguments":{"command":"go test ./..."}}]}}`, ts),
			fmt.Sprintf(`{"type":"message","timestamp":"%s","message":{"role":"assistant","content":[{"type":"text","text":"ok"}]}}`, ts),
		}, "\n") + "\n"
		_ = os.WriteFile(filepath.Join(ompDir, fmt.Sprintf("omp-plain-%d.jsonl", i)), []byte(raw), 0o644)
	}

	cfg.Sessions.Sources = []string{"antigravity", "omp"}
	st, err := index.Open(env.IndexDBFile())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.SyncMemory(dataDir, true); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SyncSessions(cfg, env, true); err != nil {
		t.Fatal(err)
	}

	rep, err := Run(st, cfg, env, Options{Days: 7, Now: now})
	if err != nil {
		t.Fatal(err)
	}

	foundRepair := false
	for _, r := range rep.SkillRepairs {
		if r.SkillName == "custom-repair-skill" {
			foundRepair = true
		}
		if r.SkillName == "late-skill" {
			t.Fatalf("late-skill loaded AFTER error must not be flagged for repair: %+v", rep.SkillRepairs)
		}
	}
	if !foundRepair {
		t.Fatalf("expected custom-repair-skill in SkillRepairs, got %+v", rep.SkillRepairs)
	}

	if rep.SuppressedRoutine < 1 {
		t.Fatalf("expected at least 1 suppressed routine cluster (plain go test), got %d", rep.SuppressedRoutine)
	}
	foundCustomWF := false
	for _, wf := range rep.WorkflowCandidates {
		if wf.Project == "lumendrop" && strings.Contains(strings.Join(wf.Stems, " "), "build_opencv5.sh") {
			foundCustomWF = true
		}
		if len(wf.Stems) == 1 && wf.Stems[0] == "go test" {
			t.Fatalf("plain go test should have been suppressed by Negative-Delta Gate: %+v", wf)
		}
	}
	if !foundCustomWF {
		t.Fatalf("expected lumendrop custom script workflow candidate, got %+v", rep.WorkflowCandidates)
	}

	if len(rep.CorrectionCandidates) != 1 || !strings.Contains(rep.CorrectionCandidates[0].Text, "pnpm") {
		t.Fatalf("expected exactly 1 novel pnpm correction, got %+v", rep.CorrectionCandidates)
	}
}

func TestBuiltinSkillConsolidationPrunesRetiredSymlinks(t *testing.T) {
	root := t.TempDir()
	env := config.ForRoot(root)
	cfg := config.DefaultConfig()
	dataDir := cfg.Storage.ResolvedDataDir(env)
	_ = vault.EnsureVault(dataDir, false)
	_ = os.MkdirAll(filepath.Join(env.Home, ".gemini", "config"), 0o755)
	_ = os.MkdirAll(env.BinDir, 0o755)
	_ = os.WriteFile(env.CLIBin, []byte("#!/bin/sh\nexit 0\n"), 0o755)

	retired := []string{"memory-notes", "memory-reflect", "memory-defrag"}
	var prevLinks []string
	agentSkillsDir := filepath.Join(env.Home, ".agents", "skills")
	_ = os.MkdirAll(agentSkillsDir, 0o755)
	for _, name := range retired {
		bDir := filepath.Join(env.BuiltinSkillsDir(), name)
		_ = os.MkdirAll(bDir, 0o755)
		_ = os.WriteFile(filepath.Join(bDir, "SKILL.md"), []byte("---\nname: "+name+"\ndescription: old\n---\n"), 0o644)
		ln := filepath.Join(agentSkillsDir, name)
		_ = os.Symlink(bDir, ln)
		prevLinks = append(prevLinks, ln)
	}
	_ = config.WriteJSONAtomic(env.StateFile(), map[string]any{
		"builtin_links": prevLinks,
	}, 0o600)

	names, err := vault.SyncBuiltinSkills(env, false)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(names, []string{"brain-protocol", "skill-distill"}) {
		t.Fatalf("expected exactly 2 consolidated builtin skills, got %v", names)
	}
	if _, err := integrations.SyncAll(cfg, env, "", false); err != nil {
		t.Fatal(err)
	}
	for _, name := range retired {
		if _, err := os.Stat(filepath.Join(env.BuiltinSkillsDir(), name)); !os.IsNotExist(err) {
			t.Fatalf("retired builtin dir %s should have been removed", name)
		}
		if _, err := os.Lstat(filepath.Join(agentSkillsDir, name)); !os.IsNotExist(err) {
			t.Fatalf("retired builtin symlink %s should have been pruned", name)
		}
	}
}

func TestCheckWatermarkDualGateAndReset(t *testing.T) {
	root := t.TempDir()
	env := config.ForRoot(root)
	cfg := config.DefaultConfig()
	dataDir := cfg.Storage.ResolvedDataDir(env)
	_ = vault.EnsureVault(dataDir, false)
	now := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)

	ompDir := filepath.Join(env.Home, ".omp", "agent", "sessions", "-wm")
	_ = os.MkdirAll(ompDir, 0o755)
	for i := 0; i < 12; i++ {
		ts := now.AddDate(0, 0, -(i % 10)).Format(time.RFC3339)
		if i == 11 {
			ts = now.AddDate(0, 0, -10).Format(time.RFC3339)
		}
		raw := strings.Join([]string{
			fmt.Sprintf(`{"type":"session","id":"wm-%02d","cwd":"%s","timestamp":"%s"}`, i, root, ts),
			fmt.Sprintf(`{"type":"message","timestamp":"%s","message":{"role":"user","content":[{"type":"text","text":"u1 %d"}]}}`, ts, i),
			fmt.Sprintf(`{"type":"message","timestamp":"%s","message":{"role":"assistant","content":[{"type":"text","text":"a1 %d"}]}}`, ts, i),
			fmt.Sprintf(`{"type":"message","timestamp":"%s","message":{"role":"user","content":[{"type":"text","text":"u2 %d"}]}}`, ts, i),
			fmt.Sprintf(`{"type":"message","timestamp":"%s","message":{"role":"assistant","content":[{"type":"text","text":"a2 %d"}]}}`, ts, i),
		}, "\n") + "\n"
		_ = os.WriteFile(filepath.Join(ompDir, fmt.Sprintf("wm-%02d.jsonl", i)), []byte(raw), 0o644)
	}

	cfg.Sessions.Sources = []string{"omp"}
	st, err := index.Open(env.IndexDBFile())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.SyncSessions(cfg, env, true); err != nil {
		t.Fatal(err)
	}

	wm := checkWatermarkAt(st, now)
	if !wm.Due || wm.UnreviewedSessions != 12 || wm.DaysSpan < 7 {
		t.Fatalf("expected Due=true with 12 sessions >=7d span, got %+v", wm)
	}

	if err := MarkReviewed(st, now); err != nil {
		t.Fatal(err)
	}
	wmAfter := checkWatermarkAt(st, now)
	if wmAfter.Due || wmAfter.UnreviewedSessions != 0 {
		t.Fatalf("expected Due=false and 0 unreviewed after MarkReviewed, got %+v", wmAfter)
	}
}

func TestHarvest_PostSkillErrorWindowAndSlugAndRoutineWithErrors(t *testing.T) {
	if got := deriveSkillSlug("any2md", []string{"bash build.sh", "bash smoke-test.sh"}); got != "build-workflow" {
		t.Fatalf("expected build-workflow, got %q", got)
	}

	root := t.TempDir()
	env := config.ForRoot(root)
	cfg := config.DefaultConfig()
	dataDir := cfg.Storage.ResolvedDataDir(env)
	_ = vault.EnsureVault(dataDir, false)
	now := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)

	repoDir := filepath.Join(root, "ws", "pyproj")
	_ = os.MkdirAll(repoDir, 0o755)
	_ = os.MkdirAll(env.StateDir(), 0o755)
	regBytes, _ := json.Marshal(map[string]string{repoDir: "pyproj"})
	_ = os.WriteFile(env.ProjectsFile(), regBytes, 0o644)

	writeAgy := func(cid string, lines []map[string]any) {
		p := filepath.Join(env.Home, ".gemini", "antigravity", "brain", cid, ".system_generated", "logs", "transcript.jsonl")
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		var b strings.Builder
		for _, ln := range lines {
			raw, _ := json.Marshal(ln)
			b.Write(raw)
			b.WriteByte('\n')
		}
		if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Session 1: loads `stale-distant-skill`, runs 7 unrelated ops (>6 window), THEN errors -> must NOT flag.
	// Also runs routine `python -m pytest` + `python -m ruff` with exit code 1 -> must STILL be suppressed.
	s1 := []map[string]any{
		{"type": "SYSTEM_MESSAGE", "created_at": now.Add(-24 * time.Hour).Format(time.RFC3339), "content": "Workspace: " + repoDir},
		{"type": "USER_INPUT", "created_at": now.Add(-24 * time.Hour).Format(time.RFC3339), "content": "<USER_REQUEST>run py checks</USER_REQUEST>"},
		{"type": "PLANNER_RESPONSE", "created_at": now.Add(-24 * time.Hour).Format(time.RFC3339), "content": "", "tool_calls": []map[string]any{
			{"name": "read_file", "args": map[string]any{"Path": `"/home/user/.agents/skills/stale-distant-skill/SKILL.md"`}},
		}},
	}
	for i := 1; i <= 7; i++ {
		s1 = append(s1, map[string]any{
			"type": "PLANNER_RESPONSE", "created_at": now.Add(-23 * time.Hour).Format(time.RFC3339), "content": "",
			"tool_calls": []map[string]any{{"name": "run_command", "args": map[string]any{"CommandLine": fmt.Sprintf(`"python -m pytest tests/t%d.py"`, i)}}},
		})
	}
	s1 = append(s1,
		map[string]any{"type": "PLANNER_RESPONSE", "created_at": now.Add(-22 * time.Hour).Format(time.RFC3339), "content": "",
			"tool_calls": []map[string]any{{"name": "run_command", "args": map[string]any{"CommandLine": `"python -m ruff check src"`}}}},
		map[string]any{"type": "GENERIC", "created_at": now.Add(-22 * time.Hour).Format(time.RFC3339), "content": "Command exited with code 1.\nlint failed"},
		map[string]any{"type": "PLANNER_RESPONSE", "created_at": now.Add(-21 * time.Hour).Format(time.RFC3339), "content": "fixed"},
	)
	writeAgy("s-distant", s1)

	// Session 2: loads `near-skill`, runs 1 command (<=6 window), errors -> MUST flag; also repeats pytest+ruff.
	writeAgy("s-near", []map[string]any{
		{"type": "SYSTEM_MESSAGE", "created_at": now.Add(-12 * time.Hour).Format(time.RFC3339), "content": "Workspace: " + repoDir},
		{"type": "USER_INPUT", "created_at": now.Add(-12 * time.Hour).Format(time.RFC3339), "content": "<USER_REQUEST>run py checks again</USER_REQUEST>"},
		{"type": "PLANNER_RESPONSE", "created_at": now.Add(-12 * time.Hour).Format(time.RFC3339), "content": "", "tool_calls": []map[string]any{
			{"name": "read_file", "args": map[string]any{"Path": `"/home/user/.agents/skills/near-skill/SKILL.md"`}},
			{"name": "run_command", "args": map[string]any{"CommandLine": `"python -m pytest && python -m ruff check"`}},
		}},
		{"type": "GENERIC", "created_at": now.Add(-12 * time.Hour).Format(time.RFC3339), "content": "Command exited with code 1.\nfail"},
		{"type": "PLANNER_RESPONSE", "created_at": now.Add(-11 * time.Hour).Format(time.RFC3339), "content": "done"},
	})

	cfg.Sessions.Sources = []string{"antigravity"}
	st, err := index.Open(env.IndexDBFile())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_, _ = st.SyncSessions(cfg, env, true)

	rep, err := Run(st, cfg, env, Options{Days: 7, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	foundNear := false
	for _, r := range rep.SkillRepairs {
		if r.SkillName == "stale-distant-skill" {
			t.Fatalf("stale-distant-skill (>6 steps before error) must not be flagged: %+v", rep.SkillRepairs)
		}
		if r.SkillName == "near-skill" {
			foundNear = true
		}
	}
	if !foundNear {
		t.Fatalf("expected near-skill in SkillRepairs, got %+v", rep.SkillRepairs)
	}
	if rep.SuppressedRoutine < 1 {
		t.Fatalf("expected pytest+ruff cluster with errors to be suppressed, got suppressed=%d workflows=%+v", rep.SuppressedRoutine, rep.WorkflowCandidates)
	}
	for _, wf := range rep.WorkflowCandidates {
		if wf.Project == "pyproj" {
			t.Fatalf("routine pytest+ruff cluster should have been suppressed even with errors: %+v", wf)
		}
	}
}

func TestHarvest_WrapUpStyleAndSessionContrasts(t *testing.T) {
	root := t.TempDir()
	env := config.ForRoot(root)
	cfg := config.DefaultConfig()
	dataDir := cfg.Storage.ResolvedDataDir(env)
	_ = vault.EnsureVault(dataDir, false)
	now := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)

	repoDir := filepath.Join(root, "ws", "demo")
	_ = os.MkdirAll(repoDir, 0o755)
	_ = os.MkdirAll(env.StateDir(), 0o755)
	regBytes, _ := json.Marshal(map[string]string{repoDir: "demo"})
	_ = os.WriteFile(env.ProjectsFile(), regBytes, 0o644)

	writeAgy := func(cid string, lines []map[string]any) {
		p := filepath.Join(env.Home, ".gemini", "antigravity", "brain", cid, ".system_generated", "logs", "transcript.jsonl")
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		var b strings.Builder
		for _, ln := range lines {
			raw, _ := json.Marshal(ln)
			b.Write(raw)
			b.WriteByte('\n')
		}
		if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Negative session (2 tool errors) running `bash pack.sh` + `go test` and ending with a gentle wrap-up style preference.
	writeAgy("s-neg", []map[string]any{
		{"type": "SYSTEM_MESSAGE", "created_at": now.Add(-20 * time.Hour).Format(time.RFC3339), "content": "Workspace: " + repoDir},
		{"type": "USER_INPUT", "created_at": now.Add(-20 * time.Hour).Format(time.RFC3339), "content": "<USER_REQUEST>开始修复打包脚本</USER_REQUEST>"},
		{"type": "PLANNER_RESPONSE", "created_at": now.Add(-19 * time.Hour).Format(time.RFC3339), "content": "running", "tool_calls": []map[string]any{
			{"name": "run_command", "args": map[string]any{"CommandLine": `"bash pack.sh && go test ./..."`}},
		}},
		{"type": "GENERIC", "created_at": now.Add(-19 * time.Hour).Format(time.RFC3339), "content": "Command exited with code 1."},
		{"type": "GENERIC", "created_at": now.Add(-18 * time.Hour).Format(time.RFC3339), "content": "Command exited with code 1."},
		{"type": "USER_INPUT", "created_at": now.Add(-17 * time.Hour).Format(time.RFC3339), "content": "<USER_REQUEST>顺便记住，后面脚本输出默认用 UTF-8 无 BOM 格式。</USER_REQUEST>"},
		{"type": "PLANNER_RESPONSE", "created_at": now.Add(-17 * time.Hour).Format(time.RFC3339), "content": "好的"},
		{"type": "USER_INPUT", "created_at": now.Add(-16 * time.Hour).Format(time.RFC3339), "content": "<USER_REQUEST>提交吧，顺便帮我推到远程分支</USER_REQUEST>"},
	})

	// Positive session (0 errors) running `bash verify.sh` + `go test`.
	writeAgy("s-pos", []map[string]any{
		{"type": "SYSTEM_MESSAGE", "created_at": now.Add(-10 * time.Hour).Format(time.RFC3339), "content": "Workspace: " + repoDir},
		{"type": "USER_INPUT", "created_at": now.Add(-10 * time.Hour).Format(time.RFC3339), "content": "<USER_REQUEST>跑一下校验脚本</USER_REQUEST>"},
		{"type": "PLANNER_RESPONSE", "created_at": now.Add(-9 * time.Hour).Format(time.RFC3339), "content": "running", "tool_calls": []map[string]any{
			{"name": "run_command", "args": map[string]any{"CommandLine": `"bash verify.sh && go test ./..."`}},
		}},
		{"type": "GENERIC", "created_at": now.Add(-9 * time.Hour).Format(time.RFC3339), "content": "Command exited with code 0."},
		{"type": "PLANNER_RESPONSE", "created_at": now.Add(-8 * time.Hour).Format(time.RFC3339), "content": "通过"},
	})

	cfg.Sessions.Sources = []string{"antigravity"}
	st, err := index.Open(env.IndexDBFile())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.SyncSessions(cfg, env, true); err != nil {
		t.Fatal(err)
	}

	rep, err := Run(st, cfg, env, Options{Days: 7, Now: now})
	if err != nil {
		t.Fatal(err)
	}

	// Verify wrap-up style preference captured, action-only "提交吧" filtered out.
	if len(rep.CorrectionCandidates) != 1 || !strings.Contains(rep.CorrectionCandidates[0].Text, "UTF-8") {
		t.Fatalf("expected 1 wrap-up-style UTF-8 preference candidate, got %+v", rep.CorrectionCandidates)
	}
	hasStyle := false
	for _, sg := range rep.CorrectionCandidates[0].Signals {
		if sg == "wrap-up-style" {
			hasStyle = true
		}
	}
	if !hasStyle {
		t.Fatalf("expected wrap-up-style signal tag, got %+v", rep.CorrectionCandidates[0].Signals)
	}

	// Verify positive-vs-negative contrast surfaced `bash pack.sh` vs `bash verify.sh`.
	if len(rep.SessionContrasts) != 1 || rep.SessionContrasts[0].Project != "demo" {
		t.Fatalf("expected 1 contrast for project demo, got %+v", rep.SessionContrasts)
	}
	sc := rep.SessionContrasts[0]
	if !reflect.DeepEqual(sc.ErrorOnlyStems, []string{"bash pack.sh"}) || !reflect.DeepEqual(sc.CleanOnlyStems, []string{"bash verify.sh"}) {
		t.Fatalf("unexpected contrast stems: err=%v clean=%v", sc.ErrorOnlyStems, sc.CleanOnlyStems)
	}
}
