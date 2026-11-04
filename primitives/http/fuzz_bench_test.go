package rawhttp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func FuzzRouterDispatch(f *testing.F) {
	f.Add("GET", "/users/42/orders/99")
	f.Add("GET", "/users/../admin")
	f.Add("GET", "/users/%2f/orders")
	f.Add("POST", "/files/a/b/c.txt")
	f.Add("OPTIONS", "/users/42/orders/99")

	rt := NewRouter()
	rt.Get("/users/{userID:[0-9]+}/orders/:orderID", func(w http.ResponseWriter, r *http.Request) {
		_ = Text(w, http.StatusOK, Param(r, "userID")+":"+Param(r, "orderID"))
	})
	rt.Post("/files/*filepath", func(w http.ResponseWriter, r *http.Request) {
		_ = Text(w, http.StatusOK, Param(r, "filepath"))
	})
	rt.MustCompile()

	f.Fuzz(func(t *testing.T, method, path string) {
		if method == "" || strings.ContainsAny(method, " \t\r\n") {
			return
		}
		if !strings.HasPrefix(path, "/") || strings.ContainsAny(path, " \t\r\n") {
			return
		}
		req, err := http.NewRequest(method, "http://example.com"+path, nil)
		if err != nil {
			return
		}
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, req)
		if rec.Code < 100 || rec.Code > 599 {
			t.Fatalf("invalid HTTP status code %d", rec.Code)
		}
	})
}

func FuzzDecodeJSON(f *testing.F) {
	f.Add(`{"email":"user@example.com","age":30}`)
	f.Add(`{"email":"user@example.com","age":30,"unknown":1}`)
	f.Add(`{"email":"user@example.com","age":30}{"trailing":true}`)
	f.Add(`not-json`)
	f.Add(``)

	f.Fuzz(func(t *testing.T, body string) {
		req := httptest.NewRequest(http.MethodPost, "/decode", strings.NewReader(body))
		rec := httptest.NewRecorder()
		_, _ = DecodeJSON[sampleCreateUserPayload](rec, req, WithMaxJSONBytes(2048))
	})
}

func FuzzSanitizeFilenameAndRedirect(f *testing.F) {
	f.Add("../../etc/passwd\x00.txt", "https://evil.com/phish")
	f.Add("report-2026.pdf", "/dashboard/overview")
	f.Add("..\\", "//evil.com")

	f.Fuzz(func(t *testing.T, filename, redirectLoc string) {
		safe := SanitizeFilename(filename)
		if safe == "" || safe == "." || safe == ".." || strings.ContainsAny(safe, "/\\\x00\r\n") {
			t.Fatalf("SanitizeFilename produced unsafe result %q from %q", safe, filename)
		}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		_ = SafeRedirect(rec, req, redirectLoc, http.StatusSeeOther, "trusted.example.com")
	})
}

func BenchmarkStaticRouting_RawHTTP(b *testing.B) {
	rt := NewRouter(RouterOptions{DisableContextParams: true})
	rt.Get("/api/v1/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	rt.MustCompile()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/healthz", nil)
	w := &benchDiscardWriter{hdr: make(http.Header)}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rt.ServeHTTP(w, req)
	}
}

func BenchmarkStaticRouting_StdlibMux(b *testing.B) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/healthz", nil)
	w := &benchDiscardWriter{hdr: make(http.Header)}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		mux.ServeHTTP(w, req)
	}
}

func BenchmarkDynamicRouting_RawHTTP(b *testing.B) {
	rt := NewRouter(RouterOptions{DisableContextParams: true})
	rt.Get("/api/v1/orgs/{orgID}/projects/{projectID}", func(w http.ResponseWriter, r *http.Request) {
		_ = r.PathValue("orgID")
		_ = r.PathValue("projectID")
		w.WriteHeader(http.StatusOK)
	})
	rt.MustCompile()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/orgs/acme/projects/apollo", nil)
	w := &benchDiscardWriter{hdr: make(http.Header)}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rt.ServeHTTP(w, req)
	}
}

func BenchmarkDynamicRouting_StdlibMux(b *testing.B) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/orgs/{orgID}/projects/{projectID}", func(w http.ResponseWriter, r *http.Request) {
		_ = r.PathValue("orgID")
		_ = r.PathValue("projectID")
		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/orgs/acme/projects/apollo", nil)
	w := &benchDiscardWriter{hdr: make(http.Header)}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		mux.ServeHTTP(w, req)
	}
}

func BenchmarkJSONDecodeAndRespond_RawHTTP(b *testing.B) {
	payload := `{"email":"alice@example.com","age":29}`
	w := &benchDiscardWriter{hdr: make(http.Header)}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodPost, "/users", strings.NewReader(payload))
		val, err := DecodeJSON[sampleCreateUserPayload](w, req)
		if err != nil {
			b.Fatal(err)
		}
		_ = JSON(w, http.StatusOK, val)
	}
}

func BenchmarkJSONDecodeAndRespond_Stdlib(b *testing.B) {
	payload := `{"email":"alice@example.com","age":29}`
	w := &benchDiscardWriter{hdr: make(http.Header)}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodPost, "/users", strings.NewReader(payload))
		req.Body = http.MaxBytesReader(w, req.Body, DefaultMaxJSONBytes)
		dec := json.NewDecoder(req.Body)
		dec.DisallowUnknownFields()
		var val sampleCreateUserPayload
		if err := dec.Decode(&val); err != nil {
			b.Fatal(err)
		}
		val.Normalize()
		if err := val.Validate(); err != nil {
			b.Fatal(err)
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(val)
	}
}

func BenchmarkConcurrentServer_RawHTTP(b *testing.B) {
	srv, err := New()
	if err != nil {
		b.Fatal(err)
	}
	srv.Router().Use(SecurityHeadersMiddleware(), RecoveryMiddleware())
	srv.Router().Get("/api/ping", func(w http.ResponseWriter, _ *http.Request) {
		_ = JSON(w, http.StatusOK, map[string]string{"status": "pong"})
	})
	srv.Router().MustCompile()

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		req := httptest.NewRequest(http.MethodGet, "/api/ping", nil)
		w := &benchDiscardWriter{hdr: make(http.Header)}
		for pb.Next() {
			for k := range w.hdr {
				delete(w.hdr, k)
			}
			srv.ServeHTTP(w, req)
		}
	})
}

type benchDiscardWriter struct {
	hdr http.Header
}

func (w *benchDiscardWriter) Header() http.Header         { return w.hdr }
func (w *benchDiscardWriter) Write(p []byte) (int, error) { return len(p), nil }
func (w *benchDiscardWriter) WriteHeader(_ int)           {}
