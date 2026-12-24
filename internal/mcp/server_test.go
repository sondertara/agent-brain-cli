package mcp

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/sondertara/agent-brain-cli/internal/config"
	"github.com/sondertara/agent-brain-cli/internal/vault"
)

func TestMCPStdioFiveToolsEndToEnd(t *testing.T) {
	tmp := t.TempDir()
	env := config.ForRoot(tmp)
	cfg := config.DefaultConfig()
	dataDir := cfg.Storage.ResolvedDataDir(env)
	if err := vault.EnsureVault(dataDir, false); err != nil {
		t.Fatal(err)
	}

	srv := NewServer(env, cfg)

	// 1. Initialize + tools/list + memory_write + memory_search + secret block + harvest_candidates + session_sql (ok & rejected)
	reqs := []map[string]any{
		{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": "2024-11-05"}},
		{"jsonrpc": "2.0", "method": "notifications/initialized"},
		{"jsonrpc": "2.0", "id": 2, "method": "tools/list"},
		{
			"jsonrpc": "2.0", "id": 3, "method": "tools/call",
			"params": map[string]any{
				"name": "memory_write",
				"arguments": map[string]any{
					"file_path": "domains/go.md",
					"category":  "stack",
					"content":   "Go static builds use CGO_ENABLED=0 with modernc sqlite",
					"title":     "Go Preferences",
					"tags":      []string{"go", "sqlite"},
				},
			},
		},
		{
			"jsonrpc": "2.0", "id": 4, "method": "tools/call",
			"params": map[string]any{
				"name":      "memory_search",
				"arguments": map[string]any{"query": "modernc sqlite static", "explain": true},
			},
		},
		{
			"jsonrpc": "2.0", "id": 5, "method": "tools/call",
			"params": map[string]any{
				"name": "memory_write",
				"arguments": map[string]any{
					"file_path": "domains/go.md",
					"category":  "pitfall",
					"content":   "Leaked ghp_1234567890abcdefghij1234567890",
				},
			},
		},
		{
			"jsonrpc": "2.0", "id": 6, "method": "tools/call",
			"params": map[string]any{
				"name":      "harvest_candidates",
				"arguments": map[string]any{"days": 14, "mark_reviewed": true},
			},
		},
		{
			"jsonrpc": "2.0", "id": 7, "method": "tools/call",
			"params": map[string]any{
				"name":      "session_sql",
				"arguments": map[string]any{"query": "SELECT file_path, category FROM memory_obs WHERE status = 'active' LIMIT 5"},
			},
		},
		{
			"jsonrpc": "2.0", "id": 8, "method": "tools/call",
			"params": map[string]any{
				"name":      "session_sql",
				"arguments": map[string]any{"query": "DELETE FROM memory_obs"},
			},
		},
	}

	var inBuf bytes.Buffer
	for _, r := range reqs {
		b, _ := json.Marshal(r)
		inBuf.Write(b)
		inBuf.WriteByte('\n')
	}
	var outBuf bytes.Buffer
	if err := srv.ServeStdio(&inBuf, &outBuf); err != nil {
		t.Fatalf("ServeStdio: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(outBuf.String()), "\n")
	if len(lines) != 8 { // notification produces no response
		t.Fatalf("expected 8 JSON-RPC responses, got %d:\n%s", len(lines), outBuf.String())
	}

	// Verify exactly 7 tools
	var listResp struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Result.Tools) != 7 {
		t.Fatalf("expected exactly 7 MCP tools, got %d: %+v", len(listResp.Result.Tools), listResp.Result.Tools)
	}

	// Verify memory_search found the written note
	if !strings.Contains(lines[3], "modernc sqlite") {
		t.Fatalf("expected memory_search to return written observation, got: %s", lines[3])
	}

	// Verify Memory Defense blocked secret write with isError=true
	if !strings.Contains(lines[4], `"isError":true`) || !strings.Contains(lines[4], "github_token") {
		t.Fatalf("expected Memory Defense isError on secret write, got: %s", lines[4])
	}

	// Verify harvest_candidates returned report and set watermark
	if strings.Contains(lines[5], `"isError":true`) || !strings.Contains(lines[5], "last_harvest_at") || !strings.Contains(lines[5], "skill_hygiene") {
		t.Fatalf("expected valid harvest_candidates response with watermark, got: %s", lines[5])
	}

	// Verify session_sql read-only query succeeded and mutating SQL was rejected
	if strings.Contains(lines[6], `"isError":true`) || !strings.Contains(lines[6], "domains/go.md") {
		t.Fatalf("expected valid session_sql result containing domains/go.md, got: %s", lines[6])
	}
	if !strings.Contains(lines[7], `"isError":true`) {
		t.Fatalf("expected session_sql to reject DELETE statement, got: %s", lines[7])
	}
}
