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
	"github.com/ericsonweah/rawgo/primitives/crochemore"
	"github.com/ericsonweah/rawgo/primitives/kargerstein"
	"github.com/ericsonweah/rawgo/primitives/remez"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/smithsearch"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1 (501st): Smith Dual-Stride max(BMH, QS) Scanner (/servers + HostAgent)
// ============================================================================

// RunSmithSearchInput configures a Smith (1991) max(BMH, QS) certification run.
type RunSmithSearchInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgSmithSearchCertify executes Smith (1991) dual-stride certification co-verified on HostAgent.
func (s *Service) RunOrgSmithSearchCertify(ctx context.Context, actor *domain.User, in RunSmithSearchInput) (domain.SmithSearchProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "smithsearch.certify")
	if err != nil {
		return domain.SmithSearchProofRecord{}, err
	}

	spec := smithsearch.PresetSmithSearchSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	var rep *smithsearch.SmithSearchReport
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
			var hResp agent.CertifyHostSmithSearchResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostSmithSearch", agent.CertifyHostSmithSearchReq{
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
		localRep, cErr := smithsearch.CertifySmithSearch(spec)
		if cErr != nil {
			return domain.SmithSearchProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	stats := make([]domain.SmithRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		stats[i] = domain.SmithRuleRecordItem{
			SigID:                rs.SigID,
			Pattern:              rs.Pattern,
			PatternLenM:          rs.PatternLenM,
			Severity:             rs.Severity,
			WindowsAligned:       rs.WindowsAligned,
			BMHWonCount:          rs.BMHWonCount,
			QSWonCount:           rs.QSWonCount,
			TiedStrideCount:      rs.TiedStrideCount,
			DualGainStepsOverBMH: rs.DualGainStepsOverBMH,
			DualGainStepsOverQS:  rs.DualGainStepsOverQS,
			MeanStrideLength:     rs.MeanStrideLength,
			MatchesFound:         rs.MatchesFound,
			ByteComparisons:      rs.ByteComparisons,
			NaiveWorstComps:      rs.NaiveWorstComps,
			SavedVsNaiveComps:    rs.SavedVsNaiveComps,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.SmithSearchProofRecord{
		ProofID:                 rep.ProofID + "_" + genID("smt")[4:10],
		OrgID:                   org.OrgID,
		ServerID:                serverID,
		PrimitiveOrdinal:        rep.PrimitiveOrdinal,
		ScannerName:             rep.ScannerName,
		Preset:                  rep.Preset,
		SignaturesCount:         rep.SignaturesCount,
		StreamBytesN:            rep.StreamBytesN,
		TotalWindowsAligned:     rep.TotalWindowsAligned,
		TotalBMHWonWindows:      rep.TotalBMHWonWindows,
		TotalQSWonWindows:       rep.TotalQSWonWindows,
		TotalTiedStrideWindows:  rep.TotalTiedStrideWindows,
		TotalDualGainOverBMH:    rep.TotalDualGainOverBMH,
		TotalDualGainOverQS:     rep.TotalDualGainOverQS,
		OverallMeanStrideLength: rep.OverallMeanStrideLength,
		TotalByteComparisons:    rep.TotalByteComparisons,
		TotalNaiveWorstComps:    rep.TotalNaiveWorstComps,
		SavedVsNaiveComps:       rep.SavedVsNaiveComps,
		MeanComparisonsPerByte:  rep.MeanComparisonsPerByte,
		TotalMatchesFound:       rep.TotalMatchesFound,
		WarnMatchesCount:        rep.WarnMatchesCount,
		CriticalMatchesCount:    rep.CriticalMatchesCount,
		WeightedRiskScore:       rep.WeightedRiskScore,
		RiskCap:                 rep.RiskCap,
		RiskUtilizationPct:      rep.RiskUtilizationPct,
		ClampedRiskRingPct:      rep.ClampedRiskRingPct,
		DualMaxDominanceSoundOK: rep.DualMaxDominanceSoundOK,
		SublinearStrideSavedOK:  rep.SublinearStrideSavedOK,
		BruteForceOracleExactOK: rep.BruteForceOracleExactOK,
		AssuranceScorePct:       rep.AssuranceScorePct,
		HostAgentVerified:       hostVerified,
		Diagnostic:              rep.Diagnostic,
		RuleStats:               stats,
		Verdict:                 rep.Verdict,
		GateSmithSafe:           rep.GateSmithSafe,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		CertifiedBy:             actor.Email,
		CertifiedAt:             time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSmithSearchProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.SmithSearchProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "smithsearch_proof", rec.ProofID, "smithsearch.certify", "allow",
		fmt.Sprintf("Smith(1991) %s (%s) verdict=%s comps=%d stride=%.2f host_agent=%v", rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalByteComparisons, rec.OverallMeanStrideLength, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgSmithSearchProofs lists Smith (1991) dual-stride proofs newest-first.
func (s *Service) ListOrgSmithSearchProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.SmithSearchProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "smithsearch.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.SmithSearchProofRecord](ctx, s.Core.DB, domain.TableSmithSearchProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (502nd): Karger-Stein O(n^2 log^3 n) FastCut Min-Cut (/networking + HostAgent)
// ============================================================================

// RunKargerSteinInput configures a Karger-Stein (1996) FastCut global min-cut certification run.
type RunKargerSteinInput struct {
	OrgID        string `json:"org_id"`
	ServerID     string `json:"server_id,omitempty"`
	TopologyName string `json:"topology_name"`
	Preset       string `json:"preset"`
}

// RunOrgKargerSteinCertify executes Karger-Stein (1996) FastCut certification co-verified on HostAgent.
func (s *Service) RunOrgKargerSteinCertify(ctx context.Context, actor *domain.User, in RunKargerSteinInput) (domain.KargerSteinProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "kargerstein.certify")
	if err != nil {
		return domain.KargerSteinProofRecord{}, err
	}

	spec := kargerstein.PresetKargerSteinSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TopologyName))
	var rep *kargerstein.KargerSteinReport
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
			var hResp agent.CertifyHostKargerSteinResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostKargerStein", agent.CertifyHostKargerSteinReq{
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
		localRep, cErr := kargerstein.CertifyKargerStein(spec)
		if cErr != nil {
			return domain.KargerSteinProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	trials := make([]domain.KargerSteinTrialRecordItem, len(rep.TrialAudits))
	for i, tr := range rep.TrialAudits {
		trials[i] = domain.KargerSteinTrialRecordItem{
			TrialIndex:          tr.TrialIndex,
			RootSplitTargetT:    tr.RootSplitTargetT,
			RecursiveCallsCount: tr.RecursiveCallsCount,
			BaseLeavesEvaluated: tr.BaseLeavesEvaluated,
			DiscoveredCutValue:  tr.DiscoveredCutValue,
			SmallerSideNodes:    tr.SmallerSideNodes,
			HitGlobalOptimum:    tr.HitGlobalOptimum,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.KargerSteinProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("kst")[4:10],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		PrimitiveOrdinal:          rep.PrimitiveOrdinal,
		TopologyName:              rep.TopologyName,
		Preset:                    rep.Preset,
		VerticesCount:             rep.VerticesCount,
		UndirectedEdgesCount:      rep.UndirectedEdgesCount,
		TotalGraphCapacity:        rep.TotalGraphCapacity,
		RootSplitThresholdT:       rep.RootSplitThresholdT,
		BoostedTrialsRun:          rep.BoostedTrialsRun,
		TotalRecursiveCalls:       rep.TotalRecursiveCalls,
		TotalBaseLeavesEvaluated:  rep.TotalBaseLeavesEvaluated,
		OptimumHitTrialsCount:     rep.OptimumHitTrialsCount,
		DistinctMinCutsEnumerated: rep.DistinctMinCutsEnumerated,
		TargetLambda:              rep.TargetLambda,
		GlobalMinCutLambda:        rep.GlobalMinCutLambda,
		DeterministicOracleLambda: rep.DeterministicOracleLambda,
		MinVertexDegree:           rep.MinVertexDegree,
		WitnessSideA:              rep.WitnessSideA,
		WitnessSideB:              rep.WitnessSideB,
		RiskUtilizationPct:        rep.RiskUtilizationPct,
		ClampedRiskRingPct:        rep.ClampedRiskRingPct,
		SqrtTwoSplitThresholdOK:   rep.SqrtTwoSplitThresholdOK,
		WitnessCutCapacityExactOK: rep.WitnessCutCapacityExactOK,
		EdmondsKarpOracleExactOK:  rep.EdmondsKarpOracleExactOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		TrialAudits:               trials,
		Verdict:                   rep.Verdict,
		GateKargerSteinSafe:       rep.GateKargerSteinSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		CertifiedBy:               actor.Email,
		CertifiedAt:               time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableKargerSteinProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.KargerSteinProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "kargerstein_proof", rec.ProofID, "kargerstein.certify", "allow",
		fmt.Sprintf("Karger-Stein %s (%s) verdict=%s lambda=%d host_agent=%v", rec.TopologyName, rec.Preset, rec.Verdict, rec.GlobalMinCutLambda, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgKargerSteinProofs lists Karger-Stein (1996) FastCut proofs newest-first.
func (s *Service) ListOrgKargerSteinProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.KargerSteinProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "kargerstein.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.KargerSteinProofRecord](ctx, s.Core.DB, domain.TableKargerSteinProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (503rd): Crochemore (1981) O(N log N) Repetition Partition (/observability)
// ============================================================================

// RunCrochemoreInput configures a Crochemore (1981) O(N log N) repetition scan.
type RunCrochemoreInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgCrochemoreRepScan executes Crochemore (1981) O(N log N) equivalence-class repetition scanning.
func (s *Service) RunOrgCrochemoreRepScan(ctx context.Context, actor *domain.User, in RunCrochemoreInput) (domain.CrochemoreRepScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "crochemore.scan")
	if err != nil {
		return domain.CrochemoreRepScanRecord{}, err
	}

	spec := crochemore.PresetCrochemoreSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, cErr := crochemore.ScanCrochemore(spec)
	if cErr != nil {
		return domain.CrochemoreRepScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
	}

	stats := make([]domain.CrochemoreMotifRecordItem, len(rep.MotifStats))
	for i, ms := range rep.MotifStats {
		stats[i] = domain.CrochemoreMotifRecordItem{
			MotifID:              ms.MotifID,
			Pattern:              ms.Pattern,
			PatternLenM:          ms.PatternLenM,
			Severity:             ms.Severity,
			Occurrences:          ms.Occurrences,
			MaxTandemExponent:    ms.MaxTandemExponent,
			PositionedBurstCount: ms.PositionedBurstCount,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.CrochemoreRepScanRecord{
		ScanID:                     rep.ScanID + "_" + genID("crc")[4:10],
		OrgID:                      org.OrgID,
		PrimitiveOrdinal:           rep.PrimitiveOrdinal,
		ScannerName:                rep.ScannerName,
		Preset:                     rep.Preset,
		PayloadBytesN:              rep.PayloadBytesN,
		RefinementLevelsRun:        rep.RefinementLevelsRun,
		SmallClassTouchesTotal:     rep.SmallClassTouchesTotal,
		NLog2NWorkBoundCap:         rep.NLog2NWorkBoundCap,
		MaximalPositionedRepsCount: rep.MaximalPositionedRepsCount,
		PrimitiveSquaresTotal:      rep.PrimitiveSquaresTotal,
		MaxExponentObserved:        rep.MaxExponentObserved,
		LongestRepetitionLength:    rep.LongestRepetitionLength,
		LongestRepetitionPreview:   rep.LongestRepetitionPreview,
		SquareFreeString:           rep.SquareFreeString,
		TotalMotifHits:             rep.TotalMotifHits,
		WarnMotifHits:              rep.WarnMotifHits,
		CriticalMotifHits:          rep.CriticalMotifHits,
		WeightedAnomalyScore:       rep.WeightedAnomalyScore,
		AnomalyScoreCap:            rep.AnomalyScoreCap,
		ScoreUtilizationPct:        rep.ScoreUtilizationPct,
		ClampedScoreRingPct:        rep.ClampedScoreRingPct,
		SmallHalfWorkBoundOK:       rep.SmallHalfWorkBoundOK,
		EquivPartitionExactOK:      rep.EquivPartitionExactOK,
		PrimitiveOracleExactOK:     rep.PrimitiveOracleExactOK,
		HealthScorePct:             rep.HealthScorePct,
		Diagnostic:                 rep.Diagnostic,
		MotifStats:                 stats,
		Verdict:                    rep.Verdict,
		GateCrochemoreSafe:         rep.GateCrochemoreSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		ScannedBy:                  actor.Email,
		ScannedAt:                  time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableCrochemoreRepScans, rec.ScanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.CrochemoreRepScanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "crochemore_scan", rec.ScanID, "crochemore.scan", "allow",
		fmt.Sprintf("Crochemore(1981) %s (%s) verdict=%s pos_reps=%d max_exp=%d", rec.ScannerName, rec.Preset, rec.Verdict, rec.MaximalPositionedRepsCount, rec.MaxExponentObserved))
	return rec, nil
}

// ListOrgCrochemoreRepScans lists Crochemore (1981) repetition scans newest-first.
func (s *Service) ListOrgCrochemoreRepScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.CrochemoreRepScanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "crochemore.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.CrochemoreRepScanRecord](ctx, s.Core.DB, domain.TableCrochemoreRepScans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (504th): Remez (1934) Chebyshev Equioscillation Minimax (/billing)
// ============================================================================

// RunRemezInput configures a Remez (1934) minimax polynomial SLA tariff settlement run.
type RunRemezInput struct {
	OrgID       string `json:"org_id"`
	PlannerName string `json:"planner_name"`
	Preset      string `json:"preset"`
}

// RunOrgRemezSolve executes Remez (1934) Chebyshev equioscillation minimax SLA settlement.
func (s *Service) RunOrgRemezSolve(ctx context.Context, actor *domain.User, in RunRemezInput) (domain.RemezPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "remez.solve")
	if err != nil {
		return domain.RemezPlanRecord{}, err
	}

	spec := remez.PresetRemezSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PlannerName))
	rep, cErr := remez.SolveRemez(spec)
	if cErr != nil {
		return domain.RemezPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
	}

	curves := make([]domain.RemezCurveRecordItem, len(rep.CurveAudits))
	for i, ca := range rep.CurveAudits {
		curves[i] = domain.RemezCurveRecordItem{
			CurveName:                  ca.CurveName,
			DegreeN:                    ca.DegreeN,
			AlternationPointsCount:     ca.AlternationPointsCount,
			ExchangeIterations:         ca.ExchangeIterations,
			ValleePoussinLowerBound:    ca.ValleePoussinLowerBound,
			MinimaxUpperLInfErr:        ca.MinimaxUpperLInfErr,
			RelativeBracketGap:         ca.RelativeBracketGap,
			ChebyshevInterpLInfErr:     ca.ChebyshevInterpLInfErr,
			MinimaxGainPct:             ca.MinimaxGainPct,
			SettledMinimaxSpendUSD:     ca.SettledMinimaxSpendUSD,
			ExactReferenceSpendUSD:     ca.ExactReferenceSpendUSD,
			ClampedSpendSharePct:       ca.ClampedSpendSharePct,
			AlternatingSignsVerifiedOK: ca.AlternatingSignsVerifiedOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.RemezPlanRecord{
		PlanID:                       rep.PlanID + "_" + genID("rmz")[4:10],
		OrgID:                        org.OrgID,
		PrimitiveOrdinal:             rep.PrimitiveOrdinal,
		PlannerName:                  rep.PlannerName,
		Preset:                       rep.Preset,
		CurvesCount:                  rep.CurvesCount,
		TotalAlternationNodes:        rep.TotalAlternationNodes,
		TotalExchangeIterations:      rep.TotalExchangeIterations,
		MaxMinimaxLInfErr:            rep.MaxMinimaxLInfErr,
		MaxChebyshevInterpLInfErr:    rep.MaxChebyshevInterpLInfErr,
		MaxRelativeBracketGap:        rep.MaxRelativeBracketGap,
		MeanMinimaxGainOverChebPct:   rep.MeanMinimaxGainOverChebPct,
		TotalSettledSpendUSD:         rep.TotalSettledSpendUSD,
		WindowBudgetCapUSD:           rep.WindowBudgetCapUSD,
		SpendUtilizationPct:          rep.SpendUtilizationPct,
		ClampedSpendRingPct:          rep.ClampedSpendRingPct,
		EquioscillationAlternatingOK: rep.EquioscillationAlternatingOK,
		DeLaValleePoussinBracketOK:   rep.DeLaValleePoussinBracketOK,
		BeatsChebyshevInterpolantOK:  rep.BeatsChebyshevInterpolantOK,
		AssuranceScorePct:            rep.AssuranceScorePct,
		Diagnostic:                   rep.Diagnostic,
		CurveAudits:                  curves,
		Verdict:                      rep.Verdict,
		GateRemezSafe:                rep.GateRemezSafe,
		ProofDigestSHA256:            rep.ProofDigestSHA256,
		ProofHeadHex:                 headHex,
		ProofTailHex:                 tailHex,
		SolvedBy:                     actor.Email,
		SolvedAt:                     time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableRemezPlans, rec.PlanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.RemezPlanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "remez_plan", rec.PlanID, "remez.solve", "allow",
		fmt.Sprintf("Remez(1934) %s (%s) verdict=%s spend=$%.2f gain=%.2f%%", rec.PlannerName, rec.Preset, rec.Verdict, rec.TotalSettledSpendUSD, rec.MeanMinimaxGainOverChebPct))
	return rec, nil
}

// ListOrgRemezPlans lists Remez (1934) minimax SLA plans newest-first.
func (s *Service) ListOrgRemezPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.RemezPlanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "remez.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.RemezPlanRecord](ctx, s.Core.DB, domain.TableRemezPlans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
