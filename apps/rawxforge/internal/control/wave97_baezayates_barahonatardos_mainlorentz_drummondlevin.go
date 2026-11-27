package control

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/primitives/baezayatesgonnet"
	"github.com/ericsonweah/rawgo/primitives/barahonatardos"
	"github.com/ericsonweah/rawgo/primitives/drummondlevin"
	"github.com/ericsonweah/rawgo/primitives/mainlorentzmax"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

// ============================================================================
// 1. Baeza-Yates & Gonnet (1992) Shift-Or / k-Mismatch Bitap (609th)
// ============================================================================

type RunBaezaYatesGonnetInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

func (s *Service) RunOrgBaezaYatesGonnetCertify(ctx context.Context, actor *domain.User, in RunBaezaYatesGonnetInput) (domain.BaezaYatesGonnetProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "servers.baezayatesgonnet.certify")
	if err != nil {
		return domain.BaezaYatesGonnetProofRecord{}, err
	}
	name := strings.TrimSpace(in.ScannerName)
	if name == "" {
		name = "edge-baezayates-609th"
	}
	preset := strings.TrimSpace(in.Preset)
	if preset == "" {
		preset = "clean_baezayates_shiftor_bitap"
	}
	spec := baezayatesgonnet.PresetBaezaYatesGonnetSpec(preset, name)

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

	var rep *baezayatesgonnet.BaezaYatesGonnetReport
	hostVerified := false
	hostID := ""
	recPath := ""
	srvID := ""
	if targetSrv != nil {
		srvID = targetSrv.ServerID
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, *targetSrv); dErr == nil {
			var rpcResp agent.CertifyHostBaezaYatesGonnetResp
			if invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostBaezaYatesGonnet", agent.CertifyHostBaezaYatesGonnetReq{Spec: spec}, &rpcResp, rpc.CallOptions{Version: agent.AgentContractV2}) == nil {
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
		rep, cErr = baezayatesgonnet.CertifyBaezaYatesGonnet(spec)
		if cErr != nil {
			return domain.BaezaYatesGonnetProofRecord{}, cErr
		}
	}

	now := time.Now().UTC()
	recID := fmt.Sprintf("byg_%d", now.UnixNano())
	rec := domain.BaezaYatesGonnetProofRecord{
		ProofID:             recID,
		OrgID:               org.OrgID,
		ServerID:            srvID,
		PrimitiveOrdinal:    rep.PrimitiveOrdinal,
		ScannerName:         name,
		Preset:              preset,
		RuleCount:           rep.RuleCount,
		MaxConfiguredK:      rep.MaxConfiguredK,
		TotalBytesScanned:   rep.TotalBytesScanned,
		TotalWordOperations: rep.TotalWordOperations,
		TotalMatches:        rep.TotalMatches,
		ExactMatches:        rep.ExactMatches,
		ApproximateMatches:  rep.ApproximateMatches,
		WarnMatches:         rep.WarnMatches,
		CriticalMatches:     rep.CriticalMatches,
		ZeroAllocVerified:   rep.ZeroAllocVerified,
		OracleAgreementOK:   rep.OracleAgreementOK,
		HostAgentVerified:   hostVerified,
		HostID:              hostID,
		ReceiptPath:         recPath,
		Verdict:             rep.Verdict,
		GateBaezaYatesSafe:  rep.GateBaezaYatesSafe,
		Diagnostic:          fmt.Sprintf("k<=%d word_ops=%d matches=%d (exact=%d approx=%d crit=%d warn=%d)", rep.MaxConfiguredK, rep.TotalWordOperations, rep.TotalMatches, rep.ExactMatches, rep.ApproximateMatches, rep.CriticalMatches, rep.WarnMatches),
		ProofDigestSHA256:   rep.ProofDigestSHA256,
		CertifiedBy:         actor.Email,
		CertifiedAt:         now,
	}
	raw, _ := json.Marshal(rec)
	_ = upsertRow(ctx, s.Core.DB, domain.TableBaezaYatesGonnetProofs, rec.ProofID, map[string]string{
		"org_id":      org.OrgID,
		"server_id":   srvID,
		"record_json": string(raw),
	})
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "server", defaultStr(srvID, name), "servers.baezayatesgonnet.certify", "allow", rec.Verdict)
	return rec, nil
}

func (s *Service) ListOrgBaezaYatesGonnetProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.BaezaYatesGonnetProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "servers.baezayatesgonnet.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BaezaYatesGonnetProofRecord](ctx, s.Core.DB, domain.TableBaezaYatesGonnetProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// 2. Barahona & Tardos (1989) Node-Disjoint Cycle-Canceling Flow (610th)
// ============================================================================

type RunBarahonaTardosInput struct {
	OrgID        string `json:"org_id"`
	ServerID     string `json:"server_id,omitempty"`
	TopologyName string `json:"topology_name"`
	Preset       string `json:"preset"`
}

func (s *Service) RunOrgBarahonaTardosCertify(ctx context.Context, actor *domain.User, in RunBarahonaTardosInput) (domain.BarahonaTardosProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "networking.barahonatardos.certify")
	if err != nil {
		return domain.BarahonaTardosProofRecord{}, err
	}
	name := strings.TrimSpace(in.TopologyName)
	if name == "" {
		name = "spine-barahonatardos-610th"
	}
	preset := strings.TrimSpace(in.Preset)
	if preset == "" {
		preset = "clean_barahonatardos_optimal"
	}
	spec := barahonatardos.PresetBarahonaTardosSpec(preset, name)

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

	var rep *barahonatardos.BarahonaTardosReport
	hostVerified := false
	hostID := ""
	recPath := ""
	srvID := ""
	if targetSrv != nil {
		srvID = targetSrv.ServerID
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, *targetSrv); dErr == nil {
			var rpcResp agent.CertifyHostBarahonaTardosResp
			if invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostBarahonaTardos", agent.CertifyHostBarahonaTardosReq{Spec: spec}, &rpcResp, rpc.CallOptions{Version: agent.AgentContractV2}) == nil {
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
		rep, cErr = barahonatardos.CertifyBarahonaTardos(spec)
		if cErr != nil {
			return domain.BarahonaTardosProofRecord{}, cErr
		}
	}

	now := time.Now().UTC()
	recID := fmt.Sprintf("bt_%d", now.UnixNano())
	rec := domain.BarahonaTardosProofRecord{
		ProofID:                      recID,
		OrgID:                        org.OrgID,
		ServerID:                     srvID,
		PrimitiveOrdinal:             rep.PrimitiveOrdinal,
		TopologyName:                 name,
		Preset:                       preset,
		NodeCount:                    rep.NodeCount,
		ArcCount:                     rep.ArcCount,
		RequiredFlow:                 rep.RequiredFlow,
		DeliveredFlow:                rep.DeliveredFlow,
		InitialFeasibleCostUSD:       rep.InitialFeasibleCost,
		MinimumTotalCostUSD:          rep.MinimumTotalCost,
		WarnCostCapUSD:               rep.WarnCostCap,
		HardCostCapUSD:               rep.HardCostCap,
		ScalingPhasesRun:             rep.ScalingPhasesRun,
		DisjointPackingsExecuted:     rep.DisjointPackingsExecuted,
		NegativeCyclesCanceled:       rep.NegativeCyclesCanceled,
		CostMonotonicityVerified:     rep.CostMonotonicityVerified,
		PrimalConservationVerified:   rep.PrimalConservationVerified,
		DualComplementarySlacknessOK: rep.DualComplementarySlacknessOK,
		HostAgentVerified:            hostVerified,
		HostID:                       hostID,
		ReceiptPath:                  recPath,
		Verdict:                      rep.Verdict,
		GateBarahonaTardosSafe:       rep.GateBarahonaTardosSafe,
		Diagnostic:                   fmt.Sprintf("cost $%d -> $%d, packings=%d, cycles=%d, dual=%v", rep.InitialFeasibleCost, rep.MinimumTotalCost, rep.DisjointPackingsExecuted, rep.NegativeCyclesCanceled, rep.DualComplementarySlacknessOK),
		ProofDigestSHA256:            rep.ProofDigestSHA256,
		CertifiedBy:                  actor.Email,
		CertifiedAt:                  now,
	}
	raw, _ := json.Marshal(rec)
	_ = upsertRow(ctx, s.Core.DB, domain.TableBarahonaTardosProofs, rec.ProofID, map[string]string{
		"org_id":      org.OrgID,
		"server_id":   srvID,
		"record_json": string(raw),
	})
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "networking", name, "networking.barahonatardos.certify", "allow", rec.Verdict)
	return rec, nil
}

func (s *Service) ListOrgBarahonaTardosProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.BarahonaTardosProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "networking.barahonatardos.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BarahonaTardosProofRecord](ctx, s.Core.DB, domain.TableBarahonaTardosProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// 3. Main & Lorentz (1984) Divide-and-Conquer Maximal-Run Enumerator (611th)
// ============================================================================

type RunMainLorentzMaxInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

func (s *Service) RunOrgMainLorentzMaxScan(ctx context.Context, actor *domain.User, in RunMainLorentzMaxInput) (domain.MainLorentzMaxScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "observability.mainlorentzmax.scan")
	if err != nil {
		return domain.MainLorentzMaxScanRecord{}, err
	}
	name := strings.TrimSpace(in.ScannerName)
	if name == "" {
		name = "trace-mainlorentzmax-611th"
	}
	preset := strings.TrimSpace(in.Preset)
	if preset == "" {
		preset = "clean_mainlorentz_run_free"
	}
	rep, err := mainlorentzmax.ScanMainLorentzMax(mainlorentzmax.PresetMainLorentzMaxSpec(preset, name))
	if err != nil {
		return domain.MainLorentzMaxScanRecord{}, err
	}
	now := time.Now().UTC()
	recID := fmt.Sprintf("mlm_%d", now.UnixNano())
	rec := domain.MainLorentzMaxScanRecord{
		ScanID:                 recID,
		OrgID:                  org.OrgID,
		PrimitiveOrdinal:       rep.PrimitiveOrdinal,
		ScannerName:            name,
		Preset:                 preset,
		TraceCount:             rep.TraceCount,
		TotalSymbolsScanned:    rep.TotalSymbolsScanned,
		TotalZComparisons:      rep.TotalZComparisons,
		MaximalRunsFound:       rep.MaximalRunsFound,
		MaxRunExponent:         rep.MaxRunExponent,
		ZeroDuplicateVerified:  rep.ZeroDuplicateVerified,
		MaximalityInvariantOK:  rep.MaximalityInvariantOK,
		Verdict:                rep.Verdict,
		GateMainLorentzMaxSafe: rep.GateMainLorentzMaxSafe,
		Diagnostic:             fmt.Sprintf("symbols=%d, z_comps=%d, maximal_runs=%d (max_exp=%.2f)", rep.TotalSymbolsScanned, rep.TotalZComparisons, rep.MaximalRunsFound, rep.MaxRunExponent),
		ProofDigestSHA256:      rep.ScanDigestSHA256,
		ScannedBy:              actor.Email,
		ScannedAt:              now,
	}
	raw, _ := json.Marshal(rec)
	_ = upsertRow(ctx, s.Core.DB, domain.TableMainLorentzMaxScans, rec.ScanID, map[string]string{
		"org_id":      org.OrgID,
		"verdict":     rec.Verdict,
		"record_json": string(raw),
	})
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "observability", name, "observability.mainlorentzmax.scan", "allow", rec.Verdict)
	return rec, nil
}

func (s *Service) ListOrgMainLorentzMaxScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.MainLorentzMaxScanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "observability.mainlorentzmax.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.MainLorentzMaxScanRecord](ctx, s.Core.DB, domain.TableMainLorentzMaxScans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// 4. Drummond-Levin (1972) Rational Sequence Accelerator (612th · Schema v101)
// ============================================================================

type RunDrummondLevinInput struct {
	OrgID       string `json:"org_id"`
	PlannerName string `json:"planner_name"`
	Preset      string `json:"preset"`
}

func (s *Service) RunOrgDrummondLevinSolve(ctx context.Context, actor *domain.User, in RunDrummondLevinInput) (domain.DrummondLevinPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "billing.drummondlevin.solve")
	if err != nil {
		return domain.DrummondLevinPlanRecord{}, err
	}
	name := strings.TrimSpace(in.PlannerName)
	if name == "" {
		name = "finops-drummond-612th"
	}
	preset := strings.TrimSpace(in.Preset)
	if preset == "" {
		preset = "drummond_levin_equilibrium"
	}
	rep, err := drummondlevin.SolveDrummondLevin(drummondlevin.PresetDrummondLevinSpec(preset, name))
	if err != nil {
		return domain.DrummondLevinPlanRecord{}, err
	}
	now := time.Now().UTC()
	recID := fmt.Sprintf("drl_%d", now.UnixNano())
	rec := domain.DrummondLevinPlanRecord{
		PlanID:                  recID,
		OrgID:                   org.OrgID,
		PrimitiveOrdinal:        rep.PrimitiveOrdinal,
		SchemaV101Ready:         rep.SchemaV101Ready,
		PlannerName:             name,
		Preset:                  preset,
		TermCount:               rep.TermCount,
		TransformationOrder:     rep.TransformationOrder,
		RawLastPartialSumUSD:    rep.RawLastPartialSumUSD,
		AitkenDelta2EstimateUSD: rep.AitkenDelta2EstimateUSD,
		DrummondEstimateUSD:     rep.DrummondEstimateUSD,
		AbsoluteErrorUSD:        rep.AbsoluteErrorUSD,
		PrecisionGainOverRaw:    rep.PrecisionGainOverRaw,
		PolynomialKernelExactOK: rep.PolynomialKernelExactOK,
		WarnCapUSD:              rep.WarnCapUSD,
		HardCapUSD:              rep.HardCapUSD,
		Verdict:                 rep.Verdict,
		GateDrummondLevinSafe:   rep.GateDrummondLevinSafe,
		Diagnostic:              fmt.Sprintf("DL_%d=$%.2f (err=%.2e, gain=%.1ex, schema_v101=%v)", rep.TransformationOrder, rep.DrummondEstimateUSD, rep.AbsoluteErrorUSD, rep.PrecisionGainOverRaw, rep.SchemaV101Ready),
		ProofDigestSHA256:       rep.PlanDigestSHA256,
		SolvedBy:                actor.Email,
		SolvedAt:                now,
	}
	raw, _ := json.Marshal(rec)
	_ = upsertRow(ctx, s.Core.DB, domain.TableDrummondLevinPlans, rec.PlanID, map[string]string{
		"org_id":      org.OrgID,
		"verdict":     rec.Verdict,
		"record_json": string(raw),
	})
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "billing", name, "billing.drummondlevin.solve", "allow", rec.Verdict)
	return rec, nil
}

func (s *Service) ListOrgDrummondLevinPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.DrummondLevinPlanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "billing.drummondlevin.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.DrummondLevinPlanRecord](ctx, s.Core.DB, domain.TableDrummondLevinPlans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}

// ============================================================================
// Deliverable 2: Cross-Host Blue/Green Active-Standby Host Evacuation,
// Drain-Timeout Enforcement & Instant Failback
// ============================================================================

type ConfigureCrossHostBlueGreenInput struct {
	OrgID              string `json:"org_id"`
	PrimaryEnvID       string `json:"primary_env_id"`
	StandbyEnvID       string `json:"standby_env_id,omitempty"`
	StandbyTargetURL   string `json:"standby_target_url"`
	DrainTimeoutMS     int64  `json:"drain_timeout_ms"`
	ActiveSlot         string `json:"active_slot"` // "blue" | "green"
	HostHeaderOverride string `json:"host_header_override,omitempty"`
}

func (s *Service) ConfigureCrossHostBlueGreenPool(ctx context.Context, actor *domain.User, in ConfigureCrossHostBlueGreenInput) (domain.CrossHostBlueGreenEvacuationReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "environment.bluegreen.configure")
	if err != nil {
		return domain.CrossHostBlueGreenEvacuationReport{}, err
	}
	primEnv, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.PrimaryEnvID), org.OrgID)
	if err != nil {
		return domain.CrossHostBlueGreenEvacuationReport{}, ErrNotFound
	}
	primSrv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, primEnv.ServerID, org.OrgID)
	if err != nil || primSrv.State != domain.ServerOnline {
		return domain.CrossHostBlueGreenEvacuationReport{}, fmt.Errorf("%w: primary server %s must be online", ErrInvalidInput, primEnv.ServerID)
	}
	cli, err := s.dialServerAgent(ctx, org.OrgID, primSrv)
	if err != nil {
		return domain.CrossHostBlueGreenEvacuationReport{}, err
	}
	defer func() { _ = cli.Close() }()

	var resp agent.BlueGreenStandbyPoolResp
	if err := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "ConfigureBlueGreenStandbyPool", agent.ConfigureBlueGreenStandbyPoolReq{
		EnvID:              primEnv.EnvID,
		Domain:             primEnv.Domain,
		StandbyTargetURL:   strings.TrimSpace(in.StandbyTargetURL),
		DrainTimeoutMS:     in.DrainTimeoutMS,
		ActiveSlot:         strings.TrimSpace(in.ActiveSlot),
		HostHeaderOverride: strings.TrimSpace(in.HostHeaderOverride),
	}, &resp, rpc.CallOptions{
		Version:        agent.AgentContractV2,
		Idempotent:     true,
		IdempotencyKey: fmt.Sprintf("w97-bg-cfg:%s:%s:%d", primEnv.EnvID, in.ActiveSlot, time.Now().UnixNano()%100000),
	}); err != nil {
		return domain.CrossHostBlueGreenEvacuationReport{}, err
	}

	verdict := "BLUEGREEN_STANDBY_CONFIGURED"
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", primEnv.EnvID, "environment.bluegreen.configure", "allow",
		fmt.Sprintf("active=%s blue=%s green=%s drain_ms=%d", resp.ActiveSlot, resp.BlueBackendState, resp.GreenBackendState, resp.DrainTimeoutMS))

	return domain.CrossHostBlueGreenEvacuationReport{
		OrgID:             org.OrgID,
		PrimaryEnvID:      primEnv.EnvID,
		StandbyEnvID:      strings.TrimSpace(in.StandbyEnvID),
		PrimaryServerID:   primSrv.ServerID,
		StandbyTargetURL:  strings.TrimSpace(in.StandbyTargetURL),
		ActiveSlot:        resp.ActiveSlot,
		BlueBackendState:  resp.BlueBackendState,
		GreenBackendState: resp.GreenBackendState,
		DrainTimeoutMS:    resp.DrainTimeoutMS,
		EligibleBackends:  resp.EligibleBackends,
		DrainingBackends:  resp.DrainingBackends,
		Verdict:           verdict,
		UpdatedAt:         resp.UpdatedAt,
	}, nil
}

type SwitchCrossHostBlueGreenInput struct {
	OrgID        string `json:"org_id"`
	PrimaryEnvID string `json:"primary_env_id"`
	TargetSlot   string `json:"target_slot"` // "blue" | "green"
	Reason       string `json:"reason,omitempty"`
}

func (s *Service) SwitchCrossHostBlueGreenActiveHost(ctx context.Context, actor *domain.User, in SwitchCrossHostBlueGreenInput) (domain.CrossHostBlueGreenEvacuationReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "environment.bluegreen.switch")
	if err != nil {
		return domain.CrossHostBlueGreenEvacuationReport{}, err
	}
	primEnv, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.PrimaryEnvID), org.OrgID)
	if err != nil {
		return domain.CrossHostBlueGreenEvacuationReport{}, ErrNotFound
	}
	primSrv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, primEnv.ServerID, org.OrgID)
	if err != nil || primSrv.State != domain.ServerOnline {
		return domain.CrossHostBlueGreenEvacuationReport{}, fmt.Errorf("%w: primary server %s must be online", ErrInvalidInput, primEnv.ServerID)
	}
	cli, err := s.dialServerAgent(ctx, org.OrgID, primSrv)
	if err != nil {
		return domain.CrossHostBlueGreenEvacuationReport{}, err
	}
	defer func() { _ = cli.Close() }()

	var resp agent.BlueGreenStandbyPoolResp
	if err := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "SwitchBlueGreenActiveBackend", agent.SwitchBlueGreenActiveBackendReq{
		EnvID:      primEnv.EnvID,
		TargetSlot: strings.TrimSpace(in.TargetSlot),
	}, &resp, rpc.CallOptions{
		Version:        agent.AgentContractV2,
		Idempotent:     true,
		IdempotencyKey: fmt.Sprintf("w97-bg-sw:%s:%s:%d", primEnv.EnvID, in.TargetSlot, time.Now().UnixNano()%100000),
	}); err != nil {
		return domain.CrossHostBlueGreenEvacuationReport{}, err
	}

	verdict := "BLUEGREEN_EVACUATED_TO_GREEN"
	if resp.ActiveSlot == "blue" {
		verdict = "BLUEGREEN_FAILBACK_TO_BLUE"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", primEnv.EnvID, "environment.bluegreen.switch", "allow",
		fmt.Sprintf("%s (blue=%s green=%s)", verdict, resp.BlueBackendState, resp.GreenBackendState))

	return domain.CrossHostBlueGreenEvacuationReport{
		OrgID:             org.OrgID,
		PrimaryEnvID:      primEnv.EnvID,
		PrimaryServerID:   primSrv.ServerID,
		ActiveSlot:        resp.ActiveSlot,
		BlueBackendState:  resp.BlueBackendState,
		GreenBackendState: resp.GreenBackendState,
		EligibleBackends:  resp.EligibleBackends,
		DrainingBackends:  resp.DrainingBackends,
		Verdict:           verdict,
		UpdatedAt:         resp.UpdatedAt,
	}, nil
}

// ============================================================================
// Deliverable 3: Control-Plane `.rfdr` Snapshot KMS Wrapping-Key (KEK) Ring
// Overlap Rotation, Retired-KEK Fail-Closed & Clean-Room Schema v101 Restore
// ============================================================================

const snapshotKEKRingVaultPath = "platform/dr_kek_ring"

type persistedSnapshotKEKRing struct {
	ActiveKeyID        string   `json:"active_key_id"`
	ActivePassphrase   string   `json:"active_passphrase"`
	PreviousKeyID      string   `json:"previous_key_id,omitempty"`
	PreviousPassphrase string   `json:"previous_passphrase,omitempty"`
	RetiredKeyIDs      []string `json:"retired_key_ids,omitempty"`
}

func (s *Service) saveSnapshotKEKRing(ring persistedSnapshotKEKRing) error {
	raw, err := json.Marshal(ring)
	if err != nil {
		return err
	}
	return s.Vault.PutTenantSecret("platform", "platform", snapshotKEKRingVaultPath, map[string]string{
		"ring_json": string(raw),
	})
}

func (s *Service) loadSnapshotKEKRing() (persistedSnapshotKEKRing, error) {
	sec, err := s.Vault.GetTenantSecret("platform", "platform", snapshotKEKRingVaultPath)
	if err != nil || strings.TrimSpace(sec["ring_json"]) == "" {
		return persistedSnapshotKEKRing{}, fmt.Errorf("%w: snapshot KEK ring not initialized", ErrNotFound)
	}
	var ring persistedSnapshotKEKRing
	if err := json.Unmarshal([]byte(sec["ring_json"]), &ring); err != nil {
		return persistedSnapshotKEKRing{}, err
	}
	return ring, nil
}

// InitSnapshotKEKRing initializes the Platform Admin `.rfdr` snapshot KMS wrapping-key ring.
func (s *Service) InitSnapshotKEKRing(ctx context.Context, actor *domain.User, keyID, passphrase string) (domain.SnapshotKEKRingStatusReport, error) {
	if actor == nil || !actor.IsPlatformAdmin {
		return domain.SnapshotKEKRingStatusReport{}, fmt.Errorf("%w: platform administrator required", ErrInsufficientRole)
	}
	kid := strings.TrimSpace(keyID)
	if kid == "" {
		kid = "kek-v1"
	}
	if len(strings.TrimSpace(passphrase)) < 12 {
		return domain.SnapshotKEKRingStatusReport{}, fmt.Errorf("%w: KEK passphrase must be >= 12 chars", ErrInvalidInput)
	}
	ring := persistedSnapshotKEKRing{
		ActiveKeyID:      kid,
		ActivePassphrase: strings.TrimSpace(passphrase),
	}
	if err := s.saveSnapshotKEKRing(ring); err != nil {
		return domain.SnapshotKEKRingStatusReport{}, err
	}
	s.RecordAudit(ctx, "platform", actor.UserID, actor.Email, "platform", "dr_kek_ring", "platform.snapshot_kek.init", "allow", "initialized KEK "+kid)
	return domain.SnapshotKEKRingStatusReport{
		ActiveKeyID:   ring.ActiveKeyID,
		OverlapActive: false,
		Verdict:       "SNAPSHOT_KEK_INITIALIZED",
		UpdatedAt:     time.Now().UTC(),
	}, nil
}

// ExportControlPlaneSnapshotWithActiveKEK exports an encrypted `.rfdr` archive wrapped under ActiveKeyID.
func (s *Service) ExportControlPlaneSnapshotWithActiveKEK(ctx context.Context, actor *domain.User) ([]byte, domain.SnapshotKEKRingStatusReport, error) {
	if actor == nil || !actor.IsPlatformAdmin {
		return nil, domain.SnapshotKEKRingStatusReport{}, fmt.Errorf("%w: platform administrator required", ErrInsufficientRole)
	}
	ring, err := s.loadSnapshotKEKRing()
	if err != nil {
		return nil, domain.SnapshotKEKRingStatusReport{}, err
	}
	snapBytes, outerSHA, err := s.ExportControlPlaneSnapshot(ctx, actor, ring.ActivePassphrase)
	if err != nil {
		return nil, domain.SnapshotKEKRingStatusReport{}, err
	}
	_, verifyRep, err := s.VerifySnapshotAgainstKEKRing(ctx, actor, snapBytes)
	if err != nil {
		return nil, domain.SnapshotKEKRingStatusReport{}, err
	}
	verifyRep.OuterSHA256 = outerSHA
	verifyRep.Verdict = "SNAPSHOT_EXPORTED_UNDER_ACTIVE_KEK"
	return snapBytes, verifyRep, nil
}

// BeginSnapshotKEKOverlap promotes newKeyID to active while retaining the superseded KEK in overlap grace.
func (s *Service) BeginSnapshotKEKOverlap(ctx context.Context, actor *domain.User, newKeyID, newPassphrase string) (domain.SnapshotKEKRingStatusReport, error) {
	if actor == nil || !actor.IsPlatformAdmin {
		return domain.SnapshotKEKRingStatusReport{}, fmt.Errorf("%w: platform administrator required", ErrInsufficientRole)
	}
	ring, err := s.loadSnapshotKEKRing()
	if err != nil {
		return domain.SnapshotKEKRingStatusReport{}, err
	}
	nkid := strings.TrimSpace(newKeyID)
	npass := strings.TrimSpace(newPassphrase)
	if nkid == "" || nkid == ring.ActiveKeyID || slices.Contains(ring.RetiredKeyIDs, nkid) {
		return domain.SnapshotKEKRingStatusReport{}, fmt.Errorf("%w: new_key_id must be fresh and non-retired", ErrInvalidInput)
	}
	if len(npass) < 12 || npass == ring.ActivePassphrase {
		return domain.SnapshotKEKRingStatusReport{}, fmt.Errorf("%w: new KEK passphrase must be >= 12 chars and distinct", ErrInvalidInput)
	}
	if ring.PreviousKeyID != "" && !slices.Contains(ring.RetiredKeyIDs, ring.PreviousKeyID) {
		ring.RetiredKeyIDs = append(ring.RetiredKeyIDs, ring.PreviousKeyID)
	}
	ring.PreviousKeyID = ring.ActiveKeyID
	ring.PreviousPassphrase = ring.ActivePassphrase
	ring.ActiveKeyID = nkid
	ring.ActivePassphrase = npass

	if err := s.saveSnapshotKEKRing(ring); err != nil {
		return domain.SnapshotKEKRingStatusReport{}, err
	}
	s.RecordAudit(ctx, "platform", actor.UserID, actor.Email, "platform", "dr_kek_ring", "platform.snapshot_kek.rotate_begin", "allow",
		fmt.Sprintf("overlap active=%s previous=%s", ring.ActiveKeyID, ring.PreviousKeyID))
	return domain.SnapshotKEKRingStatusReport{
		ActiveKeyID:   ring.ActiveKeyID,
		PreviousKeyID: ring.PreviousKeyID,
		OverlapActive: true,
		RetiredKeyIDs: ring.RetiredKeyIDs,
		Verdict:       "SNAPSHOT_KEK_OVERLAP_ACTIVE",
		UpdatedAt:     time.Now().UTC(),
	}, nil
}

// RewrapSnapshotWithActiveKEK authenticates encryptedBytes under PreviousPassphrase and re-seals under ActivePassphrase
// without mutating the inner tar.gz digest.
func (s *Service) RewrapSnapshotWithActiveKEK(ctx context.Context, actor *domain.User, encryptedBytes []byte) ([]byte, domain.SnapshotKEKRingStatusReport, error) {
	if actor == nil || !actor.IsPlatformAdmin {
		return nil, domain.SnapshotKEKRingStatusReport{}, fmt.Errorf("%w: platform administrator required", ErrInsufficientRole)
	}
	ring, err := s.loadSnapshotKEKRing()
	if err != nil {
		return nil, domain.SnapshotKEKRingStatusReport{}, err
	}
	if ring.PreviousPassphrase == "" {
		return nil, domain.SnapshotKEKRingStatusReport{}, fmt.Errorf("%w: no previous KEK in overlap window to rewrap from", ErrInvalidInput)
	}
	rewrapped, rep, err := RewrapControlPlaneSnapshotPassphrase(encryptedBytes, ring.PreviousPassphrase, ring.ActivePassphrase)
	if err != nil {
		return nil, domain.SnapshotKEKRingStatusReport{}, err
	}
	s.RecordAudit(ctx, "platform", actor.UserID, actor.Email, "platform", "dr_kek_ring", "platform.snapshot_kek.rewrap", "allow",
		fmt.Sprintf("rewrapped %s -> %s (gen=%d schema=v%d)", ring.PreviousKeyID, ring.ActiveKeyID, rep.NewGeneration, rep.SchemaVersion))
	return rewrapped, domain.SnapshotKEKRingStatusReport{
		ActiveKeyID:          ring.ActiveKeyID,
		PreviousKeyID:        ring.PreviousKeyID,
		OverlapActive:        true,
		RetiredKeyIDs:        ring.RetiredKeyIDs,
		MatchedKeyID:         ring.ActiveKeyID,
		KeyGeneration:        rep.NewGeneration,
		SchemaVersion:        rep.SchemaVersion,
		InnerSHA256:          rep.InnerSHA256,
		InnerSHA256Preserved: rep.InnerSHA256Preserved,
		OuterSHA256:          rep.NewOuterSHA256,
		Verdict:              "SNAPSHOT_REWRAPPED_TO_ACTIVE_KEK",
		UpdatedAt:            time.Now().UTC(),
	}, nil
}

func tryDecryptSnapshotWithPass(encryptedBytes []byte, passphrase string) (drEnvelopeHeader, drSnapshotManifest, error) {
	if !bytes.HasPrefix(encryptedBytes, []byte(drSnapshotMagic)) {
		return drEnvelopeHeader{}, drSnapshotManifest{}, fmt.Errorf("%w: unrecognized snapshot header", ErrInvalidInput)
	}
	rest := encryptedBytes[len(drSnapshotMagic):]
	nlIdx := bytes.IndexByte(rest, '\n')
	if nlIdx <= 0 {
		return drEnvelopeHeader{}, drSnapshotManifest{}, fmt.Errorf("%w: malformed snapshot header", ErrInvalidInput)
	}
	hdrJSON := rest[:nlIdx]
	ciphertext := rest[nlIdx+1:]

	var hdr drEnvelopeHeader
	if err := json.Unmarshal(hdrJSON, &hdr); err != nil || hdr.Version != 1 {
		return drEnvelopeHeader{}, drSnapshotManifest{}, fmt.Errorf("%w: invalid snapshot header JSON", ErrInvalidInput)
	}
	salt, err1 := hex.DecodeString(hdr.SaltHex)
	nonce, err2 := hex.DecodeString(hdr.NonceHex)
	if err1 != nil || err2 != nil || len(salt) != 32 {
		return drEnvelopeHeader{}, drSnapshotManifest{}, fmt.Errorf("%w: invalid salt or nonce", ErrInvalidInput)
	}
	key32, err := deriveDRSnapshotKey(passphrase, salt)
	if err != nil {
		return drEnvelopeHeader{}, drSnapshotManifest{}, err
	}
	blk, err := aes.NewCipher(key32)
	if err != nil {
		return drEnvelopeHeader{}, drSnapshotManifest{}, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil || len(nonce) != gcm.NonceSize() {
		return drEnvelopeHeader{}, drSnapshotManifest{}, fmt.Errorf("%w: invalid nonce length", ErrInvalidInput)
	}
	aad := append([]byte(drSnapshotAAD+":"), hdrJSON...)
	innerTarGz, err := gcm.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return drEnvelopeHeader{}, drSnapshotManifest{}, ErrUnauthenticated
	}
	sum := sha256.Sum256(innerTarGz)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), hdr.InnerSHA256) {
		return drEnvelopeHeader{}, drSnapshotManifest{}, ErrUnauthenticated
	}
	tmpStage, err := os.MkdirTemp("", "rf-kek-verify-*")
	if err != nil {
		return drEnvelopeHeader{}, drSnapshotManifest{}, err
	}
	defer func() { _ = os.RemoveAll(tmpStage) }()
	if _, err := profiles.ExtractVerifiedTarGz(innerTarGz, hdr.InnerSHA256, tmpStage); err != nil {
		return drEnvelopeHeader{}, drSnapshotManifest{}, ErrUnauthenticated
	}
	var man drSnapshotManifest
	if raw, rErr := os.ReadFile(filepath.Join(tmpStage, "manifest.json")); rErr == nil {
		_ = json.Unmarshal(raw, &man)
	}
	return hdr, man, nil
}

// VerifySnapshotAgainstKEKRing authenticates encryptedBytes against ActiveKeyID (and PreviousKeyID if overlap is active).
// Any snapshot wrapped under a retired KEK or tampered ciphertext fails closed with ErrUnauthenticated.
func (s *Service) VerifySnapshotAgainstKEKRing(_ context.Context, actor *domain.User, encryptedBytes []byte) (string, domain.SnapshotKEKRingStatusReport, error) {
	if actor == nil || !actor.IsPlatformAdmin {
		return "", domain.SnapshotKEKRingStatusReport{}, fmt.Errorf("%w: platform administrator required", ErrInsufficientRole)
	}
	ring, err := s.loadSnapshotKEKRing()
	if err != nil {
		return "", domain.SnapshotKEKRingStatusReport{}, err
	}
	outerSum := sha256.Sum256(encryptedBytes)
	outerSHA := hex.EncodeToString(outerSum[:])

	type candidate struct {
		id, pass string
	}
	cands := []candidate{{ring.ActiveKeyID, ring.ActivePassphrase}}
	if ring.PreviousKeyID != "" && ring.PreviousPassphrase != "" {
		cands = append(cands, candidate{ring.PreviousKeyID, ring.PreviousPassphrase})
	}

	for _, c := range cands {
		if hdr, man, dErr := tryDecryptSnapshotWithPass(encryptedBytes, c.pass); dErr == nil {
			return c.pass, domain.SnapshotKEKRingStatusReport{
				ActiveKeyID:   ring.ActiveKeyID,
				PreviousKeyID: ring.PreviousKeyID,
				OverlapActive: ring.PreviousKeyID != "",
				RetiredKeyIDs: ring.RetiredKeyIDs,
				MatchedKeyID:  c.id,
				KeyGeneration: hdr.KeyGeneration,
				SchemaVersion: man.SchemaVersion,
				InnerSHA256:   hdr.InnerSHA256,
				OuterSHA256:   outerSHA,
				Verdict:       "SNAPSHOT_KEK_VERIFIED",
				UpdatedAt:     time.Now().UTC(),
			}, nil
		}
	}
	return "", domain.SnapshotKEKRingStatusReport{}, fmt.Errorf("%w: snapshot envelope rejected by KEK ring (retired wrapping key or tampered AEAD tag)", ErrUnauthenticated)
}

// FinalizeSnapshotKEKRotation retires PreviousKeyID fail-closed so only ActiveKeyID remains accepted.
func (s *Service) FinalizeSnapshotKEKRotation(ctx context.Context, actor *domain.User) (domain.SnapshotKEKRingStatusReport, error) {
	if actor == nil || !actor.IsPlatformAdmin {
		return domain.SnapshotKEKRingStatusReport{}, fmt.Errorf("%w: platform administrator required", ErrInsufficientRole)
	}
	ring, err := s.loadSnapshotKEKRing()
	if err != nil {
		return domain.SnapshotKEKRingStatusReport{}, err
	}
	if ring.PreviousKeyID != "" && !slices.Contains(ring.RetiredKeyIDs, ring.PreviousKeyID) {
		ring.RetiredKeyIDs = append(ring.RetiredKeyIDs, ring.PreviousKeyID)
	}
	retiredID := ring.PreviousKeyID
	ring.PreviousKeyID = ""
	ring.PreviousPassphrase = ""
	if err := s.saveSnapshotKEKRing(ring); err != nil {
		return domain.SnapshotKEKRingStatusReport{}, err
	}
	s.RecordAudit(ctx, "platform", actor.UserID, actor.Email, "platform", "dr_kek_ring", "platform.snapshot_kek.rotate_finalize", "allow",
		fmt.Sprintf("retired KEK %s; active=%s", retiredID, ring.ActiveKeyID))
	return domain.SnapshotKEKRingStatusReport{
		ActiveKeyID:   ring.ActiveKeyID,
		OverlapActive: false,
		RetiredKeyIDs: ring.RetiredKeyIDs,
		Verdict:       "SNAPSHOT_PREVIOUS_KEK_RETIRED",
		UpdatedAt:     time.Now().UTC(),
	}, nil
}

// RestoreSnapshotWithKEKRing verifies encryptedBytes against the KEK ring and restores into targetDataDir.
func (s *Service) RestoreSnapshotWithKEKRing(ctx context.Context, actor *domain.User, targetDataDir string, encryptedBytes []byte) (SnapshotRestoreReport, domain.SnapshotKEKRingStatusReport, error) {
	matchedPass, kekRep, err := s.VerifySnapshotAgainstKEKRing(ctx, actor, encryptedBytes)
	if err != nil {
		return SnapshotRestoreReport{}, domain.SnapshotKEKRingStatusReport{}, err
	}
	resRep, err := RestoreControlPlaneSnapshot(ctx, targetDataDir, encryptedBytes, matchedPass)
	if err != nil {
		return SnapshotRestoreReport{}, domain.SnapshotKEKRingStatusReport{}, err
	}
	kekRep.Verdict = "SNAPSHOT_RESTORED_VIA_KEK_RING"
	return resRep, kekRep, nil
}
