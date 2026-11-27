package deploy_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/deploy"
)

func TestDurableLayerStoreAttestationAndFencedReleaseRollback(t *testing.T) {
	dir := t.TempDir()
	storeDir := filepath.Join(dir, "oci-store")

	ls1, err := deploy.NewLayerStore(storeDir)
	if err != nil {
		t.Fatalf("NewLayerStore: %v", err)
	}
	ls1.SetMaxStoreBytes(2 * 1024 * 1024)

	layer1, err := ls1.BuildLayerFromFiles(map[string][]byte{
		"bin/app": []byte("#!/bin/sh\necho v1\n"),
	}, nil)
	if err != nil {
		t.Fatalf("BuildLayerFromFiles v1: %v", err)
	}
	desc1, _, err := ls1.BuildManifest("app:v1", deploy.OCIImageConfig{
		Entrypoint: []string{"bin/app"},
	}, []deploy.OCIDescriptor{layer1}, nil)
	if err != nil {
		t.Fatalf("BuildManifest v1: %v", err)
	}

	layer2, err := ls1.BuildLayerFromFiles(map[string][]byte{
		"bin/app": []byte("#!/bin/sh\necho v2\n"),
	}, nil)
	if err != nil {
		t.Fatalf("BuildLayerFromFiles v2: %v", err)
	}
	desc2, _, err := ls1.BuildManifest("app:v2", deploy.OCIImageConfig{
		Entrypoint: []string{"bin/app"},
	}, []deploy.OCIDescriptor{layer2}, nil)
	if err != nil {
		t.Fatalf("BuildManifest v2: %v", err)
	}

	// Reopen LayerStore from disk to verify manifests and tags survive restarts
	ls2, err := deploy.NewLayerStore(storeDir)
	if err != nil {
		t.Fatalf("Reopen LayerStore: %v", err)
	}
	resolvedDigest, _, ok := ls2.ResolveTag("app:v1")
	if !ok || resolvedDigest != desc1.Digest {
		t.Fatalf("expected app:v1 tag persisted across restart, got ok=%v digest=%q", ok, resolvedDigest)
	}

	// Verify storage quota enforcement
	ls2.SetMaxStoreBytes(ls2.StoreBytesUsed() + 10)
	if _, err := ls2.BuildLayerFromFiles(map[string][]byte{
		"bin/huge": make([]byte, 8192),
	}, nil); !errors.Is(err, deploy.ErrStorageQuotaExceeded) {
		t.Fatalf("expected ErrStorageQuotaExceeded, got %v", err)
	}
	ls2.SetMaxStoreBytes(0)

	// Ed25519 artifact attestation signing & verification
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	att1, err := deploy.SignArtifactEd25519(deploy.ArtifactAttestation{
		ManifestDigest: desc1.Digest,
		ProfileName:    "rawgo-service/v1",
		ProfileSchema:  deploy.ProfileSchemaV1,
		SourceRevision: "abc111",
		BuilderID:      "builder-1",
		BuildInputs:    map[string]string{"GOOS": "darwin", "GOARCH": "amd64"},
	}, "key-1", priv)
	if err != nil {
		t.Fatalf("SignArtifactEd25519: %v", err)
	}
	if err := deploy.VerifyArtifactEd25519(att1, desc1.Digest, pub); err != nil {
		t.Fatalf("VerifyArtifactEd25519 valid: %v", err)
	}
	if err := deploy.VerifyArtifactEd25519(att1, desc2.Digest, pub); !errors.Is(err, deploy.ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature on mismatched digest, got %v", err)
	}

	// ReleaseLayout staging, persistent shared dirs, epoch fencing, and schema-safe rollback
	layoutDir := filepath.Join(dir, "site")
	rl, err := deploy.OpenReleaseLayout(layoutDir)
	if err != nil {
		t.Fatalf("OpenReleaseLayout: %v", err)
	}
	profV1 := deploy.DeploymentProfile{
		SchemaVersion:    deploy.ProfileSchemaV1,
		Name:             "rawgo-service/v1",
		Ecosystem:        "rawgo",
		Entrypoint:       "bin/app",
		PersistentDirs:   []string{"data/uploads"},
		MinSchemaVersion: 1,
		AppSchemaVersion: 1,
	}
	if _, err := rl.StageRelease(ls2, "rel-1", desc1.Digest, profV1, att1, 1); err != nil {
		t.Fatalf("StageRelease rel-1: %v", err)
	}
	if _, err := rl.ActivateRelease("rel-1", 1); err != nil {
		t.Fatalf("ActivateRelease rel-1: %v", err)
	}

	// Write persistent file through current/data/uploads and verify it survives release cutover & rollback
	persistFile := filepath.Join(rl.CurrentSymlink(), "data", "uploads", "customer.txt")
	if err := os.WriteFile(persistFile, []byte("durable-payload"), 0o600); err != nil {
		t.Fatalf("WriteFile persistent: %v", err)
	}

	// Stage & activate rel-2 with compatible schema v1 at epoch 2
	att2, _ := deploy.SignArtifactEd25519(deploy.ArtifactAttestation{
		ManifestDigest: desc2.Digest,
		ProfileName:    "rawgo-service/v1",
		ProfileSchema:  deploy.ProfileSchemaV1,
		SourceRevision: "def222",
		BuilderID:      "builder-1",
	}, "key-1", priv)
	if _, err := rl.StageRelease(ls2, "rel-2", desc2.Digest, profV1, att2, 2); err != nil {
		t.Fatalf("StageRelease rel-2: %v", err)
	}
	if _, err := rl.ActivateRelease("rel-2", 2); err != nil {
		t.Fatalf("ActivateRelease rel-2: %v", err)
	}

	// Stale worker presenting epoch 1 must be fenced out!
	if _, err := rl.ActivateRelease("rel-1", 1); !errors.Is(err, deploy.ErrStaleReleaseEpoch) {
		t.Fatalf("expected ErrStaleReleaseEpoch for stale worker epoch 1, got %v", err)
	}

	// Compatible rollback rel-2 -> rel-1 at epoch 3 succeeds and preserves persistent shared data
	if _, err := rl.RollbackToRelease("rel-1", 3, false); err != nil {
		t.Fatalf("RollbackToRelease rel-1: %v", err)
	}
	gotPersist, err := os.ReadFile(filepath.Join(rl.CurrentSymlink(), "data", "uploads", "customer.txt"))
	if err != nil || string(gotPersist) != "durable-payload" {
		t.Fatalf("persistent data lost across release rollback: err=%v data=%q", err, string(gotPersist))
	}

	// Advance schema to v2 via rel-3, then verify code-only rollback to rel-1 (schema v1) is blocked until DB restored!
	profV2 := profV1
	profV2.MinSchemaVersion = 2
	profV2.AppSchemaVersion = 2
	if _, err := rl.StageRelease(ls2, "rel-3", desc2.Digest, profV2, att2, 4); err != nil {
		t.Fatalf("StageRelease rel-3: %v", err)
	}
	if _, err := rl.ActivateRelease("rel-3", 4); err != nil {
		t.Fatalf("ActivateRelease rel-3: %v", err)
	}
	if _, err := rl.RollbackToRelease("rel-1", 5, false); !errors.Is(err, deploy.ErrSchemaRollbackIncompatible) {
		t.Fatalf("expected ErrSchemaRollbackIncompatible when rolling back across breaking schema v2->v1, got %v", err)
	}
	if err := rl.RecordRestoredSchemaVersion(1); err != nil {
		t.Fatalf("RecordRestoredSchemaVersion: %v", err)
	}
	if _, err := rl.RollbackToRelease("rel-1", 5, false); err != nil {
		t.Fatalf("expected rollback to succeed after restoring schema v1: %v", err)
	}
}
