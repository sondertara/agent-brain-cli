package integrations

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/sondertara/agent-brain-cli/internal/assets"
	"github.com/sondertara/agent-brain-cli/internal/config"
)

const (
	MCPServerName       = "agent-brain"
	LegacyMCPServerName = "basic-memory"
	AgyHookName         = "agent-brain-memory"
	AgyLegacyHookName   = "agent-brain-session-start"
	OMPExtMarker        = "// Managed by agent-brain (omp extension"
	OpenCodePlugPrefix  = "// Managed by agent-brain (opencode"
)

type Context struct {
	Env           *config.RuntimeEnv
	Cfg           config.AppConfig
	Patcher       *config.FilePatcher
	RuleFragment  string
	ExistingState map[string]any
}

type Adapter interface {
	Name() string
	Label() string
	IsDetected(env *config.RuntimeEnv) bool
	SkillDir(env *config.RuntimeEnv) string
	Sync(ctx *Context) (map[string]any, error)
	Uninstall(ctx *Context, noRestoreOMP bool) error
	Verify(env *config.RuntimeEnv, cfg config.AppConfig) []config.CheckResult
}

func Registry() map[string]Adapter {
	return map[string]Adapter{
		"antigravity": &AntigravityAdapter{},
		"claude":      &ClaudeAdapter{},
		"omp":         &OMPAdapter{},
		"opencode":    &OpenCodeAdapter{},
		"cursor":      &CursorAdapter{},
		"codex":       &CodexAdapter{},
	}
}

func ResolveAdapters(cfg config.AppConfig, env *config.RuntimeEnv, override string, forUninstall bool) []Adapter {
	reg := Registry()
	if strings.TrimSpace(override) != "" && strings.ToLower(strings.TrimSpace(override)) != "auto" {
		var out []Adapter
		for _, n := range strings.Split(override, ",") {
			n = strings.TrimSpace(strings.ToLower(n))
			if a, ok := reg[n]; ok {
				out = append(out, a)
			}
		}
		return out
	}
	isAuto, list := cfg.Agents.TargetList()
	if !isAuto && strings.TrimSpace(override) == "" {
		var out []Adapter
		for _, n := range list {
			if a, ok := reg[n]; ok {
				out = append(out, a)
			}
		}
		return out
	}
	if forUninstall {
		var out []Adapter
		for _, n := range config.ValidAgents {
			out = append(out, reg[n])
		}
		return out
	}
	var out []Adapter
	for _, n := range config.ValidAgents {
		if reg[n].IsDetected(env) {
			out = append(out, reg[n])
		}
	}
	return out
}

func uniqueSkillDirs(adapters []Adapter, env *config.RuntimeEnv) []string {
	seen := make(map[string]bool)
	var dirs []string
	for _, a := range adapters {
		d := a.SkillDir(env)
		if d != "" && !seen[d] {
			seen[d] = true
			dirs = append(dirs, d)
		}
	}
	return dirs
}

// --- Shared MCP & Rule helpers ---

func syncJSONMCP(ctx *Context, path string, includeType bool) error {
	data, err := config.ReadJSONMap(path)
	if err != nil {
		return err
	}
	servers, ok := data["mcpServers"].(map[string]any)
	if !ok || servers == nil {
		servers = map[string]any{}
		data["mcpServers"] = servers
	}
	desired := map[string]any{
		"command": ctx.Env.CLIBin,
		"args":    []any{"mcp"},
	}
	if includeType {
		desired["type"] = "stdio"
	}
	changed := false
	if _, hasLegacy := servers[LegacyMCPServerName]; hasLegacy {
		delete(servers, LegacyMCPServerName)
		changed = true
	}
	if !reflect.DeepEqual(servers[MCPServerName], desired) {
		servers[MCPServerName] = desired
		changed = true
	}
	if changed {
		if err := ctx.Patcher.WriteJSON(path, data, true); err != nil {
			return err
		}
		fmt.Printf("  [mcp] registered %s in %s\n", MCPServerName, path)
	} else {
		fmt.Printf("  [mcp] already configured in %s\n", path)
	}
	return nil
}

func removeJSONMCP(ctx *Context, path string) error {
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	data, err := config.ReadJSONMap(path)
	if err != nil {
		return nil
	}
	servers, ok := data["mcpServers"].(map[string]any)
	if !ok {
		return nil
	}
	changed := false
	for _, key := range []string{MCPServerName, LegacyMCPServerName} {
		if _, ok := servers[key]; ok {
			delete(servers, key)
			changed = true
		}
	}
	if changed {
		if err := ctx.Patcher.WriteJSON(path, data, false); err != nil {
			return err
		}
		fmt.Printf("  [mcp] removed agent-brain MCP from %s\n", path)
	}
	return nil
}

func verifyJSONMCP(label string, env *config.RuntimeEnv, path string) config.CheckResult {
	data, err := config.ReadJSONMap(path)
	if err != nil {
		return config.CheckResult{Status: "fail", Section: VerifySection, Message: fmt.Sprintf("%s MCP invalid JSON (%s): %v", label, path, err)}
	}
	servers, _ := data["mcpServers"].(map[string]any)
	entry, _ := servers[MCPServerName].(map[string]any)
	cmd, _ := entry["command"].(string)
	_, hasLegacy := servers[LegacyMCPServerName]
	if cmd == env.CLIBin && !hasLegacy {
		return config.CheckResult{Status: "ok", Section: VerifySection, Message: fmt.Sprintf("%s MCP registered (%s)", label, path)}
	}
	return config.CheckResult{Status: "fail", Section: VerifySection, Message: fmt.Sprintf("%s MCP missing, stale, or legacy basic-memory present (%s)", label, path)}
}

func syncMDRule(ctx *Context, path string) error {
	if !ctx.Cfg.Agents.Rules {
		return nil
	}
	changed, err := ctx.Patcher.UpsertMarkedBlock(path, config.MDBegin, config.MDEnd, ctx.RuleFragment)
	if err != nil {
		return err
	}
	if changed {
		fmt.Printf("  [rule] updated %s\n", path)
	}
	return nil
}

func removeMDRule(ctx *Context, path string) error {
	changed, err := ctx.Patcher.RemoveMarkedBlock(path, config.MDBegin, config.MDEnd, true)
	if err != nil {
		return err
	}
	if changed {
		fmt.Printf("  [rule] cleaned %s\n", path)
	}
	return nil
}

func verifyMDRule(label string, cfg config.AppConfig, path string) []config.CheckResult {
	if !cfg.Agents.Rules {
		return nil
	}
	b, err := os.ReadFile(path)
	if err == nil && strings.Contains(string(b), config.MDBegin) && strings.Contains(string(b), config.MDEnd) {
		return []config.CheckResult{{Status: "ok", Section: VerifySection, Message: label + " global rule block present"}}
	}
	return []config.CheckResult{{Status: "fail", Section: VerifySection, Message: fmt.Sprintf("%s global rule block missing (%s)", label, path)}}
}

// --- 1. Antigravity ---

type AntigravityAdapter struct{}

func (a *AntigravityAdapter) Name() string  { return "antigravity" }
func (a *AntigravityAdapter) Label() string { return "Antigravity" }
func (a *AntigravityAdapter) IsDetected(env *config.RuntimeEnv) bool {
	st, err := os.Stat(filepath.Join(env.Home, ".gemini", "config"))
	return err == nil && st.IsDir()
}
func (a *AntigravityAdapter) SkillDir(env *config.RuntimeEnv) string {
	return filepath.Join(env.Home, ".agents", "skills")
}
func (a *AntigravityAdapter) mcpPath(env *config.RuntimeEnv) string {
	return filepath.Join(env.Home, ".gemini", "config", "mcp_config.json")
}
func (a *AntigravityAdapter) hooksPath(env *config.RuntimeEnv) string {
	return filepath.Join(env.Home, ".gemini", "config", "hooks.json")
}
func (a *AntigravityAdapter) rulePath(env *config.RuntimeEnv) string {
	return filepath.Join(env.Home, ".gemini", "GEMINI.md")
}

func (a *AntigravityAdapter) Sync(ctx *Context) (map[string]any, error) {
	fmt.Printf("[%s]\n", a.Name())
	if err := syncJSONMCP(ctx, a.mcpPath(ctx.Env), false); err != nil {
		return nil, err
	}
	if ctx.Cfg.Agents.Hooks {
		hp := a.hooksPath(ctx.Env)
		data, err := config.ReadJSONMap(hp)
		if err != nil {
			return nil, err
		}
		changed := false
		if legacyHooks, ok := data["hooks"].(map[string]any); ok {
			if _, exists := legacyHooks[AgyLegacyHookName]; exists {
				delete(legacyHooks, AgyLegacyHookName)
				if len(legacyHooks) == 0 {
					delete(data, "hooks")
				}
				changed = true
			}
		}
		if _, exists := data[AgyLegacyHookName]; exists {
			delete(data, AgyLegacyHookName)
			changed = true
		}
		// v2 Target State: SessionStart ONLY (zero PreInvocation per-turn blind injection!)
		desired := map[string]any{
			"enabled": true,
			"SessionStart": []any{
				map[string]any{
					"type":    "command",
					"command": fmt.Sprintf(`"%s" hook session-start --harness antigravity`, ctx.Env.CLIBin),
					"timeout": float64(5),
				},
			},
		}
		if !reflect.DeepEqual(data[AgyHookName], desired) {
			data[AgyHookName] = desired
			changed = true
		}
		if changed {
			if err := ctx.Patcher.WriteJSON(hp, data, true); err != nil {
				return nil, err
			}
			fmt.Printf("  [hook] configured %s (SessionStart L0+L1) in %s\n", AgyHookName, hp)
		}
	}
	if err := syncMDRule(ctx, a.rulePath(ctx.Env)); err != nil {
		return nil, err
	}
	return nil, nil
}

func (a *AntigravityAdapter) Uninstall(ctx *Context, _ bool) error {
	_ = removeJSONMCP(ctx, a.mcpPath(ctx.Env))
	hp := a.hooksPath(ctx.Env)
	if _, err := os.Stat(hp); err == nil {
		if data, err := config.ReadJSONMap(hp); err == nil {
			changed := false
			for _, k := range []string{AgyHookName, AgyLegacyHookName} {
				if _, ok := data[k]; ok {
					delete(data, k)
					changed = true
				}
			}
			if lh, ok := data["hooks"].(map[string]any); ok {
				if _, ok := lh[AgyLegacyHookName]; ok {
					delete(lh, AgyLegacyHookName)
					if len(lh) == 0 {
						delete(data, "hooks")
					}
					changed = true
				}
			}
			if changed {
				if len(data) == 0 {
					_ = ctx.Patcher.Unlink(hp)
				} else {
					_ = ctx.Patcher.WriteJSON(hp, data, false)
				}
				fmt.Printf("  [hook] removed %s from %s\n", AgyHookName, hp)
			}
		}
	}
	return removeMDRule(ctx, a.rulePath(ctx.Env))
}

func (a *AntigravityAdapter) Verify(env *config.RuntimeEnv, cfg config.AppConfig) []config.CheckResult {
	if !a.IsDetected(env) {
		return nil
	}
	res := []config.CheckResult{verifyJSONMCP(a.Label(), env, a.mcpPath(env))}
	if cfg.Agents.Hooks {
		hp := a.hooksPath(env)
		data, err := config.ReadJSONMap(hp)
		if err != nil {
			res = append(res, config.CheckResult{Status: "fail", Section: VerifySection, Message: fmt.Sprintf("Antigravity hooks.json invalid: %v", err)})
		} else {
			entry, _ := data[AgyHookName].(map[string]any)
			ssOK := entry != nil && hasHookCommand(entry["SessionStart"], "hook session-start --harness antigravity")
			_, hasPI := entry["PreInvocation"]
			if ssOK && !hasPI {
				res = append(res, config.CheckResult{Status: "ok", Section: VerifySection, Message: "Antigravity SessionStart (L0+L1) hook registered (no PreInvocation noise)"})
			} else {
				res = append(res, config.CheckResult{Status: "fail", Section: VerifySection, Message: fmt.Sprintf("Antigravity %s hook missing or still has legacy PreInvocation (%s)", AgyHookName, hp)})
			}
		}
	}
	res = append(res, verifyMDRule(a.Label(), cfg, a.rulePath(env))...)
	return res
}

func hasHookCommand(entries any, needle string) bool {
	arr, ok := entries.([]any)
	if !ok {
		return false
	}
	for _, it := range arr {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		if cmd, _ := m["command"].(string); strings.Contains(cmd, needle) {
			return true
		}
	}
	return false
}

// --- 2. Claude Code ---

type ClaudeAdapter struct{}

func (c *ClaudeAdapter) Name() string  { return "claude" }
func (c *ClaudeAdapter) Label() string { return "Claude Code" }
func (c *ClaudeAdapter) IsDetected(env *config.RuntimeEnv) bool {
	if st, err := os.Stat(filepath.Join(env.Home, ".claude")); err == nil && st.IsDir() {
		return true
	}
	if _, err := os.Stat(filepath.Join(env.Home, ".claude.json")); err == nil {
		return true
	}
	return env.Which("claude") != ""
}
func (c *ClaudeAdapter) SkillDir(env *config.RuntimeEnv) string {
	return filepath.Join(env.Home, ".claude", "skills")
}
func (c *ClaudeAdapter) mcpPath(env *config.RuntimeEnv) string {
	return filepath.Join(env.Home, ".claude.json")
}
func (c *ClaudeAdapter) settingsPath(env *config.RuntimeEnv) string {
	return filepath.Join(env.Home, ".claude", "settings.json")
}
func (c *ClaudeAdapter) rulePath(env *config.RuntimeEnv) string {
	return filepath.Join(env.Home, ".claude", "CLAUDE.md")
}

func claudeItemCommands(item any) []string {
	m, ok := item.(map[string]any)
	if !ok {
		return nil
	}
	arr, ok := m["hooks"].([]any)
	if !ok {
		return nil
	}
	var cmds []string
	for _, h := range arr {
		if hm, ok := h.(map[string]any); ok {
			if cmd, _ := hm["command"].(string); cmd != "" {
				cmds = append(cmds, cmd)
			}
		}
	}
	return cmds
}

func isManagedClaudeSessionHook(item any) bool {
	for _, cmd := range claudeItemCommands(item) {
		if (strings.Contains(cmd, "hook session-start") || strings.Contains(cmd, "hooks/session-start.py")) && strings.Contains(cmd, "--harness claude") {
			return true
		}
	}
	return false
}

func isManagedClaudePromptHook(item any) bool {
	for _, cmd := range claudeItemCommands(item) {
		if strings.Contains(cmd, "hook prompt-submit") && strings.Contains(cmd, "--harness claude") {
			return true
		}
	}
	return false
}

func (c *ClaudeAdapter) Sync(ctx *Context) (map[string]any, error) {
	fmt.Printf("[%s]\n", c.Name())
	if err := syncJSONMCP(ctx, c.mcpPath(ctx.Env), false); err != nil {
		return nil, err
	}
	if ctx.Cfg.Agents.Hooks {
		sp := c.settingsPath(ctx.Env)
		data, err := config.ReadJSONMap(sp)
		if err != nil {
			return nil, err
		}
		hooks, ok := data["hooks"].(map[string]any)
		if !ok || hooks == nil {
			hooks = map[string]any{}
			data["hooks"] = hooks
		}
		changed := false

		// Configure SessionStart only
		existingSS, _ := hooks["SessionStart"].([]any)
		filteredSS := make([]any, 0, len(existingSS)+1)
		for _, it := range existingSS {
			if !isManagedClaudeSessionHook(it) {
				filteredSS = append(filteredSS, it)
			}
		}
		desiredSS := map[string]any{
			"matcher": "",
			"hooks": []any{
				map[string]any{
					"type":    "command",
					"command": fmt.Sprintf(`"%s" hook session-start --harness claude`, ctx.Env.CLIBin),
					"timeout": float64(5),
				},
			},
		}
		filteredSS = append(filteredSS, desiredSS)
		if !reflect.DeepEqual(existingSS, filteredSS) {
			hooks["SessionStart"] = filteredSS
			changed = true
		}

		// Strip any legacy UserPromptSubmit prompt-submit hook from v1
		if existingUPS, ok := hooks["UserPromptSubmit"].([]any); ok {
			var kept []any
			for _, it := range existingUPS {
				if !isManagedClaudePromptHook(it) {
					kept = append(kept, it)
				}
			}
			if len(kept) != len(existingUPS) {
				if len(kept) > 0 {
					hooks["UserPromptSubmit"] = kept
				} else {
					delete(hooks, "UserPromptSubmit")
				}
				changed = true
			}
		}

		if changed {
			if err := ctx.Patcher.WriteJSON(sp, data, true); err != nil {
				return nil, err
			}
			fmt.Printf("  [hook] configured SessionStart (L0+L1) in %s\n", sp)
		}
	}
	if err := syncMDRule(ctx, c.rulePath(ctx.Env)); err != nil {
		return nil, err
	}
	return nil, nil
}

func (c *ClaudeAdapter) Uninstall(ctx *Context, _ bool) error {
	_ = removeJSONMCP(ctx, c.mcpPath(ctx.Env))
	sp := c.settingsPath(ctx.Env)
	if _, err := os.Stat(sp); err == nil {
		if data, err := config.ReadJSONMap(sp); err == nil {
			if hooks, ok := data["hooks"].(map[string]any); ok {
				changed := false
				for ev, pred := range map[string]func(any) bool{
					"SessionStart":     isManagedClaudeSessionHook,
					"UserPromptSubmit": isManagedClaudePromptHook,
				} {
					if arr, ok := hooks[ev].([]any); ok {
						var kept []any
						for _, it := range arr {
							if !pred(it) {
								kept = append(kept, it)
							}
						}
						if len(kept) != len(arr) {
							changed = true
							if len(kept) > 0 {
								hooks[ev] = kept
							} else {
								delete(hooks, ev)
							}
						}
					}
				}
				if changed {
					if len(hooks) == 0 {
						delete(data, "hooks")
					}
					_ = ctx.Patcher.WriteJSON(sp, data, false)
					fmt.Printf("  [hook] removed agent-brain hooks from %s\n", sp)
				}
			}
		}
	}
	return removeMDRule(ctx, c.rulePath(ctx.Env))
}

func (c *ClaudeAdapter) Verify(env *config.RuntimeEnv, cfg config.AppConfig) []config.CheckResult {
	if !c.IsDetected(env) {
		return nil
	}
	res := []config.CheckResult{verifyJSONMCP(c.Label(), env, c.mcpPath(env))}
	if cfg.Agents.Hooks {
		sp := c.settingsPath(env)
		data, err := config.ReadJSONMap(sp)
		if err != nil {
			res = append(res, config.CheckResult{Status: "fail", Section: VerifySection, Message: fmt.Sprintf("Claude Code settings.json invalid: %v", err)})
		} else {
			hooks, _ := data["hooks"].(map[string]any)
			ss, _ := hooks["SessionStart"].([]any)
			ups, _ := hooks["UserPromptSubmit"].([]any)
			expected := fmt.Sprintf(`"%s" hook session-start --harness claude`, env.CLIBin)
			ssOK := false
			for _, it := range ss {
				for _, cmd := range claudeItemCommands(it) {
					if strings.Contains(cmd, expected) {
						ssOK = true
					}
				}
			}
			hasLegacyUPS := false
			for _, it := range ups {
				if isManagedClaudePromptHook(it) {
					hasLegacyUPS = true
				}
			}
			if ssOK && !hasLegacyUPS {
				res = append(res, config.CheckResult{Status: "ok", Section: VerifySection, Message: "Claude Code SessionStart (L0+L1) hook registered"})
			} else {
				res = append(res, config.CheckResult{Status: "fail", Section: VerifySection, Message: fmt.Sprintf("Claude Code SessionStart hook missing or legacy prompt-submit present (%s)", sp)})
			}
		}
	}
	res = append(res, verifyMDRule(c.Label(), cfg, c.rulePath(env))...)
	return res
}

// --- 3. OMP ---

type OMPAdapter struct{}

func (o *OMPAdapter) Name() string  { return "omp" }
func (o *OMPAdapter) Label() string { return "OMP" }
func (o *OMPAdapter) IsDetected(env *config.RuntimeEnv) bool {
	if st, err := os.Stat(filepath.Join(env.Home, ".omp", "agent")); err == nil && st.IsDir() {
		return true
	}
	return env.Which("omp") != ""
}
func (o *OMPAdapter) SkillDir(env *config.RuntimeEnv) string {
	return filepath.Join(env.Home, ".agents", "skills")
}
func (o *OMPAdapter) mcpPath(env *config.RuntimeEnv) string {
	return filepath.Join(env.Home, ".omp", "agent", "mcp.json")
}
func (o *OMPAdapter) extPath(env *config.RuntimeEnv) string {
	return filepath.Join(env.Home, ".omp", "agent", "extensions", "agent-brain.js")
}
func (o *OMPAdapter) rulePath(env *config.RuntimeEnv) string {
	return filepath.Join(env.Home, ".omp", "agent", "AGENTS.md")
}

func (o *OMPAdapter) subEnv(env *config.RuntimeEnv) []string {
	merged := make(map[string]string)
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok {
			merged[k] = v
		}
	}
	for k, v := range env.Environ {
		merged[k] = v
	}
	merged["HOME"] = env.Home
	out := make([]string, 0, len(merged))
	for k, v := range merged {
		out = append(out, k+"="+v)
	}
	return out
}

func (o *OMPAdapter) ompGet(env *config.RuntimeEnv, key string) string {
	bin := env.Which("omp")
	if bin == "" {
		return ""
	}
	cmd := exec.Command(bin, "config", "get", key)
	cmd.Env = o.subEnv(env)
	b, err := cmd.Output()
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if s := strings.TrimSpace(lines[i]); s != "" {
			return s
		}
	}
	return ""
}

func (o *OMPAdapter) ompSet(env *config.RuntimeEnv, key, val string, dryRun bool) error {
	if dryRun {
		fmt.Printf("[dry-run] omp config set %s %s\n", key, val)
		return nil
	}
	bin := env.Which("omp")
	if bin == "" {
		return nil
	}
	cmd := exec.Command(bin, "config", "set", key, val)
	cmd.Env = o.subEnv(env)
	return cmd.Run()
}

func (o *OMPAdapter) Sync(ctx *Context) (map[string]any, error) {
	fmt.Printf("[%s]\n", o.Name())
	if err := syncJSONMCP(ctx, o.mcpPath(ctx.Env), true); err != nil {
		return nil, err
	}
	ompPrev, _ := ctx.ExistingState["omp_prev"].(map[string]any)
	if ompPrev == nil {
		ompPrev = map[string]any{}
	}
	if ctx.Cfg.Agents.DisableOMPBuiltinMemory && ctx.Env.Which("omp") != "" {
		_ = ctx.Patcher.BackupOnce(filepath.Join(ctx.Env.Home, ".omp", "agent", "config.yml"))
		if len(ompPrev) == 0 {
			if v := o.ompGet(ctx.Env, "memory.backend"); v != "" {
				ompPrev["memory.backend"] = v
			}
			if v := o.ompGet(ctx.Env, "autolearn.enabled"); v != "" {
				ompPrev["autolearn.enabled"] = v
			}
		}
		if o.ompGet(ctx.Env, "memory.backend") != "off" {
			_ = o.ompSet(ctx.Env, "memory.backend", "off", ctx.Patcher.DryRun)
		}
		if o.ompGet(ctx.Env, "autolearn.enabled") != "false" {
			_ = o.ompSet(ctx.Env, "autolearn.enabled", "false", ctx.Patcher.DryRun)
		}
	}
	if ctx.Cfg.Agents.Hooks {
		tmpl, err := assets.FS.ReadFile("files/plugins/omp_extension.js")
		if err != nil {
			return nil, err
		}
		cliJSON, _ := json.Marshal(ctx.Env.CLIBin)
		rendered := strings.ReplaceAll(string(tmpl), "__CLI_BIN__", string(cliJSON))
		ep := o.extPath(ctx.Env)
		cur, _ := os.ReadFile(ep)
		if string(cur) != rendered {
			if err := ctx.Patcher.WriteText(ep, rendered, 0o644, true); err != nil {
				return nil, err
			}
			fmt.Printf("  [hook] configured OMP SessionStart extension in %s\n", ep)
		}
	}
	if err := syncMDRule(ctx, o.rulePath(ctx.Env)); err != nil {
		return nil, err
	}
	return map[string]any{"omp_prev": ompPrev}, nil
}

func (o *OMPAdapter) Uninstall(ctx *Context, noRestoreOMP bool) error {
	_ = removeJSONMCP(ctx, o.mcpPath(ctx.Env))
	if !noRestoreOMP && ctx.Env.Which("omp") != "" {
		if prev, ok := ctx.ExistingState["omp_prev"].(map[string]any); ok {
			for _, k := range []string{"memory.backend", "autolearn.enabled"} {
				if v, ok := prev[k].(string); ok && v != "" {
					_ = o.ompSet(ctx.Env, k, v, ctx.Patcher.DryRun)
					fmt.Printf("  [omp] restored %s=%s\n", k, v)
				}
			}
		}
	}
	ep := o.extPath(ctx.Env)
	if b, err := os.ReadFile(ep); err == nil && strings.Contains(string(b), OMPExtMarker) {
		_ = ctx.Patcher.Unlink(ep)
		fmt.Printf("  [hook] removed OMP extension %s\n", ep)
	}
	return removeMDRule(ctx, o.rulePath(ctx.Env))
}

func (o *OMPAdapter) Verify(env *config.RuntimeEnv, cfg config.AppConfig) []config.CheckResult {
	if !o.IsDetected(env) {
		return nil
	}
	res := []config.CheckResult{verifyJSONMCP(o.Label(), env, o.mcpPath(env))}
	if cfg.Agents.DisableOMPBuiltinMemory && env.Which("omp") != "" {
		mb := o.ompGet(env, "memory.backend")
		ae := o.ompGet(env, "autolearn.enabled")
		if mb == "off" && ae == "false" {
			res = append(res, config.CheckResult{Status: "ok", Section: VerifySection, Message: "OMP built-in memory/autolearn disabled (memory.backend=off, autolearn.enabled=false)"})
		} else {
			res = append(res, config.CheckResult{Status: "warn", Section: VerifySection, Message: fmt.Sprintf("OMP settings: memory.backend=%s, autolearn.enabled=%s", mb, ae)})
		}
	}
	if cfg.Agents.Hooks {
		ep := o.extPath(env)
		if b, err := os.ReadFile(ep); err == nil && strings.Contains(string(b), "omp extension v2") && strings.Contains(string(b), env.CLIBin) {
			res = append(res, config.CheckResult{Status: "ok", Section: VerifySection, Message: fmt.Sprintf("OMP SessionStart extension registered (%s)", ep)})
		} else {
			res = append(res, config.CheckResult{Status: "fail", Section: VerifySection, Message: fmt.Sprintf("OMP extension missing or stale (%s)", ep)})
		}
	}
	res = append(res, verifyMDRule(o.Label(), cfg, o.rulePath(env))...)
	return res
}

// --- 4. OpenCode (v1 & v2) ---

type OpenCodeAdapter struct{}

var ocVerRe = regexp.MustCompile(`\bv?(\d+)\.\d+`)

func (oc *OpenCodeAdapter) Name() string  { return "opencode" }
func (oc *OpenCodeAdapter) Label() string { return "OpenCode" }
func (oc *OpenCodeAdapter) configDir(env *config.RuntimeEnv) string {
	return filepath.Join(env.ConfigHome, "opencode")
}
func (oc *OpenCodeAdapter) configPath(env *config.RuntimeEnv) string {
	dir := oc.configDir(env)
	jp := filepath.Join(dir, "opencode.json")
	jcp := filepath.Join(dir, "opencode.jsonc")
	if _, err := os.Stat(jp); err == nil {
		return jp
	}
	if _, err := os.Stat(jcp); err == nil {
		return jcp
	}
	return jp
}
func (oc *OpenCodeAdapter) pluginPath(env *config.RuntimeEnv) string {
	return filepath.Join(oc.configDir(env), "plugins", "agent-brain.js")
}
func (oc *OpenCodeAdapter) rulePath(env *config.RuntimeEnv) string {
	return filepath.Join(oc.configDir(env), "AGENTS.md")
}
func (oc *OpenCodeAdapter) IsDetected(env *config.RuntimeEnv) bool {
	if st, err := os.Stat(oc.configDir(env)); err == nil && st.IsDir() {
		return true
	}
	if st, err := os.Stat(filepath.Join(env.Home, ".opencode")); err == nil && st.IsDir() {
		return true
	}
	return env.Which("opencode") != ""
}
func (oc *OpenCodeAdapter) SkillDir(env *config.RuntimeEnv) string {
	return filepath.Join(oc.configDir(env), "skills")
}

func (oc *OpenCodeAdapter) DetectVersion(env *config.RuntimeEnv) string {
	if bin := env.Which("opencode"); bin != "" {
		cmd := exec.Command(bin, "--version")
		if out, err := cmd.CombinedOutput(); err == nil {
			if m := ocVerRe.FindStringSubmatch(string(out)); m != nil {
				if maj, err := strconv.Atoi(m[1]); err == nil {
					if maj >= 2 {
						return "v2"
					}
					return "v1"
				}
			}
		}
	}
	if data, err := config.ReadJSONCMap(oc.configPath(env)); err == nil {
		if _, ok := data["providers"]; ok {
			return "v2"
		}
		if _, ok := data["plugins"]; ok {
			return "v2"
		}
		if mcp, ok := data["mcp"].(map[string]any); ok {
			if _, ok := mcp["servers"].(map[string]any); ok {
				return "v2"
			}
		}
		if _, ok := data["provider"]; ok {
			return "v1"
		}
	}
	return "v2"
}

func (oc *OpenCodeAdapter) desiredMCPEntry(env *config.RuntimeEnv, ver string) map[string]any {
	entry := map[string]any{
		"type":    "local",
		"command": []any{env.CLIBin, "mcp"},
	}
	if ver == "v1" {
		entry["enabled"] = true
	}
	return entry
}

func (oc *OpenCodeAdapter) Sync(ctx *Context) (map[string]any, error) {
	fmt.Printf("[%s]\n", oc.Name())
	ver := oc.DetectVersion(ctx.Env)
	path := oc.configPath(ctx.Env)
	data, err := config.ReadJSONCMap(path)
	if err != nil {
		return nil, err
	}
	mcpMap, ok := data["mcp"].(map[string]any)
	if !ok || mcpMap == nil {
		mcpMap = map[string]any{}
		data["mcp"] = mcpMap
	}
	desired := oc.desiredMCPEntry(ctx.Env, ver)
	changed := false

	if ver == "v2" {
		for _, legacy := range []string{LegacyMCPServerName, MCPServerName} {
			if _, ok := mcpMap[legacy]; ok {
				delete(mcpMap, legacy)
				changed = true
			}
		}
		servers, ok := mcpMap["servers"].(map[string]any)
		if !ok || servers == nil {
			servers = map[string]any{}
			mcpMap["servers"] = servers
		}
		if _, ok := servers[LegacyMCPServerName]; ok {
			delete(servers, LegacyMCPServerName)
			changed = true
		}
		if !reflect.DeepEqual(servers[MCPServerName], desired) {
			servers[MCPServerName] = desired
			changed = true
		}
	} else {
		if _, ok := mcpMap[LegacyMCPServerName]; ok {
			delete(mcpMap, LegacyMCPServerName)
			changed = true
		}
		if !reflect.DeepEqual(mcpMap[MCPServerName], desired) {
			mcpMap[MCPServerName] = desired
			changed = true
		}
	}
	if changed {
		if err := ctx.Patcher.WriteJSON(path, data, true); err != nil {
			return nil, err
		}
		fmt.Printf("  [mcp] registered %s (%s) in %s\n", MCPServerName, ver, path)
	} else {
		fmt.Printf("  [mcp] already configured (%s) in %s\n", ver, path)
	}

	if ctx.Cfg.Agents.Hooks {
		assetName := "files/plugins/opencode_v2.js"
		if ver == "v1" {
			assetName = "files/plugins/opencode_v1.js"
		}
		tmpl, err := assets.FS.ReadFile(assetName)
		if err != nil {
			return nil, err
		}
		cliJSON, _ := json.Marshal(ctx.Env.CLIBin)
		rendered := strings.ReplaceAll(string(tmpl), "__CLI_BIN__", string(cliJSON))
		pp := oc.pluginPath(ctx.Env)
		cur, _ := os.ReadFile(pp)
		if string(cur) != rendered {
			if err := ctx.Patcher.WriteText(pp, rendered, 0o644, true); err != nil {
				return nil, err
			}
			fmt.Printf("  [hook] configured OpenCode %s SessionStart plugin in %s\n", ver, pp)
		}
	}
	if err := syncMDRule(ctx, oc.rulePath(ctx.Env)); err != nil {
		return nil, err
	}
	return nil, nil
}

func (oc *OpenCodeAdapter) Uninstall(ctx *Context, _ bool) error {
	for _, fname := range []string{"opencode.json", "opencode.jsonc"} {
		path := filepath.Join(oc.configDir(ctx.Env), fname)
		if _, err := os.Stat(path); err != nil {
			continue
		}
		data, err := config.ReadJSONCMap(path)
		if err != nil {
			continue
		}
		mcpMap, ok := data["mcp"].(map[string]any)
		if !ok {
			continue
		}
		changed := false
		for _, k := range []string{MCPServerName, LegacyMCPServerName} {
			if _, ok := mcpMap[k]; ok {
				delete(mcpMap, k)
				changed = true
			}
		}
		if servers, ok := mcpMap["servers"].(map[string]any); ok {
			for _, k := range []string{MCPServerName, LegacyMCPServerName} {
				if _, ok := servers[k]; ok {
					delete(servers, k)
					changed = true
				}
			}
		}
		if changed {
			_ = ctx.Patcher.WriteJSON(path, data, false)
			fmt.Printf("  [mcp] removed agent-brain MCP from %s\n", path)
		}
	}
	pp := oc.pluginPath(ctx.Env)
	if b, err := os.ReadFile(pp); err == nil && strings.Contains(string(b), OpenCodePlugPrefix) {
		_ = ctx.Patcher.Unlink(pp)
		fmt.Printf("  [hook] removed OpenCode plugin %s\n", pp)
	}
	return removeMDRule(ctx, oc.rulePath(ctx.Env))
}

func (oc *OpenCodeAdapter) Verify(env *config.RuntimeEnv, cfg config.AppConfig) []config.CheckResult {
	if !oc.IsDetected(env) {
		return nil
	}
	ver := oc.DetectVersion(env)
	path := oc.configPath(env)
	var res []config.CheckResult
	data, err := config.ReadJSONCMap(path)
	if err != nil {
		res = append(res, config.CheckResult{Status: "fail", Section: VerifySection, Message: fmt.Sprintf("OpenCode config invalid (%s): %v", path, err)})
	} else {
		mcpMap, _ := data["mcp"].(map[string]any)
		expectedCmd := []any{env.CLIBin, "mcp"}
		if ver == "v2" {
			servers, _ := mcpMap["servers"].(map[string]any)
			entry, _ := servers[MCPServerName].(map[string]any)
			_, hasLegacy := servers[LegacyMCPServerName]
			_, hasFlatLegacy := mcpMap[LegacyMCPServerName]
			if entry != nil && reflect.DeepEqual(entry["command"], expectedCmd) && !hasLegacy && !hasFlatLegacy {
				res = append(res, config.CheckResult{Status: "ok", Section: VerifySection, Message: fmt.Sprintf("OpenCode (v2) MCP registered (%s)", path)})
			} else {
				res = append(res, config.CheckResult{Status: "fail", Section: VerifySection, Message: fmt.Sprintf("OpenCode (v2) MCP missing or legacy basic-memory present (%s)", path)})
			}
		} else {
			entry, _ := mcpMap[MCPServerName].(map[string]any)
			if entry != nil && reflect.DeepEqual(entry["command"], expectedCmd) {
				res = append(res, config.CheckResult{Status: "ok", Section: VerifySection, Message: fmt.Sprintf("OpenCode (v1) MCP registered (%s)", path)})
			} else {
				res = append(res, config.CheckResult{Status: "fail", Section: VerifySection, Message: fmt.Sprintf("OpenCode (v1) MCP missing (%s)", path)})
			}
		}
	}
	if cfg.Agents.Hooks {
		pp := oc.pluginPath(env)
		expectedMarker := fmt.Sprintf("// Managed by agent-brain (opencode %s)", ver)
		if b, err := os.ReadFile(pp); err == nil && strings.Contains(string(b), expectedMarker) && strings.Contains(string(b), env.CLIBin) && !strings.Contains(string(b), "prompt-submit") {
			res = append(res, config.CheckResult{Status: "ok", Section: VerifySection, Message: fmt.Sprintf("OpenCode (%s) SessionStart plugin registered (%s)", ver, pp)})
		} else {
			res = append(res, config.CheckResult{Status: "fail", Section: VerifySection, Message: fmt.Sprintf("OpenCode (%s) plugin missing or stale (%s)", ver, pp)})
		}
	}
	res = append(res, verifyMDRule(oc.Label(), cfg, oc.rulePath(env))...)
	return res
}

// --- 5. Cursor ---

type CursorAdapter struct{}

func (c *CursorAdapter) Name() string  { return "cursor" }
func (c *CursorAdapter) Label() string { return "Cursor" }
func (c *CursorAdapter) IsDetected(env *config.RuntimeEnv) bool {
	if st, err := os.Stat(filepath.Join(env.Home, ".cursor")); err == nil && st.IsDir() {
		return true
	}
	return env.Which("cursor") != ""
}
func (c *CursorAdapter) SkillDir(env *config.RuntimeEnv) string {
	return filepath.Join(env.Home, ".cursor", "skills")
}
func (c *CursorAdapter) mcpPath(env *config.RuntimeEnv) string {
	return filepath.Join(env.Home, ".cursor", "mcp.json")
}
func (c *CursorAdapter) hooksPath(env *config.RuntimeEnv) string {
	return filepath.Join(env.Home, ".cursor", "hooks.json")
}

func (c *CursorAdapter) Sync(ctx *Context) (map[string]any, error) {
	fmt.Printf("[%s]\n", c.Name())
	if err := syncJSONMCP(ctx, c.mcpPath(ctx.Env), false); err != nil {
		return nil, err
	}
	if ctx.Cfg.Agents.Hooks {
		hp := c.hooksPath(ctx.Env)
		data, err := config.ReadJSONMap(hp)
		if err != nil {
			return nil, err
		}
		changed := false
		if _, ok := data["version"]; !ok {
			data["version"] = float64(1)
			changed = true
		}
		hooks, ok := data["hooks"].(map[string]any)
		if !ok || hooks == nil {
			hooks = map[string]any{}
			data["hooks"] = hooks
		}
		existing, _ := hooks["sessionStart"].([]any)
		var filtered []any
		for _, it := range existing {
			if m, ok := it.(map[string]any); ok {
				if cmd, _ := m["command"].(string); strings.Contains(cmd, "hook session-start") && strings.Contains(cmd, "--harness cursor") {
					continue
				}
			}
			filtered = append(filtered, it)
		}
		filtered = append(filtered, map[string]any{
			"command": fmt.Sprintf(`"%s" hook session-start --harness cursor`, ctx.Env.CLIBin),
		})
		if !reflect.DeepEqual(existing, filtered) {
			hooks["sessionStart"] = filtered
			changed = true
		}
		if changed {
			if err := ctx.Patcher.WriteJSON(hp, data, true); err != nil {
				return nil, err
			}
			fmt.Printf("  [hook] configured sessionStart in %s\n", hp)
		}
	}
	return nil, nil
}

func (c *CursorAdapter) Uninstall(ctx *Context, _ bool) error {
	_ = removeJSONMCP(ctx, c.mcpPath(ctx.Env))
	hp := c.hooksPath(ctx.Env)
	if data, err := config.ReadJSONMap(hp); err == nil && len(data) > 0 {
		if hooks, ok := data["hooks"].(map[string]any); ok {
			if arr, ok := hooks["sessionStart"].([]any); ok {
				var kept []any
				for _, it := range arr {
					if m, ok := it.(map[string]any); ok {
						if cmd, _ := m["command"].(string); strings.Contains(cmd, "hook session-start") && strings.Contains(cmd, "--harness cursor") {
							continue
						}
					}
					kept = append(kept, it)
				}
				if len(kept) != len(arr) {
					if len(kept) > 0 {
						hooks["sessionStart"] = kept
					} else {
						delete(hooks, "sessionStart")
					}
					if len(hooks) == 0 {
						delete(data, "hooks")
					}
					if len(data) == 0 || (len(data) == 1 && data["version"] != nil) {
						_ = ctx.Patcher.Unlink(hp)
					} else {
						_ = ctx.Patcher.WriteJSON(hp, data, false)
					}
				}
			}
		}
	}
	return nil
}

func (c *CursorAdapter) Verify(env *config.RuntimeEnv, cfg config.AppConfig) []config.CheckResult {
	if !c.IsDetected(env) {
		return nil
	}
	res := []config.CheckResult{verifyJSONMCP(c.Label(), env, c.mcpPath(env))}
	if cfg.Agents.Hooks {
		hp := c.hooksPath(env)
		data, err := config.ReadJSONMap(hp)
		hooks, _ := data["hooks"].(map[string]any)
		if err == nil && hasHookCommand(hooks["sessionStart"], fmt.Sprintf(`"%s" hook session-start --harness cursor`, env.CLIBin)) {
			res = append(res, config.CheckResult{Status: "ok", Section: VerifySection, Message: fmt.Sprintf("Cursor sessionStart hook registered (%s)", hp)})
		} else {
			res = append(res, config.CheckResult{Status: "fail", Section: VerifySection, Message: fmt.Sprintf("Cursor sessionStart hook missing (%s)", hp)})
		}
	}
	return res
}

// --- 6. Codex ---

type CodexAdapter struct{}

func (c *CodexAdapter) Name() string  { return "codex" }
func (c *CodexAdapter) Label() string { return "Codex" }
func (c *CodexAdapter) cfgPath(env *config.RuntimeEnv) string {
	return filepath.Join(env.Home, ".codex", "config.toml")
}
func (c *CodexAdapter) rulePath(env *config.RuntimeEnv) string {
	return filepath.Join(env.Home, ".codex", "AGENTS.md")
}
func (c *CodexAdapter) IsDetected(env *config.RuntimeEnv) bool {
	if _, err := os.Stat(c.cfgPath(env)); err == nil {
		return true
	}
	return env.Which("codex") != ""
}
func (c *CodexAdapter) SkillDir(env *config.RuntimeEnv) string {
	return filepath.Join(env.Home, ".agents", "skills")
}

func (c *CodexAdapter) Sync(ctx *Context) (map[string]any, error) {
	fmt.Printf("[%s]\n", c.Name())
	body := fmt.Sprintf("[mcp_servers.%s]\ncommand = %s\nargs = [\"mcp\"]", MCPServerName, strconv.Quote(ctx.Env.CLIBin))
	changed, err := ctx.Patcher.UpsertMarkedBlock(c.cfgPath(ctx.Env), config.TOMLBegin, config.TOMLEnd, body)
	if err != nil {
		return nil, err
	}
	if changed {
		fmt.Printf("  [mcp] updated %s\n", c.cfgPath(ctx.Env))
	}
	if err := syncMDRule(ctx, c.rulePath(ctx.Env)); err != nil {
		return nil, err
	}
	return nil, nil
}

func (c *CodexAdapter) Uninstall(ctx *Context, _ bool) error {
	_, _ = ctx.Patcher.RemoveMarkedBlock(c.cfgPath(ctx.Env), config.TOMLBegin, config.TOMLEnd, true)
	return removeMDRule(ctx, c.rulePath(ctx.Env))
}

func (c *CodexAdapter) Verify(env *config.RuntimeEnv, cfg config.AppConfig) []config.CheckResult {
	if !c.IsDetected(env) {
		return nil
	}
	var res []config.CheckResult
	b, err := os.ReadFile(c.cfgPath(env))
	if err == nil && strings.Contains(string(b), "[mcp_servers."+MCPServerName+"]") {
		res = append(res, config.CheckResult{Status: "ok", Section: VerifySection, Message: fmt.Sprintf("Codex MCP config block present (%s)", c.cfgPath(env))})
	} else {
		res = append(res, config.CheckResult{Status: "fail", Section: VerifySection, Message: fmt.Sprintf("Codex MCP config block missing (%s)", c.cfgPath(env))})
	}
	res = append(res, verifyMDRule(c.Label(), cfg, c.rulePath(env))...)
	return res
}

// --- Orchestration ---

func SyncAll(cfg config.AppConfig, env *config.RuntimeEnv, agentsOverride string, dryRun bool) (map[string]any, error) {
	existingState, _ := config.ReadJSONMap(env.StateFile())
	dataDir := cfg.Storage.ResolvedDataDir(env)
	ruleBytes, err := assets.FS.ReadFile("files/rules/global_rule.md")
	if err != nil {
		return nil, err
	}
	adapters := ResolveAdapters(cfg, env, agentsOverride, false)
	names := make([]string, 0, len(adapters))
	for _, a := range adapters {
		names = append(names, a.Name())
	}
	if len(names) == 0 {
		fmt.Println("==> Integrating agents: (none detected)")
	} else {
		fmt.Printf("==> Integrating agents: %s\n", strings.Join(names, ", "))
	}

	ctx := &Context{
		Env:           env,
		Cfg:           cfg,
		Patcher:       &config.FilePatcher{Env: env, DryRun: dryRun},
		RuleFragment:  string(ruleBytes),
		ExistingState: existingState,
	}
	updates := map[string]any{}
	for _, a := range adapters {
		u, err := a.Sync(ctx)
		if err != nil {
			return nil, fmt.Errorf("sync %s: %w", a.Name(), err)
		}
		for k, v := range u {
			updates[k] = v
		}
	}

	targetDirs := uniqueSkillDirs(adapters, env)
	prevB := toStringSlice(existingState["builtin_links"])
	prevU := toStringSlice(existingState["user_skill_links"])
	sm := SkillManager{Env: env, DryRun: dryRun}
	builtinLinks, userLinks := sm.Sync(targetDirs, filepath.Join(dataDir, "skills"), prevB, prevU)

	isAuto, _ := cfg.Agents.TargetList()
	var finalAgents []string
	if isAuto && strings.TrimSpace(agentsOverride) == "" {
		finalAgents = append([]string{}, names...)
	} else {
		set := map[string]bool{}
		for _, a := range toStringSlice(existingState["agents"]) {
			set[a] = true
		}
		for _, a := range names {
			set[a] = true
		}
		for a := range set {
			finalAgents = append(finalAgents, a)
		}
	}
	sort.Strings(finalAgents)

	ompPrev := updates["omp_prev"]
	if ompPrev == nil {
		ompPrev = existingState["omp_prev"]
	}
	if ompPrev == nil {
		ompPrev = map[string]any{}
	}
	newState := map[string]any{
		"version":          config.Version,
		"data_dir":         dataDir,
		"cli_bin":          env.CLIBin,
		"agents":           finalAgents,
		"builtin_links":    builtinLinks,
		"user_skill_links": userLinks,
		"omp_prev":         ompPrev,
	}
	if !dryRun {
		if err := config.WriteJSONAtomic(env.StateFile(), newState, 0o600); err != nil {
			return nil, err
		}
	}
	return newState, nil
}

func UninstallAll(cfg config.AppConfig, env *config.RuntimeEnv, skillPolicy string, noRestoreOMP, dryRun bool) (map[string]any, error) {
	state, _ := config.ReadJSONMap(env.StateFile())
	dataDir := cfg.Storage.ResolvedDataDir(env)
	if dd, ok := state["data_dir"].(string); ok && dd != "" {
		dataDir = env.ExpandPath(dd)
	}
	policy := skillPolicy
	if policy == "" {
		policy = cfg.Skills.OnUninstall
	}
	adapters := ResolveAdapters(cfg, env, "", true)
	ctx := &Context{
		Env:           env,
		Cfg:           cfg,
		Patcher:       &config.FilePatcher{Env: env, DryRun: dryRun},
		ExistingState: state,
	}
	fmt.Printf("==> Uninstalling agent-brain integrations (%s)\n", strings.Join(config.ValidAgents, ", "))
	for _, a := range adapters {
		_ = a.Uninstall(ctx, noRestoreOMP)
	}
	allDirs := uniqueSkillDirs(adapters, env)
	sm := SkillManager{Env: env, DryRun: dryRun}
	sm.Uninstall(allDirs, filepath.Join(dataDir, "skills"), toStringSlice(state["builtin_links"]), toStringSlice(state["user_skill_links"]), policy)
	return state, nil
}

func VerifyAll(cfg config.AppConfig, env *config.RuntimeEnv) []config.CheckResult {
	adapters := ResolveAdapters(cfg, env, "", false)
	var results []config.CheckResult
	for _, a := range adapters {
		results = append(results, a.Verify(env, cfg)...)
	}
	dataDir := cfg.Storage.ResolvedDataDir(env)
	sm := SkillManager{Env: env}
	results = append(results, sm.Verify(uniqueSkillDirs(adapters, env), filepath.Join(dataDir, "skills"))...)
	return results
}

func toStringSlice(v any) []string {
	switch arr := v.(type) {
	case []string:
		return arr
	case []any:
		out := make([]string, 0, len(arr))
		for _, it := range arr {
			if s, ok := it.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}
