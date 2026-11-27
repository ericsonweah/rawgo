package css_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/css"
)

func TestConcurrentBundleAndHandlerRaceSafety(t *testing.T) {
	h, err := css.NewHandler(css.HandlerOptions{Prefix: "/assets"})
	if err != nil {
		t.Fatalf("NewHandler failed: %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_ = css.Stylesheet()
				_ = css.DefaultBundle()
				req := httptest.NewRequest(http.MethodGet, "/assets/rawgo.css", nil)
				if j%2 == 0 {
					req.Header.Set("Accept-Encoding", "gzip")
				}
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Errorf("worker %d status = %d", id, rec.Code)
				}
			}
		}(i)
	}
	wg.Wait()
}

func FuzzMinifyAndAnalyze(f *testing.F) {
	f.Add(`@layer tokens { :root { --raw-primary: #1d4ed8; } }`)
	f.Add(`.raw-scope :where(a) { width: calc(100% - 2rem); content: "a /* b */ c"; }`)
	f.Add(`@container (width < 600px) { td::before { content: var(--label-1) ": "; } }`)
	f.Add(`.broken { color: red; `)

	f.Fuzz(func(t *testing.T, input string) {
		min1, err := css.Minify(input)
		if err != nil {
			return
		}
		// Idempotence: minifying an already minified valid CSS string must produce the exact same string
		min2, err := css.Minify(min1)
		if err != nil {
			t.Fatalf("second Minify failed on valid first Minify output %q: %v", min1, err)
		}
		if min1 != min2 {
			t.Fatalf("Minify is not idempotent:\nmin1: %q\nmin2: %q", min1, min2)
		}
		if _, err := css.Analyze(min1); err != nil {
			t.Fatalf("Analyze failed on valid minified CSS: %v", err)
		}
	})
}

func FuzzBuildThemeCSS(f *testing.F) {
	f.Add(":root", "--raw-primary", "#0f766e", "#2dd4bf")
	f.Add("[data-raw-theme=\"acme\"]", "--raw-radius-md", "0.5rem", "0.5rem")
	f.Add(":root } body {", "--raw-primary", "#fff; url(evil)", "#000")

	f.Fuzz(func(t *testing.T, selector, tokenName, lightVal, darkVal string) {
		out, err := css.BuildThemeCSS(css.ThemeConfig{
			Selector: selector,
			LightTokens: map[string]string{
				tokenName: lightVal,
			},
			DarkTokens: map[string]string{
				tokenName: darkVal,
			},
		})
		if err != nil {
			return
		}
		// Any generated theme CSS must pass structural CSS validation and contain no injection markers
		if err := css.ValidateCSS(out); err != nil {
			t.Fatalf("BuildThemeCSS produced invalid CSS %q: %v", out, err)
		}
		if strings.Contains(strings.ToLower(out), "@import") || strings.Contains(strings.ToLower(out), "url(") {
			t.Fatalf("BuildThemeCSS allowed disallowed construct in output: %q", out)
		}
	})
}

func BenchmarkMinifyFullStylesheet(b *testing.B) {
	sheet := css.Stylesheet()
	b.ReportAllocs()
	b.SetBytes(int64(len(sheet)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := css.Minify(sheet); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkBuildThemeCSS(b *testing.B) {
	cfg := css.ThemeConfig{
		Selector: "[data-brand=\"enterprise\"]",
		SharedTokens: map[string]string{
			"--raw-radius-md": "0.5rem",
		},
		LightTokens: map[string]string{
			"--raw-primary":       "#0f766e",
			"--raw-primary-hover": "#115e59",
		},
		DarkTokens: map[string]string{
			"--raw-primary":       "#2dd4bf",
			"--raw-primary-hover": "#5eead4",
		},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := css.BuildThemeCSS(cfg); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkHTTPHandlerServeGzip(b *testing.B) {
	h, err := css.NewHandler(css.HandlerOptions{Prefix: "/assets"})
	if err != nil {
		b.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, h.PrimaryURL(), nil)
	req.Header.Set("Accept-Encoding", "gzip")

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("status = %d", rec.Code)
		}
	}
}
