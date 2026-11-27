package ops

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/ericsonweah/rawgo/primitives/acme"
	"github.com/ericsonweah/rawgo/primitives/compliance"
	"github.com/ericsonweah/rawgo/primitives/processmine"
	"github.com/ericsonweah/rawgo/primitives/provenance"
	"github.com/ericsonweah/rawgo/primitives/twopc"
)

// ACMEProvenanceComplianceTwoPCProcessMineReport summarizes Ops Pack Wave 9 verification:
//   - acme v0.2.0 (RFC 8737 tls-alpn-01 DNS/IP certificates, RFC 8738 canonical IP identifiers,
//     RFC 9773 ARI certID + ServeARIHandler, and RFC 8555 External Account Binding JWS)
//   - provenance v0.2.0 (Hybrid Ed25519 + ML-DSA-65 DSSE SLSA v1.1 in-toto attestations,
//     W3C PROV-DM LineageDAG, PropagateCompromiseTaint, and SLSA Level 3 Hermetic Gate)
//   - compliance v0.2.0 (NIST OSCAL 4-framework catalog, EvaluateCompliancePosture,
//     DetectConfigurationDrift, and Ed25519 + RFC 6962 Merkle SealAuditEvidenceBundle)
//   - twopc v0.2.0 (Presumed-Abort 2PC ReadOnly/1PC WAL, RecoverInDoubtTransactions,
//     Skeen Non-Blocking 3PC, and Wound-Wait deadlock-free lock manager)
//   - processmine v0.2.0 (Leemans Inductive Miner ProcessTree -> sound Petri Workflow Net,
//     A* optimal trace alignment, and EvaluateConformanceSuite fitness/precision/SLA)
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

// VerifyACMEProvenanceComplianceTwoPCAndProcessMine runs the Ops Pack Wave 9 zero-trust infrastructure & distributed tx suite.
func VerifyACMEProvenanceComplianceTwoPCAndProcessMine(ctx context.Context) (*ACMEProvenanceComplianceTwoPCProcessMineReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// -------------------------------------------------------------------------
	// 1. acme v0.2.0: RFC 8737 tls-alpn-01, RFC 8738 IP SAN, RFC 9773 ARI & EAB
	// -------------------------------------------------------------------------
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

	// Build a leaf with AuthorityKeyId so ComputeARICertID + ServeARIHandler exercise RFC 9773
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

	// -------------------------------------------------------------------------
	// 2. provenance v0.2.0: Hybrid Ed25519+ML-DSA-65 DSSE + LineageDAG + Hermetic Gate
	// -------------------------------------------------------------------------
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

	// -------------------------------------------------------------------------
	// 3. compliance v0.2.0: OSCAL 4-Framework Posture, Drift & Sealed Merkle Bundle
	// -------------------------------------------------------------------------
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

	// -------------------------------------------------------------------------
	// 4. twopc v0.2.0: Presumed-Abort WAL Recovery, Non-Blocking 3PC & Wound-Wait
	// -------------------------------------------------------------------------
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

	// Simulate an in-doubt prepared tx before coordinator crash -> Presumed-Abort rolls it back!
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
	// Older tx acquiring acct:1 wounds younger holder immediately!
	if err := lockMgr.Acquire(ctx, "tx-older", "acct:1", twopc.LockExclusive); err != nil {
		return nil, fmt.Errorf("ops/wave9: Wound-Wait older acquire failed: %w", err)
	}
	errWounded := lockMgr.Acquire(ctx, "tx-younger", "acct:2", twopc.LockShared)
	deadlockFree, _ := lockMgr.VerifyDeadlockFreeInvariant()
	lockMgr.ReleaseAll("tx-older")
	wwOK := errors.Is(errWounded, twopc.ErrTransactionWounded) && deadlockFree

	// -------------------------------------------------------------------------
	// 5. processmine v0.2.0: Inductive Miner + Sound Workflow Net + A* Alignment
	// -------------------------------------------------------------------------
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
			{Activity: "Settle", TimestampMs: 400}, // missing Risk + slow Settle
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
