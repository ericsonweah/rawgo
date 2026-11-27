package control

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/primitives/acme"
	"github.com/ericsonweah/rawgo/primitives/brezinskiepsilon"
	"github.com/ericsonweah/rawgo/primitives/gasieniecgalil"
	"github.com/ericsonweah/rawgo/primitives/goldbergblocking"
	"github.com/ericsonweah/rawgo/primitives/radoszewskiruns"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1 (573rd): Gąsieniec-Plandowski-Rytter & Galil-Seiferas Scanner (/servers + HostAgent)
// ============================================================================

// RunGasieniecGalilInput configures a Wave 88 (573rd) constant-space k-period decomposition scan.
type RunGasieniecGalilInput struct {
	OrgID              string `json:"org_id"`
	ServerID           string `json:"server_id,omitempty"`
	ScannerName        string `json:"scanner_name"`
	Preset             string `json:"preset"`
	StrictOracleSwitch bool   `json:"strict_oracle_switch,omitempty"`
}

// RunOrgGasieniecGalilCertify executes Gąsieniec-Galil's (573rd) constant-space k-period scanner
// and co-verifies on the enrolled HostAgent when online.
func (s *Service) RunOrgGasieniecGalilCertify(ctx context.Context, actor *domain.User, in RunGasieniecGalilInput) (domain.GasieniecGalilProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "gasieniecgalil.certify")
	if err != nil {
		return domain.GasieniecGalilProofRecord{}, err
	}

	spec := gasieniecgalil.PresetGasieniecGalilSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := gasieniecgalil.CertifyGasieniecGalil(spec)
	if err != nil {
		return domain.GasieniecGalilProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	hostVerified := false
	resolvedSrvID := strings.TrimSpace(in.ServerID)
	servers := queryByOrg[domain.Server](ctx, s.Core.DB, domain.TableServers, org.OrgID)
	var targetSrv *domain.Server
	for i := range servers {
		if resolvedSrvID != "" && servers[i].ServerID == resolvedSrvID {
			targetSrv = &servers[i]
			break
		}
		if resolvedSrvID == "" && servers[i].State == domain.ServerOnline {
			targetSrv = &servers[i]
			resolvedSrvID = servers[i].ServerID
			break
		}
	}
	if targetSrv != nil && targetSrv.State == domain.ServerOnline {
		if rpcCli, derr := s.dialServerAgent(ctx, org.OrgID, *targetSrv); derr == nil {
			var hResp agent.CertifyHostGasieniecGalilResp
			if invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "CertifyHostGasieniecGalil",
				agent.CertifyHostGasieniecGalilReq{Spec: spec}, &hResp,
				rpc.CallOptions{Version: agent.AgentContractV2}) == nil &&
				hResp.Report.ProofDigestSHA256 == rep.ProofDigestSHA256 {
				hostVerified = true
			}
			_ = rpcCli.Close()
		}
	}

	stats := make([]domain.GasieniecGalilRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		stats[i] = domain.GasieniecGalilRuleRecordItem{
			SigID:                 rs.SigID,
			Pattern:               rs.Pattern,
			PatternLenM:           rs.PatternLenM,
			ExactMinPeriodP:       rs.ExactMinPeriodP,
			DecompSplitS:          rs.DecompSplitS,
			SuffixCritEll:         rs.SuffixCritEll,
			SuffixPeriodicCase:    rs.SuffixPeriodicCase,
			Severity:              rs.Severity,
			ByteComparisons:       rs.ByteComparisons,
			DecompPrefixSkips:     rs.DecompPrefixSkips,
			WitnessFastRejects:    rs.WitnessFastRejects,
			WindowShifts:          rs.WindowShifts,
			MatchesFound:          rs.MatchesFound,
			ComparisonsPerByte:    rs.ComparisonsPerByte,
			ConstantWorkspaceOK:   rs.ConstantWorkspaceOK,
			TwoNComparisonBoundOK: rs.TwoNComparisonBoundOK,
			OracleExactMatchOK:    rs.OracleExactMatchOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.GasieniecGalilProofRecord{
		ProofID:                 rep.ProofID + "_" + genID("ggl")[4:10],
		OrgID:                   org.OrgID,
		ServerID:                resolvedSrvID,
		PrimitiveOrdinal:        rep.PrimitiveOrdinal,
		ScannerName:             rep.ScannerName,
		Preset:                  rep.Preset,
		SignaturesCount:         rep.SignaturesCount,
		StreamBytesN:            rep.StreamBytesN,
		TotalByteComparisons:    rep.TotalByteComparisons,
		TotalDecompPrefixSkips:  rep.TotalDecompPrefixSkips,
		TotalWitnessFastRejects: rep.TotalWitnessFastRejects,
		TotalWindowShifts:       rep.TotalWindowShifts,
		MaxCompsPerByte:         rep.MaxCompsPerByte,
		TotalHeapWorkspaceBytes: rep.TotalHeapWorkspaceBytes,
		TotalMatchesFound:       rep.TotalMatchesFound,
		WarnMatchesCount:        rep.WarnMatchesCount,
		CriticalMatchesCount:    rep.CriticalMatchesCount,
		WeightedRiskScore:       rep.WeightedRiskScore,
		RiskCap:                 rep.RiskCap,
		RiskUtilizationPct:      rep.RiskUtilizationPct,
		ClampedRiskRingPct:      rep.ClampedRiskRingPct,
		ClampedAssurancePct:     clampPctInt(float64(rep.AssuranceScorePct)),
		ConstantWorkspaceAllOK:  rep.ConstantWorkspaceAllOK,
		TwoNComparisonAllOK:     rep.TwoNComparisonAllOK,
		BruteForceOracleExactOK: rep.BruteForceOracleExactOK,
		AssuranceScorePct:       rep.AssuranceScorePct,
		HostAgentVerified:       hostVerified,
		StrictOracleSwitch:      in.StrictOracleSwitch,
		Diagnostic:              rep.Diagnostic,
		RuleStats:               stats,
		Verdict:                 rep.Verdict,
		GateGasieniecGalilSafe:  rep.GateGasieniecGalilSafe,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		CertifiedBy:             actor.Email,
		CertifiedAt:             time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableGasieniecGalilProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   resolvedSrvID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.GasieniecGalilProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "gasieniecgalil_proof", rec.ProofID, "gasieniecgalil.certify", "allow",
		fmt.Sprintf("GasieniecGalil(573rd) %s (%s) verdict=%s comps=%d rejects=%d host=%v",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalByteComparisons, rec.TotalWitnessFastRejects, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgGasieniecGalilProofs lists Gąsieniec-Galil (573rd) proofs newest-first.
func (s *Service) ListOrgGasieniecGalilProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.GasieniecGalilProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "gasieniecgalil.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.GasieniecGalilProofRecord](ctx, s.Core.DB, domain.TableGasieniecGalilProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (574th): Goldberg & Rao (1998) Binary-Length Blocking Flow (/networking + HostAgent)
// ============================================================================

// RunGoldbergBlockingInput configures a Goldberg-Rao (574th) binary-length blocking-flow run.
type RunGoldbergBlockingInput struct {
	OrgID              string `json:"org_id"`
	ServerID           string `json:"server_id,omitempty"`
	TopologyName       string `json:"topology_name"`
	Preset             string `json:"preset"`
	StrictOracleSwitch bool   `json:"strict_oracle_switch,omitempty"`
}

// RunOrgGoldbergBlockingCertify executes Goldberg & Rao's (574th) binary-length blocking-flow
// & min-cut certifier and co-verifies on the enrolled HostAgent when online.
func (s *Service) RunOrgGoldbergBlockingCertify(ctx context.Context, actor *domain.User, in RunGoldbergBlockingInput) (domain.GoldbergBlockingProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "goldbergblocking.certify")
	if err != nil {
		return domain.GoldbergBlockingProofRecord{}, err
	}

	spec := goldbergblocking.PresetGoldbergBlockingSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TopologyName))
	rep, err := goldbergblocking.CertifyGoldbergBlocking(spec)
	if err != nil {
		return domain.GoldbergBlockingProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	hostVerified := false
	resolvedSrvID := strings.TrimSpace(in.ServerID)
	servers := queryByOrg[domain.Server](ctx, s.Core.DB, domain.TableServers, org.OrgID)
	var targetSrv *domain.Server
	for i := range servers {
		if resolvedSrvID != "" && servers[i].ServerID == resolvedSrvID {
			targetSrv = &servers[i]
			break
		}
		if resolvedSrvID == "" && servers[i].State == domain.ServerOnline {
			targetSrv = &servers[i]
			resolvedSrvID = servers[i].ServerID
			break
		}
	}
	if targetSrv != nil && targetSrv.State == domain.ServerOnline {
		if rpcCli, derr := s.dialServerAgent(ctx, org.OrgID, *targetSrv); derr == nil {
			var hResp agent.CertifyHostGoldbergBlockingResp
			if invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "CertifyHostGoldbergBlocking",
				agent.CertifyHostGoldbergBlockingReq{Spec: spec}, &hResp,
				rpc.CallOptions{Version: agent.AgentContractV2}) == nil &&
				hResp.Report.ProofDigestSHA256 == rep.ProofDigestSHA256 {
				hostVerified = true
			}
			_ = rpcCli.Close()
		}
	}

	crossing := make([]domain.GoldbergBlockingCrossingRecordItem, len(rep.SaturatedCrossingArcs))
	for i, c := range rep.SaturatedCrossingArcs {
		crossing[i] = domain.GoldbergBlockingCrossingRecordItem{
			FromNode:     c.FromNode,
			ToNode:       c.ToNode,
			CapacityGbps: c.CapacityGbps,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.GoldbergBlockingProofRecord{
		ProofID:                     rep.ProofID + "_" + genID("grb")[4:10],
		OrgID:                       org.OrgID,
		ServerID:                    resolvedSrvID,
		PrimitiveOrdinal:            rep.PrimitiveOrdinal,
		TopologyName:                rep.TopologyName,
		Preset:                      rep.Preset,
		SourceNode:                  rep.SourceNode,
		SinkNode:                    rep.SinkNode,
		VerticesCount:               rep.VerticesCount,
		DirectedEdgesCount:          rep.DirectedEdgesCount,
		LambdaDistanceBound:         rep.LambdaDistanceBound,
		DeltaScalingEpochs:          rep.DeltaScalingEpochs,
		BinaryLengthPhases:          rep.BinaryLengthPhases,
		ZeroLengthEdgesAssigned:     rep.ZeroLengthEdgesAssigned,
		ContractedZeroLengthSCCs:    rep.ContractedZeroLengthSCCs,
		BlockingAugmentations:       rep.BlockingAugmentations,
		CertifiedMaxFlowGbps:        rep.CertifiedMaxFlowGbps,
		CertifiedMinCutGbps:         rep.CertifiedMinCutGbps,
		EdmondsKarpOracleFlowGbps:   rep.EdmondsKarpOracleFlowGbps,
		DemandFloorGbps:             rep.DemandFloorGbps,
		PartitionSourceSideS:        rep.PartitionSourceSideS,
		PartitionSinkSideT:          rep.PartitionSinkSideT,
		SaturatedCrossingArcs:       crossing,
		RiskUtilizationPct:          rep.RiskUtilizationPct,
		ClampedRiskRingPct:          rep.ClampedRiskRingPct,
		ClampedAssurancePct:         clampPctInt(float64(rep.AssuranceScorePct)),
		MaxFlowEqualsMinCutOK:       rep.MaxFlowEqualsMinCutOK,
		FlowConservationValidOK:     rep.FlowConservationValidOK,
		BinaryLengthInvariantsAllOK: rep.BinaryLengthInvariantsAllOK,
		EdmondsKarpExactMatchOK:     rep.EdmondsKarpExactMatchOK,
		AssuranceScorePct:           rep.AssuranceScorePct,
		HostAgentVerified:           hostVerified,
		StrictOracleSwitch:          in.StrictOracleSwitch,
		Diagnostic:                  rep.Diagnostic,
		Verdict:                     rep.Verdict,
		GateGoldbergBlockingSafe:    rep.GateGoldbergBlockingSafe,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		ProofHeadHex:                headHex,
		ProofTailHex:                tailHex,
		CertifiedBy:                 actor.Email,
		CertifiedAt:                 time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableGoldbergBlockingProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   resolvedSrvID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.GoldbergBlockingProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "goldbergblocking_proof", rec.ProofID, "goldbergblocking.certify", "allow",
		fmt.Sprintf("GoldbergBlocking(574th) %s (%s) verdict=%s minCut=%d/%d Gbps zeroSCCs=%d host=%v",
			rec.TopologyName, rec.Preset, rec.Verdict, rec.CertifiedMinCutGbps, rec.DemandFloorGbps, rec.ContractedZeroLengthSCCs, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgGoldbergBlockingProofs lists Goldberg-Rao (574th) proofs newest-first.
func (s *Service) ListOrgGoldbergBlockingProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.GoldbergBlockingProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "goldbergblocking.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.GoldbergBlockingProofRecord](ctx, s.Core.DB, domain.TableGoldbergBlockingProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (575th): Radoszewski & Rytter Cubic-Runs & Internal Periodicity (/observability)
// ============================================================================

// RunRadoszewskiRunsInput configures a Radoszewski-Rytter (575th) Cubic-Runs scan.
type RunRadoszewskiRunsInput struct {
	OrgID              string `json:"org_id"`
	ScannerName        string `json:"scanner_name"`
	Preset             string `json:"preset"`
	StrictOracleSwitch bool   `json:"strict_oracle_switch,omitempty"`
}

// RunOrgRadoszewskiRunsScan executes Radoszewski & Rytter's (575th) Cubic-Runs & Internal-Periodicity scanner.
func (s *Service) RunOrgRadoszewskiRunsScan(ctx context.Context, actor *domain.User, in RunRadoszewskiRunsInput) (domain.RadoszewskiRunsScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "radoszewskiruns.scan")
	if err != nil {
		return domain.RadoszewskiRunsScanRecord{}, err
	}

	spec := radoszewskiruns.PresetRadoszewskiRunsSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := radoszewskiruns.ScanRadoszewskiRuns(spec)
	if err != nil {
		return domain.RadoszewskiRunsScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	streams := make([]domain.RadoszewskiStreamRecordItem, len(rep.StreamAudits))
	for i, sa := range rep.StreamAudits {
		streams[i] = domain.RadoszewskiStreamRecordItem{
			StreamID:                      sa.StreamID,
			LengthN:                       sa.LengthN,
			Severity:                      sa.Severity,
			MaximalRunsCount:              sa.MaximalRunsCount,
			CubicRunsCount:                sa.CubicRunsCount,
			MaxRunExponent:                sa.MaxRunExponent,
			InternalAPQueriesChecked:      sa.InternalAPQueriesChecked,
			CubicRunsBoundHalfNOK:         sa.CubicRunsBoundHalfNOK,
			RunsLessThanNOK:               sa.RunsLessThanNOK,
			InternalArithmeticProgExactOK: sa.InternalArithmeticProgExactOK,
			OracleExactMatchOK:            sa.OracleExactMatchOK,
			CubicStormTriggered:           sa.CubicStormTriggered,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.RadoszewskiRunsScanRecord{
		ScanID:                      rep.ScanID + "_" + genID("rdr")[4:10],
		OrgID:                       org.OrgID,
		PrimitiveOrdinal:            rep.PrimitiveOrdinal,
		ScannerName:                 rep.ScannerName,
		Preset:                      rep.Preset,
		StreamsCount:                rep.StreamsCount,
		TotalTraceBytesN:            rep.TotalTraceBytesN,
		TotalMaximalRuns:            rep.TotalMaximalRuns,
		TotalCubicRuns:              rep.TotalCubicRuns,
		TotalInternalAPQueries:      rep.TotalInternalAPQueries,
		MaxObservedExponent:         rep.MaxObservedExponent,
		TriggeredStormStreams:       rep.TriggeredStormStreams,
		WarnStreamsCount:            rep.WarnStreamsCount,
		CriticalStreamsCount:        rep.CriticalStreamsCount,
		WeightedAnomalyScore:        rep.WeightedAnomalyScore,
		AnomalyScoreCap:             rep.AnomalyScoreCap,
		ScoreUtilizationPct:         rep.ScoreUtilizationPct,
		ClampedScoreRingPct:         rep.ClampedScoreRingPct,
		ClampedHealthPct:            clampPctInt(float64(rep.HealthScorePct)),
		CubicRunsHalfNBoundAllOK:    rep.CubicRunsHalfNBoundAllOK,
		RunsLessThanNAllOK:          rep.RunsLessThanNAllOK,
		InternalAPWitnessExactAllOK: rep.InternalAPWitnessExactAllOK,
		BruteForceOracleExactAllOK:  rep.BruteForceOracleExactAllOK,
		HealthScorePct:              rep.HealthScorePct,
		StrictOracleSwitch:          in.StrictOracleSwitch,
		Diagnostic:                  rep.Diagnostic,
		StreamAudits:                streams,
		Verdict:                     rep.Verdict,
		GateRadoszewskiRunsSafe:     rep.GateRadoszewskiRunsSafe,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		ProofHeadHex:                headHex,
		ProofTailHex:                tailHex,
		ScannedBy:                   actor.Email,
		ScannedAt:                   time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableRadoszewskiRunsScans, rec.ScanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.RadoszewskiRunsScanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "radoszewskiruns_scan", rec.ScanID, "radoszewskiruns.scan", "allow",
		fmt.Sprintf("RadoszewskiRuns(575th) %s (%s) verdict=%s cubics=%d runs=%d",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalCubicRuns, rec.TotalMaximalRuns))
	return rec, nil
}

// ListOrgRadoszewskiRunsScans lists Radoszewski-Rytter (575th) scans newest-first.
func (s *Service) ListOrgRadoszewskiRunsScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.RadoszewskiRunsScanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "radoszewskiruns.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.RadoszewskiRunsScanRecord](ctx, s.Core.DB, domain.TableRadoszewskiRunsScans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (576th): Brezinski-Wynn Samelson Coupled Vector Epsilon (/billing)
// ============================================================================

// RunBrezinskiEpsilonInput configures a Brezinski-Wynn (576th) coupled vector epsilon FinOps solve.
type RunBrezinskiEpsilonInput struct {
	OrgID              string `json:"org_id"`
	PlannerName        string `json:"planner_name"`
	Preset             string `json:"preset"`
	StrictOracleSwitch bool   `json:"strict_oracle_switch,omitempty"`
}

// RunOrgBrezinskiEpsilonSolve executes Brezinski & Wynn's (576th) Samelson-inverse vector epsilon solver.
func (s *Service) RunOrgBrezinskiEpsilonSolve(ctx context.Context, actor *domain.User, in RunBrezinskiEpsilonInput) (domain.BrezinskiEpsilonPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "brezinskiepsilon.solve")
	if err != nil {
		return domain.BrezinskiEpsilonPlanRecord{}, err
	}

	spec := brezinskiepsilon.PresetBrezinskiEpsilonSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PlannerName))
	rep, err := brezinskiepsilon.SolveBrezinskiEpsilon(spec)
	if err != nil {
		return domain.BrezinskiEpsilonPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	channels := make([]domain.BrezinskiEpsilonChannelRecordItem, len(rep.ChannelAudits))
	for i, ca := range rep.ChannelAudits {
		channels[i] = domain.BrezinskiEpsilonChannelRecordItem{
			ChannelName:               ca.ChannelName,
			CouplingRegime:            ca.CouplingRegime,
			TermsCountN:               ca.TermsCountN,
			SelectedEvenOrder2M:       ca.SelectedEvenOrder2M,
			RawLastPartialSumUSD:      ca.RawLastPartialSumUSD,
			ScalarAitkenDelta2USD:     ca.ScalarAitkenDelta2USD,
			VectorEpsilonExtrapolated: ca.VectorEpsilonExtrapolated,
			ExactLimitUSD:             ca.ExactLimitUSD,
			RawTailAbsErr:             ca.RawTailAbsErr,
			ScalarAitkenAbsErr:        ca.ScalarAitkenAbsErr,
			VectorEpsilonAbsErr:       ca.VectorEpsilonAbsErr,
			GainOverRawRatio:          ca.GainOverRawRatio,
			GainOverScalarAitkenRatio: ca.GainOverScalarAitkenRatio,
			ClampedSpendSharePct:      ca.ClampedSpendSharePct,
			OutperformsScalarAitkenOK: ca.OutperformsScalarAitkenOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.BrezinskiEpsilonPlanRecord{
		PlanID:                        rep.PlanID + "_" + genID("bze")[4:10],
		OrgID:                         org.OrgID,
		PrimitiveOrdinal:              rep.PrimitiveOrdinal,
		PlannerName:                   rep.PlannerName,
		Preset:                        rep.Preset,
		VectorDimensionD:              rep.VectorDimensionD,
		SequenceLengthN:               rep.SequenceLengthN,
		SelectedEvenColumnOrder2M:     rep.SelectedEvenColumnOrder2M,
		SamelsonInversionsCount:       rep.SamelsonInversionsCount,
		TotalRawLastPartialUSD:        rep.TotalRawLastPartialUSD,
		ProjectedMonthlySpendUSD:      rep.ProjectedMonthlySpendUSD,
		WindowBudgetCapUSD:            rep.WindowBudgetCapUSD,
		VectorL2RawAbsErr:             rep.VectorL2RawAbsErr,
		VectorL2AitkenAbsErr:          rep.VectorL2AitkenAbsErr,
		VectorL2EpsilonAbsErr:         rep.VectorL2EpsilonAbsErr,
		MinGainOverAitkenRatio:        rep.MinGainOverAitkenRatio,
		SpendUtilizationPct:           rep.SpendUtilizationPct,
		ClampedSpendRingPct:           rep.ClampedSpendRingPct,
		ClampedAssurancePct:           clampPctInt(float64(rep.AssuranceScorePct)),
		SamelsonInvolutionExactAllOK:  rep.SamelsonInvolutionExactAllOK,
		VectorEpsilonOutperformsAllOK: rep.VectorEpsilonOutperformsAllOK,
		AssuranceScorePct:             rep.AssuranceScorePct,
		StrictOracleSwitch:            in.StrictOracleSwitch,
		Diagnostic:                    rep.Diagnostic,
		ChannelAudits:                 channels,
		Verdict:                       rep.Verdict,
		GateBrezinskiEpsilonSafe:      rep.GateBrezinskiEpsilonSafe,
		ProofDigestSHA256:             rep.ProofDigestSHA256,
		ProofHeadHex:                  headHex,
		ProofTailHex:                  tailHex,
		SolvedBy:                      actor.Email,
		SolvedAt:                      time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBrezinskiEpsilonPlans, rec.PlanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.BrezinskiEpsilonPlanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "brezinskiepsilon_plan", rec.PlanID, "brezinskiepsilon.solve", "allow",
		fmt.Sprintf("BrezinskiEpsilon(576th) %s (%s) verdict=%s vecSpend=$%.2f/$%.2f raw=$%.2f",
			rec.PlannerName, rec.Preset, rec.Verdict, rec.ProjectedMonthlySpendUSD, rec.WindowBudgetCapUSD, rec.TotalRawLastPartialUSD))
	return rec, nil
}

// ListOrgBrezinskiEpsilonPlans lists Brezinski-Wynn (576th) coupled vector epsilon plans newest-first.
func (s *Service) ListOrgBrezinskiEpsilonPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.BrezinskiEpsilonPlanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "brezinskiepsilon.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BrezinskiEpsilonPlanRecord](ctx, s.Core.DB, domain.TableBrezinskiEpsilonPlans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}

// ============================================================================
// Deliverable 2: Multi-Host Managed Backing-Service Primary-Replica Promotion,
// Stale-Primary Fencing & Zero-Drop Workload Re-Bind
// ============================================================================

// PromoteManagedBackingReplicaInput configures cross-host primary-to-replica promotion for Redis or Encrypted SQLite.
type PromoteManagedBackingReplicaInput struct {
	OrgID                  string   `json:"org_id"`
	PrimaryBackingID       string   `json:"primary_backing_id"`
	ReplicaServerID        string   `json:"replica_server_id"`
	ReplicaBackingID       string   `json:"replica_backing_id,omitempty"`
	SnapshotBackupID       string   `json:"snapshot_backup_id,omitempty"`
	FenceStalePrimary      bool     `json:"fence_stale_primary"`
	RebindEnvIDs           []string `json:"rebind_env_ids,omitempty"`
	RestartReboundWorkloads bool    `json:"restart_rebound_workloads"`
}

// PromoteManagedBackingReplicaAndRebindWorkloads promotes a standby customer host (ReplicaServerID)
// to become the authoritative primary for a managed Redis MiniServer or AES-256-GCM Encrypted SQLite backing service:
//  1. Captures a fresh SHA-256-verified online snapshot from PrimaryBackingID when SnapshotBackupID is omitted.
//  2. Provisions an isolated replica backing service on ReplicaServerID (when ReplicaBackingID is omitted)
//     and hydrates the verified snapshot onto ReplicaServerID (automatically rekeying encrypted SQLite to the replica's fresh cipher key).
//  3. Fences the stale primary on StalePrimaryServerID via TeardownBackingService RPC so split-brain writes/reads fail closed.
//  4. Re-binds Vault & environment secrets (REDIS_URL/REDIS_PASSWORD or DATABASE_URL/SQLITE_HEXKEY) across linked workloads
//     and restarts active releases cleanly without dropping sibling traffic.
func (s *Service) PromoteManagedBackingReplicaAndRebindWorkloads(
	ctx context.Context,
	actor *domain.User,
	in PromoteManagedBackingReplicaInput,
) (domain.ManagedBackingPromotionReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleAdmin, "backing.promote_replica")
	if err != nil {
		return domain.ManagedBackingPromotionReport{}, err
	}
	primary, err := getScopedByID[domain.BackingServiceRecord](ctx, s.Core.DB, domain.TableBackingServices, strings.TrimSpace(in.PrimaryBackingID), org.OrgID)
	if err != nil {
		return domain.ManagedBackingPromotionReport{}, ErrNotFound
	}
	replicaSrv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, strings.TrimSpace(in.ReplicaServerID), org.OrgID)
	if err != nil {
		return domain.ManagedBackingPromotionReport{}, ErrNotFound
	}
	if replicaSrv.ServerID == primary.ServerID {
		return domain.ManagedBackingPromotionReport{}, fmt.Errorf("%w: replica_server_id must differ from primary server %s", ErrInvalidInput, primary.ServerID)
	}

	var primarySecret string
	if secMap, serr := s.Vault.GetTenantSecret(org.OrgID, org.OrgID, primary.VaultSecretPath); serr == nil {
		primarySecret = secMap["secret"]
	}

	// 1. Obtain SHA-256-verified snapshot of primary backing service
	var bkp domain.BackupRecord
	if strings.TrimSpace(in.SnapshotBackupID) != "" {
		bkp, err = getScopedByID[domain.BackupRecord](ctx, s.Core.DB, domain.TableBackups, strings.TrimSpace(in.SnapshotBackupID), org.OrgID)
		if err != nil {
			return domain.ManagedBackingPromotionReport{}, ErrNotFound
		}
	} else {
		_, bkp, err = s.SnapshotBackingService(ctx, actor, org.OrgID, primary.BackingID)
		if err != nil {
			return domain.ManagedBackingPromotionReport{}, fmt.Errorf("capture pre-promotion backing snapshot: %w", err)
		}
	}

	// 2. Provision or locate replica backing service on ReplicaServerID & hydrate snapshot
	var promoted domain.BackingServiceRecord
	if strings.TrimSpace(in.ReplicaBackingID) != "" {
		promoted, err = getScopedByID[domain.BackingServiceRecord](ctx, s.Core.DB, domain.TableBackingServices, strings.TrimSpace(in.ReplicaBackingID), org.OrgID)
		if err != nil {
			return domain.ManagedBackingPromotionReport{}, ErrNotFound
		}
		if promoted.ServerID != replicaSrv.ServerID || promoted.Engine != primary.Engine {
			return domain.ManagedBackingPromotionReport{}, fmt.Errorf("%w: replica backing service mismatch", ErrInvalidInput)
		}
	} else {
		promoted, err = s.ProvisionBackingService(ctx, actor, ProvisionBackingServiceInput{
			OrgID:     org.OrgID,
			ProjectID: primary.ProjectID,
			ServerID:  replicaSrv.ServerID,
			Name:      primary.Name + "-promoted",
			Engine:    primary.Engine,
		})
		if err != nil {
			return domain.ManagedBackingPromotionReport{}, fmt.Errorf("provision standby backing service on %s: %w", replicaSrv.Name, err)
		}
	}

	restoreResp, err := s.RestoreBackingServiceSnapshot(ctx, actor, org.OrgID, promoted.BackingID, bkp.BackupID, primarySecret, false)
	if err != nil {
		return domain.ManagedBackingPromotionReport{}, fmt.Errorf("hydrate replica backing service on %s: %w", replicaSrv.Name, err)
	}

	// 3. Fence stale primary on old server so split-brain clients are deterministically rejected
	fenced := false
	if in.FenceStalePrimary {
		if oldSrv, serr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, primary.ServerID, org.OrgID); serr == nil && oldSrv.RPCAddr != "" {
			if cli, derr := s.dialServerAgent(ctx, org.OrgID, oldSrv); derr == nil {
				var tdResp agent.TeardownBackingServiceResp
				if invokeAgentRPC(ctx, cli, agent.AgentServiceName, "TeardownBackingService", agent.TeardownBackingServiceReq{
					BackingID: primary.BackingID,
				}, &tdResp, rpc.CallOptions{Version: agent.AgentContractV2}) == nil {
					fenced = true
				}
				_ = cli.Close()
			}
		}
		now := time.Now().UTC()
		primary.Status = "fenced_demoted"
		primary.UpdatedAt = now
		rawPrim, _ := json.Marshal(primary)
		_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
			return txUpsertMap(tx, domain.TableBackingServices, primary.BackingID, map[string]string{
				"org_id":      primary.OrgID,
				"server_id":   primary.ServerID,
				"engine":      primary.Engine,
				"record_json": string(rawPrim),
			})
		})
	}

	// 4. Re-bind Vault & linked workload secrets to the promoted replica credentials
	secMap, err := s.Vault.GetTenantSecret(org.OrgID, org.OrgID, promoted.VaultSecretPath)
	if err != nil {
		return domain.ManagedBackingPromotionReport{}, err
	}
	newConnURL := secMap["connection_url"]
	newSecret := secMap["secret"]

	targetEnvSet := make(map[string]struct{})
	if strings.TrimSpace(primary.LinkedEnvID) != "" {
		targetEnvSet[strings.TrimSpace(primary.LinkedEnvID)] = struct{}{}
	}
	for _, eid := range in.RebindEnvIDs {
		if clean := strings.TrimSpace(eid); clean != "" {
			targetEnvSet[clean] = struct{}{}
		}
	}
	var reboundEnvs []string
	for eid := range targetEnvSet {
		reboundEnvs = append(reboundEnvs, eid)
	}
	sort.Strings(reboundEnvs)

	if len(reboundEnvs) > 0 && promoted.LinkedEnvID == "" {
		promoted.LinkedEnvID = reboundEnvs[0]
	}
	promoted.Status = "running"
	promoted.UpdatedAt = time.Now().UTC()
	rawProm, _ := json.Marshal(promoted)
	_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBackingServices, promoted.BackingID, map[string]string{
			"org_id":      promoted.OrgID,
			"server_id":   promoted.ServerID,
			"engine":      promoted.Engine,
			"record_json": string(rawProm),
		})
	})

	for _, eid := range reboundEnvs {
		_, _ = s.PutEnvSecret(ctx, actor, org.OrgID, eid, promoted.ConnectionEnvKey, newConnURL)
		if promoted.AuthSecretKey != "" {
			_, _ = s.PutEnvSecret(ctx, actor, org.OrgID, eid, promoted.AuthSecretKey, newSecret)
		}
		if in.RestartReboundWorkloads {
			if env, eErr := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, eid, org.OrgID); eErr == nil && env.ActiveReleaseID != "" {
				if _, rErr := s.RestartEnvironment(ctx, actor, org.OrgID, env.EnvID); rErr != nil {
					return domain.ManagedBackingPromotionReport{}, fmt.Errorf("restart rebound environment %s: %w", env.Name, rErr)
				}
			}
		}
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "backing_service", promoted.BackingID, "backing.promote_replica", "allow",
		fmt.Sprintf("promoted %s backing %s -> %s on %s (fenced=%v, rebound=%v)",
			promoted.Engine, primary.BackingID, promoted.BackingID, replicaSrv.Name, fenced, reboundEnvs))

	return domain.ManagedBackingPromotionReport{
		OrgID:                org.OrgID,
		Engine:               promoted.Engine,
		PrimaryBackingID:     primary.BackingID,
		PromotedBackingID:    promoted.BackingID,
		StalePrimaryServerID: primary.ServerID,
		PromotedServerID:     replicaSrv.ServerID,
		SnapshotBackupID:     bkp.BackupID,
		SnapshotSHA256:       bkp.SHA256,
		HydratedBytes:        restoreResp.RestoredBytes,
		HydratedKeysCount:    restoreResp.KeysRestored,
		StalePrimaryFenced:   fenced,
		PromotedEndpointAddr: promoted.EndpointAddr,
		ReboundEnvIDs:        reboundEnvs,
		CompletedAt:          time.Now().UTC(),
	}, nil
}

// ============================================================================
// Deliverable 3: Zero-Downtime ACME CA Hierarchy Rotation, Dual-Chain Trust Bundle
// & Live TLS 1.3 SNI Leaf Re-Issuance Without Active Connection Drops
// ============================================================================

// RotateACMECAHierarchyInput configures a live ACME Root + Intermediate CA rotation and leaf re-issuance.
type RotateACMECAHierarchyInput struct {
	OrgID                         string        `json:"org_id"`
	CertificateTTL                time.Duration `json:"certificate_ttl,omitempty"`
	RetirePreviousRootImmediately bool          `json:"retire_previous_root_immediately"`
}

func certFingerprintSHA256(cert *x509.Certificate) string {
	if cert == nil {
		return ""
	}
	sum := sha256.Sum256(cert.Raw)
	return hex.EncodeToString(sum[:])
}

func encodeCertPEM(cert *x509.Certificate) string {
	if cert == nil {
		return ""
	}
	var buf bytes.Buffer
	_ = pem.Encode(&buf, &pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})
	return buf.String()
}

// ActiveACMERootCertificate returns a copy of the control plane's currently active LocalTestCA Root X.509 certificate.
func (s *Service) ActiveACMERootCertificate() *x509.Certificate {
	s.acmeCAMu.RLock()
	cur := s.localACMECA
	s.acmeCAMu.RUnlock()
	if cur == nil {
		return nil
	}
	return cur.RootCertificate()
}

// ActiveACMEDualRootPool returns an *x509.CertPool containing the active ACME Root CA plus any non-retired overlap roots.
func (s *Service) ActiveACMEDualRootPool() *x509.CertPool {
	pool := x509.NewCertPool()
	s.acmeCAMu.RLock()
	cur := s.localACMECA
	retired := append([]*x509.Certificate(nil), s.retiredACMERoots...)
	s.acmeCAMu.RUnlock()
	if cur != nil {
		if rc := cur.RootCertificate(); rc != nil {
			pool.AddCert(rc)
		}
	}
	for _, r := range retired {
		if r != nil {
			pool.AddCert(r)
		}
	}
	return pool
}

// RotateOrgACMECAHierarchyAndReissueLeaves stands up a fresh ECDSA P-256 Root + Intermediate ACME v2 CA,
// publishes the Dual-Root Trust Bundle (PrevRoot + NewRoot) during live re-issuance, re-issues every active
// acme_local_ca X.509 certificate in orgID via live RFC 8555 challenge validation, hot-swaps SNI keypairs
// on all cluster HostAgents without dropping in-flight TLS 1.3 connections, and optionally retires the old CA root.
func (s *Service) RotateOrgACMECAHierarchyAndReissueLeaves(
	ctx context.Context,
	actor *domain.User,
	in RotateACMECAHierarchyInput,
) (domain.ACMECAHierarchyRotationReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleAdmin, "tls.rotate_ca_hierarchy")
	if err != nil {
		return domain.ACMECAHierarchyRotationReport{}, err
	}

	ttl := in.CertificateTTL
	if ttl <= 0 {
		ttl = 90 * 24 * time.Hour
	}

	newCA, err := acme.StartLocalTestCA(acme.LocalTestCAConfig{
		DNS01Lookup:    s.dns01Solver.Lookup,
		CertificateTTL: ttl,
	})
	if err != nil {
		return domain.ACMECAHierarchyRotationReport{}, err
	}

	s.acmeCAMu.Lock()
	prevCA := s.localACMECA
	var prevRoot *x509.Certificate
	prevDirURL := ""
	if prevCA != nil {
		prevRoot = prevCA.RootCertificate()
		prevDirURL = prevCA.DirectoryURL()
		s.retiredACMERoots = append(s.retiredACMERoots, prevRoot)
		s.retiredACMECAs = append(s.retiredACMECAs, prevCA)
	}
	s.localACMECA = newCA
	s.acmeCAMu.Unlock()

	newRoot := newCA.RootCertificate()
	newRootPEM := encodeCertPEM(newRoot)
	prevRootPEM := encodeCertPEM(prevRoot)
	dualBundlePEM := prevRootPEM + newRootPEM

	prevSerials := make(map[string]string)
	newSerials := make(map[string]string)
	var reissued []string

	records := queryByOrg[domain.DomainTLSRecord](ctx, s.Core.DB, domain.TableDomainsTLS, org.OrgID)
	sort.Slice(records, func(i, j int) bool { return records[i].Domain < records[j].Domain })

	for _, rec := range records {
		if rec.Status != "active" || rec.IssuerMode != "acme_local_ca" {
			continue
		}
		prevSerials[rec.Domain] = rec.CertSerial
		auto := rec.AutoRenew
		updated, iErr := s.IssueDomainTLSWithOptions(ctx, actor, IssueDomainTLSInput{
			OrgID:         org.OrgID,
			EnvID:         rec.EnvID,
			Domain:        rec.Domain,
			IssuerMode:    "acme_local_ca",
			ChallengeType: rec.ChallengeType,
			ContactEmail:  rec.ContactEmail,
			AutoRenew:     &auto,
			ForceRenew:    true,
		})
		if iErr != nil {
			return domain.ACMECAHierarchyRotationReport{}, fmt.Errorf("re-issue leaf for %s under new ACME CA: %w", rec.Domain, iErr)
		}
		newSerials[rec.Domain] = updated.CertSerial
		reissued = append(reissued, rec.Domain)
	}

	retiredNow := false
	if in.RetirePreviousRootImmediately {
		s.acmeCAMu.Lock()
		var remainingCAs []*acme.LocalTestCA
		for _, ca := range s.retiredACMECAs {
			if ca != nil {
				_ = ca.Close()
			}
		}
		s.retiredACMECAs = remainingCAs
		s.retiredACMERoots = nil
		s.acmeCAMu.Unlock()
		retiredNow = true
	}

	if len(reissued) == 0 {
		return domain.ACMECAHierarchyRotationReport{}, errors.New("control: no active acme_local_ca certificates found in organization to rotate")
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "organization", org.OrgID, "tls.rotate_ca_hierarchy", "allow",
		fmt.Sprintf("rotated ACME CA hierarchy (%s -> %s), re-issued %d leaves (%v), retiredOldRoot=%v",
			shortSHA(certFingerprintSHA256(prevRoot)), shortSHA(certFingerprintSHA256(newRoot)), len(reissued), reissued, retiredNow))

	return domain.ACMECAHierarchyRotationReport{
		OrgID:                     org.OrgID,
		PrevDirectoryURL:          prevDirURL,
		NewDirectoryURL:           newCA.DirectoryURL(),
		PrevRootFingerprintSHA256: certFingerprintSHA256(prevRoot),
		NewRootFingerprintSHA256:  certFingerprintSHA256(newRoot),
		DualTrustBundlePEM:        dualBundlePEM,
		NewRootOnlyPEM:            newRootPEM,
		PrevRootRetired:           retiredNow,
		ReissuedDomains:           reissued,
		PrevSerialByDomain:        prevSerials,
		NewSerialByDomain:         newSerials,
		CompletedAt:               time.Now().UTC(),
	}, nil
}
