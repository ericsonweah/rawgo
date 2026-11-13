// Command search-showcase demonstrates standalone consumption of github.com/ericsonweah/rawgo/primitives/search
// directly on Go's standard net/http without importing github.com/ericsonweah/rawgo/mvc.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/search"
)

// NewShowcaseHandler builds a standalone net/http application backed by github.com/ericsonweah/rawgo/primitives/search.
func NewShowcaseHandler(dir string) (http.Handler, *search.Engine, error) {
	opts := search.Options{
		DefaultHighlightFields: []string{"title", "body"},
	}
	var eng *search.Engine
	var err error
	if strings.TrimSpace(dir) != "" {
		eng, err = search.Open(dir, opts)
		if err != nil {
			return nil, nil, err
		}
	} else {
		eng = search.NewMemory(opts)
	}

	if eng.Stats().Documents == 0 {
		_ = eng.BatchIndex(context.Background(), []search.Document{
			{
				ID: "primitive-auth",
				Fields: map[string]string{
					"title": "FIDO2 WebAuthn Passkeys & OAuth2 PKCE SSO",
					"body":  "Hardware-backed ES256, EdDSA, and RS256 passkey authentication with Signal API hooks.",
				},
				Facets:  map[string][]string{"domain": {"security"}, "version": {"v0.3.0"}},
				Numbers: map[string]float64{"phase": 2},
			},
			{
				ID: "primitive-ai",
				Fields: map[string]string{
					"title": "Multi-Provider AI Interactions & SSE Streaming",
					"body":  "Google Gemini 3.8 Flash Interactions API, OpenAI Responses, Anthropic Messages, and tool loops.",
				},
				Facets:  map[string][]string{"domain": {"ai"}, "version": {"v0.1.0"}},
				Numbers: map[string]float64{"phase": 3},
			},
			{
				ID: "primitive-search",
				Fields: map[string]string{
					"title": "Okapi BM25F Full-Text Search Engine",
					"body":  "Unicode analyzer, Porter English stemmer, boolean phrase fuzzy queries, facets, and CRC32 WAL.",
				},
				Facets:  map[string][]string{"domain": {"search"}, "version": {"v0.1.0"}},
				Numbers: map[string]float64{"phase": 4},
			},
		})
	}

	mux := http.NewServeMux()

	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		q := strings.TrimSpace(r.URL.Query().Get("q"))
		domain := strings.TrimSpace(r.URL.Query().Get("domain"))
		req := search.SearchRequest{
			Query:  q,
			Facets: []search.FacetRequest{{Field: "domain"}},
		}
		if domain != "" {
			req.TermFilters = []search.TermFilter{{Field: "domain", Values: []string{domain}}}
		}
		res, err := eng.Search(r.Context(), req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		var items strings.Builder
		for _, hit := range res.Hits {
			titleHTML := hit.Highlights["title"]
			if titleHTML == "" {
				titleHTML = html.EscapeString(hit.Document.Fields["title"])
			}
			bodyHTML := hit.Highlights["body"]
			if bodyHTML == "" {
				bodyHTML = html.EscapeString(hit.Document.Fields["body"])
			}
			fmt.Fprintf(&items, `<article data-doc-id=%q><h2>%s <small>(score %.3f)</small></h2><p>%s</p></article>`,
				hit.ID, titleHTML, hit.Score, bodyHTML)
		}

		_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head><meta charset="utf-8"><title>RawGo Standalone Search Showcase</title></head>
<body>
  <main>
    <h1>RawGo Standalone Search Showcase (<code>github.com/ericsonweah/rawgo/primitives/search</code>)</h1>
    <form method="get" action="/">
      <label for="q">Query</label>
      <input id="q" name="q" type="search" value=%q placeholder="+passkey &quot;exact phrase&quot; prefix* fuzzy~1">
      <button type="submit">Search</button>
    </form>
    <p>Total Matches: <strong>%d</strong></p>
    <section id="results">%s</section>
  </main>
</body>
</html>`, q, res.Total, items.String())
	})

	mux.HandleFunc("GET /api/search", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("q")
		res, err := eng.Search(r.Context(), search.SearchRequest{
			Query:  q,
			Facets: []search.FacetRequest{{Field: "domain"}, {Field: "version"}},
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	})

	mux.HandleFunc("POST /api/documents", func(w http.ResponseWriter, r *http.Request) {
		var doc search.Document
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&doc); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := eng.Index(r.Context(), doc); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(eng.Stats())
	})

	return mux, eng, nil
}

func main() {
	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8095"
	}
	h, eng, err := NewShowcaseHandler(os.Getenv("SEARCH_DATA_DIR"))
	if err != nil {
		panic(err)
	}
	defer eng.Close()
	_ = http.ListenAndServe(addr, h)
}
