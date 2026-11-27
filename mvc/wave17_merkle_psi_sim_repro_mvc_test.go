package mvc_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/merkle"
	"github.com/ericsonweah/rawgo/primitives/mpc"
	"github.com/ericsonweah/rawgo/primitives/sbom"
	"github.com/ericsonweah/rawgo/primitives/sim"
)

func TestWave17MVCComposition(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave17MVC",
		"APP_SECRET": "wave17-mvc-secret-0123456789abcdef012345678",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.DB.Close()

	bundle := app.RegisterWave17MerklePSISimAndReproRuntime(nil, nil)

	// 1. Transparency Log + Gossip Split-View Detector + HTTP route
	for i := 0; i < 3; i++ {
		if _, _, _, err := bundle.TransparencyLog.AppendRecord("mvc.release", "rel-v21", []byte("artifact-manifest")); err != nil {
			t.Fatalf("AppendRecord: %v", err)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/_rawgo/transparency/checkpoint", nil)
	rec := httptest.NewRecorder()
	app.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /_rawgo/transparency/checkpoint, got %d", rec.Code)
	}
	var sth merkle.SignedTreeHead
	if err := json.Unmarshal(rec.Body.Bytes(), &sth); err != nil || sth.TreeSize != 3 {
		t.Fatalf("expected tree_size=3 in STH, got %+v err=%v", sth, err)
	}

	gossipOut, err := app.ExecuteOperation(ctx, "wave17.merkle.audit_gossip", map[string]any{
		"inject_split_view": false,
		"min_quorum":        2,
	})
	if err != nil {
		t.Fatalf("wave17.merkle.audit_gossip: %v", err)
	}
	gossipRep := gossipOut.(merkle.GossipSplitViewAuditReport)
	if gossipRep.Verdict != "CONSISTENT_QUORUM" || !gossipRep.QuorumSatisfied {
		t.Fatalf("expected CONSISTENT_QUORUM, got %+v", gossipRep)
	}

	// 2. Confidential Multi-Party PSI + SPDZ Cohort SQL Operation
	psiOut, err := app.ExecuteOperation(ctx, "wave17.mpc.cohort_sql", map[string]any{
		"query": mpc.ConfidentialCohortQuery{
			TenantCohortLabel:  "mvc_orgs",
			PartnerCohortLabel: "mvc_marketplace",
			MinKAnonymity:      3,
			TenantRecords: []mpc.CohortMemberRecord{
				{MemberID: "u1@example.com", MetricMinor: 5000, Converted: true},
				{MemberID: "u2@example.com", MetricMinor: 7000, Converted: true},
				{MemberID: "u3@example.com", MetricMinor: 9000, Converted: true},
			},
			PartnerRecords: []mpc.CohortMemberRecord{
				{MemberID: "u1@example.com", MetricMinor: 1000, Converted: true},
				{MemberID: "u2@example.com", MetricMinor: 2000, Converted: true},
				{MemberID: "u3@example.com", MetricMinor: 3000, Converted: false},
			},
		},
	})
	if err != nil {
		t.Fatalf("wave17.mpc.cohort_sql: %v", err)
	}
	psiRep := psiOut.(*mpc.ConfidentialCohortSQLReport)
	if psiRep.IntersectionCardinality != 3 || psiRep.ConfidentialTenantSumMinor != 21000 || !psiRep.SPDZMACVerified {
		t.Fatalf("unexpected PSI SQL report: %+v", psiRep)
	}

	// 3. Deterministic Cutover Digital Twin Operation
	twinOut, err := app.ExecuteOperation(ctx, "wave17.sim.cutover_twin", map[string]any{
		"scenario": sim.CutoverTwinScenario{
			ScenarioLabel:         "mvc-canary-twin",
			TargetRPS:             150,
			BaseServiceLatencyMS:  15,
			WorkerReplicas:        3,
			PerReplicaConcurrency: 4,
			DurationSec:           6,
			Seed:                  777,
		},
	})
	if err != nil {
		t.Fatalf("wave17.sim.cutover_twin: %v", err)
	}
	twinRep := twinOut.(*sim.CutoverTwinReport)
	if !twinRep.GatePassed || twinRep.Verdict != "SAFE_TO_ROLLOUT" {
		t.Fatalf("expected SAFE_TO_ROLLOUT, got %+v", twinRep)
	}

	// 4. Supply-Chain Reproducible Binary Verifier Operation
	stageDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(stageDir, "manifest.json"), []byte(`{"ok":true}`), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	reproOut, err := app.ExecuteOperation(ctx, "wave17.sbom.verify_repro", map[string]any{
		"options": sbom.CanonicalTarOptions{
			ArtifactLabel: "mvc-stage-v21",
			HostID:        "srv_mvc_01",
			SourcePath:    stageDir,
		},
	})
	if err != nil {
		t.Fatalf("wave17.sbom.verify_repro: %v", err)
	}
	reproRep := reproOut.(*sbom.ReproducibilityVerificationReport)
	if !reproRep.BitForBitIdentical || !reproRep.GateAllowed {
		t.Fatalf("expected bit-for-bit reproducible receipt, got %+v", reproRep)
	}
}
