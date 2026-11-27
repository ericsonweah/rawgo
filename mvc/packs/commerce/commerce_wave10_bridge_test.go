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

func TestEvaluateSecuritizationFloorSimplexAndCustodySuite(t *testing.T) {
	ctx := context.Background()

	pack := commercepack.New()
	if got := len(pack.Primitives()); got != 83 {
		t.Fatalf("len(commerce.Primitives()) = %d, want 83", got)
	}

	cfg := config.New()
	cfg.Set("APP_SECRET", "commerce-pack-wave10-secret-0123456789")
	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    t.TempDir(),
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	opRes, err := app.ExecuteOperation(ctx, "commerce.wave10.securitization_floor_simplex_custody", map[string]any{})
	if err != nil {
		t.Fatalf("ExecuteOperation(commerce.wave10.securitization_floor_simplex_custody): %v", err)
	}
	opRep, ok := opRes.(*commercepack.SecuritizationFloorSimplexCustodyReport)
	if !ok || !opRep.AllCertified {
		t.Fatalf("unexpected operation report: %#v", opRes)
	}

	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequest(http.MethodPost, "/api/quant/securitization-floor-simplex-custody", nil)
	requesttest.AddCSRF(t, app.CSRF, httpReq)
	app.Handler().ServeHTTP(rec, httpReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/quant/securitization-floor-simplex-custody status=%d body=%s", rec.Code, rec.Body.String())
	}

	var rep commercepack.SecuritizationFloorSimplexCustodyReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !rep.AllCertified ||
		rep.LedgerVersion != "v0.14.0" ||
		rep.NetworkSimplexVersion != "v0.2.0" ||
		rep.SecIRBEquityRiskWeightBps != 125_000 ||
		rep.SecIRBSeniorNonSTCRiskWeightBps != 1_500 ||
		rep.SecIRBSeniorSTCRiskWeightBps != 1_000 ||
		!rep.SecIRBSubordinationMonotone ||
		!rep.SecIRBSTCReliefVerified ||
		rep.SecSAFirstLossRiskWeightBps != 125_000 ||
		!rep.OutputFloorBinding ||
		rep.OutputFloorFlooredRWAMinor != 145_000_000_000_00 ||
		rep.OutputFloorAddOnMinor != 25_000_000_000_00 ||
		!rep.SimplexComplementarySlacknessOK ||
		rep.SimplexDegeneratePivots == 0 ||
		rep.Colr016PostHaircutMinor != 78_706_000_00 ||
		rep.Colr016Status != "SURPLUS" ||
		rep.CustodyMatchedISINCount != 1 ||
		rep.CustodyTimingDiffISINCount != 1 ||
		rep.CustodyBreakISINCount != 4 {
		t.Fatalf("unexpected Wave 10 Commerce report: %+v", rep)
	}
}
