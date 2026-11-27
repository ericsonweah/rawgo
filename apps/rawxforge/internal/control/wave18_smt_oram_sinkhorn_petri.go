package control

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/primitives/oram"
	"github.com/ericsonweah/rawgo/primitives/petri"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/sinkhorn"
	"github.com/ericsonweah/rawgo/primitives/smt"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: SMT / CDCL Formal Firewall & IAM Reachability Prover (/networking)
// ============================================================================

// RunSMTReachabilityInput configures formal DPLL(T) firewall & IAM reachability verification.
type RunSMTReachabilityInput struct {
	OrgID      string `json:"org_id"`
	EnvID      string `json:"env_id,omitempty"`
	PolicyName string `json:"policy_name"`
	Preset     string `json:"preset"`
}

// RunOrgSMTReachabilityProof proves unreachability or synthesizes SAT counterexamples over firewall & IAM policies.
func (s *Service) RunOrgSMTReachabilityProof(ctx context.Context, actor *domain.User, in RunSMTReachabilityInput) (domain.SMTReachabilityProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "smt_policy.prove")
	if err != nil {
		return domain.SMTReachabilityProofRecord{}, err
	}

	rep, err := smt.VerifyFirewallAndIAMReachability(smt.PolicyReachabilitySpec{
		PolicyName: strings.TrimSpace(in.PolicyName),
		Preset:     strings.TrimSpace(in.Preset),
	})
	if err != nil {
		return domain.SMTReachabilityProofRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	thms := make([]domain.SMTTheoremItem, len(rep.Theorems))
	for i, th := range rep.Theorems {
		item := domain.SMTTheoremItem{
			TheoremID:           th.TheoremID,
			Title:               th.Title,
			SMTAssertion:        th.SMTAssertion,
			ProvenUnreachable:   th.ProvenUnreachable,
			Status:              th.Status,
			DPLLCalls:           th.DPLLCalls,
			TheoryLemmasLearned: th.TheoryLemmasLearned,
			CertificateVerified: th.CertificateVerified,
		}
		if th.Counterexample != nil {
			item.WitnessSummary = th.Counterexample.Explanation
			item.MatchedAllowRule = th.Counterexample.MatchedAllowRule
			item.ShadowedDenyRule = th.Counterexample.ShadowedDenyRule
		}
		thms[i] = item
	}

	pct := 0
	if rep.TotalTheorems > 0 {
		pct = (rep.ProvenCount * 100) / rep.TotalTheorems
	}

	rec := domain.SMTReachabilityProofRecord{
		ProofID:           rep.ProofID,
		OrgID:             org.OrgID,
		EnvID:             strings.TrimSpace(in.EnvID),
		PolicyName:        rep.PolicyName,
		Preset:            rep.Preset,
		FirewallRuleCount: rep.FirewallRuleCount,
		IAMRuleCount:      rep.IAMRuleCount,
		TotalTheorems:     rep.TotalTheorems,
		ProvenCount:       rep.ProvenCount,
		ViolatedCount:     rep.ViolatedCount,
		ProvenPctInt:      pct,
		ShadowedDenyRules: rep.ShadowedDenyRules,
		TotalDPLLCalls:    rep.TotalDPLLCalls,
		TotalTheoryLemmas: rep.TotalTheoryLemmas,
		Verdict:           rep.Verdict,
		GatePassed:        rep.GatePassed,
		Theorems:          thms,
		ProofDigestSHA256: rep.ProofDigestSHA256,
		VerifiedBy:        actor.Email,
		VerifiedAt:        time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.SMTReachabilityProofRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSMTReachabilityProofs, rec.ProofID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.SMTReachabilityProofRecord{}, err
	}

	outcome := "allow"
	if !rec.GatePassed {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "smt_policy", rec.ProofID, "smt_policy.prove", outcome,
		fmt.Sprintf("SMT DPLL(T) reachability %s on %s (%d/%d theorems proven, %d DPLL calls)",
			rec.Verdict, rec.PolicyName, rec.ProvenCount, rec.TotalTheorems, rec.TotalDPLLCalls))
	return rec, nil
}

// ListOrgSMTReachabilityProofs returns formal SMT reachability proof records ordered newest-first.
func (s *Service) ListOrgSMTReachabilityProofs(ctx context.Context, actor *domain.User, orgID string) ([]domain.SMTReachabilityProofRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "smt_policy.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.SMTReachabilityProofRecord](ctx, s.Core.DB, domain.TableSMTReachabilityProofs, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].VerifiedAt.After(items[j].VerifiedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 2: Oblivious RAM (Path-ORAM) Access-Pattern-Hidden Secret Store (/profiles)
// ============================================================================

// PutORAMSecretInput stores or rotates a secret inside Recursive Path-ORAM with fixed-block padding.
type PutORAMSecretInput struct {
	OrgID       string `json:"org_id"`
	SecretID    string `json:"secret_id,omitempty"`
	SecretLabel string `json:"secret_label"`
	SecretValue string `json:"secret_value,omitempty"`
}

// ReadORAMSecretInput performs an oblivious Path-ORAM read + leaf re-randomization without leaking plaintext in receipts.
type ReadORAMSecretInput struct {
	OrgID       string `json:"org_id"`
	SecretLabel string `json:"secret_label"`
}

// BenchmarkORAMInput runs a statistical Total Variation Distance (TVD) + Chi-Squared indistinguishability audit.
type BenchmarkORAMInput struct {
	OrgID    string `json:"org_id"`
	NumSlots int    `json:"num_slots"`
	Trials   int    `json:"trials"`
}

func mapORAMAccessToDomain(orgID, actorEmail string, r oram.ObliviousVaultAccessReceipt) domain.ORAMSecretReceiptRecord {
	return domain.ORAMSecretReceiptRecord{
		ReceiptID:              r.ReceiptID,
		OrgID:                  orgID,
		SecretLabel:            r.SecretLabel,
		Operation:              r.Operation,
		LogicalSlotIndex:       r.LogicalSlotIndex,
		RecursionDepth:         r.RecursionDepth,
		DataTreeLeaves:         r.DataTreeLeaves,
		PreviousLeaf:           r.PreviousLeaf,
		RemappedLeaf:           r.RemappedLeaf,
		TraversedPathNodes:     r.TraversedPathNodes,
		BucketsReencryptedOnOp: r.BucketsReencryptedOnOp,
		ClientRootPosMapBytes:  r.ClientRootPosMapBytes,
		StashWatermark:         r.StashWatermark,
		LeakageSuppressionPct:  100.0,
		LeakageSuppressionInt:  100,
		SecretCommitmentSHA256: r.SecretCommitmentSHA256,
		Verdict:                "PATH_RERANDOMIZED",
		AccessPatternUniform:   r.AccessPatternUniform,
		ExecutedBy:             actorEmail,
		ExecutedAt:             time.Now().UTC(),
	}
}

func (s *Service) persistORAMReceipt(ctx context.Context, rec domain.ORAMSecretReceiptRecord) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableORAMSecretReceipts, rec.ReceiptID, map[string]string{
			"org_id":      rec.OrgID,
			"record_json": string(raw),
		})
	})
}

// PutOrgORAMSecret writes a secret (from Vault SecretID or explicit value) into the Recursive Path-ORAM tree.
func (s *Service) PutOrgORAMSecret(ctx context.Context, actor *domain.User, in PutORAMSecretInput) (domain.ORAMSecretReceiptRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "oram_vault.put")
	if err != nil {
		return domain.ORAMSecretReceiptRecord{}, err
	}
	label := strings.TrimSpace(in.SecretLabel)
	val := strings.TrimSpace(in.SecretValue)
	if secID := strings.TrimSpace(in.SecretID); secID != "" && val == "" {
		if meta, gErr := getScopedByID[domain.SecretMetadata](ctx, s.Core.DB, domain.TableSecrets, secID, org.OrgID); gErr == nil {
			if label == "" {
				label = meta.Key
			}
			if vaultMap, vErr := s.Vault.GetTenantSecret(org.OrgID, org.OrgID, meta.VaultPath); vErr == nil && vaultMap["value"] != "" {
				val = vaultMap["value"]
			}
		}
	}
	if label == "" {
		label = "ORAM_MASTER_SIGNING_SEED"
	}
	if val == "" {
		val = fmt.Sprintf("rxf_oram_sealed_%s_%d", org.Slug, time.Now().UTC().UnixNano())
	}

	r, err := s.ORAMVault.PutObliviousSecret(org.OrgID, label, []byte(val))
	if err != nil {
		return domain.ORAMSecretReceiptRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	rec := mapORAMAccessToDomain(org.OrgID, actor.Email, r)
	if err := s.persistORAMReceipt(ctx, rec); err != nil {
		return domain.ORAMSecretReceiptRecord{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "oram_vault", rec.ReceiptID, "oram_vault.put", "allow",
		fmt.Sprintf("sealed %s into Path-ORAM slot #%d (%d buckets re-encrypted)", rec.SecretLabel, rec.LogicalSlotIndex, rec.BucketsReencryptedOnOp))
	return rec, nil
}

// ReadOrgORAMSecret executes an oblivious Path-ORAM read + full root-to-leaf re-encryption, returning only the receipt.
func (s *Service) ReadOrgORAMSecret(ctx context.Context, actor *domain.User, in ReadORAMSecretInput) (domain.ORAMSecretReceiptRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "oram_vault.read")
	if err != nil {
		return domain.ORAMSecretReceiptRecord{}, err
	}
	label := defaultStr(strings.TrimSpace(in.SecretLabel), "ORAM_MASTER_SIGNING_SEED")
	_, r, err := s.ORAMVault.ReadObliviousSecret(org.OrgID, label)
	if err != nil {
		return domain.ORAMSecretReceiptRecord{}, fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	rec := mapORAMAccessToDomain(org.OrgID, actor.Email, r)
	if err := s.persistORAMReceipt(ctx, rec); err != nil {
		return domain.ORAMSecretReceiptRecord{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "oram_vault", rec.ReceiptID, "oram_vault.read", "allow",
		fmt.Sprintf("oblivious read %s (leaf %d -> %d, %d buckets re-encrypted)", rec.SecretLabel, rec.PreviousLeaf, rec.RemappedLeaf, rec.BucketsReencryptedOnOp))
	return rec, nil
}

// RunOrgORAMIndistinguishabilityAudit runs a hot-key vs sequential Path-ORAM statistical TVD audit.
func (s *Service) RunOrgORAMIndistinguishabilityAudit(ctx context.Context, actor *domain.User, in BenchmarkORAMInput) (domain.ORAMSecretReceiptRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "oram_vault.benchmark")
	if err != nil {
		return domain.ORAMSecretReceiptRecord{}, err
	}
	sum, err := oram.RunObliviousIndistinguishabilityBenchmark(in.NumSlots, in.Trials)
	if err != nil {
		return domain.ORAMSecretReceiptRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	rec := domain.ORAMSecretReceiptRecord{
		ReceiptID:              sum.AuditID,
		OrgID:                  org.OrgID,
		SecretLabel:            fmt.Sprintf("benchmark:%d-slots-%d-trials", sum.NumSlots, sum.TrialsPerWorkload),
		Operation:              "TVD_INDISTINGUISHABILITY_AUDIT",
		LogicalSlotIndex:       0,
		RecursionDepth:         3,
		DataTreeLeaves:         sum.DataTreeLeaves,
		BucketsReencryptedOnOp: sum.TrialsPerWorkload * 2,
		TotalVariationDistance: sum.TotalVariationDistance,
		UnprotectedBaselineTVD: sum.UnprotectedBaselineTVD,
		LeakageSuppressionPct:  sum.LeakageSuppressionPct,
		LeakageSuppressionInt:  min(100, int(sum.LeakageSuppressionPct+0.5)),
		ChiSquaredStat:         sum.ChiSquaredStat,
		PlaintextLeakMatches:   sum.PlaintextLeakMatches,
		GCMNonceCollisions:     sum.GCMNonceCollisions,
		Verdict:                sum.Verdict,
		AccessPatternUniform:   sum.Indistinguishable,
		ExecutedBy:             actor.Email,
		ExecutedAt:             time.Now().UTC(),
	}
	if err := s.persistORAMReceipt(ctx, rec); err != nil {
		return domain.ORAMSecretReceiptRecord{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "oram_vault", rec.ReceiptID, "oram_vault.benchmark", "allow",
		fmt.Sprintf("Path-ORAM indistinguishability %s: TVD=%.4f vs baseline=%.4f (%.1f%% suppression)",
			rec.Verdict, rec.TotalVariationDistance, rec.UnprotectedBaselineTVD, rec.LeakageSuppressionPct))
	return rec, nil
}

// ListOrgORAMReceipts returns Path-ORAM secret access & TVD audit receipts ordered newest-first.
func (s *Service) ListOrgORAMReceipts(ctx context.Context, actor *domain.User, orgID string) ([]domain.ORAMSecretReceiptRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "oram_vault.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ORAMSecretReceiptRecord](ctx, s.Core.DB, domain.TableORAMSecretReceipts, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].ExecutedAt.After(items[j].ExecutedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 3: Optimal Transport (Sinkhorn Wasserstein) Canary Latency Drift Gate (/deployments)
// ============================================================================

// RunWassersteinCanaryInput configures an Optimal Transport canary latency distribution check.
type RunWassersteinCanaryInput struct {
	OrgID             string  `json:"org_id"`
	EnvID             string  `json:"env_id,omitempty"`
	ReleaseLabel      string  `json:"release_label"`
	Preset            string  `json:"preset"`
	MaxWassersteinMS  float64 `json:"max_wasserstein_ms"`
	MaxTailShiftPct   float64 `json:"max_tail_shift_pct"`
	BaselineCountsCSV string  `json:"baseline_counts_csv,omitempty"`
	CanaryCountsCSV   string  `json:"canary_counts_csv,omitempty"`
}

func parseFloatCSV(raw string) []float64 {
	var out []float64
	for _, tok := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ' ' || r == ';'
	}) {
		if v, err := strconv.ParseFloat(strings.TrimSpace(tok), 64); err == nil && v >= 0 {
			out = append(out, v)
		}
	}
	return out
}

// RunOrgWassersteinCanaryGate evaluates Sinkhorn Optimal Transport latency drift, enriched with HostAgent baseline telemetry.
func (s *Service) RunOrgWassersteinCanaryGate(ctx context.Context, actor *domain.User, in RunWassersteinCanaryInput) (domain.WassersteinCanaryGateRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "wasserstein_gate.evaluate")
	if err != nil {
		return domain.WassersteinCanaryGateRecord{}, err
	}

	baseCounts := parseFloatCSV(in.BaselineCountsCSV)
	canCounts := parseFloatCSV(in.CanaryCountsCSV)
	hostObs := ""

	if srv := s.findFirstOnlineOrgServer(ctx, org.OrgID); srv != nil {
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, *srv); dErr == nil {
			var hResp agent.MeasureHostLatencyHistogramResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "MeasureHostLatencyHistogram", agent.MeasureHostLatencyHistogramReq{
				EnvID: strings.TrimSpace(in.EnvID),
			}, &hResp, rpc.CallOptions{Version: agent.AgentContractV2})
			_ = cli.Close()
			if rErr == nil && len(hResp.BaselineCounts) == len(sinkhorn.DefaultCanaryLatencyCentersMS) {
				hostObs = fmt.Sprintf("%s (procs=%d)", hResp.HostID, hResp.ActiveProcs)
				if len(baseCounts) == 0 && strings.EqualFold(strings.TrimSpace(in.Preset), "healthy_canary_shift") {
					baseCounts = hResp.BaselineCounts
				}
			}
		}
	}

	rep, err := sinkhorn.EvaluateCanaryWassersteinDrift(sinkhorn.CanaryLatencyDriftSpec{
		ReleaseLabel:     strings.TrimSpace(in.ReleaseLabel),
		Preset:           strings.TrimSpace(in.Preset),
		BaselineCounts:   baseCounts,
		CanaryCounts:     canCounts,
		MaxWassersteinMS: in.MaxWassersteinMS,
		MaxTailShiftPct:  in.MaxTailShiftPct,
	})
	if err != nil {
		return domain.WassersteinCanaryGateRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	bins := make([]domain.WassersteinBinItem, len(rep.Bins))
	for i, b := range rep.Bins {
		bins[i] = domain.WassersteinBinItem{
			CenterMS:       b.CenterMS,
			Label:          b.Label,
			BaselinePct:    b.BaselinePct,
			BaselinePctInt: min(100, int(b.BaselinePct+0.5)),
			CanaryPct:      b.CanaryPct,
			CanaryPctInt:   min(100, int(b.CanaryPct+0.5)),
			BarycenterPct:  b.BarycenterPct,
			DeltaPct:       b.DeltaPct,
			DualPotentialF: b.DualPotentialF,
		}
	}

	rec := domain.WassersteinCanaryGateRecord{
		GateID:                 rep.GateID,
		OrgID:                  org.OrgID,
		EnvID:                  strings.TrimSpace(in.EnvID),
		ReleaseLabel:           rep.ReleaseLabel,
		Preset:                 rep.Preset,
		Wasserstein1MS:         rep.Wasserstein1MS,
		DebiasedSinkhornMS:     rep.DebiasedSinkhornMS,
		MaxWassersteinBudgetMS: rep.MaxWassersteinBudgetMS,
		BudgetUtilizationPct:   rep.BudgetUtilizationPct,
		BudgetUtilizationInt:   min(100, int(rep.BudgetUtilizationPct+0.5)),
		BaselineMeanMS:         rep.BaselineMeanMS,
		CanaryMeanMS:           rep.CanaryMeanMS,
		MeanDeltaMS:            rep.MeanDeltaMS,
		BaselineP95MS:          rep.BaselineP95MS,
		CanaryP95MS:            rep.CanaryP95MS,
		TailMassShiftPct:       rep.TailMassShiftPct,
		BimodalAnomalyDetected: rep.BimodalAnomalyDetected,
		SinkhornIterations:     rep.SinkhornIterations,
		KantorovichDualityGap:  rep.KantorovichDualityGap,
		StrongDualityVerified:  rep.StrongDualityVerified,
		MarginalsVerified:      rep.MarginalsVerified,
		HostObserved:           hostObs,
		Verdict:                rep.Verdict,
		GatePassed:             rep.GatePassed,
		Bins:                   bins,
		Summary:                rep.Summary,
		EvaluatedBy:            actor.Email,
		EvaluatedAt:            time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.WassersteinCanaryGateRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableWassersteinCanaryGates, rec.GateID, map[string]string{
			"org_id":      rec.OrgID,
			"env_id":      rec.EnvID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.WassersteinCanaryGateRecord{}, err
	}

	outcome := "allow"
	if !rec.GatePassed {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "wasserstein_gate", rec.GateID, "wasserstein_gate.evaluate", outcome,
		fmt.Sprintf("Sinkhorn Optimal Transport gate %s on %s: W1=%.2fms tail_shift=%.2f%% bimodal=%t",
			rec.Verdict, rec.ReleaseLabel, rec.Wasserstein1MS, rec.TailMassShiftPct, rec.BimodalAnomalyDetected))
	return rec, nil
}

// ListOrgWassersteinCanaryGates returns Sinkhorn Wasserstein canary gate records ordered newest-first.
func (s *Service) ListOrgWassersteinCanaryGates(ctx context.Context, actor *domain.User, orgID string) ([]domain.WassersteinCanaryGateRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "wasserstein_gate.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.WassersteinCanaryGateRecord](ctx, s.Core.DB, domain.TableWassersteinCanaryGates, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].EvaluatedAt.After(items[j].EvaluatedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 4: Petri-Net Deadlock & Liveness Verifier for Multi-Service Runbooks (/projects)
// ============================================================================

// VerifyPetriRunbookInput configures formal Petri-Net runbook verification on HostAgent or control plane.
type VerifyPetriRunbookInput struct {
	OrgID       string `json:"org_id"`
	ProjectID   string `json:"project_id,omitempty"`
	ServerID    string `json:"server_id,omitempty"`
	RunbookName string `json:"runbook_name"`
	Preset      string `json:"preset"`
}

// RunOrgPetriRunbookVerify verifies deadlock freedom, Commoner Siphon-Trap, Farkas invariants, and boundedness.
func (s *Service) RunOrgPetriRunbookVerify(ctx context.Context, actor *domain.User, in VerifyPetriRunbookInput) (domain.PetriRunbookCertRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "petri_runbook.verify")
	if err != nil {
		return domain.PetriRunbookCertRecord{}, err
	}

	spec := petri.RunbookTopologySpec{
		RunbookName: strings.TrimSpace(in.RunbookName),
		Preset:      strings.TrimSpace(in.Preset),
	}

	var rep *petri.RunbookVerificationReport
	hostVerified := false
	hostProcs := 0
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
			var hResp agent.VerifyHostRunbookPetriNetResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "VerifyHostRunbookPetriNet", agent.VerifyHostRunbookPetriNetReq{
				Spec: spec,
			}, &hResp, rpc.CallOptions{Version: agent.AgentContractV2})
			_ = cli.Close()
			if rErr == nil && hResp.Report.CertID != "" {
				rep = &hResp.Report
				hostVerified = true
				hostProcs = hResp.SupervisedProcs
			}
		}
	}
	if rep == nil {
		localRep, vErr := petri.VerifyMultiServiceRunbookTopology(spec)
		if vErr != nil {
			return domain.PetriRunbookCertRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, vErr)
		}
		rep = localRep
	}

	places := make([]domain.PetriPlaceSummaryItem, len(rep.PlaceSummaries))
	for i, pl := range rep.PlaceSummaries {
		places[i] = domain.PetriPlaceSummaryItem{
			PlaceID:       pl.PlaceID,
			InitialTokens: pl.InitialTokens,
			MaxTokens:     pl.MaxTokens,
			IsOmega:       pl.IsOmega,
			InEmptySiphon: pl.InEmptySiphon,
		}
	}

	rec := domain.PetriRunbookCertRecord{
		CertID:                  rep.CertID,
		OrgID:                   org.OrgID,
		ProjectID:               strings.TrimSpace(in.ProjectID),
		ServerID:                serverID,
		RunbookName:             rep.RunbookName,
		Preset:                  rep.Preset,
		PlaceCount:              rep.PlaceCount,
		TransitionCount:         rep.TransitionCount,
		ReachableMarkings:       rep.ReachableMarkings,
		EdgesExplored:           rep.EdgesExplored,
		DeadlockFree:            rep.DeadlockFree,
		QuasiLive:               rep.QuasiLive,
		IsBounded:               rep.IsBounded,
		KBound:                  rep.KBound,
		CommonerSiphonTrapHolds: rep.CommonerSiphonTrapHolds,
		MinimalSiphonCount:      rep.MinimalSiphonCount,
		MinimalTrapCount:        rep.MinimalTrapCount,
		FarkasConservative:      rep.FarkasConservative,
		FarkasConsistent:        rep.FarkasConsistent,
		PInvariantCount:         rep.PInvariantCount,
		TInvariantCount:         rep.TInvariantCount,
		HostAgentVerified:       hostVerified,
		HostSupervisedProcs:     hostProcs,
		DeadlockTrace:           rep.DeadlockTrace,
		DeadTransitions:         rep.DeadTransitions,
		ViolatingSiphon:         rep.ViolatingSiphon,
		UnboundedOmegaPlaces:    rep.UnboundedOmegaPlaces,
		PlaceSummaries:          places,
		Verdict:                 rep.Verdict,
		GateAllowed:             rep.GateAllowed,
		ProofDigestSHA256:       rep.ProofDigestSHA256,
		VerifiedBy:              actor.Email,
		VerifiedAt:              time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.PetriRunbookCertRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TablePetriRunbookCerts, rec.CertID, map[string]string{
			"org_id":      rec.OrgID,
			"project_id":  rec.ProjectID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.PetriRunbookCertRecord{}, err
	}

	outcome := "allow"
	if !rec.GateAllowed {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "petri_runbook", rec.CertID, "petri_runbook.verify", outcome,
		fmt.Sprintf("Petri-Net runbook %s (%s): states=%d siphon_trap=%t bounded=%t",
			rec.RunbookName, rec.Verdict, rec.ReachableMarkings, rec.CommonerSiphonTrapHolds, rec.IsBounded))
	return rec, nil
}

// ListOrgPetriRunbookCerts returns Petri-Net runbook verification certificates ordered newest-first.
func (s *Service) ListOrgPetriRunbookCerts(ctx context.Context, actor *domain.User, orgID string) ([]domain.PetriRunbookCertRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "petri_runbook.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.PetriRunbookCertRecord](ctx, s.Core.DB, domain.TablePetriRunbookCerts, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].VerifiedAt.After(items[j].VerifiedAt)
	})
	return items, nil
}
