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
	"github.com/ericsonweah/rawgo/primitives/cgs"
	"github.com/ericsonweah/rawgo/primitives/edmondsbranching"
	"github.com/ericsonweah/rawgo/primitives/monotonechain"
	"github.com/ericsonweah/rawgo/primitives/mullerroot"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: Chu-Liu / Edmonds Directed Spanning Arborescence (/servers + HostAgent)
// ============================================================================

// RunEdmondsBranchingInput configures a Chu-Liu / Edmonds arborescence certification run.
type RunEdmondsBranchingInput struct {
	OrgID    string `json:"org_id"`
	ServerID string `json:"server_id,omitempty"`
	MeshName string `json:"mesh_name"`
	Preset   string `json:"preset"`
}

// RunOrgEdmondsBranchingCertify executes Chu-Liu / Edmonds cycle-contraction certification co-verified on HostAgent.
func (s *Service) RunOrgEdmondsBranchingCertify(ctx context.Context, actor *domain.User, in RunEdmondsBranchingInput) (domain.EdmondsBranchingProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "edmondsbranching.certify")
	if err != nil {
		return domain.EdmondsBranchingProofRecord{}, err
	}

	spec := edmondsbranching.PresetEdmondsBranchingSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.MeshName))
	var rep *edmondsbranching.EdmondsBranchingReport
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
			var hResp agent.CertifyHostEdmondsBranchingResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostEdmondsBranching", agent.CertifyHostEdmondsBranchingReq{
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
		localRep, eErr := edmondsbranching.CertifyEdmondsBranching(spec)
		if eErr != nil {
			return domain.EdmondsBranchingProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, eErr)
		}
		rep = localRep
	}

	hosts := make([]domain.ArborescenceHostRecordItem, len(rep.HostItems))
	for i, h := range rep.HostItems {
		hosts[i] = domain.ArborescenceHostRecordItem{
			HostName:         h.HostName,
			ParentHost:       h.ParentHost,
			IncomingArcLabel: h.IncomingArcLabel,
			IncomingCostMS:   h.IncomingCostMS,
			HopDepthFromRoot: h.HopDepthFromRoot,
			BranchRole:       h.BranchRole,
			ClampedCostPct:   h.ClampedCostPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.EdmondsBranchingProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("eb")[3:9],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		MeshName:                  rep.MeshName,
		Preset:                    rep.Preset,
		RootHost:                  rep.RootHost,
		HostsCount:                rep.HostsCount,
		CandidateArcsCount:        rep.CandidateArcsCount,
		SelectedArcsCount:         rep.SelectedArcsCount,
		CycleContractionsCount:    rep.CycleContractionsCount,
		MaxBroadcastHopDepth:      rep.MaxBroadcastHopDepth,
		TotalArborescenceCostMS:   rep.TotalArborescenceCostMS,
		GreedyNaiveLowerBoundMS:   rep.GreedyNaiveLowerBoundMS,
		CyclePenaltyDeltaMS:       rep.CyclePenaltyDeltaMS,
		MaxTotalCostCapMS:         rep.MaxTotalCostCapMS,
		CostUtilizationPct:        rep.CostUtilizationPct,
		ClampedCostRingPct:        rep.ClampedCostRingPct,
		SelectedArcLabels:         rep.SelectedArcLabels,
		RootReachableAllVerified:  rep.RootReachableAllVerified,
		ValidArborescenceVerified: rep.ValidArborescenceVerified,
		ExactOptimalityVerified:   rep.ExactOptimalityVerified,
		AssuranceScorePct:         rep.AssuranceScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		HostItems:                 hosts,
		Verdict:                   rep.Verdict,
		GateEdmondsBranchingSafe:  rep.GateEdmondsBranchingSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		CertifiedBy:               actor.Email,
		CertifiedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.EdmondsBranchingProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableEdmondsBranchingProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.EdmondsBranchingProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateEdmondsBranchingSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "edmondsbranching", rec.ProofID, "edmondsbranching.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgEdmondsBranchingProofs lists Chu-Liu / Edmonds arborescence proofs newest-first.
func (s *Service) ListOrgEdmondsBranchingProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.EdmondsBranchingProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "edmondsbranching.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.EdmondsBranchingProofRecord](ctx, s.Core.DB, domain.TableEdmondsBranchingProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2: Andrew's O(n log n) Monotone Chain Peering Envelope (/networking + HostAgent)
// ============================================================================

// RunMonotoneChainInput configures an Andrew Monotone Chain envelope certification run.
type RunMonotoneChainInput struct {
	OrgID     string `json:"org_id"`
	ServerID  string `json:"server_id,omitempty"`
	CloudName string `json:"cloud_name"`
	Preset    string `json:"preset"`
}

// RunOrgMonotoneChainCertify executes Andrew's O(n log n) Monotone Chain certification co-verified on HostAgent.
func (s *Service) RunOrgMonotoneChainCertify(ctx context.Context, actor *domain.User, in RunMonotoneChainInput) (domain.MonotoneChainProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "monotonechain.certify")
	if err != nil {
		return domain.MonotoneChainProofRecord{}, err
	}

	spec := monotonechain.PresetMonotoneChainSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.CloudName))
	var rep *monotonechain.MonotoneChainReport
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
			var hResp agent.CertifyHostMonotoneChainEnvelopeResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostMonotoneChainEnvelope", agent.CertifyHostMonotoneChainEnvelopeReq{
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
		localRep, mErr := monotonechain.CertifyMonotoneChainEnvelope(spec)
		if mErr != nil {
			return domain.MonotoneChainProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, mErr)
		}
		rep = localRep
	}

	verts := make([]domain.MonotoneChainVertexRecordItem, len(rep.HullVertices))
	for i, v := range rep.HullVertices {
		verts[i] = domain.MonotoneChainVertexRecordItem{
			HullOrderIndex:   v.HullOrderIndex,
			SampleLabel:      v.SampleLabel,
			ChainMembership:  v.ChainMembership,
			LatencyMS:        v.LatencyMS,
			JitterMS:         v.JitterMS,
			EdgeSpanLen:      v.EdgeSpanLen,
			ClampedStressPct: v.ClampedStressPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.MonotoneChainProofRecord{
		ProofID:                  rep.ProofID + "_" + genID("mc")[3:9],
		OrgID:                    org.OrgID,
		ServerID:                 serverID,
		CloudName:                rep.CloudName,
		Preset:                   rep.Preset,
		InputSamplesCount:        rep.InputSamplesCount,
		UniqueSortedCount:        rep.UniqueSortedCount,
		LowerChainVertices:       rep.LowerChainVertices,
		UpperChainVertices:       rep.UpperChainVertices,
		TotalHullVertices:        rep.TotalHullVertices,
		ConcaveTurnsPopped:       rep.ConcaveTurnsPopped,
		MaxHullLatencyMS:         rep.MaxHullLatencyMS,
		MaxHullJitterMS:          rep.MaxHullJitterMS,
		MaxLatencyCapMS:          rep.MaxLatencyCapMS,
		MaxJitterCapMS:           rep.MaxJitterCapMS,
		EnvelopeShoelaceArea:     rep.EnvelopeShoelaceArea,
		EnvelopePerimeter:        rep.EnvelopePerimeter,
		EnvelopeUtilizationPct:   rep.EnvelopeUtilizationPct,
		ClampedEnvelopeRingPct:   rep.ClampedEnvelopeRingPct,
		LexicographicOrderOK:     rep.LexicographicOrderOK,
		MinkowskiSupportVerified: rep.MinkowskiSupportVerified,
		StrictCCWChainsVerified:  rep.StrictCCWChainsVerified,
		AssuranceScorePct:        rep.AssuranceScorePct,
		HostAgentVerified:        hostVerified,
		Diagnostic:               rep.Diagnostic,
		HullVertices:             verts,
		Verdict:                  rep.Verdict,
		GateMonotoneChainSafe:    rep.GateMonotoneChainSafe,
		ProofDigestSHA256:        rep.ProofDigestSHA256,
		ProofHeadHex:             headHex,
		ProofTailHex:             tailHex,
		CertifiedBy:              actor.Email,
		CertifiedAt:              time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.MonotoneChainProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableMonotoneChainProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.MonotoneChainProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateMonotoneChainSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "monotonechain", rec.ProofID, "monotonechain.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgMonotoneChainProofs lists Andrew Monotone Chain proofs newest-first.
func (s *Service) ListOrgMonotoneChainProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.MonotoneChainProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "monotonechain.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.MonotoneChainProofRecord](ctx, s.Core.DB, domain.TableMonotoneChainProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3: Sonneveld Conjugate Gradient Squared CGS (/observability)
// ============================================================================

// RunCGSInput configures a Sonneveld CGS polynomial-squaring scan.
type RunCGSInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgCGSScan executes a Sonneveld Conjugate Gradient Squared scan.
func (s *Service) RunOrgCGSScan(ctx context.Context, actor *domain.User, in RunCGSInput) (domain.CGSScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "cgs.scan")
	if err != nil {
		return domain.CGSScanRecord{}, err
	}

	spec := cgs.PresetCGSSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := cgs.ScanCGS(spec)
	if err != nil {
		return domain.CGSScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	vars := make([]domain.CGSVariableRecordItem, len(rep.Variables))
	for i, vr := range rep.Variables {
		vars[i] = domain.CGSVariableRecordItem{
			VarIndex:        vr.VarIndex,
			VarLabel:        vr.VarLabel,
			SolvedState:     vr.SolvedState,
			ComponentResAbs: vr.ComponentResAbs,
			RowSkewNorm2:    vr.RowSkewNorm2,
			PolynomialMode:  vr.PolynomialMode,
			ClampedStatePct: vr.ClampedStatePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.CGSScanRecord{
		ScanID:                    rep.ScanID + "_" + genID("cg")[3:9],
		OrgID:                     org.OrgID,
		ScannerName:               rep.ScannerName,
		Preset:                    rep.Preset,
		DimensionN:                rep.DimensionN,
		CGSStepsRun:               rep.CGSStepsRun,
		EffectivePolynomialDegree: rep.EffectivePolynomialDegree,
		MatVecProductsCount:       rep.MatVecProductsCount,
		TransposeCallsCount:       rep.TransposeCallsCount,
		InitialResidualNorm2:      rep.InitialResidualNorm2,
		PeakResidualNorm2:         rep.PeakResidualNorm2,
		PeakAmplificationRatio:    rep.PeakAmplificationRatio,
		MaxSpikeAmplificationCap:  rep.MaxSpikeAmplificationCap,
		FinalResidualNorm2:        rep.FinalResidualNorm2,
		RelativeResidualNorm2:     rep.RelativeResidualNorm2,
		ResidualTolerance:         rep.ResidualTolerance,
		SkewAsymmetryRatioPct:     rep.SkewAsymmetryRatioPct,
		MaxSkewCapPct:             rep.MaxSkewCapPct,
		ClampedStressRingPct:      rep.ClampedStressRingPct,
		NonSymmetricConfirmed:     rep.NonSymmetricConfirmed,
		ZeroTransposeVerified:     rep.ZeroTransposeVerified,
		ShadowBreakdownFreeOK:     rep.ShadowBreakdownFreeOK,
		ResidualConvergedVerified: rep.ResidualConvergedVerified,
		HealthScorePct:            rep.HealthScorePct,
		Diagnostic:                rep.Diagnostic,
		Variables:                 vars,
		Verdict:                   rep.Verdict,
		GateCGSSafe:               rep.GateCGSSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		ScannedBy:                 actor.Email,
		ScannedAt:                 time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.CGSScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableCGSScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.CGSScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateCGSSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "cgs", rec.ScanID, "cgs.scan", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgCGSScans lists Sonneveld CGS scans newest-first.
func (s *Service) ListOrgCGSScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.CGSScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "cgs.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.CGSScanRecord](ctx, s.Core.DB, domain.TableCGSScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4: Muller's Quadratic Parabolic Interpolation Tariff Solver (/billing)
// ============================================================================

// RunMullerRootInput configures a Muller three-point parabolic tariff clearing run.
type RunMullerRootInput struct {
	OrgID      string `json:"org_id"`
	SolverName string `json:"solver_name"`
	Preset     string `json:"preset"`
}

// RunOrgMullerRootSolve executes Muller's quadratic parabolic interpolation across tariff channels.
func (s *Service) RunOrgMullerRootSolve(ctx context.Context, actor *domain.User, in RunMullerRootInput) (domain.MullerRootPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "mullerroot.solve")
	if err != nil {
		return domain.MullerRootPlanRecord{}, err
	}

	spec := mullerroot.PresetMullerRootSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.SolverName))
	rep, err := mullerroot.SolveMullerRootTariff(spec)
	if err != nil {
		return domain.MullerRootPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	chs := make([]domain.MullerChannelRecordItem, len(rep.ChannelResults))
	for i, ch := range rep.ChannelResults {
		chs[i] = domain.MullerChannelRecordItem{
			ChannelName:          ch.ChannelName,
			EquilibriumUnits:     ch.EquilibriumUnits,
			BisectionUnits:       ch.BisectionUnits,
			OptimalSpendUSD:      ch.OptimalSpendUSD,
			MarginalResidualAbs:  ch.MarginalResidualAbs,
			MullerEvaluations:    ch.MullerEvaluations,
			ParabolicStepsCount:  ch.ParabolicStepsCount,
			ClampedSpendSharePct: ch.ClampedSpendSharePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.MullerRootPlanRecord{
		PlanID:                    rep.PlanID + "_" + genID("mr")[3:9],
		OrgID:                     org.OrgID,
		SolverName:                rep.SolverName,
		Preset:                    rep.Preset,
		ChannelsCount:             rep.ChannelsCount,
		TotalMullerEvaluations:    rep.TotalMullerEvaluations,
		TotalBisectionEvaluations: rep.TotalBisectionEvaluations,
		TotalParabolicSteps:       rep.TotalParabolicSteps,
		TotalSafeguardFallbacks:   rep.TotalSafeguardFallbacks,
		TheoreticalOrderP:         rep.TheoreticalOrderP,
		TotalEquilibriumSpendUSD:  rep.TotalEquilibriumSpendUSD,
		HourlyBudgetCapUSD:        rep.HourlyBudgetCapUSD,
		MaxMarginalResidualAbs:    rep.MaxMarginalResidualAbs,
		MaxBisectionDeltaUnits:    rep.MaxBisectionDeltaUnits,
		SpendUtilizationPct:       rep.SpendUtilizationPct,
		ClampedSpendRingPct:       rep.ClampedSpendRingPct,
		SignBracketedAllVerified:  rep.SignBracketedAllVerified,
		SuperlinearGainVerified:   rep.SuperlinearGainVerified,
		BisectionAgreementOK:      rep.BisectionAgreementOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		Diagnostic:                rep.Diagnostic,
		ChannelResults:            chs,
		Verdict:                   rep.Verdict,
		GateMullerSafe:            rep.GateMullerSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		SolvedBy:                  actor.Email,
		SolvedAt:                  time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.MullerRootPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableMullerRootPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.MullerRootPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateMullerSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "mullerroot", rec.PlanID, "mullerroot.solve", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgMullerRootPlans lists Muller quadratic parabolic tariff plans newest-first.
func (s *Service) ListOrgMullerRootPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.MullerRootPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "mullerroot.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.MullerRootPlanRecord](ctx, s.Core.DB, domain.TableMullerRootPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
