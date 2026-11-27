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
	"github.com/ericsonweah/rawgo/primitives/booth"
	"github.com/ericsonweah/rawgo/primitives/fjs"
	"github.com/ericsonweah/rawgo/primitives/nagamochiibaraki"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/thiele"
)

// ============================================================================
// Pillar 1 (513th): Franek-Jennings-Smyth (2007) Hybrid Scanner (/servers + HostAgent)
// ============================================================================

// RunFJSInput configures an FJS (2007) Sunday+KMP certification run.
type RunFJSInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgFJSCertify executes FJS (2007) certification co-verified on HostAgent.
func (s *Service) RunOrgFJSCertify(ctx context.Context, actor *domain.User, in RunFJSInput) (domain.FJSProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "fjs.certify")
	if err != nil {
		return domain.FJSProofRecord{}, err
	}

	spec := fjs.PresetFJSSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	var rep *fjs.FJSReport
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
			var hResp agent.CertifyHostFJSResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostFJS", agent.CertifyHostFJSReq{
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
		localRep, cErr := fjs.CertifyFJS(spec)
		if cErr != nil {
			return domain.FJSProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	stats := make([]domain.FJSRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		stats[i] = domain.FJSRuleRecordItem{
			SigID:             rs.SigID,
			Pattern:           rs.Pattern,
			PatternLenM:       rs.PatternLenM,
			Severity:          rs.Severity,
			SundayPhaseShifts: rs.SundayPhaseShifts,
			KMPPhaseShifts:    rs.KMPPhaseShifts,
			FullMPlusOneJumps: rs.FullMPlusOneJumps,
			MeanStrideLength:  rs.MeanStrideLength,
			MatchesFound:      rs.MatchesFound,
			ByteComparisons:   rs.ByteComparisons,
			LinearBound3NOK:   rs.LinearBound3NOK,
			NaiveWorstComps:   rs.NaiveWorstComps,
			SavedVsNaiveComps: rs.SavedVsNaiveComps,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.FJSProofRecord{
		ProofID:                 rep.ProofID + "_" + genID("fjs")[4:10],
		OrgID:                   org.OrgID,
		ServerID:                serverID,
		PrimitiveOrdinal:        rep.PrimitiveOrdinal,
		ScannerName:             rep.ScannerName,
		Preset:                  rep.Preset,
		SignaturesCount:         rep.SignaturesCount,
		StreamBytesN:            rep.StreamBytesN,
		TotalSundayShifts:       rep.TotalSundayShifts,
		TotalKMPShifts:          rep.TotalKMPShifts,
		TotalMPlusOneJumps:      rep.TotalMPlusOneJumps,
		OverallMeanStrideLength: rep.OverallMeanStrideLength,
		TotalByteComparisons:    rep.TotalByteComparisons,
		TotalNaiveWorstComps:    rep.TotalNaiveWorstComps,
		SavedVsNaiveComps:       rep.SavedVsNaiveComps,
		MeanComparisonsPerByte:  rep.MeanComparisonsPerByte,
		TotalMatchesFound:       rep.TotalMatchesFound,
		WarnMatchesCount:        rep.WarnMatchesCount,
		CriticalMatchesCount:    rep.CriticalMatchesCount,
		WeightedRiskScore:       rep.WeightedRiskScore,
		RiskCap:                 rep.RiskCap,
		RiskUtilizationPct:      rep.RiskUtilizationPct,
		ClampedRiskRingPct:      rep.ClampedRiskRingPct,
		SundayDeltaBoundsOK:     rep.SundayDeltaBoundsOK,
		StrongKMPBetaValidOK:    rep.StrongKMPBetaValidOK,
		LinearWorstCase3NOK:     rep.LinearWorstCase3NOK,
		BruteForceOracleExactOK: rep.BruteForceOracleExactOK,
		AssuranceScorePct:       rep.AssuranceScorePct,
		HostAgentVerified:       hostVerified,
		Diagnostic:              rep.Diagnostic,
		RuleStats:               stats,
		Verdict:                 rep.Verdict,
		GateFJSSafe:             rep.GateFJSSafe,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		CertifiedBy:             actor.Email,
		CertifiedAt:             time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableFJSProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.FJSProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "fjs_proof", rec.ProofID, "fjs.certify", "allow",
		fmt.Sprintf("FJS(2007) %s (%s) verdict=%s comps=%d stride=%.2f host_agent=%v",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalByteComparisons, rec.OverallMeanStrideLength, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgFJSProofs lists Franek-Jennings-Smyth (2007) proofs newest-first.
func (s *Service) ListOrgFJSProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.FJSProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "fjs.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.FJSProofRecord](ctx, s.Core.DB, domain.TableFJSProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (514th): Nagamochi-Ibaraki (1992) MA Global Min-Cut (/networking + HostAgent)
// ============================================================================

// RunNagamochiIbarakiInput configures a Nagamochi-Ibaraki (1992) MA global min-cut certification run.
type RunNagamochiIbarakiInput struct {
	OrgID        string `json:"org_id"`
	ServerID     string `json:"server_id,omitempty"`
	TopologyName string `json:"topology_name"`
	Preset       string `json:"preset"`
}

// RunOrgNagamochiIbarakiCertify executes Nagamochi-Ibaraki (1992) certification co-verified on HostAgent.
func (s *Service) RunOrgNagamochiIbarakiCertify(ctx context.Context, actor *domain.User, in RunNagamochiIbarakiInput) (domain.NagamochiIbarakiProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "nagamochi.certify")
	if err != nil {
		return domain.NagamochiIbarakiProofRecord{}, err
	}

	spec := nagamochiibaraki.PresetNagamochiIbarakiSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TopologyName))
	var rep *nagamochiibaraki.NagamochiIbarakiReport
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
			var hResp agent.CertifyHostNagamochiIbarakiResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostNagamochiIbaraki", agent.CertifyHostNagamochiIbarakiReq{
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
		localRep, cErr := nagamochiibaraki.CertifyNagamochiIbaraki(spec)
		if cErr != nil {
			return domain.NagamochiIbarakiProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	edges := make([]domain.NagamochiCutEdgeItem, len(rep.CrossingCutEdges))
	for i, ce := range rep.CrossingCutEdges {
		edges[i] = domain.NagamochiCutEdgeItem{
			NodeU:        ce.NodeU,
			NodeV:        ce.NodeV,
			CapacityGbps: ce.CapacityGbps,
		}
	}
	phases := make([]domain.NagamochiPhaseRecordItem, len(rep.PhaseAudits))
	for i, pa := range rep.PhaseAudits {
		phases[i] = domain.NagamochiPhaseRecordItem{
			PhaseIndex:          pa.PhaseIndex,
			ActiveSupernodes:    pa.ActiveSupernodes,
			PenultimateNodeS:    pa.PenultimateNodeS,
			LastOrderedNodeT:    pa.LastOrderedNodeT,
			PhaseCutDegreeGbps:  pa.PhaseCutDegreeGbps,
			EKPairMinCutGbps:    pa.EKPairMinCutGbps,
			MALemmaExactMatchOK: pa.MALemmaExactMatchOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.NagamochiIbarakiProofRecord{
		ProofID:                       rep.ProofID + "_" + genID("ngi")[4:10],
		OrgID:                         org.OrgID,
		ServerID:                      serverID,
		PrimitiveOrdinal:              rep.PrimitiveOrdinal,
		TopologyName:                  rep.TopologyName,
		Preset:                        rep.Preset,
		VerticesCount:                 rep.VerticesCount,
		UndirectedEdgesCount:          rep.UndirectedEdgesCount,
		MAPhasesExecuted:              rep.MAPhasesExecuted,
		SparseForestLayersCount:       rep.SparseForestLayersCount,
		MinVertexDegreeGbps:           rep.MinVertexDegreeGbps,
		GlobalMinCutGbps:              rep.GlobalMinCutGbps,
		EdmondsKarpGlobalOracleGbps:   rep.EdmondsKarpGlobalOracleGbps,
		MinResilienceTargetGbps:       rep.MinResilienceTargetGbps,
		PartitionSideA:                rep.PartitionSideA,
		PartitionSideB:                rep.PartitionSideB,
		CrossingCutEdges:              edges,
		PhaseAudits:                   phases,
		RiskUtilizationPct:            rep.RiskUtilizationPct,
		ClampedRiskRingPct:            rep.ClampedRiskRingPct,
		AllPhasesMALemmaVerifiedOK:    rep.AllPhasesMALemmaVerifiedOK,
		SparseCertificatePreservesCut: rep.SparseCertificatePreservesCut,
		GlobalMinCutOracleExactOK:     rep.GlobalMinCutOracleExactOK,
		AssuranceScorePct:             rep.AssuranceScorePct,
		HostAgentVerified:             hostVerified,
		Diagnostic:                    rep.Diagnostic,
		Verdict:                       rep.Verdict,
		GateNagamochiIbarakiSafe:      rep.GateNagamochiIbarakiSafe,
		ProofDigestSHA256:             rep.ProofDigestSHA256,
		ProofHeadHex:                  headHex,
		ProofTailHex:                  tailHex,
		CertifiedBy:                   actor.Email,
		CertifiedAt:                   time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableNagamochiIbarakiProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.NagamochiIbarakiProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "nagamochi_proof", rec.ProofID, "nagamochi.certify", "allow",
		fmt.Sprintf("Nagamochi-Ibaraki(1992) %s (%s) verdict=%s cut=%dGbps forests=%d host_agent=%v",
			rec.TopologyName, rec.Preset, rec.Verdict, rec.GlobalMinCutGbps, rec.SparseForestLayersCount, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgNagamochiIbarakiProofs lists Nagamochi-Ibaraki (1992) global min-cut proofs newest-first.
func (s *Service) ListOrgNagamochiIbarakiProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.NagamochiIbarakiProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "nagamochi.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.NagamochiIbarakiProofRecord](ctx, s.Core.DB, domain.TableNagamochiIbarakiProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (515th): Booth (1980) O(N) Circular Necklace Canonizer (/observability)
// ============================================================================

// RunBoothInput configures a Booth (1980) circular ring-buffer necklace scan.
type RunBoothInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgBoothScan executes Booth (1980) O(N) circular necklace trace canonization.
func (s *Service) RunOrgBoothScan(ctx context.Context, actor *domain.User, in RunBoothInput) (domain.BoothScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "booth.scan")
	if err != nil {
		return domain.BoothScanRecord{}, err
	}

	spec := booth.PresetBoothSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, cErr := booth.ScanBooth(spec)
	if cErr != nil {
		return domain.BoothScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
	}

	wins := make([]domain.BoothWindowRecordItem, len(rep.WindowAudits))
	for i, wa := range rep.WindowAudits {
		wins[i] = domain.BoothWindowRecordItem{
			WindowID:              wa.WindowID,
			LengthN:               wa.LengthN,
			Severity:              wa.Severity,
			OptimalRotationOffset: wa.OptimalRotationOffset,
			CanonicalNecklaceHead: wa.CanonicalNecklaceHead,
			PrimitivePeriodP:      wa.PrimitivePeriodP,
			CyclicSymmetryOrder:   wa.CyclicSymmetryOrder,
			ByteComparisons:       wa.ByteComparisons,
			Bound4NSatisfiedOK:    wa.Bound3NSatisfiedOK,
			ForbiddenMotifMatched: wa.ForbiddenMotifMatched,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.BoothScanRecord{
		ScanID:                     rep.ScanID + "_" + genID("bth")[4:10],
		OrgID:                      org.OrgID,
		PrimitiveOrdinal:           rep.PrimitiveOrdinal,
		ScannerName:                rep.ScannerName,
		Preset:                     rep.Preset,
		WindowsCount:               rep.WindowsCount,
		TotalRingBytesN:            rep.TotalRingBytesN,
		DistinctNecklaceClasses:    rep.DistinctNecklaceClasses,
		PhaseShiftedDuplicates:     rep.PhaseShiftedDuplicates,
		MaxSymmetryOrderObserved:   rep.MaxSymmetryOrderObserved,
		TotalByteComparisons:       rep.TotalByteComparisons,
		NaiveQuadraticComps:        rep.NaiveQuadraticComps,
		ForbiddenNecklaceHits:      rep.ForbiddenNecklaceHits,
		WarnNecklaceHits:           rep.WarnNecklaceHits,
		CriticalNecklaceHits:       rep.CriticalNecklaceHits,
		WeightedAnomalyScore:       rep.WeightedAnomalyScore,
		AnomalyScoreCap:            rep.AnomalyScoreCap,
		ScoreUtilizationPct:        rep.ScoreUtilizationPct,
		ClampedScoreRingPct:        rep.ClampedScoreRingPct,
		AllRotationsLinearBoundOK:  rep.AllRotationsBound3NOK,
		NecklaceInvarianceProvenOK: rep.NecklaceInvarianceProvenOK,
		NaiveRotationOracleExactOK: rep.NaiveRotationOracleExactOK,
		HealthScorePct:             rep.HealthScorePct,
		Diagnostic:                 rep.Diagnostic,
		WindowAudits:               wins,
		Verdict:                    rep.Verdict,
		GateBoothSafe:              rep.GateBoothSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		ScannedBy:                  actor.Email,
		ScannedAt:                  time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBoothScans, rec.ScanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.BoothScanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "booth_scan", rec.ScanID, "booth.scan", "allow",
		fmt.Sprintf("Booth(1980) %s (%s) verdict=%s classes=%d phase_dups=%d", rec.ScannerName, rec.Preset, rec.Verdict, rec.DistinctNecklaceClasses, rec.PhaseShiftedDuplicates))
	return rec, nil
}

// ListOrgBoothScans lists Booth (1980) circular necklace scans newest-first.
func (s *Service) ListOrgBoothScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.BoothScanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "booth.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BoothScanRecord](ctx, s.Core.DB, domain.TableBoothScans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (516th): Thiele (1909) Continued-Fraction Rational Tariffs (/billing)
// ============================================================================

// RunThieleInput configures a Thiele (1909) continued-fraction rational tariff run.
type RunThieleInput struct {
	OrgID       string `json:"org_id"`
	PlannerName string `json:"planner_name"`
	Preset      string `json:"preset"`
}

// RunOrgThieleSolve executes Thiele (1909) continued-fraction SLA tariff settlement.
func (s *Service) RunOrgThieleSolve(ctx context.Context, actor *domain.User, in RunThieleInput) (domain.ThielePlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "thiele.solve")
	if err != nil {
		return domain.ThielePlanRecord{}, err
	}

	spec := thiele.PresetThieleSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PlannerName))
	rep, cErr := thiele.SolveThiele(spec)
	if cErr != nil {
		return domain.ThielePlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
	}

	curves := make([]domain.ThieleCurveRecordItem, len(rep.CurveAudits))
	for i, ca := range rep.CurveAudits {
		curves[i] = domain.ThieleCurveRecordItem{
			CurveName:                  ca.CurveName,
			ConvergentsUsed:            ca.ConvergentsUsed,
			RationalTypeDegree:         ca.RationalTypeDegree,
			MinAbsContinuantDenom:      ca.MinAbsContinuantDenom,
			ThieleMaxSupportErr:        ca.ThieleMaxSupportErr,
			ThieleMaxDenseHoldoutErr:   ca.ThieleMaxDenseHoldoutErr,
			NewtonPolySameOrderErr:     ca.NewtonPolySameOrderErr,
			ContinuedFractionGainRatio: ca.ContinuedFractionGainRatio,
			SettledThieleSpendUSD:      ca.SettledThieleSpendUSD,
			ExactReferenceSpendUSD:     ca.ExactReferenceSpendUSD,
			ClampedSpendSharePct:       ca.ClampedSpendSharePct,
			SupportInterpolatingExact:  ca.SupportInterpolatingExact,
			WallisContinuantExactOK:    ca.WallisContinuantExactOK,
			DenominatorPoleFreeOK:      ca.DenominatorPoleFreeOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.ThielePlanRecord{
		PlanID:                      rep.PlanID + "_" + genID("thl")[4:10],
		OrgID:                       org.OrgID,
		PrimitiveOrdinal:            rep.PrimitiveOrdinal,
		PlannerName:                 rep.PlannerName,
		Preset:                      rep.Preset,
		CurvesCount:                 rep.CurvesCount,
		TotalConvergentsUsed:        rep.TotalConvergentsUsed,
		MaxThieleHoldoutAbsErr:      rep.MaxThieleHoldoutAbsErr,
		MaxNewtonPolyAbsErr:         rep.MaxNewtonPolyAbsErr,
		MinGainRatioOverPoly:        rep.MinGainRatioOverPoly,
		TotalSettledSpendUSD:        rep.TotalSettledSpendUSD,
		WindowBudgetCapUSD:          rep.WindowBudgetCapUSD,
		SpendUtilizationPct:         rep.SpendUtilizationPct,
		ClampedSpendRingPct:         rep.ClampedSpendRingPct,
		SupportInterpolationExactOK: rep.SupportInterpolationExactOK,
		WallisContinuantsExactOK:    rep.WallisContinuantsExactOK,
		DenominatorPoleFreeAllOK:    rep.DenominatorPoleFreeAllOK,
		AssuranceScorePct:           rep.AssuranceScorePct,
		Diagnostic:                  rep.Diagnostic,
		CurveAudits:                 curves,
		Verdict:                     rep.Verdict,
		GateThieleSafe:              rep.GateThieleSafe,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		ProofHeadHex:                headHex,
		ProofTailHex:                tailHex,
		SolvedBy:                    actor.Email,
		SolvedAt:                    time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableThielePlans, rec.PlanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.ThielePlanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "thiele_plan", rec.PlanID, "thiele.solve", "allow",
		fmt.Sprintf("Thiele(1909) %s (%s) verdict=%s spend=$%.2f min_gain=%.1fx", rec.PlannerName, rec.Preset, rec.Verdict, rec.TotalSettledSpendUSD, rec.MinGainRatioOverPoly))
	return rec, nil
}

// ListOrgThielePlans lists Thiele (1909) continued-fraction rational tariff plans newest-first.
func (s *Service) ListOrgThielePlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.ThielePlanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "thiele.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ThielePlanRecord](ctx, s.Core.DB, domain.TableThielePlans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
