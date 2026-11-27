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
	"github.com/ericsonweah/rawgo/primitives/barycentric"
	"github.com/ericsonweah/rawgo/primitives/haoorlin"
	"github.com/ericsonweah/rawgo/primitives/mainlorentz"
	"github.com/ericsonweah/rawgo/primitives/newtoncotes"
	"github.com/ericsonweah/rawgo/primitives/raita"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1 (496th): Raita Three-Guard L-F-M Stream Certifier (/servers + HostAgent)
// ============================================================================

// RunRaitaInput configures a Raita Three-Guard L-F-M certification run.
type RunRaitaInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgRaitaCertify executes Raita L-F-M certification co-verified on HostAgent.
func (s *Service) RunOrgRaitaCertify(ctx context.Context, actor *domain.User, in RunRaitaInput) (domain.RaitaProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "raita.certify")
	if err != nil {
		return domain.RaitaProofRecord{}, err
	}

	spec := raita.PresetRaitaSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	var rep *raita.RaitaReport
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
			var hResp agent.CertifyHostRaitaResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostRaita", agent.CertifyHostRaitaReq{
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
		localRep, cErr := raita.CertifyRaita(spec)
		if cErr != nil {
			return domain.RaitaProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	stats := make([]domain.RaitaRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		stats[i] = domain.RaitaRuleRecordItem{
			SigID:                rs.SigID,
			Pattern:              rs.Pattern,
			PatternLenM:          rs.PatternLenM,
			Severity:             rs.Severity,
			WindowsAligned:       rs.WindowsAligned,
			RejectedAtLastGuard:  rs.RejectedAtLastGuard,
			RejectedAtFirstGuard: rs.RejectedAtFirstGuard,
			RejectedAtMidGuard:   rs.RejectedAtMidGuard,
			InteriorScansCount:   rs.InteriorScansCount,
			MatchesFound:         rs.MatchesFound,
			ByteComparisons:      rs.ByteComparisons,
			NaiveWorstComps:      rs.NaiveWorstComps,
			SavedVsNaiveComps:    rs.SavedVsNaiveComps,
			GuardRejectionPct:    rs.GuardRejectionPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.RaitaProofRecord{
		ProofID:                  rep.ProofID + "_" + genID("rta")[4:10],
		OrgID:                    org.OrgID,
		ServerID:                 serverID,
		ScannerName:              rep.ScannerName,
		Preset:                   rep.Preset,
		SignaturesCount:          rep.SignaturesCount,
		StreamBytesN:             rep.StreamBytesN,
		TotalWindowsAligned:      rep.TotalWindowsAligned,
		TotalLastGuardRejects:    rep.TotalLastGuardRejects,
		TotalFirstGuardRejects:   rep.TotalFirstGuardRejects,
		TotalMidGuardRejects:     rep.TotalMidGuardRejects,
		TotalInteriorScans:       rep.TotalInteriorScans,
		TotalByteComparisons:     rep.TotalByteComparisons,
		TotalNaiveWorstComps:     rep.TotalNaiveWorstComps,
		SavedVsNaiveComps:        rep.SavedVsNaiveComps,
		MeanComparisonsPerByte:   rep.MeanComparisonsPerByte,
		GuardFilterEfficiencyPct: rep.GuardFilterEfficiencyPct,
		TotalMatchesFound:        rep.TotalMatchesFound,
		WarnMatchesCount:         rep.WarnMatchesCount,
		CriticalMatchesCount:     rep.CriticalMatchesCount,
		WeightedRiskScore:        rep.WeightedRiskScore,
		RiskCap:                  rep.RiskCap,
		RiskUtilizationPct:       rep.RiskUtilizationPct,
		ClampedRiskRingPct:       rep.ClampedRiskRingPct,
		ThreeGuardOrderSoundOK:   rep.ThreeGuardOrderSoundOK,
		SublinearStrideSavedOK:   rep.SublinearStrideSavedOK,
		BruteForceOracleExactOK:  rep.BruteForceOracleExactOK,
		AssuranceScorePct:        rep.AssuranceScorePct,
		HostAgentVerified:        hostVerified,
		Diagnostic:               rep.Diagnostic,
		RuleStats:                stats,
		Verdict:                  rep.Verdict,
		GateRaitaSafe:            rep.GateRaitaSafe,
		ProofDigestSHA256:        rep.ProofDigestSHA256,
		ProofHeadHex:             headHex,
		ProofTailHex:             tailHex,
		CertifiedBy:              actor.Email,
		CertifiedAt:              time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableRaitaProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.RaitaProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "raita_proof", rec.ProofID, "raita.certify", "allow",
		fmt.Sprintf("Raita L-F-M %s (%s) verdict=%s comps=%d host_agent=%v", rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalByteComparisons, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgRaitaProofs lists Raita L-F-M proof records newest-first.
func (s *Service) ListOrgRaitaProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.RaitaProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "raita.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.RaitaProofRecord](ctx, s.Core.DB, domain.TableRaitaProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (497th): Hao-Orlin Directed Global Minimum-Cut (/networking + HostAgent)
// ============================================================================

// RunHaoOrlinInput configures a Hao-Orlin directed global minimum-cut certification run.
type RunHaoOrlinInput struct {
	OrgID        string `json:"org_id"`
	ServerID     string `json:"server_id,omitempty"`
	TopologyName string `json:"topology_name"`
	Preset       string `json:"preset"`
}

// RunOrgHaoOrlinCertify executes Hao-Orlin directed global min-cut certification co-verified on HostAgent.
func (s *Service) RunOrgHaoOrlinCertify(ctx context.Context, actor *domain.User, in RunHaoOrlinInput) (domain.HaoOrlinProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "haoorlin.certify")
	if err != nil {
		return domain.HaoOrlinProofRecord{}, err
	}

	spec := haoorlin.PresetHaoOrlinSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TopologyName))
	var rep *haoorlin.HaoOrlinReport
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
			var hResp agent.CertifyHostHaoOrlinResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostHaoOrlin", agent.CertifyHostHaoOrlinReq{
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
		localRep, cErr := haoorlin.CertifyHaoOrlin(spec)
		if cErr != nil {
			return domain.HaoOrlinProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	phases := make([]domain.HaoOrlinPhaseRecordItem, len(rep.PhaseAudits))
	for i, pa := range rep.PhaseAudits {
		phases[i] = domain.HaoOrlinPhaseRecordItem{
			Direction:     pa.Direction,
			SourceNode:    pa.SourceNode,
			SinkNode:      pa.SinkNode,
			DirectedCut:   pa.DirectedCut,
			SourceSideCnt: pa.SourceSideCnt,
			PushesCount:   pa.PushesCount,
			RelabelsCount: pa.RelabelsCount,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.HaoOrlinProofRecord{
		ProofID:                      rep.ProofID + "_" + genID("hao")[4:10],
		OrgID:                        org.OrgID,
		ServerID:                     serverID,
		TopologyName:                 rep.TopologyName,
		Preset:                       rep.Preset,
		VerticesCount:                rep.VerticesCount,
		DirectedArcsCount:            rep.DirectedArcsCount,
		TotalDirectedCapacity:        rep.TotalDirectedCapacity,
		TargetDirLambda:              rep.TargetDirLambda,
		GlobalDirMinCutLambda:        rep.GlobalDirMinCutLambda,
		ReverseCutCapacity:           rep.ReverseCutCapacity,
		UndirectedSumAtWitnessCut:    rep.UndirectedSumAtWitnessCut,
		AsymmetryRatio:               rep.AsymmetryRatio,
		WitnessSourcePartition:       rep.WitnessSourcePartition,
		WitnessSinkPartition:         rep.WitnessSinkPartition,
		MaxShortestDirectedHopMS:     rep.MaxShortestDirectedHopMS,
		MaxHopMSCap:                  rep.MaxHopMSCap,
		TotalPushOps:                 rep.TotalPushOps,
		TotalRelabelOps:              rep.TotalRelabelOps,
		RiskUtilizationPct:           rep.RiskUtilizationPct,
		ClampedRiskRingPct:           rep.ClampedRiskRingPct,
		Rooted2NMinus2CompletenessOK: rep.Rooted2NMinus2CompletenessOK,
		WitnessCutSumMatchesFlowOK:   rep.WitnessCutSumMatchesFlowOK,
		EdmondsKarpOracleExactOK:     rep.EdmondsKarpOracleExactOK,
		AssuranceScorePct:            rep.AssuranceScorePct,
		HostAgentVerified:            hostVerified,
		Diagnostic:                   rep.Diagnostic,
		PhaseAudits:                  phases,
		Verdict:                      rep.Verdict,
		GateHaoOrlinSafe:             rep.GateHaoOrlinSafe,
		ProofDigestSHA256:            rep.ProofDigestSHA256,
		ProofHeadHex:                 headHex,
		ProofTailHex:                 tailHex,
		CertifiedBy:                  actor.Email,
		CertifiedAt:                  time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableHaoOrlinProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.HaoOrlinProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "haoorlin_proof", rec.ProofID, "haoorlin.certify", "allow",
		fmt.Sprintf("Hao-Orlin %s (%s) verdict=%s lambda_dir=%d host_agent=%v", rec.TopologyName, rec.Preset, rec.Verdict, rec.GlobalDirMinCutLambda, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgHaoOrlinProofs lists Hao-Orlin directed min-cut proofs newest-first.
func (s *Service) ListOrgHaoOrlinProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.HaoOrlinProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "haoorlin.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.HaoOrlinProofRecord](ctx, s.Core.DB, domain.TableHaoOrlinProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (498th): Main-Lorentz O(N log N) Tandem-Square Detector (/observability)
// ============================================================================

// RunMainLorentzInput configures a Main-Lorentz O(N log N) tandem-square scan.
type RunMainLorentzInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgMainLorentzScan executes Main-Lorentz O(N log N) tandem-repeat scanning.
func (s *Service) RunOrgMainLorentzScan(ctx context.Context, actor *domain.User, in RunMainLorentzInput) (domain.MainLorentzScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "mainlorentz.scan")
	if err != nil {
		return domain.MainLorentzScanRecord{}, err
	}

	spec := mainlorentz.PresetMainLorentzSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, cErr := mainlorentz.ScanMainLorentz(spec)
	if cErr != nil {
		return domain.MainLorentzScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
	}

	stats := make([]domain.MainLorentzMotifRecordItem, len(rep.MotifStats))
	for i, ms := range rep.MotifStats {
		stats[i] = domain.MainLorentzMotifRecordItem{
			MotifID:            ms.MotifID,
			Pattern:            ms.Pattern,
			Severity:           ms.Severity,
			Occurrences:        ms.Occurrences,
			TandemSquareCopies: ms.TandemSquareCopies,
			ShortestPeriodP:    ms.ShortestPeriodP,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.MainLorentzScanRecord{
		ScanID:                     rep.ScanID + "_" + genID("mlz")[4:10],
		OrgID:                      org.OrgID,
		ScannerName:                rep.ScannerName,
		Preset:                     rep.Preset,
		PayloadBytesN:              rep.PayloadBytesN,
		CompactIntervalsCount:      rep.CompactIntervalsCount,
		TotalSquareOccurrences:     rep.TotalSquareOccurrences,
		DistinctSquareSubstrings:   rep.DistinctSquareSubstrings,
		ShortestSquarePeriodP:      rep.ShortestSquarePeriodP,
		LongestSquarePeriodP:       rep.LongestSquarePeriodP,
		LongestSquarePreview:       rep.LongestSquarePreview,
		SquareFreeString:           rep.SquareFreeString,
		ZArrayEvaluationsTotal:     rep.ZArrayEvaluationsTotal,
		NLog2NWorkBoundCap:         rep.NLog2NWorkBoundCap,
		TotalMotifHits:             rep.TotalMotifHits,
		WarnMotifHits:              rep.WarnMotifHits,
		CriticalMotifHits:          rep.CriticalMotifHits,
		WeightedAnomalyScore:       rep.WeightedAnomalyScore,
		AnomalyScoreCap:            rep.AnomalyScoreCap,
		ScoreUtilizationPct:        rep.ScoreUtilizationPct,
		ClampedScoreRingPct:        rep.ClampedScoreRingPct,
		DivideConquerBoundOK:       rep.DivideConquerBoundOK,
		SquareOracleExactMatchOK:   rep.SquareOracleExactMatchOK,
		IntervalDecompConsistentOK: rep.IntervalDecompConsistentOK,
		HealthScorePct:             rep.HealthScorePct,
		Diagnostic:                 rep.Diagnostic,
		MotifStats:                 stats,
		Verdict:                    rep.Verdict,
		GateMainLorentzSafe:        rep.GateMainLorentzSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		ScannedBy:                  actor.Email,
		ScannedAt:                  time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableMainLorentzScans, rec.ScanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.MainLorentzScanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "mainlorentz_scan", rec.ScanID, "mainlorentz.scan", "allow",
		fmt.Sprintf("Main-Lorentz %s (%s) verdict=%s squares=%d", rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalSquareOccurrences))
	return rec, nil
}

// ListOrgMainLorentzScans lists Main-Lorentz tandem-square scans newest-first.
func (s *Service) ListOrgMainLorentzScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.MainLorentzScanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "mainlorentz.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.MainLorentzScanRecord](ctx, s.Core.DB, domain.TableMainLorentzScans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (499th): Newton-Cotes Exact Rational Boole/Weddle Quadrature (/billing)
// ============================================================================

// RunNewtonCotesInput configures an Exact Rational Newton-Cotes SLA settlement run.
type RunNewtonCotesInput struct {
	OrgID          string `json:"org_id"`
	IntegratorName string `json:"integrator_name"`
	Preset         string `json:"preset"`
}

// RunOrgNewtonCotesSolve executes Exact Rational Newton-Cotes Boole/Weddle SLA billing settlement.
func (s *Service) RunOrgNewtonCotesSolve(ctx context.Context, actor *domain.User, in RunNewtonCotesInput) (domain.NewtonCotesPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "newtoncotes.solve")
	if err != nil {
		return domain.NewtonCotesPlanRecord{}, err
	}

	spec := newtoncotes.PresetNewtonCotesSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.IntegratorName))
	rep, cErr := newtoncotes.SolveNewtonCotes(spec)
	if cErr != nil {
		return domain.NewtonCotesPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
	}

	pools := make([]domain.NewtonCotesPoolRecordItem, len(rep.PoolResults))
	for i, pl := range rep.PoolResults {
		pools[i] = domain.NewtonCotesPoolRecordItem{
			PoolName:              pl.PoolName,
			RuleLabel:             pl.RuleLabel,
			ClosedOrderN:          pl.ClosedOrderN,
			CompositePanels:       pl.CompositePanels,
			TotalNodesEvaluated:   pl.TotalNodesEvaluated,
			AnalyticExactUSD:      pl.AnalyticExactUSD,
			SettledSpendUSD:       pl.SettledSpendUSD,
			NewtonCotesAbsErr:     pl.NewtonCotesAbsErr,
			TrapezoidSameNodesErr: pl.TrapezoidSameNodesErr,
			ClampedSpendSharePct:  pl.ClampedSpendSharePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.NewtonCotesPlanRecord{
		PlanID:                       rep.PlanID + "_" + genID("nct")[4:10],
		OrgID:                        org.OrgID,
		IntegratorName:               rep.IntegratorName,
		Preset:                       rep.Preset,
		PoolsCount:                   rep.PoolsCount,
		TotalFunctionEvals:           rep.TotalFunctionEvals,
		FineTrapezoidNeededEvals:     rep.FineTrapezoidNeededEvals,
		SavedEvalsVsTrapezoid:        rep.SavedEvalsVsTrapezoid,
		BooleRationalWeights:         rep.BooleRationalWeights,
		TotalSettledSpendUSD:         rep.TotalSettledSpendUSD,
		WindowBudgetCapUSD:           rep.WindowBudgetCapUSD,
		MaxNewtonCotesAbsErr:         rep.MaxNewtonCotesAbsErr,
		MaxTrapezoidSameNodesErr:     rep.MaxTrapezoidSameNodesErr,
		SpendUtilizationPct:          rep.SpendUtilizationPct,
		ClampedSpendRingPct:          rep.ClampedSpendRingPct,
		ExactRationalWeightsSumOneOK: rep.ExactRationalWeightsSumOneOK,
		EvenOrderSuperconvergenceOK:  rep.EvenOrderSuperconvergenceOK,
		BeatsCompositeTrapezoidOK:    rep.BeatsCompositeTrapezoidOK,
		AssuranceScorePct:            rep.AssuranceScorePct,
		Diagnostic:                   rep.Diagnostic,
		PoolResults:                  pools,
		Verdict:                      rep.Verdict,
		GateNewtonCotesSafe:          rep.GateNewtonCotesSafe,
		ProofDigestSHA256:            rep.ProofDigestSHA256,
		ProofHeadHex:                 headHex,
		ProofTailHex:                 tailHex,
		SolvedBy:                     actor.Email,
		SolvedAt:                     time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableNewtonCotesPlans, rec.PlanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.NewtonCotesPlanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "newtoncotes_plan", rec.PlanID, "newtoncotes.solve", "allow",
		fmt.Sprintf("Newton-Cotes %s (%s) verdict=%s spend=$%.2f", rec.IntegratorName, rec.Preset, rec.Verdict, rec.TotalSettledSpendUSD))
	return rec, nil
}

// ListOrgNewtonCotesPlans lists Exact Rational Newton-Cotes SLA plans newest-first.
func (s *Service) ListOrgNewtonCotesPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.NewtonCotesPlanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "newtoncotes.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.NewtonCotesPlanRecord](ctx, s.Core.DB, domain.TableNewtonCotesPlans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}

// ============================================================================
// Pillar 5 (500th MILESTONE!): Second-Kind Barycentric Chebyshev (/billing)
// ============================================================================

// RunBarycentricInput configures a 500th-Milestone Barycentric Chebyshev spectral plan.
type RunBarycentricInput struct {
	OrgID       string `json:"org_id"`
	PlannerName string `json:"planner_name"`
	Preset      string `json:"preset"`
}

// RunOrgBarycentricSolve executes 500th-Milestone Second-Kind Barycentric Chebyshev spectral settlement.
func (s *Service) RunOrgBarycentricSolve(ctx context.Context, actor *domain.User, in RunBarycentricInput) (domain.BarycentricPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "barycentric.solve")
	if err != nil {
		return domain.BarycentricPlanRecord{}, err
	}

	spec := barycentric.PresetBarycentricSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PlannerName))
	rep, cErr := barycentric.SolveBarycentric(spec)
	if cErr != nil {
		return domain.BarycentricPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
	}

	curves := make([]domain.BarycentricCurveRecordItem, len(rep.CurveAudits))
	for i, ca := range rep.CurveAudits {
		curves[i] = domain.BarycentricCurveRecordItem{
			CurveName:                ca.CurveName,
			DegreeN:                  ca.DegreeN,
			NodesEvaluated:           ca.NodesEvaluated,
			ChebyshevLebesgueLambda:  ca.ChebyshevLebesgueLambda,
			EquispacedLebesgueLambda: ca.EquispacedLebesgueLambda,
			ChebyshevMaxInterpAbsErr: ca.ChebyshevMaxInterpAbsErr,
			EquispacedRungeMaxAbsErr: ca.EquispacedRungeMaxAbsErr,
			SpectralDerivativeMaxErr: ca.SpectralDerivativeMaxErr,
			SettledSpectralSpendUSD:  ca.SettledSpectralSpendUSD,
			AnalyticExactSpendUSD:    ca.AnalyticExactSpendUSD,
			ClampedSpendSharePct:     ca.ClampedSpendSharePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.BarycentricPlanRecord{
		PlanID:                        rep.PlanID + "_" + genID("brc")[4:10],
		OrgID:                         org.OrgID,
		MilestoneOrdinal:              rep.MilestoneOrdinal,
		PlannerName:                   rep.PlannerName,
		Preset:                        rep.Preset,
		CurvesCount:                   rep.CurvesCount,
		TotalSpectralNodes:            rep.TotalSpectralNodes,
		MaxChebyshevLebesgueLambda:    rep.MaxChebyshevLebesgueLambda,
		MaxEquispacedLebesgueLambda:   rep.MaxEquispacedLebesgueLambda,
		MaxChebyshevInterpAbsErr:      rep.MaxChebyshevInterpAbsErr,
		MaxEquispacedRungeAbsErr:      rep.MaxEquispacedRungeAbsErr,
		RungeSuppressionFactor:        rep.RungeSuppressionFactor,
		MaxSpectralDerivExactPolyErr:  rep.MaxSpectralDerivExactPolyErr,
		TotalSettledSpendUSD:          rep.TotalSettledSpendUSD,
		WindowBudgetCapUSD:            rep.WindowBudgetCapUSD,
		SpendUtilizationPct:           rep.SpendUtilizationPct,
		ClampedSpendRingPct:           rep.ClampedSpendRingPct,
		PartitionOfUnityExactOK:       rep.PartitionOfUnityExactOK,
		LogarithmicLebesgueBoundOK:    rep.LogarithmicLebesgueBoundOK,
		RungePhenomenonDefeatedOK:     rep.RungePhenomenonDefeatedOK,
		SpectralDiffMatrixExactPolyOK: rep.SpectralDiffMatrixExactPolyOK,
		AssuranceScorePct:             rep.AssuranceScorePct,
		Diagnostic:                    rep.Diagnostic,
		CurveAudits:                   curves,
		Verdict:                       rep.Verdict,
		GateBarycentricSafe:           rep.GateBarycentricSafe,
		ProofDigestSHA256:             rep.ProofDigestSHA256,
		ProofHeadHex:                  headHex,
		ProofTailHex:                  tailHex,
		SolvedBy:                      actor.Email,
		SolvedAt:                      time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBarycentricPlans, rec.PlanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.BarycentricPlanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "barycentric_plan", rec.PlanID, "barycentric.solve", "allow",
		fmt.Sprintf("500th Milestone Barycentric %s (%s) verdict=%s spend=$%.2f", rec.PlannerName, rec.Preset, rec.Verdict, rec.TotalSettledSpendUSD))
	return rec, nil
}

// ListOrgBarycentricPlans lists 500th-Milestone Barycentric Chebyshev plans newest-first.
func (s *Service) ListOrgBarycentricPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.BarycentricPlanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "barycentric.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BarycentricPlanRecord](ctx, s.Core.DB, domain.TableBarycentricPlans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
