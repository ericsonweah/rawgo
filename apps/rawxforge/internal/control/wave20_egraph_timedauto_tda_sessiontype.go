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
	"github.com/ericsonweah/rawgo/primitives/egraph"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/sessiontype"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/tda"
	"github.com/ericsonweah/rawgo/primitives/timedauto"
)

func splitDigestHeadTail(digest string) (string, string) {
	d := strings.TrimSpace(digest)
	if len(d) <= 10 {
		return d, ""
	}
	return d[:len(d)-8], d[len(d)-8:]
}

// ============================================================================
// Pillar 1: Equality Saturation / E-Graph Query & Routing Rule Optimizer (/networking)
// ============================================================================

// RunEGraphRoutingOptimizeInput configures E-Graph congruence-closure routing & WAF optimization.
type RunEGraphRoutingOptimizeInput struct {
	OrgID     string `json:"org_id"`
	EnvID     string `json:"env_id,omitempty"`
	PlanName  string `json:"plan_name"`
	Preset    string `json:"preset"`
	InputExpr string `json:"input_expr,omitempty"`
	MaxIters  int    `json:"max_iters,omitempty"`
	NodeLimit int    `json:"node_limit,omitempty"`
}

// RunOrgEGraphRoutingOptimize runs Equality Saturation over edge routing and WAF filter trees.
func (s *Service) RunOrgEGraphRoutingOptimize(ctx context.Context, actor *domain.User, in RunEGraphRoutingOptimizeInput) (domain.EGraphRoutingPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "egraph_routing.optimize")
	if err != nil {
		return domain.EGraphRoutingPlanRecord{}, err
	}

	rep, err := egraph.OptimizeEdgeRoutingAndWAFPlan(egraph.EdgeRoutingOptimizerSpec{
		PlanName:  strings.TrimSpace(in.PlanName),
		Preset:    strings.TrimSpace(in.Preset),
		InputExpr: strings.TrimSpace(in.InputExpr),
		MaxIters:  in.MaxIters,
		NodeLimit: in.NodeLimit,
	})
	if err != nil {
		return domain.EGraphRoutingPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	rules := make([]domain.EGraphRewriteRuleItem, len(rep.RewriteRulesLoaded))
	for i, r := range rep.RewriteRulesLoaded {
		rules[i] = domain.EGraphRewriteRuleItem{
			RuleName: r.RuleName,
			LHS:      r.LHS,
			RHS:      r.RHS,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.EGraphRoutingPlanRecord{
		PlanID:               rep.OptimizationID + "_" + genID("eg")[3:9],
		OrgID:                org.OrgID,
		EnvID:                strings.TrimSpace(in.EnvID),
		PlanName:             rep.PlanName,
		Preset:               rep.Preset,
		OriginalExpr:         rep.OriginalExpr,
		OptimizedExpr:        rep.OptimizedExpr,
		OriginalCostUS:       rep.OriginalCostUS,
		OptimizedCostUS:      rep.OptimizedCostUS,
		LatencyReductionPct:  rep.LatencyReductionPct,
		LatencyReductionInt:  rep.LatencyReductionInt,
		SaturationIterations: rep.SaturationIterations,
		SaturatedFixpoint:    rep.SaturatedFixpoint,
		EClassesCount:        rep.EClassesCount,
		ENodesCount:          rep.ENodesCount,
		EquivalenceVerified:  rep.EquivalenceVerified,
		RewriteRulesLoaded:   rules,
		Verdict:              rep.Verdict,
		ProofDigestSHA256:    rep.ProofDigestSHA256,
		ProofHeadHex:         headHex,
		ProofTailHex:         tailHex,
		OptimizedBy:          actor.Email,
		OptimizedAt:          time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.EGraphRoutingPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableEGraphRoutingPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"env_id":      rec.EnvID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.EGraphRoutingPlanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "egraph_plan", rec.PlanID, "egraph_routing.optimize", "allow",
		fmt.Sprintf("e-graph equality saturation %s on %s: %.1fus -> %.1fus (-%.1f%%)", rec.Verdict, rec.PlanName, rec.OriginalCostUS, rec.OptimizedCostUS, rec.LatencyReductionPct))
	return rec, nil
}

// ListOrgEGraphRoutingPlans returns E-Graph routing optimization plans ordered newest-first.
func (s *Service) ListOrgEGraphRoutingPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.EGraphRoutingPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "egraph_routing.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.EGraphRoutingPlanRecord](ctx, s.Core.DB, domain.TableEGraphRoutingPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].OptimizedAt.After(items[j].OptimizedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 2: Timed Automata (DBM Clock Zones) SLA & Lease Protocol Verifier (/projects)
// ============================================================================

// RunTimedAutoLeaseInput configures an Alur-Dill Timed Automaton DBM clock-zone safety verification.
type RunTimedAutoLeaseInput struct {
	OrgID                 string `json:"org_id"`
	ProjectID             string `json:"project_id,omitempty"`
	ProtocolName          string `json:"protocol_name"`
	Preset                string `json:"preset"`
	HeartbeatIntervalMS   int    `json:"heartbeat_interval_ms,omitempty"`
	LeaderLeaseTTLMS      int    `json:"leader_lease_ttl_ms,omitempty"`
	StandbyPromoteGuardMS int    `json:"standby_promote_guard_ms,omitempty"`
	MaxClockSkewMS        int    `json:"max_clock_skew_ms,omitempty"`
	InjectClockSkewDrill  bool   `json:"inject_clock_skew_drill,omitempty"`
}

// RunOrgTimedAutoLeaseVerify runs DBM ExtraLU+ clock-zone safety verification co-checked with HostAgent.
func (s *Service) RunOrgTimedAutoLeaseVerify(ctx context.Context, actor *domain.User, in RunTimedAutoLeaseInput) (domain.TimedAutoLeaseCertRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "timedauto_lease.verify")
	if err != nil {
		return domain.TimedAutoLeaseCertRecord{}, err
	}

	preset := strings.TrimSpace(in.Preset)
	if in.InjectClockSkewDrill && (preset == "" || preset == "fenced_grace_disjoint_lease") {
		preset = "premature_failover_clock_skew_overlap"
	}

	spec := timedauto.LeaseFencingProtocolSpec{
		ProtocolName:          strings.TrimSpace(in.ProtocolName),
		Preset:                preset,
		HeartbeatIntervalMS:   in.HeartbeatIntervalMS,
		LeaderLeaseTTLMS:      in.LeaderLeaseTTLMS,
		StandbyPromoteGuardMS: in.StandbyPromoteGuardMS,
		MaxClockSkewMS:        in.MaxClockSkewMS,
	}

	var rep *timedauto.LeaseFencingVerificationReport
	hostVerified := false
	hostObserved := ""
	if srv := s.findFirstOnlineOrgServer(ctx, org.OrgID); srv != nil {
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, *srv); dErr == nil {
			var hResp agent.VerifyHostTimedLeaseAutomatonResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "VerifyHostTimedLeaseAutomaton", agent.VerifyHostTimedLeaseAutomatonReq{
				Spec: spec,
			}, &hResp, rpc.CallOptions{Version: agent.AgentContractV2})
			_ = cli.Close()
			if rErr == nil && hResp.Report.CertID != "" {
				rep = &hResp.Report
				hostVerified = true
				hostObserved = fmt.Sprintf("host=%s supervised_procs=%d", hResp.HostID, hResp.SupervisedProcs)
			}
		}
	}
	if rep == nil {
		localRep, tErr := timedauto.VerifyLeaseAndFencingTimers(spec)
		if tErr != nil {
			return domain.TimedAutoLeaseCertRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, tErr)
		}
		rep = localRep
	}

	steps := make([]domain.TimedAutoWitnessStepItem, len(rep.WitnessSteps))
	for i, ws := range rep.WitnessSteps {
		steps[i] = domain.TimedAutoWitnessStepItem{
			StepIndex:     ws.StepIndex,
			Location:      ws.Location,
			DelayMS:       ws.DelayMS,
			DelayRational: ws.DelayRational,
			Action:        ws.Action,
			NextLocation:  ws.NextLocation,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.TimedAutoLeaseCertRecord{
		CertID:                rep.CertID + "_" + genID("ta")[3:9],
		OrgID:                 org.OrgID,
		ProjectID:             strings.TrimSpace(in.ProjectID),
		ProtocolName:          rep.ProtocolName,
		Preset:                rep.Preset,
		HeartbeatIntervalMS:   rep.HeartbeatIntervalMS,
		LeaderLeaseTTLMS:      rep.LeaderLeaseTTLMS,
		EffectivePromoteMinMS: rep.EffectivePromoteMinMS,
		MaxClockSkewMS:        rep.MaxClockSkewMS,
		ExploredClockZones:    rep.ExploredClockZones,
		ReachableLocations:    rep.ReachableLocations,
		ExtrapolationUsed:     rep.ExtrapolationUsed,
		SplitBrainFree:        rep.SplitBrainFree,
		TraceReplayVerified:   rep.TraceReplayVerified,
		ReachedUnsafeLocation: rep.ReachedUnsafeLocation,
		TotalWitnessMS:        rep.TotalWitnessMS,
		WitnessSteps:          steps,
		HostAgentVerified:     hostVerified,
		HostAgentObserved:     hostObserved,
		Verdict:               rep.Verdict,
		GateAllowed:           rep.GateAllowed,
		ProofDigestSHA256:     rep.ProofDigestSHA256,
		ProofHeadHex:          headHex,
		ProofTailHex:          tailHex,
		VerifiedBy:            actor.Email,
		VerifiedAt:            time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.TimedAutoLeaseCertRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableTimedAutoLeaseCerts, rec.CertID, map[string]string{
			"org_id":      rec.OrgID,
			"project_id":  rec.ProjectID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.TimedAutoLeaseCertRecord{}, err
	}

	outcome := "allow"
	if !rec.GateAllowed {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "timedauto_cert", rec.CertID, "timedauto_lease.verify", outcome,
		fmt.Sprintf("timed automaton DBM %s on %s: zones=%d split_brain_free=%v", rec.Verdict, rec.ProtocolName, rec.ExploredClockZones, rec.SplitBrainFree))
	return rec, nil
}

// ListOrgTimedAutoLeaseCerts returns Timed Automaton lease certificates ordered newest-first.
func (s *Service) ListOrgTimedAutoLeaseCerts(ctx context.Context, actor *domain.User, orgID string) ([]domain.TimedAutoLeaseCertRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "timedauto_lease.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.TimedAutoLeaseCertRecord](ctx, s.Core.DB, domain.TableTimedAutoLeaseCerts, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].VerifiedAt.After(items[j].VerifiedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 3: Topological Data Analysis / Persistent Homology Anomaly Detector (/observability)
// ============================================================================

// RunTDAPhaseAnomalyInput configures Vietoris-Rips persistent homology (H0/H1) phase-shift detection.
type RunTDAPhaseAnomalyInput struct {
	OrgID               string  `json:"org_id"`
	WindowLabel         string  `json:"window_label"`
	Preset              string  `json:"preset"`
	MaxFiltrationRadius float64 `json:"max_filtration_radius,omitempty"`
	H1LifetimeThreshold float64 `json:"h1_lifetime_threshold,omitempty"`
	BottleneckThreshold float64 `json:"bottleneck_threshold,omitempty"`
}

// RunOrgTDAPhaseAnomalyDetect computes Vietoris-Rips persistent homology, Bottleneck distance, and Landscape L2 drift.
func (s *Service) RunOrgTDAPhaseAnomalyDetect(ctx context.Context, actor *domain.User, in RunTDAPhaseAnomalyInput) (domain.TDAPhaseAnomalyRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "tda_homology.detect")
	if err != nil {
		return domain.TDAPhaseAnomalyRecord{}, err
	}

	rep, err := tda.DetectMetricPhaseShiftTDA(tda.TopologicalAnomalySpec{
		WindowLabel:         strings.TrimSpace(in.WindowLabel),
		Preset:              strings.TrimSpace(in.Preset),
		MaxFiltrationRadius: in.MaxFiltrationRadius,
		H1LifetimeThreshold: in.H1LifetimeThreshold,
		BottleneckThreshold: in.BottleneckThreshold,
	})
	if err != nil {
		return domain.TDAPhaseAnomalyRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	feats := make([]domain.TDAPersistenceFeatureItem, len(rep.TopFeatures))
	for i, f := range rep.TopFeatures {
		feats[i] = domain.TDAPersistenceFeatureItem{
			Dimension:   f.Dimension,
			Birth:       f.Birth,
			Death:       f.Death,
			Persistence: f.Persistence,
			IsInfinite:  f.IsInfinite,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.DigestSHA256)

	rec := domain.TDAPhaseAnomalyRecord{
		DetectionID:             rep.DetectionID + "_" + genID("td")[3:9],
		OrgID:                   org.OrgID,
		WindowLabel:             rep.WindowLabel,
		Preset:                  rep.Preset,
		PointCount:              rep.PointCount,
		SimplexCount:            rep.SimplexCount,
		BaselineMeanNorm:        rep.BaselineMeanNorm,
		CandidateMeanNorm:       rep.CandidateMeanNorm,
		MarginalThresholdMissed: rep.MarginalThresholdMissed,
		MaxH1LoopLifetime:       rep.MaxH1LoopLifetime,
		EntropyH0:               rep.EntropyH0,
		EntropyH1:               rep.EntropyH1,
		BottleneckDistanceH0:    rep.BottleneckDistanceH0,
		BottleneckDistanceH1:    rep.BottleneckDistanceH1,
		LandscapeL2DriftH1:      rep.LandscapeL2DriftH1,
		Betti0AtMid:             rep.Betti0AtMid,
		Betti1AtMid:             rep.Betti1AtMid,
		StabilityScorePct:       rep.StabilityScorePct,
		AnomalyDetected:         rep.AnomalyDetected,
		TopFeatures:             feats,
		Verdict:                 rep.Verdict,
		DigestSHA256:            rep.DigestSHA256,
		DigestHeadHex:           headHex,
		DigestTailHex:           tailHex,
		EvaluatedBy:             actor.Email,
		EvaluatedAt:             time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.TDAPhaseAnomalyRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableTDAPhaseAnomalies, rec.DetectionID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.TDAPhaseAnomalyRecord{}, err
	}

	outcome := "allow"
	if rec.AnomalyDetected {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "tda_anomaly", rec.DetectionID, "tda_homology.detect", outcome,
		fmt.Sprintf("vietoris-rips TDA %s on %s: H1_max=%.3f dB(H1)=%.3f L2_drift=%.3f", rec.Verdict, rec.WindowLabel, rec.MaxH1LoopLifetime, rec.BottleneckDistanceH1, rec.LandscapeL2DriftH1))
	return rec, nil
}

// ListOrgTDAPhaseAnomalies returns Vietoris-Rips persistent homology scans ordered newest-first.
func (s *Service) ListOrgTDAPhaseAnomalies(ctx context.Context, actor *domain.User, orgID string) ([]domain.TDAPhaseAnomalyRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "tda_homology.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.TDAPhaseAnomalyRecord](ctx, s.Core.DB, domain.TableTDAPhaseAnomalies, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].EvaluatedAt.After(items[j].EvaluatedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 4: Session Types / Multiparty Protocol Fidelity Checker (/deployments)
// ============================================================================

// RunSessionProtocolCheckInput configures Honda-Yoshida-Carbone multiparty session fidelity & linear logic checks.
type RunSessionProtocolCheckInput struct {
	OrgID                   string `json:"org_id"`
	EnvID                   string `json:"env_id,omitempty"`
	ProtocolName            string `json:"protocol_name"`
	Preset                  string `json:"preset"`
	InjectBranchDesyncDrill bool   `json:"inject_branch_desync_drill,omitempty"`
}

// RunOrgSessionProtocolCheck verifies multiparty cutover session fidelity and single-use linear fencing tokens.
func (s *Service) RunOrgSessionProtocolCheck(ctx context.Context, actor *domain.User, in RunSessionProtocolCheckInput) (domain.SessionProtocolCheckRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "session_fidelity.verify")
	if err != nil {
		return domain.SessionProtocolCheckRecord{}, err
	}

	preset := strings.TrimSpace(in.Preset)
	if in.InjectBranchDesyncDrill && (preset == "" || preset == "well_typed_three_party_cutover") {
		preset = "unhandled_rollback_branch_desync"
	}

	spec := sessiontype.CutoverProtocolSpec{
		ProtocolName: strings.TrimSpace(in.ProtocolName),
		Preset:       preset,
	}

	var rep *sessiontype.CutoverProtocolFidelityReport
	hostVerified := false
	if srv := s.findFirstOnlineOrgServer(ctx, org.OrgID); srv != nil {
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, *srv); dErr == nil {
			var hResp agent.VerifyHostCutoverSessionFidelityResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "VerifyHostCutoverSessionFidelity", agent.VerifyHostCutoverSessionFidelityReq{
				Spec: spec,
			}, &hResp, rpc.CallOptions{Version: agent.AgentContractV2})
			_ = cli.Close()
			if rErr == nil && hResp.Report.CheckID != "" {
				rep = &hResp.Report
				hostVerified = true
			}
		}
	}
	if rep == nil {
		localRep, sErr := sessiontype.VerifyCutoverProtocolFidelity(spec)
		if sErr != nil {
			return domain.SessionProtocolCheckRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, sErr)
		}
		rep = localRep
	}

	projs := make([]domain.SessionRoleProjectionItem, len(rep.RoleProjections))
	for i, rp := range rep.RoleProjections {
		projs[i] = domain.SessionRoleProjectionItem{
			Role:           rp.Role,
			LocalSignature: rp.LocalSignature,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.SessionProtocolCheckRecord{
		CheckID:                 rep.CheckID + "_" + genID("st")[3:9],
		OrgID:                   org.OrgID,
		EnvID:                   strings.TrimSpace(in.EnvID),
		ProtocolName:            rep.ProtocolName,
		Preset:                  rep.Preset,
		Roles:                   rep.Roles,
		Projectable:             rep.Projectable,
		DeadlockFree:            rep.DeadlockFree,
		BinaryDualVerified:      rep.BinaryDualVerified,
		LinearSingleUseVerified: rep.LinearSingleUseVerified,
		LinearCloneRejected:     rep.LinearCloneRejected,
		ReachableStates:         rep.ReachableStates,
		TerminalStates:          rep.TerminalStates,
		FidelityScorePct:        rep.FidelityScorePct,
		RoleProjections:         projs,
		FailureDiagnostic:       rep.FailureDiagnostic,
		HostAgentVerified:       hostVerified,
		Verdict:                 rep.Verdict,
		GatePassed:              rep.GatePassed,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		CheckedBy:               actor.Email,
		CheckedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.SessionProtocolCheckRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSessionProtocolChecks, rec.CheckID, map[string]string{
			"org_id":      rec.OrgID,
			"env_id":      rec.EnvID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.SessionProtocolCheckRecord{}, err
	}

	outcome := "allow"
	if !rec.GatePassed {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "session_check", rec.CheckID, "session_fidelity.verify", outcome,
		fmt.Sprintf("session-type fidelity %s on %s: projectable=%v deadlock_free=%v linear_ok=%v", rec.Verdict, rec.ProtocolName, rec.Projectable, rec.DeadlockFree, rec.LinearSingleUseVerified))
	return rec, nil
}

// ListOrgSessionProtocolChecks returns Multiparty Session Type checks ordered newest-first.
func (s *Service) ListOrgSessionProtocolChecks(ctx context.Context, actor *domain.User, orgID string) ([]domain.SessionProtocolCheckRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "session_fidelity.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.SessionProtocolCheckRecord](ctx, s.Core.DB, domain.TableSessionProtocolChecks, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].CheckedAt.After(items[j].CheckedAt)
	})
	return items, nil
}
