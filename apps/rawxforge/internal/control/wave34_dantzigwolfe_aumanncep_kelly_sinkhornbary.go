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
	"github.com/ericsonweah/rawgo/primitives/aumanncep"
	"github.com/ericsonweah/rawgo/primitives/dantzigwolfe"
	"github.com/ericsonweah/rawgo/primitives/kellycriterion"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/sinkhornbary"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: Dantzig-Wolfe Delayed Column-Generation Packing (/servers + HostAgent)
// ============================================================================

// RunDantzigWolfeInput configures a 2D multi-resource column-generation packing run.
type RunDantzigWolfeInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ClusterName string `json:"cluster_name"`
	Preset      string `json:"preset"`
}

// RunOrgDantzigWolfeOptimize executes Dantzig-Wolfe column generation co-verified on HostAgent.
func (s *Service) RunOrgDantzigWolfeOptimize(ctx context.Context, actor *domain.User, in RunDantzigWolfeInput) (domain.DantzigWolfePlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "dantzigwolfe.optimize")
	if err != nil {
		return domain.DantzigWolfePlanRecord{}, err
	}

	spec := dantzigwolfe.PresetDantzigWolfeSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ClusterName))
	var rep *dantzigwolfe.DantzigWolfeReport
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
			var hResp agent.OptimizeHostDantzigWolfeResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "OptimizeHostDantzigWolfe", agent.OptimizeHostDantzigWolfeReq{
				Spec: spec,
			}, &hResp, rpc.CallOptions{Version: agent.AgentContractV2})
			_ = cli.Close()
			if rErr == nil && hResp.Report.PlanID != "" {
				rep = &hResp.Report
				hostVerified = true
			}
		}
	}
	if rep == nil {
		localRep, dErr := dantzigwolfe.OptimizeDantzigWolfePacking(spec)
		if dErr != nil {
			return domain.DantzigWolfePlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, dErr)
		}
		rep = localRep
	}

	pats := make([]domain.DantzigWolfePatternItem, len(rep.ActivePatterns))
	for i, ap := range rep.ActivePatterns {
		pats[i] = domain.DantzigWolfePatternItem{
			PatternIndex: ap.PatternIndex,
			Composition:  ap.Composition,
			ItemsVector:  ap.ItemsVector,
			LPWeight:     ap.LPWeight,
			IntegerHosts: ap.IntegerHosts,
			CPUUtilPct:   ap.CPUUtilPct,
			RAMUtilPct:   ap.RAMUtilPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.DantzigWolfePlanRecord{
		PlanID:                  rep.PlanID + "_" + genID("dw")[3:9],
		OrgID:                   org.OrgID,
		ServerID:                serverID,
		ClusterName:             rep.ClusterName,
		Preset:                  rep.Preset,
		WorkloadClassesCount:    rep.WorkloadClassesCount,
		TotalItemsDemand:        rep.TotalItemsDemand,
		PricingRounds:           rep.PricingRounds,
		ColumnsGenerated:        rep.ColumnsGenerated,
		LPMasterObjective:       rep.LPMasterObjective,
		FarleyDualLowerBound:    rep.FarleyDualLowerBound,
		MinReducedCostFinal:     rep.MinReducedCostFinal,
		OptimalIntegerHosts:     rep.OptimalIntegerHosts,
		FirstFitDecreasingHosts: rep.FirstFitDecreasingHosts,
		HostsSavedVsFFD:         rep.HostsSavedVsFFD,
		IntegralityGap:          rep.IntegralityGap,
		MaxFleetHosts:           rep.MaxFleetHosts,
		FleetUtilizationPct:     rep.FleetUtilizationPct,
		ClampedFleetPct:         rep.ClampedFleetPct,
		PricingOptimalityProved: rep.PricingOptimalityProved,
		DemandCoverageVerified:  rep.DemandCoverageVerified,
		IRUPPropertyHolds:       rep.IRUPPropertyHolds,
		EfficiencyScorePct:      rep.EfficiencyScorePct,
		HostAgentVerified:       hostVerified,
		Diagnostic:              rep.Diagnostic,
		ActivePatterns:          pats,
		ShadowPrices:            rep.ShadowPrices,
		Verdict:                 rep.Verdict,
		GateSafe:                rep.GateSafe,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		OptimizedBy:             actor.Email,
		OptimizedAt:             time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.DantzigWolfePlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableDantzigWolfePlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.DantzigWolfePlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "dantzigwolfe_plan", rec.PlanID, "dantzigwolfe.optimize", outcome,
		fmt.Sprintf("Dantzig-Wolfe Column Gen %s on %s: z_IP=%d/%d (z_LP=%.2f, saved=%d vs FFD) host_agent=%v",
			rec.Verdict, rec.ClusterName, rec.OptimalIntegerHosts, rec.MaxFleetHosts, rec.LPMasterObjective, rec.HostsSavedVsFFD, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgDantzigWolfePlans returns Dantzig-Wolfe column-generation packing plans newest-first.
func (s *Service) ListOrgDantzigWolfePlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.DantzigWolfePlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "dantzigwolfe.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.DantzigWolfePlanRecord](ctx, s.Core.DB, domain.TableDantzigWolfePlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].OptimizedAt.After(items[j].OptimizedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 2: Aumann Correlated Equilibrium & Swap-Regret Coordinator (/networking + HostAgent)
// ============================================================================

// RunAumannCEPInput configures a multi-tenant correlated equilibrium routing run.
type RunAumannCEPInput struct {
	OrgID      string `json:"org_id"`
	ServerID   string `json:"server_id,omitempty"`
	FabricName string `json:"fabric_name"`
	Preset     string `json:"preset"`
}

// RunOrgAumannCEPCoordinate synthesizes an Aumann correlated equilibrium co-verified on HostAgent.
func (s *Service) RunOrgAumannCEPCoordinate(ctx context.Context, actor *domain.User, in RunAumannCEPInput) (domain.AumannCEPProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "aumanncep.coordinate")
	if err != nil {
		return domain.AumannCEPProofRecord{}, err
	}

	spec := aumanncep.PresetAumannCEPSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.FabricName))
	var rep *aumanncep.AumannCEPReport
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
			var hResp agent.CoordinateHostAumannCEPResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CoordinateHostAumannCEP", agent.CoordinateHostAumannCEPReq{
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
		localRep, aErr := aumanncep.CoordinateAumannEquilibrium(spec)
		if aErr != nil {
			return domain.AumannCEPProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, aErr)
		}
		rep = localRep
	}

	profs := make([]domain.AumannCEPProfileItem, len(rep.TopJointProfiles))
	for i, jp := range rep.TopJointProfiles {
		profs[i] = domain.AumannCEPProfileItem{
			ProfileLabel:   jp.ProfileLabel,
			ProbabilityPct: jp.ProbabilityPct,
			MeanLatencyMS:  jp.MeanLatencyMS,
		}
	}
	tenants := make([]domain.AumannCEPTenantItem, len(rep.TenantAudits))
	for i, ta := range rep.TenantAudits {
		tenants[i] = domain.AumannCEPTenantItem{
			TenantName:         ta.TenantName,
			CorrelatedLatency:  ta.CorrelatedLatency,
			SelfishNashLatency: ta.SelfishNashLatency,
			MaxSwapIncentiveMS: ta.MaxSwapIncentiveMS,
			ObedientVerified:   ta.ObedientVerified,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.AumannCEPProofRecord{
		ProofID:                     rep.ProofID + "_" + genID("ce")[3:9],
		OrgID:                       org.OrgID,
		ServerID:                    serverID,
		FabricName:                  rep.FabricName,
		Preset:                      rep.Preset,
		TenantsCount:                rep.TenantsCount,
		ModesCount:                  rep.ModesCount,
		JointProfilesTotal:          rep.JointProfilesTotal,
		CorrelatedAvgLatencyMS:      rep.CorrelatedAvgLatencyMS,
		SwapRegretAvgLatencyMS:      rep.SwapRegretAvgLatencyMS,
		UncoordinatedSelfishNashMS:  rep.UncoordinatedSelfishNashMS,
		MediationGainMS:             rep.MediationGainMS,
		MaxObedienceIncentiveMS:     rep.MaxObedienceIncentiveMS,
		HartMasColellSwapRegretMS:   rep.HartMasColellSwapRegretMS,
		SLAAvgLatencyCapMS:          rep.SLAAvgLatencyCapMS,
		SLAUtilizationPct:           rep.SLAUtilizationPct,
		ClampedSLAPct:               rep.ClampedSLAPct,
		AllObedienceConstraintsHeld: rep.AllObedienceConstraintsHeld,
		SwapRegretConverged:         rep.SwapRegretConverged,
		HarmonyScorePct:             rep.HarmonyScorePct,
		HostAgentVerified:           hostVerified,
		Diagnostic:                  rep.Diagnostic,
		TopJointProfiles:            profs,
		TenantAudits:                tenants,
		Verdict:                     rep.Verdict,
		GateHealthy:                 rep.GateHealthy,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		ProofHeadHex:                headHex,
		ProofTailHex:                tailHex,
		CoordinatedBy:               actor.Email,
		CoordinatedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.AumannCEPProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableAumannCEPProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.AumannCEPProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateHealthy {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "aumanncep_proof", rec.ProofID, "aumanncep.coordinate", outcome,
		fmt.Sprintf("Aumann Correlated Eq %s on %s: corr=%.2fms vs selfish=%.2fms (gain=%.2fms) host_agent=%v",
			rec.Verdict, rec.FabricName, rec.CorrelatedAvgLatencyMS, rec.UncoordinatedSelfishNashMS, rec.MediationGainMS, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgAumannCEPProofs returns Aumann Correlated Equilibrium proofs newest-first.
func (s *Service) ListOrgAumannCEPProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.AumannCEPProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "aumanncep.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.AumannCEPProofRecord](ctx, s.Core.DB, domain.TableAumannCEPProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].CoordinatedAt.After(items[j].CoordinatedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 3: Fractional Kelly + Doob Supermartingale Spot Allocator (/billing)
// ============================================================================

// RunKellyCriterionInput configures a drawdown-constrained Fractional Kelly spot allocation solve.
type RunKellyCriterionInput struct {
	OrgID         string `json:"org_id"`
	PortfolioName string `json:"portfolio_name"`
	Preset        string `json:"preset"`
}

// RunOrgKellyCriterionAllocate solves the Busseti-Ryu-Boyd risk-constrained Kelly portfolio.
func (s *Service) RunOrgKellyCriterionAllocate(ctx context.Context, actor *domain.User, in RunKellyCriterionInput) (domain.KellyCriterionPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "kellycriterion.allocate")
	if err != nil {
		return domain.KellyCriterionPlanRecord{}, err
	}

	spec := kellycriterion.PresetKellyCriterionSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.PortfolioName))
	rep, err := kellycriterion.OptimizeKellyPortfolio(spec)
	if err != nil {
		return domain.KellyCriterionPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	allocs := make([]domain.KellyAssetItem, len(rep.Allocations))
	for i, al := range rep.Allocations {
		allocs[i] = domain.KellyAssetItem{
			AssetName:         al.AssetName,
			ConstrainedPct:    al.ConstrainedPct,
			FullKellyPct:      al.FullKellyPct,
			ClampedBarPct:     al.ClampedBarPct,
			ExpectedReturnPct: al.ExpectedReturnPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.KellyCriterionPlanRecord{
		PlanID:                        rep.PlanID + "_" + genID("kl")[3:9],
		OrgID:                         org.OrgID,
		PortfolioName:                 rep.PortfolioName,
		Preset:                        rep.Preset,
		AssetsCount:                   rep.AssetsCount,
		ScenariosCount:                rep.ScenariosCount,
		OptimalLogGrowthPct:           rep.OptimalLogGrowthPct,
		FullUnconstrainedGrowthPct:    rep.FullUnconstrainedGrowthPct,
		OverbetDoubleKellyGrowthPct:   rep.OverbetDoubleKellyGrowthPct,
		CashReserveBufferPct:          rep.CashReserveBufferPct,
		SupermartingaleLambda:         rep.SupermartingaleLambda,
		CertifiedDrawdownProbBoundPct: rep.CertifiedDrawdownProbBoundPct,
		MaxDrawdownProbCapPct:         rep.MaxDrawdownProbCapPct,
		TargetGrowthPctMin:            rep.TargetGrowthPctMin,
		ClampedSafetyRingPct:          rep.ClampedSafetyRingPct,
		DoobSupermartingaleVerified:   rep.DoobSupermartingaleVerified,
		KKTOptimalityVerified:         rep.KKTOptimalityVerified,
		StabilityScorePct:             rep.StabilityScorePct,
		Diagnostic:                    rep.Diagnostic,
		Allocations:                   allocs,
		Verdict:                       rep.Verdict,
		GateStable:                    rep.GateStable,
		ProofDigestSHA256:             rep.ProofDigestSHA256,
		ProofHeadHex:                  headHex,
		ProofTailHex:                  tailHex,
		AllocatedBy:                   actor.Email,
		AllocatedAt:                   time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.KellyCriterionPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableKellyCriterionPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.KellyCriterionPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateStable {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "kellycriterion_plan", rec.PlanID, "kellycriterion.allocate", outcome,
		fmt.Sprintf("Fractional Kelly %s on %s: g*=+%.2f%%, Doob P(W<=80%%)<=%.2f%%",
			rec.Verdict, rec.PortfolioName, rec.OptimalLogGrowthPct, rec.CertifiedDrawdownProbBoundPct))
	return rec, nil
}

// ListOrgKellyCriterionPlans returns Fractional Kelly spot commitment plans newest-first.
func (s *Service) ListOrgKellyCriterionPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.KellyCriterionPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "kellycriterion.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.KellyCriterionPlanRecord](ctx, s.Core.DB, domain.TableKellyCriterionPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].AllocatedAt.After(items[j].AllocatedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 4: Cuturi Entropic Sinkhorn Wasserstein Barycenter (/observability)
// ============================================================================

// RunSinkhornBaryInput configures a multi-region Wasserstein barycenter latency aggregation.
type RunSinkhornBaryInput struct {
	OrgID      string `json:"org_id"`
	MetricName string `json:"metric_name"`
	Preset     string `json:"preset"`
}

// RunOrgSinkhornBaryAggregate executes Benamou-Cuturi Iterative Bregman Projections.
func (s *Service) RunOrgSinkhornBaryAggregate(ctx context.Context, actor *domain.User, in RunSinkhornBaryInput) (domain.SinkhornBaryScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "sinkhornbary.aggregate")
	if err != nil {
		return domain.SinkhornBaryScanRecord{}, err
	}

	spec := sinkhornbary.PresetSinkhornBarySpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.MetricName))
	rep, err := sinkhornbary.ComputeWassersteinBarycenter(spec)
	if err != nil {
		return domain.SinkhornBaryScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	bins := make([]domain.SinkhornBaryBinItem, len(rep.BarycenterBins))
	for i, bb := range rep.BarycenterBins {
		bins[i] = domain.SinkhornBaryBinItem{
			BinLatencyMS:       bb.BinLatencyMS,
			WassersteinMassPct: bb.WassersteinMassPct,
			EuclideanMassPct:   bb.EuclideanMassPct,
		}
	}
	regs := make([]domain.SinkhornBaryRegionItem, len(rep.RegionalAudits))
	for i, ra := range rep.RegionalAudits {
		regs[i] = domain.SinkhornBaryRegionItem{
			RegionName:      ra.RegionName,
			Weight:          ra.Weight,
			RegionMeanMS:    ra.RegionMeanMS,
			Wasserstein2MS:  ra.Wasserstein2MS,
			MarginalErrorL1: ra.MarginalErrorL1,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.SinkhornBaryScanRecord{
		ScanID:                    rep.ScanID + "_" + genID("sb")[3:9],
		OrgID:                     org.OrgID,
		MetricName:                rep.MetricName,
		Preset:                    rep.Preset,
		RegionsCount:              rep.RegionsCount,
		BinsCount:                 rep.BinsCount,
		IterationsUsed:            rep.IterationsUsed,
		BarycenterMeanMS:          rep.BarycenterMeanMS,
		BarycenterP95MS:           rep.BarycenterP95MS,
		FrechetDispersionRMSMS:    rep.FrechetDispersionRMSMS,
		MaxMarginalResidualL1:     rep.MaxMarginalResidualL1,
		WassersteinPeakModes:      rep.WassersteinPeakModes,
		EuclideanGhostModes:       rep.EuclideanGhostModes,
		SLABarycenterP95CapMS:     rep.SLABarycenterP95CapMS,
		BregmanConverged:          rep.BregmanConverged,
		GhostBimodalityEliminated: rep.GhostBimodalityEliminated,
		HealthScorePct:            rep.HealthScorePct,
		Diagnostic:                rep.Diagnostic,
		BarycenterBins:            bins,
		RegionalAudits:            regs,
		Verdict:                   rep.Verdict,
		GateHealthy:               rep.GateHealthy,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		AggregatedBy:              actor.Email,
		AggregatedAt:              time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.SinkhornBaryScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSinkhornBaryScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.SinkhornBaryScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateHealthy {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "sinkhornbary_scan", rec.ScanID, "sinkhornbary.aggregate", outcome,
		fmt.Sprintf("Sinkhorn Barycenter %s on %s: mean=%.1fms P95=%.1f/%.1fms Frechet=%.2fms",
			rec.Verdict, rec.MetricName, rec.BarycenterMeanMS, rec.BarycenterP95MS, rec.SLABarycenterP95CapMS, rec.FrechetDispersionRMSMS))
	return rec, nil
}

// ListOrgSinkhornBaryScans returns Cuturi Sinkhorn Wasserstein barycenter scans newest-first.
func (s *Service) ListOrgSinkhornBaryScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.SinkhornBaryScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "sinkhornbary.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.SinkhornBaryScanRecord](ctx, s.Core.DB, domain.TableSinkhornBaryScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].AggregatedAt.After(items[j].AggregatedAt)
	})
	return items, nil
}
