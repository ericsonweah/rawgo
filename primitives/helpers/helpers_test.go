package helpers_test

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/helpers"
)

func TestStringAndTextHelpers(t *testing.T) {
	if got := helpers.ToSnake("HTTPGatewayV2Router"); got != "http_gateway_v2_router" {
		t.Fatalf("ToSnake = %q, want http_gateway_v2_router", got)
	}
	if got := helpers.ToKebab("HTTPGatewayV2Router"); got != "http-gateway-v2-router" {
		t.Fatalf("ToKebab = %q, want http-gateway-v2-router", got)
	}
	if got := helpers.ToCamel("http_gateway_router"); got != "httpGatewayRouter" {
		t.Fatalf("ToCamel = %q, want httpGatewayRouter", got)
	}
	if got := helpers.ToPascal("http_gateway_router"); got != "HttpGatewayRouter" {
		t.Fatalf("ToPascal = %q, want HttpGatewayRouter", got)
	}
	if got := helpers.ToSlug("Café & Résumé 2026!"); got != "cafe-resume-2026" {
		t.Fatalf("ToSlug = %q, want cafe-resume-2026", got)
	}

	if got := helpers.PadLeft("42", 5, '0'); got != "00042" {
		t.Fatalf("PadLeft = %q, want 00042", got)
	}
	if got := helpers.PadRight("go", 5, '.'); got != "go..." {
		t.Fatalf("PadRight = %q, want go...", got)
	}
	if got := helpers.PadCenter("go", 6, '-'); got != "--go--" {
		t.Fatalf("PadCenter = %q, want --go--", got)
	}

	if got := helpers.TruncateMiddle("abcdefghij", 7, "..."); got != "ab...ij" {
		t.Fatalf("TruncateMiddle = %q, want ab...ij", got)
	}
	if got := helpers.TruncateWords("one two three four five", 3, "..."); got != "one two three..." {
		t.Fatalf("TruncateWords = %q", got)
	}

	wrapped := helpers.WordWrap("alpha beta gamma delta", 10)
	if wrapped != "alpha beta\ngamma\ndelta" {
		t.Fatalf("WordWrap = %q", wrapped)
	}

	dedented := helpers.Dedent("    line1\n      line2\n    line3")
	if dedented != "line1\n  line2\nline3" {
		t.Fatalf("Dedent = %q", dedented)
	}
	if got := helpers.IndentLines("a\nb", "  "); got != "  a\n  b" {
		t.Fatalf("IndentLines = %q", got)
	}

	val, ok := helpers.Between("prefix[payload]suffix", "[", "]")
	if !ok || val != "payload" {
		t.Fatalf("Between = %q, %v", val, ok)
	}
	if got := helpers.Before("user@example.com", "@"); got != "user" {
		t.Fatalf("Before = %q", got)
	}
	if got := helpers.After("user@example.com", "@"); got != "example.com" {
		t.Fatalf("After = %q", got)
	}
	if got := helpers.EnsurePrefix("path", "/"); got != "/path" {
		t.Fatalf("EnsurePrefix = %q", got)
	}
	if got := helpers.EnsureSuffix("file", ".json"); got != "file.json" {
		t.Fatalf("EnsureSuffix = %q", got)
	}
	if got := helpers.CollapseSpaces("  a   b \t c  "); got != "a b c" {
		t.Fatalf("CollapseSpaces = %q", got)
	}
	if got := helpers.StripControlChars("hello\x00\x07world\n"); got != "helloworld\n" {
		t.Fatalf("StripControlChars = %q", got)
	}

	tokens, err := helpers.TokenizeQuoted(`deploy --env "production us-east" --tag 'v1.2.0' --note escaped\ space`)
	if err != nil {
		t.Fatalf("TokenizeQuoted error: %v", err)
	}
	if len(tokens) != 7 || tokens[2] != "production us-east" || tokens[4] != "v1.2.0" || tokens[6] != "escaped space" {
		t.Fatalf("unexpected tokens: %#v", tokens)
	}
	if _, err := helpers.TokenizeQuoted(`unclosed "quote`); !errors.Is(err, helpers.ErrUnclosedQuote) {
		t.Fatalf("expected ErrUnclosedQuote, got %v", err)
	}

	interp := helpers.TemplateInterpolate("Hello {{ name }}, env={{env}}!", map[string]string{
		"name": "Ada",
		"env":  "prod",
	})
	if interp != "Hello Ada, env=prod!" {
		t.Fatalf("TemplateInterpolate = %q", interp)
	}
}

func TestNumberAndMathHelpers(t *testing.T) {
	if got := helpers.Clamp(15, 0, 10); got != 10 {
		t.Fatalf("Clamp = %d, want 10", got)
	}
	if !helpers.InRange(5, 1, 10) || helpers.InRange(11, 1, 10) {
		t.Fatalf("InRange failed")
	}
	if !helpers.ApproxEqual(helpers.Remap(5, 0, 10, 0, 100), 50, 1e-9) {
		t.Fatalf("Remap failed")
	}
	if got := helpers.RoundToPlaces(3.14159, 2); !helpers.ApproxEqual(got, 3.14, 1e-9) {
		t.Fatalf("RoundToPlaces = %v", got)
	}

	if _, err := helpers.CheckedAddInt64(math.MaxInt64, 1); !errors.Is(err, helpers.ErrIntegerOverflow) {
		t.Fatalf("expected overflow on MaxInt64 + 1, got %v", err)
	}
	if _, err := helpers.CheckedSubInt64(math.MinInt64, 1); !errors.Is(err, helpers.ErrIntegerOverflow) {
		t.Fatalf("expected overflow on MinInt64 - 1, got %v", err)
	}
	if _, err := helpers.CheckedMulInt64(math.MinInt64, -1); !errors.Is(err, helpers.ErrIntegerOverflow) {
		t.Fatalf("expected overflow on MinInt64 * -1, got %v", err)
	}
	if _, err := helpers.CheckedDivInt64(math.MinInt64, -1); !errors.Is(err, helpers.ErrIntegerOverflow) {
		t.Fatalf("expected overflow on MinInt64 / -1, got %v", err)
	}
	if _, err := helpers.CheckedDivInt64(10, 0); !errors.Is(err, helpers.ErrDivisionByZero) {
		t.Fatalf("expected ErrDivisionByZero, got %v", err)
	}

	stats, err := helpers.SummarizeNumbers([]float64{10, 20, 30, 40, 50})
	if err != nil {
		t.Fatalf("SummarizeNumbers: %v", err)
	}
	if stats.Count != 5 || stats.Sum != 150 || stats.Mean != 30 || stats.Median != 30 || stats.Min != 10 || stats.Max != 50 {
		t.Fatalf("unexpected StatsSummary: %+v", stats)
	}

	if got := helpers.FormatThousands(-1234567, ','); got != "-1,234,567" {
		t.Fatalf("FormatThousands = %q", got)
	}
	if got := helpers.FormatBytesIEC(1048576); got != "1.00 MiB" {
		t.Fatalf("FormatBytesIEC = %q", got)
	}
	if got := helpers.FormatPercentage(0.875, 1); got != "87.5%" {
		t.Fatalf("FormatPercentage = %q", got)
	}
}

func TestDateTimeAndDurationHelpers(t *testing.T) {
	loc := time.FixedZone("EST", -5*3600)
	jan31 := time.Date(2024, time.January, 31, 14, 30, 0, 0, loc) // 2024 is a leap year
	febClamped := helpers.AddMonthsClamped(jan31, 1)
	if febClamped.Month() != time.February || febClamped.Day() != 29 || febClamped.Location() != loc {
		t.Fatalf("AddMonthsClamped leap year = %v, want 2024-02-29", febClamped)
	}

	qStart := helpers.StartOfQuarter(time.Date(2026, time.May, 19, 10, 0, 0, 0, loc))
	if qStart.Month() != time.April || qStart.Day() != 1 {
		t.Fatalf("StartOfQuarter = %v", qStart)
	}

	fri := time.Date(2026, time.November, 6, 9, 0, 0, 0, time.UTC) // Friday
	monHoliday := time.Date(2026, time.November, 9, 0, 0, 0, 0, time.UTC)
	nextBiz := helpers.AddBusinessDays(fri, 1, monHoliday)
	if nextBiz.Weekday() != time.Tuesday || nextBiz.Day() != 10 {
		t.Fatalf("AddBusinessDays skipping weekend + Monday holiday = %v, want Tuesday Nov 10", nextBiz)
	}
	if diff := helpers.BusinessDaysBetween(fri, nextBiz, monHoliday); diff != 1 {
		t.Fatalf("BusinessDaysBetween = %d, want 1", diff)
	}

	tr1, err := helpers.NewTimeRange(fri, fri.Add(4*time.Hour))
	if err != nil {
		t.Fatalf("NewTimeRange: %v", err)
	}
	tr2, _ := helpers.NewTimeRange(fri.Add(2*time.Hour), fri.Add(6*time.Hour))
	inter, ok := tr1.Intersection(tr2)
	if !ok || inter.Duration() != 2*time.Hour {
		t.Fatalf("Intersection = %+v, ok=%v", inter, ok)
	}
	if chunks := tr1.SplitByDuration(90 * time.Minute); len(chunks) != 3 {
		t.Fatalf("SplitByDuration count = %d, want 3", len(chunks))
	}

	dur, err := helpers.ParseHumanDuration("1w2d3h")
	if err != nil || dur != (9*24+3)*time.Hour {
		t.Fatalf("ParseHumanDuration = %v, err=%v", dur, err)
	}
	if formatted := helpers.FormatHumanDuration(dur); formatted != "9d 3h" {
		t.Fatalf("FormatHumanDuration = %q, want '9d 3h'", formatted)
	}
	if rel := helpers.RelativeTime(fri.Add(3*time.Hour), fri); rel != "in 3 hours" {
		t.Fatalf("RelativeTime = %q", rel)
	}
}

func TestCollectionsValuesAndConversions(t *testing.T) {
	if got := helpers.Coalesce("", "", "fallback", "ignored"); got != "fallback" {
		t.Fatalf("Coalesce = %q", got)
	}
	diff := helpers.DiffSlices([]string{"a", "b", "c"}, []string{"b", "c", "d"})
	if len(diff.Added) != 1 || diff.Added[0] != "d" || len(diff.Removed) != 1 || diff.Removed[0] != "a" || len(diff.Unchanged) != 2 {
		t.Fatalf("unexpected DiffSlices: %+v", diff)
	}
	if !helpers.ContainsAll([]int{1, 2, 3, 4}, []int{2, 4}) {
		t.Fatalf("ContainsAll failed")
	}
	rot := helpers.RotateSlice([]int{1, 2, 3, 4}, 1)
	if rot[0] != 2 || rot[3] != 1 {
		t.Fatalf("RotateSlice = %v", rot)
	}

	m := helpers.MergeMaps(map[string]int{"a": 1, "b": 2}, map[string]int{"b": 20, "c": 30})
	picked := helpers.PickMap(m, "b", "c")
	if len(picked) != 2 || picked["b"] != 20 {
		t.Fatalf("PickMap = %+v", picked)
	}
	omitted := helpers.OmitMap(m, "a")
	if _, exists := omitted["a"]; exists {
		t.Fatalf("OmitMap failed to omit 'a'")
	}

	if v, err := helpers.ToInt64("98765"); err != nil || v != 98765 {
		t.Fatalf("ToInt64 = %d, err=%v", v, err)
	}
	if _, err := helpers.ToInt64(uint64(math.MaxUint64)); err == nil {
		t.Fatalf("expected ConversionError on uint64 > MaxInt64")
	}
	if b, err := helpers.ToBool("yes"); err != nil || !b {
		t.Fatalf("ToBool('yes') = %v, err=%v", b, err)
	}
}

func TestURLsPathsAndControlFlowHelpers(t *testing.T) {
	ub, err := helpers.ParseURLBuilder("https://user:supersecret@api.example.com:443/v1")
	if err != nil {
		t.Fatalf("ParseURLBuilder: %v", err)
	}
	ub.JoinPath("users", "profile").SetQuery("api_key", "rk_live_123").SetQuery("page", "2")
	redacted := ub.RedactedString()
	if strings.Contains(redacted, "supersecret") || strings.Contains(redacted, "rk_live_123") {
		t.Fatalf("RedactedString leaked secret: %s", redacted)
	}

	norm, err := helpers.NormalizeURL("HTTPS://Example.COM:443/a/b/../c?z=1&a=2")
	if err != nil || norm != "https://example.com/a/c?a=2&z=1" {
		t.Fatalf("NormalizeURL = %q, err=%v", norm, err)
	}

	if _, err := helpers.SafeJoinPath("/var/data/uploads", "../../etc/passwd"); !errors.Is(err, helpers.ErrPathTraversal) {
		t.Fatalf("expected ErrPathTraversal, got %v", err)
	}
	safePath, err := helpers.SafeJoinPath("/var/data/uploads", "tenant-1", "report.pdf")
	if err != nil || !strings.HasSuffix(safePath, "tenant-1/report.pdf") {
		t.Fatalf("SafeJoinPath = %q, err=%v", safePath, err)
	}

	if got := helpers.SanitizeFilename("../CON.txt", '_'); got != "_CON.txt" {
		t.Fatalf("SanitizeFilename = %q", got)
	}
	if got := helpers.MaskEmail("alice.smith@example.com"); got != "a***h@example.com" {
		t.Fatalf("MaskEmail = %q", got)
	}

	// Panic recovery & LIFO CloserGroup
	err = helpers.SafeRun(func() error {
		panic("boom")
	})
	var recErr *helpers.RecoveredError
	if !errors.As(err, &recErr) || recErr.Value != "boom" {
		t.Fatalf("expected *RecoveredError, got %v", err)
	}

	var closeOrder []int
	var cg helpers.CloserGroup
	cg.AddFunc(func() error { closeOrder = append(closeOrder, 1); return nil })
	cg.AddFunc(func() error { closeOrder = append(closeOrder, 2); return nil })
	if err := cg.Close(); err != nil || len(closeOrder) != 2 || closeOrder[0] != 2 || closeOrder[1] != 1 {
		t.Fatalf("CloserGroup LIFO order = %v, err=%v", closeOrder, err)
	}

	// RetryWithBackoff
	attempts := 0
	val, err := helpers.RetryWithBackoff(context.Background(), helpers.BackoffConfig{
		MaxAttempts:  3,
		BaseDelay:    time.Millisecond,
		JitterFactor: 0.2,
	}, func(ctx context.Context, attempt int) (string, error) {
		attempts++
		if attempt < 2 {
			return "", errors.New("transient")
		}
		return "ok", nil
	})
	if err != nil || val != "ok" || attempts != 2 {
		t.Fatalf("RetryWithBackoff = %q, attempts=%d, err=%v", val, attempts, err)
	}
}
