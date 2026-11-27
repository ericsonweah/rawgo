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
	"github.com/ericsonweah/rawgo/primitives/allauzenraffinot"
	"github.com/ericsonweah/rawgo/primitives/brezinskitheta"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/stoyegusfield"
	"github.com/ericsonweah/rawgo/primitives/tardosmincost"
)

func assuranceRingPctFromGate(safe bool, warn bool) int {
	if safe {
		return 100
	}
	if warn {
		return 64
	}
	return 28
}

// ============================================================================
// Pillar 1 (597th): Allauzen, Crochemore & Raffinot (1999/2001) BOM (/servers)
// ============================================================================

// RunAllauzenRaffinotInput configures a Wave 94 AllauzenRaffinot (597th) BOM run.
type RunAllauzenRaffinotInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgAllauzenRaffinotCertify certifies a host stream via Backward Oracle Matching (597th)
// and dispatches CertifyHostAllauzenRaffinot to an online enrolled HostAgent when available.
func (s *Service) RunOrgAllauzenRaffinotCertify(
	ctx context.Context,
	actor *domain.User,
	in RunAllauzenRaffinotInput,
) (domain.AllauzenRaffinotProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "allauzenraffinot.certify")
	if err != nil {
		return domain.AllauzenRaffinotProofRecord{}, err
	}

	spec := allauzenraffinot.PresetAllauzenRaffinotSpec(in.Preset, in.ScannerName)
	rep, err := allauzenraffinot.CertifyAllauzenRaffinot(spec)
	if err != nil {
		return domain.AllauzenRaffinotProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	srv, hasSrv := s.pickOnlineTargetServer(ctx, org.OrgID, in.ServerID)
	hostVerified := false
	hostID := ""
	receiptPath := ""
	srvID := ""
	srvName := ""
	if hasSrv {
		srvID = srv.ServerID
		srvName = srv.Name
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, srv); dErr == nil {
			defer func() { _ = cli.Close() }()
			var rpcResp agent.CertifyHostAllauzenRaffinotResp
			if rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostAllauzenRaffinot",
				agent.CertifyHostAllauzenRaffinotReq{Spec: spec}, &rpcResp,
				rpc.CallOptions{Version: agent.AgentContractV2}); rErr == nil && rpcResp.Report.ProofDigestSHA256 == rep.ProofDigestSHA256 {
				hostVerified = true
				hostID = rpcResp.HostID
				receiptPath = rpcResp.ReceiptPath
			}
		}
	}

	items := make([]domain.AllauzenRaffinotRuleRecordItem, len(rep.RuleAudits))
	for i, a := range rep.RuleAudits {
		items[i] = domain.AllauzenRaffinotRuleRecordItem{
			RuleID:             a.RuleID,
			Severity:           a.Severity,
			PatternLen:         a.PatternLen,
			StreamLen:          a.StreamLen,
			OracleStates:       a.OracleStates,
			OracleTransitions:  a.OracleTransitions,
			ExternalShortcuts:  a.ExternalShortcuts,
			MatchesFound:       a.MatchesFound,
			ByteInspections:    a.ByteInspections,
			WindowShifts:       a.WindowShifts,
			InspectionRatio:    a.InspectionRatio,
			FactorInclusionOK:  a.FactorInclusionOK,
			NaiveOracleMatched: a.NaiveOracleMatched,
		}
	}

	ringPct := assuranceRingPctFromGate(rep.GateAllauzenRaffinotSafe, strings.Contains(rep.Verdict, "WARN"))
	now := time.Now().UTC()
	rec := domain.AllauzenRaffinotProofRecord{
		ProofID:                     genID("arp"),
		OrgID:                       org.OrgID,
		ServerID:                    srvID,
		ServerName:                  srvName,
		PrimitiveOrdinal:            allauzenraffinot.PrimitiveOrdinal,
		ScannerName:                 rep.ScannerName,
		Preset:                      rep.Preset,
		RuleCount:                   rep.RuleCount,
		TotalOracleStates:           rep.TotalOracleStates,
		TotalOracleTransitions:      rep.TotalOracleTransitions,
		TotalTransitionLinearCap:    rep.TotalTransitionLinearCap,
		TotalStreamBytes:            rep.TotalStreamBytes,
		TotalByteInspections:        rep.TotalByteInspections,
		AverageInspectionRatio:      rep.AverageInspectionRatio,
		AdvisoryHits:                rep.AdvisoryHits,
		CriticalHits:                rep.CriticalHits,
		ExactStateLinearityVerified: rep.ExactStateLinearityVerified,
		TransitionCap2MMinus1OK:     rep.TransitionCap2MMinus1OK,
		FactorInclusionVerified:     rep.FactorInclusionVerified,
		NaiveOracleMatched:          rep.NaiveOracleMatched,
		ClampedAssuranceRingPct:     ringPct,
		HostAgentVerified:           hostVerified,
		HostID:                      hostID,
		ReceiptPath:                 receiptPath,
		RuleAudits:                  items,
		Verdict:                     rep.Verdict,
		GateAllauzenRaffinotSafe:    rep.GateAllauzenRaffinotSafe,
		Diagnostic:                  rep.Diagnostic,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		CertifiedBy:                 actor.Email,
		CertifiedAt:                 now,
	}

	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableAllauzenRaffinotProofs, rec.ProofID, map[string]string{
		"org_id":      org.OrgID,
		"server_id":   srvID,
		"record_json": string(raw),
	}); err != nil {
		return domain.AllauzenRaffinotProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "server_security", rec.ProofID, "allauzenraffinot.certify", "allow",
		fmt.Sprintf("certified Allauzen-Crochemore-Raffinot BOM (597th) %s: %s (host_agent=%v)", rec.ScannerName, rec.Verdict, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgAllauzenRaffinotProofs lists Wave 94 AllauzenRaffinot (597th) proofs newest-first.
func (s *Service) ListOrgAllauzenRaffinotProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.AllauzenRaffinotProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "allauzenraffinot.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.AllauzenRaffinotProofRecord](ctx, s.Core.DB, domain.TableAllauzenRaffinotProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (598th): Tardos (1985) Strongly Polynomial Circulation (/networking)
// ============================================================================

// RunTardosMinCostInput configures a Wave 94 TardosMinCost (598th) run.
type RunTardosMinCostInput struct {
	OrgID        string `json:"org_id"`
	ServerID     string `json:"server_id"`
	TopologyName string `json:"topology_name"`
	Preset       string `json:"preset"`
}

// RunOrgTardosMinCostCertify certifies multi-region backbone transit via Tardos's (1985)
// strongly polynomial minimum-cost circulation & fixed-sign arc certifier (598th).
func (s *Service) RunOrgTardosMinCostCertify(
	ctx context.Context,
	actor *domain.User,
	in RunTardosMinCostInput,
) (domain.TardosMinCostProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "tardosmincost.certify")
	if err != nil {
		return domain.TardosMinCostProofRecord{}, err
	}

	spec := tardosmincost.PresetTardosMinCostSpec(in.Preset, in.TopologyName)
	rep, err := tardosmincost.CertifyTardosMinCost(spec)
	if err != nil {
		return domain.TardosMinCostProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	srv, hasSrv := s.pickOnlineTargetServer(ctx, org.OrgID, in.ServerID)
	hostVerified := false
	hostID := ""
	receiptPath := ""
	srvID := ""
	srvName := ""
	if hasSrv {
		srvID = srv.ServerID
		srvName = srv.Name
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, srv); dErr == nil {
			defer func() { _ = cli.Close() }()
			var rpcResp agent.CertifyHostTardosMinCostResp
			if rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostTardosMinCost",
				agent.CertifyHostTardosMinCostReq{Spec: spec}, &rpcResp,
				rpc.CallOptions{Version: agent.AgentContractV2}); rErr == nil && rpcResp.Report.ProofDigestSHA256 == rep.ProofDigestSHA256 {
				hostVerified = true
				hostID = rpcResp.HostID
				receiptPath = rpcResp.ReceiptPath
			}
		}
	}

	arcs := make([]domain.TardosMinCostArcRecordItem, len(rep.ArcAudits))
	for i, a := range rep.ArcAudits {
		arcs[i] = domain.TardosMinCostArcRecordItem{
			ArcID:           a.ArcID,
			From:            a.From,
			To:              a.To,
			Flow:            a.Flow,
			Capacity:        a.Capacity,
			UnitCost:        a.UnitCost,
			ReducedCost:     a.ReducedCost,
			TardosFixedSign: a.TardosFixedSign,
		}
	}

	ringPct := assuranceRingPctFromGate(rep.GateTardosMinCostSafe, strings.Contains(rep.Verdict, "WARN"))
	now := time.Now().UTC()
	rec := domain.TardosMinCostProofRecord{
		ProofID:                        genID("tmp"),
		OrgID:                          org.OrgID,
		ServerID:                       srvID,
		ServerName:                     srvName,
		PrimitiveOrdinal:               tardosmincost.PrimitiveOrdinal,
		TopologyName:                   rep.TopologyName,
		Preset:                         rep.Preset,
		NodeCount:                      rep.NodeCount,
		ArcCount:                       rep.ArcCount,
		TotalSupplyGbps:                rep.TotalSupplyGbps,
		RoutedSupplyGbps:               rep.RoutedSupplyGbps,
		MinimumTotalCostUSD:            rep.MinimumTotalCostUSD,
		OracleTotalCostUSD:             rep.OracleTotalCostUSD,
		BudgetCapUSD:                   rep.BudgetCapUSD,
		StronglyPolyPhases:             rep.StronglyPolyPhases,
		MeanCycleCancels:               rep.MeanCycleCancels,
		TardosFixedArcsCount:           rep.TardosFixedArcsCount,
		FlowConservationVerified:       rep.FlowConservationVerified,
		NonNegativeMinMeanVerified:     rep.NonNegativeMinMeanVerified,
		ComplementarySlacknessVerified: rep.ComplementarySlacknessVerified,
		SSPOracleMatched:               rep.SSPOracleMatched,
		ClampedAssuranceRingPct:        ringPct,
		HostAgentVerified:              hostVerified,
		HostID:                         hostID,
		ReceiptPath:                    receiptPath,
		ArcAudits:                      arcs,
		Verdict:                        rep.Verdict,
		GateTardosMinCostSafe:          rep.GateTardosMinCostSafe,
		Diagnostic:                     rep.Diagnostic,
		ProofDigestSHA256:              rep.ProofDigestSHA256,
		CertifiedBy:                    actor.Email,
		CertifiedAt:                    now,
	}

	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableTardosMinCostProofs, rec.ProofID, map[string]string{
		"org_id":      org.OrgID,
		"server_id":   srvID,
		"record_json": string(raw),
	}); err != nil {
		return domain.TardosMinCostProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "network_topology", rec.ProofID, "tardosmincost.certify", "allow",
		fmt.Sprintf("certified Tardos strongly polynomial circulation (598th) %s: %s (host_agent=%v)", rec.TopologyName, rec.Verdict, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgTardosMinCostProofs lists Wave 94 TardosMinCost (598th) proofs newest-first.
func (s *Service) ListOrgTardosMinCostProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.TardosMinCostProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "tardosmincost.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.TardosMinCostProofRecord](ctx, s.Core.DB, domain.TableTardosMinCostProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (599th): Stoye & Gusfield (2002) BTR + Left-Rotation (/observability)
// ============================================================================

// RunStoyeGusfieldInput configures a Wave 94 StoyeGusfield (599th) scan.
type RunStoyeGusfieldInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgStoyeGusfieldScan executes Stoye & Gusfield's (2002) suffix-tree branching-seed
// & left-rotation complete tandem-repeat scan (599th).
func (s *Service) RunOrgStoyeGusfieldScan(
	ctx context.Context,
	actor *domain.User,
	in RunStoyeGusfieldInput,
) (domain.StoyeGusfieldScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "stoyegusfield.scan")
	if err != nil {
		return domain.StoyeGusfieldScanRecord{}, err
	}

	spec := stoyegusfield.PresetStoyeGusfieldSpec(in.Preset, in.ScannerName)
	rep, err := stoyegusfield.ScanStoyeGusfield(spec)
	if err != nil {
		return domain.StoyeGusfieldScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	audits := make([]domain.StoyeGusfieldTraceRecordItem, len(rep.TraceAudits))
	for i, a := range rep.TraceAudits {
		audits[i] = domain.StoyeGusfieldTraceRecordItem{
			TraceID:               a.TraceID,
			ByteLen:               a.ByteLen,
			SmallChildInspections: a.SmallChildInspections,
			NLogNInspectionCap:    a.NLogNInspectionCap,
			BranchingSeeds:        a.BranchingSeeds,
			LeftRotatedRepeats:    a.LeftRotatedRepeats,
			TotalTandemRepeats:    a.TotalTandemRepeats,
			PrimitiveSquares:      a.PrimitiveSquares,
			SquareFree:            a.SquareFree,
			OracleMatched:         a.OracleMatched,
		}
	}

	ringPct := assuranceRingPctFromGate(rep.GateStoyeGusfieldSafe, strings.Contains(rep.Verdict, "WARN"))
	now := time.Now().UTC()
	rec := domain.StoyeGusfieldScanRecord{
		ScanID:                       genID("sgs"),
		OrgID:                        org.OrgID,
		PrimitiveOrdinal:             stoyegusfield.PrimitiveOrdinal,
		ScannerName:                  rep.ScannerName,
		Preset:                       rep.Preset,
		TraceCount:                   rep.TraceCount,
		SquareFreeTraces:             rep.SquareFreeTraces,
		TotalSmallChildInspections:   rep.TotalSmallChildInspections,
		TotalNLogNInspectionCap:      rep.TotalNLogNInspectionCap,
		TotalBranchingSeeds:          rep.TotalBranchingSeeds,
		TotalLeftRotatedRepeats:      rep.TotalLeftRotatedRepeats,
		TotalTandemRepeats:           rep.TotalTandemRepeats,
		TotalPrimitiveSquares:        rep.TotalPrimitiveSquares,
		NLogNSeedBoundVerified:       rep.NLogNSeedBoundVerified,
		ZeroDuplicateRepeatsVerified: rep.ZeroDuplicateRepeatsVerified,
		BruteForceOracleMatched:      rep.BruteForceOracleMatched,
		ClampedAssuranceRingPct:      ringPct,
		TraceAudits:                  audits,
		Verdict:                      rep.Verdict,
		GateStoyeGusfieldSafe:        rep.GateStoyeGusfieldSafe,
		Diagnostic:                   rep.Diagnostic,
		ProofDigestSHA256:            rep.ProofDigestSHA256,
		ScannedBy:                    actor.Email,
		ScannedAt:                    now,
	}

	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableStoyeGusfieldScans, rec.ScanID, map[string]string{
		"org_id":      org.OrgID,
		"verdict":     rec.Verdict,
		"record_json": string(raw),
	}); err != nil {
		return domain.StoyeGusfieldScanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "observability_scan", rec.ScanID, "stoyegusfield.scan", "allow",
		fmt.Sprintf("scanned Stoye-Gusfield BTR + left-rotation (599th) %s: %s", rec.ScannerName, rec.Verdict))
	return rec, nil
}

// ListOrgStoyeGusfieldScans lists Wave 94 StoyeGusfield (599th) scans newest-first.
func (s *Service) ListOrgStoyeGusfieldScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.StoyeGusfieldScanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "stoyegusfield.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.StoyeGusfieldScanRecord](ctx, s.Core.DB, domain.TableStoyeGusfieldScans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (600th — HISTORIC 600-PRIMITIVE MILESTONE!!): Brezinski (1971) Theta (/billing)
// ============================================================================

// RunBrezinskiThetaInput configures a Wave 94 BrezinskiTheta (600th Milestone!) FinOps run.
type RunBrezinskiThetaInput struct {
	OrgID       string `json:"org_id"`
	PlannerName string `json:"planner_name"`
	Preset      string `json:"preset"`
}

// RunOrgBrezinskiThetaSolve executes Brezinski's (1971) nonlinear theta-algorithm (600th Milestone!).
func (s *Service) RunOrgBrezinskiThetaSolve(
	ctx context.Context,
	actor *domain.User,
	in RunBrezinskiThetaInput,
) (domain.BrezinskiThetaPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "brezinskitheta.solve")
	if err != nil {
		return domain.BrezinskiThetaPlanRecord{}, err
	}

	spec := brezinskitheta.PresetBrezinskiThetaSpec(in.Preset, in.PlannerName)
	rep, err := brezinskitheta.SolveBrezinskiTheta(spec)
	if err != nil {
		return domain.BrezinskiThetaPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	audits := make([]domain.BrezinskiThetaChannelRecordItem, len(rep.ChannelAudits))
	for i, a := range rep.ChannelAudits {
		audits[i] = domain.BrezinskiThetaChannelRecordItem{
			ChannelID:            a.ChannelID,
			Regime:               a.Regime,
			TermsUsed:            a.TermsUsed,
			HighestEvenOrder:     a.HighestEvenOrder,
			RawPartialSumUSD:     a.RawPartialSumUSD,
			WynnEpsilonUSD:       a.WynnEpsilonUSD,
			ThetaExtrapolatedUSD: a.ThetaExtrapolatedUSD,
			TwoDimOracleUSD:      a.TwoDimOracleUSD,
			AnalyticExactUSD:     a.AnalyticExactUSD,
			RawErrorUSD:          a.RawErrorUSD,
			WynnErrorUSD:         a.WynnErrorUSD,
			ThetaErrorUSD:        a.ThetaErrorUSD,
			AccelerationGain:     a.AccelerationGain,
			OracleMatched:        a.OracleMatched,
		}
	}

	ringPct := assuranceRingPctFromGate(rep.GateBrezinskiThetaSafe, strings.Contains(rep.Verdict, "WARN"))
	now := time.Now().UTC()
	rec := domain.BrezinskiThetaPlanRecord{
		PlanID:                    genID("btp"),
		OrgID:                     org.OrgID,
		PrimitiveOrdinal:          brezinskitheta.PrimitiveOrdinal,
		Milestone600Reached:       rep.Milestone600Reached,
		MilestoneBanner:           rep.MilestoneBanner,
		PlannerName:               rep.PlannerName,
		Preset:                    rep.Preset,
		ChannelCount:              rep.ChannelCount,
		ProjectedRawPartialUSD:    rep.ProjectedRawPartialUSD,
		ProjectedThetaLimitUSD:    rep.ProjectedThetaLimitUSD,
		WindowBudgetCapUSD:        rep.WindowBudgetCapUSD,
		MaxThetaErrorUSD:          rep.MaxThetaErrorUSD,
		MinAccelerationGain:       rep.MinAccelerationGain,
		LogarithmicBeatsWynnRatio: rep.LogarithmicBeatsWynnRatio,
		ExactDualKernelVerified:   rep.ExactDualKernelVerified,
		TwoDimLozengeOracleOK:     rep.TwoDimLozengeOracleOK,
		SubMicrodollarPrecisionOK: rep.SubMicrodollarPrecisionOK,
		ClampedAssuranceRingPct:   ringPct,
		ChannelAudits:             audits,
		Verdict:                   rep.Verdict,
		GateBrezinskiThetaSafe:    rep.GateBrezinskiThetaSafe,
		Diagnostic:                rep.Diagnostic,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		SolvedBy:                  actor.Email,
		SolvedAt:                  now,
	}

	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableBrezinskiThetaPlans, rec.PlanID, map[string]string{
		"org_id":      org.OrgID,
		"verdict":     rec.Verdict,
		"record_json": string(raw),
	}); err != nil {
		return domain.BrezinskiThetaPlanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "billing_finops", rec.PlanID, "brezinskitheta.solve", "allow",
		fmt.Sprintf("solved Brezinski theta-algorithm (600th Milestone!) %s: %s", rec.PlannerName, rec.Verdict))
	return rec, nil
}

// ListOrgBrezinskiThetaPlans lists Wave 94 BrezinskiTheta (600th Milestone!) plans newest-first.
func (s *Service) ListOrgBrezinskiThetaPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.BrezinskiThetaPlanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "brezinskitheta.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BrezinskiThetaPlanRecord](ctx, s.Core.DB, domain.TableBrezinskiThetaPlans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}

// ============================================================================
// Deliverable 2: Multi-Host BalancerLeastInFlight Slow-Backend Latency Absorption
// & MaxInFlight Overload Spillover Orchestration
// ============================================================================

// ConfigureMultiHostLeastInFlightInput configures a multi-host BalancerLeastInFlight pool.
type ConfigureMultiHostLeastInFlightInput struct {
	OrgID              string `json:"org_id"`
	PrimaryEnvID       string `json:"primary_env_id"`
	PrimaryMaxInFlight int    `json:"primary_max_in_flight"`
	PeerEnabled        bool   `json:"peer_enabled"`
	PeerTargetURL      string `json:"peer_target_url"`
	PeerHostHeader     string `json:"peer_host_header"`
	PeerMaxInFlight    int    `json:"peer_max_in_flight"`
}

// ConfigureMultiHostLeastInFlightPool configures BalancerLeastInFlight + MaxInFlight on PrimaryEnvID's HostAgent.
func (s *Service) ConfigureMultiHostLeastInFlightPool(
	ctx context.Context,
	actor *domain.User,
	in ConfigureMultiHostLeastInFlightInput,
) (agent.ConfigureLeastInFlightPoolResp, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "proxy.least_in_flight.configure")
	if err != nil {
		return agent.ConfigureLeastInFlightPoolResp{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.PrimaryEnvID), org.OrgID)
	if err != nil {
		return agent.ConfigureLeastInFlightPoolResp{}, err
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, env.ServerID, org.OrgID)
	if err != nil {
		return agent.ConfigureLeastInFlightPoolResp{}, err
	}
	cli, err := s.dialServerAgent(ctx, org.OrgID, srv)
	if err != nil {
		return agent.ConfigureLeastInFlightPoolResp{}, err
	}
	defer func() { _ = cli.Close() }()

	var resp agent.ConfigureLeastInFlightPoolResp
	if err := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "ConfigureLeastInFlightPool", agent.ConfigureLeastInFlightPoolReq{
		EnvID:              env.EnvID,
		Domain:             env.Domain,
		PrimaryMaxInFlight: in.PrimaryMaxInFlight,
		PeerEnabled:        in.PeerEnabled,
		PeerTargetURL:      in.PeerTargetURL,
		PeerHostHeader:     in.PeerHostHeader,
		PeerMaxInFlight:    in.PeerMaxInFlight,
	}, &resp, rpc.CallOptions{
		Version:        agent.AgentContractV2,
		IdempotencyKey: fmt.Sprintf("lif-%s-%d", env.EnvID, time.Now().UnixNano()),
	}); err != nil {
		return agent.ConfigureLeastInFlightPoolResp{}, err
	}
	return resp, nil
}

// InspectMultiHostLeastInFlightPool fetches live per-backend InFlight / MaxInFlight / RequestsTotal counters.
func (s *Service) InspectMultiHostLeastInFlightPool(
	ctx context.Context,
	actor *domain.User,
	orgID, primaryEnvID string,
) (agent.GetLeastInFlightPoolSnapshotResp, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "proxy.least_in_flight.inspect")
	if err != nil {
		return agent.GetLeastInFlightPoolSnapshotResp{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(primaryEnvID), org.OrgID)
	if err != nil {
		return agent.GetLeastInFlightPoolSnapshotResp{}, err
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, env.ServerID, org.OrgID)
	if err != nil {
		return agent.GetLeastInFlightPoolSnapshotResp{}, err
	}
	cli, err := s.dialServerAgent(ctx, org.OrgID, srv)
	if err != nil {
		return agent.GetLeastInFlightPoolSnapshotResp{}, err
	}
	defer func() { _ = cli.Close() }()

	var resp agent.GetLeastInFlightPoolSnapshotResp
	if err := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "GetLeastInFlightPoolSnapshot", agent.GetLeastInFlightPoolSnapshotReq{
		EnvID: env.EnvID,
	}, &resp, rpc.CallOptions{Version: agent.AgentContractV2}); err != nil {
		return agent.GetLeastInFlightPoolSnapshotResp{}, err
	}
	return resp, nil
}
