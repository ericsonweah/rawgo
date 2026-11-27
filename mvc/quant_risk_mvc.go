package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	commercepack "github.com/ericsonweah/rawgo/mvc/packs/commerce"
	"github.com/ericsonweah/rawgo/primitives/copula"
	"github.com/ericsonweah/rawgo/primitives/fem"
	"github.com/ericsonweah/rawgo/primitives/mehrotra"
	"github.com/ericsonweah/rawgo/primitives/ot"
	"github.com/ericsonweah/rawgo/primitives/sde"
	"github.com/ericsonweah/rawgo/primitives/sinkhorn"
	"github.com/ericsonweah/rawgo/primitives/tda"
)

// QuantRiskManager coordinates Continuous-Time Quantitative Finance (Heston COS / QE / Merton / LSM),
// Wasserstein Distributionally Robust CVaR, Multi-Desk Wasserstein Regime Barycenters (exact Network
// Simplex + pure log-domain Sinkhorn), EVT + Kupiec/Christoffersen Regulatory Backtesting,
// Student-t Copulas, and Exact math/big.Rat -> int64 Minor-Unit Ledger Collateral Holds in RawGo MVC.
type QuantRiskManager struct {
	app                   *App
	marginHolds           atomic.Uint64
	acExecutions          atomic.Uint64
	barycenterHolds       atomic.Uint64
	topologicalHolds      atomic.Uint64
	hodgeSOSHolds         atomic.Uint64
	sheafLasserreJKOHolds atomic.Uint64
}

func (m *QuantRiskManager) EvaluateMarginAndPostHold(req commercepack.QuantMarginHoldRequest) (commercepack.QuantMarginHoldResult, error) {
	res, err := commercepack.EvaluateQuantPortfolioMarginAndPostHold(m.app.Ledger.Engine, req)
	if err == nil {
		m.marginHolds.Add(1)
	}
	return res, err
}

func (m *QuantRiskManager) ExecuteAlmgrenChrissSchedule(req commercepack.AlmgrenChrissLedgerScheduleRequest) (commercepack.AlmgrenChrissLedgerScheduleResult, error) {
	res, err := commercepack.ExecuteAlmgrenChrissLedgerSchedule(m.app.Ledger.Engine, req)
	if err == nil {
		m.acExecutions.Add(1)
	}
	return res, err
}

func (m *QuantRiskManager) EvaluateRegimeBarycenterHold(req commercepack.RegimeBarycenterMarginRequest) (commercepack.RegimeBarycenterMarginResult, error) {
	res, err := commercepack.EvaluateRegimeWassersteinBarycenterMarginHold(m.app.Ledger.Engine, req)
	if err == nil {
		m.barycenterHolds.Add(1)
	}
	return res, err
}

func (m *QuantRiskManager) EvaluateTopologicalRegimeHold(req commercepack.TopologicalRegimeMarginRequest) (commercepack.TopologicalRegimeMarginResult, error) {
	res, err := commercepack.EvaluateTopologicalCrashRegimeMarginHold(m.app.Ledger.Engine, req)
	if err == nil {
		m.topologicalHolds.Add(1)
	}
	return res, err
}

func (m *QuantRiskManager) EvaluateHodgeSOSMarginHold(req commercepack.HodgeSOSMarginRequest) (commercepack.HodgeSOSMarginResult, error) {
	res, err := commercepack.EvaluateHodgeArbitrageAndSOSMarginHold(m.app.Ledger.Engine, req)
	if err == nil {
		m.hodgeSOSHolds.Add(1)
	}
	return res, err
}

func (m *QuantRiskManager) EvaluateSheafLasserreJKOMarginHold(req commercepack.SheafLasserreJKOMarginRequest) (commercepack.SheafLasserreJKOMarginResult, error) {
	res, err := commercepack.EvaluateSheafLasserreJKOMarginHold(m.app.Ledger.Engine, req)
	if err == nil {
		m.sheafLasserreJKOHolds.Add(1)
	}
	return res, err
}

func (a *App) configureQuantRiskIntegration() error {
	mgr := &QuantRiskManager{app: a}
	a.QuantRisk = mgr

	a.Router.Post("/api/quant-risk/margin-hold", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req commercepack.QuantMarginHoldRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := mgr.EvaluateMarginAndPostHold(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Post("/api/quant-risk/almgren-chriss", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req commercepack.AlmgrenChrissLedgerScheduleRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := mgr.ExecuteAlmgrenChrissSchedule(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Post("/api/quant-risk/regime-barycenter-hold", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req commercepack.RegimeBarycenterMarginRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := mgr.EvaluateRegimeBarycenterHold(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Post("/api/quant-risk/topological-regime-hold", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req commercepack.TopologicalRegimeMarginRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := mgr.EvaluateTopologicalRegimeHold(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Post("/api/quant-risk/hodge-sos-margin-hold", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req commercepack.HodgeSOSMarginRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := mgr.EvaluateHodgeSOSMarginHold(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Post("/api/quant-risk/sheaf-lasserre-jko-hold", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req commercepack.SheafLasserreJKOMarginRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := mgr.EvaluateSheafLasserreJKOMarginHold(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/quant-risk/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hRes, hErr := sde.PriceHestonCOS(sde.HestonParams{
			Spot: 100, Strike: 100, Rate: 0.03, Maturity: 1.0,
			V0: 0.04, Kappa: 2.0, Theta: 0.04, Xi: 0.30, Rho: -0.70,
		}, 256)
		mRes, mErr := mehrotra.SolveCorrelatedMarkowitzQP(mehrotra.BuildCorrelatedMarkowitzBenchmark())
		lam, cErr := copula.EvalStudentTTailDependence(0.65, 4.0)
		cost3 := [][]float64{{0, 1, 4}, {1, 0, 1}, {4, 1, 0}}
		bRes, bErr := sinkhorn.ComputeLogStabilizedBarycenter(
			[][]float64{{0.8, 0.15, 0.05}, {0.05, 0.15, 0.8}},
			[]float64{0.5, 0.5},
			cost3,
			0.02,
			250,
			1e-9,
		)
		kRes, kErr := ot.SolveExactKantorovichOT([]float64{0.8, 0.15, 0.05}, []float64{0.05, 0.15, 0.8}, cost3)
		octaPH, tdaErr := tda.ComputePersistentHomologyUpToDim(
			[][]float64{{1, 0, 0}, {-1, 0, 0}, {0, 1, 0}, {0, -1, 0}, {0, 0, 1}, {0, 0, -1}},
			2,
			2.1,
			1.6,
		)
		fxRep, fxErr := fem.AnalyzeFXTopologicalArbitrage(
			[]string{"USD", "EUR", "JPY", "CHF"},
			nil,
			map[[2]int]float64{{0, 1}: 0.02, {1, 2}: 0.02, {2, 3}: 0.02, {3, 0}: 0.02},
			nil,
		)
		sosCheck, sosErr := mehrotra.MinimizeUnivariatePolynomialSOS(mehrotra.UnivariateSOSRequest{
			Coeffs: []float64{5.0, 2.0, -3.0, 0.0, 1.0},
		})
		mobiusSheaf, mobErr := tda.NewTwistedSignCycleSheaf(4, 3)
		var mobCohom tda.SheafCohomologyReport
		if mobErr == nil {
			mobiusSheaf.Edges = append(mobiusSheaf.Edges, tda.SheafEdge{
				U:            0,
				V:            2,
				StalkDim:     1,
				RestrictionU: [][]float64{{1.0}},
				RestrictionV: [][]float64{{1.0}},
			})
			mobCohom, mobErr = tda.ComputeSheafCohomology(mobiusSheaf, 1e-9)
		}
		lassCheck, lassErr := mehrotra.SolveLasserreMomentHierarchy(mehrotra.LasserreHierarchyRequest{
			Objective: mehrotra.MultivariatePoly{
				NumVars: 2,
				Terms: []mehrotra.MultiMonomialTerm{
					{Exponents: []int{0, 0}, Coeff: 1.50},
					{Exponents: []int{1, 0}, Coeff: -2.0},
					{Exponents: []int{0, 1}, Coeff: 1.0},
					{Exponents: []int{2, 0}, Coeff: 1.0},
					{Exponents: []int{0, 2}, Coeff: 1.0},
				},
			},
			Order: 1,
		})
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem":                              "quant_risk_dro_barycenter_tda_sheaf_hodge_lasserre_jko_evt_copula_ledger_bridge",
			"margin_holds_posted":                    mgr.marginHolds.Load(),
			"almgren_chriss_executions":              mgr.acExecutions.Load(),
			"regime_barycenter_holds":                mgr.barycenterHolds.Load(),
			"topological_regime_holds":               mgr.topologicalHolds.Load(),
			"hodge_sos_holds":                        mgr.hodgeSOSHolds.Load(),
			"sheaf_lasserre_jko_holds":               mgr.sheafLasserreJKOHolds.Load(),
			"heston_cos_self_test_ok":                hErr == nil && hRes.CallPrice > 5.0 && hRes.PutCallParityError < 1e-10,
			"markowitz_qp_self_test_ok":              mErr == nil && mRes.SolverCertificate.StrongDualityZeroGapVerified,
			"student_t_tail_self_test_ok":            cErr == nil && lam > 0.30,
			"wasserstein_barycenter_self_test_ok":    bErr == nil && bRes.UnderflowFreeVerified && kErr == nil && kRes.ZeroDualityGapVerified,
			"topological_h2_bottleneck_self_test_ok": tdaErr == nil && octaPH.EulerPoincareVerified && octaPH.BettiAtProbeScale[2] == 1,
			"hodge_sos_arbitrage_self_test_ok":       fxErr == nil && fxRep.Betti1 == 1 && fxRep.HasGlobalTopologicalArbitrage && sosErr == nil && sosCheck.SOSCertificateVerified,
			"sheaf_lasserre_jko_self_test_ok":        mobErr == nil && mobCohom.DimH0 == 0 && mobCohom.DimH1 == 1 && lassErr == nil && lassCheck.GlobalOptimalityCertified,
		})
	}))
	return nil
}
