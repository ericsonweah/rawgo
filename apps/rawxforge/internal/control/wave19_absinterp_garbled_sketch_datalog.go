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
	"github.com/ericsonweah/rawgo/primitives/absinterp"
	"github.com/ericsonweah/rawgo/primitives/datalog"
	"github.com/ericsonweah/rawgo/primitives/garbled"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/sketch"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: Abstract Interpretation & Numerical Interval Guardrail Verifier (/deployments)
// ============================================================================

// RunAbsInterpGuardrailInput configures an Abstract Interpretation + Octagon guardrail proof.
type RunAbsInterpGuardrailInput struct {
	OrgID        string `json:"org_id"`
	EnvID        string `json:"env_id,omitempty"`
	PolicyName   string `json:"policy_name"`
	Preset       string `json:"preset"`
	MinReplicas  int64  `json:"min_replicas,omitempty"`
	MaxReplicas  int64  `json:"max_replicas,omitempty"`
	MaxStepDelta int64  `json:"max_step_delta,omitempty"`
}

// RunOrgAbsInterpGuardrailVerify runs interval widening/narrowing + Miné relational octagon verification.
func (s *Service) RunOrgAbsInterpGuardrailVerify(ctx context.Context, actor *domain.User, in RunAbsInterpGuardrailInput) (domain.AbsInterpGuardrailProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "absinterp_guardrails.verify")
	if err != nil {
		return domain.AbsInterpGuardrailProofRecord{}, err
	}

	rep, err := absinterp.VerifyAutoscalerAndRateLimiterGuardrails(absinterp.GuardrailVerifierSpec{
		PolicyName:   strings.TrimSpace(in.PolicyName),
		Preset:       strings.TrimSpace(in.Preset),
		MinReplicas:  in.MinReplicas,
		MaxReplicas:  in.MaxReplicas,
		MaxStepDelta: in.MaxStepDelta,
	})
	if err != nil {
		return domain.AbsInterpGuardrailProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	bounds := make([]domain.AbsInterpVarBoundItem, len(rep.VariableBounds))
	for i, b := range rep.VariableBounds {
		bounds[i] = domain.AbsInterpVarBoundItem{
			Variable:          b.Variable,
			InitialInterval:   b.InitialInterval,
			WidenedInterval:   b.WidenedInterval,
			NarrowedInterval:  b.NarrowedInterval,
			Low:               b.Low,
			High:              b.High,
			IsBounded:         b.IsBounded,
			RelationalSummary: b.RelationalSummary,
		}
	}
	checks := make([]domain.AbsInterpCheckItem, len(rep.Checks))
	for i, c := range rep.Checks {
		checks[i] = domain.AbsInterpCheckItem{
			CheckID:     c.CheckID,
			Title:       c.Title,
			Expression:  c.Expression,
			Status:      c.Status,
			Safe:        c.Safe,
			Explanation: c.Explanation,
		}
	}

	rec := domain.AbsInterpGuardrailProofRecord{
		ProofID:                rep.ProofID + "_" + genID("ai")[3:9],
		OrgID:                  org.OrgID,
		EnvID:                  strings.TrimSpace(in.EnvID),
		PolicyName:             rep.PolicyName,
		Preset:                 rep.Preset,
		WideningIterations:     rep.WideningIterations,
		NarrowingIterations:    rep.NarrowingIterations,
		OctagonConverged:       rep.OctagonConverged,
		StrongClosureVerified:  rep.StrongClosureVerified,
		DivisionByZeroSafe:     rep.DivisionByZeroSafe,
		OverflowSafe:           rep.OverflowSafe,
		OscillationFree:        rep.OscillationFree,
		ConservationProven:     rep.ConservationProven,
		MaxStepInvariant:       rep.MaxStepInvariant,
		TokenConservationBound: rep.TokenConservationBound,
		SafetyScorePct:         rep.SafetyScorePct,
		VariableBounds:         bounds,
		Checks:                 checks,
		Verdict:                rep.Verdict,
		GatePassed:             rep.GatePassed,
		ProofDigestSHA256:      rep.ProofDigestSHA256,
		VerifiedBy:             actor.Email,
		VerifiedAt:             time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.AbsInterpGuardrailProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableAbsInterpGuardrailProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"env_id":      rec.EnvID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.AbsInterpGuardrailProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GatePassed {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "absinterp_guardrail", rec.ProofID, "absinterp_guardrails.verify", outcome,
		fmt.Sprintf("abstract interpretation %s on %s: score=%d%% step=%s", rec.Verdict, rec.PolicyName, rec.SafetyScorePct, rec.MaxStepInvariant))
	return rec, nil
}

// ListOrgAbsInterpGuardrailProofs returns abstract interpretation guardrail proofs ordered newest-first.
func (s *Service) ListOrgAbsInterpGuardrailProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.AbsInterpGuardrailProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "absinterp_guardrails.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.AbsInterpGuardrailProofRecord](ctx, s.Core.DB, domain.TableAbsInterpGuardrailProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].VerifiedAt.After(items[j].VerifiedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 2: Garbled Circuits / Yao Millionaires Multi-Cloud SLA Reserve Auction (/servers)
// ============================================================================

// RunGarbledSLAAuctionInput configures a confidential Yao Garbled Circuit SLA Reserve-Price auction.
type RunGarbledSLAAuctionInput struct {
	OrgID                   string `json:"org_id"`
	ServerID                string `json:"server_id,omitempty"`
	AuctionLabel            string `json:"auction_label"`
	Preset                  string `json:"preset"`
	TenantReserveCapCentsHr uint64 `json:"tenant_reserve_cap_cents_hr,omitempty"`
	InjectWireTamper        bool   `json:"inject_wire_tamper,omitempty"`
}

// RunOrgGarbledSLAAuction executes a Free-XOR Yao Garbled Circuit SLA reserve clearing round co-verified with HostAgent.
func (s *Service) RunOrgGarbledSLAAuction(ctx context.Context, actor *domain.User, in RunGarbledSLAAuctionInput) (domain.GarbledSLAAuctionRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "garbled_auction.evaluate")
	if err != nil {
		return domain.GarbledSLAAuctionRecord{}, err
	}

	spec := garbled.SLAReserveAuctionSpec{
		AuctionLabel:            strings.TrimSpace(in.AuctionLabel),
		Preset:                  strings.TrimSpace(in.Preset),
		TenantReserveCapCentsHr: in.TenantReserveCapCentsHr,
		InjectWireTamper:        in.InjectWireTamper,
	}

	var rep *garbled.SLAReserveAuctionReport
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
			var hResp agent.VerifyHostGarbledSLACircuitResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "VerifyHostGarbledSLACircuit", agent.VerifyHostGarbledSLACircuitReq{
				Spec: spec,
			}, &hResp, rpc.CallOptions{Version: agent.AgentContractV2})
			_ = cli.Close()
			if rErr == nil && hResp.Report.AuctionID != "" {
				rep = &hResp.Report
				hostVerified = true
			}
		}
	}
	if rep == nil {
		localRep, gErr := garbled.EvaluateMultiCloudSLAReserveAuction(spec)
		if gErr != nil {
			return domain.GarbledSLAAuctionRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, gErr)
		}
		rep = localRep
	}

	commits := make([]domain.GarbledProviderCommitItem, len(rep.ProviderCommitments))
	for i, c := range rep.ProviderCommitments {
		commits[i] = domain.GarbledProviderCommitItem{
			ProviderID:         c.ProviderID,
			Region:             c.Region,
			OTSelectionRootHex: c.OTSelectionRootHex,
			WonAllocation:      c.WonAllocation,
			BidRevealedInClear: c.BidRevealedInClear,
		}
	}

	rec := domain.GarbledSLAAuctionRecord{
		AuctionID:             rep.AuctionID + "_" + genID("gc")[3:9],
		OrgID:                 org.OrgID,
		ServerID:              serverID,
		AuctionLabel:          rep.AuctionLabel,
		Preset:                rep.Preset,
		BitWidth:              rep.BitWidth,
		TotalGates:            rep.TotalGates,
		FreeXORGates:          rep.FreeXORGates,
		CiphertextGates:       rep.CiphertextGates,
		FreeXORSavingsPct:     rep.FreeXORSavingsPct,
		FreeXORSavingsInt:     rep.FreeXORSavingsInt,
		ReserveCleared:        rep.ReserveCleared,
		AuthenticDecodeOK:     rep.AuthenticDecodeOK,
		WinningProviderID:     rep.WinningProviderID,
		WinningRegion:         rep.WinningRegion,
		ClearedEffectiveCents: rep.ClearedEffectiveCents,
		LosingBidsRedacted:    rep.LosingBidsRedacted,
		ProviderCommitments:   commits,
		HostAgentVerified:     hostVerified,
		TranscriptSHA256:      rep.TranscriptSHA256,
		Verdict:               rep.Verdict,
		GateAllowed:           rep.GateAllowed,
		ExecutedBy:            actor.Email,
		ExecutedAt:            time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.GarbledSLAAuctionRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableGarbledSLAAuctions, rec.AuctionID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.GarbledSLAAuctionRecord{}, err
	}

	outcome := "allow"
	if !rec.GateAllowed {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "garbled_auction", rec.AuctionID, "garbled_auction.evaluate", outcome,
		fmt.Sprintf("Yao garbled SLA auction %s (%s): gates=%d free_xor=%.1f%% redacted=%d",
			rec.AuctionLabel, rec.Verdict, rec.TotalGates, rec.FreeXORSavingsPct, rec.LosingBidsRedacted))
	return rec, nil
}

// ListOrgGarbledSLAAuctions returns Yao Garbled Circuit SLA auction records ordered newest-first.
func (s *Service) ListOrgGarbledSLAAuctions(ctx context.Context, actor *domain.User, orgID string) ([]domain.GarbledSLAAuctionRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "garbled_auction.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.GarbledSLAAuctionRecord](ctx, s.Core.DB, domain.TableGarbledSLAAuctions, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].ExecutedAt.After(items[j].ExecutedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 3: Streaming Heavy-Hitter & Count-Min / HyperLogLog DDoS Sketch Telemetry (/networking)
// ============================================================================

// RunSketchDDoSInput configures a sub-linear Count-Min / HyperLogLog / AMS / TDigest DDoS scan.
type RunSketchDDoSInput struct {
	OrgID             string  `json:"org_id"`
	EnvID             string  `json:"env_id,omitempty"`
	WindowLabel       string  `json:"window_label"`
	Preset            string  `json:"preset"`
	HeavyHitterPhiPct float64 `json:"heavy_hitter_phi_pct,omitempty"`
	CardinalityCapIPs uint64  `json:"cardinality_cap_ips,omitempty"`
}

// RunOrgSketchDDoSTelemetry executes sub-linear edge DDoS sketch analysis via HostAgent RPC or local engine.
func (s *Service) RunOrgSketchDDoSTelemetry(ctx context.Context, actor *domain.User, in RunSketchDDoSInput) (domain.SketchDDoSTelemetryRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "sketch_ddos.scan")
	if err != nil {
		return domain.SketchDDoSTelemetryRecord{}, err
	}

	spec := sketch.DDoSSketchTelemetrySpec{
		WindowLabel:       strings.TrimSpace(in.WindowLabel),
		Preset:            strings.TrimSpace(in.Preset),
		HeavyHitterPhiPct: in.HeavyHitterPhiPct,
		CardinalityCapIPs: in.CardinalityCapIPs,
	}

	var rep *sketch.DDoSSketchTelemetryReport
	hostObs := ""
	if srv := s.findFirstOnlineOrgServer(ctx, org.OrgID); srv != nil {
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, *srv); dErr == nil {
			var hResp agent.InspectHostDDoSSketchWindowResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "InspectHostDDoSSketchWindow", agent.InspectHostDDoSSketchWindowReq{
				Spec: spec,
			}, &hResp, rpc.CallOptions{Version: agent.AgentContractV2})
			_ = cli.Close()
			if rErr == nil && hResp.Report.TelemetryID != "" {
				rep = &hResp.Report
				hostObs = fmt.Sprintf("%s (procs=%d)", hResp.HostID, hResp.SupervisedProcs)
			}
		}
	}
	if rep == nil {
		localRep, sErr := sketch.AnalyzeStreamingDDoSSketchWindow(spec)
		if sErr != nil {
			return domain.SketchDDoSTelemetryRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, sErr)
		}
		rep = localRep
	}

	hh := make([]domain.SketchHeavyHitterItem, len(rep.HeavyHitters))
	for i, item := range rep.HeavyHitters {
		hh[i] = domain.SketchHeavyHitterItem{
			FlowKey:             item.FlowKey,
			EstimatedPackets:    item.EstimatedPackets,
			ShareOfStreamPct:    item.ShareOfStreamPct,
			ShareOfStreamInt:    item.ShareOfStreamInt,
			CuckooFingerprinted: item.CuckooFingerprinted,
			Action:              item.Action,
		}
	}

	rec := domain.SketchDDoSTelemetryRecord{
		TelemetryID:            rep.TelemetryID + "_" + genID("sk")[3:9],
		OrgID:                  org.OrgID,
		EnvID:                  strings.TrimSpace(in.EnvID),
		WindowLabel:            rep.WindowLabel,
		Preset:                 rep.Preset,
		TotalPacketsIngested:   rep.TotalPacketsIngested,
		HLLDistinctSourceIPs:   rep.HLLDistinctSourceIPs,
		CardinalityCapIPs:      rep.CardinalityCapIPs,
		L2DominancePct:         rep.L2DominancePct,
		SketchFootprintBytes:   rep.SketchFootprintBytes,
		ExactMapFootprintBytes: rep.ExactMapFootprintBytes,
		MemorySavingsPct:       rep.MemorySavingsPct,
		MemorySavingsInt:       rep.MemorySavingsInt,
		PacketSizeP50Bytes:     rep.PacketSizeP50Bytes,
		PacketSizeP99Bytes:     rep.PacketSizeP99Bytes,
		MitigationTriggered:    rep.MitigationTriggered,
		BlockedCuckooCount:     rep.BlockedCuckooCount,
		HostAgentObserved:      hostObs,
		HeavyHitters:           hh,
		Verdict:                rep.Verdict,
		DigestSHA256:           rep.DigestSHA256,
		EvaluatedBy:            actor.Email,
		EvaluatedAt:            time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.SketchDDoSTelemetryRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSketchDDoSTelemetry, rec.TelemetryID, map[string]string{
			"org_id":      rec.OrgID,
			"env_id":      rec.EnvID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.SketchDDoSTelemetryRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "sketch_ddos", rec.TelemetryID, "sketch_ddos.scan", "allow",
		fmt.Sprintf("DDoS sketch scan %s (%s): pkts=%d HLL_IPs=%d mem_saved=%.1f%%",
			rec.WindowLabel, rec.Verdict, rec.TotalPacketsIngested, rec.HLLDistinctSourceIPs, rec.MemorySavingsPct))
	return rec, nil
}

// ListOrgSketchDDoSTelemetry returns streaming DDoS sketch telemetry records ordered newest-first.
func (s *Service) ListOrgSketchDDoSTelemetry(ctx context.Context, actor *domain.User, orgID string) ([]domain.SketchDDoSTelemetryRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "sketch_ddos.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.SketchDDoSTelemetryRecord](ctx, s.Core.DB, domain.TableSketchDDoSTelemetry, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].EvaluatedAt.After(items[j].EvaluatedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 4: Datalog / Semi-Naive Deductive Authorization & Provenance Engine (/organizations)
// ============================================================================

// RunDatalogAuthzInput configures a Stratified Semi-Naive Datalog authorization + N[X] provenance proof.
type RunDatalogAuthzInput struct {
	OrgID       string `json:"org_id"`
	PolicyLabel string `json:"policy_label"`
	Preset      string `json:"preset"`
	Principal   string `json:"principal,omitempty"`
	Action      string `json:"action,omitempty"`
	Resource    string `json:"resource,omitempty"`
}

// RunOrgDatalogAuthzProvenance evaluates stratified semi-naive Datalog authorization, Magic-Sets adornments,
// N[X] provenance polynomials, and Berge minimal revocation cut-sets.
func (s *Service) RunOrgDatalogAuthzProvenance(ctx context.Context, actor *domain.User, in RunDatalogAuthzInput) (domain.DatalogAuthzProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "datalog_authz.prove")
	if err != nil {
		return domain.DatalogAuthzProofRecord{}, err
	}

	rep, err := datalog.EvaluateDeductiveAuthzProvenance(datalog.DeductiveAuthzSpec{
		PolicyLabel: strings.TrimSpace(in.PolicyLabel),
		Preset:      strings.TrimSpace(in.Preset),
		Principal:   strings.TrimSpace(in.Principal),
		Action:      strings.TrimSpace(in.Action),
		Resource:    strings.TrimSpace(in.Resource),
	})
	if err != nil {
		return domain.DatalogAuthzProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	witnessStrs := make([]string, len(rep.MinimalWitnessSets))
	for i, ws := range rep.MinimalWitnessSets {
		witnessStrs[i] = "{" + strings.Join(ws, " & ") + "}"
	}
	cutStrs := make([]string, len(rep.MinimalRevocationCuts))
	for i, cut := range rep.MinimalRevocationCuts {
		cutStrs[i] = "revoke(" + strings.Join(cut, " + ") + ")"
	}
	lineage := make([]domain.DatalogLineageItem, len(rep.TaggedEDBLineage))
	for i, l := range rep.TaggedEDBLineage {
		lineage[i] = domain.DatalogLineageItem{
			Tag:      l.Tag,
			FactAtom: l.FactAtom,
		}
	}

	rec := domain.DatalogAuthzProofRecord{
		EvaluationID:            rep.EvaluationID + "_" + genID("dl")[3:9],
		OrgID:                   org.OrgID,
		PolicyLabel:             rep.PolicyLabel,
		Preset:                  rep.Preset,
		Principal:               rep.Principal,
		Action:                  rep.Action,
		Resource:                rep.Resource,
		QueryGoal:               rep.QueryGoal,
		Authorized:              rep.Authorized,
		StrataCount:             rep.StrataCount,
		FixpointIterations:      rep.FixpointIterations,
		BaseEDBFacts:            rep.BaseEDBFacts,
		DerivedIDBFacts:         rep.DerivedIDBFacts,
		DifferentialJoinSteps:   rep.DifferentialJoinSteps,
		MagicAdornedGoal:        rep.MagicAdornedGoal,
		MagicPredicatesCount:    rep.MagicPredicatesCount,
		ProvenancePolynomial:    rep.ProvenancePolynomial,
		MinimalWitnessSets:      witnessStrs,
		MinimalRevocationCuts:   cutStrs,
		TaggedEDBLineage:        lineage,
		BlockingNegationReasons: rep.BlockingNegationReasons,
		Verdict:                 rep.Verdict,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		EvaluatedBy:             actor.Email,
		EvaluatedAt:             time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.DatalogAuthzProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableDatalogAuthzProofs, rec.EvaluationID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.DatalogAuthzProofRecord{}, err
	}

	outcome := "allow"
	if !rec.Authorized {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "datalog_authz", rec.EvaluationID, "datalog_authz.prove", outcome,
		fmt.Sprintf("Datalog deductive authz %s -> %s (N[X]=%s, cuts=%d)",
			rec.QueryGoal, rec.Verdict, rec.ProvenancePolynomial, len(rec.MinimalRevocationCuts)))
	return rec, nil
}

// ListOrgDatalogAuthzProofs returns Stratified Datalog authorization provenance proofs ordered newest-first.
func (s *Service) ListOrgDatalogAuthzProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.DatalogAuthzProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "datalog_authz.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.DatalogAuthzProofRecord](ctx, s.Core.DB, domain.TableDatalogAuthzProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].EvaluatedAt.After(items[j].EvaluatedAt)
	})
	return items, nil
}
