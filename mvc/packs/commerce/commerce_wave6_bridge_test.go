package commerce_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	commercepack "github.com/ericsonweah/rawgo/mvc/packs/commerce"
	"github.com/ericsonweah/rawgo/primitives/config"
)

func TestEvaluateFRTBPillar1FROSTSPDZAndBFVRisk(t *testing.T) {
	ctx := context.Background()

	pack := commercepack.New()
	if got := len(pack.Primitives()); got != 83 {
		t.Fatalf("len(commerce.Primitives()) = %d, want 83", got)
	}

	rep, err := commercepack.EvaluateFRTBPillar1FROSTSPDZAndBFVRisk(ctx)
	if err != nil {
		t.Fatalf("EvaluateFRTBPillar1FROSTSPDZAndBFVRisk: %v", err)
	}
	if !rep.AllCertified ||
		rep.Pillar1 == nil ||
		rep.Pillar1.TotalPillar1CapitalMinor <= 0 ||
		rep.Pillar1.SBMCapitalMinor <= 0 ||
		rep.Pillar1.DRCCapitalMinor <= 0 ||
		rep.Pillar1.RRAOCapitalMinor != 340_000 ||
		rep.IntradayLadder == nil ||
		rep.IntradayLadder.MaxIntradayLiquidityUsageMinor != 40_000_000 ||
		!rep.FROSTInitialSignatureVerified ||
		!rep.FROSTRefreshPreservedGroupKey ||
		!rep.FROSTPostRefreshVerified ||
		rep.SPDZNetExposure.MACTranscript == nil ||
		!rep.SPDZNetExposure.MACTranscript.TotalSigma.IsZero() ||
		len(rep.ECDHPSIIntersection) != 2 ||
		!rep.BFVInnerProductExactMatch ||
		!rep.IPAAccumulatedVerified {
		t.Fatalf("unexpected Wave 6 Commerce report: %+v", rep)
	}

	cfg := config.New()
	cfg.Set("APP_SECRET", "commerce-pack-wave6-secret-0123456789")
	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    t.TempDir(),
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequest(http.MethodPost, "/api/quant/pillar1-frost-fhe", nil)
	requesttest.AddCSRF(t, app.CSRF, httpReq)
	app.Handler().ServeHTTP(rec, httpReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/quant/pillar1-frost-fhe status=%d body=%s", rec.Code, rec.Body.String())
	}
	var httpRep commercepack.FRTBPillar1FROSTSPDZBFVRiskReport
	if err := json.Unmarshal(rec.Body.Bytes(), &httpRep); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !httpRep.AllCertified {
		t.Fatalf("expected AllCertified=true over HTTP, got %+v", httpRep)
	}
}
