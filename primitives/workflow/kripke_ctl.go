package workflow

import "fmt"

// WorkflowKripkeState represents a workflow state and its atomic proposition labels.
type WorkflowKripkeState struct {
	ID      string   `json:"id"`
	Initial bool     `json:"initial"`
	Labels  []string `json:"labels"`
}

// WorkflowKripkeCTLReport summarizes CTL temporal model checking of a workflow state machine.
type WorkflowKripkeCTLReport struct {
	NumStates                    int      `json:"num_states"`
	SafetyAGNotHazardAndCommit   bool     `json:"safety_ag_not_hazard_and_commit"`
	LivenessAGPendingImpliesAFDone bool   `json:"liveness_ag_pending_implies_af_done"`
	ReachableDoneStates          []string `json:"reachable_done_states"`
	DeMorganDualitiesVerified    bool     `json:"de_morgan_dualities_verified"`
}

// VerifyWorkflowKripkeCTL checks CTL safety (AG !(hazard ^ committed)) and liveness
// (AG (pending -> AF done)) on a workflow state-transition Kripke structure using
// Knaster-Tarski least/greatest fixed points. Self-contained inside primitives/workflow (zero sibling imports).
func VerifyWorkflowKripkeCTL(states []WorkflowKripkeState, transitions [][2]string, hazardAtom, commitAtom, pendingAtom, doneAtom string) (WorkflowKripkeCTLReport, error) {
	n := len(states)
	if n == 0 {
		return WorkflowKripkeCTLReport{}, fmt.Errorf("workflow: at least one Kripke state required")
	}
	idx := make(map[string]int, n)
	lbl := make([]map[string]bool, n)
	var initIdx []int
	for i, s := range states {
		idx[s.ID] = i
		lbl[i] = make(map[string]bool)
		for _, a := range s.Labels {
			lbl[i][a] = true
		}
		if s.Initial {
			initIdx = append(initIdx, i)
		}
	}
	if len(initIdx) == 0 {
		initIdx = []int{0}
	}

	succ := make([][]int, n)
	pred := make([][]int, n)
	for _, tr := range transitions {
		u, okU := idx[tr[0]]
		v, okV := idx[tr[1]]
		if !okU || !okV {
			return WorkflowKripkeCTLReport{}, fmt.Errorf("workflow: unknown transition %v", tr)
		}
		succ[u] = append(succ[u], v)
		pred[v] = append(pred[v], u)
	}
	for i := 0; i < n; i++ {
		if len(succ[i]) == 0 {
			succ[i] = append(succ[i], i)
			pred[i] = append(pred[i], i)
		}
	}

	notSet := func(a []bool) []bool {
		o := make([]bool, n)
		for i := range a {
			o[i] = !a[i]
		}
		return o
	}
	evalEX := func(phi []bool) []bool {
		o := make([]bool, n)
		for u := 0; u < n; u++ {
			for _, v := range succ[u] {
				if phi[v] {
					o[u] = true
					break
				}
			}
		}
		return o
	}
	evalEF := func(psi []bool) []bool {
		z := make([]bool, n)
		q := make([]int, 0, n)
		for i := 0; i < n; i++ {
			if psi[i] {
				z[i] = true
				q = append(q, i)
			}
		}
		for len(q) > 0 {
			v := q[0]
			q = q[1:]
			for _, u := range pred[v] {
				if !z[u] {
					z[u] = true
					q = append(q, u)
				}
			}
		}
		return z
	}
	evalEG := func(phi []bool) []bool {
		z := make([]bool, n)
		copy(z, phi)
		changed := true
		for changed {
			changed = false
			ex := evalEX(z)
			for i := 0; i < n; i++ {
				nv := phi[i] && ex[i]
				if nv != z[i] {
					z[i] = nv
					changed = true
				}
			}
		}
		return z
	}
	evalAF := func(phi []bool) []bool {
		return notSet(evalEG(notSet(phi)))
	}
	evalAG := func(phi []bool) []bool {
		return notSet(evalEF(notSet(phi)))
	}

	bad := make([]bool, n)
	pend := make([]bool, n)
	done := make([]bool, n)
	for i := 0; i < n; i++ {
		bad[i] = lbl[i][hazardAtom] && lbl[i][commitAtom]
		pend[i] = lbl[i][pendingAtom]
		done[i] = lbl[i][doneAtom]
	}

	agSafe := evalAG(notSet(bad))
	afDone := evalAF(done)
	imp := make([]bool, n)
	for i := 0; i < n; i++ {
		imp[i] = !pend[i] || afDone[i]
	}
	agLive := evalAG(imp)
	efDone := evalEF(done)

	safeOK := true
	liveOK := true
	for _, s0 := range initIdx {
		if !agSafe[s0] {
			safeOK = false
		}
		if !agLive[s0] {
			liveOK = false
		}
	}

	var reachDone []string
	for i := 0; i < n; i++ {
		if efDone[i] {
			reachDone = append(reachDone, states[i].ID)
		}
	}

	// Verify AF(done) == !EG(!done) and AG(!bad) == !EF(bad)
	egNotDone := evalEG(notSet(done))
	efBad := evalEF(bad)
	dualOK := true
	for i := 0; i < n; i++ {
		if afDone[i] != !egNotDone[i] || agSafe[i] != !efBad[i] {
			dualOK = false
		}
	}

	return WorkflowKripkeCTLReport{
		NumStates:                      n,
		SafetyAGNotHazardAndCommit:     safeOK,
		LivenessAGPendingImpliesAFDone: liveOK,
		ReachableDoneStates:            reachDone,
		DeMorganDualitiesVerified:      dualOK,
	}, nil
}
