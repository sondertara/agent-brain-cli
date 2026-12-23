package tokenize

import (
	"strings"
	"unicode"
)

// cjkStopRunes are high-frequency Chinese grammatical particles and interrogatives
// stripped ONLY on the query side (Index-Wide, Query-Narrow) to prevent noisy
// cross-word bigrams like "码和" / "钥不". Domain-bearing characters like 中/上/下/无
// are intentionally NOT included.
var cjkStopRunes = map[rune]bool{
	'的': true, '了': true, '着': true, '过': true,
	'和': true, '与': true, '及': true, '或': true,
	'在': true, '是': true, '有': true, '把': true, '被': true, '将': true,
	'不': true, '没': true, '能': true, '可': true, '要': true, '想': true, '会': true,
	'都': true, '也': true, '就': true, '才': true, '又': true, '还': true, '再': true,
	'很': true, '太': true, '更': true, '最': true,
	'这': true, '那': true, '哪': true, '什': true, '么': true, '怎': true, '样': true,
	'吗': true, '呢': true, '啊': true, '吧': true, '呀': true, '嘛': true,
	'请': true, '帮': true, '我': true, '你': true, '他': true, '它': true, '们': true,
	'个': true, '些': true, '种': true,
}

// asciiStopWords are English grammatical stopwords and question words removed on the query side.
var asciiStopWords = map[string]bool{
	"the": true, "and": true, "for": true, "with": true, "from": true,
	"that": true, "this": true, "these": true, "those": true,
	"what": true, "when": true, "where": true, "which": true, "how": true, "why": true, "who": true,
	"does": true, "did": true, "can": true, "could": true, "should": true, "would": true,
	"are": true, "was": true, "were": true, "been": true, "have": true, "has": true, "had": true,
	"into": true, "about": true, "not": true, "but": true, "use": true, "using": true, "need": true,
	"our": true, "your": true, "its": true, "any": true, "all": true,
}

// canonicalMap normalizes deterministic orthographic variants (e.g. 秘钥 -> 密钥, 登陆 -> 登录)
// on BOTH index and query sides with zero semantic drift.
var canonicalMap = map[string]string{
	"秘钥": "密钥",
	"登陆": "登录",
	"帐号": "账号",
	"帐户": "账户",
	"缺省": "默认",
	"拷贝": "复制",
}

// engineeringAliases maps a small, high-precision set of deterministic CN/EN engineering
// equivalents used ONLY in Rung 2 (relaxed query expansion), never inflating Rung 1 exact search.
var engineeringAliases = map[string][]string{
	"密钥":  {"口令", "密码", "secret", "token"},
	"密码":  {"口令", "密钥", "password"},
	"口令":  {"密码", "密钥"},
	"麒麟":  {"kylin", "glibc"},
	"kylin": {"麒麟", "glibc"},
	"动态库": {"glibc", "manylinux", "so"},
	"沙箱":  {"sandbox", "bwrap"},
	"sandbox": {"沙箱", "bwrap"},
	"bwrap": {"沙箱", "sandbox"},
	"离线":  {"offline"},
	"offline": {"离线"},
	"缩略图": {"thumbnail"},
	"thumbnail": {"缩略图"},
	"路径遍历": {"traversal"},
	"端口":  {"port"},
	"port": {"端口"},
	"迁移":  {"migration"},
	"migration": {"迁移"},
	"截屏":  {"screenshot", "capture"},
	"多显示器": {"多屏", "screen"},
	"高分屏": {"dpr", "hidpi"},
}

// IndexText converts mixed Chinese/English/code text into space-separated tokens
// optimized for SQLite FTS5 BM25 matching (Index-Wide):
//   - CJK runs produce overlapping bigrams (plus single char for 1-char runs)
//     and deterministic orthographic normalizations (e.g. 秘钥 -> 密钥)
//   - ASCII/code tokens preserve full lowercase identifier, split camelCase/snake_case/
//     kebab-case parts, and emit a lightweight ASCII stem for inflection folding.
func IndexText(s string) string {
	toks := extractInternal(s, false, false)
	return strings.Join(toks, " ")
}

// QueryTerms extracts unique normalized search terms from a user or agent query (Query-Narrow):
// strips Chinese grammatical particles/interrogatives before CJK bigramming and drops English stopwords.
func QueryTerms(q string) []string {
	return extractInternal(q, true, true)
}

// ExpandAliases returns unique query terms plus small deterministic engineering equivalents
// for Rung 2 (relaxed) search.
func ExpandAliases(q string, baseTerms []string) []string {
	seen := make(map[string]struct{}, len(baseTerms)*2)
	var out []string
	add := func(t string) {
		t = strings.Trim(strings.ToLower(t), "._-")
		if t == "" {
			return
		}
		if _, ok := seen[t]; ok {
			return
		}
		seen[t] = struct{}{}
		out = append(out, t)
	}
	for _, t := range baseTerms {
		add(t)
	}
	lowQ := strings.ToLower(q)
	for key, aliases := range engineeringAliases {
		matched := strings.Contains(lowQ, key)
		if !matched {
			for _, t := range baseTerms {
				if t == key {
					matched = true
					break
				}
			}
		}
		if matched {
			for _, al := range aliases {
				for _, tok := range extractInternal(al, true, false) {
					add(tok)
				}
			}
		}
	}
	if len(out) > 28 {
		out = out[:28]
	}
	return out
}

// BuildFTSQuery builds a safe SQLite FTS5 MATCH expression from a query string.
// When strictAnd is true, terms are joined with AND; otherwise OR.
func BuildFTSQuery(q string, strictAnd bool) (string, []string) {
	terms := QueryTerms(q)
	return BuildFTSExprFromTerms(terms, strictAnd), terms
}

// BuildFTSExprFromTerms turns pre-extracted terms into a safe SQLite FTS5 MATCH expression.
func BuildFTSExprFromTerms(terms []string, strictAnd bool) string {
	if len(terms) == 0 {
		return ""
	}
	if len(terms) > 24 {
		terms = terms[:24]
	}
	quoted := make([]string, 0, len(terms))
	for _, t := range terms {
		escaped := strings.ReplaceAll(t, `"`, "")
		if escaped == "" {
			continue
		}
		quoted = append(quoted, `"`+escaped+`"`)
	}
	if len(quoted) == 0 {
		return ""
	}
	op := " OR "
	if strictAnd {
		op = " AND "
	}
	return strings.Join(quoted, op)
}

// Extract tokenizes s (index-wide). When unique is true, duplicates are removed preserving order.
func Extract(s string, unique bool) []string {
	return extractInternal(s, unique, false)
}

func extractInternal(s string, unique bool, queryMode bool) []string {
	if s == "" {
		return nil
	}
	var out []string
	var seen map[string]struct{}
	if unique {
		seen = make(map[string]struct{}, 32)
	}
	emit := func(tok string) {
		tok = strings.Trim(tok, "._-")
		if tok == "" {
			return
		}
		if canon, ok := canonicalMap[tok]; ok {
			tok = canon
		}
		if unique {
			if _, ok := seen[tok]; ok {
				return
			}
			seen[tok] = struct{}{}
		}
		out = append(out, tok)
	}

	runes := []rune(s)
	n := len(runes)
	i := 0
	for i < n {
		r := runes[i]
		if isCJK(r) {
			if queryMode && cjkStopRunes[r] {
				i++
				continue
			}
			j := i + 1
			for j < n && isCJK(runes[j]) {
				if queryMode && cjkStopRunes[runes[j]] {
					break
				}
				j++
			}
			run := runes[i:j]
			if len(run) == 1 {
				if !queryMode {
					emit(string(run))
				}
			} else {
				for k := 0; k < len(run)-1; k++ {
					bg := string(run[k : k+2])
					emit(bg)
				}
			}
			i = j
			continue
		}
		if isIdentStart(r) {
			j := i + 1
			for j < n && isIdentCont(runes[j]) {
				j++
			}
			raw := string(runes[i:j])
			low := strings.ToLower(strings.Trim(raw, "._-"))
			if len(low) >= 2 || (len(low) == 1 && unicode.IsLetter(runes[i])) {
				if queryMode && asciiStopWords[low] {
					i = j
					continue
				}
				emit(low)
				if !queryMode {
					if st := StemASCII(low); st != "" && st != low {
						emit(st)
					}
				}
				// Split camelCase and separators into sub-tokens so e.g.
				// `SchemaMigrationService` -> `schema`, `migration`, `service`.
				for _, part := range splitCodeParts(raw) {
					if part != low && len(part) >= 2 {
						if queryMode && asciiStopWords[part] {
							continue
						}
						emit(part)
						if !queryMode {
							if st := StemASCII(part); st != "" && st != part {
								emit(st)
							}
						}
					}
				}
			}
			i = j
			continue
		}
		i++
	}
	if queryMode && len(out) > 24 {
		out = out[:24]
	}
	return out
}

// StemASCII performs lightweight, conservative English inflection folding
// (e.g. migrating/migrated -> migrat, retries -> retri, containers -> container)
// without mangling short identifiers or non-ASCII tokens.
func StemASCII(tok string) string {
	if len(tok) < 5 {
		return tok
	}
	for i := 0; i < len(tok); i++ {
		if tok[i] < 'a' || tok[i] > 'z' {
			return tok
		}
	}
	switch {
	case strings.HasSuffix(tok, "ies") && len(tok) >= 5:
		return tok[:len(tok)-3] + "y"
	case strings.HasSuffix(tok, "ing") && len(tok) >= 6:
		return tok[:len(tok)-3]
	case strings.HasSuffix(tok, "ed") && len(tok) >= 5:
		return tok[:len(tok)-2]
	case strings.HasSuffix(tok, "es") && len(tok) >= 5 && !strings.HasSuffix(tok, "ses"):
		return tok[:len(tok)-2]
	case strings.HasSuffix(tok, "s") && len(tok) >= 5 && !strings.HasSuffix(tok, "ss") && !strings.HasSuffix(tok, "us"):
		return tok[:len(tok)-1]
	}
	return tok
}

// DamerauLevenshtein1 returns true iff ASCII strings a and b have Damerau-Levenshtein
// edit distance <= 1 (exact match, 1 substitution, 1 insertion/deletion, or 1 adjacent swap).
func DamerauLevenshtein1(a, b string) bool {
	if a == b {
		return true
	}
	la, lb := len(a), len(b)
	diff := la - lb
	if diff < -1 || diff > 1 {
		return false
	}
	if la == lb {
		mismatches := 0
		var idx [2]int
		for i := 0; i < la; i++ {
			if a[i] != b[i] {
				if mismatches >= 2 {
					return false
				}
				idx[mismatches] = i
				mismatches++
			}
		}
		if mismatches == 1 {
			return true
		}
		// Adjacent transposition
		return mismatches == 2 && idx[1] == idx[0]+1 && a[idx[0]] == b[idx[1]] && a[idx[1]] == b[idx[0]]
	}
	// Length differs by 1: ensure shorter is s, longer is l.
	s, l := a, b
	if la > lb {
		s, l = b, a
	}
	i, j, skipped := 0, 0, false
	for i < len(s) && j < len(l) {
		if s[i] == l[j] {
			i++
			j++
			continue
		}
		if skipped {
			return false
		}
		skipped = true
		j++
	}
	return true
}

// IsPureASCIIWord returns true if tok contains only lowercase ASCII letters/digits and len >= 4.
func IsPureASCIIWord(tok string) bool {
	if len(tok) < 4 {
		return false
	}
	hasAlpha := false
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		if c >= 'a' && c <= 'z' {
			hasAlpha = true
			continue
		}
		if c >= '0' && c <= '9' {
			continue
		}
		return false
	}
	return hasAlpha
}

// ProximityScore computes the maximum fraction of distinct ASCII query terms that
// co-occur inside any sliding window of windowSize tokens in docText.
// Guards (from Brain4Agent D-042):
//   - Only ASCII terms participate (CJK bigrams already encode adjacency)
//   - Skips short docs (< 3*windowSize tokens) and tiny queries (< 2 ASCII terms)
func ProximityScore(docText string, queryTerms []string, windowSize int) float64 {
	if windowSize <= 0 {
		windowSize = 40
	}
	var asciiQ []string
	qSet := make(map[string]bool)
	for _, t := range queryTerms {
		if len(t) >= 2 && isASCIIOnly(t) && !qSet[t] {
			qSet[t] = true
			asciiQ = append(asciiQ, t)
		}
	}
	if len(asciiQ) < 2 {
		return 0
	}
	docToks := extractInternal(docText, false, false)
	if len(docToks) < windowSize*3 {
		return 0
	}
	counts := make(map[string]int, len(asciiQ))
	distinct := 0
	best := 0
	for i, tok := range docToks {
		if qSet[tok] {
			if counts[tok] == 0 {
				distinct++
			}
			counts[tok]++
		}
		if i >= windowSize {
			old := docToks[i-windowSize]
			if qSet[old] {
				counts[old]--
				if counts[old] == 0 {
					distinct--
				}
			}
		}
		if distinct > best {
			best = distinct
			if best == len(asciiQ) {
				return 1.0
			}
		}
	}
	return float64(best) / float64(len(asciiQ))
}

func isASCIIOnly(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] > 127 {
			return false
		}
	}
	return true
}

func isCJK(r rune) bool {
	return (r >= 0x4E00 && r <= 0x9FFF) ||
		(r >= 0x3400 && r <= 0x4DBF) ||
		(r >= 0xF900 && r <= 0xFAFF)
}

func isIdentStart(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}

func isIdentCont(r rune) bool {
	return isIdentStart(r) || r == '_' || r == '-' || r == '.'
}

func splitCodeParts(raw string) []string {
	var parts []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			parts = append(parts, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	rs := []rune(raw)
	for i, r := range rs {
		if r == '_' || r == '-' || r == '.' {
			flush()
			continue
		}
		if i > 0 && unicode.IsUpper(r) {
			prev := rs[i-1]
			nextLower := i+1 < len(rs) && unicode.IsLower(rs[i+1])
			if unicode.IsLower(prev) || (unicode.IsUpper(prev) && nextLower) {
				flush()
			}
		}
		cur = append(cur, r)
	}
	flush()
	return parts
}
