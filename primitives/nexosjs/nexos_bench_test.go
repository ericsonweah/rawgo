package nexosjs

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
)

func BenchmarkSafeDataAndStateEnvelope(b *testing.B) {
	limits := DefaultRenderLimits()
	gen := RecoveryGeneration{
		BuildID:   strings.Repeat("1", 64),
		RuntimeID: strings.Repeat("2", 64),
		Epoch:     "r1-49",
	}
	env := StateEnvelope{
		BuildID:    gen.BuildID,
		RouteID:    "counter",
		Pathname:   "/counter",
		Mode:       RenderModeServer,
		Params:     map[string]string{"id": "42"},
		LoaderData: map[string]any{"count": 9, "items": []any{"a", "b", "c"}},
		Head:       HeadSpec{Title: "Benchmark Counter"},
		Islands: []IslandSpec{
			{
				ID:         "counter-island",
				Module:     "/__nexos/build/islands/counter.mjs",
				ExportName: "mount",
				Selector:   `[data-nexos-island="counter-island"]`,
				Policy:     HydrationImmediate,
				Props:      map[string]any{"step": 1},
				Assets:     []string{},
			},
		},
		Generation: &gen,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := BuildStateEnvelope(env, limits); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkServerRenderAndRecoveryAdmit(b *testing.B) {
	compiler := NewApplicationCompiler(CompilerOptions{
		Name: "bench-app",
		Routes: []RouteSpec{
			{
				ID:         "counter",
				Path:       "/counter",
				RenderMode: RenderModeServer,
				Islands: []IslandSpec{
					{ID: "counter-island", Policy: HydrationImmediate},
				},
			},
		},
	})
	plan, err := compiler.Compile()
	if err != nil {
		b.Fatal(err)
	}
	srv, err := NewServer(ServerOptions{Manifest: &plan.Manifest})
	if err != nil {
		b.Fatal(err)
	}
	srv.BindRoute("counter", RouteRuntimeBinding{
		Load: func(ctx *LoaderContext) (map[string]any, error) {
			return map[string]any{"count": 9}, nil
		},
		RenderPage: func(ctx *RenderContext) (string, error) {
			return `<div data-nexos-island="counter-island">Count: 9</div>`, nil
		},
	})

	gen := srv.Recovery().Current()
	req := httptest.NewRequest("GET", "/counter", nil)
	req.Header.Set("Accept", "application/vnd.nexos.page+json")
	req.Header.Set(HeaderNexosBuild, gen.BuildID)
	req.Header.Set(HeaderNexosRuntime, gen.RuntimeID)
	req.Header.Set(HeaderNexosEpoch, gen.Epoch)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		if w.Code != 200 {
			b.Fatalf("expected 200, got %d", w.Code)
		}
	}
}

func BenchmarkActionExecution(b *testing.B) {
	recovery, _ := NewClientRecoveryBoundary(RecoveryGeneration{
		BuildID: strings.Repeat("a", 64),
		Epoch:   "r1-49",
	})
	exec := NewActionExecutor(ActionExecutorOptions{
		Recovery: recovery,
		Limits:   DefaultRenderLimits(),
	})
	contract := CompiledActionContract{
		ID:         "action.bench.inc",
		RouteID:    "counter",
		ActionName: "inc",
		Path:       "/__nexos/mutations/actions/counter/inc",
		Method:     "POST",
		Mutates:    true,
		Protocol:   "httpMutation",
		Policy: ActionPolicy{
			Name:             "inc",
			Guard:            "public",
			Ability:          "public",
			Schema:           map[string]any{"required": []string{"delta"}},
			ResponseSchema:   map[string]any{"required": []string{"count"}},
			TimeoutMs:        1000,
			MaxResponseBytes: 16384,
			Concurrency:      ConcurrencyLimits{Max: 32, MaxQueued: 64},
		},
	}
	gen := recovery.Current()
	csrf := exec.BootstrapCSRF("anonymous", contract.ID, gen)
	req := ActionExecuteRequest{
		Body:           map[string]any{"delta": 1},
		CSRFToken:      csrf,
		IdempotencyKey: "bench-idem-key-01",
		ExpectedGen:    &gen,
	}
	handler := func(ctx *ActionInvocationContext) (map[string]any, error) {
		return map[string]any{"count": 10}, nil
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := exec.Execute(context.Background(), contract, handler, req); err != nil {
			b.Fatal(err)
		}
	}
}
