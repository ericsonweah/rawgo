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
	"github.com/ericsonweah/rawgo/primitives/idrs"
	"github.com/ericsonweah/rawgo/primitives/kirkpatrickseidel"
	"github.com/ericsonweah/rawgo/primitives/ridderroot"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/tarjanlca"
)

// ============================================================================
// Pillar 1: Tarjan's Offline Union-Find O((V + Q) alpha(V)) LCA (/servers + HostAgent)
// ============================================================================

// RunTarjanLCAInput configures a Tarjan offline Union-Find LCA certification run.
type RunTarjanLCAInput struct {
	OrgID    string `json:"org_id"`
	ServerID string `json:"server_id,omitempty"`
	TreeName string `json:"tree_name"`
	Preset   string `json:"preset"`
}

// RunOrgTarjanLCACertify executes Tarjan offline Union-Find LCA certification co-verified on HostAgent.
func (s *Service) RunOrgTarjanLCACertify(ctx context.Context, actor *domain.User, in RunTarjanLCAInput) (domain.TarjanLCAProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "tarjanlca.certify")
	if err != nil {
		return domain.TarjanLCAProofRecord{}, err
	}

	spec := tarjanlca.PresetTarjanLCASpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TreeName))
	var rep *tarjanlca.TarjanLCAReport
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
			var hResp agent.CertifyHostTarjanLCAResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostTarjanLCA", agent.CertifyHostTarjanLCAReq{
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
		localRep, lErr := tarjanlca.CertifyTarjanLCA(spec)
		if lErr != nil {
			return domain.TarjanLCAProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, lErr)
		}
		rep = localRep
	}

	queries := make([]domain.TarjanLCAResolvedRecordItem, len(rep.ResolvedQueries))
	for i, q := range rep.ResolvedQueries {
		queries[i] = domain.TarjanLCAResolvedRecordItem{
			QueryIndex:        q.QueryIndex,
			QueryLabel:        q.QueryLabel,
			UnitUName:         q.UnitUName,
			UnitVName:         q.UnitVName,
			LCAIndex:          q.LCAIndex,
			LCAUnitName:       q.LCAUnitName,
			LCADepth:          q.LCADepth,
			TreeDistanceHops:  q.TreeDistanceHops,
			BlastSubtreeNodes: q.BlastSubtreeNodes,
			PostOrderRank:     q.PostOrderRank,
			ContainmentRole:   q.ContainmentRole,
			ClampedBlastPct:   q.ClampedBlastPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.TarjanLCAProofRecord{
		ProofID:                rep.ProofID + "_" + genID("tl")[3:9],
		OrgID:                  org.OrgID,
		ServerID:               serverID,
		TreeName:               rep.TreeName,
		Preset:                 rep.Preset,
		UnitsCount:             rep.UnitsCount,
		QueriesCount:           rep.QueriesCount,
		TreeHeight:             rep.TreeHeight,
		PostOrderVisits:        rep.PostOrderVisits,
		UnionByRankMerges:      rep.UnionByRankMerges,
		PathCompressionHops:    rep.PathCompressionHops,
		MaxQueriedBlastNodes:   rep.MaxQueriedBlastNodes,
		MaxBlastCapNodes:       rep.MaxBlastCapNodes,
		MinQueriedLCADepth:     rep.MinQueriedLCADepth,
		RootEscalationQueries:  rep.RootEscalationQueries,
		BlastUtilizationPct:    rep.BlastUtilizationPct,
		ClampedBlastRingPct:    rep.ClampedBlastRingPct,
		AllQueriesAnsweredOK:   rep.AllQueriesAnsweredOK,
		ParentClimbAgreementOK: rep.ParentClimbAgreementOK,
		TreeMetricIdentityOK:   rep.TreeMetricIdentityOK,
		AssuranceScorePct:      rep.AssuranceScorePct,
		HostAgentVerified:      hostVerified,
		Diagnostic:             rep.Diagnostic,
		ResolvedQueries:        queries,
		Verdict:                rep.Verdict,
		GateTarjanLCASafe:      rep.GateTarjanLCASafe,
		ProofDigestSHA256:      rep.ProofDigestSHA256,
		ProofHeadHex:           headHex,
		ProofTailHex:           tailHex,
		CertifiedBy:            actor.Email,
		CertifiedAt:            time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.TarjanLCAProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableTarjanLCAProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.TarjanLCAProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateTarjanLCASafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "tarjanlca", rec.ProofID, "tarjanlca.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgTarjanLCAProofs lists Tarjan offline Union-Find LCA proofs newest-first.
func (s *Service) ListOrgTarjanLCAProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.TarjanLCAProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "tarjanlca.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.TarjanLCAProofRecord](ctx, s.Core.DB, domain.TableTarjanLCAProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2: Kirkpatrick-Seidel O(n log h) Marriage-Before-Conquest (/networking + HostAgent)
// ============================================================================

// RunKirkpatrickSeidelInput configures a Kirkpatrick-Seidel O(n log h) bridge hull certification run.
type RunKirkpatrickSeidelInput struct {
	OrgID     string `json:"org_id"`
	ServerID  string `json:"server_id,omitempty"`
	CloudName string `json:"cloud_name"`
	Preset    string `json:"preset"`
}

// RunOrgKirkpatrickSeidelCertify executes Kirkpatrick-Seidel O(n log h) bridge hull certification co-verified on HostAgent.
func (s *Service) RunOrgKirkpatrickSeidelCertify(ctx context.Context, actor *domain.User, in RunKirkpatrickSeidelInput) (domain.KirkpatrickSeidelProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "kirkpatrickseidel.certify")
	if err != nil {
		return domain.KirkpatrickSeidelProofRecord{}, err
	}

	spec := kirkpatrickseidel.PresetKirkpatrickSeidelSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.CloudName))
	var rep *kirkpatrickseidel.KirkpatrickSeidelReport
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
			var hResp agent.CertifyHostKirkpatrickSeidelResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostKirkpatrickSeidel", agent.CertifyHostKirkpatrickSeidelReq{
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
		localRep, kErr := kirkpatrickseidel.CertifyKirkpatrickSeidel(spec)
		if kErr != nil {
			return domain.KirkpatrickSeidelProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, kErr)
		}
		rep = localRep
	}

	verts := make([]domain.KSExtremeVertexRecordItem, len(rep.ExtremeVertices))
	for i, v := range rep.ExtremeVertices {
		verts[i] = domain.KSExtremeVertexRecordItem{
			HullOrderIndex:   v.HullOrderIndex,
			SampleLabel:      v.SampleLabel,
			ChainOrigin:      v.ChainOrigin,
			LatencyMS:        v.LatencyMS,
			JitterMS:         v.JitterMS,
			OutgoingEdgeLen:  v.OutgoingEdgeLen,
			ClampedExcursPct: v.ClampedExcursPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.KirkpatrickSeidelProofRecord{
		ProofID:                  rep.ProofID + "_" + genID("ks")[3:9],
		OrgID:                    org.OrgID,
		ServerID:                 serverID,
		CloudName:                rep.CloudName,
		Preset:                   rep.Preset,
		TotalSamplesN:            rep.TotalSamplesN,
		HullVerticesH:            rep.HullVerticesH,
		UpperBridgesCount:        rep.UpperBridgesCount,
		LowerBridgesCount:        rep.LowerBridgesCount,
		MedianSlopeStepsCount:    rep.MedianSlopeStepsCount,
		PrunedBridgePointsCount:  rep.PrunedBridgePointsCount,
		InteriorDiscardedCount:   rep.InteriorDiscardedCount,
		MaxHullLatencyMS:         rep.MaxHullLatencyMS,
		MaxHullJitterMS:          rep.MaxHullJitterMS,
		MaxLatencyCapMS:          rep.MaxLatencyCapMS,
		MaxJitterCapMS:           rep.MaxJitterCapMS,
		ShoelaceHullArea:         rep.ShoelaceHullArea,
		HullPerimeter:            rep.HullPerimeter,
		EnvelopeUtilizationPct:   rep.EnvelopeUtilizationPct,
		ClampedEnvelopeRingPct:   rep.ClampedEnvelopeRingPct,
		AllPointsEnclosedOK:      rep.AllPointsEnclosedOK,
		StrictCCWHullOK:          rep.StrictCCWHullOK,
		BridgeHalfspaceOptimalOK: rep.BridgeHalfspaceOptimalOK,
		AssuranceScorePct:        rep.AssuranceScorePct,
		HostAgentVerified:        hostVerified,
		Diagnostic:               rep.Diagnostic,
		ExtremeVertices:          verts,
		Verdict:                  rep.Verdict,
		GateKSBridgeSafe:         rep.GateKSBridgeSafe,
		ProofDigestSHA256:        rep.ProofDigestSHA256,
		ProofHeadHex:             headHex,
		ProofTailHex:             tailHex,
		CertifiedBy:              actor.Email,
		CertifiedAt:              time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.KirkpatrickSeidelProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableKirkpatrickSeidelProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.KirkpatrickSeidelProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateKSBridgeSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "kirkpatrickseidel", rec.ProofID, "kirkpatrickseidel.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgKirkpatrickSeidelProofs lists Kirkpatrick-Seidel O(n log h) bridge hull proofs newest-first.
func (s *Service) ListOrgKirkpatrickSeidelProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.KirkpatrickSeidelProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "kirkpatrickseidel.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.KirkpatrickSeidelProofRecord](ctx, s.Core.DB, domain.TableKirkpatrickSeidelProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3: Sonneveld-van Gijzen Induced Dimension Reduction IDR(s) (/observability)
// ============================================================================

// RunIDRSInput configures a Sonneveld-van Gijzen IDR(s) scan.
type RunIDRSInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgIDRSScan executes a Sonneveld-van Gijzen IDR(s) scan.
func (s *Service) RunOrgIDRSScan(ctx context.Context, actor *domain.User, in RunIDRSInput) (domain.IDRSScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "idrs.scan")
	if err != nil {
		return domain.IDRSScanRecord{}, err
	}

	spec := idrs.PresetIDRSSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := idrs.ScanIDRS(spec)
	if err != nil {
		return domain.IDRSScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	vars := make([]domain.IDRSVariableRecordItem, len(rep.Variables))
	for i, vr := range rep.Variables {
		vars[i] = domain.IDRSVariableRecordItem{
			VarIndex:        vr.VarIndex,
			VarLabel:        vr.VarLabel,
			SolvedState:     vr.SolvedState,
			ComponentResAbs: vr.ComponentResAbs,
			RowSkewNorm2:    vr.RowSkewNorm2,
			SonneveldRegime: vr.SonneveldRegime,
			ClampedStatePct: vr.ClampedStatePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.IDRSScanRecord{
		ScanID:                    rep.ScanID + "_" + genID("id")[3:9],
		OrgID:                     org.OrgID,
		ScannerName:               rep.ScannerName,
		Preset:                    rep.Preset,
		DimensionN:                rep.DimensionN,
		ShadowDimensionS:          rep.ShadowDimensionS,
		SonneveldSubspacesEntered: rep.SonneveldSubspacesEntered,
		ForwardMatVecsA:           rep.ForwardMatVecsA,
		AdjointMatVecsAT:          rep.AdjointMatVecsAT,
		MinShadowPivotAbs:         rep.MinShadowPivotAbs,
		MinSmoothingOmegaAbs:      rep.MinSmoothingOmegaAbs,
		InitialResidualNorm2:      rep.InitialResidualNorm2,
		TrueFinalResidualNorm2:    rep.TrueFinalResidualNorm2,
		RelativeResidualNorm2:     rep.RelativeResidualNorm2,
		ResidualTolerance:         rep.ResidualTolerance,
		SkewAsymmetryRatioPct:     rep.SkewAsymmetryRatioPct,
		MaxSkewCapPct:             rep.MaxSkewCapPct,
		ClampedSkewRingPct:        rep.ClampedSkewRingPct,
		ZeroTransposeVerified:     rep.ZeroTransposeVerified,
		ShadowOrthonormalVerified: rep.ShadowOrthonormalVerified,
		ResidualConvergedVerified: rep.ResidualConvergedVerified,
		HealthScorePct:            rep.HealthScorePct,
		Diagnostic:                rep.Diagnostic,
		Variables:                 vars,
		Verdict:                   rep.Verdict,
		GateIDRSSafe:              rep.GateIDRSSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		ScannedBy:                 actor.Email,
		ScannedAt:                 time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.IDRSScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableIDRSScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.IDRSScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateIDRSSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "idrs", rec.ScanID, "idrs.scan", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgIDRSScans lists Sonneveld-van Gijzen IDR(s) scans newest-first.
func (s *Service) ListOrgIDRSScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.IDRSScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "idrs.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.IDRSScanRecord](ctx, s.Core.DB, domain.TableIDRSScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4: Ridders' Exponential-Factor False-Position Tariff Optimizer (/billing)
// ============================================================================

// RunRidderRootInput configures a Ridders exponential-factor tariff optimization run.
type RunRidderRootInput struct {
	OrgID      string `json:"org_id"`
	SolverName string `json:"solver_name"`
	Preset     string `json:"preset"`
}

// RunOrgRidderRootSolve executes Ridders' exponential-factor bracketed tariff clearing.
func (s *Service) RunOrgRidderRootSolve(ctx context.Context, actor *domain.User, in RunRidderRootInput) (domain.RidderRootPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "ridderroot.solve")
	if err != nil {
		return domain.RidderRootPlanRecord{}, err
	}

	spec := ridderroot.PresetRidderRootSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.SolverName))
	rep, err := ridderroot.SolveRidderRootTariff(spec)
	if err != nil {
		return domain.RidderRootPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	chs := make([]domain.RidderChannelRecordItem, len(rep.ChannelResults))
	for i, ch := range rep.ChannelResults {
		chs[i] = domain.RidderChannelRecordItem{
			ChannelName:          ch.ChannelName,
			EquilibriumUnits:     ch.EquilibriumUnits,
			OptimalSpendUSD:      ch.OptimalSpendUSD,
			MarginalResidualAbs:  ch.MarginalResidualAbs,
			FinalBracketWidth:    ch.FinalBracketWidth,
			RidderEvalsRun:       ch.RidderEvalsRun,
			RegulaFalsiRefEvals:  ch.RegulaFalsiRefEvals,
			ClampedSpendSharePct: ch.ClampedSpendSharePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.RidderRootPlanRecord{
		PlanID:                   rep.PlanID + "_" + genID("rd")[3:9],
		OrgID:                    org.OrgID,
		SolverName:               rep.SolverName,
		Preset:                   rep.Preset,
		ChannelsCount:            rep.ChannelsCount,
		TotalRidderEvaluations:   rep.TotalRidderEvaluations,
		TotalRegulaFalsiEvals:    rep.TotalRegulaFalsiEvals,
		SavedEvalsVsRegulaFalsi:  rep.SavedEvalsVsRegulaFalsi,
		PerEvalConvergenceOrderP: rep.PerEvalConvergenceOrderP,
		TotalEquilibriumSpendUSD: rep.TotalEquilibriumSpendUSD,
		HourlyBudgetCapUSD:       rep.HourlyBudgetCapUSD,
		MaxMarginalResidualAbs:   rep.MaxMarginalResidualAbs,
		SpendUtilizationPct:      rep.SpendUtilizationPct,
		ClampedSpendRingPct:      rep.ClampedSpendRingPct,
		HardSignBracketVerified:  rep.HardSignBracketVerified,
		ExponentialGainVerified:  rep.ExponentialGainVerified,
		ResidualConvergedOK:      rep.ResidualConvergedOK,
		AssuranceScorePct:        rep.AssuranceScorePct,
		Diagnostic:               rep.Diagnostic,
		ChannelResults:           chs,
		Verdict:                  rep.Verdict,
		GateRiddersSafe:          rep.GateRiddersSafe,
		ProofDigestSHA256:        rep.ProofDigestSHA256,
		ProofHeadHex:             headHex,
		ProofTailHex:             tailHex,
		SolvedBy:                 actor.Email,
		SolvedAt:                 time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.RidderRootPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableRidderRootPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.RidderRootPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateRiddersSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "ridderroot", rec.PlanID, "ridderroot.solve", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgRidderRootPlans lists Ridders exponential-factor tariff plans newest-first.
func (s *Service) ListOrgRidderRootPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.RidderRootPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "ridderroot.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.RidderRootPlanRecord](ctx, s.Core.DB, domain.TableRidderRootPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
