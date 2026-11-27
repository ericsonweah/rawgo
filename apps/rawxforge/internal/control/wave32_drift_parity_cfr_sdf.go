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
	"github.com/ericsonweah/rawgo/primitives/cfrregret"
	"github.com/ericsonweah/rawgo/primitives/driftpenalty"
	"github.com/ericsonweah/rawgo/primitives/paritygame"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/sdfdataflow"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: Neely Lyapunov Drift-Plus-Penalty Controller (/servers + HostAgent)
// ============================================================================

// RunDriftPenaltyInput configures a stochastic host virtual-queue evaluation.
type RunDriftPenaltyInput struct {
	OrgID          string `json:"org_id"`
	ServerID       string `json:"server_id,omitempty"`
	ControllerName string `json:"controller_name"`
	Preset         string `json:"preset"`
}

// RunOrgDriftPenaltyEvaluate evaluates Neely's Drift-Plus-Penalty controller co-verified on HostAgent.
func (s *Service) RunOrgDriftPenaltyEvaluate(ctx context.Context, actor *domain.User, in RunDriftPenaltyInput) (domain.DriftPenaltyPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "driftpenalty.evaluate")
	if err != nil {
		return domain.DriftPenaltyPlanRecord{}, err
	}

	spec := driftpenalty.PresetDriftPenaltySpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ControllerName))
	var rep *driftpenalty.DriftPenaltyReport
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
			var hResp agent.EvaluateHostDriftPenaltyResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "EvaluateHostDriftPenalty", agent.EvaluateHostDriftPenaltyReq{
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
		localRep, dErr := driftpenalty.EvaluateDriftPenalty(spec)
		if dErr != nil {
			return domain.DriftPenaltyPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, dErr)
		}
		rep = localRep
	}

	qAudits := make([]domain.DriftQueueAuditItem, len(rep.QueueAudits))
	for i, qa := range rep.QueueAudits {
		qAudits[i] = domain.DriftQueueAuditItem{
			QueueName:        qa.QueueName,
			Kind:             qa.Kind,
			TimeAvgBacklog:   qa.TimeAvgBacklog,
			PeakBacklog:      qa.PeakBacklog,
			TerminalDriftRat: qa.TerminalDriftRat,
			UtilizationPct:   qa.UtilizationPct,
			ClampedBarPct:    qa.ClampedBarPct,
			MeanRateStable:   qa.MeanRateStable,
		}
	}
	mUsages := make([]domain.DriftModeUsageItem, len(rep.ModeUsages))
	for i, mu := range rep.ModeUsages {
		mUsages[i] = domain.DriftModeUsageItem{
			ModeName:     mu.ModeName,
			SelectionPct: mu.SelectionPct,
			PenaltyCost:  mu.PenaltyCost,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.DriftPenaltyPlanRecord{
		PlanID:                    rep.PlanID + "_" + genID("dp")[3:9],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		ControllerName:            rep.ControllerName,
		Preset:                    rep.Preset,
		HorizonSlots:              rep.HorizonSlots,
		QueuesCount:               rep.QueuesCount,
		VirtualQueuesCount:        rep.VirtualQueuesCount,
		TradeoffParamV:            rep.TradeoffParamV,
		SecondMomentConstantB:     rep.SecondMomentConstantB,
		SlaterEpsilonMargin:       rep.SlaterEpsilonMargin,
		OracleMinPenalty:          rep.OracleMinPenalty,
		AchievedAvgPenalty:        rep.AchievedAvgPenalty,
		NeelyPenaltyUpperBound:    rep.NeelyPenaltyUpperBound,
		TimeAvgTotalBacklog:       rep.TimeAvgTotalBacklog,
		TheoreticalBacklogBound:   rep.TheoreticalBacklogBound,
		BacklogCap:                rep.BacklogCap,
		BacklogUtilizationPct:     rep.BacklogUtilizationPct,
		PenaltyBoundVerified:      rep.PenaltyBoundVerified,
		BacklogBoundVerified:      rep.BacklogBoundVerified,
		MeanRateStabilityVerified: rep.MeanRateStabilityVerified,
		VirtualBudgetsSatisfied:   rep.VirtualBudgetsSatisfied,
		StabilityScorePct:         rep.StabilityScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		QueueAudits:               qAudits,
		ModeUsages:                mUsages,
		Verdict:                   rep.Verdict,
		GateSafe:                  rep.GateSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		EvaluatedBy:               actor.Email,
		EvaluatedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.DriftPenaltyPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableDriftPenaltyPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.DriftPenaltyPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "driftpenalty_plan", rec.PlanID, "driftpenalty.evaluate", outcome,
		fmt.Sprintf("Neely Drift-Plus-Penalty %s on %s: V=%.1f E[Q]=%.1f/%.1f E[P]=%.2f host_agent=%v",
			rec.Verdict, rec.ControllerName, rec.TradeoffParamV, rec.TimeAvgTotalBacklog, rec.BacklogCap, rec.AchievedAvgPenalty, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgDriftPenaltyPlans returns Lyapunov Drift-Plus-Penalty plans newest-first.
func (s *Service) ListOrgDriftPenaltyPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.DriftPenaltyPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "driftpenalty.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.DriftPenaltyPlanRecord](ctx, s.Core.DB, domain.TableDriftPenaltyPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].EvaluatedAt.After(items[j].EvaluatedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 2: Zielonka Recursive Parity Game Synthesizer (/deployments + HostAgent)
// ============================================================================

// RunParityGameInput configures an omega-regular rollout parity-game synthesis check.
type RunParityGameInput struct {
	OrgID          string `json:"org_id"`
	ServerID       string `json:"server_id,omitempty"`
	ControllerName string `json:"controller_name"`
	Preset         string `json:"preset"`
}

// RunOrgParityGameSynthesize executes Zielonka's recursive parity game algorithm co-verified on HostAgent.
func (s *Service) RunOrgParityGameSynthesize(ctx context.Context, actor *domain.User, in RunParityGameInput) (domain.ParityGameProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "paritygame.synthesize")
	if err != nil {
		return domain.ParityGameProofRecord{}, err
	}

	spec := paritygame.PresetParityGameSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ControllerName))
	var rep *paritygame.ParityGameReport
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
			var hResp agent.SynthesizeHostParityGameResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "SynthesizeHostParityGame", agent.SynthesizeHostParityGameReq{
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
		localRep, pErr := paritygame.SynthesizeParityController(spec)
		if pErr != nil {
			return domain.ParityGameProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, pErr)
		}
		rep = localRep
	}

	rules := make([]domain.ParityStrategyRuleItem, len(rep.StrategyRules))
	for i, sr := range rep.StrategyRules {
		rules[i] = domain.ParityStrategyRuleItem{
			VertexID:      sr.VertexID,
			Owner:         sr.Owner,
			Priority:      sr.Priority,
			WinningPlayer: sr.WinningPlayer,
			ChosenTarget:  sr.ChosenTarget,
			ChosenAction:  sr.ChosenAction,
		}
	}
	cycles := make([]domain.ParityCycleAuditItem, len(rep.InducedCycles))
	for i, ca := range rep.InducedCycles {
		cycles[i] = domain.ParityCycleAuditItem{
			CycleLabel:  ca.CycleLabel,
			Winner:      ca.Winner,
			MaxPriority: ca.MaxPriority,
			ParityValid: ca.ParityValid,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.ParityGameProofRecord{
		ProofID:                     rep.ProofID + "_" + genID("pg")[3:9],
		OrgID:                       org.OrgID,
		ServerID:                    serverID,
		ControllerName:              rep.ControllerName,
		Preset:                      rep.Preset,
		InitialVertex:               rep.InitialVertex,
		VerticesCount:               rep.VerticesCount,
		EdgesCount:                  rep.EdgesCount,
		MaxPriorityD:                rep.MaxPriorityD,
		DistinctPrioritiesCount:     rep.DistinctPrioritiesCount,
		ZielonkaRecursiveCalls:      rep.ZielonkaRecursiveCalls,
		AttractorFixpointSteps:      rep.AttractorFixpointSteps,
		WinningRegionW0:             rep.WinningRegionW0,
		WinningRegionW1:             rep.WinningRegionW1,
		InitialStateWonByController: rep.InitialStateWonByController,
		PositionalTrapVerified:      rep.PositionalTrapVerified,
		AllInducedCyclesParityValid: rep.AllInducedCyclesParityValid,
		SynthesisScorePct:           rep.SynthesisScorePct,
		HostAgentVerified:           hostVerified,
		Diagnostic:                  rep.Diagnostic,
		StrategyRules:               rules,
		InducedCycles:               cycles,
		Verdict:                     rep.Verdict,
		GateSafe:                    rep.GateSafe,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		ProofHeadHex:                headHex,
		ProofTailHex:                tailHex,
		SynthesizedBy:               actor.Email,
		SynthesizedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.ParityGameProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableParityGameProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.ParityGameProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "paritygame_proof", rec.ProofID, "paritygame.synthesize", outcome,
		fmt.Sprintf("Zielonka Parity Game %s on %s: W0=%d W1=%d init_won=%v host_agent=%v",
			rec.Verdict, rec.ControllerName, len(rec.WinningRegionW0), len(rec.WinningRegionW1), rec.InitialStateWonByController, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgParityGameProofs returns Zielonka parity-game proofs newest-first.
func (s *Service) ListOrgParityGameProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.ParityGameProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "paritygame.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ParityGameProofRecord](ctx, s.Core.DB, domain.TableParityGameProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].SynthesizedAt.After(items[j].SynthesizedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 3: Zinkevich CFR+ Imperfect-Information Game Solver (/organizations)
// ============================================================================

// RunCFRRegretInput configures an extensive-form honey-token deception game solve.
type RunCFRRegretInput struct {
	OrgID    string `json:"org_id"`
	GameName string `json:"game_name"`
	Preset   string `json:"preset"`
}

// RunOrgCFRRegretSolve executes Tammelin CFR+ and verifies exact Nash exploitability.
func (s *Service) RunOrgCFRRegretSolve(ctx context.Context, actor *domain.User, in RunCFRRegretInput) (domain.CFRRegretProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "cfrregret.solve")
	if err != nil {
		return domain.CFRRegretProofRecord{}, err
	}

	spec := cfrregret.PresetCFRRegretSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.GameName))
	rep, err := cfrregret.SolveCFREquilibrium(spec)
	if err != nil {
		return domain.CFRRegretProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	strats := make([]domain.CFRInfoSetItem, len(rep.InfoSetStrategies))
	for i, st := range rep.InfoSetStrategies {
		strats[i] = domain.CFRInfoSetItem{
			InfoSet:         st.InfoSet,
			Player:          st.Player,
			Actions:         st.Actions,
			DominantAction:  st.DominantAction,
			DominantProbPct: st.DominantProbPct,
			EntropyBits:     st.EntropyBits,
			ActionSummary:   st.ActionSummary,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.CFRRegretProofRecord{
		ProofID:                  rep.ProofID + "_" + genID("cf")[3:9],
		OrgID:                    org.OrgID,
		GameName:                 rep.GameName,
		Preset:                   rep.Preset,
		Iterations:               rep.Iterations,
		TreeNodesCount:           rep.TreeNodesCount,
		DefenderInfoSetsCount:    rep.DefenderInfoSetsCount,
		AttackerInfoSetsCount:    rep.AttackerInfoSetsCount,
		GameValueDefender:        rep.GameValueDefender,
		DefenderGuaranteedFloor:  rep.DefenderGuaranteedFloor,
		AttackerBestResponseCeil: rep.AttackerBestResponseCeil,
		NashExploitability:       rep.NashExploitability,
		TheoreticalRegretBound:   rep.TheoreticalRegretBound,
		StaticUniformFloor:       rep.StaticUniformFloor,
		DeceptionAdvantageGain:   rep.DeceptionAdvantageGain,
		SecurityFloorUtil:        rep.SecurityFloorUtil,
		ExploitabilityConverged:  rep.ExploitabilityConverged,
		ZeroSumSaddleVerified:    rep.ZeroSumSaddleVerified,
		AssuranceScorePct:        rep.AssuranceScorePct,
		Diagnostic:               rep.Diagnostic,
		InfoSetStrategies:        strats,
		Verdict:                  rep.Verdict,
		GateSafe:                 rep.GateSafe,
		ProofDigestSHA256:        rep.ProofDigestSHA256,
		ProofHeadHex:             headHex,
		ProofTailHex:             tailHex,
		SolvedBy:                 actor.Email,
		SolvedAt:                 time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.CFRRegretProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableCFRRegretProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.CFRRegretProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "cfrregret_proof", rec.ProofID, "cfrregret.solve", outcome,
		fmt.Sprintf("CFR+ Imperfect-Info Game %s on %s: floor=%.2f/%.2f eps=%.5f",
			rec.Verdict, rec.GameName, rec.DefenderGuaranteedFloor, rec.SecurityFloorUtil, rec.NashExploitability))
	return rec, nil
}

// ListOrgCFRRegretProofs returns CFR+ imperfect-information equilibrium proofs newest-first.
func (s *Service) ListOrgCFRRegretProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.CFRRegretProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "cfrregret.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.CFRRegretProofRecord](ctx, s.Core.DB, domain.TableCFRRegretProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].SolvedAt.After(items[j].SolvedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 4: Lee-Messerschmitt Synchronous Dataflow Buffer Sizer (/observability)
// ============================================================================

// RunSDFDataflowInput configures an SDF balance-equation and deadlock-free buffer check.
type RunSDFDataflowInput struct {
	OrgID        string `json:"org_id"`
	PipelineName string `json:"pipeline_name"`
	Preset       string `json:"preset"`
}

// RunOrgSDFDataflowAnalyze solves Gamma*q = 0 and sizes deadlock-free FIFO ring buffers.
func (s *Service) RunOrgSDFDataflowAnalyze(ctx context.Context, actor *domain.User, in RunSDFDataflowInput) (domain.SDFDataflowPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "sdfdataflow.analyze")
	if err != nil {
		return domain.SDFDataflowPlanRecord{}, err
	}

	spec := sdfdataflow.PresetSDFDataflowSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PipelineName))
	rep, err := sdfdataflow.AnalyzeSDFDataflow(spec)
	if err != nil {
		return domain.SDFDataflowPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	actors := make([]domain.SDFActorRepItem, len(rep.ActorRepetitions))
	for i, ar := range rep.ActorRepetitions {
		actors[i] = domain.SDFActorRepItem{
			ActorName:    ar.ActorName,
			RepetitionQ:  ar.RepetitionQ,
			PeriodWorkUS: ar.PeriodWorkUS,
		}
	}
	chans := make([]domain.SDFChannelBufItem, len(rep.ChannelBuffers))
	for i, cb := range rep.ChannelBuffers {
		chans[i] = domain.SDFChannelBufItem{
			ChannelName:       cb.ChannelName,
			ArcLabel:          cb.ArcLabel,
			ProduceRate:       cb.ProduceRate,
			ConsumeRate:       cb.ConsumeRate,
			InitialTokens:     cb.InitialTokens,
			PeakBufferedToks:  cb.PeakBufferedToks,
			TerminalTokens:    cb.TerminalTokens,
			BufferMemoryKB:    cb.BufferMemoryKB,
			ConservationValid: cb.ConservationValid,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.SDFDataflowPlanRecord{
		PlanID:                    rep.PlanID + "_" + genID("sd")[3:9],
		OrgID:                     org.OrgID,
		PipelineName:              rep.PipelineName,
		Preset:                    rep.Preset,
		ActorsCount:               rep.ActorsCount,
		ChannelsCount:             rep.ChannelsCount,
		TotalFiringsPerPeriod:     rep.TotalFiringsPerPeriod,
		MaxRepetitionSkew:         rep.MaxRepetitionSkew,
		TotalPeakBufferKB:         rep.TotalPeakBufferKB,
		GreedyBurstBufferKB:       rep.GreedyBurstBufferKB,
		BufferSavedKB:             rep.BufferSavedKB,
		MaxBufferMemoryKB:         rep.MaxBufferMemoryKB,
		BufferUtilizationPct:      rep.BufferUtilizationPct,
		SampleRateConsistent:      rep.SampleRateConsistent,
		DeadlockFreePASS:          rep.DeadlockFreePASS,
		TokenConservationVerified: rep.TokenConservationVerified,
		ScheduleTraceCompact:      rep.ScheduleTraceCompact,
		FailureReason:             rep.FailureReason,
		HealthScorePct:            rep.HealthScorePct,
		Diagnostic:                rep.Diagnostic,
		ActorRepetitions:          actors,
		ChannelBuffers:            chans,
		Verdict:                   rep.Verdict,
		GateHealthy:               rep.GateHealthy,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		AnalyzedBy:                actor.Email,
		AnalyzedAt:                time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.SDFDataflowPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSDFDataflowPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.SDFDataflowPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateHealthy {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "sdfdataflow_plan", rec.PlanID, "sdfdataflow.analyze", outcome,
		fmt.Sprintf("SDF Dataflow %s on %s: firings=%d peak=%.1f/%.1fKB",
			rec.Verdict, rec.PipelineName, rec.TotalFiringsPerPeriod, rec.TotalPeakBufferKB, rec.MaxBufferMemoryKB))
	return rec, nil
}

// ListOrgSDFDataflowPlans returns Synchronous Dataflow buffer plans newest-first.
func (s *Service) ListOrgSDFDataflowPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.SDFDataflowPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "sdfdataflow.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.SDFDataflowPlanRecord](ctx, s.Core.DB, domain.TableSDFDataflowPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].AnalyzedAt.After(items[j].AnalyzedAt)
	})
	return items, nil
}
