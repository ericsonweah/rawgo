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
	"github.com/ericsonweah/rawgo/primitives/avltree"
	"github.com/ericsonweah/rawgo/primitives/gausskronrod"
	"github.com/ericsonweah/rawgo/primitives/horspool"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/suffixautomaton"
)

// ============================================================================
// Pillar 1: Boyer-Moore-Horspool Sublinear Stream Certifier (/servers + HostAgent)
// ============================================================================

// RunHorspoolInput configures a Boyer-Moore-Horspool stream certification run.
type RunHorspoolInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgHorspoolCertify executes Horspool sublinear certification co-verified on HostAgent.
func (s *Service) RunOrgHorspoolCertify(ctx context.Context, actor *domain.User, in RunHorspoolInput) (domain.HorspoolProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "horspool.certify")
	if err != nil {
		return domain.HorspoolProofRecord{}, err
	}

	spec := horspool.PresetHorspoolSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	var rep *horspool.HorspoolReport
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
			var hResp agent.CertifyHostHorspoolResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostHorspool", agent.CertifyHostHorspoolReq{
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
		localRep, hErr := horspool.CertifyHorspool(spec)
		if hErr != nil {
			return domain.HorspoolProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, hErr)
		}
		rep = localRep
	}

	stats := make([]domain.HorspoolRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		stats[i] = domain.HorspoolRuleRecordItem{
			SigID:               rs.SigID,
			Pattern:             rs.Pattern,
			Severity:            rs.Severity,
			MatchesFound:        rs.MatchesFound,
			WindowAlignments:    rs.WindowAlignments,
			ByteComparisons:     rs.ByteComparisons,
			SublinearSkippedPct: rs.SublinearSkippedPct,
			ClampedSkipPct:      rs.ClampedSkipPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.HorspoolProofRecord{
		ProofID:                      rep.ProofID + "_" + genID("hp")[3:9],
		OrgID:                        org.OrgID,
		ServerID:                     serverID,
		ScannerName:                  rep.ScannerName,
		Preset:                       rep.Preset,
		SignaturesCount:              rep.SignaturesCount,
		StreamBytesN:                 rep.StreamBytesN,
		TotalByteComparisons:         rep.TotalByteComparisons,
		NaiveBaselineBytes:           rep.NaiveBaselineBytes,
		SublinearSkippedBytes:        rep.SublinearSkippedBytes,
		SublinearSkipRatioPct:        rep.SublinearSkipRatioPct,
		TotalWindowJumps:             rep.TotalWindowJumps,
		TotalMatchesFound:            rep.TotalMatchesFound,
		ShortShiftWarnMatches:        rep.ShortShiftWarnMatches,
		CriticalBreachMatches:        rep.CriticalBreachMatches,
		WeightedRiskScore:            rep.WeightedRiskScore,
		RiskCap:                      rep.RiskCap,
		RiskUtilizationPct:           rep.RiskUtilizationPct,
		ClampedRiskRingPct:           rep.ClampedRiskRingPct,
		ShiftTableStrictlyPositiveOK: rep.ShiftTableStrictlyPositiveOK,
		SublinearByteSkipVerified:    rep.SublinearByteSkipVerified,
		NaiveOracleAgreementOK:       rep.NaiveOracleAgreementOK,
		AssuranceScorePct:            rep.AssuranceScorePct,
		HostAgentVerified:            hostVerified,
		Diagnostic:                   rep.Diagnostic,
		RuleStats:                    stats,
		Verdict:                      rep.Verdict,
		GateHorspoolSafe:             rep.GateHorspoolSafe,
		ProofDigestSHA256:            rep.ProofDigestSHA256,
		ProofHeadHex:                 headHex,
		ProofTailHex:                 tailHex,
		CertifiedBy:                  actor.Email,
		CertifiedAt:                  time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.HorspoolProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableHorspoolProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.HorspoolProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateHorspoolSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "horspool", rec.ProofID, "horspool.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgHorspoolProofs lists Boyer-Moore-Horspool proofs newest-first.
func (s *Service) ListOrgHorspoolProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.HorspoolProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "horspool.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.HorspoolProofRecord](ctx, s.Core.DB, domain.TableHorspoolProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2: Adelson-Velsky & Landis Strict AVL Tree (/networking + HostAgent)
// ============================================================================

// RunAVLTreeInput configures an Adelson-Velsky & Landis tree certification run.
type RunAVLTreeInput struct {
	OrgID     string `json:"org_id"`
	ServerID  string `json:"server_id,omitempty"`
	TableName string `json:"table_name"`
	Preset    string `json:"preset"`
}

// RunOrgAVLTreeCertify executes AVL tree certification co-verified on HostAgent.
func (s *Service) RunOrgAVLTreeCertify(ctx context.Context, actor *domain.User, in RunAVLTreeInput) (domain.AVLTreeProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "avltree.certify")
	if err != nil {
		return domain.AVLTreeProofRecord{}, err
	}

	spec := avltree.PresetAVLTreeSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TableName))
	var rep *avltree.AVLTreeReport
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
			var hResp agent.CertifyHostAVLTreeResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostAVLTree", agent.CertifyHostAVLTreeReq{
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
		localRep, aErr := avltree.CertifyAVLTree(spec)
		if aErr != nil {
			return domain.AVLTreeProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, aErr)
		}
		rep = localRep
	}

	nodes := make([]domain.AVLNodeRecordItem, len(rep.TopNodes))
	for i, nd := range rep.TopNodes {
		nodes[i] = domain.AVLNodeRecordItem{
			RouteKey:        nd.RouteKey,
			RouteLabel:      nd.RouteLabel,
			NodeDepth:       nd.NodeDepth,
			SubtreeHeight:   nd.SubtreeHeight,
			BalanceFactor:   nd.BalanceFactor,
			SubtreeSize:     nd.SubtreeSize,
			ClampedTightPct: nd.ClampedTightPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.AVLTreeProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("av")[3:9],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		TableName:                 rep.TableName,
		Preset:                    rep.Preset,
		NodesCount:                rep.NodesCount,
		FinalTreeHeight:           rep.FinalTreeHeight,
		FibonacciHeightCeiling:    rep.FibonacciHeightCeiling,
		LLRotationsCount:          rep.LLRotationsCount,
		RRRotationsCount:          rep.RRRotationsCount,
		LRRotationsCount:          rep.LRRotationsCount,
		RLRotationsCount:          rep.RLRotationsCount,
		TotalRotationOps:          rep.TotalRotationOps,
		MaxRebalanceOpsCap:        rep.MaxRebalanceOpsCap,
		AvgLookupComparisons:      rep.AvgLookupComparisons,
		RotationUtilizationPct:    rep.RotationUtilizationPct,
		ClampedRotationRingPct:    rep.ClampedRotationRingPct,
		StrictAVLBalanceVerified:  rep.StrictAVLBalanceVerified,
		WorstCaseFibonacciBoundOK: rep.WorstCaseFibonacciBoundOK,
		SortedInorderExactOK:      rep.SortedInorderExactOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		TopNodes:                  nodes,
		Verdict:                   rep.Verdict,
		GateAVLSafe:               rep.GateAVLSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		CertifiedBy:               actor.Email,
		CertifiedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.AVLTreeProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableAVLTreeProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.AVLTreeProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateAVLSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "avltree", rec.ProofID, "avltree.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgAVLTreeProofs lists Adelson-Velsky & Landis tree proofs newest-first.
func (s *Service) ListOrgAVLTreeProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.AVLTreeProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "avltree.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.AVLTreeProofRecord](ctx, s.Core.DB, domain.TableAVLTreeProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3: Blumer-Crochemore Online Suffix Automaton (DAWG) (/observability)
// ============================================================================

// RunSuffixAutomatonInput configures a Suffix Automaton factor scan.
type RunSuffixAutomatonInput struct {
	OrgID     string `json:"org_id"`
	IndexName string `json:"index_name"`
	Preset    string `json:"preset"`
}

// RunOrgSuffixAutomatonScan executes a Blumer-Crochemore Suffix Automaton telemetry scan.
func (s *Service) RunOrgSuffixAutomatonScan(ctx context.Context, actor *domain.User, in RunSuffixAutomatonInput) (domain.SuffixAutomatonScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "suffixautomaton.scan")
	if err != nil {
		return domain.SuffixAutomatonScanRecord{}, err
	}

	spec := suffixautomaton.PresetSuffixAutomatonSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.IndexName))
	rep, err := suffixautomaton.ScanSuffixAutomaton(spec)
	if err != nil {
		return domain.SuffixAutomatonScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	stats := make([]domain.SAMFactorRecordItem, len(rep.FactorStats))
	for i, fs := range rep.FactorStats {
		stats[i] = domain.SAMFactorRecordItem{
			FactorID:          fs.FactorID,
			Pattern:           fs.Pattern,
			Severity:          fs.Severity,
			EndposOccurrences: fs.EndposOccurrences,
			MatchedStateID:    fs.MatchedStateID,
			StateMaxLen:       fs.StateMaxLen,
			TransitionSteps:   fs.TransitionSteps,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.SuffixAutomatonScanRecord{
		ScanID:                    rep.ScanID + "_" + genID("sa")[3:9],
		OrgID:                     org.OrgID,
		IndexName:                 rep.IndexName,
		Preset:                    rep.Preset,
		PayloadBytesN:             rep.PayloadBytesN,
		StatesCount:               rep.StatesCount,
		MaxStatesBound2NMinus1:    rep.MaxStatesBound2NMinus1,
		TransitionsCount:          rep.TransitionsCount,
		MaxEdgesBound3NMinus4:     rep.MaxEdgesBound3NMinus4,
		ClonedStatesCount:         rep.ClonedStatesCount,
		DistinctSubstringsCount:   rep.DistinctSubstringsCount,
		TotalFactorOccurrences:    rep.TotalFactorOccurrences,
		WarnFactorsFound:          rep.WarnFactorsFound,
		CriticalFactorsFound:      rep.CriticalFactorsFound,
		WeightedFactorScore:       rep.WeightedFactorScore,
		FactorScoreCap:            rep.FactorScoreCap,
		ScoreUtilizationPct:       rep.ScoreUtilizationPct,
		ClampedScoreRingPct:       rep.ClampedScoreRingPct,
		StateAndEdgeLinearBoundOK: rep.StateAndEdgeLinearBoundOK,
		DistinctSubstringsExactOK: rep.DistinctSubstringsExactOK,
		FactorEndposOracleOK:      rep.FactorEndposOracleOK,
		HealthScorePct:            rep.HealthScorePct,
		Diagnostic:                rep.Diagnostic,
		FactorStats:               stats,
		Verdict:                   rep.Verdict,
		GateSAMSafe:               rep.GateSAMSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		ScannedBy:                 actor.Email,
		ScannedAt:                 time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.SuffixAutomatonScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSuffixAutomatonScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.SuffixAutomatonScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateSAMSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "suffixautomaton", rec.ScanID, "suffixautomaton.scan", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgSuffixAutomatonScans lists Suffix Automaton scans newest-first.
func (s *Service) ListOrgSuffixAutomatonScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.SuffixAutomatonScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "suffixautomaton.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.SuffixAutomatonScanRecord](ctx, s.Core.DB, domain.TableSuffixAutomatonScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4: Nested G7-K15 Gauss-Kronrod Quadrature (/billing)
// ============================================================================

// RunGaussKronrodInput configures a nested G7-K15 Gauss-Kronrod SLA integration run.
type RunGaussKronrodInput struct {
	OrgID          string `json:"org_id"`
	IntegratorName string `json:"integrator_name"`
	Preset         string `json:"preset"`
}

// RunOrgGaussKronrodSolve executes nested G7-K15 Gauss-Kronrod SLA settlement.
func (s *Service) RunOrgGaussKronrodSolve(ctx context.Context, actor *domain.User, in RunGaussKronrodInput) (domain.GaussKronrodPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "gausskronrod.solve")
	if err != nil {
		return domain.GaussKronrodPlanRecord{}, err
	}

	spec := gausskronrod.PresetGaussKronrodSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.IntegratorName))
	rep, err := gausskronrod.SolveGaussKronrod(spec)
	if err != nil {
		return domain.GaussKronrodPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	pools := make([]domain.GKPoolRecordItem, len(rep.PoolResults))
	for i, pl := range rep.PoolResults {
		pools[i] = domain.GKPoolRecordItem{
			PoolName:             pl.PoolName,
			IntegratedUsageUnits: pl.IntegratedUsageUnits,
			SettledSpendUSD:      pl.SettledSpendUSD,
			EmbeddedK15G7EstErr:  pl.EmbeddedK15G7EstErr,
			AnalyticAbsError:     pl.AnalyticAbsError,
			PanelsAccepted:       pl.PanelsAccepted,
			NestedGKEvals:        pl.NestedGKEvals,
			UniformTrapezoidEval: pl.UniformTrapezoidEval,
			ClampedSpendSharePct: pl.ClampedSpendSharePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.GaussKronrodPlanRecord{
		PlanID:                    rep.PlanID + "_" + genID("gk")[3:9],
		OrgID:                     org.OrgID,
		IntegratorName:            rep.IntegratorName,
		Preset:                    rep.Preset,
		PoolsCount:                rep.PoolsCount,
		HorizonHoursT:             rep.HorizonHoursT,
		TotalNestedGKEvals:        rep.TotalNestedGKEvals,
		UnsharedSeparatePairEvals: rep.UnsharedSeparatePairEvals,
		TotalUniformTrapEvals:     rep.TotalUniformTrapEvals,
		SavedEvalsVsUniform:       rep.SavedEvalsVsUniform,
		TotalPanelsAccepted:       rep.TotalPanelsAccepted,
		TotalSettledSpendUSD:      rep.TotalSettledSpendUSD,
		WindowBudgetCapUSD:        rep.WindowBudgetCapUSD,
		MaxAnalyticAbsError:       rep.MaxAnalyticAbsError,
		SpendUtilizationPct:       rep.SpendUtilizationPct,
		ClampedSpendRingPct:       rep.ClampedSpendRingPct,
		PolynomialDegreeExactOK:   rep.PolynomialDegreeExactOK,
		AnalyticExactAgreementOK:  rep.AnalyticExactAgreementOK,
		NestedAbscissaReuseOK:     rep.NestedAbscissaReuseOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		Diagnostic:                rep.Diagnostic,
		PoolResults:               pools,
		Verdict:                   rep.Verdict,
		GateGaussKronrodSafe:      rep.GateGaussKronrodSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		SolvedBy:                  actor.Email,
		SolvedAt:                  time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.GaussKronrodPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableGaussKronrodPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.GaussKronrodPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateGaussKronrodSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "gausskronrod", rec.PlanID, "gausskronrod.solve", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgGaussKronrodPlans lists nested G7-K15 Gauss-Kronrod settlement plans newest-first.
func (s *Service) ListOrgGaussKronrodPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.GaussKronrodPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "gausskronrod.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.GaussKronrodPlanRecord](ctx, s.Core.DB, domain.TableGaussKronrodPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
