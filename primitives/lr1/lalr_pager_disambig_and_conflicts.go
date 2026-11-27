package lr1

import (
	"fmt"
	"sort"
	"strings"
	"sync/atomic"
)

// Version identifies the primitives/lr1 release version.
const Version = "0.2.0"

// Associativity specifies Yacc/Menhir operator associativity for Shift/Reduce disambiguation.
type Associativity string

const (
	AssocNone     Associativity = ""
	AssocLeft     Associativity = "%left"
	AssocRight    Associativity = "%right"
	AssocNonAssoc Associativity = "%nonassoc"
)

// PrecedenceDecl assigns an operator associativity and precedence level (higher Level binds tighter)
// to one or more terminal or pseudo-terminal (%prec) symbols.
type PrecedenceDecl struct {
	Assoc   Associativity `json:"assoc"`
	Level   int           `json:"level"`
	Symbols []string      `json:"symbols"`
}

// GrammarSpec configures CompileLALR1 with productions, operator precedence/associativity,
// Pager/DeRemer/Canonical state-merging strategy, and error-recovery synchronizing tokens.
type GrammarSpec struct {
	StartSymbol    string           `json:"start_symbol"`
	Productions    []Production     `json:"productions"`
	Precedence     []PrecedenceDecl `json:"precedence,omitempty"`
	RulePrecedence map[int]string   `json:"rule_precedence,omitempty"` // 0-based Production index -> %prec symbol
	SyncTokens     []string         `json:"sync_tokens,omitempty"`
	MergeStrategy  string           `json:"merge_strategy,omitempty"` // "pager" (default), "lalr1", or "lr1"
}

// AutomatonConflict describes an unresolved Shift/Reduce or Reduce/Reduce conflict in a compiled parser state.
type AutomatonConflict struct {
	Kind        string `json:"kind"` // "shift/reduce" or "reduce/reduce"
	State       int    `json:"state"`
	Lookahead   string `json:"lookahead"`
	ShiftTarget int    `json:"shift_target,omitempty"`
	ReduceRuleA int    `json:"reduce_rule_a"` // 1-based augmented production index
	ReduceRuleB int    `json:"reduce_rule_b,omitempty"`
	RuleAString string `json:"rule_a_string"`
	RuleBString string `json:"rule_b_string,omitempty"`
}

type lrActionKind uint8

const (
	actError lrActionKind = iota
	actShift
	actReduce
	actAccept
	actNonAssocError
)

type lrAction struct {
	kind   lrActionKind
	target int
}

type opPrec struct {
	assoc Associativity
	level int
}

var cstNodeSeq atomic.Uint64

// CSTNode is an immutable Concrete Syntax Tree node annotated with parser pre-state and
// right-context lookahead metadata for Wagner-Graham O(1) incremental subtree reuse.
type CSTNode struct {
	ID              uint64     `json:"id"`
	Symbol          string     `json:"symbol"`
	RuleIndex       int        `json:"rule_index"` // -1 for terminal leaf, -2 for recovered error node
	TokenCount      int        `json:"token_count"`
	PreState        int        `json:"pre_state"`
	FollowLookahead string     `json:"follow_lookahead"`
	Children        []*CSTNode `json:"children,omitempty"`
}

// Bracketed formats the CSTNode in canonical Lisp-style parenthesized notation matching ParseLR1.
func (n *CSTNode) Bracketed() string {
	if n == nil {
		return ""
	}
	if len(n.Children) == 0 {
		if n.RuleIndex >= 0 {
			return fmt.Sprintf("(%s)", n.Symbol)
		}
		return n.Symbol
	}
	parts := make([]string, len(n.Children))
	for i, ch := range n.Children {
		parts[i] = ch.Bracketed()
	}
	return fmt.Sprintf("(%s %s)", n.Symbol, strings.Join(parts, " "))
}

// Frontier extracts the ordered leaf terminal sequence spanned by n.
func (n *CSTNode) Frontier() []string {
	var out []string
	var walk func(cur *CSTNode)
	walk = func(cur *CSTNode) {
		if cur == nil {
			return
		}
		if len(cur.Children) == 0 {
			if cur.RuleIndex == -1 {
				out = append(out, cur.Symbol)
			}
			return
		}
		for _, ch := range cur.Children {
			walk(ch)
		}
	}
	walk(n)
	return out
}

// CompiledParser holds compiled Canonical LR(1), DeRemer LALR(1), or Pager weak-compatibility
// LALR(1) action/goto tables, precedence metadata, and conflict diagnostics.
type CompiledParser struct {
	StartSymbol          string              `json:"start_symbol"`
	MergeStrategy        string              `json:"merge_strategy"`
	LR1StateCount        int                 `json:"lr1_state_count"`
	MergedStateCount     int                 `json:"merged_state_count"`
	ResolvedByPrecedence int                 `json:"resolved_by_precedence"`
	UnresolvedConflicts  []AutomatonConflict `json:"unresolved_conflicts,omitempty"`

	augStart    string
	prods       []Production // prods[0] = S' -> S
	nonTerms    map[string]bool
	terminals   []string
	symOrder    []string
	nullable    map[string]bool
	first       map[string]map[string]bool
	states      [][]lr1Item
	actionTable []map[string]lrAction
	multiAction []map[string][]lrAction // retains all conflicting actions for Menhir counterexample synthesis
	gotoTable   []map[string]int
	syncTokens  map[string]bool
}

const eofToken = "$"

func formatProd(p Production) string {
	if len(p.RHS) == 0 {
		return p.LHS + " -> ε"
	}
	return p.LHS + " -> " + strings.Join(p.RHS, " ")
}

// CompileLALR1 compiles a context-free grammar using Pager's (1977) weak-compatibility LALR(1)
// state-merging algorithm (or "lalr1" DeRemer / "lr1" Canonical Knuth when specified in spec.MergeStrategy),
// applying %left / %right / %nonassoc operator precedence and associativity disambiguation.
func CompileLALR1(spec GrammarSpec) (*CompiledParser, error) {
	start := strings.TrimSpace(spec.StartSymbol)
	if start == "" || len(spec.Productions) == 0 {
		return nil, fmt.Errorf("lr1: non-empty start_symbol and productions are required")
	}
	strategy := strings.ToLower(strings.TrimSpace(spec.MergeStrategy))
	if strategy == "" {
		strategy = "pager"
	}
	if strategy != "pager" && strategy != "lalr1" && strategy != "deremer" && strategy != "lr1" {
		return nil, fmt.Errorf("lr1: unsupported merge_strategy %q", spec.MergeStrategy)
	}
	if strategy == "deremer" {
		strategy = "lalr1"
	}

	augStart := start + "'"
	prods := make([]Production, 0, len(spec.Productions)+1)
	prods = append(prods, Production{LHS: augStart, RHS: []string{start}})
	prods = append(prods, spec.Productions...)

	nonTerms := map[string]bool{augStart: true, start: true}
	for _, p := range prods {
		nonTerms[p.LHS] = true
	}

	allSyms := map[string]bool{eofToken: true}
	for _, p := range prods {
		allSyms[p.LHS] = true
		for _, s := range p.RHS {
			allSyms[s] = true
		}
	}

	precMap := make(map[string]opPrec)
	for idx, decl := range spec.Precedence {
		lvl := decl.Level
		if lvl <= 0 {
			lvl = idx + 1
		}
		for _, sym := range decl.Symbols {
			precMap[sym] = opPrec{assoc: decl.Assoc, level: lvl}
			allSyms[sym] = true
		}
	}

	// Determine each production's effective precedence (explicit RulePrecedence[origIdx] or rightmost terminal).
	prodPrec := make([]opPrec, len(prods))
	for pIdx := 1; pIdx < len(prods); pIdx++ {
		origIdx := pIdx - 1
		if overrideSym, ok := spec.RulePrecedence[origIdx]; ok {
			if pr, exists := precMap[overrideSym]; exists {
				prodPrec[pIdx] = pr
				continue
			}
		}
		rhs := prods[pIdx].RHS
		for j := len(rhs) - 1; j >= 0; j-- {
			if !nonTerms[rhs[j]] {
				if pr, exists := precMap[rhs[j]]; exists {
					prodPrec[pIdx] = pr
				}
				break
			}
		}
	}

	// Compute nullable & FIRST sets.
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
		list := make([]lr1Item, 0, len(seed)*2)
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
			laList := firstOfSeq(p.RHS[it.dot+1:], it.lookahead)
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

	gotoItems := func(items []lr1Item, sym string) []lr1Item {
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

	var symOrder []string
	var terminals []string
	for s := range allSyms {
		if !nonTerms[s] {
			terminals = append(terminals, s)
		}
		if s != augStart && s != eofToken {
			symOrder = append(symOrder, s)
		}
	}
	sort.Strings(symOrder)
	sort.Strings(terminals)

	// Step 1: Build Canonical LR(1) states and cache LR(1) transition table
	initState := closure([]lr1Item{{prodIdx: 0, dot: 0, lookahead: eofToken}})
	lr1States := [][]lr1Item{initState}
	sigToLR1 := map[string]int{stateSignature(initState): 0}
	var lr1Trans []map[string]int

	for sIdx := 0; sIdx < len(lr1States); sIdx++ {
		cur := lr1States[sIdx]
		tmap := make(map[string]int)
		for _, sym := range symOrder {
			nxt := gotoItems(cur, sym)
			if len(nxt) == 0 {
				continue
			}
			sig := stateSignature(nxt)
			dst, ok := sigToLR1[sig]
			if !ok {
				dst = len(lr1States)
				sigToLR1[sig] = dst
				lr1States = append(lr1States, nxt)
			}
			tmap[sym] = dst
		}
		lr1Trans = append(lr1Trans, tmap)
	}

	// Helper for Pager (1977) weak-compatibility check between two states sharing an identical LR(0) core:
	isSeqNullable := func(seq []string) bool {
		for _, s := range seq {
			if !nullable[s] {
				return false
			}
		}
		return true
	}
	suffixesCanCoReduce := func(c1, c2 [2]int) bool {
		r1 := prods[c1[0]].RHS[c1[1]:]
		r2 := prods[c2[0]].RHS[c2[1]:]
		common := len(r1)
		if len(r2) < common {
			common = len(r2)
		}
		for k := 0; k < common; k++ {
			if r1[k] != r2[k] {
				return false
			}
		}
		return isSeqNullable(r1[common:]) && isSeqNullable(r2[common:])
	}
	pagerWeaklyCompatible := func(stA, stB []lr1Item) bool {
		laA := map[[2]int]map[string]bool{}
		laB := map[[2]int]map[string]bool{}
		coreMap := map[[2]int]bool{}
		for _, it := range stA {
			ck := [2]int{it.prodIdx, it.dot}
			coreMap[ck] = true
			if laA[ck] == nil {
				laA[ck] = map[string]bool{}
			}
			laA[ck][it.lookahead] = true
		}
		for _, it := range stB {
			ck := [2]int{it.prodIdx, it.dot}
			coreMap[ck] = true
			if laB[ck] == nil {
				laB[ck] = map[string]bool{}
			}
			laB[ck][it.lookahead] = true
		}
		cores := make([][2]int, 0, len(coreMap))
		for ck := range coreMap {
			cores = append(cores, ck)
		}
		hasOverlap := func(m1, m2 map[string]bool) bool {
			for k := range m1 {
				if m2[k] {
					return true
				}
			}
			return false
		}
		for i := 0; i < len(cores); i++ {
			for j := i + 1; j < len(cores); j++ {
				c1, c2 := cores[i], cores[j]
				if !suffixesCanCoReduce(c1, c2) {
					continue
				}
				// Pager (1977) Definition 1:
				// If neither stA nor stB already has an internal overlap between c1 and c2,
				// merging stA and stB is forbidden if cross-lookaheads (laA[c1]&laB[c2] or laB[c1]&laA[c2]) overlap!
				if hasOverlap(laA[c1], laA[c2]) || hasOverlap(laB[c1], laB[c2]) {
					continue
				}
				if hasOverlap(laA[c1], laB[c2]) || hasOverlap(laB[c1], laA[c2]) {
					return false
				}
			}
		}
		return true
	}

	// Step 2: Construct active state set according to MergeStrategy ("lr1", "lalr1", or "pager")
	var activeStates [][]lr1Item
	lr1ToActive := make([]int, len(lr1States))

	switch strategy {
	case "lr1":
		activeStates = lr1States
		for i := range lr1States {
			lr1ToActive[i] = i
		}
	case "lalr1":
		coreToIdx := map[string]int{}
		for i, st := range lr1States {
			cs := coreSignature(st)
			idx, ok := coreToIdx[cs]
			if !ok {
				idx = len(activeStates)
				coreToIdx[cs] = idx
				activeStates = append(activeStates, append([]lr1Item(nil), st...))
			} else {
				activeStates[idx] = closure(append(activeStates[idx], st...))
			}
			lr1ToActive[i] = idx
		}
	case "pager":
		coreBuckets := map[string][]int{}
		var tempStates [][]lr1Item
		for i, st := range lr1States {
			cs := coreSignature(st)
			matchedIdx := -1
			for _, candIdx := range coreBuckets[cs] {
				if pagerWeaklyCompatible(tempStates[candIdx], st) {
					matchedIdx = candIdx
					break
				}
			}
			if matchedIdx == -1 {
				matchedIdx = len(tempStates)
				tempStates = append(tempStates, append([]lr1Item(nil), st...))
				coreBuckets[cs] = append(coreBuckets[cs], matchedIdx)
			} else {
				tempStates[matchedIdx] = closure(append(tempStates[matchedIdx], st...))
			}
			lr1ToActive[i] = matchedIdx
		}
		// Partition refinement: ensure every merged state has single-valued transitions when a downstream core split occurred!
		for {
			refined := false
			sigToNewGroup := make(map[string]int)
			nextAssign := make([]int, len(lr1States))
			for i := range lr1States {
				var sb strings.Builder
				sb.WriteString(fmt.Sprintf("%d|", lr1ToActive[i]))
				for _, sym := range symOrder {
					if dstLR, ok := lr1Trans[i][sym]; ok {
						sb.WriteString(fmt.Sprintf("%s:%d,", sym, lr1ToActive[dstLR]))
					}
				}
				key := sb.String()
				g, ok := sigToNewGroup[key]
				if !ok {
					g = len(sigToNewGroup)
					sigToNewGroup[key] = g
				}
				nextAssign[i] = g
			}
			if len(sigToNewGroup) > len(tempStates) {
				refined = true
			}
			lr1ToActive = nextAssign
			tempStates = make([][]lr1Item, len(sigToNewGroup))
			for i, st := range lr1States {
				g := lr1ToActive[i]
				if len(tempStates[g]) == 0 {
					tempStates[g] = append([]lr1Item(nil), st...)
				} else {
					tempStates[g] = closure(append(tempStates[g], st...))
				}
			}
			if !refined {
				break
			}
		}
		activeStates = tempStates
	}

	// Build transition table among activeStates by projecting cached LR(1) transitions.
	numStates := len(activeStates)
	actionTable := make([]map[string]lrAction, numStates)
	multiAction := make([]map[string][]lrAction, numStates)
	gotoTable := make([]map[string]int, numStates)
	for s := 0; s < numStates; s++ {
		actionTable[s] = make(map[string]lrAction)
		multiAction[s] = make(map[string][]lrAction)
		gotoTable[s] = make(map[string]int)
	}

	appendUniqueMulti := func(s int, la string, act lrAction) {
		for _, ex := range multiAction[s][la] {
			if ex == act {
				return
			}
		}
		multiAction[s][la] = append(multiAction[s][la], act)
	}

	for lrIdx := range lr1States {
		srcActive := lr1ToActive[lrIdx]
		for sym, dstLR := range lr1Trans[lrIdx] {
			dstActive := lr1ToActive[dstLR]
			if nonTerms[sym] {
				gotoTable[srcActive][sym] = dstActive
			} else {
				sh := lrAction{kind: actShift, target: dstActive}
				actionTable[srcActive][sym] = sh
				appendUniqueMulti(srcActive, sym, sh)
			}
		}
	}

	// Populate Reduce / Accept actions with %left / %right / %nonassoc disambiguation!
	var conflicts []AutomatonConflict
	resolvedByPrec := 0

	for sIdx, st := range activeStates {
		for _, it := range st {
			p := prods[it.prodIdx]
			if it.dot < len(p.RHS) {
				continue
			}
			if it.prodIdx == 0 && it.lookahead == eofToken {
				acc := lrAction{kind: actAccept, target: 0}
				actionTable[sIdx][eofToken] = acc
				appendUniqueMulti(sIdx, eofToken, acc)
				continue
			}

			red := lrAction{kind: actReduce, target: it.prodIdx}
			appendUniqueMulti(sIdx, it.lookahead, red)

			prev, exists := actionTable[sIdx][it.lookahead]
			if !exists {
				actionTable[sIdx][it.lookahead] = red
				continue
			}
			if prev == red || prev.kind == actNonAssocError {
				continue
			}

			if prev.kind == actShift {
				// Attempt operator precedence / associativity resolution!
				rPrec := prodPrec[it.prodIdx]
				tPrec := precMap[it.lookahead]
				if rPrec.level > 0 && tPrec.level > 0 {
					resolvedByPrec++
					switch {
					case rPrec.level > tPrec.level:
						actionTable[sIdx][it.lookahead] = red
						// Resolved conflict: prune multiAction to deterministic winner
						multiAction[sIdx][it.lookahead] = []lrAction{red}
					case tPrec.level > rPrec.level:
						// Keep Shift
						multiAction[sIdx][it.lookahead] = []lrAction{prev}
					default: // Equal precedence level -> check Associativity
						switch tPrec.assoc {
						case AssocLeft:
							actionTable[sIdx][it.lookahead] = red
							multiAction[sIdx][it.lookahead] = []lrAction{red}
						case AssocRight:
							// Keep Shift
							multiAction[sIdx][it.lookahead] = []lrAction{prev}
						case AssocNonAssoc:
							// Forbid chaining (syntax error on non-associative operator!)
							na := lrAction{kind: actNonAssocError}
							actionTable[sIdx][it.lookahead] = na
							multiAction[sIdx][it.lookahead] = nil
						}
					}
					continue
				}
				conflicts = append(conflicts, AutomatonConflict{
					Kind:        "shift/reduce",
					State:       sIdx,
					Lookahead:   it.lookahead,
					ShiftTarget: prev.target,
					ReduceRuleA: it.prodIdx,
					RuleAString: formatProd(prods[it.prodIdx]),
				})
				// Default Yacc convention keeps Shift in actionTable while recording conflict.
			} else if prev.kind == actReduce {
				conflicts = append(conflicts, AutomatonConflict{
					Kind:        "reduce/reduce",
					State:       sIdx,
					Lookahead:   it.lookahead,
					ReduceRuleA: prev.target,
					ReduceRuleB: it.prodIdx,
					RuleAString: formatProd(prods[prev.target]),
					RuleBString: formatProd(prods[it.prodIdx]),
				})
				if red.target < prev.target {
					actionTable[sIdx][it.lookahead] = red
				}
			}
		}
	}

	syncSet := map[string]bool{";": true, ")": true, "}": true}
	if len(spec.SyncTokens) > 0 {
		syncSet = make(map[string]bool, len(spec.SyncTokens))
		for _, tok := range spec.SyncTokens {
			syncSet[tok] = true
		}
	}

	return &CompiledParser{
		StartSymbol:          start,
		MergeStrategy:        strategy,
		LR1StateCount:        len(lr1States),
		MergedStateCount:     numStates,
		ResolvedByPrecedence: resolvedByPrec,
		UnresolvedConflicts:  conflicts,
		augStart:             augStart,
		prods:                prods,
		nonTerms:             nonTerms,
		terminals:            terminals,
		symOrder:             symOrder,
		nullable:             nullable,
		first:                first,
		states:               activeStates,
		actionTable:          actionTable,
		multiAction:          multiAction,
		gotoTable:            gotoTable,
		syncTokens:           syncSet,
	}, nil
}

// Parse executes the compiled deterministic LR(1)/LALR(1) parser on tokens and returns the root CSTNode.
func (p *CompiledParser) Parse(tokens []string) (*CSTNode, error) {
	input := append(append([]string(nil), tokens...), eofToken)
	stateStack := []int{0}
	var nodeStack []*CSTNode
	pos := 0

	for steps := 0; steps < len(input)*64+1024; steps++ {
		curState := stateStack[len(stateStack)-1]
		la := input[pos]
		act, ok := p.actionTable[curState][la]
		if !ok || act.kind == actError || act.kind == actNonAssocError {
			if act.kind == actNonAssocError {
				return nil, fmt.Errorf("lr1: non-associative operator %q cannot be chained at token %d", la, pos)
			}
			return nil, fmt.Errorf("lr1: syntax error at token %d (%q); expected one of %v",
				pos, la, p.expectedTerminals(curState))
		}
		switch act.kind {
		case actShift:
			leaf := &CSTNode{
				ID:              cstNodeSeq.Add(1),
				Symbol:          la,
				RuleIndex:       -1,
				TokenCount:      1,
				PreState:        curState,
				FollowLookahead: input[pos+1],
			}
			stateStack = append(stateStack, act.target)
			nodeStack = append(nodeStack, leaf)
			pos++
		case actReduce:
			prod := p.prods[act.target]
			rhsLen := len(prod.RHS)
			children := append([]*CSTNode(nil), nodeStack[len(nodeStack)-rhsLen:]...)
			span := 0
			for _, ch := range children {
				span += ch.TokenCount
			}
			nodeStack = nodeStack[:len(nodeStack)-rhsLen]
			stateStack = stateStack[:len(stateStack)-rhsLen]
			preState := stateStack[len(stateStack)-1]
			nextState, gok := p.gotoTable[preState][prod.LHS]
			if !gok {
				return nil, fmt.Errorf("lr1: missing GOTO(%d, %s)", preState, prod.LHS)
			}
			parent := &CSTNode{
				ID:              cstNodeSeq.Add(1),
				Symbol:          prod.LHS,
				RuleIndex:       act.target - 1,
				TokenCount:      span,
				PreState:        preState,
				FollowLookahead: la,
				Children:        children,
			}
			stateStack = append(stateStack, nextState)
			nodeStack = append(nodeStack, parent)
		case actAccept:
			if len(nodeStack) != 1 {
				return nil, fmt.Errorf("lr1: invalid stack depth %d on accept", len(nodeStack))
			}
			return nodeStack[0], nil
		}
	}
	return nil, fmt.Errorf("lr1: step limit exceeded")
}

func (p *CompiledParser) expectedTerminals(state int) []string {
	var out []string
	for tok, act := range p.actionTable[state] {
		if act.kind != actError && act.kind != actNonAssocError {
			out = append(out, tok)
		}
	}
	sort.Strings(out)
	return out
}

// ============================================================================
// 2. Menhir-Style Shift/Reduce & Reduce/Reduce Conflict Counterexample Synthesis
// ============================================================================

// ConflictCounterexample presents concrete ambiguous token stream(s) and dual parse trees
// explaining a Shift/Reduce or Reduce/Reduce conflict in an LR(1)/LALR(1) automaton.
type ConflictCounterexample struct {
	Conflict       AutomatonConflict `json:"conflict"`
	Unifying       bool              `json:"unifying"` // true when one single Tokens sequence yields both TreeA & TreeB
	Tokens         []string          `json:"tokens"`
	SecondaryTokens []string         `json:"secondary_tokens,omitempty"` // populated for non-unifying LALR-only conflicts
	TreeA          *CSTNode          `json:"tree_a,omitempty"`
	TreeB          *CSTNode          `json:"tree_b,omitempty"`
	BracketedTreeA string            `json:"bracketed_tree_a"`
	BracketedTreeB string            `json:"bracketed_tree_b"`
}

// SynthesizeConflictCounterexamples runs Pottier/Menhir-style BFS reachability and bounded GLR
// witness search over a compiled parser's automaton to synthesize concrete ambiguous token streams
// and both distinct parse trees for every unresolved Shift/Reduce and Reduce/Reduce conflict.
func SynthesizeConflictCounterexamples(p *CompiledParser) ([]ConflictCounterexample, error) {
	if p == nil {
		return nil, fmt.Errorf("lr1: nil CompiledParser")
	}
	if len(p.UnresolvedConflicts) == 0 {
		return nil, nil
	}

	// 1. Precompute minimal terminal strings for every grammar symbol (Dijkstra relaxation).
	minWord := make(map[string][]string)
	for _, t := range p.terminals {
		minWord[t] = []string{t}
	}
	progressed := true
	for progressed {
		progressed = false
		for idx := 1; idx < len(p.prods); idx++ {
			pr := p.prods[idx]
			var cand []string
			possible := true
			for _, s := range pr.RHS {
				w, ok := minWord[s]
				if !ok {
					possible = false
					break
				}
				cand = append(cand, w...)
			}
			if !possible {
				continue
			}
			cur, exists := minWord[pr.LHS]
			if !exists || len(cand) < len(cur) {
				minWord[pr.LHS] = cand
				progressed = true
			}
		}
	}

	// 2. Build automaton symbol adjacency for BFS viable-prefix enumeration from state 0.
	type symEdge struct {
		sym string
		to  int
	}
	adj := make([][]symEdge, p.MergedStateCount)
	for s := 0; s < p.MergedStateCount; s++ {
		for _, sym := range p.symOrder {
			if p.nonTerms[sym] {
				if to, ok := p.gotoTable[s][sym]; ok {
					adj[s] = append(adj[s], symEdge{sym: sym, to: to})
				}
			} else {
				if acts := p.multiAction[s][sym]; len(acts) > 0 {
					for _, a := range acts {
						if a.kind == actShift {
							adj[s] = append(adj[s], symEdge{sym: sym, to: a.target})
						}
					}
				}
			}
		}
	}

	// Collect shortest and near-shortest viable symbol prefixes reaching targetState from state 0.
	viablePrefixesTo := func(targetState int, maxPrefixes int) [][]string {
		type qNode struct {
			state int
			syms  []string
		}
		queue := []qNode{{state: 0, syms: nil}}
		visitsPerState := make([]int, p.MergedStateCount)
		var found [][]string

		for len(queue) > 0 && len(found) < maxPrefixes {
			cur := queue[0]
			queue = queue[1:]
			if cur.state == targetState {
				found = append(found, cur.syms)
				if len(found) >= maxPrefixes {
					break
				}
			}
			if len(cur.syms) >= 10 || visitsPerState[cur.state] >= 6 {
				continue
			}
			visitsPerState[cur.state]++
			for _, e := range adj[cur.state] {
				nextSyms := make([]string, len(cur.syms)+1)
				copy(nextSyms, cur.syms)
				nextSyms[len(cur.syms)] = e.sym
				queue = append(queue, qNode{state: e.to, syms: nextSyms})
			}
		}
		return found
	}

	// Candidate suffix snippets derived from minimal terminal words of all grammar symbols.
	var suffixPieces [][]string
	seenPiece := map[string]bool{"": true}
	for _, t := range p.terminals {
		if t != eofToken && !seenPiece[t] {
			seenPiece[t] = true
			suffixPieces = append(suffixPieces, []string{t})
		}
	}
	for _, sym := range p.symOrder {
		if w, ok := minWord[sym]; ok && len(w) > 0 {
			key := strings.Join(w, "\x00")
			if !seenPiece[key] {
				seenPiece[key] = true
				suffixPieces = append(suffixPieces, w)
			}
		}
	}
	sort.Slice(suffixPieces, func(i, j int) bool {
		if len(suffixPieces[i]) != len(suffixPieces[j]) {
			return len(suffixPieces[i]) < len(suffixPieces[j])
		}
		return strings.Join(suffixPieces[i], " ") < strings.Join(suffixPieces[j], " ")
	})

	// Build bounded suffix pool in BFS length order (0, 1, 2, 3 pieces).
	suffixes := [][]string{nil}
	for _, p1 := range suffixPieces {
		suffixes = append(suffixes, p1)
	}
	for _, p1 := range suffixPieces {
		for _, p2 := range suffixPieces {
			if len(p1)+len(p2) <= 5 {
				s := append(append([]string(nil), p1...), p2...)
				suffixes = append(suffixes, s)
			}
		}
	}
	for _, p1 := range suffixPieces {
		for _, p2 := range suffixPieces {
			for _, p3 := range suffixPieces {
				if len(p1)+len(p2)+len(p3) <= 5 {
					s := append(append([]string(nil), p1...), p2...)
					s = append(s, p3...)
					suffixes = append(suffixes, s)
				}
			}
		}
	}

	var results []ConflictCounterexample
	for _, conf := range p.UnresolvedConflicts {
		var actA, actB lrAction
		if conf.Kind == "shift/reduce" {
			actA = lrAction{kind: actShift, target: conf.ShiftTarget}
			actB = lrAction{kind: actReduce, target: conf.ReduceRuleA}
		} else {
			actA = lrAction{kind: actReduce, target: conf.ReduceRuleA}
			actB = lrAction{kind: actReduce, target: conf.ReduceRuleB}
		}

		prefixes := viablePrefixesTo(conf.State, 16)
		var expandedPrefixes [][]string
		seenPref := map[string]bool{}
		for _, symSeq := range prefixes {
			var toks []string
			ok := true
			for _, s := range symSeq {
				w, has := minWord[s]
				if !has {
					ok = false
					break
				}
				toks = append(toks, w...)
			}
			if !ok {
				continue
			}
			k := strings.Join(toks, "\x00")
			if !seenPref[k] {
				seenPref[k] = true
				expandedPrefixes = append(expandedPrefixes, toks)
			}
		}
		sort.Slice(expandedPrefixes, func(i, j int) bool {
			return len(expandedPrefixes[i]) < len(expandedPrefixes[j])
		})

		var foundUnifying *ConflictCounterexample
		var witnessA, witnessB *CSTNode
		var witnessToksA, witnessToksB []string

		for _, pref := range expandedPrefixes {
			for _, suf := range suffixes {
				var cand []string
				cand = append(cand, pref...)
				if conf.Lookahead != eofToken {
					cand = append(cand, conf.Lookahead)
				}
				cand = append(cand, suf...)

				tA := p.findTreeTakingConflictBranch(cand, conf.State, conf.Lookahead, actA)
				tB := p.findTreeTakingConflictBranch(cand, conf.State, conf.Lookahead, actB)

				if tA != nil && witnessA == nil {
					witnessA = tA
					witnessToksA = cand
				}
				if tB != nil && witnessB == nil {
					witnessB = tB
					witnessToksB = cand
				}
				if tA != nil && tB != nil && tA.Bracketed() != tB.Bracketed() {
					foundUnifying = &ConflictCounterexample{
						Conflict:       conf,
						Unifying:       true,
						Tokens:         cand,
						TreeA:          tA,
						TreeB:          tB,
						BracketedTreeA: tA.Bracketed(),
						BracketedTreeB: tB.Bracketed(),
					}
					break
				}
			}
			if foundUnifying != nil {
				break
			}
		}

		if foundUnifying != nil {
			results = append(results, *foundUnifying)
			continue
		}

		// Non-unifying conflict (e.g., unambiguous LR(1) grammar with DeRemer LALR core-merge R/R conflict):
		ce := ConflictCounterexample{
			Conflict:        conf,
			Unifying:        false,
			Tokens:          witnessToksA,
			SecondaryTokens: witnessToksB,
			TreeA:           witnessA,
			TreeB:           witnessB,
		}
		if witnessA != nil {
			ce.BracketedTreeA = witnessA.Bracketed()
		}
		if witnessB != nil {
			ce.BracketedTreeB = witnessB.Bracketed()
		}
		results = append(results, ce)
	}

	return results, nil
}

// findTreeTakingConflictBranch runs a bounded non-deterministic shift-reduce search on tokens,
// requiring at least one visit to (confState, confLA) that specifically takes forcedAction,
// and returning an accepting CSTNode if one exists.
func (p *CompiledParser) findTreeTakingConflictBranch(
	tokens []string,
	confState int,
	confLA string,
	forcedAction lrAction,
) *CSTNode {
	input := append(append([]string(nil), tokens...), eofToken)

	type parseConfig struct {
		states     []int
		nodes      []*CSTNode
		pos        int
		tookBranch bool
		steps      int
	}

	queue := []parseConfig{{
		states: []int{0},
		nodes:  nil,
		pos:    0,
	}}

	const maxExplored = 1500
	explored := 0

	for len(queue) > 0 && explored < maxExplored {
		cfg := queue[0]
		queue = queue[1:]
		explored++

		if cfg.steps > len(input)*16+32 {
			continue
		}
		curState := cfg.states[len(cfg.states)-1]
		la := input[cfg.pos]
		actions := p.multiAction[curState][la]
		if len(actions) == 0 {
			continue
		}

		for _, act := range actions {
			nextTook := cfg.tookBranch
			if curState == confState && la == confLA && !cfg.tookBranch {
				if act != forcedAction {
					continue
				}
				nextTook = true
			}

			switch act.kind {
			case actAccept:
				if nextTook && len(cfg.nodes) == 1 {
					return cfg.nodes[0]
				}
			case actShift:
				if cfg.pos+1 >= len(input) {
					continue
				}
				leaf := &CSTNode{
					ID:              cstNodeSeq.Add(1),
					Symbol:          la,
					RuleIndex:       -1,
					TokenCount:      1,
					PreState:        curState,
					FollowLookahead: input[cfg.pos+1],
				}
				ns := append(append([]int(nil), cfg.states...), act.target)
				nn := append(append([]*CSTNode(nil), cfg.nodes...), leaf)
				queue = append(queue, parseConfig{
					states:     ns,
					nodes:      nn,
					pos:        cfg.pos + 1,
					tookBranch: nextTook,
					steps:      cfg.steps + 1,
				})
			case actReduce:
				prod := p.prods[act.target]
				rhsLen := len(prod.RHS)
				if len(cfg.nodes) < rhsLen || len(cfg.states) <= rhsLen {
					continue
				}
				children := append([]*CSTNode(nil), cfg.nodes[len(cfg.nodes)-rhsLen:]...)
				span := 0
				for _, ch := range children {
					span += ch.TokenCount
				}
				remStates := cfg.states[:len(cfg.states)-rhsLen]
				preState := remStates[len(remStates)-1]
				nextState, gok := p.gotoTable[preState][prod.LHS]
				if !gok {
					continue
				}
				parent := &CSTNode{
					ID:              cstNodeSeq.Add(1),
					Symbol:          prod.LHS,
					RuleIndex:       act.target - 1,
					TokenCount:      span,
					PreState:        preState,
					FollowLookahead: la,
					Children:        children,
				}
				ns := append(append([]int(nil), remStates...), nextState)
				nn := append(append([]*CSTNode(nil), cfg.nodes[:len(cfg.nodes)-rhsLen]...), parent)
				queue = append(queue, parseConfig{
					states:     ns,
					nodes:      nn,
					pos:        cfg.pos,
					tookBranch: nextTook,
					steps:      cfg.steps + 1,
				})
			}
		}
	}
	return nil
}

// ============================================================================
// 3. Panic-Mode / Synchronizing-Token Recovery & Wagner-Graham Incremental Reuse
// ============================================================================

// SyntaxDiagnostic reports a syntax error encountered and recovered from during ParseWithRecovery.
type SyntaxDiagnostic struct {
	TokenIndex      int      `json:"token_index"`
	UnexpectedToken string   `json:"unexpected_token"`
	ExpectedTokens  []string `json:"expected_tokens"`
	SkippedTokens   []string `json:"skipped_tokens"`
	SyncToken       string   `json:"sync_token"`
}

// RecoveryParseResult captures the recovered CSTNode and all syntax diagnostics collected.
type RecoveryParseResult struct {
	Accepted    bool               `json:"accepted"`
	Tree        *CSTNode           `json:"tree,omitempty"`
	Diagnostics []SyntaxDiagnostic `json:"diagnostics,omitempty"`
}

// ParseWithRecovery parses tokens using panic-mode synchronizing-token recovery so syntax errors
// inside malformed statements/phrases are isolated into ERROR CST nodes while subsequent valid input parses cleanly.
func (p *CompiledParser) ParseWithRecovery(tokens []string, overrideSyncTokens ...string) RecoveryParseResult {
	syncSet := p.syncTokens
	if len(overrideSyncTokens) > 0 {
		syncSet = make(map[string]bool, len(overrideSyncTokens))
		for _, tok := range overrideSyncTokens {
			syncSet[tok] = true
		}
	}

	input := append(append([]string(nil), tokens...), eofToken)
	stateStack := []int{0}
	var nodeStack []*CSTNode
	var diags []SyntaxDiagnostic
	pos := 0

	for steps := 0; steps < len(input)*64+1024; steps++ {
		curState := stateStack[len(stateStack)-1]
		la := input[pos]
		act, ok := p.actionTable[curState][la]

		if ok && act.kind != actError && act.kind != actNonAssocError {
			switch act.kind {
			case actShift:
				stateStack = append(stateStack, act.target)
				nodeStack = append(nodeStack, &CSTNode{
					ID:              cstNodeSeq.Add(1),
					Symbol:          la,
					RuleIndex:       -1,
					TokenCount:      1,
					PreState:        curState,
					FollowLookahead: input[pos+1],
				})
				pos++
			case actReduce:
				prod := p.prods[act.target]
				rhsLen := len(prod.RHS)
				children := append([]*CSTNode(nil), nodeStack[len(nodeStack)-rhsLen:]...)
				span := 0
				for _, ch := range children {
					span += ch.TokenCount
				}
				nodeStack = nodeStack[:len(nodeStack)-rhsLen]
				stateStack = stateStack[:len(stateStack)-rhsLen]
				preState := stateStack[len(stateStack)-1]
				nextState, gok := p.gotoTable[preState][prod.LHS]
				if !gok {
					return RecoveryParseResult{Diagnostics: diags}
				}
				stateStack = append(stateStack, nextState)
				nodeStack = append(nodeStack, &CSTNode{
					ID:              cstNodeSeq.Add(1),
					Symbol:          prod.LHS,
					RuleIndex:       act.target - 1,
					TokenCount:      span,
					PreState:        preState,
					FollowLookahead: la,
					Children:        children,
				})
			case actAccept:
				var root *CSTNode
				if len(nodeStack) > 0 {
					root = nodeStack[len(nodeStack)-1]
				}
				return RecoveryParseResult{
					Accepted:    true,
					Tree:        root,
					Diagnostics: diags,
				}
			}
			continue
		}

		// Panic-mode synchronizing-token recovery!
		errPos := pos
		expected := p.expectedTerminals(curState)
		var skipped []string

		// Advance input up to (and including, if delimiter like ';') a synchronizing token or EOF.
		syncFound := eofToken
		for pos < len(input)-1 {
			tok := input[pos]
			skipped = append(skipped, tok)
			pos++
			if syncSet[tok] {
				syncFound = tok
				break
			}
		}
		resumeLA := input[pos]

		diags = append(diags, SyntaxDiagnostic{
			TokenIndex:      errPos,
			UnexpectedToken: la,
			ExpectedTokens:  expected,
			SkippedTokens:   skipped,
			SyncToken:       syncFound,
		})

		// Pop stack down to the topmost state s with a nonterminal NT whose GOTO[s][NT] accepts resumeLA!
		recovered := false
		for depth := len(stateStack) - 1; depth >= 0; depth-- {
			s := stateStack[depth]
			// Pick deterministic nonterminal recovery target (prefer non-start phrase like Stmt before StartSymbol)
			var cands []string
			for nt := range p.gotoTable[s] {
				if nt != p.augStart {
					cands = append(cands, nt)
				}
			}
			sort.Slice(cands, func(i, j int) bool {
				if (cands[i] == p.StartSymbol) != (cands[j] == p.StartSymbol) {
					return cands[j] == p.StartSymbol
				}
				return cands[i] < cands[j]
			})
			for _, nt := range cands {
				gotoSt := p.gotoTable[s][nt]
				if rAct, rok := p.actionTable[gotoSt][resumeLA]; rok && rAct.kind != actError && rAct.kind != actNonAssocError {
					stateStack = stateStack[:depth+1]
					nodeStack = nodeStack[:depth]
					errNode := &CSTNode{
						ID:              cstNodeSeq.Add(1),
						Symbol:          nt,
						RuleIndex:       -2, // error recovery node
						TokenCount:      len(skipped),
						PreState:        s,
						FollowLookahead: resumeLA,
						Children: []*CSTNode{{
							ID:        cstNodeSeq.Add(1),
							Symbol:    "ERROR",
							RuleIndex: -2,
						}},
					}
					stateStack = append(stateStack, gotoSt)
					nodeStack = append(nodeStack, errNode)
					recovered = true
					break
				}
			}
			if recovered {
				break
			}
		}

		if !recovered {
			return RecoveryParseResult{
				Accepted:    false,
				Diagnostics: diags,
			}
		}
	}

	return RecoveryParseResult{Diagnostics: diags}
}

// TokenEdit describes replacing oldTokens[StartIndex:OldEndIndex] with newTokens[StartIndex:NewEndIndex].
type TokenEdit struct {
	StartIndex  int `json:"start_index"`
	OldEndIndex int `json:"old_end_index"`
	NewEndIndex int `json:"new_end_index"`
}

// DiffTokenEdit computes the minimal contiguous TokenEdit transforming oldTokens into newTokens.
func DiffTokenEdit(oldTokens, newTokens []string) TokenEdit {
	prefix := 0
	for prefix < len(oldTokens) && prefix < len(newTokens) && oldTokens[prefix] == newTokens[prefix] {
		prefix++
	}
	oldEnd := len(oldTokens)
	newEnd := len(newTokens)
	for oldEnd > prefix && newEnd > prefix && oldTokens[oldEnd-1] == newTokens[newEnd-1] {
		oldEnd--
		newEnd--
	}
	return TokenEdit{
		StartIndex:  prefix,
		OldEndIndex: oldEnd,
		NewEndIndex: newEnd,
	}
}

// IncrementalParseResult reports the updated CSTNode and Wagner-Graham subtree reuse telemetry.
type IncrementalParseResult struct {
	Tree           *CSTNode `json:"tree"`
	ReusedSubtrees int      `json:"reused_subtrees"`
	ReusedTokens   int      `json:"reused_tokens"`
	ReparsedTokens int      `json:"reparsed_tokens"`
}

// ParseIncremental implements Wagner & Graham (TOPLAS 1998) incremental LR subtree reuse:
// it unpacks ancestors overlapping edit, indexes all undamaged subtrees at their shifted new token
// offsets, and grafts sound subtrees in O(1) via GOTO transitions without reparsing their interior tokens.
func ParseIncremental(
	p *CompiledParser,
	prevTree *CSTNode,
	edit TokenEdit,
	newTokens []string,
) (IncrementalParseResult, error) {
	if p == nil {
		return IncrementalParseResult{}, fmt.Errorf("lr1: nil CompiledParser")
	}
	if prevTree == nil {
		tree, err := p.Parse(newTokens)
		if err != nil {
			return IncrementalParseResult{}, err
		}
		return IncrementalParseResult{
			Tree:           tree,
			ReparsedTokens: len(newTokens),
		}, nil
	}

	delta := edit.NewEndIndex - edit.OldEndIndex
	// Map newStartPos -> candidate undamaged nonterminal CSTNodes sorted by descending TokenCount (greedy maximal reuse).
	reusableAt := make(map[int][]*CSTNode)

	var indexCleanSubtrees func(nd *CSTNode, oldStart int)
	indexCleanSubtrees = func(nd *CSTNode, oldStart int) {
		if nd == nil || nd.TokenCount <= 0 {
			return
		}
		oldEnd := oldStart + nd.TokenCount

		// Check if nd is strictly disjoint from the edited interval (including zero-width insertions strictly inside nd,
		// or boundary lookahead perturbation at oldEnd == edit.StartIndex when FollowLookahead changed).
		strictlyBefore := oldEnd <= edit.StartIndex && !(edit.StartIndex == edit.OldEndIndex && oldEnd > edit.StartIndex)
		strictlyAfter := oldStart >= edit.OldEndIndex && !(edit.StartIndex == edit.OldEndIndex && oldStart == edit.StartIndex && oldStart == 0 && edit.NewEndIndex > 0 && nd.Symbol == p.StartSymbol)

		if nd.RuleIndex >= 0 && nd.Symbol != p.StartSymbol {
			if strictlyBefore {
				reusableAt[oldStart] = append(reusableAt[oldStart], nd)
			} else if oldStart >= edit.OldEndIndex {
				newStart := oldStart + delta
				if newStart >= edit.NewEndIndex {
					reusableAt[newStart] = append(reusableAt[newStart], nd)
				}
			}
		} else if nd.RuleIndex >= 0 && nd.Symbol == p.StartSymbol && strictlyBefore {
			// Also allow reusing left-recursive StartSymbol prefixes (e.g. Prog -> Prog Stmt) strictly before the edit!
			reusableAt[oldStart] = append(reusableAt[oldStart], nd)
		}
		_ = strictlyAfter

		// Always index children as well so Wagner-Graham breakdown has finer-grained subtrees ready
		// if a larger subtree's right-boundary FollowLookahead changed!
		cur := oldStart
		for _, ch := range nd.Children {
			indexCleanSubtrees(ch, cur)
			cur += ch.TokenCount
		}
	}
	indexCleanSubtrees(prevTree, 0)

	for k := range reusableAt {
		cands := reusableAt[k]
		sort.SliceStable(cands, func(i, j int) bool {
			return cands[i].TokenCount > cands[j].TokenCount
		})
		reusableAt[k] = cands
	}

	input := append(append([]string(nil), newTokens...), eofToken)
	stateStack := []int{0}
	var nodeStack []*CSTNode
	pos := 0
	reusedSubtrees := 0
	reusedTokens := 0
	reparsedTokens := 0

	for steps := 0; steps < len(input)*64+1024; steps++ {
		curState := stateStack[len(stateStack)-1]

		// Attempt Wagner-Graham O(1) subtree reuse at current (curState, pos)!
		if cands := reusableAt[pos]; len(cands) > 0 {
			grafted := false
			for i, cand := range cands {
				if pos+cand.TokenCount >= len(input) {
					continue
				}
				nextState, gok := p.gotoTable[curState][cand.Symbol]
				if !gok || cand.PreState != curState {
					continue
				}
				newAfter := input[pos+cand.TokenCount]
				if newAfter != cand.FollowLookahead {
					continue
				}
				// Sound O(1) graft! Remove cand so we can't re-graft a 0-progress self-loop, push nextState & cand!
				reusableAt[pos] = append(cands[:i], cands[i+1:]...)
				stateStack = append(stateStack, nextState)
				nodeStack = append(nodeStack, cand)
				pos += cand.TokenCount
				reusedSubtrees++
				reusedTokens += cand.TokenCount
				grafted = true
				break
			}
			if grafted {
				continue
			}
		}

		la := input[pos]
		act, ok := p.actionTable[curState][la]
		if !ok || act.kind == actError || act.kind == actNonAssocError {
			return IncrementalParseResult{}, fmt.Errorf("lr1: incremental parse syntax error at token %d (%q)", pos, la)
		}

		switch act.kind {
		case actShift:
			leaf := &CSTNode{
				ID:              cstNodeSeq.Add(1),
				Symbol:          la,
				RuleIndex:       -1,
				TokenCount:      1,
				PreState:        curState,
				FollowLookahead: input[pos+1],
			}
			stateStack = append(stateStack, act.target)
			nodeStack = append(nodeStack, leaf)
			pos++
			reparsedTokens++
		case actReduce:
			prod := p.prods[act.target]
			rhsLen := len(prod.RHS)
			children := append([]*CSTNode(nil), nodeStack[len(nodeStack)-rhsLen:]...)
			span := 0
			for _, ch := range children {
				span += ch.TokenCount
			}
			nodeStack = nodeStack[:len(nodeStack)-rhsLen]
			stateStack = stateStack[:len(stateStack)-rhsLen]
			preState := stateStack[len(stateStack)-1]
			nextState, gok := p.gotoTable[preState][prod.LHS]
			if !gok {
				return IncrementalParseResult{}, fmt.Errorf("lr1: missing GOTO(%d, %s)", preState, prod.LHS)
			}
			parent := &CSTNode{
				ID:              cstNodeSeq.Add(1),
				Symbol:          prod.LHS,
				RuleIndex:       act.target - 1,
				TokenCount:      span,
				PreState:        preState,
				FollowLookahead: la,
				Children:        children,
			}
			stateStack = append(stateStack, nextState)
			nodeStack = append(nodeStack, parent)
		case actAccept:
			if len(nodeStack) != 1 {
				return IncrementalParseResult{}, fmt.Errorf("lr1: invalid stack depth on incremental accept")
			}
			return IncrementalParseResult{
				Tree:           nodeStack[0],
				ReusedSubtrees: reusedSubtrees,
				ReusedTokens:   reusedTokens,
				ReparsedTokens: reparsedTokens,
			}, nil
		}
	}
	return IncrementalParseResult{}, fmt.Errorf("lr1: step limit exceeded in incremental parse")
}
