package auth

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// AccountStatus represents the lifecycle state of an Account.
type AccountStatus string

const (
	// StatusActive indicates the account is enabled and permitted to authenticate.
	StatusActive AccountStatus = "active"
	// StatusUnverified indicates the account awaits initial email/account verification.
	StatusUnverified AccountStatus = "unverified"
	// StatusLocked indicates the account is locked due to security policy or admin action.
	StatusLocked AccountStatus = "locked"
	// StatusDisabled indicates the account is administratively suspended or deactivated.
	StatusDisabled AccountStatus = "disabled"
)

// AssuranceLevel describes the authentication assurance achieved by a Principal.
type AssuranceLevel string

const (
	// AssuranceNone indicates unauthenticated state.
	AssuranceNone AssuranceLevel = ""
	// AssuranceAAL1 indicates single-factor authentication (password, magic link, OIDC, or remember-me).
	AssuranceAAL1 AssuranceLevel = "aal1"
	// AssuranceAAL2 indicates multifactor authentication has been verified.
	AssuranceAAL2 AssuranceLevel = "aal2"
	// AssuranceAPIKey indicates programmatic authentication via a scoped API key.
	AssuranceAPIKey AssuranceLevel = "apikey"
)

// AuthMethod identifies the mechanism that produced a Principal.
type AuthMethod string

const (
	MethodPassword   AuthMethod = "password"
	MethodMFA        AuthMethod = "mfa"
	MethodMagicLink  AuthMethod = "magic_link"
	MethodRememberMe AuthMethod = "remember_me"
	MethodAPIKey     AuthMethod = "api_key"
	MethodOIDC       AuthMethod = "oidc"
	MethodPasskey    AuthMethod = "passkey"
	MethodOAuth2     AuthMethod = "oauth2"
	MethodBearer     AuthMethod = "bearer"
	MethodDPoP       AuthMethod = "dpop"
	MethodMTLS       AuthMethod = "mtls"
)

// DefaultTenantID is used when an operation does not specify an explicit TenantID.
const DefaultTenantID = "default"

// NormalizeTenant returns DefaultTenantID when tenantID is empty or whitespace.
func NormalizeTenant(tenantID string) string {
	t := strings.TrimSpace(tenantID)
	if t == "" {
		return DefaultTenantID
	}
	return t
}

// NormalizeEmail normalizes an email address for canonical lookup (trimmed and lowercased).
func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// NormalizeUsername normalizes a username for lookup (trimmed).
func NormalizeUsername(username string) string {
	return strings.TrimSpace(username)
}

// Account represents a persisted user or service account identity.
// Sensitive fields (PasswordHash, MFASecretCiphertext, MFAPendingCiphertext, MFARecoveryHashes)
// are omitted from JSON serialization and redacted in String/GoString output.
type Account struct {
	ID                   string            `json:"id"`
	TenantID             string            `json:"tenant_id"`
	Email                string            `json:"email"`
	Username             string            `json:"username,omitempty"`
	DisplayName          string            `json:"display_name,omitempty"`
	PasswordHash         string            `json:"-"`
	PasswordChangedAt    time.Time         `json:"password_changed_at,omitempty"`
	SecurityEpoch        int64             `json:"security_epoch"`
	Status               AccountStatus     `json:"status"`
	EmailVerified        bool              `json:"email_verified"`
	EmailVerifiedAt      time.Time         `json:"email_verified_at,omitempty"`
	Roles                []string          `json:"roles,omitempty"`
	Permissions          []string          `json:"permissions,omitempty"`
	MFAEnabled           bool              `json:"mfa_enabled"`
	MFASecretCiphertext  string            `json:"-"`
	MFAPendingCiphertext string            `json:"-"`
	MFARecoveryHashes    []string          `json:"-"`
	MFALastUsedStep      int64             `json:"-"`
	ExternalIdentities   map[string]string `json:"external_identities,omitempty"`
	Attributes           map[string]string `json:"attributes,omitempty"`
	LockedUntil          time.Time         `json:"locked_until,omitempty"`
	LastLoginAt          time.Time         `json:"last_login_at,omitempty"`
	CreatedAt            time.Time         `json:"created_at"`
	UpdatedAt            time.Time         `json:"updated_at"`
}

// String returns a redacted representation of Account safe for logs.
func (a Account) String() string {
	return fmt.Sprintf("Account{ID:%q, TenantID:%q, Email:%q, Status:%q, MFAEnabled:%t, Epoch:%d}",
		a.ID, a.TenantID, a.Email, a.Status, a.MFAEnabled, a.SecurityEpoch)
}

// GoString returns a redacted representation of Account safe for %#v formatting.
func (a Account) GoString() string {
	return a.String()
}

// Clone returns a deep copy of Account.
func (a *Account) Clone() *Account {
	if a == nil {
		return nil
	}
	cp := *a
	cp.Roles = slices.Clone(a.Roles)
	cp.Permissions = slices.Clone(a.Permissions)
	cp.MFARecoveryHashes = slices.Clone(a.MFARecoveryHashes)
	if a.ExternalIdentities != nil {
		cp.ExternalIdentities = maps.Clone(a.ExternalIdentities)
	}
	if a.Attributes != nil {
		cp.Attributes = maps.Clone(a.Attributes)
	}
	return &cp
}

// Principal represents an authenticated actor within a request, job, or CLI execution context.
type Principal struct {
	AccountID       string            `json:"account_id"`
	TenantID        string            `json:"tenant_id"`
	Email           string            `json:"email,omitempty"`
	Username        string            `json:"username,omitempty"`
	DisplayName     string            `json:"display_name,omitempty"`
	Roles           []string          `json:"roles,omitempty"`
	Permissions     []string          `json:"permissions,omitempty"`
	Scopes          []string          `json:"scopes,omitempty"`
	TokenID         string            `json:"token_id,omitempty"`
	SessionID       string            `json:"session_id,omitempty"`
	Method          AuthMethod        `json:"method"`
	Assurance       AssuranceLevel    `json:"assurance"`
	AuthenticatedAt time.Time         `json:"authenticated_at"`
	StepUpAt        time.Time         `json:"step_up_at,omitempty"`
	SecurityEpoch   int64             `json:"security_epoch"`
	Attributes      map[string]string `json:"attributes,omitempty"`
}

// String returns a redacted summary of Principal safe for structured or plain logging.
func (p Principal) String() string {
	return fmt.Sprintf("Principal{AccountID:%q, TenantID:%q, Method:%q, Assurance:%q, Roles:%v}",
		p.AccountID, p.TenantID, p.Method, p.Assurance, p.Roles)
}

// GoString returns a redacted representation of Principal safe for %#v formatting.
func (p Principal) GoString() string {
	return p.String()
}

// Clone returns a deep copy of Principal.
func (p *Principal) Clone() *Principal {
	if p == nil {
		return nil
	}
	cp := *p
	cp.Roles = slices.Clone(p.Roles)
	cp.Permissions = slices.Clone(p.Permissions)
	cp.Scopes = slices.Clone(p.Scopes)
	if p.Attributes != nil {
		cp.Attributes = maps.Clone(p.Attributes)
	}
	return &cp
}

// HasRole reports whether the Principal holds the specified role.
func (p *Principal) HasRole(role string) bool {
	if p == nil || role == "" {
		return false
	}
	return slices.Contains(p.Roles, role)
}

// HasPermission reports whether the Principal holds the specified permission or wildcard "*".
func (p *Principal) HasPermission(perm string) bool {
	if p == nil || perm == "" {
		return false
	}
	for _, held := range p.Permissions {
		if held == "*" || held == perm {
			return true
		}
		if strings.HasSuffix(held, ".*") {
			prefix := strings.TrimSuffix(held, "*")
			if strings.HasPrefix(perm, prefix) {
				return true
			}
		}
	}
	return false
}

// HasScope reports whether the Principal holds the required token scope.
// Note: If Scopes is empty and the Principal authenticated via browser session (not API key or stateless bearer token),
// HasScope returns true unless scopes were explicitly constrained.
func (p *Principal) HasScope(scope string) bool {
	if p == nil || scope == "" {
		return false
	}
	if p.Method == MethodBearer || p.Method == MethodDPoP || p.Method == MethodMTLS {
		if len(p.Scopes) == 0 {
			return false
		}
		return slices.Contains(p.Scopes, scope)
	}
	if len(p.Scopes) == 0 && p.Method != MethodAPIKey {
		return true
	}
	for _, s := range p.Scopes {
		if s == "*" || s == scope {
			return true
		}
		if strings.HasSuffix(s, ":*") {
			prefix := strings.TrimSuffix(s, "*")
			if strings.HasPrefix(scope, prefix) {
				return true
			}
		}
	}
	return false
}

// IsMFAVerified reports whether the Principal achieved AAL2 multifactor assurance.
func (p *Principal) IsMFAVerified() bool {
	return p != nil && p.Assurance == AssuranceAAL2
}

// RecentAuthWithin reports whether primary or step-up authentication occurred within maxAge of now.
func (p *Principal) RecentAuthWithin(maxAge time.Duration, now time.Time) bool {
	if p == nil || maxAge <= 0 {
		return false
	}
	ref := p.StepUpAt
	if ref.IsZero() {
		ref = p.AuthenticatedAt
	}
	if ref.IsZero() {
		return false
	}
	age := now.Sub(ref)
	return age >= -time.Minute && age <= maxAge
}

// PrincipalFromAccount constructs a Principal from an Account.
func PrincipalFromAccount(acct *Account, method AuthMethod, assurance AssuranceLevel, now time.Time) *Principal {
	p := &Principal{
		AccountID:       acct.ID,
		TenantID:        NormalizeTenant(acct.TenantID),
		Email:           acct.Email,
		Username:        acct.Username,
		DisplayName:     acct.DisplayName,
		Roles:           slices.Clone(acct.Roles),
		Permissions:     slices.Clone(acct.Permissions),
		Method:          method,
		Assurance:       assurance,
		AuthenticatedAt: now.UTC(),
		StepUpAt:        now.UTC(),
		SecurityEpoch:   acct.SecurityEpoch,
	}
	if acct.Attributes != nil {
		p.Attributes = maps.Clone(acct.Attributes)
	}
	return p
}

type principalContextKey struct{}

// WithPrincipal attaches Principal p to ctx.
func WithPrincipal(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, principalContextKey{}, p)
}

// PrincipalFromContext retrieves the authenticated Principal from ctx, if present.
func PrincipalFromContext(ctx context.Context) (*Principal, bool) {
	if ctx == nil {
		return nil, false
	}
	p, ok := ctx.Value(principalContextKey{}).(*Principal)
	if !ok || p == nil || p.AccountID == "" {
		return nil, false
	}
	return p, true
}

// MustPrincipalFromContext retrieves the Principal from ctx or panics if absent.
func MustPrincipalFromContext(ctx context.Context) *Principal {
	p, ok := PrincipalFromContext(ctx)
	if !ok {
		panic("auth: no Principal in context")
	}
	return p
}

// ChallengePurpose scopes a single-use challenge token so tokens cannot be replayed across flows.
type ChallengePurpose string

const (
	PurposeEmailVerification ChallengePurpose = "email_verification"
	PurposePasswordReset     ChallengePurpose = "password_reset"
	PurposeMagicLink         ChallengePurpose = "magic_link"
	PurposeMFAPending        ChallengePurpose = "mfa_pending"
	PurposeStepUp            ChallengePurpose = "step_up"
	PurposeOIDCState         ChallengePurpose = "oidc_state"
	PurposeWebAuthnRegister  ChallengePurpose = "webauthn_register"
	PurposeWebAuthnLogin     ChallengePurpose = "webauthn_login"
	PurposeOAuthState        ChallengePurpose = "oauth_state"
)

// ChallengeRecord stores a hashed, purpose-bound, expiring, single-use challenge.
type ChallengeRecord struct {
	ID         string            `json:"id"`
	TokenHash  string            `json:"-"`
	Purpose    ChallengePurpose  `json:"purpose"`
	AccountID  string            `json:"account_id"`
	TenantID   string            `json:"tenant_id"`
	Target     string            `json:"target,omitempty"`
	Metadata   map[string]string `json:"metadata,omitempty"`
	CreatedAt  time.Time         `json:"created_at"`
	ExpiresAt  time.Time         `json:"expires_at"`
	ConsumedAt time.Time         `json:"consumed_at,omitempty"`
}

// Clone returns a deep copy of ChallengeRecord.
func (c *ChallengeRecord) Clone() *ChallengeRecord {
	if c == nil {
		return nil
	}
	cp := *c
	if c.Metadata != nil {
		cp.Metadata = maps.Clone(c.Metadata)
	}
	return &cp
}

// APIKeyRecord stores metadata and the SHA-256 secret digest for an opaque API key.
// Raw API key secrets are returned once at issuance and never persisted.
type APIKeyRecord struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Prefix     string    `json:"prefix"`
	SecretHash string    `json:"-"`
	AccountID  string    `json:"account_id"`
	TenantID   string    `json:"tenant_id"`
	Scopes     []string  `json:"scopes,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	ExpiresAt  time.Time `json:"expires_at,omitempty"`
	LastUsedAt time.Time `json:"last_used_at,omitempty"`
	RevokedAt  time.Time `json:"revoked_at,omitempty"`
}

// Clone returns a deep copy of APIKeyRecord.
func (k *APIKeyRecord) Clone() *APIKeyRecord {
	if k == nil {
		return nil
	}
	cp := *k
	cp.Scopes = slices.Clone(k.Scopes)
	return &cp
}

// RememberSeriesRecord persists a split selector/validator persistent login series.
type RememberSeriesRecord struct {
	Selector              string    `json:"selector"`
	ValidatorHash         string    `json:"-"`
	PreviousValidatorHash string    `json:"-"`
	AccountID             string    `json:"account_id"`
	TenantID              string    `json:"tenant_id"`
	SecurityEpoch         int64     `json:"security_epoch"`
	UserAgent             string    `json:"user_agent,omitempty"`
	CreatedAt             time.Time `json:"created_at"`
	ExpiresAt             time.Time `json:"expires_at"`
	LastRotatedAt         time.Time `json:"last_rotated_at"`
}

// Clone returns a copy of RememberSeriesRecord.
func (r *RememberSeriesRecord) Clone() *RememberSeriesRecord {
	if r == nil {
		return nil
	}
	cp := *r
	return &cp
}

// IdentityStore defines persistence operations for Accounts.
type IdentityStore interface {
	CreateAccount(ctx context.Context, acct *Account) error
	GetAccountByID(ctx context.Context, id string) (*Account, error)
	GetAccountByEmail(ctx context.Context, tenantID, email string) (*Account, error)
	GetAccountByUsername(ctx context.Context, tenantID, username string) (*Account, error)
	GetAccountByExternalID(ctx context.Context, tenantID, providerKey string) (*Account, error)
	UpdateAccount(ctx context.Context, acct *Account) error
	DeleteAccount(ctx context.Context, id string) error
	ListAccounts(ctx context.Context, tenantID string) ([]*Account, error)
	// CompareAndSetMFAStep atomically verifies that step > MFALastUsedStep (for TOTP)
	// or that consumeRecoveryHash is present in MFARecoveryHashes (for recovery codes),
	// updating the account in a single atomic operation to prevent replay races.
	CompareAndSetMFAStep(ctx context.Context, accountID string, step int64, consumeRecoveryHash string) (bool, error)
}

// ChallengeStore defines persistence operations for single-use verification and recovery challenges.
type ChallengeStore interface {
	SaveChallenge(ctx context.Context, rec *ChallengeRecord) error
	// ConsumeChallenge atomically locates a challenge by purpose + tokenHash, verifies it is
	// unconsumed and unexpired at now, marks it consumed, and returns the record.
	ConsumeChallenge(ctx context.Context, purpose ChallengePurpose, tokenHash string, now time.Time) (*ChallengeRecord, error)
	RevokeAccountChallenges(ctx context.Context, accountID string, purpose ChallengePurpose) error
	PruneExpiredChallenges(ctx context.Context, now time.Time) (int, error)
}

// TokenStore defines persistence operations for opaque API keys / personal access tokens.
type TokenStore interface {
	SaveAPIKey(ctx context.Context, rec *APIKeyRecord) error
	GetAPIKeyByID(ctx context.Context, id string) (*APIKeyRecord, error)
	TouchAPIKey(ctx context.Context, id string, usedAt time.Time) error
	RevokeAPIKey(ctx context.Context, id string, revokedAt time.Time) error
	RevokeAllAccountAPIKeys(ctx context.Context, accountID string, revokedAt time.Time) (int, error)
	ListAccountAPIKeys(ctx context.Context, accountID string) ([]*APIKeyRecord, error)
}

// RememberStore defines persistence operations for split selector:validator persistent login tokens.
type RememberStore interface {
	SaveRememberSeries(ctx context.Context, rec *RememberSeriesRecord) error
	GetRememberSeries(ctx context.Context, selector string) (*RememberSeriesRecord, error)
	// RotateRememberSeries atomically checks whether expectedValidatorHash matches ValidatorHash.
	// If it matches, ValidatorHash is replaced with newValidatorHash.
	// If it does not match, it returns ErrRememberTokenTheft so the caller can purge all series for the account.
	RotateRememberSeries(ctx context.Context, selector, expectedValidatorHash, newValidatorHash string, now, newExpiresAt time.Time) (*RememberSeriesRecord, error)
	DeleteRememberSeries(ctx context.Context, selector string) error
	DeleteAllAccountRememberSeries(ctx context.Context, accountID string) (int, error)
}

// Store combines IdentityStore, ChallengeStore, TokenStore, and RememberStore.
type Store interface {
	IdentityStore
	ChallengeStore
	TokenStore
	RememberStore
}

// SecretCipher encrypts and decrypts sensitive values at rest (such as TOTP seeds)
// using AES-256-GCM with per-value random 96-bit nonces and associated data binding.
type SecretCipher struct {
	aead cipher.AEAD
}

// NewSecretCipher constructs an AES-256-GCM SecretCipher from a key of at least 16 bytes
// (hashed via SHA-256 into a 32-byte AES-256 key). If key is empty, a random ephemeral
// 32-byte key is generated.
func NewSecretCipher(key []byte) (*SecretCipher, error) {
	var rawKey [32]byte
	if len(key) == 0 {
		if _, err := io.ReadFull(rand.Reader, rawKey[:]); err != nil {
			return nil, err
		}
	} else {
		rawKey = sha256.Sum256(key)
	}
	block, err := aes.NewCipher(rawKey[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &SecretCipher{aead: aead}, nil
}

// Encrypt encrypts plaintext bound to associatedData (e.g., accountID) and returns base64url.
func (sc *SecretCipher) Encrypt(plaintext []byte, associatedData string) (string, error) {
	nonce := make([]byte, sc.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	ct := sc.aead.Seal(nonce, nonce, plaintext, []byte(associatedData))
	return base64.RawURLEncoding.EncodeToString(ct), nil
}

// Decrypt decrypts a base64url ciphertext bound to associatedData.
func (sc *SecretCipher) Decrypt(encoded string, associatedData string) ([]byte, error) {
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return nil, ErrInvalidCredentials
	}
	ns := sc.aead.NonceSize()
	if len(raw) < ns+sc.aead.Overhead() {
		return nil, ErrInvalidCredentials
	}
	nonce, ciphertext := raw[:ns], raw[ns:]
	pt, err := sc.aead.Open(nil, nonce, ciphertext, []byte(associatedData))
	if err != nil {
		return nil, ErrInvalidCredentials
	}
	return pt, nil
}

// MemoryStore is a thread-safe, in-memory implementation of Store suitable for
// standalone applications, integration tests, and single-node deployments.
type MemoryStore struct {
	mu            sync.RWMutex
	accounts      map[string]*Account
	byEmail       map[string]string // "tenant|email" -> accountID
	byUsername    map[string]string // "tenant|username" -> accountID
	byExternal    map[string]string // "tenant|providerKey" -> accountID
	challenges    map[string]*ChallengeRecord
	apiKeys       map[string]*APIKeyRecord
	apiKeyTouches map[string]*atomic.Int64
	rememberMap   map[string]*RememberSeriesRecord
	passkeys      map[string]*PasskeyRecord
	oauthLinks    map[string]*OAuthLinkRecord
}

// NewMemoryStore creates an initialized MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		accounts:      make(map[string]*Account),
		byEmail:       make(map[string]string),
		byUsername:    make(map[string]string),
		byExternal:    make(map[string]string),
		challenges:    make(map[string]*ChallengeRecord),
		apiKeys:       make(map[string]*APIKeyRecord),
		apiKeyTouches: make(map[string]*atomic.Int64),
		rememberMap:   make(map[string]*RememberSeriesRecord),
		passkeys:      make(map[string]*PasskeyRecord),
		oauthLinks:    make(map[string]*OAuthLinkRecord),
	}
}

func tenantKey(tenantID, value string) string {
	return NormalizeTenant(tenantID) + "|" + value
}

// CreateAccount persists a new Account, enforcing unique email and username per tenant.
func (s *MemoryStore) CreateAccount(ctx context.Context, acct *Account) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if acct == nil || strings.TrimSpace(acct.ID) == "" {
		return ErrInvalidCredentials
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.accounts[acct.ID]; exists {
		return ErrAccountAlreadyExists
	}
	cp := acct.Clone()
	cp.TenantID = NormalizeTenant(cp.TenantID)
	cp.Email = NormalizeEmail(cp.Email)
	cp.Username = NormalizeUsername(cp.Username)
	if cp.Status == "" {
		cp.Status = StatusActive
	}
	if cp.SecurityEpoch <= 0 {
		cp.SecurityEpoch = 1
	}

	if cp.Email != "" {
		ek := tenantKey(cp.TenantID, cp.Email)
		if _, exists := s.byEmail[ek]; exists {
			return ErrAccountAlreadyExists
		}
	}
	if cp.Username != "" {
		uk := tenantKey(cp.TenantID, strings.ToLower(cp.Username))
		if _, exists := s.byUsername[uk]; exists {
			return ErrAccountAlreadyExists
		}
	}
	for extKey := range cp.ExternalIdentities {
		xk := tenantKey(cp.TenantID, extKey)
		if _, exists := s.byExternal[xk]; exists {
			return ErrAccountAlreadyExists
		}
	}

	s.accounts[cp.ID] = cp
	if cp.Email != "" {
		s.byEmail[tenantKey(cp.TenantID, cp.Email)] = cp.ID
	}
	if cp.Username != "" {
		s.byUsername[tenantKey(cp.TenantID, strings.ToLower(cp.Username))] = cp.ID
	}
	for extKey := range cp.ExternalIdentities {
		s.byExternal[tenantKey(cp.TenantID, extKey)] = cp.ID
	}
	return nil
}

// GetAccountByID looks up an Account by its unique ID.
func (s *MemoryStore) GetAccountByID(ctx context.Context, id string) (*Account, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	acct, ok := s.accounts[id]
	if !ok {
		return nil, ErrAccountNotFound
	}
	return acct.Clone(), nil
}

// GetAccountByEmail looks up an Account by tenantID and email.
func (s *MemoryStore) GetAccountByEmail(ctx context.Context, tenantID, email string) (*Account, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ek := tenantKey(tenantID, NormalizeEmail(email))
	s.mu.RLock()
	defer s.mu.RUnlock()
	id, ok := s.byEmail[ek]
	if !ok {
		return nil, ErrAccountNotFound
	}
	acct, ok := s.accounts[id]
	if !ok {
		return nil, ErrAccountNotFound
	}
	return acct.Clone(), nil
}

// GetAccountByUsername looks up an Account by tenantID and username.
func (s *MemoryStore) GetAccountByUsername(ctx context.Context, tenantID, username string) (*Account, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	uk := tenantKey(tenantID, strings.ToLower(NormalizeUsername(username)))
	s.mu.RLock()
	defer s.mu.RUnlock()
	id, ok := s.byUsername[uk]
	if !ok {
		return nil, ErrAccountNotFound
	}
	acct, ok := s.accounts[id]
	if !ok {
		return nil, ErrAccountNotFound
	}
	return acct.Clone(), nil
}

// GetAccountByExternalID looks up an Account by tenantID and federated provider key ("issuer|sub").
func (s *MemoryStore) GetAccountByExternalID(ctx context.Context, tenantID, providerKey string) (*Account, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	xk := tenantKey(tenantID, providerKey)
	s.mu.RLock()
	defer s.mu.RUnlock()
	id, ok := s.byExternal[xk]
	if !ok {
		return nil, ErrAccountNotFound
	}
	acct, ok := s.accounts[id]
	if !ok {
		return nil, ErrAccountNotFound
	}
	return acct.Clone(), nil
}

// UpdateAccount updates an existing Account and refreshes secondary lookup indexes.
func (s *MemoryStore) UpdateAccount(ctx context.Context, acct *Account) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if acct == nil || acct.ID == "" {
		return ErrAccountNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	existing, ok := s.accounts[acct.ID]
	if !ok {
		return ErrAccountNotFound
	}

	cp := acct.Clone()
	cp.TenantID = NormalizeTenant(cp.TenantID)
	cp.Email = NormalizeEmail(cp.Email)
	cp.Username = NormalizeUsername(cp.Username)

	if cp.Email != "" {
		ek := tenantKey(cp.TenantID, cp.Email)
		if ownerID, exists := s.byEmail[ek]; exists && ownerID != cp.ID {
			return ErrAccountAlreadyExists
		}
	}
	if cp.Username != "" {
		uk := tenantKey(cp.TenantID, strings.ToLower(cp.Username))
		if ownerID, exists := s.byUsername[uk]; exists && ownerID != cp.ID {
			return ErrAccountAlreadyExists
		}
	}
	for extKey := range cp.ExternalIdentities {
		xk := tenantKey(cp.TenantID, extKey)
		if ownerID, exists := s.byExternal[xk]; exists && ownerID != cp.ID {
			return ErrAccountAlreadyExists
		}
	}

	// Remove old index entries
	if existing.Email != "" {
		delete(s.byEmail, tenantKey(existing.TenantID, existing.Email))
	}
	if existing.Username != "" {
		delete(s.byUsername, tenantKey(existing.TenantID, strings.ToLower(existing.Username)))
	}
	for extKey := range existing.ExternalIdentities {
		delete(s.byExternal, tenantKey(existing.TenantID, extKey))
	}

	// Set new index entries
	s.accounts[cp.ID] = cp
	if cp.Email != "" {
		s.byEmail[tenantKey(cp.TenantID, cp.Email)] = cp.ID
	}
	if cp.Username != "" {
		s.byUsername[tenantKey(cp.TenantID, strings.ToLower(cp.Username))] = cp.ID
	}
	for extKey := range cp.ExternalIdentities {
		s.byExternal[tenantKey(cp.TenantID, extKey)] = cp.ID
	}
	return nil
}

// DeleteAccount removes an Account and its secondary indexes.
func (s *MemoryStore) DeleteAccount(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	existing, ok := s.accounts[id]
	if !ok {
		return ErrAccountNotFound
	}
	delete(s.accounts, id)
	if existing.Email != "" {
		delete(s.byEmail, tenantKey(existing.TenantID, existing.Email))
	}
	if existing.Username != "" {
		delete(s.byUsername, tenantKey(existing.TenantID, strings.ToLower(existing.Username)))
	}
	for extKey := range existing.ExternalIdentities {
		delete(s.byExternal, tenantKey(existing.TenantID, extKey))
	}
	for credID, pk := range s.passkeys {
		if pk.AccountID == id {
			delete(s.passkeys, credID)
		}
	}
	for linkKey, link := range s.oauthLinks {
		if link.AccountID == id {
			delete(s.oauthLinks, linkKey)
		}
	}
	return nil
}

// ListAccounts returns all accounts belonging to tenantID (or all accounts if tenantID == "*").
func (s *MemoryStore) ListAccounts(ctx context.Context, tenantID string) ([]*Account, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	normTenant := NormalizeTenant(tenantID)
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]*Account, 0, len(s.accounts))
	for _, acct := range s.accounts {
		if tenantID == "*" || acct.TenantID == normTenant {
			out = append(out, acct.Clone())
		}
	}
	return out, nil
}

// CompareAndSetMFAStep atomically prevents TOTP code replay within the same time step
// or atomically consumes a single-use recovery code hash.
func (s *MemoryStore) CompareAndSetMFAStep(ctx context.Context, accountID string, step int64, consumeRecoveryHash string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	acct, ok := s.accounts[accountID]
	if !ok {
		return false, ErrAccountNotFound
	}

	if consumeRecoveryHash != "" {
		idx := -1
		for i, h := range acct.MFARecoveryHashes {
			if subtle.ConstantTimeCompare([]byte(h), []byte(consumeRecoveryHash)) == 1 {
				idx = i
				break
			}
		}
		if idx < 0 {
			return false, nil
		}
		acct.MFARecoveryHashes = slices.Delete(acct.MFARecoveryHashes, idx, idx+1)
		acct.UpdatedAt = time.Now().UTC()
		return true, nil
	}

	if step <= acct.MFALastUsedStep {
		return false, nil
	}
	acct.MFALastUsedStep = step
	acct.UpdatedAt = time.Now().UTC()
	return true, nil
}

// RecoveryCodeStore is an optional capability interface implemented by Store backends (including MemoryStore)
// for atomic replacement of an Account's single-use recovery code hashes.
type RecoveryCodeStore interface {
	ReplaceRecoveryCodes(ctx context.Context, accountID string, newHashes []string, updatedAt time.Time) error
}

// ReplaceRecoveryCodes atomically replaces all recovery code hashes on accountID under MemoryStore's write lock.
func (s *MemoryStore) ReplaceRecoveryCodes(ctx context.Context, accountID string, newHashes []string, updatedAt time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	acct, ok := s.accounts[accountID]
	if !ok {
		return ErrAccountNotFound
	}
	acct.MFARecoveryHashes = slices.Clone(newHashes)
	acct.UpdatedAt = updatedAt.UTC()
	return nil
}

// SaveChallenge stores a challenge record indexed by TokenHash.
func (s *MemoryStore) SaveChallenge(ctx context.Context, rec *ChallengeRecord) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if rec == nil || rec.TokenHash == "" {
		return ErrChallengeInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.challenges[rec.TokenHash] = rec.Clone()
	return nil
}

// ConsumeChallenge atomically validates and marks a single-use challenge as consumed.
func (s *MemoryStore) ConsumeChallenge(ctx context.Context, purpose ChallengePurpose, tokenHash string, now time.Time) (*ChallengeRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok := s.challenges[tokenHash]
	if !ok || rec.Purpose != purpose {
		return nil, ErrChallengeInvalid
	}
	if !rec.ConsumedAt.IsZero() {
		return nil, ErrChallengeConsumed
	}
	if !now.Before(rec.ExpiresAt) {
		return nil, ErrChallengeExpired
	}
	rec.ConsumedAt = now.UTC()
	return rec.Clone(), nil
}

// RevokeAccountChallenges invalidates all unconsumed challenges for accountID and purpose.
func (s *MemoryStore) RevokeAccountChallenges(ctx context.Context, accountID string, purpose ChallengePurpose) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	now := time.Now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, rec := range s.challenges {
		if rec.AccountID == accountID && (purpose == "" || rec.Purpose == purpose) && rec.ConsumedAt.IsZero() {
			rec.ConsumedAt = now
		}
	}
	return nil
}

// PruneExpiredChallenges deletes expired or consumed challenges from memory.
func (s *MemoryStore) PruneExpiredChallenges(ctx context.Context, now time.Time) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	removed := 0
	for k, rec := range s.challenges {
		if !rec.ConsumedAt.IsZero() || !now.Before(rec.ExpiresAt) {
			delete(s.challenges, k)
			removed++
		}
	}
	return removed, nil
}

// SaveAPIKey stores an APIKeyRecord.
func (s *MemoryStore) SaveAPIKey(ctx context.Context, rec *APIKeyRecord) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if rec == nil || rec.ID == "" || rec.SecretHash == "" {
		return ErrTokenInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := rec.Clone()
	s.apiKeys[rec.ID] = cp
	touch := &atomic.Int64{}
	if !cp.LastUsedAt.IsZero() {
		touch.Store(cp.LastUsedAt.UTC().UnixNano())
	}
	s.apiKeyTouches[rec.ID] = touch
	return nil
}

// GetAPIKeyByID retrieves an APIKeyRecord by its ID.
func (s *MemoryStore) GetAPIKeyByID(ctx context.Context, id string) (*APIKeyRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	rec, ok := s.apiKeys[id]
	touch := s.apiKeyTouches[id]
	var cp *APIKeyRecord
	if ok {
		cp = rec.Clone()
	}
	s.mu.RUnlock()
	if !ok {
		return nil, ErrTokenInvalid
	}
	if touch != nil {
		if ns := touch.Load(); ns > 0 {
			cp.LastUsedAt = time.Unix(0, ns).UTC()
		}
	}
	return cp, nil
}

// TouchAPIKey updates LastUsedAt for an API key using an RLock + atomic Int64 store (zero write-lock serialization).
func (s *MemoryStore) TouchAPIKey(ctx context.Context, id string, usedAt time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.RLock()
	_, ok := s.apiKeys[id]
	touch := s.apiKeyTouches[id]
	s.mu.RUnlock()
	if !ok {
		return ErrTokenInvalid
	}
	if touch != nil {
		touch.Store(usedAt.UTC().UnixNano())
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.apiKeys[id]
	if !ok {
		return ErrTokenInvalid
	}
	rec.LastUsedAt = usedAt.UTC()
	return nil
}

// RevokeAPIKey marks an API key as revoked.
func (s *MemoryStore) RevokeAPIKey(ctx context.Context, id string, revokedAt time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.apiKeys[id]
	if !ok {
		return ErrTokenInvalid
	}
	if rec.RevokedAt.IsZero() {
		rec.RevokedAt = revokedAt.UTC()
	}
	return nil
}

// RevokeAllAccountAPIKeys revokes all active API keys belonging to accountID.
func (s *MemoryStore) RevokeAllAccountAPIKeys(ctx context.Context, accountID string, revokedAt time.Time) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for _, rec := range s.apiKeys {
		if rec.AccountID == accountID && rec.RevokedAt.IsZero() {
			rec.RevokedAt = revokedAt.UTC()
			count++
		}
	}
	return count, nil
}

// ListAccountAPIKeys returns all API keys belonging to accountID.
func (s *MemoryStore) ListAccountAPIKeys(ctx context.Context, accountID string) ([]*APIKeyRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []*APIKeyRecord
	for id, rec := range s.apiKeys {
		if rec.AccountID == accountID {
			cp := rec.Clone()
			if touch := s.apiKeyTouches[id]; touch != nil {
				if ns := touch.Load(); ns > 0 {
					cp.LastUsedAt = time.Unix(0, ns).UTC()
				}
			}
			out = append(out, cp)
		}
	}
	return out, nil
}

// SaveRememberSeries stores a split selector/validator persistent login series.
func (s *MemoryStore) SaveRememberSeries(ctx context.Context, rec *RememberSeriesRecord) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if rec == nil || rec.Selector == "" || rec.ValidatorHash == "" {
		return ErrTokenInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rememberMap[rec.Selector] = rec.Clone()
	return nil
}

// GetRememberSeries retrieves a persistent login series by selector.
func (s *MemoryStore) GetRememberSeries(ctx context.Context, selector string) (*RememberSeriesRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.rememberMap[selector]
	if !ok {
		return nil, ErrTokenInvalid
	}
	return rec.Clone(), nil
}

// RotateRememberSeries atomically verifies the current validator hash and rotates to newValidatorHash.
// If the selector exists and is unexpired, but expectedValidatorHash does not match, it deletes
// all remember series for the account and returns ErrRememberTokenTheft.
func (s *MemoryStore) RotateRememberSeries(ctx context.Context, selector, expectedValidatorHash, newValidatorHash string, now, newExpiresAt time.Time) (*RememberSeriesRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok := s.rememberMap[selector]
	if !ok {
		return nil, ErrTokenInvalid
	}
	if !now.Before(rec.ExpiresAt) {
		delete(s.rememberMap, selector)
		return nil, ErrTokenExpired
	}
	if subtle.ConstantTimeCompare([]byte(rec.ValidatorHash), []byte(expectedValidatorHash)) != 1 {
		// Possible token theft! Purge all remember-me tokens for this account.
		victimAccount := rec.AccountID
		for sel, entry := range s.rememberMap {
			if entry.AccountID == victimAccount {
				delete(s.rememberMap, sel)
			}
		}
		return nil, ErrRememberTokenTheft
	}

	rec.PreviousValidatorHash = rec.ValidatorHash
	rec.ValidatorHash = newValidatorHash
	rec.LastRotatedAt = now.UTC()
	if !newExpiresAt.IsZero() {
		rec.ExpiresAt = newExpiresAt.UTC()
	}
	return rec.Clone(), nil
}

// DeleteRememberSeries deletes a persistent login series by selector.
func (s *MemoryStore) DeleteRememberSeries(ctx context.Context, selector string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.rememberMap, selector)
	return nil
}

// DeleteAllAccountRememberSeries deletes all persistent login series for accountID.
func (s *MemoryStore) DeleteAllAccountRememberSeries(ctx context.Context, accountID string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for sel, rec := range s.rememberMap {
		if rec.AccountID == accountID {
			delete(s.rememberMap, sel)
			count++
		}
	}
	return count, nil
}

func randomHexID(numBytes int) (string, error) {
	b := make([]byte, numBytes)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func randomBase64URL(numBytes int) (string, error) {
	b := make([]byte, numBytes)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func sha256Hex(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// MarshalJSON ensures Principal serializes cleanly without exposing internal state.
func (p Principal) MarshalJSON() ([]byte, error) {
	type Alias Principal
	return json.Marshal(Alias(p))
}
