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
	"github.com/ericsonweah/rawgo/primitives/hinfinity"
	"github.com/ericsonweah/rawgo/primitives/hyperprop"
	"github.com/ericsonweah/rawgo/primitives/linearlogic"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/sheaf"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: Linear Logic / Girard Proof-Net Resource-Consumption Verifier (/profiles)
// ============================================================================

// RunLinearLogicInput configures a Girard Proof-Net & Danos-Regnier verification.
type RunLinearLogicInput struct {
	OrgID          string `json:"org_id"`
	PolicyName     string `json:"policy_name"`
	Preset         string `json:"preset"`
	StrictLinear1X bool   `json:"strict_linear_1x"`
}

// RunOrgLinearLogicVerify executes Danos-Regnier proof-net switching checks over secret rotation tokens.
func (s *Service) RunOrgLinearLogicVerify(ctx context.Context, actor *domain.User, in RunLinearLogicInput) (domain.LinearLogicProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "linearlogic.verify")
	if err != nil {
		return domain.LinearLogicProofRecord{}, err
	}

	rep, err := linearlogic.VerifyLinearResourceProofNet(linearlogic.LinearLogicSpec{
		PolicyName:     strings.TrimSpace(in.PolicyName),
		Preset:         strings.TrimSpace(in.Preset),
		StrictLinear1X: in.StrictLinear1X,
	})
	if err != nil {
		return domain.LinearLogicProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	resItems := make([]domain.LinearResourceItem, len(rep.Resources))
	for i, r := range rep.Resources {
		resItems[i] = domain.LinearResourceItem{
			ResourceName: r.ResourceName,
			Modality:     r.Modality,
			Produced:     r.Produced,
			Consumed:     r.Consumed,
			ExactLinear:  r.ExactLinear,
		}
	}
	swItems := make([]domain.LinearSwitchingItem, len(rep.Switchings))
	for i, sw := range rep.Switchings {
		swItems[i] = domain.LinearSwitchingItem{
			SwitchingMask: sw.SwitchingMask,
			Vertices:      sw.Vertices,
			Edges:         sw.Edges,
			Components:    sw.Components,
			Acyclic:       sw.Acyclic,
			Connected:     sw.Connected,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.LinearLogicProofRecord{
		ProofID:                rep.ProofID + "_" + genID("ll")[3:9],
		OrgID:                  org.OrgID,
		PolicyName:             rep.PolicyName,
		Preset:                 rep.Preset,
		SequentFormula:         rep.SequentFormula,
		ProofNodesCount:        rep.ProofNodesCount,
		ParNodesCount:          rep.ParNodesCount,
		SwitchingsEvaluated:    rep.SwitchingsEvaluated,
		AllSwitchingsAcyclic:   rep.AllSwitchingsAcyclic,
		AllSwitchingsConnected: rep.AllSwitchingsConnected,
		ZeroContractionViol:    rep.ZeroContractionViol,
		ZeroWeakeningLeak:      rep.ZeroWeakeningLeak,
		LinearityScorePct:      rep.LinearityScorePct,
		ViolationDiagnostic:    rep.ViolationDiagnostic,
		Resources:              resItems,
		Switchings:             swItems,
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
		return domain.LinearLogicProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableLinearLogicProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.LinearLogicProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GatePassed {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "linearlogic_proof", rec.ProofID, "linearlogic.verify", outcome,
		fmt.Sprintf("Linear Logic proof-net %s on %s: switchings=%d acyclic=%v connected=%v", rec.Verdict, rec.PolicyName, rec.SwitchingsEvaluated, rec.AllSwitchingsAcyclic, rec.AllSwitchingsConnected))
	return rec, nil
}

// ListOrgLinearLogicProofs returns Linear Logic proof-net checks ordered newest-first.
func (s *Service) ListOrgLinearLogicProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.LinearLogicProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "linearlogic.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.LinearLogicProofRecord](ctx, s.Core.DB, domain.TableLinearLogicProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].VerifiedAt.After(items[j].VerifiedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 2: H-Infinity Minimax Disturbance-Attenuation Controller (/servers)
// ============================================================================

// RunHInfinityInput configures H-infinity GARE gamma-bisection synthesis.
type RunHInfinityInput struct {
	OrgID           string  `json:"org_id"`
	ServerID        string  `json:"server_id,omitempty"`
	SynthesizerName string  `json:"synthesizer_name"`
	Preset          string  `json:"preset"`
	GammaBudget     float64 `json:"gamma_budget,omitempty"`
}

// RunOrgHInfinitySynthesize synthesizes a minimax H-infinity controller co-evaluated with HostAgent.
func (s *Service) RunOrgHInfinitySynthesize(ctx context.Context, actor *domain.User, in RunHInfinityInput) (domain.HInfinitySynthesisRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "hinfinity.synthesize")
	if err != nil {
		return domain.HInfinitySynthesisRecord{}, err
	}

	spec := hinfinity.HostHInfinitySpec{
		SynthesizerName: strings.TrimSpace(in.SynthesizerName),
		Preset:          strings.TrimSpace(in.Preset),
		GammaBudget:     in.GammaBudget,
	}

	var rep *hinfinity.HostHInfinityReport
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
			var hResp agent.SynthesizeHostHInfinityResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "SynthesizeHostHInfinity", agent.SynthesizeHostHInfinityReq{
				Spec: spec,
			}, &hResp, rpc.CallOptions{Version: agent.AgentContractV2})
			_ = cli.Close()
			if rErr == nil && hResp.Report.SynthesisID != "" {
				rep = &hResp.Report
				hostVerified = true
			}
		}
	}
	if rep == nil {
		localRep, hErr := hinfinity.SynthesizeHostHInfinityController(spec)
		if hErr != nil {
			return domain.HInfinitySynthesisRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, hErr)
		}
		rep = localRep
	}

	sweep := make([]domain.HInfinityBodeItem, len(rep.FrequencySweep))
	for i, pt := range rep.FrequencySweep {
		sweep[i] = domain.HInfinityBodeItem{
			FrequencyRadPerSec: pt.FrequencyRadPerSec,
			GainRatioL2:        pt.GainRatioL2,
			GainDecibels:       pt.GainDecibels,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.HInfinitySynthesisRecord{
		SynthesisID:             rep.SynthesisID + "_" + genID("hi")[3:9],
		OrgID:                   org.OrgID,
		ServerID:                serverID,
		SynthesizerName:         rep.SynthesizerName,
		Preset:                  rep.Preset,
		GammaBudget:             rep.GammaBudget,
		OptimalGammaStar:        rep.OptimalGammaStar,
		PeakTransferGainHInf:    rep.PeakTransferGainHInf,
		WorstCaseFreqRadPerSec:  rep.WorstCaseFreqRadPerSec,
		GAREResidualNorm:        rep.GAREResidualNorm,
		ClosedLoopMaxRealPole:   rep.ClosedLoopMaxRealPole,
		FeedbackGainK1:          rep.FeedbackGainK1,
		FeedbackGainK2:          rep.FeedbackGainK2,
		GAREStabilizingVerified: rep.GAREStabilizingVerified,
		ClosedLoopHurwitzStable: rep.ClosedLoopHurwitzStable,
		AttenuationScorePct:     rep.AttenuationScorePct,
		HostAgentVerified:       hostVerified,
		FrequencySweep:          sweep,
		Verdict:                 rep.Verdict,
		GateAllowed:             rep.GateAllowed,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		SynthesizedBy:           actor.Email,
		SynthesizedAt:           time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.HInfinitySynthesisRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableHInfinitySyntheses, rec.SynthesisID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.HInfinitySynthesisRecord{}, err
	}

	outcome := "allow"
	if !rec.GateAllowed {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "hinfinity_synthesis", rec.SynthesisID, "hinfinity.synthesize", outcome,
		fmt.Sprintf("H-infinity GARE %s on %s: gamma*=%.4f peak_gain=%.4f", rec.Verdict, rec.SynthesizerName, rec.OptimalGammaStar, rec.PeakTransferGainHInf))
	return rec, nil
}

// ListOrgHInfinitySyntheses returns H-infinity syntheses ordered newest-first.
func (s *Service) ListOrgHInfinitySyntheses(ctx context.Context, actor *domain.User, orgID string) ([]domain.HInfinitySynthesisRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "hinfinity.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.HInfinitySynthesisRecord](ctx, s.Core.DB, domain.TableHInfinitySyntheses, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].SynthesizedAt.After(items[j].SynthesizedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 3: Cellular Sheaf Cohomology & Cech H^1 Obstruction Detector (/networking)
// ============================================================================

// RunSheafVerifyInput configures Cellular Sheaf Cohomology global consistency checking.
type RunSheafVerifyInput struct {
	OrgID    string `json:"org_id"`
	MeshName string `json:"mesh_name"`
	Preset   string `json:"preset"`
}

// RunOrgSheafCohomologyVerify checks global sections ker(delta^0) and Cech H^1 obstructions across peering nodes.
func (s *Service) RunOrgSheafCohomologyVerify(ctx context.Context, actor *domain.User, in RunSheafVerifyInput) (domain.SheafCohomologyProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "sheaf.verify")
	if err != nil {
		return domain.SheafCohomologyProofRecord{}, err
	}

	rep, err := sheaf.VerifyNetworkSheafCohomology(sheaf.SheafTopologySpec{
		MeshName: strings.TrimSpace(in.MeshName),
		Preset:   strings.TrimSpace(in.Preset),
	})
	if err != nil {
		return domain.SheafCohomologyProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	edges := make([]domain.SheafEdgeItem, len(rep.EdgeDiscrepancies))
	for i, e := range rep.EdgeDiscrepancies {
		edges[i] = domain.SheafEdgeItem{
			EdgeLabel:        e.EdgeLabel,
			SourceNode:       e.SourceNode,
			TargetNode:       e.TargetNode,
			ObservableAttr:   e.ObservableAttr,
			RestrictedSource: e.RestrictedSource,
			RestrictedTarget: e.RestrictedTarget,
			CoboundaryNormL2: e.CoboundaryNormL2,
			StalkConsistent:  e.StalkConsistent,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.SheafCohomologyProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("sh")[3:9],
		OrgID:                     org.OrgID,
		MeshName:                  rep.MeshName,
		Preset:                    rep.Preset,
		VertexStalksCount:         rep.VertexStalksCount,
		EdgeStalksCount:           rep.EdgeStalksCount,
		DimensionH0GlobalSections: rep.DimensionH0GlobalSections,
		DimensionH1Obstructions:   rep.DimensionH1Obstructions,
		SmallestLaplacianLambda0:  rep.SmallestLaplacianLambda0,
		SpectralGapLambda1:        rep.SpectralGapLambda1,
		TotalFrustrationEnergy:    rep.TotalFrustrationEnergy,
		GlobalSectionExists:       rep.GlobalSectionExists,
		ZeroCoboundaryVerified:    rep.ZeroCoboundaryVerified,
		CoherenceScorePct:         rep.CoherenceScorePct,
		CohomologyObstruction:     rep.CohomologyObstruction,
		EdgeDiscrepancies:         edges,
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
		return domain.SheafCohomologyProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSheafCohomologyProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.SheafCohomologyProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GatePassed {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "sheaf_proof", rec.ProofID, "sheaf.verify", outcome,
		fmt.Sprintf("Cellular Sheaf %s on %s: dimH0=%d lambda0=%.4f energy=%.3f", rec.Verdict, rec.MeshName, rec.DimensionH0GlobalSections, rec.SmallestLaplacianLambda0, rec.TotalFrustrationEnergy))
	return rec, nil
}

// ListOrgSheafCohomologyProofs returns Cellular Sheaf Cohomology checks ordered newest-first.
func (s *Service) ListOrgSheafCohomologyProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.SheafCohomologyProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "sheaf.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.SheafCohomologyProofRecord](ctx, s.Core.DB, domain.TableSheafCohomologyProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].VerifiedAt.After(items[j].VerifiedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 4: HyperLTL 2-Safety Non-Interference & QIF Verifier (/organizations)
// ============================================================================

// RunHyperPropInput configures Clarkson-Schneider 2-safety non-interference auditing.
type RunHyperPropInput struct {
	OrgID             string `json:"org_id"`
	TargetHandlerName string `json:"target_handler_name"`
	Preset            string `json:"preset"`
	EnforceConstTime  bool   `json:"enforce_const_time"`
}

// RunOrgHyperPropVerify runs self-composition M x M verification and Min-Entropy QIF auditing.
func (s *Service) RunOrgHyperPropVerify(ctx context.Context, actor *domain.User, in RunHyperPropInput) (domain.HyperPropProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "hyperprop.verify")
	if err != nil {
		return domain.HyperPropProofRecord{}, err
	}

	rep, err := hyperprop.VerifyHyperLTLNonInterference(hyperprop.HyperPropSpec{
		TargetHandlerName: strings.TrimSpace(in.TargetHandlerName),
		Preset:            strings.TrimSpace(in.Preset),
		EnforceConstTime:  in.EnforceConstTime,
	})
	if err != nil {
		return domain.HyperPropProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	pairs := make([]domain.HyperTracePairItem, len(rep.TracePairs))
	for i, p := range rep.TracePairs {
		pairs[i] = domain.HyperTracePairItem{
			PairLabel:          p.PairLabel,
			HighSecretPi1:      p.HighSecretPi1,
			HighSecretPi2:      p.HighSecretPi2,
			LowResponsePi1:     p.LowResponsePi1,
			LowResponsePi2:     p.LowResponsePi2,
			MicrosecondCostPi1: p.MicrosecondCostPi1,
			MicrosecondCostPi2: p.MicrosecondCostPi2,
			Indistinguishable:  p.Indistinguishable,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.HyperPropProofRecord{
		ProofID:                    rep.ProofID + "_" + genID("hy")[3:9],
		OrgID:                      org.OrgID,
		TargetHandlerName:          rep.TargetHandlerName,
		Preset:                     rep.Preset,
		HyperLTLFormula:            rep.HyperLTLFormula,
		HighDomainCardinality:      rep.HighDomainCardinality,
		ProductPairsExplored:       rep.ProductPairsExplored,
		DistinctLowObservables:     rep.DistinctLowObservables,
		MinEntropyLeakageBits:      rep.MinEntropyLeakageBits,
		ObservationalDeterministic: rep.ObservationalDeterministic,
		ConstantTimeIndistinguish:  rep.ConstantTimeIndistinguish,
		IsolationScorePct:          rep.IsolationScorePct,
		WitnessCounterexample:      rep.WitnessCounterexample,
		TracePairs:                 pairs,
		Verdict:                    rep.Verdict,
		GatePassed:                 rep.GatePassed,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		VerifiedBy:                 actor.Email,
		VerifiedAt:                 time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.HyperPropProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableHyperPropProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.HyperPropProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GatePassed {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "hyperprop_proof", rec.ProofID, "hyperprop.verify", outcome,
		fmt.Sprintf("HyperLTL 2-safety %s on %s: leak_bits=%.4f ct_ok=%v", rec.Verdict, rec.TargetHandlerName, rec.MinEntropyLeakageBits, rec.ConstantTimeIndistinguish))
	return rec, nil
}

// ListOrgHyperPropProofs returns HyperLTL 2-safety proofs ordered newest-first.
func (s *Service) ListOrgHyperPropProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.HyperPropProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "hyperprop.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.HyperPropProofRecord](ctx, s.Core.DB, domain.TableHyperPropProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].VerifiedAt.After(items[j].VerifiedAt)
	})
	return items, nil
}
