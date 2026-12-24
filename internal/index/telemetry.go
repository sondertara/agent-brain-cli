package index

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// SessionTelemetry stores lightweight structured action telemetry per L2 session
// without bloating FTS5 with bulky tool outputs.
type SessionTelemetry struct {
	SkillsLoaded    []string `json:"skills_loaded,omitempty"`
	CmdStems        []string `json:"cmd_stems,omitempty"`
	EditedDirs      []string `json:"edited_dirs,omitempty"`
	ToolErrors      int      `json:"tool_errors,omitempty"`
	PostSkillErrors []string `json:"post_skill_errors,omitempty"`
}

const (
	maxTelemetryCmdStems   = 40
	maxTelemetryEditedDirs = 30
	maxTelemetrySkills     = 30
	postSkillErrorWindow   = 6
	maxNormalSessionSkills = 5
)

var (
	skillURIRefRe  = regexp.MustCompile(`skill://([a-zA-Z0-9._-]+)`)
	skillPathRefRe = regexp.MustCompile(`/skills/([a-zA-Z0-9._-]+)/SKILL\.md\b`)
	builtinSkillRe = regexp.MustCompile(`/builtin-skills/([a-zA-Z0-9._-]+)/SKILL\.md\b`)
	envAssignRe    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	bareSkillIDRe  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{1,63}$`)
)

type telemetryCollector struct {
	skillOrder    []string
	skillSet      map[string]bool
	skillLoadStep map[string]int
	opStep        int
	cmdOrder      []string
	cmdSet        map[string]bool
	editOrder     []string
	editSet       map[string]bool
	toolErrors    int
	postErrSet    map[string]bool
	postErrOrd    []string
}

func newTelemetryCollector() *telemetryCollector {
	return &telemetryCollector{
		skillSet:      make(map[string]bool),
		skillLoadStep: make(map[string]int),
		cmdSet:        make(map[string]bool),
		editSet:       make(map[string]bool),
		postErrSet:    make(map[string]bool),
	}
}

func (tc *telemetryCollector) addSkill(slug string) {
	slug = strings.TrimSpace(strings.ToLower(slug))
	if slug == "" || !bareSkillIDRe.MatchString(slug) {
		return
	}
	if !tc.skillSet[slug] {
		if len(tc.skillOrder) >= maxTelemetrySkills {
			return
		}
		tc.skillSet[slug] = true
		tc.skillOrder = append(tc.skillOrder, slug)
	}
	// Refresh active step window when a skill is loaded or re-read.
	tc.skillLoadStep[slug] = tc.opStep
}

// RecordSkillRef inspects a file path or skill:// URI and records real skill loads.
// Bare filenames (e.g. "go.mod" passed to a read tool) are intentionally ignored.
func (tc *telemetryCollector) RecordSkillRef(raw string) {
	s := strings.TrimSpace(strings.ReplaceAll(raw, `\`, "/"))
	if s == "" {
		return
	}
	if m := skillURIRefRe.FindStringSubmatch(s); m != nil {
		tc.addSkill(m[1])
		return
	}
	// Ignore host IDE builtin/plugin skills so telemetry tracks user/vault/project skills cleanly.
	if strings.Contains(s, "/antigravity/builtin/skills/") || strings.Contains(s, "/config/plugins/") {
		return
	}
	if m := builtinSkillRe.FindStringSubmatch(s); m != nil {
		tc.addSkill(m[1])
		return
	}
	if m := skillPathRefRe.FindStringSubmatch(s); m != nil {
		if strings.Contains(s, "/.agents/skills/") ||
			strings.Contains(s, "/.claude/skills/") ||
			strings.Contains(s, "/opencode/skills/") ||
			strings.Contains(s, "/agent-brain/skills/") ||
			strings.Contains(s, "/.cursor/skills/") {
			tc.addSkill(m[1])
		}
	}
}

// RecordSkillID records a bare skill identifier from a dedicated Skill invocation tool.
func (tc *telemetryCollector) RecordSkillID(id string) {
	s := strings.TrimSpace(strings.ReplaceAll(id, `\`, "/"))
	if s == "" {
		return
	}
	if strings.Contains(s, "/") || strings.Contains(s, ":") {
		tc.RecordSkillRef(s)
		return
	}
	if bareSkillIDRe.MatchString(s) {
		tc.addSkill(s)
	}
}

// RecordShellCommand extracts open-vocabulary normalized command stems from a shell command string.
func (tc *telemetryCollector) RecordShellCommand(cmdLine string) {
	stems := ExtractCommandStems(cmdLine)
	if len(stems) == 0 {
		return
	}
	tc.opStep++
	for _, stem := range stems {
		if tc.cmdSet[stem] || len(tc.cmdOrder) >= maxTelemetryCmdStems {
			continue
		}
		tc.cmdSet[stem] = true
		tc.cmdOrder = append(tc.cmdOrder, stem)
	}
}

// RecordEditPath records a compact parent/file marker for edited files.
func (tc *telemetryCollector) RecordEditPath(raw string) {
	p := strings.TrimSpace(strings.ReplaceAll(raw, `\`, "/"))
	if p == "" || strings.HasPrefix(p, "/tmp/") || strings.HasPrefix(p, "xd://") {
		return
	}
	base := filepath.Base(p)
	dir := filepath.Base(filepath.Dir(p))
	if base == "" || base == "." || base == "/" {
		return
	}
	tc.opStep++
	entry := base
	if dir != "" && dir != "." && dir != "/" {
		entry = dir + "/" + base
	}
	if tc.editSet[entry] || len(tc.editOrder) >= maxTelemetryEditedDirs {
		return
	}
	tc.editSet[entry] = true
	tc.editOrder = append(tc.editOrder, entry)
}

// RecordError records a tool/command error and attributes it only to skills loaded
// within the last postSkillErrorWindow operational steps.
func (tc *telemetryCollector) RecordError() {
	tc.toolErrors++
	for _, sk := range tc.skillOrder {
		loadStep, ok := tc.skillLoadStep[sk]
		if !ok || (tc.opStep-loadStep) > postSkillErrorWindow {
			continue
		}
		if !tc.postErrSet[sk] {
			tc.postErrSet[sk] = true
			tc.postErrOrd = append(tc.postErrOrd, sk)
		}
	}
}

func (tc *telemetryCollector) Build() SessionTelemetry {
	sort.Strings(tc.skillOrder)
	sort.Strings(tc.cmdOrder)
	sort.Strings(tc.editOrder)
	postErrs := tc.postErrOrd
	if len(tc.skillOrder) > maxNormalSessionSkills {
		// Suppress attribution for bulk skill-audit/triage sessions.
		postErrs = nil
	} else {
		sort.Strings(postErrs)
	}
	return SessionTelemetry{
		SkillsLoaded:    tc.skillOrder,
		CmdStems:        tc.cmdOrder,
		EditedDirs:      tc.editOrder,
		ToolErrors:      tc.toolErrors,
		PostSkillErrors: postErrs,
	}
}

// unquoteMaybeJSON decodes Antigravity transcript args which are often JSON-encoded strings.
func unquoteMaybeJSON(v any) string {
	s, ok := v.(string)
	if !ok {
		return ""
	}
	trimmed := strings.TrimSpace(s)
	if len(trimmed) >= 2 && trimmed[0] == '"' && trimmed[len(trimmed)-1] == '"' {
		var out string
		if json.Unmarshal([]byte(trimmed), &out) == nil {
			return out
		}
	}
	return s
}

func parseMapSliceMaybeJSON(v any) []map[string]any {
	switch arr := v.(type) {
	case []any:
		out := make([]map[string]any, 0, len(arr))
		for _, it := range arr {
			if m, ok := it.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	case string:
		trimmed := strings.TrimSpace(arr)
		var out []map[string]any
		if strings.HasPrefix(trimmed, "[") && json.Unmarshal([]byte(trimmed), &out) == nil {
			return out
		}
		// Sometimes double-encoded as a JSON string containing a JSON array.
		var inner string
		if strings.HasPrefix(trimmed, `"`) && json.Unmarshal([]byte(trimmed), &inner) == nil {
			if json.Unmarshal([]byte(inner), &out) == nil {
				return out
			}
		}
	}
	return nil
}

// ExtractCommandStems extracts open-vocabulary normalized command stems from a shell command line.
// Heredoc bodies are stripped before splitting so inline scripts do not pollute command stems.
func ExtractCommandStems(cmdLine string) []string {
	if strings.TrimSpace(cmdLine) == "" {
		return nil
	}
	// Strip heredoc bodies: truncate at first unquoted `<<` token.
	cmdLine = stripHeredocTail(cmdLine)
	segments := splitShellSegments(cmdLine)

	seen := make(map[string]bool)
	var out []string
	for _, seg := range segments {
		stem := normalizeCommandSegment(seg)
		if stem == "" || seen[stem] {
			continue
		}
		seen[stem] = true
		out = append(out, stem)
		if len(out) >= 16 {
			break
		}
	}
	return out
}

func stripHeredocTail(s string) string {
	// Cut at the first `<<` outside single/double quotes (avoids `<<'EOF'\npython code...`).
	inSingle, inDouble := false, false
	for i := 0; i < len(s)-1; i++ {
		ch := s[i]
		if ch == '\\' && !inSingle && i+1 < len(s) {
			i++
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
		} else if ch == '"' && !inSingle {
			inDouble = !inDouble
		} else if !inSingle && !inDouble && ch == '<' && s[i+1] == '<' {
			// Skip bash herestring `<<<` (just check same line).
			if i+2 < len(s) && s[i+2] == '<' {
				i += 2
				continue
			}
			return s[:i]
		}
	}
	return s
}

func splitShellSegments(s string) []string {
	var parts []string
	var cur strings.Builder
	inSingle, inDouble := false, false
	flush := func() {
		if t := strings.TrimSpace(cur.String()); t != "" {
			parts = append(parts, t)
		}
		cur.Reset()
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch == '\\' && !inSingle && i+1 < len(s) {
			cur.WriteByte(ch)
			i++
			cur.WriteByte(s[i])
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			cur.WriteByte(ch)
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			cur.WriteByte(ch)
			continue
		}
		if !inSingle && !inDouble {
			if ch == '\n' || ch == ';' || ch == '|' {
				flush()
				if ch == '|' && i+1 < len(s) && s[i+1] == '|' {
					i++
				}
				continue
			}
			if ch == '&' && i+1 < len(s) && s[i+1] == '&' {
				flush()
				i++
				continue
			}
		}
		cur.WriteByte(ch)
	}
	flush()
	return parts
}

func tokenizeShellWords(seg string) []string {
	var words []string
	var cur strings.Builder
	inSingle, inDouble := false, false
	flush := func() {
		if cur.Len() > 0 {
			words = append(words, cur.String())
			cur.Reset()
		}
	}
	for i := 0; i < len(seg); i++ {
		ch := seg[i]
		if ch == '\\' && !inSingle && i+1 < len(seg) {
			i++
			cur.WriteByte(seg[i])
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			continue
		}
		if !inSingle && !inDouble && (ch == ' ' || ch == '\t' || ch == '\r') {
			flush()
			continue
		}
		cur.WriteByte(ch)
	}
	flush()
	return words
}

var (
	wrapperCmds = map[string]bool{
		"sudo": true, "pkexec": true, "nohup": true, "time": true,
		"env": true, "command": true, "builtin": true, "nice": true,
		"ionice": true, "stdbuf": true,
	}
	shellKeywords = map[string]bool{
		"if": true, "then": true, "else": true, "elif": true, "fi": true,
		"for": true, "in": true, "do": true, "done": true, "while": true,
		"until": true, "case": true, "esac": true, "{": true, "}": true,
		"!": true, "[": true, "[[": true, "test": true, "function": true,
	}
	noiseCmds = map[string]bool{
		"cd": true, "ls": true, "ll": true, "la": true, "pwd": true,
		"echo": true, "printf": true, "cat": true, "head": true, "tail": true,
		"wc": true, "grep": true, "egrep": true, "fgrep": true, "rg": true,
		"find": true, "fd": true, "which": true, "whereis": true, "type": true,
		"stat": true, "file": true, "du": true, "df": true, "free": true,
		"uname": true, "whoami": true, "id": true, "hostname": true, "date": true,
		"true": true, "false": true, "sleep": true, "mkdir": true, "rmdir": true,
		"rm": true, "cp": true, "mv": true, "chmod": true, "chown": true,
		"ln": true, "touch": true, "readlink": true, "realpath": true,
		"basename": true, "dirname": true, "ps": true, "pgrep": true, "pkill": true,
		"kill": true, "killall": true, "ss": true, "lsof": true, "netstat": true,
		"jq": true, "sed": true, "awk": true, "sort": true, "uniq": true,
		"tr": true, "cut": true, "paste": true, "xargs": true, "tee": true,
		"yes": true, "clear": true, "unset": true, "export": true, "source": true,
		".": true, "eval": true, "exec": true, "exit": true, "return": true,
		"set": true, "shopt": true, "ulimit": true, "umask": true, "wait": true,
		"curl": true, "wget": true, "less": true, "more": true, "diff": true,
		"cmp": true, "md5sum": true, "sha256sum": true, "tar": true, "unzip": true,
		"zip": true, "gzip": true, "gunzip": true, "tree": true, "strings": true,
		"nl": true, "seq": true, "expr": true, "hexdump": true, "od": true,
		"envsubst": true, "read": true, "shift": true, "local": true, "declare": true,
		"break": true, "continue": true, "trap": true, "hash": true, "alias": true,
		"unalias": true, "nproc": true, "lsblk": true, "uptime": true, "dmesg": true,
		"findmnt": true, "bootctl": true, "journalctl": true, "lsmod": true,
		"lspci": true, "lsusb": true, "base64": true, "xxd": true, "shasum": true,
		"tput": true, "stty": true, "dpkg": true, "rpm": true, "ldd": true,
		"nm": true, "pkg-config": true,
	}
	routineGitSubcmds = map[string]bool{
		"status": true, "diff": true, "log": true, "show": true, "add": true,
		"commit": true, "push": true, "pull": true, "fetch": true, "checkout": true,
		"switch": true, "branch": true, "merge": true, "rebase": true, "reset": true,
		"stash": true, "rev-parse": true, "remote": true, "config": true, "init": true,
		"clone": true, "clean": true, "restore": true, "ls-files": true,
		"check-ignore": true, "describe": true, "shortlog": true, "blame": true,
		"rm": true, "mv": true, "grep": true, "cat-file": true, "ls-tree": true,
	}
	inlineInterpreters = map[string]bool{
		"python": true, "node": true, "bash": true, "sh": true,
		"zsh": true, "perl": true, "ruby": true,
	}
)

func normalizeCommandSegment(seg string) string {
	seg = strings.TrimSpace(seg)
	if seg == "" || strings.HasPrefix(seg, "#") {
		return ""
	}
	words := tokenizeShellWords(seg)
	if len(words) == 0 {
		return ""
	}

	i := 0
	for i < len(words) {
		w := words[i]
		if envAssignRe.MatchString(w) || shellKeywords[w] {
			i++
			continue
		}
		base := filepath.Base(w)
		if wrapperCmds[base] {
			i++
			// Skip wrapper flags like `-u root`, `-n 10`, `--unset=foo`.
			for i < len(words) && strings.HasPrefix(words[i], "-") {
				flag := words[i]
				i++
				if (flag == "-u" || flag == "-g" || flag == "-C" || flag == "-n" || flag == "-c" || flag == "-o") && i < len(words) && !strings.HasPrefix(words[i], "-") {
					i++
				}
			}
			continue
		}
		if base == "timeout" {
			i++
			for i < len(words) && strings.HasPrefix(words[i], "-") {
				i++
			}
			if i < len(words) {
				i++ // skip duration arg
			}
			continue
		}
		break
	}
	if i >= len(words) {
		return ""
	}

	rawProg := strings.ReplaceAll(words[i], `\`, "/")
	// Skip pure redirections, variable expansions, or subshells.
	if strings.HasPrefix(rawProg, "$") || strings.HasPrefix(rawProg, "(") || strings.HasPrefix(rawProg, ">") || strings.HasPrefix(rawProg, "<") {
		return ""
	}

	args := words[i+1:]
	isRelScript := strings.HasPrefix(rawProg, "./") || strings.HasPrefix(rawProg, "scripts/") || strings.HasPrefix(rawProg, "bin/")
	var prog string
	if isRelScript {
		clean := filepath.ToSlash(filepath.Clean(rawProg))
		if strings.HasPrefix(clean, "scripts/") {
			prog = "./scripts/" + filepath.Base(clean)
		} else {
			prog = "./" + filepath.Base(clean)
		}
	} else {
		prog = strings.ToLower(filepath.Base(rawProg))
		if prog == "python3" || strings.HasPrefix(prog, "python3.") {
			prog = "python"
		}
	}

	if prog == "" || prog == "." || prog == "./" || noiseCmds[prog] {
		return ""
	}
	if !isRelScript && (len(prog) < 2 || !regexp.MustCompile(`^[a-z0-9][a-z0-9._+-]*$`).MatchString(prog)) {
		return ""
	}

	arg1, arg2 := firstTwoArgs(args)

	// Skip inline one-off interpreter invocations (`python -c`, `node -e`, `python -`).
	if inlineInterpreters[prog] {
		if arg1 == "" || arg1 == "-c" || arg1 == "-e" || arg1 == "-" || strings.HasPrefix(arg1, "<") || strings.HasPrefix(arg1, "-") && arg1 != "-m" {
			return ""
		}
		if prog == "python" && arg1 == "-m" && arg2 != "" {
			return "python -m " + strings.ToLower(arg2)
		}
		if strings.HasSuffix(arg1, ".py") || strings.HasSuffix(arg1, ".sh") || strings.HasSuffix(arg1, ".mjs") || strings.HasSuffix(arg1, ".js") {
			return prog + " " + filepath.Base(arg1)
		}
		return ""
	}

	// Skip routine git plumbing/navigation; keep workflow subcommands.
	if prog == "git" {
		// Handle `git -C <dir> <subcmd>`.
		sub := gitSubcommand(args)
		if sub == "" || routineGitSubcmds[sub] {
			return ""
		}
		return "git " + sub
	}

	// Special normalized forms for multi-word CLI verbs.
	switch prog {
	case "npm", "pnpm", "yarn", "bun":
		if arg1 == "run" && arg2 != "" && !strings.HasPrefix(arg2, "-") {
			return prog + " run " + arg2
		}
		if arg1 != "" && !strings.HasPrefix(arg1, "-") && !strings.Contains(arg1, "/") {
			return prog + " " + arg1
		}
		return ""
	case "uv":
		if arg1 == "run" && arg2 != "" {
			return "uv run " + filepath.Base(arg2)
		}
		if arg1 != "" && !strings.HasPrefix(arg1, "-") {
			return "uv " + arg1
		}
		return ""
	case "systemctl":
		sub := firstPositional(args)
		switch sub {
		case "", "status", "is-active", "is-enabled", "list-units", "list-unit-files", "show", "cat":
			return ""
		}
		if hasFlag(args, "--user") {
			return "systemctl --user " + sub
		}
		return "systemctl " + sub
	case "docker":
		if arg1 == "compose" && arg2 != "" && !strings.HasPrefix(arg2, "-") {
			return "docker compose " + arg2
		}
	case "cmake":
		if hasFlag(args, "--build") {
			return "cmake --build"
		}
		return "cmake"
	case "objdump":
		if hasFlag(args, "-T") {
			return "objdump -T"
		}
		return ""
	case "readelf":
		if hasFlag(args, "-d") || hasFlag(args, "-V") || hasFlag(args, "-s") {
			return "readelf"
		}
		return ""
	}

	if isRelScript {
		if prog == "./gradlew" || prog == "./mvnw" {
			if task := firstPositional(args); task != "" {
				if len(task) > 24 {
					task = task[:24]
				}
				return prog + " " + task
			}
		}
		return prog
	}

	// Open-vocabulary default: `<prog> <subcmd>` when arg1 is a clean verb token.
	if arg1 != "" && !strings.HasPrefix(arg1, "-") && !strings.Contains(arg1, "/") &&
		!strings.Contains(arg1, "=") && !strings.Contains(arg1, ":") &&
		!strings.Contains(arg1, "$") && len(arg1) <= 24 &&
		regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]*$`).MatchString(arg1) {
		return prog + " " + strings.ToLower(arg1)
	}
	return prog
}

func firstTwoArgs(args []string) (string, string) {
	if len(args) == 0 {
		return "", ""
	}
	if len(args) == 1 {
		return args[0], ""
	}
	return args[0], args[1]
}

func hasFlag(args []string, flag string) bool {
	for _, a := range args {
		if a == flag || strings.HasPrefix(a, flag+"=") {
			return true
		}
	}
	return false
}

func firstPositional(args []string) string {
	for _, a := range args {
		if strings.HasPrefix(a, "-") || strings.Contains(a, "=") {
			continue
		}
		return a
	}
	return ""
}

func gitSubcommand(args []string) string {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "-C" || a == "-c" || a == "--git-dir" || a == "--work-tree" {
			i++
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		return strings.ToLower(a)
	}
	return ""
}

// --- Read-only query helpers used by internal/harvest & internal/brief ---

// HarvestSession holds session metadata, telemetry, and turns for deterministic consolidation.
type HarvestSession struct {
	SessionID   string
	Agent       string
	Title       string
	CWD         string
	ProjectSlug string
	UpdatedAt   string
	TurnCount   int
	Telemetry   SessionTelemetry
	Turns       []SessionTurnView
}

// WatermarkCounts summarizes unreviewed session accumulation for the dual-gate nudge.
type WatermarkCounts struct {
	UnreviewedSessions int
	OldestUnreviewed   string
	NewestSession      string
	TotalSessions      int
}

// QueryWatermarkCounts returns counts of substantive sessions (turn_count >= 4) since `sinceISO`.
func (s *Store) QueryWatermarkCounts(sinceISO string) WatermarkCounts {
	var wc WatermarkCounts
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE turn_count >= 4`).Scan(&wc.TotalSessions)
	if sinceISO != "" {
		_ = s.db.QueryRow(
			`SELECT COUNT(*), COALESCE(MIN(updated_at), ''), COALESCE(MAX(updated_at), '') FROM sessions WHERE turn_count >= 4 AND updated_at > ?`,
			sinceISO,
		).Scan(&wc.UnreviewedSessions, &wc.OldestUnreviewed, &wc.NewestSession)
	} else {
		_ = s.db.QueryRow(
			`SELECT COUNT(*), COALESCE(MIN(updated_at), ''), COALESCE(MAX(updated_at), '') FROM sessions WHERE turn_count >= 4 AND updated_at != ''`,
		).Scan(&wc.UnreviewedSessions, &wc.OldestUnreviewed, &wc.NewestSession)
	}
	return wc
}

// ListSessionsForHarvest loads sessions, telemetry, and user/assistant turns updated at or after `sinceISO`.
func (s *Store) ListSessionsForHarvest(sinceISO, projectFilter, excludeSessionID string) ([]HarvestSession, error) {
	q := `
		SELECT s.session_id, s.agent, s.title, s.cwd, s.project_slug, s.updated_at, s.turn_count,
		       COALESCE(t.skills_loaded, '[]'), COALESCE(t.cmd_stems, '[]'), COALESCE(t.edited_dirs, '[]'),
		       COALESCE(t.tool_errors, 0), COALESCE(t.post_skill_errors, '[]')
		FROM sessions s
		LEFT JOIN session_telemetry t ON t.session_id = s.session_id
		WHERE s.turn_count >= 2`
	var args []any
	if sinceISO != "" {
		q += ` AND s.updated_at >= ?`
		args = append(args, sinceISO)
	}
	if projectFilter != "" {
		q += ` AND s.project_slug = ?`
		args = append(args, projectFilter)
	}
	if excludeSessionID != "" {
		q += ` AND s.session_id != ?`
		args = append(args, excludeSessionID)
	}
	q += ` ORDER BY s.updated_at DESC`

	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var sessions []HarvestSession
	idxByID := make(map[string]int)
	for rows.Next() {
		var hs HarvestSession
		var skJSON, cmdJSON, edJSON, peJSON string
		if rows.Scan(
			&hs.SessionID, &hs.Agent, &hs.Title, &hs.CWD, &hs.ProjectSlug, &hs.UpdatedAt, &hs.TurnCount,
			&skJSON, &cmdJSON, &edJSON, &hs.Telemetry.ToolErrors, &peJSON,
		) != nil {
			continue
		}
		_ = json.Unmarshal([]byte(skJSON), &hs.Telemetry.SkillsLoaded)
		_ = json.Unmarshal([]byte(cmdJSON), &hs.Telemetry.CmdStems)
		_ = json.Unmarshal([]byte(edJSON), &hs.Telemetry.EditedDirs)
		_ = json.Unmarshal([]byte(peJSON), &hs.Telemetry.PostSkillErrors)
		idxByID[hs.SessionID] = len(sessions)
		sessions = append(sessions, hs)
	}
	if len(sessions) == 0 {
		return nil, nil
	}

	tq := `
		SELECT st.session_id, st.turn_idx, st.role, st.created_at, st.content
		FROM session_turns st
		JOIN sessions s ON s.session_id = st.session_id
		WHERE s.turn_count >= 2`
	var targs []any
	if sinceISO != "" {
		tq += ` AND s.updated_at >= ?`
		targs = append(targs, sinceISO)
	}
	if projectFilter != "" {
		tq += ` AND s.project_slug = ?`
		targs = append(targs, projectFilter)
	}
	tq += ` ORDER BY st.session_id, st.turn_idx`

	trows, err := s.db.Query(tq, targs...)
	if err != nil {
		return sessions, nil
	}
	defer trows.Close()

	for trows.Next() {
		var sid string
		var tv SessionTurnView
		if trows.Scan(&sid, &tv.TurnIdx, &tv.Role, &tv.CreatedAt, &tv.Content) != nil {
			continue
		}
		if idx, ok := idxByID[sid]; ok {
			sessions[idx].Turns = append(sessions[idx].Turns, tv)
		}
	}
	return sessions, nil
}

// ListAllSkillLoads counts how many distinct indexed L2 sessions loaded each skill.
func (s *Store) ListAllSkillLoads() (counts map[string]int, totalSessions int) {
	counts = make(map[string]int)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&totalSessions)
	rows, err := s.db.Query(`SELECT skills_loaded FROM session_telemetry WHERE skills_loaded != '[]'`)
	if err != nil {
		return counts, totalSessions
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) != nil {
			continue
		}
		var skills []string
		if json.Unmarshal([]byte(raw), &skills) == nil {
			seen := make(map[string]bool, len(skills))
			for _, sk := range skills {
				sk = strings.ToLower(strings.TrimSpace(sk))
				if sk != "" && !seen[sk] {
					seen[sk] = true
					counts[sk]++
				}
			}
		}
	}
	return counts, totalSessions
}

// ActiveObsSummary is a lightweight view of an active L1 observation for novelty checking.
type ActiveObsSummary struct {
	ObsID       string
	FilePath    string
	ProjectSlug string
	Title       string
	Tags        string
	Keywords    string
	Content     string
}

// ListActiveObsForHarvest returns all active L1 observations for novelty matching.
func (s *Store) ListActiveObsForHarvest() []ActiveObsSummary {
	rows, err := s.db.Query(`SELECT obs_id, file_path, project_slug, title, tags, keywords, content FROM memory_obs WHERE status = 'active'`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []ActiveObsSummary
	for rows.Next() {
		var o ActiveObsSummary
		if rows.Scan(&o.ObsID, &o.FilePath, &o.ProjectSlug, &o.Title, &o.Tags, &o.Keywords, &o.Content) == nil {
			out = append(out, o)
		}
	}
	return out
}
