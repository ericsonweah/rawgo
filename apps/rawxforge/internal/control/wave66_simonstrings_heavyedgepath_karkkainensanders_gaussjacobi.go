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
	"github.com/ericsonweah/rawgo/primitives/gaussjacobi"
	"github.com/ericsonweah/rawgo/primitives/heavyedgepath"
	"github.com/ericsonweah/rawgo/primitives/karkkainensanders"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/simonstrings"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1 (484th): Imre Simon Sparse Automaton Certifier (/servers + HostAgent)
// ============================================================================

// RunSimonStringsInput configures a Simon sparse-automaton certification run.
type RunSimonStringsInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgSimonStringsCertify executes Simon sparse-automaton certification co-verified on HostAgent.
func (s *Service) RunOrgSimonStringsCertify(ctx context.Context, actor *domain.User, in RunSimonStringsInput) (domain.SimonProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "simonstrings.certify")
	if err != nil {
		return domain.SimonProofRecord{}, err
	}

	spec := simonstrings.PresetSimonSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	var rep *simonstrings.SimonReport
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
			var hResp agent.CertifyHostSimonStringsResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostSimonStrings", agent.CertifyHostSimonStringsReq{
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
		localRep, cErr := simonstrings.CertifySimonStrings(spec)
		if cErr != nil {
			return domain.SimonProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	stats := make([]domain.SimonRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		stats[i] = domain.SimonRuleRecordItem{
			SigID:                 rs.SigID,
			Pattern:               rs.Pattern,
			PatternLenM:           rs.PatternLenM,
			SpineEdgesM:           rs.SpineEdgesM,
			ElevatedBackEdges:     rs.ElevatedBackEdges,
			FullByteDFATrans256:   rs.FullByteDFATrans256,
			Severity:              rs.Severity,
			MatchesFound:          rs.MatchesFound,
			TransitionInspections: rs.TransitionInspections,
			DelayBoundCap2NMinus1: rs.DelayBoundCap2NMinus1,
			SavedDFATransitions:   rs.SavedDFATransitions,
			InspectionsPerByte:    rs.InspectionsPerByte,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.SimonProofRecord{
		ProofID:                  rep.ProofID + "_" + genID("si")[3:9],
		OrgID:                    org.OrgID,
		ServerID:                 serverID,
		ScannerName:              rep.ScannerName,
		Preset:                   rep.Preset,
		SignaturesCount:          rep.SignaturesCount,
		StreamBytesN:             rep.StreamBytesN,
		TotalSpineEdges:          rep.TotalSpineEdges,
		TotalElevatedBackEdges:   rep.TotalElevatedBackEdges,
		TotalFullByteDFATrans:    rep.TotalFullByteDFATrans,
		SavedSparseTransitions:   rep.SavedSparseTransitions,
		TotalInspections:         rep.TotalInspections,
		TotalDelayBoundCap:       rep.TotalDelayBoundCap,
		TotalMatchesFound:        rep.TotalMatchesFound,
		BackEdgeWarnMatches:      rep.BackEdgeWarnMatches,
		CriticalBreachMatches:    rep.CriticalBreachMatches,
		WeightedRiskScore:        rep.WeightedRiskScore,
		RiskCap:                  rep.RiskCap,
		RiskUtilizationPct:       rep.RiskUtilizationPct,
		ClampedRiskRingPct:       rep.ClampedRiskRingPct,
		SparseBackEdgeBoundMOK:   rep.SparseBackEdgeBoundMOK,
		HancartDelayTwoNMinus1OK: rep.HancartDelayTwoNMinus1OK,
		NaiveOracleAgreementOK:   rep.NaiveOracleAgreementOK,
		AssuranceScorePct:        rep.AssuranceScorePct,
		HostAgentVerified:        hostVerified,
		Diagnostic:               rep.Diagnostic,
		RuleStats:                stats,
		Verdict:                  rep.Verdict,
		GateSimonSafe:            rep.GateSimonSafe,
		ProofDigestSHA256:        rep.ProofDigestSHA256,
		ProofHeadHex:             headHex,
		ProofTailHex:             tailHex,
		CertifiedBy:              actor.Email,
		CertifiedAt:              time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.SimonProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSimonProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.SimonProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateSimonSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "simonstrings", rec.ProofID, "simonstrings.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgSimonStringsProofs lists Simon sparse-automaton proofs newest-first.
func (s *Service) ListOrgSimonStringsProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.SimonProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "simonstrings.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.SimonProofRecord](ctx, s.Core.DB, domain.TableSimonProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (485th): Heavy-Light Path Decomposition (/networking + HostAgent)
// ============================================================================

// RunHeavyEdgePathInput configures a Heavy-Light Path Decomposition certification run.
type RunHeavyEdgePathInput struct {
	OrgID        string `json:"org_id"`
	ServerID     string `json:"server_id,omitempty"`
	TopologyName string `json:"topology_name"`
	Preset       string `json:"preset"`
}

// RunOrgHeavyEdgePathCertify executes Heavy-Light Path Decomposition co-verified on HostAgent.
func (s *Service) RunOrgHeavyEdgePathCertify(ctx context.Context, actor *domain.User, in RunHeavyEdgePathInput) (domain.HeavyEdgeProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "heavyedgepath.certify")
	if err != nil {
		return domain.HeavyEdgeProofRecord{}, err
	}

	spec := heavyedgepath.PresetHeavyEdgeSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TopologyName))
	var rep *heavyedgepath.HeavyEdgeReport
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
			var hResp agent.CertifyHostHeavyEdgePathResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostHeavyEdgePath", agent.CertifyHostHeavyEdgePathReq{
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
		localRep, hErr := heavyedgepath.CertifyHeavyEdgePath(spec)
		if hErr != nil {
			return domain.HeavyEdgeProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, hErr)
		}
		rep = localRep
	}

	audits := make([]domain.HeavyEdgeQueryRecordItem, len(rep.QueryAudits))
	for i, qa := range rep.QueryAudits {
		audits[i] = domain.HeavyEdgeQueryRecordItem{
			QueryLabel:         qa.QueryLabel,
			QueryKind:          qa.QueryKind,
			ChainSegmentsCount: qa.ChainSegmentsCount,
			AggregatedSumMS:    qa.AggregatedSumMS,
			BottleneckMaxMS:    qa.BottleneckMaxMS,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.HeavyEdgeProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("hl")[3:9],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		TopologyName:              rep.TopologyName,
		Preset:                    rep.Preset,
		VerticesCount:             rep.VerticesCount,
		HeavyChainsCount:          rep.HeavyChainsCount,
		MaxLightEdgesRootToLeaf:   rep.MaxLightEdgesRootToLeaf,
		FloorLog2VCap:             rep.FloorLog2VCap,
		UpdatesApplied:            rep.UpdatesApplied,
		QueriesVerified:           rep.QueriesVerified,
		TotalChainSegmentsVisited: rep.TotalChainSegmentsVisited,
		TotalSegTreeNodeVisits:    rep.TotalSegTreeNodeVisits,
		MaxSegmentVisitsCap:       rep.MaxSegmentVisitsCap,
		SegmentUtilizationPct:     rep.SegmentUtilizationPct,
		ClampedSegmentRingPct:     rep.ClampedSegmentRingPct,
		LightEdgeLogBoundOK:       rep.LightEdgeLogBoundOK,
		ContiguousDFSIntervalOK:   rep.ContiguousDFSIntervalOK,
		BFSPathSubtreeOracleOK:    rep.BFSPathSubtreeOracleOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		QueryAudits:               audits,
		Verdict:                   rep.Verdict,
		GateHeavyEdgeSafe:         rep.GateHeavyEdgeSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		CertifiedBy:               actor.Email,
		CertifiedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.HeavyEdgeProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableHeavyEdgeProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.HeavyEdgeProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateHeavyEdgeSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "heavyedgepath", rec.ProofID, "heavyedgepath.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgHeavyEdgePathProofs lists Heavy-Light Path Decomposition proofs newest-first.
func (s *Service) ListOrgHeavyEdgePathProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.HeavyEdgeProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "heavyedgepath.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.HeavyEdgeProofRecord](ctx, s.Core.DB, domain.TableHeavyEdgeProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (486th): Burkhardt-Karkkainen DC7 Suffix Scanner (/observability)
// ============================================================================

// RunKarkkainenSandersInput configures a Difference-Cover DC7 telemetry scan.
type RunKarkkainenSandersInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgKarkkainenSandersScan executes a Difference-Cover DC7 suffix telemetry scan.
func (s *Service) RunOrgKarkkainenSandersScan(ctx context.Context, actor *domain.User, in RunKarkkainenSandersInput) (domain.KarkkainenSandersScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "karkkainensanders.scan")
	if err != nil {
		return domain.KarkkainenSandersScanRecord{}, err
	}

	spec := karkkainensanders.PresetKarkkainenSandersSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := karkkainensanders.ScanKarkkainenSanders(spec)
	if err != nil {
		return domain.KarkkainenSandersScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	fStats := make([]domain.KarkkainenSandersFactorRecordItem, len(rep.FactorStats))
	for i, fs := range rep.FactorStats {
		fStats[i] = domain.KarkkainenSandersFactorRecordItem{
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

	rec := domain.KarkkainenSandersScanRecord{
		ScanID:                     rep.ScanID + "_" + genID("ks")[3:9],
		OrgID:                      org.OrgID,
		ScannerName:                rep.ScannerName,
		Preset:                     rep.Preset,
		PayloadBytesN:              rep.PayloadBytesN,
		DC7SampleCount:             rep.DC7SampleCount,
		NonSampleCount:             rep.NonSampleCount,
		RecursionDepth:             rep.RecursionDepth,
		MaxDeltaShiftObserved:      rep.MaxDeltaShiftObserved,
		TotalFactorHits:            rep.TotalFactorHits,
		WarnFactorHits:             rep.WarnFactorHits,
		CriticalFactorHits:         rep.CriticalFactorHits,
		WeightedAnomalyScore:       rep.WeightedAnomalyScore,
		AnomalyScoreCap:            rep.AnomalyScoreCap,
		ScoreUtilizationPct:        rep.ScoreUtilizationPct,
		ClampedScoreRingPct:        rep.ClampedScoreRingPct,
		DifferenceCoverMod7ValidOK: rep.DifferenceCoverMod7ValidOK,
		ConstantDeltaCompareOK:     rep.ConstantDeltaCompareOK,
		DirectSuffixOracleExactOK:  rep.DirectSuffixOracleExactOK,
		HealthScorePct:             rep.HealthScorePct,
		Diagnostic:                 rep.Diagnostic,
		FactorStats:                fStats,
		Verdict:                    rep.Verdict,
		GateKarkkainenSandersSafe:  rep.GateKarkkainenSandersSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		ScannedBy:                  actor.Email,
		ScannedAt:                  time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.KarkkainenSandersScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableKarkkainenSandersScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.KarkkainenSandersScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateKarkkainenSandersSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "karkkainensanders", rec.ScanID, "karkkainensanders.scan", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgKarkkainenSandersScans lists Difference-Cover DC7 scans newest-first.
func (s *Service) ListOrgKarkkainenSandersScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.KarkkainenSandersScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "karkkainensanders.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.KarkkainenSandersScanRecord](ctx, s.Core.DB, domain.TableKarkkainenSandersScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (487th): Golub-Welsch Gauss-Jacobi Beta-Singularity Quadrature (/billing)
// ============================================================================

// RunGaussJacobiInput configures a Gauss-Jacobi Beta-singularity SLA settlement run.
type RunGaussJacobiInput struct {
	OrgID          string `json:"org_id"`
	IntegratorName string `json:"integrator_name"`
	Preset         string `json:"preset"`
}

// RunOrgGaussJacobiSolve executes Golub-Welsch Gauss-Jacobi SLA settlement.
func (s *Service) RunOrgGaussJacobiSolve(ctx context.Context, actor *domain.User, in RunGaussJacobiInput) (domain.GaussJacobiPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "gaussjacobi.solve")
	if err != nil {
		return domain.GaussJacobiPlanRecord{}, err
	}

	spec := gaussjacobi.PresetGaussJacobiSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.IntegratorName))
	rep, err := gaussjacobi.SolveGaussJacobi(spec)
	if err != nil {
		return domain.GaussJacobiPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	pools := make([]domain.GaussJacobiPoolRecordItem, len(rep.PoolResults))
	for i, pl := range rep.PoolResults {
		pools[i] = domain.GaussJacobiPoolRecordItem{
			PoolName:                pl.PoolName,
			Alpha:                   pl.Alpha,
			Beta:                    pl.Beta,
			OrderN:                  pl.OrderN,
			ExpectedHourlyUSD:       pl.ExpectedHourlyUSD,
			SettledSpendUSD:         pl.SettledSpendUSD,
			JacobiAnalyticAbsErr:    pl.JacobiAnalyticAbsErr,
			MidpointSameNodesAbsErr: pl.MidpointSameNodesAbsErr,
			ClampedSpendSharePct:    pl.ClampedSpendSharePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.GaussJacobiPlanRecord{
		PlanID:                     rep.PlanID + "_" + genID("gj")[3:9],
		OrgID:                      org.OrgID,
		IntegratorName:             rep.IntegratorName,
		Preset:                     rep.Preset,
		PoolsCount:                 rep.PoolsCount,
		TotalJacobiNodesEvals:      rep.TotalJacobiNodesEvals,
		FineMidpointNeededEvals:    rep.FineMidpointNeededEvals,
		SavedEvalsVsMidpoint:       rep.SavedEvalsVsMidpoint,
		TotalSettledSpendUSD:       rep.TotalSettledSpendUSD,
		WindowBudgetCapUSD:         rep.WindowBudgetCapUSD,
		MaxJacobiAnalyticAbsErr:    rep.MaxJacobiAnalyticAbsErr,
		MaxMidpointSameNodesErr:    rep.MaxMidpointSameNodesErr,
		SpendUtilizationPct:        rep.SpendUtilizationPct,
		ClampedSpendRingPct:        rep.ClampedSpendRingPct,
		MomentExact2NMinus1OK:      rep.MomentExact2NMinus1OK,
		InteriorNodesBetaMu0SumOK:  rep.InteriorNodesBetaMu0SumOK,
		BeatsUniformMidpointRuleOK: rep.BeatsUniformMidpointRuleOK,
		AssuranceScorePct:          rep.AssuranceScorePct,
		Diagnostic:                 rep.Diagnostic,
		PoolResults:                pools,
		Verdict:                    rep.Verdict,
		GateGaussJacobiSafe:        rep.GateGaussJacobiSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		SolvedBy:                   actor.Email,
		SolvedAt:                   time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.GaussJacobiPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableGaussJacobiPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.GaussJacobiPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateGaussJacobiSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "gaussjacobi", rec.PlanID, "gaussjacobi.solve", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgGaussJacobiPlans lists Gauss-Jacobi Beta-singularity SLA plans newest-first.
func (s *Service) ListOrgGaussJacobiPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.GaussJacobiPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "gaussjacobi.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.GaussJacobiPlanRecord](ctx, s.Core.DB, domain.TableGaussJacobiPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
