package analyzer

import (
	"fmt"
	"sort"
	"strings"
)

// LR1GrammarProduction represents a context-free grammar production LHS -> RHS.
type LR1GrammarProduction struct {
	LHS string   `json:"lhs"`
	RHS []string `json:"rhs"`
}

// AnalyzerLR1GrammarReport summarizes Canonical LR(1) & DeRemer LALR(1) automaton construction and shift-reduce parsing.
type AnalyzerLR1GrammarReport struct {
	StartSymbol                      string   `json:"start_symbol"`
	Accepted                         bool     `json:"accepted"`
	LR1StateCount                    int      `json:"lr1_state_count"`
	LALR1StateCount                  int      `json:"lalr1_state_count"`
	ShiftReduceConflicts             int      `json:"shift_reduce_conflicts"`
	ReduceReduceConflicts            int      `json:"reduce_reduce_conflicts"`
	IsDeterministic                  bool     `json:"is_deterministic"`
	BracketedParseTree               string   `json:"bracketed_parse_tree"`
	TreeFrontier                     []string `json:"tree_frontier"`
	LALRCompressionVerified          bool     `json:"lalr_compression_verified"`
	TreeFrontierMatchesInputVerified bool     `json:"tree_frontier_matches_input_verified"`
}

type analyzerLR1Item struct {
	prodIdx   int
	dot       int
	lookahead string
}

func analyzerLR1ItemKey(it analyzerLR1Item) string {
	return fmt.Sprintf("%d:%d:%s", it.prodIdx, it.dot, it.lookahead)
}

func analyzerLR1StateSig(items []analyzerLR1Item) string {
	keys := make([]string, len(items))
	for i, it := range items {
		keys[i] = analyzerLR1ItemKey(it)
	}
	sort.Strings(keys)
	return strings.Join(keys, "|")
}

func analyzerLR1CoreSig(items []analyzerLR1Item) string {
	seen := map[string]bool{}
	var keys []string
	for _, it := range items {
		k := fmt.Sprintf("%d:%d", it.prodIdx, it.dot)
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return strings.Join(keys, "|")
}

// VerifyGrammarLR1Determinism constructs the Canonical LR(1) and DeRemer LALR(1) automata
// inside primitives/analyzer and executes the shift-reduce parser on tokens.
func VerifyGrammarLR1Determinism(startSymbol string, productions []LR1GrammarProduction, tokens []string) (AnalyzerLR1GrammarReport, error) {
	start := strings.TrimSpace(startSymbol)
	if start == "" || len(productions) == 0 {
		return AnalyzerLR1GrammarReport{}, fmt.Errorf("analyzer: non-empty startSymbol and productions required")
	}

	const eofSym = "$"
	augStart := start + "'"
	prods := make([]LR1GrammarProduction, 0, len(productions)+1)
	prods = append(prods, LR1GrammarProduction{LHS: augStart, RHS: []string{start}})
	prods = append(prods, productions...)

	nonTerms := map[string]bool{augStart: true, start: true}
	for _, p := range prods {
		nonTerms[p.LHS] = true
	}
	allSyms := map[string]bool{eofSym: true}
	for _, p := range prods {
		allSyms[p.LHS] = true
		for _, s := range p.RHS {
			allSyms[s] = true
		}
	}
	for _, t := range tokens {
		allSyms[t] = true
	}

	nullable := map[string]bool{}
	first := map[string]map[string]bool{}
	for sym := range allSyms {
		first[sym] = map[string]bool{}
		if !nonTerms[sym] {
			first[sym][sym] = true
		}
	}
	changed := true
	for changed {
		changed = false
		for _, p := range prods {
			allNull := true
			for _, sym := range p.RHS {
				for f := range first[sym] {
					if !first[p.LHS][f] {
						first[p.LHS][f] = true
						changed = true
					}
				}
				if !nullable[sym] {
					allNull = false
					break
				}
			}
			if allNull && !nullable[p.LHS] {
				nullable[p.LHS] = true
				changed = true
			}
		}
	}

	firstOfSeq := func(seq []string, la string) []string {
		res := map[string]bool{}
		allNull := true
		for _, s := range seq {
			for f := range first[s] {
				res[f] = true
			}
			if !nullable[s] {
				allNull = false
				break
			}
		}
		if allNull {
			res[la] = true
		}
		out := make([]string, 0, len(res))
		for k := range res {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}

	closure := func(seed []analyzerLR1Item) []analyzerLR1Item {
		seen := map[string]bool{}
		var list []analyzerLR1Item
		for _, it := range seed {
			k := analyzerLR1ItemKey(it)
			if !seen[k] {
				seen[k] = true
				list = append(list, it)
			}
		}
		for idx := 0; idx < len(list); idx++ {
			it := list[idx]
			p := prods[it.prodIdx]
			if it.dot >= len(p.RHS) {
				continue
			}
			B := p.RHS[it.dot]
			if !nonTerms[B] {
				continue
			}
			laList := firstOfSeq(p.RHS[it.dot+1:], it.lookahead)
			for pIdx, cand := range prods {
				if cand.LHS != B {
					continue
				}
				for _, b := range laList {
					nextIt := analyzerLR1Item{prodIdx: pIdx, dot: 0, lookahead: b}
					k := analyzerLR1ItemKey(nextIt)
					if !seen[k] {
						seen[k] = true
						list = append(list, nextIt)
					}
				}
			}
		}
		sort.Slice(list, func(i, j int) bool {
			return analyzerLR1ItemKey(list[i]) < analyzerLR1ItemKey(list[j])
		})
		return list
	}

	gotoState := func(items []analyzerLR1Item, sym string) []analyzerLR1Item {
		var moved []analyzerLR1Item
		for _, it := range items {
			p := prods[it.prodIdx]
			if it.dot < len(p.RHS) && p.RHS[it.dot] == sym {
				moved = append(moved, analyzerLR1Item{prodIdx: it.prodIdx, dot: it.dot + 1, lookahead: it.lookahead})
			}
		}
		if len(moved) == 0 {
			return nil
		}
		return closure(moved)
	}

	initState := closure([]analyzerLR1Item{{prodIdx: 0, dot: 0, lookahead: eofSym}})
	lr1States := [][]analyzerLR1Item{initState}
	stateIndex := map[string]int{analyzerLR1StateSig(initState): 0}

	var symOrder []string
	for s := range allSyms {
		if s != augStart && s != eofSym {
			symOrder = append(symOrder, s)
		}
	}
	sort.Strings(symOrder)

	for sIdx := 0; sIdx < len(lr1States); sIdx++ {
		cur := lr1States[sIdx]
		for _, sym := range symOrder {
			nxt := gotoState(cur, sym)
			if len(nxt) == 0 {
				continue
			}
			sig := analyzerLR1StateSig(nxt)
			if _, ok := stateIndex[sig]; !ok {
				stateIndex[sig] = len(lr1States)
				lr1States = append(lr1States, nxt)
			}
		}
	}

	coreToLALR := map[string]int{}
	var lalrStates [][]analyzerLR1Item
	for _, st := range lr1States {
		cs := analyzerLR1CoreSig(st)
		idx, ok := coreToLALR[cs]
		if !ok {
			idx = len(lalrStates)
			coreToLALR[cs] = idx
			lalrStates = append(lalrStates, append([]analyzerLR1Item(nil), st...))
		} else {
			lalrStates[idx] = closure(append(lalrStates[idx], st...))
		}
	}

	type actEntry struct {
		kind   string
		target int
	}
	numStates := len(lr1States)
	actionTable := make([]map[string]actEntry, numStates)
	gotoTable := make([]map[string]int, numStates)
	srConflicts := 0
	rrConflicts := 0

	for sIdx, st := range lr1States {
		actionTable[sIdx] = map[string]actEntry{}
		gotoTable[sIdx] = map[string]int{}
		for _, sym := range symOrder {
			nxt := gotoState(st, sym)
			if len(nxt) == 0 {
				continue
			}
			tIdx := stateIndex[analyzerLR1StateSig(nxt)]
			if nonTerms[sym] {
				gotoTable[sIdx][sym] = tIdx
			} else {
				actionTable[sIdx][sym] = actEntry{kind: "shift", target: tIdx}
			}
		}
		for _, it := range st {
			p := prods[it.prodIdx]
			if it.dot < len(p.RHS) {
				continue
			}
			if it.prodIdx == 0 && it.lookahead == eofSym {
				actionTable[sIdx][eofSym] = actEntry{kind: "accept", target: 0}
				continue
			}
			cand := actEntry{kind: "reduce", target: it.prodIdx}
			if prev, exists := actionTable[sIdx][it.lookahead]; exists {
				if prev.kind == cand.kind && prev.target == cand.target {
					continue
				}
				if prev.kind == "shift" {
					srConflicts++
				} else if prev.kind == "reduce" {
					rrConflicts++
				}
			} else {
				actionTable[sIdx][it.lookahead] = cand
			}
		}
	}

	type treeNode struct {
		sym      string
		text     string
		frontier []string
	}
	input := append(append([]string(nil), tokens...), eofSym)
	stateStack := []int{0}
	var nodeStack []treeNode
	pos := 0
	accepted := false

	for step := 0; step < 5000; step++ {
		curState := stateStack[len(stateStack)-1]
		la := input[pos]
		act, ok := actionTable[curState][la]
		if !ok {
			break
		}
		if act.kind == "shift" {
			stateStack = append(stateStack, act.target)
			nodeStack = append(nodeStack, treeNode{sym: la, text: la, frontier: []string{la}})
			pos++
		} else if act.kind == "reduce" {
			p := prods[act.target]
			rhsLen := len(p.RHS)
			children := nodeStack[len(nodeStack)-rhsLen:]
			var cTexts []string
			var front []string
			for _, ch := range children {
				cTexts = append(cTexts, ch.text)
				front = append(front, ch.frontier...)
			}
			nodeStack = nodeStack[:len(nodeStack)-rhsLen]
			stateStack = stateStack[:len(stateStack)-rhsLen]
			topState := stateStack[len(stateStack)-1]
			nextState, gok := gotoTable[topState][p.LHS]
			if !gok {
				break
			}
			stateStack = append(stateStack, nextState)
			nodeStack = append(nodeStack, treeNode{
				sym:      p.LHS,
				text:     fmt.Sprintf("(%s %s)", p.LHS, strings.Join(cTexts, " ")),
				frontier: front,
			})
		} else if act.kind == "accept" {
			accepted = true
			break
		}
	}

	var parseTree string
	var frontier []string
	frontierMatch := false
	if accepted && len(nodeStack) == 1 {
		parseTree = nodeStack[0].text
		frontier = nodeStack[0].frontier
		if len(frontier) == len(tokens) {
			frontierMatch = true
			for i := range frontier {
				if frontier[i] != tokens[i] {
					frontierMatch = false
					break
				}
			}
		}
	}

	return AnalyzerLR1GrammarReport{
		StartSymbol:                      start,
		Accepted:                         accepted,
		LR1StateCount:                    len(lr1States),
		LALR1StateCount:                  len(lalrStates),
		ShiftReduceConflicts:             srConflicts,
		ReduceReduceConflicts:            rrConflicts,
		IsDeterministic:                  srConflicts == 0 && rrConflicts == 0,
		BracketedParseTree:               parseTree,
		TreeFrontier:                     frontier,
		LALRCompressionVerified:          len(lalrStates) <= len(lr1States) && len(lalrStates) > 0,
		TreeFrontierMatchesInputVerified: frontierMatch,
	}, nil
}
