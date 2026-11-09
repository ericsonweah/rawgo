package olap

import (
	"testing"
)

func TestEGraphRelationalEqualitySaturationInOLAP(t *testing.T) {
	// Suboptimal initial plan: Filter applied AFTER joining a 10,000-row table with a 1,000-row table
	initial := &RelationalPlanNode{
		Op:        "Filter",
		Predicate: "orders.status = 'PAID'",
		Left: &RelationalPlanNode{
			Op:    "Join",
			Left:  &RelationalPlanNode{Op: "Scan", Table: "orders", EstimatedRow: 10000},
			Right: &RelationalPlanNode{Op: "Scan", Table: "customers", EstimatedRow: 1000},
		},
	}
	_, initialCost := evaluatePlanCost(initial, map[string]float64{"orders.status = 'PAID'": 0.01})
	optPlan, optCost := SaturateAndExtractOptimalJoinPlan(initial, map[string]float64{"orders.status = 'PAID'": 0.01})
	if optPlan == nil || optPlan.Op != "Join" {
		t.Fatalf("expected optimal root operator to push Filter below Join, got %+v", optPlan)
	}
	if optCost >= initialCost*0.25 {
		t.Fatalf("expected pushed-down & commuted join cost (%.2f) << unoptimized cost (%.2f)", optCost, initialCost)
	}
}
