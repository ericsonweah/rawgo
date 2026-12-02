package jwt

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Claims provides a batteries-included, strongly-typed JWT claim structure
// embedding RegisteredClaims alongside standard application identity, session,
// role, scope, tenant, and token-family attributes.
//
// Callers are free to use Claims or define their own custom struct T with
// Sign[T] and Verify[T].
type Claims struct {
	RegisteredClaims
	Roles       []string          `json:"roles,omitempty"`
	Scopes      []string          `json:"scopes,omitempty"`
	Permissions []string          `json:"perms,omitempty"`
	SessionID   string            `json:"sid,omitempty"`
	TenantID    string            `json:"tid,omitempty"`
	FamilyID    string            `json:"fid,omitempty"`
	Actor       *ActorClaim       `json:"act,omitempty"`
	MayAct      *MayActClaim      `json:"may_act,omitempty"`
	Metadata    map[string]string `json:"meta,omitempty"`
}

// HasScope reports whether c.Scopes contains the requested scope.
func (c Claims) HasScope(scope string) bool {
	for _, s := range c.Scopes {
		if constantTimeStringEqual(s, scope) {
			return true
		}
	}
	return false
}

// HasRole reports whether c.Roles contains the requested role.
func (c Claims) HasRole(role string) bool {
	for _, r := range c.Roles {
		if constantTimeStringEqual(r, role) {
			return true
		}
	}
	return false
}

// TokenPair represents an issued access-token and refresh-token bundle.
type TokenPair struct {
	AccessToken      string    `json:"access_token"`
	RefreshToken     string    `json:"refresh_token"`
	TokenType        string    `json:"token_type"`
	ExpiresIn        int64     `json:"expires_in"`
	AccessExpiresAt  time.Time `json:"access_expires_at"`
	RefreshExpiresAt time.Time `json:"refresh_expires_at"`
	AccessJTI        string    `json:"access_jti"`
	RefreshJTI       string    `json:"refresh_jti"`
	FamilyID         string    `json:"family_id"`
}

// MemoryRevocationList provides an in-memory, concurrency-safe JTI and subject
// revocation tracker suitable for single-node deployments or testing.
type MemoryRevocationList struct {
	mu            sync.RWMutex
	revokedJTIs   map[string]time.Time // jti -> token expiration time
	subjectCutoff map[string]time.Time // sub -> revoke all tokens issued before cutoff
}

// NewMemoryRevocationList creates an empty MemoryRevocationList.
func NewMemoryRevocationList() *MemoryRevocationList {
	return &MemoryRevocationList{
		revokedJTIs:   make(map[string]time.Time),
		subjectCutoff: make(map[string]time.Time),
	}
}

// RevokeJTI marks a specific token ID (jti) as revoked until its expiration time.
func (r *MemoryRevocationList) RevokeJTI(jti string, expiresAt time.Time) {
	if r == nil || jti == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.revokedJTIs[jti] = expiresAt
}

// RevokeSubjectBefore revokes all tokens for subject issued at or before cutoff.
func (r *MemoryRevocationList) RevokeSubjectBefore(subject string, cutoff time.Time) {
	if r == nil || subject == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.subjectCutoff[subject] = cutoff.UTC()
}

// Prune removes expired JTI entries as of now and returns the number of entries removed.
func (r *MemoryRevocationList) Prune(now time.Time) int {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	removed := 0
	for jti, exp := range r.revokedJTIs {
		if !exp.IsZero() && !now.Before(exp) {
			delete(r.revokedJTIs, jti)
			removed++
		}
	}
	return removed
}

// Check satisfies ValidationPolicy.RevocationChecker.
func (r *MemoryRevocationList) Check(_ context.Context, _ Header, claims RegisteredClaims) error {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()

	if claims.ID != "" {
		if _, revoked := r.revokedJTIs[claims.ID]; revoked {
			return wrapClaimError(ErrTokenRevoked, "jti", "token ID has been revoked")
		}
	}
	if claims.Subject != "" {
		if cutoff, exists := r.subjectCutoff[claims.Subject]; exists {
			if claims.IssuedAt == nil || !claims.IssuedAt.Time.After(cutoff) {
				return wrapClaimError(ErrTokenRevoked, "sub", "subject tokens issued before cutoff are revoked")
			}
		}
	}
	return nil
}

// RefreshReuseDetector tracks refresh token families so that single-use refresh
// token rotation immediately detects replay of an already-rotated refresh token
// and revokes the entire token family (RFC 6819 / OAuth 2.0 Security BCP).
type RefreshReuseDetector struct {
	mu              sync.Mutex
	activeByFamily  map[string]string // familyID -> current valid refresh JTI
	consumedToFam   map[string]string // consumed refresh JTI -> familyID
	revokedFamilies map[string]struct{}
}

// NewRefreshReuseDetector creates a concurrency-safe RefreshReuseDetector.
func NewRefreshReuseDetector() *RefreshReuseDetector {
	return &RefreshReuseDetector{
		activeByFamily:  make(map[string]string),
		consumedToFam:   make(map[string]string),
		revokedFamilies: make(map[string]struct{}),
	}
}

// RegisterIssued records the initial or rotated active refresh JTI for familyID.
func (d *RefreshReuseDetector) RegisterIssued(familyID, refreshJTI string) {
	if d == nil || familyID == "" || refreshJTI == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.activeByFamily[familyID] = refreshJTI
}

// ConsumeAndRotate marks currentJTI as consumed and transitions familyID to nextJTI.
// If currentJTI was already consumed (replay!) or the family is revoked, the entire
// family is permanently revoked and ErrRefreshTokenReused is returned.
func (d *RefreshReuseDetector) ConsumeAndRotate(familyID, currentJTI, nextJTI string) error {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()

	if _, revoked := d.revokedFamilies[familyID]; revoked {
		return ErrRefreshTokenReused
	}
	if fam, wasConsumed := d.consumedToFam[currentJTI]; wasConsumed {
		d.revokedFamilies[fam] = struct{}{}
		delete(d.activeByFamily, fam)
		return ErrRefreshTokenReused
	}
	activeJTI, exists := d.activeByFamily[familyID]
	if exists && activeJTI != currentJTI {
		d.revokedFamilies[familyID] = struct{}{}
		delete(d.activeByFamily, familyID)
		return ErrRefreshTokenReused
	}
	d.consumedToFam[currentJTI] = familyID
	d.activeByFamily[familyID] = nextJTI
	return nil
}

// IsFamilyRevoked reports whether familyID has been revoked due to token replay.
func (d *RefreshReuseDetector) IsFamilyRevoked(familyID string) bool {
	if d == nil || familyID == "" {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	_, revoked := d.revokedFamilies[familyID]
	return revoked
}

// ManagerConfig configures a high-level JWT Manager for issuing, rotating, and
// verifying access and refresh tokens.
type ManagerConfig struct {
	KeyRing              *KeyRing
	VerificationSource   KeySource // Optional; defaults to KeyRing
	Issuer               string
	Audience             string
	AccessTTL            time.Duration
	RefreshTTL           time.Duration
	ClockSkew            time.Duration
	AllowedAlgorithms    []Algorithm
	RevocationList       *MemoryRevocationList
	RefreshReuseDetector *RefreshReuseDetector
	Now                  func() time.Time
}

// Manager coordinates token issuance, verification, refresh rotation, and HTTP
// Bearer middleware using a KeyRing or KeySource.
type Manager struct {
	ring         *KeyRing
	source       KeySource
	issuer       string
	audience     string
	accessTTL    time.Duration
	refreshTTL   time.Duration
	clockSkew    time.Duration
	allowedAlgs  []Algorithm
	revocations  *MemoryRevocationList
	reuseTracker *RefreshReuseDetector
	nowFn        func() time.Time
}

// NewManager validates cfg and constructs a Manager.
func NewManager(cfg ManagerConfig) (*Manager, error) {
	if cfg.KeyRing == nil && cfg.VerificationSource == nil {
		return nil, wrapError(ErrInvalidKey, "Manager requires a KeyRing or VerificationSource")
	}
	source := cfg.VerificationSource
	if source == nil {
		source = cfg.KeyRing
	}
	accessTTL := cfg.AccessTTL
	if accessTTL <= 0 {
		accessTTL = 15 * time.Minute
	}
	refreshTTL := cfg.RefreshTTL
	if refreshTTL <= 0 {
		refreshTTL = 7 * 24 * time.Hour
	}
	clockSkew := cfg.ClockSkew
	if clockSkew < 0 {
		clockSkew = 0
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	allowed := append([]Algorithm(nil), cfg.AllowedAlgorithms...)
	if len(allowed) == 0 && cfg.KeyRing != nil && cfg.KeyRing.Primary() != nil {
		allowed = []Algorithm{cfg.KeyRing.Primary().Alg}
	}

	return &Manager{
		ring:         cfg.KeyRing,
		source:       source,
		issuer:       cfg.Issuer,
		audience:     cfg.Audience,
		accessTTL:    accessTTL,
		refreshTTL:   refreshTTL,
		clockSkew:    clockSkew,
		allowedAlgs:  allowed,
		revocations:  cfg.RevocationList,
		reuseTracker: cfg.RefreshReuseDetector,
		nowFn:        nowFn,
	}, nil
}

// KeyRing returns the underlying KeyRing (if configured).
func (m *Manager) KeyRing() *KeyRing {
	if m == nil {
		return nil
	}
	return m.ring
}

// AccessPolicy returns the ValidationPolicy used by the Manager for access tokens.
func (m *Manager) AccessPolicy() ValidationPolicy {
	p := ValidationPolicy{
		AllowedAlgorithms:      append([]Algorithm(nil), m.allowedAlgs...),
		Issuer:                 m.issuer,
		Audience:               m.audience,
		ExpectedPurpose:        PurposeAccess,
		RequireExpiresAt:       true,
		RequireIssuedAt:        true,
		DisallowFutureIssuedAt: true,
		ClockSkew:              m.clockSkew,
		Now:                    m.nowFn,
	}
	if m.revocations != nil {
		p.RevocationChecker = m.revocations.Check
	}
	return p
}

// RefreshPolicy returns the ValidationPolicy used by the Manager for refresh tokens.
func (m *Manager) RefreshPolicy() ValidationPolicy {
	p := ValidationPolicy{
		AllowedAlgorithms:      append([]Algorithm(nil), m.allowedAlgs...),
		Issuer:                 m.issuer,
		Audience:               m.audience,
		ExpectedPurpose:        PurposeRefresh,
		RequiredClaims:         []string{"jti", "sub"},
		RequireExpiresAt:       true,
		RequireIssuedAt:        true,
		DisallowFutureIssuedAt: true,
		ClockSkew:              m.clockSkew,
		Now:                    m.nowFn,
	}
	if m.revocations != nil {
		p.RevocationChecker = m.revocations.Check
	}
	return p
}

// IssueAccessToken signs an access token with PurposeAccess ("tu": "access")
// for subject and optional custom claim mutations.
func (m *Manager) IssueAccessToken(subject string, customize func(*Claims)) (string, Claims, error) {
	if m == nil || m.ring == nil || m.ring.Primary() == nil {
		return "", Claims{}, wrapError(ErrInvalidKey, "Manager has no primary signing key")
	}
	if strings.TrimSpace(subject) == "" {
		return "", Claims{}, wrapClaimError(ErrMissingRequiredClaim, "sub", "subject is required")
	}
	now := m.nowFn().UTC()
	jti, err := generateRandomID(16)
	if err != nil {
		return "", Claims{}, err
	}
	var aud ClaimStrings
	if m.audience != "" {
		aud = ClaimStrings{m.audience}
	}
	claims := Claims{
		RegisteredClaims: RegisteredClaims{
			Issuer:    m.issuer,
			Subject:   subject,
			Audience:  aud,
			IssuedAt:  NewNumericDate(now),
			NotBefore: NewNumericDate(now),
			ExpiresAt: NewNumericDate(now.Add(m.accessTTL)),
			ID:        jti,
			Purpose:   PurposeAccess,
		},
	}
	if customize != nil {
		customize(&claims)
	}
	// Ensure purpose stays PurposeAccess.
	claims.Purpose = PurposeAccess

	tok, err := Sign(claims, m.ring.Primary())
	if err != nil {
		return "", Claims{}, err
	}
	return tok, claims, nil
}

// IssueTokenPair issues a coordinated AccessToken and RefreshToken sharing a
// new FamilyID and registers the refresh token with the RefreshReuseDetector (if configured).
func (m *Manager) IssueTokenPair(subject string, roles, scopes []string) (TokenPair, error) {
	familyID, err := generateRandomID(16)
	if err != nil {
		return TokenPair{}, err
	}
	return m.issueTokenPairWithFamily(subject, familyID, roles, scopes, "")
}

func (m *Manager) issueTokenPairWithFamily(subject, familyID string, roles, scopes []string, prevRefreshJTI string) (TokenPair, error) {
	if m == nil || m.ring == nil || m.ring.Primary() == nil {
		return TokenPair{}, wrapError(ErrInvalidKey, "Manager has no primary signing key")
	}
	if strings.TrimSpace(subject) == "" {
		return TokenPair{}, wrapClaimError(ErrMissingRequiredClaim, "sub", "subject is required")
	}

	now := m.nowFn().UTC()
	accessJTI, err := generateRandomID(16)
	if err != nil {
		return TokenPair{}, err
	}
	refreshJTI, err := generateRandomID(16)
	if err != nil {
		return TokenPair{}, err
	}

	if m.reuseTracker != nil {
		if prevRefreshJTI == "" {
			m.reuseTracker.RegisterIssued(familyID, refreshJTI)
		} else {
			if err := m.reuseTracker.ConsumeAndRotate(familyID, prevRefreshJTI, refreshJTI); err != nil {
				return TokenPair{}, err
			}
		}
	}

	var aud ClaimStrings
	if m.audience != "" {
		aud = ClaimStrings{m.audience}
	}

	accessExp := now.Add(m.accessTTL)
	accessClaims := Claims{
		RegisteredClaims: RegisteredClaims{
			Issuer:    m.issuer,
			Subject:   subject,
			Audience:  aud,
			IssuedAt:  NewNumericDate(now),
			NotBefore: NewNumericDate(now),
			ExpiresAt: NewNumericDate(accessExp),
			ID:        accessJTI,
			Purpose:   PurposeAccess,
		},
		Roles:    append([]string(nil), roles...),
		Scopes:   append([]string(nil), scopes...),
		FamilyID: familyID,
	}
	accessToken, err := Sign(accessClaims, m.ring.Primary())
	if err != nil {
		return TokenPair{}, err
	}

	refreshExp := now.Add(m.refreshTTL)
	refreshClaims := Claims{
		RegisteredClaims: RegisteredClaims{
			Issuer:    m.issuer,
			Subject:   subject,
			Audience:  aud,
			IssuedAt:  NewNumericDate(now),
			NotBefore: NewNumericDate(now),
			ExpiresAt: NewNumericDate(refreshExp),
			ID:        refreshJTI,
			Purpose:   PurposeRefresh,
		},
		FamilyID: familyID,
	}
	refreshToken, err := Sign(refreshClaims, m.ring.Primary())
	if err != nil {
		return TokenPair{}, err
	}

	return TokenPair{
		AccessToken:      accessToken,
		RefreshToken:     refreshToken,
		TokenType:        "Bearer",
		ExpiresIn:        int64(m.accessTTL.Seconds()),
		AccessExpiresAt:  accessExp,
		RefreshExpiresAt: refreshExp,
		AccessJTI:        accessJTI,
		RefreshJTI:       refreshJTI,
		FamilyID:         familyID,
	}, nil
}

// RotateTokenPair verifies refreshToken as a PurposeRefresh token, checks for
// refresh token replay (revoking the entire token family if reuse is detected),
// and issues a fresh TokenPair.
func (m *Manager) RotateTokenPair(ctx context.Context, refreshToken string, roles, scopes []string) (TokenPair, error) {
	verified, err := m.VerifyRefreshToken(ctx, refreshToken)
	if err != nil {
		return TokenPair{}, err
	}
	familyID := verified.Claims.FamilyID
	if familyID == "" {
		familyID = verified.Registered.ID
	}
	pair, err := m.issueTokenPairWithFamily(verified.Registered.Subject, familyID, roles, scopes, verified.Registered.ID)
	if err != nil {
		return TokenPair{}, err
	}
	if m.revocations != nil && verified.Registered.ExpiresAt != nil {
		m.revocations.RevokeJTI(verified.Registered.ID, verified.Registered.ExpiresAt.Time)
	}
	return pair, nil
}

// VerifyAccessToken verifies and validates an access token (enforcing PurposeAccess)
// and checks whether its token family has been revoked.
func (m *Manager) VerifyAccessToken(ctx context.Context, token string) (*VerifiedToken[Claims], error) {
	if m == nil {
		return nil, wrapError(ErrInvalidKey, "Manager is nil")
	}
	verified, err := VerifyContext[Claims](ctx, token, m.source, m.AccessPolicy())
	if err != nil {
		return nil, err
	}
	if m.reuseTracker != nil && verified.Claims.FamilyID != "" {
		if m.reuseTracker.IsFamilyRevoked(verified.Claims.FamilyID) {
			return nil, ErrTokenRevoked
		}
	}
	return verified, nil
}

// VerifyRefreshToken verifies and validates a refresh token (enforcing PurposeRefresh).
func (m *Manager) VerifyRefreshToken(ctx context.Context, token string) (*VerifiedToken[Claims], error) {
	if m == nil {
		return nil, wrapError(ErrInvalidKey, "Manager is nil")
	}
	return VerifyContext[Claims](ctx, token, m.source, m.RefreshPolicy())
}

type verifiedContextKey struct{}

// WithVerifiedClaims attaches a *VerifiedToken[Claims] to ctx.
func WithVerifiedClaims(ctx context.Context, vt *VerifiedToken[Claims]) context.Context {
	return context.WithValue(ctx, verifiedContextKey{}, vt)
}

// ClaimsFromContext retrieves the *VerifiedToken[Claims] stored by BearerMiddleware.
func ClaimsFromContext(ctx context.Context) (*VerifiedToken[Claims], bool) {
	if ctx == nil {
		return nil, false
	}
	vt, ok := ctx.Value(verifiedContextKey{}).(*VerifiedToken[Claims])
	return vt, ok && vt != nil
}

// ExtractBearerToken extracts a compact JWT from an HTTP "Authorization: Bearer <token>"
// request header per RFC 6750 Section 2.1.
func ExtractBearerToken(r *http.Request) (string, error) {
	if r == nil {
		return "", wrapError(ErrMalformedToken, "request is nil")
	}
	authValues := r.Header.Values("Authorization")
	if len(authValues) == 0 {
		return "", wrapError(ErrMalformedToken, "missing Authorization header")
	}
	if len(authValues) > 1 {
		return "", wrapError(ErrMalformedToken, "multiple Authorization headers are disallowed")
	}
	raw := strings.TrimSpace(authValues[0])
	const prefix = "Bearer "
	if len(raw) <= len(prefix) || !strings.EqualFold(raw[:len(prefix)], prefix) {
		return "", wrapError(ErrMalformedToken, "Authorization header must use Bearer scheme")
	}
	tok := strings.TrimSpace(raw[len(prefix):])
	if tok == "" || strings.ContainsAny(tok, " \t\r\n") {
		return "", wrapError(ErrMalformedToken, "Bearer token contains whitespace or is empty")
	}
	return tok, nil
}

// BearerMiddleware returns standard net/http middleware that authenticates
// incoming requests using Authorization: Bearer <token>, verifies the token via
// m.VerifyAccessToken, and populates the request context with *VerifiedToken[Claims].
func (m *Manager) BearerMiddleware(onError func(http.ResponseWriter, *http.Request, error)) func(http.Handler) http.Handler {
	if onError == nil {
		onError = defaultBearerErrorHandler
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tok, err := ExtractBearerToken(r)
			if err != nil {
				onError(w, r, err)
				return
			}
			verified, err := m.VerifyAccessToken(r.Context(), tok)
			if err != nil {
				onError(w, r, err)
				return
			}
			next.ServeHTTP(w, r.WithContext(WithVerifiedClaims(r.Context(), verified)))
		})
	}
}

// RequireScopes returns net/http middleware that enforces that the verified
// token in r.Context() contains every listed scope.
func RequireScopes(requiredScopes ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			vt, ok := ClaimsFromContext(r.Context())
			if !ok {
				defaultBearerErrorHandler(w, r, ErrMalformedToken)
				return
			}
			for _, scope := range requiredScopes {
				if !vt.Claims.HasScope(scope) {
					w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer error="insufficient_scope", scope=%q`, scope))
					http.Error(w, ErrInsufficientScope.Error(), http.StatusForbidden)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

func defaultBearerErrorHandler(w http.ResponseWriter, _ *http.Request, _ error) {
	w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
	w.Header().Set("Cache-Control", "no-store")
	http.Error(w, "Unauthorized", http.StatusUnauthorized)
}

func generateRandomID(numBytes int) (string, error) {
	if numBytes <= 0 {
		numBytes = 16
	}
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
