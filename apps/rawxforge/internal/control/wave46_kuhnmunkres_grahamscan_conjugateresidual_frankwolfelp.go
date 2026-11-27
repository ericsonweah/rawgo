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
	"github.com/ericsonweah/rawgo/primitives/conjugateresidual"
	"github.com/ericsonweah/rawgo/primitives/frankwolfelp"
	"github.com/ericsonweah/rawgo/primitives/grahamscan"
	"github.com/ericsonweah/rawgo/primitives/kuhnmunkres"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: Kuhn-Munkres O(n^3) Primal-Dual Assignment (/servers + HostAgent)
// ============================================================================

// RunKuhnMunkresInput configures a Kuhn-Munkres host-slot bijection certification run.
type RunKuhnMunkresInput struct {
	OrgID          string `json:"org_id"`
	ServerID       string `json:"server_id,omitempty"`
	AssignmentName string `json:"assignment_name"`
	Preset         string `json:"preset"`
}

// RunOrgKuhnMunkresCertify executes Kuhn-Munkres assignment certification co-verified on HostAgent.
func (s *Service) RunOrgKuhnMunkresCertify(ctx context.Context, actor *domain.User, in RunKuhnMunkresInput) (domain.KuhnMunkresProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "kuhnmunkres.certify")
	if err != nil {
		return domain.KuhnMunkresProofRecord{}, err
	}

	spec := kuhnmunkres.PresetKuhnMunkresSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.AssignmentName))
	var rep *kuhnmunkres.KuhnMunkresReport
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
			var hResp agent.CertifyHostKuhnMunkresAssignmentResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostKuhnMunkresAssignment", agent.CertifyHostKuhnMunkresAssignmentReq{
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
		localRep, kErr := kuhnmunkres.CertifyKuhnMunkresAssignment(spec)
		if kErr != nil {
			return domain.KuhnMunkresProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, kErr)
		}
		rep = localRep
	}

	assigns := make([]domain.KuhnMunkresPairRecordItem, len(rep.Assignments))
	for i, a := range rep.Assignments {
		assigns[i] = domain.KuhnMunkresPairRecordItem{
			WorkloadIndex:      a.WorkloadIndex,
			WorkloadLabel:      a.WorkloadLabel,
			AssignedSlotIndex:  a.AssignedSlotIndex,
			AssignedSlotLabel:  a.AssignedSlotLabel,
			EdgeCostMS:         a.EdgeCostMS,
			RowPotentialU:      a.RowPotentialU,
			ColPotentialV:      a.ColPotentialV,
			ComplementarySlack: a.ComplementarySlack,
			UsedForbiddenSlot:  a.UsedForbiddenSlot,
			ClampedSlotCostPct: a.ClampedSlotCostPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.KuhnMunkresProofRecord{
		ProofID:                  rep.ProofID + "_" + genID("km")[3:9],
		OrgID:                    org.OrgID,
		ServerID:                 serverID,
		AssignmentName:           rep.AssignmentName,
		Preset:                   rep.Preset,
		WorkloadsCount:           rep.WorkloadsCount,
		SlotsCount:               rep.SlotsCount,
		MatchedPairsCount:        rep.MatchedPairsCount,
		ForbiddenPairsAssigned:   rep.ForbiddenPairsAssigned,
		AugmentingTreesRun:       rep.AugmentingTreesRun,
		PotentialUpdatesCount:    rep.PotentialUpdatesCount,
		AlternateTightEdgesCount: rep.AlternateTightEdgesCount,
		TotalPrimalCostMS:        rep.TotalPrimalCostMS,
		TotalDualPotentialMS:     rep.TotalDualPotentialMS,
		PrimalDualGapAbs:         rep.PrimalDualGapAbs,
		MinReducedCostEntry:      rep.MinReducedCostEntry,
		MaxComplementarySlackAbs: rep.MaxComplementarySlackAbs,
		CostCeilingCap:           rep.CostCeilingCap,
		CostUtilizationPct:       rep.CostUtilizationPct,
		ClampedCostRingPct:       rep.ClampedCostRingPct,
		BijectionVerified:        rep.BijectionVerified,
		DualFeasibilityVerified:  rep.DualFeasibilityVerified,
		ComplementarySlacknessOK: rep.ComplementarySlacknessOK,
		StrongDualityVerified:    rep.StrongDualityVerified,
		AssuranceScorePct:        rep.AssuranceScorePct,
		HostAgentVerified:        hostVerified,
		Diagnostic:               rep.Diagnostic,
		Assignments:              assigns,
		Verdict:                  rep.Verdict,
		GateKuhnMunkresSafe:      rep.GateKuhnMunkresSafe,
		ProofDigestSHA256:        rep.ProofDigestSHA256,
		ProofHeadHex:             headHex,
		ProofTailHex:             tailHex,
		CertifiedBy:              actor.Email,
		CertifiedAt:              time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.KuhnMunkresProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableKuhnMunkresProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.KuhnMunkresProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateKuhnMunkresSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "kuhnmunkres", rec.ProofID, "kuhnmunkres.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgKuhnMunkresProofs lists Kuhn-Munkres bijection proofs newest-first.
func (s *Service) ListOrgKuhnMunkresProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.KuhnMunkresProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "kuhnmunkres.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.KuhnMunkresProofRecord](ctx, s.Core.DB, domain.TableKuhnMunkresProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2: Graham Scan Convex Hull & Pareto Frontier (/networking + HostAgent)
// ============================================================================

// RunGrahamScanInput configures a Graham Scan convex hull & Pareto frontier certification run.
type RunGrahamScanInput struct {
	OrgID        string `json:"org_id"`
	ServerID     string `json:"server_id,omitempty"`
	EnvelopeName string `json:"envelope_name"`
	Preset       string `json:"preset"`
}

// RunOrgGrahamScanCertify executes Graham Scan hull & Pareto certification co-verified on HostAgent.
func (s *Service) RunOrgGrahamScanCertify(ctx context.Context, actor *domain.User, in RunGrahamScanInput) (domain.GrahamScanProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "grahamscan.certify")
	if err != nil {
		return domain.GrahamScanProofRecord{}, err
	}

	spec := grahamscan.PresetGrahamScanSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.EnvelopeName))
	var rep *grahamscan.GrahamScanReport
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
			var hResp agent.CertifyHostGrahamScanHullResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostGrahamScanHull", agent.CertifyHostGrahamScanHullReq{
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
		localRep, gErr := grahamscan.CertifyGrahamScanHull(spec)
		if gErr != nil {
			return domain.GrahamScanProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, gErr)
		}
		rep = localRep
	}

	verts := make([]domain.GrahamHullVertexRecordItem, len(rep.HullAndFrontierItems))
	for i, hv := range rep.HullAndFrontierItems {
		verts[i] = domain.GrahamHullVertexRecordItem{
			LinkName:           hv.LinkName,
			LatencyMS:          hv.LatencyMS,
			LossBps:            hv.LossBps,
			PolarAngleDeg:      hv.PolarAngleDeg,
			IsExtremeHullPoint: hv.IsExtremeHullPoint,
			IsParetoOptimal:    hv.IsParetoOptimal,
			MeetsSLAEnvelope:   hv.MeetsSLAEnvelope,
			ClampedSLAUtilPct:  hv.ClampedSLAUtilPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.GrahamScanProofRecord{
		ProofID:                    rep.ProofID + "_" + genID("gs")[3:9],
		OrgID:                      org.OrgID,
		ServerID:                   serverID,
		EnvelopeName:               rep.EnvelopeName,
		Preset:                     rep.Preset,
		InputLinksCount:            rep.InputLinksCount,
		HullVerticesCount:          rep.HullVerticesCount,
		InteriorLinksCount:         rep.InteriorLinksCount,
		CollinearPrunedCount:       rep.CollinearPrunedCount,
		RightTurnPopsCount:         rep.RightTurnPopsCount,
		ParetoFrontierCount:        rep.ParetoFrontierCount,
		SLACompliantParetoCount:    rep.SLACompliantParetoCount,
		AnchorPivotLink:            rep.AnchorPivotLink,
		BestParetoLink:             rep.BestParetoLink,
		BestParetoLatencyMS:        rep.BestParetoLatencyMS,
		BestParetoLossBps:          rep.BestParetoLossBps,
		ShoelaceHullArea:           rep.ShoelaceHullArea,
		HullPerimeter:              rep.HullPerimeter,
		MinTurnCrossProduct:        rep.MinTurnCrossProduct,
		LatencySLACapMS:            rep.LatencySLACapMS,
		LossSLACapBps:              rep.LossSLACapBps,
		BestFrontierUtilizationPct: rep.BestFrontierUtilizationPct,
		ClampedEnvelopeRingPct:     rep.ClampedEnvelopeRingPct,
		StrictCCWHullVerified:      rep.StrictCCWHullVerified,
		AllPointsContainedVerified: rep.AllPointsContainedVerified,
		ParetoSLAFeasibleVerified:  rep.ParetoSLAFeasibleVerified,
		AssuranceScorePct:          rep.AssuranceScorePct,
		HostAgentVerified:          hostVerified,
		Diagnostic:                 rep.Diagnostic,
		HullAndFrontierItems:       verts,
		Verdict:                    rep.Verdict,
		GateGrahamHullSafe:         rep.GateGrahamHullSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		CertifiedBy:                actor.Email,
		CertifiedAt:                time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.GrahamScanProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableGrahamScanProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.GrahamScanProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateGrahamHullSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "grahamscan", rec.ProofID, "grahamscan.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgGrahamScanProofs lists Graham Scan hull & Pareto proofs newest-first.
func (s *Service) ListOrgGrahamScanProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.GrahamScanProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "grahamscan.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.GrahamScanProofRecord](ctx, s.Core.DB, domain.TableGrahamScanProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3: Stiefel-Hestenes Conjugate Residual (CR) (/observability)
// ============================================================================

// RunConjugateResidualInput configures a Stiefel-Hestenes Conjugate Residual scan.
type RunConjugateResidualInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgConjugateResidualScan executes a Stiefel-Hestenes Conjugate Residual indefinite scan.
func (s *Service) RunOrgConjugateResidualScan(ctx context.Context, actor *domain.User, in RunConjugateResidualInput) (domain.ConjugateResidualScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "conjugateresidual.scan")
	if err != nil {
		return domain.ConjugateResidualScanRecord{}, err
	}

	spec := conjugateresidual.PresetConjugateResidualSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := conjugateresidual.ScanConjugateResidual(spec)
	if err != nil {
		return domain.ConjugateResidualScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	vars := make([]domain.CRStateVariableRecordItem, len(rep.Variables))
	for i, vr := range rep.Variables {
		vars[i] = domain.CRStateVariableRecordItem{
			StateIndex:       vr.StateIndex,
			StateLabel:       vr.StateLabel,
			SolvedValue:      vr.SolvedValue,
			ComponentResAbs:  vr.ComponentResAbs,
			EigenSpectrumVal: vr.EigenSpectrumVal,
			SpectrumPolarity: vr.SpectrumPolarity,
			ClampedMagPct:    vr.ClampedMagPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.ConjugateResidualScanRecord{
		ScanID:                     rep.ScanID + "_" + genID("cr")[3:9],
		OrgID:                      org.OrgID,
		ScannerName:                rep.ScannerName,
		Preset:                     rep.Preset,
		DimensionN:                 rep.DimensionN,
		CRIterationsRun:            rep.CRIterationsRun,
		PositiveEigenCount:         rep.PositiveEigenCount,
		NegativeEigenCount:         rep.NegativeEigenCount,
		ZeroEigenCount:             rep.ZeroEigenCount,
		RhoSignFlipsCount:          rep.RhoSignFlipsCount,
		InitialResidualNorm2:       rep.InitialResidualNorm2,
		FinalResidualNorm2:         rep.FinalResidualNorm2,
		RelativeResidualNorm2:      rep.RelativeResidualNorm2,
		ResidualTolerance:          rep.ResidualTolerance,
		SpectralCondition2:         rep.SpectralCondition2,
		NormalEqConditionSaved2:    rep.NormalEqConditionSaved2,
		MaxConditionCap:            rep.MaxConditionCap,
		AOrthogonalityLossMax:      rep.AOrthogonalityLossMax,
		ConditionUtilizationPct:    rep.ConditionUtilizationPct,
		ClampedConditionRingPct:    rep.ClampedConditionRingPct,
		SymmetryVerified:           rep.SymmetryVerified,
		IndefiniteOperatorVerified: rep.IndefiniteOperatorVerified,
		MonotonicResidualVerified:  rep.MonotonicResidualVerified,
		AOrthogonalityVerified:     rep.AOrthogonalityVerified,
		ResidualConvergedVerified:  rep.ResidualConvergedVerified,
		HealthScorePct:             rep.HealthScorePct,
		Diagnostic:                 rep.Diagnostic,
		Variables:                  vars,
		Verdict:                    rep.Verdict,
		GateCRSafe:                 rep.GateCRSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		ScannedBy:                  actor.Email,
		ScannedAt:                  time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.ConjugateResidualScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableConjugateResidualScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.ConjugateResidualScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateCRSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "conjugateresidual", rec.ScanID, "conjugateresidual.scan", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgConjugateResidualScans lists Conjugate Residual scans newest-first.
func (s *Service) ListOrgConjugateResidualScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.ConjugateResidualScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "conjugateresidual.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ConjugateResidualScanRecord](ctx, s.Core.DB, domain.TableConjugateResidualScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4: Frank-Wolfe Conditional Gradient Portfolio (/billing)
// ============================================================================

// RunFrankWolfeLPInput configures a Frank-Wolfe projection-free polytope portfolio solve.
type RunFrankWolfeLPInput struct {
	OrgID      string `json:"org_id"`
	SolverName string `json:"solver_name"`
	Preset     string `json:"preset"`
}

// RunOrgFrankWolfeLPSolve executes Away-Step Frank-Wolfe portfolio optimization.
func (s *Service) RunOrgFrankWolfeLPSolve(ctx context.Context, actor *domain.User, in RunFrankWolfeLPInput) (domain.FrankWolfeLPPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "frankwolfelp.solve")
	if err != nil {
		return domain.FrankWolfeLPPlanRecord{}, err
	}

	spec := frankwolfelp.PresetFrankWolfeLPSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.SolverName))
	rep, err := frankwolfelp.SolveFrankWolfePortfolio(spec)
	if err != nil {
		return domain.FrankWolfeLPPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	chs := make([]domain.FrankWolfeChannelRecordItem, len(rep.ChannelResults))
	for i, ch := range rep.ChannelResults {
		chs[i] = domain.FrankWolfeChannelRecordItem{
			ChannelName:        ch.ChannelName,
			OptimalUnits:       ch.OptimalUnits,
			LastLMOVertexUnits: ch.LastLMOVertexUnits,
			MarginalGradUSD:    ch.MarginalGradUSD,
			ChannelSpendUSD:    ch.ChannelSpendUSD,
			FacetStatus:        ch.FacetStatus,
			ClampedSpendBarPct: ch.ClampedSpendBarPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.FrankWolfeLPPlanRecord{
		PlanID:                     rep.PlanID + "_" + genID("fw")[3:9],
		OrgID:                      org.OrgID,
		SolverName:                 rep.SolverName,
		Preset:                     rep.Preset,
		ChannelsCount:              rep.ChannelsCount,
		IterationsRun:              rep.IterationsRun,
		LMOCallsCount:              rep.LMOCallsCount,
		ForwardFWStepsCount:        rep.ForwardFWStepsCount,
		AwayStepsCount:             rep.AwayStepsCount,
		DropStepsCount:             rep.DropStepsCount,
		ActiveAtomsCount:           rep.ActiveAtomsCount,
		ActiveBoundFacetsCount:     rep.ActiveBoundFacetsCount,
		OptimalPrimalSpendUSD:      rep.OptimalPrimalSpendUSD,
		BestCertifiedLowerBoundUSD: rep.BestCertifiedLowerBoundUSD,
		FrankWolfeDualityGapUSD:    rep.FrankWolfeDualityGapUSD,
		HourlyBudgetCapUSD:         rep.HourlyBudgetCapUSD,
		SpendUtilizationPct:        rep.SpendUtilizationPct,
		ClampedSpendRingPct:        rep.ClampedSpendRingPct,
		PolytopeFeasibleVerified:   rep.PolytopeFeasibleVerified,
		ProjectionFreeInDomainOK:   rep.ProjectionFreeInDomainOK,
		DualityGapConvergedOK:      rep.DualityGapConvergedOK,
		AssuranceScorePct:          rep.AssuranceScorePct,
		Diagnostic:                 rep.Diagnostic,
		ChannelResults:             chs,
		Verdict:                    rep.Verdict,
		GateFrankWolfeSafe:         rep.GateFrankWolfeSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		SolvedBy:                   actor.Email,
		SolvedAt:                   time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.FrankWolfeLPPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableFrankWolfeLPPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.FrankWolfeLPPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateFrankWolfeSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "frankwolfelp", rec.PlanID, "frankwolfelp.solve", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgFrankWolfeLPPlans lists Frank-Wolfe conditional gradient portfolio plans newest-first.
func (s *Service) ListOrgFrankWolfeLPPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.FrankWolfeLPPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "frankwolfelp.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.FrankWolfeLPPlanRecord](ctx, s.Core.DB, domain.TableFrankWolfeLPPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
