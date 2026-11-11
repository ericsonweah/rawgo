package chowliu

import (
	"errors"
	"fmt"
	"math"
	"sort"
)

var (
	// ErrInvalidVariables indicates fewer than 2 variables or invalid cardinalities (< 2).
	ErrInvalidVariables = errors.New("chowliu: require >= 2 variables with cardinalities >= 2")
	// ErrInvalidData indicates missing or malformed samples / joint distribution.
	ErrInvalidData = errors.New("chowliu: invalid or empty samples / joint distribution")
	// ErrInconsistentEvidence indicates zero probability under the learned tree model.
	ErrInconsistentEvidence = errors.New("chowliu: inconsistent evidence (zero probability)")
)

// TreeEdge represents an undirected / root-oriented mutual-information edge in the Chow-Liu tree.
type TreeEdge struct {
	Parent         int     `json:"parent"`
	Child          int     `json:"child"`
	ParentName     string  `json:"parent_name"`
	ChildName      string  `json:"child_name"`
	MutualInfoNats float64 `json:"mutual_info_nats"`
	MutualInfoBits float64 `json:"mutual_info_bits"`
}

// BeliefPropagationResult summarizes Judea Pearl's exact two-pass Sum-Product and Max-Product
// inference on the learned Chow-Liu tree given optional evidence.
type BeliefPropagationResult struct {
	Evidence                   map[string]int       `json:"evidence,omitempty"`
	EvidenceProbability        float64              `json:"evidence_probability"`
	LogEvidenceNats            float64              `json:"log_evidence_nats"`
	PosteriorMarginals         map[string][]float64 `json:"posterior_marginals"`
	MAPAssignment              map[string]int       `json:"map_assignment"`
	MAPJointProbability        float64              `json:"map_joint_probability"`
	BruteForceMarginalMaxError float64              `json:"brute_force_marginal_max_error"`
	BruteForceMAPMatch         bool                 `json:"brute_force_map_match"`
}

// LearnRequest configures Chow-Liu Maximum-Weight Mutual-Information Tree structure learning
// and Judea Pearl exact tree belief propagation.
type LearnRequest struct {
	Variables     []string       `json:"variables,omitempty"`
	Cardinalities []int          `json:"cardinalities"`
	Samples       [][]int        `json:"samples,omitempty"`
	JointTable    []float64      `json:"joint_table,omitempty"`
	LaplaceAlpha  float64        `json:"laplace_alpha,omitempty"` // joint Dirichlet pseudocount mass >= 0 (default 0.5 for Samples)
	RootIndex     int            `json:"root_index,omitempty"`
	Evidence      map[string]int `json:"evidence,omitempty"`
}

// LearnResult summarizes the learned Chow-Liu tree, pairwise mutual information matrix,
// KL-divergence decomposition & exhaustive Cayley spanning-tree optimality proof, and Pearl BP.
type LearnResult struct {
	NumVariables                        int                     `json:"num_variables"`
	Variables                           []string                `json:"variables"`
	Cardinalities                       []int                   `json:"cardinalities"`
	SampleCount                         int                     `json:"sample_count"`
	RootIndex                           int                     `json:"root_index"`
	VariableEntropiesNats               []float64               `json:"variable_entropies_nats"`
	MutualInfoMatrixNats                [][]float64             `json:"mutual_info_matrix_nats"`
	Edges                               []TreeEdge              `json:"edges"`
	TotalTreeMutualInfoNats             float64                 `json:"total_tree_mutual_info_nats"`
	EmpiricalJointEntropyNats           float64                 `json:"empirical_joint_entropy_nats"`
	DirectKLDivergenceNats              float64                 `json:"direct_kl_divergence_nats"`
	IdentityKLDivergenceNats            float64                 `json:"identity_kl_divergence_nats"`
	CayleyTreesEvaluated                int                     `json:"cayley_trees_evaluated"`
	SecondBestTreeKLNats                float64                 `json:"second_best_tree_kl_nats"`
	Inference                           BeliefPropagationResult `json:"inference"`
	MutualInfoNonNegativeVerified       bool                    `json:"mutual_info_non_negative_verified"`
	SpanningTreeAcyclicConnectedVerified bool                   `json:"spanning_tree_acyclic_connected_verified"`
	ChowLiuKLDecompositionVerified      bool                    `json:"chow_liu_kl_decomposition_verified"`
	GlobalMinKLCayleyTreeVerified       bool                    `json:"global_min_kl_cayley_tree_verified"`
	ExactPearlBeliefPropagationVerified bool                    `json:"exact_pearl_belief_propagation_verified"`
}

func computeStrides(cards []int) ([]int, int) {
	strides := make([]int, len(cards))
	prod := 1
	for i := len(cards) - 1; i >= 0; i-- {
		strides[i] = prod
		prod *= cards[i]
	}
	return strides, prod
}

func indexToAssign(idx int, cards []int) []int {
	out := make([]int, len(cards))
	for i := len(cards) - 1; i >= 0; i-- {
		out[i] = idx % cards[i]
		idx /= cards[i]
	}
	return out
}

func assignToIndex(assign, strides []int) int {
	idx := 0
	for i, a := range assign {
		idx += a * strides[i]
	}
	return idx
}

// decodePruferTree decodes a Prufer sequence of length d-2 over {0..d-1} into d-1 undirected tree edges.
func decodePruferTree(seq []int, d int) [][2]int {
	deg := make([]int, d)
	for i := 0; i < d; i++ {
		deg[i] = 1
	}
	for _, v := range seq {
		deg[v]++
	}
	edges := make([][2]int, 0, d-1)
	for _, v := range seq {
		for leaf := 0; leaf < d; leaf++ {
			if deg[leaf] == 1 {
				edges = append(edges, [2]int{leaf, v})
				deg[leaf]--
				deg[v]--
				break
			}
		}
	}
	u, w := -1, -1
	for i := 0; i < d; i++ {
		if deg[i] == 1 {
			if u == -1 {
				u = i
			} else {
				w = i
				break
			}
		}
	}
	edges = append(edges, [2]int{u, w})
	return edges
}

type dsu struct {
	p []int
}

func newDSU(n int) *dsu {
	p := make([]int, n)
	for i := range p {
		p[i] = i
	}
	return &dsu{p: p}
}

func (u *dsu) find(x int) int {
	for u.p[x] != x {
		u.p[x] = u.p[u.p[x]]
		x = u.p[x]
	}
	return x
}

func (u *dsu) union(a, b int) bool {
	ra, rb := u.find(a), u.find(b)
	if ra == rb {
		return false
	}
	u.p[rb] = ra
	return true
}

// Learn estimates the empirical (or exact) distribution, extracts the Chow-Liu maximum-weight
// mutual-information spanning tree, verifies the Chow-Liu KL-divergence theorem and Cayley global
// optimality, and runs Judea Pearl's exact two-pass Sum-Product and Max-Product belief propagation.
func Learn(req LearnRequest) (LearnResult, error) {
	d := len(req.Cardinalities)
	if d < 2 {
		return LearnResult{}, ErrInvalidVariables
	}
	for _, c := range req.Cardinalities {
		if c < 2 {
			return LearnResult{}, ErrInvalidVariables
		}
	}
	vars := req.Variables
	if len(vars) == 0 {
		vars = make([]string, d)
		for i := 0; i < d; i++ {
			vars[i] = fmt.Sprintf("X%d", i)
		}
	} else if len(vars) != d {
		return LearnResult{}, ErrInvalidVariables
	}
	varIdx := make(map[string]int, d)
	for i, name := range vars {
		varIdx[name] = i
	}

	strides, totalStates := computeStrides(req.Cardinalities)
	if totalStates > 65536 {
		return LearnResult{}, errors.New("chowliu: joint state space exceeds 65536 states")
	}

	pHat := make([]float64, totalStates)
	sampleCount := len(req.Samples)
	if len(req.JointTable) > 0 {
		if len(req.JointTable) != totalStates {
			return LearnResult{}, ErrInvalidData
		}
		var sum float64
		for _, v := range req.JointTable {
			if v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
				return LearnResult{}, ErrInvalidData
			}
			sum += v
		}
		if sum <= 0 {
			return LearnResult{}, ErrInvalidData
		}
		for idx, v := range req.JointTable {
			pHat[idx] = v / sum
		}
	} else if sampleCount > 0 {
		alpha := req.LaplaceAlpha
		if alpha < 0 {
			return LearnResult{}, ErrInvalidData
		}
		if alpha == 0 {
			alpha = 0.5
		}
		priorPerCell := alpha / float64(totalStates)
		for i := range pHat {
			pHat[i] = priorPerCell
		}
		for _, row := range req.Samples {
			if len(row) != d {
				return LearnResult{}, ErrInvalidData
			}
			for i, val := range row {
				if val < 0 || val >= req.Cardinalities[i] {
					return LearnResult{}, ErrInvalidData
				}
			}
			pHat[assignToIndex(row, strides)] += 1.0
		}
		denom := float64(sampleCount) + alpha
		for i := range pHat {
			pHat[i] /= denom
		}
	} else {
		return LearnResult{}, ErrInvalidData
	}

	// Compute exact 1D and 2D marginals from pHat so Chow-Liu KL decomposition holds identically
	marg1 := make([][]float64, d)
	for i := 0; i < d; i++ {
		marg1[i] = make([]float64, req.Cardinalities[i])
	}
	marg2 := make([][][][]float64, d)
	for i := 0; i < d; i++ {
		marg2[i] = make([][][]float64, d)
		for j := 0; j < d; j++ {
			if i == j {
				continue
			}
			marg2[i][j] = make([][]float64, req.Cardinalities[i])
			for vi := 0; vi < req.Cardinalities[i]; vi++ {
				marg2[i][j][vi] = make([]float64, req.Cardinalities[j])
			}
		}
	}

	jointH := 0.0
	for idx, p := range pHat {
		if p <= 0 {
			continue
		}
		jointH -= p * math.Log(p)
		asgn := indexToAssign(idx, req.Cardinalities)
		for i := 0; i < d; i++ {
			marg1[i][asgn[i]] += p
			for j := i + 1; j < d; j++ {
				marg2[i][j][asgn[i]][asgn[j]] += p
				marg2[j][i][asgn[j]][asgn[i]] += p
			}
		}
	}

	ent1 := make([]float64, d)
	var sumEnt1 float64
	for i := 0; i < d; i++ {
		for _, pv := range marg1[i] {
			if pv > 0 {
				ent1[i] -= pv * math.Log(pv)
			}
		}
		sumEnt1 += ent1[i]
	}

	miMat := make([][]float64, d)
	for i := 0; i < d; i++ {
		miMat[i] = make([]float64, d)
	}
	type candEdge struct {
		u, v int
		mi   float64
	}
	var cands []candEdge
	miNonNegOK := true
	for i := 0; i < d; i++ {
		for j := i + 1; j < d; j++ {
			var mi float64
			for vi := 0; vi < req.Cardinalities[i]; vi++ {
				pi := marg1[i][vi]
				if pi <= 0 {
					continue
				}
				for vj := 0; vj < req.Cardinalities[j]; vj++ {
					pij := marg2[i][j][vi][vj]
					pj := marg1[j][vj]
					if pij > 0 && pj > 0 {
						mi += pij * math.Log(pij/(pi*pj))
					}
				}
			}
			if mi < -1e-13 {
				miNonNegOK = false
			}
			if mi < 0 {
				mi = 0
			}
			miMat[i][j] = mi
			miMat[j][i] = mi
			cands = append(cands, candEdge{u: i, v: j, mi: mi})
		}
	}

	// Kruskal Maximum-Weight Mutual-Information Spanning Tree
	sort.Slice(cands, func(a, b int) bool {
		if math.Abs(cands[a].mi-cands[b].mi) > 1e-15 {
			return cands[a].mi > cands[b].mi
		}
		if cands[a].u != cands[b].u {
			return cands[a].u < cands[b].u
		}
		return cands[a].v < cands[b].v
	})
	uf := newDSU(d)
	adj := make([][]int, d)
	var totalTreeMI float64
	edgeCount := 0
	for _, ce := range cands {
		if uf.union(ce.u, ce.v) {
			adj[ce.u] = append(adj[ce.u], ce.v)
			adj[ce.v] = append(adj[ce.v], ce.u)
			totalTreeMI += ce.mi
			edgeCount++
			if edgeCount == d-1 {
				break
			}
		}
	}

	root := req.RootIndex
	if root < 0 || root >= d {
		root = 0
	}
	parent := make([]int, d)
	for i := range parent {
		parent[i] = -1
	}
	bfsOrder := []int{root}
	visited := make([]bool, d)
	visited[root] = true
	var treeEdges []TreeEdge
	for head := 0; head < len(bfsOrder); head++ {
		u := bfsOrder[head]
		sort.Ints(adj[u])
		for _, v := range adj[u] {
			if !visited[v] {
				visited[v] = true
				parent[v] = u
				bfsOrder = append(bfsOrder, v)
				mi := miMat[u][v]
				treeEdges = append(treeEdges, TreeEdge{
					Parent:         u,
					Child:          v,
					ParentName:     vars[u],
					ChildName:      vars[v],
					MutualInfoNats: mi,
					MutualInfoBits: mi / math.Ln2,
				})
			}
		}
	}
	spanningOK := edgeCount == d-1 && len(bfsOrder) == d

	// Conditional probability tables P(X_c = vc | X_p = vp)
	cpt := make([][][]float64, d) // for c != root: [vp][vc]
	for c := 0; c < d; c++ {
		p := parent[c]
		if p < 0 {
			continue
		}
		cpt[c] = make([][]float64, req.Cardinalities[p])
		for vp := 0; vp < req.Cardinalities[p]; vp++ {
			cpt[c][vp] = make([]float64, req.Cardinalities[c])
			pp := marg1[p][vp]
			if pp > 0 {
				for vc := 0; vc < req.Cardinalities[c]; vc++ {
					cpt[c][vp][vc] = marg2[p][c][vp][vc] / pp
				}
			} else {
				unif := 1.0 / float64(req.Cardinalities[c])
				for vc := 0; vc < req.Cardinalities[c]; vc++ {
					cpt[c][vp][vc] = unif
				}
			}
		}
	}

	// Evaluate exact P_T(x) on full joint space and compute direct KL(pHat || P_T)
	pTreeJoint := make([]float64, totalStates)
	var directKL float64
	for idx, ph := range pHat {
		asgn := indexToAssign(idx, req.Cardinalities)
		pt := marg1[root][asgn[root]]
		for c := 0; c < d; c++ {
			if c == root {
				continue
			}
			pt *= cpt[c][asgn[parent[c]]][asgn[c]]
		}
		pTreeJoint[idx] = pt
		if ph > 0 && pt > 0 {
			directKL += ph * math.Log(ph/pt)
		}
	}
	identityKL := -jointH + sumEnt1 - totalTreeMI
	klDecompOK := math.Abs(directKL-identityKL) <= 1e-11

	// Exhaustive Cayley d^(d-2) labeled spanning tree global minimum KL verification when d <= 5
	cayleyCount := 0
	cayleyOK := true
	secondBestKL := directKL
	if d <= 5 {
		numTrees := 1
		for k := 0; k < d-2; k++ {
			numTrees *= d
		}
		cayleyCount = numTrees
		seq := make([]int, d-2)
		foundBetterStrict := false
		secondBestKL = math.Inf(1)
		for tIdx := 0; tIdx < numTrees; tIdx++ {
			tmp := tIdx
			for pos := d - 3; pos >= 0; pos-- {
				seq[pos] = tmp % d
				tmp /= d
			}
			tEdges := decodePruferTree(seq, d)
			var miSum float64
			for _, e := range tEdges {
				miSum += miMat[e[0]][e[1]]
			}
			candKL := -jointH + sumEnt1 - miSum
			if candKL < directKL-1e-11 {
				foundBetterStrict = true
			}
			if candKL > directKL+1e-11 && candKL < secondBestKL {
				secondBestKL = candKL
			}
		}
		if math.IsInf(secondBestKL, 1) {
			secondBestKL = directKL
		}
		cayleyOK = !foundBetterStrict
	}

	// Judea Pearl Exact Two-Pass Tree Belief Propagation (Sum-Product & Max-Product)
	evByIdx := make([]int, d)
	for i := range evByIdx {
		evByIdx[i] = -1
	}
	for name, st := range req.Evidence {
		ix, ok := varIdx[name]
		if !ok || st < 0 || st >= req.Cardinalities[ix] {
			return LearnResult{}, ErrInvalidData
		}
		evByIdx[ix] = st
	}

	children := make([][]int, d)
	for c := 0; c < d; c++ {
		if parent[c] >= 0 {
			children[parent[c]] = append(children[parent[c]], c)
		}
	}

	// Upward Sum-Product messages upMsg[c][vp] from child c to parent p
	upMsg := make([][]float64, d)
	localPsi := make([][]float64, d)
	for i := 0; i < d; i++ {
		localPsi[i] = make([]float64, req.Cardinalities[i])
		for v := 0; v < req.Cardinalities[i]; v++ {
			if evByIdx[i] == -1 || evByIdx[i] == v {
				localPsi[i][v] = 1.0
			}
		}
	}
	// Subtree likelihood subBel[u][vu] = psi_u(vu) * prod_{c in ch(u)} upMsg[c][vu]
	subBel := make([][]float64, d)
	for idx := len(bfsOrder) - 1; idx >= 0; idx-- {
		u := bfsOrder[idx]
		ku := req.Cardinalities[u]
		subBel[u] = make([]float64, ku)
		for vu := 0; vu < ku; vu++ {
			prod := localPsi[u][vu]
			for _, ch := range children[u] {
				prod *= upMsg[ch][vu]
			}
			subBel[u][vu] = prod
		}
		p := parent[u]
		if p >= 0 {
			kp := req.Cardinalities[p]
			upMsg[u] = make([]float64, kp)
			for vp := 0; vp < kp; vp++ {
				var sum float64
				for vu := 0; vu < ku; vu++ {
					sum += cpt[u][vp][vu] * subBel[u][vu]
				}
				upMsg[u][vp] = sum
			}
		}
	}

	var evProb float64
	for vr := 0; vr < req.Cardinalities[root]; vr++ {
		evProb += marg1[root][vr] * subBel[root][vr]
	}
	if evProb <= 0 {
		return LearnResult{}, ErrInconsistentEvidence
	}

	// Downward Sum-Product messages downMsg[u][vu] representing prior/context from V \ Subtree(u)
	downMsg := make([][]float64, d)
	downMsg[root] = make([]float64, req.Cardinalities[root])
	copy(downMsg[root], marg1[root])

	for _, p := range bfsOrder {
		kp := req.Cardinalities[p]
		for _, ch := range children[p] {
			kc := req.Cardinalities[ch]
			downMsg[ch] = make([]float64, kc)
			for vp := 0; vp < kp; vp++ {
				// Cavity at p excluding child ch
				cav := downMsg[p][vp] * localPsi[p][vp]
				for _, sib := range children[p] {
					if sib != ch {
						cav *= upMsg[sib][vp]
					}
				}
				for vc := 0; vc < kc; vc++ {
					downMsg[ch][vc] += cav * cpt[ch][vp][vc]
				}
			}
		}
	}

	postMarg := make(map[string][]float64, d)
	for i := 0; i < d; i++ {
		ki := req.Cardinalities[i]
		bel := make([]float64, ki)
		var norm float64
		for vi := 0; vi < ki; vi++ {
			bel[vi] = downMsg[i][vi] * subBel[i][vi]
			norm += bel[vi]
		}
		for vi := 0; vi < ki; vi++ {
			bel[vi] /= norm
		}
		postMarg[vars[i]] = bel
	}

	// Exact Max-Product (Viterbi on Trees) for MAP joint assignment
	maxSub := make([][]float64, d)
	maxUp := make([][]float64, d)
	maxArg := make([][]int, d)
	for idx := len(bfsOrder) - 1; idx >= 0; idx-- {
		u := bfsOrder[idx]
		ku := req.Cardinalities[u]
		maxSub[u] = make([]float64, ku)
		for vu := 0; vu < ku; vu++ {
			prod := localPsi[u][vu]
			for _, ch := range children[u] {
				prod *= maxUp[ch][vu]
			}
			maxSub[u][vu] = prod
		}
		p := parent[u]
		if p >= 0 {
			kp := req.Cardinalities[p]
			maxUp[u] = make([]float64, kp)
			maxArg[u] = make([]int, kp)
			for vp := 0; vp < kp; vp++ {
				bestVal := -1.0
				bestSt := 0
				for vu := 0; vu < ku; vu++ {
					cand := cpt[u][vp][vu] * maxSub[u][vu]
					if cand > bestVal {
						bestVal = cand
						bestSt = vu
					}
				}
				maxUp[u][vp] = bestVal
				maxArg[u][vp] = bestSt
			}
		}
	}
	bestRootVal := -1.0
	bestRootSt := 0
	for vr := 0; vr < req.Cardinalities[root]; vr++ {
		cand := marg1[root][vr] * maxSub[root][vr]
		if cand > bestRootVal {
			bestRootVal = cand
			bestRootSt = vr
		}
	}
	mapStates := make([]int, d)
	mapStates[root] = bestRootSt
	for _, u := range bfsOrder[1:] {
		mapStates[u] = maxArg[u][mapStates[parent[u]]]
	}
	mapAssign := make(map[string]int, d)
	for i, name := range vars {
		mapAssign[name] = mapStates[i]
	}

	// Cross-verify Sum-Product posteriors and Max-Product MAP probability against brute-force enumeration of pTreeJoint
	bfMarg := make([][]float64, d)
	for i := 0; i < d; i++ {
		bfMarg[i] = make([]float64, req.Cardinalities[i])
	}
	var bfEvProb, bfMaxProb float64
	for idx, pt := range pTreeJoint {
		asgn := indexToAssign(idx, req.Cardinalities)
		consistent := true
		for i := 0; i < d; i++ {
			if evByIdx[i] != -1 && asgn[i] != evByIdx[i] {
				consistent = false
				break
			}
		}
		if !consistent {
			continue
		}
		bfEvProb += pt
		if pt > bfMaxProb {
			bfMaxProb = pt
		}
		for i := 0; i < d; i++ {
			bfMarg[i][asgn[i]] += pt
		}
	}
	maxMargErr := math.Abs(evProb - bfEvProb)
	for i := 0; i < d; i++ {
		bel := postMarg[vars[i]]
		for vi := 0; vi < req.Cardinalities[i]; vi++ {
			diff := math.Abs(bel[vi] - bfMarg[i][vi]/bfEvProb)
			if diff > maxMargErr {
				maxMargErr = diff
			}
		}
	}
	mapMatchOK := math.Abs(bestRootVal-bfMaxProb) <= 1e-12
	pearlOK := maxMargErr <= 1e-12 && mapMatchOK

	return LearnResult{
		NumVariables:                         d,
		Variables:                            vars,
		Cardinalities:                        req.Cardinalities,
		SampleCount:                          sampleCount,
		RootIndex:                            root,
		VariableEntropiesNats:                ent1,
		MutualInfoMatrixNats:                 miMat,
		Edges:                                treeEdges,
		TotalTreeMutualInfoNats:              totalTreeMI,
		EmpiricalJointEntropyNats:            jointH,
		DirectKLDivergenceNats:               directKL,
		IdentityKLDivergenceNats:             identityKL,
		CayleyTreesEvaluated:                 cayleyCount,
		SecondBestTreeKLNats:                 secondBestKL,
		Inference: BeliefPropagationResult{
			Evidence:                   req.Evidence,
			EvidenceProbability:        evProb,
			LogEvidenceNats:            math.Log(evProb),
			PosteriorMarginals:         postMarg,
			MAPAssignment:              mapAssign,
			MAPJointProbability:        bestRootVal,
			BruteForceMarginalMaxError: maxMargErr,
			BruteForceMAPMatch:         mapMatchOK,
		},
		MutualInfoNonNegativeVerified:        miNonNegOK,
		SpanningTreeAcyclicConnectedVerified: spanningOK,
		ChowLiuKLDecompositionVerified:       klDecompOK,
		GlobalMinKLCayleyTreeVerified:        cayleyOK,
		ExactPearlBeliefPropagationVerified:  pearlOK,
	}, nil
}

// BuildClinicalDiagnosticTreeBenchmark constructs a 4-variable discrete clinical syndrome dataset
// with ground-truth tree structure Infection -> {Fever, Leukocytosis} and Fever -> Tachycardia,
// conditioned on Evidence{"Leukocytosis": 1, "Tachycardia": 1}.
func BuildClinicalDiagnosticTreeBenchmark() LearnRequest {
	// Ground-truth generative tree:
	// X0 = Infection, X1 = Fever (depends strongly on X0), X2 = Leukocytosis (depends strongly on X0),
	// X3 = Tachycardia (depends strongly on X1).
	patterns := []struct {
		row   []int
		count int
	}{
		{[]int{0, 0, 0, 0}, 62},
		{[]int{0, 0, 0, 1}, 6},
		{[]int{0, 0, 1, 0}, 5},
		{[]int{0, 1, 0, 0}, 3},
		{[]int{0, 1, 0, 1}, 8},
		{[]int{1, 1, 1, 1}, 58},
		{[]int{1, 1, 1, 0}, 9},
		{[]int{1, 1, 0, 1}, 7},
		{[]int{1, 0, 1, 0}, 8},
		{[]int{1, 0, 1, 1}, 2},
	}
	var samples [][]int
	for _, p := range patterns {
		for k := 0; k < p.count; k++ {
			r := make([]int, 4)
			copy(r, p.row)
			samples = append(samples, r)
		}
	}
	return LearnRequest{
		Variables:     []string{"Infection", "Fever", "Leukocytosis", "Tachycardia"},
		Cardinalities: []int{2, 2, 2, 2},
		Samples:       samples,
		LaplaceAlpha:  0.5,
		RootIndex:     0,
		Evidence:      map[string]int{"Leukocytosis": 1, "Tachycardia": 1},
	}
}
