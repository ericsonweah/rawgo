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
	"github.com/ericsonweah/rawgo/primitives/astar"
	"github.com/ericsonweah/rawgo/primitives/conjugategrad"
	"github.com/ericsonweah/rawgo/primitives/karmarkar"
	"github.com/ericsonweah/rawgo/primitives/kruskal"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: A* Consistent-Heuristic Admissible Path & Failover Planner (/networking + HostAgent)
// ============================================================================

// RunAStarInput configures an A* consistent-heuristic failover planning run.
type RunAStarInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	PlannerName string `json:"planner_name"`
	Preset      string `json:"preset"`
}

// RunOrgAStarPlan executes A* failover planning co-verified on HostAgent.
func (s *Service) RunOrgAStarPlan(ctx context.Context, actor *domain.User, in RunAStarInput) (domain.AStarProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "astar.plan")
	if err != nil {
		return domain.AStarProofRecord{}, err
	}

	spec := astar.PresetAStarSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PlannerName))
	var rep *astar.AStarReport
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
			var hResp agent.PlanHostAStarFailoverResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "PlanHostAStarFailover", agent.PlanHostAStarFailoverReq{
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
		localRep, aErr := astar.PlanAStarFailover(spec)
		if aErr != nil {
			return domain.AStarProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, aErr)
		}
		rep = localRep
	}

	audits := make([]domain.AStarNodeAuditRecordItem, len(rep.NodeAudits))
	for i, na := range rep.NodeAudits {
		audits[i] = domain.AStarNodeAuditRecordItem{
			NodeName:        na.NodeName,
			GScoreMS:        na.GScoreMS,
			HeuristicMS:     na.HeuristicMS,
			FScoreMS:        na.FScoreMS,
			ExactToTargetMS: na.ExactToTargetMS,
			ExpandedByAStar: na.ExpandedByAStar,
			OnSelectedPath:  na.OnSelectedPath,
			ClampedFBarPct:  na.ClampedFBarPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.AStarProofRecord{
		ProofID:                        rep.ProofID + "_" + genID("as")[3:9],
		OrgID:                          org.OrgID,
		ServerID:                       serverID,
		PlannerName:                    rep.PlannerName,
		Preset:                         rep.Preset,
		NodesCount:                     rep.NodesCount,
		EdgesCount:                     rep.EdgesCount,
		AStarNodesExpanded:             rep.AStarNodesExpanded,
		DijkstraNodesExpanded:          rep.DijkstraNodesExpanded,
		NodesReopened:                  rep.NodesReopened,
		FrontierPruningPct:             rep.FrontierPruningPct,
		SelectedPathLatencyMS:          rep.SelectedPathLatencyMS,
		ExactShortestLatencyMS:         rep.ExactShortestLatencyMS,
		SuboptimalityGapMS:             rep.SuboptimalityGapMS,
		SLALatencyBudgetMS:             rep.SLALatencyBudgetMS,
		MaxAdmissibilityOverestimateMS: rep.MaxAdmissibilityOverestimateMS,
		MaxConsistencyViolationMS:      rep.MaxConsistencyViolationMS,
		BudgetUtilizationPct:           rep.BudgetUtilizationPct,
		ClampedBudgetRingPct:           rep.ClampedBudgetRingPct,
		SelectedFailoverPath:           rep.SelectedFailoverPath,
		AdmissibilityVerified:          rep.AdmissibilityVerified,
		ConsistencyVerified:            rep.ConsistencyVerified,
		ZeroReopeningsVerified:         rep.ZeroReopeningsVerified,
		AssuranceScorePct:              rep.AssuranceScorePct,
		HostAgentVerified:              hostVerified,
		Diagnostic:                     rep.Diagnostic,
		NodeAudits:                     audits,
		Verdict:                        rep.Verdict,
		GateOptimal:                    rep.GateOptimal,
		ProofDigestSHA256:              rep.ProofDigestSHA256,
		ProofHeadHex:                   headHex,
		ProofTailHex:                   tailHex,
		PlannedBy:                      actor.Email,
		PlannedAt:                      time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.AStarProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableAStarProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.AStarProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateOptimal {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "astar", rec.ProofID, "astar.plan", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgAStarProofs lists A* failover path proofs newest-first.
func (s *Service) ListOrgAStarProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.AStarProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "astar.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.AStarProofRecord](ctx, s.Core.DB, domain.TableAStarProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].PlannedAt.After(items[j].PlannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2: Kruskal-Matroid Greedy Minimum-Weight Basis Certifier (/servers + HostAgent)
// ============================================================================

// RunKruskalInput configures a Kruskal graphic-matroid basis certification run.
type RunKruskalInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	MatroidName string `json:"matroid_name"`
	Preset      string `json:"preset"`
}

// RunOrgKruskalCertify executes Kruskal graphic-matroid certification co-verified on HostAgent.
func (s *Service) RunOrgKruskalCertify(ctx context.Context, actor *domain.User, in RunKruskalInput) (domain.KruskalProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "kruskal.certify")
	if err != nil {
		return domain.KruskalProofRecord{}, err
	}

	spec := kruskal.PresetKruskalSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.MatroidName))
	var rep *kruskal.KruskalReport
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
			var hResp agent.CertifyHostKruskalMatroidResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostKruskalMatroid", agent.CertifyHostKruskalMatroidReq{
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
		localRep, kErr := kruskal.CertifyKruskalMatroid(spec)
		if kErr != nil {
			return domain.KruskalProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, kErr)
		}
		rep = localRep
	}

	basis := make([]domain.KruskalBasisEdgeRecordItem, len(rep.BasisEdges))
	for i, be := range rep.BasisEdges {
		basis[i] = domain.KruskalBasisEdgeRecordItem{
			EdgeLabel:          be.EdgeLabel,
			SortedRankOrder:    be.SortedRankOrder,
			WeightMS:           be.WeightMS,
			IOPSQuotaK:         be.IOPSQuotaK,
			CircuitsContaining: be.CircuitsContaining,
			ClampedWeightPct:   be.ClampedWeightPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.KruskalProofRecord{
		ProofID:                  rep.ProofID + "_" + genID("kr")[3:9],
		OrgID:                    org.OrgID,
		ServerID:                 serverID,
		MatroidName:              rep.MatroidName,
		Preset:                   rep.Preset,
		NodesCount:               rep.NodesCount,
		GroundSetEdgesE:          rep.GroundSetEdgesE,
		MatroidRankR:             rep.MatroidRankR,
		ConnectedComponentsC:     rep.ConnectedComponentsC,
		FundamentalCyclesBetti1:  rep.FundamentalCyclesBetti1,
		MinCycleRankBeta1:        rep.MinCycleRankBeta1,
		TotalBasisWeightMS:       rep.TotalBasisWeightMS,
		BasisWeightCapMS:         rep.BasisWeightCapMS,
		MinChordExchangeMarginMS: rep.MinChordExchangeMarginMS,
		WeightUtilizationPct:     rep.WeightUtilizationPct,
		ClampedWeightRingPct:     rep.ClampedWeightRingPct,
		FullSpanningRankVerified: rep.FullSpanningRankVerified,
		MatroidExchangeVerified:  rep.MatroidExchangeVerified,
		SubmodularRankVerified:   rep.SubmodularRankVerified,
		AssuranceScorePct:        rep.AssuranceScorePct,
		HostAgentVerified:        hostVerified,
		Diagnostic:               rep.Diagnostic,
		BasisEdges:               basis,
		Verdict:                  rep.Verdict,
		GateMatroidSafe:          rep.GateMatroidSafe,
		ProofDigestSHA256:        rep.ProofDigestSHA256,
		ProofHeadHex:             headHex,
		ProofTailHex:             tailHex,
		CertifiedBy:              actor.Email,
		CertifiedAt:              time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.KruskalProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableKruskalProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.KruskalProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateMatroidSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "kruskal", rec.ProofID, "kruskal.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgKruskalProofs lists Kruskal graphic-matroid basis certificates newest-first.
func (s *Service) ListOrgKruskalProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.KruskalProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "kruskal.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.KruskalProofRecord](ctx, s.Core.DB, domain.TableKruskalProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3: Hestenes-Stiefel Preconditioned Conjugate Gradient Krylov Solver (/observability)
// ============================================================================

// RunConjugateGradInput configures a Krylov PCG backpressure Laplacian solve.
type RunConjugateGradInput struct {
	OrgID      string `json:"org_id"`
	SolverName string `json:"solver_name"`
	Preset     string `json:"preset"`
}

// RunOrgConjugateGradSolve executes Jacobi-Preconditioned Conjugate Gradient Krylov analysis.
func (s *Service) RunOrgConjugateGradSolve(ctx context.Context, actor *domain.User, in RunConjugateGradInput) (domain.ConjugateGradScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "conjugategrad.solve")
	if err != nil {
		return domain.ConjugateGradScanRecord{}, err
	}

	spec := conjugategrad.PresetConjugateGradSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.SolverName))
	rep, cErr := conjugategrad.SolveConjugateGradKrylov(spec)
	if cErr != nil {
		return domain.ConjugateGradScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
	}

	pots := make([]domain.KrylovServiceNodeRecordItem, len(rep.ServicePotentials))
	for i, sp := range rep.ServicePotentials {
		pots[i] = domain.KrylovServiceNodeRecordItem{
			ServiceIndex:       sp.ServiceIndex,
			ServiceName:        sp.ServiceName,
			SolvedPressureMS:   sp.SolvedPressureMS,
			PrecondDiagEntry:   sp.PrecondDiagEntry,
			NodeStatus:         sp.NodeStatus,
			ClampedPressurePct: sp.ClampedPressurePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.ConjugateGradScanRecord{
		ScanID:                      rep.ScanID + "_" + genID("cg")[3:9],
		OrgID:                       org.OrgID,
		SolverName:                  rep.SolverName,
		Preset:                      rep.Preset,
		DimensionN:                  rep.DimensionN,
		KrylovIterationsRun:         rep.KrylovIterationsRun,
		RelativeResidualNorm:        rep.RelativeResidualNorm,
		PrecondConditionKappa:       rep.PrecondConditionKappa,
		ConditionNumberCap:          rep.ConditionNumberCap,
		ChebyshevContractionRho:     rep.ChebyshevContractionRho,
		MinRayleighCurvature:        rep.MinRayleighCurvature,
		MaxAConjugacyCosineErr:      rep.MaxAConjugacyCosineErr,
		PeakEquilibriumPressureMS:   rep.PeakEquilibriumPressureMS,
		ConditionUtilizationPct:     rep.ConditionUtilizationPct,
		ClampedConditionRingPct:     rep.ClampedConditionRingPct,
		SymmetricPositiveDefiniteOK: rep.SymmetricPositiveDefiniteOK,
		KrylovAConjugacyVerified:    rep.KrylovAConjugacyVerified,
		ResidualConvergedOK:         rep.ResidualConvergedOK,
		HealthScorePct:              rep.HealthScorePct,
		Diagnostic:                  rep.Diagnostic,
		ServicePotentials:           pots,
		Verdict:                     rep.Verdict,
		GateConverged:               rep.GateConverged,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		ProofHeadHex:                headHex,
		ProofTailHex:                tailHex,
		SolvedBy:                    actor.Email,
		SolvedAt:                    time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.ConjugateGradScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableConjugateGradScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.ConjugateGradScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateConverged {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "conjugategrad", rec.ScanID, "conjugategrad.solve", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgConjugateGradScans lists Krylov PCG backpressure scans newest-first.
func (s *Service) ListOrgConjugateGradScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.ConjugateGradScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "conjugategrad.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ConjugateGradScanRecord](ctx, s.Core.DB, domain.TableConjugateGradScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4: Karmarkar-Nesterov Logarithmic-Barrier Central-Path Allocator (/billing)
// ============================================================================

// RunKarmarkarInput configures a central-path logarithmic-barrier spend allocation.
type RunKarmarkarInput struct {
	OrgID         string `json:"org_id"`
	AllocatorName string `json:"allocator_name"`
	Preset        string `json:"preset"`
}

// RunOrgKarmarkarAllocate executes Karmarkar-Nesterov central-path barrier optimization.
func (s *Service) RunOrgKarmarkarAllocate(ctx context.Context, actor *domain.User, in RunKarmarkarInput) (domain.KarmarkarPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "karmarkar.allocate")
	if err != nil {
		return domain.KarmarkarPlanRecord{}, err
	}

	spec := karmarkar.PresetKarmarkarSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.AllocatorName))
	rep, kErr := karmarkar.AllocateKarmarkarBarrier(spec)
	if kErr != nil {
		return domain.KarmarkarPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, kErr)
	}

	pools := make([]domain.KarmarkarPoolRecordItem, len(rep.PoolAllocations))
	for i, pa := range rep.PoolAllocations {
		pools[i] = domain.KarmarkarPoolRecordItem{
			PoolName:           pa.PoolName,
			OptimalUnits:       pa.OptimalUnits,
			UnitCostUSD:        pa.UnitCostUSD,
			PoolHourlyUSD:      pa.PoolHourlyUSD,
			MinBoxSlack:        pa.MinBoxSlack,
			ClampedSpendBarPct: pa.ClampedSpendBarPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.KarmarkarPlanRecord{
		PlanID:                    rep.PlanID + "_" + genID("km")[3:9],
		OrgID:                     org.OrgID,
		AllocatorName:             rep.AllocatorName,
		Preset:                    rep.Preset,
		PoolsCount:                rep.PoolsCount,
		TotalHalfspacesM:          rep.TotalHalfspacesM,
		BarrierStagesRun:          rep.BarrierStagesRun,
		NewtonStepsTotal:          rep.NewtonStepsTotal,
		PrimalObjectiveUSD:        rep.PrimalObjectiveUSD,
		DualLowerBoundUSD:         rep.DualLowerBoundUSD,
		HourlyBudgetCapUSD:        rep.HourlyBudgetCapUSD,
		ComplementaryDualityGap:   rep.ComplementaryDualityGap,
		TerminalBarrierMu:         rep.TerminalBarrierMu,
		Phase1StrictSlackAlpha:    rep.Phase1StrictSlackAlpha,
		BudgetUtilizationPct:      rep.BudgetUtilizationPct,
		ClampedBudgetRingPct:      rep.ClampedBudgetRingPct,
		StrictInteriorFound:       rep.StrictInteriorFound,
		PrimalInfeasibleCertified: rep.PrimalInfeasibleCertified,
		ZeroDualityGapVerified:    rep.ZeroDualityGapVerified,
		AssuranceScorePct:         rep.AssuranceScorePct,
		Diagnostic:                rep.Diagnostic,
		PoolAllocations:           pools,
		Verdict:                   rep.Verdict,
		GateCentralSafe:           rep.GateCentralSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		AllocatedBy:               actor.Email,
		AllocatedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.KarmarkarPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableKarmarkarPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.KarmarkarPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateCentralSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "karmarkar", rec.PlanID, "karmarkar.allocate", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgKarmarkarPlans lists Karmarkar-Nesterov central-path barrier plans newest-first.
func (s *Service) ListOrgKarmarkarPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.KarmarkarPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "karmarkar.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.KarmarkarPlanRecord](ctx, s.Core.DB, domain.TableKarmarkarPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].AllocatedAt.After(items[j].AllocatedAt) })
	return items, nil
}
