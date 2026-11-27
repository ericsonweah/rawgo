package journal

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"
	"time"
)

func TestTamperEvidentAuditChainAndEd25519Checkpoint(t *testing.T) {
	t0 := time.Date(2026, time.November, 19, 13, 0, 0, 0, time.UTC)
	e1 := AppendChainedAuditEntry(nil, "evt_1", "org_1", "admin@acme.test", "org.create", "org:org_1", "allow", []byte(`{"name":"Acme"}`), t0)
	e2 := AppendChainedAuditEntry(&e1, "evt_2", "org_1", "admin@acme.test", "secret.rotate", "env:prod", "allow", []byte(`{"key":"DB_PASS","ver":2}`), t0.Add(time.Minute))
	e3 := AppendChainedAuditEntry(&e2, "evt_3", "org_1", "intruder@evil.test", "sso.oidc_login", "sso:okta", "deny", []byte(`{"reason":"domain_rejected"}`), t0.Add(2*time.Minute))

	chain := []ChainedAuditEntry{e1, e2, e3}
	n, err := VerifyAuditHashChain(chain)
	if err != nil || n != 3 {
		t.Fatalf("VerifyAuditHashChain failed: n=%d err=%v", n, err)
	}

	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	cp, err := SignAuditCheckpointEd25519("org_1", chain, "key-1", priv, t0.Add(3*time.Minute))
	if err != nil {
		t.Fatalf("SignAuditCheckpointEd25519: %v", err)
	}
	if err := VerifyAuditCheckpointEd25519(cp, chain, pub); err != nil {
		t.Fatalf("VerifyAuditCheckpointEd25519 expected pass: %v", err)
	}

	// Mutating any historic event field MUST break hash-chain & checkpoint verification!
	tampered := []ChainedAuditEntry{e1, e2, e3}
	tampered[1].Outcome = "deny"
	if _, err := VerifyAuditHashChain(tampered); !errors.Is(err, ErrAuditChainTampered) {
		t.Fatalf("expected ErrAuditChainTampered on modified middle record, got %v", err)
	}
	if err := VerifyAuditCheckpointEd25519(cp, tampered, pub); !errors.Is(err, ErrAuditChainTampered) {
		t.Fatalf("expected checkpoint rejection on tampered chain, got %v", err)
	}
}
