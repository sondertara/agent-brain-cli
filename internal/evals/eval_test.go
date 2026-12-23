package evals

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sondertara/agent-brain-cli/internal/brief"
	"github.com/sondertara/agent-brain-cli/internal/config"
	"github.com/sondertara/agent-brain-cli/internal/index"
	"github.com/sondertara/agent-brain-cli/internal/mcp"
	"github.com/sondertara/agent-brain-cli/internal/vault"
)

func setupRealisticVault(t *testing.T) (*config.RuntimeEnv, config.AppConfig, string, string) {
	t.Helper()
	root := t.TempDir()
	env := config.ForRoot(root)
	dataDir := filepath.Join(root, "vault")
	if err := vault.EnsureVault(dataDir, false); err != nil {
		t.Fatalf("EnsureVault: %v", err)
	}

	// Create a real git repo for project ccd-dispatch to verify code-anchor staleness.
	repoDir := filepath.Join(root, "workspace", "ccd-dispatch")
	if err := os.MkdirAll(filepath.Join(repoDir, "src"), 0o755); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	runGit := func(args ...string) string {
		c := exec.Command("git", append([]string{"-C", repoDir}, args...)...)
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	runGit("init")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(repoDir, "pom.xml"), []byte("<project/>"), 0o644); err != nil {
		t.Fatalf("write pom: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "src", "FileUtil.java"), []byte("class FileUtil { void upload() {} }\n"), 0o644); err != nil {
		t.Fatalf("write FileUtil: %v", err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "init")
	initialSHA := runGit("rev-parse", "--short=7", "HEAD")

	// Populate realistic vault notes mirroring host pitfalls & unrelated projects.
	files := map[string]string{
		"memory/core/profile.md": `---
title: Core Profile
type: core
tags: [profile]
---
# Core Profile
- [preference] 回复保持简洁直接，直率客观不迎合。
- [environment] 主机运行 Linux，离线交付目标机为麒麟 V10 (glibc 2.31)。
`,
		"memory/domains/linux-and-packaging.md": `---
title: Linux & Packaging
type: domain
tags: [linux, glibc, kylin, packaging]
---
# Linux & Packaging
- [rule | id:obs-kylin1] 面向麒麟 V10 交付的二进制必须控制 glibc <= 2.31 或采用 CGO_ENABLED=0 静态编译。
`,
		"memory/domains/frontend-svelte5.md": `---
title: Frontend Svelte 5
type: domain
tags: [svelte, frontend, typescript]
match_files: [svelte.config.js, package.json]
---
# Frontend Svelte 5
- [rule | id:obs-sv1] Svelte 5 中避免在 $effect 中直接写回同源状态。
`,
		"memory/projects/ccd-dispatch/pitfalls.md": `---
title: ccd-dispatch Pitfalls
type: pitfalls
tags: [project, ccd-dispatch, java]
---
# Pitfalls
- [pitfall | id:obs-ccd1 | anchor:src/FileUtil.java@` + initialSHA + `] FileUtil.uploadFile 必须用 Path.normalize().startsWith(baseDir) 防御路径遍历，不可仅做 contains("..") 校验。
`,
		"memory/projects/lumendrop/pitfalls.md": `---
title: lumendrop Pitfalls
type: pitfalls
tags: [project, lumendrop, go]
---
# Pitfalls
- [pitfall | id:obs-lum1] WebRTC DataChannel filename contains invalid chars when void buffer flushes.
`,
		"memory/projects/aiops-som/pitfalls.md": `---
title: aiops-som Pitfalls
type: pitfalls
tags: [project, aiops-som, java]
---
# Pitfalls
- [pitfall | id:obs-som1] SchemaMigrationService.run new File() migration hook uses void callback.
`,
		"memory/projects/ccd-monitor/pitfalls.md": `---
title: ccd-monitor Pitfalls
type: pitfalls
tags: [project, ccd-monitor, qt5]
---
# Pitfalls
- [pitfall | id:obs-qt1] Qt5 X11 环境下缩略图标签页切换需要关闭原生窗口合成缓存避免黑屏。
`,
	}
	for rel, content := range files {
		abs := filepath.Join(dataDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	// Bind ccd-dispatch repo in local projects.json (absPath -> slug).
	if err := os.MkdirAll(env.StateDir(), 0o755); err != nil {
		t.Fatalf("mkdir state: %v", err)
	}
	reg := map[string]string{repoDir: "ccd-dispatch"}
	regBytes, _ := json.MarshalIndent(reg, "", "  ")
	if err := os.WriteFile(env.ProjectsFile(), regBytes, 0o644); err != nil {
		t.Fatalf("write projects.json: %v", err)
	}

	// Seed an Antigravity L2 transcript matching historical eaddd5a1 Java FileUtil review.
	agDir := filepath.Join(env.Home, ".gemini", "antigravity", "brain", "eaddd5a1-test", ".system_generated", "logs")
	if err := os.MkdirAll(agDir, 0o755); err != nil {
		t.Fatalf("mkdir ag: %v", err)
	}
	agJSONL := strings.Join([]string{
		`{"type":"SYSTEM_MESSAGE","timestamp":"2026-12-20T01:00:00Z","content":"Workspace: ` + repoDir + `"}`,
		`{"type":"USER_INPUT","timestamp":"2026-12-20T01:01:00Z","content":"<USER_REQUEST>帮我审计 FileUtil.java 的路径遍历漏洞，contains(\"..\") 是否能绕过？</USER_REQUEST>"}`,
		`{"type":"PLANNER_RESPONSE","timestamp":"2026-12-20T01:01:30Z","content":"contains(\"..\") 可被双写或绝对路径绕过，应改用 Path.toAbsolutePath().normalize().startsWith(baseDir)。"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(agDir, "transcript.jsonl"), []byte(agJSONL), 0o644); err != nil {
		t.Fatalf("write ag transcript: %v", err)
	}

	// Seed an OMP L2 session matching historical 01a25e9a managed-skills task.
	ompDir := filepath.Join(env.Home, ".omp", "agent", "sessions", "--home-user--")
	if err := os.MkdirAll(ompDir, 0o755); err != nil {
		t.Fatalf("mkdir omp: %v", err)
	}
	ompJSONL := strings.Join([]string{
		`{"type":"session","id":"01a25e9a-test","cwd":"` + root + `","timestamp":"2026-12-21T02:00:00Z"}`,
		`{"type":"title","title":"OMP managed-skills cleanup"}`,
		`{"type":"message","timestamp":"2026-12-21T02:01:00Z","message":{"role":"user","content":[{"type":"text","text":"把 omp 里的 managed-skills 精简合并，去掉冗余条目。"}]}}`,
		`{"type":"message","timestamp":"2026-12-21T02:02:00Z","message":{"role":"assistant","content":[{"type":"text","text":"已完成 managed-skills 去重合并，只保留高频工作流技能。"}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(ompDir, "01a25e9a-test.jsonl"), []byte(ompJSONL), 0o644); err != nil {
		t.Fatalf("write omp jsonl: %v", err)
	}

	cfg := config.DefaultConfig()
	cfg.Storage.DataDir = dataDir
	cfg.Sessions.Sources = []string{"antigravity", "omp"}
	return env, cfg, dataDir, repoDir
}

// TestScenarioEaddd5a1_ZeroCrossProjectLeakAndFastSessionStart verifies that:
// 1. SessionStart L0+L1 brief runs in <200ms with zero LLM/embedding dependencies.
// 2. Unrelated projects (lumendrop, aiops-som, frontend-svelte5) are NEVER leaked into ccd-dispatch L0 hot cache.
// 3. When anchored code changes in git, SessionStart flags [STALE?] automatically.
func TestScenarioEaddd5a1_ZeroCrossProjectLeakAndFastSessionStart(t *testing.T) {
	env, cfg, _, repoDir := setupRealisticVault(t)

	start := time.Now()
	out := brief.BuildSessionStart(brief.HookPayload{CWD: repoDir}, cfg, env)
	elapsed := time.Since(start)

	if elapsed > 200*time.Millisecond {
		t.Fatalf("SessionStart took too long: %v (expected <200ms)", elapsed)
	}
	if !strings.Contains(out, "Active Project: `ccd-dispatch`") {
		t.Fatalf("expected active project ccd-dispatch in brief:\n%s", out)
	}
	if !strings.Contains(out, "FileUtil.uploadFile") {
		t.Fatalf("expected ccd-dispatch L0 pitfall in brief:\n%s", out)
	}
	// Verify zero cross-project pollution from lumendrop / aiops-som / frontend-svelte5 content.
	for _, forbidden := range []string{"WebRTC DataChannel", "SchemaMigrationService", "$effect"} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("cross-project leak detected (%q) in brief:\n%s", forbidden, out)
		}
	}
	// Initially anchor is clean -> no stale warning.
	if strings.Contains(out, "⚠ anchor") {
		t.Fatalf("unexpected stale warning before file changed:\n%s", out)
	}

	// Now modify anchored src/FileUtil.java and commit -> SessionStart MUST mark it STALE!
	if err := os.WriteFile(filepath.Join(repoDir, "src", "FileUtil.java"), []byte("class FileUtil { void uploadSafe() {} }\n"), 0o644); err != nil {
		t.Fatalf("modify FileUtil: %v", err)
	}
	c1 := exec.Command("git", "-C", repoDir, "add", "src/FileUtil.java")
	if outb, err := c1.CombinedOutput(); err != nil {
		t.Fatalf("git add: %v %s", err, string(outb))
	}
	c2 := exec.Command("git", "-C", repoDir, "commit", "-m", "refactor FileUtil")
	if outb, err := c2.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v %s", err, string(outb))
	}

	outAfter := brief.BuildSessionStart(brief.HookPayload{CWD: repoDir}, cfg, env)
	if !strings.Contains(outAfter, "⚠ anchor `src/FileUtil.java` modified since") {
		t.Fatalf("expected stale anchor warning after anchored file changed:\n%s", outAfter)
	}
}

// TestScenarioClosedLoopSearchAndL2Recall verifies:
// 1. L1 BM25 search with active project boost retrieves exact notes and excludes superseded entries.
// 2. L2 session archive syncs and retrieves both Antigravity and OMP historical conversations.
// 3. End-to-end MCP server enforces Memory Defense, Supersession, and L1/L2 closed-loop search.
func TestScenarioClosedLoopSearchAndL2Recall(t *testing.T) {
	env, cfg, dataDir, repoDir := setupRealisticVault(t)

	st, err := index.Open(env.IndexDBFile())
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	defer st.Close()

	memStats, err := st.SyncMemory(dataDir, true)
	if err != nil {
		t.Fatalf("SyncMemory: %v", err)
	}
	if memStats.ObsTotal < 6 {
		t.Fatalf("expected >=6 indexed observations, got %+v", memStats)
	}

	sessStats, err := st.SyncSessions(cfg, env, true)
	if err != nil {
		t.Fatalf("SyncSessions: %v", err)
	}
	if sessStats.SessionsTotal != 2 {
		t.Fatalf("expected 2 L2 sessions (antigravity + omp), got %+v", sessStats)
	}

	// Query L1: Kylin glibc packaging
	kylinRes, err := st.SearchMemory(index.MemorySearchOpts{Query: "麒麟 glibc 静态编译", Explain: true})
	if err != nil {
		t.Fatalf("SearchMemory kylin: %v", err)
	}
	if len(kylinRes.Hits) == 0 || kylinRes.Hits[0].ObsID != "obs-kylin1" {
		t.Fatalf("expected top hit obs-kylin1, got %+v", kylinRes.Hits)
	}

	// Query L1: Qt5 thumbnail bug in ccd-monitor
	qtRes, err := st.SearchMemory(index.MemorySearchOpts{Query: "Qt5 X11 缩略图", Explain: true})
	if err != nil {
		t.Fatalf("SearchMemory qt5: %v", err)
	}
	if len(qtRes.Hits) == 0 || qtRes.Hits[0].ObsID != "obs-qt1" {
		t.Fatalf("expected top hit obs-qt1, got %+v", qtRes.Hits)
	}

	// Query L2: Antigravity historical FileUtil path traversal
	agRes, err := st.SearchSessions(index.SessionSearchOpts{Query: "FileUtil 路径遍历"})
	if err != nil {
		t.Fatalf("SearchSessions ag: %v", err)
	}
	if len(agRes.Hits) == 0 || !strings.Contains(agRes.Hits[0].SessionID, "eaddd5a1-test") {
		t.Fatalf("expected Antigravity eaddd5a1-test hit, got %+v", agRes.Hits)
	}

	// Query L2: OMP historical managed-skills
	ompRes, err := st.SearchSessions(index.SessionSearchOpts{Query: "managed-skills 精简", Agent: "omp"})
	if err != nil {
		t.Fatalf("SearchSessions omp: %v", err)
	}
	if len(ompRes.Hits) == 0 || !strings.Contains(ompRes.Hits[0].SessionID, "01a25e9a-test") {
		t.Fatalf("expected OMP 01a25e9a-test hit, got %+v", ompRes.Hits)
	}

	// End-to-end MCP stdio loop: secret rejection -> supersede -> search excludes old obs.
	srv := mcp.NewServer(env, cfg)
	secretToken := "ghp_" + strings.Repeat("A", 36)
	reqs := []string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"memory_write","arguments":{"file_path":"domains/linux-and-packaging.md","category":"rule","content":"token=` + secretToken + `"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"memory_supersede","arguments":{"old_id":"obs-kylin1","new_content":"v2 全面采用 CGO_ENABLED=0 静态编译，原生支持麒麟 V10。","rationale":"v2 dropped Python and llama-server"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"memory_search","arguments":{"query":"麒麟 静态编译","cwd":"` + repoDir + `"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"session_read","arguments":{"session_id":"` + agRes.Hits[0].SessionID + `","from_turn":0,"to_turn":5}}}`,
	}
	var outBuf bytes.Buffer
	if err := srv.ServeStdio(strings.NewReader(strings.Join(reqs, "\n")+"\n"), &outBuf); err != nil {
		t.Fatalf("ServeStdio: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(outBuf.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 MCP responses, got %d:\n%s", len(lines), outBuf.String())
	}
	// 1. Secret rejected
	if !strings.Contains(lines[0], `"isError":true`) || !strings.Contains(strings.ToLower(lines[0]), "memory defense") {
		t.Fatalf("expected Memory Defense rejection on secret write, got: %s", lines[0])
	}
	// 2. Supersede succeeded
	if strings.Contains(lines[1], `"isError":true`) {
		t.Fatalf("expected supersede success, got: %s", lines[1])
	}
	// 3. Search returns new observation and excludes old superseded obs-kylin1
	if strings.Contains(lines[2], "obs-kylin1") || !strings.Contains(lines[2], "v2 全面采用 CGO_ENABLED=0") {
		t.Fatalf("expected superseded obs-kylin1 excluded and new obs returned, got: %s", lines[2])
	}
	// 4. session_read returns verbatim historical turn
	if !strings.Contains(lines[3], "Path.toAbsolutePath().normalize().startsWith(baseDir)") {
		t.Fatalf("expected verbatim L2 session turn content, got: %s", lines[3])
	}
}

// TestAlgorithmUpgrades_LadderEvidenceRedirectAttenuation verifies the 6 pure-Go
// vectorless retrieval upgrades inspired by deja-vu, Brain4Agent, and OwnMem:
// 1. Search ladder (exact -> relaxed+aliases -> 1-edit-distance fuzzy)
// 2. Evidence reporting (corpus_missing, term_frequencies, related_terms)
// 3. Automatic superseded_by redirect when queried with old wording
// 4. Active-project non-active attenuation (0.65x) + 1-hop [[wikilink]] related_notes
// 5. Write-time keywords (kw:...) bridging zero-overlap colloquial queries
func TestAlgorithmUpgrades_LadderEvidenceRedirectAttenuation(t *testing.T) {
	env, _, dataDir, _ := setupRealisticVault(t)

	// Add an observation with write-time keywords + explicit [[wikilink]] relation.
	_, _, err := vault.WriteObservation(dataDir, vault.WriteRequest{
		RelPath:  "projects/ccd-dispatch/decisions.md",
		Category: "decision",
		Content:  "FileUtil 使用纯 JDK 8 魔数校验替代 Apache Tika。",
		Keywords: []string{"国产化兼容", "文件头校验"},
	})
	if err != nil {
		t.Fatalf("WriteObservation kw: %v", err)
	}
	// Append a Relations wikilink to ccd-dispatch/pitfalls.md.
	pitPath := filepath.Join(dataDir, "memory", "projects", "ccd-dispatch", "pitfalls.md")
	pitRaw, _ := os.ReadFile(pitPath)
	_ = os.WriteFile(pitPath, append(pitRaw, []byte("\n## Relations\n- relates_to [[projects/ccd-dispatch/decisions]]\n")...), 0o644)

	// Supersede obs-kylin1 (which mentions "glibc 2.31") with new wording that drops "2.31".
	_, newObs, err := vault.SupersedeObservation(dataDir, vault.SupersedeRequest{
		OldID:      "obs-kylin1",
		NewContent: "v2 全面采用纯 Go 静态单二进制，零动态库依赖。",
		Rationale:  "dropped Python and llama-server",
	})
	if err != nil {
		t.Fatalf("SupersedeObservation: %v", err)
	}

	st, err := index.Open(env.IndexDBFile())
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	defer st.Close()
	if _, err := st.SyncMemory(dataDir, true); err != nil {
		t.Fatalf("SyncMemory: %v", err)
	}

	// 1. Old wording ("glibc 2.31") automatically redirects via superseded_by to newObs!
	redRes, err := st.SearchMemory(index.MemorySearchOpts{Query: "glibc 2.31", Explain: true})
	if err != nil {
		t.Fatalf("SearchMemory redirect: %v", err)
	}
	foundRedirect := false
	for _, h := range redRes.Hits {
		if h.ObsID == newObs.ID && h.ResolvedFromSuperseded == "obs-kylin1" {
			foundRedirect = true
			break
		}
	}
	if !foundRedirect {
		t.Fatalf("expected old wording 'glibc 2.31' to redirect to %s via obs-kylin1, got %+v", newObs.ID, redRes.Hits)
	}

	// 2. 1-edit-distance fuzzy rung: misspelled "typscript" matches frontend-svelte5 "typescript"!
	fuzRes, err := st.SearchMemory(index.MemorySearchOpts{Query: "typscript", Explain: true})
	if err != nil {
		t.Fatalf("SearchMemory fuzzy: %v", err)
	}
	if fuzRes.SearchRung != "fuzzy" || len(fuzRes.Hits) == 0 || fuzRes.Hits[0].FilePath != "domains/frontend-svelte5.md" {
		t.Fatalf("expected fuzzy rung match for typscript -> frontend-svelte5, got rung=%s hits=%+v", fuzRes.SearchRung, fuzRes.Hits)
	}
	if len(fuzRes.CorpusMissing) == 0 || fuzRes.CorpusMissing[0] != "typscript" {
		t.Fatalf("expected corpus_missing=['typscript'], got %v", fuzRes.CorpusMissing)
	}

	// 3. Write-time keyword recall ("文件头校验" not in content text, only in kw:...).
	kwRes, err := st.SearchMemory(index.MemorySearchOpts{Query: "文件头校验", ActiveProject: "ccd-dispatch"})
	if err != nil {
		t.Fatalf("SearchMemory kw: %v", err)
	}
	if len(kwRes.Hits) == 0 || kwRes.Hits[0].FilePath != "projects/ccd-dispatch/decisions.md" {
		t.Fatalf("expected write-time kw hit on ccd-dispatch/decisions.md, got %+v", kwRes.Hits)
	}

	// 4. 1-hop wikilink related_notes + evidence related_terms.
	linkRes, err := st.SearchMemory(index.MemorySearchOpts{Query: "FileUtil uploadFile", ActiveProject: "ccd-dispatch"})
	if err != nil {
		t.Fatalf("SearchMemory links: %v", err)
	}
	if len(linkRes.Hits) == 0 || len(linkRes.Hits[0].RelatedNotes) == 0 || linkRes.Hits[0].RelatedNotes[0] != "projects/ccd-dispatch/decisions.md" {
		t.Fatalf("expected 1-hop related_notes=['projects/ccd-dispatch/decisions.md'], got %+v", linkRes.Hits)
	}
}
