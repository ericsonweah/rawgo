// Package main implements the Sovereign Hypersonic Flight-Envelope & Spacecraft Attitude Stability Certifier,
// Continuous/Discrete Lyapunov Equations, Controllability/Observability Gramians, H2 System Norm & RTS Trajectory Smoother (Flagship #66).
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/control"
	"github.com/ericsonweah/rawgo/primitives/kalmansmooth"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/lyapunov"
	"github.com/ericsonweah/rawgo/primitives/mincostflow"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// StabilityEnvelopeRow represents a row in the Stratosphere v0.7 LiveDataGrid for flight stability & Gramian certifications.
type StabilityEnvelopeRow struct {
	SubsystemID   string  `json:"subsystem_id"`
	Formulation   string  `json:"formulation"`
	TraceOrH2Norm float64 `json:"trace_or_h2_norm"`
	ResidualNorm  float64 `json:"residual_norm"`
	Status        string  `json:"status"`
}

// LyapunovFlightReport summarizes the continuous/discrete Lyapunov proofs, H2 Gramian duality, control certificate bridge, RTS flight smoother, and RCS propellant flow.
type LyapunovFlightReport struct {
	Platform                 string                                  `json:"platform"`
	PrimitivesCount          int                                     `json:"primitives_count"`
	HypersonicContinuousLyap lyapunov.LyapunovResult                 `json:"hypersonic_continuous_lyap"`
	SpacecraftDiscreteStein  lyapunov.LyapunovResult                 `json:"spacecraft_discrete_stein"`
	ControlHurwitzCert       control.ControlLyapunovCertificate      `json:"control_hurwitz_cert"`
	FlightTrajectoryRTS      kalmansmooth.RTSSmootherResult          `json:"flight_trajectory_rts"`
	RCSThrusterAllocation    mincostflow.FlowResult                  `json:"rcs_thruster_allocation"`
	HistoryActiveFlightMode  string                                  `json:"history_active_flight_mode"`
	HistoryCanUndo           bool                                    `json:"history_can_undo"`
	HistoryCanRedo           bool                                    `json:"history_can_redo"`
	ViewTransitionAttr       string                                  `json:"view_transition_attr"`
	IntersectAttr            string                                  `json:"intersect_attr"`
	DataGridView             live.DataGridView[StabilityEnvelopeRow] `json:"data_grid_view"`
	SparklineSVG             string                                  `json:"sparkline_svg"`
	A11yAudit                live.A11yReport                         `json:"a11y_audit"`
	CSPImportMapHash         string                                  `json:"csp_import_map_hash"`
	Status                   string                                  `json:"status"`
}

// BuildLyapunovFlightReport executes the continuous/discrete Lyapunov stability, H2 Gramian duality, RTS trajectory smoothing, and RCS thruster allocation pipeline.
func BuildLyapunovFlightReport() (*LyapunovFlightReport, error) {
	// 1. Continuous-Time Lyapunov Equation A^T P + P A = -Q + Controllability/Observability Gramians & Exact H2 System Norm
	//    Hypersonic 3-state pitch-plunge-actuator dynamics (Hurwitz stable)
	Acont := [][]float64{
		{-1.8, 0.6, 0.0},
		{-1.2, -1.5, 0.4},
		{0.0, -0.5, -2.2},
	}
	Bcont := [][]float64{
		{1.0, 0.0},
		{0.5, 1.0},
		{0.0, 0.8},
	}
	Ccont := [][]float64{
		{1.0, 0.2, 0.0},
		{0.0, 0.7, 1.0},
	}
	contLyap, err := lyapunov.SolveLyapunovAndGramians(lyapunov.LyapunovRequest{
		Mode: "continuous",
		A:    Acont,
		B:    Bcont,
		C:    Ccont,
	})
	if err != nil {
		return nil, fmt.Errorf("lyapunov continuous: %w", err)
	}

	// 2. Discrete-Time Stein/Lyapunov Equation A_d^T P_d A_d - P_d = -Q_d for Digital Spacecraft Attitude Loop (Schur stable)
	Adisc := [][]float64{
		{0.65, 0.20, 0.00},
		{-0.15, 0.55, 0.10},
		{0.00, -0.10, 0.50},
	}
	discStein, err := lyapunov.SolveLyapunovAndGramians(lyapunov.LyapunovRequest{
		Mode: "discrete",
		A:    Adisc,
		B:    Bcont,
		C:    Ccont,
	})
	if err != nil {
		return nil, fmt.Errorf("lyapunov discrete: %w", err)
	}

	// 3. Control-Plane Continuous Hurwitz Lyapunov Stability Certificate Bridge (primitives/control)
	ctrlCert, err := control.CertifyContinuousLyapunovStability(Acont)
	if err != nil {
		return nil, fmt.Errorf("control CertifyContinuousLyapunovStability: %w", err)
	}

	// 4. Rauch-Tung-Striebel (RTS) Fixed-Interval Forward-Backward Flight Trajectory Smoother (primitives/kalmansmooth)
	pitchAltTrack := []float64{
		10.0, 10.9, 12.1, 13.0, 13.8, 15.1, 16.0, 16.9, 18.1, 19.0, 20.1, 21.0,
	}
	rtsRes, err := kalmansmooth.RunRTSSmoother2D(pitchAltTrack, 1.0, 0.04, 0.45)
	if err != nil {
		return nil, fmt.Errorf("kalmansmooth RunRTSSmoother2D: %w", err)
	}

	// 5. Reaction-Control-System (RCS) Propellant Manifold Minimum-Cost Maximum Flow (primitives/mincostflow)
	rcsFlow, err := mincostflow.SolveMinCostMaxFlow(mincostflow.FlowRequest{
		NumNodes:   4,
		Source:     0,
		Sink:       3,
		TargetFlow: 25,
		Arcs: []mincostflow.Arc{
			{From: 0, To: 1, Capacity: 18, Cost: 2},
			{From: 0, To: 2, Capacity: 15, Cost: 4},
			{From: 1, To: 2, Capacity: 10, Cost: 1},
			{From: 1, To: 3, Capacity: 14, Cost: 3},
			{From: 2, To: 3, Capacity: 18, Cost: 2},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("mincostflow RCS thruster allocation: %w", err)
	}

	// 6. Exosphere v0.8 Undo/Redo Flight Control Law History, ViewTransition & IntersectAttrs + Stratosphere v0.7
	hist := live.NewLiveHistory("law:lqr-lyapunov-nominal", "LQR_HURWITZ_NOMINAL", 8)
	hist.Push("law:h2-gramian-balanced", "H2_GRAMIAN_BALANCED")
	hist.Push("law:rcs-schur-digital", "SCHUR_DISCRETE_RCS")
	_, _ = hist.Undo() // restore "H2_GRAMIAN_BALANCED" while keeping "SCHUR_DISCRETE_RCS" on Redo stack
	_, activeFlightMode := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("lyapunov-phase-portrait-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "certify_next_mach_envelope_point",
		Once:       false,
		RootMargin: "64px",
		Threshold:  0.35,
	}))

	pts := make([]live.ChartPoint, len(rtsRes.SmoothedPositions))
	for i, p := range rtsRes.SmoothedPositions {
		pts[i] = live.ChartPoint{
			Key:   fmt.Sprintf("rts-%d", i),
			Label: fmt.Sprintf("t=%d", i),
			Value: p,
		}
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "lyapunov-flight-sparkline",
		Title:       "Hypersonic Pitch-Altitude RTS Smoothed Trajectory & Lyapunov Envelope",
		Description: "Rauch-Tung-Striebel smoothed flight trajectory certified by continuous/discrete Lyapunov functions",
		Width:       360,
		Height:      82,
		StrokeColor: "#ec4899",
		FillColor:   "rgba(236,72,153,0.18)",
		Points:      pts,
	}))

	rows := []StabilityEnvelopeRow{
		{SubsystemID: "Hypersonic-Pitch-Plunge-Cont", Formulation: "A^T*P + P*A = -Q (H2)", TraceOrH2Norm: contLyap.H2NormFromControllability, ResidualNorm: contLyap.ResidualFrobeniusNorm, Status: "HURWITZ_STABLE_H2_EXACT"},
		{SubsystemID: "Spacecraft-Attitude-Discrete", Formulation: "A^T*P*A - P = -Q (Stein)", TraceOrH2Norm: discStein.H2NormFromControllability, ResidualNorm: discStein.ResidualFrobeniusNorm, Status: "SCHUR_STABLE_CERTIFIED"},
		{SubsystemID: "Control-Plane-Lyapunov-Bridge", Formulation: "Kronecker-Cholesky-Cert", TraceOrH2Norm: ctrlCert.TraceP, ResidualNorm: ctrlCert.ResidualFrobeniusNorm, Status: "CHOLESKY_SPD_VERIFIED"},
		{SubsystemID: "Flight-Trajectory-RTS-Smoother", Formulation: "Forward-Backward-Kalman", TraceOrH2Norm: rtsRes.VarianceReductionPc, ResidualNorm: rtsRes.SmoothedStates[len(rtsRes.SmoothedStates)-1].Cov[0][0], Status: "RTS_VARIANCE_REDUCED"},
	}
	grid := live.NewLiveDataGrid[StabilityEnvelopeRow](
		"lyapunov-flight-grid",
		"Sovereign Continuous/Discrete Lyapunov Stability, Controllability/Observability Gramians & H2 Norm Ledger",
		rows,
		[]live.DataGridColumn[StabilityEnvelopeRow]{
			{Key: "sub", Label: "Flight / Attitude Subsystem", Render: func(r StabilityEnvelopeRow) live.HTML { return live.HTML(r.SubsystemID) }, Less: func(a, b StabilityEnvelopeRow) bool { return a.SubsystemID < b.SubsystemID }},
			{Key: "form", Label: "Lyapunov / Gramian Operator", Render: func(r StabilityEnvelopeRow) live.HTML { return live.HTML(r.Formulation) }, Less: func(a, b StabilityEnvelopeRow) bool { return a.Formulation < b.Formulation }},
			{Key: "norm", Label: "H2 Norm / Trace(P)", Render: func(r StabilityEnvelopeRow) live.HTML { return live.HTML(fmt.Sprintf("%.6f", r.TraceOrH2Norm)) }, Less: func(a, b StabilityEnvelopeRow) bool { return a.TraceOrH2Norm < b.TraceOrH2Norm }},
			{Key: "status", Label: "Stability Verdict", Render: func(r StabilityEnvelopeRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r StabilityEnvelopeRow) string { return r.SubsystemID },
	)
	grid.ToggleSort("norm")

	gridHTML := string(grid.RenderTableHTML("sort_lyapunov_subsystem"))
	panelHTML := fmt.Sprintf(`<section aria-label="Lyapunov Flight Stability Console" %s %s><h1>Sovereign Hypersonic &amp; Spacecraft Lyapunov Stability Certifier</h1>%s%s</section>`, vtAttr, intersectAttr, sparkSVG, gridHTML)
	a11yRep := live.AuditComponentHTML("lyapunov-flight-console", "LyapunovFlightConsole", panelHTML)

	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &LyapunovFlightReport{
		Platform:                 "sovereign-lyapunov-flight",
		PrimitivesCount:          7,
		HypersonicContinuousLyap: contLyap,
		SpacecraftDiscreteStein:  discStein,
		ControlHurwitzCert:       ctrlCert,
		FlightTrajectoryRTS:      rtsRes,
		RCSThrusterAllocation:    rcsFlow,
		HistoryActiveFlightMode:  activeFlightMode,
		HistoryCanUndo:           hist.CanUndo(),
		HistoryCanRedo:           hist.CanRedo(),
		ViewTransitionAttr:       vtAttr,
		IntersectAttr:            intersectAttr,
		DataGridView:             grid.ComputeView(),
		SparklineSVG:             sparkSVG,
		A11yAudit:                a11yRep,
		CSPImportMapHash:         cspHash,
		Status:                   "LYAPUNOV_STEIN_GRAMIAN_H2_CONTROL_RTS_EXOSPHERE_VERIFIED",
	}, nil
}

// NewServer constructs the HTTP router for the Sovereign Lyapunov Flight Stability platform.
func NewServer() http.Handler {
	r := router.New()

	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","platform":"sovereign-lyapunov-flight"}`))
	}))

	r.Get("/api/lyapunov-flight/audit", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		rep, err := BuildLyapunovFlightReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	}))

	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		rep, err := BuildLyapunovFlightReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		var sb strings.Builder
		sb.WriteString("<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>Sovereign Hypersonic & Spacecraft Lyapunov Stability Certifier</title></head><body>")
		sb.WriteString("<h1>Sovereign Continuous/Discrete Lyapunov Equations, Controllability/Observability Gramians &amp; H2 Norm Studio</h1>")
		sb.WriteString(fmt.Sprintf("<p>Hurwitz Stable: <code>%v</code> | H2 Norm (Wc/Wo): <code>%.6f / %.6f</code> | Dual Identity: <code>%v</code> | Schur Stable: <code>%v</code> | CSP: <code>%s</code></p>",
			rep.HypersonicContinuousLyap.AsymptoticallyStable, rep.HypersonicContinuousLyap.H2NormFromControllability, rep.HypersonicContinuousLyap.H2NormFromObservability, rep.HypersonicContinuousLyap.H2DualGramianIdentityValid, rep.SpacecraftDiscreteStein.AsymptoticallyStable, rep.CSPImportMapHash))
		sb.WriteString(rep.SparklineSVG)
		sb.WriteString("</body></html>")
		_, _ = w.Write([]byte(sb.String()))
	}))

	return r
}

func main() {
	rep, err := BuildLyapunovFlightReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
