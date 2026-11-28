package commerce_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/mvc/core"
	commercepack "github.com/ericsonweah/rawgo/mvc/packs/commerce"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/feature"
	"github.com/ericsonweah/rawgo/primitives/mehrotra"
	"github.com/ericsonweah/rawgo/primitives/payment"
	"github.com/ericsonweah/rawgo/primitives/sde"
)

func TestCommercePackStandaloneWithCore(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "CommercePackTest")
	cfg.Set("APP_SECRET", "commerce-pack-secret-key-2026-test")
	cfg.Set("DATA_DIR", t.TempDir())

	pack := commercepack.New(commercepack.Options{
		DefaultLocale:   "en-US",
		PersistentFlags: true,
	})
	app, err := core.New(core.Options{
		Config:     cfg,
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	ctx := context.Background()
	if err := app.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	if err := pack.Features.Upsert(feature.Flag{
		Key:                "express_billing",
		Enabled:            true,
		RolloutBasisPoints: 10000,
	}); err != nil {
		t.Fatalf("Features.Upsert: %v", err)
	}

	if err := pack.I18n.SetMessages("en-US", map[string]string{
		"checkout.ready": "Checkout ready for {user}",
	}); err != nil {
		t.Fatalf("I18n.SetMessages: %v", err)
	}

	payRes, err := app.ExecuteOperation(ctx, "commerce.payment.create", map[string]any{
		"amount":          4900,
		"currency":        "USD",
		"idempotency_key": "idem-comm-test-1",
		"description":     "Pro Plan",
	})
	if err != nil || payRes == nil {
		t.Fatalf("commerce.payment.create failed: %v", err)
	}

	pdfDoc, err := pack.RenderInvoicePDF("INV-900", "en-US", "USD", []commercepack.InvoiceLine{
		{Description: "Pro Plan", Quantity: 2, UnitMinor: 4900},
	})
	if err != nil || !bytes.HasPrefix(pdfDoc.Bytes, []byte("%PDF-1.7")) {
		t.Fatalf("RenderInvoicePDF failed: err=%v", err)
	}

	// Verify exact integer formatting across 0-decimal JPY, 2-decimal USD, and 3-decimal KWD (zero float64 rounding).
	if got := commercepack.FormatExactMoney("en-US", payment.Money{Amount: 1500, Currency: payment.JPY}); got != "JPY 1,500" {
		t.Fatalf("expected JPY 1,500, got %q", got)
	}
	if got := commercepack.FormatExactMoney("en-US", payment.Money{Amount: 9800, Currency: payment.USD}); got != "$98.00" {
		t.Fatalf("expected $98.00, got %q", got)
	}
	if got := commercepack.FormatExactMoney("en-US", payment.Money{Amount: 1250, Currency: payment.KWD}); got != "KWD 1.250" {
		t.Fatalf("expected KWD 1.250, got %q", got)
	}
	jpyPDF, err := pack.RenderInvoicePDF("INV-901", "ja-JP", "JPY", []commercepack.InvoiceLine{
		{Description: "Tokyo Dedicated Node", Quantity: 3, UnitMinor: 1500},
	})
	if err != nil || !bytes.HasPrefix(jpyPDF.Bytes, []byte("%PDF-1.7")) {
		t.Fatalf("RenderInvoicePDF JPY failed: %v", err)
	}
	kwdPDF, err := pack.RenderInvoicePDF("INV-902", "en-KW", "KWD", []commercepack.InvoiceLine{
		{Description: "Kuwait Settlement Fee", Quantity: 2, UnitMinor: 1250},
	})
	if err != nil || !bytes.HasPrefix(kwdPDF.Bytes, []byte("%PDF-1.7")) {
		t.Fatalf("RenderInvoicePDF KWD failed: %v", err)
	}
	if _, err := app.ExecuteOperation(ctx, "commerce.payment.create", map[string]any{
		"amount":   19.99,
		"currency": "USD",
	}); err == nil {
		t.Fatalf("expected fractional float64 amount to be rejected")
	}

	bRec := httptest.NewRecorder()
	app.ServeHTTP(bRec, httptest.NewRequest(http.MethodGet, "/_packs/commerce/i18n/bundle?locale=en-US", nil))
	if bRec.Code != http.StatusOK || !strings.Contains(bRec.Body.String(), "checkout.ready") {
		t.Fatalf("unexpected i18n bundle response: code=%d body=%s", bRec.Code, bRec.Body.String())
	}
}

func TestQuantRiskExactRationalCeilingMarginAndAlmgrenChrissConservation(t *testing.T) {
	// 1. Directional ceiling across USD (2 dec), KWD (3 dec), JPY (0 dec)
	usdMinor, _, err := commercepack.ComputeConservativeMarginHoldMinor(1234.5600001, "USD")
	if err != nil || usdMinor != 123457 {
		t.Fatalf("expected directional ceiling 123457 USD cents, got %d (err=%v)", usdMinor, err)
	}
	kwdMinor, _, err := commercepack.ComputeConservativeMarginHoldMinor(12.3450001, "KWD")
	if err != nil || kwdMinor != 12346 {
		t.Fatalf("expected directional ceiling 12346 KWD fils, got %d (err=%v)", kwdMinor, err)
	}
	jpyMinor, _, err := commercepack.ComputeConservativeMarginHoldMinor(100.0001, "JPY")
	if err != nil || jpyMinor != 101 {
		t.Fatalf("expected directional ceiling 101 JPY, got %d (err=%v)", jpyMinor, err)
	}

	// 2. End-to-end DRO-CVaR + EVT + Student-t Copula + Heston COS margin hold on ledger.Engine
	cfg := config.New()
	cfg.Set("APP_NAME", "QuantCommerceTest")
	cfg.Set("APP_SECRET", "quant-commerce-secret-key-2026-test")
	cfg.Set("DATA_DIR", t.TempDir())
	pack := commercepack.New()
	app, err := core.New(core.Options{Config: cfg, Extensions: []core.Extension{pack}})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	// Seed prime-brokerage cash & inventory accounts
	if _, err := pack.Ledger.Mint("mint-pb-cash", "acct_prime_cash", 10_000_000); err != nil {
		t.Fatalf("Mint cash: %v", err)
	}
	if _, err := pack.Ledger.Mint("mint-pb-inv", "acct_exec_inventory", 1_000_003); err != nil {
		t.Fatalf("Mint inventory: %v", err)
	}

	scenarios := make([][]float64, 24)
	for s := 0; s < 24; s++ {
		if s < 3 {
			scenarios[s] = []float64{-0.18 - 0.03*float64(s), -0.14 - 0.02*float64(s), 0.01}
		} else {
			scenarios[s] = []float64{0.02 + 0.003*float64(s%5), 0.015 + 0.002*float64(s%4), 0.008}
		}
	}

	holdRes, err := commercepack.EvaluateQuantPortfolioMarginAndPostHold(pack.Ledger, commercepack.QuantMarginHoldRequest{
		TxID:                   "tx-margin-hold-001",
		IdempotencyKey:         "idem-margin-hold-001",
		Currency:               "USD",
		SourceAccountID:        "acct_prime_cash",
		PortfolioNotionalMinor: 5_000_000, // $50,000.00
		ScenarioReturns:        scenarios,
		ConfidenceAlpha:        0.90,
		WassersteinEps:         0.01,
		ReturnTradeoff:         0.05,
		HestonOptionHedge: &sde.HestonParams{
			Spot: 100, Strike: 100, Rate: 0.03, Maturity: 0.5,
			V0: 0.04, Kappa: 2.0, Theta: 0.04, Xi: 0.30, Rho: -0.7,
		},
	})
	if err != nil {
		t.Fatalf("EvaluateQuantPortfolioMarginAndPostHold failed: %v", err)
	}
	if holdRes.RequiredMarginMinor <= 0 || holdRes.StateRoot == "" {
		t.Fatalf("invalid hold result: %+v", holdRes)
	}
	if holdRes.PostHoldSourceBalance+holdRes.PostHoldMarginBalance != 10_000_000 {
		t.Fatalf("double-entry conservation violated: %d + %d != 10_000_000",
			holdRes.PostHoldSourceBalance, holdRes.PostHoldMarginBalance)
	}

	// 3. Almgren-Chriss odd prime-number parent order (1_000_003 minor units across 7 slices):
	// sum_k MinorSlices[k] MUST equal 1_000_003 with 0 ulp drift!
	acRes, err := commercepack.ExecuteAlmgrenChrissLedgerSchedule(pack.Ledger, commercepack.AlmgrenChrissLedgerScheduleRequest{
		ExecutionIDPrefix:   "ac-order-77",
		Currency:            "USD",
		SourceInventoryAcct: "acct_exec_inventory",
		ClearingEscrowAcct:  "acct_clearing_escrow",
		ParentNotionalMinor: 1_000_003,
		AlmgrenParams: mehrotra.AlmgrenChrissRequest{
			ParentShares:    1_000_003,
			Horizon:         1.0,
			NumIntervals:    7,
			Volatility:      0.25,
			TemporaryImpact: 2.0e-6,
			PermanentImpact: 4.0e-7,
			RiskAversion:    1.0e-5,
		},
		CommitLegsToLedger: true,
	})
	if err != nil {
		t.Fatalf("ExecuteAlmgrenChrissLedgerSchedule failed: %v", err)
	}
	if !acRes.ExactConservationOK || acRes.SumMinorSlices != 1_000_003 {
		t.Fatalf("Almgren-Chriss minor slice conservation failed: sum=%d want 1000003", acRes.SumMinorSlices)
	}
	if pack.Ledger.Balance("acct_exec_inventory") != 0 || pack.Ledger.Balance("acct_clearing_escrow") != 1_000_003 {
		t.Fatalf("unexpected post-execution balances: inv=%d escrow=%d",
			pack.Ledger.Balance("acct_exec_inventory"), pack.Ledger.Balance("acct_clearing_escrow"))
	}
}

func TestRegimeWassersteinBarycenterMarginHoldAndDebiasedDivergence(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "BarycenterCommerceTest")
	cfg.Set("APP_SECRET", "barycenter-commerce-secret-2026-test")
	cfg.Set("DATA_DIR", t.TempDir())
	pack := commercepack.New()
	app, err := core.New(core.Options{Config: cfg, Extensions: []core.Extension{pack}})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()
	if len(pack.Primitives()) != 83 {
		t.Fatalf("expected 83 primitives in commerce pack, got %d", len(pack.Primitives()))
	}
	if _, err := pack.Ledger.Mint("mint-bary-cash", "acct_bary_cash", 8_000_000); err != nil {
		t.Fatalf("Mint cash: %v", err)
	}

	// Desk 0 peaks at calm 1% loss; Desk 1 peaks at severe 17% liquidity-stress loss -> Wasserstein
	// displacement barycenter peaks cleanly around intermediate 9% regime loss (NOT bimodal Euclidean mixture!).
	res, err := commercepack.EvaluateRegimeWassersteinBarycenterMarginHold(pack.Ledger, commercepack.RegimeBarycenterMarginRequest{
		TxID:                   "tx-regime-bary-001",
		IdempotencyKey:         "idem-regime-bary-001",
		Currency:               "USD",
		SourceAccountID:        "acct_bary_cash",
		PortfolioNotionalMinor: 3_000_000, // $30,000.00
		LossGridFractions:      []float64{0.01, 0.05, 0.09, 0.13, 0.17},
		DeskRegimeHistograms: [][]float64{
			{0.70, 0.20, 0.05, 0.03, 0.02},
			{0.02, 0.03, 0.05, 0.20, 0.70},
		},
		RegimeWeights:   []float64{0.5, 0.5},
		ConfidenceAlpha: 0.90,
		SinkhornEpsilon: 0.0015,
	})
	if err != nil {
		t.Fatalf("EvaluateRegimeWassersteinBarycenterMarginHold failed: %v", err)
	}
	if !res.LogStabilizedBarycenter.UnderflowFreeVerified ||
		!res.DebiasedSelfDivergenceZeroOK ||
		!res.ExactSimplexZeroDualityGapOK ||
		res.DebiasedRegimeDivergenceDesk0 <= 0 {
		t.Fatalf("unexpected OT/Sinkhorn barycenter certificates: %+v", res)
	}
	if res.RequiredMarginMinor <= 0 || res.PostHoldSourceBalance+res.PostHoldMarginBalance != 8_000_000 {
		t.Fatalf("conservation or margin hold failure: %+v", res)
	}

	hodgeRes, err := commercepack.EvaluateHodgeArbitrageAndSOSMarginHold(pack.Ledger, commercepack.HodgeSOSMarginRequest{
		TxID:                   "tx-hodge-sos-001",
		IdempotencyKey:         "idem-hodge-sos-001",
		Currency:               "USD",
		SourceAccountID:        "acct_bary_cash",
		PortfolioNotionalMinor: 2_500_000,
	})
	if err != nil {
		t.Fatalf("EvaluateHodgeArbitrageAndSOSMarginHold failed: %v", err)
	}
	if hodgeRes.FXBetti1 != 1 || !hodgeRes.HasGlobalTopologicalArbitrage || !hodgeRes.HodgeOrthogonalCertified ||
		!hodgeRes.SOSCertificateVerified || !hodgeRes.ChenIdentityVerified || hodgeRes.RequiredMarginMinor <= 0 ||
		hodgeRes.PostHoldSourceBalance+hodgeRes.PostHoldMarginBalance != 8_000_000 {
		t.Fatalf("unexpected Hodge/SOS margin hold result: %+v", hodgeRes)
	}

	sheafRes, err := commercepack.EvaluateSheafLasserreJKOMarginHold(pack.Ledger, commercepack.SheafLasserreJKOMarginRequest{
		TxID:                   "tx-sheaf-lasserre-jko-001",
		IdempotencyKey:         "idem-sheaf-lasserre-jko-001",
		Currency:               "USD",
		SourceAccountID:        "acct_bary_cash",
		PortfolioNotionalMinor: 2_000_000,
	})
	if err != nil {
		t.Fatalf("EvaluateSheafLasserreJKOMarginHold failed: %v", err)
	}
	if sheafRes.OracleGloballyConsistent ||
		sheafRes.OracleDisagreementEnergy <= 0 ||
		sheafRes.TwistedMobiusDimH0 != 0 ||
		sheafRes.TwistedMobiusDimH1 != 1 ||
		!sheafRes.LasserreFlatExtensionCertified ||
		sheafRes.LasserreMomentRank != 2 ||
		len(sheafRes.LasserreExtractedMinimizers) != 2 ||
		!sheafRes.JKOFreeEnergyMonotone ||
		sheafRes.JKOMassConservationMaxErr > 1e-11 ||
		sheafRes.RequiredMarginMinor <= 0 ||
		sheafRes.PostHoldSourceBalance+sheafRes.PostHoldMarginBalance != 8_000_000 {
		t.Fatalf("unexpected Sheaf/Lasserre/JKO margin hold result: %+v", sheafRes)
	}
}

func TestEvaluateFRTBSolvencyAnd3DRDEMargin(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "FRTBSolvencyCommerceTest")
	cfg.Set("APP_SECRET", "frtb-solvency-commerce-secret-2026")
	cfg.Set("DATA_DIR", t.TempDir())
	pack := commercepack.New()
	app, err := core.New(core.Options{Config: cfg, Extensions: []core.Extension{pack}})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()
	const seedMinor int64 = 10_000_000 // $100,000.00
	if _, err := pack.Ledger.Mint("mint-frtb-cash", "acct_frtb_cash", seedMinor); err != nil {
		t.Fatalf("Mint cash: %v", err)
	}

	res, err := commercepack.EvaluateFRTBSolvencyAnd3DRDEMargin(pack.Ledger, commercepack.FRTBSolvency3DRDERequest{
		TxID:                   "tx-frtb-solvency-001",
		IdempotencyKey:         "idem-frtb-solvency-001",
		Currency:               "USD",
		SourceAccountID:        "acct_frtb_cash",
		PortfolioNotionalMinor: 2_000_000,
		CustomerLiabilities:    []int64{3_000_000, 2_500_000, 1_500_000},
		MinSolvencyBufferMinor: 1_000_000,
		SolvencyRangeBits:      32,
	})
	if err != nil {
		t.Fatalf("EvaluateFRTBSolvencyAnd3DRDEMargin failed: %v", err)
	}
	if res.FRTBTotalCapitalMinor <= 0 || res.FRTBPrecisionDigits != 30 || res.FRTBAuditHashHex == "" {
		t.Fatalf("unexpected FRTB-SBM result: %+v", res)
	}
	if res.Arbitrage3DBetti1 != 1 || !res.Arbitrage3DHodgeCertified ||
		!res.Arbitrage3DHasLocalButterfly || !res.Arbitrage3DHasStructuralHarmonic {
		t.Fatalf("unexpected 3D DEC arbitrage cube result: %+v", res)
	}
	if !res.RDEPureLevyAreaCertified || res.RDEHeisenbergLogODEErr > 1e-12 ||
		res.RoughBergomiCallPrice <= 0 || res.RoughBergomiATMSkew >= 0 {
		t.Fatalf("unexpected RDE / Rough Bergomi result: %+v", res)
	}
	if res.PostHoldSourceBalance+res.PostHoldMarginBalance != seedMinor {
		t.Fatalf("exact int64 conservation violated: %d + %d != %d", res.PostHoldSourceBalance, res.PostHoldMarginBalance, seedMinor)
	}
	if !res.ZKPSolvencyVerified || res.ZKPLiabilityInclusionsVerified != 3 || len(res.ZKPLiabilityMerkleRootHex) != 64 {
		t.Fatalf("unexpected ZKP solvency proof result: %+v", res)
	}
}
