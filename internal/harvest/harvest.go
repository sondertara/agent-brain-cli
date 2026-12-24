package harvest

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/sondertara/agent-brain-cli/internal/config"
	"github.com/sondertara/agent-brain-cli/internal/index"
	"github.com/sondertara/agent-brain-cli/internal/project"
	"github.com/sondertara/agent-brain-cli/internal/tokenize"
	"github.com/sondertara/agent-brain-cli/internal/vault"
)

const (
	MetaKeyLastHarvest   = "last_harvest_at"
	NudgeMinDays         = 7
	NudgeMinSessions     = 12
	GlobalSkillBudgetMax = 30
	DefaultWindowDays    = 14
)

// Options configures a deterministic L2 harvest run.
type Options struct {
	Days             int    // 0 = auto (since last_harvest_at if set, else DefaultWindowDays)
	Project          string // optional project slug filter
	IncludeCovered   bool
	MarkReviewed     bool
	ExcludeSessionID string
	Now              time.Time // optional clock override for tests
}

// WatermarkStatus tracks accumulation since the last reviewed consolidation cycle.
type WatermarkStatus struct {
	LastHarvestAt      string `json:"last_harvest_at,omitempty"`
	UnreviewedSessions int    `json:"unreviewed_sessions"`
	DaysSpan           int    `json:"days_span"`
	TotalSessions      int    `json:"total_sessions"`
	Due                bool   `json:"due"`
}

// SkillRepairSession points to a concrete session where errors occurred after loading a skill.
type SkillRepairSession struct {
	SessionID  string   `json:"session_id"`
	Title      string   `json:"title"`
	UpdatedAt  string   `json:"updated_at"`
	ToolErrors int      `json:"tool_errors"`
	CmdStems   []string `json:"cmd_stems,omitempty"`
}

// SkillRepairCandidate implements CODESKILL-style reactive repair signals.
type SkillRepairCandidate struct {
	SkillName       string               `json:"skill_name"`
	Scope           string               `json:"scope"`
	Path            string               `json:"path,omitempty"`
	ErrorSessions   []SkillRepairSession `json:"error_sessions"`
	SuggestedAction string               `json:"suggested_action"`
}

// WorkflowCandidate is a recurring cross-session command cluster passing the Negative-Delta Gate.
type WorkflowCandidate struct {
	Project         string   `json:"project"`
	Stems           []string `json:"stems"`
	SessionCount    int      `json:"session_count"`
	ErrorSessions   int      `json:"error_sessions"`
	MeanToolIDF     float64  `json:"mean_tool_idf"`
	CoverageStatus  string   `json:"coverage_status"` // "GAP" | "COVERED"
	CoveredBy       []string `json:"covered_by,omitempty"`
	Evidence        []string `json:"evidence_sessions"`
	SuggestedAction string   `json:"suggested_action"`
	SuggestedTarget string   `json:"suggested_target"`
}

// CorrectionCandidate captures high-precision user hard rules or architectural pivots.
type CorrectionCandidate struct {
	SessionID    string   `json:"session_id"`
	TurnIdx      int      `json:"turn_idx"`
	UpdatedAt    string   `json:"updated_at"`
	Project      string   `json:"project"`
	Score        int      `json:"score"`
	Signals      []string `json:"signals"`
	Novelty      string   `json:"novelty"` // "NOVEL" | "COVERED"
	Overlap      float64  `json:"overlap"`
	ClosestFile  string   `json:"closest_file,omitempty"`
	ClosestObsID string   `json:"closest_obs_id,omitempty"`
	Text         string   `json:"text"`
}

// FrictionSession highlights a resolved high-friction debug session missing pitfall updates.
type FrictionSession struct {
	SessionID            string   `json:"session_id"`
	Agent                string   `json:"agent"`
	Project              string   `json:"project"`
	Title                string   `json:"title"`
	UpdatedAt            string   `json:"updated_at"`
	TurnCount            int      `json:"turn_count"`
	ToolErrors           int      `json:"tool_errors"`
	UserErrorTurns       int      `json:"user_error_turns"`
	CmdStems             []string `json:"cmd_stems,omitempty"`
	PitfallsUpdatedAfter bool     `json:"pitfalls_updated_after"`
}

// SessionContrast compares recurring command stems between high-error and clean sessions
// within the same project (inspired by Hatchery RLM positive-vs-negative contrasts).
type SessionContrast struct {
	Project         string   `json:"project"`
	ErrorSessions   int      `json:"error_sessions"`
	CleanSessions   int      `json:"clean_sessions"`
	ErrorOnlyStems  []string `json:"error_only_stems,omitempty"`
	CleanOnlyStems  []string `json:"clean_only_stems,omitempty"`
	ErrorSessionIDs []string `json:"error_session_ids,omitempty"`
	CleanSessionIDs []string `json:"clean_session_ids,omitempty"`
}

// PruneSuggestion flags idle/zero-load or playbook-overlapping skills for review.
type PruneSuggestion struct {
	SkillName string `json:"skill_name"`
	Kind      string `json:"kind"`
	Reason    string `json:"reason"`
	LoadCount int    `json:"load_count"`
	OverlapPB string `json:"overlap_playbook,omitempty"`
}

// SkillHygieneReport summarizes global budget, project coverage, and utilization.
type SkillHygieneReport struct {
	GlobalTotal     int                 `json:"global_total"`
	GlobalBudgetMax int                 `json:"global_budget_max"`
	OverBudget      bool                `json:"over_budget"`
	BuiltinCount    int                 `json:"builtin_count"`
	VaultCustom     int                 `json:"vault_custom"`
	ThirdParty      int                 `json:"third_party"`
	ProjectSkills   map[string][]string `json:"project_skills,omitempty"`
	SkillLoadCounts map[string]int      `json:"skill_load_counts,omitempty"`
	PruneOrMerge    []PruneSuggestion   `json:"prune_or_merge,omitempty"`
}

// Report is the full deterministic output of an AutoDream consolidation harvest.
type Report struct {
	WindowSince          string                 `json:"window_since"`
	SessionsScanned      int                    `json:"sessions_scanned"`
	SuppressedRoutine    int                    `json:"suppressed_routine_clusters"`
	ElapsedMs            float64                `json:"elapsed_ms"`
	Watermark            WatermarkStatus        `json:"watermark"`
	SkillRepairs         []SkillRepairCandidate `json:"skill_repairs,omitempty"`
	WorkflowCandidates   []WorkflowCandidate    `json:"workflow_candidates,omitempty"`
	CorrectionCandidates []CorrectionCandidate  `json:"correction_candidates,omitempty"`
	HighFrictionSessions []FrictionSession      `json:"high_friction_sessions,omitempty"`
	SessionContrasts     []SessionContrast      `json:"session_contrasts,omitempty"`
	SkillHygiene         SkillHygieneReport     `json:"skill_hygiene"`
}

// CheckWatermark evaluates the dual gate (`>= 7 days` AND `>= 12 substantive sessions`).
func CheckWatermark(st *index.Store) WatermarkStatus {
	return checkWatermarkAt(st, time.Now())
}

func checkWatermarkAt(st *index.Store, now time.Time) WatermarkStatus {
	last := strings.TrimSpace(st.GetMeta(MetaKeyLastHarvest))
	wc := st.QueryWatermarkCounts(last)
	wm := WatermarkStatus{
		LastHarvestAt:      last,
		UnreviewedSessions: wc.UnreviewedSessions,
		TotalSessions:      wc.TotalSessions,
	}
	if last != "" {
		if lt, err := parseFlexTime(last); err == nil {
			wm.DaysSpan = max(0, int(now.Sub(lt).Hours()/24))
		}
	} else if wc.OldestUnreviewed != "" {
		if ot, err := parseFlexTime(wc.OldestUnreviewed); err == nil {
			ref := now
			if wc.NewestSession != "" {
				if nt, nerr := parseFlexTime(wc.NewestSession); nerr == nil && nt.Before(now) {
					ref = nt
				}
			}
			wm.DaysSpan = max(0, int(ref.Sub(ot).Hours()/24))
			if wm.DaysSpan == 0 && int(now.Sub(ot).Hours()/24) >= NudgeMinDays {
				wm.DaysSpan = int(now.Sub(ot).Hours() / 24)
			}
		}
	}
	wm.Due = wm.DaysSpan >= NudgeMinDays && wm.UnreviewedSessions >= NudgeMinSessions
	return wm
}

// MarkReviewed resets the harvest watermark to `now`.
func MarkReviewed(st *index.Store, now time.Time) error {
	return st.SetMeta(MetaKeyLastHarvest, now.UTC().Format(time.RFC3339))
}

func parseFlexTime(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognized time %q", s)
}

// SkillsBench Negative-Delta Gate: baseline standard commands that foundation models already know.
var standardSingleStems = map[string]bool{
	"go test": true, "go build": true, "go vet": true, "go mod": true,
	"gofmt": true, "golangci-lint": true, "golangci-lint run": true,
	"mvn": true, "mvn test": true, "mvn clean": true, "mvn compile": true, "mvn package": true,
	"java": true, "javac": true, "javap": true,
	"pytest": true, "python -m pytest": true, "python -m ruff": true, "python -m mypy": true,
	"python -m pip": true, "pip install": true, "uv sync": true, "uv pip": true,
	"ruff check": true, "ruff format": true,
	"cargo test": true, "cargo build": true, "cargo check": true, "cargo clippy": true,
	"pnpm run build": true, "pnpm run check": true, "pnpm run typecheck": true, "pnpm run test": true,
	"pnpm build": true, "pnpm check": true, "pnpm typecheck": true, "pnpm test": true,
	"pnpm install": true, "pnpm add": true, "pnpm remove": true,
	"npm run build": true, "npm run test": true, "npm run check": true, "npm test": true, "npm install": true, "npm ci": true,
	"yarn build": true, "yarn test": true, "yarn add": true, "bun test": true, "bun build": true, "npx": true,
	"cmake --build": true, "cmake": true, "ctest": true, "ninja": true, "make": true,
	"pacman": true, "yay": true, "paru": true, "apt": true, "apt-get": true,
	"7z a": true, "7z l": true,
	"systemctl --user status": true, "systemctl --user restart": true,
	"systemctl --user stop": true, "systemctl --user start": true,
	"systemctl status": true, "systemctl restart": true,
}

var metaSkills = map[string]bool{
	"brain-protocol": true, "skill-distill": true,
	"memory-notes": true, "memory-reflect": true, "memory-defrag": true,
}

var (
	hardRuleRe      = regexp.MustCompile(`(?i)(?:不要再|别再|以后都|以后统一|统一用|直接去掉|全部去掉|严禁|禁止|一律|永远不要|never use|always use|stop using|don'?t use)`)
	pivotRe         = regexp.MustCompile(`(?i)(?:我建议是|我建议把|直接换成|统一改用|不要用|别用|直接替换|只保留.{0,12}版本|instead of)`)
	wrapUpStyleRe   = regexp.MustCompile(`(?i)(?:顺便|下次|以后|后面按|后面统一|后面默认|往后|惯例|习惯|记住|统一按|保持这个|记得把|默认用|默认按|for future|next time|from now on|always remember|by default|going forward)`)
	wrapUpActionRe  = regexp.MustCompile(`(?i)(?:^\s*(?:提交吧|推送吧|push|commit|合并吧|发版吧|继续吧|好的|可以|没问题|按推荐|看下效果|先这样)|^(?:帮我|请)?(?:直接)?\s*(?:git\s+)?(?:commit|push))`)
	questionRe      = regexp.MustCompile(`(?:[?？]\s*$|吗\s*$|呢\s*$|要不要|有没有必要|有必要.*吗|还是维持|是否需要|应该要.*了吧|可不可以|行不行|怎么|为什么|为啥)`)
	uiErrRe    = regexp.MustCompile(`(?:页面：|报错截图|错误如下|Exception|Traceback|不允许使用|安全政策)`)
	noiseReqRe = regexp.MustCompile(`(?i)(?:^#\s*任务交接|^<SYSTEM_MESSAGE>|agent-brain|agent brain|更新.*记忆|沉淀.*记忆|/learn|把这个卸载|帮我卸载)`)
	codeBlkRe  = regexp.MustCompile("(?s)```.*?```")
	asciiIDRe  = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9_./-]{2,}`)
	userErrRe  = regexp.MustCompile(`(?i)(?:报错|失败|bug|闪退|不行|异常|错误|不生效|没生效|500|404|exit\s+[1-9]|traceback|exception|panic|failed)`)
	resolvedRe = regexp.MustCompile(`(?i)(?:已修复|已解决|已完成|全部通过|测试通过|验证通过|ALL CHECKS PASSED|passed|部署完成|已推送)`)
)

type loadedSkillMeta struct {
	name   string
	kind   string // "builtin" | "vault-custom" | "third-party" | "project"
	scope  string // "global" | "project:<slug>"
	path   string
	tokens map[string]bool
	rawLow string
}

// Run executes the deterministic 4-phase L2 consolidation miner over `index.db`.
func Run(st *index.Store, cfg config.AppConfig, env *config.RuntimeEnv, opts Options) (Report, error) {
	t0 := time.Now()
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	dataDir := cfg.Storage.ResolvedDataDir(env)

	var since string
	if opts.Days > 0 {
		since = now.AddDate(0, 0, -opts.Days).UTC().Format(time.RFC3339)
	} else if last := strings.TrimSpace(st.GetMeta(MetaKeyLastHarvest)); last != "" {
		since = last
	} else {
		since = now.AddDate(0, 0, -DefaultWindowDays).UTC().Format(time.RFC3339)
	}

	projects := project.List(cfg, env)
	boundBySlug := make(map[string]string, len(projects))
	for _, p := range projects {
		if len(p.BoundPaths) > 0 {
			boundBySlug[p.Slug] = p.BoundPaths[0]
		}
	}

	globalSkills, projSkills, hygiene := inspectSkills(env, dataDir, projects, st)
	sessions, err := st.ListSessionsForHarvest(since, strings.TrimSpace(opts.Project), strings.TrimSpace(opts.ExcludeSessionID))
	if err != nil {
		return Report{}, err
	}

	// Build Tool-IDF table across scanned sessions so generic stems score lower than specific ones.
	stemDF := make(map[string]int)
	for _, s := range sessions {
		seen := make(map[string]bool, len(s.Telemetry.CmdStems))
		for _, stem := range s.Telemetry.CmdStems {
			if !seen[stem] {
				seen[stem] = true
				stemDF[stem]++
			}
		}
	}
	nDocs := max(1, len(sessions))
	toolIDF := func(stem string) float64 {
		df := stemDF[stem]
		return math.Log(1.0 + float64(nDocs)/float64(1+df))
	}

	// 1. Reactive Skill Repair (CODESKILL)
	repairs := mineSkillRepairs(sessions, globalSkills, projSkills)

	// 2. Open-Vocab Workflow Clustering + SkillsBench Negative-Delta Gate
	workflows, suppressed := mineWorkflows(sessions, globalSkills, projSkills, boundBySlug, dataDir, toolIDF, opts.IncludeCovered)

	// 3. High-Precision User Corrections & Pivots
	obsList := st.ListActiveObsForHarvest()
	corrections := mineCorrections(sessions, obsList, opts.IncludeCovered)

	// 4. High-Friction Resolved Debug Sessions missing pitfall updates
	frictions := mineHighFriction(sessions, dataDir)

	// 5. Positive vs. Negative Session Contrasts (per-project stem diff)
	contrasts := mineSessionContrasts(sessions)

	if opts.MarkReviewed {
		if err := MarkReviewed(st, now); err != nil {
			return Report{}, err
		}
	}
	wm := checkWatermarkAt(st, now)

	return Report{
		WindowSince:          since,
		SessionsScanned:      len(sessions),
		SuppressedRoutine:    suppressed,
		ElapsedMs:            float64(time.Since(t0).Microseconds()) / 1000.0,
		Watermark:            wm,
		SkillRepairs:         repairs,
		WorkflowCandidates:   workflows,
		CorrectionCandidates: corrections,
		HighFrictionSessions: frictions,
		SessionContrasts:     contrasts,
		SkillHygiene:         hygiene,
	}, nil
}

func mineSkillRepairs(sessions []index.HarvestSession, globalSkills map[string]loadedSkillMeta, projSkills map[string]map[string]loadedSkillMeta) []SkillRepairCandidate {
	bySkill := make(map[string][]SkillRepairSession)
	skillMeta := make(map[string]loadedSkillMeta)
	for _, s := range sessions {
		if len(s.Telemetry.PostSkillErrors) == 0 {
			continue
		}
		for _, sk := range s.Telemetry.PostSkillErrors {
			sk = strings.ToLower(strings.TrimSpace(sk))
			if sk == "" {
				continue
			}
			bySkill[sk] = append(bySkill[sk], SkillRepairSession{
				SessionID:  s.SessionID,
				Title:      s.Title,
				UpdatedAt:  shortDate(s.UpdatedAt),
				ToolErrors: s.Telemetry.ToolErrors,
				CmdStems:   limitStrings(s.Telemetry.CmdStems, 6),
			})
			if _, ok := skillMeta[sk]; !ok {
				if m, found := projSkills[s.ProjectSlug][sk]; found {
					skillMeta[sk] = m
				} else if m, found := globalSkills[sk]; found {
					skillMeta[sk] = m
				}
			}
		}
	}

	var out []SkillRepairCandidate
	for sk, errs := range bySkill {
		// Never suggest repairing agent-brain's own builtin/retired meta-skills.
		if metaSkills[sk] {
			continue
		}
		meta := skillMeta[sk]
		scope := meta.scope
		if scope == "" {
			scope = "unknown"
		}
		out = append(out, SkillRepairCandidate{
			SkillName:       sk,
			Scope:           scope,
			Path:            meta.path,
			ErrorSessions:   errs,
			SuggestedAction: "IMPROVE",
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i].ErrorSessions) != len(out[j].ErrorSessions) {
			return len(out[i].ErrorSessions) > len(out[j].ErrorSessions)
		}
		return out[i].SkillName < out[j].SkillName
	})
	return out
}

func mineWorkflows(
	sessions []index.HarvestSession,
	globalSkills map[string]loadedSkillMeta,
	projSkills map[string]map[string]loadedSkillMeta,
	boundBySlug map[string]string,
	dataDir string,
	toolIDF func(string) float64,
	includeCovered bool,
) ([]WorkflowCandidate, int) {
	type stemStats struct {
		sessions map[string]bool
		errSess  map[string]bool
	}
	byBucket := make(map[string]map[string]*stemStats)
	for _, s := range sessions {
		if len(s.Telemetry.CmdStems) == 0 {
			continue
		}
		bucket := s.ProjectSlug
		if bucket == "" {
			bucket = "global"
		}
		if byBucket[bucket] == nil {
			byBucket[bucket] = make(map[string]*stemStats)
		}
		for _, stem := range s.Telemetry.CmdStems {
			st := byBucket[bucket][stem]
			if st == nil {
				st = &stemStats{sessions: make(map[string]bool), errSess: make(map[string]bool)}
				byBucket[bucket][stem] = st
			}
			st.sessions[s.SessionID] = true
			if s.Telemetry.ToolErrors > 0 {
				st.errSess[s.SessionID] = true
			}
		}
	}

	var out []WorkflowCandidate
	suppressed := 0

	buckets := make([]string, 0, len(byBucket))
	for b := range byBucket {
		buckets = append(buckets, b)
	}
	sort.Strings(buckets)

	for _, bucket := range buckets {
		m := byBucket[bucket]
		var recurring []string
		for stem, st := range m {
			if len(st.sessions) >= 2 {
				recurring = append(recurring, stem)
			}
		}
		if len(recurring) == 0 {
			continue
		}
		sort.Slice(recurring, func(i, j int) bool {
			li, lj := len(m[recurring[i]].sessions), len(m[recurring[j]].sessions)
			if li != lj {
				return li > lj
			}
			return toolIDF(recurring[i]) > toolIDF(recurring[j])
		})

		// Cluster co-occurring stems sharing >= 2 sessions OR Jaccard >= 0.5.
		used := make(map[string]bool)
		for _, seed := range recurring {
			if used[seed] {
				continue
			}
			used[seed] = true
			cluster := []string{seed}
			clusterSess := copyBoolMap(m[seed].sessions)
			clusterErr := copyBoolMap(m[seed].errSess)
			for _, other := range recurring {
				if used[other] {
					continue
				}
				inter := intersectCount(clusterSess, m[other].sessions)
				union := len(clusterSess) + len(m[other].sessions) - inter
				if inter >= 2 || (union > 0 && float64(inter)/float64(union) >= 0.5) {
					used[other] = true
					cluster = append(cluster, other)
					for sid := range m[other].sessions {
						clusterSess[sid] = true
					}
					for sid := range m[other].errSess {
						clusterErr[sid] = true
					}
				}
			}

			// SkillsBench Negative-Delta Gate:
			// Suppress clusters composed solely of <4 routine baseline commands (even in sessions with errors).
			allStandard := true
			idfSum := 0.0
			for _, st := range cluster {
				if !standardSingleStems[st] {
					allStandard = false
				}
				idfSum += toolIDF(st)
			}
			if allStandard && len(cluster) < 4 {
				suppressed++
				continue
			}

			// Coverage Check (Project-First; global only matches specific distinguishing binaries).
			coveredBy := checkWorkflowCoverage(bucket, cluster, globalSkills, projSkills)
			status := "GAP"
			if len(coveredBy) > 0 {
				status = "COVERED"
				if !includeCovered {
					continue
				}
			}

			ev := sortedKeys(clusterSess)
			if len(ev) > 4 {
				ev = ev[:4]
			}
			sort.Strings(cluster)
			target := suggestSkillTarget(bucket, cluster, boundBySlug, dataDir)
			action := "CREATE"
			if status == "COVERED" {
				action = "KEEP_OR_IMPROVE"
			}
			out = append(out, WorkflowCandidate{
				Project:         bucket,
				Stems:           limitStrings(cluster, 8),
				SessionCount:    len(clusterSess),
				ErrorSessions:   len(clusterErr),
				MeanToolIDF:     math.Round((idfSum/float64(len(cluster)))*100) / 100,
				CoverageStatus:  status,
				CoveredBy:       coveredBy,
				Evidence:        ev,
				SuggestedAction: action,
				SuggestedTarget: target,
			})
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].CoverageStatus != out[j].CoverageStatus {
			return out[i].CoverageStatus == "GAP"
		}
		if out[i].SessionCount != out[j].SessionCount {
			return out[i].SessionCount > out[j].SessionCount
		}
		return out[i].MeanToolIDF > out[j].MeanToolIDF
	})
	if len(out) > 12 {
		out = out[:12]
	}
	return out, suppressed
}

func checkWorkflowCoverage(bucket string, stems []string, globalSkills map[string]loadedSkillMeta, projSkills map[string]map[string]loadedSkillMeta) []string {
	var covered []string
	seen := make(map[string]bool)
	add := func(label string) {
		if !seen[label] {
			seen[label] = true
			covered = append(covered, label)
		}
	}
	// 1. Project-level .agents/skills check first.
	if bucket != "global" {
		for skName, sk := range projSkills[bucket] {
			for _, stem := range stems {
				if stemMatchesSkill(stem, sk, false) {
					add("project:" + skName)
					break
				}
			}
		}
	}
	// 2. Global skills only match when the skill explicitly references a specific non-generic tool/script.
	for skName, sk := range globalSkills {
		if sk.kind == "builtin" {
			continue
		}
		for _, stem := range stems {
			if stemMatchesSkill(stem, sk, true) {
				add("global:" + skName)
				break
			}
		}
	}
	sort.Strings(covered)
	return covered
}

func stemMatchesSkill(stem string, sk loadedSkillMeta, strictGlobal bool) bool {
	if standardSingleStems[stem] && strictGlobal {
		return false
	}
	low := strings.ToLower(stem)
	// Exact stem phrase match is always strong evidence.
	if len(low) >= 5 && strings.Contains(sk.rawLow, low) {
		return true
	}
	if strictGlobal {
		parts := strings.Fields(low)
		if len(parts) == 0 {
			return false
		}
		prog := strings.TrimPrefix(parts[0], "./")
		prog = strings.TrimPrefix(prog, "scripts/")
		// Generic runtimes must not suppress project workflows globally.
		switch prog {
		case "go", "python", "mvn", "npm", "pnpm", "yarn", "bun", "cmake", "make", "git", "bash", "sh", "uv", "cargo", "systemctl", "docker":
			return false
		}
		if len(prog) >= 4 && sk.tokens[prog] {
			if len(parts) == 1 || sk.tokens[parts[1]] {
				return true
			}
		}
		return false
	}
	// Project skills: match script basename or primary binary.
	parts := strings.Fields(low)
	if len(parts) > 0 {
		prog := strings.TrimPrefix(parts[0], "./")
		prog = strings.TrimPrefix(prog, "scripts/")
		if len(prog) >= 3 && sk.tokens[prog] {
			return true
		}
	}
	return false
}

func suggestSkillTarget(bucket string, stems []string, boundBySlug map[string]string, dataDir string) string {
	name := deriveSkillSlug(bucket, stems)
	if bucket != "global" {
		if repo, ok := boundBySlug[bucket]; ok && repo != "" {
			return filepath.Join(repo, ".agents", "skills", name, "SKILL.md")
		}
		return "<repo>/.agents/skills/" + name + "/SKILL.md"
	}
	return filepath.Join(dataDir, "skills", name, "SKILL.md")
}

func deriveSkillSlug(bucket string, stems []string) string {
	if len(stems) == 0 {
		return "workflow"
	}
	parts := strings.Fields(stems[0])
	first := parts[0]
	if len(parts) >= 2 && (first == "bash" || first == "sh" || first == "python" || first == "node") {
		first = parts[1]
	}
	first = strings.TrimPrefix(first, "./")
	first = strings.TrimPrefix(first, "scripts/")
	first = strings.TrimSuffix(first, filepath.Ext(first))
	first = regexp.MustCompile(`[^a-zA-Z0-9_-]+`).ReplaceAllString(strings.ToLower(first), "-")
	first = strings.Trim(first, "-")
	if first == "" {
		first = "workflow"
	}
	if bucket != "global" {
		return first + "-workflow"
	}
	return first + "-ops"
}

func mineCorrections(sessions []index.HarvestSession, obsList []index.ActiveObsSummary, includeCovered bool) []CorrectionCandidate {
	type indexedObs struct {
		obs  index.ActiveObsSummary
		toks map[string]bool
	}
	idxObs := make([]indexedObs, 0, len(obsList))
	for _, o := range obsList {
		toks := make(map[string]bool)
		for _, t := range tokenize.QueryTerms(o.Title + " " + o.Tags + " " + o.Keywords + " " + o.Content) {
			toks[t] = true
		}
		idxObs = append(idxObs, indexedObs{obs: o, toks: toks})
	}

	var out []CorrectionCandidate
	for _, s := range sessions {
		bucket := s.ProjectSlug
		if bucket == "" {
			bucket = "global"
		}
		// Track trailing user turn indices so wrap-up style preferences are captured.
		var userTurnPos []int
		for i, t := range s.Turns {
			if t.Role == "user" {
				userTurnPos = append(userTurnPos, i)
			}
		}
		wrapUpStartIdx := -1
		if len(userTurnPos) >= 2 && s.TurnCount >= 4 {
			cut := max(0, len(userTurnPos)-3)
			wrapUpStartIdx = userTurnPos[cut]
		}
		for i, turn := range s.Turns {
			if turn.Role != "user" {
				continue
			}
			txt := strings.TrimSpace(turn.Content)
			nRunes := len([]rune(txt))
			if nRunes < 12 || nRunes > 450 {
				continue
			}
			if noiseReqRe.MatchString(txt) || questionRe.MatchString(txt) || uiErrRe.MatchString(txt) {
				continue
			}
			if hasLargeCodeBlock(txt, 300) {
				continue
			}
			isWrapUp := wrapUpStartIdx >= 0 && i >= wrapUpStartIdx
			score := 0
			var signals []string
			if hardRuleRe.MatchString(txt) {
				score += 3
				signals = append(signals, "hard-rule")
			}
			if pivotRe.MatchString(txt) {
				score += 2
				signals = append(signals, "pivot")
			}
			if isWrapUp && wrapUpStyleRe.MatchString(txt) && !wrapUpActionRe.MatchString(txt) {
				if score == 0 {
					score += 2
				} else {
					score++
				}
				signals = append(signals, "wrap-up-style")
			}
			if score < 2 {
				continue
			}
			if !asciiIDRe.MatchString(txt) && nRunes < 20 {
				continue
			}
			qTerms := tokenize.QueryTerms(txt)
			if len(qTerms) == 0 {
				continue
			}
			bestOv := 0.0
			var closest index.ActiveObsSummary
			for _, io := range idxObs {
				if io.obs.ProjectSlug != "" && bucket != "global" && io.obs.ProjectSlug != bucket {
					continue
				}
				hits := 0
				for _, qt := range qTerms {
					if io.toks[qt] {
						hits++
					}
				}
				denom := min(len(qTerms), 8)
				if denom <= 0 {
					continue
				}
				ov := float64(hits) / float64(denom)
				if ov > bestOv {
					bestOv = ov
					closest = io.obs
				}
			}
			novelty := "NOVEL"
			if bestOv >= 0.45 {
				novelty = "COVERED"
				if !includeCovered {
					continue
				}
			}
			out = append(out, CorrectionCandidate{
				SessionID:    s.SessionID,
				TurnIdx:      turn.TurnIdx,
				UpdatedAt:    shortDate(s.UpdatedAt),
				Project:      bucket,
				Score:        score,
				Signals:      signals,
				Novelty:      novelty,
				Overlap:      math.Round(bestOv*100) / 100,
				ClosestFile:  closest.FilePath,
				ClosestObsID: closest.ObsID,
				Text:         strings.Join(strings.Fields(txt), " "),
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Novelty != out[j].Novelty {
			return out[i].Novelty == "NOVEL"
		}
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].UpdatedAt > out[j].UpdatedAt
	})
	if len(out) > 12 {
		out = out[:12]
	}
	return out
}

func hasLargeCodeBlock(txt string, maxLen int) bool {
	for _, m := range codeBlkRe.FindAllString(txt, -1) {
		if len(m) > maxLen {
			return true
		}
	}
	return false
}

func mineHighFriction(sessions []index.HarvestSession, dataDir string) []FrictionSession {
	pitfallMtime := make(map[string]time.Time)
	var out []FrictionSession
	for _, s := range sessions {
		if s.TurnCount < 12 {
			continue
		}
		eu := 0
		resolved := false
		for _, t := range s.Turns {
			if t.Role == "user" && userErrRe.MatchString(t.Content) {
				eu++
			}
			if t.Role == "assistant" && resolvedRe.MatchString(t.Content) {
				resolved = true
			}
		}
		if !resolved || (s.Telemetry.ToolErrors < 2 && eu < 3) {
			continue
		}
		bucket := s.ProjectSlug
		if bucket == "" {
			bucket = "global"
		}
		updatedAfter := false
		if bucket != "global" {
			mt, ok := pitfallMtime[bucket]
			if !ok {
				if info, err := os.Stat(filepath.Join(dataDir, "memory", "projects", bucket, "pitfalls.md")); err == nil {
					mt = info.ModTime()
				}
				pitfallMtime[bucket] = mt
			}
			if !mt.IsZero() {
				if st, err := parseFlexTime(s.UpdatedAt); err == nil && mt.After(st) {
					updatedAfter = true
				}
			}
		}
		out = append(out, FrictionSession{
			SessionID:            s.SessionID,
			Agent:                s.Agent,
			Project:              bucket,
			Title:                s.Title,
			UpdatedAt:            shortDate(s.UpdatedAt),
			TurnCount:            s.TurnCount,
			ToolErrors:           s.Telemetry.ToolErrors,
			UserErrorTurns:       eu,
			CmdStems:             limitStrings(s.Telemetry.CmdStems, 6),
			PitfallsUpdatedAfter: updatedAfter,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].PitfallsUpdatedAfter != out[j].PitfallsUpdatedAfter {
			return !out[i].PitfallsUpdatedAfter
		}
		si := out[i].ToolErrors*2 + out[i].UserErrorTurns*3
		sj := out[j].ToolErrors*2 + out[j].UserErrorTurns*3
		if si != sj {
			return si > sj
		}
		return out[i].TurnCount > out[j].TurnCount
	})
	if len(out) > 5 {
		out = out[:5]
	}
	return out
}

func mineSessionContrasts(sessions []index.HarvestSession) []SessionContrast {
	type bucket struct {
		errIDs   []string
		cleanIDs []string
		errFreq  map[string]int
		clnFreq  map[string]int
	}
	groups := make(map[string]*bucket)
	for _, s := range sessions {
		if s.ProjectSlug == "" || len(s.Telemetry.CmdStems) == 0 {
			continue
		}
		b := groups[s.ProjectSlug]
		if b == nil {
			b = &bucket{errFreq: make(map[string]int), clnFreq: make(map[string]int)}
			groups[s.ProjectSlug] = b
		}
		if s.Telemetry.ToolErrors >= 2 {
			b.errIDs = append(b.errIDs, s.SessionID)
			for _, st := range s.Telemetry.CmdStems {
				b.errFreq[st]++
			}
		} else if s.Telemetry.ToolErrors == 0 {
			b.cleanIDs = append(b.cleanIDs, s.SessionID)
			for _, st := range s.Telemetry.CmdStems {
				b.clnFreq[st]++
			}
		}
	}

	rankOnly := func(a, b map[string]int) []string {
		var cands []string
		for stem := range a {
			if b[stem] == 0 {
				cands = append(cands, stem)
			}
		}
		sort.Slice(cands, func(i, j int) bool {
			if a[cands[i]] != a[cands[j]] {
				return a[cands[i]] > a[cands[j]]
			}
			return cands[i] < cands[j]
		})
		return limitStrings(cands, 5)
	}

	var out []SessionContrast
	for proj, b := range groups {
		if len(b.errIDs) == 0 || len(b.cleanIDs) == 0 {
			continue
		}
		errOnly := rankOnly(b.errFreq, b.clnFreq)
		clnOnly := rankOnly(b.clnFreq, b.errFreq)
		if len(errOnly) == 0 && len(clnOnly) == 0 {
			continue
		}
		out = append(out, SessionContrast{
			Project:         proj,
			ErrorSessions:   len(b.errIDs),
			CleanSessions:   len(b.cleanIDs),
			ErrorOnlyStems:  errOnly,
			CleanOnlyStems:  clnOnly,
			ErrorSessionIDs: limitStrings(b.errIDs, 3),
			CleanSessionIDs: limitStrings(b.cleanIDs, 3),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		ti := out[i].ErrorSessions + out[i].CleanSessions
		tj := out[j].ErrorSessions + out[j].CleanSessions
		if ti != tj {
			return ti > tj
		}
		return out[i].Project < out[j].Project
	})
	if len(out) > 5 {
		out = out[:5]
	}
	return out
}

func inspectSkills(env *config.RuntimeEnv, dataDir string, projects []project.Info, st *index.Store) (map[string]loadedSkillMeta, map[string]map[string]loadedSkillMeta, SkillHygieneReport) {
	globalDir := filepath.Join(env.Home, ".agents", "skills")
	globalSkills := make(map[string]loadedSkillMeta)
	hygiene := SkillHygieneReport{
		GlobalBudgetMax: GlobalSkillBudgetMax,
		ProjectSkills:   make(map[string][]string),
		SkillLoadCounts: make(map[string]int),
	}

	if entries, err := os.ReadDir(globalDir); err == nil {
		for _, ent := range entries {
			name := ent.Name()
			p := filepath.Join(globalDir, name)
			md := filepath.Join(p, "SKILL.md")
			b, err := os.ReadFile(md)
			if err != nil {
				continue
			}
			kind := "third-party"
			if info, lerr := os.Lstat(p); lerr == nil && info.Mode()&os.ModeSymlink != 0 {
				if tgt, rerr := os.Readlink(p); rerr == nil {
					normTgt := filepath.ToSlash(tgt)
					if strings.Contains(normTgt, "/builtin-skills/") {
						kind = "builtin"
					} else if strings.Contains(normTgt, "/skills/") && strings.Contains(normTgt, filepath.ToSlash(dataDir)) {
						kind = "vault-custom"
					} else if strings.Contains(normTgt, "/agent-brain/skills/") {
						kind = "vault-custom"
					}
				}
			}
			switch kind {
			case "builtin":
				hygiene.BuiltinCount++
			case "vault-custom":
				hygiene.VaultCustom++
			default:
				hygiene.ThirdParty++
			}
			hygiene.GlobalTotal++
			globalSkills[strings.ToLower(name)] = loadedSkillMeta{
				name:   name,
				kind:   kind,
				scope:  "global",
				path:   md,
				tokens: termSet(name + " " + string(b)),
				rawLow: strings.ToLower(name + " " + string(b)),
			}
		}
	}
	hygiene.OverBudget = hygiene.GlobalTotal > GlobalSkillBudgetMax

	projSkills := make(map[string]map[string]loadedSkillMeta)
	for _, p := range projects {
		if len(p.BoundPaths) == 0 {
			continue
		}
		repo := p.BoundPaths[0]
		sdir := filepath.Join(repo, ".agents", "skills")
		entries, err := os.ReadDir(sdir)
		if err != nil {
			continue
		}
		var names []string
		for _, ent := range entries {
			if !ent.IsDir() {
				continue
			}
			md := filepath.Join(sdir, ent.Name(), "SKILL.md")
			b, err := os.ReadFile(md)
			if err != nil {
				continue
			}
			names = append(names, ent.Name())
			if projSkills[p.Slug] == nil {
				projSkills[p.Slug] = make(map[string]loadedSkillMeta)
			}
			projSkills[p.Slug][strings.ToLower(ent.Name())] = loadedSkillMeta{
				name:   ent.Name(),
				kind:   "project",
				scope:  "project:" + p.Slug,
				path:   md,
				tokens: termSet(ent.Name() + " " + string(b)),
				rawLow: strings.ToLower(ent.Name() + " " + string(b)),
			}
		}
		if len(names) > 0 {
			sort.Strings(names)
			hygiene.ProjectSkills[p.Slug] = names
		}
	}

	// Utilization & Playbook overlap audit.
	loadCounts, totalSessions := st.ListAllSkillLoads()
	playbooks := make(map[string]map[string]bool)
	if pbEntries, err := filepath.Glob(filepath.Join(dataDir, "memory", "playbooks", "*.md")); err == nil {
		for _, p := range pbEntries {
			bn := filepath.Base(p)
			if vault.ShouldSkipRel("playbooks/" + bn) {
				continue
			}
			if b, err := os.ReadFile(p); err == nil {
				playbooks[bn] = termSet(string(b))
			}
		}
	}

	names := make([]string, 0, len(globalSkills))
	for n := range globalSkills {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		sk := globalSkills[n]
		if sk.kind == "builtin" {
			continue
		}
		lc := loadCounts[n]
		if lc > 0 {
			hygiene.SkillLoadCounts[sk.name] = lc
		}
		if sk.kind == "vault-custom" {
			if lc == 0 && totalSessions >= 20 {
				hygiene.PruneOrMerge = append(hygiene.PruneOrMerge, PruneSuggestion{
					SkillName: sk.name,
					Kind:      sk.kind,
					LoadCount: 0,
					Reason:    "0 L2 loads — tighten trigger description or demote to project .agents/skills if single-repo",
				})
			}
			bestPB := ""
			bestOv := 0.0
			for pbName, pbToks := range playbooks {
				if len(sk.tokens) == 0 {
					continue
				}
				hits := 0
				for tok := range sk.tokens {
					if pbToks[tok] {
						hits++
					}
				}
				ov := float64(hits) / float64(len(sk.tokens))
				if ov > bestOv {
					bestOv = ov
					bestPB = pbName
				}
			}
			if bestOv >= 0.25 && bestPB != "" {
				hygiene.PruneOrMerge = append(hygiene.PruneOrMerge, PruneSuggestion{
					SkillName: sk.name,
					Kind:      sk.kind,
					LoadCount: lc,
					OverlapPB: bestPB,
					Reason:    fmt.Sprintf("%.0f%% overlap with playbooks/%s — keep executable steps in Skill and static facts in Playbook", bestOv*100, bestPB),
				})
			}
		}
	}

	return globalSkills, projSkills, hygiene
}

func termSet(text string) map[string]bool {
	out := make(map[string]bool)
	for _, t := range tokenize.QueryTerms(text) {
		if len(t) >= 2 {
			out[strings.ToLower(t)] = true
		}
	}
	return out
}

func copyBoolMap(in map[string]bool) map[string]bool {
	out := make(map[string]bool, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func intersectCount(a, b map[string]bool) int {
	n := 0
	for k := range a {
		if b[k] {
			n++
		}
	}
	return n
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func limitStrings(in []string, n int) []string {
	if len(in) <= n {
		return in
	}
	return in[:n]
}

func shortDate(s string) string {
	if len(s) >= 10 {
		return s[:10]
	}
	return s
}

// FormatReport renders a compact, human-readable harvest summary for CLI output.
func FormatReport(r Report) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[harvest] since=%s | sessions=%d | suppressed_routine=%d | %.1fms\n",
		shortDate(r.WindowSince), r.SessionsScanned, r.SuppressedRoutine, r.ElapsedMs)
	lastStr := r.Watermark.LastHarvestAt
	if lastStr == "" {
		lastStr = "(never)"
	}
	fmt.Fprintf(&b, "  watermark: last=%s | unreviewed=%d | span=%dd | due=%v\n",
		lastStr, r.Watermark.UnreviewedSessions, r.Watermark.DaysSpan, r.Watermark.Due)

	fmt.Fprintf(&b, "\n== 1. Skill Repairs (CODESKILL post-skill errors): %d ==\n", len(r.SkillRepairs))
	for _, sr := range r.SkillRepairs {
		fmt.Fprintf(&b, "  - [%s] %s (%s) — %d session(s) with errors after load\n",
			sr.SuggestedAction, sr.SkillName, sr.Scope, len(sr.ErrorSessions))
		for _, es := range limitStrings(formatRepairSessions(sr.ErrorSessions), 3) {
			fmt.Fprintf(&b, "      %s\n", es)
		}
	}

	fmt.Fprintf(&b, "\n== 2. Workflow Skill Candidates (Negative-Delta gated): %d ==\n", len(r.WorkflowCandidates))
	for _, wf := range r.WorkflowCandidates {
		fmt.Fprintf(&b, "  - [%s | %s] proj=%s | %d sess | err_sess=%d | idf=%.2f | stems=%v\n",
			wf.CoverageStatus, wf.SuggestedAction, wf.Project, wf.SessionCount, wf.ErrorSessions, wf.MeanToolIDF, wf.Stems)
		fmt.Fprintf(&b, "      target: %s\n", wf.SuggestedTarget)
		if len(wf.CoveredBy) > 0 {
			fmt.Fprintf(&b, "      covered_by: %v\n", wf.CoveredBy)
		}
	}

	fmt.Fprintf(&b, "\n== 3. User Corrections & Rules: %d ==\n", len(r.CorrectionCandidates))
	for _, c := range r.CorrectionCandidates {
		fmt.Fprintf(&b, "  - [%s s=%d] %s (%s) %s#T%d: %q\n",
			c.Novelty, c.Score, c.UpdatedAt, c.Project, c.SessionID, c.TurnIdx, truncateLine(c.Text, 140))
		if c.ClosestFile != "" {
			fmt.Fprintf(&b, "      closest L1: %s (id:%s, ov=%.2f)\n", c.ClosestFile, c.ClosestObsID, c.Overlap)
		}
	}

	fmt.Fprintf(&b, "\n== 4. High-Friction Debug Sessions: %d ==\n", len(r.HighFrictionSessions))
	for _, fs := range r.HighFrictionSessions {
		pitTag := "pitfalls_stale"
		if fs.PitfallsUpdatedAfter {
			pitTag = "pitfalls_updated"
		}
		fmt.Fprintf(&b, "  - %s [%s/%s] %s turns=%d tool_err=%d user_err=%d (%s)\n      %s\n",
			fs.UpdatedAt, fs.Project, fs.Agent, fs.SessionID, fs.TurnCount, fs.ToolErrors, fs.UserErrorTurns, pitTag, truncateLine(fs.Title, 100))
	}

	h := r.SkillHygiene
	fmt.Fprintf(&b, "\n== 5. Skill Hygiene & Utilization ==\n")
	fmt.Fprintf(&b, "  global ~/.agents/skills: %d/%d (builtin=%d, vault_custom=%d, third_party=%d, over_budget=%v)\n",
		h.GlobalTotal, h.GlobalBudgetMax, h.BuiltinCount, h.VaultCustom, h.ThirdParty, h.OverBudget)
	if len(h.ProjectSkills) > 0 {
		for proj, sks := range h.ProjectSkills {
			fmt.Fprintf(&b, "  project %s: %s\n", proj, strings.Join(sks, ", "))
		}
	}
	if len(h.SkillLoadCounts) > 0 {
		var parts []string
		for k, v := range h.SkillLoadCounts {
			parts = append(parts, fmt.Sprintf("%s=%d", k, v))
		}
		sort.Strings(parts)
		fmt.Fprintf(&b, "  L2 skill loads (all-time): %s\n", strings.Join(parts, ", "))
	}
	for _, p := range h.PruneOrMerge {
		fmt.Fprintf(&b, "  [advisory] %s (%s, loads=%d): %s\n", p.SkillName, p.Kind, p.LoadCount, p.Reason)
	}
	if len(r.SessionContrasts) > 0 {
		fmt.Fprintf(&b, "\n== 6. Positive vs. Negative Session Contrasts: %d ==\n", len(r.SessionContrasts))
		for _, sc := range r.SessionContrasts {
			fmt.Fprintf(&b, "  - %s (err=%d vs clean=%d)\n", sc.Project, sc.ErrorSessions, sc.CleanSessions)
			if len(sc.ErrorOnlyStems) > 0 {
				fmt.Fprintf(&b, "      error_only: %v\n", sc.ErrorOnlyStems)
			}
			if len(sc.CleanOnlyStems) > 0 {
				fmt.Fprintf(&b, "      clean_only: %v\n", sc.CleanOnlyStems)
			}
		}
	}
	return b.String()
}

func formatRepairSessions(in []SkillRepairSession) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		out = append(out, fmt.Sprintf("%s (%s, tool_err=%d, cmds=%v): %s", s.SessionID, s.UpdatedAt, s.ToolErrors, s.CmdStems, truncateLine(s.Title, 70)))
	}
	return out
}

func truncateLine(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}
