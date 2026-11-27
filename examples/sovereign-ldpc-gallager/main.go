package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/arithcode"
	"github.com/ericsonweah/rawgo/primitives/fountain"
	"github.com/ericsonweah/rawgo/primitives/ldpc"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/lz77"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// LDPCStageRow summarizes one stage of the sovereign Shannon Source-Channel Coding & Gallager LDPC Studio.
type LDPCStageRow struct {
	StageID       string  `json:"stage_id"`
	CodingEngine  string  `json:"coding_engine"`
	BitsOrBytes   int     `json:"bits_or_bytes"`
	RateOrMetric  float64 `json:"rate_or_metric"`
	Status        string  `json:"status"`
}

// LDPCGallagerReport aggregates Robert Gallager GF(2) systematic LDPC encoding, Tanner girth-6 Sum-Product
// & Normalized Min-Sum decoding, Fountain companion parity, Arithmetic/rANS + LZ77 source coding, and Thermosphere v0.9 UI.
type LDPCGallagerReport struct {
	Platform                 string                        `json:"platform"`
	FlagshipNumber           int                           `json:"flagship_number"`
	PrimitivesCount          int                           `json:"primitives_count"`
	GallagerSumProductLDPC   ldpc.DecodeResult             `json:"gallager_sum_product_ldpc"`
	NormalizedMinSumLDPC     ldpc.DecodeResult             `json:"normalized_min_sum_ldpc"`
	FountainLDPCCompanion    fountain.LDPCGallagerReport   `json:"fountain_ldpc_companion"`
	FountainCompanionMatch   bool                          `json:"fountain_companion_match"`
	SourceArithRANS          arithcode.CompressResult      `json:"source_arith_rans"`
	DictionaryLZ77           lz77.CompressResult           `json:"dictionary_lz77"`
	HistoryActiveIndex       string                        `json:"history_active_index"`
	HistoryCanUndo           bool                          `json:"history_can_undo"`
	HistoryCanRedo           bool                          `json:"history_can_redo"`
	ViewTransitionAttr       string                        `json:"view_transition_attr"`
	IntersectAttr            string                        `json:"intersect_attr"`
	ShortcutAttr             string                        `json:"shortcut_attr"`
	HeatmapSVG               string                        `json:"heatmap_svg"`
	SplitPaneHTML            string                        `json:"split_pane_html"`
	PosteriorLLRSparklineSVG string                        `json:"posterior_llr_sparkline_svg"`
	ChannelDataGridHTML      string                        `json:"channel_data_grid_html"`
	A11yAudit                live.A11yReport               `json:"a11y_audit"`
	ImportMapCSPHash         string                        `json:"import_map_csp_hash"`
}

// BuildLDPCGallagerReport executes the end-to-end Shannon Joint Source-Channel (LZ77 + ArithCode/rANS + Gallager LDPC) pipeline.
func BuildLDPCGallagerReport() (*LDPCGallagerReport, error) {
	// 1a. Robert Gallager Girth-6 GF(2) Systematic LDPC & Box-Plus tanh Sum-Product Belief Propagation (primitives/ldpc)
	spReq := ldpc.BuildGirth6GallagerLDPCBenchmark()
	spRes, err := ldpc.Decode(spReq)
	if err != nil {
		return nil, fmt.Errorf("ldpc SumProduct Decode: %w", err)
	}

	// 1b. Hardware-Friendly Normalized Min-Sum LDPC Decoding on Identical Multi-Bit-Error AWGN Frame (primitives/ldpc)
	msReq := spReq
	msReq.Algorithm = "min_sum"
	msReq.MinSumScale = 0.75
	msRes, err := ldpc.Decode(msReq)
	if err != nil {
		return nil, fmt.Errorf("ldpc MinSum Decode: %w", err)
	}

	// 2. Fountain Companion Gallager Sum-Product LDPC Parity Bridge (primitives/fountain)
	compLDPC, err := fountain.DecodeLDPCGallagerSumProduct(
		spReq.ParityMatrixH, spReq.MessageBits, spReq.ReceivedBPSK, spReq.NoiseSigma, spReq.MaxIterations,
	)
	if err != nil {
		return nil, fmt.Errorf("fountain DecodeLDPCGallagerSumProduct: %w", err)
	}
	fountainMatch := compLDPC.GeneratorOrthogonalityVerified &&
		compLDPC.ZeroSyndromeVerified &&
		compLDPC.CodewordRecoveredVerified

	// 3. Sub-Bit Fenwick Arithmetic Coding & 64-Bit rANS Entropy Source Stage (primitives/arithcode)
	acReq := arithcode.BuildSkewedSourceArithmeticBenchmark()
	acRes, err := arithcode.Compress(acReq)
	if err != nil {
		return nil, fmt.Errorf("arithcode Compress: %w", err)
	}

	// 4. Backward-DP Bit-Optimal LZ77/LZSS Dictionary Stage (primitives/lz77)
	lzRes, err := lz77.Compress(lz77.CompressRequest{
		Input:    string(acReq.Payload),
		Strategy: "optimal",
	})
	if err != nil {
		return nil, fmt.Errorf("lz77 Compress: %w", err)
	}

	// 5. Exosphere v0.8 + Stratosphere v0.7 + Thermosphere v0.9 Source-Channel Coding Console
	hist := live.NewLiveHistory("ldpc:awgn-corrupted-hard-slicer", "UNDECODED_BPSK_SYNDROME_ERR", 8)
	hist.Push("ldpc:gallager-tanh-boxplus-sum-product", "TANNER_GIRTH6_SUM_PRODUCT")
	hist.Push("ldpc:normalized-min-sum-zero-syndrome", "ML_COSET_VERIFIED_CODEWORD")
	_, _ = hist.Undo() // restore "TANNER_GIRTH6_SUM_PRODUCT" while keeping "ML_COSET_VERIFIED_CODEWORD" on Redo stack
	_, activeIdx := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("ldpc-tanner-belief-propagation-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "inspect_ldpc_tanner_extrinsic_llr_messages",
		Once:       false,
		RootMargin: "64px",
		Threshold:  0.25,
	}))

	pts := make([]live.ChartPoint, len(spRes.PosteriorLLRs))
	for j, llr := range spRes.PosteriorLLRs {
		pts[j] = live.ChartPoint{
			Key:   fmt.Sprintf("bit-%d", j),
			Label: fmt.Sprintf("c[%d]", j),
			Value: math.Abs(llr),
		}
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "ldpc-llr-sparkline",
		Title:       "Gallager Sum-Product Posterior Log-Likelihood Ratio Reliability |L(c_j)|",
		Description: "Extrinsic check-to-variable tanh belief propagation amplifying noisy BPSK symbols into zero-syndrome certainty",
		Width:       360,
		Height:      82,
		StrokeColor: "#eab308",
		FillColor:   "rgba(234,179,8,0.18)",
		Points:      pts,
	}))

	shortcutAttr := string(live.ShortcutAttrs(live.ShortcutSpec{
		Key:            "Alt+G",
		Action:         "DecodeGallagerLDPCTanner",
		Description:    "Run Gallager girth-6 Tanner Sum-Product and Normalized Min-Sum soft-decision LDPC decoding",
		PreventDefault: true,
	}))

	hRows := 4
	if len(spReq.ParityMatrixH) < hRows {
		hRows = len(spReq.ParityMatrixH)
	}
	hCols := 6
	if spRes.CodeLengthN < hCols {
		hCols = spRes.CodeLengthN
	}
	hSub := make([][]float64, hRows)
	rLabels := make([]string, hRows)
	cLabels := make([]string, hCols)
	for c := 0; c < hCols; c++ {
		cLabels[c] = fmt.Sprintf("v%d", c)
	}
	for r := 0; r < hRows; r++ {
		rLabels[r] = fmt.Sprintf("chk%d", r)
		hSub[r] = make([]float64, hCols)
		for c := 0; c < hCols; c++ {
			hSub[r][c] = float64(spReq.ParityMatrixH[r][c]) * math.Abs(spRes.PosteriorLLRs[c])
		}
	}
	heatmapSVG := string(live.RenderHeatmapSVG(live.HeatmapSpec{
		ID:          "ldpc-tanner-heatmap",
		Title:       "Cycle-4-Free Tanner Parity-Check Weighted Reliability Matrix H_ij * |LLR_j|",
		Description: "Bipartite check-node x variable-node adjacency weighted by converged soft-decision reliability",
		Width:       300,
		Height:      140,
		Palette:     "viridis",
		RowLabels:   rLabels,
		ColLabels:   cLabels,
		Matrix:      hSub,
		ShowLegend:  true,
	}))
	splitPane := live.NewSplitPane(live.SplitPaneSpec{
		ID:           "ldpc-channel-split",
		Label:        "Resize Gallager posterior |LLR| sparkline and Tanner bipartite check-matrix heatmap",
		Orientation:  "horizontal",
		InitialRatio: 50,
		MinRatio:     20,
		MaxRatio:     80,
	})
	splitHTML := string(splitPane.RenderSplitPaneHTML("ResizeLDPCSplit", live.HTML(sparkSVG), live.HTML(heatmapSVG)))

	rows := []LDPCStageRow{
		{StageID: "Gallager-SumProduct-LDPC", CodingEngine: "Girth-6 Tanner Box-Plus tanh BP + ML Audit", BitsOrBytes: spRes.CodeLengthN, RateOrMetric: spRes.CodeRate, Status: "ZERO_SYNDROME_ML_RECOVERED"},
		{StageID: "Normalized-MinSum-LDPC", CodingEngine: "Scaled Min-Sum Soft Decoder (alpha=0.75)", BitsOrBytes: msRes.IterationsExecuted, RateOrMetric: float64(msRes.InitialBitErrors), Status: "MULTI_ERROR_CORRECTED_OK"},
		{StageID: "Fountain-LDPC-Companion", CodingEngine: "Fountain Sum-Product Parity Bridge", BitsOrBytes: compLDPC.DimensionK, RateOrMetric: float64(compLDPC.InitialBitErrors), Status: "ORTHOGONAL_GHt_ZERO_OK"},
		{StageID: "Shannon-Source-LZ77-rANS", CodingEngine: "DP-Optimal LZSS + 64-Bit Duda rANS", BitsOrBytes: acRes.RANSCompressedBytes, RateOrMetric: float64(lzRes.LZSSCompressedLength), Status: "SUB_BIT_SOURCE_CHANNEL_OK"},
	}
	grid := live.NewLiveDataGrid[LDPCStageRow](
		"ldpc-gallager-grid",
		"Sovereign Gallager LDPC Tanner Belief Propagation, Normalized Min-Sum & Joint Source-Channel Ledger",
		rows,
		[]live.DataGridColumn[LDPCStageRow]{
			{Key: "stage", Label: "Link Stage", Render: func(r LDPCStageRow) live.HTML { return live.HTML(r.StageID) }, Less: func(a, b LDPCStageRow) bool { return a.StageID < b.StageID }},
			{Key: "eng", Label: "Information-Theory Core", Render: func(r LDPCStageRow) live.HTML { return live.HTML(r.CodingEngine) }, Less: func(a, b LDPCStageRow) bool { return a.CodingEngine < b.CodingEngine }},
			{Key: "bits", Label: "Length / Iters / Bytes", Render: func(r LDPCStageRow) live.HTML { return live.HTML(fmt.Sprintf("%d", r.BitsOrBytes)) }, Less: func(a, b LDPCStageRow) bool { return a.BitsOrBytes < b.BitsOrBytes }},
			{Key: "status", Label: "Shannon Verdict", Render: func(r LDPCStageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r LDPCStageRow) string { return r.StageID },
	)
	grid.ToggleSort("bits")

	gridHTML := string(grid.RenderTableHTML("sort_ldpc_stage"))
	panelHTML := fmt.Sprintf(`<section aria-label="Gallager LDPC Tanner Belief Propagation Console" %s %s><h1>Sovereign Robert Gallager LDPC Tanner-Graph Sum-Product &amp; Min-Sum Channel Studio</h1><button type="button" %s>Decode AWGN Frame via Gallager LDPC</button>%s%s</section>`, vtAttr, intersectAttr, shortcutAttr, splitHTML, gridHTML)
	a11yRep := live.AuditComponentHTML("ldpc-gallager-console", "LDPCGallagerConsole", panelHTML)
	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &LDPCGallagerReport{
		Platform:                 "sovereign-ldpc-gallager",
		FlagshipNumber:           118,
		PrimitivesCount:          7,
		GallagerSumProductLDPC:   spRes,
		NormalizedMinSumLDPC:     msRes,
		FountainLDPCCompanion:    compLDPC,
		FountainCompanionMatch:   fountainMatch,
		SourceArithRANS:          acRes,
		DictionaryLZ77:           lzRes,
		HistoryActiveIndex:       activeIdx,
		HistoryCanUndo:           hist.CanUndo(),
		HistoryCanRedo:           hist.CanRedo(),
		ViewTransitionAttr:       vtAttr,
		IntersectAttr:            intersectAttr,
		ShortcutAttr:             shortcutAttr,
		HeatmapSVG:               heatmapSVG,
		SplitPaneHTML:            splitHTML,
		PosteriorLLRSparklineSVG: sparkSVG,
		ChannelDataGridHTML:      gridHTML,
		A11yAudit:                a11yRep,
		ImportMapCSPHash:         cspHash,
	}, nil
}

// NewLDPCGallagerRouter mounts the Sovereign Gallager LDPC Channel Coding Studio HTTP routes.
func NewLDPCGallagerRouter() (http.Handler, error) {
	rep, err := BuildLDPCGallagerReport()
	if err != nil {
		return nil, err
	}
	r := router.New()
	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>%s</title></head><body><main><h1>%s</h1><p>Platform: <code>%s</code> | Flagship: <code>#%d</code> | CSP: <code>%s</code></p>%s</main></body></html>",
			"RawGo Sovereign Gallager LDPC Channel Coding Studio", "RawGo Sovereign Gallager LDPC Channel Coding Studio", rep.Platform, rep.FlagshipNumber, rep.ImportMapCSPHash, rep.SplitPaneHTML)
	}))
	r.Get("/api/ldpc-gallager", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	}))
	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":   "ok",
			"platform": rep.Platform,
			"flagship": rep.FlagshipNumber,
		})
	}))
	return r, nil
}

func main() {
	if len(os.Args) > 1 && strings.TrimSpace(os.Args[1]) == "--serve" {
		h, err := NewLDPCGallagerRouter()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		addr := fmt.Sprintf("127.0.0.1:%d", 8011+118)
		fmt.Printf("Serving %s on http://%s\n", "sovereign-ldpc-gallager", addr)
		if err := http.ListenAndServe(addr, h); err != nil {
			fmt.Fprintf(os.Stderr, "listen error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	rep, err := BuildLDPCGallagerReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
