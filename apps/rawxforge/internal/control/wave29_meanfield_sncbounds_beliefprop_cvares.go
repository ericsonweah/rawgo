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
	"github.com/ericsonweah/rawgo/primitives/beliefprop"
	"github.com/ericsonweah/rawgo/primitives/cvares"
	"github.com/ericsonweah/rawgo/primitives/meanfield"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/sncbounds"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: Mean-Field Game Fokker-Planck-HJB Autoscaling Solver (/deployments + HostAgent)
// ============================================================================

// RunMeanFieldSolveInput configures a coupled backward HJB + forward Fokker-Planck fleet equilibrium solve.
type RunMeanFieldSolveInput struct {
	OrgID     string `json:"org_id"`
	ServerID  string `json:"server_id,omitempty"`
	FleetName string `json:"fleet_name"`
	Preset    string `json:"preset"`
}

// RunOrgMeanFieldSolve solves the damped Mann Mean-Field Game equilibrium co-evaluated with HostAgent.
func (s *Service) RunOrgMeanFieldSolve(ctx context.Context, actor *domain.User, in RunMeanFieldSolveInput) (domain.MeanFieldProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "meanfield.solve")
	if err != nil {
		return domain.MeanFieldProofRecord{}, err
	}

	spec := meanfield.PresetMeanFieldSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.FleetName))
	var rep *meanfield.MeanFieldReport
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
			var hResp agent.SolveHostMeanFieldEquilibriumResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "SolveHostMeanFieldEquilibrium", agent.SolveHostMeanFieldEquilibriumReq{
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
		localRep, mErr := meanfield.SolveMeanFieldEquilibrium(spec)
		if mErr != nil {
			return domain.MeanFieldProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, mErr)
		}
		rep = localRep
	}

	slices := make([]domain.MeanFieldSliceItem, len(rep.HorizonSlices))
	for i, sl := range rep.HorizonSlices {
		slices[i] = domain.MeanFieldSliceItem{
			StepIndex:         sl.StepIndex,
			MeanUtilization:   sl.MeanUtilization,
			PeakBinDensity:    sl.PeakBinDensity,
			MeanControlEffort: sl.MeanControlEffort,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.MeanFieldProofRecord{
		ProofID:                 rep.ProofID + "_" + genID("mf")[3:9],
		OrgID:                   org.OrgID,
		ServerID:                serverID,
		FleetName:               rep.FleetName,
		Preset:                  rep.Preset,
		GridBinsNx:              rep.GridBinsNx,
		TimeStepsNt:             rep.TimeStepsNt,
		FixedPointIterations:    rep.FixedPointIterations,
		FinalL1Residual:         rep.FinalL1Residual,
		MassConservationMaxErr:  rep.MassConservationMaxErr,
		TerminalMeanUtilization: rep.TerminalMeanUtilization,
		PeakBinConcentration:    rep.PeakBinConcentration,
		InitialSocialCostJ:      rep.InitialSocialCostJ,
		LasryLionsMonotone:      rep.LasryLionsMonotone,
		EquilibriumConverged:    rep.EquilibriumConverged,
		StabilityScorePct:       rep.StabilityScorePct,
		HostAgentVerified:       hostVerified,
		Diagnostic:              rep.Diagnostic,
		HorizonSlices:           slices,
		Verdict:                 rep.Verdict,
		GateAllowed:             rep.GateAllowed,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		SolvedBy:                actor.Email,
		SolvedAt:                time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.MeanFieldProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableMeanFieldProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.MeanFieldProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateAllowed {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "meanfield_proof", rec.ProofID, "meanfield.solve", outcome,
		fmt.Sprintf("Mean-Field Game %s on %s: iters=%d res=%.2e peak=%.3f host_agent=%v",
			rec.Verdict, rec.FleetName, rec.FixedPointIterations, rec.FinalL1Residual, rec.PeakBinConcentration, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgMeanFieldProofs returns Mean-Field Game equilibrium proofs newest-first.
func (s *Service) ListOrgMeanFieldProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.MeanFieldProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "meanfield.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.MeanFieldProofRecord](ctx, s.Core.DB, domain.TableMeanFieldProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].SolvedAt.After(items[j].SolvedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 2: Stochastic Network Calculus MGF Delay/Backlog Certifier (/networking + HostAgent)
// ============================================================================

// RunSNCCertifyInput configures an MGF Chernoff-Bochner tail delay/backlog certification.
type RunSNCCertifyInput struct {
	OrgID         string  `json:"org_id"`
	ServerID      string  `json:"server_id,omitempty"`
	LinkName      string  `json:"link_name"`
	Preset        string  `json:"preset"`
	DelayBudgetMS float64 `json:"delay_budget_ms,omitempty"`
}

// RunOrgSNCCertify optimizes theta in (0, theta_max) co-evaluated with HostAgent.
func (s *Service) RunOrgSNCCertify(ctx context.Context, actor *domain.User, in RunSNCCertifyInput) (domain.SNCBoundsProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "sncbounds.certify")
	if err != nil {
		return domain.SNCBoundsProofRecord{}, err
	}

	spec := sncbounds.PresetSNCSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.LinkName))
	if in.DelayBudgetMS >= 1.0 && in.DelayBudgetMS <= 50.0 {
		spec.DelayBudgetMS = in.DelayBudgetMS
	}
	var rep *sncbounds.SNCReport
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
			var hResp agent.CertifyHostSNCDelayBoundResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostSNCDelayBound", agent.CertifyHostSNCDelayBoundReq{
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
		localRep, sErr := sncbounds.CertifySNCMGFBounds(spec)
		if sErr != nil {
			return domain.SNCBoundsProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, sErr)
		}
		rep = localRep
	}

	sweep := make([]domain.SNCThetaSweepItem, len(rep.ThetaSweep))
	for i, sw := range rep.ThetaSweep {
		sweep[i] = domain.SNCThetaSweepItem{
			Theta:             sw.Theta,
			EffectiveArrival:  sw.EffectiveArrival,
			EffectiveService:  sw.EffectiveService,
			DelayViolationEps: sw.DelayViolationEps,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.SNCBoundsProofRecord{
		ProofID:                rep.ProofID + "_" + genID("sn")[3:9],
		OrgID:                  org.OrgID,
		ServerID:               serverID,
		LinkName:               rep.LinkName,
		Preset:                 rep.Preset,
		FlowsCount:             rep.FlowsCount,
		AggregateMeanRate:      rep.AggregateMeanRate,
		ServiceRateC:           rep.ServiceRateC,
		UtilizationPct:         rep.UtilizationPct,
		StabilityConeThetaMax:  rep.StabilityConeThetaMax,
		OptimalThetaStar:       rep.OptimalThetaStar,
		DelayBudgetMS:          rep.DelayBudgetMS,
		TargetViolationEps:     rep.TargetViolationEps,
		CertifiedDelayBoundEps: rep.CertifiedDelayBoundEps,
		CertifiedBacklogEps:    rep.CertifiedBacklogEps,
		StabilityConeNonEmpty:  rep.StabilityConeNonEmpty,
		SLABoundSatisfied:      rep.SLABoundSatisfied,
		MarginScorePct:         rep.MarginScorePct,
		HostAgentVerified:      hostVerified,
		Diagnostic:             rep.Diagnostic,
		ThetaSweep:             sweep,
		Verdict:                rep.Verdict,
		GateHealthy:            rep.GateHealthy,
		ProofDigestSHA256:      rep.ProofDigestSHA256,
		ProofHeadHex:           headHex,
		ProofTailHex:           tailHex,
		CertifiedBy:            actor.Email,
		CertifiedAt:            time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.SNCBoundsProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSNCBoundsProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.SNCBoundsProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateHealthy {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "sncbounds_proof", rec.ProofID, "sncbounds.certify", outcome,
		fmt.Sprintf("SNC MGF Bound %s on %s: theta*=%.4f P(D>%.1fms)<=%.3e host_agent=%v",
			rec.Verdict, rec.LinkName, rec.OptimalThetaStar, rec.DelayBudgetMS, rec.CertifiedDelayBoundEps, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgSNCBoundsProofs returns SNC MGF delay/backlog proofs newest-first.
func (s *Service) ListOrgSNCBoundsProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.SNCBoundsProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "sncbounds.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.SNCBoundsProofRecord](ctx, s.Core.DB, domain.TableSNCBoundsProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].CertifiedAt.After(items[j].CertifiedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 3: Factor-Graph Loopy Belief Propagation & Bethe Fault Localizer (/observability)
// ============================================================================

// RunBeliefPropLocalizeInput configures a cyclic microservice factor-graph root-cause scan.
type RunBeliefPropLocalizeInput struct {
	OrgID        string `json:"org_id"`
	TopologyName string `json:"topology_name"`
	Preset       string `json:"preset"`
}

// RunOrgBeliefPropLocalize runs damped Sum-Product Loopy BP and computes Bethe Free Energy vs exact -ln Z.
func (s *Service) RunOrgBeliefPropLocalize(ctx context.Context, actor *domain.User, in RunBeliefPropLocalizeInput) (domain.BeliefPropScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "beliefprop.localize")
	if err != nil {
		return domain.BeliefPropScanRecord{}, err
	}

	spec := beliefprop.PresetFactorGraphSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TopologyName))
	rep, err := beliefprop.RunLoopyBeliefPropagation(spec)
	if err != nil {
		return domain.BeliefPropScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	marginals := make([]domain.BeliefPropMarginalItem, len(rep.Marginals))
	for i, mg := range rep.Marginals {
		marginals[i] = domain.BeliefPropMarginalItem{
			ServiceName:        mg.ServiceName,
			PosteriorFaultProb: mg.PosteriorFaultProb,
			ExactFaultProb:     mg.ExactFaultProb,
			Classification:     mg.Classification,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.BeliefPropScanRecord{
		ScanID:                  rep.ScanID + "_" + genID("bp")[3:9],
		OrgID:                   org.OrgID,
		TopologyName:            rep.TopologyName,
		Preset:                  rep.Preset,
		VariablesCount:          rep.VariablesCount,
		FactorsCount:            rep.FactorsCount,
		IterationsUsed:          rep.IterationsUsed,
		MessageResidual:         rep.MessageResidual,
		BetheFreeEnergy:         rep.BetheFreeEnergy,
		ExactNegLogZ:            rep.ExactNegLogZ,
		BetheApproximationGap:   rep.BetheApproximationGap,
		TopSuspectService:       rep.TopSuspectService,
		TopSuspectProb:          rep.TopSuspectProb,
		HighProbFaultCount:      rep.HighProbFaultCount,
		MessagePassingConverged: rep.MessagePassingConverged,
		ConfidenceScorePct:      rep.ConfidenceScorePct,
		Diagnostic:              rep.Diagnostic,
		Marginals:               marginals,
		Verdict:                 rep.Verdict,
		GateHealthy:             rep.GateHealthy,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		LocalizedBy:             actor.Email,
		LocalizedAt:             time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.BeliefPropScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBeliefPropScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.BeliefPropScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateHealthy {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "beliefprop_scan", rec.ScanID, "beliefprop.localize", outcome,
		fmt.Sprintf("Loopy Belief Propagation %s on %s: suspect=%s (P=%.3f) F_Bethe=%.3f gap=%.4f",
			rec.Verdict, rec.TopologyName, rec.TopSuspectService, rec.TopSuspectProb, rec.BetheFreeEnergy, rec.BetheApproximationGap))
	return rec, nil
}

// ListOrgBeliefPropScans returns Loopy BP Bethe fault localization scans newest-first.
func (s *Service) ListOrgBeliefPropScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.BeliefPropScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "beliefprop.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BeliefPropScanRecord](ctx, s.Core.DB, domain.TableBeliefPropScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].LocalizedAt.After(items[j].LocalizedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 4: Rockafellar-Uryasev Coherent CVaR Capacity Planner (/billing)
// ============================================================================

// RunCVaROptimizeInput configures a coherent Expected-Shortfall reserved-vs-burst optimization.
type RunCVaROptimizeInput struct {
	OrgID         string `json:"org_id"`
	PortfolioName string `json:"portfolio_name"`
	Preset        string `json:"preset"`
}

// RunOrgCVaROptimize solves the exact Rockafellar-Uryasev convex CVaR program and verifies subadditivity.
func (s *Service) RunOrgCVaROptimize(ctx context.Context, actor *domain.User, in RunCVaROptimizeInput) (domain.CVaRCapacityPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleBilling, "cvares.optimize")
	if err != nil {
		return domain.CVaRCapacityPlanRecord{}, err
	}

	spec := cvares.PresetCVaRPlanningSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PortfolioName))
	rep, err := cvares.OptimizeCoherentCVaRCapacity(spec)
	if err != nil {
		return domain.CVaRCapacityPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	audits := make([]domain.CVaRScenarioAuditItem, len(rep.ScenarioAudits))
	for i, a := range rep.ScenarioAudits {
		audits[i] = domain.CVaRScenarioAuditItem{
			ScenarioLabel:     a.ScenarioLabel,
			Probability:       a.Probability,
			DemandUnits:       a.DemandUnits,
			BurstSpillUnits:   a.BurstSpillUnits,
			HedgedCostCents:   a.HedgedCostCents,
			UnhedgedCostCents: a.UnhedgedCostCents,
			TailExcessCents:   a.TailExcessCents,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.CVaRCapacityPlanRecord{
		PlanID:                      rep.PlanID + "_" + genID("cv")[3:9],
		OrgID:                       org.OrgID,
		PortfolioName:               rep.PortfolioName,
		Preset:                      rep.Preset,
		ScenariosCount:              rep.ScenariosCount,
		ConfidenceBeta:              rep.ConfidenceBeta,
		OptimalReserveUnits:         rep.OptimalReserveUnits,
		OptimalVaRZetaCents:         rep.OptimalVaRZetaCents,
		OptimalCVaRCents:            rep.OptimalCVaRCents,
		UnhedgedCVaRCents:           rep.UnhedgedCVaRCents,
		ExpectedMeanCostCents:       rep.ExpectedMeanCostCents,
		TailBudgetCapCents:          rep.TailBudgetCapCents,
		TailRiskReductionPct:        rep.TailRiskReductionPct,
		SubadditivitySavingsCents:   rep.SubadditivitySavingsCents,
		CoherentSubadditivityProved: rep.CoherentSubadditivityProved,
		BudgetCapSatisfied:          rep.BudgetCapSatisfied,
		RiskScorePct:                rep.RiskScorePct,
		Diagnostic:                  rep.Diagnostic,
		ScenarioAudits:              audits,
		Verdict:                     rep.Verdict,
		GateStable:                  rep.GateStable,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		ProofHeadHex:                headHex,
		ProofTailHex:                tailHex,
		OptimizedBy:                 actor.Email,
		OptimizedAt:                 time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.CVaRCapacityPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableCVaRCapacityPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.CVaRCapacityPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateStable {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "cvares_plan", rec.PlanID, "cvares.optimize", outcome,
		fmt.Sprintf("Coherent CVaR Capacity %s on %s: r*=%.1fu CVaR95=$%.2f vs cap $%.2f",
			rec.Verdict, rec.PortfolioName, rec.OptimalReserveUnits, rec.OptimalCVaRCents/100.0, rec.TailBudgetCapCents/100.0))
	return rec, nil
}

// ListOrgCVaRCapacityPlans returns Rockafellar-Uryasev Coherent CVaR plans newest-first.
func (s *Service) ListOrgCVaRCapacityPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.CVaRCapacityPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "cvares.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.CVaRCapacityPlanRecord](ctx, s.Core.DB, domain.TableCVaRCapacityPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].OptimizedAt.After(items[j].OptimizedAt)
	})
	return items, nil
}
