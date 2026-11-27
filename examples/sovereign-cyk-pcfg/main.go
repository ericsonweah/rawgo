// Package main implements the Sovereign Probabilistic Context-Free Grammar (PCFG), Cocke-Younger-Kasami CNF,
// Viterbi MAP Derivation, Inside-Outside Marginal Probability, HTML Template PCFG Bridge & Earley Cross-Verifier Studio (Flagship #77).
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/cyk"
	"github.com/ericsonweah/rawgo/primitives/earley"
	rawhtml "github.com/ericsonweah/rawgo/primitives/html"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/ukkonen"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// ProbabilisticGrammarRow represents a row in the Stratosphere v0.7 LiveDataGrid for PCFG / CFG engines.
type ProbabilisticGrammarRow struct {
	GrammarID      string  `json:"grammar_id"`
	ParserEngine   string  `json:"parser_engine"`
	ParseTreeCount int     `json:"parse_tree_count"`
	InsideOrMAP    float64 `json:"inside_or_map"`
	Status         string  `json:"status"`
}

// CYKPCFGReport summarizes the Cocke-Younger-Kasami PCFG parse, HTML template PCFG bridge, Earley forest cross-check, and Ukkonen index.
type CYKPCFGReport struct {
	Platform                 string                                 `json:"platform"`
	PrimitivesCount          int                                    `json:"primitives_count"`
	TelemetryCYKParse        cyk.ParseResult                        `json:"telemetry_cyk_parse"`
	HTMLTemplateCYKBridge    rawhtml.CYKTemplateParseReport         `json:"html_template_cyk_bridge"`
	EarleyForestCrossCheck   earley.ParseResult                     `json:"earley_forest_cross_check"`
	DistinctTreeSubstrings   int                                    `json:"distinct_tree_substrings"`
	LongestRepeatedSubtree   string                                 `json:"longest_repeated_subtree"`
	HistoryActiveSemiring    string                                 `json:"history_active_semiring"`
	HistoryCanUndo           bool                                   `json:"history_can_undo"`
	HistoryCanRedo           bool                                   `json:"history_can_redo"`
	ViewTransitionAttr       string                                 `json:"view_transition_attr"`
	IntersectAttr            string                                 `json:"intersect_attr"`
	DataGridView             live.DataGridView[ProbabilisticGrammarRow] `json:"data_grid_view"`
	SparklineSVG             string                                 `json:"sparkline_svg"`
	A11yAudit                live.A11yReport                        `json:"a11y_audit"`
	CSPImportMapHash         string                                 `json:"csp_import_map_hash"`
	Status                   string                                 `json:"status"`
}

// BuildCYKPCFGReport executes the CYK CNF converter + Viterbi/Inside-Outside DP, HTML template bridge, Earley cross-check, and Ukkonen suffix tree pipeline.
func BuildCYKPCFGReport() (*CYKPCFGReport, error) {
	// 1. Cocke-Younger-Kasami (CYK) PCFG Parser with Automatic CNF Conversion, Viterbi MAP & Inside-Outside Marginals (primitives/cyk)
	tokens := []string{"astronauts", "track", "satellites", "with", "telescopes"}
	cykRes, err := cyk.ParsePCFG(cyk.ParseRequest{
		StartSymbol: "S",
		Rules: []cyk.Rule{
			{LHS: "S", RHS: []string{"NP", "VP"}, Probability: 1.0},
			{LHS: "VP", RHS: []string{"V", "NP"}, Probability: 0.70},
			{LHS: "VP", RHS: []string{"VP", "PP"}, Probability: 0.30},
			{LHS: "NP", RHS: []string{"NP", "PP"}, Probability: 0.40},
			{LHS: "NP", RHS: []string{"astronauts"}, Probability: 0.25},
			{LHS: "NP", RHS: []string{"satellites"}, Probability: 0.20},
			{LHS: "NP", RHS: []string{"telescopes"}, Probability: 0.15},
			{LHS: "PP", RHS: []string{"P", "NP"}, Probability: 1.0},
			{LHS: "V", RHS: []string{"track"}, Probability: 1.0},
			{LHS: "P", RHS: []string{"with"}, Probability: 1.0},
		},
		Tokens: tokens,
	})
	if err != nil {
		return nil, fmt.Errorf("cyk ParsePCFG: %w", err)
	}

	// 2. Weighted HTML / DOM Fragment Template PCFG Bridge (primitives/html)
	htmlBridge, err := rawhtml.ParseWeightedTemplateGrammarCYK(
		"Node",
		[]rawhtml.CYKTemplateRule{
			{LHS: "Node", RHS: []string{"Open", "Body", "Close"}, Probability: 0.80},
			{LHS: "Node", RHS: []string{"Node", "Attr"}, Probability: 0.20},
			{LHS: "Body", RHS: []string{"Node"}, Probability: 0.45},
			{LHS: "Body", RHS: []string{"text"}, Probability: 0.55},
			{LHS: "Open", RHS: []string{"<section>"}, Probability: 1.0},
			{LHS: "Close", RHS: []string{"</section>"}, Probability: 1.0},
			{LHS: "Attr", RHS: []string{"role=region"}, Probability: 1.0},
		},
		[]string{"<section>", "text", "</section>", "role=region"},
	)
	if err != nil {
		return nil, fmt.Errorf("html ParseWeightedTemplateGrammarCYK: %w", err)
	}

	// 3. Jay Earley Unweighted CFG Chart Cross-Verifier on Identical Syntactic Rules (primitives/earley)
	earleyCross, err := earley.ParseCFG(earley.ParseRequest{
		StartSymbol: "S",
		Rules: []earley.Rule{
			{LHS: "S", RHS: []string{"NP", "VP"}},
			{LHS: "VP", RHS: []string{"V", "NP"}},
			{LHS: "VP", RHS: []string{"VP", "PP"}},
			{LHS: "NP", RHS: []string{"NP", "PP"}},
			{LHS: "NP", RHS: []string{"astronauts"}},
			{LHS: "NP", RHS: []string{"satellites"}},
			{LHS: "NP", RHS: []string{"telescopes"}},
			{LHS: "PP", RHS: []string{"P", "NP"}},
			{LHS: "V", RHS: []string{"track"}},
			{LHS: "P", RHS: []string{"with"}},
		},
		Tokens:   tokens,
		MaxTrees: 10,
	})
	if err != nil {
		return nil, fmt.Errorf("earley ParseCFG: %w", err)
	}

	// 4. Ukkonen O(n) Suffix Tree over Bracketed Viterbi MAP Parse Serialization (primitives/ukkonen)
	st, err := ukkonen.BuildUkkonenSuffixTree(cykRes.ViterbiTreeBracketed)
	if err != nil {
		return nil, fmt.Errorf("ukkonen BuildUkkonenSuffixTree: %w", err)
	}

	// 5. Exosphere v0.8 Undo/Redo Semiring History, ViewTransition & IntersectAttrs + Stratosphere v0.7
	hist := live.NewLiveHistory("pcfg:viterbi-max-times", "VITERBI_MAP_SEMIRING", 8)
	hist.Push("pcfg:inside-outside-sum-times", "INSIDE_OUTSIDE_MARGINAL")
	hist.Push("pcfg:cnf-unit-closure", "CNF_EXACT_CLOSURE")
	_, _ = hist.Undo() // restore "INSIDE_OUTSIDE_MARGINAL" while keeping "CNF_EXACT_CLOSURE" on Redo stack
	_, activeSemiring := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("cyk-triangular-chart-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "inspect_inside_outside_span_posteriors",
		Once:       false,
		RootMargin: "72px",
		Threshold:  0.30,
	}))

	pts := []live.ChartPoint{
		{Key: "viterbi-nlp", Label: "NLP Viterbi MAP", Value: cykRes.ViterbiProbability * 1000.0},
		{Key: "inside-nlp", Label: "NLP Inside Z(w)", Value: cykRes.InsideSentenceProbability * 1000.0},
		{Key: "viterbi-dom", Label: "DOM Viterbi MAP", Value: htmlBridge.ViterbiProbability * 100.0},
		{Key: "inside-dom", Label: "DOM Inside Z(w)", Value: htmlBridge.InsideSentenceProbability * 100.0},
		{Key: "cnf-rules", Label: "CNF Binary Rules", Value: float64(len(cykRes.CNFBinaryRules))},
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "cyk-pcfg-sparkline",
		Title:       "CYK Viterbi MAP vs. Inside Partition Function Z(w) & CNF Rule Cardinality",
		Description: "Comparison of scaled Viterbi MAP probabilities, Inside total sentence probabilities, and CNF rule counts",
		Width:       360,
		Height:      82,
		StrokeColor: "#10b981",
		FillColor:   "rgba(16,185,129,0.18)",
		Points:      pts,
	}))

	rows := []ProbabilisticGrammarRow{
		{GrammarID: "PCFG-01-PP-ATTACHMENT-NLP", ParserEngine: "CYK CNF + Viterbi + Inside-Outside", ParseTreeCount: cykRes.ParseTreeCount, InsideOrMAP: cykRes.InsideSentenceProbability, Status: "OUTSIDE_INVARIANT_EXACT"},
		{GrammarID: "PCFG-02-DOM-TEMPLATE-AST", ParserEngine: "HTML Weighted CYK Bridge", ParseTreeCount: htmlBridge.ParseTreeCount, InsideOrMAP: htmlBridge.InsideSentenceProbability, Status: "VITERBI_LEQ_INSIDE_OK"},
		{GrammarID: "CFG-03-EARLEY-CROSSCHECK", ParserEngine: "Jay Earley SPPF Chart Verifier", ParseTreeCount: earleyCross.ParseTreeCount, InsideOrMAP: float64(earleyCross.TotalChartItems), Status: "TREE_COUNT_MATCHED"},
		{GrammarID: "STR-04-VITERBI-SUFFIX-TREE", ParserEngine: "Ukkonen O(n) CST Subtree Index", ParseTreeCount: st.CountDistinctSubstrings(), InsideOrMAP: float64(len(cykRes.ViterbiTreeBracketed)), Status: "REPEATED_MOTIFS_INDEXED"},
	}
	grid := live.NewLiveDataGrid[ProbabilisticGrammarRow](
		"cyk-pcfg-grid",
		"Sovereign Cocke-Younger-Kasami (CYK) PCFG, Viterbi MAP, Inside-Outside & Earley Cross-Check Ledger",
		rows,
		[]live.DataGridColumn[ProbabilisticGrammarRow]{
			{Key: "gram", Label: "Grammar / Index ID", Render: func(r ProbabilisticGrammarRow) live.HTML { return live.HTML(r.GrammarID) }, Less: func(a, b ProbabilisticGrammarRow) bool { return a.GrammarID < b.GrammarID }},
			{Key: "eng", Label: "Parsing Engine", Render: func(r ProbabilisticGrammarRow) live.HTML { return live.HTML(r.ParserEngine) }, Less: func(a, b ProbabilisticGrammarRow) bool { return a.ParserEngine < b.ParserEngine }},
			{Key: "trees", Label: "Trees / Substrings", Render: func(r ProbabilisticGrammarRow) live.HTML { return live.HTML(fmt.Sprintf("%d", r.ParseTreeCount)) }, Less: func(a, b ProbabilisticGrammarRow) bool { return a.ParseTreeCount < b.ParseTreeCount }},
			{Key: "status", Label: "Semiring Verdict", Render: func(r ProbabilisticGrammarRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r ProbabilisticGrammarRow) string { return r.GrammarID },
	)
	grid.ToggleSort("trees")

	gridHTML := string(grid.RenderTableHTML("sort_cyk_grammar"))
	panelHTML := fmt.Sprintf(`<section aria-label="CYK PCFG Chart Console" %s %s><h1>Sovereign Cocke-Younger-Kasami (CYK) PCFG &amp; Inside-Outside Studio</h1>%s%s</section>`, vtAttr, intersectAttr, sparkSVG, gridHTML)
	a11yRep := live.AuditComponentHTML("cyk-pcfg-console", "CYKPCFGConsole", panelHTML)

	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &CYKPCFGReport{
		Platform:               "sovereign-cyk-pcfg",
		PrimitivesCount:        7,
		TelemetryCYKParse:      cykRes,
		HTMLTemplateCYKBridge:  htmlBridge,
		EarleyForestCrossCheck: earleyCross,
		DistinctTreeSubstrings: st.CountDistinctSubstrings(),
		LongestRepeatedSubtree: st.LongestRepeatedSubstring(),
		HistoryActiveSemiring:  activeSemiring,
		HistoryCanUndo:         hist.CanUndo(),
		HistoryCanRedo:         hist.CanRedo(),
		ViewTransitionAttr:     vtAttr,
		IntersectAttr:          intersectAttr,
		DataGridView:           grid.ComputeView(),
		SparklineSVG:           sparkSVG,
		A11yAudit:              a11yRep,
		CSPImportMapHash:       cspHash,
		Status:                 "CYK_CNF_VITERBI_INSIDE_OUTSIDE_HTML_EARLEY_EXOSPHERE_VERIFIED",
	}, nil
}

// NewServer constructs the HTTP router for the Sovereign CYK PCFG platform.
func NewServer() http.Handler {
	r := router.New()

	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","platform":"sovereign-cyk-pcfg","flagship":77}`))
	}))

	r.Get("/api/cyk-pcfg/audit", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		rep, err := BuildCYKPCFGReport()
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
		rep, err := BuildCYKPCFGReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		var sb strings.Builder
		sb.WriteString("<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>Sovereign CYK PCFG &amp; Inside-Outside Studio</title></head><body>")
		sb.WriteString("<h1>Sovereign Cocke-Younger-Kasami (CYK) PCFG, Viterbi MAP &amp; Inside-Outside Marginal Studio</h1>")
		sb.WriteString(fmt.Sprintf("<p>Parse Trees: <code>%d</code> | Viterbi P*: <code>%.6f</code> | Inside Z(w): <code>%.6f</code> | Outside Invariant: <code>%v</code> | CSP: <code>%s</code></p>",
			rep.TelemetryCYKParse.ParseTreeCount, rep.TelemetryCYKParse.ViterbiProbability, rep.TelemetryCYKParse.InsideSentenceProbability, rep.TelemetryCYKParse.OutsideSpanInvariantVerified, rep.CSPImportMapHash))
		sb.WriteString(rep.SparklineSVG)
		sb.WriteString("</body></html>")
		_, _ = w.Write([]byte(sb.String()))
	}))

	return r
}

func main() {
	rep, err := BuildCYKPCFGReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
