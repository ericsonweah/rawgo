package olap

import (
	"math"
)

// RelationalPlanNode represents an algebraic query operator in the OLAP E-Graph equivalence explorer.
type RelationalPlanNode struct {
	Op           string // "Scan", "Filter", "Join"
	Table        string
	Predicate    string
	EstimatedRow float64
	Left         *RelationalPlanNode
	Right        *RelationalPlanNode
}

// SaturateAndExtractOptimalJoinPlan explores equivalent relational algebra trees under
// Selection Pushdown and Join Commutativity/Associativity (E-Graph equality saturation semantics)
// and extracts the minimum cumulative intermediate-row cost plan natively inside primitives/olap.
func SaturateAndExtractOptimalJoinPlan(plan *RelationalPlanNode, filterSelectivity map[string]float64) (*RelationalPlanNode, float64) {
	if plan == nil {
		return nil, 0
	}
	candidates := generateEquivalentPlans(plan, filterSelectivity)
	bestCost := math.Inf(1)
	var bestPlan *RelationalPlanNode
	for _, cand := range candidates {
		_, cost := evaluatePlanCost(cand, filterSelectivity)
		if cost < bestCost {
			bestCost = cost
			bestPlan = cand
		}
	}
	return bestPlan, bestCost
}

func generateEquivalentPlans(n *RelationalPlanNode, sel map[string]float64) []*RelationalPlanNode {
	if n == nil {
		return nil
	}
	if n.Op == "Scan" {
		return []*RelationalPlanNode{n}
	}
	if n.Op == "Filter" && n.Left != nil {
		var out []*RelationalPlanNode
		for _, child := range generateEquivalentPlans(n.Left, sel) {
			// Keep Filter above child
			out = append(out, &RelationalPlanNode{
				Op:        "Filter",
				Predicate: n.Predicate,
				Left:      child,
			})
			// Selection Pushdown through Join: Filter(Join(A, B)) -> Join(Filter(A), B) or Join(A, Filter(B))
			if child.Op == "Join" {
				out = append(out, &RelationalPlanNode{
					Op: "Join",
					Left: &RelationalPlanNode{
						Op:        "Filter",
						Predicate: n.Predicate,
						Left:      child.Left,
					},
					Right: child.Right,
				})
				out = append(out, &RelationalPlanNode{
					Op:   "Join",
					Left: child.Left,
					Right: &RelationalPlanNode{
						Op:        "Filter",
						Predicate: n.Predicate,
						Left:      child.Right,
					},
				})
			}
		}
		return out
	}
	if n.Op == "Join" {
		lefts := generateEquivalentPlans(n.Left, sel)
		rights := generateEquivalentPlans(n.Right, sel)
		var out []*RelationalPlanNode
		for _, l := range lefts {
			for _, r := range rights {
				// Original order Join(L, R) and Commuted order Join(R, L)
				out = append(out, &RelationalPlanNode{Op: "Join", Left: l, Right: r})
				out = append(out, &RelationalPlanNode{Op: "Join", Left: r, Right: l})
				// Right-to-left associativity: Join(Join(A, B), R) <-> Join(A, Join(B, R))
				if l.Op == "Join" {
					out = append(out, &RelationalPlanNode{
						Op:    "Join",
						Left:  l.Left,
						Right: &RelationalPlanNode{Op: "Join", Left: l.Right, Right: r},
					})
				}
			}
		}
		return out
	}
	return []*RelationalPlanNode{n}
}

func evaluatePlanCost(n *RelationalPlanNode, sel map[string]float64) (rows float64, totalCost float64) {
	if n == nil {
		return 0, 0
	}
	switch n.Op {
	case "Scan":
		return n.EstimatedRow, n.EstimatedRow * 0.1
	case "Filter":
		inRows, childCost := evaluatePlanCost(n.Left, sel)
		factor := 0.1
		if f, ok := sel[n.Predicate]; ok && f > 0 && f <= 1 {
			factor = f
		}
		outRows := inRows * factor
		return outRows, childCost + inRows*0.2
	case "Join":
		lRows, lCost := evaluatePlanCost(n.Left, sel)
		rRows, rCost := evaluatePlanCost(n.Right, sel)
		// Hash join build on left (probe on right): penalize building hash table on larger left input
		outRows := math.Max(1.0, (lRows*rRows)*0.001)
		joinCost := lRows*1.5 + rRows*0.5 + outRows
		return outRows, lCost + rCost + joinCost
	default:
		return n.EstimatedRow, n.EstimatedRow
	}
}
