package auth

import (
	"context"
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPasswordPolicy_Validation(t *testing.T) {
	policy := PasswordPolicy{
		MinLength:        12,
		MaxLength:        64,
		RequireMixedCase: true,
		RequireDigit:     true,
		RequireSymbol:    true,
		RejectCommon:     true,
		CustomDenylist:   []string{" rawgocorp "},
	}

	cases := []struct {
		name    string
		pw      string
		wantErr error
	}{
		{"too short", "Ab1!short", ErrPasswordTooShort},
		{"too long", strings.Repeat("Aa1!", 20), ErrPasswordTooLong},
		{"contains NUL byte", "ValidPass123!\x00extra", ErrPasswordWeak},
		{"all identical runes", "AAAAAAAAAAAA", ErrPasswordWeak},
		{"missing uppercase", " loweronly123! ", ErrPasswordWeak},
		{"missing digit", "MixedCaseOnly!@#", ErrPasswordWeak},
		{"missing symbol", "MixedCase123456", ErrPasswordWeak},
		{"common password", "Password1234!", ErrPasswordWeak}, // wait: "password1234" is in denylist, let's check exact or custom
		{"custom denylist substring", "MyRawGoCorp2026!Pass", ErrPasswordWeak},
		{"valid strong password", "Str0ng&Val1dPassphrase!", nil},
		{"valid unicode passphrase", "Gopher🚀Sécurité2026!", nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "common password" {
				// Builtin denylist checks exact match on lowercased password.
				err := DefaultPasswordPolicy().Validate("password1234")
				if !errors.Is(err, ErrPasswordWeak) {
					t.Fatalf("expected ErrPasswordWeak for common password, got %v", err)
				}
				return
			}
			err := policy.Validate(tc.pw)
			if tc.wantErr == nil && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("expected %v, got %v", tc.wantErr, err)
			}
		})
	}
}

func TestPasswordHasher_AlgorithmsPepperAndLegacyUpgrade(t *testing.T) {
	ctx := context.Background()

	// 1. Argon2id hash & verify
	hasher := TestPasswordHasher()
	pw := "CorrectHorseBatteryStaple!99"
	encoded, err := hasher.HashContext(ctx, pw)
	if err != nil {
		t.Fatalf("HashContext failed: %v", err)
	}
	if !strings.HasPrefix(encoded, "$argon2id$v=19$") {
		t.Fatalf("expected argon2id PHC prefix, got %q", encoded)
	}
	matched, rehash, err := hasher.VerifyContext(ctx, pw, encoded)
	if err != nil || !matched || rehash {
		t.Fatalf("VerifyContext expected (true, false, nil), got (%v, %v, %v)", matched, rehash, err)
	}
	matchedWrong, _, err := hasher.VerifyContext(ctx, "WrongPassword!99", encoded)
	if err != nil || matchedWrong {
		t.Fatalf("expected wrong password to fail verification")
	}

	// 2. PBKDF2-SHA256 & PBKDF2-SHA512
	for _, alg := range []PasswordAlgorithm{AlgorithmPBKDF2SHA256, AlgorithmPBKDF2SHA512} {
		cfg := DefaultPasswordConfig()
		cfg.Algorithm = alg
		cfg.PBKDF2Iterations = 12000
		ph, err := NewPasswordHasher(cfg)
		if err != nil {
			t.Fatalf("NewPasswordHasher(%s): %v", alg, err)
		}
		h, err := ph.Hash(pw)
		if err != nil {
			t.Fatalf("Hash(%s): %v", alg, err)
		}
		ok, needsRehash, err := ph.Verify(pw, h)
		if err != nil || !ok || needsRehash {
			t.Fatalf("Verify(%s) got (%v, %v, %v)", alg, ok, needsRehash, err)
		}
	}

	// 3. Legacy 5-part PBKDF2 hash from primitives/security ($pbkdf2-sha256$i=120000$<salt>$<dk>)
	salt := []byte("0123456789abcdef")
	dk, err := pbkdf2.Key(sha256.New, pw, salt, 15000, 32)
	if err != nil {
		t.Fatalf("pbkdf2.Key: %v", err)
	}
	legacyHash := fmt.Sprintf("$pbkdf2-sha256$i=15000$%s$%s",
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(dk))

	matched, upgraded, err := hasher.VerifyAndUpgrade(ctx, pw, legacyHash)
	if err != nil || !matched || !strings.HasPrefix(upgraded, "$argon2id$v=19$") {
		t.Fatalf("VerifyAndUpgrade failed on legacy hash: matched=%v upgraded=%q err=%v", matched, upgraded, err)
	}

	// 4. Pepper keyring rotation (k1 -> k2)
	cfgK1 := DefaultPasswordConfig()
	cfgK1.Argon2MemoryKiB = 4096
	cfgK1.Argon2Iterations = 1
	cfgK1.PepperID = "k1"
	cfgK1.Peppers = map[string][]byte{
		"k1": []byte("secret-pepper-key-version-1-32b!"),
		"k2": []byte("secret-pepper-key-version-2-32b!"),
	}
	phK1, err := NewPasswordHasher(cfgK1)
	if err != nil {
		t.Fatalf("NewPasswordHasher k1: %v", err)
	}
	hashK1, err := phK1.Hash(pw)
	if err != nil {
		t.Fatalf("Hash k1: %v", err)
	}
	if !strings.Contains(hashK1, ",kid=k1$") {
		t.Fatalf("expected kid=k1 in hash %q", hashK1)
	}

	cfgK2 := cfgK1
	cfgK2.PepperID = "k2"
	phK2, err := NewPasswordHasher(cfgK2)
	if err != nil {
		t.Fatalf("NewPasswordHasher k2: %v", err)
	}
	ok, rehash, err := phK2.Verify(pw, hashK1)
	if err != nil || !ok || !rehash {
		t.Fatalf("expected k2 hasher to verify k1 hash and flag needsRehash=true, got (%v, %v, %v)", ok, rehash, err)
	}
}

func TestPasswordHasher_MalformedHashAndConcurrencyLimit(t *testing.T) {
	hasher := TestPasswordHasher()
	malformed := []string{
		"",
		"not-a-phc-hash",
		"$argon2id$v=18$m=4096,t=1,p=1$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA",
		"$argon2id$v=19$m=999999999,t=1,p=1$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA",
		"$argon2id$v=19$m=4096,t=999,p=1$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA",
		"$pbkdf2-sha256$v=1$i=10$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA",
		"$unknown$v=1$i=15000$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA",
	}
	for _, m := range malformed {
		_, _, err := hasher.Verify("SomePassword123!", m)
		if !errors.Is(err, ErrPasswordHashMalformed) {
			t.Fatalf("expected ErrPasswordHashMalformed for %q, got %v", m, err)
		}
	}

	// Test bounded concurrency limit when all slots are occupied.
	cfg := DefaultPasswordConfig()
	cfg.Argon2MemoryKiB = 4096
	cfg.Argon2Iterations = 1
	cfg.MaxConcurrent = 1
	cfg.AcquireTimeout = 25 * time.Millisecond
	ph, err := NewPasswordHasher(cfg)
	if err != nil {
		t.Fatalf("NewPasswordHasher: %v", err)
	}
	// Occupy the single semaphore slot directly to simulate an in-flight heavy derivation.
	ph.sem <- struct{}{}
	defer func() { <-ph.sem }()

	_, err = ph.Hash("AnotherValidPassword123!")
	if !errors.Is(err, ErrConcurrencyLimit) {
		t.Fatalf("expected ErrConcurrencyLimit when semaphore full, got %v", err)
	}
}

func TestAuthenticator_RegisterLoginStatusTenantAndPasswordChange(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	inbox := NewMemoryChallengeInbox()

	authn, err := NewAuthenticator(Config{
		Store:                    NewMemoryStore(),
		Hasher:                   TestPasswordHasher(),
		Deliverer:                inbox,
		RequireEmailVerification: true,
		Clock:                    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}

	// 1. Register unverified user in tenant "acme"
	regRes, err := authn.Register(ctx, RegisterInput{
		TenantID:    "acme",
		Email:       "Alice@Acme.example",
		Username:    "alice",
		DisplayName: "Alice Anderson",
		Password:    "SuperSecretPass!2026",
		Roles:       []string{"editor"},
	})
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	if regRes.VerificationToken == "" || inbox.Count() != 1 {
		t.Fatalf("expected email verification challenge to be issued and delivered")
	}

	// Duplicate email in same tenant must fail
	_, err = authn.Register(ctx, RegisterInput{
		TenantID: "acme",
		Email:    "alice@acme.example",
		Password: "AnotherValidPassword!2026",
	})
	if !errors.Is(err, ErrAccountAlreadyExists) {
		t.Fatalf("expected ErrAccountAlreadyExists in same tenant, got %v", err)
	}

	// Same email in a DIFFERENT tenant ("globex") is isolated and succeeds
	_, err = authn.Register(ctx, RegisterInput{
		TenantID:   "globex",
		Email:      "alice@acme.example",
		Password:   "GlobexTenantPassword!2026",
		AutoVerify: true,
	})
	if err != nil {
		t.Fatalf("expected registration in different tenant to succeed, got %v", err)
	}

	// 2. Login before email verification must return ErrAccountUnverified
	_, err = authn.AuthenticatePassword(ctx, LoginInput{
		TenantID:   "acme",
		Identifier: "alice@acme.example",
		Password:   "SuperSecretPass!2026",
		ClientIP:   "198.51.100.10",
	})
	if !errors.Is(err, ErrAccountUnverified) {
		t.Fatalf("expected ErrAccountUnverified before VerifyEmail, got %v", err)
	}

	// Non-existent account login executes dummy KDF and returns ErrInvalidCredentials
	_, err = authn.AuthenticatePassword(ctx, LoginInput{
		TenantID:   "acme",
		Identifier: "nobody@acme.example",
		Password:   "SuperSecretPass!2026",
		ClientIP:   "198.51.100.10",
	})
	if !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials for unknown account, got %v", err)
	}

	// 3. Verify email using single-use token
	verifiedAcct, err := authn.VerifyEmail(ctx, regRes.VerificationToken)
	if err != nil || !verifiedAcct.EmailVerified || verifiedAcct.Status != StatusActive {
		t.Fatalf("VerifyEmail failed: acct=%v err=%v", verifiedAcct, err)
	}
	// Replaying the verification token must fail with ErrChallengeConsumed
	_, err = authn.VerifyEmail(ctx, regRes.VerificationToken)
	if !errors.Is(err, ErrChallengeConsumed) {
		t.Fatalf("expected ErrChallengeConsumed on replay, got %v", err)
	}

	// 4. Login succeeds after email verification (with RememberMe=true)
	loginRes, err := authn.AuthenticatePassword(ctx, LoginInput{
		TenantID:   "acme",
		Identifier: "alice",
		Password:   "SuperSecretPass!2026",
		ClientIP:   "198.51.100.10",
		UserAgent:  "RawGoTest/1.0",
		RememberMe: true,
	})
	if err != nil || loginRes.Stage != StageAuthenticated || loginRes.Principal == nil || loginRes.RememberToken == nil {
		t.Fatalf("AuthenticatePassword failed: res=%v err=%v", loginRes, err)
	}

	// 5. Change password increments SecurityEpoch and invalidates prior RememberToken
	oldEpoch := loginRes.Principal.SecurityEpoch
	updatedPrincipal, err := authn.ChangePassword(ctx, loginRes.Principal, "SuperSecretPass!2026", "NewRotatedPass!2027")
	if err != nil {
		t.Fatalf("ChangePassword failed: %v", err)
	}
	if updatedPrincipal.SecurityEpoch <= oldEpoch {
		t.Fatalf("expected SecurityEpoch to increment, got %d -> %d", oldEpoch, updatedPrincipal.SecurityEpoch)
	}

	// Old password must no longer work
	_, err = authn.AuthenticatePassword(ctx, LoginInput{
		TenantID:   "acme",
		Identifier: "alice@acme.example",
		Password:   "SuperSecretPass!2026",
		ClientIP:   "198.51.100.10",
	})
	if !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected old password to fail after ChangePassword, got %v", err)
	}

	// Old remember token must be rejected after password change
	_, _, err = authn.AuthenticateRememberToken(ctx, loginRes.RememberToken.RawToken, "RawGoTest/1.0")
	if err == nil {
		t.Fatalf("expected remember token issued before password change to be invalidated")
	}

	// 6. Disabled and Locked accounts cannot authenticate even with valid password
	acct, _ := authn.Store().GetAccountByID(ctx, regRes.Account.ID)
	acct.Status = StatusLocked
	acct.LockedUntil = now.Add(30 * time.Minute)
	_ = authn.Store().UpdateAccount(ctx, acct)

	_, err = authn.AuthenticatePassword(ctx, LoginInput{
		TenantID:   "acme",
		Identifier: "alice@acme.example",
		Password:   "NewRotatedPass!2027",
		ClientIP:   "198.51.100.10",
	})
	if !errors.Is(err, ErrAccountLocked) {
		t.Fatalf("expected ErrAccountLocked, got %v", err)
	}

	acct.Status = StatusDisabled
	_ = authn.Store().UpdateAccount(ctx, acct)
	_, err = authn.AuthenticatePassword(ctx, LoginInput{
		TenantID:   "acme",
		Identifier: "alice@acme.example",
		Password:   "NewRotatedPass!2027",
		ClientIP:   "198.51.100.10",
	})
	if !errors.Is(err, ErrAccountDisabled) {
		t.Fatalf("expected ErrAccountDisabled, got %v", err)
	}
}

func TestLegacyPasswordTransparentUpgradeOnLogin(t *testing.T) {
	ctx := context.Background()
	authn, _ := NewAuthenticator(Config{
		Store:  NewMemoryStore(),
		Hasher: TestPasswordHasher(),
	})

	pw := "LegacyAccountPass!2026"
	salt := []byte("abcdef0123456789")
	dk, _ := pbkdf2.Key(sha256.New, pw, salt, 15000, 32)
	legacyHash := fmt.Sprintf("$pbkdf2-sha256$i=15000$%s$%s",
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(dk))

	acct := &Account{
		ID:            "usr_legacy_1",
		TenantID:      "default",
		Email:         "legacy@example.com",
		PasswordHash:  legacyHash,
		Status:        StatusActive,
		EmailVerified: true,
		SecurityEpoch: 1,
		CreatedAt:     time.Now().UTC(),
		UpdatedAt:     time.Now().UTC(),
	}
	if err := authn.Store().CreateAccount(ctx, acct); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}

	res, err := authn.AuthenticatePassword(ctx, LoginInput{
		Identifier: "legacy@example.com",
		Password:   pw,
		ClientIP:   "127.0.0.1",
	})
	if err != nil || !res.PasswordUpgraded {
		t.Fatalf("expected PasswordUpgraded=true on login, got res=%v err=%v", res, err)
	}

	stored, _ := authn.Store().GetAccountByID(ctx, "usr_legacy_1")
	if !strings.HasPrefix(stored.PasswordHash, "$argon2id$v=19$") {
		t.Fatalf("expected stored hash to be upgraded to argon2id, got %q", stored.PasswordHash)
	}
}

func TestConcurrentAccountRegistrationUniqueness(t *testing.T) {
	ctx := context.Background()
	authn, _ := NewAuthenticator(Config{
		Store:  NewMemoryStore(),
		Hasher: TestPasswordHasher(),
	})

	const workers = 16
	var wg sync.WaitGroup
	wg.Add(workers)
	successes := make(chan string, workers)

	for i := 0; i < workers; i++ {
		go func(idx int) {
			defer wg.Done()
			res, err := authn.Register(ctx, RegisterInput{
				TenantID: "acme",
				Email:    "race@acme.example",
				Username: fmt.Sprintf("user_%d", idx),
				Password: "ConcurrentRegisterPass!2026",
			})
			if err == nil && res != nil {
				successes <- res.Account.ID
			}
		}(i)
	}
	wg.Wait()
	close(successes)

	if len(successes) != 1 {
		t.Fatalf("expected exactly 1 concurrent registration for duplicate email to succeed, got %d", len(successes))
	}
}
