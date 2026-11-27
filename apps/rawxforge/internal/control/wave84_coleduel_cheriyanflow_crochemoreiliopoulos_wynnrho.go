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
	"github.com/ericsonweah/rawgo/primitives/cheriyanflow"
	"github.com/ericsonweah/rawgo/primitives/coleduel"
	"github.com/ericsonweah/rawgo/primitives/crochemoreiliopoulos"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/wynnrho"
)

// ============================================================================
// Pillar 1 (557th): Cole (1994) <=3N BM & <=2N Witness-Duel Scanner (/servers + HostAgent)
// ============================================================================

// RunColeDuelInput configures a Cole (557th) host comparison-bound LSM run.
type RunColeDuelInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgColeDuelCertify executes Cole (557th) co-verified on HostAgent.
func (s *Service) RunOrgColeDuelCertify(ctx context.Context, actor *domain.User, in RunColeDuelInput) (domain.ColeDuelProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "coleduel.certify")
	if err != nil {
		return domain.ColeDuelProofRecord{}, err
	}

	spec := coleduel.PresetColeDuelSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	var rep *coleduel.ColeDuelReport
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
			var hResp agent.CertifyHostColeDuelResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostColeDuel", agent.CertifyHostColeDuelReq{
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
		localRep, cErr := coleduel.CertifyColeDuel(spec)
		if cErr != nil {
			return domain.ColeDuelProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	stats := make([]domain.ColeDuelRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		stats[i] = domain.ColeDuelRuleRecordItem{
			SigID:                rs.SigID,
			Pattern:              rs.Pattern,
			PatternLenM:          rs.PatternLenM,
			MinPeriodP:           rs.MinPeriodP,
			Severity:             rs.Severity,
			DuelEliminations:     rs.DuelEliminations,
			FrontierSkips:        rs.FrontierSkips,
			DuelByteProbes:       rs.DuelByteProbes,
			BMComparisons:        rs.BMComparisons,
			BMShiftsExecuted:     rs.BMShiftsExecuted,
			MatchesFound:         rs.MatchesFound,
			ColeThreeNBoundOK:    rs.ColeThreeNBoundOK,
			DuelTwoNBoundOK:      rs.DuelTwoNBoundOK,
			BMAndOracleExactOK:   rs.BMAndOracleExactOK,
			BMComparisonsPerByte: rs.BMComparisonsPerByte,
			DuelProbesPerByte:    rs.DuelProbesPerByte,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.ColeDuelProofRecord{
		ProofID:                 rep.ProofID + "_" + genID("cld")[4:10],
		OrgID:                   org.OrgID,
		ServerID:                serverID,
		PrimitiveOrdinal:        rep.PrimitiveOrdinal,
		ScannerName:             rep.ScannerName,
		Preset:                  rep.Preset,
		SignaturesCount:         rep.SignaturesCount,
		StreamBytesN:            rep.StreamBytesN,
		TotalDuelEliminations:   rep.TotalDuelEliminations,
		TotalFrontierSkips:      rep.TotalFrontierSkips,
		TotalDuelByteProbes:     rep.TotalDuelByteProbes,
		TotalBMComparisons:      rep.TotalBMComparisons,
		MaxBMCompsPerByte:       rep.MaxBMCompsPerByte,
		MaxDuelProbesPerByte:    rep.MaxDuelProbesPerByte,
		TotalMatchesFound:       rep.TotalMatchesFound,
		WarnMatchesCount:        rep.WarnMatchesCount,
		CriticalMatchesCount:    rep.CriticalMatchesCount,
		WeightedRiskScore:       rep.WeightedRiskScore,
		RiskCap:                 rep.RiskCap,
		RiskUtilizationPct:      rep.RiskUtilizationPct,
		ClampedRiskRingPct:      rep.ClampedRiskRingPct,
		ClampedAssurancePct:     clampPctInt(float64(rep.AssuranceScorePct)),
		ColeThreeNBoundAllOK:    rep.ColeThreeNBoundAllOK,
		DuelTwoNBoundAllOK:      rep.DuelTwoNBoundAllOK,
		BruteForceOracleExactOK: rep.BruteForceOracleExactOK,
		AssuranceScorePct:       rep.AssuranceScorePct,
		HostAgentVerified:       hostVerified,
		Diagnostic:              rep.Diagnostic,
		RuleStats:               stats,
		Verdict:                 rep.Verdict,
		GateColeDuelSafe:        rep.GateColeDuelSafe,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		CertifiedBy:             actor.Email,
		CertifiedAt:             time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableColeDuelProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.ColeDuelProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "coleduel_proof", rec.ProofID, "coleduel.certify", "allow",
		fmt.Sprintf("ColeDuel(557th) %s (%s) verdict=%s bmComps=%d duelProbes=%d host_agent=%v",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalBMComparisons, rec.TotalDuelByteProbes, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgColeDuelProofs lists Cole (557th) proofs newest-first.
func (s *Service) ListOrgColeDuelProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.ColeDuelProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "coleduel.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ColeDuelProofRecord](ctx, s.Core.DB, domain.TableColeDuelProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (558th): Cheriyan-Maheshwari (1989) O(V^2*sqrt(E)) Highest-Label Flow (/networking + HostAgent)
// ============================================================================

// RunCheriyanFlowInput configures a Cheriyan-Maheshwari (558th) highest-label preflow-push run.
type RunCheriyanFlowInput struct {
	OrgID        string `json:"org_id"`
	ServerID     string `json:"server_id,omitempty"`
	TopologyName string `json:"topology_name"`
	Preset       string `json:"preset"`
}

// RunOrgCheriyanFlowCertify executes Cheriyan-Maheshwari (558th) co-verified on HostAgent.
func (s *Service) RunOrgCheriyanFlowCertify(ctx context.Context, actor *domain.User, in RunCheriyanFlowInput) (domain.CheriyanFlowProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "cheriyanflow.certify")
	if err != nil {
		return domain.CheriyanFlowProofRecord{}, err
	}

	spec := cheriyanflow.PresetCheriyanFlowSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TopologyName))
	var rep *cheriyanflow.CheriyanFlowReport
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
			var hResp agent.CertifyHostCheriyanFlowResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostCheriyanFlow", agent.CertifyHostCheriyanFlowReq{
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
		localRep, cErr := cheriyanflow.CertifyCheriyanFlow(spec)
		if cErr != nil {
			return domain.CheriyanFlowProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	cross := make([]domain.CheriyanFlowCrossingRecordItem, len(rep.SaturatedCrossingArcs))
	for i, ca := range rep.SaturatedCrossingArcs {
		cross[i] = domain.CheriyanFlowCrossingRecordItem{
			FromNode:     ca.FromNode,
			ToNode:       ca.ToNode,
			CapacityGbps: ca.CapacityGbps,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.CheriyanFlowProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("chf")[4:10],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		PrimitiveOrdinal:          rep.PrimitiveOrdinal,
		TopologyName:              rep.TopologyName,
		Preset:                    rep.Preset,
		SourceNode:                rep.SourceNode,
		SinkNode:                  rep.SinkNode,
		VerticesCount:             rep.VerticesCount,
		DirectedEdgesCount:        rep.DirectedEdgesCount,
		HighestLabelDispatches:    rep.HighestLabelDispatches,
		SaturatingPushesCount:     rep.SaturatingPushesCount,
		NonsaturatingPushesCount:  rep.NonsaturatingPushesCount,
		RelabelOperationsCount:    rep.RelabelOperationsCount,
		GapEventsCount:            rep.GapEventsCount,
		GapCutVerticesCount:       rep.GapCutVerticesCount,
		CheriyanMaxFlowGbps:       rep.CheriyanMaxFlowGbps,
		CertifiedMinCutGbps:       rep.CertifiedMinCutGbps,
		EdmondsKarpOracleFlowGbps: rep.EdmondsKarpOracleFlowGbps,
		MinCutTargetGbps:          rep.MinCutTargetGbps,
		PartitionSourceSideS:      rep.PartitionSourceSideS,
		PartitionSinkSideT:        rep.PartitionSinkSideT,
		SaturatedCrossingArcs:     cross,
		RiskUtilizationPct:        rep.RiskUtilizationPct,
		ClampedRiskRingPct:        rep.ClampedRiskRingPct,
		ClampedAssurancePct:       clampPctInt(float64(rep.AssuranceScorePct)),
		CheriyanSubcubicBoundOK:   rep.CheriyanSubcubicBoundOK,
		MaxFlowEqualsMinCutOK:     rep.MaxFlowEqualsMinCutOK,
		FlowConservationValidOK:   rep.FlowConservationValidOK,
		EdmondsKarpExactMatchOK:   rep.EdmondsKarpExactMatchOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		Verdict:                   rep.Verdict,
		GateCheriyanFlowSafe:      rep.GateCheriyanFlowSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		CertifiedBy:               actor.Email,
		CertifiedAt:               time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableCheriyanFlowProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.CheriyanFlowProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "cheriyanflow_proof", rec.ProofID, "cheriyanflow.certify", "allow",
		fmt.Sprintf("CheriyanFlow(558th) %s (%s) verdict=%s minCut=%dGbps nonsat=%d gaps=%d host_agent=%v",
			rec.TopologyName, rec.Preset, rec.Verdict, rec.CertifiedMinCutGbps, rec.NonsaturatingPushesCount, rec.GapEventsCount, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgCheriyanFlowProofs lists Cheriyan-Maheshwari (558th) proofs newest-first.
func (s *Service) ListOrgCheriyanFlowProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.CheriyanFlowProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "cheriyanflow.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.CheriyanFlowProofRecord](ctx, s.Core.DB, domain.TableCheriyanFlowProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (559th): Crochemore-Iliopoulos (2014) Lyndon Maximal & Cubic Runs (/observability)
// ============================================================================

// RunCrochemoreIliopoulosInput configures a Crochemore et al. (559th) cubic-runs scan.
type RunCrochemoreIliopoulosInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgCrochemoreIliopoulosScan executes Crochemore et al. (559th) Lyndon maximal & cubic runs analysis.
func (s *Service) RunOrgCrochemoreIliopoulosScan(ctx context.Context, actor *domain.User, in RunCrochemoreIliopoulosInput) (domain.CrochemoreIliopoulosScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "crochemoreiliopoulos.scan")
	if err != nil {
		return domain.CrochemoreIliopoulosScanRecord{}, err
	}

	spec := crochemoreiliopoulos.PresetCrochemoreIliopoulosSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := crochemoreiliopoulos.ScanCrochemoreIliopoulos(spec)
	if err != nil {
		return domain.CrochemoreIliopoulosScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	streams := make([]domain.CrochemoreIliopoulosStreamRecordItem, len(rep.StreamAudits))
	for i, sa := range rep.StreamAudits {
		streams[i] = domain.CrochemoreIliopoulosStreamRecordItem{
			StreamID:             sa.StreamID,
			LengthN:              sa.LengthN,
			Severity:             sa.Severity,
			LyndonSeedsEvaluated: sa.LyndonSeedsEvaluated,
			MaximalRunsCount:     sa.MaximalRunsCount,
			CubicRunsCount:       sa.CubicRunsCount,
			MaxExponentObserved:  sa.MaxExponentObserved,
			SumOfExponents:       sa.SumOfExponents,
			CubicHalfNBoundOK:    sa.CubicHalfNBoundOK,
			RunsLessThanNOK:      sa.RunsLessThanNOK,
			OracleExactMatchOK:   sa.OracleExactMatchOK,
			CubicStormTriggered:  sa.CubicStormTriggered,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.CrochemoreIliopoulosScanRecord{
		ScanID:                       rep.ScanID + "_" + genID("cil")[4:10],
		OrgID:                        org.OrgID,
		PrimitiveOrdinal:             rep.PrimitiveOrdinal,
		ScannerName:                  rep.ScannerName,
		Preset:                       rep.Preset,
		StreamsCount:                 rep.StreamsCount,
		TotalTraceBytesN:             rep.TotalTraceBytesN,
		TotalLyndonSeedsEvaluated:    rep.TotalLyndonSeedsEvaluated,
		TotalMaximalRunsCount:        rep.TotalMaximalRunsCount,
		TotalCubicRunsCount:          rep.TotalCubicRunsCount,
		MaxObservedExponent:          rep.MaxObservedExponent,
		TriggeredStormStreams:        rep.TriggeredStormStreams,
		WarnStreamsCount:             rep.WarnStreamsCount,
		CriticalStreamsCount:         rep.CriticalStreamsCount,
		WeightedAnomalyScore:         rep.WeightedAnomalyScore,
		AnomalyScoreCap:              rep.AnomalyScoreCap,
		ScoreUtilizationPct:          rep.ScoreUtilizationPct,
		ClampedScoreRingPct:          rep.ClampedScoreRingPct,
		ClampedHealthPct:             clampPctInt(float64(rep.HealthScorePct)),
		CubicHalfNTheoremAllOK:       rep.CubicHalfNTheoremAllOK,
		RunsLessThanNAllOK:           rep.RunsLessThanNAllOK,
		LyndonOracleExactAllOK:       rep.LyndonOracleExactAllOK,
		HealthScorePct:               rep.HealthScorePct,
		Diagnostic:                   rep.Diagnostic,
		StreamAudits:                 streams,
		Verdict:                      rep.Verdict,
		GateCrochemoreIliopoulosSafe: rep.GateCrochemoreIliopoulosSafe,
		ProofDigestSHA256:            rep.ProofDigestSHA256,
		ProofHeadHex:                 headHex,
		ProofTailHex:                 tailHex,
		ScannedBy:                    actor.Email,
		ScannedAt:                    time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableCrochemoreIliopoulosScans, rec.ScanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.CrochemoreIliopoulosScanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "crochemoreiliopoulos_scan", rec.ScanID, "crochemoreiliopoulos.scan", "allow",
		fmt.Sprintf("CrochemoreIliopoulos(559th) %s (%s) verdict=%s runs=%d cubic=%d",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalMaximalRunsCount, rec.TotalCubicRunsCount))
	return rec, nil
}

// ListOrgCrochemoreIliopoulosScans lists Crochemore et al. (559th) scans newest-first.
func (s *Service) ListOrgCrochemoreIliopoulosScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.CrochemoreIliopoulosScanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "crochemoreiliopoulos.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.CrochemoreIliopoulosScanRecord](ctx, s.Core.DB, domain.TableCrochemoreIliopoulosScans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (560th MILESTONE!): Wynn (1956) Rational Rho-Algorithm (/billing)
// ============================================================================

// RunWynnRhoInput configures a 560th-Milestone Wynn Rho-Algorithm FinOps horizon plan.
type RunWynnRhoInput struct {
	OrgID       string `json:"org_id"`
	PlannerName string `json:"planner_name"`
	Preset      string `json:"preset"`
}

// RunOrgWynnRhoSolve executes Wynn's rational rho-algorithm (560th Milestone!) FinOps horizon solver.
func (s *Service) RunOrgWynnRhoSolve(ctx context.Context, actor *domain.User, in RunWynnRhoInput) (domain.WynnRhoPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "wynnrho.solve")
	if err != nil {
		return domain.WynnRhoPlanRecord{}, err
	}

	spec := wynnrho.PresetWynnRhoSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PlannerName))
	rep, err := wynnrho.SolveWynnRho(spec)
	if err != nil {
		return domain.WynnRhoPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	series := make([]domain.WynnRhoSeriesRecordItem, len(rep.SeriesAudits))
	for i, sa := range rep.SeriesAudits {
		series[i] = domain.WynnRhoSeriesRecordItem{
			SeriesName:                sa.SeriesName,
			ConvergenceKind:           sa.ConvergenceKind,
			TermsCountN:               sa.TermsCountN,
			SelectedEvenColumn2M:      sa.SelectedEvenColumn2M,
			LozengeNodesEvaluated:     sa.LozengeNodesEvaluated,
			RawLastPartialSumUSD:      sa.RawLastPartialSumUSD,
			AitkenDelta2USD:           sa.AitkenDelta2USD,
			WynnRhoAcceleratedUSD:     sa.WynnRhoAcceleratedUSD,
			ExactLimitUSD:             sa.ExactLimitUSD,
			RawTailAbsErr:             sa.RawTailAbsErr,
			AitkenAbsErr:              sa.AitkenAbsErr,
			WynnRhoAbsErr:             sa.WynnRhoAbsErr,
			GainOverRawRatio:          sa.GainOverRawRatio,
			GainOverAitkenRatio:       sa.GainOverAitkenRatio,
			ClampedSpendSharePct:      sa.ClampedSpendSharePct,
			OutperformsAitkenAndRawOK: sa.OutperformsAitkenAndRawOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.WynnRhoPlanRecord{
		PlanID:                    rep.PlanID + "_" + genID("wrh")[4:10],
		OrgID:                     org.OrgID,
		PrimitiveOrdinal:          rep.PrimitiveOrdinal,
		IsMilestone560:            rep.IsMilestone560,
		PlannerName:               rep.PlannerName,
		Preset:                    rep.Preset,
		SeriesCount:               rep.SeriesCount,
		TotalPartialSumsEvaluated: rep.TotalPartialSumsEvaluated,
		TotalLozengeNodes:         rep.TotalLozengeNodes,
		TotalRawLastPartialUSD:    rep.TotalRawLastPartialUSD,
		TotalWynnRhoUSD:           rep.TotalWynnRhoUSD,
		WindowBudgetCapUSD:        rep.WindowBudgetCapUSD,
		MaxRawTailAbsErr:          rep.MaxRawTailAbsErr,
		MaxAitkenAbsErr:           rep.MaxAitkenAbsErr,
		MaxWynnRhoAbsErr:          rep.MaxWynnRhoAbsErr,
		MinGainOverAitkenRatio:    rep.MinGainOverAitkenRatio,
		SpendUtilizationPct:       rep.SpendUtilizationPct,
		ClampedSpendRingPct:       rep.ClampedSpendRingPct,
		ClampedAssurancePct:       clampPctInt(float64(rep.AssuranceScorePct)),
		RationalThieleExactOK:     rep.RationalThieleExactOK,
		RhoOutperformsAitkenOK:    rep.RhoOutperformsAitkenOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		Diagnostic:                rep.Diagnostic,
		SeriesAudits:              series,
		Verdict:                   rep.Verdict,
		GateWynnRhoSafe:           rep.GateWynnRhoSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		SolvedBy:                  actor.Email,
		SolvedAt:                  time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableWynnRhoPlans, rec.PlanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.WynnRhoPlanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "wynnrho_plan", rec.PlanID, "wynnrho.solve", "allow",
		fmt.Sprintf("WynnRho(560th Milestone!) %s (%s) verdict=%s rho=$%.2f/$%.2f raw=$%.2f",
			rec.PlannerName, rec.Preset, rec.Verdict, rec.TotalWynnRhoUSD, rec.WindowBudgetCapUSD, rec.TotalRawLastPartialUSD))
	return rec, nil
}

// ListOrgWynnRhoPlans lists 560th-Milestone Wynn Rho-Algorithm plans newest-first.
func (s *Service) ListOrgWynnRhoPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.WynnRhoPlanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "wynnrho.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.WynnRhoPlanRecord](ctx, s.Core.DB, domain.TableWynnRhoPlans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
