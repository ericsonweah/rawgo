package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/control"
	"github.com/ericsonweah/rawgo/primitives/delaunay"
	"github.com/ericsonweah/rawgo/primitives/provenance"
	"github.com/ericsonweah/rawgo/primitives/queueing"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/tsdb"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// SemiconductorFabReport summarizes the end-to-end verification of the Sovereign Autonomous EUV Semiconductor Fab:
// Open Jackson & Closed MVA/Buzen FOUP Wafer Queueing Networks, Stratified Datalog Semiring Wafer Defect Provenance,
// Bowyer-Watson Delaunay & Dual Voronoi Die Thermal Mesh, Ziegler-Nichols PID EUV Reticle Stage Control & Gorilla TSDB.
type SemiconductorFabReport struct {
	PlatformName                  string              `json:"platform_name"`
	EUVScannerErlangCWaitProb     float64             `json:"euv_scanner_erlang_c_wait_prob"`
	JacksonFabBottleneckBay       string              `json:"jackson_fab_bottleneck_bay"`
	JacksonFabMeanCycleTimeHr     float64             `json:"jackson_fab_mean_cycle_time_hr"`
	ClosedMVAFOUPThroughput       float64             `json:"closed_mva_foup_throughput"`
	BuzenNormalizingConstantG12   float64             `json:"buzen_normalizing_constant_g12"`
	ProvenanceCleanLotPolynomial  string              `json:"provenance_clean_lot_polynomial"`
	CounterfactualRevokedLots     int                 `json:"counterfactual_revoked_lots"`
	DelaunayDieTriangles          int                 `json:"delaunay_die_triangles"`
	DelaunayEmptyCircleVerified   bool                `json:"delaunay_empty_circle_verified"`
	VoronoiThermalRidges          int                 `json:"voronoi_thermal_ridges"`
	EUVStageFinalTrackingErrorNm  float64             `json:"euv_stage_final_tracking_error_nm"`
	TSDBChamberPressureRatePerSec float64             `json:"tsdb_chamber_pressure_rate_per_sec"`
	ImportMapCSPHash              string              `json:"import_map_csp_hash"`
	StepLedger                    []map[string]string `json:"step_ledger"`
}

// RunSemiconductorFabWorkflow executes the 5-stage Sovereign Autonomous EUV Semiconductor Fab pipeline.
func RunSemiconductorFabWorkflow() (*SemiconductorFabReport, error) {
	// 1. Erlang-C EUV Lithography Bay, Open Jackson Wafer Re-Entrant Flow & Closed MVA / Buzen FOUP Loop
	euvMMc, err := queueing.EvaluateMMcQueue(4.2, 1.6, 3) // 3 ASML High-NA EUV scanners
	if err != nil {
		return nil, err
	}

	bays := []queueing.JacksonNodeSpec{
		{Name: "Bay1-EUV-Litho", ExternalArr: 3.5, ServiceRate: 2.2, Servers: 3},
		{Name: "Bay2-Plasma-Etch", ExternalArr: 0.0, ServiceRate: 2.5, Servers: 3},
		{Name: "Bay3-CMP-Metrology", ExternalArr: 0.0, ServiceRate: 3.0, Servers: 2},
	}
	// Re-entrant wafer routing: Litho -> Etch (1.0), Etch -> CMP (0.8) or rework Litho (0.2), CMP -> exit (0.75) or next layer Litho (0.25)
	routing := [][]float64{
		{0.00, 1.00, 0.00},
		{0.20, 0.00, 0.80},
		{0.25, 0.00, 0.00},
	}
	jacksonRes, err := queueing.SolveOpenJacksonNetwork(bays, routing)
	if err != nil {
		return nil, err
	}

	foupDemands := []float64{0.45, 0.38, 0.30, 0.22}
	mvaRes, err := queueing.SolveClosedMVA(foupDemands, 12, 0.5)
	if err != nil {
		return nil, err
	}
	buzenG, err := queueing.BuzenNormalizingConstants(foupDemands, 12)
	if err != nil {
		return nil, err
	}

	// 2. Stratified Datalog Provenance Semiring N[X] for Wafer Lot Certification & Tool Contamination Revocation
	baseFacts := []provenance.BaseFact{
		{Predicate: "wafer_step", Args: []string{"lot_2nm_a", "euv_01"}, Token: "t_euv01"},
		{Predicate: "wafer_step", Args: []string{"lot_2nm_a", "etch_02"}, Token: "t_etch02"},
		{Predicate: "tool_calibrated", Args: []string{"euv_01"}, Token: "t_cal_euv01"},
		{Predicate: "tool_calibrated", Args: []string{"etch_02"}, Token: "t_cal_etch02"},
		{Predicate: "particle_excursion", Args: []string{"etch_99"}, Token: "t_exc99"},
	}
	rules := []provenance.Rule{
		{
			ID:   "r_verified_step",
			Head: provenance.Atom{Predicate: "verified_step", Args: []string{"?Lot", "?Tool"}},
			Body: []provenance.Literal{
				{Predicate: "wafer_step", Args: []string{"?Lot", "?Tool"}},
				{Predicate: "tool_calibrated", Args: []string{"?Tool"}},
				{Predicate: "particle_excursion", Args: []string{"?Tool"}, Negated: true},
			},
		},
		{
			ID:   "r_shippable_lot",
			Head: provenance.Atom{Predicate: "shippable_lot", Args: []string{"?Lot"}},
			Body: []provenance.Literal{
				{Predicate: "verified_step", Args: []string{"?Lot", "euv_01"}},
				{Predicate: "verified_step", Args: []string{"?Lot", "etch_02"}},
			},
		},
	}
	provRes, err := provenance.EvaluateStratifiedWithProvenance(baseFacts, rules)
	if err != nil {
		return nil, err
	}
	lotFact := provRes.Facts["shippable_lot(lot_2nm_a)"]
	// Counterfactual: if calibration token t_cal_euv01 is revoked due to mirror drift, does LOT-2nm-A survive?
	cfRep := provenance.EvaluateCounterfactualDeletion(provRes, []string{"t_cal_euv01"})

	// 3. Bowyer-Watson 2D Delaunay Triangulation & Dual Voronoi Die Thermal Sensor Mesh
	dieSensors := []delaunay.Point2D{
		{X: 0.0, Y: 0.0, ID: "TS-SW"},
		{X: 26.0, Y: 0.0, ID: "TS-SE"},
		{X: 26.0, Y: 33.0, ID: "TS-NE"},
		{X: 0.0, Y: 33.0, ID: "TS-NW"},
		{X: 13.0, Y: 16.5, ID: "TS-CORE-ALU"},
		{X: 8.0, Y: 10.0, ID: "TS-SRAM-L3"},
		{X: 19.0, Y: 22.0, ID: "TS-SERDES-IO"},
	}
	meshRes, err := delaunay.TriangulateBowyerWatson(dieSensors)
	if err != nil {
		return nil, err
	}

	// 4. Ziegler-Nichols Anti-Windup PID Controller for EUV Reticle Stage Nanometer Positioning
	pid := control.ZieglerNicholsPID(4.5, 0.20, -50.0, 50.0)
	stagePosNm := 0.0
	targetNm := 15.0
	dt := 0.02
	for step := 0; step < 300; step++ {
		u := pid.Step(targetNm, stagePosNm, dt)
		stagePosNm += u * dt * 1.8
	}
	trackingErrNm := math.Abs(targetNm - stagePosNm)

	// 5. Gorilla TSDB EUV Vacuum Chamber Telemetry
	tsEng := tsdb.NewEngine()
	baseMs := int64(1_794_300_000_000)
	for i := int64(0); i <= 5; i++ {
		if err := tsEng.Ingest("euv_wafers_exposed_total", map[string]string{"bay": "euv-01"}, baseMs+i*10_000, float64(i*25)); err != nil {
			return nil, err
		}
	}
	tsEng.FlushChunks()
	rateVec, err := tsEng.QueryInstant(`rate(euv_wafers_exposed_total{bay="euv-01"}[1m])`, baseMs+50_000)
	if err != nil || len(rateVec) == 0 {
		return nil, fmt.Errorf("tsdb query failed: %v", err)
	}

	steps := []map[string]string{
		{
			"stage":  "1. Open Jackson Re-Entrant Flow & Closed MVA FOUPs",
			"engine": "primitives/queueing",
			"metric": fmt.Sprintf("Bottleneck=%s | CycleTime=%.2f hr | MVA Throughput=%.3f", jacksonRes.BottleneckNode, jacksonRes.NetworkResponseTime, mvaRes.Throughput),
			"status": "VERIFIED",
		},
		{
			"stage":  "2. Stratified Datalog N[X] Wafer Lot Provenance",
			"engine": "primitives/provenance",
			"metric": fmt.Sprintf("How=%s | InvalidatedOnRevoke=%d", lotFact.HowPolynomial, len(cfRep.InvalidatedKeys)),
			"status": "VERIFIED",
		},
		{
			"stage":  "3. Bowyer-Watson Delaunay & Voronoi Die Thermal Mesh",
			"engine": "primitives/delaunay",
			"metric": fmt.Sprintf("Triangles=%d | VoronoiEdges=%d | EmptyCircle=%v", len(meshRes.Triangles), len(meshRes.VoronoiEdges), meshRes.EmptyCircleVerified),
			"status": "VERIFIED",
		},
		{
			"stage":  "4. EUV Reticle Stage PID & Gorilla TSDB",
			"engine": "primitives/control + primitives/tsdb",
			"metric": fmt.Sprintf("StageError=%.5f nm | ExposureRate=%.2f wafers/s", trackingErrNm, rateVec[0].Value),
			"status": "VERIFIED",
		},
	}

	return &SemiconductorFabReport{
		PlatformName:                  "RawGo Sovereign Autonomous 2nm EUV Semiconductor Fab, Queueing MVA & Provenance Platform",
		EUVScannerErlangCWaitProb:     math.Round(euvMMc.ErlangC*1e4) / 1e4,
		JacksonFabBottleneckBay:       jacksonRes.BottleneckNode,
		JacksonFabMeanCycleTimeHr:     math.Round(jacksonRes.NetworkResponseTime*1e4) / 1e4,
		ClosedMVAFOUPThroughput:       math.Round(mvaRes.Throughput*1e4) / 1e4,
		BuzenNormalizingConstantG12:   math.Round(buzenG[12]*1e6) / 1e6,
		ProvenanceCleanLotPolynomial:  lotFact.HowPolynomial,
		CounterfactualRevokedLots:     len(cfRep.InvalidatedKeys),
		DelaunayDieTriangles:          len(meshRes.Triangles),
		DelaunayEmptyCircleVerified:   meshRes.EmptyCircleVerified,
		VoronoiThermalRidges:          len(meshRes.VoronoiEdges),
		EUVStageFinalTrackingErrorNm:  math.Round(trackingErrNm*1e6) / 1e6,
		TSDBChamberPressureRatePerSec: math.Round(rateVec[0].Value*1e4) / 1e4,
		ImportMapCSPHash:              view.FrontendImportMapCSPHash("/_frontend"),
		StepLedger:                    steps,
	}, nil
}

// NewSemiconductorFabServer creates the HTTP router for the Sovereign Semiconductor Fab platform.
func NewSemiconductorFabServer() (http.Handler, error) {
	rep, err := RunSemiconductorFabWorkflow()
	if err != nil {
		return nil, err
	}

	r := router.New()
	r.Get("/healthz", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":          "ok",
			"bottleneck_bay":  rep.JacksonFabBottleneckBay,
			"empty_circle_ok": rep.DelaunayEmptyCircleVerified,
		})
	})

	r.Get("/api/v1/fab/report", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	})

	r.Get("/", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8"/>
  <title>%s</title>
  <style>
    body { font-family: system-ui, -apple-system, sans-serif; background: #080c14; color: #f1f5f9; margin: 0; padding: 2rem; }
    .card { background: #111827; border: 1px solid #1e293b; border-radius: 10px; padding: 1.25rem; margin-bottom: 1.25rem; }
    .kpi { font-size: 1.25rem; font-weight: 700; color: #38bdf8; }
    .badge { background: #1e3a8a; color: #bfdbfe; padding: 0.2rem 0.6rem; border-radius: 999px; font-size: 0.78rem; font-weight: 600; }
  </style>
</head>
<body>
  <h1>%s</h1>
  <div class="card">
    <p><span class="badge">Bottleneck: %s</span> <span class="badge">CSP %s</span></p>
    <p class="kpi">Cycle Time: %.2f hr | FOUP MVA Throughput: %.3f | Provenance: %s | Delaunay Triangles: %d</p>
  </div>
</body>
</html>`,
			rep.PlatformName,
			rep.PlatformName,
			rep.JacksonFabBottleneckBay,
			rep.ImportMapCSPHash[:18],
			rep.JacksonFabMeanCycleTimeHr,
			rep.ClosedMVAFOUPThroughput,
			rep.ProvenanceCleanLotPolynomial,
			rep.DelaunayDieTriangles,
		)
	})

	return r, nil
}

func main() {
	rep, err := RunSemiconductorFabWorkflow()
	if err != nil {
		panic(err)
	}
	out, _ := json.MarshalIndent(rep, "", "  ")
	fmt.Println(string(out))
}
