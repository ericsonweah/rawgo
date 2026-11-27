package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ericsonweah/rawgo/primitives/hash"
)

// ShowcaseReport summarizes the execution of all rawgo-hash standalone capabilities.
type ShowcaseReport struct {
	AssetSRI              string
	MultiHashAlgorithms   int
	UpgradedPasswordHash  string
	WebhookRotatedKeyIdx  int
	DerivedSubkeys        int
	ManifestTreeDigest    string
	ManifestVerifiedFiles int
}

// RunShowcase executes an end-to-end standalone demonstration of rawgo-hash without RawGo MVC.
func RunShowcase(ctx context.Context) (*ShowcaseReport, error) {
	// 1. Single-pass multi-algorithm streaming & W3C Subresource Integrity (SRI)
	assetBytes := []byte(`console.log("RawGo native frontend asset v1.0");`)
	sums, _, err := hash.MultiHashReader(
		ctx,
		bytes.NewReader(assetBytes),
		hash.Options{},
		hash.SHA256,
		hash.SHA384,
		hash.BLAKE2b_256,
	)
	if err != nil {
		return nil, fmt.Errorf("MultiHashReader: %w", err)
	}
	sriAttr := sums[hash.SHA256].SRI() + " " + sums[hash.SHA384].SRI()
	if err := hash.VerifySRI(sriAttr, assetBytes); err != nil {
		return nil, fmt.Errorf("VerifySRI: %w", err)
	}

	// 2. Password hashing and transparent upgrade from PBKDF2-SHA256 to Argon2id
	legacyPM, err := hash.NewPasswordManager(hash.PasswordConfig{
		Algorithm:        hash.PasswordPBKDF2SHA256,
		PBKDF2Iterations: 15_000,
	})
	if err != nil {
		return nil, fmt.Errorf("NewPasswordManager(legacy): %w", err)
	}
	legacyHash, err := legacyPM.Hash("S3cure-P@ssphrase-2026!")
	if err != nil {
		return nil, fmt.Errorf("legacyPM.Hash: %w", err)
	}

	modernPM, err := hash.NewPasswordManager(hash.PasswordConfig{
		Algorithm: hash.PasswordArgon2id,
		Argon2: hash.Argon2Params{
			MemoryKiB: 1024,
			TimeCost:  2,
			Threads:   2,
			KeyLength: 32,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("NewPasswordManager(modern): %w", err)
	}
	matched, upgradedHash, err := modernPM.VerifyAndUpgrade(legacyHash, "S3cure-P@ssphrase-2026!")
	if err != nil || !matched || upgradedHash == "" {
		return nil, fmt.Errorf("VerifyAndUpgrade failed: matched=%v, err=%v", matched, err)
	}

	// 3. Keyed MAC ring rotation & Webhook signature verification
	primaryKey := []byte("webhook-key-2026-q4-active-secret")
	rotatedKey := []byte("webhook-key-2026-q3-retired-secr")
	ring, err := hash.NewMACRing(hash.SHA256, primaryKey, rotatedKey)
	if err != nil {
		return nil, fmt.Errorf("NewMACRing: %w", err)
	}
	defer ring.Zero()

	payload := []byte(`{"event":"deployment.completed","service":"billing"}`)
	oldTag, err := hash.ComputeHMAC(hash.SHA256, rotatedKey, payload)
	if err != nil {
		return nil, fmt.Errorf("ComputeHMAC: %w", err)
	}
	keyIdx, err := ring.Verify(payload, oldTag)
	if err != nil {
		return nil, fmt.Errorf("ring.Verify: %w", err)
	}

	signer, err := hash.NewWebhookSigner(hash.SHA256, 5*time.Minute, primaryKey, rotatedKey)
	if err != nil {
		return nil, fmt.Errorf("NewWebhookSigner: %w", err)
	}
	now := time.Now().UTC()
	sigHeader, err := signer.Sign(payload, now)
	if err != nil {
		return nil, fmt.Errorf("signer.Sign: %w", err)
	}
	if err := signer.Verify(payload, sigHeader, now.Add(30*time.Second)); err != nil {
		return nil, fmt.Errorf("signer.Verify: %w", err)
	}

	// 4. HKDF KeyHierarchy for domain-separated application subkeys
	kh, err := hash.NewKeyHierarchy(hash.SHA256, "showcase-app", primaryKey, []byte("prod-salt-v1"))
	if err != nil {
		return nil, fmt.Errorf("NewKeyHierarchy: %w", err)
	}
	defer kh.Zero()

	cookieKey, err := kh.Derive("session-cookie-hmac", 32)
	if err != nil {
		return nil, fmt.Errorf("kh.Derive(cookie): %w", err)
	}
	defer cookieKey.Zero()
	csrfKey, err := kh.Derive("csrf-token-hmac", 32)
	if err != nil {
		return nil, fmt.Errorf("kh.Derive(csrf): %w", err)
	}
	defer csrfKey.Zero()

	// 5. Deterministic directory manifest generation & verification
	tmpDir, err := os.MkdirTemp("", "rawgo-hash-showcase-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	if err := os.WriteFile(filepath.Join(tmpDir, "app.js"), assetBytes, 0644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "config.json"), payload, 0644); err != nil {
		return nil, err
	}

	manifest, err := hash.GenerateManifest(ctx, tmpDir, hash.WalkOptions{Algorithm: hash.BLAKE2b_256})
	if err != nil {
		return nil, fmt.Errorf("GenerateManifest: %w", err)
	}
	verifyReport, err := manifest.VerifyDir(ctx, tmpDir, true)
	if err != nil || !verifyReport.Clean() {
		return nil, fmt.Errorf("manifest.VerifyDir: %w", err)
	}

	return &ShowcaseReport{
		AssetSRI:              sums[hash.SHA384].SRI(),
		MultiHashAlgorithms:   len(sums),
		UpgradedPasswordHash:  upgradedHash,
		WebhookRotatedKeyIdx:  keyIdx,
		DerivedSubkeys:        2,
		ManifestTreeDigest:    manifest.TreeDigest.Prefixed(),
		ManifestVerifiedFiles: len(verifyReport.Verified),
	}, nil
}

func main() {
	report, err := RunShowcase(context.Background())
	if err != nil {
		fmt.Fprintf(os.Stderr, "hash-showcase failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("RawGo Hash Standalone Showcase Succeeded!\n")
	fmt.Printf("  Asset W3C SRI:          %s\n", report.AssetSRI)
	fmt.Printf("  MultiHash Algorithms:   %d\n", report.MultiHashAlgorithms)
	fmt.Printf("  Upgraded Password Hash: %s\n", report.UpgradedPasswordHash)
	fmt.Printf("  Rotated Key Ring Index: %d\n", report.WebhookRotatedKeyIdx)
	fmt.Printf("  Manifest Tree Digest:   %s (%d files verified)\n", report.ManifestTreeDigest, report.ManifestVerifiedFiles)
}
