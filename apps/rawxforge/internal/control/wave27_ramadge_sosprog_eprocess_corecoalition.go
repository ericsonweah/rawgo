package control

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/primitives/corecoalition"
	"github.com/ericsonweah/rawgo/primitives/eprocess"
	"github.com/ericsonweah/rawgo/primitives/ramadge"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/sosprog"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: Ramadge-Wonham Supervisory Control Synthesizer (/deployments + HostAgent)
// ============================================================================

// RunRamadgeSynthesizeInput configures a discrete-event rollout supervisor synthesis.
type RunRamadgeSynthesizeInput struct {
	OrgID        string `json:"org_id"`
	ServerID     string `json:"server_id,omitempty"`
	WorkflowName string `json:"workflow_name"`
	Preset       string `json:"preset"`
}

// RunOrgRamadgeSynthesize computes sup C(K,G) co-evaluated with HostAgent over TLS 1.3 RPC.
func (s *Service) RunOrgRamadgeSynthesize(ctx context.Context, actor *domain.User, in RunRamadgeSynthesizeInput) (domain.RamadgeSupervisorProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "ramadge.synthesize")
	if err != nil {
		return domain.RamadgeSupervisorProofRecord{}, err
	}

	spec := ramadge.PresetPlantSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.WorkflowName))
	var rep *ramadge.SupervisorReport
	hostVerified := false
	serverID := strings.TrimSpace(in.ServerID)

	var targetSrv *domain.Server
	if serverID != "" {
		servers := queryByOrg[domain.Server](ctx, s.Core.DB, domain.TableServers, org.OrgID)
		for i := range servers {
			if servers[i].ServerID == serverID {
				targetSrv = &servers[i]
				break
			}
		}
	}
	if targetSrv == nil {
		targetSrv = s.findFirstOnlineOrgServer(ctx, org.OrgID)
	}
	if targetSrv != nil {
		serverID = targetSrv.ServerID
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, *targetSrv); dErr == nil {
			var hResp agent.SynthesizeHostRamadgeSupervisorResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "SynthesizeHostRamadgeSupervisor", agent.SynthesizeHostRamadgeSupervisorReq{
				Spec: spec,
			}, &hResp, rpc.CallOptions{Version: agent.AgentContractV2})
			_ = cli.Close()
			if rErr == nil && hResp.Report.ProofID != "" {
				rep = &hResp.Report
				hostVerified = true
			}
		}
	}
	if rep == nil {
		localRep, sErr := ramadge.SynthesizeSupremalSupervisor(spec)
		if sErr != nil {
			return domain.RamadgeSupervisorProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, sErr)
		}
		rep = localRep
	}

	trans := make([]domain.RamadgeTransitionItem, len(rep.TransitionAudits))
	for i, t := range rep.TransitionAudits {
		trans[i] = domain.RamadgeTransitionItem{
			FromState:    t.FromState,
			Event:        t.Event,
			ToState:      t.ToState,
			Controllable: t.Controllable,
			Action:       t.Action,
			Reason:       t.Reason,
		}
	}
	states := make([]domain.RamadgeStateItem, len(rep.StateDispositions))
	for i, st := range rep.StateDispositions {
		states[i] = domain.RamadgeStateItem{
			State:  st.State,
			Marked: st.Marked,
			Bad:    st.Bad,
			Status: st.Status,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.RamadgeSupervisorProofRecord{
		ProofID:                 rep.ProofID + "_" + genID("rw")[3:9],
		OrgID:                   org.OrgID,
		ServerID:                serverID,
		WorkflowName:            rep.WorkflowName,
		Preset:                  rep.Preset,
		PlantStatesCount:        rep.PlantStatesCount,
		PlantTransitionsCount:   rep.PlantTransitionsCount,
		ControllableEventsCount: rep.ControllableEventsCount,
		UncontrollableCount:     rep.UncontrollableCount,
		FixedPointIterations:    rep.FixedPointIterations,
		SupremalSafeStatesCount: rep.SupremalSafeStatesCount,
		DisabledControllableCnt: rep.DisabledControllableCnt,
		BlockingTrimmedCount:    rep.BlockingTrimmedCount,
		UncontrollablePrunedCnt: rep.UncontrollablePrunedCnt,
		InitialStateSurvives:    rep.InitialStateSurvives,
		NonblockingVerified:     rep.NonblockingVerified,
		ControllableVerified:    rep.ControllableVerified,
		SafetyScorePct:          rep.SafetyScorePct,
		HostAgentVerified:       hostVerified,
		WitnessCascadePath:      rep.WitnessCascadePath,
		Diagnostic:              rep.Diagnostic,
		TransitionAudits:        trans,
		StateDispositions:       states,
		Verdict:                 rep.Verdict,
		GateAllowed:             rep.GateAllowed,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		SynthesizedBy:           actor.Email,
		SynthesizedAt:           time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.RamadgeSupervisorProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableRamadgeSupervisorProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.RamadgeSupervisorProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateAllowed {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "ramadge_proof", rec.ProofID, "ramadge.synthesize", outcome,
		fmt.Sprintf("Ramadge-Wonham Supervisor %s on %s: safe_states=%d/%d disabled_ctrl=%d host_agent=%v",
			rec.Verdict, rec.WorkflowName, rec.SupremalSafeStatesCount, rec.PlantStatesCount, rec.DisabledControllableCnt, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgRamadgeProofs returns Ramadge-Wonham supervisory control proofs newest-first.
func (s *Service) ListOrgRamadgeProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.RamadgeSupervisorProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "ramadge.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.RamadgeSupervisorProofRecord](ctx, s.Core.DB, domain.TableRamadgeSupervisorProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].SynthesizedAt.After(items[j].SynthesizedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 2: Sum-of-Squares (SOS) & Positivstellensatz Barrier Certifier (/servers)
// ============================================================================

// RunSOSCertifyInput configures a degree-4 polynomial barrier SOS decomposition.
type RunSOSCertifyInput struct {
	OrgID           string `json:"org_id"`
	HostProfileName string `json:"host_profile_name"`
	Preset          string `json:"preset"`
}

// RunOrgSOSCertify optimizes the 6x6 Gram matrix subspace and verifies p(x) = sum_k q_k(x)^2.
func (s *Service) RunOrgSOSCertify(ctx context.Context, actor *domain.User, in RunSOSCertifyInput) (domain.SOSBarrierProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "sosprog.certify")
	if err != nil {
		return domain.SOSBarrierProofRecord{}, err
	}

	spec := sosprog.PresetBarrierPolynomialSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.HostProfileName))
	rep, err := sosprog.CertifySOSPolynomialBarrier(spec)
	if err != nil {
		return domain.SOSBarrierProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	factors := make([]domain.SOSFactorItem, len(rep.SOSFactors))
	for i, f := range rep.SOSFactors {
		factors[i] = domain.SOSFactorItem{
			FactorIndex: f.FactorIndex,
			Eigenvalue:  f.Eigenvalue,
			Expression:  f.Expression,
		}
	}
	gramRows := make([]string, 6)
	for r := 0; r < 6; r++ {
		cols := make([]string, 6)
		for c := 0; c < 6; c++ {
			cols[c] = fmt.Sprintf("%+.3f", rep.GramMatrixRows[r][c])
		}
		gramRows[r] = fmt.Sprintf("%s: [%s]", sosprog.BasisMonomials[r], strings.Join(cols, ", "))
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.SOSBarrierProofRecord{
		ProofID:                 rep.ProofID + "_" + genID("so")[3:9],
		OrgID:                   org.OrgID,
		HostProfileName:         rep.HostProfileName,
		Preset:                  rep.Preset,
		PolynomialDegree:        rep.PolynomialDegree,
		MonomialBasisSize:       rep.MonomialBasisSize,
		SubspaceOptimizationIts: rep.SubspaceOptimizationIts,
		MinGramEigenvalue:       rep.MinGramEigenvalue,
		MaxGramEigenvalue:       rep.MaxGramEigenvalue,
		CholeskyMinPivot:        rep.CholeskyMinPivot,
		ReconstructionMaxErr:    rep.ReconstructionMaxErr,
		GlobalGridMinValue:      rep.GlobalGridMinValue,
		CounterexampleX1:        rep.CounterexampleX1,
		CounterexampleX2:        rep.CounterexampleX2,
		CounterexampleValue:     rep.CounterexampleValue,
		GramPSDVerified:         rep.GramPSDVerified,
		CholeskySucceeded:       rep.CholeskySucceeded,
		MarginScorePct:          rep.MarginScorePct,
		PolynomialFormula:       rep.PolynomialFormula,
		Diagnostic:              rep.Diagnostic,
		SOSFactors:              factors,
		GramRowSummaries:        gramRows,
		Verdict:                 rep.Verdict,
		GateCertified:           rep.GateCertified,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		CertifiedBy:             actor.Email,
		CertifiedAt:             time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.SOSBarrierProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSOSBarrierProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.SOSBarrierProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateCertified {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "sosprog_proof", rec.ProofID, "sosprog.certify", outcome,
		fmt.Sprintf("SOS Positivstellensatz %s on %s: lambda_min=%.4f factors=%d", rec.Verdict, rec.HostProfileName, rec.MinGramEigenvalue, len(rec.SOSFactors)))
	return rec, nil
}

// ListOrgSOSProofs returns SOS polynomial barrier certificates newest-first.
func (s *Service) ListOrgSOSProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.SOSBarrierProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "sosprog.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.SOSBarrierProofRecord](ctx, s.Core.DB, domain.TableSOSBarrierProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].CertifiedAt.After(items[j].CertifiedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 3: Ville's Inequality Martingale e-Process Canary Gate (/observability)
// ============================================================================

// RunEProcessGateInput configures a Shafer-Vovk-Ramdas martingale e-process gate.
type RunEProcessGateInput struct {
	OrgID      string `json:"org_id"`
	CanaryName string `json:"canary_name"`
	Preset     string `json:"preset"`
}

// RunOrgEProcessGate evaluates continuous-peeking betting wealth against Ville's 1/alpha threshold.
func (s *Service) RunOrgEProcessGate(ctx context.Context, actor *domain.User, in RunEProcessGateInput) (domain.EProcessMartingaleRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "eprocess.gate")
	if err != nil {
		return domain.EProcessMartingaleRecord{}, err
	}

	spec := eprocess.PresetEProcessSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.CanaryName))
	rep, err := eprocess.EvaluateMartingaleCanaryGate(spec)
	if err != nil {
		return domain.EProcessMartingaleRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	ckpts := make([]domain.EProcessCheckpointItem, len(rep.Checkpoints))
	for i, c := range rep.Checkpoints {
		ckpts[i] = domain.EProcessCheckpointItem{
			PeekStep:         c.PeekStep,
			PredictableBet:   c.PredictableBet,
			ObservedShift:    c.ObservedShift,
			WealthEt:         c.WealthEt,
			RunningMaxWealth: c.RunningMaxWealth,
			AnytimePValue:    c.AnytimePValue,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)
	cappedWealth := math.Min(rep.MaxWealthReached, rep.VilleThreshold)

	rec := domain.EProcessMartingaleRecord{
		GateID:               rep.GateID + "_" + genID("ep")[3:9],
		OrgID:                org.OrgID,
		CanaryName:           rep.CanaryName,
		Preset:               rep.Preset,
		Alpha:                rep.Alpha,
		VilleThreshold:       rep.VilleThreshold,
		PeeksEvaluated:       rep.PeeksEvaluated,
		FinalWealth:          rep.FinalWealth,
		MaxWealthReached:     rep.MaxWealthReached,
		WealthProgressCapped: cappedWealth,
		AnytimeValidPValue:   rep.AnytimeValidPValue,
		MeanPredictableBet:   rep.MeanPredictableBet,
		FirstCrossingStep:    rep.FirstCrossingStep,
		OptionalStoppingSafe: rep.OptionalStoppingSafe,
		SafetyScorePct:       rep.SafetyScorePct,
		Diagnostic:           rep.Diagnostic,
		Checkpoints:          ckpts,
		Verdict:              rep.Verdict,
		GateHealthy:          rep.GateHealthy,
		ProofDigestSHA256:    rep.ProofDigestSHA256,
		ProofHeadHex:         headHex,
		ProofTailHex:         tailHex,
		EvaluatedBy:          actor.Email,
		EvaluatedAt:          time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.EProcessMartingaleRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableEProcessMartingales, rec.GateID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.EProcessMartingaleRecord{}, err
	}

	outcome := "allow"
	if !rec.GateHealthy {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "eprocess_gate", rec.GateID, "eprocess.gate", outcome,
		fmt.Sprintf("Ville Martingale e-Process %s on %s: max_wealth=%.2f/20.0 anytime_p=%.4f", rec.Verdict, rec.CanaryName, rec.MaxWealthReached, rec.AnytimeValidPValue))
	return rec, nil
}

// ListOrgEProcessGates returns Ville martingale e-process canary evaluations newest-first.
func (s *Service) ListOrgEProcessGates(ctx context.Context, actor *domain.User, orgID string) ([]domain.EProcessMartingaleRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "eprocess.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.EProcessMartingaleRecord](ctx, s.Core.DB, domain.TableEProcessMartingales, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].EvaluatedAt.After(items[j].EvaluatedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 4: Bondareva-Shapley Core & Nucleolus Cost-Sharing Certifier (/billing)
// ============================================================================

// RunCoalitionSolveInput configures a cooperative multi-tenant cost-sharing audit.
type RunCoalitionSolveInput struct {
	OrgID    string `json:"org_id"`
	PoolName string `json:"pool_name"`
	Preset   string `json:"preset"`
}

// RunOrgCoalitionSolve computes Shapley values, Least-Core epsilon*, and Schmeidler's Nucleolus.
func (s *Service) RunOrgCoalitionSolve(ctx context.Context, actor *domain.User, in RunCoalitionSolveInput) (domain.CoreCoalitionAllocationRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "corecoalition.solve")
	if err != nil {
		return domain.CoreCoalitionAllocationRecord{}, err
	}

	spec := corecoalition.PresetCooperativeCostSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PoolName))
	rep, err := corecoalition.SolveCoreAndNucleolus(spec)
	if err != nil {
		return domain.CoreCoalitionAllocationRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	shares := make([]domain.CoalitionTenantShareItem, len(rep.TenantShares))
	for i, sh := range rep.TenantShares {
		shares[i] = domain.CoalitionTenantShareItem{
			TenantID:         sh.TenantID,
			StandAloneCents:  int64(math.Round(sh.StandAloneCents)),
			ShapleyCents:     int64(math.Round(sh.ShapleyCents)),
			NucleolusCents:   int64(math.Round(sh.NucleolusCents)),
			EvaluatedCents:   int64(math.Round(sh.EvaluatedCents)),
			SavingsVsSoloPct: sh.SavingsVsSoloPct,
		}
	}
	subs := make([]domain.CoalitionSubgroupItem, len(rep.CoalitionAudits))
	for i, ca := range rep.CoalitionAudits {
		subs[i] = domain.CoalitionSubgroupItem{
			CoalitionLabel:    ca.CoalitionLabel,
			MemberCount:       ca.MemberCount,
			StandAloneCents:   int64(math.Round(ca.StandAloneCents)),
			AllocatedSumCents: int64(math.Round(ca.AllocatedSumCents)),
			NucleolusSumCents: int64(math.Round(ca.NucleolusSumCents)),
			ExcessCents:       int64(math.Round(ca.ExcessCents)),
			TightOrBlocking:   ca.TightOrBlocking,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.CoreCoalitionAllocationRecord{
		AllocationID:            rep.AllocationID + "_" + genID("cc")[3:9],
		OrgID:                   org.OrgID,
		PoolName:                rep.PoolName,
		Preset:                  rep.Preset,
		TenantsCount:            rep.TenantsCount,
		ProperCoalitionsCount:   rep.ProperCoalitionsCount,
		GrandCoalitionCostCents: int64(math.Round(rep.GrandCoalitionCostCents)),
		StandAloneTotalCents:    int64(math.Round(rep.StandAloneTotalCents)),
		LeastCoreEpsilonCents:   int64(math.Round(rep.LeastCoreEpsilonCents)),
		EvaluatedMaxExcessCents: int64(math.Round(rep.EvaluatedMaxExcessCents)),
		BlockingCoalitionsCount: rep.BlockingCoalitionsCount,
		CoreNonEmpty:            rep.CoreNonEmpty,
		AllocationInCore:        rep.AllocationInCore,
		BudgetBalanced:          rep.BudgetBalanced,
		StabilityScorePct:       rep.StabilityScorePct,
		WorstCoalitionWitness:   rep.WorstCoalitionWitness,
		Diagnostic:              rep.Diagnostic,
		TenantShares:            shares,
		CoalitionAudits:         subs,
		Verdict:                 rep.Verdict,
		GateStable:              rep.GateStable,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		SolvedBy:                actor.Email,
		SolvedAt:                time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.CoreCoalitionAllocationRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableCoreCoalitionAllocations, rec.AllocationID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.CoreCoalitionAllocationRecord{}, err
	}

	outcome := "allow"
	if !rec.GateStable {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "corecoalition_allocation", rec.AllocationID, "corecoalition.solve", outcome,
		fmt.Sprintf("Bondareva-Shapley Core/Nucleolus %s on %s: epsilon*=%dc blocking=%d", rec.Verdict, rec.PoolName, rec.LeastCoreEpsilonCents, rec.BlockingCoalitionsCount))
	return rec, nil
}

// ListOrgCoalitionAllocations returns Bondareva-Shapley Core & Nucleolus allocations newest-first.
func (s *Service) ListOrgCoalitionAllocations(ctx context.Context, actor *domain.User, orgID string) ([]domain.CoreCoalitionAllocationRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "corecoalition.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.CoreCoalitionAllocationRecord](ctx, s.Core.DB, domain.TableCoreCoalitionAllocations, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].SolvedAt.After(items[j].SolvedAt)
	})
	return items, nil
}
