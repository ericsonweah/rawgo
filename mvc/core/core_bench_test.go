package core_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/security"
)

type benchDeployInput struct {
	Name string
	Env  string
}

type benchDiscardResponseWriter struct {
	hdr    http.Header
	status int
	bytes  int
}

func (w *benchDiscardResponseWriter) Header() http.Header {
	return w.hdr
}

func (w *benchDiscardResponseWriter) WriteHeader(code int) {
	w.status = code
}

func (w *benchDiscardResponseWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	w.bytes += len(b)
	return len(b), nil
}

func (w *benchDiscardResponseWriter) reset() {
	clear(w.hdr)
	w.status = 0
	w.bytes = 0
}

func newBenchCoreApp(b *testing.B) *core.App {
	b.Helper()
	cfg := config.New()
	cfg.Set("APP_NAME", "BenchCoreApp")
	cfg.Set("APP_SECRET", "benchmark-core-secret-key-2026-32b")
	cfg.Set("DATA_DIR", b.TempDir())

	viewsFS := fstest.MapFS{
		"pages/status.blade.html": &fstest.MapFile{
			Data: []byte(`@extends('layouts/theme')
@section('content')
<article data-app="{{ $Title }}">ok</article>
@endsection`),
		},
	}

	app, err := core.New(core.Options{
		Config:  cfg,
		ViewsFS: viewsFS,
	})
	if err != nil {
		b.Fatalf("core.New: %v", err)
	}
	b.Cleanup(func() {
		_ = app.Shutdown(context.Background())
	})
	app.Events.SetHistoryLimit(0)
	return app
}

// ============================================================================
// Tier A: Single-Core Serial Cost (ns/op, B/op, allocs/op)
// ============================================================================

// BenchmarkTierA_Serial_DirectTypedOp measures a zero-boxing typed validation +
// unmatched event counter check directly on standalone primitives without core.App.
func BenchmarkTierA_Serial_DirectTypedOp(b *testing.B) {
	bus := event.NewBus(false)
	bus.SetHistoryLimit(0)
	ctx := context.Background()
	in := benchDeployInput{Name: "deploy-api", Env: "production"}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if in.Name == "" || in.Env == "" {
			b.Fatal("invalid input")
		}
		_ = bus.RecordUnmatchedFast(ctx)
	}
}

// BenchmarkTierA_Serial_CoreTypedOperation measures invoking the exact same typed
// domain operation through core.ExecuteTypedOperation (0 B/op, 0 allocs/op).
func BenchmarkTierA_Serial_CoreTypedOperation(b *testing.B) {
	app := newBenchCoreApp(b)
	core.RegisterTypedOperation(app, "deploy.validate", func(_ context.Context, _ *core.App, in benchDeployInput) (string, error) {
		if in.Name == "" || in.Env == "" {
			return "", nil
		}
		return in.Name, nil
	})

	ctx := context.Background()
	in := benchDeployInput{Name: "deploy-api", Env: "production"}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, err := core.ExecuteTypedOperation[benchDeployInput, string](ctx, app, "deploy.validate", in)
		if err != nil || out != "deploy-api" {
			b.Fatalf("out=%q err=%v", out, err)
		}
	}
}

// BenchmarkTierA_Serial_CoreOperation measures untyped map[string]any operation dispatch
// through core.App.ExecuteOperation.
func BenchmarkTierA_Serial_CoreOperation(b *testing.B) {
	app := newBenchCoreApp(b)
	app.RegisterOperation("deploy.validate", func(_ context.Context, _ *core.App, input map[string]any) (any, error) {
		name, _ := input["name"].(string)
		env, _ := input["env"].(string)
		if name == "" || env == "" {
			return "", nil
		}
		return name, nil
	})

	ctx := context.Background()
	in := map[string]any{"name": "deploy-api", "env": "production"}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := app.ExecuteOperation(ctx, "deploy.validate", in)
		if err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkTierA_Serial_CoreHTTPAPI_PrebuiltReq isolates mvc/core's full HTTP middleware +
// router + Bearer token auth + CSRF bypass + typed operation execution cost without
// httptest.NewRequest / httptest.NewRecorder per-iteration harness allocations.
func BenchmarkTierA_Serial_CoreHTTPAPI_PrebuiltReq(b *testing.B) {
	app := newBenchCoreApp(b)
	core.RegisterTypedOperation(app, "deploy.validate", func(_ context.Context, _ *core.App, in benchDeployInput) (string, error) {
		return in.Name, nil
	})
	app.Router.Handle(http.MethodPost, "/api/deploy", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = core.ExecuteTypedOperation[benchDeployInput, string](r.Context(), app, "deploy.validate", benchDeployInput{
			Name: "deploy-api",
			Env:  "production",
		})
		w.WriteHeader(http.StatusOK)
	}))

	tok, err := app.TokenSigner.Sign("bench-user", 3600*1e9, nil)
	if err != nil {
		b.Fatalf("TokenSigner.Sign: %v", err)
	}
	baseReq := httptest.NewRequest(http.MethodPost, "/api/deploy", nil)
	baseReq.Header.Set("Authorization", "Bearer "+tok)
	bodyBytes := []byte(`{}`)
	var bodyReader bytes.Reader
	rw := &benchDiscardResponseWriter{hdr: make(http.Header, 8)}
	handler := app.Handler()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		bodyReader.Reset(bodyBytes)
		req := *baseReq
		req.Body = io.NopCloser(&bodyReader)
		rw.reset()
		handler.ServeHTTP(rw, &req)
		if rw.status != http.StatusOK {
			b.Fatalf("status=%d", rw.status)
		}
	}
}

// BenchmarkTierA_Serial_CoreHTTPAPI_Httptest measures the same mvc/core HTTP API path
// including fresh httptest.NewRequest + httptest.NewRecorder allocations per iteration
// for direct comparison with BenchmarkMVCHTTPEndToEnd.
func BenchmarkTierA_Serial_CoreHTTPAPI_Httptest(b *testing.B) {
	app := newBenchCoreApp(b)
	core.RegisterTypedOperation(app, "deploy.validate", func(_ context.Context, _ *core.App, in benchDeployInput) (string, error) {
		return in.Name, nil
	})
	app.Router.Handle(http.MethodPost, "/api/deploy", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = core.ExecuteTypedOperation[benchDeployInput, string](r.Context(), app, "deploy.validate", benchDeployInput{
			Name: "deploy-api",
			Env:  "production",
		})
		w.WriteHeader(http.StatusOK)
	}))

	tok, _ := app.TokenSigner.Sign("bench-user", 3600*1e9, nil)
	authHdr := "Bearer " + tok
	handler := app.Handler()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/deploy", strings.NewReader(`{}`))
		req.Header.Set("Authorization", authHdr)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("status=%d", rec.Code)
		}
	}
}

// BenchmarkTierA_Serial_CoreViewRender verifies full HTML Blade theme rendering through
// ThemeCoordinator's lazy RenderOptionsResolver.
func BenchmarkTierA_Serial_CoreViewRender(b *testing.B) {
	app := newBenchCoreApp(b)
	app.Router.Handle(http.MethodGet, "/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pd := app.PageData(r, "Core Status", nil)
		if err := app.Views.Render(w, r, http.StatusOK, "pages/status", pd); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	}))

	baseReq := httptest.NewRequest(http.MethodGet, "/status", nil)
	rw := &benchDiscardResponseWriter{hdr: make(http.Header, 8)}
	handler := app.Handler()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := *baseReq
		rw.reset()
		handler.ServeHTTP(rw, &req)
		if rw.status != http.StatusOK || rw.bytes == 0 {
			b.Fatalf("status=%d bytes=%d", rw.status, rw.bytes)
		}
	}
}

// ============================================================================
// Tier B: Multi-Core In-Process Parallel Throughput (b.RunParallel, non-race)
// ============================================================================

func BenchmarkTierB_Parallel_CoreTypedOperation(b *testing.B) {
	app := newBenchCoreApp(b)
	core.RegisterTypedOperation(app, "deploy.validate", func(_ context.Context, _ *core.App, in benchDeployInput) (string, error) {
		return in.Name, nil
	})
	ctx := context.Background()
	in := benchDeployInput{Name: "deploy-api", Env: "production"}

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			out, err := core.ExecuteTypedOperation[benchDeployInput, string](ctx, app, "deploy.validate", in)
			if err != nil || out != "deploy-api" {
				b.Fatalf("out=%q err=%v", out, err)
			}
		}
	})
}

func BenchmarkTierB_Parallel_CoreHTTPAPI(b *testing.B) {
	app := newBenchCoreApp(b)
	core.RegisterTypedOperation(app, "deploy.validate", func(_ context.Context, _ *core.App, in benchDeployInput) (string, error) {
		return in.Name, nil
	})
	app.Router.Handle(http.MethodPost, "/api/deploy", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = core.ExecuteTypedOperation[benchDeployInput, string](r.Context(), app, "deploy.validate", benchDeployInput{
			Name: "deploy-api",
			Env:  "production",
		})
		w.WriteHeader(http.StatusOK)
	}))

	tok, _ := app.TokenSigner.Sign("bench-user", 3600*1e9, nil)
	baseReq := httptest.NewRequest(http.MethodPost, "/api/deploy", nil)
	baseReq.Header.Set("Authorization", "Bearer "+tok)
	handler := app.Handler()

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		rw := &benchDiscardResponseWriter{hdr: make(http.Header, 8)}
		for pb.Next() {
			req := *baseReq
			rw.reset()
			handler.ServeHTTP(rw, &req)
			if rw.status != http.StatusOK {
				b.Fatalf("status=%d", rw.status)
			}
		}
	})
}

func BenchmarkTierB_Parallel_RouterBaselineHTTP(b *testing.B) {
	signer, err := security.NewTokenSigner([]byte("benchmark-core-secret-key-2026-32b"))
	if err != nil {
		b.Fatalf("NewTokenSigner: %v", err)
	}
	rt := router.New(router.Options{})
	rt.Handle(http.MethodPost, "/api/deploy", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "Bearer ") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if _, err := signer.Verify(strings.TrimPrefix(auth, "Bearer ")); err != nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))

	tok, _ := signer.Sign("bench-user", 3600*1e9, nil)
	baseReq := httptest.NewRequest(http.MethodPost, "/api/deploy", nil)
	baseReq.Header.Set("Authorization", "Bearer "+tok)

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		rw := &benchDiscardResponseWriter{hdr: make(http.Header, 8)}
		for pb.Next() {
			req := *baseReq
			rw.reset()
			rt.ServeHTTP(rw, &req)
			if rw.status != http.StatusOK {
				b.Fatalf("status=%d", rw.status)
			}
		}
	})
}
