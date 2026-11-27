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

func TestEvaluateOrderBookFBAIRRBBAndLCRSuite(t *testing.T) {
	ctx := context.Background()

	pack := commercepack.New()
	if got := len(pack.Primitives()); got != 24 {
		t.Fatalf("len(commerce.Primitives()) = %d, want 24", got)
	}

	cfg := config.New()
	cfg.Set("APP_SECRET", "commerce-pack-wave7-secret-0123456789")
	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    t.TempDir(),
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	opRes, err := app.ExecuteOperation(ctx, "commerce.wave7.orderbook_fba_irrbb_lcr", map[string]any{})
	if err != nil {
		t.Fatalf("ExecuteOperation(commerce.wave7.orderbook_fba_irrbb_lcr): %v", err)
	}
	opRep, ok := opRes.(*commercepack.OrderBookFBAIRRBBLCRReport)
	if !ok || !opRep.AllCertified {
		t.Fatalf("unexpected operation report: %#v", opRes)
	}

	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequest(http.MethodPost, "/api/quant/orderbook-fba-irrbb-lcr", nil)
	requesttest.AddCSRF(t, app.CSRF, httpReq)
	app.Handler().ServeHTTP(rec, httpReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/quant/orderbook-fba-irrbb-lcr status=%d body=%s", rec.Code, rec.Body.String())
	}

	var rep commercepack.OrderBookFBAIRRBBLCRReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !rep.AllCertified ||
		!rep.IcebergReplenished ||
		!rep.STPPreventedSelfTrade ||
		!rep.FBAOutcome.Cleared ||
		!rep.FBAOutcome.ExactConservationOK ||
		rep.TreasuryOutcome.TotalAwardedQuantity != 100_000_000 ||
		!rep.VCGVerification.IncentiveCompatible ||
		rep.IRRBB == nil || len(rep.IRRBB.Buckets) != 19 || len(rep.IRRBB.Scenarios) != 6 ||
		rep.LCR == nil || !rep.LCR.Compliant ||
		rep.NSFR == nil || !rep.NSFR.Compliant ||
		!rep.Pacs009V10TrialBalanceOK ||
		!rep.Pacs009V10CoverVerified ||
		rep.DPBlotterEpsilon <= 0 {
		t.Fatalf("unexpected Wave 7 Commerce report: %+v", rep)
	}
}
