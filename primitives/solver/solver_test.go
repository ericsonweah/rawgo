package solver

import (
	"math"
	"testing"
)

func TestSolveLPAndMILPAndCSPAndPlacement(t *testing.T) {
	// 1. Continuous Two-Phase Simplex LP:
	// Maximize 3*x0 + 2*x1 subject to:
	// 2*x0 + x1 <= 18
	// 2*x0 + 3*x1 <= 42
	// 3*x0 + x1 <= 24
	// Optimal at x0 = 3, x1 = 12 => obj = 33
	lpRes, err := SolveLP(LPModel{
		NumVars:   2,
		Objective: []float64{3, 2},
		Maximize:  true,
		Constraints: []LinearConstraint{
			{Coeffs: []float64{2, 1}, Op: OpLE, RHS: 18},
			{Coeffs: []float64{2, 3}, Op: OpLE, RHS: 42},
			{Coeffs: []float64{3, 1}, Op: OpLE, RHS: 24},
		},
	})
	if err != nil {
		t.Fatalf("SolveLP failed: %v", err)
	}
	if !lpRes.Optimal || math.Abs(lpRes.ObjectiveValue-33.0) > 1e-4 {
		t.Fatalf("expected optimal LP objective 33.0, got %+v", lpRes)
	}
	if math.Abs(lpRes.Variables[0]-3.0) > 1e-4 || math.Abs(lpRes.Variables[1]-12.0) > 1e-4 {
		t.Fatalf("expected variables [3, 12], got %v", lpRes.Variables)
	}

	// 2. Branch-and-Bound Mixed-Integer Linear Programming (MILP):
	// Maximize 5*x0 + 8*x1 subject to:
	// x0 + x1 <= 6
	// 5*x0 + 9*x1 <= 45
	// Continuous LP optimum is x0 = 2.25, x1 = 3.75 (obj 41.25).
	// Integer optimum is x0 = 0, x1 = 5 (obj 40.0).
	milpRes, err := SolveMILP(LPModel{
		NumVars:     2,
		Objective:   []float64{5, 8},
		Maximize:    true,
		IntegerVars: []int{0, 1},
		Constraints: []LinearConstraint{
			{Coeffs: []float64{1, 1}, Op: OpLE, RHS: 6},
			{Coeffs: []float64{5, 9}, Op: OpLE, RHS: 45},
		},
	})
	if err != nil {
		t.Fatalf("SolveMILP failed: %v", err)
	}
	if !milpRes.Optimal || math.Abs(milpRes.ObjectiveValue-40.0) > 1e-4 {
		t.Fatalf("expected integer optimum 40.0, got %+v", milpRes)
	}
	if milpRes.Variables[0] != 0 || milpRes.Variables[1] != 5 {
		t.Fatalf("expected integer assignment [0, 5], got %v", milpRes.Variables)
	}

	// 3. AC-3 + MRV Backtracking Constraint Satisfaction Problem (Shift / Zone Rostering):
	csp := CSPProblem{
		Domains: map[string][]string{
			"shift_morning":   {"alice", "bob"},
			"shift_afternoon": {"alice", "bob", "carol"},
			"shift_night":     {"alice"}, // only alice can take night shift!
		},
	}
	csp.AddAllDifferent("shift_morning", "shift_afternoon", "shift_night")
	assign, err := SolveCSP(csp)
	if err != nil {
		t.Fatalf("SolveCSP failed: %v", err)
	}
	if assign["shift_night"] != "alice" || assign["shift_morning"] != "bob" || assign["shift_afternoon"] != "carol" {
		t.Fatalf("unexpected CSP assignment: %+v", assign)
	}

	// 4. Multi-Dimensional SLA-Aware Bin-Packing & Pod Placement:
	nodes := []NodeCapacity{
		{NodeID: "node-gpu-1", CPUMillis: 4000, MemoryMB: 8192, GPUs: 1, Zone: "us-east-1a", Labels: map[string]string{"tier": "gpu"}},
		{NodeID: "node-cpu-1", CPUMillis: 4000, MemoryMB: 8192, GPUs: 0, Zone: "us-east-1a", Labels: map[string]string{"tier": "general"}},
		{NodeID: "node-cpu-2", CPUMillis: 4000, MemoryMB: 8192, GPUs: 0, Zone: "us-east-1b", Labels: map[string]string{"tier": "general"}},
	}
	workloads := []WorkloadSpec{
		{WorkloadID: "llm-infer-1", CPUMillis: 2000, MemoryMB: 4096, GPUs: 1, RequiredLabels: map[string]string{"tier": "gpu"}},
		{WorkloadID: "raft-replica-1", CPUMillis: 1500, MemoryMB: 2048, AntiAffinityGroup: "raft-quorum"},
		{WorkloadID: "raft-replica-2", CPUMillis: 1500, MemoryMB: 2048, AntiAffinityGroup: "raft-quorum"},
		{WorkloadID: "raft-replica-3", CPUMillis: 1500, MemoryMB: 2048, AntiAffinityGroup: "raft-quorum"},
	}
	pl, err := SolvePlacement(nodes, workloads)
	if err != nil {
		t.Fatalf("SolvePlacement failed: %v", err)
	}
	if pl.Assignments["llm-infer-1"] != "node-gpu-1" {
		t.Fatalf("expected llm-infer-1 on node-gpu-1, got %s", pl.Assignments["llm-infer-1"])
	}
	if pl.Assignments["raft-replica-1"] == pl.Assignments["raft-replica-2"] ||
		pl.Assignments["raft-replica-2"] == pl.Assignments["raft-replica-3"] ||
		pl.Assignments["raft-replica-1"] == pl.Assignments["raft-replica-3"] {
		t.Fatalf("expected raft replicas to be spread across distinct nodes via anti-affinity, got %+v", pl.Assignments)
	}
}
