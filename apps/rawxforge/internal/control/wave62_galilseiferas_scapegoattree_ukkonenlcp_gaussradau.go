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
	"github.com/ericsonweah/rawgo/primitives/galilseiferas"
	"github.com/ericsonweah/rawgo/primitives/gaussradau"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/scapegoattree"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/ukkonenlcp"
)

// ============================================================================
// Pillar 1: Galil-Seiferas O(1)-Space String Decomposition (/servers + HostAgent)
// ============================================================================

// RunGalilSeiferasInput configures a Galil-Seiferas constant-space stream certification run.
type RunGalilSeiferasInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgGalilSeiferasCertify executes Galil-Seiferas certification co-verified on HostAgent.
func (s *Service) RunOrgGalilSeiferasCertify(ctx context.Context, actor *domain.User, in RunGalilSeiferasInput) (domain.GalilSeiferasProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "galilseiferas.certify")
	if err != nil {
		return domain.GalilSeiferasProofRecord{}, err
	}

	spec := galilseiferas.PresetGalilSeiferasSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	var rep *galilseiferas.GalilSeiferasReport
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
			var hResp agent.CertifyHostGalilSeiferasResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostGalilSeiferas", agent.CertifyHostGalilSeiferasReq{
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
		localRep, gErr := galilseiferas.CertifyGalilSeiferas(spec)
		if gErr != nil {
			return domain.GalilSeiferasProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, gErr)
		}
		rep = localRep
	}

	stats := make([]domain.GalilSeiferasRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		stats[i] = domain.GalilSeiferasRuleRecordItem{
			SigID:                rs.SigID,
			Pattern:              rs.Pattern,
			PatternLenM:          rs.PatternLenM,
			SplitOffsetS:         rs.SplitOffsetS,
			AuxScalarWords:       rs.AuxScalarWords,
			Severity:             rs.Severity,
			MatchesFound:         rs.MatchesFound,
			CharComparisons:      rs.CharComparisons,
			LinearBound5N:        rs.LinearBound5N,
			ClampedEfficiencyPct: rs.ClampedEfficiencyPct,
			ComparisonRatioXN:    rs.ComparisonRatioXN,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.GalilSeiferasProofRecord{
		ProofID:                  rep.ProofID + "_" + genID("gs")[3:9],
		OrgID:                    org.OrgID,
		ServerID:                 serverID,
		ScannerName:              rep.ScannerName,
		Preset:                   rep.Preset,
		SignaturesCount:          rep.SignaturesCount,
		StreamBytesN:             rep.StreamBytesN,
		TotalCharComparisons:     rep.TotalCharComparisons,
		LinearCeilingTotal:       rep.LinearCeilingTotal,
		MaxAuxScalarWords:        rep.MaxAuxScalarWords,
		TableBytesSavedVsKMP:     rep.TableBytesSavedVsKMP,
		TotalMatchesFound:        rep.TotalMatchesFound,
		PeriodicWarnMatches:      rep.PeriodicWarnMatches,
		CriticalBreachMatches:    rep.CriticalBreachMatches,
		WeightedRiskScore:        rep.WeightedRiskScore,
		RiskCap:                  rep.RiskCap,
		RiskUtilizationPct:       rep.RiskUtilizationPct,
		ClampedRiskRingPct:       rep.ClampedRiskRingPct,
		ConstantSpaceZeroAllocOK: rep.ConstantSpaceZeroAllocOK,
		FourPowerFreeSuffixOK:    rep.FourPowerFreeSuffixOK,
		NaiveOracleAgreementOK:   rep.NaiveOracleAgreementOK,
		AssuranceScorePct:        rep.AssuranceScorePct,
		HostAgentVerified:        hostVerified,
		Diagnostic:               rep.Diagnostic,
		RuleStats:                stats,
		Verdict:                  rep.Verdict,
		GateGalilSeiferasSafe:    rep.GateGalilSeiferasSafe,
		ProofDigestSHA256:        rep.ProofDigestSHA256,
		ProofHeadHex:             headHex,
		ProofTailHex:             tailHex,
		CertifiedBy:              actor.Email,
		CertifiedAt:              time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.GalilSeiferasProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableGalilSeiferasProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.GalilSeiferasProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateGalilSeiferasSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "galilseiferas", rec.ProofID, "galilseiferas.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgGalilSeiferasProofs lists Galil-Seiferas O(1)-space proofs newest-first.
func (s *Service) ListOrgGalilSeiferasProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.GalilSeiferasProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "galilseiferas.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.GalilSeiferasProofRecord](ctx, s.Core.DB, domain.TableGalilSeiferasProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2: Galperin-Rivest Alpha-Weight-Balanced Scapegoat Tree (/networking + HostAgent)
// ============================================================================

// RunScapegoatTreeInput configures a Galperin-Rivest Scapegoat Tree certification run.
type RunScapegoatTreeInput struct {
	OrgID     string `json:"org_id"`
	ServerID  string `json:"server_id,omitempty"`
	TableName string `json:"table_name"`
	Preset    string `json:"preset"`
}

// RunOrgScapegoatTreeCertify executes Scapegoat Tree certification co-verified on HostAgent.
func (s *Service) RunOrgScapegoatTreeCertify(ctx context.Context, actor *domain.User, in RunScapegoatTreeInput) (domain.ScapegoatTreeProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "scapegoattree.certify")
	if err != nil {
		return domain.ScapegoatTreeProofRecord{}, err
	}

	spec := scapegoattree.PresetScapegoatSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TableName))
	var rep *scapegoattree.ScapegoatReport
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
			var hResp agent.CertifyHostScapegoatTreeResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostScapegoatTree", agent.CertifyHostScapegoatTreeReq{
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
		localRep, sErr := scapegoattree.CertifyScapegoatTree(spec)
		if sErr != nil {
			return domain.ScapegoatTreeProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, sErr)
		}
		rep = localRep
	}

	nodes := make([]domain.ScapegoatNodeRecordItem, len(rep.TopNodes))
	for i, tn := range rep.TopNodes {
		nodes[i] = domain.ScapegoatNodeRecordItem{
			RouteKey:           tn.RouteKey,
			RouteLabel:         tn.RouteLabel,
			NodeDepth:          tn.NodeDepth,
			SubtreeSize:        tn.SubtreeSize,
			MaxChildShareRatio: tn.MaxChildShareRatio,
			ClampedBalancePct:  tn.ClampedBalancePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.ScapegoatTreeProofRecord{
		ProofID:                rep.ProofID + "_" + genID("sg")[3:9],
		OrgID:                  org.OrgID,
		ServerID:               serverID,
		TableName:              rep.TableName,
		Preset:                 rep.Preset,
		AlphaWeight:            rep.AlphaWeight,
		NodesCount:             rep.NodesCount,
		FinalTreeHeight:        rep.FinalTreeHeight,
		MaxAlphaHeightCeiling:  rep.MaxAlphaHeightCeiling,
		ScapegoatRebuildsCount: rep.ScapegoatRebuildsCount,
		TotalNodesRebuilt:      rep.TotalNodesRebuilt,
		MaxRebuiltNodesCap:     rep.MaxRebuiltNodesCap,
		AvgLookupComparisons:   rep.AvgLookupComparisons,
		RebuildUtilizationPct:  rep.RebuildUtilizationPct,
		ClampedRebuildRingPct:  rep.ClampedRebuildRingPct,
		ZeroPerNodeMetadataOK:  rep.ZeroPerNodeMetadataOK,
		AlphaHeightBoundOK:     rep.AlphaHeightBoundOK,
		SortedInorderExactOK:   rep.SortedInorderExactOK,
		AssuranceScorePct:      rep.AssuranceScorePct,
		HostAgentVerified:      hostVerified,
		Diagnostic:             rep.Diagnostic,
		TopNodes:               nodes,
		Verdict:                rep.Verdict,
		GateScapegoatSafe:      rep.GateScapegoatSafe,
		ProofDigestSHA256:      rep.ProofDigestSHA256,
		ProofHeadHex:           headHex,
		ProofTailHex:           tailHex,
		CertifiedBy:            actor.Email,
		CertifiedAt:            time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.ScapegoatTreeProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableScapegoatTreeProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.ScapegoatTreeProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateScapegoatSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "scapegoattree", rec.ProofID, "scapegoattree.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgScapegoatTreeProofs lists Galperin-Rivest Scapegoat Tree proofs newest-first.
func (s *Service) ListOrgScapegoatTreeProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.ScapegoatTreeProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "scapegoattree.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ScapegoatTreeProofRecord](ctx, s.Core.DB, domain.TableScapegoatTreeProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (470th Primitive!): Phi-PLCP + Ukkonen Suffix-Link Scanner (/observability)
// ============================================================================

// RunUkkonenLCPInput configures a Phi-PLCP + Ukkonen suffix-link telemetry repeat scan.
type RunUkkonenLCPInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgUkkonenLCPScan executes a Phi-PLCP + Ukkonen suffix-link telemetry repeat scan.
func (s *Service) RunOrgUkkonenLCPScan(ctx context.Context, actor *domain.User, in RunUkkonenLCPInput) (domain.UkkonenLCPScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "ukkonenlcp.scan")
	if err != nil {
		return domain.UkkonenLCPScanRecord{}, err
	}

	spec := ukkonenlcp.PresetUkkonenLCPSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := ukkonenlcp.ScanUkkonenLCP(spec)
	if err != nil {
		return domain.UkkonenLCPScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	fStats := make([]domain.UkkonenLCPFactorRecordItem, len(rep.FactorStats))
	for i, fs := range rep.FactorStats {
		fStats[i] = domain.UkkonenLCPFactorRecordItem{
			FactorID:          fs.FactorID,
			Pattern:           fs.Pattern,
			Severity:          fs.Severity,
			Occurrences:       fs.Occurrences,
			SuffixStateMaxLen: fs.SuffixStateMaxLen,
			SuffixLinkMinLen:  fs.SuffixLinkMinLen,
			MaxPLCPInSpan:     fs.MaxPLCPInSpan,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.UkkonenLCPScanRecord{
		ScanID:                   rep.ScanID + "_" + genID("uk")[3:9],
		OrgID:                    org.OrgID,
		ScannerName:              rep.ScannerName,
		Preset:                   rep.Preset,
		PayloadBytesN:            rep.PayloadBytesN,
		PhiPLCPComparisons:       rep.PhiPLCPComparisons,
		LinearBound2N:            rep.LinearBound2N,
		UkkonenStatesCount:       rep.UkkonenStatesCount,
		DistinctViaPLCP:          rep.DistinctViaPLCP,
		DistinctViaSuffixLinks:   rep.DistinctViaSuffixLinks,
		MaxPermutedLCP:           rep.MaxPermutedLCP,
		TotalFactorHits:          rep.TotalFactorHits,
		WarnFactorHits:           rep.WarnFactorHits,
		CriticalFactorHits:       rep.CriticalFactorHits,
		WeightedAnomalyScore:     rep.WeightedAnomalyScore,
		AnomalyScoreCap:          rep.AnomalyScoreCap,
		ScoreUtilizationPct:      rep.ScoreUtilizationPct,
		ClampedScoreRingPct:      rep.ClampedScoreRingPct,
		PhiPLCPLinearBoundOK:     rep.PhiPLCPLinearBoundOK,
		SuffixLinkConservationOK: rep.SuffixLinkConservationOK,
		DualAutomatonSAOracleOK:  rep.DualAutomatonSAOracleOK,
		HealthScorePct:           rep.HealthScorePct,
		Diagnostic:               rep.Diagnostic,
		FactorStats:              fStats,
		Verdict:                  rep.Verdict,
		GateUkkonenLCPSafe:       rep.GateUkkonenLCPSafe,
		ProofDigestSHA256:        rep.ProofDigestSHA256,
		ProofHeadHex:             headHex,
		ProofTailHex:             tailHex,
		ScannedBy:                actor.Email,
		ScannedAt:                time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.UkkonenLCPScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableUkkonenLCPScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.UkkonenLCPScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateUkkonenLCPSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "ukkonenlcp", rec.ScanID, "ukkonenlcp.scan", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgUkkonenLCPScans lists Phi-PLCP + Ukkonen suffix-link scans newest-first.
func (s *Service) ListOrgUkkonenLCPScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.UkkonenLCPScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "ukkonenlcp.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.UkkonenLCPScanRecord](ctx, s.Core.DB, domain.TableUkkonenLCPScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4: Left-Endpoint-Pinned Gauss-Radau R5/R3 Quadrature (/billing)
// ============================================================================

// RunGaussRadauInput configures a left-endpoint-pinned Gauss-Radau SLA settlement run.
type RunGaussRadauInput struct {
	OrgID          string `json:"org_id"`
	IntegratorName string `json:"integrator_name"`
	Preset         string `json:"preset"`
}

// RunOrgGaussRadauSolve executes composite left-endpoint-pinned Gauss-Radau SLA settlement.
func (s *Service) RunOrgGaussRadauSolve(ctx context.Context, actor *domain.User, in RunGaussRadauInput) (domain.GaussRadauPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "gaussradau.solve")
	if err != nil {
		return domain.GaussRadauPlanRecord{}, err
	}

	spec := gaussradau.PresetGaussRadauSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.IntegratorName))
	rep, err := gaussradau.SolveGaussRadau(spec)
	if err != nil {
		return domain.GaussRadauPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	pools := make([]domain.GaussRadauPoolRecordItem, len(rep.PoolResults))
	for i, pl := range rep.PoolResults {
		pools[i] = domain.GaussRadauPoolRecordItem{
			PoolName:             pl.PoolName,
			IntegratedUsageUnits: pl.IntegratedUsageUnits,
			SettledSpendUSD:      pl.SettledSpendUSD,
			PinnedInitialRateR0:  pl.PinnedInitialRateR0,
			EmbeddedR5R3EstErr:   pl.EmbeddedR5R3EstErr,
			AnalyticAbsError:     pl.AnalyticAbsError,
			PanelsAccepted:       pl.PanelsAccepted,
			SharedRadauEvals:     pl.SharedRadauEvals,
			ClampedSpendSharePct: pl.ClampedSpendSharePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.GaussRadauPlanRecord{
		PlanID:                    rep.PlanID + "_" + genID("gr")[3:9],
		OrgID:                     org.OrgID,
		IntegratorName:            rep.IntegratorName,
		Preset:                    rep.Preset,
		PoolsCount:                rep.PoolsCount,
		HorizonHoursT:             rep.HorizonHoursT,
		TotalPanelsAccepted:       rep.TotalPanelsAccepted,
		TotalSharedRadauEvals:     rep.TotalSharedRadauEvals,
		UnsharedSeparatePairEvals: rep.UnsharedSeparatePairEvals,
		TotalUniformRectEvals:     rep.TotalUniformRectEvals,
		SavedEvalsVsUniform:       rep.SavedEvalsVsUniform,
		TotalSettledSpendUSD:      rep.TotalSettledSpendUSD,
		WindowBudgetCapUSD:        rep.WindowBudgetCapUSD,
		MaxAnalyticAbsError:       rep.MaxAnalyticAbsError,
		SpendUtilizationPct:       rep.SpendUtilizationPct,
		ClampedSpendRingPct:       rep.ClampedSpendRingPct,
		Degree4And8ExactOK:        rep.Degree4And8ExactOK,
		LeftEndpointPinnedReuseOK: rep.LeftEndpointPinnedReuseOK,
		AnalyticExactAgreementOK:  rep.AnalyticExactAgreementOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		Diagnostic:                rep.Diagnostic,
		PoolResults:               pools,
		Verdict:                   rep.Verdict,
		GateGaussRadauSafe:        rep.GateGaussRadauSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		SolvedBy:                  actor.Email,
		SolvedAt:                  time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.GaussRadauPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableGaussRadauPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.GaussRadauPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateGaussRadauSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "gaussradau", rec.PlanID, "gaussradau.solve", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgGaussRadauPlans lists left-pinned Gauss-Radau SLA plans newest-first.
func (s *Service) ListOrgGaussRadauPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.GaussRadauPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "gaussradau.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.GaussRadauPlanRecord](ctx, s.Core.DB, domain.TableGaussRadauPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
