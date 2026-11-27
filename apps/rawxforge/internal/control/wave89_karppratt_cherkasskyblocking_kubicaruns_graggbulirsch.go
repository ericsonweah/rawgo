package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/primitives/cherkasskyblocking"
	"github.com/ericsonweah/rawgo/primitives/graggbulirsch"
	"github.com/ericsonweah/rawgo/primitives/karppratt"
	"github.com/ericsonweah/rawgo/primitives/kubicaruns"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/vault"
)

func orgVaultKEKName(orgID string) string {
	return "org-kek-" + strings.TrimSpace(orgID)
}

func orgSecretEnvelopeAAD(orgID, secretID string) []byte {
	return []byte("rawxforge.secret.envelope.v1|org:" + strings.TrimSpace(orgID) + "|secret:" + strings.TrimSpace(secretID))
}

func orgBackingEnvelopeAAD(orgID, backingID string) []byte {
	return []byte("rawxforge.backing.envelope.v1|org:" + strings.TrimSpace(orgID) + "|backing:" + strings.TrimSpace(backingID))
}

// ============================================================================
// Pillar 1 (577th): Karp-Miller-Rosenberg & Real-Time KMP Scanner (/servers + HostAgent)
// ============================================================================

// RunKarpPrattInput configures a Wave 89 (577th) KMR doubling-rank & real-time KMP scan.
type RunKarpPrattInput struct {
	OrgID              string `json:"org_id"`
	ServerID           string `json:"server_id,omitempty"`
	ScannerName        string `json:"scanner_name"`
	Preset             string `json:"preset"`
	StrictOracleSwitch bool   `json:"strict_oracle_switch,omitempty"`
}

// RunOrgKarpPrattCertify executes Karp-Miller-Rosenberg & Real-Time KMP (577th)
// and co-verifies on the enrolled HostAgent when online.
func (s *Service) RunOrgKarpPrattCertify(ctx context.Context, actor *domain.User, in RunKarpPrattInput) (domain.KarpPrattProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "karppratt.certify")
	if err != nil {
		return domain.KarpPrattProofRecord{}, err
	}

	spec := karppratt.PresetKarpPrattSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := karppratt.CertifyKarpPratt(spec)
	if err != nil {
		return domain.KarpPrattProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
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
			var hResp agent.CertifyHostKarpPrattResp
			if invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "CertifyHostKarpPratt",
				agent.CertifyHostKarpPrattReq{Spec: spec}, &hResp,
				rpc.CallOptions{Version: agent.AgentContractV2}) == nil &&
				hResp.Report.ProofDigestSHA256 == rep.ProofDigestSHA256 {
				hostVerified = true
			}
			_ = rpcCli.Close()
		}
	}

	stats := make([]domain.KarpPrattRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		stats[i] = domain.KarpPrattRuleRecordItem{
			SigID:                   rs.SigID,
			Pattern:                 rs.Pattern,
			PatternLenM:             rs.PatternLenM,
			ExactMinPeriodP:         rs.ExactMinPeriodP,
			KMRDoublingLevels:       rs.KMRDoublingLevels,
			RealTimeTransSteps:      rs.RealTimeTransSteps,
			MaxStepsPerByte:         rs.MaxStepsPerByte,
			StrongKMPComparisons:    rs.StrongKMPComparisons,
			MaxStrongKMPDelay:       rs.MaxStrongKMPDelay,
			StrongBorderSkips:       rs.StrongBorderSkips,
			MatchesFound:            rs.MatchesFound,
			Severity:                rs.Severity,
			ConstantScanWorkspaceOK: rs.ConstantScanWorkspaceOK,
			RealTimeUnitStepOK:      rs.RealTimeUnitStepOK,
			TwoNStrongBoundOK:       rs.TwoNStrongBoundOK,
			KMROracleExactMatchOK:   rs.KMROracleExactMatchOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.KarpPrattProofRecord{
		ProofID:                 rep.ProofID + "_" + genID("kpr")[4:10],
		OrgID:                   org.OrgID,
		ServerID:                resolvedSrvID,
		PrimitiveOrdinal:        rep.PrimitiveOrdinal,
		ScannerName:             rep.ScannerName,
		Preset:                  rep.Preset,
		SignaturesCount:         rep.SignaturesCount,
		StreamBytesN:            rep.StreamBytesN,
		KMRTextDoublingLevels:   rep.KMRTextDoublingLevels,
		TotalRealTimeSteps:      rep.TotalRealTimeSteps,
		TotalStrongComparisons:  rep.TotalStrongComparisons,
		TotalStrongBorderSkips:  rep.TotalStrongBorderSkips,
		MaxObservedStrongDelay:  rep.MaxObservedStrongDelay,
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
		RealTimeUnitStepAllOK:   rep.RealTimeUnitStepAllOK,
		TwoNStrongBoundAllOK:    rep.TwoNStrongBoundAllOK,
		KMROracleExactAllOK:     rep.KMROracleExactAllOK,
		AssuranceScorePct:       rep.AssuranceScorePct,
		HostAgentVerified:       hostVerified,
		StrictOracleSwitch:      in.StrictOracleSwitch,
		Diagnostic:              rep.Diagnostic,
		RuleStats:               stats,
		Verdict:                 rep.Verdict,
		GateKarpPrattSafe:       rep.GateKarpPrattSafe,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		CertifiedBy:             actor.Email,
		CertifiedAt:             time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableKarpPrattProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   resolvedSrvID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.KarpPrattProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "karppratt_proof", rec.ProofID, "karppratt.certify", "allow",
		fmt.Sprintf("KarpPratt(577th) %s (%s) verdict=%s rtSteps=%d kmrLvls=%d host=%v",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalRealTimeSteps, rec.KMRTextDoublingLevels, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgKarpPrattProofs lists KarpPratt (577th) proofs newest-first.
func (s *Service) ListOrgKarpPrattProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.KarpPrattProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "karppratt.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.KarpPrattProofRecord](ctx, s.Core.DB, domain.TableKarpPrattProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (578th): Cherkassky & Goldberg (1997) Push-Relabel (/networking + HostAgent)
// ============================================================================

// RunCherkasskyBlockingInput configures a Cherkassky-Goldberg (578th) Highest-Label Push-Relabel run.
type RunCherkasskyBlockingInput struct {
	OrgID              string `json:"org_id"`
	ServerID           string `json:"server_id,omitempty"`
	TopologyName       string `json:"topology_name"`
	Preset             string `json:"preset"`
	StrictOracleSwitch bool   `json:"strict_oracle_switch,omitempty"`
}

// RunOrgCherkasskyBlockingCertify executes Cherkassky & Goldberg's (578th) Highest-Label Push-Relabel
// & Gap-Heuristic min-cut certifier and co-verifies on the enrolled HostAgent when online.
func (s *Service) RunOrgCherkasskyBlockingCertify(ctx context.Context, actor *domain.User, in RunCherkasskyBlockingInput) (domain.CherkasskyBlockingProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "cherkasskyblocking.certify")
	if err != nil {
		return domain.CherkasskyBlockingProofRecord{}, err
	}

	spec := cherkasskyblocking.PresetCherkasskyBlockingSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TopologyName))
	rep, err := cherkasskyblocking.CertifyCherkasskyBlocking(spec)
	if err != nil {
		return domain.CherkasskyBlockingProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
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
			var hResp agent.CertifyHostCherkasskyBlockingResp
			if invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "CertifyHostCherkasskyBlocking",
				agent.CertifyHostCherkasskyBlockingReq{Spec: spec}, &hResp,
				rpc.CallOptions{Version: agent.AgentContractV2}) == nil &&
				hResp.Report.ProofDigestSHA256 == rep.ProofDigestSHA256 {
				hostVerified = true
			}
			_ = rpcCli.Close()
		}
	}

	crossing := make([]domain.CherkasskyBlockingCrossingRecordItem, len(rep.SaturatedCrossingArcs))
	for i, c := range rep.SaturatedCrossingArcs {
		crossing[i] = domain.CherkasskyBlockingCrossingRecordItem{
			FromNode:     c.FromNode,
			ToNode:       c.ToNode,
			CapacityGbps: c.CapacityGbps,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.CherkasskyBlockingProofRecord{
		ProofID:                    rep.ProofID + "_" + genID("chk")[4:10],
		OrgID:                      org.OrgID,
		ServerID:                   resolvedSrvID,
		PrimitiveOrdinal:           rep.PrimitiveOrdinal,
		TopologyName:               rep.TopologyName,
		Preset:                     rep.Preset,
		SourceNode:                 rep.SourceNode,
		SinkNode:                   rep.SinkNode,
		VerticesCount:              rep.VerticesCount,
		DirectedEdgesCount:         rep.DirectedEdgesCount,
		SaturatingPushesCount:      rep.SaturatingPushesCount,
		NonsaturatingPushesCount:   rep.NonsaturatingPushesCount,
		LocalRelabelsCount:         rep.LocalRelabelsCount,
		GlobalRelabelPasses:        rep.GlobalRelabelPasses,
		GapHeuristicEvents:         rep.GapHeuristicEvents,
		GapEvictedVertices:         rep.GapEvictedVertices,
		CertifiedMaxFlowGbps:       rep.CertifiedMaxFlowGbps,
		CertifiedMinCutGbps:        rep.CertifiedMinCutGbps,
		EdmondsKarpOracleFlowGbps:  rep.EdmondsKarpOracleFlowGbps,
		DemandFloorGbps:            rep.DemandFloorGbps,
		PartitionSourceSideS:       rep.PartitionSourceSideS,
		PartitionSinkSideT:         rep.PartitionSinkSideT,
		SaturatedCrossingArcs:      crossing,
		RiskUtilizationPct:         rep.RiskUtilizationPct,
		ClampedRiskRingPct:         rep.ClampedRiskRingPct,
		ClampedAssurancePct:        clampPctInt(float64(rep.AssuranceScorePct)),
		MaxFlowEqualsMinCutOK:      rep.MaxFlowEqualsMinCutOK,
		FlowConservationValidOK:    rep.FlowConservationValidOK,
		ValidDistanceLabelingAllOK: rep.ValidDistanceLabelingAllOK,
		EdmondsKarpExactMatchOK:    rep.EdmondsKarpExactMatchOK,
		AssuranceScorePct:          rep.AssuranceScorePct,
		HostAgentVerified:          hostVerified,
		StrictOracleSwitch:         in.StrictOracleSwitch,
		Diagnostic:                 rep.Diagnostic,
		Verdict:                    rep.Verdict,
		GateCherkasskyBlockingSafe: rep.GateCherkasskyBlockingSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		CertifiedBy:                actor.Email,
		CertifiedAt:                time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableCherkasskyBlockingProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   resolvedSrvID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.CherkasskyBlockingProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "cherkasskyblocking_proof", rec.ProofID, "cherkasskyblocking.certify", "allow",
		fmt.Sprintf("CherkasskyBlocking(578th) %s (%s) verdict=%s minCut=%dGbps gapEvict=%d host=%v",
			rec.TopologyName, rec.Preset, rec.Verdict, rec.CertifiedMinCutGbps, rec.GapEvictedVertices, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgCherkasskyBlockingProofs lists Cherkassky-Goldberg (578th) proofs newest-first.
func (s *Service) ListOrgCherkasskyBlockingProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.CherkasskyBlockingProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "cherkasskyblocking.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.CherkasskyBlockingProofRecord](ctx, s.Core.DB, domain.TableCherkasskyBlockingProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (579th): Kubica, Radoszewski, Rytter & Waleń Dual Lyndon-Root Runs (/observability)
// ============================================================================

// RunKubicaRunsInput configures a Wave 89 (579th) Dual Lyndon-Root & Distinct-Squares scan.
type RunKubicaRunsInput struct {
	OrgID              string `json:"org_id"`
	ScannerName        string `json:"scanner_name"`
	Preset             string `json:"preset"`
	StrictOracleSwitch bool   `json:"strict_oracle_switch,omitempty"`
}

// RunOrgKubicaRunsScan executes Kubica et al.'s (579th) Dual Lyndon-Root & Distinct-Squares scanner.
func (s *Service) RunOrgKubicaRunsScan(ctx context.Context, actor *domain.User, in RunKubicaRunsInput) (domain.KubicaRunsScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "kubicaruns.scan")
	if err != nil {
		return domain.KubicaRunsScanRecord{}, err
	}

	spec := kubicaruns.PresetKubicaRunsSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := kubicaruns.ScanKubicaRuns(spec)
	if err != nil {
		return domain.KubicaRunsScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	audits := make([]domain.KubicaStreamRecordItem, len(rep.StreamAudits))
	for i, sa := range rep.StreamAudits {
		audits[i] = domain.KubicaStreamRecordItem{
			StreamID:                        sa.StreamID,
			LengthN:                         sa.LengthN,
			Severity:                        sa.Severity,
			LyndonRootsEvaluated:            sa.LyndonRootsEvaluated,
			MaximalRunsCount:                sa.MaximalRunsCount,
			DistinctPrimitiveSquares:        sa.DistinctPrimitiveSquares,
			MaxRunExponent:                  sa.MaxRunExponent,
			RunsLessThanNOK:                 sa.RunsLessThanNOK,
			DistinctSquaresLessThanTwoNOK:   sa.DistinctSquaresLessThanTwoNOK,
			LyndonTreeCoversAllOracleRunsOK: sa.LyndonTreeCoversAllOracleRunsOK,
			SquareStormTriggered:            sa.SquareStormTriggered,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.KubicaRunsScanRecord{
		ScanID:                        rep.ScanID + "_" + genID("kbr")[4:10],
		OrgID:                         org.OrgID,
		PrimitiveOrdinal:              rep.PrimitiveOrdinal,
		ScannerName:                   rep.ScannerName,
		Preset:                        rep.Preset,
		StreamsCount:                  rep.StreamsCount,
		TotalTraceBytesN:              rep.TotalTraceBytesN,
		TotalLyndonRootsEvaluated:     rep.TotalLyndonRootsEvaluated,
		TotalMaximalRuns:              rep.TotalMaximalRuns,
		TotalDistinctPrimitiveSquares: rep.TotalDistinctPrimitiveSquares,
		MaxObservedExponent:           rep.MaxObservedExponent,
		TriggeredStormStreams:         rep.TriggeredStormStreams,
		WarnStreamsCount:              rep.WarnStreamsCount,
		CriticalStreamsCount:          rep.CriticalStreamsCount,
		WeightedAnomalyScore:          rep.WeightedAnomalyScore,
		AnomalyScoreCap:               rep.AnomalyScoreCap,
		ScoreUtilizationPct:           rep.ScoreUtilizationPct,
		ClampedScoreRingPct:           rep.ClampedScoreRingPct,
		ClampedHealthPct:              clampPctInt(float64(rep.HealthScorePct)),
		RunsLessThanNAllOK:            rep.RunsLessThanNAllOK,
		SquaresLessThanTwoNAllOK:      rep.SquaresLessThanTwoNAllOK,
		LyndonOracleExactAllOK:        rep.LyndonOracleExactAllOK,
		HealthScorePct:                rep.HealthScorePct,
		StrictOracleSwitch:            in.StrictOracleSwitch,
		Diagnostic:                    rep.Diagnostic,
		StreamAudits:                  audits,
		Verdict:                       rep.Verdict,
		GateKubicaRunsSafe:            rep.GateKubicaRunsSafe,
		ProofDigestSHA256:             rep.ProofDigestSHA256,
		ProofHeadHex:                  headHex,
		ProofTailHex:                  tailHex,
		ScannedBy:                     actor.Email,
		ScannedAt:                     time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableKubicaRunsScans, rec.ScanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.KubicaRunsScanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "kubicaruns_scan", rec.ScanID, "kubicaruns.scan", "allow",
		fmt.Sprintf("KubicaRuns(579th) %s (%s) verdict=%s runs=%d squares=%d",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalMaximalRuns, rec.TotalDistinctPrimitiveSquares))
	return rec, nil
}

// ListOrgKubicaRunsScans lists KubicaRuns (579th) scans newest-first.
func (s *Service) ListOrgKubicaRunsScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.KubicaRunsScanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "kubicaruns.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.KubicaRunsScanRecord](ctx, s.Core.DB, domain.TableKubicaRunsScans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (580th Milestone!): Gragg & Bulirsch-Stoer Rational Extrapolation (/billing)
// ============================================================================

// RunGraggBulirschInput configures a Wave 89 (580th Milestone!) FinOps horizon integration run.
type RunGraggBulirschInput struct {
	OrgID              string `json:"org_id"`
	PlannerName        string `json:"planner_name"`
	Preset             string `json:"preset"`
	StrictOracleSwitch bool   `json:"strict_oracle_switch,omitempty"`
}

// RunOrgGraggBulirschSolve executes Gragg & Bulirsch-Stoer's (580th Milestone!) Modified-Midpoint
// Rational Extrapolation FinOps horizon integrator.
func (s *Service) RunOrgGraggBulirschSolve(ctx context.Context, actor *domain.User, in RunGraggBulirschInput) (domain.GraggBulirschPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "graggbulirsch.solve")
	if err != nil {
		return domain.GraggBulirschPlanRecord{}, err
	}

	spec := graggbulirsch.PresetGraggBulirschSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PlannerName))
	rep, err := graggbulirsch.SolveGraggBulirsch(spec)
	if err != nil {
		return domain.GraggBulirschPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	audits := make([]domain.GraggBulirschChannelRecordItem, len(rep.ChannelAudits))
	for i, ca := range rep.ChannelAudits {
		audits[i] = domain.GraggBulirschChannelRecordItem{
			ChannelName:            ca.ChannelName,
			ModelKind:              ca.ModelKind,
			StagesUsedK:            ca.StagesUsedK,
			MaxSubstepsNK:          ca.MaxSubstepsNK,
			RawCoarseMidpointUSD:   ca.RawCoarseMidpointUSD,
			RungeKutta4BaselineUSD: ca.RungeKutta4BaselineUSD,
			BulirschStoerRational:  ca.BulirschStoerRational,
			AnalyticalExactUSD:     ca.AnalyticalExactUSD,
			RawMidpointAbsErr:      ca.RawMidpointAbsErr,
			RK4BaselineAbsErr:      ca.RK4BaselineAbsErr,
			BulirschStoerAbsErr:    ca.BulirschStoerAbsErr,
			GainOverMidpointRatio:  ca.GainOverMidpointRatio,
			GainOverRK4Ratio:       ca.GainOverRK4Ratio,
			EvenH2ParityVerifiedOK: ca.EvenH2ParityVerifiedOK,
			OutperformsRK4OK:       ca.OutperformsRK4OK,
			ClampedSpendSharePct:   ca.ClampedSpendSharePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.GraggBulirschPlanRecord{
		PlanID:                      rep.PlanID + "_" + genID("gbs")[4:10],
		OrgID:                       org.OrgID,
		PrimitiveOrdinal:            rep.PrimitiveOrdinal,
		Milestone580Reached:         rep.Milestone580Reached,
		PlannerName:                 rep.PlannerName,
		Preset:                      rep.Preset,
		ChannelsCount:               rep.ChannelsCount,
		TableauStagesK:              rep.TableauStagesK,
		RationalCellsEvaluated:      rep.RationalCellsEvaluated,
		TotalRawMidpointUSD:         rep.TotalRawMidpointUSD,
		ProjectedHorizonSpendUSD:    rep.ProjectedHorizonSpendUSD,
		WindowBudgetCapUSD:          rep.WindowBudgetCapUSD,
		MaxBulirschAbsErr:           rep.MaxBulirschAbsErr,
		MinGainOverRK4Ratio:         rep.MinGainOverRK4Ratio,
		SpendUtilizationPct:         rep.SpendUtilizationPct,
		ClampedSpendRingPct:         rep.ClampedSpendRingPct,
		ClampedAssurancePct:         clampPctInt(float64(rep.AssuranceScorePct)),
		EvenH2ParityAllOK:           rep.EvenH2ParityAllOK,
		BulirschOutperformsRK4AllOK: rep.BulirschOutperformsRK4AllOK,
		AssuranceScorePct:           rep.AssuranceScorePct,
		StrictOracleSwitch:          in.StrictOracleSwitch,
		Diagnostic:                  rep.Diagnostic,
		ChannelAudits:               audits,
		Verdict:                     rep.Verdict,
		GateGraggBulirschSafe:       rep.GateGraggBulirschSafe,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		ProofHeadHex:                headHex,
		ProofTailHex:                tailHex,
		SolvedBy:                    actor.Email,
		SolvedAt:                    time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableGraggBulirschPlans, rec.PlanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.GraggBulirschPlanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "graggbulirsch_plan", rec.PlanID, "graggbulirsch.solve", "allow",
		fmt.Sprintf("GraggBulirsch(580th Milestone!) %s (%s) verdict=%s spend=$%.2f/$%.2f",
			rec.PlannerName, rec.Preset, rec.Verdict, rec.ProjectedHorizonSpendUSD, rec.WindowBudgetCapUSD))
	return rec, nil
}

// ListOrgGraggBulirschPlans lists GraggBulirsch (580th Milestone!) plans newest-first.
func (s *Service) ListOrgGraggBulirschPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.GraggBulirschPlanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "graggbulirsch.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.GraggBulirschPlanRecord](ctx, s.Core.DB, domain.TableGraggBulirschPlans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}

// ============================================================================
// Deliverable 2: Multi-Host Live Zero-Downtime Blue/Green Host Evacuation,
// Live Persistent-Volume State Sync & Automated Decommission Handoff
// ============================================================================

// EvacuateHostWorkloadsInput configures Blue/Green host evacuation from SourceServerID to TargetServerID.
type EvacuateHostWorkloadsInput struct {
	OrgID                   string   `json:"org_id"`
	SourceServerID          string   `json:"source_server_id"`
	TargetServerID          string   `json:"target_server_id"`
	EnvIDs                  []string `json:"env_ids,omitempty"`
	PerformFinalDeltaSync   bool     `json:"perform_final_delta_sync"`
	ExportOffboardingBundle bool     `json:"export_offboarding_bundle"`
	DetachSourceServer      bool     `json:"detach_source_server"`
	DetachReason            string   `json:"detach_reason,omitempty"`
}

// EvacuateHostWorkloadsWithVolumeSyncAndDetach evacuates stateful multi-profile environments from
// SourceServerID (Blue) onto TargetServerID (Green) with zero active request drops:
//  1. Captures a SHA-256-verified persistent-volume snapshot on SourceServerID while SourceServerID keeps serving.
//  2. Re-binds the environment's target ServerID to TargetServerID, pre-hydrates shared/* persistent state onto
//     TargetServerID, and executes a full build/stage/readiness-verified deployment onto TargetServerID.
//  3. Optionally captures a final delta snapshot directly from SourceServerID's live shared/* directory and
//     restores any newly written state onto TargetServerID before re-issuing RFC 8555 ACME TLS 1.3 SNI onto TargetServerID.
//  4. Exports a SHA-256-verified standalone infrastructure handoff tarball and executes scoped DetachServer on SourceServerID.
func (s *Service) EvacuateHostWorkloadsWithVolumeSyncAndDetach(
	ctx context.Context,
	actor *domain.User,
	in EvacuateHostWorkloadsInput,
) (domain.HostBlueGreenEvacuationReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleAdmin, "server.evacuate_bluegreen")
	if err != nil {
		return domain.HostBlueGreenEvacuationReport{}, err
	}
	srcSrv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, strings.TrimSpace(in.SourceServerID), org.OrgID)
	if err != nil {
		return domain.HostBlueGreenEvacuationReport{}, ErrNotFound
	}
	dstSrv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, strings.TrimSpace(in.TargetServerID), org.OrgID)
	if err != nil {
		return domain.HostBlueGreenEvacuationReport{}, ErrNotFound
	}
	if srcSrv.ServerID == dstSrv.ServerID {
		return domain.HostBlueGreenEvacuationReport{}, fmt.Errorf("%w: target_server_id must differ from source_server_id", ErrInvalidInput)
	}
	if dstSrv.State != domain.ServerOnline {
		return domain.HostBlueGreenEvacuationReport{}, fmt.Errorf("%w: target server %s is not online (%s)", ErrInvalidInput, dstSrv.Name, dstSrv.State)
	}

	filterSet := make(map[string]bool, len(in.EnvIDs))
	for _, id := range in.EnvIDs {
		if clean := strings.TrimSpace(id); clean != "" {
			filterSet[clean] = true
		}
	}

	allEnvs := queryByOrg[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, org.OrgID)
	sort.Slice(allEnvs, func(i, j int) bool { return allEnvs[i].EnvID < allEnvs[j].EnvID })

	var targetEnvs []domain.Environment
	for _, env := range allEnvs {
		if len(filterSet) > 0 {
			if !filterSet[env.EnvID] {
				continue
			}
		} else if !slices.Contains(env.EffectiveServerIDs(), srcSrv.ServerID) || env.ActiveReleaseID == "" {
			continue
		}
		targetEnvs = append(targetEnvs, env)
	}
	if len(targetEnvs) == 0 {
		return domain.HostBlueGreenEvacuationReport{}, fmt.Errorf("%w: no active environments on source server %s to evacuate", ErrInvalidInput, srcSrv.ServerID)
	}

	tlsRecords := queryByOrg[domain.DomainTLSRecord](ctx, s.Core.DB, domain.TableDomainsTLS, org.OrgID)
	var receipts []domain.EvacuatedEnvironmentReceipt

	for _, env := range targetEnvs {
		// 1. Capture pre-stage SHA-256-verified persistent volume snapshot from SourceServerID
		preBkp, bErr := s.CreateVerifiedBackup(ctx, actor, org.OrgID, env.EnvID)
		if bErr != nil {
			return domain.HostBlueGreenEvacuationReport{}, fmt.Errorf("capture pre-evacuation backup for %s: %w", env.Name, bErr)
		}

		var activeCommit string
		if env.ActiveReleaseID != "" {
			if rel, rErr := getScopedByID[domain.Release](ctx, s.Core.DB, domain.TableReleases, env.ActiveReleaseID, org.OrgID); rErr == nil {
				activeCommit = rel.SourceCommit
			}
		}

		// 2. Re-bind environment record to TargetServerID while SourceServerID continues serving untouched
		env.ServerID = dstSrv.ServerID
		if len(env.ClusterServerIDs) > 0 {
			nextIDs := make([]string, 0, len(env.ClusterServerIDs))
			for _, sid := range env.ClusterServerIDs {
				if sid == srcSrv.ServerID {
					if !slices.Contains(nextIDs, dstSrv.ServerID) {
						nextIDs = append(nextIDs, dstSrv.ServerID)
					}
				} else if !slices.Contains(nextIDs, sid) {
					nextIDs = append(nextIDs, sid)
				}
			}
			env.ClusterServerIDs = nextIDs
		}
		env.UpdatedAt = time.Now().UTC()
		eRaw, _ := json.Marshal(env)
		if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
			return txUpsertMap(tx, domain.TableEnvironments, env.EnvID, map[string]string{
				"org_id":      env.OrgID,
				"project_id":  env.ProjectID,
				"service_id":  env.ServiceID,
				"server_id":   env.ServerID,
				"domain":      env.Domain,
				"record_json": string(eRaw),
			})
		}); err != nil {
			return domain.HostBlueGreenEvacuationReport{}, err
		}

		// 3. Pre-hydrate persistent volume onto TargetServerID before Green workload starts
		restResp, rErr := s.RestoreBackupToEnvironment(ctx, actor, org.OrgID, preBkp.BackupID, env.EnvID)
		if rErr != nil {
			return domain.HostBlueGreenEvacuationReport{}, fmt.Errorf("pre-hydrate volume onto %s for %s: %w", dstSrv.Name, env.Name, rErr)
		}

		// 4. Stage, readiness-check, and promote release on TargetServerID (Green)
		op, dErr := s.TriggerDeployment(ctx, actor, TriggerDeployInput{
			OrgID:          org.OrgID,
			EnvID:          env.EnvID,
			CommitSHA:      activeCommit,
			IdempotencyKey: fmt.Sprintf("evac:%s:%s->%s:%d", env.EnvID, srcSrv.ServerID, dstSrv.ServerID, time.Now().UnixNano()),
		})
		if dErr != nil {
			return domain.HostBlueGreenEvacuationReport{}, fmt.Errorf("trigger green deploy on %s for %s: %w", dstSrv.Name, env.Name, dErr)
		}
		doneOp, wErr := s.WaitForOperation(ctx, org.OrgID, op.OperationID)
		if wErr != nil || doneOp.State != domain.OpSucceeded {
			return domain.HostBlueGreenEvacuationReport{}, fmt.Errorf("green deploy on %s failed for %s: state=%s err=%v", dstSrv.Name, env.Name, doneOp.State, wErr)
		}

		// 5. Optional final delta persistent-volume sync directly from SourceServerID -> TargetServerID
		deltaID := ""
		deltaSHA := ""
		if in.PerformFinalDeltaSync {
			if srcCli, cErr := s.dialServerAgent(ctx, org.OrgID, srcSrv); cErr == nil {
				var bkResp agent.CreateBackupResp
				if invokeAgentRPC(ctx, srcCli, agent.AgentServiceName, "CreateBackup", agent.CreateBackupReq{
					EnvID:                   env.EnvID,
					Epoch:                   s.nextEpoch(),
					VerifyDisposableRestore: true,
				}, &bkResp, rpc.CallOptions{Version: agent.AgentContractV2}) == nil && len(bkResp.ArchiveBytes) > 0 {
					deltaID = genID("bkp")
					deltaSHA = bkResp.SHA256
					bkDir := filepath.Join(s.DataDir, "backups", org.OrgID)
					_ = os.MkdirAll(bkDir, 0o700)
					bkPath := filepath.Join(bkDir, deltaID+".tar.gz")
					_ = os.WriteFile(bkPath, bkResp.ArchiveBytes, 0o600)
					now := time.Now().UTC()
					deltaRec := domain.BackupRecord{
						BackupID:          deltaID,
						OrgID:             org.OrgID,
						EnvID:             env.EnvID,
						ReleaseID:         bkResp.ActiveReleaseID,
						SchemaVersion:     bkResp.SchemaVersion,
						Engine:            bkResp.Engine,
						ArchivePath:       bkPath,
						SHA256:            bkResp.SHA256,
						SizeBytes:         bkResp.SizeBytes,
						IntegrityVerified: bkResp.IntegrityVerified,
						RestoreTested:     bkResp.DisposableRestored,
						RestoreVerifiedAt: &now,
						Notes:             "Blue/Green final delta sync from " + srcSrv.Name,
						CreatedBy:         actor.UserID,
						CreatedAt:         now,
					}
					dRaw, _ := json.Marshal(deltaRec)
					_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
						return txUpsertMap(tx, domain.TableBackups, deltaRec.BackupID, map[string]string{
							"org_id":      org.OrgID,
							"env_id":      env.EnvID,
							"record_json": string(dRaw),
						})
					})
					if dstRest, drErr := s.RestoreBackupToEnvironment(ctx, actor, org.OrgID, deltaRec.BackupID, env.EnvID); drErr == nil {
						restResp = dstRest
					}
				}
				_ = srcCli.Close()
			}
		}

		// 6. Re-issue & install active ACME TLS 1.3 SNI leaf onto TargetServerID
		reissuedSerial := ""
		for _, tr := range tlsRecords {
			if tr.EnvID == env.EnvID && tr.Status == "active" && tr.IssuerMode == "acme_local_ca" {
				auto := tr.AutoRenew
				if upd, tErr := s.IssueDomainTLSWithOptions(ctx, actor, IssueDomainTLSInput{
					OrgID:         org.OrgID,
					EnvID:         env.EnvID,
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

		refreshedEnv, _ := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, env.EnvID, org.OrgID)
		receipts = append(receipts, domain.EvacuatedEnvironmentReceipt{
			EnvID:                 env.EnvID,
			EnvName:               env.Name,
			Domain:                env.Domain,
			PreStageBackupID:      preBkp.BackupID,
			PreStageBackupSHA256:  preBkp.SHA256,
			DeltaSyncBackupID:     deltaID,
			DeltaSyncBackupSHA256: deltaSHA,
			RestoredFilesCount:    restResp.RestoredFiles,
			PromotedOperationID:   doneOp.OperationID,
			PromotedReleaseID:     refreshedEnv.ActiveReleaseID,
			ReissuedTLSCertSerial: reissuedSerial,
		})
	}

	// 7. Export SHA-256-verified standalone offboarding archive when requested
	bundleSHA := ""
	bundleSize := 0
	if in.ExportOffboardingBundle {
		tarBytes, shaHex, exErr := s.ExportOrganizationBundle(ctx, actor, org.OrgID)
		if exErr != nil {
			return domain.HostBlueGreenEvacuationReport{}, fmt.Errorf("export standalone offboarding bundle: %w", exErr)
		}
		bundleSHA = shaHex
		bundleSize = len(tarBytes)
	}

	// 8. Execute scoped infrastructure detach on SourceServerID when requested
	detached := false
	hostNotified := false
	tokenRevoked := false
	if in.DetachSourceServer {
		reason := strings.TrimSpace(in.DetachReason)
		if reason == "" {
			reason = fmt.Sprintf("Blue/Green host evacuation completed onto %s (%s)", dstSrv.Name, dstSrv.ServerID)
		}
		detRes, detErr := s.DetachServer(ctx, actor, org.OrgID, srcSrv.ServerID, reason)
		if detErr != nil {
			return domain.HostBlueGreenEvacuationReport{}, fmt.Errorf("detach evacuated source server %s: %w", srcSrv.Name, detErr)
		}
		detached = detRes.Server.State == domain.ServerDetached
		hostNotified = detRes.HostAgentNotified
		tokenRevoked = detRes.VaultTokenRevoked
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "server", srcSrv.ServerID, "server.evacuate_bluegreen", "allow",
		fmt.Sprintf("evacuated %d environment(s) %s -> %s (detached=%v, handoffSHA=%s)",
			len(receipts), srcSrv.ServerID, dstSrv.ServerID, detached, shortSHA(bundleSHA)))

	return domain.HostBlueGreenEvacuationReport{
		OrgID:                      org.OrgID,
		SourceServerID:             srcSrv.ServerID,
		TargetServerID:             dstSrv.ServerID,
		EvacuatedEnvironments:      receipts,
		OffboardingBundleSHA256:    bundleSHA,
		OffboardingBundleSizeBytes: bundleSize,
		SourceServerDetached:       detached,
		SourceHostAgentNotified:    hostNotified,
		SourceVaultTokenRevoked:    tokenRevoked,
		CompletedAt:                time.Now().UTC(),
	}, nil
}

// ============================================================================
// Deliverable 3: Zero-Downtime Organization Vault Master-Key Rotation,
// Envelope KEK Re-Seal & Live Deployment Unseal Continuity
// ============================================================================

// RotateOrgVaultKEKInput configures a zero-downtime Vault Root Barrier + Org Envelope KEK rotation.
type RotateOrgVaultKEKInput struct {
	OrgID                 string `json:"org_id"`
	PerformBarrierRekey   bool   `json:"perform_barrier_rekey"`
	RetirePreviousKEK     bool   `json:"retire_previous_kek"`
}

// RotateOrgVaultMasterKEKAndResealSecrets executes an atomic, zero-plaintext-exposure cryptographic
// rotation across both Vault layers:
//  1. Optionally runs a Shamir 2-of-3 Root Barrier Master Key Rekey Ceremony (`StartRekeyCeremony` +
//     `SubmitUnsealShareForRekey`), atomically re-encrypting `vault_state.json` and updating `unseal_shares.enc`.
//  2. Rotates the organization's dedicated KMS Envelope KEK (`org-kek-<orgID>`) to `LatestVersion + 1`.
//  3. Rewraps every active environment secret (`SecretMetadata`) and managed backing-service credential
//     (`BackingServiceRecord`) in `orgID` via `s.Vault.RewrapEnvelope` (or seals any legacy un-enveloped entry)
//     under the new KEK epoch without exposing plaintext in logs, DB rows, or API responses.
//  4. Optionally trims retired KEK versions via `TrimKeyVersions` so stale pre-rotation envelopes fail closed.
func (s *Service) RotateOrgVaultMasterKEKAndResealSecrets(
	ctx context.Context,
	actor *domain.User,
	in RotateOrgVaultKEKInput,
) (domain.OrgVaultMasterKEKRotationReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleAdmin, "vault.rotate_master_kek")
	if err != nil {
		return domain.OrgVaultMasterKEKRotationReport{}, err
	}
	if s.Vault == nil || s.Vault.IsSealed() {
		return domain.OrgVaultMasterKEKRotationReport{}, errors.New("control: vault is unavailable or sealed")
	}

	kekName := orgVaultKEKName(org.OrgID)
	if _, err := s.Vault.CreateKey(kekName); err != nil {
		return domain.OrgVaultMasterKEKRotationReport{}, err
	}

	// Ensure every active env secret & backing service in orgID has an initial envelope before rotating KEK
	secretMetas := queryByOrg[domain.SecretMetadata](ctx, s.Core.DB, domain.TableSecrets, org.OrgID)
	for _, m := range secretMetas {
		if m.Revoked {
			continue
		}
		secMap, gErr := s.Vault.GetTenantSecret(org.OrgID, org.OrgID, m.VaultPath)
		if gErr != nil || secMap["value"] == "" {
			continue
		}
		if secMap["envelope_json"] == "" {
			envCT, eErr := s.Vault.EncryptEnvelope(kekName, []byte(secMap["value"]), orgSecretEnvelopeAAD(org.OrgID, m.SecretID))
			if eErr != nil {
				return domain.OrgVaultMasterKEKRotationReport{}, eErr
			}
			rawEnv, _ := json.Marshal(envCT)
			secMap["envelope_json"] = string(rawEnv)
			secMap["kek_version"] = strconv.Itoa(envCT.KeyVersion)
			if pErr := s.Vault.PutTenantSecret(org.OrgID, org.OrgID, m.VaultPath, secMap); pErr != nil {
				return domain.OrgVaultMasterKEKRotationReport{}, pErr
			}
		}
	}

	backingSvcs := queryByOrg[domain.BackingServiceRecord](ctx, s.Core.DB, domain.TableBackingServices, org.OrgID)
	for _, bs := range backingSvcs {
		if bs.VaultSecretPath == "" {
			continue
		}
		secMap, gErr := s.Vault.GetTenantSecret(org.OrgID, org.OrgID, bs.VaultSecretPath)
		if gErr != nil || secMap["secret"] == "" {
			continue
		}
		if secMap["envelope_json"] == "" {
			envCT, eErr := s.Vault.EncryptEnvelope(kekName, []byte(secMap["secret"]), orgBackingEnvelopeAAD(org.OrgID, bs.BackingID))
			if eErr != nil {
				return domain.OrgVaultMasterKEKRotationReport{}, eErr
			}
			rawEnv, _ := json.Marshal(envCT)
			secMap["envelope_json"] = string(rawEnv)
			secMap["kek_version"] = strconv.Itoa(envCT.KeyVersion)
			if pErr := s.Vault.PutTenantSecret(org.OrgID, org.OrgID, bs.VaultSecretPath, secMap); pErr != nil {
				return domain.OrgVaultMasterKEKRotationReport{}, pErr
			}
		}
	}

	prevInfo, prevKEKFP, err := s.Vault.KeyInfo(kekName)
	if err != nil {
		return domain.OrgVaultMasterKEKRotationReport{}, err
	}

	// 1. Optional Shamir 2-of-3 Root Barrier Master Key Rekey Ceremony
	barrierRekeyed := false
	prevBarrierFP := s.Vault.MasterBarrierFingerprintSHA256()
	newBarrierFP := prevBarrierFP
	if in.PerformBarrierRekey {
		sharesFile := filepath.Join(s.DataDir, "vault", "unseal_shares.enc")
		shareKEK, kErr := security.DeriveKey(s.appSecretBytes, "rawxforge-vault-unseal-shares-aes256", 32)
		if kErr != nil {
			return domain.OrgVaultMasterKEKRotationReport{}, kErr
		}
		sealedShares, rErr := os.ReadFile(sharesFile)
		if rErr != nil {
			return domain.OrgVaultMasterKEKRotationReport{}, fmt.Errorf("read vault unseal shares: %w", rErr)
		}
		rawShares, dErr := decryptLocalBlob(shareKEK, sealedShares)
		if dErr != nil {
			return domain.OrgVaultMasterKEKRotationReport{}, fmt.Errorf("decrypt vault unseal shares: %w", dErr)
		}
		var existingShares []vault.Share
		if jErr := json.Unmarshal(rawShares, &existingShares); jErr != nil {
			return domain.OrgVaultMasterKEKRotationReport{}, jErr
		}
		if _, sErr := s.Vault.StartRekeyCeremony(2, 3); sErr != nil {
			return domain.OrgVaultMasterKEKRotationReport{}, sErr
		}
		var rekeyRes *vault.RekeyResult
		for _, sh := range existingShares {
			res, subErr := s.Vault.SubmitUnsealShareForRekey(sh)
			if subErr != nil {
				return domain.OrgVaultMasterKEKRotationReport{}, subErr
			}
			rekeyRes = res
			if res.Completed {
				break
			}
		}
		if rekeyRes == nil || !rekeyRes.Completed || len(rekeyRes.NewShares) < 2 {
			return domain.OrgVaultMasterKEKRotationReport{}, errors.New("control: vault barrier rekey ceremony did not complete")
		}
		newRawShares, _ := json.Marshal(rekeyRes.NewShares[:2])
		newSealedShares, eErr := encryptLocalBlob(shareKEK, newRawShares)
		clear(newRawShares)
		if eErr != nil {
			return domain.OrgVaultMasterKEKRotationReport{}, eErr
		}
		if wErr := os.WriteFile(sharesFile, newSealedShares, 0o600); wErr != nil {
			return domain.OrgVaultMasterKEKRotationReport{}, wErr
		}
		barrierRekeyed = true
		newBarrierFP = s.Vault.MasterBarrierFingerprintSHA256()
	}

	// 2. Advance org KMS Envelope KEK to LatestVersion + 1
	if _, err := s.Vault.RotateKey(kekName); err != nil {
		return domain.OrgVaultMasterKEKRotationReport{}, err
	}
	newInfo, newKEKFP, err := s.Vault.KeyInfo(kekName)
	if err != nil {
		return domain.OrgVaultMasterKEKRotationReport{}, err
	}

	// 3. Rewrap all active environment secret envelopes under NewKEKVersion without decrypting payload ciphertexts
	resealedEnv := 0
	for _, m := range secretMetas {
		if m.Revoked {
			continue
		}
		secMap, gErr := s.Vault.GetTenantSecret(org.OrgID, org.OrgID, m.VaultPath)
		if gErr != nil || secMap["envelope_json"] == "" {
			continue
		}
		var envCT vault.EnvelopeCiphertext
		if err := json.Unmarshal([]byte(secMap["envelope_json"]), &envCT); err != nil {
			return domain.OrgVaultMasterKEKRotationReport{}, err
		}
		rewrapped, rwErr := s.Vault.RewrapEnvelope(envCT)
		if rwErr != nil {
			return domain.OrgVaultMasterKEKRotationReport{}, fmt.Errorf("rewrap secret %s: %w", m.Key, rwErr)
		}
		rawEnv, _ := json.Marshal(rewrapped)
		secMap["envelope_json"] = string(rawEnv)
		secMap["kek_version"] = strconv.Itoa(rewrapped.KeyVersion)
		if err := s.Vault.PutTenantSecret(org.OrgID, org.OrgID, m.VaultPath, secMap); err != nil {
			return domain.OrgVaultMasterKEKRotationReport{}, err
		}
		resealedEnv++
	}

	// Rewrap all managed backing-service credential envelopes in orgID
	resealedBacking := 0
	for _, bs := range backingSvcs {
		if bs.VaultSecretPath == "" {
			continue
		}
		secMap, gErr := s.Vault.GetTenantSecret(org.OrgID, org.OrgID, bs.VaultSecretPath)
		if gErr != nil || secMap["envelope_json"] == "" {
			continue
		}
		var envCT vault.EnvelopeCiphertext
		if err := json.Unmarshal([]byte(secMap["envelope_json"]), &envCT); err != nil {
			return domain.OrgVaultMasterKEKRotationReport{}, err
		}
		rewrapped, rwErr := s.Vault.RewrapEnvelope(envCT)
		if rwErr != nil {
			return domain.OrgVaultMasterKEKRotationReport{}, fmt.Errorf("rewrap backing secret %s: %w", bs.Name, rwErr)
		}
		rawEnv, _ := json.Marshal(rewrapped)
		secMap["envelope_json"] = string(rawEnv)
		secMap["kek_version"] = strconv.Itoa(rewrapped.KeyVersion)
		if err := s.Vault.PutTenantSecret(org.OrgID, org.OrgID, bs.VaultSecretPath, secMap); err != nil {
			return domain.OrgVaultMasterKEKRotationReport{}, err
		}
		resealedBacking++
	}

	// 4. Optionally trim retired KEK versions < newInfo.LatestVersion
	trimmedCnt := 0
	retired := false
	if in.RetirePreviousKEK {
		tc, tErr := s.Vault.TrimKeyVersions(kekName, newInfo.LatestVersion)
		if tErr != nil {
			return domain.OrgVaultMasterKEKRotationReport{}, tErr
		}
		trimmedCnt = tc
		retired = true
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "organization", org.OrgID, "vault.rotate_master_kek", "allow",
		fmt.Sprintf("rotated Vault KEK %s v%d->v%d (barrierRekey=%v, resealedEnv=%d, resealedBacking=%d, retiredOld=%v)",
			kekName, prevInfo.LatestVersion, newInfo.LatestVersion, barrierRekeyed, resealedEnv, resealedBacking, retired))

	return domain.OrgVaultMasterKEKRotationReport{
		OrgID:                       org.OrgID,
		KeyRingName:                 kekName,
		PrevKEKVersion:              prevInfo.LatestVersion,
		NewKEKVersion:               newInfo.LatestVersion,
		PrevKEKFingerprintSHA256:    prevKEKFP,
		NewKEKFingerprintSHA256:     newKEKFP,
		BarrierRekeyPerformed:       barrierRekeyed,
		PrevBarrierCommitmentSHA256: prevBarrierFP,
		NewBarrierCommitmentSHA256:  newBarrierFP,
		ResealedEnvSecretsCount:     resealedEnv,
		ResealedBackingSecretsCount: resealedBacking,
		TrimmedKEKVersionsCount:     trimmedCnt,
		PrevKEKRetired:              retired,
		CompletedAt:                 time.Now().UTC(),
	}, nil
}
