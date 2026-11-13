// Package workflow includes self-contained Alur-Dill Timed Automaton DBM clock-zone SLA reachability
// verification incorporated from github.com/ericsonweah/rawgo/primitives/timedauto per RawGo's zero-dependency policy.
package workflow

// WorkflowStageSLA specifies a stage duration window [MinElapsed, MaxInvariant] and whether the stage resets the SLA clock.
type WorkflowStageSLA struct {
	StageName    string `json:"stage_name"`
	MinGuard     int    `json:"min_guard"`
	MaxInvariant int    `json:"max_invariant"`
	ResetClock   bool   `json:"reset_clock"`
}

// WorkflowTimedSLAReport summarizes DBM clock-zone verification across sequential workflow stages.
type WorkflowTimedSLAReport struct {
	Feasible         bool   `json:"feasible"`
	MinTotalElapsed  int    `json:"min_total_elapsed"`
	MaxStageClock    int    `json:"max_stage_clock"`
	FailedStage      string `json:"failed_stage,omitempty"`
}

// VerifyWorkflowStageSLAChain uses a 2-clock Difference-Bound Matrix (stage clock x_1, total clock x_2)
// to verify whether a sequence of workflow stages can complete without violating stage invariants or deadlineSLASec.
func VerifyWorkflowStageSLAChain(stages []WorkflowStageSLA, deadlineSLASec int) *WorkflowTimedSLAReport {
	// Track intervals [loStage, hiStage] and [loTotal, hiTotal] via DBM zone bounds
	loStage, hiStage := 0, 0
	loTotal, hiTotal := 0, 0

	for _, st := range stages {
		// Delay operator Z^\uparrow intersected with location invariant x_stage <= MaxInvariant
		if st.MaxInvariant < loStage {
			return &WorkflowTimedSLAReport{Feasible: false, FailedStage: st.StageName}
		}
		deltaMax := st.MaxInvariant - loStage
		hiStage = st.MaxInvariant
		hiTotal += deltaMax

		// Guard x_stage >= MinGuard
		if st.MinGuard > hiStage {
			return &WorkflowTimedSLAReport{Feasible: false, FailedStage: st.StageName}
		}
		if st.MinGuard > loStage {
			loTotal += st.MinGuard - loStage
			loStage = st.MinGuard
		}
		if loTotal > deadlineSLASec {
			return &WorkflowTimedSLAReport{Feasible: false, FailedStage: st.StageName}
		}
		if st.ResetClock {
			loStage, hiStage = 0, 0
		}
	}

	if hiTotal > deadlineSLASec {
		hiTotal = deadlineSLASec
	}
	return &WorkflowTimedSLAReport{
		Feasible:        loTotal <= deadlineSLASec,
		MinTotalElapsed: loTotal,
		MaxStageClock:   hiStage,
	}
}
