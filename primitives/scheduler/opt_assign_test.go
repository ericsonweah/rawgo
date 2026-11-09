package scheduler

import (
	"math"
	"testing"
)

func TestAssignJobsHungarianInScheduler(t *testing.T) {
	res := AssignJobsHungarian([][]float64{
		{90, 75, 75, 80},
		{35, 85, 55, 65},
		{125, 95, 90, 105},
		{45, 110, 95, 115},
	})
	if math.Abs(res.TotalCost-275.0) > 1e-9 || len(res.WorkerToJob) != 4 {
		t.Fatalf("unexpected WorkerTaskAssignment: %+v", res)
	}
}
