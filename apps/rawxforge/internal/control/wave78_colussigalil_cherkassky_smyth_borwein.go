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
	"github.com/ericsonweah/rawgo/primitives/borwein"
	"github.com/ericsonweah/rawgo/primitives/cherkasskygoldberg"
	"github.com/ericsonweah/rawgo/primitives/colussigalil"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/smythrun"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1 (533rd): Colussi (1991) + Galil-Giancarlo (1992) <= 4/3*N Scanner (/servers + HostAgent)
// ============================================================================

// RunColussiGalilInput configures a Colussi-Galil (533rd) host syscall/seccomp certification run.
type RunColussiGalilInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgColussiGalilCertify executes Colussi-Galil (533rd) co-verified on HostAgent.
func (s *Service) RunOrgColussiGalilCertify(ctx context.Context, actor *domain.User, in RunColussiGalilInput) (domain.ColussiGalilProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "colussigalil.certify")
	if err != nil {
		return domain.ColussiGalilProofRecord{}, err
	}

	spec := colussigalil.PresetColussiGalilSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	var rep *colussigalil.ColussiGalilReport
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
			var hResp agent.CertifyHostColussiGalilResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostColussiGalil", agent.CertifyHostColussiGalilReq{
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
		localRep, cErr := colussigalil.CertifyColussiGalil(spec)
		if cErr != nil {
			return domain.ColussiGalilProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	stats := make([]domain.ColussiGalilRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		stats[i] = domain.ColussiGalilRuleRecordItem{
			SigID:                     rs.SigID,
			Pattern:                   rs.Pattern,
			PatternLenM:               rs.PatternLenM,
			Severity:                  rs.Severity,
			NoholesCountND:            rs.NoholesCountND,
			HolesCount:                rs.HolesCount,
			SmallestPeriodP:           rs.SmallestPeriodP,
			AlignmentsVisited:         rs.AlignmentsVisited,
			WitnessPrefixSkips:        rs.WitnessPrefixSkips,
			ByteComparisons:           rs.ByteComparisons,
			MatchesFound:              rs.MatchesFound,
			Colussi3HalvesBoundOK:     rs.Colussi3HalvesBoundOK,
			GalilFourThirdsBoundOK:    rs.GalilFourThirdsBoundOK,
			PartitionBijectionValidOK: rs.PartitionBijectionValidOK,
			OracleExactOK:             rs.OracleExactOK,
			ComparisonsPerByte:        rs.ComparisonsPerByte,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	noholePct := 50
	if tot := rep.TotalNoholePositions + rep.TotalHolePositions; tot > 0 {
		noholePct = clampPctInt((float64(rep.TotalNoholePositions) / float64(tot)) * 100.0)
	}

	rec := domain.ColussiGalilProofRecord{
		ProofID:                      rep.ProofID + "_" + genID("cgl")[4:10],
		OrgID:                        org.OrgID,
		ServerID:                     serverID,
		PrimitiveOrdinal:             rep.PrimitiveOrdinal,
		ScannerName:                  rep.ScannerName,
		Preset:                       rep.Preset,
		SignaturesCount:              rep.SignaturesCount,
		StreamBytesN:                 rep.StreamBytesN,
		TotalNoholePositions:         rep.TotalNoholePositions,
		TotalHolePositions:           rep.TotalHolePositions,
		TotalAlignmentsVisited:       rep.TotalAlignmentsVisited,
		TotalWitnessPrefixSkips:      rep.TotalWitnessPrefixSkips,
		TotalByteComparisons:         rep.TotalByteComparisons,
		MaxObservedCompsPerByte:      rep.MaxObservedCompsPerByte,
		TotalMatchesFound:            rep.TotalMatchesFound,
		WarnMatchesCount:             rep.WarnMatchesCount,
		CriticalMatchesCount:         rep.CriticalMatchesCount,
		WeightedRiskScore:            rep.WeightedRiskScore,
		RiskCap:                      rep.RiskCap,
		RiskUtilizationPct:           rep.RiskUtilizationPct,
		ClampedRiskRingPct:           rep.ClampedRiskRingPct,
		ClampedAssurancePct:          clampPctInt(float64(rep.AssuranceScorePct)),
		NoholeRatioPct:               noholePct,
		Colussi3HalvesProvenOK:       rep.Colussi3HalvesProvenOK,
		GalilFourThirdsProvenOK:      rep.GalilFourThirdsProvenOK,
		PartitionBijectionVerifiedOK: rep.PartitionBijectionVerifiedOK,
		BruteForceOracleExactOK:      rep.BruteForceOracleExactOK,
		AssuranceScorePct:            rep.AssuranceScorePct,
		HostAgentVerified:            hostVerified,
		Diagnostic:                   rep.Diagnostic,
		RuleStats:                    stats,
		Verdict:                      rep.Verdict,
		GateColussiGalilSafe:         rep.GateColussiGalilSafe,
		ProofDigestSHA256:            rep.ProofDigestSHA256,
		ProofHeadHex:                 headHex,
		ProofTailHex:                 tailHex,
		CertifiedBy:                  actor.Email,
		CertifiedAt:                  time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableColussiGalilProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.ColussiGalilProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "colussigalil_proof", rec.ProofID, "colussigalil.certify", "allow",
		fmt.Sprintf("ColussiGalil(533rd) %s (%s) verdict=%s comps=%d maxRatio=%.3f host_agent=%v",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalByteComparisons, rec.MaxObservedCompsPerByte, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgColussiGalilProofs lists Colussi-Galil (533rd) proofs newest-first.
func (s *Service) ListOrgColussiGalilProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.ColussiGalilProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "colussigalil.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ColussiGalilProofRecord](ctx, s.Core.DB, domain.TableColussiGalilProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (534th): Cherkassky-Goldberg (1997) Global+Gap Push-Relabel (/networking + HostAgent)
// ============================================================================

// RunCherkasskyGoldbergInput configures a Cherkassky-Goldberg (1997) max-flow/min-cut certification run.
type RunCherkasskyGoldbergInput struct {
	OrgID        string `json:"org_id"`
	ServerID     string `json:"server_id,omitempty"`
	TopologyName string `json:"topology_name"`
	Preset       string `json:"preset"`
}

// RunOrgCherkasskyGoldbergCertify executes Cherkassky-Goldberg (1997) co-verified on HostAgent.
func (s *Service) RunOrgCherkasskyGoldbergCertify(ctx context.Context, actor *domain.User, in RunCherkasskyGoldbergInput) (domain.CherkasskyGoldbergProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "cherkasskygoldberg.certify")
	if err != nil {
		return domain.CherkasskyGoldbergProofRecord{}, err
	}

	spec := cherkasskygoldberg.PresetCherkasskyGoldbergSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TopologyName))
	var rep *cherkasskygoldberg.CherkasskyGoldbergReport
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
			var hResp agent.CertifyHostCherkasskyGoldbergResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostCherkasskyGoldberg", agent.CertifyHostCherkasskyGoldbergReq{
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
		localRep, cErr := cherkasskygoldberg.CertifyCherkasskyGoldberg(spec)
		if cErr != nil {
			return domain.CherkasskyGoldbergProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	cross := make([]domain.CherkasskyGoldbergCrossingRecordItem, len(rep.SaturatedCrossingArcs))
	for i, ca := range rep.SaturatedCrossingArcs {
		cross[i] = domain.CherkasskyGoldbergCrossingRecordItem{
			FromNode:     ca.FromNode,
			ToNode:       ca.ToNode,
			CapacityGbps: ca.CapacityGbps,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	satPct := 50
	if totPushes := rep.SaturatingPushesCount + rep.NonSaturatingPushesCount; totPushes > 0 {
		satPct = clampPctInt((float64(rep.SaturatingPushesCount) / float64(totPushes)) * 100.0)
	}

	rec := domain.CherkasskyGoldbergProofRecord{
		ProofID:                    rep.ProofID + "_" + genID("chg")[4:10],
		OrgID:                      org.OrgID,
		ServerID:                   serverID,
		PrimitiveOrdinal:           rep.PrimitiveOrdinal,
		TopologyName:               rep.TopologyName,
		Preset:                     rep.Preset,
		SourceNode:                 rep.SourceNode,
		SinkNode:                   rep.SinkNode,
		VerticesCount:              rep.VerticesCount,
		DirectedEdgesCount:         rep.DirectedEdgesCount,
		SaturatingPushesCount:      rep.SaturatingPushesCount,
		NonSaturatingPushesCount:   rep.NonSaturatingPushesCount,
		RelabelOperationsCount:     rep.RelabelOperationsCount,
		GlobalRelabelsCount:        rep.GlobalRelabelsCount,
		GapRelabelEventsCount:      rep.GapRelabelEventsCount,
		GapVerticesPrunedCount:     rep.GapVerticesPrunedCount,
		PushRelabelMaxFlowGbps:     rep.PushRelabelMaxFlowGbps,
		CertifiedMinCutGbps:        rep.CertifiedMinCutGbps,
		EdmondsKarpOracleFlowGbps:  rep.EdmondsKarpOracleFlowGbps,
		MinCutTargetGbps:           rep.MinCutTargetGbps,
		PartitionSourceSideS:       rep.PartitionSourceSideS,
		PartitionSinkSideT:         rep.PartitionSinkSideT,
		SaturatedCrossingArcs:      cross,
		RiskUtilizationPct:         rep.RiskUtilizationPct,
		ClampedRiskRingPct:         rep.ClampedRiskRingPct,
		ClampedAssurancePct:        clampPctInt(float64(rep.AssuranceScorePct)),
		SaturatingPushRatioPct:     satPct,
		MaxFlowEqualsMinCutOK:      rep.MaxFlowEqualsMinCutOK,
		FlowConservationValidOK:    rep.FlowConservationValidOK,
		EdmondsKarpExactMatchOK:    rep.EdmondsKarpExactMatchOK,
		AssuranceScorePct:          rep.AssuranceScorePct,
		HostAgentVerified:          hostVerified,
		Diagnostic:                 rep.Diagnostic,
		Verdict:                    rep.Verdict,
		GateCherkasskyGoldbergSafe: rep.GateCherkasskyGoldbergSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		CertifiedBy:                actor.Email,
		CertifiedAt:                time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableCherkasskyGoldbergProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   serverID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.CherkasskyGoldbergProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "cherkasskygoldberg_proof", rec.ProofID, "cherkasskygoldberg.certify", "allow",
		fmt.Sprintf("CherkasskyGoldberg(534th) %s (%s) verdict=%s minCut=%dGbps glob=%d gap=%d host_agent=%v",
			rec.TopologyName, rec.Preset, rec.Verdict, rec.CertifiedMinCutGbps, rec.GlobalRelabelsCount, rec.GapVerticesPrunedCount, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgCherkasskyGoldbergProofs lists Cherkassky-Goldberg (534th) proofs newest-first.
func (s *Service) ListOrgCherkasskyGoldbergProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.CherkasskyGoldbergProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "cherkasskygoldberg.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.CherkasskyGoldbergProofRecord](ctx, s.Core.DB, domain.TableCherkasskyGoldbergProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (535th): Smyth / Bannai Lyndon-Root Maximal Runs (/observability)
// ============================================================================

// RunSmythRunInput configures a Smyth/Bannai Lyndon-root maximal runs scan.
type RunSmythRunInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgSmythRunScan executes Smyth/Bannai Lyndon-root maximal runs analysis.
func (s *Service) RunOrgSmythRunScan(ctx context.Context, actor *domain.User, in RunSmythRunInput) (domain.SmythRunScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "smythrun.scan")
	if err != nil {
		return domain.SmythRunScanRecord{}, err
	}

	spec := smythrun.PresetSmythRunSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := smythrun.ScanSmythRun(spec)
	if err != nil {
		return domain.SmythRunScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	streams := make([]domain.SmythRunStreamRecordItem, len(rep.StreamAudits))
	for i, sa := range rep.StreamAudits {
		streams[i] = domain.SmythRunStreamRecordItem{
			StreamID:              sa.StreamID,
			LengthN:               sa.LengthN,
			Severity:              sa.Severity,
			MaximalRunsCount:      sa.MaximalRunsCount,
			LyndonRootsEvaluated:  sa.LyndonRootsEvaluated,
			MaxRunLength:          sa.MaxRunLength,
			MaxRunPeriodP:         sa.MaxRunPeriodP,
			MaxRunExponent:        sa.MaxRunExponent,
			ExponentSum:           sa.ExponentSum,
			DominantRunRootSample: sa.DominantRunRootSample,
			RunsTheoremRhoLtNOK:   sa.RunsTheoremRhoLtNOK,
			ExponentSumLt3NOK:     sa.ExponentSumLt3NOK,
			RunStormTriggered:     sa.RunStormTriggered,
			BruteForceRunsExactOK: sa.BruteForceRunsExactOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	densityPct := 0
	if rep.TotalTraceBytesN > 0 {
		densityPct = clampPctInt((float64(rep.TotalMaximalRunsCount) / float64(rep.TotalTraceBytesN)) * 100.0)
	}

	rec := domain.SmythRunScanRecord{
		ScanID:                     rep.ScanID + "_" + genID("smr")[4:10],
		OrgID:                      org.OrgID,
		PrimitiveOrdinal:           rep.PrimitiveOrdinal,
		ScannerName:                rep.ScannerName,
		Preset:                     rep.Preset,
		StreamsCount:               rep.StreamsCount,
		TotalTraceBytesN:           rep.TotalTraceBytesN,
		TotalMaximalRunsCount:      rep.TotalMaximalRunsCount,
		TotalLyndonRootsEvaluated:  rep.TotalLyndonRootsEvaluated,
		MaxObservedExponent:        rep.MaxObservedExponent,
		MaxObservedRunLength:       rep.MaxObservedRunLength,
		TriggeredStormStreamsCount: rep.TriggeredStormStreamsCount,
		WarnStreamsCount:           rep.WarnStreamsCount,
		CriticalStreamsCount:       rep.CriticalStreamsCount,
		WeightedAnomalyScore:       rep.WeightedAnomalyScore,
		AnomalyScoreCap:            rep.AnomalyScoreCap,
		ScoreUtilizationPct:        rep.ScoreUtilizationPct,
		ClampedScoreRingPct:        rep.ClampedScoreRingPct,
		ClampedHealthPct:           clampPctInt(float64(rep.HealthScorePct)),
		RunDensityPct:              densityPct,
		RunsTheoremRhoLtNProvenOK:  rep.RunsTheoremRhoLtNProvenOK,
		ExponentSumBound3NOK:       rep.ExponentSumBound3NOK,
		BruteForceOracleExactOK:    rep.BruteForceOracleExactOK,
		HealthScorePct:             rep.HealthScorePct,
		Diagnostic:                 rep.Diagnostic,
		StreamAudits:               streams,
		Verdict:                    rep.Verdict,
		GateSmythRunSafe:           rep.GateSmythRunSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		ScannedBy:                  actor.Email,
		ScannedAt:                  time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSmythRunScans, rec.ScanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.SmythRunScanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "smythrun_scan", rec.ScanID, "smythrun.scan", "allow",
		fmt.Sprintf("SmythRun(535th) %s (%s) verdict=%s runs=%d/%d maxExp=%.2f",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalMaximalRunsCount, rec.TotalTraceBytesN, rec.MaxObservedExponent))
	return rec, nil
}

// ListOrgSmythRunScans lists Smyth/Bannai Lyndon-root maximal runs scans newest-first.
func (s *Service) ListOrgSmythRunScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.SmythRunScanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "smythrun.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.SmythRunScanRecord](ctx, s.Core.DB, domain.TableSmythRunScans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (536th): Borwein (1995) Chebyshev Alternating Series Accelerator (/billing)
// ============================================================================

// RunBorweinInput configures a Borwein (1995) Chebyshev FinOps settlement plan.
type RunBorweinInput struct {
	OrgID       string `json:"org_id"`
	PlannerName string `json:"planner_name"`
	Preset      string `json:"preset"`
}

// RunOrgBorweinSolve executes Borwein (1995) / Cohen-Villegas-Zagier (2000) Chebyshev settlement.
func (s *Service) RunOrgBorweinSolve(ctx context.Context, actor *domain.User, in RunBorweinInput) (domain.BorweinPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "borwein.solve")
	if err != nil {
		return domain.BorweinPlanRecord{}, err
	}

	spec := borwein.PresetBorweinSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PlannerName))
	rep, err := borwein.SolveBorwein(spec)
	if err != nil {
		return domain.BorweinPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	series := make([]domain.BorweinSeriesRecordItem, len(rep.SeriesAudits))
	for i, sa := range rep.SeriesAudits {
		series[i] = domain.BorweinSeriesRecordItem{
			SeriesName:               sa.SeriesName,
			TermsCountN:              sa.TermsCountN,
			RawLastPartialSumUSD:     sa.RawLastPartialSumUSD,
			EulerBinomialSumUSD:      sa.EulerBinomialSumUSD,
			BorweinChebyshevSumUSD:   sa.BorweinChebyshevSumUSD,
			ExactLimitUSD:            sa.ExactLimitUSD,
			RawTailAbsErr:            sa.RawTailAbsErr,
			EulerAbsErr:              sa.EulerAbsErr,
			BorweinChebyshevAbsErr:   sa.BorweinChebyshevAbsErr,
			TheoreticalDecayFactor:   sa.TheoreticalDecayFactor,
			GainOverRawRatio:         sa.GainOverRawRatio,
			GainOverEulerRatio:       sa.GainOverEulerRatio,
			ClampedSpendSharePct:     sa.ClampedSpendSharePct,
			ConvexPositiveWeightsOK:  sa.ConvexPositiveWeightsOK,
			OutperformsEulerAndRawOK: sa.OutperformsEulerAndRawOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.BorweinPlanRecord{
		PlanID:                    rep.PlanID + "_" + genID("brw")[4:10],
		OrgID:                     org.OrgID,
		PrimitiveOrdinal:          rep.PrimitiveOrdinal,
		PlannerName:               rep.PlannerName,
		Preset:                    rep.Preset,
		ChebyshevDecayBase:        rep.ChebyshevDecayBase,
		SeriesCount:               rep.SeriesCount,
		TotalTermsEvaluated:       rep.TotalTermsEvaluated,
		TotalRawLastPartialUSD:    rep.TotalRawLastPartialUSD,
		TotalEulerBinomialUSD:     rep.TotalEulerBinomialUSD,
		TotalBorweinChebyshevUSD:  rep.TotalBorweinChebyshevUSD,
		WindowBudgetCapUSD:        rep.WindowBudgetCapUSD,
		MaxRawTailAbsErr:          rep.MaxRawTailAbsErr,
		MaxEulerAbsErr:            rep.MaxEulerAbsErr,
		MaxBorweinChebyshevAbsErr: rep.MaxBorweinChebyshevAbsErr,
		MinGainOverEulerRatio:     rep.MinGainOverEulerRatio,
		SpendUtilizationPct:       rep.SpendUtilizationPct,
		ClampedSpendRingPct:       rep.ClampedSpendRingPct,
		ClampedAssurancePct:       clampPctInt(float64(rep.AssuranceScorePct)),
		ConvexBarycentricProvenOK: rep.ConvexBarycentricProvenOK,
		BorweinOutperformsEulerOK: rep.BorweinOutperformsEulerOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		Diagnostic:                rep.Diagnostic,
		SeriesAudits:              series,
		Verdict:                   rep.Verdict,
		GateBorweinSafe:           rep.GateBorweinSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		SolvedBy:                  actor.Email,
		SolvedAt:                  time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBorweinPlans, rec.PlanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.BorweinPlanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "borwein_plan", rec.PlanID, "borwein.solve", "allow",
		fmt.Sprintf("Borwein(536th) %s (%s) verdict=%s chebyshev=$%.2f/$%.2f raw=$%.2f",
			rec.PlannerName, rec.Preset, rec.Verdict, rec.TotalBorweinChebyshevUSD, rec.WindowBudgetCapUSD, rec.TotalRawLastPartialUSD))
	return rec, nil
}

// ListOrgBorweinPlans lists Borwein (536th) Chebyshev settlement plans newest-first.
func (s *Service) ListOrgBorweinPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.BorweinPlanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "borwein.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BorweinPlanRecord](ctx, s.Core.DB, domain.TableBorweinPlans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
