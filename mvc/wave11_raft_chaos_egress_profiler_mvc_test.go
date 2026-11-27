package mvc_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/observe"
	"github.com/ericsonweah/rawgo/primitives/raft"
	"github.com/ericsonweah/rawgo/primitives/resilience"
	"github.com/ericsonweah/rawgo/primitives/security"
)

func TestWave11ConsensusChaosEgressAndProfilerRuntimeComposition(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave11MVC",
		"APP_SECRET": "wave11-mvc-secret-0123456789abcdef012345678",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.DB.Close()

	quorum, err := raft.OpenControlPlaneQuorumCoordinator("mvc-ha", t.TempDir(), []string{"n1", "n2", "n3"}, nil)
	if err != nil {
		t.Fatalf("OpenControlPlaneQuorumCoordinator: %v", err)
	}
	defer quorum.Close()

	bundle := app.RegisterWave11ConsensusChaosEgressAndProfilerRuntime(quorum, nil, nil)
	app.Router.Get("/ping", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	// 1. Verify Raft Quorum summary operation
	rawSum, err := app.ExecuteOperation(ctx, "wave11.raft.summary", nil)
	if err != nil {
		t.Fatalf("wave11.raft.summary: %v", err)
	}
	if sum := rawSum.(raft.QuorumClusterSummary); !sum.QuorumHealthy || sum.LeaderID == "" {
		t.Fatalf("expected healthy Raft quorum via MVC operation, got %+v", sum)
	}

	// 2. Verify Chaos GameDay middleware via MVC router
	bundle.Chaos.StartGameDay(resilience.HostChaosGameDayPolicy{
		Host:              "mvc11.rawgo.test",
		GameDayID:         "gd_mvc",
		Enabled:           true,
		Seed:              7,
		FaultType:         resilience.FaultHTTPStatus,
		Probability:       1.0,
		HTTPStatus:        http.StatusServiceUnavailable,
		DurationSeconds:   60,
		MaxInjectedFaults: 1,
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://mvc11.rawgo.test/ping", nil)
	app.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("X-RawGo-Chaos-GameDay") != "gd_mvc" {
		t.Fatalf("expected 503 chaos fault on MVC route, got code=%d hdr=%q", rec.Code, rec.Header().Get("X-RawGo-Chaos-GameDay"))
	}

	// 3. Verify Zero-Trust Egress guard route
	if _, err := bundle.Egress.SetPolicy(security.HostEgressFirewallPolicy{
		ScopeID:              "env_mvc",
		Enabled:              true,
		Mode:                 "enforce",
		AllowedDomains:       []string{"api.firstprinciple.dev"},
		BlockPrivateMetadata: true,
	}); err != nil {
		t.Fatalf("Egress.SetPolicy: %v", err)
	}
	egRec := httptest.NewRecorder()
	egReq := httptest.NewRequest(http.MethodGet, "http://mvc11.rawgo.test/_rawgo/egress/check?scope=env_mvc&target=http://169.254.169.254/latest/meta-data", nil)
	app.Router.ServeHTTP(egRec, egReq)
	if egRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 metadata egress block on /_rawgo/egress/check, got %d", egRec.Code)
	}

	// 4. Verify Live Flamegraph Profiler operation
	rawProf, err := app.ExecuteOperation(ctx, "wave11.profile.capture", map[string]any{"focus": "goroutine"})
	if err != nil {
		t.Fatalf("wave11.profile.capture: %v", err)
	}
	if snap := rawProf.(observe.LiveRuntimeProfileSnapshot); len(snap.Frames) == 0 || snap.NumGoroutine < 1 {
		t.Fatalf("expected populated flamegraph snapshot from MVC operation, got %+v", snap)
	}
}
