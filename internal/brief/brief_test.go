package brief

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sondertara/agent-brain-cli/internal/config"
	"github.com/sondertara/agent-brain-cli/internal/project"
	"github.com/sondertara/agent-brain-cli/internal/vault"
)

func TestSessionStartL0AndL1Isolation(t *testing.T) {
	tmp := t.TempDir()
	env := config.ForRoot(tmp)
	cfg := config.DefaultConfig()
	dataDir := cfg.Storage.ResolvedDataDir(env)
	if err := vault.EnsureVault(dataDir, false); err != nil {
		t.Fatal(err)
	}

	// Seed domains & playbooks
	if err := os.WriteFile(filepath.Join(dataDir, "memory", "domains", "go.md"), []byte(
		"---\ntitle: Go Preferences\ntype: domain\ntags: [go, static-build]\nmatch_files: [go.mod]\n---\n## Observations\n- [stack] Prefer CGO_ENABLED=0\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "memory", "playbooks", "kylin.md"), []byte(
		"---\ntitle: Kylin Offline Guide\ntype: playbook\ntags: [glibc, kylin]\n---\n## Observations\n- [runbook] Verify objdump -T\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}

	// Seed two projects
	wsA := filepath.Join(tmp, "ws", "alpha")
	wsB := filepath.Join(tmp, "ws", "beta")
	_ = os.MkdirAll(wsA, 0o755)
	_ = os.MkdirAll(wsB, 0o755)
	_ = os.WriteFile(filepath.Join(wsA, "go.mod"), []byte("module alpha\n"), 0o644)
	if _, _, err := project.Init(cfg, wsA, "", env, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := project.Init(cfg, wsB, "", env, false); err != nil {
		t.Fatal(err)
	}
	oldObs, _, _ := vault.WriteObservation(dataDir, vault.WriteRequest{
		RelPath:  "projects/alpha/pitfalls.md",
		Category: "pitfall",
		Content:  "Old alpha pitfall that was fixed",
	})
	_, _, _ = vault.SupersedeObservation(dataDir, vault.SupersedeRequest{
		OldID:      oldObs.ID,
		NewContent: "Current alpha pitfall active",
		Rationale:  "fixed in v2",
	})
	_, _, _ = vault.WriteObservation(dataDir, vault.WriteRequest{
		RelPath:  "projects/beta/pitfalls.md",
		Category: "pitfall",
		Content:  "Secret beta pitfall must not leak into alpha L0",
	})

	// Inside alpha: L0 has core + domains/go.md + alpha active pitfalls (NOT superseded, NOT beta content)
	out := BuildSessionStart(HookPayload{CWD: wsA}, cfg, env)
	if !strings.Contains(out, "Prefer CGO_ENABLED=0") {
		t.Fatalf("expected matched domain go.md in L0:\n%s", out)
	}
	if !strings.Contains(out, "Current alpha pitfall active") {
		t.Fatalf("expected active alpha pitfall in L0:\n%s", out)
	}
	if strings.Contains(out, "Old alpha pitfall that was fixed") {
		t.Fatalf("superseded pitfall leaked into L0:\n%s", out)
	}
	if strings.Contains(out, "Secret beta pitfall") {
		t.Fatalf("beta pitfall leaked into alpha L0:\n%s", out)
	}
	// L1 index must show unloaded playbook & other project slug, but NOT duplicate already-loaded go.md
	if !strings.Contains(out, "`playbooks/kylin.md`: Kylin Offline Guide [glibc, kylin]") {
		t.Fatalf("expected L1 playbook scent in output:\n%s", out)
	}
	if strings.Contains(out, "- `domains/go.md`:") {
		t.Fatalf("already-loaded domain should not duplicate in L1 index:\n%s", out)
	}
	if !strings.Contains(out, "- `projects/*`: beta") {
		t.Fatalf("expected beta slug in L1 projects index:\n%s", out)
	}

	// Harness JSON formatting
	for _, h := range []string{"antigravity", "claude", "cursor"} {
		formatted, err := FormatOutput(h, out)
		if err != nil || !strings.Contains(formatted, "l0-l1-static") {
			t.Fatalf("FormatOutput(%s) failed: err=%v out=%s", h, err, formatted)
		}
	}
}
