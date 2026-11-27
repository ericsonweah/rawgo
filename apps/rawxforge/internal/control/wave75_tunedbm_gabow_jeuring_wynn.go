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
	"github.com/ericsonweah/rawgo/primitives/gabowmincut"
	"github.com/ericsonweah/rawgo/primitives/jeuring"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/tunedbm"
	"github.com/ericsonweah/rawgo/primitives/wynnepsilon"
)

// ============================================================================
// Pillar 1 (521st): Hume-Sunday (1991) Tuned Boyer-Moore Scanner (/servers + HostAgent)
// ============================================================================

// RunTunedBMInput configures a Hume-Sunday (1991) Tuned Boyer-Moore certification run.
type RunTunedBMInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgTunedBMCertify executes Hume-Sunday (1991) Tuned Boyer-Moore certification co-verified on HostAgent.
func (s *Service) RunOrgTunedBMCertify(ctx context.Context, actor *domain.User, in RunTunedBMInput) (domain.TunedBMProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "tunedbm.certify")
	if err != nil {
		return domain.TunedBMProofRecord{}, err
	}

	spec := tunedbm.PresetTunedBMSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	var rep *tunedbm.TunedBMReport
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
			var hResp agent.CertifyHostTunedBMResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostTunedBM", agent.CertifyHostTunedBMReq{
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
		localRep, cErr := tunedbm.CertifyTunedBM(spec)
		if cErr != nil {
			return domain.TunedBMProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	stats := make([]domain.TunedBMRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		stats[i] = domain.TunedBMRuleRecordItem{
			SigID:                 rs.SigID,
			Pattern:               rs.Pattern,
			PatternLenM:           rs.PatternLenM,
			Severity:              rs.Severity,
			AnchorByteHex:         rs.AnchorByteHex,
			MD2Shift:              rs.MD2Shift,
			FastLoopUnrollCycles:  rs.FastLoopUnrollCycles,
			AnchorZeroHits:        rs.AnchorZeroHits,
			PrefixByteComparisons: rs.PrefixByteComparisons,
			MeanStrideLength:      rs.MeanStrideLength,
			MatchesFound:          rs.MatchesFound,
			NaiveWorstComps:       rs.NaiveWorstComps,
			SavedVsNaiveComps:     rs.SavedVsNaiveComps,
			SentinelZeroOK:        rs.SentinelZeroOK,
			MD2InvariantOK:        rs.MD2InvariantOK,
			OracleExactOK:         rs.OracleExactOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.TunedBMProofRecord{
		ProofID:                 rep.ProofID + "_" + genID("tbm")[4:10],
		OrgID:                   org.OrgID,
		ServerID:                serverID,
		PrimitiveOrdinal:        rep.PrimitiveOrdinal,
		ScannerName:             rep.ScannerName,
		Preset:                  rep.Preset,
		SignaturesCount:         rep.SignaturesCount,
		StreamBytesN:            rep.StreamBytesN,
		TotalFastUnrollCycles:   rep.TotalFastUnrollCycles,
		TotalAnchorZeroHits:     rep.TotalAnchorZeroHits,
		TotalPrefixComparisons:  rep.TotalPrefixComparisons,
		TotalEffectiveOps:       rep.TotalEffectiveOps,
		TotalNaiveWorstComps:    rep.TotalNaiveWorstComps,
		SavedVsNaiveComps:       rep.SavedVsNaiveComps,
		OverallMeanStrideLength: rep.OverallMeanStrideLength,
		MeanOpsPerByte:          rep.MeanOpsPerByte,
		TotalMatchesFound:       rep.TotalMatchesFound,
		WarnMatchesCount:        rep.WarnMatchesCount,
		CriticalMatchesCount:    rep.CriticalMatchesCount,
		WeightedRiskScore:       rep.WeightedRiskScore,
		RiskCap:                 rep.RiskCap,
		RiskUtilizationPct:      rep.RiskUtilizationPct,
		ClampedRiskRingPct:      rep.ClampedRiskRingPct,
		SentinelZeroInvariantOK: rep.SentinelZeroInvariantOK,
		MD2ShiftExactOK:         rep.MD2ShiftExactOK,
		BruteForceOracleExactOK: rep.BruteForceOracleExactOK,
		AssuranceScorePct:       rep.AssuranceScorePct,
		HostAgentVerified:       hostVerified,
		Diagnostic:              rep.Diagnostic,
		RuleStats:               stats,
		Verdict:                 rep.Verdict,
		GateTunedBMSafe:         rep.GateTunedBMSafe,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		CertifiedBy:             actor.Email,
		CertifiedAt:             time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableTunedBMProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.TunedBMProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "tunedbm_proof", rec.ProofID, "tunedbm.certify", "allow",
		fmt.Sprintf("TunedBM(1991) %s (%s) verdict=%s stride=%.2f saved=%d host_agent=%v",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.OverallMeanStrideLength, rec.SavedVsNaiveComps, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgTunedBMProofs lists Hume-Sunday (1991) Tuned Boyer-Moore proofs newest-first.
func (s *Service) ListOrgTunedBMProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.TunedBMProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "tunedbm.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.TunedBMProofRecord](ctx, s.Core.DB, domain.TableTunedBMProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (522nd): Gabow (1991) Matroid-Intersection Global Min-Cut (/networking + HostAgent)
// ============================================================================

// RunGabowMinCutInput configures a Gabow (1991) matroid-intersection edge-connectivity run.
type RunGabowMinCutInput struct {
	OrgID        string `json:"org_id"`
	ServerID     string `json:"server_id,omitempty"`
	TopologyName string `json:"topology_name"`
	Preset       string `json:"preset"`
}

// RunOrgGabowMinCutCertify executes Gabow (1991) certification co-verified on HostAgent.
func (s *Service) RunOrgGabowMinCutCertify(ctx context.Context, actor *domain.User, in RunGabowMinCutInput) (domain.GabowMinCutProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "gabowmincut.certify")
	if err != nil {
		return domain.GabowMinCutProofRecord{}, err
	}

	spec := gabowmincut.PresetGabowMinCutSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TopologyName))
	var rep *gabowmincut.GabowMinCutReport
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
			var hResp agent.CertifyHostGabowMinCutResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostGabowMinCut", agent.CertifyHostGabowMinCutReq{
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
		localRep, cErr := gabowmincut.CertifyGabowMinCut(spec)
		if cErr != nil {
			return domain.GabowMinCutProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	edges := make([]domain.GabowMinCutEdgeItem, len(rep.CrossingCutEdges))
	for i, ce := range rep.CrossingCutEdges {
		edges[i] = domain.GabowMinCutEdgeItem{
			NodeU:        ce.NodeU,
			NodeV:        ce.NodeV,
			CapacityGbps: ce.CapacityGbps,
		}
	}
	rounds := make([]domain.GabowMinCutRoundItem, len(rep.RoundAudits))
	for i, ra := range rep.RoundAudits {
		rounds[i] = domain.GabowMinCutRoundItem{
			RoundK:                 ra.RoundK,
			CertifiedBandwidthGbps: ra.CertifiedBandwidthGbps,
			AugmentationsInRound:   ra.AugmentationsInRound,
			TotalArcsInBase:        ra.TotalArcsInBase,
			CompleteIntersectionOK: ra.CompleteIntersectionOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.GabowMinCutProofRecord{
		ProofID:                       rep.ProofID + "_" + genID("gbw")[4:10],
		OrgID:                         org.OrgID,
		ServerID:                      serverID,
		PrimitiveOrdinal:              rep.PrimitiveOrdinal,
		TopologyName:                  rep.TopologyName,
		Preset:                        rep.Preset,
		RootNode:                      rep.RootNode,
		VerticesCount:                 rep.VerticesCount,
		UndirectedEdgesCount:          rep.UndirectedEdgesCount,
		CapacityQuantumGbps:           rep.CapacityQuantumGbps,
		CompleteIntersectionsPackedK:  rep.CompleteIntersectionsPackedK,
		TotalAugmentingSteps:          rep.TotalAugmentingSteps,
		MinVertexDegreeGbps:           rep.MinVertexDegreeGbps,
		GabowExactMinCutGbps:          rep.GabowExactMinCutGbps,
		EdmondsKarpExactMinCutGbps:    rep.EdmondsKarpExactMinCutGbps,
		MinResilienceTargetGbps:       rep.MinResilienceTargetGbps,
		PartitionSideA:                rep.PartitionSideA,
		PartitionSideB:                rep.PartitionSideB,
		CrossingCutEdges:              edges,
		RoundAudits:                   rounds,
		RiskUtilizationPct:            rep.RiskUtilizationPct,
		ClampedRiskRingPct:            rep.ClampedRiskRingPct,
		CompleteKIntersectionProvenOK: rep.CompleteKIntersectionProvenOK,
		CutDualityEqualityVerifiedOK:  rep.CutDualityEqualityVerifiedOK,
		EdmondsKarpCrossCheckExactOK:  rep.EdmondsKarpCrossCheckExactOK,
		AssuranceScorePct:             rep.AssuranceScorePct,
		HostAgentVerified:             hostVerified,
		Diagnostic:                    rep.Diagnostic,
		Verdict:                       rep.Verdict,
		GateGabowMinCutSafe:           rep.GateGabowMinCutSafe,
		ProofDigestSHA256:             rep.ProofDigestSHA256,
		ProofHeadHex:                  headHex,
		ProofTailHex:                  tailHex,
		CertifiedBy:                   actor.Email,
		CertifiedAt:                   time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableGabowMinCutProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.GabowMinCutProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "gabowmincut_proof", rec.ProofID, "gabowmincut.certify", "allow",
		fmt.Sprintf("GabowMinCut(1991) %s (%s) verdict=%s k=%d cut=%dGbps ek=%dGbps host_agent=%v",
			rec.TopologyName, rec.Preset, rec.Verdict, rec.CompleteIntersectionsPackedK, rec.GabowExactMinCutGbps, rec.EdmondsKarpExactMinCutGbps, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgGabowMinCutProofs lists Gabow (1991) matroid-intersection min-cut proofs newest-first.
func (s *Service) ListOrgGabowMinCutProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.GabowMinCutProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "gabowmincut.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.GabowMinCutProofRecord](ctx, s.Core.DB, domain.TableGabowMinCutProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (523rd): Jeuring (1994) Online Palindromic Trace Detector (/observability)
// ============================================================================

// RunJeuringInput configures a Jeuring (1994) online palindromic symmetry scan.
type RunJeuringInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgJeuringScan executes Jeuring (1994) online palindromic trace symmetry detection.
func (s *Service) RunOrgJeuringScan(ctx context.Context, actor *domain.User, in RunJeuringInput) (domain.JeuringScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "jeuring.scan")
	if err != nil {
		return domain.JeuringScanRecord{}, err
	}

	spec := jeuring.PresetJeuringSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := jeuring.ScanJeuring(spec)
	if err != nil {
		return domain.JeuringScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	streams := make([]domain.JeuringStreamRecordItem, len(rep.StreamAudits))
	for i, sa := range rep.StreamAudits {
		streams[i] = domain.JeuringStreamRecordItem{
			StreamID:              sa.StreamID,
			LengthN:               sa.LengthN,
			Severity:              sa.Severity,
			LongestPalPrefixLen:   sa.LongestPalPrefixLen,
			FinalPalSuffixLen:     sa.FinalPalSuffixLen,
			MaxPalindromeLen:      sa.MaxPalindromeLen,
			MaxPalindromeSample:   sa.MaxPalindromeSample,
			SymmetryRatioPct:      sa.SymmetryRatioPct,
			MirrorReflectionSkips: sa.MirrorReflectionSkips,
			ByteComparisons:       sa.ByteComparisons,
			LinearBound3NOK:       sa.LinearBound3NOK,
			OnlineOracleExactOK:   sa.OnlineOracleExactOK,
			RollbackLoopTriggered: sa.RollbackLoopTriggered,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.JeuringScanRecord{
		ScanID:                     rep.ScanID + "_" + genID("jrg")[4:10],
		OrgID:                      org.OrgID,
		PrimitiveOrdinal:           rep.PrimitiveOrdinal,
		ScannerName:                rep.ScannerName,
		Preset:                     rep.Preset,
		StreamsCount:               rep.StreamsCount,
		TotalStreamBytesN:          rep.TotalStreamBytesN,
		MaxPalindromeObservedLen:   rep.MaxPalindromeObservedLen,
		TotalMirrorReflectionSkips: rep.TotalMirrorReflectionSkips,
		TotalByteComparisons:       rep.TotalByteComparisons,
		NaiveCubicOracleComps:      rep.NaiveCubicOracleComps,
		RollbackLoopsCount:         rep.RollbackLoopsCount,
		WarnLoopsCount:             rep.WarnLoopsCount,
		CriticalLoopsCount:         rep.CriticalLoopsCount,
		WeightedAnomalyScore:       rep.WeightedAnomalyScore,
		AnomalyScoreCap:            rep.AnomalyScoreCap,
		ScoreUtilizationPct:        rep.ScoreUtilizationPct,
		ClampedScoreRingPct:        rep.ClampedScoreRingPct,
		AllStreamsLinear3NOK:       rep.AllStreamsLinear3NOK,
		OnlinePrefixSuffixExactOK:  rep.OnlinePrefixSuffixExactOK,
		AllCentersMaximalExactOK:   rep.AllCentersMaximalExactOK,
		HealthScorePct:             rep.HealthScorePct,
		Diagnostic:                 rep.Diagnostic,
		StreamAudits:               streams,
		Verdict:                    rep.Verdict,
		GateJeuringSafe:            rep.GateJeuringSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		ScannedBy:                  actor.Email,
		ScannedAt:                  time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableJeuringScans, rec.ScanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.JeuringScanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "jeuring_scan", rec.ScanID, "jeuring.scan", "allow",
		fmt.Sprintf("Jeuring(1994) %s (%s) verdict=%s maxPal=%d comps=%d skips=%d",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.MaxPalindromeObservedLen, rec.TotalByteComparisons, rec.TotalMirrorReflectionSkips))
	return rec, nil
}

// ListOrgJeuringScans lists Jeuring (1994) online palindromic symmetry scans newest-first.
func (s *Service) ListOrgJeuringScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.JeuringScanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "jeuring.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.JeuringScanRecord](ctx, s.Core.DB, domain.TableJeuringScans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (524th): Wynn (1956) Non-Linear Lozenge Epsilon Accelerator (/billing)
// ============================================================================

// RunWynnEpsilonInput configures a Wynn (1956) lozenge epsilon-extrapolation FinOps plan.
type RunWynnEpsilonInput struct {
	OrgID       string `json:"org_id"`
	PlannerName string `json:"planner_name"`
	Preset      string `json:"preset"`
}

// RunOrgWynnEpsilonSolve executes Wynn (1956) lozenge epsilon-algorithm asymptotic SLA spend settlement.
func (s *Service) RunOrgWynnEpsilonSolve(ctx context.Context, actor *domain.User, in RunWynnEpsilonInput) (domain.WynnEpsilonPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "wynnepsilon.solve")
	if err != nil {
		return domain.WynnEpsilonPlanRecord{}, err
	}

	spec := wynnepsilon.PresetWynnEpsilonSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PlannerName))
	rep, err := wynnepsilon.SolveWynnEpsilon(spec)
	if err != nil {
		return domain.WynnEpsilonPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	series := make([]domain.WynnEpsilonSeriesRecordItem, len(rep.SeriesAudits))
	for i, sa := range rep.SeriesAudits {
		series[i] = domain.WynnEpsilonSeriesRecordItem{
			SeriesName:             sa.SeriesName,
			TermsCountM:            sa.TermsCountM,
			EvenOrderSelected2K:    sa.EvenOrderSelected2K,
			RawLastPartialSumUSD:   sa.RawLastPartialSumUSD,
			AitkenCol2SpendUSD:     sa.AitkenCol2SpendUSD,
			WynnExtrapolatedUSD:    sa.WynnExtrapolatedUSD,
			ExactLimitSpendUSD:     sa.ExactLimitSpendUSD,
			RawTailAbsErr:          sa.RawTailAbsErr,
			WynnAbsErr:             sa.WynnAbsErr,
			AccelerationGainRatio:  sa.AccelerationGainRatio,
			LozengeCellsEvaluated:  sa.LozengeCellsEvaluated,
			GuardRegularizedCount:  sa.GuardRegularizedCount,
			ClampedSpendSharePct:   sa.ClampedSpendSharePct,
			LozengeCrossIdentityOK: sa.LozengeCrossIdentityOK,
			AitkenCol2ExactOK:      sa.AitkenCol2ExactOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.WynnEpsilonPlanRecord{
		PlanID:                    rep.PlanID + "_" + genID("wyn")[4:10],
		OrgID:                     org.OrgID,
		PrimitiveOrdinal:          rep.PrimitiveOrdinal,
		PlannerName:               rep.PlannerName,
		Preset:                    rep.Preset,
		SeriesCount:               rep.SeriesCount,
		TotalPartialTermsUsed:     rep.TotalPartialTermsUsed,
		TotalRawLastPartialUSD:    rep.TotalRawLastPartialUSD,
		TotalWynnExtrapolatedUSD:  rep.TotalWynnExtrapolatedUSD,
		WindowBudgetCapUSD:        rep.WindowBudgetCapUSD,
		MaxRawTailAbsErr:          rep.MaxRawTailAbsErr,
		MaxWynnAbsErr:             rep.MaxWynnAbsErr,
		MinAccelerationGainRatio:  rep.MinAccelerationGainRatio,
		SpendUtilizationPct:       rep.SpendUtilizationPct,
		ClampedSpendRingPct:       rep.ClampedSpendRingPct,
		LozengeIdentityVerifiedOK: rep.LozengeIdentityVerifiedOK,
		ShanksCol2AitkenExactOK:   rep.ShanksCol2AitkenExactOK,
		WynnOutperformsRawPartial: rep.WynnOutperformsRawPartial,
		AssuranceScorePct:         rep.AssuranceScorePct,
		Diagnostic:                rep.Diagnostic,
		SeriesAudits:              series,
		Verdict:                   rep.Verdict,
		GateWynnEpsilonSafe:       rep.GateWynnEpsilonSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		SolvedBy:                  actor.Email,
		SolvedAt:                  time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableWynnEpsilonPlans, rec.PlanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.WynnEpsilonPlanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "wynnepsilon_plan", rec.PlanID, "wynnepsilon.solve", "allow",
		fmt.Sprintf("WynnEpsilon(1956) %s (%s) verdict=%s wynn=$%.2f/$%.2f (raw=$%.2f)",
			rec.PlannerName, rec.Preset, rec.Verdict, rec.TotalWynnExtrapolatedUSD, rec.WindowBudgetCapUSD, rec.TotalRawLastPartialUSD))
	return rec, nil
}

// ListOrgWynnEpsilonPlans lists Wynn (1956) lozenge epsilon-extrapolation plans newest-first.
func (s *Service) ListOrgWynnEpsilonPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.WynnEpsilonPlanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "wynnepsilon.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.WynnEpsilonPlanRecord](ctx, s.Core.DB, domain.TableWynnEpsilonPlans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
