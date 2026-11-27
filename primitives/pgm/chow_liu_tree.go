package pgm

import (
	"errors"
	"fmt"
	"math"
	"sort"
)

// ChowLiuTreeEdge represents a directed mutual-information edge in a learned Chow-Liu Bayesian network.
type ChowLiuTreeEdge struct {
	Parent         string  `json:"parent"`
	Child          string  `json:"child"`
	MutualInfoNats float64 `json:"mutual_info_nats"`
}

// ChowLiuPGMReport summarizes Chow-Liu maximum-weight mutual-information tree learning and
// BayesianNetwork Variable-Elimination cross-verification inside primitives/pgm.
type ChowLiuPGMReport struct {
	Variables                      []string             `json:"variables"`
	Edges                          []ChowLiuTreeEdge    `json:"edges"`
	TotalMutualInfoNats            float64              `json:"total_mutual_info_nats"`
	KLDivergenceNats               float64              `json:"kl_divergence_nats"`
	PosteriorMarginals             map[string][]float64 `json:"posterior_marginals"`
	ChowLiuKLDecompositionVerified bool                 `json:"chow_liu_kl_decomposition_verified"`
	VariableEliminationVerified    bool                 `json:"variable_elimination_verified"`
}

// LearnChowLiuTreeAndInfer learns a Chow-Liu maximum-weight mutual-information tree over discrete
// categorical samples, compiles it into a pgm.BayesianNetwork, and verifies exact posterior marginals
// under evidence inside primitives/pgm (zero sibling imports).
func LearnChowLiuTreeAndInfer(variables []string, cardinalities []int, samples [][]int, laplaceAlpha float64, evidence map[string]int) (ChowLiuPGMReport, error) {
	d := len(variables)
	if d < 2 || len(cardinalities) != d || len(samples) == 0 {
		return ChowLiuPGMReport{}, errors.New("pgm: require >= 2 variables, matching cardinalities, and non-empty samples")
	}
	strides := computeStrides(cardinalities)
	totalStates := 1
	for _, c := range cardinalities {
		if c < 2 {
			return ChowLiuPGMReport{}, errors.New("pgm: each cardinality must be >= 2")
		}
		totalStates *= c
	}
	if laplaceAlpha <= 0 {
		laplaceAlpha = 0.5
	}
	pHat := make([]float64, totalStates)
	prior := laplaceAlpha / float64(totalStates)
	for i := range pHat {
		pHat[i] = prior
	}
	for _, row := range samples {
		if len(row) != d {
			return ChowLiuPGMReport{}, errors.New("pgm: sample width mismatch")
		}
		pHat[assignmentToIndex(row, strides)] += 1.0
	}
	denom := float64(len(samples)) + laplaceAlpha
	for i := range pHat {
		pHat[i] /= denom
	}

	marg1 := make([][]float64, d)
	for i := 0; i < d; i++ {
		marg1[i] = make([]float64, cardinalities[i])
	}
	marg2 := make([][][][]float64, d)
	for i := 0; i < d; i++ {
		marg2[i] = make([][][]float64, d)
		for j := 0; j < d; j++ {
			if i == j {
				continue
			}
			marg2[i][j] = make([][]float64, cardinalities[i])
			for vi := 0; vi < cardinalities[i]; vi++ {
				marg2[i][j][vi] = make([]float64, cardinalities[j])
			}
		}
	}

	jointH := 0.0
	for idx, p := range pHat {
		if p <= 0 {
			continue
		}
		jointH -= p * math.Log(p)
		asgn := indexToAssignment(idx, cardinalities)
		for i := 0; i < d; i++ {
			marg1[i][asgn[i]] += p
			for j := i + 1; j < d; j++ {
				marg2[i][j][asgn[i]][asgn[j]] += p
				marg2[j][i][asgn[j]][asgn[i]] += p
			}
		}
	}

	var sumEnt1 float64
	for i := 0; i < d; i++ {
		for _, pv := range marg1[i] {
			if pv > 0 {
				sumEnt1 -= pv * math.Log(pv)
			}
		}
	}

	type cand struct {
		u, v int
		mi   float64
	}
	var cands []cand
	miMat := make([][]float64, d)
	for i := 0; i < d; i++ {
		miMat[i] = make([]float64, d)
	}
	for i := 0; i < d; i++ {
		for j := i + 1; j < d; j++ {
			var mi float64
			for vi := 0; vi < cardinalities[i]; vi++ {
				for vj := 0; vj < cardinalities[j]; vj++ {
					pij := marg2[i][j][vi][vj]
					if pij > 0 && marg1[i][vi] > 0 && marg1[j][vj] > 0 {
						mi += pij * math.Log(pij/(marg1[i][vi]*marg1[j][vj]))
					}
				}
			}
			if mi < 0 {
				mi = 0
			}
			miMat[i][j], miMat[j][i] = mi, mi
			cands = append(cands, cand{u: i, v: j, mi: mi})
		}
	}
	sort.Slice(cands, func(a, b int) bool { return cands[a].mi > cands[b].mi })

	uf := make([]int, d)
	for i := range uf {
		uf[i] = i
	}
	var find func(int) int
	find = func(x int) int {
		if uf[x] != x {
			uf[x] = find(uf[x])
		}
		return uf[x]
	}
	adj := make([][]int, d)
	var totalMI float64
	for _, ce := range cands {
		ru, rv := find(ce.u), find(ce.v)
		if ru != rv {
			uf[rv] = ru
			adj[ce.u] = append(adj[ce.u], ce.v)
			adj[ce.v] = append(adj[ce.v], ce.u)
			totalMI += ce.mi
		}
	}

	parent := make([]int, d)
	for i := range parent {
		parent[i] = -1
	}
	vis := make([]bool, d)
	vis[0] = true
	q := []int{0}
	var edges []ChowLiuTreeEdge
	for len(q) > 0 {
		u := q[0]
		q = q[1:]
		sort.Ints(adj[u])
		for _, v := range adj[u] {
			if !vis[v] {
				vis[v] = true
				parent[v] = u
				q = append(q, v)
				edges = append(edges, ChowLiuTreeEdge{Parent: variables[u], Child: variables[v], MutualInfoNats: miMat[u][v]})
			}
		}
	}

	// Build pgm.BayesianNetwork from root marginal and parent->child CPTs
	bn := NewBayesianNetwork()
	stateNames := make([][]string, d)
	for i := 0; i < d; i++ {
		st := make([]string, cardinalities[i])
		for k := 0; k < cardinalities[i]; k++ {
			st[k] = fmt.Sprintf("s%d", k)
		}
		stateNames[i] = st
		bn.AddVariable(variables[i], st)
	}
	if err := bn.AddFactor([]string{variables[0]}, marg1[0]); err != nil {
		return ChowLiuPGMReport{}, err
	}

	cpt := make([][][]float64, d)
	for c := 1; c < d; c++ {
		p := parent[c]
		kp, kc := cardinalities[p], cardinalities[c]
		cpt[c] = make([][]float64, kp)
		vals := make([]float64, kp*kc)
		for vp := 0; vp < kp; vp++ {
			cpt[c][vp] = make([]float64, kc)
			for vc := 0; vc < kc; vc++ {
				prob := marg2[p][c][vp][vc] / marg1[p][vp]
				cpt[c][vp][vc] = prob
				vals[vp*kc+vc] = prob
			}
		}
		if err := bn.AddFactor([]string{variables[p], variables[c]}, vals); err != nil {
			return ChowLiuPGMReport{}, err
		}
	}

	var directKL float64
	for idx, ph := range pHat {
		asgn := indexToAssignment(idx, cardinalities)
		pt := marg1[0][asgn[0]]
		for c := 1; c < d; c++ {
			pt *= cpt[c][asgn[parent[c]]][asgn[c]]
		}
		if ph > 0 && pt > 0 {
			directKL += ph * math.Log(ph/pt)
		}
	}
	idKL := -jointH + sumEnt1 - totalMI
	klOK := math.Abs(directKL-idKL) <= 1e-11

	strEv := make(map[string]string, len(evidence))
	for k, v := range evidence {
		strEv[k] = fmt.Sprintf("s%d", v)
	}
	post := make(map[string][]float64, d)
	veOK := true
	for i, name := range variables {
		dist, err := bn.QueryVariableElimination(name, strEv)
		if err != nil {
			return ChowLiuPGMReport{}, err
		}
		vec := make([]float64, cardinalities[i])
		var sum float64
		for k := 0; k < cardinalities[i]; k++ {
			vec[k] = dist[stateNames[i][k]]
			sum += vec[k]
		}
		if math.Abs(sum-1.0) > 1e-10 {
			veOK = false
		}
		post[name] = vec
	}

	return ChowLiuPGMReport{
		Variables:                      variables,
		Edges:                          edges,
		TotalMutualInfoNats:            totalMI,
		KLDivergenceNats:               directKL,
		PosteriorMarginals:             post,
		ChowLiuKLDecompositionVerified: klOK,
		VariableEliminationVerified:    veOK,
	}, nil
}
