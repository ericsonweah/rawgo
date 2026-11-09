package scheduler

import "testing"

func TestComputeSchedulePlacement(t *testing.T) {
	workers := []WorkerNodeProfile{
		{NodeID: "worker-1", CPUMillis: 2000, MemoryMB: 4096, Labels: map[string]string{"role": "etl"}},
		{NodeID: "worker-2", CPUMillis: 2000, MemoryMB: 4096, Labels: map[string]string{"role": "general"}},
	}
	demands := []ScheduleResourceDemand{
		{ScheduleID: "nightly-etl", CPUMillis: 1000, MemoryMB: 2048, RequiredLabels: map[string]string{"role": "etl"}},
		{ScheduleID: "ha-heartbeat-a", CPUMillis: 500, MemoryMB: 512, AntiAffinityGroup: "ha-hb"},
		{ScheduleID: "ha-heartbeat-b", CPUMillis: 500, MemoryMB: 512, AntiAffinityGroup: "ha-hb"},
	}
	assign, err := ComputeSchedulePlacement(workers, demands)
	if err != nil {
		t.Fatalf("ComputeSchedulePlacement failed: %v", err)
	}
	if assign["nightly-etl"] != "worker-1" {
		t.Fatalf("expected nightly-etl on worker-1, got %s", assign["nightly-etl"])
	}
	if assign["ha-heartbeat-a"] == assign["ha-heartbeat-b"] {
		t.Fatalf("expected anti-affinity separation, got %+v", assign)
	}
}
