package mvc_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/highlight"
)

func TestMVCHighlightIntegration(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "HighlightMVCTest")
	cfg.Set("APP_ENV", "test")
	cfg.Set("APP_SECRET", "super-secret-mvc-highlight-key-32b")
	cfg.Set("DATA_DIR", t.TempDir())

	app, err := mvc.New(mvc.Options{
		Config: cfg,
	})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	defer func() {
		_ = app.Shutdown(context.Background())
	}()

	if app.Highlighter == nil {
		t.Fatalf("expected app.Highlighter to be initialized")
	}

	// 1. Verify IntegratedPrimitives includes "highlight"
	found := false
	for _, p := range mvc.IntegratedPrimitives() {
		if p.Name == "highlight" && p.ModulePath == "github.com/ericsonweah/rawgo/primitives/highlight" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected mvc.IntegratedPrimitives() to include github.com/ericsonweah/rawgo/primitives/highlight")
	}

	// 2. Verify reusable operations ("highlight.code", "highlight.tokenize", "highlight.languages")
	ctx := context.Background()
	renderedAny, err := app.ExecuteOperation(ctx, "highlight.code", map[string]any{
		"source":             "package main\nfunc main() {}\n",
		"language":           "go",
		"filename":           "main.go",
		"with_line_numbers":  true,
		"highlight_lines":    "2",
		"show_copy_button":   true,
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(highlight.code) failed: %v", err)
	}
	renderedHTML, ok := renderedAny.(string)
	if !ok || !strings.Contains(renderedHTML, `class="rg-hl-kwd">package</span>`) {
		t.Fatalf("unexpected highlight.code output: %v", renderedAny)
	}

	tokAny, err := app.ExecuteOperation(ctx, "highlight.tokenize", map[string]any{
		"source":   "SELECT 1;",
		"language": "sql",
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(highlight.tokenize) failed: %v", err)
	}
	tokRes, ok := tokAny.(*highlight.TokenizeResult)
	if !ok || tokRes.Language != "sql" || len(tokRes.Tokens) == 0 {
		t.Fatalf("unexpected highlight.tokenize result: %+v", tokAny)
	}

	langsAny, err := app.ExecuteOperation(ctx, "highlight.languages", nil)
	if err != nil {
		t.Fatalf("ExecuteOperation(highlight.languages) failed: %v", err)
	}
	langs, ok := langsAny.([]highlight.LanguageSpec)
	if !ok || len(langs) < 8 {
		t.Fatalf("expected at least 8 registered languages, got %v", langsAny)
	}

	// 3. Verify View template helper functions (highlightBlock, highlightInline, highlightFile)
	err = app.Views.RegisterPage("docs_code", `<article>{{ highlightInline "ctx.Done()" "go" }}{{ highlightFile .Snippet "handler.go" "1" }}</article>`)
	if err != nil {
		t.Fatalf("RegisterPage failed: %v", err)
	}

	app.Router.Get("/docs/code", func(w http.ResponseWriter, r *http.Request) {
		if err := app.Views.Render(w, r, http.StatusOK, "docs_code", map[string]any{
			"Snippet": "func handle() {}\n",
		}); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})

	req := httptest.NewRequest(http.MethodGet, "/docs/code", nil)
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /docs/code returned %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `class="rg-code-inline"`) || !strings.Contains(body, `handler.go`) {
		t.Fatalf("expected inline and file code blocks in rendered view, got:\n%s", body)
	}

	// 4. Verify mounted CSS and JS asset routes
	cssReq := httptest.NewRequest(http.MethodGet, "/_highlight/highlight.css", nil)
	cssRec := httptest.NewRecorder()
	app.ServeHTTP(cssRec, cssReq)
	if cssRec.Code != http.StatusOK || !strings.Contains(cssRec.Body.String(), ".rg-code") {
		t.Fatalf("GET /_highlight/highlight.css failed: status=%d", cssRec.Code)
	}
}
