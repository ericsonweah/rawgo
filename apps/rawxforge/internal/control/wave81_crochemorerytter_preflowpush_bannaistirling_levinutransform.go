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
	"github.com/ericsonweah/rawgo/primitives/bannaistirling"
	"github.com/ericsonweah/rawgo/primitives/crochemorerytter"
	"github.com/ericsonweah/rawgo/primitives/levinutransform"
	"github.com/ericsonweah/rawgo/primitives/preflowpush"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1 (545th): Crochemore-Rytter (1995) Prefix-Cube String-Matching Scanner (/servers + HostAgent)
// ============================================================================

// RunCrochemoreRytterInput configures a Crochemore-Rytter (545th) host LSM certification run.
type RunCrochemoreRytterInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgCrochemoreRytterCertify executes Crochemore-Rytter (545th) co-verified on HostAgent.
func (s *Service) RunOrgCrochemoreRytterCertify(ctx context.Context, actor *domain.User, in RunCrochemoreRytterInput) (domain.CrochemoreRytterProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "crochemorerytter.certify")
	if err != nil {
		return domain.CrochemoreRytterProofRecord{}, err
	}

	spec := crochemorerytter.PresetCrochemoreRytterSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	var rep *crochemorerytter.CrochemoreRytterReport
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
			var hResp agent.CertifyHostCrochemoreRytterResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostCrochemoreRytter", agent.CertifyHostCrochemoreRytterReq{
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
		localRep, cErr := crochemorerytter.CertifyCrochemoreRytter(spec)
		if cErr != nil {
			return domain.CrochemoreRytterProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	stats := make([]domain.CrochemoreRytterRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		stats[i] = domain.CrochemoreRytterRuleRecordItem{
			SigID:              rs.SigID,
			Pattern:            rs.Pattern,
			PatternLenM:        rs.PatternLenM,
			Severity:           rs.Severity,
			PrefixCubesCount:   rs.PrefixCubesCount,
			LogPhiCubeCap:      rs.LogPhiCubeCap,
			CritSplitEll:       rs.CritSplitEll,
			ShiftPeriodPer:     rs.ShiftPeriodPer,
			AlignmentsVisited:  rs.AlignmentsVisited,
			CubeMemorySkips:    rs.CubeMemorySkips,
			ByteComparisons:    rs.ByteComparisons,
			MatchesFound:       rs.MatchesFound,
			LogPhiCubeBoundOK:  rs.LogPhiCubeBoundOK,
			LinearTwoNBoundOK:  rs.LinearTwoNBoundOK,
			OracleExactOK:      rs.OracleExactOK,
			ComparisonsPerByte: rs.ComparisonsPerByte,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.CrochemoreRytterProofRecord{
		ProofID:                  rep.ProofID + "_" + genID("cry")[4:10],
		OrgID:                    org.OrgID,
		ServerID:                 serverID,
		PrimitiveOrdinal:         rep.PrimitiveOrdinal,
		ScannerName:              rep.ScannerName,
		Preset:                   rep.Preset,
		SignaturesCount:          rep.SignaturesCount,
		StreamBytesN:             rep.StreamBytesN,
		TotalPrefixCubesDetected: rep.TotalPrefixCubesDetected,
		TotalAlignmentsVisited:   rep.TotalAlignmentsVisited,
		TotalCubeMemorySkips:     rep.TotalCubeMemorySkips,
		TotalByteComparisons:     rep.TotalByteComparisons,
		MaxObservedCompsPerByte:  rep.MaxObservedCompsPerByte,
		TotalMatchesFound:        rep.TotalMatchesFound,
		WarnMatchesCount:         rep.WarnMatchesCount,
		CriticalMatchesCount:     rep.CriticalMatchesCount,
		WeightedRiskScore:        rep.WeightedRiskScore,
		RiskCap:                  rep.RiskCap,
		RiskUtilizationPct:       rep.RiskUtilizationPct,
		ClampedRiskRingPct:       rep.ClampedRiskRingPct,
		ClampedAssurancePct:      clampPctInt(float64(rep.AssuranceScorePct)),
		LogPhiCubeLemmaProvenOK:  rep.LogPhiCubeLemmaProvenOK,
		LinearTwoNBoundProvenOK:  rep.LinearTwoNBoundProvenOK,
		BruteForceOracleExactOK:  rep.BruteForceOracleExactOK,
		AssuranceScorePct:        rep.AssuranceScorePct,
		HostAgentVerified:        hostVerified,
		Diagnostic:               rep.Diagnostic,
		RuleStats:                stats,
		Verdict:                  rep.Verdict,
		GateCrochemoreRytterSafe: rep.GateCrochemoreRytterSafe,
		ProofDigestSHA256:        rep.ProofDigestSHA256,
		ProofHeadHex:             headHex,
		ProofTailHex:             tailHex,
		CertifiedBy:              actor.Email,
		CertifiedAt:              time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableCrochemoreRytterProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.CrochemoreRytterProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "crochemorerytter_proof", rec.ProofID, "crochemorerytter.certify", "allow",
		fmt.Sprintf("CrochemoreRytter(545th) %s (%s) verdict=%s cubes=%d comps=%d host_agent=%v",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalPrefixCubesDetected, rec.TotalByteComparisons, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgCrochemoreRytterProofs lists Crochemore-Rytter (545th) proofs newest-first.
func (s *Service) ListOrgCrochemoreRytterProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.CrochemoreRytterProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "crochemorerytter.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.CrochemoreRytterProofRecord](ctx, s.Core.DB, domain.TableCrochemoreRytterProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (546th): Ahuja-Orlin (1989) Excess-Scaling Push-Relabel Max-Flow / Min-Cut (/networking + HostAgent)
// ============================================================================

// RunPreflowPushInput configures an Ahuja-Orlin (546th) excess-scaling network certification run.
type RunPreflowPushInput struct {
	OrgID        string `json:"org_id"`
	ServerID     string `json:"server_id,omitempty"`
	TopologyName string `json:"topology_name"`
	Preset       string `json:"preset"`
}

// RunOrgPreflowPushCertify executes Ahuja-Orlin Excess-Scaling (546th) co-verified on HostAgent.
func (s *Service) RunOrgPreflowPushCertify(ctx context.Context, actor *domain.User, in RunPreflowPushInput) (domain.PreflowPushProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "preflowpush.certify")
	if err != nil {
		return domain.PreflowPushProofRecord{}, err
	}

	spec := preflowpush.PresetPreflowPushSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TopologyName))
	var rep *preflowpush.PreflowPushReport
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
			var hResp agent.CertifyHostPreflowPushResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostPreflowPush", agent.CertifyHostPreflowPushReq{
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
		localRep, cErr := preflowpush.CertifyPreflowPush(spec)
		if cErr != nil {
			return domain.PreflowPushProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	cross := make([]domain.PreflowPushCrossingRecordItem, len(rep.SaturatedCrossingArcs))
	for i, ca := range rep.SaturatedCrossingArcs {
		cross[i] = domain.PreflowPushCrossingRecordItem{
			FromNode:     ca.FromNode,
			ToNode:       ca.ToNode,
			CapacityGbps: ca.CapacityGbps,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.PreflowPushProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("pfp")[4:10],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		PrimitiveOrdinal:          rep.PrimitiveOrdinal,
		TopologyName:              rep.TopologyName,
		Preset:                    rep.Preset,
		SourceNode:                rep.SourceNode,
		SinkNode:                  rep.SinkNode,
		VerticesCount:             rep.VerticesCount,
		DirectedEdgesCount:        rep.DirectedEdgesCount,
		ScalingPhasesExecuted:     rep.ScalingPhasesExecuted,
		SaturatingPushesCount:     rep.SaturatingPushesCount,
		NonSaturatingPushesCount:  rep.NonSaturatingPushesCount,
		DistanceRelabelsCount:     rep.DistanceRelabelsCount,
		PreflowMaxFlowGbps:        rep.PreflowMaxFlowGbps,
		CertifiedMinCutGbps:       rep.CertifiedMinCutGbps,
		EdmondsKarpOracleFlowGbps: rep.EdmondsKarpOracleFlowGbps,
		MinCutTargetGbps:          rep.MinCutTargetGbps,
		PartitionSourceSideS:      rep.PartitionSourceSideS,
		PartitionSinkSideT:        rep.PartitionSinkSideT,
		SaturatedCrossingArcs:     cross,
		RiskUtilizationPct:        rep.RiskUtilizationPct,
		ClampedRiskRingPct:        rep.ClampedRiskRingPct,
		ClampedAssurancePct:       clampPctInt(float64(rep.AssuranceScorePct)),
		ExcessScalingBoundOK:      rep.ExcessScalingBoundOK,
		MaxFlowEqualsMinCutOK:     rep.MaxFlowEqualsMinCutOK,
		FlowConservationValidOK:   rep.FlowConservationValidOK,
		EdmondsKarpExactMatchOK:   rep.EdmondsKarpExactMatchOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		Verdict:                   rep.Verdict,
		GatePreflowPushSafe:       rep.GatePreflowPushSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		CertifiedBy:               actor.Email,
		CertifiedAt:               time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TablePreflowPushProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.PreflowPushProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "preflowpush_proof", rec.ProofID, "preflowpush.certify", "allow",
		fmt.Sprintf("PreflowPush(546th) %s (%s) verdict=%s minCut=%dGbps phases=%d host_agent=%v",
			rec.TopologyName, rec.Preset, rec.Verdict, rec.CertifiedMinCutGbps, rec.ScalingPhasesExecuted, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgPreflowPushProofs lists Ahuja-Orlin Excess-Scaling (546th) proofs newest-first.
func (s *Service) ListOrgPreflowPushProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.PreflowPushProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "preflowpush.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.PreflowPushProofRecord](ctx, s.Core.DB, domain.TablePreflowPushProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (547th): Kempa-Prezza / Bannai Minimum String-Attractor & LZ77 (/observability)
// ============================================================================

// RunBannaiStirlingInput configures a Bannai-Stirling (547th) string-attractor scan.
type RunBannaiStirlingInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgBannaiStirlingScan executes Kempa-Prezza / Bannai (547th) minimum string-attractor analysis.
func (s *Service) RunOrgBannaiStirlingScan(ctx context.Context, actor *domain.User, in RunBannaiStirlingInput) (domain.BannaiStirlingScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "bannaistirling.scan")
	if err != nil {
		return domain.BannaiStirlingScanRecord{}, err
	}

	spec := bannaistirling.PresetBannaiStirlingSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := bannaistirling.ScanBannaiStirling(spec)
	if err != nil {
		return domain.BannaiStirlingScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	streams := make([]domain.BannaiStirlingStreamRecordItem, len(rep.StreamAudits))
	for i, sa := range rep.StreamAudits {
		streams[i] = domain.BannaiStirlingStreamRecordItem{
			StreamID:                 sa.StreamID,
			LengthN:                  sa.LengthN,
			Severity:                 sa.Severity,
			DistinctAlphabetSize:     sa.DistinctAlphabetSize,
			MinAttractorGamma:        sa.MinAttractorGamma,
			LZ77PhrasesZ:             sa.LZ77PhrasesZ,
			DistinctSubstringsCount:  sa.DistinctSubstringsCount,
			AttractorPositions:       sa.AttractorPositions,
			CompressionCollapseRatio: sa.CompressionCollapseRatio,
			KempaPrezzaBoundsOK:      sa.KempaPrezzaBoundsOK,
			EverySubstringSpannedOK:  sa.EverySubstringSpannedOK,
			ExactMinimalityProvenOK:  sa.ExactMinimalityProvenOK,
			CollapseStormTriggered:   sa.CollapseStormTriggered,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.BannaiStirlingScanRecord{
		ScanID:                  rep.ScanID + "_" + genID("bst")[4:10],
		OrgID:                   org.OrgID,
		PrimitiveOrdinal:        rep.PrimitiveOrdinal,
		ScannerName:             rep.ScannerName,
		Preset:                  rep.Preset,
		StreamsCount:            rep.StreamsCount,
		TotalTraceBytesN:        rep.TotalTraceBytesN,
		TotalMinAttractorGamma:  rep.TotalMinAttractorGamma,
		TotalLZ77PhrasesZ:       rep.TotalLZ77PhrasesZ,
		MaxCompressionCollapse:  rep.MaxCompressionCollapse,
		TriggeredStormStreams:   rep.TriggeredStormStreams,
		WarnStreamsCount:        rep.WarnStreamsCount,
		CriticalStreamsCount:    rep.CriticalStreamsCount,
		WeightedAnomalyScore:    rep.WeightedAnomalyScore,
		AnomalyScoreCap:         rep.AnomalyScoreCap,
		ScoreUtilizationPct:     rep.ScoreUtilizationPct,
		ClampedScoreRingPct:     rep.ClampedScoreRingPct,
		ClampedHealthPct:        clampPctInt(float64(rep.HealthScorePct)),
		KempaPrezzaTheoremOK:    rep.KempaPrezzaTheoremOK,
		AllSubstringsSpannedOK:  rep.AllSubstringsSpannedOK,
		ExactMinimalityProvenOK: rep.ExactMinimalityProvenOK,
		HealthScorePct:          rep.HealthScorePct,
		Diagnostic:              rep.Diagnostic,
		StreamAudits:            streams,
		Verdict:                 rep.Verdict,
		GateBannaiStirlingSafe:  rep.GateBannaiStirlingSafe,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		ScannedBy:               actor.Email,
		ScannedAt:               time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBannaiStirlingScans, rec.ScanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.BannaiStirlingScanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "bannaistirling_scan", rec.ScanID, "bannaistirling.scan", "allow",
		fmt.Sprintf("BannaiStirling(547th) %s (%s) verdict=%s gamma=%d z=%d",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalMinAttractorGamma, rec.TotalLZ77PhrasesZ))
	return rec, nil
}

// ListOrgBannaiStirlingScans lists Bannai-Stirling (547th) scans newest-first.
func (s *Service) ListOrgBannaiStirlingScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.BannaiStirlingScanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "bannaistirling.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BannaiStirlingScanRecord](ctx, s.Core.DB, domain.TableBannaiStirlingScans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (548th): Levin-Sidi (1981) Generalized d^(m)-Transformation (/billing)
// ============================================================================

// RunLevinUTransformInput configures a Levin-Sidi d^(m) (548th) FinOps extrapolation plan.
type RunLevinUTransformInput struct {
	OrgID       string `json:"org_id"`
	PlannerName string `json:"planner_name"`
	Preset      string `json:"preset"`
}

// RunOrgLevinUTransformSolve executes Levin-Sidi's d^(m)-Transformation (548th) FinOps horizon solver.
func (s *Service) RunOrgLevinUTransformSolve(ctx context.Context, actor *domain.User, in RunLevinUTransformInput) (domain.LevinUTransformPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "levinutransform.solve")
	if err != nil {
		return domain.LevinUTransformPlanRecord{}, err
	}

	spec := levinutransform.PresetLevinUTransformSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PlannerName))
	rep, err := levinutransform.SolveLevinUTransform(spec)
	if err != nil {
		return domain.LevinUTransformPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	series := make([]domain.LevinUTransformSeriesRecordItem, len(rep.SeriesAudits))
	for i, sa := range rep.SeriesAudits {
		series[i] = domain.LevinUTransformSeriesRecordItem{
			SeriesName:                sa.SeriesName,
			DifferenceOrderM:          sa.DifferenceOrderM,
			RemainderMode:             sa.RemainderMode,
			TermsCountN:               sa.TermsCountN,
			SelectedCollocationK:      sa.SelectedCollocationK,
			RawLastPartialSumUSD:      sa.RawLastPartialSumUSD,
			AitkenDelta2SumUSD:        sa.AitkenDelta2SumUSD,
			LevinDmAcceleratedUSD:     sa.LevinDmAcceleratedUSD,
			ExactLimitUSD:             sa.ExactLimitUSD,
			RawTailAbsErr:             sa.RawTailAbsErr,
			AitkenAbsErr:              sa.AitkenAbsErr,
			LevinDmAbsErr:             sa.LevinDmAbsErr,
			GainOverRawRatio:          sa.GainOverRawRatio,
			GainOverAitkenRatio:       sa.GainOverAitkenRatio,
			ClampedSpendSharePct:      sa.ClampedSpendSharePct,
			PartitionOfUnityWeightsOK: sa.PartitionOfUnityWeightsOK,
			OutperformsAitkenAndRawOK: sa.OutperformsAitkenAndRawOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.LevinUTransformPlanRecord{
		PlanID:                     rep.PlanID + "_" + genID("lvu")[4:10],
		OrgID:                      org.OrgID,
		PrimitiveOrdinal:           rep.PrimitiveOrdinal,
		PlannerName:                rep.PlannerName,
		Preset:                     rep.Preset,
		BetaShift:                  rep.BetaShift,
		SeriesCount:                rep.SeriesCount,
		TotalPartialSumsEvaluated:  rep.TotalPartialSumsEvaluated,
		TotalRawLastPartialUSD:     rep.TotalRawLastPartialUSD,
		TotalLevinDmAcceleratedUSD: rep.TotalLevinDmAcceleratedUSD,
		WindowBudgetCapUSD:         rep.WindowBudgetCapUSD,
		MaxRawTailAbsErr:           rep.MaxRawTailAbsErr,
		MaxAitkenAbsErr:            rep.MaxAitkenAbsErr,
		MaxLevinDmAbsErr:           rep.MaxLevinDmAbsErr,
		MinGainOverAitkenRatio:     rep.MinGainOverAitkenRatio,
		SpendUtilizationPct:        rep.SpendUtilizationPct,
		ClampedSpendRingPct:        rep.ClampedSpendRingPct,
		ClampedAssurancePct:        clampPctInt(float64(rep.AssuranceScorePct)),
		PartitionOfUnityProvenOK:   rep.PartitionOfUnityProvenOK,
		LevinDmOutperformsAitkenOK: rep.LevinDmOutperformsAitkenOK,
		AssuranceScorePct:          rep.AssuranceScorePct,
		Diagnostic:                 rep.Diagnostic,
		SeriesAudits:               series,
		Verdict:                    rep.Verdict,
		GateLevinUTransformSafe:    rep.GateLevinUTransformSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		SolvedBy:                   actor.Email,
		SolvedAt:                   time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableLevinUTransformPlans, rec.PlanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.LevinUTransformPlanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "levinutransform_plan", rec.PlanID, "levinutransform.solve", "allow",
		fmt.Sprintf("LevinUTransform(548th) %s (%s) verdict=%s dmAccel=$%.2f/$%.2f raw=$%.2f",
			rec.PlannerName, rec.Preset, rec.Verdict, rec.TotalLevinDmAcceleratedUSD, rec.WindowBudgetCapUSD, rec.TotalRawLastPartialUSD))
	return rec, nil
}

// ListOrgLevinUTransformPlans lists Levin-Sidi d^(m) (548th) plans newest-first.
func (s *Service) ListOrgLevinUTransformPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.LevinUTransformPlanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "levinutransform.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.LevinUTransformPlanRecord](ctx, s.Core.DB, domain.TableLevinUTransformPlans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
