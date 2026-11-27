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
	"github.com/ericsonweah/rawgo/primitives/eulerian"
	"github.com/ericsonweah/rawgo/primitives/lsqr"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/spfa"
	"github.com/ericsonweah/rawgo/primitives/steffensen"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: Hierholzer O(E) Eulerian Circuit & Trail Certifier (/servers + HostAgent)
// ============================================================================

// RunEulerianInput configures a Hierholzer O(E) Eulerian ring-sweep certification run.
type RunEulerianInput struct {
	OrgID    string `json:"org_id"`
	ServerID string `json:"server_id,omitempty"`
	RingName string `json:"ring_name"`
	Preset   string `json:"preset"`
}

// RunOrgEulerianCertify executes Hierholzer O(E) Eulerian certification co-verified on HostAgent.
func (s *Service) RunOrgEulerianCertify(ctx context.Context, actor *domain.User, in RunEulerianInput) (domain.EulerianProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "eulerian.certify")
	if err != nil {
		return domain.EulerianProofRecord{}, err
	}

	spec := eulerian.PresetEulerianSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.RingName))
	var rep *eulerian.EulerianReport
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
			var hResp agent.CertifyHostEulerianResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostEulerian", agent.CertifyHostEulerianReq{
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
		localRep, eErr := eulerian.CertifyEulerian(spec)
		if eErr != nil {
			return domain.EulerianProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, eErr)
		}
		rep = localRep
	}

	steps := make([]domain.EulerianStepRecordItem, len(rep.WalkSteps))
	for i, st := range rep.WalkSteps {
		steps[i] = domain.EulerianStepRecordItem{
			StepIndex:          st.StepIndex,
			EdgeID:             st.EdgeID,
			EdgeLabel:          st.EdgeLabel,
			FromNode:           st.FromNode,
			ToNode:             st.ToNode,
			SubtourSpliceDepth: st.SubtourSpliceDepth,
			ClampedProgressPct: st.ClampedProgressPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.EulerianProofRecord{
		ProofID:                 rep.ProofID + "_" + genID("eu")[3:9],
		OrgID:                   org.OrgID,
		ServerID:                serverID,
		RingName:                rep.RingName,
		Preset:                  rep.Preset,
		Directed:                rep.Directed,
		VerticesCount:           rep.VerticesCount,
		EdgesCount:              rep.EdgesCount,
		ActiveComponentsCount:   rep.ActiveComponentsCount,
		SweepMode:               rep.SweepMode,
		StartNode:               rep.StartNode,
		EndNode:                 rep.EndNode,
		ImbalancedVerticesCount: rep.ImbalancedVerticesCount,
		MaxImbalanceCap:         rep.MaxImbalanceCap,
		ImbalancedNodes:         rep.ImbalancedNodes,
		AugmentEdgesNeeded:      rep.AugmentEdgesNeeded,
		HierholzerStackPushes:   rep.HierholzerStackPushes,
		HierholzerSubtourSplice: rep.HierholzerSubtourSplice,
		SweepExposurePct:        rep.SweepExposurePct,
		ClampedSweepRingPct:     rep.ClampedSweepRingPct,
		SingleComponentOK:       rep.SingleComponentOK,
		ExactEdgeBijectionOK:    rep.ExactEdgeBijectionOK,
		WalkContinuityOK:        rep.WalkContinuityOK,
		ClosedRingVerified:      rep.ClosedRingVerified,
		AssuranceScorePct:       rep.AssuranceScorePct,
		HostAgentVerified:       hostVerified,
		Diagnostic:              rep.Diagnostic,
		WalkSteps:               steps,
		Verdict:                 rep.Verdict,
		GateEulerianSafe:        rep.GateEulerianSafe,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		CertifiedBy:             actor.Email,
		CertifiedAt:             time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.EulerianProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableEulerianProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.EulerianProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateEulerianSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "eulerian", rec.ProofID, "eulerian.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgEulerianProofs lists Hierholzer Eulerian ring-sweep proofs newest-first.
func (s *Service) ListOrgEulerianProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.EulerianProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "eulerian.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.EulerianProofRecord](ctx, s.Core.DB, domain.TableEulerianProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2: SPFA SLF/LLL Queue & Negative-Cycle Certifier (/networking + HostAgent)
// ============================================================================

// RunSPFAInput configures an SPFA SLF/LLL peering latency & negative-cycle certification run.
type RunSPFAInput struct {
	OrgID      string `json:"org_id"`
	ServerID   string `json:"server_id,omitempty"`
	FabricName string `json:"fabric_name"`
	Preset     string `json:"preset"`
}

// RunOrgSPFACertify executes SPFA SLF/LLL peering certification co-verified on HostAgent.
func (s *Service) RunOrgSPFACertify(ctx context.Context, actor *domain.User, in RunSPFAInput) (domain.SPFAProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "spfa.certify")
	if err != nil {
		return domain.SPFAProofRecord{}, err
	}

	spec := spfa.PresetSPFASpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.FabricName))
	var rep *spfa.SPFAReport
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
			var hResp agent.CertifyHostSPFAResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostSPFA", agent.CertifyHostSPFAReq{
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
		localRep, sErr := spfa.CertifySPFA(spec)
		if sErr != nil {
			return domain.SPFAProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, sErr)
		}
		rep = localRep
	}

	routes := make([]domain.SPFARouteRecordItem, len(rep.Routes))
	for i, rt := range rep.Routes {
		routes[i] = domain.SPFARouteRecordItem{
			TargetPOP:         rt.TargetPOP,
			DistanceMS:        rt.DistanceMS,
			HopCount:          rt.HopCount,
			QueueEnqueues:     rt.QueueEnqueues,
			PredecessorPOP:    rt.PredecessorPOP,
			Reachable:         rt.Reachable,
			ClampedLatencyPct: rt.ClampedLatencyPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.SPFAProofRecord{
		ProofID:                rep.ProofID + "_" + genID("sp")[3:9],
		OrgID:                  org.OrgID,
		ServerID:               serverID,
		FabricName:             rep.FabricName,
		Preset:                 rep.Preset,
		SourcePOP:              rep.SourcePOP,
		VerticesCount:          rep.VerticesCount,
		EdgesCount:             rep.EdgesCount,
		ReachablePOPsCount:     rep.ReachablePOPsCount,
		TotalQueuePops:         rep.TotalQueuePops,
		SLFFrontInserts:        rep.SLFFrontInserts,
		LLLBackRotations:       rep.LLLBackRotations,
		SPFAEdgeInspections:    rep.SPFAEdgeInspections,
		BellmanFordInspections: rep.BellmanFordInspections,
		InspectionSavingsPct:   rep.InspectionSavingsPct,
		MaxShortestLatencyMS:   rep.MaxShortestLatencyMS,
		MaxPathLatencyCapMS:    rep.MaxPathLatencyCapMS,
		LatencyUtilizationPct:  rep.LatencyUtilizationPct,
		ClampedLatencyRingPct:  rep.ClampedLatencyRingPct,
		NegativeCycleDetected:  rep.NegativeCycleDetected,
		NegativeCycleNodes:     rep.NegativeCycleNodes,
		NegativeCycleWeightMS:  rep.NegativeCycleWeightMS,
		OptimalityTriangleOK:   rep.OptimalityTriangleOK,
		BellmanFordAgreementOK: rep.BellmanFordAgreementOK,
		AssuranceScorePct:      rep.AssuranceScorePct,
		HostAgentVerified:      hostVerified,
		Diagnostic:             rep.Diagnostic,
		Routes:                 routes,
		Verdict:                rep.Verdict,
		GateSPFASafe:           rep.GateSPFASafe,
		ProofDigestSHA256:      rep.ProofDigestSHA256,
		ProofHeadHex:           headHex,
		ProofTailHex:           tailHex,
		CertifiedBy:            actor.Email,
		CertifiedAt:            time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.SPFAProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSPFAProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.SPFAProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateSPFASafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "spfa", rec.ProofID, "spfa.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgSPFAProofs lists SPFA SLF/LLL peering proofs newest-first.
func (s *Service) ListOrgSPFAProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.SPFAProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "spfa.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.SPFAProofRecord](ctx, s.Core.DB, domain.TableSPFAProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3: Paige-Saunders Golub-Kahan Bidiagonalization LSQR (/observability)
// ============================================================================

// RunLSQRInput configures a Paige-Saunders Golub-Kahan bidiagonalization LSQR scan.
type RunLSQRInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgLSQRScan executes a Paige-Saunders Golub-Kahan bidiagonalization LSQR scan.
func (s *Service) RunOrgLSQRScan(ctx context.Context, actor *domain.User, in RunLSQRInput) (domain.LSQRScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "lsqr.scan")
	if err != nil {
		return domain.LSQRScanRecord{}, err
	}

	spec := lsqr.PresetLSQRSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := lsqr.ScanLSQR(spec)
	if err != nil {
		return domain.LSQRScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	vars := make([]domain.LSQRVariableRecordItem, len(rep.Variables))
	for i, vr := range rep.Variables {
		vars[i] = domain.LSQRVariableRecordItem{
			VarIndex:        vr.VarIndex,
			VarLabel:        vr.VarLabel,
			SolvedValueX:    vr.SolvedValueX,
			ColumnNorm2:     vr.ColumnNorm2,
			NormalGradEntry: vr.NormalGradEntry,
			ConditionTier:   vr.ConditionTier,
			ClampedSharePct: vr.ClampedSharePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.LSQRScanRecord{
		ScanID:                  rep.ScanID + "_" + genID("lq")[3:9],
		OrgID:                   org.OrgID,
		ScannerName:             rep.ScannerName,
		Preset:                  rep.Preset,
		RowsM:                   rep.RowsM,
		ColsN:                   rep.ColsN,
		DampingLambda:           rep.DampingLambda,
		BidiagonalStepsRun:      rep.BidiagonalStepsRun,
		ForwardMatVecsA:         rep.ForwardMatVecsA,
		TransposeMatVecsAT:      rep.TransposeMatVecsAT,
		DataResidualNorm2:       rep.DataResidualNorm2,
		NormalEqRelGradNorm2:    rep.NormalEqRelGradNorm2,
		ResidualTolerance:       rep.ResidualTolerance,
		CondNumberKappaA:        rep.CondNumberKappaA,
		AvoidedNormalKappaATA:   rep.AvoidedNormalKappaATA,
		MaxCondKappaCap:         rep.MaxCondKappaCap,
		CondUtilizationPct:      rep.CondUtilizationPct,
		ClampedCondRingPct:      rep.ClampedCondRingPct,
		SolutionNorm2:           rep.SolutionNorm2,
		BidiagonalOrthoVerified: rep.BidiagonalOrthoVerified,
		NormalEqStationaryOK:    rep.NormalEqStationaryOK,
		HealthScorePct:          rep.HealthScorePct,
		Diagnostic:              rep.Diagnostic,
		Variables:               vars,
		Verdict:                 rep.Verdict,
		GateLSQRSafe:            rep.GateLSQRSafe,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		ScannedBy:               actor.Email,
		ScannedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.LSQRScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableLSQRScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.LSQRScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateLSQRSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "lsqr", rec.ScanID, "lsqr.scan", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgLSQRScans lists Paige-Saunders Golub-Kahan LSQR scans newest-first.
func (s *Service) ListOrgLSQRScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.LSQRScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "lsqr.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.LSQRScanRecord](ctx, s.Core.DB, domain.TableLSQRScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4: Steffensen Derivative-Free Aitken-Delta^2 Tariff Optimizer (/billing)
// ============================================================================

// RunSteffensenInput configures a derivative-free Steffensen Aitken-Delta^2 tariff run.
type RunSteffensenInput struct {
	OrgID      string `json:"org_id"`
	SolverName string `json:"solver_name"`
	Preset     string `json:"preset"`
}

// RunOrgSteffensenSolve executes derivative-free Steffensen Aitken-Delta^2 tariff clearing.
func (s *Service) RunOrgSteffensenSolve(ctx context.Context, actor *domain.User, in RunSteffensenInput) (domain.SteffensenPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "steffensen.solve")
	if err != nil {
		return domain.SteffensenPlanRecord{}, err
	}

	spec := steffensen.PresetSteffensenSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.SolverName))
	rep, err := steffensen.SolveSteffensenTariff(spec)
	if err != nil {
		return domain.SteffensenPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	pools := make([]domain.SteffensenPoolRecordItem, len(rep.PoolResults))
	for i, pl := range rep.PoolResults {
		pools[i] = domain.SteffensenPoolRecordItem{
			PoolName:              pl.PoolName,
			EquilibriumUnits:      pl.EquilibriumUnits,
			OptimalSpendUSD:       pl.OptimalSpendUSD,
			MarginalResidualAbs:   pl.MarginalResidualAbs,
			AitkenStepsAccepted:   pl.AitkenStepsAccepted,
			BracketSafeguardSteps: pl.BracketSafeguardSteps,
			SteffensenFuncEvals:   pl.SteffensenFuncEvals,
			PicardFixedPointEvals: pl.PicardFixedPointEvals,
			ClampedSpendSharePct:  pl.ClampedSpendSharePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.SteffensenPlanRecord{
		PlanID:                    rep.PlanID + "_" + genID("st")[3:9],
		OrgID:                     org.OrgID,
		SolverName:                rep.SolverName,
		Preset:                    rep.Preset,
		PoolsCount:                rep.PoolsCount,
		TotalSteffensenEvals:      rep.TotalSteffensenEvals,
		TotalPicardFixedEvals:     rep.TotalPicardFixedEvals,
		SavedEvalsVsPicard:        rep.SavedEvalsVsPicard,
		TotalAitkenAccepted:       rep.TotalAitkenAccepted,
		TotalSafeguardFallbacks:   rep.TotalSafeguardFallbacks,
		ConvergenceOrderQuadratic: rep.ConvergenceOrderQuadratic,
		TotalEquilibriumSpendUSD:  rep.TotalEquilibriumSpendUSD,
		HourlyBudgetCapUSD:        rep.HourlyBudgetCapUSD,
		MaxMarginalResidualAbs:    rep.MaxMarginalResidualAbs,
		SpendUtilizationPct:       rep.SpendUtilizationPct,
		ClampedSpendRingPct:       rep.ClampedSpendRingPct,
		DerivativeFreeVerified:    rep.DerivativeFreeVerified,
		BracketInvariantOK:        rep.BracketInvariantOK,
		QuadraticGainVerified:     rep.QuadraticGainVerified,
		ResidualConvergedOK:       rep.ResidualConvergedOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		Diagnostic:                rep.Diagnostic,
		PoolResults:               pools,
		Verdict:                   rep.Verdict,
		GateSteffensenSafe:        rep.GateSteffensenSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		SolvedBy:                  actor.Email,
		SolvedAt:                  time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.SteffensenPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSteffensenPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.SteffensenPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateSteffensenSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "steffensen", rec.PlanID, "steffensen.solve", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgSteffensenPlans lists Steffensen Aitken-Delta^2 tariff plans newest-first.
func (s *Service) ListOrgSteffensenPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.SteffensenPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "steffensen.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.SteffensenPlanRecord](ctx, s.Core.DB, domain.TableSteffensenPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
