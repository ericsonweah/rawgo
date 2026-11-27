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

func TestEvaluateSACVASMAMinCostFlowAndCamt053Suite(t *testing.T) {
	ctx := context.Background()

	pack := commercepack.New()
	if got := len(pack.Primitives()); got != 83 {
		t.Fatalf("len(commerce.Primitives()) = %d, want 83", got)
	}

	cfg := config.New()
	cfg.Set("APP_SECRET", "commerce-pack-wave8-secret-0123456789")
	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    t.TempDir(),
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	opRes, err := app.ExecuteOperation(ctx, "commerce.wave8.sacva_sma_mincostflow_camt053", map[string]any{})
	if err != nil {
		t.Fatalf("ExecuteOperation(commerce.wave8.sacva_sma_mincostflow_camt053): %v", err)
	}
	opRep, ok := opRes.(*commercepack.SACVASMAMinCostFlowCamt053Report)
	if !ok || !opRep.AllCertified {
		t.Fatalf("unexpected operation report: %#v", opRes)
	}

	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequest(http.MethodPost, "/api/quant/sacva-sma-mincostflow-camt053", nil)
	requesttest.AddCSRF(t, app.CSRF, httpReq)
	app.Handler().ServeHTTP(rec, httpReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/quant/sacva-sma-mincostflow-camt053 status=%d body=%s", rec.Code, rec.Body.String())
	}

	var rep commercepack.SACVASMAMinCostFlowCamt053Report
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !rep.AllCertified ||
		rep.LedgerVersion != "v0.14.0" ||
		rep.MinCostFlowVersion != "v0.2.0" ||
		!rep.SACVAHedgeReliefVerified ||
		rep.SACVAUnhedgedCapitalMinor <= rep.SACVAHedgedCapitalMinor ||
		rep.SMAORCMinor <= 0 ||
		!rep.CirculationStrongDualityZero ||
		rep.NettingPlan.CompressionBps <= 0 ||
		rep.NettingPlan.FundingCostSavedMinor <= 0 ||
		rep.Camt053V10XMLBytes <= 0 ||
		rep.Camt053V10Reconciliation == nil ||
		!rep.Camt053V10Reconciliation.ThreeWayReconciled ||
		!rep.Camt053V10Reconciliation.ClosingBalanceParityOK {
		t.Fatalf("unexpected Wave 8 Commerce report: %+v", rep)
	}
}
