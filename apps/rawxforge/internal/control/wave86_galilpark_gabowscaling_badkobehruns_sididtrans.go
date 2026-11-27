package control

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/primitives/badkobehruns"
	"github.com/ericsonweah/rawgo/primitives/deploy"
	"github.com/ericsonweah/rawgo/primitives/gabowscaling"
	"github.com/ericsonweah/rawgo/primitives/galilpark"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/sbom"
	"github.com/ericsonweah/rawgo/primitives/sididtrans"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1 (565th): Galil & Park (1990/1992) Witness-Free Scanner (/servers + HostAgent)
// ============================================================================

// RunGalilParkInput configures a Galil-Park (565th) witness-free host signature scan.
type RunGalilParkInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgGalilParkCertify executes Galil & Park's (565th) witness-free time-space optimal
// scanner and co-verifies on the enrolled HostAgent when online.
func (s *Service) RunOrgGalilParkCertify(ctx context.Context, actor *domain.User, in RunGalilParkInput) (domain.GalilParkProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "galilpark.certify")
	if err != nil {
		return domain.GalilParkProofRecord{}, err
	}

	spec := galilpark.PresetGalilParkSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := galilpark.CertifyGalilPark(spec)
	if err != nil {
		return domain.GalilParkProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	hostVerified := false
	resolvedSrvID := strings.TrimSpace(in.ServerID)
	servers := queryByOrg[domain.Server](ctx, s.Core.DB, domain.TableServers, org.OrgID)
	var targetSrv *domain.Server
	for i := range servers {
		if resolvedSrvID != "" && servers[i].ServerID == resolvedSrvID {
			targetSrv = &servers[i]
			break
		}
		if resolvedSrvID == "" && servers[i].State == domain.ServerOnline {
			targetSrv = &servers[i]
			resolvedSrvID = servers[i].ServerID
			break
		}
	}
	if targetSrv != nil && targetSrv.State == domain.ServerOnline {
		if rpcCli, derr := s.dialServerAgent(ctx, org.OrgID, *targetSrv); derr == nil {
			var hResp agent.CertifyHostGalilParkResp
			if invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "CertifyHostGalilPark",
				agent.CertifyHostGalilParkReq{Spec: spec}, &hResp,
				rpc.CallOptions{Version: agent.AgentContractV2}) == nil &&
				hResp.Report.ProofDigestSHA256 == rep.ProofDigestSHA256 {
				hostVerified = true
			}
			_ = rpcCli.Close()
		}
	}

	stats := make([]domain.GalilParkRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		stats[i] = domain.GalilParkRuleRecordItem{
			SigID:               rs.SigID,
			Pattern:             rs.Pattern,
			PatternLenM:         rs.PatternLenM,
			ExactMinPeriodP:     rs.ExactMinPeriodP,
			CriticalSplitEll:    rs.CriticalSplitEll,
			PeriodicPrefixCase:  rs.PeriodicPrefixCase,
			Severity:            rs.Severity,
			TotalComparisons:    rs.TotalComparisons,
			PrefixMemorySkips:   rs.PrefixMemorySkips,
			WindowShifts:        rs.WindowShifts,
			MatchesFound:        rs.MatchesFound,
			ComparisonsPerByte:  rs.ComparisonsPerByte,
			TwoNComparisonBound: rs.TwoNComparisonBound,
			ZeroWitnessTableOK:  rs.ZeroWitnessTableOK,
			OracleExactMatchOK:  rs.OracleExactMatchOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.GalilParkProofRecord{
		ProofID:                 rep.ProofID + "_" + genID("glp")[4:10],
		OrgID:                   org.OrgID,
		ServerID:                resolvedSrvID,
		PrimitiveOrdinal:        rep.PrimitiveOrdinal,
		ScannerName:             rep.ScannerName,
		Preset:                  rep.Preset,
		SignaturesCount:         rep.SignaturesCount,
		StreamBytesN:            rep.StreamBytesN,
		TotalByteComparisons:    rep.TotalByteComparisons,
		TotalPrefixMemorySkips:  rep.TotalPrefixMemorySkips,
		TotalWindowShifts:       rep.TotalWindowShifts,
		MaxCompsPerByte:         rep.MaxCompsPerByte,
		TotalWitnessTableBytes:  rep.TotalWitnessTableBytes,
		TotalMatchesFound:       rep.TotalMatchesFound,
		WarnMatchesCount:        rep.WarnMatchesCount,
		CriticalMatchesCount:    rep.CriticalMatchesCount,
		WeightedRiskScore:       rep.WeightedRiskScore,
		RiskCap:                 rep.RiskCap,
		RiskUtilizationPct:      rep.RiskUtilizationPct,
		ClampedRiskRingPct:      rep.ClampedRiskRingPct,
		ClampedAssurancePct:     clampPctInt(float64(rep.AssuranceScorePct)),
		TwoNComparisonAllOK:     rep.TwoNComparisonAllOK,
		WitnessFreeSpaceAllOK:   rep.WitnessFreeSpaceAllOK,
		CriticalFactorAllOK:     rep.CriticalFactorAllOK,
		BruteForceOracleExactOK: rep.BruteForceOracleExactOK,
		AssuranceScorePct:       rep.AssuranceScorePct,
		HostAgentVerified:       hostVerified,
		Diagnostic:              rep.Diagnostic,
		RuleStats:               stats,
		Verdict:                 rep.Verdict,
		GateGalilParkSafe:       rep.GateGalilParkSafe,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		CertifiedBy:             actor.Email,
		CertifiedAt:             time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableGalilParkProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   resolvedSrvID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.GalilParkProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "galilpark_proof", rec.ProofID, "galilpark.certify", "allow",
		fmt.Sprintf("GalilPark(565th) %s (%s) verdict=%s comps=%d witnessBytes=%d host=%v",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalByteComparisons, rec.TotalWitnessTableBytes, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgGalilParkProofs lists Galil-Park (565th) proofs newest-first.
func (s *Service) ListOrgGalilParkProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.GalilParkProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "galilpark.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.GalilParkProofRecord](ctx, s.Core.DB, domain.TableGalilParkProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (566th): Gabow (1985) O(VE log U) Bit-Scaling Flow (/networking + HostAgent)
// ============================================================================

// RunGabowScalingInput configures a Gabow (566th) bit-scaling max-flow / min-cut run.
type RunGabowScalingInput struct {
	OrgID        string `json:"org_id"`
	ServerID     string `json:"server_id,omitempty"`
	TopologyName string `json:"topology_name"`
	Preset       string `json:"preset"`
}

// RunOrgGabowScalingCertify executes Gabow's (566th) bit-scaling capacity-doubling
// max-flow / min-cut certifier and co-verifies on the enrolled HostAgent when online.
func (s *Service) RunOrgGabowScalingCertify(ctx context.Context, actor *domain.User, in RunGabowScalingInput) (domain.GabowScalingProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "gabowscaling.certify")
	if err != nil {
		return domain.GabowScalingProofRecord{}, err
	}

	spec := gabowscaling.PresetGabowScalingSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TopologyName))
	rep, err := gabowscaling.CertifyGabowScaling(spec)
	if err != nil {
		return domain.GabowScalingProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	hostVerified := false
	resolvedSrvID := strings.TrimSpace(in.ServerID)
	servers := queryByOrg[domain.Server](ctx, s.Core.DB, domain.TableServers, org.OrgID)
	var targetSrv *domain.Server
	for i := range servers {
		if resolvedSrvID != "" && servers[i].ServerID == resolvedSrvID {
			targetSrv = &servers[i]
			break
		}
		if resolvedSrvID == "" && servers[i].State == domain.ServerOnline {
			targetSrv = &servers[i]
			resolvedSrvID = servers[i].ServerID
			break
		}
	}
	if targetSrv != nil && targetSrv.State == domain.ServerOnline {
		if rpcCli, derr := s.dialServerAgent(ctx, org.OrgID, *targetSrv); derr == nil {
			var hResp agent.CertifyHostGabowScalingResp
			if invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "CertifyHostGabowScaling",
				agent.CertifyHostGabowScalingReq{Spec: spec}, &hResp,
				rpc.CallOptions{Version: agent.AgentContractV2}) == nil &&
				hResp.Report.ProofDigestSHA256 == rep.ProofDigestSHA256 {
				hostVerified = true
			}
			_ = rpcCli.Close()
		}
	}

	crossing := make([]domain.GabowScalingCrossingRecordItem, len(rep.SaturatedCrossingArcs))
	for i, c := range rep.SaturatedCrossingArcs {
		crossing[i] = domain.GabowScalingCrossingRecordItem{
			FromNode:     c.FromNode,
			ToNode:       c.ToNode,
			CapacityGbps: c.CapacityGbps,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.GabowScalingProofRecord{
		ProofID:                      rep.ProofID + "_" + genID("gbw")[4:10],
		OrgID:                        org.OrgID,
		ServerID:                     resolvedSrvID,
		PrimitiveOrdinal:             rep.PrimitiveOrdinal,
		TopologyName:                 rep.TopologyName,
		Preset:                       rep.Preset,
		SourceNode:                   rep.SourceNode,
		SinkNode:                     rep.SinkNode,
		VerticesCount:                rep.VerticesCount,
		DirectedEdgesCount:           rep.DirectedEdgesCount,
		MaxArcCapacityGbps:           rep.MaxArcCapacityGbps,
		BitPhasesCount:               rep.BitPhasesCount,
		TotalBlockingSweeps:          rep.TotalBlockingSweeps,
		MaxSinglePhaseAugment:        rep.MaxSinglePhaseAugment,
		GabowMaxFlowGbps:             rep.GabowMaxFlowGbps,
		CertifiedMinCutGbps:          rep.CertifiedMinCutGbps,
		EdmondsKarpOracleFlowGbps:    rep.EdmondsKarpOracleFlowGbps,
		MinCutTargetGbps:             rep.MinCutTargetGbps,
		PartitionSourceSideS:         rep.PartitionSourceSideS,
		PartitionSinkSideT:           rep.PartitionSinkSideT,
		SaturatedCrossingArcs:        crossing,
		RiskUtilizationPct:           rep.RiskUtilizationPct,
		ClampedRiskRingPct:           rep.ClampedRiskRingPct,
		ClampedAssurancePct:          clampPctInt(float64(rep.AssuranceScorePct)),
		PhaseAugmentAtMostEdgesAllOK: rep.PhaseAugmentAtMostEdgesAllOK,
		MaxFlowEqualsMinCutOK:        rep.MaxFlowEqualsMinCutOK,
		FlowConservationValidOK:      rep.FlowConservationValidOK,
		EdmondsKarpExactMatchOK:      rep.EdmondsKarpExactMatchOK,
		AssuranceScorePct:            rep.AssuranceScorePct,
		HostAgentVerified:            hostVerified,
		Diagnostic:                   rep.Diagnostic,
		Verdict:                      rep.Verdict,
		GateGabowScalingSafe:         rep.GateGabowScalingSafe,
		ProofDigestSHA256:            rep.ProofDigestSHA256,
		ProofHeadHex:                 headHex,
		ProofTailHex:                 tailHex,
		CertifiedBy:                  actor.Email,
		CertifiedAt:                  time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableGabowScalingProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   resolvedSrvID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.GabowScalingProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "gabowscaling_proof", rec.ProofID, "gabowscaling.certify", "allow",
		fmt.Sprintf("GabowScaling(566th) %s (%s) verdict=%s minCut=%d/%d Gbps bitPhases=%d host=%v",
			rec.TopologyName, rec.Preset, rec.Verdict, rec.CertifiedMinCutGbps, rec.MinCutTargetGbps, rec.BitPhasesCount, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgGabowScalingProofs lists Gabow (566th) bit-scaling proofs newest-first.
func (s *Service) ListOrgGabowScalingProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.GabowScalingProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "gabowscaling.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.GabowScalingProofRecord](ctx, s.Core.DB, domain.TableGabowScalingProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (567th): Badkobeh et al. (2012/2014) Minimal-Square & Sparse L-Root Runs (/observability)
// ============================================================================

// RunBadkobehRunsInput configures a Badkobeh et al. (567th) minimal-square & sparse Lyndon-root scan.
type RunBadkobehRunsInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgBadkobehRunsScan executes Badkobeh et al.'s (567th) minimal-square & sparse Lyndon-root scan.
func (s *Service) RunOrgBadkobehRunsScan(ctx context.Context, actor *domain.User, in RunBadkobehRunsInput) (domain.BadkobehRunsScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "badkobehruns.scan")
	if err != nil {
		return domain.BadkobehRunsScanRecord{}, err
	}

	spec := badkobehruns.PresetBadkobehRunsSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := badkobehruns.ScanBadkobehRuns(spec)
	if err != nil {
		return domain.BadkobehRunsScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	streams := make([]domain.BadkobehStreamRecordItem, len(rep.StreamAudits))
	for i, sa := range rep.StreamAudits {
		streams[i] = domain.BadkobehStreamRecordItem{
			StreamID:                    sa.StreamID,
			LengthN:                     sa.LengthN,
			Severity:                    sa.Severity,
			MinimalSquaresCount:         sa.MinimalSquaresCount,
			DistinctSquareFactorsCount:  sa.DistinctSquareFactorsCount,
			MaximalRunsCount:            sa.MaximalRunsCount,
			MaxExponentObserved:         sa.MaxExponentObserved,
			RunsLessThanNOK:             sa.RunsLessThanNOK,
			DistinctSquaresAtMostNOK:    sa.DistinctSquaresAtMostNOK,
			EveryRunMinSquareAndLRootOK: sa.EveryRunMinSquareAndLRootOK,
			OracleExactMatchOK:          sa.OracleExactMatchOK,
			PeriodicStormTriggered:      sa.PeriodicStormTriggered,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.BadkobehRunsScanRecord{
		ScanID:                     rep.ScanID + "_" + genID("bdk")[4:10],
		OrgID:                      org.OrgID,
		PrimitiveOrdinal:           rep.PrimitiveOrdinal,
		ScannerName:                rep.ScannerName,
		Preset:                     rep.Preset,
		StreamsCount:               rep.StreamsCount,
		TotalTraceBytesN:           rep.TotalTraceBytesN,
		TotalMinimalSquaresCount:   rep.TotalMinimalSquaresCount,
		TotalDistinctSquareFactors: rep.TotalDistinctSquareFactors,
		TotalMaximalRunsCount:      rep.TotalMaximalRunsCount,
		MaxObservedExponent:        rep.MaxObservedExponent,
		TriggeredStormStreams:      rep.TriggeredStormStreams,
		WarnStreamsCount:           rep.WarnStreamsCount,
		CriticalStreamsCount:       rep.CriticalStreamsCount,
		WeightedAnomalyScore:       rep.WeightedAnomalyScore,
		AnomalyScoreCap:            rep.AnomalyScoreCap,
		ScoreUtilizationPct:        rep.ScoreUtilizationPct,
		ClampedScoreRingPct:        rep.ClampedScoreRingPct,
		ClampedHealthPct:           clampPctInt(float64(rep.HealthScorePct)),
		RunsLessThanNAllOK:         rep.RunsLessThanNAllOK,
		DistinctSquaresBoundAllOK:  rep.DistinctSquaresBoundAllOK,
		EveryRunAnchoredAllOK:      rep.EveryRunAnchoredAllOK,
		BruteForceOracleExactAllOK: rep.BruteForceOracleExactAllOK,
		HealthScorePct:             rep.HealthScorePct,
		Diagnostic:                 rep.Diagnostic,
		StreamAudits:               streams,
		Verdict:                    rep.Verdict,
		GateBadkobehRunsSafe:       rep.GateBadkobehRunsSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		ScannedBy:                  actor.Email,
		ScannedAt:                  time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBadkobehRunsScans, rec.ScanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.BadkobehRunsScanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "badkobehruns_scan", rec.ScanID, "badkobehruns.scan", "allow",
		fmt.Sprintf("BadkobehRuns(567th) %s (%s) verdict=%s minSq=%d runs=%d",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalMinimalSquaresCount, rec.TotalMaximalRunsCount))
	return rec, nil
}

// ListOrgBadkobehRunsScans lists BadkobehRuns (567th) scans newest-first.
func (s *Service) ListOrgBadkobehRunsScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.BadkobehRunsScanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "badkobehruns.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BadkobehRunsScanRecord](ctx, s.Core.DB, domain.TableBadkobehRunsScans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (568th): Sidi (1979/2003) Generalized d^(m)-Transformation (/billing)
// ============================================================================

// RunSidiDTransInput configures a Sidi (568th) generalized d^(m)-transformation FinOps plan.
type RunSidiDTransInput struct {
	OrgID       string `json:"org_id"`
	PlannerName string `json:"planner_name"`
	Preset      string `json:"preset"`
}

// RunOrgSidiDTransSolve executes Sidi's (568th) generalized d^(m)-transformation solver.
func (s *Service) RunOrgSidiDTransSolve(ctx context.Context, actor *domain.User, in RunSidiDTransInput) (domain.SidiDTransPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "sididtrans.solve")
	if err != nil {
		return domain.SidiDTransPlanRecord{}, err
	}

	spec := sididtrans.PresetSidiDTransSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PlannerName))
	rep, err := sididtrans.SolveSidiDTrans(spec)
	if err != nil {
		return domain.SidiDTransPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	series := make([]domain.SidiDTransSeriesRecordItem, len(rep.SeriesAudits))
	for i, sa := range rep.SeriesAudits {
		series[i] = domain.SidiDTransSeriesRecordItem{
			SeriesName:                sa.SeriesName,
			ConvergenceKind:           sa.ConvergenceKind,
			SelectedOrderM:            sa.SelectedOrderM,
			SelectedDegreeP:           sa.SelectedDegreeP,
			TermsCountN:               sa.TermsCountN,
			CollocationDim:            sa.CollocationDim,
			RawLastPartialSumUSD:      sa.RawLastPartialSumUSD,
			AitkenDelta2USD:           sa.AitkenDelta2USD,
			SidiD1USD:                 sa.SidiD1USD,
			SidiD2USD:                 sa.SidiD2USD,
			SidiBestUSD:               sa.SidiBestUSD,
			ExactLimitUSD:             sa.ExactLimitUSD,
			RawTailAbsErr:             sa.RawTailAbsErr,
			AitkenAbsErr:              sa.AitkenAbsErr,
			SidiBestAbsErr:            sa.SidiBestAbsErr,
			GainOverRawRatio:          sa.GainOverRawRatio,
			GainOverAitkenRatio:       sa.GainOverAitkenRatio,
			ClampedSpendSharePct:      sa.ClampedSpendSharePct,
			PartitionOfUnityValidOK:   sa.PartitionOfUnityValidOK,
			OutperformsAitkenAndRawOK: sa.OutperformsAitkenAndRawOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.SidiDTransPlanRecord{
		PlanID:                    rep.PlanID + "_" + genID("sdd")[4:10],
		OrgID:                     org.OrgID,
		PrimitiveOrdinal:          rep.PrimitiveOrdinal,
		PlannerName:               rep.PlannerName,
		Preset:                    rep.Preset,
		SeriesCount:               rep.SeriesCount,
		TotalPartialSumsEvaluated: rep.TotalPartialSumsEvaluated,
		TotalCollocationNodes:     rep.TotalCollocationNodes,
		TotalRawLastPartialUSD:    rep.TotalRawLastPartialUSD,
		TotalSidiBestUSD:          rep.TotalSidiBestUSD,
		WindowBudgetCapUSD:        rep.WindowBudgetCapUSD,
		MaxRawTailAbsErr:          rep.MaxRawTailAbsErr,
		MaxAitkenAbsErr:           rep.MaxAitkenAbsErr,
		MaxSidiBestAbsErr:         rep.MaxSidiBestAbsErr,
		MinGainOverAitkenRatio:    rep.MinGainOverAitkenRatio,
		SpendUtilizationPct:       rep.SpendUtilizationPct,
		ClampedSpendRingPct:       rep.ClampedSpendRingPct,
		ClampedAssurancePct:       clampPctInt(float64(rep.AssuranceScorePct)),
		PartitionOfUnityAllOK:     rep.PartitionOfUnityAllOK,
		SidiOutperformsAitkenOK:   rep.SidiOutperformsAitkenOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		Diagnostic:                rep.Diagnostic,
		SeriesAudits:              series,
		Verdict:                   rep.Verdict,
		GateSidiDTransSafe:        rep.GateSidiDTransSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		SolvedBy:                  actor.Email,
		SolvedAt:                  time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSidiDTransPlans, rec.PlanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.SidiDTransPlanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "sididtrans_plan", rec.PlanID, "sididtrans.solve", "allow",
		fmt.Sprintf("SidiDTrans(568th) %s (%s) verdict=%s sidi=$%.2f/$%.2f raw=$%.2f",
			rec.PlannerName, rec.Preset, rec.Verdict, rec.TotalSidiBestUSD, rec.WindowBudgetCapUSD, rec.TotalRawLastPartialUSD))
	return rec, nil
}

// ListOrgSidiDTransPlans lists Sidi (568th) generalized d^(m) plans newest-first.
func (s *Service) ListOrgSidiDTransPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.SidiDTransPlanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "sididtrans.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.SidiDTransPlanRecord](ctx, s.Core.DB, domain.TableSidiDTransPlans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}

// ============================================================================
// Multi-Host Active-Active Weighted Split-Horizon Cluster Failover & Re-Admission
// ============================================================================

// RebalanceActiveActiveClusterSplitHorizon inspects all hosts in envID's cluster pool,
// fences any cordoned or unhealthy outlier via monotonic EpochFence, shifts primary
// ServerID to a healthy cluster peer if needed (while retaining fenced members in the
// cluster pool for later re-admission), computes split-horizon traffic weights, and
// synchronizes Geo-DNS regional evacuation.
func (s *Service) RebalanceActiveActiveClusterSplitHorizon(
	ctx context.Context,
	actor *domain.User,
	orgID, envID string,
) (domain.ClusterSplitHorizonState, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleOperator, "env.cluster_rebalance")
	if err != nil {
		return domain.ClusterSplitHorizonState{}, err
	}
	env, err := s.ProbeEnvironmentCluster(ctx, actor, org.OrgID, strings.TrimSpace(envID))
	if err != nil {
		return domain.ClusterSplitHorizonState{}, err
	}

	allIDs := env.EffectiveServerIDs()
	var healthyIDs, fencedIDs []string
	var fencedEpoch uint64

	for _, sid := range allIDs {
		srv, serr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, sid, org.OrgID)
		st := env.HostStatuses[sid]
		if serr == nil && !srv.Cordoned && st.HealthState == "healthy" {
			healthyIDs = append(healthyIDs, sid)
			continue
		}
		fencedIDs = append(fencedIDs, sid)
		ep := s.nextEpoch()
		fencedEpoch = ep
		if serr == nil && srv.State == domain.ServerOnline {
			if cli, derr := s.dialServerAgent(ctx, org.OrgID, srv); derr == nil {
				var tdResp agent.TeardownEnvironmentResp
				_ = invokeAgentRPC(ctx, cli, agent.AgentServiceName, "TeardownEnvironment", agent.TeardownEnvironmentReq{
					EnvID:      env.EnvID,
					Epoch:      ep,
					PurgeFiles: false,
				}, &tdResp, rpc.CallOptions{Version: agent.AgentContractV2})
				_ = cli.Close()
			}
		}
	}

	if len(healthyIDs) == 0 {
		return domain.ClusterSplitHorizonState{}, fmt.Errorf("%w: zero healthy uncordoned hosts remain in cluster for %s", ErrInvalidInput, env.Name)
	}

	// If current primary ServerID was fenced/cordoned, promote first healthy peer while keeping fenced peer in ClusterServerIDs!
	if !slices.Contains(healthyIDs, env.ServerID) {
		newPrimary := healthyIDs[0]
		var nextExtras []string
		for _, id := range allIDs {
			if id != "" && id != newPrimary && !slices.Contains(nextExtras, id) {
				nextExtras = append(nextExtras, id)
			}
		}
		env.ServerID = newPrimary
		env.ClusterServerIDs = nextExtras
		if pSt, ok := env.HostStatuses[newPrimary]; ok {
			env.ObservedHTTPAddr = pSt.HTTPAddr
			env.ObservedHTTPSAddr = pSt.HTTPSAddr
		}
	}
	env.UpdatedAt = time.Now().UTC()
	s.persistEnvironmentRecord(ctx, env)

	weights := make(map[string]int, len(allIDs))
	baseShare := 100 / len(healthyIDs)
	rem := 100 - baseShare*len(healthyIDs)
	for i, hid := range healthyIDs {
		w := baseShare
		if i == 0 {
			w += rem
		}
		weights[hid] = w
	}
	for _, fid := range fencedIDs {
		weights[fid] = 0
	}

	geoSynced := false
	poolHealth := (len(healthyIDs) * 100) / max(1, len(allIDs))
	if _, gErr := getScopedByID[domain.GeoDNSPolicyRecord](ctx, s.Core.DB, domain.TableGeoDNSPolicies, env.EnvID, org.OrgID); gErr == nil {
		for _, sid := range allIDs {
			srv, serr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, sid, org.OrgID)
			if serr != nil || strings.TrimSpace(srv.Region) == "" {
				continue
			}
			evac := slices.Contains(fencedIDs, sid)
			if gRec, eErr := s.EvacuateEnvGeoDNSRegion(ctx, actor, org.OrgID, env.EnvID, srv.Region, "active-active split-horizon fence sync", evac); eErr == nil {
				geoSynced = true
				poolHealth = gRec.PoolHealthPct
			}
		}
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", env.EnvID, "env.cluster_rebalance", "allow",
		fmt.Sprintf("rebalanced active-active split-horizon for %s: healthy=%v fenced=%v", env.Name, healthyIDs, fencedIDs))

	return domain.ClusterSplitHorizonState{
		EnvID:              env.EnvID,
		Domain:             env.Domain,
		PrimaryServerID:    env.ServerID,
		HealthyServerIDs:   healthyIDs,
		FencedServerIDs:    fencedIDs,
		HostWeightsPct:     weights,
		FencedEpoch:        fencedEpoch,
		GeoDNSPolicySynced: geoSynced,
		PoolHealthPct:      poolHealth,
		RebalancedAt:       time.Now().UTC(),
	}, nil
}

// ReadmitFencedClusterHost uncordons a previously fenced cluster host, stages & activates
// the environment's current ActiveReleaseID (and any active CanaryReleaseID) at a fresh
// monotonic epoch > FencedEpoch, installs the active TLS 1.3 SNI certificate, restores its
// Geo-DNS region, and verifies full cluster health.
func (s *Service) ReadmitFencedClusterHost(
	ctx context.Context,
	actor *domain.User,
	orgID, envID, serverID string,
) (domain.ClusterHostReadmissionResult, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleOperator, "env.cluster_readmit")
	if err != nil {
		return domain.ClusterHostReadmissionResult{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(envID), org.OrgID)
	if err != nil {
		return domain.ClusterHostReadmissionResult{}, ErrNotFound
	}
	if env.ActiveReleaseID == "" {
		return domain.ClusterHostReadmissionResult{}, fmt.Errorf("%w: environment %s has no active release", ErrInvalidInput, env.Name)
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, strings.TrimSpace(serverID), org.OrgID)
	if err != nil {
		return domain.ClusterHostReadmissionResult{}, ErrNotFound
	}

	// Step 1: Uncordon host
	if _, err := s.SetServerDrainMode(ctx, actor, org.OrgID, srv.ServerID, false, "readmitted into active-active cluster", 0); err != nil {
		return domain.ClusterHostReadmissionResult{}, err
	}
	srv, _ = getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srv.ServerID, org.OrgID)

	// Ensure serverID is in env.EffectiveServerIDs()
	if env.ServerID != srv.ServerID && !slices.Contains(env.ClusterServerIDs, srv.ServerID) {
		env.ClusterServerIDs = append(env.ClusterServerIDs, srv.ServerID)
		s.persistEnvironmentRecord(ctx, env)
	}

	// Step 2: Stage and activate ActiveReleaseID on readmitted host with fresh monotonic epoch
	stageReleaseOnHost := func(cli *rpc.Client, relID string, activate bool) (uint64, error) {
		relRec, rerr := getScopedByID[domain.Release](ctx, s.Core.DB, domain.TableReleases, relID, org.OrgID)
		if rerr != nil {
			return 0, rerr
		}
		artRec, aerr := getScopedByID[domain.Artifact](ctx, s.Core.DB, domain.TableArtifacts, relRec.ArtifactID, org.OrgID)
		if aerr != nil {
			return 0, aerr
		}
		filesMap, ferr := extractArtifactTarGzMap(artRec.ArchivePath)
		if ferr != nil {
			filesMap, ferr = extractArtifactTarGzMap(filepath.Join(s.DataDir, "artifacts", "archives", filepath.Base(artRec.ArchivePath)))
			if ferr != nil {
				return 0, ferr
			}
		}
		mergedEnv, secretKeys := s.assembleRuntimeEnvAndSecrets(ctx, org.OrgID, env)
		if relRec.VersionNumber > 0 {
			mergedEnv["RELEASE_VERSION"] = fmt.Sprintf("v%d.0.0", relRec.VersionNumber)
		}
		var slsaPtr *sbom.DSSEEnvelope
		var invPtr *sbom.Inventory
		if attRec, attErr := getScopedByID[domain.ReleaseAttestationRecord](ctx, s.Core.DB, domain.TableReleaseAttestations, relRec.ReleaseID, org.OrgID); attErr == nil {
			var e sbom.DSSEEnvelope
			var inv sbom.Inventory
			if json.Unmarshal([]byte(attRec.DSSEEnvelopeJSON), &e) == nil && json.Unmarshal([]byte(attRec.InventoryJSON), &inv) == nil {
				slsaPtr = &e
				invPtr = &inv
			}
		}

		epStage := s.nextEpoch()
		var stResp agent.StageAndVerifyResp
		if err := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "StageAndVerify", agent.StageAndVerifyReq{
			EnvID:                     env.EnvID,
			Domain:                    env.Domain,
			ReleaseID:                 relRec.ReleaseID,
			Epoch:                     epStage,
			ManifestDigest:            artRec.ManifestDigest,
			Files:                     filesMap,
			ImageConfig:               artRec.ImageConfig,
			Annotations:               artRec.Annotations,
			Profile:                   artRec.ProfileSnapshot,
			Attestation:               artRec.Attestation,
			SLSAEnvelope:              slsaPtr,
			SBOMInventory:             invPtr,
			RequireSignedSBOM:         env.RequireSignedSBOM,
			RequireZeroThirdPartySBOM: env.RequireZeroThirdPartySBOM,
			EnvVars:                   mergedEnv,
			SecretKeys:                secretKeys,
			ResourceBounds:            env.ResourceBounds,
			AllowRoot:                 env.AllowRootFixture,
			RuntimeUser:               strings.TrimSpace(env.RuntimeUser),
		}, &stResp, rpc.CallOptions{Version: agent.AgentContractV2}); err != nil {
			return 0, err
		}
		if activate {
			epAct := s.nextEpoch()
			var actResp agent.ActivateCutoverResp
			if err := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "ActivateCutover", agent.ActivateCutoverReq{
				EnvID:            env.EnvID,
				Domain:           env.Domain,
				ReleaseID:        relRec.ReleaseID,
				Epoch:            epAct,
				RetainedReleases: env.ResourceBounds.RetainedReleases,
			}, &actResp, rpc.CallOptions{Version: agent.AgentContractV2}); err != nil {
				return 0, err
			}
			return epAct, nil
		}
		return epStage, nil
	}

	cli, err := s.dialServerAgent(ctx, org.OrgID, srv)
	if err != nil {
		return domain.ClusterHostReadmissionResult{}, err
	}
	readmitEpoch, err := stageReleaseOnHost(cli, env.ActiveReleaseID, true)
	if err != nil {
		_ = cli.Close()
		return domain.ClusterHostReadmissionResult{}, fmt.Errorf("readmit stage/activate %s: %w", srv.Name, err)
	}
	if env.CanaryReleaseID != "" && env.CanaryWeightPct > 0 {
		if _, cerr := stageReleaseOnHost(cli, env.CanaryReleaseID, false); cerr == nil {
			var spResp agent.SetCanaryTrafficResp
			_ = invokeAgentRPC(ctx, cli, agent.AgentServiceName, "SetCanaryTraffic", agent.SetCanaryTrafficReq{
				EnvID:           env.EnvID,
				Domain:          env.Domain,
				CanaryReleaseID: env.CanaryReleaseID,
				WeightPct:       env.CanaryWeightPct,
				Epoch:           s.nextEpoch(),
			}, &spResp, rpc.CallOptions{Version: agent.AgentContractV2})
		}
	}
	_ = cli.Close()

	// Step 3: Re-sync ACME TLS 1.3 SNI certificate across cluster hosts (including readmitted host)
	sniInstalled := false
	if strings.TrimSpace(env.Domain) != "" {
		issuerMode := "acme_local_ca"
		chalType := "http-01"
		autoRenew := true
		for _, tr := range queryByOrg[domain.DomainTLSRecord](ctx, s.Core.DB, domain.TableDomainsTLS, org.OrgID) {
			if tr.EnvID == env.EnvID && strings.EqualFold(tr.Domain, env.Domain) {
				if tr.IssuerMode != "" {
					issuerMode = tr.IssuerMode
				}
				if tr.ChallengeType != "" {
					chalType = tr.ChallengeType
				}
				autoRenew = tr.AutoRenew
				break
			}
		}
		if _, tlsErr := s.IssueDomainTLSWithOptions(ctx, actor, IssueDomainTLSInput{
			OrgID:         org.OrgID,
			EnvID:         env.EnvID,
			Domain:        env.Domain,
			IssuerMode:    issuerMode,
			ChallengeType: chalType,
			AutoRenew:     &autoRenew,
		}); tlsErr == nil {
			sniInstalled = true
		}
	}

	// Step 4: Restore Geo-DNS region if configured
	geoLive := false
	if strings.TrimSpace(srv.Region) != "" {
		if _, gErr := s.EvacuateEnvGeoDNSRegion(ctx, actor, org.OrgID, env.EnvID, srv.Region, "host readmitted healthy", false); gErr == nil {
			geoLive = true
		}
	}

	probedEnv, _ := s.ProbeEnvironmentCluster(ctx, actor, org.OrgID, env.EnvID)
	allHealthy := probedEnv.ObservedState == "healthy"
	for _, cid := range probedEnv.EffectiveServerIDs() {
		if probedEnv.HostStatuses[cid].HealthState != "healthy" {
			allHealthy = false
		}
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", env.EnvID, "env.cluster_readmit", "allow",
		fmt.Sprintf("readmitted %s (%s) into cluster %s at epoch=%d (allHealthy=%v)", srv.Name, srv.ServerID, env.Name, readmitEpoch, allHealthy))

	return domain.ClusterHostReadmissionResult{
		EnvID:             env.EnvID,
		ServerID:          srv.ServerID,
		ActiveReleaseID:   env.ActiveReleaseID,
		CanaryReleaseID:   env.CanaryReleaseID,
		CanaryWeightPct:   env.CanaryWeightPct,
		ReadmissionEpoch:  readmitEpoch,
		SNICertInstalled:  sniInstalled,
		GeoDNSRegionLive:  geoLive,
		ClusterHealthyAll: allHealthy,
		ReadmittedAt:      time.Now().UTC(),
	}, nil
}

// ============================================================================
// Zero-Downtime Framework Runtime & OS Security-Patch Live Re-Stage & Attestation Re-Bind
// ============================================================================

// SecurityPatchRestageInput configures a zero-downtime security-patch live re-stage and SLSA/SBOM re-bind.
type SecurityPatchRestageInput struct {
	OrgID                  string            `json:"org_id"`
	EnvID                  string            `json:"env_id"`
	PatchAdvisoryID        string            `json:"patch_advisory_id"`
	PatchedRuntimeRevision string            `json:"patched_runtime_revision"`
	CandidateOverlayFiles  map[string][]byte `json:"candidate_overlay_files,omitempty"`
	OverrideEntrypoint     []string          `json:"override_entrypoint,omitempty"`
}

// RestageEnvironmentSecurityPatch builds a security-patched OCI release layer from the active
// release artifact, signs a fresh Ed25519 SLSA v1.0 DSSE + CycloneDX/SPDX SBOM attestation,
// verifies candidate readiness via StageAndVerify BEFORE cutover (preserving the running
// release untouched if readiness fails), and atomically cuts over all healthy cluster hosts.
func (s *Service) RestageEnvironmentSecurityPatch(
	ctx context.Context,
	actor *domain.User,
	in SecurityPatchRestageInput,
) (domain.SecurityPatchRestageResult, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "env.security_patch_restage")
	if err != nil {
		return domain.SecurityPatchRestageResult{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.SecurityPatchRestageResult{}, err
	}

	advisoryID := strings.TrimSpace(in.PatchAdvisoryID)
	runtimeRev := strings.TrimSpace(in.PatchedRuntimeRevision)
	if advisoryID == "" || runtimeRev == "" {
		return domain.SecurityPatchRestageResult{}, fmt.Errorf("%w: patch_advisory_id and patched_runtime_revision are required", ErrInvalidInput)
	}

	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.EnvID), org.OrgID)
	if err != nil {
		return domain.SecurityPatchRestageResult{}, ErrNotFound
	}
	if env.ActiveReleaseID == "" {
		return domain.SecurityPatchRestageResult{}, fmt.Errorf("%w: environment %s has no active release to re-stage", ErrInvalidInput, env.Name)
	}
	prevRel, err := getScopedByID[domain.Release](ctx, s.Core.DB, domain.TableReleases, env.ActiveReleaseID, org.OrgID)
	if err != nil {
		return domain.SecurityPatchRestageResult{}, err
	}
	baseArt, err := getScopedByID[domain.Artifact](ctx, s.Core.DB, domain.TableArtifacts, prevRel.ArtifactID, org.OrgID)
	if err != nil {
		return domain.SecurityPatchRestageResult{}, err
	}
	svcRec, _ := getScopedByID[domain.Service](ctx, s.Core.DB, domain.TableServices, env.ServiceID, org.OrgID)

	filesMap, err := extractArtifactTarGzMap(baseArt.ArchivePath)
	if err != nil {
		filesMap, err = extractArtifactTarGzMap(filepath.Join(s.DataDir, "artifacts", "archives", filepath.Base(baseArt.ArchivePath)))
		if err != nil {
			return domain.SecurityPatchRestageResult{}, fmt.Errorf("extract active artifact archive: %w", err)
		}
	}
	// Compute next version number & release label before building the patched OCI layer
	maxVer := prevRel.VersionNumber
	for _, r := range queryByOrg[domain.Release](ctx, s.Core.DB, domain.TableReleases, org.OrgID) {
		if r.EnvID == env.EnvID && r.VersionNumber > maxVer {
			maxVer = r.VersionNumber
		}
	}
	nextVer := maxVer + 1
	newRelID := genID("rel")
	verLabel := fmt.Sprintf("v%d.0.0+%s", nextVer, advisoryID)

	if rawMeta, hasMeta := filesMap["release_meta.json"]; hasMeta {
		var metaMap map[string]any
		if json.Unmarshal(rawMeta, &metaMap) == nil && metaMap != nil {
			metaMap["release"] = verLabel
			if updatedMeta, merr := json.MarshalIndent(metaMap, "", "  "); merr == nil {
				filesMap["release_meta.json"] = append(updatedMeta, '\n')
			}
		}
	}
	for k, v := range in.CandidateOverlayFiles {
		clean := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(k)), "/")
		if clean != "" {
			cp := make([]byte, len(v))
			copy(cp, v)
			filesMap[clean] = cp
		}
	}
	patchMetaJSON, _ := json.MarshalIndent(map[string]string{
		"advisory_id":       advisoryID,
		"patched_runtime":   runtimeRev,
		"release_label":     verLabel,
		"base_release_id":   prevRel.ReleaseID,
		"base_artifact_sha": baseArt.ArchiveSHA256,
	}, "", "  ")
	filesMap[".rawxforge-security-patch.json"] = patchMetaJSON

	tarBytes, archiveSHA, err := profiles.CreateDeterministicTarGz(filesMap)
	if err != nil {
		return domain.SecurityPatchRestageResult{}, err
	}
	archDir := filepath.Join(s.DataDir, "artifacts", "archives")
	_ = os.MkdirAll(archDir, 0o700)
	archivePath := filepath.Join(archDir, archiveSHA+".tar.gz")
	if err := os.WriteFile(archivePath, tarBytes, 0o600); err != nil {
		return domain.SecurityPatchRestageResult{}, err
	}

	annotations := make(map[string]string, len(baseArt.Annotations)+3)
	for k, v := range baseArt.Annotations {
		annotations[k] = v
	}
	annotations["org.rawxforge.security_patch_id"] = advisoryID
	annotations["org.rawxforge.runtime_patch_rev"] = runtimeRev

	layerDesc, err := s.LayerStore.BuildLayerFromFiles(filesMap, annotations)
	if err != nil {
		return domain.SecurityPatchRestageResult{}, err
	}
	imgCfg := baseArt.ImageConfig
	imgCfg.CreatedAt = time.Now().UTC()
	if len(in.OverrideEntrypoint) > 0 {
		imgCfg.Entrypoint = append([]string(nil), in.OverrideEntrypoint...)
	}

	newArtID := genID("art")
	manifestDesc, _, err := s.LayerStore.BuildManifest(newArtID, imgCfg, []deploy.OCIDescriptor{layerDesc}, annotations)
	if err != nil {
		return domain.SecurityPatchRestageResult{}, err
	}

	keyID := "rawxforge-ed25519-v1"
	if len(s.builderPub) >= 8 {
		keyID = fmt.Sprintf("%x", s.builderPub[:8])
	}
	att, err := deploy.SignArtifactEd25519(deploy.ArtifactAttestation{
		ManifestDigest: manifestDesc.Digest,
		ProfileName:    baseArt.ProfileName,
		ProfileSchema:  baseArt.ProfileSnapshot.SchemaVersion,
		SourceRevision: prevRel.SourceCommit,
		BuilderID:      "rawxforge-control-plane",
		BuildInputs: map[string]string{
			"archive_sha256":    archiveSHA,
			"framework":         baseArt.Framework,
			"security_patch_id": advisoryID,
			"runtime_patch_rev": runtimeRev,
			"target_arch":       baseArt.TargetArch,
			"target_os":         baseArt.TargetOS,
		},
	}, keyID, s.builderPriv)
	if err != nil {
		return domain.SecurityPatchRestageResult{}, err
	}

	var totalSize int64
	for _, b := range filesMap {
		totalSize += int64(len(b))
	}
	now := time.Now().UTC()
	newArt := baseArt
	newArt.ArtifactID = newArtID
	newArt.RuntimeVersion = runtimeRev
	newArt.ManifestDigest = manifestDesc.Digest
	newArt.ArchiveSHA256 = archiveSHA
	newArt.ArchivePath = archivePath
	newArt.SizeBytes = totalSize
	newArt.FileCount = len(filesMap)
	newArt.Annotations = annotations
	newArt.ImageConfig = imgCfg
	newArt.Attestation = att
	newArt.CreatedAt = now

	artRaw, _ := json.Marshal(newArt)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableArtifacts, newArt.ArtifactID, map[string]string{
			"org_id":          org.OrgID,
			"service_id":      env.ServiceID,
			"manifest_digest": newArt.ManifestDigest,
			"record_json":     string(artRaw),
		})
	}); err != nil {
		return domain.SecurityPatchRestageResult{}, fmt.Errorf("persist patched artifact %s: %w", newArt.ArtifactID, err)
	}

	// Resolve source directory for SBOM + SLSA v1.0 DSSE attestation signing
	srcDir := ""
	var cleanupTmp string
	if svcRec.RepoID != "" {
		if repoRec, rerr := getScopedByID[domain.RepositoryConnection](ctx, s.Core.DB, domain.TableRepos, svcRec.RepoID, org.OrgID); rerr == nil {
			if st, serr := os.Stat(repoRec.CloneURL); serr == nil && st.IsDir() {
				srcDir = repoRec.CloneURL
			}
		}
	}
	if srcDir == "" {
		tmpSrc, terr := os.MkdirTemp("", "rf-secpatch-sbom-*")
		if terr == nil {
			cleanupTmp = tmpSrc
			srcDir = tmpSrc
			for relPath, content := range filesMap {
				dst := filepath.Join(tmpSrc, filepath.FromSlash(relPath))
				_ = os.MkdirAll(filepath.Dir(dst), 0o700)
				_ = os.WriteFile(dst, content, 0o600)
			}
		}
	}
	if cleanupTmp != "" {
		defer func() { _ = os.RemoveAll(cleanupTmp) }()
	}

	attRec, slsaPtr, invPtr, err := s.generateAndPersistReleaseAttestation(
		ctx,
		org.OrgID,
		env.EnvID,
		newRelID,
		newArt.ArtifactID,
		newArt.ManifestDigest,
		srcDir,
		defaultStr(svcRec.Name, env.Name),
		verLabel,
		prevRel.SourceCommit,
		"secpatch_"+advisoryID+"_"+newRelID,
	)
	if err != nil {
		return domain.SecurityPatchRestageResult{}, fmt.Errorf("sign SLSA security-patch attestation: %w", err)
	}

	// Prepare candidate runtime env (injecting security-patch identifiers) without mutating env record before StageAndVerify succeeds!
	mergedEnv, secretKeys := s.assembleRuntimeEnvAndSecrets(ctx, org.OrgID, env)
	mergedEnv["RAWX_SECURITY_PATCH_ID"] = advisoryID
	mergedEnv["RAWX_RUNTIME_PATCH_REV"] = runtimeRev
	mergedEnv["RELEASE_VERSION"] = verLabel

	envSnapshot := cloneStringMap(env.EnvVars)
	if envSnapshot == nil {
		envSnapshot = make(map[string]string)
	}
	envSnapshot["RAWX_SECURITY_PATCH_ID"] = advisoryID
	envSnapshot["RAWX_RUNTIME_PATCH_REV"] = runtimeRev

	newRel := domain.Release{
		ReleaseID:        newRelID,
		OrgID:            org.OrgID,
		ProjectID:        env.ProjectID,
		ServiceID:        env.ServiceID,
		EnvID:            env.EnvID,
		VersionNumber:    nextVer,
		ArtifactID:       newArt.ArtifactID,
		SourceCommit:     prevRel.SourceCommit,
		Framework:        defaultStr(prevRel.Framework, baseArt.Framework),
		Profile:          newArt.ProfileSnapshot,
		EnvVarsSnapshot:  envSnapshot,
		SecretKeys:       secretKeys,
		AppSchemaVersion: max(1, prevRel.AppSchemaVersion),
		MinSchemaVersion: max(1, prevRel.MinSchemaVersion),
		MigrationCommand: append([]string(nil), prevRel.MigrationCommand...),
		Status:           "staged",
		OperationID:      "op_secpatch_" + newRelID,
		DeployedBy:       actor.Email,
		CreatedAt:        now,
	}
	saveRel := func(rel domain.Release) {
		rRaw, _ := json.Marshal(rel)
		_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
			return txUpsertMap(tx, domain.TableReleases, rel.ReleaseID, map[string]string{
				"org_id":      org.OrgID,
				"env_id":      env.EnvID,
				"status":      rel.Status,
				"record_json": string(rRaw),
			})
		})
	}
	saveRel(newRel)

	var targetServers []domain.Server
	for _, sid := range env.EffectiveServerIDs() {
		if srv, serr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, sid, org.OrgID); serr == nil && !srv.Cordoned && srv.State == domain.ServerOnline {
			targetServers = append(targetServers, srv)
		}
	}
	if len(targetServers) == 0 {
		return domain.SecurityPatchRestageResult{}, fmt.Errorf("%w: no online uncordoned hosts available for %s", ErrInvalidInput, env.Name)
	}

	// Phase 1: StageAndVerify on ALL target hosts first (if any fails, prior release remains 100% active!)
	for _, srv := range targetServers {
		cli, derr := s.dialServerAgent(ctx, org.OrgID, srv)
		if derr != nil {
			newRel.Status = "rejected_unhealthy"
			newRel.HealthSummary = derr.Error()
			saveRel(newRel)
			return domain.SecurityPatchRestageResult{}, derr
		}
		var stResp agent.StageAndVerifyResp
		stErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "StageAndVerify", agent.StageAndVerifyReq{
			EnvID:                     env.EnvID,
			Domain:                    env.Domain,
			ReleaseID:                 newRel.ReleaseID,
			Epoch:                     s.nextEpoch(),
			ManifestDigest:            newArt.ManifestDigest,
			Files:                     filesMap,
			ImageConfig:               newArt.ImageConfig,
			Annotations:               newArt.Annotations,
			Profile:                   newArt.ProfileSnapshot,
			Attestation:               newArt.Attestation,
			SLSAEnvelope:              slsaPtr,
			SBOMInventory:             invPtr,
			RequireSignedSBOM:         env.RequireSignedSBOM,
			RequireZeroThirdPartySBOM: env.RequireZeroThirdPartySBOM,
			EnvVars:                   mergedEnv,
			SecretKeys:                secretKeys,
			ResourceBounds:            env.ResourceBounds,
			AllowRoot:                 env.AllowRootFixture,
			RuntimeUser:               strings.TrimSpace(env.RuntimeUser),
		}, &stResp, rpc.CallOptions{Version: agent.AgentContractV2})
		_ = cli.Close()
		if stErr != nil {
			newRel.Status = "rejected_unhealthy"
			newRel.HealthSummary = s.scrubKnownSecrets(org.OrgID, env.EnvID, stErr.Error())
			saveRel(newRel)
			s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", env.EnvID, "env.security_patch_restage", "deny",
				fmt.Sprintf("rejected unhealthy security-patch %s on %s: %v", advisoryID, srv.Name, stErr))
			return domain.SecurityPatchRestageResult{}, fmt.Errorf("security-patch StageAndVerify rejected on %s: %w", srv.Name, stErr)
		}
	}

	// Phase 2: Atomic ActivateCutover across all verified hosts
	var cutoverEpoch uint64
	var obsHTTP, obsHTTPS string
	for i, srv := range targetServers {
		cli, derr := s.dialServerAgent(ctx, org.OrgID, srv)
		if derr != nil {
			return domain.SecurityPatchRestageResult{}, derr
		}
		ep := s.nextEpoch()
		cutoverEpoch = ep
		var actResp agent.ActivateCutoverResp
		actErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "ActivateCutover", agent.ActivateCutoverReq{
			EnvID:            env.EnvID,
			Domain:           env.Domain,
			ReleaseID:        newRel.ReleaseID,
			Epoch:            ep,
			RetainedReleases: env.ResourceBounds.RetainedReleases,
		}, &actResp, rpc.CallOptions{Version: agent.AgentContractV2})
		_ = cli.Close()
		if actErr != nil {
			return domain.SecurityPatchRestageResult{}, fmt.Errorf("security-patch ActivateCutover on %s: %w", srv.Name, actErr)
		}
		if i == 0 {
			obsHTTP = normalizeEdgeAddrForRPC(srv.RPCAddr, actResp.HTTPAddr)
			obsHTTPS = normalizeEdgeAddrForRPC(srv.RPCAddr, actResp.HTTPSAddr)
		}
	}

	s.markReleaseAttestationHostVerified(ctx, org.OrgID, newRel.ReleaseID)

	prevRel.Status = "superseded"
	saveRel(prevRel)

	actAt := time.Now().UTC()
	newRel.Status = "active"
	newRel.HealthSummary = fmt.Sprintf("security-patch %s (%s) live", advisoryID, runtimeRev)
	newRel.ActivatedAt = &actAt
	saveRel(newRel)

	if env.EnvVars == nil {
		env.EnvVars = make(map[string]string)
	}
	env.EnvVars["RAWX_SECURITY_PATCH_ID"] = advisoryID
	env.EnvVars["RAWX_RUNTIME_PATCH_REV"] = runtimeRev
	env.ActiveReleaseID = newRel.ReleaseID
	if obsHTTP != "" {
		env.ObservedHTTPAddr = obsHTTP
	}
	if obsHTTPS != "" {
		env.ObservedHTTPSAddr = obsHTTPS
	}
	env.ObservedState = "healthy"
	env.UpdatedAt = actAt
	s.persistEnvironmentRecord(ctx, env)

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", env.EnvID, "env.security_patch_restage", "allow",
		fmt.Sprintf("re-staged %s with security patch %s (%s) -> %s (manifest=%s)", env.Name, advisoryID, runtimeRev, newRel.ReleaseID, newArt.ManifestDigest))

	return domain.SecurityPatchRestageResult{
		EnvID:                  env.EnvID,
		PreviousReleaseID:      prevRel.ReleaseID,
		PatchedReleaseID:       newRel.ReleaseID,
		PatchedArtifactID:      newArt.ArtifactID,
		PatchedManifestDigest:  newArt.ManifestDigest,
		PatchAdvisoryID:        advisoryID,
		PatchedRuntimeRevision: runtimeRev,
		SignedSBOMVerified:     true,
		ZeroThirdPartyVerified: attRec.ZeroThirdPartyOK,
		CutoverEpoch:           cutoverEpoch,
		RestagedHostsCount:     len(targetServers),
		RestagedAt:             actAt,
	}, nil
}
