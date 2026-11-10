package html

import (
	"fmt"
	"math"
	"strings"
)

// CYKTemplateRule represents a probabilistic context-free production rule for template/DOM fragment parsing.
type CYKTemplateRule struct {
	LHS         string   `json:"lhs"`
	RHS         []string `json:"rhs"`
	Probability float64  `json:"probability"`
}

// CYKTemplateParseReport summarizes CNF conversion, Viterbi MAP parse tree, and Inside-Outside marginal verification
// on a weighted HTML/template grammar.
type CYKTemplateParseReport struct {
	StartSymbol                  string   `json:"start_symbol"`
	Tokens                       []string `json:"tokens"`
	Recognized                   bool     `json:"recognized"`
	ParseTreeCount               int      `json:"parse_tree_count"`
	CNFBinaryRuleCount           int      `json:"cnf_binary_rule_count"`
	CNFUnaryRuleCount            int      `json:"cnf_unary_rule_count"`
	ViterbiTreeBracketed         string   `json:"viterbi_tree_bracketed"`
	ViterbiProbability           float64  `json:"viterbi_probability"`
	InsideSentenceProbability    float64  `json:"inside_sentence_probability"`
	ViterbiLeqInsideVerified     bool     `json:"viterbi_leq_inside_verified"`
	InsideMatchesTreeSumVerified bool     `json:"inside_matches_tree_sum_verified"`
	OutsideSpanInvariantVerified bool     `json:"outside_span_invariant_verified"`
}

// ParseWeightedTemplateGrammarCYK converts a weighted template grammar into Chomsky Normal Form (CNF)
// and computes Viterbi MAP parse trees and Inside-Outside sentence probabilities via O(N^3 |R|) dynamic programming.
func ParseWeightedTemplateGrammarCYK(startSymbol string, rules []CYKTemplateRule, tokens []string) (CYKTemplateParseReport, error) {
	start := strings.TrimSpace(startSymbol)
	if start == "" || len(rules) == 0 || len(tokens) == 0 {
		return CYKTemplateParseReport{}, fmt.Errorf("html: non-empty startSymbol, rules, and tokens required")
	}

	nonTerms := map[string]bool{start: true}
	for _, r := range rules {
		lhs := strings.TrimSpace(r.LHS)
		if lhs == "" || len(r.RHS) == 0 || r.Probability <= 0 {
			return CYKTemplateParseReport{}, fmt.Errorf("html: invalid CYK rule %+v", r)
		}
		nonTerms[lhs] = true
	}

	type binRule struct {
		lhs, left, right string
		prob             float64
	}
	type unRule struct {
		lhs, term string
		prob      float64
	}
	type unitEdge struct {
		from, to string
		prob     float64
	}

	var binRules []binRule
	var unRules []unRule
	var unitRules []unitEdge
	termProxy := map[string]string{}
	synCounter := 0

	getTermNonTerm := func(tok string) string {
		if nt, ok := termProxy[tok]; ok {
			return nt
		}
		synCounter++
		nt := fmt.Sprintf("__TERM_%d_%s", synCounter, tok)
		termProxy[tok] = nt
		nonTerms[nt] = true
		unRules = append(unRules, unRule{lhs: nt, term: tok, prob: 1.0})
		return nt
	}

	for _, r := range rules {
		lhs := strings.TrimSpace(r.LHS)
		rhs := r.RHS
		p := r.Probability
		if len(rhs) == 1 {
			sym := rhs[0]
			if nonTerms[sym] {
				unitRules = append(unitRules, unitEdge{from: lhs, to: sym, prob: p})
			} else {
				unRules = append(unRules, unRule{lhs: lhs, term: sym, prob: p})
			}
			continue
		}
		syms := make([]string, len(rhs))
		for idx, s := range rhs {
			if nonTerms[s] {
				syms[idx] = s
			} else {
				syms[idx] = getTermNonTerm(s)
			}
		}
		if len(syms) == 2 {
			binRules = append(binRules, binRule{lhs: lhs, left: syms[0], right: syms[1], prob: p})
		} else {
			curLHS := lhs
			curProb := p
			for idx := 0; idx < len(syms)-2; idx++ {
				synCounter++
				nextNT := fmt.Sprintf("__BIN_%d", synCounter)
				nonTerms[nextNT] = true
				binRules = append(binRules, binRule{
					lhs:   curLHS,
					left:  syms[idx],
					right: nextNT,
					prob:  curProb,
				})
				curLHS = nextNT
				curProb = 1.0
			}
			binRules = append(binRules, binRule{
				lhs:   curLHS,
				left:  syms[len(syms)-2],
				right: syms[len(syms)-1],
				prob:  curProb,
			})
		}
	}

	ntList := make([]string, 0, len(nonTerms))
	ntIdx := map[string]int{}
	for nt := range nonTerms {
		ntIdx[nt] = len(ntList)
		ntList = append(ntList, nt)
	}
	numNT := len(ntList)

	unitClosure := make([][]float64, numNT)
	for i := 0; i < numNT; i++ {
		unitClosure[i] = make([]float64, numNT)
		unitClosure[i][i] = 1.0
	}
	for _, u := range unitRules {
		unitClosure[ntIdx[u.from]][ntIdx[u.to]] += u.prob
	}
	for k := 0; k < numNT; k++ {
		for i := 0; i < numNT; i++ {
			for j := 0; j < numNT; j++ {
				if i != k && k != j && unitClosure[i][k] > 0 && unitClosure[k][j] > 0 {
					unitClosure[i][j] += unitClosure[i][k] * unitClosure[k][j]
				}
			}
		}
	}

	type binKey struct{ lhs, left, right string }
	binMap := map[binKey]float64{}
	for _, b := range binRules {
		bIdx := ntIdx[b.lhs]
		for aIdx := 0; aIdx < numNT; aIdx++ {
			if unitClosure[aIdx][bIdx] > 0 {
				k := binKey{ntList[aIdx], b.left, b.right}
				binMap[k] += unitClosure[aIdx][bIdx] * b.prob
			}
		}
	}
	var closedBin []binRule
	for k, prob := range binMap {
		closedBin = append(closedBin, binRule{lhs: k.lhs, left: k.left, right: k.right, prob: prob})
	}

	type unKey struct{ lhs, term string }
	unMap := map[unKey]float64{}
	for _, u := range unRules {
		bIdx := ntIdx[u.lhs]
		for aIdx := 0; aIdx < numNT; aIdx++ {
			if unitClosure[aIdx][bIdx] > 0 {
				k := unKey{ntList[aIdx], u.term}
				unMap[k] += unitClosure[aIdx][bIdx] * u.prob
			}
		}
	}
	var closedUn []unRule
	for k, prob := range unMap {
		closedUn = append(closedUn, unRule{lhs: k.lhs, term: k.term, prob: prob})
	}

	n := len(tokens)
	type derivTree struct {
		tree string
		prob float64
	}
	inside := make([][][]float64, n)
	viterbi := make([][][]float64, n)
	viterbiTree := make([][][]string, n)
	allTrees := make([][][][]derivTree, n)

	for i := 0; i < n; i++ {
		inside[i] = make([][]float64, n)
		viterbi[i] = make([][]float64, n)
		viterbiTree[i] = make([][]string, n)
		allTrees[i] = make([][][]derivTree, n)
		for j := 0; j < n; j++ {
			inside[i][j] = make([]float64, numNT)
			viterbi[i][j] = make([]float64, numNT)
			viterbiTree[i][j] = make([]string, numNT)
			allTrees[i][j] = make([][]derivTree, numNT)
		}
	}

	for i, tok := range tokens {
		for _, u := range closedUn {
			if u.term == tok {
				a := ntIdx[u.lhs]
				inside[i][i][a] += u.prob
				treeStr := fmt.Sprintf("(%s %s)", u.lhs, tok)
				allTrees[i][i][a] = append(allTrees[i][i][a], derivTree{tree: treeStr, prob: u.prob})
				if u.prob > viterbi[i][i][a] {
					viterbi[i][i][a] = u.prob
					viterbiTree[i][i][a] = treeStr
				}
			}
		}
	}

	for span := 2; span <= n; span++ {
		for i := 0; i <= n-span; i++ {
			j := i + span - 1
			for k := i; k < j; k++ {
				for _, b := range closedBin {
					a := ntIdx[b.lhs]
					l := ntIdx[b.left]
					r := ntIdx[b.right]
					if inside[i][k][l] > 0 && inside[k+1][j][r] > 0 {
						inside[i][j][a] += b.prob * inside[i][k][l] * inside[k+1][j][r]
					}
					if viterbi[i][k][l] > 0 && viterbi[k+1][j][r] > 0 {
						cand := b.prob * viterbi[i][k][l] * viterbi[k+1][j][r]
						candTree := fmt.Sprintf("(%s %s %s)", b.lhs, viterbiTree[i][k][l], viterbiTree[k+1][j][r])
						if cand > viterbi[i][j][a] {
							viterbi[i][j][a] = cand
							viterbiTree[i][j][a] = candTree
						}
					}
					for _, lt := range allTrees[i][k][l] {
						for _, rt := range allTrees[k+1][j][r] {
							allTrees[i][j][a] = append(allTrees[i][j][a], derivTree{
								tree: fmt.Sprintf("(%s %s %s)", b.lhs, lt.tree, rt.tree),
								prob: b.prob * lt.prob * rt.prob,
							})
						}
					}
				}
			}
		}
	}

	outside := make([][][]float64, n)
	for i := 0; i < n; i++ {
		outside[i] = make([][]float64, n)
		for j := 0; j < n; j++ {
			outside[i][j] = make([]float64, numNT)
		}
	}
	sIdx := ntIdx[start]
	outside[0][n-1][sIdx] = 1.0
	for span := n; span >= 2; span-- {
		for i := 0; i <= n-span; i++ {
			j := i + span - 1
			for a := 0; a < numNT; a++ {
				outA := outside[i][j][a]
				if outA <= 0 {
					continue
				}
				for _, b := range closedBin {
					if ntIdx[b.lhs] != a {
						continue
					}
					l := ntIdx[b.left]
					r := ntIdx[b.right]
					for k := i; k < j; k++ {
						if inside[k+1][j][r] > 0 {
							outside[i][k][l] += outA * b.prob * inside[k+1][j][r]
						}
						if inside[i][k][l] > 0 {
							outside[k+1][j][r] += outA * b.prob * inside[i][k][l]
						}
					}
				}
			}
		}
	}

	insideZ := inside[0][n-1][sIdx]
	viterbiProb := viterbi[0][n-1][sIdx]
	recognized := insideZ > 0
	enumSum := 0.0
	for _, dt := range allTrees[0][n-1][sIdx] {
		enumSum += dt.prob
	}

	outsideValid := true
	if recognized {
		for i := 0; i < n; i++ {
			leafSum := 0.0
			for a := 0; a < numNT; a++ {
				leafSum += inside[i][i][a] * outside[i][i][a]
			}
			if math.Abs(leafSum-insideZ) > 1e-9 {
				outsideValid = false
			}
		}
	}

	return CYKTemplateParseReport{
		StartSymbol:                  start,
		Tokens:                       tokens,
		Recognized:                   recognized,
		ParseTreeCount:               len(allTrees[0][n-1][sIdx]),
		CNFBinaryRuleCount:           len(closedBin),
		CNFUnaryRuleCount:            len(closedUn),
		ViterbiTreeBracketed:         viterbiTree[0][n-1][sIdx],
		ViterbiProbability:           viterbiProb,
		InsideSentenceProbability:    insideZ,
		ViterbiLeqInsideVerified:     !recognized || viterbiProb <= insideZ+1e-12,
		InsideMatchesTreeSumVerified: !recognized || math.Abs(insideZ-enumSum) <= 1e-10,
		OutsideSpanInvariantVerified: outsideValid,
	}, nil
}
