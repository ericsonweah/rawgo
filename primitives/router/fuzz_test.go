package router_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/router"
)

func FuzzHTTPPatternParse(f *testing.F) {
	seeds := [][3]string{
		{"GET", "/users/:id", ""},
		{"POST", "/orgs/{org:[a-z0-9-]+}/projects/*rest", "api.example.com"},
		{"PROPFIND", "/dav/{path...}", "{tenant}.example.com"},
		{"GET", "/bad//slash", ""},
		{"GET", "/unclosed/{id", "[::1]"},
		{"BAD VERB", "/x", "bad..domain"},
		{"GET", "/*mid/after", ""},
		{"GET", "/users/{id:[unclosed}", ""},
	}
	for _, s := range seeds {
		f.Add(s[0], s[1], s[2])
	}

	f.Fuzz(func(t *testing.T, method, pattern, domain string) {
		rt := router.New(router.Options{
			MaxPatternBytes:    256,
			MaxPatternSegments: 16,
			MaxParamsPerRoute:  8,
		})
		rb := rt.HandleFunc(method, pattern, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		if domain != "" {
			rb.Domain(domain)
		}
		_ = rt.Conflicts()
		err := rt.Compile()
		if err == nil {
			_ = rt.Routes()
		}
	})
}

func FuzzHTTPNormalizeAndServe(f *testing.F) {
	seeds := [][4]string{
		{"GET", "example.com", "/teams/alpha/members", ""},
		{"GET", "ADMIN.EXAMPLE.COM:443", "/teams/a%2Fb/members", "/teams/a%2Fb/members"},
		{"GET", "[::1]:8080", "/files/../../etc/passwd", "/files/%2e%2e/etc/passwd"},
		{"GET", "evil.com/bad", "//teams//alpha//members//", "//teams//alpha//members//"},
		{"OPTIONS", "example.com", "*", ""},
		{"POST", "example.com.", "/teams/%ZZ/members", "/teams/%ZZ/members"},
	}
	for _, s := range seeds {
		f.Add(s[0], s[1], s[2], s[3])
	}

	rt := router.New(router.Options{
		SlashPolicy:         router.SlashRedirect,
		MaxRequestPathBytes: 512,
	})
	rt.Get("/teams/:team/members", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Team", router.Param(r, "team"))
		w.WriteHeader(http.StatusOK)
	})
	rt.Domain("admin.example.com").Get("/admin", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	rt.Get("/files/*filepath", func(w http.ResponseWriter, r *http.Request) {
		fp := router.Param(r, "filepath")
		for _, seg := range strings.Split(fp, "/") {
			if seg == "." || seg == ".." {
				w.Header().Set("X-Dot-Leak", fp)
			}
		}
		w.WriteHeader(http.StatusOK)
	})
	rt.MustCompile()

	f.Fuzz(func(t *testing.T, method, host, pathVal, rawPath string) {
		req := &http.Request{
			Method: method,
			Host:   host,
			URL: &url.URL{
				Path:    pathVal,
				RawPath: rawPath,
			},
			Header: make(http.Header),
		}
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, req)

		if leak := rec.Header().Get("X-Dot-Leak"); leak != "" {
			t.Fatalf("dot traversal leaked into wildcard param: %q", leak)
		}

		if loc := rec.Header().Get("Location"); loc != "" {
			if !strings.HasPrefix(loc, "/") || strings.HasPrefix(loc, "//") || strings.HasPrefix(loc, `/\`) {
				t.Fatalf("unsafe redirect Location emitted: %q", loc)
			}
			for i := 0; i < len(loc); i++ {
				if loc[i] < 0x20 || loc[i] == 0x7F {
					t.Fatalf("control character in Location header: %q", loc)
				}
			}
		}
	})
}

func FuzzReverseURL(f *testing.F) {
	f.Add("acme", "42", "docs/q4/report.pdf")
	f.Add("a/b?c#d", "99", "../secret")
	f.Add("..", "not-digits", "a//b")
	f.Add("tenant-1", "7", "normal/file.txt")

	rt := router.New()
	rt.Domain("{tenant}.example.com").Get("/users/{id:[0-9]+}/files/*path", func(http.ResponseWriter, *http.Request) {}).Name("fuzzed")
	rt.MustCompile()

	f.Fuzz(func(t *testing.T, tenant, id, rest string) {
		u, err := rt.URLHost("https", "fuzzed", map[string]string{
			"tenant": tenant,
			"id":     id,
			"path":   rest,
		}, nil)
		if err != nil {
			return
		}
		parsed, perr := url.Parse(u)
		if perr != nil {
			t.Fatalf("URLHost produced unparseable URL %q: %v", u, perr)
		}
		for _, seg := range strings.Split(strings.TrimPrefix(parsed.Path, "/"), "/") {
			if seg == "." || seg == ".." {
				t.Fatalf("URLHost produced dot-segment in path %q", u)
			}
		}
	})
}

func FuzzMessageDispatcher(f *testing.F) {
	f.Add(uint8(0), "orders.:id.create", "orders.42.create")
	f.Add(uint8(0), "telemetry.*rest", "telemetry.eu.cpu")
	f.Add(uint8(1), "METRIC :cluster/:name *val", "METRIC prod/cpu 85.1")
	f.Add(uint8(1), "AUTH :token", "AUTH  double")

	f.Fuzz(func(t *testing.T, modeByte uint8, pattern, key string) {
		mode := router.KeyModeHierarchical
		if modeByte%2 == 1 {
			mode = router.KeyModeCommand
		}
		d := router.NewDispatcher[int](router.DispatchOptions[int]{
			KeyMode:         mode,
			MaxKeyBytes:     256,
			MaxPatternBytes: 256,
			MaxSegments:     16,
			MaxCaptures:     8,
		})
		d.Handle(pattern, func(ctx context.Context, v int) error {
			_ = router.ParamsFromContext(ctx)
			return nil
		}).Name("r")
		if err := d.Compile(); err != nil {
			return
		}
		_, _, _ = d.Match(key)
		_ = d.Dispatch(context.Background(), key, 1)
	})
}
