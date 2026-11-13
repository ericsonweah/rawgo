// Package main implements the Sovereign Biomedical EEG/ECG & Sonar Array Blind Source Separation,
// FastICA Negentropy Cocktail-Party Unmixing, DSP Dual-Channel ICA Bridge, PELT Changepoint & Rauch-Tung-Striebel Kalman Smoothing Platform (Flagship #68).
package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/changepoint"
	"github.com/ericsonweah/rawgo/primitives/dsp"
	"github.com/ericsonweah/rawgo/primitives/ica"
	"github.com/ericsonweah/rawgo/primitives/kalmansmooth"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// BioChannelRow represents a row in the Stratosphere v0.7 LiveDataGrid for unmixed biomedical & sonar channels.
type BioChannelRow struct {
	ChannelID  string  `json:"channel_id"`
	Modality   string  `json:"modality"`
	Kurtosis   float64 `json:"kurtosis"`
	AmariIndex float64 `json:"amari_index"`
	Status     string  `json:"status"`
}

// ICABlindSourceReport summarizes the FastICA cocktail-party separation, DSP dual-channel bridge, PELT changepoints, and RTS smoothing.
type ICABlindSourceReport struct {
	Platform                string                            `json:"platform"`
	PrimitivesCount         int                               `json:"primitives_count"`
	BiomedicalFastICA       ica.ICAResult                     `json:"biomedical_fast_ica"`
	DSPDualChannelBridge    dsp.DSPBlindSeparationICAReport   `json:"dsp_dual_channel_bridge"`
	SeizurePELTChangepoints changepoint.Analysis              `json:"seizure_pelt_changepoints"`
	CardiacRTSSmoother      kalmansmooth.RTSSmootherResult    `json:"cardiac_rts_smoother"`
	HistoryActivePreset     string                            `json:"history_active_preset"`
	HistoryCanUndo          bool                              `json:"history_can_undo"`
	HistoryCanRedo          bool                              `json:"history_can_redo"`
	ViewTransitionAttr      string                            `json:"view_transition_attr"`
	IntersectAttr           string                            `json:"intersect_attr"`
	DataGridView            live.DataGridView[BioChannelRow]  `json:"data_grid_view"`
	SparklineSVG            string                            `json:"sparkline_svg"`
	A11yAudit               live.A11yReport                   `json:"a11y_audit"`
	CSPImportMapHash        string                            `json:"csp_import_map_hash"`
	Status                  string                            `json:"status"`
}

// BuildICABlindSourceReport executes the FastICA separation, DSP bridge, PELT changepoint detection, and RTS smoother pipeline.
func BuildICABlindSourceReport() (*ICABlindSourceReport, error) {
	// 1. Generate synthetic Maternal-Fetal ECG / EEG Cocktail-Party sources (n=256 samples)
	const n = 256
	s1 := make([]float64, n)
	s2 := make([]float64, n)
	for t := 0; t < n; t++ {
		phase := float64(t) / float64(n)
		// Source 1: Super-Gaussian spiky maternal QRS-like complex
		s1[t] = math.Pow(math.Sin(2.0*math.Pi*5.0*phase), 3)
		// Source 2: Sub-Gaussian high-frequency sawtooth-like fetal rhythm
		s2[t] = 2.0*(math.Mod(13.0*phase, 1.0)) - 1.0
	}
	mixMat := [][]float64{
		{0.85, 0.55},
		{-0.45, 0.90},
	}
	x0 := make([]float64, n)
	x1 := make([]float64, n)
	for t := 0; t < n; t++ {
		x0[t] = mixMat[0][0]*s1[t] + mixMat[0][1]*s2[t]
		x1[t] = mixMat[1][0]*s1[t] + mixMat[1][1]*s2[t]
	}

	// Run FastICA directly with ground-truth Amari performance index verification (primitives/ica)
	icaRes, err := ica.RunFastICA(ica.ICARequest{
		MixedSignals:  [][]float64{x0, x1},
		TrueSources:   [][]float64{s1, s2},
		MixingMatrix:  mixMat,
		Contrast:      "logcosh",
		MaxIterations: 200,
		Tolerance:     1e-7,
	})
	if err != nil {
		return nil, fmt.Errorf("ica RunFastICA: %w", err)
	}

	// 2. DSP Dual-Channel Blind Source Separation Bridge (primitives/dsp)
	dspBridge, err := dsp.SeparateDualChannelFastICA(x0, x1)
	if err != nil {
		return nil, fmt.Errorf("dsp SeparateDualChannelFastICA: %w", err)
	}

	// 3. Pruned Exact Linear Time (PELT) Regime-Shift Detection on EEG Envelope (primitives/changepoint)
	eegEnvelope := []float64{
		1.0, 1.1, 0.9, 1.05, 0.95, 1.0, 1.02, 0.98, 1.01, 0.99,
		4.5, 4.7, 4.4, 4.6, 4.55, 4.45, 4.65, 4.5, 4.52, 4.48,
		1.2, 1.15, 1.25, 1.18, 1.22, 1.19, 1.21, 1.2, 1.17, 1.23,
	}
	cpRes, err := changepoint.DetectChangepoints(changepoint.Config{
		Signal:      eegEnvelope,
		PenaltyBeta: 4.0,
		MinSegLen:   4,
	})
	if err != nil {
		return nil, fmt.Errorf("changepoint DetectChangepoints: %w", err)
	}

	// 4. Rauch-Tung-Striebel (RTS) Fixed-Interval Kalman Smoothing on Demixed Fetal Trajectory (primitives/kalmansmooth)
	rtsInput := make([]float64, 32)
	for i := 0; i < 32; i++ {
		rtsInput[i] = icaRes.SeparatedSources[0][i]
	}
	rtsRes, err := kalmansmooth.RunRTSSmoother2D(rtsInput, 0.05, 0.25, 0.08)
	if err != nil {
		return nil, fmt.Errorf("kalmansmooth RunRTSSmoother2D: %w", err)
	}

	// 5. Exosphere v0.8 LiveHistory, ViewTransitionAttrs & IntersectAttrs + Stratosphere v0.7 Sparkline & DataGrid
	hist := live.NewLiveHistory("ica:logcosh-symmetric", "LOGCOSH_KURTOSIS_MAX", 8)
	hist.Push("ica:gauss-contrast", "GAUSS_ROBUST_CONTRAST")
	hist.Push("ica:cube-kurtosis", "CUBE_FOURTH_CUMULANT")
	_, _ = hist.Undo() // back to GAUSS_ROBUST_CONTRAST
	_, activePreset := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("ica-separation-stage"))
	ixAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "load_more_eeg_epochs",
		Once:       true,
		RootMargin: "48px",
		Threshold:  0.25,
	}))

	rows := []BioChannelRow{
		{
			ChannelID:  "IC-01-MATERNAL-ECG",
			Modality:   "FastICA LogCosh",
			Kurtosis:   icaRes.ComponentKurtosis[0],
			AmariIndex: icaRes.AmariPerformanceIndex,
			Status:     "UNMIXED_SUPER_GAUSSIAN",
		},
		{
			ChannelID:  "IC-02-FETAL-RHYTHM",
			Modality:   "DSP Dual-Channel ICA Bridge",
			Kurtosis:   dspBridge.ComponentKurtosis[0],
			AmariIndex: icaRes.AmariPerformanceIndex,
			Status:     "WHITENED_DECORRELATED",
		},
		{
			ChannelID:  "CH-03-EEG-ICTAL-SHIFT",
			Modality:   "PELT Optimal Partition",
			Kurtosis:   cpRes.TotalPenalizedCost,
			AmariIndex: 0.0,
			Status:     "REGIME_SHIFT_LOCALIZED",
		},
	}
	grid := live.NewLiveDataGrid[BioChannelRow](
		"ica-channel-grid",
		"Sovereign FastICA Blind Source Separation & Biomedical Channel Ledger",
		rows,
		[]live.DataGridColumn[BioChannelRow]{
			{Key: "id", Label: "Channel ID", Render: func(r BioChannelRow) live.HTML { return live.HTML(r.ChannelID) }, Less: func(a, b BioChannelRow) bool { return a.ChannelID < b.ChannelID }},
			{Key: "mod", Label: "Modality", Render: func(r BioChannelRow) live.HTML { return live.HTML(r.Modality) }},
			{Key: "kurt", Label: "Excess Kurtosis", Render: func(r BioChannelRow) live.HTML { return live.HTML(fmt.Sprintf("%.3f", r.Kurtosis)) }, Less: func(a, b BioChannelRow) bool { return a.Kurtosis < b.Kurtosis }},
			{Key: "status", Label: "Status", Render: func(r BioChannelRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r BioChannelRow) string { return r.ChannelID },
	)
	grid.ToggleSort("id")

	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "ica-kurtosis-sparkline",
		Title:       "Unmixed Source Sample Trajectory (First 6 Epoch Windows)",
		Description: "FastICA separated source signal samples",
		Width:       320,
		Height:      68,
		StrokeColor: "#14b8a6",
		FillColor:   "rgba(20, 184, 166, 0.18)",
		Points: []live.ChartPoint{
			{Key: "t0", Label: "t0", Value: icaRes.SeparatedSources[0][0]},
			{Key: "t1", Label: "t1", Value: icaRes.SeparatedSources[0][4]},
			{Key: "t2", Label: "t2", Value: icaRes.SeparatedSources[0][8]},
			{Key: "t3", Label: "t3", Value: icaRes.SeparatedSources[0][12]},
			{Key: "t4", Label: "t4", Value: icaRes.SeparatedSources[0][16]},
			{Key: "t5", Label: "t5", Value: icaRes.SeparatedSources[0][20]},
		},
	}))

	gridHTML := string(grid.RenderTableHTML("sort_ica_channel"))
	panelHTML := fmt.Sprintf(`<section aria-label="FastICA Separation Deck" %s %s><h1>Sovereign Biomedical EEG/ECG &amp; Sonar Array Blind Source Separation</h1>%s%s</section>`, vtAttr, ixAttr, sparkSVG, gridHTML)
	a11y := live.AuditComponentHTML("ica-console", "ICAConsole", panelHTML)

	return &ICABlindSourceReport{
		Platform:                "sovereign-ica-blindsource",
		PrimitivesCount:         7,
		BiomedicalFastICA:       icaRes,
		DSPDualChannelBridge:    dspBridge,
		SeizurePELTChangepoints: cpRes,
		CardiacRTSSmoother:      rtsRes,
		HistoryActivePreset:     activePreset,
		HistoryCanUndo:          hist.CanUndo(),
		HistoryCanRedo:          hist.CanRedo(),
		ViewTransitionAttr:      vtAttr,
		IntersectAttr:           ixAttr,
		DataGridView:            grid.ComputeView(),
		SparklineSVG:            sparkSVG,
		A11yAudit:               a11y,
		CSPImportMapHash:        view.FrontendImportMapCSPHash("/_frontend"),
		Status:                  "BLIND_SOURCE_SEPARATION_CONVERGED",
	}, nil
}

// NewMux wires the HTTP routes for the Sovereign Biomedical & Sonar Blind Source Separation Flagship (#68).
func NewMux() http.Handler {
	r := router.New()
	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","flagship":"sovereign-ica-blindsource","number":68}`))
	}))

	r.Get("/api/ica-blindsource", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		rep, err := BuildICABlindSourceReport()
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
		rep, err := BuildICABlindSourceReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		var sb strings.Builder
		sb.WriteString("<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"/>")
		sb.WriteString("<title>Sovereign Biomedical EEG/ECG &amp; Sonar Array Blind Source Separation — RawGo Flagship #68</title></head><body>")
		sb.WriteString("<main role=\"main\" " + rep.ViewTransitionAttr + ">")
		sb.WriteString("<h1>Sovereign Biomedical EEG/ECG &amp; Sonar Array Blind Source Separation (Flagship #68)</h1>")
		sb.WriteString(fmt.Sprintf("<p>FastICA Converged: <strong>%v (%d iter)</strong> | Amari Error Index: <strong>%.4f</strong> | DSP Uncorrelated: <strong>%v</strong> | RTS Variance Reduction: <strong>%.2f%%</strong> | Preset: <strong>%s</strong></p>",
			rep.BiomedicalFastICA.Converged, rep.BiomedicalFastICA.Iterations, rep.BiomedicalFastICA.AmariPerformanceIndex,
			rep.DSPDualChannelBridge.UncorrelatedComponents, rep.CardiacRTSSmoother.VarianceReductionPc, rep.HistoryActivePreset))
		sb.WriteString("<div class=\"sparkline-box\" " + rep.IntersectAttr + ">" + rep.SparklineSVG + "</div>")
		sb.WriteString("</main></body></html>")
		_, _ = w.Write([]byte(sb.String()))
	}))

	return r
}

func main() {
	rep, err := BuildICABlindSourceReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "verification failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
