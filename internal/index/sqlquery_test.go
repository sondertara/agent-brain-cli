package index

import (
	"strings"
	"testing"

	"github.com/sondertara/agent-brain-cli/internal/config"
)

func TestQueryReadOnlyGuardsAndResults(t *testing.T) {
	tmp := t.TempDir()
	env := config.ForRoot(tmp)
	st, err := Open(env.IndexDBFile())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	sess := &parsedSession{
		SessionID:   "agy:test-sql",
		Agent:       "antigravity",
		Title:       "SQL test session",
		CWD:         "/ws/demo",
		ProjectSlug: "demo",
		UpdatedAt:   "2026-12-24T01:00:00Z",
		Turns: []parsedTurn{
			{TurnIdx: 0, Role: "user", CreatedAt: "2026-12-24T01:00:00Z", Content: "please delete old lockfile and remember to use pnpm"},
			{TurnIdx: 1, Role: "assistant", CreatedAt: "2026-12-24T01:01:00Z", Content: "done using pnpm"},
		},
		Telemetry: SessionTelemetry{
			CmdStems:   []string{"pnpm install", "appship list"},
			ToolErrors: 1,
		},
	}
	if err := st.upsertSession(sess, "k1", 1, 1); err != nil {
		t.Fatal(err)
	}

	// 1. Valid SELECT including literal keyword 'delete' inside single quotes must succeed.
	res, err := st.QueryReadOnly(SQLQueryOpts{
		Query: `SELECT s.session_id, st.role, st.content FROM sessions s JOIN session_turns st ON st.session_id = s.session_id WHERE st.content LIKE '%delete%' ORDER BY st.turn_idx;`,
	})
	if err != nil {
		t.Fatalf("expected benign SELECT with quoted 'delete' to succeed, got: %v", err)
	}
	if res.RowCount != 1 || res.Rows[0][0] != "agy:test-sql" {
		t.Fatalf("unexpected rows: %+v", res)
	}

	// 2. Valid WITH CTE over session_telemetry succeeds.
	cteRes, err := st.QueryReadOnly(SQLQueryOpts{
		Query: `WITH errs AS (SELECT session_id, tool_errors, cmd_stems FROM session_telemetry WHERE tool_errors > 0) SELECT session_id, tool_errors, cmd_stems FROM errs`,
	})
	if err != nil || cteRes.RowCount != 1 {
		t.Fatalf("expected CTE query to succeed with 1 row, got res=%+v err=%v", cteRes, err)
	}

	// 3. Reject mutating, DDL, pragma, attach, multi-statement queries.
	badQueries := []string{
		"",
		"DELETE FROM sessions",
		"UPDATE sessions SET title = 'x'",
		"INSERT INTO meta(key, value) VALUES ('a', 'b')",
		"DROP TABLE sessions",
		"PRAGMA journal_mode = DELETE",
		"ATTACH DATABASE '/tmp/x.db' AS x",
		"SELECT 1; DROP TABLE sessions",
		"/* comment */ DELETE FROM session_turns",
		"SELECT * INTO newtab FROM sessions",
	}
	for _, bq := range badQueries {
		if _, err := st.QueryReadOnly(SQLQueryOpts{Query: bq}); err == nil {
			t.Fatalf("expected read-only guard to reject %q, but it succeeded", bq)
		}
	}

	// 4. Row cap sets Truncated = true.
	capRes, err := st.QueryReadOnly(SQLQueryOpts{
		Query:   `SELECT turn_idx, role FROM session_turns ORDER BY turn_idx`,
		MaxRows: 1,
	})
	if err != nil || capRes.RowCount != 1 || !capRes.Truncated {
		t.Fatalf("expected MaxRows=1 truncation, got res=%+v err=%v", capRes, err)
	}

	// 5. Cell cap truncates oversized strings cleanly.
	long := strings.Repeat("a", maxSQLCellRunes+200)
	cellRes, err := st.QueryReadOnly(SQLQueryOpts{Query: `SELECT '` + long + `' AS big`})
	if err != nil {
		t.Fatalf("unexpected cell truncation error: %v", err)
	}
	gotStr, _ := cellRes.Rows[0][0].(string)
	if len([]rune(gotStr)) != maxSQLCellRunes+1 {
		t.Fatalf("expected cell truncated to %d+ellipsis, got %d", maxSQLCellRunes, len([]rune(gotStr)))
	}

	// 6. Bare filenames passed to RecordSkillRef (e.g. "go.mod") must NOT be recorded as skills.
	tc := newTelemetryCollector()
	tc.RecordSkillRef("go.mod")
	tc.RecordSkillRef("README.md")
	tc.RecordSkillID("codegraph")
	tc.RecordSkillRef("/home/user/.agents/skills/deploy-local/SKILL.md")
	built := tc.Build()
	if len(built.SkillsLoaded) != 2 || built.SkillsLoaded[0] != "codegraph" || built.SkillsLoaded[1] != "deploy-local" {
		t.Fatalf("unexpected SkillsLoaded: %v", built.SkillsLoaded)
	}
}
