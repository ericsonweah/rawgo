package i18n

import (
	"strings"
	"testing"
)

func FuzzAcceptLanguageAndICUFormat(f *testing.F) {
	f.Add("en-US,fr-CA;q=0.8,ar-EG;q=0.5", "{count, plural, =0 {none} one {# item for {user}} other {# items for {user}}}", "<img src=x onerror=alert(1)>", 5)
	f.Add("zh-Hant-HK;q=0.9,*;q=0.1", "{role, select, admin {Admin {user}} other {Guest {user}}}", "Alice & <Bob>", 1)
	f.Add("invalid;;q=999,ru-RU", "Plain {user} message", "Eve", 21)

	supported := []string{"en-US", "fr-CA", "ar-EG", "ru-RU", "zh-Hant-HK"}
	f.Fuzz(func(t *testing.T, header, tmpl, untrustedUser string, count int) {
		loc := NegotiateAcceptLanguage(header, supported, "en-US")
		if loc == "" {
			t.Fatal("NegotiateAcceptLanguage returned empty locale")
		}
		out, err := FormatMessage(loc, tmpl, map[string]any{
			"user":  untrustedUser,
			"count": count,
			"role":  "admin",
		}, true)
		if err == nil {
			// Verify untrusted "<script" or "<img" in user parameter is escaped when tmpl itself has no raw HTML tags
			if !strings.Contains(tmpl, "<") && strings.Contains(out, "<") {
				t.Fatalf("unescaped '<' leaked into FormatMessage output: %q", out)
			}
		}
	})
}
