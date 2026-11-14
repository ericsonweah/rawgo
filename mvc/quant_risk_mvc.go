package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	commercepack "github.com/ericsonweah/rawgo/mvc/packs/commerce"
	"github.com/ericsonweah/rawgo/primitives/copula"
	"github.com/ericsonweah/rawgo/primitives/mehrotra"
	"github.com/ericsonweah/rawgo/primitives/sde"
)

// QuantRiskManager coordinates Continuous-Time Quantitative Finance (Heston COS / QE / Merton / LSM),
// Wasserstein Distributionally Robust CVaR, EVT + Kupiec/Christoffersen Regulatory Backtesting,
// Student-t Copulas, and Exact math/big.Rat -> int64 Minor-Unit Ledger Collateral Holds in RawGo MVC.
type QuantRiskManager struct {
	app            *App
	marginHolds    atomic.Uint64
	acExecutions   atomic.Uint64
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

	a.Router.Get("/_rawgo/quant-risk/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hRes, hErr := sde.PriceHestonCOS(sde.HestonParams{
			Spot: 100, Strike: 100, Rate: 0.03, Maturity: 1.0,
			V0: 0.04, Kappa: 2.0, Theta: 0.04, Xi: 0.30, Rho: -0.70,
		}, 256)
		mRes, mErr := mehrotra.SolveCorrelatedMarkowitzQP(mehrotra.BuildCorrelatedMarkowitzBenchmark())
		lam, cErr := copula.EvalStudentTTailDependence(0.65, 4.0)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem":                   "quant_risk_dro_evt_copula_ledger_bridge",
			"margin_holds_posted":         mgr.marginHolds.Load(),
			"almgren_chriss_executions":   mgr.acExecutions.Load(),
			"heston_cos_self_test_ok":     hErr == nil && hRes.CallPrice > 5.0 && hRes.PutCallParityError < 1e-10,
			"markowitz_qp_self_test_ok":   mErr == nil && mRes.SolverCertificate.StrongDualityZeroGapVerified,
			"student_t_tail_self_test_ok": cErr == nil && lam > 0.30,
		})
	}))
	return nil
}
