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
	"github.com/ericsonweah/rawgo/primitives/pomdp"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/submodular"
	"github.com/ericsonweah/rawgo/primitives/wassersteindro"
	"github.com/ericsonweah/rawgo/primitives/zonotope"
)

// ============================================================================
// Pillar 1: Zonotope Minkowski Set-Propagation & Girard Reachability (/servers + HostAgent)
// ============================================================================

// RunZonotopeVerifyInput configures a 3D host CPU/DRAM/Thermal zonotope reachability check.
type RunZonotopeVerifyInput struct {
	OrgID           string `json:"org_id"`
	ServerID        string `json:"server_id,omitempty"`
	HostProfileName string `json:"host_profile_name"`
	Preset          string `json:"preset"`
}

// RunOrgZonotopeVerify propagates the Girard-reduced zonotope tube co-evaluated with HostAgent.
func (s *Service) RunOrgZonotopeVerify(ctx context.Context, actor *domain.User, in RunZonotopeVerifyInput) (domain.ZonotopeProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "zonotope.verify")
	if err != nil {
		return domain.ZonotopeProofRecord{}, err
	}

	spec := zonotope.PresetZonotopeSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.HostProfileName))
	var rep *zonotope.ZonotopeReport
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
			var hResp agent.VerifyHostZonotopeReachabilityResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "VerifyHostZonotopeReachability", agent.VerifyHostZonotopeReachabilityReq{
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
		localRep, zErr := zonotope.VerifyZonotopeReachability(spec)
		if zErr != nil {
			return domain.ZonotopeProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, zErr)
		}
		rep = localRep
	}

	steps := make([]domain.ZonotopeStepItem, len(rep.TubeSteps))
	for i, st := range rep.TubeSteps {
		steps[i] = domain.ZonotopeStepItem{
			Step:             st.Step,
			Center:           st.Center,
			GeneratorsBefore: st.GeneratorsBefore,
			GeneratorsAfter:  st.GeneratorsAfter,
			TightestGuard:    st.TightestGuard,
			SupportValue:     st.SupportValue,
			GuardMargin:      st.GuardMargin,
			GirardReduced:    st.GirardReduced,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.ZonotopeProofRecord{
		ProofID:                rep.ProofID + "_" + genID("zn")[3:9],
		OrgID:                  org.OrgID,
		ServerID:               serverID,
		HostProfileName:        rep.HostProfileName,
		Preset:                 rep.Preset,
		Dimension:              rep.Dimension,
		HorizonSteps:           rep.HorizonSteps,
		MaxAllowedGenerators:   rep.MaxAllowedGenerators,
		TotalReductionsApplied: rep.TotalReductionsApplied,
		MinSafetyMargin:        rep.MinSafetyMargin,
		WorstGuardLabel:        rep.WorstGuardLabel,
		WorstStep:              rep.WorstStep,
		PeakSupportRatioPct:    rep.PeakSupportRatioPct,
		OuterInclusionSound:    rep.OuterInclusionSound,
		AllGuardsSatisfied:     rep.AllGuardsSatisfied,
		SafetyScorePct:         rep.SafetyScorePct,
		HostAgentVerified:      hostVerified,
		Diagnostic:             rep.Diagnostic,
		TubeSteps:              steps,
		Verdict:                rep.Verdict,
		GateSafe:               rep.GateSafe,
		ProofDigestSHA256:      rep.ProofDigestSHA256,
		ProofHeadHex:           headHex,
		ProofTailHex:           tailHex,
		VerifiedBy:             actor.Email,
		VerifiedAt:             time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.ZonotopeProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableZonotopeProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.ZonotopeProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "zonotope_proof", rec.ProofID, "zonotope.verify", outcome,
		fmt.Sprintf("Zonotope Reachability %s on %s: min_margin=%+.4f (%s) host_agent=%v",
			rec.Verdict, rec.HostProfileName, rec.MinSafetyMargin, rec.WorstGuardLabel, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgZonotopeProofs returns Zonotope reachability proofs newest-first.
func (s *Service) ListOrgZonotopeProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.ZonotopeProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "zonotope.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ZonotopeProofRecord](ctx, s.Core.DB, domain.TableZonotopeProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].VerifiedAt.After(items[j].VerifiedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 2: POMDP Point-Based Belief-Simplex Canary Planner (/deployments + HostAgent)
// ============================================================================

// RunPOMDPPlanInput configures a PBVI belief-simplex canary rollout plan.
type RunPOMDPPlanInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	RolloutName string `json:"rollout_name"`
	Preset      string `json:"preset"`
}

// RunOrgPOMDPPlan solves the PBVI alpha-vector canary policy co-evaluated with HostAgent.
func (s *Service) RunOrgPOMDPPlan(ctx context.Context, actor *domain.User, in RunPOMDPPlanInput) (domain.POMDPCanaryPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "pomdp.plan")
	if err != nil {
		return domain.POMDPCanaryPlanRecord{}, err
	}

	spec := pomdp.PresetPOMDPSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.RolloutName))
	var rep *pomdp.POMDPReport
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
			var hResp agent.PlanHostPOMDPCanaryResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "PlanHostPOMDPCanary", agent.PlanHostPOMDPCanaryReq{
				Spec: spec,
			}, &hResp, rpc.CallOptions{Version: agent.AgentContractV2})
			_ = cli.Close()
			if rErr == nil && hResp.Report.PlanID != "" {
				rep = &hResp.Report
				hostVerified = true
			}
		}
	}
	if rep == nil {
		localRep, pErr := pomdp.SolvePOMDPBeliefPlan(spec)
		if pErr != nil {
			return domain.POMDPCanaryPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, pErr)
		}
		rep = localRep
	}

	traj := make([]domain.POMDPBeliefStepItem, len(rep.BeliefTrajectory))
	for i, bt := range rep.BeliefTrajectory {
		traj[i] = domain.POMDPBeliefStepItem{
			StepIndex:      bt.StepIndex,
			Observation:    bt.Observation,
			HealthyProb:    bt.HealthyProb,
			DegradedOrFail: bt.DegradedOrFail,
			EntropyBits:    bt.EntropyBits,
			BestActionNow:  bt.BestActionNow,
			BeliefVec:      bt.BeliefVec,
		}
	}
	actQs := make([]domain.POMDPActionQItem, len(rep.ActionValues))
	for i, aq := range rep.ActionValues {
		actQs[i] = domain.POMDPActionQItem{
			ActionName:     aq.ActionName,
			ExpectedValueQ: aq.ExpectedValueQ,
			IsOptimal:      aq.IsOptimal,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.POMDPCanaryPlanRecord{
		PlanID:                 rep.PlanID + "_" + genID("pm")[3:9],
		OrgID:                  org.OrgID,
		ServerID:               serverID,
		RolloutName:            rep.RolloutName,
		Preset:                 rep.Preset,
		StatesCount:            rep.StatesCount,
		BeliefPointsCount:      rep.BeliefPointsCount,
		AlphaVectorsCount:      rep.AlphaVectorsCount,
		PosteriorHealthyProb:   rep.PosteriorHealthyProb,
		PosteriorFailureRisk:   rep.PosteriorFailureRisk,
		PosteriorEntropyBits:   rep.PosteriorEntropyBits,
		OptimalAction:          rep.OptimalAction,
		OptimalExpectedValueV:  rep.OptimalExpectedValueV,
		ValueOfInformationGain: rep.ValueOfInformationGain,
		PWLCConvexityVerified:  rep.PWLCConvexityVerified,
		ConfidenceScorePct:     rep.ConfidenceScorePct,
		HostAgentVerified:      hostVerified,
		Diagnostic:             rep.Diagnostic,
		BeliefTrajectory:       traj,
		ActionValues:           actQs,
		Verdict:                rep.Verdict,
		GateAllowed:            rep.GateAllowed,
		ProofDigestSHA256:      rep.ProofDigestSHA256,
		ProofHeadHex:           headHex,
		ProofTailHex:           tailHex,
		PlannedBy:              actor.Email,
		PlannedAt:              time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.POMDPCanaryPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TablePOMDPCanaryPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.POMDPCanaryPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateAllowed {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "pomdp_plan", rec.PlanID, "pomdp.plan", outcome,
		fmt.Sprintf("POMDP Canary Plan %s on %s: act=%s P(Healthy)=%.3f V*=%.2f host_agent=%v",
			rec.Verdict, rec.RolloutName, rec.OptimalAction, rec.PosteriorHealthyProb, rec.OptimalExpectedValueV, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgPOMDPPlans returns POMDP PBVI canary rollout plans newest-first.
func (s *Service) ListOrgPOMDPPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.POMDPCanaryPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "pomdp.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.POMDPCanaryPlanRecord](ctx, s.Core.DB, domain.TablePOMDPCanaryPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].PlannedAt.After(items[j].PlannedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 3: Wasserstein Distributionally Robust Optimization Gate (/billing)
// ============================================================================

// RunWassersteinDROInput configures an Esfahani-Kuhn 1-Wasserstein ambiguity-ball optimization.
type RunWassersteinDROInput struct {
	OrgID         string `json:"org_id"`
	PortfolioName string `json:"portfolio_name"`
	Preset        string `json:"preset"`
}

// RunOrgWassersteinDRO solves the exact Kantorovich dual capacity program and audits SAA regret.
func (s *Service) RunOrgWassersteinDRO(ctx context.Context, actor *domain.User, in RunWassersteinDROInput) (domain.WassersteinDROPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleBilling, "wassersteindro.optimize")
	if err != nil {
		return domain.WassersteinDROPlanRecord{}, err
	}

	spec := wassersteindro.PresetWassersteinDROSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PortfolioName))
	rep, err := wassersteindro.OptimizeWassersteinDRO(spec)
	if err != nil {
		return domain.WassersteinDROPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	atoms := make([]domain.WassersteinDROAtomItem, len(rep.AtomAudits))
	for i, a := range rep.AtomAudits {
		atoms[i] = domain.WassersteinDROAtomItem{
			SampleIndex:        a.SampleIndex,
			EmpiricalDemand:    a.EmpiricalDemand,
			WorstCaseXiStar:    a.WorstCaseXiStar,
			EmpiricalLossCents: a.EmpiricalLossCents,
			SupremumDualCents:  a.SupremumDualCents,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.WassersteinDROPlanRecord{
		PlanID:                  rep.PlanID + "_" + genID("dr")[3:9],
		OrgID:                   org.OrgID,
		PortfolioName:           rep.PortfolioName,
		Preset:                  rep.Preset,
		SamplesCount:            rep.SamplesCount,
		WassersteinRadiusEps:    rep.WassersteinRadiusEps,
		OptimalDROReserveUnits:  rep.OptimalDROReserveUnits,
		NaiveSAAReserveUnits:    rep.NaiveSAAReserveUnits,
		OptimalLipschitzLambda:  rep.OptimalLipschitzLambda,
		WorstCaseDROCostCents:   rep.WorstCaseDROCostCents,
		EmpiricalCostAtDROCents: rep.EmpiricalCostAtDROCents,
		NaiveSAAWorstCaseCents:  rep.NaiveSAAWorstCaseCents,
		BudgetCapCents:          rep.BudgetCapCents,
		OutOfSampleRegretSaved:  rep.OutOfSampleRegretSaved,
		AmbiguityPremiumPct:     rep.AmbiguityPremiumPct,
		StrongDualityVerified:   rep.StrongDualityVerified,
		BudgetCapSatisfied:      rep.BudgetCapSatisfied,
		RobustnessScorePct:      rep.RobustnessScorePct,
		Diagnostic:              rep.Diagnostic,
		AtomAudits:              atoms,
		Verdict:                 rep.Verdict,
		GateStable:              rep.GateStable,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		OptimizedBy:             actor.Email,
		OptimizedAt:             time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.WassersteinDROPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableWassersteinDROPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.WassersteinDROPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateStable {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "wassersteindro_plan", rec.PlanID, "wassersteindro.optimize", outcome,
		fmt.Sprintf("Wasserstein DRO %s on %s: x*=%.1fu W1<=%.1f wc=$%.2f vs cap $%.2f",
			rec.Verdict, rec.PortfolioName, rec.OptimalDROReserveUnits, rec.WassersteinRadiusEps, rec.WorstCaseDROCostCents/100.0, rec.BudgetCapCents/100.0))
	return rec, nil
}

// ListOrgWassersteinDROPlans returns Wasserstein DRO capacity plans newest-first.
func (s *Service) ListOrgWassersteinDROPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.WassersteinDROPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "wassersteindro.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.WassersteinDROPlanRecord](ctx, s.Core.DB, domain.TableWassersteinDROPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].OptimizedAt.After(items[j].OptimizedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 4: Monotone Submodular Lazy-Greedy Sensor Placement (/observability)
// ============================================================================

// RunSubmodularPlaceInput configures a Minoux lazy-greedy sensor placement optimization.
type RunSubmodularPlaceInput struct {
	OrgID            string `json:"org_id"`
	MeshTopologyName string `json:"mesh_topology_name"`
	Preset           string `json:"preset"`
}

// RunOrgSubmodularPlace runs Minoux lazy-greedy sensor selection and verifies Nemhauser (1 - 1/e) bounds.
func (s *Service) RunOrgSubmodularPlace(ctx context.Context, actor *domain.User, in RunSubmodularPlaceInput) (domain.SubmodularPlacementRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "submodular.place")
	if err != nil {
		return domain.SubmodularPlacementRecord{}, err
	}

	spec := submodular.PresetSubmodularSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.MeshTopologyName))
	rep, err := submodular.OptimizeSubmodularPlacement(spec)
	if err != nil {
		return domain.SubmodularPlacementRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	probes := make([]domain.SubmodularProbeItem, len(rep.SelectedProbes))
	for i, p := range rep.SelectedProbes {
		probes[i] = domain.SubmodularProbeItem{
			Rank:               p.Rank,
			SensorName:         p.SensorName,
			MarginalGainPct:    p.MarginalGainPct,
			CumulativeCoverPct: p.CumulativeCoverPct,
			CPUOverheadPct:     p.CPUOverheadPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.SubmodularPlacementRecord{
		PlacementID:             rep.PlacementID + "_" + genID("sm")[3:9],
		OrgID:                   org.OrgID,
		MeshTopologyName:        rep.MeshTopologyName,
		Preset:                  rep.Preset,
		CandidatesCount:         rep.CandidatesCount,
		FailureModesCount:       rep.FailureModesCount,
		BudgetK:                 rep.BudgetK,
		AchievedCoveragePct:     rep.AchievedCoveragePct,
		ExactOptimalCoveragePct: rep.ExactOptimalCoveragePct,
		OnlineLeskovecUpperPct:  rep.OnlineLeskovecUpperPct,
		AchievedApproxRatio:     rep.AchievedApproxRatio,
		NemhauserGuaranteeBound: rep.NemhauserGuaranteeBound,
		TotalCurvatureC:         rep.TotalCurvatureC,
		OracleEvaluationsUsed:   rep.OracleEvaluationsUsed,
		LazyEvaluationsSkipped:  rep.LazyEvaluationsSkipped,
		TotalCPUOverheadPct:     rep.TotalCPUOverheadPct,
		SubmodularityVerified:   rep.SubmodularityVerified,
		NemhauserBoundSatisfied: rep.NemhauserBoundSatisfied,
		CoverageScorePct:        rep.CoverageScorePct,
		Diagnostic:              rep.Diagnostic,
		SelectedProbes:          probes,
		UncoveredCriticalModes:  rep.UncoveredCriticalModes,
		Verdict:                 rep.Verdict,
		GateHealthy:             rep.GateHealthy,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		PlacedBy:                actor.Email,
		PlacedAt:                time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.SubmodularPlacementRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSubmodularPlacements, rec.PlacementID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.SubmodularPlacementRecord{}, err
	}

	outcome := "allow"
	if !rec.GateHealthy {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "submodular_placement", rec.PlacementID, "submodular.place", outcome,
		fmt.Sprintf("Submodular Sensor Placement %s on %s: k=%d cov=%.1f%% ratio=%.4f skips=%d",
			rec.Verdict, rec.MeshTopologyName, rec.BudgetK, rec.AchievedCoveragePct, rec.AchievedApproxRatio, rec.LazyEvaluationsSkipped))
	return rec, nil
}

// ListOrgSubmodularPlacements returns Monotone Submodular placements newest-first.
func (s *Service) ListOrgSubmodularPlacements(ctx context.Context, actor *domain.User, orgID string) ([]domain.SubmodularPlacementRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "submodular.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.SubmodularPlacementRecord](ctx, s.Core.DB, domain.TableSubmodularPlacements, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].PlacedAt.After(items[j].PlacedAt)
	})
	return items, nil
}
