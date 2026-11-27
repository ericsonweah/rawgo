package highlight_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/highlight"
)

func TestSupportedLanguagesAndExactReconstruction(t *testing.T) {
	ctx := context.Background()
	samples := map[string]string{
		"go": `//go:build darwin
package main

import "fmt"

/* Multiline comment
   with tabs:	and unicode: 🚀 */
func greet(name string) (string, error) {
	const count = 0x2A_FF
	msg := fmt.Sprintf("Hello, %s!\n\t\"quoted\"", name)
	raw := ` + "`raw <script>alert(1)</script> string`" + `
	return msg + raw, nil
}
`,
		"html": `<!DOCTYPE html>
<html lang="en">
<head>
  <style>
    :root { --accent: #2563eb; }
    a:hover { color: var(--accent) !important; padding: 1.5rem; }
  </style>
</head>
<body>
  <!-- HTML comment -->
  {{-- RawGo Blade comment --}}
  @if(user.IsAdmin)
    <button type="button" data-action="save" aria-label="Save &amp; Continue">{{ user.Name }}</button>
    {!! trustedBanner !!}
  @endif
  <script type="application/json">{"env": "prod", "retries": 3, "active": true}</script>
  <script>
    const re = /^rawgo\/[a-z]+$/gi;
    const msg = ` + "`User: ${user.name} (${1 + 2})`" + `;
    console.log(msg, re.test("rawgo/highlight"));
  </script>
</body>
</html>
`,
		"css": `/* Theme variables */
@layer components {
  @supports (color: light-dark(white, black)) {
    .rg-code[data-theme="auto"]:focus-visible::before {
      --rg-surface: light-dark(#f8fafc, #0f172a);
      background-color: var(--rg-surface);
      color: #0f172a !important;
      min-block-size: 24px;
      content: "line\n1";
    }
  }
}
`,
		"javascript": `#!/usr/bin/env node
// ES2026 module example
import { createHighlighter } from "./highlight.mjs";

export class CodeViewer {
  #secretCount = 42n;
  async render(input) {
    const ratio = 100 / 4 / 2;
    const pattern = /<\/script>/gi;
    const tpl = ` + "`Result: ${ `${input} -> ${this.#secretCount}` }`" + `;
    return tpl.replace(pattern, "\\u003c/script>");
  }
}
`,
		"json": `{
  // JSONC configuration comment
  "name": "rawgo-code-highlighter",
  "version": "0.1.0",
  "zero_deps": true,
  "limits": [1024, -42.5e2, null],
  "escaped": "line1\n\u003cscript\u003e",
  invalidBareWord: false
}
`,
		"sh": `#!/usr/bin/env bash
set -euo pipefail
# Run isolated verification
export GOWORK=off
TARGET_DIR="${TMPDIR:-/tmp}/rawgo-verify"
go test -race -v ./... 2>&1 | tee "$TARGET_DIR/test.log"
cat <<-'EOF'
	heredoc body with $UNEXPANDED_VAR
	and preserved indentation
EOF
echo $'ANSI\tstring\n' $(( 1 + 2 ))
`,
		"sql": `-- PostgreSQL analytical query
WITH regional_sales AS (
    SELECT region, SUM(amount) AS total_sales, COUNT(*) AS tx_count
    FROM orders
    WHERE created_at >= $1 AND status = 'paid''s_ok' AND meta @> '{"verified": true}'::jsonb
    GROUP BY region
)
SELECT "region", total_sales, COALESCE(tx_count, 0) AS cnt, :tenant_id AS tenant
FROM regional_sales
WHERE total_sales > 1000.50
ORDER BY total_sales DESC
LIMIT 10;
`,
		"text": "Plain text with \r\n Windows newlines,\ttabs, and <unsafe>&chars</unsafe>\n\n",
	}

	for lang, src := range samples {
		t.Run(lang, func(t *testing.T) {
			res, err := highlight.Tokenize(ctx, src, highlight.Options{Language: lang})
			if err != nil {
				t.Fatalf("Tokenize(%q) failed: %v", lang, err)
			}
			if res.Language != lang {
				t.Fatalf("expected Language=%q, got %q", lang, res.Language)
			}
			if res.FallbackUsed {
				t.Fatalf("unexpected FallbackUsed=true for builtin language %q", lang)
			}

			var reconstructed strings.Builder
			prevEnd := 0
			for idx, tok := range res.Tokens {
				if !tok.Kind.IsValid() {
					t.Fatalf("token %d has invalid kind %q", idx, tok.Kind)
				}
				if tok.StartByte != prevEnd {
					t.Fatalf("token %d non-contiguous StartByte=%d, prevEnd=%d", idx, tok.StartByte, prevEnd)
				}
				if tok.Value != src[tok.StartByte:tok.EndByte] {
					t.Fatalf("token %d Value mismatch: got %q, want %q", idx, tok.Value, src[tok.StartByte:tok.EndByte])
				}
				if tok.StartLine < 1 || tok.StartCol < 1 || tok.EndLine < tok.StartLine {
					t.Fatalf("token %d invalid coordinates: %+v", idx, tok)
				}
				reconstructed.WriteString(tok.Value)
				prevEnd = tok.EndByte
			}
			if reconstructed.String() != src {
				t.Fatalf("reconstructed source mismatch for %q:\ngot:  %q\nwant: %q", lang, reconstructed.String(), src)
			}
		})
	}
}

func TestEmbeddedHTMLDelegationAndTokenTaxonomy(t *testing.T) {
	ctx := context.Background()
	src := `<div class="card">@if(ready)<style>.btn { color: #fff; }</style><script>const x = 10;</script>@endif</div>`
	res, err := highlight.Tokenize(ctx, src, highlight.Options{Language: "html"})
	if err != nil {
		t.Fatalf("Tokenize failed: %v", err)
	}

	foundCSSProp := false
	foundJSDecl := false
	foundBladeDir := false
	for _, tok := range res.Tokens {
		if tok.Language == "css" && tok.Kind == highlight.TokenProperty && tok.Value == "color" {
			foundCSSProp = true
		}
		if tok.Language == "javascript" && tok.Kind == highlight.TokenKeywordDeclaration && tok.Value == "const" {
			foundJSDecl = true
		}
		if tok.Language == "html" && tok.Kind == highlight.TokenDirective && (tok.Value == "@if" || tok.Value == "@endif") {
			foundBladeDir = true
		}
	}
	if !foundCSSProp {
		t.Errorf("expected embedded <style> to emit CSS TokenProperty 'color'")
	}
	if !foundJSDecl {
		t.Errorf("expected embedded <script> to emit JavaScript TokenKeywordDeclaration 'const'")
	}
	if !foundBladeDir {
		t.Errorf("expected HTML tokenizer to emit Blade TokenDirective '@if'/'@endif'")
	}
}

func TestLanguageResolutionFilenameAndBoundedDetection(t *testing.T) {
	ctx := context.Background()

	// 1. Alias resolution
	res, err := highlight.Tokenize(ctx, "SELECT 1;", highlight.Options{Language: "postgresql"})
	if err != nil || res.Language != "sql" {
		t.Fatalf("expected postgresql alias to resolve to sql, got %+v, err=%v", res, err)
	}

	// 2. Filename resolution
	fileCases := map[string]string{
		"cmd/server/main.go":       "go",
		"go.mod":                   "go",
		"views/home.blade.html":    "html",
		"assets/app.mjs":           "javascript",
		"styles/main.css":          "css",
		"config/manifest.jsonc":    "json",
		"scripts/deploy.sh":        "sh",
		"Dockerfile":               "sh",
		"migrations/001_init.sql":  "sql",
		"notes/readme.txt":         "text",
	}
	for filename, wantLang := range fileCases {
		spec, ok := highlight.DetectByFilename(filename)
		if !ok || spec.Name != wantLang {
			t.Errorf("DetectByFilename(%q) = (%q, %v), want %q", filename, spec.Name, ok, wantLang)
		}
	}

	// 3. Content detection (bounded & transparent about uncertainty)
	detGo := highlight.DetectLanguage("package main\n\nfunc main() {\n\tx := 1\n}\n")
	if detGo.Language != "go" || detGo.Confidence != highlight.ConfidenceHigh || detGo.Uncertain {
		t.Errorf("unexpected Go detection result: %+v", detGo)
	}

	detShebang := highlight.DetectLanguage("#!/usr/bin/env zsh\necho hello\n")
	if detShebang.Language != "sh" || detShebang.Method != highlight.DetectMethodShebang {
		t.Errorf("unexpected shebang detection result: %+v", detShebang)
	}

	detAmbiguous := highlight.DetectLanguage("just some ordinary words without code structure")
	if detAmbiguous.Language != "text" || !detAmbiguous.Uncertain {
		t.Errorf("expected ambiguous input to fall back to text with Uncertain=true, got %+v", detAmbiguous)
	}

	// 4. Unknown language fallback vs StrictLanguage
	fallbackRes, err := highlight.Tokenize(ctx, "fn main() {}", highlight.Options{Language: "rust"})
	if err != nil {
		t.Fatalf("expected unknown language to fall back by default, got err=%v", err)
	}
	if !fallbackRes.FallbackUsed || fallbackRes.Language != "text" {
		t.Fatalf("expected FallbackUsed=true and Language=text, got %+v", fallbackRes)
	}

	_, err = highlight.Tokenize(ctx, "fn main() {}", highlight.Options{
		Language:       "rust",
		StrictLanguage: true,
	})
	if !errors.Is(err, highlight.ErrUnknownLanguage) {
		t.Fatalf("expected ErrUnknownLanguage when StrictLanguage=true, got %v", err)
	}
}

func TestCustomLanguageExtensionAndValidation(t *testing.T) {
	ctx := context.Background()
	h := highlight.NewHighlighter(nil)

	// Register a valid custom INI/env language
	err := h.RegisterLanguage(highlight.LanguageSpec{
		Name:        "ini",
		DisplayName: "INI Config",
		Aliases:     []string{"cfg", "dotenv"},
		Extensions:  []string{".ini", ".env"},
		Tokenizer: highlight.LanguageTokenizerFunc(func(ctx context.Context, source string, limits highlight.Limits) ([]highlight.Token, error) {
			return []highlight.Token{
				{Kind: highlight.TokenText, Value: source, StartByte: 0, EndByte: len(source)},
			}, nil
		}),
	})
	if err != nil {
		t.Fatalf("RegisterLanguage failed: %v", err)
	}

	res, err := h.Tokenize(ctx, "PORT=8080\n", highlight.Options{Filename: "app.env"})
	if err != nil || res.Language != "ini" {
		t.Fatalf("expected custom ini tokenizer via .env extension, got res=%+v, err=%v", res, err)
	}

	// Register a broken custom tokenizer that omits bytes (violating contiguous span invariant)
	err = h.RegisterLanguage(highlight.LanguageSpec{
		Name: "broken",
		Tokenizer: highlight.LanguageTokenizerFunc(func(ctx context.Context, source string, limits highlight.Limits) ([]highlight.Token, error) {
			if len(source) < 2 {
				return nil, nil
			}
			return []highlight.Token{
				{Kind: highlight.TokenKeyword, Value: source[:1], StartByte: 0, EndByte: 1},
				// Missing source[1:]!
			}, nil
		}),
	})
	if err != nil {
		t.Fatalf("RegisterLanguage(broken) failed: %v", err)
	}

	_, err = h.Tokenize(ctx, "hello", highlight.Options{Language: "broken"})
	if !errors.Is(err, highlight.ErrInvalidTokenStream) {
		t.Fatalf("expected ErrInvalidTokenStream from broken custom tokenizer, got %v", err)
	}
}

func TestSecurityAndHostileInputNeutralization(t *testing.T) {
	ctx := context.Background()
	hostileSource := `</pre></code><script>alert("xss")</script><img src=x onerror="alert(1)">&lt;script&gt;`
	hostileOpts := highlight.Options{
		Language:           `go" onmouseover="alert(1)`,
		Title:              `<script>alert("title")</script>`,
		Filename:           `"><svg onload=alert(2)>.go`,
		BlockID:            `bad"id<script>`,
		WithLineNumbers:    true,
		HighlightLinesSpec: "1",
		ShowCopyButton:     true,
	}

	out, err := highlight.HighlightString(ctx, hostileSource, hostileOpts)
	if err != nil {
		t.Fatalf("HighlightString failed on hostile input: %v", err)
	}

	forbiddenRawSubstrings := []string{
		`<script>`,
		`</script>`,
		`<img `,
		`<svg onload`,
		`onerror="alert`,
		`onmouseover="alert`,
	}
	for _, forbidden := range forbiddenRawSubstrings {
		if strings.Contains(out, forbidden) {
			t.Fatalf("SECURITY FAILURE: output contains unescaped %q:\n%s", forbidden, out)
		}
	}

	// Verify entity-like input '&lt;script&gt;' was escaped to '&amp;lt;script&amp;gt;' so it displays literally
	if !strings.Contains(out, `&amp;lt;script&amp;gt;`) {
		t.Fatalf("expected '&lt;script&gt;' to be double-escaped as '&amp;lt;script&amp;gt;', got:\n%s", out)
	}
}

func TestWriterFailureDoesNotEmitDuplicateFallback(t *testing.T) {
	ctx := context.Background()
	fw := &failingWriter{failAfter: 16}
	err := highlight.RenderHTML(ctx, fw, "package main\nfunc main() {}\n", highlight.Options{Language: "go"})
	if err == nil {
		t.Fatalf("expected error from failingWriter")
	}
	if fw.writeCalls != 1 {
		t.Fatalf("expected exactly 1 write call without second fallback render, got %d calls", fw.writeCalls)
	}
}

type failingWriter struct {
	failAfter  int
	writeCalls int
	buf        bytes.Buffer
}

func (f *failingWriter) Write(p []byte) (int, error) {
	f.writeCalls++
	if len(p) > f.failAfter {
		f.buf.Write(p[:f.failAfter])
		return f.failAfter, errors.New("simulated writer I/O error")
	}
	return f.buf.Write(p)
}

func TestResourceLimitsAndUTF8Policies(t *testing.T) {
	ctx := context.Background()

	// 1. MaxInputBytes
	_, err := highlight.Tokenize(ctx, "1234567890", highlight.Options{
		Language: "go",
		Limits:   highlight.Limits{MaxInputBytes: 5},
	})
	if !errors.Is(err, highlight.ErrInputTooLarge) {
		t.Fatalf("expected ErrInputTooLarge, got %v", err)
	}

	// 2. MaxLineBytes
	_, err = highlight.Tokenize(ctx, "short\nthis_line_is_too_long\n", highlight.Options{
		Language: "go",
		Limits:   highlight.Limits{MaxLineBytes: 10},
	})
	if !errors.Is(err, highlight.ErrLineTooLong) {
		t.Fatalf("expected ErrLineTooLong, got %v", err)
	}

	// 3. MaxTokens
	_, err = highlight.Tokenize(ctx, "a + b + c + d + e + f + g", highlight.Options{
		Language: "go",
		Limits:   highlight.Limits{MaxTokens: 4},
	})
	if !errors.Is(err, highlight.ErrTokenLimitExceeded) {
		t.Fatalf("expected ErrTokenLimitExceeded, got %v", err)
	}

	// 4. MaxNestingDepth on deeply nested JS template literals
	deepJS := "`${`${`${`${1}`}`}`}`"
	_, err = highlight.Tokenize(ctx, deepJS, highlight.Options{
		Language: "js",
		Limits:   highlight.Limits{MaxNestingDepth: 2},
	})
	if !errors.Is(err, highlight.ErrNestingLimitExceeded) {
		t.Fatalf("expected ErrNestingLimitExceeded, got %v", err)
	}

	// 5. MaxOutputBytes
	_, err = highlight.HighlightString(ctx, "package main\nfunc main() {}\n", highlight.Options{
		Language: "go",
		Limits:   highlight.Limits{MaxOutputBytes: 32},
	})
	if !errors.Is(err, highlight.ErrOutputLimitExceeded) {
		t.Fatalf("expected ErrOutputLimitExceeded, got %v", err)
	}

	// 6. Invalid UTF-8 policies (UTF8Replace default vs UTF8Reject)
	invalidUTF8 := "var s = \"\xff\xfe\""
	res, err := highlight.Tokenize(ctx, invalidUTF8, highlight.Options{
		Language:          "go",
		InvalidUTF8Policy: highlight.UTF8Replace,
	})
	if err != nil || !res.InvalidUTF8Replaced || !strings.Contains(res.NormalizedSource, "\uFFFD") {
		t.Fatalf("expected UTF8Replace to succeed with U+FFFD, got res=%+v, err=%v", res, err)
	}

	_, err = highlight.Tokenize(ctx, invalidUTF8, highlight.Options{
		Language:          "go",
		InvalidUTF8Policy: highlight.UTF8Reject,
	})
	if !errors.Is(err, highlight.ErrInvalidUTF8) {
		t.Fatalf("expected ErrInvalidUTF8 with UTF8Reject, got %v", err)
	}

	// 7. Context cancellation
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	_, err = highlight.Tokenize(cancelCtx, "package main", highlight.Options{Language: "go"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestBuiltinAssetsAndHTTPHandlers(t *testing.T) {
	css := highlight.BuiltinCSS()
	js := highlight.BuiltinJS()

	// Verify Modern Web Guidance CSS invariants
	requiredCSSPatterns := []string{
		`light-dark(`,
		`@media (prefers-color-scheme: dark)`,
		`@media (forced-colors: active)`,
		`scrollbar-width: thin`,
		`scrollbar-color:`,
		`min-block-size: 24px`,
		`min-inline-size: 24px`,
		`:focus-visible`,
		`content: attr(data-line-number)`,
	}
	for _, pat := range requiredCSSPatterns {
		if !strings.Contains(css, pat) {
			t.Errorf("BuiltinCSS() missing required pattern %q", pat)
		}
	}

	// Verify Modern Web Guidance JS security & lifecycle invariants
	if strings.Contains(js, "innerHTML") || strings.Contains(js, "outerHTML") || strings.Contains(js, "eval(") {
		t.Errorf("BuiltinJS() must not use innerHTML, outerHTML, or eval")
	}
	if !strings.Contains(js, "textContent") || !strings.Contains(js, "disposeAll") {
		t.Errorf("BuiltinJS() must use textContent and expose disposeAll lifecycle")
	}

	// Test HTTP handlers & ETag 304 behavior
	req1 := httptest.NewRequest(http.MethodGet, "/assets/highlight.css", nil)
	rec1 := httptest.NewRecorder()
	highlight.CSSHandler().ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK || !strings.Contains(rec1.Header().Get("Content-Type"), "text/css") {
		t.Fatalf("unexpected CSSHandler response: status=%d, type=%q", rec1.Code, rec1.Header().Get("Content-Type"))
	}
	etag := rec1.Header().Get("ETag")
	if etag == "" {
		t.Fatalf("expected non-empty ETag header from CSSHandler")
	}

	req2 := httptest.NewRequest(http.MethodGet, "/assets/highlight.css", nil)
	req2.Header.Set("If-None-Match", etag)
	rec2 := httptest.NewRecorder()
	highlight.CSSHandler().ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified on matching ETag, got %d", rec2.Code)
	}
}

func TestConcurrentHighlighterRaceSafety(t *testing.T) {
	ctx := context.Background()
	h := highlight.NewHighlighter(nil)
	var wg sync.WaitGroup
	langs := []string{"go", "html", "css", "javascript", "json", "sh", "sql", "text"}

	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			lang := langs[id%len(langs)]
			out, err := h.Highlight(ctx, "package main // concurrent test\nfunc run() { return }\n", highlight.Options{
				Language:           lang,
				WithLineNumbers:    true,
				HighlightLinesSpec: "1-2",
				ShowCopyButton:     true,
			})
			if err != nil || len(out) == 0 {
				t.Errorf("goroutine %d failed: %v", id, err)
			}
		}(g)
	}
	wg.Wait()
}
