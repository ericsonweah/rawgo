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
	"github.com/ericsonweah/rawgo/primitives/ahocorasick"
	"github.com/ericsonweah/rawgo/primitives/aitken"
	"github.com/ericsonweah/rawgo/primitives/gcr"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/splaytree"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: Aho-Corasick O(N+M+Z) Failure-Link Automaton Certifier (/servers + HostAgent)
// ============================================================================

// RunAhoCorasickInput configures an Aho-Corasick multi-pattern stream certification run.
type RunAhoCorasickInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgAhoCorasickCertify executes Aho-Corasick failure-link stream scanning co-verified on HostAgent.
func (s *Service) RunOrgAhoCorasickCertify(ctx context.Context, actor *domain.User, in RunAhoCorasickInput) (domain.AhoCorasickProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "ahocorasick.certify")
	if err != nil {
		return domain.AhoCorasickProofRecord{}, err
	}

	spec := ahocorasick.PresetAhoCorasickSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	var rep *ahocorasick.AhoCorasickReport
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
			var hResp agent.CertifyHostAhoCorasickResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostAhoCorasick", agent.CertifyHostAhoCorasickReq{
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
		localRep, aErr := ahocorasick.CertifyAhoCorasick(spec)
		if aErr != nil {
			return domain.AhoCorasickProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, aErr)
		}
		rep = localRep
	}

	matches := make([]domain.AhoCorasickMatchRecordItem, len(rep.Matches))
	for i, m := range rep.Matches {
		matches[i] = domain.AhoCorasickMatchRecordItem{
			HitIndex:          m.HitIndex,
			PatternID:         m.PatternID,
			Pattern:           m.Pattern,
			Severity:          m.Severity,
			StartByteOffset:   m.StartByteOffset,
			EndByteOffset:     m.EndByteOffset,
			ViaDictSuffixLink: m.ViaDictSuffixLink,
			ClampedOffsetPct:  m.ClampedOffsetPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.AhoCorasickProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("ac")[3:9],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		ScannerName:               rep.ScannerName,
		Preset:                    rep.Preset,
		PatternsCount:             rep.PatternsCount,
		TotalPatternBytesM:        rep.TotalPatternBytesM,
		StreamBytesN:              rep.StreamBytesN,
		TrieStatesCount:           rep.TrieStatesCount,
		FailureLinksBuilt:         rep.FailureLinksBuilt,
		DictSuffixLinksActive:     rep.DictSuffixLinksActive,
		AutomatonStepTransitions:  rep.AutomatonStepTransitions,
		TotalMatchesZ:             rep.TotalMatchesZ,
		DictSuffixHitsCount:       rep.DictSuffixHitsCount,
		SuspiciousWarnMatches:     rep.SuspiciousWarnMatches,
		CriticalIOCMatches:        rep.CriticalIOCMatches,
		WeightedRiskScore:         rep.WeightedRiskScore,
		RiskScoreCap:              rep.RiskScoreCap,
		RiskUtilizationPct:        rep.RiskUtilizationPct,
		ClampedRiskRingPct:        rep.ClampedRiskRingPct,
		ZeroBacktrackingVerified:  rep.ZeroBacktrackingVerified,
		FailureDepthStrictOK:      rep.FailureDepthStrictOK,
		NaiveSubstringAgreementOK: rep.NaiveSubstringAgreementOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		Matches:                   matches,
		Verdict:                   rep.Verdict,
		GateAhoCorasickSafe:       rep.GateAhoCorasickSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		CertifiedBy:               actor.Email,
		CertifiedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.AhoCorasickProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableAhoCorasickProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.AhoCorasickProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateAhoCorasickSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "ahocorasick", rec.ProofID, "ahocorasick.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgAhoCorasickProofs lists Aho-Corasick failure-link stream proofs newest-first.
func (s *Service) ListOrgAhoCorasickProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.AhoCorasickProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "ahocorasick.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.AhoCorasickProofRecord](ctx, s.Core.DB, domain.TableAhoCorasickProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2: Sleator-Tarjan SplayTree Working-Set Flow Cache (/networking + HostAgent)
// ============================================================================

// RunSplayTreeInput configures a Sleator-Tarjan SplayTree working-set run.
type RunSplayTreeInput struct {
	OrgID     string `json:"org_id"`
	ServerID  string `json:"server_id,omitempty"`
	CacheName string `json:"cache_name"`
	Preset    string `json:"preset"`
}

// RunOrgSplayTreeCertify executes Sleator-Tarjan SplayTree certification co-verified on HostAgent.
func (s *Service) RunOrgSplayTreeCertify(ctx context.Context, actor *domain.User, in RunSplayTreeInput) (domain.SplayTreeProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "splaytree.certify")
	if err != nil {
		return domain.SplayTreeProofRecord{}, err
	}

	spec := splaytree.PresetSplayTreeSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.CacheName))
	var rep *splaytree.SplayTreeReport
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
			var hResp agent.CertifyHostSplayTreeResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostSplayTree", agent.CertifyHostSplayTreeReq{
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
		localRep, sErr := splaytree.CertifySplayTree(spec)
		if sErr != nil {
			return domain.SplayTreeProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, sErr)
		}
		rep = localRep
	}

	flows := make([]domain.SplayFlowRecordItem, len(rep.TopFlows))
	for i, fl := range rep.TopFlows {
		flows[i] = domain.SplayFlowRecordItem{
			FlowKey:            fl.FlowKey,
			FlowLabel:          fl.FlowLabel,
			FinalDepth:         fl.FinalDepth,
			SubtreeSize:        fl.SubtreeSize,
			AccessHits:         fl.AccessHits,
			ClampedLocalityPct: fl.ClampedLocalityPct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.SplayTreeProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("sp")[3:9],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		CacheName:                 rep.CacheName,
		Preset:                    rep.Preset,
		NodesCount:                rep.NodesCount,
		AccessOperationsCount:     rep.AccessOperationsCount,
		ZigSingleSteps:            rep.ZigSingleSteps,
		ZigZigDoubleSteps:         rep.ZigZigDoubleSteps,
		ZigZagDoubleSteps:         rep.ZigZagDoubleSteps,
		TotalRotations:            rep.TotalRotations,
		AvgRotationsPerLookup:     rep.AvgRotationsPerLookup,
		MaxAvgRotationCostCap:     rep.MaxAvgRotationCostCap,
		MaxAmortizedRatioObserved: rep.MaxAmortizedRatioObserved,
		FinalTreeHeight:           rep.FinalTreeHeight,
		RotationUtilizationPct:    rep.RotationUtilizationPct,
		ClampedRotationRingPct:    rep.ClampedRotationRingPct,
		AccessLemmaBoundVerified:  rep.AccessLemmaBoundVerified,
		BSTInOrderVerified:        rep.BSTInOrderVerified,
		AssuranceScorePct:         rep.AssuranceScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		TopFlows:                  flows,
		Verdict:                   rep.Verdict,
		GateSplaySafe:             rep.GateSplaySafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		CertifiedBy:               actor.Email,
		CertifiedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.SplayTreeProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSplayTreeProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.SplayTreeProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateSplaySafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "splaytree", rec.ProofID, "splaytree.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgSplayTreeProofs lists Sleator-Tarjan SplayTree proofs newest-first.
func (s *Service) ListOrgSplayTreeProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.SplayTreeProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "splaytree.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.SplayTreeProofRecord](ctx, s.Core.DB, domain.TableSplayTreeProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3: Eisenstat-Elman-Schultz GCR(m) A^T A-Orthogonal Solver (/observability)
// ============================================================================

// RunGCRInput configures an Eisenstat-Elman-Schultz GCR(m) scan.
type RunGCRInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgGCRScan executes an Eisenstat-Elman-Schultz GCR(m) scan.
func (s *Service) RunOrgGCRScan(ctx context.Context, actor *domain.User, in RunGCRInput) (domain.GCRScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "gcr.scan")
	if err != nil {
		return domain.GCRScanRecord{}, err
	}

	spec := gcr.PresetGCRSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := gcr.ScanGCR(spec)
	if err != nil {
		return domain.GCRScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	vars := make([]domain.GCRVariableRecordItem, len(rep.Variables))
	for i, vr := range rep.Variables {
		vars[i] = domain.GCRVariableRecordItem{
			VarIndex:         vr.VarIndex,
			VarLabel:         vr.VarLabel,
			SolvedStateX:     vr.SolvedStateX,
			RowSkewNorm2:     vr.RowSkewNorm2,
			OrthogonalRegime: vr.OrthogonalRegime,
			ClampedSharePct:  vr.ClampedSharePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.GCRScanRecord{
		ScanID:                   rep.ScanID + "_" + genID("gc")[3:9],
		OrgID:                    org.OrgID,
		ScannerName:              rep.ScannerName,
		Preset:                   rep.Preset,
		DimensionN:               rep.DimensionN,
		WindowM:                  rep.WindowM,
		GCRStepsRun:              rep.GCRStepsRun,
		MatVecEvaluations:        rep.MatVecEvaluations,
		InitialResidualNorm2:     rep.InitialResidualNorm2,
		FinalRelResidualNorm2:    rep.FinalRelResidualNorm2,
		ResidualTolerance:        rep.ResidualTolerance,
		MaxATAPairwiseCosine:     rep.MaxATAPairwiseCosine,
		SkewAsymmetryRatioPct:    rep.SkewAsymmetryRatioPct,
		MaxSkewCapPct:            rep.MaxSkewCapPct,
		ClampedSkewRingPct:       rep.ClampedSkewRingPct,
		ATAOrthogonalityVerified: rep.ATAOrthogonalityVerified,
		MonotoneResidualVerified: rep.MonotoneResidualVerified,
		ResidualConvergedOK:      rep.ResidualConvergedOK,
		HealthScorePct:           rep.HealthScorePct,
		Diagnostic:               rep.Diagnostic,
		Variables:                vars,
		Verdict:                  rep.Verdict,
		GateGCRSafe:              rep.GateGCRSafe,
		ProofDigestSHA256:        rep.ProofDigestSHA256,
		ProofHeadHex:             headHex,
		ProofTailHex:             tailHex,
		ScannedBy:                actor.Email,
		ScannedAt:                time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.GCRScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableGCRScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.GCRScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateGCRSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "gcr", rec.ScanID, "gcr.scan", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgGCRScans lists Eisenstat-Elman-Schultz GCR(m) scans newest-first.
func (s *Service) ListOrgGCRScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.GCRScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "gcr.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.GCRScanRecord](ctx, s.Core.DB, domain.TableGCRScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4: Aitken Delta^2 & Wynn Epsilon-Table Tariff Accelerator (/billing)
// ============================================================================

// RunAitkenInput configures an Aitken Delta^2 & Wynn epsilon-table optimization run.
type RunAitkenInput struct {
	OrgID      string `json:"org_id"`
	SolverName string `json:"solver_name"`
	Preset     string `json:"preset"`
}

// RunOrgAitkenSolve executes Aitken Delta^2 & Wynn epsilon-table fixed-point tariff clearing.
func (s *Service) RunOrgAitkenSolve(ctx context.Context, actor *domain.User, in RunAitkenInput) (domain.AitkenPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "aitken.solve")
	if err != nil {
		return domain.AitkenPlanRecord{}, err
	}

	spec := aitken.PresetAitkenSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.SolverName))
	rep, err := aitken.SolveAitkenTariff(spec)
	if err != nil {
		return domain.AitkenPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	pools := make([]domain.AitkenPoolRecordItem, len(rep.PoolResults))
	for i, pl := range rep.PoolResults {
		pools[i] = domain.AitkenPoolRecordItem{
			PoolName:              pl.PoolName,
			EquilibriumUnits:      pl.EquilibriumUnits,
			OptimalSpendUSD:       pl.OptimalSpendUSD,
			FixedPointResidualAbs: pl.FixedPointResidualAbs,
			WynnEvenOrderUsed:     pl.WynnEvenOrderUsed,
			ExtrapolatedTermsUsed: pl.ExtrapolatedTermsUsed,
			RawPicardTermsNeeded:  pl.RawPicardTermsNeeded,
			ClampedSpendSharePct:  pl.ClampedSpendSharePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.AitkenPlanRecord{
		PlanID:                    rep.PlanID + "_" + genID("at")[3:9],
		OrgID:                     org.OrgID,
		SolverName:                rep.SolverName,
		Preset:                    rep.Preset,
		PoolsCount:                rep.PoolsCount,
		TotalExtrapolatedTerms:    rep.TotalExtrapolatedTerms,
		TotalRawPicardTerms:       rep.TotalRawPicardTerms,
		SavedTermsVsPicard:        rep.SavedTermsVsPicard,
		MaxWynnEvenColumnOrder:    rep.MaxWynnEvenColumnOrder,
		TotalEquilibriumSpendUSD:  rep.TotalEquilibriumSpendUSD,
		HourlyBudgetCapUSD:        rep.HourlyBudgetCapUSD,
		MaxFixedPointResidualAbs:  rep.MaxFixedPointResidualAbs,
		SpendUtilizationPct:       rep.SpendUtilizationPct,
		ClampedSpendRingPct:       rep.ClampedSpendRingPct,
		WynnCol2MatchesAitkenOK:   rep.WynnCol2MatchesAitkenOK,
		ExtrapolationGainVerified: rep.ExtrapolationGainVerified,
		FixedPointConvergedOK:     rep.FixedPointConvergedOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		Diagnostic:                rep.Diagnostic,
		PoolResults:               pools,
		Verdict:                   rep.Verdict,
		GateAitkenSafe:            rep.GateAitkenSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		SolvedBy:                  actor.Email,
		SolvedAt:                  time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.AitkenPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableAitkenPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.AitkenPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateAitkenSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "aitken", rec.PlanID, "aitken.solve", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgAitkenPlans lists Aitken Delta^2 & Wynn epsilon-table tariff plans newest-first.
func (s *Service) ListOrgAitkenPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.AitkenPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "aitken.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.AitkenPlanRecord](ctx, s.Core.DB, domain.TableAitkenPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
