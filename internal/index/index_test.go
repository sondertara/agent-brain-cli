package index

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sondertara/agent-brain-cli/internal/config"
	"github.com/sondertara/agent-brain-cli/internal/vault"
)

func TestMemoryAndL2SessionSearch(t *testing.T) {
	tmp := t.TempDir()
	env := config.ForRoot(tmp)
	cfg := config.DefaultConfig()
	dataDir := cfg.Storage.ResolvedDataDir(env)
	if err := vault.EnsureVault(dataDir, false); err != nil {
		t.Fatal(err)
	}

	obs1, _, err := vault.WriteObservation(dataDir, vault.WriteRequest{
		RelPath:  "playbooks/linux-packaging.md",
		Category: "glibc",
		Content:  "银河麒麟 V10 离线打包锁定 manylinux_2_28 且禁用 AVX-512 指令",
		Title:    "Linux Portable Packaging",
		Tags:     []string{"glibc", "kylin", "offline"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = vault.WriteObservation(dataDir, vault.WriteRequest{
		RelPath:  "projects/ccd-dispatch/pitfalls.md",
		Category: "pitfall",
		Content:  "SchemaMigrationService 仅执行版本严格大于库内最大成功版本的 V*.sql",
		Title:    "ccd-dispatch Pitfalls",
	})
	if err != nil {
		t.Fatal(err)
	}

	st, err := Open(env.IndexDBFile())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	mStats, err := st.SyncMemory(dataDir, false)
	if err != nil {
		t.Fatal(err)
	}
	if mStats.ObsTotal < 2 {
		t.Fatalf("expected >=2 active obs, got %+v", mStats)
	}

	// Chinese + code hybrid FTS5 search
	res, err := st.SearchMemory(MemorySearchOpts{Query: "麒麟 离线打包 glibc", Explain: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Hits) == 0 || res.Hits[0].ObsID != obs1.ID {
		t.Fatalf("expected obs1 top hit, got %+v", res.Hits)
	}
	if len(res.Hits[0].MatchedTerms) == 0 {
		t.Fatalf("expected explain matched terms, got %+v", res.Hits[0])
	}

	// camelCase split search
	res2, err := st.SearchMemory(MemorySearchOpts{Query: "migration service", ActiveProject: "ccd-dispatch"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res2.Hits) == 0 || !strings.Contains(res2.Hits[0].Content, "SchemaMigrationService") {
		t.Fatalf("expected camelCase match for SchemaMigrationService, got %+v", res2.Hits)
	}

	// Superseded observation excluded by default
	_, newObs, err := vault.SupersedeObservation(dataDir, vault.SupersedeRequest{
		OldID:      obs1.ID,
		NewContent: "银河麒麟 V10 改用 Go 静态二进制，无需 Python manylinux wheel",
		Rationale:  "migrated to Go v2",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SyncMemory(dataDir, false); err != nil {
		t.Fatal(err)
	}
	res3, _ := st.SearchMemory(MemorySearchOpts{Query: "银河麒麟 V10"})
	for _, h := range res3.Hits {
		if h.ObsID == obs1.ID {
			t.Fatalf("superseded obs %s should be hidden by default", obs1.ID)
		}
	}
	if len(res3.Hits) == 0 || res3.Hits[0].ObsID != newObs.ID {
		t.Fatalf("expected new active obs %s, got %+v", newObs.ID, res3.Hits)
	}

	// L2 Session Archive indexing: seed Antigravity + OMP session files with an inline secret
	agyPath := filepath.Join(env.Home, ".gemini", "antigravity", "brain", "eaddd5a1-test", ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(agyPath), 0o755); err != nil {
		t.Fatal(err)
	}
	agyLines := []map[string]any{
		{"step_index": 0, "type": "USER_INPUT", "created_at": "2026-12-23T02:09:06Z", "content": "<USER_REQUEST>\nJava FileUtil Paths.get normalize 路径遍历安全漏洞怎么修\n</USER_REQUEST>"},
		{"step_index": 1, "type": "SYSTEM_MESSAGE", "created_at": "2026-12-23T02:09:06Z", "content": "[agy-fast] Workspace: /tmp/ws/ccd-dispatch"},
		{"step_index": 2, "type": "PLANNER_RESPONSE", "created_at": "2026-12-23T02:09:07Z", "content": "使用 toRealPath 校验符号链接逃逸，勿用 token ghp_1234567890abcdefghij1234567890"},
	}
	var agyBuf strings.Builder
	for _, r := range agyLines {
		b, _ := json.Marshal(r)
		agyBuf.Write(b)
		agyBuf.WriteByte('\n')
	}
	if err := os.WriteFile(agyPath, []byte(agyBuf.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	ompPath := filepath.Join(env.Home, ".omp", "agent", "sessions", "-shells", "2026-12-10_01a25e9a-test.jsonl")
	if err := os.MkdirAll(filepath.Dir(ompPath), 0o755); err != nil {
		t.Fatal(err)
	}
	ompRaw := strings.Join([]string{
		`{"type":"title","title":"Clean up omp managed-skills"}`,
		`{"type":"session","id":"01a25e9a-test","cwd":"/home/user/shells","timestamp":"2026-12-10T06:18:14Z"}`,
		`{"type":"message","timestamp":"2026-12-10T06:21:21Z","message":{"role":"user","content":[{"type":"text","text":"omp是不是有太多的managed-skills需要清理"}]}}`,
		`{"type":"message","timestamp":"2026-12-10T06:25:16Z","message":{"role":"assistant","content":[{"type":"text","text":"managed-skills 已于 2026-12-08 归档停用"}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(ompPath, []byte(ompRaw), 0o644); err != nil {
		t.Fatal(err)
	}

	sStats, err := st.SyncSessions(cfg, env, false)
	if err != nil {
		t.Fatal(err)
	}
	if sStats.SessionsTotal != 2 || sStats.TurnsTotal != 4 {
		t.Fatalf("unexpected session sync stats: %+v", sStats)
	}

	// Incremental re-sync must skip unchanged files
	sStats2, err := st.SyncSessions(cfg, env, false)
	if err != nil || sStats2.SourcesUpdated != 0 {
		t.Fatalf("expected 0 updated sources on incremental resync, got %+v err=%v", sStats2, err)
	}

	// Search L2 sessions and verify Memory Defense redacted secret in stored turn
	sRes, err := st.SearchSessions(SessionSearchOpts{Query: "路径遍历 toRealPath"})
	if err != nil || len(sRes.Hits) == 0 {
		t.Fatalf("expected L2 hit for 路径遍历, got %+v err=%v", sRes, err)
	}
	readRes, err := st.ReadSession("eaddd5a1-test", 0, 5, 16000)
	if err != nil || len(readRes.Turns) != 2 {
		t.Fatalf("ReadSession failed: %+v err=%v", readRes, err)
	}
	if strings.Contains(readRes.Turns[1].Content, "ghp_1234567890") || !strings.Contains(readRes.Turns[1].Content, "[REDACTED:github_token]") {
		t.Fatalf("expected secret redacted in L2 turn, got %q", readRes.Turns[1].Content)
	}

	// Search OMP session
	ompRes, err := st.SearchSessions(SessionSearchOpts{Query: "managed-skills 归档", Agent: "omp"})
	if err != nil || len(ompRes.Hits) == 0 {
		t.Fatalf("expected OMP session hit, got %+v err=%v", ompRes, err)
	}
}
