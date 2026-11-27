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
	"github.com/ericsonweah/rawgo/primitives/hjireach"
	"github.com/ericsonweah/rawgo/primitives/relalg"
	"github.com/ericsonweah/rawgo/primitives/roughpath"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/vcgmech"
)

// ============================================================================
// Pillar 1: Relational Algebra Chase & Conjunctive-Query Certifier (/projects)
// ============================================================================

// RunRelAlgVerifyInput configures a Chase & Chandra-Merlin equivalence verification.
type RunRelAlgVerifyInput struct {
	OrgID      string `json:"org_id"`
	PolicyName string `json:"policy_name"`
	Preset     string `json:"preset"`
}

// RunOrgRelAlgVerify runs Chase + Chandra-Merlin bidirectional containment verification.
func (s *Service) RunOrgRelAlgVerify(ctx context.Context, actor *domain.User, in RunRelAlgVerifyInput) (domain.RelAlgProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "relalg.verify")
	if err != nil {
		return domain.RelAlgProofRecord{}, err
	}

	spec := relalg.PresetRewriteSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PolicyName))
	rep, err := relalg.VerifyConjunctiveEquivalence(spec)
	if err != nil {
		return domain.RelAlgProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	witnesses := make([]domain.RelAlgWitnessItem, len(rep.WitnessMappings))
	for i, w := range rep.WitnessMappings {
		witnesses[i] = domain.RelAlgWitnessItem{
			Direction:  w.Direction,
			SourceVar:  w.SourceVar,
			TargetTerm: w.TargetTerm,
			TargetAtom: w.TargetAtom,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.RelAlgProofRecord{
		ProofID:                 rep.ProofID + "_" + genID("ra")[3:9],
		OrgID:                   org.OrgID,
		PolicyName:              rep.PolicyName,
		Preset:                  rep.Preset,
		LegacyQueryFormula:      rep.LegacyQueryFormula,
		RewrittenQueryFormula:   rep.RewrittenQueryFormula,
		LegacyContainedInNew:    rep.LegacyContainedInNew,
		NewContainedInLegacy:    rep.NewContainedInLegacy,
		ChaseStepsApplied:       rep.ChaseStepsApplied,
		CanonicalAtomsLegacy:    rep.CanonicalAtomsLegacy,
		CanonicalAtomsRewritten: rep.CanonicalAtomsRewritten,
		LegacyJoinComponents:    rep.LegacyJoinComponents,
		RewrittenJoinComponents: rep.RewrittenJoinComponents,
		EquivalenceScorePct:     rep.EquivalenceScorePct,
		Diagnostic:              rep.Diagnostic,
		WitnessMappings:         witnesses,
		Verdict:                 rep.Verdict,
		GatePassed:              rep.GatePassed,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		VerifiedBy:              actor.Email,
		VerifiedAt:              time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.RelAlgProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableRelAlgProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.RelAlgProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GatePassed {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "relalg_proof", rec.ProofID, "relalg.verify", outcome,
		fmt.Sprintf("RelAlg Chase %s on %s: Q1<=Q2=%v Q2<=Q1=%v steps=%d", rec.Verdict, rec.PolicyName, rec.LegacyContainedInNew, rec.NewContainedInLegacy, rec.ChaseStepsApplied))
	return rec, nil
}

// ListOrgRelAlgProofs returns Chase & Conjunctive-Query Equivalence proofs newest-first.
func (s *Service) ListOrgRelAlgProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.RelAlgProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "relalg.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.RelAlgProofRecord](ctx, s.Core.DB, domain.TableRelAlgProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].VerifiedAt.After(items[j].VerifiedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 2: HJI Differential-Game Reachability Tube (/deployments + HostAgent)
// ============================================================================

// RunHJIReachVerifyInput configures an HJI differential-game reachability check.
type RunHJIReachVerifyInput struct {
	OrgID             string  `json:"org_id"`
	EnvID             string  `json:"env_id,omitempty"`
	ServerID          string  `json:"server_id,omitempty"`
	PolicyName        string  `json:"policy_name"`
	Preset            string  `json:"preset"`
	AdversaryDisturbD float64 `json:"adversary_disturb_d,omitempty"`
}

// RunOrgHJIReachVerify solves the backward HJI PDE co-verified with HostAgent.
func (s *Service) RunOrgHJIReachVerify(ctx context.Context, actor *domain.User, in RunHJIReachVerifyInput) (domain.HJIReachProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "hjireach.verify")
	if err != nil {
		return domain.HJIReachProofRecord{}, err
	}

	spec := hjireach.PresetHostHJISpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PolicyName), in.AdversaryDisturbD)
	var rep *hjireach.HostHJIReport
	hostVerified := false
	serverID := strings.TrimSpace(in.ServerID)
	envID := strings.TrimSpace(in.EnvID)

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
	if targetSrv == nil && envID != "" {
		envs := queryByOrg[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, org.OrgID)
		for _, e := range envs {
			if e.EnvID == envID && e.ServerID != "" {
				servers := queryByOrg[domain.Server](ctx, s.Core.DB, domain.TableServers, org.OrgID)
				for i := range servers {
					if servers[i].ServerID == e.ServerID {
						targetSrv = &servers[i]
						break
					}
				}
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
			var hResp agent.VerifyHostHJIReachabilityResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "VerifyHostHJIReachability", agent.VerifyHostHJIReachabilityReq{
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
		localRep, hErr := hjireach.VerifyHostHJIReachability(spec)
		if hErr != nil {
			return domain.HJIReachProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, hErr)
		}
		rep = localRep
	}

	slices := make([]domain.HJIReachSliceItem, len(rep.TubeSlices))
	for i, sl := range rep.TubeSlices {
		slices[i] = domain.HJIReachSliceItem{
			TimeRemainingSec: sl.TimeRemainingSec,
			ValueAtInitial:   sl.ValueAtInitial,
			SafeGridPct:      sl.SafeGridPct,
			MinValueDomain:   sl.MinValueDomain,
			MaxValueDomain:   sl.MaxValueDomain,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.HJIReachProofRecord{
		ProofID:                 rep.ProofID + "_" + genID("hj")[3:9],
		OrgID:                   org.OrgID,
		EnvID:                   envID,
		ServerID:                serverID,
		PolicyName:              rep.PolicyName,
		Preset:                  rep.Preset,
		GridResolution:          rep.GridResolution,
		PDEStepsExecuted:        rep.PDEStepsExecuted,
		CFLNumber:               rep.CFLNumber,
		AdversaryDisturbD:       spec.AdversaryDisturbD,
		TerminalMarginL0:        rep.TerminalMarginL0,
		BackwardTubeValueV0:     rep.BackwardTubeValueV0,
		SafeTubeCoveragePct:     rep.SafeTubeCoveragePct,
		OptimalDefenderControlQ: rep.OptimalDefenderControlQ,
		OptimalDefenderControlE: rep.OptimalDefenderControlE,
		WorstAdversaryDisturbQ:  rep.WorstAdversaryDisturbQ,
		WorstAdversaryDisturbE:  rep.WorstAdversaryDisturbE,
		DefenderAuthorityRatio:  rep.DefenderAuthorityRatio,
		SafetyScorePct:          rep.SafetyScorePct,
		HostAgentVerified:       hostVerified,
		TubeSlices:              slices,
		Diagnostic:              rep.Diagnostic,
		Verdict:                 rep.Verdict,
		GateAllowed:             rep.GateAllowed,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		VerifiedBy:              actor.Email,
		VerifiedAt:              time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.HJIReachProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableHJIReachProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"env_id":      rec.EnvID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.HJIReachProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateAllowed {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "hjireach_proof", rec.ProofID, "hjireach.verify", outcome,
		fmt.Sprintf("HJI Reachability %s on %s: V0=%.4f safe=%.1f%% host_agent=%v", rec.Verdict, rec.PolicyName, rec.BackwardTubeValueV0, rec.SafeTubeCoveragePct, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgHJIReachProofs returns HJI Reachability safety-tube proofs newest-first.
func (s *Service) ListOrgHJIReachProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.HJIReachProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "hjireach.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.HJIReachProofRecord](ctx, s.Core.DB, domain.TableHJIReachProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].VerifiedAt.After(items[j].VerifiedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 3: Rough-Path Chen Signature & Lévy-Area Verifier (/observability)
// ============================================================================

// RunRoughPathScanInput configures a Rough-Path signature telemetry scan.
type RunRoughPathScanInput struct {
	OrgID          string  `json:"org_id"`
	StreamLabel    string  `json:"stream_label"`
	Preset         string  `json:"preset"`
	RegimeBreakCap float64 `json:"regime_break_cap,omitempty"`
}

// RunOrgRoughPathScan executes Level-3 Chen path signature & Lévy-area analysis.
func (s *Service) RunOrgRoughPathScan(ctx context.Context, actor *domain.User, in RunRoughPathScanInput) (domain.RoughPathScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "roughpath.scan")
	if err != nil {
		return domain.RoughPathScanRecord{}, err
	}

	spec := roughpath.PresetSignatureSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.StreamLabel), in.RegimeBreakCap)
	rep, err := roughpath.VerifyRoughPathSignature(spec)
	if err != nil {
		return domain.RoughPathScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	terms := make([]domain.RoughPathTermItem, len(rep.KeyTerms))
	for i, t := range rep.KeyTerms {
		terms[i] = domain.RoughPathTermItem{
			MultiIndex:     t.MultiIndex,
			ChannelMeaning: t.ChannelMeaning,
			ReferenceVal:   t.ReferenceVal,
			ObservedVal:    t.ObservedVal,
			DeltaVal:       t.DeltaVal,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.RoughPathScanRecord{
		ScanID:                  rep.ScanID + "_" + genID("rp")[3:9],
		OrgID:                   org.OrgID,
		StreamLabel:             rep.StreamLabel,
		Preset:                  rep.Preset,
		SampleCount:             rep.SampleCount,
		TruncationDepth:         rep.TruncationDepth,
		RegimeBreakCap:          spec.RegimeBreakCap,
		TimeWarpInvarianceResid: rep.TimeWarpInvarianceResid,
		LevyAreaLatQueue:        rep.LevyAreaLatQueue,
		LevyAreaQueueErr:        rep.LevyAreaQueueErr,
		LevyAreaLatErr:          rep.LevyAreaLatErr,
		MaxLevyAreaDrift:        rep.MaxLevyAreaDrift,
		LogSignatureL2Distance:  rep.LogSignatureL2Distance,
		Level3TensorNorm:        rep.Level3TensorNorm,
		StationarityScorePct:    rep.StationarityScorePct,
		KeyTerms:                terms,
		Diagnostic:              rep.Diagnostic,
		Verdict:                 rep.Verdict,
		GateHealthy:             rep.GateHealthy,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		AnalyzedBy:              actor.Email,
		AnalyzedAt:              time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.RoughPathScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableRoughPathScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.RoughPathScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateHealthy {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "roughpath_scan", rec.ScanID, "roughpath.scan", outcome,
		fmt.Sprintf("RoughPath Signature %s on %s: log_dist=%.4f max_levy=%.4f warp_resid=%.2e", rec.Verdict, rec.StreamLabel, rec.LogSignatureL2Distance, rec.MaxLevyAreaDrift, rec.TimeWarpInvarianceResid))
	return rec, nil
}

// ListOrgRoughPathScans returns Rough-Path signature anomaly scans newest-first.
func (s *Service) ListOrgRoughPathScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.RoughPathScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "roughpath.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.RoughPathScanRecord](ctx, s.Core.DB, domain.TableRoughPathScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].AnalyzedAt.After(items[j].AnalyzedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 4: VCG / Groves-Clarke Cloud Capacity Mechanism Verifier (/billing)
// ============================================================================

// RunVCGMechClearInput configures a VCG combinatorial burst capacity clearing audit.
type RunVCGMechClearInput struct {
	OrgID        string `json:"org_id"`
	ClearingName string `json:"clearing_name"`
	Preset       string `json:"preset"`
}

// RunOrgVCGMechClear executes exact 0/1 welfare maximization, Clarke pivot taxes & DSIC audit.
func (s *Service) RunOrgVCGMechClear(ctx context.Context, actor *domain.User, in RunVCGMechClearInput) (domain.VCGMechClearingRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "vcgmech.clear")
	if err != nil {
		return domain.VCGMechClearingRecord{}, err
	}

	spec := vcgmech.PresetClearingSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ClearingName))
	rep, err := vcgmech.ClearVCGMechanism(spec)
	if err != nil {
		return domain.VCGMechClearingRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	allocs := make([]domain.VCGAllocationItem, len(rep.Allocations))
	for i, a := range rep.Allocations {
		allocs[i] = domain.VCGAllocationItem{
			TenantID:            a.TenantID,
			DemandUnits:         a.DemandUnits,
			ValuationCents:      a.ValuationCents,
			Allocated:           a.Allocated,
			WelfareWithoutCents: a.WelfareWithoutCents,
			ClarkePivotTaxCents: a.ClarkePivotTaxCents,
			NetUtilityCents:     a.NetUtilityCents,
			MaxShadeGainCents:   a.MaxShadeGainCents,
			TruthfulOptimal:     a.TruthfulOptimal,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.VCGMechClearingRecord{
		ClearingID:            rep.ClearingID + "_" + genID("vg")[3:9],
		OrgID:                 org.OrgID,
		ClearingName:          rep.ClearingName,
		Preset:                rep.Preset,
		PricingRule:           rep.PricingRule,
		TotalCapacityUnits:    rep.TotalCapacityUnits,
		AllocatedUnits:        rep.AllocatedUnits,
		WinnersCount:          rep.WinnersCount,
		SocialWelfareCents:    rep.SocialWelfareCents,
		TotalRevenueCents:     rep.TotalRevenueCents,
		TotalReserveCostCents: rep.TotalReserveCostCents,
		NetSurplusCents:       rep.NetSurplusCents,
		MaxDeviationGainCents: rep.MaxDeviationGainCents,
		DeviationWitness:      rep.DeviationWitness,
		DSICVerified:          rep.DSICVerified,
		IRVerified:            rep.IRVerified,
		BudgetFeasible:        rep.BudgetFeasible,
		MechanismScorePct:     rep.MechanismScorePct,
		Allocations:           allocs,
		Diagnostic:            rep.Diagnostic,
		Verdict:               rep.Verdict,
		GatePassed:            rep.GatePassed,
		ProofDigestSHA256:     rep.ProofDigestSHA256,
		ProofHeadHex:          headHex,
		ProofTailHex:          tailHex,
		ClearedBy:             actor.Email,
		ClearedAt:             time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.VCGMechClearingRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableVCGMechClearings, rec.ClearingID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.VCGMechClearingRecord{}, err
	}

	outcome := "allow"
	if !rec.GatePassed {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "vcgmech_clearing", rec.ClearingID, "vcgmech.clear", outcome,
		fmt.Sprintf("VCG Mechanism %s on %s: winners=%d rev=%dc res=%dc dsic=%v", rec.Verdict, rec.ClearingName, rec.WinnersCount, rec.TotalRevenueCents, rec.TotalReserveCostCents, rec.DSICVerified))
	return rec, nil
}

// ListOrgVCGMechClearings returns VCG / Clarke pivot clearing records newest-first.
func (s *Service) ListOrgVCGMechClearings(ctx context.Context, actor *domain.User, orgID string) ([]domain.VCGMechClearingRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "vcgmech.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.VCGMechClearingRecord](ctx, s.Core.DB, domain.TableVCGMechClearings, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].ClearedAt.After(items[j].ClearedAt)
	})
	return items, nil
}
