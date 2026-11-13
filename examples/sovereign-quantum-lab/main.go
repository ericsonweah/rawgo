package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/cas"
	"github.com/ericsonweah/rawgo/primitives/egraph"
	"github.com/ericsonweah/rawgo/primitives/nexosjs"
	"github.com/ericsonweah/rawgo/primitives/ode"
	"github.com/ericsonweah/rawgo/primitives/ot"
	"github.com/ericsonweah/rawgo/primitives/quantum"
	"github.com/ericsonweah/rawgo/primitives/tda"
)

// QuantumLabReport summarizes a complete verification pass across all 7 Quantum & Scientific primitives.
type QuantumLabReport struct {
	LabID                    string  `json:"lab_id"`
	GroverTargetState        int     `json:"grover_target_state"`
	GroverProbability        float64 `json:"grover_probability"`
	BellEntanglementEbits    float64 `json:"bell_entanglement_ebits"`
	CHSHCorrelatorS          float64 `json:"chsh_correlator_s"`
	ViolatesLocalRealism     bool    `json:"violates_local_realism"`
	SymbolicDerivAtZero      float64 `json:"symbolic_deriv_at_zero"`
	GroebnerBasisCount       int     `json:"groebner_basis_count"`
	GroebnerEliminationValid bool    `json:"groebner_elimination_valid"`
	EGraphOptimalExpr        string  `json:"egraph_optimal_expr"`
	EGraphOptimalCost        float64 `json:"egraph_optimal_cost"`
	SymplecticMaxEnergyDrift float64 `json:"symplectic_max_energy_drift"`
	StiffODEFinalValue       float64 `json:"stiff_ode_final_value"`
	TDACircleBetti0          int     `json:"tda_circle_betti_0"`
	TDACircleBetti1          int     `json:"tda_circle_betti_1"`
	TDAMaxH1Lifetime         float64 `json:"tda_max_h1_lifetime"`
	SinkhornTransportCost    float64 `json:"sinkhorn_transport_cost"`
	WassersteinBarycenterMid float64 `json:"wasserstein_barycenter_mid"`
	FisherRaoOrthogonalDist  float64 `json:"fisher_rao_orthogonal_dist"`
	NexosEpoch               string  `json:"nexos_epoch"`
}

// QuantumDiscoveryLab coordinates the 7 RawGo primitives for quantum & symbolic scientific discovery.
type QuantumDiscoveryLab struct {
	mu         sync.RWMutex
	labID      string
	nexosSrv   *nexosjs.Server
	lastReport QuantumLabReport
	runCount   int
}

// NewQuantumDiscoveryLab initializes the Sovereign Quantum, Symbolic CAS & Scientific Discovery Lab.
func NewQuantumDiscoveryLab() (*QuantumDiscoveryLab, error) {
	lab := &QuantumDiscoveryLab{
		labID: "QUANTUM-SYMPLECTIC-LAB-01",
	}
	if err := lab.setupNexosRoutes(); err != nil {
		return nil, err
	}
	if _, err := lab.ExecuteDiscoveryCycle(context.Background()); err != nil {
		return nil, err
	}
	return lab, nil
}

// ExecuteDiscoveryCycle runs an end-to-end verification across all 7 Quantum & Scientific primitives.
func (lab *QuantumDiscoveryLab) ExecuteDiscoveryCycle(ctx context.Context) (QuantumLabReport, error) {
	lab.mu.Lock()
	defer lab.mu.Unlock()
	lab.runCount++

	// 1. Quantum Statevector Simulator, Grover's O(sqrt(N)) Search & Bell/CHSH Entanglement (primitives/quantum)
	groverRes, err := quantum.RunGroverSearch(5, 23)
	if err != nil {
		return QuantumLabReport{}, fmt.Errorf("grover search: %w", err)
	}
	chsh := quantum.VerifyCHSHInequality()

	// 2. Symbolic Computer Algebra System, Taylor Series & Buchberger Gröbner Basis (primitives/cas)
	x := cas.Var("x")
	fx := cas.Add(cas.Pow(x, cas.Const(3)), cas.Sin(cas.Mul(cas.Const(2), x)))
	dfx := cas.Diff(fx, "x")
	derivAtZero, err := dfx.Eval(map[string]float64{"x": 0.0})
	if err != nil {
		return QuantumLabReport{}, fmt.Errorf("cas eval: %w", err)
	}

	f1 := cas.NewMultiPoly(2, []cas.Term{
		{Coeff: 1, Exponents: []int{2, 0}},
		{Coeff: 1, Exponents: []int{0, 2}},
		{Coeff: -5, Exponents: []int{0, 0}},
	})
	f2 := cas.NewMultiPoly(2, []cas.Term{
		{Coeff: 1, Exponents: []int{1, 0}},
		{Coeff: -2, Exponents: []int{0, 1}},
	})
	gb, err := cas.ComputeReducedGroebnerBasis([]cas.MultiPoly{f1, f2})
	if err != nil {
		return QuantumLabReport{}, fmt.Errorf("groebner basis: %w", err)
	}
	ySqMinus1 := cas.NewMultiPoly(2, []cas.Term{
		{Coeff: 1, Exponents: []int{0, 2}},
		{Coeff: -1, Exponents: []int{0, 0}},
	})
	elimValid := cas.IdealContains(gb, ySqMinus1)

	// 3. E-Graph Congruence Closure & Equality Saturation AST Extraction (primitives/egraph)
	eg := egraph.NewEGraph()
	parsedExpr, err := egraph.ParseExpr("(+ (* x 2) (- y y))")
	if err != nil {
		return QuantumLabReport{}, fmt.Errorf("egraph parse: %w", err)
	}
	rootClass := eg.AddExpr(parsedExpr)
	eg.Saturate(egraph.StandardAlgebraicRules(), 15, 2000)
	optExpr, optCost := eg.ExtractOptimal(rootClass, egraph.DefaultAlgebraicCost)

	// 4. Symplectic Velocity-Verlet Hamiltonian Integrator & Stiff Backward-Euler ODE (primitives/ode)
	ham := ode.HarmonicOscillatorSystem(1.0, 4.0)
	symp := ode.IntegrateSymplecticVerlet(ham, []float64{1.0}, []float64{0.0}, 0.01, 1500)
	stiffTraj, err := ode.IntegrateBackwardEuler(func(_ float64, y []float64) []float64 {
		return []float64{-1000.0*y[0] + 1000.0*y[1], -1.0 * y[1]}
	}, 0, 1.0, 0.05, []float64{2.0, 1.0})
	if err != nil {
		return QuantumLabReport{}, fmt.Errorf("backward euler: %w", err)
	}
	stiffEnd := stiffTraj.Points[len(stiffTraj.Points)-1].Y[1]

	// 5. Topological Data Analysis: Vietoris-Rips Persistent Homology & Betti Numbers (primitives/tda)
	const nCircle = 12
	circle := make([][]float64, nCircle)
	for i := 0; i < nCircle; i++ {
		theta := 2.0 * math.Pi * float64(i) / float64(nCircle)
		circle[i] = []float64{math.Cos(theta), math.Sin(theta)}
	}
	tdaSummary, err := tda.ComputePersistentHomology(circle, 1, 1.8)
	if err != nil {
		return QuantumLabReport{}, fmt.Errorf("tda persistent homology: %w", err)
	}
	betti := tda.BettiNumbersAtScale(tdaSummary.Intervals, 0.75, 1)

	// 6. Sinkhorn-Knopp Entropic Optimal Transport, Wasserstein Barycenters & Fisher-Rao Geometry (primitives/ot)
	coords := []float64{0, 1, 2, 3, 4}
	costMat := make([][]float64, 5)
	sqCostMat := make([][]float64, 5)
	for i := 0; i < 5; i++ {
		costMat[i] = make([]float64, 5)
		sqCostMat[i] = make([]float64, 5)
		for j := 0; j < 5; j++ {
			d := math.Abs(coords[i] - coords[j])
			costMat[i][j] = d
			sqCostMat[i][j] = d * d
		}
	}
	distA := []float64{1, 0, 0, 0, 0}
	distB := []float64{0, 0, 0, 0, 1}
	sinkRes, err := ot.SinkhornOptimalTransport(distA, distB, costMat, 0.05, 400, 1e-9)
	if err != nil {
		return QuantumLabReport{}, fmt.Errorf("sinkhorn ot: %w", err)
	}
	bary, err := ot.WassersteinBarycenter([][]float64{distA, distB}, []float64{0.5, 0.5}, sqCostMat, 0.15, 250)
	if err != nil {
		return QuantumLabReport{}, fmt.Errorf("wasserstein barycenter: %w", err)
	}
	frDist, _ := ot.FisherRaoGeodesicDistance([]float64{1, 0}, []float64{0, 1})

	report := QuantumLabReport{
		LabID:                    lab.labID,
		GroverTargetState:        groverRes.MostLikelyState,
		GroverProbability:        groverRes.TargetProbability,
		BellEntanglementEbits:    chsh.BellEntanglementEbits,
		CHSHCorrelatorS:          chsh.CorrelatorS,
		ViolatesLocalRealism:     chsh.ViolatesLocalRealism,
		SymbolicDerivAtZero:      derivAtZero,
		GroebnerBasisCount:       len(gb),
		GroebnerEliminationValid: elimValid,
		EGraphOptimalExpr:        optExpr.String(),
		EGraphOptimalCost:        optCost,
		SymplecticMaxEnergyDrift: symp.MaxEnergyDrift,
		StiffODEFinalValue:       stiffEnd,
		TDACircleBetti0:          betti[0],
		TDACircleBetti1:          betti[1],
		TDAMaxH1Lifetime:         tdaSummary.MaxH1Lifetime,
		SinkhornTransportCost:    sinkRes.TransportCost,
		WassersteinBarycenterMid: bary[2],
		FisherRaoOrthogonalDist:  frDist,
		NexosEpoch:               lab.nexosSrv.Recovery().Current().Epoch,
	}
	lab.lastReport = report
	return report, nil
}

func (lab *QuantumDiscoveryLab) setupNexosRoutes() error {
	plan, err := nexosjs.NewApplicationCompiler(nexosjs.CompilerOptions{
		Name:    "rawgo-sovereign-quantum-lab",
		Profile: "production",
		Routes: []nexosjs.RouteSpec{
			{
				ID:         "lab-quantum-circuits",
				Path:       "/labs/:labId/quantum-circuits",
				RenderMode: nexosjs.RenderModeServer,
				Actions: map[string]nexosjs.ActionPolicy{
					"triggerQuantumRun": {
						Guard:          "public",
						Ability:        "public",
						Schema:         map[string]any{"required": []string{}},
						ResponseSchema: map[string]any{"required": []string{"runCount"}},
					},
				},
			},
			{
				ID:         "lab-symbolic-cas",
				Path:       "/labs/:labId/symbolic-cas",
				RenderMode: nexosjs.RenderModeServer,
			},
			{
				ID:         "lab-topological-phase",
				Path:       "/labs/:labId/topological-phase",
				RenderMode: nexosjs.RenderModeServer,
			},
		},
	}).Compile()
	if err != nil {
		return err
	}

	srv, err := nexosjs.NewServer(nexosjs.ServerOptions{
		Manifest:   &plan.Manifest,
		CSRFSecret: []byte("sovereign-quantum-lab-nexos-csrf-secret-2026"),
		PrincipalResolver: func(r *http.Request) *nexosjs.Principal {
			return &nexosjs.Principal{
				ID:        "physicist.lead@rawgo.local",
				TenantID:  "quantum-01",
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
				return fmt.Sprintf(`<div data-nexos-layout="root" class="sovereign-quantum-root"><div data-nexos-layout-outlet="root">%s</div></div>`, childHTML), nil
			},
		},
		{
			ID:             "lab-shell",
			SegmentKey:     "labs/:labId",
			OutletSelector: `[data-nexos-layout-outlet="lab-shell"]`,
			Render: func(ctx *nexosjs.RenderContext, childHTML string) (string, error) {
				labID := nexosjs.EscapeAttribute(ctx.Params["labId"])
				return fmt.Sprintf(
					`<section data-nexos-layout="lab-shell" data-lab-id="%s">`+
						`<header>Sovereign Quantum &amp; Symbolic Discovery Lab [%s] — Epoch %s</header>`+
						`<div data-nexos-layout-outlet="lab-shell">%s</div>`+
						`</section>`,
					labID, labID, nexosjs.EscapeHTML(ctx.Generation.Epoch), childHTML,
				), nil
			},
		},
	}

	srv.BindRoute("lab-quantum-circuits", nexosjs.RouteRuntimeBinding{
		Layouts: sharedLayouts,
		Load: func(ctx *nexosjs.LoaderContext) (map[string]any, error) {
			lab.mu.RLock()
			rep := lab.lastReport
			lab.mu.RUnlock()
			return map[string]any{
				"target": rep.GroverTargetState,
				"prob":   rep.GroverProbability,
				"chshS":  rep.CHSHCorrelatorS,
			}, nil
		},
		RenderPage: func(ctx *nexosjs.RenderContext) (string, error) {
			return fmt.Sprintf(
				`<article id="quantum-circuits"><h2>Grover Search &amp; Bell/CHSH Entanglement</h2><p>Target State: |%v&gt; (P=%v) | CHSH S: %v</p></article>`,
				ctx.LoaderData["target"], ctx.LoaderData["prob"], ctx.LoaderData["chshS"],
			), nil
		},
		Actions: map[string]nexosjs.ActionHandlerFunc{
			"triggerQuantumRun": func(ctx *nexosjs.ActionInvocationContext) (map[string]any, error) {
				lab.mu.Lock()
				lab.runCount++
				rc := lab.runCount
				lab.mu.Unlock()
				return map[string]any{"runCount": rc}, nil
			},
		},
	})

	srv.BindRoute("lab-symbolic-cas", nexosjs.RouteRuntimeBinding{
		Layouts: sharedLayouts,
		Load: func(ctx *nexosjs.LoaderContext) (map[string]any, error) {
			lab.mu.RLock()
			rep := lab.lastReport
			lab.mu.RUnlock()
			return map[string]any{
				"gbCount": rep.GroebnerBasisCount,
				"egraph":  rep.EGraphOptimalExpr,
				"cost":    rep.EGraphOptimalCost,
			}, nil
		},
		RenderPage: func(ctx *nexosjs.RenderContext) (string, error) {
			return fmt.Sprintf(
				`<article id="symbolic-cas"><h2>Buchberger Gröbner Basis &amp; E-Graph Saturation</h2><p>Gröbner Generators: %v | Optimal E-Graph AST: %v (Cost: %v)</p></article>`,
				ctx.LoaderData["gbCount"], ctx.LoaderData["egraph"], ctx.LoaderData["cost"],
			), nil
		},
	})

	srv.BindRoute("lab-topological-phase", nexosjs.RouteRuntimeBinding{
		Layouts: sharedLayouts,
		Load: func(ctx *nexosjs.LoaderContext) (map[string]any, error) {
			lab.mu.RLock()
			rep := lab.lastReport
			lab.mu.RUnlock()
			return map[string]any{
				"drift": rep.SymplecticMaxEnergyDrift,
				"b0":    rep.TDACircleBetti0,
				"b1":    rep.TDACircleBetti1,
				"bary":  rep.WassersteinBarycenterMid,
			}, nil
		},
		RenderPage: func(ctx *nexosjs.RenderContext) (string, error) {
			return fmt.Sprintf(
				`<article id="topological-phase"><h2>Symplectic ODE, Persistent Homology &amp; Optimal Transport</h2><p>Energy Drift: %v | Betti: [%v, %v] | Wasserstein Midpoint Mass: %v</p></article>`,
				ctx.LoaderData["drift"], ctx.LoaderData["b0"], ctx.LoaderData["b1"], ctx.LoaderData["bary"],
			), nil
		},
	})

	lab.nexosSrv = srv
	return nil
}

// Handler returns the HTTP multiplexer for the Sovereign Quantum & Scientific Discovery Lab.
func (lab *QuantumDiscoveryLab) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/quantum-lab/status", func(w http.ResponseWriter, r *http.Request) {
		lab.mu.RLock()
		rep := lab.lastReport
		lab.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	})
	mux.Handle("/", lab.nexosSrv)
	return mux
}

func main() {
	lab, err := NewQuantumDiscoveryLab()
	if err != nil {
		panic(err)
	}
	r := lab.lastReport
	fmt.Printf("=== RawGo Sovereign Quantum, Symbolic CAS & Scientific Discovery Lab (%s) ===\n", r.LabID)
	fmt.Printf("[Quantum]     Grover |%d> (P=%.4f) | Bell Entropy: %.2f ebit | CHSH S=%.6f (Violates Local Realism: %v)\n",
		r.GroverTargetState, r.GroverProbability, r.BellEntanglementEbits, r.CHSHCorrelatorS, r.ViolatesLocalRealism)
	fmt.Printf("[CAS/EGraph]  f'(0)=%.2f | Buchberger Gröbner Basis: %d gens (Elimination Valid: %v) | E-Graph Optimal: %q (cost %.1f)\n",
		r.SymbolicDerivAtZero, r.GroebnerBasisCount, r.GroebnerEliminationValid, r.EGraphOptimalExpr, r.EGraphOptimalCost)
	fmt.Printf("[ODE/TDA/OT]  Symplectic Drift: %.6f | Betti=[%d,%d] (H1=%.3f) | Sinkhorn W1=%.3f | Barycenter Mid=%.3f\n",
		r.SymplecticMaxEnergyDrift, r.TDACircleBetti0, r.TDACircleBetti1, r.TDAMaxH1Lifetime, r.SinkhornTransportCost, r.WassersteinBarycenterMid)
}
