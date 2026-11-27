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
	"github.com/ericsonweah/rawgo/primitives/dijkstra"
	"github.com/ericsonweah/rawgo/primitives/gmres"
	"github.com/ericsonweah/rawgo/primitives/prim"
	"github.com/ericsonweah/rawgo/primitives/proximalgrad"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: Pairing-Heap Dijkstra Shortest-Path Arborescence Certifier (/networking + HostAgent)
// ============================================================================

// RunDijkstraInput configures a Pairing-Heap Dijkstra shortest-path arborescence run.
type RunDijkstraInput struct {
	OrgID    string `json:"org_id"`
	ServerID string `json:"server_id,omitempty"`
	TreeName string `json:"tree_name"`
	Preset   string `json:"preset"`
}

// RunOrgDijkstraCertify executes Pairing-Heap Dijkstra certification co-verified on HostAgent.
func (s *Service) RunOrgDijkstraCertify(ctx context.Context, actor *domain.User, in RunDijkstraInput) (domain.DijkstraProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "dijkstra.certify")
	if err != nil {
		return domain.DijkstraProofRecord{}, err
	}

	spec := dijkstra.PresetDijkstraSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TreeName))
	var rep *dijkstra.DijkstraReport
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
			var hResp agent.CertifyHostDijkstraShortestTreeResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostDijkstraShortestTree", agent.CertifyHostDijkstraShortestTreeReq{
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
		localRep, dErr := dijkstra.CertifyDijkstraArborescence(spec)
		if dErr != nil {
			return domain.DijkstraProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, dErr)
		}
		rep = localRep
	}

	pots := make([]domain.DijkstraNodePotentialRecordItem, len(rep.NodePotentials))
	for i, np := range rep.NodePotentials {
		pots[i] = domain.DijkstraNodePotentialRecordItem{
			NodeName:          np.NodeName,
			DistanceMS:        np.DistanceMS,
			DualPotentialMS:   np.DualPotentialMS,
			ParentNode:        np.ParentNode,
			TreeEdgeWeightMS:  np.TreeEdgeWeightMS,
			HopDepth:          np.HopDepth,
			Reachable:         np.Reachable,
			ClampedDistBarPct: np.ClampedDistBarPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.DijkstraProofRecord{
		ProofID:                 rep.ProofID + "_" + genID("dj")[3:9],
		OrgID:                   org.OrgID,
		ServerID:                serverID,
		TreeName:                rep.TreeName,
		Preset:                  rep.Preset,
		SourceNode:              rep.SourceNode,
		NodesCount:              rep.NodesCount,
		EdgesCount:              rep.EdgesCount,
		ReachableNodes:          rep.ReachableNodes,
		ArborescenceEdges:       rep.ArborescenceEdges,
		PairingDecreaseKeyOps:   rep.PairingDecreaseKeyOps,
		PairingTwoPassMelds:     rep.PairingTwoPassMelds,
		MinEdgeWeightMS:         rep.MinEdgeWeightMS,
		OutEccentricityMS:       rep.OutEccentricityMS,
		MaxEccentricitySLAMS:    rep.MaxEccentricitySLAMS,
		FarthestTargetNode:      rep.FarthestTargetNode,
		FarthestCanonicalPath:   rep.FarthestCanonicalPath,
		TotalShortestPathSumMS:  rep.TotalShortestPathSumMS,
		TotalDualPotentialSumMS: rep.TotalDualPotentialSumMS,
		MaxDualSlackViolationMS: rep.MaxDualSlackViolationMS,
		MaxTreeTightnessErrMS:   rep.MaxTreeTightnessErrMS,
		EccentricityUtilization: rep.EccentricityUtilization,
		ClampedEccentricityPct:  rep.ClampedEccentricityPct,
		NonNegativeWeightsOK:    rep.NonNegativeWeightsOK,
		AllNodesReachable:       rep.AllNodesReachable,
		DualFeasibilityVerified: rep.DualFeasibilityVerified,
		TreeTightnessVerified:   rep.TreeTightnessVerified,
		AssuranceScorePct:       rep.AssuranceScorePct,
		HostAgentVerified:       hostVerified,
		Diagnostic:              rep.Diagnostic,
		NodePotentials:          pots,
		Verdict:                 rep.Verdict,
		GateArborescenceSafe:    rep.GateArborescenceSafe,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		CertifiedBy:             actor.Email,
		CertifiedAt:             time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.DijkstraProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableDijkstraProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.DijkstraProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateArborescenceSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "dijkstra", rec.ProofID, "dijkstra.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgDijkstraProofs lists Pairing-Heap Dijkstra arborescence proofs newest-first.
func (s *Service) ListOrgDijkstraProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.DijkstraProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "dijkstra.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.DijkstraProofRecord](ctx, s.Core.DB, domain.TableDijkstraProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2: Prim-Jarnik Priority-Cut Broadcast MST & Minimax Bottleneck Certifier (/servers + HostAgent)
// ============================================================================

// RunPrimInput configures a Prim-Jarnik priority-cut broadcast MST synthesis run.
type RunPrimInput struct {
	OrgID    string `json:"org_id"`
	ServerID string `json:"server_id,omitempty"`
	TreeName string `json:"tree_name"`
	Preset   string `json:"preset"`
}

// RunOrgPrimSynthesize executes Prim-Jarnik MST synthesis co-verified on HostAgent.
func (s *Service) RunOrgPrimSynthesize(ctx context.Context, actor *domain.User, in RunPrimInput) (domain.PrimProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "prim.synthesize")
	if err != nil {
		return domain.PrimProofRecord{}, err
	}

	spec := prim.PresetPrimSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TreeName))
	var rep *prim.PrimReport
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
			var hResp agent.SynthesizeHostPrimBroadcastTreeResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "SynthesizeHostPrimBroadcastTree", agent.SynthesizeHostPrimBroadcastTreeReq{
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
		localRep, pErr := prim.SynthesizePrimBroadcastTree(spec)
		if pErr != nil {
			return domain.PrimProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, pErr)
		}
		rep = localRep
	}

	edges := make([]domain.PrimTreeEdgeRecordItem, len(rep.TreeEdges))
	for i, te := range rep.TreeEdges {
		edges[i] = domain.PrimTreeEdgeRecordItem{
			GrowthStep:               te.GrowthStep,
			ParentHost:               te.ParentHost,
			ChildHost:                te.ChildHost,
			EdgeLabel:                te.EdgeLabel,
			WeightMicros:             te.WeightMicros,
			BandwidthGbps:            te.BandwidthGbps,
			RootPathBottleneckMicros: te.RootPathBottleneckMicros,
			CutCrossingsChecked:      te.CutCrossingsChecked,
			MinCutSlackMicros:        te.MinCutSlackMicros,
			ClampedWeightBarPct:      te.ClampedWeightBarPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.PrimProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("pm")[3:9],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		TreeName:                  rep.TreeName,
		Preset:                    rep.Preset,
		RootHost:                  rep.RootHost,
		HostsCount:                rep.HostsCount,
		CandidateLinksCount:       rep.CandidateLinksCount,
		VisitedHostsCount:         rep.VisitedHostsCount,
		TreeEdgesCount:            rep.TreeEdgesCount,
		HeapDecreaseKeyOps:        rep.HeapDecreaseKeyOps,
		TotalMSTWeightMicros:      rep.TotalMSTWeightMicros,
		MaxRootBottleneckMicros:   rep.MaxRootBottleneckMicros,
		BottleneckSLACapMicros:    rep.BottleneckSLACapMicros,
		MinFundamentalCutSlack:    rep.MinFundamentalCutSlack,
		MaxMinimaxPathDiscrepancy: rep.MaxMinimaxPathDiscrepancy,
		MinTreeBandwidthGbps:      rep.MinTreeBandwidthGbps,
		BottleneckUtilizationPct:  rep.BottleneckUtilizationPct,
		ClampedBottleneckRingPct:  rep.ClampedBottleneckRingPct,
		ConnectedSpanningVerified: rep.ConnectedSpanningVerified,
		FundamentalCutVerified:    rep.FundamentalCutVerified,
		MinimaxBottleneckVerified: rep.MinimaxBottleneckVerified,
		AssuranceScorePct:         rep.AssuranceScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		TreeEdges:                 edges,
		Verdict:                   rep.Verdict,
		GateBroadcastSafe:         rep.GateBroadcastSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		SynthesizedBy:             actor.Email,
		SynthesizedAt:             time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.PrimProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TablePrimProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.PrimProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateBroadcastSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "prim", rec.ProofID, "prim.synthesize", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgPrimProofs lists Prim-Jarnik priority-cut broadcast MST proofs newest-first.
func (s *Service) ListOrgPrimProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.PrimProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "prim.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.PrimProofRecord](ctx, s.Core.DB, domain.TablePrimProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].SynthesizedAt.After(items[j].SynthesizedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3: Saad-Schultz Restarted GMRES(m) Arnoldi-Givens Non-Symmetric Solver (/observability)
// ============================================================================

// RunGMRESInput configures a Restarted GMRES(m) Arnoldi-Givens drift solve.
type RunGMRESInput struct {
	OrgID      string `json:"org_id"`
	SolverName string `json:"solver_name"`
	Preset     string `json:"preset"`
}

// RunOrgGMRESSolve executes Restarted GMRES(m) Arnoldi-Givens non-symmetric analysis.
func (s *Service) RunOrgGMRESSolve(ctx context.Context, actor *domain.User, in RunGMRESInput) (domain.GMRESScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "gmres.solve")
	if err != nil {
		return domain.GMRESScanRecord{}, err
	}

	spec := gmres.PresetGMRESSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.SolverName))
	rep, gErr := gmres.SolveGMRESArnoldi(spec)
	if gErr != nil {
		return domain.GMRESScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, gErr)
	}

	flows := make([]domain.GMRESServiceFlowRecordItem, len(rep.ServiceFlows))
	for i, sf := range rep.ServiceFlows {
		flows[i] = domain.GMRESServiceFlowRecordItem{
			ServiceIndex:      sf.ServiceIndex,
			ServiceName:       sf.ServiceName,
			SolvedFlowRateRPS: sf.SolvedFlowRateRPS,
			AsymmetrySkewNorm: sf.AsymmetrySkewNorm,
			NodeStatus:        sf.NodeStatus,
			ClampedFlowBarPct: sf.ClampedFlowBarPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.GMRESScanRecord{
		ScanID:                        rep.ScanID + "_" + genID("gm")[3:9],
		OrgID:                         org.OrgID,
		SolverName:                    rep.SolverName,
		Preset:                        rep.Preset,
		DimensionN:                    rep.DimensionN,
		KrylovSubspaceDimM:            rep.KrylovSubspaceDimM,
		RestartCyclesUsed:             rep.RestartCyclesUsed,
		MaxRestartsAllowed:            rep.MaxRestartsAllowed,
		TotalArnoldiSteps:             rep.TotalArnoldiSteps,
		GivensRotationsApplied:        rep.GivensRotationsApplied,
		RelativeResidualNorm:          rep.RelativeResidualNorm,
		NonSymmetryRatioPct:           rep.NonSymmetryRatioPct,
		SymmetricPartMinEigenvalue:    rep.SymmetricPartMinEigenvalue,
		MaxArnoldiOrthogonalityErr:    rep.MaxArnoldiOrthogonalityErr,
		PeakSolvedFlowRPS:             rep.PeakSolvedFlowRPS,
		RestartBudgetUtilizationPct:   rep.RestartBudgetUtilizationPct,
		ClampedRestartRingPct:         rep.ClampedRestartRingPct,
		CoerciveFieldOfValuesOK:       rep.CoerciveFieldOfValuesOK,
		ArnoldiOrthonormalityVerified: rep.ArnoldiOrthonormalityVerified,
		ResidualConvergedOK:           rep.ResidualConvergedOK,
		HealthScorePct:                rep.HealthScorePct,
		Diagnostic:                    rep.Diagnostic,
		ServiceFlows:                  flows,
		Verdict:                       rep.Verdict,
		GateConverged:                 rep.GateConverged,
		ProofDigestSHA256:             rep.ProofDigestSHA256,
		ProofHeadHex:                  headHex,
		ProofTailHex:                  tailHex,
		SolvedBy:                      actor.Email,
		SolvedAt:                      time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.GMRESScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableGMRESScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.GMRESScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateConverged {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "gmres", rec.ScanID, "gmres.solve", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgGMRESScans lists Restarted GMRES(m) Arnoldi-Givens drift scans newest-first.
func (s *Service) ListOrgGMRESScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.GMRESScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "gmres.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.GMRESScanRecord](ctx, s.Core.DB, domain.TableGMRESScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4: Beck-Teboulle MFISTA l1-Sparse SKU Pruner & Composite Optimizer (/billing)
// ============================================================================

// RunProximalGradInput configures an MFISTA l1-sparse SKU pruning run.
type RunProximalGradInput struct {
	OrgID         string `json:"org_id"`
	OptimizerName string `json:"optimizer_name"`
	Preset        string `json:"preset"`
}

// RunOrgProximalGradPrune executes Beck-Teboulle MFISTA l1-sparse SKU pruning.
func (s *Service) RunOrgProximalGradPrune(ctx context.Context, actor *domain.User, in RunProximalGradInput) (domain.ProximalGradPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "proximalgrad.prune")
	if err != nil {
		return domain.ProximalGradPlanRecord{}, err
	}

	spec := proximalgrad.PresetProximalGradSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.OptimizerName))
	rep, pErr := proximalgrad.OptimizeProximalGradSparse(spec)
	if pErr != nil {
		return domain.ProximalGradPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, pErr)
	}

	allocs := make([]domain.ProximalSKUAllocationRecordItem, len(rep.SKUAllocations))
	for i, sa := range rep.SKUAllocations {
		allocs[i] = domain.ProximalSKUAllocationRecordItem{
			SKUName:            sa.SKUName,
			OptimalUnits:       sa.OptimalUnits,
			UnitHourlyUSD:      sa.UnitHourlyUSD,
			LineHourlyUSD:      sa.LineHourlyUSD,
			ReducedSubgradient: sa.ReducedSubgradient,
			PrunedToExactZero:  sa.PrunedToExactZero,
			ClampedSpendBarPct: sa.ClampedSpendBarPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.ProximalGradPlanRecord{
		PlanID:                      rep.PlanID + "_" + genID("px")[3:9],
		OrgID:                       org.OrgID,
		OptimizerName:               rep.OptimizerName,
		Preset:                      rep.Preset,
		SKUsCount:                   rep.SKUsCount,
		ResourcesCount:              rep.ResourcesCount,
		FISTAIterationsRun:          rep.FISTAIterationsRun,
		BacktrackingSteps:           rep.BacktrackingSteps,
		PrunedZeroSKUs:              rep.PrunedZeroSKUs,
		ActiveNonZeroSKUs:           rep.ActiveNonZeroSKUs,
		MinPrunedZeroTarget:         rep.MinPrunedZeroTarget,
		SparsityRatioPct:            rep.SparsityRatioPct,
		TotalHourlySpendUSD:         rep.TotalHourlySpendUSD,
		HourlySpendCapUSD:           rep.HourlySpendCapUSD,
		CompositeObjectiveVal:       rep.CompositeObjectiveVal,
		DemandMismatchRMSE:          rep.DemandMismatchRMSE,
		TerminalLipschitzL:          rep.TerminalLipschitzL,
		GradientMappingNorm:         rep.GradientMappingNorm,
		MaxKKTStationarityViolation: rep.MaxKKTStationarityViolation,
		SpendUtilizationPct:         rep.SpendUtilizationPct,
		ClampedSpendRingPct:         rep.ClampedSpendRingPct,
		MonotoneDescentVerified:     rep.MonotoneDescentVerified,
		KKTSubgradientVerified:      rep.KKTSubgradientVerified,
		DemandTargetCoveredOK:       rep.DemandTargetCoveredOK,
		AssuranceScorePct:           rep.AssuranceScorePct,
		Diagnostic:                  rep.Diagnostic,
		SKUAllocations:              allocs,
		Verdict:                     rep.Verdict,
		GateSparseSafe:              rep.GateSparseSafe,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		ProofHeadHex:                headHex,
		ProofTailHex:                tailHex,
		OptimizedBy:                 actor.Email,
		OptimizedAt:                 time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.ProximalGradPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableProximalGradPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.ProximalGradPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateSparseSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "proximalgrad", rec.PlanID, "proximalgrad.prune", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgProximalGradPlans lists Beck-Teboulle MFISTA l1-sparse SKU pruning plans newest-first.
func (s *Service) ListOrgProximalGradPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.ProximalGradPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "proximalgrad.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ProximalGradPlanRecord](ctx, s.Core.DB, domain.TableProximalGradPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].OptimizedAt.After(items[j].OptimizedAt) })
	return items, nil
}
