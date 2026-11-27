package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/primitives/brezinskithiele"
	"github.com/ericsonweah/rawgo/primitives/crochemoregalil"
	"github.com/ericsonweah/rawgo/primitives/iliopoulosruns"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/sleatortarjanflow"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1 (569th): Crochemore, Galil et al. (1994/1997) Six-Russian Scanner (/servers + HostAgent)
// ============================================================================

// RunCrochemoreGalilInput configures a Crochemore-Galil (569th) constant-space Six-Russian scan.
type RunCrochemoreGalilInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgCrochemoreGalilCertify executes Crochemore-Galil's (569th) Six-Russian constant-space
// scanner and co-verifies on the enrolled HostAgent when online.
func (s *Service) RunOrgCrochemoreGalilCertify(ctx context.Context, actor *domain.User, in RunCrochemoreGalilInput) (domain.CrochemoreGalilProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "crochemoregalil.certify")
	if err != nil {
		return domain.CrochemoreGalilProofRecord{}, err
	}

	spec := crochemoregalil.PresetCrochemoreGalilSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := crochemoregalil.CertifyCrochemoreGalil(spec)
	if err != nil {
		return domain.CrochemoreGalilProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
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
			var hResp agent.CertifyHostCrochemoreGalilResp
			if invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "CertifyHostCrochemoreGalil",
				agent.CertifyHostCrochemoreGalilReq{Spec: spec}, &hResp,
				rpc.CallOptions{Version: agent.AgentContractV2}) == nil &&
				hResp.Report.ProofDigestSHA256 == rep.ProofDigestSHA256 {
				hostVerified = true
			}
			_ = rpcCli.Close()
		}
	}

	stats := make([]domain.CrochemoreGalilRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		stats[i] = domain.CrochemoreGalilRuleRecordItem{
			SigID:                 rs.SigID,
			Pattern:               rs.Pattern,
			PatternLenM:           rs.PatternLenM,
			ExactMinPeriodP:       rs.ExactMinPeriodP,
			CriticalSplitEll:      rs.CriticalSplitEll,
			BlockGramQ:            rs.BlockGramQ,
			PeriodicPrefixCase:    rs.PeriodicPrefixCase,
			Severity:              rs.Severity,
			ByteComparisons:       rs.ByteComparisons,
			SixRussianBlockSkips:  rs.SixRussianBlockSkips,
			PeriodicPrefixSkips:   rs.PeriodicPrefixSkips,
			WindowShifts:          rs.WindowShifts,
			MatchesFound:          rs.MatchesFound,
			ComparisonsPerByte:    rs.ComparisonsPerByte,
			ConstantWorkspaceOK:   rs.ConstantWorkspaceOK,
			TwoNComparisonBoundOK: rs.TwoNComparisonBoundOK,
			OracleExactMatchOK:    rs.OracleExactMatchOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.CrochemoreGalilProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("cgl")[4:10],
		OrgID:                     org.OrgID,
		ServerID:                  resolvedSrvID,
		PrimitiveOrdinal:          rep.PrimitiveOrdinal,
		ScannerName:               rep.ScannerName,
		Preset:                    rep.Preset,
		SignaturesCount:           rep.SignaturesCount,
		StreamBytesN:              rep.StreamBytesN,
		TotalByteComparisons:      rep.TotalByteComparisons,
		TotalSixRussianBlockSkips: rep.TotalSixRussianBlockSkips,
		TotalPeriodicPrefixSkips:  rep.TotalPeriodicPrefixSkips,
		TotalWindowShifts:         rep.TotalWindowShifts,
		MaxCompsPerByte:           rep.MaxCompsPerByte,
		TotalHeapWorkspaceBytes:   rep.TotalHeapWorkspaceBytes,
		TotalMatchesFound:         rep.TotalMatchesFound,
		WarnMatchesCount:          rep.WarnMatchesCount,
		CriticalMatchesCount:      rep.CriticalMatchesCount,
		WeightedRiskScore:         rep.WeightedRiskScore,
		RiskCap:                   rep.RiskCap,
		RiskUtilizationPct:        rep.RiskUtilizationPct,
		ClampedRiskRingPct:        rep.ClampedRiskRingPct,
		ClampedAssurancePct:       clampPctInt(float64(rep.AssuranceScorePct)),
		ConstantWorkspaceAllOK:    rep.ConstantWorkspaceAllOK,
		TwoNComparisonAllOK:       rep.TwoNComparisonAllOK,
		BruteForceOracleExactOK:   rep.BruteForceOracleExactOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		RuleStats:                 stats,
		Verdict:                   rep.Verdict,
		GateCrochemoreGalilSafe:   rep.GateCrochemoreGalilSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		CertifiedBy:               actor.Email,
		CertifiedAt:               time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableCrochemoreGalilProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   resolvedSrvID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.CrochemoreGalilProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "crochemoregalil_proof", rec.ProofID, "crochemoregalil.certify", "allow",
		fmt.Sprintf("CrochemoreGalil(569th) %s (%s) verdict=%s comps=%d skips=%d host=%v",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalByteComparisons, rec.TotalSixRussianBlockSkips, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgCrochemoreGalilProofs lists Crochemore-Galil (569th) proofs newest-first.
func (s *Service) ListOrgCrochemoreGalilProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.CrochemoreGalilProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "crochemoregalil.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.CrochemoreGalilProofRecord](ctx, s.Core.DB, domain.TableCrochemoreGalilProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (570th Milestone!): Sleator & Tarjan (1983) Dynamic-Tree Flow (/networking + HostAgent)
// ============================================================================

// RunSleatorTarjanFlowInput configures a Sleator-Tarjan (570th Milestone) dynamic-tree flow run.
type RunSleatorTarjanFlowInput struct {
	OrgID        string `json:"org_id"`
	ServerID     string `json:"server_id,omitempty"`
	TopologyName string `json:"topology_name"`
	Preset       string `json:"preset"`
}

// RunOrgSleatorTarjanFlowCertify executes Sleator & Tarjan's (570th Milestone) dynamic-tree
// blocking-flow & min-cut certifier and co-verifies on the enrolled HostAgent when online.
func (s *Service) RunOrgSleatorTarjanFlowCertify(ctx context.Context, actor *domain.User, in RunSleatorTarjanFlowInput) (domain.SleatorTarjanFlowProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "sleatortarjanflow.certify")
	if err != nil {
		return domain.SleatorTarjanFlowProofRecord{}, err
	}

	spec := sleatortarjanflow.PresetSleatorTarjanFlowSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TopologyName))
	rep, err := sleatortarjanflow.CertifySleatorTarjanFlow(spec)
	if err != nil {
		return domain.SleatorTarjanFlowProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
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
			var hResp agent.CertifyHostSleatorTarjanFlowResp
			if invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "CertifyHostSleatorTarjanFlow",
				agent.CertifyHostSleatorTarjanFlowReq{Spec: spec}, &hResp,
				rpc.CallOptions{Version: agent.AgentContractV2}) == nil &&
				hResp.Report.ProofDigestSHA256 == rep.ProofDigestSHA256 {
				hostVerified = true
			}
			_ = rpcCli.Close()
		}
	}

	crossing := make([]domain.SleatorTarjanCrossingRecordItem, len(rep.SaturatedCrossingArcs))
	for i, c := range rep.SaturatedCrossingArcs {
		crossing[i] = domain.SleatorTarjanCrossingRecordItem{
			FromNode:     c.FromNode,
			ToNode:       c.ToNode,
			CapacityGbps: c.CapacityGbps,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.SleatorTarjanFlowProofRecord{
		ProofID:                    rep.ProofID + "_" + genID("stf")[4:10],
		OrgID:                      org.OrgID,
		ServerID:                   resolvedSrvID,
		PrimitiveOrdinal:           rep.PrimitiveOrdinal,
		TopologyName:               rep.TopologyName,
		Preset:                     rep.Preset,
		SourceNode:                 rep.SourceNode,
		SinkNode:                   rep.SinkNode,
		VerticesCount:              rep.VerticesCount,
		DirectedEdgesCount:         rep.DirectedEdgesCount,
		LevelGraphPhases:           rep.LevelGraphPhases,
		DynamicTreeLinkOps:         rep.DynamicTreeLinkOps,
		DynamicTreeCutOps:          rep.DynamicTreeCutOps,
		DynamicTreeSplayRotations:  rep.DynamicTreeSplayRotations,
		DynamicTreePathAugments:    rep.DynamicTreePathAugments,
		CertifiedMaxFlowGbps:       rep.CertifiedMaxFlowGbps,
		CertifiedMinCutGbps:        rep.CertifiedMinCutGbps,
		EdmondsKarpOracleFlowGbps:  rep.EdmondsKarpOracleFlowGbps,
		DemandFloorGbps:            rep.DemandFloorGbps,
		PartitionSourceSideS:       rep.PartitionSourceSideS,
		PartitionSinkSideT:         rep.PartitionSinkSideT,
		SaturatedCrossingArcs:      crossing,
		RiskUtilizationPct:         rep.RiskUtilizationPct,
		ClampedRiskRingPct:         rep.ClampedRiskRingPct,
		ClampedAssurancePct:        clampPctInt(float64(rep.AssuranceScorePct)),
		MaxFlowEqualsMinCutOK:      rep.MaxFlowEqualsMinCutOK,
		FlowConservationValidOK:    rep.FlowConservationValidOK,
		DynamicTreeInvariantsAllOK: rep.DynamicTreeInvariantsAllOK,
		EdmondsKarpExactMatchOK:    rep.EdmondsKarpExactMatchOK,
		AssuranceScorePct:          rep.AssuranceScorePct,
		HostAgentVerified:          hostVerified,
		Diagnostic:                 rep.Diagnostic,
		Verdict:                    rep.Verdict,
		GateSleatorTarjanSafe:      rep.GateSleatorTarjanSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		CertifiedBy:                actor.Email,
		CertifiedAt:                time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSleatorTarjanFlowProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   resolvedSrvID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.SleatorTarjanFlowProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "sleatortarjanflow_proof", rec.ProofID, "sleatortarjanflow.certify", "allow",
		fmt.Sprintf("SleatorTarjanFlow(570th Milestone) %s (%s) verdict=%s minCut=%d/%d Gbps splay=%d host=%v",
			rec.TopologyName, rec.Preset, rec.Verdict, rec.CertifiedMinCutGbps, rec.DemandFloorGbps, rec.DynamicTreeSplayRotations, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgSleatorTarjanFlowProofs lists Sleator-Tarjan (570th Milestone) proofs newest-first.
func (s *Service) ListOrgSleatorTarjanFlowProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.SleatorTarjanFlowProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "sleatortarjanflow.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.SleatorTarjanFlowProofRecord](ctx, s.Core.DB, domain.TableSleatorTarjanFlowProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (571st): Iliopoulos et al. (2011/2014) Three-Squares & Prefix-Normal Runs (/observability)
// ============================================================================

// RunIliopoulosRunsInput configures an Iliopoulos et al. (571st) Three-Squares & Prefix-Normal Runs scan.
type RunIliopoulosRunsInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgIliopoulosRunsScan executes Iliopoulos et al.'s (571st) Three-Squares & Prefix-Normal Runs scan.
func (s *Service) RunOrgIliopoulosRunsScan(ctx context.Context, actor *domain.User, in RunIliopoulosRunsInput) (domain.IliopoulosRunsScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "iliopoulosruns.scan")
	if err != nil {
		return domain.IliopoulosRunsScanRecord{}, err
	}

	spec := iliopoulosruns.PresetIliopoulosRunsSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := iliopoulosruns.ScanIliopoulosRuns(spec)
	if err != nil {
		return domain.IliopoulosRunsScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	streams := make([]domain.IliopoulosStreamRecordItem, len(rep.StreamAudits))
	for i, sa := range rep.StreamAudits {
		streams[i] = domain.IliopoulosStreamRecordItem{
			StreamID:                       sa.StreamID,
			LengthN:                        sa.LengthN,
			Severity:                       sa.Severity,
			CoStartingPrimitiveSquaresMax:  sa.CoStartingPrimitiveSquaresMax,
			ThreeSquaresTriplesChecked:     sa.ThreeSquaresTriplesChecked,
			MaximalRunsCount:               sa.MaximalRunsCount,
			MaxRunExponent:                 sa.MaxRunExponent,
			PrefixNormalDominantDensityPct: sa.PrefixNormalDominantDensityPct,
			ThreeSquaresLemmaAllOK:         sa.ThreeSquaresLemmaAllOK,
			RunsLessThanNOK:                sa.RunsLessThanNOK,
			PrefixNormalEnvelopeMonotoneOK: sa.PrefixNormalEnvelopeMonotoneOK,
			OracleExactMatchOK:             sa.OracleExactMatchOK,
			StormTriggered:                 sa.StormTriggered,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.IliopoulosRunsScanRecord{
		ScanID:                        rep.ScanID + "_" + genID("ilr")[4:10],
		OrgID:                         org.OrgID,
		PrimitiveOrdinal:              rep.PrimitiveOrdinal,
		ScannerName:                   rep.ScannerName,
		Preset:                        rep.Preset,
		StreamsCount:                  rep.StreamsCount,
		TotalTraceBytesN:              rep.TotalTraceBytesN,
		TotalThreeSquaresTriples:      rep.TotalThreeSquaresTriples,
		MaxCoStartingPrimitiveSquares: rep.MaxCoStartingPrimitiveSquares,
		TotalMaximalRuns:              rep.TotalMaximalRuns,
		MaxObservedExponent:           rep.MaxObservedExponent,
		TriggeredStormStreams:         rep.TriggeredStormStreams,
		WarnStreamsCount:              rep.WarnStreamsCount,
		CriticalStreamsCount:          rep.CriticalStreamsCount,
		WeightedAnomalyScore:          rep.WeightedAnomalyScore,
		AnomalyScoreCap:               rep.AnomalyScoreCap,
		ScoreUtilizationPct:           rep.ScoreUtilizationPct,
		ClampedScoreRingPct:           rep.ClampedScoreRingPct,
		ClampedHealthPct:              clampPctInt(float64(rep.HealthScorePct)),
		ThreeSquaresLemmaAllOK:        rep.ThreeSquaresLemmaAllOK,
		RunsLessThanNAllOK:            rep.RunsLessThanNAllOK,
		PrefixNormalMonotoneAllOK:     rep.PrefixNormalMonotoneAllOK,
		BruteForceOracleExactAllOK:    rep.BruteForceOracleExactAllOK,
		HealthScorePct:                rep.HealthScorePct,
		Diagnostic:                    rep.Diagnostic,
		StreamAudits:                  streams,
		Verdict:                       rep.Verdict,
		GateIliopoulosRunsSafe:        rep.GateIliopoulosRunsSafe,
		ProofDigestSHA256:             rep.ProofDigestSHA256,
		ProofHeadHex:                  headHex,
		ProofTailHex:                  tailHex,
		ScannedBy:                     actor.Email,
		ScannedAt:                     time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableIliopoulosRunsScans, rec.ScanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.IliopoulosRunsScanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "iliopoulosruns_scan", rec.ScanID, "iliopoulosruns.scan", "allow",
		fmt.Sprintf("IliopoulosRuns(571st) %s (%s) verdict=%s runs=%d triples=%d",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalMaximalRuns, rec.TotalThreeSquaresTriples))
	return rec, nil
}

// ListOrgIliopoulosRunsScans lists IliopoulosRuns (571st) scans newest-first.
func (s *Service) ListOrgIliopoulosRunsScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.IliopoulosRunsScanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "iliopoulosruns.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.IliopoulosRunsScanRecord](ctx, s.Core.DB, domain.TableIliopoulosRunsScans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (572nd): Brezinski (1980) Thiele Continued-Fraction Extrapolator (/billing)
// ============================================================================

// RunBrezinskiThieleInput configures a Brezinski (572nd) Thiele continued-fraction FinOps plan.
type RunBrezinskiThieleInput struct {
	OrgID       string `json:"org_id"`
	PlannerName string `json:"planner_name"`
	Preset      string `json:"preset"`
}

// RunOrgBrezinskiThieleSolve executes Brezinski's (572nd) Thiele continued-fraction solver.
func (s *Service) RunOrgBrezinskiThieleSolve(ctx context.Context, actor *domain.User, in RunBrezinskiThieleInput) (domain.BrezinskiThielePlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "brezinskithiele.solve")
	if err != nil {
		return domain.BrezinskiThielePlanRecord{}, err
	}

	spec := brezinskithiele.PresetBrezinskiThieleSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PlannerName))
	rep, err := brezinskithiele.SolveBrezinskiThiele(spec)
	if err != nil {
		return domain.BrezinskiThielePlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	channels := make([]domain.BrezinskiThieleChannelRecordItem, len(rep.ChannelAudits))
	for i, ca := range rep.ChannelAudits {
		channels[i] = domain.BrezinskiThieleChannelRecordItem{
			ChannelName:               ca.ChannelName,
			ConvergenceKind:           ca.ConvergenceKind,
			TermsCountN:               ca.TermsCountN,
			SelectedContinuedDepthK:   ca.SelectedContinuedDepthK,
			RawLastPartialSumUSD:      ca.RawLastPartialSumUSD,
			AitkenDelta2USD:           ca.AitkenDelta2USD,
			ThieleEvenRationalUSD:     ca.ThieleEvenRationalUSD,
			ThieleBestExtrapolatedUSD: ca.ThieleBestExtrapolatedUSD,
			ExactLimitUSD:             ca.ExactLimitUSD,
			RawTailAbsErr:             ca.RawTailAbsErr,
			AitkenAbsErr:              ca.AitkenAbsErr,
			ThieleBestAbsErr:          ca.ThieleBestAbsErr,
			GainOverRawRatio:          ca.GainOverRawRatio,
			GainOverAitkenRatio:       ca.GainOverAitkenRatio,
			ClampedSpendSharePct:      ca.ClampedSpendSharePct,
			InterpolationExactNodesOK: ca.InterpolationExactNodesOK,
			OutperformsAitkenAndRawOK: ca.OutperformsAitkenAndRawOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.BrezinskiThielePlanRecord{
		PlanID:                     rep.PlanID + "_" + genID("bzt")[4:10],
		OrgID:                      org.OrgID,
		PrimitiveOrdinal:           rep.PrimitiveOrdinal,
		PlannerName:                rep.PlannerName,
		Preset:                     rep.Preset,
		ChannelsCount:              rep.ChannelsCount,
		TotalPartialSumsEvaluated:  rep.TotalPartialSumsEvaluated,
		TotalReciprocalDifferences: rep.TotalReciprocalDifferences,
		TotalRawLastPartialUSD:     rep.TotalRawLastPartialUSD,
		ProjectedMonthlySpendUSD:   rep.ProjectedMonthlySpendUSD,
		WindowBudgetCapUSD:         rep.WindowBudgetCapUSD,
		MaxRawTailAbsErr:           rep.MaxRawTailAbsErr,
		MaxAitkenAbsErr:            rep.MaxAitkenAbsErr,
		MaxThieleAbsErr:            rep.MaxThieleAbsErr,
		MinGainOverAitkenRatio:     rep.MinGainOverAitkenRatio,
		SpendUtilizationPct:        rep.SpendUtilizationPct,
		ClampedSpendRingPct:        rep.ClampedSpendRingPct,
		ClampedAssurancePct:        clampPctInt(float64(rep.AssuranceScorePct)),
		InterpolationNodesAllOK:    rep.InterpolationNodesAllOK,
		ThieleOutperformsAitkenOK:  rep.ThieleOutperformsAitkenOK,
		AssuranceScorePct:          rep.AssuranceScorePct,
		Diagnostic:                 rep.Diagnostic,
		ChannelAudits:              channels,
		Verdict:                    rep.Verdict,
		GateBrezinskiThieleSafe:    rep.GateBrezinskiThieleSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		SolvedBy:                   actor.Email,
		SolvedAt:                   time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBrezinskiThielePlans, rec.PlanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.BrezinskiThielePlanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "brezinskithiele_plan", rec.PlanID, "brezinskithiele.solve", "allow",
		fmt.Sprintf("BrezinskiThiele(572nd) %s (%s) verdict=%s thiele=$%.2f/$%.2f raw=$%.2f",
			rec.PlannerName, rec.Preset, rec.Verdict, rec.ProjectedMonthlySpendUSD, rec.WindowBudgetCapUSD, rec.TotalRawLastPartialUSD))
	return rec, nil
}

// ListOrgBrezinskiThielePlans lists Brezinski (572nd) Thiele continued-fraction plans newest-first.
func (s *Service) ListOrgBrezinskiThielePlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.BrezinskiThielePlanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "brezinskithiele.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BrezinskiThielePlanRecord](ctx, s.Core.DB, domain.TableBrezinskiThielePlans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}

// ============================================================================
// Deliverable 2: Multi-Host Rolling Agent Self-Upgrade & Watchdog Rollback Coordinator
// ============================================================================

// RollingSSHAgentUpgradeTarget pairs an enrolled ServerID with its SSHAgentUpgradeSpec.
type RollingSSHAgentUpgradeTarget struct {
	ServerID string              `json:"server_id"`
	Spec     SSHAgentUpgradeSpec `json:"spec"`
}

// RollingUpgradeClusterAgentsViaSSH executes sequential, zero-downtime SIGUSR1 OpenSSH upgrades
// across multiple enrolled Linux hosts:
//   - Pre-compiles shared Linux rawxforge-agent binaries once per (arch, targetVersion) when CandidateBinaryPath is unset.
//   - Runs on-host 16-tick health watchdogs on each target; if any host fails and rolls back (.prev) and haltOnRollback is true,
//     immediately halts the rolling wave before touching remaining fleet hosts.
//   - Verifies live InspectHost health across every target host after completion.
func (s *Service) RollingUpgradeClusterAgentsViaSSH(
	ctx context.Context,
	actor *domain.User,
	orgID string,
	targets []RollingSSHAgentUpgradeTarget,
	haltOnRollback bool,
) (domain.RollingClusterAgentUpgradeReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleAdmin, "server.rolling_ssh_upgrade_agents")
	if err != nil {
		return domain.RollingClusterAgentUpgradeReport{}, err
	}
	if len(targets) == 0 {
		return domain.RollingClusterAgentUpgradeReport{}, fmt.Errorf("%w: at least one target host is required", ErrInvalidInput)
	}

	builtCache := make(map[string]string)
	var hostReports []domain.ServerAgentUpgradeReport
	var rolledBackID string
	var abortedIDs []string
	var firstRollbackErr error
	upgradedCnt := 0
	targetVer := ""

	for i, tgt := range targets {
		sid := strings.TrimSpace(tgt.ServerID)
		srv, serr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, sid, org.OrgID)
		if serr != nil {
			return domain.RollingClusterAgentUpgradeReport{}, ErrNotFound
		}
		spec := tgt.Spec
		if strings.TrimSpace(spec.TargetVersion) == "" {
			spec.TargetVersion = "rawxforge-agent/1.2.0"
		}
		if targetVer == "" {
			targetVer = spec.TargetVersion
		}
		if strings.TrimSpace(spec.CandidateBinaryPath) == "" {
			arch := defaultStr(srv.Arch, "amd64")
			cacheKey := arch + "|" + spec.TargetVersion
			if cachedPath, ok := builtCache[cacheKey]; ok {
				spec.CandidateBinaryPath = cachedPath
			} else {
				builtPath, _, bErr := s.BuildLinuxAgentBinaryWithVersion(ctx, arch, spec.TargetVersion)
				if bErr != nil {
					return domain.RollingClusterAgentUpgradeReport{}, bErr
				}
				builtCache[cacheKey] = builtPath
				spec.CandidateBinaryPath = builtPath
			}
		}

		rep, uErr := s.UpgradeServerAgentViaSSH(ctx, actor, org.OrgID, sid, spec)
		if uErr != nil {
			if errors.Is(uErr, ErrAgentUpgradeRolledBack) {
				hostReports = append(hostReports, rep)
				rolledBackID = sid
				firstRollbackErr = uErr
				if haltOnRollback {
					for j := i + 1; j < len(targets); j++ {
						abortedIDs = append(abortedIDs, strings.TrimSpace(targets[j].ServerID))
					}
					break
				}
				continue
			}
			return domain.RollingClusterAgentUpgradeReport{}, uErr
		}
		hostReports = append(hostReports, rep)
		upgradedCnt++
	}

	allHealthy := true
	for _, tgt := range targets {
		srv, serr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, strings.TrimSpace(tgt.ServerID), org.OrgID)
		if serr != nil {
			allHealthy = false
			continue
		}
		cli, derr := s.dialServerAgent(ctx, org.OrgID, srv)
		if derr != nil {
			allHealthy = false
			continue
		}
		var insp agent.InspectHostResp
		iErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "InspectHost", agent.InspectHostReq{}, &insp, rpc.CallOptions{Version: agent.AgentContractV2})
		_ = cli.Close()
		if iErr != nil || insp.HostID == "" {
			allHealthy = false
		}
	}

	out := domain.RollingClusterAgentUpgradeReport{
		OrgID:               org.OrgID,
		TargetVersion:       targetVer,
		TotalTargets:        len(targets),
		UpgradedCount:       upgradedCnt,
		RolledBackServerID:  rolledBackID,
		AbortedRemainingIDs: abortedIDs,
		HostReports:         hostReports,
		AllHealthyAfter:     allHealthy,
		CompletedAt:         time.Now().UTC(),
	}
	if firstRollbackErr != nil {
		s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "organization", org.OrgID, "server.rolling_ssh_upgrade_agents", "deny",
			fmt.Sprintf("rolling agent upgrade halted on %s watchdog rollback; aborted=%v allHealthy=%v", rolledBackID, abortedIDs, allHealthy))
		return out, firstRollbackErr
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "organization", org.OrgID, "server.rolling_ssh_upgrade_agents", "allow",
		fmt.Sprintf("completed rolling SSH agent upgrade to %s across %d/%d hosts", targetVer, upgradedCnt, len(targets)))
	return out, nil
}

// ============================================================================
// Deliverable 3: Relocated-Control-Plane DR Archive Re-Anchoring & Live Host Token Re-Binding
// ============================================================================

// RelocatedControlPlaneRebindInput configures post-DR archive path re-anchoring and scoped agent token rotation.
type RelocatedControlPlaneRebindInput struct {
	OrgID               string        `json:"org_id"`
	RotationGraceTTL    time.Duration `json:"rotation_grace_ttl,omitempty"`
	FinalizeImmediately bool          `json:"finalize_immediately,omitempty"`
}

// ReconcileRelocatedControlPlaneAndRebindHosts reconciles a restored RawXForge control plane running
// in a relocated DataDir:
//  1. Re-anchors Artifact.ArchivePath and BackupRecord.ArchivePath into the new s.DataDir when old host paths no longer exist.
//  2. Rotates every online enrolled server's scoped agent token over mTLS-pinned RPC (and optionally finalizes immediate revocation
//     of pre-DR tokens via FinalizeServerTokenRotation so an old/compromised control-plane host loses access immediately).
//  3. Verifies live InspectHost connectivity using the freshly rotated credentials.
func (s *Service) ReconcileRelocatedControlPlaneAndRebindHosts(
	ctx context.Context,
	actor *domain.User,
	in RelocatedControlPlaneRebindInput,
) (domain.RelocatedControlPlaneRebindReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleAdmin, "platform.relocated_dr_rebind")
	if err != nil {
		return domain.RelocatedControlPlaneRebindReport{}, err
	}

	reanchoredArts := 0
	for _, art := range queryByOrg[domain.Artifact](ctx, s.Core.DB, domain.TableArtifacts, org.OrgID) {
		if strings.TrimSpace(art.ArchivePath) == "" {
			continue
		}
		candidate := filepath.Join(s.DataDir, "artifacts", "archives", filepath.Base(art.ArchivePath))
		if filepath.Clean(art.ArchivePath) != filepath.Clean(candidate) {
			if st, serr := os.Stat(candidate); serr == nil && !st.IsDir() {
				art.ArchivePath = candidate
				raw, _ := json.Marshal(art)
				_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
					return txUpsertMap(tx, domain.TableArtifacts, art.ArtifactID, map[string]string{
						"org_id":          org.OrgID,
						"service_id":      art.ServiceID,
						"manifest_digest": art.ManifestDigest,
						"record_json":     string(raw),
					})
				})
				reanchoredArts++
			}
		}
	}

	reanchoredBkps := 0
	for _, bkp := range queryByOrg[domain.BackupRecord](ctx, s.Core.DB, domain.TableBackups, org.OrgID) {
		if strings.TrimSpace(bkp.ArchivePath) == "" {
			continue
		}
		baseName := filepath.Base(bkp.ArchivePath)
		var matched string
		for _, cand := range []string{
			filepath.Join(s.DataDir, "backups", org.OrgID, baseName),
			filepath.Join(s.DataDir, "backups", baseName),
		} {
			if st, serr := os.Stat(cand); serr == nil && !st.IsDir() {
				matched = cand
				break
			}
		}
		if matched != "" && filepath.Clean(bkp.ArchivePath) != filepath.Clean(matched) {
			bkp.ArchivePath = matched
			raw, _ := json.Marshal(bkp)
			_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
				return txUpsertMap(tx, domain.TableBackups, bkp.BackupID, map[string]string{
					"org_id":      org.OrgID,
					"env_id":      bkp.EnvID,
					"record_json": string(raw),
				})
			})
			reanchoredBkps++
		}
	}

	grace := in.RotationGraceTTL
	if grace <= 0 {
		grace = 5 * time.Minute
	}

	var rotatedIDs, finalizedIDs []string
	onlineVerified := 0
	for _, srv := range queryByOrg[domain.Server](ctx, s.Core.DB, domain.TableServers, org.OrgID) {
		if srv.State != domain.ServerOnline {
			continue
		}
		if _, _, rErr := s.RotateServerToken(ctx, actor, org.OrgID, srv.ServerID, grace); rErr != nil {
			return domain.RelocatedControlPlaneRebindReport{}, fmt.Errorf("rotate token on %s after DR restore: %w", srv.Name, rErr)
		}
		rotatedIDs = append(rotatedIDs, srv.ServerID)
		if in.FinalizeImmediately {
			if fErr := s.FinalizeServerTokenRotation(ctx, org.OrgID, srv.ServerID); fErr != nil {
				return domain.RelocatedControlPlaneRebindReport{}, fmt.Errorf("finalize token rotation on %s: %w", srv.Name, fErr)
			}
			finalizedIDs = append(finalizedIDs, srv.ServerID)
		}

		updatedSrv, serr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srv.ServerID, org.OrgID)
		if serr == nil {
			if cli, derr := s.dialServerAgent(ctx, org.OrgID, updatedSrv); derr == nil {
				var insp agent.InspectHostResp
				if invokeAgentRPC(ctx, cli, agent.AgentServiceName, "InspectHost", agent.InspectHostReq{}, &insp, rpc.CallOptions{Version: agent.AgentContractV2}) == nil && insp.HostID != "" {
					onlineVerified++
				}
				_ = cli.Close()
			}
		}
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "organization", org.OrgID, "platform.relocated_dr_rebind", "allow",
		fmt.Sprintf("rebound relocated control plane (%s): artifacts=%d backups=%d rotated=%v finalized=%v online=%d",
			s.DataDir, reanchoredArts, reanchoredBkps, rotatedIDs, finalizedIDs, onlineVerified))

	return domain.RelocatedControlPlaneRebindReport{
		OrgID:                    org.OrgID,
		RelocatedDataDir:         s.DataDir,
		ReanchoredArtifactsCount: reanchoredArts,
		ReanchoredBackupsCount:   reanchoredBkps,
		RotatedServerIDs:         rotatedIDs,
		GraceExpiredServerIDs:    finalizedIDs,
		OnlineVerifiedHostsCount: onlineVerified,
		CompletedAt:              time.Now().UTC(),
	}, nil
}
