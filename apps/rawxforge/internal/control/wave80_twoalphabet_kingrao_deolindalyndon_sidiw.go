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
	"github.com/ericsonweah/rawgo/primitives/deolindalyndon"
	"github.com/ericsonweah/rawgo/primitives/kingrao"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/sidiw"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/twoalphabet"
)

// ============================================================================
// Pillar 1 (541st): Two-Alphabet Constant-Space Critical-Factorization Scanner (/servers + HostAgent)
// ============================================================================

// RunTwoAlphabetInput configures a Two-Alphabet (541st) host seccomp/LSM certification run.
type RunTwoAlphabetInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgTwoAlphabetCertify executes Two-Alphabet (541st) co-verified on HostAgent.
func (s *Service) RunOrgTwoAlphabetCertify(ctx context.Context, actor *domain.User, in RunTwoAlphabetInput) (domain.TwoAlphabetProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "twoalphabet.certify")
	if err != nil {
		return domain.TwoAlphabetProofRecord{}, err
	}

	spec := twoalphabet.PresetTwoAlphabetSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	var rep *twoalphabet.TwoAlphabetReport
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
			var hResp agent.CertifyHostTwoAlphabetResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostTwoAlphabet", agent.CertifyHostTwoAlphabetReq{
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
		localRep, cErr := twoalphabet.CertifyTwoAlphabet(spec)
		if cErr != nil {
			return domain.TwoAlphabetProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	stats := make([]domain.TwoAlphabetRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		stats[i] = domain.TwoAlphabetRuleRecordItem{
			SigID:                        rs.SigID,
			Pattern:                      rs.Pattern,
			PatternLenM:                  rs.PatternLenM,
			Severity:                     rs.Severity,
			CritSplitEll:                 rs.CritSplitEll,
			ShiftPeriodPer:               rs.ShiftPeriodPer,
			ExactPeriodicity:             rs.ExactPeriodicity,
			AlignmentsVisited:            rs.AlignmentsVisited,
			PrefixMemorySkips:            rs.PrefixMemorySkips,
			ByteComparisons:              rs.ByteComparisons,
			MatchesFound:                 rs.MatchesFound,
			LinearTwoNBoundOK:            rs.LinearTwoNBoundOK,
			CriticalFactorizationValidOK: rs.CriticalFactorizationValidOK,
			OracleExactOK:                rs.OracleExactOK,
			ComparisonsPerByte:           rs.ComparisonsPerByte,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.TwoAlphabetProofRecord{
		ProofID:                       rep.ProofID + "_" + genID("twa")[4:10],
		OrgID:                         org.OrgID,
		ServerID:                      serverID,
		PrimitiveOrdinal:              rep.PrimitiveOrdinal,
		ScannerName:                   rep.ScannerName,
		Preset:                        rep.Preset,
		SignaturesCount:               rep.SignaturesCount,
		StreamBytesN:                  rep.StreamBytesN,
		TotalAlignmentsVisited:        rep.TotalAlignmentsVisited,
		TotalPrefixMemorySkips:        rep.TotalPrefixMemorySkips,
		TotalByteComparisons:          rep.TotalByteComparisons,
		MaxObservedCompsPerByte:       rep.MaxObservedCompsPerByte,
		TotalMatchesFound:             rep.TotalMatchesFound,
		WarnMatchesCount:              rep.WarnMatchesCount,
		CriticalMatchesCount:          rep.CriticalMatchesCount,
		WeightedRiskScore:             rep.WeightedRiskScore,
		RiskCap:                       rep.RiskCap,
		RiskUtilizationPct:            rep.RiskUtilizationPct,
		ClampedRiskRingPct:            rep.ClampedRiskRingPct,
		ClampedAssurancePct:           clampPctInt(float64(rep.AssuranceScorePct)),
		LinearTwoNBoundProvenOK:       rep.LinearTwoNBoundProvenOK,
		CriticalFactorizationProvenOK: rep.CriticalFactorizationProvenOK,
		BruteForceOracleExactOK:       rep.BruteForceOracleExactOK,
		AssuranceScorePct:             rep.AssuranceScorePct,
		HostAgentVerified:             hostVerified,
		Diagnostic:                    rep.Diagnostic,
		RuleStats:                     stats,
		Verdict:                       rep.Verdict,
		GateTwoAlphabetSafe:           rep.GateTwoAlphabetSafe,
		ProofDigestSHA256:             rep.ProofDigestSHA256,
		ProofHeadHex:                  headHex,
		ProofTailHex:                  tailHex,
		CertifiedBy:                   actor.Email,
		CertifiedAt:                   time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableTwoAlphabetProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.TwoAlphabetProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "twoalphabet_proof", rec.ProofID, "twoalphabet.certify", "allow",
		fmt.Sprintf("TwoAlphabet(541st) %s (%s) verdict=%s comps=%d maxRatio=%.3f host_agent=%v",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalByteComparisons, rec.MaxObservedCompsPerByte, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgTwoAlphabetProofs lists Two-Alphabet (541st) proofs newest-first.
func (s *Service) ListOrgTwoAlphabetProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.TwoAlphabetProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "twoalphabet.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.TwoAlphabetProofRecord](ctx, s.Core.DB, domain.TableTwoAlphabetProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (542nd): King-Rao-Tarjan (1994) Designated-Edge Game Max-Flow / Min-Cut (/networking + HostAgent)
// ============================================================================

// RunKingRaoInput configures a King-Rao-Tarjan (542nd) network certification run.
type RunKingRaoInput struct {
	OrgID        string `json:"org_id"`
	ServerID     string `json:"server_id,omitempty"`
	TopologyName string `json:"topology_name"`
	Preset       string `json:"preset"`
}

// RunOrgKingRaoCertify executes King-Rao-Tarjan (542nd) co-verified on HostAgent.
func (s *Service) RunOrgKingRaoCertify(ctx context.Context, actor *domain.User, in RunKingRaoInput) (domain.KingRaoProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "kingrao.certify")
	if err != nil {
		return domain.KingRaoProofRecord{}, err
	}

	spec := kingrao.PresetKingRaoSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TopologyName))
	var rep *kingrao.KingRaoReport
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
			var hResp agent.CertifyHostKingRaoResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostKingRao", agent.CertifyHostKingRaoReq{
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
		localRep, cErr := kingrao.CertifyKingRao(spec)
		if cErr != nil {
			return domain.KingRaoProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	cross := make([]domain.KingRaoCrossingRecordItem, len(rep.SaturatedCrossingArcs))
	for i, ca := range rep.SaturatedCrossingArcs {
		cross[i] = domain.KingRaoCrossingRecordItem{
			FromNode:     ca.FromNode,
			ToNode:       ca.ToNode,
			CapacityGbps: ca.CapacityGbps,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.KingRaoProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("krg")[4:10],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		PrimitiveOrdinal:          rep.PrimitiveOrdinal,
		TopologyName:              rep.TopologyName,
		Preset:                    rep.Preset,
		SourceNode:                rep.SourceNode,
		SinkNode:                  rep.SinkNode,
		VerticesCount:             rep.VerticesCount,
		DirectedEdgesCount:        rep.DirectedEdgesCount,
		BlockingPhasesCount:       rep.BlockingPhasesCount,
		DesignatedEdgesAssigned:   rep.DesignatedEdgesAssigned,
		SaturatedDesignatedArcs:   rep.SaturatedDesignatedArcs,
		DeadVertexPruningsCount:   rep.DeadVertexPruningsCount,
		AugmentingPathsPushed:     rep.AugmentingPathsPushed,
		KingRaoMaxFlowGbps:        rep.KingRaoMaxFlowGbps,
		CertifiedMinCutGbps:       rep.CertifiedMinCutGbps,
		EdmondsKarpOracleFlowGbps: rep.EdmondsKarpOracleFlowGbps,
		MinCutTargetGbps:          rep.MinCutTargetGbps,
		PartitionSourceSideS:      rep.PartitionSourceSideS,
		PartitionSinkSideT:        rep.PartitionSinkSideT,
		SaturatedCrossingArcs:     cross,
		RiskUtilizationPct:        rep.RiskUtilizationPct,
		ClampedRiskRingPct:        rep.ClampedRiskRingPct,
		ClampedAssurancePct:       clampPctInt(float64(rep.AssuranceScorePct)),
		MaxFlowEqualsMinCutOK:     rep.MaxFlowEqualsMinCutOK,
		FlowConservationValidOK:   rep.FlowConservationValidOK,
		EdmondsKarpExactMatchOK:   rep.EdmondsKarpExactMatchOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		Verdict:                   rep.Verdict,
		GateKingRaoSafe:           rep.GateKingRaoSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		CertifiedBy:               actor.Email,
		CertifiedAt:               time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableKingRaoProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.KingRaoProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "kingrao_proof", rec.ProofID, "kingrao.certify", "allow",
		fmt.Sprintf("KingRao(542nd) %s (%s) verdict=%s minCut=%dGbps designated=%d host_agent=%v",
			rec.TopologyName, rec.Preset, rec.Verdict, rec.CertifiedMinCutGbps, rec.DesignatedEdgesAssigned, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgKingRaoProofs lists King-Rao-Tarjan (542nd) proofs newest-first.
func (s *Service) ListOrgKingRaoProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.KingRaoProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "kingrao.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.KingRaoProofRecord](ctx, s.Core.DB, domain.TableKingRaoProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (543rd): Deolinda-Lyndon CFL, Standard Right Split & Runs (/observability)
// ============================================================================

// RunDeolindaLyndonInput configures a Deolinda-Lyndon (543rd) structural scan.
type RunDeolindaLyndonInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgDeolindaLyndonScan executes Deolinda-Lyndon (543rd) CFL & Lyndon-tree run analysis.
func (s *Service) RunOrgDeolindaLyndonScan(ctx context.Context, actor *domain.User, in RunDeolindaLyndonInput) (domain.DeolindaLyndonScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "deolindalyndon.scan")
	if err != nil {
		return domain.DeolindaLyndonScanRecord{}, err
	}

	spec := deolindalyndon.PresetDeolindaLyndonSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := deolindalyndon.ScanDeolindaLyndon(spec)
	if err != nil {
		return domain.DeolindaLyndonScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	streams := make([]domain.DeolindaLyndonStreamRecordItem, len(rep.StreamAudits))
	for i, sa := range rep.StreamAudits {
		streams[i] = domain.DeolindaLyndonStreamRecordItem{
			StreamID:                  sa.StreamID,
			LengthN:                   sa.LengthN,
			Severity:                  sa.Severity,
			CFLFactorsCount:           sa.CFLFactorsCount,
			LyndonTreeNodesCount:      sa.LyndonTreeNodesCount,
			StandardRightSplitsCount:  sa.StandardRightSplitsCount,
			MaximalRunsCount:          sa.MaximalRunsCount,
			MaxRunExponent:            sa.MaxRunExponent,
			CFLFactorizationValidOK:   sa.CFLFactorizationValidOK,
			StandardRightSplitValidOK: sa.StandardRightSplitValidOK,
			RunsLessThanNOK:           sa.RunsLessThanNOK,
			RunCascadeTriggered:       sa.RunCascadeTriggered,
			BruteForceOracleExactOK:   sa.BruteForceOracleExactOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.DeolindaLyndonScanRecord{
		ScanID:                     rep.ScanID + "_" + genID("dln")[4:10],
		OrgID:                      org.OrgID,
		PrimitiveOrdinal:           rep.PrimitiveOrdinal,
		ScannerName:                rep.ScannerName,
		Preset:                     rep.Preset,
		StreamsCount:               rep.StreamsCount,
		TotalTraceBytesN:           rep.TotalTraceBytesN,
		TotalCFLFactorsCount:       rep.TotalCFLFactorsCount,
		TotalLyndonTreeNodesCount:  rep.TotalLyndonTreeNodesCount,
		TotalMaximalRunsCount:      rep.TotalMaximalRunsCount,
		MaxObservedRunExponent:     rep.MaxObservedRunExponent,
		TriggeredCascadeStreams:    rep.TriggeredCascadeStreams,
		WarnStreamsCount:           rep.WarnStreamsCount,
		CriticalStreamsCount:       rep.CriticalStreamsCount,
		WeightedAnomalyScore:       rep.WeightedAnomalyScore,
		AnomalyScoreCap:            rep.AnomalyScoreCap,
		ScoreUtilizationPct:        rep.ScoreUtilizationPct,
		ClampedScoreRingPct:        rep.ClampedScoreRingPct,
		ClampedHealthPct:           clampPctInt(float64(rep.HealthScorePct)),
		CFLTheoremProvenOK:         rep.CFLTheoremProvenOK,
		StandardRightSplitProvenOK: rep.StandardRightSplitProvenOK,
		RunsTheoremLessThanNOK:     rep.RunsTheoremLessThanNOK,
		BruteForceOracleExactOK:    rep.BruteForceOracleExactOK,
		HealthScorePct:             rep.HealthScorePct,
		Diagnostic:                 rep.Diagnostic,
		StreamAudits:               streams,
		Verdict:                    rep.Verdict,
		GateDeolindaLyndonSafe:     rep.GateDeolindaLyndonSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		ScannedBy:                  actor.Email,
		ScannedAt:                  time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableDeolindaLyndonScans, rec.ScanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.DeolindaLyndonScanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "deolindalyndon_scan", rec.ScanID, "deolindalyndon.scan", "allow",
		fmt.Sprintf("DeolindaLyndon(543rd) %s (%s) verdict=%s cfl=%d runs=%d",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalCFLFactorsCount, rec.TotalMaximalRunsCount))
	return rec, nil
}

// ListOrgDeolindaLyndonScans lists Deolinda-Lyndon (543rd) scans newest-first.
func (s *Service) ListOrgDeolindaLyndonScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.DeolindaLyndonScanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "deolindalyndon.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.DeolindaLyndonScanRecord](ctx, s.Core.DB, domain.TableDeolindaLyndonScans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (544th): Sidi (1981/2003) Generalized Richardson W-Algorithm (/billing)
// ============================================================================

// RunSidiWInput configures a Sidi W-Algorithm (544th) FinOps extrapolation plan.
type RunSidiWInput struct {
	OrgID       string `json:"org_id"`
	PlannerName string `json:"planner_name"`
	Preset      string `json:"preset"`
}

// RunOrgSidiWSolve executes Sidi's W-Algorithm (544th) asymptotic FinOps horizon solver.
func (s *Service) RunOrgSidiWSolve(ctx context.Context, actor *domain.User, in RunSidiWInput) (domain.SidiWPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "sidiw.solve")
	if err != nil {
		return domain.SidiWPlanRecord{}, err
	}

	spec := sidiw.PresetSidiWSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PlannerName))
	rep, err := sidiw.SolveSidiW(spec)
	if err != nil {
		return domain.SidiWPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	series := make([]domain.SidiWSeriesRecordItem, len(rep.SeriesAudits))
	for i, sa := range rep.SeriesAudits {
		series[i] = domain.SidiWSeriesRecordItem{
			SeriesName:                sa.SeriesName,
			RemainderKind:             sa.RemainderKind,
			TermsCountM:               sa.TermsCountM,
			SelectedOrderK:            sa.SelectedOrderK,
			RawLastPartialSumUSD:      sa.RawLastPartialSumUSD,
			AitkenDelta2SumUSD:        sa.AitkenDelta2SumUSD,
			SidiWAcceleratedUSD:       sa.SidiWAcceleratedUSD,
			ExactLimitUSD:             sa.ExactLimitUSD,
			RawTailAbsErr:             sa.RawTailAbsErr,
			AitkenAbsErr:              sa.AitkenAbsErr,
			SidiWAbsErr:               sa.SidiWAbsErr,
			GainOverRawRatio:          sa.GainOverRawRatio,
			GainOverAitkenRatio:       sa.GainOverAitkenRatio,
			ClampedSpendSharePct:      sa.ClampedSpendSharePct,
			PartitionOfUnityWeightsOK: sa.PartitionOfUnityWeightsOK,
			OutperformsAitkenAndRawOK: sa.OutperformsAitkenAndRawOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.SidiWPlanRecord{
		PlanID:                    rep.PlanID + "_" + genID("sdw")[4:10],
		OrgID:                     org.OrgID,
		PrimitiveOrdinal:          rep.PrimitiveOrdinal,
		PlannerName:               rep.PlannerName,
		Preset:                    rep.Preset,
		BetaShift:                 rep.BetaShift,
		SeriesCount:               rep.SeriesCount,
		TotalPartialSumsEvaluated: rep.TotalPartialSumsEvaluated,
		TotalRawLastPartialUSD:    rep.TotalRawLastPartialUSD,
		TotalSidiWAcceleratedUSD:  rep.TotalSidiWAcceleratedUSD,
		WindowBudgetCapUSD:        rep.WindowBudgetCapUSD,
		MaxRawTailAbsErr:          rep.MaxRawTailAbsErr,
		MaxAitkenAbsErr:           rep.MaxAitkenAbsErr,
		MaxSidiWAbsErr:            rep.MaxSidiWAbsErr,
		MinGainOverAitkenRatio:    rep.MinGainOverAitkenRatio,
		SpendUtilizationPct:       rep.SpendUtilizationPct,
		ClampedSpendRingPct:       rep.ClampedSpendRingPct,
		ClampedAssurancePct:       clampPctInt(float64(rep.AssuranceScorePct)),
		PartitionOfUnityProvenOK:  rep.PartitionOfUnityProvenOK,
		SidiWOutperformsAitkenOK:  rep.SidiWOutperformsAitkenOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		Diagnostic:                rep.Diagnostic,
		SeriesAudits:              series,
		Verdict:                   rep.Verdict,
		GateSidiWSafe:             rep.GateSidiWSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		SolvedBy:                  actor.Email,
		SolvedAt:                  time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSidiWPlans, rec.PlanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.SidiWPlanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "sidiw_plan", rec.PlanID, "sidiw.solve", "allow",
		fmt.Sprintf("SidiW(544th) %s (%s) verdict=%s wAccel=$%.2f/$%.2f raw=$%.2f",
			rec.PlannerName, rec.Preset, rec.Verdict, rec.TotalSidiWAcceleratedUSD, rec.WindowBudgetCapUSD, rec.TotalRawLastPartialUSD))
	return rec, nil
}

// ListOrgSidiWPlans lists Sidi W-Algorithm (544th) plans newest-first.
func (s *Service) ListOrgSidiWPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.SidiWPlanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "sidiw.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.SidiWPlanRecord](ctx, s.Core.DB, domain.TableSidiWPlans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
