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
	"github.com/ericsonweah/rawgo/primitives/crochemoreriposta"
	"github.com/ericsonweah/rawgo/primitives/franeksmyth"
	"github.com/ericsonweah/rawgo/primitives/homeier"
	"github.com/ericsonweah/rawgo/primitives/orlinmaxflow"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1 (537th): Crochemore-Riposta / Apostolico-Crochemore <= 3/2*N Scanner (/servers + HostAgent)
// ============================================================================

// RunCrochemoreRipostaInput configures a Crochemore-Riposta (537th) host LSM certification run.
type RunCrochemoreRipostaInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgCrochemoreRipostaCertify executes Crochemore-Riposta (537th) co-verified on HostAgent.
func (s *Service) RunOrgCrochemoreRipostaCertify(ctx context.Context, actor *domain.User, in RunCrochemoreRipostaInput) (domain.CrochemoreRipostaProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "crochemoreriposta.certify")
	if err != nil {
		return domain.CrochemoreRipostaProofRecord{}, err
	}

	spec := crochemoreriposta.PresetCrochemoreRipostaSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	var rep *crochemoreriposta.CrochemoreRipostaReport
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
			var hResp agent.CertifyHostCrochemoreRipostaResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostCrochemoreRiposta", agent.CertifyHostCrochemoreRipostaReq{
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
		localRep, cErr := crochemoreriposta.CertifyCrochemoreRiposta(spec)
		if cErr != nil {
			return domain.CrochemoreRipostaProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	stats := make([]domain.CrochemoreRipostaRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		stats[i] = domain.CrochemoreRipostaRuleRecordItem{
			SigID:                 rs.SigID,
			Pattern:               rs.Pattern,
			PatternLenM:           rs.PatternLenM,
			Severity:              rs.Severity,
			UnaryPrefixLenEll:     rs.UnaryPrefixLenEll,
			GlobalPeriodP:         rs.GlobalPeriodP,
			IsUnaryPattern:        rs.IsUnaryPattern,
			AlignmentsVisited:     rs.AlignmentsVisited,
			PrefixMemoryTransfers: rs.PrefixMemoryTransfers,
			ByteComparisons:       rs.ByteComparisons,
			MatchesFound:          rs.MatchesFound,
			ThreeHalvesBoundOK:    rs.ThreeHalvesBoundOK,
			StrongBorderValidOK:   rs.StrongBorderValidOK,
			OracleExactOK:         rs.OracleExactOK,
			ComparisonsPerByte:    rs.ComparisonsPerByte,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.CrochemoreRipostaProofRecord{
		ProofID:                     rep.ProofID + "_" + genID("crp")[4:10],
		OrgID:                       org.OrgID,
		ServerID:                    serverID,
		PrimitiveOrdinal:            rep.PrimitiveOrdinal,
		ScannerName:                 rep.ScannerName,
		Preset:                      rep.Preset,
		SignaturesCount:             rep.SignaturesCount,
		StreamBytesN:                rep.StreamBytesN,
		TotalUnaryPrefixBytes:       rep.TotalUnaryPrefixBytes,
		TotalRightPhaseBytes:        rep.TotalRightPhaseBytes,
		TotalAlignmentsVisited:      rep.TotalAlignmentsVisited,
		TotalPrefixMemoryTransfers:  rep.TotalPrefixMemoryTransfers,
		TotalByteComparisons:        rep.TotalByteComparisons,
		MaxObservedCompsPerByte:     rep.MaxObservedCompsPerByte,
		TotalMatchesFound:           rep.TotalMatchesFound,
		WarnMatchesCount:            rep.WarnMatchesCount,
		CriticalMatchesCount:        rep.CriticalMatchesCount,
		WeightedRiskScore:           rep.WeightedRiskScore,
		RiskCap:                     rep.RiskCap,
		RiskUtilizationPct:          rep.RiskUtilizationPct,
		ClampedRiskRingPct:          rep.ClampedRiskRingPct,
		ClampedAssurancePct:         clampPctInt(float64(rep.AssuranceScorePct)),
		ThreeHalvesBoundProvenOK:    rep.ThreeHalvesBoundProvenOK,
		StrongBorderTableVerifiedOK: rep.StrongBorderTableVerifiedOK,
		BruteForceOracleExactOK:     rep.BruteForceOracleExactOK,
		AssuranceScorePct:           rep.AssuranceScorePct,
		HostAgentVerified:           hostVerified,
		Diagnostic:                  rep.Diagnostic,
		RuleStats:                   stats,
		Verdict:                     rep.Verdict,
		GateCrochemoreRipostaSafe:   rep.GateCrochemoreRipostaSafe,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		ProofHeadHex:                headHex,
		ProofTailHex:                tailHex,
		CertifiedBy:                 actor.Email,
		CertifiedAt:                 time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableCrochemoreRipostaProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.CrochemoreRipostaProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "crochemoreriposta_proof", rec.ProofID, "crochemoreriposta.certify", "allow",
		fmt.Sprintf("CrochemoreRiposta(537th) %s (%s) verdict=%s comps=%d maxRatio=%.3f host_agent=%v",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalByteComparisons, rec.MaxObservedCompsPerByte, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgCrochemoreRipostaProofs lists Crochemore-Riposta (537th) proofs newest-first.
func (s *Service) ListOrgCrochemoreRipostaProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.CrochemoreRipostaProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "crochemoreriposta.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.CrochemoreRipostaProofRecord](ctx, s.Core.DB, domain.TableCrochemoreRipostaProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (538th): Orlin (2013) Compact-Network Max-Flow / Min-Cut (/networking + HostAgent)
// ============================================================================

// RunOrlinMaxFlowInput configures an Orlin (2013) compact-network certification run.
type RunOrlinMaxFlowInput struct {
	OrgID        string `json:"org_id"`
	ServerID     string `json:"server_id,omitempty"`
	TopologyName string `json:"topology_name"`
	Preset       string `json:"preset"`
}

// RunOrgOrlinMaxFlowCertify executes Orlin (2013) compact-network certification co-verified on HostAgent.
func (s *Service) RunOrgOrlinMaxFlowCertify(ctx context.Context, actor *domain.User, in RunOrlinMaxFlowInput) (domain.OrlinMaxFlowProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "orlinmaxflow.certify")
	if err != nil {
		return domain.OrlinMaxFlowProofRecord{}, err
	}

	spec := orlinmaxflow.PresetOrlinMaxFlowSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TopologyName))
	var rep *orlinmaxflow.OrlinMaxFlowReport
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
			var hResp agent.CertifyHostOrlinMaxFlowResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostOrlinMaxFlow", agent.CertifyHostOrlinMaxFlowReq{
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
		localRep, cErr := orlinmaxflow.CertifyOrlinMaxFlow(spec)
		if cErr != nil {
			return domain.OrlinMaxFlowProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	cross := make([]domain.OrlinCrossingRecordItem, len(rep.SaturatedCrossingArcs))
	for i, ca := range rep.SaturatedCrossingArcs {
		cross[i] = domain.OrlinCrossingRecordItem{
			FromNode:     ca.FromNode,
			ToNode:       ca.ToNode,
			CapacityGbps: ca.CapacityGbps,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.OrlinMaxFlowProofRecord{
		ProofID:                    rep.ProofID + "_" + genID("orl")[4:10],
		OrgID:                      org.OrgID,
		ServerID:                   serverID,
		PrimitiveOrdinal:           rep.PrimitiveOrdinal,
		TopologyName:               rep.TopologyName,
		Preset:                     rep.Preset,
		SourceNode:                 rep.SourceNode,
		SinkNode:                   rep.SinkNode,
		VerticesCount:              rep.VerticesCount,
		DirectedEdgesCount:         rep.DirectedEdgesCount,
		ScalingLevelsExecuted:      rep.ScalingLevelsExecuted,
		AbundantArcsDetectedCount:  rep.AbundantArcsDetectedCount,
		SupernodeContractionsCount: rep.SupernodeContractionsCount,
		CompactAugmentationsCount:  rep.CompactAugmentationsCount,
		OrlinMaxFlowGbps:           rep.OrlinMaxFlowGbps,
		CertifiedMinCutGbps:        rep.CertifiedMinCutGbps,
		EdmondsKarpOracleFlowGbps:  rep.EdmondsKarpOracleFlowGbps,
		MinCutTargetGbps:           rep.MinCutTargetGbps,
		PartitionSourceSideS:       rep.PartitionSourceSideS,
		PartitionSinkSideT:         rep.PartitionSinkSideT,
		SaturatedCrossingArcs:      cross,
		RiskUtilizationPct:         rep.RiskUtilizationPct,
		ClampedRiskRingPct:         rep.ClampedRiskRingPct,
		ClampedAssurancePct:        clampPctInt(float64(rep.AssuranceScorePct)),
		MaxFlowEqualsMinCutOK:      rep.MaxFlowEqualsMinCutOK,
		FlowConservationValidOK:    rep.FlowConservationValidOK,
		EdmondsKarpExactMatchOK:    rep.EdmondsKarpExactMatchOK,
		AssuranceScorePct:          rep.AssuranceScorePct,
		HostAgentVerified:          hostVerified,
		Diagnostic:                 rep.Diagnostic,
		Verdict:                    rep.Verdict,
		GateOrlinMaxFlowSafe:       rep.GateOrlinMaxFlowSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		CertifiedBy:                actor.Email,
		CertifiedAt:                time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableOrlinMaxFlowProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.OrlinMaxFlowProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "orlinmaxflow_proof", rec.ProofID, "orlinmaxflow.certify", "allow",
		fmt.Sprintf("OrlinMaxFlow(538th) %s (%s) verdict=%s minCut=%dGbps contractions=%d host_agent=%v",
			rec.TopologyName, rec.Preset, rec.Verdict, rec.CertifiedMinCutGbps, rec.SupernodeContractionsCount, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgOrlinMaxFlowProofs lists Orlin (538th) compact-network proofs newest-first.
func (s *Service) ListOrgOrlinMaxFlowProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.OrlinMaxFlowProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "orlinmaxflow.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.OrlinMaxFlowProofRecord](ctx, s.Core.DB, domain.TableOrlinMaxFlowProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (539th): Franek-Smyth Cubic Runs & Fraenkel-Simpson Squares (/observability)
// ============================================================================

// RunFranekSmythInput configures a Franek-Smyth (539th) cubic-runs & distinct-squares scan.
type RunFranekSmythInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgFranekSmythScan executes Franek-Smyth (539th) cubic-runs & distinct-squares analysis.
func (s *Service) RunOrgFranekSmythScan(ctx context.Context, actor *domain.User, in RunFranekSmythInput) (domain.FranekSmythScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "franeksmyth.scan")
	if err != nil {
		return domain.FranekSmythScanRecord{}, err
	}

	spec := franeksmyth.PresetFranekSmythSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := franeksmyth.ScanFranekSmyth(spec)
	if err != nil {
		return domain.FranekSmythScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	streams := make([]domain.FranekSmythStreamRecordItem, len(rep.StreamAudits))
	for i, sa := range rep.StreamAudits {
		streams[i] = domain.FranekSmythStreamRecordItem{
			StreamID:                   sa.StreamID,
			LengthN:                    sa.LengthN,
			Severity:                   sa.Severity,
			MaximalRunsCount:           sa.MaximalRunsCount,
			CubicRunsCount:             sa.CubicRunsCount,
			DistinctSquaresCount:       sa.DistinctSquaresCount,
			MaxRightEndNewSquares:      sa.MaxRightEndNewSquares,
			RunRichnessRatio:           sa.RunRichnessRatio,
			CubicHalfBoundOK:           sa.CubicHalfBoundOK,
			FraenkelSimpsonTwoPerEndOK: sa.FraenkelSimpsonTwoPerEndOK,
			DistinctSquaresLt2NOK:      sa.DistinctSquaresLt2NOK,
			CubicStormTriggered:        sa.CubicStormTriggered,
			BruteForceOracleExactOK:    sa.BruteForceOracleExactOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.FranekSmythScanRecord{
		ScanID:                     rep.ScanID + "_" + genID("fsm")[4:10],
		OrgID:                      org.OrgID,
		PrimitiveOrdinal:           rep.PrimitiveOrdinal,
		ScannerName:                rep.ScannerName,
		Preset:                     rep.Preset,
		StreamsCount:               rep.StreamsCount,
		TotalTraceBytesN:           rep.TotalTraceBytesN,
		TotalMaximalRunsCount:      rep.TotalMaximalRunsCount,
		TotalCubicRunsCount:        rep.TotalCubicRunsCount,
		TotalDistinctSquaresCount:  rep.TotalDistinctSquaresCount,
		MaxObservedRichnessRatio:   rep.MaxObservedRichnessRatio,
		TriggeredStormStreamsCount: rep.TriggeredStormStreamsCount,
		WarnStreamsCount:           rep.WarnStreamsCount,
		CriticalStreamsCount:       rep.CriticalStreamsCount,
		WeightedAnomalyScore:       rep.WeightedAnomalyScore,
		AnomalyScoreCap:            rep.AnomalyScoreCap,
		ScoreUtilizationPct:        rep.ScoreUtilizationPct,
		ClampedScoreRingPct:        rep.ClampedScoreRingPct,
		ClampedHealthPct:           clampPctInt(float64(rep.HealthScorePct)),
		CubicHalfBoundProvenOK:     rep.CubicHalfBoundProvenOK,
		FraenkelSimpsonTheoremOK:   rep.FraenkelSimpsonTheoremOK,
		BruteForceOracleExactOK:    rep.BruteForceOracleExactOK,
		HealthScorePct:             rep.HealthScorePct,
		Diagnostic:                 rep.Diagnostic,
		StreamAudits:               streams,
		Verdict:                    rep.Verdict,
		GateFranekSmythSafe:        rep.GateFranekSmythSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		ScannedBy:                  actor.Email,
		ScannedAt:                  time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableFranekSmythScans, rec.ScanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.FranekSmythScanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "franeksmyth_scan", rec.ScanID, "franeksmyth.scan", "allow",
		fmt.Sprintf("FranekSmyth(539th) %s (%s) verdict=%s cubic=%d squares=%d",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalCubicRunsCount, rec.TotalDistinctSquaresCount))
	return rec, nil
}

// ListOrgFranekSmythScans lists Franek-Smyth (539th) scans newest-first.
func (s *Service) ListOrgFranekSmythScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.FranekSmythScanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "franeksmyth.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.FranekSmythScanRecord](ctx, s.Core.DB, domain.TableFranekSmythScans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (540th Milestone!): Homeier (2000) Iterative J-Transformation (/billing)
// ============================================================================

// RunHomeierInput configures a 540th-Milestone Homeier (2000) J-transformation FinOps plan.
type RunHomeierInput struct {
	OrgID       string `json:"org_id"`
	PlannerName string `json:"planner_name"`
	Preset      string `json:"preset"`
}

// RunOrgHomeierSolve executes the 540th-Milestone Homeier (2000) iterative J-transformation solver.
func (s *Service) RunOrgHomeierSolve(ctx context.Context, actor *domain.User, in RunHomeierInput) (domain.HomeierPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "homeier.solve")
	if err != nil {
		return domain.HomeierPlanRecord{}, err
	}

	spec := homeier.PresetHomeierSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PlannerName))
	rep, err := homeier.SolveHomeier(spec)
	if err != nil {
		return domain.HomeierPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	series := make([]domain.HomeierSeriesRecordItem, len(rep.SeriesAudits))
	for i, sa := range rep.SeriesAudits {
		series[i] = domain.HomeierSeriesRecordItem{
			SeriesName:                sa.SeriesName,
			RemainderKind:             sa.RemainderKind,
			TermsCountM:               sa.TermsCountM,
			SelectedOrderK:            sa.SelectedOrderK,
			RawLastPartialSumUSD:      sa.RawLastPartialSumUSD,
			AitkenDelta2SumUSD:        sa.AitkenDelta2SumUSD,
			HomeierJAcceleratedUSD:    sa.HomeierJAcceleratedUSD,
			ExactLimitUSD:             sa.ExactLimitUSD,
			RawTailAbsErr:             sa.RawTailAbsErr,
			AitkenAbsErr:              sa.AitkenAbsErr,
			HomeierJAbsErr:            sa.HomeierJAbsErr,
			GainOverRawRatio:          sa.GainOverRawRatio,
			GainOverAitkenRatio:       sa.GainOverAitkenRatio,
			ClampedSpendSharePct:      sa.ClampedSpendSharePct,
			BarycentricUnityWeightsOK: sa.BarycentricUnityWeightsOK,
			OutperformsAitkenAndRawOK: sa.OutperformsAitkenAndRawOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.HomeierPlanRecord{
		PlanID:                      rep.PlanID + "_" + genID("hmr")[4:10],
		OrgID:                       org.OrgID,
		PrimitiveOrdinal:            rep.PrimitiveOrdinal,
		PlannerName:                 rep.PlannerName,
		Preset:                      rep.Preset,
		BetaShift:                   rep.BetaShift,
		SeriesCount:                 rep.SeriesCount,
		TotalPartialSumsEvaluated:   rep.TotalPartialSumsEvaluated,
		TotalRawLastPartialUSD:      rep.TotalRawLastPartialUSD,
		TotalHomeierJAcceleratedUSD: rep.TotalHomeierJAcceleratedUSD,
		WindowBudgetCapUSD:          rep.WindowBudgetCapUSD,
		MaxRawTailAbsErr:            rep.MaxRawTailAbsErr,
		MaxAitkenAbsErr:             rep.MaxAitkenAbsErr,
		MaxHomeierJAbsErr:           rep.MaxHomeierJAbsErr,
		MinGainOverAitkenRatio:      rep.MinGainOverAitkenRatio,
		SpendUtilizationPct:         rep.SpendUtilizationPct,
		ClampedSpendRingPct:         rep.ClampedSpendRingPct,
		ClampedAssurancePct:         clampPctInt(float64(rep.AssuranceScorePct)),
		BarycentricUnityProvenOK:    rep.BarycentricUnityProvenOK,
		HomeierOutperformsAitkenOK:  rep.HomeierOutperformsAitkenOK,
		AssuranceScorePct:           rep.AssuranceScorePct,
		Diagnostic:                  rep.Diagnostic,
		SeriesAudits:                series,
		Verdict:                     rep.Verdict,
		GateHomeierSafe:             rep.GateHomeierSafe,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		ProofHeadHex:                headHex,
		ProofTailHex:                tailHex,
		SolvedBy:                    actor.Email,
		SolvedAt:                    time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableHomeierPlans, rec.PlanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.HomeierPlanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "homeier_plan", rec.PlanID, "homeier.solve", "allow",
		fmt.Sprintf("Homeier(540th Milestone!) %s (%s) verdict=%s jAccel=$%.2f/$%.2f raw=$%.2f",
			rec.PlannerName, rec.Preset, rec.Verdict, rec.TotalHomeierJAcceleratedUSD, rec.WindowBudgetCapUSD, rec.TotalRawLastPartialUSD))
	return rec, nil
}

// ListOrgHomeierPlans lists 540th-Milestone Homeier (2000) plans newest-first.
func (s *Service) ListOrgHomeierPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.HomeierPlanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "homeier.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.HomeierPlanRecord](ctx, s.Core.DB, domain.TableHomeierPlans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
