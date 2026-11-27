package sbom

import (
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestRFC9162TransparencyLogInclusionConsistencyCheckpointsAndSplitViewTamper(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("expected sbom.Version = v0.2.0, got %q", Version)
	}

	log := NewTransparencyLog("rawgo.transparency.test/v2")
	const maxLeaves = 23

	rootsBySize := make([][32]byte, maxLeaves+1)

	// 1. Append 1..23 artifacts (testing powers-of-two AND non-powers-of-two) and verify ALL inclusion proofs
	for n := 1; n <= maxLeaves; n++ {
		artifact := []byte(fmt.Sprintf("rawgo-release-artifact-v1.8.0-chunk-%02d", n-1))
		idx, leafHash, size, root := log.AppendArtifact(artifact)
		if idx != n-1 || size != n {
			t.Fatalf("AppendArtifact mismatch at n=%d: idx=%d size=%d", n, idx, size)
		}
		if leafHash != RFC9162LeafHash(artifact) {
			t.Fatalf("RFC 9162 0x00 domain-separated leaf hash mismatch at idx=%d", idx)
		}
		rootsBySize[n] = root

		for m := 0; m < n; m++ {
			inc, err := log.ProveInclusion(m, n)
			if err != nil {
				t.Fatalf("ProveInclusion(m=%d, n=%d): %v", m, n, err)
			}
			if !VerifyInclusionProof(inc, root) {
				t.Fatalf("VerifyInclusionProof failed for valid (m=%d, n=%d)", m, n)
			}

			// Tamper leaf hash bit -> must reject
			badLeaf := inc
			badLeaf.LeafHash[0] ^= 0x01
			if VerifyInclusionProof(badLeaf, root) {
				t.Fatalf("VerifyInclusionProof accepted bit-flipped LeafHash at (m=%d, n=%d)", m, n)
			}

			// Tamper audit path bit & extra trailing node -> must reject
			if len(inc.AuditPath) > 0 {
				badPath := inc
				badPath.AuditPath = slices.Clone(inc.AuditPath)
				badPath.AuditPath[len(badPath.AuditPath)-1][31] ^= 0x80
				if VerifyInclusionProof(badPath, root) {
					t.Fatalf("VerifyInclusionProof accepted bit-flipped AuditPath at (m=%d, n=%d)", m, n)
				}
			}
			padded := inc
			padded.AuditPath = append(slices.Clone(inc.AuditPath), [32]byte{0xAA})
			if VerifyInclusionProof(padded, root) {
				t.Fatalf("VerifyInclusionProof accepted overlong AuditPath at (m=%d, n=%d)", m, n)
			}
		}
	}

	// 2. Exhaustive Consistency Proofs across ALL 1 <= m <= n <= 23
	for m := 1; m <= maxLeaves; m++ {
		for n := m; n <= maxLeaves; n++ {
			cons, err := log.ProveConsistency(m, n)
			if err != nil {
				t.Fatalf("ProveConsistency(%d, %d): %v", m, n, err)
			}
			if !VerifyConsistencyProof(cons, rootsBySize[m], rootsBySize[n]) {
				t.Fatalf("VerifyConsistencyProof failed for valid (%d, %d)", m, n)
			}
			if len(cons.Path) > 0 {
				tampered := cons
				tampered.Path = slices.Clone(cons.Path)
				tampered.Path[0][0] ^= 0x40
				if VerifyConsistencyProof(tampered, rootsBySize[m], rootsBySize[n]) {
					t.Fatalf("VerifyConsistencyProof accepted bit-flipped consistency path at (%d, %d)", m, n)
				}
			}
		}
	}

	// 3. Split-View Equivocation / Fork Attack Detection:
	//    Malicious log operator serves honest checkpoint at size 6, then rewrites leaf #2 while growing to size 11.
	forkedLog := NewTransparencyLog("rawgo.transparency.test/v2")
	for i := 0; i < 11; i++ {
		payload := fmt.Sprintf("rawgo-release-artifact-v1.8.0-chunk-%02d", i)
		if i == 2 {
			payload = "BACKDOORED-supply-chain-chunk-02"
		}
		forkedLog.AppendArtifact([]byte(payload))
	}
	forkProof, err := forkedLog.ProveConsistency(6, 11)
	if err != nil {
		t.Fatalf("forkedLog.ProveConsistency: %v", err)
	}
	forkRoot11, _ := forkedLog.RootHashAt(11)
	if VerifyConsistencyProof(forkProof, rootsBySize[6], forkRoot11) {
		t.Fatalf("SECURITY FAILURE: VerifyConsistencyProof failed to detect split-view log fork!")
	}
	honestProof, _ := log.ProveConsistency(6, 11)
	if VerifyConsistencyProof(honestProof, rootsBySize[6], forkRoot11) {
		t.Fatalf("SECURITY FAILURE: honest consistency proof verified against forked secondRoot!")
	}

	// 4. Signed Checkpoint (Hybrid Ed25519 + FIPS 204 ML-DSA-65)
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	pqPriv, err := mldsa.GenerateKey(mldsa.MLDSA65())
	if err != nil {
		t.Fatalf("mldsa.GenerateKey: %v", err)
	}
	cp, err := log.SignCheckpoint("log-witness-01", edPriv, pqPriv)
	if err != nil || cp.TreeSize != maxLeaves {
		t.Fatalf("SignCheckpoint failed: cp=%+v err=%v", cp, err)
	}
	if err := VerifyCheckpoint(cp, edPub, pqPriv.PublicKey()); err != nil {
		t.Fatalf("VerifyCheckpoint failed: %v", err)
	}
	tamperedCP := cp
	tamperedCP.TreeSize++
	if err := VerifyCheckpoint(tamperedCP, edPub, pqPriv.PublicKey()); !errors.Is(err, ErrInvalidCheckpointSig) {
		t.Fatalf("expected ErrInvalidCheckpointSig on tampered checkpoint, got %v", err)
	}
}

func TestHybridMLDSA65DSSEAndOpenVEXReleaseAdmissionGate(t *testing.T) {
	pqPriv, err := mldsa.GenerateKey(mldsa.MLDSA65())
	if err != nil {
		t.Fatalf("mldsa.GenerateKey: %v", err)
	}
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}

	targetPURL := "pkg:golang/github.com/ericsonweah/rawgo/mvc@v1.8.0"
	now := time.Date(2026, 11, 15, 23, 0, 0, 0, time.UTC)

	vexDoc := VEXDocument{
		Context:   OpenVEXNamespaceV020,
		ID:        "https://rawgo.local/vex/2026-rc-1.8.0",
		Author:    "RawGo Security Engineering",
		Version:   1,
		Timestamp: now,
		Statements: []VEXStatement{
			{
				VulnerabilityID: "CVE-2026-41001",
				Products:        []string{targetPURL},
				Status:          VEXNotAffected,
				Justification:   VEXVulnerableCodeNotInExecutePath,
				Timestamp:       now,
			},
			{
				VulnerabilityID: "CVE-2026-41002",
				Products:        []string{targetPURL},
				Status:          VEXNotAffected,
				Justification:   VEXComponentNotPresent,
				Timestamp:       now,
			},
			{
				VulnerabilityID: "CVE-2026-41003",
				Products:        []string{targetPURL},
				Status:          VEXFixed,
				Timestamp:       now,
			},
		},
	}

	rawVEX, err := json.Marshal(vexDoc)
	if err != nil {
		t.Fatalf("json.Marshal VEX: %v", err)
	}

	hybridEnv, err := SignDSSEHybridMLDSA65(OpenVEXMediaType, rawVEX, "vex-signer-2026", pqPriv, edPriv)
	if err != nil || len(hybridEnv.Signatures) != 2 {
		t.Fatalf("SignDSSEHybridMLDSA65 failed: env=%+v err=%v", hybridEnv, err)
	}

	// 1. Both ML-DSA-65 AND Ed25519 signatures must be present & valid!
	onlyPQEnv := hybridEnv
	onlyPQEnv.Signatures = []DSSESignature{hybridEnv.Signatures[0]}
	if _, err := VerifyDSSEHybridMLDSA65(onlyPQEnv, pqPriv.PublicKey(), edPub); !errors.Is(err, ErrInvalidDSSEEnvelope) {
		t.Fatalf("expected rejection when Ed25519 signature stripped, got %v", err)
	}
	onlyEdEnv := hybridEnv
	onlyEdEnv.Signatures = []DSSESignature{hybridEnv.Signatures[1]}
	if _, err := VerifyDSSEHybridMLDSA65(onlyEdEnv, pqPriv.PublicKey(), edPub); !errors.Is(err, ErrInvalidDSSEEnvelope) {
		t.Fatalf("expected rejection when ML-DSA-65 signature stripped, got %v", err)
	}

	corruptPQEnv := hybridEnv
	corruptPQEnv.Signatures = slices.Clone(hybridEnv.Signatures)
	pqBytes, _ := base64.StdEncoding.DecodeString(corruptPQEnv.Signatures[0].Sig)
	pqBytes[10] ^= 0xFF
	corruptPQEnv.Signatures[0].Sig = base64.StdEncoding.EncodeToString(pqBytes)
	if _, err := VerifyDSSEHybridMLDSA65(corruptPQEnv, pqPriv.PublicKey(), edPub); !errors.Is(err, ErrInvalidDSSEEnvelope) {
		t.Fatalf("expected rejection on corrupted ML-DSA-65 signature, got %v", err)
	}

	// 2. EvaluateVEXReleaseGate admits attested not_affected & fixed CVEs
	gatePolicy := VEXAdmissionPolicy{
		TrustedMLDSAPublicKey:   pqPriv.PublicKey(),
		TrustedEd25519PublicKey: edPub,
		TargetProducts:          []string{targetPURL},
	}
	detected := []string{"CVE-2026-41001", "CVE-2026-41002", "CVE-2026-41003"}
	verdict, err := EvaluateVEXReleaseGate(gatePolicy, detected, hybridEnv)
	if err != nil || !verdict.Admitted || len(verdict.SuppressedCVEs) != 2 || len(verdict.FixedCVEs) != 1 {
		t.Fatalf("expected VEX release admission, got verdict=%+v err=%v", verdict, err)
	}

	// 3. Unattested CVE in scanner findings must BLOCK release
	unattestedVerdict, err := EvaluateVEXReleaseGate(gatePolicy, append(detected, "CVE-2026-99999"), hybridEnv)
	if !errors.Is(err, ErrVEXBlockingAdvisory) || unattestedVerdict.Admitted || !slices.Contains(unattestedVerdict.BlockingCVEs, "CVE-2026-99999") {
		t.Fatalf("expected unattested CVE-2026-99999 to block release, got verdict=%+v err=%v", unattestedVerdict, err)
	}

	// 4. Explicit `affected` and `under_investigation` VEX statements must BLOCK release
	blockingDoc := vexDoc
	blockingDoc.Statements = append(slices.Clone(vexDoc.Statements),
		VEXStatement{
			VulnerabilityID: "CVE-2026-50001",
			Products:        []string{targetPURL},
			Status:          VEXAffected,
			ActionStatement: "upgrade runtime kernel before deployment",
			Timestamp:       now,
		},
		VEXStatement{
			VulnerabilityID: "CVE-2026-50002",
			Products:        []string{targetPURL},
			Status:          VEXUnderInvestigation,
			Timestamp:       now,
		},
	)
	rawBlocking, _ := json.Marshal(blockingDoc)
	blockingEnv, err := SignDSSEHybridMLDSA65(OpenVEXMediaType, rawBlocking, "vex-signer-2026", pqPriv, edPriv)
	if err != nil {
		t.Fatalf("SignDSSEHybridMLDSA65 blocking: %v", err)
	}
	blockVerdict, err := EvaluateVEXReleaseGate(gatePolicy, detected, blockingEnv)
	if !errors.Is(err, ErrVEXBlockingAdvisory) || blockVerdict.Admitted || len(blockVerdict.BlockingCVEs) != 2 {
		t.Fatalf("expected affected + under_investigation CVEs to block release, got verdict=%+v err=%v", blockVerdict, err)
	}
}

func BenchmarkRFC9162TransparencyInclusionAndConsistency(b *testing.B) {
	log := NewTransparencyLog("rawgo.bench.log/v2")
	for i := 0; i < 64; i++ {
		log.AppendArtifact([]byte(fmt.Sprintf("leaf-%d", i)))
	}
	r27, _ := log.RootHashAt(27)
	r64, _ := log.RootHashAt(64)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		inc, err := log.ProveInclusion(i%64, 64)
		if err != nil || !VerifyInclusionProof(inc, r64) {
			b.Fatal("inclusion failed")
		}
		cons, err := log.ProveConsistency(27, 64)
		if err != nil || !VerifyConsistencyProof(cons, r27, r64) {
			b.Fatal("consistency failed")
		}
	}
}

func BenchmarkHybridMLDSA65OpenVEXGate(b *testing.B) {
	pqPriv, err := mldsa.GenerateKey(mldsa.MLDSA65())
	if err != nil {
		b.Fatal(err)
	}
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		b.Fatal(err)
	}
	purl := "pkg:golang/github.com/ericsonweah/rawgo/mvc@v1.8.0"
	doc := VEXDocument{
		Context: OpenVEXNamespaceV020,
		ID:      "https://rawgo.local/vex/bench",
		Version: 1,
		Statements: []VEXStatement{
			{
				VulnerabilityID: "CVE-2026-41001",
				Products:        []string{purl},
				Status:          VEXNotAffected,
				Justification:   VEXVulnerableCodeNotInExecutePath,
			},
		},
	}
	raw, _ := json.Marshal(doc)
	pol := VEXAdmissionPolicy{
		TrustedMLDSAPublicKey:   pqPriv.PublicKey(),
		TrustedEd25519PublicKey: edPub,
		TargetProducts:          []string{purl},
	}
	cves := []string{"CVE-2026-41001"}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		env, err := SignDSSEHybridMLDSA65(OpenVEXMediaType, raw, "k1", pqPriv, edPriv)
		if err != nil {
			b.Fatal(err)
		}
		v, err := EvaluateVEXReleaseGate(pol, cves, env)
		if err != nil || !v.Admitted {
			b.Fatalf("EvaluateVEXReleaseGate failed: %v", err)
		}
	}
}
