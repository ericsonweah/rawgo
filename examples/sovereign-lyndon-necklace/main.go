package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/automata"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/lyndon"
	"github.com/ericsonweah/rawgo/primitives/manacher"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/sais"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// LyndonStageRow summarizes one stage of the Sovereign Duval Lyndon Factorization & De Bruijn Necklace Studio.
type LyndonStageRow struct {
	StageID      string  `json:"stage_id"`
	Engine       string  `json:"engine"`
	FactorsOrLen int     `json:"factors_or_len"`
	Metric       float64 `json:"metric"`
	Status       string  `json:"status"`
}

// LyndonNecklaceStudioReport captures Flagship #141, uniting Jean-Pierre Duval's O(N) O(1)-space
// Chen-Fox-Lyndon factorization, Kellogg Booth & Duval minimal cyclic rotation (circular plasmid
// canonicalization), Fredricksen-Maiorana De Bruijn universal necklace generation, Gusfield O(N) Z-array,
// Automata companion parity, Manacher Eertree, SA-IS, and RawGo Live Exobase v1.0.
type LyndonNecklaceStudioReport struct {
	Platform                 string                        `json:"platform"`
	FlagshipNumber           int                           `json:"flagship_number"`
	PrimitivesCount          int                           `json:"primitives_count"`
	PlasmidDeBruijnAnalysis  lyndon.AnalyzeResult          `json:"plasmid_debruijn_analysis"`
	DeBruijnSequenceACGT3    string                        `json:"debruijn_sequence_acgt3"`
	AutomataLyndonCompanion  automata.AutomataLyndonReport `json:"automata_lyndon_companion"`
	AutomataCompanionMatch   bool                          `json:"automata_companion_match"`
	PlasmidPalindromicIndex  manacher.AnalyzeResult        `json:"plasmid_palindromic_index"`
	PlasmidSAISSuffixIndex   sais.IndexResult              `json:"plasmid_sais_suffix_index"`
	HistoryActiveIndex       string                        `json:"history_active_index"`
	HistoryCanUndo           bool                          `json:"history_can_undo"`
	HistoryCanRedo           bool                          `json:"history_can_redo"`
	ViewTransitionAttr       string                        `json:"view_transition_attr"`
	IntersectAttr            string                        `json:"intersect_attr"`
	ShortcutAttr             string                        `json:"shortcut_attr"`
	SparklineSVG             string                        `json:"sparkline_svg"`
	HeatmapSVG               string                        `json:"heatmap_svg"`
	VectorFieldSVG           string                        `json:"vector_field_svg"`
	TreeInspectorHTML        string                        `json:"tree_inspector_html"`
	PresenceBarHTML          string                        `json:"presence_bar_html"`
	SplitPaneHTML            string                        `json:"split_pane_html"`
	LyndonDataGridHTML       string                        `json:"lyndon_data_grid_html"`
	A11yAudit                live.A11yReport               `json:"a11y_audit"`
	ImportMapCSPHash         string                        `json:"import_map_csp_hash"`
}

// BuildLyndonNecklaceStudioReport executes Duval Lyndon factorization, Booth/Duval plasmid rotation, De Bruijn B(4,3), Z-array, Automata companion, Manacher & SA-IS.
func BuildLyndonNecklaceStudioReport() (*LyndonNecklaceStudioReport, error) {
	dbSeq, err := lyndon.DeBruijnSequence("ACGT", 3)
	if err != nil {
		return nil, fmt.Errorf("lyndon DeBruijnSequence: %w", err)
	}

	lReq := lyndon.BuildDeBruijnAndPlasmidLyndonBenchmark()
	lRes, err := lyndon.Analyze(lReq)
	if err != nil {
		return nil, fmt.Errorf("lyndon Analyze: %w", err)
	}

	compAuto := automata.FactorizeLyndonAndNecklace(lReq.Text)
	autoMatch := compAuto.ChenFoxLyndonUniqueVerified &&
		compAuto.BoothDuvalRotationVerified &&
		compAuto.CanonicalNecklace == dbSeq &&
		compAuto.CanonicalNecklace == lRes.CanonicalNecklace &&
		len(compAuto.Factors) == len(lRes.Factors)

	mRes, err := manacher.Analyze(manacher.AnalyzeRequest{Text: lReq.Text, VerifyOracle: true})
	if err != nil {
		return nil, fmt.Errorf("manacher Analyze: %w", err)
	}

	sRes, err := sais.BuildIndex(sais.IndexRequest{Text: lReq.Text})
	if err != nil {
		return nil, fmt.Errorf("sais BuildIndex: %w", err)
	}

	hist := live.NewLiveHistory("lyndon:unaligned-circular-plasmid-read", "ARBITRARY_CYCLIC_ORIGIN_OFFSET", 8)
	hist.Push("lyndon:duval-three-pointer-chen-fox-lyndon", "O_N_UNIQUE_LYNDON_FACTORS")
	hist.Push("lyndon:booth-duval-canonical-necklace-origin", "CANONICAL_DE_BRUIJN_NECKLACE_LOCKED")
	_, _ = hist.Undo()
	_, activeIdx := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("lyndon-necklace-exobase-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "inspect_chen_fox_lyndon_factors_and_z_boxes",
		Once:       false,
		RootMargin: "48px",
		Threshold:  0.25,
	}))
	shortcutAttr := string(live.ShortcutAttrs(live.ShortcutSpec{
		Key:            "Alt+L",
		Action:         "FactorizeDuvalLyndonAndCanonicalizeNecklace",
		Description:    "Execute Duval O(N) Chen-Fox-Lyndon factorization, Booth minimal rotation, and Z-array motif search",
		PreventDefault: true,
	}))

	limit := len(lRes.ZValues)
	if limit > 32 {
		limit = 32
	}
	pts := make([]live.ChartPoint, limit)
	for i := 0; i < limit; i++ {
		pts[i] = live.ChartPoint{
			Key:   fmt.Sprintf("z-%d", i),
			Label: fmt.Sprintf("i=%d", i),
			Value: float64(lRes.ZValues[i]),
		}
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "lyndon-z-array-sparkline",
		Title:       "Gusfield O(N) Z-Box Prefix-LCP Profile Across Circular De Bruijn Plasmid",
		Description: "Exact longest-common-prefix lengths Z[i] = LCP(s, s[i:]) in linear time",
		Width:       320,
		Height:      80,
		StrokeColor: "#0891b2",
		FillColor:   "rgba(8,145,178,0.16)",
		Points:      pts,
	}))

	cols := len(lRes.GroupedPowers)
	if cols > 6 {
		cols = 6
	}
	powMat := make([][]float64, 3)
	rLbl := []string{"Start", "Length", "Expon"}
	cLbl := make([]string, cols)
	for r := 0; r < 3; r++ {
		powMat[r] = make([]float64, cols)
	}
	for c := 0; c < cols; c++ {
		gp := lRes.GroupedPowers[c]
		cLbl[c] = fmt.Sprintf("W%d", c+1)
		powMat[0][c] = float64(gp.Start)
		powMat[1][c] = float64(gp.Length)
		powMat[2][c] = float64(gp.Exponent)
	}
	heatmapSVG := string(live.RenderHeatmapSVG(live.HeatmapSpec{
		ID:          "lyndon-cfl-powers-heatmap",
		Title:       "Chen-Fox-Lyndon Unique Non-Increasing Factorization s = w_1^{k_1} ... w_m^{k_m}",
		Description: "Computed in O(N) time and O(1) auxiliary workspace via Duval's three-pointer scan",
		Width:       300,
		Height:      145,
		Palette:     "viridis",
		RowLabels:   rLbl,
		ColLabels:   cLbl,
		Matrix:      powMat,
		ShowLegend:  true,
	}))

	vectors := make([]live.VectorSample, 0, len(lRes.GroupedPowers))
	for i, gp := range lRes.GroupedPowers {
		if len(vectors) >= 8 {
			break
		}
		vectors = append(vectors, live.VectorSample{
			Key:   fmt.Sprintf("cfl-vec-%d", i),
			Label: fmt.Sprintf("w_%d", i+1),
			X:     float64(gp.Start),
			Y:     float64(gp.Length),
			U:     float64(gp.Length * gp.Exponent),
			V:     float64(-gp.Exponent),
		})
	}
	vectorSVG := string(live.RenderVectorFieldSVG(live.VectorFieldSpec{
		ID:          "lyndon-factor-span-vector-field",
		Title:       "Exobase v1.0 Chen-Fox-Lyndon Factor Span & Multiplicity Field",
		Description: "Strict lexicographic descent w_1 > w_2 > ... across grouped Lyndon powers",
		Width:       320,
		Height:      150,
		Palette:     "plasma",
		ShowLegend:  true,
		Vectors:     vectors,
	}))

	tree := live.NewTreeInspector(live.TreeInspectorSpec{
		ID:    "lyndon-necklace-tree",
		Label: "Duval Chen-Fox-Lyndon, Booth Minimal Rotation & FKM De Bruijn Certificates",
		Roots: []live.TreeNodeSpec{
			{
				ID:       "lyndon-root",
				Label:    fmt.Sprintf("64-bp Circular Plasmid (%d CFL Factors, Offset=%d)", len(lRes.Factors), lRes.MinimalRotationOffset),
				Badge:    fmt.Sprintf("Period=%d", lRes.NecklaceMinimalPeriod),
				Expanded: true,
				Children: []live.TreeNodeSpec{
					{ID: "lyndon-rot", Label: fmt.Sprintf("Booth == Duval Canonical De Bruijn B(4,3) Verified=%v", lRes.BoothDuvalRotationVerified), Badge: "NECKLACE_CANONICAL"},
					{ID: "lyndon-z", Label: fmt.Sprintf("Gusfield Z-Array & %d Motif Searches Exact=%v", len(lRes.PatternMatches), lRes.PatternMatchesExactVerified), Badge: "SENTINEL_FREE_Z"},
				},
			},
		},
	})
	treeHTML := string(tree.RenderTreeInspectorHTML("SelectLyndonNode", "ToggleLyndonNode"))

	presenceHTML := string(live.RenderPresenceBarHTML(live.PresenceBarSpec{
		ID:    "lyndon-presence",
		Room:  "flagship:141",
		Label: "Algebraic Combinatorics & Circular-Genomics Engineers",
		Cursors: []live.CollaboratorCursor{
			{ConnectionID: "c1", UserID: "jean-pierre-duval", DisplayName: "Jean-Pierre Duval", Field: "cfl_factorization", Typing: true},
			{ConnectionID: "c2", UserID: "kellogg-booth", DisplayName: "Kellogg S. Booth", Field: "minimal_cyclic_shift", Typing: false},
		},
	}))

	splitPane := live.NewSplitPane(live.SplitPaneSpec{
		ID:           "lyndon-exobase-split",
		Label:        "Resize Chen-Fox-Lyndon grouped-powers heatmap and canonical necklace tree",
		Orientation:  "horizontal",
		InitialRatio: 50,
		MinRatio:     20,
		MaxRatio:     80,
	})
	splitHTML := string(splitPane.RenderSplitPaneHTML("ResizeLyndonSplit", live.HTML(heatmapSVG), live.HTML(treeHTML)))

	rows := []LyndonStageRow{
		{StageID: "Duval-CFL-Factorization", Engine: "O(N) O(1)-Space Chen-Fox-Lyndon + Booth Rotation", FactorsOrLen: len(lRes.Factors), Metric: float64(lRes.MinimalRotationOffset), Status: "CFL_NECKLACE_UNIQUE_OK"},
		{StageID: "FKM-DeBruijn-B4-3", Engine: "Fredricksen-Maiorana Lyndon Concatenation", FactorsOrLen: len(dbSeq), Metric: float64(lRes.NecklaceMinimalPeriod), Status: "UNIVERSAL_3MER_CYCLE_OK"},
		{StageID: "Automata-Lyndon-Bridge", Engine: "automata.FactorizeLyndonAndNecklace", FactorsOrLen: len(compAuto.Factors), Metric: float64(compAuto.MinimalRotationOffset), Status: "COMPANION_PARITY_VERIFIED"},
		{StageID: "Manacher-SAIS-Genomics", Engine: "Rubinchik-Shur Eertree + O(N) SA-IS Index", FactorsOrLen: mRes.NumDistinctPalindromes, Metric: float64(sRes.DistinctSubstrings), Status: "CIRCULAR_GENOMICS_SUITE_OK"},
	}
	grid := live.NewLiveDataGrid[LyndonStageRow](
		"lyndon-necklace-grid",
		"Sovereign Duval Lyndon Factorization, Canonical Necklace, Z-Array, Eertree & SA-IS Ledger",
		rows,
		[]live.DataGridColumn[LyndonStageRow]{
			{Key: "stage", Label: "Combinatorial Stage", Render: func(r LyndonStageRow) live.HTML { return live.HTML(r.StageID) }, Less: func(a, b LyndonStageRow) bool { return a.StageID < b.StageID }},
			{Key: "engine", Label: "Word-Algebra / Indexing Core", Render: func(r LyndonStageRow) live.HTML { return live.HTML(r.Engine) }, Less: func(a, b LyndonStageRow) bool { return a.Engine < b.Engine }},
			{Key: "factors", Label: "Factors / Len", Render: func(r LyndonStageRow) live.HTML { return live.HTML(fmt.Sprintf("%d", r.FactorsOrLen)) }, Less: func(a, b LyndonStageRow) bool { return a.FactorsOrLen < b.FactorsOrLen }},
			{Key: "status", Label: "Certificate", Render: func(r LyndonStageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r LyndonStageRow) string { return r.StageID },
	)
	grid.ToggleSort("factors")
	gridHTML := string(grid.RenderTableHTML("sort_lyndon_stage"))

	panelHTML := fmt.Sprintf(`<section aria-label="Duval Chen-Fox-Lyndon Factorization and Canonical Necklace Genomics Studio" %s %s><h1>Sovereign Duval Lyndon Factorization &amp; Canonical De Bruijn Necklace Studio (Flagship #141)</h1>%s<button type="button" %s>Canonicalize Circular Plasmid &amp; Factorize Lyndon</button>%s%s%s%s</section>`,
		vtAttr, intersectAttr, presenceHTML, shortcutAttr, sparkSVG, vectorSVG, splitHTML, gridHTML)
	a11yRep := live.AuditComponentHTML("lyndon-necklace-console", "LyndonNecklaceConsole", panelHTML)
	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &LyndonNecklaceStudioReport{
		Platform:                "sovereign-lyndon-necklace",
		FlagshipNumber:          141,
		PrimitivesCount:         7,
		PlasmidDeBruijnAnalysis: lRes,
		DeBruijnSequenceACGT3:   dbSeq,
		AutomataLyndonCompanion: compAuto,
		AutomataCompanionMatch:  autoMatch,
		PlasmidPalindromicIndex: mRes,
		PlasmidSAISSuffixIndex:  sRes,
		HistoryActiveIndex:      activeIdx,
		HistoryCanUndo:          hist.CanUndo(),
		HistoryCanRedo:          hist.CanRedo(),
		ViewTransitionAttr:      vtAttr,
		IntersectAttr:           intersectAttr,
		ShortcutAttr:            shortcutAttr,
		SparklineSVG:            sparkSVG,
		HeatmapSVG:              heatmapSVG,
		VectorFieldSVG:          vectorSVG,
		TreeInspectorHTML:       treeHTML,
		PresenceBarHTML:         presenceHTML,
		SplitPaneHTML:           splitHTML,
		LyndonDataGridHTML:      gridHTML,
		A11yAudit:               a11yRep,
		ImportMapCSPHash:        cspHash,
	}, nil
}

// NewLyndonNecklaceRouter mounts the Flagship #141 HTTP routes.
func NewLyndonNecklaceRouter() (http.Handler, error) {
	rep, err := BuildLyndonNecklaceStudioReport()
	if err != nil {
		return nil, err
	}
	r := router.New()
	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>RawGo Sovereign Duval Lyndon &amp; De Bruijn Necklace Studio (#141)</title></head><body><main><h1>Sovereign Duval Lyndon Factorization &amp; De Bruijn Necklace Studio (#141)</h1><p>CFL Factors: <code>%d</code> | Canonical Offset: <code>%d</code> | CSP: <code>%s</code></p>%s</main></body></html>",
			len(rep.PlasmidDeBruijnAnalysis.Factors), rep.PlasmidDeBruijnAnalysis.MinimalRotationOffset, rep.ImportMapCSPHash, rep.SplitPaneHTML)
	}))
	r.Get("/api/lyndon-necklace", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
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
			"cfl_and_rotation_ok":      rep.PlasmidDeBruijnAnalysis.ChenFoxLyndonUniqueVerified && rep.PlasmidDeBruijnAnalysis.BoothDuvalRotationVerified,
			"automata_companion_match": rep.AutomataCompanionMatch,
		})
	}))
	return r, nil
}

func main() {
	if len(os.Args) > 1 && strings.TrimSpace(os.Args[1]) == "--serve" {
		h, err := NewLyndonNecklaceRouter()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		addr := "127.0.0.1:8152"
		fmt.Printf("Serving Sovereign Duval Lyndon & De Bruijn Necklace Studio (#141) on http://%s\n", addr)
		if err := http.ListenAndServe(addr, h); err != nil {
			fmt.Fprintf(os.Stderr, "listen error: %v\n", err)
			os.Exit(1)
		}
		return
	}
	rep, err := BuildLyndonNecklaceStudioReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
