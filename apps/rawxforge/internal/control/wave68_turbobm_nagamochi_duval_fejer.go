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
	"github.com/ericsonweah/rawgo/primitives/duval"
	"github.com/ericsonweah/rawgo/primitives/fejer"
	"github.com/ericsonweah/rawgo/primitives/nagamochi"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/turbobm"
)

// ============================================================================
// Pillar 1 (492nd): Turbo-Boyer-Moore <= 2N Stream Certifier (/servers + HostAgent)
// ============================================================================

// RunTurboBMInput configures a Turbo-Boyer-Moore <= 2N certification run.
type RunTurboBMInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgTurboBMCertify executes Turbo-Boyer-Moore certification co-verified on HostAgent.
func (s *Service) RunOrgTurboBMCertify(ctx context.Context, actor *domain.User, in RunTurboBMInput) (domain.TurboBMProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "turbobm.certify")
	if err != nil {
		return domain.TurboBMProofRecord{}, err
	}

	spec := turbobm.PresetTurboBMSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	var rep *turbobm.TurboBMReport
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
			var hResp agent.CertifyHostTurboBMResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostTurboBM", agent.CertifyHostTurboBMReq{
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
		localRep, cErr := turbobm.CertifyTurboBM(spec)
		if cErr != nil {
			return domain.TurboBMProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	stats := make([]domain.TurboBMRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		stats[i] = domain.TurboBMRuleRecordItem{
			SigID:              rs.SigID,
			Pattern:            rs.Pattern,
			PatternLenM:        rs.PatternLenM,
			TurboJumpsCount:    rs.TurboJumpsCount,
			TurboShiftsCount:   rs.TurboShiftsCount,
			Severity:           rs.Severity,
			MatchesFound:       rs.MatchesFound,
			TextComparisons:    rs.TextComparisons,
			TwoNBoundCap:       rs.TwoNBoundCap,
			SavedNaiveComps:    rs.SavedNaiveComps,
			ComparisonsPerByte: rs.ComparisonsPerByte,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.TurboBMProofRecord{
		ProofID:                rep.ProofID + "_" + genID("tb")[3:9],
		OrgID:                  org.OrgID,
		ServerID:               serverID,
		ScannerName:            rep.ScannerName,
		Preset:                 rep.Preset,
		SignaturesCount:        rep.SignaturesCount,
		StreamBytesN:           rep.StreamBytesN,
		TotalTurboJumps:        rep.TotalTurboJumps,
		TotalTurboShifts:       rep.TotalTurboShifts,
		TotalTextComparisons:   rep.TotalTextComparisons,
		TotalTwoNBoundCap:      rep.TotalTwoNBoundCap,
		TotalNaiveWorstComps:   rep.TotalNaiveWorstComps,
		SavedVsNaiveComps:      rep.SavedVsNaiveComps,
		MaxComparisonsPerByte:  rep.MaxComparisonsPerByte,
		TotalMatchesFound:      rep.TotalMatchesFound,
		WarnMatchesCount:       rep.WarnMatchesCount,
		CriticalMatchesCount:   rep.CriticalMatchesCount,
		WeightedRiskScore:      rep.WeightedRiskScore,
		RiskCap:                rep.RiskCap,
		RiskUtilizationPct:     rep.RiskUtilizationPct,
		ClampedRiskRingPct:     rep.ClampedRiskRingPct,
		TwoNBoundVerifiedOK:    rep.TwoNBoundVerifiedOK,
		ConstantScanSpaceO1OK:  rep.ConstantScanSpaceO1OK,
		NaiveOracleAgreementOK: rep.NaiveOracleAgreementOK,
		AssuranceScorePct:      rep.AssuranceScorePct,
		HostAgentVerified:      hostVerified,
		Diagnostic:             rep.Diagnostic,
		RuleStats:              stats,
		Verdict:                rep.Verdict,
		GateTurboBMSafe:        rep.GateTurboBMSafe,
		ProofDigestSHA256:      rep.ProofDigestSHA256,
		ProofHeadHex:           headHex,
		ProofTailHex:           tailHex,
		CertifiedBy:            actor.Email,
		CertifiedAt:            time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.TurboBMProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableTurboBMProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.TurboBMProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateTurboBMSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "turbobm", rec.ProofID, "turbobm.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgTurboBMProofs lists Turbo-Boyer-Moore proofs newest-first.
func (s *Service) ListOrgTurboBMProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.TurboBMProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "turbobm.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.TurboBMProofRecord](ctx, s.Core.DB, domain.TableTurboBMProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (493rd): Nagamochi-Ibaraki Sparse k-Forest & Min-Cut (/networking + HostAgent)
// ============================================================================

// RunNagamochiInput configures a Nagamochi-Ibaraki sparse k-forest certification run.
type RunNagamochiInput struct {
	OrgID        string `json:"org_id"`
	ServerID     string `json:"server_id,omitempty"`
	TopologyName string `json:"topology_name"`
	Preset       string `json:"preset"`
}

// RunOrgNagamochiCertify executes Nagamochi-Ibaraki k-forest & MA min-cut certification co-verified on HostAgent.
func (s *Service) RunOrgNagamochiCertify(ctx context.Context, actor *domain.User, in RunNagamochiInput) (domain.NagamochiProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "nagamochi.certify")
	if err != nil {
		return domain.NagamochiProofRecord{}, err
	}

	spec := nagamochi.PresetNagamochiSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TopologyName))
	var rep *nagamochi.NagamochiReport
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
			var hResp agent.CertifyHostNagamochiResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostNagamochi", agent.CertifyHostNagamochiReq{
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
		localRep, nErr := nagamochi.CertifyNagamochi(spec)
		if nErr != nil {
			return domain.NagamochiProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, nErr)
		}
		rep = localRep
	}

	forests := make([]domain.NagamochiForestRecordItem, len(rep.Forests))
	for i, f := range rep.Forests {
		forests[i] = domain.NagamochiForestRecordItem{
			ForestIndex:    f.ForestIndex,
			EdgesCount:     f.EdgesCount,
			ComponentsCnt:  f.ComponentsCnt,
			AcyclicForest:  f.AcyclicForest,
			SampleEdgePath: f.SampleEdgePath,
		}
	}
	audits := make([]domain.NagamochiPairRecordItem, len(rep.PairAudits))
	for i, pa := range rep.PairAudits {
		audits[i] = domain.NagamochiPairRecordItem{
			PairLabel:      pa.PairLabel,
			FullGraphCut:   pa.FullGraphCut,
			SparsifierCut:  pa.SparsifierCut,
			PreservedUpToK: pa.PreservedUpToK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.NagamochiProofRecord{
		ProofID:                    rep.ProofID + "_" + genID("ng")[3:9],
		OrgID:                      org.OrgID,
		ServerID:                   serverID,
		TopologyName:               rep.TopologyName,
		Preset:                     rep.Preset,
		VerticesCount:              rep.VerticesCount,
		UnitMultiEdgesTotal:        rep.UnitMultiEdgesTotal,
		SparsifierEdgesKept:        rep.SparsifierEdgesKept,
		SparsifierBoundCap:         rep.SparsifierBoundCap,
		PrunedRedundantEdges:       rep.PrunedRedundantEdges,
		TargetK:                    rep.TargetK,
		GlobalMinCutLambda:         rep.GlobalMinCutLambda,
		MinCutPartitionLabels:      rep.MinCutPartitionLabels,
		SparsifierDiameterMS:       rep.SparsifierDiameterMS,
		MaxDiameterMSCap:           rep.MaxDiameterMSCap,
		RiskUtilizationPct:         rep.RiskUtilizationPct,
		ClampedRiskRingPct:         rep.ClampedRiskRingPct,
		ForestsAcyclicBoundOK:      rep.ForestsAcyclicBoundOK,
		SparsifierPreservesKCutsOK: rep.SparsifierPreservesKCutsOK,
		MaxFlowOracleExactMinCutOK: rep.MaxFlowOracleExactMinCutOK,
		AssuranceScorePct:          rep.AssuranceScorePct,
		HostAgentVerified:          hostVerified,
		Diagnostic:                 rep.Diagnostic,
		Forests:                    forests,
		PairAudits:                 audits,
		Verdict:                    rep.Verdict,
		GateNagamochiSafe:          rep.GateNagamochiSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		CertifiedBy:                actor.Email,
		CertifiedAt:                time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.NagamochiProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableNagamochiProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.NagamochiProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateNagamochiSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "nagamochi", rec.ProofID, "nagamochi.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgNagamochiProofs lists Nagamochi-Ibaraki proofs newest-first.
func (s *Service) ListOrgNagamochiProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.NagamochiProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "nagamochi.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.NagamochiProofRecord](ctx, s.Core.DB, domain.TableNagamochiProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (494th): Duval Chen-Fox-Lyndon & Minimal Cyclic Rotation (/observability)
// ============================================================================

// RunDuvalInput configures a Duval CFL factorization & cyclic rotation telemetry scan.
type RunDuvalInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgDuvalScan executes a Duval linear-time CFL Lyndon factorization & cyclic ring scan.
func (s *Service) RunOrgDuvalScan(ctx context.Context, actor *domain.User, in RunDuvalInput) (domain.DuvalScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "duval.scan")
	if err != nil {
		return domain.DuvalScanRecord{}, err
	}

	spec := duval.PresetDuvalSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := duval.ScanDuval(spec)
	if err != nil {
		return domain.DuvalScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	mStats := make([]domain.DuvalMotifRecordItem, len(rep.MotifStats))
	for i, ms := range rep.MotifStats {
		mStats[i] = domain.DuvalMotifRecordItem{
			MotifID:            ms.MotifID,
			Pattern:            ms.Pattern,
			Severity:           ms.Severity,
			Occurrences:        ms.Occurrences,
			FirstOffset:        ms.FirstOffset,
			EnclosingFactorIdx: ms.EnclosingFactorIdx,
			EnclosingFactorLen: ms.EnclosingFactorLen,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.DuvalScanRecord{
		ScanID:                      rep.ScanID + "_" + genID("dv")[3:9],
		OrgID:                       org.OrgID,
		ScannerName:                 rep.ScannerName,
		Preset:                      rep.Preset,
		PayloadBytesN:               rep.PayloadBytesN,
		LyndonFactorsCount:          rep.LyndonFactorsCount,
		MaxLyndonFactorLen:          rep.MaxLyndonFactorLen,
		CFLComparisonsCount:         rep.CFLComparisonsCount,
		TwoNComparisonCap:           rep.TwoNComparisonCap,
		CanonicalRotationStart:      rep.CanonicalRotationStart,
		CanonicalRotationPreview:    rep.CanonicalRotationPreview,
		TotalMotifHits:              rep.TotalMotifHits,
		WarnMotifHits:               rep.WarnMotifHits,
		CriticalMotifHits:           rep.CriticalMotifHits,
		WeightedAnomalyScore:        rep.WeightedAnomalyScore,
		AnomalyScoreCap:             rep.AnomalyScoreCap,
		ScoreUtilizationPct:         rep.ScoreUtilizationPct,
		ClampedScoreRingPct:         rep.ClampedScoreRingPct,
		CFLUniqueMonotoneLyndonOK:   rep.CFLUniqueMonotoneLyndonOK,
		TwoNLinearComparisonsOK:     rep.TwoNLinearComparisonsOK,
		CyclicRotationOracleExactOK: rep.CyclicRotationOracleExactOK,
		HealthScorePct:              rep.HealthScorePct,
		Diagnostic:                  rep.Diagnostic,
		MotifStats:                  mStats,
		Verdict:                     rep.Verdict,
		GateDuvalSafe:               rep.GateDuvalSafe,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		ProofHeadHex:                headHex,
		ProofTailHex:                tailHex,
		ScannedBy:                   actor.Email,
		ScannedAt:                   time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.DuvalScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableDuvalScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.DuvalScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateDuvalSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "duval", rec.ScanID, "duval.scan", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgDuvalScans lists Duval CFL scans newest-first.
func (s *Service) ListOrgDuvalScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.DuvalScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "duval.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.DuvalScanRecord](ctx, s.Core.DB, domain.TableDuvalScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (495th): Fejér First & Second Positive-Weight Quadrature (/billing)
// ============================================================================

// RunFejerInput configures a Fejér First/Second Kind SLA settlement run.
type RunFejerInput struct {
	OrgID          string `json:"org_id"`
	IntegratorName string `json:"integrator_name"`
	Preset         string `json:"preset"`
}

// RunOrgFejerSolve executes Fejér First/Second positive-weight open SLA settlement.
func (s *Service) RunOrgFejerSolve(ctx context.Context, actor *domain.User, in RunFejerInput) (domain.FejerPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "fejer.solve")
	if err != nil {
		return domain.FejerPlanRecord{}, err
	}

	spec := fejer.PresetFejerSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.IntegratorName))
	rep, err := fejer.SolveFejer(spec)
	if err != nil {
		return domain.FejerPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	pools := make([]domain.FejerPoolRecordItem, len(rep.PoolResults))
	for i, pl := range rep.PoolResults {
		pools[i] = domain.FejerPoolRecordItem{
			PoolName:                pl.PoolName,
			FejerKind:               pl.FejerKind,
			OrderN:                  pl.OrderN,
			ExpectedHourlyUSD:       pl.ExpectedHourlyUSD,
			SettledSpendUSD:         pl.SettledSpendUSD,
			FejerAnalyticAbsErr:     pl.FejerAnalyticAbsErr,
			MidpointSameNodesAbsErr: pl.MidpointSameNodesAbsErr,
			ClampedSpendSharePct:    pl.ClampedSpendSharePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.FejerPlanRecord{
		PlanID:                      rep.PlanID + "_" + genID("fj")[3:9],
		OrgID:                       org.OrgID,
		IntegratorName:              rep.IntegratorName,
		Preset:                      rep.Preset,
		PoolsCount:                  rep.PoolsCount,
		TotalFejerNodesEvals:        rep.TotalFejerNodesEvals,
		FineMidpointNeededEvals:     rep.FineMidpointNeededEvals,
		SavedEvalsVsMidpoint:        rep.SavedEvalsVsMidpoint,
		TotalSettledSpendUSD:        rep.TotalSettledSpendUSD,
		WindowBudgetCapUSD:          rep.WindowBudgetCapUSD,
		MaxFejerAnalyticAbsErr:      rep.MaxFejerAnalyticAbsErr,
		MaxMidpointSameNodesErr:     rep.MaxMidpointSameNodesErr,
		SpendUtilizationPct:         rep.SpendUtilizationPct,
		ClampedSpendRingPct:         rep.ClampedSpendRingPct,
		MomentExactDegreeNMinus1OK:  rep.MomentExactDegreeNMinus1OK,
		StrictlyPositiveOpenNodesOK: rep.StrictlyPositiveOpenNodesOK,
		BeatsUniformMidpointRuleOK:  rep.BeatsUniformMidpointRuleOK,
		AssuranceScorePct:           rep.AssuranceScorePct,
		Diagnostic:                  rep.Diagnostic,
		PoolResults:                 pools,
		Verdict:                     rep.Verdict,
		GateFejerSafe:               rep.GateFejerSafe,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		ProofHeadHex:                headHex,
		ProofTailHex:                tailHex,
		SolvedBy:                    actor.Email,
		SolvedAt:                    time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.FejerPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableFejerPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.FejerPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateFejerSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "fejer", rec.PlanID, "fejer.solve", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgFejerPlans lists Fejér plans newest-first.
func (s *Service) ListOrgFejerPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.FejerPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "fejer.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.FejerPlanRecord](ctx, s.Core.DB, domain.TableFejerPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
