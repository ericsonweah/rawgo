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
	"github.com/ericsonweah/rawgo/primitives/clenshawcurtis"
	"github.com/ericsonweah/rawgo/primitives/redblack"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/sundaysearch"
	"github.com/ericsonweah/rawgo/primitives/twoway"
)

// ============================================================================
// Pillar 1: Sunday Quick-Search m+1 Next-Byte Stream Certifier (/servers + HostAgent)
// ============================================================================

// RunSundaySearchInput configures a Sunday Quick-Search stream certification run.
type RunSundaySearchInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgSundaySearchCertify executes Sunday Quick-Search m+1 certification co-verified on HostAgent.
func (s *Service) RunOrgSundaySearchCertify(ctx context.Context, actor *domain.User, in RunSundaySearchInput) (domain.SundaySearchProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "sundaysearch.certify")
	if err != nil {
		return domain.SundaySearchProofRecord{}, err
	}

	spec := sundaysearch.PresetSundaySpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	var rep *sundaysearch.SundayReport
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
			var hResp agent.CertifyHostSundaySearchResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostSundaySearch", agent.CertifyHostSundaySearchReq{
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
		localRep, sErr := sundaysearch.CertifySundaySearch(spec)
		if sErr != nil {
			return domain.SundaySearchProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, sErr)
		}
		rep = localRep
	}

	stats := make([]domain.SundayRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		stats[i] = domain.SundayRuleRecordItem{
			SigID:               rs.SigID,
			Pattern:             rs.Pattern,
			PatternLenM:         rs.PatternLenM,
			MaxShiftMPlus1:      rs.MaxShiftMPlus1,
			Severity:            rs.Severity,
			MatchesFound:        rs.MatchesFound,
			WindowAlignments:    rs.WindowAlignments,
			ByteComparisons:     rs.ByteComparisons,
			SublinearSkippedPct: rs.SublinearSkippedPct,
			ClampedSkipPct:      rs.ClampedSkipPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.SundaySearchProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("sn")[3:9],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		ScannerName:               rep.ScannerName,
		Preset:                    rep.Preset,
		SignaturesCount:           rep.SignaturesCount,
		StreamBytesN:              rep.StreamBytesN,
		TotalByteComparisons:      rep.TotalByteComparisons,
		NaiveBaselineBytes:        rep.NaiveBaselineBytes,
		SublinearSkippedBytes:     rep.SublinearSkippedBytes,
		SublinearSkipRatioPct:     rep.SublinearSkipRatioPct,
		TotalWindowJumps:          rep.TotalWindowJumps,
		MaxShiftObserved:          rep.MaxShiftObserved,
		TotalMatchesFound:         rep.TotalMatchesFound,
		ShortShiftWarnMatches:     rep.ShortShiftWarnMatches,
		CriticalBreachMatches:     rep.CriticalBreachMatches,
		WeightedRiskScore:         rep.WeightedRiskScore,
		RiskCap:                   rep.RiskCap,
		RiskUtilizationPct:        rep.RiskUtilizationPct,
		ClampedRiskRingPct:        rep.ClampedRiskRingPct,
		MaxShiftMPlus1Verified:    rep.MaxShiftMPlus1Verified,
		SublinearByteSkipVerified: rep.SublinearByteSkipVerified,
		NaiveOracleAgreementOK:    rep.NaiveOracleAgreementOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		RuleStats:                 stats,
		Verdict:                   rep.Verdict,
		GateSundaySafe:            rep.GateSundaySafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		CertifiedBy:               actor.Email,
		CertifiedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.SundaySearchProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSundaySearchProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.SundaySearchProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateSundaySafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "sundaysearch", rec.ProofID, "sundaysearch.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgSundaySearchProofs lists Sunday Quick-Search proofs newest-first.
func (s *Service) ListOrgSundaySearchProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.SundaySearchProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "sundaysearch.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.SundaySearchProofRecord](ctx, s.Core.DB, domain.TableSundaySearchProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2: Guibas-Sedgewick / CLRS Red-Black Strict Black-Height Tree (/networking + HostAgent)
// ============================================================================

// RunRedBlackInput configures a Red-Black routing table certification run.
type RunRedBlackInput struct {
	OrgID     string `json:"org_id"`
	ServerID  string `json:"server_id,omitempty"`
	TableName string `json:"table_name"`
	Preset    string `json:"preset"`
}

// RunOrgRedBlackCertify executes Red-Black tree certification co-verified on HostAgent.
func (s *Service) RunOrgRedBlackCertify(ctx context.Context, actor *domain.User, in RunRedBlackInput) (domain.RedBlackProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "redblack.certify")
	if err != nil {
		return domain.RedBlackProofRecord{}, err
	}

	spec := redblack.PresetRedBlackSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TableName))
	var rep *redblack.RedBlackReport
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
			var hResp agent.CertifyHostRedBlackResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostRedBlack", agent.CertifyHostRedBlackReq{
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
		localRep, rErr := redblack.CertifyRedBlack(spec)
		if rErr != nil {
			return domain.RedBlackProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, rErr)
		}
		rep = localRep
	}

	nodes := make([]domain.RBNodeRecordItem, len(rep.TopNodes))
	for i, nd := range rep.TopNodes {
		nodes[i] = domain.RBNodeRecordItem{
			RouteKey:        nd.RouteKey,
			RouteLabel:      nd.RouteLabel,
			ColorName:       nd.ColorName,
			NodeDepth:       nd.NodeDepth,
			BlackHeight:     nd.BlackHeight,
			SubtreeSize:     nd.SubtreeSize,
			ClampedTightPct: nd.ClampedTightPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.RedBlackProofRecord{
		ProofID:                  rep.ProofID + "_" + genID("rb")[3:9],
		OrgID:                    org.OrgID,
		ServerID:                 serverID,
		TableName:                rep.TableName,
		Preset:                   rep.Preset,
		NodesCount:               rep.NodesCount,
		FinalTreeHeight:          rep.FinalTreeHeight,
		UniformBlackHeight:       rep.UniformBlackHeight,
		MaxHeightCeiling2LogN:    rep.MaxHeightCeiling2LogN,
		LeftRotationsCount:       rep.LeftRotationsCount,
		RightRotationsCount:      rep.RightRotationsCount,
		RecolorFlipsCount:        rep.RecolorFlipsCount,
		TotalFixupOps:            rep.TotalFixupOps,
		MaxFixupOpsCap:           rep.MaxFixupOpsCap,
		AvgLookupComparisons:     rep.AvgLookupComparisons,
		FixupUtilizationPct:      rep.FixupUtilizationPct,
		ClampedFixupRingPct:      rep.ClampedFixupRingPct,
		RootBlackAndNoRedRedOK:   rep.RootBlackAndNoRedRedOK,
		UniformBlackHeightOK:     rep.UniformBlackHeightOK,
		LogarithmicHeightBoundOK: rep.LogarithmicHeightBoundOK,
		SortedInorderExactOK:     rep.SortedInorderExactOK,
		AssuranceScorePct:        rep.AssuranceScorePct,
		HostAgentVerified:        hostVerified,
		Diagnostic:               rep.Diagnostic,
		TopNodes:                 nodes,
		Verdict:                  rep.Verdict,
		GateRedBlackSafe:         rep.GateRedBlackSafe,
		ProofDigestSHA256:        rep.ProofDigestSHA256,
		ProofHeadHex:             headHex,
		ProofTailHex:             tailHex,
		CertifiedBy:              actor.Email,
		CertifiedAt:              time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.RedBlackProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableRedBlackProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.RedBlackProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateRedBlackSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "redblack", rec.ProofID, "redblack.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgRedBlackProofs lists Red-Black tree proofs newest-first.
func (s *Service) ListOrgRedBlackProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.RedBlackProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "redblack.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.RedBlackProofRecord](ctx, s.Core.DB, domain.TableRedBlackProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3: Crochemore-Perrin Critical-Factorization Two-Way Scanner (/observability)
// ============================================================================

// RunTwoWayInput configures a Crochemore-Perrin Two-Way O(1)-space telemetry scan.
type RunTwoWayInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgTwoWayScan executes a Crochemore-Perrin Two-Way telemetry scan.
func (s *Service) RunOrgTwoWayScan(ctx context.Context, actor *domain.User, in RunTwoWayInput) (domain.TwoWayScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "twoway.scan")
	if err != nil {
		return domain.TwoWayScanRecord{}, err
	}

	spec := twoway.PresetTwoWaySpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := twoway.ScanTwoWay(spec)
	if err != nil {
		return domain.TwoWayScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	stats := make([]domain.TwoWayFactorRecordItem, len(rep.FactorStats))
	for i, fs := range rep.FactorStats {
		stats[i] = domain.TwoWayFactorRecordItem{
			FactorID:        fs.FactorID,
			Pattern:         fs.Pattern,
			Severity:        fs.Severity,
			CriticalSplit:   fs.CriticalSplit,
			GlobalPeriod:    fs.GlobalPeriod,
			IsPeriodic:      fs.IsPeriodic,
			MatchesFound:    fs.MatchesFound,
			ByteComparisons: fs.ByteComparisons,
			Bound2NMinusM:   fs.Bound2NMinusM,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.TwoWayScanRecord{
		ScanID:                   rep.ScanID + "_" + genID("tw")[3:9],
		OrgID:                    org.OrgID,
		ScannerName:              rep.ScannerName,
		Preset:                   rep.Preset,
		PayloadBytesN:            rep.PayloadBytesN,
		PatternsScanned:          rep.PatternsScanned,
		PeriodicPatternsCount:    rep.PeriodicPatternsCount,
		TotalByteComparisons:     rep.TotalByteComparisons,
		TotalLinearBound2NMinusM: rep.TotalLinearBound2NMinusM,
		TotalMatchesFound:        rep.TotalMatchesFound,
		WarnFactorsFound:         rep.WarnFactorsFound,
		CriticalFactorsFound:     rep.CriticalFactorsFound,
		WeightedAnomalyScore:     rep.WeightedAnomalyScore,
		AnomalyScoreCap:          rep.AnomalyScoreCap,
		ScoreUtilizationPct:      rep.ScoreUtilizationPct,
		ClampedScoreRingPct:      rep.ClampedScoreRingPct,
		CriticalSplitBoundOK:     rep.CriticalSplitBoundOK,
		TwoNComparisonBoundOK:    rep.TwoNComparisonBoundOK,
		NaiveOracleExactOK:       rep.NaiveOracleExactOK,
		HealthScorePct:           rep.HealthScorePct,
		Diagnostic:               rep.Diagnostic,
		FactorStats:              stats,
		Verdict:                  rep.Verdict,
		GateTwoWaySafe:           rep.GateTwoWaySafe,
		ProofDigestSHA256:        rep.ProofDigestSHA256,
		ProofHeadHex:             headHex,
		ProofTailHex:             tailHex,
		ScannedBy:                actor.Email,
		ScannedAt:                time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.TwoWayScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableTwoWayScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.TwoWayScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateTwoWaySafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "twoway", rec.ScanID, "twoway.scan", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgTwoWayScans lists Crochemore-Perrin Two-Way scans newest-first.
func (s *Service) ListOrgTwoWayScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.TwoWayScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "twoway.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.TwoWayScanRecord](ctx, s.Core.DB, domain.TableTwoWayScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4: Clenshaw-Curtis Spectral Chebyshev-Extrema Quadrature (/billing)
// ============================================================================

// RunClenshawCurtisInput configures a Clenshaw-Curtis spectral SLA integration run.
type RunClenshawCurtisInput struct {
	OrgID          string `json:"org_id"`
	IntegratorName string `json:"integrator_name"`
	Preset         string `json:"preset"`
}

// RunOrgClenshawCurtisSolve executes nested N=8/N=16 Clenshaw-Curtis spectral SLA settlement.
func (s *Service) RunOrgClenshawCurtisSolve(ctx context.Context, actor *domain.User, in RunClenshawCurtisInput) (domain.ClenshawCurtisPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "clenshawcurtis.solve")
	if err != nil {
		return domain.ClenshawCurtisPlanRecord{}, err
	}

	spec := clenshawcurtis.PresetClenshawCurtisSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.IntegratorName))
	rep, err := clenshawcurtis.SolveClenshawCurtis(spec)
	if err != nil {
		return domain.ClenshawCurtisPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	pools := make([]domain.CCPoolRecordItem, len(rep.PoolResults))
	for i, pl := range rep.PoolResults {
		pools[i] = domain.CCPoolRecordItem{
			PoolName:             pl.PoolName,
			IntegratedUsageUnits: pl.IntegratedUsageUnits,
			SettledSpendUSD:      pl.SettledSpendUSD,
			EmbeddedN16N8EstErr:  pl.EmbeddedN16N8EstErr,
			AnalyticAbsError:     pl.AnalyticAbsError,
			PanelsAccepted:       pl.PanelsAccepted,
			NestedCCEvals:        pl.NestedCCEvals,
			UniformTrapezoidEval: pl.UniformTrapezoidEval,
			ClampedSpendSharePct: pl.ClampedSpendSharePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.ClenshawCurtisPlanRecord{
		PlanID:                    rep.PlanID + "_" + genID("cc")[3:9],
		OrgID:                     org.OrgID,
		IntegratorName:            rep.IntegratorName,
		Preset:                    rep.Preset,
		PoolsCount:                rep.PoolsCount,
		HorizonHoursT:             rep.HorizonHoursT,
		SpectralOrderN:            rep.SpectralOrderN,
		TotalNestedCCEvals:        rep.TotalNestedCCEvals,
		UnsharedSeparatePairEvals: rep.UnsharedSeparatePairEvals,
		TotalUniformTrapEvals:     rep.TotalUniformTrapEvals,
		SavedEvalsVsUniform:       rep.SavedEvalsVsUniform,
		TotalPanelsAccepted:       rep.TotalPanelsAccepted,
		TotalSettledSpendUSD:      rep.TotalSettledSpendUSD,
		WindowBudgetCapUSD:        rep.WindowBudgetCapUSD,
		MaxAnalyticAbsError:       rep.MaxAnalyticAbsError,
		SpendUtilizationPct:       rep.SpendUtilizationPct,
		ClampedSpendRingPct:       rep.ClampedSpendRingPct,
		ChebyshevDegreeExactOK:    rep.ChebyshevDegreeExactOK,
		AnalyticExactAgreementOK:  rep.AnalyticExactAgreementOK,
		NestedNodeReuseOK:         rep.NestedNodeReuseOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		Diagnostic:                rep.Diagnostic,
		PoolResults:               pools,
		Verdict:                   rep.Verdict,
		GateClenshawCurtisSafe:    rep.GateClenshawCurtisSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		SolvedBy:                  actor.Email,
		SolvedAt:                  time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.ClenshawCurtisPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableClenshawCurtisPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.ClenshawCurtisPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateClenshawCurtisSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "clenshawcurtis", rec.PlanID, "clenshawcurtis.solve", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgClenshawCurtisPlans lists Clenshaw-Curtis spectral quadrature SLA plans newest-first.
func (s *Service) ListOrgClenshawCurtisPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.ClenshawCurtisPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "clenshawcurtis.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ClenshawCurtisPlanRecord](ctx, s.Core.DB, domain.TableClenshawCurtisPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
