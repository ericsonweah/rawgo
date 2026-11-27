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
	"github.com/ericsonweah/rawgo/primitives/cbf"
	"github.com/ericsonweah/rawgo/primitives/cic"
	"github.com/ericsonweah/rawgo/primitives/koopman"
	"github.com/ericsonweah/rawgo/primitives/relyguarantee"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: Coq/Lean-Style Calculus of Constructions Dependent Proof Kernel (/organizations)
// ============================================================================

// RunCICDependentVerifyInput configures a CIC dependent governance proof-kernel verification.
type RunCICDependentVerifyInput struct {
	OrgID            string `json:"org_id"`
	CertificateLabel string `json:"certificate_label"`
	Preset           string `json:"preset"`
}

// RunOrgCICDependentVerify executes the trusted CIC dependent proof kernel over a governance certificate.
func (s *Service) RunOrgCICDependentVerify(ctx context.Context, actor *domain.User, in RunCICDependentVerifyInput) (domain.CICDependentProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "cic_kernel.verify")
	if err != nil {
		return domain.CICDependentProofRecord{}, err
	}

	rep, err := cic.VerifyDependentGovernanceProof(cic.DependentGovernanceSpec{
		CertificateLabel: strings.TrimSpace(in.CertificateLabel),
		Preset:           strings.TrimSpace(in.Preset),
	})
	if err != nil {
		return domain.CICDependentProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	judg := make([]domain.CICJudgmentItem, len(rep.Judgments))
	for i, j := range rep.Judgments {
		judg[i] = domain.CICJudgmentItem{
			Declaration: j.Declaration,
			TypeFormula: j.TypeFormula,
			Universe:    j.Universe,
			Accepted:    j.Accepted,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.CICDependentProofRecord{
		ProofID:                rep.ProofID + "_" + genID("cc")[3:9],
		OrgID:                  org.OrgID,
		CertificateLabel:       rep.CertificateLabel,
		Preset:                 rep.Preset,
		TheoremStatement:       rep.TheoremStatement,
		ProofTerm:              rep.ProofTerm,
		NormalizedIotaWitness:  rep.NormalizedIotaWitness,
		InductivesChecked:      rep.InductivesChecked,
		ReductionSteps:         rep.ReductionSteps,
		StrictPositivityValid:  rep.StrictPositivityValid,
		ImpredicativePropValid: rep.ImpredicativePropValid,
		BidirectionalTypeValid: rep.BidirectionalTypeValid,
		KernelTrustScorePct:    rep.KernelTrustScorePct,
		RejectionDiagnostic:    rep.RejectionDiagnostic,
		Judgments:              judg,
		Verdict:                rep.Verdict,
		GatePassed:             rep.GatePassed,
		ProofDigestSHA256:      rep.ProofDigestSHA256,
		ProofHeadHex:           headHex,
		ProofTailHex:           tailHex,
		VerifiedBy:             actor.Email,
		VerifiedAt:             time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.CICDependentProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableCICDependentProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.CICDependentProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GatePassed {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "cic_proof", rec.ProofID, "cic_kernel.verify", outcome,
		fmt.Sprintf("CIC dependent proof kernel %s on %s: type_ok=%v positivity=%v", rec.Verdict, rec.CertificateLabel, rec.BidirectionalTypeValid, rec.StrictPositivityValid))
	return rec, nil
}

// ListOrgCICDependentProofs returns CIC dependent governance proof checks ordered newest-first.
func (s *Service) ListOrgCICDependentProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.CICDependentProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "cic_kernel.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.CICDependentProofRecord](ctx, s.Core.DB, domain.TableCICDependentProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].VerifiedAt.After(items[j].VerifiedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 2: Control Barrier Functions (CBF-CLF-QP) Real-Time Safety Filter (/servers)
// ============================================================================

// RunCBFSafetyFilterInput configures real-time CBF-CLF-QP actuation projection.
type RunCBFSafetyFilterInput struct {
	OrgID               string  `json:"org_id"`
	ServerID            string  `json:"server_id,omitempty"`
	FilterName          string  `json:"filter_name"`
	Preset              string  `json:"preset"`
	ClassKAlpha         float64 `json:"class_k_alpha,omitempty"`
	NominalAdmitScale   float64 `json:"nominal_admit_scale,omitempty"`
	NominalCompactBoost float64 `json:"nominal_compact_boost,omitempty"`
}

// RunOrgCBFSafetyFilter projects nominal host actuation through a KKT-verified CBF-CLF-QP co-evaluated on HostAgent.
func (s *Service) RunOrgCBFSafetyFilter(ctx context.Context, actor *domain.User, in RunCBFSafetyFilterInput) (domain.CBFSafetyFilterRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "cbf_filter.evaluate")
	if err != nil {
		return domain.CBFSafetyFilterRecord{}, err
	}

	spec := cbf.HostCBFSafetySpec{
		FilterName:          strings.TrimSpace(in.FilterName),
		Preset:              strings.TrimSpace(in.Preset),
		ClassKAlpha:         in.ClassKAlpha,
		NominalAdmitScale:   in.NominalAdmitScale,
		NominalCompactBoost: in.NominalCompactBoost,
	}

	var rep *cbf.HostCBFSafetyReport
	hostVerified := false
	hostObserved := ""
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
			var hResp agent.EvaluateHostCBFSafetyFilterResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "EvaluateHostCBFSafetyFilter", agent.EvaluateHostCBFSafetyFilterReq{
				Spec: spec,
			}, &hResp, rpc.CallOptions{Version: agent.AgentContractV2})
			_ = cli.Close()
			if rErr == nil && hResp.Report.EvaluationID != "" {
				rep = &hResp.Report
				hostVerified = true
				hostObserved = fmt.Sprintf("host=%s supervised_procs=%d", hResp.HostID, hResp.SupervisedProcs)
			}
		}
	}
	if rep == nil {
		localRep, cErr := cbf.EvaluateHostCBFSafetyFilter(spec)
		if cErr != nil {
			return domain.CBFSafetyFilterRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	bars := make([]domain.CBFBarrierItem, len(rep.Barriers))
	for i, b := range rep.Barriers {
		bars[i] = domain.CBFBarrierItem{
			BarrierName:     b.BarrierName,
			Formula:         b.Formula,
			BarrierValueH:   b.BarrierValueH,
			NominalRateLHS:  b.NominalRateLHS,
			FilteredRateLHS: b.FilteredRateLHS,
			ForwardSafe:     b.ForwardSafe,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.CBFSafetyFilterRecord{
		EvaluationID:          rep.EvaluationID + "_" + genID("cb")[3:9],
		OrgID:                 org.OrgID,
		ServerID:              serverID,
		FilterName:            rep.FilterName,
		Preset:                rep.Preset,
		ObservedCPUPct:        rep.ObservedCPUPct,
		ObservedMemPct:        rep.ObservedMemPct,
		ObservedIOPSPct:       rep.ObservedIOPSPct,
		ClassKAlpha:           rep.ClassKAlpha,
		NominalAdmitU1:        rep.NominalAdmitU1,
		NominalCompactU2:      rep.NominalCompactU2,
		SafeFilteredAdmitU1:   rep.SafeFilteredAdmitU1,
		SafeFilteredCompactU2: rep.SafeFilteredCompactU2,
		CLFRelaxationSlack:    rep.CLFRelaxationSlack,
		InterventionL2Norm:    rep.InterventionL2Norm,
		SafetyMarginPct:       rep.SafetyMarginPct,
		QPFeasible:            rep.QPFeasible,
		KKTOptimalVerified:    rep.KKTOptimalVerified,
		ForwardInvariantSafe:  rep.ForwardInvariantSafe,
		HostAgentVerified:     hostVerified,
		HostAgentObserved:     hostObserved,
		ActiveBarriers:        rep.ActiveBarriers,
		Barriers:              bars,
		Verdict:               rep.Verdict,
		GateAllowed:           rep.GateAllowed,
		ProofDigestSHA256:     rep.ProofDigestSHA256,
		ProofHeadHex:          headHex,
		ProofTailHex:          tailHex,
		EvaluatedBy:           actor.Email,
		EvaluatedAt:           time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.CBFSafetyFilterRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableCBFSafetyFilters, rec.EvaluationID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.CBFSafetyFilterRecord{}, err
	}

	outcome := "allow"
	if !rec.GateAllowed {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "cbf_filter", rec.EvaluationID, "cbf_filter.evaluate", outcome,
		fmt.Sprintf("CBF-CLF-QP %s on %s: ||u*-u_nom||=%.4f kkt=%v", rec.Verdict, rec.FilterName, rec.InterventionL2Norm, rec.KKTOptimalVerified))
	return rec, nil
}

// ListOrgCBFSafetyFilters returns CBF-CLF-QP evaluations ordered newest-first.
func (s *Service) ListOrgCBFSafetyFilters(ctx context.Context, actor *domain.User, orgID string) ([]domain.CBFSafetyFilterRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "cbf_filter.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.CBFSafetyFilterRecord](ctx, s.Core.DB, domain.TableCBFSafetyFilters, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].EvaluatedAt.After(items[j].EvaluatedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 3: Extended Dynamic Mode Decomposition & Koopman Predictor (/observability)
// ============================================================================

// RunKoopmanForecastInput configures EDMD Koopman spectral analysis and multi-step forecasting.
type RunKoopmanForecastInput struct {
	OrgID            string  `json:"org_id"`
	ObservableWindow string  `json:"observable_window"`
	Preset           string  `json:"preset"`
	ForecastSteps    int     `json:"forecast_steps,omitempty"`
	SaturationQueue  float64 `json:"saturation_queue_ms,omitempty"`
}

// RunOrgKoopmanForecast lifts nonlinear telemetry into Hermite observables and computes the Koopman spectrum.
func (s *Service) RunOrgKoopmanForecast(ctx context.Context, actor *domain.User, in RunKoopmanForecastInput) (domain.KoopmanForecastRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "koopman.forecast")
	if err != nil {
		return domain.KoopmanForecastRecord{}, err
	}

	rep, err := koopman.ForecastTelemetryKoopmanSpectrum(koopman.KoopmanSpectralSpec{
		ObservableWindow: strings.TrimSpace(in.ObservableWindow),
		Preset:           strings.TrimSpace(in.Preset),
		ForecastSteps:    in.ForecastSteps,
		SaturationQueue:  in.SaturationQueue,
	})
	if err != nil {
		return domain.KoopmanForecastRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	modes := make([]domain.KoopmanModeItem, len(rep.Eigenmodes))
	for i, m := range rep.Eigenmodes {
		modes[i] = domain.KoopmanModeItem{
			ModeIndex:        m.ModeIndex,
			RealPart:         m.RealPart,
			ImagPart:         m.ImagPart,
			Modulus:          m.Modulus,
			GrowthRatePerSec: m.GrowthRatePerSec,
			FrequencyHz:      m.FrequencyHz,
			Classification:   m.Classification,
		}
	}
	hor := make([]domain.KoopmanHorizonItem, len(rep.ForecastHorizon))
	for i, h := range rep.ForecastHorizon {
		hor[i] = domain.KoopmanHorizonItem{
			HorizonStep:      h.HorizonStep,
			PredictedLoadPct: h.PredictedLoadPct,
			PredictedQueueMS: h.PredictedQueueMS,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.DigestSHA256)

	rec := domain.KoopmanForecastRecord{
		ForecastID:                rep.ForecastID + "_" + genID("kp")[3:9],
		OrgID:                     org.OrgID,
		ObservableWindow:          rep.ObservableWindow,
		Preset:                    rep.Preset,
		DictionaryObservables:     rep.DictionaryObservables,
		SnapshotPairsCount:        rep.SnapshotPairsCount,
		DynamicSpectralRadius:     rep.DynamicSpectralRadius,
		SpectralRadiusBarPct:      rep.SpectralRadiusBarPct,
		MaxContinuousGrowthPerSec: rep.MaxContinuousGrowthPerSec,
		DominantFrequencyHz:       rep.DominantFrequencyHz,
		CurrentQueueMS:            rep.CurrentQueueMS,
		ForecastPeakQueueMS:       rep.ForecastPeakQueueMS,
		BreachHorizonStep:         rep.BreachHorizonStep,
		TraceConservationVerified: rep.TraceConservationVerified,
		StabilityScorePct:         rep.StabilityScorePct,
		InstabilityDetected:       rep.InstabilityDetected,
		Eigenmodes:                modes,
		ForecastHorizon:           hor,
		Verdict:                   rep.Verdict,
		DigestSHA256:              rep.DigestSHA256,
		DigestHeadHex:             headHex,
		DigestTailHex:             tailHex,
		EvaluatedBy:               actor.Email,
		EvaluatedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.KoopmanForecastRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableKoopmanForecasts, rec.ForecastID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.KoopmanForecastRecord{}, err
	}

	outcome := "allow"
	if rec.InstabilityDetected {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "koopman_forecast", rec.ForecastID, "koopman.forecast", outcome,
		fmt.Sprintf("EDMD Koopman %s on %s: rho=%.4f peak_q=%.2fms", rec.Verdict, rec.ObservableWindow, rec.DynamicSpectralRadius, rec.ForecastPeakQueueMS))
	return rec, nil
}

// ListOrgKoopmanForecasts returns EDMD Koopman spectral forecasts ordered newest-first.
func (s *Service) ListOrgKoopmanForecasts(ctx context.Context, actor *domain.User, orgID string) ([]domain.KoopmanForecastRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "koopman.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.KoopmanForecastRecord](ctx, s.Core.DB, domain.TableKoopmanForecasts, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].EvaluatedAt.After(items[j].EvaluatedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 4: Rely-Guarantee & Concurrent Kleene Algebra Verifier (/deployments)
// ============================================================================

// RunRelyGuaranteeInput configures Jones Rely-Guarantee compositional interference verification.
type RunRelyGuaranteeInput struct {
	OrgID            string `json:"org_id"`
	EnvID            string `json:"env_id,omitempty"`
	ChoreographyName string `json:"choreography_name"`
	Preset           string `json:"preset"`
}

// RunOrgRelyGuaranteeVerify verifies compositional Rely-Guarantee quintuples co-checked with HostAgent.
func (s *Service) RunOrgRelyGuaranteeVerify(ctx context.Context, actor *domain.User, in RunRelyGuaranteeInput) (domain.RelyGuaranteeProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "relyguarantee.verify")
	if err != nil {
		return domain.RelyGuaranteeProofRecord{}, err
	}

	spec := relyguarantee.RelyGuaranteeSpec{
		ChoreographyName: strings.TrimSpace(in.ChoreographyName),
		Preset:           strings.TrimSpace(in.Preset),
	}

	var rep *relyguarantee.RelyGuaranteeReport
	hostVerified := false
	if srv := s.findFirstOnlineOrgServer(ctx, org.OrgID); srv != nil {
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, *srv); dErr == nil {
			var hResp agent.VerifyHostRelyGuaranteeResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "VerifyHostRelyGuarantee", agent.VerifyHostRelyGuaranteeReq{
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
		localRep, rErr := relyguarantee.VerifyConcurrentMigrationInterference(spec)
		if rErr != nil {
			return domain.RelyGuaranteeProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, rErr)
		}
		rep = localRep
	}

	ws := make([]domain.RGWorkerItem, len(rep.WorkerSummaries))
	for i, w := range rep.WorkerSummaries {
		ws[i] = domain.RGWorkerItem{
			WorkerName:           w.WorkerName,
			RelyFormula:          w.RelyFormula,
			GuaranteeFormula:     w.GuaranteeFormula,
			PreStableUnderRely:   w.PreStableUnderRely,
			InvStableUnderRely:   w.InvStableUnderRely,
			ActionsConformToGuar: w.ActionsConformToGuar,
		}
	}
	ps := make([]domain.RGPairItem, len(rep.PairChecks))
	for i, p := range rep.PairChecks {
		ps[i] = domain.RGPairItem{
			FromWorker:      p.FromWorker,
			ToWorker:        p.ToWorker,
			CoContained:     p.CoContained,
			ViolatingAction: p.ViolatingAction,
			BeforeState:     p.BeforeState,
			AfterState:      p.AfterState,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.RelyGuaranteeProofRecord{
		ProofID:                rep.ProofID + "_" + genID("rg")[3:9],
		OrgID:                  org.OrgID,
		EnvID:                  strings.TrimSpace(in.EnvID),
		ChoreographyName:       rep.ChoreographyName,
		Preset:                 rep.Preset,
		StateSpaceSize:         rep.StateSpaceSize,
		WorkersVerified:        rep.WorkersVerified,
		OrderedPairsChecked:    rep.OrderedPairsChecked,
		AllPrePostStable:       rep.AllPrePostStable,
		AllGuaranteesRespected: rep.AllGuaranteesRespected,
		AllPairsNonInterfering: rep.AllPairsNonInterfering,
		CKAExchangeLawVerified: rep.CKAExchangeLawVerified,
		CompositionalScorePct:  rep.CompositionalScorePct,
		HostAgentVerified:      hostVerified,
		FailureSummary:         rep.FailureSummary,
		WorkerSummaries:        ws,
		PairChecks:             ps,
		Verdict:                rep.Verdict,
		GatePassed:             rep.GatePassed,
		ProofDigestSHA256:      rep.ProofDigestSHA256,
		ProofHeadHex:           headHex,
		ProofTailHex:           tailHex,
		VerifiedBy:             actor.Email,
		VerifiedAt:             time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.RelyGuaranteeProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableRelyGuaranteeProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"env_id":      rec.EnvID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.RelyGuaranteeProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GatePassed {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "relyguarantee_proof", rec.ProofID, "relyguarantee.verify", outcome,
		fmt.Sprintf("rely-guarantee %s on %s: non_interfering=%v stable=%v", rec.Verdict, rec.ChoreographyName, rec.AllPairsNonInterfering, rec.AllPrePostStable))
	return rec, nil
}

// ListOrgRelyGuaranteeProofs returns Rely-Guarantee compositional proofs ordered newest-first.
func (s *Service) ListOrgRelyGuaranteeProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.RelyGuaranteeProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "relyguarantee.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.RelyGuaranteeProofRecord](ctx, s.Core.DB, domain.TableRelyGuaranteeProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].VerifiedAt.After(items[j].VerifiedAt)
	})
	return items, nil
}
