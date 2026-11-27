package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/causal"
	"github.com/ericsonweah/rawgo/primitives/gametheory"
	"github.com/ericsonweah/rawgo/primitives/mechanism"
	"github.com/ericsonweah/rawgo/primitives/nexosjs"
	"github.com/ericsonweah/rawgo/primitives/opt"
	"github.com/ericsonweah/rawgo/primitives/pareto"
	"github.com/ericsonweah/rawgo/primitives/pgm"
	"github.com/ericsonweah/rawgo/primitives/sde"
)

// QuantFundReport summarizes a complete verification cycle across all 8 Quantitative Finance primitives.
type QuantFundReport struct {
	FundID                 string    `json:"fund_id"`
	BlackScholesCall       float64   `json:"black_scholes_call"`
	BlackScholesPut        float64   `json:"black_scholes_put"`
	PutCallParityError     float64   `json:"put_call_parity_error"`
	OUMeanReversion        float64   `json:"ou_mean_reversion"`
	VCGSocialWelfare       float64   `json:"vcg_social_welfare"`
	VCGClarkeRevenue       float64   `json:"vcg_clarke_revenue"`
	GaleShapleyBlocks      int       `json:"gale_shapley_blocks"`
	MyersonWinnerID        string    `json:"myerson_winner_id"`
	MyersonPayment         float64   `json:"myerson_payment"`
	RegretExploitability   float64   `json:"regret_exploitability"`
	BimatrixNashCount      int       `json:"bimatrix_nash_count"`
	SimpsonsReversal       bool      `json:"simpsons_reversal"`
	NaiveObservationalDiff float64   `json:"naive_observational_diff"`
	CausalBackdoorATE      float64   `json:"causal_backdoor_ate"`
	HungarianDeskCost      float64   `json:"hungarian_desk_cost"`
	SimplexPortfolioW0     float64   `json:"simplex_portfolio_w0"`
	NSGA2Hypervolume2D     float64   `json:"nsga2_hypervolume_2d"`
	BayesianMacroPost      float64   `json:"bayesian_macro_post"`
	HMMViterbiRegimes      []int     `json:"hmm_viterbi_regimes"`
	NexosEpoch             string    `json:"nexos_epoch"`
}

// QuantFundPlatform coordinates the 8 RawGo primitives for quantitative derivatives, mechanism design & causal alpha.
type QuantFundPlatform struct {
	mu          sync.RWMutex
	fundID      string
	nexosSrv    *nexosjs.Server
	lastReport  QuantFundReport
	rebalances  int
}

// NewQuantFundPlatform initializes the Autonomous Quantitative Hedge Fund platform.
func NewQuantFundPlatform() (*QuantFundPlatform, error) {
	qf := &QuantFundPlatform{
		fundID: "SOVEREIGN-ALPHA-CITADEL-01",
	}
	if err := qf.setupNexosRoutes(); err != nil {
		return nil, err
	}
	if _, err := qf.ExecuteQuantCycle(context.Background()); err != nil {
		return nil, err
	}
	return qf, nil
}

// ExecuteQuantCycle runs an end-to-end verification across all 8 Quantitative Finance primitives.
func (qf *QuantFundPlatform) ExecuteQuantCycle(ctx context.Context) (QuantFundReport, error) {
	qf.mu.Lock()
	defer qf.mu.Unlock()
	qf.rebalances++

	// 1. Stochastic Calculus: Itô Milstein SDE, Ornstein-Uhlenbeck & Black-Scholes Greeks (primitives/sde)
	bs, err := sde.BlackScholesAnalytical(100.0, 100.0, 0.05, 0.20, 1.0)
	if err != nil {
		return QuantFundReport{}, fmt.Errorf("black-scholes: %w", err)
	}
	parityErr := math.Abs((bs.CallPrice - bs.PutPrice) - (100.0 - 100.0*math.Exp(-0.05)))
	ouMean, _, err := sde.OrnsteinUhlenbeckMoments(sde.OrnsteinUhlenbeckParams{Theta: 3.0, Mu: 5.0, Sigma: 0.4}, 10.0, 2.0)
	if err != nil {
		return QuantFundReport{}, fmt.Errorf("ornstein-uhlenbeck: %w", err)
	}

	// 2. Mechanism Design: VCG Combinatorial Auction, Gale-Shapley & Myerson Optimal Reserve (primitives/mechanism)
	vcgRes, err := mechanism.SolveVCGCombinatorialAuction(2, []mechanism.BundleBid{
		{BidderID: "desk-rates", BundleMask: 1, Valuation: 60},
		{BidderID: "desk-fx", BundleMask: 2, Valuation: 70},
		{BidderID: "desk-macro", BundleMask: 3, Valuation: 110},
	})
	if err != nil {
		return QuantFundReport{}, fmt.Errorf("vcg auction: %w", err)
	}
	gsRes, err := mechanism.SolveGaleShapleyStableMatching(
		[][]int{{0, 1, 2}, {1, 0, 2}, {0, 2, 1}},
		[][]int{{1, 0, 2}, {0, 1, 2}, {2, 1, 0}},
	)
	if err != nil {
		return QuantFundReport{}, fmt.Errorf("gale-shapley: %w", err)
	}
	myersonRes, err := mechanism.SolveMyersonOptimalAuction([]mechanism.MyersonBidder{
		{BidderID: "inst-tier1", MinVal: 0, MaxVal: 100, Bid: 80},
		{BidderID: "whale-tier2", MinVal: 0, MaxVal: 200, Bid: 120},
	})
	if err != nil {
		return QuantFundReport{}, fmt.Errorf("myerson auction: %w", err)
	}

	// 3. Game Theory: Regret Matching & Bimatrix Nash Equilibria (primitives/gametheory)
	rps := [][]float64{
		{0, -1, 1},
		{1, 0, -1},
		{-1, 1, 0},
	}
	regretEq, err := gametheory.SolveZeroSumRegretMatching(rps, 4000)
	if err != nil {
		return QuantFundReport{}, fmt.Errorf("regret matching: %w", err)
	}
	nashList, err := gametheory.SolveBimatrixNashEquilibria(
		[][]float64{{2, 0}, {0, 1}},
		[][]float64{{1, 0}, {0, 2}},
	)
	if err != nil {
		return QuantFundReport{}, fmt.Errorf("bimatrix nash: %w", err)
	}

	// 4. Causal Inference: Pearl's Backdoor Criterion & Simpson's Paradox Resolution (primitives/causal)
	var records []causal.DiscreteRecord
	for i := 0; i < 40; i++ {
		records = append(records, causal.DiscreteRecord{Stratum: "low-vol", Treatment: 0, Mediator: 0, Outcome: 0.70})
	}
	for i := 0; i < 10; i++ {
		records = append(records, causal.DiscreteRecord{Stratum: "low-vol", Treatment: 1, Mediator: 1, Outcome: 0.90})
	}
	for i := 0; i < 10; i++ {
		records = append(records, causal.DiscreteRecord{Stratum: "high-vol", Treatment: 0, Mediator: 0, Outcome: 0.20})
	}
	for i := 0; i < 40; i++ {
		records = append(records, causal.DiscreteRecord{Stratum: "high-vol", Treatment: 1, Mediator: 1, Outcome: 0.40})
	}
	bdRes, err := causal.EstimateBackdoorATE(records)
	if err != nil {
		return QuantFundReport{}, fmt.Errorf("backdoor ate: %w", err)
	}

	// 5. Convex & Combinatorial Portfolio Optimization: Hungarian & Simplex QP (primitives/opt)
	hungRes, err := opt.SolveHungarianAssignment([][]float64{
		{90, 75, 75, 80},
		{35, 85, 55, 65},
		{125, 95, 90, 105},
		{45, 110, 95, 115},
	})
	if err != nil {
		return QuantFundReport{}, fmt.Errorf("hungarian: %w", err)
	}
	qpRes, err := opt.SolveSimplexQP(
		[][]float64{{1, 0, 0}, {0, 1, 0}, {0, 0, 1}},
		[]float64{-0.8, -0.2, 0.0},
		300,
		1e-10,
	)
	if err != nil {
		return QuantFundReport{}, fmt.Errorf("simplex qp: %w", err)
	}

	// 6. Evolutionary Multi-Objective Pareto Frontier: NSGA-II & Hypervolume (primitives/pareto)
	pop, err := pareto.OptimizeNSGA2(
		[]float64{-2.0},
		[]float64{4.0},
		40,
		35,
		42,
		func(x []float64) []float64 {
			v := x[0]
			return []float64{v * v, (v - 2.0) * (v - 2.0)}
		},
	)
	if err != nil {
		return QuantFundReport{}, fmt.Errorf("nsga2: %w", err)
	}
	var rank0 []pareto.Candidate
	for _, c := range pop {
		if c.Rank == 0 {
			rank0 = append(rank0, c)
		}
	}
	hv2D := pareto.Hypervolume2D(rank0, [2]float64{4.0, 4.0})

	// 7. Probabilistic Graphical Models: Bayesian Network Variable Elimination & HMM Viterbi Regime Decoding (primitives/pgm)
	bn := pgm.NewBayesianNetwork()
	bn.AddVariable("MacroShock", []string{"F", "T"})
	bn.AddVariable("LiquidityCrunch", []string{"F", "T"})
	bn.AddVariable("SpreadWidening", []string{"F", "T"})
	_ = bn.AddFactor([]string{"MacroShock"}, []float64{0.8, 0.2})
	_ = bn.AddFactor([]string{"MacroShock", "LiquidityCrunch"}, []float64{0.6, 0.4, 0.99, 0.01})
	_ = bn.AddFactor([]string{"LiquidityCrunch", "MacroShock", "SpreadWidening"}, []float64{
		1.0, 0.0,
		0.2, 0.8,
		0.1, 0.9,
		0.01, 0.99,
	})
	post, err := bn.QueryVariableElimination("MacroShock", map[string]string{"SpreadWidening": "T"})
	if err != nil {
		return QuantFundReport{}, fmt.Errorf("pgm variable elimination: %w", err)
	}

	hmm := &pgm.HMM{
		NumStates: 2,
		NumObs:    3,
		Pi:        []float64{0.6, 0.4},
		A:         [][]float64{{0.7, 0.3}, {0.4, 0.6}},
		B:         [][]float64{{0.6, 0.3, 0.1}, {0.1, 0.4, 0.5}},
	}
	viterbiPath, _, err := hmm.ViterbiDecode([]int{0, 0, 2, 2, 2})
	if err != nil {
		return QuantFundReport{}, fmt.Errorf("hmm viterbi: %w", err)
	}

	report := QuantFundReport{
		FundID:                 qf.fundID,
		BlackScholesCall:       bs.CallPrice,
		BlackScholesPut:        bs.PutPrice,
		PutCallParityError:     parityErr,
		OUMeanReversion:        ouMean,
		VCGSocialWelfare:       vcgRes.SocialWelfare,
		VCGClarkeRevenue:       vcgRes.TotalRevenue,
		GaleShapleyBlocks:      gsRes.BlockingPairs,
		MyersonWinnerID:        myersonRes.WinnerID,
		MyersonPayment:         myersonRes.Payment,
		RegretExploitability:   regretEq.Exploitability,
		BimatrixNashCount:      len(nashList),
		SimpsonsReversal:       bdRes.SimpsonsReversal,
		NaiveObservationalDiff: bdRes.NaiveObservationalDiff,
		CausalBackdoorATE:      bdRes.CausalBackdoorATE,
		HungarianDeskCost:      hungRes.TotalCost,
		SimplexPortfolioW0:     qpRes.X[0],
		NSGA2Hypervolume2D:     hv2D,
		BayesianMacroPost:      post["T"],
		HMMViterbiRegimes:      viterbiPath,
		NexosEpoch:             qf.nexosSrv.Recovery().Current().Epoch,
	}
	qf.lastReport = report
	return report, nil
}

func (qf *QuantFundPlatform) setupNexosRoutes() error {
	plan, err := nexosjs.NewApplicationCompiler(nexosjs.CompilerOptions{
		Name:    "rawgo-sovereign-quant-fund",
		Profile: "production",
		Routes: []nexosjs.RouteSpec{
			{
				ID:         "fund-derivatives-sde",
				Path:       "/funds/:fundId/derivatives-sde",
				RenderMode: nexosjs.RenderModeServer,
				Actions: map[string]nexosjs.ActionPolicy{
					"rebalancePortfolio": {
						Guard:          "public",
						Ability:        "public",
						Schema:         map[string]any{"required": []string{}},
						ResponseSchema: map[string]any{"required": []string{"rebalances"}},
					},
				},
			},
			{
				ID:         "fund-mechanism-auction",
				Path:       "/funds/:fundId/mechanism-auction",
				RenderMode: nexosjs.RenderModeServer,
			},
			{
				ID:         "fund-causal-alpha",
				Path:       "/funds/:fundId/causal-alpha",
				RenderMode: nexosjs.RenderModeServer,
			},
		},
	}).Compile()
	if err != nil {
		return err
	}

	srv, err := nexosjs.NewServer(nexosjs.ServerOptions{
		Manifest:   &plan.Manifest,
		CSRFSecret: []byte("sovereign-quant-fund-nexos-csrf-secret-2026"),
		PrincipalResolver: func(r *http.Request) *nexosjs.Principal {
			return &nexosjs.Principal{
				ID:        "pm.quant@rawgo.local",
				TenantID:  "citadel-01",
				Guards:    map[string]bool{"public": true, "session": true},
				Abilities: map[string]bool{"public": true, "*": true},
			}
		},
	})
	if err != nil {
		return err
	}

	sharedLayouts := []nexosjs.LayoutRuntimeBinding{
		{
			ID:             "root",
			SegmentKey:     "root",
			OutletSelector: `[data-nexos-layout-outlet="root"]`,
			Render: func(ctx *nexosjs.RenderContext, childHTML string) (string, error) {
				return fmt.Sprintf(`<div data-nexos-layout="root" class="sovereign-quant-root"><div data-nexos-layout-outlet="root">%s</div></div>`, childHTML), nil
			},
		},
		{
			ID:             "fund-shell",
			SegmentKey:     "funds/:fundId",
			OutletSelector: `[data-nexos-layout-outlet="fund-shell"]`,
			Render: func(ctx *nexosjs.RenderContext, childHTML string) (string, error) {
				fundID := nexosjs.EscapeAttribute(ctx.Params["fundId"])
				return fmt.Sprintf(
					`<section data-nexos-layout="fund-shell" data-fund-id="%s">`+
						`<header>Autonomous Quantitative Hedge Fund [%s] — Epoch %s</header>`+
						`<div data-nexos-layout-outlet="fund-shell">%s</div>`+
						`</section>`,
					fundID, fundID, nexosjs.EscapeHTML(ctx.Generation.Epoch), childHTML,
				), nil
			},
		},
	}

	srv.BindRoute("fund-derivatives-sde", nexosjs.RouteRuntimeBinding{
		Layouts: sharedLayouts,
		Load: func(ctx *nexosjs.LoaderContext) (map[string]any, error) {
			qf.mu.RLock()
			rep := qf.lastReport
			qf.mu.RUnlock()
			return map[string]any{
				"call":   rep.BlackScholesCall,
				"put":    rep.BlackScholesPut,
				"ouMean": rep.OUMeanReversion,
			}, nil
		},
		RenderPage: func(ctx *nexosjs.RenderContext) (string, error) {
			return fmt.Sprintf(
				`<article id="derivatives-sde"><h2>Itô SDE, Ornstein-Uhlenbeck &amp; Black-Scholes Greeks</h2><p>Call: %v | Put: %v | OU Mean: %v</p></article>`,
				ctx.LoaderData["call"], ctx.LoaderData["put"], ctx.LoaderData["ouMean"],
			), nil
		},
		Actions: map[string]nexosjs.ActionHandlerFunc{
			"rebalancePortfolio": func(ctx *nexosjs.ActionInvocationContext) (map[string]any, error) {
				qf.mu.Lock()
				qf.rebalances++
				rb := qf.rebalances
				qf.mu.Unlock()
				return map[string]any{"rebalances": rb}, nil
			},
		},
	})

	srv.BindRoute("fund-mechanism-auction", nexosjs.RouteRuntimeBinding{
		Layouts: sharedLayouts,
		Load: func(ctx *nexosjs.LoaderContext) (map[string]any, error) {
			qf.mu.RLock()
			rep := qf.lastReport
			qf.mu.RUnlock()
			return map[string]any{
				"welfare": rep.VCGSocialWelfare,
				"revenue": rep.VCGClarkeRevenue,
				"winner":  rep.MyersonWinnerID,
			}, nil
		},
		RenderPage: func(ctx *nexosjs.RenderContext) (string, error) {
			return fmt.Sprintf(
				`<article id="mechanism-auction"><h2>VCG Combinatorial Auction, Myerson &amp; Nash Equilibria</h2><p>VCG Welfare: %v | Clarke Revenue: %v | Myerson Winner: %v</p></article>`,
				ctx.LoaderData["welfare"], ctx.LoaderData["revenue"], ctx.LoaderData["winner"],
			), nil
		},
	})

	srv.BindRoute("fund-causal-alpha", nexosjs.RouteRuntimeBinding{
		Layouts: sharedLayouts,
		Load: func(ctx *nexosjs.LoaderContext) (map[string]any, error) {
			qf.mu.RLock()
			rep := qf.lastReport
			qf.mu.RUnlock()
			return map[string]any{
				"ate":   rep.CausalBackdoorATE,
				"hv":    rep.NSGA2Hypervolume2D,
				"macro": rep.BayesianMacroPost,
			}, nil
		},
		RenderPage: func(ctx *nexosjs.RenderContext) (string, error) {
			return fmt.Sprintf(
				`<article id="causal-alpha"><h2>Pearl do-Calculus ATE, NSGA-II Pareto &amp; HMM Regimes</h2><p>Backdoor ATE: %v | NSGA-II HV: %v | Macro Posterior: %v</p></article>`,
				ctx.LoaderData["ate"], ctx.LoaderData["hv"], ctx.LoaderData["macro"],
			), nil
		},
	})

	qf.nexosSrv = srv
	return nil
}

// Handler returns the HTTP multiplexer for the Autonomous Quantitative Hedge Fund platform.
func (qf *QuantFundPlatform) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/quant-fund/status", func(w http.ResponseWriter, r *http.Request) {
		qf.mu.RLock()
		rep := qf.lastReport
		qf.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	})
	mux.Handle("/", qf.nexosSrv)
	return mux
}

func main() {
	qf, err := NewQuantFundPlatform()
	if err != nil {
		panic(err)
	}
	r := qf.lastReport
	fmt.Printf("=== RawGo Autonomous Quantitative Hedge Fund & Causal Alpha Platform (%s) ===\n", r.FundID)
	fmt.Printf("[SDE/Options] BS Call=%.4f Put=%.4f (ParityErr=%.2e) | OU Mean=%.3f\n",
		r.BlackScholesCall, r.BlackScholesPut, r.PutCallParityError, r.OUMeanReversion)
	fmt.Printf("[Mechanism]   VCG Welfare=%.1f (Clarke Rev=%.1f) | Myerson=%s (Pay=%.1f) | Bimatrix Nash=%d\n",
		r.VCGSocialWelfare, r.VCGClarkeRevenue, r.MyersonWinnerID, r.MyersonPayment, r.BimatrixNashCount)
	fmt.Printf("[Causal/PGM]  Backdoor ATE=+%.2f (Naive=%.2f, Simpson=%v) | NSGA-II HV=%.2f | HMM Viterbi=%v\n",
		r.CausalBackdoorATE, r.NaiveObservationalDiff, r.SimpsonsReversal, r.NSGA2Hypervolume2D, r.HMMViterbiRegimes)
}
