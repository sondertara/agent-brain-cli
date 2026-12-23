package tokenize

import (
	"slices"
	"strings"
	"testing"
)

func TestQueryNarrowStripsCJKParticlesAndNormalizesVariants(t *testing.T) {
	terms := QueryTerms("密码和秘钥不能存进笔记")
	// Should contain 密码 and normalized 密钥, and NOT noisy cross-boundary bigrams 码和 / 和秘 / 钥不.
	if !slices.Contains(terms, "密码") || !slices.Contains(terms, "密钥") {
		t.Fatalf("expected 密码 and normalized 密钥, got %v", terms)
	}
	for _, bad := range []string{"码和", "和秘", "钥不", "不能"} {
		if slices.Contains(terms, bad) {
			t.Fatalf("unexpected noisy bigram %q in %v", bad, terms)
		}
	}
}

func TestExpandAliasesEngineeringEquivalents(t *testing.T) {
	base := QueryTerms("国产老系统打包动态库版本太高")
	exp := ExpandAliases("国产老系统打包动态库版本太高", base)
	if !slices.Contains(exp, "glibc") {
		t.Fatalf("expected 动态库 to expand to glibc, got %v", exp)
	}
}

func TestDamerauLevenshtein1(t *testing.T) {
	if !DamerauLevenshtein1("typscript", "typescript") {
		t.Fatal("expected deletion distance 1 match")
	}
	if !DamerauLevenshtein1("mongod", "mongodb") {
		t.Fatal("expected insertion distance 1 match")
	}
	if !DamerauLevenshtein1("gilbc", "glibc") {
		t.Fatal("expected transposition distance 1 match")
	}
	if DamerauLevenshtein1("python", "golang") {
		t.Fatal("expected non-match")
	}
}

func TestProximityScore(t *testing.T) {
	filler := strings.Repeat("alpha beta gamma delta ", 40)
	nearDoc := filler + " schema migration error happened right here " + filler
	farDoc := "schema " + filler + " migration " + filler + " error"
	q := []string{"schema", "migration", "error"}
	near := ProximityScore(nearDoc, q, 40)
	far := ProximityScore(farDoc, q, 40)
	if near <= far || near < 0.99 {
		t.Fatalf("expected near (%.2f) > far (%.2f)", near, far)
	}
}
