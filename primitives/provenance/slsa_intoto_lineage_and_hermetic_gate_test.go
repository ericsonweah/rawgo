package provenance

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"
)

func sha256HexOf(label string) string {
	return strings.TrimPrefix(HashBytesSHA256([]byte(label)), "sha256:")
}

func TestHybridEd25519AndMLDSA65DSSEProvenanceAttestation(t *testing.T) {
	signer, err := GenerateHybridSigningKeyPair("builder-key-2026-q4")
	if err != nil {
		t.Fatalf("GenerateHybridSigningKeyPair: %v", err)
	}
	started := time.Date(2026, 11, 16, 1, 0, 0, 0, time.UTC)
	finished := started.Add(45 * time.Second)

	stmt := InTotoStatementV1{
		Type:          InTotoStatementV1Type,
		PredicateType: SLSAProvenancePredicateTypeV1_1,
		Subject: []ResourceDescriptor{
			{
				Name:   "bin/rawgo-edge",
				URI:    "pkg:golang/github.com/ericsonweah/rawgo@v0.2.0",
				Digest: map[string]string{"sha256": sha256HexOf("bin/rawgo-edge-v0.2.0")},
			},
		},
		Predicate: SLSAProvenancePredicateV1{
			SchemaVersion: "1.1",
			BuildDefinition: SLSABuildDefinition{
				BuildType: "https://rawgo.dev/slsa/go-hermetic-build/v1",
				ExternalParameters: map[string]any{
					"target": "./cmd/rawgo-edge",
					"cgo":    false,
				},
				ResolvedDependencies: []ResourceDescriptor{
					{
						Name:   "rawgo-src-tree",
						URI:    "git+https://github.com/ericsonweah/rawgo@refs/tags/v0.2.0",
						Digest: map[string]string{"sha256": sha256HexOf("rawgo-src-tree-v0.2.0")},
					},
				},
			},
			RunDetails: SLSARunDetails{
				Builder: SLSABuilder{
					ID:      "https://builder.rawgo.dev/slsa-l3-runner/v2",
					Version: map[string]string{"go": "go1.27.4"},
				},
				Metadata: SLSABuildMetadata{
					InvocationID:         "inv-20261116-0001",
					StartedOn:            &started,
					FinishedOn:           &finished,
					Hermetic:             true,
					EphemeralEnvironment: true,
					IsolatedBuild:        true,
					Reproducible:         true,
				},
			},
		},
	}

	env, err := SignProvenanceDSSE(stmt, signer)
	if err != nil {
		t.Fatalf("SignProvenanceDSSE: %v", err)
	}
	if len(env.Signatures) != 2 {
		t.Fatalf("expected 2 hybrid DSSE signatures (ed25519 + mldsa65), got %d", len(env.Signatures))
	}

	verified, err := VerifyProvenanceDSSE(env, signer.VerificationKey())
	if err != nil {
		t.Fatalf("VerifyProvenanceDSSE failed: %v", err)
	}
	if verified.Predicate.RunDetails.Metadata.InvocationID != "inv-20261116-0001" {
		t.Fatalf("unexpected verified statement: %+v", verified)
	}

	// Removing ML-DSA-65 post-quantum signature MUST fail closed!
	edOnly := *env
	edOnly.Signatures = []DSSESignature{env.Signatures[0]}
	if _, err := VerifyProvenanceDSSE(&edOnly, signer.VerificationKey()); !errors.Is(err, ErrHybridSignatureInvalid) {
		t.Fatalf("expected ErrHybridSignatureInvalid when ML-DSA-65 signature is stripped, got %v", err)
	}

	// Removing Ed25519 classical signature MUST fail closed!
	pqOnly := *env
	pqOnly.Signatures = []DSSESignature{env.Signatures[1]}
	if _, err := VerifyProvenanceDSSE(&pqOnly, signer.VerificationKey()); !errors.Is(err, ErrHybridSignatureInvalid) {
		t.Fatalf("expected ErrHybridSignatureInvalid when Ed25519 signature is stripped, got %v", err)
	}

	// Corrupting 1 byte inside ML-DSA-65 signature MUST fail closed!
	rawPQ, _ := base64.StdEncoding.DecodeString(env.Signatures[1].Sig)
	rawPQ[len(rawPQ)/2] ^= 0xff
	corrupted := *env
	corrupted.Signatures = []DSSESignature{
		env.Signatures[0],
		{KeyID: env.Signatures[1].KeyID, Alg: SigAlgMLDSA65, Sig: base64.StdEncoding.EncodeToString(rawPQ)},
	}
	if _, err := VerifyProvenanceDSSE(&corrupted, signer.VerificationKey()); !errors.Is(err, ErrHybridSignatureInvalid) {
		t.Fatalf("expected ErrHybridSignatureInvalid on mutated ML-DSA-65 signature, got %v", err)
	}
}

func TestPROVDMLineageDAGCycleRejectionTaintBlastRadiusAndHermeticGate(t *testing.T) {
	signer, err := GenerateHybridSigningKeyPair("slsa-l3-prod-key")
	if err != nil {
		t.Fatalf("GenerateHybridSigningKeyPair: %v", err)
	}
	vk := signer.VerificationKey()
	trustedBuilder := "https://builder.rawgo.dev/slsa-l3-runner/v2"

	srcTarHex := sha256HexOf("upstream-crypto-src.tar.gz")
	goToolchainHex := sha256HexOf("go1.27.4-darwin-amd64.tar.gz")
	libArchiveHex := sha256HexOf("librawgo-core.a")
	serverBinHex := sha256HexOf("rawgo-gateway-bin")
	ociImageHex := sha256HexOf("rawgo-gateway-oci-image")
	unrelatedBinHex := sha256HexOf("unrelated-clean-cli")

	makeSignedStep := func(invID, outName, outHex string, depHexes []string, hermetic bool, builder string) *DSSEEnvelope {
		deps := make([]ResourceDescriptor, len(depHexes))
		for i, dh := range depHexes {
			deps[i] = ResourceDescriptor{
				Name:   "dep-" + dh[:8],
				URI:    "cas://sha256/" + dh,
				Digest: map[string]string{"sha256": dh},
			}
		}
		st := InTotoStatementV1{
			Type:          InTotoStatementV1Type,
			PredicateType: SLSAProvenancePredicateTypeV1,
			Subject: []ResourceDescriptor{
				{Name: outName, Digest: map[string]string{"sha256": outHex}},
			},
			Predicate: SLSAProvenancePredicateV1{
				BuildDefinition: SLSABuildDefinition{
					BuildType:            "https://rawgo.dev/slsa/hermetic/v1",
					ResolvedDependencies: deps,
				},
				RunDetails: SLSARunDetails{
					Builder: SLSABuilder{
						ID: builder,
						BuilderDependencies: []ResourceDescriptor{
							{Name: "go1.27.4", Digest: map[string]string{"sha256": goToolchainHex}},
						},
					},
					Metadata: SLSABuildMetadata{
						InvocationID:         invID,
						Hermetic:             hermetic,
						EphemeralEnvironment: true,
						IsolatedBuild:        true,
					},
				},
			},
		}
		e, sErr := SignProvenanceDSSE(st, signer)
		if sErr != nil {
			t.Fatalf("SignProvenanceDSSE(%s): %v", invID, sErr)
		}
		return e
	}

	dag := NewLineageDAG()
	// Stage 1: srcTar -> libArchive
	if _, err := dag.IngestSignedAttestation(makeSignedStep("act-lib", "librawgo-core.a", libArchiveHex, []string{srcTarHex}, true, trustedBuilder), vk); err != nil {
		t.Fatalf("ingest stage 1: %v", err)
	}
	// Stage 2: libArchive -> serverBin
	if _, err := dag.IngestSignedAttestation(makeSignedStep("act-bin", "rawgo-gateway", serverBinHex, []string{libArchiveHex}, true, trustedBuilder), vk); err != nil {
		t.Fatalf("ingest stage 2: %v", err)
	}
	// Stage 3: serverBin -> ociImage
	if _, err := dag.IngestSignedAttestation(makeSignedStep("act-oci", "rawgo-gateway.oci", ociImageHex, []string{serverBinHex}, true, trustedBuilder), vk); err != nil {
		t.Fatalf("ingest stage 3: %v", err)
	}
	// Unrelated clean artifact built from clean source
	cleanSrcHex := sha256HexOf("clean-cli-src")
	if _, err := dag.IngestSignedAttestation(makeSignedStep("act-clean", "clean-cli", unrelatedBinHex, []string{cleanSrcHex}, true, trustedBuilder), vk); err != nil {
		t.Fatalf("ingest clean artifact: %v", err)
	}

	// Verify cycle rejection: attempting to record ociImage -> srcTar closes a 3-hop cycle!
	cycleErr := dag.RecordBuildActivity(PROVBuildActivity{
		ActivityID:          "act-cycle",
		BuildType:           "test",
		AssociatedBuilderID: trustedBuilder,
		UsedDigests:         []string{ociImageHex},
		GeneratedDigests:    []string{srcTarHex},
	})
	if !errors.Is(cycleErr, ErrLineageCycleDetected) {
		t.Fatalf("expected ErrLineageCycleDetected on 3-hop cycle, got %v", cycleErr)
	}

	// Verify self-loop rejection!
	selfErr := dag.RecordBuildActivity(PROVBuildActivity{
		ActivityID:       "act-self",
		UsedDigests:      []string{ociImageHex},
		GeneratedDigests: []string{ociImageHex},
	})
	if !errors.Is(selfErr, ErrLineageCycleDetected) {
		t.Fatalf("expected ErrLineageCycleDetected on self-loop, got %v", selfErr)
	}

	// 1. SLSA Build Level 3 Hermetic Gate PASSES on clean multi-stage OCI image
	policy := HermeticGatePolicy{
		TrustedBuilders:           []string{trustedBuilder},
		TrustedVerifiers:          []HybridVerificationKey{vk},
		RequireHermetic:           true,
		RequireEphemeralIsolated:  true,
		RequirePinnedDependencies: true,
	}
	verdict, err := VerifyHermeticBuildChain(dag, ociImageHex, policy)
	if err != nil || !verdict.Allowed || verdict.AchievedSLSALevel != 3 || verdict.VerifiedSteps != 3 {
		t.Fatalf("expected SLSA L3 pass with 3 verified build steps, got verdict=%+v err=%v", verdict, err)
	}

	// 2. Transitive Compromise Taint / Blast-Radius Enumeration on upstream srcTarHex
	blast, err := PropagateCompromiseTaint(dag, []string{srcTarHex}, "CVE-2026-99999 backdoored upstream tarball")
	if err != nil {
		t.Fatalf("PropagateCompromiseTaint: %v", err)
	}
	if blast.TotalBlastRadius != 3 {
		t.Fatalf("expected blast radius of 3 downstream artifacts (lib, bin, oci), got %d: %+v", blast.TotalBlastRadius, blast.AffectedArtifacts)
	}
	if blast.AffectedArtifacts[0].HopDistance != 1 || blast.AffectedArtifacts[2].HopDistance != 3 || len(blast.AffectedArtifacts[2].TaintPath) != 4 {
		t.Fatalf("unexpected hop distances / taint path: %+v", blast.AffectedArtifacts)
	}

	// 3. Hermetic Gate BLOCKS ociImage when upstream srcTarHex is in CompromisedDigests, while unrelatedBinHex STILL PASSES!
	policy.CompromisedDigests = map[string]string{
		srcTarHex: "CVE-2026-99999",
	}
	blockedVerdict, err := VerifyHermeticBuildChain(dag, ociImageHex, policy)
	if !errors.Is(err, ErrHermeticPolicyFailed) || blockedVerdict.Allowed {
		t.Fatalf("expected ErrHermeticPolicyFailed on tainted upstream chain, got verdict=%+v err=%v", blockedVerdict, err)
	}
	cleanVerdict, err := VerifyHermeticBuildChain(dag, unrelatedBinHex, policy)
	if err != nil || !cleanVerdict.Allowed {
		t.Fatalf("expected unrelated clean binary to pass hermetic gate, got verdict=%+v err=%v", cleanVerdict, err)
	}

	// 4. Non-hermetic build step (`Hermetic: false`) MUST fail SLSA Level 3 gate!
	nonHermeticHex := sha256HexOf("networked-build-bin")
	if _, err := dag.IngestSignedAttestation(makeSignedStep("act-net", "net-bin", nonHermeticHex, []string{cleanSrcHex}, false, trustedBuilder), vk); err != nil {
		t.Fatalf("ingest non-hermetic: %v", err)
	}
	if nhVerdict, nhErr := VerifyHermeticBuildChain(dag, nonHermeticHex, policy); !errors.Is(nhErr, ErrHermeticPolicyFailed) || nhVerdict.Allowed {
		t.Fatalf("expected non-hermetic build to fail SLSA L3 gate, got %+v (%v)", nhVerdict, nhErr)
	}
}

func BenchmarkSignProvenanceDSSEHybridMLDSA65(b *testing.B) {
	signer, err := GenerateHybridSigningKeyPair("bench-hybrid-key")
	if err != nil {
		b.Fatal(err)
	}
	stmt := InTotoStatementV1{
		Type:          InTotoStatementV1Type,
		PredicateType: SLSAProvenancePredicateTypeV1,
		Subject: []ResourceDescriptor{
			{Name: "bin/app", Digest: map[string]string{"sha256": sha256HexOf("bin/app")}},
		},
		Predicate: SLSAProvenancePredicateV1{
			BuildDefinition: SLSABuildDefinition{BuildType: "https://rawgo.dev/slsa/v1"},
			RunDetails:      SLSARunDetails{Builder: SLSABuilder{ID: "https://builder.rawgo.dev/v2"}},
		},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := SignProvenanceDSSE(stmt, signer); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkVerifyProvenanceDSSEHybridMLDSA65(b *testing.B) {
	signer, err := GenerateHybridSigningKeyPair("bench-hybrid-key")
	if err != nil {
		b.Fatal(err)
	}
	vk := signer.VerificationKey()
	stmt := InTotoStatementV1{
		Type:          InTotoStatementV1Type,
		PredicateType: SLSAProvenancePredicateTypeV1,
		Subject: []ResourceDescriptor{
			{Name: "bin/app", Digest: map[string]string{"sha256": sha256HexOf("bin/app")}},
		},
		Predicate: SLSAProvenancePredicateV1{
			BuildDefinition: SLSABuildDefinition{BuildType: "https://rawgo.dev/slsa/v1"},
			RunDetails:      SLSARunDetails{Builder: SLSABuilder{ID: "https://builder.rawgo.dev/v2"}},
		},
	}
	env, err := SignProvenanceDSSE(stmt, signer)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := VerifyProvenanceDSSE(env, vk); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPropagateCompromiseTaint(b *testing.B) {
	dag := NewLineageDAG()
	prev := sha256HexOf("layer-0")
	root := prev
	for i := 1; i <= 16; i++ {
		next := sha256HexOf("layer-" + string(rune('a'+i)))
		if err := dag.RecordBuildActivity(PROVBuildActivity{
			ActivityID:          "act-" + next[:8],
			BuildType:           "https://rawgo.dev/slsa/v1",
			AssociatedBuilderID: "https://builder.rawgo.dev/v2",
			UsedDigests:         []string{prev},
			GeneratedDigests:    []string{next},
			Hermetic:            true,
		}); err != nil {
			b.Fatal(err)
		}
		prev = next
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rep, err := PropagateCompromiseTaint(dag, []string{root}, "bench")
		if err != nil || rep.TotalBlastRadius != 16 {
			b.Fatalf("unexpected blast radius: %v (%+v)", err, rep)
		}
	}
}
