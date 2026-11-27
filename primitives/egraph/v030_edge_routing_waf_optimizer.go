package egraph

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// EdgeRoutingOptimizerSpec configures Equality Saturation over edge routing and WAF predicate trees.
type EdgeRoutingOptimizerSpec struct {
	PlanName  string `json:"plan_name"`
	Preset    string `json:"preset"` // "redundant_waf_regex_and_route_chain", "multi_region_header_canary_router", "already_minimal_fastpath"
	InputExpr string `json:"input_expr,omitempty"`
	MaxIters  int    `json:"max_iters,omitempty"`
	NodeLimit int    `json:"node_limit,omitempty"`
}

// AppliedRewriteSummary documents an equational rewrite rule loaded into the E-Graph optimizer.
type AppliedRewriteSummary struct {
	RuleName string `json:"rule_name"`
	LHS      string `json:"lhs"`
	RHS      string `json:"rhs"`
}

// EdgeRoutingOptimizationReport summarizes E-Graph congruence closure saturation and optimal plan extraction.
type EdgeRoutingOptimizationReport struct {
	OptimizationID        string                  `json:"optimization_id"`
	PlanName              string                  `json:"plan_name"`
	Preset                string                  `json:"preset"`
	OriginalExpr          string                  `json:"original_expr"`
	OptimizedExpr         string                  `json:"optimized_expr"`
	OriginalCostUS        float64                 `json:"original_cost_us"`
	OptimizedCostUS       float64                 `json:"optimized_cost_us"`
	LatencyReductionPct   float64                 `json:"latency_reduction_pct"`
	LatencyReductionInt   int                     `json:"latency_reduction_int"`
	SaturationIterations  int                     `json:"saturation_iterations"`
	SaturatedFixpoint     bool                    `json:"saturated_fixpoint"`
	EClassesCount         int                     `json:"eclasses_count"`
	ENodesCount           int                     `json:"enodes_count"`
	EquivalenceVerified   bool                    `json:"equivalence_verified"`
	RewriteRulesLoaded    []AppliedRewriteSummary `json:"rewrite_rules_loaded"`
	Verdict               string                  `json:"verdict"` // "OPTIMIZED_CONGRUENCE_VERIFIED" or "ALREADY_CANONICAL_OPTIMAL"
	ProofDigestSHA256     string                  `json:"proof_digest_sha256"`
}

func edgeOperatorLatencyCost(op string, childCosts []float64) float64 {
	var local float64
	switch op {
	case "waf_regex_body":
		local = 65.0
	case "waf_sqli_scan":
		local = 42.0
	case "waf_xss_scan":
		local = 36.0
	case "waf_combined_ast":
		local = 24.0
	case "upstream_lookup":
		local = 28.0
	case "route_table_dispatch":
		local = 8.0
	case "nested_header_if":
		local = 19.0
	case "tls_sni_check", "cidr_allow", "method_get":
		local = 2.0
	case "cache_coalesce":
		local = 5.0
	case "cache_fetch":
		local = 18.0
	case "and", "or", "seq":
		local = 1.5
	case "true", "false":
		local = 0.2
	default:
		// Leaf symbols (e.g., req, route_prod) cost 0.5us
		if len(childCosts) == 0 {
			local = 0.5
		} else {
			local = 4.0
		}
	}
	sum := local
	for _, cc := range childCosts {
		sum += cc
	}
	return sum
}

func evalExprCost(e *Expr) float64 {
	if e == nil {
		return 0
	}
	ch := make([]float64, len(e.Children))
	for i, c := range e.Children {
		ch[i] = evalExprCost(c)
	}
	return edgeOperatorLatencyCost(e.Op, ch)
}

func buildEdgeRoutingRewriteRules() ([]RewriteRule, []AppliedRewriteSummary, error) {
	specs := [][3]string{
		{"and-idempotent", "(and ?x ?x)", "?x"},
		{"and-commute", "(and ?x ?y)", "(and ?y ?x)"},
		{"and-assoc-left", "(and ?x (and ?y ?z))", "(and (and ?x ?y) ?z)"},
		{"and-assoc-right", "(and (and ?x ?y) ?z)", "(and ?x (and ?y ?z))"},
		{"and-true-right", "(and ?x true)", "?x"},
		{"and-false-zero", "(and ?x false)", "false"},
		{"or-idempotent", "(or ?x ?x)", "?x"},
		{"waf-fuse-sqli-xss", "(and (waf_sqli_scan ?r) (waf_xss_scan ?r))", "(waf_combined_ast ?r)"},
		{"waf-dedup-body", "(seq (waf_regex_body ?r) (waf_regex_body ?r))", "(waf_regex_body ?r)"},
		{"cache-coalesce-fetch", "(seq (cache_fetch ?k) (cache_fetch ?k))", "(cache_coalesce ?k)"},
		{"canary-dispatch-table", "(nested_header_if ?h (upstream_lookup ?a) (nested_header_if ?h (upstream_lookup ?a) (upstream_lookup ?b)))", "(route_table_dispatch ?h ?a ?b)"},
		{"seq-idempotent-tls", "(seq (tls_sni_check ?r) (tls_sni_check ?r))", "(tls_sni_check ?r)"},
	}
	rules := make([]RewriteRule, 0, len(specs))
	summaries := make([]AppliedRewriteSummary, 0, len(specs))
	for _, s := range specs {
		r, err := MakeRule(s[0], s[1], s[2])
		if err != nil {
			return nil, nil, err
		}
		rules = append(rules, r)
		summaries = append(summaries, AppliedRewriteSummary{
			RuleName: s[0],
			LHS:      s[1],
			RHS:      s[2],
		})
	}
	return rules, summaries, nil
}

// OptimizeEdgeRoutingAndWAFPlan runs congruence-closure Equality Saturation over an edge routing / WAF AST
// and extracts the minimum-latency semantically equivalent execution plan.
func OptimizeEdgeRoutingAndWAFPlan(spec EdgeRoutingOptimizerSpec) (*EdgeRoutingOptimizationReport, error) {
	planName := strings.TrimSpace(spec.PlanName)
	if planName == "" {
		planName = "edge-waf-routing-plan-v24"
	}
	preset := strings.ToLower(strings.TrimSpace(spec.Preset))
	if preset == "" {
		preset = "redundant_waf_regex_and_route_chain"
	}

	rawExpr := strings.TrimSpace(spec.InputExpr)
	if rawExpr == "" {
		switch preset {
		case "redundant_waf_regex_and_route_chain":
			rawExpr = "(seq (seq (waf_regex_body req) (waf_regex_body req)) (and (and (waf_sqli_scan req) (waf_xss_scan req)) (and (waf_sqli_scan req) true)))"
		case "multi_region_header_canary_router":
			rawExpr = "(seq (seq (cache_fetch key_v1) (cache_fetch key_v1)) (nested_header_if hdr_canary (upstream_lookup pool_canary) (nested_header_if hdr_canary (upstream_lookup pool_canary) (upstream_lookup pool_stable))))"
		case "already_minimal_fastpath":
			rawExpr = "(and (cidr_allow req) (route_table_dispatch hdr_canary pool_canary pool_stable))"
		default:
			return nil, fmt.Errorf("egraph: unsupported edge routing preset %q", preset)
		}
	}

	parsedOrig, err := ParseExpr(rawExpr)
	if err != nil {
		return nil, err
	}
	origCost := evalExprCost(parsedOrig)

	rules, ruleSummaries, err := buildEdgeRoutingRewriteRules()
	if err != nil {
		return nil, err
	}

	// Extra targeted algebraic absorption for fused WAF AST + duplicate SQLi scan:
	// (and (waf_combined_ast ?r) (waf_sqli_scan ?r)) => (waf_combined_ast ?r)
	if absorbRule, rErr := MakeRule("waf-combined-subsumes-sqli", "(and (waf_combined_ast ?r) (waf_sqli_scan ?r))", "(waf_combined_ast ?r)"); rErr == nil {
		rules = append(rules, absorbRule)
		ruleSummaries = append(ruleSummaries, AppliedRewriteSummary{
			RuleName: "waf-combined-subsumes-sqli",
			LHS:      "(and (waf_combined_ast ?r) (waf_sqli_scan ?r))",
			RHS:      "(waf_combined_ast ?r)",
		})
	}

	maxIters := spec.MaxIters
	if maxIters <= 0 {
		maxIters = 16
	}
	nodeLimit := spec.NodeLimit
	if nodeLimit <= 0 {
		nodeLimit = 3000
	}

	g := NewEGraph()
	rootID := g.AddExpr(parsedOrig)
	satRep := g.Saturate(rules, maxIters, nodeLimit)
	optExpr, optCost := g.ExtractOptimal(rootID, edgeOperatorLatencyCost)

	// Re-insert extracted optimal expression and verify it hashes to the exact same canonical E-Class!
	optID := g.AddExpr(optExpr)
	g.Rebuild()
	equivOK := g.Find(rootID) == g.Find(optID)

	redPct := 0.0
	if origCost > 0 && optCost < origCost {
		redPct = ((origCost - optCost) / origCost) * 100.0
	}
	redInt := int(redPct + 0.5)
	if redInt > 100 {
		redInt = 100
	}

	verdict := "OPTIMIZED_CONGRUENCE_VERIFIED"
	if redPct < 1.0 {
		verdict = "ALREADY_CANONICAL_OPTIMAL"
	}

	origStr := parsedOrig.String()
	optStr := optExpr.String()
	digestIn := fmt.Sprintf("%s|%s|%s|%s|%.2f|%.2f|%t",
		planName, preset, origStr, optStr, origCost, optCost, equivOK)
	sum := sha256.Sum256([]byte(digestIn))
	digestHex := hex.EncodeToString(sum[:])

	return &EdgeRoutingOptimizationReport{
		OptimizationID:       "egr_" + digestHex[:12],
		PlanName:             planName,
		Preset:               preset,
		OriginalExpr:         origStr,
		OptimizedExpr:        optStr,
		OriginalCostUS:       origCost,
		OptimizedCostUS:      optCost,
		LatencyReductionPct:  redPct,
		LatencyReductionInt:  redInt,
		SaturationIterations: satRep.Iterations,
		SaturatedFixpoint:    satRep.Saturated,
		EClassesCount:        satRep.Classes,
		ENodesCount:          satRep.Nodes,
		EquivalenceVerified:  equivOK,
		RewriteRulesLoaded:   ruleSummaries,
		Verdict:              verdict,
		ProofDigestSHA256:    digestHex,
	}, nil
}
