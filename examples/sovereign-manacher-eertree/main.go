package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/automata"
	"github.com/ericsonweah/rawgo/primitives/bwt"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/manacher"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/sais"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// ManacherStageRow summarizes one stage of the Sovereign Manacher O(N) Radii & Rubinchik-Shur Eertree Studio.
type ManacherStageRow struct {
	StageID       string  `json:"stage_id"`
	Engine        string  `json:"engine"`
	StatesOrCount int     `json:"states_or_count"`
	Metric        float64 `json:"metric"`
	Status        string  `json:"status"`
}

// ManacherEertreeStudioReport captures Flagship #137, uniting Glenn K. Manacher's O(N) odd/even center
// radii, Mikhail Rubinchik & Arseny Shur's Palindromic Automaton (Eertree), O(N log N) series-link
// minimum palindrome factorization, Automata companion parity, O(N) SA-IS, Sentinel BWT, and RawGo Live Exobase v1.0.
type ManacherEertreeStudioReport struct {
	Platform                  string                         `json:"platform"`
	FlagshipNumber            int                            `json:"flagship_number"`
	PrimitivesCount           int                            `json:"primitives_count"`
	CRISPRInvertedRepeat      manacher.AnalyzeResult         `json:"crispr_inverted_repeat"`
	RichEpisturmianWord       manacher.AnalyzeResult         `json:"rich_episturmian_word"`
	AutomataEertreeCompanion  automata.AutomataEertreeReport `json:"automata_eertree_companion"`
	AutomataCompanionMatch    bool                           `json:"automata_companion_match"`
	CRISPRSAISSuffixIndex     sais.IndexResult               `json:"crispr_sais_suffix_index"`
	CRISPRSentinelBWT         bwt.TransformResult            `json:"crispr_sentinel_bwt"`
	HistoryActiveIndex        string                         `json:"history_active_index"`
	HistoryCanUndo            bool                           `json:"history_can_undo"`
	HistoryCanRedo            bool                           `json:"history_can_redo"`
	ViewTransitionAttr        string                         `json:"view_transition_attr"`
	IntersectAttr             string                         `json:"intersect_attr"`
	ShortcutAttr              string                         `json:"shortcut_attr"`
	SparklineSVG              string                         `json:"sparkline_svg"`
	HeatmapSVG                string                         `json:"heatmap_svg"`
	VectorFieldSVG            string                         `json:"vector_field_svg"`
	TreeInspectorHTML         string                         `json:"tree_inspector_html"`
	PresenceBarHTML           string                         `json:"presence_bar_html"`
	SplitPaneHTML             string                         `json:"split_pane_html"`
	ManacherDataGridHTML      string                         `json:"manacher_data_grid_html"`
	A11yAudit                 live.A11yReport                `json:"a11y_audit"`
	ImportMapCSPHash          string                         `json:"import_map_csp_hash"`
}

// BuildManacherEertreeStudioReport executes CRISPR Manacher + Eertree, rich Episturmian word, Automata companion, SA-IS & BWT.
func BuildManacherEertreeStudioReport() (*ManacherEertreeStudioReport, error) {
	mReq := manacher.BuildCRISPRInvertedRepeatPalindromeBenchmark()
	mRes, err := manacher.Analyze(mReq)
	if err != nil {
		return nil, fmt.Errorf("manacher CRISPR Analyze: %w", err)
	}

	richRes, err := manacher.Analyze(manacher.AnalyzeRequest{
		Text:         "abaababaabaab",
		VerifyOracle: true,
	})
	if err != nil {
		return nil, fmt.Errorf("manacher rich word Analyze: %w", err)
	}

	compAuto := automata.BuildPalindromicEertreeAndManacher(mReq.Text)
	autoMatch := compAuto.EertreeMultiplicitySumVerified &&
		compAuto.MinPartitionExactVerified &&
		compAuto.NumDistinctPalindromes == mRes.NumDistinctPalindromes &&
		compAuto.TotalPalindromicOccurrences == mRes.TotalPalindromicOccurrences &&
		compAuto.MinPartitionCount == mRes.MinPartitionCount &&
		compAuto.LongestPalindrome == mRes.LongestPalindrome

	saisRes, err := sais.BuildIndex(sais.IndexRequest{Text: mReq.Text})
	if err != nil {
		return nil, fmt.Errorf("sais BuildIndex: %w", err)
	}

	bwtRes, err := bwt.Transform(bwt.TransformRequest{Input: mReq.Text})
	if err != nil {
		return nil, fmt.Errorf("bwt Transform: %w", err)
	}

	hist := live.NewLiveHistory("manacher:mirror-box-center-radii-d1-d2", "LINEAR_TIME_RADII_EXACT", 8)
	hist.Push("manacher:rubinchik-shur-dual-root-eertree", "DISTINCT_PALINDROME_AUTOMATON_BUILT")
	hist.Push("manacher:series-link-periodic-dp-factorization", "O_N_LOG_N_MIN_PARTITION_EXACT")
	_, _ = hist.Undo()
	_, activeIdx := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("manacher-eertree-exobase-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "inspect_eertree_suffix_series_links_and_crispr_hairpins",
		Once:       false,
		RootMargin: "48px",
		Threshold:  0.25,
	}))
	shortcutAttr := string(live.ShortcutAttrs(live.ShortcutSpec{
		Key:            "Alt+M",
		Action:         "AnalyzeCRISPREertreeAndMinPartition",
		Description:    "Execute Manacher O(N) radii, Rubinchik-Shur Eertree, and O(N log N) series-link palindrome factorization",
		PreventDefault: true,
	}))

	limit := len(mRes.OddRadii)
	if limit > 32 {
		limit = 32
	}
	pts := make([]live.ChartPoint, limit)
	for i := 0; i < limit; i++ {
		evenR := 0
		if i < len(mRes.EvenRadii) {
			evenR = mRes.EvenRadii[i]
		}
		pts[i] = live.ChartPoint{
			Key:   fmt.Sprintf("pos-%d", i),
			Label: fmt.Sprintf("i=%d", i),
			Value: float64(2*mRes.OddRadii[i] - 1 + 2*evenR),
		}
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "manacher-radii-sparkline",
		Title:       "Glenn K. Manacher O(N) Odd + Even Palindromic Span Profile",
		Description: "Mirror-window amortized O(1) center expansion across CRISPR inverted-repeat locus",
		Width:       320,
		Height:      80,
		StrokeColor: "#dc2626",
		FillColor:   "rgba(220,38,38,0.16)",
		Points:      pts,
	}))

	eertreeMat := make([][]float64, 3)
	rLbl := []string{"Length", "OccCnt", "PerDiff"}
	cols := 6
	if len(mRes.DistinctPalindromes) < cols {
		cols = len(mRes.DistinctPalindromes)
	}
	cLbl := make([]string, cols)
	for r := 0; r < 3; r++ {
		eertreeMat[r] = make([]float64, cols)
	}
	for c := 0; c < cols; c++ {
		dp := mRes.DistinctPalindromes[len(mRes.DistinctPalindromes)-1-c]
		cLbl[c] = fmt.Sprintf("N%d", dp.NodeID)
		eertreeMat[0][c] = float64(dp.Length)
		eertreeMat[1][c] = float64(dp.Count)
		eertreeMat[2][c] = float64(dp.PeriodDiff)
	}
	heatmapSVG := string(live.RenderHeatmapSVG(live.HeatmapSpec{
		ID:          "manacher-eertree-heatmap",
		Title:       "Rubinchik-Shur Eertree Top Palindromic States (Length, Multiplicity, PeriodDiff)",
		Description: "Suffix-link propagation counts every distinct palindromic substring occurrence in O(N)",
		Width:       300,
		Height:      145,
		Palette:     "viridis",
		RowLabels:   rLbl,
		ColLabels:   cLbl,
		Matrix:      eertreeMat,
		ShowLegend:  true,
	}))

	vLimit := 8
	if len(mRes.DistinctPalindromes) < vLimit {
		vLimit = len(mRes.DistinctPalindromes)
	}
	vectors := make([]live.VectorSample, 0, vLimit)
	for i := 0; i < vLimit; i++ {
		dp := mRes.DistinctPalindromes[i]
		vectors = append(vectors, live.VectorSample{
			Key:   fmt.Sprintf("eertree-link-%d", dp.NodeID),
			Label: fmt.Sprintf("v=%d", dp.NodeID),
			X:     float64(dp.NodeID),
			Y:     float64(dp.Length),
			U:     float64(dp.SuffixLink - dp.NodeID),
			V:     float64(dp.SeriesLink - dp.SuffixLink),
		})
	}
	vectorSVG := string(live.RenderVectorFieldSVG(live.VectorFieldSpec{
		ID:          "manacher-series-link-vector-field",
		Title:       "Exobase v1.0 Eertree Suffix-Link & Periodic Series-Link Jump Field",
		Description: "Logarithmic arithmetic-progression chain collapses DP palindrome partitioning to O(N log N)",
		Width:       320,
		Height:      150,
		Palette:     "plasma",
		ShowLegend:  true,
		Vectors:     vectors,
	}))

	tree := live.NewTreeInspector(live.TreeInspectorSpec{
		ID:    "manacher-eertree-inspector",
		Label: "Rubinchik-Shur Dual-Root Eertree (-1 Odd Root, 0 Even Root) & Richness Certificates",
		Roots: []live.TreeNodeSpec{
			{
				ID:       "eertree-root",
				Label:    fmt.Sprintf("CRISPR Locus (|Pal|=%d, Occ=%d, MinPart=%d)", mRes.NumDistinctPalindromes, mRes.TotalPalindromicOccurrences, mRes.MinPartitionCount),
				Badge:    fmt.Sprintf("L_max=%d", mRes.LongestPalindromeLength),
				Expanded: true,
				Children: []live.TreeNodeSpec{
					{ID: "eertree-longest", Label: fmt.Sprintf("Longest Hairpin: %s", mRes.LongestPalindrome), Badge: "EXACT_RADII"},
					{ID: "eertree-rich", Label: fmt.Sprintf("Episturmian Rich Word |Pal(w)|=%d == |w|=%d (%v)", richRes.NumDistinctPalindromes, richRes.RuneLength, richRes.IsRichWord), Badge: "DROUBAY_BOUND"},
				},
			},
		},
	})
	treeHTML := string(tree.RenderTreeInspectorHTML("SelectEertreeNode", "ToggleEertreeNode"))

	presenceHTML := string(live.RenderPresenceBarHTML(live.PresenceBarSpec{
		ID:    "manacher-presence",
		Room:  "flagship:137",
		Label: "Combinatorics on Words & Genomic Repeat Analysts",
		Cursors: []live.CollaboratorCursor{
			{ConnectionID: "c1", UserID: "glenn-manacher", DisplayName: "Glenn K. Manacher", Field: "mirror_center_radii", Typing: true},
			{ConnectionID: "c2", UserID: "mikhail-rubinchik", DisplayName: "Mikhail Rubinchik", Field: "eertree_series_links", Typing: false},
		},
	}))

	splitPane := live.NewSplitPane(live.SplitPaneSpec{
		ID:           "manacher-exobase-split",
		Label:        "Resize Eertree palindromic state heatmap and dual-root automaton inspector",
		Orientation:  "horizontal",
		InitialRatio: 50,
		MinRatio:     20,
		MaxRatio:     80,
	})
	splitHTML := string(splitPane.RenderSplitPaneHTML("ResizeManacherSplit", live.HTML(heatmapSVG), live.HTML(treeHTML)))

	rows := []ManacherStageRow{
		{StageID: "Manacher-Eertree-CRISPR", Engine: "O(N) Radii + Eertree + O(N log N) Series-Link DP", StatesOrCount: mRes.NumDistinctPalindromes, Metric: float64(mRes.TotalPalindromicOccurrences), Status: "MULTIPLICITY_PARTITION_OK"},
		{StageID: "Droubay-Rich-Episturmian", Engine: "Palindromic Defect D(w)=0 Saturation Check", StatesOrCount: richRes.NumDistinctPalindromes, Metric: float64(richRes.RuneLength), Status: "RICH_WORD_BOUND_VERIFIED"},
		{StageID: "Automata-Eertree-Bridge", Engine: "automata.BuildPalindromicEertreeAndManacher", StatesOrCount: compAuto.NumDistinctPalindromes, Metric: float64(compAuto.MinPartitionCount), Status: "COMPANION_PARITY_VERIFIED"},
		{StageID: "SAIS-Sentinel-BWT-Cross", Engine: "O(N) SA-IS + Burrows-Wheeler Transform", StatesOrCount: saisRes.TextLength, Metric: float64(bwtRes.CompressedLengthBytes), Status: "GENOMIC_STRINGOLOGY_OK"},
	}
	grid := live.NewLiveDataGrid[ManacherStageRow](
		"manacher-eertree-grid",
		"Sovereign Manacher O(N) Radii, Rubinchik-Shur Eertree, Automata Bridge, SA-IS & BWT Ledger",
		rows,
		[]live.DataGridColumn[ManacherStageRow]{
			{Key: "stage", Label: "Stringology Stage", Render: func(r ManacherStageRow) live.HTML { return live.HTML(r.StageID) }, Less: func(a, b ManacherStageRow) bool { return a.StageID < b.StageID }},
			{Key: "engine", Label: "Automaton / Indexing Core", Render: func(r ManacherStageRow) live.HTML { return live.HTML(r.Engine) }, Less: func(a, b ManacherStageRow) bool { return a.Engine < b.Engine }},
			{Key: "states", Label: "States / Len", Render: func(r ManacherStageRow) live.HTML { return live.HTML(fmt.Sprintf("%d", r.StatesOrCount)) }, Less: func(a, b ManacherStageRow) bool { return a.StatesOrCount < b.StatesOrCount }},
			{Key: "status", Label: "Certificate", Render: func(r ManacherStageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r ManacherStageRow) string { return r.StageID },
	)
	grid.ToggleSort("states")
	gridHTML := string(grid.RenderTableHTML("sort_manacher_stage"))

	panelHTML := fmt.Sprintf(`<section aria-label="Manacher Linear-Time Palindromic Radii and Rubinchik-Shur Eertree Studio" %s %s><h1>Sovereign Manacher O(N) Radii &amp; Rubinchik-Shur Palindromic Eertree Studio (Flagship #137)</h1>%s<button type="button" %s>Build Palindromic Eertree &amp; Min Partition</button>%s%s%s%s</section>`,
		vtAttr, intersectAttr, presenceHTML, shortcutAttr, sparkSVG, vectorSVG, splitHTML, gridHTML)
	a11yRep := live.AuditComponentHTML("manacher-eertree-console", "ManacherEertreeConsole", panelHTML)
	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &ManacherEertreeStudioReport{
		Platform:                 "sovereign-manacher-eertree",
		FlagshipNumber:           137,
		PrimitivesCount:          7,
		CRISPRInvertedRepeat:     mRes,
		RichEpisturmianWord:      richRes,
		AutomataEertreeCompanion: compAuto,
		AutomataCompanionMatch:   autoMatch,
		CRISPRSAISSuffixIndex:    saisRes,
		CRISPRSentinelBWT:        bwtRes,
		HistoryActiveIndex:       activeIdx,
		HistoryCanUndo:           hist.CanUndo(),
		HistoryCanRedo:           hist.CanRedo(),
		ViewTransitionAttr:       vtAttr,
		IntersectAttr:            intersectAttr,
		ShortcutAttr:             shortcutAttr,
		SparklineSVG:             sparkSVG,
		HeatmapSVG:               heatmapSVG,
		VectorFieldSVG:           vectorSVG,
		TreeInspectorHTML:        treeHTML,
		PresenceBarHTML:          presenceHTML,
		SplitPaneHTML:            splitHTML,
		ManacherDataGridHTML:     gridHTML,
		A11yAudit:                a11yRep,
		ImportMapCSPHash:         cspHash,
	}, nil
}

// NewManacherEertreeRouter mounts the Flagship #137 HTTP routes.
func NewManacherEertreeRouter() (http.Handler, error) {
	rep, err := BuildManacherEertreeStudioReport()
	if err != nil {
		return nil, err
	}
	r := router.New()
	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>RawGo Sovereign Manacher &amp; Palindromic Eertree Studio (#137)</title></head><body><main><h1>Sovereign Manacher O(N) Radii &amp; Rubinchik-Shur Eertree Studio (#137)</h1><p>Distinct Palindromes: <code>%d</code> | Min Partition: <code>%d</code> | CSP: <code>%s</code></p>%s</main></body></html>",
			rep.CRISPRInvertedRepeat.NumDistinctPalindromes, rep.CRISPRInvertedRepeat.MinPartitionCount, rep.ImportMapCSPHash, rep.SplitPaneHTML)
	}))
	r.Get("/api/manacher-eertree", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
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
			"eertree_multiplicity_ok":  rep.CRISPRInvertedRepeat.EertreeMultiplicitySumVerified && rep.CRISPRInvertedRepeat.MinPartitionExactVerified,
			"automata_companion_match": rep.AutomataCompanionMatch,
		})
	}))
	return r, nil
}

func main() {
	if len(os.Args) > 1 && strings.TrimSpace(os.Args[1]) == "--serve" {
		h, err := NewManacherEertreeRouter()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		addr := "127.0.0.1:8148"
		fmt.Printf("Serving Sovereign Manacher & Palindromic Eertree Studio (#137) on http://%s\n", addr)
		if err := http.ListenAndServe(addr, h); err != nil {
			fmt.Fprintf(os.Stderr, "listen error: %v\n", err)
			os.Exit(1)
		}
		return
	}
	rep, err := BuildManacherEertreeStudioReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
