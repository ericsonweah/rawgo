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
	"github.com/ericsonweah/rawgo/primitives/boyermoore"
	"github.com/ericsonweah/rawgo/primitives/kmp"
	"github.com/ericsonweah/rawgo/primitives/romberg"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/treap"
)

// ============================================================================
// Pillar 1: Knuth-Morris-Pratt O(N+M) Prefix-Border Certifier (/servers + HostAgent)
// ============================================================================

// RunKMPInput configures a Knuth-Morris-Pratt prefix-border certification run.
type RunKMPInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgKMPCertify executes KMP prefix-border stream certification co-verified on HostAgent.
func (s *Service) RunOrgKMPCertify(ctx context.Context, actor *domain.User, in RunKMPInput) (domain.KMPProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "kmp.certify")
	if err != nil {
		return domain.KMPProofRecord{}, err
	}

	spec := kmp.PresetKMPSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	var rep *kmp.KMPReport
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
			var hResp agent.CertifyHostKMPResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostKMP", agent.CertifyHostKMPReq{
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
		localRep, kErr := kmp.CertifyKMP(spec)
		if kErr != nil {
			return domain.KMPProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, kErr)
		}
		rep = localRep
	}

	matches := make([]domain.KMPMatchRecordItem, len(rep.Matches))
	for i, m := range rep.Matches {
		matches[i] = domain.KMPMatchRecordItem{
			HitIndex:         m.HitIndex,
			RuleID:           m.RuleID,
			Pattern:          m.Pattern,
			Role:             m.Role,
			StartByteOffset:  m.StartByteOffset,
			EndByteOffset:    m.EndByteOffset,
			MaxBorderPi:      m.MaxBorderPi,
			ClampedOffsetPct: m.ClampedOffsetPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.KMPProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("km")[3:9],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		ScannerName:               rep.ScannerName,
		Preset:                    rep.Preset,
		SignaturesCount:           rep.SignaturesCount,
		TotalPatternBytesM:        rep.TotalPatternBytesM,
		StreamBytesN:              rep.StreamBytesN,
		MaxPrefixBorderPi:         rep.MaxPrefixBorderPi,
		TotalPrepComparisons:      rep.TotalPrepComparisons,
		TotalScanComparisons:      rep.TotalScanComparisons,
		BorderFallbackShifts:      rep.BorderFallbackShifts,
		MaxRuleComparisonsPerByte: rep.MaxRuleComparisonsPerByte,
		TotalMatchesCount:         rep.TotalMatchesCount,
		FallbackWarnMatches:       rep.FallbackWarnMatches,
		CriticalDesyncMatches:     rep.CriticalDesyncMatches,
		WeightedPenaltyScore:      rep.WeightedPenaltyScore,
		PenaltyCap:                rep.PenaltyCap,
		PenaltyUtilizationPct:     rep.PenaltyUtilizationPct,
		ClampedPenaltyRingPct:     rep.ClampedPenaltyRingPct,
		BorderMaximalityVerified:  rep.BorderMaximalityVerified,
		LinearTwoNBoundVerified:   rep.LinearTwoNBoundVerified,
		NaiveSubstringAgreementOK: rep.NaiveSubstringAgreementOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		Matches:                   matches,
		Verdict:                   rep.Verdict,
		GateKMPSafe:               rep.GateKMPSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		CertifiedBy:               actor.Email,
		CertifiedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.KMPProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableKMPProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.KMPProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateKMPSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "kmp", rec.ProofID, "kmp.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgKMPProofs lists KMP prefix-border proofs newest-first.
func (s *Service) ListOrgKMPProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.KMPProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "kmp.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.KMPProofRecord](ctx, s.Core.DB, domain.TableKMPProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2: Seidel-Aragon Randomized Treap Flow Table (/networking + HostAgent)
// ============================================================================

// RunTreapInput configures a Seidel-Aragon Treap certification run.
type RunTreapInput struct {
	OrgID     string `json:"org_id"`
	ServerID  string `json:"server_id,omitempty"`
	TableName string `json:"table_name"`
	Preset    string `json:"preset"`
}

// RunOrgTreapCertify executes Seidel-Aragon Treap certification co-verified on HostAgent.
func (s *Service) RunOrgTreapCertify(ctx context.Context, actor *domain.User, in RunTreapInput) (domain.TreapProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "treap.certify")
	if err != nil {
		return domain.TreapProofRecord{}, err
	}

	spec := treap.PresetTreapSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TableName))
	var rep *treap.TreapReport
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
			var hResp agent.CertifyHostTreapResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostTreap", agent.CertifyHostTreapReq{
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
		localRep, tErr := treap.CertifyTreap(spec)
		if tErr != nil {
			return domain.TreapProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, tErr)
		}
		rep = localRep
	}

	nodes := make([]domain.TreapNodeRecordItem, len(rep.TopNodes))
	for i, nd := range rep.TopNodes {
		nodes[i] = domain.TreapNodeRecordItem{
			FlowKey:           nd.FlowKey,
			FlowLabel:         nd.FlowLabel,
			PriorityHex:       nd.PriorityHex,
			NodeDepth:         nd.NodeDepth,
			SubtreeSize:       nd.SubtreeSize,
			ClampedBalancePct: nd.ClampedBalancePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.TreapProofRecord{
		ProofID:                rep.ProofID + "_" + genID("tp")[3:9],
		OrgID:                  org.OrgID,
		ServerID:               serverID,
		TableName:              rep.TableName,
		Preset:                 rep.Preset,
		NodesCount:             rep.NodesCount,
		SplitCallsCount:        rep.SplitCallsCount,
		MergeCallsCount:        rep.MergeCallsCount,
		FinalTreeHeight:        rep.FinalTreeHeight,
		MaxTreeHeightCap:       rep.MaxTreeHeightCap,
		IdealLog2Height:        rep.IdealLog2Height,
		AvgProbeComparisons:    rep.AvgProbeComparisons,
		HeightUtilizationPct:   rep.HeightUtilizationPct,
		ClampedHeightRingPct:   rep.ClampedHeightRingPct,
		BSTAndHeapInvariantOK:  rep.BSTAndHeapInvariantOK,
		OrderCanonicalVerified: rep.OrderCanonicalVerified,
		SplitMergeRoundTripOK:  rep.SplitMergeRoundTripOK,
		AssuranceScorePct:      rep.AssuranceScorePct,
		HostAgentVerified:      hostVerified,
		Diagnostic:             rep.Diagnostic,
		TopNodes:               nodes,
		Verdict:                rep.Verdict,
		GateTreapSafe:          rep.GateTreapSafe,
		ProofDigestSHA256:      rep.ProofDigestSHA256,
		ProofHeadHex:           headHex,
		ProofTailHex:           tailHex,
		CertifiedBy:            actor.Email,
		CertifiedAt:            time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.TreapProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableTreapProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.TreapProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateTreapSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "treap", rec.ProofID, "treap.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgTreapProofs lists Seidel-Aragon Treap proofs newest-first.
func (s *Service) ListOrgTreapProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.TreapProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "treap.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.TreapProofRecord](ctx, s.Core.DB, domain.TableTreapProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3: Boyer-Moore Sublinear Bad-Char & Good-Suffix Scanner (/observability)
// ============================================================================

// RunBoyerMooreInput configures a Boyer-Moore sublinear anomaly scan.
type RunBoyerMooreInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgBoyerMooreScan executes a Boyer-Moore sublinear payload anomaly scan.
func (s *Service) RunOrgBoyerMooreScan(ctx context.Context, actor *domain.User, in RunBoyerMooreInput) (domain.BoyerMooreScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "boyermoore.scan")
	if err != nil {
		return domain.BoyerMooreScanRecord{}, err
	}

	spec := boyermoore.PresetBoyerMooreSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := boyermoore.ScanBoyerMoore(spec)
	if err != nil {
		return domain.BoyerMooreScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	rules := make([]domain.BoyerMooreRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		rules[i] = domain.BoyerMooreRuleRecordItem{
			SigID:                rs.SigID,
			Pattern:              rs.Pattern,
			Severity:             rs.Severity,
			MatchesFound:         rs.MatchesFound,
			CharInspections:      rs.CharInspections,
			BadCharWins:          rs.BadCharWins,
			GoodSuffixWins:       rs.GoodSuffixWins,
			SublinearSkippedPct:  rs.SublinearSkippedPct,
			ClampedEfficiencyPct: rs.ClampedEfficiencyPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.BoyerMooreScanRecord{
		ScanID:                 rep.ScanID + "_" + genID("bm")[3:9],
		OrgID:                  org.OrgID,
		ScannerName:            rep.ScannerName,
		Preset:                 rep.Preset,
		SignaturesCount:        rep.SignaturesCount,
		PayloadBytesN:          rep.PayloadBytesN,
		TotalCharInspections:   rep.TotalCharInspections,
		NaiveBaselineBytes:     rep.NaiveBaselineBytes,
		SublinearSkippedBytes:  rep.SublinearSkippedBytes,
		SublinearSkipRatioPct:  rep.SublinearSkipRatioPct,
		BadCharShiftWins:       rep.BadCharShiftWins,
		GoodSuffixShiftWins:    rep.GoodSuffixShiftWins,
		TotalMatchesFound:      rep.TotalMatchesFound,
		WarnMatchesCount:       rep.WarnMatchesCount,
		CriticalMatchesCount:   rep.CriticalMatchesCount,
		WeightedAnomalyScore:   rep.WeightedAnomalyScore,
		AnomalyScoreCap:        rep.AnomalyScoreCap,
		ScoreUtilizationPct:    rep.ScoreUtilizationPct,
		ClampedScoreRingPct:    rep.ClampedScoreRingPct,
		SublinearSkipVerified:  rep.SublinearSkipVerified,
		NaiveOracleAgreementOK: rep.NaiveOracleAgreementOK,
		HealthScorePct:         rep.HealthScorePct,
		Diagnostic:             rep.Diagnostic,
		RuleStats:              rules,
		Verdict:                rep.Verdict,
		GateBoyerMooreSafe:     rep.GateBoyerMooreSafe,
		ProofDigestSHA256:      rep.ProofDigestSHA256,
		ProofHeadHex:           headHex,
		ProofTailHex:           tailHex,
		ScannedBy:              actor.Email,
		ScannedAt:              time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.BoyerMooreScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBoyerMooreScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.BoyerMooreScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateBoyerMooreSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "boyermoore", rec.ScanID, "boyermoore.scan", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgBoyerMooreScans lists Boyer-Moore sublinear scans newest-first.
func (s *Service) ListOrgBoyerMooreScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.BoyerMooreScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "boyermoore.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BoyerMooreScanRecord](ctx, s.Core.DB, domain.TableBoyerMooreScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4: Romberg Neville-Richardson Tableau SLA Integrator (/billing)
// ============================================================================

// RunRombergInput configures a Romberg Richardson-tableau SLA integration run.
type RunRombergInput struct {
	OrgID          string `json:"org_id"`
	IntegratorName string `json:"integrator_name"`
	Preset         string `json:"preset"`
}

// RunOrgRombergSolve executes Romberg Neville-Richardson SLA usage billing settlement.
func (s *Service) RunOrgRombergSolve(ctx context.Context, actor *domain.User, in RunRombergInput) (domain.RombergPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "romberg.solve")
	if err != nil {
		return domain.RombergPlanRecord{}, err
	}

	spec := romberg.PresetRombergSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.IntegratorName))
	rep, err := romberg.SolveRombergTariff(spec)
	if err != nil {
		return domain.RombergPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	pools := make([]domain.RombergPoolRecordItem, len(rep.PoolResults))
	for i, pl := range rep.PoolResults {
		pools[i] = domain.RombergPoolRecordItem{
			PoolName:             pl.PoolName,
			IntegratedUsageUnits: pl.IntegratedUsageUnits,
			SettledSpendUSD:      pl.SettledSpendUSD,
			AnalyticAbsError:     pl.AnalyticAbsError,
			RombergOrder2M:       pl.RombergOrder2M,
			RombergFuncEvals:     pl.RombergFuncEvals,
			RawTrapezoidEvals:    pl.RawTrapezoidEvals,
			ClampedSpendSharePct: pl.ClampedSpendSharePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.RombergPlanRecord{
		PlanID:                   rep.PlanID + "_" + genID("rm")[3:9],
		OrgID:                    org.OrgID,
		IntegratorName:           rep.IntegratorName,
		Preset:                   rep.Preset,
		PoolsCount:               rep.PoolsCount,
		HorizonHoursT:            rep.HorizonHoursT,
		TotalRombergEvals:        rep.TotalRombergEvals,
		TotalRawTrapezoidEvals:   rep.TotalRawTrapezoidEvals,
		SavedEvalsVsTrapezoid:    rep.SavedEvalsVsTrapezoid,
		MaxExtrapolationOrder2M:  rep.MaxExtrapolationOrder2M,
		TotalSettledSpendUSD:     rep.TotalSettledSpendUSD,
		WindowBudgetCapUSD:       rep.WindowBudgetCapUSD,
		MaxAnalyticAbsError:      rep.MaxAnalyticAbsError,
		SpendUtilizationPct:      rep.SpendUtilizationPct,
		ClampedSpendRingPct:      rep.ClampedSpendRingPct,
		AnalyticExactAgreementOK: rep.AnalyticExactAgreementOK,
		RichardsonGainVerified:   rep.RichardsonGainVerified,
		TableauConvergedOK:       rep.TableauConvergedOK,
		AssuranceScorePct:        rep.AssuranceScorePct,
		Diagnostic:               rep.Diagnostic,
		PoolResults:              pools,
		Verdict:                  rep.Verdict,
		GateRombergSafe:          rep.GateRombergSafe,
		ProofDigestSHA256:        rep.ProofDigestSHA256,
		ProofHeadHex:             headHex,
		ProofTailHex:             tailHex,
		SolvedBy:                 actor.Email,
		SolvedAt:                 time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.RombergPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableRombergPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.RombergPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateRombergSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "romberg", rec.PlanID, "romberg.solve", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgRombergPlans lists Romberg Neville-Richardson SLA settlement plans newest-first.
func (s *Service) ListOrgRombergPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.RombergPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "romberg.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.RombergPlanRecord](ctx, s.Core.DB, domain.TableRombergPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
