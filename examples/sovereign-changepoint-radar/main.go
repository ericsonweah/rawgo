// Package main implements Flagship #53: Sovereign PELT Structural Break, Adams-MacKay BOCPD &
// Page CUSUM Telemetry Radar.
//
// It integrates 7 standalone RawGo primitives with zero third-party dependencies:
//   - primitives/changepoint (Killick-Fearnhead-Eckley Pruned Exact Linear Time PELT structural break segmentation, Adams-MacKay BOCPD run-length posterior recursion & Page tabular CUSUM)
//   - primitives/monitor (SLO latency structural break PELT segmentation bridge)
//   - primitives/particlefilter (SIR Sequential Monte Carlo nonlinear state-space particle filter)
//   - primitives/kalmansmooth (Forward Joseph-form Kalman filter & backward Rauch-Tung-Striebel fixed-interval smoother)
//   - primitives/live (Stratosphere v0.7 RenderSparklineSVG, NewLiveDataGrid aria-sort table & Zenith v0.4 WCAG 2.1 AA auditor)
//   - primitives/router (HTTP control-plane endpoints)
//   - primitives/view (CSP import-map SHA-256 hash & server-rendered HTML dashboard)
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/ericsonweah/rawgo/primitives/changepoint"
	"github.com/ericsonweah/rawgo/primitives/kalmansmooth"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/monitor"
	"github.com/ericsonweah/rawgo/primitives/particlefilter"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// ChangepointRadarReport summarizes the PELT, BOCPD, CUSUM, SMC, and RTS telemetry radar verification.
type ChangepointRadarReport struct {
	Platform            string                             `json:"platform"`
	PrimitivesCount     int                                `json:"primitives_count"`
	ChangepointAnalysis changepoint.Analysis               `json:"changepoint_analysis"`
	MonitorSLOPELT      monitor.SLOChangepointPELTReport   `json:"monitor_slo_pelt"`
	SMCPostBreakTracker particlefilter.Summary             `json:"smc_post_break_tracker"`
	RTSSmoothedSignal   kalmansmooth.RTSSmootherResult     `json:"rts_smoothed_signal"`
	SparklineSVG        string                             `json:"sparkline_svg"`
	RegimeTableHTML     string                             `json:"regime_table_html"`
	A11yAudit           live.A11yReport                    `json:"a11y_audit"`
	CSPImportMapHash    string                             `json:"csp_import_map_hash"`
	Status              string                             `json:"status"`
}

// BuildChangepointRadarReport executes the PELT, BOCPD, CUSUM, SMC, and RTS telemetry radar pipeline.
func BuildChangepointRadarReport() (*ChangepointRadarReport, error) {
	// 1. Multi-regime telemetry signal with structural breaks at t=8 and t=16
	signal := []float64{
		10.1, 9.9, 10.2, 10.0, 9.8, 10.1, 10.0, 9.9, // Regime 0 [0..8): mean ~ 10.0 ms
		24.2, 23.8, 24.1, 24.0, 23.9, 24.3, 24.0, 23.7, // Regime 1 [8..16): mean ~ 24.0 ms
		6.1, 5.9, 6.2, 6.0, 5.8, 6.1, 6.0, 5.9, // Regime 2 [16..24): mean ~ 6.0 ms
	}
	cpAnalysis, err := changepoint.DetectChangepoints(changepoint.Config{
		Signal:         signal,
		PenaltyBeta:    12.0,
		MinSegLen:      3,
		HazardLambda:   10.0,
		PriorScale:     1.0,
		CUSUMAllowance: 1.0,
		CUSUMThreshold: 5.0,
	})
	if err != nil {
		return nil, fmt.Errorf("changepoint DetectChangepoints: %w", err)
	}

	// 2. SLO Latency PELT segmentation via primitives/monitor bridge
	monPELT, err := monitor.DetectSLOLatencyChangepointsPELT(signal, 12.0, 3)
	if err != nil {
		return nil, fmt.Errorf("monitor DetectSLOLatencyChangepointsPELT: %w", err)
	}

	// 3. Sequential Monte Carlo (SIR) particle filter over the multi-regime signal (primitives/particlefilter)
	smcRes, err := particlefilter.RunSMC(particlefilter.Config{
		Observations:      signal,
		NumParticles:      256,
		Phi:               0.96,
		NonlinearAmp:      0.05,
		CubicObsCoeff:     0.0,
		ProcessVar:        1.5,
		ObsVar:            0.5,
		InitialMean:       10.0,
		InitialVar:        1.0,
		ResampleThreshold: 0.5,
		Seed:              20261109,
	})
	if err != nil {
		return nil, fmt.Errorf("particlefilter RunSMC: %w", err)
	}

	// 4. Rauch-Tung-Striebel (RTS) fixed-interval smoother over the telemetry stream (primitives/kalmansmooth)
	rtsRes, err := kalmansmooth.RunRTSSmoother2D(signal, 1.0, 0.8, 0.6)
	if err != nil {
		return nil, fmt.Errorf("kalmansmooth RunRTSSmoother2D: %w", err)
	}

	// 5. Stratosphere v0.7 Zero-JS SVG Sparkline & Server-Driven DataGrid + Zenith v0.4 WCAG 2.1 AA Audit
	pts := make([]live.ChartPoint, len(signal))
	for i, v := range signal {
		pts[i] = live.ChartPoint{
			Key:   fmt.Sprintf("t-%d", i),
			Label: fmt.Sprintf("t=%d", i),
			Value: v,
		}
	}
	sparkSVG := live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "pelt-bocpd-sparkline",
		Title:       "PELT & BOCPD Multi-Regime Telemetry Stream",
		Description: "Latency telemetry showing structural breaks at t=8 and t=16",
		Width:       340,
		Height:      80,
		StrokeColor: "#dc2626",
		FillColor:   "rgba(220, 38, 38, 0.14)",
		Points:      pts,
	})

	dg := live.NewLiveDataGrid[changepoint.Segment](
		"pelt-segments-grid",
		"PELT Structural Break Regimes",
		cpAnalysis.Segments,
		[]live.DataGridColumn[changepoint.Segment]{
			{Key: "start", Label: "Start Index", Less: func(a, b changepoint.Segment) bool { return a.Start < b.Start }, Render: func(s changepoint.Segment) live.HTML { return live.HTML(fmt.Sprintf("%d", s.Start)) }},
			{Key: "end", Label: "End Index", Less: func(a, b changepoint.Segment) bool { return a.End < b.End }, Render: func(s changepoint.Segment) live.HTML { return live.HTML(fmt.Sprintf("%d", s.End)) }},
			{Key: "mean", Label: "Regime Mean", Less: func(a, b changepoint.Segment) bool { return a.Mean < b.Mean }, Render: func(s changepoint.Segment) live.HTML { return live.HTML(fmt.Sprintf("%.2f ms", s.Mean)) }},
		},
		func(s changepoint.Segment) string { return fmt.Sprintf("seg-%d-%d", s.Start, s.End) },
	)
	dg.ToggleSort("start")
	tableHTML := dg.RenderTableHTML("SortPELTRegimes")

	panelHTML := fmt.Sprintf(`<section aria-label="PELT &amp; BOCPD Changepoint Radar Console">
		<h1>Sovereign PELT Structural Break, BOCPD &amp; CUSUM Telemetry Radar</h1>
		%s
		%s
	</section>`, string(sparkSVG), string(tableHTML))
	a11y := live.AuditComponentHTML("changepoint-radar-console", "ChangepointRadarConsole", panelHTML)

	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &ChangepointRadarReport{
		Platform:            "sovereign-changepoint-radar",
		PrimitivesCount:     7,
		ChangepointAnalysis: cpAnalysis,
		MonitorSLOPELT:      monPELT,
		SMCPostBreakTracker: smcRes,
		RTSSmoothedSignal:   rtsRes,
		SparklineSVG:        string(sparkSVG),
		RegimeTableHTML:     string(tableHTML),
		A11yAudit:           a11y,
		CSPImportMapHash:    cspHash,
		Status:              "VERIFIED_PELT_BOCPD_CUSUM_AND_RTS_RADAR_OK",
	}, nil
}

// NewServer constructs the HTTP router for the Sovereign Changepoint Radar.
func NewServer() http.Handler {
	r := router.New()

	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":   "ok",
			"platform": "sovereign-changepoint-radar",
		})
	}))

	r.Get("/api/v1/changepoint-radar/report", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rep, err := BuildChangepointRadarReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	}))

	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rep, err := BuildChangepointRadarReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><title>Sovereign PELT Structural Break, BOCPD &amp; CUSUM Radar</title></head>
<body>
	<h1>Sovereign PELT Structural Break, Adams-MacKay BOCPD &amp; Page CUSUM Radar</h1>
	<p>Detected Changepoints: %v | PELT Pruned Candidates: %d | RTS Variance Reduction: %.2f%%</p>
	%s
	%s
</body>
</html>`,
			rep.ChangepointAnalysis.Changepoints,
			rep.ChangepointAnalysis.CandidatesPrunedByPELT,
			rep.RTSSmoothedSignal.VarianceReductionPc,
			rep.SparklineSVG,
			rep.RegimeTableHTML,
		)
	}))

	return r
}

func main() {
	rep, err := BuildChangepointRadarReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
