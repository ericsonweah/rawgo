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
	"github.com/ericsonweah/rawgo/primitives/bplustree"
	"github.com/ericsonweah/rawgo/primitives/patriciatrie"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/shiftor"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/tanhsinh"
)

// ============================================================================
// Pillar 1: Baeza-Yates & Gonnet Shift-Or Bit-Parallel Certifier (/servers + HostAgent)
// ============================================================================

// RunShiftOrInput configures a Shift-Or 64-bit word-parallel stream certification run.
type RunShiftOrInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgShiftOrCertify executes Shift-Or bit-parallel certification co-verified on HostAgent.
func (s *Service) RunOrgShiftOrCertify(ctx context.Context, actor *domain.User, in RunShiftOrInput) (domain.ShiftOrProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "shiftor.certify")
	if err != nil {
		return domain.ShiftOrProofRecord{}, err
	}

	spec := shiftor.PresetShiftOrSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	var rep *shiftor.ShiftOrReport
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
			var hResp agent.CertifyHostShiftOrResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostShiftOr", agent.CertifyHostShiftOrReq{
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
		localRep, sErr := shiftor.CertifyShiftOr(spec)
		if sErr != nil {
			return domain.ShiftOrProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, sErr)
		}
		rep = localRep
	}

	stats := make([]domain.ShiftOrRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		stats[i] = domain.ShiftOrRuleRecordItem{
			SigID:                 rs.SigID,
			Pattern:               rs.Pattern,
			PatternLenM:           rs.PatternLenM,
			DistinctAlphabetBytes: rs.DistinctAlphabetBytes,
			Severity:              rs.Severity,
			MatchesFound:          rs.MatchesFound,
			WordOpsExecuted:       rs.WordOpsExecuted,
			BitParallelSpeedupX:   rs.BitParallelSpeedupX,
			ClampedSpeedupPct:     rs.ClampedSpeedupPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.ShiftOrProofRecord{
		ProofID:                rep.ProofID + "_" + genID("so")[3:9],
		OrgID:                  org.OrgID,
		ServerID:               serverID,
		ScannerName:            rep.ScannerName,
		Preset:                 rep.Preset,
		SignaturesCount:        rep.SignaturesCount,
		StreamBytesN:           rep.StreamBytesN,
		TotalWordUpdates:       rep.TotalWordUpdates,
		NaiveWorstCaseComps:    rep.NaiveWorstCaseComps,
		BitParallelSavingsOps:  rep.BitParallelSavingsOps,
		BitParallelSavingsPct:  rep.BitParallelSavingsPct,
		TotalMatchesFound:      rep.TotalMatchesFound,
		DriftWarnMatches:       rep.DriftWarnMatches,
		CriticalBreachMatches:  rep.CriticalBreachMatches,
		WeightedRiskScore:      rep.WeightedRiskScore,
		RiskCap:                rep.RiskCap,
		RiskUtilizationPct:     rep.RiskUtilizationPct,
		ClampedRiskRingPct:     rep.ClampedRiskRingPct,
		BitMaskWidthBoundOK:    rep.BitMaskWidthBoundOK,
		ZeroBranchWordOpsOK:    rep.ZeroBranchWordOpsOK,
		NaiveOracleAgreementOK: rep.NaiveOracleAgreementOK,
		AssuranceScorePct:      rep.AssuranceScorePct,
		HostAgentVerified:      hostVerified,
		Diagnostic:             rep.Diagnostic,
		RuleStats:              stats,
		Verdict:                rep.Verdict,
		GateShiftOrSafe:        rep.GateShiftOrSafe,
		ProofDigestSHA256:      rep.ProofDigestSHA256,
		ProofHeadHex:           headHex,
		ProofTailHex:           tailHex,
		CertifiedBy:            actor.Email,
		CertifiedAt:            time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.ShiftOrProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableShiftOrProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.ShiftOrProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateShiftOrSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "shiftor", rec.ProofID, "shiftor.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgShiftOrProofs lists Shift-Or bit-parallel proofs newest-first.
func (s *Service) ListOrgShiftOrProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.ShiftOrProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "shiftor.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ShiftOrProofRecord](ctx, s.Core.DB, domain.TableShiftOrProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2: Morrison PATRICIA Crit-Bit Compressed Radix Routing Trie (/networking + HostAgent)
// ============================================================================

// RunPatriciaTrieInput configures a PATRICIA crit-bit CIDR LPM certification run.
type RunPatriciaTrieInput struct {
	OrgID     string `json:"org_id"`
	ServerID  string `json:"server_id,omitempty"`
	TableName string `json:"table_name"`
	Preset    string `json:"preset"`
}

// RunOrgPatriciaTrieCertify executes PATRICIA crit-bit radix certification co-verified on HostAgent.
func (s *Service) RunOrgPatriciaTrieCertify(ctx context.Context, actor *domain.User, in RunPatriciaTrieInput) (domain.PatriciaTrieProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "patriciatrie.certify")
	if err != nil {
		return domain.PatriciaTrieProofRecord{}, err
	}

	spec := patriciatrie.PresetPatriciaSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TableName))
	var rep *patriciatrie.PatriciaReport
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
			var hResp agent.CertifyHostPatriciaTrieResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostPatriciaTrie", agent.CertifyHostPatriciaTrieReq{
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
		localRep, pErr := patriciatrie.CertifyPatriciaTrie(spec)
		if pErr != nil {
			return domain.PatriciaTrieProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, pErr)
		}
		rep = localRep
	}

	probes := make([]domain.PatriciaProbeRecordItem, len(rep.ProbeStats))
	for i, ps := range rep.ProbeStats {
		probes[i] = domain.PatriciaProbeRecordItem{
			ProbeLabel:       ps.ProbeLabel,
			DestIPText:       ps.DestIPText,
			MatchedCIDR:      ps.MatchedCIDR,
			NextHop:          ps.NextHop,
			MatchedPrefixLen: ps.MatchedPrefixLen,
			BitTestsExecuted: ps.BitTestsExecuted,
			ClampedDepthPct:  ps.ClampedDepthPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.PatriciaTrieProofRecord{
		ProofID:                    rep.ProofID + "_" + genID("pt")[3:9],
		OrgID:                      org.OrgID,
		ServerID:                   serverID,
		TableName:                  rep.TableName,
		Preset:                     rep.Preset,
		RoutesCount:                rep.RoutesCount,
		InternalBranchNodes:        rep.InternalBranchNodes,
		MaxCritBitDepth:            rep.MaxCritBitDepth,
		MaxAllowedDepth40:          rep.MaxAllowedDepth40,
		RadixSplitOps:              rep.RadixSplitOps,
		MaxSplitOpsCap:             rep.MaxSplitOpsCap,
		ProbesEvaluated:            rep.ProbesEvaluated,
		AvgProbeBitTests:           rep.AvgProbeBitTests,
		SplitUtilizationPct:        rep.SplitUtilizationPct,
		ClampedSplitRingPct:        rep.ClampedSplitRingPct,
		StrictCritBitMonotoneOK:    rep.StrictCritBitMonotoneOK,
		ZeroUnaryBranchNodesOK:     rep.ZeroUnaryBranchNodesOK,
		LinearOracleLPMAgreementOK: rep.LinearOracleLPMAgreementOK,
		AssuranceScorePct:          rep.AssuranceScorePct,
		HostAgentVerified:          hostVerified,
		Diagnostic:                 rep.Diagnostic,
		ProbeStats:                 probes,
		Verdict:                    rep.Verdict,
		GatePatriciaSafe:           rep.GatePatriciaSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		CertifiedBy:                actor.Email,
		CertifiedAt:                time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.PatriciaTrieProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TablePatriciaTrieProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.PatriciaTrieProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GatePatriciaSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "patriciatrie", rec.ProofID, "patriciatrie.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgPatriciaTrieProofs lists PATRICIA crit-bit proofs newest-first.
func (s *Service) ListOrgPatriciaTrieProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.PatriciaTrieProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "patriciatrie.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.PatriciaTrieProofRecord](ctx, s.Core.DB, domain.TablePatriciaTrieProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3: Bayer-McCreight Linked-Leaf B+ Tree Range Index (/observability)
// ============================================================================

// RunBPlusTreeInput configures a B+ Tree linked-leaf telemetry range scan.
type RunBPlusTreeInput struct {
	OrgID     string `json:"org_id"`
	IndexName string `json:"index_name"`
	Preset    string `json:"preset"`
}

// RunOrgBPlusTreeScan executes a Bayer-McCreight linked-leaf B+ Tree range scan.
func (s *Service) RunOrgBPlusTreeScan(ctx context.Context, actor *domain.User, in RunBPlusTreeInput) (domain.BPlusTreeScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "bplustree.scan")
	if err != nil {
		return domain.BPlusTreeScanRecord{}, err
	}

	spec := bplustree.PresetBPlusSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.IndexName))
	rep, err := bplustree.ScanBPlusTree(spec)
	if err != nil {
		return domain.BPlusTreeScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	qStats := make([]domain.BPlusQueryRecordItem, len(rep.QueryStats))
	for i, qs := range rep.QueryStats {
		qStats[i] = domain.BPlusQueryRecordItem{
			WindowID:           qs.WindowID,
			LoKey:              qs.LoKey,
			HiKey:              qs.HiKey,
			RecordsMatched:     qs.RecordsMatched,
			WarnMatched:        qs.WarnMatched,
			CriticalMatched:    qs.CriticalMatched,
			LeavesVisited:      qs.LeavesVisited,
			TotalLeaves:        qs.TotalLeaves,
			LeafSelectivityPct: qs.LeafSelectivityPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.BPlusTreeScanRecord{
		ScanID:                 rep.ScanID + "_" + genID("bp")[3:9],
		OrgID:                  org.OrgID,
		IndexName:              rep.IndexName,
		Preset:                 rep.Preset,
		RecordsInserted:        rep.RecordsInserted,
		OrderMaxKeys:           rep.OrderMaxKeys,
		TreeHeight:             rep.TreeHeight,
		InternalNodesCount:     rep.InternalNodesCount,
		LeafNodesCount:         rep.LeafNodesCount,
		LeafSplitsCount:        rep.LeafSplitsCount,
		InternalSplitsCount:    rep.InternalSplitsCount,
		QueriesExecuted:        rep.QueriesExecuted,
		TotalRangeMatches:      rep.TotalRangeMatches,
		WarnRangeHits:          rep.WarnRangeHits,
		CriticalRangeHits:      rep.CriticalRangeHits,
		WeightedAnomalyScore:   rep.WeightedAnomalyScore,
		AnomalyScoreCap:        rep.AnomalyScoreCap,
		ScoreUtilizationPct:    rep.ScoreUtilizationPct,
		ClampedScoreRingPct:    rep.ClampedScoreRingPct,
		UniformLeafDepthOK:     rep.UniformLeafDepthOK,
		NodeOccupancyBoundsOK:  rep.NodeOccupancyBoundsOK,
		LinkedLeafRangeExactOK: rep.LinkedLeafRangeExactOK,
		HealthScorePct:         rep.HealthScorePct,
		Diagnostic:             rep.Diagnostic,
		QueryStats:             qStats,
		Verdict:                rep.Verdict,
		GateBPlusSafe:          rep.GateBPlusSafe,
		ProofDigestSHA256:      rep.ProofDigestSHA256,
		ProofHeadHex:           headHex,
		ProofTailHex:           tailHex,
		ScannedBy:              actor.Email,
		ScannedAt:              time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.BPlusTreeScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBPlusTreeScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.BPlusTreeScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateBPlusSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "bplustree", rec.ScanID, "bplustree.scan", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgBPlusTreeScans lists linked-leaf B+ Tree range scans newest-first.
func (s *Service) ListOrgBPlusTreeScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.BPlusTreeScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "bplustree.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BPlusTreeScanRecord](ctx, s.Core.DB, domain.TableBPlusTreeScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4: Takahasi-Mori Double-Exponential (Tanh-Sinh) Quadrature (/billing)
// ============================================================================

// RunTanhSinhInput configures a Takahasi-Mori double-exponential SLA settlement run.
type RunTanhSinhInput struct {
	OrgID          string `json:"org_id"`
	IntegratorName string `json:"integrator_name"`
	Preset         string `json:"preset"`
}

// RunOrgTanhSinhSolve executes nested Takahasi-Mori double-exponential SLA settlement.
func (s *Service) RunOrgTanhSinhSolve(ctx context.Context, actor *domain.User, in RunTanhSinhInput) (domain.TanhSinhPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "tanhsinh.solve")
	if err != nil {
		return domain.TanhSinhPlanRecord{}, err
	}

	spec := tanhsinh.PresetTanhSinhSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.IntegratorName))
	rep, err := tanhsinh.SolveTanhSinh(spec)
	if err != nil {
		return domain.TanhSinhPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	pools := make([]domain.TanhSinhPoolRecordItem, len(rep.PoolResults))
	for i, pl := range rep.PoolResults {
		pools[i] = domain.TanhSinhPoolRecordItem{
			PoolName:             pl.PoolName,
			IntegratedUsageUnits: pl.IntegratedUsageUnits,
			SettledSpendUSD:      pl.SettledSpendUSD,
			EmbeddedH2HEstErr:    pl.EmbeddedH2HEstErr,
			AnalyticAbsError:     pl.AnalyticAbsError,
			PanelsAccepted:       pl.PanelsAccepted,
			NestedTSEvals:        pl.NestedTSEvals,
			UniformMidpointEvals: pl.UniformMidpointEvals,
			ClampedSpendSharePct: pl.ClampedSpendSharePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.TanhSinhPlanRecord{
		PlanID:                     rep.PlanID + "_" + genID("ts")[3:9],
		OrgID:                      org.OrgID,
		IntegratorName:             rep.IntegratorName,
		Preset:                     rep.Preset,
		PoolsCount:                 rep.PoolsCount,
		HorizonHoursT:              rep.HorizonHoursT,
		FineStepH:                  rep.FineStepH,
		TotalNestedTSEvals:         rep.TotalNestedTSEvals,
		UnsharedSeparatePairEvals:  rep.UnsharedSeparatePairEvals,
		TotalUniformMidpointEvals:  rep.TotalUniformMidpointEvals,
		SavedEvalsVsUniform:        rep.SavedEvalsVsUniform,
		TotalPanelsAccepted:        rep.TotalPanelsAccepted,
		TotalSettledSpendUSD:       rep.TotalSettledSpendUSD,
		WindowBudgetCapUSD:         rep.WindowBudgetCapUSD,
		MaxAnalyticAbsError:        rep.MaxAnalyticAbsError,
		SpendUtilizationPct:        rep.SpendUtilizationPct,
		ClampedSpendRingPct:        rep.ClampedSpendRingPct,
		EndpointSingularityExactOK: rep.EndpointSingularityExactOK,
		AnalyticTariffExactOK:      rep.AnalyticTariffExactOK,
		NestedLevelReuseOK:         rep.NestedLevelReuseOK,
		AssuranceScorePct:          rep.AssuranceScorePct,
		Diagnostic:                 rep.Diagnostic,
		PoolResults:                pools,
		Verdict:                    rep.Verdict,
		GateTanhSinhSafe:           rep.GateTanhSinhSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		SolvedBy:                   actor.Email,
		SolvedAt:                   time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.TanhSinhPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableTanhSinhPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.TanhSinhPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateTanhSinhSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "tanhsinh", rec.PlanID, "tanhsinh.solve", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgTanhSinhPlans lists Takahasi-Mori double-exponential SLA plans newest-first.
func (s *Service) ListOrgTanhSinhPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.TanhSinhPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "tanhsinh.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.TanhSinhPlanRecord](ctx, s.Core.DB, domain.TableTanhSinhPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
