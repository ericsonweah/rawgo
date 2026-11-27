package sbom

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReproducibleArtifactVerifierCanonicalTarAndELFInspection(t *testing.T) {
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	// Create minimal synthetic ELF64 header file + manifest asset with non-zero mtimes.
	elfHeader := make([]byte, 64)
	copy(elfHeader[:4], []byte{0x7f, 'E', 'L', 'F'})
	elfHeader[4] = 2 // ELFCLASS64
	elfHeader[5] = 1 // ELFDATA2LSB
	elfHeader[6] = 1 // EV_CURRENT
	elfPath := filepath.Join(binDir, "app-worker")
	if err := os.WriteFile(elfPath, elfHeader, 0o755); err != nil {
		t.Fatalf("WriteFile(elf): %v", err)
	}
	cfgPath := filepath.Join(tmp, "release.json")
	if err := os.WriteFile(cfgPath, []byte(`{"version":"1.0.0"}`), 0o644); err != nil {
		t.Fatalf("WriteFile(cfg): %v", err)
	}

	verifier, err := NewReproducibleArtifactVerifier(nil)
	if err != nil {
		t.Fatalf("NewReproducibleArtifactVerifier: %v", err)
	}

	repA, err := verifier.VerifyArtifactReproducibility(CanonicalTarOptions{
		ArtifactLabel: "rawgocore-release-v1",
		HostID:        "srv_local_01",
		SourcePath:    tmp,
	})
	if err != nil {
		t.Fatalf("VerifyArtifactReproducibility(A): %v", err)
	}
	if !repA.BitForBitIdentical || !repA.GateAllowed || repA.Verdict != "BIT_FOR_BIT_REPRODUCIBLE" {
		t.Fatalf("expected BIT_FOR_BIT_REPRODUCIBLE, got %+v", repA)
	}
	if err := VerifyReproducibilityReceiptSignature(*repA); err != nil {
		t.Fatalf("VerifyReproducibilityReceiptSignature: %v", err)
	}

	// Mutate filesystem mtime on disk and verify canonical tar SHA-256 remains 100% identical!
	future := time.Now().Add(48 * time.Hour)
	if err := os.Chtimes(cfgPath, future, future); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
	repB, err := verifier.VerifyArtifactReproducibility(CanonicalTarOptions{
		ArtifactLabel: "rawgocore-release-v1",
		HostID:        "srv_local_01",
		SourcePath:    tmp,
	})
	if err != nil {
		t.Fatalf("VerifyArtifactReproducibility(B): %v", err)
	}
	if repA.Pass1CanonicalTarSHA256 != repB.Pass1CanonicalTarSHA256 {
		t.Fatalf("canonical tar digest drifted after mtime change: %s vs %s", repA.Pass1CanonicalTarSHA256, repB.Pass1CanonicalTarSHA256)
	}

	// Verify drift fault injection fails the reproducibility gate with diff diagnostics.
	driftRep, err := verifier.VerifyArtifactReproducibility(CanonicalTarOptions{
		ArtifactLabel:        "rawgocore-release-v1-drift",
		HostID:               "srv_local_01",
		SourcePath:           tmp,
		InjectTimestampDrift: true,
	})
	if err != nil {
		t.Fatalf("VerifyArtifactReproducibility(drift): %v", err)
	}
	if driftRep.BitForBitIdentical || driftRep.GateAllowed || driftRep.Verdict != "DRIFT_NON_DETERMINISTIC" || len(driftRep.DiffEntries) == 0 {
		t.Fatalf("expected DRIFT_NON_DETERMINISTIC with diff entries, got %+v", driftRep)
	}

	// Also inspect our own running test binary (real compiled Mach-O/ELF executable on host)!
	selfExe, err := os.Executable()
	if err == nil {
		exeRep, err := verifier.VerifyArtifactReproducibility(CanonicalTarOptions{
			ArtifactLabel: "self-test-binary",
			HostID:        "srv_local_01",
			SourcePath:    selfExe,
		})
		if err != nil {
			t.Fatalf("VerifyArtifactReproducibility(selfExe): %v", err)
		}
		if !exeRep.BitForBitIdentical || exeRep.BinaryFilesInspected != 1 {
			t.Fatalf("expected real test binary inspection == 1, got %+v", exeRep)
		}
	}
}
