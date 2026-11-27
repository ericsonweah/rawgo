package control

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/primitives/ahujaorlinflow"
	"github.com/ericsonweah/rawgo/primitives/bannaikubica"
	"github.com/ericsonweah/rawgo/primitives/breslauerduel"
	"github.com/ericsonweah/rawgo/primitives/levinutrans"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/sbom"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1 (561st): Breslauer-Galil & Colussi (1990/1991) Scanner (/servers + HostAgent)
// ============================================================================

// RunBreslauerDuelInput configures a Breslauer-Galil & Colussi (561st) host LSM run.
type RunBreslauerDuelInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgBreslauerDuelCertify executes BreslauerDuel (561st) co-verified on HostAgent.
func (s *Service) RunOrgBreslauerDuelCertify(ctx context.Context, actor *domain.User, in RunBreslauerDuelInput) (domain.BreslauerDuelProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "breslauerduel.certify")
	if err != nil {
		return domain.BreslauerDuelProofRecord{}, err
	}

	spec := breslauerduel.PresetBreslauerDuelSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	var rep *breslauerduel.BreslauerDuelReport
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
			var hResp agent.CertifyHostBreslauerDuelResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostBreslauerDuel", agent.CertifyHostBreslauerDuelReq{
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
		localRep, cErr := breslauerduel.CertifyBreslauerDuel(spec)
		if cErr != nil {
			return domain.BreslauerDuelProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	stats := make([]domain.BreslauerDuelRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		stats[i] = domain.BreslauerDuelRuleRecordItem{
			SigID:               rs.SigID,
			Pattern:             rs.Pattern,
			PatternLenM:         rs.PatternLenM,
			MinPeriodP:          rs.MinPeriodP,
			NoholesCount:        rs.NoholesCount,
			Severity:            rs.Severity,
			TournamentDuels:     rs.TournamentDuels,
			TournamentRoundsMax: rs.TournamentRoundsMax,
			FrontierSkips:       rs.FrontierSkips,
			DuelTotalProbes:     rs.DuelTotalProbes,
			ColussiComparisons:  rs.ColussiComparisons,
			MatchesFound:        rs.MatchesFound,
			ColussiThreeHalfNOK: rs.ColussiThreeHalfNOK,
			DuelTwoNBoundOK:     rs.DuelTwoNBoundOK,
			OracleExactMatchOK:  rs.OracleExactMatchOK,
			ColussiCompsPerByte: rs.ColussiCompsPerByte,
			DuelProbesPerByte:   rs.DuelProbesPerByte,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.BreslauerDuelProofRecord{
		ProofID:                 rep.ProofID + "_" + genID("brd")[4:10],
		OrgID:                   org.OrgID,
		ServerID:                serverID,
		PrimitiveOrdinal:        rep.PrimitiveOrdinal,
		ScannerName:             rep.ScannerName,
		Preset:                  rep.Preset,
		SignaturesCount:         rep.SignaturesCount,
		StreamBytesN:            rep.StreamBytesN,
		TotalTournamentDuels:    rep.TotalTournamentDuels,
		MaxParallelRounds:       rep.MaxParallelRounds,
		TotalFrontierSkips:      rep.TotalFrontierSkips,
		TotalDuelByteProbes:     rep.TotalDuelByteProbes,
		TotalColussiComparisons: rep.TotalColussiComparisons,
		MaxColussiCompsPerByte:  rep.MaxColussiCompsPerByte,
		MaxDuelProbesPerByte:    rep.MaxDuelProbesPerByte,
		TotalMatchesFound:       rep.TotalMatchesFound,
		WarnMatchesCount:        rep.WarnMatchesCount,
		CriticalMatchesCount:    rep.CriticalMatchesCount,
		WeightedRiskScore:       rep.WeightedRiskScore,
		RiskCap:                 rep.RiskCap,
		RiskUtilizationPct:      rep.RiskUtilizationPct,
		ClampedRiskRingPct:      rep.ClampedRiskRingPct,
		ClampedAssurancePct:     clampPctInt(float64(rep.AssuranceScorePct)),
		ColussiThreeHalfNAllOK:  rep.ColussiThreeHalfNAllOK,
		DuelTwoNBoundAllOK:      rep.DuelTwoNBoundAllOK,
		BruteForceOracleExactOK: rep.BruteForceOracleExactOK,
		AssuranceScorePct:       rep.AssuranceScorePct,
		HostAgentVerified:       hostVerified,
		Diagnostic:              rep.Diagnostic,
		RuleStats:               stats,
		Verdict:                 rep.Verdict,
		GateBreslauerDuelSafe:   rep.GateBreslauerDuelSafe,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		CertifiedBy:             actor.Email,
		CertifiedAt:             time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBreslauerDuelProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.BreslauerDuelProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "breslauerduel_proof", rec.ProofID, "breslauerduel.certify", "allow",
		fmt.Sprintf("BreslauerDuel(561st) %s (%s) verdict=%s colussiComps=%d duelProbes=%d host_agent=%v",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalColussiComparisons, rec.TotalDuelByteProbes, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgBreslauerDuelProofs lists BreslauerDuel (561st) proofs newest-first.
func (s *Service) ListOrgBreslauerDuelProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.BreslauerDuelProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "breslauerduel.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BreslauerDuelProofRecord](ctx, s.Core.DB, domain.TableBreslauerDuelProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (562nd): Ahuja & Orlin (1989) Excess-Scaling Flow (/networking + HostAgent)
// ============================================================================

// RunAhujaOrlinFlowInput configures an Ahuja-Orlin (562nd) excess-scaling preflow-push run.
type RunAhujaOrlinFlowInput struct {
	OrgID        string `json:"org_id"`
	ServerID     string `json:"server_id,omitempty"`
	TopologyName string `json:"topology_name"`
	Preset       string `json:"preset"`
}

// RunOrgAhujaOrlinFlowCertify executes AhujaOrlinFlow (562nd) co-verified on HostAgent.
func (s *Service) RunOrgAhujaOrlinFlowCertify(ctx context.Context, actor *domain.User, in RunAhujaOrlinFlowInput) (domain.AhujaOrlinFlowProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "ahujaorlinflow.certify")
	if err != nil {
		return domain.AhujaOrlinFlowProofRecord{}, err
	}

	spec := ahujaorlinflow.PresetAhujaOrlinFlowSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TopologyName))
	var rep *ahujaorlinflow.AhujaOrlinFlowReport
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
			var hResp agent.CertifyHostAhujaOrlinFlowResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostAhujaOrlinFlow", agent.CertifyHostAhujaOrlinFlowReq{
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
		localRep, cErr := ahujaorlinflow.CertifyAhujaOrlinFlow(spec)
		if cErr != nil {
			return domain.AhujaOrlinFlowProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	cross := make([]domain.AhujaOrlinFlowCrossingRecordItem, len(rep.SaturatedCrossingArcs))
	for i, ca := range rep.SaturatedCrossingArcs {
		cross[i] = domain.AhujaOrlinFlowCrossingRecordItem{
			FromNode:     ca.FromNode,
			ToNode:       ca.ToNode,
			CapacityGbps: ca.CapacityGbps,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.AhujaOrlinFlowProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("aof")[4:10],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		PrimitiveOrdinal:          rep.PrimitiveOrdinal,
		TopologyName:              rep.TopologyName,
		Preset:                    rep.Preset,
		SourceNode:                rep.SourceNode,
		SinkNode:                  rep.SinkNode,
		VerticesCount:             rep.VerticesCount,
		DirectedEdgesCount:        rep.DirectedEdgesCount,
		ScalingPhasesCount:        rep.ScalingPhasesCount,
		InitialDeltaGbps:          rep.InitialDeltaGbps,
		SaturatingPushesCount:     rep.SaturatingPushesCount,
		NonsaturatingPushesCount:  rep.NonsaturatingPushesCount,
		RelabelOperationsCount:    rep.RelabelOperationsCount,
		AhujaOrlinMaxFlowGbps:     rep.AhujaOrlinMaxFlowGbps,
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
		GateAhujaOrlinFlowSafe:    rep.GateAhujaOrlinFlowSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		CertifiedBy:               actor.Email,
		CertifiedAt:               time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableAhujaOrlinFlowProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.AhujaOrlinFlowProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "ahujaorlinflow_proof", rec.ProofID, "ahujaorlinflow.certify", "allow",
		fmt.Sprintf("AhujaOrlinFlow(562nd) %s (%s) verdict=%s minCut=%dGbps phases=%d nonsat=%d host_agent=%v",
			rec.TopologyName, rec.Preset, rec.Verdict, rec.CertifiedMinCutGbps, rec.ScalingPhasesCount, rec.NonsaturatingPushesCount, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgAhujaOrlinFlowProofs lists AhujaOrlinFlow (562nd) proofs newest-first.
func (s *Service) ListOrgAhujaOrlinFlowProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.AhujaOrlinFlowProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "ahujaorlinflow.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.AhujaOrlinFlowProofRecord](ctx, s.Core.DB, domain.TableAhujaOrlinFlowProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (563rd): Bannai et al. (2017) Lyndon-Tree Runs Theorem (/observability)
// ============================================================================

// RunBannaiKubicaInput configures a Bannai et al. (563rd) Lyndon-tree runs scan.
type RunBannaiKubicaInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgBannaiKubicaScan executes BannaiKubica (563rd) Lyndon-tree runs theorem analysis.
func (s *Service) RunOrgBannaiKubicaScan(ctx context.Context, actor *domain.User, in RunBannaiKubicaInput) (domain.BannaiKubicaScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "bannaikubica.scan")
	if err != nil {
		return domain.BannaiKubicaScanRecord{}, err
	}

	spec := bannaikubica.PresetBannaiKubicaSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := bannaikubica.ScanBannaiKubica(spec)
	if err != nil {
		return domain.BannaiKubicaScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	streams := make([]domain.BannaiKubicaStreamRecordItem, len(rep.StreamAudits))
	for i, sa := range rep.StreamAudits {
		streams[i] = domain.BannaiKubicaStreamRecordItem{
			StreamID:                   sa.StreamID,
			LengthN:                    sa.LengthN,
			Severity:                   sa.Severity,
			LyndonTreeNodesTotal:       sa.LyndonTreeNodesTotal,
			MaximalRunsCount:           sa.MaximalRunsCount,
			MaxExponentObserved:        sa.MaxExponentObserved,
			SumOfExponents:             sa.SumOfExponents,
			RunsLessThanNOK:            sa.RunsLessThanNOK,
			StandardFactorizationAllOK: sa.StandardFactorizationAllOK,
			EveryRunWitnessedOK:        sa.EveryRunWitnessedOK,
			OracleExactMatchOK:         sa.OracleExactMatchOK,
			PeriodicStormTriggered:     sa.PeriodicStormTriggered,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.BannaiKubicaScanRecord{
		ScanID:                     rep.ScanID + "_" + genID("bnk")[4:10],
		OrgID:                      org.OrgID,
		PrimitiveOrdinal:           rep.PrimitiveOrdinal,
		ScannerName:                rep.ScannerName,
		Preset:                     rep.Preset,
		StreamsCount:               rep.StreamsCount,
		TotalTraceBytesN:           rep.TotalTraceBytesN,
		TotalLyndonTreeNodes:       rep.TotalLyndonTreeNodes,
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
		RunsTheoremLessThanNAllOK:  rep.RunsTheoremLessThanNAllOK,
		LyndonTreeStdFactorAllOK:   rep.LyndonTreeStdFactorAllOK,
		EveryRunLRootWitnessAllOK:  rep.EveryRunLRootWitnessAllOK,
		BruteForceOracleExactAllOK: rep.BruteForceOracleExactAllOK,
		HealthScorePct:             rep.HealthScorePct,
		Diagnostic:                 rep.Diagnostic,
		StreamAudits:               streams,
		Verdict:                    rep.Verdict,
		GateBannaiKubicaSafe:       rep.GateBannaiKubicaSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		ScannedBy:                  actor.Email,
		ScannedAt:                  time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBannaiKubicaScans, rec.ScanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.BannaiKubicaScanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "bannaikubica_scan", rec.ScanID, "bannaikubica.scan", "allow",
		fmt.Sprintf("BannaiKubica(563rd) %s (%s) verdict=%s treeNodes=%d runs=%d",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalLyndonTreeNodes, rec.TotalMaximalRunsCount))
	return rec, nil
}

// ListOrgBannaiKubicaScans lists BannaiKubica (563rd) scans newest-first.
func (s *Service) ListOrgBannaiKubicaScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.BannaiKubicaScanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "bannaikubica.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BannaiKubicaScanRecord](ctx, s.Core.DB, domain.TableBannaiKubicaScans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (564th): Levin (1973) Rational Remainder t/u/v Transforms (/billing)
// ============================================================================

// RunLevinUTransInput configures a Levin (564th) rational remainder t/u/v FinOps horizon plan.
type RunLevinUTransInput struct {
	OrgID       string `json:"org_id"`
	PlannerName string `json:"planner_name"`
	Preset      string `json:"preset"`
}

// RunOrgLevinUTransSolve executes Levin's rational remainder t/u/v (564th) FinOps horizon solver.
func (s *Service) RunOrgLevinUTransSolve(ctx context.Context, actor *domain.User, in RunLevinUTransInput) (domain.LevinUTransPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "levinutrans.solve")
	if err != nil {
		return domain.LevinUTransPlanRecord{}, err
	}

	spec := levinutrans.PresetLevinUTransSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PlannerName))
	rep, err := levinutrans.SolveLevinUTrans(spec)
	if err != nil {
		return domain.LevinUTransPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	series := make([]domain.LevinUTransSeriesRecordItem, len(rep.SeriesAudits))
	for i, sa := range rep.SeriesAudits {
		series[i] = domain.LevinUTransSeriesRecordItem{
			SeriesName:                sa.SeriesName,
			ConvergenceKind:           sa.ConvergenceKind,
			SelectedVariant:           sa.SelectedVariant,
			TermsCountN:               sa.TermsCountN,
			SelectedOrderK:            sa.SelectedOrderK,
			NodesEvaluated:            sa.NodesEvaluated,
			RawLastPartialSumUSD:      sa.RawLastPartialSumUSD,
			AitkenDelta2USD:           sa.AitkenDelta2USD,
			LevinTUSD:                 sa.LevinTUSD,
			LevinUUSD:                 sa.LevinUUSD,
			LevinVUSD:                 sa.LevinVUSD,
			LevinBestUSD:              sa.LevinBestUSD,
			ExactLimitUSD:             sa.ExactLimitUSD,
			RawTailAbsErr:             sa.RawTailAbsErr,
			AitkenAbsErr:              sa.AitkenAbsErr,
			LevinBestAbsErr:           sa.LevinBestAbsErr,
			GainOverRawRatio:          sa.GainOverRawRatio,
			GainOverAitkenRatio:       sa.GainOverAitkenRatio,
			ClampedSpendSharePct:      sa.ClampedSpendSharePct,
			PartitionOfUnityValidOK:   sa.PartitionOfUnityValidOK,
			OutperformsAitkenAndRawOK: sa.OutperformsAitkenAndRawOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.LevinUTransPlanRecord{
		PlanID:                    rep.PlanID + "_" + genID("lvt")[4:10],
		OrgID:                     org.OrgID,
		PrimitiveOrdinal:          rep.PrimitiveOrdinal,
		PlannerName:               rep.PlannerName,
		Preset:                    rep.Preset,
		SeriesCount:               rep.SeriesCount,
		TotalPartialSumsEvaluated: rep.TotalPartialSumsEvaluated,
		TotalTableauNodes:         rep.TotalTableauNodes,
		TotalRawLastPartialUSD:    rep.TotalRawLastPartialUSD,
		TotalLevinBestUSD:         rep.TotalLevinBestUSD,
		WindowBudgetCapUSD:        rep.WindowBudgetCapUSD,
		MaxRawTailAbsErr:          rep.MaxRawTailAbsErr,
		MaxAitkenAbsErr:           rep.MaxAitkenAbsErr,
		MaxLevinBestAbsErr:        rep.MaxLevinBestAbsErr,
		MinGainOverAitkenRatio:    rep.MinGainOverAitkenRatio,
		SpendUtilizationPct:       rep.SpendUtilizationPct,
		ClampedSpendRingPct:       rep.ClampedSpendRingPct,
		ClampedAssurancePct:       clampPctInt(float64(rep.AssuranceScorePct)),
		PartitionOfUnityAllOK:     rep.PartitionOfUnityAllOK,
		LevinOutperformsAitkenOK:  rep.LevinOutperformsAitkenOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		Diagnostic:                rep.Diagnostic,
		SeriesAudits:              series,
		Verdict:                   rep.Verdict,
		GateLevinUTransSafe:       rep.GateLevinUTransSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		SolvedBy:                  actor.Email,
		SolvedAt:                  time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableLevinUTransPlans, rec.PlanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.LevinUTransPlanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "levinutrans_plan", rec.PlanID, "levinutrans.solve", "allow",
		fmt.Sprintf("LevinUTrans(564th) %s (%s) verdict=%s levin=$%.2f/$%.2f raw=$%.2f",
			rec.PlannerName, rec.Preset, rec.Verdict, rec.TotalLevinBestUSD, rec.WindowBudgetCapUSD, rec.TotalRawLastPartialUSD))
	return rec, nil
}

// ListOrgLevinUTransPlans lists Levin (564th) rational remainder plans newest-first.
func (s *Service) ListOrgLevinUTransPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.LevinUTransPlanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "levinutrans.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.LevinUTransPlanRecord](ctx, s.Core.DB, domain.TableLevinUTransPlans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}

// ============================================================================
// Multi-Host Active-Passive Workload Failover, Split-Brain Fencing & ACME SNI Re-Homing
// ============================================================================

func extractArtifactTarGzMap(archivePath string) (map[string][]byte, error) {
	raw, err := os.ReadFile(archivePath)
	if err != nil {
		return nil, err
	}
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)
	out := make(map[string][]byte)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(tr, 128<<20))
		if err != nil {
			return nil, err
		}
		clean := strings.TrimPrefix(filepath.ToSlash(hdr.Name), "./")
		if clean != "" {
			out[clean] = data
		}
	}
	return out, nil
}

// FailoverEnvironmentPrimaryHost fences the current primary host (advancing its monotonic EpochFence,
// cordoning it, and tearing down its active route so split-brain traffic/RPCs fail closed), stages &
// promotes the active release onto targetServerID, restores the latest verified persistent backup,
// and re-homes RFC 8555 ACME TLS 1.3 SNI onto targetServerID.
func (s *Service) FailoverEnvironmentPrimaryHost(
	ctx context.Context,
	actor *domain.User,
	orgID, envID, targetServerID, reason string,
) (domain.EnvironmentFailoverResult, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleAdmin, "env.failover")
	if err != nil {
		return domain.EnvironmentFailoverResult{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(envID), org.OrgID)
	if err != nil {
		return domain.EnvironmentFailoverResult{}, ErrNotFound
	}
	if env.ActiveReleaseID == "" {
		return domain.EnvironmentFailoverResult{}, fmt.Errorf("%w: environment %s has no active release to fail over", ErrInvalidInput, env.Name)
	}
	oldPrimaryID := env.ServerID
	newSrv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, strings.TrimSpace(targetServerID), org.OrgID)
	if err != nil {
		return domain.EnvironmentFailoverResult{}, ErrNotFound
	}
	if newSrv.ServerID == oldPrimaryID {
		return domain.EnvironmentFailoverResult{}, fmt.Errorf("%w: %s is already primary for %s", ErrInvalidInput, newSrv.Name, env.Name)
	}
	if newSrv.State != domain.ServerOnline || newSrv.Cordoned {
		return domain.EnvironmentFailoverResult{}, fmt.Errorf("%w: target standby host %s must be online and uncordoned", ErrInvalidInput, newSrv.Name)
	}

	relRec, err := getScopedByID[domain.Release](ctx, s.Core.DB, domain.TableReleases, env.ActiveReleaseID, org.OrgID)
	if err != nil {
		return domain.EnvironmentFailoverResult{}, fmt.Errorf("active release %s missing: %w", env.ActiveReleaseID, err)
	}
	artRec, err := getScopedByID[domain.Artifact](ctx, s.Core.DB, domain.TableArtifacts, relRec.ArtifactID, org.OrgID)
	if err != nil {
		return domain.EnvironmentFailoverResult{}, fmt.Errorf("release artifact %s missing: %w", relRec.ArtifactID, err)
	}
	filesMap, err := extractArtifactTarGzMap(artRec.ArchivePath)
	if err != nil {
		filesMap, err = extractArtifactTarGzMap(filepath.Join(s.DataDir, "artifacts", "archives", filepath.Base(artRec.ArchivePath)))
		if err != nil {
			return domain.EnvironmentFailoverResult{}, fmt.Errorf("read release artifact archive: %w", err)
		}
	}

	// Step 1: Fence old primary host (cordon + monotonic epoch teardown to prevent split-brain writes)
	fenceReason := defaultStr(strings.TrimSpace(reason), "active-passive primary failover fence")
	fencedEpoch := s.nextEpoch()
	oldFenced := false
	if oldPrimaryID != "" {
		_, _ = s.SetServerDrainMode(ctx, actor, org.OrgID, oldPrimaryID, true, fenceReason, 200)
		if oldSrv, oerr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, oldPrimaryID, org.OrgID); oerr == nil {
			if oldCli, derr := s.dialServerAgent(ctx, org.OrgID, oldSrv); derr == nil {
				var tdResp agent.TeardownEnvironmentResp
				if invokeAgentRPC(ctx, oldCli, agent.AgentServiceName, "TeardownEnvironment", agent.TeardownEnvironmentReq{
					EnvID:      env.EnvID,
					Epoch:      fencedEpoch,
					PurgeFiles: false,
				}, &tdResp, rpc.CallOptions{Version: agent.AgentContractV2}) == nil {
					oldFenced = true
				}
				_ = oldCli.Close()
			}
		}
	}

	// Step 2: Stage and activate release on target standby host
	mergedEnv, activeSecretKeys := s.assembleRuntimeEnvAndSecrets(ctx, org.OrgID, env)
	var slsaEnvPtr *sbom.DSSEEnvelope
	var sbomInvPtr *sbom.Inventory
	if attRec, aErr := getScopedByID[domain.ReleaseAttestationRecord](ctx, s.Core.DB, domain.TableReleaseAttestations, relRec.ReleaseID, org.OrgID); aErr == nil {
		var e sbom.DSSEEnvelope
		var inv sbom.Inventory
		if json.Unmarshal([]byte(attRec.DSSEEnvelopeJSON), &e) == nil && json.Unmarshal([]byte(attRec.InventoryJSON), &inv) == nil {
			slsaEnvPtr = &e
			sbomInvPtr = &inv
		}
	}

	newCli, err := s.dialServerAgent(ctx, org.OrgID, newSrv)
	if err != nil {
		return domain.EnvironmentFailoverResult{}, err
	}
	var insp agent.InspectEnvironmentResp
	_ = invokeAgentRPC(ctx, newCli, agent.AgentServiceName, "InspectEnvironment", agent.InspectEnvironmentReq{
		EnvID: env.EnvID,
	}, &insp, rpc.CallOptions{Version: agent.AgentContractV2})

	obsHTTP := normalizeEdgeAddrForRPC(newSrv.RPCAddr, newSrv.HTTPAddr)
	obsHTTPS := normalizeEdgeAddrForRPC(newSrv.RPCAddr, newSrv.HTTPSAddr)

	if insp.ActiveReleaseID != relRec.ReleaseID || !insp.LiveHealthy {
		var stageResp agent.StageAndVerifyResp
		if err := invokeAgentRPC(ctx, newCli, agent.AgentServiceName, "StageAndVerify", agent.StageAndVerifyReq{
			EnvID:                     env.EnvID,
			Domain:                    env.Domain,
			ReleaseID:                 relRec.ReleaseID,
			Epoch:                     s.nextEpoch(),
			ManifestDigest:            artRec.ManifestDigest,
			Files:                     filesMap,
			ImageConfig:               artRec.ImageConfig,
			Annotations:               artRec.Annotations,
			Profile:                   artRec.ProfileSnapshot,
			Attestation:               artRec.Attestation,
			SLSAEnvelope:              slsaEnvPtr,
			SBOMInventory:             sbomInvPtr,
			RequireSignedSBOM:         env.RequireSignedSBOM,
			RequireZeroThirdPartySBOM: env.RequireZeroThirdPartySBOM,
			EnvVars:                   mergedEnv,
			SecretKeys:                activeSecretKeys,
			ResourceBounds:            env.ResourceBounds,
			AllowRoot:                 env.AllowRootFixture,
			RuntimeUser:               strings.TrimSpace(env.RuntimeUser),
		}, &stageResp, rpc.CallOptions{Version: agent.AgentContractV2}); err != nil {
			_ = newCli.Close()
			return domain.EnvironmentFailoverResult{}, fmt.Errorf("standby host %s stage failed: %w", newSrv.Name, err)
		}
		var actResp agent.ActivateCutoverResp
		if err := invokeAgentRPC(ctx, newCli, agent.AgentServiceName, "ActivateCutover", agent.ActivateCutoverReq{
			EnvID:            env.EnvID,
			Domain:           env.Domain,
			ReleaseID:        relRec.ReleaseID,
			Epoch:            s.nextEpoch(),
			RetainedReleases: env.ResourceBounds.RetainedReleases,
		}, &actResp, rpc.CallOptions{Version: agent.AgentContractV2}); err != nil {
			_ = newCli.Close()
			return domain.EnvironmentFailoverResult{}, fmt.Errorf("standby host %s cutover failed: %w", newSrv.Name, err)
		}
		obsHTTP = normalizeEdgeAddrForRPC(newSrv.RPCAddr, actResp.HTTPAddr)
		obsHTTPS = normalizeEdgeAddrForRPC(newSrv.RPCAddr, actResp.HTTPSAddr)
	}
	_ = newCli.Close()

	// Step 3: Promote targetServerID to env.ServerID and evict fenced oldPrimaryID from active ClusterServerIDs
	var nextCluster []string
	for _, cid := range env.ClusterServerIDs {
		if cid != "" && cid != newSrv.ServerID && cid != oldPrimaryID && !slices.Contains(nextCluster, cid) {
			nextCluster = append(nextCluster, cid)
		}
	}
	now := time.Now().UTC()
	if env.HostStatuses == nil {
		env.HostStatuses = make(map[string]domain.ClusterHostStatus)
	}
	if oldPrimaryID != "" {
		env.HostStatuses[oldPrimaryID] = domain.ClusterHostStatus{
			ServerID:      oldPrimaryID,
			HealthState:   "draining",
			ErrorDetail:   fenceReason,
			LastCheckedAt: now,
		}
	}
	env.HostStatuses[newSrv.ServerID] = domain.ClusterHostStatus{
		ServerID:        newSrv.ServerID,
		ServerName:      newSrv.Name,
		ActiveReleaseID: relRec.ReleaseID,
		HTTPAddr:        obsHTTP,
		HTTPSAddr:       obsHTTPS,
		HealthState:     "healthy",
		LastCheckedAt:   now,
	}
	env.ServerID = newSrv.ServerID
	env.ClusterServerIDs = nextCluster
	env.ObservedHTTPAddr = obsHTTP
	env.ObservedHTTPSAddr = obsHTTPS
	env.ObservedState = "healthy"
	env.DriftNotes = ""
	env.UpdatedAt = now
	s.persistEnvironmentRecord(ctx, env)

	// Step 4: Restore latest verified persistent backup onto newly promoted primary host (if present)
	restoredBkID := ""
	backups := queryByOrg[domain.BackupRecord](ctx, s.Core.DB, domain.TableBackups, org.OrgID)
	var latestBk *domain.BackupRecord
	for i := range backups {
		bk := &backups[i]
		if bk.EnvID != env.EnvID || !bk.IntegrityVerified || strings.HasPrefix(bk.Engine, "backing_") {
			continue
		}
		if latestBk == nil || bk.CreatedAt.After(latestBk.CreatedAt) {
			latestBk = bk
		}
	}
	if latestBk != nil {
		if _, bErr := s.RestoreBackupToEnvironment(ctx, actor, org.OrgID, latestBk.BackupID, env.EnvID); bErr == nil {
			restoredBkID = latestBk.BackupID
			_, _ = s.RestartEnvironment(ctx, actor, org.OrgID, env.EnvID)
		}
	}

	// Step 5: Re-home RFC 8555 ACME TLS 1.3 SNI certificate onto promoted primary host
	sniRehomed := false
	if strings.TrimSpace(env.Domain) != "" {
		issuerMode := "acme_local_ca"
		challengeType := "http-01"
		autoRenew := true
		tlsRecs := queryByOrg[domain.DomainTLSRecord](ctx, s.Core.DB, domain.TableDomainsTLS, org.OrgID)
		for _, tr := range tlsRecs {
			if tr.EnvID == env.EnvID && strings.EqualFold(tr.Domain, env.Domain) {
				if tr.IssuerMode != "" {
					issuerMode = tr.IssuerMode
				}
				if tr.ChallengeType != "" {
					challengeType = tr.ChallengeType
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
			ChallengeType: challengeType,
			AutoRenew:     &autoRenew,
		}); tlsErr == nil {
			sniRehomed = true
		}
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", env.EnvID, "env.failover", "allow",
		fmt.Sprintf("failed over %s from %s to %s (fenced_epoch=%d, backup=%s, sni=%v)",
			env.Name, oldPrimaryID, newSrv.ServerID, fencedEpoch, defaultStr(restoredBkID, "none"), sniRehomed))

	return domain.EnvironmentFailoverResult{
		EnvID:                 env.EnvID,
		Domain:                env.Domain,
		PreviousPrimaryHostID: oldPrimaryID,
		PromotedPrimaryHostID: newSrv.ServerID,
		ActiveReleaseID:       relRec.ReleaseID,
		FencedEpoch:           fencedEpoch,
		OldPrimaryFenced:      oldFenced,
		BackupRestoredID:      restoredBkID,
		SNICertRehomed:        sniRehomed,
		ObservedHTTPAddr:      obsHTTP,
		ObservedHTTPSAddr:     obsHTTPS,
		PromotedAt:            now,
	}, nil
}
