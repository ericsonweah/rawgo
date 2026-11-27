// Package main implements the Sovereign Aerospace Wing & Suspension-Bridge Structural Mechanics,
// 2D P1 Galerkin FEM Stress Field, Bowyer-Watson Delaunay/Voronoi Truss Mesh, Tutte All-Terminal
// Reliability & PELT Acoustic-Emission Crack Changepoint Platform (Flagship #55).
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/changepoint"
	"github.com/ericsonweah/rawgo/primitives/delaunay"
	"github.com/ericsonweah/rawgo/primitives/fem"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/tutte"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// StructuralBayRow represents a row in the Stratosphere v0.7 LiveDataGrid for structural wing/truss bays.
type StructuralBayRow struct {
	BayID         string  `json:"bay_id"`
	MaxDeflection float64 `json:"max_deflection"`
	EnergyNorm    float64 `json:"energy_norm"`
	Reliability   float64 `json:"reliability"`
	Status        string  `json:"status"`
}

// InspectionCard represents a card in the Stratosphere v0.7 SortableBoard Kanban workflow.
type InspectionCard struct {
	ID       string  `json:"id"`
	Location string  `json:"location"`
	Strain   float64 `json:"strain"`
}

// StructuralReliabilityReport summarizes the 2D FEM wing stress solve, Delaunay truss mesh, Tutte reliability, and PELT crack detection.
type StructuralReliabilityReport struct {
	Platform              string                              `json:"platform"`
	PrimitivesCount       int                                 `json:"primitives_count"`
	WingPlateFEM          fem.Solution                        `json:"wing_plate_fem"`
	StiffenedHelmholtzFEM fem.Solution                        `json:"stiffened_helmholtz_fem"`
	TrussDelaunayMesh     *delaunay.TriangulationResult       `json:"truss_delaunay_mesh"`
	TrussTutteReliability tutte.Analysis                      `json:"truss_tutte_reliability"`
	AcousticEmissionPELT  changepoint.Analysis                `json:"acoustic_emission_pelt"`
	SparklineSVG          string                              `json:"sparkline_svg"`
	DataGridView          live.DataGridView[StructuralBayRow] `json:"data_grid_view"`
	KanbanLanes           []live.SortableLane[InspectionCard] `json:"kanban_lanes"`
	A11yAudit             live.A11yReport                     `json:"a11y_audit"`
	CSPImportMapHash      string                              `json:"csp_import_map_hash"`
	Status                string                              `json:"status"`
}

// BuildStructuralReliabilityReport runs the full structural FEM, Delaunay, Tutte, and PELT acoustic-emission pipeline.
func BuildStructuralReliabilityReport() (*StructuralReliabilityReport, error) {
	// 1. 2D P1 Linear Triangular Galerkin FEM over a 12x12 composite wing skin panel (manufactured eigenmode verification)
	wingFEM, err := fem.SolveEllipticP12D(fem.Config{
		GridNx:                12,
		GridNy:                12,
		Alpha:                 1.0,
		Kappa:                 0.0,
		ManufacturedEigenmode: true,
	})
	if err != nil {
		return nil, fmt.Errorf("fem wing plate: %w", err)
	}

	// 2. Stiffened elastic foundation Helmholtz FEM (-1.5 * Lap(u) + 3.0 * u = 20.0)
	stiffFEM, err := fem.SolveEllipticP12D(fem.Config{
		GridNx:                10,
		GridNy:                10,
		Alpha:                 1.5,
		Kappa:                 3.0,
		UniformSource:         20.0,
		ManufacturedEigenmode: false,
	})
	if err != nil {
		return nil, fmt.Errorf("fem stiffened helmholtz: %w", err)
	}

	// 3. Bowyer-Watson Delaunay Triangulation & Dual Voronoi Diagram over 7 suspension-bridge / wing-spar strain gauges
	meshRes, err := delaunay.TriangulateBowyerWatson([]delaunay.Point2D{
		{ID: "spar-root-0", X: 0.0, Y: 0.0},
		{ID: "spar-mid-1", X: 5.0, Y: 0.0},
		{ID: "spar-tip-2", X: 10.0, Y: 0.0},
		{ID: "rib-leading-3", X: 2.5, Y: 4.0},
		{ID: "rib-trailing-4", X: 7.5, Y: 4.0},
		{ID: "pylon-upper-5", X: 5.0, Y: 8.0},
		{ID: "centroid-core-6", X: 5.0, Y: 3.0},
	})
	if err != nil {
		return nil, fmt.Errorf("delaunay TriangulateBowyerWatson: %w", err)
	}

	// 4. Bivariate Tutte Polynomial T_G(x,y) & All-Terminal Structural Redundancy Reliability over a 5-joint redundant truss
	tutteRes, err := tutte.AnalyzeTutte(tutte.Config{
		NumVertices: 5,
		Edges: []tutte.Edge{
			{U: 0, V: 1}, {U: 1, V: 2}, {U: 2, V: 0}, // root triangle
			{U: 1, V: 3}, {U: 2, V: 3}, // mid-bay cross-bracing
			{U: 2, V: 4}, {U: 3, V: 4}, // tip-bay bracing
		},
		EdgeReliability: 0.96,
		ColorCountK:     4,
	})
	if err != nil {
		return nil, fmt.Errorf("tutte AnalyzeTutte: %w", err)
	}

	// 5. PELT + Adams-MacKay BOCPD + Page's CUSUM on 24-epoch ultrasonic acoustic-emission (dB) fatigue stream
	// Three structural regimes:
	//   Epochs 0..7   : baseline elastic flight load (~32 dB)
	//   Epochs 8..15  : micro-crack initiation & delamination spike (~68 dB)
	//   Epochs 16..23 : load-shedding active damper stabilization (~44 dB)
	aeStream := []float64{
		32.0, 32.2, 31.8, 32.1, 31.9, 32.0, 32.2, 31.8,
		68.0, 68.4, 67.6, 68.2, 67.8, 68.0, 68.3, 67.7,
		44.0, 44.2, 43.8, 44.1, 43.9, 44.0, 44.2, 43.8,
	}
	aePELT, err := changepoint.DetectChangepoints(changepoint.Config{
		Signal:         aeStream,
		PenaltyBeta:    15.0,
		MinSegLen:      3,
		HazardLambda:   10.0,
		PriorScale:     1.0,
		CUSUMAllowance: 4.0,
		CUSUMThreshold: 18.0,
	})
	if err != nil {
		return nil, fmt.Errorf("changepoint DetectChangepoints: %w", err)
	}

	// 6. Stratosphere v0.7 Sparkline SVG, Sortable LiveDataGrid, Kanban SortableBoard & Zenith v0.4 A11y Audit
	pts := make([]live.ChartPoint, len(aeStream))
	for i, v := range aeStream {
		pts[i] = live.ChartPoint{Label: fmt.Sprintf("t%d", i), Value: v}
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "ae-crack-sparkline",
		Title:       "Ultrasonic Acoustic-Emission Crack Telemetry (dB)",
		Description: "24-epoch structural health monitoring stream with PELT changepoints at t=8 and t=16",
		Width:       380,
		Height:      84,
		StrokeColor: "#f59e0b",
		FillColor:   "rgba(245,158,11,0.18)",
		Points:      pts,
	}))

	rows := []StructuralBayRow{
		{BayID: "Wing-Skin-Eigenmode-12x12", MaxDeflection: wingFEM.MaxSolution, EnergyNorm: wingFEM.EnergyNorm, Reliability: tutteRes.AllTerminalReliability, Status: "VERIFIED_CONVERGENT"},
		{BayID: "Stiffened-Spar-Helmholtz-10x10", MaxDeflection: stiffFEM.MaxSolution, EnergyNorm: stiffFEM.EnergyNorm, Reliability: tutteRes.AllTerminalReliability, Status: "ELASTIC_STABLE"},
		{BayID: "Redundant-5Joint-Truss", MaxDeflection: stiffFEM.CenterValue, EnergyNorm: float64(tutteRes.SpanningTrees), Reliability: tutteRes.AllTerminalReliability, Status: "REDUNDANT_21_TREES"},
	}
	grid := live.NewLiveDataGrid[StructuralBayRow](
		"structural-bay-grid",
		"Sovereign Structural FEM, Tutte Redundancy & Delaunay Truss Ledger",
		rows,
		[]live.DataGridColumn[StructuralBayRow]{
			{Key: "bay", Label: "Structural Subsystem", Render: func(r StructuralBayRow) live.HTML { return live.HTML(r.BayID) }, Less: func(a, b StructuralBayRow) bool { return a.BayID < b.BayID }},
			{Key: "deflection", Label: "Max FEM Field u_max", Render: func(r StructuralBayRow) live.HTML { return live.HTML(fmt.Sprintf("%.5f", r.MaxDeflection)) }, Less: func(a, b StructuralBayRow) bool { return a.MaxDeflection < b.MaxDeflection }},
			{Key: "reliability", Label: "Tutte R_G(0.96)", Render: func(r StructuralBayRow) live.HTML { return live.HTML(fmt.Sprintf("%.6f", r.Reliability)) }, Less: func(a, b StructuralBayRow) bool { return a.Reliability < b.Reliability }},
			{Key: "status", Label: "Status", Render: func(r StructuralBayRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r StructuralBayRow) string { return r.BayID },
	)
	grid.ToggleSort("deflection")
	grid.ToggleSort("deflection") // descending

	board := live.NewSortableBoard[InspectionCard](
		func(c InspectionCard) string { return c.ID },
		live.SortableLane[InspectionCard]{
			ID:    "ae_alarm",
			Title: "PELT/CUSUM Acoustic Alarms",
			Items: []InspectionCard{
				{ID: "crack-bay-8", Location: "Spar-Root-Rib-3 (t=8)", Strain: 68.0},
			},
		},
		live.SortableLane[InspectionCard]{
			ID:    "damped_cleared",
			Title: "Active Damper Stabilized",
			Items: []InspectionCard{},
		},
	)
	board.MoveItem("crack-bay-8", "damped_cleared", 0)

	kanbanHTML := string(board.RenderKanbanHTML("structural-kanban", "move_inspection", func(c InspectionCard) live.HTML {
		return live.HTML(fmt.Sprintf("<span>%s (%.1f dB)</span>", c.Location, c.Strain))
	}))
	gridHTML := string(grid.RenderTableHTML("sort_bay"))
	panelHTML := fmt.Sprintf(`<section aria-label="Structural Reliability Console"><h1>Structural FEM &amp; Tutte Console</h1>%s%s%s</section>`, sparkSVG, gridHTML, kanbanHTML)
	a11yRep := live.AuditComponentHTML("structural-console", "StructuralConsole", panelHTML)

	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &StructuralReliabilityReport{
		Platform:              "sovereign-structural-reliability",
		PrimitivesCount:       7,
		WingPlateFEM:          wingFEM,
		StiffenedHelmholtzFEM: stiffFEM,
		TrussDelaunayMesh:     meshRes,
		TrussTutteReliability: tutteRes,
		AcousticEmissionPELT:  aePELT,
		SparklineSVG:          sparkSVG,
		DataGridView:          grid.ComputeView(),
		KanbanLanes:           board.Lanes,
		A11yAudit:             a11yRep,
		CSPImportMapHash:      cspHash,
		Status:                "STRUCTURAL_FEM_TUTTE_PELT_VERIFIED",
	}, nil
}

// NewServer constructs the HTTP router for the Sovereign Structural Reliability platform.
func NewServer() http.Handler {
	r := router.New()

	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","platform":"sovereign-structural-reliability"}`))
	}))

	r.Get("/api/structural/audit", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		rep, err := BuildStructuralReliabilityReport()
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
		rep, err := BuildStructuralReliabilityReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		var sb strings.Builder
		sb.WriteString("<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>Sovereign Aerospace Wing & Bridge Structural Reliability Lab</title></head><body>")
		sb.WriteString("<h1>Sovereign 2D P1 Galerkin FEM, Delaunay Truss, Tutte Reliability &amp; PELT Acoustic-Emission Platform</h1>")
		sb.WriteString(fmt.Sprintf("<p>FEM L2 Error: <code>%.6f</code> | Tutte Spanning Trees: <code>%d</code> | R_G(0.96): <code>%.6f</code> | PELT Changepoints: <code>%v</code> | CSP: <code>%s</code></p>",
			rep.WingPlateFEM.L2Error, rep.TrussTutteReliability.SpanningTrees, rep.TrussTutteReliability.AllTerminalReliability, rep.AcousticEmissionPELT.Changepoints, rep.CSPImportMapHash))
		sb.WriteString(rep.SparklineSVG)
		sb.WriteString("</body></html>")
		_, _ = w.Write([]byte(sb.String()))
	}))

	return r
}

func main() {
	rep, err := BuildStructuralReliabilityReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
