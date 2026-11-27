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
	"github.com/ericsonweah/rawgo/primitives/aatree"
	"github.com/ericsonweah/rawgo/primitives/bndm"
	"github.com/ericsonweah/rawgo/primitives/gausslobatto"
	"github.com/ericsonweah/rawgo/primitives/kasai"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: Navarro-Raffinot BNDM Sublinear DAWG Certifier (/servers + HostAgent)
// ============================================================================

// RunBNDMInput configures a BNDM backward DAWG stream certification run.
type RunBNDMInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgBNDMCertify executes Navarro-Raffinot BNDM certification co-verified on HostAgent.
func (s *Service) RunOrgBNDMCertify(ctx context.Context, actor *domain.User, in RunBNDMInput) (domain.BNDMProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "bndm.certify")
	if err != nil {
		return domain.BNDMProofRecord{}, err
	}

	spec := bndm.PresetBNDMSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	var rep *bndm.BNDMReport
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
			var hResp agent.CertifyHostBNDMResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostBNDM", agent.CertifyHostBNDMReq{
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
		localRep, bErr := bndm.CertifyBNDM(spec)
		if bErr != nil {
			return domain.BNDMProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, bErr)
		}
		rep = localRep
	}

	stats := make([]domain.BNDMRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		stats[i] = domain.BNDMRuleRecordItem{
			SigID:               rs.SigID,
			Pattern:             rs.Pattern,
			PatternLenM:         rs.PatternLenM,
			Severity:            rs.Severity,
			MatchesFound:        rs.MatchesFound,
			WindowLeaps:         rs.WindowLeaps,
			MaxLeapObserved:     rs.MaxLeapObserved,
			ByteInspections:     rs.ByteInspections,
			SublinearSkippedPct: rs.SublinearSkippedPct,
			ClampedSkipPct:      rs.ClampedSkipPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.BNDMProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("bn")[3:9],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		ScannerName:               rep.ScannerName,
		Preset:                    rep.Preset,
		SignaturesCount:           rep.SignaturesCount,
		StreamBytesN:              rep.StreamBytesN,
		TotalByteInspections:      rep.TotalByteInspections,
		NaiveBaselineBytes:        rep.NaiveBaselineBytes,
		SublinearSkippedBytes:     rep.SublinearSkippedBytes,
		SublinearSkipRatioPct:     rep.SublinearSkipRatioPct,
		TotalWindowLeaps:          rep.TotalWindowLeaps,
		MaxWindowLeapObserved:     rep.MaxWindowLeapObserved,
		TotalMatchesFound:         rep.TotalMatchesFound,
		ShortLeapWarnMatches:      rep.ShortLeapWarnMatches,
		CriticalBreachMatches:     rep.CriticalBreachMatches,
		WeightedRiskScore:         rep.WeightedRiskScore,
		RiskCap:                   rep.RiskCap,
		RiskUtilizationPct:        rep.RiskUtilizationPct,
		ClampedRiskRingPct:        rep.ClampedRiskRingPct,
		ReverseBitmaskValidOK:     rep.ReverseBitmaskValidOK,
		SublinearByteSkipVerified: rep.SublinearByteSkipVerified,
		NaiveOracleAgreementOK:    rep.NaiveOracleAgreementOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		RuleStats:                 stats,
		Verdict:                   rep.Verdict,
		GateBNDMSafe:              rep.GateBNDMSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		CertifiedBy:               actor.Email,
		CertifiedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.BNDMProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBNDMProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.BNDMProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateBNDMSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "bndm", rec.ProofID, "bndm.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgBNDMProofs lists Navarro-Raffinot BNDM proofs newest-first.
func (s *Service) ListOrgBNDMProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.BNDMProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "bndm.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BNDMProofRecord](ctx, s.Core.DB, domain.TableBNDMProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2: Arne Andersson Level-Balanced AA Routing Tree (/networking + HostAgent)
// ============================================================================

// RunAATreeInput configures an Arne Andersson AA Tree level-balance certification run.
type RunAATreeInput struct {
	OrgID     string `json:"org_id"`
	ServerID  string `json:"server_id,omitempty"`
	TableName string `json:"table_name"`
	Preset    string `json:"preset"`
}

// RunOrgAATreeCertify executes Arne Andersson AA Tree certification co-verified on HostAgent.
func (s *Service) RunOrgAATreeCertify(ctx context.Context, actor *domain.User, in RunAATreeInput) (domain.AATreeProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "aatree.certify")
	if err != nil {
		return domain.AATreeProofRecord{}, err
	}

	spec := aatree.PresetAATreeSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TableName))
	var rep *aatree.AATreeReport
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
			var hResp agent.CertifyHostAATreeResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostAATree", agent.CertifyHostAATreeReq{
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
		localRep, aErr := aatree.CertifyAATree(spec)
		if aErr != nil {
			return domain.AATreeProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, aErr)
		}
		rep = localRep
	}

	nodes := make([]domain.AANodeRecordItem, len(rep.TopNodes))
	for i, tn := range rep.TopNodes {
		nodes[i] = domain.AANodeRecordItem{
			RouteKey:        tn.RouteKey,
			RouteLabel:      tn.RouteLabel,
			NodeLevel:       tn.NodeLevel,
			NodeDepth:       tn.NodeDepth,
			RightHorizontal: tn.RightHorizontal,
			SubtreeSize:     tn.SubtreeSize,
			ClampedLevelPct: tn.ClampedLevelPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.AATreeProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("aa")[3:9],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		TableName:                 rep.TableName,
		Preset:                    rep.Preset,
		NodesCount:                rep.NodesCount,
		RootLevel:                 rep.RootLevel,
		FinalTreeHeight:           rep.FinalTreeHeight,
		MaxHeightCeiling2LogN:     rep.MaxHeightCeiling2LogN,
		SkewOpsCount:              rep.SkewOpsCount,
		SplitOpsCount:             rep.SplitOpsCount,
		TotalRebalanceOps:         rep.TotalRebalanceOps,
		MaxSkewSplitCap:           rep.MaxSkewSplitCap,
		AvgLookupComparisons:      rep.AvgLookupComparisons,
		RebalanceUtilizationPct:   rep.RebalanceUtilizationPct,
		ClampedRebalanceRingPct:   rep.ClampedRebalanceRingPct,
		NoLeftHorizontalLinksOK:   rep.NoLeftHorizontalLinksOK,
		NoDoubleRightHorizontalOK: rep.NoDoubleRightHorizontalOK,
		LevelStepInvariantsOK:     rep.LevelStepInvariantsOK,
		SortedInorderExactOK:      rep.SortedInorderExactOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		TopNodes:                  nodes,
		Verdict:                   rep.Verdict,
		GateAATreeSafe:            rep.GateAATreeSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		CertifiedBy:               actor.Email,
		CertifiedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.AATreeProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableAATreeProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.AATreeProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateAATreeSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "aatree", rec.ProofID, "aatree.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgAATreeProofs lists Arne Andersson AA Tree proofs newest-first.
func (s *Service) ListOrgAATreeProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.AATreeProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "aatree.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.AATreeProofRecord](ctx, s.Core.DB, domain.TableAATreeProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3: Kasai O(N) Suffix-Array & Longest-Common-Prefix Scanner (/observability)
// ============================================================================

// RunKasaiInput configures a Kasai O(N) Suffix-Array & LCP telemetry repeat scan.
type RunKasaiInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgKasaiScan executes a Kasai O(N) Suffix-Array + LCP telemetry repeat scan.
func (s *Service) RunOrgKasaiScan(ctx context.Context, actor *domain.User, in RunKasaiInput) (domain.KasaiScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "kasai.scan")
	if err != nil {
		return domain.KasaiScanRecord{}, err
	}

	spec := kasai.PresetKasaiSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := kasai.ScanKasaiLCP(spec)
	if err != nil {
		return domain.KasaiScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	fStats := make([]domain.KasaiFactorRecordItem, len(rep.FactorStats))
	for i, fs := range rep.FactorStats {
		fStats[i] = domain.KasaiFactorRecordItem{
			FactorID:       fs.FactorID,
			Pattern:        fs.Pattern,
			Severity:       fs.Severity,
			Occurrences:    fs.Occurrences,
			SALoIndex:      fs.SALoIndex,
			SAHiIndex:      fs.SAHiIndex,
			NeighborMaxLCP: fs.NeighborMaxLCP,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.KasaiScanRecord{
		ScanID:                     rep.ScanID + "_" + genID("ks")[3:9],
		OrgID:                      org.OrgID,
		ScannerName:                rep.ScannerName,
		Preset:                     rep.Preset,
		PayloadBytesN:              rep.PayloadBytesN,
		KasaiCharComparisons:       rep.KasaiCharComparisons,
		LinearBound2N:              rep.LinearBound2N,
		DistinctSubstringsCount:    rep.DistinctSubstringsCount,
		MaxLCPRepeatLen:            rep.MaxLCPRepeatLen,
		MaxLCPRepeatSample:         rep.MaxLCPRepeatSample,
		TotalFactorHits:            rep.TotalFactorHits,
		WarnFactorHits:             rep.WarnFactorHits,
		CriticalFactorHits:         rep.CriticalFactorHits,
		WeightedAnomalyScore:       rep.WeightedAnomalyScore,
		AnomalyScoreCap:            rep.AnomalyScoreCap,
		ScoreUtilizationPct:        rep.ScoreUtilizationPct,
		ClampedScoreRingPct:        rep.ClampedScoreRingPct,
		LinearTwoNBoundOK:          rep.LinearTwoNBoundOK,
		DistinctSubstringsOracleOK: rep.DistinctSubstringsOracleOK,
		LCPAndPatternOracleOK:      rep.LCPAndPatternOracleOK,
		HealthScorePct:             rep.HealthScorePct,
		Diagnostic:                 rep.Diagnostic,
		FactorStats:                fStats,
		Verdict:                    rep.Verdict,
		GateKasaiSafe:              rep.GateKasaiSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		ScannedBy:                  actor.Email,
		ScannedAt:                  time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.KasaiScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableKasaiScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.KasaiScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateKasaiSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "kasai", rec.ScanID, "kasai.scan", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgKasaiScans lists Kasai O(N) LCP telemetry scans newest-first.
func (s *Service) ListOrgKasaiScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.KasaiScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "kasai.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.KasaiScanRecord](ctx, s.Core.DB, domain.TableKasaiScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4: Gander-Gautschi Gauss-Lobatto / Kronrod-Lobatto Quadrature (/billing)
// ============================================================================

// RunGaussLobattoInput configures an endpoint-pinned Kronrod-Lobatto SLA settlement run.
type RunGaussLobattoInput struct {
	OrgID          string `json:"org_id"`
	IntegratorName string `json:"integrator_name"`
	Preset         string `json:"preset"`
}

// RunOrgGaussLobattoSolve executes composite endpoint-pinned Kronrod-Lobatto SLA settlement.
func (s *Service) RunOrgGaussLobattoSolve(ctx context.Context, actor *domain.User, in RunGaussLobattoInput) (domain.GaussLobattoPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "gausslobatto.solve")
	if err != nil {
		return domain.GaussLobattoPlanRecord{}, err
	}

	spec := gausslobatto.PresetGaussLobattoSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.IntegratorName))
	rep, err := gausslobatto.SolveGaussLobatto(spec)
	if err != nil {
		return domain.GaussLobattoPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	pools := make([]domain.GaussLobattoPoolRecordItem, len(rep.PoolResults))
	for i, pl := range rep.PoolResults {
		pools[i] = domain.GaussLobattoPoolRecordItem{
			PoolName:             pl.PoolName,
			IntegratedUsageUnits: pl.IntegratedUsageUnits,
			SettledSpendUSD:      pl.SettledSpendUSD,
			StartBoundaryRate:    pl.StartBoundaryRate,
			EndBoundaryRate:      pl.EndBoundaryRate,
			EmbeddedK7L4EstErr:   pl.EmbeddedK7L4EstErr,
			AnalyticAbsError:     pl.AnalyticAbsError,
			PanelsAccepted:       pl.PanelsAccepted,
			SharedLobattoEvals:   pl.SharedLobattoEvals,
			ClampedSpendSharePct: pl.ClampedSpendSharePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.GaussLobattoPlanRecord{
		PlanID:                    rep.PlanID + "_" + genID("gl")[3:9],
		OrgID:                     org.OrgID,
		IntegratorName:            rep.IntegratorName,
		Preset:                    rep.Preset,
		PoolsCount:                rep.PoolsCount,
		HorizonHoursT:             rep.HorizonHoursT,
		TotalPanelsAccepted:       rep.TotalPanelsAccepted,
		TotalSharedLobattoEvals:   rep.TotalSharedLobattoEvals,
		UnsharedSeparatePairEvals: rep.UnsharedSeparatePairEvals,
		TotalUniformTrapEvals:     rep.TotalUniformTrapEvals,
		SavedEvalsVsUniform:       rep.SavedEvalsVsUniform,
		TotalSettledSpendUSD:      rep.TotalSettledSpendUSD,
		WindowBudgetCapUSD:        rep.WindowBudgetCapUSD,
		MaxAnalyticAbsError:       rep.MaxAnalyticAbsError,
		SpendUtilizationPct:       rep.SpendUtilizationPct,
		ClampedSpendRingPct:       rep.ClampedSpendRingPct,
		Degree5And9ExactOK:        rep.Degree5And9ExactOK,
		SharedBoundaryReuseOK:     rep.SharedBoundaryReuseOK,
		AnalyticExactAgreementOK:  rep.AnalyticExactAgreementOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		Diagnostic:                rep.Diagnostic,
		PoolResults:               pools,
		Verdict:                   rep.Verdict,
		GateGaussLobattoSafe:      rep.GateGaussLobattoSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		SolvedBy:                  actor.Email,
		SolvedAt:                  time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.GaussLobattoPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableGaussLobattoPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.GaussLobattoPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateGaussLobattoSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "gausslobatto", rec.PlanID, "gausslobatto.solve", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgGaussLobattoPlans lists Kronrod-Lobatto endpoint-pinned SLA plans newest-first.
func (s *Service) ListOrgGaussLobattoPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.GaussLobattoPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "gausslobatto.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.GaussLobattoPlanRecord](ctx, s.Core.DB, domain.TableGaussLobattoPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
