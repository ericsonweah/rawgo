package workflow

import "testing"

func TestPetriVerifyForkJoinWorkflowAndDeadlockDetection(t *testing.T) {
	// 1. Valid Fork-Join Parallel Workflow
	validForkJoin := NewWorkflowPetriNet("fork-join-fulfillment")
	validForkJoin.AddPlace("start", 1, false)
	validForkJoin.AddPlace("branch_a_done", 0, false)
	validForkJoin.AddPlace("branch_b_done", 0, false)
	validForkJoin.AddPlace("completed", 0, true)

	validForkJoin.AddTransition("fork_branches", map[string]int{"start": 1}, map[string]int{"branch_a_done": 1, "branch_b_done": 1})
	validForkJoin.AddTransition("join_branches", map[string]int{"branch_a_done": 1, "branch_b_done": 1}, map[string]int{"completed": 1})

	res := validForkJoin.VerifyStateSpace(500)
	if !res.DeadlockFree || !res.QuasiLive || res.TerminalStates != 1 || res.KBound != 1 {
		t.Fatalf("expected valid fork-join workflow to be deadlock-free and quasi-live, got %+v", res)
	}

	// 2. Broken XOR-Split into AND-Join Workflow (classic workflow deadlock!)
	brokenNet := NewWorkflowPetriNet("broken-xor-split-and-join")
	brokenNet.AddPlace("start", 1, false)
	brokenNet.AddPlace("path_a", 0, false)
	brokenNet.AddPlace("path_b", 0, false)
	brokenNet.AddPlace("completed", 0, true)

	// Exclusive choice: either route_a OR route_b consumes 'start', but AND-join requires BOTH path_a and path_b
	brokenNet.AddTransition("route_a", map[string]int{"start": 1}, map[string]int{"path_a": 1})
	brokenNet.AddTransition("route_b", map[string]int{"start": 1}, map[string]int{"path_b": 1})
	brokenNet.AddTransition("and_join", map[string]int{"path_a": 1, "path_b": 1}, map[string]int{"completed": 1})

	badRes := brokenNet.VerifyStateSpace(500)
	if badRes.DeadlockFree || len(badRes.DeadlockMarkings) != 2 || badRes.QuasiLive {
		t.Fatalf("expected XOR-split into AND-join to detect 2 deadlock markings and non-quasi-live join, got %+v", badRes)
	}
}
