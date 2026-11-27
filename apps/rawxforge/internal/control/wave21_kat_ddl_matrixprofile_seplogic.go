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
	"github.com/ericsonweah/rawgo/primitives/ddl"
	"github.com/ericsonweah/rawgo/primitives/kat"
	"github.com/ericsonweah/rawgo/primitives/matrixprofile"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/seplogic"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: Kleene Algebra with Tests / NetKAT Packet Equivalence Prover (/networking)
// ============================================================================

// RunKATPacketVerifyInput configures a NetKAT packet-history equivalence & loop-freedom check.
type RunKATPacketVerifyInput struct {
	OrgID        string `json:"org_id"`
	EnvID        string `json:"env_id,omitempty"`
	PipelineName string `json:"pipeline_name"`
	Preset       string `json:"preset"`
	MaxHops      int    `json:"max_hops,omitempty"`
}

// RunOrgKATPacketVerify runs coalgebraic NetKAT bisimulation equivalence and multi-hop loop verification.
func (s *Service) RunOrgKATPacketVerify(ctx context.Context, actor *domain.User, in RunKATPacketVerifyInput) (domain.KATPacketProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "kat_packet.verify")
	if err != nil {
		return domain.KATPacketProofRecord{}, err
	}

	rep, err := kat.VerifyPacketPipelineNetKAT(kat.NetKATPipelineSpec{
		PipelineName: strings.TrimSpace(in.PipelineName),
		Preset:       strings.TrimSpace(in.Preset),
		MaxHops:      in.MaxHops,
	})
	if err != nil {
		return domain.KATPacketProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	laws := make([]domain.KATLawCheckItem, len(rep.AlgebraicLaws))
	for i, lw := range rep.AlgebraicLaws {
		laws[i] = domain.KATLawCheckItem{
			LawName:  lw.LawName,
			Equation: lw.Equation,
			Verified: lw.Verified,
		}
	}
	hops := make([]domain.KATHopItem, len(rep.WitnessTrace))
	for i, h := range rep.WitnessTrace {
		hops[i] = domain.KATHopItem{
			HopIndex:  h.HopIndex,
			Valuation: h.Valuation,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.KATPacketProofRecord{
		ProofID:              rep.ProofID + "_" + genID("kt")[3:9],
		OrgID:                org.OrgID,
		EnvID:                strings.TrimSpace(in.EnvID),
		PipelineName:         rep.PipelineName,
		Preset:               rep.Preset,
		LHSPolicyExpr:        rep.LHSPolicyExpr,
		RHSPolicyExpr:        rep.RHSPolicyExpr,
		CompleteAtomsChecked: rep.CompleteAtomsChecked,
		LHSHistoriesCount:    rep.LHSHistoriesCount,
		RHSHistoriesCount:    rep.RHSHistoriesCount,
		BisimilarEquivalent:  rep.BisimilarEquivalent,
		LoopFree:             rep.LoopFree,
		WaypointIsolated:     rep.WaypointIsolated,
		AssuranceScorePct:    rep.AssuranceScorePct,
		DifferingSide:        rep.DifferingSide,
		WitnessTrace:         hops,
		AlgebraicLaws:        laws,
		Verdict:              rep.Verdict,
		GatePassed:           rep.GatePassed,
		ProofDigestSHA256:    rep.ProofDigestSHA256,
		ProofHeadHex:         headHex,
		ProofTailHex:         tailHex,
		VerifiedBy:           actor.Email,
		VerifiedAt:           time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.KATPacketProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableKATPacketProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"env_id":      rec.EnvID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.KATPacketProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GatePassed {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "kat_proof", rec.ProofID, "kat_packet.verify", outcome,
		fmt.Sprintf("netkat equivalence %s on %s: bisimilar=%v loop_free=%v", rec.Verdict, rec.PipelineName, rec.BisimilarEquivalent, rec.LoopFree))
	return rec, nil
}

// ListOrgKATPacketProofs returns NetKAT packet proofs ordered newest-first.
func (s *Service) ListOrgKATPacketProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.KATPacketProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "kat_packet.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.KATPacketProofRecord](ctx, s.Core.DB, domain.TableKATPacketProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].VerifiedAt.After(items[j].VerifiedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 2: Differential Dynamic Logic (dL) Hybrid Cyber-Physical Safety Prover (/servers)
// ============================================================================

// RunDDLHybridVerifyInput configures a dL continuous ODE + discrete DVFS safety proof.
type RunDDLHybridVerifyInput struct {
	OrgID             string  `json:"org_id"`
	ServerID          string  `json:"server_id,omitempty"`
	SystemName        string  `json:"system_name"`
	Preset            string  `json:"preset"`
	ThrottleSetpointC float64 `json:"throttle_setpoint_c,omitempty"`
	PollingPeriodSec  float64 `json:"polling_period_sec,omitempty"`
	CriticalTempC     float64 `json:"critical_temp_c,omitempty"`
}

// RunOrgDDLHybridVerify executes Differential Dynamic Logic hybrid safety verification co-checked on HostAgent.
func (s *Service) RunOrgDDLHybridVerify(ctx context.Context, actor *domain.User, in RunDDLHybridVerifyInput) (domain.DDLHybridProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "ddl_hybrid.verify")
	if err != nil {
		return domain.DDLHybridProofRecord{}, err
	}

	spec := ddl.HybridThermalSafetySpec{
		SystemName:        strings.TrimSpace(in.SystemName),
		Preset:            strings.TrimSpace(in.Preset),
		ThrottleSetpointC: in.ThrottleSetpointC,
		PollingPeriodSec:  in.PollingPeriodSec,
		CriticalTempC:     in.CriticalTempC,
	}

	var rep *ddl.HybridSafetyProofReport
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
			var hResp agent.VerifyHostDDLHybridSafetyResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "VerifyHostDDLHybridSafety", agent.VerifyHostDDLHybridSafetyReq{
				Spec: spec,
			}, &hResp, rpc.CallOptions{Version: agent.AgentContractV2})
			_ = cli.Close()
			if rErr == nil && hResp.Report.ProofID != "" {
				rep = &hResp.Report
				hostVerified = true
				hostObserved = fmt.Sprintf("host=%s supervised_procs=%d", hResp.HostID, hResp.SupervisedProcs)
			}
		}
	}
	if rep == nil {
		localRep, lErr := ddl.VerifyHybridThermalPowerSafety(spec)
		if lErr != nil {
			return domain.DDLHybridProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, lErr)
		}
		rep = localRep
	}

	obls := make([]domain.DDLObligationItem, len(rep.Obligations))
	for i, o := range rep.Obligations {
		obls[i] = domain.DDLObligationItem{
			RuleName:   o.RuleName,
			Sequent:    o.Sequent,
			Discharged: o.Discharged,
			Detail:     o.Detail,
		}
	}
	traj := make([]domain.DDLTrajectoryItem, len(rep.Trajectory))
	for i, tr := range rep.Trajectory {
		traj[i] = domain.DDLTrajectoryItem{
			TimeSec:        tr.TimeSec,
			TempC:          tr.TempC,
			UpperBoundTemp: tr.UpperBoundTemp,
			PowerWatts:     tr.PowerWatts,
			Mode:           tr.Mode,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.DDLHybridProofRecord{
		ProofID:                    rep.ProofID + "_" + genID("dl")[3:9],
		OrgID:                      org.OrgID,
		ServerID:                   serverID,
		SystemName:                 rep.SystemName,
		Preset:                     rep.Preset,
		HybridProgramFormula:       rep.HybridProgramFormula,
		LoopInvariantFormula:       rep.LoopInvariantFormula,
		ThrottleSetpointC:          rep.ThrottleSetpointC,
		PollingPeriodSec:           rep.PollingPeriodSec,
		CriticalTempC:              rep.CriticalTempC,
		BreakerLimitWatts:          rep.BreakerLimitWatts,
		WorstCasePeakTempC:         rep.WorstCasePeakTempC,
		ThermalMarginC:             rep.ThermalMarginC,
		BoundaryLieDerivativeCPerS: rep.BoundaryLieDerivativeCPerS,
		InductiveInitValid:         rep.InductiveInitValid,
		DiscreteCtrlValid:          rep.DiscreteCtrlValid,
		DifferentialBarrierValid:   rep.DifferentialBarrierValid,
		InterSampleEnvelopeValid:   rep.InterSampleEnvelopeValid,
		BreachTimeSec:              rep.BreachTimeSec,
		SafetyScorePct:             rep.SafetyScorePct,
		HostAgentVerified:          hostVerified,
		HostAgentObserved:          hostObserved,
		Obligations:                obls,
		Trajectory:                 traj,
		Verdict:                    rep.Verdict,
		GateAllowed:                rep.GateAllowed,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		VerifiedBy:                 actor.Email,
		VerifiedAt:                 time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.DDLHybridProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableDDLHybridProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.DDLHybridProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateAllowed {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "ddl_proof", rec.ProofID, "ddl_hybrid.verify", outcome,
		fmt.Sprintf("dL hybrid safety %s on %s: peak=%.2f°C margin=%+.2f°C", rec.Verdict, rec.SystemName, rec.WorstCasePeakTempC, rec.ThermalMarginC))
	return rec, nil
}

// ListOrgDDLHybridProofs returns Differential Dynamic Logic safety proofs ordered newest-first.
func (s *Service) ListOrgDDLHybridProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.DDLHybridProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "ddl_hybrid.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.DDLHybridProofRecord](ctx, s.Core.DB, domain.TableDDLHybridProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].VerifiedAt.After(items[j].VerifiedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 3: Matrix Profile / STOMP Subsequence Motif & Discord Detector (/observability)
// ============================================================================

// RunMatrixProfileDetectInput configures STOMP z-normalized subsequence motif & discord discovery.
type RunMatrixProfileDetectInput struct {
	OrgID            string  `json:"org_id"`
	StreamLabel      string  `json:"stream_label"`
	Preset           string  `json:"preset"`
	WindowLengthM    int     `json:"window_length_m,omitempty"`
	DiscordThreshold float64 `json:"discord_threshold,omitempty"`
}

// RunOrgMatrixProfileDetect runs FFT-MASS + STOMP Matrix Profile subsequence discord discovery.
func (s *Service) RunOrgMatrixProfileDetect(ctx context.Context, actor *domain.User, in RunMatrixProfileDetectInput) (domain.MatrixProfileDiscordRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "matrixprofile.detect")
	if err != nil {
		return domain.MatrixProfileDiscordRecord{}, err
	}

	rep, err := matrixprofile.AnalyzeLatencyWaveformMatrixProfile(matrixprofile.MatrixProfileAnomalySpec{
		StreamLabel:      strings.TrimSpace(in.StreamLabel),
		Preset:           strings.TrimSpace(in.Preset),
		WindowLengthM:    in.WindowLengthM,
		DiscordThreshold: in.DiscordThreshold,
	})
	if err != nil {
		return domain.MatrixProfileDiscordRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	matches := make([]domain.MatrixProfileMatchItem, len(rep.Matches))
	for i, m := range rep.Matches {
		matches[i] = domain.MatrixProfileMatchItem{
			Kind:             m.Kind,
			StartIndex:       m.StartIndex,
			NearestNeighbor:  m.NearestNeighbor,
			ZNormDistance:    m.ZNormDistance,
			SubsequenceMean:  m.SubsequenceMean,
			SubsequenceSigma: m.SubsequenceSigma,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.DigestSHA256)

	rec := domain.MatrixProfileDiscordRecord{
		AnalysisID:            rep.AnalysisID + "_" + genID("mp")[3:9],
		OrgID:                 org.OrgID,
		StreamLabel:           rep.StreamLabel,
		Preset:                rep.Preset,
		SeriesLengthN:         rep.SeriesLengthN,
		WindowLengthM:         rep.WindowLengthM,
		ExclusionZone:         rep.ExclusionZone,
		GlobalSeriesMaxMS:     rep.GlobalSeriesMaxMS,
		StaticP99CeilingMS:    rep.StaticP99CeilingMS,
		StaticThresholdEvaded: rep.StaticThresholdEvaded,
		TopDiscordDistance:    rep.TopDiscordDistance,
		TopDiscordIndex:       rep.TopDiscordIndex,
		PrimaryMotifDistance:  rep.PrimaryMotifDistance,
		PrimaryMotifPair:      rep.PrimaryMotifPair,
		DiscordThreshold:      rep.DiscordThreshold,
		ProfileExactVerified:  rep.ProfileExactVerified,
		RegularityScorePct:    rep.RegularityScorePct,
		DiscordDetected:       rep.DiscordDetected,
		Matches:               matches,
		Verdict:               rep.Verdict,
		DigestSHA256:          rep.DigestSHA256,
		DigestHeadHex:         headHex,
		DigestTailHex:         tailHex,
		EvaluatedBy:           actor.Email,
		EvaluatedAt:           time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.MatrixProfileDiscordRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableMatrixProfileDiscords, rec.AnalysisID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.MatrixProfileDiscordRecord{}, err
	}

	outcome := "allow"
	if rec.DiscordDetected {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "matrixprofile_scan", rec.AnalysisID, "matrixprofile.detect", outcome,
		fmt.Sprintf("STOMP matrix profile %s on %s: m=%d top_discord=%.3f@%d", rec.Verdict, rec.StreamLabel, rec.WindowLengthM, rec.TopDiscordDistance, rec.TopDiscordIndex))
	return rec, nil
}

// ListOrgMatrixProfileDiscords returns STOMP Matrix Profile waveform scans ordered newest-first.
func (s *Service) ListOrgMatrixProfileDiscords(ctx context.Context, actor *domain.User, orgID string) ([]domain.MatrixProfileDiscordRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "matrixprofile.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.MatrixProfileDiscordRecord](ctx, s.Core.DB, domain.TableMatrixProfileDiscords, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].EvaluatedAt.After(items[j].EvaluatedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 4: Separation Logic / Heap-Frame Resource Ownership Verifier (/deployments)
// ============================================================================

// RunSepLogicFrameVerifyInput configures Concurrent Separation Logic heap-frame verification.
type RunSepLogicFrameVerifyInput struct {
	OrgID      string `json:"org_id"`
	EnvID      string `json:"env_id,omitempty"`
	BundleName string `json:"bundle_name"`
	Preset     string `json:"preset"`
}

// RunOrgSepLogicFrameVerify executes Reynolds/O'Hearn Separation Logic frame verification co-checked on HostAgent.
func (s *Service) RunOrgSepLogicFrameVerify(ctx context.Context, actor *domain.User, in RunSepLogicFrameVerifyInput) (domain.SepLogicFrameProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "seplogic_frame.verify")
	if err != nil {
		return domain.SepLogicFrameProofRecord{}, err
	}

	spec := seplogic.WorkloadSeparationSpec{
		BundleName: strings.TrimSpace(in.BundleName),
		Preset:     strings.TrimSpace(in.Preset),
	}

	var rep *seplogic.SeparationProofReport
	hostVerified := false
	if srv := s.findFirstOnlineOrgServer(ctx, org.OrgID); srv != nil {
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, *srv); dErr == nil {
			var hResp agent.VerifyHostSepLogicFrameResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "VerifyHostSepLogicFrame", agent.VerifyHostSepLogicFrameReq{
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
		localRep, sErr := seplogic.VerifyWorkloadResourceSeparation(spec)
		if sErr != nil {
			return domain.SepLogicFrameProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, sErr)
		}
		rep = localRep
	}

	derivs := make([]domain.SepLogicStepItem, len(rep.FrameDerivations))
	for i, d := range rep.FrameDerivations {
		derivs[i] = domain.SepLogicStepItem{
			StepIndex:       d.StepIndex,
			Command:         d.Command,
			PreFootprint:    d.PreFootprint,
			PostFootprint:   d.PostFootprint,
			PreservedFrameR: d.PreservedFrameR,
			Valid:           d.Valid,
			Violation:       d.Violation,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.SepLogicFrameProofRecord{
		ProofID:                  rep.ProofID + "_" + genID("sl")[3:9],
		OrgID:                    org.OrgID,
		EnvID:                    strings.TrimSpace(in.EnvID),
		BundleName:               rep.BundleName,
		Preset:                   rep.Preset,
		GlobalPreHeapFormula:     rep.GlobalPreHeapFormula,
		GlobalPostHeapFormula:    rep.GlobalPostHeapFormula,
		MagicWandHandoffFormula:  rep.MagicWandHandoffFormula,
		WorkloadsCount:           rep.WorkloadsCount,
		SpatialHeapletsCount:     rep.SpatialHeapletsCount,
		DisjointConjunctionValid: rep.DisjointConjunctionValid,
		FractionalReadShareValid: rep.FractionalReadShareValid,
		FrameRulePreserved:       rep.FrameRulePreserved,
		UseAfterFreeSafe:         rep.UseAfterFreeSafe,
		ZeroDanglingLeaks:        rep.ZeroDanglingLeaks,
		OwnershipScorePct:        rep.OwnershipScorePct,
		HostAgentVerified:        hostVerified,
		SpatialCollisions:        rep.SpatialCollisions,
		FrameDerivations:         derivs,
		Verdict:                  rep.Verdict,
		GatePassed:               rep.GatePassed,
		ProofDigestSHA256:        rep.ProofDigestSHA256,
		ProofHeadHex:             headHex,
		ProofTailHex:             tailHex,
		VerifiedBy:               actor.Email,
		VerifiedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.SepLogicFrameProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSepLogicFrameProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"env_id":      rec.EnvID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.SepLogicFrameProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GatePassed {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "seplogic_proof", rec.ProofID, "seplogic_frame.verify", outcome,
		fmt.Sprintf("separation logic %s on %s: disjoint=%v frame_ok=%v", rec.Verdict, rec.BundleName, rec.DisjointConjunctionValid, rec.FrameRulePreserved))
	return rec, nil
}

// ListOrgSepLogicFrameProofs returns Separation Logic heap-frame proofs ordered newest-first.
func (s *Service) ListOrgSepLogicFrameProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.SepLogicFrameProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "seplogic_frame.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.SepLogicFrameProofRecord](ctx, s.Core.DB, domain.TableSepLogicFrameProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].VerifiedAt.After(items[j].VerifiedAt)
	})
	return items, nil
}
