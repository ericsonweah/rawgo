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
	"github.com/ericsonweah/rawgo/primitives/breslauercolussimignosi"
	"github.com/ericsonweah/rawgo/primitives/goldbergrao"
	"github.com/ericsonweah/rawgo/primitives/gusfieldtandem"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/weniger"
)

// ============================================================================
// Pillar 1 (529th): Breslauer-Colussi-Mignosi (1998) O(1)-Space Scanner (/servers + HostAgent)
// ============================================================================

// RunBCMInput configures a Breslauer-Colussi-Mignosi (1998) certification run.
type RunBCMInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgBCMCertify executes Breslauer-Colussi-Mignosi (1998) co-verified on HostAgent.
func (s *Service) RunOrgBCMCertify(ctx context.Context, actor *domain.User, in RunBCMInput) (domain.BreslauerColussiMignosiProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "breslauercolussimignosi.certify")
	if err != nil {
		return domain.BreslauerColussiMignosiProofRecord{}, err
	}

	spec := breslauercolussimignosi.PresetBreslauerColussiMignosiSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	var rep *breslauercolussimignosi.BreslauerColussiMignosiReport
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
			var hResp agent.CertifyHostBreslauerColussiMignosiResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostBreslauerColussiMignosi", agent.CertifyHostBreslauerColussiMignosiReq{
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
		localRep, cErr := breslauercolussimignosi.CertifyBreslauerColussiMignosi(spec)
		if cErr != nil {
			return domain.BreslauerColussiMignosiProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	stats := make([]domain.BCMRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		stats[i] = domain.BCMRuleRecordItem{
			SigID:                      rs.SigID,
			Pattern:                    rs.Pattern,
			PatternLenM:                rs.PatternLenM,
			Severity:                   rs.Severity,
			CriticalSplitEll:           rs.CriticalSplitEll,
			PeriodP:                    rs.PeriodP,
			IsPeriodicExact:            rs.IsPeriodicExact,
			ConstantSpaceRegisters:     rs.ConstantSpaceRegisters,
			AlignmentsVisited:          rs.AlignmentsVisited,
			MemoryPrefixSkips:          rs.MemoryPrefixSkips,
			ByteComparisons:            rs.ByteComparisons,
			MaxSingleStepDelay:         rs.MaxSingleStepDelay,
			FibonacciDelayCap:          rs.FibonacciDelayCap,
			MatchesFound:               rs.MatchesFound,
			LinearBound2NOK:            rs.LinearBound2NOK,
			CriticalFactorizationValid: rs.CriticalFactorizationValid,
			OracleExactOK:              rs.OracleExactOK,
			ComparisonsPerByte:         rs.ComparisonsPerByte,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.BreslauerColussiMignosiProofRecord{
		ProofID:                         rep.ProofID + "_" + genID("bcm")[4:10],
		OrgID:                           org.OrgID,
		ServerID:                        serverID,
		PrimitiveOrdinal:                rep.PrimitiveOrdinal,
		ScannerName:                     rep.ScannerName,
		Preset:                          rep.Preset,
		SignaturesCount:                 rep.SignaturesCount,
		StreamBytesN:                    rep.StreamBytesN,
		ConstantWorkingRegisters:        rep.ConstantWorkingRegisters,
		AuxHeapBytesAllocated:           rep.AuxHeapBytesAllocated,
		TotalAlignmentsVisited:          rep.TotalAlignmentsVisited,
		TotalMemoryPrefixSkips:          rep.TotalMemoryPrefixSkips,
		TotalByteComparisons:            rep.TotalByteComparisons,
		MaxObservedDelaySteps:           rep.MaxObservedDelaySteps,
		TotalMatchesFound:               rep.TotalMatchesFound,
		WarnMatchesCount:                rep.WarnMatchesCount,
		CriticalMatchesCount:            rep.CriticalMatchesCount,
		WeightedRiskScore:               rep.WeightedRiskScore,
		RiskCap:                         rep.RiskCap,
		RiskUtilizationPct:              rep.RiskUtilizationPct,
		ClampedRiskRingPct:              rep.ClampedRiskRingPct,
		ClampedAssurancePct:             clampPctInt(rep.AssuranceScorePct),
		LinearWorstCase2NOK:             rep.LinearWorstCase2NOK,
		ConstantExtraSpaceVerifiedOK:    rep.ConstantExtraSpaceVerifiedOK,
		CriticalFactorizationProvenOK:   rep.CriticalFactorizationProvenOK,
		BruteForceOracleExactOK:         rep.BruteForceOracleExactOK,
		AssuranceScorePct:               rep.AssuranceScorePct,
		HostAgentVerified:               hostVerified,
		Diagnostic:                      rep.Diagnostic,
		RuleStats:                       stats,
		Verdict:                         rep.Verdict,
		GateBreslauerColussiMignosiSafe: rep.GateBreslauerColussiMignosiSafe,
		ProofDigestSHA256:               rep.ProofDigestSHA256,
		ProofHeadHex:                    headHex,
		ProofTailHex:                    tailHex,
		CertifiedBy:                     actor.Email,
		CertifiedAt:                     time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBCMProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.BreslauerColussiMignosiProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "bcm_proof", rec.ProofID, "breslauercolussimignosi.certify", "allow",
		fmt.Sprintf("BCM(1998) %s (%s) verdict=%s comps=%d regs=%d host_agent=%v",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalByteComparisons, rec.ConstantWorkingRegisters, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgBCMProofs lists Breslauer-Colussi-Mignosi (1998) proofs newest-first.
func (s *Service) ListOrgBCMProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.BreslauerColussiMignosiProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "breslauercolussimignosi.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BreslauerColussiMignosiProofRecord](ctx, s.Core.DB, domain.TableBCMProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (530th Milestone!): Goldberg-Rao (1998) Binary-Length Max-Flow/Min-Cut (/networking + HostAgent)
// ============================================================================

// RunGoldbergRaoInput configures a Goldberg-Rao (1998) 530th-milestone run.
type RunGoldbergRaoInput struct {
	OrgID        string `json:"org_id"`
	ServerID     string `json:"server_id,omitempty"`
	TopologyName string `json:"topology_name"`
	Preset       string `json:"preset"`
}

// RunOrgGoldbergRaoCertify executes Goldberg-Rao (1998) binary-length certification co-verified on HostAgent.
func (s *Service) RunOrgGoldbergRaoCertify(ctx context.Context, actor *domain.User, in RunGoldbergRaoInput) (domain.GoldbergRaoProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "goldbergrao.certify")
	if err != nil {
		return domain.GoldbergRaoProofRecord{}, err
	}

	spec := goldbergrao.PresetGoldbergRaoSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TopologyName))
	var rep *goldbergrao.GoldbergRaoReport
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
			var hResp agent.CertifyHostGoldbergRaoResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostGoldbergRao", agent.CertifyHostGoldbergRaoReq{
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
		localRep, cErr := goldbergrao.CertifyGoldbergRao(spec)
		if cErr != nil {
			return domain.GoldbergRaoProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	cross := make([]domain.GoldbergRaoCrossingRecordItem, len(rep.SaturatedCrossingArcs))
	for i, ca := range rep.SaturatedCrossingArcs {
		cross[i] = domain.GoldbergRaoCrossingRecordItem{
			FromNode:     ca.FromNode,
			ToNode:       ca.ToNode,
			CapacityGbps: ca.CapacityGbps,
		}
	}
	phases := make([]domain.GoldbergRaoPhaseRecordItem, len(rep.PhaseAudits))
	for i, pa := range rep.PhaseAudits {
		phases[i] = domain.GoldbergRaoPhaseRecordItem{
			PhaseIndex:     pa.PhaseIndex,
			ResidualUpperF: pa.ResidualUpperF,
			ThresholdDelta: pa.ThresholdDelta,
			BinarySinkDist: pa.BinarySinkDist,
			ZeroLengthSCCs: pa.ZeroLengthSCCs,
			FlowPushedGbps: pa.FlowPushedGbps,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.GoldbergRaoProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("gbr")[4:10],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		PrimitiveOrdinal:          rep.PrimitiveOrdinal,
		TopologyName:              rep.TopologyName,
		Preset:                    rep.Preset,
		SourceNode:                rep.SourceNode,
		SinkNode:                  rep.SinkNode,
		VerticesCount:             rep.VerticesCount,
		DirectedEdgesCount:        rep.DirectedEdgesCount,
		LambdaBarrierParam:        rep.LambdaBarrierParam,
		BinaryLengthPhasesUsed:    rep.BinaryLengthPhasesUsed,
		ZeroLengthSCCContractions: rep.ZeroLengthSCCContractions,
		GoldbergRaoMaxFlowGbps:    rep.GoldbergRaoMaxFlowGbps,
		GoldbergRaoMinCutGbps:     rep.GoldbergRaoMinCutGbps,
		EdmondsKarpOracleFlowGbps: rep.EdmondsKarpOracleFlowGbps,
		MinCutTargetGbps:          rep.MinCutTargetGbps,
		PartitionSourceSideS:      rep.PartitionSourceSideS,
		PartitionSinkSideT:        rep.PartitionSinkSideT,
		SaturatedCrossingArcs:     cross,
		PhaseAudits:               phases,
		RiskUtilizationPct:        rep.RiskUtilizationPct,
		ClampedRiskRingPct:        rep.ClampedRiskRingPct,
		ClampedAssurancePct:       clampPctInt(rep.AssuranceScorePct),
		MaxFlowEqualsMinCutOK:     rep.MaxFlowEqualsMinCutOK,
		FlowConservationValidOK:   rep.FlowConservationValidOK,
		EdmondsKarpExactMatchOK:   rep.EdmondsKarpExactMatchOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		Verdict:                   rep.Verdict,
		GateGoldbergRaoSafe:       rep.GateGoldbergRaoSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		CertifiedBy:               actor.Email,
		CertifiedAt:               time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableGoldbergRaoProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.GoldbergRaoProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "goldbergrao_proof", rec.ProofID, "goldbergrao.certify", "allow",
		fmt.Sprintf("GoldbergRao(1998, 530th) %s (%s) verdict=%s minCut=%dGbps phases=%d host_agent=%v",
			rec.TopologyName, rec.Preset, rec.Verdict, rec.GoldbergRaoMinCutGbps, rec.BinaryLengthPhasesUsed, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgGoldbergRaoProofs lists Goldberg-Rao (1998) 530th-milestone proofs newest-first.
func (s *Service) ListOrgGoldbergRaoProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.GoldbergRaoProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "goldbergrao.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.GoldbergRaoProofRecord](ctx, s.Core.DB, domain.TableGoldbergRaoProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (531st): Gusfield-Stoye (2004) LZ Tandem-Repeat Vocabulary (/observability)
// ============================================================================

// RunGusfieldTandemInput configures a Gusfield-Stoye (2004) tandem-repeat vocabulary scan.
type RunGusfieldTandemInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgGusfieldTandemScan executes Gusfield-Stoye (2004) tandem-repeat vocabulary analysis.
func (s *Service) RunOrgGusfieldTandemScan(ctx context.Context, actor *domain.User, in RunGusfieldTandemInput) (domain.GusfieldTandemScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "gusfieldtandem.scan")
	if err != nil {
		return domain.GusfieldTandemScanRecord{}, err
	}

	spec := gusfieldtandem.PresetGusfieldTandemSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := gusfieldtandem.ScanGusfieldTandem(spec)
	if err != nil {
		return domain.GusfieldTandemScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	streams := make([]domain.GusfieldTandemStreamRecordItem, len(rep.StreamAudits))
	for i, sa := range rep.StreamAudits {
		streams[i] = domain.GusfieldTandemStreamRecordItem{
			StreamID:                  sa.StreamID,
			LengthN:                   sa.LengthN,
			Severity:                  sa.Severity,
			LZSFactorsCount:           sa.LZSFactorsCount,
			DistinctTandemVocabCount:  sa.DistinctTandemVocabCount,
			PrimitiveTandemVocabCount: sa.PrimitiveTandemVocabCount,
			MaxTandemSquareLen2P:      sa.MaxTandemSquareLen2P,
			MaxTandemRootSample:       sa.MaxTandemRootSample,
			VocabBoundedByLengthOK:    sa.VocabBoundedByLengthOK,
			TandemStormTriggered:      sa.TandemStormTriggered,
			BruteForceVocabExactOK:    sa.BruteForceVocabExactOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.GusfieldTandemScanRecord{
		ScanID:                     rep.ScanID + "_" + genID("gtd")[4:10],
		OrgID:                      org.OrgID,
		PrimitiveOrdinal:           rep.PrimitiveOrdinal,
		ScannerName:                rep.ScannerName,
		Preset:                     rep.Preset,
		StreamsCount:               rep.StreamsCount,
		TotalTraceBytesN:           rep.TotalTraceBytesN,
		TotalLZSFactorsBuilt:       rep.TotalLZSFactorsBuilt,
		TotalDistinctTandemVocab:   rep.TotalDistinctTandemVocab,
		MaxObservedSquareLen2P:     rep.MaxObservedSquareLen2P,
		TriggeredStormStreamsCount: rep.TriggeredStormStreamsCount,
		WarnStreamsCount:           rep.WarnStreamsCount,
		CriticalStreamsCount:       rep.CriticalStreamsCount,
		WeightedAnomalyScore:       rep.WeightedAnomalyScore,
		AnomalyScoreCap:            rep.AnomalyScoreCap,
		ScoreUtilizationPct:        rep.ScoreUtilizationPct,
		ClampedScoreRingPct:        rep.ClampedScoreRingPct,
		ClampedHealthPct:           clampPctInt(rep.HealthScorePct),
		LinearVocabBoundProvenOK:   rep.LinearVocabBoundProvenOK,
		LZDecompositionExactOK:     rep.LZDecompositionExactOK,
		BruteForceOracleExactOK:    rep.BruteForceOracleExactOK,
		HealthScorePct:             rep.HealthScorePct,
		Diagnostic:                 rep.Diagnostic,
		StreamAudits:               streams,
		Verdict:                    rep.Verdict,
		GateGusfieldTandemSafe:     rep.GateGusfieldTandemSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		ScannedBy:                  actor.Email,
		ScannedAt:                  time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableGusfieldTandemScans, rec.ScanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.GusfieldTandemScanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "gusfieldtandem_scan", rec.ScanID, "gusfieldtandem.scan", "allow",
		fmt.Sprintf("GusfieldTandem(2004) %s (%s) verdict=%s vocab=%d max2P=%d",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalDistinctTandemVocab, rec.MaxObservedSquareLen2P))
	return rec, nil
}

// ListOrgGusfieldTandemScans lists Gusfield-Stoye (2004) tandem-repeat scans newest-first.
func (s *Service) ListOrgGusfieldTandemScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.GusfieldTandemScanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "gusfieldtandem.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.GusfieldTandemScanRecord](ctx, s.Core.DB, domain.TableGusfieldTandemScans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (532nd): Weniger (1989) Pochhammer Delta-Transform (/billing)
// ============================================================================

// RunWenigerInput configures a Weniger (1989) Pochhammer delta-transformation FinOps plan.
type RunWenigerInput struct {
	OrgID       string `json:"org_id"`
	PlannerName string `json:"planner_name"`
	Preset      string `json:"preset"`
}

// RunOrgWenigerSolve executes Weniger (1989) Pochhammer delta-transformation Borel burst settlement.
func (s *Service) RunOrgWenigerSolve(ctx context.Context, actor *domain.User, in RunWenigerInput) (domain.WenigerPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "weniger.solve")
	if err != nil {
		return domain.WenigerPlanRecord{}, err
	}

	spec := weniger.PresetWenigerSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PlannerName))
	rep, err := weniger.SolveWeniger(spec)
	if err != nil {
		return domain.WenigerPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	series := make([]domain.WenigerSeriesRecordItem, len(rep.SeriesAudits))
	for i, sa := range rep.SeriesAudits {
		series[i] = domain.WenigerSeriesRecordItem{
			SeriesName:                sa.SeriesName,
			TermsCountM:               sa.TermsCountM,
			SelectedOrderK:            sa.SelectedOrderK,
			RawLastPartialSumUSD:      sa.RawLastPartialSumUSD,
			AitkenDelta2SpendUSD:      sa.AitkenDelta2SpendUSD,
			WenigerDeltaResummedUSD:   sa.WenigerDeltaResummedUSD,
			ExactBorelLimitUSD:        sa.ExactBorelLimitUSD,
			RawTailAbsErr:             sa.RawTailAbsErr,
			AitkenAbsErr:              sa.AitkenAbsErr,
			WenigerDeltaAbsErr:        sa.WenigerDeltaAbsErr,
			GainOverRawRatio:          sa.GainOverRawRatio,
			GainOverAitkenRatio:       sa.GainOverAitkenRatio,
			ClampedSpendSharePct:      sa.ClampedSpendSharePct,
			PochhammerUnityWeightsOK:  sa.PochhammerUnityWeightsOK,
			OutperformsAitkenAndRawOK: sa.OutperformsAitkenAndRawOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.WenigerPlanRecord{
		PlanID:                     rep.PlanID + "_" + genID("wen")[4:10],
		OrgID:                      org.OrgID,
		PrimitiveOrdinal:           rep.PrimitiveOrdinal,
		PlannerName:                rep.PlannerName,
		Preset:                     rep.Preset,
		BetaShift:                  rep.BetaShift,
		SeriesCount:                rep.SeriesCount,
		TotalPartialTermsUsed:      rep.TotalPartialTermsUsed,
		TotalRawLastPartialUSD:     rep.TotalRawLastPartialUSD,
		TotalWenigerResummedUSD:    rep.TotalWenigerResummedUSD,
		WindowBudgetCapUSD:         rep.WindowBudgetCapUSD,
		MaxRawTailAbsErr:           rep.MaxRawTailAbsErr,
		MaxAitkenAbsErr:            rep.MaxAitkenAbsErr,
		MaxWenigerDeltaAbsErr:      rep.MaxWenigerDeltaAbsErr,
		MinGainOverAitkenRatio:     rep.MinGainOverAitkenRatio,
		SpendUtilizationPct:        rep.SpendUtilizationPct,
		ClampedSpendRingPct:        rep.ClampedSpendRingPct,
		ClampedAssurancePct:        clampPctInt(rep.AssuranceScorePct),
		PochhammerUnityVerifiedOK:  rep.PochhammerUnityVerifiedOK,
		WenigerOutperformsAitkenOK: rep.WenigerOutperformsAitkenOK,
		AssuranceScorePct:          rep.AssuranceScorePct,
		Diagnostic:                 rep.Diagnostic,
		SeriesAudits:               series,
		Verdict:                    rep.Verdict,
		GateWenigerSafe:            rep.GateWenigerSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		SolvedBy:                   actor.Email,
		SolvedAt:                   time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableWenigerPlans, rec.PlanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.WenigerPlanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "weniger_plan", rec.PlanID, "weniger.solve", "allow",
		fmt.Sprintf("Weniger(1989) %s (%s) verdict=%s resummed=$%.2f/$%.2f raw=$%.2f",
			rec.PlannerName, rec.Preset, rec.Verdict, rec.TotalWenigerResummedUSD, rec.WindowBudgetCapUSD, rec.TotalRawLastPartialUSD))
	return rec, nil
}

// ListOrgWenigerPlans lists Weniger (1989) Pochhammer delta-transformation plans newest-first.
func (s *Service) ListOrgWenigerPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.WenigerPlanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "weniger.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.WenigerPlanRecord](ctx, s.Core.DB, domain.TableWenigerPlans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
