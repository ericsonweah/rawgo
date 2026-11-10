package lr1

import (
	"fmt"
	"sort"
	"strings"
)

// Production represents a context-free grammar production LHS -> RHS (empty RHS represents epsilon).
type Production struct {
	LHS string   `json:"lhs"`
	RHS []string `json:"rhs"`
}

// ParseStep records a single Shift, Reduce, or Accept transition of the LR(1) shift-reduce stack machine.
type ParseStep struct {
	Step       int      `json:"step"`
	StateStack []int    `json:"state_stack"`
	Lookahead  string   `json:"lookahead"`
	Action     string   `json:"action"`
	RuleUsed   string   `json:"rule_used,omitempty"`
	SymbolStack []string `json:"symbol_stack"`
}

// ParseRequest specifies a Context-Free Grammar and an input token stream for LR(1)/LALR(1) parsing.
type ParseRequest struct {
	StartSymbol string       `json:"start_symbol"`
	Productions []Production `json:"productions"`
	Tokens      []string     `json:"tokens"`
	Mode        string       `json:"mode"` // "lr1" (default) or "lalr1"
}

// ParseResult reports LR(1) and LALR(1) automaton state counts, conflict diagnostics,
// shift-reduce execution trace, bracketed parse tree, and structural verifications.
type ParseResult struct {
	StartSymbol                      string              `json:"start_symbol"`
	Mode                             string              `json:"mode"`
	Accepted                         bool                `json:"accepted"`
	LR1StateCount                    int                 `json:"lr1_state_count"`
	LALR1StateCount                  int                 `json:"lalr1_state_count"`
	ShiftReduceConflicts             int                 `json:"shift_reduce_conflicts"`
	ReduceReduceConflicts            int                 `json:"reduce_reduce_conflicts"`
	IsDeterministic                  bool                `json:"is_deterministic"`
	FirstSets                        map[string][]string `json:"first_sets"`
	BracketedParseTree               string              `json:"bracketed_parse_tree"`
	TreeFrontier                     []string            `json:"tree_frontier"`
	Steps                            []ParseStep         `json:"steps"`
	LALRCompressionVerified          bool                `json:"lalr_compression_verified"`
	TreeFrontierMatchesInputVerified bool                `json:"tree_frontier_matches_input_verified"`
}

type lr1Item struct {
	prodIdx   int
	dot       int
	lookahead string
}

func itemKey(it lr1Item) string {
	return fmt.Sprintf("%d:%d:%s", it.prodIdx, it.dot, it.lookahead)
}

func stateSignature(items []lr1Item) string {
	keys := make([]string, len(items))
	for i, it := range items {
		keys[i] = itemKey(it)
	}
	sort.Strings(keys)
	return strings.Join(keys, "|")
}

func coreSignature(items []lr1Item) string {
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

// ParseLR1 constructs both Canonical LR(1) and DeRemer LALR(1) automata, checks for Shift/Reduce and
// Reduce/Reduce conflicts, and executes the deterministic bottom-up shift-reduce parser.
func ParseLR1(req ParseRequest) (ParseResult, error) {
	start := strings.TrimSpace(req.StartSymbol)
	if start == "" || len(req.Productions) == 0 {
		return ParseResult{}, fmt.Errorf("lr1: non-empty start_symbol and productions are required")
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = "lr1"
	}
	if mode != "lr1" && mode != "lalr1" {
		return ParseResult{}, fmt.Errorf("lr1: mode must be lr1 or lalr1")
	}

	const eofSym = "$"
	augStart := start + "'"
	prods := make([]Production, 0, len(req.Productions)+1)
	prods = append(prods, Production{LHS: augStart, RHS: []string{start}})
	prods = append(prods, req.Productions...)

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
	for _, t := range req.Tokens {
		allSyms[t] = true
	}

	// Compute nullable and FIRST sets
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

	firstOfSeq := func(seq []string, lookahead string) []string {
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
			res[lookahead] = true
		}
		out := make([]string, 0, len(res))
		for k := range res {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}

	closure := func(seed []lr1Item) []lr1Item {
		seen := map[string]bool{}
		var list []lr1Item
		for _, it := range seed {
			k := itemKey(it)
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
			beta := p.RHS[it.dot+1:]
			laList := firstOfSeq(beta, it.lookahead)
			for pIdx, cand := range prods {
				if cand.LHS != B {
					continue
				}
				for _, b := range laList {
					nextIt := lr1Item{prodIdx: pIdx, dot: 0, lookahead: b}
					k := itemKey(nextIt)
					if !seen[k] {
						seen[k] = true
						list = append(list, nextIt)
					}
				}
			}
		}
		sort.Slice(list, func(i, j int) bool {
			return itemKey(list[i]) < itemKey(list[j])
		})
		return list
	}

	gotoState := func(items []lr1Item, sym string) []lr1Item {
		var moved []lr1Item
		for _, it := range items {
			p := prods[it.prodIdx]
			if it.dot < len(p.RHS) && p.RHS[it.dot] == sym {
				moved = append(moved, lr1Item{prodIdx: it.prodIdx, dot: it.dot + 1, lookahead: it.lookahead})
			}
		}
		if len(moved) == 0 {
			return nil
		}
		return closure(moved)
	}

	// Build Canonical LR(1) states
	initState := closure([]lr1Item{{prodIdx: 0, dot: 0, lookahead: eofSym}})
	lr1States := [][]lr1Item{initState}
	stateIndex := map[string]int{stateSignature(initState): 0}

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
			sig := stateSignature(nxt)
			if _, ok := stateIndex[sig]; !ok {
				stateIndex[sig] = len(lr1States)
				lr1States = append(lr1States, nxt)
			}
		}
	}

	// Build DeRemer LALR(1) states by merging LR(1) states with identical LR(0) cores
	coreToLALR := map[string]int{}
	var lalrStates [][]lr1Item
	lr1ToLALR := make([]int, len(lr1States))
	for i, st := range lr1States {
		cs := coreSignature(st)
		idx, ok := coreToLALR[cs]
		if !ok {
			idx = len(lalrStates)
			coreToLALR[cs] = idx
			lalrStates = append(lalrStates, append([]lr1Item(nil), st...))
		} else {
			merged := append(lalrStates[idx], st...)
			lalrStates[idx] = closure(merged)
		}
		lr1ToLALR[i] = idx
	}

	activeStates := lr1States
	if mode == "lalr1" {
		activeStates = lalrStates
	}
	numStates := len(activeStates)

	type actionEntry struct {
		kind   string // "shift", "reduce", "accept"
		target int
	}
	actionTable := make([]map[string]actionEntry, numStates)
	gotoTable := make([]map[string]int, numStates)
	srConflicts := 0
	rrConflicts := 0

	// Map state signatures for activeStates
	activeSigToIdx := map[string]int{}
	activeCoreToIdx := map[string]int{}
	for idx, st := range activeStates {
		activeSigToIdx[stateSignature(st)] = idx
		activeCoreToIdx[coreSignature(st)] = idx
	}

	for sIdx, st := range activeStates {
		actionTable[sIdx] = map[string]actionEntry{}
		gotoTable[sIdx] = map[string]int{}

		// Shifts and Gotos
		for _, sym := range symOrder {
			nxt := gotoState(st, sym)
			if len(nxt) == 0 {
				continue
			}
			var targetIdx int
			if mode == "lr1" {
				targetIdx = activeSigToIdx[stateSignature(nxt)]
			} else {
				targetIdx = activeCoreToIdx[coreSignature(nxt)]
			}
			if nonTerms[sym] {
				gotoTable[sIdx][sym] = targetIdx
			} else {
				actionTable[sIdx][sym] = actionEntry{kind: "shift", target: targetIdx}
			}
		}

		// Reduces and Accepts
		for _, it := range st {
			p := prods[it.prodIdx]
			if it.dot < len(p.RHS) {
				continue
			}
			if it.prodIdx == 0 && it.lookahead == eofSym {
				actionTable[sIdx][eofSym] = actionEntry{kind: "accept", target: 0}
				continue
			}
			cand := actionEntry{kind: "reduce", target: it.prodIdx}
			if prev, exists := actionTable[sIdx][it.lookahead]; exists {
				if prev.kind == cand.kind && prev.target == cand.target {
					continue
				}
				if prev.kind == "shift" {
					srConflicts++
				} else if prev.kind == "reduce" {
					rrConflicts++
					if cand.target < prev.target {
						actionTable[sIdx][it.lookahead] = cand
					}
				}
			} else {
				actionTable[sIdx][it.lookahead] = cand
			}
		}
	}

	// Execute deterministic shift-reduce parser
	type treeNode struct {
		sym      string
		text     string
		frontier []string
	}
	input := append(append([]string(nil), req.Tokens...), eofSym)
	stateStack := []int{0}
	var nodeStack []treeNode
	var steps []ParseStep
	pos := 0
	accepted := false
	stepNum := 0

	for stepNum < 5000 {
		stepNum++
		curState := stateStack[len(stateStack)-1]
		la := input[pos]
		act, ok := actionTable[curState][la]
		symStack := make([]string, len(nodeStack))
		for i, nd := range nodeStack {
			symStack[i] = nd.sym
		}
		if !ok {
			steps = append(steps, ParseStep{
				Step:        stepNum,
				StateStack:  append([]int(nil), stateStack...),
				Lookahead:   la,
				Action:      "error",
				SymbolStack: symStack,
			})
			break
		}
		if act.kind == "shift" {
			steps = append(steps, ParseStep{
				Step:        stepNum,
				StateStack:  append([]int(nil), stateStack...),
				Lookahead:   la,
				Action:      fmt.Sprintf("shift %d", act.target),
				SymbolStack: symStack,
			})
			stateStack = append(stateStack, act.target)
			nodeStack = append(nodeStack, treeNode{
				sym:      la,
				text:     la,
				frontier: []string{la},
			})
			pos++
		} else if act.kind == "reduce" {
			p := prods[act.target]
			rhsLen := len(p.RHS)
			ruleStr := fmt.Sprintf("%s -> %s", p.LHS, strings.Join(p.RHS, " "))
			steps = append(steps, ParseStep{
				Step:        stepNum,
				StateStack:  append([]int(nil), stateStack...),
				Lookahead:   la,
				Action:      fmt.Sprintf("reduce %d", act.target),
				RuleUsed:    ruleStr,
				SymbolStack: symStack,
			})
			children := nodeStack[len(nodeStack)-rhsLen:]
			var childTexts []string
			var front []string
			for _, ch := range children {
				childTexts = append(childTexts, ch.text)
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
				text:     fmt.Sprintf("(%s %s)", p.LHS, strings.Join(childTexts, " ")),
				frontier: front,
			})
		} else if act.kind == "accept" {
			steps = append(steps, ParseStep{
				Step:        stepNum,
				StateStack:  append([]int(nil), stateStack...),
				Lookahead:   la,
				Action:      "accept",
				SymbolStack: symStack,
			})
			accepted = true
			break
		}
	}

	firstMapOut := map[string][]string{}
	for s, set := range first {
		if nonTerms[s] && s != augStart {
			var arr []string
			for k := range set {
				arr = append(arr, k)
			}
			sort.Strings(arr)
			firstMapOut[s] = arr
		}
	}

	var parseTree string
	var frontier []string
	frontierMatch := false
	if accepted && len(nodeStack) == 1 {
		parseTree = nodeStack[0].text
		frontier = nodeStack[0].frontier
		if len(frontier) == len(req.Tokens) {
			frontierMatch = true
			for i := range frontier {
				if frontier[i] != req.Tokens[i] {
					frontierMatch = false
					break
				}
			}
		}
	}

	return ParseResult{
		StartSymbol:                      start,
		Mode:                             mode,
		Accepted:                         accepted,
		LR1StateCount:                    len(lr1States),
		LALR1StateCount:                  len(lalrStates),
		ShiftReduceConflicts:             srConflicts,
		ReduceReduceConflicts:            rrConflicts,
		IsDeterministic:                  srConflicts == 0 && rrConflicts == 0,
		FirstSets:                        firstMapOut,
		BracketedParseTree:               parseTree,
		TreeFrontier:                     frontier,
		Steps:                            steps,
		LALRCompressionVerified:          len(lalrStates) <= len(lr1States) && len(lalrStates) > 0,
		TreeFrontierMatchesInputVerified: frontierMatch,
	}, nil
}
