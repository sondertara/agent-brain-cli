package defense

import (
	"strings"
	"testing"
)

func TestScanAndCheckWrite(t *testing.T) {
	secrets := []string{
		"Use token ghp_1234567890abcdefghij1234567890 for git",
		"OPENAI_API_KEY=sk-proj-abcdefghijklmnopqrstuvwxyz123456",
		"-----BEGIN OPENSSH PRIVATE KEY-----",
		"password=SuperSecretProductionPass99",
		"Authorization: Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abcdefghijk1234567890",
	}
	for _, s := range secrets {
		if err := CheckWrite(s); err == nil {
			t.Fatalf("expected CheckWrite to reject secret: %q", s)
		}
		red := Redact(s)
		if !strings.Contains(red, "[REDACTED:") {
			t.Fatalf("expected Redact to scrub secret: %q -> %q", s, red)
		}
	}

	safe := []string{
		"Never commit db.local.conf or apps.cred into git.",
		"Use placeholder password=your_password_here in docs.",
		"Kylin V10 glibc 2.31 requires manylinux_2_28 wheels.",
	}
	for _, s := range safe {
		if err := CheckWrite(s); err != nil {
			t.Fatalf("unexpected secret detection on safe text %q: %v", s, err)
		}
	}
}
