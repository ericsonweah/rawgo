package ops

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/mldsa"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/bdd"
	"github.com/ericsonweah/rawgo/primitives/petri"
	"github.com/ericsonweah/rawgo/primitives/policy"
	"github.com/ericsonweah/rawgo/primitives/sbom"
	"github.com/ericsonweah/rawgo/primitives/vault"
)

// VaultCedarBDDSBOMPetriRequest configures optional parameters for the Operations Wave 8 verification endpoint.
type VaultCedarBDDSBOMPetriRequest struct {
	TransitKeyName string `json:"transit_key_name,omitempty"`
	ProductPURL    string `json:"product_purl,omitempty"`
}

// VaultCedarBDDSBOMPetriReport summarizes end-to-end verification of Operations Pack Wave 8:
//   - vault v0.2.0 (TransitEngine convergent AES-GCM + RewrapCiphertext + Dual ML-DSA-65/Ed25519 signing, Shamir root rekey, LeaseTreeManager cascade revocation)
//   - policy v0.2.0 (Cedar entity-DAG forbid-overrides-permit evaluation + symbolic ROBDD equivalence/escalation diffing)
//   - bdd v0.2.0 (ZDD MinimalHittingSets + SymbolicKripkeBDD CTL AG(AF(ready)) fixpoint + Rudell SiftVariableOrder)
//   - sbom v0.2.0 (RFC 9162 Merkle TransparencyLog checkpoints/inclusion/consistency + Hybrid ML-DSA-65 DSSE OpenVEX release gate)
//   - petri v0.2.0 (CertifyAtomicSettlementPetriNet Commoner siphon-trap, Farkas P/T invariants, Karp-Miller coverability)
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

// VerifyVaultCedarBDDSBOMAndPetri runs the Operations Pack Wave 8 formal security, policy, supply-chain, and Petri-net suite.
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

	// 1. Vault v0.2.0: TransitEngine (convergent + key rotation/rewrap + dual ML-DSA-65/Ed25519) + Rekey + LeaseTreeManager.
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

	// 2. Policy v0.2.0: Cedar entity-DAG forbid-overrides-permit + symbolic ROBDD equivalence & escalation synthesis.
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

	// 3. BDD v0.2.0: ZDD MinimalHittingSets + SymbolicKripkeBDD CTL AG(AF(ready)) + SiftVariableOrder.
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
	// Deterministic 4-state cycle: (s0, s1) -> (s0 XOR s1, !s1)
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
	// Interleaved pair function (x0 & x3) | (x1 & x4) | (x2 & x5) compacts strictly under Rudell sifting.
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

	// 4. SBOM v0.2.0: RFC 9162 Merkle TransparencyLog + Hybrid ML-DSA-65 DSSE OpenVEX Release Gate.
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

	// 5. Petri v0.2.0: CertifyAtomicSettlementPetriNet + Karp-Miller omega coverability.
	petriCert, err := petri.CertifyAtomicSettlementPetriNet()
	if err != nil || !petriCert.AllCertificatesVerified || !petriCert.BuggyDeadlockTraceVerified {
		return nil, fmt.Errorf("ops/wave8: CertifyAtomicSettlementPetriNet failed: cert=%+v err=%v", petriCert, err)
	}
	vass := petri.NewNet("ops-wave8-job-pump")
	vass.AddPlace("scheduler_ready", 1, 0, false)
	vass.AddPlace("job_queue", 0, 0, false)
	vass.AddTransition("enqueue_two", map[string]int{"scheduler_ready": 1}, map[string]int{"scheduler_ready": 1, "job_queue": 2}, nil)
	kmTree, err := petri.BuildKarpMillerTree(vass)
	if err != nil || len(kmTree.Nodes) == 0 {
		return nil, fmt.Errorf("ops/wave8: BuildKarpMillerTree failed: err=%v", err)
	}
	covRes, err := petri.DecideCoverability(vass, petri.Marking{"job_queue": 7})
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
