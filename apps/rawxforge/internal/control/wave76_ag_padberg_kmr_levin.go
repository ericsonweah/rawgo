package control

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/primitives/apostolicogiancarlo"
	"github.com/ericsonweah/rawgo/primitives/karpmillerrosenberg"
	"github.com/ericsonweah/rawgo/primitives/levinu"
	"github.com/ericsonweah/rawgo/primitives/padbergrao"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
)

func clampPctInt(v float64) int {
	n := int(math.Round(v))
	if n < 0 {
		return 0
	}
	if n > 100 {
		return 100
	}
	return n
}

// ============================================================================
// Pillar 1 (525th): Apostolico-Giancarlo (1986) Skip-Memorizing BM (/servers + HostAgent)
// ============================================================================

// RunApostolicoGiancarloInput configures an Apostolico-Giancarlo (1986) certification run.
type RunApostolicoGiancarloInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgApostolicoGiancarloCertify executes Apostolico-Giancarlo (1986) co-verified on HostAgent.
func (s *Service) RunOrgApostolicoGiancarloCertify(ctx context.Context, actor *domain.User, in RunApostolicoGiancarloInput) (domain.ApostolicoGiancarloProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "apostolicogiancarlo.certify")
	if err != nil {
		return domain.ApostolicoGiancarloProofRecord{}, err
	}

	spec := apostolicogiancarlo.PresetApostolicoGiancarloSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	var rep *apostolicogiancarlo.ApostolicoGiancarloReport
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
			var hResp agent.CertifyHostApostolicoGiancarloResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostApostolicoGiancarlo", agent.CertifyHostApostolicoGiancarloReq{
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
		localRep, cErr := apostolicogiancarlo.CertifyApostolicoGiancarlo(spec)
		if cErr != nil {
			return domain.ApostolicoGiancarloProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	stats := make([]domain.ApostolicoGiancarloRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		stats[i] = domain.ApostolicoGiancarloRuleRecordItem{
			SigID:              rs.SigID,
			Pattern:            rs.Pattern,
			PatternLenM:        rs.PatternLenM,
			Severity:           rs.Severity,
			AlignmentsVisited:  rs.AlignmentsVisited,
			MemorizedJumps:     rs.MemorizedJumps,
			MemorizedBytesSkip: rs.MemorizedBytesSkip,
			ByteComparisons:    rs.ByteComparisons,
			MeanShiftStride:    rs.MeanShiftStride,
			MatchesFound:       rs.MatchesFound,
			LinearBound2NOK:    rs.LinearBound2NOK,
			SuffTableExactOK:   rs.SuffTableExactOK,
			OracleExactOK:      rs.OracleExactOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.ApostolicoGiancarloProofRecord{
		ProofID:                     rep.ProofID + "_" + genID("agc")[4:10],
		OrgID:                       org.OrgID,
		ServerID:                    serverID,
		PrimitiveOrdinal:            rep.PrimitiveOrdinal,
		ScannerName:                 rep.ScannerName,
		Preset:                      rep.Preset,
		SignaturesCount:             rep.SignaturesCount,
		StreamBytesN:                rep.StreamBytesN,
		TotalAlignmentsVisited:      rep.TotalAlignmentsVisited,
		TotalMemorizedJumps:         rep.TotalMemorizedJumps,
		TotalMemorizedBytesSkipped:  rep.TotalMemorizedBytesSkipped,
		TotalByteComparisons:        rep.TotalByteComparisons,
		TotalNaiveWorstComps:        rep.TotalNaiveWorstComps,
		SavedVsNaiveComps:           rep.SavedVsNaiveComps,
		OverallMeanShiftStride:      rep.OverallMeanShiftStride,
		TotalMatchesFound:           rep.TotalMatchesFound,
		WarnMatchesCount:            rep.WarnMatchesCount,
		CriticalMatchesCount:        rep.CriticalMatchesCount,
		WeightedRiskScore:           rep.WeightedRiskScore,
		RiskCap:                     rep.RiskCap,
		RiskUtilizationPct:          rep.RiskUtilizationPct,
		ClampedRiskRingPct:          rep.ClampedRiskRingPct,
		ClampedAssurancePct:         clampPctInt(rep.AssuranceScorePct),
		LinearWorstCase2NOK:         rep.LinearWorstCase2NOK,
		SuffTableVerifiedOK:         rep.SuffTableVerifiedOK,
		BruteForceOracleExactOK:     rep.BruteForceOracleExactOK,
		AssuranceScorePct:           rep.AssuranceScorePct,
		HostAgentVerified:           hostVerified,
		Diagnostic:                  rep.Diagnostic,
		RuleStats:                   stats,
		Verdict:                     rep.Verdict,
		GateApostolicoGiancarloSafe: rep.GateApostolicoGiancarloSafe,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		ProofHeadHex:                headHex,
		ProofTailHex:                tailHex,
		CertifiedBy:                 actor.Email,
		CertifiedAt:                 time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableApostolicoGiancarloProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.ApostolicoGiancarloProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "apostolicogiancarlo_proof", rec.ProofID, "apostolicogiancarlo.certify", "allow",
		fmt.Sprintf("ApostolicoGiancarlo(1986) %s (%s) verdict=%s comps=%d memSkipped=%d host_agent=%v",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalByteComparisons, rec.TotalMemorizedBytesSkipped, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgApostolicoGiancarloProofs lists Apostolico-Giancarlo (1986) proofs newest-first.
func (s *Service) ListOrgApostolicoGiancarloProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.ApostolicoGiancarloProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "apostolicogiancarlo.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ApostolicoGiancarloProofRecord](ctx, s.Core.DB, domain.TableApostolicoGiancarloProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (526th): Padberg-Rao (1982) Minimum T-Odd Cutset (/networking + HostAgent)
// ============================================================================

// RunPadbergRaoInput configures a Padberg-Rao (1982) minimum T-odd cutset run.
type RunPadbergRaoInput struct {
	OrgID        string `json:"org_id"`
	ServerID     string `json:"server_id,omitempty"`
	TopologyName string `json:"topology_name"`
	Preset       string `json:"preset"`
}

// RunOrgPadbergRaoCertify executes Padberg-Rao (1982) T-odd cutset certification co-verified on HostAgent.
func (s *Service) RunOrgPadbergRaoCertify(ctx context.Context, actor *domain.User, in RunPadbergRaoInput) (domain.PadbergRaoProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "padbergrao.certify")
	if err != nil {
		return domain.PadbergRaoProofRecord{}, err
	}

	spec := padbergrao.PresetPadbergRaoSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TopologyName))
	var rep *padbergrao.PadbergRaoReport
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
			var hResp agent.CertifyHostPadbergRaoResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostPadbergRao", agent.CertifyHostPadbergRaoReq{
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
		localRep, cErr := padbergrao.CertifyPadbergRao(spec)
		if cErr != nil {
			return domain.PadbergRaoProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	cross := make([]domain.PadbergRaoCrossingItem, len(rep.CrossingCutLinks))
	for i, cl := range rep.CrossingCutLinks {
		cross[i] = domain.PadbergRaoCrossingItem{
			NodeU:        cl.NodeU,
			NodeV:        cl.NodeV,
			CapacityGbps: cl.CapacityGbps,
		}
	}
	ghEdges := make([]domain.PadbergRaoCutTreeItem, len(rep.GomoryHuTreeEdges))
	for i, ge := range rep.GomoryHuTreeEdges {
		ghEdges[i] = domain.PadbergRaoCutTreeItem{
			NodeS:                 ge.NodeS,
			ParentNodeP:           ge.ParentNodeP,
			TreeCutCapacityGbps:   ge.TreeCutCapacityGbps,
			GraphCutVerifiedGbps:  ge.GraphCutVerifiedGbps,
			SubtreeTerminalsCount: ge.SubtreeTerminalsCount,
			IsOddTerminalCut:      ge.IsOddTerminalCut,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.PadbergRaoProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("pbr")[4:10],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		PrimitiveOrdinal:          rep.PrimitiveOrdinal,
		TopologyName:              rep.TopologyName,
		Preset:                    rep.Preset,
		VerticesCount:             rep.VerticesCount,
		UndirectedEdgesCount:      rep.UndirectedEdgesCount,
		TerminalsTCount:           rep.TerminalsTCount,
		MaxFlowCallsUsed:          rep.MaxFlowCallsUsed,
		OddTreeCutsCount:          rep.OddTreeCutsCount,
		GlobalAnyMinCutGbps:       rep.GlobalAnyMinCutGbps,
		PadbergRaoOddMinCutGbps:   rep.PadbergRaoOddMinCutGbps,
		MinOddCutTargetGbps:       rep.MinOddCutTargetGbps,
		OddSideTerminalsCount:     rep.OddSideTerminalsCount,
		PartitionOddSideA:         rep.PartitionOddSideA,
		PartitionOddSideB:         rep.PartitionOddSideB,
		CrossingCutLinks:          cross,
		GomoryHuTreeEdges:         ghEdges,
		RiskUtilizationPct:        rep.RiskUtilizationPct,
		ClampedRiskRingPct:        rep.ClampedRiskRingPct,
		ClampedAssurancePct:       clampPctInt(rep.AssuranceScorePct),
		EvenTerminalSetValidOK:    rep.EvenTerminalSetValidOK,
		GomoryHuTreeCutsExactOK:   rep.GomoryHuTreeCutsExactOK,
		OddCutParityAndCapacityOK: rep.OddCutParityAndCapacityOK,
		ExhaustiveOracleExactOK:   rep.ExhaustiveOracleExactOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		Verdict:                   rep.Verdict,
		GatePadbergRaoSafe:        rep.GatePadbergRaoSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		CertifiedBy:               actor.Email,
		CertifiedAt:               time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TablePadbergRaoProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.PadbergRaoProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "padbergrao_proof", rec.ProofID, "padbergrao.certify", "allow",
		fmt.Sprintf("PadbergRao(1982) %s (%s) verdict=%s oddCut=%dGbps anyCut=%dGbps host_agent=%v",
			rec.TopologyName, rec.Preset, rec.Verdict, rec.PadbergRaoOddMinCutGbps, rec.GlobalAnyMinCutGbps, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgPadbergRaoProofs lists Padberg-Rao (1982) minimum T-odd cutset proofs newest-first.
func (s *Service) ListOrgPadbergRaoProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.PadbergRaoProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "padbergrao.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.PadbergRaoProofRecord](ctx, s.Core.DB, domain.TablePadbergRaoProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (527th): Karp-Miller-Rosenberg (1972) Doubling Motif Detector (/observability)
// ============================================================================

// RunKMRInput configures a Karp-Miller-Rosenberg (1972) repeated-motif scan.
type RunKMRInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgKMRScan executes Karp-Miller-Rosenberg (1972) O(N log N) repeated-motif detection.
func (s *Service) RunOrgKMRScan(ctx context.Context, actor *domain.User, in RunKMRInput) (domain.KarpMillerRosenbergScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "karpmillerrosenberg.scan")
	if err != nil {
		return domain.KarpMillerRosenbergScanRecord{}, err
	}

	spec := karpmillerrosenberg.PresetKarpMillerRosenbergSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := karpmillerrosenberg.ScanKarpMillerRosenberg(spec)
	if err != nil {
		return domain.KarpMillerRosenbergScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	streams := make([]domain.KMRStreamRecordItem, len(rep.StreamAudits))
	for i, sa := range rep.StreamAudits {
		streams[i] = domain.KMRStreamRecordItem{
			StreamID:               sa.StreamID,
			LengthN:                sa.LengthN,
			Severity:               sa.Severity,
			DoublingLevelsCount:    sa.DoublingLevelsCount,
			MaxRepeatedMotifLen:    sa.MaxRepeatedMotifLen,
			MaxRepeatedMotifSample: sa.MaxRepeatedMotifSample,
			MaxMotifOccurrences:    sa.MaxMotifOccurrences,
			DistinctCharClasses:    sa.DistinctCharClasses,
			LivelockMotifTriggered: sa.LivelockMotifTriggered,
			EquivalenceBijectionOK: sa.EquivalenceBijectionOK,
			BruteForceOracleOK:     sa.BruteForceOracleOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.KarpMillerRosenbergScanRecord{
		ScanID:                      rep.ScanID + "_" + genID("kmr")[4:10],
		OrgID:                       org.OrgID,
		PrimitiveOrdinal:            rep.PrimitiveOrdinal,
		ScannerName:                 rep.ScannerName,
		Preset:                      rep.Preset,
		StreamsCount:                rep.StreamsCount,
		TotalTraceBytesN:            rep.TotalTraceBytesN,
		TotalDoublingLevelsBuilt:    rep.TotalDoublingLevelsBuilt,
		MaxRepeatedMotifObservedLen: rep.MaxRepeatedMotifObservedLen,
		TriggeredMotifsCount:        rep.TriggeredMotifsCount,
		WarnMotifsCount:             rep.WarnMotifsCount,
		CriticalMotifsCount:         rep.CriticalMotifsCount,
		WeightedAnomalyScore:        rep.WeightedAnomalyScore,
		AnomalyScoreCap:             rep.AnomalyScoreCap,
		ScoreUtilizationPct:         rep.ScoreUtilizationPct,
		ClampedScoreRingPct:         rep.ClampedScoreRingPct,
		ClampedHealthPct:            clampPctInt(rep.HealthScorePct),
		DoublingEquivalenceProvenOK: rep.DoublingEquivalenceProvenOK,
		BruteForceOracleExactOK:     rep.BruteForceOracleExactOK,
		HealthScorePct:              rep.HealthScorePct,
		Diagnostic:                  rep.Diagnostic,
		StreamAudits:                streams,
		Verdict:                     rep.Verdict,
		GateKMRSafe:                 rep.GateKMRSafe,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		ProofHeadHex:                headHex,
		ProofTailHex:                tailHex,
		ScannedBy:                   actor.Email,
		ScannedAt:                   time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableKMRScans, rec.ScanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.KarpMillerRosenbergScanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "kmr_scan", rec.ScanID, "karpmillerrosenberg.scan", "allow",
		fmt.Sprintf("KMR(1972) %s (%s) verdict=%s maxMotif=%d levels=%d",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.MaxRepeatedMotifObservedLen, rec.TotalDoublingLevelsBuilt))
	return rec, nil
}

// ListOrgKMRScans lists Karp-Miller-Rosenberg (1972) repeated-motif scans newest-first.
func (s *Service) ListOrgKMRScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.KarpMillerRosenbergScanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "karpmillerrosenberg.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.KarpMillerRosenbergScanRecord](ctx, s.Core.DB, domain.TableKMRScans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (528th): Levin (1973) Remainder-Weighted u-Transform (/billing)
// ============================================================================

// RunLevinUInput configures a Levin (1973) u-transformation FinOps plan.
type RunLevinUInput struct {
	OrgID       string `json:"org_id"`
	PlannerName string `json:"planner_name"`
	Preset      string `json:"preset"`
}

// RunOrgLevinUSolve executes Levin (1973) u-transformation logarithmic SLA tail settlement.
func (s *Service) RunOrgLevinUSolve(ctx context.Context, actor *domain.User, in RunLevinUInput) (domain.LevinUPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "levinu.solve")
	if err != nil {
		return domain.LevinUPlanRecord{}, err
	}

	spec := levinu.PresetLevinUSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PlannerName))
	rep, err := levinu.SolveLevinU(spec)
	if err != nil {
		return domain.LevinUPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	series := make([]domain.LevinUSeriesRecordItem, len(rep.SeriesAudits))
	for i, sa := range rep.SeriesAudits {
		series[i] = domain.LevinUSeriesRecordItem{
			SeriesName:                sa.SeriesName,
			TermsCountM:               sa.TermsCountM,
			SelectedOrderK:            sa.SelectedOrderK,
			RawLastPartialSumUSD:      sa.RawLastPartialSumUSD,
			AitkenDelta2SpendUSD:      sa.AitkenDelta2SpendUSD,
			LevinUExtrapolatedUSD:     sa.LevinUExtrapolatedUSD,
			ExactLimitSpendUSD:        sa.ExactLimitSpendUSD,
			RawTailAbsErr:             sa.RawTailAbsErr,
			AitkenAbsErr:              sa.AitkenAbsErr,
			LevinUAbsErr:              sa.LevinUAbsErr,
			GainOverRawRatio:          sa.GainOverRawRatio,
			GainOverAitkenRatio:       sa.GainOverAitkenRatio,
			ClampedSpendSharePct:      sa.ClampedSpendSharePct,
			PartitionOfUnityWeightsOK: sa.PartitionOfUnityWeightsOK,
			OutperformsAitkenAndRawOK: sa.OutperformsAitkenAndRawOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.LevinUPlanRecord{
		PlanID:                     rep.PlanID + "_" + genID("lvu")[4:10],
		OrgID:                      org.OrgID,
		PrimitiveOrdinal:           rep.PrimitiveOrdinal,
		PlannerName:                rep.PlannerName,
		Preset:                     rep.Preset,
		BetaShift:                  rep.BetaShift,
		SeriesCount:                rep.SeriesCount,
		TotalPartialTermsUsed:      rep.TotalPartialTermsUsed,
		TotalRawLastPartialUSD:     rep.TotalRawLastPartialUSD,
		TotalLevinUExtrapolatedUSD: rep.TotalLevinUExtrapolatedUSD,
		WindowBudgetCapUSD:         rep.WindowBudgetCapUSD,
		MaxRawTailAbsErr:           rep.MaxRawTailAbsErr,
		MaxAitkenAbsErr:            rep.MaxAitkenAbsErr,
		MaxLevinUAbsErr:            rep.MaxLevinUAbsErr,
		MinGainOverAitkenRatio:     rep.MinGainOverAitkenRatio,
		SpendUtilizationPct:        rep.SpendUtilizationPct,
		ClampedSpendRingPct:        rep.ClampedSpendRingPct,
		ClampedAssurancePct:        clampPctInt(rep.AssuranceScorePct),
		PartitionOfUnityVerifiedOK: rep.PartitionOfUnityVerifiedOK,
		LevinOutperformsAitkenOK:   rep.LevinOutperformsAitkenOK,
		AssuranceScorePct:          rep.AssuranceScorePct,
		Diagnostic:                 rep.Diagnostic,
		SeriesAudits:               series,
		Verdict:                    rep.Verdict,
		GateLevinUSafe:             rep.GateLevinUSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		SolvedBy:                   actor.Email,
		SolvedAt:                   time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableLevinUPlans, rec.PlanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.LevinUPlanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "levinu_plan", rec.PlanID, "levinu.solve", "allow",
		fmt.Sprintf("LevinU(1973) %s (%s) verdict=%s levin=$%.2f/$%.2f (raw=$%.2f)",
			rec.PlannerName, rec.Preset, rec.Verdict, rec.TotalLevinUExtrapolatedUSD, rec.WindowBudgetCapUSD, rec.TotalRawLastPartialUSD))
	return rec, nil
}

// ListOrgLevinUPlans lists Levin (1973) u-transformation plans newest-first.
func (s *Service) ListOrgLevinUPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.LevinUPlanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "levinu.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.LevinUPlanRecord](ctx, s.Core.DB, domain.TableLevinUPlans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
