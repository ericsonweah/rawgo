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
	"github.com/ericsonweah/rawgo/primitives/karzanovflow"
	"github.com/ericsonweah/rawgo/primitives/lubkinw"
	"github.com/ericsonweah/rawgo/primitives/mainlorentzruns"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/vishkinwitness"
)

// ============================================================================
// Pillar 1 (553rd): Vishkin (1985/1991) Deterministic Sampling Scanner (/servers + HostAgent)
// ============================================================================

// RunVishkinWitnessInput configures a Vishkin (553rd) host deterministic-sampling LSM run.
type RunVishkinWitnessInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgVishkinWitnessCertify executes Vishkin (553rd) co-verified on HostAgent.
func (s *Service) RunOrgVishkinWitnessCertify(ctx context.Context, actor *domain.User, in RunVishkinWitnessInput) (domain.VishkinWitnessProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "vishkinwitness.certify")
	if err != nil {
		return domain.VishkinWitnessProofRecord{}, err
	}

	spec := vishkinwitness.PresetVishkinWitnessSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	var rep *vishkinwitness.VishkinWitnessReport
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
			var hResp agent.CertifyHostVishkinWitnessResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostVishkinWitness", agent.CertifyHostVishkinWitnessReq{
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
		localRep, cErr := vishkinwitness.CertifyVishkinWitness(spec)
		if cErr != nil {
			return domain.VishkinWitnessProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	stats := make([]domain.VishkinWitnessRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		stats[i] = domain.VishkinWitnessRuleRecordItem{
			SigID:              rs.SigID,
			Pattern:            rs.Pattern,
			PatternLenM:        rs.PatternLenM,
			MinPeriodP:         rs.MinPeriodP,
			TreeDepth:          rs.TreeDepth,
			Severity:           rs.Severity,
			BlocksSampled:      rs.BlocksSampled,
			CandidatesSurvived: rs.CandidatesSurvived,
			FrontierSkips:      rs.FrontierSkips,
			TotalByteProbes:    rs.TotalByteProbes,
			MatchesFound:       rs.MatchesFound,
			SampleTreeSoundOK:  rs.SampleTreeSoundOK,
			TwoNProbeBoundOK:   rs.TwoNProbeBoundOK,
			OracleExactOK:      rs.OracleExactOK,
			ProbesPerByte:      rs.ProbesPerByte,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.VishkinWitnessProofRecord{
		ProofID:                 rep.ProofID + "_" + genID("vkw")[4:10],
		OrgID:                   org.OrgID,
		ServerID:                serverID,
		PrimitiveOrdinal:        rep.PrimitiveOrdinal,
		ScannerName:             rep.ScannerName,
		Preset:                  rep.Preset,
		SignaturesCount:         rep.SignaturesCount,
		StreamBytesN:            rep.StreamBytesN,
		TotalBlocksSampled:      rep.TotalBlocksSampled,
		TotalCandidatesSurvived: rep.TotalCandidatesSurvived,
		TotalFrontierSkips:      rep.TotalFrontierSkips,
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
		SampleTreeSoundnessOK:   rep.SampleTreeSoundnessOK,
		LinearTwoNProbeBoundOK:  rep.LinearTwoNProbeBoundOK,
		BruteForceOracleExactOK: rep.BruteForceOracleExactOK,
		AssuranceScorePct:       rep.AssuranceScorePct,
		HostAgentVerified:       hostVerified,
		Diagnostic:              rep.Diagnostic,
		RuleStats:               stats,
		Verdict:                 rep.Verdict,
		GateVishkinWitnessSafe:  rep.GateVishkinWitnessSafe,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		CertifiedBy:             actor.Email,
		CertifiedAt:             time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableVishkinWitnessProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.VishkinWitnessProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "vishkinwitness_proof", rec.ProofID, "vishkinwitness.certify", "allow",
		fmt.Sprintf("VishkinWitness(553rd) %s (%s) verdict=%s blocks=%d probes=%d host_agent=%v",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalBlocksSampled, rec.TotalByteProbes, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgVishkinWitnessProofs lists Vishkin (553rd) proofs newest-first.
func (s *Service) ListOrgVishkinWitnessProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.VishkinWitnessProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "vishkinwitness.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.VishkinWitnessProofRecord](ctx, s.Core.DB, domain.TableVishkinWitnessProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (554th): Karzanov (1974) O(V^3) Wave-Preflow Max-Flow / Min-Cut (/networking + HostAgent)
// ============================================================================

// RunKarzanovFlowInput configures a Karzanov (554th) wave-preflow network certification run.
type RunKarzanovFlowInput struct {
	OrgID        string `json:"org_id"`
	ServerID     string `json:"server_id,omitempty"`
	TopologyName string `json:"topology_name"`
	Preset       string `json:"preset"`
}

// RunOrgKarzanovFlowCertify executes Karzanov (554th) co-verified on HostAgent.
func (s *Service) RunOrgKarzanovFlowCertify(ctx context.Context, actor *domain.User, in RunKarzanovFlowInput) (domain.KarzanovFlowProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "karzanovflow.certify")
	if err != nil {
		return domain.KarzanovFlowProofRecord{}, err
	}

	spec := karzanovflow.PresetKarzanovFlowSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TopologyName))
	var rep *karzanovflow.KarzanovFlowReport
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
			var hResp agent.CertifyHostKarzanovFlowResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostKarzanovFlow", agent.CertifyHostKarzanovFlowReq{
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
		localRep, cErr := karzanovflow.CertifyKarzanovFlow(spec)
		if cErr != nil {
			return domain.KarzanovFlowProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	cross := make([]domain.KarzanovFlowCrossingRecordItem, len(rep.SaturatedCrossingArcs))
	for i, ca := range rep.SaturatedCrossingArcs {
		cross[i] = domain.KarzanovFlowCrossingRecordItem{
			FromNode:     ca.FromNode,
			ToNode:       ca.ToNode,
			CapacityGbps: ca.CapacityGbps,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.KarzanovFlowProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("krz")[4:10],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		PrimitiveOrdinal:          rep.PrimitiveOrdinal,
		TopologyName:              rep.TopologyName,
		Preset:                    rep.Preset,
		SourceNode:                rep.SourceNode,
		SinkNode:                  rep.SinkNode,
		VerticesCount:             rep.VerticesCount,
		DirectedEdgesCount:        rep.DirectedEdgesCount,
		LevelDAGPhasesCount:       rep.LevelDAGPhasesCount,
		WaveSweepsExecuted:        rep.WaveSweepsExecuted,
		VerticesBalancedFrozen:    rep.VerticesBalancedFrozen,
		StackReturnsCount:         rep.StackReturnsCount,
		KarzanovMaxFlowGbps:       rep.KarzanovMaxFlowGbps,
		CertifiedMinCutGbps:       rep.CertifiedMinCutGbps,
		EdmondsKarpOracleFlowGbps: rep.EdmondsKarpOracleFlowGbps,
		MinCutTargetGbps:          rep.MinCutTargetGbps,
		PartitionSourceSideS:      rep.PartitionSourceSideS,
		PartitionSinkSideT:        rep.PartitionSinkSideT,
		SaturatedCrossingArcs:     cross,
		RiskUtilizationPct:        rep.RiskUtilizationPct,
		ClampedRiskRingPct:        rep.ClampedRiskRingPct,
		ClampedAssurancePct:       clampPctInt(float64(rep.AssuranceScorePct)),
		CubicWaveBoundOK:          rep.CubicWaveBoundOK,
		MaxFlowEqualsMinCutOK:     rep.MaxFlowEqualsMinCutOK,
		FlowConservationValidOK:   rep.FlowConservationValidOK,
		EdmondsKarpExactMatchOK:   rep.EdmondsKarpExactMatchOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		Verdict:                   rep.Verdict,
		GateKarzanovFlowSafe:      rep.GateKarzanovFlowSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		CertifiedBy:               actor.Email,
		CertifiedAt:               time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableKarzanovFlowProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.KarzanovFlowProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "karzanovflow_proof", rec.ProofID, "karzanovflow.certify", "allow",
		fmt.Sprintf("KarzanovFlow(554th) %s (%s) verdict=%s minCut=%dGbps waves=%d host_agent=%v",
			rec.TopologyName, rec.Preset, rec.Verdict, rec.CertifiedMinCutGbps, rec.WaveSweepsExecuted, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgKarzanovFlowProofs lists Karzanov (554th) proofs newest-first.
func (s *Service) ListOrgKarzanovFlowProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.KarzanovFlowProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "karzanovflow.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.KarzanovFlowProofRecord](ctx, s.Core.DB, domain.TableKarzanovFlowProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (555th): Main-Lorentz (1984) O(N log N) Divide-and-Conquer Z-Array Squares (/observability)
// ============================================================================

// RunMainLorentzRunsInput configures a Main-Lorentz (555th) tandem-square scan.
type RunMainLorentzRunsInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgMainLorentzRunsScan executes Main & Lorentz (555th) divide-and-conquer Z-array analysis.
func (s *Service) RunOrgMainLorentzRunsScan(ctx context.Context, actor *domain.User, in RunMainLorentzRunsInput) (domain.MainLorentzRunsScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "mainlorentzruns.scan")
	if err != nil {
		return domain.MainLorentzRunsScanRecord{}, err
	}

	spec := mainlorentzruns.PresetMainLorentzRunsSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := mainlorentzruns.ScanMainLorentzRuns(spec)
	if err != nil {
		return domain.MainLorentzRunsScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	streams := make([]domain.MainLorentzRunsStreamRecordItem, len(rep.StreamAudits))
	for i, sa := range rep.StreamAudits {
		streams[i] = domain.MainLorentzRunsStreamRecordItem{
			StreamID:              sa.StreamID,
			LengthN:               sa.LengthN,
			Severity:              sa.Severity,
			RecursionSplitsCount:  sa.RecursionSplitsCount,
			TandemSquaresCount:    sa.TandemSquaresCount,
			PrimitiveSquaresCount: sa.PrimitiveSquaresCount,
			MaxHalfLenObserved:    sa.MaxHalfLenObserved,
			SquareFreePrefixLen:   sa.SquareFreePrefixLen,
			ZArrayBijectionOK:     sa.ZArrayBijectionOK,
			TandemStormTriggered:  sa.TandemStormTriggered,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.MainLorentzRunsScanRecord{
		ScanID:                   rep.ScanID + "_" + genID("mlr")[4:10],
		OrgID:                    org.OrgID,
		PrimitiveOrdinal:         rep.PrimitiveOrdinal,
		ScannerName:              rep.ScannerName,
		Preset:                   rep.Preset,
		StreamsCount:             rep.StreamsCount,
		TotalTraceBytesN:         rep.TotalTraceBytesN,
		TotalRecursionSplits:     rep.TotalRecursionSplits,
		TotalTandemSquaresCount:  rep.TotalTandemSquaresCount,
		TotalPrimitiveSquares:    rep.TotalPrimitiveSquares,
		MaxObservedHalfLen:       rep.MaxObservedHalfLen,
		TriggeredStormStreams:    rep.TriggeredStormStreams,
		WarnStreamsCount:         rep.WarnStreamsCount,
		CriticalStreamsCount:     rep.CriticalStreamsCount,
		WeightedAnomalyScore:     rep.WeightedAnomalyScore,
		AnomalyScoreCap:          rep.AnomalyScoreCap,
		ScoreUtilizationPct:      rep.ScoreUtilizationPct,
		ClampedScoreRingPct:      rep.ClampedScoreRingPct,
		ClampedHealthPct:         clampPctInt(float64(rep.HealthScorePct)),
		DivideConquerOracleExact: rep.DivideConquerOracleExact,
		HealthScorePct:           rep.HealthScorePct,
		Diagnostic:               rep.Diagnostic,
		StreamAudits:             streams,
		Verdict:                  rep.Verdict,
		GateMainLorentzRunsSafe:  rep.GateMainLorentzRunsSafe,
		ProofDigestSHA256:        rep.ProofDigestSHA256,
		ProofHeadHex:             headHex,
		ProofTailHex:             tailHex,
		ScannedBy:                actor.Email,
		ScannedAt:                time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableMainLorentzRunsScans, rec.ScanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.MainLorentzRunsScanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "mainlorentzruns_scan", rec.ScanID, "mainlorentzruns.scan", "allow",
		fmt.Sprintf("MainLorentzRuns(555th) %s (%s) verdict=%s splits=%d squares=%d",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalRecursionSplits, rec.TotalTandemSquaresCount))
	return rec, nil
}

// ListOrgMainLorentzRunsScans lists Main-Lorentz (555th) scans newest-first.
func (s *Service) ListOrgMainLorentzRunsScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.MainLorentzRunsScanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "mainlorentzruns.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.MainLorentzRunsScanRecord](ctx, s.Core.DB, domain.TableMainLorentzRunsScans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (556th): Lubkin (1952) Nonlinear W-Transformation (/billing)
// ============================================================================

// RunLubkinWInput configures a Lubkin W-Transformation (556th) FinOps horizon plan.
type RunLubkinWInput struct {
	OrgID       string `json:"org_id"`
	PlannerName string `json:"planner_name"`
	Preset      string `json:"preset"`
}

// RunOrgLubkinWSolve executes Lubkin's nonlinear W-transformation (556th) FinOps horizon solver.
func (s *Service) RunOrgLubkinWSolve(ctx context.Context, actor *domain.User, in RunLubkinWInput) (domain.LubkinWPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "lubkinw.solve")
	if err != nil {
		return domain.LubkinWPlanRecord{}, err
	}

	spec := lubkinw.PresetLubkinWSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PlannerName))
	rep, err := lubkinw.SolveLubkinW(spec)
	if err != nil {
		return domain.LubkinWPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	series := make([]domain.LubkinWSeriesRecordItem, len(rep.SeriesAudits))
	for i, sa := range rep.SeriesAudits {
		series[i] = domain.LubkinWSeriesRecordItem{
			SeriesName:                sa.SeriesName,
			ConvergenceKind:           sa.ConvergenceKind,
			TermsCountN:               sa.TermsCountN,
			SelectedWOrderK:           sa.SelectedWOrderK,
			RawLastPartialSumUSD:      sa.RawLastPartialSumUSD,
			AitkenDelta2USD:           sa.AitkenDelta2USD,
			LubkinWAcceleratedUSD:     sa.LubkinWAcceleratedUSD,
			ExactLimitUSD:             sa.ExactLimitUSD,
			RawTailAbsErr:             sa.RawTailAbsErr,
			AitkenAbsErr:              sa.AitkenAbsErr,
			LubkinWAbsErr:             sa.LubkinWAbsErr,
			GainOverRawRatio:          sa.GainOverRawRatio,
			GainOverAitkenRatio:       sa.GainOverAitkenRatio,
			ClampedSpendSharePct:      sa.ClampedSpendSharePct,
			OutperformsAitkenAndRawOK: sa.OutperformsAitkenAndRawOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.LubkinWPlanRecord{
		PlanID:                    rep.PlanID + "_" + genID("lbw")[4:10],
		OrgID:                     org.OrgID,
		PrimitiveOrdinal:          rep.PrimitiveOrdinal,
		PlannerName:               rep.PlannerName,
		Preset:                    rep.Preset,
		SeriesCount:               rep.SeriesCount,
		TotalPartialSumsEvaluated: rep.TotalPartialSumsEvaluated,
		TotalRawLastPartialUSD:    rep.TotalRawLastPartialUSD,
		TotalLubkinWUSD:           rep.TotalLubkinWUSD,
		WindowBudgetCapUSD:        rep.WindowBudgetCapUSD,
		MaxRawTailAbsErr:          rep.MaxRawTailAbsErr,
		MaxAitkenAbsErr:           rep.MaxAitkenAbsErr,
		MaxLubkinWAbsErr:          rep.MaxLubkinWAbsErr,
		MinGainOverAitkenRatio:    rep.MinGainOverAitkenRatio,
		SpendUtilizationPct:       rep.SpendUtilizationPct,
		ClampedSpendRingPct:       rep.ClampedSpendRingPct,
		ClampedAssurancePct:       clampPctInt(float64(rep.AssuranceScorePct)),
		GeometricPowerLawExactOK:  rep.GeometricPowerLawExactOK,
		LubkinOutperformsAitkenOK: rep.LubkinOutperformsAitkenOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		Diagnostic:                rep.Diagnostic,
		SeriesAudits:              series,
		Verdict:                   rep.Verdict,
		GateLubkinWSafe:           rep.GateLubkinWSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		SolvedBy:                  actor.Email,
		SolvedAt:                  time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableLubkinWPlans, rec.PlanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.LubkinWPlanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "lubkinw_plan", rec.PlanID, "lubkinw.solve", "allow",
		fmt.Sprintf("LubkinW(556th) %s (%s) verdict=%s lubkin=$%.2f/$%.2f raw=$%.2f",
			rec.PlannerName, rec.Preset, rec.Verdict, rec.TotalLubkinWUSD, rec.WindowBudgetCapUSD, rec.TotalRawLastPartialUSD))
	return rec, nil
}

// ListOrgLubkinWPlans lists Lubkin W-Transformation (556th) plans newest-first.
func (s *Service) ListOrgLubkinWPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.LubkinWPlanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "lubkinw.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.LubkinWPlanRecord](ctx, s.Core.DB, domain.TableLubkinWPlans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
