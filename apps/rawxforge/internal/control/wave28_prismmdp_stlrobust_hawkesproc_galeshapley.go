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
	"github.com/ericsonweah/rawgo/primitives/galeshapley"
	"github.com/ericsonweah/rawgo/primitives/hawkesproc"
	"github.com/ericsonweah/rawgo/primitives/prismmdp"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/stlrobust"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: PRISM-Style PCTL Markov Decision Process Verifier (/deployments + HostAgent)
// ============================================================================

// RunPRISMMDPVerifyInput configures a bounded PCTL MDP verification.
type RunPRISMMDPVerifyInput struct {
	OrgID      string `json:"org_id"`
	ServerID   string `json:"server_id,omitempty"`
	PolicyName string `json:"policy_name"`
	Preset     string `json:"preset"`
}

// RunOrgPRISMMDPVerify runs Bellman minimax PCTL model checking co-evaluated with HostAgent.
func (s *Service) RunOrgPRISMMDPVerify(ctx context.Context, actor *domain.User, in RunPRISMMDPVerifyInput) (domain.PRISMMDPProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "prismmdp.verify")
	if err != nil {
		return domain.PRISMMDPProofRecord{}, err
	}

	spec := prismmdp.PresetMDPSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PolicyName))
	var rep *prismmdp.MDPReport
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
			var hResp agent.VerifyHostPRISMMDPResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "VerifyHostPRISMMDP", agent.VerifyHostPRISMMDPReq{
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
		localRep, mErr := prismmdp.VerifyPCTLMarkovDecisionProcess(spec)
		if mErr != nil {
			return domain.PRISMMDPProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, mErr)
		}
		rep = localRep
	}

	pols := make([]domain.PRISMMDPStatePolicyItem, len(rep.StatePolicies))
	for i, p := range rep.StatePolicies {
		pols[i] = domain.PRISMMDPStatePolicyItem{
			State:            p.State,
			AdversarialAct:   p.AdversarialAct,
			CooperativeAct:   p.CooperativeAct,
			PMaxFailFromHere: p.PMaxFailFromHere,
			PMinFailFromHere: p.PMinFailFromHere,
		}
	}
	curve := make([]domain.PRISMMDPHorizonItem, len(rep.HorizonCurve))
	for i, c := range rep.HorizonCurve {
		curve[i] = domain.PRISMMDPHorizonItem{
			Step:     c.Step,
			PMaxFail: c.PMaxFail,
			PMinFail: c.PMinFail,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.PRISMMDPProofRecord{
		ProofID:               rep.ProofID + "_" + genID("mp")[3:9],
		OrgID:                 org.OrgID,
		ServerID:              serverID,
		PolicyName:            rep.PolicyName,
		Preset:                rep.Preset,
		StatesCount:           rep.StatesCount,
		NondetChoicesCount:    rep.NondetChoicesCount,
		HorizonSteps:          rep.HorizonSteps,
		MaxFailProbBound:      rep.MaxFailProbBound,
		WorstCasePMaxFail:     rep.WorstCasePMaxFail,
		BestCasePMinFail:      rep.BestCasePMinFail,
		WorstCaseSafeProbPct:  rep.WorstCaseSafeProbPct,
		NondetGapProb:         rep.NondetGapProb,
		PCTLFormula:           rep.PCTLFormula,
		PCTLSatisfied:         rep.PCTLSatisfied,
		SafetyScorePct:        rep.SafetyScorePct,
		HostAgentVerified:     hostVerified,
		WorstSchedulerSummary: rep.WorstSchedulerSummary,
		Diagnostic:            rep.Diagnostic,
		StatePolicies:         pols,
		HorizonCurve:          curve,
		Verdict:               rep.Verdict,
		GateAllowed:           rep.GateAllowed,
		ProofDigestSHA256:     rep.ProofDigestSHA256,
		ProofHeadHex:          headHex,
		ProofTailHex:          tailHex,
		VerifiedBy:            actor.Email,
		VerifiedAt:            time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.PRISMMDPProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TablePRISMMDPProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.PRISMMDPProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateAllowed {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "prismmdp_proof", rec.ProofID, "prismmdp.verify", outcome,
		fmt.Sprintf("PRISM PCTL MDP %s on %s: Pmax=%.4f (bound=%.3f) host_agent=%v", rec.Verdict, rec.PolicyName, rec.WorstCasePMaxFail, rec.MaxFailProbBound, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgPRISMMDPProofs returns PRISM PCTL MDP proofs newest-first.
func (s *Service) ListOrgPRISMMDPProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.PRISMMDPProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "prismmdp.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.PRISMMDPProofRecord](ctx, s.Core.DB, domain.TablePRISMMDPProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].VerifiedAt.After(items[j].VerifiedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 2: Quantitative Signal Temporal Logic (STL) Robustness Verifier (/observability)
// ============================================================================

// RunSTLScanInput configures a quantitative Donzé-Maler STL space-time scan.
type RunSTLScanInput struct {
	OrgID      string `json:"org_id"`
	StreamName string `json:"stream_name"`
	Preset     string `json:"preset"`
}

// RunOrgSTLScan evaluates continuous temporal margins over nested G, F, and U formulas.
func (s *Service) RunOrgSTLScan(ctx context.Context, actor *domain.User, in RunSTLScanInput) (domain.STLRobustScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "stlrobust.scan")
	if err != nil {
		return domain.STLRobustScanRecord{}, err
	}

	spec := stlrobust.PresetSTLSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.StreamName))
	rep, err := stlrobust.EvaluateSTLRobustness(spec)
	if err != nil {
		return domain.STLRobustScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	clauses := make([]domain.STLClauseItem, len(rep.ClauseAudits))
	for i, c := range rep.ClauseAudits {
		clauses[i] = domain.STLClauseItem{
			ClauseLabel:     c.ClauseLabel,
			FormulaText:     c.FormulaText,
			RobustnessRho:   c.RobustnessRho,
			BooleanSat:      c.BooleanSat,
			CriticalStepSec: c.CriticalStepSec,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.STLRobustScanRecord{
		ScanID:               rep.ScanID + "_" + genID("st")[3:9],
		OrgID:                org.OrgID,
		StreamName:           rep.StreamName,
		Preset:               rep.Preset,
		TraceSamplesCount:    rep.TraceSamplesCount,
		FormulaText:          rep.FormulaText,
		RootRobustnessRho:    rep.RootRobustnessRho,
		BooleanSatisfied:     rep.BooleanSatisfied,
		SoundnessTheoremOK:   rep.SoundnessTheoremOK,
		WorstStepSec:         rep.WorstStepSec,
		PeakP99LatencyMS:     rep.PeakP99LatencyMS,
		MinLatencyHeadroomMS: rep.MinLatencyHeadroomMS,
		PeakErrorRatePct:     rep.PeakErrorRatePct,
		RobustnessScorePct:   rep.RobustnessScorePct,
		Diagnostic:           rep.Diagnostic,
		ClauseAudits:         clauses,
		Verdict:              rep.Verdict,
		GateHealthy:          rep.GateHealthy,
		ProofDigestSHA256:    rep.ProofDigestSHA256,
		ProofHeadHex:         headHex,
		ProofTailHex:         tailHex,
		EvaluatedBy:          actor.Email,
		EvaluatedAt:          time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.STLRobustScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSTLRobustScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.STLRobustScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateHealthy {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "stlrobust_scan", rec.ScanID, "stlrobust.scan", outcome,
		fmt.Sprintf("Quantitative STL Robustness %s on %s: rho=%+.4f at t*=%ds", rec.Verdict, rec.StreamName, rec.RootRobustnessRho, rec.WorstStepSec))
	return rec, nil
}

// ListOrgSTLScans returns Quantitative STL Robustness scans newest-first.
func (s *Service) ListOrgSTLScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.STLRobustScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "stlrobust.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.STLRobustScanRecord](ctx, s.Core.DB, domain.TableSTLRobustScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].EvaluatedAt.After(items[j].EvaluatedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 3: Multivariate Hawkes Self-Exciting Cascade Forecaster (/networking + HostAgent)
// ============================================================================

// RunHawkesAnalyzeInput configures a multivariate Hawkes branching-matrix scan.
type RunHawkesAnalyzeInput struct {
	OrgID    string `json:"org_id"`
	ServerID string `json:"server_id,omitempty"`
	MeshName string `json:"mesh_name"`
	Preset   string `json:"preset"`
}

// RunOrgHawkesAnalyze computes Perron-Frobenius spectral radius rho(Gamma) co-evaluated with HostAgent.
func (s *Service) RunOrgHawkesAnalyze(ctx context.Context, actor *domain.User, in RunHawkesAnalyzeInput) (domain.HawkesCascadeScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "hawkesproc.analyze")
	if err != nil {
		return domain.HawkesCascadeScanRecord{}, err
	}

	spec := hawkesproc.PresetHawkesSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.MeshName))
	var rep *hawkesproc.HawkesCascadeReport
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
			var hResp agent.AnalyzeHostHawkesCascadeResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "AnalyzeHostHawkesCascade", agent.AnalyzeHostHawkesCascadeReq{
				Spec: spec,
			}, &hResp, rpc.CallOptions{Version: agent.AgentContractV2})
			_ = cli.Close()
			if rErr == nil && hResp.Report.ScanID != "" {
				rep = &hResp.Report
				hostVerified = true
			}
		}
	}
	if rep == nil {
		localRep, hErr := hawkesproc.AnalyzeHawkesCascade(spec)
		if hErr != nil {
			return domain.HawkesCascadeScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, hErr)
		}
		rep = localRep
	}

	streams := make([]domain.HawkesStreamItem, len(rep.StreamSummaries))
	for i, st := range rep.StreamSummaries {
		streams[i] = domain.HawkesStreamItem{
			StreamName:           st.StreamName,
			BaseRatePerSec:       st.BaseRatePerSec,
			OutBranchingSum:      st.OutBranchingSum,
			StationaryRatePerSec: st.StationaryRatePerSec,
			PeakObservedPerSec:   st.PeakObservedPerSec,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.HawkesCascadeScanRecord{
		ScanID:                 rep.ScanID + "_" + genID("hk")[3:9],
		OrgID:                  org.OrgID,
		ServerID:               serverID,
		MeshName:               rep.MeshName,
		Preset:                 rep.Preset,
		StreamsCount:           rep.StreamsCount,
		EventsEvaluated:        rep.EventsEvaluated,
		SpectralRadiusRho:      rep.SpectralRadiusRho,
		CollatzLowerBound:      rep.CollatzLowerBound,
		CollatzUpperBound:      rep.CollatzUpperBound,
		CascadeMultiplier:      rep.CascadeMultiplier,
		TotalBaseRatePerSec:    rep.TotalBaseRatePerSec,
		TotalStationaryPerSec:  rep.TotalStationaryPerSec,
		LogLikelihood:          rep.LogLikelihood,
		SubcriticalStationary:  rep.SubcriticalStationary,
		StabilityScorePct:      rep.StabilityScorePct,
		HostAgentVerified:      hostVerified,
		DominantExcitationPair: rep.DominantExcitationPair,
		Diagnostic:             rep.Diagnostic,
		StreamSummaries:        streams,
		BranchingMatrixRows:    rep.BranchingMatrixRows,
		Verdict:                rep.Verdict,
		GateHealthy:            rep.GateHealthy,
		ProofDigestSHA256:      rep.ProofDigestSHA256,
		ProofHeadHex:           headHex,
		ProofTailHex:           tailHex,
		AnalyzedBy:             actor.Email,
		AnalyzedAt:             time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.HawkesCascadeScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableHawkesCascadeScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.HawkesCascadeScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateHealthy {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "hawkesproc_scan", rec.ScanID, "hawkesproc.analyze", outcome,
		fmt.Sprintf("Multivariate Hawkes %s on %s: rho(Gamma)=%.4f mult=%.2fx host_agent=%v", rec.Verdict, rec.MeshName, rec.SpectralRadiusRho, rec.CascadeMultiplier, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgHawkesScans returns Multivariate Hawkes cascade scans newest-first.
func (s *Service) ListOrgHawkesScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.HawkesCascadeScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "hawkesproc.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.HawkesCascadeScanRecord](ctx, s.Core.DB, domain.TableHawkesCascadeScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].AnalyzedAt.After(items[j].AnalyzedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 4: Deferred-Acceptance Capacitated Stable Matching Engine (/servers)
// ============================================================================

// RunGaleShapleyMatchInput configures a many-to-one bare-metal workload matching run.
type RunGaleShapleyMatchInput struct {
	OrgID             string `json:"org_id"`
	ClusterMarketName string `json:"cluster_market_name"`
	Preset            string `json:"preset"`
	HostProposing     bool   `json:"host_proposing"`
}

// RunOrgGaleShapleyMatch executes Deferred Acceptance and audits blocking pairs & strategy-proofness.
func (s *Service) RunOrgGaleShapleyMatch(ctx context.Context, actor *domain.User, in RunGaleShapleyMatchInput) (domain.GaleShapleyMatchRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "galeshapley.match")
	if err != nil {
		return domain.GaleShapleyMatchRecord{}, err
	}

	spec := galeshapley.PresetStableMatchingSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ClusterMarketName))
	spec.HostProposing = in.HostProposing
	rep, err := galeshapley.SolveCapacitatedStableMatching(spec)
	if err != nil {
		return domain.GaleShapleyMatchRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	placements := make([]domain.GaleShapleyPlacementItem, len(rep.Placements))
	for i, p := range rep.Placements {
		placements[i] = domain.GaleShapleyPlacementItem{
			WorkloadID:    p.WorkloadID,
			AssignedHost:  p.AssignedHost,
			DARecommended: p.DARecommended,
			AchievedRank:  p.AchievedRank,
			Matched:       p.Matched,
		}
	}
	witnesses := make([]domain.GaleShapleyBlockingItem, len(rep.BlockingWitnesses))
	for i, w := range rep.BlockingWitnesses {
		witnesses[i] = domain.GaleShapleyBlockingItem{
			WorkloadID:          w.WorkloadID,
			HostPoolID:          w.HostPoolID,
			CurrentWorkloadHost: w.CurrentWorkloadHost,
			DisplacedResident:   w.DisplacedResident,
			Reason:              w.Reason,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.GaleShapleyMatchRecord{
		MatchID:                  rep.MatchID + "_" + genID("gs")[3:9],
		OrgID:                    org.OrgID,
		ClusterMarketName:        rep.ClusterMarketName,
		Preset:                   rep.Preset,
		ProposingSide:            rep.ProposingSide,
		WorkloadsCount:           rep.WorkloadsCount,
		HostPoolsCount:           rep.HostPoolsCount,
		TotalSlotCapacity:        rep.TotalSlotCapacity,
		MatchedWorkloadsCount:    rep.MatchedWorkloadsCount,
		UnassignedWorkloadsCount: rep.UnassignedWorkloadsCount,
		ProposalsExecuted:        rep.ProposalsExecuted,
		BlockingPairsCount:       rep.BlockingPairsCount,
		StrategicManipulations:   rep.StrategicManipulations,
		PairwiseStableVerified:   rep.PairwiseStableVerified,
		StrategyProofVerified:    rep.StrategyProofVerified,
		StabilityScorePct:        rep.StabilityScorePct,
		Diagnostic:               rep.Diagnostic,
		Placements:               placements,
		BlockingWitnesses:        witnesses,
		Verdict:                  rep.Verdict,
		GateStable:               rep.GateStable,
		ProofDigestSHA256:        rep.ProofDigestSHA256,
		ProofHeadHex:             headHex,
		ProofTailHex:             tailHex,
		MatchedBy:                actor.Email,
		MatchedAt:                time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.GaleShapleyMatchRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableGaleShapleyMatches, rec.MatchID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.GaleShapleyMatchRecord{}, err
	}

	outcome := "allow"
	if !rec.GateStable {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "galeshapley_match", rec.MatchID, "galeshapley.match", outcome,
		fmt.Sprintf("Deferred-Acceptance Stable Matching %s on %s (%s): matched=%d/%d blocking=%d",
			rec.Verdict, rec.ClusterMarketName, rec.ProposingSide, rec.MatchedWorkloadsCount, rec.WorkloadsCount, rec.BlockingPairsCount))
	return rec, nil
}

// ListOrgGaleShapleyMatches returns Deferred-Acceptance stable matchings newest-first.
func (s *Service) ListOrgGaleShapleyMatches(ctx context.Context, actor *domain.User, orgID string) ([]domain.GaleShapleyMatchRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "galeshapley.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.GaleShapleyMatchRecord](ctx, s.Core.DB, domain.TableGaleShapleyMatches, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].MatchedAt.After(items[j].MatchedAt)
	})
	return items, nil
}
