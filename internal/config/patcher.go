package config

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	MDBegin   = "<!-- >>> agent-brain >>> -->"
	MDEnd     = "<!-- <<< agent-brain <<< -->"
	TOMLBegin = "# >>> agent-brain >>>"
	TOMLEnd   = "# <<< agent-brain <<<"
	SHBegin   = "# >>> agent-brain >>>"
	SHEnd     = "# <<< agent-brain <<<"
)

// FilePatcher provides safe atomic file mutations with single-shot backups.
type FilePatcher struct {
	Env    *RuntimeEnv
	DryRun bool
}

func (p *FilePatcher) BackupOnce(target string) error {
	if p.DryRun {
		return nil
	}
	st, err := os.Stat(target)
	if err != nil || st.IsDir() {
		return nil
	}
	sum := sha1.Sum([]byte(target))
	name := filepath.Base(target) + "." + hex.EncodeToString(sum[:4]) + ".orig"
	dst := filepath.Join(p.Env.BackupDir(), name)
	if _, err := os.Stat(dst); err == nil {
		return nil
	}
	b, err := os.ReadFile(target)
	if err != nil {
		return err
	}
	return WriteFileAtomic(dst, b, 0o600)
}

func (p *FilePatcher) WriteText(path, content string, perm os.FileMode, backup bool) error {
	if p.DryRun {
		return nil
	}
	if backup {
		_ = p.BackupOnce(path)
	}
	return WriteFileAtomic(path, []byte(content), perm)
}

func (p *FilePatcher) WriteJSON(path string, v any, backup bool) error {
	if p.DryRun {
		return nil
	}
	if backup {
		_ = p.BackupOnce(path)
	}
	return WriteJSONAtomic(path, v, 0o600)
}

func (p *FilePatcher) Unlink(path string) error {
	if p.DryRun {
		return nil
	}
	err := os.Remove(path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// UpsertMarkedBlock inserts or replaces a marker-delimited block inside path.
// Returns true if the file content changed.
func (p *FilePatcher) UpsertMarkedBlock(path, begin, end, body string) (bool, error) {
	var existing string
	if b, err := os.ReadFile(path); err == nil {
		existing = string(b)
	} else if !os.IsNotExist(err) {
		return false, err
	}
	block := begin + "\n" + strings.TrimSpace(body) + "\n" + end
	var updated string
	startIdx := strings.Index(existing, begin)
	endIdx := strings.Index(existing, end)
	if startIdx >= 0 && endIdx > startIdx {
		after := endIdx + len(end)
		updated = existing[:startIdx] + block + existing[after:]
	} else if strings.TrimSpace(existing) == "" {
		updated = block + "\n"
	} else {
		updated = strings.TrimRight(existing, "\n") + "\n\n" + block + "\n"
	}
	if updated == existing {
		return false, nil
	}
	if err := p.WriteText(path, updated, 0o644, true); err != nil {
		return false, err
	}
	return true, nil
}

// RemoveMarkedBlock removes a marker-delimited block. Returns true if changed.
func (p *FilePatcher) RemoveMarkedBlock(path, begin, end string, removeIfEmpty bool) (bool, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	existing := string(b)
	startIdx := strings.Index(existing, begin)
	endIdx := strings.Index(existing, end)
	if startIdx < 0 || endIdx <= startIdx {
		return false, nil
	}
	before := strings.TrimRight(existing[:startIdx], "\r\n")
	after := strings.TrimLeft(existing[endIdx+len(end):], "\r\n")
	var updated string
	switch {
	case before != "" && after != "":
		updated = before + "\n\n" + after
	case before != "":
		updated = before + "\n"
	case after != "":
		updated = after
	default:
		updated = ""
	}
	if strings.TrimSpace(updated) == "" && removeIfEmpty {
		if err := p.Unlink(path); err != nil {
			return false, err
		}
		return true, nil
	}
	if updated == existing {
		return false, nil
	}
	if err := p.WriteText(path, updated, 0o644, false); err != nil {
		return false, err
	}
	return true, nil
}

// CheckResult is a structured diagnostic entry returned by doctor / verify checks.
type CheckResult struct {
	Status  string `json:"status"` // "ok" | "warn" | "fail"
	Section string `json:"section"`
	Message string `json:"message"`
}

func (c CheckResult) String() string {
	return fmt.Sprintf("[%s] %s: %s", c.Status, c.Section, c.Message)
}
