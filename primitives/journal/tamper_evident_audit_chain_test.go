package journal

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestTamperEvidentAuditChainEd25519CheckpointAndCLI(t *testing.T) {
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

	tampered := []ChainedAuditEntry{e1, e2, e3}
	tampered[1].Outcome = "deny"
	if _, err := VerifyAuditHashChain(tampered); !errors.Is(err, ErrAuditChainTampered) {
		t.Fatalf("expected ErrAuditChainTampered on modified middle record, got %v", err)
	}
	if err := VerifyAuditCheckpointEd25519(cp, tampered, pub); !errors.Is(err, ErrAuditChainTampered) {
		t.Fatalf("expected checkpoint rejection on tampered chain, got %v", err)
	}

	var out, errOut bytes.Buffer
	if code := RunCLI(context.Background(), []string{"self-test", "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("RunCLI self-test failed code=%d stderr=%s", code, errOut.String())
	}
	var stRep JournalSelfTestReport
	if err := json.Unmarshal(out.Bytes(), &stRep); err != nil || !stRep.OK || stRep.DurableBatchSeq != 8 {
		t.Fatalf("unexpected journal self-test report: %+v err=%v", stRep, err)
	}
}
