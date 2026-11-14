package causal

import (
	"errors"
	"fmt"
	"math"
	"sort"
)

// ExogenousWorld represents a joint realization U = u of unobserved background factors with prior mass Prob.
type ExogenousWorld struct {
	ID   string             `json:"id"`
	Prob float64            `json:"prob"`
	U    map[string]float64 `json:"u"`
}

// StructuralEquation defines v_i = Func(parents, exogenous) in a Pearl Structural Causal Model (SCM).
type StructuralEquation struct {
	Variable string                                    `json:"variable"`
	Parents  []string                                  `json:"parents,omitempty"`
	Func     func(pa, u map[string]float64) float64    `json:"-"`
}

// StructuralCausalModel represents M = <U, V, F, P(U)> supporting Pearl's Rung 1 (observational),
// Rung 2 (interventional do(X=x)), and Rung 3 (Twin-Network counterfactual Y_{x'} | E=e) queries.
type StructuralCausalModel struct {
	Equations []StructuralEquation `json:"equations"`
	Worlds    []ExogenousWorld     `json:"worlds"`
	topoOrder []int
}

// NewStructuralCausalModel validates acyclicity, normalizes P(U), and computes a topological evaluation order.
func NewStructuralCausalModel(equations []StructuralEquation, worlds []ExogenousWorld) (*StructuralCausalModel, error) {
	if len(equations) == 0 {
		return nil, errors.New("causal: SCM requires at least one structural equation")
	}
	if len(worlds) == 0 {
		return nil, errors.New("causal: SCM requires at least one exogenous world in P(U)")
	}

	idxByVar := make(map[string]int, len(equations))
	for i, eq := range equations {
		if eq.Variable == "" || eq.Func == nil {
			return nil, fmt.Errorf("causal: equation %d missing variable name or structural function", i)
		}
		if _, dup := idxByVar[eq.Variable]; dup {
			return nil, fmt.Errorf("causal: duplicate structural equation for %q", eq.Variable)
		}
		idxByVar[eq.Variable] = i
	}

	inDeg := make([]int, len(equations))
	children := make([][]int, len(equations))
	for i, eq := range equations {
		for _, p := range eq.Parents {
			pIdx, ok := idxByVar[p]
			if !ok {
				return nil, fmt.Errorf("causal: unknown parent variable %q in equation for %q", p, eq.Variable)
			}
			children[pIdx] = append(children[pIdx], i)
			inDeg[i]++
		}
	}

	var queue []int
	for i, d := range inDeg {
		if d == 0 {
			queue = append(queue, i)
		}
	}
	var order []int
	for len(queue) > 0 {
		u := queue[0]
		queue = queue[1:]
		order = append(order, u)
		for _, ch := range children[u] {
			inDeg[ch]--
			if inDeg[ch] == 0 {
				queue = append(queue, ch)
			}
		}
	}
	if len(order) != len(equations) {
		return nil, ErrInvalidCausalGraph
	}

	normWorlds := make([]ExogenousWorld, len(worlds))
	probSum := 0.0
	for i, w := range worlds {
		if w.Prob < 0 || math.IsNaN(w.Prob) || math.IsInf(w.Prob, 0) {
			return nil, fmt.Errorf("causal: invalid exogenous probability %v on world %q", w.Prob, w.ID)
		}
		probSum += w.Prob
		normWorlds[i] = w
	}
	if probSum <= 0 {
		return nil, errors.New("causal: exogenous world probabilities must sum to > 0")
	}
	for i := range normWorlds {
		normWorlds[i].Prob /= probSum
	}

	return &StructuralCausalModel{
		Equations: equations,
		Worlds:    normWorlds,
		topoOrder: order,
	}, nil
}

func (m *StructuralCausalModel) evalWorld(u map[string]float64, interventions map[string]float64) map[string]float64 {
	vals := make(map[string]float64, len(m.Equations))
	for _, idx := range m.topoOrder {
		eq := m.Equations[idx]
		if iv, intervened := interventions[eq.Variable]; intervened {
			vals[eq.Variable] = iv
			continue
		}
		pa := make(map[string]float64, len(eq.Parents))
		for _, p := range eq.Parents {
			pa[p] = vals[p]
		}
		vals[eq.Variable] = eq.Func(pa, u)
	}
	return vals
}

// CounterfactualRequest specifies a Pearl Rung 3 query P(Target_{Intervention} | Evidence):
//   1. Abduction: update P(U) -> P(U | Evidence)
//   2. Action:    mutilate M -> M_{do(Intervention)}
//   3. Prediction: evaluate Target under M_{do(Intervention)} weighted by P(U | Evidence).
type CounterfactualRequest struct {
	Evidence     map[string]float64 `json:"evidence"`
	Intervention map[string]float64 `json:"intervention"`
	Target       string             `json:"target"`
	EvidenceTol  float64            `json:"evidence_tol,omitempty"`
}

// CounterfactualResult reports the Rung 3 counterfactual expectation, discrete outcome distribution,
// and abducted exogenous posterior P(U | Evidence).
type CounterfactualResult struct {
	Target                     string             `json:"target"`
	AbductedEvidenceMass       float64            `json:"abducted_evidence_mass"`
	ExpectedFactual            float64            `json:"expected_factual"`
	ExpectedCounterfactual     float64            `json:"expected_counterfactual"`
	IndividualCausalEffect     float64            `json:"individual_causal_effect"`
	AbductedWorldPosteriors    map[string]float64 `json:"abducted_world_posteriors"`
	CounterfactualOutcomeProbs map[string]float64 `json:"counterfactual_outcome_probs"`
}

// EvaluateCounterfactual executes Pearl's 3-step Twin-Network Abduction-Action-Prediction algorithm.
func (m *StructuralCausalModel) EvaluateCounterfactual(req CounterfactualRequest) (*CounterfactualResult, error) {
	if req.Target == "" {
		return nil, errors.New("causal: counterfactual target variable is required")
	}
	tol := req.EvidenceTol
	if tol <= 0 {
		tol = 1e-9
	}

	type matchedWorld struct {
		id      string
		weight  float64
		factual map[string]float64
		u       map[string]float64
	}
	var matched []matchedWorld
	evidenceMass := 0.0

	// Step 1: Abduction — filter/weight exogenous worlds consistent with observed factual Evidence
	for _, w := range m.Worlds {
		if w.Prob <= 0 {
			continue
		}
		factual := m.evalWorld(w.U, nil)
		consistent := true
		for evVar, evVal := range req.Evidence {
			actual, ok := factual[evVar]
			if !ok || math.Abs(actual-evVal) > tol {
				consistent = false
				break
			}
		}
		if consistent {
			matched = append(matched, matchedWorld{
				id:      w.ID,
				weight:  w.Prob,
				factual: factual,
				u:       w.U,
			})
			evidenceMass += w.Prob
		}
	}
	if evidenceMass <= 0 {
		return nil, errors.New("causal: observed evidence has zero probability under SCM prior P(U)")
	}

	// Steps 2 & 3: Action + Twin-Network Prediction under shared U
	posteriors := make(map[string]float64, len(matched))
	outcomeProbs := make(map[string]float64)
	expFact := 0.0
	expCF := 0.0

	for _, mw := range matched {
		post := mw.weight / evidenceMass
		posteriors[mw.id] += post
		cfVals := m.evalWorld(mw.u, req.Intervention)
		yFact := mw.factual[req.Target]
		yCF := cfVals[req.Target]
		expFact += post * yFact
		expCF += post * yCF
		key := fmt.Sprintf("%.6g", yCF)
		outcomeProbs[key] += post
	}

	return &CounterfactualResult{
		Target:                     req.Target,
		AbductedEvidenceMass:       evidenceMass,
		ExpectedFactual:            expFact,
		ExpectedCounterfactual:     expCF,
		IndividualCausalEffect:     expCF - expFact,
		AbductedWorldPosteriors:    posteriors,
		CounterfactualOutcomeProbs: outcomeProbs,
	}, nil
}

// AdditiveNoiseEquation defines V_i = DetFunc(PA_i) + U_i for continuous unit-level counterfactuals.
type AdditiveNoiseEquation struct {
	Variable string                             `json:"variable"`
	Parents  []string                           `json:"parents,omitempty"`
	DetFunc  func(pa map[string]float64) float64 `json:"-"`
}

// EvaluateAdditiveNoiseCounterfactual abducts exact continuous unit-level residuals
// u_hat_i = observed[V_i] - DetFunc(observed[PA_i]) and predicts counterfactual values under do(intervention).
func EvaluateAdditiveNoiseCounterfactual(eqs []AdditiveNoiseEquation, observed, intervention map[string]float64) (counterfactual map[string]float64, abductedNoise map[string]float64, err error) {
	scmEqs := make([]StructuralEquation, len(eqs))
	abductedNoise = make(map[string]float64, len(eqs))

	for i, ae := range eqs {
		paObs := make(map[string]float64, len(ae.Parents))
		for _, p := range ae.Parents {
			v, ok := observed[p]
			if !ok {
				return nil, nil, fmt.Errorf("causal: missing observed parent %q for %q", p, ae.Variable)
			}
			paObs[p] = v
		}
		vObs, ok := observed[ae.Variable]
		if !ok {
			return nil, nil, fmt.Errorf("causal: missing observed variable %q", ae.Variable)
		}
		uHat := vObs - ae.DetFunc(paObs)
		abductedNoise[ae.Variable] = uHat

		varName := ae.Variable
		detFn := ae.DetFunc
		scmEqs[i] = StructuralEquation{
			Variable: varName,
			Parents:  ae.Parents,
			Func: func(pa, u map[string]float64) float64 {
				return detFn(pa) + u[varName]
			},
		}
	}

	scm, err := NewStructuralCausalModel(scmEqs, []ExogenousWorld{{ID: "unit", Prob: 1.0, U: abductedNoise}})
	if err != nil {
		return nil, nil, err
	}
	return scm.evalWorld(abductedNoise, intervention), abductedNoise, nil
}

// CausationProbabilities reports Pearl's Probabilities of Causation for binary X, Y in {0, 1}:
//   - PN  = P(Y_{X=0} = 0 | X = 1, Y = 1) (Probability of Necessity / "but-for")
//   - PS  = P(Y_{X=1} = 1 | X = 0, Y = 0) (Probability of Sufficiency)
//   - PNS = P(Y_{X=1} = 1, Y_{X=0} = 0)    (Probability of Necessity and Sufficiency)
type CausationProbabilities struct {
	ExactPN  float64    `json:"exact_pn,omitempty"`
	ExactPS  float64    `json:"exact_ps,omitempty"`
	ExactPNS float64    `json:"exact_pns,omitempty"`
	PNBounds [2]float64 `json:"pn_bounds"`
	PSBounds [2]float64 `json:"ps_bounds"`
	PNSBounds [2]float64 `json:"pns_bounds"`
	MonotonicPN  float64 `json:"monotonic_pn"`
	MonotonicPS  float64 `json:"monotonic_ps"`
	MonotonicPNS float64 `json:"monotonic_pns"`
}

// ComputeProbabilitiesOfCausation computes exact PN, PS, and PNS from a binary StructuralCausalModel,
// alongside Tian-Pearl (2000) nonparametric sharp bounds from the induced observational & interventional marginals.
func (m *StructuralCausalModel) ComputeProbabilitiesOfCausation(treatment, outcome string) (*CausationProbabilities, error) {
	var pX1Y1, pX1Y0, pX0Y1, pX0Y0 float64
	var pY1DoX1, pY1DoX0 float64
	var pX1Y1AndY0Eq0, pX0Y0AndY1Eq1, pPNS float64

	for _, w := range m.Worlds {
		obs := m.evalWorld(w.U, nil)
		do1 := m.evalWorld(w.U, map[string]float64{treatment: 1})
		do0 := m.evalWorld(w.U, map[string]float64{treatment: 0})

		x := math.Round(obs[treatment])
		y := math.Round(obs[outcome])
		y1 := math.Round(do1[outcome])
		y0 := math.Round(do0[outcome])

		if x == 1 && y == 1 {
			pX1Y1 += w.Prob
			if y0 == 0 {
				pX1Y1AndY0Eq0 += w.Prob
			}
		} else if x == 1 && y == 0 {
			pX1Y0 += w.Prob
		} else if x == 0 && y == 1 {
			pX0Y1 += w.Prob
		} else {
			pX0Y0 += w.Prob
			if y1 == 1 {
				pX0Y0AndY1Eq1 += w.Prob
			}
		}
		if y1 == 1 {
			pY1DoX1 += w.Prob
		}
		if y0 == 1 {
			pY1DoX0 += w.Prob
		}
		if y1 == 1 && y0 == 0 {
			pPNS += w.Prob
		}
	}

	bounds, err := BoundProbabilitiesOfCausation(pX1Y1, pX1Y0, pX0Y1, pX0Y0, pY1DoX1, pY1DoX0)
	if err != nil {
		return nil, err
	}
	if pX1Y1 > 1e-12 {
		bounds.ExactPN = pX1Y1AndY0Eq0 / pX1Y1
	}
	if pX0Y0 > 1e-12 {
		bounds.ExactPS = pX0Y0AndY1Eq1 / pX0Y0
	}
	bounds.ExactPNS = pPNS
	return bounds, nil
}

// BoundProbabilitiesOfCausation computes Tian & Pearl's (2000) sharp nonparametric bounds on PNS, PN, and PS
// from combined observational probabilities P(X, Y) and experimental probabilities P(Y=1 | do(X=1)), P(Y=1 | do(X=0)),
// plus exact point-identified values under Monotonicity (Y_{X=1} >= Y_{X=0}).
func BoundProbabilitiesOfCausation(pX1Y1, pX1Y0, pX0Y1, pX0Y0, pY1DoX1, pY1DoX0 float64) (*CausationProbabilities, error) {
	sumObs := pX1Y1 + pX1Y0 + pX0Y1 + pX0Y0
	if math.Abs(sumObs-1.0) > 1e-6 {
		return nil, fmt.Errorf("causal: observational joint P(X,Y) must sum to 1 (got %.6f)", sumObs)
	}
	pY0DoX0 := 1.0 - pY1DoX0
	pY1 := pX1Y1 + pX0Y1

	// Tian-Pearl (2000) Theorems 1-3 sharp bounds:
	pnsLow := math.Max(0, math.Max(pY1DoX1-pY1DoX0, math.Max(pY1-pY1DoX0, pY1DoX1-pY1)))
	pnsHigh := math.Min(pY1DoX1, math.Min(pY0DoX0, math.Min(pX1Y1+pX0Y0, pY1DoX1-pY1DoX0+pX1Y0+pX0Y1)))
	pnsLow = clamp01(pnsLow)
	pnsHigh = clamp01(math.Max(pnsLow, pnsHigh))

	var pnLow, pnHigh, monoPN float64
	if pX1Y1 > 1e-12 {
		pnLow = clamp01(math.Max(0, math.Max(pX1Y1+pX0Y1-pY1DoX0, pY1DoX1-pY1DoX0-pX0Y0)) / pX1Y1)
		// Recall: P(X=1, Y=1, Y_0=0) = P(X=1, Y=1) - P(X=1, Y_1=1, Y_0=1); upper bound min(pX1Y1, pY0DoX0 - pX0Y0)
		pnHigh = clamp01(math.Max(pnLow*pX1Y1, math.Min(pX1Y1, pY0DoX0-pX0Y0)) / pX1Y1)
		// Under Monotonicity (Y_1 >= Y_0), PN = (P(Y=1) - P(Y_0=1)) / P(X=1, Y=1)
		monoPN = clamp01((pY1 - pY1DoX0) / pX1Y1)
	}

	var psLow, psHigh, monoPS float64
	if pX0Y0 > 1e-12 {
		pY0 := pX1Y0 + pX0Y0
		psLow = clamp01(math.Max(0, math.Max(pY1DoX1-pY1, pY1DoX1-pY1DoX0-pX1Y1)) / pX0Y0)
		psHigh = clamp01(math.Max(psLow*pX0Y0, math.Min(pX0Y0, pY1DoX1-pX1Y1)) / pX0Y0)
		// Under Monotonicity, PS = (P(Y_1=1) - P(Y=1)) / P(X=0, Y=0)
		_ = pY0
		monoPS = clamp01((pY1DoX1 - pY1) / pX0Y0)
	}

	monoPNS := clamp01(pY1DoX1 - pY1DoX0)
	return &CausationProbabilities{
		PNBounds:     [2]float64{pnLow, pnHigh},
		PSBounds:     [2]float64{psLow, psHigh},
		PNSBounds:    [2]float64{pnsLow, pnsHigh},
		MonotonicPN:  monoPN,
		MonotonicPS:  monoPS,
		MonotonicPNS: monoPNS,
	}, nil
}

func clamp01(x float64) float64 {
	if x < 0 {
		return 0
	}
	if x > 1 {
		return 1
	}
	return x
}

// --- Spirtes-Glymour-Scheines PC Causal Structure Discovery (Skeleton + Colliders + Meek R1-R3) ---

// PCDiscoveryResult reports the Partially Directed Acyclic Graph (CPDAG) learned by the PC algorithm.
type PCDiscoveryResult struct {
	Variables       []string            `json:"variables"`
	DirectedEdges   [][2]string         `json:"directed_edges"`
	UndirectedEdges [][2]string         `json:"undirected_edges"`
	VStructures     [][3]string         `json:"v_structures"`
	SeparatingSets  map[string][]string `json:"separating_sets"`
}

// DiscoverPCCPDAG runs the Spirtes-Glymour-Scheines PC algorithm on continuous N x p observations
// using Fisher's z-transformed partial correlations and Meek's orientation closure rules.
func DiscoverPCCPDAG(variables []string, data [][]float64, alpha float64) (*PCDiscoveryResult, error) {
	p := len(variables)
	n := len(data)
	if p < 2 || n < p+5 {
		return nil, errors.New("causal: PC discovery requires p >= 2 variables and N >= p + 5 samples")
	}
	for _, row := range data {
		if len(row) != p {
			return nil, errors.New("causal: inconsistent row width in PC dataset")
		}
	}
	if alpha <= 0 || alpha >= 1 {
		alpha = 0.05
	}
	zCrit := invNormalTwoSided(alpha)

	// Standardize columns and compute p x p sample correlation matrix R
	means := make([]float64, p)
	stds := make([]float64, p)
	for _, row := range data {
		for j := 0; j < p; j++ {
			means[j] += row[j]
		}
	}
	for j := 0; j < p; j++ {
		means[j] /= float64(n)
	}
	for _, row := range data {
		for j := 0; j < p; j++ {
			d := row[j] - means[j]
			stds[j] += d * d
		}
	}
	for j := 0; j < p; j++ {
		stds[j] = math.Sqrt(math.Max(stds[j]/float64(n-1), 1e-18))
	}

	corr := make([][]float64, p)
	for i := 0; i < p; i++ {
		corr[i] = make([]float64, p)
		corr[i][i] = 1.0
	}
	for i := 0; i < p; i++ {
		for j := i + 1; j < p; j++ {
			s := 0.0
			for r := 0; r < n; r++ {
				s += ((data[r][i] - means[i]) / stds[i]) * ((data[r][j] - means[j]) / stds[j])
			}
			c := math.Max(-0.999999, math.Min(0.999999, s/float64(n-1)))
			corr[i][j] = c
			corr[j][i] = c
		}
	}

	// Start with complete undirected adjacency matrix
	adj := make([][]bool, p)
	for i := 0; i < p; i++ {
		adj[i] = make([]bool, p)
		for j := 0; j < p; j++ {
			if i != j {
				adj[i][j] = true
			}
		}
	}
	sepSet := make(map[[2]int][]int)

	// Stage 1: Skeleton pruning by increasing conditioning set size l = 0, 1, 2, ...
	for l := 0; l < p-1; l++ {
		anyEligible := false
		// Snapshot adjacency for stable order-independent conditioning neighbor lookup at level l
		snap := make([][]bool, p)
		for i := 0; i < p; i++ {
			snap[i] = append([]bool(nil), adj[i]...)
		}

		for i := 0; i < p; i++ {
			for j := i + 1; j < p; j++ {
				if !adj[i][j] {
					continue
				}
				var nbrs []int
				for k := 0; k < p; k++ {
					if k != i && k != j && (snap[i][k] || snap[j][k]) {
						nbrs = append(nbrs, k)
					}
				}
				// Collect neighbors of i excluding j
				var nbrsI []int
				for k := 0; k < p; k++ {
					if k != i && k != j && snap[i][k] {
						nbrsI = append(nbrsI, k)
					}
				}
				var nbrsJ []int
				for k := 0; k < p; k++ {
					if k != i && k != j && snap[j][k] {
						nbrsJ = append(nbrsJ, k)
					}
				}
				if len(nbrsI) < l && len(nbrsJ) < l {
					continue
				}
				anyEligible = true

				testSubsets := func(pool []int) ([]int, bool) {
					if len(pool) < l {
						return nil, false
					}
					var found []int
					var walk func(start int, cur []int) bool
					walk = func(start int, cur []int) bool {
						if len(cur) == l {
							zStat := fisherPartialZ(corr, n, i, j, cur)
							if math.Abs(zStat) <= zCrit {
								found = append([]int(nil), cur...)
								return true
							}
							return false
						}
						for idx := start; idx <= len(pool)-(l-len(cur)); idx++ {
							if walk(idx+1, append(cur, pool[idx])) {
								return true
							}
						}
						return false
					}
					ok := walk(0, nil)
					return found, ok
				}

				if s, ok := testSubsets(nbrsI); ok {
					adj[i][j], adj[j][i] = false, false
					sepSet[[2]int{i, j}] = s
					sepSet[[2]int{j, i}] = s
				} else if s, ok := testSubsets(nbrsJ); ok {
					adj[i][j], adj[j][i] = false, false
					sepSet[[2]int{i, j}] = s
					sepSet[[2]int{j, i}] = s
				}
				_ = nbrs
			}
		}
		if !anyEligible {
			break
		}
	}

	// Represent CPDAG: dir[u][v] = true means u -> v; if both dir[u][v] and dir[v][u] are true, edge u - v is undirected!
	dir := make([][]bool, p)
	for i := 0; i < p; i++ {
		dir[i] = make([]bool, p)
		for j := 0; j < p; j++ {
			dir[i][j] = adj[i][j]
		}
	}
	isUndir := func(u, v int) bool { return dir[u][v] && dir[v][u] }
	isDir := func(u, v int) bool { return dir[u][v] && !dir[v][u] }
	orient := func(u, v int) {
		dir[u][v] = true
		dir[v][u] = false
	}

	// Stage 2: Orient unshielded colliders (v-structures) i -> k <- j when !adj[i][j] and k not in Sep(i, j)
	var vStructs [][3]string
	for i := 0; i < p; i++ {
		for j := i + 1; j < p; j++ {
			if adj[i][j] {
				continue
			}
			sep := sepSet[[2]int{i, j}]
			inSep := func(k int) bool {
				for _, s := range sep {
					if s == k {
						return true
					}
				}
				return false
			}
			for k := 0; k < p; k++ {
				if k == i || k == j {
					continue
				}
				if adj[i][k] && adj[j][k] && !inSep(k) {
					// Orient i -> k <- j
					dir[k][i] = false
					dir[k][j] = false
					dir[i][k] = true
					dir[j][k] = true
					vStructs = append(vStructs, [3]string{variables[i], variables[k], variables[j]})
				}
			}
		}
	}

	// Stage 3: Meek's Orientation Rules R1, R2, R3 until fixed point
	for {
		changed := false
		for a := 0; a < p; a++ {
			for b := 0; b < p; b++ {
				if !isUndir(a, b) {
					continue
				}
				// R1: exists c -> a such that c and b are non-adjacent => orient a -> b (avoid creating new collider!)
				r1 := false
				for c := 0; c < p; c++ {
					if c != a && c != b && isDir(c, a) && !adj[c][b] {
						r1 = true
						break
					}
				}
				// R2: exists c such that a -> c and c -> b => orient a -> b (avoid directed cycle!)
				r2 := false
				if !r1 {
					for c := 0; c < p; c++ {
						if c != a && c != b && isDir(a, c) && isDir(c, b) {
							r2 = true
							break
						}
					}
				}
				// R3: exists c, d non-adjacent with a - c, a - d, c -> b, d -> b => orient a -> b
				r3 := false
				if !r1 && !r2 {
					for c := 0; c < p && !r3; c++ {
						if c == a || c == b || !isUndir(a, c) || !isDir(c, b) {
							continue
						}
						for d := c + 1; d < p; d++ {
							if d == a || d == b || adj[c][d] {
								continue
							}
							if isUndir(a, d) && isDir(d, b) {
								r3 = true
								break
							}
						}
					}
				}
				if r1 || r2 || r3 {
					orient(a, b)
					changed = true
				}
			}
		}
		if !changed {
			break
		}
	}

	var dirEdges [][2]string
	var undirEdges [][2]string
	for i := 0; i < p; i++ {
		for j := 0; j < p; j++ {
			if isDir(i, j) {
				dirEdges = append(dirEdges, [2]string{variables[i], variables[j]})
			} else if i < j && isUndir(i, j) {
				undirEdges = append(undirEdges, [2]string{variables[i], variables[j]})
			}
		}
	}

	sepOut := make(map[string][]string)
	for i := 0; i < p; i++ {
		for j := i + 1; j < p; j++ {
			if s, ok := sepSet[[2]int{i, j}]; ok {
				names := make([]string, len(s))
				for idx, v := range s {
					names[idx] = variables[v]
				}
				sort.Strings(names)
				sepOut[variables[i]+"||"+variables[j]] = names
			}
		}
	}

	return &PCDiscoveryResult{
		Variables:       variables,
		DirectedEdges:   dirEdges,
		UndirectedEdges: undirEdges,
		VStructures:     vStructs,
		SeparatingSets:  sepOut,
	}, nil
}

func fisherPartialZ(corr [][]float64, n, i, j int, cond []int) float64 {
	var rPartial float64
	if len(cond) == 0 {
		rPartial = corr[i][j]
	} else {
		m := 2 + len(cond)
		idxs := make([]int, m)
		idxs[0] = i
		idxs[1] = j
		copy(idxs[2:], cond)

		sub := make([][]float64, m)
		for a := 0; a < m; a++ {
			sub[a] = make([]float64, m)
			for b := 0; b < m; b++ {
				sub[a][b] = corr[idxs[a]][idxs[b]]
			}
			sub[a][a] += 1e-10 // tiny ridge for numerical invertibility
		}
		inv := invertSmallSPD(sub)
		denom := math.Sqrt(math.Max(inv[0][0]*inv[1][1], 1e-24))
		rPartial = -inv[0][1] / denom
	}
	rPartial = math.Max(-0.999999, math.Min(0.999999, rPartial))
	dof := math.Max(1.0, float64(n-len(cond)-3))
	return 0.5 * math.Log((1.0+rPartial)/(1.0-rPartial)) * math.Sqrt(dof)
}

func invertSmallSPD(a [][]float64) [][]float64 {
	m := len(a)
	aug := make([][]float64, m)
	for i := 0; i < m; i++ {
		aug[i] = make([]float64, 2*m)
		copy(aug[i][:m], a[i])
		aug[i][m+i] = 1.0
	}
	for col := 0; col < m; col++ {
		piv := col
		for r := col + 1; r < m; r++ {
			if math.Abs(aug[r][col]) > math.Abs(aug[piv][col]) {
				piv = r
			}
		}
		aug[col], aug[piv] = aug[piv], aug[col]
		div := aug[col][col]
		if math.Abs(div) < 1e-18 {
			div = 1e-18
		}
		for c := 0; c < 2*m; c++ {
			aug[col][c] /= div
		}
		for r := 0; r < m; r++ {
			if r == col {
				continue
			}
			f := aug[r][col]
			if f == 0 {
				continue
			}
			for c := 0; c < 2*m; c++ {
				aug[r][c] -= f * aug[col][c]
			}
		}
	}
	inv := make([][]float64, m)
	for i := 0; i < m; i++ {
		inv[i] = aug[i][m:]
	}
	return inv
}

func invNormalTwoSided(alpha float64) float64 {
	// Target upper tail alpha/2 => erfc(z / sqrt(2)) == alpha => bisection on [0, 8]
	lo, hi := 0.0, 8.0
	for iter := 0; iter < 64; iter++ {
		mid := 0.5 * (lo + hi)
		tail := math.Erfc(mid / math.Sqrt2)
		if tail > alpha {
			lo = mid
		} else {
			hi = mid
		}
	}
	return 0.5 * (lo + hi)
}

// --- Cinelli & Hazlett (2020) Omitted-Variable Bias Sensitivity & Robustness Value (RV) ---

// SensitivityRequest specifies an estimated treatment effect and hypothetical unobserved confounder R^2 bounds.
type SensitivityRequest struct {
	Estimate       float64 `json:"estimate"`
	StdError       float64 `json:"std_error"`
	DOF            int     `json:"dof"`
	R2TreatConf    float64 `json:"r2_treat_conf"`    // R^2_{D ~ Z | X} in [0, 1)
	R2OutcomeConf  float64 `json:"r2_outcome_conf"`  // R^2_{Y ~ Z | D, X} in [0, 1]
	ReductionQ     float64 `json:"reduction_q"`      // fraction of effect to nullify, default 1.0 (zero out point estimate)
	Alpha          float64 `json:"alpha"`            // significance level for RV_{q, alpha}, default 0.05
}

// SensitivityResult reports Cinelli-Hazlett partial R^2, worst-case omitted-variable bias,
// adjusted causal estimate, and exact Robustness Values RV_q and RV_{q, alpha}.
type SensitivityResult struct {
	TStatistic           float64 `json:"t_statistic"`
	PartialR2YdGivenX    float64 `json:"partial_r2_yd_given_x"`
	 PartialCohenF       float64 `json:"partial_cohen_f"`
	MaxAbsoluteBias      float64 `json:"max_absolute_bias"`
	WorstCaseEstimate    float64 `json:"worst_case_estimate"`
	DirectionPreserved   bool    `json:"direction_preserved"`
	RobustnessValueQ     float64 `json:"robustness_value_q"`
	RobustnessValueAlpha float64 `json:"robustness_value_alpha"`
}

// ComputeOmittedVariableSensitivity computes Cinelli & Hazlett (JRSS-B 2020) omitted-variable
// sensitivity bounds and Robustness Values RV_q and RV_{q, alpha}.
func ComputeOmittedVariableSensitivity(req SensitivityRequest) (*SensitivityResult, error) {
	if req.StdError <= 0 || req.DOF <= 1 {
		return nil, errors.New("causal: sensitivity analysis requires std_error > 0 and dof >= 2")
	}
	if req.R2TreatConf < 0 || req.R2TreatConf >= 1.0 || req.R2OutcomeConf < 0 || req.R2OutcomeConf > 1.0 {
		return nil, errors.New("causal: confounder partial R^2 values must satisfy 0 <= R2TreatConf < 1 and 0 <= R2OutcomeConf <= 1")
	}
	q := req.ReductionQ
	if q <= 0 {
		q = 1.0
	}
	alpha := req.Alpha
	if alpha <= 0 || alpha >= 1 {
		alpha = 0.05
	}

	tStat := req.Estimate / req.StdError
	df := float64(req.DOF)
	r2YD := (tStat * tStat) / (tStat*tStat + df)
	fYD := math.Abs(tStat) / math.Sqrt(df)

	// Cinelli-Hazlett Eq. (11) & (13):
	bf := math.Sqrt((req.R2OutcomeConf * req.R2TreatConf) / (1.0 - req.R2TreatConf))
	seFactor := math.Sqrt((1.0 - req.R2OutcomeConf) / (1.0 - req.R2TreatConf) * (df / (df - 1.0)))
	_ = seFactor
	maxBias := req.StdError * math.Sqrt(df) * bf

	var worstEst float64
	if req.Estimate >= 0 {
		worstEst = req.Estimate - maxBias
	} else {
		worstEst = req.Estimate + maxBias
	}
	dirPreserved := (req.Estimate >= 0 && worstEst > 0) || (req.Estimate < 0 && worstEst < 0)

	// Exact RV_q = 0.5 * (sqrt(f_q^4 + 4 f_q^2) - f_q^2)
	fq := q * fYD
	fq2 := fq * fq
	rvQ := 0.5 * (math.Sqrt(fq2*fq2+4.0*fq2) - fq2)

	// RV_{q, alpha}: accounts for critical threshold |t_{alpha/2}| / sqrt(df - 1)
	zCrit := invNormalTwoSided(alpha)
	fCrit := zCrit / math.Sqrt(df-1.0)
	fQA := fq - fCrit
	var rvAlpha float64
	if fQA > 0 {
		fqa2 := fQA * fQA
		rvAlpha = 0.5 * (math.Sqrt(fqa2*fqa2+4.0*fqa2) - fqa2)
	}

	return &SensitivityResult{
		TStatistic:           tStat,
		PartialR2YdGivenX:    r2YD,
		PartialCohenF:        fYD,
		MaxAbsoluteBias:      maxBias,
		WorstCaseEstimate:    worstEst,
		DirectionPreserved:   dirPreserved,
		RobustnessValueQ:     rvQ,
		RobustnessValueAlpha: rvAlpha,
	}, nil
}
