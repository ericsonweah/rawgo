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
	"github.com/ericsonweah/rawgo/primitives/byzquorum"
	"github.com/ericsonweah/rawgo/primitives/conformal"
	"github.com/ericsonweah/rawgo/primitives/dpor"
	"github.com/ericsonweah/rawgo/primitives/farkasdual"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: Asymmetric Byzantine Quorum B^3 Verifier (/servers + HostAgent)
// ============================================================================

// RunByzQuorumVerifyInput configures a Cachin-Tackmann B^3 quorum verification.
type RunByzQuorumVerifyInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ClusterName string `json:"cluster_name"`
	Preset      string `json:"preset"`
}

// RunOrgByzQuorumVerify verifies asymmetric quorum intersection co-evaluated with HostAgent.
func (s *Service) RunOrgByzQuorumVerify(ctx context.Context, actor *domain.User, in RunByzQuorumVerifyInput) (domain.ByzQuorumProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "byzquorum.verify")
	if err != nil {
		return domain.ByzQuorumProofRecord{}, err
	}

	spec := byzquorum.PresetAsymmetricQuorumSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ClusterName))
	var rep *byzquorum.AsymmetricQuorumReport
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
			var hResp agent.VerifyHostByzantineQuorumResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "VerifyHostByzantineQuorum", agent.VerifyHostByzantineQuorumReq{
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
		localRep, bErr := byzquorum.VerifyAsymmetricByzantineQuorum(spec)
		if bErr != nil {
			return domain.ByzQuorumProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, bErr)
		}
		rep = localRep
	}

	pairs := make([]domain.ByzQuorumPairItem, len(rep.PairAudits))
	for i, p := range rep.PairAudits {
		pairs[i] = domain.ByzQuorumPairItem{
			PairLabel:        p.PairLabel,
			QuorumALabel:     "{" + strings.Join(p.QuorumA, ",") + "}",
			QuorumBLabel:     "{" + strings.Join(p.QuorumB, ",") + "}",
			RawOverlapCount:  p.RawOverlapCount,
			HonestOverlapMin: p.HonestOverlapMin,
			SafeB3Consistent: p.SafeB3Consistent,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.ByzQuorumProofRecord{
		ProofID:                rep.ProofID + "_" + genID("bq")[3:9],
		OrgID:                  org.OrgID,
		ServerID:               serverID,
		ClusterName:            rep.ClusterName,
		Preset:                 rep.Preset,
		UniverseSize:           rep.UniverseSize,
		MaxByzantineFaults:     rep.MaxByzantineFaults,
		MinimalQuorumsCount:    rep.MinimalQuorumsCount,
		PairsEvaluated:         rep.PairsEvaluated,
		DisjointOrUnsafePairs:  rep.DisjointOrUnsafePairs,
		MinHonestOverlap:       rep.MinHonestOverlap,
		IntactHonestNodes:      rep.IntactHonestNodes,
		LivenessAvailable:      rep.LivenessAvailable,
		B3SafetyVerified:       rep.B3SafetyVerified,
		ResilienceScorePct:     rep.ResilienceScorePct,
		HostAgentVerified:      hostVerified,
		WitnessConflictFormula: rep.WitnessConflictFormula,
		Diagnostic:             rep.Diagnostic,
		PairAudits:             pairs,
		Verdict:                rep.Verdict,
		GateAllowed:            rep.GateAllowed,
		ProofDigestSHA256:      rep.ProofDigestSHA256,
		ProofHeadHex:           headHex,
		ProofTailHex:           tailHex,
		VerifiedBy:             actor.Email,
		VerifiedAt:             time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.ByzQuorumProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableByzQuorumProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.ByzQuorumProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateAllowed {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "byzquorum_proof", rec.ProofID, "byzquorum.verify", outcome,
		fmt.Sprintf("Asymmetric Byzantine Quorum %s on %s: min_honest_overlap=%d unsafe_pairs=%d host_agent=%v", rec.Verdict, rec.ClusterName, rec.MinHonestOverlap, rec.DisjointOrUnsafePairs, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgByzQuorumProofs returns Asymmetric Byzantine Quorum B^3 proofs newest-first.
func (s *Service) ListOrgByzQuorumProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.ByzQuorumProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "byzquorum.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ByzQuorumProofRecord](ctx, s.Core.DB, domain.TableByzQuorumProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].VerifiedAt.After(items[j].VerifiedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 2: DPOR & Mazurkiewicz Trace Concurrency Verifier (/networking)
// ============================================================================

// RunDPORVerifyInput configures a DPOR Mazurkiewicz concurrency check.
type RunDPORVerifyInput struct {
	OrgID        string `json:"org_id"`
	ProtocolName string `json:"protocol_name"`
	Preset       string `json:"preset"`
}

// RunOrgDPORVerify explores minimal Mazurkiewicz trace classes via DPOR sleep sets.
func (s *Service) RunOrgDPORVerify(ctx context.Context, actor *domain.User, in RunDPORVerifyInput) (domain.DPORConcurrencyProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "dpor.verify")
	if err != nil {
		return domain.DPORConcurrencyProofRecord{}, err
	}

	spec := dpor.PresetConcurrencySpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ProtocolName))
	rep, err := dpor.VerifyDPORConcurrency(spec)
	if err != nil {
		return domain.DPORConcurrencyProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	classes := make([]domain.DPORTraceClassItem, len(rep.ExploredClasses))
	for i, c := range rep.ExploredClasses {
		classes[i] = domain.DPORTraceClassItem{
			ClassIndex:     c.ClassIndex,
			ScheduleWord:   c.ScheduleWord,
			OriginFinalVal: c.OriginFinalVal,
			CacheFinalVal:  c.CacheFinalVal,
			RaceDetected:   c.RaceDetected,
			Linearizable:   c.Linearizable,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.DPORConcurrencyProofRecord{
		ProofID:                 rep.ProofID + "_" + genID("dp")[3:9],
		OrgID:                   org.OrgID,
		ProtocolName:            rep.ProtocolName,
		Preset:                  rep.Preset,
		ThreadsCount:            rep.ThreadsCount,
		NaiveInterleavingsTotal: rep.NaiveInterleavingsTotal,
		MazurkiewiczClasses:     rep.MazurkiewiczClasses,
		SleepPrunedBranches:     rep.SleepPrunedBranches,
		PruningReductionPct:     rep.PruningReductionPct,
		UnfencedRacesCount:      rep.UnfencedRacesCount,
		StaleCacheAnomalies:     rep.StaleCacheAnomalies,
		SafetyScorePct:          rep.SafetyScorePct,
		WitnessBadSchedule:      rep.WitnessBadSchedule,
		Diagnostic:              rep.Diagnostic,
		ExploredClasses:         classes,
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
		return domain.DPORConcurrencyProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableDPORConcurrencyProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.DPORConcurrencyProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GatePassed {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "dpor_proof", rec.ProofID, "dpor.verify", outcome,
		fmt.Sprintf("DPOR Concurrency %s on %s: classes=%d/%d (%.1f%% pruned) races=%d stale=%d", rec.Verdict, rec.ProtocolName, rec.MazurkiewiczClasses, rec.NaiveInterleavingsTotal, rec.PruningReductionPct, rec.UnfencedRacesCount, rec.StaleCacheAnomalies))
	return rec, nil
}

// ListOrgDPORProofs returns DPOR concurrency proofs newest-first.
func (s *Service) ListOrgDPORProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.DPORConcurrencyProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "dpor.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.DPORConcurrencyProofRecord](ctx, s.Core.DB, domain.TableDPORConcurrencyProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].VerifiedAt.After(items[j].VerifiedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 3: Adaptive Online Conformal Prediction SLA Verifier (/observability)
// ============================================================================

// RunConformalScanInput configures an online Split + ACI Conformal SLA scan.
type RunConformalScanInput struct {
	OrgID      string `json:"org_id"`
	StreamName string `json:"stream_name"`
	Preset     string `json:"preset"`
}

// RunOrgConformalScan runs Split Conformal calibration + Gibbs-Candès ACI tracking.
func (s *Service) RunOrgConformalScan(ctx context.Context, actor *domain.User, in RunConformalScanInput) (domain.ConformalSLAScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "conformal.scan")
	if err != nil {
		return domain.ConformalSLAScanRecord{}, err
	}

	spec := conformal.PresetConformalSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.StreamName))
	rep, err := conformal.VerifyConformalSLAEnvelope(spec)
	if err != nil {
		return domain.ConformalSLAScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	bands := make([]domain.ConformalWindowItem, len(rep.WindowBands))
	for i, b := range rep.WindowBands {
		bands[i] = domain.ConformalWindowItem{
			WindowIndex:      b.WindowIndex,
			SampleRange:      b.SampleRange,
			EffectiveAlpha:   b.EffectiveAlpha,
			QuantileRadiusMS: b.QuantileRadiusMS,
			MeanObservedMS:   b.MeanObservedMS,
			WindowCoverage:   b.WindowCoverage,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.ConformalSLAScanRecord{
		ScanID:               rep.ScanID + "_" + genID("cf")[3:9],
		OrgID:                org.OrgID,
		StreamName:           rep.StreamName,
		Preset:               rep.Preset,
		CalibrationCount:     rep.CalibrationCount,
		EvaluationCount:      rep.EvaluationCount,
		TargetCoveragePct:    rep.TargetCoveragePct,
		EmpiricalCoveragePct: rep.EmpiricalCoveragePct,
		InitialSplitQuantMS:  rep.InitialSplitQuantMS,
		FinalAdaptedQuantMS:  rep.FinalAdaptedQuantMS,
		FinalAdaptedAlpha:    rep.FinalAdaptedAlpha,
		MeanIntervalWidthMS:  rep.MeanIntervalWidthMS,
		CalibrationScorePct:  rep.CalibrationScorePct,
		Diagnostic:           rep.Diagnostic,
		WindowBands:          bands,
		Verdict:              rep.Verdict,
		GateHealthy:          rep.GateHealthy,
		ProofDigestSHA256:    rep.ProofDigestSHA256,
		ProofHeadHex:         headHex,
		ProofTailHex:         tailHex,
		AnalyzedBy:           actor.Email,
		AnalyzedAt:           time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.ConformalSLAScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableConformalSLAScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.ConformalSLAScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateHealthy {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "conformal_scan", rec.ScanID, "conformal.scan", outcome,
		fmt.Sprintf("Conformal SLA %s on %s: coverage=%.1f%% (target=%.1f%%) alpha_T=%.3f", rec.Verdict, rec.StreamName, rec.EmpiricalCoveragePct, rec.TargetCoveragePct, rec.FinalAdaptedAlpha))
	return rec, nil
}

// ListOrgConformalScans returns Adaptive Conformal Prediction SLA scans newest-first.
func (s *Service) ListOrgConformalScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.ConformalSLAScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "conformal.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ConformalSLAScanRecord](ctx, s.Core.DB, domain.TableConformalSLAScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].AnalyzedAt.After(items[j].AnalyzedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 4: Farkas Lemma / LP-Duality Quota Certifier (/organizations)
// ============================================================================

// RunFarkasCertifyInput configures a Two-Phase Simplex + Farkas Dual Witness check.
type RunFarkasCertifyInput struct {
	OrgID      string `json:"org_id"`
	PolicyName string `json:"policy_name"`
	Preset     string `json:"preset"`
}

// RunOrgFarkasCertify solves primal-dual quota feasibility or emits an exact Farkas ray.
func (s *Service) RunOrgFarkasCertify(ctx context.Context, actor *domain.User, in RunFarkasCertifyInput) (domain.FarkasDualProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "farkasdual.certify")
	if err != nil {
		return domain.FarkasDualProofRecord{}, err
	}

	spec := farkasdual.PresetQuotaLPSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PolicyName))
	rep, err := farkasdual.CertifyQuotaFeasibility(spec)
	if err != nil {
		return domain.FarkasDualProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	certs := make([]domain.FarkasDualCertItem, len(rep.DualCertificates))
	for i, c := range rep.DualCertificates {
		certs[i] = domain.FarkasDualCertItem{
			ConstraintName: c.ConstraintName,
			RHSBound:       c.RHSBound,
			DualMultiplier: c.DualMultiplier,
			WeightedRHS:    c.WeightedRHS,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.FarkasDualProofRecord{
		ProofID:               rep.ProofID + "_" + genID("fk")[3:9],
		OrgID:                 org.OrgID,
		PolicyName:            rep.PolicyName,
		Preset:                rep.Preset,
		VariablesCount:        rep.VariablesCount,
		ConstraintsCount:      rep.ConstraintsCount,
		SimplexPivots:         rep.SimplexPivots,
		PrimalObjectiveVal:    rep.PrimalObjectiveVal,
		DualObjectiveVal:      rep.DualObjectiveVal,
		StrongDualityGap:      rep.StrongDualityGap,
		FarkasDotB:            rep.FarkasDotB,
		FarkasMinATy:          rep.FarkasMinATy,
		StrongDualityVerified: rep.StrongDualityVerified,
		FarkasWitnessVerified: rep.FarkasWitnessVerified,
		FeasibilityScorePct:   rep.FeasibilityScorePct,
		WitnessEquation:       rep.WitnessEquation,
		Diagnostic:            rep.Diagnostic,
		DualCertificates:      certs,
		Verdict:               rep.Verdict,
		GatePassed:            rep.GatePassed,
		ProofDigestSHA256:     rep.ProofDigestSHA256,
		ProofHeadHex:          headHex,
		ProofTailHex:          tailHex,
		CertifiedBy:           actor.Email,
		CertifiedAt:           time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.FarkasDualProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableFarkasDualProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.FarkasDualProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GatePassed {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "farkasdual_proof", rec.ProofID, "farkasdual.certify", outcome,
		fmt.Sprintf("Farkas LP-Duality %s on %s: pivots=%d strong_dual=%v farkas_witness=%v", rec.Verdict, rec.PolicyName, rec.SimplexPivots, rec.StrongDualityVerified, rec.FarkasWitnessVerified))
	return rec, nil
}

// ListOrgFarkasProofs returns Farkas LP-duality quota certificates newest-first.
func (s *Service) ListOrgFarkasProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.FarkasDualProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "farkasdual.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.FarkasDualProofRecord](ctx, s.Core.DB, domain.TableFarkasDualProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].CertifiedAt.After(items[j].CertifiedAt)
	})
	return items, nil
}
