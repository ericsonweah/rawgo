package commerce

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/tda"
)

// TopologicalRegimeMarginRequest configures Takens-embedded Vietoris-Rips persistent homology
// (H0/H1/H2 Euler-Poincare + Exact Hopcroft-Karp Bottleneck d_B + Kuhn-Munkres W_2 + Bubenik
// Persistence Landscape L2 shift) driving a conservative exact int64 minor-unit ledger reserve hold.
type TopologicalRegimeMarginRequest struct {
	TxID                      string    `json:"tx_id"`
	IdempotencyKey            string    `json:"idempotency_key"`
	Currency                  string    `json:"currency"`
	SourceAccountID           string    `json:"source_account_id"`
	MarginAccountID           string    `json:"margin_account_id"`
	PortfolioNotionalMinor    int64     `json:"portfolio_notional_minor"`
	CalmReturnSeries          []float64 `json:"calm_return_series,omitempty"`
	StressedReturnSeries      []float64 `json:"stressed_return_series,omitempty"`
	MaxFiltrationScale        float64   `json:"max_filtration_scale,omitempty"`
	BaseMarginBps             int64     `json:"base_margin_bps,omitempty"`
	TopologicalSensitivityBps int64     `json:"topological_sensitivity_bps,omitempty"`
}

// TopologicalRegimeMarginResult reports exact topological invariants, stability verification,
// and the resulting conservative ceiling-rounded int64 minor-unit ledger collateral hold.
type TopologicalRegimeMarginResult struct {
	Currency                 string  `json:"currency"`
	PortfolioNotionalMinor   int64   `json:"portfolio_notional_minor"`
	BottleneckDistanceH1     float64 `json:"bottleneck_distance_h1"`
	Wasserstein2DistanceH1   float64 `json:"wasserstein2_distance_h1"`
	LandscapeL2ShiftH1       float64 `json:"landscape_l2_shift_h1"`
	OctahedronH2VoidBetti2   int     `json:"octahedron_h2_void_betti2"`
	OctahedronMaxH2Lifetime  float64 `json:"octahedron_max_h2_lifetime"`
	EulerPoincareVerified    bool    `json:"euler_poincare_verified"`
	StabilityTheoremVerified bool    `json:"stability_theorem_verified"`
	EffectiveRiskFraction    float64 `json:"effective_risk_fraction"`
	ExactMarginRational      string  `json:"exact_margin_rational"`
	RequiredMarginMinor      int64   `json:"required_margin_minor"`
	RequiredMarginMinorStr   string  `json:"required_margin_minor_str"`
	PostHoldSourceBalance    int64   `json:"post_hold_source_balance"`
	PostHoldMarginBalance    int64   `json:"post_hold_margin_balance"`
}

func defaultTopologicalReturnSeries() (calm, stressed []float64) {
	const n = 28
	calm = make([]float64, n)
	stressed = make([]float64, n)
	for i := 0; i < n; i++ {
		theta := 2.0 * math.Pi * float64(i) / 12.0
		calm[i] = 0.15 * math.Sin(theta)
		// Stressed regime exhibits large-amplitude limit-cycle oscillation + harmonic distortion
		stressed[i] = 0.85*math.Sin(theta) + 0.30*math.Cos(2.0*theta)
	}
	return calm, stressed
}

// EvaluateTopologicalCrashRegimeMarginHold detects non-linear market regime shifts via Takens
// phase-space reconstruction, exact Hopcroft-Karp Bottleneck distance d_B, Hungarian p-Wasserstein
// distance W_2, Bubenik Persistence Landscape L2 norm shift, and H2 2-void / Euler-Poincare checks,
// posting an exact conservative ceiling-rounded int64 minor-unit collateral hold to led.
func EvaluateTopologicalCrashRegimeMarginHold(led *ledger.Engine, req TopologicalRegimeMarginRequest) (TopologicalRegimeMarginResult, error) {
	if led == nil {
		return TopologicalRegimeMarginResult{}, fmt.Errorf("commerce: nil ledger engine")
	}
	if req.PortfolioNotionalMinor <= 0 {
		return TopologicalRegimeMarginResult{}, fmt.Errorf("commerce: portfolio_notional_minor must be positive")
	}
	ccy := strings.ToUpper(strings.TrimSpace(req.Currency))
	if ccy == "" {
		ccy = "USD"
	}
	srcAcct := strings.TrimSpace(req.SourceAccountID)
	if srcAcct == "" {
		return TopologicalRegimeMarginResult{}, fmt.Errorf("commerce: source_account_id is required")
	}
	marginAcct := strings.TrimSpace(req.MarginAccountID)
	if marginAcct == "" {
		marginAcct = srcAcct + "_topo_margin_hold"
	}
	txID := strings.TrimSpace(req.TxID)
	if txID == "" {
		txID = "tx-topo-regime-hold"
	}
	idem := strings.TrimSpace(req.IdempotencyKey)
	if idem == "" {
		idem = txID
	}

	calm := req.CalmReturnSeries
	stressed := req.StressedReturnSeries
	if len(calm) < 12 || len(stressed) < 12 {
		calm, stressed = defaultTopologicalReturnSeries()
	}
	maxEps := req.MaxFiltrationScale
	if maxEps <= 0 {
		maxEps = 2.2
	}

	calmCloud, err := tda.TakensDelayEmbedding(calm, 3, 2)
	if err != nil {
		return TopologicalRegimeMarginResult{}, err
	}
	stressCloud, err := tda.TakensDelayEmbedding(stressed, 3, 2)
	if err != nil {
		return TopologicalRegimeMarginResult{}, err
	}

	calmPH, err := tda.ComputePersistentHomologyUpToDim(calmCloud, 1, maxEps, maxEps*0.5)
	if err != nil {
		return TopologicalRegimeMarginResult{}, err
	}
	stressPH, err := tda.ComputePersistentHomologyUpToDim(stressCloud, 1, maxEps, maxEps*0.5)
	if err != nil {
		return TopologicalRegimeMarginResult{}, err
	}

	dB := tda.ExactBottleneckDistance(calmPH.Intervals, stressPH.Intervals, 1, maxEps)
	w2, err := tda.ExactDiagramWassersteinDistance(calmPH.Intervals, stressPH.Intervals, 1, 2.0, maxEps)
	if err != nil {
		return TopologicalRegimeMarginResult{}, err
	}
	lCalm := tda.ComputePersistenceLandscape(calmPH.Intervals, 1, 3, 64, 0.0, maxEps)
	lStress := tda.ComputePersistenceLandscape(stressPH.Intervals, 1, 3, 64, 0.0, maxEps)
	l2Dist, _ := tda.LandscapeL2DistanceAndInnerProduct(lCalm, lStress)

	// Verify Cohen-Steiner-Edelsbrunner-Harer stability against small bounded cloud perturbation
	pertCloud := make([][]float64, len(stressCloud))
	for i, pt := range stressCloud {
		pertCloud[i] = make([]float64, len(pt))
		for j, v := range pt {
			pertCloud[i][j] = v + 0.015*math.Sin(float64(i+j+1))
		}
	}
	stabRep, err := tda.VerifyBottleneckStability(stressCloud, pertCloud, 1, maxEps)
	if err != nil {
		return TopologicalRegimeMarginResult{}, err
	}

	// Verify 3D enclosed cavity H_2 Betti_2 == 1 at probeScale = 1.6 (between sqrt(2) and 2.0)
	// and Euler-Poincare identity on canonical unit octahedron
	octa := [][]float64{
		{1, 0, 0}, {-1, 0, 0},
		{0, 1, 0}, {0, -1, 0},
		{0, 0, 1}, {0, 0, -1},
	}
	octaPH, err := tda.ComputePersistentHomologyUpToDim(octa, 2, 2.1, 1.6)
	if err != nil {
		return TopologicalRegimeMarginResult{}, err
	}

	baseBps := req.BaseMarginBps
	if baseBps <= 0 {
		baseBps = 250
	}
	sensBps := req.TopologicalSensitivityBps
	if sensBps <= 0 {
		sensBps = 400
	}

	effFrac := float64(baseBps)/10000.0 + (float64(sensBps)/10000.0)*(dB+0.5*l2Dist)
	if effFrac > 0.95 {
		effFrac = 0.95
	}
	rawMajorLoss := (float64(req.PortfolioNotionalMinor) / 100.0) * effFrac
	holdMinor, exactRatStr, err := ComputeConservativeMarginHoldMinor(rawMajorLoss, ccy)
	if err != nil {
		return TopologicalRegimeMarginResult{}, err
	}

	if holdMinor > 0 {
		if _, err := led.CommitTransaction(ledger.Transaction{
			TxID:           txID,
			IdempotencyKey: idem,
			Description:    "topological-persistence-regime-margin-hold",
			Postings: []ledger.Posting{
				{AccountID: srcAcct, Type: ledger.EntryDebit, AmountCents: holdMinor, Currency: ccy},
				{AccountID: marginAcct, Type: ledger.EntryCredit, AmountCents: holdMinor, Currency: ccy},
			},
		}); err != nil {
			return TopologicalRegimeMarginResult{}, err
		}
	}

	return TopologicalRegimeMarginResult{
		Currency:                 ccy,
		PortfolioNotionalMinor:   req.PortfolioNotionalMinor,
		BottleneckDistanceH1:     dB,
		Wasserstein2DistanceH1:   w2,
		LandscapeL2ShiftH1:       l2Dist,
		OctahedronH2VoidBetti2:   octaPH.BettiAtProbeScale[2],
		OctahedronMaxH2Lifetime:  octaPH.MaxH2Lifetime,
		EulerPoincareVerified:    calmPH.EulerPoincareVerified && stressPH.EulerPoincareVerified && octaPH.EulerPoincareVerified,
		StabilityTheoremVerified: stabRep.StabilityBoundSatisfied,
		EffectiveRiskFraction:    effFrac,
		ExactMarginRational:      exactRatStr,
		RequiredMarginMinor:      holdMinor,
		RequiredMarginMinorStr:   strconv.FormatInt(holdMinor, 10),
		PostHoldSourceBalance:    led.Balance(srcAcct),
		PostHoldMarginBalance:    led.Balance(marginAcct),
	}, nil
}
