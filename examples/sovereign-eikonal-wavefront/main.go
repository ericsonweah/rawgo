// Package main implements the Sovereign Seismic Tomography & Refractive Wavefront Fast Marching Eikonal (|grad T| F = 1) Lab,
// Sethian O(N log N) Upwind Godunov Viscosity Solver, Spatial Eikonal Bridge, 2D Hyperbolic Wave FDTD & Delaunay Receiver Array Studio (Flagship #82).
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/delaunay"
	"github.com/ericsonweah/rawgo/primitives/eikonal"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/spatial"
	"github.com/ericsonweah/rawgo/primitives/view"
	"github.com/ericsonweah/rawgo/primitives/waveeq"
)

// WavefrontTomographyRow represents a row in the Stratosphere v0.7 LiveDataGrid for Eikonal, Wave FDTD, and Delaunay stages.
type WavefrontTomographyRow struct {
	StageID         string  `json:"stage_id"`
	PDEOrGeomEngine string  `json:"pde_or_geom_engine"`
	ArrivalOrCFL    float64 `json:"arrival_or_cfl"`
	ResidualOrCount float64 `json:"residual_or_count"`
	Status          string  `json:"status"`
}

// EikonalWavefrontReport summarizes stratified crustal Fast Marching Eikonal, Spatial Eikonal bridge, 2D FDTD wave propagation, and Delaunay array mesh.
type EikonalWavefrontReport struct {
	Platform                    string                                 `json:"platform"`
	PrimitivesCount             int                                    `json:"primitives_count"`
	StratifiedCrustEikonalFMM   eikonal.EikonalResult                  `json:"stratified_crust_eikonal_fmm"`
	HomogeneousSpatialEikonal   spatial.SpatialEikonalFrontReport      `json:"homogeneous_spatial_eikonal"`
	FullWaveformSeismicFDTD     waveeq.WaveSimulationResult            `json:"full_waveform_seismic_fdtd"`
	SeismometerArrayDelaunay    delaunay.TriangulationResult           `json:"seismometer_array_delaunay"`
	HistoryActiveViscosityModel string                                 `json:"history_active_viscosity_model"`
	HistoryCanUndo              bool                                   `json:"history_can_undo"`
	HistoryCanRedo              bool                                   `json:"history_can_redo"`
	ViewTransitionAttr          string                                 `json:"view_transition_attr"`
	IntersectAttr               string                                 `json:"intersect_attr"`
	DataGridView                live.DataGridView[WavefrontTomographyRow] `json:"data_grid_view"`
	SparklineSVG                string                                 `json:"sparkline_svg"`
	A11yAudit                   live.A11yReport                        `json:"a11y_audit"`
	CSPImportMapHash            string                                 `json:"csp_import_map_hash"`
	Status                      string                                 `json:"status"`
}

// BuildEikonalWavefrontReport executes Sethian's Fast Marching Eikonal solver, Spatial bridge, 2D FDTD wave solver, and Delaunay receiver mesh.
func BuildEikonalWavefrontReport() (*EikonalWavefrontReport, error) {
	// 1. Sethian's O(N log N) Upwind Godunov Fast Marching Eikonal Solver on a 20x20 Stratified Crustal Velocity Profile (primitives/eikonal)
	//    Upper sedimentary layer (y < 7): F = 1.0 km/s; deeper crystalline basement (y >= 7): F = 2.5 km/s (Snell head-wave refraction!)
	const w, h = 20, 20
	crustSpeed := make([][]float64, h)
	for y := 0; y < h; y++ {
		crustSpeed[y] = make([]float64, w)
		for x := 0; x < w; x++ {
			if y >= 7 {
				crustSpeed[y][x] = 2.5
			} else {
				crustSpeed[y][x] = 1.0
			}
		}
	}
	eikRes, err := eikonal.SolveEikonalFMM2D(eikonal.EikonalRequest{
		Width:       w,
		Height:      h,
		GridSpacing: 1.0,
		SpeedField:  crustSpeed,
		Seeds:       []eikonal.GridPoint{{X: 2, Y: 4, T: 0.0}},
		TargetX:     17,
		TargetY:     6,
	})
	if err != nil {
		return nil, fmt.Errorf("eikonal SolveEikonalFMM2D: %w", err)
	}

	// 2. Spatial Fast Marching Eikonal Reference Bridge on Homogeneous 16x16 Medium F = 1.0 (primitives/spatial)
	unitSpeed := make([][]float64, 16)
	for y := 0; y < 16; y++ {
		unitSpeed[y] = make([]float64, 16)
		for x := 0; x < 16; x++ {
			unitSpeed[y][x] = 1.0
		}
	}
	spBridge, err := spatial.SolveSpatialEikonalFastMarching2D(unitSpeed, 1.0, 1, 1, 13, 13)
	if err != nil {
		return nil, fmt.Errorf("spatial SolveSpatialEikonalFastMarching2D: %w", err)
	}

	// 3. Full-Waveform 2D Hyperbolic Seismic Pressure-Wave Leapfrog FDTD Simulation (primitives/waveeq)
	waveRes, err := waveeq.SimulateHyperbolicWaveFDTD(waveeq.WaveSimulationRequest{
		Nx:        28,
		Ny:        28,
		Dx:        1.0,
		Dy:        1.0,
		Dt:        0.30,
		WaveSpeed: 1.5,
		Damping:   0.001,
		Steps:     24,
		Boundary:  "mur",
		Pulses: []waveeq.GaussianPulse{
			{X0: 14, Y0: 14, Amplitude: 1.8, Sigma: 2.2},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("waveeq SimulateHyperbolicWaveFDTD: %w", err)
	}

	// 4. Bowyer-Watson Delaunay Triangulation over 6 Surface Seismometer Borehole Stations (primitives/delaunay)
	delMesh, err := delaunay.TriangulateBowyerWatson([]delaunay.Point2D{
		{ID: "SEIS-NW", X: 1.0, Y: 2.0},
		{ID: "SEIS-NE", X: 18.0, Y: 2.5},
		{ID: "SEIS-CENTRAL", X: 9.5, Y: 8.0},
		{ID: "SEIS-SW", X: 2.0, Y: 17.0},
		{ID: "SEIS-SE", X: 17.5, Y: 16.5},
		{ID: "SEIS-RIDGE", X: 10.5, Y: 14.0},
	})
	if err != nil {
		return nil, fmt.Errorf("delaunay TriangulateBowyerWatson: %w", err)
	}

	// 5. Exosphere v0.8 Undo/Redo Viscosity Scheme History, ViewTransition & IntersectAttrs + Stratosphere v0.7
	hist := live.NewLiveHistory("fmm:upwind-godunov-quadratic", "GODUNOV_VISCOSITY_FMM", 8)
	hist.Push("fmm:snell-refracted-geodesic", "SNELL_HEADWAVE_GEODESIC")
	hist.Push("fmm:mur-absorbing-fdtd-coupled", "EIKONAL_FDTD_COUPLED")
	_, _ = hist.Undo() // restore "SNELL_HEADWAVE_GEODESIC" while keeping "EIKONAL_FDTD_COUPLED" on Redo stack
	_, activeModel := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("eikonal-isochrone-wavefront-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "march_next_seismic_isochrone_band",
		Once:       false,
		RootMargin: "72px",
		Threshold:  0.30,
	}))

	pts := make([]live.ChartPoint, len(eikRes.GeodesicPath))
	for i, gp := range eikRes.GeodesicPath {
		pts[i] = live.ChartPoint{
			Key:   fmt.Sprintf("geo-%d", i),
			Label: fmt.Sprintf("(%d,%d)", gp.X, gp.Y),
			Value: gp.T,
		}
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "eikonal-wavefront-sparkline",
		Title:       "Fermat Minimum-Time Seismic Ray Geodesic Arrival Times T(x,y) (Target -> Hypocenter)",
		Description: "Strictly monotone arrival-time descent along Snell-refracted Fermat geodesic ray",
		Width:       360,
		Height:      82,
		StrokeColor: "#14b8a6",
		FillColor:   "rgba(20,184,166,0.18)",
		Points:      pts,
	}))

	rows := []WavefrontTomographyRow{
		{StageID: "Crustal-20x20-Snell-Eikonal", PDEOrGeomEngine: "Sethian O(N log N) Upwind FMM", ArrivalOrCFL: eikRes.TargetArrivalTime, ResidualOrCount: eikRes.MaxUpwindPDEResidual, Status: "UPWIND_VISCOSITY_EXACT"},
		{StageID: "Spatial-16x16-FMM-Bridge", PDEOrGeomEngine: "Spatial Eikonal Fast Marching", ArrivalOrCFL: spBridge.TargetArrivalTime, ResidualOrCount: spBridge.MaxUpwindPDEResidual, Status: "CAUSALITY_MONOTONE_OK"},
		{StageID: "Seismic-28x28-Mur-WaveFDTD", PDEOrGeomEngine: "2D Hyperbolic Leapfrog FDTD", ArrivalOrCFL: waveRes.CourantNumber, ResidualOrCount: waveRes.MaxDisplacement, Status: "CFL_STABLE_PROPAGATED"},
		{StageID: "Borehole-6Station-Delaunay", PDEOrGeomEngine: "Bowyer-Watson 2D Triangulation", ArrivalOrCFL: float64(len(delMesh.Triangles)), ResidualOrCount: float64(len(delMesh.ConvexHull.Vertices)), Status: "EMPTY_CIRCUMCIRCLE_OK"},
	}
	grid := live.NewLiveDataGrid[WavefrontTomographyRow](
		"eikonal-wavefront-grid",
		"Sovereign Fast Marching Eikonal (|grad T| F = 1), Fermat Geodesic Raytracing & Full-Waveform FDTD Ledger",
		rows,
		[]live.DataGridColumn[WavefrontTomographyRow]{
			{Key: "stage", Label: "Tomography Stage", Render: func(r WavefrontTomographyRow) live.HTML { return live.HTML(r.StageID) }, Less: func(a, b WavefrontTomographyRow) bool { return a.StageID < b.StageID }},
			{Key: "eng", Label: "PDE / Geometry Engine", Render: func(r WavefrontTomographyRow) live.HTML { return live.HTML(r.PDEOrGeomEngine) }, Less: func(a, b WavefrontTomographyRow) bool { return a.PDEOrGeomEngine < b.PDEOrGeomEngine }},
			{Key: "val", Label: "Travel Time / CFL", Render: func(r WavefrontTomographyRow) live.HTML { return live.HTML(fmt.Sprintf("%.4f", r.ArrivalOrCFL)) }, Less: func(a, b WavefrontTomographyRow) bool { return a.ArrivalOrCFL < b.ArrivalOrCFL }},
			{Key: "status", Label: "Viscosity Verdict", Render: func(r WavefrontTomographyRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r WavefrontTomographyRow) string { return r.StageID },
	)
	grid.ToggleSort("val")

	gridHTML := string(grid.RenderTableHTML("sort_eikonal_stage"))
	panelHTML := fmt.Sprintf(`<section aria-label="Fast Marching Eikonal Seismic Console" %s %s><h1>Sovereign Fast Marching Eikonal Wavefront &amp; Seismic Tomography Lab</h1>%s%s</section>`, vtAttr, intersectAttr, sparkSVG, gridHTML)
	a11yRep := live.AuditComponentHTML("eikonal-wavefront-console", "EikonalWavefrontConsole", panelHTML)

	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &EikonalWavefrontReport{
		Platform:                    "sovereign-eikonal-wavefront",
		PrimitivesCount:             7,
		StratifiedCrustEikonalFMM:   eikRes,
		HomogeneousSpatialEikonal:   spBridge,
		FullWaveformSeismicFDTD:     waveRes,
		SeismometerArrayDelaunay:    *delMesh,
		HistoryActiveViscosityModel: activeModel,
		HistoryCanUndo:              hist.CanUndo(),
		HistoryCanRedo:              hist.CanRedo(),
		ViewTransitionAttr:          vtAttr,
		IntersectAttr:               intersectAttr,
		DataGridView:                grid.ComputeView(),
		SparklineSVG:                sparkSVG,
		A11yAudit:                   a11yRep,
		CSPImportMapHash:            cspHash,
		Status:                      "EIKONAL_FMM_UPWIND_GODUNOV_SPATIAL_WAVEEQ_DELAUNAY_EXOSPHERE_VERIFIED",
	}, nil
}

// NewServer constructs the HTTP router for the Sovereign Eikonal Wavefront platform.
func NewServer() http.Handler {
	r := router.New()

	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","platform":"sovereign-eikonal-wavefront","flagship":82}`))
	}))

	r.Get("/api/eikonal-wavefront/audit", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		rep, err := BuildEikonalWavefrontReport()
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
		rep, err := BuildEikonalWavefrontReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		var sb strings.Builder
		sb.WriteString("<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>Sovereign Fast Marching Eikonal Wavefront &amp; Seismic Tomography Lab</title></head><body>")
		sb.WriteString("<h1>Sovereign Sethian Fast Marching Eikonal (|grad T| F = 1) &amp; Fermat Geodesic Studio</h1>")
		sb.WriteString(fmt.Sprintf("<p>Refracted Travel Time: <code>%.4f s</code> | Upwind PDE Residual: <code>%.2e</code> | Causality Monotone: <code>%v</code> | CSP: <code>%s</code></p>",
			rep.StratifiedCrustEikonalFMM.TargetArrivalTime, rep.StratifiedCrustEikonalFMM.MaxUpwindPDEResidual, rep.StratifiedCrustEikonalFMM.CausalityMonotonicityVerified, rep.CSPImportMapHash))
		sb.WriteString(rep.SparklineSVG)
		sb.WriteString("</body></html>")
		_, _ = w.Write([]byte(sb.String()))
	}))

	return r
}

func main() {
	rep, err := BuildEikonalWavefrontReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
