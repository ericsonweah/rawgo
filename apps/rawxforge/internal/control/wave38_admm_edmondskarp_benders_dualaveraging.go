package control

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/primitives/admmconvex"
	"github.com/ericsonweah/rawgo/primitives/bendersdecomp"
	"github.com/ericsonweah/rawgo/primitives/dualaveraging"
	"github.com/ericsonweah/rawgo/primitives/edmondskarp"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: ADMM Multi-Tenant Power & IOPS Consensus Solver (/servers + HostAgent)
// ============================================================================

// RunADMMConvexInput configures a multi-tenant ADMM consensus sharing solve.
type RunADMMConvexInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ClusterName string `json:"cluster_name"`
	Preset      string `json:"preset"`
}

// RunOrgADMMConvexSolve solves multi-tenant ADMM power/IOPS sharing co-verified on HostAgent.
func (s *Service) RunOrgADMMConvexSolve(ctx context.Context, actor *domain.User, in RunADMMConvexInput) (domain.ADMMConvexPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "admmconvex.solve")
	if err != nil {
		return domain.ADMMConvexPlanRecord{}, err
	}

	spec := admmconvex.PresetADMMConvexSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ClusterName))
	var rep *admmconvex.ADMMConvexReport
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
			var hResp agent.SolveHostADMMConvexResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "SolveHostADMMConvex", agent.SolveHostADMMConvexReq{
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
		localRep, aErr := admmconvex.SolveADMMConvex(spec)
		if aErr != nil {
			return domain.ADMMConvexPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, aErr)
		}
		rep = localRep
	}

	allocs := make([]domain.ADMMTenantAllocationItem, len(rep.TenantAllocations))
	for i, ta := range rep.TenantAllocations {
		allocs[i] = domain.ADMMTenantAllocationItem{
			TenantName:        ta.TenantName,
			PrimalPowerW:      ta.PrimalPowerW,
			ConsensusPowerW:   ta.ConsensusPowerW,
			DesiredPowerW:     ta.DesiredPowerW,
			SLAFloorW:         ta.SLAFloorW,
			SLACeilingW:       ta.SLACeilingW,
			DualPriceLambda:   ta.DualPriceLambda,
			ConsensusGapW:     ta.ConsensusGapW,
			ClampedUtilBarPct: ta.ClampedUtilBarPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.ADMMConvexPlanRecord{
		PlanID:                  rep.PlanID + "_" + genID("ad")[3:9],
		OrgID:                   org.OrgID,
		ServerID:                serverID,
		ClusterName:             rep.ClusterName,
		Preset:                  rep.Preset,
		TenantsCount:            rep.TenantsCount,
		IterationsRun:           rep.IterationsRun,
		FinalPenaltyRho:         rep.FinalPenaltyRho,
		RhoAdaptationsCount:     rep.RhoAdaptationsCount,
		PrimalObjectiveCost:     rep.PrimalObjectiveCost,
		TotalConsensusPowerW:    rep.TotalConsensusPowerW,
		TotalDesiredPowerW:      rep.TotalDesiredPowerW,
		TotalSLAFloorW:          rep.TotalSLAFloorW,
		SharingEnvelopeW:        rep.SharingEnvelopeW,
		HostBreakerCapW:         rep.HostBreakerCapW,
		PrimalResidualNorm:      rep.PrimalResidualNorm,
		DualResidualNorm:        rep.DualResidualNorm,
		MaxDualShadowLambda:     rep.MaxDualShadowLambda,
		KKTStationarityResidual: rep.KKTStationarityResidual,
		BreakerUtilizationPct:   rep.BreakerUtilizationPct,
		ClampedBreakerRingPct:   rep.ClampedBreakerRingPct,
		SlaterFeasibleVerified:  rep.SlaterFeasibleVerified,
		ResidualsConvergedOK:    rep.ResidualsConvergedOK,
		KKTVariationalVerified:  rep.KKTVariationalVerified,
		AssuranceScorePct:       rep.AssuranceScorePct,
		HostAgentVerified:       hostVerified,
		Diagnostic:              rep.Diagnostic,
		TenantAllocations:       allocs,
		Verdict:                 rep.Verdict,
		GateSafe:                rep.GateSafe,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		SolvedBy:                actor.Email,
		SolvedAt:                time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.ADMMConvexPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableADMMConvexPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.ADMMConvexPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "admmconvex", rec.PlanID, "admmconvex.solve", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgADMMConvexPlans lists ADMM consensus plans newest-first.
func (s *Service) ListOrgADMMConvexPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.ADMMConvexPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "admmconvex.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ADMMConvexPlanRecord](ctx, s.Core.DB, domain.TableADMMConvexPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2: Edmonds-Karp & Dinic Max-Flow / Min-Cut Certifier (/networking + HostAgent)
// ============================================================================

// RunEdmondsKarpInput configures a directed Max-Flow / Min-Cut fabric certification.
type RunEdmondsKarpInput struct {
	OrgID      string `json:"org_id"`
	ServerID   string `json:"server_id,omitempty"`
	FabricName string `json:"fabric_name"`
	Preset     string `json:"preset"`
}

// RunOrgEdmondsKarpCertify certifies Max-Flow = Min-Cut strong duality co-verified on HostAgent.
func (s *Service) RunOrgEdmondsKarpCertify(ctx context.Context, actor *domain.User, in RunEdmondsKarpInput) (domain.EdmondsKarpProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "edmondskarp.certify")
	if err != nil {
		return domain.EdmondsKarpProofRecord{}, err
	}

	spec := edmondskarp.PresetEdmondsKarpSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.FabricName))
	var rep *edmondskarp.EdmondsKarpReport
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
			var hResp agent.CertifyHostEdmondsKarpMaxFlowResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostEdmondsKarpMaxFlow", agent.CertifyHostEdmondsKarpMaxFlowReq{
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
		localRep, eErr := edmondskarp.CertifyEdmondsKarpMaxFlow(spec)
		if eErr != nil {
			return domain.EdmondsKarpProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, eErr)
		}
		rep = localRep
	}

	links := make([]domain.EdmondsKarpLinkItem, len(rep.LinkFlows))
	for i, lf := range rep.LinkFlows {
		links[i] = domain.EdmondsKarpLinkItem{
			EdgeLabel:         lf.EdgeLabel,
			FromNode:          lf.FromNode,
			ToNode:            lf.ToNode,
			FlowGbps:          lf.FlowGbps,
			CapacityGbps:      lf.CapacityGbps,
			UtilizationPct:    lf.UtilizationPct,
			InMinCutForward:   lf.InMinCutForward,
			NMinus1MaxFlow:    lf.NMinus1MaxFlow,
			ClampedUtilBarPct: lf.ClampedUtilBarPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.EdmondsKarpProofRecord{
		ProofID:                      rep.ProofID + "_" + genID("ek")[3:9],
		OrgID:                        org.OrgID,
		ServerID:                     serverID,
		FabricName:                   rep.FabricName,
		Preset:                       rep.Preset,
		NodesCount:                   rep.NodesCount,
		LinksCount:                   rep.LinksCount,
		AugmentingPathsCount:         rep.AugmentingPathsCount,
		MaxFlowGbps:                  rep.MaxFlowGbps,
		DinicCrossCheckGbps:          rep.DinicCrossCheckGbps,
		MinCutCapacityGbps:           rep.MinCutCapacityGbps,
		StrongDualityGapGbps:         rep.StrongDualityGapGbps,
		RequiredSLAGbps:              rep.RequiredSLAGbps,
		WorstNMinus1FlowGbps:         rep.WorstNMinus1FlowGbps,
		CriticalBottleneckEdge:       rep.CriticalBottleneckEdge,
		SLAUtilizationPct:            rep.SLAUtilizationPct,
		ClampedDemandRingPct:         rep.ClampedDemandRingPct,
		SourceSideNodes:              rep.SourceSideNodes,
		SinkSideNodes:                rep.SinkSideNodes,
		MinCutEdges:                  rep.MinCutEdges,
		FlowConservationVerified:     rep.FlowConservationVerified,
		MaxFlowMinCutZeroGapVerified: rep.MaxFlowMinCutZeroGapVerified,
		DinicAgreementVerified:       rep.DinicAgreementVerified,
		AssuranceScorePct:            rep.AssuranceScorePct,
		HostAgentVerified:            hostVerified,
		Diagnostic:                   rep.Diagnostic,
		LinkFlows:                    links,
		Verdict:                      rep.Verdict,
		GatePassable:                 rep.GatePassable,
		ProofDigestSHA256:            rep.ProofDigestSHA256,
		ProofHeadHex:                 headHex,
		ProofTailHex:                 tailHex,
		CertifiedBy:                  actor.Email,
		CertifiedAt:                  time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.EdmondsKarpProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableEdmondsKarpProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.EdmondsKarpProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GatePassable {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "edmondskarp", rec.ProofID, "edmondskarp.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgEdmondsKarpProofs lists Edmonds-Karp min-cut proofs newest-first.
func (s *Service) ListOrgEdmondsKarpProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.EdmondsKarpProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "edmondskarp.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.EdmondsKarpProofRecord](ctx, s.Core.DB, domain.TableEdmondsKarpProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3: Stochastic Benders Decomposition Failover Planner (/deployments)
// ============================================================================

// RunBendersDecompInput configures a two-stage stochastic failover capacity plan.
type RunBendersDecompInput struct {
	OrgID       string `json:"org_id"`
	PlannerName string `json:"planner_name"`
	Preset      string `json:"preset"`
}

// RunOrgBendersDecompPlan executes Two-Stage Stochastic Benders Decomposition.
func (s *Service) RunOrgBendersDecompPlan(ctx context.Context, actor *domain.User, in RunBendersDecompInput) (domain.BendersDecompPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "bendersdecomp.plan")
	if err != nil {
		return domain.BendersDecompPlanRecord{}, err
	}

	spec := bendersdecomp.PresetBendersDecompSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PlannerName))
	rep, bErr := bendersdecomp.PlanBendersFailover(spec)
	if bErr != nil {
		return domain.BendersDecompPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, bErr)
	}

	regs := make([]domain.BendersRegionItem, len(rep.RegionReservations))
	for i, rr := range rep.RegionReservations {
		regs[i] = domain.BendersRegionItem{
			RegionName:          rr.RegionName,
			ReservedStandbyKRPS: rr.ReservedStandbyKRPS,
			MaxStandbyKRPS:      rr.MaxStandbyKRPS,
			FirstStageCostUSD:   rr.FirstStageCostUSD,
			ClampedCapBarPct:    rr.ClampedCapBarPct,
		}
	}
	scens := make([]domain.BendersScenarioItem, len(rep.ScenarioRecourses))
	for i, sr := range rep.ScenarioRecourses {
		scens[i] = domain.BendersScenarioItem{
			ScenarioIndex:      i,
			ScenarioName:       sr.ScenarioName,
			ProbabilityPct:     sr.ProbabilityPct,
			DemandKRPS:         sr.DemandKRPS,
			SurvivingCapKRPS:   sr.SurvivingCapKRPS,
			EmergencyShedKRPS:  sr.EmergencyShedKRPS,
			RecourseCostUSD:    sr.RecourseCostUSD,
			DualDemandShadowPi: sr.DualDemandShadowPi,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.BendersDecompPlanRecord{
		PlanID:                      rep.PlanID + "_" + genID("bn")[3:9],
		OrgID:                       org.OrgID,
		PlannerName:                 rep.PlannerName,
		Preset:                      rep.Preset,
		RegionsCount:                rep.RegionsCount,
		ScenariosCount:              rep.ScenariosCount,
		BendersIterations:           rep.BendersIterations,
		OptimalityCutsAdded:         rep.OptimalityCutsAdded,
		FarkasFeasibilityCutsAdded:  rep.FarkasFeasibilityCutsAdded,
		FirstStageCostUSD:           rep.FirstStageCostUSD,
		ExpectedRecourseCostUSD:     rep.ExpectedRecourseCostUSD,
		MasterLowerBoundUSD:         rep.MasterLowerBoundUSD,
		IncumbentUpperBoundUSD:      rep.IncumbentUpperBoundUSD,
		RelativeConvergenceGapPct:   rep.RelativeConvergenceGapPct,
		PeakUnservedShedKRPS:        rep.PeakUnservedShedKRPS,
		HourlyBudgetUSD:             rep.HourlyBudgetUSD,
		BudgetUtilizationPct:        rep.BudgetUtilizationPct,
		ClampedBudgetRingPct:        rep.ClampedBudgetRingPct,
		MasterSubproblemConvergedOK: rep.MasterSubproblemConvergedOK,
		SubproblemStrongDualityOK:   rep.SubproblemStrongDualityOK,
		ZeroOutageDeficitVerified:   rep.ZeroOutageDeficitVerified,
		ResilienceScorePct:          rep.ResilienceScorePct,
		Diagnostic:                  rep.Diagnostic,
		RegionReservations:          regs,
		ScenarioRecourses:           scens,
		Verdict:                     rep.Verdict,
		GateResilient:               rep.GateResilient,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		ProofHeadHex:                headHex,
		ProofTailHex:                tailHex,
		PlannedBy:                   actor.Email,
		PlannedAt:                   time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.BendersDecompPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBendersDecompPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.BendersDecompPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateResilient {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "bendersdecomp", rec.PlanID, "bendersdecomp.plan", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgBendersDecompPlans lists stochastic Benders failover plans newest-first.
func (s *Service) ListOrgBendersDecompPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.BendersDecompPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "bendersdecomp.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BendersDecompPlanRecord](ctx, s.Core.DB, domain.TableBendersDecompPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].PlannedAt.After(items[j].PlannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4: Xiao-Nesterov Regularized Primal-Dual Averaging (/billing)
// ============================================================================

// RunDualAveragingInput configures a Xiao-Nesterov Regularized Dual Averaging spend run.
type RunDualAveragingInput struct {
	OrgID          string `json:"org_id"`
	ControllerName string `json:"controller_name"`
	Preset         string `json:"preset"`
}

// RunOrgDualAveragingOptimize executes Xiao-Nesterov Regularized Dual Averaging over Delta_K.
func (s *Service) RunOrgDualAveragingOptimize(ctx context.Context, actor *domain.User, in RunDualAveragingInput) (domain.DualAveragingPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "dualaveraging.optimize")
	if err != nil {
		return domain.DualAveragingPlanRecord{}, err
	}

	spec := dualaveraging.PresetDualAveragingSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ControllerName))
	rep, dErr := dualaveraging.OptimizeDualAveraging(spec)
	if dErr != nil {
		return domain.DualAveragingPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, dErr)
	}

	tiers := make([]domain.DualAveragingTierItem, len(rep.TierAllocations))
	for i, ta := range rep.TierAllocations {
		tiers[i] = domain.DualAveragingTierItem{
			TierName:           ta.TierName,
			ErgodicSharePct:    ta.ErgodicSharePct,
			DualAvgGradUSD:     ta.DualAvgGradUSD,
			BaseUnitRateUSD:    ta.BaseUnitRateUSD,
			ClampedShareBarPct: ta.ClampedShareBarPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.DualAveragingPlanRecord{
		PlanID:                    rep.PlanID + "_" + genID("da")[3:9],
		OrgID:                     org.OrgID,
		ControllerName:            rep.ControllerName,
		Preset:                    rep.Preset,
		TiersCount:                rep.TiersCount,
		ScenariosCount:            rep.ScenariosCount,
		HorizonStepsT:             rep.HorizonStepsT,
		ErgodicPrimalObjUSD:       rep.ErgodicPrimalObjUSD,
		NesterovDualLowerUSD:      rep.NesterovDualLowerUSD,
		ErgodicDualityGapUSD:      rep.ErgodicDualityGapUSD,
		UniformBaselineUSD:        rep.UniformBaselineUSD,
		SavingsVsUniformPct:       rep.SavingsVsUniformPct,
		DominantScenarioLabel:     rep.DominantScenarioLabel,
		BudgetCapUSD:              rep.BudgetCapUSD,
		BudgetUtilizationPct:      rep.BudgetUtilizationPct,
		ClampedBudgetRingPct:      rep.ClampedBudgetRingPct,
		SimplexFeasibleVerified:   rep.SimplexFeasibleVerified,
		PrimalDualBracketVerified: rep.PrimalDualBracketVerified,
		SolvencyScorePct:          rep.SolvencyScorePct,
		Diagnostic:                rep.Diagnostic,
		TierAllocations:           tiers,
		Verdict:                   rep.Verdict,
		GateSolvent:               rep.GateSolvent,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		OptimizedBy:               actor.Email,
		OptimizedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.DualAveragingPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableDualAveragingPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.DualAveragingPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateSolvent {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "dualaveraging", rec.PlanID, "dualaveraging.optimize", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgDualAveragingPlans lists Xiao-Nesterov Dual Averaging spend plans newest-first.
func (s *Service) ListOrgDualAveragingPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.DualAveragingPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "dualaveraging.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.DualAveragingPlanRecord](ctx, s.Core.DB, domain.TableDualAveragingPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].OptimizedAt.After(items[j].OptimizedAt) })
	return items, nil
}
