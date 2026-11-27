package mvc_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/auction"
	"github.com/ericsonweah/rawgo/primitives/buchi"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/crypto"
	"github.com/ericsonweah/rawgo/primitives/erasure"
)

func TestWave16MVCComposition(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave16MVC",
		"APP_SECRET": "wave16-mvc-secret-0123456789abcdef012345678",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.DB.Close()

	bundle := app.RegisterWave16ErasureBuchiPIRAndSpotAuctionRuntime(nil, nil, nil)

	// 1. Erasure Geo-Dispersed Vault + HTTP route
	arch, err := bundle.ErasureVault.DisperseArchive(erasure.GeoVaultEncodeInput{
		ArchiveLabel: "mvc-wal-archive",
		DataShards:   4,
		ParityShards: 2,
		Payload:      []byte("rawgo-mvc-wave16-erasure-payload"),
	})
	if err != nil || arch.TotalShards != 6 {
		t.Fatalf("DisperseArchive failed: arch=%+v err=%v", arch, err)
	}
	req := httptest.NewRequest(http.MethodGet, "/_rawgo/erasure/archives", nil)
	rec := httptest.NewRecorder()
	app.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /_rawgo/erasure/archives, got %d", rec.Code)
	}
	var listed []erasure.GeoVaultArchiveSummary
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil || len(listed) != 1 {
		t.Fatalf("expected 1 archive in JSON response, got len=%d err=%v", len(listed), err)
	}

	// 2. Büchi LTL Deployment Safety Operation
	ltlOut, err := app.ExecuteOperation(ctx, "wave16.buchi.verify_cutover", map[string]any{
		"spec": buchi.ReleaseCutoverSpec{ReleaseName: "v20-canary", Preset: "safe_fenced_canary"},
	})
	if err != nil {
		t.Fatalf("wave16.buchi.verify_cutover failed: %v", err)
	}
	ltlRep := ltlOut.(buchi.DeploymentSafetyCheckReport)
	if !ltlRep.AllInvariantsHold || ltlRep.GateVerdict != "APPROVED" {
		t.Fatalf("expected APPROVED LTL verdict, got %+v", ltlRep)
	}

	// 3. Oblivious PIR Breach Screening Operation
	pirOut, err := app.ExecuteOperation(ctx, "wave16.pir.screen_secret", map[string]any{
		"tenant_id":    "org_mvc",
		"label":        "compromised-demo",
		"subject_kind": "operator_credential",
		"secret":       "password123",
		"mode":         "xor_2server_it_pir",
	})
	if err != nil {
		t.Fatalf("wave16.pir.screen_secret failed: %v", err)
	}
	pirRec := pirOut.(crypto.PIRBreachScreenReceipt)
	if !pirRec.Compromised || !pirRec.ZeroKnowledgeVerified {
		t.Fatalf("expected compromised PIR receipt, got %+v", pirRec)
	}

	// 4. Combinatorial VCG Spot Placement Operation
	spotOut, err := app.ExecuteOperation(ctx, "wave16.auction.clear_spot", map[string]any{
		"round_label": "mvc-spot-round",
	})
	if err != nil {
		t.Fatalf("wave16.auction.clear_spot failed: %v", err)
	}
	spotRep := spotOut.(auction.SpotPlacementRoundReport)
	if !spotRep.IndividuallyRational || !spotRep.IncentiveCompatible || len(spotRep.Placements) == 0 {
		t.Fatalf("expected IR+DSIC spot auction report, got %+v", spotRep)
	}
}
