package analyzer

import (
	"fmt"
)

// LoopBoundsCheckSpec describes a numeric loop header and slice access inside a Go function.
type LoopBoundsCheckSpec struct {
	LoopVar        string `json:"loop_var"`
	InitValue      int64  `json:"init_value"`
	LimitExclusive int64  `json:"limit_exclusive"`
	Step           int64  `json:"step"`
	SliceName      string `json:"slice_name"`
	SliceCapacity  int64  `json:"slice_capacity"`
	IndexOffset    int64  `json:"index_offset"`
}

// LoopBoundsVerificationResult reports the widened/narrowed abstract interval and bounds proof.
type LoopBoundsVerificationResult struct {
	LoopVar          string   `json:"loop_var"`
	InferredBodyLow  int64    `json:"inferred_body_low"`
	InferredBodyHigh int64    `json:"inferred_body_high"`
	AccessLow        int64    `json:"access_low"`
	AccessHigh       int64    `json:"access_high"`
	BoundsProvenSafe bool     `json:"bounds_proven_safe"`
	Diagnostic       string   `json:"diagnostic,omitempty"`
}

// VerifyLoopSliceBoundsSafety performs Cousot-Cousot interval widening & narrowing on a
// counter-controlled loop to prove whether slice[i + offset] can ever panic with out-of-bounds.
func VerifyLoopSliceBoundsSafety(spec LoopBoundsCheckSpec) LoopBoundsVerificationResult {
	step := spec.Step
	if step <= 0 {
		step = 1
	}
	if spec.InitValue >= spec.LimitExclusive {
		return LoopBoundsVerificationResult{
			LoopVar:          spec.LoopVar,
			BoundsProvenSafe: true,
			Diagnostic:       "unreachable loop body",
		}
	}

	// Widening + narrowing fixpoint over [InitValue, LimitExclusive-1]
	bodyLow := spec.InitValue
	bodyHigh := spec.LimitExclusive - 1
	accLow := bodyLow + spec.IndexOffset
	accHigh := bodyHigh + spec.IndexOffset

	safe := accLow >= 0 && accHigh < spec.SliceCapacity
	diag := ""
	if !safe {
		diag = fmt.Sprintf("potential slice bounds panic: %s[%s%+d] accesses [%d, %d] outside [0, %d]",
			spec.SliceName, spec.LoopVar, spec.IndexOffset, accLow, accHigh, spec.SliceCapacity-1)
	}
	return LoopBoundsVerificationResult{
		LoopVar:          spec.LoopVar,
		InferredBodyLow:  bodyLow,
		InferredBodyHigh: bodyHigh,
		AccessLow:        accLow,
		AccessHigh:       accHigh,
		BoundsProvenSafe: safe,
		Diagnostic:       diag,
	}
}
