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
	"github.com/ericsonweah/rawgo/primitives/crochemoreperrin"
	"github.com/ericsonweah/rawgo/primitives/eulertourtree"
	"github.com/ericsonweah/rawgo/primitives/gausshermite"
	"github.com/ericsonweah/rawgo/primitives/manbermyers"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1 (480th Milestone): Crochemore-Perrin Two-Way Certifier (/servers + HostAgent)
// ============================================================================

// RunCrochemorePerrinInput configures a Crochemore-Perrin Two-Way stream certification run.
type RunCrochemorePerrinInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgCrochemorePerrinCertify executes Crochemore-Perrin Two-Way certification co-verified on HostAgent.
func (s *Service) RunOrgCrochemorePerrinCertify(ctx context.Context, actor *domain.User, in RunCrochemorePerrinInput) (domain.CrochemorePerrinProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "crochemoreperrin.certify")
	if err != nil {
		return domain.CrochemorePerrinProofRecord{}, err
	}

	spec := crochemoreperrin.PresetCrochemorePerrinSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	var rep *crochemoreperrin.CrochemorePerrinReport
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
			var hResp agent.CertifyHostCrochemorePerrinResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostCrochemorePerrin", agent.CertifyHostCrochemorePerrinReq{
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
		localRep, cErr := crochemoreperrin.CertifyCrochemorePerrin(spec)
		if cErr != nil {
			return domain.CrochemorePerrinProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	stats := make([]domain.CrochemorePerrinRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		stats[i] = domain.CrochemorePerrinRuleRecordItem{
			SigID:              rs.SigID,
			Pattern:            rs.Pattern,
			PatternLenM:        rs.PatternLenM,
			CriticalCutIndex:   rs.CriticalCutIndex,
			LocalPeriodR:       rs.LocalPeriodR,
			GlobalPeriodP:      rs.GlobalPeriodP,
			PeriodicLeftCase:   rs.PeriodicLeftCase,
			Severity:           rs.Severity,
			MatchesFound:       rs.MatchesFound,
			CharComparisons:    rs.CharComparisons,
			TwoWayLinearCap2N:  rs.TwoWayLinearCap2N,
			CompsPerByteRatio:  rs.CompsPerByteRatio,
			ClampedHeadroomPct: rs.ClampedHeadroomPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.CrochemorePerrinProofRecord{
		ProofID:                    rep.ProofID + "_" + genID("cp")[3:9],
		OrgID:                      org.OrgID,
		ServerID:                   serverID,
		ScannerName:                rep.ScannerName,
		Preset:                     rep.Preset,
		SignaturesCount:            rep.SignaturesCount,
		StreamBytesN:               rep.StreamBytesN,
		PeriodicSignaturesCount:    rep.PeriodicSignaturesCount,
		NonPeriodicSignaturesCount: rep.NonPeriodicSignaturesCount,
		AuxWorkingWordsPerRule:     rep.AuxWorkingWordsPerRule,
		TotalCharComparisons:       rep.TotalCharComparisons,
		TotalTwoWayLinearCap:       rep.TotalTwoWayLinearCap,
		SavedAuxTableBytesVsKMP:    rep.SavedAuxTableBytesVsKMP,
		TotalMatchesFound:          rep.TotalMatchesFound,
		ShiftWarnMatches:           rep.ShiftWarnMatches,
		CriticalBreachMatches:      rep.CriticalBreachMatches,
		WeightedRiskScore:          rep.WeightedRiskScore,
		RiskCap:                    rep.RiskCap,
		RiskUtilizationPct:         rep.RiskUtilizationPct,
		ClampedRiskRingPct:         rep.ClampedRiskRingPct,
		CriticalFactTheoremOK:      rep.CriticalFactTheoremOK,
		LinearTwoNBoundOK:          rep.LinearTwoNBoundOK,
		NaiveOracleAgreementOK:     rep.NaiveOracleAgreementOK,
		AssuranceScorePct:          rep.AssuranceScorePct,
		HostAgentVerified:          hostVerified,
		Diagnostic:                 rep.Diagnostic,
		RuleStats:                  stats,
		Verdict:                    rep.Verdict,
		GateCrochemorePerrinSafe:   rep.GateCrochemorePerrinSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		CertifiedBy:                actor.Email,
		CertifiedAt:                time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.CrochemorePerrinProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableCrochemorePerrinProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.CrochemorePerrinProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateCrochemorePerrinSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "crochemoreperrin", rec.ProofID, "crochemoreperrin.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgCrochemorePerrinProofs lists Crochemore-Perrin Two-Way proofs newest-first.
func (s *Service) ListOrgCrochemorePerrinProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.CrochemorePerrinProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "crochemoreperrin.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.CrochemorePerrinProofRecord](ctx, s.Core.DB, domain.TableCrochemorePerrinProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (481st): Henzinger-King Dynamic Euler-Tour Forest (/networking + HostAgent)
// ============================================================================

// RunEulerTourTreeInput configures a Henzinger-King Dynamic Euler-Tour certification run.
type RunEulerTourTreeInput struct {
	OrgID      string `json:"org_id"`
	ServerID   string `json:"server_id,omitempty"`
	ForestName string `json:"forest_name"`
	Preset     string `json:"preset"`
}

// RunOrgEulerTourTreeCertify executes Henzinger-King Euler-Tour certification co-verified on HostAgent.
func (s *Service) RunOrgEulerTourTreeCertify(ctx context.Context, actor *domain.User, in RunEulerTourTreeInput) (domain.EulerTourProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "eulertourtree.certify")
	if err != nil {
		return domain.EulerTourProofRecord{}, err
	}

	spec := eulertourtree.PresetEulerTourSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ForestName))
	var rep *eulertourtree.EulerTourReport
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
			var hResp agent.CertifyHostEulerTourTreeResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostEulerTourTree", agent.CertifyHostEulerTourTreeReq{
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
		localRep, eErr := eulertourtree.CertifyEulerTourTree(spec)
		if eErr != nil {
			return domain.EulerTourProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, eErr)
		}
		rep = localRep
	}

	audits := make([]domain.EulerTourComponentRecordItem, len(rep.ComponentAudits))
	for i, ca := range rep.ComponentAudits {
		audits[i] = domain.EulerTourComponentRecordItem{
			QueryLabel:           ca.QueryLabel,
			ConnectedUV:          ca.ConnectedUV,
			ComponentVerticesK:   ca.ComponentVerticesK,
			TourSequenceNodes3K2: ca.TourSequenceNodes3K2,
			SubtreeLoadSum:       ca.SubtreeLoadSum,
			SubtreePeakLoad:      ca.SubtreePeakLoad,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.EulerTourProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("et")[3:9],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		ForestName:                rep.ForestName,
		Preset:                    rep.Preset,
		VerticesCount:             rep.VerticesCount,
		DynamicLinksApplied:       rep.DynamicLinksApplied,
		DynamicCutsApplied:        rep.DynamicCutsApplied,
		LoadUpdatesApplied:        rep.LoadUpdatesApplied,
		ComponentQueriesVerified:  rep.ComponentQueriesVerified,
		TotalSplitJoinOps:         rep.TotalSplitJoinOps,
		TotalSplayRotations:       rep.TotalSplayRotations,
		MaxSplitJoinCap:           rep.MaxSplitJoinCap,
		ActiveComponentsCount:     rep.ActiveComponentsCount,
		SplitJoinUtilizationPct:   rep.SplitJoinUtilizationPct,
		ClampedChurnRingPct:       rep.ClampedChurnRingPct,
		TourLength3KMinus2OK:      rep.TourLength3KMinus2OK,
		SubtreeAggregateOracleOK:  rep.SubtreeAggregateOracleOK,
		AcyclicForestComponentsOK: rep.AcyclicForestComponentsOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		ComponentAudits:           audits,
		Verdict:                   rep.Verdict,
		GateEulerTourSafe:         rep.GateEulerTourSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		CertifiedBy:               actor.Email,
		CertifiedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.EulerTourProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableEulerTourProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.EulerTourProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateEulerTourSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "eulertourtree", rec.ProofID, "eulertourtree.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgEulerTourTreeProofs lists Henzinger-King Dynamic Euler-Tour proofs newest-first.
func (s *Service) ListOrgEulerTourTreeProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.EulerTourProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "eulertourtree.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.EulerTourProofRecord](ctx, s.Core.DB, domain.TableEulerTourProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (482nd): Manber-Myers Bucket-Promotion & LCP Scanner (/observability)
// ============================================================================

// RunManberMyersInput configures a Manber-Myers suffix-array & LCP-interval scan.
type RunManberMyersInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgManberMyersScan executes a Manber-Myers bucket-promotion & LCP-interval telemetry scan.
func (s *Service) RunOrgManberMyersScan(ctx context.Context, actor *domain.User, in RunManberMyersInput) (domain.ManberMyersScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "manbermyers.scan")
	if err != nil {
		return domain.ManberMyersScanRecord{}, err
	}

	spec := manbermyers.PresetManberMyersSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := manbermyers.ScanManberMyers(spec)
	if err != nil {
		return domain.ManberMyersScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	fStats := make([]domain.ManberMyersFactorRecordItem, len(rep.FactorStats))
	for i, fs := range rep.FactorStats {
		fStats[i] = domain.ManberMyersFactorRecordItem{
			FactorID:       fs.FactorID,
			Pattern:        fs.Pattern,
			Severity:       fs.Severity,
			Occurrences:    fs.Occurrences,
			SALoIndex:      fs.SALoIndex,
			SAHiIndex:      fs.SAHiIndex,
			FirstOffset:    fs.FirstOffset,
			LCPBinaryComps: fs.LCPBinaryComps,
			NaiveBinaryCap: fs.NaiveBinaryCap,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.ManberMyersScanRecord{
		ScanID:                    rep.ScanID + "_" + genID("mm")[3:9],
		OrgID:                     org.OrgID,
		ScannerName:               rep.ScannerName,
		Preset:                    rep.Preset,
		PayloadBytesN:             rep.PayloadBytesN,
		DoublingStagesCount:       rep.DoublingStagesCount,
		BucketPromotionsCount:     rep.BucketPromotionsCount,
		SingletonBucketsCount:     rep.SingletonBucketsCount,
		TotalFactorHits:           rep.TotalFactorHits,
		WarnFactorHits:            rep.WarnFactorHits,
		CriticalFactorHits:        rep.CriticalFactorHits,
		WeightedAnomalyScore:      rep.WeightedAnomalyScore,
		AnomalyScoreCap:           rep.AnomalyScoreCap,
		ScoreUtilizationPct:       rep.ScoreUtilizationPct,
		ClampedScoreRingPct:       rep.ClampedScoreRingPct,
		AllBucketsSingletonOK:     rep.AllBucketsSingletonOK,
		DirectSuffixOracleExactOK: rep.DirectSuffixOracleExactOK,
		LCPAccelIntervalExactOK:   rep.LCPAccelIntervalExactOK,
		HealthScorePct:            rep.HealthScorePct,
		Diagnostic:                rep.Diagnostic,
		FactorStats:               fStats,
		Verdict:                   rep.Verdict,
		GateManberMyersSafe:       rep.GateManberMyersSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		ScannedBy:                 actor.Email,
		ScannedAt:                 time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.ManberMyersScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableManberMyersScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.ManberMyersScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateManberMyersSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "manbermyers", rec.ScanID, "manbermyers.scan", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgManberMyersScans lists Manber-Myers suffix-array & LCP-interval scans newest-first.
func (s *Service) ListOrgManberMyersScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.ManberMyersScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "manbermyers.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ManberMyersScanRecord](ctx, s.Core.DB, domain.TableManberMyersScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (483rd): Golub-Welsch Gauss-Hermite Two-Sided Shock Quadrature (/billing)
// ============================================================================

// RunGaussHermiteInput configures a Gauss-Hermite two-sided shock SLA settlement run.
type RunGaussHermiteInput struct {
	OrgID          string `json:"org_id"`
	IntegratorName string `json:"integrator_name"`
	Preset         string `json:"preset"`
}

// RunOrgGaussHermiteSolve executes Golub-Welsch Gauss-Hermite two-sided shock SLA settlement.
func (s *Service) RunOrgGaussHermiteSolve(ctx context.Context, actor *domain.User, in RunGaussHermiteInput) (domain.GaussHermitePlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "gausshermite.solve")
	if err != nil {
		return domain.GaussHermitePlanRecord{}, err
	}

	spec := gausshermite.PresetGaussHermiteSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.IntegratorName))
	rep, err := gausshermite.SolveGaussHermite(spec)
	if err != nil {
		return domain.GaussHermitePlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	pools := make([]domain.GaussHermitePoolRecordItem, len(rep.PoolResults))
	for i, pl := range rep.PoolResults {
		pools[i] = domain.GaussHermitePoolRecordItem{
			PoolName:                  pl.PoolName,
			SigmaScale:                pl.SigmaScale,
			OrderN:                    pl.OrderN,
			ExpectedHourlyUSD:         pl.ExpectedHourlyUSD,
			SettledSpendUSD:           pl.SettledSpendUSD,
			HermiteAnalyticAbsErr:     pl.HermiteAnalyticAbsErr,
			TruncatedTrapSameNodesErr: pl.TruncatedTrapSameNodesErr,
			ClampedSpendSharePct:      pl.ClampedSpendSharePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.GaussHermitePlanRecord{
		PlanID:                        rep.PlanID + "_" + genID("gh")[3:9],
		OrgID:                         org.OrgID,
		IntegratorName:                rep.IntegratorName,
		Preset:                        rep.Preset,
		PoolsCount:                    rep.PoolsCount,
		TotalHermiteNodesEvals:        rep.TotalHermiteNodesEvals,
		FineTruncatedTrapNeededEvals:  rep.FineTruncatedTrapNeededEvals,
		SavedEvalsVsTruncatedTrap:     rep.SavedEvalsVsTruncatedTrap,
		TotalSettledSpendUSD:          rep.TotalSettledSpendUSD,
		WindowBudgetCapUSD:            rep.WindowBudgetCapUSD,
		MaxHermiteAnalyticAbsErr:      rep.MaxHermiteAnalyticAbsErr,
		MaxTruncatedTrapErr:           rep.MaxTruncatedTrapErr,
		SpendUtilizationPct:           rep.SpendUtilizationPct,
		ClampedSpendRingPct:           rep.ClampedSpendRingPct,
		MomentExact2NMinus1OK:         rep.MomentExact2NMinus1OK,
		SymmetricNodesWeightsSqrtPiOK: rep.SymmetricNodesWeightsSqrtPiOK,
		BeatsTruncatedGaussianTrapOK:  rep.BeatsTruncatedGaussianTrapOK,
		AssuranceScorePct:             rep.AssuranceScorePct,
		Diagnostic:                    rep.Diagnostic,
		PoolResults:                   pools,
		Verdict:                       rep.Verdict,
		GateGaussHermiteSafe:          rep.GateGaussHermiteSafe,
		ProofDigestSHA256:             rep.ProofDigestSHA256,
		ProofHeadHex:                  headHex,
		ProofTailHex:                  tailHex,
		SolvedBy:                      actor.Email,
		SolvedAt:                      time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.GaussHermitePlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableGaussHermitePlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.GaussHermitePlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateGaussHermiteSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "gausshermite", rec.PlanID, "gausshermite.solve", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgGaussHermitePlans lists Gauss-Hermite two-sided shock SLA plans newest-first.
func (s *Service) ListOrgGaussHermitePlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.GaussHermitePlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "gausshermite.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.GaussHermitePlanRecord](ctx, s.Core.DB, domain.TableGaussHermitePlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
