package config

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

type StorageConfig struct {
	DataDir string `toml:"data_dir"`
}

func (s StorageConfig) ResolvedDataDir(env *RuntimeEnv) string {
	raw := s.DataDir
	if env != nil {
		if v := strings.TrimSpace(env.Environ["AGENT_BRAIN_DATA_DIR"]); v != "" {
			raw = v
		}
	}
	if raw == "" {
		raw = "~/agent-brain"
	}
	exp := raw
	if env != nil {
		exp = env.ExpandPath(raw)
	}
	if abs, err := filepath.Abs(exp); err == nil {
		return abs
	}
	return exp
}

type AgentsConfig struct {
	Targets                 any  `toml:"targets"` // "auto" or []string
	Hooks                   bool `toml:"hooks"`
	Rules                   bool `toml:"rules"`
	DisableOMPBuiltinMemory bool `toml:"disable_omp_builtin_memory"`
}

func (a AgentsConfig) TargetList() (isAuto bool, list []string) {
	switch v := a.Targets.(type) {
	case string:
		if strings.TrimSpace(strings.ToLower(v)) == "auto" || strings.TrimSpace(v) == "" {
			return true, nil
		}
		var out []string
		for _, p := range strings.Split(v, ",") {
			p = strings.TrimSpace(strings.ToLower(p))
			if p != "" {
				out = append(out, p)
			}
		}
		return false, out
	case []string:
		return false, v
	case []any:
		var out []string
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(strings.ToLower(s)))
			}
		}
		return false, out
	default:
		return true, nil
	}
}

type SkillsConfig struct {
	OnUninstall string `toml:"on_uninstall"` // "materialize" | "unlink"
}

type SessionsConfig struct {
	IndexEnabled bool     `toml:"index_enabled"`
	Sources      []string `toml:"sources"` // antigravity, omp, opencode, claude
	MaxTurnChars int      `toml:"max_turn_chars"`
}

type AppConfig struct {
	Storage  StorageConfig  `toml:"storage"`
	Agents   AgentsConfig   `toml:"agents"`
	Skills   SkillsConfig   `toml:"skills"`
	Sessions SessionsConfig `toml:"sessions"`
}

func DefaultConfig() AppConfig {
	return AppConfig{
		Storage: StorageConfig{DataDir: "~/agent-brain"},
		Agents: AgentsConfig{
			Targets:                 "auto",
			Hooks:                   true,
			Rules:                   true,
			DisableOMPBuiltinMemory: true,
		},
		Skills: SkillsConfig{OnUninstall: "materialize"},
		Sessions: SessionsConfig{
			IndexEnabled: true,
			Sources:      []string{"antigravity", "omp", "opencode", "claude"},
			MaxTurnChars: 4000,
		},
	}
}

func Validate(cfg AppConfig) error {
	if cfg.Skills.OnUninstall != "materialize" && cfg.Skills.OnUninstall != "unlink" {
		return fmt.Errorf("skills.on_uninstall must be 'materialize' or 'unlink', got %q", cfg.Skills.OnUninstall)
	}
	isAuto, list := cfg.Agents.TargetList()
	if !isAuto {
		for _, a := range list {
			if !slices.Contains(ValidAgents, a) {
				return fmt.Errorf("unknown agent in agents.targets: %q", a)
			}
		}
	}
	if cfg.Sessions.MaxTurnChars <= 0 {
		return fmt.Errorf("sessions.max_turn_chars must be > 0")
	}
	validSources := []string{"antigravity", "omp", "opencode", "claude"}
	for _, src := range cfg.Sessions.Sources {
		if !slices.Contains(validSources, src) {
			return fmt.Errorf("unknown session source: %q", src)
		}
	}
	return nil
}

func Load(env *RuntimeEnv) (AppConfig, error) {
	return LoadFile(env.ConfigFile())
}

func LoadFile(path string) (AppConfig, error) {
	cfg := DefaultConfig()
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return cfg, err
	}
	// Decode cleanly; unknown legacy v1 sections like [embedding] are ignored automatically.
	if _, err := toml.Decode(string(b), &cfg); err != nil {
		return cfg, fmt.Errorf("parse %s: %w", path, err)
	}
	// Normalize targets if decoded as []any
	isAuto, list := cfg.Agents.TargetList()
	if isAuto {
		cfg.Agents.Targets = "auto"
	} else {
		cfg.Agents.Targets = list
	}
	cfg.Skills.OnUninstall = strings.TrimSpace(strings.ToLower(cfg.Skills.OnUninstall))
	if cfg.Skills.OnUninstall == "" {
		cfg.Skills.OnUninstall = "materialize"
	}
	if cfg.Sessions.MaxTurnChars == 0 {
		cfg.Sessions.MaxTurnChars = 4000
	}
	if cfg.Sessions.Sources == nil {
		cfg.Sessions.Sources = []string{"antigravity", "omp", "opencode", "claude"}
	}
	if err := Validate(cfg); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func RenderTOML(cfg AppConfig) (string, error) {
	if err := Validate(cfg); err != nil {
		return "", err
	}
	isAuto, list := cfg.Agents.TargetList()
	var targetsVal string
	if isAuto {
		targetsVal = `"auto"`
	} else {
		quoted := make([]string, len(list))
		for i, a := range list {
			quoted[i] = strconv.Quote(a)
		}
		targetsVal = "[" + strings.Join(quoted, ", ") + "]"
	}
	srcQuoted := make([]string, len(cfg.Sessions.Sources))
	for i, s := range cfg.Sessions.Sources {
		srcQuoted[i] = strconv.Quote(s)
	}
	lines := []string{
		"# Agent Brain v2 configuration (managed by `agent-brain config` & `agent-brain doctor --fix`)",
		"",
		"[storage]",
		fmt.Sprintf("data_dir = %s", strconv.Quote(cfg.Storage.DataDir)),
		"",
		"[agents]",
		fmt.Sprintf("targets = %s", targetsVal),
		fmt.Sprintf("hooks = %t", cfg.Agents.Hooks),
		fmt.Sprintf("rules = %t", cfg.Agents.Rules),
		fmt.Sprintf("disable_omp_builtin_memory = %t", cfg.Agents.DisableOMPBuiltinMemory),
		"",
		"[skills]",
		fmt.Sprintf("on_uninstall = %s", strconv.Quote(cfg.Skills.OnUninstall)),
		"",
		"[sessions]",
		fmt.Sprintf("index_enabled = %t", cfg.Sessions.IndexEnabled),
		fmt.Sprintf("sources = [%s]", strings.Join(srcQuoted, ", ")),
		fmt.Sprintf("max_turn_chars = %d", cfg.Sessions.MaxTurnChars),
		"",
	}
	return strings.Join(lines, "\n"), nil
}

func Save(cfg AppConfig, env *RuntimeEnv, dryRun bool) (string, error) {
	path := env.ConfigFile()
	rendered, err := RenderTOML(cfg)
	if err != nil {
		return path, err
	}
	if !dryRun {
		if err := WriteFileAtomic(path, []byte(rendered), 0o600); err != nil {
			return path, err
		}
	}
	return path, nil
}

func ParseBool(raw string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true, nil
	case "0", "false", "no", "off":
		return false, nil
	default:
		return false, fmt.Errorf("invalid boolean value: %q", raw)
	}
}

func SetValues(cfg AppConfig, assignments []string) (AppConfig, error) {
	if len(assignments) == 0 {
		return cfg, fmt.Errorf("provide at least one key=value assignment")
	}
	for _, item := range assignments {
		k, v, ok := strings.Cut(item, "=")
		if !ok {
			return cfg, fmt.Errorf("expected key=value, got %q", item)
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		switch k {
		case "storage.data_dir":
			cfg.Storage.DataDir = v
		case "agents.targets":
			if strings.EqualFold(v, "auto") {
				cfg.Agents.Targets = "auto"
			} else {
				var out []string
				for _, part := range strings.Split(strings.Trim(v, "[]"), ",") {
					part = strings.TrimSpace(strings.Trim(part, `"'`))
					if part != "" {
						out = append(out, strings.ToLower(part))
					}
				}
				cfg.Agents.Targets = out
			}
		case "agents.hooks":
			b, err := ParseBool(v)
			if err != nil {
				return cfg, err
			}
			cfg.Agents.Hooks = b
		case "agents.rules":
			b, err := ParseBool(v)
			if err != nil {
				return cfg, err
			}
			cfg.Agents.Rules = b
		case "agents.disable_omp_builtin_memory":
			b, err := ParseBool(v)
			if err != nil {
				return cfg, err
			}
			cfg.Agents.DisableOMPBuiltinMemory = b
		case "skills.on_uninstall":
			cfg.Skills.OnUninstall = strings.ToLower(v)
		case "sessions.index_enabled":
			b, err := ParseBool(v)
			if err != nil {
				return cfg, err
			}
			cfg.Sessions.IndexEnabled = b
		case "sessions.sources":
			var out []string
			for _, part := range strings.Split(strings.Trim(v, "[]"), ",") {
				part = strings.TrimSpace(strings.Trim(part, `"'`))
				if part != "" {
					out = append(out, strings.ToLower(part))
				}
			}
			cfg.Sessions.Sources = out
		case "sessions.max_turn_chars":
			n, err := strconv.Atoi(v)
			if err != nil {
				return cfg, err
			}
			cfg.Sessions.MaxTurnChars = n
		default:
			return cfg, fmt.Errorf("unknown config key: %q", k)
		}
	}
	if err := Validate(cfg); err != nil {
		return cfg, err
	}
	return cfg, nil
}
