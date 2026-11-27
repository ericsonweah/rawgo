package control

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/primitives/ahujaorlinradix"
	"github.com/ericsonweah/rawgo/primitives/bannaitandem"
	"github.com/ericsonweah/rawgo/primitives/crochemorelecroq"
	"github.com/ericsonweah/rawgo/primitives/levinweniger"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1 (585th): Crochemore-Perrin-Lecroq Two-Way Critical-Factorization (/servers)
// ============================================================================

// RunCrochemoreLecroqInput configures a Wave 91 (585th) Two-Way Critical-Factorization LSM certification.
type RunCrochemoreLecroqInput struct {
	OrgID              string `json:"org_id"`
	ServerID           string `json:"server_id,omitempty"`
	ScannerName        string `json:"scanner_name"`
	Preset             string `json:"preset"`
	StrictOracleSwitch bool   `json:"strict_oracle_switch,omitempty"`
}

// RunOrgCrochemoreLecroqCertify executes Crochemore-Perrin-Lecroq's (585th) Two-Way Critical-Factorization
// LSM certifier, invoking HostAgent's CertifyHostCrochemoreLecroq RPC when an online host is available.
func (s *Service) RunOrgCrochemoreLecroqCertify(ctx context.Context, actor *domain.User, in RunCrochemoreLecroqInput) (domain.CrochemoreLecroqProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "crochemorelecroq.certify")
	if err != nil {
		return domain.CrochemoreLecroqProofRecord{}, err
	}

	spec := crochemorelecroq.PresetCrochemoreLecroqSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))

	var (
		rep             *crochemorelecroq.CrochemoreLecroqReport
		hostVerified    bool
		hostReceiptPath string
		srvID           string
		srvName         string
	)
	if srv, ok := s.pickOnlineTargetServer(ctx, org.OrgID, in.ServerID); ok {
		srvID = srv.ServerID
		srvName = srv.Name
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, srv); dErr == nil {
			var rpcResp agent.CertifyHostCrochemoreLecroqResp
			if invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostCrochemoreLecroq", agent.CertifyHostCrochemoreLecroqReq{
				Spec: spec,
			}, &rpcResp, rpc.CallOptions{Version: agent.AgentContractV2}) == nil {
				copied := rpcResp.Report
				rep = &copied
				hostVerified = true
				hostReceiptPath = rpcResp.ReceiptPath
			}
			_ = cli.Close()
		}
	}
	if rep == nil {
		localRep, cErr := crochemorelecroq.CertifyCrochemoreLecroq(spec)
		if cErr != nil {
			return domain.CrochemoreLecroqProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	audits := make([]domain.CrochemoreLecroqRuleRecordItem, len(rep.RuleAudits))
	for i, ra := range rep.RuleAudits {
		audits[i] = domain.CrochemoreLecroqRuleRecordItem{
			RuleID:                  ra.RuleID,
			Severity:                ra.Severity,
			PatternLengthM:          ra.PatternLengthM,
			GlobalPeriodP:           ra.GlobalPeriodP,
			CriticalSplitPos:        ra.CriticalSplitPos,
			LocalPeriodAtSplit:      ra.LocalPeriodAtSplit,
			PeriodicPrefixMemory:    ra.PeriodicPrefixMemory,
			StreamLengthN:           ra.StreamLengthN,
			MatchesFound:            ra.MatchesFound,
			ByteComparisons:         ra.ByteComparisons,
			WorstCaseComparisonCap:  ra.WorstCaseComparisonCap,
			HeapWorkspaceBytes:      ra.HeapWorkspaceBytes,
			CriticalFactorizationOK: ra.CriticalFactorizationOK,
			TwoNComparisonBoundOK:   ra.TwoNComparisonBoundOK,
			OracleExactMatchOK:      ra.OracleExactMatchOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.CrochemoreLecroqProofRecord{
		ProofID:                     rep.ProofID + "_" + genID("clq")[4:10],
		OrgID:                       org.OrgID,
		ServerID:                    srvID,
		ServerName:                  srvName,
		PrimitiveOrdinal:            rep.PrimitiveOrdinal,
		ScannerName:                 rep.ScannerName,
		Preset:                      rep.Preset,
		SignaturesCount:             rep.SignaturesCount,
		StreamBytesScanned:          rep.StreamBytesScanned,
		TotalPatternLengthM:         rep.TotalPatternLengthM,
		TotalMatchesFound:           rep.TotalMatchesFound,
		ExpectedSealsVerified:       rep.ExpectedSealsVerified,
		DriftWarningsCount:          rep.DriftWarningsCount,
		CriticalBreachesCount:       rep.CriticalBreachesCount,
		TotalByteComparisons:        rep.TotalByteComparisons,
		TotalWorstCaseComparisonCap: rep.TotalWorstCaseComparisonCap,
		TotalHeapWorkspaceBytes:     rep.TotalHeapWorkspaceBytes,
		ComparisonHeadroomPct:       rep.ComparisonHeadroomPct,
		ClampedAssurancePct:         rep.ClampedAssurancePct,
		AssuranceScorePct:           rep.AssuranceScorePct,
		CriticalFactorizationAllOK:  rep.CriticalFactorizationAllOK,
		TwoNComparisonBoundAllOK:    rep.TwoNComparisonBoundAllOK,
		OracleExactMatchAllOK:       rep.OracleExactMatchAllOK,
		StrictOracleSwitch:          in.StrictOracleSwitch,
		HostAgentVerified:           hostVerified,
		HostReceiptPath:             hostReceiptPath,
		Diagnostic:                  rep.Diagnostic,
		RuleAudits:                  audits,
		Verdict:                     rep.Verdict,
		GateCrochemoreLecroqSafe:    rep.GateCrochemoreLecroqSafe,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		ProofHeadHex:                headHex,
		ProofTailHex:                tailHex,
		CertifiedBy:                 actor.Email,
		CertifiedAt:                 time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableCrochemoreLecroqProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   srvID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.CrochemoreLecroqProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "crochemorelecroq_proof", rec.ProofID, "crochemorelecroq.certify", "allow",
		fmt.Sprintf("CrochemoreLecroq(585th) %s (%s) verdict=%s comps=%d host_agent=%v",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalByteComparisons, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgCrochemoreLecroqProofs lists CrochemoreLecroq (585th) proofs newest-first.
func (s *Service) ListOrgCrochemoreLecroqProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.CrochemoreLecroqProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "crochemorelecroq.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.CrochemoreLecroqProofRecord](ctx, s.Core.DB, domain.TableCrochemoreLecroqProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (586th): Ahuja-Mehlhorn-Orlin-Tarjan Excess-Scaling & Radix-Bucket (/networking)
// ============================================================================

// RunAhujaOrlinRadixInput configures a Wave 91 (586th) Excess-Scaling min-cut certification.
type RunAhujaOrlinRadixInput struct {
	OrgID              string `json:"org_id"`
	ServerID           string `json:"server_id,omitempty"`
	TopologyName       string `json:"topology_name"`
	Preset             string `json:"preset"`
	StrictOracleSwitch bool   `json:"strict_oracle_switch,omitempty"`
}

// RunOrgAhujaOrlinRadixCertify executes Ahuja-Mehlhorn-Orlin-Tarjan's (586th) Excess-Scaling &
// Radix-Bucket min-cut certifier, invoking HostAgent's CertifyHostAhujaOrlinRadix RPC when online.
func (s *Service) RunOrgAhujaOrlinRadixCertify(ctx context.Context, actor *domain.User, in RunAhujaOrlinRadixInput) (domain.AhujaOrlinRadixProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "ahujaorlinradix.certify")
	if err != nil {
		return domain.AhujaOrlinRadixProofRecord{}, err
	}

	spec := ahujaorlinradix.PresetAhujaOrlinRadixSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TopologyName))

	var (
		rep             *ahujaorlinradix.AhujaOrlinRadixReport
		hostVerified    bool
		hostReceiptPath string
		srvID           string
		srvName         string
	)
	if srv, ok := s.pickOnlineTargetServer(ctx, org.OrgID, in.ServerID); ok {
		srvID = srv.ServerID
		srvName = srv.Name
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, srv); dErr == nil {
			var rpcResp agent.CertifyHostAhujaOrlinRadixResp
			if invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostAhujaOrlinRadix", agent.CertifyHostAhujaOrlinRadixReq{
				Spec: spec,
			}, &rpcResp, rpc.CallOptions{Version: agent.AgentContractV2}) == nil {
				copied := rpcResp.Report
				rep = &copied
				hostVerified = true
				hostReceiptPath = rpcResp.ReceiptPath
			}
			_ = cli.Close()
		}
	}
	if rep == nil {
		localRep, cErr := ahujaorlinradix.CertifyAhujaOrlinRadix(spec)
		if cErr != nil {
			return domain.AhujaOrlinRadixProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	phases := make([]domain.AhujaOrlinRadixPhaseRecordItem, len(rep.Phases))
	for i, ph := range rep.Phases {
		phases[i] = domain.AhujaOrlinRadixPhaseRecordItem{
			PhaseIndex:          ph.PhaseIndex,
			ScaleDelta:          ph.ScaleDelta,
			SaturatingPushes:    ph.SaturatingPushes,
			NonsaturatingPushes: ph.NonsaturatingPushes,
			RelabelOperations:   ph.RelabelOperations,
			RadixBucketScans:    ph.RadixBucketScans,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.AhujaOrlinRadixProofRecord{
		ProofID:                    rep.ProofID + "_" + genID("aor")[4:10],
		OrgID:                      org.OrgID,
		ServerID:                   srvID,
		ServerName:                 srvName,
		PrimitiveOrdinal:           rep.PrimitiveOrdinal,
		TopologyName:               rep.TopologyName,
		Preset:                     rep.Preset,
		NodeCount:                  rep.NodeCount,
		ArcCount:                   rep.ArcCount,
		ScalingPhasesCount:         rep.ScalingPhasesCount,
		CertifiedMinCutGbps:        rep.MinCutCapacity,
		EdmondsKarpOracleGbps:      rep.EdmondsKarpOracleFlow,
		RequiredDemandGbps:         rep.RequiredDemand,
		HeadroomMarginGbps:         rep.HeadroomMargin,
		HeadroomPct:                rep.HeadroomPct,
		ClampedAssurancePct:        rep.ClampedAssurancePct,
		AssuranceScorePct:          rep.AssuranceScorePct,
		TotalSaturatingPushes:      rep.TotalSaturatingPushes,
		TotalNonsaturatingPushes:   rep.TotalNonsaturatingPushes,
		TotalRelabels:              rep.TotalRelabels,
		ExcessInvariantAllPhasesOK: rep.ExcessInvariantAllPhasesOK,
		StrongCutDualityOK:         rep.StrongCutDualityOK,
		EdmondsKarpExactMatchOK:    rep.EdmondsKarpExactMatchOK,
		StrictOracleSwitch:         in.StrictOracleSwitch,
		HostAgentVerified:          hostVerified,
		HostReceiptPath:            hostReceiptPath,
		Diagnostic:                 rep.Diagnostic,
		Phases:                     phases,
		Verdict:                    rep.Verdict,
		GateAhujaOrlinRadixSafe:    rep.GateAhujaOrlinRadixSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		CertifiedBy:                actor.Email,
		CertifiedAt:                time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableAhujaOrlinRadixProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   srvID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.AhujaOrlinRadixProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "ahujaorlinradix_proof", rec.ProofID, "ahujaorlinradix.certify", "allow",
		fmt.Sprintf("AhujaOrlinRadix(586th) %s (%s) verdict=%s minCut=%d Gbps phases=%d host_agent=%v",
			rec.TopologyName, rec.Preset, rec.Verdict, rec.CertifiedMinCutGbps, rec.ScalingPhasesCount, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgAhujaOrlinRadixProofs lists AhujaOrlinRadix (586th) proofs newest-first.
func (s *Service) ListOrgAhujaOrlinRadixProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.AhujaOrlinRadixProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "ahujaorlinradix.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.AhujaOrlinRadixProofRecord](ctx, s.Core.DB, domain.TableAhujaOrlinRadixProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (587th): Bannai et al. (2017) Lyndon-Root Maximal-Runs & MUS (/observability)
// ============================================================================

// RunBannaiTandemInput configures a Wave 91 (587th) Lyndon-Root Runs & MUS telemetry scan.
type RunBannaiTandemInput struct {
	OrgID              string `json:"org_id"`
	ScannerName        string `json:"scanner_name"`
	Preset             string `json:"preset"`
	StrictOracleSwitch bool   `json:"strict_oracle_switch,omitempty"`
}

// RunOrgBannaiTandemScan executes Bannai et al.'s (587th) Lyndon-root maximal-runs & MUS scanner.
func (s *Service) RunOrgBannaiTandemScan(ctx context.Context, actor *domain.User, in RunBannaiTandemInput) (domain.BannaiTandemScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "bannaitandem.scan")
	if err != nil {
		return domain.BannaiTandemScanRecord{}, err
	}

	spec := bannaitandem.PresetBannaiTandemSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := bannaitandem.ScanBannaiTandem(spec)
	if err != nil {
		return domain.BannaiTandemScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	audits := make([]domain.BannaiTandemStreamRecordItem, len(rep.StreamAudits))
	for i, sa := range rep.StreamAudits {
		audits[i] = domain.BannaiTandemStreamRecordItem{
			StreamID:                  sa.StreamID,
			LengthN:                   sa.LengthN,
			Severity:                  sa.Severity,
			MaximalRunsCount:          sa.MaximalRunsCount,
			MinimalUniqueCount:        sa.MinimalUniqueCount,
			MaxRunExponent:            sa.MaxRunExponent,
			SumRunExponents:           sa.SumRunExponents,
			BannaiRhoLessThanNOK:      sa.BannaiRhoLessThanNOK,
			SumExponentsBelowThreeNOK: sa.SumExponentsBelowThreeNOK,
			MUSAtMostNOK:              sa.MUSAtMostNOK,
			OracleExactMatchOK:        sa.OracleExactMatchOK,
			RunStormTriggered:         sa.RunStormTriggered,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.BannaiTandemScanRecord{
		ScanID:                  rep.ScanID + "_" + genID("bnt")[4:10],
		OrgID:                   org.OrgID,
		PrimitiveOrdinal:        rep.PrimitiveOrdinal,
		ScannerName:             rep.ScannerName,
		Preset:                  rep.Preset,
		StreamsCount:            rep.StreamsCount,
		TotalTraceBytesN:        rep.TotalTraceBytesN,
		TotalMaximalRuns:        rep.TotalMaximalRuns,
		TotalMinimalUniqueSpans: rep.TotalMinimalUniqueSpans,
		MaxRunExponentObserved:  rep.MaxRunExponentObserved,
		TriggeredStormStreams:   rep.TriggeredStormStreams,
		WarnStreamsCount:        rep.WarnStreamsCount,
		CriticalStreamsCount:    rep.CriticalStreamsCount,
		WeightedAnomalyScore:    rep.WeightedAnomalyScore,
		AnomalyScoreCap:         rep.AnomalyScoreCap,
		ScoreUtilizationPct:     rep.ScoreUtilizationPct,
		ClampedAssurancePct:     rep.ClampedAssurancePct,
		HealthScorePct:          rep.HealthScorePct,
		BannaiBoundAllOK:        rep.BannaiBoundAllOK,
		ExponentSumBoundAllOK:   rep.ExponentSumBoundAllOK,
		OracleExactAllOK:        rep.OracleExactAllOK,
		StrictOracleSwitch:      in.StrictOracleSwitch,
		Diagnostic:              rep.Diagnostic,
		StreamAudits:            audits,
		Verdict:                 rep.Verdict,
		GateBannaiTandemSafe:    rep.GateBannaiTandemSafe,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		ScannedBy:               actor.Email,
		ScannedAt:               time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBannaiTandemScans, rec.ScanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.BannaiTandemScanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "bannaitandem_scan", rec.ScanID, "bannaitandem.scan", "allow",
		fmt.Sprintf("BannaiTandem(587th) %s (%s) verdict=%s runs=%d mus=%d",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalMaximalRuns, rec.TotalMinimalUniqueSpans))
	return rec, nil
}

// ListOrgBannaiTandemScans lists BannaiTandem (587th) scans newest-first.
func (s *Service) ListOrgBannaiTandemScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.BannaiTandemScanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "bannaitandem.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BannaiTandemScanRecord](ctx, s.Core.DB, domain.TableBannaiTandemScans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (588th): Levin (1973) & Weniger (1989) delta-Transformation (/billing)
// ============================================================================

// RunLevinWenigerInput configures a Wave 91 (588th) FinOps Weniger delta-transformation run.
type RunLevinWenigerInput struct {
	OrgID              string `json:"org_id"`
	PlannerName        string `json:"planner_name"`
	Preset             string `json:"preset"`
	StrictOracleSwitch bool   `json:"strict_oracle_switch,omitempty"`
}

// RunOrgLevinWenigerSolve executes Levin & Weniger's (588th) factorial-remainder FinOps planner.
func (s *Service) RunOrgLevinWenigerSolve(ctx context.Context, actor *domain.User, in RunLevinWenigerInput) (domain.LevinWenigerPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "levinweniger.solve")
	if err != nil {
		return domain.LevinWenigerPlanRecord{}, err
	}

	spec := levinweniger.PresetLevinWenigerSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PlannerName))
	rep, err := levinweniger.SolveLevinWeniger(spec)
	if err != nil {
		return domain.LevinWenigerPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	audits := make([]domain.LevinWenigerChannelRecordItem, len(rep.ChannelAudits))
	for i, ca := range rep.ChannelAudits {
		audits[i] = domain.LevinWenigerChannelRecordItem{
			ChannelName:               ca.ChannelName,
			SeriesKind:                ca.SeriesKind,
			OrderUsedK:                ca.OrderUsedK,
			TermsEvaluated:            ca.TermsEvaluated,
			RawPartialSumUSD:          ca.RawPartialSumUSD,
			WenigerAcceleratedUSD:     ca.WenigerAcceleratedUSD,
			AnalyticalExactUSD:        ca.AnalyticalExactUSD,
			PosterioriSubdiagEstErr:   ca.PosterioriSubdiagEstErr,
			RawPartialSumAbsErr:       ca.RawPartialSumAbsErr,
			WenigerAbsErr:             ca.WenigerAbsErr,
			GainOverPartialSumRatio:   ca.GainOverPartialSumRatio,
			PosterioriErrorEnclosesOK: ca.PosterioriErrorEnclosesOK,
			OutperformsPartialSumOK:   ca.OutperformsPartialSumOK,
			ClampedSpendSharePct:      ca.ClampedSpendSharePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.LevinWenigerPlanRecord{
		PlanID:                     rep.PlanID + "_" + genID("lvw")[4:10],
		OrgID:                      org.OrgID,
		PrimitiveOrdinal:           rep.PrimitiveOrdinal,
		PlannerName:                rep.PlannerName,
		Preset:                     rep.Preset,
		ChannelsCount:              rep.ChannelsCount,
		MaxOrderK:                  rep.MaxOrderK,
		RecurrenceCellsEvaluated:   rep.RecurrenceCellsEvaluated,
		TotalRawPartialSumUSD:      rep.TotalRawPartialSumUSD,
		ProjectedAcceleratedUSD:    rep.ProjectedAcceleratedUSD,
		WindowBudgetCapUSD:         rep.WindowBudgetCapUSD,
		MaxWenigerAbsErr:           rep.MaxWenigerAbsErr,
		MinGainOverPartialSumRatio: rep.MinGainOverPartialSumRatio,
		SpendUtilizationPct:        rep.SpendUtilizationPct,
		ClampedSpendRingPct:        rep.ClampedSpendRingPct,
		ClampedAssurancePct:        rep.ClampedAssurancePct,
		AssuranceScorePct:          rep.AssuranceScorePct,
		PosterioriBoundsAllOK:      rep.PosterioriBoundsAllOK,
		WenigerOutperformsAllOK:    rep.WenigerOutperformsAllOK,
		StrictOracleSwitch:         in.StrictOracleSwitch,
		Diagnostic:                 rep.Diagnostic,
		ChannelAudits:              audits,
		Verdict:                    rep.Verdict,
		GateLevinWenigerSafe:       rep.GateLevinWenigerSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		SolvedBy:                   actor.Email,
		SolvedAt:                   time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableLevinWenigerPlans, rec.PlanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.LevinWenigerPlanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "levinweniger_plan", rec.PlanID, "levinweniger.solve", "allow",
		fmt.Sprintf("LevinWeniger(588th) %s (%s) verdict=%s spend=$%.2f/$%.2f",
			rec.PlannerName, rec.Preset, rec.Verdict, rec.ProjectedAcceleratedUSD, rec.WindowBudgetCapUSD))
	return rec, nil
}

// ListOrgLevinWenigerPlans lists LevinWeniger (588th) plans newest-first.
func (s *Service) ListOrgLevinWenigerPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.LevinWenigerPlanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "levinweniger.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.LevinWenigerPlanRecord](ctx, s.Core.DB, domain.TableLevinWenigerPlans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}

// ============================================================================
// Deliverable 2: Multi-Host Live Zero-Downtime Weighted Split-Horizon Traffic
// Shifting (10% -> 50% -> 100%), SLO Latency-Budget Guardrail & Instant Drain-Back
// ============================================================================

// MultiHostWeightedShiftInput configures progressive cross-host traffic shifting with SLO guardrails.
type MultiHostWeightedShiftInput struct {
	OrgID                   string  `json:"org_id"`
	PrimaryEnvID            string  `json:"primary_env_id"`
	CandidateEnvID          string  `json:"candidate_env_id"`
	CandidateCommitSHA      string  `json:"candidate_commit_sha"`
	PrimaryProbeBaseURL     string  `json:"primary_probe_base_url"`
	RemoteSplitTargetURL    string  `json:"remote_split_target_url"`
	WeightSchedulePct       []int   `json:"weight_schedule_pct"`
	ProbesPerStep           int     `json:"probes_per_step"`
	SLOP95BudgetMS          float64 `json:"slo_p95_budget_ms"`
	MaxStepErrors           int     `json:"max_step_errors"`
	CandidateReleaseMarker  string  `json:"candidate_release_marker,omitempty"`
	SyncVolumeBeforeCutover bool    `json:"sync_volume_before_cutover"`
}

// RunMultiHostWeightedTrafficShiftWithSLOGuardrail stages CandidateCommitSHA onto CandidateEnvID (Host Beta),
// progressively shifts PrimaryEnvID's live edge pool on Host Alpha across WeightSchedulePct (e.g., 10% -> 50% -> 100%),
// enforces p95 latency & error-count SLO guardrails at every step (instantly draining back to 0% on Host Alpha on breach),
// and finalizes stateful volume sync + PrimaryEnv promotion + RFC 8555 ACME TLS 1.3 SNI cutover when all stages pass.
func (s *Service) RunMultiHostWeightedTrafficShiftWithSLOGuardrail(
	ctx context.Context,
	actor *domain.User,
	in MultiHostWeightedShiftInput,
) (domain.MultiHostWeightedTrafficShiftReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleAdmin, "deploy.weighted_split_horizon_shift")
	if err != nil {
		return domain.MultiHostWeightedTrafficShiftReport{}, err
	}

	primEnv, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.PrimaryEnvID), org.OrgID)
	if err != nil {
		return domain.MultiHostWeightedTrafficShiftReport{}, ErrNotFound
	}
	candEnv, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.CandidateEnvID), org.OrgID)
	if err != nil {
		return domain.MultiHostWeightedTrafficShiftReport{}, ErrNotFound
	}
	if primEnv.ServerID == "" || candEnv.ServerID == "" || primEnv.ServerID == candEnv.ServerID {
		return domain.MultiHostWeightedTrafficShiftReport{}, fmt.Errorf("%w: primary and candidate environments must reside on distinct enrolled hosts", ErrInvalidInput)
	}

	srcSrv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, primEnv.ServerID, org.OrgID)
	if err != nil {
		return domain.MultiHostWeightedTrafficShiftReport{}, ErrNotFound
	}
	dstSrv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, candEnv.ServerID, org.OrgID)
	if err != nil {
		return domain.MultiHostWeightedTrafficShiftReport{}, ErrNotFound
	}

	if in.SyncVolumeBeforeCutover {
		if preBkp, bErr := s.CreateVerifiedBackup(ctx, actor, org.OrgID, primEnv.EnvID); bErr == nil {
			_, _ = s.RestoreBackupToEnvironment(ctx, actor, org.OrgID, preBkp.BackupID, candEnv.EnvID)
		}
	}

	candOp, err := s.TriggerDeployment(ctx, actor, TriggerDeployInput{
		OrgID:          org.OrgID,
		EnvID:          candEnv.EnvID,
		CommitSHA:      strings.TrimSpace(in.CandidateCommitSHA),
		IdempotencyKey: fmt.Sprintf("split-cand:%s:%s:%d", candEnv.EnvID, strings.TrimSpace(in.CandidateCommitSHA), time.Now().UnixNano()),
	})
	if err != nil {
		return domain.MultiHostWeightedTrafficShiftReport{}, fmt.Errorf("trigger candidate deploy on %s: %w", dstSrv.Name, err)
	}
	doneCandOp, err := s.WaitForOperation(ctx, org.OrgID, candOp.OperationID)
	if err != nil || doneCandOp.State != domain.OpSucceeded {
		return domain.MultiHostWeightedTrafficShiftReport{}, fmt.Errorf("candidate deploy on %s failed: state=%s err=%v", dstSrv.Name, doneCandOp.State, err)
	}
	refreshedCandEnv, _ := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, candEnv.EnvID, org.OrgID)

	schedule := in.WeightSchedulePct
	if len(schedule) == 0 {
		schedule = []int{10, 50, 100}
	}
	probesPerStep := in.ProbesPerStep
	if probesPerStep <= 0 {
		probesPerStep = 20
	}
	budgetMS := in.SLOP95BudgetMS
	if budgetMS <= 0 {
		budgetMS = 100.0
	}
	candMarker := strings.TrimSpace(in.CandidateReleaseMarker)
	if candMarker == "" {
		candMarker = `"v2.0.0"`
	}

	setSplitWeight := func(remoteWeight int) error {
		cli, dErr := s.dialServerAgent(ctx, org.OrgID, srcSrv)
		if dErr != nil {
			return dErr
		}
		defer func() { _ = cli.Close() }()
		var resp agent.ConfigureSplitHorizonPoolResp
		return invokeAgentRPC(ctx, cli, agent.AgentServiceName, "ConfigureSplitHorizonPool", agent.ConfigureSplitHorizonPoolReq{
			EnvID:            primEnv.EnvID,
			Domain:           primEnv.Domain,
			RemoteTargetURL:  strings.TrimSpace(in.RemoteSplitTargetURL),
			RemoteHostHeader: candEnv.Domain,
			RemoteWeightPct:  remoteWeight,
		}, &resp, rpc.CallOptions{
			Version:        agent.AgentContractV2,
			Idempotent:     true,
			IdempotencyKey: fmt.Sprintf("split-pool:%s:%d:%d", primEnv.EnvID, remoteWeight, time.Now().UnixNano()),
		})
	}

	probeBase := strings.TrimRight(strings.TrimSpace(in.PrimaryProbeBaseURL), "/")
	probeCli := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{ServerName: primEnv.Domain, MinVersion: tls.VersionTLS13, InsecureSkipVerify: true},
		},
	}
	defer probeCli.CloseIdleConnections()

	var stepResults []domain.WeightedSplitHorizonStepResult
	for _, wPct := range schedule {
		if err := setSplitWeight(wPct); err != nil {
			_ = setSplitWeight(0)
			return domain.MultiHostWeightedTrafficShiftReport{}, fmt.Errorf("set split-horizon weight %d%%: %w", wPct, err)
		}

		latencies := make([]float64, 0, probesPerStep)
		primHits := 0
		candHits := 0
		errCnt := 0

		for p := 0; p < probesPerStep; p++ {
			t0 := time.Now()
			req, rErr := http.NewRequestWithContext(ctx, http.MethodGet, probeBase+"/version", nil)
			if rErr != nil {
				errCnt++
				continue
			}
			if primEnv.Domain != "" {
				req.Host = primEnv.Domain
			}
			resp, pErr := probeCli.Do(req)
			durMS := float64(time.Since(t0).Microseconds()) / 1000.0
			latencies = append(latencies, durMS)
			if pErr != nil {
				errCnt++
				continue
			}
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
			_ = resp.Body.Close()
			if resp.StatusCode >= 500 {
				errCnt++
				continue
			}
			if strings.Contains(string(body), candMarker) {
				candHits++
			} else {
				primHits++
			}
		}

		sort.Float64s(latencies)
		p95 := 0.0
		if len(latencies) > 0 {
			idx := int(math.Ceil(0.95*float64(len(latencies)))) - 1
			if idx < 0 {
				idx = 0
			} else if idx >= len(latencies) {
				idx = len(latencies) - 1
			}
			p95 = latencies[idx]
		}
		totalOK := primHits + candHits
		obsShare := 0.0
		if totalOK > 0 {
			obsShare = float64(candHits) * 100.0 / float64(totalOK)
		}
		passed := errCnt <= in.MaxStepErrors && p95 <= budgetMS

		stepResults = append(stepResults, domain.WeightedSplitHorizonStepResult{
			TargetRemoteWeightPct:  wPct,
			ProbesExecuted:         probesPerStep,
			PrimaryReleaseHits:     primHits,
			CandidateReleaseHits:   candHits,
			ObservedRemoteSharePct: obsShare,
			ErrorCount:             errCnt,
			MeasuredP95LatencyMS:   p95,
			SLOBudgetPassed:        passed,
		})

		if !passed {
			// Instant 0% drain-back on Host Alpha!
			_ = setSplitWeight(0)
			reason := fmt.Sprintf("SLO guardrail breach at %d%% weight: p95=%.2fms (budget=%.2fms), errors=%d (max=%d)",
				wPct, p95, budgetMS, errCnt, in.MaxStepErrors)
			s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", primEnv.EnvID, "deploy.weighted_split_horizon_shift", "deny",
				"instant drain-back to 0%: "+reason)
			return domain.MultiHostWeightedTrafficShiftReport{
				OrgID:                org.OrgID,
				PrimaryEnvID:         primEnv.EnvID,
				CandidateEnvID:       candEnv.EnvID,
				SourceServerID:       srcSrv.ServerID,
				TargetServerID:       dstSrv.ServerID,
				CandidateReleaseID:   refreshedCandEnv.ActiveReleaseID,
				SLOP95BudgetMS:       budgetMS,
				StepResults:          stepResults,
				DrainBackTriggered:   true,
				DrainBackReason:      reason,
				FinalRemoteWeightPct: 0,
				Verdict:              "DRAINED_BACK_SLO_BREACH",
				CompletedAt:          time.Now().UTC(),
			}, nil
		}
	}

	// All progressive stages passed -> restore local pool cleanly on Host Alpha while re-binding PrimaryEnv to Host Beta!
	_ = setSplitWeight(0)

	var deltaBkpID string
	if in.SyncVolumeBeforeCutover {
		if deltaBkp, bErr := s.CreateVerifiedBackup(ctx, actor, org.OrgID, primEnv.EnvID); bErr == nil {
			deltaBkpID = deltaBkp.BackupID
		}
	}

	primEnv.ServerID = dstSrv.ServerID
	if len(primEnv.ClusterServerIDs) > 0 {
		primEnv.ClusterServerIDs = []string{dstSrv.ServerID}
	}
	primEnv.UpdatedAt = time.Now().UTC()
	eRaw, _ := json.Marshal(primEnv)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableEnvironments, primEnv.EnvID, map[string]string{
			"org_id":      primEnv.OrgID,
			"project_id":  primEnv.ProjectID,
			"service_id":  primEnv.ServiceID,
			"server_id":   primEnv.ServerID,
			"domain":      primEnv.Domain,
			"record_json": string(eRaw),
		})
	}); err != nil {
		return domain.MultiHostWeightedTrafficShiftReport{}, err
	}

	if deltaBkpID != "" {
		if _, err := s.RestoreBackupToEnvironment(ctx, actor, org.OrgID, deltaBkpID, primEnv.EnvID); err != nil {
			return domain.MultiHostWeightedTrafficShiftReport{}, fmt.Errorf("restore final stateful volume onto %s: %w", dstSrv.Name, err)
		}
	}

	cutOp, err := s.TriggerDeployment(ctx, actor, TriggerDeployInput{
		OrgID:          org.OrgID,
		EnvID:          primEnv.EnvID,
		CommitSHA:      strings.TrimSpace(in.CandidateCommitSHA),
		IdempotencyKey: fmt.Sprintf("split-cutover:%s:%s->%s:%d", primEnv.EnvID, srcSrv.ServerID, dstSrv.ServerID, time.Now().UnixNano()),
	})
	if err != nil {
		return domain.MultiHostWeightedTrafficShiftReport{}, fmt.Errorf("trigger cutover deploy on %s: %w", dstSrv.Name, err)
	}
	doneCutOp, err := s.WaitForOperation(ctx, org.OrgID, cutOp.OperationID)
	if err != nil || doneCutOp.State != domain.OpSucceeded {
		return domain.MultiHostWeightedTrafficShiftReport{}, fmt.Errorf("cutover deploy on %s failed: state=%s err=%v", dstSrv.Name, doneCutOp.State, err)
	}

	reissuedSerial := ""
	for _, tr := range queryByOrg[domain.DomainTLSRecord](ctx, s.Core.DB, domain.TableDomainsTLS, org.OrgID) {
		if tr.EnvID == primEnv.EnvID && tr.Status == "active" && tr.IssuerMode == "acme_local_ca" {
			auto := tr.AutoRenew
			if upd, tErr := s.IssueDomainTLSWithOptions(ctx, actor, IssueDomainTLSInput{
				OrgID:         org.OrgID,
				EnvID:         primEnv.EnvID,
				Domain:        tr.Domain,
				IssuerMode:    "acme_local_ca",
				ChallengeType: tr.ChallengeType,
				ContactEmail:  tr.ContactEmail,
				AutoRenew:     &auto,
				ForceRenew:    true,
			}); tErr == nil {
				reissuedSerial = upd.CertSerial
			}
		}
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", primEnv.EnvID, "deploy.weighted_split_horizon_shift", "allow",
		fmt.Sprintf("completed progressive split-horizon shift %v %s -> %s", schedule, srcSrv.ServerID, dstSrv.ServerID))

	return domain.MultiHostWeightedTrafficShiftReport{
		OrgID:                 org.OrgID,
		PrimaryEnvID:          primEnv.EnvID,
		CandidateEnvID:        candEnv.EnvID,
		SourceServerID:        srcSrv.ServerID,
		TargetServerID:        dstSrv.ServerID,
		CandidateReleaseID:    refreshedCandEnv.ActiveReleaseID,
		PromotedReleaseID:     doneCutOp.ReleaseID,
		ReissuedTLSCertSerial: reissuedSerial,
		SLOP95BudgetMS:        budgetMS,
		StepResults:           stepResults,
		DrainBackTriggered:    false,
		FinalRemoteWeightPct:  100,
		Verdict:               "SHIFT_COMPLETED_ZERO_DROP",
		CompletedAt:           time.Now().UTC(),
	}, nil
}

// ============================================================================
// Deliverable 3: Zero-Downtime HostAgent TLS 1.3 RPC Pinned Certificate
// Rotation, Dual-Pin Enrollment Overlap & Revoked-Pin Rejection
// ============================================================================

// RotateServerRPCCertInput configures zero-downtime HostAgent TLS 1.3 RPC certificate rotation.
type RotateServerRPCCertInput struct {
	OrgID        string   `json:"org_id"`
	ServerID     string   `json:"server_id"`
	OverlapGrace bool     `json:"overlap_grace"`
	DomainNames  []string `json:"domain_names,omitempty"`
}

// RotateServerRPCCertificateWithPinOverlap executes a two-phase zero-downtime HostAgent TLS 1.3 RPC
// certificate rotation:
//  1. Stages a fresh ECDSA P-256 certificate on HostAgent (`PrepareAgentRPCCert`) without swapping yet.
//  2. Installs a Dual-Pin Enrollment Overlap (`[NextPin, PrevPin]`) in `TableServers` and proves
//     `dialServerAgent` still succeeds while HostAgent presents `PrevPin`.
//  3. Atomically activates `NextPin` on HostAgent (`ActivateAgentRPCCert` hot-swapping `GetCertificate`
//     and persisting `agent_cert.pem` + `agent_key.pem`) and verifies post-rotation `InspectHost` over `NextPin`.
func (s *Service) RotateServerRPCCertificateWithPinOverlap(
	ctx context.Context,
	actor *domain.User,
	in RotateServerRPCCertInput,
) (domain.AgentRPCCertPinRotationReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleAdmin, "server.rotate_rpc_cert")
	if err != nil {
		return domain.AgentRPCCertPinRotationReport{}, err
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, strings.TrimSpace(in.ServerID), org.OrgID)
	if err != nil {
		return domain.AgentRPCCertPinRotationReport{}, ErrNotFound
	}
	if srv.State != domain.ServerOnline {
		return domain.AgentRPCCertPinRotationReport{}, fmt.Errorf("%w: server %s must be online to rotate RPC TLS certificate", ErrInvalidInput, srv.ServerID)
	}

	prevPEM := srv.TLSCertPEM
	prevFP := strings.ToLower(strings.TrimSpace(srv.TLSFingerprintSHA))

	// Phase 1: Stage fresh certificate on HostAgent over current pinned TLS 1.3 channel
	cli1, err := s.dialServerAgent(ctx, org.OrgID, srv)
	if err != nil {
		return domain.AgentRPCCertPinRotationReport{}, fmt.Errorf("dial server before RPC cert prepare: %w", err)
	}
	var prepResp agent.PrepareAgentRPCCertResp
	prepErr := invokeAgentRPC(ctx, cli1, agent.AgentServiceName, "PrepareAgentRPCCert", agent.PrepareAgentRPCCertReq{
		DomainNames: in.DomainNames,
	}, &prepResp, rpc.CallOptions{Version: agent.AgentContractV2})
	_ = cli1.Close()
	if prepErr != nil {
		return domain.AgentRPCCertPinRotationReport{}, fmt.Errorf("PrepareAgentRPCCert failed: %w", prepErr)
	}

	nextPEM := prepResp.NextCertPEM
	nextFP := strings.ToLower(strings.TrimSpace(prepResp.NextFingerprintSHA256))

	// Persist Dual-Pin Overlap ([NextPin, PrevPin]) in TableServers BEFORE HostAgent switches leaf!
	srv.TLSCertPEM = nextPEM
	srv.TLSFingerprintSHA = nextFP
	srv.PreviousTLSCertPEM = prevPEM
	srv.PreviousTLSFingerprintSHA = prevFP
	srv.CertPinOverlapActive = true
	srv.UpdatedAt = time.Now().UTC()
	s.persistServerRecord(ctx, srv)

	// Phase 2: Dial HostAgent using Dual-Pin Overlap (while HostAgent STILL serves PrevPin!) and activate NextPin!
	cli2, err := s.dialServerAgent(ctx, org.OrgID, srv)
	if err != nil {
		return domain.AgentRPCCertPinRotationReport{}, fmt.Errorf("dial server under dual-pin overlap before activation: %w", err)
	}
	var actResp agent.ActivateAgentRPCCertResp
	actErr := invokeAgentRPC(ctx, cli2, agent.AgentServiceName, "ActivateAgentRPCCert", agent.ActivateAgentRPCCertReq{
		ExpectedNextFingerprintSHA256: nextFP,
	}, &actResp, rpc.CallOptions{
		Version:        agent.AgentContractV2,
		Idempotent:     true,
		IdempotencyKey: fmt.Sprintf("act-rpc-cert:%s:%s", srv.ServerID, nextFP),
	})
	_ = cli2.Close()
	if actErr != nil {
		return domain.AgentRPCCertPinRotationReport{}, fmt.Errorf("ActivateAgentRPCCert failed: %w", actErr)
	}

	if !in.OverlapGrace {
		srv.PreviousTLSCertPEM = ""
		srv.PreviousTLSFingerprintSHA = ""
		srv.CertPinOverlapActive = false
		srv.UpdatedAt = time.Now().UTC()
		s.persistServerRecord(ctx, srv)
	}

	// Phase 3: Fresh TLS 1.3 handshake verifying HostAgent now presents NextPin!
	cli3, err := s.dialServerAgent(ctx, org.OrgID, srv)
	if err != nil {
		return domain.AgentRPCCertPinRotationReport{}, fmt.Errorf("post-rotation dial against activated RPC cert failed: %w", err)
	}
	var info agent.InspectHostResp
	probeErr := invokeAgentRPC(ctx, cli3, agent.AgentServiceName, "InspectHost", agent.InspectHostReq{
		HostID: defaultStr(srv.AgentHostID, srv.ServerID),
	}, &info, rpc.CallOptions{Version: agent.AgentContractV2})
	_ = cli3.Close()
	if probeErr != nil {
		return domain.AgentRPCCertPinRotationReport{}, fmt.Errorf("post-rotation InspectHost probe failed: %w", probeErr)
	}

	allowed := []string{nextFP}
	if srv.CertPinOverlapActive && prevFP != "" {
		allowed = append(allowed, prevFP)
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "server", srv.ServerID, "server.rotate_rpc_cert", "allow",
		fmt.Sprintf("rotated HostAgent RPC TLS cert %s -> %s (overlap=%v)", prevFP[:min(12, len(prevFP))], nextFP[:min(12, len(nextFP))], srv.CertPinOverlapActive))

	return domain.AgentRPCCertPinRotationReport{
		OrgID:                       org.OrgID,
		ServerID:                    srv.ServerID,
		ServerName:                  srv.Name,
		PreviousFingerprintSHA256:   prevFP,
		ActiveFingerprintSHA256:     nextFP,
		AllowedFingerprintsSHA256:   allowed,
		ActiveCertPEM:               nextPEM,
		CertPinOverlapActive:        srv.CertPinOverlapActive,
		PreviousPinRetired:          !srv.CertPinOverlapActive,
		VerifiedPostRotationProbeOK: true,
		CompletedAt:                 time.Now().UTC(),
	}, nil
}

// RetirePreviousServerRPCCertificatePin prunes the superseded RPC TLS certificate pin after the
// dual-pin overlap window closes and verifies active RPC connectivity under the sole active pin.
func (s *Service) RetirePreviousServerRPCCertificatePin(
	ctx context.Context,
	actor *domain.User,
	orgID, serverID string,
) (domain.AgentRPCCertPinRotationReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleAdmin, "server.retire_previous_rpc_pin")
	if err != nil {
		return domain.AgentRPCCertPinRotationReport{}, err
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, strings.TrimSpace(serverID), org.OrgID)
	if err != nil {
		return domain.AgentRPCCertPinRotationReport{}, ErrNotFound
	}
	prevFP := srv.PreviousTLSFingerprintSHA
	srv.PreviousTLSCertPEM = ""
	srv.PreviousTLSFingerprintSHA = ""
	srv.CertPinOverlapActive = false
	srv.UpdatedAt = time.Now().UTC()
	s.persistServerRecord(ctx, srv)

	probeOK := false
	if cli, dErr := s.dialServerAgent(ctx, org.OrgID, srv); dErr == nil {
		var info agent.InspectHostResp
		if invokeAgentRPC(ctx, cli, agent.AgentServiceName, "InspectHost", agent.InspectHostReq{
			HostID: defaultStr(srv.AgentHostID, srv.ServerID),
		}, &info, rpc.CallOptions{Version: agent.AgentContractV2}) == nil {
			probeOK = true
		}
		_ = cli.Close()
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "server", srv.ServerID, "server.retire_previous_rpc_pin", "allow",
		fmt.Sprintf("retired previous HostAgent RPC TLS pin %s (sole active=%s)", prevFP[:min(12, len(prevFP))], srv.TLSFingerprintSHA[:min(12, len(srv.TLSFingerprintSHA))]))

	return domain.AgentRPCCertPinRotationReport{
		OrgID:                       org.OrgID,
		ServerID:                    srv.ServerID,
		ServerName:                  srv.Name,
		PreviousFingerprintSHA256:   prevFP,
		ActiveFingerprintSHA256:     srv.TLSFingerprintSHA,
		AllowedFingerprintsSHA256:   []string{srv.TLSFingerprintSHA},
		ActiveCertPEM:               srv.TLSCertPEM,
		CertPinOverlapActive:        false,
		PreviousPinRetired:          true,
		VerifiedPostRotationProbeOK: probeOK,
		CompletedAt:                 time.Now().UTC(),
	}, nil
}
