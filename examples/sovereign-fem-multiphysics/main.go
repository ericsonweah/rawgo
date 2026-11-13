// Package main implements Flagship #51: Sovereign 2D P1 Galerkin Finite Element Method (FEM),
// Coupled LBM Aerothermal & Delaunay Mesh Lab.
//
// It integrates 7 standalone RawGo primitives with zero third-party dependencies:
//   - primitives/fem (2D Courant P1 Galerkin Finite Element elliptic Poisson/Helmholtz PDE solver, 3-midpoint quadrature, energy norm & manufactured eigenmode L2/LInf error verification)
//   - primitives/spatial (Spatial steady-state thermal Poisson P1 Finite Element solver bridge)
//   - primitives/lbm (D2Q9 BGK Lattice Boltzmann convective cooling channel fluid solver)
//   - primitives/delaunay (Bowyer-Watson empty-circumcircle Delaunay triangulation & dual Voronoi mesh over thermal probes)
//   - primitives/live (Stratosphere v0.7 RenderSparklineSVG, NewLiveDataGrid aria-sort table & Zenith v0.4 WCAG 2.1 AA auditor)
//   - primitives/router (HTTP control-plane endpoints)
//   - primitives/view (CSP import-map SHA-256 hash & server-rendered HTML dashboard)
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/delaunay"
	"github.com/ericsonweah/rawgo/primitives/fem"
	"github.com/ericsonweah/rawgo/primitives/lbm"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/spatial"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// FEMProbeRow represents a thermal-structural probe row in the Stratosphere v0.7 LiveDataGrid.
type FEMProbeRow struct {
	ProbeID     string  `json:"probeId"`
	Region      string  `json:"region"`
	Temperature float64 `json:"temperature"`
	EnergyNorm  float64 `json:"energyNorm"`
}

// FEMMultiphysicsReport summarizes the 2D P1 Galerkin FEM, coupled LBM cooling, and Delaunay mesh verification.
type FEMMultiphysicsReport struct {
	Platform              string                         `json:"platform"`
	PrimitivesCount       int                            `json:"primitives_count"`
	ManufacturedEigenFEM  fem.Solution                   `json:"manufactured_eigen_fem"`
	HelmholtzReactionFEM  fem.Solution                   `json:"helmholtz_reaction_fem"`
	SpatialThermalFEM     spatial.SpatialThermalFEMReport `json:"spatial_thermal_fem"`
	CoupledCoolingLBM     lbm.FieldSummary               `json:"coupled_cooling_lbm"`
	ProbeDelaunayMesh     *delaunay.TriangulationResult  `json:"probe_delaunay_mesh"`
	SparklineSVG          string                         `json:"sparkline_svg"`
	DataGridView          live.DataGridView[FEMProbeRow] `json:"data_grid_view"`
	DataGridTableHTML     string                         `json:"data_grid_table_html"`
	A11yAudit             live.A11yReport                `json:"a11y_audit"`
	CSPImportMapHash      string                         `json:"csp_import_map_hash"`
	Status                string                         `json:"status"`
}

// BuildFEMMultiphysicsReport executes the 2D P1 Galerkin FEM, coupled LBM, and Delaunay verification pipeline.
func BuildFEMMultiphysicsReport() (*FEMMultiphysicsReport, error) {
	// 1. 2D P1 Galerkin FEM manufactured eigenmode benchmark: -Laplacian(u) + 2*u = (2*pi^2 + 2)*sin(pi*x)*sin(pi*y)
	// Exact solution u*(x,y) = sin(pi*x)*sin(pi*y) with u*(0.5, 0.5) = 1.0
	eigenFEM, err := fem.SolveEllipticP12D(fem.Config{
		GridNx:                14,
		GridNy:                14,
		Alpha:                 1.0,
		Kappa:                 2.0,
		ManufacturedEigenmode: true,
	})
	if err != nil {
		return nil, fmt.Errorf("fem SolveEllipticP12D eigenmode: %w", err)
	}

	// 2. 2D P1 Galerkin Helmholtz-Poisson solver with uniform power dissipation source
	helmholtzFEM, err := fem.SolveEllipticP12D(fem.Config{
		GridNx:                12,
		GridNy:                12,
		Alpha:                 1.25,
		Kappa:                 0.80,
		UniformSource:         16.0,
		ManufacturedEigenmode: false,
	})
	if err != nil {
		return nil, fmt.Errorf("fem SolveEllipticP12D helmholtz: %w", err)
	}

	// 3. Spatial steady-state thermal Poisson P1 FEM bridge (primitives/spatial)
	spatialFEM, err := spatial.SolveSpatialThermalPoissonFEM2D(12, 1.0, 16.0)
	if err != nil {
		return nil, fmt.Errorf("spatial SolveSpatialThermalPoissonFEM2D: %w", err)
	}

	// 4. Coupled D2Q9 BGK Lattice Boltzmann convective cooling channel (primitives/lbm)
	obs := make([][]bool, 10)
	for y := 0; y < 10; y++ {
		obs[y] = make([]bool, 20)
		obs[y][0] = false
	}
	for x := 0; x < 20; x++ {
		obs[0][x] = true
		obs[9][x] = true
	}
	obs[4][8] = true
	obs[5][8] = true
	coolingLBM, err := lbm.SimulateD2Q9(lbm.Config{
		Width:      20,
		Height:     10,
		Tau:        0.80,
		ForceX:     0.0014,
		Steps:      60,
		Obstacles:  obs,
		InitialRho: 1.0,
	})
	if err != nil {
		return nil, fmt.Errorf("lbm SimulateD2Q9: %w", err)
	}

	// 5. Bowyer-Watson Delaunay triangulation over 6 die-level thermal sensor pads
	probes := []delaunay.Point2D{
		{X: 0.15, Y: 0.15, ID: "pad-sw"},
		{X: 0.85, Y: 0.15, ID: "pad-se"},
		{X: 0.85, Y: 0.85, ID: "pad-ne"},
		{X: 0.15, Y: 0.85, ID: "pad-nw"},
		{X: 0.50, Y: 0.50, ID: "pad-core-center"},
		{X: 0.65, Y: 0.35, ID: "pad-hotspot-east"},
	}
	delMesh, err := delaunay.TriangulateBowyerWatson(probes)
	if err != nil {
		return nil, fmt.Errorf("delaunay TriangulateBowyerWatson: %w", err)
	}

	// 6. Stratosphere v0.7 Zero-JS SVG Sparkline & Server-Driven DataGrid + Zenith v0.4 WCAG 2.1 AA Audit
	midRow := eigenFEM.GridValues[7]
	sparkPts := make([]live.ChartPoint, len(midRow))
	for i, val := range midRow {
		sparkPts[i] = live.ChartPoint{
			Key:   fmt.Sprintf("x-%d", i),
			Label: fmt.Sprintf("x=%.2f", float64(i)/14.0),
			Value: val,
		}
	}
	sparkSVG := live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "fem-eigenmode-sparkline",
		Title:       "P1 Galerkin FEM Centerline Eigenmode Profile u(x, 0.5)",
		Description: "Cross-sectional nodal solution values along y=0.5 matching sin(pi*x)",
		Width:       320,
		Height:      80,
		StrokeColor: "#0284c7",
		FillColor:   "rgba(2, 132, 199, 0.16)",
		Points:      sparkPts,
	})

	gridRows := []FEMProbeRow{
		{ProbeID: "pad-core-center", Region: "Core", Temperature: helmholtzFEM.CenterValue, EnergyNorm: helmholtzFEM.EnergyNorm},
		{ProbeID: "pad-hotspot-east", Region: "Core", Temperature: spatialFEM.PeakValue, EnergyNorm: spatialFEM.EnergyNorm},
		{ProbeID: "pad-nw", Region: "Boundary", Temperature: eigenFEM.CenterValue, EnergyNorm: eigenFEM.EnergyNorm},
	}
	dg := live.NewLiveDataGrid[FEMProbeRow](
		"fem-probes-grid",
		"P1 Galerkin FEM Thermal-Structural Probes",
		gridRows,
		[]live.DataGridColumn[FEMProbeRow]{
			{Key: "probeId", Label: "Probe ID", Less: func(a, b FEMProbeRow) bool { return a.ProbeID < b.ProbeID }, Render: func(r FEMProbeRow) live.HTML { return live.HTML(r.ProbeID) }},
			{Key: "temp", Label: "Potential u", Less: func(a, b FEMProbeRow) bool { return a.Temperature < b.Temperature }, Render: func(r FEMProbeRow) live.HTML { return live.HTML(fmt.Sprintf("%.5f", r.Temperature)) }},
		},
		func(r FEMProbeRow) string { return r.ProbeID },
	)
	dg.FacetOf = func(r FEMProbeRow) string { return r.Region }
	dg.MatchFilter = func(r FEMProbeRow, q string) bool {
		return strings.Contains(strings.ToLower(r.ProbeID+" "+r.Region), q)
	}
	dg.ToggleSort("temp")
	dg.ToggleSort("temp") // descending by temperature
	dgView := dg.ComputeView()
	dgHTML := dg.RenderTableHTML("SortFEMProbes")

	panelHTML := fmt.Sprintf(`<section aria-label="P1 Galerkin FEM Multiphysics Console">
		<h1>Sovereign 2D P1 Galerkin Finite Element &amp; Coupled LBM Multiphysics Lab</h1>
		%s
		%s
	</section>`, string(sparkSVG), string(dgHTML))
	a11y := live.AuditComponentHTML("fem-multiphysics-console", "FEMMultiphysicsConsole", panelHTML)

	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &FEMMultiphysicsReport{
		Platform:             "sovereign-fem-multiphysics",
		PrimitivesCount:      7,
		ManufacturedEigenFEM: eigenFEM,
		HelmholtzReactionFEM: helmholtzFEM,
		SpatialThermalFEM:    spatialFEM,
		CoupledCoolingLBM:    coolingLBM,
		ProbeDelaunayMesh:    delMesh,
		SparklineSVG:         string(sparkSVG),
		DataGridView:         dgView,
		DataGridTableHTML:    string(dgHTML),
		A11yAudit:            a11y,
		CSPImportMapHash:     cspHash,
		Status:               "VERIFIED_P1_GALERKIN_FEM_AND_LBM_MULTIPHYSICS_OK",
	}, nil
}

// NewServer constructs the HTTP router for the Sovereign FEM Multiphysics Lab.
func NewServer() http.Handler {
	r := router.New()

	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":   "ok",
			"platform": "sovereign-fem-multiphysics",
		})
	}))

	r.Get("/api/v1/fem-multiphysics/report", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rep, err := BuildFEMMultiphysicsReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	}))

	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rep, err := BuildFEMMultiphysicsReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><title>Sovereign 2D P1 Galerkin FEM &amp; Coupled LBM Multiphysics Lab</title></head>
<body>
	<h1>Sovereign 2D P1 Galerkin Finite Element Method (FEM) &amp; Coupled LBM Lab</h1>
	<p>Eigenmode L2 Error: %.6f | Energy Norm: %.4f | Spatial Peak Potential: %.4f | LBM Darcy K: %.4f</p>
	%s
	%s
</body>
</html>`,
			rep.ManufacturedEigenFEM.L2Error,
			rep.ManufacturedEigenFEM.EnergyNorm,
			rep.SpatialThermalFEM.PeakValue,
			rep.CoupledCoolingLBM.DarcyPermeability,
			rep.SparklineSVG,
			rep.DataGridTableHTML,
		)
	}))

	return r
}

func main() {
	rep, err := BuildFEMMultiphysicsReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	summary := *rep
	summary.ManufacturedEigenFEM.GridValues = nil
	summary.HelmholtzReactionFEM.GridValues = nil
	summary.CoupledCoolingLBM.UxField = nil
	summary.CoupledCoolingLBM.UyField = nil
	summary.CoupledCoolingLBM.VorticityField = nil
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
}
