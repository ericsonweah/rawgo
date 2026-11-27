package solver

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

var (
	ErrInfeasible = errors.New("solver: problem is infeasible")
	ErrUnbounded  = errors.New("solver: objective is unbounded")
)

// ============================================================================
// 1. Two-Phase Simplex LP & Branch-and-Bound Mixed-Integer Linear Programming
// ============================================================================

// ConstraintOp defines the relation of a linear constraint.
type ConstraintOp string

const (
	OpLE ConstraintOp = "<="
	OpGE ConstraintOp = ">="
	OpEQ ConstraintOp = "=="
)

// LinearConstraint represents sum_i (Coeffs[i] * x_i) Op RHS, with x_i >= 0.
type LinearConstraint struct {
	Coeffs []float64    `json:"coeffs"`
	Op     ConstraintOp `json:"op"`
	RHS    float64      `json:"rhs"`
}

// LPModel defines a Linear or Mixed-Integer Linear Programming optimization model with x_i >= 0.
type LPModel struct {
	NumVars     int                `json:"num_vars"`
	Objective   []float64          `json:"objective"`
	Maximize    bool               `json:"maximize"`
	Constraints []LinearConstraint `json:"constraints"`
	IntegerVars []int              `json:"integer_vars,omitempty"` // 0-based variable indices restricted to Z+
}

// LPSolution reports the optimal variable assignment and objective value.
type LPSolution struct {
	Optimal        bool      `json:"optimal"`
	ObjectiveValue float64   `json:"objective_value"`
	Variables      []float64 `json:"variables"`
	Iterations     int       `json:"iterations"`
}

const eps = 1e-8

// SolveLP solves a continuous Linear Programming model using the Two-Phase Simplex tableau algorithm.
func SolveLP(model LPModel) (LPSolution, error) {
	n := model.NumVars
	if n <= 0 || len(model.Objective) != n {
		return LPSolution{}, ErrInfeasible
	}

	// Normalize constraints so RHS >= 0
	type normCon struct {
		coeffs []float64
		op     ConstraintOp
		rhs    float64
	}
	norm := make([]normCon, 0, len(model.Constraints))
	numSlacks := 0
	numArtificial := 0

	for _, c := range model.Constraints {
		if len(c.Coeffs) != n {
			return LPSolution{}, ErrInfeasible
		}
		cf := make([]float64, n)
		copy(cf, c.Coeffs)
		op := c.Op
		rhs := c.RHS
		if rhs < 0 {
			rhs = -rhs
			for i := range cf {
				cf[i] = -cf[i]
			}
			switch op {
			case OpLE:
				op = OpGE
			case OpGE:
				op = OpLE
			}
		}
		switch op {
		case OpLE:
			numSlacks++
		case OpGE:
			numSlacks++
			numArtificial++
		case OpEQ:
			numArtificial++
		default:
			return LPSolution{}, ErrInfeasible
		}
		norm = append(norm, normCon{coeffs: cf, op: op, rhs: rhs})
	}

	m := len(norm)
	totalCols := n + numSlacks + numArtificial
	// Tableau has m+1 rows and totalCols+1 columns (last column is RHS)
	tab := make([][]float64, m+1)
	for i := range tab {
		tab[i] = make([]float64, totalCols+1)
	}

	basis := make([]int, m)
	slackIdx := n
	artIdx := n + numSlacks
	artCols := make([]int, 0, numArtificial)

	for row, c := range norm {
		copy(tab[row][:n], c.coeffs)
		tab[row][totalCols] = c.rhs
		switch c.op {
		case OpLE:
			tab[row][slackIdx] = 1.0
			basis[row] = slackIdx
			slackIdx++
		case OpGE:
			tab[row][slackIdx] = -1.0
			slackIdx++
			tab[row][artIdx] = 1.0
			basis[row] = artIdx
			artCols = append(artCols, artIdx)
			artIdx++
		case OpEQ:
			tab[row][artIdx] = 1.0
			basis[row] = artIdx
			artCols = append(artCols, artIdx)
			artIdx++
		}
	}

	totalIters := 0

	// Phase 1: Minimize sum of artificial variables (or maximize -sum(artificial))
	if numArtificial > 0 {
		for _, ac := range artCols {
			tab[m][ac] = 1.0
		}
		// Eliminate basic artificial variables from Phase 1 objective row
		for r := 0; r < m; r++ {
			if basis[r] >= n+numSlacks {
				for col := 0; col <= totalCols; col++ {
					tab[m][col] -= tab[r][col]
				}
			}
		}
		iters, err := runSimplexPivots(tab, basis, m, totalCols)
		totalIters += iters
		if err != nil {
			return LPSolution{}, err
		}
		if math.Abs(tab[m][totalCols]) > 1e-5 {
			return LPSolution{}, ErrInfeasible
		}
		// Drive any remaining zero-valued artificial variable out of the basis if possible
		for r := 0; r < m; r++ {
			if basis[r] >= n+numSlacks {
				for col := 0; col < n+numSlacks; col++ {
					if math.Abs(tab[r][col]) > 1e-6 {
						pivotTableau(tab, m, totalCols, r, col)
						basis[r] = col
						break
					}
				}
			}
		}
	}

	// Phase 2: Optimize actual objective over non-artificial columns (0 .. n+numSlacks-1)
	p2Cols := n + numSlacks
	p2Tab := make([][]float64, m+1)
	for r := 0; r <= m; r++ {
		p2Tab[r] = make([]float64, p2Cols+1)
		if r < m {
			copy(p2Tab[r][:p2Cols], tab[r][:p2Cols])
			p2Tab[r][p2Cols] = tab[r][totalCols]
		}
	}

	// In our convention, row m stores reduced costs c_j - z_j where negative values improve the maximization objective.
	for j := 0; j < n; j++ {
		if model.Maximize {
			p2Tab[m][j] = -model.Objective[j]
		} else {
			p2Tab[m][j] = model.Objective[j]
		}
	}
	// Make objective row canonical with respect to current basis
	for r := 0; r < m; r++ {
		bCol := basis[r]
		if bCol < p2Cols {
			factor := p2Tab[m][bCol]
			if math.Abs(factor) > eps {
				for col := 0; col <= p2Cols; col++ {
					p2Tab[m][col] -= factor * p2Tab[r][col]
				}
			}
		}
	}

	iters, err := runSimplexPivots(p2Tab, basis, m, p2Cols)
	totalIters += iters
	if err != nil {
		return LPSolution{}, err
	}

	vars := make([]float64, n)
	for r := 0; r < m; r++ {
		if basis[r] < n {
			vars[basis[r]] = p2Tab[r][p2Cols]
		}
	}
	objVal := 0.0
	for j := 0; j < n; j++ {
		objVal += model.Objective[j] * vars[j]
	}

	return LPSolution{
		Optimal:        true,
		ObjectiveValue: objVal,
		Variables:      vars,
		Iterations:     totalIters,
	}, nil
}

func runSimplexPivots(tab [][]float64, basis []int, m, numCols int) (int, error) {
	maxIters := 500
	for iter := 1; iter <= maxIters; iter++ {
		// Bland's rule / most negative reduced cost entering column
		enterCol := -1
		minRC := -eps
		for col := 0; col < numCols; col++ {
			if tab[m][col] < minRC {
				minRC = tab[m][col]
				enterCol = col
			}
		}
		if enterCol == -1 {
			return iter - 1, nil
		}

		// Minimum ratio test for leaving row
		leaveRow := -1
		minRatio := math.MaxFloat64
		for r := 0; r < m; r++ {
			a := tab[r][enterCol]
			if a > eps {
				ratio := tab[r][numCols] / a
				if ratio < minRatio-eps || (math.Abs(ratio-minRatio) <= eps && (leaveRow == -1 || basis[r] < basis[leaveRow])) {
					minRatio = ratio
					leaveRow = r
				}
			}
		}
		if leaveRow == -1 {
			return iter, ErrUnbounded
		}

		pivotTableau(tab, m, numCols, leaveRow, enterCol)
		basis[leaveRow] = enterCol
	}
	return maxIters, nil
}

func pivotTableau(tab [][]float64, m, numCols, pivotRow, pivotCol int) {
	piv := tab[pivotRow][pivotCol]
	for col := 0; col <= numCols; col++ {
		tab[pivotRow][col] /= piv
	}
	for r := 0; r <= m; r++ {
		if r == pivotRow {
			continue
		}
		factor := tab[r][pivotCol]
		if math.Abs(factor) > eps {
			for col := 0; col <= numCols; col++ {
				tab[r][col] -= factor * tab[pivotRow][col]
			}
		}
	}
}

// SolveMILP solves a Mixed-Integer Linear Programming model via Branch-and-Bound over SolveLP.
func SolveMILP(model LPModel) (LPSolution, error) {
	if len(model.IntegerVars) == 0 {
		return SolveLP(model)
	}

	var bestSol LPSolution
	hasBest := false
	totalIters := 0

	queue := []LPModel{model}
	for len(queue) > 0 && len(queue) < 512 {
		cur := queue[len(queue)-1]
		queue = queue[:len(queue)-1]

		lpSol, err := SolveLP(cur)
		if err != nil {
			continue
		}
		totalIters += lpSol.Iterations

		// Prune by bound
		if hasBest {
			if model.Maximize && lpSol.ObjectiveValue <= bestSol.ObjectiveValue+1e-6 {
				continue
			}
			if !model.Maximize && lpSol.ObjectiveValue >= bestSol.ObjectiveValue-1e-6 {
				continue
			}
		}

		// Check integer feasibility
		branchVar := -1
		for _, vIdx := range model.IntegerVars {
			val := lpSol.Variables[vIdx]
			if math.Abs(val-math.Round(val)) > 1e-5 {
				branchVar = vIdx
				break
			}
		}

		if branchVar == -1 {
			// All integer variables are integral!
			rounded := make([]float64, len(lpSol.Variables))
			copy(rounded, lpSol.Variables)
			for _, vIdx := range model.IntegerVars {
				rounded[vIdx] = math.Round(rounded[vIdx])
			}
			obj := 0.0
			for j := range rounded {
				obj += model.Objective[j] * rounded[j]
			}
			lpSol.Variables = rounded
			lpSol.ObjectiveValue = obj
			bestSol = lpSol
			hasBest = true
			continue
		}

		val := lpSol.Variables[branchVar]
		floorVal := math.Floor(val)
		ceilVal := math.Ceil(val)

		unitCoeffs := make([]float64, model.NumVars)
		unitCoeffs[branchVar] = 1.0

		// Branch 1: x_branch <= floor(val)
		leftModel := cur
		leftModel.Constraints = append(append([]LinearConstraint(nil), cur.Constraints...), LinearConstraint{
			Coeffs: unitCoeffs,
			Op:     OpLE,
			RHS:    floorVal,
		})

		// Branch 2: x_branch >= ceil(val)
		rightModel := cur
		rightModel.Constraints = append(append([]LinearConstraint(nil), cur.Constraints...), LinearConstraint{
			Coeffs: unitCoeffs,
			Op:     OpGE,
			RHS:    ceilVal,
		})

		queue = append(queue, leftModel, rightModel)
	}

	if !hasBest {
		return LPSolution{}, ErrInfeasible
	}
	bestSol.Iterations = totalIters
	return bestSol, nil
}

// ============================================================================
// 2. Arc-Consistency (AC-3) & MRV Backtracking Constraint Satisfaction Solver
// ============================================================================

// BinaryPredicate evaluates whether (valA, valB) is valid for (VarA, VarB).
type BinaryPredicate func(valA, valB string) bool

// BinaryConstraint defines a directional or symmetric binary constraint between two variables.
type BinaryConstraint struct {
	VarA string
	VarB string
	Pred BinaryPredicate
}

// CSPProblem defines a finite-domain Constraint Satisfaction Problem.
type CSPProblem struct {
	Domains     map[string][]string
	Constraints []BinaryConstraint
}

// AddAllDifferent adds pairwise != constraints across all listed variables.
func (p *CSPProblem) AddAllDifferent(vars ...string) {
	for i := 0; i < len(vars); i++ {
		for j := i + 1; j < len(vars); j++ {
			u, v := vars[i], vars[j]
			p.Constraints = append(p.Constraints,
				BinaryConstraint{VarA: u, VarB: v, Pred: func(a, b string) bool { return a != b }},
				BinaryConstraint{VarA: v, VarB: u, Pred: func(a, b string) bool { return a != b }},
			)
		}
	}
}

// SolveCSP enforces AC-3 arc consistency and searches for a valid complete assignment using MRV backtracking.
func SolveCSP(problem CSPProblem) (map[string]string, error) {
	domains := make(map[string][]string, len(problem.Domains))
	for k, d := range problem.Domains {
		cp := make([]string, len(d))
		copy(cp, d)
		domains[k] = cp
	}

	if ! enforceAC3(domains, problem.Constraints) {
		return nil, ErrInfeasible
	}

	assignment := make(map[string]string, len(domains))
	if backtrackMRV(assignment, domains, problem.Constraints) {
		return assignment, nil
	}
	return nil, ErrInfeasible
}

func enforceAC3(domains map[string][]string, constraints []BinaryConstraint) bool {
	queue := make([]BinaryConstraint, len(constraints))
	copy(queue, constraints)

	for len(queue) > 0 {
		arc := queue[0]
		queue = queue[1:]
		if reviseArc(domains, arc) {
			if len(domains[arc.VarA]) == 0 {
				return false
			}
			for _, c := range constraints {
				if c.VarB == arc.VarA && c.VarA != arc.VarB {
					queue = append(queue, c)
				}
			}
		}
	}
	return true
}

func reviseArc(domains map[string][]string, arc BinaryConstraint) bool {
	revised := false
	domA := domains[arc.VarA]
	domB := domains[arc.VarB]
	var kept []string
	for _, x := range domA {
		supported := false
		for _, y := range domB {
			if arc.Pred(x, y) {
				supported = true
				break
			}
		}
		if supported {
			kept = append(kept, x)
		} else {
			revised = true
		}
	}
	if revised {
		domains[arc.VarA] = kept
	}
	return revised
}

func backtrackMRV(assignment map[string]string, domains map[string][]string, constraints []BinaryConstraint) bool {
	if len(assignment) == len(domains) {
		return true
	}

	// Minimum Remaining Values (MRV) variable selection
	var unassignedVar string
	minSize := math.MaxInt
	varNames := make([]string, 0, len(domains))
	for k := range domains {
		varNames = append(varNames, k)
	}
	sort.Strings(varNames)
	for _, v := range varNames {
		if _, assigned := assignment[v]; assigned {
			continue
		}
		if len(domains[v]) < minSize {
			minSize = len(domains[v])
			unassignedVar = v
		}
	}

	for _, candidate := range domains[unassignedVar] {
		if isConsistentAssignment(unassignedVar, candidate, assignment, constraints) {
			assignment[unassignedVar] = candidate
			if backtrackMRV(assignment, domains, constraints) {
				return true
			}
			delete(assignment, unassignedVar)
		}
	}
	return false
}

func isConsistentAssignment(v, val string, assignment map[string]string, constraints []BinaryConstraint) bool {
	for _, c := range constraints {
		if c.VarA == v {
			if otherVal, ok := assignment[c.VarB]; ok {
				if !c.Pred(val, otherVal) {
					return false
				}
			}
		} else if c.VarB == v {
			if otherVal, ok := assignment[c.VarA]; ok {
				if !c.Pred(otherVal, val) {
					return false
				}
			}
		}
	}
	return true
}

// ============================================================================
// 3. Multi-Dimensional SLA-Aware Bin-Packing & Pod Placement Optimizer
// ============================================================================

// NodeCapacity describes the available CPU, Memory, GPU, and topological labels of a cluster node.
type NodeCapacity struct {
	NodeID     string            `json:"node_id"`
	CPUMillis  int               `json:"cpu_millis"`
	MemoryMB   int               `json:"memory_mb"`
	GPUs       int               `json:"gpus"`
	Zone       string            `json:"zone,omitempty"`
	Labels     map[string]string `json:"labels,omitempty"`
}

// WorkloadSpec describes a pod/job requiring placement onto a cluster node.
type WorkloadSpec struct {
	WorkloadID        string            `json:"workload_id"`
	CPUMillis         int               `json:"cpu_millis"`
	MemoryMB          int               `json:"memory_mb"`
	GPUs              int               `json:"gpus"`
	RequiredLabels    map[string]string `json:"required_labels,omitempty"`
	AntiAffinityGroup string            `json:"anti_affinity_group,omitempty"`
}

// PlacementResult reports the optimal workload-to-node assignment and cluster utilization.
type PlacementResult struct {
	Assignments   map[string]string `json:"assignments"` // workloadID -> nodeID
	NodesUsed     int               `json:"nodes_used"`
	CPUUtilization float64          `json:"cpu_utilization"`
}

// SolvePlacement assigns workloads onto cluster nodes respecting CPU, Memory, GPU, label,
// and anti-affinity constraints while minimizing resource fragmentation.
func SolvePlacement(nodes []NodeCapacity, workloads []WorkloadSpec) (PlacementResult, error) {
	// Sort workloads descending by resource demand (First-Fit Decreasing / Best-Fit Decreasing with backtracking)
	sortedWorkloads := make([]WorkloadSpec, len(workloads))
	copy(sortedWorkloads, workloads)
	sort.SliceStable(sortedWorkloads, func(i, j int) bool {
		scoreI := sortedWorkloads[i].CPUMillis*2 + sortedWorkloads[i].MemoryMB + sortedWorkloads[i].GPUs*1000
		scoreJ := sortedWorkloads[j].CPUMillis*2 + sortedWorkloads[j].MemoryMB + sortedWorkloads[j].GPUs*1000
		return scoreI > scoreJ
	})

	remNodes := make([]NodeCapacity, len(nodes))
	copy(remNodes, nodes)
	assignments := make(map[string]string, len(workloads))
	nodeAntiAffinity := make(map[string]map[string]bool) // nodeID -> antiAffinityGroup -> true

	if !placeWorkloadsRecursive(0, sortedWorkloads, remNodes, assignments, nodeAntiAffinity) {
		return PlacementResult{}, fmt.Errorf("%w: unable to satisfy workload placement constraints", ErrInfeasible)
	}

	usedSet := make(map[string]bool)
	totalCPU := 0
	usedCPU := 0
	for _, n := range nodes {
		totalCPU += n.CPUMillis
	}
	for _, w := range workloads {
		usedSet[assignments[w.WorkloadID]] = true
		usedCPU += w.CPUMillis
	}
	util := 0.0
	if totalCPU > 0 {
		util = float64(usedCPU) / float64(totalCPU)
	}

	return PlacementResult{
		Assignments:    assignments,
		NodesUsed:      len(usedSet),
		CPUUtilization: util,
	}, nil
}

func placeWorkloadsRecursive(idx int, workloads []WorkloadSpec, remNodes []NodeCapacity, assignments map[string]string, antiAff map[string]map[string]bool) bool {
	if idx >= len(workloads) {
		return true
	}
	w := workloads[idx]

	// Candidate nodes ordered by Best-Fit (least remaining slack after placement)
	type cand struct {
		nodeIdx int
		slack   int
	}
	var cands []cand
	for i, n := range remNodes {
		if n.CPUMillis < w.CPUMillis || n.MemoryMB < w.MemoryMB || n.GPUs < w.GPUs {
			continue
		}
		if w.AntiAffinityGroup != "" && antiAff[n.NodeID][w.AntiAffinityGroup] {
			continue
		}
		labelsOK := true
		for lk, lv := range w.RequiredLabels {
			if strings.TrimSpace(n.Labels[lk]) != strings.TrimSpace(lv) {
				labelsOK = false
				break
			}
		}
		if !labelsOK {
			continue
		}
		slack := (n.CPUMillis - w.CPUMillis) + (n.MemoryMB - w.MemoryMB)
		cands = append(cands, cand{nodeIdx: i, slack: slack})
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].slack < cands[j].slack })

	for _, c := range cands {
		nIdx := c.nodeIdx
		nID := remNodes[nIdx].NodeID
		remNodes[nIdx].CPUMillis -= w.CPUMillis
		remNodes[nIdx].MemoryMB -= w.MemoryMB
		remNodes[nIdx].GPUs -= w.GPUs
		if w.AntiAffinityGroup != "" {
			if antiAff[nID] == nil {
				antiAff[nID] = make(map[string]bool)
			}
			antiAff[nID][w.AntiAffinityGroup] = true
		}
		assignments[w.WorkloadID] = nID

		if placeWorkloadsRecursive(idx+1, workloads, remNodes, assignments, antiAff) {
			return true
		}

		// Backtrack
		delete(assignments, w.WorkloadID)
		if w.AntiAffinityGroup != "" {
			delete(antiAff[nID], w.AntiAffinityGroup)
		}
		remNodes[nIdx].CPUMillis += w.CPUMillis
		remNodes[nIdx].MemoryMB += w.MemoryMB
		remNodes[nIdx].GPUs += w.GPUs
	}
	return false
}
