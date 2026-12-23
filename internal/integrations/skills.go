package integrations

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/sondertara/agent-brain-cli/internal/config"
)

const VerifySection = "Multi-Agent MCP, Hooks, Rules & Skills"

// SkillManager synchronizes builtin meta-skills and user-authored vault skills across agent dirs.
type SkillManager struct {
	Env    *config.RuntimeEnv
	DryRun bool
}

func (m SkillManager) syncSource(srcDir, targetDir string) []string {
	var linked []string
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return linked
	}
	if !m.DryRun {
		_ = os.MkdirAll(targetDir, 0o755)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		skillDir := filepath.Join(srcDir, ent.Name())
		if st, err := os.Stat(filepath.Join(skillDir, "SKILL.md")); err != nil || st.IsDir() {
			continue
		}
		dst := filepath.Join(targetDir, ent.Name())
		if info, err := os.Lstat(dst); err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				resolved, _ := filepath.EvalSymlinks(dst)
				srcRes, _ := filepath.EvalSymlinks(skillDir)
				if resolved == srcRes && resolved != "" {
					linked = append(linked, dst)
					continue
				}
				if !m.DryRun {
					_ = os.Remove(dst)
					_ = os.Symlink(skillDir, dst)
				}
				fmt.Printf("  [skill] repointed %s -> %s\n", dst, skillDir)
				linked = append(linked, dst)
				continue
			}
			fmt.Printf("  [warn] skip existing non-symlink %s\n", dst)
			continue
		}
		if !m.DryRun {
			_ = os.Symlink(skillDir, dst)
		}
		fmt.Printf("  [skill] linked %s -> %s\n", dst, skillDir)
		linked = append(linked, dst)
	}
	return linked
}

func (m SkillManager) pruneStale(prev []string, current map[string]bool) {
	for _, p := range prev {
		if current[p] {
			continue
		}
		if info, err := os.Lstat(p); err == nil && info.Mode()&os.ModeSymlink != 0 {
			if !m.DryRun {
				_ = os.Remove(p)
			}
			fmt.Printf("  [skill] pruned stale symlink %s\n", p)
		}
	}
}

func (m SkillManager) Sync(targetDirs []string, userSkillsDir string, prevBuiltin, prevUser []string) (builtinLinks, userLinks []string) {
	builtinDir := m.Env.BuiltinSkillsDir()
	bSet := make(map[string]bool)
	uSet := make(map[string]bool)
	for _, t := range targetDirs {
		for _, p := range m.syncSource(builtinDir, t) {
			bSet[p] = true
		}
		for _, p := range m.syncSource(userSkillsDir, t) {
			uSet[p] = true
		}
	}
	m.pruneStale(prevBuiltin, bSet)
	m.pruneStale(prevUser, uSet)
	for p := range bSet {
		builtinLinks = append(builtinLinks, p)
	}
	for p := range uSet {
		userLinks = append(userLinks, p)
	}
	sort.Strings(builtinLinks)
	sort.Strings(userLinks)
	return builtinLinks, userLinks
}

func (m SkillManager) Uninstall(allDirs []string, userSkillsDir string, trackedBuiltin, trackedUser []string, policy string) {
	builtinRoot, _ := filepath.EvalSymlinks(m.Env.BuiltinSkillsDir())
	if builtinRoot == "" {
		builtinRoot = m.Env.BuiltinSkillsDir()
	}
	userRoot, _ := filepath.EvalSymlinks(userSkillsDir)
	if userRoot == "" {
		userRoot = userSkillsDir
	}
	tb := make(map[string]bool, len(trackedBuiltin))
	for _, s := range trackedBuiltin {
		tb[s] = true
	}
	tu := make(map[string]bool, len(trackedUser))
	for _, s := range trackedUser {
		tu[s] = true
	}

	for _, dir := range allDirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			entry := filepath.Join(dir, ent.Name())
			info, err := os.Lstat(entry)
			if err != nil || info.Mode()&os.ModeSymlink == 0 {
				continue
			}
			rawTarget, _ := os.Readlink(entry)
			resolved, err := filepath.EvalSymlinks(entry)
			if err != nil {
				resolved = rawTarget
			}
			isBuiltin := tb[entry] || strings.HasPrefix(resolved, builtinRoot) || strings.HasPrefix(rawTarget, builtinRoot)
			if isBuiltin {
				if !m.DryRun {
					_ = os.Remove(entry)
				}
				fmt.Printf("  [skill] unlinked builtin %s\n", entry)
				continue
			}
			isUser := tu[entry] || strings.HasPrefix(resolved, userRoot) || strings.HasPrefix(rawTarget, userRoot)
			if isUser {
				if policy == "materialize" {
					if st, err := os.Stat(filepath.Join(resolved, "SKILL.md")); err == nil && !st.IsDir() {
						if !m.DryRun {
							_ = os.Remove(entry)
							_ = copyDir(resolved, entry)
						}
						fmt.Printf("  [skill] materialized custom skill %s\n", entry)
						continue
					}
				}
				if !m.DryRun {
					_ = os.Remove(entry)
				}
				fmt.Printf("  [skill] unlinked custom skill %s\n", entry)
			}
		}
	}
}

func (m SkillManager) Verify(targetDirs []string, userSkillsDir string) []config.CheckResult {
	var results []config.CheckResult
	builtinDir := m.Env.BuiltinSkillsDir()
	builtinCount := 0
	if entries, err := os.ReadDir(builtinDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			md := filepath.Join(builtinDir, e.Name(), "SKILL.md")
			b, err := os.ReadFile(md)
			if err != nil {
				continue
			}
			builtinCount++
			txt := string(b)
			if !strings.HasPrefix(txt, "---\n") || !strings.Contains(txt, "\nname:") || !strings.Contains(txt, "\ndescription:") {
				results = append(results, config.CheckResult{Status: "fail", Section: VerifySection, Message: "Invalid SKILL.md frontmatter: " + md})
			}
			for _, td := range targetDirs {
				if info, err := os.Lstat(filepath.Join(td, e.Name())); err != nil || info.Mode()&os.ModeSymlink == 0 {
					results = append(results, config.CheckResult{Status: "fail", Section: VerifySection, Message: "Missing builtin skill symlink: " + filepath.Join(td, e.Name())})
				}
			}
		}
	}
	customCount := 0
	if entries, err := os.ReadDir(userSkillsDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			if _, err := os.Stat(filepath.Join(userSkillsDir, e.Name(), "SKILL.md")); err != nil {
				continue
			}
			customCount++
			for _, td := range targetDirs {
				if info, err := os.Lstat(filepath.Join(td, e.Name())); err != nil || info.Mode()&os.ModeSymlink == 0 {
					results = append(results, config.CheckResult{Status: "fail", Section: VerifySection, Message: "Missing custom skill symlink: " + filepath.Join(td, e.Name())})
				}
			}
		}
	}
	desc := strings.Join(targetDirs, ", ")
	if desc == "" {
		desc = "(no target skill dir)"
	}
	results = append(results, config.CheckResult{
		Status:  "ok",
		Section: VerifySection,
		Message: fmt.Sprintf("Verified %d builtin + %d custom skill(s) across %s", builtinCount, customCount, desc),
	})
	return results
}

func copyDir(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, info.Mode())
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode())
		if err != nil {
			return err
		}
		defer out.Close()
		_, err = io.Copy(out, in)
		return err
	})
}
