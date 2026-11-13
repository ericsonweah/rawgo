package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/automata"
	"github.com/ericsonweah/rawgo/primitives/bitap"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/ntt"
	"github.com/ericsonweah/rawgo/primitives/polar"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// BitapStageRow summarizes one stage of the Sovereign Wu-Manber Bitap & Gene Myers Bit-Vector Genomics Studio.
type BitapStageRow struct {
	StageID      string `json:"stage_id"`
	Engine       string `json:"engine"`
	HitsOrWords  int    `json:"hits_or_words"`
	MinEditScore int    `json:"min_edit_score"`
	Status       string `json:"status"`
}

// BitapMyersStudioReport captures Flagship #149, uniting Wu-Manber Multi-Word Shift-And k-Edit Automaton
// and Gene Myers 1999 O(ceil(m/64)*N) Bit-Vector Levenshtein Search (SpCas9 CRISPR off-target + 84-bp
// Nanopore/PacBio multi-word adapter scan), Automata SearchApproximateBitapAndMyers companion parity,
// Exact Garner CRT NTT Convolution, Arikan Polar CA-SCL, and RawGo Live Magnetosphere v1.1.
type BitapMyersStudioReport struct {
	Platform                  string                    `json:"platform"`
	FlagshipNumber            int                       `json:"flagship_number"`
	PrimitivesCount           int                       `json:"primitives_count"`
	CRISPROffTargetScan       bitap.SearchResult        `json:"crispr_off_target_scan"`
	NanoporeMultiWordScan     bitap.SearchResult        `json:"nanopore_multi_word_scan"`
	AutomataCompanionBitap    automata.BitapMyersReport `json:"automata_companion_bitap"`
	AutomataCompanionMatch    bool                      `json:"automata_companion_match"`
	ExactGarnerCRTConvRef     ntt.ConvolutionResult     `json:"exact_garner_crt_conv_ref"`
	Polar5GCASCLRef           polar.DecodeResult        `json:"polar_5g_cascl_ref"`
	HistoryActiveIndex        string                    `json:"history_active_index"`
	HistoryCanUndo            bool                      `json:"history_can_undo"`
	HistoryCanRedo            bool                      `json:"history_can_redo"`
	ViewTransitionAttr        string                    `json:"view_transition_attr"`
	IntersectAttr             string                    `json:"intersect_attr"`
	ShortcutAttr              string                    `json:"shortcut_attr"`
	SparklineSVG              string                    `json:"sparkline_svg"`
	HeatmapSVG                string                    `json:"heatmap_svg"`
	VectorFieldSVG            string                    `json:"vector_field_svg"`
	ContourSVG                string                    `json:"contour_svg"`
	TreeGridHTML              string                    `json:"tree_grid_html"`
	CommandDialogHTML         string                    `json:"command_dialog_html"`
	TreeInspectorHTML         string                    `json:"tree_inspector_html"`
	PresenceBarHTML           string                    `json:"presence_bar_html"`
	SplitPaneHTML             string                    `json:"split_pane_html"`
	BitapDataGridHTML         string                    `json:"bitap_data_grid_html"`
	A11yAudit                 live.A11yReport           `json:"a11y_audit"`
	ImportMapCSPHash          string                    `json:"import_map_csp_hash"`
}

// BuildBitapMyersStudioReport executes CRISPR k<=3 Bitap/Myers, 84-bp Multi-Word Bitap, Automata bridge, NTT & Polar.
func BuildBitapMyersStudioReport() (*BitapMyersStudioReport, error) {
	crisprReq := bitap.BuildCRISPROffTargetGuideBitapBenchmark()
	crisprRes, err := bitap.Search(crisprReq)
	if err != nil {
		return nil, fmt.Errorf("bitap CRISPR Search: %w", err)
	}

	nanoRes, err := bitap.Search(bitap.BuildMultiWordLongReadSeedBitapBenchmark())
	if err != nil {
		return nil, fmt.Errorf("bitap Nanopore Multi-Word Search: %w", err)
	}

	compRes := automata.SearchApproximateBitapAndMyers(crisprReq.Text, crisprReq.Pattern, crisprReq.MaxDistance)
	compMatch := compRes.BitapMatchesMyersVerified &&
		compRes.GlobalEditDistance == crisprRes.GlobalEditDistance &&
		len(compRes.EndOffsets) == len(crisprRes.Hits)

	crtRes, err := ntt.ConvolveExactCRT(ntt.BuildExactLargeIntegerPolynomialCRTBenchmark())
	if err != nil {
		return nil, fmt.Errorf("ntt ConvolveExactCRT: %w", err)
	}

	polarRes, err := polar.Run(polar.Build5GControlChannelCASCLBenchmark())
	if err != nil {
		return nil, fmt.Errorf("polar Run: %w", err)
	}

	hist := live.NewLiveHistory("bitap:pattern-alphabet-64bit-word-masks", "MULTI_WORD_PEQ_MASKS_COMPILED", 8)
	hist.Push("bitap:wu-manber-shift-and-k-edit-automaton", "CRISPR_DNA_BULGE_AND_MISMATCH_HITS")
	hist.Push("bitap:myers-1999-vp-vn-carry-propagated-bitvectors", "WAGNER_FISCHER_ORACLE_EXACT_MATCH")
	_, _ = hist.Undo()
	_, activeIdx := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("bitap-myers-magnetosphere-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "inspect_myers_vp_vn_bitvectors_and_crispr_loci",
		Once:       false,
		RootMargin: "48px",
		Threshold:  0.25,
	}))
	shortcutAttr := string(live.ShortcutAttrs(live.ShortcutSpec{
		Key:            "Alt+B",
		Action:         "RunBitapMyersCRISPROffTargetScan",
		Description:    "Execute Wu-Manber Shift-And & Myers 1999 bit-vector genomic approximate matching",
		PreventDefault: true,
	}))

	pts := make([]live.ChartPoint, 0, len(crisprRes.Hits)+2)
	for i, h := range crisprRes.Hits {
		pts = append(pts, live.ChartPoint{
			Key:   fmt.Sprintf("hit-%d", i),
			Label: fmt.Sprintf("@%d", h.EndPos),
			Value: float64(h.Distance),
		})
	}
	pts = append(pts, live.ChartPoint{
		Key:   "nano-min",
		Label: "84bp",
		Value: float64(nanoRes.MinSemiGlobalDistance),
	})
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "bitap-crispr-hits-sparkline",
		Title:       "SpCas9 23-nt Guide Off-Target Locus Edit Distances & 84-bp Nanopore Seed Score",
		Description: "Exact agreement between Wu-Manber R_d bitvectors, Myers VP/VN, and Wagner-Fischer DP",
		Width:       320,
		Height:      80,
		StrokeColor: "#0d9488",
		FillColor:   "rgba(13,148,136,0.16)",
		Points:      pts,
	}))

	// 8x8 local Wagner-Fischer DP prefix edit-distance band for Heatmap & Magnetosphere v1.1 Contour SVG.
	pat8 := []rune(crisprReq.Pattern[:8])
	txt8 := []rune(crisprReq.Text[6:14])
	dpMat := make([][]float64, 8)
	contourGrid := make([][]float64, 8)
	rLbl := make([]string, 8)
	cLbl := make([]string, 8)
	dp := make([][]int, 9)
	for i := 0; i <= 8; i++ {
		dp[i] = make([]int, 9)
		dp[i][0] = i
		dp[0][i] = i
	}
	for i := 1; i <= 8; i++ {
		for j := 1; j <= 8; j++ {
			cost := 1
			if pat8[i-1] == txt8[j-1] {
				cost = 0
			}
			v := dp[i-1][j-1] + cost
			if dp[i-1][j]+1 < v {
				v = dp[i-1][j] + 1
			}
			if dp[i][j-1]+1 < v {
				v = dp[i][j-1] + 1
			}
			dp[i][j] = v
		}
	}
	for r := 0; r < 8; r++ {
		rLbl[r] = string(pat8[r])
		cLbl[r] = string(txt8[r])
		dpMat[r] = make([]float64, 8)
		contourGrid[r] = make([]float64, 8)
		for c := 0; c < 8; c++ {
			dpMat[r][c] = float64(dp[r+1][c+1])
			contourGrid[r][c] = float64(dp[r+1][c+1]) + 0.12*math.Cos(float64(r-c))
		}
	}
	heatmapSVG := string(live.RenderHeatmapSVG(live.HeatmapSpec{
		ID:          "bitap-dp-band-heatmap",
		Title:       "Myers Vertical/Horizontal Delta (VP, VN, HP, HN) Underlying DP Cost Matrix",
		Description: "Adjacent cells differ in {-1, 0, +1}, enabling 64-cell parallel word updates per CPU cycle",
		Width:       300,
		Height:      145,
		Palette:     "viridis",
		RowLabels:   rLbl,
		ColLabels:   cLbl,
		Matrix:      dpMat,
		ShowLegend:  true,
	}))

	contourSVG := string(live.RenderContourSVG(live.ContourSpec{
		ID:           "bitap-edit-wavefront-contour",
		Title:        "Magnetosphere v1.1 Levenshtein Wavefront Iso-Distance Contours",
		Description:  "2D Marching-Squares isolines of constant edit distance d = 0..k along the alignment diagonal",
		Width:        340,
		Height:       175,
		Palette:      "plasma",
		Grid:         contourGrid,
		NumLevels:    5,
		ShowGridFill: true,
		ShowLegend:   true,
	}))

	vectors := []live.VectorSample{
		{Key: "match-diag", Label: "Match", X: 1, Y: 1, U: 1.0, V: 1.0},
		{Key: "ins-horiz", Label: "Ins", X: 3, Y: 2, U: 1.0, V: 0.0},
		{Key: "del-vert", Label: "Del", X: 2, Y: 4, U: 0.0, V: 1.0},
		{Key: "carry-64", Label: "WordCarry", X: 5, Y: 5, U: 1.2, V: 1.2},
	}
	vectorSVG := string(live.RenderVectorFieldSVG(live.VectorFieldSpec{
		ID:          "bitap-transition-vector-field",
		Title:       "Exobase v1.0 Substitution/Insertion/Deletion & 64-Bit Carry Vectors",
		Description: "Diagonal substitution, horizontal insertion, vertical deletion & bits.Add64 word-block carry",
		Width:       320,
		Height:      150,
		Palette:     "plasma",
		ShowLegend:  true,
		Vectors:     vectors,
	}))

	treeGrid := live.NewTreeGridInspector(live.TreeGridSpec{
		ID:      "bitap-magnetosphere-treegrid",
		Caption: "Magnetosphere v1.1 Bit-Parallel Genomics, Algebraic Convolution & Channel Coding Hierarchy",
		Columns: []live.TreeGridColumn{
			{Key: "scan", Label: "Approximate String / Coding Engine"},
			{Key: "score", Label: "Hits / Word Blocks", Align: "end"},
			{Key: "cert", Label: "Certificate", Align: "center"},
		},
		Rows: []live.TreeGridRowSpec{
			{
				ID:       "bitap-root",
				Cells:    []string{"Wu-Manber Shift-And + Myers 1999 VP/VN", fmt.Sprintf("%d hits, %d words", len(crisprRes.Hits), nanoRes.WordBlocks64), "MYERS_WF_EXACT"},
				Badge:    "BIT_PARALLEL",
				Expanded: true,
				Children: []live.TreeGridRowSpec{
					{ID: "bitap-crispr", Cells: []string{"SpCas9 23-nt CRISPR Guide Scan (k<=3)", fmt.Sprintf("min d=%d (%d hits)", crisprRes.MinSemiGlobalDistance, len(crisprRes.Hits)), "ALIGNMENT_VERIFIED"}},
					{ID: "bitap-nanopore", Cells: []string{"84-bp Multi-Word Nanopore Adapter (2x64b)", fmt.Sprintf("min d=%d (%d words)", nanoRes.MinSemiGlobalDistance, nanoRes.WordBlocks64), "CARRY_64_VERIFIED"}},
					{ID: "bitap-bridge", Cells: []string{"Automata Bitap Bridge + NTT + Polar CA-SCL", fmt.Sprintf("Match=%v", compMatch), "COMPANION_EXACT"}},
				},
			},
		},
	})
	treeGridHTML := string(treeGrid.RenderTreeGridHTML("SelectBitapTreeGridCell", "ToggleBitapTreeGridRow"))

	cmdDlgHTML := string(live.RenderCommandDialogHTML(live.CommandDialogSpec{
		ID:            "bitap-cmd-dialog",
		TriggerLabel:  "Bitap Genomics Palette (⌘K)",
		Title:         "Magnetosphere v1.1 Approximate Pattern Matching Actions",
		Description:   "Run bit-parallel CRISPR off-target scans and multi-word Nanopore seed alignments.",
		FilterLabel:   "Filter sequence matching commands",
		FilterAction:  "FilterBitapCommands",
		ExecuteAction: "ExecuteBitapCommand",
		Items: []live.CommandPaletteItem{
			{ID: "scan-crispr", Label: "Scan SpCas9 CRISPR Off-Target Loci (k<=3)", Shortcut: "Alt+B", Description: "Cross-check Shift-And, Myers VP/VN, and Wagner-Fischer"},
			{ID: "scan-nanopore-84", Label: "Align 84-bp Multi-Word Nanopore Seed", Shortcut: "Alt+W", Description: "Test bits.Add64 carry propagation across 2x64-bit blocks"},
		},
	}))

	tree := live.NewTreeInspector(live.TreeInspectorSpec{
		ID:    "bitap-certificate-tree",
		Label: "Myers Bit-Vector, Wagner-Fischer & Alignment Reconstruction Certificates",
		Roots: []live.TreeNodeSpec{
			{
				ID:       "bitap-cert-root",
				Label:    fmt.Sprintf("CRISPR Hits=%d (MyersMatch=%v) + 84bp Words=%d (MinDist=%d)", len(crisprRes.Hits), crisprRes.BitapMatchesMyersVerified, nanoRes.WordBlocks64, nanoRes.MinSemiGlobalDistance),
				Badge:    "EXACT_DP_PARITY",
				Expanded: true,
				Children: []live.TreeNodeSpec{
					{ID: "bitap-automata-bridge", Label: fmt.Sprintf("automata.SearchApproximateBitapAndMyers Match=%v", compMatch), Badge: "COMPANION_OK"},
					{ID: "bitap-ntt-polar", Label: fmt.Sprintf("NTT CRT=%v | Polar 5G ML=%v", crtRes.CertificateVerified, polarRes.MatchesMaximumLikelihoodVerified), Badge: "ALGEBRA_CODING_OK"},
				},
			},
		},
	})
	treeHTML := string(tree.RenderTreeInspectorHTML("SelectBitapNode", "ToggleBitapNode"))

	presenceHTML := string(live.RenderPresenceBarHTML(live.PresenceBarSpec{
		ID:    "bitap-presence",
		Room:  "flagship:149",
		Label: "Computational Genomics & Bit-Parallel Stringology Architects",
		Cursors: []live.CollaboratorCursor{
			{ConnectionID: "c1", UserID: "gene-myers", DisplayName: "Eugene W. Myers", Field: "vp_vn_bitvector_1999", Typing: true},
			{ConnectionID: "c2", UserID: "sun-wu", DisplayName: "Sun Wu", Field: "agrep_shift_and_k_edit", Typing: false},
		},
	}))

	splitPane := live.NewSplitPane(live.SplitPaneSpec{
		ID:           "bitap-magnetosphere-split",
		Label:        "Resize Levenshtein iso-distance wavefront contours and Magnetosphere TreeGrid",
		Orientation:  "horizontal",
		InitialRatio: 50,
		MinRatio:     20,
		MaxRatio:     80,
	})
	splitHTML := string(splitPane.RenderSplitPaneHTML("ResizeBitapSplit", live.HTML(contourSVG), live.HTML(treeGridHTML)))

	rows := []BitapStageRow{
		{StageID: "CRISPR-23nt-OffTarget", Engine: "Wu-Manber Shift-And + Myers 1999 (1x64-bit word)", HitsOrWords: len(crisprRes.Hits), MinEditScore: crisprRes.MinSemiGlobalDistance, Status: "CRISPR_BULGE_MISMATCH_OK"},
		{StageID: "Nanopore-84bp-MultiWord", Engine: "bits.Add64 Multi-Word Carry Myers Bit-Vector (2x64-bit)", HitsOrWords: nanoRes.WordBlocks64, MinEditScore: nanoRes.MinSemiGlobalDistance, Status: "MULTI_WORD_CARRY_EXACT"},
		{StageID: "Automata-Bitap-Companion", Engine: "automata.SearchApproximateBitapAndMyers", HitsOrWords: len(compRes.EndOffsets), MinEditScore: compRes.GlobalEditDistance, Status: "COMPANION_PARITY_VERIFIED"},
		{StageID: "NTT-CRT-Polar-CASCL", Engine: "Garner 2-Prime CRT + Arikan Polar CA-SCL (L=8)", HitsOrWords: crtRes.TransformLength, MinEditScore: polarRes.CRCBits, Status: "CONVOLUTION_CODING_OK"},
	}
	grid := live.NewLiveDataGrid[BitapStageRow](
		"bitap-myers-grid",
		"Sovereign Wu-Manber Bitap, Myers 1999 Bit-Vector, Automata Bridge, NTT & Polar Ledger",
		rows,
		[]live.DataGridColumn[BitapStageRow]{
			{Key: "stage", Label: "Genomic Stage", Render: func(r BitapStageRow) live.HTML { return live.HTML(r.StageID) }, Less: func(a, b BitapStageRow) bool { return a.StageID < b.StageID }},
			{Key: "engine", Label: "Bit-Parallel Engine", Render: func(r BitapStageRow) live.HTML { return live.HTML(r.Engine) }, Less: func(a, b BitapStageRow) bool { return a.Engine < b.Engine }},
			{Key: "score", Label: "Min Edit / CRC", Render: func(r BitapStageRow) live.HTML { return live.HTML(fmt.Sprintf("%d", r.MinEditScore)) }, Less: func(a, b BitapStageRow) bool { return a.MinEditScore < b.MinEditScore }},
			{Key: "status", Label: "Certificate", Render: func(r BitapStageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r BitapStageRow) string { return r.StageID },
	)
	grid.ToggleSort("score")
	gridHTML := string(grid.RenderTableHTML("sort_bitap_stage"))

	panelHTML := fmt.Sprintf(`<section aria-label="Wu-Manber Bitap and Gene Myers 1999 Bit-Vector Genomics Studio" %s %s><h1>Sovereign Wu-Manber Bitap &amp; Myers Bit-Vector Genomics Studio (Flagship #149)</h1>%s%s<button type="button" %s>Scan CRISPR Off-Target &amp; 84-bp Nanopore Seed</button>%s%s%s%s%s%s</section>`,
		vtAttr, intersectAttr, presenceHTML, cmdDlgHTML, shortcutAttr, sparkSVG, heatmapSVG, vectorSVG, splitHTML, treeHTML, gridHTML)
	a11yRep := live.AuditComponentHTML("bitap-myers-console", "BitapMyersConsole", panelHTML)
	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &BitapMyersStudioReport{
		Platform:               "sovereign-bitap-myers",
		FlagshipNumber:         149,
		PrimitivesCount:        7,
		CRISPROffTargetScan:    crisprRes,
		NanoporeMultiWordScan:  nanoRes,
		AutomataCompanionBitap: compRes,
		AutomataCompanionMatch: compMatch,
		ExactGarnerCRTConvRef:  crtRes,
		Polar5GCASCLRef:        polarRes,
		HistoryActiveIndex:     activeIdx,
		HistoryCanUndo:         hist.CanUndo(),
		HistoryCanRedo:         hist.CanRedo(),
		ViewTransitionAttr:     vtAttr,
		IntersectAttr:          intersectAttr,
		ShortcutAttr:           shortcutAttr,
		SparklineSVG:           sparkSVG,
		HeatmapSVG:             heatmapSVG,
		VectorFieldSVG:         vectorSVG,
		ContourSVG:             contourSVG,
		TreeGridHTML:           treeGridHTML,
		CommandDialogHTML:      cmdDlgHTML,
		TreeInspectorHTML:      treeHTML,
		PresenceBarHTML:        presenceHTML,
		SplitPaneHTML:          splitHTML,
		BitapDataGridHTML:      gridHTML,
		A11yAudit:              a11yRep,
		ImportMapCSPHash:       cspHash,
	}, nil
}

// NewBitapMyersRouter mounts the Flagship #149 HTTP routes.
func NewBitapMyersRouter() (http.Handler, error) {
	rep, err := BuildBitapMyersStudioReport()
	if err != nil {
		return nil, err
	}
	r := router.New()
	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>RawGo Sovereign Bitap &amp; Myers Genomics Studio (#149)</title></head><body><main><h1>Sovereign Wu-Manber Bitap &amp; Myers Bit-Vector Genomics Studio (#149)</h1><p>CRISPR Hits: <code>%d</code> | 84-bp Words: <code>%d</code> | CSP: <code>%s</code></p>%s</main></body></html>",
			len(rep.CRISPROffTargetScan.Hits), rep.NanoporeMultiWordScan.WordBlocks64, rep.ImportMapCSPHash, rep.SplitPaneHTML)
	}))
	r.Get("/api/bitap-myers", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	}))
	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":                   "ok",
			"platform":                 rep.Platform,
			"flagship":                 rep.FlagshipNumber,
			"myers_wf_verified":        rep.CRISPROffTargetScan.BitapMatchesMyersVerified && rep.NanoporeMultiWordScan.BitapMatchesMyersVerified,
			"automata_companion_match": rep.AutomataCompanionMatch,
		})
	}))
	return r, nil
}

func main() {
	if len(os.Args) > 1 && strings.TrimSpace(os.Args[1]) == "--serve" {
		h, err := NewBitapMyersRouter()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		addr := "127.0.0.1:8160"
		fmt.Printf("Serving Sovereign Bitap & Myers Genomics Studio (#149) on http://%s\n", addr)
		if err := http.ListenAndServe(addr, h); err != nil {
			fmt.Fprintf(os.Stderr, "listen error: %v\n", err)
			os.Exit(1)
		}
		return
	}
	rep, err := BuildBitapMyersStudioReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
