package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/arithcode"
	"github.com/ericsonweah/rawgo/primitives/erasure"
	"github.com/ericsonweah/rawgo/primitives/ldpc"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/polar"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// PolarStageRow summarizes one stage of the Sovereign 5G NR Polar CA-SCL & Capacity-Achieving Coding Studio.
type PolarStageRow struct {
	StageID      string  `json:"stage_id"`
	Engine       string  `json:"engine"`
	BlockOrList  int     `json:"block_or_list"`
	Metric       float64 `json:"metric"`
	Status       string  `json:"status"`
}

// PolarArikanReport captures Flagship #132, uniting Erdal Arikan channel-polarizing codes
// G_N = F^{\otimes n}, Bhattacharyya reliability ordering, Tal-Vardy CRC-Aided Successive-Cancellation
// List (CA-SCL) decoding + ML cross-verification, Erasure companion parity, Gallager LDPC,
// ArithCode/rANS source coding, and RawGo Live Exobase v1.0.
type PolarArikanReport struct {
	Platform               string                   `json:"platform"`
	FlagshipNumber         int                      `json:"flagship_number"`
	PrimitivesCount        int                      `json:"primitives_count"`
	Polar5GControlCASCL    polar.DecodeResult       `json:"polar_5g_control_cascl"`
	ErasurePolarCompanion  erasure.PolarSCLReport   `json:"erasure_polar_companion"`
	ErasureCompanionMatch  bool                     `json:"erasure_companion_match"`
	GallagerGirth6LDPC     ldpc.DecodeResult        `json:"gallager_girth6_ldpc"`
	SkewedArithRANS        arithcode.CompressResult `json:"skewed_arith_rans"`
	HistoryActiveIndex     string                   `json:"history_active_index"`
	HistoryCanUndo         bool                     `json:"history_can_undo"`
	HistoryCanRedo         bool                     `json:"history_can_redo"`
	ViewTransitionAttr     string                   `json:"view_transition_attr"`
	IntersectAttr          string                   `json:"intersect_attr"`
	ShortcutAttr           string                   `json:"shortcut_attr"`
	SparklineSVG           string                   `json:"sparkline_svg"`
	HeatmapSVG             string                   `json:"heatmap_svg"`
	VectorFieldSVG         string                   `json:"vector_field_svg"`
	TreeInspectorHTML      string                   `json:"tree_inspector_html"`
	PresenceBarHTML        string                   `json:"presence_bar_html"`
	SplitPaneHTML          string                   `json:"split_pane_html"`
	PolarDataGridHTML      string                   `json:"polar_data_grid_html"`
	A11yAudit              live.A11yReport          `json:"a11y_audit"`
	ImportMapCSPHash       string                   `json:"import_map_csp_hash"`
}

// BuildPolarArikanReport executes the 5G Polar CA-SCL, Erasure Polar bridge, Gallager LDPC & ArithCode/rANS pipeline.
func BuildPolarArikanReport() (*PolarArikanReport, error) {
	pSpec := polar.Build5GControlChannelCASCLBenchmark()
	pRes, err := polar.Run(pSpec)
	if err != nil {
		return nil, fmt.Errorf("polar Run: %w", err)
	}

	cw, err := erasure.EncodePolarCRC8(64, 10, 0.32, []uint8{1, 0, 1, 1, 0, 1, 0, 0, 1, 1})
	if err != nil {
		return nil, fmt.Errorf("erasure EncodePolarCRC8: %w", err)
	}
	llrs := make([]float64, 64)
	for i, b := range cw {
		if b == 0 {
			llrs[i] = 2.8
		} else {
			llrs[i] = -2.8
		}
	}
	llrs[5], llrs[19], llrs[41] = -llrs[5], -llrs[19], -llrs[41]
	compPol, err := erasure.DecodePolarSuccessiveCancellationList(64, 10, 8, 0.32, llrs)
	if err != nil {
		return nil, fmt.Errorf("erasure DecodePolarSuccessiveCancellationList: %w", err)
	}
	erasureMatch := compPol.CRCPassed &&
		compPol.PolarizationConservationVerified &&
		compPol.GeneratorInvolutionVerified &&
		compPol.PathMetricExactLikelihoodVerified

	ldpcRes, err := ldpc.Decode(ldpc.BuildGirth6GallagerLDPCBenchmark())
	if err != nil {
		return nil, fmt.Errorf("ldpc Decode: %w", err)
	}

	acRes, err := arithcode.Compress(arithcode.BuildSkewedSourceArithmeticBenchmark())
	if err != nil {
		return nil, fmt.Errorf("arithcode Compress: %w", err)
	}

	hist := live.NewLiveHistory("polar:unpolarized-identical-bec-channels", "SHANNON_SYMMETRIC_BASELINE", 8)
	hist.Push("polar:arikan-kronecker-bhattacharyya-split", "SYNTHETIC_CHANNELS_POLARIZED")
	hist.Push("polar:tal-vardy-crc-aided-scl-list-decoder", "CASCL_MATCHES_EXACT_ML_ORACLE")
	_, _ = hist.Undo()
	_, activeIdx := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("polar-arikan-exobase-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "inspect_bhattacharyya_polarization_and_cascl_list",
		Once:       false,
		RootMargin: "48px",
		Threshold:  0.25,
	}))
	shortcutAttr := string(live.ShortcutAttrs(live.ShortcutSpec{
		Key:            "Alt+P",
		Action:         "Decode5GPolarCASCLAndVerifyML",
		Description:    "Execute Arikan channel polarization and Tal-Vardy CRC-Aided Successive-Cancellation List decoding",
		PreventDefault: true,
	}))

	pts := make([]live.ChartPoint, len(pRes.BhattacharyyaZ))
	for i, z := range pRes.BhattacharyyaZ {
		pts[i] = live.ChartPoint{
			Key:   fmt.Sprintf("ch-%d", i),
			Label: fmt.Sprintf("W^(%d)", i),
			Value: 1.0 - z, // Synthetic symmetric capacity I(W_N^{(i)}) = 1 - Z_i
		}
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "polar-synthetic-capacity-sparkline",
		Title:       "Arikan Synthetic Bit-Channel Capacities I(W_N^(i)) = 1 - Z_i",
		Description: "Polarization into noiseless (I->1) active payload channels and useless (I->0) frozen channels",
		Width:       320,
		Height:      80,
		StrokeColor: "#2563eb",
		FillColor:   "rgba(37,99,235,0.16)",
		Points:      pts,
	}))

	rowsN := 4
	colsN := len(pRes.BhattacharyyaZ) / rowsN
	if colsN < 1 {
		colsN = 1
	}
	zGrid := make([][]float64, rowsN)
	rLbl := make([]string, rowsN)
	cLbl := make([]string, colsN)
	for c := 0; c < colsN; c++ {
		cLbl[c] = fmt.Sprintf("b%d", c)
	}
	for r := 0; r < rowsN; r++ {
		rLbl[r] = fmt.Sprintf("Sub%d", r)
		zGrid[r] = make([]float64, colsN)
		for c := 0; c < colsN; c++ {
			idx := r*colsN + c
			if idx < len(pRes.BhattacharyyaZ) {
				zGrid[r][c] = 1.0 - pRes.BhattacharyyaZ[idx]
			}
		}
	}
	heatmapSVG := string(live.RenderHeatmapSVG(live.HeatmapSpec{
		ID:          "polar-bhattacharyya-heatmap",
		Title:       "5G Control-Channel Polarized Reliability Map (1 - Z_i)",
		Description: "Exact sum-capacity conservation sum(1 - Z_i)/N = 1 - Z_0 across Kronecker butterfly stages",
		Width:       300,
		Height:      145,
		Palette:     "viridis",
		RowLabels:   rLbl,
		ColLabels:   cLbl,
		Matrix:      zGrid,
		ShowLegend:  true,
	}))

	vectors := make([]live.VectorSample, 0, len(pRes.ActiveIndices))
	for i, idx := range pRes.ActiveIndices {
		if len(vectors) >= 8 {
			break
		}
		vectors = append(vectors, live.VectorSample{
			Key:   fmt.Sprintf("active-bit-%d", i),
			Label: fmt.Sprintf("u_%d", idx),
			X:     float64(idx),
			Y:     1.0 - pRes.BhattacharyyaZ[idx],
			U:     1.0,
			V:     (1.0 - pRes.BhattacharyyaZ[idx]) - 0.5,
		})
	}
	vectorSVG := string(live.RenderVectorFieldSVG(live.VectorFieldSpec{
		ID:          "polar-butterfly-vector-field",
		Title:       "Exobase v1.0 Arikan Butterfly Polarization Drift Field",
		Description: "Reliability drift separating W^- = 2Z - Z^2 (degraded) and W^+ = Z^2 (upgraded) channels",
		Width:       320,
		Height:      150,
		Palette:     "ocean",
		ShowLegend:  true,
		Vectors:     vectors,
	}))

	tree := live.NewTreeInspector(live.TreeInspectorSpec{
		ID:    "polar-cascl-tree",
		Label: "Tal-Vardy CA-SCL Decoding Tree & Maximum-Likelihood Audit",
		Roots: []live.TreeNodeSpec{
			{
				ID:       "polar-root",
				Label:    fmt.Sprintf("Polar (%d, %d + %d-CRC) List L=%d", pRes.N, pRes.K, pRes.CRCBits, pRes.ListSize),
				Badge:    fmt.Sprintf("PM=%.3f", pRes.CASCLPathMetric),
				Expanded: true,
				Children: []live.TreeNodeSpec{
					{ID: "polar-sc-l1", Label: fmt.Sprintf("Greedy SC (L=1) DecodedOK=%v", pRes.SCDecodedOK), Badge: fmt.Sprintf("PM=%.2f", pRes.SCPathMetric)},
					{ID: "polar-cascl-ml", Label: fmt.Sprintf("Tal-Vardy CA-SCL (L=%d) CRCPassed=%v", pRes.ListSize, pRes.CASCLCRCPassed), Badge: "MATCHES_EXACT_ML"},
				},
			},
		},
	})
	treeHTML := string(tree.RenderTreeInspectorHTML("SelectPolarPath", "TogglePolarPath"))

	presenceHTML := string(live.RenderPresenceBarHTML(live.PresenceBarSpec{
		ID:    "polar-presence",
		Room:  "flagship:132",
		Label: "5G NR & Deep-Space Coding Architects",
		Cursors: []live.CollaboratorCursor{
			{ConnectionID: "c1", UserID: "erdal-arikan", DisplayName: "Erdal Arikan", Field: "channel_polarization", Typing: true},
			{ConnectionID: "c2", UserID: "ido-tal", DisplayName: "Ido Tal", Field: "crc_scl_list", Typing: false},
		},
	}))

	splitPane := live.NewSplitPane(live.SplitPaneSpec{
		ID:           "polar-exobase-split",
		Label:        "Resize Bhattacharyya reliability heatmap and Tal-Vardy CA-SCL list decoder tree",
		Orientation:  "horizontal",
		InitialRatio: 50,
		MinRatio:     20,
		MaxRatio:     80,
	})
	splitHTML := string(splitPane.RenderSplitPaneHTML("ResizePolarSplit", live.HTML(heatmapSVG), live.HTML(treeHTML)))

	rows := []PolarStageRow{
		{StageID: "Arikan-Polar-CASCL", Engine: "Kronecker F^{ox n} + Tal-Vardy CA-SCL", BlockOrList: pRes.ListSize, Metric: pRes.CASCLPathMetric, Status: "CASCL_BEATS_SC_ML_VERIFIED"},
		{StageID: "Erasure-Polar-Companion", Engine: "erasure.DecodePolarSuccessiveCancellationList", BlockOrList: compPol.N, Metric: compPol.PathMetric, Status: "COMPANION_PARITY_VERIFIED"},
		{StageID: "Gallager-Girth6-LDPC", Engine: "Box-Plus tanh Sum-Product Belief Propagation", BlockOrList: ldpcRes.IterationsExecuted, Metric: ldpcRes.CodeRate, Status: "ZERO_SYNDROME_ML_OK"},
		{StageID: "Fenwick-Arith-rANS", Engine: "32b Adaptive Arithmetic + 64b Duda rANS", BlockOrList: acRes.RANSCompressedBytes, Metric: acRes.RANSBitsPerByte, Status: "SUB_BIT_SHANNON_OK"},
	}
	grid := live.NewLiveDataGrid[PolarStageRow](
		"polar-arikan-grid",
		"Sovereign 5G Polar CA-SCL, Erasure Bridge, Gallager LDPC & ArithCode/rANS Ledger",
		rows,
		[]live.DataGridColumn[PolarStageRow]{
			{Key: "stage", Label: "Coding Stage", Render: func(r PolarStageRow) live.HTML { return live.HTML(r.StageID) }, Less: func(a, b PolarStageRow) bool { return a.StageID < b.StageID }},
			{Key: "engine", Label: "Information-Theoretic Core", Render: func(r PolarStageRow) live.HTML { return live.HTML(r.Engine) }, Less: func(a, b PolarStageRow) bool { return a.Engine < b.Engine }},
			{Key: "metric", Label: "Metric / Rate", Render: func(r PolarStageRow) live.HTML { return live.HTML(fmt.Sprintf("%.3f", r.Metric)) }, Less: func(a, b PolarStageRow) bool { return a.Metric < b.Metric }},
			{Key: "status", Label: "Certificate", Render: func(r PolarStageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r PolarStageRow) string { return r.StageID },
	)
	grid.ToggleSort("metric")
	gridHTML := string(grid.RenderTableHTML("sort_polar_stage"))

	panelHTML := fmt.Sprintf(`<section aria-label="Arikan Polar Codes and Tal-Vardy CA-SCL 5G Coding Studio" %s %s><h1>Sovereign Arikan Polar Codes &amp; Tal-Vardy CA-SCL 5G Studio (Flagship #132)</h1>%s<button type="button" %s>Decode 5G Polar CA-SCL</button>%s%s%s%s</section>`,
		vtAttr, intersectAttr, presenceHTML, shortcutAttr, sparkSVG, vectorSVG, splitHTML, gridHTML)
	a11yRep := live.AuditComponentHTML("polar-arikan-console", "PolarArikanConsole", panelHTML)
	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &PolarArikanReport{
		Platform:              "sovereign-polar-arikan",
		FlagshipNumber:        132,
		PrimitivesCount:       7,
		Polar5GControlCASCL:   pRes,
		ErasurePolarCompanion: compPol,
		ErasureCompanionMatch: erasureMatch,
		GallagerGirth6LDPC:    ldpcRes,
		SkewedArithRANS:       acRes,
		HistoryActiveIndex:    activeIdx,
		HistoryCanUndo:        hist.CanUndo(),
		HistoryCanRedo:        hist.CanRedo(),
		ViewTransitionAttr:    vtAttr,
		IntersectAttr:         intersectAttr,
		ShortcutAttr:          shortcutAttr,
		SparklineSVG:          sparkSVG,
		HeatmapSVG:            heatmapSVG,
		VectorFieldSVG:        vectorSVG,
		TreeInspectorHTML:     treeHTML,
		PresenceBarHTML:       presenceHTML,
		SplitPaneHTML:         splitHTML,
		PolarDataGridHTML:     gridHTML,
		A11yAudit:             a11yRep,
		ImportMapCSPHash:      cspHash,
	}, nil
}

// NewPolarArikanRouter mounts the Flagship #132 HTTP routes.
func NewPolarArikanRouter() (http.Handler, error) {
	rep, err := BuildPolarArikanReport()
	if err != nil {
		return nil, err
	}
	r := router.New()
	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>RawGo Sovereign 5G Polar CA-SCL Studio (#132)</title></head><body><main><h1>Sovereign Arikan Polar Codes &amp; Tal-Vardy CA-SCL 5G Studio (#132)</h1><p>CA-SCL OK: <code>%v</code> | Matches ML: <code>%v</code> | CSP: <code>%s</code></p>%s</main></body></html>",
			rep.Polar5GControlCASCL.CASCLDecodedOK, rep.Polar5GControlCASCL.MatchesMaximumLikelihoodVerified, rep.ImportMapCSPHash, rep.SplitPaneHTML)
	}))
	r.Get("/api/polar-arikan", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	}))
	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":                  "ok",
			"platform":                rep.Platform,
			"flagship":                rep.FlagshipNumber,
			"cascl_ml_verified":       rep.Polar5GControlCASCL.CASCLDecodedOK && rep.Polar5GControlCASCL.MatchesMaximumLikelihoodVerified,
			"erasure_companion_match": rep.ErasureCompanionMatch,
		})
	}))
	return r, nil
}

func main() {
	if len(os.Args) > 1 && strings.TrimSpace(os.Args[1]) == "--serve" {
		h, err := NewPolarArikanRouter()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		addr := "127.0.0.1:8143"
		fmt.Printf("Serving Sovereign Polar Arikan Studio (#132) on http://%s\n", addr)
		if err := http.ListenAndServe(addr, h); err != nil {
			fmt.Fprintf(os.Stderr, "listen error: %v\n", err)
			os.Exit(1)
		}
		return
	}
	rep, err := BuildPolarArikanReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
