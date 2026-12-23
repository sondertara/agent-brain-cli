package vault

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteSupersedeAndGitStaleness(t *testing.T) {
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "vault")
	if err := EnsureVault(dataDir, false); err != nil {
		t.Fatalf("EnsureVault: %v", err)
	}

	// Secret write must be rejected by Memory Defense
	if _, _, err := WriteObservation(dataDir, WriteRequest{
		RelPath:  "domains/go.md",
		Category: "pitfall",
		Content:  "Hardcoded key ghp_1234567890abcdefghij1234567890",
	}); err == nil {
		t.Fatal("expected Memory Defense to block secret")
	}

	// Setup a tiny git repo to test anchor staleness
	repo := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		b, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(b))
		}
		return strings.TrimSpace(string(b))
	}
	runGit("init")
	if err := os.WriteFile(filepath.Join(repo, "server.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "init")
	sha1 := runGit("rev-parse", "--short", "HEAD")

	// Write anchored observation + dedup check
	obs1, created, err := WriteObservation(dataDir, WriteRequest{
		RelPath:  "projects/demo/pitfalls.md",
		Category: "pitfall",
		Content:  "server.go uses legacy port 8080",
		Title:    "Demo Pitfalls",
		Tags:     []string{"demo", "server"},
		Anchor:   "server.go@" + sha1,
		RestsOn:  "legacy nginx proxy",
	})
	if err != nil || !created {
		t.Fatalf("WriteObservation failed: created=%v err=%v", created, err)
	}
	obsDup, created2, err := WriteObservation(dataDir, WriteRequest{
		RelPath:  "projects/demo/pitfalls.md",
		Category: "pitfall",
		Content:  "server.go uses legacy port 8080",
	})
	if err != nil || created2 || obsDup.ID != obs1.ID {
		t.Fatalf("expected deduplication, got created=%v id=%s vs %s err=%v", created2, obsDup.ID, obs1.ID, err)
	}

	// Before modifying server.go, anchor is fresh
	notes, _ := LoadAllNotes(dataDir)
	var demoNote Note
	for _, n := range notes {
		if n.RelPath == "projects/demo/pitfalls.md" {
			demoNote = n
		}
	}
	if stale := CheckGitAnchors(repo, demoNote.Observations); len(stale) != 0 {
		t.Fatalf("expected fresh anchor, got stale=%v", stale)
	}

	// Modify server.go and commit -> anchor becomes stale
	if err := os.WriteFile(filepath.Join(repo, "server.go"), []byte("package main\n// updated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "server.go")
	runGit("commit", "-m", "change port")
	sha2 := runGit("rev-parse", "--short", "HEAD")

	stale := CheckGitAnchors(repo, demoNote.Observations)
	if _, ok := stale[obs1.ID]; !ok {
		t.Fatalf("expected stale anchor for %s after server.go changed", obs1.ID)
	}

	// Supersede obs1 -> preserves lineage & rationale, inherits rests_on
	oldUp, newObs, err := SupersedeObservation(dataDir, SupersedeRequest{
		OldID:      obs1.ID,
		NewContent: "server.go moved to port 38080",
		Rationale:  "avoid 8080 conflict",
		Anchor:     "server.go@" + sha2,
	})
	if err != nil {
		t.Fatalf("SupersedeObservation: %v", err)
	}
	if oldUp.Status != "superseded" || oldUp.SupersededBy != newObs.ID {
		t.Fatalf("unexpected oldUp: %+v", oldUp)
	}
	if newObs.RestsOn != "legacy nginx proxy" {
		t.Fatalf("expected inherited rests_on, got %q", newObs.RestsOn)
	}
	// Reload and confirm 1 superseded + 1 active
	notes2, _ := LoadAllNotes(dataDir)
	var active, superseded int
	for _, n := range notes2 {
		if n.RelPath == "projects/demo/pitfalls.md" {
			for _, o := range n.Observations {
				if o.Status == "active" {
					active++
				} else {
					superseded++
				}
			}
		}
	}
	if active != 1 || superseded != 1 {
		t.Fatalf("expected 1 active and 1 superseded, got active=%d superseded=%d", active, superseded)
	}
}
