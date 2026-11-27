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
	"github.com/ericsonweah/rawgo/primitives/jarvismarch"
	"github.com/ericsonweah/rawgo/primitives/kosarajuscc"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/shubertpiyavskii"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/tfqmr"
)

// ============================================================================
// Pillar 1: Kosaraju-Sharir Two-Pass Transpose-DFS SCC (/servers + HostAgent)
// ============================================================================

// RunKosarajuSCCInput configures a Kosaraju-Sharir two-pass SCC & condensation DAG run.
type RunKosarajuSCCInput struct {
	OrgID     string `json:"org_id"`
	ServerID  string `json:"server_id,omitempty"`
	GraphName string `json:"graph_name"`
	Preset    string `json:"preset"`
}

// RunOrgKosarajuSCCCertify executes Kosaraju-Sharir two-pass SCC certification co-verified on HostAgent.
func (s *Service) RunOrgKosarajuSCCCertify(ctx context.Context, actor *domain.User, in RunKosarajuSCCInput) (domain.KosarajuSCCProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "kosarajuscc.certify")
	if err != nil {
		return domain.KosarajuSCCProofRecord{}, err
	}

	spec := kosarajuscc.PresetKosarajuSCCSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.GraphName))
	var rep *kosarajuscc.KosarajuSCCReport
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
			var hResp agent.CertifyHostKosarajuSCCResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostKosarajuSCC", agent.CertifyHostKosarajuSCCReq{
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
		localRep, kErr := kosarajuscc.CertifyKosarajuSCC(spec)
		if kErr != nil {
			return domain.KosarajuSCCProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, kErr)
		}
		rep = localRep
	}

	units := make([]domain.KosarajuUnitRecordItem, len(rep.UnitItems))
	for i, u := range rep.UnitItems {
		units[i] = domain.KosarajuUnitRecordItem{
			UnitName:            u.UnitName,
			Pass1FinishOrder:    u.Pass1FinishOrder,
			SCCIndex:            u.SCCIndex,
			SCCSize:             u.SCCSize,
			CondensationStage:   u.CondensationStage,
			ScheduleRole:        u.ScheduleRole,
			ClampedStageProgPct: u.ClampedStageProgPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.KosarajuSCCProofRecord{
		ProofID:                    rep.ProofID + "_" + genID("kj")[3:9],
		OrgID:                      org.OrgID,
		ServerID:                   serverID,
		GraphName:                  rep.GraphName,
		Preset:                     rep.Preset,
		UnitsCount:                 rep.UnitsCount,
		ArcsCount:                  rep.ArcsCount,
		SCCsCount:                  rep.SCCsCount,
		MaxSCCSize:                 rep.MaxSCCSize,
		MaxAllowedSCCSize:          rep.MaxAllowedSCCSize,
		NonTrivialSCCsCount:        rep.NonTrivialSCCsCount,
		CondensationEdgesCount:     rep.CondensationEdgesCount,
		CondensationCriticalDepth:  rep.CondensationCriticalDepth,
		MaxDepthCap:                rep.MaxDepthCap,
		DeadlockWitnessUnits:       rep.DeadlockWitnessUnits,
		DepthUtilizationPct:        rep.DepthUtilizationPct,
		ClampedDepthRingPct:        rep.ClampedDepthRingPct,
		TransposeTopologicalOK:     rep.TransposeTopologicalOK,
		MutualReachabilityVerified: rep.MutualReachabilityVerified,
		DeadlockFreeVerified:       rep.DeadlockFreeVerified,
		AssuranceScorePct:          rep.AssuranceScorePct,
		HostAgentVerified:          hostVerified,
		Diagnostic:                 rep.Diagnostic,
		UnitItems:                  units,
		Verdict:                    rep.Verdict,
		GateKosarajuSafe:           rep.GateKosarajuSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		CertifiedBy:                actor.Email,
		CertifiedAt:                time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.KosarajuSCCProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableKosarajuSCCProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.KosarajuSCCProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateKosarajuSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "kosarajuscc", rec.ProofID, "kosarajuscc.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgKosarajuSCCProofs lists Kosaraju-Sharir two-pass SCC proofs newest-first.
func (s *Service) ListOrgKosarajuSCCProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.KosarajuSCCProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "kosarajuscc.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.KosarajuSCCProofRecord](ctx, s.Core.DB, domain.TableKosarajuSCCProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2: Jarvis March O(nh) Gift-Wrapping Peering Hull (/networking + HostAgent)
// ============================================================================

// RunJarvisMarchInput configures a Jarvis March O(n*h) gift-wrapping certification run.
type RunJarvisMarchInput struct {
	OrgID     string `json:"org_id"`
	ServerID  string `json:"server_id,omitempty"`
	CloudName string `json:"cloud_name"`
	Preset    string `json:"preset"`
}

// RunOrgJarvisMarchCertify executes Jarvis March O(nh) gift-wrapping certification co-verified on HostAgent.
func (s *Service) RunOrgJarvisMarchCertify(ctx context.Context, actor *domain.User, in RunJarvisMarchInput) (domain.JarvisMarchProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "jarvismarch.certify")
	if err != nil {
		return domain.JarvisMarchProofRecord{}, err
	}

	spec := jarvismarch.PresetJarvisMarchSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.CloudName))
	var rep *jarvismarch.JarvisMarchReport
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
			var hResp agent.CertifyHostJarvisMarchHullResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostJarvisMarchHull", agent.CertifyHostJarvisMarchHullReq{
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
		localRep, jErr := jarvismarch.CertifyJarvisMarchHull(spec)
		if jErr != nil {
			return domain.JarvisMarchProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, jErr)
		}
		rep = localRep
	}

	verts := make([]domain.JarvisWrappedVertexRecordItem, len(rep.WrappedVertices))
	for i, v := range rep.WrappedVertices {
		verts[i] = domain.JarvisWrappedVertexRecordItem{
			WrapStepIndex:    v.WrapStepIndex,
			SampleLabel:      v.SampleLabel,
			LatencyMS:        v.LatencyMS,
			JitterMS:         v.JitterMS,
			OutgoingEdgeLen:  v.OutgoingEdgeLen,
			SupportStatus:    v.SupportStatus,
			ClampedExcursPct: v.ClampedExcursPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.JarvisMarchProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("jm")[3:9],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		CloudName:                 rep.CloudName,
		Preset:                    rep.Preset,
		TotalSamplesN:             rep.TotalSamplesN,
		HullVerticesH:             rep.HullVerticesH,
		InteriorSkippedCount:      rep.InteriorSkippedCount,
		OrientationComparisons:    rep.OrientationComparisons,
		OutputSensitivityPct:      rep.OutputSensitivityPct,
		AnchorLeftmostSample:      rep.AnchorLeftmostSample,
		MaxHullLatencyMS:          rep.MaxHullLatencyMS,
		MaxHullJitterMS:           rep.MaxHullJitterMS,
		MaxLatencyCapMS:           rep.MaxLatencyCapMS,
		MaxJitterCapMS:            rep.MaxJitterCapMS,
		ShoelaceWrappedArea:       rep.ShoelaceWrappedArea,
		WrappedPerimeter:          rep.WrappedPerimeter,
		EnvelopeUtilizationPct:    rep.EnvelopeUtilizationPct,
		ClampedEnvelopeRingPct:    rep.ClampedEnvelopeRingPct,
		SupportHyperplaneVerified: rep.SupportHyperplaneVerified,
		StrictCCWWrapVerified:     rep.StrictCCWWrapVerified,
		SLAEnvelopeSafeVerified:   rep.SLAEnvelopeSafeVerified,
		AssuranceScorePct:         rep.AssuranceScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		WrappedVertices:           verts,
		Verdict:                   rep.Verdict,
		GateJarvisSafe:            rep.GateJarvisSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		CertifiedBy:               actor.Email,
		CertifiedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.JarvisMarchProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableJarvisMarchProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.JarvisMarchProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateJarvisSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "jarvismarch", rec.ProofID, "jarvismarch.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgJarvisMarchProofs lists Jarvis March O(nh) gift-wrapping proofs newest-first.
func (s *Service) ListOrgJarvisMarchProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.JarvisMarchProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "jarvismarch.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.JarvisMarchProofRecord](ctx, s.Core.DB, domain.TableJarvisMarchProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3: Freund Transpose-Free Quasi-Minimal Residual TFQMR (/observability)
// ============================================================================

// RunTFQMRInput configures a Freund TFQMR non-symmetric scan.
type RunTFQMRInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgTFQMRScan executes a Freund Transpose-Free Quasi-Minimal Residual scan.
func (s *Service) RunOrgTFQMRScan(ctx context.Context, actor *domain.User, in RunTFQMRInput) (domain.TFQMRScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "tfqmr.scan")
	if err != nil {
		return domain.TFQMRScanRecord{}, err
	}

	spec := tfqmr.PresetTFQMRSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := tfqmr.ScanTFQMR(spec)
	if err != nil {
		return domain.TFQMRScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	vars := make([]domain.TFQMRVariableRecordItem, len(rep.Variables))
	for i, vr := range rep.Variables {
		vars[i] = domain.TFQMRVariableRecordItem{
			VarIndex:        vr.VarIndex,
			VarLabel:        vr.VarLabel,
			SolvedState:     vr.SolvedState,
			ComponentResAbs: vr.ComponentResAbs,
			RowSkewNorm2:    vr.RowSkewNorm2,
			TransportRegime: vr.TransportRegime,
			ClampedStatePct: vr.ClampedStatePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.TFQMRScanRecord{
		ScanID:                    rep.ScanID + "_" + genID("tq")[3:9],
		OrgID:                     org.OrgID,
		ScannerName:               rep.ScannerName,
		Preset:                    rep.Preset,
		DimensionN:                rep.DimensionN,
		OuterBiLanczosSteps:       rep.OuterBiLanczosSteps,
		QuasiMinimalSubstepsM:     rep.QuasiMinimalSubstepsM,
		MatVecProductsCount:       rep.MatVecProductsCount,
		TransposeCallsCount:       rep.TransposeCallsCount,
		InitialTau0:               rep.InitialTau0,
		FinalTauM:                 rep.FinalTauM,
		FreundUpperBoundNorm2:     rep.FreundUpperBoundNorm2,
		TrueFinalResidualNorm2:    rep.TrueFinalResidualNorm2,
		RelativeResidualNorm2:     rep.RelativeResidualNorm2,
		ResidualTolerance:         rep.ResidualTolerance,
		SkewAsymmetryRatioPct:     rep.SkewAsymmetryRatioPct,
		MaxSkewRatioPct:           rep.MaxSkewRatioPct,
		ClampedSkewRingPct:        rep.ClampedSkewRingPct,
		NonSymmetricConfirmed:     rep.NonSymmetricConfirmed,
		MonotoneTauVerified:       rep.MonotoneTauVerified,
		FreundBoundHoldsVerified:  rep.FreundBoundHoldsVerified,
		ResidualConvergedVerified: rep.ResidualConvergedVerified,
		HealthScorePct:            rep.HealthScorePct,
		Diagnostic:                rep.Diagnostic,
		Variables:                 vars,
		Verdict:                   rep.Verdict,
		GateTFQMRSafe:             rep.GateTFQMRSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		ScannedBy:                 actor.Email,
		ScannedAt:                 time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.TFQMRScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableTFQMRScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.TFQMRScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateTFQMRSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "tfqmr", rec.ScanID, "tfqmr.scan", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgTFQMRScans lists Freund TFQMR scans newest-first.
func (s *Service) ListOrgTFQMRScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.TFQMRScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "tfqmr.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.TFQMRScanRecord](ctx, s.Core.DB, domain.TableTFQMRScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4: Shubert-Piyavskii Global Lipschitz Sawtooth Optimizer (/billing)
// ============================================================================

// RunShubertPiyavskiiInput configures a Shubert-Piyavskii global Lipschitz tariff optimization run.
type RunShubertPiyavskiiInput struct {
	OrgID      string `json:"org_id"`
	SolverName string `json:"solver_name"`
	Preset     string `json:"preset"`
}

// RunOrgShubertPiyavskiiSolve executes Shubert-Piyavskii sawtooth minorant global optimization.
func (s *Service) RunOrgShubertPiyavskiiSolve(ctx context.Context, actor *domain.User, in RunShubertPiyavskiiInput) (domain.ShubertPiyavskiiPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "shubertpiyavskii.solve")
	if err != nil {
		return domain.ShubertPiyavskiiPlanRecord{}, err
	}

	spec := shubertpiyavskii.PresetShubertPiyavskiiSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.SolverName))
	rep, err := shubertpiyavskii.SolveShubertPiyavskii(spec)
	if err != nil {
		return domain.ShubertPiyavskiiPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	chs := make([]domain.ShubertChannelRecordItem, len(rep.ChannelResults))
	for i, ch := range rep.ChannelResults {
		chs[i] = domain.ShubertChannelRecordItem{
			ChannelName:          ch.ChannelName,
			GlobalOptimalUnits:   ch.GlobalOptimalUnits,
			BestUpperSpendUSD:    ch.BestUpperSpendUSD,
			SawtoothLowerUSD:     ch.SawtoothLowerUSD,
			CertifiedGapUSD:      ch.CertifiedGapUSD,
			LocalTrapSavingsUSD:  ch.LocalTrapSavingsUSD,
			EvaluationsRun:       ch.EvaluationsRun,
			ClampedSpendSharePct: ch.ClampedSpendSharePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.ShubertPiyavskiiPlanRecord{
		PlanID:                     rep.PlanID + "_" + genID("sp")[3:9],
		OrgID:                      org.OrgID,
		SolverName:                 rep.SolverName,
		Preset:                     rep.Preset,
		ChannelsCount:              rep.ChannelsCount,
		TotalEvaluationsRun:        rep.TotalEvaluationsRun,
		TotalSawtoothTeeth:         rep.TotalSawtoothTeeth,
		NonConvexChannelsConfirmed: rep.NonConvexChannelsConfirmed,
		TotalBestUpperSpendUSD:     rep.TotalBestUpperSpendUSD,
		TotalSawtoothLowerBoundUSD: rep.TotalSawtoothLowerBoundUSD,
		TotalGlobalOptimalityGap:   rep.TotalGlobalOptimalityGap,
		TotalLocalTrapSavingsUSD:   rep.TotalLocalTrapSavingsUSD,
		HourlyBudgetCapUSD:         rep.HourlyBudgetCapUSD,
		SpendUtilizationPct:        rep.SpendUtilizationPct,
		ClampedSpendRingPct:        rep.ClampedSpendRingPct,
		LipschitzBoundValidOK:      rep.LipschitzBoundValidOK,
		GlobalGapConvergedOK:       rep.GlobalGapConvergedOK,
		NonConvexTrapEscapedOK:     rep.NonConvexTrapEscapedOK,
		AssuranceScorePct:          rep.AssuranceScorePct,
		Diagnostic:                 rep.Diagnostic,
		ChannelResults:             chs,
		Verdict:                    rep.Verdict,
		GateShubertSafe:            rep.GateShubertSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		SolvedBy:                   actor.Email,
		SolvedAt:                   time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.ShubertPiyavskiiPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableShubertPiyavskiiPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.ShubertPiyavskiiPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateShubertSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "shubertpiyavskii", rec.PlanID, "shubertpiyavskii.solve", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgShubertPiyavskiiPlans lists Shubert-Piyavskii global Lipschitz plans newest-first.
func (s *Service) ListOrgShubertPiyavskiiPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.ShubertPiyavskiiPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "shubertpiyavskii.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ShubertPiyavskiiPlanRecord](ctx, s.Core.DB, domain.TableShubertPiyavskiiPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
