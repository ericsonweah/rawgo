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
	"github.com/ericsonweah/rawgo/primitives/apostolico"
	"github.com/ericsonweah/rawgo/primitives/dc3skew"
	"github.com/ericsonweah/rawgo/primitives/filonquad"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/wbtree"
)

// ============================================================================
// Pillar 1 (472nd): Apostolico-Crochemore <= ceil(3N/2) Certifier (/servers + HostAgent)
// ============================================================================

// RunApostolicoInput configures an Apostolico-Crochemore 3N/2 stream certification run.
type RunApostolicoInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgApostolicoCertify executes Apostolico-Crochemore certification co-verified on HostAgent.
func (s *Service) RunOrgApostolicoCertify(ctx context.Context, actor *domain.User, in RunApostolicoInput) (domain.ApostolicoProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "apostolico.certify")
	if err != nil {
		return domain.ApostolicoProofRecord{}, err
	}

	spec := apostolico.PresetApostolicoSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	var rep *apostolico.ApostolicoReport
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
			var hResp agent.CertifyHostApostolicoResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostApostolico", agent.CertifyHostApostolicoReq{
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
		localRep, aErr := apostolico.CertifyApostolico(spec)
		if aErr != nil {
			return domain.ApostolicoProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, aErr)
		}
		rep = localRep
	}

	stats := make([]domain.ApostolicoRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		stats[i] = domain.ApostolicoRuleRecordItem{
			SigID:              rs.SigID,
			Pattern:            rs.Pattern,
			PatternLenM:        rs.PatternLenM,
			PrefixSkipEll:      rs.PrefixSkipEll,
			Severity:           rs.Severity,
			MatchesFound:       rs.MatchesFound,
			CharComparisons:    rs.CharComparisons,
			ThreeHalvesBound:   rs.ThreeHalvesBound,
			CompsPerByteRatio:  rs.CompsPerByteRatio,
			ClampedHeadroomPct: rs.ClampedHeadroomPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.ApostolicoProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("ap")[3:9],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		ScannerName:               rep.ScannerName,
		Preset:                    rep.Preset,
		SignaturesCount:           rep.SignaturesCount,
		StreamBytesN:              rep.StreamBytesN,
		TotalCharComparisons:      rep.TotalCharComparisons,
		TotalThreeHalvesCeiling:   rep.TotalThreeHalvesCeiling,
		TotalStandardKMP2NCeiling: rep.TotalStandardKMP2NCeiling,
		SavedVsStandardKMPCeiling: rep.SavedVsStandardKMPCeiling,
		TotalMatchesFound:         rep.TotalMatchesFound,
		BorderWarnMatches:         rep.BorderWarnMatches,
		CriticalBreachMatches:     rep.CriticalBreachMatches,
		WeightedRiskScore:         rep.WeightedRiskScore,
		RiskCap:                   rep.RiskCap,
		RiskUtilizationPct:        rep.RiskUtilizationPct,
		ClampedRiskRingPct:        rep.ClampedRiskRingPct,
		ThreeHalvesNBoundOK:       rep.ThreeHalvesNBoundOK,
		TaggedKMPTableValidOK:     rep.TaggedKMPTableValidOK,
		NaiveOracleAgreementOK:    rep.NaiveOracleAgreementOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		RuleStats:                 stats,
		Verdict:                   rep.Verdict,
		GateApostolicoSafe:        rep.GateApostolicoSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		CertifiedBy:               actor.Email,
		CertifiedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.ApostolicoProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableApostolicoProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.ApostolicoProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateApostolicoSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "apostolico", rec.ProofID, "apostolico.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgApostolicoProofs lists Apostolico-Crochemore 3N/2 proofs newest-first.
func (s *Service) ListOrgApostolicoProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.ApostolicoProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "apostolico.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ApostolicoProofRecord](ctx, s.Core.DB, domain.TableApostolicoProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (473rd): Weight-Balanced (Delta=3, Gamma=2) Routing Tree (/networking + HostAgent)
// ============================================================================

// RunWBTreeInput configures a (Delta=3, Gamma=2) Weight-Balanced Tree certification run.
type RunWBTreeInput struct {
	OrgID     string `json:"org_id"`
	ServerID  string `json:"server_id,omitempty"`
	TableName string `json:"table_name"`
	Preset    string `json:"preset"`
}

// RunOrgWBTreeCertify executes Weight-Balanced Tree certification co-verified on HostAgent.
func (s *Service) RunOrgWBTreeCertify(ctx context.Context, actor *domain.User, in RunWBTreeInput) (domain.WBTreeProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "wbtree.certify")
	if err != nil {
		return domain.WBTreeProofRecord{}, err
	}

	spec := wbtree.PresetWBTreeSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TableName))
	var rep *wbtree.WBTreeReport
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
			var hResp agent.CertifyHostWBTreeResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostWBTree", agent.CertifyHostWBTreeReq{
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
		localRep, wErr := wbtree.CertifyWBTree(spec)
		if wErr != nil {
			return domain.WBTreeProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, wErr)
		}
		rep = localRep
	}

	nodes := make([]domain.WBTreeNodeRecordItem, len(rep.TopNodes))
	for i, tn := range rep.TopNodes {
		nodes[i] = domain.WBTreeNodeRecordItem{
			RouteKey:          tn.RouteKey,
			RouteLabel:        tn.RouteLabel,
			OrderRankIndex:    tn.OrderRankIndex,
			SubtreeSize:       tn.SubtreeSize,
			WeightRatioDelta:  tn.WeightRatioDelta,
			ClampedBalancePct: tn.ClampedBalancePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.WBTreeProofRecord{
		ProofID:                 rep.ProofID + "_" + genID("wb")[3:9],
		OrgID:                   org.OrgID,
		ServerID:                serverID,
		TableName:               rep.TableName,
		Preset:                  rep.Preset,
		DeltaParam:              rep.DeltaParam,
		GammaParam:              rep.GammaParam,
		NodesCount:              rep.NodesCount,
		FinalTreeHeight:         rep.FinalTreeHeight,
		SingleRotationsCount:    rep.SingleRotationsCount,
		DoubleRotationsCount:    rep.DoubleRotationsCount,
		TotalRotationsOps:       rep.TotalRotationsOps,
		MaxRotationsCap:         rep.MaxRotationsCap,
		MedianRouteKey:          rep.MedianRouteKey,
		RotationUtilizationPct:  rep.RotationUtilizationPct,
		ClampedRotationRingPct:  rep.ClampedRotationRingPct,
		DeltaThreeWeightBoundOK: rep.DeltaThreeWeightBoundOK,
		SubtreeSizeExactOK:      rep.SubtreeSizeExactOK,
		RankSelectBijectionOK:   rep.RankSelectBijectionOK,
		AssuranceScorePct:       rep.AssuranceScorePct,
		HostAgentVerified:       hostVerified,
		Diagnostic:              rep.Diagnostic,
		TopNodes:                nodes,
		Verdict:                 rep.Verdict,
		GateWBTreeSafe:          rep.GateWBTreeSafe,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		CertifiedBy:             actor.Email,
		CertifiedAt:             time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.WBTreeProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableWBTreeProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.WBTreeProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateWBTreeSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "wbtree", rec.ProofID, "wbtree.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgWBTreeProofs lists Weight-Balanced Tree proofs newest-first.
func (s *Service) ListOrgWBTreeProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.WBTreeProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "wbtree.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.WBTreeProofRecord](ctx, s.Core.DB, domain.TableWBTreeProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (474th): Karkkainen-Sanders DC3 / Skew Modulo-3 Scanner (/observability)
// ============================================================================

// RunDC3SkewInput configures a DC3 / Skew Modulo-3 Suffix-Array telemetry scan.
type RunDC3SkewInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgDC3SkewScan executes a Karkkainen-Sanders DC3 / Skew Modulo-3 telemetry scan.
func (s *Service) RunOrgDC3SkewScan(ctx context.Context, actor *domain.User, in RunDC3SkewInput) (domain.DC3SkewScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "dc3skew.scan")
	if err != nil {
		return domain.DC3SkewScanRecord{}, err
	}

	spec := dc3skew.PresetDC3SkewSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := dc3skew.ScanDC3Skew(spec)
	if err != nil {
		return domain.DC3SkewScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	fStats := make([]domain.DC3SkewFactorRecordItem, len(rep.FactorStats))
	for i, fs := range rep.FactorStats {
		fStats[i] = domain.DC3SkewFactorRecordItem{
			FactorID:        fs.FactorID,
			Pattern:         fs.Pattern,
			Severity:        fs.Severity,
			Occurrences:     fs.Occurrences,
			SALoIndex:       fs.SALoIndex,
			SAHiIndex:       fs.SAHiIndex,
			Mod12SampleHits: fs.Mod12SampleHits,
			Mod0InducedHits: fs.Mod0InducedHits,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.DC3SkewScanRecord{
		ScanID:                   rep.ScanID + "_" + genID("dc")[3:9],
		OrgID:                    org.OrgID,
		ScannerName:              rep.ScannerName,
		Preset:                   rep.Preset,
		PayloadBytesN:            rep.PayloadBytesN,
		SampleB12Count:           rep.SampleB12Count,
		InducedB0Count:           rep.InducedB0Count,
		RecursionLevels:          rep.RecursionLevels,
		RadixPassesTotal:         rep.RadixPassesTotal,
		MergeComparisons:         rep.MergeComparisons,
		TotalFactorHits:          rep.TotalFactorHits,
		WarnFactorHits:           rep.WarnFactorHits,
		CriticalFactorHits:       rep.CriticalFactorHits,
		WeightedAnomalyScore:     rep.WeightedAnomalyScore,
		AnomalyScoreCap:          rep.AnomalyScoreCap,
		ScoreUtilizationPct:      rep.ScoreUtilizationPct,
		ClampedScoreRingPct:      rep.ClampedScoreRingPct,
		CoverMod3PartitionOK:     rep.CoverMod3PartitionOK,
		SuffixPermutationValidOK: rep.SuffixPermutationValidOK,
		DirectSortOracleExactOK:  rep.DirectSortOracleExactOK,
		HealthScorePct:           rep.HealthScorePct,
		Diagnostic:               rep.Diagnostic,
		FactorStats:              fStats,
		Verdict:                  rep.Verdict,
		GateDC3SkewSafe:          rep.GateDC3SkewSafe,
		ProofDigestSHA256:        rep.ProofDigestSHA256,
		ProofHeadHex:             headHex,
		ProofTailHex:             tailHex,
		ScannedBy:                actor.Email,
		ScannedAt:                time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.DC3SkewScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableDC3SkewScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.DC3SkewScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateDC3SkewSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "dc3skew", rec.ScanID, "dc3skew.scan", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgDC3SkewScans lists DC3 / Skew Modulo-3 suffix-array scans newest-first.
func (s *Service) ListOrgDC3SkewScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.DC3SkewScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "dc3skew.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.DC3SkewScanRecord](ctx, s.Core.DB, domain.TableDC3SkewScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (475th MILESTONE!): Filon Oscillatory Trigonometric Quadrature (/billing)
// ============================================================================

// RunFilonQuadInput configures a Filon oscillatory trigonometric SLA settlement run.
type RunFilonQuadInput struct {
	OrgID          string `json:"org_id"`
	IntegratorName string `json:"integrator_name"`
	Preset         string `json:"preset"`
}

// RunOrgFilonQuadSolve executes Filon oscillatory trigonometric SLA settlement (475th Primitive).
func (s *Service) RunOrgFilonQuadSolve(ctx context.Context, actor *domain.User, in RunFilonQuadInput) (domain.FilonQuadPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "filonquad.solve")
	if err != nil {
		return domain.FilonQuadPlanRecord{}, err
	}

	spec := filonquad.PresetFilonQuadSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.IntegratorName))
	rep, err := filonquad.SolveFilonQuad(spec)
	if err != nil {
		return domain.FilonQuadPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	pools := make([]domain.FilonQuadPoolRecordItem, len(rep.PoolResults))
	for i, pl := range rep.PoolResults {
		pools[i] = domain.FilonQuadPoolRecordItem{
			PoolName:                pl.PoolName,
			OmegaFreq:               pl.OmegaFreq,
			IntegratedUsageUnits:    pl.IntegratedUsageUnits,
			SettledSpendUSD:         pl.SettledSpendUSD,
			FilonAnalyticAbsErr:     pl.FilonAnalyticAbsErr,
			NaiveSimpsonSameGridErr: pl.NaiveSimpsonSameGridErr,
			FilonNodesEvaluated:     pl.FilonNodesEvaluated,
			ClampedSpendSharePct:    pl.ClampedSpendSharePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.FilonQuadPlanRecord{
		PlanID:                     rep.PlanID + "_" + genID("fq")[3:9],
		OrgID:                      org.OrgID,
		IntegratorName:             rep.IntegratorName,
		Preset:                     rep.Preset,
		PoolsCount:                 rep.PoolsCount,
		HorizonHoursT:              rep.HorizonHoursT,
		TotalFilonNodesEvals:       rep.TotalFilonNodesEvals,
		FineGridSimpsonNeededEvals: rep.FineGridSimpsonNeededEvals,
		SavedEvalsVsFineSimpson:    rep.SavedEvalsVsFineSimpson,
		TotalSettledSpendUSD:       rep.TotalSettledSpendUSD,
		WindowBudgetCapUSD:         rep.WindowBudgetCapUSD,
		MaxFilonAnalyticAbsErr:     rep.MaxFilonAnalyticAbsErr,
		MaxNaiveSimpsonSameGridErr: rep.MaxNaiveSimpsonSameGridErr,
		SpendUtilizationPct:        rep.SpendUtilizationPct,
		ClampedSpendRingPct:        rep.ClampedSpendRingPct,
		HighFreqQuadraticExactOK:   rep.HighFreqQuadraticExactOK,
		ZeroThetaSimpsonLimitOK:    rep.ZeroThetaSimpsonLimitOK,
		BeatsNaiveSimpsonGridOK:    rep.BeatsNaiveSimpsonGridOK,
		AssuranceScorePct:          rep.AssuranceScorePct,
		Diagnostic:                 rep.Diagnostic,
		PoolResults:                pools,
		Verdict:                    rep.Verdict,
		GateFilonQuadSafe:          rep.GateFilonQuadSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		SolvedBy:                   actor.Email,
		SolvedAt:                   time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.FilonQuadPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableFilonQuadPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.FilonQuadPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateFilonQuadSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "filonquad", rec.PlanID, "filonquad.solve", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgFilonQuadPlans lists Filon oscillatory trigonometric SLA plans newest-first.
func (s *Service) ListOrgFilonQuadPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.FilonQuadPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "filonquad.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.FilonQuadPlanRecord](ctx, s.Core.DB, domain.TableFilonQuadPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
