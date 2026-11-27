package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync/atomic"

	scicomppack "github.com/ericsonweah/rawgo/mvc/packs/scicomp"
	"github.com/ericsonweah/rawgo/primitives/infogeo"
	"github.com/ericsonweah/rawgo/primitives/sim"
	"github.com/ericsonweah/rawgo/primitives/symplectic"
	"github.com/ericsonweah/rawgo/primitives/tensor"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

// SciCompManager coordinates Differentiable Scientific Computing (Forward Dual/HyperDual,
// Implicit-Adjoint LinearSolve & CholeskyLogDet), Checkpointed Pontryagin ODE Adjoints,
// Pure-Go Hoffman-Gelman NUTS/HMC Bayesian Calibration, Benettin QR Symplectic Lyapunov Chaos
// Diagnostics, and Riemannian Information Geometry under App.CPUBudget admission control in RawGo MVC.
type SciCompManager struct {
	app                 *App
	pack                *scicomppack.Pack
	nutsRuns            atomic.Uint64
	adjointRun          atomic.Uint64
	lyapRuns            atomic.Uint64
	infoGeoRuns         atomic.Uint64
	hjbIsaacsRuns       atomic.Uint64
	decHodgeRuns        atomic.Uint64
	sheafJKOKoopmanRuns atomic.Uint64
}

func (m *SciCompManager) RunBayesianLinearNUTS(ctx context.Context, req scicomppack.BayesianLinearNUTSRequest) (*sim.MCMCResult, error) {
	res, err := m.pack.RunBayesianLinearNUTS(ctx, req)
	if err == nil {
		m.nutsRuns.Add(1)
	}
	return res, err
}

func (m *SciCompManager) RunLotkaVolterraAdjoint(ctx context.Context, req scicomppack.LotkaVolterraAdjointRequest) (*sim.ODEAdjointResult, error) {
	res, err := m.pack.RunLotkaVolterraAdjoint(ctx, req)
	if err == nil {
		m.adjointRun.Add(1)
	}
	return res, err
}

func (m *SciCompManager) RunSymplecticLyapunov(ctx context.Context, req symplectic.LyapunovRequest) (*symplectic.LyapunovSpectrumResult, error) {
	res, err := m.pack.RunSymplecticLyapunov(ctx, req)
	if err == nil {
		m.lyapRuns.Add(1)
	}
	return res, err
}

func (m *SciCompManager) RunGPMarginalGrad(ctx context.Context, req scicomppack.GPMarginalGradRequest) (*scicomppack.GPMarginalGradResult, error) {
	return m.pack.RunGPMarginalGrad(ctx, req)
}

func (m *SciCompManager) RunInformationGeometryDiagnostics(ctx context.Context, req scicomppack.InfoGeoDiagnosticsRequest) (*scicomppack.InfoGeoDiagnosticsResult, error) {
	res, err := m.pack.RunInformationGeometryDiagnostics(ctx, req)
	if err == nil {
		m.infoGeoRuns.Add(1)
	}
	return res, err
}

func (m *SciCompManager) RunViscosityHJBAndIsaacsDiagnostics(ctx context.Context, req scicomppack.HJBIsaacsDiagnosticsRequest) (*scicomppack.HJBIsaacsDiagnosticsResult, error) {
	res, err := m.pack.RunViscosityHJBAndIsaacsDiagnostics(ctx, req)
	if err == nil {
		m.hjbIsaacsRuns.Add(1)
	}
	return res, err
}

func (m *SciCompManager) RunDECHodgeAndMeanFieldDiagnostics(ctx context.Context, req scicomppack.DECHodgeAndMFGRequest) (*scicomppack.DECHodgeAndMFGResult, error) {
	res, err := m.pack.RunDECHodgeAndMeanFieldDiagnostics(ctx, req)
	if err == nil {
		m.decHodgeRuns.Add(1)
	}
	return res, err
}

func (m *SciCompManager) RunSheafJKOKoopmanDiagnostics(ctx context.Context, req scicomppack.SheafJKOKoopmanRequest) (*scicomppack.SheafJKOKoopmanResult, error) {
	res, err := m.pack.RunSheafJKOKoopmanDiagnostics(ctx, req)
	if err == nil {
		m.sheafJKOKoopmanRuns.Add(1)
	}
	return res, err
}

func writeMVCSciCompErr(w http.ResponseWriter, err error) {
	if errors.Is(err, rawunified.ErrCPUExecutionOverloaded) {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	http.Error(w, err.Error(), http.StatusUnprocessableEntity)
}

func (a *App) configureSciCompIntegration() error {
	p := scicomppack.New()
	if a.CPUBudget != nil {
		p.CPUBudget = a.CPUBudget
	}
	mgr := &SciCompManager{app: a, pack: p}
	a.SciComp = mgr

	a.Router.Post("/api/scicomp/nuts", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req scicomppack.BayesianLinearNUTSRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := mgr.RunBayesianLinearNUTS(r.Context(), req)
		if err != nil {
			writeMVCSciCompErr(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Post("/api/scicomp/adjoint", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req scicomppack.LotkaVolterraAdjointRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := mgr.RunLotkaVolterraAdjoint(r.Context(), req)
		if err != nil {
			writeMVCSciCompErr(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Post("/api/scicomp/lyapunov", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req symplectic.LyapunovRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := mgr.RunSymplecticLyapunov(r.Context(), req)
		if err != nil {
			writeMVCSciCompErr(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Post("/api/scicomp/gp-grad", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req scicomppack.GPMarginalGradRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := mgr.RunGPMarginalGrad(r.Context(), req)
		if err != nil {
			writeMVCSciCompErr(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Post("/api/scicomp/infogeo", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req scicomppack.InfoGeoDiagnosticsRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		res, err := mgr.RunInformationGeometryDiagnostics(r.Context(), req)
		if err != nil {
			writeMVCSciCompErr(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Post("/api/scicomp/hjb-isaacs", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req scicomppack.HJBIsaacsDiagnosticsRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		res, err := mgr.RunViscosityHJBAndIsaacsDiagnostics(r.Context(), req)
		if err != nil {
			writeMVCSciCompErr(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Post("/api/scicomp/dec-hodge-mfg", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req scicomppack.DECHodgeAndMFGRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		res, err := mgr.RunDECHodgeAndMeanFieldDiagnostics(r.Context(), req)
		if err != nil {
			writeMVCSciCompErr(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Post("/api/scicomp/sheaf-jko-koopman", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req scicomppack.SheafJKOKoopmanRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		res, err := mgr.RunSheafJKOKoopmanDiagnostics(r.Context(), req)
		if err != nil {
			writeMVCSciCompErr(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/scicomp/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _, hess, hdErr := tensor.HyperDualHessian(func(v []tensor.HyperDual) tensor.HyperDual {
			return v[0].Exp().Mul(v[1].Cos())
		}, []float64{0.5, 0.3})
		kq0, kp0 := symplectic.BuildEccentricKeplerBenchmark()
		vRes, vErr := symplectic.PropagateVariationalTangentMap(symplectic.VariationalRequest{
			System: "kepler", Method: "yoshida4", Q0: kq0, P0: kp0, StepSize: 0.01, Steps: 50,
		})
		pyth, pErr := infogeo.VerifyAmariLegendrePythagoreanSimplex(
			[]float64{0.50, 0.30, 0.20},
			[]float64{0.20, 0.35, 0.45},
			[]float64{1.0, 2.0, 4.0},
		)
		hjbCheck, hjbErr := p.RunViscosityHJBAndIsaacsDiagnostics(r.Context(), scicomppack.HJBIsaacsDiagnosticsRequest{GridSize: 13, ControlAngles: 16})
		decCheck, decErr := p.RunDECHodgeAndMeanFieldDiagnostics(r.Context(), scicomppack.DECHodgeAndMFGRequest{AnnulusRadial: 2, AnnulusAngular: 8, MFGGridNx: 20, MFGStepsNt: 16})
		sjkCheck, sjkErr := p.RunSheafJKOKoopmanDiagnostics(r.Context(), scicomppack.SheafJKOKoopmanRequest{SheafCycleNodes: 4, JKOSupportGrid: 11, JKOSteps: 10, KoopmanHorizonSteps: 15})
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem":                   "differentiable_scicomp_pontryagin_nuts_symplectic_infogeo_hjb_dec_sheaf_jko_koopman",
			"nuts_runs":                   mgr.nutsRuns.Load(),
			"adjoint_runs":                mgr.adjointRun.Load(),
			"lyapunov_runs":               mgr.lyapRuns.Load(),
			"infogeo_runs":                mgr.infoGeoRuns.Load(),
			"hjb_isaacs_runs":             mgr.hjbIsaacsRuns.Load(),
			"dec_hodge_mfg_runs":          mgr.decHodgeRuns.Load(),
			"sheaf_jko_koopman_runs":      mgr.sheafJKOKoopmanRuns.Load(),
			"hyperdual_hessian_self_ok":   hdErr == nil && len(hess) == 2,
			"variational_symplectic_ok":   vErr == nil && vRes.SymplecticityVerified && vRes.LiouvilleVerified,
			"infogeo_pythagorean_self_ok": pErr == nil && pyth.PythagoreanTheoremHolds,
			"hjb_isaacs_saddle_self_ok":   hjbErr == nil && hjbCheck.AllCertified,
			"dec_hodge_mfg_self_ok":       decErr == nil && decCheck.AllCertified,
			"sheaf_jko_koopman_self_ok":   sjkErr == nil && sjkCheck.AllCertified,
		})
	}))
	return nil
}
