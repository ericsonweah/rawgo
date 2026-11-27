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
	"github.com/ericsonweah/rawgo/primitives/branchbound"
	"github.com/ericsonweah/rawgo/primitives/pontryagin"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/steinvariational"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/viterbihmm"
)

// ============================================================================
// Pillar 1: Land-Doig LP-Relaxation Branch-and-Bound MILP Solver (/servers + HostAgent)
// ============================================================================

// RunBranchBoundInput configures a 0-1 MILP anti-affinity & rack-power placement run.
type RunBranchBoundInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ClusterName string `json:"cluster_name"`
	Preset      string `json:"preset"`
}

// RunOrgBranchBoundSolve solves the 0-1 MILP placement problem co-verified on HostAgent.
func (s *Service) RunOrgBranchBoundSolve(ctx context.Context, actor *domain.User, in RunBranchBoundInput) (domain.BranchBoundPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "branchbound.solve")
	if err != nil {
		return domain.BranchBoundPlanRecord{}, err
	}

	spec := branchbound.PresetBranchBoundSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ClusterName))
	var rep *branchbound.BranchBoundReport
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
			var hResp agent.SolveHostBranchBoundResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "SolveHostBranchBound", agent.SolveHostBranchBoundReq{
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
		localRep, bErr := branchbound.SolveBranchBoundMILP(spec)
		if bErr != nil {
			return domain.BranchBoundPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, bErr)
		}
		rep = localRep
	}

	assigns := make([]domain.BranchBoundAssignItem, len(rep.Assignments))
	for i, as := range rep.Assignments {
		assigns[i] = domain.BranchBoundAssignItem{
			WorkloadName:  as.WorkloadName,
			AssignedHost:  as.AssignedHost,
			PlacementCost: as.PlacementCost,
			PowerWatts:    as.PowerWatts,
			NUMAMemGiB:    as.NUMAMemGiB,
		}
	}
	loads := make([]domain.BranchBoundHostItem, len(rep.HostLoads))
	for i, hl := range rep.HostLoads {
		loads[i] = domain.BranchBoundHostItem{
			HostName:      hl.HostName,
			AssignedCount: hl.AssignedCount,
			PowerUsedW:    hl.PowerUsedW,
			PowerCapW:     hl.PowerCapW,
			PowerUtilPct:  hl.PowerUtilPct,
			ClampedBarPct: hl.ClampedBarPct,
			MemUsedGiB:    hl.MemUsedGiB,
			MemCapGiB:     hl.MemCapGiB,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.BranchBoundPlanRecord{
		PlanID:                    rep.PlanID + "_" + genID("bb")[3:9],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		ClusterName:               rep.ClusterName,
		Preset:                    rep.Preset,
		WorkloadsCount:            rep.WorkloadsCount,
		HostsCount:                rep.HostsCount,
		BinaryVarsCount:           rep.BinaryVarsCount,
		CoverCutsAdded:            rep.CoverCutsAdded,
		NodesExplored:             rep.NodesExplored,
		NodesFathomedByBound:      rep.NodesFathomedByBound,
		NodesPrunedInfeasible:     rep.NodesPrunedInfeasible,
		MaxTreeDepth:              rep.MaxTreeDepth,
		RawRootLPBound:            rep.RawRootLPBound,
		CutTightenedRootLPBound:   rep.CutTightenedRootLPBound,
		OptimalIntegerCost:        rep.OptimalIntegerCost,
		ProvenBestLowerBound:      rep.ProvenBestLowerBound,
		OptimalityGapPct:          rep.OptimalityGapPct,
		SLACostBudget:             rep.SLACostBudget,
		BudgetUtilizationPct:      rep.BudgetUtilizationPct,
		ClampedBudgetRingPct:      rep.ClampedBudgetRingPct,
		FeasibleIntegerFound:      rep.FeasibleIntegerFound,
		ZeroOptimalityGapVerified: rep.ZeroOptimalityGapVerified,
		AntiAffinityVerified:      rep.AntiAffinityVerified,
		AssuranceScorePct:         rep.AssuranceScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		Assignments:               assigns,
		HostLoads:                 loads,
		Verdict:                   rep.Verdict,
		GateSafe:                  rep.GateSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		SolvedBy:                  actor.Email,
		SolvedAt:                  time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.BranchBoundPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBranchBoundPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.BranchBoundPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "branchbound_plan", rec.PlanID, "branchbound.solve", outcome,
		fmt.Sprintf("Land-Doig BranchBound %s on %s: z*=%.2f/%.1f (%d nodes, %d cuts, gap=%.2f%%) host_agent=%v",
			rec.Verdict, rec.ClusterName, rec.OptimalIntegerCost, rec.SLACostBudget, rec.NodesExplored, rec.CoverCutsAdded, rec.OptimalityGapPct, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgBranchBoundPlans returns Land-Doig Branch-and-Bound MILP plans newest-first.
func (s *Service) ListOrgBranchBoundPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.BranchBoundPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "branchbound.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BranchBoundPlanRecord](ctx, s.Core.DB, domain.TableBranchBoundPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].SolvedAt.After(items[j].SolvedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 2: Pontryagin Maximum Principle TPBVP Burst Autoscaler (/deployments + HostAgent)
// ============================================================================

// RunPontryaginInput configures a continuous-time Hamiltonian TPBVP burst autoscaling run.
type RunPontryaginInput struct {
	OrgID          string `json:"org_id"`
	ServerID       string `json:"server_id,omitempty"`
	ControllerName string `json:"controller_name"`
	Preset         string `json:"preset"`
}

// RunOrgPontryaginSynthesize synthesizes a Pontryagin TPBVP trajectory co-verified on HostAgent.
func (s *Service) RunOrgPontryaginSynthesize(ctx context.Context, actor *domain.User, in RunPontryaginInput) (domain.PontryaginProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "pontryagin.synthesize")
	if err != nil {
		return domain.PontryaginProofRecord{}, err
	}

	spec := pontryagin.PresetPontryaginSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ControllerName))
	var rep *pontryagin.PontryaginReport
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
			var hResp agent.SynthesizeHostPontryaginResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "SynthesizeHostPontryagin", agent.SynthesizeHostPontryaginReq{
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
		localRep, pErr := pontryagin.SynthesizePontryaginAutoscaler(spec)
		if pErr != nil {
			return domain.PontryaginProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, pErr)
		}
		rep = localRep
	}

	samps := make([]domain.PontryaginSampleItem, len(rep.Samples))
	for i, sp := range rep.Samples {
		samps[i] = domain.PontryaginSampleItem{
			TimeSec:        sp.TimeSec,
			ArrivalRPS:     sp.ArrivalRPS,
			QueueBacklog:   sp.QueueBacklog,
			WarmReplicas:   sp.WarmReplicas,
			CostatePQ:      sp.CostatePQ,
			CostatePR:      sp.CostatePR,
			OptimalControl: sp.OptimalControl,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.PontryaginProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("pm")[3:9],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		ControllerName:            rep.ControllerName,
		Preset:                    rep.Preset,
		HorizonSec:                rep.HorizonSec,
		Steps:                     rep.Steps,
		SweepIterations:           rep.SweepIterations,
		BolzaOptimalCostJ:         rep.BolzaOptimalCostJ,
		BangBangReactiveCostJ:     rep.BangBangReactiveCostJ,
		CostReductionPct:          rep.CostReductionPct,
		PeakQueuePontryagin:       rep.PeakQueuePontryagin,
		PeakQueueBangBang:         rep.PeakQueueBangBang,
		PeakWarmReplicas:          rep.PeakWarmReplicas,
		SaturationArcSteps:        rep.SaturationArcSteps,
		MaxPontryaginResidual:     rep.MaxPontryaginResidual,
		TransversalityErrorL2:     rep.TransversalityErrorL2,
		QueueSLACap:               rep.QueueSLACap,
		QueueUtilizationPct:       rep.QueueUtilizationPct,
		ClampedQueuePct:           rep.ClampedQueuePct,
		PontryaginMinimumVerified: rep.PontryaginMinimumVerified,
		TransversalityVerified:    rep.TransversalityVerified,
		SynthesisScorePct:         rep.SynthesisScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		Samples:                   samps,
		Verdict:                   rep.Verdict,
		GateSafe:                  rep.GateSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		SynthesizedBy:             actor.Email,
		SynthesizedAt:             time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.PontryaginProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TablePontryaginProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.PontryaginProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "pontryagin_proof", rec.ProofID, "pontryagin.synthesize", outcome,
		fmt.Sprintf("Pontryagin TPBVP %s on %s: J*=%.1f (-%.1f%% vs Bang-Bang) peakQ=%.1f/%.1f host_agent=%v",
			rec.Verdict, rec.ControllerName, rec.BolzaOptimalCostJ, rec.CostReductionPct, rec.PeakQueuePontryagin, rec.QueueSLACap, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgPontryaginProofs returns Pontryagin Maximum Principle TPBVP proofs newest-first.
func (s *Service) ListOrgPontryaginProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.PontryaginProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "pontryagin.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.PontryaginProofRecord](ctx, s.Core.DB, domain.TablePontryaginProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].SynthesizedAt.After(items[j].SynthesizedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 3: Stein Variational Gradient Descent (SVGD) Posterior (/billing)
// ============================================================================

// RunSteinVariationalInput configures a Liu-Wang RKHS SVGD FinOps posterior run.
type RunSteinVariationalInput struct {
	OrgID         string `json:"org_id"`
	PosteriorName string `json:"posterior_name"`
	Preset        string `json:"preset"`
}

// RunOrgSteinVariationalInfer executes deterministic RKHS SVGD particle inference.
func (s *Service) RunOrgSteinVariationalInfer(ctx context.Context, actor *domain.User, in RunSteinVariationalInput) (domain.SteinVariationalPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "steinvariational.infer")
	if err != nil {
		return domain.SteinVariationalPlanRecord{}, err
	}

	spec := steinvariational.PresetSteinVariationalSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PosteriorName))
	rep, err := steinvariational.RunSteinVariationalPosterior(spec)
	if err != nil {
		return domain.SteinVariationalPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	modes := make([]domain.SteinVariationalModeItem, len(rep.ModeCaptures))
	for i, mc := range rep.ModeCaptures {
		modes[i] = domain.SteinVariationalModeItem{
			ModeName:          mc.ModeName,
			TargetWeightPct:   mc.TargetWeightPct,
			ParticleMassPct:   mc.ParticleMassPct,
			ClampedBarPct:     mc.ClampedBarPct,
			EmpiricalCentroid: mc.EmpiricalCentroid,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.SteinVariationalPlanRecord{
		PlanID:                     rep.PlanID + "_" + genID("sv")[3:9],
		OrgID:                      org.OrgID,
		PosteriorName:              rep.PosteriorName,
		Preset:                     rep.Preset,
		ParticlesCount:             rep.ParticlesCount,
		Iterations:                 rep.Iterations,
		ModesCount:                 rep.ModesCount,
		InitialSteinDiscrepancyKSD: rep.InitialSteinDiscrepancyKSD,
		FinalSteinDiscrepancyKSD:   rep.FinalSteinDiscrepancyKSD,
		KSDReductionPct:            rep.KSDReductionPct,
		MedianKernelBandwidth:      rep.MedianKernelBandwidth,
		ExpectedHourlyBurnUSD:      rep.ExpectedHourlyBurnUSD,
		SVGDP90HourlyBurnUSD:       rep.SVGDP90HourlyBurnUSD,
		UnimodalLaplaceP90USD:      rep.UnimodalLaplaceP90USD,
		BudgetCapP90USD:            rep.BudgetCapP90USD,
		BudgetUtilizationPct:       rep.BudgetUtilizationPct,
		ClampedBudgetRingPct:       rep.ClampedBudgetRingPct,
		SteinDiscrepancyConverged:  rep.SteinDiscrepancyConverged,
		MultimodalSupportCaptured:  rep.MultimodalSupportCaptured,
		StabilityScorePct:          rep.StabilityScorePct,
		Diagnostic:                 rep.Diagnostic,
		ModeCaptures:               modes,
		Verdict:                    rep.Verdict,
		GateStable:                 rep.GateStable,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		InferredBy:                 actor.Email,
		InferredAt:                 time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.SteinVariationalPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSteinVariationalPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.SteinVariationalPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateStable {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "steinvariational_plan", rec.PlanID, "steinvariational.infer", outcome,
		fmt.Sprintf("SVGD RKHS Posterior %s on %s: P90=$%.0f/$%.0f KSD=%.4f",
			rec.Verdict, rec.PosteriorName, rec.SVGDP90HourlyBurnUSD, rec.BudgetCapP90USD, rec.FinalSteinDiscrepancyKSD))
	return rec, nil
}

// ListOrgSteinVariationalPlans returns SVGD FinOps posterior plans newest-first.
func (s *Service) ListOrgSteinVariationalPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.SteinVariationalPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "steinvariational.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.SteinVariationalPlanRecord](ctx, s.Core.DB, domain.TableSteinVariationalPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].InferredAt.After(items[j].InferredAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 4: Viterbi Max-Sum HMM & Forward-Backward Regime Decoder (/observability)
// ============================================================================

// RunViterbiHMMInput configures a log-domain Viterbi & Forward-Backward telemetry decode.
type RunViterbiHMMInput struct {
	OrgID      string `json:"org_id"`
	StreamName string `json:"stream_name"`
	Preset     string `json:"preset"`
}

// RunOrgViterbiHMMDecode executes log-domain Viterbi MAP decoding and Forward-Backward smoothing.
func (s *Service) RunOrgViterbiHMMDecode(ctx context.Context, actor *domain.User, in RunViterbiHMMInput) (domain.ViterbiHMMScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "viterbihmm.decode")
	if err != nil {
		return domain.ViterbiHMMScanRecord{}, err
	}

	spec := viterbihmm.PresetViterbiHMMSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.StreamName))
	rep, err := viterbihmm.DecodeViterbiHMM(spec)
	if err != nil {
		return domain.ViterbiHMMScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	occs := make([]domain.ViterbiHMMOccupancyItem, len(rep.StateOccupancies))
	for i, so := range rep.StateOccupancies {
		occs[i] = domain.ViterbiHMMOccupancyItem{
			StateName:            so.StateName,
			DecodedEpochs:        so.DecodedEpochs,
			OccupancyPct:         so.OccupancyPct,
			TerminalPosteriorPct: so.TerminalPosteriorPct,
		}
	}
	tl := make([]domain.ViterbiHMMEpochItem, len(rep.DecodedTimeline))
	for i, ep := range rep.DecodedTimeline {
		tl[i] = domain.ViterbiHMMEpochItem{
			EpochIndex:             ep.EpochIndex,
			ObservedSymbol:         ep.ObservedSymbol,
			ViterbiState:           ep.ViterbiState,
			ViterbiStateIndex:      ep.ViterbiStateIndex,
			SmoothedMAPPosterior:   ep.SmoothedMAPPosterior,
			DegradationRiskProbPct: ep.DegradationRiskProbPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.ViterbiHMMScanRecord{
		ScanID:                     rep.ScanID + "_" + genID("vh")[3:9],
		OrgID:                      org.OrgID,
		StreamName:                 rep.StreamName,
		Preset:                     rep.Preset,
		StatesCount:                rep.StatesCount,
		SymbolsCount:               rep.SymbolsCount,
		HorizonLengthT:             rep.HorizonLengthT,
		LogObservationEvidence:     rep.LogObservationEvidence,
		ViterbiMAPPathLogJoint:     rep.ViterbiMAPPathLogJoint,
		PosteriorPathSharePct:      rep.PosteriorPathSharePct,
		RegimeTransitionsCount:     rep.RegimeTransitionsCount,
		TerminalViterbiState:       rep.TerminalViterbiState,
		TerminalBrownoutProbPct:    rep.TerminalBrownoutProbPct,
		PeakDegradationProbPct:     rep.PeakDegradationProbPct,
		BrownoutPosteriorCapPct:    rep.BrownoutPosteriorCapPct,
		NaiveMemorylessFalseAlarms: rep.NaiveMemorylessFalseAlarms,
		NormalizationExactVerified: rep.NormalizationExactVerified,
		MAPDominanceVerified:       rep.MAPDominanceVerified,
		HealthScorePct:             rep.HealthScorePct,
		Diagnostic:                 rep.Diagnostic,
		StateOccupancies:           occs,
		DecodedTimeline:            tl,
		Verdict:                    rep.Verdict,
		GateHealthy:                rep.GateHealthy,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		DecodedBy:                  actor.Email,
		DecodedAt:                  time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.ViterbiHMMScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableViterbiHMMScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.ViterbiHMMScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateHealthy {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "viterbihmm_scan", rec.ScanID, "viterbihmm.decode", outcome,
		fmt.Sprintf("Viterbi HMM %s on %s: term=%s gamma_T(brownout)=%.2f%%",
			rec.Verdict, rec.StreamName, rec.TerminalViterbiState, rec.TerminalBrownoutProbPct))
	return rec, nil
}

// ListOrgViterbiHMMScans returns Viterbi HMM latent regime decode scans newest-first.
func (s *Service) ListOrgViterbiHMMScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.ViterbiHMMScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "viterbihmm.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ViterbiHMMScanRecord](ctx, s.Core.DB, domain.TableViterbiHMMScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].DecodedAt.After(items[j].DecodedAt)
	})
	return items, nil
}
