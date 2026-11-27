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
	"github.com/ericsonweah/rawgo/primitives/goldensection"
	"github.com/ericsonweah/rawgo/primitives/kargermincut"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/symmlq"
	"github.com/ericsonweah/rawgo/primitives/tarjanbridge"
)

// ============================================================================
// Pillar 1: Tarjan O(V + E) DFS Lowlink Articulation & Bridge (/servers + HostAgent)
// ============================================================================

// RunTarjanBridgeInput configures a Tarjan lowlink bridge & articulation-host certification run.
type RunTarjanBridgeInput struct {
	OrgID      string `json:"org_id"`
	ServerID   string `json:"server_id,omitempty"`
	FabricName string `json:"fabric_name"`
	Preset     string `json:"preset"`
}

// RunOrgTarjanBridgeCertify executes Tarjan lowlink SPOF certification co-verified on HostAgent.
func (s *Service) RunOrgTarjanBridgeCertify(ctx context.Context, actor *domain.User, in RunTarjanBridgeInput) (domain.TarjanBridgeProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "tarjanbridge.certify")
	if err != nil {
		return domain.TarjanBridgeProofRecord{}, err
	}

	spec := tarjanbridge.PresetTarjanBridgeSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.FabricName))
	var rep *tarjanbridge.TarjanBridgeReport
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
			var hResp agent.CertifyHostTarjanBridgeResilienceResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostTarjanBridgeResilience", agent.CertifyHostTarjanBridgeResilienceReq{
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
		localRep, tErr := tarjanbridge.CertifyTarjanBridgeResilience(spec)
		if tErr != nil {
			return domain.TarjanBridgeProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, tErr)
		}
		rep = localRep
	}

	hosts := make([]domain.TarjanHostLowlinkRecordItem, len(rep.HostItems))
	for i, h := range rep.HostItems {
		hosts[i] = domain.TarjanHostLowlinkRecordItem{
			HostName:             h.HostName,
			DiscoveryOrder:       h.DiscoveryOrder,
			LowlinkValue:         h.LowlinkValue,
			Degree:               h.Degree,
			TwoEdgeBlockID:       h.TwoEdgeBlockID,
			IsArticulationHost:   h.IsArticulationHost,
			IncidentBridgesCount: h.IncidentBridgesCount,
			ResilienceRole:       h.ResilienceRole,
			ClampedRedundancyPct: h.ClampedRedundancyPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.TarjanBridgeProofRecord{
		ProofID:                  rep.ProofID + "_" + genID("tb")[3:9],
		OrgID:                    org.OrgID,
		ServerID:                 serverID,
		FabricName:               rep.FabricName,
		Preset:                   rep.Preset,
		HostsCount:               rep.HostsCount,
		LinksCount:               rep.LinksCount,
		ConnectedComponents:      rep.ConnectedComponents,
		BridgesCount:             rep.BridgesCount,
		ArticulationHostsCount:   rep.ArticulationHostsCount,
		TwoEdgeBlocksCount:       rep.TwoEdgeBlocksCount,
		LargestTwoEdgeBlockHosts: rep.LargestTwoEdgeBlockHosts,
		CriticalBridges:          rep.CriticalBridges,
		ArticulationHosts:        rep.ArticulationHosts,
		LargestBlockSurvivalPct:  rep.LargestBlockSurvivalPct,
		MinCoreSurvivalPct:       rep.MinCoreSurvivalPct,
		ClampedSurvivalRingPct:   rep.ClampedSurvivalRingPct,
		GraphConnectedVerified:   rep.GraphConnectedVerified,
		LowlinkDeletionVerified:  rep.LowlinkDeletionVerified,
		ZeroBridgeBiconnectedOK:  rep.ZeroBridgeBiconnectedOK,
		AssuranceScorePct:        rep.AssuranceScorePct,
		HostAgentVerified:        hostVerified,
		Diagnostic:               rep.Diagnostic,
		HostItems:                hosts,
		Verdict:                  rep.Verdict,
		GateTarjanBridgeSafe:     rep.GateTarjanBridgeSafe,
		ProofDigestSHA256:        rep.ProofDigestSHA256,
		ProofHeadHex:             headHex,
		ProofTailHex:             tailHex,
		CertifiedBy:              actor.Email,
		CertifiedAt:              time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.TarjanBridgeProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableTarjanBridgeProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.TarjanBridgeProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateTarjanBridgeSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "tarjanbridge", rec.ProofID, "tarjanbridge.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgTarjanBridgeProofs lists Tarjan bridge & articulation proofs newest-first.
func (s *Service) ListOrgTarjanBridgeProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.TarjanBridgeProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "tarjanbridge.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.TarjanBridgeProofRecord](ctx, s.Core.DB, domain.TableTarjanBridgeProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2: Stoer-Wagner + Karger-Stein Global Min-Cut (/networking + HostAgent)
// ============================================================================

// RunKargerMinCutInput configures a Stoer-Wagner + Karger-Stein global min-cut certification run.
type RunKargerMinCutInput struct {
	OrgID    string `json:"org_id"`
	ServerID string `json:"server_id,omitempty"`
	MeshName string `json:"mesh_name"`
	Preset   string `json:"preset"`
}

// RunOrgKargerMinCutCertify executes global minimum cut certification co-verified on HostAgent.
func (s *Service) RunOrgKargerMinCutCertify(ctx context.Context, actor *domain.User, in RunKargerMinCutInput) (domain.KargerMinCutProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "kargermincut.certify")
	if err != nil {
		return domain.KargerMinCutProofRecord{}, err
	}

	spec := kargermincut.PresetKargerMinCutSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.MeshName))
	var rep *kargermincut.KargerMinCutReport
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
			var hResp agent.CertifyHostGlobalMinCutResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostGlobalMinCut", agent.CertifyHostGlobalMinCutReq{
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
		localRep, kErr := kargermincut.CertifyGlobalMinCut(spec)
		if kErr != nil {
			return domain.KargerMinCutProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, kErr)
		}
		rep = localRep
	}

	pops := make([]domain.MinCutPOPDegreeRecordItem, len(rep.POPItems))
	for i, p := range rep.POPItems {
		pops[i] = domain.MinCutPOPDegreeRecordItem{
			POPName:               p.POPName,
			WeightedDegreeGbps:    p.WeightedDegreeGbps,
			PartitionSide:         p.PartitionSide,
			CrossCutContribGbps:   p.CrossCutContribGbps,
			ClampedDegreeSharePct: p.ClampedDegreeSharePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.KargerMinCutProofRecord{
		ProofID:                 rep.ProofID + "_" + genID("kc")[3:9],
		OrgID:                   org.OrgID,
		ServerID:                serverID,
		MeshName:                rep.MeshName,
		Preset:                  rep.Preset,
		POPsCount:               rep.POPsCount,
		LinksCount:              rep.LinksCount,
		StoerWagnerPhasesRun:    rep.StoerWagnerPhasesRun,
		KargerTrialsRun:         rep.KargerTrialsRun,
		KargerOptimalHitsCount:  rep.KargerOptimalHitsCount,
		GlobalMinCutGbps:        rep.GlobalMinCutGbps,
		KargerBestCutGbps:       rep.KargerBestCutGbps,
		MinVertexDegreeGbps:     rep.MinVertexDegreeGbps,
		MinCutFloorGbps:         rep.MinCutFloorGbps,
		KargerOptimalHitRatePct: rep.KargerOptimalHitRatePct,
		CutStressUtilizationPct: rep.CutStressUtilizationPct,
		ClampedCutStressRingPct: rep.ClampedCutStressRingPct,
		PartitionSetA:           rep.PartitionSetA,
		PartitionSetB:           rep.PartitionSetB,
		CutEdgesWitness:         rep.CutEdgesWitness,
		CutPartitionVerified:    rep.CutPartitionVerified,
		StoerKargerAgreementOK:  rep.StoerKargerAgreementOK,
		FloorResilienceVerified: rep.FloorResilienceVerified,
		AssuranceScorePct:       rep.AssuranceScorePct,
		HostAgentVerified:       hostVerified,
		Diagnostic:              rep.Diagnostic,
		POPItems:                pops,
		Verdict:                 rep.Verdict,
		GateMinCutSafe:          rep.GateMinCutSafe,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		CertifiedBy:             actor.Email,
		CertifiedAt:             time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.KargerMinCutProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableKargerMinCutProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.KargerMinCutProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateMinCutSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "kargermincut", rec.ProofID, "kargermincut.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgKargerMinCutProofs lists Stoer-Wagner + Karger-Stein global min-cut proofs newest-first.
func (s *Service) ListOrgKargerMinCutProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.KargerMinCutProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "kargermincut.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.KargerMinCutProofRecord](ctx, s.Core.DB, domain.TableKargerMinCutProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3: Paige-Saunders SYMMLQ Lanczos-LQ Error Minimizer (/observability)
// ============================================================================

// RunSYMMLQInput configures a Paige-Saunders SYMMLQ Lanczos-LQ scan.
type RunSYMMLQInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgSYMMLQScan executes a Paige-Saunders SYMMLQ symmetric indefinite scan.
func (s *Service) RunOrgSYMMLQScan(ctx context.Context, actor *domain.User, in RunSYMMLQInput) (domain.SYMMLQScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "symmlq.scan")
	if err != nil {
		return domain.SYMMLQScanRecord{}, err
	}

	spec := symmlq.PresetSYMMLQSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := symmlq.ScanSYMMLQ(spec)
	if err != nil {
		return domain.SYMMLQScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	vars := make([]domain.SYMMLQVariableRecordItem, len(rep.Variables))
	for i, vr := range rep.Variables {
		vars[i] = domain.SYMMLQVariableRecordItem{
			VarIndex:         vr.VarIndex,
			VarLabel:         vr.VarLabel,
			SolvedLQCoord:    vr.SolvedLQCoord,
			ComponentResAbs:  vr.ComponentResAbs,
			EigenSpectrumVal: vr.EigenSpectrumVal,
			InertiaBranch:    vr.InertiaBranch,
			ClampedCoordPct:  vr.ClampedCoordPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.SYMMLQScanRecord{
		ScanID:                     rep.ScanID + "_" + genID("sq")[3:9],
		OrgID:                      org.OrgID,
		ScannerName:                rep.ScannerName,
		Preset:                     rep.Preset,
		DimensionN:                 rep.DimensionN,
		LanczosLQStepsRun:          rep.LanczosLQStepsRun,
		PositiveEigenCount:         rep.PositiveEigenCount,
		NegativeEigenCount:         rep.NegativeEigenCount,
		ZeroEigenCount:             rep.ZeroEigenCount,
		NearZeroPivotsBypassed:     rep.NearZeroPivotsBypassed,
		InitialErrorNorm2:          rep.InitialErrorNorm2,
		FinalErrorNorm2:            rep.FinalErrorNorm2,
		FinalResidualNorm2:         rep.FinalResidualNorm2,
		RelativeResidualNorm2:      rep.RelativeResidualNorm2,
		ResidualTolerance:          rep.ResidualTolerance,
		SpectralCondition2:         rep.SpectralCondition2,
		MaxConditionCap:            rep.MaxConditionCap,
		ConditionUtilizationPct:    rep.ConditionUtilizationPct,
		ClampedConditionRingPct:    rep.ClampedConditionRingPct,
		SymmetryVerified:           rep.SymmetryVerified,
		IndefiniteSpectrumVerified: rep.IndefiniteSpectrumVerified,
		MonotoneErrorNormVerified:  rep.MonotoneErrorNormVerified,
		MonotoneSolutionNormOK:     rep.MonotoneSolutionNormOK,
		ResidualConvergedVerified:  rep.ResidualConvergedVerified,
		HealthScorePct:             rep.HealthScorePct,
		Diagnostic:                 rep.Diagnostic,
		Variables:                  vars,
		Verdict:                    rep.Verdict,
		GateSYMMLQSafe:             rep.GateSYMMLQSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		ScannedBy:                  actor.Email,
		ScannedAt:                  time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.SYMMLQScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSYMMLQScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.SYMMLQScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateSYMMLQSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "symmlq", rec.ScanID, "symmlq.scan", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgSYMMLQScans lists Paige-Saunders SYMMLQ scans newest-first.
func (s *Service) ListOrgSYMMLQScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.SYMMLQScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "symmlq.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.SYMMLQScanRecord](ctx, s.Core.DB, domain.TableSYMMLQScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4: phi-Golden-Section & Kiefer-Fibonacci Tariff Solver (/billing)
// ============================================================================

// RunGoldenSectionInput configures a phi-Golden-Section & Kiefer-Fibonacci optimization run.
type RunGoldenSectionInput struct {
	OrgID      string `json:"org_id"`
	SolverName string `json:"solver_name"`
	Preset     string `json:"preset"`
}

// RunOrgGoldenSectionSolve executes phi-Golden-Section & Kiefer-Fibonacci tariff optimization.
func (s *Service) RunOrgGoldenSectionSolve(ctx context.Context, actor *domain.User, in RunGoldenSectionInput) (domain.GoldenSectionPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "goldensection.solve")
	if err != nil {
		return domain.GoldenSectionPlanRecord{}, err
	}

	spec := goldensection.PresetGoldenSectionSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.SolverName))
	rep, err := goldensection.SolveGoldenSectionTariff(spec)
	if err != nil {
		return domain.GoldenSectionPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	chs := make([]domain.GoldenChannelRecordItem, len(rep.ChannelResults))
	for i, ch := range rep.ChannelResults {
		chs[i] = domain.GoldenChannelRecordItem{
			ChannelName:          ch.ChannelName,
			GoldenOptimalUnits:   ch.GoldenOptimalUnits,
			FibonacciUnits:       ch.FibonacciUnits,
			OptimalCostUSD:       ch.OptimalCostUSD,
			GoldenStepsRun:       ch.GoldenStepsRun,
			ReusedEvaluations:    ch.ReusedEvaluations,
			FinalBracketWidth:    ch.FinalBracketWidth,
			ClampedSpendSharePct: ch.ClampedSpendSharePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.GoldenSectionPlanRecord{
		PlanID:                   rep.PlanID + "_" + genID("gd")[3:9],
		OrgID:                    org.OrgID,
		SolverName:               rep.SolverName,
		Preset:                   rep.Preset,
		ChannelsCount:            rep.ChannelsCount,
		TotalGoldenSteps:         rep.TotalGoldenSteps,
		TotalGoldenEvaluations:   rep.TotalGoldenEvaluations,
		TotalReusedEvaluations:   rep.TotalReusedEvaluations,
		TotalFibonacciProbes:     rep.TotalFibonacciProbes,
		GoldenRatioTau:           rep.GoldenRatioTau,
		TotalOptimalSpendUSD:     rep.TotalOptimalSpendUSD,
		HourlyBudgetCapUSD:       rep.HourlyBudgetCapUSD,
		MaxFinalBracketWidth:     rep.MaxFinalBracketWidth,
		MaxGoldenFibonacciDelta:  rep.MaxGoldenFibonacciDelta,
		SpendUtilizationPct:      rep.SpendUtilizationPct,
		ClampedSpendRingPct:      rep.ClampedSpendRingPct,
		ExactTauShrinkVerified:   rep.ExactTauShrinkVerified,
		FibonacciCrossCheckOK:    rep.FibonacciCrossCheckOK,
		UnimodalInteriorVerified: rep.UnimodalInteriorVerified,
		AssuranceScorePct:        rep.AssuranceScorePct,
		Diagnostic:               rep.Diagnostic,
		ChannelResults:           chs,
		Verdict:                  rep.Verdict,
		GateGoldenSectionSafe:    rep.GateGoldenSectionSafe,
		ProofDigestSHA256:        rep.ProofDigestSHA256,
		ProofHeadHex:             headHex,
		ProofTailHex:             tailHex,
		SolvedBy:                 actor.Email,
		SolvedAt:                 time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.GoldenSectionPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableGoldenSectionPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.GoldenSectionPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateGoldenSectionSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "goldensection", rec.PlanID, "goldensection.solve", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgGoldenSectionPlans lists phi-Golden-Section & Kiefer-Fibonacci plans newest-first.
func (s *Service) ListOrgGoldenSectionPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.GoldenSectionPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "goldensection.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.GoldenSectionPlanRecord](ctx, s.Core.DB, domain.TableGoldenSectionPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
