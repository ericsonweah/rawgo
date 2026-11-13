package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/olap"
)

func runDemo() ([]olap.Row, olap.PhysicalPlan, error) {
	eng := olap.NewEngine()
	eng.LoadTable("sales", []olap.Row{
		{"id": 1, "region": "NA", "channel": "Web", "revenue": 1200.0},
		{"id": 2, "region": "NA", "channel": "Enterprise", "revenue": 3800.0},
		{"id": 3, "region": "EMEA", "channel": "Web", "revenue": 900.0},
	})
	return eng.Execute(olap.QuerySpec{
		FromTable: "sales",
		GroupBy:   []string{"region", "channel"},
		GroupMode: olap.GroupRollup,
		Aggregates: []olap.AggSpec{
			{Func: "SUM", Column: "revenue", Alias: "total_revenue"},
		},
	})
}

func main() {
	rows, plan, err := runDemo()
	if err != nil {
		panic(err)
	}
	fmt.Printf("olap-showcase: rows=%d est_cost=%.1f\n", len(rows), plan.EstimatedCost)
}
