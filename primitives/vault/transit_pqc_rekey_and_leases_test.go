package vault_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/vault"
)

func TestTransitConvergentEncryptionKeyRewrapAndDualPQSigning(t *testing.T) {
	if vault.Version != "v0.2.0" {
		t.Fatalf("expected vault.Version = v0.2.0, got %q", vault.Version)
	}

	v := vault.New()
	if _, err := v.Initialize(2, 3); err != nil {
		t.Fatalf("Vault Initialize: %v", err)
	}
	te := vault.NewTransitEngine(v)

	info, err := te.CreateTransitKey("pii-ssn", true)
	if err != nil || !info.Convergent || info.LatestVersion != 1 {
		t.Fatalf("CreateTransitKey convergent failed: info=%+v err=%v", info, err)
	}

	pt := []byte("SSN-987-65-4321")
	ctxTenantA := []byte("tenant:alpha|field:tax_id")
	ctxTenantB := []byte("tenant:bravo|field:tax_id")

	// 1. Convergent determinism: same (plaintext, context) -> byte-identical vault:v1:<b64>
	ctA1, err := te.EncryptConvergent("pii-ssn", pt, ctxTenantA)
	if err != nil || !strings.HasPrefix(ctA1, "vault:v1:") {
		t.Fatalf("EncryptConvergent ctA1 failed: ct=%q err=%v", ctA1, err)
	}
	ctA2, err := te.EncryptConvergent("pii-ssn", pt, ctxTenantA)
	if err != nil || ctA1 != ctA2 {
		t.Fatalf("expected deterministic convergent equality, got %q vs %q (err=%v)", ctA1, ctA2, err)
	}

	// Distinct context -> distinct ciphertext & cross-context decryption rejected
	ctB1, err := te.EncryptConvergent("pii-ssn", pt, ctxTenantB)
	if err != nil || ctB1 == ctA1 {
		t.Fatalf("expected distinct ciphertexts across contexts, got %q vs %q", ctA1, ctB1)
	}
	if _, err := te.DecryptTransit("pii-ssn", ctA1, ctxTenantB); !errors.Is(err, vault.ErrInvalidTransitCiphertext) {
		t.Fatalf("expected cross-context DecryptTransit rejection, got %v", err)
	}

	// Distinct plaintext under same context -> distinct nonces/ciphertexts
	ctOther, err := te.EncryptConvergent("pii-ssn", []byte("SSN-111-22-3333"), ctxTenantA)
	if err != nil || ctOther == ctA1 {
		t.Fatalf("expected distinct ciphertexts for distinct plaintexts, got %q", ctOther)
	}

	dec, err := te.DecryptTransit("pii-ssn", ctA1, ctxTenantA)
	if err != nil || !bytes.Equal(dec, pt) {
		t.Fatalf("DecryptTransit failed: got %q err=%v", string(dec), err)
	}

	// 2. Rotate transit key to v2 & RewrapCiphertext without exposing plaintext
	rotInfo, err := te.RotateTransitKey("pii-ssn")
	if err != nil || rotInfo.LatestVersion != 2 {
		t.Fatalf("RotateTransitKey failed: info=%+v err=%v", rotInfo, err)
	}
	rewrapped, err := te.RewrapCiphertext("pii-ssn", ctA1, ctxTenantA)
	if err != nil || !strings.HasPrefix(rewrapped, "vault:v2:") {
		t.Fatalf("RewrapCiphertext failed: got %q err=%v", rewrapped, err)
	}
	directV2, err := te.EncryptConvergent("pii-ssn", pt, ctxTenantA)
	if err != nil || rewrapped != directV2 {
		t.Fatalf("expected rewrapped convergent v2 ciphertext to equal fresh v2 encryption: %q vs %q", rewrapped, directV2)
	}

	if err := te.SetMinDecryptionVersion("pii-ssn", 2); err != nil {
		t.Fatalf("SetMinDecryptionVersion: %v", err)
	}
	if _, err := te.DecryptTransit("pii-ssn", ctA1, ctxTenantA); !errors.Is(err, vault.ErrKeyVersionTrimmed) {
		t.Fatalf("expected trimmed v1 ciphertext rejection, got %v", err)
	}
	decV2, err := te.DecryptTransit("pii-ssn", rewrapped, ctxTenantA)
	if err != nil || !bytes.Equal(decV2, pt) {
		t.Fatalf("DecryptTransit v2 failed: got %q err=%v", string(decV2), err)
	}

	// 3. Dual Post-Quantum + Classical Signing (FIPS 204 ML-DSA-65 + Ed25519)
	msg := []byte("release-manifest-digest:sha256:88f09c12ab")
	sigCtx := []byte("domain:supply-chain-attestation")
	dualSig, err := te.SignTransitDualPQ("pii-ssn", msg, sigCtx)
	if err != nil || dualSig.KeyVersion != 2 || !strings.HasPrefix(dualSig.WireEncoding, "vault:v2:mldsa65+ed25519:") {
		t.Fatalf("SignTransitDualPQ failed: sig=%+v err=%v", dualSig, err)
	}
	if err := te.VerifyTransitDualPQ("pii-ssn", msg, sigCtx, dualSig); err != nil {
		t.Fatalf("VerifyTransitDualPQ valid failed: %v", err)
	}

	// Wire format round-trip verification
	parsedSig, err := vault.ParseDualPQSignature(dualSig.WireEncoding)
	if err != nil {
		t.Fatalf("ParseDualPQSignature: %v", err)
	}
	if err := te.VerifyTransitDualPQ("pii-ssn", msg, sigCtx, parsedSig); err != nil {
		t.Fatalf("VerifyTransitDualPQ from wire failed: %v", err)
	}

	// Tamper ML-DSA-65 component -> must fail even though Ed25519 component is valid
	badPQ := parsedSig
	badPQ.MLDSA65Sig = append([]byte(nil), parsedSig.MLDSA65Sig...)
	badPQ.MLDSA65Sig[0] ^= 0x80
	if err := te.VerifyTransitDualPQ("pii-ssn", msg, sigCtx, badPQ); !errors.Is(err, vault.ErrDualPQSignatureInvalid) {
		t.Fatalf("expected tampered ML-DSA-65 signature to fail, got %v", err)
	}

	// Tamper Ed25519 component -> must fail even though ML-DSA-65 component is valid
	badEd := parsedSig
	badEd.Ed25519Sig = append([]byte(nil), parsedSig.Ed25519Sig...)
	badEd.Ed25519Sig[0] ^= 0x80
	if err := te.VerifyTransitDualPQ("pii-ssn", msg, sigCtx, badEd); !errors.Is(err, vault.ErrDualPQSignatureInvalid) {
		t.Fatalf("expected tampered Ed25519 signature to fail, got %v", err)
	}

	// Sealing backing Vault immediately gates TransitEngine
	v.Seal()
	if _, err := te.EncryptConvergent("pii-ssn", pt, ctxTenantA); !errors.Is(err, vault.ErrVaultSealed) {
		t.Fatalf("expected ErrVaultSealed when backing Vault is sealed, got %v", err)
	}
}

func TestShamirBarrierRekeyCeremonyAndHierarchicalLeaseTree(t *testing.T) {
	dir := t.TempDir()
	v, err := vault.Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	oldShares, err := v.Initialize(2, 3)
	if err != nil {
		t.Fatalf("Initialize(2,3): %v", err)
	}
	if _, err := v.CreateKey("treasury-kek"); err != nil {
		t.Fatalf("CreateKey: %v", err)
	}
	envCT, err := v.EncryptEnvelope("treasury-kek", []byte("swift-wire-key-2026"), []byte("aad:treasury"))
	if err != nil {
		t.Fatalf("EncryptEnvelope: %v", err)
	}
	if err := v.PutSecret("kv/treasury/root", map[string]string{"pin": "994411"}); err != nil {
		t.Fatalf("PutSecret: %v", err)
	}

	// Start barrier rekey from (2, 3) -> (3, 5)
	ceremony, err := v.StartRekeyCeremony(3, 5)
	if err != nil || ceremony.RequiredExistingShares != 2 || ceremony.NewThreshold != 3 || ceremony.NewTotalShares != 5 {
		t.Fatalf("StartRekeyCeremony failed: ceremony=%+v err=%v", ceremony, err)
	}

	// First corrupt share attempt resets quorum and returns ErrRekeyHashMismatch
	if _, err := v.SubmitUnsealShareForRekey(oldShares[0]); err != nil {
		t.Fatalf("SubmitUnsealShareForRekey valid[0]: %v", err)
	}
	forged := vault.Share{X: oldShares[1].X, Y: append([]byte(nil), oldShares[1].Y...)}
	forged.Y[0] ^= 0xFF
	if _, err := v.SubmitUnsealShareForRekey(forged); !errors.Is(err, vault.ErrRekeyHashMismatch) {
		t.Fatalf("expected ErrRekeyHashMismatch on forged share, got %v", err)
	}

	// Submit valid 2-of-3 quorum to complete barrier rekey
	step1, err := v.SubmitUnsealShareForRekey(oldShares[2])
	if err != nil || step1.Completed || step1.Remaining != 1 {
		t.Fatalf("expected 1 share remaining, got %+v err=%v", step1, err)
	}
	rekeyRes, err := v.SubmitUnsealShareForRekey(oldShares[0])
	if err != nil || !rekeyRes.Completed || len(rekeyRes.NewShares) != 5 || len(rekeyRes.ShareCommitments) != 5 {
		t.Fatalf("expected completed 3-of-5 rekey result, got %+v err=%v", rekeyRes, err)
	}

	// Verify deterministic SHA-256 commitments for every new share
	for _, sh := range rekeyRes.NewShares {
		comm := rekeyRes.ShareCommitments[sh.X]
		if !vault.VerifyShareCommitment(sh, comm) {
			t.Fatalf("VerifyShareCommitment failed for new share X=%d", sh.X)
		}
		tampered := vault.Share{X: sh.X, Y: append([]byte(nil), sh.Y...)}
		tampered.Y[len(tampered.Y)-1] ^= 0x01
		if vault.VerifyShareCommitment(tampered, comm) {
			t.Fatalf("VerifyShareCommitment accepted tampered share X=%d", sh.X)
		}
	}

	// Reopen durable Vault from disk: old 2-of-3 shares MUST fail, new 3-of-5 shares MUST unseal and preserve KEKs + secrets!
	v.Seal()
	vReopened, err := vault.Open(dir)
	if err != nil {
		t.Fatalf("Open reopened: %v", err)
	}
	_, _, _ = vReopened.SubmitUnsealShare(oldShares[0])
	_, _, _ = vReopened.SubmitUnsealShare(oldShares[1])
	if _, _, err := vReopened.SubmitUnsealShare(oldShares[2]); err == nil {
		t.Fatalf("SECURITY FAILURE: retired pre-rekey Shamir shares unsealed rekeyed Vault")
	}

	// Unseal with 3 of the 5 new Shamir shares: [4, 1, 3]
	if _, _, err := vReopened.SubmitUnsealShare(rekeyRes.NewShares[4]); err != nil {
		t.Fatalf("new share[4]: %v", err)
	}
	if _, _, err := vReopened.SubmitUnsealShare(rekeyRes.NewShares[1]); err != nil {
		t.Fatalf("new share[1]: %v", err)
	}
	unsealed, rem, err := vReopened.SubmitUnsealShare(rekeyRes.NewShares[3])
	if err != nil || !unsealed || rem != 0 {
		t.Fatalf("expected unsealed with 3 new shares, got unsealed=%v rem=%d err=%v", unsealed, rem, err)
	}

	decEnv, err := vReopened.DecryptEnvelope(envCT, []byte("aad:treasury"))
	if err != nil || string(decEnv) != "swift-wire-key-2026" {
		t.Fatalf("DecryptEnvelope after barrier rekey failed: got %q err=%v", string(decEnv), err)
	}
	sec, err := vReopened.GetSecret("kv/treasury/root")
	if err != nil || sec["pin"] != "994411" {
		t.Fatalf("GetSecret after barrier rekey failed: got %+v err=%v", sec, err)
	}
	if !vReopened.VerifyAuditChain() {
		t.Fatalf("VerifyAuditChain failed after barrier rekey")
	}

	// Hierarchical Lease Tree: parent TTL clamping + prefix & parent-cascade revocation
	ltm := vault.NewLeaseTreeManager()
	now := time.Now().UTC()

	rootSession, err := ltm.IssueHierarchicalLease("auth/approle/prod", "", 10*time.Minute, map[string]string{"role": "payments-worker"})
	if err != nil {
		t.Fatalf("IssueHierarchicalLease root: %v", err)
	}
	// Request 1h child TTL under 10m parent -> must clamp to rootSession.ExpiresAt
	dbPrimary, err := ltm.IssueHierarchicalLease("db/postgres/orders", rootSession.LeaseID, time.Hour, map[string]string{"db": "orders_rw"})
	if err != nil {
		t.Fatalf("IssueHierarchicalLease dbPrimary: %v", err)
	}
	if dbPrimary.ExpiresAt.After(rootSession.ExpiresAt) {
		t.Fatalf("expected child lease ExpiresAt (%v) clamped to parent (%v)", dbPrimary.ExpiresAt, rootSession.ExpiresAt)
	}
	dbReplica, err := ltm.IssueHierarchicalLease("db/postgres/analytics", dbPrimary.LeaseID, 5*time.Minute, nil)
	if err != nil {
		t.Fatalf("IssueHierarchicalLease dbReplica: %v", err)
	}
	unrelated, err := ltm.IssueHierarchicalLease("aws/sts/audit-reader", "", 30*time.Minute, nil)
	if err != nil {
		t.Fatalf("IssueHierarchicalLease unrelated: %v", err)
	}

	// Revoking parent auth/approle/prod must cascade to dbPrimary AND grandchild dbReplica across prefixes!
	revokedIDs, err := ltm.RevokeLeasePrefix("auth/approle/prod")
	if err != nil || len(revokedIDs) != 3 {
		t.Fatalf("expected 3 cascaded revoked leases, got %v (err=%v)", revokedIDs, err)
	}
	if ltm.IsLeaseActive(rootSession.LeaseID, now) || ltm.IsLeaseActive(dbPrimary.LeaseID, now) || ltm.IsLeaseActive(dbReplica.LeaseID, now) {
		t.Fatalf("expected entire descendant lease tree to be inactive after parent prefix revocation")
	}
	if !ltm.IsLeaseActive(unrelated.LeaseID, now) {
		t.Fatalf("expected unrelated lease prefix to remain active")
	}
}

func BenchmarkTransitConvergentEncryptDecrypt(b *testing.B) {
	te := vault.NewTransitEngine()
	if _, err := te.CreateTransitKey("bench-conv", true); err != nil {
		b.Fatal(err)
	}
	pt := []byte("acct:DE89370400440532013000|limit:250000")
	ctx := []byte("tenant:eu-west-1")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ct, err := te.EncryptConvergent("bench-conv", pt, ctx)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := te.DecryptTransit("bench-conv", ct, ctx); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkTransitDualPQSignVerify(b *testing.B) {
	te := vault.NewTransitEngine()
	if _, err := te.CreateTransitKey("bench-pq", false); err != nil {
		b.Fatal(err)
	}
	msg := []byte("sbom-provenance-root-sha256:9f86d081884c7d659a2feaa0c55ad015")
	ctx := []byte("rawgo-release-v1.8.0")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sig, err := te.SignTransitDualPQ("bench-pq", msg, ctx)
		if err != nil {
			b.Fatal(err)
		}
		if err := te.VerifyTransitDualPQ("bench-pq", msg, ctx, sig); err != nil {
			b.Fatal(err)
		}
	}
}
