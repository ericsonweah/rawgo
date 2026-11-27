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
	"github.com/ericsonweah/rawgo/primitives/cegar"
	"github.com/ericsonweah/rawgo/primitives/cmdp"
	"github.com/ericsonweah/rawgo/primitives/maxplus"
	"github.com/ericsonweah/rawgo/primitives/mirrorprox"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: Max-Plus Tropical Semiring & Karp Cycle-Mean TEG (/deployments + HostAgent)
// ============================================================================

// RunMaxPlusAnalyzeInput configures a tropical Timed Event-Graph release pipeline check.
type RunMaxPlusAnalyzeInput struct {
	OrgID        string `json:"org_id"`
	ServerID     string `json:"server_id,omitempty"`
	PipelineName string `json:"pipeline_name"`
	Preset       string `json:"preset"`
}

// RunOrgMaxPlusAnalyze evaluates Karp maximum cycle mean and Kleene star slacks co-verified on HostAgent.
func (s *Service) RunOrgMaxPlusAnalyze(ctx context.Context, actor *domain.User, in RunMaxPlusAnalyzeInput) (domain.MaxPlusProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "maxplus.analyze")
	if err != nil {
		return domain.MaxPlusProofRecord{}, err
	}

	spec := maxplus.PresetMaxPlusSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PipelineName))
	var rep *maxplus.MaxPlusReport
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
			var hResp agent.AnalyzeHostTropicalEventGraphResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "AnalyzeHostTropicalEventGraph", agent.AnalyzeHostTropicalEventGraphReq{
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
		localRep, mErr := maxplus.AnalyzeTropicalEventGraph(spec)
		if mErr != nil {
			return domain.MaxPlusProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, mErr)
		}
		rep = localRep
	}

	stages := make([]domain.MaxPlusStageItem, len(rep.StageAudits))
	for i, sa := range rep.StageAudits {
		stages[i] = domain.MaxPlusStageItem{
			StageIndex:      sa.StageIndex,
			StageName:       sa.StageName,
			EarliestEpochMS: sa.EarliestEpochMS,
			LatestEpochMS:   sa.LatestEpochMS,
			SlackMS:         sa.SlackMS,
			EigenCoordV:     sa.EigenCoordV,
			OnCriticalCycle: sa.OnCriticalCycle,
		}
	}
	circuits := make([]domain.MaxPlusCircuitItem, len(rep.TopCircuits))
	for i, tc := range rep.TopCircuits {
		circuits[i] = domain.MaxPlusCircuitItem{
			CircuitLabel: tc.CircuitLabel,
			LengthEdges:  tc.LengthEdges,
			TotalWeight:  tc.TotalWeight,
			CycleMeanMS:  tc.CycleMeanMS,
			IsCritical:   tc.IsCritical,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.MaxPlusProofRecord{
		ProofID:                rep.ProofID + "_" + genID("mp")[3:9],
		OrgID:                  org.OrgID,
		ServerID:               serverID,
		PipelineName:           rep.PipelineName,
		Preset:                 rep.Preset,
		StagesCount:            rep.StagesCount,
		ArcsCount:              rep.ArcsCount,
		KarpCycleMeanMS:        rep.KarpCycleMeanMS,
		ExactEnumeratedMeanMS:  rep.ExactEnumeratedMeanMS,
		CyclePeriodBudgetMS:    rep.CyclePeriodBudgetMS,
		ThroughputCyclesPerMin: rep.ThroughputCyclesPerMin,
		BudgetUtilizationPct:   rep.BudgetUtilizationPct,
		CriticalCircuit:        rep.CriticalCircuit,
		CriticalStagesCount:    rep.CriticalStagesCount,
		EigenvectorResidual:    rep.EigenvectorResidual,
		KarpExactAgreement:     rep.KarpExactAgreement,
		KleeneStarConverged:    rep.KleeneStarConverged,
		EigenEquationVerified:  rep.EigenEquationVerified,
		PerformanceScorePct:    rep.PerformanceScorePct,
		HostAgentVerified:      hostVerified,
		Diagnostic:             rep.Diagnostic,
		StageAudits:            stages,
		TopCircuits:            circuits,
		Verdict:                rep.Verdict,
		GateSafe:               rep.GateSafe,
		ProofDigestSHA256:      rep.ProofDigestSHA256,
		ProofHeadHex:           headHex,
		ProofTailHex:           tailHex,
		AnalyzedBy:             actor.Email,
		AnalyzedAt:             time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.MaxPlusProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableMaxPlusProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.MaxPlusProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "maxplus_proof", rec.ProofID, "maxplus.analyze", outcome,
		fmt.Sprintf("Max-Plus TEG %s on %s: lambda*=%.2fms/%.1fms (%s) host_agent=%v",
			rec.Verdict, rec.PipelineName, rec.KarpCycleMeanMS, rec.CyclePeriodBudgetMS, rec.CriticalCircuit, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgMaxPlusProofs returns Max-Plus tropical TEG proofs newest-first.
func (s *Service) ListOrgMaxPlusProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.MaxPlusProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "maxplus.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.MaxPlusProofRecord](ctx, s.Core.DB, domain.TableMaxPlusProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].AnalyzedAt.After(items[j].AnalyzedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 2: Altman Occupation-Measure CMDP Controller (/servers + HostAgent)
// ============================================================================

// RunCMDPSolveInput configures a multi-constraint host autoscaling CMDP solve.
type RunCMDPSolveInput struct {
	OrgID      string `json:"org_id"`
	ServerID   string `json:"server_id,omitempty"`
	PolicyName string `json:"policy_name"`
	Preset     string `json:"preset"`
}

// RunOrgCMDPSolve solves the Altman occupation-measure LP co-verified on HostAgent.
func (s *Service) RunOrgCMDPSolve(ctx context.Context, actor *domain.User, in RunCMDPSolveInput) (domain.CMDPPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "cmdp.solve")
	if err != nil {
		return domain.CMDPPlanRecord{}, err
	}

	spec := cmdp.PresetCMDPSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PolicyName))
	var rep *cmdp.CMDPReport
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
			var hResp agent.SolveHostCMDPControllerResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "SolveHostCMDPController", agent.SolveHostCMDPControllerReq{
				Spec: spec,
			}, &hResp, rpc.CallOptions{Version: agent.AgentContractV2})
			_ = cli.Close()
			if rErr == nil && hResp.Report.PlanID != "" {
				rep = &hResp.Report
				hostVerified = true
			}
		}
	}
	if rep == nil {
		localRep, cErr := cmdp.SolveCMDPController(spec)
		if cErr != nil {
			return domain.CMDPPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	policies := make([]domain.CMDPStatePolicyItem, len(rep.StatePolicies))
	for i, sp := range rep.StatePolicies {
		policies[i] = domain.CMDPStatePolicyItem{
			StateIndex:     sp.StateIndex,
			StateName:      sp.StateName,
			VisitationMass: sp.VisitationMass,
			DominantAction: sp.DominantAction,
			DominantProb:   sp.DominantProb,
			ActionProbs:    sp.ActionProbs,
			IsRandomized:   sp.IsRandomized,
		}
	}
	constraints := make([]domain.CMDPConstraintItem, len(rep.ConstraintAudits))
	for i, ca := range rep.ConstraintAudits {
		clamped := int(math.Round(math.Max(0, math.Min(100, ca.UtilizationPct))))
		constraints[i] = domain.CMDPConstraintItem{
			ConstraintName:   ca.ConstraintName,
			ExpectedCost:     ca.ExpectedCost,
			BudgetCap:        ca.BudgetCap,
			UtilizationPct:   ca.UtilizationPct,
			ClampedBarPct:    clamped,
			ShadowLambdaStar: ca.ShadowLambdaStar,
			BindingActive:    ca.BindingActive,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.CMDPPlanRecord{
		PlanID:                rep.PlanID + "_" + genID("cm")[3:9],
		OrgID:                 org.OrgID,
		ServerID:              serverID,
		PolicyName:            rep.PolicyName,
		Preset:                rep.Preset,
		StatesCount:           rep.StatesCount,
		ActionsCount:          rep.ActionsCount,
		SimplexPivots:         rep.SimplexPivots,
		ExpectedThroughput:    rep.ExpectedThroughput,
		ExpectedLatencyMS:     rep.ExpectedLatencyMS,
		LatencyBudgetMS:       rep.LatencyBudgetMS,
		ExpectedPowerWatts:    rep.ExpectedPowerWatts,
		PowerBudgetWatts:      rep.PowerBudgetWatts,
		DualLambdaLatency:     rep.DualLambdaLatency,
		DualLambdaPower:       rep.DualLambdaPower,
		StrongDualityGap:      rep.StrongDualityGap,
		RandomizedStatesCount: rep.RandomizedStatesCount,
		PrimalFeasible:        rep.PrimalFeasible,
		StrongDualityVerified: rep.StrongDualityVerified,
		AltmanTheoremVerified: rep.AltmanTheoremVerified,
		OptimalityScorePct:    rep.OptimalityScorePct,
		HostAgentVerified:     hostVerified,
		Diagnostic:            rep.Diagnostic,
		StatePolicies:         policies,
		ConstraintAudits:      constraints,
		Verdict:               rep.Verdict,
		GateSafe:              rep.GateSafe,
		ProofDigestSHA256:     rep.ProofDigestSHA256,
		ProofHeadHex:          headHex,
		ProofTailHex:          tailHex,
		SolvedBy:              actor.Email,
		SolvedAt:              time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.CMDPPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableCMDPPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.CMDPPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "cmdp_plan", rec.PlanID, "cmdp.solve", outcome,
		fmt.Sprintf("Altman CMDP %s on %s: E[R]=%.2f lat=%.2f/%.1fms pwr=%.1f/%.1fW host_agent=%v",
			rec.Verdict, rec.PolicyName, rec.ExpectedThroughput, rec.ExpectedLatencyMS, rec.LatencyBudgetMS, rec.ExpectedPowerWatts, rec.PowerBudgetWatts, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgCMDPPlans returns Altman CMDP controller plans newest-first.
func (s *Service) ListOrgCMDPPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.CMDPPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "cmdp.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.CMDPPlanRecord](ctx, s.Core.DB, domain.TableCMDPPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].SolvedAt.After(items[j].SolvedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 3: CEGAR & Craig Interpolation Security Verifier (/organizations)
// ============================================================================

// RunCEGARVerifyInput configures a CEGAR predicate-abstraction & Craig interpolation check.
type RunCEGARVerifyInput struct {
	OrgID     string `json:"org_id"`
	ModelName string `json:"model_name"`
	Preset    string `json:"preset"`
}

// RunOrgCEGARVerify executes existential predicate abstraction and Craig interpolation refinement.
func (s *Service) RunOrgCEGARVerify(ctx context.Context, actor *domain.User, in RunCEGARVerifyInput) (domain.CEGARProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "cegar.verify")
	if err != nil {
		return domain.CEGARProofRecord{}, err
	}

	spec := cegar.PresetCEGARSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ModelName))
	rep, err := cegar.VerifyCEGARModel(spec)
	if err != nil {
		return domain.CEGARProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	rounds := make([]domain.CEGARRoundItem, len(rep.Rounds))
	for i, rd := range rep.Rounds {
		rounds[i] = domain.CEGARRoundItem{
			Round:                 rd.Round,
			PredicatesActive:      rd.PredicatesActive,
			AbstractStatesCount:   rd.AbstractStatesCount,
			AbstractPathLength:    rd.AbstractPathLength,
			SpuriousPivotStep:     rd.SpuriousPivotStep,
			InterpolantDiscovered: rd.InterpolantDiscovered,
			Status:                rd.Status,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.CEGARProofRecord{
		ProofID:                     rep.ProofID + "_" + genID("cg")[3:9],
		OrgID:                       org.OrgID,
		ModelName:                   rep.ModelName,
		Preset:                      rep.Preset,
		ConcreteUniverseSize:        rep.ConcreteUniverseSize,
		InitialPredicatesCount:      rep.InitialPredicatesCount,
		FinalPredicatesCount:        rep.FinalPredicatesCount,
		RefinementRoundsUsed:        rep.RefinementRoundsUsed,
		FinalAbstractStatesCount:    rep.FinalAbstractStatesCount,
		SpuriousTracesEliminated:    rep.SpuriousTracesEliminated,
		InterpolantsSoundVerified:   rep.InterpolantsSoundVerified,
		InductiveSafetyProved:       rep.InductiveSafetyProved,
		AssuranceScorePct:           rep.AssuranceScorePct,
		DiscoveredInterpolants:      rep.DiscoveredInterpolants,
		ConcreteCounterexampleTrace: rep.ConcreteCounterexampleTrace,
		Diagnostic:                  rep.Diagnostic,
		Rounds:                      rounds,
		Verdict:                     rep.Verdict,
		GateSafe:                    rep.GateSafe,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		ProofHeadHex:                headHex,
		ProofTailHex:                tailHex,
		VerifiedBy:                  actor.Email,
		VerifiedAt:                  time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.CEGARProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableCEGARProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.CEGARProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "cegar_proof", rec.ProofID, "cegar.verify", outcome,
		fmt.Sprintf("CEGAR Craig Interpolation %s on %s: rounds=%d predicates=%d spurious_eliminated=%d",
			rec.Verdict, rec.ModelName, rec.RefinementRoundsUsed, rec.FinalPredicatesCount, rec.SpuriousTracesEliminated))
	return rec, nil
}

// ListOrgCEGARProofs returns CEGAR & Craig interpolation proofs newest-first.
func (s *Service) ListOrgCEGARProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.CEGARProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "cegar.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.CEGARProofRecord](ctx, s.Core.DB, domain.TableCEGARProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].VerifiedAt.After(items[j].VerifiedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 4: Nemirovski Mirror-Prox KL-Simplex Saddle Optimizer (/networking)
// ============================================================================

// RunMirrorProxInput configures a KL-simplex adversarial traffic-engineering routing solve.
type RunMirrorProxInput struct {
	OrgID    string `json:"org_id"`
	MeshName string `json:"mesh_name"`
	Preset   string `json:"preset"`
}

// RunOrgMirrorProxOptimize executes Nemirovski extra-gradient Mirror-Prox on Delta_n x Delta_m.
func (s *Service) RunOrgMirrorProxOptimize(ctx context.Context, actor *domain.User, in RunMirrorProxInput) (domain.MirrorProxPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "mirrorprox.optimize")
	if err != nil {
		return domain.MirrorProxPlanRecord{}, err
	}

	spec := mirrorprox.PresetMirrorProxSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.MeshName))
	rep, err := mirrorprox.SolveMirrorProxSaddle(spec)
	if err != nil {
		return domain.MirrorProxPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	routes := make([]domain.MirrorProxRouteItem, len(rep.RouteAllocations))
	for i, ra := range rep.RouteAllocations {
		routes[i] = domain.MirrorProxRouteItem{
			RouteIndex:         ra.RouteIndex,
			RouteName:          ra.RouteName,
			OptimalWeightPct:   ra.OptimalWeightPct,
			ExpectedLatencyMS:  ra.ExpectedLatencyMS,
			PureWorstLatencyMS: ra.PureWorstLatencyMS,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.MirrorProxPlanRecord{
		PlanID:                   rep.PlanID + "_" + genID("mx")[3:9],
		OrgID:                    org.OrgID,
		MeshName:                 rep.MeshName,
		Preset:                   rep.Preset,
		RoutesCount:              rep.RoutesCount,
		AdversaryModesCount:      rep.AdversaryModesCount,
		IterationsExecuted:       rep.IterationsExecuted,
		StepSizeEta:              rep.StepSizeEta,
		SaddleValueMS:            rep.SaddleValueMS,
		PrimalWorstCaseMS:        rep.PrimalWorstCaseMS,
		DualBestResponseFloorMS:  rep.DualBestResponseFloorMS,
		DualityGapMS:             rep.DualityGapMS,
		NemirovskiBoundMS:        rep.NemirovskiBoundMS,
		NaivePureRouteWorstMS:    rep.NaivePureRouteWorstMS,
		MinimaxGainMS:            rep.MinimaxGainMS,
		SLALatencyCapMS:          rep.SLALatencyCapMS,
		BregmanKLDivergenceNats:  rep.BregmanKLDivergenceNats,
		DominantAdversaryMode:    rep.DominantAdversaryMode,
		NemirovskiBoundSatisfied: rep.NemirovskiBoundSatisfied,
		SimplexConservationValid: rep.SimplexConservationValid,
		ResilienceScorePct:       rep.ResilienceScorePct,
		Diagnostic:               rep.Diagnostic,
		RouteAllocations:         routes,
		Verdict:                  rep.Verdict,
		GateHealthy:              rep.GateHealthy,
		ProofDigestSHA256:        rep.ProofDigestSHA256,
		ProofHeadHex:             headHex,
		ProofTailHex:             tailHex,
		OptimizedBy:              actor.Email,
		OptimizedAt:              time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.MirrorProxPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableMirrorProxPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.MirrorProxPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateHealthy {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "mirrorprox_plan", rec.PlanID, "mirrorprox.optimize", outcome,
		fmt.Sprintf("Mirror-Prox KL Saddle %s on %s: worst=%.2fms/%.1fms gap=%.4fms",
			rec.Verdict, rec.MeshName, rec.PrimalWorstCaseMS, rec.SLALatencyCapMS, rec.DualityGapMS))
	return rec, nil
}

// ListOrgMirrorProxPlans returns Nemirovski Mirror-Prox routing plans newest-first.
func (s *Service) ListOrgMirrorProxPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.MirrorProxPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "mirrorprox.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.MirrorProxPlanRecord](ctx, s.Core.DB, domain.TableMirrorProxPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].OptimizedAt.After(items[j].OptimizedAt)
	})
	return items, nil
}
