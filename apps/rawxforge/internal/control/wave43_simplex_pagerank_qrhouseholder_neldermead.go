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
	"github.com/ericsonweah/rawgo/primitives/neldermead"
	"github.com/ericsonweah/rawgo/primitives/pagerank"
	"github.com/ericsonweah/rawgo/primitives/qrhouseholder"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/simplex"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: Dantzig Two-Phase Revised Simplex & Bland Anti-Cycling (/servers + HostAgent)
// ============================================================================

// RunSimplexInput configures a Two-Phase Revised Simplex host placement certification run.
type RunSimplexInput struct {
	OrgID         string `json:"org_id"`
	ServerID      string `json:"server_id,omitempty"`
	PlacementName string `json:"placement_name"`
	Preset        string `json:"preset"`
}

// RunOrgSimplexCertify executes Two-Phase Revised Simplex certification co-verified on HostAgent.
func (s *Service) RunOrgSimplexCertify(ctx context.Context, actor *domain.User, in RunSimplexInput) (domain.SimplexProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "simplex.certify")
	if err != nil {
		return domain.SimplexProofRecord{}, err
	}

	spec := simplex.PresetSimplexSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PlacementName))
	var rep *simplex.SimplexReport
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
			var hResp agent.CertifyHostSimplexPlacementResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostSimplexPlacement", agent.CertifyHostSimplexPlacementReq{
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
		localRep, sErr := simplex.CertifySimplexPlacement(spec)
		if sErr != nil {
			return domain.SimplexProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, sErr)
		}
		rep = localRep
	}

	allocs := make([]domain.SimplexVarAllocationRecordItem, len(rep.Allocations))
	for i, a := range rep.Allocations {
		allocs[i] = domain.SimplexVarAllocationRecordItem{
			VarIndex:           a.VarIndex,
			VarName:            a.VarName,
			OptimalUnits:       a.OptimalUnits,
			UpperBound:         a.UpperBound,
			UnitCostUSD:        a.UnitCostUSD,
			LineHourlyUSD:      a.LineHourlyUSD,
			ReducedCost:        a.ReducedCost,
			InFinalBasis:       a.InFinalBasis,
			ClampedSpendBarPct: a.ClampedSpendBarPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.SimplexProofRecord{
		ProofID:                       rep.ProofID + "_" + genID("sx")[3:9],
		OrgID:                         org.OrgID,
		ServerID:                      serverID,
		PlacementName:                 rep.PlacementName,
		Preset:                        rep.Preset,
		StructuralVarsCount:           rep.StructuralVarsCount,
		StandardRowsCount:             rep.StandardRowsCount,
		StandardColsCount:             rep.StandardColsCount,
		Phase1Pivots:                  rep.Phase1Pivots,
		Phase2Pivots:                  rep.Phase2Pivots,
		TotalBlandPivots:              rep.TotalBlandPivots,
		DegenerateZeroPivots:          rep.DegenerateZeroPivots,
		DegenerateWarnThreshold:       rep.DegenerateWarnThreshold,
		Phase1ArtificialSum:           rep.Phase1ArtificialSum,
		PrimalObjectiveUSD:            rep.PrimalObjectiveUSD,
		DualObjectiveUSD:              rep.DualObjectiveUSD,
		HourlyBudgetCapUSD:            rep.HourlyBudgetCapUSD,
		StrongDualityGap:              rep.StrongDualityGap,
		MaxPrimalFeasibilityViolation: rep.MaxPrimalFeasibilityViolation,
		MinReducedCost:                rep.MinReducedCost,
		MaxComplementarySlacknessErr:  rep.MaxComplementarySlacknessErr,
		FarkasWitnessDotB:             rep.FarkasWitnessDotB,
		BudgetUtilizationPct:          rep.BudgetUtilizationPct,
		ClampedBudgetRingPct:          rep.ClampedBudgetRingPct,
		Status:                        rep.Status,
		PrimalFeasibleVerified:        rep.PrimalFeasibleVerified,
		DualOptimalityVerified:        rep.DualOptimalityVerified,
		ZeroDualityGapVerified:        rep.ZeroDualityGapVerified,
		FarkasRayVerified:             rep.FarkasRayVerified,
		UnboundedRayVerified:          rep.UnboundedRayVerified,
		BlandAntiCyclingActive:        rep.BlandAntiCyclingActive,
		AssuranceScorePct:             rep.AssuranceScorePct,
		HostAgentVerified:             hostVerified,
		Diagnostic:                    rep.Diagnostic,
		Allocations:                   allocs,
		Verdict:                       rep.Verdict,
		GateVertexSafe:                rep.GateVertexSafe,
		ProofDigestSHA256:             rep.ProofDigestSHA256,
		ProofHeadHex:                  headHex,
		ProofTailHex:                  tailHex,
		CertifiedBy:                   actor.Email,
		CertifiedAt:                   time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.SimplexProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSimplexProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.SimplexProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateVertexSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "simplex", rec.ProofID, "simplex.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgSimplexProofs lists Two-Phase Revised Simplex certificates newest-first.
func (s *Service) ListOrgSimplexProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.SimplexProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "simplex.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.SimplexProofRecord](ctx, s.Core.DB, domain.TableSimplexProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2: Brin-Page Power-Iteration & Perron-Frobenius Centrality (/networking + HostAgent)
// ============================================================================

// RunPageRankInput configures a service-mesh PageRank centrality audit run.
type RunPageRankInput struct {
	OrgID        string  `json:"org_id"`
	ServerID     string  `json:"server_id,omitempty"`
	MeshName     string  `json:"mesh_name"`
	Preset       string  `json:"preset"`
	DampingAlpha float64 `json:"damping_alpha,omitempty"`
}

// RunOrgPageRankAudit executes PageRank spectral centrality certification co-verified on HostAgent.
func (s *Service) RunOrgPageRankAudit(ctx context.Context, actor *domain.User, in RunPageRankInput) (domain.PageRankProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "pagerank.audit")
	if err != nil {
		return domain.PageRankProofRecord{}, err
	}

	spec := pagerank.PresetPageRankSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.MeshName))
	if in.DampingAlpha >= 0.50 && in.DampingAlpha <= 0.98 {
		spec.DampingAlpha = in.DampingAlpha
	}
	var rep *pagerank.PageRankReport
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
			var hResp agent.AuditHostPageRankCentralityResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "AuditHostPageRankCentrality", agent.AuditHostPageRankCentralityReq{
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
		localRep, pErr := pagerank.AuditPageRankCentrality(spec)
		if pErr != nil {
			return domain.PageRankProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, pErr)
		}
		rep = localRep
	}

	nodes := make([]domain.PageRankNodeRecordItem, len(rep.NodeCentralities))
	for i, nd := range rep.NodeCentralities {
		nodes[i] = domain.PageRankNodeRecordItem{
			RankOrder:            nd.RankOrder,
			ServiceName:          nd.ServiceName,
			StationaryMass:       nd.StationaryMass,
			StationaryPct:        nd.StationaryPct,
			OutDegreeEdges:       nd.OutDegreeEdges,
			InDegreeEdges:        nd.InDegreeEdges,
			IsDanglingSink:       nd.IsDanglingSink,
			ClampedCentralityPct: nd.ClampedCentralityPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.PageRankProofRecord{
		ProofID:                      rep.ProofID + "_" + genID("pr")[3:9],
		OrgID:                        org.OrgID,
		ServerID:                     serverID,
		MeshName:                     rep.MeshName,
		Preset:                       rep.Preset,
		ServicesCount:                rep.ServicesCount,
		EdgesCount:                   rep.EdgesCount,
		DanglingSinksCount:           rep.DanglingSinksCount,
		PowerIterationsRun:           rep.PowerIterationsRun,
		DampingAlpha:                 rep.DampingAlpha,
		SubdominantEigenMag:          rep.SubdominantEigenMag,
		SpectralGap:                  rep.SpectralGap,
		ObservedContractionRatio:     rep.ObservedContractionRatio,
		StationaryL1Residual:         rep.StationaryL1Residual,
		APosterioriL1ErrorBound:      rep.APosterioriL1ErrorBound,
		DominantHubService:           rep.DominantHubService,
		MaxNodeCentrality:            rep.MaxNodeCentrality,
		MaxNodeCentralityPct:         rep.MaxNodeCentrality * 100.0,
		MaxNodeCentralityCap:         rep.MaxNodeCentralityCap,
		MaxNodeCentralityCapPct:      rep.MaxNodeCentralityCap * 100.0,
		HerfindahlIndex:              rep.HerfindahlIndex,
		EffectiveNodesSpread:         rep.EffectiveNodesSpread,
		ShannonEntropyBits:           rep.ShannonEntropyBits,
		CentralityCapUtilizationPct:  rep.CentralityCapUtilizationPct,
		ClampedCentralityRingPct:     rep.ClampedCentralityRingPct,
		StochasticConservationOK:     rep.StochasticConservationOK,
		BanachContractionVerified:    rep.BanachContractionVerified,
		StationaryFixedPointVerified: rep.StationaryFixedPointVerified,
		AssuranceScorePct:            rep.AssuranceScorePct,
		HostAgentVerified:            hostVerified,
		Diagnostic:                   rep.Diagnostic,
		NodeCentralities:             nodes,
		Verdict:                      rep.Verdict,
		GateCentralitySafe:           rep.GateCentralitySafe,
		ProofDigestSHA256:            rep.ProofDigestSHA256,
		ProofHeadHex:                 headHex,
		ProofTailHex:                 tailHex,
		AuditedBy:                    actor.Email,
		AuditedAt:                    time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.PageRankProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TablePageRankProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.PageRankProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateCentralitySafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "pagerank", rec.ProofID, "pagerank.audit", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgPageRankProofs lists PageRank spectral centrality proofs newest-first.
func (s *Service) ListOrgPageRankProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.PageRankProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "pagerank.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.PageRankProofRecord](ctx, s.Core.DB, domain.TablePageRankProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].AuditedAt.After(items[j].AuditedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3: Householder Rank-Revealing QR Orthogonal Sensor Regression (/observability)
// ============================================================================

// RunQRHouseholderInput configures a Businger-Golub RRQR observability sensor regression scan.
type RunQRHouseholderInput struct {
	OrgID        string `json:"org_id"`
	AnalyzerName string `json:"analyzer_name"`
	Preset       string `json:"preset"`
}

// RunOrgQRHouseholderFactorize executes Rank-Revealing Householder QR regression.
func (s *Service) RunOrgQRHouseholderFactorize(ctx context.Context, actor *domain.User, in RunQRHouseholderInput) (domain.QRHouseholderScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "qrhouseholder.factorize")
	if err != nil {
		return domain.QRHouseholderScanRecord{}, err
	}

	spec := qrhouseholder.PresetQRHouseholderSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.AnalyzerName))
	rep, err := qrhouseholder.FactorizeAndSolveRRQR(spec)
	if err != nil {
		return domain.QRHouseholderScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	coeffs := make([]domain.QRSensorCoefficientRecordItem, len(rep.SensorCoefficients))
	for i, c := range rep.SensorCoefficients {
		coeffs[i] = domain.QRSensorCoefficientRecordItem{
			OriginalColIndex: c.OriginalColIndex,
			PivotRankOrder:   c.PivotRankOrder,
			SensorName:       c.SensorName,
			RDiagonalAbs:     c.RDiagonalAbs,
			FittedWeight:     c.FittedWeight,
			PrunedCollinear:  c.PrunedCollinear,
			SensorStatus:     c.SensorStatus,
			ClampedWeightPct: c.ClampedWeightPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.QRHouseholderScanRecord{
		ScanID:                     rep.ScanID + "_" + genID("qr")[3:9],
		OrgID:                      org.OrgID,
		AnalyzerName:               rep.AnalyzerName,
		Preset:                     rep.Preset,
		ObservationsM:              rep.ObservationsM,
		SensorsN:                   rep.SensorsN,
		NumericalRankR:             rep.NumericalRankR,
		PrunedCollinearSensors:     rep.PrunedCollinearSensors,
		HouseholderReflectors:      rep.HouseholderReflectors,
		ColumnPivotsSwapped:        rep.ColumnPivotsSwapped,
		LeadingR11Abs:              rep.LeadingR11Abs,
		MinActiveRkkAbs:            rep.MinActiveRkkAbs,
		ActiveSubmatrixCond2:       rep.ActiveSubmatrixCond2,
		MaxConditionCap:            rep.MaxConditionCap,
		RelativeFitResidual:        rep.RelativeFitResidual,
		MaxRelativeResidualCap:     rep.MaxRelativeResidualCap,
		OrthogonalityDefectFrob:    rep.OrthogonalityDefectFrob,
		FactorizationBackwardErr:   rep.FactorizationBackwardErr,
		NormalEqOrthogonalErr:      rep.NormalEqOrthogonalErr,
		ResidualBudgetUtilPct:      rep.ResidualBudgetUtilPct,
		ClampedResidualRingPct:     rep.ClampedResidualRingPct,
		OrthogonalityVerified:      rep.OrthogonalityVerified,
		BackwardStabilityVerified:  rep.BackwardStabilityVerified,
		RDiagonalDecayMonotoneOK:   rep.RDiagonalDecayMonotoneOK,
		NormalResidualOrthogonalOK: rep.NormalResidualOrthogonalOK,
		HealthScorePct:             rep.HealthScorePct,
		Diagnostic:                 rep.Diagnostic,
		SensorCoefficients:         coeffs,
		Verdict:                    rep.Verdict,
		GateOrthogonalSafe:         rep.GateOrthogonalSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		ScannedBy:                  actor.Email,
		ScannedAt:                  time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.QRHouseholderScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableQRHouseholderScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.QRHouseholderScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateOrthogonalSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "qrhouseholder", rec.ScanID, "qrhouseholder.factorize", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgQRHouseholderScans lists Rank-Revealing Householder QR scans newest-first.
func (s *Service) ListOrgQRHouseholderScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.QRHouseholderScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "qrhouseholder.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.QRHouseholderScanRecord](ctx, s.Core.DB, domain.TableQRHouseholderScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4: Nelder-Mead Polytope Derivative-Free Autoscaler & Spend Tuner (/billing)
// ============================================================================

// RunNelderMeadInput configures a Nelder-Mead derivative-free spend tuner run.
type RunNelderMeadInput struct {
	OrgID     string `json:"org_id"`
	TunerName string `json:"tuner_name"`
	Preset    string `json:"preset"`
}

// RunOrgNelderMeadTune executes Nelder-Mead simplex reflection-contraction optimization.
func (s *Service) RunOrgNelderMeadTune(ctx context.Context, actor *domain.User, in RunNelderMeadInput) (domain.NelderMeadPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "neldermead.tune")
	if err != nil {
		return domain.NelderMeadPlanRecord{}, err
	}

	spec := neldermead.PresetNelderMeadSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TunerName))
	rep, err := neldermead.OptimizeNelderMeadTuner(spec)
	if err != nil {
		return domain.NelderMeadPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	knobs := make([]domain.NelderMeadKnobRecordItem, len(rep.KnobAllocations))
	for i, k := range rep.KnobAllocations {
		knobs[i] = domain.NelderMeadKnobRecordItem{
			KnobName:           k.KnobName,
			OptimalValue:       k.OptimalValue,
			LowerBound:         k.LowerBound,
			UpperBound:         k.UpperBound,
			LineHourlyUSD:      k.LineHourlyUSD,
			CompassMinDelta:    k.CompassMinDelta,
			ClampedSpendBarPct: k.ClampedSpendBarPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.NelderMeadPlanRecord{
		PlanID:                    rep.PlanID + "_" + genID("nm")[3:9],
		OrgID:                     org.OrgID,
		TunerName:                 rep.TunerName,
		Preset:                    rep.Preset,
		DimensionN:                rep.DimensionN,
		SimplexVerticesCount:      rep.SimplexVerticesCount,
		IterationsRun:             rep.IterationsRun,
		FunctionEvaluations:       rep.FunctionEvaluations,
		ReflectionSteps:           rep.ReflectionSteps,
		ExpansionSteps:            rep.ExpansionSteps,
		OutsideContractionSteps:   rep.OutsideContractionSteps,
		InsideContractionSteps:    rep.InsideContractionSteps,
		ShrinkSteps:               rep.ShrinkSteps,
		TerminalSimplexDiameter:   rep.TerminalSimplexDiameter,
		TerminalVertexValueSpread: rep.TerminalVertexValueSpread,
		AchievedP99LatencyMS:      rep.AchievedP99LatencyMS,
		LatencySLACapMS:           rep.LatencySLACapMS,
		TotalHourlySpendUSD:       rep.TotalHourlySpendUSD,
		HourlyBudgetCapUSD:        rep.HourlyBudgetCapUSD,
		CompositeObjectiveVal:     rep.CompositeObjectiveVal,
		MinCompassProbeDelta:      rep.MinCompassProbeDelta,
		SpendUtilizationPct:       rep.SpendUtilizationPct,
		ClampedSpendRingPct:       rep.ClampedSpendRingPct,
		SimplexDiameterConverged:  rep.SimplexDiameterConverged,
		CompassStationaryVerified: rep.CompassStationaryVerified,
		LatencySLASatisfiedOK:     rep.LatencySLASatisfiedOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		Diagnostic:                rep.Diagnostic,
		KnobAllocations:           knobs,
		Verdict:                   rep.Verdict,
		GateTunerSafe:             rep.GateTunerSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		TunedBy:                   actor.Email,
		TunedAt:                   time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.NelderMeadPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableNelderMeadPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.NelderMeadPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateTunerSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "neldermead", rec.PlanID, "neldermead.tune", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgNelderMeadPlans lists Nelder-Mead derivative-free spend tuner plans newest-first.
func (s *Service) ListOrgNelderMeadPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.NelderMeadPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "neldermead.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.NelderMeadPlanRecord](ctx, s.Core.DB, domain.TableNelderMeadPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].TunedAt.After(items[j].TunedAt) })
	return items, nil
}
