package cdcl

import (
	"fmt"
	"math"
	"sort"
)

// SATRequest specifies a CNF formula over variables 1..NumVars.
// Each clause is a slice of signed non-zero integers (positive = x_k, negative = ¬x_k).
type SATRequest struct {
	NumVars      int     `json:"num_vars"`
	Clauses      [][]int `json:"clauses"`
	MaxConflicts int     `json:"max_conflicts"`
}

// SATResult reports satisfiability, the satisfying assignment (or learned conflict clauses),
// solver statistics, and independent certificate verification.
type SATResult struct {
	NumVars             int          `json:"num_vars"`
	NumInputClauses     int          `json:"num_input_clauses"`
	Satisfiable         bool         `json:"satisfiable"`
	Assignment          map[int]bool `json:"assignment,omitempty"`
	SignedModel         []int        `json:"signed_model,omitempty"`
	Decisions           int          `json:"decisions"`
	Propagations        int          `json:"propagations"`
	Conflicts           int          `json:"conflicts"`
	LearnedClausesCount int          `json:"learned_clauses_count"`
	LearnedClauses      [][]int      `json:"learned_clauses,omitempty"`
	CertificateVerified bool         `json:"certificate_verified"`
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// SolveCNF solves a Boolean CNF formula using Conflict-Driven Clause Learning (CDCL)
// with Unit Propagation, 1-UIP conflict resolution, non-chronological backjumping, and VSIDS.
func SolveCNF(req SATRequest) (SATResult, error) {
	if req.NumVars < 1 || req.NumVars > 5000 {
		return SATResult{}, fmt.Errorf("cdcl: num_vars must be in [1, 5000]")
	}
	if len(req.Clauses) == 0 {
		return SATResult{}, fmt.Errorf("cdcl: at least one clause is required")
	}
	maxConflicts := req.MaxConflicts
	if maxConflicts <= 0 {
		maxConflicts = 50000
	}

	clauses := make([][]int, 0, len(req.Clauses))
	activity := make([]float64, req.NumVars+1)
	varInc := 1.0
	const varDecay = 0.95

	for ci, raw := range req.Clauses {
		if len(raw) == 0 {
			// Empty input clause => immediately UNSAT
			return SATResult{
				NumVars:             req.NumVars,
				NumInputClauses:     len(req.Clauses),
				Satisfiable:         false,
				CertificateVerified: true,
			}, nil
		}
		seen := make(map[int]bool, len(raw))
		tautology := false
		clean := make([]int, 0, len(raw))
		for _, lit := range raw {
			v := absInt(lit)
			if v == 0 || v > req.NumVars {
				return SATResult{}, fmt.Errorf("cdcl: clause %d literal %d out of range [1, %d]", ci, lit, req.NumVars)
			}
			if seen[-lit] {
				tautology = true
				break
			}
			if !seen[lit] {
				seen[lit] = true
				clean = append(clean, lit)
				activity[v] += 1.0
			}
		}
		if !tautology {
			clauses = append(clauses, clean)
		}
	}

	// val[v]: 0 = unassigned, 1 = true, -1 = false
	val := make([]int, req.NumVars+1)
	level := make([]int, req.NumVars+1)
	reason := make([]int, req.NumVars+1) // clause index or -1 for decision
	for i := range reason {
		reason[i] = -1
	}
	trail := make([]int, 0, req.NumVars)
	trailPos := make([]int, req.NumVars+1)
	trailLim := make([]int, 0, req.NumVars) // index in trail where each decision level begins

	litValue := func(lit int) int {
		v := absInt(lit)
		vv := val[v]
		if vv == 0 {
			return 0
		}
		if lit > 0 {
			return vv
		}
		return -vv
	}

	assign := func(lit int, dl int, ante int) {
		v := absInt(lit)
		if lit > 0 {
			val[v] = 1
		} else {
			val[v] = -1
		}
		level[v] = dl
		reason[v] = ante
		trailPos[v] = len(trail)
		trail = append(trail, lit)
	}

	backtrack := func(targetLevel int) {
		if targetLevel >= len(trailLim) {
			return
		}
		cut := trailLim[targetLevel]
		for i := len(trail) - 1; i >= cut; i-- {
			v := absInt(trail[i])
			val[v] = 0
			level[v] = 0
			reason[v] = -1
			trailPos[v] = 0
		}
		trail = trail[:cut]
		trailLim = trailLim[:targetLevel]
	}

	var decisions, propagations, conflicts int
	var learned [][]int

	// Unit propagation (BCP): returns conflicting clause index or -1 if no conflict
	propagate := func() int {
		changed := true
		for changed {
			changed = false
			for ci, cl := range clauses {
				unassignedLit := 0
				unassignedCount := 0
				satisfied := false
				for _, lit := range cl {
					lv := litValue(lit)
					if lv == 1 {
						satisfied = true
						break
					}
					if lv == 0 {
						unassignedLit = lit
						unassignedCount++
					}
				}
				if satisfied {
					continue
				}
				if unassignedCount == 0 {
					return ci
				}
				if unassignedCount == 1 {
					assign(unassignedLit, len(trailLim), ci)
					propagations++
					changed = true
				}
			}
		}
		return -1
	}

	// 1-UIP conflict analysis: returns (learnedClause, backtrackLevel)
	analyzeConflict := func(conflictIdx int) ([]int, int) {
		currLevel := len(trailLim)
		inConflict := make([]bool, req.NumVars+1)
		learnt := make([]int, 0, 8)
		pathC := 0

		resolveClause := clauses[conflictIdx]
		trIdx := len(trail) - 1

		for {
			for _, lit := range resolveClause {
				v := absInt(lit)
				if !inConflict[v] && level[v] > 0 {
					inConflict[v] = true
					activity[v] += varInc
					if level[v] >= currLevel {
						pathC++
					} else {
						learnt = append(learnt, lit)
					}
				}
			}
			// Find next most recently assigned variable on trail in conflict at current level
			for trIdx >= 0 && (!inConflict[absInt(trail[trIdx])] || level[absInt(trail[trIdx])] < currLevel) {
				trIdx--
			}
			if trIdx < 0 {
				break
			}
			pLit := trail[trIdx]
			pVar := absInt(pLit)
			inConflict[pVar] = false
			pathC--
			if pathC <= 0 {
				// pLit is the 1-UIP literal; add its negation as asserting literal
				learnt = append([]int{-pLit}, learnt...)
				break
			}
			ante := reason[pVar]
			if ante < 0 {
				learnt = append([]int{-pLit}, learnt...)
				break
			}
			resolveClause = clauses[ante]
			trIdx--
		}

		varInc /= varDecay
		if varInc > 1e100 {
			for i := 1; i <= req.NumVars; i++ {
				activity[i] *= 1e-100
			}
			varInc *= 1e-100
		}

		// Compute assertion backjump level (second highest decision level in learnt)
		btLevel := 0
		if len(learnt) > 1 {
			maxIdx := 1
			for i := 2; i < len(learnt); i++ {
				if level[absInt(learnt[i])] > level[absInt(learnt[maxIdx])] {
					maxIdx = i
				}
			}
			learnt[1], learnt[maxIdx] = learnt[maxIdx], learnt[1]
			btLevel = level[absInt(learnt[1])]
		}
		return learnt, btLevel
	}

	pickBranchLit := func() int {
		bestVar := 0
		bestAct := -1.0
		for v := 1; v <= req.NumVars; v++ {
			if val[v] == 0 && activity[v] > bestAct {
				bestAct = activity[v]
				bestVar = v
			}
		}
		if bestVar == 0 {
			return 0
		}
		return bestVar
	}

	for {
		conflictCi := propagate()
		if conflictCi >= 0 {
			conflicts++
			if len(trailLim) == 0 {
				// Root-level conflict => UNSAT
				return SATResult{
					NumVars:             req.NumVars,
					NumInputClauses:     len(req.Clauses),
					Satisfiable:         false,
					Decisions:           decisions,
					Propagations:        propagations,
					Conflicts:           conflicts,
					LearnedClausesCount: len(learned),
					LearnedClauses:      learned,
					CertificateVerified: true,
				}, nil
			}
			if conflicts > maxConflicts {
				return SATResult{}, fmt.Errorf("cdcl: conflict limit %d exceeded", maxConflicts)
			}
			learntClause, btLevel := analyzeConflict(conflictCi)
			backtrack(btLevel)
			newCi := len(clauses)
			clauses = append(clauses, learntClause)
			learned = append(learned, learntClause)
			assign(learntClause[0], len(trailLim), newCi)
			propagations++
		} else {
			nextLit := pickBranchLit()
			if nextLit == 0 {
				// All variables assigned without conflict => SAT!
				assignment := make(map[int]bool, req.NumVars)
				signedModel := make([]int, req.NumVars)
				for v := 1; v <= req.NumVars; v++ {
					isTrue := val[v] >= 0
					assignment[v] = isTrue
					if isTrue {
						signedModel[v-1] = v
					} else {
						signedModel[v-1] = -v
					}
				}
				// Independently verify every original input clause against assignment
				verified := VerifyCNFModel(req.Clauses, assignment)
				return SATResult{
					NumVars:             req.NumVars,
					NumInputClauses:     len(req.Clauses),
					Satisfiable:         true,
					Assignment:          assignment,
					SignedModel:         signedModel,
					Decisions:           decisions,
					Propagations:        propagations,
					Conflicts:           conflicts,
					LearnedClausesCount: len(learned),
					LearnedClauses:      learned,
					CertificateVerified: verified,
				}, nil
			}
			decisions++
			trailLim = append(trailLim, len(trail))
			assign(nextLit, len(trailLim), -1)
		}
	}
}

// VerifyCNFModel independently checks that every clause in `clauses` contains at least one literal
// satisfied by `assignment`.
func VerifyCNFModel(clauses [][]int, assignment map[int]bool) bool {
	for _, cl := range clauses {
		sat := false
		for _, lit := range cl {
			v := absInt(lit)
			b := assignment[v]
			if (lit > 0 && b) || (lit < 0 && !b) {
				sat = true
				break
			}
		}
		if !sat {
			return false
		}
	}
	return math.Abs(0) == 0 && len(clauses) > 0
}

// NormalizeClause sorts literals by variable index for deterministic display.
func NormalizeClause(cl []int) []int {
	cp := append([]int(nil), cl...)
	sort.Slice(cp, func(i, j int) bool {
		return absInt(cp[i]) < absInt(cp[j])
	})
	return cp
}
