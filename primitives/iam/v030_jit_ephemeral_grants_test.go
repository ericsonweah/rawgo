package iam

import (
	"errors"
	"testing"
	"time"
)

func TestJITGrantPeerApprovalVerificationExpiryAndRevocation(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	now := time.Date(2026, 11, 19, 17, 0, 0, 0, time.UTC)

	// 1. Peer-reviewed JIT grant starts pending and rejects self-approval.
	pending, err := NewJITGrant(JITGrantSpec{
		GrantID:             "jit-test-1",
		OrgID:               "org-alpha",
		EnvironmentID:       "env-prod",
		SubjectUserID:       "usr-viewer",
		SubjectEmail:        "viewer@example.test",
		ElevatedRole:        "admin",
		TicketRef:           "INC-4091",
		Justification:       "Investigate production webhook latency spike",
		TTL:                 30 * time.Minute,
		RequirePeerApproval: true,
	}, secret, now)
	if err != nil {
		t.Fatalf("NewJITGrant: %v", err)
	}
	if pending.Status != "pending_approval" || pending.Token != "" {
		t.Fatalf("expected pending_approval without token, got %+v", pending)
	}
	if _, err := ApproveAndMintJITLease(pending, "usr-viewer", secret, now); !errors.Is(err, ErrJITSelfApprovalForbidden) {
		t.Fatalf("expected ErrJITSelfApprovalForbidden on self-approval, got %v", err)
	}

	// 2. Peer approval mints verifiable HMAC-SHA256 capability token.
	active, err := ApproveAndMintJITLease(pending, "usr-owner", secret, now)
	if err != nil {
		t.Fatalf("ApproveAndMintJITLease: %v", err)
	}
	verified, err := VerifyJITCapabilityToken(active.Token, secret, nil, now.Add(10*time.Minute))
	if err != nil || verified.ElevatedRole != "admin" || verified.SubjectUserID != "usr-viewer" {
		t.Fatalf("VerifyJITCapabilityToken valid window failed: lease=%+v err=%v", verified, err)
	}

	// 3. Expired and revoked tokens are rejected deterministically.
	if _, err := VerifyJITCapabilityToken(active.Token, secret, nil, now.Add(31*time.Minute)); !errors.Is(err, ErrJITTokenInvalid) {
		t.Fatalf("expected expired token rejection, got %v", err)
	}
	if _, err := VerifyJITCapabilityToken(active.Token, secret, map[string]bool{"jit-test-1": true}, now.Add(5*time.Minute)); !errors.Is(err, ErrJITTokenInvalid) {
		t.Fatalf("expected revoked token rejection, got %v", err)
	}

	// 4. Emergency break-glass mints immediately with BreakGlass=true claim.
	bg, err := NewJITGrant(JITGrantSpec{
		GrantID:             "jit-bg-1",
		OrgID:               "org-alpha",
		SubjectUserID:       "usr-oncall",
		ElevatedRole:        "operator",
		TicketRef:           "SEV1-99",
		Justification:       "Emergency database connection pool recovery",
		TTL:                 15 * time.Minute,
		BreakGlass:          true,
		RequirePeerApproval: true,
	}, secret, now)
	if err != nil || bg.Status != "active" || !bg.BreakGlass || bg.Token == "" {
		t.Fatalf("expected immediate break-glass active token, got %+v (err=%v)", bg, err)
	}
}
