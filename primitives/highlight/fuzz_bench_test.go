package highlight_test

import (
	"context"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/highlight"
)

func FuzzTokenizeAllLanguages(f *testing.F) {
	seeds := []string{
		"package main\nfunc main() { println(\"hello\\nworld\") }\n",
		"<!DOCTYPE html><style>body{color:#fff}</style><script>const x = `${1+2}`;</script>",
		"SELECT id, 'O''Reilly' FROM users WHERE id = $1 -- comment",
		"#!/bin/sh\ncat <<EOF\nhello $USER\nEOF\n",
		`{"key": [1, 2, true, null, "esc\"str"]}`,
		".rg-code:focus-visible { color: light-dark(#000, #fff) !important; }",
		"const r = /a\\/b/g; const d = 10 / 2;",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	langs := []string{"go", "html", "css", "javascript", "json", "sh", "sql", "text"}
	ctx := context.Background()

	f.Fuzz(func(t *testing.T, input string) {
		if len(input) > 16384 {
			return
		}
		for _, lang := range langs {
			res, err := highlight.Tokenize(ctx, input, highlight.Options{
				Language:          lang,
				InvalidUTF8Policy: highlight.UTF8Replace,
			})
			if err != nil {
				t.Fatalf("Tokenize(%q) returned unexpected error: %v", lang, err)
			}
			var b strings.Builder
			for _, tok := range res.Tokens {
				if !tok.Kind.IsValid() {
					t.Fatalf("invalid token kind %q", tok.Kind)
				}
				b.WriteString(tok.Value)
			}
			if b.String() != res.NormalizedSource {
				t.Fatalf("source reconstruction mismatch for %q", lang)
			}
		}
	})
}

func FuzzRenderHTMLSecurity(f *testing.F) {
	f.Add(`<script>alert(1)</script>`, `go" onload="alert(1)`, `<img src=x onerror=alert(1)>`)
	f.Add("`backtick` &amp; </pre></code>", "html", "index.html")
	ctx := context.Background()

	f.Fuzz(func(t *testing.T, src, lang, title string) {
		if len(src) > 8192 || len(lang) > 128 || len(title) > 256 {
			return
		}
		out, err := highlight.HighlightString(ctx, src, highlight.Options{
			Language:        lang,
			Title:           title,
			WithLineNumbers: true,
			ShowCopyButton:  true,
		})
		if err != nil {
			t.Fatalf("HighlightString error: %v", err)
		}
		lower := strings.ToLower(out)
		if strings.Contains(lower, "<script") || strings.Contains(lower, "</script>") {
			t.Fatalf("unescaped script tag in output: %s", out)
		}
	})
}

const benchGoSnippet = `package main

import (
	"context"
	"fmt"
	"net/http"
)

// Server handles incoming documentation requests.
type Server struct {
	Addr string
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := ctx.Err(); err != nil {
		http.Error(w, err.Error(), http.StatusRequestTimeout)
		return
	}
	fmt.Fprintf(w, "Hello from %s\n", s.Addr)
}
`

const benchHTMLMixedSnippet = `<!DOCTYPE html>
<html lang="en">
<head>
  <style>
    .card { background-color: light-dark(#fff, #0f172a); padding: 1rem; }
  </style>
</head>
<body>
  @if(user.Authenticated)
    <div class="card">{{ user.DisplayName }}</div>
  @endif
  <script>
    const items = [1, 2, 3].map(x => ` + "`item-${x}`" + `);
    console.log(items);
  </script>
</body>
</html>
`

func BenchmarkTokenizeGo(b *testing.B) {
	ctx := context.Background()
	h := highlight.NewHighlighter(nil)
	opts := highlight.Options{Language: "go"}
	b.ReportAllocs()
	b.SetBytes(int64(len(benchGoSnippet)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := h.Tokenize(ctx, benchGoSnippet, opts); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkTokenizeHTMLMixed(b *testing.B) {
	ctx := context.Background()
	h := highlight.NewHighlighter(nil)
	opts := highlight.Options{Language: "html"}
	b.ReportAllocs()
	b.SetBytes(int64(len(benchHTMLMixedSnippet)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := h.Tokenize(ctx, benchHTMLMixedSnippet, opts); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkHighlightGoBlock(b *testing.B) {
	ctx := context.Background()
	h := highlight.NewHighlighter(nil)
	opts := highlight.Options{
		Language:           "go",
		Filename:           "server.go",
		WithLineNumbers:    true,
		HighlightLinesSpec: "14-18",
		ShowCopyButton:     true,
	}
	b.ReportAllocs()
	b.SetBytes(int64(len(benchGoSnippet)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := h.HighlightString(ctx, benchGoSnippet, opts); err != nil {
			b.Fatal(err)
		}
	}
}
