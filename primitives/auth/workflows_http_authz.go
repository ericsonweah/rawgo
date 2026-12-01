package auth

import (
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// AuthStage represents the stage reached after an authentication step.
type AuthStage string

const (
	// StageAuthenticated indicates authentication is complete and a Principal has been issued.
	StageAuthenticated AuthStage = "authenticated"
	// StageMFARequired indicates primary authentication succeeded, but a second factor
	// must be verified using MFAPendingTicket before a Principal is granted.
	StageMFARequired AuthStage = "mfa_required"
)

// Config configures an Authenticator instance.
type Config struct {
	Store                    Store
	Hasher                   *PasswordHasher
	Throttler                *LoginThrottler
	Deliverer                ChallengeDeliverer
	TOTP                     TOTPConfig
	EncryptionKey            []byte
	RequireEmailVerification bool
	EmailVerificationTTL     time.Duration
	PasswordResetTTL         time.Duration
	MagicLinkTTL             time.Duration
	MFAPendingTTL            time.Duration
	RememberTokenTTL         time.Duration
	StepUpWindow             time.Duration
	AllowedRedirectHosts     []string
	WebAuthn                 WebAuthnConfig
	OAuth2Providers          []OAuth2ProviderConfig
	Clock                    func() time.Time
}

// DefaultConfig returns production-safe defaults for Authenticator.
func DefaultConfig() Config {
	return Config{
		Store:                NewMemoryStore(),
		Hasher:               DefaultPasswordHasher(),
		Throttler:            NewLoginThrottler(DefaultThrottleConfig()),
		TOTP:                 DefaultTOTPConfig(),
		EmailVerificationTTL: 24 * time.Hour,
		PasswordResetTTL:     30 * time.Minute,
		MagicLinkTTL:         15 * time.Minute,
		MFAPendingTTL:        5 * time.Minute,
		RememberTokenTTL:     30 * 24 * time.Hour,
		StepUpWindow:         10 * time.Minute,
		Clock:                func() time.Time { return time.Now().UTC() },
	}
}

// Authenticator coordinates account registration, password login, MFA enrollment/verification,
// single-use challenges, password resets, API keys, persistent remember-me sessions, WebAuthn passkeys,
// OAuth2/OIDC SSO, and step-up checks.
type Authenticator struct {
	cfg            Config
	cipher         *SecretCipher
	oauthMu        sync.RWMutex
	oauthProviders map[string]OAuth2ProviderConfig
}

// NewAuthenticator validates cfg and constructs an Authenticator.
func NewAuthenticator(cfg Config) (*Authenticator, error) {
	if cfg.Store == nil {
		cfg.Store = NewMemoryStore()
	}
	if cfg.Hasher == nil {
		cfg.Hasher = DefaultPasswordHasher()
	}
	if cfg.Throttler == nil {
		cfg.Throttler = NewLoginThrottler(DefaultThrottleConfig())
	}
	if cfg.TOTP.Issuer == "" {
		cfg.TOTP = DefaultTOTPConfig()
	}
	if cfg.EmailVerificationTTL <= 0 {
		cfg.EmailVerificationTTL = 24 * time.Hour
	}
	if cfg.PasswordResetTTL <= 0 {
		cfg.PasswordResetTTL = 30 * time.Minute
	}
	if cfg.MagicLinkTTL <= 0 {
		cfg.MagicLinkTTL = 15 * time.Minute
	}
	if cfg.MFAPendingTTL <= 0 {
		cfg.MFAPendingTTL = 5 * time.Minute
	}
	if cfg.RememberTokenTTL <= 0 {
		cfg.RememberTokenTTL = 30 * 24 * time.Hour
	}
	if cfg.StepUpWindow <= 0 {
		cfg.StepUpWindow = 10 * time.Minute
	}
	if cfg.WebAuthn.ChallengeTTL <= 0 {
		cfg.WebAuthn.ChallengeTTL = 5 * time.Minute
	}
	if cfg.WebAuthn.DefaultUserVerification == "" {
		cfg.WebAuthn.DefaultUserVerification = "preferred"
	}
	if cfg.WebAuthn.RPDisplayName == "" {
		cfg.WebAuthn.RPDisplayName = "RawGo Application"
	}
	if cfg.Clock == nil {
		cfg.Clock = func() time.Time { return time.Now().UTC() }
	}
	sc, err := NewSecretCipher(cfg.EncryptionKey)
	if err != nil {
		return nil, err
	}
	authn := &Authenticator{
		cfg:            cfg,
		cipher:         sc,
		oauthProviders: make(map[string]OAuth2ProviderConfig, len(cfg.OAuth2Providers)),
	}
	for _, p := range cfg.OAuth2Providers {
		if err := authn.RegisterOAuth2Provider(p); err != nil {
			return nil, err
		}
	}
	return authn, nil
}

// Store returns the backing Store.
func (a *Authenticator) Store() Store {
	return a.cfg.Store
}

// Hasher returns the configured PasswordHasher.
func (a *Authenticator) Hasher() *PasswordHasher {
	return a.cfg.Hasher
}

// Throttler returns the configured LoginThrottler.
func (a *Authenticator) Throttler() *LoginThrottler {
	return a.cfg.Throttler
}

func (a *Authenticator) now() time.Time {
	return a.cfg.Clock().UTC()
}

// RegisterInput holds parameters for registering a new Account.
type RegisterInput struct {
	ID          string
	TenantID    string
	Email       string
	Username    string
	DisplayName string
	Password    string
	Roles       []string
	Permissions []string
	Attributes  map[string]string
	AutoVerify  bool
}

// RegisterResult holds the newly registered Account and any issued verification token.
type RegisterResult struct {
	Account           *Account
	VerificationToken string
}

// String redacts VerificationToken.
func (r RegisterResult) String() string {
	id := ""
	if r.Account != nil {
		id = r.Account.ID
	}
	return fmt.Sprintf("RegisterResult{AccountID:%q, VerificationToken:\"[REDACTED]\"}", id)
}

// GoString redacts VerificationToken.
func (r RegisterResult) GoString() string {
	return r.String()
}

// Register validates credentials, hashes the password, creates the Account, and optionally
// issues an email verification challenge.
func (a *Authenticator) Register(ctx context.Context, in RegisterInput) (*RegisterResult, error) {
	email := NormalizeEmail(in.Email)
	username := NormalizeUsername(in.Username)
	if email == "" && username == "" {
		return nil, ErrInvalidCredentials
	}
	pwHash, err := a.cfg.Hasher.HashContext(ctx, in.Password)
	if err != nil {
		return nil, err
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id, err = randomHexID(16)
		if err != nil {
			return nil, err
		}
	}
	now := a.now()
	verified := in.AutoVerify || !a.cfg.RequireEmailVerification
	status := StatusActive
	var verifiedAt time.Time
	if verified {
		verifiedAt = now
	} else {
		status = StatusUnverified
	}

	acct := &Account{
		ID:                id,
		TenantID:          NormalizeTenant(in.TenantID),
		Email:             email,
		Username:          username,
		DisplayName:       strings.TrimSpace(in.DisplayName),
		PasswordHash:      pwHash,
		PasswordChangedAt: now,
		SecurityEpoch:     1,
		Status:            status,
		EmailVerified:     verified,
		EmailVerifiedAt:   verifiedAt,
		Roles:             slices.Clone(in.Roles),
		Permissions:       slices.Clone(in.Permissions),
		Attributes:        in.Attributes,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := a.cfg.Store.CreateAccount(ctx, acct); err != nil {
		if errors.Is(err, ErrAccountAlreadyExists) || errors.Is(err, ErrInvalidCredentials) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}

	res := &RegisterResult{Account: acct.Clone()}
	if !verified && email != "" {
		tok, err := a.issueChallenge(ctx, PurposeEmailVerification, acct.ID, acct.TenantID, email, a.cfg.EmailVerificationTTL, nil)
		if err != nil {
			return nil, err
		}
		res.VerificationToken = tok
	}
	return res, nil
}

// LoginInput holds parameters for primary password authentication.
type LoginInput struct {
	TenantID   string
	Identifier string
	Password   string
	ClientIP   string
	UserAgent  string
	RememberMe bool
}

// LoginResult describes the outcome of a login or MFA completion step.
type LoginResult struct {
	Stage            AuthStage
	Principal        *Principal
	Account          *Account
	MFAPendingTicket string
	RememberToken    *IssuedRememberToken
	PasswordUpgraded bool
	PasskeyPRF       *WebAuthnPRFResult
}

// String redacts MFAPendingTicket and RememberToken.
func (r LoginResult) String() string {
	return fmt.Sprintf("LoginResult{Stage:%q, Principal:%v, PasswordUpgraded:%t}", r.Stage, r.Principal, r.PasswordUpgraded)
}

// GoString redacts MFAPendingTicket and RememberToken.
func (r LoginResult) GoString() string {
	return r.String()
}

// AuthenticatePassword performs timing-hardened, rate-limited password authentication.
// If the account has MFA enabled, it returns StageMFARequired with a single-use MFAPendingTicket
// and a nil Principal so pre-MFA state cannot be mistaken for full authentication.
func (a *Authenticator) AuthenticatePassword(ctx context.Context, in LoginInput) (*LoginResult, error) {
	now := a.now()
	tenantID := NormalizeTenant(in.TenantID)
	ident := strings.TrimSpace(in.Identifier)
	if ident == "" {
		return nil, ErrInvalidCredentials
	}

	if _, err := a.cfg.Throttler.Check(in.ClientIP, tenantID+":"+ident, now); err != nil {
		return nil, err
	}

	var acct *Account
	var lookupErr error
	if strings.Contains(ident, "@") {
		acct, lookupErr = a.cfg.Store.GetAccountByEmail(ctx, tenantID, ident)
	} else {
		acct, lookupErr = a.cfg.Store.GetAccountByUsername(ctx, tenantID, ident)
		if errors.Is(lookupErr, ErrAccountNotFound) {
			acct, lookupErr = a.cfg.Store.GetAccountByEmail(ctx, tenantID, ident)
		}
	}
	if lookupErr != nil && !errors.Is(lookupErr, ErrAccountNotFound) {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, lookupErr)
	}

	accountFound := acct != nil && acct.PasswordHash != ""
	encodedHash := ""
	if accountFound {
		encodedHash = acct.PasswordHash
	}

	matched, needsRehash, verifyErr := a.cfg.Hasher.VerifyOrDummy(ctx, in.Password, encodedHash, accountFound)
	if verifyErr != nil {
		if errors.Is(verifyErr, ErrConcurrencyLimit) || errors.Is(verifyErr, context.Canceled) || errors.Is(verifyErr, context.DeadlineExceeded) {
			return nil, verifyErr
		}
		_, _ = a.cfg.Throttler.RecordFailure(in.ClientIP, tenantID+":"+ident, now)
		return nil, ErrInvalidCredentials
	}
	if !accountFound || !matched {
		if _, throttleErr := a.cfg.Throttler.RecordFailure(in.ClientIP, tenantID+":"+ident, now); throttleErr != nil {
			return nil, throttleErr
		}
		return nil, ErrInvalidCredentials
	}

	// Password matched; check account status after KDF verification so status cannot be probed without knowing the password.
	if err := checkAccountEligibility(acct, now, a.cfg.RequireEmailVerification); err != nil {
		return nil, err
	}

	a.cfg.Throttler.RecordSuccess(in.ClientIP, tenantID+":"+ident)

	upgraded := false
	if needsRehash {
		if newHash, err := a.cfg.Hasher.HashContext(ctx, in.Password); err == nil && newHash != "" {
			acct.PasswordHash = newHash
			acct.UpdatedAt = now
			_ = a.cfg.Store.UpdateAccount(ctx, acct)
			upgraded = true
		}
	}

	if acct.MFAEnabled {
		meta := map[string]string{
			"remember": fmt.Sprintf("%t", in.RememberMe),
		}
		if upgraded {
			meta["pw_upgraded"] = "true"
		}
		ticket, err := a.issueChallenge(ctx, PurposeMFAPending, acct.ID, acct.TenantID, acct.Email, a.cfg.MFAPendingTTL, meta)
		if err != nil {
			return nil, err
		}
		return &LoginResult{
			Stage:            StageMFARequired,
			Principal:        nil,
			Account:          acct.Clone(),
			MFAPendingTicket: ticket,
			PasswordUpgraded: upgraded,
		}, nil
	}

	acct.LastLoginAt = now
	acct.UpdatedAt = now
	_ = a.cfg.Store.UpdateAccount(ctx, acct)

	p := PrincipalFromAccount(acct, MethodPassword, AssuranceAAL1, now)
	res := &LoginResult{
		Stage:            StageAuthenticated,
		Principal:        p,
		Account:          acct.Clone(),
		PasswordUpgraded: upgraded,
	}
	if in.RememberMe {
		rt, err := a.IssueRememberToken(ctx, acct, in.UserAgent)
		if err != nil {
			return nil, err
		}
		res.RememberToken = rt
	}
	return res, nil
}

func checkAccountEligibility(acct *Account, now time.Time, requireVerified bool) error {
	if acct == nil {
		return ErrAccountNotFound
	}
	switch acct.Status {
	case StatusDisabled:
		return ErrAccountDisabled
	case StatusLocked:
		if acct.LockedUntil.IsZero() || now.Before(acct.LockedUntil) {
			return ErrAccountLocked
		}
	case StatusUnverified:
		return ErrAccountUnverified
	}
	if !acct.LockedUntil.IsZero() && now.Before(acct.LockedUntil) {
		return ErrAccountLocked
	}
	if requireVerified && !acct.EmailVerified {
		return ErrAccountUnverified
	}
	return nil
}

// BeginMFAEnrollment generates a new TOTP secret and stores it encrypted as a pending enrollment
// without enabling MFA on the account until ConfirmMFAEnrollment succeeds.
func (a *Authenticator) BeginMFAEnrollment(ctx context.Context, accountID string) (*MFAEnrollmentTicket, error) {
	acct, err := a.cfg.Store.GetAccountByID(ctx, accountID)
	if err != nil {
		if errors.Is(err, ErrAccountNotFound) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if acct.MFAEnabled {
		return nil, ErrMFAAlreadyEnabled
	}
	secret, err := GenerateTOTPSecret()
	if err != nil {
		return nil, err
	}
	ct, err := a.cipher.Encrypt([]byte(secret), acct.ID)
	if err != nil {
		return nil, err
	}
	acct.MFAPendingCiphertext = ct
	acct.UpdatedAt = a.now()
	if err := a.cfg.Store.UpdateAccount(ctx, acct); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	label := acct.Email
	if label == "" {
		label = acct.Username
	}
	uri := FormatOTPAuthURI(a.cfg.TOTP.Issuer, label, secret, a.cfg.TOTP.Digits, a.cfg.TOTP.Period)
	return &MFAEnrollmentTicket{
		AccountID:   acct.ID,
		Issuer:      a.cfg.TOTP.Issuer,
		AccountName: label,
		Secret:      secret,
		OTPAuthURI:  uri,
		Digits:      a.cfg.TOTP.Digits,
		Period:      a.cfg.TOTP.Period,
	}, nil
}

// ConfirmMFAEnrollment verifies a TOTP code against the pending secret, promotes the secret
// to active MFA, increments SecurityEpoch, and returns single-use recovery codes.
func (a *Authenticator) ConfirmMFAEnrollment(ctx context.Context, accountID, code string) ([]string, error) {
	acct, err := a.cfg.Store.GetAccountByID(ctx, accountID)
	if err != nil {
		if errors.Is(err, ErrAccountNotFound) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if acct.MFAPendingCiphertext == "" {
		return nil, ErrInvalidMFACode
	}
	rawSecret, err := a.cipher.Decrypt(acct.MFAPendingCiphertext, acct.ID)
	if err != nil {
		return nil, ErrInvalidMFACode
	}
	defer zeroSlice(rawSecret)

	now := a.now()
	ok, matchedStep := VerifyTOTPCode(string(rawSecret), code, now, a.cfg.TOTP.Period, a.cfg.TOTP.SkewSteps, a.cfg.TOTP.Digits)
	if !ok {
		return nil, ErrInvalidMFACode
	}

	plainCodes, hashes, err := GenerateRecoveryCodes(a.cfg.TOTP.RecoveryCodeCount)
	if err != nil {
		return nil, err
	}

	acct.MFASecretCiphertext = acct.MFAPendingCiphertext
	acct.MFAPendingCiphertext = ""
	acct.MFAEnabled = true
	acct.MFARecoveryHashes = hashes
	acct.MFALastUsedStep = matchedStep
	acct.SecurityEpoch++
	acct.UpdatedAt = now
	if err := a.cfg.Store.UpdateAccount(ctx, acct); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return plainCodes, nil
}

// RegenerateRecoveryCodes atomically replaces all single-use MFA recovery codes on accountID,
// immediately invalidating any previously issued recovery codes and returning the new plaintext codes once.
func (a *Authenticator) RegenerateRecoveryCodes(ctx context.Context, accountID string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	acct, err := a.cfg.Store.GetAccountByID(ctx, strings.TrimSpace(accountID))
	if err != nil {
		if errors.Is(err, ErrAccountNotFound) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	now := a.now()
	if err := checkAccountEligibility(acct, now, a.cfg.RequireEmailVerification); err != nil {
		return nil, err
	}
	if !acct.MFAEnabled || acct.MFASecretCiphertext == "" {
		return nil, ErrMFANotEnabled
	}

	plainCodes, hashes, err := GenerateRecoveryCodes(a.cfg.TOTP.RecoveryCodeCount)
	if err != nil {
		return nil, err
	}

	if rcs, ok := a.cfg.Store.(RecoveryCodeStore); ok {
		if err := rcs.ReplaceRecoveryCodes(ctx, acct.ID, hashes, now); err != nil {
			if errors.Is(err, ErrAccountNotFound) {
				return nil, err
			}
			return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		return plainCodes, nil
	}

	acct.MFARecoveryHashes = hashes
	acct.UpdatedAt = now
	if err := a.cfg.Store.UpdateAccount(ctx, acct); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return plainCodes, nil
}

// VerifyMFALogin completes a two-step login using the MFAPendingTicket and either a valid
// TOTP code or an unused recovery code, returning an AAL2 Principal.
func (a *Authenticator) VerifyMFALogin(ctx context.Context, mfaPendingTicket, code, clientIP, userAgent string, rememberMe bool) (*LoginResult, error) {
	now := a.now()
	ticketHash := sha256Hex("challenge:" + strings.TrimSpace(mfaPendingTicket))
	if _, err := a.cfg.Throttler.Check(clientIP, "mfa:"+ticketHash[:16], now); err != nil {
		return nil, err
	}

	rec, err := a.cfg.Store.ConsumeChallenge(ctx, PurposeMFAPending, ticketHash, now)
	if err != nil {
		_, _ = a.cfg.Throttler.RecordFailure(clientIP, "mfa:"+ticketHash[:16], now)
		return nil, err
	}

	acct, err := a.cfg.Store.GetAccountByID(ctx, rec.AccountID)
	if err != nil {
		return nil, err
	}
	if err := checkAccountEligibility(acct, now, a.cfg.RequireEmailVerification); err != nil {
		return nil, err
	}
	if !acct.MFAEnabled || acct.MFASecretCiphertext == "" {
		return nil, ErrMFANotEnabled
	}

	if err := a.verifyAccountMFAFactor(ctx, acct, code, now); err != nil {
		_, _ = a.cfg.Throttler.RecordFailure(clientIP, "mfa:"+acct.ID, now)
		return nil, err
	}
	a.cfg.Throttler.RecordSuccess(clientIP, "mfa:"+acct.ID)

	acct, err = a.cfg.Store.GetAccountByID(ctx, rec.AccountID)
	if err != nil {
		return nil, err
	}
	acct.LastLoginAt = now
	acct.UpdatedAt = now
	_ = a.cfg.Store.UpdateAccount(ctx, acct)

	p := PrincipalFromAccount(acct, MethodMFA, AssuranceAAL2, now)
	wantRemember := rememberMe || (rec.Metadata != nil && rec.Metadata["remember"] == "true")
	res := &LoginResult{
		Stage:            StageAuthenticated,
		Principal:        p,
		Account:          acct.Clone(),
		PasswordUpgraded: rec.Metadata != nil && rec.Metadata["pw_upgraded"] == "true",
	}
	if wantRemember {
		rt, err := a.IssueRememberToken(ctx, acct, userAgent)
		if err != nil {
			return nil, err
		}
		res.RememberToken = rt
	}
	return res, nil
}

func (a *Authenticator) verifyAccountMFAFactor(ctx context.Context, acct *Account, code string, now time.Time) error {
	trimmed := strings.TrimSpace(code)
	if trimmed == "" {
		return ErrInvalidMFACode
	}
	rawSecret, err := a.cipher.Decrypt(acct.MFASecretCiphertext, acct.ID)
	if err != nil {
		return ErrInvalidMFACode
	}
	defer zeroSlice(rawSecret)

	// Try TOTP first if code length matches Digits.
	if len(trimmed) == a.cfg.TOTP.Digits {
		ok, step := VerifyTOTPCode(string(rawSecret), trimmed, now, a.cfg.TOTP.Period, a.cfg.TOTP.SkewSteps, a.cfg.TOTP.Digits)
		if ok {
			committed, err := a.cfg.Store.CompareAndSetMFAStep(ctx, acct.ID, step, "")
			if err != nil {
				return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
			}
			if !committed {
				return ErrInvalidMFACode
			}
			return nil
		}
	}

	// Otherwise try single-use recovery code consumption.
	recHash := HashRecoveryCode(trimmed)
	committed, err := a.cfg.Store.CompareAndSetMFAStep(ctx, acct.ID, 0, recHash)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if !committed {
		return ErrInvalidMFACode
	}
	return nil
}

// StepUpWithPassword verifies the Principal's password to refresh StepUpAt for sensitive operations.
func (a *Authenticator) StepUpWithPassword(ctx context.Context, p *Principal, password string) (*Principal, error) {
	if p == nil || p.AccountID == "" {
		return nil, ErrUnauthenticated
	}
	acct, err := a.cfg.Store.GetAccountByID(ctx, p.AccountID)
	if err != nil {
		return nil, err
	}
	now := a.now()
	if err := checkAccountEligibility(acct, now, a.cfg.RequireEmailVerification); err != nil {
		return nil, err
	}
	matched, _, err := a.cfg.Hasher.VerifyContext(ctx, password, acct.PasswordHash)
	if err != nil || !matched {
		return nil, ErrInvalidCredentials
	}
	updated := p.Clone()
	updated.StepUpAt = now
	return updated, nil
}

// StepUpWithMFA verifies a TOTP or recovery code for an authenticated Principal,
// elevating Assurance to AssuranceAAL2 and refreshing StepUpAt.
func (a *Authenticator) StepUpWithMFA(ctx context.Context, p *Principal, code string) (*Principal, error) {
	if p == nil || p.AccountID == "" {
		return nil, ErrUnauthenticated
	}
	acct, err := a.cfg.Store.GetAccountByID(ctx, p.AccountID)
	if err != nil {
		return nil, err
	}
	now := a.now()
	if err := checkAccountEligibility(acct, now, a.cfg.RequireEmailVerification); err != nil {
		return nil, err
	}
	if !acct.MFAEnabled {
		return nil, ErrMFANotEnabled
	}
	if err := a.verifyAccountMFAFactor(ctx, acct, code, now); err != nil {
		return nil, err
	}
	updated := p.Clone()
	updated.Assurance = AssuranceAAL2
	updated.StepUpAt = now
	return updated, nil
}

// DisableMFA disables MFA on the Principal's account after verifying recent step-up
// authentication and an active MFA code (or recovery code).
func (a *Authenticator) DisableMFA(ctx context.Context, p *Principal, mfaCode string) error {
	if p == nil || p.AccountID == "" {
		return ErrUnauthenticated
	}
	now := a.now()
	if !p.RecentAuthWithin(a.cfg.StepUpWindow, now) {
		return ErrRecentAuthRequired
	}
	acct, err := a.cfg.Store.GetAccountByID(ctx, p.AccountID)
	if err != nil {
		return err
	}
	if !acct.MFAEnabled {
		return ErrMFANotEnabled
	}
	if err := a.verifyAccountMFAFactor(ctx, acct, mfaCode, now); err != nil {
		return err
	}
	acct, err = a.cfg.Store.GetAccountByID(ctx, p.AccountID)
	if err != nil {
		return err
	}
	acct.MFAEnabled = false
	acct.MFASecretCiphertext = ""
	acct.MFAPendingCiphertext = ""
	acct.MFARecoveryHashes = nil
	acct.SecurityEpoch++
	acct.UpdatedAt = now
	if err := a.cfg.Store.UpdateAccount(ctx, acct); err != nil {
		return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	_, _ = a.cfg.Store.DeleteAllAccountRememberSeries(ctx, acct.ID)
	return nil
}

// ReplaceMFA initiates a new MFA secret enrollment on an account that already has MFA enabled,
// requiring recent step-up authentication and a valid current MFA factor.
func (a *Authenticator) ReplaceMFA(ctx context.Context, p *Principal, currentMFACode string) (*MFAEnrollmentTicket, error) {
	if p == nil || p.AccountID == "" {
		return nil, ErrUnauthenticated
	}
	now := a.now()
	if !p.RecentAuthWithin(a.cfg.StepUpWindow, now) {
		return nil, ErrRecentAuthRequired
	}
	acct, err := a.cfg.Store.GetAccountByID(ctx, p.AccountID)
	if err != nil {
		return nil, err
	}
	if !acct.MFAEnabled {
		return nil, ErrMFANotEnabled
	}
	if err := a.verifyAccountMFAFactor(ctx, acct, currentMFACode, now); err != nil {
		return nil, err
	}
	secret, err := GenerateTOTPSecret()
	if err != nil {
		return nil, err
	}
	ct, err := a.cipher.Encrypt([]byte(secret), acct.ID)
	if err != nil {
		return nil, err
	}
	acct, err = a.cfg.Store.GetAccountByID(ctx, p.AccountID)
	if err != nil {
		return nil, err
	}
	acct.MFAPendingCiphertext = ct
	acct.UpdatedAt = now
	if err := a.cfg.Store.UpdateAccount(ctx, acct); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	label := acct.Email
	if label == "" {
		label = acct.Username
	}
	uri := FormatOTPAuthURI(a.cfg.TOTP.Issuer, label, secret, a.cfg.TOTP.Digits, a.cfg.TOTP.Period)
	return &MFAEnrollmentTicket{
		AccountID:   acct.ID,
		Issuer:      a.cfg.TOTP.Issuer,
		AccountName: label,
		Secret:      secret,
		OTPAuthURI:  uri,
		Digits:      a.cfg.TOTP.Digits,
		Period:      a.cfg.TOTP.Period,
	}, nil
}

// ChangePassword verifies currentPassword, enforces PasswordPolicy on newPassword, updates
// the stored hash, increments SecurityEpoch (invalidating older sessions/remember tokens),
// and returns an updated Principal for the active session.
func (a *Authenticator) ChangePassword(ctx context.Context, p *Principal, currentPassword, newPassword string) (*Principal, error) {
	if p == nil || p.AccountID == "" {
		return nil, ErrUnauthenticated
	}
	acct, err := a.cfg.Store.GetAccountByID(ctx, p.AccountID)
	if err != nil {
		return nil, err
	}
	now := a.now()
	if err := checkAccountEligibility(acct, now, a.cfg.RequireEmailVerification); err != nil {
		return nil, err
	}
	matched, _, err := a.cfg.Hasher.VerifyContext(ctx, currentPassword, acct.PasswordHash)
	if err != nil || !matched {
		return nil, ErrInvalidCredentials
	}
	newHash, err := a.cfg.Hasher.HashContext(ctx, newPassword)
	if err != nil {
		return nil, err
	}
	acct.PasswordHash = newHash
	acct.PasswordChangedAt = now
	acct.SecurityEpoch++
	acct.UpdatedAt = now
	if err := a.cfg.Store.UpdateAccount(ctx, acct); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	_ = a.cfg.Store.RevokeAccountChallenges(ctx, acct.ID, PurposePasswordReset)
	_, _ = a.cfg.Store.DeleteAllAccountRememberSeries(ctx, acct.ID)

	updated := p.Clone()
	updated.SecurityEpoch = acct.SecurityEpoch
	updated.StepUpAt = now
	return updated, nil
}

func (a *Authenticator) issueChallenge(ctx context.Context, purpose ChallengePurpose, accountID, tenantID, target string, ttl time.Duration, meta map[string]string) (string, error) {
	rawToken, err := randomBase64URL(32)
	if err != nil {
		return "", err
	}
	id, err := randomHexID(12)
	if err != nil {
		return "", err
	}
	now := a.now()
	rec := &ChallengeRecord{
		ID:        id,
		TokenHash: sha256Hex("challenge:" + rawToken),
		Purpose:   purpose,
		AccountID: accountID,
		TenantID:  NormalizeTenant(tenantID),
		Target:    target,
		Metadata:  meta,
		CreatedAt: now,
		ExpiresAt: now.Add(ttl),
	}
	if err := a.cfg.Store.SaveChallenge(ctx, rec); err != nil {
		return "", fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if a.cfg.Deliverer != nil && purpose != PurposeMFAPending && purpose != PurposeOIDCState {
		n := ChallengeNotification{
			ID:        id,
			Purpose:   purpose,
			AccountID: accountID,
			TenantID:  rec.TenantID,
			Target:    target,
			RawToken:  rawToken,
			ExpiresAt: rec.ExpiresAt,
			Metadata:  meta,
		}
		if err := a.cfg.Deliverer.DeliverChallenge(ctx, n); err != nil {
			return "", fmt.Errorf("%w: %v", ErrDeliveryFailed, err)
		}
	}
	return rawToken, nil
}

// RequestPasswordReset initiates a password reset challenge in an enumeration-safe manner.
// If the email does not match an active account, it returns ("", nil) without disclosing non-existence.
func (a *Authenticator) RequestPasswordReset(ctx context.Context, tenantID, email string) (string, error) {
	normEmail := NormalizeEmail(email)
	if normEmail == "" {
		return "", nil
	}
	acct, err := a.cfg.Store.GetAccountByEmail(ctx, NormalizeTenant(tenantID), normEmail)
	if err != nil {
		if errors.Is(err, ErrAccountNotFound) {
			return "", nil
		}
		return "", fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if acct.Status == StatusDisabled {
		return "", nil
	}
	_ = a.cfg.Store.RevokeAccountChallenges(ctx, acct.ID, PurposePasswordReset)
	return a.issueChallenge(ctx, PurposePasswordReset, acct.ID, acct.TenantID, acct.Email, a.cfg.PasswordResetTTL, nil)
}

// CompletePasswordReset validates newPassword, atomically consumes the single-use reset token,
// updates the account's password hash, increments SecurityEpoch, and revokes persistent sessions.
func (a *Authenticator) CompletePasswordReset(ctx context.Context, rawToken, newPassword string) (*Account, error) {
	newHash, err := a.cfg.Hasher.HashContext(ctx, newPassword)
	if err != nil {
		return nil, err
	}
	now := a.now()
	tokenHash := sha256Hex("challenge:" + strings.TrimSpace(rawToken))
	rec, err := a.cfg.Store.ConsumeChallenge(ctx, PurposePasswordReset, tokenHash, now)
	if err != nil {
		return nil, err
	}
	acct, err := a.cfg.Store.GetAccountByID(ctx, rec.AccountID)
	if err != nil {
		return nil, err
	}
	if acct.Status == StatusDisabled {
		return nil, ErrAccountDisabled
	}
	acct.PasswordHash = newHash
	acct.PasswordChangedAt = now
	acct.SecurityEpoch++
	if acct.Status == StatusLocked {
		acct.Status = StatusActive
	}
	acct.LockedUntil = time.Time{}
	acct.UpdatedAt = now
	if err := a.cfg.Store.UpdateAccount(ctx, acct); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	_ = a.cfg.Store.RevokeAccountChallenges(ctx, acct.ID, PurposePasswordReset)
	_, _ = a.cfg.Store.DeleteAllAccountRememberSeries(ctx, acct.ID)
	return acct.Clone(), nil
}

// RequestEmailVerification issues a new single-use email verification challenge for accountID.
func (a *Authenticator) RequestEmailVerification(ctx context.Context, accountID string) (string, error) {
	acct, err := a.cfg.Store.GetAccountByID(ctx, accountID)
	if err != nil {
		return "", err
	}
	_ = a.cfg.Store.RevokeAccountChallenges(ctx, acct.ID, PurposeEmailVerification)
	return a.issueChallenge(ctx, PurposeEmailVerification, acct.ID, acct.TenantID, acct.Email, a.cfg.EmailVerificationTTL, nil)
}

// VerifyEmail atomically consumes an email verification challenge and marks the account verified.
func (a *Authenticator) VerifyEmail(ctx context.Context, rawToken string) (*Account, error) {
	now := a.now()
	tokenHash := sha256Hex("challenge:" + strings.TrimSpace(rawToken))
	rec, err := a.cfg.Store.ConsumeChallenge(ctx, PurposeEmailVerification, tokenHash, now)
	if err != nil {
		return nil, err
	}
	acct, err := a.cfg.Store.GetAccountByID(ctx, rec.AccountID)
	if err != nil {
		return nil, err
	}
	acct.EmailVerified = true
	acct.EmailVerifiedAt = now
	if acct.Status == StatusUnverified {
		acct.Status = StatusActive
	}
	acct.UpdatedAt = now
	if err := a.cfg.Store.UpdateAccount(ctx, acct); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return acct.Clone(), nil
}

// RequestMagicLink issues an enumeration-safe single-use passwordless login challenge.
func (a *Authenticator) RequestMagicLink(ctx context.Context, tenantID, email string) (string, error) {
	normEmail := NormalizeEmail(email)
	if normEmail == "" {
		return "", nil
	}
	acct, err := a.cfg.Store.GetAccountByEmail(ctx, NormalizeTenant(tenantID), normEmail)
	if err != nil {
		if errors.Is(err, ErrAccountNotFound) {
			return "", nil
		}
		return "", fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if acct.Status == StatusDisabled {
		return "", nil
	}
	_ = a.cfg.Store.RevokeAccountChallenges(ctx, acct.ID, PurposeMagicLink)
	return a.issueChallenge(ctx, PurposeMagicLink, acct.ID, acct.TenantID, acct.Email, a.cfg.MagicLinkTTL, nil)
}

// VerifyMagicLink consumes a passwordless magic-link challenge. If the account has MFA enabled,
// it transitions to StageMFARequired so a magic link cannot bypass a second factor.
func (a *Authenticator) VerifyMagicLink(ctx context.Context, rawToken, clientIP string) (*LoginResult, error) {
	now := a.now()
	tokenHash := sha256Hex("challenge:" + strings.TrimSpace(rawToken))
	if _, err := a.cfg.Throttler.Check(clientIP, "magic:"+tokenHash[:16], now); err != nil {
		return nil, err
	}
	rec, err := a.cfg.Store.ConsumeChallenge(ctx, PurposeMagicLink, tokenHash, now)
	if err != nil {
		_, _ = a.cfg.Throttler.RecordFailure(clientIP, "magic:"+tokenHash[:16], now)
		return nil, err
	}
	acct, err := a.cfg.Store.GetAccountByID(ctx, rec.AccountID)
	if err != nil {
		return nil, err
	}
	if acct.Status == StatusDisabled {
		return nil, ErrAccountDisabled
	}
	if !acct.LockedUntil.IsZero() && now.Before(acct.LockedUntil) {
		return nil, ErrAccountLocked
	}
	if !acct.EmailVerified {
		acct.EmailVerified = true
		acct.EmailVerifiedAt = now
		if acct.Status == StatusUnverified {
			acct.Status = StatusActive
		}
	}
	if acct.MFAEnabled {
		_ = a.cfg.Store.UpdateAccount(ctx, acct)
		ticket, err := a.issueChallenge(ctx, PurposeMFAPending, acct.ID, acct.TenantID, acct.Email, a.cfg.MFAPendingTTL, nil)
		if err != nil {
			return nil, err
		}
		return &LoginResult{
			Stage:            StageMFARequired,
			Principal:        nil,
			Account:          acct.Clone(),
			MFAPendingTicket: ticket,
		}, nil
	}
	acct.LastLoginAt = now
	acct.UpdatedAt = now
	_ = a.cfg.Store.UpdateAccount(ctx, acct)
	p := PrincipalFromAccount(acct, MethodMagicLink, AssuranceAAL1, now)
	return &LoginResult{
		Stage:     StageAuthenticated,
		Principal: p,
		Account:   acct.Clone(),
	}, nil
}

// IssueAPIKey creates a new scoped opaque API key ("rgo_live_<id>_<secret>") for accountID.
func (a *Authenticator) IssueAPIKey(ctx context.Context, accountID, name string, scopes []string, ttl time.Duration) (*IssuedAPIKey, error) {
	acct, err := a.cfg.Store.GetAccountByID(ctx, accountID)
	if err != nil {
		return nil, err
	}
	now := a.now()
	if err := checkAccountEligibility(acct, now, a.cfg.RequireEmailVerification); err != nil {
		return nil, err
	}
	id, err := randomHexID(8)
	if err != nil {
		return nil, err
	}
	secret, err := randomBase64URL(32)
	if err != nil {
		return nil, err
	}
	rawKey := "rgo_live_" + id + "_" + secret
	var expiresAt time.Time
	if ttl > 0 {
		expiresAt = now.Add(ttl)
	}
	rec := &APIKeyRecord{
		ID:         id,
		Name:       strings.TrimSpace(name),
		Prefix:     "rgo_live_" + id,
		SecretHash: sha256Hex("apikey:" + secret),
		AccountID:  acct.ID,
		TenantID:   acct.TenantID,
		Scopes:     slices.Clone(scopes),
		CreatedAt:  now,
		ExpiresAt:  expiresAt,
	}
	if err := a.cfg.Store.SaveAPIKey(ctx, rec); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return &IssuedAPIKey{
		RawKey: rawKey,
		Record: rec.Clone(),
	}, nil
}

// VerifyAPIKey validates an opaque API key in constant time, verifies the owning account is active,
// and enforces any requiredScopes.
func (a *Authenticator) VerifyAPIKey(ctx context.Context, rawKey string, requiredScopes ...string) (*Principal, *APIKeyRecord, error) {
	id, secret, err := ParseRawAPIKey(rawKey)
	if err != nil {
		return nil, nil, ErrTokenInvalid
	}
	rec, err := a.cfg.Store.GetAPIKeyByID(ctx, id)
	if err != nil {
		if errors.Is(err, ErrTokenInvalid) {
			return nil, nil, ErrTokenInvalid
		}
		return nil, nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	candidateHash := sha256Hex("apikey:" + secret)
	if subtle.ConstantTimeCompare([]byte(rec.SecretHash), []byte(candidateHash)) != 1 {
		return nil, nil, ErrTokenInvalid
	}
	now := a.now()
	if !rec.RevokedAt.IsZero() {
		return nil, nil, ErrTokenRevoked
	}
	if !rec.ExpiresAt.IsZero() && !now.Before(rec.ExpiresAt) {
		return nil, nil, ErrTokenExpired
	}

	acct, err := a.cfg.Store.GetAccountByID(ctx, rec.AccountID)
	if err != nil {
		if errors.Is(err, ErrAccountNotFound) {
			return nil, nil, ErrTokenInvalid
		}
		return nil, nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if err := checkAccountEligibility(acct, now, a.cfg.RequireEmailVerification); err != nil {
		return nil, nil, err
	}

	p := PrincipalFromAccount(acct, MethodAPIKey, AssuranceAPIKey, now)
	p.TokenID = rec.ID
	p.Scopes = slices.Clone(rec.Scopes)

	for _, reqScope := range requiredScopes {
		if reqScope != "" && !p.HasScope(reqScope) {
			return nil, nil, ErrInsufficientScope
		}
	}

	_ = a.cfg.Store.TouchAPIKey(ctx, rec.ID, now)
	rec.LastUsedAt = now
	return p, rec, nil
}

// RotateAPIKey revokes keyID and atomically issues a replacement key with the same account, name, and scopes.
func (a *Authenticator) RotateAPIKey(ctx context.Context, keyID string, ttl time.Duration) (*IssuedAPIKey, error) {
	rec, err := a.cfg.Store.GetAPIKeyByID(ctx, keyID)
	if err != nil {
		return nil, err
	}
	now := a.now()
	if !rec.RevokedAt.IsZero() {
		return nil, ErrTokenRevoked
	}
	if err := a.cfg.Store.RevokeAPIKey(ctx, keyID, now); err != nil {
		return nil, err
	}
	if ttl <= 0 && !rec.ExpiresAt.IsZero() {
		ttl = rec.ExpiresAt.Sub(rec.CreatedAt)
	}
	return a.IssueAPIKey(ctx, rec.AccountID, rec.Name, rec.Scopes, ttl)
}

// RevokeAPIKey immediately revokes keyID.
func (a *Authenticator) RevokeAPIKey(ctx context.Context, keyID string) error {
	return a.cfg.Store.RevokeAPIKey(ctx, keyID, a.now())
}

// IssueRememberToken creates a split selector:validator persistent login token for acct.
func (a *Authenticator) IssueRememberToken(ctx context.Context, acct *Account, userAgent string) (*IssuedRememberToken, error) {
	if acct == nil || acct.ID == "" {
		return nil, ErrInvalidCredentials
	}
	selector, err := randomHexID(12)
	if err != nil {
		return nil, err
	}
	validator, err := randomBase64URL(32)
	if err != nil {
		return nil, err
	}
	now := a.now()
	exp := now.Add(a.cfg.RememberTokenTTL)
	rec := &RememberSeriesRecord{
		Selector:      selector,
		ValidatorHash: sha256Hex("remember:" + validator),
		AccountID:     acct.ID,
		TenantID:      acct.TenantID,
		SecurityEpoch: acct.SecurityEpoch,
		UserAgent:     userAgent,
		CreatedAt:     now,
		ExpiresAt:     exp,
		LastRotatedAt: now,
	}
	if err := a.cfg.Store.SaveRememberSeries(ctx, rec); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return &IssuedRememberToken{
		RawToken:  "rgo_rm_" + selector + "." + validator,
		Selector:  selector,
		ExpiresAt: exp,
	}, nil
}

// AuthenticateRememberToken validates a split selector:validator token, atomically rotates
// the validator to prevent replay, detects token theft (purging all remember series for the account
// if a stale validator is presented), and verifies Account eligibility and SecurityEpoch.
func (a *Authenticator) AuthenticateRememberToken(ctx context.Context, rawToken, userAgent string) (*Principal, *IssuedRememberToken, error) {
	selector, validator, err := ParseRememberToken(rawToken)
	if err != nil {
		return nil, nil, ErrTokenInvalid
	}
	newValidator, err := randomBase64URL(32)
	if err != nil {
		return nil, nil, err
	}
	now := a.now()
	newExp := now.Add(a.cfg.RememberTokenTTL)
	expectedHash := sha256Hex("remember:" + validator)
	newHash := sha256Hex("remember:" + newValidator)

	rec, err := a.cfg.Store.RotateRememberSeries(ctx, selector, expectedHash, newHash, now, newExp)
	if err != nil {
		return nil, nil, err
	}

	acct, err := a.cfg.Store.GetAccountByID(ctx, rec.AccountID)
	if err != nil {
		_ = a.cfg.Store.DeleteRememberSeries(ctx, selector)
		return nil, nil, ErrTokenInvalid
	}
	if err := checkAccountEligibility(acct, now, a.cfg.RequireEmailVerification); err != nil {
		_ = a.cfg.Store.DeleteRememberSeries(ctx, selector)
		return nil, nil, err
	}
	if rec.SecurityEpoch != acct.SecurityEpoch {
		_ = a.cfg.Store.DeleteRememberSeries(ctx, selector)
		return nil, nil, ErrTokenRevoked
	}

	p := PrincipalFromAccount(acct, MethodRememberMe, AssuranceAAL1, now)
	p.StepUpAt = time.Time{} // Remember-me login is never considered fresh step-up authentication.
	rotated := &IssuedRememberToken{
		RawToken:  "rgo_rm_" + selector + "." + newValidator,
		Selector:  selector,
		ExpiresAt: newExp,
	}
	return p, rotated, nil
}

// Logout revokes the active browser session (via SessionBridge if provided) and optionally
// deletes a persistent remember-me token or revokes all sessions globally via SecurityEpoch increment.
func (a *Authenticator) Logout(ctx context.Context, w http.ResponseWriter, r *http.Request, bridge SessionBridge, rememberToken string, allDevices bool) error {
	if rememberToken != "" {
		if sel, _, err := ParseRememberToken(rememberToken); err == nil {
			_ = a.cfg.Store.DeleteRememberSeries(ctx, sel)
		}
	}
	if allDevices {
		if p, ok := PrincipalFromContext(ctx); ok && p.AccountID != "" {
			if acct, err := a.cfg.Store.GetAccountByID(ctx, p.AccountID); err == nil {
				acct.SecurityEpoch++
				acct.UpdatedAt = a.now()
				_ = a.cfg.Store.UpdateAccount(ctx, acct)
				_, _ = a.cfg.Store.DeleteAllAccountRememberSeries(ctx, acct.ID)
			}
		}
	}
	if bridge != nil && w != nil && r != nil {
		return bridge.DestroySession(w, r)
	}
	return nil
}

// ValidateReturnURL validates a post-login or post-logout redirect target to prevent
// Open Redirect and XSS-redirect attacks. By default only single-slash relative paths ("/dashboard")
// are allowed unless the target's host matches allowedHosts.
func ValidateReturnURL(rawURL string, allowedHosts ...string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "/", nil
	}
	// Reject control characters, backslashes, or protocol-relative URLs ("//evil.com").
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] < 0x20 || trimmed[i] == 0x7f || trimmed[i] == '\\' {
			return "", ErrUnsafeRedirect
		}
	}
	if strings.HasPrefix(trimmed, "//") {
		return "", ErrUnsafeRedirect
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", ErrUnsafeRedirect
	}
	if parsed.Scheme == "" && parsed.Host == "" && parsed.Opaque == "" {
		if !strings.HasPrefix(parsed.Path, "/") {
			return "", ErrUnsafeRedirect
		}
		return parsed.RequestURI(), nil
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", ErrUnsafeRedirect
	}
	host := strings.ToLower(parsed.Hostname())
	for _, allowed := range allowedHosts {
		if strings.ToLower(strings.TrimSpace(allowed)) == host && host != "" {
			return parsed.String(), nil
		}
	}
	return "", ErrUnsafeRedirect
}

// SessionBridge decouples rawgo-auth from any specific session implementation.
// It allows standalone applications to use rawgo-auth's built-in SignedCookieSessionBridge
// while MVC applications bridge directly to rawgo-session.
type SessionBridge interface {
	LoadPrincipal(r *http.Request) (*Principal, error)
	EstablishSession(w http.ResponseWriter, r *http.Request, p *Principal) error
	DestroySession(w http.ResponseWriter, r *http.Request) error
}

// SignedCookieSessionBridge is a standalone, zero-dependency SessionBridge that stores
// server-side session records keyed by CSPRNG session IDs and transmits an HMAC-SHA256
// signed session cookie. Calling EstablishSession always generates a fresh session ID
// and deletes any previous session ID on the request (preventing session fixation).
type SignedCookieSessionBridge struct {
	CookieName string
	SecretKey  []byte
	TTL        time.Duration
	Secure     bool
	SameSite   http.SameSite

	mu       sync.RWMutex
	sessions map[string]cookieSessionEntry
}

type cookieSessionEntry struct {
	principal *Principal
	expiresAt time.Time
}

// NewSignedCookieSessionBridge creates a standalone SignedCookieSessionBridge.
func NewSignedCookieSessionBridge(secretKey []byte, ttl time.Duration, secure bool) *SignedCookieSessionBridge {
	if len(secretKey) == 0 {
		secretKey = []byte("rawgo-auth-default-ephemeral-cookie-key")
	}
	if ttl <= 0 {
		ttl = 12 * time.Hour
	}
	cookieName := "rawgo_auth"
	if secure {
		cookieName = "__Host-rawgo_auth"
	}
	return &SignedCookieSessionBridge{
		CookieName: cookieName,
		SecretKey:  slices.Clone(secretKey),
		TTL:        ttl,
		Secure:     secure,
		SameSite:   http.SameSiteLaxMode,
		sessions:   make(map[string]cookieSessionEntry),
	}
}

func (b *SignedCookieSessionBridge) cookieName() string {
	if b.CookieName != "" {
		return b.CookieName
	}
	if b.Secure {
		return "__Host-rawgo_auth"
	}
	return "rawgo_auth"
}

func (b *SignedCookieSessionBridge) signSID(sid string) string {
	mac := hmac.New(sha256.New, b.SecretKey)
	mac.Write([]byte(sid))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return sid + "." + sig
}

func (b *SignedCookieSessionBridge) verifySID(cookieVal string) (string, bool) {
	sid, sig, ok := strings.Cut(cookieVal, ".")
	if !ok || len(sid) < 16 || len(sig) < 16 {
		return "", false
	}
	expected := b.signSID(sid)
	if subtle.ConstantTimeCompare([]byte(cookieVal), []byte(expected)) != 1 {
		return "", false
	}
	return sid, true
}

// LoadPrincipal loads the Principal associated with the request's session cookie.
func (b *SignedCookieSessionBridge) LoadPrincipal(r *http.Request) (*Principal, error) {
	c, err := r.Cookie(b.cookieName())
	if err != nil || c.Value == "" {
		return nil, ErrUnauthenticated
	}
	sid, ok := b.verifySID(c.Value)
	if !ok {
		return nil, ErrTokenInvalid
	}
	now := time.Now().UTC()
	b.mu.RLock()
	entry, exists := b.sessions[sid]
	b.mu.RUnlock()
	if !exists || !now.Before(entry.expiresAt) {
		return nil, ErrTokenExpired
	}
	cp := entry.principal.Clone()
	cp.SessionID = sid
	return cp, nil
}

// EstablishSession rotates the session ID (invalidating any prior session ID on r)
// and sets an HttpOnly, SameSite cookie for p.
func (b *SignedCookieSessionBridge) EstablishSession(w http.ResponseWriter, r *http.Request, p *Principal) error {
	if p == nil {
		return ErrUnauthenticated
	}
	// If request already had a session ID, delete it to prevent session fixation.
	if r != nil {
		if oldCookie, err := r.Cookie(b.cookieName()); err == nil {
			if oldSID, ok := b.verifySID(oldCookie.Value); ok {
				b.mu.Lock()
				delete(b.sessions, oldSID)
				b.mu.Unlock()
			}
		}
	}
	newSID, err := randomHexID(24)
	if err != nil {
		return err
	}
	cp := p.Clone()
	cp.SessionID = newSID
	exp := time.Now().UTC().Add(b.TTL)

	b.mu.Lock()
	b.sessions[newSID] = cookieSessionEntry{
		principal: cp,
		expiresAt: exp,
	}
	b.mu.Unlock()

	http.SetCookie(w, &http.Cookie{
		Name:     b.cookieName(),
		Value:    b.signSID(newSID),
		Path:     "/",
		HttpOnly: true,
		Secure:   b.Secure,
		SameSite: b.SameSite,
		MaxAge:   int(b.TTL.Seconds()),
	})
	return nil
}

// DestroySession deletes the server-side session entry and clears the browser cookie.
func (b *SignedCookieSessionBridge) DestroySession(w http.ResponseWriter, r *http.Request) error {
	if r != nil {
		if c, err := r.Cookie(b.cookieName()); err == nil {
			if sid, ok := b.verifySID(c.Value); ok {
				b.mu.Lock()
				delete(b.sessions, sid)
				b.mu.Unlock()
			}
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name:     b.cookieName(),
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   b.Secure,
		SameSite: b.SameSite,
		MaxAge:   -1,
	})
	return nil
}

// MiddlewareOptions configures HTTP authentication and protection middleware.
type MiddlewareOptions struct {
	Authenticator      *Authenticator
	SessionBridge      SessionBridge
	RememberCookieName string
	// VerifyAccountEpoch checks the backing Store on every session request to verify
	// that Account.Status == StatusActive and Account.SecurityEpoch == Principal.SecurityEpoch.
	VerifyAccountEpoch bool
	// LoginRedirectURL, if non-empty, redirects unauthenticated HTML browser GET requests
	// to LoginRedirectURL?return_to=<validated_path> instead of returning 401.
	LoginRedirectURL string
}

// AuthenticateMiddleware resolves a Principal from either an "Authorization: Bearer rgo_live_..."
// header, the configured SessionBridge, or a persistent Remember-Me cookie, and attaches it to r.Context().
func AuthenticateMiddleware(opts MiddlewareOptions) func(http.Handler) http.Handler {
	rememberCookie := opts.RememberCookieName
	if rememberCookie == "" {
		rememberCookie = "rawgo_remember"
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()

			// 1. Check Bearer API Key header first.
			if authz := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(authz, "Bearer ") {
				rawToken := strings.TrimSpace(strings.TrimPrefix(authz, "Bearer "))
				if opts.Authenticator != nil {
					p, _, err := opts.Authenticator.VerifyAPIKey(ctx, rawToken)
					if err != nil {
						status := http.StatusUnauthorized
						if errors.Is(err, ErrStoreUnavailable) {
							status = http.StatusServiceUnavailable
						} else if errors.Is(err, ErrAccountDisabled) || errors.Is(err, ErrAccountLocked) {
							status = http.StatusForbidden
						}
						writeAuthError(w, r, status, err)
						return
					}
					next.ServeHTTP(w, r.WithContext(WithPrincipal(ctx, p)))
					return
				}
			}

			// 2. Check SessionBridge.
			if opts.SessionBridge != nil {
				if p, err := opts.SessionBridge.LoadPrincipal(r); err == nil && p != nil {
					if opts.VerifyAccountEpoch && opts.Authenticator != nil {
						acct, err := opts.Authenticator.Store().GetAccountByID(ctx, p.AccountID)
						if err != nil {
							_ = opts.SessionBridge.DestroySession(w, r)
							if !errors.Is(err, ErrAccountNotFound) {
								writeAuthError(w, r, http.StatusServiceUnavailable, ErrStoreUnavailable)
								return
							}
							next.ServeHTTP(w, r)
							return
						}
						if checkAccountEligibility(acct, opts.Authenticator.now(), opts.Authenticator.cfg.RequireEmailVerification) != nil ||
							acct.SecurityEpoch != p.SecurityEpoch {
							_ = opts.SessionBridge.DestroySession(w, r)
							next.ServeHTTP(w, r)
							return
						}
						// Refresh live roles/permissions from account.
						p.Roles = slices.Clone(acct.Roles)
						p.Permissions = slices.Clone(acct.Permissions)
					}
					next.ServeHTTP(w, r.WithContext(WithPrincipal(ctx, p)))
					return
				}
			}

			// 3. Check Remember-Me cookie fallback.
			if opts.Authenticator != nil && opts.SessionBridge != nil {
				if rc, err := r.Cookie(rememberCookie); err == nil && rc.Value != "" {
					p, rotated, err := opts.Authenticator.AuthenticateRememberToken(ctx, rc.Value, r.UserAgent())
					if err == nil && p != nil {
						_ = opts.SessionBridge.EstablishSession(w, r, p)
						http.SetCookie(w, &http.Cookie{
							Name:     rememberCookie,
							Value:    rotated.RawToken,
							Path:     "/",
							HttpOnly: true,
							Secure:   r.TLS != nil,
							SameSite: http.SameSiteLaxMode,
							Expires:  rotated.ExpiresAt,
						})
						next.ServeHTTP(w, r.WithContext(WithPrincipal(ctx, p)))
						return
					}
					// Clear invalid or stolen remember cookie.
					http.SetCookie(w, &http.Cookie{
						Name:     rememberCookie,
						Value:    "",
						Path:     "/",
						HttpOnly: true,
						MaxAge:   -1,
					})
				}
			}

			next.ServeHTTP(w, r)
		})
	}
}

// RequireAuthMiddleware requires an authenticated Principal in r.Context().
func RequireAuthMiddleware(loginRedirectURL string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok := PrincipalFromContext(r.Context())
			if !ok || p == nil {
				if loginRedirectURL != "" && r.Method == http.MethodGet && acceptsHTML(r) {
					ret, err := ValidateReturnURL(r.URL.RequestURI())
					if err != nil {
						ret = "/"
					}
					target := loginRedirectURL + "?return_to=" + url.QueryEscape(ret)
					http.Redirect(w, r, target, http.StatusSeeOther)
					return
				}
				writeAuthError(w, r, http.StatusUnauthorized, ErrUnauthenticated)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RequireAAL2Middleware requires an authenticated Principal with AssuranceAAL2 (MFA verified).
func RequireAAL2Middleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok := PrincipalFromContext(r.Context())
			if !ok || p == nil {
				writeAuthError(w, r, http.StatusUnauthorized, ErrUnauthenticated)
				return
			}
			if !p.IsMFAVerified() {
				writeAuthError(w, r, http.StatusForbidden, ErrMFARequired)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RequireStepUpMiddleware requires that the Principal authenticated or completed step-up within maxAge.
func RequireStepUpMiddleware(maxAge time.Duration, clock func() time.Time) func(http.Handler) http.Handler {
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok := PrincipalFromContext(r.Context())
			if !ok || p == nil {
				writeAuthError(w, r, http.StatusUnauthorized, ErrUnauthenticated)
				return
			}
			if !p.RecentAuthWithin(maxAge, clock()) {
				writeAuthError(w, r, http.StatusForbidden, ErrRecentAuthRequired)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func acceptsHTML(r *http.Request) bool {
	accept := r.Header.Get("Accept")
	return strings.Contains(accept, "text/html") && !strings.Contains(accept, "application/json")
}

func writeAuthError(w http.ResponseWriter, r *http.Request, status int, err error) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	msg := "authentication error"
	if err != nil {
		msg = err.Error()
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error":  msg,
		"status": status,
	})
}

// ExtractClientIP extracts the client IP from RemoteAddr (or X-Forwarded-For only when trustProxy is true).
func ExtractClientIP(r *http.Request, trustProxy bool) string {
	if trustProxy {
		if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
			first, _, _ := strings.Cut(xff, ",")
			if ip := strings.TrimSpace(first); ip != "" {
				return ip
			}
		}
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

// OIDCProviderConfig configures an OAuth2 / OpenID Connect Relying Party provider.
type OIDCProviderConfig struct {
	ProviderName string
	Issuer       string
	ClientID     string
	ClientSecret string
	AuthURL      string
	TokenURL     string
	RedirectURL  string
	Scopes       []string
	// HMACSecret verifies HS256 ID tokens (frequently used in local/enterprise mock IdPs).
	HMACSecret []byte
	// RSAPublicKey verifies RS256 ID tokens.
	RSAPublicKey *rsa.PublicKey
	// AllowVerifiedEmailAutoLink controls whether an OIDC identity with email_verified=true
	// automatically links to an existing local Account with the same email. Unverified
	// external emails are NEVER auto-linked to prevent pre-account takeover.
	AllowVerifiedEmailAutoLink bool
	HTTPClient                 *http.Client
}

// OIDCAuthRequest holds the redirect URL and PKCE/state metadata for initiating an OIDC login.
type OIDCAuthRequest struct {
	AuthorizationURL string
	State            string
	Nonce            string
	CodeVerifier     string
}

// OIDCClaims represents the validated claims extracted from an OpenID Connect ID Token.
type OIDCClaims struct {
	Issuer        string `json:"iss"`
	Subject       string `json:"sub"`
	Audience      any    `json:"aud"`
	ExpiresAt     int64  `json:"exp"`
	IssuedAt      int64  `json:"iat"`
	Nonce         string `json:"nonce"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Name          string `json:"name"`
}

// BeginOIDCFlow generates a PKCE S256 code_verifier, code_challenge, state, and nonce,
// stores them in a single-use PurposeOIDCState challenge, and returns the authorization URL.
func (a *Authenticator) BeginOIDCFlow(ctx context.Context, cfg OIDCProviderConfig, tenantID, returnURL string) (*OIDCAuthRequest, error) {
	safeReturn, err := ValidateReturnURL(returnURL, a.cfg.AllowedRedirectHosts...)
	if err != nil {
		return nil, err
	}
	codeVerifier, err := randomBase64URL(32)
	if err != nil {
		return nil, err
	}
	nonce, err := randomBase64URL(24)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(codeVerifier))
	codeChallenge := base64.RawURLEncoding.EncodeToString(sum[:])

	meta := map[string]string{
		"provider":      cfg.ProviderName,
		"code_verifier": codeVerifier,
		"nonce":         nonce,
		"return_url":    safeReturn,
		"redirect_uri":  cfg.RedirectURL,
	}
	stateToken, err := a.issueChallenge(ctx, PurposeOIDCState, "", NormalizeTenant(tenantID), cfg.Issuer, 10*time.Minute, meta)
	if err != nil {
		return nil, err
	}

	scopes := cfg.Scopes
	if len(scopes) == 0 {
		scopes = []string{"openid", "profile", "email"}
	}
	u, err := url.Parse(cfg.AuthURL)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", cfg.ClientID)
	q.Set("redirect_uri", cfg.RedirectURL)
	q.Set("scope", strings.Join(scopes, " "))
	q.Set("state", stateToken)
	q.Set("nonce", nonce)
	q.Set("code_challenge", codeChallenge)
	q.Set("code_challenge_method", "S256")
	u.RawQuery = q.Encode()

	return &OIDCAuthRequest{
		AuthorizationURL: u.String(),
		State:            stateToken,
		Nonce:            nonce,
		CodeVerifier:     codeVerifier,
	}, nil
}

// CompleteOIDCFlow atomically consumes the OIDC state challenge, exchanges the authorization
// code with PKCE code_verifier at the provider's TokenURL, validates the ID token signature
// and claims (iss, aud, exp, nonce), and resolves or links the local Account.
func (a *Authenticator) CompleteOIDCFlow(ctx context.Context, cfg OIDCProviderConfig, stateParam, codeParam string) (*LoginResult, string, error) {
	now := a.now()
	stateHash := sha256Hex("challenge:" + strings.TrimSpace(stateParam))
	rec, err := a.cfg.Store.ConsumeChallenge(ctx, PurposeOIDCState, stateHash, now)
	if err != nil {
		return nil, "", ErrOIDCStateMismatch
	}
	if strings.TrimSpace(codeParam) == "" {
		return nil, "", ErrInvalidCredentials
	}

	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", codeParam)
	form.Set("client_id", cfg.ClientID)
	if cfg.ClientSecret != "" {
		form.Set("client_secret", cfg.ClientSecret)
	}
	form.Set("redirect_uri", rec.Metadata["redirect_uri"])
	form.Set("code_verifier", rec.Metadata["code_verifier"])

	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || resp.StatusCode != http.StatusOK {
		return nil, "", ErrInvalidCredentials
	}

	var tokenResp struct {
		IDToken     string `json:"id_token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &tokenResp); err != nil || tokenResp.IDToken == "" {
		return nil, "", ErrOIDCNonceMismatch
	}

	claims, err := verifyOIDCIDToken(tokenResp.IDToken, cfg, rec.Metadata["nonce"], now)
	if err != nil {
		return nil, "", err
	}

	acct, err := a.resolveOrLinkOIDCAccount(ctx, cfg, rec.TenantID, claims, now)
	if err != nil {
		return nil, "", err
	}
	if err := checkAccountEligibility(acct, now, false); err != nil {
		return nil, "", err
	}

	p := PrincipalFromAccount(acct, MethodOIDC, AssuranceAAL1, now)
	return &LoginResult{
		Stage:     StageAuthenticated,
		Principal: p,
		Account:   acct.Clone(),
	}, rec.Metadata["return_url"], nil
}

func verifyOIDCIDToken(rawJWT string, cfg OIDCProviderConfig, expectedNonce string, now time.Time) (*OIDCClaims, error) {
	parts := strings.Split(rawJWT, ".")
	if len(parts) != 3 {
		return nil, ErrOIDCNonceMismatch
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, ErrOIDCNonceMismatch
	}
	var hdr struct {
		Alg string `json:"alg"`
	}
	if err := json.Unmarshal(headerBytes, &hdr); err != nil {
		return nil, ErrOIDCNonceMismatch
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, ErrOIDCNonceMismatch
	}
	signingInput := []byte(parts[0] + "." + parts[1])

	switch hdr.Alg {
	case "HS256":
		if len(cfg.HMACSecret) == 0 {
			return nil, ErrOIDCNonceMismatch
		}
		mac := hmac.New(sha256.New, cfg.HMACSecret)
		mac.Write(signingInput)
		if subtle.ConstantTimeCompare(sigBytes, mac.Sum(nil)) != 1 {
			return nil, ErrOIDCNonceMismatch
		}
	case "RS256":
		if cfg.RSAPublicKey == nil {
			return nil, ErrOIDCNonceMismatch
		}
		digest := sha256.Sum256(signingInput)
		if err := rsa.VerifyPKCS1v15(cfg.RSAPublicKey, crypto.SHA256, digest[:], sigBytes); err != nil {
			return nil, ErrOIDCNonceMismatch
		}
	default:
		return nil, ErrOIDCNonceMismatch
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, ErrOIDCNonceMismatch
	}
	var claims OIDCClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return nil, ErrOIDCNonceMismatch
	}
	if claims.Issuer != cfg.Issuer || strings.TrimSpace(claims.Subject) == "" {
		return nil, ErrOIDCNonceMismatch
	}
	if !audienceMatches(claims.Audience, cfg.ClientID) {
		return nil, ErrOIDCNonceMismatch
	}
	if claims.ExpiresAt <= now.Unix() {
		return nil, ErrOIDCNonceMismatch
	}
	if subtle.ConstantTimeCompare([]byte(claims.Nonce), []byte(expectedNonce)) != 1 {
		return nil, ErrOIDCNonceMismatch
	}
	return &claims, nil
}

func audienceMatches(aud any, clientID string) bool {
	switch v := aud.(type) {
	case string:
		return v == clientID
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && s == clientID {
				return true
			}
		}
	}
	return false
}

func (a *Authenticator) resolveOrLinkOIDCAccount(ctx context.Context, cfg OIDCProviderConfig, tenantID string, claims *OIDCClaims, now time.Time) (*Account, error) {
	providerKey := cfg.Issuer + "|" + claims.Subject

	// 1. Check if external identity is already bound to an account.
	if acct, err := a.cfg.Store.GetAccountByExternalID(ctx, tenantID, providerKey); err == nil {
		acct.LastLoginAt = now
		acct.UpdatedAt = now
		_ = a.cfg.Store.UpdateAccount(ctx, acct)
		return acct, nil
	} else if !errors.Is(err, ErrAccountNotFound) {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}

	// 2. Check if an account with the same email already exists.
	normEmail := NormalizeEmail(claims.Email)
	if normEmail != "" {
		existing, err := a.cfg.Store.GetAccountByEmail(ctx, tenantID, normEmail)
		if err == nil {
			// Security critical: NEVER auto-link an unverified external email to an existing account!
			if !claims.EmailVerified || !cfg.AllowVerifiedEmailAutoLink {
				return nil, ErrAccountAlreadyExists
			}
			if existing.ExternalIdentities == nil {
				existing.ExternalIdentities = make(map[string]string)
			}
			existing.ExternalIdentities[providerKey] = now.Format(time.RFC3339)
			existing.EmailVerified = true
			existing.LastLoginAt = now
			existing.UpdatedAt = now
			if err := a.cfg.Store.UpdateAccount(ctx, existing); err != nil {
				return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
			}
			return existing, nil
		} else if !errors.Is(err, ErrAccountNotFound) {
			return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
	}

	// 3. Provision a new federated Account.
	newID, err := randomHexID(16)
	if err != nil {
		return nil, err
	}
	acct := &Account{
		ID:            newID,
		TenantID:      NormalizeTenant(tenantID),
		Email:         normEmail,
		DisplayName:   strings.TrimSpace(claims.Name),
		SecurityEpoch: 1,
		Status:        StatusActive,
		EmailVerified: claims.EmailVerified,
		ExternalIdentities: map[string]string{
			providerKey: now.Format(time.RFC3339),
		},
		LastLoginAt: now,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := a.cfg.Store.CreateAccount(ctx, acct); err != nil {
		return nil, err
	}
	return acct, nil
}

// PolicyFunc evaluates resource-specific or attribute-based authorization for a Principal.
type PolicyFunc func(ctx context.Context, p *Principal, action string, resource any) (bool, error)

type gateSnapshot struct {
	rolePermissions map[string][]string
	policies        map[string]PolicyFunc
}

// Gate enforces role-based, permission-based, token-scope, resource-policy, and multi-tenant authorization
// using a lock-free atomic snapshot on read-heavy HTTP/RPC authorization paths.
type Gate struct {
	writeMu sync.Mutex
	snap    atomic.Pointer[gateSnapshot]
}

// NewGate creates an initialized authorization Gate.
func NewGate() *Gate {
	g := &Gate{}
	g.snap.Store(&gateSnapshot{
		rolePermissions: make(map[string][]string),
		policies:        make(map[string]PolicyFunc),
	})
	return g
}

func (g *Gate) loadSnapshot() *gateSnapshot {
	if s := g.snap.Load(); s != nil {
		return s
	}
	empty := &gateSnapshot{
		rolePermissions: make(map[string][]string),
		policies:        make(map[string]PolicyFunc),
	}
	g.snap.CompareAndSwap(nil, empty)
	return g.snap.Load()
}

// GrantRolePermissions associates one or more permissions with a role name.
func (g *Gate) GrantRolePermissions(role string, permissions ...string) {
	g.writeMu.Lock()
	defer g.writeMu.Unlock()
	prev := g.loadSnapshot()
	nextRoles := make(map[string][]string, len(prev.rolePermissions)+1)
	for k, v := range prev.rolePermissions {
		nextRoles[k] = slices.Clone(v)
	}
	existing := nextRoles[role]
	for _, perm := range permissions {
		if !slices.Contains(existing, perm) {
			existing = append(existing, perm)
		}
	}
	nextRoles[role] = existing
	g.snap.Store(&gateSnapshot{
		rolePermissions: nextRoles,
		policies:        prev.policies,
	})
}

// RegisterPolicy registers a resource-level PolicyFunc for resourceType.
func (g *Gate) RegisterPolicy(resourceType string, policy PolicyFunc) {
	g.writeMu.Lock()
	defer g.writeMu.Unlock()
	prev := g.loadSnapshot()
	nextPolicies := make(map[string]PolicyFunc, len(prev.policies)+1)
	for k, v := range prev.policies {
		nextPolicies[k] = v
	}
	nextPolicies[resourceType] = policy
	g.snap.Store(&gateSnapshot{
		rolePermissions: prev.rolePermissions,
		policies:        nextPolicies,
	})
}

// HasPermission checks whether Principal p has permission either directly or via one of p's roles.
func (g *Gate) HasPermission(p *Principal, permission string) bool {
	if p == nil || permission == "" {
		return false
	}
	if p.HasPermission(permission) {
		return true
	}
	snap := g.loadSnapshot()
	for _, role := range p.Roles {
		for _, granted := range snap.rolePermissions[role] {
			if granted == "*" || granted == permission {
				return true
			}
			if strings.HasSuffix(granted, ".*") {
				prefix := strings.TrimSuffix(granted, "*")
				if strings.HasPrefix(permission, prefix) {
					return true
				}
			}
		}
	}
	return false
}

// Authorize verifies that p is authenticated, belongs to targetTenantID (if non-empty),
// possesses the required token scope (when authenticated via API key or stateless Bearer token), and holds permission.
func (g *Gate) Authorize(ctx context.Context, p *Principal, permission string, targetTenantID string) error {
	if p == nil || p.AccountID == "" {
		return ErrUnauthenticated
	}
	if targetTenantID != "" && NormalizeTenant(p.TenantID) != NormalizeTenant(targetTenantID) {
		return ErrTenantMismatch
	}
	if (p.Method == MethodAPIKey || p.Method == MethodBearer || p.Method == MethodDPoP || p.Method == MethodMTLS) && permission != "" && !p.HasScope(permission) {
		return ErrInsufficientScope
	}
	if (p.Method == MethodBearer || p.Method == MethodDPoP || p.Method == MethodMTLS) && len(p.Scopes) == 0 {
		return ErrInsufficientScope
	}
	if permission != "" && !g.HasPermission(p, permission) {
		return ErrForbidden
	}
	return nil
}

// AuthorizeResource verifies tenant boundary, optional permission, and the registered resource PolicyFunc.
func (g *Gate) AuthorizeResource(ctx context.Context, p *Principal, resourceType, action string, resource any, targetTenantID string) error {
	if p == nil || p.AccountID == "" {
		return ErrUnauthenticated
	}
	if targetTenantID != "" && NormalizeTenant(p.TenantID) != NormalizeTenant(targetTenantID) {
		return ErrTenantMismatch
	}
	if (p.Method == MethodBearer || p.Method == MethodDPoP || p.Method == MethodMTLS) && len(p.Scopes) == 0 {
		return ErrInsufficientScope
	}
	if (p.Method == MethodAPIKey || p.Method == MethodBearer || p.Method == MethodDPoP || p.Method == MethodMTLS) && action != "" && !p.HasScope(resourceType+":"+action) && !p.HasScope(action) {
		return ErrInsufficientScope
	}
	snap := g.loadSnapshot()
	policy, hasPolicy := snap.policies[resourceType]
	if hasPolicy {
		allowed, err := policy(ctx, p, action, resource)
		if err != nil {
			return err
		}
		if !allowed {
			return ErrForbidden
		}
		return nil
	}
	if !g.HasPermission(p, resourceType+"."+action) && !g.HasPermission(p, action) {
		return ErrForbidden
	}
	return nil
}

// RequirePermissionMiddleware returns HTTP middleware enforcing Gate.Authorize for permission.
func (g *Gate) RequirePermissionMiddleware(permission string, tenantExtractor func(*http.Request) string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok := PrincipalFromContext(r.Context())
			if !ok || p == nil {
				writeAuthError(w, r, http.StatusUnauthorized, ErrUnauthenticated)
				return
			}
			targetTenant := ""
			if tenantExtractor != nil {
				targetTenant = tenantExtractor(r)
			}
			if err := g.Authorize(r.Context(), p, permission, targetTenant); err != nil {
				status := http.StatusForbidden
				if errors.Is(err, ErrUnauthenticated) {
					status = http.StatusUnauthorized
				}
				writeAuthError(w, r, status, err)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
