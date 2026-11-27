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
	"github.com/ericsonweah/rawgo/primitives/blackwell"
	"github.com/ericsonweah/rawgo/primitives/convexhull"
	"github.com/ericsonweah/rawgo/primitives/intervalode"
	"github.com/ericsonweah/rawgo/primitives/meanpayoff"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: Zwick-Paterson Mean-Payoff Game Synthesizer (/deployments + HostAgent)
// ============================================================================

// RunMeanPayoffInput configures a quantitative rollout mean-payoff game check.
type RunMeanPayoffInput struct {
	OrgID          string `json:"org_id"`
	ServerID       string `json:"server_id,omitempty"`
	ControllerName string `json:"controller_name"`
	Preset         string `json:"preset"`
}

// RunOrgMeanPayoffSynthesize solves the Zwick-Paterson mean-payoff game co-verified on HostAgent.
func (s *Service) RunOrgMeanPayoffSynthesize(ctx context.Context, actor *domain.User, in RunMeanPayoffInput) (domain.MeanPayoffProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "meanpayoff.synthesize")
	if err != nil {
		return domain.MeanPayoffProofRecord{}, err
	}

	spec := meanpayoff.PresetMeanPayoffSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ControllerName))
	var rep *meanpayoff.MeanPayoffReport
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
			var hResp agent.SynthesizeHostMeanPayoffResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "SynthesizeHostMeanPayoff", agent.SynthesizeHostMeanPayoffReq{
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
		localRep, mErr := meanpayoff.SynthesizeMeanPayoff(spec)
		if mErr != nil {
			return domain.MeanPayoffProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, mErr)
		}
		rep = localRep
	}

	states := make([]domain.MeanPayoffStateItem, len(rep.StateValues))
	for i, sv := range rep.StateValues {
		states[i] = domain.MeanPayoffStateItem{
			VertexID:      sv.VertexID,
			Owner:         sv.Owner,
			ExactValue:    sv.ExactValue,
			ValueRational: sv.ValueRational,
			ChosenTarget:  sv.ChosenTarget,
			ChosenAction:  sv.ChosenAction,
			EdgeWeight:    sv.EdgeWeight,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.MeanPayoffProofRecord{
		ProofID:                    rep.ProofID + "_" + genID("mp")[3:9],
		OrgID:                      org.OrgID,
		ServerID:                   serverID,
		ControllerName:             rep.ControllerName,
		Preset:                     rep.Preset,
		InitialVertex:              rep.InitialVertex,
		VerticesCount:              rep.VerticesCount,
		EdgesCount:                 rep.EdgesCount,
		MaxAbsWeightW:              rep.MaxAbsWeightW,
		HorizonStepsK:              rep.HorizonStepsK,
		ExactGameValue:             rep.ExactGameValue,
		ExactValueRational:         rep.ExactValueRational,
		ControllerGuaranteedFloor:  rep.ControllerGuaranteedFloor,
		AdversaryBestResponseCeil:  rep.AdversaryBestResponseCeil,
		SaddleGap:                  rep.SaddleGap,
		ThroughputFloor:            rep.ThroughputFloor,
		HeadroomPct:                rep.HeadroomPct,
		ClampedAttainmentPct:       rep.ClampedAttainmentPct,
		ZwickPatersonExactVerified: rep.ZwickPatersonExactVerified,
		PositionalSaddleVerified:   rep.PositionalSaddleVerified,
		SynthesisScorePct:          rep.SynthesisScorePct,
		HostAgentVerified:          hostVerified,
		Diagnostic:                 rep.Diagnostic,
		StateValues:                states,
		Verdict:                    rep.Verdict,
		GateSafe:                   rep.GateSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		SynthesizedBy:              actor.Email,
		SynthesizedAt:              time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.MeanPayoffProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableMeanPayoffProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.MeanPayoffProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "meanpayoff_proof", rec.ProofID, "meanpayoff.synthesize", outcome,
		fmt.Sprintf("Zwick-Paterson Mean-Payoff %s on %s: v*=%s (%.2f/%.1f req/s) host_agent=%v",
			rec.Verdict, rec.ControllerName, rec.ExactValueRational, rec.ExactGameValue, rec.ThroughputFloor, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgMeanPayoffProofs returns Zwick-Paterson mean-payoff proofs newest-first.
func (s *Service) ListOrgMeanPayoffProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.MeanPayoffProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "meanpayoff.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.MeanPayoffProofRecord](ctx, s.Core.DB, domain.TableMeanPayoffProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].SynthesizedAt.After(items[j].SynthesizedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 2: Lohner QR Interval Taylor-Model ODE Encloser (/servers + HostAgent)
// ============================================================================

// RunIntervalODEInput configures a validated continuous-time electro-thermal flowpipe check.
type RunIntervalODEInput struct {
	OrgID     string `json:"org_id"`
	ServerID  string `json:"server_id,omitempty"`
	ModelName string `json:"model_name"`
	Preset    string `json:"preset"`
}

// RunOrgIntervalODEVerify propagates validated Picard-Lindelof & Lohner QR flowpipes on HostAgent.
func (s *Service) RunOrgIntervalODEVerify(ctx context.Context, actor *domain.User, in RunIntervalODEInput) (domain.IntervalODEProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "intervalode.verify")
	if err != nil {
		return domain.IntervalODEProofRecord{}, err
	}

	spec := intervalode.PresetIntervalODESpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ModelName))
	var rep *intervalode.IntervalODEReport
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
			var hResp agent.VerifyHostIntervalODEResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "VerifyHostIntervalODE", agent.VerifyHostIntervalODEReq{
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
		localRep, oErr := intervalode.VerifyIntervalODEFlowpipe(spec)
		if oErr != nil {
			return domain.IntervalODEProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, oErr)
		}
		rep = localRep
	}

	chans := make([]domain.IntervalODEChannelItem, len(rep.ChannelAudits))
	for i, ca := range rep.ChannelAudits {
		chans[i] = domain.IntervalODEChannelItem{
			StateName:      ca.StateName,
			Unit:           ca.Unit,
			InitialLo:      ca.InitialLo,
			InitialHi:      ca.InitialHi,
			PeakFlowpipeHi: ca.PeakFlowpipeHi,
			TerminalLo:     ca.TerminalLo,
			TerminalHi:     ca.TerminalHi,
			SafetyCeiling:  ca.SafetyCeiling,
			UtilizationPct: ca.UtilizationPct,
			ClampedBarPct:  ca.ClampedBarPct,
			TubeSafe:       ca.TubeSafe,
		}
	}
	slices := make([]domain.IntervalODESliceItem, len(rep.SampledSlices))
	for i, sl := range rep.SampledSlices {
		slices[i] = domain.IntervalODESliceItem{
			Step:      sl.Step,
			TimeSec:   sl.TimeSec,
			DieLoC:    sl.DieLoC,
			DieHiC:    sl.DieHiC,
			VRMLoC:    sl.VRMLoC,
			VRMHiC:    sl.VRMHiC,
			DroopHiMV: sl.DroopHiMV,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.IntervalODEProofRecord{
		ProofID:                    rep.ProofID + "_" + genID("od")[3:9],
		OrgID:                      org.OrgID,
		ServerID:                   serverID,
		ModelName:                  rep.ModelName,
		Preset:                     rep.Preset,
		Steps:                      rep.Steps,
		HorizonSec:                 rep.HorizonSec,
		PicardContractionsVerified: rep.PicardContractionsVerified,
		AllPicardStepsEnclosed:     rep.AllPicardStepsEnclosed,
		LohnerTerminalWidthSum:     rep.LohnerTerminalWidthSum,
		NaiveEulerTerminalWidthSum: rep.NaiveEulerTerminalWidthSum,
		WrappingSuppressionRatio:   rep.WrappingSuppressionRatio,
		PeakUtilizationPct:         rep.PeakUtilizationPct,
		SafetyTubeCertified:        rep.SafetyTubeCertified,
		AssuranceScorePct:          rep.AssuranceScorePct,
		HostAgentVerified:          hostVerified,
		Diagnostic:                 rep.Diagnostic,
		ChannelAudits:              chans,
		SampledSlices:              slices,
		Verdict:                    rep.Verdict,
		GateSafe:                   rep.GateSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		VerifiedBy:                 actor.Email,
		VerifiedAt:                 time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.IntervalODEProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableIntervalODEProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.IntervalODEProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "intervalode_proof", rec.ProofID, "intervalode.verify", outcome,
		fmt.Sprintf("Lohner Interval ODE %s on %s: peak=%.1f%% wrap=%.2fx host_agent=%v",
			rec.Verdict, rec.ModelName, rec.PeakUtilizationPct, rec.WrappingSuppressionRatio, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgIntervalODEProofs returns Lohner Interval ODE flowpipe proofs newest-first.
func (s *Service) ListOrgIntervalODEProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.IntervalODEProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "intervalode.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.IntervalODEProofRecord](ctx, s.Core.DB, domain.TableIntervalODEProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].VerifiedAt.After(items[j].VerifiedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 3: Blackwell Approachability Vector-Payoff Controller (/billing)
// ============================================================================

// RunBlackwellInput configures a FinOps vector-payoff approachability steering run.
type RunBlackwellInput struct {
	OrgID      string `json:"org_id"`
	PolicyName string `json:"policy_name"`
	Preset     string `json:"preset"`
}

// RunOrgBlackwellSteer executes Blackwell's Euclidean polytope projection steering.
func (s *Service) RunOrgBlackwellSteer(ctx context.Context, actor *domain.User, in RunBlackwellInput) (domain.BlackwellPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "blackwell.steer")
	if err != nil {
		return domain.BlackwellPlanRecord{}, err
	}

	spec := blackwell.PresetBlackwellSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PolicyName))
	rep, err := blackwell.SteerBlackwellPolytope(spec)
	if err != nil {
		return domain.BlackwellPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	dims := make([]domain.BlackwellDimItem, len(rep.DimensionAudits))
	for i, da := range rep.DimensionAudits {
		dims[i] = domain.BlackwellDimItem{
			DimensionName:   da.DimensionName,
			TimeAvgValue:    da.TimeAvgValue,
			TargetCap:       da.TargetCap,
			ExcessOverCap:   da.ExcessOverCap,
			UtilizationPct:  da.UtilizationPct,
			ClampedBarPct:   da.ClampedBarPct,
			InsideHalfspace: da.InsideHalfspace,
		}
	}
	tiers := make([]domain.BlackwellTierItem, len(rep.TierWeights))
	for i, tw := range rep.TierWeights {
		tiers[i] = domain.BlackwellTierItem{
			TierName:  tw.TierName,
			WeightPct: tw.WeightPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.BlackwellPlanRecord{
		PlanID:                      rep.PlanID + "_" + genID("bw")[3:9],
		OrgID:                       org.OrgID,
		PolicyName:                  rep.PolicyName,
		Preset:                      rep.Preset,
		RoundsT:                     rep.RoundsT,
		DimensionsCount:             rep.DimensionsCount,
		TiersCount:                  rep.TiersCount,
		ShocksCount:                 rep.ShocksCount,
		HalfspaceWorstSlack:         rep.HalfspaceWorstSlack,
		FinalEuclideanDistL2:        rep.FinalEuclideanDistL2,
		TheoreticalBlackwellBoundL2: rep.TheoreticalBlackwellBoundL2,
		PeakDimensionUtilPct:        rep.PeakDimensionUtilPct,
		ClampedConvergencePct:       rep.ClampedConvergencePct,
		HalfspaceApproachable:       rep.HalfspaceApproachable,
		BlackwellRateBoundVerified:  rep.BlackwellRateBoundVerified,
		StabilityScorePct:           rep.StabilityScorePct,
		Diagnostic:                  rep.Diagnostic,
		DimensionAudits:             dims,
		TierWeights:                 tiers,
		Verdict:                     rep.Verdict,
		GateStable:                  rep.GateStable,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		ProofHeadHex:                headHex,
		ProofTailHex:                tailHex,
		SteeredBy:                   actor.Email,
		SteeredAt:                   time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.BlackwellPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBlackwellPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.BlackwellPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateStable {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "blackwell_plan", rec.PlanID, "blackwell.steer", outcome,
		fmt.Sprintf("Blackwell Approachability %s on %s: dist_2=%.4f/%.3f peak=%.1f%%",
			rec.Verdict, rec.PolicyName, rec.FinalEuclideanDistL2, rec.TheoreticalBlackwellBoundL2, rec.PeakDimensionUtilPct))
	return rec, nil
}

// ListOrgBlackwellPlans returns Blackwell approachability FinOps plans newest-first.
func (s *Service) ListOrgBlackwellPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.BlackwellPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "blackwell.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BlackwellPlanRecord](ctx, s.Core.DB, domain.TableBlackwellPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].SteeredAt.After(items[j].SteeredAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 4: 3D Quickhull Performance-Envelope Analyzer (/observability)
// ============================================================================

// RunConvexHullInput configures a 3D Quickhull telemetry polytope scan.
type RunConvexHullInput struct {
	OrgID        string `json:"org_id"`
	EnvelopeName string `json:"envelope_name"`
	Preset       string `json:"preset"`
}

// RunOrgConvexHullScan constructs the 3D Quickhull polytope and evaluates probe margins.
func (s *Service) RunOrgConvexHullScan(ctx context.Context, actor *domain.User, in RunConvexHullInput) (domain.ConvexHullScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "convexhull.scan")
	if err != nil {
		return domain.ConvexHullScanRecord{}, err
	}

	spec := convexhull.PresetConvexHullSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.EnvelopeName))
	rep, err := convexhull.AnalyzeConvexHull(spec)
	if err != nil {
		return domain.ConvexHullScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	probes := make([]domain.ConvexHullProbeItem, len(rep.ProbeAudits))
	for i, pa := range rep.ProbeAudits {
		probes[i] = domain.ConvexHullProbeItem{
			ProbeLabel:        pa.ProbeLabel,
			Coord:             pa.Coord,
			SignedFacetMargin: pa.SignedFacetMargin,
			ActiveFacetIndex:  pa.ActiveFacetIndex,
			Inside1DBox:       pa.Inside1DBox,
			InsideConvexHull:  pa.InsideConvexHull,
			MarginalBoxMissed: pa.MarginalBoxMissed,
			Status:            pa.Status,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.ConvexHullScanRecord{
		ScanID:                    rep.ScanID + "_" + genID("ch")[3:9],
		OrgID:                     org.OrgID,
		EnvelopeName:              rep.EnvelopeName,
		Preset:                    rep.Preset,
		BaselinePointsCount:       rep.BaselinePointsCount,
		ExtremeVerticesCount:      rep.ExtremeVerticesCount,
		TriangularEdgesCount:      rep.TriangularEdgesCount,
		FacetsCount:               rep.FacetsCount,
		EulerCharacteristic:       rep.EulerCharacteristic,
		HullVolume:                rep.HullVolume,
		HullSurfaceArea:           rep.HullSurfaceArea,
		WorstSignedMargin:         rep.WorstSignedMargin,
		EulerManifoldVerified:     rep.EulerManifoldVerified,
		AllBaselineEnclosed:       rep.AllBaselineEnclosed,
		CorrelatedExcursionCaught: rep.CorrelatedExcursionCaught,
		HealthScorePct:            rep.HealthScorePct,
		Diagnostic:                rep.Diagnostic,
		ProbeAudits:               probes,
		Verdict:                   rep.Verdict,
		GateHealthy:               rep.GateHealthy,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		ScannedBy:                 actor.Email,
		ScannedAt:                 time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.ConvexHullScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableConvexHullScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.ConvexHullScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateHealthy {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "convexhull_scan", rec.ScanID, "convexhull.scan", outcome,
		fmt.Sprintf("Quickhull 3D Polytope %s on %s: V=%d F=%d Euler=%d margin=%.2f",
			rec.Verdict, rec.EnvelopeName, rec.ExtremeVerticesCount, rec.FacetsCount, rec.EulerCharacteristic, rec.WorstSignedMargin))
	return rec, nil
}

// ListOrgConvexHullScans returns 3D Quickhull performance-envelope scans newest-first.
func (s *Service) ListOrgConvexHullScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.ConvexHullScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "convexhull.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ConvexHullScanRecord](ctx, s.Core.DB, domain.TableConvexHullScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].ScannedAt.After(items[j].ScannedAt)
	})
	return items, nil
}
