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
	"github.com/ericsonweah/rawgo/primitives/colussi"
	"github.com/ericsonweah/rawgo/primitives/gausslaguerre"
	"github.com/ericsonweah/rawgo/primitives/larssonsadakane"
	"github.com/ericsonweah/rawgo/primitives/linkcuttree"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1 (476th): Colussi Partitioned Nohole/Hole Certifier (/servers + HostAgent)
// ============================================================================

// RunColussiInput configures a Colussi partitioned stream certification run.
type RunColussiInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgColussiCertify executes Colussi two-phase stream certification co-verified on HostAgent.
func (s *Service) RunOrgColussiCertify(ctx context.Context, actor *domain.User, in RunColussiInput) (domain.ColussiProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "colussi.certify")
	if err != nil {
		return domain.ColussiProofRecord{}, err
	}

	spec := colussi.PresetColussiSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	var rep *colussi.ColussiReport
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
			var hResp agent.CertifyHostColussiResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostColussi", agent.CertifyHostColussiReq{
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
		localRep, cErr := colussi.CertifyColussi(spec)
		if cErr != nil {
			return domain.ColussiProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	stats := make([]domain.ColussiRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		stats[i] = domain.ColussiRuleRecordItem{
			SigID:              rs.SigID,
			Pattern:            rs.Pattern,
			PatternLenM:        rs.PatternLenM,
			NoholesCountND:     rs.NoholesCountND,
			HolesCount:         rs.HolesCount,
			Severity:           rs.Severity,
			MatchesFound:       rs.MatchesFound,
			CharComparisons:    rs.CharComparisons,
			FloorThreeHalvesN:  rs.FloorThreeHalvesN,
			CompsPerByteRatio:  rs.CompsPerByteRatio,
			ClampedHeadroomPct: rs.ClampedHeadroomPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.ColussiProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("co")[3:9],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		ScannerName:               rep.ScannerName,
		Preset:                    rep.Preset,
		SignaturesCount:           rep.SignaturesCount,
		StreamBytesN:              rep.StreamBytesN,
		TotalNoholesND:            rep.TotalNoholesND,
		TotalHolesCount:           rep.TotalHolesCount,
		TotalCharComparisons:      rep.TotalCharComparisons,
		TotalFloorThreeHalvesCap:  rep.TotalFloorThreeHalvesCap,
		SavedVsStandardKMPCeiling: rep.SavedVsStandardKMPCeiling,
		TotalMatchesFound:         rep.TotalMatchesFound,
		HoleWarnMatches:           rep.HoleWarnMatches,
		CriticalBreachMatches:     rep.CriticalBreachMatches,
		WeightedRiskScore:         rep.WeightedRiskScore,
		RiskCap:                   rep.RiskCap,
		RiskUtilizationPct:        rep.RiskUtilizationPct,
		ClampedRiskRingPct:        rep.ClampedRiskRingPct,
		PartitionBijectionOK:      rep.PartitionBijectionOK,
		ThreeHalvesFloorBoundOK:   rep.ThreeHalvesFloorBoundOK,
		NaiveOracleAgreementOK:    rep.NaiveOracleAgreementOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		RuleStats:                 stats,
		Verdict:                   rep.Verdict,
		GateColussiSafe:           rep.GateColussiSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		CertifiedBy:               actor.Email,
		CertifiedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.ColussiProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableColussiProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.ColussiProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateColussiSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "colussi", rec.ProofID, "colussi.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgColussiProofs lists Colussi partitioned proofs newest-first.
func (s *Service) ListOrgColussiProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.ColussiProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "colussi.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ColussiProofRecord](ctx, s.Core.DB, domain.TableColussiProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (477th): Sleator-Tarjan Dynamic Link-Cut Forest (/networking + HostAgent)
// ============================================================================

// RunLinkCutTreeInput configures a Sleator-Tarjan Dynamic Link-Cut certification run.
type RunLinkCutTreeInput struct {
	OrgID      string `json:"org_id"`
	ServerID   string `json:"server_id,omitempty"`
	ForestName string `json:"forest_name"`
	Preset     string `json:"preset"`
}

// RunOrgLinkCutTreeCertify executes Sleator-Tarjan Link-Cut certification co-verified on HostAgent.
func (s *Service) RunOrgLinkCutTreeCertify(ctx context.Context, actor *domain.User, in RunLinkCutTreeInput) (domain.LinkCutProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "linkcuttree.certify")
	if err != nil {
		return domain.LinkCutProofRecord{}, err
	}

	spec := linkcuttree.PresetLinkCutSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ForestName))
	var rep *linkcuttree.LinkCutReport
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
			var hResp agent.CertifyHostLinkCutTreeResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostLinkCutTree", agent.CertifyHostLinkCutTreeReq{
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
		localRep, lErr := linkcuttree.CertifyLinkCutTree(spec)
		if lErr != nil {
			return domain.LinkCutProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, lErr)
		}
		rep = localRep
	}

	audits := make([]domain.LinkCutPathRecordItem, len(rep.PathAudits))
	for i, pa := range rep.PathAudits {
		audits[i] = domain.LinkCutPathRecordItem{
			QueryLabel:        pa.QueryLabel,
			Connected:         pa.Connected,
			PathSumLatencyMS:  pa.PathSumLatencyMS,
			PathBottleneckMS:  pa.PathBottleneckMS,
			SplayRotsIncurred: pa.SplayRotsIncurred,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.LinkCutProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("lc")[3:9],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		ForestName:                rep.ForestName,
		Preset:                    rep.Preset,
		VerticesCount:             rep.VerticesCount,
		DynamicLinksApplied:       rep.DynamicLinksApplied,
		DynamicCutsApplied:        rep.DynamicCutsApplied,
		PathQueriesVerified:       rep.PathQueriesVerified,
		TotalAccessCalls:          rep.TotalAccessCalls,
		TotalSplayRotations:       rep.TotalSplayRotations,
		MaxSplayRotsCap:           rep.MaxSplayRotsCap,
		ActiveForestTreesCount:    rep.ActiveForestTreesCount,
		SplayUtilizationPct:       rep.SplayUtilizationPct,
		ClampedSplayRingPct:       rep.ClampedSplayRingPct,
		AcyclicForestInvariantOK:  rep.AcyclicForestInvariantOK,
		SplayPathAggExactOK:       rep.SplayPathAggExactOK,
		ConnectedComponentsSyncOK: rep.ConnectedComponentsSyncOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		PathAudits:                audits,
		Verdict:                   rep.Verdict,
		GateLinkCutSafe:           rep.GateLinkCutSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		CertifiedBy:               actor.Email,
		CertifiedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.LinkCutProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableLinkCutProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.LinkCutProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateLinkCutSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "linkcuttree", rec.ProofID, "linkcuttree.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgLinkCutTreeProofs lists Sleator-Tarjan Dynamic Link-Cut proofs newest-first.
func (s *Service) ListOrgLinkCutTreeProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.LinkCutProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "linkcuttree.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.LinkCutProofRecord](ctx, s.Core.DB, domain.TableLinkCutProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (478th): Larsson-Sadakane Suffix-Doubling Scanner (/observability)
// ============================================================================

// RunLarssonSadakaneInput configures a Larsson-Sadakane suffix-doubling telemetry scan.
type RunLarssonSadakaneInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgLarssonSadakaneScan executes a Larsson-Sadakane suffix-doubling telemetry scan.
func (s *Service) RunOrgLarssonSadakaneScan(ctx context.Context, actor *domain.User, in RunLarssonSadakaneInput) (domain.LarssonSadakaneScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "larssonsadakane.scan")
	if err != nil {
		return domain.LarssonSadakaneScanRecord{}, err
	}

	spec := larssonsadakane.PresetLarssonSadakaneSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := larssonsadakane.ScanLarssonSadakane(spec)
	if err != nil {
		return domain.LarssonSadakaneScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	fStats := make([]domain.LarssonSadakaneFactorRecordItem, len(rep.FactorStats))
	for i, fs := range rep.FactorStats {
		fStats[i] = domain.LarssonSadakaneFactorRecordItem{
			FactorID:    fs.FactorID,
			Pattern:     fs.Pattern,
			Severity:    fs.Severity,
			Occurrences: fs.Occurrences,
			SALoIndex:   fs.SALoIndex,
			SAHiIndex:   fs.SAHiIndex,
			FirstOffset: fs.FirstOffset,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.LarssonSadakaneScanRecord{
		ScanID:                  rep.ScanID + "_" + genID("ls")[3:9],
		OrgID:                   org.OrgID,
		ScannerName:             rep.ScannerName,
		Preset:                  rep.Preset,
		PayloadBytesN:           rep.PayloadBytesN,
		DoublingPhasesCount:     rep.DoublingPhasesCount,
		TernarySplitCalls:       rep.TernarySplitCalls,
		SingletonRunSkips:       rep.SingletonRunSkips,
		TotalFactorHits:         rep.TotalFactorHits,
		WarnFactorHits:          rep.WarnFactorHits,
		CriticalFactorHits:      rep.CriticalFactorHits,
		WeightedAnomalyScore:    rep.WeightedAnomalyScore,
		AnomalyScoreCap:         rep.AnomalyScoreCap,
		ScoreUtilizationPct:     rep.ScoreUtilizationPct,
		ClampedScoreRingPct:     rep.ClampedScoreRingPct,
		SingletonRunSkipValidOK: rep.SingletonRunSkipValidOK,
		InverseRankBijectionOK:  rep.InverseRankBijectionOK,
		DirectSortOracleExactOK: rep.DirectSortOracleExactOK,
		HealthScorePct:          rep.HealthScorePct,
		Diagnostic:              rep.Diagnostic,
		FactorStats:             fStats,
		Verdict:                 rep.Verdict,
		GateLarssonSadakaneSafe: rep.GateLarssonSadakaneSafe,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		ScannedBy:               actor.Email,
		ScannedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.LarssonSadakaneScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableLarssonSadakaneScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.LarssonSadakaneScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateLarssonSadakaneSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "larssonsadakane", rec.ScanID, "larssonsadakane.scan", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgLarssonSadakaneScans lists Larsson-Sadakane suffix-doubling scans newest-first.
func (s *Service) ListOrgLarssonSadakaneScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.LarssonSadakaneScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "larssonsadakane.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.LarssonSadakaneScanRecord](ctx, s.Core.DB, domain.TableLarssonSadakaneScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (479th): Golub-Welsch Gauss-Laguerre Exponential-Tail Quadrature (/billing)
// ============================================================================

// RunGaussLaguerreInput configures a Gauss-Laguerre exponential-tail SLA settlement run.
type RunGaussLaguerreInput struct {
	OrgID          string `json:"org_id"`
	IntegratorName string `json:"integrator_name"`
	Preset         string `json:"preset"`
}

// RunOrgGaussLaguerreSolve executes Golub-Welsch Gauss-Laguerre exponential-tail SLA settlement.
func (s *Service) RunOrgGaussLaguerreSolve(ctx context.Context, actor *domain.User, in RunGaussLaguerreInput) (domain.GaussLaguerrePlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "gausslaguerre.solve")
	if err != nil {
		return domain.GaussLaguerrePlanRecord{}, err
	}

	spec := gausslaguerre.PresetGaussLaguerreSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.IntegratorName))
	rep, err := gausslaguerre.SolveGaussLaguerre(spec)
	if err != nil {
		return domain.GaussLaguerrePlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	pools := make([]domain.GaussLaguerrePoolRecordItem, len(rep.PoolResults))
	for i, pl := range rep.PoolResults {
		pools[i] = domain.GaussLaguerrePoolRecordItem{
			PoolName:                  pl.PoolName,
			DecayLambda:               pl.DecayLambda,
			OrderN:                    pl.OrderN,
			IntegratedTailUnits:       pl.IntegratedTailUnits,
			SettledSpendUSD:           pl.SettledSpendUSD,
			LaguerreAnalyticAbsErr:    pl.LaguerreAnalyticAbsErr,
			TruncatedTrapSameNodesErr: pl.TruncatedTrapSameNodesErr,
			ClampedSpendSharePct:      pl.ClampedSpendSharePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.GaussLaguerrePlanRecord{
		PlanID:                    rep.PlanID + "_" + genID("gl")[3:9],
		OrgID:                     org.OrgID,
		IntegratorName:            rep.IntegratorName,
		Preset:                    rep.Preset,
		PoolsCount:                rep.PoolsCount,
		TotalLaguerreNodesEvals:   rep.TotalLaguerreNodesEvals,
		FineCutoffTrapNeededEvals: rep.FineCutoffTrapNeededEvals,
		SavedEvalsVsCutoffTrap:    rep.SavedEvalsVsCutoffTrap,
		TotalSettledSpendUSD:      rep.TotalSettledSpendUSD,
		WindowBudgetCapUSD:        rep.WindowBudgetCapUSD,
		MaxLaguerreAnalyticAbsErr: rep.MaxLaguerreAnalyticAbsErr,
		MaxTruncatedTrapErr:       rep.MaxTruncatedTrapErr,
		SpendUtilizationPct:       rep.SpendUtilizationPct,
		ClampedSpendRingPct:       rep.ClampedSpendRingPct,
		MomentExact2NMinus1OK:     rep.MomentExact2NMinus1OK,
		PositiveNodesWeightsSumOK: rep.PositiveNodesWeightsSumOK,
		BeatsTruncatedTrapezoidOK: rep.BeatsTruncatedTrapezoidOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		Diagnostic:                rep.Diagnostic,
		PoolResults:               pools,
		Verdict:                   rep.Verdict,
		GateGaussLaguerreSafe:     rep.GateGaussLaguerreSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		SolvedBy:                  actor.Email,
		SolvedAt:                  time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.GaussLaguerrePlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableGaussLaguerrePlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.GaussLaguerrePlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateGaussLaguerreSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "gausslaguerre", rec.PlanID, "gausslaguerre.solve", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgGaussLaguerrePlans lists Gauss-Laguerre exponential-tail SLA plans newest-first.
func (s *Service) ListOrgGaussLaguerrePlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.GaussLaguerrePlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "gausslaguerre.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.GaussLaguerrePlanRecord](ctx, s.Core.DB, domain.TableGaussLaguerrePlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
