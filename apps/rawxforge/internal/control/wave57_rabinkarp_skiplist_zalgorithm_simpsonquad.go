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
	"github.com/ericsonweah/rawgo/primitives/rabinkarp"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/simpsonquad"
	"github.com/ericsonweah/rawgo/primitives/skiplist"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/zalgorithm"
)

// ============================================================================
// Pillar 1: Karp-Rabin Modular Rolling-Hash & Las Vegas Certifier (/servers + HostAgent)
// ============================================================================

// RunRabinKarpInput configures a Karp-Rabin modular rolling-hash certification run.
type RunRabinKarpInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgRabinKarpCertify executes Karp-Rabin rolling-hash certification co-verified on HostAgent.
func (s *Service) RunOrgRabinKarpCertify(ctx context.Context, actor *domain.User, in RunRabinKarpInput) (domain.RabinKarpProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "rabinkarp.certify")
	if err != nil {
		return domain.RabinKarpProofRecord{}, err
	}

	spec := rabinkarp.PresetRabinKarpSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	var rep *rabinkarp.RabinKarpReport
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
			var hResp agent.CertifyHostRabinKarpResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostRabinKarp", agent.CertifyHostRabinKarpReq{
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
		localRep, rErr := rabinkarp.CertifyRabinKarp(spec)
		if rErr != nil {
			return domain.RabinKarpProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, rErr)
		}
		rep = localRep
	}

	matches := make([]domain.RabinKarpHitRecordItem, len(rep.Matches))
	for i, m := range rep.Matches {
		matches[i] = domain.RabinKarpHitRecordItem{
			HitIndex:         m.HitIndex,
			SigID:            m.SigID,
			Pattern:          m.Pattern,
			Severity:         m.Severity,
			StartByteOffset:  m.StartByteOffset,
			EndByteOffset:    m.EndByteOffset,
			FingerprintHex61: m.FingerprintHex61,
			ClampedOffsetPct: m.ClampedOffsetPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.RabinKarpProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("rk")[3:9],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		ScannerName:               rep.ScannerName,
		Preset:                    rep.Preset,
		SignaturesCount:           rep.SignaturesCount,
		StreamBytesN:              rep.StreamBytesN,
		RollingWindowUpdates:      rep.RollingWindowUpdates,
		Mersenne61SpuriousHits:    rep.Mersenne61SpuriousHits,
		AuditMod997SpuriousHits:   rep.AuditMod997SpuriousHits,
		LasVegasExactChecks:       rep.LasVegasExactChecks,
		TotalVerifiedMatches:      rep.TotalVerifiedMatches,
		SuspiciousDriftMatches:    rep.SuspiciousDriftMatches,
		CriticalTamperMatches:     rep.CriticalTamperMatches,
		WeightedRiskScore:         rep.WeightedRiskScore,
		RiskCap:                   rep.RiskCap,
		RiskUtilizationPct:        rep.RiskUtilizationPct,
		ClampedRiskRingPct:        rep.ClampedRiskRingPct,
		RollingHornerExactOK:      rep.RollingHornerExactOK,
		LasVegasOracleAgreementOK: rep.LasVegasOracleAgreementOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		Matches:                   matches,
		Verdict:                   rep.Verdict,
		GateRabinKarpSafe:         rep.GateRabinKarpSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		CertifiedBy:               actor.Email,
		CertifiedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.RabinKarpProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableRabinKarpProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.RabinKarpProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateRabinKarpSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "rabinkarp", rec.ProofID, "rabinkarp.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgRabinKarpProofs lists Karp-Rabin modular rolling-hash proofs newest-first.
func (s *Service) ListOrgRabinKarpProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.RabinKarpProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "rabinkarp.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.RabinKarpProofRecord](ctx, s.Core.DB, domain.TableRabinKarpProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2: Pugh Probabilistic Multi-Level SkipList (/networking + HostAgent)
// ============================================================================

// RunSkipListInput configures a Pugh SkipList express-lane certification run.
type RunSkipListInput struct {
	OrgID     string `json:"org_id"`
	ServerID  string `json:"server_id,omitempty"`
	TableName string `json:"table_name"`
	Preset    string `json:"preset"`
}

// RunOrgSkipListCertify executes Pugh SkipList certification co-verified on HostAgent.
func (s *Service) RunOrgSkipListCertify(ctx context.Context, actor *domain.User, in RunSkipListInput) (domain.SkipListProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "skiplist.certify")
	if err != nil {
		return domain.SkipListProofRecord{}, err
	}

	spec := skiplist.PresetSkipListSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TableName))
	var rep *skiplist.SkipListReport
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
			var hResp agent.CertifyHostSkipListResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostSkipList", agent.CertifyHostSkipListReq{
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
		localRep, sErr := skiplist.CertifySkipList(spec)
		if sErr != nil {
			return domain.SkipListProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, sErr)
		}
		rep = localRep
	}

	nodes := make([]domain.SkipListNodeRecordItem, len(rep.ExpressNodes))
	for i, nd := range rep.ExpressNodes {
		nodes[i] = domain.SkipListNodeRecordItem{
			RouteKey:          nd.RouteKey,
			RouteLabel:        nd.RouteLabel,
			TowerLevel:        nd.TowerLevel,
			ExpressLookupHops: nd.ExpressLookupHops,
			ClampedTowerPct:   nd.ClampedTowerPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.SkipListProofRecord{
		ProofID:                rep.ProofID + "_" + genID("sk")[3:9],
		OrgID:                  org.OrgID,
		ServerID:               serverID,
		TableName:              rep.TableName,
		Preset:                 rep.Preset,
		NodesCount:             rep.NodesCount,
		ActiveTopLevel:         rep.ActiveTopLevel,
		TotalForwardPointers:   rep.TotalForwardPointers,
		AvgExpressHops:         rep.AvgExpressHops,
		AvgLevel0LinearHops:    rep.AvgLevel0LinearHops,
		MaxAvgHopsCap:          rep.MaxAvgHopsCap,
		HopUtilizationPct:      rep.HopUtilizationPct,
		ClampedHopRingPct:      rep.ClampedHopRingPct,
		TowerSubsetSortedOK:    rep.TowerSubsetSortedOK,
		ExpressSpeedupVerified: rep.ExpressSpeedupVerified,
		ExactLookupAgreementOK: rep.ExactLookupAgreementOK,
		AssuranceScorePct:      rep.AssuranceScorePct,
		HostAgentVerified:      hostVerified,
		Diagnostic:             rep.Diagnostic,
		ExpressNodes:           nodes,
		Verdict:                rep.Verdict,
		GateSkipListSafe:       rep.GateSkipListSafe,
		ProofDigestSHA256:      rep.ProofDigestSHA256,
		ProofHeadHex:           headHex,
		ProofTailHex:           tailHex,
		CertifiedBy:            actor.Email,
		CertifiedAt:            time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.SkipListProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSkipListProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.SkipListProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateSkipListSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "skiplist", rec.ProofID, "skiplist.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgSkipListProofs lists Pugh SkipList proofs newest-first.
func (s *Service) ListOrgSkipListProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.SkipListProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "skiplist.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.SkipListProofRecord](ctx, s.Core.DB, domain.TableSkipListProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3: Gusfield Linear-Time Z-Box [L,R] Motif Scanner [450th] (/observability)
// ============================================================================

// RunZAlgorithmInput configures a Gusfield Z-Box motif scan.
type RunZAlgorithmInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgZAlgorithmScan executes Gusfield's O(N+M) Z-Box telemetry motif scan.
func (s *Service) RunOrgZAlgorithmScan(ctx context.Context, actor *domain.User, in RunZAlgorithmInput) (domain.ZAlgorithmScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "zalgorithm.scan")
	if err != nil {
		return domain.ZAlgorithmScanRecord{}, err
	}

	spec := zalgorithm.PresetZAlgorithmSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := zalgorithm.ScanZAlgorithm(spec)
	if err != nil {
		return domain.ZAlgorithmScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	stats := make([]domain.ZMotifStatRecordItem, len(rep.MotifStats))
	for i, ms := range rep.MotifStats {
		stats[i] = domain.ZMotifStatRecordItem{
			MotifID:            ms.MotifID,
			Pattern:            ms.Pattern,
			Severity:           ms.Severity,
			Occurrences:        ms.Occurrences,
			ZBoxReuses:         ms.ZBoxReuses,
			ExplicitComps:      ms.ExplicitComps,
			CompsPerConcatByte: ms.CompsPerConcatByte,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.ZAlgorithmScanRecord{
		ScanID:                  rep.ScanID + "_" + genID("za")[3:9],
		OrgID:                   org.OrgID,
		ScannerName:             rep.ScannerName,
		Preset:                  rep.Preset,
		MotifsCount:             rep.MotifsCount,
		PayloadBytesN:           rep.PayloadBytesN,
		TotalZBoxReuses:         rep.TotalZBoxReuses,
		TotalExplicitComps:      rep.TotalExplicitComps,
		MaxCompsPerConcatByte:   rep.MaxCompsPerConcatByte,
		TotalOccurrences:        rep.TotalOccurrences,
		WarnMotifsFound:         rep.WarnMotifsFound,
		CriticalMotifsFound:     rep.CriticalMotifsFound,
		WeightedMotifScore:      rep.WeightedMotifScore,
		MotifScoreCap:           rep.MotifScoreCap,
		ScoreUtilizationPct:     rep.ScoreUtilizationPct,
		ClampedScoreRingPct:     rep.ClampedScoreRingPct,
		ZArrayExactVerified:     rep.ZArrayExactVerified,
		LinearTwoNCompsVerified: rep.LinearTwoNCompsVerified,
		NaiveMotifAgreementOK:   rep.NaiveMotifAgreementOK,
		HealthScorePct:          rep.HealthScorePct,
		Diagnostic:              rep.Diagnostic,
		MotifStats:              stats,
		Verdict:                 rep.Verdict,
		GateZAlgorithmSafe:      rep.GateZAlgorithmSafe,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		ProofHeadHex:            headHex,
		ProofTailHex:            tailHex,
		ScannedBy:               actor.Email,
		ScannedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.ZAlgorithmScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableZAlgorithmScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.ZAlgorithmScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateZAlgorithmSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "zalgorithm", rec.ScanID, "zalgorithm.scan", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgZAlgorithmScans lists Gusfield Z-Box motif scans newest-first.
func (s *Service) ListOrgZAlgorithmScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.ZAlgorithmScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "zalgorithm.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ZAlgorithmScanRecord](ctx, s.Core.DB, domain.TableZAlgorithmScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4: Lyness Adaptive Simpson Burst-Tariff Integrator (/billing)
// ============================================================================

// RunSimpsonQuadInput configures a Lyness Adaptive Simpson SLA integration run.
type RunSimpsonQuadInput struct {
	OrgID          string `json:"org_id"`
	IntegratorName string `json:"integrator_name"`
	Preset         string `json:"preset"`
}

// RunOrgSimpsonQuadSolve executes Lyness Adaptive Simpson SLA settlement.
func (s *Service) RunOrgSimpsonQuadSolve(ctx context.Context, actor *domain.User, in RunSimpsonQuadInput) (domain.SimpsonQuadPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "simpsonquad.solve")
	if err != nil {
		return domain.SimpsonQuadPlanRecord{}, err
	}

	spec := simpsonquad.PresetSimpsonQuadSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.IntegratorName))
	rep, err := simpsonquad.SolveSimpsonQuad(spec)
	if err != nil {
		return domain.SimpsonQuadPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	pools := make([]domain.SimpsonPoolRecordItem, len(rep.PoolResults))
	for i, pl := range rep.PoolResults {
		pools[i] = domain.SimpsonPoolRecordItem{
			PoolName:             pl.PoolName,
			IntegratedUsageUnits: pl.IntegratedUsageUnits,
			SettledSpendUSD:      pl.SettledSpendUSD,
			AnalyticAbsError:     pl.AnalyticAbsError,
			SubintervalsAccepted: pl.SubintervalsAccepted,
			MaxDepthUsed:         pl.MaxDepthUsed,
			AdaptiveFuncEvals:    pl.AdaptiveFuncEvals,
			UniformSimpsonEvals:  pl.UniformSimpsonEvals,
			ClampedSpendSharePct: pl.ClampedSpendSharePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.SimpsonQuadPlanRecord{
		PlanID:                   rep.PlanID + "_" + genID("sq")[3:9],
		OrgID:                    org.OrgID,
		IntegratorName:           rep.IntegratorName,
		Preset:                   rep.Preset,
		PoolsCount:               rep.PoolsCount,
		HorizonHoursT:            rep.HorizonHoursT,
		TotalAdaptiveEvals:       rep.TotalAdaptiveEvals,
		TotalUniformSimpsonEvals: rep.TotalUniformSimpsonEvals,
		SavedEvalsVsUniform:      rep.SavedEvalsVsUniform,
		TotalLeafSubintervals:    rep.TotalLeafSubintervals,
		MaxAdaptiveDepthReached:  rep.MaxAdaptiveDepthReached,
		TotalSettledSpendUSD:     rep.TotalSettledSpendUSD,
		WindowBudgetCapUSD:       rep.WindowBudgetCapUSD,
		MaxAnalyticAbsError:      rep.MaxAnalyticAbsError,
		SpendUtilizationPct:      rep.SpendUtilizationPct,
		ClampedSpendRingPct:      rep.ClampedSpendRingPct,
		AnalyticLorentzExactOK:   rep.AnalyticLorentzExactOK,
		AdaptiveMeshGainVerified: rep.AdaptiveMeshGainVerified,
		AssuranceScorePct:        rep.AssuranceScorePct,
		Diagnostic:               rep.Diagnostic,
		PoolResults:              pools,
		Verdict:                  rep.Verdict,
		GateSimpsonSafe:          rep.GateSimpsonSafe,
		ProofDigestSHA256:        rep.ProofDigestSHA256,
		ProofHeadHex:             headHex,
		ProofTailHex:             tailHex,
		SolvedBy:                 actor.Email,
		SolvedAt:                 time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.SimpsonQuadPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSimpsonQuadPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.SimpsonQuadPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateSimpsonSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "simpsonquad", rec.PlanID, "simpsonquad.solve", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgSimpsonQuadPlans lists Lyness Adaptive Simpson settlement plans newest-first.
func (s *Service) ListOrgSimpsonQuadPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.SimpsonQuadPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "simpsonquad.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.SimpsonQuadPlanRecord](ctx, s.Core.DB, domain.TableSimpsonQuadPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
