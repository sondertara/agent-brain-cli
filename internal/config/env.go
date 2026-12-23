package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const Version = "2.0.0"

var ValidAgents = []string{"antigravity", "claude", "omp", "opencode", "cursor", "codex"}

// RuntimeEnv encapsulates XDG paths and environment overrides for clean hermetic testing.
type RuntimeEnv struct {
	Home       string
	ConfigHome string
	DataHome   string
	StateHome  string
	BinDir     string
	CLIBin     string
	Environ    map[string]string
}

func FromSystem() *RuntimeEnv {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = os.Getenv("HOME")
	}
	envMap := make(map[string]string)
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok {
			envMap[k] = v
		}
	}
	xdg := func(key, fallback string) string {
		if v := strings.TrimSpace(envMap[key]); v != "" {
			return ExpandPath(v, home)
		}
		return filepath.Join(home, fallback)
	}
	binDir := filepath.Join(home, ".local", "bin")
	cliBin := filepath.Join(binDir, "agent-brain")
	if self, err := os.Executable(); err == nil && self != "" {
		if abs, err := filepath.Abs(self); err == nil {
			// Prefer ~/.local/bin/agent-brain if it exists; otherwise keep default path
			if _, err := os.Stat(cliBin); err != nil && strings.HasSuffix(abs, "agent-brain") {
				cliBin = abs
			}
		}
	}
	return &RuntimeEnv{
		Home:       home,
		ConfigHome: xdg("XDG_CONFIG_HOME", ".config"),
		DataHome:   xdg("XDG_DATA_HOME", filepath.Join(".local", "share")),
		StateHome:  xdg("XDG_STATE_HOME", filepath.Join(".local", "state")),
		BinDir:     binDir,
		CLIBin:     cliBin,
		Environ:    envMap,
	}
}

func ForRoot(root string) *RuntimeEnv {
	abs, _ := filepath.Abs(root)
	binDir := filepath.Join(abs, ".local", "bin")
	return &RuntimeEnv{
		Home:       abs,
		ConfigHome: filepath.Join(abs, ".config"),
		DataHome:   filepath.Join(abs, ".local", "share"),
		StateHome:  filepath.Join(abs, ".local", "state"),
		BinDir:     binDir,
		CLIBin:     filepath.Join(binDir, "agent-brain"),
		Environ:    map[string]string{"HOME": abs},
	}
}

func (e *RuntimeEnv) ConfigDir() string  { return filepath.Join(e.ConfigHome, "agent-brain") }
func (e *RuntimeEnv) ConfigFile() string { return filepath.Join(e.ConfigDir(), "config.toml") }
func (e *RuntimeEnv) EnvFile() string    { return filepath.Join(e.ConfigDir(), "env") }
func (e *RuntimeEnv) AppDataDir() string { return filepath.Join(e.DataHome, "agent-brain") }
func (e *RuntimeEnv) BuiltinSkillsDir() string {
	return filepath.Join(e.AppDataDir(), "builtin-skills")
}
func (e *RuntimeEnv) StateDir() string     { return filepath.Join(e.StateHome, "agent-brain") }
func (e *RuntimeEnv) StateFile() string    { return filepath.Join(e.StateDir(), "state.json") }
func (e *RuntimeEnv) ProjectsFile() string { return filepath.Join(e.StateDir(), "projects.json") }
func (e *RuntimeEnv) BackupDir() string    { return filepath.Join(e.StateDir(), "backups") }
func (e *RuntimeEnv) IndexDBFile() string  { return filepath.Join(e.StateDir(), "index.db") }

func (e *RuntimeEnv) ExpandPath(raw string) string {
	return ExpandPath(raw, e.Home)
}

func (e *RuntimeEnv) Which(cmd string) string {
	if p := e.Environ["PATH"]; p != "" {
		for _, dir := range filepath.SplitList(p) {
			if dir == "" {
				continue
			}
			cand := filepath.Join(dir, cmd)
			if st, err := os.Stat(cand); err == nil && !st.IsDir() && (st.Mode()&0o111) != 0 {
				return cand
			}
		}
		return ""
	}
	if p, err := exec.LookPath(cmd); err == nil {
		return p
	}
	return ""
}

func ExpandPath(raw, home string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if raw == "~" {
		return home
	}
	if strings.HasPrefix(raw, "~/") {
		return filepath.Join(home, raw[2:])
	}
	return raw
}

func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func WriteJSONAtomic(path string, v any, perm os.FileMode) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return err
	}
	return WriteFileAtomic(path, buf.Bytes(), perm)
}

func ReadJSONMap(path string) (map[string]any, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]any{}, nil
		}
		return nil, err
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return map[string]any{}, nil
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]any{}
	}
	return out, nil
}

// StripJSONC strips // line comments, /* */ block comments, and trailing commas
// while preserving string literals intact (e.g. URLs like https://...).
func StripJSONC(raw string) string {
	var out strings.Builder
	n := len(raw)
	inStr := false
	for i := 0; i < n; {
		ch := raw[i]
		if inStr {
			out.WriteByte(ch)
			if ch == '\\' && i+1 < n {
				out.WriteByte(raw[i+1])
				i += 2
				continue
			}
			if ch == '"' {
				inStr = false
			}
			i++
			continue
		}
		if ch == '"' {
			inStr = true
			out.WriteByte(ch)
			i++
			continue
		}
		if ch == '/' && i+1 < n && raw[i+1] == '/' {
			i += 2
			for i < n && raw[i] != '\n' && raw[i] != '\r' {
				i++
			}
			continue
		}
		if ch == '/' && i+1 < n && raw[i+1] == '*' {
			i += 2
			for i+1 < n && !(raw[i] == '*' && raw[i+1] == '/') {
				i++
			}
			if i+1 < n {
				i += 2
			} else {
				i = n
			}
			continue
		}
		out.WriteByte(ch)
		i++
	}
	s := out.String()
	var res strings.Builder
	m := len(s)
	inStr = false
	for i := 0; i < m; {
		ch := s[i]
		if inStr {
			res.WriteByte(ch)
			if ch == '\\' && i+1 < m {
				res.WriteByte(s[i+1])
				i += 2
				continue
			}
			if ch == '"' {
				inStr = false
			}
			i++
			continue
		}
		if ch == '"' {
			inStr = true
			res.WriteByte(ch)
			i++
			continue
		}
		if ch == ',' {
			j := i + 1
			for j < m && (s[j] == ' ' || s[j] == '\t' || s[j] == '\r' || s[j] == '\n') {
				j++
			}
			if j < m && (s[j] == '}' || s[j] == ']') {
				i++
				continue
			}
		}
		res.WriteByte(ch)
		i++
	}
	return res.String()
}

func ReadJSONCMap(path string) (map[string]any, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]any{}, nil
		}
		return nil, err
	}
	clean := strings.TrimSpace(StripJSONC(string(b)))
	if clean == "" {
		return map[string]any{}, nil
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(clean), &out); err != nil {
		return nil, fmt.Errorf("parse JSONC %s: %w", path, err)
	}
	if out == nil {
		out = map[string]any{}
	}
	return out, nil
}
