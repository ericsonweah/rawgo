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
	"github.com/ericsonweah/rawgo/primitives/hungarian"
	"github.com/ericsonweah/rawgo/primitives/isotonicreg"
	"github.com/ericsonweah/rawgo/primitives/lagrangiandual"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/thompsonsamp"
)

// ============================================================================
// Pillar 1: Kuhn-Munkres Hungarian Primal-Dual Assignment Solver (/servers + HostAgent)
// ============================================================================

// RunHungarianInput configures a Kuhn-Munkres O(n^3) worker-to-socket assignment run.
type RunHungarianInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ClusterName string `json:"cluster_name"`
	Preset      string `json:"preset"`
}

// RunOrgHungarianSolve solves the Kuhn-Munkres bipartite assignment problem co-verified on HostAgent.
func (s *Service) RunOrgHungarianSolve(ctx context.Context, actor *domain.User, in RunHungarianInput) (domain.HungarianPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "hungarian.solve")
	if err != nil {
		return domain.HungarianPlanRecord{}, err
	}

	spec := hungarian.PresetHungarianSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ClusterName))
	var rep *hungarian.HungarianReport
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
			var hResp agent.SolveHostHungarianAssignmentResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "SolveHostHungarianAssignment", agent.SolveHostHungarianAssignmentReq{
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
		localRep, hErr := hungarian.SolveHungarianAssignment(spec)
		if hErr != nil {
			return domain.HungarianPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, hErr)
		}
		rep = localRep
	}

	pairs := make([]domain.HungarianMatchedPairItem, len(rep.MatchedPairs))
	for i, mp := range rep.MatchedPairs {
		pairs[i] = domain.HungarianMatchedPairItem{
			WorkerName:          mp.WorkerName,
			AssignedSocket:      mp.AssignedSocket,
			EdgeCost:            mp.EdgeCost,
			DualPotentialU:      mp.DualPotentialU,
			DualPotentialV:      mp.DualPotentialV,
			ReducedCostSlack:    mp.ReducedCostSlack,
			FailoverMarginDelta: mp.FailoverMarginDelta,
			ClampedShareBarPct:  mp.ClampedShareBarPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.HungarianPlanRecord{
		PlanID:                       rep.PlanID + "_" + genID("hg")[3:9],
		OrgID:                        org.OrgID,
		ServerID:                     serverID,
		ClusterName:                  rep.ClusterName,
		Preset:                       rep.Preset,
		DimensionN:                   rep.DimensionN,
		OptimalPrimalCost:            rep.OptimalPrimalCost,
		DualPotentialSum:             rep.DualPotentialSum,
		StrongDualityGap:             rep.StrongDualityGap,
		GreedyFirstFitCost:           rep.GreedyFirstFitCost,
		GreedySavingsPct:             rep.GreedySavingsPct,
		MinFailoverMargin:            rep.MinFailoverMargin,
		SLACostBudget:                rep.SLACostBudget,
		BudgetUtilizationPct:         rep.BudgetUtilizationPct,
		ClampedBudgetRingPct:         rep.ClampedBudgetRingPct,
		DualFeasibleVerified:         rep.DualFeasibleVerified,
		StrongDualityZeroGapVerified: rep.StrongDualityZeroGapVerified,
		BijectionVerified:            rep.BijectionVerified,
		AssuranceScorePct:            rep.AssuranceScorePct,
		HostAgentVerified:            hostVerified,
		Diagnostic:                   rep.Diagnostic,
		MatchedPairs:                 pairs,
		Verdict:                      rep.Verdict,
		GateSafe:                     rep.GateSafe,
		ProofDigestSHA256:            rep.ProofDigestSHA256,
		ProofHeadHex:                 headHex,
		ProofTailHex:                 tailHex,
		SolvedBy:                     actor.Email,
		SolvedAt:                     time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.HungarianPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableHungarianPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.HungarianPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "hungarian", rec.PlanID, "hungarian.solve", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgHungarianPlans lists Kuhn-Munkres assignment plans newest-first.
func (s *Service) ListOrgHungarianPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.HungarianPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "hungarian.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.HungarianPlanRecord](ctx, s.Core.DB, domain.TableHungarianPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2: Lagrangian Dual Multi-Region Capacity Coupling (/networking + HostAgent)
// ============================================================================

// RunLagrangianDualInput configures a coupled multi-region Lagrangian dual optimization.
type RunLagrangianDualInput struct {
	OrgID        string `json:"org_id"`
	ServerID     string `json:"server_id,omitempty"`
	TopologyName string `json:"topology_name"`
	Preset       string `json:"preset"`
}

// RunOrgLagrangianDualOptimize solves coupled multi-region bandwidth allocation co-verified on HostAgent.
func (s *Service) RunOrgLagrangianDualOptimize(ctx context.Context, actor *domain.User, in RunLagrangianDualInput) (domain.LagrangianDualProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "lagrangiandual.optimize")
	if err != nil {
		return domain.LagrangianDualProofRecord{}, err
	}

	spec := lagrangiandual.PresetLagrangianDualSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TopologyName))
	var rep *lagrangiandual.LagrangianDualReport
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
			var hResp agent.OptimizeHostLagrangianDualResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "OptimizeHostLagrangianDual", agent.OptimizeHostLagrangianDualReq{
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
		localRep, lErr := lagrangiandual.SolveLagrangianDual(spec)
		if lErr != nil {
			return domain.LagrangianDualProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, lErr)
		}
		rep = localRep
	}

	regs := make([]domain.LagrangianRegionItem, len(rep.RegionAllocations))
	for i, rg := range rep.RegionAllocations {
		regs[i] = domain.LagrangianRegionItem{
			RegionName:      rg.RegionName,
			OptimalFlowGbps: rg.OptimalFlowGbps,
			TargetFlowGbps:  rg.TargetFlowGbps,
			RegionalLatMS:   rg.RegionalLatMS,
		}
	}
	trunks := make([]domain.LagrangianTrunkItem, len(rep.TrunkShadows))
	for i, tr := range rep.TrunkShadows {
		trunks[i] = domain.LagrangianTrunkItem{
			TrunkName:         tr.TrunkName,
			UsedFlowGbps:      tr.UsedFlowGbps,
			CapacityGbps:      tr.CapacityGbps,
			ShadowPriceLambda: tr.ShadowPriceLambda,
			CompSlacknessRes:  tr.CompSlacknessRes,
			ClampedUtilBarPct: tr.ClampedUtilBarPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.LagrangianDualProofRecord{
		ProofID:                        rep.ProofID + "_" + genID("lg")[3:9],
		OrgID:                          org.OrgID,
		ServerID:                       serverID,
		TopologyName:                   rep.TopologyName,
		Preset:                         rep.Preset,
		RegionsCount:                   rep.RegionsCount,
		TrunksCount:                    rep.TrunksCount,
		DualIterations:                 rep.DualIterations,
		PrimalObjectiveMS:              rep.PrimalObjectiveMS,
		DualLowerBoundMS:               rep.DualLowerBoundMS,
		RelativeDualityGapPct:          rep.RelativeDualityGapPct,
		MaxPrimalViolationGbps:         rep.MaxPrimalViolationGbps,
		MaxShadowPrice:                 rep.MaxShadowPrice,
		SLALatencyBudgetMS:             rep.SLALatencyBudgetMS,
		BudgetUtilizationPct:           rep.BudgetUtilizationPct,
		ClampedBudgetRingPct:           rep.ClampedBudgetRingPct,
		SlaterFeasibleVerified:         rep.SlaterFeasibleVerified,
		ZeroDualityGapVerified:         rep.ZeroDualityGapVerified,
		ComplementarySlacknessVerified: rep.ComplementarySlacknessVerified,
		AssuranceScorePct:              rep.AssuranceScorePct,
		HostAgentVerified:              hostVerified,
		Diagnostic:                     rep.Diagnostic,
		RegionAllocations:              regs,
		TrunkShadows:                   trunks,
		Verdict:                        rep.Verdict,
		GateFeasible:                   rep.GateFeasible,
		ProofDigestSHA256:              rep.ProofDigestSHA256,
		ProofHeadHex:                   headHex,
		ProofTailHex:                   tailHex,
		OptimizedBy:                    actor.Email,
		OptimizedAt:                    time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.LagrangianDualProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableLagrangianDualProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.LagrangianDualProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateFeasible {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "lagrangiandual", rec.ProofID, "lagrangiandual.optimize", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgLagrangianDualProofs lists coupled Lagrangian dual proofs newest-first.
func (s *Service) ListOrgLagrangianDualProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.LagrangianDualProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "lagrangiandual.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.LagrangianDualProofRecord](ctx, s.Core.DB, domain.TableLagrangianDualProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].OptimizedAt.After(items[j].OptimizedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3: Pool-Adjacent-Violators (PAVA) Isotonic Calibrator (/observability)
// ============================================================================

// RunIsotonicRegInput configures an O(n) Pool-Adjacent-Violators calibration scan.
type RunIsotonicRegInput struct {
	OrgID          string `json:"org_id"`
	CalibratorName string `json:"calibrator_name"`
	Preset         string `json:"preset"`
}

// RunOrgIsotonicRegCalibrate executes exact O(n) PAVA monotone incident-probability calibration.
func (s *Service) RunOrgIsotonicRegCalibrate(ctx context.Context, actor *domain.User, in RunIsotonicRegInput) (domain.IsotonicRegScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "isotonicreg.calibrate")
	if err != nil {
		return domain.IsotonicRegScanRecord{}, err
	}

	spec := isotonicreg.PresetIsotonicRegSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.CalibratorName))
	rep, iErr := isotonicreg.CalibrateIsotonicPAVA(spec)
	if iErr != nil {
		return domain.IsotonicRegScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, iErr)
	}

	bins := make([]domain.IsotonicCalibratedBinItem, len(rep.CalibratedBins))
	for i, cb := range rep.CalibratedBins {
		bins[i] = domain.IsotonicCalibratedBinItem{
			BinIndex:              cb.BinIndex,
			LoadBandLabel:         cb.LoadBandLabel,
			SampleWeight:          cb.SampleWeight,
			RawEmpiricalPct:       cb.RawEmpiricalPct,
			CalibratedIsotonicPct: cb.CalibratedIsotonicPct,
			AdjustmentDeltaPct:    cb.AdjustmentDeltaPct,
			PooledBlockID:         cb.PooledBlockID,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.IsotonicRegScanRecord{
		ScanID:                   rep.ScanID + "_" + genID("is")[3:9],
		OrgID:                    org.OrgID,
		CalibratorName:           rep.CalibratorName,
		Preset:                   rep.Preset,
		BinsCount:                rep.BinsCount,
		PooledLevelSetsCount:     rep.PooledLevelSetsCount,
		AdjacentViolationsMerged: rep.AdjacentViolationsMerged,
		RawNonMonotoneInversions: rep.RawNonMonotoneInversions,
		WeightedL2ProjectionDist: rep.WeightedL2ProjectionDist,
		MoreauOrthogonalityRes:   rep.MoreauOrthogonalityRes,
		TopBinCalibratedProbPct:  rep.TopBinCalibratedProbPct,
		IncidentProbCapPct:       rep.IncidentProbCapPct,
		MonotoneNonDecreasingOK:  rep.MonotoneNonDecreasingOK,
		IsotonicKKTVerified:      rep.IsotonicKKTVerified,
		HealthScorePct:           rep.HealthScorePct,
		Diagnostic:               rep.Diagnostic,
		CalibratedBins:           bins,
		Verdict:                  rep.Verdict,
		GateHealthy:              rep.GateHealthy,
		ProofDigestSHA256:        rep.ProofDigestSHA256,
		ProofHeadHex:             headHex,
		ProofTailHex:             tailHex,
		CalibratedBy:             actor.Email,
		CalibratedAt:             time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.IsotonicRegScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableIsotonicRegScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.IsotonicRegScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateHealthy {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "isotonicreg", rec.ScanID, "isotonicreg.calibrate", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgIsotonicRegScans lists PAVA isotonic calibration scans newest-first.
func (s *Service) ListOrgIsotonicRegScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.IsotonicRegScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "isotonicreg.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.IsotonicRegScanRecord](ctx, s.Core.DB, domain.TableIsotonicRegScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CalibratedAt.After(items[j].CalibratedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4: Thompson Sampling Conjugate-Posterior Spot Allocator (/billing)
// ============================================================================

// RunThompsonSampInput configures a Thompson Sampling multi-cloud spot allocation run.
type RunThompsonSampInput struct {
	OrgID         string `json:"org_id"`
	AllocatorName string `json:"allocator_name"`
	Preset        string `json:"preset"`
}

// RunOrgThompsonSampAllocate executes deterministic Quasi-Monte-Carlo Thompson Sampling spot allocation.
func (s *Service) RunOrgThompsonSampAllocate(ctx context.Context, actor *domain.User, in RunThompsonSampInput) (domain.ThompsonSampPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "thompsonsamp.allocate")
	if err != nil {
		return domain.ThompsonSampPlanRecord{}, err
	}

	spec := thompsonsamp.PresetThompsonSampSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.AllocatorName))
	rep, tErr := thompsonsamp.AllocateThompsonSpotBandit(spec)
	if tErr != nil {
		return domain.ThompsonSampPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, tErr)
	}

	pools := make([]domain.ThompsonPoolItem, len(rep.PoolAllocations))
	for i, pl := range rep.PoolAllocations {
		pools[i] = domain.ThompsonPoolItem{
			PoolName:             pl.PoolName,
			PosteriorSurvivalPct: pl.PosteriorSurvivalPct,
			ExpectedCostUSD:      pl.ExpectedCostUSD,
			ThompsonSharePct:     pl.ThompsonSharePct,
			ClampedShareBarPct:   pl.ClampedShareBarPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.ThompsonSampPlanRecord{
		PlanID:                     rep.PlanID + "_" + genID("th")[3:9],
		OrgID:                      org.OrgID,
		AllocatorName:              rep.AllocatorName,
		Preset:                     rep.Preset,
		PoolsCount:                 rep.PoolsCount,
		QuasiDrawsM:                rep.QuasiDrawsM,
		ExpectedHourlyBurnUSD:      rep.ExpectedHourlyBurnUSD,
		StaticOnDemandUSD:          rep.StaticOnDemandUSD,
		SavingsVsOnDemandPct:       rep.SavingsVsOnDemandPct,
		PosteriorPreemptionRiskPct: rep.PosteriorPreemptionRiskPct,
		PreemptionCapPct:           rep.PreemptionCapPct,
		OptimalArmEntropyNats:      rep.OptimalArmEntropyNats,
		RussoVanRoyInfoRatio:       rep.RussoVanRoyInfoRatio,
		BayesianRegretBoundUSD:     rep.BayesianRegretBoundUSD,
		BudgetCapUSD:               rep.BudgetCapUSD,
		BudgetUtilizationPct:       rep.BudgetUtilizationPct,
		ClampedBudgetRingPct:       rep.ClampedBudgetRingPct,
		SimplexNormalizedVerified:  rep.SimplexNormalizedVerified,
		InfoRatioBoundedVerified:   rep.InfoRatioBoundedVerified,
		SolvencyScorePct:           rep.SolvencyScorePct,
		Diagnostic:                 rep.Diagnostic,
		PoolAllocations:            pools,
		Verdict:                    rep.Verdict,
		GateSolvent:                rep.GateSolvent,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		AllocatedBy:                actor.Email,
		AllocatedAt:                time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.ThompsonSampPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableThompsonSampPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.ThompsonSampPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateSolvent {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "thompsonsamp", rec.PlanID, "thompsonsamp.allocate", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgThompsonSampPlans lists Thompson Sampling spot allocation plans newest-first.
func (s *Service) ListOrgThompsonSampPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.ThompsonSampPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "thompsonsamp.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ThompsonSampPlanRecord](ctx, s.Core.DB, domain.TableThompsonSampPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].AllocatedAt.After(items[j].AllocatedAt) })
	return items, nil
}
