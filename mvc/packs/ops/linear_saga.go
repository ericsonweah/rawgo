package ops

import (
	"context"
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/mtl"
	"github.com/ericsonweah/rawgo/primitives/sessiontype"
	"github.com/ericsonweah/rawgo/primitives/workflow"
)

// LinearSagaSpec couples a Girard Intuitionistic Linear Logic resource contract and an optional
// Honda-Yoshida-Carbone multiparty choreography with a durable event-sourced workflow definition.
type LinearSagaSpec struct {
	Sequent      sessiontype.LinearSequentRequest `json:"sequent"`
	Choreography *sessiontype.GlobalType          `json:"choreography,omitempty"`
}

// LinearSagaRegistration records the static formal proofs verifying a registered linear saga.
type LinearSagaRegistration struct {
	WorkflowName       string                                    `json:"workflow_name"`
	LinearProof        sessiontype.LinearSequentResult           `json:"linear_proof"`
	ChoreographyReport *sessiontype.MultipartyVerificationReport `json:"choreography_report,omitempty"`
}

// VerifyLinearSagaSpec statically checks a LinearSagaSpec using Girard ILL sequent proof search
// (rejecting Weakening resource leaks and Contraction double-spends) and multiparty deadlock-freedom.
func VerifyLinearSagaSpec(name string, spec LinearSagaSpec) (*LinearSagaRegistration, error) {
	proof := sessiontype.ProveLinearSequent(spec.Sequent)
	if !proof.Provable {
		return &LinearSagaRegistration{
			WorkflowName: name,
			LinearProof:  proof,
		}, fmt.Errorf("ops/linear-saga: %s failed Girard ILL verification (%s): %s",
			name, proof.ViolationKind, proof.ViolationExplanation)
	}

	var choreoRep *sessiontype.MultipartyVerificationReport
	if spec.Choreography != nil {
		rep, err := sessiontype.VerifyMultipartyChoreography(spec.Choreography)
		if err != nil {
			return nil, fmt.Errorf("ops/linear-saga: %s failed multiparty projection: %w", name, err)
		}
		if !rep.DeadlockFree {
			return nil, fmt.Errorf("ops/linear-saga: %s has multiparty deadlock at %s", name, rep.DeadlockedStateDesc)
		}
		choreoRep = &rep
	}

	return &LinearSagaRegistration{
		WorkflowName:       name,
		LinearProof:        proof,
		ChoreographyReport: choreoRep,
	}, nil
}

// VerifyAndRegisterLinearSaga proves a LinearSagaSpec statically and registers fn onto Pack.Workflows.
func (p *Pack) VerifyAndRegisterLinearSaga(name string, spec LinearSagaSpec, fn workflow.WorkflowFunc) (*LinearSagaRegistration, error) {
	reg, err := VerifyLinearSagaSpec(name, spec)
	if err != nil {
		return reg, err
	}
	if p.Workflows != nil && fn != nil {
		p.Workflows.RegisterWorkflow(name, fn)
	}
	return reg, nil
}

// ReconcileQuarantinedSaga resolves a StatusQuarantined linear token on Pack.Workflows and replays the run.
func (p *Pack) ReconcileQuarantinedSaga(ctx context.Context, runID, tokenID string, resolution workflow.QuarantineResolution, details map[string]any) (workflow.WorkflowRun, error) {
	return p.Workflows.ResolveQuarantinedToken(ctx, runID, tokenID, resolution, details)
}

// EvaluateSagaFleetSLA evaluates a quantitative Metric Temporal Logic SLA specification across saga traces.
func EvaluateSagaFleetSLA(traces []mtl.NamedSignalTrace, horizon, maxLatencyMs, settleDeadline float64) mtl.SLABatchReport {
	spec := mtl.BuildLinearSagaSLASpec(horizon, maxLatencyMs, settleDeadline)
	return mtl.EvaluateSLARobustnessBatch(traces, spec)
}
