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
	"github.com/ericsonweah/rawgo/primitives/choreography"
	"github.com/ericsonweah/rawgo/primitives/hott"
	"github.com/ericsonweah/rawgo/primitives/rhmpc"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/waveletrg"
)

// ============================================================================
// Pillar 1: Homotopy Type Theory / Higher-Inductive State-Merge Verifier (/projects)
// ============================================================================

// RunHoTTPushoutInput configures a Cubical HoTT Higher-Inductive Pushout merge verification.
type RunHoTTPushoutInput struct {
	OrgID     string `json:"org_id"`
	MergeName string `json:"merge_name"`
	Preset    string `json:"preset"`
}

// RunOrgHoTTPushoutVerify executes cubical 2-cell Kan square filling and pi_1 holonomy verification.
func (s *Service) RunOrgHoTTPushoutVerify(ctx context.Context, actor *domain.User, in RunHoTTPushoutInput) (domain.HoTTPushoutProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "hott.verify")
	if err != nil {
		return domain.HoTTPushoutProofRecord{}, err
	}

	rep, err := hott.VerifyHigherInductivePushoutMerge(hott.HoTTPushoutMergeSpec{
		MergeName: strings.TrimSpace(in.MergeName),
		Preset:    strings.TrimSpace(in.Preset),
	})
	if err != nil {
		return domain.HoTTPushoutProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	cells := make([]domain.HoTTCubicalCellItem, len(rep.Cells))
	for i, c := range rep.Cells {
		cells[i] = domain.HoTTCubicalCellItem{
			ConfigKey:       c.ConfigKey,
			BaseOriginVal:   c.BaseOriginVal,
			RegionNorthVal:  c.RegionNorthVal,
			RegionWestVal:   c.RegionWestVal,
			MergedApexVal:   c.MergedApexVal,
			TwoCellFormula:  c.TwoCellFormula,
			SquareCoherent:  c.SquareCoherent,
			ObstructionNote: c.ObstructionNote,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.HoTTPushoutProofRecord{
		ProofID:                 rep.ProofID + "_" + genID("ht")[3:9],
		OrgID:                   org.OrgID,
		MergeName:               rep.MergeName,
		Preset:                  rep.Preset,
		PushoutTypeFormula:      rep.PushoutTypeFormula,
		SquareBoundaryFormula:   rep.SquareBoundaryFormula,
		KanFillerFormula:        rep.KanFillerFormula,
		RegionsJoined:           rep.RegionsJoined,
		CoordinatesChecked:      rep.CoordinatesChecked,
		DeMorganLawsVerified:    rep.DeMorganLawsVerified,
		GroupoidLawsVerified:    rep.GroupoidLawsVerified,
		KanSquareFillable:       rep.KanSquareFillable,
		TrivialPi1Holonomy:      rep.TrivialPi1Holonomy,
		ContractibilityScorePct: rep.ContractibilityScorePct,
		HolonomyLoopWitness:     rep.HolonomyLoopWitness,
		Cells:                   cells,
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
		return domain.HoTTPushoutProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableHoTTPushoutProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.HoTTPushoutProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GatePassed {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "hott_proof", rec.ProofID, "hott.verify", outcome,
		fmt.Sprintf("HoTT cubical pushout %s on %s: kan_fillable=%v pi1_trivial=%v", rec.Verdict, rec.MergeName, rec.KanSquareFillable, rec.TrivialPi1Holonomy))
	return rec, nil
}

// ListOrgHoTTPushoutProofs returns Cubical HoTT pushout proofs ordered newest-first.
func (s *Service) ListOrgHoTTPushoutProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.HoTTPushoutProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "hott.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.HoTTPushoutProofRecord](ctx, s.Core.DB, domain.TableHoTTPushoutProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].VerifiedAt.After(items[j].VerifiedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 2: Model Predictive Control Receding-Horizon Optimizer (/servers)
// ============================================================================

// RunRHMPCOptimizeInput configures receding-horizon Riccati + ADMM host trajectory optimization.
type RunRHMPCOptimizeInput struct {
	OrgID          string  `json:"org_id"`
	ServerID       string  `json:"server_id,omitempty"`
	ControllerName string  `json:"controller_name"`
	Preset         string  `json:"preset"`
	HorizonSteps   int     `json:"horizon_steps,omitempty"`
	MaxDVFSSlewGHz float64 `json:"max_dvfs_slew_ghz,omitempty"`
	QueueCeilingMS float64 `json:"queue_ceiling_ms,omitempty"`
}

// RunOrgRHMPCOptimize computes a receding-horizon Riccati+ADMM trajectory co-evaluated with HostAgent.
func (s *Service) RunOrgRHMPCOptimize(ctx context.Context, actor *domain.User, in RunRHMPCOptimizeInput) (domain.RHMPCPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "rhmpc.optimize")
	if err != nil {
		return domain.RHMPCPlanRecord{}, err
	}

	spec := rhmpc.HostMPCSpec{
		ControllerName: strings.TrimSpace(in.ControllerName),
		Preset:         strings.TrimSpace(in.Preset),
		HorizonSteps:   in.HorizonSteps,
		MaxDVFSSlewGHz: in.MaxDVFSSlewGHz,
		QueueCeilingMS: in.QueueCeilingMS,
	}

	var rep *rhmpc.HostMPCReport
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
			var hResp agent.OptimizeHostRHMPCResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "OptimizeHostRHMPC", agent.OptimizeHostRHMPCReq{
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
		localRep, mErr := rhmpc.OptimizeRecedingHorizonMPC(spec)
		if mErr != nil {
			return domain.RHMPCPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, mErr)
		}
		rep = localRep
	}

	traj := make([]domain.RHMPCStepItem, len(rep.Trajectory))
	for i, st := range rep.Trajectory {
		traj[i] = domain.RHMPCStepItem{
			StepIndex:        st.StepIndex,
			DisturbanceRPS:   st.DisturbanceRPS,
			DVFSFreqGHz:      st.DVFSFreqGHz,
			NVMeQueueWeight:  st.NVMeQueueWeight,
			PrewarmReplicas:  st.PrewarmReplicas,
			PredictedQueueMS: st.PredictedQueueMS,
			PredictedTempC:   st.PredictedTempC,
			StageCostJk:      st.StageCostJk,
			SlewBinding:      st.SlewBinding,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.RHMPCPlanRecord{
		PlanID:                   rep.PlanID + "_" + genID("mp")[3:9],
		OrgID:                    org.OrgID,
		ServerID:                 serverID,
		ControllerName:           rep.ControllerName,
		Preset:                   rep.Preset,
		HorizonSteps:             rep.HorizonSteps,
		MaxDVFSSlewGHz:           rep.MaxDVFSSlewGHz,
		QueueCeilingMS:           rep.QueueCeilingMS,
		RiccatiSpectralRadius:    rep.RiccatiSpectralRadius,
		ADMMIterations:           rep.ADMMIterations,
		ADMMPrimalResidual:       rep.ADMMPrimalResidual,
		ADMMDualResidual:         rep.ADMMDualResidual,
		ADMMConverged:            rep.ADMMConverged,
		OptimalFirstDVFSGHz:      rep.OptimalFirstDVFSGHz,
		OptimalFirstPrewarm:      rep.OptimalFirstPrewarm,
		PeakPredictedQueueMS:     rep.PeakPredictedQueueMS,
		PeakPredictedTempC:       rep.PeakPredictedTempC,
		TotalQuadraticCostJ:      rep.TotalQuadraticCostJ,
		SlewConstraintsRespected: rep.SlewConstraintsRespected,
		StateCorridorSafe:        rep.StateCorridorSafe,
		OptimalityScorePct:       rep.OptimalityScorePct,
		HostAgentVerified:        hostVerified,
		Trajectory:               traj,
		Verdict:                  rep.Verdict,
		GateAllowed:              rep.GateAllowed,
		ProofDigestSHA256:        rep.ProofDigestSHA256,
		ProofHeadHex:             headHex,
		ProofTailHex:             tailHex,
		OptimizedBy:              actor.Email,
		OptimizedAt:              time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.RHMPCPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableRHMPCPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.RHMPCPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateAllowed {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "rhmpc_plan", rec.PlanID, "rhmpc.optimize", outcome,
		fmt.Sprintf("receding-horizon MPC %s on %s: peak_q=%.2fms admm_iters=%d", rec.Verdict, rec.ControllerName, rec.PeakPredictedQueueMS, rec.ADMMIterations))
	return rec, nil
}

// ListOrgRHMPCPlans returns Receding-Horizon MPC plans ordered newest-first.
func (s *Service) ListOrgRHMPCPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.RHMPCPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "rhmpc.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.RHMPCPlanRecord](ctx, s.Core.DB, domain.TableRHMPCPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].OptimizedAt.After(items[j].OptimizedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 3: Renormalization Group & Multi-Scale Wavelet Cascade Analyzer (/observability)
// ============================================================================

// RunWaveletRGScanInput configures Daubechies-D4 Wavelet Leader & RG multifractal cascade detection.
type RunWaveletRGScanInput struct {
	OrgID      string `json:"org_id"`
	StreamName string `json:"stream_name"`
	Preset     string `json:"preset"`
}

// RunOrgWaveletRGScan runs multi-scale Daubechies-D4 DWT, Hurst, and RG cascade analysis.
func (s *Service) RunOrgWaveletRGScan(ctx context.Context, actor *domain.User, in RunWaveletRGScanInput) (domain.WaveletRGScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "waveletrg.scan")
	if err != nil {
		return domain.WaveletRGScanRecord{}, err
	}

	rep, err := waveletrg.AnalyzeWaveletRGCascade(waveletrg.WaveletRGSpec{
		StreamName: strings.TrimSpace(in.StreamName),
		Preset:     strings.TrimSpace(in.Preset),
	})
	if err != nil {
		return domain.WaveletRGScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	bands := make([]domain.WaveletRGBandItem, len(rep.ScaleBands))
	for i, b := range rep.ScaleBands {
		bands[i] = domain.WaveletRGBandItem{
			ScaleIndexJ:       b.ScaleIndexJ,
			TimeResolutionMS:  b.TimeResolutionMS,
			CoefficientsCount: b.CoefficientsCount,
			Log2DetailEnergy:  b.Log2DetailEnergy,
			MaxWaveletLeader:  b.MaxWaveletLeader,
			RGCoarseVarRatio:  b.RGCoarseVarRatio,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.DigestSHA256)

	rec := domain.WaveletRGScanRecord{
		AnalysisID:              rep.AnalysisID + "_" + genID("wr")[3:9],
		OrgID:                   org.OrgID,
		StreamName:              rep.StreamName,
		Preset:                  rep.Preset,
		SampleLengthN:           rep.SampleLengthN,
		DyadicScalesAnalyzed:    rep.DyadicScalesAnalyzed,
		EstimatedHurstExponentH: rep.EstimatedHurstExponentH,
		IntermittencyCumulantC2: rep.IntermittencyCumulantC2,
		SingularityWidthDeltaA:  rep.SingularityWidthDeltaA,
		RGFixedPointDeviation:   rep.RGFixedPointDeviation,
		ParsevalEnergyError:     rep.ParsevalEnergyError,
		ParsevalExactVerified:   rep.ParsevalExactVerified,
		ScaleStabilityScorePct:  rep.ScaleStabilityScorePct,
		CascadeAnomalyDetected:  rep.CascadeAnomalyDetected,
		ScaleBands:              bands,
		Verdict:                 rep.Verdict,
		DigestSHA256:            rep.DigestSHA256,
		DigestHeadHex:           headHex,
		DigestTailHex:           tailHex,
		AnalyzedBy:              actor.Email,
		AnalyzedAt:              time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.WaveletRGScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableWaveletRGScans, rec.AnalysisID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.WaveletRGScanRecord{}, err
	}

	outcome := "allow"
	if rec.CascadeAnomalyDetected {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "waveletrg_scan", rec.AnalysisID, "waveletrg.scan", outcome,
		fmt.Sprintf("Daubechies-D4 Wavelet-RG %s on %s: H=%.4f dAlpha=%.3f", rec.Verdict, rec.StreamName, rec.EstimatedHurstExponentH, rec.SingularityWidthDeltaA))
	return rec, nil
}

// ListOrgWaveletRGScans returns Daubechies-D4 Wavelet-RG scans ordered newest-first.
func (s *Service) ListOrgWaveletRGScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.WaveletRGScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "waveletrg.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.WaveletRGScanRecord](ctx, s.Core.DB, domain.TableWaveletRGScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].AnalyzedAt.After(items[j].AnalyzedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 4: Multiparty Asynchronous Choreographic Projection Compiler (/deployments)
// ============================================================================

// RunChoreographyCompileInput configures MPST global-to-local projection and FIFO verification.
type RunChoreographyCompileInput struct {
	OrgID        string `json:"org_id"`
	EnvID        string `json:"env_id,omitempty"`
	ProtocolName string `json:"protocol_name"`
	Preset       string `json:"preset"`
}

// RunOrgChoreographyCompile projects a multiparty choreography and model-checks FIFO queues via HostAgent.
func (s *Service) RunOrgChoreographyCompile(ctx context.Context, actor *domain.User, in RunChoreographyCompileInput) (domain.ChoreographyProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "choreography.compile")
	if err != nil {
		return domain.ChoreographyProofRecord{}, err
	}

	spec := choreography.ChoreographySpec{
		ProtocolName: strings.TrimSpace(in.ProtocolName),
		Preset:       strings.TrimSpace(in.Preset),
	}

	var rep *choreography.ChoreographyReport
	hostVerified := false
	if srv := s.findFirstOnlineOrgServer(ctx, org.OrgID); srv != nil {
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, *srv); dErr == nil {
			var hResp agent.CompileHostChoreographyResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CompileHostChoreography", agent.CompileHostChoreographyReq{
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
		localRep, cErr := choreography.CompileAndVerifyChoreography(spec)
		if cErr != nil {
			return domain.ChoreographyProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	eps := make([]domain.ChoreographyEndpointItem, len(rep.Endpoints))
	for i, ep := range rep.Endpoints {
		eps[i] = domain.ChoreographyEndpointItem{
			ParticipantRole: ep.ParticipantRole,
			LocalTypeExpr:   ep.LocalTypeExpr,
			ActionDepth:     ep.ActionDepth,
			MergeableValid:  ep.MergeableValid,
			ProjectionError: ep.ProjectionError,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.ChoreographyProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("ch")[3:9],
		OrgID:                     org.OrgID,
		EnvID:                     strings.TrimSpace(in.EnvID),
		ProtocolName:              rep.ProtocolName,
		Preset:                    rep.Preset,
		GlobalChoreographyFormula: rep.GlobalChoreographyFormula,
		ParticipantsCount:         rep.ParticipantsCount,
		ExploredAsyncStates:       rep.ExploredAsyncStates,
		KnowledgeOfChoiceValid:    rep.KnowledgeOfChoiceValid,
		DeadlockFree:              rep.DeadlockFree,
		OrphanMessageFree:         rep.OrphanMessageFree,
		RealizabilityScorePct:     rep.RealizabilityScorePct,
		HostAgentVerified:         hostVerified,
		CounterexampleDiagnostic:  rep.CounterexampleDiagnostic,
		Endpoints:                 eps,
		Verdict:                   rep.Verdict,
		GatePassed:                rep.GatePassed,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		VerifiedBy:                actor.Email,
		VerifiedAt:                time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.ChoreographyProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableChoreographyProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"env_id":      rec.EnvID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.ChoreographyProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GatePassed {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "choreography_proof", rec.ProofID, "choreography.compile", outcome,
		fmt.Sprintf("MPST choreography %s on %s: mergeable=%v orphan_free=%v", rec.Verdict, rec.ProtocolName, rec.KnowledgeOfChoiceValid, rec.OrphanMessageFree))
	return rec, nil
}

// ListOrgChoreographyProofs returns Multiparty Choreographic Projection proofs ordered newest-first.
func (s *Service) ListOrgChoreographyProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.ChoreographyProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "choreography.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ChoreographyProofRecord](ctx, s.Core.DB, domain.TableChoreographyProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].VerifiedAt.After(items[j].VerifiedAt)
	})
	return items, nil
}
