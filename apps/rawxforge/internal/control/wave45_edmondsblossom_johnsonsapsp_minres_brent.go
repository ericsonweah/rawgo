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
	"github.com/ericsonweah/rawgo/primitives/brent"
	"github.com/ericsonweah/rawgo/primitives/edmondsblossom"
	"github.com/ericsonweah/rawgo/primitives/johnsonsapsp"
	"github.com/ericsonweah/rawgo/primitives/minres"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: Edmonds Shrinking-Blossom & Tutte-Berge Matching (/servers + HostAgent)
// ============================================================================

// RunEdmondsBlossomInput configures an Edmonds shrinking-blossom failover matching certification run.
type RunEdmondsBlossomInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ClusterName string `json:"cluster_name"`
	Preset      string `json:"preset"`
}

// RunOrgEdmondsBlossomCertify executes Edmonds blossom matching certification co-verified on HostAgent.
func (s *Service) RunOrgEdmondsBlossomCertify(ctx context.Context, actor *domain.User, in RunEdmondsBlossomInput) (domain.EdmondsBlossomProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "edmondsblossom.certify")
	if err != nil {
		return domain.EdmondsBlossomProofRecord{}, err
	}

	spec := edmondsblossom.PresetEdmondsBlossomSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ClusterName))
	var rep *edmondsblossom.EdmondsBlossomReport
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
			var hResp agent.CertifyHostEdmondsBlossomMatchingResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostEdmondsBlossomMatching", agent.CertifyHostEdmondsBlossomMatchingReq{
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
		localRep, eErr := edmondsblossom.CertifyEdmondsBlossomMatching(spec)
		if eErr != nil {
			return domain.EdmondsBlossomProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, eErr)
		}
		rep = localRep
	}

	pairs := make([]domain.EdmondsBlossomPairRecordItem, len(rep.Pairings))
	for i, pr := range rep.Pairings {
		pairs[i] = domain.EdmondsBlossomPairRecordItem{
			PairLabel:      pr.PairLabel,
			HostA:          pr.HostA,
			HostB:          pr.HostB,
			BandwidthGb:    pr.BandwidthGb,
			PairStatus:     pr.PairStatus,
			ClampedBandPct: pr.ClampedBandPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.EdmondsBlossomProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("eb")[3:9],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		ClusterName:               rep.ClusterName,
		Preset:                    rep.Preset,
		HostsCount:                rep.HostsCount,
		LinksCount:                rep.LinksCount,
		MaxMatchingCardinality:    rep.MaxMatchingCardinality,
		PairedHostsCount:          rep.PairedHostsCount,
		ExposedHostsCount:         rep.ExposedHostsCount,
		BlossomsContracted:        rep.BlossomsContracted,
		AugmentationsApplied:      rep.AugmentationsApplied,
		GallaiBarrierSetA:         rep.GallaiBarrierSetA,
		OddComponentsCount:        rep.OddComponentsCount,
		TutteBergeDeficiency:      rep.TutteBergeDeficiency,
		TutteBergeUpperBoundPairs: rep.TutteBergeUpperBoundPairs,
		PairedCoveragePct:         rep.PairedCoveragePct,
		MinCoverageCapPct:         rep.MinCoverageCapPct,
		ClampedCoverageRingPct:    rep.ClampedCoverageRingPct,
		ValidDisjointMatchingOK:   rep.ValidDisjointMatchingOK,
		TutteBergeEqualityOK:      rep.TutteBergeEqualityOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		Pairings:                  pairs,
		Verdict:                   rep.Verdict,
		GateBlossomSafe:           rep.GateBlossomSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		CertifiedBy:               actor.Email,
		CertifiedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.EdmondsBlossomProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableEdmondsBlossomProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.EdmondsBlossomProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateBlossomSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "edmondsblossom", rec.ProofID, "edmondsblossom.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgEdmondsBlossomProofs lists Edmonds shrinking-blossom proofs newest-first.
func (s *Service) ListOrgEdmondsBlossomProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.EdmondsBlossomProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "edmondsblossom.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.EdmondsBlossomProofRecord](ctx, s.Core.DB, domain.TableEdmondsBlossomProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2: Johnson Potential-Reweighted All-Pairs Shortest Paths (/networking + HostAgent)
// ============================================================================

// RunJohnsonsAPSPInput configures a Johnson potential-reweighted APSP certification run.
type RunJohnsonsAPSPInput struct {
	OrgID        string `json:"org_id"`
	ServerID     string `json:"server_id,omitempty"`
	TopologyName string `json:"topology_name"`
	Preset       string `json:"preset"`
}

// RunOrgJohnsonsAPSPCertify executes Johnson potential-reweighted APSP co-verified on HostAgent.
func (s *Service) RunOrgJohnsonsAPSPCertify(ctx context.Context, actor *domain.User, in RunJohnsonsAPSPInput) (domain.JohnsonsAPSPProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "johnsonsapsp.certify")
	if err != nil {
		return domain.JohnsonsAPSPProofRecord{}, err
	}

	spec := johnsonsapsp.PresetJohnsonsAPSPSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TopologyName))
	var rep *johnsonsapsp.JohnsonsAPSPReport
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
			var hResp agent.CertifyHostJohnsonsAPSPResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostJohnsonsAPSP", agent.CertifyHostJohnsonsAPSPReq{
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
		localRep, jErr := johnsonsapsp.CertifyJohnsonsAPSP(spec)
		if jErr != nil {
			return domain.JohnsonsAPSPProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, jErr)
		}
		rep = localRep
	}

	pots := make([]domain.JohnsonPotentialNodeRecordItem, len(rep.NodePotentials))
	for i, np := range rep.NodePotentials {
		pots[i] = domain.JohnsonPotentialNodeRecordItem{
			POPName:             np.POPName,
			PotentialH:          np.PotentialH,
			MaxOutboundCostMS:   np.MaxOutboundCostMS,
			ReachableTargets:    np.ReachableTargets,
			ClampedEccentricPct: np.ClampedEccentricPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.JohnsonsAPSPProofRecord{
		ProofID:                    rep.ProofID + "_" + genID("jh")[3:9],
		OrgID:                      org.OrgID,
		ServerID:                   serverID,
		TopologyName:               rep.TopologyName,
		Preset:                     rep.Preset,
		NodesCount:                 rep.NodesCount,
		ArcsCount:                  rep.ArcsCount,
		NegativeArcsCount:          rep.NegativeArcsCount,
		ReachableOrderedPairs:      rep.ReachableOrderedPairs,
		TotalOrderedPairs:          rep.TotalOrderedPairs,
		MinReweightedArcMS:         rep.MinReweightedArcMS,
		NetworkDiameterMS:          rep.NetworkDiameterMS,
		DiameterSLACapMS:           rep.DiameterSLACapMS,
		MeanPairwiseCostMS:         rep.MeanPairwiseCostMS,
		WorstPairRoute:             rep.WorstPairRoute,
		NegativeCycleDetected:      rep.NegativeCycleDetected,
		NegativeCycleWitness:       rep.NegativeCycleWitness,
		DiameterUtilizationPct:     rep.DiameterUtilizationPct,
		ClampedDiameterRingPct:     rep.ClampedDiameterRingPct,
		ReweightingNonNegativeOK:   rep.ReweightingNonNegativeOK,
		TriangleInequalityVerified: rep.TriangleInequalityVerified,
		AllPairsConnectedVerified:  rep.AllPairsConnectedVerified,
		AssuranceScorePct:          rep.AssuranceScorePct,
		HostAgentVerified:          hostVerified,
		Diagnostic:                 rep.Diagnostic,
		NodePotentials:             pots,
		Verdict:                    rep.Verdict,
		GateAPSPVerified:           rep.GateAPSPVerified,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		CertifiedBy:                actor.Email,
		CertifiedAt:                time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.JohnsonsAPSPProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableJohnsonsAPSPProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.JohnsonsAPSPProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateAPSPVerified {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "johnsonsapsp", rec.ProofID, "johnsonsapsp.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgJohnsonsAPSPProofs lists Johnson potential-reweighted APSP proofs newest-first.
func (s *Service) ListOrgJohnsonsAPSPProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.JohnsonsAPSPProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "johnsonsapsp.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.JohnsonsAPSPProofRecord](ctx, s.Core.DB, domain.TableJohnsonsAPSPProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3: Paige-Saunders MINRES Symmetric Indefinite Lanczos (/observability)
// ============================================================================

// RunMINRESInput configures a Paige-Saunders MINRES symmetric indefinite KKT saddle scan.
type RunMINRESInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgMINRESScan executes Paige-Saunders MINRES symmetric indefinite Lanczos scanning.
func (s *Service) RunOrgMINRESScan(ctx context.Context, actor *domain.User, in RunMINRESInput) (domain.MINRESScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "minres.scan")
	if err != nil {
		return domain.MINRESScanRecord{}, err
	}

	spec := minres.PresetMINRESSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := minres.ScanMINRESSaddle(spec)
	if err != nil {
		return domain.MINRESScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	vars := make([]domain.MINRESVariableRecordItem, len(rep.Variables))
	for i, v := range rep.Variables {
		vars[i] = domain.MINRESVariableRecordItem{
			VarIndex:         v.VarIndex,
			VarLabel:         v.VarLabel,
			SolvedCoordinate: v.SolvedCoordinate,
			ComponentResAbs:  v.ComponentResAbs,
			EigenSpectrumVal: v.EigenSpectrumVal,
			SaddleRole:       v.SaddleRole,
			ClampedCoordPct:  v.ClampedCoordPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.MINRESScanRecord{
		ScanID:                    rep.ScanID + "_" + genID("mr")[3:9],
		OrgID:                     org.OrgID,
		ScannerName:               rep.ScannerName,
		Preset:                    rep.Preset,
		DimensionN:                rep.DimensionN,
		LanczosIterationsRun:      rep.LanczosIterationsRun,
		PositiveEigenCount:        rep.PositiveEigenCount,
		NegativeEigenCount:        rep.NegativeEigenCount,
		ZeroNullEigenCount:        rep.ZeroNullEigenCount,
		InitialResidualNorm2:      rep.InitialResidualNorm2,
		FinalResidualNorm2:        rep.FinalResidualNorm2,
		RelativeResidualNorm2:     rep.RelativeResidualNorm2,
		ResidualTolerance:         rep.ResidualTolerance,
		IndefiniteCondition2:      rep.IndefiniteCondition2,
		MaxConditionCap:           rep.MaxConditionCap,
		ConditionUtilizationPct:   rep.ConditionUtilizationPct,
		ClampedConditionRingPct:   rep.ClampedConditionRingPct,
		SymmetryVerified:          rep.SymmetryVerified,
		IndefiniteSaddleConfirmed: rep.IndefiniteSaddleConfirmed,
		MonotoneResidualVerified:  rep.MonotoneResidualVerified,
		ResidualConvergedVerified: rep.ResidualConvergedVerified,
		HealthScorePct:            rep.HealthScorePct,
		Diagnostic:                rep.Diagnostic,
		Variables:                 vars,
		Verdict:                   rep.Verdict,
		GateMINRESSafe:            rep.GateMINRESSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		ScannedBy:                 actor.Email,
		ScannedAt:                 time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.MINRESScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableMINRESScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.MINRESScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateMINRESSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "minres", rec.ScanID, "minres.scan", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgMINRESScans lists Paige-Saunders MINRES saddle-point scans newest-first.
func (s *Service) ListOrgMINRESScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.MINRESScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "minres.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.MINRESScanRecord](ctx, s.Core.DB, domain.TableMINRESScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4: Brent Safeguarded Parabolic-Golden & Dekker-Brent Solver (/billing)
// ============================================================================

// RunBrentInput configures a Brent parabolic-golden & Dekker-Brent equilibrium optimization run.
type RunBrentInput struct {
	OrgID      string `json:"org_id"`
	SolverName string `json:"solver_name"`
	Preset     string `json:"preset"`
}

// RunOrgBrentSolve executes Brent safeguarded parabolic-golden minimization and Dekker-Brent Zeroin solving.
func (s *Service) RunOrgBrentSolve(ctx context.Context, actor *domain.User, in RunBrentInput) (domain.BrentPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "brent.solve")
	if err != nil {
		return domain.BrentPlanRecord{}, err
	}

	spec := brent.PresetBrentSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.SolverName))
	rep, err := brent.SolveBrentEquilibrium(spec)
	if err != nil {
		return domain.BrentPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	chs := make([]domain.BrentChannelRecordItem, len(rep.ChannelResults))
	for i, ch := range rep.ChannelResults {
		chs[i] = domain.BrentChannelRecordItem{
			ChannelName:        ch.ChannelName,
			OptimalUnits:       ch.OptimalUnits,
			BreakEvenUnitsRoot: ch.BreakEvenUnitsRoot,
			OptimalCostUSD:     ch.OptimalCostUSD,
			ParabolicSteps:     ch.ParabolicSteps,
			GoldenSteps:        ch.GoldenSteps,
			ClampedSpendBarPct: ch.ClampedSpendBarPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.BrentPlanRecord{
		PlanID:                     rep.PlanID + "_" + genID("bt")[3:9],
		OrgID:                      org.OrgID,
		SolverName:                 rep.SolverName,
		Preset:                     rep.Preset,
		ChannelsCount:              rep.ChannelsCount,
		TotalParabolicSteps:        rep.TotalParabolicSteps,
		TotalGoldenSectionSteps:    rep.TotalGoldenSectionSteps,
		TotalDekkerRootSteps:       rep.TotalDekkerRootSteps,
		TotalFunctionEvals:         rep.TotalFunctionEvals,
		TotalOptimalSpendUSD:       rep.TotalOptimalSpendUSD,
		HourlyBudgetCapUSD:         rep.HourlyBudgetCapUSD,
		MaxBracketWidthFinal:       rep.MaxBracketWidthFinal,
		MaxDekkerRootResidual:      rep.MaxDekkerRootResidual,
		SpendUtilizationPct:        rep.SpendUtilizationPct,
		ClampedSpendRingPct:        rep.ClampedSpendRingPct,
		BracketContractionVerified: rep.BracketContractionVerified,
		DekkerZeroinVerified:       rep.DekkerZeroinVerified,
		StationarityVerified:       rep.StationarityVerified,
		AssuranceScorePct:          rep.AssuranceScorePct,
		Diagnostic:                 rep.Diagnostic,
		ChannelResults:             chs,
		Verdict:                    rep.Verdict,
		GateBrentSafe:              rep.GateBrentSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		SolvedBy:                   actor.Email,
		SolvedAt:                   time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.BrentPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBrentPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.BrentPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateBrentSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "brent", rec.PlanID, "brent.solve", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgBrentPlans lists Brent safeguarded parabolic-golden plans newest-first.
func (s *Service) ListOrgBrentPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.BrentPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "brent.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BrentPlanRecord](ctx, s.Core.DB, domain.TableBrentPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
