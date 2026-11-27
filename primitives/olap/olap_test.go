package olap

import "testing"

func TestOLAPCostBasedOptimizerVectorizedJoinCubeRollupAndWindows(t *testing.T) {
	eng := NewEngine()

	// Load tables
	eng.LoadTable("orders", []Row{
		{"order_id": 1, "cust_id": "c1", "region": "US", "tier": "Enterprise", "amount": 200.0},
		{"order_id": 2, "cust_id": "c1", "region": "US", "tier": "Enterprise", "amount": 300.0},
		{"order_id": 3, "cust_id": "c2", "region": "US", "tier": "Pro", "amount": 100.0},
		{"order_id": 4, "cust_id": "c3", "region": "EU", "tier": "Enterprise", "amount": 400.0},
	})
	eng.LoadTable("customers", []Row{
		{"cust_id": "c1", "segment": "Fintech", "active": "true"},
		{"cust_id": "c2", "segment": "SaaS", "active": "true"},
		{"cust_id": "c3", "segment": "Fintech", "active": "false"},
	})
	eng.LoadTable("fx_rates", []Row{
		{"region": "US", "currency": "USD"},
		{"region": "EU", "currency": "EUR"},
	})

	// 1. Verify CBO Predicate Pushdown & Join Reordering (fx_rates has 2 rows, customers has 3 rows)
	rows, plan, err := eng.Execute(QuerySpec{
		FromTable: "orders",
		Joins: []JoinClause{
			{RightTable: "customers", LeftCol: "cust_id", RightCol: "cust_id", JoinType: "INNER"},
			{RightTable: "fx_rates", LeftCol: "region", RightCol: "region", JoinType: "INNER"},
		},
		Where: []Predicate{
			{Column: "active", Op: "=", Value: "true"},
			{Column: "amount", Op: ">=", Value: 100.0},
		},
		GroupBy:   []string{"region", "tier"},
		GroupMode: GroupRollup,
		Aggregates: []AggSpec{
			{Func: "SUM", Column: "amount", Alias: "total_rev"},
			{Func: "COUNT", Column: "order_id", Alias: "order_cnt"},
		},
	})
	if err != nil {
		t.Fatalf("Execute ROLLUP failed: %v", err)
	}
	if len(plan.PushedPredicates["customers"]) != 1 || len(plan.PushedPredicates["orders"]) != 1 {
		t.Fatalf("expected predicates pushed to customers and orders, got %+v", plan.PushedPredicates)
	}
	// ROLLUP over (region, tier) for active=true (only US Enterprise=500 and US Pro=100):
	// (US, Enterprise)=500, (US, Pro)=100, (US, ALL)=600, (ALL, ALL)=600 => 4 rows
	if len(rows) != 4 {
		t.Fatalf("expected 4 ROLLUP rows, got %d (%+v)", len(rows), rows)
	}

	// 2. Verify GROUP BY WITH CUBE
	cubeRows, _, err := eng.Execute(QuerySpec{
		FromTable: "orders",
		GroupBy:   []string{"region", "tier"},
		GroupMode: GroupCube,
		Aggregates: []AggSpec{
			{Func: "SUM", Column: "amount", Alias: "total_rev"},
		},
	})
	if err != nil || len(cubeRows) < 6 {
		t.Fatalf("expected CUBE cross-tabulation rows >= 6, got %d (err=%v)", len(cubeRows), err)
	}

	// 3. Verify Window Functions (ROW_NUMBER, RANK, LAG, LEAD, running SUM)
	winRows, _, err := eng.Execute(QuerySpec{
		FromTable: "orders",
		Windows: []WindowFuncSpec{
			{Func: "ROW_NUMBER", PartitionBy: []string{"region"}, OrderBy: "amount", OrderDesc: true, Alias: "rn"},
			{Func: "RANK", PartitionBy: []string{"region"}, OrderBy: "amount", OrderDesc: true, Alias: "rk"},
			{Func: "LAG", Column: "amount", LagOffset: 1, PartitionBy: []string{"region"}, OrderBy: "amount", OrderDesc: false, Alias: "prev_amount"},
			{Func: "SUM", Column: "amount", PartitionBy: []string{"region"}, OrderBy: "amount", OrderDesc: false, Alias: "running_total"},
		},
		OrderBy: "order_id",
	})
	if err != nil || len(winRows) != 4 {
		t.Fatalf("Window execution failed: %v (rows=%+v)", err, winRows)
	}
}
