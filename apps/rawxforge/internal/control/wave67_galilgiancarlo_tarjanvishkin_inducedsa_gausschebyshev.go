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
	"github.com/ericsonweah/rawgo/primitives/galilgiancarlo"
	"github.com/ericsonweah/rawgo/primitives/gausschebyshev"
	"github.com/ericsonweah/rawgo/primitives/inducedsa"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/tarjanvishkin"
)

// ============================================================================
// Pillar 1 (488th): Galil-Giancarlo (4/3)N Stream Certifier (/servers + HostAgent)
// ============================================================================

// RunGalilGiancarloInput configures a Galil-Giancarlo (4/3)N certification run.
type RunGalilGiancarloInput struct {
	OrgID       string `json:"org_id"`
	ServerID    string `json:"server_id,omitempty"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgGalilGiancarloCertify executes Galil-Giancarlo certification co-verified on HostAgent.
func (s *Service) RunOrgGalilGiancarloCertify(ctx context.Context, actor *domain.User, in RunGalilGiancarloInput) (domain.GalilGiancarloProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "galilgiancarlo.certify")
	if err != nil {
		return domain.GalilGiancarloProofRecord{}, err
	}

	spec := galilgiancarlo.PresetGalilGiancarloSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	var rep *galilgiancarlo.GalilGiancarloReport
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
			var hResp agent.CertifyHostGalilGiancarloResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostGalilGiancarlo", agent.CertifyHostGalilGiancarloReq{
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
		localRep, cErr := galilgiancarlo.CertifyGalilGiancarlo(spec)
		if cErr != nil {
			return domain.GalilGiancarloProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, cErr)
		}
		rep = localRep
	}

	stats := make([]domain.GalilGiancarloRuleRecordItem, len(rep.RuleStats))
	for i, rs := range rep.RuleStats {
		stats[i] = domain.GalilGiancarloRuleRecordItem{
			SigID:              rs.SigID,
			Pattern:            rs.Pattern,
			PatternLenM:        rs.PatternLenM,
			LeadRepeatEll:      rs.LeadRepeatEll,
			ColussiNoholesND:   rs.ColussiNoholesND,
			Severity:           rs.Severity,
			MatchesFound:       rs.MatchesFound,
			TextComparisons:    rs.TextComparisons,
			FourThirdsBoundCap: rs.FourThirdsBoundCap,
			SavedNaiveComps:    rs.SavedNaiveComps,
			ComparisonsPerByte: rs.ComparisonsPerByte,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.GalilGiancarloProofRecord{
		ProofID:                   rep.ProofID + "_" + genID("gg")[3:9],
		OrgID:                     org.OrgID,
		ServerID:                  serverID,
		ScannerName:               rep.ScannerName,
		Preset:                    rep.Preset,
		SignaturesCount:           rep.SignaturesCount,
		StreamBytesN:              rep.StreamBytesN,
		TotalLeadRepeatChars:      rep.TotalLeadRepeatChars,
		TotalColussiNoholes:       rep.TotalColussiNoholes,
		TotalTextComparisons:      rep.TotalTextComparisons,
		TotalFourThirdsBoundCap:   rep.TotalFourThirdsBoundCap,
		TotalNaiveWorstComps:      rep.TotalNaiveWorstComps,
		SavedVsNaiveComps:         rep.SavedVsNaiveComps,
		MaxComparisonsPerByte:     rep.MaxComparisonsPerByte,
		TotalMatchesFound:         rep.TotalMatchesFound,
		WarnMatchesCount:          rep.WarnMatchesCount,
		CriticalMatchesCount:      rep.CriticalMatchesCount,
		WeightedRiskScore:         rep.WeightedRiskScore,
		RiskCap:                   rep.RiskCap,
		RiskUtilizationPct:        rep.RiskUtilizationPct,
		ClampedRiskRingPct:        rep.ClampedRiskRingPct,
		FourThirdsBoundVerifiedOK: rep.FourThirdsBoundVerifiedOK,
		ConstantScanSpaceO1OK:     rep.ConstantScanSpaceO1OK,
		NaiveOracleAgreementOK:    rep.NaiveOracleAgreementOK,
		AssuranceScorePct:         rep.AssuranceScorePct,
		HostAgentVerified:         hostVerified,
		Diagnostic:                rep.Diagnostic,
		RuleStats:                 stats,
		Verdict:                   rep.Verdict,
		GateGalilGiancarloSafe:    rep.GateGalilGiancarloSafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		CertifiedBy:               actor.Email,
		CertifiedAt:               time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.GalilGiancarloProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableGalilGiancarloProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.GalilGiancarloProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateGalilGiancarloSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "galilgiancarlo", rec.ProofID, "galilgiancarlo.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgGalilGiancarloProofs lists Galil-Giancarlo proofs newest-first.
func (s *Service) ListOrgGalilGiancarloProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.GalilGiancarloProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "galilgiancarlo.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.GalilGiancarloProofRecord](ctx, s.Core.DB, domain.TableGalilGiancarloProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2 (489th): Tarjan-Vishkin Open Ear & Menger Certifier (/networking + HostAgent)
// ============================================================================

// RunTarjanVishkinInput configures a Tarjan-Vishkin open ear certification run.
type RunTarjanVishkinInput struct {
	OrgID        string `json:"org_id"`
	ServerID     string `json:"server_id,omitempty"`
	TopologyName string `json:"topology_name"`
	Preset       string `json:"preset"`
}

// RunOrgTarjanVishkinCertify executes Tarjan-Vishkin biconnected ear certification co-verified on HostAgent.
func (s *Service) RunOrgTarjanVishkinCertify(ctx context.Context, actor *domain.User, in RunTarjanVishkinInput) (domain.TarjanVishkinProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "tarjanvishkin.certify")
	if err != nil {
		return domain.TarjanVishkinProofRecord{}, err
	}

	spec := tarjanvishkin.PresetTarjanVishkinSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.TopologyName))
	var rep *tarjanvishkin.TarjanVishkinReport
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
			var hResp agent.CertifyHostTarjanVishkinResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "CertifyHostTarjanVishkin", agent.CertifyHostTarjanVishkinReq{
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
		localRep, tErr := tarjanvishkin.CertifyTarjanVishkin(spec)
		if tErr != nil {
			return domain.TarjanVishkinProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, tErr)
		}
		rep = localRep
	}

	ears := make([]domain.TarjanVishkinEarRecordItem, len(rep.Ears))
	for i, e := range rep.Ears {
		ears[i] = domain.TarjanVishkinEarRecordItem{
			EarIndex:       e.EarIndex,
			IsInitialCycle: e.IsInitialCycle,
			NodesPath:      e.NodesPath,
			InternalCount:  e.InternalCount,
			EarLatencyMS:   e.EarLatencyMS,
		}
	}
	audits := make([]domain.TarjanVishkinPairRecordItem, len(rep.PairAudits))
	for i, pa := range rep.PairAudits {
		audits[i] = domain.TarjanVishkinPairRecordItem{
			QueryLabel:          pa.QueryLabel,
			PrimaryPath:         pa.PrimaryPath,
			BackupDisjointPath:  pa.BackupDisjointPath,
			CombinedLatencyMS:   pa.CombinedLatencyMS,
			TwoDisjointVerified: pa.TwoDisjointVerified,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.TarjanVishkinProofRecord{
		ProofID:                     rep.ProofID + "_" + genID("tv")[3:9],
		OrgID:                       org.OrgID,
		ServerID:                    serverID,
		TopologyName:                rep.TopologyName,
		Preset:                      rep.Preset,
		VerticesCount:               rep.VerticesCount,
		EdgesCount:                  rep.EdgesCount,
		OpenEarsCount:               rep.OpenEarsCount,
		ExpectedCyclomaticEars:      rep.ExpectedCyclomaticEars,
		ArticulationCutVertices:     rep.ArticulationCutVertices,
		CutVertexLabels:             rep.CutVertexLabels,
		BridgeEdgesCount:            rep.BridgeEdgesCount,
		PairsVerifiedCount:          rep.PairsVerifiedCount,
		PeakCombinedDisjointMS:      rep.PeakCombinedDisjointMS,
		MaxCombinedPathMSCap:        rep.MaxCombinedPathMSCap,
		LatencyUtilizationPct:       rep.LatencyUtilizationPct,
		ClampedLatencyRingPct:       rep.ClampedLatencyRingPct,
		WhitneyOpenEarValidOK:       rep.WhitneyOpenEarValidOK,
		MengerTwoVertexDisjointOK:   rep.MengerTwoVertexDisjointOK,
		VertexDeletionOracleExactOK: rep.VertexDeletionOracleExactOK,
		AssuranceScorePct:           rep.AssuranceScorePct,
		HostAgentVerified:           hostVerified,
		Diagnostic:                  rep.Diagnostic,
		Ears:                        ears,
		PairAudits:                  audits,
		Verdict:                     rep.Verdict,
		GateTarjanVishkinSafe:       rep.GateTarjanVishkinSafe,
		ProofDigestSHA256:           rep.ProofDigestSHA256,
		ProofHeadHex:                headHex,
		ProofTailHex:                tailHex,
		CertifiedBy:                 actor.Email,
		CertifiedAt:                 time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.TarjanVishkinProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableTarjanVishkinProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.TarjanVishkinProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GateTarjanVishkinSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "tarjanvishkin", rec.ProofID, "tarjanvishkin.certify", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgTarjanVishkinProofs lists Tarjan-Vishkin proofs newest-first.
func (s *Service) ListOrgTarjanVishkinProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.TarjanVishkinProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "tarjanvishkin.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.TarjanVishkinProofRecord](ctx, s.Core.DB, domain.TableTarjanVishkinProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CertifiedAt.After(items[j].CertifiedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3 (490th Milestone): Nong-Zhang-Chan SA-IS Scanner (/observability)
// ============================================================================

// RunInducedSAInput configures a Nong-Zhang-Chan SA-IS telemetry scan.
type RunInducedSAInput struct {
	OrgID       string `json:"org_id"`
	ScannerName string `json:"scanner_name"`
	Preset      string `json:"preset"`
}

// RunOrgInducedSAScan executes a Nong-Zhang-Chan SA-IS linear-time suffix telemetry scan.
func (s *Service) RunOrgInducedSAScan(ctx context.Context, actor *domain.User, in RunInducedSAInput) (domain.InducedSAScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "inducedsa.scan")
	if err != nil {
		return domain.InducedSAScanRecord{}, err
	}

	spec := inducedsa.PresetInducedSASpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.ScannerName))
	rep, err := inducedsa.ScanInducedSA(spec)
	if err != nil {
		return domain.InducedSAScanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	fStats := make([]domain.InducedSAFactorRecordItem, len(rep.FactorStats))
	for i, fs := range rep.FactorStats {
		fStats[i] = domain.InducedSAFactorRecordItem{
			FactorID:    fs.FactorID,
			Pattern:     fs.Pattern,
			Severity:    fs.Severity,
			Occurrences: fs.Occurrences,
			SALoIndex:   fs.SALoIndex,
			SAHiIndex:   fs.SAHiIndex,
			FirstOffset: fs.FirstOffset,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.InducedSAScanRecord{
		ScanID:                    rep.ScanID + "_" + genID("is")[3:9],
		OrgID:                     org.OrgID,
		ScannerName:               rep.ScannerName,
		Preset:                    rep.Preset,
		PayloadBytesN:             rep.PayloadBytesN,
		STypeSuffixCount:          rep.STypeSuffixCount,
		LTypeSuffixCount:          rep.LTypeSuffixCount,
		LMSSubstringCount:         rep.LMSSubstringCount,
		RecursionDepth:            rep.RecursionDepth,
		MaxLCPHeight:              rep.MaxLCPHeight,
		TotalFactorHits:           rep.TotalFactorHits,
		WarnFactorHits:            rep.WarnFactorHits,
		CriticalFactorHits:        rep.CriticalFactorHits,
		WeightedAnomalyScore:      rep.WeightedAnomalyScore,
		AnomalyScoreCap:           rep.AnomalyScoreCap,
		ScoreUtilizationPct:       rep.ScoreUtilizationPct,
		ClampedScoreRingPct:       rep.ClampedScoreRingPct,
		LMSHalfLengthBoundOK:      rep.LMSHalfLengthBoundOK,
		DirectSuffixOracleExactOK: rep.DirectSuffixOracleExactOK,
		KasaiLCPOracleExactOK:     rep.KasaiLCPOracleExactOK,
		HealthScorePct:            rep.HealthScorePct,
		Diagnostic:                rep.Diagnostic,
		FactorStats:               fStats,
		Verdict:                   rep.Verdict,
		GateInducedSASafe:         rep.GateInducedSASafe,
		ProofDigestSHA256:         rep.ProofDigestSHA256,
		ProofHeadHex:              headHex,
		ProofTailHex:              tailHex,
		ScannedBy:                 actor.Email,
		ScannedAt:                 time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.InducedSAScanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableInducedSAScans, rec.ScanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.InducedSAScanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateInducedSASafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "inducedsa", rec.ScanID, "inducedsa.scan", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgInducedSAScans lists Nong-Zhang-Chan SA-IS scans newest-first.
func (s *Service) ListOrgInducedSAScans(ctx context.Context, actor *domain.User, orgID string) ([]domain.InducedSAScanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "inducedsa.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.InducedSAScanRecord](ctx, s.Core.DB, domain.TableInducedSAScans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].ScannedAt.After(items[j].ScannedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4 (491st): Gauss-Chebyshev First/Second Kind Quadrature (/billing)
// ============================================================================

// RunGaussChebyshevInput configures a Gauss-Chebyshev SLA settlement run.
type RunGaussChebyshevInput struct {
	OrgID          string `json:"org_id"`
	IntegratorName string `json:"integrator_name"`
	Preset         string `json:"preset"`
}

// RunOrgGaussChebyshevSolve executes Gauss-Chebyshev First/Second Kind SLA settlement.
func (s *Service) RunOrgGaussChebyshevSolve(ctx context.Context, actor *domain.User, in RunGaussChebyshevInput) (domain.GaussChebyshevPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "gausschebyshev.solve")
	if err != nil {
		return domain.GaussChebyshevPlanRecord{}, err
	}

	spec := gausschebyshev.PresetGaussChebyshevSpec(strings.TrimSpace(in.Preset), strings.TrimSpace(in.IntegratorName))
	rep, err := gausschebyshev.SolveGaussChebyshev(spec)
	if err != nil {
		return domain.GaussChebyshevPlanRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	pools := make([]domain.GaussChebyshevPoolRecordItem, len(rep.PoolResults))
	for i, pl := range rep.PoolResults {
		pools[i] = domain.GaussChebyshevPoolRecordItem{
			PoolName:                pl.PoolName,
			ChebyshevKind:           pl.ChebyshevKind,
			OrderN:                  pl.OrderN,
			ExpectedHourlyUSD:       pl.ExpectedHourlyUSD,
			SettledSpendUSD:         pl.SettledSpendUSD,
			ChebyshevAnalyticAbsErr: pl.ChebyshevAnalyticAbsErr,
			MidpointSameNodesAbsErr: pl.MidpointSameNodesAbsErr,
			ClampedSpendSharePct:    pl.ClampedSpendSharePct,
		}
	}
	headHex, tailHex := splitDigestHeadTail(rep.ProofDigestSHA256)

	rec := domain.GaussChebyshevPlanRecord{
		PlanID:                     rep.PlanID + "_" + genID("gc")[3:9],
		OrgID:                      org.OrgID,
		IntegratorName:             rep.IntegratorName,
		Preset:                     rep.Preset,
		PoolsCount:                 rep.PoolsCount,
		TotalChebyshevNodesEvals:   rep.TotalChebyshevNodesEvals,
		FineMidpointNeededEvals:    rep.FineMidpointNeededEvals,
		SavedEvalsVsMidpoint:       rep.SavedEvalsVsMidpoint,
		TotalSettledSpendUSD:       rep.TotalSettledSpendUSD,
		WindowBudgetCapUSD:         rep.WindowBudgetCapUSD,
		MaxChebyshevAnalyticAbsErr: rep.MaxChebyshevAnalyticAbsErr,
		MaxMidpointSameNodesErr:    rep.MaxMidpointSameNodesErr,
		SpendUtilizationPct:        rep.SpendUtilizationPct,
		ClampedSpendRingPct:        rep.ClampedSpendRingPct,
		MomentExact2NMinus1OK:      rep.MomentExact2NMinus1OK,
		InteriorNodesPiWeightSumOK: rep.InteriorNodesPiWeightSumOK,
		BeatsUniformMidpointRuleOK: rep.BeatsUniformMidpointRuleOK,
		AssuranceScorePct:          rep.AssuranceScorePct,
		Diagnostic:                 rep.Diagnostic,
		PoolResults:                pools,
		Verdict:                    rep.Verdict,
		GateGaussChebyshevSafe:     rep.GateGaussChebyshevSafe,
		ProofDigestSHA256:          rep.ProofDigestSHA256,
		ProofHeadHex:               headHex,
		ProofTailHex:               tailHex,
		SolvedBy:                   actor.Email,
		SolvedAt:                   time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.GaussChebyshevPlanRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableGaussChebyshevPlans, rec.PlanID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.GaussChebyshevPlanRecord{}, err
	}

	outcome := "allow"
	if !rec.GateGaussChebyshevSafe {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "gausschebyshev", rec.PlanID, "gausschebyshev.solve", outcome, rec.Diagnostic)
	return rec, nil
}

// ListOrgGaussChebyshevPlans lists Gauss-Chebyshev plans newest-first.
func (s *Service) ListOrgGaussChebyshevPlans(ctx context.Context, actor *domain.User, orgID string) ([]domain.GaussChebyshevPlanRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "gausschebyshev.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.GaussChebyshevPlanRecord](ctx, s.Core.DB, domain.TableGaussChebyshevPlans, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].SolvedAt.After(items[j].SolvedAt) })
	return items, nil
}
