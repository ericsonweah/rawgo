package validation_test

import (
	"net/url"
	"regexp"
	"strings"
	"testing"

	"rawgo.local/primitives/validation"
)

func TestValidatorRulesAndUnicodeSupport(t *testing.T) {
	v := validation.New()
	v.Required("title", "   ", "Incident Title").
		MinLen("summary", "ab", 5, "Summary").
		MaxLen("code", "123456", 4, "Code").
		Email("email", "not-an-email", "Email").
		In("severity", "extreme", []string{"low", "medium", "high", "critical"}, "Severity").
		IntRange("priority", "99", 1, 5, "Priority").
		HTTPURL("webhook", "javascript:alert(1)", "Webhook URL").
		NoControlChars("notes", "bad\x00null", "Notes").
		Pattern("slug", "Bad Slug!", regexp.MustCompile(`^[a-z0-9-]+$`), "Slug must be lowercase alphanumeric.")

	if v.Valid() {
		t.Fatal("expected validator to fail")
	}
	errs := v.Errors()
	for _, field := range []string{"title", "summary", "code", "email", "severity", "priority", "webhook", "notes", "slug"} {
		if !errs.HasField(field) {
			t.Errorf("expected validation error on field %q", field)
		}
	}
	if !strings.Contains(errs.Error(), "Incident Title is required.") {
		t.Errorf("unexpected error string: %s", errs.Error())
	}

	// Verify valid inputs including international Unicode names
	v2 := validation.New()
	v2.Required("name", "Élodie Sørensen-山田", "Full Name").
		MinLen("name", "Élodie Sørensen-山田", 5, "Full Name").
		MaxLen("name", "Élodie Sørensen-山田", 30, "Full Name").
		Email("email", "elodie@example.org", "Email").
		In("severity", "critical", []string{"low", "medium", "high", "critical"}, "Severity").
		IntRange("priority", "1", 1, 5, "Priority").
		HTTPURL("webhook", "https://hooks.example.org/incident", "Webhook URL").
		NoControlChars("notes", "Line 1\nLine 2", "Notes")

	if !v2.Valid() {
		t.Fatalf("expected valid input to pass, got errors: %v", v2.Errors())
	}
}

func TestSanitizeOldInputStripsSensitiveFields(t *testing.T) {
	form := url.Values{
		"email":            {"alice@example.com"},
		"title":            {"Database latency spike"},
		"password":         {"SecretPass123!"},
		"current_password": {"OldPass123!"},
		"_csrf":            {"csrf-token-value"},
		"api_key_custom":   {"custom-secret"},
	}
	old := validation.SanitizeOldInput(form, "api_key_custom")
	if old["email"] != "alice@example.com" || old["title"] != "Database latency spike" {
		t.Errorf("safe fields not preserved: %+v", old)
	}
	for _, forbidden := range []string{"password", "current_password", "_csrf", "api_key_custom"} {
		if _, exists := old[forbidden]; exists {
			t.Errorf("sensitive field %q leaked into OldInput: %+v", forbidden, old)
		}
	}
}
