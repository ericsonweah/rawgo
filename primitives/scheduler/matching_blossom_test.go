package scheduler

import "testing"

func TestPairRedundantWorkersBlossomInScheduler(t *testing.T) {
	workers := []string{"w0", "w1", "w2", "w3", "w4", "w5"}
	links := []WorkerPairLink{
		{WorkerA: "w0", WorkerB: "w1"},
		{WorkerA: "w1", WorkerB: "w2"},
		{WorkerA: "w2", WorkerB: "w3"},
		{WorkerA: "w3", WorkerB: "w4"},
		{WorkerA: "w4", WorkerB: "w0"},
		{WorkerA: "w4", WorkerB: "w5"},
	}
	plan, err := PairRedundantWorkersBlossom(workers, links)
	if err != nil {
		t.Fatalf("PairRedundantWorkersBlossom failed: %v", err)
	}
	if !plan.FullRedundancy || plan.TotalPairs != 3 {
		t.Fatalf("expected 3 paired worker redundancy groups, got %+v", plan)
	}
}
