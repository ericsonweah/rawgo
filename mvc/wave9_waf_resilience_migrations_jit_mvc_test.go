package mvc_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/iam"
	"github.com/ericsonweah/rawgo/primitives/resilience"
	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	"github.com/ericsonweah/rawgo/primitives/waf"
)

func TestWave9DefenseAndGovernanceRuntimeComposition(t *testing.T) {
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave9MVC",
		"APP_SECRET": "wave9-mvc-secret-0123456789abcdef0123456789",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.DB.Close()

	wafReg := waf.NewHostWAFRegistry()
	wafReg.SetPolicy(waf.HostWAFPolicy{
		Host:                   "mvc.rawgo.test",
		Enabled:                true,
		Mode:                   "enforce",
		ParanoiaScoreThreshold: 40,
		BlockCloudMetadataSSRF: true,
	})
	resReg := resilience.NewHostResilienceRegistry()
	if err := resReg.SetPolicy(resilience.HostResiliencePolicy{
		Host:                "mvc.rawgo.test",
		Enabled:             true,
		MaxInFlight:         8,
		ConsecutiveFailures: 3,
		OpenCooldownMS:      5000,
	}); err != nil {
		t.Fatalf("resReg.SetPolicy: %v", err)
	}

	app.RegisterWave9DefenseAndGovernanceRuntime(wafReg, resReg)

	stack := wafReg.Middleware(resReg.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))

	okReq := httptest.NewRequest(http.MethodGet, "http://mvc.rawgo.test/health", nil)
	okRec := httptest.NewRecorder()
	stack.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on clean request, got %d", okRec.Code)
	}

	badReq := httptest.NewRequest(http.MethodGet, "http://mvc.rawgo.test/fetch?url=http://169.254.169.254/latest/meta-data", nil)
	badRec := httptest.NewRecorder()
	stack.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on SSRF request, got %d", badRec.Code)
	}

	ctx := context.Background()
	wmRaw, err := app.ExecuteOperation(ctx, "edge_waf.metrics", map[string]any{"host": "mvc.rawgo.test"})
	if err != nil {
		t.Fatalf("edge_waf.metrics: %v", err)
	}
	if wm := wmRaw.(waf.HostWAFMetrics); wm.BlockedRequests != 1 || wm.AllowedRequests != 1 {
		t.Fatalf("unexpected WAF metrics via MVC: %+v", wm)
	}

	rmRaw, err := app.ExecuteOperation(ctx, "edge_resilience.metrics", map[string]any{"host": "mvc.rawgo.test"})
	if err != nil {
		t.Fatalf("edge_resilience.metrics: %v", err)
	}
	if rm := rmRaw.(resilience.HostResilienceMetrics); rm.TotalAdmitted != 1 || rm.BreakerState != "closed" {
		t.Fatalf("unexpected resilience metrics via MVC: %+v", rm)
	}

	gateRaw, err := app.ExecuteOperation(ctx, "schema_migration.evaluate_gate", map[string]any{
		"specs": []rawsql.SchemaMigrationSpec{
			{Version: "0001", Name: "init", UpSQL: "CREATE TABLE items (id TEXT PRIMARY KEY);"},
		},
	})
	if err != nil {
		t.Fatalf("schema_migration.evaluate_gate: %v", err)
	}
	if rep := gateRaw.(rawsql.MigrationGateReport); !rep.Ready || len(rep.PendingVersions) != 1 {
		t.Fatalf("unexpected migration gate report: %+v", rep)
	}

	now := time.Date(2026, 11, 19, 17, 15, 0, 0, time.UTC)
	jitRaw, err := app.ExecuteOperation(ctx, "iam_jit.issue_and_verify", map[string]any{
		"spec": iam.JITGrantSpec{
			GrantID:             "jit-mvc-1",
			OrgID:               "org-mvc",
			SubjectUserID:       "usr-1",
			ElevatedRole:        "admin",
			TicketRef:           "OPS-10",
			Justification:       "Verify MVC JIT capability lease signing",
			TTL:                 20 * time.Minute,
			RequirePeerApproval: true,
		},
		"secret":   []byte("mvc-jit-secret-key-0123456789abcd"),
		"approver": "usr-2",
		"now":      now,
	})
	if err != nil {
		t.Fatalf("iam_jit.issue_and_verify: %v", err)
	}
	if lease := jitRaw.(iam.JITSignedLease); lease.Status != "active" || lease.Token == "" {
		t.Fatalf("unexpected JIT lease via MVC: %+v", lease)
	}
}
