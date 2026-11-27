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
	"github.com/ericsonweah/rawgo/primitives/birkhoffvon"
	"github.com/ericsonweah/rawgo/primitives/gittinsindex"
	"github.com/ericsonweah/rawgo/primitives/kalmanukf"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/waldsequential"
)

// ============================================================================
// Pillar 1: Gittins Index & Whittle Restless Bandit Scheduler (/deployments + HostAgent)
// ============================================================================

// RunGittinsIndexInput configures a Gittins & Whittle Restless Bandit canary scheduling run.
type RunGittinsIndexInput struct {
	OrgID         string `json:"org_id"`
	ServerID      string `json:"server_id,omitempty"`
	SchedulerName string `json:"scheduler_name"`
	Preset        string `json:"preset"`
}

// RunOrgGittinsIndexSchedule computes Gittins/Whittle restless bandit indices co-verified on HostAgent.
func (s *Service) RunOrgGittinsIndexSchedule(ctx context.Context, actor *domain.User, in RunGittinsIndexInput) (domain.GittinsIndexScheduleRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "gittinsindex.schedule")
	if err != nil {
		return domain.GittinsIndexScheduleRecord{}, err
	}

	spec := gittinsindex.PresetGittinsIndexSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.SchedulerName))
	var rep *gittinsindex.GittinsIndexReport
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
			var hResp agent.ScheduleHostGittinsIndexResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "ScheduleHostGittinsIndex", agent.ScheduleHostGittinsIndexReq{
				Spec: spec,
			}, &hResp, rpc.CallOptions{Version: agent.AgentContractV2})
			_ = cli.Close()
			if rErr == nil && hResp.Report.ScheduleID != "" {
				rep = &hResp.Report
				hostVerified = true
			}
		}
	}
	if rep == nil {
		localRep, gErr := gittinsindex.ComputeGittinsBanditSchedule(spec)
		if gErr != nil {
			return domain.GittinsIndexScheduleRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, gErr)
		}
		rep = localRep
	}

	arms := make([]domain.GittinsArmSummaryItem, len(rep.ArmSummaries))
	for i, am := range rep.ArmSummaries {
		arms[i] = domain.GittinsArmSummaryItem{
			ArmName:             am.ArmName,
			CurrentStateName:    am.CurrentStateName,
			GittinsIndexCurrent: am.GittinsIndexCurrent,
			WhittleIndexCurrent: am.WhittleIndexCurrent,
			MyopicImmediate:     am.MyopicImmediate,
			SelectedAtEpoch0:    am.SelectedAtEpoch0,
			ClampedIndexBarPct:  am.ClampedIndexBarPct,
			StateGittinsLadder:  am.StateGittinsLadder,
			StateWhittleLadder:  am.StateWhittleLadder,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.GittinsIndexScheduleRecord{
		ScheduleID:                 rep.ScheduleID + "_" + genID("gt")[3:9],
		OrgID:                      org.OrgID,
		ServerID:                   serverID,
		SchedulerName:              rep.SchedulerName,
		Preset:                     rep.Preset,
		ArmsCount:                  rep.ArmsCount,
		StatesPerArm:               rep.StatesPerArm,
		RunnerConcurrency:          rep.RunnerConcurrency,
		DiscountGamma:              rep.DiscountGamma,
		HorizonSteps:               rep.HorizonSteps,
		IndexDiscountedReward:      rep.IndexDiscountedReward,
		MyopicDiscountedReward:     rep.MyopicDiscountedReward,
		RewardGainPct:              rep.RewardGainPct,
		PeakStaleMassPct:           rep.PeakStaleMassPct,
		MaxStaleMassCapPct:         rep.MaxStaleMassCapPct,
		StaleUtilizationPct:        rep.StaleUtilizationPct,
		ClampedStalePct:            rep.ClampedStalePct,
		MaxBellmanResidual:         rep.MaxBellmanResidual,
		MonotoneRetirementVerified: rep.MonotoneRetirementVerified,
		WhittleIndexableVerified:   rep.WhittleIndexableVerified,
		AssuranceScorePct:          rep.AssuranceScorePct,
		HostAgentVerified:          hostVerified,
		Diagnostic:                 rep.Diagnostic,
		ArmSummaries:               arms,
		Verdict:                    rep.Verdict,
		GateOptimal:                rep.GateOptimal,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		ScheduledBy:                actor.Email,
		ScheduledAt:                time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.GittinsIndexScheduleRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableGittinsIndexSchedules, rec.ScheduleID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.GittinsIndexScheduleRecord{}, err
	}

	outcome := "allow"
	if !rec.GateOptimal {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "gittinsindex", rec.ScheduleID, "gittinsindex.schedule", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgGittinsIndexSchedules lists Gittins/Whittle restless bandit schedules newest-first.
func (s *Service) ListOrgGittinsIndexSchedules(ctx context.Context, actor *domain.User, orgID string) ([]domain.GittinsIndexScheduleRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "gittinsindex.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.GittinsIndexScheduleRecord](ctx, s.Core.DB, domain.TableGittinsIndexSchedules, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].ScheduledAt.After(items[j].ScheduledAt) })
	return items, nil
}

// ============================================================================
// Pillar 2: Birkhoff-von Neumann Doubly-Stochastic Switch Scheduler (/networking + HostAgent)
// ============================================================================

// RunBirkhoffSwitchInput configures a Birkhoff-von Neumann crossbar decomposition run.
type RunBirkhoffSwitchInput struct {
	OrgID      string `json:"org_id"`
	ServerID   string `json:"server_id,omitempty"`
	SwitchName string `json:"switch_name"`
	Preset     string `json:"preset"`
}

// RunOrgBirkhoffSwitchDecompose executes Birkhoff-von Neumann switch decomposition co-verified on HostAgent.
func (s *Service) RunOrgBirkhoffSwitchDecompose(ctx context.Context, actor *domain.User, in RunBirkhoffSwitchInput) (domain.BirkhoffSwitchProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "birkhoffvon.decompose")
	if err != nil {
		return domain.BirkhoffSwitchProofRecord{}, err
	}

	spec := birkhoffvon.PresetBirkhoffSwitchSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.SwitchName))
	var rep *birkhoffvon.BirkhoffSwitchReport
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
			var hResp agent.DecomposeHostBirkhoffSwitchResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "DecomposeHostBirkhoffSwitch", agent.DecomposeHostBirkhoffSwitchReq{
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
		localRep, bErr := birkhoffvon.DecomposeBirkhoffSwitch(spec)
		if bErr != nil {
			return domain.BirkhoffSwitchProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, bErr)
		}
		rep = localRep
	}

	slots := make([]domain.BirkhoffSlotItem, len(rep.PermutationSlots))
	for i, sl := range rep.PermutationSlots {
		slots[i] = domain.BirkhoffSlotItem{
			SlotIndex:      sl.SlotIndex,
			WeightAlpha:    sl.WeightAlpha,
			DurationUS:     sl.DurationUS,
			PortMapping:    sl.PortMapping,
			MappingSummary: sl.MappingSummary,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.BirkhoffSwitchProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("bv")[3:9],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		SwitchName:                rep.SwitchName,
		Preset:                    rep.Preset,
		PortsCount:                rep.PortsCount,
		PermutationsCount:         rep.PermutationsCount,
		MarcusReeUpperBound:       rep.MarcusReeUpperBound,
		PortLineRateGbps:          rep.PortLineRateGbps,
		PeakPortDemandGbps:        rep.PeakPortDemandGbps,
		RawPortUtilizationPct:     rep.RawPortUtilizationPct,
		ReconfigGuardOverheadPct:  rep.ReconfigGuardOverheadPct,
		EffectiveFrameLoadPct:     rep.EffectiveFrameLoadPct,
		ClampedFrameRingPct:       rep.ClampedFrameRingPct,
		DecompositionErrorLInf:    rep.DecompositionErrorLInf,
		DoublyStochasticVerified:  rep.DoublyStochasticVerified,
		MarcusReeBoundVerified:    rep.MarcusReeBoundVerified,
		ConflictFreeExactVerified: rep.ConflictFreeExactVerified,
		AssuranceScorePct:         rep.AssuranceScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		DoublyStochasticRows:      rep.DoublyStochasticRows,
		PermutationSlots:          slots,
		Verdict:                   rep.Verdict,
		GateConflictFree:          rep.GateConflictFree,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		DecomposedBy:              actor.Email,
		DecomposedAt:              time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.BirkhoffSwitchProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBirkhoffVonProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.BirkhoffSwitchProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateConflictFree {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "birkhoffvon", rec.ProofID, "birkhoffvon.decompose", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgBirkhoffSwitchProofs lists Birkhoff-von Neumann switch decompositions newest-first.
func (s *Service) ListOrgBirkhoffSwitchProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.BirkhoffSwitchProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "birkhoffvon.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BirkhoffSwitchProofRecord](ctx, s.Core.DB, domain.TableBirkhoffVonProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].DecomposedAt.After(items[j].DecomposedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3: Wald Sequential Probability Ratio Test (SPRT) Canary Gate (/observability)
// ============================================================================

// RunWaldSPRTInput configures an anytime-valid Wald SPRT canary gate evaluation.
type RunWaldSPRTInput struct {
	OrgID      string `json:"org_id"`
	CanaryName string `json:"canary_name"`
	Preset     string `json:"preset"`
}

// RunOrgWaldSPRTEvaluate executes Wald SPRT & Robbins Beta-Binomial e-process canary evaluation.
func (s *Service) RunOrgWaldSPRTEvaluate(ctx context.Context, actor *domain.User, in RunWaldSPRTInput) (domain.WaldSequentialGateRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "waldsequential.evaluate")
	if err != nil {
		return domain.WaldSequentialGateRecord{}, err
	}

	spec := waldsequential.PresetWaldSPRTSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.CanaryName))
	rep, wErr := waldsequential.EvaluateWaldSPRT(spec)
	if wErr != nil {
		return domain.WaldSequentialGateRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, wErr)
	}

	cps := make([]domain.WaldSPRTCheckpointItem, len(rep.Checkpoints))
	for i, cp := range rep.Checkpoints {
		cps[i] = domain.WaldSPRTCheckpointItem{
			WindowIndex:      cp.WindowIndex,
			CumulativeReqs:   cp.CumulativeReqs,
			WindowErrors:     cp.WindowErrors,
			CumulativeErrors: cp.CumulativeErrors,
			LogLikelihoodLLR: cp.LogLikelihoodLLR,
			MixtureEValue:    cp.MixtureEValue,
			DecisionState:    cp.DecisionState,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.WaldSequentialGateRecord{
		GateID:                  rep.GateID + "_" + genID("wl")[3:9],
		OrgID:                   org.OrgID,
		CanaryName:              rep.CanaryName,
		Preset:                  rep.Preset,
		NullErrorRateP0:         rep.NullErrorRateP0,
		AltErrorRateP1:          rep.AltErrorRateP1,
		AlphaTypeI:              rep.AlphaTypeI,
		BetaTypeII:              rep.BetaTypeII,
		LowerAcceptBoundB:       rep.LowerAcceptBoundB,
		UpperRejectBoundA:       rep.UpperRejectBoundA,
		WindowsEvaluated:        rep.WindowsEvaluated,
		StoppingWindow:          rep.StoppingWindow,
		SamplesAtDecision:       rep.SamplesAtDecision,
		FixedHorizonSamples:     rep.FixedHorizonSamples,
		SampleSavingsPct:        rep.SampleSavingsPct,
		TerminalLLR:             rep.TerminalLLR,
		PeakLLR:                 rep.PeakLLR,
		PeakMixtureEValue:       rep.PeakMixtureEValue,
		VilleRejectThreshold:    rep.VilleRejectThreshold,
		WaldThresholdsVerified:  rep.WaldThresholdsVerified,
		VilleMartingaleVerified: rep.VilleMartingaleVerified,
		HealthScorePct:          rep.HealthScorePct,
		Diagnostic:              rep.Diagnostic,
		Checkpoints:             cps,
		Verdict:                 rep.Verdict,
		GateHealthy:             rep.GateHealthy,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		EvaluatedBy:             actor.Email,
		EvaluatedAt:             time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.WaldSequentialGateRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableWaldSequentialGates, rec.GateID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.WaldSequentialGateRecord{}, err
	}

	outcome := "allow"
	if !rec.GateHealthy {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "waldsequential", rec.GateID, "waldsequential.evaluate", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgWaldSequentialGates lists Wald SPRT canary gate records newest-first.
func (s *Service) ListOrgWaldSequentialGates(ctx context.Context, actor *domain.User, orgID string) ([]domain.WaldSequentialGateRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "waldsequential.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.WaldSequentialGateRecord](ctx, s.Core.DB, domain.TableWaldSequentialGates, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].EvaluatedAt.After(items[j].EvaluatedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4: Unscented Kalman Filter (UKF) Sigma-Point Spend Estimator (/billing)
// ============================================================================

// RunKalmanUKFInput configures a Julier-Uhlmann 2n+1 sigma-point FinOps spend estimation run.
type RunKalmanUKFInput struct {
	OrgID         string `json:"org_id"`
	EstimatorName string `json:"estimator_name"`
	Preset        string `json:"preset"`
}

// RunOrgKalmanUKFEstimate executes 7-sigma-point Unscented Kalman Filter spend estimation.
func (s *Service) RunOrgKalmanUKFEstimate(ctx context.Context, actor *domain.User, in RunKalmanUKFInput) (domain.KalmanUKFPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "kalmanukf.estimate")
	if err != nil {
		return domain.KalmanUKFPlanRecord{}, err
	}

	spec := kalmanukf.PresetKalmanUKFSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.EstimatorName))
	rep, kErr := kalmanukf.RunKalmanUKFEstimator(spec)
	if kErr != nil {
		return domain.KalmanUKFPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, kErr)
	}

	epochs := make([]domain.KalmanUKFEpochItem, len(rep.EpochEstimates))
	for i, ep := range rep.EpochEstimates {
		epochs[i] = domain.KalmanUKFEpochItem{
			EpochIndex:       ep.EpochIndex,
			ObservedBurnUSD:  ep.ObservedBurnUSD,
			UKFMeanBurnUSD:   ep.UKFMeanBurnUSD,
			UKFP95BurnUSD:    ep.UKFP95BurnUSD,
			EKFLinearBurnUSD: ep.EKFLinearBurnUSD,
			InnovationNIS:    ep.InnovationNIS,
			ClampedBarPct:    ep.ClampedBarPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.KalmanUKFPlanRecord{
		PlanID:                    rep.PlanID + "_" + genID("uk")[3:9],
		OrgID:                     org.OrgID,
		EstimatorName:             rep.EstimatorName,
		Preset:                    rep.Preset,
		StateDimN:                 rep.StateDimN,
		SigmaPointsCount:          rep.SigmaPointsCount,
		HorizonEpochs:             rep.HorizonEpochs,
		TerminalUKFMeanBurnUSD:    rep.TerminalUKFMeanBurnUSD,
		TerminalUKFStdBurnUSD:     rep.TerminalUKFStdBurnUSD,
		TerminalUKFP95BurnUSD:     rep.TerminalUKFP95BurnUSD,
		TerminalEKFP95BurnUSD:     rep.TerminalEKFP95BurnUSD,
		EKFJensenUnderestimateUSD: rep.EKFJensenUnderestimateUSD,
		SpendCeilingP95USD:        rep.SpendCeilingP95USD,
		CeilingUtilizationPct:     rep.CeilingUtilizationPct,
		ClampedCeilingRingPct:     rep.ClampedCeilingRingPct,
		MeanInnovationNIS:         rep.MeanInnovationNIS,
		CovarianceSPDVerified:     rep.CovarianceSPDVerified,
		NISConsistencyVerified:    rep.NISConsistencyVerified,
		SolvencyScorePct:          rep.SolvencyScorePct,
		Diagnostic:                rep.Diagnostic,
		SigmaPointTerminalBurns:   rep.SigmaPointTerminalBurns,
		EpochEstimates:            epochs,
		Verdict:                   rep.Verdict,
		GateSolvent:               rep.GateSolvent,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		EstimatedBy:               actor.Email,
		EstimatedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.KalmanUKFPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableKalmanUKFPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.KalmanUKFPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateSolvent {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "kalmanukf", rec.PlanID, "kalmanukf.estimate", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgKalmanUKFPlans lists Unscented Kalman Filter spend estimation plans newest-first.
func (s *Service) ListOrgKalmanUKFPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.KalmanUKFPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "kalmanukf.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.KalmanUKFPlanRecord](ctx, s.Core.DB, domain.TableKalmanUKFPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].EstimatedAt.After(items[j].EstimatedAt) })
	return items, nil
}
