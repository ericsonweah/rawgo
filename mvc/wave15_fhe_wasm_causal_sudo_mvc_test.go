package mvc_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/causal"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/fhe"
	"github.com/ericsonweah/rawgo/primitives/wasm"
)

func TestWave15MVCComposition(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave15MVC",
		"APP_SECRET": "wave15-mvc-secret-0123456789abcdef012345678",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.DB.Close()

	b := app.RegisterWave15FHEWasmCausalAndSudoQuorumRuntime(nil, nil, nil)

	// 1. Homomorphic Blind Billing Metering via MVC HTTP route
	pk, _, err := b.BlindBilling.EnsureTenantKey("org_mvc", 512, nil, false)
	if err != nil {
		t.Fatalf("EnsureTenantKey: %v", err)
	}
	env1, _ := fhe.EncryptHostUsageSample(pk, "org_mvc", fhe.BlindHostUsagePlaintext{
		HostID:          "srv_mvc_1",
		EpochID:         "ep1",
		ComputeMinutes:  150,
		EgressGB:        12,
		TenThousandReqs: 40,
	})
	if _, err := b.BlindBilling.SubmitEncryptedEnvelope(env1); err != nil {
		t.Fatalf("SubmitEncryptedEnvelope: %v", err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/_rawgo/fhe/aggregate?tenant_id=org_mvc", nil)
	app.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"envelopes_aggregated":1`) {
		t.Fatalf("unexpected /_rawgo/fhe/aggregate response: %d %s", rec.Code, rec.Body.String())
	}
	unsealed, _, err := b.BlindBilling.UnsealAggregateSettlement("org_mvc")
	if err != nil || !unsealed.HomomorphicVerified || unsealed.TotalComputeMinutes != 150 {
		t.Fatalf("unexpected UnsealAggregateSettlement: err=%v %+v", err, unsealed)
	}

	// 2. Wasm Component Capability Host via MVC operation
	if _, err := b.ComponentHost.DeploySandbox(wasm.WitCapabilitySpec{
		SandboxID:            "sbx_mvc",
		Preset:               "wit_header_guard",
		AllowedCapabilities:  []string{wasm.CapWitHTTPHeadersRW},
		DeterministicRestore: true,
	}); err != nil {
		t.Fatalf("DeploySandbox: %v", err)
	}
	wRes, err := app.ExecuteOperation(ctx, "wave15.wasm.invoke", map[string]any{
		"sandbox_id": "sbx_mvc",
		"input":      wasm.ComponentInvocationInput{RequestPath: "/mvc", HeaderToken: "ok"},
	})
	if err != nil {
		t.Fatalf("wave15.wasm.invoke: %v", err)
	}
	if rc := wRes.(wasm.ComponentInvocationReceipt); rc.Verdict != "allowed" || !rc.SnapshotRestored {
		t.Fatalf("expected allowed + snapshot_restored receipt, got %+v", rc)
	}

	// 3. Causal RCA & Multi-Window SLO Burn via MVC operation
	cRes, err := app.ExecuteOperation(ctx, "wave15.causal.correlate", map[string]any{
		"policy": causal.SLOBurnPolicy{ServiceName: "mvc-api", TargetAvailability: 99.9},
		"observation": causal.SLOBurnWindowObservation{
			FastTotalRequests: 5000,
			FastErrorRequests: 120,
			SlowTotalRequests: 20000,
			SlowErrorRequests: 220,
			WindowTotalReqs:   50000,
			WindowErrorReqs:   25,
			ObservedP95MS:     290,
		},
		"events": []causal.IncidentChangeEvent{
			{
				EventID:             "ev_deploy",
				NodeID:              "deploy:mvc-api",
				Kind:                "deploy_release",
				Title:               "Release rel_mvc_88",
				TargetEdges:         []string{"symptom"},
				OccurredMinutesAgo:  4,
				PreChangeErrorRate:  0.001,
				PostChangeErrorRate: 0.024,
			},
		},
	})
	if err != nil {
		t.Fatalf("wave15.causal.correlate: %v", err)
	}
	if rep := cRes.(causal.IncidentCausalReport); rep.TopRootCauseID != "ev_deploy" || rep.SLOBurn.Severity != "page_critical" {
		t.Fatalf("unexpected causal report: %+v", rep)
	}

	// 4. FIDO2 Constrained Sudo Reauth + Dual-Control Quorum
	aAuth, _, _ := b.SudoQuorum.ProvisionHardwareSecurityKey("u1", "a@mvc.test", "A Key")
	bAuth, _, _ := b.SudoQuorum.ProvisionHardwareSecurityKey("u2", "b@mvc.test", "B Key")
	o1, _ := b.SudoQuorum.BeginSudoReauth("u1", "org_mvc", "prod.delete")
	r1, _ := json.Marshal(o1)
	as1, _ := aAuth.GetAssertion(r1, "http://localhost:8080")
	tk1, err := b.SudoQuorum.VerifySudoReauth(o1.CeremonyID, "u1", "http://localhost:8080", as1)
	if err != nil {
		t.Fatalf("VerifySudoReauth u1: %v", err)
	}
	cer, _ := b.SudoQuorum.CreateDualControlRequest("org_mvc", "prod.delete", "env:prod", "cleanup", "u1", "a@mvc.test", 2, &tk1)
	o2, _ := b.SudoQuorum.BeginSudoReauth("u2", "org_mvc", "prod.delete")
	r2, _ := json.Marshal(o2)
	as2, _ := bAuth.GetAssertion(r2, "http://localhost:8080")
	tk2, _ := b.SudoQuorum.VerifySudoReauth(o2.CeremonyID, "u2", "http://localhost:8080", as2)
	sealed, err := b.SudoQuorum.ApproveDualControlRequest(cer.RequestID, "u2", "b@mvc.test", tk2)
	if err != nil || sealed.Status != "quorum_sealed" {
		t.Fatalf("expected quorum_sealed, err=%v %+v", err, sealed)
	}
}
