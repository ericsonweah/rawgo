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
	"github.com/ericsonweah/rawgo/primitives/bulirschstoer"
	"github.com/ericsonweah/rawgo/primitives/matula"
	"github.com/ericsonweah/rawgo/primitives/reversecolussi"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/shiloachvishkin"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1 (517th): Colussi (1994) Reverse Colussi Two-Phase Scanner (/servers + HostAgent)
// ============================================================================

// RunReverseColussiInput configures a Reverse Colussi (1994) certification run.
type RunReverseColussiInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgReverseColussiCertify executes Reverse Colussi (1994) certification co-verified on HostAgent.
func (s *Service) RunOrgReverseColussiCertify(ctx context.Context, actor *domain.User, in RunReverseColussiInput) (domain.ReverseColussiProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "reversecolussi.certify")
	if err != nil {
		return domain.ReverseColussiProofRecord{}, err
	}

	spec := reversecolussi.PresetReverseColussiSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	var rep *reversecolussi.ReverseColussiReport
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
			var hResp agent.CertifyHostReverseColussiResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostReverseColussi", agent.CertifyHostReverseColussiReq{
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
		localRep, cErr := reversecolussi.CertifyReverseColussi(spec)
		if cErr != nil {
			return domain.ReverseColussiProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	stats := make([]domain.ReverseColussiRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		stats[i] = domain.ReverseColussiRuleRecordItem{
			SigID:              rs.SigID,
			Pattern:            rs.Pattern,
			PatternLenM:        rs.PatternLenM,
			Severity:           rs.Severity,
			NoHolesCountND:     rs.NoHolesCountND,
			HolesCount:         rs.HolesCount,
			Phase1ShiftsCount:  rs.Phase1ShiftsCount,
			Phase2ShiftsCount:  rs.Phase2ShiftsCount,
			PrefixCarrySkipped: rs.PrefixCarrySkipped,
			MeanStrideLength:   rs.MeanStrideLength,
			MatchesFound:       rs.MatchesFound,
			ByteComparisons:    rs.ByteComparisons,
			LinearBound2NOK:    rs.LinearBound2NOK,
			NaiveWorstComps:    rs.NaiveWorstComps,
			SavedVsNaiveComps:  rs.SavedVsNaiveComps,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.ReverseColussiProofRecord{
		ProofID:                 rep.ProofID + "_" + genID("rcs")[4:10],
		OrgID:                   org.OrgID,
		ServerID:                serverID,
		PrimitiveOrdinal:        rep.PrimitiveOrdinal,
		ScannerName:             rep.ScannerName,
		Preset:                  rep.Preset,
		SignaturesCount:         rep.SignaturesCount,
		StreamBytesN:            rep.StreamBytesN,
		TotalPhase1Shifts:       rep.TotalPhase1Shifts,
		TotalPhase2Shifts:       rep.TotalPhase2Shifts,
		TotalPrefixCarrySkipped: rep.TotalPrefixCarrySkipped,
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
		PartitionBijectionOK:    rep.PartitionBijectionOK,
		Phase2PeriodShiftOK:     rep.Phase2PeriodShiftOK,
		LinearWorstCase2NOK:     rep.LinearWorstCase2NOK,
		BruteForceOracleExactOK: rep.BruteForceOracleExactOK,
		AssuranceScorePct:       rep.AssuranceScorePct,
		HostAgentVerified:       hostVerified,
		Diagnostic:              rep.Diagnostic,
		RuleStats:               stats,
		Verdict:                 rep.Verdict,
		GateReverseColussiSafe:  rep.GateReverseColussiSafe,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		CertifiedBy:             actor.Email,
		CertifiedAt:             time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableReverseColussiProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.ReverseColussiProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "reversecolussi_proof", rec.ProofID, "reversecolussi.certify", "allow",
		fmt.Sprintf("ReverseColussi(1994) %s (%s) verdict=%s comps=%d stride=%.2f host_agent=%v",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalByteComparisons, rec.OverallMeanStrideLength, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgReverseColussiProofs lists Reverse Colussi (1994) proofs newest-first.
func (s *Service) ListOrgReverseColussiProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.ReverseColussiProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "reversecolussi.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ReverseColussiProofRecord](ctx, s.Core.DB, domain.TableReverseColussiProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (518th): Matula (1993) (2+epsilon) Edge-Connectivity (/networking + HostAgent)
// ============================================================================

// RunMatulaInput configures a Matula (1993) (2+epsilon) edge-connectivity certification run.
type RunMatulaInput struct {
	OrgID        string `json:"org_id"`
	ServerID     string `json:"server_id,omitempty"`
	TopologyName string `json:"topology_name"`
	Preset       string `json:"preset"`
}

// RunOrgMatulaCertify executes Matula (1993) certification co-verified on HostAgent.
func (s *Service) RunOrgMatulaCertify(ctx context.Context, actor *domain.User, in RunMatulaInput) (domain.MatulaProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "matula.certify")
	if err != nil {
		return domain.MatulaProofRecord{}, err
	}

	spec := matula.PresetMatulaSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TopologyName))
	var rep *matula.MatulaReport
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
			var hResp agent.CertifyHostMatulaResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostMatula", agent.CertifyHostMatulaReq{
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
		localRep, cErr := matula.CertifyMatula(spec)
		if cErr != nil {
			return domain.MatulaProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	edges := make([]domain.MatulaCutEdgeItem, len(rep.CrossingCutEdges))
	for i, ce := range rep.CrossingCutEdges {
		edges[i] = domain.MatulaCutEdgeItem{
			NodeU:        ce.NodeU,
			NodeV:        ce.NodeV,
			CapacityGbps: ce.CapacityGbps,
		}
	}
	phases := make([]domain.MatulaPhaseRecordItem, len(rep.PhaseAudits))
	for i, pa := range rep.PhaseAudits {
		phases[i] = domain.MatulaPhaseRecordItem{
			PhaseIndex:             pa.PhaseIndex,
			ActiveSupernodesBefore: pa.ActiveSupernodesBefore,
			ActiveSupernodesAfter:  pa.ActiveSupernodesAfter,
			MinDegreeInPhaseGbps:   pa.MinDegreeInPhaseGbps,
			ThresholdTauGbps:       pa.ThresholdTauGbps,
			ForestsExtractedCount:  pa.ForestsExtractedCount,
			BulkPairsContracted:    pa.BulkPairsContracted,
			CandidateUpperCutGbps:  pa.CandidateUpperCutGbps,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.MatulaProofRecord{
		ProofID:                        rep.ProofID + "_" + genID("mat")[4:10],
		OrgID:                          org.OrgID,
		ServerID:                       serverID,
		PrimitiveOrdinal:               rep.PrimitiveOrdinal,
		TopologyName:                   rep.TopologyName,
		Preset:                         rep.Preset,
		VerticesCount:                  rep.VerticesCount,
		UndirectedEdgesCount:           rep.UndirectedEdgesCount,
		Epsilon:                        rep.Epsilon,
		TheoreticalFactorBound:         rep.TheoreticalFactorBound,
		ContractionPhasesCount:         rep.ContractionPhasesCount,
		TotalForestsPacked:             rep.TotalForestsPacked,
		MinVertexDegreeGbps:            rep.MinVertexDegreeGbps,
		MatulaLowerBoundGbps:           rep.MatulaLowerBoundGbps,
		MatulaUpperCutGbps:             rep.MatulaUpperCutGbps,
		EdmondsKarpExactMinCutGbps:     rep.EdmondsKarpExactMinCutGbps,
		ObservedApproxRatio:            rep.ObservedApproxRatio,
		MinResilienceTargetGbps:        rep.MinResilienceTargetGbps,
		PartitionSideA:                 rep.PartitionSideA,
		PartitionSideB:                 rep.PartitionSideB,
		CrossingCutEdges:               edges,
		PhaseAudits:                    phases,
		RiskUtilizationPct:             rep.RiskUtilizationPct,
		ClampedRiskRingPct:             rep.ClampedRiskRingPct,
		TwoPlusEpsilonBoundVerifiedOK:  rep.TwoPlusEpsilonBoundVerifiedOK,
		LowerUpperSandwichVerifiedOK:   rep.LowerUpperSandwichVerifiedOK,
		CutPartitionCapacityVerifiedOK: rep.CutPartitionCapacityVerifiedOK,
		AssuranceScorePct:              rep.AssuranceScorePct,
		HostAgentVerified:              hostVerified,
		Diagnostic:                     rep.Diagnostic,
		Verdict:                        rep.Verdict,
		GateMatulaSafe:                 rep.GateMatulaSafe,
		ProofDigestSHA256:              rep.ProofDigestSHA256,
		ProofHeadHex:                   headHex,
		ProofTailHex:                   tailHex,
		CertifiedBy:                    actor.Email,
		CertifiedAt:                    time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableMatulaProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.MatulaProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "matula_proof", rec.ProofID, "matula.certify", "allow",
		fmt.Sprintf("Matula(1993) %s (%s) verdict=%s sandwich=[%d,%d]Gbps ek=%dGbps host_agent=%v",
			rec.TopologyName, rec.Preset, rec.Verdict, rec.MatulaLowerBoundGbps, rec.MatulaUpperCutGbps, rec.EdmondsKarpExactMinCutGbps, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgMatulaProofs lists Matula (1993) edge-connectivity proofs newest-first.
func (s *Service) ListOrgMatulaProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.MatulaProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "matula.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.MatulaProofRecord](ctx, s.Core.DB, domain.TableMatulaProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (519th): Shiloach-Vishkin (1981) Circular Ring Canonizer (/observability)
// ============================================================================

// RunShiloachVishkinInput configures a Shiloach-Vishkin circular trace ring scan.
type RunShiloachVishkinInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgShiloachVishkinScan executes Shiloach-Vishkin (1981) circular ring deduplication.
func (s *Service) RunOrgShiloachVishkinScan(ctx context.Context, actor *domain.User, in RunShiloachVishkinInput) (domain.ShiloachVishkinScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "shiloachvishkin.scan")
	if err != nil {
		return domain.ShiloachVishkinScanRecord{}, err
	}

	spec := shiloachvishkin.PresetShiloachVishkinSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := shiloachvishkin.ScanShiloachVishkin(spec)
	if err != nil {
		return domain.ShiloachVishkinScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	wins := make([]domain.ShiloachVishkinWindowRecordItem, len(rep.WindowAudits))
	for i, wa := range rep.WindowAudits {
		wins[i] = domain.ShiloachVishkinWindowRecordItem{
			WindowID:              wa.WindowID,
			LengthN:               wa.LengthN,
			Severity:              wa.Severity,
			CanonicalOffset:       wa.CanonicalOffset,
			CanonicalRingHead:     wa.CanonicalRingHead,
			PrimitivePeriodP:      wa.PrimitivePeriodP,
			CyclicSymmetryOrder:   wa.CyclicSymmetryOrder,
			DuelEliminationsCount: wa.DuelEliminationsCount,
			ByteComparisons:       wa.ByteComparisons,
			Bound3NSatisfiedOK:    wa.Bound3NSatisfiedOK,
			ForbiddenMotifMatched: wa.ForbiddenMotifMatched,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.ShiloachVishkinScanRecord{
		ScanID:                      rep.ScanID + "_" + genID("svk")[4:10],
		OrgID:                       org.OrgID,
		PrimitiveOrdinal:            rep.PrimitiveOrdinal,
		ScannerName:                 rep.ScannerName,
		Preset:                      rep.Preset,
		WindowsCount:                rep.WindowsCount,
		TotalRingBytesN:             rep.TotalRingBytesN,
		DistinctEquivalenceClasses:  rep.DistinctEquivalenceClasses,
		CyclicEquivalentDuplicates:  rep.CyclicEquivalentDuplicates,
		MaxSymmetryOrderObserved:    rep.MaxSymmetryOrderObserved,
		TotalDuelEliminations:       rep.TotalDuelEliminations,
		TotalByteComparisons:        rep.TotalByteComparisons,
		NaiveQuadraticComps:         rep.NaiveQuadraticComps,
		ForbiddenClassHits:          rep.ForbiddenClassHits,
		WarnClassHits:               rep.WarnClassHits,
		CriticalClassHits:           rep.CriticalClassHits,
		WeightedAnomalyScore:        rep.WeightedAnomalyScore,
		AnomalyScoreCap:             rep.AnomalyScoreCap,
		ScoreUtilizationPct:         rep.ScoreUtilizationPct,
		ClampedScoreRingPct:         rep.ClampedScoreRingPct,
		AllWindowsBound3NOK:         rep.AllWindowsBound3NOK,
		CircularEquivalenceProvenOK: rep.CircularEquivalenceProvenOK,
		NaiveRotationOracleExactOK:  rep.NaiveRotationOracleExactOK,
		HealthScorePct:              rep.HealthScorePct,
		Diagnostic:                  rep.Diagnostic,
		WindowAudits:                wins,
		Verdict:                     rep.Verdict,
		GateShiloachVishkinSafe:     rep.GateShiloachVishkinSafe,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		ProofHeadHex:                headHex,
		ProofTailHex:                tailHex,
		ScannedBy:                   actor.Email,
		ScannedAt:                   time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableShiloachVishkinScans, rec.ScanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.ShiloachVishkinScanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "shiloachvishkin_scan", rec.ScanID, "shiloachvishkin.scan", "allow",
		fmt.Sprintf("ShiloachVishkin(1981) %s (%s) verdict=%s classes=%d dups=%d comps=%d",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.DistinctEquivalenceClasses, rec.CyclicEquivalentDuplicates, rec.TotalByteComparisons))
	return rec, nil
}

// ListOrgShiloachVishkinScans lists Shiloach-Vishkin circular ring scans newest-first.
func (s *Service) ListOrgShiloachVishkinScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.ShiloachVishkinScanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "shiloachvishkin.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ShiloachVishkinScanRecord](ctx, s.Core.DB, domain.TableShiloachVishkinScans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (520th — Milestone!): Bulirsch-Stoer (1964) Diagonal Rational Tariffs (/billing)
// ============================================================================

// RunBulirschStoerInput configures a Bulirsch-Stoer (1964) diagonal rational tariff plan.
type RunBulirschStoerInput struct {
	OrgID       string `json:"org_id"`
	PlannerName string `json:"planner_name"`
	Preset      string `json:"preset"`
}

// RunOrgBulirschStoerSolve executes Bulirsch-Stoer (1964) diagonal rational SLA tariff settlement.
func (s *Service) RunOrgBulirschStoerSolve(ctx context.Context, actor *domain.User, in RunBulirschStoerInput) (domain.BulirschStoerPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "bulirschstoer.solve")
	if err != nil {
		return domain.BulirschStoerPlanRecord{}, err
	}

	spec := bulirschstoer.PresetBulirschStoerSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PlannerName))
	rep, err := bulirschstoer.SolveBulirschStoer(spec)
	if err != nil {
		return domain.BulirschStoerPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	curves := make([]domain.BulirschStoerCurveRecordItem, len(rep.CurveAudits))
	for i, ca := range rep.CurveAudits {
		curves[i] = domain.BulirschStoerCurveRecordItem{
			CurveName:                 ca.CurveName,
			SupportNodesCount:         ca.SupportNodesCount,
			DiagonalDegreeLabel:       ca.DiagonalDegreeLabel,
			MinAbsPivotDenomDD:        ca.MinAbsPivotDenomDD,
			MaxSupportNodeErr:         ca.MaxSupportNodeErr,
			BSMaxDenseHoldoutErr:      ca.BSMaxDenseHoldoutErr,
			NevillePolyHoldoutErr:     ca.NevillePolyHoldoutErr,
			DiagonalGainOverPolyRatio: ca.DiagonalGainOverPolyRatio,
			MeanPosterioriErrEst:      ca.MeanPosterioriErrEst,
			SettledBSSpendUSD:         ca.SettledBSSpendUSD,
			ExactReferenceSpendUSD:    ca.ExactReferenceSpendUSD,
			ClampedSpendSharePct:      ca.ClampedSpendSharePct,
			SupportExactOK:            ca.SupportExactOK,
			TableauPoleFreeOK:         ca.TableauPoleFreeOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.BulirschStoerPlanRecord{
		PlanID:                      rep.PlanID + "_" + genID("bsr")[4:10],
		OrgID:                       org.OrgID,
		PrimitiveOrdinal:            rep.PrimitiveOrdinal,
		PlannerName:                 rep.PlannerName,
		Preset:                      rep.Preset,
		CurvesCount:                 rep.CurvesCount,
		TotalSupportNodesUsed:       rep.TotalSupportNodesUsed,
		MaxBSHoldoutAbsErr:          rep.MaxBSHoldoutAbsErr,
		MaxNevillePolyAbsErr:        rep.MaxNevillePolyAbsErr,
		MinGainRatioOverNeville:     rep.MinGainRatioOverNeville,
		TotalSettledSpendUSD:        rep.TotalSettledSpendUSD,
		WindowBudgetCapUSD:          rep.WindowBudgetCapUSD,
		SpendUtilizationPct:         rep.SpendUtilizationPct,
		ClampedSpendRingPct:         rep.ClampedSpendRingPct,
		SupportInterpolationExactOK: rep.SupportInterpolationExactOK,
		DiagonalTableauPoleFreeOK:   rep.DiagonalTableauPoleFreeOK,
		RationalOutperformsNeville:  rep.RationalOutperformsNeville,
		AssuranceScorePct:           rep.AssuranceScorePct,
		Diagnostic:                  rep.Diagnostic,
		CurveAudits:                 curves,
		Verdict:                     rep.Verdict,
		GateBulirschStoerSafe:       rep.GateBulirschStoerSafe,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		ProofHeadHex:                headHex,
		ProofTailHex:                tailHex,
		SolvedBy:                    actor.Email,
		SolvedAt:                    time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBulirschStoerPlans, rec.PlanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.BulirschStoerPlanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "bulirschstoer_plan", rec.PlanID, "bulirschstoer.solve", "allow",
		fmt.Sprintf("BulirschStoer(1964) %s (%s) verdict=%s spend=$%.2f/$%.2f gain=%.1fx",
			rec.PlannerName, rec.Preset, rec.Verdict, rec.TotalSettledSpendUSD, rec.WindowBudgetCapUSD, rec.MinGainRatioOverNeville))
	return rec, nil
}

// ListOrgBulirschStoerPlans lists Bulirsch-Stoer (1964) rational tariff plans newest-first.
func (s *Service) ListOrgBulirschStoerPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.BulirschStoerPlanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "bulirschstoer.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BulirschStoerPlanRecord](ctx, s.Core.DB, domain.TableBulirschStoerPlans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
