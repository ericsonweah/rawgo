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
	"github.com/ericsonweah/rawgo/primitives/aaa"
	"github.com/ericsonweah/rawgo/primitives/bannai"
	"github.com/ericsonweah/rawgo/primitives/goldbergtarjan"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/zhutakaoka"
)

// ============================================================================
// Pillar 1 (509th): Zhu-Takaoka 2-Byte Boyer-Moore Scanner (/servers + HostAgent)
// ============================================================================

// RunZhuTakaokaInput configures a Zhu-Takaoka (1987) 2-byte Boyer-Moore certification run.
type RunZhuTakaokaInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgZhuTakaokaCertify executes Zhu-Takaoka (1987) certification co-verified on HostAgent.
func (s *Service) RunOrgZhuTakaokaCertify(ctx context.Context, actor *domain.User, in RunZhuTakaokaInput) (domain.ZhuTakaokaProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "zhutakaoka.certify")
	if err != nil {
		return domain.ZhuTakaokaProofRecord{}, err
	}

	spec := zhutakaoka.PresetZhuTakaokaSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	var rep *zhutakaoka.ZhuTakaokaReport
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
			var hResp agent.CertifyHostZhuTakaokaResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostZhuTakaoka", agent.CertifyHostZhuTakaokaReq{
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
		localRep, cErr := zhutakaoka.CertifyZhuTakaoka(spec)
		if cErr != nil {
			return domain.ZhuTakaokaProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	stats := make([]domain.ZhuTakaokaRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		stats[i] = domain.ZhuTakaokaRuleRecordItem{
			SigID:             rs.SigID,
			Pattern:           rs.Pattern,
			PatternLenM:       rs.PatternLenM,
			Severity:          rs.Severity,
			WindowsAligned:    rs.WindowsAligned,
			ZTBcWonCount:      rs.ZTBcWonCount,
			BMGsWonCount:      rs.BMGsWonCount,
			TiedShiftCount:    rs.TiedShiftCount,
			FullMShiftsCount:  rs.FullMShiftsCount,
			MeanStrideLength:  rs.MeanStrideLength,
			MatchesFound:      rs.MatchesFound,
			ByteComparisons:   rs.ByteComparisons,
			NaiveWorstComps:   rs.NaiveWorstComps,
			SavedVsNaiveComps: rs.SavedVsNaiveComps,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.ZhuTakaokaProofRecord{
		ProofID:                 rep.ProofID + "_" + genID("ztk")[4:10],
		OrgID:                   org.OrgID,
		ServerID:                serverID,
		PrimitiveOrdinal:        rep.PrimitiveOrdinal,
		ScannerName:             rep.ScannerName,
		Preset:                  rep.Preset,
		SignaturesCount:         rep.SignaturesCount,
		StreamBytesN:            rep.StreamBytesN,
		TotalWindowsAligned:     rep.TotalWindowsAligned,
		TotalZTBcWonWindows:     rep.TotalZTBcWonWindows,
		TotalBMGsWonWindows:     rep.TotalBMGsWonWindows,
		TotalFullMShifts:        rep.TotalFullMShifts,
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
		TwoByteBCBoundsSoundOK:  rep.TwoByteBCBoundsSoundOK,
		GoodSuffixBoundsSoundOK: rep.GoodSuffixBoundsSoundOK,
		BruteForceOracleExactOK: rep.BruteForceOracleExactOK,
		AssuranceScorePct:       rep.AssuranceScorePct,
		HostAgentVerified:       hostVerified,
		Diagnostic:              rep.Diagnostic,
		RuleStats:               stats,
		Verdict:                 rep.Verdict,
		GateZhuTakaokaSafe:      rep.GateZhuTakaokaSafe,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		CertifiedBy:             actor.Email,
		CertifiedAt:             time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableZhuTakaokaProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.ZhuTakaokaProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "zhutakaoka_proof", rec.ProofID, "zhutakaoka.certify", "allow",
		fmt.Sprintf("Zhu-Takaoka(1987) %s (%s) verdict=%s comps=%d stride=%.2f host_agent=%v",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalByteComparisons, rec.OverallMeanStrideLength, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgZhuTakaokaProofs lists Zhu-Takaoka (1987) 2-byte Boyer-Moore proofs newest-first.
func (s *Service) ListOrgZhuTakaokaProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.ZhuTakaokaProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "zhutakaoka.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ZhuTakaokaProofRecord](ctx, s.Core.DB, domain.TableZhuTakaokaProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (510th): Goldberg-Tarjan (1988) HLPP Max-Flow (/networking + HostAgent)
// ============================================================================

// RunGoldbergTarjanInput configures a Goldberg-Tarjan (1988) HLPP certification run.
type RunGoldbergTarjanInput struct {
	OrgID        string `json:"org_id"`
	ServerID     string `json:"server_id,omitempty"`
	TopologyName string `json:"topology_name"`
	Preset       string `json:"preset"`
}

// RunOrgGoldbergTarjanCertify executes Goldberg-Tarjan (1988) HLPP certification co-verified on HostAgent.
func (s *Service) RunOrgGoldbergTarjanCertify(ctx context.Context, actor *domain.User, in RunGoldbergTarjanInput) (domain.GoldbergTarjanProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "goldbergtarjan.certify")
	if err != nil {
		return domain.GoldbergTarjanProofRecord{}, err
	}

	spec := goldbergtarjan.PresetGoldbergTarjanSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TopologyName))
	var rep *goldbergtarjan.GoldbergTarjanReport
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
			var hResp agent.CertifyHostGoldbergTarjanResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostGoldbergTarjan", agent.CertifyHostGoldbergTarjanReq{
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
		localRep, cErr := goldbergtarjan.CertifyGoldbergTarjan(spec)
		if cErr != nil {
			return domain.GoldbergTarjanProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	arcs := make([]domain.GoldbergTarjanCutArcRecordItem, len(rep.SaturatedCutArcs))
	for i, ca := range rep.SaturatedCutArcs {
		arcs[i] = domain.GoldbergTarjanCutArcRecordItem{
			FromNode:    ca.FromNode,
			ToNode:      ca.ToNode,
			Capacity:    ca.Capacity,
			FlowSent:    ca.FlowSent,
			SaturatedOK: ca.SaturatedOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.GoldbergTarjanProofRecord{
		ProofID:                      rep.ProofID + "_" + genID("gtr")[4:10],
		OrgID:                        org.OrgID,
		ServerID:                     serverID,
		PrimitiveOrdinal:             rep.PrimitiveOrdinal,
		TopologyName:                 rep.TopologyName,
		Preset:                       rep.Preset,
		SourceNode:                   rep.SourceNode,
		SinkNode:                     rep.SinkNode,
		VerticesCount:                rep.VerticesCount,
		DirectedArcsCount:            rep.DirectedArcsCount,
		SaturatingPushesCount:        rep.SaturatingPushesCount,
		NonsaturatingPushesCount:     rep.NonsaturatingPushesCount,
		RelabelOperationsCount:       rep.RelabelOperationsCount,
		GapPrunedVerticesCount:       rep.GapPrunedVerticesCount,
		GlobalRelabelSweepsCount:     rep.GlobalRelabelSweepsCount,
		TargetFlowGbps:               rep.TargetFlowGbps,
		MaxFlowValueGbps:             rep.MaxFlowValueGbps,
		MinCutCapacityGbps:           rep.MinCutCapacityGbps,
		EdmondsKarpOracleFlowGbps:    rep.EdmondsKarpOracleFlowGbps,
		SourceSideVertices:           rep.SourceSideVertices,
		SinkSideVertices:             rep.SinkSideVertices,
		RiskUtilizationPct:           rep.RiskUtilizationPct,
		ClampedRiskRingPct:           rep.ClampedRiskRingPct,
		FlowConservationExactOK:      rep.FlowConservationExactOK,
		MaxFlowMinCutStrongDualityOK: rep.MaxFlowMinCutStrongDualityOK,
		EdmondsKarpOracleExactOK:     rep.EdmondsKarpOracleExactOK,
		AssuranceScorePct:            rep.AssuranceScorePct,
		HostAgentVerified:            hostVerified,
		Diagnostic:                   rep.Diagnostic,
		SaturatedCutArcs:             arcs,
		Verdict:                      rep.Verdict,
		GateGoldbergTarjanSafe:       rep.GateGoldbergTarjanSafe,
		ProofDigestSHA256:            rep.ProofDigestSHA256,
		ProofHeadHex:                 headHex,
		ProofTailHex:                 tailHex,
		CertifiedBy:                  actor.Email,
		CertifiedAt:                  time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableGoldbergTarjanProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.GoldbergTarjanProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "goldbergtarjan_proof", rec.ProofID, "goldbergtarjan.certify", "allow",
		fmt.Sprintf("Goldberg-Tarjan(1988) %s (%s) verdict=%s flow=%d cut=%d host_agent=%v",
			rec.TopologyName, rec.Preset, rec.Verdict, rec.MaxFlowValueGbps, rec.MinCutCapacityGbps, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgGoldbergTarjanProofs lists Goldberg-Tarjan (1988) HLPP proofs newest-first.
func (s *Service) ListOrgGoldbergTarjanProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.GoldbergTarjanProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "goldbergtarjan.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.GoldbergTarjanProofRecord](ctx, s.Core.DB, domain.TableGoldbergTarjanProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (511th): Bannai et al. (2017) Lyndon-Runs Theorem (/observability)
// ============================================================================

// RunBannaiInput configures a Bannai et al. (2017) Lyndon-Runs trace scan.
type RunBannaiInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgBannaiScan executes Bannai et al. (2017) Lyndon-Runs Theorem trace scanning.
func (s *Service) RunOrgBannaiScan(ctx context.Context, actor *domain.User, in RunBannaiInput) (domain.BannaiScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "bannai.scan")
	if err != nil {
		return domain.BannaiScanRecord{}, err
	}

	spec := bannai.PresetBannaiSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, cErr := bannai.ScanBannai(spec)
	if cErr != nil {
		return domain.BannaiScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
	}

	stats := make([]domain.BannaiMotifRecordItem, len(rep.MotifStats))
	for i, ms := range rep.MotifStats {
		stats[i] = domain.BannaiMotifRecordItem{
			MotifID:           ms.MotifID,
			Pattern:           ms.Pattern,
			PatternLenM:       ms.PatternLenM,
			Severity:          ms.Severity,
			Occurrences:       ms.Occurrences,
			MaxFractionalExp:  ms.MaxFractionalExp,
			LyndonRunsMatched: ms.LyndonRunsMatched,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.BannaiScanRecord{
		ScanID:                    rep.ScanID + "_" + genID("bni")[4:10],
		OrgID:                     org.OrgID,
		PrimitiveOrdinal:          rep.PrimitiveOrdinal,
		ScannerName:               rep.ScannerName,
		Preset:                    rep.Preset,
		PayloadBytesN:             rep.PayloadBytesN,
		MaximalRunsCount:          rep.MaximalRunsCount,
		NonUnitLyndonRootsCount:   rep.NonUnitLyndonRootsCount,
		ForwardOrderRunsCount:     rep.ForwardOrderRunsCount,
		InvertedOrderRunsCount:    rep.InvertedOrderRunsCount,
		SumOfExponents:            rep.SumOfExponents,
		MaxFractionalExpObserved:  rep.MaxFractionalExpObserved,
		LCEQueriesExecuted:        rep.LCEQueriesExecuted,
		TotalMotifHits:            rep.TotalMotifHits,
		WarnMotifHits:             rep.WarnMotifHits,
		CriticalMotifHits:         rep.CriticalMotifHits,
		WeightedAnomalyScore:      rep.WeightedAnomalyScore,
		AnomalyScoreCap:           rep.AnomalyScoreCap,
		ScoreUtilizationPct:       rep.ScoreUtilizationPct,
		ClampedScoreRingPct:       rep.ClampedScoreRingPct,
		ComplementaryUnitLyndonOK: rep.ComplementaryUnitLyndonOK,
		BannaiRhoStrictLessNOK:    rep.BannaiRhoStrictLessNOK,
		RunsSetOracleExactOK:      rep.RunsSetOracleExactOK,
		HealthScorePct:            rep.HealthScorePct,
		Diagnostic:                rep.Diagnostic,
		MotifStats:                stats,
		Verdict:                   rep.Verdict,
		GateBannaiSafe:            rep.GateBannaiSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		ScannedBy:                 actor.Email,
		ScannedAt:                 time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBannaiScans, rec.ScanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.BannaiScanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "bannai_scan", rec.ScanID, "bannai.scan", "allow",
		fmt.Sprintf("Bannai(2017) %s (%s) verdict=%s runs=%d roots>1=%d", rec.ScannerName, rec.Preset, rec.Verdict, rec.MaximalRunsCount, rec.NonUnitLyndonRootsCount))
	return rec, nil
}

// ListOrgBannaiScans lists Bannai et al. (2017) Lyndon-Runs scans newest-first.
func (s *Service) ListOrgBannaiScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.BannaiScanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "bannai.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BannaiScanRecord](ctx, s.Core.DB, domain.TableBannaiScans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (512th): AAA (2018) Greedy Loewner-SVD Rational Tariffs (/billing)
// ============================================================================

// RunAAAInput configures a Nakatsukasa-Sete-Trefethen (2018) AAA rational tariff run.
type RunAAAInput struct {
	OrgID       string `json:"org_id"`
	PlannerName string `json:"planner_name"`
	Preset      string `json:"preset"`
}

// RunOrgAAASolve executes AAA (2018) greedy Loewner-SVD rational SLA tariff settlement.
func (s *Service) RunOrgAAASolve(ctx context.Context, actor *domain.User, in RunAAAInput) (domain.AAAPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "aaa.solve")
	if err != nil {
		return domain.AAAPlanRecord{}, err
	}

	spec := aaa.PresetAAASpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PlannerName))
	rep, cErr := aaa.SolveAAA(spec)
	if cErr != nil {
		return domain.AAAPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
	}

	curves := make([]domain.AAACurveRecordItem, len(rep.CurveAudits))
	for i, ca := range rep.CurveAudits {
		curves[i] = domain.AAACurveRecordItem{
			CurveName:                 ca.CurveName,
			SupportPointsSelected:     ca.SupportPointsSelected,
			RationalTypeDegree:        ca.RationalTypeDegree,
			SmallestLoewnerSigma:      ca.SmallestLoewnerSigma,
			AAAMaxDiscreteErr:         ca.AAAMaxDiscreteErr,
			AAAMaxDenseHoldoutErr:     ca.AAAMaxDenseHoldoutErr,
			ChebyshevPolySameDegErr:   ca.ChebyshevPolySameDegErr,
			RationalGainRatioOverPoly: ca.RationalGainRatioOverPoly,
			SettledAAASpendUSD:        ca.SettledAAASpendUSD,
			ExactReferenceSpendUSD:    ca.ExactReferenceSpendUSD,
			ClampedSpendSharePct:      ca.ClampedSpendSharePct,
			SupportInterpolatingExact: ca.SupportInterpolatingExact,
			UnitNormWeightsVerifiedOK: ca.UnitNormWeightsVerifiedOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.AAAPlanRecord{
		PlanID:                      rep.PlanID + "_" + genID("aaa")[4:10],
		OrgID:                       org.OrgID,
		PrimitiveOrdinal:            rep.PrimitiveOrdinal,
		PlannerName:                 rep.PlannerName,
		Preset:                      rep.Preset,
		CurvesCount:                 rep.CurvesCount,
		TotalSupportPointsUsed:      rep.TotalSupportPointsUsed,
		MaxAAAHoldoutAbsErr:         rep.MaxAAAHoldoutAbsErr,
		MaxChebyshevPolyAbsErr:      rep.MaxChebyshevPolyAbsErr,
		MinGainRatioOverPoly:        rep.MinGainRatioOverPoly,
		TotalSettledSpendUSD:        rep.TotalSettledSpendUSD,
		WindowBudgetCapUSD:          rep.WindowBudgetCapUSD,
		SpendUtilizationPct:         rep.SpendUtilizationPct,
		ClampedSpendRingPct:         rep.ClampedSpendRingPct,
		LoewnerSVDUnitWeightsOK:     rep.LoewnerSVDUnitWeightsOK,
		SupportInterpolationExactOK: rep.SupportInterpolationExactOK,
		BeatsSameDegreePolynomialOK: rep.BeatsSameDegreePolynomialOK,
		AssuranceScorePct:           rep.AssuranceScorePct,
		Diagnostic:                  rep.Diagnostic,
		CurveAudits:                 curves,
		Verdict:                     rep.Verdict,
		GateAAASafe:                 rep.GateAAASafe,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		ProofHeadHex:                headHex,
		ProofTailHex:                tailHex,
		SolvedBy:                    actor.Email,
		SolvedAt:                    time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableAAAPlans, rec.PlanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.AAAPlanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "aaa_plan", rec.PlanID, "aaa.solve", "allow",
		fmt.Sprintf("AAA(2018) %s (%s) verdict=%s spend=$%.2f min_gain=%.1fx", rec.PlannerName, rec.Preset, rec.Verdict, rec.TotalSettledSpendUSD, rec.MinGainRatioOverPoly))
	return rec, nil
}

// ListOrgAAAPlans lists AAA (2018) Loewner-SVD rational tariff plans newest-first.
func (s *Service) ListOrgAAAPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.AAAPlanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "aaa.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.AAAPlanRecord](ctx, s.Core.DB, domain.TableAAAPlans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
