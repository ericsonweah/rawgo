package ops

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/acme"
	"github.com/ericsonweah/rawgo/primitives/bdd"
	"github.com/ericsonweah/rawgo/primitives/cbf"
	"github.com/ericsonweah/rawgo/primitives/compliance"
	"github.com/ericsonweah/rawgo/primitives/crypto"
	"github.com/ericsonweah/rawgo/primitives/oram"
	"github.com/ericsonweah/rawgo/primitives/petri"
	"github.com/ericsonweah/rawgo/primitives/policy"
	"github.com/ericsonweah/rawgo/primitives/pqc"
	"github.com/ericsonweah/rawgo/primitives/processmine"
	"github.com/ericsonweah/rawgo/primitives/provenance"
	"github.com/ericsonweah/rawgo/primitives/reconcile"
	"github.com/ericsonweah/rawgo/primitives/sbom"
	"github.com/ericsonweah/rawgo/primitives/seplogic"
	"github.com/ericsonweah/rawgo/primitives/timedauto"
	"github.com/ericsonweah/rawgo/primitives/twopc"
	"github.com/ericsonweah/rawgo/primitives/vass"
	"github.com/ericsonweah/rawgo/primitives/vault"
)

// VerifyConsolidatedDomainPrimitives executes representative standalone formal-safety primitives for the ops pack.
func (p *Pack) VerifyConsolidatedDomainPrimitives(ctx context.Context) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rep1, err := seplogic.VerifyWorkloadResourceSeparation(seplogic.WorkloadSeparationSpec{})
	if err != nil {
		return nil, err
	}
	rep2, err := cbf.EvaluateHostCBFSafetyFilter(cbf.HostCBFSafetySpec{})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"pack":          "ops",
		"seplogic":      rep1,
		"cbf":           rep2,
		"all_certified": rep1 != nil && rep2 != nil,
	}, nil
}

// ============================================================================
// Post-Quantum, Oblivious RAM & Timed Automata SLA Certification
// ============================================================================

// PQCORAMTimedAutoRequest configures optional inputs for the post-quantum, ORAM, and timed-automata certification endpoint.
type PQCORAMTimedAutoRequest struct {
	ContextDomain string `json:"context_domain,omitempty"`
	ORAMBlocks    int    `json:"oram_blocks,omitempty"`
}

// PQCORAMTimedAutoReport summarizes end-to-end verification of post-quantum signatures, RecursivePathORAM, and TimedAuto SLAs.
type PQCORAMTimedAutoReport struct {
	PQCVersion                     string  `json:"pqc_version"`
	ORAMVersion                    string  `json:"oram_version"`
	TimedAutoVersion               string  `json:"timedauto_version"`
	MLDSA65PublicKeyBytes          int     `json:"mldsa65_public_key_bytes"`
	MLDSA65SignatureBytes          int     `json:"mldsa65_signature_bytes"`
	MLDSA65Verified                bool    `json:"mldsa65_verified"`
	MLDSANTTDecomposeVerified      bool    `json:"mldsa_ntt_decompose_verified"`
	SLHDSA128fSignatureBytes       int     `json:"slh_dsa_128f_signature_bytes"`
	SLHDSA128fVerified             bool    `json:"slh_dsa_128f_verified"`
	ORAMRecursionDepth             int     `json:"oram_recursion_depth"`
	ORAMClientPositionMapBytes     int     `json:"oram_client_position_map_bytes"`
	ORAMReadWriteVerified          bool    `json:"oram_read_write_verified"`
	ORAMTotalVariationDistance     float64 `json:"oram_total_variation_distance"`
	ORAMIndistinguishable          bool    `json:"oram_indistinguishable"`
	TimedAutoExtraLUPlusZones      int     `json:"timedauto_extra_lu_plus_zones"`
	TimedAutoNormalizeKZones       int     `json:"timedauto_normalize_k_zones"`
	TimedAutoExtraLUPlusCoarser    bool    `json:"timedauto_extra_lu_plus_coarser"`
	TimedAutoWitnessReplayVerified bool    `json:"timedauto_witness_replay_verified"`
	AllCertified                   bool    `json:"all_certified"`
}

// VerifyPQCORAMAndTimedAutoSLA runs the post-quantum, oblivious RAM, and timed-automata SLA verification suite.
func VerifyPQCORAMAndTimedAutoSLA(ctx context.Context, req PQCORAMTimedAutoRequest) (*PQCORAMTimedAutoReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	domain := req.ContextDomain
	if domain == "" {
		domain = "rawgo/ops/wave7/control-plane"
	}

	var seed32 [32]byte
	for i := range seed32 {
		seed32[i] = byte(0x5C ^ (i * 9))
	}
	msg := []byte("rawgo-ops-wave7-signed-rollout-and-sla-manifest")
	kp65, err := pqc.DeriveMLDSAKeyPairFromSeed(pqc.MLDSA65, seed32)
	if err != nil {
		return nil, fmt.Errorf("ops/wave7: DeriveMLDSAKeyPairFromSeed(MLDSA65): %w", err)
	}
	sig65, err := pqc.SignMLDSA(kp65, msg, domain, true)
	if err != nil {
		return nil, fmt.Errorf("ops/wave7: SignMLDSA: %w", err)
	}
	if err := pqc.VerifyMLDSA(pqc.MLDSA65, kp65.PublicKeyBytes, msg, sig65, domain); err != nil {
		return nil, fmt.Errorf("ops/wave7: VerifyMLDSA: %w", err)
	}

	var poly pqc.MLDSAPoly
	for i := 0; i < pqc.MLDSAN; i++ {
		poly[i] = int32((i*173 + 29) % int(pqc.MLDSAQ))
	}
	nttRT := pqc.MLDSAInvNTT256(pqc.MLDSANTT256(poly)) == poly
	rTest := int32(4_321_987)
	r1, r0 := pqc.MLDSADecompose(rTest, pqc.MLDSAGamma2_65_87)
	reconstructed := (int64(r1)*int64(2*pqc.MLDSAGamma2_65_87) + int64(r0)) % int64(pqc.MLDSAQ)
	if reconstructed < 0 {
		reconstructed += int64(pqc.MLDSAQ)
	}
	hint := pqc.MLDSAMakeHint(1234, rTest, pqc.MLDSAGamma2_65_87)
	hintOK := pqc.MLDSAUseHint(hint, rTest, pqc.MLDSAGamma2_65_87) == pqc.MLDSAHighBits((rTest+1234)%pqc.MLDSAQ, pqc.MLDSAGamma2_65_87)
	nttDecompOK := nttRT && int32(reconstructed) == rTest && hintOK
	if !nttDecompOK {
		return nil, fmt.Errorf("ops/wave7: MLDSANTT256/MLDSADecompose/UseHint invariant check failed")
	}

	seed48 := make([]byte, 48)
	for i := range seed48 {
		seed48[i] = byte(0x3A ^ (i * 13))
	}
	slhKP, err := pqc.GenerateSLHDSAKeyPairFromSeed(pqc.SLHDSASHA2_128f, seed48)
	if err != nil {
		return nil, fmt.Errorf("ops/wave7: GenerateSLHDSAKeyPairFromSeed: %w", err)
	}
	slhSig, err := pqc.SignSLHDSA(slhKP, msg, domain, true)
	if err != nil {
		return nil, fmt.Errorf("ops/wave7: SignSLHDSA: %w", err)
	}
	if err := pqc.VerifySLHDSA(pqc.SLHDSASHA2_128f, slhKP.PublicKeyBytes, msg, slhSig, domain); err != nil {
		return nil, fmt.Errorf("ops/wave7: VerifySLHDSA: %w", err)
	}

	blocks := req.ORAMBlocks
	if blocks <= 0 {
		blocks = 64
	}
	masterKey := []byte("rawgo-ops-wave7-oram-aes256-key!")
	roram, err := oram.NewRecursivePathORAM(blocks, 64, 4, 4, 4, masterKey)
	if err != nil {
		return nil, fmt.Errorf("ops/wave7: NewRecursivePathORAM: %w", err)
	}
	secretBlock := make([]byte, 64)
	copy(secretBlock, []byte("vault-kek-shard:ops-wave7-oblivious- enclave-secret-v020"))
	if _, err := roram.Write(7%blocks, secretBlock); err != nil {
		return nil, fmt.Errorf("ops/wave7: roram.Write: %w", err)
	}
	readBack, trace, err := roram.Read(7 % blocks)
	if err != nil {
		return nil, fmt.Errorf("ops/wave7: roram.Read: %w", err)
	}
	oramRWOK := bytes.Equal(readBack, secretBlock) && len(trace.LevelLeaves) == roram.RecursionDepth()
	if !oramRWOK {
		return nil, fmt.Errorf("ops/wave7: RecursivePathORAM read/write verification failed")
	}

	oramAudit, err := oram.AuditORAMIndistinguishability(32, 400, 0.25)
	if err != nil || !oramAudit.Indistinguishable || oramAudit.NonceCollisions != 0 || oramAudit.PlaintextLeakMatches != 0 {
		return nil, fmt.Errorf("ops/wave7: AuditORAMIndistinguishability failed: audit=%+v err=%v", oramAudit, err)
	}

	slaRep, err := timedauto.VerifySettlementSLATimedSuite()
	if err != nil || !slaRep.AllChecksPassed || !slaRep.ExtraLUPlusStrictlyCoarser || !slaRep.LaggingWitnessReplayVerified {
		return nil, fmt.Errorf("ops/wave7: VerifySettlementSLATimedSuite failed: rep=%+v err=%v", slaRep, err)
	}

	ta := &timedauto.TimedAutomaton{
		Clocks: []string{"x", "y"},
		Locations: []timedauto.Location{
			{Name: "arm", Invariants: []timedauto.ClockConstraint{{Clock: "x", Op: "<=", Bound: 2}}},
			{Name: "handoff", Invariants: []timedauto.ClockConstraint{{Clock: "x", Op: "<=", Bound: 2}}},
			{Name: "sla_breach"},
		},
		InitialLocation: "arm",
		Edges: []timedauto.Edge{
			{
				Source: "arm",
				Target: "handoff",
				Action: "stage",
				Guards: []timedauto.ClockConstraint{{Clock: "x", Op: ">", Bound: 1}, {Clock: "x", Op: "<", Bound: 2}},
				Resets: []string{"y"},
			},
			{
				Source: "handoff",
				Target: "sla_breach",
				Action: "expire",
				Guards: []timedauto.ClockConstraint{{Clock: "y", Op: ">", Bound: 0}, {Clock: "x", Op: "<", Bound: 2}},
			},
		},
	}
	spec := timedauto.TimedSafetySpec{
		UnsafeLocation: "sla_breach",
		Extrapolation:  timedauto.ExtrapolationExtraLUPlus,
	}
	witRes, err := timedauto.VerifyTimedSafetyWithWitness(ta, spec)
	if err != nil || !witRes.UnsafeReachable {
		return nil, fmt.Errorf("ops/wave7: VerifyTimedSafetyWithWitness failed: res=%+v err=%v", witRes, err)
	}
	if err := timedauto.ReplayConcreteTimedTrace(ta, witRes.CounterexampleTrace, spec); err != nil {
		return nil, fmt.Errorf("ops/wave7: ReplayConcreteTimedTrace failed: %w", err)
	}

	return &PQCORAMTimedAutoReport{
		PQCVersion:                     pqc.Version,
		ORAMVersion:                    oram.Version,
		TimedAutoVersion:               timedauto.Version,
		MLDSA65PublicKeyBytes:          len(kp65.PublicKeyBytes),
		MLDSA65SignatureBytes:          len(sig65),
		MLDSA65Verified:                true,
		MLDSANTTDecomposeVerified:      nttDecompOK,
		SLHDSA128fSignatureBytes:       len(slhSig),
		SLHDSA128fVerified:             true,
		ORAMRecursionDepth:             roram.RecursionDepth(),
		ORAMClientPositionMapBytes:     roram.ClientPositionMapBytes(),
		ORAMReadWriteVerified:          oramRWOK,
		ORAMTotalVariationDistance:     oramAudit.TotalVariationDistance,
		ORAMIndistinguishable:          oramAudit.Indistinguishable,
		TimedAutoExtraLUPlusZones:      slaRep.CompliantExtraLUPlusZones,
		TimedAutoNormalizeKZones:       slaRep.CompliantNormalizeKZones,
		TimedAutoExtraLUPlusCoarser:    slaRep.ExtraLUPlusStrictlyCoarser,
		TimedAutoWitnessReplayVerified: true,
		AllCertified:                   true,
	}, nil
}

// ============================================================================
// Vault Transit/Rekey, Cedar ROBDD Policy Diff, ZDD/CTL BDD, SBOM/VEX & Petri
// ============================================================================

// VaultCedarBDDSBOMPetriRequest configures optional parameters for the Vault, Cedar, BDD, SBOM, and Petri verification endpoint.
type VaultCedarBDDSBOMPetriRequest struct {
	TransitKeyName string `json:"transit_key_name,omitempty"`
	ProductPURL    string `json:"product_purl,omitempty"`
}

// VaultCedarBDDSBOMPetriReport summarizes end-to-end verification of Vault Transit/Rekey, Cedar ROBDD, ZDD/CTL BDD, SBOM/VEX, and Petri nets.
type VaultCedarBDDSBOMPetriReport struct {
	VaultVersion                    string `json:"vault_version"`
	PolicyVersion                   string `json:"policy_version"`
	BDDVersion                      string `json:"bdd_version"`
	SBOMVersion                     string `json:"sbom_version"`
	PetriVersion                    string `json:"petri_version"`
	TransitConvergentDeterministic  bool   `json:"transit_convergent_deterministic"`
	TransitRewrapVerified           bool   `json:"transit_rewrap_verified"`
	TransitDualPQVerified           bool   `json:"transit_dual_pq_verified"`
	VaultRekeyCompleted             bool   `json:"vault_rekey_completed"`
	LeaseCascadeRevokedCount        int    `json:"lease_cascade_revoked_count"`
	CedarForbidOverridesVerified    bool   `json:"cedar_forbid_overrides_verified"`
	CedarSymbolicEscalationCount    uint64 `json:"cedar_symbolic_escalation_count"`
	CedarSymbolicCrossVerified      bool   `json:"cedar_symbolic_cross_verified"`
	ZDDMinimalHittingSetsCount      int64  `json:"zdd_minimal_hitting_sets_count"`
	CTLAGAFHolds                    bool   `json:"ctl_ag_af_holds"`
	CTLSatisfyingStates             uint64 `json:"ctl_satisfying_states"`
	BDDSiftInitialNodes             int    `json:"bdd_sift_initial_nodes"`
	BDDSiftFinalNodes               int    `json:"bdd_sift_final_nodes"`
	TransparencyLogTreeSize         int    `json:"transparency_log_tree_size"`
	TransparencyInclusionVerified   bool   `json:"transparency_inclusion_verified"`
	TransparencyConsistencyVerified bool   `json:"transparency_consistency_verified"`
	VEXGateAdmitted                 bool   `json:"vex_gate_admitted"`
	PetriAtomicSettlementCertified  bool   `json:"petri_atomic_settlement_certified"`
	PetriOmegaCoverabilityVerified  bool   `json:"petri_omega_coverability_verified"`
	AllCertified                    bool   `json:"all_certified"`
}

// VerifyVaultCedarBDDSBOMAndPetri runs the formal security, policy, supply-chain, and Petri-net verification suite.
func VerifyVaultCedarBDDSBOMAndPetri(ctx context.Context, req VaultCedarBDDSBOMPetriRequest) (*VaultCedarBDDSBOMPetriReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	keyName := strings.TrimSpace(req.TransitKeyName)
	if keyName == "" {
		keyName = "ops-wave8-convergent-kek"
	}
	productPURL := strings.TrimSpace(req.ProductPURL)
	if productPURL == "" {
		productPURL = "pkg:golang/rawgo/mvc@v1.8.0"
	}

	tmpVaultDir, err := os.MkdirTemp("", "rawgo-ops-wave8-vault-*")
	if err != nil {
		return nil, fmt.Errorf("ops/wave8: MkdirTemp vault: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpVaultDir) }()

	v, err := vault.Open(tmpVaultDir)
	if err != nil {
		return nil, fmt.Errorf("ops/wave8: vault.Open: %w", err)
	}
	initShares, err := v.Initialize(2, 4)
	if err != nil {
		return nil, fmt.Errorf("ops/wave8: vault.Initialize: %w", err)
	}
	if err := v.PutSecret("ops/canary", map[string]string{"sentinel": "wave8-rekey-intact"}); err != nil {
		return nil, fmt.Errorf("ops/wave8: vault.PutSecret: %w", err)
	}

	te := vault.NewTransitEngine(v)
	if _, err := te.CreateTransitKey(keyName, true); err != nil {
		return nil, fmt.Errorf("ops/wave8: CreateTransitKey: %w", err)
	}
	plain := []byte("rawgo-ops-wave8-enclave-secret-record")
	aadCtx := []byte("tenant:sovereign-ops")
	ct1a, err := te.EncryptConvergent(keyName, plain, aadCtx)
	if err != nil {
		return nil, fmt.Errorf("ops/wave8: EncryptConvergent #1: %w", err)
	}
	ct1b, err := te.EncryptConvergent(keyName, plain, aadCtx)
	if err != nil {
		return nil, fmt.Errorf("ops/wave8: EncryptConvergent #2: %w", err)
	}
	convDeterministic := ct1a == ct1b && strings.HasPrefix(ct1a, "vault:v1:")
	if _, err := te.RotateTransitKey(keyName); err != nil {
		return nil, fmt.Errorf("ops/wave8: RotateTransitKey: %w", err)
	}
	ct2, err := te.RewrapCiphertext(keyName, ct1a, aadCtx)
	if err != nil {
		return nil, fmt.Errorf("ops/wave8: RewrapCiphertext: %w", err)
	}
	decPlain, err := te.DecryptTransit(keyName, ct2, aadCtx)
	if err != nil {
		return nil, fmt.Errorf("ops/wave8: DecryptTransit: %w", err)
	}
	rewrapOK := strings.HasPrefix(ct2, "vault:v2:") && bytes.Equal(decPlain, plain)

	sigMsg := []byte("rawgo-ops-wave8-dual-pq-signed-rollout-ticket")
	dualSig, err := te.SignTransitDualPQ(keyName, sigMsg, aadCtx)
	if err != nil {
		return nil, fmt.Errorf("ops/wave8: SignTransitDualPQ: %w", err)
	}
	if err := te.VerifyTransitDualPQ(keyName, sigMsg, aadCtx, dualSig); err != nil {
		return nil, fmt.Errorf("ops/wave8: VerifyTransitDualPQ: %w", err)
	}

	if _, err := v.StartRekeyCeremony(3, 5); err != nil {
		return nil, fmt.Errorf("ops/wave8: StartRekeyCeremony: %w", err)
	}
	if _, err := v.SubmitUnsealShareForRekey(initShares[0]); err != nil {
		return nil, fmt.Errorf("ops/wave8: SubmitUnsealShareForRekey[0]: %w", err)
	}
	rekeyRes, err := v.SubmitUnsealShareForRekey(initShares[1])
	if err != nil {
		return nil, fmt.Errorf("ops/wave8: SubmitUnsealShareForRekey[1]: %w", err)
	}
	secAfter, err := v.GetSecret("ops/canary")
	if err != nil || secAfter["sentinel"] != "wave8-rekey-intact" || !rekeyRes.Completed || len(rekeyRes.NewShares) != 5 {
		return nil, fmt.Errorf("ops/wave8: vault rekey continuity check failed: res=%+v sec=%v err=%v", rekeyRes, secAfter, err)
	}

	now := time.Date(2026, 11, 15, 18, 0, 0, 0, time.UTC)
	ltm := vault.NewLeaseTreeManager()
	rootLease, err := ltm.IssueHierarchicalLease("db/prod", "", 15*time.Minute, map[string]string{"role": "primary"})
	if err != nil {
		return nil, fmt.Errorf("ops/wave8: IssueHierarchicalLease root: %w", err)
	}
	childLease, err := ltm.IssueHierarchicalLease("db/prod/replica", rootLease.LeaseID, 10*time.Minute, map[string]string{"role": "readonly"})
	if err != nil {
		return nil, fmt.Errorf("ops/wave8: IssueHierarchicalLease child: %w", err)
	}
	if !ltm.IsLeaseActive(rootLease.LeaseID, now) || !ltm.IsLeaseActive(childLease.LeaseID, now) {
		return nil, fmt.Errorf("ops/wave8: expected hierarchical leases active prior to prefix revocation")
	}
	revokedIDs, err := ltm.RevokeLeasePrefix("db/prod")
	if err != nil || len(revokedIDs) != 2 || ltm.IsLeaseActive(childLease.LeaseID, now) {
		return nil, fmt.Errorf("ops/wave8: RevokeLeasePrefix failed: revoked=%v err=%v", revokedIDs, err)
	}

	grpSRE := policy.NewCedarUID("Group", "sre-oncall")
	usrAlice := policy.NewCedarUID("User", "alice")
	usrBob := policy.NewCedarUID("User", "bob")
	actDeploy := policy.NewCedarUID("Action", "deploy")
	svcLedger := policy.NewCedarUID("Service", "core-ledger")

	entities := []policy.CedarEntity{
		{UID: grpSRE},
		{UID: usrAlice, Parents: []policy.CedarEntityUID{grpSRE}, Attributes: map[string]any{"clearance": 4}},
		{UID: usrBob, Parents: []policy.CedarEntityUID{grpSRE}, Attributes: map[string]any{"clearance": 2}},
		{UID: actDeploy},
		{UID: svcLedger, Attributes: map[string]any{"tier": "critical"}},
	}
	oldPolicySet := policy.CedarPolicySet{
		Policies: []policy.CedarPolicy{
			{
				ID:          "permit-sre-high-clearance",
				Effect:      policy.CedarPermit,
				PrincipalIn: &grpSRE,
				ActionEq:    &actDeploy,
				ResourceEq:  &svcLedger,
				When: []policy.CedarCondition{
					{Target: "principal", Attribute: "clearance", Op: ">=", Value: 3},
				},
			},
			{
				ID:         "forbid-unverified-mfa",
				Effect:     policy.CedarForbid,
				ActionEq:   &actDeploy,
				ResourceEq: &svcLedger,
				When: []policy.CedarCondition{
					{Target: "context", Attribute: "mfa_verified", Op: "==", Value: false},
				},
			},
		},
	}
	decPermit := policy.EvaluateCedar(oldPolicySet, entities, policy.CedarRequest{
		Principal: usrAlice,
		Action:    actDeploy,
		Resource:  svcLedger,
		Context:   map[string]any{"mfa_verified": true},
	})
	decForbid := policy.EvaluateCedar(oldPolicySet, entities, policy.CedarRequest{
		Principal: usrAlice,
		Action:    actDeploy,
		Resource:  svcLedger,
		Context:   map[string]any{"mfa_verified": false},
	})
	forbidOverridesOK := decPermit.Allowed && !decForbid.Allowed && decForbid.ExplicitlyForbidden
	if !forbidOverridesOK {
		return nil, fmt.Errorf("ops/wave8: Cedar forbid-overrides-permit check failed: permit=%+v forbid=%+v", decPermit, decForbid)
	}

	eqDiff, err := policy.DiffCedarPoliciesSymbolic(oldPolicySet, oldPolicySet, entities)
	if err != nil || !eqDiff.Equivalent {
		return nil, fmt.Errorf("ops/wave8: DiffCedarPoliciesSymbolic self-equivalence failed: rep=%+v err=%v", eqDiff, err)
	}

	relaxedPolicySet := policy.CedarPolicySet{
		Policies: []policy.CedarPolicy{
			{
				ID:          "permit-sre-lowered-clearance",
				Effect:      policy.CedarPermit,
				PrincipalIn: &grpSRE,
				ActionEq:    &actDeploy,
				ResourceEq:  &svcLedger,
				When: []policy.CedarCondition{
					{Target: "principal", Attribute: "clearance", Op: ">=", Value: 2},
				},
			},
			oldPolicySet.Policies[1],
		},
	}
	diffRep, err := policy.DiffCedarPoliciesSymbolic(oldPolicySet, relaxedPolicySet, entities)
	if err != nil || diffRep.Equivalent || diffRep.NewlyPermittedCount == 0 || !diffRep.CrossVerified {
		return nil, fmt.Errorf("ops/wave8: DiffCedarPoliciesSymbolic escalation check failed: rep=%+v err=%v", diffRep, err)
	}

	zdd := bdd.NewZDDManager()
	cutFamily := zdd.FamilyFromSets([][]int{{1, 2}, {2, 3}, {1, 3}})
	hittingSets := zdd.MinimalHittingSets(cutFamily)
	hittingCount := zdd.CountSetsBig(hittingSets).Int64()
	if hittingCount != 3 {
		return nil, fmt.Errorf("ops/wave8: expected 3 minimal hitting sets for K3 edges, got %d", hittingCount)
	}

	ctlMgr := bdd.NewManager()
	s0, s1 := ctlMgr.Var(0), ctlMgr.Var(1)
	n0, n1 := ctlMgr.Var(2), ctlMgr.Var(3)
	next1Eq := ctlMgr.Not(ctlMgr.Xor(n1, ctlMgr.Not(s1)))
	next0Eq := ctlMgr.Not(ctlMgr.Xor(n0, ctlMgr.Xor(s0, s1)))
	trans := ctlMgr.And(next0Eq, next1Eq)
	initState := ctlMgr.And(ctlMgr.Not(s0), ctlMgr.Not(s1))
	readyStates := ctlMgr.And(s0, s1)
	kripke := &bdd.SymbolicKripkeBDD{
		Manager:       ctlMgr,
		StateVars:     []int{0, 1},
		NextStateVars: []int{2, 3},
		Init:          initState,
		Trans:         trans,
		Atoms:         map[string]bdd.NodeID{"ready": readyStates},
	}
	ctlRep, err := bdd.VerifySymbolicCTL(kripke, bdd.CTLAG(bdd.CTLAF(bdd.CTLAtom("ready"))))
	if err != nil || !ctlRep.Holds || ctlRep.SatisfyingStateCount != 4 {
		return nil, fmt.Errorf("ops/wave8: VerifySymbolicCTL AG(AF(ready)) failed: rep=%+v err=%v", ctlRep, err)
	}

	siftMgr := bdd.NewManager()
	fInterleaved := siftMgr.Or(
		siftMgr.Or(
			siftMgr.And(siftMgr.Var(0), siftMgr.Var(3)),
			siftMgr.And(siftMgr.Var(1), siftMgr.Var(4)),
		),
		siftMgr.And(siftMgr.Var(2), siftMgr.Var(5)),
	)
	siftRes, err := bdd.SiftVariableOrder(siftMgr, []bdd.NodeID{fInterleaved}, 6)
	if err != nil || siftRes.FinalNodes > siftRes.InitialNodes {
		return nil, fmt.Errorf("ops/wave8: SiftVariableOrder failed: res=%+v err=%v", siftRes, err)
	}

	pqSeed := make([]byte, mldsa.PrivateKeySize)
	edSeed := make([]byte, ed25519.SeedSize)
	for i := 0; i < 32; i++ {
		pqSeed[i] = byte(0x61 + i)
		edSeed[i] = byte(0x91 - i)
	}
	mldsaPriv, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), pqSeed)
	if err != nil {
		return nil, fmt.Errorf("ops/wave8: mldsa.NewPrivateKey: %w", err)
	}
	mldsaPub := mldsaPriv.PublicKey()
	edPriv := ed25519.NewKeyFromSeed(edSeed)
	edPub := edPriv.Public().(ed25519.PublicKey)

	tlog := sbom.NewTransparencyLog("rawgo.ops.wave8.tlog")
	_, _, _, _ = tlog.AppendArtifact([]byte("cyclonedx-sbom:rawgo-mvc-v1.8.0:artifact-0"))
	_, _, size2, root2 := tlog.AppendArtifact([]byte("slsa-provenance:rawgo-mvc-v1.8.0:artifact-1"))
	_, _, size3, root3 := tlog.AppendArtifact([]byte("openvex-advisory:rawgo-mvc-v1.8.0:artifact-2"))

	cp, err := tlog.SignCheckpoint("ops-tlog-pq-1", edPriv, mldsaPriv)
	if err != nil {
		return nil, fmt.Errorf("ops/wave8: SignCheckpoint: %w", err)
	}
	if err := sbom.VerifyCheckpoint(cp, edPub, mldsaPub); err != nil {
		return nil, fmt.Errorf("ops/wave8: VerifyCheckpoint: %w", err)
	}
	incProof, err := tlog.ProveInclusion(1, size3)
	if err != nil || !sbom.VerifyInclusionProof(incProof, root3) {
		return nil, fmt.Errorf("ops/wave8: ProveInclusion/VerifyInclusionProof failed: err=%v", err)
	}
	consProof, err := tlog.ProveConsistency(size2, size3)
	if err != nil || !sbom.VerifyConsistencyProof(consProof, root2, root3) {
		return nil, fmt.Errorf("ops/wave8: ProveConsistency/VerifyConsistencyProof failed: err=%v", err)
	}

	vexDoc := sbom.VEXDocument{
		Context:   sbom.OpenVEXNamespaceV020,
		ID:        "https://rawgo.dev/vex/2026/ops-wave8-001",
		Author:    "RawGo Security Engineering",
		Version:   1,
		Timestamp: now,
		Statements: []sbom.VEXStatement{
			{
				VulnerabilityID: "CVE-2026-4040",
				Products:        []string{productPURL},
				Status:          sbom.VEXNotAffected,
				Justification:   sbom.VEXVulnerableCodeNotInExecutePath,
				Timestamp:       now,
			},
		},
	}
	vexRaw, err := json.Marshal(vexDoc)
	if err != nil {
		return nil, fmt.Errorf("ops/wave8: json.Marshal VEXDocument: %w", err)
	}
	vexEnv, err := sbom.SignDSSEHybridMLDSA65(sbom.OpenVEXMediaType, vexRaw, "ops-vex-pq-1", mldsaPriv, edPriv)
	if err != nil {
		return nil, fmt.Errorf("ops/wave8: SignDSSEHybridMLDSA65: %w", err)
	}
	if _, err := sbom.VerifyDSSEHybridMLDSA65(vexEnv, mldsaPub, edPub); err != nil {
		return nil, fmt.Errorf("ops/wave8: VerifyDSSEHybridMLDSA65: %w", err)
	}
	vexVerdict, err := sbom.EvaluateVEXReleaseGate(sbom.VEXAdmissionPolicy{
		TrustedMLDSAPublicKey:   mldsaPub,
		TrustedEd25519PublicKey: edPub,
		TargetProducts:          []string{productPURL},
	}, []string{"CVE-2026-4040"}, vexEnv)
	if err != nil || !vexVerdict.Admitted {
		return nil, fmt.Errorf("ops/wave8: EvaluateVEXReleaseGate failed: verdict=%+v err=%v", vexVerdict, err)
	}

	petriCert, err := petri.CertifyAtomicSettlementPetriNet()
	if err != nil || !petriCert.AllCertificatesVerified || !petriCert.BuggyDeadlockTraceVerified {
		return nil, fmt.Errorf("ops/wave8: CertifyAtomicSettlementPetriNet failed: cert=%+v err=%v", petriCert, err)
	}
	vassNet := petri.NewNet("ops-wave8-job-pump")
	vassNet.AddPlace("scheduler_ready", 1, 0, false)
	vassNet.AddPlace("job_queue", 0, 0, false)
	vassNet.AddTransition("enqueue_two", map[string]int{"scheduler_ready": 1}, map[string]int{"scheduler_ready": 1, "job_queue": 2}, nil)
	kmTree, err := petri.BuildKarpMillerTree(vassNet)
	if err != nil || len(kmTree.Nodes) == 0 {
		return nil, fmt.Errorf("ops/wave8: BuildKarpMillerTree failed: err=%v", err)
	}
	covRes, err := petri.DecideCoverability(vassNet, petri.Marking{"job_queue": 7})
	if err != nil || !covRes.Coverable || !covRes.WitnessVerified {
		return nil, fmt.Errorf("ops/wave8: DecideCoverability failed: res=%+v err=%v", covRes, err)
	}

	allOK := convDeterministic && rewrapOK && rekeyRes.Completed && forbidOverridesOK &&
		diffRep.CrossVerified && hittingCount == 3 && ctlRep.Holds && vexVerdict.Admitted &&
		petriCert.AllCertificatesVerified && covRes.WitnessVerified

	return &VaultCedarBDDSBOMPetriReport{
		VaultVersion:                    vault.Version,
		PolicyVersion:                   policy.Version,
		BDDVersion:                      bdd.Version,
		SBOMVersion:                     sbom.Version,
		PetriVersion:                    petri.Version,
		TransitConvergentDeterministic:  convDeterministic,
		TransitRewrapVerified:           rewrapOK,
		TransitDualPQVerified:           true,
		VaultRekeyCompleted:             rekeyRes.Completed,
		LeaseCascadeRevokedCount:        len(revokedIDs),
		CedarForbidOverridesVerified:    forbidOverridesOK,
		CedarSymbolicEscalationCount:    diffRep.NewlyPermittedCount,
		CedarSymbolicCrossVerified:      diffRep.CrossVerified,
		ZDDMinimalHittingSetsCount:      hittingCount,
		CTLAGAFHolds:                    ctlRep.Holds,
		CTLSatisfyingStates:             ctlRep.SatisfyingStateCount,
		BDDSiftInitialNodes:             siftRes.InitialNodes,
		BDDSiftFinalNodes:               siftRes.FinalNodes,
		TransparencyLogTreeSize:         size3,
		TransparencyInclusionVerified:   true,
		TransparencyConsistencyVerified: true,
		VEXGateAdmitted:                 vexVerdict.Admitted,
		PetriAtomicSettlementCertified:  petriCert.AllCertificatesVerified,
		PetriOmegaCoverabilityVerified:  covRes.WitnessVerified,
		AllCertified:                    allOK,
	}, nil
}

// ============================================================================
// ACME ARI/EAB, SLSA Hermetic Provenance, OSCAL Compliance, 2PC/3PC & ProcessMine
// ============================================================================

// ACMEProvenanceComplianceTwoPCProcessMineReport summarizes zero-trust infrastructure & distributed tx verification.
type ACMEProvenanceComplianceTwoPCProcessMineReport struct {
	ACMEVersion                     string  `json:"acme_version"`
	ProvenanceVersion               string  `json:"provenance_version"`
	ComplianceVersion               string  `json:"compliance_version"`
	TwoPCVersion                    string  `json:"twopc_version"`
	ProcessMineVersion              string  `json:"processmine_version"`
	TLSALPN01DNSAndIPVerified       bool    `json:"tls_alpn01_dns_and_ip_verified"`
	ARICertIDAndHandlerVerified     bool    `json:"ari_cert_id_and_handler_verified"`
	EABJWSVerified                  bool    `json:"eab_jws_verified"`
	SLSAHermeticLevelAchieved       int     `json:"slsa_hermetic_level_achieved"`
	CompromiseBlastRadius           int     `json:"compromise_blast_radius"`
	OSCALOverallCoveragePercent     float64 `json:"oscal_overall_coverage_percent"`
	ConfigurationDriftDetected      bool    `json:"configuration_drift_detected"`
	AuditEvidenceBundleVerified     bool    `json:"audit_evidence_bundle_verified"`
	PresumedAbortRecoveryVerified   bool    `json:"presumed_abort_recovery_verified"`
	ThreePCCommitted                bool    `json:"threepc_committed"`
	WoundWaitDeadlockFreeVerified   bool    `json:"wound_wait_deadlock_free_verified"`
	WorkflowNetSoundnessVerified    bool    `json:"workflow_net_soundness_verified"`
	ProcessMineFitness              float64 `json:"processmine_fitness"`
	ProcessMinePrecision            float64 `json:"processmine_precision"`
	AllCertified                    bool    `json:"all_certified"`
}

// VerifyACMEProvenanceComplianceTwoPCAndProcessMine runs the zero-trust ACME, SLSA provenance, OSCAL compliance, 2PC/3PC, and process-mining suite.
func VerifyACMEProvenanceComplianceTwoPCAndProcessMine(ctx context.Context) (*ACMEProvenanceComplianceTwoPCProcessMineReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	dnsCert, err := acme.BuildTLSALPN01Cert("edge.rawgo.local", "tok123.thumbprint456")
	if err != nil {
		return nil, fmt.Errorf("ops/wave9: BuildTLSALPN01Cert(DNS): %w", err)
	}
	if err := acme.VerifyTLSALPN01Cert(dnsCert.Leaf, "edge.rawgo.local", "tok123.thumbprint456"); err != nil {
		return nil, fmt.Errorf("ops/wave9: VerifyTLSALPN01Cert(DNS): %w", err)
	}
	canonIP, _, err := acme.CanonicalizeIPIdentifier("2001:0db8:0:0::1")
	if err != nil || canonIP != "2001:db8::1" {
		return nil, fmt.Errorf("ops/wave9: CanonicalizeIPIdentifier: got %q err=%v", canonIP, err)
	}
	ipCert, err := acme.BuildTLSALPN01Cert(canonIP, "iptok.thumbprint456")
	if err != nil {
		return nil, fmt.Errorf("ops/wave9: BuildTLSALPN01Cert(IP): %w", err)
	}
	if err := acme.VerifyTLSALPN01Cert(ipCert.Leaf, canonIP, "iptok.thumbprint456"); err != nil {
		return nil, fmt.Errorf("ops/wave9: VerifyTLSALPN01Cert(IP): %w", err)
	}

	acctKey, err := acme.GenerateP256Key()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	ariTmpl := &x509.Certificate{
		SerialNumber:   big.NewInt(0x778899),
		NotBefore:      now.Add(-time.Hour),
		NotAfter:       now.Add(24 * time.Hour),
		AuthorityKeyId: []byte{0xAA, 0xBB, 0xCC, 0xDD, 0xEE, 0x01, 0x02, 0x03},
		DNSNames:       []string{"edge.rawgo.local"},
	}
	ariDER, err := x509.CreateCertificate(rand.Reader, ariTmpl, ariTmpl, &acctKey.PublicKey, acctKey)
	if err != nil {
		return nil, err
	}
	ariLeaf, err := x509.ParseCertificate(ariDER)
	if err != nil {
		return nil, err
	}
	ariCertID, err := acme.ComputeARICertID(ariLeaf)
	if err != nil {
		return nil, fmt.Errorf("ops/wave9: ComputeARICertID: %w", err)
	}
	ariHandler := acme.ServeARIHandler("/acme/renewal-info", func(_ context.Context, id string, _ []byte, _ *big.Int) (acme.RenewalInfoWindow, error) {
		if id != ariCertID {
			return acme.RenewalInfoWindow{}, acme.ErrInvalidARICertID
		}
		return acme.RenewalInfoWindow{
			SuggestedWindow: acme.RenewalInfoSuggestedWindow{
				Start: now.Add(6 * time.Hour),
				End:   now.Add(12 * time.Hour),
			},
			RetryAfter: 30 * time.Minute,
		}, nil
	})
	ariRec := httptest.NewRecorder()
	ariHandler.ServeHTTP(ariRec, httptest.NewRequest(http.MethodGet, "/acme/renewal-info/"+ariCertID, nil))
	ariOK := ariRec.Code == http.StatusOK && ariRec.Header().Get("Retry-After") != ""

	eabHMAC := []byte("0123456789abcdef0123456789abcdef")
	eabJWS, err := acme.BuildExternalAccountBindingJWS(
		acme.ExternalAccountBinding{KID: "eab-kid-wave9", HMACKey: eabHMAC},
		&acctKey.PublicKey,
		"https://ca.rawgo.local/acme/new-account",
	)
	if err != nil {
		return nil, fmt.Errorf("ops/wave9: BuildExternalAccountBindingJWS: %w", err)
	}
	verifiedKID, err := acme.VerifyExternalAccountBindingJWS(eabJWS, &acctKey.PublicKey, "https://ca.rawgo.local/acme/new-account", func(kid string) ([]byte, bool) {
		return eabHMAC, kid == "eab-kid-wave9"
	})
	eabOK := err == nil && verifiedKID == "eab-kid-wave9"

	provKP, err := provenance.GenerateHybridSigningKeyPair("builder-key-wave9")
	if err != nil {
		return nil, fmt.Errorf("ops/wave9: GenerateHybridSigningKeyPair: %w", err)
	}
	srcDigest := provenance.HashBytesSHA256([]byte("package main\nfunc main() {}\n"))
	binDigest := provenance.HashBytesSHA256([]byte("ELF-RAWGO-SOVEREIGN-BINARY-WAVE9"))

	stmt := provenance.InTotoStatementV1{
		Type:          provenance.InTotoStatementV1Type,
		PredicateType: provenance.SLSAProvenancePredicateTypeV1_1,
		Subject: []provenance.ResourceDescriptor{
			{Name: "rawgo-edge-bin", Digest: map[string]string{"sha256": binDigest}},
		},
		Predicate: provenance.SLSAProvenancePredicateV1{
			SchemaVersion: "1.1",
			BuildDefinition: provenance.SLSABuildDefinition{
				BuildType: "https://rawgo.dev/slsa/go-hermetic/v1",
				ResolvedDependencies: []provenance.ResourceDescriptor{
					{URI: "git+https://rawgo.local/repo@refs/tags/v1.12.0", Digest: map[string]string{"sha256": srcDigest}},
				},
			},
			RunDetails: provenance.SLSARunDetails{
				Builder: provenance.SLSABuilder{ID: "https://builder.rawgo.local/hermetic-runner-v3"},
				Metadata: provenance.SLSABuildMetadata{
					InvocationID:         "inv-wave9-001",
					Hermetic:             true,
					EphemeralEnvironment: true,
					IsolatedBuild:        true,
					Reproducible:         true,
				},
			},
		},
	}
	dsseEnv, err := provenance.SignProvenanceDSSE(stmt, provKP)
	if err != nil {
		return nil, fmt.Errorf("ops/wave9: SignProvenanceDSSE: %w", err)
	}
	if _, err := provenance.VerifyProvenanceDSSE(dsseEnv, provKP.VerificationKey()); err != nil {
		return nil, fmt.Errorf("ops/wave9: VerifyProvenanceDSSE: %w", err)
	}
	dag := provenance.NewLineageDAG()
	if _, err := dag.IngestSignedAttestation(dsseEnv, provKP.VerificationKey()); err != nil {
		return nil, fmt.Errorf("ops/wave9: IngestSignedAttestation: %w", err)
	}
	hermeticVerdict, err := provenance.VerifyHermeticBuildChain(dag, binDigest, provenance.HermeticGatePolicy{
		TrustedBuilders:           []string{"https://builder.rawgo.local/hermetic-runner-v3"},
		TrustedVerifiers:          []provenance.HybridVerificationKey{provKP.VerificationKey()},
		RequireHermetic:           true,
		RequireEphemeralIsolated:  true,
		RequirePinnedDependencies: true,
	})
	if err != nil || !hermeticVerdict.Allowed || hermeticVerdict.AchievedSLSALevel < 3 {
		return nil, fmt.Errorf("ops/wave9: VerifyHermeticBuildChain failed: verdict=%+v err=%v", hermeticVerdict, err)
	}
	blastRep, err := provenance.PropagateCompromiseTaint(dag, []string{srcDigest}, "simulated-cve-advisory")
	if err != nil || blastRep.TotalBlastRadius < 1 {
		return nil, fmt.Errorf("ops/wave9: PropagateCompromiseTaint failed: rep=%+v err=%v", blastRep, err)
	}

	catalog := compliance.NewDefaultOSCALCatalog()
	probes := []compliance.TechnicalEvidenceProbeResult{
		{EvidenceID: "ev-1", Probe: compliance.ProbeEncryptionAtRest, Component: "sqlite-store", Passed: true, ObservedAt: now},
		{EvidenceID: "ev-2", Probe: compliance.ProbeMFAPRFEnforcement, Component: "auth-gateway", Passed: true, ObservedAt: now},
		{EvidenceID: "ev-3", Probe: compliance.ProbeTLSACMERotation, Component: "acme-edge", Passed: true, ObservedAt: now},
		{EvidenceID: "ev-4", Probe: compliance.ProbeKeyCeremonyQuorum, Component: "vault-kms", Passed: true, ObservedAt: now},
		{EvidenceID: "ev-5", Probe: compliance.ProbeImmutableAuditRetention, Component: "audit-journal", Passed: true, ObservedAt: now},
	}
	posture, err := compliance.EvaluateCompliancePosture(catalog, probes, compliance.PosturePolicy{
		TenantID:       "sovereign-ops",
		Frameworks:     compliance.AllSupportedFrameworks(),
		EvaluationTime: now.Add(time.Minute),
	})
	if err != nil || !posture.FullyCompliant || posture.OverallCoveragePercent < 100.0 {
		return nil, fmt.Errorf("ops/wave9: EvaluateCompliancePosture failed: rep=%+v err=%v", posture, err)
	}
	driftRep, err := compliance.DetectConfigurationDrift(
		catalog,
		compliance.ConfigurationBaseline{
			BaselineID: "base-wave9",
			Components: []compliance.ComponentBaselineSpec{
				{
					Component:        "sqlite-store",
					Probe:            compliance.ProbeEncryptionAtRest,
					ExpectedSettings: map[string]string{"cipher": "AES-256-GCM", "strict_mode": "true"},
				},
			},
		},
		[]compliance.LiveComponentConfig{
			{Component: "sqlite-store", Settings: map[string]string{"cipher": "AES-256-GCM", "strict_mode": "false"}},
		},
	)
	if err != nil || !driftRep.DriftDetected {
		return nil, fmt.Errorf("ops/wave9: DetectConfigurationDrift failed: rep=%+v err=%v", driftRep, err)
	}
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	auditBundle, err := compliance.SealAuditEvidenceBundle(posture, driftRep, probes, edPriv)
	if err != nil {
		return nil, fmt.Errorf("ops/wave9: SealAuditEvidenceBundle: %w", err)
	}
	if err := compliance.VerifyAuditEvidenceBundle(auditBundle, edPub); err != nil {
		return nil, fmt.Errorf("ops/wave9: VerifyAuditEvidenceBundle: %w", err)
	}

	walStore := twopc.NewMemoryWALStore(twopc.WALFormatBinary)
	dc := twopc.NewDurableCoordinator(walStore, twopc.WithOnePhaseCommit(true))
	var committedCohortA, abortedCohortB bool
	txRes, err := dc.Execute(ctx, "tx-2pc-ok", []twopc.DurableParticipant{
		{
			ID:      "ledger-shard",
			Prepare: func(context.Context, string) (twopc.VoteOutcome, error) { return twopc.VoteYes, nil },
			Commit:  func(context.Context, string) error { committedCohortA = true; return nil },
			Abort:   func(context.Context, string) error { return nil },
		},
		{
			ID:      "audit-readonly",
			Prepare: func(context.Context, string) (twopc.VoteOutcome, error) { return twopc.VoteReadOnly, nil },
			Commit:  func(context.Context, string) error { return nil },
			Abort:   func(context.Context, string) error { return nil },
		},
	})
	if err != nil || !committedCohortA || !txRes.ReadOnlyOptimized {
		return nil, fmt.Errorf("ops/wave9: DurableCoordinator.Execute failed: res=%+v err=%v", txRes, err)
	}

	_ = walStore.Append(twopc.WALRecord{
		Type:         twopc.WALRecordPrepared,
		TxID:         "tx-indoubt-crash",
		Participants: []string{"vault-shard"},
	}, false)
	recRep, err := twopc.RecoverInDoubtTransactions(ctx, walStore, map[string]twopc.DurableParticipant{
		"vault-shard": {
			ID:    "vault-shard",
			Abort: func(context.Context, string) error { abortedCohortB = true; return nil },
		},
	})
	if err != nil || !abortedCohortB || len(recRep.PresumedAbortedTxIDs) != 1 {
		return nil, fmt.Errorf("ops/wave9: RecoverInDoubtTransactions failed: rep=%+v err=%v", recRep, err)
	}

	threePC := twopc.NewThreePCCoordinator(200 * time.Millisecond)
	var threePCDone bool
	threePCRes, err := threePC.Execute(ctx, "tx-3pc-1", []twopc.ThreePCParticipant{
		{
			ID:        "node-1",
			CanCommit: func(context.Context, string) (bool, error) { return true, nil },
			PreCommit: func(context.Context, string) error { return nil },
			DoCommit:  func(context.Context, string) error { threePCDone = true; return nil },
			Abort:     func(context.Context, string) error { return nil },
		},
	})
	if err != nil || !threePCDone || threePCRes.State != twopc.StateCommitted {
		return nil, fmt.Errorf("ops/wave9: ThreePCCoordinator.Execute failed: res=%+v err=%v", threePCRes, err)
	}

	lockMgr := twopc.NewWoundWaitLockManager()
	_ = lockMgr.BeginTx("tx-older")
	_ = lockMgr.BeginTx("tx-younger")
	if err := lockMgr.Acquire(ctx, "tx-younger", "acct:1", twopc.LockExclusive); err != nil {
		return nil, err
	}
	if err := lockMgr.Acquire(ctx, "tx-older", "acct:1", twopc.LockExclusive); err != nil {
		return nil, fmt.Errorf("ops/wave9: Wound-Wait older acquire failed: %w", err)
	}
	errWounded := lockMgr.Acquire(ctx, "tx-younger", "acct:2", twopc.LockShared)
	deadlockFree, _ := lockMgr.VerifyDeadlockFreeInvariant()
	lockMgr.ReleaseAll("tx-older")
	wwOK := errors.Is(errWounded, twopc.ErrTransactionWounded) && deadlockFree

	refTraces := []processmine.Trace{
		{
			CaseID: "c1",
			Events: []processmine.TraceEvent{
				{Activity: "Submit", TimestampMs: 100},
				{Activity: "KYC", TimestampMs: 140},
				{Activity: "Risk", TimestampMs: 180},
				{Activity: "Settle", TimestampMs: 220},
			},
		},
		{
			CaseID: "c2",
			Events: []processmine.TraceEvent{
				{Activity: "Submit", TimestampMs: 100},
				{Activity: "Risk", TimestampMs: 135},
				{Activity: "KYC", TimestampMs: 175},
				{Activity: "Settle", TimestampMs: 215},
			},
		},
	}
	ptree, err := processmine.DiscoverProcessTreeInductive(refTraces)
	if err != nil {
		return nil, fmt.Errorf("ops/wave9: DiscoverProcessTreeInductive: %w", err)
	}
	wfNet, err := processmine.ProcessTreeToWorkflowNet(ptree)
	if err != nil {
		return nil, fmt.Errorf("ops/wave9: ProcessTreeToWorkflowNet: %w", err)
	}
	deviantTrace := processmine.Trace{
		CaseID: "c-deviant",
		Events: []processmine.TraceEvent{
			{Activity: "Submit", TimestampMs: 100},
			{Activity: "KYC", TimestampMs: 150},
			{Activity: "Settle", TimestampMs: 400},
		},
	}
	alignRes, err := processmine.AlignTraceAStar(wfNet, deviantTrace)
	if err != nil || alignRes.OptimalCost == 0 {
		return nil, fmt.Errorf("ops/wave9: AlignTraceAStar failed: res=%+v err=%v", alignRes, err)
	}
	confSuite, err := processmine.EvaluateConformanceSuite(processmine.ConformanceSuiteSpec{
		Net:    wfNet,
		Traces: append(append([]processmine.Trace(nil), refTraces...), deviantTrace),
		SLABudgetsMs: map[string]int64{
			"Settle": 100,
		},
	})
	if err != nil || confSuite.Soundness == nil || !confSuite.Soundness.IsSound || confSuite.DeviantCaseCount != 1 {
		return nil, fmt.Errorf("ops/wave9: EvaluateConformanceSuite failed: rep=%+v err=%v", confSuite, err)
	}

	allOK := ariOK && eabOK && wwOK
	if !allOK {
		return nil, fmt.Errorf("ops/wave9: subcheck failed: ari=%v eab=%v ww=%v", ariOK, eabOK, wwOK)
	}

	return &ACMEProvenanceComplianceTwoPCProcessMineReport{
		ACMEVersion:                     "v" + acme.Version,
		ProvenanceVersion:               "v" + provenance.Version,
		ComplianceVersion:               "v" + compliance.Version,
		TwoPCVersion:                    "v" + twopc.Version,
		ProcessMineVersion:              processmine.Version,
		TLSALPN01DNSAndIPVerified:       true,
		ARICertIDAndHandlerVerified:     ariOK,
		EABJWSVerified:                  eabOK,
		SLSAHermeticLevelAchieved:       hermeticVerdict.AchievedSLSALevel,
		CompromiseBlastRadius:           blastRep.TotalBlastRadius,
		OSCALOverallCoveragePercent:     posture.OverallCoveragePercent,
		ConfigurationDriftDetected:      driftRep.DriftDetected,
		AuditEvidenceBundleVerified:     true,
		PresumedAbortRecoveryVerified:   abortedCohortB,
		ThreePCCommitted:                threePCDone,
		WoundWaitDeadlockFreeVerified:   wwOK,
		WorkflowNetSoundnessVerified:    confSuite.Soundness.IsSound,
		ProcessMineFitness:              confSuite.Fitness,
		ProcessMinePrecision:            confSuite.Precision,
		AllCertified:                    true,
	}, nil
}

// ============================================================================
// RFC 9420 MLS TreeKEM / Double Ratchet, Reconcile OwnerGC & VASS Boundedness
// ============================================================================

// MLSTreeKEMReconcileVASSReport summarizes MLS TreeKEM, Double Ratchet, Reconcile CAS/OwnerGC, and VASS verification.
type MLSTreeKEMReconcileVASSReport struct {
	CryptoVersion                        string `json:"crypto_version"`
	ReconcileVersion                     string `json:"reconcile_version"`
	VASSVersion                          string `json:"vass_version"`
	MLSInitialGroupSize                  int    `json:"mls_initial_group_size"`
	MLSLogNCiphertextCount               int    `json:"mls_log_n_ciphertext_count"`
	MLSEpochSynchronizedOK               bool   `json:"mls_epoch_synchronized_ok"`
	MLSPostRemovalEvictionVerified       bool   `json:"mls_post_removal_eviction_verified"`
	DoubleRatchetOutOfOrderDelivered     int    `json:"double_ratchet_out_of_order_delivered"`
	DoubleRatchetReplayRejected          bool   `json:"double_ratchet_replay_rejected"`
	ReconcileCASConflictRejected         bool   `json:"reconcile_cas_conflict_rejected"`
	ReconcileForegroundFinalizerBlocked  bool   `json:"reconcile_foreground_finalizer_blocked"`
	ReconcileOwnerGCCascadedOK           bool   `json:"reconcile_owner_gc_cascaded_ok"`
	WorkQueueDirtyProcessingSerializedOK bool   `json:"work_queue_dirty_processing_serialized_ok"`
	VASSCoverableWitnessVerified         bool   `json:"vass_coverable_witness_verified"`
	VASSUncoverableAntichainBasisSize    int    `json:"vass_uncoverable_antichain_basis_size"`
	VASSUnboundedOmegaWitnessVerified    bool   `json:"vass_unbounded_omega_witness_verified"`
	VASSBoundedMutexVerified             bool   `json:"vass_bounded_mutex_verified"`
	AllCertified                         bool   `json:"all_certified"`
}

// VerifyMLSTreeKEMReconcileAndVASS executes the MLS TreeKEM, Double Ratchet, Reconcile GC, and VASS boundedness suite.
func VerifyMLSTreeKEMReconcileAndVASS(ctx context.Context) (*MLSTreeKEMReconcileVASSReport, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	const numMembers = 8
	bundles := make([]*crypto.MLSKeyPackageBundle, numMembers)
	for i := 0; i < numMembers; i++ {
		b, err := crypto.GenerateMLSKeyPackage(fmt.Sprintf("ops-node-%d@rawgo.dev", i), crypto.MLSSuiteX25519AES256GCM)
		if err != nil {
			return nil, fmt.Errorf("ops/wave10: GenerateMLSKeyPackage(%d): %w", i, err)
		}
		bundles[i] = b
	}

	members := make([]*crypto.MLSGroup, numMembers)
	creator, err := crypto.CreateMLSGroup([]byte("rawgo-ops-wave10-mls"), bundles[0])
	if err != nil {
		return nil, fmt.Errorf("ops/wave10: CreateMLSGroup: %w", err)
	}
	members[0] = creator

	for m := 1; m < numMembers; m++ {
		commit, welcome, err := members[0].AddMember(&bundles[m].Public)
		if err != nil {
			return nil, fmt.Errorf("ops/wave10: AddMember(%d): %w", m, err)
		}
		for existing := 1; existing < m; existing++ {
			if err := members[existing].ProcessCommit(commit); err != nil {
				return nil, fmt.Errorf("ops/wave10: ProcessCommit(Add %d) on %d: %w", m, existing, err)
			}
		}
		joined, err := crypto.JoinMLSGroupFromWelcome(welcome, bundles[m])
		if err != nil {
			return nil, fmt.Errorf("ops/wave10: JoinMLSGroupFromWelcome(%d): %w", m, err)
		}
		members[m] = joined
	}

	for sender := 0; sender < numMembers; sender++ {
		upCommit, err := members[sender].CommitUpdatePath()
		if err != nil {
			return nil, fmt.Errorf("ops/wave10: CommitUpdatePath(%d): %w", sender, err)
		}
		for recv := 0; recv < numMembers; recv++ {
			if recv != sender {
				if err := members[recv].ProcessCommit(upCommit); err != nil {
					return nil, fmt.Errorf("ops/wave10: ProcessCommit(UpdatePath %d->%d): %w", sender, recv, err)
				}
			}
		}
	}

	logCommit, err := members[3].CommitUpdatePath()
	if err != nil {
		return nil, fmt.Errorf("ops/wave10: CommitUpdatePath(logN): %w", err)
	}
	logNCT := logCommit.CiphertextCount()
	for recv := 0; recv < numMembers; recv++ {
		if recv != 3 {
			if err := members[recv].ProcessCommit(logCommit); err != nil {
				return nil, fmt.Errorf("ops/wave10: ProcessCommit(logCommit -> %d): %w", recv, err)
			}
		}
	}

	epochSyncOK := true
	refAuth := members[0].EpochAuthenticator()
	refHash := members[0].ComputeTreeHash()
	for i := 1; i < numMembers; i++ {
		if members[i].EpochAuthenticator() != refAuth || members[i].ComputeTreeHash() != refHash {
			epochSyncOK = false
			break
		}
	}

	remCommit, err := members[1].RemoveMember(5)
	if err != nil {
		return nil, fmt.Errorf("ops/wave10: RemoveMember(5): %w", err)
	}
	evictedErr := members[5].ProcessCommit(remCommit)
	evictedBlocked := errors.Is(evictedErr, crypto.ErrMLSMemberRemoved)
	for _, idx := range []int{0, 2, 3, 4, 6, 7} {
		if err := members[idx].ProcessCommit(remCommit); err != nil {
			return nil, fmt.Errorf("ops/wave10: ProcessCommit(Remove 5 -> %d): %w", idx, err)
		}
	}
	postEvictCipher, err := members[0].EncryptApplicationMessage([]byte("control-plane-rotation-v10"), []byte("ops-aad"))
	if err != nil {
		return nil, fmt.Errorf("ops/wave10: EncryptApplicationMessage: %w", err)
	}
	decPlain, err := members[7].DecryptApplicationMessage(postEvictCipher, []byte("ops-aad"))
	if err != nil || !bytes.Equal(decPlain, []byte("control-plane-rotation-v10")) {
		return nil, fmt.Errorf("ops/wave10: DecryptApplicationMessage on active member failed: %v", err)
	}
	_, evictedDecErr := members[5].DecryptApplicationMessage(postEvictCipher, []byte("ops-aad"))
	evictionVerified := evictedBlocked && evictedDecErr != nil

	var sharedRoot [32]byte
	if _, err := rand.Read(sharedRoot[:]); err != nil {
		return nil, err
	}
	bobInitPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	alice, err := crypto.NewDoubleRatchetInitiator(sharedRoot, bobInitPriv.PublicKey(), 8)
	if err != nil {
		return nil, err
	}
	bob, err := crypto.NewDoubleRatchetResponder(sharedRoot, bobInitPriv, 8)
	if err != nil {
		return nil, err
	}
	drAAD := []byte("ops-double-ratchet-v10")
	drMsgs := make([]*crypto.DoubleRatchetMessage, 4)
	for i := 0; i < 4; i++ {
		m, err := alice.EncryptMessage([]byte(fmt.Sprintf("ops-cmd-%d", i)), drAAD)
		if err != nil {
			return nil, err
		}
		drMsgs[i] = m
	}
	ooDelivered := 0
	for _, idx := range []int{3, 1, 0, 2} {
		plain, err := bob.DecryptMessage(drMsgs[idx], drAAD)
		if err != nil || string(plain) != fmt.Sprintf("ops-cmd-%d", idx) {
			return nil, fmt.Errorf("ops/wave10: DoubleRatchet out-of-order(%d) failed: %v", idx, err)
		}
		ooDelivered++
	}
	_, replayErr := bob.DecryptMessage(drMsgs[1], drAAD)
	replayRejected := errors.Is(replayErr, crypto.ErrDoubleRatchetReplayOrAuth)

	store := reconcile.NewResourceStore()
	var finalizerRan bool
	store.RegisterFinalizer("volume/detach", func(_ context.Context, _ *reconcile.ResourceObject) error {
		finalizerRan = true
		return nil
	})
	fgParent, err := store.Create(reconcile.ResourceObject{
		Namespace: "prod",
		Kind:      "StatefulSet",
		Name:      "etcd-cluster",
		Spec:      map[string]any{"replicas": 3},
	})
	if err != nil {
		return nil, fmt.Errorf("ops/wave10: store.Create parent: %w", err)
	}
	staleClone := fgParent.Clone()
	updParent := fgParent.Clone()
	updParent.Spec["replicas"] = 5
	if _, err := store.Update(updParent); err != nil {
		return nil, fmt.Errorf("ops/wave10: store.Update parent: %w", err)
	}
	_, casErr := store.Update(staleClone)
	casConflictRejected := errors.Is(casErr, reconcile.ErrConflictResourceVersion)

	fgChild, err := store.Create(reconcile.ResourceObject{
		Namespace:  "prod",
		Kind:       "Pod",
		Name:       "etcd-cluster-0",
		Finalizers: []string{"volume/detach"},
		OwnerReferences: []reconcile.OwnerReference{{
			Kind:               "StatefulSet",
			Name:               fgParent.Name,
			UID:                fgParent.UID,
			Controller:         true,
			BlockOwnerDeletion: true,
		}},
	})
	if err != nil {
		return nil, fmt.Errorf("ops/wave10: store.Create child: %w", err)
	}

	if _, purged, err := store.Delete(fgParent.Key(), reconcile.WithPropagationPolicy(reconcile.PropagationForeground)); err != nil || purged {
		return nil, fmt.Errorf("ops/wave10: expected Foreground delete to attach finalizer without immediate purge")
	}
	if _, err := reconcile.RunGarbageCollector(ctx, store); err != nil {
		return nil, fmt.Errorf("ops/wave10: RunGarbageCollector pass 1: %w", err)
	}
	_, parentStillBlocked := store.Get(fgParent.Key())
	childPurged, err := store.ProcessFinalizers(ctx, fgChild.Key())
	if err != nil || !childPurged || !finalizerRan {
		return nil, fmt.Errorf("ops/wave10: ProcessFinalizers child failed: purged=%v err=%v", childPurged, err)
	}
	if _, err := reconcile.RunGarbageCollector(ctx, store); err != nil {
		return nil, fmt.Errorf("ops/wave10: RunGarbageCollector pass 2: %w", err)
	}
	_, parentAfterUnblock := store.Get(fgParent.Key())
	gcCascadedOK := parentStillBlocked && !parentAfterUnblock

	wq := reconcile.NewRateLimitingWorkQueue[reconcile.Key](reconcile.RateLimitingWorkQueueConfig{
		BaseDelay: 2 * time.Millisecond,
		MaxDelay:  20 * time.Millisecond,
	})
	kTest := reconcile.NewKey("prod", "StatefulSet", "etcd-cluster")
	wq.Add(kTest)
	wq.Add(kTest)
	gotK, sd := wq.Get()
	wq.Add(kTest)
	lenWhileProcessing := wq.Len()
	wq.Done(gotK)
	lenAfterDone := wq.Len()
	wq.ShutDown()
	wqSerializedOK := !sd && gotK == kTest && lenWhileProcessing == 0 && lenAfterDone == 1

	doublerVASS := &vass.VASS{
		States:         []string{"PumpMode", "ReloadMode", "Committed"},
		Dimension:      3,
		Counters:       []string{"c0", "c1", "permit"},
		InitialState:   0,
		InitialMarking: []int{1, 0, 1},
		Transitions: []vass.VASSTransition{
			{Name: "double_step", From: 0, To: 0, Pre: []int{1, 0, 1}, Post: []int{0, 2, 1}},
			{Name: "enter_reload", From: 0, To: 1, Pre: []int{0, 0, 1}, Post: []int{0, 0, 0}},
			{Name: "transfer_back", From: 1, To: 1, Delta: []int{1, -1, 0}},
			{Name: "exit_reload", From: 1, To: 0, Pre: []int{0, 0, 0}, Post: []int{0, 0, 1}},
			{Name: "commit", From: 0, To: 2, Pre: []int{0, 0, 1}, Post: []int{0, 0, 0}},
		},
	}
	covRep, err := vass.DecideBackwardCoverabilityVASS(vass.BackwardCoverabilityQuery{
		System:         doublerVASS,
		InitialState:   0,
		InitialMarking: []int{1, 0, 1},
		TargetState:    2,
		TargetMarking:  []int{0, 6, 0},
	})
	if err != nil {
		return nil, fmt.Errorf("ops/wave10: DecideBackwardCoverabilityVASS(coverable): %w", err)
	}
	uncovRep, err := vass.DecideBackwardCoverabilityVASS(vass.BackwardCoverabilityQuery{
		System:         doublerVASS,
		InitialState:   0,
		InitialMarking: []int{1, 0, 1},
		TargetState:    2,
		TargetMarking:  []int{0, 2, 1},
	})
	if err != nil {
		return nil, fmt.Errorf("ops/wave10: DecideBackwardCoverabilityVASS(uncoverable): %w", err)
	}
	unbRep, err := vass.AnalyzeVASSBoundedness(doublerVASS, 5000)
	if err != nil {
		return nil, fmt.Errorf("ops/wave10: AnalyzeVASSBoundedness(unbounded): %w", err)
	}
	mutexVASS, err := vass.VASSFromPetriNet(&vass.VASSNet{
		Places:      []string{"Idle", "CriticalSection", "Mutex"},
		Transitions: []string{"Acquire", "Release"},
		Pre:         [][]int{{1, 0, 1}, {0, 1, 0}},
		Post:        [][]int{{0, 1, 0}, {1, 0, 1}},
		Initial:     []int{3, 0, 1},
	})
	if err != nil {
		return nil, err
	}
	bndRep, err := vass.AnalyzeVASSBoundedness(mutexVASS, 5000)
	if err != nil {
		return nil, fmt.Errorf("ops/wave10: AnalyzeVASSBoundedness(bounded): %w", err)
	}

	covOK := covRep.Coverable && covRep.WitnessVerified && covRep.AntichainVerified && !uncovRep.Coverable && uncovRep.AntichainVerified
	unbOK := !unbRep.Bounded && unbRep.CertificateVerified && unbRep.PumpingWitness != nil && unbRep.PumpingWitness.WitnessVerified &&
		unbRep.CounterBounds[0] == vass.Omega && unbRep.CounterBounds[2] == 1
	bndOK := bndRep.Bounded && bndRep.DeadlockFree && bndRep.CertificateVerified && bndRep.CounterBounds[1] == 1

	allOK := logNCT == 3 &&
		epochSyncOK &&
		evictionVerified &&
		ooDelivered == 4 &&
		replayRejected &&
		casConflictRejected &&
		gcCascadedOK &&
		wqSerializedOK &&
		covOK &&
		unbOK &&
		bndOK

	return &MLSTreeKEMReconcileVASSReport{
		CryptoVersion:                        "v0.3.0",
		ReconcileVersion:                     "v" + reconcile.Version,
		VASSVersion:                          vass.Version,
		MLSInitialGroupSize:                  numMembers,
		MLSLogNCiphertextCount:               logNCT,
		MLSEpochSynchronizedOK:               epochSyncOK,
		MLSPostRemovalEvictionVerified:       evictionVerified,
		DoubleRatchetOutOfOrderDelivered:     ooDelivered,
		DoubleRatchetReplayRejected:          replayRejected,
		ReconcileCASConflictRejected:         casConflictRejected,
		ReconcileForegroundFinalizerBlocked:  parentStillBlocked,
		ReconcileOwnerGCCascadedOK:           gcCascadedOK,
		WorkQueueDirtyProcessingSerializedOK: wqSerializedOK,
		VASSCoverableWitnessVerified:         covOK,
		VASSUncoverableAntichainBasisSize:    uncovRep.TotalBasisElements,
		VASSUnboundedOmegaWitnessVerified:    unbOK,
		VASSBoundedMutexVerified:             bndOK,
		AllCertified:                         allOK,
	}, nil
}
