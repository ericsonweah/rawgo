package search_test

import (
	"context"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/search"
)

func FuzzParseQueryAndHighlight(f *testing.F) {
	f.Add(`+passkey -legacy "exact phrase" web* auth~1 title:fido2`, `<script>alert(1)</script> Passkeys and FIDO2 authentication`)
	f.Add(`"" ~1 * + - field:`, `Café résumé naïve über ßeta 🚀`)
	f.Add(`a~2 b* "unterminated quote`, `<b>bold</b> & "quotes"`)

	eng := search.NewMemory(search.Options{
		DefaultHighlightFields: []string{"body"},
	})
	_ = eng.Index(context.Background(), search.Document{
		ID:     "fuzz-seed",
		Fields: map[string]string{"body": "Passkeys FIDO2 WebAuthn authentication engine"},
	})

	f.Fuzz(func(t *testing.T, rawQuery string, docBody string) {
		q, err := search.ParseQuery(rawQuery)
		if err != nil {
			return
		}
		res, err := eng.Search(context.Background(), search.SearchRequest{
			ParsedQuery: q,
		})
		if err != nil {
			t.Fatalf("Search with valid ParsedQuery failed: %v", err)
		}
		_ = res

		snippet := search.HighlightSnippet(docBody, map[string]struct{}{"passkey": {}, "alert": {}}, []string{"web"}, nil, 160)
		// Invariant: raw unescaped `<script` must never appear in HighlightSnippet output!
		if strings.Contains(strings.ToLower(snippet), "<script") {
			t.Fatalf("unescaped <script in HighlightSnippet: %q", snippet)
		}
	})
}
