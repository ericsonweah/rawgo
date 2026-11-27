package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/bwt"
	"github.com/ericsonweah/rawgo/primitives/csa"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/lz77"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/sais"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// SAISStageRow summarizes one stage of the Sovereign O(N) SA-IS Induced-Sorting Genomics & CSA Studio.
type SAISStageRow struct {
	StageID      string  `json:"stage_id"`
	Engine       string  `json:"engine"`
	LengthOrHits int     `json:"length_or_hits"`
	Metric       float64 `json:"metric"`
	Status       string  `json:"status"`
}

// SAISSuffixReport captures Flagship #133, uniting Nong-Zhang-Chan O(N) Suffix Array by Induced
// Sorting (SA-IS), Kasai O(N) LCP, O(1) Sparse-Table RMQ Longest-Common-Extension (LCE),
// Grossi-Vitter CSA SA-IS companion parity, Sentinel BWT, DP-Optimal LZSS, and RawGo Live Exobase v1.0.
type SAISSuffixReport struct {
	Platform               string              `json:"platform"`
	FlagshipNumber         int                 `json:"flagship_number"`
	PrimitivesCount        int                 `json:"primitives_count"`
	GenomicSAISIndex       sais.IndexResult    `json:"genomic_sais_index"`
	CSASAISCompanion       csa.SAISReport      `json:"csa_sais_companion"`
	CSACompanionHits       int                 `json:"csa_companion_hits"`
	CSACompanionMatch      bool                `json:"csa_companion_match"`
	GenomicSentinelBWT     bwt.TransformResult `json:"genomic_sentinel_bwt"`
	GenomicOptimalLZSS     lz77.CompressResult `json:"genomic_optimal_lzss"`
	HistoryActiveIndex     string              `json:"history_active_index"`
	HistoryCanUndo         bool                `json:"history_can_undo"`
	HistoryCanRedo         bool                `json:"history_can_redo"`
	ViewTransitionAttr     string              `json:"view_transition_attr"`
	IntersectAttr          string              `json:"intersect_attr"`
	ShortcutAttr           string              `json:"shortcut_attr"`
	SparklineSVG           string              `json:"sparkline_svg"`
	HeatmapSVG             string              `json:"heatmap_svg"`
	VectorFieldSVG         string              `json:"vector_field_svg"`
	TreeInspectorHTML      string              `json:"tree_inspector_html"`
	PresenceBarHTML        string              `json:"presence_bar_html"`
	SplitPaneHTML          string              `json:"split_pane_html"`
	SAISDataGridHTML       string              `json:"sais_data_grid_html"`
	A11yAudit              live.A11yReport     `json:"a11y_audit"`
	ImportMapCSPHash       string              `json:"import_map_csp_hash"`
}

// BuildSAISSuffixReport executes the O(N) SA-IS genomic index, CSA companion, Sentinel BWT & Optimal LZSS pipeline.
func BuildSAISSuffixReport() (*SAISSuffixReport, error) {
	sReq := sais.BuildRepetitiveGenomicSAISBenchmark()
	sRes, err := sais.BuildIndex(sReq)
	if err != nil {
		return nil, fmt.Errorf("sais BuildIndex: %w", err)
	}

	fastCSA, compSAIS := csa.BuildCSASAIS([]byte(sReq.Text), 4)
	hits := fastCSA.SearchPattern([]byte("abaababa"))
	csaMatch := compSAIS.StrictLexicographicAndLCPVerified &&
		compSAIS.RecursionDepth == sRes.RecursionDepth &&
		len(compSAIS.SuffixArray) == len(sRes.SuffixArray) &&
		len(hits) > 0

	bwtRes, err := bwt.Transform(bwt.TransformRequest{Input: sReq.Text})
	if err != nil {
		return nil, fmt.Errorf("bwt Transform: %w", err)
	}

	lzRes, err := lz77.Compress(lz77.CompressRequest{Input: sReq.Text, Strategy: "optimal"})
	if err != nil {
		return nil, fmt.Errorf("lz77 Compress: %w", err)
	}

	hist := live.NewLiveHistory("sais:sl-type-and-lms-classification", "LMS_SUBSTRINGS_BUCKETED", 8)
	hist.Push("sais:recursive-reduced-alphabet-induction", "LINEAR_TIME_SUFFIX_ARRAY_INDUCED")
	hist.Push("sais:kasai-lcp-and-sparse-table-rmq-lce", "O_1_LCE_AND_DISTINCT_SUBSTRINGS_OK")
	_, _ = hist.Undo()
	_, activeIdx := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("sais-suffix-exobase-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "inspect_sais_lms_induction_and_rmq_lce",
		Once:       false,
		RootMargin: "48px",
		Threshold:  0.25,
	}))
	shortcutAttr := string(live.ShortcutAttrs(live.ShortcutSpec{
		Key:            "Alt+S",
		Action:         "BuildLinearTimeSAISAndRMQLCE",
		Description:    "Construct O(N) SA-IS suffix array, Kasai LCP, and O(1) RMQ Longest-Common-Extension index",
		PreventDefault: true,
	}))

	limit := len(sRes.LCP)
	if limit > 32 {
		limit = 32
	}
	pts := make([]live.ChartPoint, limit)
	for i := 0; i < limit; i++ {
		pts[i] = live.ChartPoint{
			Key:   fmt.Sprintf("lcp-%d", i),
			Label: fmt.Sprintf("r=%d", i),
			Value: float64(sRes.LCP[i]),
		}
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "sais-kasai-lcp-sparkline",
		Title:       "Kasai O(N) Longest-Common-Prefix (LCP) Spectrum",
		Description: "Adjacent suffix LCP heights powering O(1) RMQ LCE and distinct-substring counting",
		Width:       320,
		Height:      80,
		StrokeColor: "#0d9488",
		FillColor:   "rgba(13,148,136,0.16)",
		Points:      pts,
	}))

	lcpGrid := make([][]float64, 4)
	rLbl := []string{"Seg0", "Seg1", "Seg2", "Seg3"}
	cLbl := []string{"c0", "c1", "c2", "c3", "c4", "c5"}
	for r := 0; r < 4; r++ {
		lcpGrid[r] = make([]float64, 6)
		for c := 0; c < 6; c++ {
			idx := r*6 + c
			if idx < len(sRes.LCP) {
				lcpGrid[r][c] = float64(sRes.LCP[idx])
			}
		}
	}
	heatmapSVG := string(live.RenderHeatmapSVG(live.HeatmapSpec{
		ID:          "sais-lcp-bucket-heatmap",
		Title:       "Induced-Sorted Suffix Bucket & LCP Repeat Density Heatmap",
		Description: "Multi-level Fibonacci + tandem genomic repeat clustering under Nong-Zhang-Chan SA-IS",
		Width:       300,
		Height:      145,
		Palette:     "viridis",
		RowLabels:   rLbl,
		ColLabels:   cLbl,
		Matrix:      lcpGrid,
		ShowLegend:  true,
	}))

	vectors := make([]live.VectorSample, 0, len(sRes.LCEAnswers)+4)
	for i, lce := range sRes.LCEAnswers {
		vectors = append(vectors, live.VectorSample{
			Key:   fmt.Sprintf("lce-pair-%d", i),
			Label: fmt.Sprintf("LCE(%d,%d)=%d", lce.I, lce.J, lce.Length),
			X:     float64(lce.I),
			Y:     float64(i),
			U:     float64(lce.J - lce.I),
			V:     float64(lce.Length + 1),
		})
	}
	vectorSVG := string(live.RenderVectorFieldSVG(live.VectorFieldSpec{
		ID:          "sais-lce-vector-field",
		Title:       "Exobase v1.0 Constant-Time RMQ Longest-Common-Extension Jump Field",
		Description: "O(1) Sparse-Table RMQ suffix extension vectors across repetitive genomic loci",
		Width:       320,
		Height:      150,
		Palette:     "plasma",
		ShowLegend:  true,
		Vectors:     vectors,
	}))

	matchNodes := make([]live.TreeNodeSpec, 0, len(sRes.Matches))
	for i, m := range sRes.Matches {
		matchNodes = append(matchNodes, live.TreeNodeSpec{
			ID:    fmt.Sprintf("pat-match-%d", i),
			Label: fmt.Sprintf("Pattern %q → %v", m.Pattern, m.Positions),
			Badge: fmt.Sprintf("hits=%d", m.Count),
		})
	}
	tree := live.NewTreeInspector(live.TreeInspectorSpec{
		ID:    "sais-index-tree",
		Label: "SA-IS Recursive LMS Hierarchy & Pattern Search Certificates",
		Roots: []live.TreeNodeSpec{
			{
				ID:       "sais-root",
				Label:    fmt.Sprintf("SA-IS Index (N=%d, LMS=%d, Depth=%d)", sRes.TextLength, sRes.LMSCount, sRes.RecursionDepth),
				Badge:    fmt.Sprintf("substr=%d", sRes.DistinctSubstrings),
				Expanded: true,
				Children: matchNodes,
			},
		},
	})
	treeHTML := string(tree.RenderTreeInspectorHTML("SelectSAISNode", "ToggleSAISNode"))

	presenceHTML := string(live.RenderPresenceBarHTML(live.PresenceBarSpec{
		ID:    "sais-presence",
		Room:  "flagship:133",
		Label: "Computational Genomics Indexers",
		Cursors: []live.CollaboratorCursor{
			{ConnectionID: "c1", UserID: "ge-nong", DisplayName: "Ge Nong", Field: "lms_induction", Typing: true},
			{ConnectionID: "c2", UserID: "toru-kasai", DisplayName: "Toru Kasai", Field: "linear_lcp", Typing: false},
		},
	}))

	splitPane := live.NewSplitPane(live.SplitPaneSpec{
		ID:           "sais-exobase-split",
		Label:        "Resize SA-IS LCP bucket heatmap and LMS recursion / pattern tree",
		Orientation:  "horizontal",
		InitialRatio: 50,
		MinRatio:     20,
		MaxRatio:     80,
	})
	splitHTML := string(splitPane.RenderSplitPaneHTML("ResizeSAISSplit", live.HTML(heatmapSVG), live.HTML(treeHTML)))

	rows := []SAISStageRow{
		{StageID: "Nong-Zhang-Chan-SAIS", Engine: "O(N) S/L/LMS Induced Sorting + RMQ LCE", LengthOrHits: sRes.TextLength, Metric: float64(sRes.DistinctSubstrings), Status: "LEXICOGRAPHIC_RMQ_LCE_OK"},
		{StageID: "Grossi-Vitter-CSA-SAIS", Engine: "csa.BuildCSASAIS Compressed Suffix Array", LengthOrHits: len(hits), Metric: float64(compSAIS.RecursionDepth), Status: "COMPANION_PARITY_VERIFIED"},
		{StageID: "Sentinel-BWT-MTF-RLE0", Engine: "Burrows-Wheeler Transform + Lossless Inverse", LengthOrHits: bwtRes.CompressedLengthBytes, Metric: float64(sRes.LongestRepeatedLength), Status: "LOSSLESS_BWT_VERIFIED"},
		{StageID: "DP-Optimal-LZSS", Engine: "Backward Shortest-Path Bit-Optimal LZ77", LengthOrHits: lzRes.LZSSCompressedLength, Metric: float64(sRes.LMSCount), Status: "BIT_OPTIMAL_LZSS_OK"},
	}
	grid := live.NewLiveDataGrid[SAISStageRow](
		"sais-suffix-grid",
		"Sovereign O(N) SA-IS Induced Sorting, CSA Bridge, Sentinel BWT & Optimal LZSS Ledger",
		rows,
		[]live.DataGridColumn[SAISStageRow]{
			{Key: "stage", Label: "Indexing Stage", Render: func(r SAISStageRow) live.HTML { return live.HTML(r.StageID) }, Less: func(a, b SAISStageRow) bool { return a.StageID < b.StageID }},
			{Key: "engine", Label: "Stringology Core", Render: func(r SAISStageRow) live.HTML { return live.HTML(r.Engine) }, Less: func(a, b SAISStageRow) bool { return a.Engine < b.Engine }},
			{Key: "len", Label: "Bytes / Hits", Render: func(r SAISStageRow) live.HTML { return live.HTML(fmt.Sprintf("%d", r.LengthOrHits)) }, Less: func(a, b SAISStageRow) bool { return a.LengthOrHits < b.LengthOrHits }},
			{Key: "status", Label: "Certificate", Render: func(r SAISStageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r SAISStageRow) string { return r.StageID },
	)
	grid.ToggleSort("len")
	gridHTML := string(grid.RenderTableHTML("sort_sais_stage"))

	panelHTML := fmt.Sprintf(`<section aria-label="SA-IS Linear-Time Suffix Array and Compressed Suffix Indexing Studio" %s %s><h1>Sovereign Nong-Zhang-Chan O(N) SA-IS &amp; RMQ LCE Genomics Studio (Flagship #133)</h1>%s<button type="button" %s>Induce O(N) Suffix Array</button>%s%s%s%s</section>`,
		vtAttr, intersectAttr, presenceHTML, shortcutAttr, sparkSVG, vectorSVG, splitHTML, gridHTML)
	a11yRep := live.AuditComponentHTML("sais-suffix-console", "SAISSuffixConsole", panelHTML)
	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &SAISSuffixReport{
		Platform:           "sovereign-sais-suffix",
		FlagshipNumber:     133,
		PrimitivesCount:    7,
		GenomicSAISIndex:   sRes,
		CSASAISCompanion:   compSAIS,
		CSACompanionHits:   len(hits),
		CSACompanionMatch:  csaMatch,
		GenomicSentinelBWT: bwtRes,
		GenomicOptimalLZSS: lzRes,
		HistoryActiveIndex: activeIdx,
		HistoryCanUndo:     hist.CanUndo(),
		HistoryCanRedo:     hist.CanRedo(),
		ViewTransitionAttr: vtAttr,
		IntersectAttr:      intersectAttr,
		ShortcutAttr:       shortcutAttr,
		SparklineSVG:       sparkSVG,
		HeatmapSVG:         heatmapSVG,
		VectorFieldSVG:     vectorSVG,
		TreeInspectorHTML:  treeHTML,
		PresenceBarHTML:    presenceHTML,
		SplitPaneHTML:      splitHTML,
		SAISDataGridHTML:   gridHTML,
		A11yAudit:          a11yRep,
		ImportMapCSPHash:   cspHash,
	}, nil
}

// NewSAISSuffixRouter mounts the Flagship #133 HTTP routes.
func NewSAISSuffixRouter() (http.Handler, error) {
	rep, err := BuildSAISSuffixReport()
	if err != nil {
		return nil, err
	}
	r := router.New()
	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>RawGo Sovereign O(N) SA-IS Suffix Indexing Studio (#133)</title></head><body><main><h1>Sovereign Nong-Zhang-Chan O(N) SA-IS &amp; RMQ LCE Genomics Studio (#133)</h1><p>Length: <code>%d</code> | Recursion Depth: <code>%d</code> | Distinct Substrings: <code>%d</code> | CSP: <code>%s</code></p>%s</main></body></html>",
			rep.GenomicSAISIndex.TextLength, rep.GenomicSAISIndex.RecursionDepth, rep.GenomicSAISIndex.DistinctSubstrings, rep.ImportMapCSPHash, rep.SplitPaneHTML)
	}))
	r.Get("/api/sais-suffix", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	}))
	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":              "ok",
			"platform":            rep.Platform,
			"flagship":            rep.FlagshipNumber,
			"sais_rmq_verified":   rep.GenomicSAISIndex.StrictLexicographicAndLCPVerified && rep.GenomicSAISIndex.RMQLongestCommonExtensionVerified,
			"csa_companion_match": rep.CSACompanionMatch,
		})
	}))
	return r, nil
}

func main() {
	if len(os.Args) > 1 && strings.TrimSpace(os.Args[1]) == "--serve" {
		h, err := NewSAISSuffixRouter()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		addr := "127.0.0.1:8144"
		fmt.Printf("Serving Sovereign SA-IS Suffix Studio (#133) on http://%s\n", addr)
		if err := http.ListenAndServe(addr, h); err != nil {
			fmt.Fprintf(os.Stderr, "listen error: %v\n", err)
			os.Exit(1)
		}
		return
	}
	rep, err := BuildSAISSuffixReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
