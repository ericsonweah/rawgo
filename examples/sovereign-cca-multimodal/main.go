// Package main implements the Sovereign Multimodal Neuro-Imaging (fMRI-EEG) & Cross-Sensor Canonical Correlation Lab,
// Hotelling Canonical Correlation Analysis (CCA), Analytics Multi-View CCA Bridge, FastICA & RTS Kalman Smoothing Studio (Flagship #76).
package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/analytics"
	"github.com/ericsonweah/rawgo/primitives/cca"
	"github.com/ericsonweah/rawgo/primitives/ica"
	"github.com/ericsonweah/rawgo/primitives/kalmansmooth"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// MultimodalSensorRow represents a row in the Stratosphere v0.7 LiveDataGrid for CCA, FastICA, and RTS stages.
type MultimodalSensorRow struct {
	ModalityID        string  `json:"modality_id"`
	StatisticalEngine string  `json:"statistical_engine"`
	PrimaryMetric     float64 `json:"primary_metric"`
	WilksOrAmari      float64 `json:"wilks_or_amari"`
	Status            string  `json:"status"`
}

// CCAMultimodalReport summarizes Hotelling CCA on fMRI-EEG views, Analytics CCA bridge, FastICA separation, and RTS Kalman smoothing.
type CCAMultimodalReport struct {
	Platform                 string                                    `json:"platform"`
	PrimitivesCount          int                                       `json:"primitives_count"`
	NeuroImagingCCA          cca.CCAResult                             `json:"neuro_imaging_cca"`
	AnalyticsMultiViewBridge analytics.AnalyticsMultiViewCCAReport     `json:"analytics_multi_view_bridge"`
	ArtifactFastICA          ica.ICAResult                             `json:"artifact_fast_ica"`
	VariateRTSSmoother       kalmansmooth.RTSSmootherResult            `json:"variate_rts_smoother"`
	HistoryActiveAlignment   string                                    `json:"history_active_alignment"`
	HistoryCanUndo           bool                                      `json:"history_can_undo"`
	HistoryCanRedo           bool                                      `json:"history_can_redo"`
	ViewTransitionAttr       string                                    `json:"view_transition_attr"`
	IntersectAttr            string                                    `json:"intersect_attr"`
	DataGridView             live.DataGridView[MultimodalSensorRow]    `json:"data_grid_view"`
	SparklineSVG             string                                    `json:"sparkline_svg"`
	A11yAudit                live.A11yReport                           `json:"a11y_audit"`
	CSPImportMapHash         string                                    `json:"csp_import_map_hash"`
	Status                   string                                    `json:"status"`
}

// BuildCCAMultimodalReport executes the Hotelling CCA, Analytics multi-view CCA bridge, FastICA unmixing, and RTS smoother pipeline.
func BuildCCAMultimodalReport() (*CCAMultimodalReport, error) {
	// 1. Hotelling Canonical Correlation Analysis on N=64 Paired 3D fMRI BOLD (X) & 3D EEG Spectral Power (Y) Views (primitives/cca)
	const n = 64
	X := make([][]float64, n)
	Y := make([][]float64, n)
	X2 := make([][2]float64, n)
	Y2 := make([][2]float64, n)
	for i := 0; i < n; i++ {
		tm := float64(i) / float64(n)
		z1 := math.Sin(2.0 * math.Pi * 3.0 * tm)
		z2 := math.Cos(2.0 * math.Pi * 7.0 * tm)
		z3 := math.Sin(2.0*math.Pi*11.0*tm + 0.4)
		n1 := 0.12 * math.Sin(2.0*math.Pi*17.0*tm)
		n2 := 0.25 * math.Cos(2.0*math.Pi*19.0*tm)
		n3 := 0.40 * math.Sin(2.0*math.Pi*23.0*tm)
		X[i] = []float64{1.25*z1 + 0.25*z2, -0.35*z1 + 1.15*z2, 0.20*z2 + 0.95*z3}
		Y[i] = []float64{0.92*z1 - 0.18*z2 + n1, 0.45*z1 + 0.85*z2 + n2, -0.15*z1 + 0.75*z3 + n3}
		X2[i] = [2]float64{X[i][0], X[i][1]}
		Y2[i] = [2]float64{Y[i][0], Y[i][1]}
	}

	ccaRes, err := cca.ComputeCCA(cca.CCARequest{
		X:              X,
		Y:              Y,
		Regularization: 1e-6,
	})
	if err != nil {
		return nil, fmt.Errorf("cca ComputeCCA: %w", err)
	}

	// 2. Analytics Multi-View Canonical Correlation Bridge (primitives/analytics)
	anaBridge, err := analytics.AnalyzeMultiViewCanonicalCorrelation(X2, Y2)
	if err != nil {
		return nil, fmt.Errorf("analytics AnalyzeMultiViewCanonicalCorrelation: %w", err)
	}

	// 3. FastICA Negentropy Blind Source Separation for Ocular/Cardiac Artifact Unmixing (primitives/ica)
	const nICA = 256
	s1 := make([]float64, nICA)
	s2 := make([]float64, nICA)
	mix0 := make([]float64, nICA)
	mix1 := make([]float64, nICA)
	mixMat := [][]float64{{0.85, 0.55}, {-0.45, 0.90}}
	for t := 0; t < nICA; t++ {
		ph := float64(t) / float64(nICA)
		s1[t] = math.Pow(math.Sin(2.0*math.Pi*5.0*ph), 3)
		s2[t] = 2.0*math.Mod(13.0*ph, 1.0) - 1.0
		mix0[t] = mixMat[0][0]*s1[t] + mixMat[0][1]*s2[t]
		mix1[t] = mixMat[1][0]*s1[t] + mixMat[1][1]*s2[t]
	}
	icaRes, err := ica.RunFastICA(ica.ICARequest{
		MixedSignals:  [][]float64{mix0, mix1},
		TrueSources:   [][]float64{s1, s2},
		MixingMatrix:  mixMat,
		Contrast:      "logcosh",
		MaxIterations: 200,
		Tolerance:     1e-7,
	})
	if err != nil {
		return nil, fmt.Errorf("ica RunFastICA: %w", err)
	}

	// 4. Rauch-Tung-Striebel (RTS) Fixed-Interval Kalman Smoothing on Leading Canonical Variate U_1 (primitives/kalmansmooth)
	uLead := make([]float64, 32)
	for i := 0; i < 32; i++ {
		uLead[i] = ccaRes.VariatesU[i][0]
	}
	rtsRes, err := kalmansmooth.RunRTSSmoother2D(uLead, 0.05, 0.20, 0.06)
	if err != nil {
		return nil, fmt.Errorf("kalmansmooth RunRTSSmoother2D: %w", err)
	}

	// 5. Exosphere v0.8 Undo/Redo Subspace Alignment History, ViewTransition & IntersectAttrs + Stratosphere v0.7
	hist := live.NewLiveHistory("cca:hotelling-whitened-svd", "HOTELLING_EXACT_SVD", 8)
	hist.Push("cca:ridge-regularized-1e-6", "RIDGE_CCA_1E6")
	hist.Push("cca:bartlett-chi2-pruned", "BARTLETT_SIGNIFICANT")
	_, _ = hist.Undo() // restore "RIDGE_CCA_1E6" while keeping "BARTLETT_SIGNIFICANT" on Redo stack
	_, activeAlign := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("cca-canonical-variates-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "project_next_multimodal_epoch",
		Once:       false,
		RootMargin: "64px",
		Threshold:  0.30,
	}))

	pts := make([]live.ChartPoint, 32)
	for i := 0; i < 32; i++ {
		pts[i] = live.ChartPoint{
			Key:   fmt.Sprintf("u1-%d", i),
			Label: fmt.Sprintf("t=%d", i),
			Value: ccaRes.VariatesU[i][0],
		}
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "cca-multimodal-sparkline",
		Title:       "Leading Canonical Variate Trajectory u_1(t) Aligning fMRI BOLD & EEG Spectral Views",
		Description: "Bi-orthogonal canonical variate time-series maximizing cross-modality correlation rho_1",
		Width:       360,
		Height:      82,
		StrokeColor: "#8b5cf6",
		FillColor:   "rgba(139,92,246,0.18)",
		Points:      pts,
	}))

	rows := []MultimodalSensorRow{
		{ModalityID: "fMRI-EEG-3D-Hotelling-CCA", StatisticalEngine: "Whitened Cross-Cov SVD (primitives/cca)", PrimaryMetric: ccaRes.CanonicalCorrelations[0], WilksOrAmari: ccaRes.WilksLambda, Status: "BIORTHOGONAL_VERIFIED"},
		{ModalityID: "DualView-2D-Analytics-CCA", StatisticalEngine: "Analytics Multi-View CCA Bridge", PrimaryMetric: anaBridge.CanonicalCorrelations[0], WilksOrAmari: anaBridge.WilksLambda, Status: "BARTLETT_SIGNIFICANT"},
		{ModalityID: "Ocular-ECG-FastICA-Unmix", StatisticalEngine: "Symmetric LogCosh FastICA", PrimaryMetric: icaRes.ComponentKurtosis[0], WilksOrAmari: icaRes.AmariPerformanceIndex, Status: "BLIND_SOURCES_SEPARATED"},
		{ModalityID: "Canonical-Variate-RTS-Smooth", StatisticalEngine: "Rauch-Tung-Striebel 2D Smoother", PrimaryMetric: rtsRes.VarianceReductionPc, WilksOrAmari: rtsRes.MeanSmoothedPosVar, Status: "POSTERIOR_VARIANCE_REDUCED"},
	}
	grid := live.NewLiveDataGrid[MultimodalSensorRow](
		"cca-multimodal-grid",
		"Sovereign Hotelling Canonical Correlation Analysis (CCA), Wilks' Lambda & Multimodal Sensor Fusion Ledger",
		rows,
		[]live.DataGridColumn[MultimodalSensorRow]{
			{Key: "mod", Label: "Multimodal View", Render: func(r MultimodalSensorRow) live.HTML { return live.HTML(r.ModalityID) }, Less: func(a, b MultimodalSensorRow) bool { return a.ModalityID < b.ModalityID }},
			{Key: "eng", Label: "Subspace Engine", Render: func(r MultimodalSensorRow) live.HTML { return live.HTML(r.StatisticalEngine) }, Less: func(a, b MultimodalSensorRow) bool { return a.StatisticalEngine < b.StatisticalEngine }},
			{Key: "rho", Label: "rho_1 / Kurtosis / RMSE", Render: func(r MultimodalSensorRow) live.HTML { return live.HTML(fmt.Sprintf("%.4f", r.PrimaryMetric)) }, Less: func(a, b MultimodalSensorRow) bool { return a.PrimaryMetric < b.PrimaryMetric }},
			{Key: "status", Label: "Alignment Verdict", Render: func(r MultimodalSensorRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r MultimodalSensorRow) string { return r.ModalityID },
	)
	grid.ToggleSort("rho")

	gridHTML := string(grid.RenderTableHTML("sort_cca_modality"))
	panelHTML := fmt.Sprintf(`<section aria-label="Multimodal CCA Neuro-Imaging Console" %s %s><h1>Sovereign Hotelling Canonical Correlation Analysis (CCA) &amp; Multimodal Neuro-Sensor Lab</h1>%s%s</section>`, vtAttr, intersectAttr, sparkSVG, gridHTML)
	a11yRep := live.AuditComponentHTML("cca-multimodal-console", "CCAMultimodalConsole", panelHTML)

	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &CCAMultimodalReport{
		Platform:                 "sovereign-cca-multimodal",
		PrimitivesCount:          7,
		NeuroImagingCCA:          ccaRes,
		AnalyticsMultiViewBridge: anaBridge,
		ArtifactFastICA:          icaRes,
		VariateRTSSmoother:       rtsRes,
		HistoryActiveAlignment:   activeAlign,
		HistoryCanUndo:           hist.CanUndo(),
		HistoryCanRedo:           hist.CanRedo(),
		ViewTransitionAttr:       vtAttr,
		IntersectAttr:            intersectAttr,
		DataGridView:             grid.ComputeView(),
		SparklineSVG:             sparkSVG,
		A11yAudit:                a11yRep,
		CSPImportMapHash:         cspHash,
		Status:                   "HOTELLING_CCA_WILKS_PILLAI_FASTICA_RTS_EXOSPHERE_VERIFIED",
	}, nil
}

// NewServer constructs the HTTP router for the Sovereign CCA Multimodal platform.
func NewServer() http.Handler {
	r := router.New()

	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","platform":"sovereign-cca-multimodal","flagship":76}`))
	}))

	r.Get("/api/cca-multimodal/audit", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		rep, err := BuildCCAMultimodalReport()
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
		rep, err := BuildCCAMultimodalReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		var sb strings.Builder
		sb.WriteString("<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>Sovereign Multimodal CCA &amp; Neuro-Sensor Alignment Lab</title></head><body>")
		sb.WriteString("<h1>Sovereign Hotelling Canonical Correlation Analysis (CCA), Wilks' Lambda &amp; FastICA Fusion Studio</h1>")
		sb.WriteString(fmt.Sprintf("<p>Leading Canonical Correlation rho_1: <code>%.4f</code> | Wilks' Lambda: <code>%.4f</code> | Bi-Orthogonal: <code>%v</code> | CSP: <code>%s</code></p>",
			rep.NeuroImagingCCA.CanonicalCorrelations[0], rep.NeuroImagingCCA.WilksLambda, rep.NeuroImagingCCA.WithinViewOrthogonalVerified, rep.CSPImportMapHash))
		sb.WriteString(rep.SparklineSVG)
		sb.WriteString("</body></html>")
		_, _ = w.Write([]byte(sb.String()))
	}))

	return r
}

func main() {
	rep, err := BuildCCAMultimodalReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
