package defense

import (
	"fmt"
	"regexp"
	"strings"
)

type rule struct {
	name string
	re   *regexp.Regexp
}

// Finding represents a detected secret or credential pattern without echoing raw secret bytes.
type Finding struct {
	Rule    string `json:"rule"`
	Context string `json:"context,omitempty"`
}

var rules = []rule{
	{name: "private_key", re: regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)},
	{name: "github_token", re: regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}\b`)},
	{name: "github_pat", re: regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}\b`)},
	{name: "openai_key", re: regexp.MustCompile(`\bsk-(?:proj-|live-|test-)?[A-Za-z0-9_-]{24,}\b`)},
	{name: "anthropic_key", re: regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{20,}\b`)},
	{name: "google_api_key", re: regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{30,}\b`)},
	{name: "aws_access_key", re: regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)},
	{name: "slack_token", re: regexp.MustCompile(`\bxox[baprs]-[0-9A-Za-z-]{16,}\b`)},
	{name: "bearer_token", re: regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]{28,}\b`)},
	{name: "jwt_token", re: regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{12,}\.eyJ[A-Za-z0-9_-]{12,}\.[A-Za-z0-9_-]{12,}\b`)},
	{name: "inline_credential", re: regexp.MustCompile(`(?i)\b(?:password|passwd|api_key|apikey|secret_key|access_token|refresh_token|client_secret)\s*[:=]\s*["']?[A-Za-z0-9._~+/!@#$%^&*-]{12,}["']?`)},
}

var placeholderWords = []string{
	"example", "placeholder", "your_", "your-", "<token>", "<secret>", "<key>",
	"changeme", "dummy", "redacted", "xxxxxxxx",
}

func isPlaceholder(match string) bool {
	low := strings.ToLower(match)
	for _, w := range placeholderWords {
		if strings.Contains(low, w) {
			return true
		}
	}
	return false
}

// Scan inspects text for secret/credential patterns and returns findings.
func Scan(text string) []Finding {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	var out []Finding
	seen := make(map[string]bool)
	for _, r := range rules {
		matches := r.re.FindAllString(text, -1)
		for _, m := range matches {
			if isPlaceholder(m) {
				continue
			}
			if !seen[r.name] {
				seen[r.name] = true
				out = append(out, Finding{Rule: r.name})
			}
		}
	}
	return out
}

// CheckWrite returns a descriptive error if text contains secrets/credentials.
func CheckWrite(text string) error {
	findings := Scan(text)
	if len(findings) == 0 {
		return nil
	}
	names := make([]string, 0, len(findings))
	for _, f := range findings {
		names = append(names, f.Rule)
	}
	return fmt.Errorf("memory defense blocked write: detected potential secret (%s)", strings.Join(names, ", "))
}

// Redact replaces matched secret values with [REDACTED:<rule>] for safe L2 indexing.
func Redact(text string) string {
	res := text
	for _, r := range rules {
		res = r.re.ReplaceAllStringFunc(res, func(m string) string {
			if isPlaceholder(m) {
				return m
			}
			return "[REDACTED:" + r.name + "]"
		})
	}
	return res
}
