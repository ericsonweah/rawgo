package control

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/vcs"
	"github.com/ericsonweah/rawgo/primitives/brezinskilevin"
	"github.com/ericsonweah/rawgo/primitives/colussihancart"
	"github.com/ericsonweah/rawgo/primitives/goldbergtarjanradix"
	"github.com/ericsonweah/rawgo/primitives/mainlorentzsquares"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ErrWebhookReplayWindowExpired is returned when a webhook timestamp is missing or outside the allowed replay window.
var ErrWebhookReplayWindowExpired = errors.New("control: webhook timestamp missing or outside replay guard window")

// ============================================================================
// Pillar 1 (589th): Colussi (1991) & Hancart Partitioned No-Backup LSM (/servers)
// ============================================================================

// RunColussiHancartInput configures a Wave 92 (589th) Colussi-Hancart partitioned LSM certification.
type RunColussiHancartInput struct {
	OrgID              string `json:"org_id"`
	ServerID           string `json:"server_id,omitempty"`
	ScannerName        string `json:"scanner_name"`
	Preset             string `json:"preset"`
	StrictOracleSwitch bool   `json:"strict_oracle_switch,omitempty"`
}

// RunOrgColussiHancartCertify executes Colussi & Hancart's (589th) <= 3/2 N partitioned LSM certifier,
// invoking HostAgent's CertifyHostColussiHancart RPC when an online host is available.
func (s *Service) RunOrgColussiHancartCertify(ctx context.Context, actor *domain.User, in RunColussiHancartInput) (domain.ColussiHancartProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "colussihancart.certify")
	if err != nil {
		return domain.ColussiHancartProofRecord{}, err
	}

	spec := colussihancart.PresetColussiHancartSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))

	var (
		rep             *colussihancart.ColussiHancartReport
		hostVerified    bool
		hostReceiptPath string
		srvID           string
		srvName         string
	)
	if srv, ok := s.pickOnlineTargetServer(ctx, org.OrgID, in.ServerID); ok {
		srvID = srv.ServerID
		srvName = srv.Name
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, srv); dErr == nil {
			var rpcResp agent.CertifyHostColussiHancartResp
			if invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostColussiHancart", agent.CertifyHostColussiHancartReq{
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
		localRep, cErr := colussihancart.CertifyColussiHancart(spec)
		if cErr != nil {
			return domain.ColussiHancartProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	audits := make([]domain.ColussiHancartRuleRecordItem, len(rep.RuleAudits))
	for i, ra := range rep.RuleAudits {
		audits[i] = domain.ColussiHancartRuleRecordItem{
			RuleID:                 ra.RuleID,
			Severity:               ra.Severity,
			PatternLengthM:         ra.PatternLengthM,
			GlobalPeriodP:          ra.GlobalPeriodP,
			NoHolesCount:           ra.NoHolesCount,
			HolesCount:             ra.HolesCount,
			StreamLengthN:          ra.StreamLengthN,
			MatchesFound:           ra.MatchesFound,
			ByteComparisons:        ra.ByteComparisons,
			WorstCaseComparisonCap: ra.WorstCaseComparisonCap,
			HeapWorkspaceBytes:     ra.HeapWorkspaceBytes,
			PartitionBijectionOK:   ra.PartitionBijectionOK,
			ThreeHalvesNBoundOK:    ra.ThreeHalvesNBoundOK,
			OracleExactMatchOK:     ra.OracleExactMatchOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.ColussiHancartProofRecord{
		ProofID:                     rep.ProofID + "_" + genID("chp")[4:10],
		OrgID:                       org.OrgID,
		ServerID:                    srvID,
		ServerName:                  srvName,
		PrimitiveOrdinal:            rep.PrimitiveOrdinal,
		ScannerName:                 rep.ScannerName,
		Preset:                      rep.Preset,
		SignaturesCount:             rep.SignaturesCount,
		StreamBytesScanned:          rep.StreamBytesScanned,
		TotalPatternLengthM:         rep.TotalPatternLengthM,
		TotalNoHolesCount:           rep.TotalNoHolesCount,
		TotalHolesCount:             rep.TotalHolesCount,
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
		PartitionBijectionAllOK:     rep.PartitionBijectionAllOK,
		ThreeHalvesNBoundAllOK:      rep.ThreeHalvesNBoundAllOK,
		OracleExactMatchAllOK:       rep.OracleExactMatchAllOK,
		StrictOracleSwitch:          in.StrictOracleSwitch,
		HostAgentVerified:           hostVerified,
		HostReceiptPath:             hostReceiptPath,
		Diagnostic:                  rep.Diagnostic,
		RuleAudits:                  audits,
		Verdict:                     rep.Verdict,
		GateColussiHancartSafe:      rep.GateColussiHancartSafe,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		ProofHeadHex:                headHex,
		ProofTailHex:                tailHex,
		CertifiedBy:                 actor.Email,
		CertifiedAt:                 time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableColussiHancartProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   srvID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.ColussiHancartProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "colussihancart_proof", rec.ProofID, "colussihancart.certify", "allow",
		fmt.Sprintf("ColussiHancart(589th) %s (%s) verdict=%s comps=%d/%d host_agent=%v",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalByteComparisons, rec.TotalWorstCaseComparisonCap, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgColussiHancartProofs lists ColussiHancart (589th) proofs newest-first.
func (s *Service) ListOrgColussiHancartProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.ColussiHancartProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "colussihancart.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ColussiHancartProofRecord](ctx, s.Core.DB, domain.TableColussiHancartProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (590th — 590-Primitive Milestone!): Goldberg-Tarjan (1990) Cost-Scaling (/networking)
// ============================================================================

// RunGoldbergTarjanRadixInput configures a Wave 92 (590th Milestone!) cost-scaling certification.
type RunGoldbergTarjanRadixInput struct {
	OrgID              string `json:"org_id"`
	ServerID           string `json:"server_id,omitempty"`
	TopologyName       string `json:"topology_name"`
	Preset             string `json:"preset"`
	StrictOracleSwitch bool   `json:"strict_oracle_switch,omitempty"`
}

// RunOrgGoldbergTarjanRadixCertify executes Goldberg & Tarjan's (590th Milestone!) cost-scaling
// push-relabel min-cost flow certifier, invoking HostAgent's CertifyHostGoldbergTarjanRadix RPC when online.
func (s *Service) RunOrgGoldbergTarjanRadixCertify(ctx context.Context, actor *domain.User, in RunGoldbergTarjanRadixInput) (domain.GoldbergTarjanRadixProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "goldbergtarjanradix.certify")
	if err != nil {
		return domain.GoldbergTarjanRadixProofRecord{}, err
	}

	spec := goldbergtarjanradix.PresetGoldbergTarjanRadixSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TopologyName))

	var (
		rep             *goldbergtarjanradix.GoldbergTarjanRadixReport
		hostVerified    bool
		hostReceiptPath string
		srvID           string
		srvName         string
	)
	if srv, ok := s.pickOnlineTargetServer(ctx, org.OrgID, in.ServerID); ok {
		srvID = srv.ServerID
		srvName = srv.Name
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, srv); dErr == nil {
			var rpcResp agent.CertifyHostGoldbergTarjanRadixResp
			if invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostGoldbergTarjanRadix", agent.CertifyHostGoldbergTarjanRadixReq{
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
		localRep, cErr := goldbergtarjanradix.CertifyGoldbergTarjanRadix(spec)
		if cErr != nil {
			return domain.GoldbergTarjanRadixProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	phases := make([]domain.GoldbergTarjanRadixPhaseRecordItem, len(rep.Phases))
	for i, ph := range rep.Phases {
		phases[i] = domain.GoldbergTarjanRadixPhaseRecordItem{
			PhaseIndex:        ph.PhaseIndex,
			EpsilonScaled:     ph.EpsilonScaled,
			NegativeSaturated: ph.NegativeSaturated,
			PushOperations:    ph.PushOperations,
			RelabelOperations: ph.RelabelOperations,
			EpsilonOptimalOK:  ph.EpsilonOptimalOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.GoldbergTarjanRadixProofRecord{
		ProofID:                     rep.ProofID + "_" + genID("gtr")[4:10],
		OrgID:                       org.OrgID,
		ServerID:                    srvID,
		ServerName:                  srvName,
		PrimitiveOrdinal:            rep.PrimitiveOrdinal,
		Milestone590Reached:         rep.Milestone590Reached,
		TopologyName:                rep.TopologyName,
		Preset:                      rep.Preset,
		NodeCount:                   rep.NodeCount,
		ArcCount:                    rep.ArcCount,
		CostScalingPhasesCount:      rep.CostScalingPhasesCount,
		TargetFlowGbps:              rep.TargetFlowGbps,
		RoutedFlowGbps:              rep.RoutedFlowGbps,
		MinimumTotalCostUSD:         rep.MinimumTotalCostUSD,
		BellmanFordOracleFlowGbps:   rep.BellmanFordOracleFlowGbps,
		BellmanFordOracleCostUSD:    rep.BellmanFordOracleCostUSD,
		CostBudgetUSD:               rep.CostBudgetUSD,
		BudgetHeadroomUSD:           rep.BudgetHeadroomUSD,
		BudgetUtilizationPct:        rep.BudgetUtilizationPct,
		ClampedAssurancePct:         rep.ClampedAssurancePct,
		AssuranceScorePct:           rep.AssuranceScorePct,
		TotalPushOperations:         rep.TotalPushOperations,
		TotalRelabelOperations:      rep.TotalRelabelOperations,
		NodePotentialsScaled:        rep.NodePotentialsScaled,
		EpsilonOptimalityAllOK:      rep.EpsilonOptimalityAllOK,
		ZeroNegativeCycleResidualOK: rep.ZeroNegativeCycleResidualOK,
		BellmanFordExactMatchOK:     rep.BellmanFordExactMatchOK,
		StrictOracleSwitch:          in.StrictOracleSwitch,
		HostAgentVerified:           hostVerified,
		HostReceiptPath:             hostReceiptPath,
		Diagnostic:                  rep.Diagnostic,
		Phases:                      phases,
		Verdict:                     rep.Verdict,
		GateGoldbergTarjanRadixSafe: rep.GateGoldbergTarjanRadixSafe,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		ProofHeadHex:                headHex,
		ProofTailHex:                tailHex,
		CertifiedBy:                 actor.Email,
		CertifiedAt:                 time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableGoldbergTarjanRadixProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   srvID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.GoldbergTarjanRadixProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "goldbergtarjanradix_proof", rec.ProofID, "goldbergtarjanradix.certify", "allow",
		fmt.Sprintf("GoldbergTarjanRadix(590th Milestone!) %s (%s) verdict=%s flow=%d Gbps minCost=$%d host_agent=%v",
			rec.TopologyName, rec.Preset, rec.Verdict, rec.RoutedFlowGbps, rec.MinimumTotalCostUSD, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgGoldbergTarjanRadixProofs lists GoldbergTarjanRadix (590th) proofs newest-first.
func (s *Service) ListOrgGoldbergTarjanRadixProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.GoldbergTarjanRadixProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "goldbergtarjanradix.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.GoldbergTarjanRadixProofRecord](ctx, s.Core.DB, domain.TableGoldbergTarjanRadixProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (591st): Main & Lorentz (1984) O(n log n) Tandem-Repeats (/observability)
// ============================================================================

// RunMainLorentzSquaresInput configures a Wave 92 (591st) Main-Lorentz tandem-repeats scan.
type RunMainLorentzSquaresInput struct {
	OrgID              string `json:"org_id"`
	ScannerName        string `json:"scanner_name"`
	Preset             string `json:"preset"`
	StrictOracleSwitch bool   `json:"strict_oracle_switch,omitempty"`
}

// RunOrgMainLorentzSquaresScan executes Main & Lorentz's (591st) O(n log n) tandem-repeats & square-free scanner.
func (s *Service) RunOrgMainLorentzSquaresScan(ctx context.Context, actor *domain.User, in RunMainLorentzSquaresInput) (domain.MainLorentzSquaresScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "mainlorentzsquares.scan")
	if err != nil {
		return domain.MainLorentzSquaresScanRecord{}, err
	}

	spec := mainlorentzsquares.PresetMainLorentzSquaresSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := mainlorentzsquares.ScanMainLorentzSquares(spec)
	if err != nil {
		return domain.MainLorentzSquaresScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	audits := make([]domain.MainLorentzSquaresStreamRecordItem, len(rep.StreamAudits))
	for i, sa := range rep.StreamAudits {
		audits[i] = domain.MainLorentzSquaresStreamRecordItem{
			StreamID:               sa.StreamID,
			LengthN:                sa.LengthN,
			Severity:               sa.Severity,
			RepetitionBlocksCount:  sa.RepetitionBlocksCount,
			TotalTandemSquares:     sa.TotalTandemSquares,
			PrimitiveRootedSquares: sa.PrimitiveRootedSquares,
			LongestSquareLen2P:     sa.LongestSquareLen2P,
			ZCellsEvaluated:        sa.ZCellsEvaluated,
			ThueSquareFree:         sa.ThueSquareFree,
			NLogNBlockBoundOK:      sa.NLogNBlockBoundOK,
			DisjointNoDuplicatesOK: sa.DisjointNoDuplicatesOK,
			OracleExactMatchOK:     sa.OracleExactMatchOK,
			SquareStormTriggered:   sa.SquareStormTriggered,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.MainLorentzSquaresScanRecord{
		ScanID:                     rep.ScanID + "_" + genID("mls")[4:10],
		OrgID:                      org.OrgID,
		PrimitiveOrdinal:           rep.PrimitiveOrdinal,
		ScannerName:                rep.ScannerName,
		Preset:                     rep.Preset,
		StreamsCount:               rep.StreamsCount,
		TotalTraceBytesN:           rep.TotalTraceBytesN,
		TotalRepetitionBlocks:      rep.TotalRepetitionBlocks,
		TotalTandemSquares:         rep.TotalTandemSquares,
		TotalPrimitiveSquares:      rep.TotalPrimitiveSquares,
		SquareFreeStreamsCount:     rep.SquareFreeStreamsCount,
		LongestSquareObserved2P:    rep.LongestSquareObserved2P,
		TriggeredStormStreams:      rep.TriggeredStormStreams,
		WarnStreamsCount:           rep.WarnStreamsCount,
		CriticalStreamsCount:       rep.CriticalStreamsCount,
		WeightedAnomalyScore:       rep.WeightedAnomalyScore,
		AnomalyScoreCap:            rep.AnomalyScoreCap,
		ScoreUtilizationPct:        rep.ScoreUtilizationPct,
		ClampedAssurancePct:        rep.ClampedAssurancePct,
		HealthScorePct:             rep.HealthScorePct,
		NLogNBlockBoundAllOK:       rep.NLogNBlockBoundAllOK,
		DisjointNoDuplicatesAllOK:  rep.DisjointNoDuplicatesAllOK,
		OracleExactAllOK:           rep.OracleExactAllOK,
		StrictOracleSwitch:         in.StrictOracleSwitch,
		Diagnostic:                 rep.Diagnostic,
		StreamAudits:               audits,
		Verdict:                    rep.Verdict,
		GateMainLorentzSquaresSafe: rep.GateMainLorentzSquaresSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		ScannedBy:                  actor.Email,
		ScannedAt:                  time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableMainLorentzSquaresScans, rec.ScanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.MainLorentzSquaresScanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "mainlorentzsquares_scan", rec.ScanID, "mainlorentzsquares.scan", "allow",
		fmt.Sprintf("MainLorentzSquares(591st) %s (%s) verdict=%s blocks=%d squares=%d",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalRepetitionBlocks, rec.TotalTandemSquares))
	return rec, nil
}

// ListOrgMainLorentzSquaresScans lists MainLorentzSquares (591st) scans newest-first.
func (s *Service) ListOrgMainLorentzSquaresScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.MainLorentzSquaresScanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "mainlorentzsquares.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.MainLorentzSquaresScanRecord](ctx, s.Core.DB, domain.TableMainLorentzSquaresScans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (592nd): Brezinski (1980) General Extrapolation E-Algorithm (/billing)
// ============================================================================

// RunBrezinskiLevinInput configures a Wave 92 (592nd) Brezinski E-Algorithm FinOps run.
type RunBrezinskiLevinInput struct {
	OrgID              string `json:"org_id"`
	PlannerName        string `json:"planner_name"`
	Preset             string `json:"preset"`
	StrictOracleSwitch bool   `json:"strict_oracle_switch,omitempty"`
}

// RunOrgBrezinskiLevinSolve executes Brezinski's (592nd) General Extrapolation E-Algorithm FinOps planner.
func (s *Service) RunOrgBrezinskiLevinSolve(ctx context.Context, actor *domain.User, in RunBrezinskiLevinInput) (domain.BrezinskiLevinPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "brezinskilevin.solve")
	if err != nil {
		return domain.BrezinskiLevinPlanRecord{}, err
	}

	spec := brezinskilevin.PresetBrezinskiLevinSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PlannerName))
	rep, err := brezinskilevin.SolveBrezinskiLevin(spec)
	if err != nil {
		return domain.BrezinskiLevinPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	audits := make([]domain.BrezinskiLevinChannelRecordItem, len(rep.ChannelAudits))
	for i, ca := range rep.ChannelAudits {
		audits[i] = domain.BrezinskiLevinChannelRecordItem{
			ChannelName:               ca.ChannelName,
			SeriesKind:                ca.SeriesKind,
			OrderUsedK:                ca.OrderUsedK,
			TermsEvaluated:            ca.TermsEvaluated,
			RawPartialSumUSD:          ca.RawPartialSumUSD,
			BrezinskiExtrapolatedUSD:  ca.BrezinskiExtrapolatedUSD,
			BorderedOracleUSD:         ca.BorderedOracleUSD,
			AnalyticalExactUSD:        ca.AnalyticalExactUSD,
			PosterioriSubdiagEstErr:   ca.PosterioriSubdiagEstErr,
			RawPartialSumAbsErr:       ca.RawPartialSumAbsErr,
			BrezinskiAbsErr:           ca.BrezinskiAbsErr,
			GainOverPartialSumRatio:   ca.GainOverPartialSumRatio,
			BorderedOracleAgreeOK:     ca.BorderedOracleAgreeOK,
			PosterioriErrorEnclosesOK: ca.PosterioriErrorEnclosesOK,
			OutperformsPartialSumOK:   ca.OutperformsPartialSumOK,
			ClampedSpendSharePct:      ca.ClampedSpendSharePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.BrezinskiLevinPlanRecord{
		PlanID:                     rep.PlanID + "_" + genID("brl")[4:10],
		OrgID:                      org.OrgID,
		PrimitiveOrdinal:           rep.PrimitiveOrdinal,
		PlannerName:                rep.PlannerName,
		Preset:                     rep.Preset,
		ChannelsCount:              rep.ChannelsCount,
		MaxOrderK:                  rep.MaxOrderK,
		TriangularCellsEvaluated:   rep.TriangularCellsEvaluated,
		TotalRawPartialSumUSD:      rep.TotalRawPartialSumUSD,
		ProjectedExtrapolatedUSD:   rep.ProjectedExtrapolatedUSD,
		WindowBudgetCapUSD:         rep.WindowBudgetCapUSD,
		MaxBrezinskiAbsErr:         rep.MaxBrezinskiAbsErr,
		MinGainOverPartialSumRatio: rep.MinGainOverPartialSumRatio,
		SpendUtilizationPct:        rep.SpendUtilizationPct,
		ClampedSpendRingPct:        rep.ClampedSpendRingPct,
		ClampedAssurancePct:        rep.ClampedAssurancePct,
		AssuranceScorePct:          rep.AssuranceScorePct,
		BorderedOracleAllOK:        rep.BorderedOracleAllOK,
		PosterioriBoundsAllOK:      rep.PosterioriBoundsAllOK,
		BrezinskiOutperformsAllOK:  rep.BrezinskiOutperformsAllOK,
		StrictOracleSwitch:         in.StrictOracleSwitch,
		Diagnostic:                 rep.Diagnostic,
		ChannelAudits:              audits,
		Verdict:                    rep.Verdict,
		GateBrezinskiLevinSafe:     rep.GateBrezinskiLevinSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		SolvedBy:                   actor.Email,
		SolvedAt:                   time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBrezinskiLevinPlans, rec.PlanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.BrezinskiLevinPlanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "brezinskilevin_plan", rec.PlanID, "brezinskilevin.solve", "allow",
		fmt.Sprintf("BrezinskiLevin(592nd) %s (%s) verdict=%s spend=$%.2f/$%.2f",
			rec.PlannerName, rec.Preset, rec.Verdict, rec.ProjectedExtrapolatedUSD, rec.WindowBudgetCapUSD))
	return rec, nil
}

// ListOrgBrezinskiLevinPlans lists BrezinskiLevin (592nd) plans newest-first.
func (s *Service) ListOrgBrezinskiLevinPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.BrezinskiLevinPlanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "brezinskilevin.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BrezinskiLevinPlanRecord](ctx, s.Core.DB, domain.TableBrezinskiLevinPlans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}

// ============================================================================
// Deliverable 2: Multi-Host Live Zero-Downtime Active-Active Pool Outlier
// Ejection, Circuit-Breaker Cooldown Hold & Automatic Re-Admission
// ============================================================================

// MultiHostActiveActiveOutlierInput configures a multi-host active-active edge pool outlier resilience run.
type MultiHostActiveActiveOutlierInput struct {
	OrgID                   string `json:"org_id"`
	PrimaryEnvID            string `json:"primary_env_id"`
	PeerEnvID               string `json:"peer_env_id"`
	PrimaryProbeBaseURL     string `json:"primary_probe_base_url"`
	ProbePath               string `json:"probe_path"`
	PeerTargetURL           string `json:"peer_target_url"`
	PeerMarker              string `json:"peer_marker"`
	Consecutive5xxThreshold int    `json:"consecutive_5xx_threshold"`
	CooldownMS              int    `json:"cooldown_ms"`
	SteadyProbeCount        int    `json:"steady_probe_count"`
	FaultBurstCount         int    `json:"fault_burst_count"`
	CooldownProbeCount      int    `json:"cooldown_probe_count"`
	ReadmissionProbeCount   int    `json:"readmission_probe_count"`
}

// RunMultiHostActiveActiveOutlierEjectionAndReadmission orchestrates an active-active round-robin pool across
// PrimaryEnvID (Host Alpha) and PeerEnvID (Host Beta), injects transient 503 upstream faults on Host Beta,
// proves automatic outlier ejection with zero user-visible 5xx propagation (via retry failover to Host Alpha),
// verifies Host Beta remains held out during circuit-breaker cooldown even after fault clearance, and confirms
// automatic active-active re-admission once cooldown expires.
func (s *Service) RunMultiHostActiveActiveOutlierEjectionAndReadmission(
	ctx context.Context,
	actor *domain.User,
	in MultiHostActiveActiveOutlierInput,
) (domain.MultiHostActiveActiveOutlierReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleAdmin, "deploy.active_active_outlier_pool")
	if err != nil {
		return domain.MultiHostActiveActiveOutlierReport{}, err
	}

	primEnv, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.PrimaryEnvID), org.OrgID)
	if err != nil {
		return domain.MultiHostActiveActiveOutlierReport{}, ErrNotFound
	}
	peerEnv, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.PeerEnvID), org.OrgID)
	if err != nil {
		return domain.MultiHostActiveActiveOutlierReport{}, ErrNotFound
	}
	if primEnv.ServerID == "" || peerEnv.ServerID == "" || primEnv.ServerID == peerEnv.ServerID {
		return domain.MultiHostActiveActiveOutlierReport{}, fmt.Errorf("%w: primary and peer environments must reside on distinct enrolled hosts", ErrInvalidInput)
	}

	primSrv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, primEnv.ServerID, org.OrgID)
	if err != nil {
		return domain.MultiHostActiveActiveOutlierReport{}, ErrNotFound
	}
	peerSrv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, peerEnv.ServerID, org.OrgID)
	if err != nil {
		return domain.MultiHostActiveActiveOutlierReport{}, ErrNotFound
	}

	thresh := in.Consecutive5xxThreshold
	if thresh <= 0 {
		thresh = 3
	}
	cooldownMS := in.CooldownMS
	if cooldownMS <= 0 {
		cooldownMS = 2800
	}
	steadyCnt := in.SteadyProbeCount
	if steadyCnt <= 0 {
		steadyCnt = 20
	}
	faultCnt := in.FaultBurstCount
	if faultCnt <= 0 {
		faultCnt = 12
	}
	coolCnt := in.CooldownProbeCount
	if coolCnt <= 0 {
		coolCnt = 12
	}
	readmitCnt := in.ReadmissionProbeCount
	if readmitCnt <= 0 {
		readmitCnt = 20
	}
	peerMarker := strings.TrimSpace(in.PeerMarker)
	if peerMarker == "" {
		peerMarker = "v2.0.0"
	}
	probePath := strings.TrimSpace(in.ProbePath)
	if probePath == "" {
		probePath = "/"
	} else if !strings.HasPrefix(probePath, "/") {
		probePath = "/" + probePath
	}

	configurePool := func(enablePeer bool) error {
		cli, dErr := s.dialServerAgent(ctx, org.OrgID, primSrv)
		if dErr != nil {
			return dErr
		}
		defer func() { _ = cli.Close() }()
		var resp agent.ConfigureActiveActiveOutlierPoolResp
		return invokeAgentRPC(ctx, cli, agent.AgentServiceName, "ConfigureActiveActiveOutlierPool", agent.ConfigureActiveActiveOutlierPoolReq{
			EnvID:                   primEnv.EnvID,
			Domain:                  primEnv.Domain,
			PeerEnabled:             enablePeer,
			PeerTargetURL:           strings.TrimSpace(in.PeerTargetURL),
			PeerHostHeader:          peerEnv.Domain,
			Consecutive5xxThreshold: thresh,
			CooldownMS:              cooldownMS,
			MaxEjectionMS:           cooldownMS * 4,
			MaxEjectionPercent:      50,
			RetryMaxAttempts:        2,
		}, &resp, rpc.CallOptions{
			Version:        agent.AgentContractV2,
			Idempotent:     true,
			IdempotencyKey: fmt.Sprintf("aa-outlier:%s:%t:%d", primEnv.EnvID, enablePeer, time.Now().UnixNano()),
		})
	}

	getPoolSnapshot := func() (agent.GetActiveActiveOutlierSnapshotResp, error) {
		cli, dErr := s.dialServerAgent(ctx, org.OrgID, primSrv)
		if dErr != nil {
			return agent.GetActiveActiveOutlierSnapshotResp{}, dErr
		}
		defer func() { _ = cli.Close() }()
		var resp agent.GetActiveActiveOutlierSnapshotResp
		err := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "GetActiveActiveOutlierSnapshot", agent.GetActiveActiveOutlierSnapshotReq{
			EnvID: primEnv.EnvID,
		}, &resp, rpc.CallOptions{Version: agent.AgentContractV2})
		return resp, err
	}

	setPeer503Fault := func(enabled bool) error {
		cli, dErr := s.dialServerAgent(ctx, org.OrgID, peerSrv)
		if dErr != nil {
			return dErr
		}
		defer func() { _ = cli.Close() }()
		var resp agent.ConfigureChaosGameDayResp
		return invokeAgentRPC(ctx, cli, agent.AgentServiceName, "ConfigureChaosGameDay", agent.ConfigureChaosGameDayReq{
			EnvID:             peerEnv.EnvID,
			Domains:           []string{peerEnv.Domain},
			GameDayID:         "gd-w92-outlier-" + peerEnv.EnvID,
			Name:              "Wave 92 Transient 503 Upstream Fault",
			Enabled:           enabled,
			Seed:              922026,
			FaultType:         "http_status",
			Probability:       1.0,
			HTTPStatus:        http.StatusServiceUnavailable,
			DurationSeconds:   120,
			MaxInjectedFaults: 5000,
		}, &resp, rpc.CallOptions{
			Version:        agent.AgentContractV2,
			Idempotent:     true,
			IdempotencyKey: fmt.Sprintf("gd-w92:%s:%t:%d", peerEnv.EnvID, enabled, time.Now().UnixNano()),
		})
	}

	if err := configurePool(true); err != nil {
		return domain.MultiHostActiveActiveOutlierReport{}, fmt.Errorf("configure active-active pool on %s: %w", primSrv.Name, err)
	}
	defer func() {
		_ = setPeer503Fault(false)
	}()

	probeBase := strings.TrimRight(strings.TrimSpace(in.PrimaryProbeBaseURL), "/")
	probeCli := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{ServerName: primEnv.Domain, MinVersion: tls.VersionTLS13, InsecureSkipVerify: true},
		},
	}
	defer probeCli.CloseIdleConnections()

	runProbes := func(count int) (primHits, peerHits, status5xx int) {
		for i := 0; i < count; i++ {
			req, rErr := http.NewRequestWithContext(ctx, http.MethodGet, probeBase+probePath, nil)
			if rErr != nil {
				status5xx++
				continue
			}
			if primEnv.Domain != "" {
				req.Host = primEnv.Domain
			}
			resp, pErr := probeCli.Do(req)
			if pErr != nil {
				status5xx++
				continue
			}
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
			_ = resp.Body.Close()
			if resp.StatusCode >= 500 {
				status5xx++
				continue
			}
			if strings.Contains(string(body), peerMarker) {
				peerHits++
			} else {
				primHits++
			}
		}
		return primHits, peerHits, status5xx
	}

	// Phase 1: Steady active-active 50/50 distribution across Host Alpha & Host Beta.
	steadyPrim, steadyPeer, steady5xx := runProbes(steadyCnt)
	if steady5xx > 0 {
		return domain.MultiHostActiveActiveOutlierReport{}, fmt.Errorf("unexpected %d 5xx responses during steady active-active phase", steady5xx)
	}

	// Phase 2: Inject 100% HTTP 503 on Host Beta -> retry failover keeps downstream 200 OK while ejecting Host Beta.
	ejectedAt := time.Now()
	if err := setPeer503Fault(true); err != nil {
		return domain.MultiHostActiveActiveOutlierReport{}, fmt.Errorf("inject 503 fault on %s: %w", peerSrv.Name, err)
	}
	faultPrim, faultPeer, fault5xx := runProbes(faultCnt)
	fault200 := faultPrim + faultPeer

	ejectSnap, err := getPoolSnapshot()
	if err != nil {
		return domain.MultiHostActiveActiveOutlierReport{}, fmt.Errorf("get outlier snapshot after fault burst: %w", err)
	}
	peerEjected := false
	ejectReason := ""
	for _, b := range ejectSnap.Backends {
		if strings.HasPrefix(b.BackendID, "peer-active-") && (!b.Eligible || b.State == "unhealthy") {
			peerEjected = true
			ejectReason = b.LastTransitionReason
		}
	}

	// Phase 3: Clear 503 fault on Host Beta WHILE still inside cooldown -> verify Host Beta remains held out (0 hits).
	if err := setPeer503Fault(false); err != nil {
		return domain.MultiHostActiveActiveOutlierReport{}, fmt.Errorf("clear 503 fault on %s: %w", peerSrv.Name, err)
	}
	coolPrim, coolPeer, _ := runProbes(coolCnt)

	// Phase 4: Wait out remaining circuit-breaker cooldown + small margin, then verify automatic re-admission!
	elapsed := time.Since(ejectedAt)
	waitDur := time.Duration(cooldownMS)*time.Millisecond - elapsed + 350*time.Millisecond
	if waitDur > 0 {
		select {
		case <-ctx.Done():
			return domain.MultiHostActiveActiveOutlierReport{}, ctx.Err()
		case <-time.After(waitDur):
		}
	}

	readmitPrim, readmitPeer, readmit5xx := runProbes(readmitCnt)
	finalSnap, err := getPoolSnapshot()
	if err != nil {
		return domain.MultiHostActiveActiveOutlierReport{}, fmt.Errorf("get final outlier snapshot: %w", err)
	}
	peerReadmitted := readmit5xx == 0 && readmitPeer > 0
	for _, b := range finalSnap.Backends {
		if strings.HasPrefix(b.BackendID, "peer-active-") && (!b.Eligible || b.State != "healthy") {
			peerReadmitted = false
		}
	}

	verdict := "ACTIVE_ACTIVE_OUTLIER_EJECTED_HELD_AND_READMITTED"
	if !peerEjected || coolPeer != 0 || !peerReadmitted || fault5xx > 0 {
		verdict = "ACTIVE_ACTIVE_OUTLIER_DEGRADED"
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", primEnv.EnvID, "deploy.active_active_outlier_pool", "allow",
		fmt.Sprintf("active-active outlier drill %s: steady=%d/%d fault200=%d cooldown=%d/%d readmit=%d/%d",
			verdict, steadyPrim, steadyPeer, fault200, coolPrim, coolPeer, readmitPrim, readmitPeer))

	return domain.MultiHostActiveActiveOutlierReport{
		OrgID:                  org.OrgID,
		PrimaryEnvID:           primEnv.EnvID,
		PeerEnvID:              peerEnv.EnvID,
		PrimaryServerID:        primSrv.ServerID,
		PeerServerID:           peerSrv.ServerID,
		SteadyPrimaryHits:      steadyPrim,
		SteadyPeerHits:         steadyPeer,
		FaultBurst200Count:     fault200,
		FaultBurst5xxCount:     fault5xx,
		RetryAttemptsRecorded:  finalSnap.RetryAttemptsTotal,
		PeerEjectedVerified:    peerEjected,
		PeerEjectionReason:     ejectReason,
		CooldownPrimaryHits:    coolPrim,
		CooldownPeerHits:       coolPeer,
		ReadmissionPrimaryHits: readmitPrim,
		ReadmissionPeerHits:    readmitPeer,
		PeerReadmittedVerified: peerReadmitted,
		HealthTransitionsTotal: finalSnap.HealthTransitionsTotal,
		FinalBackends:          finalSnap.Backends,
		Verdict:                verdict,
		CompletedAt:            time.Now().UTC(),
	}, nil
}

// ============================================================================
// Deliverable 3: Zero-Downtime Dual-Key Webhook HMAC-SHA256 + Timestamp Replay
// Guard & Scoped Prometheus /metrics Scrape Token Overlap Rotation
// ============================================================================

// BeginRepoWebhookSecretOverlapInput configures dual-key HMAC-SHA256 webhook secret overlap & replay guard.
type BeginRepoWebhookSecretOverlapInput struct {
	OrgID               string `json:"org_id"`
	RepoID              string `json:"repo_id"`
	NextSecret          string `json:"next_secret"`
	OverlapTTLSeconds   int    `json:"overlap_ttl_seconds"`
	ReplayWindowSeconds int    `json:"replay_window_seconds"`
}

// SignTimestampedGitHubWebhook computes "sha256=" + hex(HMAC-SHA256(secret, "<unixTS>." + rawBody))
// used in X-RawX-Signature-256 alongside X-RawX-Webhook-Timestamp.
func SignTimestampedGitHubWebhook(rawBody, secret []byte, unixTS int64) string {
	mac := hmac.New(sha256.New, secret)
	_, _ = fmt.Fprintf(mac, "%d.", unixTS)
	_, _ = mac.Write(rawBody)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func verifyTimestampedSignatureConstantTime(sigHeader string, rawBody, secret []byte, unixTS int64) bool {
	if len(secret) == 0 {
		return false
	}
	trimmed := strings.TrimSpace(sigHeader)
	if !strings.HasPrefix(trimmed, "sha256=") {
		return false
	}
	want := SignTimestampedGitHubWebhook(rawBody, secret, unixTS)
	return len(trimmed) == len(want) && subtle.ConstantTimeCompare([]byte(strings.ToLower(trimmed)), []byte(want)) == 1
}

// BeginRepoWebhookSecretOverlapRotation installs NextSecret as the active HMAC-SHA256 signing secret
// while retaining the prior secret in previous_secret during OverlapTTLSeconds and enabling ReplayWindowSeconds.
func (s *Service) BeginRepoWebhookSecretOverlapRotation(
	ctx context.Context,
	actor *domain.User,
	in BeginRepoWebhookSecretOverlapInput,
) (domain.RepoWebhookSecretRotationReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleAdmin, "webhook_secret.rotate_begin")
	if err != nil {
		return domain.RepoWebhookSecretRotationReport{}, err
	}
	rc, err := getScopedByID[domain.RepositoryConnection](ctx, s.Core.DB, domain.TableRepos, strings.TrimSpace(in.RepoID), org.OrgID)
	if err != nil {
		return domain.RepoWebhookSecretRotationReport{}, ErrNotFound
	}
	nextSec := strings.TrimSpace(in.NextSecret)
	if len(nextSec) < 12 {
		return domain.RepoWebhookSecretRotationReport{}, fmt.Errorf("%w: next webhook secret must be at least 12 characters", ErrInvalidInput)
	}
	overlapSec := in.OverlapTTLSeconds
	if overlapSec <= 0 {
		overlapSec = 3600
	}
	replaySec := in.ReplayWindowSeconds
	if replaySec <= 0 {
		replaySec = 300
	}

	curMap, _ := s.Vault.GetTenantSecret(org.OrgID, org.OrgID, rc.WebhookVaultPath)
	prevSec := ""
	if curMap != nil {
		prevSec = curMap["secret"]
	}
	if prevSec == nextSec {
		return domain.RepoWebhookSecretRotationReport{}, fmt.Errorf("%w: next webhook secret must differ from current secret", ErrInvalidInput)
	}

	now := time.Now().UTC()
	exp := now.Add(time.Duration(overlapSec) * time.Second)
	newVaultMap := map[string]string{
		"secret":                nextSec,
		"previous_secret":       prevSec,
		"overlap_expires_at":    exp.Format(time.RFC3339Nano),
		"replay_window_seconds": strconv.Itoa(replaySec),
	}
	if err := s.Vault.PutTenantSecret(org.OrgID, org.OrgID, rc.WebhookVaultPath, newVaultMap); err != nil {
		return domain.RepoWebhookSecretRotationReport{}, err
	}
	s.registerRedactionValue(org.OrgID, nextSec)

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "repository", rc.RepoID, "webhook_secret.rotate_begin", "allow",
		fmt.Sprintf("installed dual-key webhook HMAC overlap (ttl=%ds, replay_window=%ds)", overlapSec, replaySec))

	return domain.RepoWebhookSecretRotationReport{
		OrgID:                 org.OrgID,
		RepoID:                rc.RepoID,
		OverlapActive:         prevSec != "",
		OverlapExpiresAt:      &exp,
		ReplayWindowSeconds:   replaySec,
		PreviousSecretRetired: false,
		UpdatedAt:             now,
	}, nil
}

// FinalizeRepoWebhookSecretRotation retires previous_secret from Vault so only the promoted HMAC secret remains valid.
func (s *Service) FinalizeRepoWebhookSecretRotation(
	ctx context.Context,
	actor *domain.User,
	orgID, repoID string,
) (domain.RepoWebhookSecretRotationReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleAdmin, "webhook_secret.rotate_finalize")
	if err != nil {
		return domain.RepoWebhookSecretRotationReport{}, err
	}
	rc, err := getScopedByID[domain.RepositoryConnection](ctx, s.Core.DB, domain.TableRepos, strings.TrimSpace(repoID), org.OrgID)
	if err != nil {
		return domain.RepoWebhookSecretRotationReport{}, ErrNotFound
	}
	curMap, err := s.Vault.GetTenantSecret(org.OrgID, org.OrgID, rc.WebhookVaultPath)
	if err != nil || curMap["secret"] == "" {
		return domain.RepoWebhookSecretRotationReport{}, ErrNotFound
	}
	replaySec, _ := strconv.Atoi(curMap["replay_window_seconds"])
	cleanMap := map[string]string{
		"secret": curMap["secret"],
	}
	if replaySec > 0 {
		cleanMap["replay_window_seconds"] = strconv.Itoa(replaySec)
	}
	if err := s.Vault.PutTenantSecret(org.OrgID, org.OrgID, rc.WebhookVaultPath, cleanMap); err != nil {
		return domain.RepoWebhookSecretRotationReport{}, err
	}

	now := time.Now().UTC()
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "repository", rc.RepoID, "webhook_secret.rotate_finalize", "allow",
		"retired previous webhook HMAC secret; single active key + replay guard enforced")

	return domain.RepoWebhookSecretRotationReport{
		OrgID:                 org.OrgID,
		RepoID:                rc.RepoID,
		OverlapActive:         false,
		ReplayWindowSeconds:   replaySec,
		PreviousSecretRetired: true,
		UpdatedAt:             now,
	}, nil
}

// HandleGitHubWebhookWithHeaders verifies dual-key HMAC-SHA256 signatures (active + overlap previous_secret),
// enforces timestamp replay-window bounds when configured or supplied via X-RawX-Webhook-Timestamp,
// deduplicates deliveries, and triggers auto-deployments when enabled.
func (s *Service) HandleGitHubWebhookWithHeaders(
	ctx context.Context,
	repoID string,
	headers http.Header,
	rawBody []byte,
) (domain.WebhookDelivery, error) {
	var rc domain.RepositoryConnection
	err := s.Core.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		rec, gerr := tx.Get(domain.TableRepos, strings.TrimSpace(repoID))
		if gerr != nil {
			return gerr
		}
		return json.Unmarshal([]byte(rec.String("record_json")), &rc)
	})
	if err != nil {
		return domain.WebhookDelivery{}, ErrNotFound
	}

	secMap, err := s.Vault.GetTenantSecret(rc.OrgID, rc.OrgID, rc.WebhookVaultPath)
	if err != nil || secMap["secret"] == "" {
		return domain.WebhookDelivery{}, vcs.ErrWebhookSignatureBad
	}

	activeSecret := []byte(secMap["secret"])
	var prevSecret []byte
	if ps := secMap["previous_secret"]; ps != "" {
		if expStr := secMap["overlap_expires_at"]; expStr != "" {
			if expAt, pErr := time.Parse(time.RFC3339Nano, expStr); pErr == nil && !time.Now().UTC().After(expAt) {
				prevSecret = []byte(ps)
			}
		} else {
			prevSecret = []byte(ps)
		}
	}

	replayWinSec, _ := strconv.Atoi(secMap["replay_window_seconds"])
	tsHeader := strings.TrimSpace(headers.Get("X-RawX-Webhook-Timestamp"))
	rawxSig := strings.TrimSpace(headers.Get("X-RawX-Signature-256"))
	hubSig := strings.TrimSpace(headers.Get("X-Hub-Signature-256"))

	replayVerified := false
	var parsedTS int64
	if replayWinSec > 0 || tsHeader != "" {
		if tsHeader == "" {
			s.RecordAudit(ctx, rc.OrgID, "github-webhook", "", "repository", rc.RepoID, "webhook.replay_guard", "deny", "missing X-RawX-Webhook-Timestamp")
			return domain.WebhookDelivery{}, ErrWebhookReplayWindowExpired
		}
		tsVal, pErr := strconv.ParseInt(tsHeader, 10, 64)
		if pErr != nil {
			s.RecordAudit(ctx, rc.OrgID, "github-webhook", "", "repository", rc.RepoID, "webhook.replay_guard", "deny", "malformed X-RawX-Webhook-Timestamp")
			return domain.WebhookDelivery{}, ErrWebhookReplayWindowExpired
		}
		win := replayWinSec
		if win <= 0 {
			win = 300
		}
		skew := time.Now().UTC().Unix() - tsVal
		if skew < 0 {
			skew = -skew
		}
		if skew > int64(win) {
			s.RecordAudit(ctx, rc.OrgID, "github-webhook", "", "repository", rc.RepoID, "webhook.replay_guard", "deny",
				fmt.Sprintf("stale webhook timestamp skew=%ds exceeds window=%ds", skew, win))
			return domain.WebhookDelivery{}, ErrWebhookReplayWindowExpired
		}
		parsedTS = tsVal
		replayVerified = true
	}

	matchedSlot := ""
	if replayVerified && rawxSig != "" {
		if verifyTimestampedSignatureConstantTime(rawxSig, rawBody, activeSecret, parsedTS) {
			matchedSlot = "active"
		} else if len(prevSecret) > 0 && verifyTimestampedSignatureConstantTime(rawxSig, rawBody, prevSecret, parsedTS) {
			matchedSlot = "previous_overlap"
		}
	} else {
		if vcs.VerifyGitHubSignature(hubSig, rawBody, activeSecret) == nil {
			matchedSlot = "active"
		} else if len(prevSecret) > 0 && vcs.VerifyGitHubSignature(hubSig, rawBody, prevSecret) == nil {
			matchedSlot = "previous_overlap"
		}
	}

	if matchedSlot == "" {
		s.RecordAudit(ctx, rc.OrgID, "github-webhook", "", "repository", rc.RepoID, "webhook.github", "deny", "forged or retired HMAC-SHA256 signature rejected")
		return domain.WebhookDelivery{}, vcs.ErrWebhookSignatureBad
	}

	deliveryID := headers.Get("X-GitHub-Delivery")
	eventType := headers.Get("X-GitHub-Event")
	delID := defaultStr(deliveryID, genID("ghd"))
	scopedDelKey := rc.RepoID + ":" + delID

	var existing domain.WebhookDelivery
	dupFound := false
	_ = s.Core.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		if rec, gerr := tx.Get(domain.TableWebhooks, scopedDelKey); gerr == nil {
			if json.Unmarshal([]byte(rec.String("record_json")), &existing) == nil {
				dupFound = true
			}
		}
		return nil
	})
	if dupFound {
		existing.Duplicate = true
		return existing, nil
	}

	if strings.EqualFold(strings.TrimSpace(eventType), "pull_request") {
		prDel, prErr := s.handleGitHubPullRequestWebhook(ctx, rc, delID, scopedDelKey, rawBody)
		if prErr == nil {
			prDel.MatchedKeySlot = matchedSlot
			prDel.ReplayTimestampVerified = replayVerified
		}
		return prDel, prErr
	}

	pushEv, err := vcs.ParseGitHubPushPayload(rawBody)
	if err != nil {
		return domain.WebhookDelivery{}, err
	}

	rec := domain.WebhookDelivery{
		DeliveryID:              delID,
		OrgID:                   rc.OrgID,
		RepoID:                  rc.RepoID,
		Provider:                "github",
		EventType:               defaultStr(eventType, "push"),
		Branch:                  pushEv.Branch,
		CommitSHA:               pushEv.CommitSHA,
		CommitTimestamp:         pushEv.CommitTimestamp,
		SignatureVerified:       true,
		MatchedKeySlot:          matchedSlot,
		ReplayTimestampVerified: replayVerified,
		ReceivedAt:              time.Now().UTC(),
	}

	if pushEv.Deleted || rec.EventType != "push" {
		rec.Outcome = "ignored_non_deployable_event"
	} else if rc.LastWebhookAt != nil && !pushEv.CommitTimestamp.IsZero() && pushEv.CommitTimestamp.Before(*rc.LastWebhookAt) {
		rec.OutOfOrderIgnored = true
		rec.Outcome = "ignored_out_of_order_commit"
	} else {
		ts := pushEv.CommitTimestamp
		rc.LastWebhookAt = &ts
		rc.LastResolvedCommit = pushEv.CommitSHA
		rcRaw, _ := json.Marshal(rc)
		_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
			return txUpsertMap(tx, domain.TableRepos, rc.RepoID, map[string]string{
				"org_id":         rc.OrgID,
				"repo_full_name": rc.RepoFullName,
				"record_json":    string(rcRaw),
			})
		})
		rec.Outcome = "recorded"

		if rc.AutoDeployOnPush {
			svcs := queryByOrg[domain.Service](ctx, s.Core.DB, domain.TableServices, rc.OrgID)
			envs := queryByOrg[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, rc.OrgID)
			sysActor := s.findOrgOwnerUser(ctx, rc.OrgID)
			for _, sv := range svcs {
				if sv.RepoID == rc.RepoID && sv.Branch == pushEv.Branch && sysActor != nil {
					for _, ev := range envs {
						if ev.ServiceID == sv.ServiceID && ev.ServerID != "" {
							if op, derr := s.TriggerDeployment(ctx, sysActor, TriggerDeployInput{
								OrgID:          rc.OrgID,
								EnvID:          ev.EnvID,
								CommitSHA:      pushEv.CommitSHA,
								Branch:         pushEv.Branch,
								IdempotencyKey: "gh:" + scopedDelKey + ":" + ev.EnvID,
							}); derr == nil {
								rec.OperationID = op.OperationID
								rec.Outcome = "deployment_queued"
							}
						}
					}
				}
			}
		}
	}

	rawRec, _ := json.Marshal(rec)
	_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableWebhooks, scopedDelKey, map[string]string{
			"org_id":      rc.OrgID,
			"repo_id":     rc.RepoID,
			"record_json": string(rawRec),
		})
	})
	return rec, nil
}

// BeginMetricsScrapeTokenOverlapRotation mints a replacement Prometheus / OpenMetrics bearer token
// while setting GraceExpiresAt on oldTokenID so both scrapers succeed during dual-token overlap.
func (s *Service) BeginMetricsScrapeTokenOverlapRotation(
	ctx context.Context,
	actor *domain.User,
	orgID, oldTokenID, replacementName string,
	graceTTLSeconds int,
) (domain.MetricsScrapeTokenRotationReport, string, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleAdmin, "metrics_token.rotate_begin")
	if err != nil {
		return domain.MetricsScrapeTokenRotationReport{}, "", err
	}
	oldRec, err := getScopedByID[domain.MetricsScrapeTokenRecord](ctx, s.Core.DB, domain.TableMetricsTokens, strings.TrimSpace(oldTokenID), org.OrgID)
	if err != nil || oldRec.RevokedAt != nil {
		return domain.MetricsScrapeTokenRotationReport{}, "", ErrNotFound
	}
	if graceTTLSeconds <= 0 {
		graceTTLSeconds = 1800
	}
	newName := strings.TrimSpace(replacementName)
	if newName == "" {
		newName = oldRec.Name + " (rotated)"
	}

	newRec, rawTok, err := s.MintMetricsScrapeToken(ctx, actor, org.OrgID, newName)
	if err != nil {
		return domain.MetricsScrapeTokenRotationReport{}, "", err
	}
	now := time.Now().UTC()
	graceExp := now.Add(time.Duration(graceTTLSeconds) * time.Second)

	oldRec.GraceExpiresAt = &graceExp
	oldRaw, _ := json.Marshal(oldRec)
	_ = upsertRow(ctx, s.Core.DB, domain.TableMetricsTokens, oldRec.TokenID, map[string]string{
		"org_id":       oldRec.OrgID,
		"token_sha256": oldRec.TokenSHA256,
		"record_json":  string(oldRaw),
	})

	newRec.ReplacesTokenID = oldRec.TokenID
	newRaw, _ := json.Marshal(newRec)
	_ = upsertRow(ctx, s.Core.DB, domain.TableMetricsTokens, newRec.TokenID, map[string]string{
		"org_id":       newRec.OrgID,
		"token_sha256": newRec.TokenSHA256,
		"record_json":  string(newRaw),
	})

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "metrics_token", newRec.TokenID, "metrics_token.rotate_begin", "allow",
		fmt.Sprintf("started dual-token OpenMetrics scrape overlap %s -> %s (grace=%ds)", oldRec.TokenID, newRec.TokenID, graceTTLSeconds))

	return domain.MetricsScrapeTokenRotationReport{
		OrgID:                org.OrgID,
		PreviousTokenID:      oldRec.TokenID,
		ActiveTokenID:        newRec.TokenID,
		ActiveTokenPrefix:    newRec.TokenPrefix,
		OverlapActive:        true,
		GraceExpiresAt:       &graceExp,
		PreviousTokenRevoked: false,
		UpdatedAt:            now,
	}, rawTok, nil
}

// FinalizeMetricsScrapeTokenRotation revokes oldTokenID immediately and promotes activeTokenID as sole scraper token.
func (s *Service) FinalizeMetricsScrapeTokenRotation(
	ctx context.Context,
	actor *domain.User,
	orgID, oldTokenID, activeTokenID string,
) (domain.MetricsScrapeTokenRotationReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleAdmin, "metrics_token.rotate_finalize")
	if err != nil {
		return domain.MetricsScrapeTokenRotationReport{}, err
	}
	activeRec, err := getScopedByID[domain.MetricsScrapeTokenRecord](ctx, s.Core.DB, domain.TableMetricsTokens, strings.TrimSpace(activeTokenID), org.OrgID)
	if err != nil || activeRec.RevokedAt != nil {
		return domain.MetricsScrapeTokenRotationReport{}, ErrNotFound
	}
	if err := s.RevokeMetricsScrapeToken(ctx, actor, org.OrgID, strings.TrimSpace(oldTokenID)); err != nil {
		return domain.MetricsScrapeTokenRotationReport{}, err
	}

	now := time.Now().UTC()
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "metrics_token", activeRec.TokenID, "metrics_token.rotate_finalize", "allow",
		fmt.Sprintf("finalized OpenMetrics scrape token rotation; revoked %s, active %s", strings.TrimSpace(oldTokenID), activeRec.TokenID))

	return domain.MetricsScrapeTokenRotationReport{
		OrgID:                org.OrgID,
		PreviousTokenID:      strings.TrimSpace(oldTokenID),
		ActiveTokenID:        activeRec.TokenID,
		ActiveTokenPrefix:    activeRec.TokenPrefix,
		OverlapActive:        false,
		PreviousTokenRevoked: true,
		UpdatedAt:            now,
	}, nil
}
