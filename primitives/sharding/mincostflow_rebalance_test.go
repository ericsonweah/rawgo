package sharding

import "testing"

func TestComputeMinCostShardRebalanceSchedule(t *testing.T) {
	rep, err := ComputeMinCostShardRebalanceSchedule(
		[]int64{5, 3, 0, 0},
		[]int64{0, 0, 4, 4},
		[][]int64{
			{0, 0, 3, 3},
			{0, 0, 3, 3},
			{0, 0, 0, 0},
			{0, 0, 0, 0},
		},
		[][]int64{
			{0, 0, 2, 5},
			{0, 0, 4, 1},
			{0, 0, 0, 0},
			{0, 0, 0, 0},
		},
	)
	if err != nil {
		t.Fatalf("ComputeMinCostShardRebalanceSchedule failed: %v", err)
	}
	// Donor 0 has supply 5 and cap(0->2)=3, so it sends 3 to node 2 (cost 6) and 2 to node 3 (cost 10).
	// Donor 1 has supply 3 and sends 1 to node 2 (cost 4) and 2 to node 3 (cost 2). Total = 22.
	if rep.TotalShardsMoved != 8 || rep.MinimumMigrationCost != 22 || !rep.ComplementarySlacknessVerified {
		t.Fatalf("expected TotalShardsMoved=8 MinimumMigrationCost=22, got %+v", rep)
	}
}
