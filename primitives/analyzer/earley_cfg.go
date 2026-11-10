package analyzer

import (
	"fmt"
	"strings"
)

// EarleyRule represents a Context-Free Grammar production rule LHS -> RHS.
type EarleyRule struct {
	LHS string   `json:"lhs"`
	RHS []string `json:"rhs"`
}

// EarleyAmbiguityReport summarizes Jay Earley CFG chart parsing and ambiguity analysis.
type EarleyAmbiguityReport struct {
	StartSymbol        string   `json:"start_symbol"`
	Tokens             []string `json:"tokens"`
	Recognized         bool     `json:"recognized"`
	Ambiguous          bool     `json:"ambiguous"`
	ParseTreeCount     int      `json:"parse_tree_count"`
	BracketedTrees     []string `json:"bracketed_trees"`
	TotalChartItems    int      `json:"total_chart_items"`
	TreeYieldsVerified bool     `json:"tree_yields_verified"`
}

type earleyItem struct {
	ruleIdx int
	dot     int
	origin  int
}

type earleyNode struct {
	symbol   string
	children []earleyNode
}

func earleyNodeYield(n earleyNode) []string {
	if len(n.children) == 0 {
		return []string{n.symbol}
	}
	var out []string
	for _, c := range n.children {
		out = append(out, earleyNodeYield(c)...)
	}
	return out
}

func earleyNodeBracketed(n earleyNode) string {
	if len(n.children) == 0 {
		return n.symbol
	}
	parts := make([]string, len(n.children))
	for i, c := range n.children {
		parts[i] = earleyNodeBracketed(c)
	}
	return "(" + n.symbol + " " + strings.Join(parts, " ") + ")"
}

// AnalyzeGrammarAmbiguityEarley runs a self-contained Jay Earley CFG chart parser
// on the supplied rules and token sequence to detect syntactic ambiguity and enumerate parse trees.
func AnalyzeGrammarAmbiguityEarley(startSymbol string, userRules []EarleyRule, tokens []string, maxTrees int) (EarleyAmbiguityReport, error) {
	start := strings.TrimSpace(startSymbol)
	if start == "" || len(userRules) == 0 {
		return EarleyAmbiguityReport{}, fmt.Errorf("analyzer: startSymbol and non-empty rules required")
	}
	if maxTrees <= 0 {
		maxTrees = 16
	}
	const gamma = "__GAMMA__"
	rules := make([]EarleyRule, 0, len(userRules)+1)
	rules = append(rules, EarleyRule{LHS: gamma, RHS: []string{start}})
	nonTerms := map[string]bool{gamma: true}
	for _, r := range userRules {
		nonTerms[r.LHS] = true
		rules = append(rules, r)
	}
	nullable := map[string]bool{}
	changed := true
	for changed {
		changed = false
		for _, r := range rules {
			if nullable[r.LHS] {
				continue
			}
			allNull := true
			for _, s := range r.RHS {
				if !nullable[s] {
					allNull = false
					break
				}
			}
			if allNull {
				nullable[r.LHS] = true
				changed = true
			}
		}
	}

	n := len(tokens)
	chart := make([][]earleyItem, n+1)
	seen := make([]map[earleyItem]bool, n+1)
	for k := 0; k <= n; k++ {
		seen[k] = make(map[earleyItem]bool)
	}
	addItem := func(k int, it earleyItem) {
		if !seen[k][it] {
			seen[k][it] = true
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
					for rIdx := 1; rIdx < len(rules); rIdx++ {
						if rules[rIdx].LHS == nextSym {
							addItem(k, earleyItem{ruleIdx: rIdx, dot: 0, origin: k})
						}
					}
					if nullable[nextSym] {
						addItem(k, earleyItem{ruleIdx: it.ruleIdx, dot: it.dot + 1, origin: it.origin})
					}
				} else if k < n && tokens[k] == nextSym {
					addItem(k+1, earleyItem{ruleIdx: it.ruleIdx, dot: it.dot + 1, origin: it.origin})
				}
			} else {
				for _, prev := range chart[it.origin] {
					pr := rules[prev.ruleIdx]
					if prev.dot < len(pr.RHS) && pr.RHS[prev.dot] == r.LHS {
						addItem(k, earleyItem{ruleIdx: prev.ruleIdx, dot: prev.dot + 1, origin: prev.origin})
					}
				}
			}
		}
	}

	recognized := seen[n][earleyItem{ruleIdx: 0, dot: 1, origin: 0}]
	totalItems := 0
	for k := 0; k <= n; k++ {
		totalItems += len(chart[k])
	}

	var bracketed []string
	verified := true
	if recognized {
		type stateKey struct {
			sym   string
			start int
			end   int
		}
		inProgress := map[stateKey]bool{}
		var buildRule func(r EarleyRule, pos, cur, end int) [][]earleyNode
		var buildSym func(sym string, i, j int) []earleyNode

		buildRule = func(r EarleyRule, pos, cur, end int) [][]earleyNode {
			if pos == len(r.RHS) {
				if cur == end {
					return [][]earleyNode{{}}
				}
				return nil
			}
			sym := r.RHS[pos]
			var out [][]earleyNode
			if !nonTerms[sym] {
				if cur < end && cur < n && tokens[cur] == sym {
					tails := buildRule(r, pos+1, cur+1, end)
					for _, t := range tails {
						row := make([]earleyNode, 0, 1+len(t))
						row = append(row, earleyNode{symbol: sym})
						row = append(row, t...)
						out = append(out, row)
					}
				}
				return out
			}
			for mid := cur; mid <= end; mid++ {
				sub := buildSym(sym, cur, mid)
				if len(sub) == 0 {
					continue
				}
				tails := buildRule(r, pos+1, mid, end)
				for _, sTree := range sub {
					for _, t := range tails {
						row := make([]earleyNode, 0, 1+len(t))
						row = append(row, sTree)
						row = append(row, t...)
						out = append(out, row)
						if len(out) >= maxTrees {
							return out
						}
					}
				}
			}
			return out
		}

		buildSym = func(sym string, i, j int) []earleyNode {
			key := stateKey{sym: sym, start: i, end: j}
			if inProgress[key] {
				return nil
			}
			inProgress[key] = true
			defer func() { delete(inProgress, key) }()
			var trees []earleyNode
			for rIdx := 1; rIdx < len(rules); rIdx++ {
				r := rules[rIdx]
				if r.LHS != sym {
					continue
				}
				if !seen[j][earleyItem{ruleIdx: rIdx, dot: len(r.RHS), origin: i}] {
					continue
				}
				for _, ch := range buildRule(r, 0, i, j) {
					trees = append(trees, earleyNode{symbol: sym, children: ch})
					if len(trees) >= maxTrees {
						return trees
					}
				}
			}
			return trees
		}

		trees := buildSym(start, 0, n)
		seenBr := map[string]bool{}
		for _, t := range trees {
			b := earleyNodeBracketed(t)
			if !seenBr[b] {
				seenBr[b] = true
				bracketed = append(bracketed, b)
				y := earleyNodeYield(t)
				if len(y) != len(tokens) {
					verified = false
				}
			}
		}
	}

	return EarleyAmbiguityReport{
		StartSymbol:        start,
		Tokens:             tokens,
		Recognized:         recognized,
		Ambiguous:          len(bracketed) > 1,
		ParseTreeCount:     len(bracketed),
		BracketedTrees:     bracketed,
		TotalChartItems:    totalItems,
		TreeYieldsVerified: verified,
	}, nil
}
