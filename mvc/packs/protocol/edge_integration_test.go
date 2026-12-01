package protocol_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	obspack "github.com/ericsonweah/rawgo/mvc/packs/observability"
	protocolpack "github.com/ericsonweah/rawgo/mvc/packs/protocol"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/proxy"
	"github.com/ericsonweah/rawgo/primitives/waf"
)

func TestEdgeStackCostAdmittedWAFAndSingleflightMicrocacheOnCore(t *testing.T) {
	ctx := context.Background()
	cfg := config.New()
	cfg.Set("APP_NAME", "EdgeStackApp")
	cfg.Set("APP_SECRET", "edge-stack-secret-key-0123456789abcdef")
	cfg.Set("DATA_DIR", t.TempDir())

	pp := protocolpack.New(protocolpack.Options{
		MicrocachePolicies: map[string]proxy.EdgeCachePolicy{
			"edge.acme.test": {
				Enabled:      true,
				FreshTTLSec:  30,
				PathPrefixes: []string{"/public/"},
			},
		},
	})
	obp := obspack.New(obspack.Options{
		HostWAFPolicies: []waf.HostWAFPolicy{
			{
				Host:                   "edge.acme.test",
				Enabled:                true,
				Mode:                   "enforce",
				ParanoiaScoreThreshold: 40,
				BlockCloudMetadataSSRF: true,
				CostCapacityPerIP:      10,
				CostRefillPerSec:       0.1,
				CostRules: []waf.EndpointCostRule{
					{Method: http.MethodPost, PathPrefix: "/heavy-report", BaseCost: 6},
				},
			},
		},
	})

	app, err := core.New(core.Options{
		Config:     cfg,
		Extensions: []core.Extension{pp, obp},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	var originCalls atomic.Int32
	gate := make(chan struct{})
	app.Router.Handle(http.MethodGet, "/public/catalog", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		originCalls.Add(1)
		<-gate
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"items":["raft","quic","waf"]}`))
	}))
	app.Router.Handle(http.MethodPost, "/heavy-report", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("computed"))
	}))
	app.DelegateCSRFForPrefix("/public/")
	app.DelegateCSRFForPrefix("/heavy-report")

	// Compose Observability HostWAF (outer) -> Protocol EdgeMicrocache (inner) -> core.App!
	stack := obp.Middleware(pp.EdgeMiddleware(app.Handler()))

	// 1. SQLi blocked at edge before touching Microcache or App!
	sqliReq := httptest.NewRequest(http.MethodGet, "http://edge.acme.test/public/catalog?q=1+UNION+SELECT+password+FROM+users", nil)
	sqliReq.RemoteAddr = "198.51.100.11:40000"
	sqliRec := httptest.NewRecorder()
	stack.ServeHTTP(sqliRec, sqliReq)
	if sqliRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden on SQLi at edge, got %d", sqliRec.Code)
	}

	// 2. Singleflight stampede coalescing across 20 concurrent cold GET /public/catalog requests from distinct clients!
	const callers = 20
	var wg sync.WaitGroup
	wg.Add(callers)
	for i := range callers {
		go func(idx int) {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodGet, "http://edge.acme.test/public/catalog", nil)
			req.RemoteAddr = fmt.Sprintf("203.0.113.%d:50000", 20+idx)
			rec := httptest.NewRecorder()
			stack.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Errorf("caller %d status=%d", idx, rec.Code)
			}
		}(i)
	}
	deadline := time.Now().Add(time.Second)
	for originCalls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(10 * time.Millisecond)
	close(gate)
	wg.Wait()

	if got := originCalls.Load(); got != 1 {
		t.Fatalf("expected singleflight microcache to execute origin handler 1 time, got %d", got)
	}

	// 3. Cost-weighted admission on POST /heavy-report (cost=6, budget=10): 1st passes 200, 2nd rejected 429!
	r1 := httptest.NewRequest(http.MethodPost, "http://edge.acme.test/heavy-report", strings.NewReader(`{}`))
	r1.RemoteAddr = "192.0.2.99:41000"
	w1 := httptest.NewRecorder()
	stack.ServeHTTP(w1, r1)
	if w1.Code != http.StatusOK {
		t.Fatalf("expected 1st heavy-report to pass 200, got %d (%s)", w1.Code, w1.Body.String())
	}

	r2 := httptest.NewRequest(http.MethodPost, "http://edge.acme.test/heavy-report", strings.NewReader(`{}`))
	r2.RemoteAddr = "192.0.2.99:41001"
	w2 := httptest.NewRecorder()
	stack.ServeHTTP(w2, r2)
	if w2.Code != http.StatusTooManyRequests || w2.Header().Get("Retry-After") == "" {
		t.Fatalf("expected 2nd heavy-report to hit 429 cost admission, got %d", w2.Code)
	}
}
