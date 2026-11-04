package auth

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestMFA_EnrollmentLoginReplayRecoveryAndStepUp(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 3, 14, 0, 0, 0, time.UTC)

	authn, err := NewAuthenticator(Config{
		Store:          NewMemoryStore(),
		Hasher:         TestPasswordHasher(),
		EncryptionKey:  []byte("master-encryption-key-for-mfa-secrets-32b"),
		StepUpWindow:   10 * time.Minute,
		Clock:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}

	reg, err := authn.Register(ctx, RegisterInput{
		Email:      "mfa-user@example.com",
		Password:   "StrongMFAPassword!2026",
		AutoVerify: true,
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	// 1. BeginMFAEnrollment must NOT enable MFA until confirmed
	ticket, err := authn.BeginMFAEnrollment(ctx, reg.Account.ID)
	if err != nil {
		t.Fatalf("BeginMFAEnrollment: %v", err)
	}
	acctBeforeConfirm, _ := authn.Store().GetAccountByID(ctx, reg.Account.ID)
	if acctBeforeConfirm.MFAEnabled {
		t.Fatalf("MFAEnabled must remain false before ConfirmMFAEnrollment")
	}

	// Confirm with wrong code must fail
	if _, err := authn.ConfirmMFAEnrollment(ctx, reg.Account.ID, "000000"); !errors.Is(err, ErrInvalidMFACode) {
		t.Fatalf("expected ErrInvalidMFACode for bad confirmation code, got %v", err)
	}

	// Confirm with valid TOTP code at timestamp `now`
	validCode, _, err := GenerateTOTPCode(ticket.Secret, now, ticket.Period, ticket.Digits)
	if err != nil {
		t.Fatalf("GenerateTOTPCode: %v", err)
	}
	recoveryCodes, err := authn.ConfirmMFAEnrollment(ctx, reg.Account.ID, validCode)
	if err != nil || len(recoveryCodes) != 8 {
		t.Fatalf("ConfirmMFAEnrollment failed: codes=%d err=%v", len(recoveryCodes), err)
	}

	// 2. Primary password login now returns StageMFARequired and nil Principal
	now = now.Add(35 * time.Second) // Advance to next 30s TOTP step
	step1, err := authn.AuthenticatePassword(ctx, LoginInput{
		Identifier: "mfa-user@example.com",
		Password:   "StrongMFAPassword!2026",
		ClientIP:   "192.0.2.10",
		RememberMe: true,
	})
	if err != nil {
		t.Fatalf("AuthenticatePassword: %v", err)
	}
	if step1.Stage != StageMFARequired || step1.Principal != nil || step1.MFAPendingTicket == "" {
		t.Fatalf("expected StageMFARequired with nil Principal, got %+v", step1)
	}

	// 3. Complete MFA login with current TOTP code
	loginCode, _, _ := GenerateTOTPCode(ticket.Secret, now, ticket.Period, ticket.Digits)
	step2, err := authn.VerifyMFALogin(ctx, step1.MFAPendingTicket, loginCode, "192.0.2.10", "TestAgent", false)
	if err != nil {
		t.Fatalf("VerifyMFALogin failed: %v", err)
	}
	if step2.Stage != StageAuthenticated || step2.Principal == nil || step2.Principal.Assurance != AssuranceAAL2 {
		t.Fatalf("expected StageAuthenticated with AAL2 Principal, got %+v", step2)
	}
	if step2.RememberToken == nil {
		t.Fatalf("expected RememberToken to carry over from step1 RememberMe=true")
	}

	// Re-using the same MFAPendingTicket must fail with ErrChallengeConsumed
	_, err = authn.VerifyMFALogin(ctx, step1.MFAPendingTicket, loginCode, "192.0.2.10", "TestAgent", false)
	if !errors.Is(err, ErrChallengeConsumed) {
		t.Fatalf("expected ErrChallengeConsumed on replayed MFAPendingTicket, got %v", err)
	}

	// Replaying the SAME TOTP code within the same 30s step on a fresh login must be rejected!
	step1Replay, _ := authn.AuthenticatePassword(ctx, LoginInput{
		Identifier: "mfa-user@example.com",
		Password:   "StrongMFAPassword!2026",
		ClientIP:   "192.0.2.10",
	})
	_, err = authn.VerifyMFALogin(ctx, step1Replay.MFAPendingTicket, loginCode, "192.0.2.10", "TestAgent", false)
	if !errors.Is(err, ErrInvalidMFACode) {
		t.Fatalf("expected replayed TOTP code in same 30s window to fail with ErrInvalidMFACode, got %v", err)
	}

	// 4. Using a single-use recovery code succeeds once and fails on second use
	step1Rec, _ := authn.AuthenticatePassword(ctx, LoginInput{
		Identifier: "mfa-user@example.com",
		Password:   "StrongMFAPassword!2026",
		ClientIP:   "192.0.2.10",
	})
	recResult, err := authn.VerifyMFALogin(ctx, step1Rec.MFAPendingTicket, recoveryCodes[0], "192.0.2.10", "TestAgent", false)
	if err != nil || recResult.Principal == nil || !recResult.Principal.IsMFAVerified() {
		t.Fatalf("VerifyMFALogin with recovery code failed: %v", err)
	}

	// Second use of the same recovery code must fail
	step1RecAgain, _ := authn.AuthenticatePassword(ctx, LoginInput{
		Identifier: "mfa-user@example.com",
		Password:   "StrongMFAPassword!2026",
		ClientIP:   "192.0.2.10",
	})
	_, err = authn.VerifyMFALogin(ctx, step1RecAgain.MFAPendingTicket, recoveryCodes[0], "192.0.2.10", "TestAgent", false)
	if !errors.Is(err, ErrInvalidMFACode) {
		t.Fatalf("expected consumed recovery code to fail with ErrInvalidMFACode, got %v", err)
	}

	// 5. Step-Up enforcement for DisableMFA
	now = now.Add(20 * time.Minute) // Principal's StepUpAt is now older than 10m StepUpWindow
	err = authn.DisableMFA(ctx, recResult.Principal, recoveryCodes[1])
	if !errors.Is(err, ErrRecentAuthRequired) {
		t.Fatalf("expected ErrRecentAuthRequired when StepUpAt is stale, got %v", err)
	}

	// Refresh StepUpAt via StepUpWithPassword, then DisableMFA succeeds
	elevated, err := authn.StepUpWithPassword(ctx, recResult.Principal, "StrongMFAPassword!2026")
	if err != nil {
		t.Fatalf("StepUpWithPassword: %v", err)
	}
	if err := authn.DisableMFA(ctx, elevated, recoveryCodes[1]); err != nil {
		t.Fatalf("DisableMFA after step-up failed: %v", err)
	}
	acctAfterDisable, _ := authn.Store().GetAccountByID(ctx, reg.Account.ID)
	if acctAfterDisable.MFAEnabled {
		t.Fatalf("expected MFAEnabled=false after DisableMFA")
	}
}

func TestChallenges_ConcurrentSingleUseResetAndMagicLink(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 3, 15, 0, 0, 0, time.UTC)
	inbox := NewMemoryChallengeInbox()

	authn, _ := NewAuthenticator(Config{
		Store:     NewMemoryStore(),
		Hasher:    TestPasswordHasher(),
		Deliverer: inbox,
		Clock:     func() time.Time { return now },
	})

	_, err := authn.Register(ctx, RegisterInput{
		Email:      "reset@example.com",
		Password:   "InitialPassword!2026",
		AutoVerify: true,
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	// Enumeration-safe RequestPasswordReset for non-existent user returns ("", nil)
	nonExistentTok, err := authn.RequestPasswordReset(ctx, "default", "ghost@example.com")
	if err != nil || nonExistentTok != "" {
		t.Fatalf("expected ('', nil) for unknown email reset, got (%q, %v)", nonExistentTok, err)
	}

	// Request password reset for valid user
	resetTok, err := authn.RequestPasswordReset(ctx, "default", "reset@example.com")
	if err != nil || resetTok == "" {
		t.Fatalf("RequestPasswordReset failed: %v", err)
	}

	// Cross-purpose replay check: reset token cannot be used as VerifyEmail or VerifyMagicLink
	if _, err := authn.VerifyEmail(ctx, resetTok); !errors.Is(err, ErrChallengeInvalid) {
		t.Fatalf("expected ErrChallengeInvalid when using reset token in VerifyEmail, got %v", err)
	}
	if _, err := authn.VerifyMagicLink(ctx, resetTok, "127.0.0.1"); !errors.Is(err, ErrChallengeInvalid) {
		t.Fatalf("expected ErrChallengeInvalid when using reset token in VerifyMagicLink, got %v", err)
	}

	// Race 24 concurrent goroutines attempting to consume the same single-use reset token!
	const workers = 24
	var wg sync.WaitGroup
	wg.Add(workers)
	var winCount atomic.Int32
	var consumedCount atomic.Int32

	for i := 0; i < workers; i++ {
		go func(idx int) {
			defer wg.Done()
			newPw := fmt.Sprintf("ResetRaceWinnerPass!%02d", idx)
			_, err := authn.CompletePasswordReset(ctx, resetTok, newPw)
			if err == nil {
				winCount.Add(1)
			} else if errors.Is(err, ErrChallengeConsumed) {
				consumedCount.Add(1)
			} else {
				t.Errorf("unexpected error in concurrent reset: %v", err)
			}
		}(i)
	}
	wg.Wait()

	if winCount.Load() != 1 || consumedCount.Load() != workers-1 {
		t.Fatalf("expected 1 winner and %d ErrChallengeConsumed, got win=%d consumed=%d",
			workers-1, winCount.Load(), consumedCount.Load())
	}

	// Magic link passwordless login + expiration check
	magicTok, err := authn.RequestMagicLink(ctx, "default", "reset@example.com")
	if err != nil || magicTok == "" {
		t.Fatalf("RequestMagicLink: %v", err)
	}
	now = now.Add(20 * time.Minute) // Past 15m MagicLinkTTL
	if _, err := authn.VerifyMagicLink(ctx, magicTok, "127.0.0.1"); !errors.Is(err, ErrChallengeExpired) {
		t.Fatalf("expected ErrChallengeExpired, got %v", err)
	}
}

func TestAPIKeys_IssueVerifyScopeRotateAndRevoke(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 3, 16, 0, 0, 0, time.UTC)

	authn, _ := NewAuthenticator(Config{
		Store:  NewMemoryStore(),
		Hasher: TestPasswordHasher(),
		Clock:  func() time.Time { return now },
	})

	reg, _ := authn.Register(ctx, RegisterInput{
		Email:      "svc@example.com",
		Password:   "ServiceAccountPass!2026",
		Roles:      []string{"developer"},
		AutoVerify: true,
	})

	issued, err := authn.IssueAPIKey(ctx, reg.Account.ID, "ci-deploy", []string{"deployments:read", "deployments:write"}, time.Hour)
	if err != nil {
		t.Fatalf("IssueAPIKey: %v", err)
	}

	// Verify with allowed scope
	p, rec, err := authn.VerifyAPIKey(ctx, issued.RawKey, "deployments:write")
	if err != nil || p == nil || rec.ID != issued.Record.ID {
		t.Fatalf("VerifyAPIKey failed: %v", err)
	}

	// Verify with missing scope must return ErrInsufficientScope
	_, _, err = authn.VerifyAPIKey(ctx, issued.RawKey, "billing:admin")
	if !errors.Is(err, ErrInsufficientScope) {
		t.Fatalf("expected ErrInsufficientScope, got %v", err)
	}

	// Rotate API key: old key becomes ErrTokenRevoked, new key works
	rotated, err := authn.RotateAPIKey(ctx, issued.Record.ID, 2*time.Hour)
	if err != nil {
		t.Fatalf("RotateAPIKey: %v", err)
	}
	if _, _, err := authn.VerifyAPIKey(ctx, issued.RawKey); !errors.Is(err, ErrTokenRevoked) {
		t.Fatalf("expected old key to return ErrTokenRevoked after rotation, got %v", err)
	}
	if _, _, err := authn.VerifyAPIKey(ctx, rotated.RawKey, "deployments:read"); err != nil {
		t.Fatalf("expected rotated key to verify, got %v", err)
	}

	// Expiration enforcement
	now = now.Add(3 * time.Hour)
	if _, _, err := authn.VerifyAPIKey(ctx, rotated.RawKey); !errors.Is(err, ErrTokenExpired) {
		t.Fatalf("expected ErrTokenExpired, got %v", err)
	}
}

func TestRememberMe_RotationAndTheftDetection(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 3, 17, 0, 0, 0, time.UTC)

	authn, _ := NewAuthenticator(Config{
		Store:  NewMemoryStore(),
		Hasher: TestPasswordHasher(),
		Clock:  func() time.Time { return now },
	})

	reg, _ := authn.Register(ctx, RegisterInput{
		Email:      "remember@example.com",
		Password:   "RememberMePass!2026",
		AutoVerify: true,
	})

	// Issue two remember tokens (e.g. Laptop and Phone)
	laptopToken1, err := authn.IssueRememberToken(ctx, reg.Account, "Laptop/1.0")
	if err != nil {
		t.Fatalf("IssueRememberToken laptop: %v", err)
	}
	phoneToken1, err := authn.IssueRememberToken(ctx, reg.Account, "Phone/1.0")
	if err != nil {
		t.Fatalf("IssueRememberToken phone: %v", err)
	}

	// Laptop authenticates and receives rotated validator (laptopToken2)
	p, laptopToken2, err := authn.AuthenticateRememberToken(ctx, laptopToken1.RawToken, "Laptop/1.0")
	if err != nil || p == nil || laptopToken2.RawToken == laptopToken1.RawToken {
		t.Fatalf("AuthenticateRememberToken failed: %v", err)
	}

	// Now simulate token theft: an attacker (or victim after theft) presents the old laptopToken1!
	// This must return ErrRememberTokenTheft AND purge ALL remember-me tokens for the account (including phoneToken1 and laptopToken2).
	_, _, err = authn.AuthenticateRememberToken(ctx, laptopToken1.RawToken, "Attacker/1.0")
	if !errors.Is(err, ErrRememberTokenTheft) {
		t.Fatalf("expected ErrRememberTokenTheft when replaying rotated validator, got %v", err)
	}

	// Both laptopToken2 and phoneToken1 must now be purged!
	if _, _, err := authn.AuthenticateRememberToken(ctx, laptopToken2.RawToken, "Laptop/1.0"); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("expected laptopToken2 to be purged after theft detection, got %v", err)
	}
	if _, _, err := authn.AuthenticateRememberToken(ctx, phoneToken1.RawToken, "Phone/1.0"); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("expected phoneToken1 to be purged after theft detection, got %v", err)
	}
}

func TestLoginThrottler_AntiLockoutIsolation(t *testing.T) {
	now := time.Date(2026, 11, 3, 18, 0, 0, 0, time.UTC)
	throttler := NewLoginThrottler(ThrottleConfig{
		MaxPairFailures: 3,
		MaxIPFailures:   5,
		Window:          10 * time.Minute,
		LockoutDuration: 15 * time.Minute,
	})

	// Attacker from 203.0.113.99 fails 3 times against alice@example.com
	for i := 0; i < 3; i++ {
		_, err := throttler.RecordFailure("203.0.113.99", "alice@example.com", now)
		if i < 2 && err != nil {
			t.Fatalf("unexpected rate limit on attempt %d: %v", i+1, err)
		}
		if i == 2 && !errors.Is(err, ErrRateLimited) {
			t.Fatalf("expected ErrRateLimited on 3rd failure from attacker IP, got %v", err)
		}
	}

	// Attacker IP is now blocked on alice@example.com
	if _, err := throttler.Check("203.0.113.99", "alice@example.com", now); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected attacker IP to be throttled")
	}

	// Legitimate Alice from 198.51.100.42 is NOT locked out!
	if _, err := throttler.Check("198.51.100.42", "alice@example.com", now); err != nil {
		t.Fatalf("legitimate user from clean IP must not be locked out by attacker IP: %v", err)
	}

	// Attacker from 203.0.113.99 sprays 2 more accounts (total 5 IP failures -> trips MaxIPFailures)
	_, _ = throttler.RecordFailure("203.0.113.99", "bob@example.com", now)
	_, err := throttler.RecordFailure("203.0.113.99", "charlie@example.com", now)
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected IP bucket to trip on 5th failure across accounts, got %v", err)
	}
	if _, err := throttler.Check("203.0.113.99", "dave@example.com", now); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected attacker IP to be blocked globally across all accounts")
	}
}
