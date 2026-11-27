package pgm

import (
	"errors"
	"fmt"
	"math"
)

var (
	ErrUnknownVariable = errors.New("pgm: unknown variable or state")
	ErrZeroProbability = errors.New("pgm: inconsistent evidence (zero probability)")
	ErrInvalidHMM      = errors.New("pgm: invalid HMM dimensions or observation index")
)

// ============================================================================
// 1. Discrete Factor Algebra & Bayesian Network Variable Elimination
// ============================================================================

// Variable represents a discrete random variable with named states.
type Variable struct {
	Name   string   `json:"name"`
	States []string `json:"states"`
}

// Factor represents a multi-dimensional table over a scope of discrete variables.
type Factor struct {
	Vars   []string  `json:"vars"`
	Cards  []int     `json:"cards"`
	Values []float64 `json:"values"` // row-major over Vars
}

func computeStrides(cards []int) []int {
	strides := make([]int, len(cards))
	prod := 1
	for i := len(cards) - 1; i >= 0; i-- {
		strides[i] = prod
		prod *= cards[i]
	}
	return strides
}

func indexToAssignment(idx int, cards []int) []int {
	assign := make([]int, len(cards))
	for i := len(cards) - 1; i >= 0; i-- {
		assign[i] = idx % cards[i]
		idx /= cards[i]
	}
	return assign
}

func assignmentToIndex(assign, strides []int) int {
	idx := 0
	for i, a := range assign {
		idx += a * strides[i]
	}
	return idx
}

// FactorRestrict conditions factor f on varName == stateIdx, removing varName from the factor's scope.
func FactorRestrict(f Factor, varName string, stateIdx int) Factor {
	pos := -1
	for i, v := range f.Vars {
		if v == varName {
			pos = i
			break
		}
	}
	if pos == -1 {
		return f
	}
	newVars := make([]string, 0, len(f.Vars)-1)
	newCards := make([]int, 0, len(f.Cards)-1)
	total := 1
	for i := range f.Vars {
		if i == pos {
			continue
		}
		newVars = append(newVars, f.Vars[i])
		newCards = append(newCards, f.Cards[i])
		total *= f.Cards[i]
	}
	newValues := make([]float64, total)
	newStrides := computeStrides(newCards)

	for oldIdx, val := range f.Values {
		assign := indexToAssignment(oldIdx, f.Cards)
		if assign[pos] != stateIdx {
			continue
		}
		subAssign := make([]int, 0, len(newCards))
		for i, a := range assign {
			if i != pos {
				subAssign = append(subAssign, a)
			}
		}
		newIdx := assignmentToIndex(subAssign, newStrides)
		newValues[newIdx] = val
	}
	return Factor{Vars: newVars, Cards: newCards, Values: newValues}
}

// FactorSumOut marginalizes out varName from factor f by summing over all its states.
func FactorSumOut(f Factor, varName string) Factor {
	pos := -1
	for i, v := range f.Vars {
		if v == varName {
			pos = i
			break
		}
	}
	if pos == -1 {
		return f
	}
	newVars := make([]string, 0, len(f.Vars)-1)
	newCards := make([]int, 0, len(f.Cards)-1)
	total := 1
	for i := range f.Vars {
		if i == pos {
			continue
		}
		newVars = append(newVars, f.Vars[i])
		newCards = append(newCards, f.Cards[i])
		total *= f.Cards[i]
	}
	newValues := make([]float64, total)
	newStrides := computeStrides(newCards)

	for oldIdx, val := range f.Values {
		assign := indexToAssignment(oldIdx, f.Cards)
		subAssign := make([]int, 0, len(newCards))
		for i, a := range assign {
			if i != pos {
				subAssign = append(subAssign, a)
			}
		}
		newIdx := assignmentToIndex(subAssign, newStrides)
		newValues[newIdx] += val
	}
	return Factor{Vars: newVars, Cards: newCards, Values: newValues}
}

// FactorProduct computes the pointwise product of factors a and b over the union of their variables.
func FactorProduct(a, b Factor) Factor {
	if len(a.Vars) == 0 {
		scale := 1.0
		if len(a.Values) > 0 {
			scale = a.Values[0]
		}
		out := make([]float64, len(b.Values))
		for i, v := range b.Values {
			out[i] = v * scale
		}
		return Factor{Vars: append([]string(nil), b.Vars...), Cards: append([]int(nil), b.Cards...), Values: out}
	}
	if len(b.Vars) == 0 {
		return FactorProduct(b, a)
	}

	varIndex := make(map[string]int)
	var unionVars []string
	var unionCards []int
	total := 1

	for i, v := range a.Vars {
		varIndex[v] = len(unionVars)
		unionVars = append(unionVars, v)
		unionCards = append(unionCards, a.Cards[i])
		total *= a.Cards[i]
	}
	for i, v := range b.Vars {
		if _, exists := varIndex[v]; !exists {
			varIndex[v] = len(unionVars)
			unionVars = append(unionVars, v)
			unionCards = append(unionCards, b.Cards[i])
			total *= b.Cards[i]
		}
	}

	aMap := make([]int, len(a.Vars))
	for i, v := range a.Vars {
		aMap[i] = varIndex[v]
	}
	bMap := make([]int, len(b.Vars))
	for i, v := range b.Vars {
		bMap[i] = varIndex[v]
	}

	aStrides := computeStrides(a.Cards)
	bStrides := computeStrides(b.Cards)
	values := make([]float64, total)

	aSub := make([]int, len(a.Vars))
	bSub := make([]int, len(b.Vars))

	for idx := 0; idx < total; idx++ {
		uAssign := indexToAssignment(idx, unionCards)
		for i, uPos := range aMap {
			aSub[i] = uAssign[uPos]
		}
		for i, uPos := range bMap {
			bSub[i] = uAssign[uPos]
		}
		ia := assignmentToIndex(aSub, aStrides)
		ib := assignmentToIndex(bSub, bStrides)
		values[idx] = a.Values[ia] * b.Values[ib]
	}

	return Factor{
		Vars:   unionVars,
		Cards:  unionCards,
		Values: values,
	}
}

// FactorNormalize normalizes f so its values sum to 1.0.
func FactorNormalize(f Factor) (Factor, error) {
	sum := 0.0
	for _, v := range f.Values {
		sum += v
	}
	if sum <= 0 {
		return f, ErrZeroProbability
	}
	out := make([]float64, len(f.Values))
	for i, v := range f.Values {
		out[i] = v / sum
	}
	return Factor{Vars: f.Vars, Cards: f.Cards, Values: out}, nil
}

// BayesianNetwork represents a DAG of discrete random variables and their Conditional Probability Tables.
type BayesianNetwork struct {
	vars    map[string]Variable
	varList []string
	factors []Factor
}

// NewBayesianNetwork constructs an empty Bayesian Belief Network.
func NewBayesianNetwork() *BayesianNetwork {
	return &BayesianNetwork{
		vars: make(map[string]Variable),
	}
}

// AddVariable registers a discrete variable and its ordered state names.
func (bn *BayesianNetwork) AddVariable(name string, states []string) {
	bn.vars[name] = Variable{
		Name:   name,
		States: append([]string(nil), states...),
	}
	bn.varList = append(bn.varList, name)
}

// AddFactor adds a CPT factor over scope vars in row-major order.
func (bn *BayesianNetwork) AddFactor(vars []string, values []float64) error {
	cards := make([]int, len(vars))
	expected := 1
	for i, v := range vars {
		meta, ok := bn.vars[v]
		if !ok {
			return fmt.Errorf("%w: %s", ErrUnknownVariable, v)
		}
		cards[i] = len(meta.States)
		expected *= cards[i]
	}
	if len(values) != expected {
		return fmt.Errorf("pgm: factor for %v requires %d values, got %d", vars, expected, len(values))
	}
	bn.factors = append(bn.factors, Factor{
		Vars:   append([]string(nil), vars...),
		Cards:  cards,
		Values: append([]float64(nil), values...),
	})
	return nil
}

func (bn *BayesianNetwork) stateIndex(varName, stateName string) (int, error) {
	v, ok := bn.vars[varName]
	if !ok {
		return -1, fmt.Errorf("%w: %s", ErrUnknownVariable, varName)
	}
	for i, s := range v.States {
		if s == stateName {
			return i, nil
		}
	}
	return -1, fmt.Errorf("%w: %s=%s", ErrUnknownVariable, varName, stateName)
}

// QueryVariableElimination computes the exact posterior distribution P(queryVar | evidence)
// using Judea Pearl / Zhang-Poole Variable Elimination.
func (bn *BayesianNetwork) QueryVariableElimination(queryVar string, evidence map[string]string) (map[string]float64, error) {
	qMeta, ok := bn.vars[queryVar]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnknownVariable, queryVar)
	}

	// 1. Restrict all factors by observed evidence
	active := make([]Factor, len(bn.factors))
	copy(active, bn.factors)
	for evVar, evState := range evidence {
		stIdx, err := bn.stateIndex(evVar, evState)
		if err != nil {
			return nil, err
		}
		for i := range active {
			active[i] = FactorRestrict(active[i], evVar, stIdx)
		}
	}

	// 2. Eliminate all hidden variables (every variable except queryVar and evidence)
	for _, v := range bn.varList {
		if v == queryVar {
			continue
		}
		if _, isEv := evidence[v]; isEv {
			continue
		}
		var withV []Factor
		var withoutV []Factor
		for _, f := range active {
			contains := false
			for _, fv := range f.Vars {
				if fv == v {
					contains = true
					break
				}
			}
			if contains {
				withV = append(withV, f)
			} else {
				withoutV = append(withoutV, f)
			}
		}
		if len(withV) == 0 {
			continue
		}
		prod := withV[0]
		for i := 1; i < len(withV); i++ {
			prod = FactorProduct(prod, withV[i])
		}
		summed := FactorSumOut(prod, v)
		active = append(withoutV, summed)
	}

	// 3. Multiply remaining factors over queryVar and normalize
	if len(active) == 0 {
		return nil, ErrZeroProbability
	}
	finalFactor := active[0]
	for i := 1; i < len(active); i++ {
		finalFactor = FactorProduct(finalFactor, active[i])
	}
	normFactor, err := FactorNormalize(finalFactor)
	if err != nil {
		return nil, err
	}

	dist := make(map[string]float64, len(qMeta.States))
	for i, st := range qMeta.States {
		if i < len(normFactor.Values) {
			dist[st] = normFactor.Values[i]
		}
	}
	return dist, nil
}

// ============================================================================
// 2. Hidden Markov Model (Forward, Log-Viterbi MAP, Forward-Backward Smoothing)
// ============================================================================

// HMM represents a discrete-observation Hidden Markov Model.
type HMM struct {
	NumStates int         `json:"num_states"`
	NumObs    int         `json:"num_obs"`
	Pi        []float64   `json:"pi"`         // [NumStates] initial state distribution
	A         [][]float64 `json:"a"`          // [NumStates][NumStates] transition matrix
	B         [][]float64 `json:"b"`          // [NumStates][NumObs] emission matrix
}

// ForwardProbability computes the exact observation sequence likelihood P(O_{0..T-1} | HMM).
func (h *HMM) ForwardProbability(obs []int) (float64, [][]float64, error) {
	if h.NumStates <= 0 || h.NumObs <= 0 || len(obs) == 0 {
		return 0, nil, ErrInvalidHMM
	}
	tLen := len(obs)
	alpha := make([][]float64, tLen)
	for t := 0; t < tLen; t++ {
		if obs[t] < 0 || obs[t] >= h.NumObs {
			return 0, nil, ErrInvalidHMM
		}
		alpha[t] = make([]float64, h.NumStates)
	}

	for i := 0; i < h.NumStates; i++ {
		alpha[0][i] = h.Pi[i] * h.B[i][obs[0]]
	}
	for t := 1; t < tLen; t++ {
		o := obs[t]
		for j := 0; j < h.NumStates; j++ {
			sum := 0.0
			for i := 0; i < h.NumStates; i++ {
				sum += alpha[t-1][i] * h.A[i][j]
			}
			alpha[t][j] = sum * h.B[j][o]
		}
	}

	total := 0.0
	for i := 0; i < h.NumStates; i++ {
		total += alpha[tLen-1][i]
	}
	return total, alpha, nil
}

// ViterbiDecode computes the Maximum A Posteriori (MAP) hidden state sequence in log-space.
func (h *HMM) ViterbiDecode(obs []int) ([]int, float64, error) {
	if h.NumStates <= 0 || h.NumObs <= 0 || len(obs) == 0 {
		return nil, 0, ErrInvalidHMM
	}
	tLen := len(obs)
	dp := make([][]float64, tLen)
	back := make([][]int, tLen)
	for t := 0; t < tLen; t++ {
		if obs[t] < 0 || obs[t] >= h.NumObs {
			return nil, 0, ErrInvalidHMM
		}
		dp[t] = make([]float64, h.NumStates)
		back[t] = make([]int, h.NumStates)
	}

	safeLog := func(p float64) float64 {
		if p <= 0 {
			return -1e300
		}
		return math.Log(p)
	}

	for i := 0; i < h.NumStates; i++ {
		dp[0][i] = safeLog(h.Pi[i]) + safeLog(h.B[i][obs[0]])
		back[0][i] = 0
	}

	for t := 1; t < tLen; t++ {
		o := obs[t]
		for j := 0; j < h.NumStates; j++ {
			bestVal := math.Inf(-1)
			bestPrev := 0
			for i := 0; i < h.NumStates; i++ {
				cand := dp[t-1][i] + safeLog(h.A[i][j])
				if cand > bestVal {
					bestVal = cand
					bestPrev = i
				}
			}
			dp[t][j] = bestVal + safeLog(h.B[j][o])
			back[t][j] = bestPrev
		}
	}

	bestLastState := 0
	bestLogProb := dp[tLen-1][0]
	for i := 1; i < h.NumStates; i++ {
		if dp[tLen-1][i] > bestLogProb {
			bestLogProb = dp[tLen-1][i]
			bestLastState = i
		}
	}

	path := make([]int, tLen)
	path[tLen-1] = bestLastState
	for t := tLen - 1; t >= 1; t-- {
		path[t-1] = back[t][path[t]]
	}
	return path, bestLogProb, nil
}

// ForwardBackwardPosterior computes smoothed posterior state probabilities gamma[t][i] = P(q_t = i | O, HMM)
// for every time step t = 0..T-1.
func (h *HMM) ForwardBackwardPosterior(obs []int) ([][]float64, float64, error) {
	likelihood, alpha, err := h.ForwardProbability(obs)
	if err != nil {
		return nil, 0, err
	}
	if likelihood <= 0 {
		return nil, 0, ErrZeroProbability
	}
	tLen := len(obs)
	beta := make([][]float64, tLen)
	for t := 0; t < tLen; t++ {
		beta[t] = make([]float64, h.NumStates)
	}
	for i := 0; i < h.NumStates; i++ {
		beta[tLen-1][i] = 1.0
	}
	for t := tLen - 2; t >= 0; t-- {
		oNext := obs[t+1]
		for i := 0; i < h.NumStates; i++ {
			sum := 0.0
			for j := 0; j < h.NumStates; j++ {
				sum += h.A[i][j] * h.B[j][oNext] * beta[t+1][j]
			}
			beta[t][i] = sum
		}
	}

	gamma := make([][]float64, tLen)
	for t := 0; t < tLen; t++ {
		gamma[t] = make([]float64, h.NumStates)
		norm := 0.0
		for i := 0; i < h.NumStates; i++ {
			gamma[t][i] = alpha[t][i] * beta[t][i]
			norm += gamma[t][i]
		}
		if norm > 0 {
			for i := 0; i < h.NumStates; i++ {
				gamma[t][i] /= norm
			}
		}
	}
	return gamma, likelihood, nil
}
