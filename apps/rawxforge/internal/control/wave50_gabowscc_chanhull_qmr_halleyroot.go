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
	"github.com/ericsonweah/rawgo/primitives/chanhull"
	"github.com/ericsonweah/rawgo/primitives/gabowscc"
	"github.com/ericsonweah/rawgo/primitives/halleyroot"
	"github.com/ericsonweah/rawgo/primitives/qmr"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: Gabow Path-Based Two-Stack O(V + E) SCC (/servers + HostAgent)
// ============================================================================

// RunGabowSCCInput configures a Gabow path-based two-stack SCC certification run.
type RunGabowSCCInput struct {
	OrgID     string `json:"org_id"`
	ServerID  string `json:"server_id,omitempty"`
	GraphName string `json:"graph_name"`
	Preset    string `json:"preset"`
}

// RunOrgGabowSCCCertify executes Gabow two-stack SCC certification co-verified on HostAgent.
func (s *Service) RunOrgGabowSCCCertify(ctx context.Context, actor *domain.User, in RunGabowSCCInput) (domain.GabowSCCProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "gabowscc.certify")
	if err != nil {
		return domain.GabowSCCProofRecord{}, err
	}

	spec := gabowscc.PresetGabowSCCSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.GraphName))
	var rep *gabowscc.GabowSCCReport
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
			var hResp agent.CertifyHostGabowSCCResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostGabowSCC", agent.CertifyHostGabowSCCReq{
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
		localRep, gErr := gabowscc.CertifyGabowSCC(spec)
		if gErr != nil {
			return domain.GabowSCCProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, gErr)
		}
		rep = localRep
	}

	units := make([]domain.GabowUnitRecordItem, len(rep.UnitItems))
	for i, u := range rep.UnitItems {
		units[i] = domain.GabowUnitRecordItem{
			UnitName:          u.UnitName,
			PreorderIndex:     u.PreorderIndex,
			TopologicalSCCID:  u.TopologicalSCCID,
			SCCSize:           u.SCCSize,
			CondensationStage: u.CondensationStage,
			StackRole:         u.StackRole,
			ClampedStagePct:   u.ClampedStagePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.GabowSCCProofRecord{
		ProofID:                    rep.ProofID + "_" + genID("gw")[3:9],
		OrgID:                      org.OrgID,
		ServerID:                   serverID,
		GraphName:                  rep.GraphName,
		Preset:                     rep.Preset,
		UnitsCount:                 rep.UnitsCount,
		ArcsCount:                  rep.ArcsCount,
		SCCsCount:                  rep.SCCsCount,
		MaxSCCSize:                 rep.MaxSCCSize,
		MaxAllowedSCCSize:          rep.MaxAllowedSCCSize,
		BoundaryStackContractions:  rep.BoundaryStackContractions,
		PeakBoundaryStackDepth:     rep.PeakBoundaryStackDepth,
		CondensationCriticalStages: rep.CondensationCriticalStages,
		MaxStageCap:                rep.MaxStageCap,
		LivelockWitnessUnits:       rep.LivelockWitnessUnits,
		StageUtilizationPct:        rep.StageUtilizationPct,
		ClampedStageRingPct:        rep.ClampedStageRingPct,
		ZeroLowlinkZeroTransposeOK: rep.ZeroLowlinkZeroTransposeOK,
		MutualReachabilityVerified: rep.MutualReachabilityVerified,
		CondensationTopoVerified:   rep.CondensationTopoVerified,
		AssuranceScorePct:          rep.AssuranceScorePct,
		HostAgentVerified:          hostVerified,
		Diagnostic:                 rep.Diagnostic,
		UnitItems:                  units,
		Verdict:                    rep.Verdict,
		GateGabowSCCSafe:           rep.GateGabowSCCSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		CertifiedBy:                actor.Email,
		CertifiedAt:                time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.GabowSCCProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableGabowSCCProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.GabowSCCProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateGabowSCCSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "gabowscc", rec.ProofID, "gabowscc.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgGabowSCCProofs lists Gabow two-stack SCC proofs newest-first.
func (s *Service) ListOrgGabowSCCProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.GabowSCCProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "gabowscc.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.GabowSCCProofRecord](ctx, s.Core.DB, domain.TableGabowSCCProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2: Timothy Chan's Optimal O(n log h) Shattered Hull (/networking + HostAgent)
// ============================================================================

// RunChanHullInput configures a Timothy Chan O(n log h) shattered-subhull certification run.
type RunChanHullInput struct {
	OrgID     string `json:"org_id"`
	ServerID  string `json:"server_id,omitempty"`
	CloudName string `json:"cloud_name"`
	Preset    string `json:"preset"`
}

// RunOrgChanHullCertify executes Timothy Chan's O(n log h) shattered-subhull certification co-verified on HostAgent.
func (s *Service) RunOrgChanHullCertify(ctx context.Context, actor *domain.User, in RunChanHullInput) (domain.ChanHullProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "chanhull.certify")
	if err != nil {
		return domain.ChanHullProofRecord{}, err
	}

	spec := chanhull.PresetChanHullSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.CloudName))
	var rep *chanhull.ChanHullReport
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
			var hResp agent.CertifyHostChanHullResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostChanHull", agent.CertifyHostChanHullReq{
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
		localRep, cErr := chanhull.CertifyChanHull(spec)
		if cErr != nil {
			return domain.ChanHullProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	verts := make([]domain.ChanExtremeVertexRecordItem, len(rep.ExtremeVertices))
	for i, v := range rep.ExtremeVertices {
		verts[i] = domain.ChanExtremeVertexRecordItem{
			WrapStepIndex:    v.WrapStepIndex,
			SampleLabel:      v.SampleLabel,
			SourceSubhullID:  v.SourceSubhullID,
			LatencyMS:        v.LatencyMS,
			JitterMS:         v.JitterMS,
			OutgoingEdgeLen:  v.OutgoingEdgeLen,
			ClampedExcursPct: v.ClampedExcursPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.ChanHullProofRecord{
		ProofID:                  rep.ProofID + "_" + genID("ch")[3:9],
		OrgID:                    org.OrgID,
		ServerID:                 serverID,
		CloudName:                rep.CloudName,
		Preset:                   rep.Preset,
		TotalSamplesN:            rep.TotalSamplesN,
		HullVerticesH:            rep.HullVerticesH,
		SquaringTrialsRun:        rep.SquaringTrialsRun,
		IncompleteSubhullTrials:  rep.IncompleteSubhullTrials,
		ConvergedGuessM:          rep.ConvergedGuessM,
		FinalMiniHullsCount:      rep.FinalMiniHullsCount,
		TangentQueriesCount:      rep.TangentQueriesCount,
		MaxHullLatencyMS:         rep.MaxHullLatencyMS,
		MaxHullJitterMS:          rep.MaxHullJitterMS,
		MaxLatencyCapMS:          rep.MaxLatencyCapMS,
		MaxJitterCapMS:           rep.MaxJitterCapMS,
		ShoelaceHullArea:         rep.ShoelaceHullArea,
		HullPerimeter:            rep.HullPerimeter,
		EnvelopeUtilizationPct:   rep.EnvelopeUtilizationPct,
		ClampedEnvelopeRingPct:   rep.ClampedEnvelopeRingPct,
		SupportHalfspaceVerified: rep.SupportHalfspaceVerified,
		StrictCCWHullVerified:    rep.StrictCCWHullVerified,
		SubhullClosureVerified:   rep.SubhullClosureVerified,
		AssuranceScorePct:        rep.AssuranceScorePct,
		HostAgentVerified:        hostVerified,
		Diagnostic:               rep.Diagnostic,
		ExtremeVertices:          verts,
		Verdict:                  rep.Verdict,
		GateChanHullSafe:         rep.GateChanHullSafe,
		ProofDigestSHA256:        rep.ProofDigestSHA256,
		ProofHeadHex:             headHex,
		ProofTailHex:             tailHex,
		CertifiedBy:              actor.Email,
		CertifiedAt:              time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.ChanHullProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableChanHullProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.ChanHullProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateChanHullSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "chanhull", rec.ProofID, "chanhull.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgChanHullProofs lists Timothy Chan O(n log h) shattered-subhull proofs newest-first.
func (s *Service) ListOrgChanHullProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.ChanHullProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "chanhull.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ChanHullProofRecord](ctx, s.Core.DB, domain.TableChanHullProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3: Freund-Nachtigal Two-Sided Bi-Lanczos QMR (/observability)
// ============================================================================

// RunQMRInput configures a Freund-Nachtigal two-sided Bi-Lanczos QMR scan.
type RunQMRInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgQMRScan executes a Freund-Nachtigal two-sided Bi-Lanczos QMR scan.
func (s *Service) RunOrgQMRScan(ctx context.Context, actor *domain.User, in RunQMRInput) (domain.QMRScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "qmr.scan")
	if err != nil {
		return domain.QMRScanRecord{}, err
	}

	spec := qmr.PresetQMRSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := qmr.ScanQMR(spec)
	if err != nil {
		return domain.QMRScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	vars := make([]domain.QMRVariableRecordItem, len(rep.Variables))
	for i, vr := range rep.Variables {
		vars[i] = domain.QMRVariableRecordItem{
			VarIndex:        vr.VarIndex,
			VarLabel:        vr.VarLabel,
			SolvedState:     vr.SolvedState,
			ComponentResAbs: vr.ComponentResAbs,
			RowSkewNorm2:    vr.RowSkewNorm2,
			BiLanczosRegime: vr.BiLanczosRegime,
			ClampedStatePct: vr.ClampedStatePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.QMRScanRecord{
		ScanID:                    rep.ScanID + "_" + genID("qm")[3:9],
		OrgID:                     org.OrgID,
		ScannerName:               rep.ScannerName,
		Preset:                    rep.Preset,
		DimensionN:                rep.DimensionN,
		BiLanczosStepsRun:         rep.BiLanczosStepsRun,
		ForwardMatVecsA:           rep.ForwardMatVecsA,
		AdjointMatVecsAT:          rep.AdjointMatVecsAT,
		MinBiOrthogonalDeltaAbs:   rep.MinBiOrthogonalDeltaAbs,
		InitialQuasiResNorm2:      rep.InitialQuasiResNorm2,
		FinalQuasiResNorm2:        rep.FinalQuasiResNorm2,
		QMRUpperBoundNorm2:        rep.QMRUpperBoundNorm2,
		TrueFinalResidualNorm2:    rep.TrueFinalResidualNorm2,
		RelativeResidualNorm2:     rep.RelativeResidualNorm2,
		ResidualTolerance:         rep.ResidualTolerance,
		SkewAsymmetryRatioPct:     rep.SkewAsymmetryRatioPct,
		MaxSkewCapPct:             rep.MaxSkewCapPct,
		ClampedSkewRingPct:        rep.ClampedSkewRingPct,
		BiOrthogonalityVerified:   rep.BiOrthogonalityVerified,
		MonotoneQuasiResVerified:  rep.MonotoneQuasiResVerified,
		QMRBoundHoldsVerified:     rep.QMRBoundHoldsVerified,
		ResidualConvergedVerified: rep.ResidualConvergedVerified,
		HealthScorePct:            rep.HealthScorePct,
		Diagnostic:                rep.Diagnostic,
		Variables:                 vars,
		Verdict:                   rep.Verdict,
		GateQMRSafe:               rep.GateQMRSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		ScannedBy:                 actor.Email,
		ScannedAt:                 time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.QMRScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableQMRScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.QMRScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateQMRSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "qmr", rec.ScanID, "qmr.scan", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgQMRScans lists Freund-Nachtigal QMR scans newest-first.
func (s *Service) ListOrgQMRScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.QMRScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "qmr.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.QMRScanRecord](ctx, s.Core.DB, domain.TableQMRScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4: Halley's Cubic-Order (p = 3) Rational Tariff Optimizer (/billing)
// ============================================================================

// RunHalleyRootInput configures a Halley cubic-order tariff optimization run.
type RunHalleyRootInput struct {
	OrgID      string `json:"org_id"`
	SolverName string `json:"solver_name"`
	Preset     string `json:"preset"`
}

// RunOrgHalleyRootSolve executes Halley's cubic-order rational tariff clearing.
func (s *Service) RunOrgHalleyRootSolve(ctx context.Context, actor *domain.User, in RunHalleyRootInput) (domain.HalleyRootPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "halleyroot.solve")
	if err != nil {
		return domain.HalleyRootPlanRecord{}, err
	}

	spec := halleyroot.PresetHalleyRootSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.SolverName))
	rep, err := halleyroot.SolveHalleyRootTariff(spec)
	if err != nil {
		return domain.HalleyRootPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	chs := make([]domain.HalleyChannelRecordItem, len(rep.ChannelResults))
	for i, ch := range rep.ChannelResults {
		chs[i] = domain.HalleyChannelRecordItem{
			ChannelName:          ch.ChannelName,
			EquilibriumUnits:     ch.EquilibriumUnits,
			OptimalSpendUSD:      ch.OptimalSpendUSD,
			MarginalResidualAbs:  ch.MarginalResidualAbs,
			SecondDerivHessian:   ch.SecondDerivHessian,
			HalleyStepsRun:       ch.HalleyStepsRun,
			NewtonRefStepsRun:    ch.NewtonRefStepsRun,
			ClampedSpendSharePct: ch.ClampedSpendSharePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.HalleyRootPlanRecord{
		PlanID:                   rep.PlanID + "_" + genID("hl")[3:9],
		OrgID:                    org.OrgID,
		SolverName:               rep.SolverName,
		Preset:                   rep.Preset,
		ChannelsCount:            rep.ChannelsCount,
		TotalHalleySteps:         rep.TotalHalleySteps,
		TotalNewtonRefSteps:      rep.TotalNewtonRefSteps,
		SavedStepsVsNewton:       rep.SavedStepsVsNewton,
		CubicOrderP:              rep.CubicOrderP,
		TotalEquilibriumSpendUSD: rep.TotalEquilibriumSpendUSD,
		HourlyBudgetCapUSD:       rep.HourlyBudgetCapUSD,
		MaxMarginalResidualAbs:   rep.MaxMarginalResidualAbs,
		MinHessianCurvature:      rep.MinHessianCurvature,
		SpendUtilizationPct:      rep.SpendUtilizationPct,
		ClampedSpendRingPct:      rep.ClampedSpendRingPct,
		StrictConvexityVerified:  rep.StrictConvexityVerified,
		CubicAdvantageVerified:   rep.CubicAdvantageVerified,
		ResidualConvergedOK:      rep.ResidualConvergedOK,
		AssuranceScorePct:        rep.AssuranceScorePct,
		Diagnostic:               rep.Diagnostic,
		ChannelResults:           chs,
		Verdict:                  rep.Verdict,
		GateHalleySafe:           rep.GateHalleySafe,
		ProofDigestSHA256:        rep.ProofDigestSHA256,
		ProofHeadHex:             headHex,
		ProofTailHex:             tailHex,
		SolvedBy:                 actor.Email,
		SolvedAt:                 time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.HalleyRootPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableHalleyRootPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.HalleyRootPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateHalleySafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "halleyroot", rec.PlanID, "halleyroot.solve", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgHalleyRootPlans lists Halley cubic-order tariff plans newest-first.
func (s *Service) ListOrgHalleyRootPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.HalleyRootPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "halleyroot.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.HalleyRootPlanRecord](ctx, s.Core.DB, domain.TableHalleyRootPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
