package control

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/primitives/apostolicobreslauer"
	"github.com/ericsonweah/rawgo/primitives/outofkilter"
	"github.com/ericsonweah/rawgo/primitives/overholtprocess"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/sbom"
	"github.com/ericsonweah/rawgo/primitives/wumanber"
)

// ============================================================================
// Pillar 1 (601st): Wu & Manber (1994) Block-Hash Multi-Pattern (/servers)
// ============================================================================

// RunWuManberInput configures a Wave 95 WuManber (601st) multi-pattern audit run.
type RunWuManberInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgWuManberCertify certifies host streams via Wu & Manber's (1994) block-hash
// multi-pattern matcher (601st) and co-verifies over HostAgent RPC when available.
func (s *Service) RunOrgWuManberCertify(
	ctx context.Context,
	actor *domain.User,
	in RunWuManberInput,
) (domain.WuManberProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "wumanber.certify")
	if err != nil {
		return domain.WuManberProofRecord{}, err
	}

	spec := wumanber.PresetWuManberSpec(in.Preset, in.ScannerName)
	rep, err := wumanber.CertifyWuManber(spec)
	if err != nil {
		return domain.WuManberProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	srv, hasSrv := s.pickOnlineTargetServer(ctx, org.OrgID, in.ServerID)
	hostVerified := false
	hostID := ""
	receiptPath := ""
	srvID := ""
	srvName := ""
	if hasSrv {
		srvID = srv.ServerID
		srvName = srv.Name
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, srv); dErr == nil {
			defer func() { _ = cli.Close() }()
			var rpcResp agent.CertifyHostWuManberResp
			if rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostWuManber",
				agent.CertifyHostWuManberReq{Spec: spec}, &rpcResp,
				rpc.CallOptions{Version: agent.AgentContractV2}); rErr == nil && rpcResp.Report.ProofDigestSHA256 == rep.ProofDigestSHA256 {
				hostVerified = true
				hostID = rpcResp.HostID
				receiptPath = rpcResp.ReceiptPath
			}
		}
	}

	items := make([]domain.WuManberStreamRecordItem, len(rep.StreamAudits))
	for i, a := range rep.StreamAudits {
		items[i] = domain.WuManberStreamRecordItem{
			StreamID:           a.StreamID,
			StreamBytes:        a.StreamBytes,
			MatchesFound:       a.MatchesFound,
			AdvisoryHits:       a.AdvisoryHits,
			CriticalHits:       a.CriticalHits,
			ByteInspections:    a.ByteInspections,
			ShiftSkips:         a.ShiftSkips,
			InspectionRatio:    a.InspectionRatio,
			NaiveOracleMatched: a.NaiveOracleMatched,
		}
	}

	ringPct := assuranceRingPctFromGate(rep.GateWuManberSafe, strings.Contains(rep.Verdict, "WARN"))
	now := time.Now().UTC()
	rec := domain.WuManberProofRecord{
		ProofID:                 genID("wmp"),
		OrgID:                   org.OrgID,
		ServerID:                srvID,
		ServerName:              srvName,
		PrimitiveOrdinal:        wumanber.PrimitiveOrdinal,
		ScannerName:             rep.ScannerName,
		Preset:                  rep.Preset,
		PatternCount:            rep.PatternCount,
		MinPatternLen:           rep.MinPatternLen,
		BlockSize:               rep.BlockSize,
		StreamCount:             rep.StreamCount,
		TotalStreamBytes:        rep.TotalStreamBytes,
		TotalByteInspections:    rep.TotalByteInspections,
		TotalShiftSkips:         rep.TotalShiftSkips,
		AverageInspectionRatio:  rep.AverageInspectionRatio,
		AdvisoryHits:            rep.AdvisoryHits,
		CriticalHits:            rep.CriticalHits,
		SublinearShiftVerified:  rep.SublinearShiftVerified,
		PrefixFilterVerified:    rep.PrefixFilterVerified,
		NaiveOracleMatched:      rep.NaiveOracleMatched,
		ClampedAssuranceRingPct: ringPct,
		HostAgentVerified:       hostVerified,
		HostID:                  hostID,
		ReceiptPath:             receiptPath,
		StreamAudits:            items,
		Verdict:                 rep.Verdict,
		GateWuManberSafe:        rep.GateWuManberSafe,
		Diagnostic:              rep.Diagnostic,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		CertifiedBy:             actor.Email,
		CertifiedAt:             now,
	}

	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableWuManberProofs, rec.ProofID, map[string]string{
		"org_id":      org.OrgID,
		"server_id":   srvID,
		"record_json": string(raw),
	}); err != nil {
		return domain.WuManberProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "server_security", rec.ProofID, "wumanber.certify", "allow",
		fmt.Sprintf("certified Wu-Manber multi-pattern block-hash (601st) %s: %s (host_agent=%v)", rec.ScannerName, rec.Verdict, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgWuManberProofs lists Wave 95 WuManber (601st) proofs newest-first.
func (s *Service) ListOrgWuManberProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.WuManberProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "wumanber.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.WuManberProofRecord](ctx, s.Core.DB, domain.TableWuManberProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (602nd): Minty-Fulkerson (1960/1961) Out-of-Kilter (/networking)
// ============================================================================

// RunOutOfKilterInput configures a Wave 95 OutOfKilter (602nd) circulation run.
type RunOutOfKilterInput struct {
	OrgID        string `json:"org_id"`
	ServerID     string `json:"server_id"`
	TopologyName string `json:"topology_name"`
	Preset       string `json:"preset"`
}

// RunOrgOutOfKilterCertify certifies multi-region backbone transit via Minty-Fulkerson's
// primal-dual Out-of-Kilter circulation solver (602nd) and co-verifies over HostAgent RPC.
func (s *Service) RunOrgOutOfKilterCertify(
	ctx context.Context,
	actor *domain.User,
	in RunOutOfKilterInput,
) (domain.OutOfKilterProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "outofkilter.certify")
	if err != nil {
		return domain.OutOfKilterProofRecord{}, err
	}

	spec := outofkilter.PresetOutOfKilterSpec(in.Preset, in.TopologyName)
	rep, err := outofkilter.CertifyOutOfKilter(spec)
	if err != nil {
		return domain.OutOfKilterProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	srv, hasSrv := s.pickOnlineTargetServer(ctx, org.OrgID, in.ServerID)
	hostVerified := false
	hostID := ""
	receiptPath := ""
	srvID := ""
	srvName := ""
	if hasSrv {
		srvID = srv.ServerID
		srvName = srv.Name
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, srv); dErr == nil {
			defer func() { _ = cli.Close() }()
			var rpcResp agent.CertifyHostOutOfKilterResp
			if rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostOutOfKilter",
				agent.CertifyHostOutOfKilterReq{Spec: spec}, &rpcResp,
				rpc.CallOptions{Version: agent.AgentContractV2}); rErr == nil && rpcResp.Report.ProofDigestSHA256 == rep.ProofDigestSHA256 {
				hostVerified = true
				hostID = rpcResp.HostID
				receiptPath = rpcResp.ReceiptPath
			}
		}
	}

	arcs := make([]domain.OutOfKilterArcRecordItem, len(rep.ArcAudits))
	for i, a := range rep.ArcAudits {
		arcs[i] = domain.OutOfKilterArcRecordItem{
			ArcID:         a.ArcID,
			From:          a.From,
			To:            a.To,
			Lower:         a.Lower,
			Upper:         a.Upper,
			Flow:          a.Flow,
			UnitCost:      a.UnitCost,
			ReducedCost:   a.ReducedCost,
			KilterNumber:  a.KilterNumber,
			InKilterState: a.InKilterState,
		}
	}

	ringPct := assuranceRingPctFromGate(rep.GateOutOfKilterSafe, strings.Contains(rep.Verdict, "WARN"))
	now := time.Now().UTC()
	rec := domain.OutOfKilterProofRecord{
		ProofID:                    genID("okp"),
		OrgID:                      org.OrgID,
		ServerID:                   srvID,
		ServerName:                 srvName,
		PrimitiveOrdinal:           outofkilter.PrimitiveOrdinal,
		TopologyName:               rep.TopologyName,
		Preset:                     rep.Preset,
		NodeCount:                  rep.NodeCount,
		ArcCount:                   rep.ArcCount,
		TotalSupplyGbps:            rep.TotalSupplyGbps,
		InitialTotalKilter:         rep.InitialTotalKilter,
		FinalTotalKilter:           rep.FinalTotalKilter,
		PrimalBreakthroughs:        rep.PrimalBreakthroughs,
		DualPotentialPivots:        rep.DualPotentialPivots,
		MinimumTotalCostUSD:        rep.MinimumTotalCostUSD,
		OracleTotalCostUSD:         rep.OracleTotalCostUSD,
		BudgetCapUSD:               rep.BudgetCapUSD,
		KilterMonotonicityVerified: rep.KilterMonotonicityVerified,
		AllArcsInKilterVerified:    rep.AllArcsInKilterVerified,
		FlowBoundsAndBalanceOK:     rep.FlowBoundsAndBalanceOK,
		SSPOracleMatched:           rep.SSPOracleMatched,
		ClampedAssuranceRingPct:    ringPct,
		HostAgentVerified:          hostVerified,
		HostID:                     hostID,
		ReceiptPath:                receiptPath,
		ArcAudits:                  arcs,
		Verdict:                    rep.Verdict,
		GateOutOfKilterSafe:        rep.GateOutOfKilterSafe,
		Diagnostic:                 rep.Diagnostic,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		CertifiedBy:                actor.Email,
		CertifiedAt:                now,
	}

	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableOutOfKilterProofs, rec.ProofID, map[string]string{
		"org_id":      org.OrgID,
		"server_id":   srvID,
		"record_json": string(raw),
	}); err != nil {
		return domain.OutOfKilterProofRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "network_topology", rec.ProofID, "outofkilter.certify", "allow",
		fmt.Sprintf("certified Minty-Fulkerson Out-of-Kilter circulation (602nd) %s: %s (host_agent=%v)", rec.TopologyName, rec.Verdict, rec.HostAgentVerified))
	return rec, nil
}

// ListOrgOutOfKilterProofs lists Wave 95 OutOfKilter (602nd) proofs newest-first.
func (s *Service) ListOrgOutOfKilterProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.OutOfKilterProofRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "outofkilter.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.OutOfKilterProofRecord](ctx, s.Core.DB, domain.TableOutOfKilterProofs, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (603rd): Apostolico & Breslauer (1996) Witness-Square (/observability)
// ============================================================================

// RunApostolicoBreslauerInput configures a Wave 95 ApostolicoBreslauer (603rd) scan.
type RunApostolicoBreslauerInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgApostolicoBreslauerScan executes Apostolico & Breslauer's (1996) witness-square scan (603rd).
func (s *Service) RunOrgApostolicoBreslauerScan(
	ctx context.Context,
	actor *domain.User,
	in RunApostolicoBreslauerInput,
) (domain.ApostolicoBreslauerScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "apostolicobreslauer.scan")
	if err != nil {
		return domain.ApostolicoBreslauerScanRecord{}, err
	}

	spec := apostolicobreslauer.PresetApostolicoBreslauerSpec(in.Preset, in.ScannerName)
	rep, err := apostolicobreslauer.ScanApostolicoBreslauer(spec)
	if err != nil {
		return domain.ApostolicoBreslauerScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	audits := make([]domain.ApostolicoBreslauerTraceRecordItem, len(rep.TraceAudits))
	for i, a := range rep.TraceAudits {
		audits[i] = domain.ApostolicoBreslauerTraceRecordItem{
			TraceID:           a.TraceID,
			ByteLen:           a.ByteLen,
			LCEQueries:        a.LCEQueries,
			WitnessBlocks:     a.WitnessBlocks,
			PrimitiveSquares:  a.PrimitiveSquares,
			SquareFree:        a.SquareFree,
			WitnessConsistent: a.WitnessConsistent,
			OracleMatched:     a.OracleMatched,
		}
	}

	ringPct := assuranceRingPctFromGate(rep.GateApostolicoBreslauerSafe, strings.Contains(rep.Verdict, "WARN"))
	now := time.Now().UTC()
	rec := domain.ApostolicoBreslauerScanRecord{
		ScanID:                      genID("abs"),
		OrgID:                       org.OrgID,
		PrimitiveOrdinal:            apostolicobreslauer.PrimitiveOrdinal,
		ScannerName:                 rep.ScannerName,
		Preset:                      rep.Preset,
		TraceCount:                  rep.TraceCount,
		SquareFreeTraces:            rep.SquareFreeTraces,
		TotalLCEQueries:             rep.TotalLCEQueries,
		TotalWitnessBlocks:          rep.TotalWitnessBlocks,
		TotalPrimitiveSquares:       rep.TotalPrimitiveSquares,
		WitnessDuelConsistentOK:     rep.WitnessDuelConsistentOK,
		ZeroDuplicateSquaresOK:      rep.ZeroDuplicateSquaresOK,
		BruteForceOracleMatched:     rep.BruteForceOracleMatched,
		ClampedAssuranceRingPct:     ringPct,
		TraceAudits:                 audits,
		Verdict:                     rep.Verdict,
		GateApostolicoBreslauerSafe: rep.GateApostolicoBreslauerSafe,
		Diagnostic:                  rep.Diagnostic,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		ScannedBy:                   actor.Email,
		ScannedAt:                   now,
	}

	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableApostolicoBreslauerScans, rec.ScanID, map[string]string{
		"org_id":      org.OrgID,
		"verdict":     rec.Verdict,
		"record_json": string(raw),
	}); err != nil {
		return domain.ApostolicoBreslauerScanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "observability_scan", rec.ScanID, "apostolicobreslauer.scan", "allow",
		fmt.Sprintf("scanned Apostolico-Breslauer witness-squares (603rd) %s: %s", rec.ScannerName, rec.Verdict))
	return rec, nil
}

// ListOrgApostolicoBreslauerScans lists Wave 95 ApostolicoBreslauer (603rd) scans newest-first.
func (s *Service) ListOrgApostolicoBreslauerScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.ApostolicoBreslauerScanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "apostolicobreslauer.list"); err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ApostolicoBreslauerScanRecord](ctx, s.Core.DB, domain.TableApostolicoBreslauerScans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (604th): Overholt (1965) Nonlinear V-Process (/billing)
// ============================================================================

// RunOverholtProcessInput configures a Wave 95 OverholtProcess (604th) FinOps run.
type RunOverholtProcessInput struct {
	OrgID       string `json:"org_id"`
	PlannerName string `json:"planner_name"`
	Preset      string `json:"preset"`
}

// RunOrgOverholtProcessSolve executes Overholt's (1965) nonlinear V-process FinOps planner (604th).
func (s *Service) RunOrgOverholtProcessSolve(
	ctx context.Context,
	actor *domain.User,
	in RunOverholtProcessInput,
) (domain.OverholtProcessPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "overholtprocess.solve")
	if err != nil {
		return domain.OverholtProcessPlanRecord{}, err
	}

	spec := overholtprocess.PresetOverholtProcessSpec(in.Preset, in.PlannerName)
	rep, err := overholtprocess.SolveOverholtProcess(spec)
	if err != nil {
		return domain.OverholtProcessPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	audits := make([]domain.OverholtProcessChannelRecordItem, len(rep.ChannelAudits))
	for i, a := range rep.ChannelAudits {
		audits[i] = domain.OverholtProcessChannelRecordItem{
			ChannelID:        a.ChannelID,
			Regime:           a.Regime,
			IteratesUsed:     a.IteratesUsed,
			HighestOrderK:    a.HighestOrderK,
			RawLastUSD:       a.RawLastUSD,
			AitkenOrder1USD:  a.AitkenOrder1USD,
			OverholtVUSD:     a.OverholtVUSD,
			TwoDimOracleUSD:  a.TwoDimOracleUSD,
			AnalyticExactUSD: a.AnalyticExactUSD,
			RawErrorUSD:      a.RawErrorUSD,
			AitkenErrorUSD:   a.AitkenErrorUSD,
			OverholtErrorUSD: a.OverholtErrorUSD,
			GainVsAitken:     a.GainVsAitken,
			OracleMatched:    a.OracleMatched,
		}
	}

	ringPct := assuranceRingPctFromGate(rep.GateOverholtProcessSafe, strings.Contains(rep.Verdict, "WARN"))
	now := time.Now().UTC()
	rec := domain.OverholtProcessPlanRecord{
		PlanID:                    genID("ovp"),
		OrgID:                     org.OrgID,
		PrimitiveOrdinal:          overholtprocess.PrimitiveOrdinal,
		PlannerName:               rep.PlannerName,
		Preset:                    rep.Preset,
		ChannelCount:              rep.ChannelCount,
		ProjectedRawLastUSD:       rep.ProjectedRawLastUSD,
		ProjectedOverholtLimitUSD: rep.ProjectedOverholtLimitUSD,
		WindowBudgetCapUSD:        rep.WindowBudgetCapUSD,
		MaxOverholtErrorUSD:       rep.MaxOverholtErrorUSD,
		MinGainVsAitken:           rep.MinGainVsAitken,
		HigherOrderKernelVerified: rep.HigherOrderKernelVerified,
		TwoDimTriangleOracleOK:    rep.TwoDimTriangleOracleOK,
		SubPicodollarPrecisionOK:  rep.SubPicodollarPrecisionOK,
		ClampedAssuranceRingPct:   ringPct,
		ChannelAudits:             audits,
		Verdict:                   rep.Verdict,
		GateOverholtProcessSafe:   rep.GateOverholtProcessSafe,
		Diagnostic:                rep.Diagnostic,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		SolvedBy:                  actor.Email,
		SolvedAt:                  now,
	}

	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableOverholtProcessPlans, rec.PlanID, map[string]string{
		"org_id":      org.OrgID,
		"verdict":     rec.Verdict,
		"record_json": string(raw),
	}); err != nil {
		return domain.OverholtProcessPlanRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "billing_finops", rec.PlanID, "overholtprocess.solve", "allow",
		fmt.Sprintf("solved Overholt V-process (604th) %s: %s", rec.PlannerName, rec.Verdict))
	return rec, nil
}

// ListOrgOverholtProcessPlans lists Wave 95 OverholtProcess (604th) plans newest-first.
func (s *Service) ListOrgOverholtProcessPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.OverholtProcessPlanRecord, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "overholtprocess.list") ; err != nil {
		return nil, err
	}
	items := queryByOrg[domain.OverholtProcessPlanRecord](ctx, s.Core.DB, domain.TableOverholtProcessPlans, strings.TrimSpace(orgID))
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}

// ============================================================================
// Deliverable 2: Multi-Host Google Maglev O(1) Consistent-Table Orchestration
// ============================================================================

// ConfigureMultiHostMaglevInput configures a multi-host BalanceMaglev pool on PrimaryEnvID's HostAgent.
type ConfigureMultiHostMaglevInput struct {
	OrgID              string                 `json:"org_id"`
	PrimaryEnvID       string                 `json:"primary_env_id"`
	MaglevTableSize    int                    `json:"maglev_table_size,omitempty"`
	HashKeyHeader      string                 `json:"hash_key_header,omitempty"`
	HashKeyCookie      string                 `json:"hash_key_cookie,omitempty"`
	HostHeaderOverride string                 `json:"host_header_override,omitempty"`
	Peers              []agent.MaglevPeerSpec `json:"peers,omitempty"`
}

// ConfigureMultiHostMaglevPool configures BalanceMaglev on PrimaryEnvID's HostAgent.
func (s *Service) ConfigureMultiHostMaglevPool(
	ctx context.Context,
	actor *domain.User,
	in ConfigureMultiHostMaglevInput,
) (agent.ConfigureMaglevPoolResp, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "proxy.maglev.configure")
	if err != nil {
		return agent.ConfigureMaglevPoolResp{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.PrimaryEnvID), org.OrgID)
	if err != nil {
		return agent.ConfigureMaglevPoolResp{}, err
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, env.ServerID, org.OrgID)
	if err != nil {
		return agent.ConfigureMaglevPoolResp{}, err
	}
	cli, err := s.dialServerAgent(ctx, org.OrgID, srv)
	if err != nil {
		return agent.ConfigureMaglevPoolResp{}, err
	}
	defer func() { _ = cli.Close() }()

	var resp agent.ConfigureMaglevPoolResp
	if err := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "ConfigureMaglevPool", agent.ConfigureMaglevPoolReq{
		EnvID:              env.EnvID,
		Domain:             env.Domain,
		MaglevTableSize:    in.MaglevTableSize,
		HashKeyHeader:      in.HashKeyHeader,
		HashKeyCookie:      in.HashKeyCookie,
		HostHeaderOverride: in.HostHeaderOverride,
		Peers:              in.Peers,
	}, &resp, rpc.CallOptions{
		Version:        agent.AgentContractV2,
		IdempotencyKey: fmt.Sprintf("maglev-%s-%d", env.EnvID, time.Now().UnixNano()),
	}); err != nil {
		return agent.ConfigureMaglevPoolResp{}, err
	}
	return resp, nil
}

// SetMultiHostMaglevBackendDrain transitions a named backend inside PrimaryEnvID's Maglev pool into/out of draining.
func (s *Service) SetMultiHostMaglevBackendDrain(
	ctx context.Context,
	actor *domain.User,
	orgID, primaryEnvID, backendID string,
	draining bool,
) (agent.GetMaglevPoolSnapshotResp, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleOperator, "proxy.maglev.drain")
	if err != nil {
		return agent.GetMaglevPoolSnapshotResp{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(primaryEnvID), org.OrgID)
	if err != nil {
		return agent.GetMaglevPoolSnapshotResp{}, err
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, env.ServerID, org.OrgID)
	if err != nil {
		return agent.GetMaglevPoolSnapshotResp{}, err
	}
	cli, err := s.dialServerAgent(ctx, org.OrgID, srv)
	if err != nil {
		return agent.GetMaglevPoolSnapshotResp{}, err
	}
	defer func() { _ = cli.Close() }()

	var resp agent.GetMaglevPoolSnapshotResp
	if err := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "SetMaglevBackendDrain", agent.SetMaglevBackendDrainReq{
		EnvID:     env.EnvID,
		BackendID: strings.TrimSpace(backendID),
		Draining:  draining,
	}, &resp, rpc.CallOptions{
		Version:        agent.AgentContractV2,
		IdempotencyKey: fmt.Sprintf("maglev-drain-%s-%s-%v-%d", env.EnvID, backendID, draining, time.Now().UnixNano()),
	}); err != nil {
		return agent.GetMaglevPoolSnapshotResp{}, err
	}
	return resp, nil
}

// InspectMultiHostMaglevPool fetches live BalanceMaglev pool state and request counters.
func (s *Service) InspectMultiHostMaglevPool(
	ctx context.Context,
	actor *domain.User,
	orgID, primaryEnvID string,
) (agent.GetMaglevPoolSnapshotResp, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "proxy.maglev.inspect")
	if err != nil {
		return agent.GetMaglevPoolSnapshotResp{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(primaryEnvID), org.OrgID)
	if err != nil {
		return agent.GetMaglevPoolSnapshotResp{}, err
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, env.ServerID, org.OrgID)
	if err != nil {
		return agent.GetMaglevPoolSnapshotResp{}, err
	}
	cli, err := s.dialServerAgent(ctx, org.OrgID, srv)
	if err != nil {
		return agent.GetMaglevPoolSnapshotResp{}, err
	}
	defer func() { _ = cli.Close() }()

	var resp agent.GetMaglevPoolSnapshotResp
	if err := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "GetMaglevPoolSnapshot", agent.GetMaglevPoolSnapshotReq{
		EnvID: env.EnvID,
	}, &resp, rpc.CallOptions{Version: agent.AgentContractV2}); err != nil {
		return agent.GetMaglevPoolSnapshotResp{}, err
	}
	return resp, nil
}

// ============================================================================
// Deliverable 3: Builder Ed25519 Trust Reconciliation & Pre-Unpack Supply-Chain Gate
// ============================================================================

// ReconcileOrgBuilderTrustRoots pushes the control plane's current [ActiveBuilderPub, OverlapPubs...]
// trust bundle to all online org HostAgents, healing any host that was unreachable or restarted during
// RotateBuilderAttestationSigningKey or RetirePreviousBuilderPublicKeys.
func (s *Service) ReconcileOrgBuilderTrustRoots(
	ctx context.Context,
	actor *domain.User,
	orgID string,
) (domain.BuilderSigningKeyRotationReport, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleAdmin, "security.reconcile_builder_trust_roots")
	if err != nil {
		return domain.BuilderSigningKeyRotationReport{}, err
	}

	trusted := s.TrustedBuilderPublicKeys()
	pubHexes := make([]string, 0, len(trusted))
	for _, pk := range trusted {
		pubHexes = append(pubHexes, hex.EncodeToString(pk))
	}
	syncedIDs := s.syncBuilderTrustRootsToOrgHosts(ctx, org.OrgID, pubHexes)

	activeHex := ""
	if len(pubHexes) > 0 {
		activeHex = pubHexes[0]
	}
	prevHex := ""
	if len(pubHexes) > 1 {
		prevHex = pubHexes[1]
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "organization", org.OrgID, "security.reconcile_builder_trust_roots", "allow",
		fmt.Sprintf("reconciled Builder Ed25519 trust bundle (%d keys) across %d online hosts", len(pubHexes), len(syncedIDs)))

	return domain.BuilderSigningKeyRotationReport{
		OrgID:                    org.OrgID,
		PreviousPublicKeyHex:     prevHex,
		ActivePublicKeyHex:       activeHex,
		TrustedOverlapPubKeysHex: pubHexes,
		OverlapGraceActive:       len(pubHexes) > 1,
		PreviousKeysRetired:      len(pubHexes) == 1,
		SyncedOnlineHostAgents:   len(syncedIDs),
		SyncedServerIDs:          syncedIDs,
		CompletedAt:              time.Now().UTC(),
	}, nil
}

// VerifyReleasePreUnpackInput configures a direct HostAgent StageAndVerify supply-chain admission check
// supporting signature, DSSE payload, third-party SBOM injection, and file-byte tamper vectors.
type VerifyReleasePreUnpackInput struct {
	OrgID                      string `json:"org_id"`
	EnvID                      string `json:"env_id"`
	ReleaseID                  string `json:"release_id"`
	CandidateStageID           string `json:"candidate_stage_id,omitempty"`
	RequireZeroThirdPartySBOM  bool   `json:"require_zero_third_party_sbom,omitempty"`
	TamperAttestationSignature bool   `json:"tamper_attestation_signature,omitempty"`
	TamperDSSEPayload          bool   `json:"tamper_dsse_payload,omitempty"`
	TamperThirdPartySBOM       bool   `json:"tamper_third_party_sbom,omitempty"`
	TamperArtifactFileBytes    bool   `json:"tamper_artifact_file_bytes,omitempty"`
}

// VerifySignedReleasePreUnpackGate dispatches StageAndVerify to the target Customer-Host Agent
// with optional supply-chain tamper vectors to prove pre-unpack fail-closed rejection on host.
func (s *Service) VerifySignedReleasePreUnpackGate(
	ctx context.Context,
	actor *domain.User,
	in VerifyReleasePreUnpackInput,
) (agent.StageAndVerifyResp, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "release.verify_pre_unpack_gate")
	if err != nil {
		return agent.StageAndVerifyResp{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.EnvID), org.OrgID)
	if err != nil {
		return agent.StageAndVerifyResp{}, ErrNotFound
	}
	rel, err := getScopedByID[domain.Release](ctx, s.Core.DB, domain.TableReleases, strings.TrimSpace(in.ReleaseID), org.OrgID)
	if err != nil {
		return agent.StageAndVerifyResp{}, ErrNotFound
	}
	art, err := getScopedByID[domain.Artifact](ctx, s.Core.DB, domain.TableArtifacts, rel.ArtifactID, org.OrgID)
	if err != nil {
		return agent.StageAndVerifyResp{}, ErrNotFound
	}
	attRec, err := getScopedByID[domain.ReleaseAttestationRecord](ctx, s.Core.DB, domain.TableReleaseAttestations, rel.ReleaseID, org.OrgID)
	if err != nil {
		return agent.StageAndVerifyResp{}, ErrNotFound
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, env.ServerID, org.OrgID)
	if err != nil {
		return agent.StageAndVerifyResp{}, ErrNotFound
	}

	files, err := readTarGzFilesMap(art.ArchivePath)
	if err != nil {
		return agent.StageAndVerifyResp{}, fmt.Errorf("read artifact archive %s: %w", art.ArtifactID, err)
	}
	if in.TamperArtifactFileBytes {
		files[".tampered_unverified_payload"] = []byte("MITM_UNATTESTED_PAYLOAD_BYTES")
	}

	var dsseEnv sbom.DSSEEnvelope
	var sbomInv sbom.Inventory
	_ = json.Unmarshal([]byte(attRec.DSSEEnvelopeJSON), &dsseEnv)
	_ = json.Unmarshal([]byte(attRec.InventoryJSON), &sbomInv)

	att := art.Attestation
	if in.TamperAttestationSignature && len(att.SignatureHex) >= 4 {
		flip := "00"
		if strings.HasPrefix(att.SignatureHex, "00") {
			flip = "ff"
		}
		att.SignatureHex = flip + att.SignatureHex[2:]
	}
	if in.TamperDSSEPayload && len(dsseEnv.Payload) >= 4 {
		dsseEnv.Payload = "AAAA" + dsseEnv.Payload[4:]
	}
	if in.TamperThirdPartySBOM {
		sbomInv.Components = append(append([]sbom.Component(nil), sbomInv.Components...), sbom.Component{
			ID:                 "rogue-3p-backdoor",
			Name:               "github.com/rogue-vendor/backdoor",
			Version:            "v9.9.9",
			Kind:               sbom.KindGoModule,
			ZeroThirdPartyDeps: false,
		})
	}

	stageRelID := strings.TrimSpace(in.CandidateStageID)
	if stageRelID == "" {
		stageRelID = fmt.Sprintf("%s-preunpack-%d", rel.ReleaseID, time.Now().UnixNano()%100000)
	}
	mergedEnv, activeSecretKeys := s.assembleRuntimeEnvAndSecrets(ctx, org.OrgID, env)
	mergedEnv["RELEASE_VERSION"] = fmt.Sprintf("v%d.0.0", rel.VersionNumber)

	cli, err := s.dialServerAgent(ctx, org.OrgID, srv)
	if err != nil {
		return agent.StageAndVerifyResp{}, err
	}
	defer func() { _ = cli.Close() }()

	reqZero3P := env.RequireZeroThirdPartySBOM || in.RequireZeroThirdPartySBOM
	var stageResp agent.StageAndVerifyResp
	callErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "StageAndVerify", agent.StageAndVerifyReq{
		EnvID:                     env.EnvID,
		Domain:                    env.Domain,
		ReleaseID:                 stageRelID,
		Epoch:                     s.nextEpoch(),
		ManifestDigest:            art.ManifestDigest,
		Files:                     files,
		ImageConfig:               art.ImageConfig,
		Annotations:               art.Annotations,
		Profile:                   art.ProfileSnapshot,
		Attestation:               att,
		SLSAEnvelope:              &dsseEnv,
		SBOMInventory:             &sbomInv,
		RequireSignedSBOM:         true,
		RequireZeroThirdPartySBOM: reqZero3P,
		EnvVars:                   mergedEnv,
		SecretKeys:                activeSecretKeys,
		ResourceBounds:            env.ResourceBounds,
		AllowRoot:                 env.AllowRootFixture,
		RuntimeUser:               strings.TrimSpace(env.RuntimeUser),
	}, &stageResp, rpc.CallOptions{
		Version:        agent.AgentContractV2,
		Idempotent:     true,
		IdempotencyKey: "preunpack-gate:" + stageRelID,
	})
	return stageResp, callErr
}
