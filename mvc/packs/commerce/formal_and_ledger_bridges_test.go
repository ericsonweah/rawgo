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

// --- Consolidated from commerce_consolidated_bridge_test.go ---

func TestConsolidatedDomainPrimitivesBridge(t *testing.T) {
	p := commercepack.New()
	rep, err := p.VerifyConsolidatedDomainPrimitives(context.Background())
	if err != nil {
		t.Fatalf("VerifyConsolidatedDomainPrimitives: %v", err)
	}
	if rep["all_certified"] != true {
		t.Fatalf("expected all_certified=true, got %+v", rep)
	}
}

// --- Consolidated from commerce_wave10_bridge_test.go ---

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

// --- Consolidated from commerce_wave6_bridge_test.go ---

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

// --- Consolidated from commerce_wave7_bridge_test.go ---

func TestEvaluateOrderBookFBAIRRBBAndLCRSuite(t *testing.T) {
	ctx := context.Background()

	pack := commercepack.New()
	if got := len(pack.Primitives()); got != 83 {
		t.Fatalf("len(commerce.Primitives()) = %d, want 83", got)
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

// --- Consolidated from commerce_wave8_bridge_test.go ---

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

// --- Consolidated from commerce_wave9_bridge_test.go ---

func TestEvaluateIRBLEVLEXDvPAndBendersSuite(t *testing.T) {
	ctx := context.Background()

	pack := commercepack.New()
	if got := len(pack.Primitives()); got != 83 {
		t.Fatalf("len(commerce.Primitives()) = %d, want 83", got)
	}

	cfg := config.New()
	cfg.Set("APP_SECRET", "commerce-pack-wave9-secret-0123456789")
	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    t.TempDir(),
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	opRes, err := app.ExecuteOperation(ctx, "commerce.wave9.irb_lev_lex_dvp_benders", map[string]any{})
	if err != nil {
		t.Fatalf("ExecuteOperation(commerce.wave9.irb_lev_lex_dvp_benders): %v", err)
	}
	opRep, ok := opRes.(*commercepack.IRBLEVLEXDvPBendersReport)
	if !ok || !opRep.AllCertified {
		t.Fatalf("unexpected operation report: %#v", opRes)
	}

	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequest(http.MethodPost, "/api/quant/irb-lev-lex-dvp-benders", nil)
	requesttest.AddCSRF(t, app.CSRF, httpReq)
	app.Handler().ServeHTTP(rec, httpReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/quant/irb-lev-lex-dvp-benders status=%d body=%s", rec.Code, rec.Body.String())
	}

	var rep commercepack.IRBLEVLEXDvPBendersReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !rep.AllCertified ||
		rep.LedgerVersion != "v0.14.0" ||
		rep.BendersVersion != "v0.2.0" ||
		rep.IRBTotalCreditRWAMinor <= 0 ||
		!rep.LeverageBufferCompliant ||
		!rep.AllLargeExposuresCompliant ||
		rep.LEXConnectedGroupCount != 1 ||
		!rep.DvPHerstattRollbackVerified ||
		rep.DvPConfirmationXMLBytes <= 0 ||
		rep.Pacs010XMLBytes <= 0 ||
		!rep.BendersMagnantiWongStrengthened ||
		!rep.BendersExtensiveFormVerified ||
		rep.CollateralTotalExpectedCost <= 0 {
		t.Fatalf("unexpected Wave 9 Commerce report: %+v", rep)
	}
}
