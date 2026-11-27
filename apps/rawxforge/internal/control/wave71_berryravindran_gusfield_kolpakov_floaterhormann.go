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
	"github.com/ericsonweah/rawgo/primitives/berryravindran"
	"github.com/ericsonweah/rawgo/primitives/floaterhormann"
	"github.com/ericsonweah/rawgo/primitives/gusfield"
	"github.com/ericsonweah/rawgo/primitives/kolpakovkucherov"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1 (505th): Berry-Ravindran 2-Char Lookahead Scanner (/servers + HostAgent)
// ============================================================================

// RunBerryRavindranInput configures a Berry-Ravindran (1999) 2-character lookahead certification run.
type RunBerryRavindranInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgBerryRavindranCertify executes Berry-Ravindran (1999) certification co-verified on HostAgent.
func (s *Service) RunOrgBerryRavindranCertify(ctx context.Context, actor *domain.User, in RunBerryRavindranInput) (domain.BerryRavindranProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "berryravindran.certify")
	if err != nil {
		return domain.BerryRavindranProofRecord{}, err
	}

	spec := berryravindran.PresetBerryRavindranSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	var rep *berryravindran.BerryRavindranReport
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
			var hResp agent.CertifyHostBerryRavindranResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostBerryRavindran", agent.CertifyHostBerryRavindranReq{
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
		localRep, cErr := berryravindran.CertifyBerryRavindran(spec)
		if cErr != nil {
			return domain.BerryRavindranProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	stats := make([]domain.BerryRavindranRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		stats[i] = domain.BerryRavindranRuleRecordItem{
			SigID:             rs.SigID,
			Pattern:           rs.Pattern,
			PatternLenM:       rs.PatternLenM,
			Severity:          rs.Severity,
			WindowsAligned:    rs.WindowsAligned,
			MaxMPlus2Jumps:    rs.MaxMPlus2Jumps,
			MeanStrideLength:  rs.MeanStrideLength,
			MatchesFound:      rs.MatchesFound,
			ByteComparisons:   rs.ByteComparisons,
			NaiveWorstComps:   rs.NaiveWorstComps,
			SavedVsNaiveComps: rs.SavedVsNaiveComps,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.BerryRavindranProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("brv")[4:10],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		PrimitiveOrdinal:          rep.PrimitiveOrdinal,
		ScannerName:               rep.ScannerName,
		Preset:                    rep.Preset,
		SignaturesCount:           rep.SignaturesCount,
		StreamBytesN:              rep.StreamBytesN,
		TotalWindowsAligned:       rep.TotalWindowsAligned,
		TotalMPlus2MaxJumps:       rep.TotalMPlus2MaxJumps,
		OverallMeanStrideLength:   rep.OverallMeanStrideLength,
		TotalByteComparisons:      rep.TotalByteComparisons,
		TotalNaiveWorstComps:      rep.TotalNaiveWorstComps,
		SavedVsNaiveComps:         rep.SavedVsNaiveComps,
		MeanComparisonsPerByte:    rep.MeanComparisonsPerByte,
		TotalMatchesFound:         rep.TotalMatchesFound,
		WarnMatchesCount:          rep.WarnMatchesCount,
		CriticalMatchesCount:      rep.CriticalMatchesCount,
		WeightedRiskScore:         rep.WeightedRiskScore,
		RiskCap:                   rep.RiskCap,
		RiskUtilizationPct:        rep.RiskUtilizationPct,
		ClampedRiskRingPct:        rep.ClampedRiskRingPct,
		TwoCharShiftBoundsSoundOK: rep.TwoCharShiftBoundsSoundOK,
		SublinearMPlus2StrideOK:   rep.SublinearMPlus2StrideOK,
		BruteForceOracleExactOK:   rep.BruteForceOracleExactOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		RuleStats:                 stats,
		Verdict:                   rep.Verdict,
		GateBerryRavindranSafe:    rep.GateBerryRavindranSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		CertifiedBy:               actor.Email,
		CertifiedAt:               time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBerryRavindranProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.BerryRavindranProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "berryravindran_proof", rec.ProofID, "berryravindran.certify", "allow",
		fmt.Sprintf("BerryRavindran(1999) %s (%s) verdict=%s comps=%d m+2_jumps=%d host_agent=%v",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalByteComparisons, rec.TotalMPlus2MaxJumps, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgBerryRavindranProofs lists Berry-Ravindran (1999) 2-char lookahead proofs newest-first.
func (s *Service) ListOrgBerryRavindranProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.BerryRavindranProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "berryravindran.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BerryRavindranProofRecord](ctx, s.Core.DB, domain.TableBerryRavindranProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (506th): Gusfield (1990) n-1 Max-Flow All-Pairs Cut Tree (/networking + HostAgent)
// ============================================================================

// RunGusfieldInput configures a Gusfield (1990) all-pairs minimum s-t cut tree certification run.
type RunGusfieldInput struct {
	OrgID        string `json:"org_id"`
	ServerID     string `json:"server_id,omitempty"`
	TopologyName string `json:"topology_name"`
	Preset       string `json:"preset"`
}

// RunOrgGusfieldCertify executes Gusfield (1990) all-pairs min-cut tree certification co-verified on HostAgent.
func (s *Service) RunOrgGusfieldCertify(ctx context.Context, actor *domain.User, in RunGusfieldInput) (domain.GusfieldProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "gusfield.certify")
	if err != nil {
		return domain.GusfieldProofRecord{}, err
	}

	spec := gusfield.PresetGusfieldSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TopologyName))
	var rep *gusfield.GusfieldReport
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
			var hResp agent.CertifyHostGusfieldResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostGusfield", agent.CertifyHostGusfieldReq{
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
		localRep, cErr := gusfield.CertifyGusfield(spec)
		if cErr != nil {
			return domain.GusfieldProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	edges := make([]domain.GusfieldTreeEdgeRecordItem, len(rep.TreeEdges))
	for i, te := range rep.TreeEdges {
		edges[i] = domain.GusfieldTreeEdgeRecordItem{
			ChildNode:        te.ChildNode,
			ParentNode:       te.ParentNode,
			TreeEdgeWeight:   te.TreeEdgeWeight,
			ActualGraphCut:   te.ActualGraphCut,
			SmallerSideCount: te.SmallerSideCount,
			CutEquivalentOK:  te.CutEquivalentOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.GusfieldProofRecord{
		ProofID:                     rep.ProofID + "_" + genID("gsf")[4:10],
		OrgID:                       org.OrgID,
		ServerID:                    serverID,
		PrimitiveOrdinal:            rep.PrimitiveOrdinal,
		TopologyName:                rep.TopologyName,
		Preset:                      rep.Preset,
		VerticesCount:               rep.VerticesCount,
		UndirectedEdgesCount:        rep.UndirectedEdgesCount,
		MaxFlowCallsExecuted:        rep.MaxFlowCallsExecuted,
		NaiveAllPairsFlowCalls:      rep.NaiveAllPairsFlowCalls,
		SavedFlowCallsVsAllPairs:    rep.SavedFlowCallsVsAllPairs,
		PairsCertifiedCount:         rep.PairsCertifiedCount,
		TargetPairFloor:             rep.TargetPairFloor,
		GlobalMinPairwiseCut:        rep.GlobalMinPairwiseCut,
		MaxPairwiseMinCut:           rep.MaxPairwiseMinCut,
		MeanPairwiseMinCut:          rep.MeanPairwiseMinCut,
		BottleneckPairLabel:         rep.BottleneckPairLabel,
		RiskUtilizationPct:          rep.RiskUtilizationPct,
		ClampedRiskRingPct:          rep.ClampedRiskRingPct,
		ExactNMinusOneCallsOK:       rep.ExactNMinusOneCallsOK,
		AllPairsFlowEquivalentOK:    rep.AllPairsFlowEquivalentOK,
		AllTreeEdgesCutEquivalentOK: rep.AllTreeEdgesCutEquivalentOK,
		AssuranceScorePct:           rep.AssuranceScorePct,
		HostAgentVerified:           hostVerified,
		Diagnostic:                  rep.Diagnostic,
		TreeEdges:                   edges,
		Verdict:                     rep.Verdict,
		GateGusfieldSafe:            rep.GateGusfieldSafe,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		ProofHeadHex:                headHex,
		ProofTailHex:                tailHex,
		CertifiedBy:                 actor.Email,
		CertifiedAt:                 time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableGusfieldProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.GusfieldProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "gusfield_proof", rec.ProofID, "gusfield.certify", "allow",
		fmt.Sprintf("Gusfield(1990) %s (%s) verdict=%s min_pair=%d (%s) flows=%d/%d host_agent=%v",
			rec.TopologyName, rec.Preset, rec.Verdict, rec.GlobalMinPairwiseCut, rec.BottleneckPairLabel, rec.MaxFlowCallsExecuted, rec.NaiveAllPairsFlowCalls, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgGusfieldProofs lists Gusfield (1990) all-pairs min-cut tree proofs newest-first.
func (s *Service) ListOrgGusfieldProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.GusfieldProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "gusfield.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.GusfieldProofRecord](ctx, s.Core.DB, domain.TableGusfieldProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (507th): Kolpakov-Kucherov (1999) Maximal Runs (/observability)
// ============================================================================

// RunKolpakovInput configures a Kolpakov-Kucherov (1999) maximal runs trace scan.
type RunKolpakovInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgKolpakovKucherovScan executes Kolpakov-Kucherov (1999) maximal runs trace scanning.
func (s *Service) RunOrgKolpakovKucherovScan(ctx context.Context, actor *domain.User, in RunKolpakovInput) (domain.KolpakovKucherovScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "kolpakov.scan")
	if err != nil {
		return domain.KolpakovKucherovScanRecord{}, err
	}

	spec := kolpakovkucherov.PresetKolpakovSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, cErr := kolpakovkucherov.ScanKolpakovKucherov(spec)
	if cErr != nil {
		return domain.KolpakovKucherovScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
	}

	stats := make([]domain.KolpakovMotifRecordItem, len(rep.MotifStats))
	for i, ms := range rep.MotifStats {
		stats[i] = domain.KolpakovMotifRecordItem{
			MotifID:           ms.MotifID,
			Pattern:           ms.Pattern,
			PatternLenM:       ms.PatternLenM,
			Severity:          ms.Severity,
			Occurrences:       ms.Occurrences,
			MaxFractionalExp:  ms.MaxFractionalExp,
			MatchingRunsCount: ms.MatchingRunsCount,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.KolpakovKucherovScanRecord{
		ScanID:                      rep.ScanID + "_" + genID("klp")[4:10],
		OrgID:                       org.OrgID,
		PrimitiveOrdinal:            rep.PrimitiveOrdinal,
		ScannerName:                 rep.ScannerName,
		Preset:                      rep.Preset,
		PayloadBytesN:               rep.PayloadBytesN,
		MaximalRunsCount:            rep.MaximalRunsCount,
		FractionalTailRunsCount:     rep.FractionalTailRunsCount,
		SumOfExponents:              rep.SumOfExponents,
		MaxFractionalExpObserved:    rep.MaxFractionalExpObserved,
		LongestRunLength:            rep.LongestRunLength,
		LongestRunPreview:           rep.LongestRunPreview,
		ZArrayEvaluationsTotal:      rep.ZArrayEvaluationsTotal,
		TotalMotifHits:              rep.TotalMotifHits,
		WarnMotifHits:               rep.WarnMotifHits,
		CriticalMotifHits:           rep.CriticalMotifHits,
		WeightedAnomalyScore:        rep.WeightedAnomalyScore,
		AnomalyScoreCap:             rep.AnomalyScoreCap,
		ScoreUtilizationPct:         rep.ScoreUtilizationPct,
		ClampedScoreRingPct:         rep.ClampedScoreRingPct,
		RunTheoremRhoLessThanNOK:    rep.RunTheoremRhoLessThanNOK,
		SumExponentsBoundOK:         rep.SumExponentsBoundOK,
		BruteForceRunsOracleExactOK: rep.BruteForceRunsOracleExactOK,
		HealthScorePct:              rep.HealthScorePct,
		Diagnostic:                  rep.Diagnostic,
		MotifStats:                  stats,
		Verdict:                     rep.Verdict,
		GateKolpakovSafe:            rep.GateKolpakovSafe,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		ProofHeadHex:                headHex,
		ProofTailHex:                tailHex,
		ScannedBy:                   actor.Email,
		ScannedAt:                   time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableKolpakovKucherovScans, rec.ScanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.KolpakovKucherovScanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "kolpakov_scan", rec.ScanID, "kolpakov.scan", "allow",
		fmt.Sprintf("Kolpakov-Kucherov(1999) %s (%s) verdict=%s runs=%d max_exp=%.4f", rec.ScannerName, rec.Preset, rec.Verdict, rec.MaximalRunsCount, rec.MaxFractionalExpObserved))
	return rec, nil
}

// ListOrgKolpakovKucherovScans lists Kolpakov-Kucherov (1999) maximal run scans newest-first.
func (s *Service) ListOrgKolpakovKucherovScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.KolpakovKucherovScanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "kolpakov.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.KolpakovKucherovScanRecord](ctx, s.Core.DB, domain.TableKolpakovKucherovScans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (508th): Floater-Hormann (2007) Pole-Free Rational Tariffs (/billing)
// ============================================================================

// RunFloaterHormannInput configures a Floater-Hormann (2007) pole-free rational tariff run.
type RunFloaterHormannInput struct {
	OrgID       string `json:"org_id"`
	PlannerName string `json:"planner_name"`
	Preset      string `json:"preset"`
}

// RunOrgFloaterHormannSolve executes Floater-Hormann (2007) pole-free rational SLA tariff settlement.
func (s *Service) RunOrgFloaterHormannSolve(ctx context.Context, actor *domain.User, in RunFloaterHormannInput) (domain.FloaterHormannPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "floaterhormann.solve")
	if err != nil {
		return domain.FloaterHormannPlanRecord{}, err
	}

	spec := floaterhormann.PresetFloaterHormannSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PlannerName))
	rep, cErr := floaterhormann.SolveFloaterHormann(spec)
	if cErr != nil {
		return domain.FloaterHormannPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
	}

	curves := make([]domain.FloaterHormannCurveRecordItem, len(rep.CurveAudits))
	for i, ca := range rep.CurveAudits {
		curves[i] = domain.FloaterHormannCurveRecordItem{
			CurveName:                    ca.CurveName,
			NodesCount:                   ca.NodesCount,
			BlendingDegreeD:              ca.BlendingDegreeD,
			FloaterHormannMaxAbsErr:      ca.FloaterHormannMaxAbsErr,
			EquispacedLagrangeMaxAbsErr:  ca.EquispacedLagrangeMaxAbsErr,
			RungeSuppressionRatio:        ca.RungeSuppressionRatio,
			MinClearedDenominatorAbs:     ca.MinClearedDenominatorAbs,
			SettledRationalSpendUSD:      ca.SettledRationalSpendUSD,
			ExactReferenceSpendUSD:       ca.ExactReferenceSpendUSD,
			ClampedSpendSharePct:         ca.ClampedSpendSharePct,
			AlternatingWeightsVerifiedOK: ca.AlternatingWeightsVerifiedOK,
			PoleFreeVerifiedOK:           ca.PoleFreeVerifiedOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.FloaterHormannPlanRecord{
		PlanID:                       rep.PlanID + "_" + genID("flh")[4:10],
		OrgID:                        org.OrgID,
		PrimitiveOrdinal:             rep.PrimitiveOrdinal,
		PlannerName:                  rep.PlannerName,
		Preset:                       rep.Preset,
		CurvesCount:                  rep.CurvesCount,
		TotalTariffNodes:             rep.TotalTariffNodes,
		MaxFloaterHormannAbsErr:      rep.MaxFloaterHormannAbsErr,
		MaxEquispacedLagrangeAbsErr:  rep.MaxEquispacedLagrangeAbsErr,
		MinRungeSuppressionRatio:     rep.MinRungeSuppressionRatio,
		TotalSettledSpendUSD:         rep.TotalSettledSpendUSD,
		WindowBudgetCapUSD:           rep.WindowBudgetCapUSD,
		SpendUtilizationPct:          rep.SpendUtilizationPct,
		ClampedSpendRingPct:          rep.ClampedSpendRingPct,
		StrictlyAlternatingWeightsOK: rep.StrictlyAlternatingWeightsOK,
		GuaranteedPoleFreeRealLineOK: rep.GuaranteedPoleFreeRealLineOK,
		HighOrderRungeDefeatedOK:     rep.HighOrderRungeDefeatedOK,
		AssuranceScorePct:            rep.AssuranceScorePct,
		Diagnostic:                   rep.Diagnostic,
		CurveAudits:                  curves,
		Verdict:                      rep.Verdict,
		GateFloaterHormannSafe:       rep.GateFloaterHormannSafe,
		ProofDigestSHA256:            rep.ProofDigestSHA256,
		ProofHeadHex:                 headHex,
		ProofTailHex:                 tailHex,
		SolvedBy:                     actor.Email,
		SolvedAt:                     time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableFloaterHormannPlans, rec.PlanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.FloaterHormannPlanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "floaterhormann_plan", rec.PlanID, "floaterhormann.solve", "allow",
		fmt.Sprintf("Floater-Hormann(2007) %s (%s) verdict=%s spend=$%.2f runge_ratio=%.1fx", rec.PlannerName, rec.Preset, rec.Verdict, rec.TotalSettledSpendUSD, rec.MinRungeSuppressionRatio))
	return rec, nil
}

// ListOrgFloaterHormannPlans lists Floater-Hormann (2007) pole-free rational tariff plans newest-first.
func (s *Service) ListOrgFloaterHormannPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.FloaterHormannPlanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "floaterhormann.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.FloaterHormannPlanRecord](ctx, s.Core.DB, domain.TableFloaterHormannPlans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
