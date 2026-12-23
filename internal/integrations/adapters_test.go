package integrations

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sondertara/agent-brain-cli/internal/config"
	"github.com/sondertara/agent-brain-cli/internal/vault"
)

func TestSyncMigratesLegacyV1AndVerifiesCleanly(t *testing.T) {
	tmp := t.TempDir()
	env := config.ForRoot(tmp)
	cfg := config.DefaultConfig()
	dataDir := cfg.Storage.ResolvedDataDir(env)
	if err := vault.EnsureVault(dataDir, false); err != nil {
		t.Fatal(err)
	}
	if _, err := vault.SyncBuiltinSkills(env, false); err != nil {
		t.Fatal(err)
	}

	// Create mock agent-brain CLI binary
	_ = os.MkdirAll(env.BinDir, 0o755)
	_ = os.WriteFile(env.CLIBin, []byte("#!/bin/sh\nexit 0\n"), 0o755)

	// Seed Antigravity with legacy v1 basic-memory MCP + PreInvocation hook + sibling hook
	_ = config.WriteJSONAtomic(filepath.Join(env.Home, ".gemini", "config", "mcp_config.json"), map[string]any{
		"mcpServers": map[string]any{
			"basic-memory": map[string]any{"command": "/old/basic-memory", "args": []string{"mcp"}},
			"sibling":      map[string]any{"command": "other-mcp"},
		},
	}, 0o600)
	_ = config.WriteJSONAtomic(filepath.Join(env.Home, ".gemini", "config", "hooks.json"), map[string]any{
		"user-hook": map[string]any{"enabled": true},
		"agent-brain-memory": map[string]any{
			"enabled":       true,
			"SessionStart":  []any{map[string]any{"type": "command", "command": "/old hook session-start --harness antigravity"}},
			"PreInvocation": []any{map[string]any{"type": "command", "command": "/old hook prompt-submit --harness antigravity"}},
		},
	}, 0o600)

	// Seed Claude with legacy UserPromptSubmit + sibling SessionStart
	_ = os.MkdirAll(filepath.Join(env.Home, ".claude"), 0o755)
	_ = config.WriteJSONAtomic(filepath.Join(env.Home, ".claude.json"), map[string]any{
		"mcpServers": map[string]any{"basic-memory": map[string]any{"command": "/old/basic-memory"}},
	}, 0o600)
	_ = config.WriteJSONAtomic(filepath.Join(env.Home, ".claude", "settings.json"), map[string]any{
		"hooks": map[string]any{
			"SessionStart":     []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "echo keep-me"}}}},
			"UserPromptSubmit": []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": `"/old" hook prompt-submit --harness claude`}}}},
		},
	}, 0o600)

	// Seed OMP
	_ = os.MkdirAll(filepath.Join(env.Home, ".omp", "agent"), 0o755)
	_ = config.WriteJSONAtomic(filepath.Join(env.Home, ".omp", "agent", "mcp.json"), map[string]any{
		"mcpServers": map[string]any{"basic-memory": map[string]any{"command": "/old/basic-memory"}},
	}, 0o600)

	// Seed OpenCode v2 JSONC with comments + legacy basic-memory
	ocCfg := filepath.Join(env.ConfigHome, "opencode", "opencode.jsonc")
	_ = os.MkdirAll(filepath.Dir(ocCfg), 0o755)
	_ = os.WriteFile(ocCfg, []byte("{\n  // comment\n  \"$schema\": \"https://opencode.ai/config.json\",\n  \"providers\": {\"p\": {}},\n  \"mcp\": {\"servers\": {\"basic-memory\": {\"type\": \"local\"}, \"keep\": {\"type\": \"remote\", \"url\": \"https://x.test\"}}},\n}\n"), 0o644)

	// Seed custom vault skill
	customSkill := filepath.Join(dataDir, "skills", "my-custom", "SKILL.md")
	_ = os.MkdirAll(filepath.Dir(customSkill), 0o755)
	_ = os.WriteFile(customSkill, []byte("---\nname: my-custom\ndescription: custom\n---\n"), 0o644)

	// Sync all
	state, err := SyncAll(cfg, env, "", false)
	if err != nil {
		t.Fatalf("SyncAll: %v", err)
	}
	agents := toStringSlice(state["agents"])
	if len(agents) != 4 {
		t.Fatalf("expected 4 detected agents, got %v", agents)
	}

	// Verify ALL checks pass
	checks := VerifyAll(cfg, env)
	for _, c := range checks {
		if c.Status == "fail" {
			t.Fatalf("verify failed: %s", c.String())
		}
	}

	// Confirm legacy basic-memory removed and sibling preserved in Antigravity & OpenCode
	agyMCP, _ := config.ReadJSONMap(filepath.Join(env.Home, ".gemini", "config", "mcp_config.json"))
	agyServers := agyMCP["mcpServers"].(map[string]any)
	if _, hasOld := agyServers["basic-memory"]; hasOld {
		t.Fatal("legacy basic-memory should be removed from Antigravity mcp_config.json")
	}
	if _, hasSib := agyServers["sibling"]; !hasSib {
		t.Fatal("sibling MCP should be preserved")
	}
	agyHooks, _ := config.ReadJSONMap(filepath.Join(env.Home, ".gemini", "config", "hooks.json"))
	if _, hasUser := agyHooks["user-hook"]; !hasUser {
		t.Fatal("user-hook should be preserved")
	}
	if _, hasPI := agyHooks["agent-brain-memory"].(map[string]any)["PreInvocation"]; hasPI {
		t.Fatal("PreInvocation should be removed in v2")
	}

	// Confirm Claude UserPromptSubmit cleaned and sibling SessionStart preserved
	claudeSet, _ := config.ReadJSONMap(filepath.Join(env.Home, ".claude", "settings.json"))
	cHooks := claudeSet["hooks"].(map[string]any)
	if _, hasUPS := cHooks["UserPromptSubmit"]; hasUPS {
		t.Fatal("legacy UserPromptSubmit should be removed")
	}
	if len(cHooks["SessionStart"].([]any)) != 2 {
		t.Fatalf("expected sibling + agent-brain SessionStart, got %v", cHooks["SessionStart"])
	}

	// Confirm OpenCode v2 plugin has NO prompt-submit
	ocPlug, _ := os.ReadFile(filepath.Join(env.ConfigHome, "opencode", "plugins", "agent-brain.js"))
	if strings.Contains(string(ocPlug), "prompt-submit") {
		t.Fatal("OpenCode v2 plugin must not call prompt-submit")
	}

	// Uninstall with materialize policy
	if _, err := UninstallAll(cfg, env, "materialize", true, false); err != nil {
		t.Fatalf("UninstallAll: %v", err)
	}
	// Builtin unlinked, custom materialized
	if _, err := os.Lstat(filepath.Join(env.Home, ".agents", "skills", "brain-protocol")); err == nil {
		t.Fatal("builtin skill symlink should be removed on uninstall")
	}
	matInfo, err := os.Lstat(filepath.Join(env.Home, ".agents", "skills", "my-custom"))
	if err != nil || !matInfo.IsDir() || matInfo.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("custom skill should be materialized as real dir, got err=%v mode=%v", err, matInfo)
	}
}
