package cyk

import (
	"fmt"
	"math"
	"strings"
)

// Rule represents a weighted/probabilistic context-free production LHS -> RHS with Probability > 0.
type Rule struct {
	LHS         string   `json:"lhs"`
	RHS         []string `json:"rhs"`
	Probability float64  `json:"probability"`
}

// BinaryCNFRule represents a normalized Chomsky Normal Form binary production A -> B C.
type BinaryCNFRule struct {
	LHS         string  `json:"lhs"`
	LeftRHS     string  `json:"left_rhs"`
	RightRHS    string  `json:"right_rhs"`
	Probability float64 `json:"probability"`
}

// UnaryCNFRule represents a normalized Chomsky Normal Form lexical production A -> terminal.
type UnaryCNFRule struct {
	LHS         string  `json:"lhs"`
	Terminal    string  `json:"terminal"`
	Probability float64 `json:"probability"`
}

// ParseRequest specifies a Probabilistic Context-Free Grammar and an input token sequence.
type ParseRequest struct {
	StartSymbol string   `json:"start_symbol"`
	Rules       []Rule   `json:"rules"`
	Tokens      []string `json:"tokens"`
}

// ParseResult reports recognition status, CNF grammar statistics, Viterbi MAP parse tree and probability,
// Inside-Outside total sentence probability Z(w), parse tree count, and probability identity verifications.
type ParseResult struct {
	StartSymbol                     string          `json:"start_symbol"`
	Tokens                          []string        `json:"tokens"`
	Recognized                      bool            `json:"recognized"`
	ParseTreeCount                  int             `json:"parse_tree_count"`
	CNFBinaryRules                  []BinaryCNFRule `json:"cnf_binary_rules"`
	CNFUnaryRules                   []UnaryCNFRule  `json:"cnf_unary_rules"`
	ViterbiTreeBracketed            string          `json:"viterbi_tree_bracketed"`
	ViterbiProbability              float64         `json:"viterbi_probability"`
	ViterbiLogProbability           float64         `json:"viterbi_log_probability"`
	InsideSentenceProbability       float64         `json:"inside_sentence_probability"`
	EnumeratedTreesProbabilitySum   float64         `json:"enumerated_trees_probability_sum"`
	AllBracketedTrees               []string        `json:"all_bracketed_trees"`
	ViterbiLeqInsideVerified        bool            `json:"viterbi_leq_inside_verified"`
	InsideMatchesTreeSumVerified    bool            `json:"inside_matches_tree_sum_verified"`
	OutsideSpanInvariantVerified    bool            `json:"outside_span_invariant_verified"`
}

// ParsePCFG converts the input PCFG to Chomsky Normal Form (CNF) and executes both
// Viterbi Max-Product CYK and Inside-Outside Sum-Product dynamic programming.
func ParsePCFG(req ParseRequest) (ParseResult, error) {
	start := strings.TrimSpace(req.StartSymbol)
	if start == "" {
		return ParseResult{}, fmt.Errorf("cyk: start_symbol is required")
	}
	if len(req.Rules) == 0 || len(req.Tokens) == 0 {
		return ParseResult{}, fmt.Errorf("cyk: non-empty rules and tokens are required")
	}

	nonTerms := map[string]bool{start: true}
	for _, r := range req.Rules {
		lhs := strings.TrimSpace(r.LHS)
		if lhs == "" || len(r.RHS) == 0 || r.Probability <= 0 {
			return ParseResult{}, fmt.Errorf("cyk: invalid rule %+v", r)
		}
		nonTerms[lhs] = true
	}

	// Step 1: Convert rules into CNF (handle terminals in multi-symbol RHS, binarize RHS of length > 2,
	// and close unit productions A -> B)
	var binRules []BinaryCNFRule
	var unRules []UnaryCNFRule
	type unitEdge struct {
		from string
		to   string
		prob float64
	}
	var unitRules []unitEdge

	termProxy := map[string]string{}
	synCounter := 0

	for _, r := range req.Rules {
		lhs := strings.TrimSpace(r.LHS)
		rhs := make([]string, len(r.RHS))
		for i, s := range r.RHS {
			rhs[i] = strings.TrimSpace(s)
		}
		if len(rhs) == 1 {
			sym := rhs[0]
			if nonTerms[sym] {
				unitRules = append(unitRules, unitEdge{from: lhs, to: sym, prob: r.Probability})
			} else {
				unRules = append(unRules, UnaryCNFRule{LHS: lhs, Terminal: sym, Probability: r.Probability})
			}
			continue
		}
		// Replace any terminal appearing in a multi-symbol RHS with a dedicated preterminal proxy
		normRHS := make([]string, len(rhs))
		for i, sym := range rhs {
			if nonTerms[sym] {
				normRHS[i] = sym
			} else {
				proxy, ok := termProxy[sym]
				if !ok {
					proxy = fmt.Sprintf("__TERM_%s__", sym)
					termProxy[sym] = proxy
					nonTerms[proxy] = true
					unRules = append(unRules, UnaryCNFRule{LHS: proxy, Terminal: sym, Probability: 1.0})
				}
				normRHS[i] = proxy
			}
		}
		// Binarize normRHS if length > 2
		curLHS := lhs
		curProb := r.Probability
		for pos := 0; pos < len(normRHS)-2; pos++ {
			synCounter++
			nextNT := fmt.Sprintf("__BIN_%d__", synCounter)
			nonTerms[nextNT] = true
			binRules = append(binRules, BinaryCNFRule{
				LHS:         curLHS,
				LeftRHS:     normRHS[pos],
				RightRHS:    nextNT,
				Probability: curProb,
			})
			curLHS = nextNT
			curProb = 1.0
		}
		binRules = append(binRules, BinaryCNFRule{
			LHS:         curLHS,
			LeftRHS:     normRHS[len(normRHS)-2],
			RightRHS:    normRHS[len(normRHS)-1],
			Probability: curProb,
		})
	}

	// Unit closure: if A ->* B with probability p, inherit B's binary and unary rules
	if len(unitRules) > 0 {
		ntList := make([]string, 0, len(nonTerms))
		ntIdx := map[string]int{}
		for nt := range nonTerms {
			ntIdx[nt] = len(ntList)
			ntList = append(ntList, nt)
		}
		m := len(ntList)
		U := make([][]float64, m)
		for i := 0; i < m; i++ {
			U[i] = make([]float64, m)
		}
		for _, ue := range unitRules {
			U[ntIdx[ue.from]][ntIdx[ue.to]] += ue.prob
		}
		// Floyd-Warshall transitive closure for acyclic/damped unit chains
		for k := 0; k < m; k++ {
			for i := 0; i < m; i++ {
				for j := 0; j < m; j++ {
					U[i][j] += U[i][k] * U[k][j]
				}
			}
		}
		origBin := append([]BinaryCNFRule(nil), binRules...)
		origUn := append([]UnaryCNFRule(nil), unRules...)
		for i := 0; i < m; i++ {
			for j := 0; j < m; j++ {
				if U[i][j] <= 0 {
					continue
				}
				src := ntList[i]
				dst := ntList[j]
				for _, br := range origBin {
					if br.LHS == dst {
						binRules = append(binRules, BinaryCNFRule{
							LHS:         src,
							LeftRHS:     br.LeftRHS,
							RightRHS:    br.RightRHS,
							Probability: U[i][j] * br.Probability,
						})
					}
				}
				for _, ur := range origUn {
					if ur.LHS == dst {
						unRules = append(unRules, UnaryCNFRule{
							LHS:         src,
							Terminal:    ur.Terminal,
							Probability: U[i][j] * ur.Probability,
						})
					}
				}
			}
		}
	}

	// Index non-terminals
	ntList := make([]string, 0, len(nonTerms))
	ntIdx := map[string]int{}
	for nt := range nonTerms {
		ntIdx[nt] = len(ntList)
		ntList = append(ntList, nt)
	}
	numNT := len(ntList)
	startID := ntIdx[start]
	n := len(req.Tokens)

	// CYK tables:
	// inside[i][j][A]: sum of probabilities of all derivations A =>* tokens[i:j]
	// viterbi[i][j][A]: max probability of a derivation A =>* tokens[i:j]
	// treeCount[i][j][A]: number of distinct CNF parse trees for A =>* tokens[i:j]
	type backPtr struct {
		split int
		b     int
		c     int
		term  string
	}
	inside := make([][][]float64, n)
	outside := make([][][]float64, n)
	viterbi := make([][][]float64, n)
	treeCount := make([][][]int, n)
	back := make([][][]backPtr, n)
	for i := 0; i < n; i++ {
		inside[i] = make([][]float64, n+1)
		outside[i] = make([][]float64, n+1)
		viterbi[i] = make([][]float64, n+1)
		treeCount[i] = make([][]int, n+1)
		back[i] = make([][]backPtr, n+1)
		for j := 0; j <= n; j++ {
			inside[i][j] = make([]float64, numNT)
			outside[i][j] = make([]float64, numNT)
			viterbi[i][j] = make([]float64, numNT)
			treeCount[i][j] = make([]int, numNT)
			back[i][j] = make([]backPtr, numNT)
		}
	}

	// Base case: span length 1
	for i := 0; i < n; i++ {
		tok := req.Tokens[i]
		for _, ur := range unRules {
			if ur.Terminal == tok {
				a := ntIdx[ur.LHS]
				inside[i][i+1][a] += ur.Probability
				treeCount[i][i+1][a]++
				if ur.Probability > viterbi[i][i+1][a] {
					viterbi[i][i+1][a] = ur.Probability
					back[i][i+1][a] = backPtr{split: -1, term: tok}
				}
			}
		}
	}

	// Bottom-up CYK over span lengths 2..n
	for span := 2; span <= n; span++ {
		for i := 0; i <= n-span; i++ {
			j := i + span
			for k := i + 1; k < j; k++ {
				for _, br := range binRules {
					a := ntIdx[br.LHS]
					b := ntIdx[br.LeftRHS]
					c := ntIdx[br.RightRHS]
					if treeCount[i][k][b] == 0 || treeCount[k][j][c] == 0 {
						continue
					}
					treeCount[i][j][a] += treeCount[i][k][b] * treeCount[k][j][c]
					inside[i][j][a] += br.Probability * inside[i][k][b] * inside[k][j][c]
					candVit := br.Probability * viterbi[i][k][b] * viterbi[k][j][c]
					if candVit > viterbi[i][j][a] {
						viterbi[i][j][a] = candVit
						back[i][j][a] = backPtr{split: k, b: b, c: c}
					}
				}
			}
		}
	}

	recognized := treeCount[0][n][startID] > 0
	insideTotal := inside[0][n][startID]
	vitProb := viterbi[0][n][startID]
	vitLogProb := math.Inf(-1)
	if vitProb > 0 {
		vitLogProb = math.Log(vitProb)
	}

	// Top-down Outside algorithm: outside[0][n][startID] = 1.0
	outside[0][n][startID] = 1.0
	for span := n; span >= 2; span-- {
		for i := 0; i <= n-span; i++ {
			j := i + span
			for k := i + 1; k < j; k++ {
				for _, br := range binRules {
					a := ntIdx[br.LHS]
					b := ntIdx[br.LeftRHS]
					c := ntIdx[br.RightRHS]
					if outside[i][j][a] == 0 {
						continue
					}
					outside[i][k][b] += outside[i][j][a] * br.Probability * inside[k][j][c]
					outside[k][j][c] += outside[i][j][a] * br.Probability * inside[i][k][b]
				}
			}
		}
	}

	// Verify Outside span invariant: for every token position i in 0..n-1,
	// sum_A inside[i][i+1][A] * outside[i][i+1][A] == inside[0][n][startID] == Z(w)
	outsideInvariantOK := true
	if recognized {
		for i := 0; i < n; i++ {
			var leafMass float64
			for a := 0; a < numNT; a++ {
				leafMass += inside[i][i+1][a] * outside[i][i+1][a]
			}
			if math.Abs(leafMass-insideTotal) > 1e-11 {
				outsideInvariantOK = false
			}
		}
	}

	// Reconstruct Viterbi MAP tree and enumerate all distinct derivation trees with their probabilities
	var buildVit func(i, j, a int) string
	buildVit = func(i, j, a int) string {
		bp := back[i][j][a]
		sym := ntList[a]
		if bp.split == -1 {
			if strings.HasPrefix(sym, "__TERM_") {
				return bp.term
			}
			return fmt.Sprintf("(%s %s)", sym, bp.term)
		}
		leftStr := buildVit(i, bp.split, bp.b)
		rightStr := buildVit(bp.split, j, bp.c)
		if strings.HasPrefix(sym, "__BIN_") {
			return leftStr + " " + rightStr
		}
		return fmt.Sprintf("(%s %s %s)", sym, leftStr, rightStr)
	}

	var vitTreeStr string
	var allTrees []string
	var enumProbSum float64
	if recognized {
		vitTreeStr = buildVit(0, n, startID)
		type treeWithProb struct {
			s string
			p float64
		}
		var enumSpan func(i, j, a int) []treeWithProb
		enumSpan = func(i, j, a int) []treeWithProb {
			sym := ntList[a]
			if j == i+1 {
				tok := req.Tokens[i]
				var out []treeWithProb
				for _, ur := range unRules {
					if ntIdx[ur.LHS] == a && ur.Terminal == tok {
						s := fmt.Sprintf("(%s %s)", sym, tok)
						if strings.HasPrefix(sym, "__TERM_") {
							s = tok
						}
						out = append(out, treeWithProb{s: s, p: ur.Probability})
					}
				}
				return out
			}
			var out []treeWithProb
			for k := i + 1; k < j; k++ {
				for _, br := range binRules {
					if ntIdx[br.LHS] != a {
						continue
					}
					b := ntIdx[br.LeftRHS]
					c := ntIdx[br.RightRHS]
					if treeCount[i][k][b] == 0 || treeCount[k][j][c] == 0 {
						continue
					}
					lefts := enumSpan(i, k, b)
					rights := enumSpan(k, j, c)
					for _, l := range lefts {
						for _, r := range rights {
							s := fmt.Sprintf("(%s %s %s)", sym, l.s, r.s)
							if strings.HasPrefix(sym, "__BIN_") {
								s = l.s + " " + r.s
							}
							out = append(out, treeWithProb{s: s, p: br.Probability * l.p * r.p})
						}
					}
				}
			}
			return out
		}
		enumerated := enumSpan(0, n, startID)
		for _, tp := range enumerated {
			allTrees = append(allTrees, tp.s)
			enumProbSum += tp.p
		}
	}

	return ParseResult{
		StartSymbol:                   start,
		Tokens:                        req.Tokens,
		Recognized:                    recognized,
		ParseTreeCount:                treeCount[0][n][startID],
		CNFBinaryRules:                binRules,
		CNFUnaryRules:                 unRules,
		ViterbiTreeBracketed:          vitTreeStr,
		ViterbiProbability:            vitProb,
		ViterbiLogProbability:         vitLogProb,
		InsideSentenceProbability:     insideTotal,
		EnumeratedTreesProbabilitySum: enumProbSum,
		AllBracketedTrees:             allTrees,
		ViterbiLeqInsideVerified:      !recognized || (vitProb > 0 && vitProb <= insideTotal+1e-12),
		InsideMatchesTreeSumVerified:  !recognized || math.Abs(insideTotal-enumProbSum) <= 1e-12,
		OutsideSpanInvariantVerified:  outsideInvariantOK,
	}, nil
}
