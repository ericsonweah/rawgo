package sbom

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"
	"time"
)

func TestSPDX23CycloneDX15DSSESLSAProvenanceAndAdmissionGate(t *testing.T) {
	// 1. Parse Go module and Frontend package.json into SBOM Components
	primComp, err := ParseGoModComponent([]byte("module github.com/ericsonweah/rawgo/primitives/nexosjs\n\ngo 1.27\n"), "v0.1.0", "Apache-2.0", "aaaa1111", "github.com/ericsonweah/rawgo/")
	if err != nil || !primComp.ZeroThirdPartyDeps {
		t.Fatalf("ParseGoModComponent(nexosjs): err=%v comp=%+v", err, primComp)
	}
	mvcComp, err := ParseGoModComponent([]byte("module github.com/ericsonweah/rawgo/mvc\n\ngo 1.27\n\nrequire (\n\tgithub.com/ericsonweah/rawgo/primitives/nexosjs v0.1.0\n)\n"), "v0.1.0", "Apache-2.0", "bbbb2222", "github.com/ericsonweah/rawgo/")
	if err != nil || !mvcComp.ZeroThirdPartyDeps {
		t.Fatalf("ParseGoModComponent(mvc): err=%v comp=%+v", err, mvcComp)
	}
	feComp, err := ParsePackageJSONComponent([]byte(`{"name":"@rawgo/frontend","version":"1.2.0","license":"Apache-2.0"}`), "cccc3333")
	if err != nil || !feComp.ZeroThirdPartyDeps {
		t.Fatalf("ParsePackageJSONComponent: err=%v comp=%+v", err, feComp)
	}

	inv := Inventory{
		DocumentName: "RawGo-Release-Candidate",
		Namespace:    "https://rawgo.local/spdxdocs/rawgo-rc1",
		CreatedAt:    time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC),
		Components:   []Component{primComp, mvcComp, feComp},
	}

	// 2. Generate SPDX 2.3 and CycloneDX 1.5 BOMs
	spdxDoc := GenerateSPDX23(inv)
	if spdxDoc.SPDXVersion != "SPDX-2.3" || len(spdxDoc.Packages) != 3 || len(spdxDoc.Relationships) != 4 {
		t.Fatalf("unexpected SPDX 2.3 document: %+v", spdxDoc)
	}
	cdxDoc := GenerateCycloneDX15(inv)
	if cdxDoc.BOMFormat != "CycloneDX" || cdxDoc.SpecVersion != "1.5" || len(cdxDoc.Components) != 3 {
		t.Fatalf("unexpected CycloneDX 1.5 BOM: %+v", cdxDoc)
	}

	// 3. Build and sign DSSE v1.0 + SLSA v1.0 Provenance Statement
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519 keygen: %v", err)
	}
	subjects := []InTotoSubject{
		{Name: "github.com/ericsonweah/rawgo/primitives/nexosjs", Digest: map[string]string{"sha256": "aaaa1111"}},
		{Name: "github.com/ericsonweah/rawgo/mvc", Digest: map[string]string{"sha256": "bbbb2222"}},
		{Name: "@rawgo/frontend", Digest: map[string]string{"sha256": "cccc3333"}},
	}
	dsseEnv, _, err := BuildAndSignSLSAProvenance(
		subjects,
		"https://rawgo.local/cicd/isolated-build@v1",
		"https://rawgo.local/builders/sovereign-runner-01",
		"inv-2026-11-09-001",
		"c17c5b4",
		"key-ed25519-01",
		priv,
	)
	if err != nil {
		t.Fatalf("BuildAndSignSLSAProvenance: %v", err)
	}

	// 4. Verify Release Admission Gate
	policy := AdmissionPolicy{
		TrustedPublicKey:          pub,
		AllowedBuilders:           []string{"https://rawgo.local/builders/sovereign-runner-01"},
		RequireZeroThirdPartyDeps: true,
	}
	verdict, err := VerifyReleaseAdmission(policy, dsseEnv, inv, map[string]string{
		"github.com/ericsonweah/rawgo/primitives/nexosjs": "aaaa1111",
		"github.com/ericsonweah/rawgo/mvc":                "bbbb2222",
		"@rawgo/frontend":                "cccc3333",
	})
	if err != nil || !verdict.Admitted || !verdict.ZeroThirdPartyOK {
		t.Fatalf("VerifyReleaseAdmission failed: err=%v verdict=%+v", err, verdict)
	}

	// 5. Reject tampered artifact SHA-256 digest
	if _, err := VerifyReleaseAdmission(policy, dsseEnv, inv, map[string]string{
		"github.com/ericsonweah/rawgo/mvc": "tampered9999",
	}); !errors.Is(err, ErrArtifactDigestMismatch) {
		t.Fatalf("expected ErrArtifactDigestMismatch on tampered digest, got %v", err)
	}

	// 6. Reject third-party dependency in SBOM inventory when RequireZeroThirdPartyDeps is true
	contaminatedComp, _ := ParseGoModComponent([]byte("module rawgo.local/app\n\ngo 1.27\n\nrequire github.com/external/pkg v1.0.0\n"), "v0.1.0", "Apache-2.0", "dddd4444", "rawgo.local/")
	badInv := inv
	badInv.Components = append(badInv.Components, contaminatedComp)
	if _, err := VerifyReleaseAdmission(policy, dsseEnv, badInv, nil); !errors.Is(err, ErrForbiddenThirdPartyDep) {
		t.Fatalf("expected ErrForbiddenThirdPartyDep, got %v", err)
	}
}
