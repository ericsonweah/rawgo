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
	"github.com/ericsonweah/rawgo/primitives/bicg"
	"github.com/ericsonweah/rawgo/primitives/biconnected"
	"github.com/ericsonweah/rawgo/primitives/dekkerroot"
	"github.com/ericsonweah/rawgo/primitives/quickhull"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: Hopcroft-Tarjan O(V + E) Edge-Stack Biconnected (/servers + HostAgent)
// ============================================================================

// RunBiconnectedInput configures a Hopcroft-Tarjan biconnected components & cut-vertex run.
type RunBiconnectedInput struct {
	OrgID    string `json:"org_id"`
	ServerID string `json:"server_id,omitempty"`
	MeshName string `json:"mesh_name"`
	Preset   string `json:"preset"`
}

// RunOrgBiconnectedCertify executes Hopcroft-Tarjan biconnected certification co-verified on HostAgent.
func (s *Service) RunOrgBiconnectedCertify(ctx context.Context, actor *domain.User, in RunBiconnectedInput) (domain.BiconnectedProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "biconnected.certify")
	if err != nil {
		return domain.BiconnectedProofRecord{}, err
	}

	spec := biconnected.PresetBiconnectedSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.MeshName))
	var rep *biconnected.BiconnectedReport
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
			var hResp agent.CertifyHostBiconnectedResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostBiconnected", agent.CertifyHostBiconnectedReq{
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
		localRep, bErr := biconnected.CertifyBiconnected(spec)
		if bErr != nil {
			return domain.BiconnectedProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, bErr)
		}
		rep = localRep
	}

	blocks := make([]domain.BiconnectedBlockRecordItem, len(rep.Blocks))
	for i, b := range rep.Blocks {
		blocks[i] = domain.BiconnectedBlockRecordItem{
			BlockID:           b.BlockID,
			VerticesCount:     b.VerticesCount,
			EdgesCount:        b.EdgesCount,
			MemberNodes:       b.MemberNodes,
			BoundaryCutCount:  b.BoundaryCutCount,
			BlockRole:         b.BlockRole,
			ClampedDensityPct: b.ClampedDensityPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.BiconnectedProofRecord{
		ProofID:                     rep.ProofID + "_" + genID("bc")[3:9],
		OrgID:                       org.OrgID,
		ServerID:                    serverID,
		MeshName:                    rep.MeshName,
		Preset:                      rep.Preset,
		VerticesCount:               rep.VerticesCount,
		EdgesCount:                  rep.EdgesCount,
		BlocksCount:                 rep.BlocksCount,
		ArticulationCutCount:        rep.ArticulationCutCount,
		MaxAllowedCutVertices:       rep.MaxAllowedCutVertices,
		ArticulationCutVertices:     rep.ArticulationCutVertices,
		WorstCutDisconnectedNodes:   rep.WorstCutDisconnectedNodes,
		MaxCutDisconnectedCap:       rep.MaxCutDisconnectedCap,
		EdgeStackPushes:             rep.EdgeStackPushes,
		EdgeStackBlockPops:          rep.EdgeStackBlockPops,
		BlockCutTreeNodes:           rep.BlockCutTreeNodes,
		BlockCutTreeEdges:           rep.BlockCutTreeEdges,
		ExposureUtilizationPct:      rep.ExposureUtilizationPct,
		ClampedExposureRingPct:      rep.ClampedExposureRingPct,
		EdgePartitionExactVerified:  rep.EdgePartitionExactVerified,
		BlockCutTreeAcyclicVerified: rep.BlockCutTreeAcyclicVerified,
		VertexRemovalAgreementOK:    rep.VertexRemovalAgreementOK,
		AssuranceScorePct:           rep.AssuranceScorePct,
		HostAgentVerified:           hostVerified,
		Diagnostic:                  rep.Diagnostic,
		Blocks:                      blocks,
		Verdict:                     rep.Verdict,
		GateBiconnectedSafe:         rep.GateBiconnectedSafe,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		ProofHeadHex:                headHex,
		ProofTailHex:                tailHex,
		CertifiedBy:                 actor.Email,
		CertifiedAt:                 time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.BiconnectedProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBiconnectedProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.BiconnectedProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateBiconnectedSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "biconnected", rec.ProofID, "biconnected.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgBiconnectedProofs lists Hopcroft-Tarjan biconnected proofs newest-first.
func (s *Service) ListOrgBiconnectedProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.BiconnectedProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "biconnected.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BiconnectedProofRecord](ctx, s.Core.DB, domain.TableBiconnectedProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2: Barber-Dobkin-Huhdanpaa Quickhull (/networking + HostAgent)
// ============================================================================

// RunQuickhullInput configures a Barber-Dobkin-Huhdanpaa Quickhull certification run.
type RunQuickhullInput struct {
	OrgID     string `json:"org_id"`
	ServerID  string `json:"server_id,omitempty"`
	CloudName string `json:"cloud_name"`
	Preset    string `json:"preset"`
}

// RunOrgQuickhullCertify executes Barber-Dobkin-Huhdanpaa Quickhull certification co-verified on HostAgent.
func (s *Service) RunOrgQuickhullCertify(ctx context.Context, actor *domain.User, in RunQuickhullInput) (domain.QuickhullProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "quickhull.certify")
	if err != nil {
		return domain.QuickhullProofRecord{}, err
	}

	spec := quickhull.PresetQuickhullSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.CloudName))
	var rep *quickhull.QuickhullReport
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
			var hResp agent.CertifyHostQuickhullResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostQuickhull", agent.CertifyHostQuickhullReq{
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
		localRep, qErr := quickhull.CertifyQuickhull(spec)
		if qErr != nil {
			return domain.QuickhullProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, qErr)
		}
		rep = localRep
	}

	verts := make([]domain.QuickhullExtremeRecordItem, len(rep.ExtremeVertices))
	for i, v := range rep.ExtremeVertices {
		verts[i] = domain.QuickhullExtremeRecordItem{
			HullOrderIndex:   v.HullOrderIndex,
			SampleLabel:      v.SampleLabel,
			DiscoveryRole:    v.DiscoveryRole,
			LatencyMS:        v.LatencyMS,
			JitterMS:         v.JitterMS,
			OutgoingEdgeLen:  v.OutgoingEdgeLen,
			ClampedExcursPct: v.ClampedExcursPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.QuickhullProofRecord{
		ProofID:                     rep.ProofID + "_" + genID("qh")[3:9],
		OrgID:                       org.OrgID,
		ServerID:                    serverID,
		CloudName:                   rep.CloudName,
		Preset:                      rep.Preset,
		TotalSamplesN:               rep.TotalSamplesN,
		HullVerticesH:               rep.HullVerticesH,
		RecursiveFacetCalls:         rep.RecursiveFacetCalls,
		FarthestApexSelections:      rep.FarthestApexSelections,
		TriangleInteriorPrunedCount: rep.TriangleInteriorPrunedCount,
		MaxRecursionDepth:           rep.MaxRecursionDepth,
		MaxHullLatencyMS:            rep.MaxHullLatencyMS,
		MaxHullJitterMS:             rep.MaxHullJitterMS,
		MaxLatencyCapMS:             rep.MaxLatencyCapMS,
		MaxJitterCapMS:              rep.MaxJitterCapMS,
		ShoelaceHullArea:            rep.ShoelaceHullArea,
		HullPerimeter:               rep.HullPerimeter,
		EnvelopeUtilizationPct:      rep.EnvelopeUtilizationPct,
		ClampedEnvelopeRingPct:      rep.ClampedEnvelopeRingPct,
		AllPointsEnclosedOK:         rep.AllPointsEnclosedOK,
		StrictCCWHullOK:             rep.StrictCCWHullOK,
		FacetOutwardNormalsOK:       rep.FacetOutwardNormalsOK,
		AssuranceScorePct:           rep.AssuranceScorePct,
		HostAgentVerified:           hostVerified,
		Diagnostic:                  rep.Diagnostic,
		ExtremeVertices:             verts,
		Verdict:                     rep.Verdict,
		GateQuickhullSafe:           rep.GateQuickhullSafe,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		ProofHeadHex:                headHex,
		ProofTailHex:                tailHex,
		CertifiedBy:                 actor.Email,
		CertifiedAt:                 time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.QuickhullProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableQuickhullProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.QuickhullProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateQuickhullSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "quickhull", rec.ProofID, "quickhull.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgQuickhullProofs lists Barber-Dobkin-Huhdanpaa Quickhull proofs newest-first.
func (s *Service) ListOrgQuickhullProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.QuickhullProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "quickhull.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.QuickhullProofRecord](ctx, s.Core.DB, domain.TableQuickhullProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3: Fletcher Dual-Tridiagonal Biconjugate Gradient BiCG (/observability)
// ============================================================================

// RunBiCGInput configures a Fletcher dual Biconjugate Gradient scan.
type RunBiCGInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgBiCGScan executes a Fletcher dual Biconjugate Gradient scan.
func (s *Service) RunOrgBiCGScan(ctx context.Context, actor *domain.User, in RunBiCGInput) (domain.BiCGScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "bicg.scan")
	if err != nil {
		return domain.BiCGScanRecord{}, err
	}

	spec := bicg.PresetBiCGSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := bicg.ScanBiCG(spec)
	if err != nil {
		return domain.BiCGScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	vars := make([]domain.BiCGVariableRecordItem, len(rep.Variables))
	for i, vr := range rep.Variables {
		vars[i] = domain.BiCGVariableRecordItem{
			VarIndex:         vr.VarIndex,
			VarLabel:         vr.VarLabel,
			PrimalSolvedX:    vr.PrimalSolvedX,
			AdjointSolvedXT:  vr.AdjointSolvedXT,
			RowSkewNorm2:     vr.RowSkewNorm2,
			BiconjugateMode:  vr.BiconjugateMode,
			ClampedPrimalPct: vr.ClampedPrimalPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.BiCGScanRecord{
		ScanID:                  rep.ScanID + "_" + genID("bg")[3:9],
		OrgID:                   org.OrgID,
		ScannerName:             rep.ScannerName,
		Preset:                  rep.Preset,
		DimensionN:              rep.DimensionN,
		BiCGStepsRun:            rep.BiCGStepsRun,
		ForwardMatVecsA:         rep.ForwardMatVecsA,
		AdjointMatVecsAT:        rep.AdjointMatVecsAT,
		MinDualPivotRhoAbs:      rep.MinDualPivotRhoAbs,
		PrimalRelResidualNorm2:  rep.PrimalRelResidualNorm2,
		AdjointRelResidualNorm2: rep.AdjointRelResidualNorm2,
		ResidualTolerance:       rep.ResidualTolerance,
		SkewAsymmetryRatioPct:   rep.SkewAsymmetryRatioPct,
		MaxSkewCapPct:           rep.MaxSkewCapPct,
		ClampedSkewRingPct:      rep.ClampedSkewRingPct,
		BiOrthogonalityVerified: rep.BiOrthogonalityVerified,
		ABiconjugacyVerified:    rep.ABiconjugacyVerified,
		DualSystemConvergedOK:   rep.DualSystemConvergedOK,
		HealthScorePct:          rep.HealthScorePct,
		Diagnostic:              rep.Diagnostic,
		Variables:               vars,
		Verdict:                 rep.Verdict,
		GateBiCGSafe:            rep.GateBiCGSafe,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		ScannedBy:               actor.Email,
		ScannedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.BiCGScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBiCGScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.BiCGScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateBiCGSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "bicg", rec.ScanID, "bicg.scan", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgBiCGScans lists Fletcher dual BiCG scans newest-first.
func (s *Service) ListOrgBiCGScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.BiCGScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "bicg.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BiCGScanRecord](ctx, s.Core.DB, domain.TableBiCGScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4: Dekker's Contrapoint Secant-Bisection Tariff Optimizer (/billing)
// ============================================================================

// RunDekkerRootInput configures a Dekker contrapoint secant-bisection tariff optimization run.
type RunDekkerRootInput struct {
	OrgID      string `json:"org_id"`
	SolverName string `json:"solver_name"`
	Preset     string `json:"preset"`
}

// RunOrgDekkerRootSolve executes Dekker's contrapoint secant-bisection tariff clearing.
func (s *Service) RunOrgDekkerRootSolve(ctx context.Context, actor *domain.User, in RunDekkerRootInput) (domain.DekkerRootPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "dekkerroot.solve")
	if err != nil {
		return domain.DekkerRootPlanRecord{}, err
	}

	spec := dekkerroot.PresetDekkerRootSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.SolverName))
	rep, err := dekkerroot.SolveDekkerRootTariff(spec)
	if err != nil {
		return domain.DekkerRootPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	chs := make([]domain.DekkerChannelRecordItem, len(rep.ChannelResults))
	for i, ch := range rep.ChannelResults {
		chs[i] = domain.DekkerChannelRecordItem{
			ChannelName:          ch.ChannelName,
			EquilibriumUnits:     ch.EquilibriumUnits,
			OptimalSpendUSD:      ch.OptimalSpendUSD,
			MarginalResidualAbs:  ch.MarginalResidualAbs,
			FinalContrapointGap:  ch.FinalContrapointGap,
			SecantStepsAccepted:  ch.SecantStepsAccepted,
			BisectionFallbacks:   ch.BisectionFallbacks,
			TotalDekkerEvals:     ch.TotalDekkerEvals,
			PureBisectionEvals:   ch.PureBisectionEvals,
			ClampedSpendSharePct: ch.ClampedSpendSharePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.DekkerRootPlanRecord{
		PlanID:                   rep.PlanID + "_" + genID("dk")[3:9],
		OrgID:                    org.OrgID,
		SolverName:               rep.SolverName,
		Preset:                   rep.Preset,
		ChannelsCount:            rep.ChannelsCount,
		TotalDekkerEvaluations:   rep.TotalDekkerEvaluations,
		TotalPureBisectionEvals:  rep.TotalPureBisectionEvals,
		SavedEvalsVsBisection:    rep.SavedEvalsVsBisection,
		TotalSecantAccepted:      rep.TotalSecantAccepted,
		TotalBisectionFallbacks:  rep.TotalBisectionFallbacks,
		SecantOrderGoldenPhi:     rep.SecantOrderGoldenPhi,
		TotalEquilibriumSpendUSD: rep.TotalEquilibriumSpendUSD,
		HourlyBudgetCapUSD:       rep.HourlyBudgetCapUSD,
		MaxMarginalResidualAbs:   rep.MaxMarginalResidualAbs,
		SpendUtilizationPct:      rep.SpendUtilizationPct,
		ClampedSpendRingPct:      rep.ClampedSpendRingPct,
		ContrapointInvariantOK:   rep.ContrapointInvariantOK,
		SuperlinearGainVerified:  rep.SuperlinearGainVerified,
		ResidualConvergedOK:      rep.ResidualConvergedOK,
		AssuranceScorePct:        rep.AssuranceScorePct,
		Diagnostic:               rep.Diagnostic,
		ChannelResults:           chs,
		Verdict:                  rep.Verdict,
		GateDekkerSafe:           rep.GateDekkerSafe,
		ProofDigestSHA256:        rep.ProofDigestSHA256,
		ProofHeadHex:             headHex,
		ProofTailHex:             tailHex,
		SolvedBy:                 actor.Email,
		SolvedAt:                 time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.DekkerRootPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableDekkerRootPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.DekkerRootPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateDekkerSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "dekkerroot", rec.PlanID, "dekkerroot.solve", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgDekkerRootPlans lists Dekker contrapoint tariff plans newest-first.
func (s *Service) ListOrgDekkerRootPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.DekkerRootPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "dekkerroot.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.DekkerRootPlanRecord](ctx, s.Core.DB, domain.TableDekkerRootPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
