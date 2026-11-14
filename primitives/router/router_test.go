package router_test

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/router"
)

func TestZeroSideEffectsOnConstruct(t *testing.T) {
	before := runtime.NumGoroutine()
	rt := router.New()
	rt.Get("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	rt.MustCompile()
	after := runtime.NumGoroutine()
	if after > before {
		t.Fatalf("expected Router construction/compilation to spawn 0 goroutines (before=%d after=%d)", before, after)
	}
}

func TestHTTPPrecedenceAndBacktracking(t *testing.T) {
	rt := router.New()

	// Register from least-specific to most-specific to prove precedence is independent of registration order.
	rt.Get("/items/*rest", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "wildcard:"+router.Param(r, "rest"))
	})
	rt.Get("/items/:slug", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "param:"+router.Param(r, "slug"))
	})
	rt.Get("/items/{id:[0-9]+}", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "number:"+r.PathValue("id"))
	})
	rt.Get("/items/featured", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "static:featured")
	})

	// Deep backtracking across constrained & unconstrained branches:
	// /orgs/42/billing -> matches constrained {orgID:[0-9]+}/audit? No -> backtracks to unconstrained :orgSlug/billing!
	rt.Get("/orgs/{orgID:[0-9]+}/audit", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "org-audit:"+router.Param(r, "orgID"))
	})
	rt.Get("/orgs/:orgSlug/billing", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "org-billing:"+router.Param(r, "orgSlug"))
	})
	rt.Get("/orgs/*fallback", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "org-wild:"+router.Param(r, "fallback"))
	})

	rt.MustCompile()

	cases := []struct {
		path string
		want string
	}{
		{"/items/featured", "static:featured"},
		{"/items/90210", "number:90210"},
		{"/items/wireless-keyboard", "param:wireless-keyboard"},
		{"/items/archive/2026/q4.csv", "wildcard:archive/2026/q4.csv"},
		{"/orgs/42/audit", "org-audit:42"},
		{"/orgs/42/billing", "org-billing:42"},
		{"/orgs/42/unknown/deep", "org-wild:42/unknown/deep"},
	}

	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Body.String() != tc.want {
			t.Fatalf("GET %s -> status=%d body=%q, want 200 %q", tc.path, rec.Code, rec.Body.String(), tc.want)
		}
	}
}

func TestHostSpecificityIndependentOfRegistrationOrder(t *testing.T) {
	rt := router.New(router.Options{
		TrustedHostPolicy: router.TrustedHostPolicy{
			TrustedProxies: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")},
		},
	})

	// Register host-agnostic FIRST, parameterized domain SECOND, exact domain THIRD, IPv6 domain FOURTH.
	rt.Get("/whoami", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "agnostic")
	})
	rt.Domain("{tenant}.example.com").Get("/whoami", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "tenant:"+router.Param(r, "tenant"))
	}).Name("tenant.whoami")
	rt.Domain("admin.example.com").Get("/whoami", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "exact-admin")
	})
	rt.Domain("[::1]").Get("/whoami", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ipv6-loopback")
	})

	// Version specificity: unversioned registered BEFORE v2.
	rt.Get("/feed", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "feed:default")
	})
	rt.Version("v2").Get("/feed", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "feed:v2")
	})

	rt.MustCompile()

	hostCases := []struct {
		name       string
		host       string
		remoteAddr string
		headers    map[string]string
		want       string
	}{
		{
			name: "exact domain beats tenant and agnostic with uppercase and port and trailing dot",
			host: "ADMIN.EXAMPLE.COM.:8443",
			want: "exact-admin",
		},
		{
			name: "parameterized domain beats agnostic",
			host: "Acme_Corp.Example.com:443",
			want: "tenant:acme_corp",
		},
		{
			name: "other domain falls back to host-agnostic",
			host: "unrelated.internal",
			want: "agnostic",
		},
		{
			name: "IPv6 literal without port",
			host: "[::1]",
			want: "ipv6-loopback",
		},
		{
			name: "IPv6 literal with port",
			host: "[::1]:8080",
			want: "ipv6-loopback",
		},
		{
			name:       "untrusted RemoteAddr ignores X-Forwarded-Host spoofing",
			host:       "unrelated.internal",
			remoteAddr: "203.0.113.55:51234",
			headers:    map[string]string{"X-Forwarded-Host": "admin.example.com"},
			want:       "agnostic",
		},
		{
			name:       "trusted proxy RemoteAddr honors Forwarded host",
			host:       "internal-lb.local",
			remoteAddr: "10.1.2.3:41000",
			headers:    map[string]string{"Forwarded": `for=198.51.100.2;host="billing.example.com:443";proto=https`},
			want:       "tenant:billing",
		},
		{
			name: "hostile Host header with slash never matches domain route",
			host: "admin.example.com/evil",
			want: "agnostic",
		},
	}

	for _, tc := range hostCases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://placeholder/whoami", nil)
			req.Host = tc.host
			if tc.remoteAddr != "" {
				req.RemoteAddr = tc.remoteAddr
			}
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			rt.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK || rec.Body.String() != tc.want {
				t.Fatalf("got %d %q, want 200 %q", rec.Code, rec.Body.String(), tc.want)
			}
		})
	}

	// Verify Version precedence via X-API-Version and Accept header.
	for _, hdr := range []map[string]string{
		{"X-API-Version": "v2"},
		{"Accept": "application/json; version=v2"},
	} {
		req := httptest.NewRequest(http.MethodGet, "/feed", nil)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, req)
		if rec.Body.String() != "feed:v2" {
			t.Fatalf("versioned /feed got %q, want feed:v2", rec.Body.String())
		}
	}

	// Verify URLHost reverse URL generation for parameterized domain route.
	absURL, err := rt.URLHost("https", "tenant.whoami", map[string]string{"tenant": "NorthStar"}, url.Values{"tab": {"security"}})
	if err != nil {
		t.Fatalf("URLHost failed: %v", err)
	}
	if absURL != "https://northstar.example.com/whoami?tab=security" {
		t.Fatalf("URLHost = %q, want https://northstar.example.com/whoami?tab=security", absURL)
	}
	if _, err := rt.URLHost("https", "tenant.whoami", map[string]string{"tenant": "bad/host"}, nil); !errors.Is(err, router.ErrParamType) {
		t.Fatalf("expected ErrParamType on invalid domain label, got %v", err)
	}
}

func TestConflictDetectionValidationAndBounds(t *testing.T) {
	t.Run("duplicate static route", func(t *testing.T) {
		rt := router.New()
		rt.Get("/users", func(http.ResponseWriter, *http.Request) {})
		rt.Get("/users", func(http.ResponseWriter, *http.Request) {})
		if err := rt.Compile(); !errors.Is(err, router.ErrRouteConflict) {
			t.Fatalf("expected ErrRouteConflict, got %v", err)
		}
	})

	t.Run("ambiguous parameter names at identical position", func(t *testing.T) {
		rt := router.New()
		rt.Get("/users/:id", func(http.ResponseWriter, *http.Request) {})
		rt.Get("/users/{userID}", func(http.ResponseWriter, *http.Request) {})
		if err := rt.Validate(); !errors.Is(err, router.ErrRouteConflict) {
			t.Fatalf("expected ErrRouteConflict, got %v", err)
		}
	})

	t.Run("duplicate catch-all patterns", func(t *testing.T) {
		rt := router.New()
		rt.Get("/assets/*path", func(http.ResponseWriter, *http.Request) {})
		rt.Get("/assets/{rest...}", func(http.ResponseWriter, *http.Request) {})
		if err := rt.Validate(); !errors.Is(err, router.ErrRouteConflict) {
			t.Fatalf("expected ErrRouteConflict, got %v", err)
		}
	})

	t.Run("duplicate route name", func(t *testing.T) {
		rt := router.New()
		rt.Get("/a", func(http.ResponseWriter, *http.Request) {}).Name("dup")
		rt.Get("/b", func(http.ResponseWriter, *http.Request) {}).Name("dup")
		if err := rt.Compile(); !errors.Is(err, router.ErrDuplicateRouteName) {
			t.Fatalf("expected ErrDuplicateRouteName, got %v", err)
		}
	})

	t.Run("invalid patterns and methods", func(t *testing.T) {
		badPatterns := []string{
			"",
			"no-leading-slash",
			"/double//slash",
			"/files/*mid/more",
			"/files/{mid...}/more",
			"/users/{unclosed",
			"/users/:id/:id",
			"/users/{id:[unclosed}",
			"/users/foo*bar",
			"/users?query=1",
		}
		for _, pat := range badPatterns {
			rt := router.New()
			rt.Get(pat, func(http.ResponseWriter, *http.Request) {})
			if err := rt.Validate(); !errors.Is(err, router.ErrInvalidPattern) {
				t.Fatalf("pattern %q: expected ErrInvalidPattern, got %v", pat, err)
			}
		}

		rt := router.New()
		rt.HandleFunc("BAD METHOD", "/ok", func(http.ResponseWriter, *http.Request) {})
		if err := rt.Validate(); !errors.Is(err, router.ErrInvalidMethod) {
			t.Fatalf("expected ErrInvalidMethod, got %v", err)
		}
	})

	t.Run("complexity bounds", func(t *testing.T) {
		rt := router.New(router.Options{
			MaxPatternBytes:    24,
			MaxPatternSegments: 3,
			MaxParamsPerRoute:  2,
		})
		rt.Get("/a/b/c/d", func(http.ResponseWriter, *http.Request) {})
		if err := rt.Validate(); !errors.Is(err, router.ErrInvalidPattern) {
			t.Fatalf("expected segment bound failure, got %v", err)
		}

		rt2 := router.New(router.Options{MaxParamsPerRoute: 2})
		rt2.Get("/:a/:b/:c", func(http.ResponseWriter, *http.Request) {})
		if err := rt2.Validate(); !errors.Is(err, router.ErrInvalidPattern) {
			t.Fatalf("expected param count bound failure, got %v", err)
		}
	})

	t.Run("unknown middleware alias", func(t *testing.T) {
		rt := router.New()
		rt.Get("/secret", func(http.ResponseWriter, *http.Request) {}).MiddlewareNames("missing_mw")
		if err := rt.Compile(); !errors.Is(err, router.ErrUnknownMiddleware) {
			t.Fatalf("expected ErrUnknownMiddleware, got %v", err)
		}
	})
}

func TestPathSecurityNormalizationAndSingleDecode(t *testing.T) {
	rt := router.New(router.Options{
		MaxRequestPathBytes: 128,
	})
	rt.Get("/teams/platform/core/members", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "static-three-seg")
	})
	rt.Get("/teams/:team/members", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "param-team:"+router.Param(r, "team"))
	})
	rt.Get("/files/*filepath", func(w http.ResponseWriter, r *http.Request) {
		val, ok := router.LookupParam(r, "filepath")
		_, _ = fmt.Fprintf(w, "file:%v:%s", ok, val)
	})
	fallbackCalled := false
	rt.Fallback(func(w http.ResponseWriter, _ *http.Request) {
		fallbackCalled = true
		w.WriteHeader(http.StatusTeapot)
	})
	rt.MustCompile()

	// 1. Single-encoded %2F stays inside a single segment (:team = "platform/core") and NEVER matches static 3-seg route.
	{
		req := httptest.NewRequest(http.MethodGet, "http://example.com/teams/platform%2Fcore/members", nil)
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Body.String() != "param-team:platform/core" {
			t.Fatalf("single %%2F got %d %q, want 200 param-team:platform/core", rec.Code, rec.Body.String())
		}
	}

	// 2. Double-encoded %252F is decoded AT MOST ONCE -> "platform%2Fcore" (never "platform/core").
	{
		req := httptest.NewRequest(http.MethodGet, "http://example.com/teams/platform%252Fcore/members", nil)
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Body.String() != "param-team:platform%2Fcore" {
			t.Fatalf("double-encoded %%252F got %d %q, want 200 param-team:platform%%2Fcore", rec.Code, rec.Body.String())
		}
	}

	// 3. Malformed percent escapes and NUL/control bytes -> 400 Bad Request (never Fallback).
	badTargets := []string{
		"/teams/%ZZ/members",
		"/teams/%2/members",
		"/teams/bad%00null/members",
		"/files/doc%00.txt",
	}
	for _, rawTarget := range badTargets {
		fallbackCalled = false
		req := &http.Request{
			Method: http.MethodGet,
			Host:   "example.com",
			URL:    &url.URL{Path: rawTarget, RawPath: rawTarget},
			Header: make(http.Header),
		}
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("malformed target %q -> status %d, want 400", rawTarget, rec.Code)
		}
		if fallbackCalled {
			t.Fatalf("malformed target %q unexpectedly reached Fallback", rawTarget)
		}
	}

	// 4. Dot-segments ("." and "..", raw or single-unescaped) -> 404 Not Found across ALL routes and NEVER reach Fallback!
	dotTargets := []string{
		"/..",
		"/.",
		"/files/../etc/passwd",
		"/files/%2e%2e/etc/passwd",
		"/files/%2e%2e/team%2Fdocs",
		"/teams/../admin",
		"/teams/%2e/members",
	}
	for _, dt := range dotTargets {
		fallbackCalled = false
		req := httptest.NewRequest(http.MethodGet, "http://example.com"+dt, nil)
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("dot target %q -> status %d, want 404", dt, rec.Code)
		}
		if fallbackCalled {
			t.Fatalf("dot target %q must never reach Fallback", dt)
		}
	}

	// 5. Interior repeated slashes ("/teams//alpha/members") NEVER silently collapse under SlashNormalize.
	{
		req := httptest.NewRequest(http.MethodGet, "http://example.com/teams//alpha/members", nil)
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, req)
		if rec.Code != http.StatusTeapot { // hits Fallback because no route matched, NOT /teams/alpha/members!
			t.Fatalf("interior // under SlashNormalize got %d %q, want 418 Fallback", rec.Code, rec.Body.String())
		}
	}

	// 6. Oversized request path -> 414 URI Too Long.
	{
		longPath := "/files/" + strings.Repeat("a", 200)
		req := httptest.NewRequest(http.MethodGet, longPath, nil)
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, req)
		if rec.Code != http.StatusRequestURITooLong {
			t.Fatalf("oversize path got %d, want 414", rec.Code)
		}
	}

	// 7. RejectEncodedSlashes, RejectEncodedBackslashes, RequireValidUTF8Path options.
	strictRT := router.New(router.Options{
		RejectEncodedSlashes:     true,
		RejectEncodedBackslashes: true,
		RequireValidUTF8Path:     true,
	})
	strictRT.Get("/items/:name", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, router.Param(r, "name"))
	})
	strictRT.MustCompile()

	for _, rejected := range []string{"/items/a%2Fb", "/items/a%5Cb", "/items/%FF%FE"} {
		req := httptest.NewRequest(http.MethodGet, "http://example.com"+rejected, nil)
		rec := httptest.NewRecorder()
		strictRT.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("strict encoded path %q got %d, want 400", rejected, rec.Code)
		}
	}

	// Valid UTF-8 succeeds.
	utfReq := httptest.NewRequest(http.MethodGet, "/items/caf%C3%A9", nil)
	utfRec := httptest.NewRecorder()
	strictRT.ServeHTTP(utfRec, utfReq)
	if utfRec.Code != http.StatusOK || utfRec.Body.String() != "café" {
		t.Fatalf("UTF-8 path got %d %q, want 200 café", utfRec.Code, utfRec.Body.String())
	}
}

func TestSlashRedirectAndOpenRedirectPrevention(t *testing.T) {
	rt := router.New(router.Options{SlashPolicy: router.SlashRedirect})
	rt.Get("/articles", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "articles") })
	rt.Post("/submit/", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "submitted") })

	// Adversarial redirect destinations must be neutralized to "/".
	rt.Redirect("/bad-proto", "https://evil.example/phish", http.StatusFound)
	rt.Redirect("/bad-schemeless", "//evil.example/phish", http.StatusMovedPermanently)
	rt.Redirect("/bad-backslash", `/\evil.example`, http.StatusFound)
	rt.Redirect("/bad-js", "javascript:alert(1)", http.StatusFound)
	rt.TemporaryRedirect("/legacy-post", "/submit/")
	rt.MustCompile()

	// GET /articles/?page=2 -> 301 /articles?page=2
	{
		req := httptest.NewRequest(http.MethodGet, "/articles/?page=2", nil)
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, req)
		if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != "/articles?page=2" {
			t.Fatalf("GET trailing slash redirect got %d Location=%q", rec.Code, rec.Header().Get("Location"))
		}
	}

	// POST /submit -> 308 /submit/ (method-preserving)
	{
		req := httptest.NewRequest(http.MethodPost, "/submit?src=cli", nil)
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, req)
		if rec.Code != http.StatusPermanentRedirect || rec.Header().Get("Location") != "/submit/?src=cli" {
			t.Fatalf("POST slash redirect got %d Location=%q", rec.Code, rec.Header().Get("Location"))
		}
	}

	// Repeated slashes under SlashRedirect -> canonical single-slash redirect (never open //evil.com!).
	{
		req := httptest.NewRequest(http.MethodGet, "//articles//?k=1", nil)
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, req)
		if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != "/articles?k=1" {
			t.Fatalf("repeated slash redirect got %d Location=%q", rec.Code, rec.Header().Get("Location"))
		}
	}

	for _, p := range []string{"/bad-proto", "/bad-schemeless", "/bad-backslash", "/bad-js"} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, req)
		loc := rec.Header().Get("Location")
		if loc != "/" {
			t.Fatalf("unsafe redirect %s produced Location=%q, want /", p, loc)
		}
	}

	// 307 TemporaryRedirect preserves POST method.
	{
		req := httptest.NewRequest(http.MethodPost, "/legacy-post?x=1", nil)
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, req)
		if rec.Code != http.StatusTemporaryRedirect || rec.Header().Get("Location") != "/submit/?x=1" {
			t.Fatalf("TemporaryRedirect POST got %d Location=%q", rec.Code, rec.Header().Get("Location"))
		}
	}
}

func TestMethodSemanticsHeadOptionsAndAllow(t *testing.T) {
	rt := router.New()
	rt.Get("/tasks/:id", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Task", router.Param(r, "id"))
		_, _ = io.WriteString(w, "body")
	})
	rt.Put("/tasks/:id", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	rt.Delete("/tasks/:id", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })

	// Explicit OPTIONS route overrides automatic OPTIONS on /custom-cors.
	rt.Get("/custom-cors", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	rt.Options("/custom-cors", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Explicit-Options", "true")
		w.WriteHeader(http.StatusAccepted)
	})
	rt.MustCompile()

	// 1. HEAD falls back to GET.
	{
		req := httptest.NewRequest(http.MethodHead, "/tasks/77", nil)
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Header().Get("X-Task") != "77" {
			t.Fatalf("HEAD fallback got %d X-Task=%q", rec.Code, rec.Header().Get("X-Task"))
		}
	}

	// 2. Automatic OPTIONS /tasks/77 -> 204 + sorted Allow, ZERO implicit CORS headers.
	{
		req := httptest.NewRequest(http.MethodOptions, "/tasks/77", nil)
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, req)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("auto OPTIONS status = %d, want 204", rec.Code)
		}
		if got := rec.Header().Get("Allow"); got != "DELETE, GET, HEAD, OPTIONS, PUT" {
			t.Fatalf("auto OPTIONS Allow = %q, want %q", got, "DELETE, GET, HEAD, OPTIONS, PUT")
		}
		for k := range rec.Header() {
			if strings.HasPrefix(strings.ToLower(k), "access-control-") {
				t.Fatalf("auto OPTIONS unexpectedly set CORS header %q", k)
			}
		}
	}

	// 3. Explicit OPTIONS route overrides automatic OPTIONS.
	{
		req := httptest.NewRequest(http.MethodOptions, "/custom-cors", nil)
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, req)
		if rec.Code != http.StatusAccepted || rec.Header().Get("X-Explicit-Options") != "true" {
			t.Fatalf("explicit OPTIONS got %d, want 202", rec.Code)
		}
	}

	// 4. OPTIONS * server-wide capability discovery.
	{
		req := &http.Request{
			Method:     http.MethodOptions,
			RequestURI: "*",
			URL:        &url.URL{Path: "*"},
			Header:     make(http.Header),
		}
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, req)
		if rec.Code != http.StatusNoContent || !strings.Contains(rec.Header().Get("Allow"), "GET") {
			t.Fatalf("OPTIONS * got %d Allow=%q", rec.Code, rec.Header().Get("Allow"))
		}
	}

	// 5. POST /tasks/77 -> 405 Method Not Allowed with exact Allow header.
	{
		req := httptest.NewRequest(http.MethodPost, "/tasks/77", nil)
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "DELETE, GET, HEAD, OPTIONS, PUT" {
			t.Fatalf("405 got status=%d Allow=%q", rec.Code, rec.Header().Get("Allow"))
		}
	}
}

func TestMountingServeMuxInteropAndCustomMethods(t *testing.T) {
	// Sub-router mounted under /dav supporting custom WebDAV PROPFIND and encoded RawPath preservation.
	davSub := router.New()
	davSub.HandleFunc("PROPFIND", "/collections/:col", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, "propfind col=%s prefix=%s query=%s",
			router.Param(r, "col"),
			router.MountPrefixFromContext(r.Context()),
			r.URL.RawQuery,
		)
	})
	davSub.Get("/", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, "dav-root path=%s prefix=%s", r.URL.Path, router.MountPrefixFromContext(r.Context()))
	})

	root := router.New()
	// Explicit route under /dav/status beats MountStrip("/dav", ...).
	root.Get("/dav/status", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "explicit-dav-status")
	})
	root.MountStrip("/dav", davSub)

	// Mount root onto a standard-library *http.ServeMux under /v1!
	stdMux := http.NewServeMux()
	root.RegisterOnMux(stdMux, "/v1")

	// 1. Custom HTTP method PROPFIND + %2F RawPath preservation + query preservation + nested MountPrefix!
	{
		req := httptest.NewRequest("PROPFIND", "http://example.com/v1/dav/collections/team%2Fdocs?depth=1", nil)
		rec := httptest.NewRecorder()
		stdMux.ServeHTTP(rec, req)
		want := "propfind col=team/docs prefix=/v1/dav query=depth=1"
		if rec.Code != http.StatusOK || rec.Body.String() != want {
			t.Fatalf("mounted PROPFIND got %d %q, want 200 %q", rec.Code, rec.Body.String(), want)
		}
	}

	// 2. Exact mount prefix /v1/dav strips cleanly to "/" (never "").
	{
		req := httptest.NewRequest(http.MethodGet, "http://example.com/v1/dav", nil)
		rec := httptest.NewRecorder()
		stdMux.ServeHTTP(rec, req)
		want := "dav-root path=/ prefix=/v1/dav"
		if rec.Code != http.StatusOK || rec.Body.String() != want {
			t.Fatalf("exact mount root got %d %q, want 200 %q", rec.Code, rec.Body.String(), want)
		}
	}

	// 3. Explicit route /dav/status beats MountStrip("/dav").
	{
		req := httptest.NewRequest(http.MethodGet, "http://example.com/v1/dav/status", nil)
		rec := httptest.NewRecorder()
		stdMux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Body.String() != "explicit-dav-status" {
			t.Fatalf("explicit route vs mount got %d %q", rec.Code, rec.Body.String())
		}
	}

	// 4. Segment-boundary safety: /dav2 does NOT match MountStrip("/dav").
	{
		req := httptest.NewRequest(http.MethodGet, "http://example.com/v1/dav2", nil)
		rec := httptest.NewRecorder()
		stdMux.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("/v1/dav2 got %d, want 404", rec.Code)
		}
	}
}

type customStatusErr struct {
	code int
	msg  string
}

func (e customStatusErr) Error() string   { return e.msg }
func (e customStatusErr) StatusCode() int { return e.code }

func TestErrorAdapterPanicCommitmentAndObservation(t *testing.T) {
	var (
		mu         sync.Mutex
		events     []router.RouteEvent
		errCommits []bool
	)

	rt := router.New(router.Options{
		RecordMatchedRouteInfo: true,
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error, committed bool) {
			mu.Lock()
			errCommits = append(errCommits, committed)
			mu.Unlock()
			if committed {
				// Never write duplicate status or trailing JSON when response is already committed.
				return
			}
			var sc router.StatusCoder
			code := http.StatusInternalServerError
			if errors.As(err, &sc) {
				code = sc.StatusCode()
			}
			http.Error(w, err.Error(), code)
		},
		Observer: func(ev router.RouteEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
			if ev.RouteName == "panic-observer-test" {
				panic("observer bug must not crash ServeHTTP")
			}
		},
	})

	rt.GetErr("/pre-commit-err/:secret", func(_ http.ResponseWriter, _ *http.Request) error {
		return customStatusErr{code: http.StatusConflict, msg: "duplicate slug"}
	}).Name("items.conflict")

	rt.GetErr("/post-commit-err", func(w http.ResponseWriter, _ *http.Request) error {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "partial-stream")
		return errors.New("broken pipe mid-stream")
	}).Name("items.stream_err")

	rt.Get("/panic-pre", func(_ http.ResponseWriter, _ *http.Request) {
		panic("boom before write")
	}).Name("items.panic_pre")

	rt.Get("/panic-post", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "already-committed")
		panic("boom after write")
	}).Name("items.panic_post")

	rt.Get("/obs-panic", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}).Name("panic-observer-test")

	rt.MustCompile()

	// 1. Pre-commit error -> 409 Conflict, committed=false, MatchedPattern masks ":secret" (no raw PII!).
	{
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/pre-commit-err/my-private-token", nil))
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "duplicate slug") {
			t.Fatalf("pre-commit error got %d %q", rec.Code, rec.Body.String())
		}
	}

	// 2. Post-commit error -> keeps 200 "partial-stream", committed=true, zero duplicate write!
	{
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/post-commit-err", nil))
		if rec.Code != http.StatusOK || rec.Body.String() != "partial-stream" {
			t.Fatalf("post-commit error got %d %q, want 200 partial-stream", rec.Code, rec.Body.String())
		}
	}

	// 3. Panic before commit -> 500 Internal Server Error.
	{
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/panic-pre", nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("pre-commit panic got %d, want 500", rec.Code)
		}
	}

	// 4. Panic after commit -> preserves 200 "already-committed" without appending 500 error body!
	{
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/panic-post", nil))
		if rec.Code != http.StatusOK || rec.Body.String() != "already-committed" {
			t.Fatalf("post-commit panic got %d %q, want 200 already-committed", rec.Code, rec.Body.String())
		}
	}

	// 5. Panicking observer does not crash ServeHTTP.
	{
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/obs-panic", nil))
		if rec.Code != http.StatusNoContent {
			t.Fatalf("obs-panic got %d, want 204", rec.Code)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(errCommits) != 2 || errCommits[0] != false || errCommits[1] != true {
		t.Fatalf("unexpected ErrorHandler committed flags: %+v", errCommits)
	}
	if len(events) != 5 {
		t.Fatalf("expected 5 observed RouteEvents, got %d", len(events))
	}
	if events[0].MatchedPattern != "/pre-commit-err/:secret" || strings.Contains(events[0].MatchedPattern, "my-private-token") {
		t.Fatalf("RouteEvent leaked raw parameter or wrong pattern: %+v", events[0])
	}
	if events[2].Outcome != router.OutcomePanicked || events[3].Outcome != router.OutcomePanicked {
		t.Fatalf("expected OutcomePanicked on panic routes, got %+v / %+v", events[2], events[3])
	}
}

type bareResponseWriter struct {
	hdr  http.Header
	code int
	buf  bytes.Buffer
}

func (b *bareResponseWriter) Header() http.Header {
	if b.hdr == nil {
		b.hdr = make(http.Header)
	}
	return b.hdr
}
func (b *bareResponseWriter) WriteHeader(statusCode int) { b.code = statusCode }
func (b *bareResponseWriter) Write(p []byte) (int, error) {
	if b.code == 0 {
		b.code = http.StatusOK
	}
	return b.buf.Write(p)
}

func TestRealHTTPStreamingUpgradeAndExactResponseWriterCapabilities(t *testing.T) {
	rt := router.New()
	rt.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Router-MW", "active")
			next.ServeHTTP(w, r)
		})
	})

	// 1. Negative capability proof: bareResponseWriter implements NEITHER Flusher, Hijacker, nor ReaderFrom.
	rt.Get("/check-caps", func(w http.ResponseWriter, _ *http.Request) {
		_, hasFlush := w.(http.Flusher)
		_, hasHijack := w.(http.Hijacker)
		_, hasRF := w.(io.ReaderFrom)
		rc := http.NewResponseController(w)
		flushErr := rc.Flush()
		_, _, hijackErr := rc.Hijack()
		_, _ = fmt.Fprintf(w, "flush=%v hijack=%v rf=%v rcFlushErr=%v rcHijackErr=%v",
			hasFlush, hasHijack, hasRF,
			errors.Is(flushErr, http.ErrNotSupported),
			errors.Is(hijackErr, http.ErrNotSupported),
		)
	})

	// 2. Real SSE streaming route using http.Flusher and http.ResponseController.
	rt.Get("/sse", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		rc := http.NewResponseController(w)
		for i := 1; i <= 3; i++ {
			select {
			case <-r.Context().Done():
				return
			default:
			}
			_, _ = fmt.Fprintf(w, "data: tick-%d\n\n", i)
			if err := rc.Flush(); err != nil {
				t.Errorf("ResponseController.Flush failed: %v", err)
				return
			}
		}
	})

	// 3. Real HTTP 101 Switching Protocols upgrade route using http.Hijacker.
	rt.Get("/upgrade", func(w http.ResponseWriter, r *http.Request) {
		if !strings.EqualFold(r.Header.Get("Upgrade"), "rawgo-demo") {
			http.Error(w, "missing upgrade", http.StatusUpgradeRequired)
			return
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "hijack unsupported", http.StatusInternalServerError)
			return
		}
		conn, rw, err := hj.Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: rawgo-demo\r\n\r\n")
		_ = rw.Flush()
		line, err := rw.ReadString('\n')
		if err != nil {
			return
		}
		_, _ = rw.WriteString("ECHO:" + strings.ToUpper(strings.TrimSpace(line)) + "\n")
		_ = rw.Flush()
	})

	rt.MustCompile()

	// Verify negative capability test against bareResponseWriter.
	bare := &bareResponseWriter{}
	rt.ServeHTTP(bare, httptest.NewRequest(http.MethodGet, "/check-caps", nil))
	wantCaps := "flush=false hijack=false rf=false rcFlushErr=true rcHijackErr=true"
	if bare.buf.String() != wantCaps {
		t.Fatalf("capability preservation mismatch: got %q, want %q", bare.buf.String(), wantCaps)
	}

	// Start real TCP HTTP server for streaming + hijack verification.
	srv := httptest.NewServer(rt)
	defer srv.Close()

	// Test real SSE stream over TCP.
	resp, err := srv.Client().Get(srv.URL + "/sse")
	if err != nil {
		t.Fatalf("GET /sse failed: %v", err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("reading /sse stream failed: %v", err)
	}
	if resp.Header.Get("X-Router-MW") != "active" || !strings.Contains(string(body), "data: tick-3") {
		t.Fatalf("SSE response unexpected: headers=%v body=%q", resp.Header, string(body))
	}

	// Test real 101 connection upgrade over raw TCP socket.
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse server URL: %v", err)
	}
	rawConn, err := net.DialTimeout("tcp", u.Host, 2*time.Second)
	if err != nil {
		t.Fatalf("dial upgrade server: %v", err)
	}
	defer rawConn.Close()
	_ = rawConn.SetDeadline(time.Now().Add(2 * time.Second))

	_, err = io.WriteString(rawConn, "GET /upgrade HTTP/1.1\r\nHost: "+u.Host+"\r\nConnection: Upgrade\r\nUpgrade: rawgo-demo\r\n\r\n")
	if err != nil {
		t.Fatalf("write upgrade request: %v", err)
	}
	br := bufio.NewReader(rawConn)
	statusLine, err := br.ReadString('\n')
	if err != nil || !strings.Contains(statusLine, "101 Switching Protocols") {
		t.Fatalf("expected 101 Switching Protocols, got %q (err=%v)", statusLine, err)
	}
	for {
		hdrLine, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("reading upgrade headers: %v", err)
		}
		if hdrLine == "\r\n" {
			break
		}
	}
	if _, err := io.WriteString(rawConn, "hello upgrade\n"); err != nil {
		t.Fatalf("write upgraded payload: %v", err)
	}
	echoLine, err := br.ReadString('\n')
	if err != nil || strings.TrimSpace(echoLine) != "ECHO:HELLO UPGRADE" {
		t.Fatalf("upgraded socket echo = %q (err=%v), want ECHO:HELLO UPGRADE", echoLine, err)
	}
}

func TestReverseURLGenerationAndTypedParams(t *testing.T) {
	rt := router.New()
	rt.Get("/orgs/:orgID/users/{userID:[0-9]+}/flag/:enabled/key/:uuid/*rest", func(w http.ResponseWriter, r *http.Request) {
		uid, err1 := router.ParamInt(r, "userID")
		u64, err2 := router.ParamUint64(r, "userID")
		flag, err3 := router.ParamBool(r, "enabled")
		id, err4 := router.ParamUUID(r, "uuid")
		rest, hasRest := router.LookupParam(r, "rest")
		_, hasMissing := router.LookupParam(r, "nope")
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
			http.Error(w, "typed param parse failed", http.StatusBadRequest)
			return
		}
		_, _ = fmt.Fprintf(w, "org=%s uid=%d u64=%d flag=%v uuid=%s rest=%q(%v) missing=%v",
			router.Param(r, "orgID"), uid, u64, flag, id, rest, hasRest, hasMissing,
		)
	}).Name("complex.show").Defaults("enabled", "true")
	rt.MustCompile()

	validUUID := "550E8400-E29B-41D4-A716-446655440000"
	built, err := rt.URLQuery("complex.show", map[string]string{
		"orgID":  "team/a?b#c",
		"userID": "42",
		"uuid":   validUUID,
		"rest":   "docs/2026 report.pdf",
	}, url.Values{"view": {"compact"}})
	if err != nil {
		t.Fatalf("URLQuery failed: %v", err)
	}
	if !strings.Contains(built, "team%2Fa%3Fb%23c") || !strings.HasSuffix(built, "?view=compact") {
		t.Fatalf("URLQuery did not escape unsafe chars properly: %q", built)
	}

	// Constraint violation in reverse URL generation fails cleanly.
	if _, err := rt.URL("complex.show", "orgID", "acme", "userID", "not-a-number", "uuid", validUUID, "rest", "a"); !errors.Is(err, router.ErrParamType) {
		t.Fatalf("expected ErrParamType on reverse URL constraint mismatch, got %v", err)
	}
	// Traversal segment in wildcard fails reverse URL generation.
	if _, err := rt.URL("complex.show", "orgID", "acme", "userID", "7", "uuid", validUUID, "rest", "a/../secret"); !errors.Is(err, router.ErrParamType) {
		t.Fatalf("expected ErrParamType on reverse URL '..' segment, got %v", err)
	}

	// Dispatch built URL back through Router!
	req := httptest.NewRequest(http.MethodGet, "http://example.com"+built, nil)
	rec := httptest.NewRecorder()
	rt.ServeHTTP(rec, req)
	want := `org=team/a?b#c uid=42 u64=42 flag=true uuid=550e8400-e29b-41d4-a716-446655440000 rest="docs/2026 report.pdf"(true) missing=false`
	if rec.Code != http.StatusOK || rec.Body.String() != want {
		t.Fatalf("roundtrip got %d %q, want 200 %q", rec.Code, rec.Body.String(), want)
	}
}

func TestCooperativeTimeoutAndConcurrentSnapshotSwap(t *testing.T) {
	rt := router.New()
	rt.Use(router.TimeoutMiddleware(25 * time.Millisecond))
	rt.Get("/slow", func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
		if errors.Is(r.Context().Err(), context.DeadlineExceeded) {
			w.WriteHeader(http.StatusGatewayTimeout)
		}
	})
	rt.Get("/ping", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	rt.MustCompile()

	rec := httptest.NewRecorder()
	rt.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/slow", nil))
	if rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("TimeoutMiddleware got %d, want 504", rec.Code)
	}

	// Zero-allocation proof on compiled static HTTP route!
	staticRT := router.New(router.Options{DisableBodyLimit: true})
	staticRT.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	staticRT.MustCompile()
	staticReq := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	discardRW := &bareResponseWriter{}
	allocs := testing.AllocsPerRun(200, func() {
		discardRW.code = 0
		staticRT.ServeHTTP(discardRW, staticReq)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 B/op and 0 allocs/op on static ServeHTTP, got %.2f allocs/op", allocs)
	}
	matchAllocs := testing.AllocsPerRun(200, func() {
		_, ok := staticRT.MatchRouteOnly(staticReq)
		if !ok {
			t.Fatal("MatchRouteOnly failed")
		}
	})
	if matchAllocs != 0 {
		t.Fatalf("expected 0 allocs/op on MatchRouteOnly, got %.2f", matchAllocs)
	}

	// Concurrent dispatch + runtime route registration & recompilation under -race.
	var wg sync.WaitGroup
	var served atomic.Int64
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			localRW := &bareResponseWriter{}
			req := httptest.NewRequest(http.MethodGet, "/ping", nil)
			for j := 0; j < 250; j++ {
				localRW.code = 0
				rt.ServeHTTP(localRW, req)
				if localRW.code != http.StatusOK {
					t.Errorf("concurrent /ping status = %d", localRW.code)
					return
				}
				served.Add(1)
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			p := fmt.Sprintf("/dynamic-%d", i)
			rt.Get(p, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
			if err := rt.Compile(); err != nil {
				t.Errorf("concurrent Compile failed: %v", err)
				return
			}
		}
	}()
	wg.Wait()
	if served.Load() != 2000 {
		t.Fatalf("expected 2000 served requests, got %d", served.Load())
	}
}

func TestDefaultStarterRouteOverrideWithoutConflict(t *testing.T) {
	rt := router.New()
	rt.Post("/auth/login", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("starter-default"))
	}).Name("auth.login").Default()

	// Before override, starter default handles POST /auth/login and resolves URL("auth.login").
	w0 := httptest.NewRecorder()
	rt.ServeHTTP(w0, httptest.NewRequest(http.MethodPost, "/auth/login", nil))
	if w0.Body.String() != "starter-default" {
		t.Fatalf("expected starter-default before override, got %q", w0.Body.String())
	}

	// Explicit consumer route overrides Default route cleanly without ErrRouteConflict or ErrDuplicateRouteName.
	rt.Post("/auth/login", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("custom-override"))
	}).Name("auth.login")

	if err := rt.Validate(); err != nil {
		t.Fatalf("expected Validate() == nil when overriding Default route, got %v", err)
	}
	u, err := rt.URL("auth.login")
	if err != nil || u != "/auth/login" {
		t.Fatalf("expected URL(auth.login) == /auth/login, got %q (%v)", u, err)
	}
	w1 := httptest.NewRecorder()
	rt.ServeHTTP(w1, httptest.NewRequest(http.MethodPost, "/auth/login", nil))
	if w1.Body.String() != "custom-override" {
		t.Fatalf("expected custom-override after override, got %q", w1.Body.String())
	}
}
