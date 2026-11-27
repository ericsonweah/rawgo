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
	"github.com/ericsonweah/rawgo/primitives/boruvka"
	"github.com/ericsonweah/rawgo/primitives/floydwarshall"
	"github.com/ericsonweah/rawgo/primitives/gomorycut"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/sinkhornknopp"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: Floyd-Warshall-Kleene All-Pairs Tropical Closure (/networking + HostAgent)
// ============================================================================

// RunFloydWarshallInput configures an all-pairs tropical closure check.
type RunFloydWarshallInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ClosureName string `json:"closure_name"`
	Preset      string `json:"preset"`
}

// RunOrgFloydWarshallClosure computes Floyd-Warshall tropical closure co-verified on HostAgent.
func (s *Service) RunOrgFloydWarshallClosure(ctx context.Context, actor *domain.User, in RunFloydWarshallInput) (domain.FloydWarshallProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "floydwarshall.compute")
	if err != nil {
		return domain.FloydWarshallProofRecord{}, err
	}

	spec := floydwarshall.PresetFloydWarshallSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ClosureName))
	var rep *floydwarshall.FloydWarshallReport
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
			var hResp agent.ComputeHostFloydWarshallClosureResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "ComputeHostFloydWarshallClosure", agent.ComputeHostFloydWarshallClosureReq{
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
		localRep, fErr := floydwarshall.ComputeFloydWarshallClosure(spec)
		if fErr != nil {
			return domain.FloydWarshallProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, fErr)
		}
		rep = localRep
	}

	eccs := make([]domain.FloydRegionEccentricityItem, len(rep.RegionEccentricities))
	for i, re := range rep.RegionEccentricities {
		eccs[i] = domain.FloydRegionEccentricityItem{
			RegionName:        re.RegionName,
			OutEccentricityMS: re.OutEccentricityMS,
			InEccentricityMS:  re.InEccentricityMS,
			DiagonalTraceMS:   re.DiagonalTraceMS,
			FarthestPeer:      re.FarthestPeer,
			NextHopTowardPeer: re.NextHopTowardPeer,
			ClampedEccBarPct:  re.ClampedEccBarPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.FloydWarshallProofRecord{
		ProofID:                     rep.ProofID + "_" + genID("fw")[3:9],
		OrgID:                       org.OrgID,
		ServerID:                    serverID,
		ClosureName:                 rep.ClosureName,
		Preset:                      rep.Preset,
		NodesCount:                  rep.NodesCount,
		EdgesCount:                  rep.EdgesCount,
		OrderedPairsTotal:           rep.OrderedPairsTotal,
		ReachablePairsCount:         rep.ReachablePairsCount,
		RelaxationsCount:            rep.RelaxationsCount,
		NetworkDiameterMS:           rep.NetworkDiameterMS,
		DiameterBudgetMS:            rep.DiameterBudgetMS,
		MaxRoundTripAsymmetryMS:     rep.MaxRoundTripAsymmetryMS,
		MinDiagonalTraceMS:          rep.MinDiagonalTraceMS,
		MaxTriangleSlackViolationMS: rep.MaxTriangleSlackViolationMS,
		DiameterUtilizationPct:      rep.DiameterUtilizationPct,
		ClampedDiameterRingPct:      rep.ClampedDiameterRingPct,
		DiameterPairLabel:           rep.DiameterPairLabel,
		DiameterCanonicalPath:       rep.DiameterCanonicalPath,
		NegativeTraceWitness:        rep.NegativeTraceWitness,
		DiagonalNonNegativeVerified: rep.DiagonalNonNegativeVerified,
		TriangleInequalityVerified:  rep.TriangleInequalityVerified,
		AllPairsStronglyConnected:   rep.AllPairsStronglyConnected,
		AssuranceScorePct:           rep.AssuranceScorePct,
		HostAgentVerified:           hostVerified,
		Diagnostic:                  rep.Diagnostic,
		RegionEccentricities:        eccs,
		Verdict:                     rep.Verdict,
		GateMetric:                  rep.GateMetric,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		ProofHeadHex:                headHex,
		ProofTailHex:                tailHex,
		ComputedBy:                  actor.Email,
		ComputedAt:                  time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.FloydWarshallProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableFloydWarshallProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.FloydWarshallProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateMetric {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "floydwarshall", rec.ProofID, "floydwarshall.compute", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgFloydWarshallProofs lists Floyd-Warshall tropical closure proofs newest-first.
func (s *Service) ListOrgFloydWarshallProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.FloydWarshallProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "floydwarshall.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.FloydWarshallProofRecord](ctx, s.Core.DB, domain.TableFloydWarshallProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].ComputedAt.After(items[j].ComputedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2: Boruvka-Sollin Parallel Minimum-Spanning Broadcast Forest (/servers + HostAgent)
// ============================================================================

// RunBoruvkaInput configures a Boruvka-Sollin parallel MST broadcast forest synthesis.
type RunBoruvkaInput struct {
	OrgID      string `json:"org_id"`
	ServerID   string `json:"server_id,omitempty"`
	ForestName string `json:"forest_name"`
	Preset     string `json:"preset"`
}

// RunOrgBoruvkaSynthesize runs Boruvka-Sollin parallel MST synthesis co-verified on HostAgent.
func (s *Service) RunOrgBoruvkaSynthesize(ctx context.Context, actor *domain.User, in RunBoruvkaInput) (domain.BoruvkaProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "boruvka.synthesize")
	if err != nil {
		return domain.BoruvkaProofRecord{}, err
	}

	spec := boruvka.PresetBoruvkaSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ForestName))
	var rep *boruvka.BoruvkaReport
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
			var hResp agent.SynthesizeHostBoruvkaForestResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "SynthesizeHostBoruvkaForest", agent.SynthesizeHostBoruvkaForestReq{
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
		localRep, bErr := boruvka.SynthesizeBoruvkaForest(spec)
		if bErr != nil {
			return domain.BoruvkaProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, bErr)
		}
		rep = localRep
	}

	edges := make([]domain.BoruvkaTreeEdgeRecordItem, len(rep.SelectedTreeEdges))
	for i, te := range rep.SelectedTreeEdges {
		edges[i] = domain.BoruvkaTreeEdgeRecordItem{
			EdgeLabel:             te.EdgeLabel,
			BoruvkaRound:          te.BoruvkaRound,
			CostMicros:            te.CostMicros,
			BandwidthGbps:         te.BandwidthGbps,
			HasBackupChord:        te.HasBackupChord,
			ReplacementCostMicros: te.ReplacementCostMicros,
			CutSlackMicros:        te.CutSlackMicros,
			ClampedCostBarPct:     te.ClampedCostBarPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.BoruvkaProofRecord{
		ProofID:                rep.ProofID + "_" + genID("bv")[3:9],
		OrgID:                  org.OrgID,
		ServerID:               serverID,
		ForestName:             rep.ForestName,
		Preset:                 rep.Preset,
		HostsCount:             rep.HostsCount,
		CandidateLinksCount:    rep.CandidateLinksCount,
		TreeEdgesCount:         rep.TreeEdgesCount,
		ConnectedComponents:    rep.ConnectedComponents,
		BoruvkaRounds:          rep.BoruvkaRounds,
		BridgeEdgesCount:       rep.BridgeEdgesCount,
		TotalMSTCostMicros:     rep.TotalMSTCostMicros,
		CostBudgetMicros:       rep.CostBudgetMicros,
		BottleneckLinkGbps:     rep.BottleneckLinkGbps,
		WorstNMinus1CostMicros: rep.WorstNMinus1CostMicros,
		BudgetUtilizationPct:   rep.BudgetUtilizationPct,
		ClampedBudgetRingPct:   rep.ClampedBudgetRingPct,
		CutOptimalityVerified:  rep.CutOptimalityVerified,
		CyclePropertyVerified:  rep.CyclePropertyVerified,
		NMinus1BiconnectedOK:   rep.NMinus1BiconnectedOK,
		AssuranceScorePct:      rep.AssuranceScorePct,
		HostAgentVerified:      hostVerified,
		Diagnostic:             rep.Diagnostic,
		SelectedTreeEdges:      edges,
		Verdict:                rep.Verdict,
		GateBroadcastSafe:      rep.GateBroadcastSafe,
		ProofDigestSHA256:      rep.ProofDigestSHA256,
		ProofHeadHex:           headHex,
		ProofTailHex:           tailHex,
		SynthesizedBy:          actor.Email,
		SynthesizedAt:          time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.BoruvkaProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBoruvkaProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.BoruvkaProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateBroadcastSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "boruvka", rec.ProofID, "boruvka.synthesize", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgBoruvkaProofs lists Boruvka MST broadcast forest certificates newest-first.
func (s *Service) ListOrgBoruvkaProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.BoruvkaProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "boruvka.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BoruvkaProofRecord](ctx, s.Core.DB, domain.TableBoruvkaProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].SynthesizedAt.After(items[j].SynthesizedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3: Sinkhorn-Knopp Entropic Optimal Transport Traffic Balancer (/deployments)
// ============================================================================

// RunSinkhornKnoppInput configures an entropic optimal-transport balancing run.
type RunSinkhornKnoppInput struct {
	OrgID        string `json:"org_id"`
	BalancerName string `json:"balancer_name"`
	Preset       string `json:"preset"`
}

// RunOrgSinkhornKnoppBalance solves Sinkhorn-Knopp doubly-stochastic traffic balancing.
func (s *Service) RunOrgSinkhornKnoppBalance(ctx context.Context, actor *domain.User, in RunSinkhornKnoppInput) (domain.SinkhornKnoppPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "sinkhornknopp.balance")
	if err != nil {
		return domain.SinkhornKnoppPlanRecord{}, err
	}

	spec := sinkhornknopp.PresetSinkhornKnoppSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.BalancerName))
	rep, kErr := sinkhornknopp.BalanceSinkhornTransport(spec)
	if kErr != nil {
		return domain.SinkhornKnoppPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, kErr)
	}

	corridors := make([]domain.SinkhornCorridorItem, len(rep.DominantCorridors))
	for i, c := range rep.DominantCorridors {
		corridors[i] = domain.SinkhornCorridorItem{
			CorridorLabel:     c.CorridorLabel,
			CoupledMassPct:    c.CoupledMassPct,
			RouteLatencyMS:    c.RouteLatencyMS,
			WeightedCostMS:    c.WeightedCostMS,
			CorridorStatus:    c.CorridorStatus,
			ClampedMassBarPct: c.ClampedMassBarPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.SinkhornKnoppPlanRecord{
		PlanID:                  rep.PlanID + "_" + genID("sk")[3:9],
		OrgID:                   org.OrgID,
		BalancerName:            rep.BalancerName,
		Preset:                  rep.Preset,
		SourcesCount:            rep.SourcesCount,
		TargetsCount:            rep.TargetsCount,
		ScalingSweepsRun:        rep.ScalingSweepsRun,
		EntropicEpsilon:         rep.EntropicEpsilon,
		ExpectedTransportMS:     rep.ExpectedTransportMS,
		TransportCostCapMS:      rep.TransportCostCapMS,
		ShannonEntropyNats:      rep.ShannonEntropyNats,
		MarginalL1Error:         rep.MarginalL1Error,
		HilbertProjectiveOsc:    rep.HilbertProjectiveOsc,
		EntropicDualityGap:      rep.EntropicDualityGap,
		CostUtilizationPct:      rep.CostUtilizationPct,
		ClampedCostRingPct:      rep.ClampedCostRingPct,
		MarginalsConvergedOK:    rep.MarginalsConvergedOK,
		EntropicDualityVerified: rep.EntropicDualityVerified,
		SupportHallFeasibleOK:   rep.SupportHallFeasibleOK,
		AssuranceScorePct:       rep.AssuranceScorePct,
		Diagnostic:              rep.Diagnostic,
		DominantCorridors:       corridors,
		Verdict:                 rep.Verdict,
		GateBalanced:            rep.GateBalanced,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		BalancedBy:              actor.Email,
		BalancedAt:              time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.SinkhornKnoppPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSinkhornKnoppPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.SinkhornKnoppPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateBalanced {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "sinkhornknopp", rec.PlanID, "sinkhornknopp.balance", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgSinkhornKnoppPlans lists Sinkhorn-Knopp transport plans newest-first.
func (s *Service) ListOrgSinkhornKnoppPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.SinkhornKnoppPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "sinkhornknopp.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.SinkhornKnoppPlanRecord](ctx, s.Core.DB, domain.TableSinkhornKnoppPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].BalancedAt.After(items[j].BalancedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4: Gomory-Chvatal Fractional Cutting-Plane Integer Quota Solver (/billing)
// ============================================================================

// RunGomoryCutInput configures a Gomory-Chvatal integer SKU cutting-plane run.
type RunGomoryCutInput struct {
	OrgID      string `json:"org_id"`
	SolverName string `json:"solver_name"`
	Preset     string `json:"preset"`
}

// RunOrgGomoryCutSolve executes LP relaxation + Gomory fractional cuts + dual-simplex pivots.
func (s *Service) RunOrgGomoryCutSolve(ctx context.Context, actor *domain.User, in RunGomoryCutInput) (domain.GomoryCutPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "gomorycut.solve")
	if err != nil {
		return domain.GomoryCutPlanRecord{}, err
	}

	spec := gomorycut.PresetGomoryCutSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.SolverName))
	rep, gErr := gomorycut.SolveGomoryCuttingPlane(spec)
	if gErr != nil {
		return domain.GomoryCutPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, gErr)
	}

	skus := make([]domain.GomorySKUItemRecord, len(rep.SKUReservations))
	for i, sr := range rep.SKUReservations {
		skus[i] = domain.GomorySKUItemRecord{
			SKUName:            sr.SKUName,
			LPFractionalUnits:  sr.LPFractionalUnits,
			IntegralUnits:      sr.IntegralUnits,
			UnitHourlyUSD:      sr.UnitHourlyUSD,
			LineHourlyUSD:      sr.LineHourlyUSD,
			ClampedSpendBarPct: sr.ClampedSpendBarPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.GomoryCutPlanRecord{
		PlanID:                    rep.PlanID + "_" + genID("gm")[3:9],
		OrgID:                     org.OrgID,
		SolverName:                rep.SolverName,
		Preset:                    rep.Preset,
		SKUsCount:                 rep.SKUsCount,
		ConstraintsCount:          rep.ConstraintsCount,
		GomoryCutsAdded:           rep.GomoryCutsAdded,
		DualSimplexPivots:         rep.DualSimplexPivots,
		LPRelaxationCostUSD:       rep.LPRelaxationCostUSD,
		IntegralOptimumCostUSD:    rep.IntegralOptimumCostUSD,
		HourlyBudgetCapUSD:        rep.HourlyBudgetCapUSD,
		IntegralityGapPct:         rep.IntegralityGapPct,
		MaxFractionalityResidual:  rep.MaxFractionalityResidual,
		BudgetUtilizationPct:      rep.BudgetUtilizationPct,
		ClampedBudgetRingPct:      rep.ClampedBudgetRingPct,
		FirstCutSummary:           rep.FirstCutSummary,
		IntegralityCertified:      rep.IntegralityCertified,
		IntegerHullEmptyCertified: rep.IntegerHullEmptyCertified,
		AllConstraintsSatisfied:   rep.AllConstraintsSatisfied,
		AssuranceScorePct:         rep.AssuranceScorePct,
		Diagnostic:                rep.Diagnostic,
		SKUReservations:           skus,
		Verdict:                   rep.Verdict,
		GateIntegralSolvent:       rep.GateIntegralSolvent,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		SolvedBy:                  actor.Email,
		SolvedAt:                  time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.GomoryCutPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableGomoryCutPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.GomoryCutPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateIntegralSolvent {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "gomorycut", rec.PlanID, "gomorycut.solve", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgGomoryCutPlans lists Gomory-Chvatal cutting-plane reservation plans newest-first.
func (s *Service) ListOrgGomoryCutPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.GomoryCutPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "gomorycut.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.GomoryCutPlanRecord](ctx, s.Core.DB, domain.TableGomoryCutPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
