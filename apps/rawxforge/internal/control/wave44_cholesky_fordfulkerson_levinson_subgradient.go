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
	"github.com/ericsonweah/rawgo/primitives/cholesky"
	"github.com/ericsonweah/rawgo/primitives/fordfulkerson"
	"github.com/ericsonweah/rawgo/primitives/levinson"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/subgradient"
)

// ============================================================================
// Pillar 1: Banachiewicz-Cholesky SPD L*L^T & Sylvester Inertia (/servers + HostAgent)
// ============================================================================

// RunCholeskyInput configures a Banachiewicz-Cholesky & Sylvester inertia certification run.
type RunCholeskyInput struct {
	OrgID      string `json:"org_id"`
	ServerID   string `json:"server_id,omitempty"`
	MatrixName string `json:"matrix_name"`
	Preset     string `json:"preset"`
}

// RunOrgCholeskyCertify executes Banachiewicz-Cholesky certification co-verified on HostAgent.
func (s *Service) RunOrgCholeskyCertify(ctx context.Context, actor *domain.User, in RunCholeskyInput) (domain.CholeskyProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "cholesky.certify")
	if err != nil {
		return domain.CholeskyProofRecord{}, err
	}

	spec := cholesky.PresetCholeskySpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.MatrixName))
	var rep *cholesky.CholeskyReport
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
			var hResp agent.CertifyHostCholeskyInertiaResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostCholeskyInertia", agent.CertifyHostCholeskyInertiaReq{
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
		localRep, cErr := cholesky.CertifyCholeskyInertia(spec)
		if cErr != nil {
			return domain.CholeskyProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	pivots := make([]domain.CholeskyPivotRecordItem, len(rep.PivotItems))
	for i, p := range rep.PivotItems {
		pivots[i] = domain.CholeskyPivotRecordItem{
			NodeIndex:       p.NodeIndex,
			NodeLabel:       p.NodeLabel,
			CholeskyDiagLkk: p.CholeskyDiagLkk,
			LDLPivotDk:      p.LDLPivotDk,
			SolvedResponseX: p.SolvedResponseX,
			PivotSign:       p.PivotSign,
			ClampedPivotPct: p.ClampedPivotPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.CholeskyProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("ch")[3:9],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		MatrixName:                rep.MatrixName,
		Preset:                    rep.Preset,
		DimensionN:                rep.DimensionN,
		InertiaPositivePlus:       rep.InertiaPositivePlus,
		InertiaNegativeMinus:      rep.InertiaNegativeMinus,
		InertiaZeroNull:           rep.InertiaZeroNull,
		BreakdownMinorIndex:       rep.BreakdownMinorIndex,
		MinCholeskyDiagLkk:        rep.MinCholeskyDiagLkk,
		MaxCholeskyDiagLkk:        rep.MaxCholeskyDiagLkk,
		MinLDLPivotDk:             rep.MinLDLPivotDk,
		LogDeterminant:            rep.LogDeterminant,
		SpectralCondition2:        rep.SpectralCondition2,
		MaxConditionCap:           rep.MaxConditionCap,
		SymmetryDefectFrob:        rep.SymmetryDefectFrob,
		LLTBackwardRelErr:         rep.LLTBackwardRelErr,
		LDLTBackwardRelErr:        rep.LDLTBackwardRelErr,
		LinearSolveRelResidual:    rep.LinearSolveRelResidual,
		ConditionUtilizationPct:   rep.ConditionUtilizationPct,
		ClampedConditionRingPct:   rep.ClampedConditionRingPct,
		SymmetricVerified:         rep.SymmetricVerified,
		StrictSPDVerified:         rep.StrictSPDVerified,
		LLTReconstructionVerified: rep.LLTReconstructionVerified,
		TriangularSolveVerified:   rep.TriangularSolveVerified,
		AssuranceScorePct:         rep.AssuranceScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		PivotItems:                pivots,
		Verdict:                   rep.Verdict,
		GateSPDInertiaSafe:        rep.GateSPDInertiaSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		CertifiedBy:               actor.Email,
		CertifiedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.CholeskyProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableCholeskyProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.CholeskyProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateSPDInertiaSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "cholesky", rec.ProofID, "cholesky.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgCholeskyProofs lists Banachiewicz-Cholesky inertia certificates newest-first.
func (s *Service) ListOrgCholeskyProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.CholeskyProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "cholesky.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.CholeskyProofRecord](ctx, s.Core.DB, domain.TableCholeskyProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2: Gabow Capacity-Scaling Ford-Fulkerson Max-Flow (/networking + HostAgent)
// ============================================================================

// RunFordFulkersonInput configures a Gabow Delta-scaling max-flow & min-cut run.
type RunFordFulkersonInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	NetworkName string `json:"network_name"`
	Preset      string `json:"preset"`
}

// RunOrgFordFulkersonCertify executes Gabow Delta-scaling max-flow certification co-verified on HostAgent.
func (s *Service) RunOrgFordFulkersonCertify(ctx context.Context, actor *domain.User, in RunFordFulkersonInput) (domain.FordFulkersonProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "fordfulkerson.certify")
	if err != nil {
		return domain.FordFulkersonProofRecord{}, err
	}

	spec := fordfulkerson.PresetFordFulkersonSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.NetworkName))
	var rep *fordfulkerson.FordFulkersonReport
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
			var hResp agent.CertifyHostFordFulkersonScalingFlowResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostFordFulkersonScalingFlow", agent.CertifyHostFordFulkersonScalingFlowReq{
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
		localRep, fErr := fordfulkerson.CertifyFordFulkersonScaling(spec)
		if fErr != nil {
			return domain.FordFulkersonProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, fErr)
		}
		rep = localRep
	}

	pipes := make([]domain.FordFulkersonPipeRecordItem, len(rep.PipeFlows))
	for i, pf := range rep.PipeFlows {
		pipes[i] = domain.FordFulkersonPipeRecordItem{
			PipeLabel:         pf.PipeLabel,
			FromNode:          pf.FromNode,
			ToNode:            pf.ToNode,
			ShippedFlowGbps:   pf.ShippedFlowGbps,
			CapacityGbps:      pf.CapacityGbps,
			ResidualGbps:      pf.ResidualGbps,
			CrossesMinCut:     pf.CrossesMinCut,
			ClampedFlowBarPct: pf.ClampedFlowBarPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.FordFulkersonProofRecord{
		ProofID:                     rep.ProofID + "_" + genID("ff")[3:9],
		OrgID:                       org.OrgID,
		ServerID:                    serverID,
		NetworkName:                 rep.NetworkName,
		Preset:                      rep.Preset,
		SourceNode:                  rep.SourceNode,
		SinkNode:                    rep.SinkNode,
		NodesCount:                  rep.NodesCount,
		PipesCount:                  rep.PipesCount,
		ScalingPhasesRun:            rep.ScalingPhasesRun,
		AugmentingPathsFound:        rep.AugmentingPathsFound,
		InitialDeltaGbps:            rep.InitialDeltaGbps,
		MaxFlowGbps:                 rep.MaxFlowGbps,
		MinCutCapacityGbps:          rep.MinCutCapacityGbps,
		RequiredDemandGbps:          rep.RequiredDemandGbps,
		MaxFlowMinCutGapGbps:        rep.MaxFlowMinCutGapGbps,
		MaxConservationErrGbps:      rep.MaxConservationErrGbps,
		SourceSidePartition:         rep.SourceSidePartition,
		SinkSidePartition:           rep.SinkSidePartition,
		SaturatedCutPipesCount:      rep.SaturatedCutPipesCount,
		DemandCoveragePct:           rep.DemandCoveragePct,
		ClampedDemandRingPct:        rep.ClampedDemandRingPct,
		FlowConservationVerified:    rep.FlowConservationVerified,
		StrongMaxFlowMinCutVerified: rep.StrongMaxFlowMinCutVerified,
		CutSaturationVerified:       rep.CutSaturationVerified,
		AssuranceScorePct:           rep.AssuranceScorePct,
		HostAgentVerified:           hostVerified,
		Diagnostic:                  rep.Diagnostic,
		PipeFlows:                   pipes,
		Verdict:                     rep.Verdict,
		GateMaxFlowSafe:             rep.GateMaxFlowSafe,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		ProofHeadHex:                headHex,
		ProofTailHex:                tailHex,
		CertifiedBy:                 actor.Email,
		CertifiedAt:                 time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.FordFulkersonProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableFordFulkersonProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.FordFulkersonProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateMaxFlowSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "fordfulkerson", rec.ProofID, "fordfulkerson.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgFordFulkersonProofs lists Gabow Delta-scaling max-flow proofs newest-first.
func (s *Service) ListOrgFordFulkersonProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.FordFulkersonProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "fordfulkerson.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.FordFulkersonProofRecord](ctx, s.Core.DB, domain.TableFordFulkersonProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3: Levinson-Durbin Toeplitz Yule-Walker & Schur Scanner (/observability)
// ============================================================================

// RunLevinsonInput configures a Levinson-Durbin Toeplitz AR(p) & Schur stability scan.
type RunLevinsonInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgLevinsonScan executes O(p^2) Levinson-Durbin Toeplitz Yule-Walker & Schur analysis.
func (s *Service) RunOrgLevinsonScan(ctx context.Context, actor *domain.User, in RunLevinsonInput) (domain.LevinsonScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "levinson.scan")
	if err != nil {
		return domain.LevinsonScanRecord{}, err
	}

	spec := levinson.PresetLevinsonSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := levinson.ScanLevinsonToeplitz(spec)
	if err != nil {
		return domain.LevinsonScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	stages := make([]domain.LevinsonStageRecordItem, len(rep.OrderStages))
	for i, st := range rep.OrderStages {
		stages[i] = domain.LevinsonStageRecordItem{
			OrderM:               st.OrderM,
			LagLabel:             st.LagLabel,
			ReflectionPARCOR:     st.ReflectionPARCOR,
			ReflectionAbs:        st.ReflectionAbs,
			FinalARCoeff:         st.FinalARCoeff,
			PredictionVarianceEm: st.PredictionVarianceEm,
			StageStatus:          st.StageStatus,
			ClampedReflectionPct: st.ClampedReflectionPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.LevinsonScanRecord{
		ScanID:                        rep.ScanID + "_" + genID("lv")[3:9],
		OrgID:                         org.OrgID,
		ScannerName:                   rep.ScannerName,
		Preset:                        rep.Preset,
		ModelOrderP:                   rep.ModelOrderP,
		ZeroLagVarianceR0:             rep.ZeroLagVarianceR0,
		TerminalPredictionVarianceEp:  rep.TerminalPredictionVarianceEp,
		VarianceReductionPct:          rep.VarianceReductionPct,
		MaxReflectionAbs:              rep.MaxReflectionAbs,
		MaxReflectionAbsCap:           rep.MaxReflectionAbsCap,
		MinSchurUnitDiskMargin:        rep.MinSchurUnitDiskMargin,
		YuleWalkerRelativeResidual:    rep.YuleWalkerRelativeResidual,
		ReflectionCapUtilizationPct:   rep.ReflectionCapUtilizationPct,
		ClampedReflectionRingPct:      rep.ClampedReflectionRingPct,
		ToeplitzPositiveDefiniteOK:    rep.ToeplitzPositiveDefiniteOK,
		SchurMinimumPhaseVerified:     rep.SchurMinimumPhaseVerified,
		VarianceDecayMonotoneVerified: rep.VarianceDecayMonotoneVerified,
		YuleWalkerSolvedVerified:      rep.YuleWalkerSolvedVerified,
		HealthScorePct:                rep.HealthScorePct,
		Diagnostic:                    rep.Diagnostic,
		OrderStages:                   stages,
		Verdict:                       rep.Verdict,
		GateSchurStable:               rep.GateSchurStable,
		ProofDigestSHA256:             rep.ProofDigestSHA256,
		ProofHeadHex:                  headHex,
		ProofTailHex:                  tailHex,
		ScannedBy:                     actor.Email,
		ScannedAt:                     time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.LevinsonScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableLevinsonScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.LevinsonScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateSchurStable {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "levinson", rec.ScanID, "levinson.scan", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgLevinsonScans lists Levinson-Durbin Toeplitz scans newest-first.
func (s *Service) ListOrgLevinsonScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.LevinsonScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "levinson.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.LevinsonScanRecord](ctx, s.Core.DB, domain.TableLevinsonScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4: Polyak Step-Size Subgradient Nonsmooth Spend Optimizer (/billing)
// ============================================================================

// RunSubgradientInput configures a Polyak subgradient nonsmooth piecewise spend optimization run.
type RunSubgradientInput struct {
	OrgID         string `json:"org_id"`
	OptimizerName string `json:"optimizer_name"`
	Preset        string `json:"preset"`
}

// RunOrgSubgradientOptimize executes Polyak step-size subgradient optimization.
func (s *Service) RunOrgSubgradientOptimize(ctx context.Context, actor *domain.User, in RunSubgradientInput) (domain.SubgradientPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "subgradient.optimize")
	if err != nil {
		return domain.SubgradientPlanRecord{}, err
	}

	spec := subgradient.PresetSubgradientSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.OptimizerName))
	rep, err := subgradient.OptimizeSubgradientPolyak(spec)
	if err != nil {
		return domain.SubgradientPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	chs := make([]domain.SubgradientChannelRecordItem, len(rep.ChannelAllocations))
	for i, ch := range rep.ChannelAllocations {
		chs[i] = domain.SubgradientChannelRecordItem{
			ChannelName:        ch.ChannelName,
			OptimalUnits:       ch.OptimalUnits,
			LowerBound:         ch.LowerBound,
			UpperBound:         ch.UpperBound,
			BaseLineUSD:        ch.BaseLineUSD,
			HullSubgradient:    ch.HullSubgradient,
			ClampedSpendBarPct: ch.ClampedSpendBarPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.SubgradientPlanRecord{
		PlanID:                    rep.PlanID + "_" + genID("sg")[3:9],
		OrgID:                     org.OrgID,
		OptimizerName:             rep.OptimizerName,
		Preset:                    rep.Preset,
		ChannelsCount:             rep.ChannelsCount,
		PiecesCount:               rep.PiecesCount,
		ActiveCreasePiecesCount:   rep.ActiveCreasePiecesCount,
		IterationsRun:             rep.IterationsRun,
		KinkSwitchesCount:         rep.KinkSwitchesCount,
		BestPrimalSpendUSD:        rep.BestPrimalSpendUSD,
		BestDualLowerBoundUSD:     rep.BestDualLowerBoundUSD,
		PrimalDualSubgradGapUSD:   rep.PrimalDualSubgradGapUSD,
		HourlyBudgetCapUSD:        rep.HourlyBudgetCapUSD,
		PeakPieceSurchargeUSD:     rep.PeakPieceSurchargeUSD,
		SpendUtilizationPct:       rep.SpendUtilizationPct,
		ClampedSpendRingPct:       rep.ClampedSpendRingPct,
		DualLowerBoundVerified:    rep.DualLowerBoundVerified,
		PolyakGapConverged:        rep.PolyakGapConverged,
		CreaseEquilibriumVerified: rep.CreaseEquilibriumVerified,
		AssuranceScorePct:         rep.AssuranceScorePct,
		Diagnostic:                rep.Diagnostic,
		ChannelAllocations:        chs,
		Verdict:                   rep.Verdict,
		GateSubgradSafe:           rep.GateSubgradSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		OptimizedBy:               actor.Email,
		OptimizedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.SubgradientPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSubgradientPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.SubgradientPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateSubgradSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "subgradient", rec.PlanID, "subgradient.optimize", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgSubgradientPlans lists Polyak subgradient nonsmooth spend plans newest-first.
func (s *Service) ListOrgSubgradientPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.SubgradientPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "subgradient.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.SubgradientPlanRecord](ctx, s.Core.DB, domain.TableSubgradientPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].OptimizedAt.After(items[j].OptimizedAt) })
	return items, nil
}
