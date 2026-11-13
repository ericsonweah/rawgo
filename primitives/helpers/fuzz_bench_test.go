package helpers_test

import (
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/helpers"
)

func FuzzTokenizeQuotedAndSlug(f *testing.F) {
	f.Add(`deploy --env "prod" --tag 'v1.0'`)
	f.Add(`unclosed "quote`)
	f.Add(`Café & Résumé 2026 — HTTP2Gateway`)
	f.Fuzz(func(t *testing.T, input string) {
		_, _ = helpers.TokenizeQuoted(input)
		slug := helpers.ToSlug(input)
		if strings.HasPrefix(slug, "-") || strings.HasSuffix(slug, "-") {
			t.Fatalf("slug has leading/trailing hyphen: %q", slug)
		}
		_ = helpers.SanitizeFilename(input, '_')
	})
}

func FuzzSafeJoinPath(f *testing.F) {
	f.Add("/srv/uploads", "../etc/passwd")
	f.Add("/srv/uploads", "images/avatar.png")
	f.Add("/srv/uploads", "a/b/../../..")
	f.Fuzz(func(t *testing.T, base, rel string) {
		_, _ = helpers.SafeJoinPath(base, rel)
	})
}

func BenchmarkToSnake(b *testing.B) {
	input := "HTTPGatewayRouterV2ServiceController"
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = helpers.ToSnake(input)
	}
}

func BenchmarkTokenizeQuoted(b *testing.B) {
	input := `rawgo deploy --service "billing-worker-v2" --region 'us-east-1' --replicas 4`
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _ = helpers.TokenizeQuoted(input)
	}
}

func BenchmarkSummarizeNumbers100(b *testing.B) {
	data := make([]float64, 100)
	for i := range data {
		data[i] = float64((i*37)%100) + 0.5
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = helpers.SummarizeNumbers(data)
	}
}

func BenchmarkDiffSlices(b *testing.B) {
	oldS := []string{"a", "b", "c", "d", "e", "f", "g", "h"}
	newS := []string{"b", "d", "e", "f", "i", "j", "k", "l"}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = helpers.DiffSlices(oldS, newS)
	}
}

func BenchmarkURLBuilderRedacted(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		ub, _ := helpers.ParseURLBuilder("https://api.rawgo.local/v1/items")
		ub.SetQuery("api_key", "secret_token_value").SetQuery("page", "1")
		_ = ub.RedactedString()
	}
}
