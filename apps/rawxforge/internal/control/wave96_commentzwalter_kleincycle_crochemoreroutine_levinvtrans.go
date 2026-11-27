package control

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/primitives/commentzwalter"
	"github.com/ericsonweah/rawgo/primitives/crochemoreroutine"
	"github.com/ericsonweah/rawgo/primitives/kleincyclecanceling"
	"github.com/ericsonweah/rawgo/primitives/levinvtrans"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

// ============================================================================
// 1. Commentz-Walter (1979) Reversed-Trie Boyer-Moore Multi-Pattern (605th)
// ============================================================================

type RunCommentzWalterInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

func (s *Service) RunOrgCommentzWalterCertify(ctx context.Context, actor *domain.User, in RunCommentzWalterInput) (domain.CommentzWalterProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "servers.commentzwalter.certify")
	if err != nil {
		return domain.CommentzWalterProofRecord{}, err
	}
	name := strings.TrimSpace(in.ScannerName)
	if name == "" {
		name = "edge-commentzwalter-605th"
	}
	preset := strings.TrimSpace(in.Preset)
	if preset == "" {
		preset = "clean_commentzwalter_reversed_trie"
	}
	spec := commentzwalter.PresetCommentzWalterSpec(preset, name)

	var targetSrv *domain.Server
	if sid := strings.TrimSpace(in.ServerID); sid != "" {
		if srv, sErr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, sid, org.OrgID); sErr == nil && srv.State == domain.ServerOnline {
			targetSrv = &srv
		}
	} else {
		for _, srv := range queryByOrg[domain.Server](ctx, s.Core.DB, domain.TableServers, org.OrgID) {
			if srv.State == domain.ServerOnline {
				cp := srv
				targetSrv = &cp
				break
			}
		}
	}

	var rep *commentzwalter.CommentzWalterReport
	hostVerified := false
	hostID := ""
	recPath := ""
	srvID := ""
	if targetSrv != nil {
		srvID = targetSrv.ServerID
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, *targetSrv); dErr == nil {
			var rpcResp agent.CertifyHostCommentzWalterResp
			if invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostCommentzWalter", agent.CertifyHostCommentzWalterReq{Spec: spec}, &rpcResp, rpc.CallOptions{Version: agent.AgentContractV2}) == nil {
				cp := rpcResp.Report
				rep = &cp
				hostVerified = true
				hostID = rpcResp.HostID
				recPath = rpcResp.ReceiptPath
			}
			_ = cli.Close()
		}
	}
	if rep == nil {
		var cErr error
		rep, cErr = commentzwalter.CertifyCommentzWalter(spec)
		if cErr != nil {
			return domain.CommentzWalterProofRecord{}, cErr
		}
	}

	now := time.Now().UTC()
	recID := fmt.Sprintf("cw_%d", now.UnixNano())
	rec := domain.CommentzWalterProofRecord{
		ProofID:                recID,
		OrgID:                  org.OrgID,
		ServerID:               srvID,
		PrimitiveOrdinal:       rep.PrimitiveOrdinal,
		ScannerName:            name,
		Preset:                 preset,
		RuleCount:              rep.RuleCount,
		ReversedTrieNodes:      rep.ReversedTrieNodes,
		MinPatternLen:          rep.MinPatternLen,
		MaxPatternLen:          rep.MaxPatternLen,
		TotalBytesScanned:      rep.TotalBytesScanned,
		TotalByteInspections:   rep.TotalByteInspections,
		TotalShiftSkips:        rep.TotalShiftSkips,
		AverageInspectionRatio: rep.AverageInspectionRatio,
		TotalMatches:           rep.TotalMatches,
		WarnMatches:            rep.WarnMatches,
		CriticalMatches:        rep.CriticalMatches,
		ZeroAllocVerified:      rep.ZeroAllocVerified,
		OracleAgreementOK:      rep.OracleAgreementOK,
		HostAgentVerified:      hostVerified,
		HostID:                 hostID,
		ReceiptPath:            recPath,
		Verdict:                rep.Verdict,
		GateCommentzWalterSafe: rep.GateCommentzWalterSafe,
		Diagnostic:             fmt.Sprintf("T(P^R) nodes=%d, skips=%d, ratio=%.2f, matches=%d (crit=%d, warn=%d)", rep.ReversedTrieNodes, rep.TotalShiftSkips, rep.AverageInspectionRatio, rep.TotalMatches, rep.CriticalMatches, rep.WarnMatches),
		ProofDigestSHA256:      rep.ProofDigestSHA256,
		CertifiedBy:            actor.Email,
		CertifiedAt:            now,
	}
	raw, _ := json.Marshal(rec)
	_ = upsertRow(ctx, s.Core.DB, domain.TableCommentzWalterProofs, rec.ProofID, map[string]string{
		"org_id":      org.OrgID,
		"server_id":   srvID,
		"record_json": string(raw),
	})
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "server", defaultStr(srvID, name), "servers.commentzwalter.certify", "allow", rec.Verdict)
	return rec, nil
}

func (s *Service) ListOrgCommentzWalterProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.CommentzWalterProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "servers.commentzwalter.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.CommentzWalterProofRecord](ctx, s.Core.DB, domain.TableCommentzWalterProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// 2. Morton Klein (1967) Primal Negative-Cycle Canceling Flow (606th)
// ============================================================================

type RunKleinCycleCancelingInput struct {
	OrgID        string `json:"org_id"`
	ServerID     string `json:"server_id,omitempty"`
	TopologyName string `json:"topology_name"`
	Preset       string `json:"preset"`
}

func (s *Service) RunOrgKleinCycleCancelingCertify(ctx context.Context, actor *domain.User, in RunKleinCycleCancelingInput) (domain.KleinCycleCancelingProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "networking.kleincyclecanceling.certify")
	if err != nil {
		return domain.KleinCycleCancelingProofRecord{}, err
	}
	name := strings.TrimSpace(in.TopologyName)
	if name == "" {
		name = "spine-klein-606th"
	}
	preset := strings.TrimSpace(in.Preset)
	if preset == "" {
		preset = "clean_klein_primal_optimal"
	}
	spec := kleincyclecanceling.PresetKleinCycleCancelingSpec(preset, name)

	var targetSrv *domain.Server
	if sid := strings.TrimSpace(in.ServerID); sid != "" {
		if srv, sErr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, sid, org.OrgID); sErr == nil && srv.State == domain.ServerOnline {
			targetSrv = &srv
		}
	} else {
		for _, srv := range queryByOrg[domain.Server](ctx, s.Core.DB, domain.TableServers, org.OrgID) {
			if srv.State == domain.ServerOnline {
				cp := srv
				targetSrv = &cp
				break
			}
		}
	}

	var rep *kleincyclecanceling.KleinCycleCancelingReport
	hostVerified := false
	hostID := ""
	recPath := ""
	srvID := ""
	if targetSrv != nil {
		srvID = targetSrv.ServerID
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, *targetSrv); dErr == nil {
			var rpcResp agent.CertifyHostKleinCycleCancelingResp
			if invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostKleinCycleCanceling", agent.CertifyHostKleinCycleCancelingReq{Spec: spec}, &rpcResp, rpc.CallOptions{Version: agent.AgentContractV2}) == nil {
				cp := rpcResp.Report
				rep = &cp
				hostVerified = true
				hostID = rpcResp.HostID
				recPath = rpcResp.ReceiptPath
			}
			_ = cli.Close()
		}
	}
	if rep == nil {
		var cErr error
		rep, cErr = kleincyclecanceling.CertifyKleinCycleCanceling(spec)
		if cErr != nil {
			return domain.KleinCycleCancelingProofRecord{}, cErr
		}
	}

	now := time.Now().UTC()
	recID := fmt.Sprintf("kcc_%d", now.UnixNano())
	rec := domain.KleinCycleCancelingProofRecord{
		ProofID:                         recID,
		OrgID:                           org.OrgID,
		ServerID:                        srvID,
		PrimitiveOrdinal:                rep.PrimitiveOrdinal,
		TopologyName:                    name,
		Preset:                          preset,
		NodeCount:                       rep.NodeCount,
		ArcCount:                        rep.ArcCount,
		RequiredFlow:                    rep.RequiredFlow,
		DeliveredFlow:                   rep.DeliveredFlow,
		InitialFeasibleCostUSD:          rep.InitialFeasibleCost,
		MinimumTotalCostUSD:             rep.MinimumTotalCost,
		WarnCostCapUSD:                  rep.WarnCostCap,
		HardCostCapUSD:                  rep.HardCostCap,
		NegativeCyclesCanceled:          rep.NegativeCyclesCanceled,
		NegativeResidualCyclesRemaining: rep.NegativeResidualCyclesRemaining,
		CostMonotonicityVerified:        rep.CostMonotonicityVerified,
		PrimalConservationVerified:      rep.PrimalConservationVerified,
		DualComplementarySlacknessOK:    rep.DualComplementarySlacknessOK,
		HostAgentVerified:               hostVerified,
		HostID:                          hostID,
		ReceiptPath:                     recPath,
		Verdict:                         rep.Verdict,
		GateKleinCycleSafe:              rep.GateKleinCycleSafe,
		Diagnostic:                      fmt.Sprintf("cost $%d -> $%d, cycles canceled=%d, dual slackness=%v", rep.InitialFeasibleCost, rep.MinimumTotalCost, rep.NegativeCyclesCanceled, rep.DualComplementarySlacknessOK),
		ProofDigestSHA256:               rep.ProofDigestSHA256,
		CertifiedBy:                     actor.Email,
		CertifiedAt:                     now,
	}
	raw, _ := json.Marshal(rec)
	_ = upsertRow(ctx, s.Core.DB, domain.TableKleinCycleCancelingProofs, rec.ProofID, map[string]string{
		"org_id":      org.OrgID,
		"server_id":   srvID,
		"record_json": string(raw),
	})
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "networking", name, "networking.kleincyclecanceling.certify", "allow", rec.Verdict)
	return rec, nil
}

func (s *Service) ListOrgKleinCycleCancelingProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.KleinCycleCancelingProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "networking.kleincyclecanceling.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.KleinCycleCancelingProofRecord](ctx, s.Core.DB, domain.TableKleinCycleCancelingProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// 3. Maxime Crochemore (1981) Partition-Refinement Square Enumerator (607th)
// ============================================================================

type RunCrochemoreRoutineInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

func (s *Service) RunOrgCrochemoreRoutineScan(ctx context.Context, actor *domain.User, in RunCrochemoreRoutineInput) (domain.CrochemoreRoutineScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "observability.crochemoreroutine.scan")
	if err != nil {
		return domain.CrochemoreRoutineScanRecord{}, err
	}
	name := strings.TrimSpace(in.ScannerName)
	if name == "" {
		name = "trace-crochemore-607th"
	}
	preset := strings.TrimSpace(in.Preset)
	if preset == "" {
		preset = "clean_crochemore_square_free"
	}
	rep, err := crochemoreroutine.ScanCrochemoreRoutine(crochemoreroutine.PresetCrochemoreRoutineSpec(preset, name))
	if err != nil {
		return domain.CrochemoreRoutineScanRecord{}, err
	}
	now := time.Now().UTC()
	recID := fmt.Sprintf("cmr_%d", now.UnixNano())
	rec := domain.CrochemoreRoutineScanRecord{
		ScanID:                    recID,
		OrgID:                     org.OrgID,
		PrimitiveOrdinal:          rep.PrimitiveOrdinal,
		ScannerName:               name,
		Preset:                    preset,
		TraceCount:                rep.TraceCount,
		TotalSymbolsScanned:       rep.TotalSymbolsScanned,
		TotalRefinementMoves:      rep.TotalRefinementMoves,
		PrimitiveSquaresFound:     rep.PrimitiveSquaresFound,
		MaxSquarePeriod:           rep.MaxSquarePeriod,
		ZeroDuplicateVerified:     rep.ZeroDuplicateVerified,
		PrimitivityInvariantOK:    rep.PrimitivityInvariantOK,
		Verdict:                   rep.Verdict,
		GateCrochemoreRoutineSafe: rep.GateCrochemoreRoutineSafe,
		Diagnostic:                fmt.Sprintf("symbols=%d, smaller-half moves=%d, primitive squares=%d", rep.TotalSymbolsScanned, rep.TotalRefinementMoves, rep.PrimitiveSquaresFound),
		ProofDigestSHA256:         rep.ScanDigestSHA256,
		ScannedBy:                 actor.Email,
		ScannedAt:                 now,
	}
	raw, _ := json.Marshal(rec)
	_ = upsertRow(ctx, s.Core.DB, domain.TableCrochemoreRoutineScans, rec.ScanID, map[string]string{
		"org_id":      org.OrgID,
		"verdict":     rec.Verdict,
		"record_json": string(raw),
	})
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "observability", name, "observability.crochemoreroutine.scan", "allow", rec.Verdict)
	return rec, nil
}

func (s *Service) ListOrgCrochemoreRoutineScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.CrochemoreRoutineScanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "observability.crochemoreroutine.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.CrochemoreRoutineScanRecord](ctx, s.Core.DB, domain.TableCrochemoreRoutineScans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// 4. David Levin (1973) Nonlinear v-Transformation (608th · Schema v100!)
// ============================================================================

type RunLevinVTransInput struct {
	OrgID       string `json:"org_id"`
	PlannerName string `json:"planner_name"`
	Preset      string `json:"preset"`
}

func (s *Service) RunOrgLevinVTransSolve(ctx context.Context, actor *domain.User, in RunLevinVTransInput) (domain.LevinVTransPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "billing.levinvtrans.solve")
	if err != nil {
		return domain.LevinVTransPlanRecord{}, err
	}
	name := strings.TrimSpace(in.PlannerName)
	if name == "" {
		name = "finops-levinv-608th"
	}
	preset := strings.TrimSpace(in.Preset)
	if preset == "" {
		preset = "levin_v_equilibrium"
	}
	rep, err := levinvtrans.SolveLevinV(levinvtrans.PresetLevinVSpec(preset, name))
	if err != nil {
		return domain.LevinVTransPlanRecord{}, err
	}
	now := time.Now().UTC()
	recID := fmt.Sprintf("lvv_%d", now.UnixNano())
	rec := domain.LevinVTransPlanRecord{
		PlanID:                  recID,
		OrgID:                   org.OrgID,
		PrimitiveOrdinal:        rep.PrimitiveOrdinal,
		SchemaV100Milestone:     rep.SchemaV100Milestone,
		PlannerName:             name,
		Preset:                  preset,
		TermCount:               rep.TermCount,
		TransformationOrder:     rep.TransformationOrder,
		RawLastPartialSumUSD:    rep.RawLastPartialSumUSD,
		AitkenDelta2EstimateUSD: rep.AitkenDelta2EstimateUSD,
		LevinVEstimateUSD:       rep.LevinVEstimateUSD,
		AbsoluteErrorUSD:        rep.AbsoluteErrorUSD,
		PrecisionGainOverRaw:    rep.PrecisionGainOverRaw,
		GeometricKernelExactOK:  rep.GeometricKernelExactOK,
		WarnCapUSD:              rep.WarnCapUSD,
		HardCapUSD:              rep.HardCapUSD,
		Verdict:                 rep.Verdict,
		GateLevinVSafe:          rep.GateLevinVSafe,
		Diagnostic:              fmt.Sprintf("v_%d=$%.2f (err=%.2e, gain=%.1ex, schema_v100=%v)", rep.TransformationOrder, rep.LevinVEstimateUSD, rep.AbsoluteErrorUSD, rep.PrecisionGainOverRaw, rep.SchemaV100Milestone),
		ProofDigestSHA256:       rep.PlanDigestSHA256,
		SolvedBy:                actor.Email,
		SolvedAt:                now,
	}
	raw, _ := json.Marshal(rec)
	_ = upsertRow(ctx, s.Core.DB, domain.TableLevinVTransPlans, rec.PlanID, map[string]string{
		"org_id":      org.OrgID,
		"verdict":     rec.Verdict,
		"record_json": string(raw),
	})
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "billing", name, "billing.levinvtrans.solve", "allow", rec.Verdict)
	return rec, nil
}

func (s *Service) ListOrgLevinVTransPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.LevinVTransPlanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "billing.levinvtrans.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.LevinVTransPlanRecord](ctx, s.Core.DB, domain.TableLevinVTransPlans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}

// ============================================================================
// Deliverable 2: Cross-Host Weighted Canary Step (`90/10 -> 50/50 -> 0/100`)
// & Instant `5xx` Rollback to `100/0`
// ============================================================================

type ConfigureCrossHostCanaryStepInput struct {
	OrgID              string `json:"org_id"`
	PrimaryEnvID       string `json:"primary_env_id"`
	CanaryEnvID        string `json:"canary_env_id,omitempty"`
	CanaryTargetURL    string `json:"canary_target_url"`
	CanaryWeightPct    int    `json:"canary_weight_pct"` // 0..100
	HostHeaderOverride string `json:"host_header_override,omitempty"`
}

func (s *Service) ConfigureCrossHostWeightedCanaryStep(ctx context.Context, actor *domain.User, in ConfigureCrossHostCanaryStepInput) (domain.CrossHostWeightedCanaryReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "environment.cross_host_canary.step")
	if err != nil {
		return domain.CrossHostWeightedCanaryReport{}, err
	}
	primEnv, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.PrimaryEnvID), org.OrgID)
	if err != nil {
		return domain.CrossHostWeightedCanaryReport{}, ErrNotFound
	}
	primSrv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, primEnv.ServerID, org.OrgID)
	if err != nil || primSrv.State != domain.ServerOnline {
		return domain.CrossHostWeightedCanaryReport{}, fmt.Errorf("%w: primary server %s must be online", ErrInvalidInput, primEnv.ServerID)
	}
	cli, err := s.dialServerAgent(ctx, org.OrgID, primSrv)
	if err != nil {
		return domain.CrossHostWeightedCanaryReport{}, err
	}
	defer func() { _ = cli.Close() }()

	var resp agent.ConfigureWeightedCanaryPoolResp
	if err := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "ConfigureWeightedCanaryPool", agent.ConfigureWeightedCanaryPoolReq{
		EnvID:              primEnv.EnvID,
		Domain:             primEnv.Domain,
		CanaryTargetURL:    strings.TrimSpace(in.CanaryTargetURL),
		CanaryWeightPct:    in.CanaryWeightPct,
		HostHeaderOverride: strings.TrimSpace(in.HostHeaderOverride),
	}, &resp, rpc.CallOptions{
		Version:        agent.AgentContractV2,
		Idempotent:     true,
		IdempotencyKey: fmt.Sprintf("w96-canary:%s:%d:%d", primEnv.EnvID, in.CanaryWeightPct, time.Now().UnixNano()%100000),
	}); err != nil {
		return domain.CrossHostWeightedCanaryReport{}, err
	}

	verdict := "CANARY_WEIGHT_UPDATED"
	if resp.CanaryWeightPct == 100 {
		verdict = "CANARY_CUTOVER_100PCT"
	} else if resp.CanaryWeightPct == 0 {
		verdict = "STABLE_100PCT_RESTORED"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", primEnv.EnvID, "environment.cross_host_canary.step", "allow",
		fmt.Sprintf("weights %d/%d -> %s", resp.StableWeightPct, resp.CanaryWeightPct, verdict))

	return domain.CrossHostWeightedCanaryReport{
		OrgID:           org.OrgID,
		PrimaryEnvID:    primEnv.EnvID,
		CanaryEnvID:     strings.TrimSpace(in.CanaryEnvID),
		PrimaryServerID: primSrv.ServerID,
		CanaryTargetURL: strings.TrimSpace(in.CanaryTargetURL),
		StableWeightPct: resp.StableWeightPct,
		CanaryWeightPct: resp.CanaryWeightPct,
		Balancer:        resp.Balancer,
		TotalBackends:   resp.TotalBackends,
		RolledBackOn5xx: false,
		Verdict:         verdict,
		UpdatedAt:       resp.UpdatedAt,
	}, nil
}

type EvaluateCrossHostCanary5xxInput struct {
	OrgID           string `json:"org_id"`
	PrimaryEnvID    string `json:"primary_env_id"`
	CanaryProbeURL  string `json:"canary_probe_url"`
	CanaryHostHdr   string `json:"canary_host_header,omitempty"`
	SampleCount     int    `json:"sample_count"`
	MaxAllowed5xx   int    `json:"max_allowed_5xx"`
}

func (s *Service) EvaluateCrossHostCanaryAndAbortOn5xx(ctx context.Context, actor *domain.User, in EvaluateCrossHostCanary5xxInput) (domain.CrossHostWeightedCanaryReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "environment.cross_host_canary.evaluate")
	if err != nil {
		return domain.CrossHostWeightedCanaryReport{}, err
	}
	primEnv, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.PrimaryEnvID), org.OrgID)
	if err != nil {
		return domain.CrossHostWeightedCanaryReport{}, ErrNotFound
	}
	samples := in.SampleCount
	if samples <= 0 {
		samples = 6
	}
	httpCli := &http.Client{Timeout: 3 * time.Second}
	hostHdr := strings.TrimSpace(in.CanaryHostHdr)
	if hostHdr == "" {
		hostHdr = primEnv.Domain
	}

	fiveXX := 0
	for i := 0; i < samples; i++ {
		req, rErr := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSpace(in.CanaryProbeURL), nil)
		if rErr != nil {
			fiveXX++
			continue
		}
		if hostHdr != "" {
			req.Host = hostHdr
		}
		resp, dErr := httpCli.Do(req)
		if dErr != nil {
			fiveXX++
			continue
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode >= 500 {
			fiveXX++
		}
	}

	if fiveXX > in.MaxAllowed5xx {
		rb, rbErr := s.ConfigureCrossHostWeightedCanaryStep(ctx, actor, ConfigureCrossHostCanaryStepInput{
			OrgID:           org.OrgID,
			PrimaryEnvID:    primEnv.EnvID,
			CanaryWeightPct: 0,
		})
		if rbErr != nil {
			return domain.CrossHostWeightedCanaryReport{}, rbErr
		}
		rb.CanaryProbeSamples = samples
		rb.Canary5xxCount = fiveXX
		rb.RolledBackOn5xx = true
		rb.Verdict = "CANARY_5XX_ABORTED_TO_STABLE"
		s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", primEnv.EnvID, "environment.cross_host_canary.abort_5xx", "allow",
			fmt.Sprintf("aborted canary to 100/0 after %d/%d 5xx responses", fiveXX, samples))
		return rb, nil
	}

	return domain.CrossHostWeightedCanaryReport{
		OrgID:              org.OrgID,
		PrimaryEnvID:       primEnv.EnvID,
		PrimaryServerID:    primEnv.ServerID,
		CanaryProbeSamples: samples,
		Canary5xxCount:     fiveXX,
		RolledBackOn5xx:    false,
		Verdict:            "CANARY_HEALTHY",
		UpdatedAt:          time.Now().UTC(),
	}, nil
}

// ============================================================================
// Deliverable 3: Coupled Atomic HostAgent Bearer-Token & Pinned RPC X.509
// Dual-Overlap Rotation + Coordinated Dual Retirement
// ============================================================================

type CoupledServerCredentialInput struct {
	OrgID       string   `json:"org_id"`
	ServerID    string   `json:"server_id"`
	DomainNames []string `json:"domain_names,omitempty"`
}

func (s *Service) BeginCoupledServerCredentialOverlap(ctx context.Context, actor *domain.User, in CoupledServerCredentialInput) (domain.CoupledServerCredentialRotationReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleAdmin, "server.coupled_credentials.rotate_begin")
	if err != nil {
		return domain.CoupledServerCredentialRotationReport{}, err
	}
	srvID := strings.TrimSpace(in.ServerID)

	// Step 1: Rotate server bearer token with dual-hash grace on HostAgent ([tokenV2, tokenV1])!
	minted, prevTokHash, err := s.RotateServerToken(ctx, actor, org.OrgID, srvID, 10*time.Minute)
	if err != nil {
		return domain.CoupledServerCredentialRotationReport{}, err
	}

	// Step 2: Rotate HostAgent RPC X.509 leaf certificate with dual-pin overlap ([certV2, certV1])!
	certRep, err := s.RotateServerRPCCertificateWithPinOverlap(ctx, actor, RotateServerRPCCertInput{
		OrgID:        org.OrgID,
		ServerID:     srvID,
		OverlapGrace: true,
		DomainNames:  in.DomainNames,
	})
	if err != nil {
		return domain.CoupledServerCredentialRotationReport{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "server", srvID, "server.coupled_credentials.rotate_begin", "allow",
		"coupled dual-overlap active for agent bearer token and RPC X.509 pin")

	return domain.CoupledServerCredentialRotationReport{
		OrgID:                      org.OrgID,
		ServerID:                   srvID,
		ServerName:                 certRep.ServerName,
		MintedRawToken:             minted.RawToken,
		ActiveTokenSHA256:          minted.TokenSHA256,
		PreviousTokenSHA256:        prevTokHash,
		ActiveCertPEM:              certRep.ActiveCertPEM,
		ActiveCertFingerprintSHA:   certRep.ActiveFingerprintSHA256,
		PreviousCertFingerprintSHA: certRep.PreviousFingerprintSHA256,
		TokenOverlapActive:         prevTokHash != "",
		CertPinOverlapActive:       certRep.CertPinOverlapActive,
		PreviousCredentialsRetired: false,
		PostRotationProbeOK:        certRep.VerifiedPostRotationProbeOK,
		CompletedAt:                time.Now().UTC(),
	}, nil
}

func (s *Service) FinalizeCoupledServerCredentialRotation(ctx context.Context, actor *domain.User, orgID, serverID string) (domain.CoupledServerCredentialRotationReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleAdmin, "server.coupled_credentials.rotate_finalize")
	if err != nil {
		return domain.CoupledServerCredentialRotationReport{}, err
	}
	srvID := strings.TrimSpace(serverID)

	// Step 1: Retire previous bearer token hash on HostAgent!
	if err := s.FinalizeServerTokenRotation(ctx, org.OrgID, srvID); err != nil {
		return domain.CoupledServerCredentialRotationReport{}, err
	}

	// Step 2: Retire previous RPC TLS certificate pin in TableServers and verify InspectHost!
	certRep, err := s.RetirePreviousServerRPCCertificatePin(ctx, actor, org.OrgID, srvID)
	if err != nil {
		return domain.CoupledServerCredentialRotationReport{}, err
	}

	sec, _ := s.Vault.GetTenantSecret(org.OrgID, org.OrgID, "servers/"+srvID+"/token")
	activeTokSHA := sec["token_sha256"]

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "server", srvID, "server.coupled_credentials.rotate_finalize", "allow",
		"retired superseded v1 agent bearer token and v1 RPC X.509 certificate pin")

	return domain.CoupledServerCredentialRotationReport{
		OrgID:                      org.OrgID,
		ServerID:                   srvID,
		ServerName:                 certRep.ServerName,
		ActiveTokenSHA256:          activeTokSHA,
		ActiveCertPEM:              certRep.ActiveCertPEM,
		ActiveCertFingerprintSHA:   certRep.ActiveFingerprintSHA256,
		PreviousCertFingerprintSHA: certRep.PreviousFingerprintSHA256,
		TokenOverlapActive:         false,
		CertPinOverlapActive:       false,
		PreviousCredentialsRetired: true,
		PostRotationProbeOK:        certRep.VerifiedPostRotationProbeOK,
		CompletedAt:                time.Now().UTC(),
	}, nil
}
