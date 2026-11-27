// Package causal provides a zero-dependency Causal Inference engine implementing
// Structural Causal Model (SCM) directed acyclic graphs, ancestral moralization
// d-separation, Judea Pearl's do-calculus (Backdoor and Frontdoor adjustment
// estimators), logistic propensity-score fitting, Inverse Probability Weighting (IPW),
// and Propensity-Score Matching (PSM) using only the Go standard library.
package causal

import (
	"errors"
	"math"
	"sort"
)

var (
	ErrInvalidCausalGraph = errors.New("causal: invalid or cyclic causal DAG")
	ErrEmptyDataset       = errors.New("causal: observational dataset must not be empty")
	ErrPositivityViolation = errors.New("causal: positivity (overlap) violation in stratum")
)

// CausalDAG represents a Structural Causal Model directed acyclic graph.
type CausalDAG struct {
	Nodes    map[string]bool
	Children map[string]map[string]bool
	Parents  map[string]map[string]bool
}

// NewCausalDAG creates an empty causal graph.
func NewCausalDAG() *CausalDAG {
	return &CausalDAG{
		Nodes:    make(map[string]bool),
		Children: make(map[string]map[string]bool),
		Parents:  make(map[string]map[string]bool),
	}
}

// AddEdge adds a directed causal edge u -> v.
func (g *CausalDAG) AddEdge(u, v string) {
	g.Nodes[u] = true
	g.Nodes[v] = true
	if g.Children[u] == nil {
		g.Children[u] = make(map[string]bool)
	}
	if g.Parents[v] == nil {
		g.Parents[v] = make(map[string]bool)
	}
	g.Children[u][v] = true
	g.Parents[v][u] = true
}

// Descendants returns the set of all strict descendants of node start in g.
func (g *CausalDAG) Descendants(start string) map[string]bool {
	desc := make(map[string]bool)
	queue := []string{start}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for ch := range g.Children[cur] {
			if !desc[ch] {
				desc[ch] = true
				queue = append(queue, ch)
			}
		}
	}
	return desc
}

// Ancestors returns the set of all ancestors of seeds (including seeds themselves).
func (g *CausalDAG) Ancestors(seeds []string) map[string]bool {
	anc := make(map[string]bool)
	var queue []string
	for _, s := range seeds {
		if g.Nodes[s] && !anc[s] {
			anc[s] = true
			queue = append(queue, s)
		}
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for p := range g.Parents[cur] {
			if !anc[p] {
				anc[p] = true
				queue = append(queue, p)
			}
		}
	}
	return anc
}

// cloneWithoutOutgoing returns G_{\underline{X}}, removing all outgoing edges from node x.
func (g *CausalDAG) cloneWithoutOutgoing(x string) *CausalDAG {
	cp := NewCausalDAG()
	for n := range g.Nodes {
		cp.Nodes[n] = true
	}
	for u, chs := range g.Children {
		if u == x {
			continue
		}
		for v := range chs {
			cp.AddEdge(u, v)
		}
	}
	return cp
}

// IsDSeparated tests whether node x and node y are d-separated given conditioning set z
// using the Lauritzen-Spiegelhalter ancestral moralization algorithm.
func (g *CausalDAG) IsDSeparated(x, y string, z []string) bool {
	if x == y {
		return false
	}
	zSet := make(map[string]bool, len(z))
	seeds := []string{x, y}
	for _, zn := range z {
		zSet[zn] = true
		seeds = append(seeds, zn)
	}
	if zSet[x] || zSet[y] {
		return true
	}

	// 1. Restrict to ancestral subgraph An({x, y} U Z)
	anc := g.Ancestors(seeds)

	// 2. Moralize: build undirected graph with all ancestral edges plus parent-marriages
	undir := make(map[string]map[string]bool)
	addUndir := func(a, b string) {
		if a == b {
			return
		}
		if undir[a] == nil {
			undir[a] = make(map[string]bool)
		}
		if undir[b] == nil {
			undir[b] = make(map[string]bool)
		}
		undir[a][b] = true
		undir[b][a] = true
	}

	for u := range anc {
		for v := range g.Children[u] {
			if anc[v] {
				addUndir(u, v)
			}
		}
		// Marry all co-parents of u that lie in anc
		var pars []string
		for p := range g.Parents[u] {
			if anc[p] {
				pars = append(pars, p)
			}
		}
		for i := 0; i < len(pars); i++ {
			for j := i + 1; j < len(pars); j++ {
				addUndir(pars[i], pars[j])
			}
		}
	}

	// 3. BFS from x to y avoiding all nodes in zSet
	visited := map[string]bool{x: true}
	queue := []string{x}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur == y {
			return false
		}
		for nb := range undir[cur] {
			if !zSet[nb] && !visited[nb] {
				visited[nb] = true
				queue = append(queue, nb)
			}
		}
	}
	return true
}

// VerifyBackdoorCriterion checks Judea Pearl's Backdoor Criterion for adjustment set z
// relative to (treatment, outcome):
//  1. No node in z is a descendant of treatment.
//  2. z d-separates treatment and outcome in G_{\underline{treatment}}.
func (g *CausalDAG) VerifyBackdoorCriterion(treatment, outcome string, z []string) bool {
	desc := g.Descendants(treatment)
	for _, zn := range z {
		if zn == treatment || zn == outcome || desc[zn] {
			return false
		}
	}
	mutilated := g.cloneWithoutOutgoing(treatment)
	return mutilated.IsDSeparated(treatment, outcome, z)
}

// DiscreteRecord represents an observational unit with binary Treatment (0 or 1),
// discrete Stratum Z (confounder vector key), binary Mediator M (0 or 1), and continuous Outcome Y.
type DiscreteRecord struct {
	Stratum   string  `json:"stratum"`
	Treatment int     `json:"treatment"`
	Mediator  int     `json:"mediator"`
	Outcome   float64 `json:"outcome"`
}

// BackdoorATEResult summarizes observational vs Pearl backdoor-adjusted causal estimates.
type BackdoorATEResult struct {
	NaiveObservationalDiff float64 `json:"naive_observational_diff"`
	CausalBackdoorATE      float64 `json:"causal_backdoor_ate"`
	ExpectedDoT1           float64 `json:"expected_do_t1"`
	ExpectedDoT0           float64 `json:"expected_do_t0"`
	SimpsonsReversal       bool    `json:"simpsons_reversal"`
}

// EstimateBackdoorATE computes Pearl's backdoor adjustment formula:
// E[Y | do(T=t)] = \sum_z E[Y | T=t, Z=z] P(Z=z).
func EstimateBackdoorATE(records []DiscreteRecord) (*BackdoorATEResult, error) {
	n := len(records)
	if n == 0 {
		return nil, ErrEmptyDataset
	}

	type bucket struct {
		sumT1   float64
		cntT1   int
		sumT0   float64
		cntT0   int
		totalZ  int
	}
	strata := make(map[string]*bucket)
	var sumAllT1, sumAllT0 float64
	var cntAllT1, cntAllT0 int

	for _, r := range records {
		b, ok := strata[r.Stratum]
		if !ok {
			b = &bucket{}
			strata[r.Stratum] = b
		}
		b.totalZ++
		if r.Treatment == 1 {
			b.sumT1 += r.Outcome
			b.cntT1++
			sumAllT1 += r.Outcome
			cntAllT1++
		} else {
			b.sumT0 += r.Outcome
			b.cntT0++
			sumAllT0 += r.Outcome
			cntAllT0++
		}
	}
	if cntAllT1 == 0 || cntAllT0 == 0 {
		return nil, ErrPositivityViolation
	}

	naiveDiff := (sumAllT1 / float64(cntAllT1)) - (sumAllT0 / float64(cntAllT0))

	var doT1, doT0 float64
	for _, b := range strata {
		if b.cntT1 == 0 || b.cntT0 == 0 {
			return nil, ErrPositivityViolation
		}
		pz := float64(b.totalZ) / float64(n)
		doT1 += (b.sumT1 / float64(b.cntT1)) * pz
		doT0 += (b.sumT0 / float64(b.cntT0)) * pz
	}
	ate := doT1 - doT0

	return &BackdoorATEResult{
		NaiveObservationalDiff: naiveDiff,
		CausalBackdoorATE:      ate,
		ExpectedDoT1:           doT1,
		ExpectedDoT0:           doT0,
		SimpsonsReversal:       (naiveDiff*ate < 0),
	}, nil
}

// EstimateFrontdoorATE computes Pearl's frontdoor adjustment formula when an unobserved confounder U
// affects T and Y, but T's effect on Y is fully mediated by binary M in {0, 1}:
// E[Y | do(T=t)] = \sum_{m=0}^1 P(M=m | T=t) \sum_{t'=0}^1 E[Y | T=t', M=m] P(T=t').
func EstimateFrontdoorATE(records []DiscreteRecord) (float64, error) {
	n := len(records)
	if n == 0 {
		return 0, ErrEmptyDataset
	}
	var cntT [2]int
	var cntTM [2][2]int
	var sumYTM [2][2]float64

	for _, r := range records {
		t := 0
		if r.Treatment != 0 {
			t = 1
		}
		m := 0
		if r.Mediator != 0 {
			m = 1
		}
		cntT[t]++
		cntTM[t][m]++
		sumYTM[t][m] += r.Outcome
	}
	if cntT[0] == 0 || cntT[1] == 0 {
		return 0, ErrPositivityViolation
	}
	pT := [2]float64{float64(cntT[0]) / float64(n), float64(cntT[1]) / float64(n)}

	var doY [2]float64
	for t := 0; t <= 1; t++ {
		for m := 0; m <= 1; m++ {
			pMGivenT := float64(cntTM[t][m]) / float64(cntT[t])
			var inner float64
			for tp := 0; tp <= 1; tp++ {
				if cntTM[tp][m] == 0 {
					return 0, ErrPositivityViolation
				}
				eYGivenTpM := sumYTM[tp][m] / float64(cntTM[tp][m])
				inner += eYGivenTpM * pT[tp]
			}
			doY[t] += pMGivenT * inner
		}
	}
	return doY[1] - doY[0], nil
}

// ContinuousSample represents an observational unit with continuous covariates X, binary Treatment, and Outcome.
type ContinuousSample struct {
	Covariates []float64 `json:"covariates"`
	Treatment  int       `json:"treatment"`
	Outcome    float64   `json:"outcome"`
}

// PropensityATEResult reports IPW and Nearest-Neighbor Propensity-Score Matched ATE estimates.
type PropensityATEResult struct {
	NaiveATE      float64   `json:"naive_ate"`
	IPWATE        float64   `json:"ipw_ate"`
	MatchedATE    float64   `json:"matched_ate"`
	Propensities  []float64 `json:"propensities"`
}

func sigmoid(z float64) float64 {
	if z >= 0 {
		return 1.0 / (1.0 + math.Exp(-z))
	}
	ez := math.Exp(z)
	return ez / (1.0 + ez)
}

// EstimatePropensityATE fits a logistic regression propensity-score model P(T=1|X) via L2-regularized
// gradient ascent and computes both Hajek Inverse Probability Weighting (IPW) and 1-NN Propensity Matched ATE.
func EstimatePropensityATE(samples []ContinuousSample) (*PropensityATEResult, error) {
	n := len(samples)
	if n == 0 || len(samples[0].Covariates) == 0 {
		return nil, ErrEmptyDataset
	}
	d := len(samples[0].Covariates)
	weights := make([]float64, d)
	bias := 0.0

	// Train logistic regression model for propensity score e(X) = P(T=1 | X)
	lr := 0.15
	for epoch := 0; epoch < 250; epoch++ {
		gradW := make([]float64, d)
		gradB := 0.0
		for _, s := range samples {
			z := bias
			for j := 0; j < d; j++ {
				z += weights[j] * s.Covariates[j]
			}
			pred := sigmoid(z)
			err := float64(s.Treatment) - pred
			gradB += err
			for j := 0; j < d; j++ {
				gradW[j] += err * s.Covariates[j]
			}
		}
		bias += lr * gradB / float64(n)
		for j := 0; j < d; j++ {
			weights[j] = weights[j]*(1.0-1e-4) + lr*gradW[j]/float64(n)
		}
	}

	propensities := make([]float64, n)
	var treatedIdx, controlIdx []int
	var sumT1, sumT0 float64
	var wSumT1, wNormT1, wSumT0, wNormT0 float64

	for i, s := range samples {
		z := bias
		for j := 0; j < d; j++ {
			z += weights[j] * s.Covariates[j]
		}
		e := math.Max(0.02, math.Min(0.98, sigmoid(z)))
		propensities[i] = e
		if s.Treatment == 1 {
			treatedIdx = append(treatedIdx, i)
			sumT1 += s.Outcome
			w := 1.0 / e
			wSumT1 += s.Outcome * w
			wNormT1 += w
		} else {
			controlIdx = append(controlIdx, i)
			sumT0 += s.Outcome
			w := 1.0 / (1.0 - e)
			wSumT0 += s.Outcome * w
			wNormT0 += w
		}
	}
	if len(treatedIdx) == 0 || len(controlIdx) == 0 {
		return nil, ErrPositivityViolation
	}

	naiveATE := (sumT1 / float64(len(treatedIdx))) - (sumT0 / float64(len(controlIdx)))
	ipwATE := (wSumT1 / wNormT1) - (wSumT0 / wNormT0)

	// 1-NN counterfactual propensity-score matching across all N units
	sort.Slice(treatedIdx, func(i, j int) bool { return treatedIdx[i] < treatedIdx[j] })
	var matchedDiffSum float64
	for i, s := range samples {
		ei := propensities[i]
		if s.Treatment == 1 {
			bestJ := controlIdx[0]
			bestDist := math.Abs(ei - propensities[bestJ])
			for _, cj := range controlIdx[1:] {
				dist := math.Abs(ei - propensities[cj])
				if dist < bestDist {
					bestDist = dist
					bestJ = cj
				}
			}
			matchedDiffSum += s.Outcome - samples[bestJ].Outcome
		} else {
			bestJ := treatedIdx[0]
			bestDist := math.Abs(ei - propensities[bestJ])
			for _, tj := range treatedIdx[1:] {
				dist := math.Abs(ei - propensities[tj])
				if dist < bestDist {
					bestDist = dist
					bestJ = tj
				}
			}
			matchedDiffSum += samples[bestJ].Outcome - s.Outcome
		}
	}
	matchedATE := matchedDiffSum / float64(n)

	return &PropensityATEResult{
		NaiveATE:     naiveATE,
		IPWATE:       ipwATE,
		MatchedATE:   matchedATE,
		Propensities: propensities,
	}, nil
}
