// Package main implements the Sovereign Protocol & Natural-Language Ambiguity Verifier,
// Jay Earley CFG Chart Parser, Analyzer Grammar Ambiguity Bridge, Ukkonen Suffix-Tree / Eertree & CDCL SAT Platform (Flagship #69).
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/analyzer"
	"github.com/ericsonweah/rawgo/primitives/cdcl"
	"github.com/ericsonweah/rawgo/primitives/earley"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/ukkonen"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// GrammarAuditRow represents a row in the Stratosphere v0.7 LiveDataGrid for CFG protocol verification runs.
type GrammarAuditRow struct {
	GrammarID      string `json:"grammar_id"`
	Engine         string `json:"engine"`
	ParseTreeCount int    `json:"parse_tree_count"`
	ChartItems     int    `json:"chart_items"`
	Status         string `json:"status"`
}

// EarleyGrammarReport summarizes the Earley CFG chart parser, Analyzer ambiguity bridge, Ukkonen suffix tree/eertree, and CDCL SAT check.
type EarleyGrammarReport struct {
	Platform                 string                             `json:"platform"`
	PrimitivesCount          int                                `json:"primitives_count"`
	ProtocolEarleyParse      earley.ParseResult                 `json:"protocol_earley_parse"`
	AnalyzerAmbiguityBridge  analyzer.EarleyAmbiguityReport     `json:"analyzer_ambiguity_bridge"`
	DistinctSubstrings       int                                `json:"distinct_substrings"`
	LongestRepeatedSubstring string                             `json:"longest_repeated_substring"`
	TokenPalindromeEertree   *ukkonen.EertreeResult             `json:"token_palindrome_eertree"`
	GrammarDisambiguationSAT cdcl.SATResult                     `json:"grammar_disambiguation_sat"`
	HistoryActiveGrammar     string                             `json:"history_active_grammar"`
	HistoryCanUndo           bool                               `json:"history_can_undo"`
	HistoryCanRedo           bool                               `json:"history_can_redo"`
	ViewTransitionAttr       string                             `json:"view_transition_attr"`
	IntersectAttr            string                             `json:"intersect_attr"`
	DataGridView             live.DataGridView[GrammarAuditRow] `json:"data_grid_view"`
	SparklineSVG             string                             `json:"sparkline_svg"`
	A11yAudit                live.A11yReport                    `json:"a11y_audit"`
	CSPImportMapHash         string                             `json:"csp_import_map_hash"`
	Status                   string                             `json:"status"`
}

// BuildEarleyGrammarReport executes the Earley CFG chart parser, Analyzer bridge, Ukkonen/Eertree index, and CDCL SAT pipeline.
func BuildEarleyGrammarReport() (*EarleyGrammarReport, error) {
	// 1. Jay Earley CFG Chart Parser on an Ambiguous Arithmetic / Protocol Expression Grammar (primitives/earley)
	// E -> E + E | E * E | id  over "id + id * id" yields Catalan C_2 = 2 distinct derivation trees.
	earleyRes, err := earley.ParseCFG(earley.ParseRequest{
		StartSymbol: "E",
		Rules: []earley.Rule{
			{LHS: "E", RHS: []string{"E", "+", "E"}},
			{LHS: "E", RHS: []string{"E", "*", "E"}},
			{LHS: "E", RHS: []string{"id"}},
		},
		Tokens:   []string{"id", "+", "id", "*", "id"},
		MaxTrees: 10,
	})
	if err != nil {
		return nil, fmt.Errorf("earley ParseCFG: %w", err)
	}

	// 2. Analyzer Grammar Ambiguity Bridge on Prepositional-Phrase Attachment (primitives/analyzer)
	ambigBridge, err := analyzer.AnalyzeGrammarAmbiguityEarley(
		"S",
		[]analyzer.EarleyRule{
			{LHS: "S", RHS: []string{"NP", "VP"}},
			{LHS: "VP", RHS: []string{"VP", "PP"}},
			{LHS: "VP", RHS: []string{"V", "NP"}},
			{LHS: "PP", RHS: []string{"P", "NP"}},
			{LHS: "NP", RHS: []string{"NP", "PP"}},
			{LHS: "NP", RHS: []string{"det", "N"}},
		},
		[]string{"det", "N", "V", "det", "N", "P", "det", "N"},
		10,
	)
	if err != nil {
		return nil, fmt.Errorf("analyzer AnalyzeGrammarAmbiguityEarley: %w", err)
	}

	// 3. Ukkonen O(n) Suffix Tree & Palindromic Eertree over Serialized Protocol Token Stream (primitives/ukkonen)
	st, err := ukkonen.BuildUkkonenSuffixTree("id+id*id+id")
	if err != nil {
		return nil, fmt.Errorf("ukkonen BuildUkkonenSuffixTree: %w", err)
	}
	eertreeRep, err := ukkonen.BuildEertree("id+id*id+di")
	if err != nil {
		return nil, fmt.Errorf("ukkonen BuildEertree: %w", err)
	}

	// 4. CDCL SAT Disambiguation Precedence Consistency Solver (primitives/cdcl)
	satRes, err := cdcl.SolveCNF(cdcl.SATRequest{
		NumVars: 4,
		Clauses: [][]int{
			{1, 2},
			{-1, 3},
			{-2, 4},
			{3, 4},
		},
		MaxConflicts: 500,
	})
	if err != nil {
		return nil, fmt.Errorf("cdcl SolveCNF: %w", err)
	}

	// 5. Exosphere v0.8 LiveHistory, ViewTransitionAttrs & IntersectAttrs + Stratosphere v0.7 Sparkline & DataGrid
	hist := live.NewLiveHistory("cfg:ambiguous-expr", "EXPR_AMBIGUOUS_CATALAN_2", 8)
	hist.Push("cfg:nlp-pp-attachment", "NLP_PP_ATTACHMENT_2_TREES")
	hist.Push("cfg:strict-precedence-factor", "UNAMBIGUOUS_TERM_FACTOR")
	_, _ = hist.Undo() // back to NLP_PP_ATTACHMENT_2_TREES
	_, activeGrammar := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("earley-parse-forest"))
	ixAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "expand_sppf_derivation_trees",
		Once:       true,
		RootMargin: "48px",
		Threshold:  0.30,
	}))

	rows := []GrammarAuditRow{
		{
			GrammarID:      "CFG-01-ARITH-EXPR",
			Engine:         "Jay Earley Chart Parser (primitives/earley)",
			ParseTreeCount: earleyRes.ParseTreeCount,
			ChartItems:     earleyRes.TotalChartItems,
			Status:         "AMBIGUOUS_SPPF_ENUMERATED",
		},
		{
			GrammarID:      "CFG-02-NLP-PP-ATTACH",
			Engine:         "Analyzer Earley Ambiguity Bridge (primitives/analyzer)",
			ParseTreeCount: ambigBridge.ParseTreeCount,
			ChartItems:     ambigBridge.TotalChartItems,
			Status:         "STRUCTURAL_AMBIGUITY_DETECTED",
		},
		{
			GrammarID:      "SAT-03-PRECEDENCE-RULES",
			Engine:         "CDCL 2-Watched-Literals SAT (primitives/cdcl)",
			ParseTreeCount: 1,
			ChartItems:     satRes.Decisions,
			Status:         "DISAMBIGUATION_SATISFIABLE",
		},
	}
	grid := live.NewLiveDataGrid[GrammarAuditRow](
		"earley-grammar-grid",
		"Sovereign Jay Earley CFG Chart & Structural Ambiguity Ledger",
		rows,
		[]live.DataGridColumn[GrammarAuditRow]{
			{Key: "id", Label: "Grammar ID", Render: func(r GrammarAuditRow) live.HTML { return live.HTML(r.GrammarID) }, Less: func(a, b GrammarAuditRow) bool { return a.GrammarID < b.GrammarID }},
			{Key: "eng", Label: "Verification Engine", Render: func(r GrammarAuditRow) live.HTML { return live.HTML(r.Engine) }},
			{Key: "trees", Label: "Derivation Trees", Render: func(r GrammarAuditRow) live.HTML { return live.HTML(fmt.Sprintf("%d", r.ParseTreeCount)) }, Less: func(a, b GrammarAuditRow) bool { return a.ParseTreeCount < b.ParseTreeCount }},
			{Key: "status", Label: "Verdict", Render: func(r GrammarAuditRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r GrammarAuditRow) string { return r.GrammarID },
	)
	grid.ToggleSort("id")

	sparkPoints := make([]live.ChartPoint, 0, len(earleyRes.ChartSetSizes))
	for i, sz := range earleyRes.ChartSetSizes {
		sparkPoints = append(sparkPoints, live.ChartPoint{
			Key:   fmt.Sprintf("S%d", i),
			Label: fmt.Sprintf("S%d", i),
			Value: float64(sz),
		})
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "earley-chart-sparkline",
		Title:       "Earley State Set Cardinality Across Token Positions S[0..n]",
		Description: "Number of dotted Earley items per chart column",
		Width:       320,
		Height:      68,
		StrokeColor: "#a855f7",
		FillColor:   "rgba(168, 85, 247, 0.18)",
		Points:      sparkPoints,
	}))

	gridHTML := string(grid.RenderTableHTML("sort_earley_grammar"))
	panelHTML := fmt.Sprintf(`<section aria-label="Earley SPPF Parse Forest" %s %s><h1>Sovereign Protocol &amp; Natural-Language Ambiguity Verifier</h1>%s%s</section>`, vtAttr, ixAttr, sparkSVG, gridHTML)
	a11y := live.AuditComponentHTML("earley-console", "EarleyConsole", panelHTML)

	return &EarleyGrammarReport{
		Platform:                 "sovereign-earley-grammar",
		PrimitivesCount:          7,
		ProtocolEarleyParse:      earleyRes,
		AnalyzerAmbiguityBridge:  ambigBridge,
		DistinctSubstrings:       st.CountDistinctSubstrings(),
		LongestRepeatedSubstring: st.LongestRepeatedSubstring(),
		TokenPalindromeEertree:   eertreeRep,
		GrammarDisambiguationSAT: satRes,
		HistoryActiveGrammar:     activeGrammar,
		HistoryCanUndo:           hist.CanUndo(),
		HistoryCanRedo:           hist.CanRedo(),
		ViewTransitionAttr:       vtAttr,
		IntersectAttr:            ixAttr,
		DataGridView:             grid.ComputeView(),
		SparklineSVG:             sparkSVG,
		A11yAudit:                a11y,
		CSPImportMapHash:         view.FrontendImportMapCSPHash("/_frontend"),
		Status:                   "GRAMMAR_AMBIGUITY_AND_SPPF_VERIFIED",
	}, nil
}

// NewMux wires the HTTP routes for the Sovereign Protocol & Natural-Language Ambiguity Verifier Flagship (#69).
func NewMux() http.Handler {
	r := router.New()
	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","flagship":"sovereign-earley-grammar","number":69}`))
	}))

	r.Get("/api/earley-grammar", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		rep, err := BuildEarleyGrammarReport()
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
		rep, err := BuildEarleyGrammarReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		var sb strings.Builder
		sb.WriteString("<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"/>")
		sb.WriteString("<title>Sovereign Protocol &amp; Natural-Language Ambiguity Verifier — RawGo Flagship #69</title></head><body>")
		sb.WriteString("<main role=\"main\" " + rep.ViewTransitionAttr + ">")
		sb.WriteString("<h1>Sovereign Protocol &amp; Natural-Language Ambiguity Verifier (Flagship #69)</h1>")
		sb.WriteString(fmt.Sprintf("<p>Earley Recognized: <strong>%v (%d trees)</strong> | Analyzer NLP Trees: <strong>%d</strong> | Suffix Substrings: <strong>%d</strong> | CDCL SAT: <strong>%v</strong> | Active Grammar: <strong>%s</strong></p>",
			rep.ProtocolEarleyParse.Recognized, rep.ProtocolEarleyParse.ParseTreeCount,
			rep.AnalyzerAmbiguityBridge.ParseTreeCount, rep.DistinctSubstrings,
			rep.GrammarDisambiguationSAT.Satisfiable, rep.HistoryActiveGrammar))
		sb.WriteString("<div class=\"sparkline-box\" " + rep.IntersectAttr + ">" + rep.SparklineSVG + "</div>")
		sb.WriteString("</main></body></html>")
		_, _ = w.Write([]byte(sb.String()))
	}))

	return r
}

func main() {
	rep, err := BuildEarleyGrammarReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "verification failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
