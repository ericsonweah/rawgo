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
	"github.com/ericsonweah/rawgo/primitives/dialshortest"
	"github.com/ericsonweah/rawgo/primitives/floydcycle"
	"github.com/ericsonweah/rawgo/primitives/illinoisroot"
	"github.com/ericsonweah/rawgo/primitives/lsmr"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: Brent-Floyd O(1)-Space State-Machine Cycle Certifier (/servers + HostAgent)
// ============================================================================

// RunFloydCycleInput configures a Brent-Floyd O(1)-space supervision orbit run.
type RunFloydCycleInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	MachineName string `json:"machine_name"`
	Preset      string `json:"preset"`
}

// RunOrgFloydCycleCertify executes Brent-Floyd O(1)-space cycle certification co-verified on HostAgent.
func (s *Service) RunOrgFloydCycleCertify(ctx context.Context, actor *domain.User, in RunFloydCycleInput) (domain.FloydCycleProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "floydcycle.certify")
	if err != nil {
		return domain.FloydCycleProofRecord{}, err
	}

	spec := floydcycle.PresetFloydCycleSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.MachineName))
	var rep *floydcycle.FloydCycleReport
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
			var hResp agent.CertifyHostFloydCycleResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostFloydCycle", agent.CertifyHostFloydCycleReq{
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
		localRep, fErr := floydcycle.CertifyFloydCycle(spec)
		if fErr != nil {
			return domain.FloydCycleProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, fErr)
		}
		rep = localRep
	}

	steps := make([]domain.FloydOrbitStepRecordItem, len(rep.OrbitSteps))
	for i, st := range rep.OrbitSteps {
		steps[i] = domain.FloydOrbitStepRecordItem{
			OrbitIndex:      st.OrbitIndex,
			StateName:       st.StateName,
			NextState:       st.NextState,
			PhaseRole:       st.PhaseRole,
			ClampedPhasePct: st.ClampedPhasePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.FloydCycleProofRecord{
		ProofID:               rep.ProofID + "_" + genID("fc")[3:9],
		OrgID:                 org.OrgID,
		ServerID:              serverID,
		MachineName:           rep.MachineName,
		Preset:                rep.Preset,
		TotalStatesCount:      rep.TotalStatesCount,
		InitialState:          rep.InitialState,
		CycleEntryState:       rep.CycleEntryState,
		TransientTailMu:       rep.TransientTailMu,
		MaxTransientMuCap:     rep.MaxTransientMuCap,
		CyclePeriodLambda:     rep.CyclePeriodLambda,
		MaxCyclePeriodCap:     rep.MaxCyclePeriodCap,
		RhoOrbitLength:        rep.RhoOrbitLength,
		FloydTransitionEvals:  rep.FloydTransitionEvals,
		BrentTransitionEvals:  rep.BrentTransitionEvals,
		BrentSavedEvals:       rep.BrentSavedEvals,
		OrbitUtilizationPct:   rep.OrbitUtilizationPct,
		ClampedOrbitRingPct:   rep.ClampedOrbitRingPct,
		ContainsLivelockState: rep.ContainsLivelockState,
		BrentFloydAgreementOK: rep.BrentFloydAgreementOK,
		RhoIdentityVerified:   rep.RhoIdentityVerified,
		AssuranceScorePct:     rep.AssuranceScorePct,
		HostAgentVerified:     hostVerified,
		Diagnostic:            rep.Diagnostic,
		OrbitSteps:            steps,
		Verdict:               rep.Verdict,
		GateFloydCycleSafe:    rep.GateFloydCycleSafe,
		ProofDigestSHA256:     rep.ProofDigestSHA256,
		ProofHeadHex:          headHex,
		ProofTailHex:          tailHex,
		CertifiedBy:           actor.Email,
		CertifiedAt:           time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.FloydCycleProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableFloydCycleProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.FloydCycleProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateFloydCycleSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "floydcycle", rec.ProofID, "floydcycle.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgFloydCycleProofs lists Brent-Floyd O(1)-space state-machine proofs newest-first.
func (s *Service) ListOrgFloydCycleProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.FloydCycleProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "floydcycle.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.FloydCycleProofRecord](ctx, s.Core.DB, domain.TableFloydCycleProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2: Dial's O(V + E + C) Modulo-Bucket Shortest-Path Router (/networking + HostAgent)
// ============================================================================

// RunDialShortestInput configures a Dial modulo-bucket peering shortest-path run.
type RunDialShortestInput struct {
	OrgID      string `json:"org_id"`
	ServerID   string `json:"server_id,omitempty"`
	FabricName string `json:"fabric_name"`
	Preset     string `json:"preset"`
}

// RunOrgDialShortestCertify executes Dial modulo-bucket certification co-verified on HostAgent.
func (s *Service) RunOrgDialShortestCertify(ctx context.Context, actor *domain.User, in RunDialShortestInput) (domain.DialShortestProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "dialshortest.certify")
	if err != nil {
		return domain.DialShortestProofRecord{}, err
	}

	spec := dialshortest.PresetDialShortestSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.FabricName))
	var rep *dialshortest.DialShortestReport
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
			var hResp agent.CertifyHostDialShortestResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostDialShortest", agent.CertifyHostDialShortestReq{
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
		localRep, dErr := dialshortest.CertifyDialShortest(spec)
		if dErr != nil {
			return domain.DialShortestProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, dErr)
		}
		rep = localRep
	}

	routes := make([]domain.DialRouteRecordItem, len(rep.Routes))
	for i, rt := range rep.Routes {
		routes[i] = domain.DialRouteRecordItem{
			TargetPOP:         rt.TargetPOP,
			DistanceTicks:     rt.DistanceTicks,
			DistanceMS:        rt.DistanceMS,
			HopCount:          rt.HopCount,
			BucketSlot:        rt.BucketSlot,
			PredecessorPOP:    rt.PredecessorPOP,
			Reachable:         rt.Reachable,
			ClampedLatencyPct: rt.ClampedLatencyPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.DialShortestProofRecord{
		ProofID:                rep.ProofID + "_" + genID("dl")[3:9],
		OrgID:                  org.OrgID,
		ServerID:               serverID,
		FabricName:             rep.FabricName,
		Preset:                 rep.Preset,
		SourcePOP:              rep.SourcePOP,
		VerticesCount:          rep.VerticesCount,
		EdgesCount:             rep.EdgesCount,
		ReachablePOPsCount:     rep.ReachablePOPsCount,
		MaxArcWeightTicksC:     rep.MaxArcWeightTicksC,
		CircularBucketRingSize: rep.CircularBucketRingSize,
		BucketCursorSteps:      rep.BucketCursorSteps,
		BucketInserts:          rep.BucketInserts,
		ZeroHeapComparisons:    rep.ZeroHeapComparisons,
		MaxShortestTicks:       rep.MaxShortestTicks,
		MaxShortestLatencyMS:   rep.MaxShortestLatencyMS,
		MaxLatencyCapMS:        rep.MaxLatencyCapMS,
		LatencyUtilizationPct:  rep.LatencyUtilizationPct,
		ClampedLatencyRingPct:  rep.ClampedLatencyRingPct,
		OptimalityBellmanOK:    rep.OptimalityBellmanOK,
		DijkstraAgreementOK:    rep.DijkstraAgreementOK,
		AssuranceScorePct:      rep.AssuranceScorePct,
		HostAgentVerified:      hostVerified,
		Diagnostic:             rep.Diagnostic,
		Routes:                 routes,
		Verdict:                rep.Verdict,
		GateDialSafe:           rep.GateDialSafe,
		ProofDigestSHA256:      rep.ProofDigestSHA256,
		ProofHeadHex:           headHex,
		ProofTailHex:           tailHex,
		CertifiedBy:            actor.Email,
		CertifiedAt:            time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.DialShortestProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableDialShortestProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.DialShortestProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateDialSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "dialshortest", rec.ProofID, "dialshortest.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgDialShortestProofs lists Dial modulo-bucket peering proofs newest-first.
func (s *Service) ListOrgDialShortestProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.DialShortestProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "dialshortest.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.DialShortestProofRecord](ctx, s.Core.DB, domain.TableDialShortestProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3: Fong-Saunders Golub-Kahan LSMR Monotone Solver (/observability)
// ============================================================================

// RunLSMRInput configures a Fong-Saunders Golub-Kahan LSMR scan.
type RunLSMRInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgLSMRScan executes a Fong-Saunders Golub-Kahan LSMR scan.
func (s *Service) RunOrgLSMRScan(ctx context.Context, actor *domain.User, in RunLSMRInput) (domain.LSMRScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "lsmr.scan")
	if err != nil {
		return domain.LSMRScanRecord{}, err
	}

	spec := lsmr.PresetLSMRSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := lsmr.ScanLSMR(spec)
	if err != nil {
		return domain.LSMRScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	vars := make([]domain.LSMRVariableRecordItem, len(rep.Variables))
	for i, vr := range rep.Variables {
		vars[i] = domain.LSMRVariableRecordItem{
			VarIndex:        vr.VarIndex,
			VarLabel:        vr.VarLabel,
			SolvedValueX:    vr.SolvedValueX,
			ColumnNorm2:     vr.ColumnNorm2,
			NormalGradEntry: vr.NormalGradEntry,
			MonotoneMode:    vr.MonotoneMode,
			ClampedSharePct: vr.ClampedSharePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.LSMRScanRecord{
		ScanID:                  rep.ScanID + "_" + genID("lm")[3:9],
		OrgID:                   org.OrgID,
		ScannerName:             rep.ScannerName,
		Preset:                  rep.Preset,
		RowsM:                   rep.RowsM,
		ColsN:                   rep.ColsN,
		DampingLambda:           rep.DampingLambda,
		BidiagonalStepsRun:      rep.BidiagonalStepsRun,
		ForwardMatVecsA:         rep.ForwardMatVecsA,
		TransposeMatVecsAT:      rep.TransposeMatVecsAT,
		InitialArNorm2:          rep.InitialArNorm2,
		FinalArNorm2:            rep.FinalArNorm2,
		NormalEqRelGradNorm2:    rep.NormalEqRelGradNorm2,
		ResidualTolerance:       rep.ResidualTolerance,
		CondNumberKappaA:        rep.CondNumberKappaA,
		AvoidedNormalKappaATA:   rep.AvoidedNormalKappaATA,
		MaxCondKappaCap:         rep.MaxCondKappaCap,
		CondUtilizationPct:      rep.CondUtilizationPct,
		ClampedCondRingPct:      rep.ClampedCondRingPct,
		MonotoneArNormVerified:  rep.MonotoneArNormVerified,
		BidiagonalOrthoVerified: rep.BidiagonalOrthoVerified,
		NormalEqStationaryOK:    rep.NormalEqStationaryOK,
		HealthScorePct:          rep.HealthScorePct,
		Diagnostic:              rep.Diagnostic,
		Variables:               vars,
		Verdict:                 rep.Verdict,
		GateLSMRSafe:            rep.GateLSMRSafe,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		ScannedBy:               actor.Email,
		ScannedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.LSMRScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableLSMRScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.LSMRScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateLSMRSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "lsmr", rec.ScanID, "lsmr.scan", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgLSMRScans lists Fong-Saunders Golub-Kahan LSMR scans newest-first.
func (s *Service) ListOrgLSMRScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.LSMRScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "lsmr.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.LSMRScanRecord](ctx, s.Core.DB, domain.TableLSMRScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4: Dowell-Jarratt Illinois 1/2-Retention Tariff Optimizer (/billing)
// ============================================================================

// RunIllinoisRootInput configures a Dowell-Jarratt Illinois tariff optimization run.
type RunIllinoisRootInput struct {
	OrgID      string `json:"org_id"`
	SolverName string `json:"solver_name"`
	Preset     string `json:"preset"`
}

// RunOrgIllinoisRootSolve executes Dowell-Jarratt Illinois 1/2-retention tariff clearing.
func (s *Service) RunOrgIllinoisRootSolve(ctx context.Context, actor *domain.User, in RunIllinoisRootInput) (domain.IllinoisRootPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "illinoisroot.solve")
	if err != nil {
		return domain.IllinoisRootPlanRecord{}, err
	}

	spec := illinoisroot.PresetIllinoisRootSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.SolverName))
	rep, err := illinoisroot.SolveIllinoisRootTariff(spec)
	if err != nil {
		return domain.IllinoisRootPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	pools := make([]domain.IllinoisPoolRecordItem, len(rep.PoolResults))
	for i, pl := range rep.PoolResults {
		pools[i] = domain.IllinoisPoolRecordItem{
			PoolName:              pl.PoolName,
			EquilibriumUnits:      pl.EquilibriumUnits,
			OptimalSpendUSD:       pl.OptimalSpendUSD,
			MarginalResidualAbs:   pl.MarginalResidualAbs,
			FinalBracketSpan:      pl.FinalBracketSpan,
			HalfRetentionScalings: pl.HalfRetentionScalings,
			IllinoisFuncEvals:     pl.IllinoisFuncEvals,
			PlainRegulaFalsiEvals: pl.PlainRegulaFalsiEvals,
			ClampedSpendSharePct:  pl.ClampedSpendSharePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.IllinoisRootPlanRecord{
		PlanID:                     rep.PlanID + "_" + genID("il")[3:9],
		OrgID:                      org.OrgID,
		SolverName:                 rep.SolverName,
		Preset:                     rep.Preset,
		PoolsCount:                 rep.PoolsCount,
		TotalIllinoisEvals:         rep.TotalIllinoisEvals,
		TotalPlainRegulaFalsiEvals: rep.TotalPlainRegulaFalsiEvals,
		SavedEvalsVsRegulaFalsi:    rep.SavedEvalsVsRegulaFalsi,
		TotalHalfRetentionScalings: rep.TotalHalfRetentionScalings,
		EfficiencyIndexCubeRoot3:   rep.EfficiencyIndexCubeRoot3,
		TotalEquilibriumSpendUSD:   rep.TotalEquilibriumSpendUSD,
		HourlyBudgetCapUSD:         rep.HourlyBudgetCapUSD,
		MaxMarginalResidualAbs:     rep.MaxMarginalResidualAbs,
		SpendUtilizationPct:        rep.SpendUtilizationPct,
		ClampedSpendRingPct:        rep.ClampedSpendRingPct,
		BracketSignOppositeOK:      rep.BracketSignOppositeOK,
		AntiStagnationGainOK:       rep.AntiStagnationGainOK,
		ResidualConvergedOK:        rep.ResidualConvergedOK,
		AssuranceScorePct:          rep.AssuranceScorePct,
		Diagnostic:                 rep.Diagnostic,
		PoolResults:                pools,
		Verdict:                    rep.Verdict,
		GateIllinoisSafe:           rep.GateIllinoisSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		SolvedBy:                   actor.Email,
		SolvedAt:                   time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.IllinoisRootPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableIllinoisRootPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.IllinoisRootPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateIllinoisSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "illinoisroot", rec.PlanID, "illinoisroot.solve", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgIllinoisRootPlans lists Dowell-Jarratt Illinois tariff plans newest-first.
func (s *Service) ListOrgIllinoisRootPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.IllinoisRootPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "illinoisroot.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.IllinoisRootPlanRecord](ctx, s.Core.DB, domain.TableIllinoisRootPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
