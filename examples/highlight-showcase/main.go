package main

import (
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/highlight"
)

const pageStylesheet = `:root {
  color-scheme: light dark;
  --doc-bg: #ffffff;
  --doc-fg: #0f172a;
  --doc-muted: #475569;
  --doc-border: #e2e8f0;
}
@media (prefers-color-scheme: dark) {
  :root {
    --doc-bg: #020617;
    --doc-fg: #f8fafc;
    --doc-muted: #94a3b8;
    --doc-border: #1e293b;
  }
}
body {
  margin: 0;
  padding: 2rem 1.25rem;
  background-color: var(--doc-bg);
  color: var(--doc-fg);
  font-family: system-ui, -apple-system, sans-serif;
  line-height: 1.6;
}
main {
  max-inline-size: 60rem;
  margin-inline: auto;
}
h1, h2 {
  letter-spacing: -0.02em;
}
section {
  margin-block: 2rem;
  padding-block-end: 1.5rem;
  border-block-end: 1px solid var(--doc-border);
}
`

var docPageTmpl = template.Must(template.New("docs").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>RawGo Code Highlighter Documentation Showcase</title>
  <link rel="stylesheet" href="/assets/docs.css">
  <link rel="stylesheet" href="/assets/highlight.css">
  <script src="/assets/highlight.js" defer></script>
</head>
<body>
  <main>
    <h1>RawGo Syntax Highlighting Guide</h1>
    <p>Use inline syntax highlighting like {{ .InlineCall }} directly inside prose paragraphs.</p>
    {{ range .Sections }}
    <section>
      <h2>{{ .Heading }}</h2>
      <p>{{ .Description }}</p>
      {{ .CodeBlock }}
    </section>
    {{ end }}
  </main>
</body>
</html>
`))

type docSection struct {
	Heading     string
	Description string
	CodeBlock   template.HTML
}

type docPageData struct {
	InlineCall template.HTML
	Sections   []docSection
}

// NewShowcaseHighlighter constructs a Highlighter with built-in languages plus a custom "dotenv" extension.
func NewShowcaseHighlighter() (*highlight.Highlighter, error) {
	h := highlight.NewHighlighter(nil)
	err := h.RegisterLanguage(highlight.LanguageSpec{
		Name:        "dotenv",
		DisplayName: "DotEnv",
		Aliases:     []string{"env"},
		Extensions:  []string{".env"},
		Filenames:   []string{".env", ".env.example"},
		Tokenizer: highlight.LanguageTokenizerFunc(func(ctx context.Context, source string, limits highlight.Limits) ([]highlight.Token, error) {
			var tokens []highlight.Token
			i := 0
			n := len(source)
			for i < n {
				lineStart := i
				for i < n && source[i] != '\n' {
					i++
				}
				lineEnd := i
				line := source[lineStart:lineEnd]
				trimmed := strings.TrimSpace(line)
				if strings.HasPrefix(trimmed, "#") {
					tokens = append(tokens, highlight.Token{
						Kind:      highlight.TokenComment,
						Value:     line,
						StartByte: lineStart,
						EndByte:   lineEnd,
					})
				} else if eq := strings.IndexByte(line, '='); eq > 0 {
					keyEnd := lineStart + eq
					tokens = append(tokens,
						highlight.Token{Kind: highlight.TokenVariable, Value: source[lineStart:keyEnd], StartByte: lineStart, EndByte: keyEnd},
						highlight.Token{Kind: highlight.TokenOperator, Value: "=", StartByte: keyEnd, EndByte: keyEnd + 1},
					)
					if keyEnd+1 < lineEnd {
						tokens = append(tokens, highlight.Token{
							Kind:      highlight.TokenString,
							Value:     source[keyEnd+1 : lineEnd],
							StartByte: keyEnd + 1,
							EndByte:   lineEnd,
						})
					}
				} else if lineEnd > lineStart {
					tokens = append(tokens, highlight.Token{
						Kind:      highlight.TokenText,
						Value:     line,
						StartByte: lineStart,
						EndByte:   lineEnd,
					})
				}
				if i < n && source[i] == '\n' {
					tokens = append(tokens, highlight.Token{
						Kind:      highlight.TokenWhitespace,
						Value:     "\n",
						StartByte: i,
						EndByte:   i + 1,
					})
					i++
				}
			}
			return tokens, nil
		}),
	})
	return h, err
}

// NewDocServer returns an http.Handler serving the standalone documentation showcase and JSON token API.
func NewDocServer(h *highlight.Highlighter) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/assets/highlight.css", highlight.CSSHandler())
	mux.Handle("/assets/highlight.js", highlight.JSHandler())
	mux.HandleFunc("/assets/docs.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		_, _ = io.WriteString(w, pageStylesheet)
	})

	mux.HandleFunc("/api/tokenize", func(w http.ResponseWriter, r *http.Request) {
		lang := r.URL.Query().Get("lang")
		src := r.URL.Query().Get("src")
		res, err := h.Tokenize(r.Context(), src, highlight.Options{
			Language:              lang,
			AllowContentDetection: lang == "",
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	})

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		// Strict CSP: no unsafe-inline, no unsafe-eval
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; script-src 'self'")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")

		inlineCode, err := h.HighlightInline(ctx, `highlight.Highlight(ctx, src, opts)`, "go")
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		goBlock, err := h.Highlight(ctx, `package main

import (
	"context"
	"fmt"
	"github.com/ericsonweah/rawgo/primitives/highlight"
)

func main() {
	out, _ := highlight.Highlight(context.Background(), "SELECT 1;", highlight.Options{
		Language:        "sql",
		WithLineNumbers: true,
	})
	fmt.Println(len(out))
}
`, highlight.Options{
			Language:           "go",
			Filename:           "cmd/docs/main.go",
			WithLineNumbers:    true,
			HighlightLinesSpec: "10-13",
			ShowCopyButton:     true,
			BlockID:            "go-example",
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		htmlMixedBlock, err := h.Highlight(ctx, `<!DOCTYPE html>
<html lang="en">
<head>
  <style>
    .banner { background-color: light-dark(#f8fafc, #0f172a); color: #2563eb; }
  </style>
</head>
<body>
  @if(user.Authenticated)
    <div class="banner">{{ user.Name }}</div>
  @endif
  <script>
    const greeting = `+"`Welcome, ${document.title}!`"+`;
    console.log(greeting);
  </script>
</body>
</html>
`, highlight.Options{
			Filename:        "views/welcome.blade.html",
			WithLineNumbers: true,
			ShowCopyButton:  true,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		sqlBlock, err := h.Highlight(ctx, `SELECT u.id, u.email, COUNT(o.id) AS order_count
FROM users u
LEFT JOIN orders o ON o.user_id = u.id
WHERE u.active = TRUE AND u.created_at >= $1
GROUP BY u.id, u.email
ORDER BY order_count DESC;
`, highlight.Options{
			Language:        "postgresql",
			Title:           "Active User Orders Query (Dark Theme)",
			Theme:           highlight.ThemeDark,
			WithLineNumbers: true,
			ShowCopyButton:  true,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		envBlock, err := h.Highlight(ctx, `# Production Environment
APP_ENV=production
HTTP_ADDR=127.0.0.1:8080
`, highlight.Options{
			Filename:        ".env.example",
			WithLineNumbers: true,
			ShowCopyButton:  true,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		hostileBlock, err := h.Highlight(ctx, `</pre></code><script>alert("xss")</script><img src=x onerror="alert(1)">`, highlight.Options{
			Language:        "html",
			Title:           "Untrusted Security Payload (Rendered Inert)",
			WithLineNumbers: true,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		data := docPageData{
			InlineCall: inlineCode,
			Sections: []docSection{
				{
					Heading:     "1. Go Server Snippet with Line Emphasis",
					Description: "Demonstrates Go lexical highlighting, line numbers, highlighted range (10-13), and clipboard button.",
					CodeBlock:   goBlock,
				},
				{
					Heading:     "2. Mixed HTML + RawGo Blade + CSS + JavaScript",
					Description: "Automatic embedded delegation for <style>, <script>, and RawGo Blade directives.",
					CodeBlock:   htmlMixedBlock,
				},
				{
					Heading:     "3. SQL Query with Component-Scoped Dark Theme",
					Description: "Explicit data-theme='dark' override with high-contrast token variables.",
					CodeBlock:   sqlBlock,
				},
				{
					Heading:     "4. Custom Language Extension (.env)",
					Description: "Registered via Registry.RegisterLanguage with validated contiguous token spans.",
					CodeBlock:   envBlock,
				},
				{
					Heading:     "5. Untrusted Input Neutralization",
					Description: "Hostile script and event-handler payloads are strictly escaped into inert display text.",
					CodeBlock:   hostileBlock,
				},
			},
		}

		_ = docPageTmpl.Execute(w, data)
	})

	return mux
}

func main() {
	h, err := NewShowcaseHighlighter()
	if err != nil {
		panic(err)
	}
	srv := httptest.NewServer(NewDocServer(h))
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		panic(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		panic(err)
	}

	fmt.Printf("Showcase server status: %d (%d bytes HTML, CSP: %s)\n",
		resp.StatusCode, len(body), resp.Header.Get("Content-Security-Policy"))
}
