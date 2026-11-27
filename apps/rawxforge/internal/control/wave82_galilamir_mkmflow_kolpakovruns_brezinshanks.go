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
	"github.com/ericsonweah/rawgo/primitives/brezinshanks"
	"github.com/ericsonweah/rawgo/primitives/galilamir"
	"github.com/ericsonweah/rawgo/primitives/kolpakovruns"
	"github.com/ericsonweah/rawgo/primitives/mkmflow"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1 (549th): Amir-Benson-Farach (1994) / Galil Witness-Duel Scanner (/servers + HostAgent)
// ============================================================================

// RunGalilAmirInput configures a Galil-Amir (549th) host witness-duel LSM certification run.
type RunGalilAmirInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgGalilAmirCertify executes Galil-Amir (549th) co-verified on HostAgent.
func (s *Service) RunOrgGalilAmirCertify(ctx context.Context, actor *domain.User, in RunGalilAmirInput) (domain.GalilAmirProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "galilamir.certify")
	if err != nil {
		return domain.GalilAmirProofRecord{}, err
	}

	spec := galilamir.PresetGalilAmirSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	var rep *galilamir.GalilAmirReport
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
			var hResp agent.CertifyHostGalilAmirResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostGalilAmir", agent.CertifyHostGalilAmirReq{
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
		localRep, cErr := galilamir.CertifyGalilAmir(spec)
		if cErr != nil {
			return domain.GalilAmirProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	stats := make([]domain.GalilAmirRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		stats[i] = domain.GalilAmirRuleRecordItem{
			SigID:              rs.SigID,
			Pattern:            rs.Pattern,
			PatternLenM:        rs.PatternLenM,
			MinPeriodP:         rs.MinPeriodP,
			Severity:           rs.Severity,
			DuelsExecuted:      rs.DuelsExecuted,
			CandidatesSurvived: rs.CandidatesSurvived,
			PeriodMemorySkips:  rs.PeriodMemorySkips,
			TotalByteProbes:    rs.TotalByteProbes,
			MatchesFound:       rs.MatchesFound,
			WitnessTableValid:  rs.WitnessTableValid,
			TwoNProbeBoundOK:   rs.TwoNProbeBoundOK,
			OracleExactOK:      rs.OracleExactOK,
			ProbesPerByte:      rs.ProbesPerByte,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.GalilAmirProofRecord{
		ProofID:                 rep.ProofID + "_" + genID("gam")[4:10],
		OrgID:                   org.OrgID,
		ServerID:                serverID,
		PrimitiveOrdinal:        rep.PrimitiveOrdinal,
		ScannerName:             rep.ScannerName,
		Preset:                  rep.Preset,
		SignaturesCount:         rep.SignaturesCount,
		StreamBytesN:            rep.StreamBytesN,
		TotalDuelsExecuted:      rep.TotalDuelsExecuted,
		TotalCandidatesSurvived: rep.TotalCandidatesSurvived,
		TotalPeriodMemorySkips:  rep.TotalPeriodMemorySkips,
		TotalByteProbes:         rep.TotalByteProbes,
		MaxObservedProbesPerB:   rep.MaxObservedProbesPerB,
		TotalMatchesFound:       rep.TotalMatchesFound,
		WarnMatchesCount:        rep.WarnMatchesCount,
		CriticalMatchesCount:    rep.CriticalMatchesCount,
		WeightedRiskScore:       rep.WeightedRiskScore,
		RiskCap:                 rep.RiskCap,
		RiskUtilizationPct:      rep.RiskUtilizationPct,
		ClampedRiskRingPct:      rep.ClampedRiskRingPct,
		ClampedAssurancePct:     clampPctInt(float64(rep.AssuranceScorePct)),
		WitnessDuelSoundnessOK:  rep.WitnessDuelSoundnessOK,
		LinearTwoNProbeBoundOK:  rep.LinearTwoNProbeBoundOK,
		BruteForceOracleExactOK: rep.BruteForceOracleExactOK,
		AssuranceScorePct:       rep.AssuranceScorePct,
		HostAgentVerified:       hostVerified,
		Diagnostic:              rep.Diagnostic,
		RuleStats:               stats,
		Verdict:                 rep.Verdict,
		GateGalilAmirSafe:       rep.GateGalilAmirSafe,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		CertifiedBy:             actor.Email,
		CertifiedAt:             time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableGalilAmirProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.GalilAmirProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "galilamir_proof", rec.ProofID, "galilamir.certify", "allow",
		fmt.Sprintf("GalilAmir(549th) %s (%s) verdict=%s duels=%d probes=%d host_agent=%v",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalDuelsExecuted, rec.TotalByteProbes, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgGalilAmirProofs lists Galil-Amir (549th) proofs newest-first.
func (s *Service) ListOrgGalilAmirProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.GalilAmirProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "galilamir.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.GalilAmirProofRecord](ctx, s.Core.DB, domain.TableGalilAmirProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (550th MILESTONE!): Malhotra-Kumar-Maheshwari (1978) O(V^3) Reference-Potential Max-Flow (/networking + HostAgent)
// ============================================================================

// RunMKMFlowInput configures an MKM (550th Milestone!) reference-potential network certification run.
type RunMKMFlowInput struct {
	OrgID        string `json:"org_id"`
	ServerID     string `json:"server_id,omitempty"`
	TopologyName string `json:"topology_name"`
	Preset       string `json:"preset"`
}

// RunOrgMKMFlowCertify executes Malhotra-Kumar-Maheshwari (550th Milestone!) co-verified on HostAgent.
func (s *Service) RunOrgMKMFlowCertify(ctx context.Context, actor *domain.User, in RunMKMFlowInput) (domain.MKMFlowProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "mkmflow.certify")
	if err != nil {
		return domain.MKMFlowProofRecord{}, err
	}

	spec := mkmflow.PresetMKMFlowSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TopologyName))
	var rep *mkmflow.MKMFlowReport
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
			var hResp agent.CertifyHostMKMFlowResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostMKMFlow", agent.CertifyHostMKMFlowReq{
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
		localRep, cErr := mkmflow.CertifyMKMFlow(spec)
		if cErr != nil {
			return domain.MKMFlowProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	cross := make([]domain.MKMFlowCrossingRecordItem, len(rep.SaturatedCrossingArcs))
	for i, ca := range rep.SaturatedCrossingArcs {
		cross[i] = domain.MKMFlowCrossingRecordItem{
			FromNode:     ca.FromNode,
			ToNode:       ca.ToNode,
			CapacityGbps: ca.CapacityGbps,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.MKMFlowProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("mkm")[4:10],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		PrimitiveOrdinal:          rep.PrimitiveOrdinal,
		IsMilestone550:            rep.IsMilestone550,
		TopologyName:              rep.TopologyName,
		Preset:                    rep.Preset,
		SourceNode:                rep.SourceNode,
		SinkNode:                  rep.SinkNode,
		VerticesCount:             rep.VerticesCount,
		DirectedEdgesCount:        rep.DirectedEdgesCount,
		LevelDAGPhasesCount:       rep.LevelDAGPhasesCount,
		ReferencePivotsCount:      rep.ReferencePivotsCount,
		ZeroPotentialPrunings:     rep.ZeroPotentialPrunings,
		MKMMaxFlowGbps:            rep.MKMMaxFlowGbps,
		CertifiedMinCutGbps:       rep.CertifiedMinCutGbps,
		EdmondsKarpOracleFlowGbps: rep.EdmondsKarpOracleFlowGbps,
		MinCutTargetGbps:          rep.MinCutTargetGbps,
		PartitionSourceSideS:      rep.PartitionSourceSideS,
		PartitionSinkSideT:        rep.PartitionSinkSideT,
		SaturatedCrossingArcs:     cross,
		RiskUtilizationPct:        rep.RiskUtilizationPct,
		ClampedRiskRingPct:        rep.ClampedRiskRingPct,
		ClampedAssurancePct:       clampPctInt(float64(rep.AssuranceScorePct)),
		CubicPhaseBoundOK:         rep.CubicPhaseBoundOK,
		MaxFlowEqualsMinCutOK:     rep.MaxFlowEqualsMinCutOK,
		FlowConservationValidOK:   rep.FlowConservationValidOK,
		EdmondsKarpExactMatchOK:   rep.EdmondsKarpExactMatchOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		Verdict:                   rep.Verdict,
		GateMKMFlowSafe:           rep.GateMKMFlowSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		CertifiedBy:               actor.Email,
		CertifiedAt:               time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableMKMFlowProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.MKMFlowProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "mkmflow_proof", rec.ProofID, "mkmflow.certify", "allow",
		fmt.Sprintf("MKMFlow(550th-Milestone) %s (%s) verdict=%s minCut=%dGbps pivots=%d host_agent=%v",
			rec.TopologyName, rec.Preset, rec.Verdict, rec.CertifiedMinCutGbps, rec.ReferencePivotsCount, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgMKMFlowProofs lists MKM (550th Milestone!) proofs newest-first.
func (s *Service) ListOrgMKMFlowProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.MKMFlowProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "mkmflow.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.MKMFlowProofRecord](ctx, s.Core.DB, domain.TableMKMFlowProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (551st): Kolpakov-Kucherov (1999/2000) Maximal Runs & Gapped Repeats (/observability)
// ============================================================================

// RunKolpakovRunsInput configures a Kolpakov-Runs (551st) gapped-repeat scan.
type RunKolpakovRunsInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgKolpakovRunsScan executes Kolpakov-Kucherov (551st) maximal runs & gapped-repeats analysis.
func (s *Service) RunOrgKolpakovRunsScan(ctx context.Context, actor *domain.User, in RunKolpakovRunsInput) (domain.KolpakovRunsScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "kolpakovruns.scan")
	if err != nil {
		return domain.KolpakovRunsScanRecord{}, err
	}

	spec := kolpakovruns.PresetKolpakovRunsSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := kolpakovruns.ScanKolpakovRuns(spec)
	if err != nil {
		return domain.KolpakovRunsScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	streams := make([]domain.KolpakovRunsStreamRecordItem, len(rep.StreamAudits))
	for i, sa := range rep.StreamAudits {
		streams[i] = domain.KolpakovRunsStreamRecordItem{
			StreamID:                sa.StreamID,
			LengthN:                 sa.LengthN,
			Severity:                sa.Severity,
			MaximalRunsCount:        sa.MaximalRunsCount,
			SumRunExponents:         sa.SumRunExponents,
			MaximalGappedCount:      sa.MaximalGappedCount,
			MaxArmLenObserved:       sa.MaxArmLenObserved,
			RunsLessThanNOK:         sa.RunsLessThanNOK,
			SumExponentsUnder3NOK:   sa.SumExponentsUnder3NOK,
			GappedOracleBijectionOK: sa.GappedOracleBijectionOK,
			GappedStormTriggered:    sa.GappedStormTriggered,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.KolpakovRunsScanRecord{
		ScanID:                  rep.ScanID + "_" + genID("klr")[4:10],
		OrgID:                   org.OrgID,
		PrimitiveOrdinal:        rep.PrimitiveOrdinal,
		ScannerName:             rep.ScannerName,
		Preset:                  rep.Preset,
		StreamsCount:            rep.StreamsCount,
		TotalTraceBytesN:        rep.TotalTraceBytesN,
		TotalMaximalRunsCount:   rep.TotalMaximalRunsCount,
		TotalGappedRepeatsCount: rep.TotalGappedRepeatsCount,
		MaxObservedArmLen:       rep.MaxObservedArmLen,
		TriggeredStormStreams:   rep.TriggeredStormStreams,
		WarnStreamsCount:        rep.WarnStreamsCount,
		CriticalStreamsCount:    rep.CriticalStreamsCount,
		WeightedAnomalyScore:    rep.WeightedAnomalyScore,
		AnomalyScoreCap:         rep.AnomalyScoreCap,
		ScoreUtilizationPct:     rep.ScoreUtilizationPct,
		ClampedScoreRingPct:     rep.ClampedScoreRingPct,
		ClampedHealthPct:        clampPctInt(float64(rep.HealthScorePct)),
		RunsTheoremLessThanNOK:  rep.RunsTheoremLessThanNOK,
		ExponentSumUnder3NOK:    rep.ExponentSumUnder3NOK,
		GappedOracleExactOK:     rep.GappedOracleExactOK,
		HealthScorePct:          rep.HealthScorePct,
		Diagnostic:              rep.Diagnostic,
		StreamAudits:            streams,
		Verdict:                 rep.Verdict,
		GateKolpakovRunsSafe:    rep.GateKolpakovRunsSafe,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		ScannedBy:               actor.Email,
		ScannedAt:               time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableKolpakovRunsScans, rec.ScanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.KolpakovRunsScanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "kolpakovruns_scan", rec.ScanID, "kolpakovruns.scan", "allow",
		fmt.Sprintf("KolpakovRuns(551st) %s (%s) verdict=%s runs=%d gapped=%d",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalMaximalRunsCount, rec.TotalGappedRepeatsCount))
	return rec, nil
}

// ListOrgKolpakovRunsScans lists Kolpakov-Runs (551st) scans newest-first.
func (s *Service) ListOrgKolpakovRunsScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.KolpakovRunsScanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "kolpakovruns.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.KolpakovRunsScanRecord](ctx, s.Core.DB, domain.TableKolpakovRunsScans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (552nd): Brezinski (1977/1991) Nonlinear Theta-Algorithm (/billing)
// ============================================================================

// RunBrezinShanksInput configures a Brezinski Theta-Algorithm (552nd) FinOps horizon plan.
type RunBrezinShanksInput struct {
	OrgID       string `json:"org_id"`
	PlannerName string `json:"planner_name"`
	Preset      string `json:"preset"`
}

// RunOrgBrezinShanksSolve executes Brezinski's nonlinear theta-algorithm (552nd) FinOps horizon solver.
func (s *Service) RunOrgBrezinShanksSolve(ctx context.Context, actor *domain.User, in RunBrezinShanksInput) (domain.BrezinShanksPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "brezinshanks.solve")
	if err != nil {
		return domain.BrezinShanksPlanRecord{}, err
	}

	spec := brezinshanks.PresetBrezinShanksSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PlannerName))
	rep, err := brezinshanks.SolveBrezinShanks(spec)
	if err != nil {
		return domain.BrezinShanksPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	series := make([]domain.BrezinShanksSeriesRecordItem, len(rep.SeriesAudits))
	for i, sa := range rep.SeriesAudits {
		series[i] = domain.BrezinShanksSeriesRecordItem{
			SeriesName:                sa.SeriesName,
			ConvergenceKind:           sa.ConvergenceKind,
			TermsCountN:               sa.TermsCountN,
			SelectedEvenColumn2K:      sa.SelectedEvenColumn2K,
			RawLastPartialSumUSD:      sa.RawLastPartialSumUSD,
			ShanksAitkenE1USD:         sa.ShanksAitkenE1USD,
			BrezinskiThetaUSD:         sa.BrezinskiThetaUSD,
			ExactLimitUSD:             sa.ExactLimitUSD,
			RawTailAbsErr:             sa.RawTailAbsErr,
			ShanksAitkenAbsErr:        sa.ShanksAitkenAbsErr,
			BrezinskiThetaAbsErr:      sa.BrezinskiThetaAbsErr,
			GainOverRawRatio:          sa.GainOverRawRatio,
			GainOverShanksRatio:       sa.GainOverShanksRatio,
			ClampedSpendSharePct:      sa.ClampedSpendSharePct,
			OutperformsShanksAndRawOK: sa.OutperformsShanksAndRawOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.BrezinShanksPlanRecord{
		PlanID:                    rep.PlanID + "_" + genID("bzs")[4:10],
		OrgID:                     org.OrgID,
		PrimitiveOrdinal:          rep.PrimitiveOrdinal,
		PlannerName:               rep.PlannerName,
		Preset:                    rep.Preset,
		SeriesCount:               rep.SeriesCount,
		TotalPartialSumsEvaluated: rep.TotalPartialSumsEvaluated,
		TotalRawLastPartialUSD:    rep.TotalRawLastPartialUSD,
		TotalBrezinskiThetaUSD:    rep.TotalBrezinskiThetaUSD,
		WindowBudgetCapUSD:        rep.WindowBudgetCapUSD,
		MaxRawTailAbsErr:          rep.MaxRawTailAbsErr,
		MaxShanksAitkenAbsErr:     rep.MaxShanksAitkenAbsErr,
		MaxBrezinskiThetaAbsErr:   rep.MaxBrezinskiThetaAbsErr,
		MinGainOverShanksRatio:    rep.MinGainOverShanksRatio,
		SpendUtilizationPct:       rep.SpendUtilizationPct,
		ClampedSpendRingPct:       rep.ClampedSpendRingPct,
		ClampedAssurancePct:       clampPctInt(float64(rep.AssuranceScorePct)),
		GeometricExactAnnihilOK:   rep.GeometricExactAnnihilOK,
		ThetaOutperformsShanksOK:  rep.ThetaOutperformsShanksOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		Diagnostic:                rep.Diagnostic,
		SeriesAudits:              series,
		Verdict:                   rep.Verdict,
		GateBrezinShanksSafe:      rep.GateBrezinShanksSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		SolvedBy:                  actor.Email,
		SolvedAt:                  time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBrezinShanksPlans, rec.PlanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.BrezinShanksPlanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "brezinshanks_plan", rec.PlanID, "brezinshanks.solve", "allow",
		fmt.Sprintf("BrezinShanks(552nd) %s (%s) verdict=%s theta=$%.2f/$%.2f raw=$%.2f",
			rec.PlannerName, rec.Preset, rec.Verdict, rec.TotalBrezinskiThetaUSD, rec.WindowBudgetCapUSD, rec.TotalRawLastPartialUSD))
	return rec, nil
}

// ListOrgBrezinShanksPlans lists Brezinski Theta-Algorithm (552nd) plans newest-first.
func (s *Service) ListOrgBrezinShanksPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.BrezinShanksPlanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "brezinshanks.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BrezinShanksPlanRecord](ctx, s.Core.DB, domain.TableBrezinShanksPlans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
