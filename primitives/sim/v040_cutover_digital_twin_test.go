package sim

import "testing"

func TestSimulateCutoverDigitalTwinDeterminismAndPartitionStorm(t *testing.T) {
	healthy := CutoverTwinScenario{
		ScenarioLabel:         "healthy-canary-rollout",
		TargetRPS:             220,
		BaseServiceLatencyMS:  18,
		WorkerReplicas:        4,
		PerReplicaConcurrency: 4,
		MaxQueueDepth:         96,
		ClientTimeoutMS:       220,
		MaxRetries:            2,
		RetryBackoffMS:        30,
		DurationSec:           8,
		DrainExistingInFlight: 24,
		Seed:                  424242,
	}
	rep1, err := SimulateCutoverDigitalTwin(healthy)
	if err != nil {
		t.Fatalf("SimulateCutoverDigitalTwin(rep1): %v", err)
	}
	rep2, err := SimulateCutoverDigitalTwin(healthy)
	if err != nil {
		t.Fatalf("SimulateCutoverDigitalTwin(rep2): %v", err)
	}
	if rep1.P99LatencyMS != rep2.P99LatencyMS ||
		rep1.TotalDispatchedAttempts != rep2.TotalDispatchedAttempts ||
		rep1.DrainCompletionMS != rep2.DrainCompletionMS {
		t.Fatalf("expected deterministic twin output for identical seed: %+v vs %+v", rep1, rep2)
	}
	if !rep1.GatePassed || rep1.Verdict != "SAFE_TO_ROLLOUT" {
		t.Fatalf("expected SAFE_TO_ROLLOUT on well-provisioned scenario, got %+v", rep1)
	}
	if rep1.DrainCompletionMS <= 0 {
		t.Fatalf("expected positive DrainCompletionMS for 24 pre-existing requests, got %.2f", rep1.DrainCompletionMS)
	}

	// Inject severe network partition + aggressive client retries -> metastable retry amplification.
	storm := healthy
	storm.ScenarioLabel = "partition-retry-storm"
	storm.WorkerReplicas = 2
	storm.PerReplicaConcurrency = 2
	storm.MaxQueueDepth = 16
	storm.ClientTimeoutMS = 90
	storm.MaxRetries = 4
	storm.RetryBackoffMS = 10
	storm.InjectNetworkPartition = true
	storm.PartitionDurationMS = 3500
	storm.PartitionDropPct = 80

	cmp, err := CompareCutoverTwinScenarios(healthy, storm)
	if err != nil {
		t.Fatalf("CompareCutoverTwinScenarios: %v", err)
	}
	if cmp.Candidate.Verdict != "METASTABLE_COLLAPSE_RISK" || cmp.Candidate.GatePassed {
		t.Fatalf("expected METASTABLE_COLLAPSE_RISK on partition storm, got %+v", cmp.Candidate)
	}
	if cmp.Candidate.RetryAmplificationFactor <= 1.35 {
		t.Fatalf("expected elevated retry amplification > 1.35x, got %.3f", cmp.Candidate.RetryAmplificationFactor)
	}
}
