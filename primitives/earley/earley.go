package earley

import (
	"fmt"
	"strings"
)

// Rule represents a context-free grammar production LHS -> RHS[0] RHS[1] ... (empty RHS = epsilon).
type Rule struct {
	LHS string   `json:"lhs"`
	RHS []string `json:"rhs"`
}

// ParseTree represents a derivation tree node for a recognized input string.
type ParseTree struct {
	Symbol   string      `json:"symbol"`
	Children []ParseTree `json:"children,omitempty"`
}

// ParseRequest specifies a Context-Free Grammar and a token sequence to parse.
type ParseRequest struct {
	StartSymbol string   `json:"start_symbol"`
	Rules       []Rule   `json:"rules"`
	Tokens      []string `json:"tokens"`
	MaxTrees    int      `json:"max_trees"`
}

// ParseResult reports recognition status, chart sizes, ambiguity count, and enumerated parse trees.
type ParseResult struct {
	StartSymbol         string      `json:"start_symbol"`
	Tokens              []string    `json:"tokens"`
	Recognized          bool        `json:"recognized"`
	Ambiguous           bool        `json:"ambiguous"`
	ParseTreeCount      int         `json:"parse_tree_count"`
	ParseTrees          []ParseTree `json:"parse_trees,omitempty"`
	BracketedTrees      []string    `json:"bracketed_trees,omitempty"`
	ChartSetSizes       []int       `json:"chart_set_sizes"`
	TotalChartItems     int         `json:"total_chart_items"`
	NullableNonTerms    []string    `json:"nullable_non_terminals"`
	TreeYieldsVerified  bool        `json:"tree_yields_verified"`
}

type earleyItem struct {
	ruleIdx int
	dot     int
	origin  int
}

func treeYield(t ParseTree) []string {
	if len(t.Children) == 0 {
		return []string{t.Symbol}
	}
	var out []string
	for _, c := range t.Children {
		out = append(out, treeYield(c)...)
	}
	return out
}

func formatBracketed(t ParseTree) string {
	if len(t.Children) == 0 {
		return t.Symbol
	}
	parts := make([]string, len(t.Children))
	for i, c := range t.Children {
		parts[i] = formatBracketed(c)
	}
	return "(" + t.Symbol + " " + strings.Join(parts, " ") + ")"
}

// ParseCFG executes Jay Earley's chart parsing algorithm (Predictor, Scanner, Completer)
// with Aycock-Horspool nullable non-terminal handling and reconstructs up to MaxTrees
// derivation trees from the completed chart items.
func ParseCFG(req ParseRequest) (ParseResult, error) {
	start := strings.TrimSpace(req.StartSymbol)
	if start == "" {
		return ParseResult{}, fmt.Errorf("earley: start_symbol is required")
	}
	if len(req.Rules) == 0 {
		return ParseResult{}, fmt.Errorf("earley: at least one grammar rule is required")
	}
	maxTrees := req.MaxTrees
	if maxTrees <= 0 {
		maxTrees = 16
	}

	// Augment grammar with synthetic root rule: __GAMMA__ -> StartSymbol
	const gammaSym = "__GAMMA__"
	rules := make([]Rule, 0, len(req.Rules)+1)
	rules = append(rules, Rule{LHS: gammaSym, RHS: []string{start}})

	nonTerms := map[string]bool{gammaSym: true}
	for _, r := range req.Rules {
		lhs := strings.TrimSpace(r.LHS)
		if lhs == "" {
			return ParseResult{}, fmt.Errorf("earley: rule with empty LHS")
		}
		rhs := make([]string, 0, len(r.RHS))
		for _, s := range r.RHS {
			s = strings.TrimSpace(s)
			if s != "" {
				rhs = append(rhs, s)
			}
		}
		nonTerms[lhs] = true
		rules = append(rules, Rule{LHS: lhs, RHS: rhs})
	}

	// Compute nullable non-terminals via fixed-point iteration
	nullable := make(map[string]bool)
	for {
		changed := false
		for _, r := range rules {
			if nullable[r.LHS] {
				continue
			}
			allNull := true
			for _, sym := range r.RHS {
				if !nullable[sym] {
					allNull = false
					break
				}
			}
			if allNull {
				nullable[r.LHS] = true
				changed = true
			}
		}
		if !changed {
			break
		}
	}

	nullList := make([]string, 0)
	for nt := range nonTerms {
		if nt != gammaSym && nullable[nt] {
			nullList = append(nullList, nt)
		}
	}

	n := len(req.Tokens)
	chart := make([][]earleyItem, n+1)
	inChart := make([]map[earleyItem]bool, n+1)
	for k := 0; k <= n; k++ {
		inChart[k] = make(map[earleyItem]bool)
	}

	addItem := func(k int, it earleyItem) {
		if !inChart[k][it] {
			inChart[k][it] = true
			chart[k] = append(chart[k], it)
		}
	}

	addItem(0, earleyItem{ruleIdx: 0, dot: 0, origin: 0})

	for k := 0; k <= n; k++ {
		for idx := 0; idx < len(chart[k]); idx++ {
			it := chart[k][idx]
			r := rules[it.ruleIdx]
			if it.dot < len(r.RHS) {
				nextSym := r.RHS[it.dot]
				if nonTerms[nextSym] {
					// Predictor: add [nextSym -> . alpha, k] for all rules with LHS == nextSym
					for ri, cand := range rules {
						if cand.LHS == nextSym {
							addItem(k, earleyItem{ruleIdx: ri, dot: 0, origin: k})
						}
					}
					// Aycock-Horspool nullable advancement
					if nullable[nextSym] {
						addItem(k, earleyItem{ruleIdx: it.ruleIdx, dot: it.dot + 1, origin: it.origin})
					}
				} else if k < n && req.Tokens[k] == nextSym {
					// Scanner: advance dot into chart[k+1]
					addItem(k+1, earleyItem{ruleIdx: it.ruleIdx, dot: it.dot + 1, origin: it.origin})
				}
			} else {
				// Completer: item [B -> gamma ., j] in chart[k] advances [A -> alpha . B beta, i] in chart[j]
				lhs := r.LHS
				for _, prev := range chart[it.origin] {
					pr := rules[prev.ruleIdx]
					if prev.dot < len(pr.RHS) && pr.RHS[prev.dot] == lhs {
						addItem(k, earleyItem{ruleIdx: prev.ruleIdx, dot: prev.dot + 1, origin: prev.origin})
					}
				}
			}
		}
	}

	recognized := inChart[n][earleyItem{ruleIdx: 0, dot: 1, origin: 0}]
	chartSizes := make([]int, n+1)
	totalItems := 0
	for k := 0; k <= n; k++ {
		chartSizes[k] = len(chart[k])
		totalItems += len(chart[k])
	}

	var trees []ParseTree
	var bracketed []string
	yieldsOK := true

	if recognized {
		// Reconstruct parse trees for completed items [ruleIdx, dot, origin] at end pos `end`
		type memoKey struct {
			ruleIdx int
			dot     int
			origin  int
			end     int
			depth   int
		}
		visiting := make(map[memoKey]bool)

		var buildRHS func(ruleIdx, dot, origin, end, depth int) [][]ParseTree
		var buildSym func(sym string, startPos, endPos, depth int) []ParseTree

		buildSym = func(sym string, startPos, endPos, depth int) []ParseTree {
			if depth > 40 {
				return nil
			}
			if !nonTerms[sym] {
				if endPos == startPos+1 && req.Tokens[startPos] == sym {
					return []ParseTree{{Symbol: sym}}
				}
				return nil
			}
			var out []ParseTree
			for ri := 1; ri < len(rules); ri++ {
				r := rules[ri]
				if r.LHS != sym {
					continue
				}
				fin := earleyItem{ruleIdx: ri, dot: len(r.RHS), origin: startPos}
				if !inChart[endPos][fin] {
					continue
				}
				rhsSeqs := buildRHS(ri, len(r.RHS), startPos, endPos, depth+1)
				for _, seq := range rhsSeqs {
					out = append(out, ParseTree{Symbol: sym, Children: seq})
					if len(out) >= maxTrees {
						return out
					}
				}
			}
			return out
		}

		buildRHS = func(ruleIdx, dot, origin, end, depth int) [][]ParseTree {
			if dot == 0 {
				if origin == end {
					return [][]ParseTree{{}}
				}
				return nil
			}
			mk := memoKey{ruleIdx: ruleIdx, dot: dot, origin: origin, end: end, depth: depth}
			if visiting[mk] {
				return nil
			}
			visiting[mk] = true
			defer func() { delete(visiting, mk) }()

			r := rules[ruleIdx]
			lastSym := r.RHS[dot-1]
			var results [][]ParseTree

			for mid := origin; mid <= end; mid++ {
				prefixItem := earleyItem{ruleIdx: ruleIdx, dot: dot - 1, origin: origin}
				if !inChart[mid][prefixItem] {
					continue
				}
				rightTrees := buildSym(lastSym, mid, end, depth+1)
				if len(rightTrees) == 0 {
					continue
				}
				leftSeqs := buildRHS(ruleIdx, dot-1, origin, mid, depth+1)
				for _, lseq := range leftSeqs {
					for _, rt := range rightTrees {
						comb := make([]ParseTree, len(lseq)+1)
						copy(comb, lseq)
						comb[len(lseq)] = rt
						results = append(results, comb)
						if len(results) >= maxTrees {
							return results
						}
					}
				}
			}
			return results
		}

		trees = buildSym(start, 0, n, 0)
		bracketed = make([]string, len(trees))
		for i, tr := range trees {
			bracketed[i] = formatBracketed(tr)
			y := treeYield(tr)
			if len(y) != n {
				yieldsOK = false
			} else {
				for ti := 0; ti < n; ti++ {
					if y[ti] != req.Tokens[ti] {
						yieldsOK = false
						break
					}
				}
			}
		}
	}

	return ParseResult{
		StartSymbol:        start,
		Tokens:             req.Tokens,
		Recognized:         recognized,
		Ambiguous:          len(trees) > 1,
		ParseTreeCount:     len(trees),
		ParseTrees:         trees,
		BracketedTrees:     bracketed,
		ChartSetSizes:      chartSizes,
		TotalChartItems:    totalItems,
		NullableNonTerms:   nullList,
		TreeYieldsVerified: yieldsOK,
	}, nil
}
