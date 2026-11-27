package control

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/primitives/fraenkelsquares"
	"github.com/ericsonweah/rawgo/primitives/orlinscaling"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/sbom"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/simonautomaton"
	"github.com/ericsonweah/rawgo/primitives/stoerneville"
	"github.com/ericsonweah/rawgo/primitives/store"
)

func (s *Service) pickOnlineTargetServer(ctx context.Context, orgID, requestedServerID string) (domain.Server, bool) {
	want := strings.TrimSpace(requestedServerID)
	servers := queryByOrg[domain.Server](ctx, s.Core.DB, domain.TableServers, orgID)
	for _, srv := range servers {
		if want != "" && srv.ServerID == want {
			return srv, srv.State == domain.ServerOnline
		}
		if want == "" && srv.State == domain.ServerOnline {
			return srv, true
		}
	}
	return domain.Server{}, false
}

// ============================================================================
// Pillar 1 (581st): Simon (1993) & Hancart (1993) Sparse Minimal-Delay Automaton (/servers)
// ============================================================================

// RunSimonAutomatonInput configures a Wave 90 (581st) sparse minimal-delay LSM certification.
type RunSimonAutomatonInput struct {
	OrgID              string `json:"org_id"`
	ServerID           string `json:"server_id,omitempty"`
	ScannerName        string `json:"scanner_name"`
	Preset             string `json:"preset"`
	StrictOracleSwitch bool   `json:"strict_oracle_switch,omitempty"`
}

// RunOrgSimonAutomatonCertify executes Simon (1993) & Hancart (1993) sparse minimal-delay LSM certification,
// dispatching to the online Customer-Host Agent over TLS 1.3 RPC when enrolled.
func (s *Service) RunOrgSimonAutomatonCertify(ctx context.Context, actor *domain.User, in RunSimonAutomatonInput) (domain.SimonAutomatonProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "simonautomaton.certify")
	if err != nil {
		return domain.SimonAutomatonProofRecord{}, err
	}

	spec := simonautomaton.PresetSimonAutomatonSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))

	var (
		rep         *simonautomaton.SimonAutomatonReport
		hostVer     bool
		receiptPath string
		usedSrvID   string
	)
	if srv, ok := s.pickOnlineTargetServer(ctx, org.OrgID, strings.TrimSpace(in.ServerID)); ok {
		usedSrvID = srv.ServerID
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, srv); dErr == nil {
			var rpcResp agent.CertifyHostSimonAutomatonResp
			if invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostSimonAutomaton", agent.CertifyHostSimonAutomatonReq{
				Spec: spec,
			}, &rpcResp, rpc.CallOptions{Version: agent.AgentContractV2}) == nil {
				cp := rpcResp.Report
				rep = &cp
				hostVer = true
				receiptPath = rpcResp.ReceiptPath
			}
			_ = cli.Close()
		}
	}
	if rep == nil {
		localRep, cErr := simonautomaton.CertifySimonAutomaton(spec)
		if cErr != nil {
			return domain.SimonAutomatonProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	rules := make([]domain.SimonAutomatonRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		rules[i] = domain.SimonAutomatonRuleRecordItem{
			SigID:                   rs.SigID,
			Pattern:                 rs.Pattern,
			PatternLenM:             rs.PatternLenM,
			ExactMinPeriodP:         rs.ExactMinPeriodP,
			BackwardArcsCount:       rs.BackwardArcsCount,
			ByteComparisons:         rs.ByteComparisons,
			HancartUpperBoundComps:  rs.HancartUpperBoundComps,
			SpineHits:               rs.SpineHits,
			BackArcHits:             rs.BackArcHits,
			MaxDelayObserved:        rs.MaxDelayObserved,
			MatchesFound:            rs.MatchesFound,
			ComparisonsPerByte:      rs.ComparisonsPerByte,
			Severity:                rs.Severity,
			SparseBackArcsAtMostMOK: rs.SparseBackArcsAtMostMOK,
			HancartBoundSatisfiedOK: rs.HancartBoundSatisfiedOK,
			ConstantScanWorkspaceOK: rs.ConstantScanWorkspaceOK,
			OracleExactMatchOK:      rs.OracleExactMatchOK,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.SimonAutomatonProofRecord{
		ProofID:                 rep.ProofID + "_" + genID("sma")[4:10],
		OrgID:                   org.OrgID,
		ServerID:                usedSrvID,
		PrimitiveOrdinal:        rep.PrimitiveOrdinal,
		ScannerName:             rep.ScannerName,
		Preset:                  rep.Preset,
		SignaturesCount:         rep.SignaturesCount,
		StreamBytesN:            rep.StreamBytesN,
		TotalBackwardArcs:       rep.TotalBackwardArcs,
		TotalByteComparisons:    rep.TotalByteComparisons,
		TotalSpineHits:          rep.TotalSpineHits,
		TotalBackArcHits:        rep.TotalBackArcHits,
		MaxDelayObserved:        rep.MaxDelayObserved,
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
		AssuranceScorePct:       rep.AssuranceScorePct,
		SparseBackArcsAllOK:     rep.SparseBackArcsAllOK,
		HancartBoundAllOK:       rep.HancartBoundAllOK,
		ConstantWorkspaceAllOK:  rep.ConstantWorkspaceAllOK,
		OracleExactAllOK:        rep.OracleExactAllOK,
		StrictOracleSwitch:      in.StrictOracleSwitch,
		Diagnostic:              rep.Diagnostic,
		RuleStats:               rules,
		HostAgentVerified:       hostVer,
		HostAgentReceiptPath:    receiptPath,
		Verdict:                 rep.Verdict,
		GateSimonAutomatonSafe:  rep.GateSimonAutomatonSafe,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		CertifiedBy:             actor.Email,
		CertifiedAt:             time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSimonAutomatonProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   usedSrvID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.SimonAutomatonProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "simonautomaton_proof", rec.ProofID, "simonautomaton.certify", "allow",
		fmt.Sprintf("SimonAutomaton(581st) %s (%s) verdict=%s backArcs=%d comps=%d host_agent=%v",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalBackwardArcs, rec.TotalByteComparisons, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgSimonAutomatonProofs lists SimonAutomaton (581st) proofs newest-first.
func (s *Service) ListOrgSimonAutomatonProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.SimonAutomatonProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "simonautomaton.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.SimonAutomatonProofRecord](ctx, s.Core.DB, domain.TableSimonAutomatonProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (582nd): Orlin (1993) Strongly-Polynomial Delta-Scaling & Abundant-Arc Min-Cut (/networking)
// ============================================================================

// RunOrlinScalingInput configures a Wave 90 (582nd) Delta-Scaling & Abundant-Arc min-cut certification.
type RunOrlinScalingInput struct {
	OrgID              string `json:"org_id"`
	ServerID           string `json:"server_id,omitempty"`
	TopologyName       string `json:"topology_name"`
	Preset             string `json:"preset"`
	StrictOracleSwitch bool   `json:"strict_oracle_switch,omitempty"`
}

// RunOrgOrlinScalingCertify executes Orlin (1993) Delta-Scaling & Abundant-Arc min-cut certification,
// dispatching to the online Customer-Host Agent over TLS 1.3 RPC when enrolled.
func (s *Service) RunOrgOrlinScalingCertify(ctx context.Context, actor *domain.User, in RunOrlinScalingInput) (domain.OrlinScalingProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "orlinscaling.certify")
	if err != nil {
		return domain.OrlinScalingProofRecord{}, err
	}

	spec := orlinscaling.PresetOrlinScalingSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TopologyName))

	var (
		rep         *orlinscaling.OrlinScalingReport
		hostVer     bool
		receiptPath string
		usedSrvID   string
	)
	if srv, ok := s.pickOnlineTargetServer(ctx, org.OrgID, strings.TrimSpace(in.ServerID)); ok {
		usedSrvID = srv.ServerID
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, srv); dErr == nil {
			var rpcResp agent.CertifyHostOrlinScalingResp
			if invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostOrlinScaling", agent.CertifyHostOrlinScalingReq{
				Spec: spec,
			}, &rpcResp, rpc.CallOptions{Version: agent.AgentContractV2}) == nil {
				cp := rpcResp.Report
				rep = &cp
				hostVer = true
				receiptPath = rpcResp.ReceiptPath
			}
			_ = cli.Close()
		}
	}
	if rep == nil {
		localRep, cErr := orlinscaling.CertifyOrlinScaling(spec)
		if cErr != nil {
			return domain.OrlinScalingProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	cuts := make([]domain.OrlinScalingCutArcItem, len(rep.SaturatedCrossingArcs))
	for i, ca := range rep.SaturatedCrossingArcs {
		cuts[i] = domain.OrlinScalingCutArcItem{
			FromNode:     ca.FromNode,
			ToNode:       ca.ToNode,
			CapacityGbps: ca.CapacityGbps,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.OrlinScalingProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("osl")[4:10],
		OrgID:                     org.OrgID,
		ServerID:                  usedSrvID,
		PrimitiveOrdinal:          rep.PrimitiveOrdinal,
		TopologyName:              rep.TopologyName,
		Preset:                    rep.Preset,
		SourceNode:                rep.SourceNode,
		SinkNode:                  rep.SinkNode,
		VerticesCount:             rep.VerticesCount,
		DirectedEdgesCount:        rep.DirectedEdgesCount,
		InitialDeltaScale:         rep.InitialDeltaScale,
		DeltaScalingPhases:        rep.DeltaScalingPhases,
		DeltaAugmentations:        rep.DeltaAugmentations,
		AbundantArcMerges:         rep.AbundantArcMerges,
		ContractedSupernodesCount: rep.ContractedSupernodesCount,
		CertifiedMaxFlowGbps:      rep.CertifiedMaxFlowGbps,
		CertifiedMinCutGbps:       rep.CertifiedMinCutGbps,
		EdmondsKarpOracleFlowGbps: rep.EdmondsKarpOracleFlowGbps,
		DemandFloorGbps:           rep.DemandFloorGbps,
		PartitionSourceSideS:      rep.PartitionSourceSideS,
		PartitionSinkSideT:        rep.PartitionSinkSideT,
		SaturatedCrossingArcs:     cuts,
		RiskUtilizationPct:        rep.RiskUtilizationPct,
		ClampedRiskRingPct:        rep.ClampedRiskRingPct,
		ClampedAssurancePct:       clampPctInt(float64(rep.AssuranceScorePct)),
		AssuranceScorePct:         rep.AssuranceScorePct,
		MaxFlowEqualsMinCutOK:     rep.MaxFlowEqualsMinCutOK,
		FlowConservationValidOK:   rep.FlowConservationValidOK,
		DeltaResidualOptimalityOK: rep.DeltaResidualOptimalityOK,
		EdmondsKarpExactMatchOK:   rep.EdmondsKarpExactMatchOK,
		StrictOracleSwitch:        in.StrictOracleSwitch,
		Diagnostic:                rep.Diagnostic,
		HostAgentVerified:         hostVer,
		HostAgentReceiptPath:      receiptPath,
		Verdict:                   rep.Verdict,
		GateOrlinScalingSafe:      rep.GateOrlinScalingSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		CertifiedBy:               actor.Email,
		CertifiedAt:               time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableOrlinScalingProofs, rec.ProofID, map[string]string{
			"org_id":      org.OrgID,
			"server_id":   usedSrvID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.OrlinScalingProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "orlinscaling_proof", rec.ProofID, "orlinscaling.certify", "allow",
		fmt.Sprintf("OrlinScaling(582nd) %s (%s) verdict=%s minCut=%dGbps abundantMerges=%d host_agent=%v",
			rec.TopologyName, rec.Preset, rec.Verdict, rec.CertifiedMinCutGbps, rec.AbundantArcMerges, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgOrlinScalingProofs lists OrlinScaling (582nd) proofs newest-first.
func (s *Service) ListOrgOrlinScalingProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.OrlinScalingProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "orlinscaling.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.OrlinScalingProofRecord](ctx, s.Core.DB, domain.TableOrlinScalingProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (583rd): Fraenkel-Simpson (1998) & Ilie (2007) Distinct-Squares Scanner (/observability)
// ============================================================================

// RunFraenkelSquaresInput configures a Wave 90 (583rd) Three-Squares Prefix Lemma & Distinct-Squares scan.
type RunFraenkelSquaresInput struct {
	OrgID              string `json:"org_id"`
	ScannerName        string `json:"scanner_name"`
	Preset             string `json:"preset"`
	StrictOracleSwitch bool   `json:"strict_oracle_switch,omitempty"`
}

// RunOrgFraenkelSquaresScan executes Fraenkel & Simpson's (1998) Rightmost-Occurrence Three-Squares
// Prefix Lemma & Ilie's (2007) tight sigma(N) <= 2N - 2 distinct-squares span certification.
func (s *Service) RunOrgFraenkelSquaresScan(ctx context.Context, actor *domain.User, in RunFraenkelSquaresInput) (domain.FraenkelSquaresScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "fraenkelsquares.scan")
	if err != nil {
		return domain.FraenkelSquaresScanRecord{}, err
	}

	spec := fraenkelsquares.PresetFraenkelSquaresSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := fraenkelsquares.ScanFraenkelSquares(spec)
	if err != nil {
		return domain.FraenkelSquaresScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	audits := make([]domain.FraenkelStreamRecordItem, len(rep.StreamAudits))
	for i, sa := range rep.StreamAudits {
		audits[i] = domain.FraenkelStreamRecordItem{
			StreamID:                       sa.StreamID,
			LengthN:                        sa.LengthN,
			Severity:                       sa.Severity,
			TotalDistinctSquares:           sa.TotalDistinctSquares,
			DistinctPrimitiveSquares:       sa.DistinctPrimitiveSquares,
			MaxRightmostSquaresAtSinglePos: sa.MaxRightmostSquaresAtSinglePos,
			TightUpperBoundTwoNMinusTwo:    sa.TightUpperBoundTwoNMinusTwo,
			SquareDensityRatio:             sa.SquareDensityRatio,
			ThreeSquaresPrefixLemmaOK:      sa.ThreeSquaresPrefixLemmaOK,
			IlieTwoNMinusTwoBoundOK:        sa.IlieTwoNMinusTwoBoundOK,
			OracleExactMatchOK:             sa.OracleExactMatchOK,
			SquareCascadeTriggered:         sa.SquareCascadeTriggered,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.FraenkelSquaresScanRecord{
		ScanID:                        rep.ScanID + "_" + genID("fks")[4:10],
		OrgID:                         org.OrgID,
		PrimitiveOrdinal:              rep.PrimitiveOrdinal,
		ScannerName:                   rep.ScannerName,
		Preset:                        rep.Preset,
		StreamsCount:                  rep.StreamsCount,
		TotalTraceBytesN:              rep.TotalTraceBytesN,
		TotalDistinctSquares:          rep.TotalDistinctSquares,
		TotalDistinctPrimitiveSquares: rep.TotalDistinctPrimitiveSquares,
		MaxRightmostAtAnyPosition:     rep.MaxRightmostAtAnyPosition,
		TriggeredCascadeStreams:       rep.TriggeredCascadeStreams,
		WarnStreamsCount:              rep.WarnStreamsCount,
		CriticalStreamsCount:          rep.CriticalStreamsCount,
		WeightedAnomalyScore:          rep.WeightedAnomalyScore,
		AnomalyScoreCap:               rep.AnomalyScoreCap,
		ScoreUtilizationPct:           rep.ScoreUtilizationPct,
		ClampedScoreRingPct:           rep.ClampedScoreRingPct,
		ClampedHealthPct:              clampPctInt(float64(rep.HealthScorePct)),
		HealthScorePct:                rep.HealthScorePct,
		ThreeSquaresLemmaAllOK:        rep.ThreeSquaresLemmaAllOK,
		IlieBoundAllOK:                rep.IlieBoundAllOK,
		OracleExactAllOK:              rep.OracleExactAllOK,
		StrictOracleSwitch:            in.StrictOracleSwitch,
		Diagnostic:                    rep.Diagnostic,
		StreamAudits:                  audits,
		Verdict:                       rep.Verdict,
		GateFraenkelSquaresSafe:       rep.GateFraenkelSquaresSafe,
		ProofDigestSHA256:             rep.ProofDigestSHA256,
		ProofHeadHex:                  headHex,
		ProofTailHex:                  tailHex,
		ScannedBy:                     actor.Email,
		ScannedAt:                     time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableFraenkelSquaresScans, rec.ScanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.FraenkelSquaresScanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "fraenkelsquares_scan", rec.ScanID, "fraenkelsquares.scan", "allow",
		fmt.Sprintf("FraenkelSquares(583rd) %s (%s) verdict=%s squares=%d maxRightmost=%d",
			rec.ScannerName, rec.Preset, rec.Verdict, rec.TotalDistinctSquares, rec.MaxRightmostAtAnyPosition))
	return rec, nil
}

// ListOrgFraenkelSquaresScans lists FraenkelSquares (583rd) scans newest-first.
func (s *Service) ListOrgFraenkelSquaresScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.FraenkelSquaresScanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "fraenkelsquares.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.FraenkelSquaresScanRecord](ctx, s.Core.DB, domain.TableFraenkelSquaresScans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (584th): Stoer & Bulirsch Neville-Aitken h^2 Quadrature (/billing)
// ============================================================================

// RunStoerNevilleInput configures a Wave 90 (584th) FinOps Neville-Aitken h^2 quadrature run.
type RunStoerNevilleInput struct {
	OrgID              string `json:"org_id"`
	PlannerName        string `json:"planner_name"`
	Preset             string `json:"preset"`
	StrictOracleSwitch bool   `json:"strict_oracle_switch,omitempty"`
}

// RunOrgStoerNevilleSolve executes Stoer & Bulirsch's (584th) Neville-Aitken Divided-Difference
// h^2-Extrapolation Quadrature FinOps planner.
func (s *Service) RunOrgStoerNevilleSolve(ctx context.Context, actor *domain.User, in RunStoerNevilleInput) (domain.StoerNevillePlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "stoerneville.solve")
	if err != nil {
		return domain.StoerNevillePlanRecord{}, err
	}

	spec := stoerneville.PresetStoerNevilleSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PlannerName))
	rep, err := stoerneville.SolveStoerNeville(spec)
	if err != nil {
		return domain.StoerNevillePlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	audits := make([]domain.StoerNevilleChannelRecordItem, len(rep.ChannelAudits))
	for i, ca := range rep.ChannelAudits {
		audits[i] = domain.StoerNevilleChannelRecordItem{
			ChannelName:               ca.ChannelName,
			CurveKind:                 ca.CurveKind,
			OrderUsedM:                ca.OrderUsedM,
			FinestPanelsNM:            ca.FinestPanelsNM,
			CoarseTrapezoidUSD:        ca.CoarseTrapezoidUSD,
			CompositeSimpsonUSD:       ca.CompositeSimpsonUSD,
			StoerNevilleExtrapolated:  ca.StoerNevilleExtrapolated,
			AnalyticalExactUSD:        ca.AnalyticalExactUSD,
			PosterioriSubdiagEstErr:   ca.PosterioriSubdiagEstErr,
			CoarseTrapezoidAbsErr:     ca.CoarseTrapezoidAbsErr,
			CompositeSimpsonAbsErr:    ca.CompositeSimpsonAbsErr,
			StoerNevilleAbsErr:        ca.StoerNevilleAbsErr,
			GainOverSimpsonRatio:      ca.GainOverSimpsonRatio,
			PosterioriErrorEnclosesOK: ca.PosterioriErrorEnclosesOK,
			OutperformsSimpsonOK:      ca.OutperformsSimpsonOK,
			ClampedSpendSharePct:      ca.ClampedSpendSharePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.StoerNevillePlanRecord{
		PlanID:                    rep.PlanID + "_" + genID("stn")[4:10],
		OrgID:                     org.OrgID,
		PrimitiveOrdinal:          rep.PrimitiveOrdinal,
		PlannerName:               rep.PlannerName,
		Preset:                    rep.Preset,
		ChannelsCount:             rep.ChannelsCount,
		TableauOrderM:             rep.TableauOrderM,
		DividedDiffCellsEvaluated: rep.DividedDiffCellsEvaluated,
		TotalCoarseTrapezoidUSD:   rep.TotalCoarseTrapezoidUSD,
		ProjectedIntegralSpendUSD: rep.ProjectedIntegralSpendUSD,
		WindowBudgetCapUSD:        rep.WindowBudgetCapUSD,
		MaxNevilleAbsErr:          rep.MaxNevilleAbsErr,
		MinGainOverSimpsonRatio:   rep.MinGainOverSimpsonRatio,
		SpendUtilizationPct:       rep.SpendUtilizationPct,
		ClampedSpendRingPct:       rep.ClampedSpendRingPct,
		ClampedAssurancePct:       clampPctInt(float64(rep.AssuranceScorePct)),
		AssuranceScorePct:         rep.AssuranceScorePct,
		PosterioriBoundsAllOK:     rep.PosterioriBoundsAllOK,
		NevilleOutperformsAllOK:   rep.NevilleOutperformsAllOK,
		StrictOracleSwitch:        in.StrictOracleSwitch,
		Diagnostic:                rep.Diagnostic,
		ChannelAudits:             audits,
		Verdict:                   rep.Verdict,
		GateStoerNevilleSafe:      rep.GateStoerNevilleSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		SolvedBy:                  actor.Email,
		SolvedAt:                  time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableStoerNevillePlans, rec.PlanID, map[string]string{
			"org_id":      org.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.StoerNevillePlanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "stoerneville_plan", rec.PlanID, "stoerneville.solve", "allow",
		fmt.Sprintf("StoerNeville(584th) %s (%s) verdict=%s spend=$%.2f/$%.2f",
			rec.PlannerName, rec.Preset, rec.Verdict, rec.ProjectedIntegralSpendUSD, rec.WindowBudgetCapUSD))
	return rec, nil
}

// ListOrgStoerNevillePlans lists StoerNeville (584th) plans newest-first.
func (s *Service) ListOrgStoerNevillePlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.StoerNevillePlanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "stoerneville.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.StoerNevillePlanRecord](ctx, s.Core.DB, domain.TableStoerNevillePlans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}

// ============================================================================
// Deliverable 2: Multi-Host Live Zero-Downtime Cross-Region Stateful Canary
// Shadowing, Deterministic Traffic Replay & Instant Upstream Cutover
// ============================================================================

// CrossHostShadowCutoverInput configures live cross-host shadow mirroring, replay parity gating,
// stateful persistent-volume synchronization, and zero-drop ACME TLS 1.3 upstream cutover.
type CrossHostShadowCutoverInput struct {
	OrgID                     string   `json:"org_id"`
	PrimaryEnvID              string   `json:"primary_env_id"`
	CandidateEnvID            string   `json:"candidate_env_id"`
	CandidateCommitSHA        string   `json:"candidate_commit_sha"`
	PrimaryProbeBaseURL       string   `json:"primary_probe_base_url"`
	CandidateDirectProbeURL   string   `json:"candidate_direct_probe_url,omitempty"`
	ShadowTargetURL           string   `json:"shadow_target_url"`
	ReplayPaths               []string `json:"replay_paths"`
	ReplayIterations          int      `json:"replay_iterations"`
	VerifyStatefulItemsParity bool     `json:"verify_stateful_items_parity"`
	RequireExactBodyParity    bool     `json:"require_exact_body_parity"`
	PerformFinalDeltaSync     bool     `json:"perform_final_delta_sync"`
}

func probeStatefulItemsEndpoint(ctx context.Context, baseURL, hostHeader string) (int, []string, error) {
	u := strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/items"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, nil, err
	}
	if strings.TrimSpace(hostHeader) != "" {
		req.Host = strings.TrimSpace(hostHeader)
	}
	cli := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true},
		},
	}
	resp, err := cli.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if resp.StatusCode != http.StatusOK {
		return 0, nil, fmt.Errorf("items probe HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var parsed struct {
		OK    bool             `json:"ok"`
		Count int              `json:"count"`
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return 0, nil, err
	}
	keys := make([]string, 0, len(parsed.Items))
	for _, it := range parsed.Items {
		k, _ := it["key"].(string)
		v, _ := it["value"].(string)
		keys = append(keys, k+"="+v)
	}
	sort.Strings(keys)
	return parsed.Count, keys, nil
}

// RunCrossHostShadowReplayAndCutover stages a stateful candidate release on CandidateEnvID (TargetServer),
// mirrors 100% of live replay traffic from PrimaryEnvID (SourceServer) to CandidateEnvID, gates promotion on
// zero HTTP status/error divergences (and stateful /items parity), synchronizes any delta persistent-volume
// writes, and cuts PrimaryEnvID + ACME TLS 1.3 SNI over to TargetServer with zero active request drops.
func (s *Service) RunCrossHostShadowReplayAndCutover(
	ctx context.Context,
	actor *domain.User,
	in CrossHostShadowCutoverInput,
) (domain.CrossHostShadowCutoverReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleAdmin, "deploy.cross_host_shadow_cutover")
	if err != nil {
		return domain.CrossHostShadowCutoverReport{}, err
	}

	primEnv, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.PrimaryEnvID), org.OrgID)
	if err != nil {
		return domain.CrossHostShadowCutoverReport{}, ErrNotFound
	}
	candEnv, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.CandidateEnvID), org.OrgID)
	if err != nil {
		return domain.CrossHostShadowCutoverReport{}, ErrNotFound
	}
	if primEnv.ServerID == "" || candEnv.ServerID == "" || primEnv.ServerID == candEnv.ServerID {
		return domain.CrossHostShadowCutoverReport{}, fmt.Errorf("%w: primary and candidate environments must reside on distinct enrolled hosts", ErrInvalidInput)
	}

	srcSrv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, primEnv.ServerID, org.OrgID)
	if err != nil {
		return domain.CrossHostShadowCutoverReport{}, ErrNotFound
	}
	dstSrv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, candEnv.ServerID, org.OrgID)
	if err != nil {
		return domain.CrossHostShadowCutoverReport{}, ErrNotFound
	}

	// 1. Pre-stage SHA-256-verified persistent volume snapshot from PrimaryEnv (Host Alpha) -> CandidateEnv (Host Beta)
	preBkp, err := s.CreateVerifiedBackup(ctx, actor, org.OrgID, primEnv.EnvID)
	if err != nil {
		return domain.CrossHostShadowCutoverReport{}, fmt.Errorf("capture pre-shadow volume backup on %s: %w", srcSrv.Name, err)
	}
	if _, err := s.RestoreBackupToEnvironment(ctx, actor, org.OrgID, preBkp.BackupID, candEnv.EnvID); err != nil {
		return domain.CrossHostShadowCutoverReport{}, fmt.Errorf("pre-hydrate shadow volume on %s: %w", dstSrv.Name, err)
	}

	// 2. Deploy CandidateCommitSHA onto CandidateEnv (Host Beta) while PrimaryEnv (Host Alpha) continues serving untouched
	candOp, err := s.TriggerDeployment(ctx, actor, TriggerDeployInput{
		OrgID:          org.OrgID,
		EnvID:          candEnv.EnvID,
		CommitSHA:      strings.TrimSpace(in.CandidateCommitSHA),
		IdempotencyKey: fmt.Sprintf("shadow-cand:%s:%s:%d", candEnv.EnvID, strings.TrimSpace(in.CandidateCommitSHA), time.Now().UnixNano()),
	})
	if err != nil {
		return domain.CrossHostShadowCutoverReport{}, fmt.Errorf("trigger candidate deploy on %s: %w", dstSrv.Name, err)
	}
	doneCandOp, err := s.WaitForOperation(ctx, org.OrgID, candOp.OperationID)
	if err != nil || doneCandOp.State != domain.OpSucceeded {
		return domain.CrossHostShadowCutoverReport{}, fmt.Errorf("candidate deploy on %s failed: state=%s err=%v", dstSrv.Name, doneCandOp.State, err)
	}
	refreshedCandEnv, _ := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, candEnv.EnvID, org.OrgID)

	// 3. Enable 100% live asynchronous dark/shadow HTTP mirroring from Host Alpha -> Host Beta
	// and snapshot baseline cumulative host parity counters at the exact epoch boundary.
	shadowTarget := strings.TrimSpace(in.ShadowTargetURL)
	enabledPol, err := s.ConfigureEnvShadowMirror(ctx, actor, ConfigureShadowMirrorInput{
		OrgID:              org.OrgID,
		EnvID:              primEnv.EnvID,
		Enabled:            true,
		TargetURL:          shadowTarget,
		SamplePct:          100,
		SafeMethodsOnly:    true,
		RedactCredentials:  true,
		LatencyDeltaWarnMS: 250.0,
	})
	if err != nil {
		return domain.CrossHostShadowCutoverReport{}, fmt.Errorf("enable cross-host shadow mirror: %w", err)
	}
	baseMirrored := enabledPol.MirroredTotal
	baseStatusMatch := enabledPol.StatusMatchTotal
	baseStatusMismatch := enabledPol.StatusMismatchTotal
	baseBodyMatch := enabledPol.BodyMatchTotal
	baseBodyMismatch := enabledPol.BodyMismatchTotal
	baseShadowErr := enabledPol.ShadowErrorTotal

	disableMirror := func() {
		_, _ = s.ConfigureEnvShadowMirror(ctx, actor, ConfigureShadowMirrorInput{
			OrgID:           org.OrgID,
			EnvID:           primEnv.EnvID,
			Enabled:         false,
			TargetURL:       shadowTarget,
			SamplePct:       100,
			SafeMethodsOnly: true,
		})
	}

	// 4. Deterministic live traffic replay through PrimaryEnv's edge (mirrored in real time to Host Beta!)
	paths := in.ReplayPaths
	if len(paths) == 0 {
		paths = []string{"/healthz", "/version", "/items"}
	}
	iters := in.ReplayIterations
	if iters <= 0 {
		iters = 8
	}
	probeBase := strings.TrimRight(strings.TrimSpace(in.PrimaryProbeBaseURL), "/")
	probeCli := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{ServerName: primEnv.Domain, MinVersion: tls.VersionTLS13, InsecureSkipVerify: true},
		},
	}
	replayed := 0
	for round := 0; round < iters; round++ {
		for _, pth := range paths {
			if !strings.HasPrefix(pth, "/") {
				pth = "/" + pth
			}
			req, rErr := http.NewRequestWithContext(ctx, http.MethodGet, probeBase+pth, nil)
			if rErr != nil {
				continue
			}
			if primEnv.Domain != "" {
				req.Host = primEnv.Domain
			}
			if resp, pErr := probeCli.Do(req); pErr == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				replayed++
			}
		}
	}

	// Query flushed live shadow parity counters from Host Alpha (WaitPending inside GetShadowMirrorMetrics)
	var (
		deltaMirrored       uint64
		deltaStatusMatch    uint64
		deltaStatusMismatch uint64
		deltaBodyMatch      uint64
		deltaBodyMismatch   uint64
		deltaShadowErr      uint64
		recentDivs          []domain.ShadowDivergenceItem
	)
	for _, m := range s.ListOrgShadowMirrors(ctx, org.OrgID) {
		if m.EnvID == primEnv.EnvID {
			if m.MirroredTotal >= baseMirrored {
				deltaMirrored = m.MirroredTotal - baseMirrored
			}
			if m.StatusMatchTotal >= baseStatusMatch {
				deltaStatusMatch = m.StatusMatchTotal - baseStatusMatch
			}
			if m.StatusMismatchTotal >= baseStatusMismatch {
				deltaStatusMismatch = m.StatusMismatchTotal - baseStatusMismatch
			}
			if m.BodyMatchTotal >= baseBodyMatch {
				deltaBodyMatch = m.BodyMatchTotal - baseBodyMatch
			}
			if m.BodyMismatchTotal >= baseBodyMismatch {
				deltaBodyMismatch = m.BodyMismatchTotal - baseBodyMismatch
			}
			if m.ShadowErrorTotal >= baseShadowErr {
				deltaShadowErr = m.ShadowErrorTotal - baseShadowErr
			}
			recentDivs = m.RecentDivergences
		}
	}
	disableMirror()

	completed := deltaStatusMatch + deltaStatusMismatch + deltaShadowErr
	parityPct := 100.0
	if completed > 0 {
		parityPct = float64(deltaStatusMatch) * 100.0 / float64(completed)
	}

	itemsMatched := true
	itemsCnt := 0
	if in.VerifyStatefulItemsParity && strings.TrimSpace(in.CandidateDirectProbeURL) != "" {
		primCnt, primKeys, err1 := probeStatefulItemsEndpoint(ctx, probeBase, primEnv.Domain)
		candCnt, candKeys, err2 := probeStatefulItemsEndpoint(ctx, in.CandidateDirectProbeURL, candEnv.Domain)
		itemsCnt = candCnt
		if err1 != nil || err2 != nil || primCnt != candCnt || !slices.Equal(primKeys, candKeys) {
			itemsMatched = false
		}
	}

	abortReason := ""
	if deltaMirrored == 0 {
		abortReason = "zero shadow requests mirrored during replay window"
	} else if deltaStatusMismatch > 0 || deltaShadowErr > 0 {
		abortReason = fmt.Sprintf("shadow divergence detected: status_mismatch=%d shadow_errors=%d", deltaStatusMismatch, deltaShadowErr)
	} else if in.RequireExactBodyParity && deltaBodyMismatch > 0 {
		abortReason = fmt.Sprintf("shadow body parity mismatch: body_mismatch=%d", deltaBodyMismatch)
	} else if in.VerifyStatefulItemsParity && !itemsMatched {
		abortReason = "stateful /items ledger mismatch between primary and candidate hosts"
	}

	if abortReason != "" {
		s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", primEnv.EnvID, "deploy.cross_host_shadow_cutover", "deny",
			fmt.Sprintf("aborted cross-host cutover %s -> %s: %s", srcSrv.ServerID, dstSrv.ServerID, abortReason))
		return domain.CrossHostShadowCutoverReport{
			OrgID:                org.OrgID,
			PrimaryEnvID:         primEnv.EnvID,
			CandidateEnvID:       candEnv.EnvID,
			SourceServerID:       srcSrv.ServerID,
			TargetServerID:       dstSrv.ServerID,
			PreStageBackupID:     preBkp.BackupID,
			PreStageBackupSHA256: preBkp.SHA256,
			CandidateReleaseID:   refreshedCandEnv.ActiveReleaseID,
			ReplayedProbeCount:   replayed,
			MirroredTotal:        deltaMirrored,
			StatusMatchTotal:     deltaStatusMatch,
			StatusMismatchTotal:  deltaStatusMismatch,
			BodyMatchTotal:       deltaBodyMatch,
			BodyMismatchTotal:    deltaBodyMismatch,
			ShadowErrorTotal:     deltaShadowErr,
			ParityPct:            parityPct,
			StatefulItemsMatched: itemsMatched,
			StatefulItemsCount:   itemsCnt,
			RecentDivergences:    recentDivs,
			CutoverAborted:       true,
			AbortReason:          abortReason,
			Verdict:              "ABORTED_SHADOW_DIVERGENCE",
			CompletedAt:          time.Now().UTC(),
		}, nil
	}

	// 5. Shadow Parity Gate Passed -> Capture final delta volume snapshot on Host Alpha,
	// re-bind PrimaryEnv to Host Beta, restore full stateful volume, promote CandidateCommitSHA,
	// and re-issue RFC 8555 ACME TLS 1.3 SNI onto Host Beta!
	deltaID := ""
	deltaSHA := ""
	if in.PerformFinalDeltaSync {
		if deltaBkp, bErr := s.CreateVerifiedBackup(ctx, actor, org.OrgID, primEnv.EnvID); bErr == nil {
			deltaID = deltaBkp.BackupID
			deltaSHA = deltaBkp.SHA256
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
		return domain.CrossHostShadowCutoverReport{}, err
	}

	syncBkpID := preBkp.BackupID
	if deltaID != "" {
		syncBkpID = deltaID
	}
	if _, err := s.RestoreBackupToEnvironment(ctx, actor, org.OrgID, syncBkpID, primEnv.EnvID); err != nil {
		return domain.CrossHostShadowCutoverReport{}, fmt.Errorf("restore final stateful volume onto %s: %w", dstSrv.Name, err)
	}

	cutOp, err := s.TriggerDeployment(ctx, actor, TriggerDeployInput{
		OrgID:          org.OrgID,
		EnvID:          primEnv.EnvID,
		CommitSHA:      strings.TrimSpace(in.CandidateCommitSHA),
		IdempotencyKey: fmt.Sprintf("shadow-cutover:%s:%s->%s:%d", primEnv.EnvID, srcSrv.ServerID, dstSrv.ServerID, time.Now().UnixNano()),
	})
	if err != nil {
		return domain.CrossHostShadowCutoverReport{}, fmt.Errorf("trigger cutover deploy on %s: %w", dstSrv.Name, err)
	}
	doneCutOp, err := s.WaitForOperation(ctx, org.OrgID, cutOp.OperationID)
	if err != nil || doneCutOp.State != domain.OpSucceeded {
		return domain.CrossHostShadowCutoverReport{}, fmt.Errorf("cutover deploy on %s failed: state=%s err=%v", dstSrv.Name, doneCutOp.State, err)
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

	finalPrimEnv, _ := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, primEnv.EnvID, org.OrgID)
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", primEnv.EnvID, "deploy.cross_host_shadow_cutover", "allow",
		fmt.Sprintf("promoted cross-host shadow cutover %s -> %s (mirrored=%d, parity=%.1f%%, rel=%s)",
			srcSrv.ServerID, dstSrv.ServerID, deltaMirrored, parityPct, finalPrimEnv.ActiveReleaseID))

	return domain.CrossHostShadowCutoverReport{
		OrgID:                org.OrgID,
		PrimaryEnvID:         primEnv.EnvID,
		CandidateEnvID:       candEnv.EnvID,
		SourceServerID:       srcSrv.ServerID,
		TargetServerID:       dstSrv.ServerID,
		PreStageBackupID:     preBkp.BackupID,
		PreStageBackupSHA256: preBkp.SHA256,
		DeltaSyncBackupID:    deltaID,
		DeltaSyncBackupSHA256: deltaSHA,
		CandidateReleaseID:   refreshedCandEnv.ActiveReleaseID,
		PromotedReleaseID:    finalPrimEnv.ActiveReleaseID,
		ReissuedTLSCertSerial: reissuedSerial,
		ReplayedProbeCount:   replayed,
		MirroredTotal:        deltaMirrored,
		StatusMatchTotal:     deltaStatusMatch,
		StatusMismatchTotal:  deltaStatusMismatch,
		BodyMatchTotal:       deltaBodyMatch,
		BodyMismatchTotal:    deltaBodyMismatch,
		ShadowErrorTotal:     deltaShadowErr,
		ParityPct:            parityPct,
		StatefulItemsMatched: itemsMatched,
		StatefulItemsCount:   itemsCnt,
		RecentDivergences:    recentDivs,
		CutoverAborted:       false,
		Verdict:              "PROMOTED_ZERO_DROP_CUTOVER",
		CompletedAt:          time.Now().UTC(),
	}, nil
}

// ============================================================================
// Deliverable 3: Zero-Downtime Builder Ed25519 Attestation Signing-Key Rotation,
// Multi-Key HostAgent Trust-Root Overlap & Retroactive Tamper Rejection
// ============================================================================

func loadPersistedOverlapBuilderPubs(dataDir string, appSecret []byte) []ed25519.PublicKey {
	kek, err := security.DeriveKey(appSecret, "rawxforge-builder-ed25519-aes256", 32)
	if err != nil {
		return nil
	}
	overlapPath := filepath.Join(dataDir, "builder_ed25519_overlap.enc")
	sealed, err := os.ReadFile(overlapPath)
	if err != nil {
		return nil
	}
	rawJSON, err := decryptLocalBlob(kek, sealed)
	if err != nil {
		return nil
	}
	var hexes []string
	if err := json.Unmarshal(rawJSON, &hexes); err != nil {
		return nil
	}
	var out []ed25519.PublicKey
	for _, hx := range hexes {
		b, dErr := hex.DecodeString(strings.ToLower(strings.TrimSpace(hx)))
		if dErr == nil && len(b) == ed25519.PublicKeySize {
			out = append(out, ed25519.PublicKey(b))
		}
	}
	return out
}

func persistOverlapBuilderPubs(dataDir string, appSecret []byte, pubs []ed25519.PublicKey) error {
	kek, err := security.DeriveKey(appSecret, "rawxforge-builder-ed25519-aes256", 32)
	if err != nil {
		return err
	}
	hexes := make([]string, 0, len(pubs))
	for _, pk := range pubs {
		if len(pk) == ed25519.PublicKeySize {
			hexes = append(hexes, hex.EncodeToString(pk))
		}
	}
	rawJSON, _ := json.Marshal(hexes)
	sealed, err := encryptLocalBlob(kek, rawJSON)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dataDir, "builder_ed25519_overlap.enc"), sealed, 0o600)
}

func (s *Service) syncBuilderTrustRootsToOrgHosts(ctx context.Context, orgID string, pubHexes []string) []string {
	var synced []string
	for _, srv := range queryByOrg[domain.Server](ctx, s.Core.DB, domain.TableServers, orgID) {
		if srv.State != domain.ServerOnline {
			continue
		}
		cli, err := s.dialServerAgent(ctx, orgID, srv)
		if err != nil {
			continue
		}
		var resp agent.UpdateTrustedBuilderKeysResp
		if invokeAgentRPC(ctx, cli, agent.AgentServiceName, "UpdateTrustedBuilderKeys", agent.UpdateTrustedBuilderKeysReq{
			TrustedBuilderPubHexes: pubHexes,
		}, &resp, rpc.CallOptions{
			Version:        agent.AgentContractV2,
			Idempotent:     true,
			IdempotencyKey: fmt.Sprintf("builder-keys:%s:%s", srv.ServerID, strings.Join(pubHexes, ",")),
		}) == nil {
			synced = append(synced, srv.ServerID)
		}
		_ = cli.Close()
	}
	sort.Strings(synced)
	return synced
}

// RotateBuilderSigningKeyInput configures a zero-downtime Builder Ed25519 signing-key rotation.
type RotateBuilderSigningKeyInput struct {
	OrgID        string `json:"org_id"`
	OverlapGrace bool   `json:"overlap_grace"`
}

// RotateBuilderAttestationSigningKey mints a fresh Ed25519 artifact & SLSA v1.0 DSSE signing keypair,
// seals it into builder_ed25519.enc, optionally retains the superseded public key in builder_ed25519_overlap.enc
// during the trust-root overlap grace window, and pushes the updated trust bundle to all online org HostAgents.
func (s *Service) RotateBuilderAttestationSigningKey(
	ctx context.Context,
	actor *domain.User,
	in RotateBuilderSigningKeyInput,
) (domain.BuilderSigningKeyRotationReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleAdmin, "security.rotate_builder_signing_key")
	if err != nil {
		return domain.BuilderSigningKeyRotationReport{}, err
	}

	newPub, newPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return domain.BuilderSigningKeyRotationReport{}, err
	}
	kek, err := security.DeriveKey(s.appSecretBytes, "rawxforge-builder-ed25519-aes256", 32)
	if err != nil {
		return domain.BuilderSigningKeyRotationReport{}, err
	}
	sealedPriv, err := encryptLocalBlob(kek, newPriv)
	if err != nil {
		return domain.BuilderSigningKeyRotationReport{}, err
	}
	if err := os.WriteFile(filepath.Join(s.DataDir, "builder_ed25519.enc"), sealedPriv, 0o600); err != nil {
		return domain.BuilderSigningKeyRotationReport{}, err
	}

	s.builderKeyMu.Lock()
	prevPub := append(ed25519.PublicKey(nil), s.builderPub...)
	var nextOverlap []ed25519.PublicKey
	if in.OverlapGrace {
		if len(prevPub) == ed25519.PublicKeySize {
			nextOverlap = append(nextOverlap, prevPub)
		}
		for _, opk := range s.overlapBuilderPubs {
			if len(opk) == ed25519.PublicKeySize && !bytes.Equal(opk, prevPub) && !bytes.Equal(opk, newPub) {
				nextOverlap = append(nextOverlap, append(ed25519.PublicKey(nil), opk...))
			}
		}
	}
	s.builderPub = newPub
	s.builderPriv = newPriv
	s.overlapBuilderPubs = nextOverlap
	s.ReproVerifier, _ = sbom.NewReproducibleArtifactVerifier(newPriv)
	s.builderKeyMu.Unlock()

	if err := persistOverlapBuilderPubs(s.DataDir, s.appSecretBytes, nextOverlap); err != nil {
		return domain.BuilderSigningKeyRotationReport{}, err
	}

	trusted := s.TrustedBuilderPublicKeys()
	pubHexes := make([]string, 0, len(trusted))
	for _, pk := range trusted {
		pubHexes = append(pubHexes, hex.EncodeToString(pk))
	}
	syncedIDs := s.syncBuilderTrustRootsToOrgHosts(ctx, org.OrgID, pubHexes)

	prevHex := hex.EncodeToString(prevPub)
	activeHex := hex.EncodeToString(newPub)
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "organization", org.OrgID, "security.rotate_builder_signing_key", "allow",
		fmt.Sprintf("rotated Builder Ed25519 signing key %s -> %s (overlap=%v, syncedHosts=%d)",
			shortSHA(prevHex), shortSHA(activeHex), in.OverlapGrace, len(syncedIDs)))

	return domain.BuilderSigningKeyRotationReport{
		OrgID:                    org.OrgID,
		PreviousPublicKeyHex:     prevHex,
		ActivePublicKeyHex:       activeHex,
		TrustedOverlapPubKeysHex: pubHexes,
		OverlapGraceActive:       len(nextOverlap) > 0,
		PreviousKeysRetired:      !in.OverlapGrace,
		SyncedOnlineHostAgents:   len(syncedIDs),
		SyncedServerIDs:          syncedIDs,
		CompletedAt:              time.Now().UTC(),
	}, nil
}

// RetirePreviousBuilderPublicKeys ends the Builder Ed25519 overlap grace window, purging superseded
// public keys from builder_ed25519_overlap.enc and pushing the single-root [ActiveBuilderPub] bundle
// to all online Customer-Host Agents in orgID so retired-key and tampered envelopes fail closed.
func (s *Service) RetirePreviousBuilderPublicKeys(
	ctx context.Context,
	actor *domain.User,
	orgID string,
) (domain.BuilderSigningKeyRotationReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleAdmin, "security.retire_builder_signing_keys")
	if err != nil {
		return domain.BuilderSigningKeyRotationReport{}, err
	}

	s.builderKeyMu.Lock()
	var prevHex string
	if len(s.overlapBuilderPubs) > 0 {
		prevHex = hex.EncodeToString(s.overlapBuilderPubs[0])
	}
	activeHex := hex.EncodeToString(s.builderPub)
	s.overlapBuilderPubs = nil
	s.builderKeyMu.Unlock()

	if err := persistOverlapBuilderPubs(s.DataDir, s.appSecretBytes, nil); err != nil {
		return domain.BuilderSigningKeyRotationReport{}, err
	}

	pubHexes := []string{activeHex}
	syncedIDs := s.syncBuilderTrustRootsToOrgHosts(ctx, org.OrgID, pubHexes)

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "organization", org.OrgID, "security.retire_builder_signing_keys", "allow",
		fmt.Sprintf("retired overlap Builder Ed25519 public keys; active=%s syncedHosts=%d", shortSHA(activeHex), len(syncedIDs)))

	return domain.BuilderSigningKeyRotationReport{
		OrgID:                    org.OrgID,
		PreviousPublicKeyHex:     prevHex,
		ActivePublicKeyHex:       activeHex,
		TrustedOverlapPubKeysHex: pubHexes,
		OverlapGraceActive:       false,
		PreviousKeysRetired:      true,
		SyncedOnlineHostAgents:   len(syncedIDs),
		SyncedServerIDs:          syncedIDs,
		CompletedAt:              time.Now().UTC(),
	}, nil
}

// AdmitSignedReleaseBundleInput configures a direct HostAgent StageAndVerify admission check
// for an immutable persisted Release + Artifact + SLSA v1.0 DSSE bundle (with optional tamper simulation).
type AdmitSignedReleaseBundleInput struct {
	OrgID                      string `json:"org_id"`
	EnvID                      string `json:"env_id"`
	ReleaseID                  string `json:"release_id"`
	CandidateStageID           string `json:"candidate_stage_id,omitempty"`
	TamperAttestationSignature bool   `json:"tamper_attestation_signature,omitempty"`
	TamperDSSEPayload          bool   `json:"tamper_dsse_payload,omitempty"`
}

func readTarGzFilesMap(archivePath string) (map[string][]byte, error) {
	raw, err := os.ReadFile(archivePath)
	if err != nil {
		return nil, err
	}
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)
	files := make(map[string][]byte)
	for {
		hdr, hErr := tr.Next()
		if errors.Is(hErr, io.EOF) {
			break
		}
		if hErr != nil {
			return nil, hErr
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		cleanName := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(hdr.Name)), "./")
		if cleanName == "" || cleanName == "." {
			continue
		}
		b, rErr := io.ReadAll(io.LimitReader(tr, 64<<20))
		if rErr != nil {
			return nil, rErr
		}
		files[cleanName] = b
	}
	return files, nil
}

// AdmitSignedReleaseBundleOnHost submits an existing persisted Release's OCI Artifact + Ed25519
// Attestation + SLSA v1.0 DSSE Envelope directly to the environment's online Customer-Host Agent
// via StageAndVerify RPC (without promoting cutover), proving multi-key overlap acceptance and
// retired-key / tampered-signature fail-closed rejection on the real target host.
func (s *Service) AdmitSignedReleaseBundleOnHost(
	ctx context.Context,
	actor *domain.User,
	in AdmitSignedReleaseBundleInput,
) (agent.StageAndVerifyResp, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "release.verify_host_admission")
	if err != nil {
		return agent.StageAndVerifyResp{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.EnvID), org.OrgID)
	if err != nil {
		return agent.StageAndVerifyResp{}, ErrNotFound
	}
	rel, err := getScopedByID[domain.Release](ctx, s.Core.DB, domain.TableReleases, strings.TrimSpace(in.ReleaseID), org.OrgID)
	if err != nil {
		return agent.StageAndVerifyResp{}, ErrNotFound
	}
	art, err := getScopedByID[domain.Artifact](ctx, s.Core.DB, domain.TableArtifacts, rel.ArtifactID, org.OrgID)
	if err != nil {
		return agent.StageAndVerifyResp{}, ErrNotFound
	}
	attRec, err := getScopedByID[domain.ReleaseAttestationRecord](ctx, s.Core.DB, domain.TableReleaseAttestations, rel.ReleaseID, org.OrgID)
	if err != nil {
		return agent.StageAndVerifyResp{}, ErrNotFound
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, env.ServerID, org.OrgID)
	if err != nil {
		return agent.StageAndVerifyResp{}, ErrNotFound
	}

	files, err := readTarGzFilesMap(art.ArchivePath)
	if err != nil {
		return agent.StageAndVerifyResp{}, fmt.Errorf("read artifact archive %s: %w", art.ArtifactID, err)
	}

	var dsseEnv sbom.DSSEEnvelope
	var sbomInv sbom.Inventory
	_ = json.Unmarshal([]byte(attRec.DSSEEnvelopeJSON), &dsseEnv)
	_ = json.Unmarshal([]byte(attRec.InventoryJSON), &sbomInv)

	att := art.Attestation
	if in.TamperAttestationSignature && len(att.SignatureHex) >= 4 {
		flip := "00"
		if strings.HasPrefix(att.SignatureHex, "00") {
			flip = "ff"
		}
		att.SignatureHex = flip + att.SignatureHex[2:]
	}
	if in.TamperDSSEPayload && len(dsseEnv.Payload) >= 4 {
		dsseEnv.Payload = "AAAA" + dsseEnv.Payload[4:]
	}

	stageRelID := strings.TrimSpace(in.CandidateStageID)
	if stageRelID == "" {
		stageRelID = fmt.Sprintf("%s-adm-%d", rel.ReleaseID, time.Now().UnixNano()%100000)
	}
	mergedEnv, activeSecretKeys := s.assembleRuntimeEnvAndSecrets(ctx, org.OrgID, env)
	mergedEnv["RELEASE_VERSION"] = fmt.Sprintf("v%d.0.0", rel.VersionNumber)

	cli, err := s.dialServerAgent(ctx, org.OrgID, srv)
	if err != nil {
		return agent.StageAndVerifyResp{}, err
	}
	defer func() { _ = cli.Close() }()

	var stageResp agent.StageAndVerifyResp
	callErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "StageAndVerify", agent.StageAndVerifyReq{
		EnvID:                     env.EnvID,
		Domain:                    env.Domain,
		ReleaseID:                 stageRelID,
		Epoch:                     s.nextEpoch(),
		ManifestDigest:            art.ManifestDigest,
		Files:                     files,
		ImageConfig:               art.ImageConfig,
		Annotations:               art.Annotations,
		Profile:                   art.ProfileSnapshot,
		Attestation:               att,
		SLSAEnvelope:              &dsseEnv,
		SBOMInventory:             &sbomInv,
		RequireSignedSBOM:         true,
		RequireZeroThirdPartySBOM: env.RequireZeroThirdPartySBOM,
		EnvVars:                   mergedEnv,
		SecretKeys:                activeSecretKeys,
		ResourceBounds:            env.ResourceBounds,
		AllowRoot:                 env.AllowRootFixture,
		RuntimeUser:               strings.TrimSpace(env.RuntimeUser),
	}, &stageResp, rpc.CallOptions{
		Version:        agent.AgentContractV2,
		Idempotent:     true,
		IdempotencyKey: "admit-check:" + stageRelID,
	})
	return stageResp, callErr
}
