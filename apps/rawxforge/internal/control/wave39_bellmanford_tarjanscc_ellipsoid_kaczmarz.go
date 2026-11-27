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
	"github.com/ericsonweah/rawgo/primitives/bellmanford"
	"github.com/ericsonweah/rawgo/primitives/ellipsoid"
	"github.com/ericsonweah/rawgo/primitives/kaczmarz"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/tarjanscc"
)

// ============================================================================
// Pillar 1: Bellman-Ford-Tarjan Negative-Cycle & Arbitrage Detector (/networking + HostAgent)
// ============================================================================

// RunBellmanFordInput configures a Bellman-Ford + Karp min-mean-cycle check.
type RunBellmanFordInput struct {
	OrgID    string `json:"org_id"`
	ServerID string `json:"server_id,omitempty"`
	MeshName string `json:"mesh_name"`
	Preset   string `json:"preset"`
}

// RunOrgBellmanFordDetect runs Bellman-Ford negative-cycle & Karp min-mean-cycle detection co-verified on HostAgent.
func (s *Service) RunOrgBellmanFordDetect(ctx context.Context, actor *domain.User, in RunBellmanFordInput) (domain.BellmanFordProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "bellmanford.detect")
	if err != nil {
		return domain.BellmanFordProofRecord{}, err
	}

	spec := bellmanford.PresetBellmanFordSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.MeshName))
	var rep *bellmanford.BellmanFordReport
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
			var hResp agent.DetectHostBellmanFordCycleResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "DetectHostBellmanFordCycle", agent.DetectHostBellmanFordCycleReq{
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
		localRep, bErr := bellmanford.DetectBellmanFordNegativeCycle(spec)
		if bErr != nil {
			return domain.BellmanFordProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, bErr)
		}
		rep = localRep
	}

	nodes := make([]domain.BellmanFordNodeItem, len(rep.NodePotentials))
	for i, np := range rep.NodePotentials {
		nodes[i] = domain.BellmanFordNodeItem{
			NodeName:          np.NodeName,
			PotentialMS:       np.PotentialMS,
			RootedDistanceMS:  np.RootedDistanceMS,
			PredecessorNode:   np.PredecessorNode,
			InNegativeCycle:   np.InNegativeCycle,
			ClampedDistBarPct: np.ClampedDistBarPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.BellmanFordProofRecord{
		ProofID:                       rep.ProofID + "_" + genID("bf")[3:9],
		OrgID:                         org.OrgID,
		ServerID:                      serverID,
		MeshName:                      rep.MeshName,
		Preset:                        rep.Preset,
		NodesCount:                    rep.NodesCount,
		EdgesCount:                    rep.EdgesCount,
		RelaxationPasses:              rep.RelaxationPasses,
		ShortestPathMS:                rep.ShortestPathMS,
		KarpMinMeanCycleMS:            rep.KarpMinMeanCycleMS,
		MaxPotentialViolationMS:       rep.MaxPotentialViolationMS,
		NegativeCycleSumMS:            rep.NegativeCycleSumMS,
		SLALatencyBudgetMS:            rep.SLALatencyBudgetMS,
		BudgetUtilizationPct:          rep.BudgetUtilizationPct,
		ClampedBudgetRingPct:          rep.ClampedBudgetRingPct,
		ShortestPathNodes:             rep.ShortestPathNodes,
		NegativeCycleWitness:          rep.NegativeCycleWitness,
		NegativeCycleFreeVerified:     rep.NegativeCycleFreeVerified,
		DualPotentialFeasibleVerified: rep.DualPotentialFeasibleVerified,
		AssuranceScorePct:             rep.AssuranceScorePct,
		HostAgentVerified:             hostVerified,
		Diagnostic:                    rep.Diagnostic,
		NodePotentials:                nodes,
		Verdict:                       rep.Verdict,
		GateConsistent:                rep.GateConsistent,
		ProofDigestSHA256:             rep.ProofDigestSHA256,
		ProofHeadHex:                  headHex,
		ProofTailHex:                  tailHex,
		VerifiedBy:                    actor.Email,
		VerifiedAt:                    time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.BellmanFordProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBellmanFordProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.BellmanFordProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateConsistent {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "bellmanford", rec.ProofID, "bellmanford.detect", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgBellmanFordProofs lists Bellman-Ford arbitrage/cycle proofs newest-first.
func (s *Service) ListOrgBellmanFordProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.BellmanFordProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "bellmanford.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BellmanFordProofRecord](ctx, s.Core.DB, domain.TableBellmanFordProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].VerifiedAt.After(items[j].VerifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2: Tarjan O(V+E) SCC & 2-SAT Dependency Condenser (/deployments + HostAgent)
// ============================================================================

// RunTarjanSCCInput configures a Tarjan SCC DAG condensation + 2-SAT run.
type RunTarjanSCCInput struct {
	OrgID     string `json:"org_id"`
	ServerID  string `json:"server_id,omitempty"`
	GraphName string `json:"graph_name"`
	Preset    string `json:"preset"`
}

// RunOrgTarjanSCCCondense executes Tarjan O(V+E) SCC condensation & 2-SAT co-verified on HostAgent.
func (s *Service) RunOrgTarjanSCCCondense(ctx context.Context, actor *domain.User, in RunTarjanSCCInput) (domain.TarjanSCCProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "tarjanscc.condense")
	if err != nil {
		return domain.TarjanSCCProofRecord{}, err
	}

	spec := tarjanscc.PresetTarjanSCCSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.GraphName))
	var rep *tarjanscc.TarjanSCCReport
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
			var hResp agent.CondenseHostTarjanSCCResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CondenseHostTarjanSCC", agent.CondenseHostTarjanSCCReq{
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
		localRep, tErr := tarjanscc.CondenseTarjanSCC(spec)
		if tErr != nil {
			return domain.TarjanSCCProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, tErr)
		}
		rep = localRep
	}

	comps := make([]domain.TarjanSCCComponentItem, len(rep.CondensedComponents))
	for i, cc := range rep.CondensedComponents {
		comps[i] = domain.TarjanSCCComponentItem{
			ComponentID:       cc.ComponentID,
			WaveDepth:         cc.WaveDepth,
			Members:           cc.Members,
			MemberCount:       cc.MemberCount,
			IsCyclicLockstep:  cc.IsCyclicLockstep,
			ClampedWaveBarPct: cc.ClampedWaveBarPct,
		}
	}
	assigns := make([]domain.TarjanGuardAssignItem, len(rep.GuardAssignments))
	for i, ga := range rep.GuardAssignments {
		assigns[i] = domain.TarjanGuardAssignItem{
			VarName:       ga.VarName,
			AssignedValue: ga.AssignedValue,
			Conflicted:    ga.Conflicted,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.TarjanSCCProofRecord{
		ProofID:                    rep.ProofID + "_" + genID("ts")[3:9],
		OrgID:                      org.OrgID,
		ServerID:                   serverID,
		GraphName:                  rep.GraphName,
		Preset:                     rep.Preset,
		ServicesCount:              rep.ServicesCount,
		DependenciesCount:          rep.DependenciesCount,
		SCCCount:                   rep.SCCCount,
		MaxSCCSize:                 rep.MaxSCCSize,
		RolloutWavesCount:          rep.RolloutWavesCount,
		MaxRolloutWavesCap:         rep.MaxRolloutWavesCap,
		Clauses2SATCount:           rep.Clauses2SATCount,
		WaveBudgetUtilizationPct:   rep.WaveBudgetUtilizationPct,
		ClampedWaveRingPct:         rep.ClampedWaveRingPct,
		QuotientDAGAcyclicVerified: rep.QuotientDAGAcyclicVerified,
		TwoSATSatisfiable:          rep.TwoSATSatisfiable,
		AllClausesVerified:         rep.AllClausesVerified,
		ContradictionWitness:       rep.ContradictionWitness,
		AssuranceScorePct:          rep.AssuranceScorePct,
		HostAgentVerified:          hostVerified,
		Diagnostic:                 rep.Diagnostic,
		CondensedComponents:        comps,
		GuardAssignments:           assigns,
		Verdict:                    rep.Verdict,
		GateRealizable:             rep.GateRealizable,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		CondensedBy:                actor.Email,
		CondensedAt:                time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.TarjanSCCProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableTarjanSCCProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.TarjanSCCProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateRealizable {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "tarjanscc", rec.ProofID, "tarjanscc.condense", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgTarjanSCCProofs lists Tarjan SCC & 2-SAT proofs newest-first.
func (s *Service) ListOrgTarjanSCCProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.TarjanSCCProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "tarjanscc.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.TarjanSCCProofRecord](ctx, s.Core.DB, domain.TableTarjanSCCProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CondensedAt.After(items[j].CondensedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3: Khachiyan-Shor Volume-Shrinking Ellipsoid Certifier (/servers)
// ============================================================================

// RunEllipsoidInput configures a Khachiyan-Shor deep-cut ellipsoid feasibility run.
type RunEllipsoidInput struct {
	OrgID        string `json:"org_id"`
	EnvelopeName string `json:"envelope_name"`
	Preset       string `json:"preset"`
}

// RunOrgEllipsoidCertify executes Khachiyan-Shor deep-cut ellipsoid feasibility & Chebyshev centering.
func (s *Service) RunOrgEllipsoidCertify(ctx context.Context, actor *domain.User, in RunEllipsoidInput) (domain.EllipsoidProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "ellipsoid.certify")
	if err != nil {
		return domain.EllipsoidProofRecord{}, err
	}

	spec := ellipsoid.PresetEllipsoidSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.EnvelopeName))
	rep, eErr := ellipsoid.CertifyEllipsoidFeasibility(spec)
	if eErr != nil {
		return domain.EllipsoidProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, eErr)
	}

	coords := make([]domain.EllipsoidAxisItem, len(rep.InteriorCoordinates))
	for i, ac := range rep.InteriorCoordinates {
		coords[i] = domain.EllipsoidAxisItem{
			AxisName:           ac.AxisName,
			InteriorValue:      ac.InteriorValue,
			EllipsoidSemiAxis:  ac.EllipsoidSemiAxis,
			ClampedCoordBarPct: ac.ClampedCoordBarPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.EllipsoidProofRecord{
		ProofID:                      rep.ProofID + "_" + genID("el")[3:9],
		OrgID:                        org.OrgID,
		EnvelopeName:                 rep.EnvelopeName,
		Preset:                       rep.Preset,
		DimensionN:                   rep.DimensionN,
		ConstraintsCount:             rep.ConstraintsCount,
		IterationsRun:                rep.IterationsRun,
		ChebyshevSafetyRadius:        rep.ChebyshevSafetyRadius,
		WarnSafetyRadius:             rep.WarnSafetyRadius,
		MaxConstraintViolation:       rep.MaxConstraintViolation,
		TightestConstraintLabel:      rep.TightestConstraintLabel,
		Log10VolumeShrinkRatio:       rep.Log10VolumeShrinkRatio,
		PeakDeepCutAlpha:             rep.PeakDeepCutAlpha,
		PinchUtilizationPct:          rep.PinchUtilizationPct,
		ClampedPinchRingPct:          rep.ClampedPinchRingPct,
		FeasibleInteriorFound:        rep.FeasibleInteriorFound,
		DeepCutEmptyCertified:        rep.DeepCutEmptyCertified,
		KhachiyanVolumeDecayVerified: rep.KhachiyanVolumeDecayVerified,
		AssuranceScorePct:            rep.AssuranceScorePct,
		Diagnostic:                   rep.Diagnostic,
		InteriorCoordinates:          coords,
		Verdict:                      rep.Verdict,
		GateSafe:                     rep.GateSafe,
		ProofDigestSHA256:            rep.ProofDigestSHA256,
		ProofHeadHex:                 headHex,
		ProofTailHex:                 tailHex,
		CertifiedBy:                  actor.Email,
		CertifiedAt:                  time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.EllipsoidProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableEllipsoidProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.EllipsoidProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "ellipsoid", rec.ProofID, "ellipsoid.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgEllipsoidProofs lists Khachiyan-Shor ellipsoid certificates newest-first.
func (s *Service) ListOrgEllipsoidProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.EllipsoidProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "ellipsoid.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.EllipsoidProofRecord](ctx, s.Core.DB, domain.TableEllipsoidProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4: Extended Motzkin-Kaczmarz Telemetry Tomographer (/observability)
// ============================================================================

// RunKaczmarzInput configures an Extended Motzkin-Kaczmarz tomography reconstruction.
type RunKaczmarzInput struct {
	OrgID           string `json:"org_id"`
	TomographerName string `json:"tomographer_name"`
	Preset          string `json:"preset"`
}

// RunOrgKaczmarzReconstruct executes Strohmer-Vershynin / Zouzias-Freris Extended Kaczmarz tomography.
func (s *Service) RunOrgKaczmarzReconstruct(ctx context.Context, actor *domain.User, in RunKaczmarzInput) (domain.KaczmarzScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "kaczmarz.reconstruct")
	if err != nil {
		return domain.KaczmarzScanRecord{}, err
	}

	spec := kaczmarz.PresetKaczmarzSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TomographerName))
	rep, kErr := kaczmarz.ReconstructKaczmarzTomography(spec)
	if kErr != nil {
		return domain.KaczmarzScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, kErr)
	}

	hops := make([]domain.KaczmarzHopItem, len(rep.ReconstructedHops))
	for i, hp := range rep.ReconstructedHops {
		hops[i] = domain.KaczmarzHopItem{
			HopIndex:          hp.HopIndex,
			HopName:           hp.HopName,
			ReconstructedMS:   hp.ReconstructedMS,
			HopShareOfPeakPct: hp.HopShareOfPeakPct,
			HopStatus:         hp.HopStatus,
			ClampedHopBarPct:  hp.ClampedHopBarPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.KaczmarzScanRecord{
		ScanID:                  rep.ScanID + "_" + genID("kz")[3:9],
		OrgID:                   org.OrgID,
		TomographerName:         rep.TomographerName,
		Preset:                  rep.Preset,
		HopsCount:               rep.HopsCount,
		ProbesCount:             rep.ProbesCount,
		ProjectionsRun:          rep.ProjectionsRun,
		NormalEqResidualNorm:    rep.NormalEqResidualNorm,
		OrthogonalNoiseNormMS:   rep.OrthogonalNoiseNormMS,
		FrobeniusNormA:          rep.FrobeniusNormA,
		PeakHopLatencyMS:        rep.PeakHopLatencyMS,
		PeakBottleneckHop:       rep.PeakBottleneckHop,
		HopLatencyCapMS:         rep.HopLatencyCapMS,
		CapUtilizationPct:       rep.CapUtilizationPct,
		ClampedCapRingPct:       rep.ClampedCapRingPct,
		LeastSquaresConvergedOK: rep.LeastSquaresConvergedOK,
		FullColumnRankVerified:  rep.FullColumnRankVerified,
		HealthScorePct:          rep.HealthScorePct,
		Diagnostic:              rep.Diagnostic,
		ReconstructedHops:       hops,
		Verdict:                 rep.Verdict,
		GateHealthy:             rep.GateHealthy,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		ReconstructedBy:         actor.Email,
		ReconstructedAt:         time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.KaczmarzScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableKaczmarzScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.KaczmarzScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateHealthy {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "kaczmarz", rec.ScanID, "kaczmarz.reconstruct", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgKaczmarzScans lists Extended Kaczmarz tomography scans newest-first.
func (s *Service) ListOrgKaczmarzScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.KaczmarzScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "kaczmarz.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.KaczmarzScanRecord](ctx, s.Core.DB, domain.TableKaczmarzScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].ReconstructedAt.After(items[j].ReconstructedAt) })
	return items, nil
}
