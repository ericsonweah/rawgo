package control

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/vcs"
	"github.com/ericsonweah/rawgo/primitives/apostolicopreparata"
	"github.com/ericsonweah/rawgo/primitives/fordsidi"
	"github.com/ericsonweah/rawgo/primitives/orlinlinmincost"
	"github.com/ericsonweah/rawgo/primitives/reversefactor"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ErrAPITokenCIDRDenied is returned when a scoped API token ("rft_*") is presented from an IP outside its AllowedCIDRs.
var ErrAPITokenCIDRDenied = errors.New("control: client source IP not permitted by API token CIDR binding")

// ============================================================================
// Pillar 1 (593rd): Crochemore et al. (1994) Turbo-Reverse-Factor DAWG(P^R) (/servers)
// ============================================================================

// RunReverseFactorInput configures a Wave 93 ReverseFactor (593rd) LSM certification run.
type RunReverseFactorInput struct {
	OrgID              string `json:"org_id"`
	ServerID           string `json:"server_id"`
	ScannerName        string `json:"scanner_name"`
	Preset             string `json:"preset"`
	StrictOracleSwitch bool   `json:"strict_oracle_switch"`
}

// RunOrgReverseFactorCertify certifies a host security stream via Turbo-Reverse-Factor (593rd)
// and dispatches CertifyHostReverseFactor to an online enrolled HostAgent when available.
func (s *Service) RunOrgReverseFactorCertify(
	ctx context.Context,
	actor *domain.User,
	in RunReverseFactorInput,
) (domain.ReverseFactorProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "reversefactor.certify")
	if err != nil {
		return domain.ReverseFactorProofRecord{}, err
	}

	spec := reversefactor.PresetReverseFactorSpec(in.Preset, in.ScannerName)
	rep, err := reversefactor.CertifyReverseFactor(spec)
	if err != nil {
		return domain.ReverseFactorProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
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
			var rpcResp agent.CertifyHostReverseFactorResp
			if rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostReverseFactor",
				agent.CertifyHostReverseFactorReq{Spec: spec}, &rpcResp,
				rpc.CallOptions{Version: agent.AgentContractV2}); rErr == nil && rpcResp.Report.CertificateSHA256 == rep.CertificateSHA256 {
				hostVerified = true
				hostID = rpcResp.HostID
				receiptPath = rpcResp.ReceiptPath
			}
		}
	}

	items := make([]domain.ReverseFactorRuleRecordItem, len(rep.RuleAudits))
	for i, a := range rep.RuleAudits {
		items[i] = domain.ReverseFactorRuleRecordItem{
			RuleID:              a.RuleID,
			Pattern:             a.Pattern,
			Severity:            a.Severity,
			PatternLen:          a.PatternLen,
			AutomatonStates:     a.AutomatonStates,
			TerminalPrefixCount: a.TerminalPrefixCount,
			MatchCount:          a.MatchCount,
			FirstMatchOffset:    a.FirstMatchOffset,
			ByteInspections:     a.ByteInspections,
			LinearWorstCaseCap:  a.LinearWorstCaseCap,
			LinearBoundOK:       a.LinearBoundOK,
			OracleAgreementOK:   a.OracleAgreementOK,
		}
	}

	now := time.Now().UTC()
	rec := domain.ReverseFactorProofRecord{
		ProofID:                 genID("rfp"),
		OrgID:                   org.OrgID,
		ServerID:                srvID,
		ServerName:              srvName,
		PrimitiveOrdinal:        reversefactor.PrimitiveOrdinal,
		ScannerName:             rep.ScannerName,
		Preset:                  rep.Preset,
		StreamByteLen:           rep.StreamByteLen,
		TotalAutomatonStates:    rep.TotalAutomatonStates,
		TotalTerminalPrefixes:   rep.TotalTerminalPrefixes,
		TotalMatches:            rep.TotalMatches,
		WarnMatches:             rep.WarnMatches,
		CriticalMatches:         rep.CriticalMatches,
		TotalByteInspections:    rep.TotalByteInspections,
		TotalLinearWorstCaseCap: rep.TotalLinearWorstCaseCap,
		SublinearSkipRatio:      rep.SublinearSkipRatio,
		LinearBoundVerified:     rep.LinearBoundVerified,
		ZeroScanHeapVerified:    rep.ZeroScanHeapVerified,
		NaiveOracleAgreementOK:  rep.NaiveOracleAgreementOK,
		StrictOracleSwitch:      in.StrictOracleSwitch,
		HostAgentVerified:       hostVerified,
		HostID:                  hostID,
		ReceiptPath:             receiptPath,
		RuleAudits:              items,
		Verdict:                 rep.Verdict,
		GateReverseFactorSafe:   rep.GateReverseFactorSafe,
		Diagnostic:              rep.Summary,
		ProofDigestSHA256:       rep.CertificateSHA256,
		CertifiedBy:             actor.Email,
		CertifiedAt:             now,
	}

	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableReverseFactorProofs, rec.ProofID, map[string]string{
		"org_id":      org.OrgID,
		"server_id":   srvID,
		"record_json": string(raw),
	}); err != nil {
		return domain.ReverseFactorProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "server_security", rec.ProofID, "reversefactor.certify", "allow",
		fmt.Sprintf("certified Turbo-Reverse-Factor (593rd) %s: %s (host_agent=%v)", rec.ScannerName, rec.Verdict, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgReverseFactorProofs lists Wave 93 ReverseFactor (593rd) proofs newest-first.
func (s *Service) ListOrgReverseFactorProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.ReverseFactorProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "reversefactor.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ReverseFactorProofRecord](ctx, s.Core.DB, domain.TableReverseFactorProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (594th): Orlin (1993) Strongly Polynomial Min-Cost Flow (/networking)
// ============================================================================

// RunOrlinLinMinCostInput configures a Wave 93 OrlinLinMinCost (594th) run.
type RunOrlinLinMinCostInput struct {
	OrgID              string `json:"org_id"`
	ServerID           string `json:"server_id"`
	TopologyName       string `json:"topology_name"`
	Preset             string `json:"preset"`
	StrictOracleSwitch bool   `json:"strict_oracle_switch"`
}

// RunOrgOrlinLinMinCostCertify certifies multi-region backbone transit via Orlin's (1993)
// strongly polynomial capacity-scaling & abundant-arc min-cost flow solver (594th).
func (s *Service) RunOrgOrlinLinMinCostCertify(
	ctx context.Context,
	actor *domain.User,
	in RunOrlinLinMinCostInput,
) (domain.OrlinLinMinCostProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "orlinlinmincost.certify")
	if err != nil {
		return domain.OrlinLinMinCostProofRecord{}, err
	}

	spec := orlinlinmincost.PresetOrlinLinMinCostSpec(in.Preset, in.TopologyName)
	rep, err := orlinlinmincost.CertifyOrlinLinMinCost(spec)
	if err != nil {
		return domain.OrlinLinMinCostProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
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
			var rpcResp agent.CertifyHostOrlinLinMinCostResp
			if rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostOrlinLinMinCost",
				agent.CertifyHostOrlinLinMinCostReq{Spec: spec}, &rpcResp,
				rpc.CallOptions{Version: agent.AgentContractV2}); rErr == nil && rpcResp.Report.CertificateSHA256 == rep.CertificateSHA256 {
				hostVerified = true
				hostID = rpcResp.HostID
				receiptPath = rpcResp.ReceiptPath
			}
		}
	}

	arcs := make([]domain.OrlinLinMinCostArcRecordItem, len(rep.ArcAudits))
	for i, a := range rep.ArcAudits {
		arcs[i] = domain.OrlinLinMinCostArcRecordItem{
			ArcID:          a.ArcID,
			From:           a.From,
			To:             a.To,
			Capacity:       a.Capacity,
			UnitCost:       a.UnitCost,
			Flow:           a.Flow,
			ReducedCost:    a.ReducedCost,
			AbundantArc:    a.AbundantArc,
			SlacknessValid: a.SlacknessValid,
		}
	}

	now := time.Now().UTC()
	rec := domain.OrlinLinMinCostProofRecord{
		ProofID:                        genID("olp"),
		OrgID:                          org.OrgID,
		ServerID:                       srvID,
		ServerName:                     srvName,
		PrimitiveOrdinal:               orlinlinmincost.PrimitiveOrdinal,
		TopologyName:                   rep.TopologyName,
		Preset:                         rep.Preset,
		NumNodes:                       rep.NumNodes,
		NumArcs:                        rep.NumArcs,
		RoutedSupplyGbps:               rep.RoutedSupplyGbps,
		MinimumTotalCostUSD:            rep.MinimumTotalCostUSD,
		OracleTotalCostUSD:             rep.OracleTotalCostUSD,
		BudgetCapUSD:                   rep.BudgetCapUSD,
		ScalingPhases:                  rep.ScalingPhases,
		DijkstraAugmentations:          rep.DijkstraAugmentations,
		AbundantArcsDetected:           rep.AbundantArcsDetected,
		ContractedSupernodes:           rep.ContractedSupernodes,
		FlowConservationVerified:       rep.FlowConservationVerified,
		ComplementarySlacknessVerified: rep.ComplementarySlacknessVerified,
		BellmanFordOracleMatched:       rep.BellmanFordOracleMatched,
		StrictOracleSwitch:             in.StrictOracleSwitch,
		HostAgentVerified:              hostVerified,
		HostID:                         hostID,
		ReceiptPath:                    receiptPath,
		ArcAudits:                      arcs,
		Verdict:                        rep.Verdict,
		GateOrlinLinMinCostSafe:        rep.GateOrlinLinMinCostSafe,
		Diagnostic:                     rep.Summary,
		ProofDigestSHA256:              rep.CertificateSHA256,
		CertifiedBy:                    actor.Email,
		CertifiedAt:                    now,
	}

	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableOrlinLinMinCostProofs, rec.ProofID, map[string]string{
		"org_id":      org.OrgID,
		"server_id":   srvID,
		"record_json": string(raw),
	}); err != nil {
		return domain.OrlinLinMinCostProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "network_topology", rec.ProofID, "orlinlinmincost.certify", "allow",
		fmt.Sprintf("certified Orlin strongly polynomial min-cost flow (594th) %s: %s (host_agent=%v)", rec.TopologyName, rec.Verdict, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgOrlinLinMinCostProofs lists Wave 93 OrlinLinMinCost (594th) proofs newest-first.
func (s *Service) ListOrgOrlinLinMinCostProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.OrlinLinMinCostProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "orlinlinmincost.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.OrlinLinMinCostProofRecord](ctx, s.Core.DB, domain.TableOrlinLinMinCostProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (595th): Apostolico & Preparata (1983) O(n log n) Leaf Merging (/observability)
// ============================================================================

// RunApostolicoPreparataInput configures a Wave 93 ApostolicoPreparata (595th) scan.
type RunApostolicoPreparataInput struct {
	OrgID              string `json:"org_id"`
	ScannerName        string `json:"scanner_name"`
	Preset             string `json:"preset"`
	StrictOracleSwitch bool   `json:"strict_oracle_switch"`
}

// RunOrgApostolicoPreparataScan executes Apostolico & Preparata's (1983) O(n log n)
// small-to-large suffix-tree leaf-set merging repetition scan (595th).
func (s *Service) RunOrgApostolicoPreparataScan(
	ctx context.Context,
	actor *domain.User,
	in RunApostolicoPreparataInput,
) (domain.ApostolicoPreparataScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "apostolicopreparata.scan")
	if err != nil {
		return domain.ApostolicoPreparataScanRecord{}, err
	}

	spec := apostolicopreparata.PresetApostolicoPreparataSpec(in.Preset, in.ScannerName)
	rep, err := apostolicopreparata.ScanApostolicoPreparata(spec)
	if err != nil {
		return domain.ApostolicoPreparataScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	audits := make([]domain.ApostolicoPreparataTraceRecordItem, len(rep.TraceAudits))
	for i, a := range rep.TraceAudits {
		audits[i] = domain.ApostolicoPreparataTraceRecordItem{
			TraceID:            a.TraceID,
			ByteLen:            a.ByteLen,
			InternalNodes:      a.InternalNodes,
			SmallToLargeMerges: a.SmallToLargeMerges,
			NLogNMergeCap:      a.NLogNMergeCap,
			PrimitiveSquares:   a.PrimitiveSquares,
			SquareFree:         a.SquareFree,
			OracleMatched:      a.OracleMatched,
		}
	}

	now := time.Now().UTC()
	rec := domain.ApostolicoPreparataScanRecord{
		ScanID:                       genID("aps"),
		OrgID:                        org.OrgID,
		PrimitiveOrdinal:             apostolicopreparata.PrimitiveOrdinal,
		ScannerName:                  rep.ScannerName,
		Preset:                       rep.Preset,
		TraceCount:                   rep.TraceCount,
		SquareFreeTraces:             rep.SquareFreeTraces,
		TotalInternalNodes:           rep.TotalInternalNodes,
		TotalSmallToLargeMerges:      rep.TotalSmallToLargeMerges,
		TotalNLogNMergeCap:           rep.TotalNLogNMergeCap,
		TotalPrimitiveSquares:        rep.TotalPrimitiveSquares,
		SmallToLargeBoundVerified:    rep.SmallToLargeBoundVerified,
		ZeroDuplicateSquaresVerified: rep.ZeroDuplicateSquaresVerified,
		BruteForceOracleMatched:      rep.BruteForceOracleMatched,
		StrictOracleSwitch:           in.StrictOracleSwitch,
		TraceAudits:                  audits,
		Verdict:                      rep.Verdict,
		GateApostolicoPreparataSafe:  rep.GateApostolicoPreparataSafe,
		Diagnostic:                   rep.Summary,
		ProofDigestSHA256:            rep.CertificateSHA256,
		ScannedBy:                    actor.Email,
		ScannedAt:                    now,
	}

	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableApostolicoPreparataScans, rec.ScanID, map[string]string{
		"org_id":      org.OrgID,
		"verdict":     rec.Verdict,
		"record_json": string(raw),
	}); err != nil {
		return domain.ApostolicoPreparataScanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "observability_scan", rec.ScanID, "apostolicopreparata.scan", "allow",
		fmt.Sprintf("scanned Apostolico-Preparata O(n log n) squares (595th) %s: %s", rec.ScannerName, rec.Verdict))
	return rec, nil
}

// ListOrgApostolicoPreparataScans lists Wave 93 ApostolicoPreparata (595th) scans newest-first.
func (s *Service) ListOrgApostolicoPreparataScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.ApostolicoPreparataScanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "apostolicopreparata.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ApostolicoPreparataScanRecord](ctx, s.Core.DB, domain.TableApostolicoPreparataScans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (596th): Ford & Sidi (1987) Recursive psi-Extrapolation (/billing)
// ============================================================================

// RunFordSidiInput configures a Wave 93 FordSidi (596th) FinOps extrapolation run.
type RunFordSidiInput struct {
	OrgID              string `json:"org_id"`
	PlannerName        string `json:"planner_name"`
	Preset             string `json:"preset"`
	StrictOracleSwitch bool   `json:"strict_oracle_switch"`
}

// RunOrgFordSidiSolve executes Ford & Sidi's (1987) recursive psi-operator general extrapolation (596th).
func (s *Service) RunOrgFordSidiSolve(
	ctx context.Context,
	actor *domain.User,
	in RunFordSidiInput,
) (domain.FordSidiPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleBilling, "fordsidi.solve")
	if err != nil {
		// Allow operators/admins as well via AuthorizeOrg fallback if billing role differs:
		// RoleBilling in AuthorizeOrg already grants Admin & Owner!
		return domain.FordSidiPlanRecord{}, err
	}

	spec := fordsidi.PresetFordSidiSpec(in.Preset, in.PlannerName)
	rep, err := fordsidi.SolveFordSidi(spec)
	if err != nil {
		return domain.FordSidiPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	audits := make([]domain.FordSidiChannelRecordItem, len(rep.ChannelAudits))
	for i, c := range rep.ChannelAudits {
		audits[i] = domain.FordSidiChannelRecordItem{
			ChannelID:            c.ChannelID,
			TermsUsed:            c.TermsUsed,
			BasisOrder:           c.BasisOrder,
			RawPartialSumUSD:     c.RawPartialSumUSD,
			ExtrapolatedLimitUSD: c.ExtrapolatedLimitUSD,
			AnalyticExactUSD:     c.AnalyticExactUSD,
			GaussianOracleUSD:    c.GaussianOracleUSD,
			RawErrorUSD:          c.RawErrorUSD,
			ExtrapolatedErrorUSD: c.ExtrapolatedErrorUSD,
			AccelerationGain:     c.AccelerationGain,
			OracleMatched:        c.OracleMatched,
		}
	}

	now := time.Now().UTC()
	rec := domain.FordSidiPlanRecord{
		PlanID:                    genID("fsp"),
		OrgID:                     org.OrgID,
		PrimitiveOrdinal:          fordsidi.PrimitiveOrdinal,
		PlannerName:               rep.PlannerName,
		Preset:                    rep.Preset,
		ChannelCount:              rep.ChannelCount,
		ProjectedRawPartialUSD:    rep.ProjectedRawPartialUSD,
		ProjectedExtrapolatedUSD:  rep.ProjectedExtrapolatedUSD,
		WindowBudgetCapUSD:        rep.WindowBudgetCapUSD,
		MaxExtrapolatedErrorUSD:   rep.MaxExtrapolatedErrorUSD,
		MinAccelerationGain:       rep.MinAccelerationGain,
		ExactKernelAnnihilationOK: rep.ExactKernelAnnihilationOK,
		BorderedGaussianOracleOK:  rep.BorderedGaussianOracleOK,
		SubNanodollarPrecisionOK:  rep.SubNanodollarPrecisionOK,
		StrictOracleSwitch:        in.StrictOracleSwitch,
		ChannelAudits:             audits,
		Verdict:                   rep.Verdict,
		GateFordSidiSafe:          rep.GateFordSidiSafe,
		Diagnostic:                rep.Summary,
		ProofDigestSHA256:         rep.CertificateSHA256,
		SolvedBy:                  actor.Email,
		SolvedAt:                  now,
	}

	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableFordSidiPlans, rec.PlanID, map[string]string{
		"org_id":      org.OrgID,
		"verdict":     rec.Verdict,
		"record_json": string(raw),
	}); err != nil {
		return domain.FordSidiPlanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "billing_finops", rec.PlanID, "fordsidi.solve", "allow",
		fmt.Sprintf("solved Ford-Sidi psi-extrapolation FinOps plan (596th) %s: %s", rec.PlannerName, rec.Verdict))
	return rec, nil
}

// ListOrgFordSidiPlans lists Wave 93 FordSidi (596th) FinOps plans newest-first.
func (s *Service) ListOrgFordSidiPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.FordSidiPlanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "fordsidi.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.FordSidiPlanRecord](ctx, s.Core.DB, domain.TableFordSidiPlans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}

// ============================================================================
// Deliverable 2: Multi-Host Live Zero-Downtime Session-Affinity (ConsistentHash)
// Ring Rebalance, Draining-Node Spillover & Stateful Sticky Failover
// ============================================================================

// MultiHostConsistentHashDrainInput configures a multi-host ConsistentHash session-affinity & drain drill.
type MultiHostConsistentHashDrainInput struct {
	OrgID               string   `json:"org_id"`
	PrimaryEnvID        string   `json:"primary_env_id"`
	PeerEnvID           string   `json:"peer_env_id"`
	PrimaryProbeBaseURL string   `json:"primary_probe_base_url"`
	ProbePath           string   `json:"probe_path"`
	PeerTargetURL       string   `json:"peer_target_url"`
	PeerMarker          string   `json:"peer_marker"`
	SessionKeys         []string `json:"session_keys"`
	ProbesPerSession    int      `json:"probes_per_session"`
}

// RunMultiHostConsistentHashDrainAndStickyRebalance orchestrates a BalancerConsistentHash pool across
// PrimaryEnvID (Host Alpha) and PeerEnvID (Host Beta), verifies 100% per-session deterministic stickiness,
// transitions Host Beta into BackendDraining via DrainBackend proving immediate zero-drop spillover onto
// Host Alpha, and restores Host Beta via UndrainBackend proving exact deterministic ring rebalance.
func (s *Service) RunMultiHostConsistentHashDrainAndStickyRebalance(
	ctx context.Context,
	actor *domain.User,
	in MultiHostConsistentHashDrainInput,
) (domain.MultiHostConsistentHashDrainReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleAdmin, "deploy.consistent_hash_drain_pool")
	if err != nil {
		return domain.MultiHostConsistentHashDrainReport{}, err
	}
	primEnv, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.PrimaryEnvID), org.OrgID)
	if err != nil {
		return domain.MultiHostConsistentHashDrainReport{}, ErrNotFound
	}
	peerEnv, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.PeerEnvID), org.OrgID)
	if err != nil {
		return domain.MultiHostConsistentHashDrainReport{}, ErrNotFound
	}
	if primEnv.ServerID == "" || peerEnv.ServerID == "" || primEnv.ServerID == peerEnv.ServerID {
		return domain.MultiHostConsistentHashDrainReport{}, fmt.Errorf("%w: primary and peer environments must reside on distinct enrolled hosts", ErrInvalidInput)
	}
	primSrv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, primEnv.ServerID, org.OrgID)
	if err != nil {
		return domain.MultiHostConsistentHashDrainReport{}, ErrNotFound
	}
	peerSrv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, peerEnv.ServerID, org.OrgID)
	if err != nil {
		return domain.MultiHostConsistentHashDrainReport{}, ErrNotFound
	}

	keys := in.SessionKeys
	if len(keys) == 0 {
		keys = []string{
			"sess-alpha-01", "sess-beta-02", "sess-gamma-03", "sess-delta-04",
			"sess-epsilon-05", "sess-zeta-06", "sess-eta-07", "sess-theta-08",
			"sess-iota-09", "sess-kappa-10", "sess-lambda-11", "sess-mu-12",
		}
	}
	perSess := in.ProbesPerSession
	if perSess <= 0 {
		perSess = 4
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

	cli, err := s.dialServerAgent(ctx, org.OrgID, primSrv)
	if err != nil {
		return domain.MultiHostConsistentHashDrainReport{}, err
	}
	defer func() { _ = cli.Close() }()

	var cfgResp agent.ConfigureConsistentHashSessionPoolResp
	if err := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "ConfigureConsistentHashSessionPool",
		agent.ConfigureConsistentHashSessionPoolReq{
			EnvID:          primEnv.EnvID,
			Domain:         primEnv.Domain,
			PeerEnabled:    true,
			PeerTargetURL:  strings.TrimSpace(in.PeerTargetURL),
			PeerHostHeader: peerEnv.Domain,
			AffinityHeader: "X-Session-ID",
			AffinityCookie: "rf_sid",
		}, &cfgResp, rpc.CallOptions{
			Version:        agent.AgentContractV2,
			Idempotent:     true,
			IdempotencyKey: fmt.Sprintf("chash-cfg:%s:%d", primEnv.EnvID, time.Now().UnixNano()),
		}); err != nil {
		return domain.MultiHostConsistentHashDrainReport{}, fmt.Errorf("configure consistent-hash pool: %w", err)
	}

	setPeerDrain := func(draining bool) (agent.SetConsistentHashPeerDrainResp, error) {
		var dResp agent.SetConsistentHashPeerDrainResp
		err := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "SetConsistentHashPeerDrain",
			agent.SetConsistentHashPeerDrainReq{
				EnvID:    primEnv.EnvID,
				Draining: draining,
			}, &dResp, rpc.CallOptions{
				Version:        agent.AgentContractV2,
				Idempotent:     true,
				IdempotencyKey: fmt.Sprintf("chash-drain:%s:%t:%d", primEnv.EnvID, draining, time.Now().UnixNano()),
			})
		return dResp, err
	}

	probeBase := strings.TrimRight(strings.TrimSpace(in.PrimaryProbeBaseURL), "/")
	probeCli := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{ServerName: primEnv.Domain, MinVersion: tls.VersionTLS13, InsecureSkipVerify: true},
		},
	}
	defer probeCli.CloseIdleConnections()

	probeKey := func(sessKey string) (isPeer bool, ok bool) {
		req, rErr := http.NewRequestWithContext(ctx, http.MethodGet, probeBase+probePath, nil)
		if rErr != nil {
			return false, false
		}
		if primEnv.Domain != "" {
			req.Host = primEnv.Domain
		}
		req.Header.Set("X-Session-ID", sessKey)
		resp, pErr := probeCli.Do(req)
		if pErr != nil {
			return false, false
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return false, false
		}
		return strings.Contains(string(body), peerMarker), true
	}

	// Phase 1: Steady ConsistentHash ring pinning across all session keys.
	initialOwnerPeer := make(map[string]bool, len(keys))
	primSessions := 0
	peerSessions := 0
	mismatches := 0
	for _, k := range keys {
		firstPeer, ok := probeKey(k)
		if !ok {
			mismatches++
			continue
		}
		initialOwnerPeer[k] = firstPeer
		if firstPeer {
			peerSessions++
		} else {
			primSessions++
		}
		for r := 1; r < perSess; r++ {
			gotPeer, rOK := probeKey(k)
			if !rOK || gotPeer != firstPeer {
				mismatches++
			}
		}
	}

	// Phase 2: Transition Host Beta into BackendDraining -> verify 100% zero-drop spillover onto Host Alpha!
	drainSnap, err := setPeerDrain(true)
	if err != nil {
		return domain.MultiHostConsistentHashDrainReport{}, fmt.Errorf("drain peer backend: %w", err)
	}
	peerDrainingOK := drainSnap.DrainingBackends >= 1
	for _, b := range drainSnap.Backends {
		if strings.HasPrefix(b.BackendID, "peer-chash-") && b.Eligible {
			peerDrainingOK = false
		}
	}

	drainPrimHits := 0
	drainPeerHits := 0
	drainErrors := 0
	for _, k := range keys {
		for r := 0; r < perSess; r++ {
			gotPeer, ok := probeKey(k)
			if !ok {
				drainErrors++
			} else if gotPeer {
				drainPeerHits++
			} else {
				drainPrimHits++
			}
		}
	}

	// Phase 3: Undrain Host Beta -> verify exact deterministic ring rebalance back to initial owners!
	undrainSnap, err := setPeerDrain(false)
	if err != nil {
		return domain.MultiHostConsistentHashDrainReport{}, fmt.Errorf("undrain peer backend: %w", err)
	}
	rebalanceOK := undrainSnap.DrainingBackends == 0
	restoredPeerSessions := 0
	for _, k := range keys {
		wantPeer := initialOwnerPeer[k]
		allMatch := true
		for r := 0; r < perSess; r++ {
			gotPeer, ok := probeKey(k)
			if !ok || gotPeer != wantPeer {
				allMatch = false
				rebalanceOK = false
			}
		}
		if wantPeer && allMatch {
			restoredPeerSessions++
		}
	}

	verdict := "CONSISTENT_HASH_PINNED_DRAIN_SPILLOVER_AND_REBALANCED"
	if mismatches > 0 || primSessions == 0 || peerSessions == 0 || !peerDrainingOK || drainPeerHits > 0 || drainErrors > 0 || !rebalanceOK || restoredPeerSessions != peerSessions {
		verdict = "CONSISTENT_HASH_DEGRADED"
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", primEnv.EnvID, "deploy.consistent_hash_drain_pool", "allow",
		fmt.Sprintf("consistent-hash drain & rebalance %s: pinned=%d/%d drain=%d/%d restored=%d/%d",
			verdict, primSessions, peerSessions, drainPrimHits, drainPeerHits, restoredPeerSessions, peerSessions))

	return domain.MultiHostConsistentHashDrainReport{
		OrgID:                      org.OrgID,
		PrimaryEnvID:               primEnv.EnvID,
		PeerEnvID:                  peerEnv.EnvID,
		PrimaryServerID:            primSrv.ServerID,
		PeerServerID:               peerSrv.ServerID,
		TotalSessionKeys:           len(keys),
		PrimaryPinnedSessions:      primSessions,
		PeerPinnedSessions:         peerSessions,
		SteadyStickinessMismatches: mismatches,
		DrainSpilloverPrimaryHits:  drainPrimHits,
		DrainSpilloverPeerHits:     drainPeerHits,
		DrainSpilloverErrors:       drainErrors,
		PeerDrainingVerified:       peerDrainingOK,
		RebalanceStickinessOK:      rebalanceOK,
		RebalancePeerRestored:      restoredPeerSessions,
		FinalBackends:              undrainSnap.Backends,
		Verdict:                    verdict,
		CompletedAt:                time.Now().UTC(),
	}, nil
}

// ============================================================================
// Deliverable 3: Zero-Downtime Scoped API Token ("rft_*") CIDR Binding &
// Dual-Credential Overlap Rotation + Repository Deploy-Key Overlap Rotation
// ============================================================================

// MintScopedAPITokenInput configures a scoped API token with optional IP/CIDR source binding.
type MintScopedAPITokenInput struct {
	OrgID        string   `json:"org_id"`
	Name         string   `json:"name"`
	ScopedRole   string   `json:"scoped_role"`
	TTLDays      int      `json:"ttl_days"`
	AllowedCIDRs []string `json:"allowed_cidrs,omitempty"`
}

func normalizeAndValidateCIDRs(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		pfx, err := netip.ParsePrefix(trimmed)
		if err != nil {
			// Accept bare IP as /32 or /128
			addr, aErr := netip.ParseAddr(trimmed)
			if aErr != nil {
				return nil, fmt.Errorf("%w: invalid CIDR or IP %q", ErrInvalidInput, trimmed)
			}
			pfx = netip.PrefixFrom(addr, addr.BitLen())
		}
		out = append(out, pfx.Masked().String())
	}
	return out, nil
}

func clientIPAllowedByCIDRs(remoteAddr string, cidrs []string) bool {
	if len(cidrs) == 0 {
		return true
	}
	host := strings.TrimSpace(remoteAddr)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, c := range cidrs {
		pfx, pErr := netip.ParsePrefix(c)
		if pErr == nil && pfx.Contains(addr) {
			return true
		}
	}
	return false
}

// MintScopedAPITokenWithCIDRs mints an "rft_*" scoped API token optionally bound to AllowedCIDRs.
func (s *Service) MintScopedAPITokenWithCIDRs(
	ctx context.Context,
	actor *domain.User,
	in MintScopedAPITokenInput,
) (domain.APITokenRecord, string, error) {
	cidrs, err := normalizeAndValidateCIDRs(in.AllowedCIDRs)
	if err != nil {
		return domain.APITokenRecord{}, "", err
	}
	rec, rawTok, err := s.MintAPIToken(ctx, actor, strings.TrimSpace(in.OrgID), in.Name, in.ScopedRole, in.TTLDays)
	if err != nil {
		return domain.APITokenRecord{}, "", err
	}
	if len(cidrs) > 0 {
		rec.AllowedCIDRs = cidrs
		rawJSON, _ := json.Marshal(rec)
		if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
			return txUpsertMap(tx, domain.TableAPITokens, rec.TokenID, map[string]string{
				"org_id":       rec.OrgID,
				"user_id":      rec.UserID,
				"token_sha256": rec.TokenSHA256,
				"record_json":  string(rawJSON),
			})
		}); err != nil {
			return domain.APITokenRecord{}, "", err
		}
	}
	return rec, rawTok, nil
}

// AuthenticateAPITokenWithRequest verifies a raw "rft_..." bearer token in constant time,
// enforces RevokedAt, ExpiresAt, GraceExpiresAt, AND socket-level AllowedCIDRs against r.RemoteAddr.
func (s *Service) AuthenticateAPITokenWithRequest(
	ctx context.Context,
	rawToken string,
	r *http.Request,
) (*domain.User, *domain.APITokenRecord, error) {
	clean := strings.TrimSpace(rawToken)
	if !strings.HasPrefix(clean, "rft_") || len(clean) < 20 {
		return nil, nil, ErrUnauthenticated
	}
	sum := sha256.Sum256([]byte(clean))
	wantHex := hex.EncodeToString(sum[:])

	var matched *domain.APITokenRecord
	_ = s.Core.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		rows, err := tx.FindByIndex(domain.TableAPITokens, "token_sha256", wantHex)
		if err != nil {
			return err
		}
		for _, row := range rows {
			var candidate domain.APITokenRecord
			if json.Unmarshal([]byte(row.String("record_json")), &candidate) == nil {
				if len(candidate.TokenSHA256) == len(wantHex) &&
					subtle.ConstantTimeCompare([]byte(candidate.TokenSHA256), []byte(wantHex)) == 1 {
					matched = &candidate
					break
				}
			}
		}
		return nil
	})
	if matched == nil {
		return nil, nil, ErrUnauthenticated
	}
	now := time.Now().UTC()
	if matched.RevokedAt != nil {
		return nil, nil, ErrUnauthenticated
	}
	if matched.ExpiresAt != nil && !now.Before(*matched.ExpiresAt) {
		return nil, nil, ErrUnauthenticated
	}
	if matched.GraceExpiresAt != nil && !now.Before(*matched.GraceExpiresAt) {
		return nil, nil, ErrUnauthenticated
	}
	if r != nil && len(matched.AllowedCIDRs) > 0 {
		if !clientIPAllowedByCIDRs(r.RemoteAddr, matched.AllowedCIDRs) {
			s.RecordAudit(ctx, matched.OrgID, matched.UserID, matched.UserEmail, "api_token", matched.TokenID, "api_token.cidr_guard", "deny",
				fmt.Sprintf("rejected token %s from remote %s outside %v", matched.TokenPrefix, r.RemoteAddr, matched.AllowedCIDRs))
			return nil, nil, ErrAPITokenCIDRDenied
		}
	}
	u, err := s.getUserByID(ctx, matched.UserID)
	if err != nil {
		return nil, nil, ErrUnauthenticated
	}
	if matched.LastUsedAt == nil || now.Sub(*matched.LastUsedAt) > 30*time.Second {
		cp := *matched
		cp.LastUsedAt = &now
		if rawJSON, merr := json.Marshal(cp); merr == nil {
			_ = upsertRow(ctx, s.Core.DB, domain.TableAPITokens, cp.TokenID, map[string]string{
				"org_id":       cp.OrgID,
				"user_id":      cp.UserID,
				"token_sha256": cp.TokenSHA256,
				"record_json":  string(rawJSON),
			})
		}
		matched = &cp
	}
	return u, matched, nil
}

// BeginAPITokenOverlapInput configures dual-token overlap rotation for a scoped API token.
type BeginAPITokenOverlapInput struct {
	OrgID           string   `json:"org_id"`
	ReplacementName string   `json:"replacement_name"`
	GraceTTLSeconds int      `json:"grace_ttl_seconds"`
	AllowedCIDRs    []string `json:"allowed_cidrs,omitempty"`
}

// BeginAPITokenOverlapRotation mints a replacement "rft_*" API token inheriting ScopedRole (and
// AllowedCIDRs unless overridden) while setting GraceExpiresAt on oldTokenID so both credentials
// authorize requests during dual-token overlap.
func (s *Service) BeginAPITokenOverlapRotation(
	ctx context.Context,
	actor *domain.User,
	oldTokenID string,
	in BeginAPITokenOverlapInput,
) (domain.APITokenOverlapRotationReport, string, error) {
	org, mem, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleViewer, "api_token.rotate_begin")
	if err != nil {
		return domain.APITokenOverlapRotationReport{}, "", err
	}
	oldRec, err := getScopedByID[domain.APITokenRecord](ctx, s.Core.DB, domain.TableAPITokens, strings.TrimSpace(oldTokenID), org.OrgID)
	if err != nil || oldRec.RevokedAt != nil {
		return domain.APITokenOverlapRotationReport{}, "", ErrNotFound
	}
	if oldRec.UserID != actor.UserID && RoleRank(mem.Role) < RoleRank(domain.RoleAdmin) {
		return domain.APITokenOverlapRotationReport{}, "", ErrInsufficientRole
	}

	cidrs := oldRec.AllowedCIDRs
	if len(in.AllowedCIDRs) > 0 {
		var cErr error
		cidrs, cErr = normalizeAndValidateCIDRs(in.AllowedCIDRs)
		if cErr != nil {
			return domain.APITokenOverlapRotationReport{}, "", cErr
		}
	}
	graceSec := in.GraceTTLSeconds
	if graceSec <= 0 {
		graceSec = 1800
	}
	newName := strings.TrimSpace(in.ReplacementName)
	if newName == "" {
		newName = oldRec.Name + " (rotated)"
	}

	var randBytes [24]byte
	if _, err := rand.Read(randBytes[:]); err != nil {
		return domain.APITokenOverlapRotationReport{}, "", err
	}
	newID := genID("tok")
	rawToken := "rft_" + strings.TrimPrefix(newID, "tok_") + "_" + hex.EncodeToString(randBytes[:])
	sum := sha256.Sum256([]byte(rawToken))
	shaHex := hex.EncodeToString(sum[:])

	now := time.Now().UTC()
	exp := now.Add(30 * 24 * time.Hour)
	graceExp := now.Add(time.Duration(graceSec) * time.Second)
	prefix := rawToken
	if len(prefix) > 14 {
		prefix = prefix[:14]
	}

	oldRec.GraceExpiresAt = &graceExp
	oldRaw, _ := json.Marshal(oldRec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableAPITokens, oldRec.TokenID, map[string]string{
		"org_id":       oldRec.OrgID,
		"user_id":      oldRec.UserID,
		"token_sha256": oldRec.TokenSHA256,
		"record_json":  string(oldRaw),
	}); err != nil {
		return domain.APITokenOverlapRotationReport{}, "", err
	}

	newRec := domain.APITokenRecord{
		TokenID:         newID,
		OrgID:           org.OrgID,
		UserID:          oldRec.UserID,
		UserEmail:       oldRec.UserEmail,
		Name:            newName,
		TokenPrefix:     prefix,
		TokenSHA256:     shaHex,
		ScopedRole:      oldRec.ScopedRole,
		AllowedCIDRs:    cidrs,
		ReplacesTokenID: oldRec.TokenID,
		ExpiresAt:       &exp,
		CreatedAt:       now,
	}
	newRaw, _ := json.Marshal(newRec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableAPITokens, newRec.TokenID, map[string]string{
		"org_id":       newRec.OrgID,
		"user_id":      newRec.UserID,
		"token_sha256": newRec.TokenSHA256,
		"record_json":  string(newRaw),
	}); err != nil {
		return domain.APITokenOverlapRotationReport{}, "", err
	}
	s.registerRedactionValue(org.OrgID, rawToken)

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "api_token", newRec.TokenID, "api_token.rotate_begin", "allow",
		fmt.Sprintf("started scoped API token overlap %s -> %s (role=%s, cidrs=%v, grace=%ds)", oldRec.TokenID, newRec.TokenID, newRec.ScopedRole, cidrs, graceSec))

	return domain.APITokenOverlapRotationReport{
		OrgID:                org.OrgID,
		PreviousTokenID:      oldRec.TokenID,
		ActiveTokenID:        newRec.TokenID,
		ActiveTokenPrefix:    newRec.TokenPrefix,
		ScopedRole:           newRec.ScopedRole,
		AllowedCIDRs:         cidrs,
		OverlapActive:        true,
		GraceExpiresAt:       &graceExp,
		PreviousTokenRevoked: false,
		UpdatedAt:            now,
	}, rawToken, nil
}

// FinalizeAPITokenRotation immediately revokes oldTokenID and confirms activeTokenID as sole credential.
func (s *Service) FinalizeAPITokenRotation(
	ctx context.Context,
	actor *domain.User,
	orgID, oldTokenID, activeTokenID string,
) (domain.APITokenOverlapRotationReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "api_token.rotate_finalize")
	if err != nil {
		return domain.APITokenOverlapRotationReport{}, err
	}
	activeRec, err := getScopedByID[domain.APITokenRecord](ctx, s.Core.DB, domain.TableAPITokens, strings.TrimSpace(activeTokenID), org.OrgID)
	if err != nil || activeRec.RevokedAt != nil {
		return domain.APITokenOverlapRotationReport{}, ErrNotFound
	}
	if err := s.RevokeAPIToken(ctx, actor, org.OrgID, strings.TrimSpace(oldTokenID)); err != nil {
		return domain.APITokenOverlapRotationReport{}, err
	}
	now := time.Now().UTC()
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "api_token", activeRec.TokenID, "api_token.rotate_finalize", "allow",
		fmt.Sprintf("finalized API token rotation; revoked %s, active %s", strings.TrimSpace(oldTokenID), activeRec.TokenID))

	return domain.APITokenOverlapRotationReport{
		OrgID:                org.OrgID,
		PreviousTokenID:      strings.TrimSpace(oldTokenID),
		ActiveTokenID:        activeRec.TokenID,
		ActiveTokenPrefix:    activeRec.TokenPrefix,
		ScopedRole:           activeRec.ScopedRole,
		AllowedCIDRs:         activeRec.AllowedCIDRs,
		OverlapActive:        false,
		PreviousTokenRevoked: true,
		UpdatedAt:            now,
	}, nil
}

// BeginRepoDeployKeyOverlapInput configures dual-credential repository deploy-key / Git token overlap rotation.
type BeginRepoDeployKeyOverlapInput struct {
	OrgID             string `json:"org_id"`
	RepoID            string `json:"repo_id"`
	NextAccessToken   string `json:"next_access_token"`
	OverlapTTLSeconds int    `json:"overlap_ttl_seconds"`
}

// BeginRepoDeployKeyOverlapRotation installs NextAccessToken as the primary repository Git credential
// while preserving the previous token in Vault ("previous_token") during OverlapTTLSeconds so Git
// checkouts remain uninterrupted across upstream provider propagation skew.
func (s *Service) BeginRepoDeployKeyOverlapRotation(
	ctx context.Context,
	actor *domain.User,
	in BeginRepoDeployKeyOverlapInput,
) (domain.RepoDeployKeyRotationReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleAdmin, "repo_deploy_key.rotate_begin")
	if err != nil {
		return domain.RepoDeployKeyRotationReport{}, err
	}
	rc, err := getScopedByID[domain.RepositoryConnection](ctx, s.Core.DB, domain.TableRepos, strings.TrimSpace(in.RepoID), org.OrgID)
	if err != nil {
		return domain.RepoDeployKeyRotationReport{}, ErrNotFound
	}
	nextTok := strings.TrimSpace(in.NextAccessToken)
	if len(nextTok) < 12 {
		return domain.RepoDeployKeyRotationReport{}, fmt.Errorf("%w: next deploy credential must be at least 12 characters", ErrInvalidInput)
	}
	overlapSec := in.OverlapTTLSeconds
	if overlapSec <= 0 {
		overlapSec = 3600
	}

	tokPath := rc.TokenVaultPath
	if tokPath == "" {
		tokPath = "repos/" + rc.RepoID + "/git_token"
	}
	curMap, _ := s.Vault.GetTenantSecret(org.OrgID, org.OrgID, tokPath)
	prevTok := ""
	if curMap != nil {
		prevTok = curMap["token"]
	}
	if prevTok == nextTok {
		return domain.RepoDeployKeyRotationReport{}, fmt.Errorf("%w: next deploy credential must differ from current credential", ErrInvalidInput)
	}

	now := time.Now().UTC()
	exp := now.Add(time.Duration(overlapSec) * time.Second)
	if err := s.Vault.PutTenantSecret(org.OrgID, org.OrgID, tokPath, map[string]string{
		"token":              nextTok,
		"previous_token":     prevTok,
		"overlap_expires_at": exp.Format(time.RFC3339Nano),
	}); err != nil {
		return domain.RepoDeployKeyRotationReport{}, err
	}
	s.registerRedactionValue(org.OrgID, nextTok)

	if rc.TokenVaultPath != tokPath || !rc.PrivateRepo {
		rc.TokenVaultPath = tokPath
		rc.PrivateRepo = true
		rcRaw, _ := json.Marshal(rc)
		_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
			return txUpsertMap(tx, domain.TableRepos, rc.RepoID, map[string]string{
				"org_id":         rc.OrgID,
				"repo_full_name": rc.RepoFullName,
				"record_json":    string(rcRaw),
			})
		})
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "repository", rc.RepoID, "repo_deploy_key.rotate_begin", "allow",
		fmt.Sprintf("installed dual-credential deploy-key overlap (ttl=%ds)", overlapSec))

	return domain.RepoDeployKeyRotationReport{
		OrgID:                     org.OrgID,
		RepoID:                    rc.RepoID,
		OverlapActive:             prevTok != "",
		OverlapExpiresAt:          &exp,
		PreviousCredentialRetired: false,
		UpdatedAt:                 now,
	}, nil
}

// FinalizeRepoDeployKeyRotation purges previous_token from Vault so only the promoted deploy credential remains.
func (s *Service) FinalizeRepoDeployKeyRotation(
	ctx context.Context,
	actor *domain.User,
	orgID, repoID string,
) (domain.RepoDeployKeyRotationReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleAdmin, "repo_deploy_key.rotate_finalize")
	if err != nil {
		return domain.RepoDeployKeyRotationReport{}, err
	}
	rc, err := getScopedByID[domain.RepositoryConnection](ctx, s.Core.DB, domain.TableRepos, strings.TrimSpace(repoID), org.OrgID)
	if err != nil || rc.TokenVaultPath == "" {
		return domain.RepoDeployKeyRotationReport{}, ErrNotFound
	}
	curMap, err := s.Vault.GetTenantSecret(org.OrgID, org.OrgID, rc.TokenVaultPath)
	if err != nil || curMap["token"] == "" {
		return domain.RepoDeployKeyRotationReport{}, ErrNotFound
	}
	if err := s.Vault.PutTenantSecret(org.OrgID, org.OrgID, rc.TokenVaultPath, map[string]string{
		"token": curMap["token"],
	}); err != nil {
		return domain.RepoDeployKeyRotationReport{}, err
	}

	now := time.Now().UTC()
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "repository", rc.RepoID, "repo_deploy_key.rotate_finalize", "allow",
		"retired previous repository deploy credential; sole active deploy key enforced")

	return domain.RepoDeployKeyRotationReport{
		OrgID:                     org.OrgID,
		RepoID:                    rc.RepoID,
		OverlapActive:             false,
		PreviousCredentialRetired: true,
		UpdatedAt:                 now,
	}, nil
}

// checkoutRepoWithCredentialOverlap attempts Git checkout with the active Vault credential first,
// seamlessly falling back to previous_token or previous_ssh_private_key when within overlap_expires_at.
func (s *Service) checkoutRepoWithCredentialOverlap(
	ctx context.Context,
	orgID string,
	repoConn domain.RepositoryConnection,
	branch, commitPin, destDir string,
) (vcs.CheckoutResult, error) {
	var activeTok, prevTok, activeSSHKey, prevSSHKey, sshKnownHost string
	if repoConn.TokenVaultPath != "" {
		if sec, serr := s.Vault.GetTenantSecret(orgID, orgID, repoConn.TokenVaultPath); serr == nil {
			activeTok = sec["token"]
			activeSSHKey = sec["ssh_private_key"]
			sshKnownHost = sec["ssh_known_host"]
			overlapValid := true
			if expStr := sec["overlap_expires_at"]; expStr != "" {
				if expAt, pErr := time.Parse(time.RFC3339Nano, expStr); pErr != nil || time.Now().UTC().After(expAt) {
					overlapValid = false
				}
			}
			if overlapValid {
				prevTok = sec["previous_token"]
				prevSSHKey = sec["previous_ssh_private_key"]
			}
		}
	}

	res, err := vcs.CheckoutFixedRevision(ctx, vcs.CheckoutInput{
		CloneURL:         repoConn.CloneURL,
		Branch:           defaultStr(branch, repoConn.DefaultBranch),
		CommitSHA:        commitPin,
		AccessToken:      activeTok,
		SSHPrivateKeyPEM: activeSSHKey,
		SSHKnownHostLine: sshKnownHost,
		DestDir:          destDir,
		URLPolicy:        vcs.URLPolicy{AllowLocalFixtures: s.AllowLocalFixtures},
	})
	if err == nil || (prevTok == "" && prevSSHKey == "") {
		return res, err
	}

	// Clean partial destination and retry with overlap previous credential!
	_ = os.RemoveAll(destDir)
	_ = os.MkdirAll(destDir, 0o700)
	return vcs.CheckoutFixedRevision(ctx, vcs.CheckoutInput{
		CloneURL:         repoConn.CloneURL,
		Branch:           defaultStr(branch, repoConn.DefaultBranch),
		CommitSHA:        commitPin,
		AccessToken:      prevTok,
		SSHPrivateKeyPEM: prevSSHKey,
		SSHKnownHostLine: sshKnownHost,
		DestDir:          destDir,
		URLPolicy:        vcs.URLPolicy{AllowLocalFixtures: s.AllowLocalFixtures},
	})
}
