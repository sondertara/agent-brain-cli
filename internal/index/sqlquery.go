package index

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

const (
	defaultSQLMaxRows  = 50
	hardSQLMaxRows     = 200
	defaultSQLMaxChars = 16000
	hardSQLMaxChars    = 32000
	maxSQLCellRunes    = 1500
	sqlQueryTimeout    = 3 * time.Second
)

// SQLQueryOpts configures a restricted read-only analytical query over index.db.
type SQLQueryOpts struct {
	Query    string
	MaxRows  int
	MaxChars int
}

// SQLQueryResult returns bounded tabular output from a read-only SQL query.
type SQLQueryResult struct {
	Columns   []string `json:"columns"`
	Rows      [][]any  `json:"rows"`
	RowCount  int      `json:"row_count"`
	Truncated bool     `json:"truncated,omitempty"`
	ElapsedMs float64  `json:"elapsed_ms"`
}

var (
	sqlBlockCommentRe = regexp.MustCompile(`(?s)/\*.*?\*/`)
	sqlLineCommentRe  = regexp.MustCompile(`(?m)--[^\n]*`)
	sqlForbiddenKwRe  = regexp.MustCompile(`(?i)\b(attach|detach|pragma|vacuum|reindex|insert|update|delete|replace|create|drop|alter|load_extension|into)\b`)
	sqlAllowedStartRe = regexp.MustCompile(`(?i)^(select|with|explain)\b`)
)

// stripSQLStrings replaces single-quoted SQL string literals with empty quotes
// so keyword checks do not falsely reject benign filters like LIKE '%delete%'.
func stripSQLStrings(q string) string {
	var b strings.Builder
	b.Grow(len(q))
	inStr := false
	for i := 0; i < len(q); i++ {
		ch := q[i]
		if inStr {
			if ch == '\'' {
				if i+1 < len(q) && q[i+1] == '\'' {
					i++ // escaped quote ''
					continue
				}
				inStr = false
				b.WriteByte('\'')
			}
			continue
		}
		if ch == '\'' {
			inStr = true
			b.WriteByte('\'')
			continue
		}
		b.WriteByte(ch)
	}
	return b.String()
}

func validateReadOnlySQL(raw string) (string, error) {
	q := strings.TrimSpace(raw)
	if q == "" {
		return "", fmt.Errorf("sql query must not be empty")
	}
	// Strip comments & single-quoted literals for lexical validation only.
	noStr := stripSQLStrings(q)
	scrubbed := sqlBlockCommentRe.ReplaceAllString(noStr, " ")
	scrubbed = sqlLineCommentRe.ReplaceAllString(scrubbed, " ")
	scrubbed = strings.TrimSpace(scrubbed)
	if scrubbed == "" {
		return "", fmt.Errorf("sql query must not be empty")
	}
	// Allow at most a single trailing semicolon.
	trimmedSemi := strings.TrimRight(scrubbed, " \t\r\n;")
	if strings.Contains(trimmedSemi, ";") {
		return "", fmt.Errorf("multiple SQL statements are not allowed")
	}
	if !sqlAllowedStartRe.MatchString(trimmedSemi) {
		return "", fmt.Errorf("only read-only SELECT, WITH, or EXPLAIN queries are allowed")
	}
	if m := sqlForbiddenKwRe.FindString(trimmedSemi); m != "" {
		return "", fmt.Errorf("forbidden SQL keyword %q in read-only query", strings.ToUpper(m))
	}
	// Remove trailing semicolons from original query as well.
	return strings.TrimRight(q, " \t\r\n;"), nil
}

// QueryReadOnly executes a validated read-only SQL query using a dedicated
// SQLite mode=ro + query_only=ON connection with row, byte, and timeout caps.
func (s *Store) QueryReadOnly(opts SQLQueryOpts) (SQLQueryResult, error) {
	t0 := time.Now()
	cleanSQL, err := validateReadOnlySQL(opts.Query)
	if err != nil {
		return SQLQueryResult{}, err
	}
	maxRows := opts.MaxRows
	if maxRows <= 0 {
		maxRows = defaultSQLMaxRows
	}
	if maxRows > hardSQLMaxRows {
		maxRows = hardSQLMaxRows
	}
	maxChars := opts.MaxChars
	if maxChars <= 0 {
		maxChars = defaultSQLMaxChars
	}
	if maxChars > hardSQLMaxChars {
		maxChars = hardSQLMaxChars
	}

	dsn := fmt.Sprintf("file:%s?mode=ro&_pragma=query_only(ON)&_pragma=busy_timeout(3000)", s.dbPath)
	roDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return SQLQueryResult{}, fmt.Errorf("open read-only index: %w", err)
	}
	defer roDB.Close()
	roDB.SetMaxOpenConns(1)

	ctx, cancel := context.WithTimeout(context.Background(), sqlQueryTimeout)
	defer cancel()

	rows, err := roDB.QueryContext(ctx, cleanSQL)
	if err != nil {
		return SQLQueryResult{}, fmt.Errorf("query failed: %w", err)
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil {
		return SQLQueryResult{}, err
	}

	res := SQLQueryResult{
		Columns: cols,
		Rows:    make([][]any, 0),
	}
	usedChars := 0
	for rows.Next() {
		if len(res.Rows) >= maxRows {
			res.Truncated = true
			break
		}
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return SQLQueryResult{}, err
		}
		row := make([]any, len(cols))
		for i, v := range vals {
			switch tv := v.(type) {
			case []byte:
				str := string(tv)
				row[i] = truncateSQLCell(str)
			case string:
				row[i] = truncateSQLCell(tv)
			default:
				row[i] = tv
			}
		}
		rb, _ := json.Marshal(row)
		if len(res.Rows) > 0 && usedChars+len(rb) > maxChars {
			res.Truncated = true
			break
		}
		usedChars += len(rb)
		res.Rows = append(res.Rows, row)
	}
	if err := rows.Err(); err != nil {
		return SQLQueryResult{}, err
	}
	res.RowCount = len(res.Rows)
	res.ElapsedMs = float64(time.Since(t0).Microseconds()) / 1000.0
	return res, nil
}

func truncateSQLCell(s string) string {
	r := []rune(s)
	if len(r) <= maxSQLCellRunes {
		return s
	}
	return string(r[:maxSQLCellRunes]) + "…"
}
