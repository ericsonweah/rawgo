package jwt

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// JWKSRotationVersion identifies the RFC 7638 JWK thumbprint, 4-state RotatingKeySet,
// and RFC 7800 / RFC 9449 Proof-of-Possession capability generation.
const JWKSRotationVersion = "0.2.0"

var (
	// ErrRotationKeyRevoked is returned when resolving or promoting a revoked key in a RotatingKeySet.
	ErrRotationKeyRevoked = errors.New("jwt: rotating key has been revoked")

	// ErrPoPBindingMissing is returned when verifying a PoP-protected token that lacks a cnf claim.
	ErrPoPBindingMissing = errors.New("jwt: access token missing Proof-of-Possession cnf binding")

	// ErrPoPVerificationFailed is returned when a PoP proof JWT or mTLS client certificate fails binding checks.
	ErrPoPVerificationFailed = errors.New("jwt: Proof-of-Possession verification failed")

	// ErrPoPReplayDetected is returned when a DPoP proof jti has already been consumed within the replay window.
	ErrPoPReplayDetected = errors.New("jwt: Proof-of-Possession proof JTI replay detected")
)

// ComputeRFC7638Thumbprint computes the canonical RFC 7638 SHA-256 JWK thumbprint
// (base64url without padding) over the lexicographically ordered required members of jwk.
func ComputeRFC7638Thumbprint(jwk JWK) (string, error) {
	return jwk.Thumbprint()
}

// ComputeKeyThumbprint computes the RFC 7638 SHA-256 thumbprint for a *Key.
func ComputeKeyThumbprint(k *Key) (string, error) {
	return k.Thumbprint()
}

// ComputeX509CertThumbprintS256 computes the RFC 8705 x5t#S256 SHA-256 thumbprint
// (base64url without padding) of an X.509 client certificate's raw DER bytes.
func ComputeX509CertThumbprintS256(cert *x509.Certificate) (string, error) {
	if cert == nil || len(cert.Raw) == 0 {
		return "", wrapError(ErrInvalidKey, "X.509 certificate has empty raw DER")
	}
	sum := sha256.Sum256(cert.Raw)
	return base64.RawURLEncoding.EncodeToString(sum[:]), nil
}

// RotationKeyState represents the lifecycle phase of a key inside a RotatingKeySet.
type RotationKeyState string

const (
	// KeyStateStaged indicates the key is pre-published in PublicJWKS() so verifiers warm caches before signing cutover.
	KeyStateStaged RotationKeyState = "staged"
	// KeyStateActive indicates the key signs newly issued tokens and verifies existing tokens.
	KeyStateActive RotationKeyState = "active"
	// KeyStateVerifyGrace indicates the key no longer signs new tokens, but remains in PublicJWKS() and verifies tokens until GraceUntil.
	KeyStateVerifyGrace RotationKeyState = "verify_grace"
	// KeyStateRevoked indicates the key has been emergency-revoked, zeroized, and excluded from PublicJWKS() and verification.
	KeyStateRevoked RotationKeyState = "revoked"
)

type rotatingKeySlot struct {
	key        *Key
	state      RotationKeyState
	stagedAt   time.Time
	promotedAt time.Time
	graceUntil time.Time
	revokedAt  time.Time
}

// RotatingKeySet orchestrates zero-downtime 4-state cryptographic key rotation
// (Staged -> Active -> VerifyGrace -> Revoked) and implements KeySource for Verify/VerifyContext.
type RotatingKeySet struct {
	mu        sync.RWMutex
	activeKID string
	slots     map[string]*rotatingKeySlot
	nowFn     func() time.Time
}

// NewRotatingKeySet initializes a RotatingKeySet with an initial Active signing key.
// If active.KID is empty, its RFC 7638 SHA-256 thumbprint is assigned automatically.
func NewRotatingKeySet(active *Key) (*RotatingKeySet, error) {
	if active == nil || !active.CanSign() {
		return nil, wrapError(ErrInvalidKey, "NewRotatingKeySet requires a non-nil signing-capable active key")
	}
	cloned := *active
	if strings.TrimSpace(cloned.KID) == "" {
		tp, err := cloned.Thumbprint()
		if err != nil {
			return nil, err
		}
		cloned.KID = tp
	}
	now := time.Now().UTC()
	rks := &RotatingKeySet{
		activeKID: cloned.KID,
		slots: map[string]*rotatingKeySlot{
			cloned.KID: {
				key:        &cloned,
				state:      KeyStateActive,
				stagedAt:   now,
				promotedAt: now,
			},
		},
		nowFn: time.Now,
	}
	return rks, nil
}

// SetClock overrides the clock used during ResolveVerificationKeys (useful for deterministic tests).
func (rks *RotatingKeySet) SetClock(nowFn func() time.Time) {
	if rks == nil || nowFn == nil {
		return
	}
	rks.mu.Lock()
	rks.nowFn = nowFn
	rks.mu.Unlock()
}

// StageKey registers next in KeyStateStaged so downstream JWKS consumers cache its public key
// prior to PromoteStaged cutover. If next.KID is empty, its RFC 7638 thumbprint is assigned.
func (rks *RotatingKeySet) StageKey(next *Key) (string, error) {
	if rks == nil || next == nil || !next.CanSign() {
		return "", wrapError(ErrInvalidKey, "StageKey requires a non-nil signing-capable key")
	}
	cloned := *next
	if strings.TrimSpace(cloned.KID) == "" {
		tp, err := cloned.Thumbprint()
		if err != nil {
			return "", err
		}
		cloned.KID = tp
	}
	rks.mu.Lock()
	defer rks.mu.Unlock()
	if existing, exists := rks.slots[cloned.KID]; exists && existing.state == KeyStateRevoked {
		return "", ErrRotationKeyRevoked
	}
	rks.slots[cloned.KID] = &rotatingKeySlot{
		key:      &cloned,
		state:    KeyStateStaged,
		stagedAt: rks.nowFn().UTC(),
	}
	return cloned.KID, nil
}

// PromoteStaged atomically promotes a Staged key to KeyStateActive and transitions the
// previous Active key into KeyStateVerifyGrace for graceWindow starting at now.
func (rks *RotatingKeySet) PromoteStaged(kid string, graceWindow time.Duration, now time.Time) error {
	if rks == nil {
		return wrapError(ErrInvalidKey, "nil RotatingKeySet")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	rks.mu.Lock()
	defer rks.mu.Unlock()

	target, ok := rks.slots[kid]
	if !ok {
		return ErrKeyNotFound
	}
	if target.state == KeyStateRevoked {
		return ErrRotationKeyRevoked
	}
	if target.state != KeyStateStaged && target.state != KeyStateActive {
		return wrapError(ErrInvalidKey, fmt.Sprintf("cannot promote key %q from state %q", kid, target.state))
	}

	if rks.activeKID != "" && rks.activeKID != kid {
		if prev, exists := rks.slots[rks.activeKID]; exists && prev.state == KeyStateActive {
			graceCopy := *prev.key
			graceCopy.VerifyOnly = true
			if graceWindow > 0 {
				prev.graceUntil = now.Add(graceWindow)
				graceCopy.ExpiresAt = prev.graceUntil
			} else {
				prev.graceUntil = now
				graceCopy.ExpiresAt = now
			}
			prev.key = &graceCopy
			prev.state = KeyStateVerifyGrace
		}
	}

	target.state = KeyStateActive
	target.promotedAt = now
	rks.activeKID = kid
	return nil
}

// RevokeKey immediately transitions kid to KeyStateRevoked, wipes its private/secret
// bytes in memory, removes it from PublicJWKS(), and rejects all tokens signed by it.
func (rks *RotatingKeySet) RevokeKey(kid string) error {
	if rks == nil {
		return wrapError(ErrInvalidKey, "nil RotatingKeySet")
	}
	rks.mu.Lock()
	defer rks.mu.Unlock()

	slot, ok := rks.slots[kid]
	if !ok {
		return ErrKeyNotFound
	}
	slot.key.Zero()
	slot.state = KeyStateRevoked
	slot.revokedAt = rks.nowFn().UTC()
	if rks.activeKID == kid {
		rks.activeKID = ""
	}
	return nil
}

// KeyState returns the current RotationKeyState of kid.
func (rks *RotatingKeySet) KeyState(kid string) (RotationKeyState, bool) {
	if rks == nil {
		return "", false
	}
	rks.mu.RLock()
	defer rks.mu.RUnlock()
	slot, ok := rks.slots[kid]
	if !ok {
		return "", false
	}
	return slot.state, true
}

// ActiveSigningKey returns the current KeyStateActive signing key.
func (rks *RotatingKeySet) ActiveSigningKey() (*Key, error) {
	if rks == nil {
		return nil, wrapError(ErrInvalidKey, "nil RotatingKeySet")
	}
	rks.mu.RLock()
	defer rks.mu.RUnlock()
	if rks.activeKID == "" {
		return nil, ErrKeyNotFound
	}
	slot, ok := rks.slots[rks.activeKID]
	if !ok || slot.state != KeyStateActive {
		return nil, ErrKeyNotFound
	}
	return slot.key, nil
}

// Sign issues a compact JWS signed with the current ActiveSigningKey.
func (rks *RotatingKeySet) Sign(claims any, opts ...SignOptions) (string, error) {
	active, err := rks.ActiveSigningKey()
	if err != nil {
		return "", err
	}
	var o SignOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	return SignWithOptions(claims, active, o)
}

// PublicJWKS exports all asymmetric keys currently in Active, Staged, or unexpired VerifyGrace
// states for /.well-known/jwks.json publication. Revoked and expired-grace keys are excluded.
func (rks *RotatingKeySet) PublicJWKS(now time.Time) (JWKS, error) {
	if rks == nil {
		return JWKS{}, wrapError(ErrInvalidKey, "nil RotatingKeySet")
	}
	if now.IsZero() {
		now = rks.nowFn().UTC()
	} else {
		now = now.UTC()
	}

	rks.mu.RLock()
	defer rks.mu.RUnlock()

	type orderedJWK struct {
		rank int
		kid  string
		jwk  JWK
	}
	var items []orderedJWK
	for kid, slot := range rks.slots {
		if slot.state == KeyStateRevoked {
			continue
		}
		if slot.state == KeyStateVerifyGrace && !slot.graceUntil.IsZero() && !now.Before(slot.graceUntil) {
			continue
		}
		if !slot.key.Alg.IsAsymmetric() {
			continue
		}
		pub, err := slot.key.PublicJWK()
		if err != nil {
			return JWKS{}, err
		}
		rank := 2
		switch slot.state {
		case KeyStateActive:
			rank = 0
		case KeyStateStaged:
			rank = 1
		}
		items = append(items, orderedJWK{rank: rank, kid: kid, jwk: pub})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].rank != items[j].rank {
			return items[i].rank < items[j].rank
		}
		return items[i].kid < items[j].kid
	})
	out := JWKS{Keys: make([]JWK, len(items))}
	for i, it := range items {
		out.Keys[i] = it.jwk
	}
	return out, nil
}

// ResolveVerificationKeys implements KeySource for Verify and VerifyContext.
func (rks *RotatingKeySet) ResolveVerificationKeys(_ context.Context, hdr Header) ([]*Key, error) {
	if rks == nil {
		return nil, wrapError(ErrInvalidKey, "nil RotatingKeySet")
	}
	rks.mu.RLock()
	defer rks.mu.RUnlock()

	now := rks.nowFn().UTC()
	if hdr.KID != "" {
		slot, ok := rks.slots[hdr.KID]
		if !ok {
			return nil, ErrKeyNotFound
		}
		if slot.state == KeyStateRevoked {
			return nil, ErrRotationKeyRevoked
		}
		if slot.state == KeyStateVerifyGrace && !slot.graceUntil.IsZero() && !now.Before(slot.graceUntil) {
			return nil, ErrKeyExpiredOrRetired
		}
		return []*Key{slot.key}, nil
	}

	var out []*Key
	for _, slot := range rks.slots {
		if slot.state == KeyStateRevoked {
			continue
		}
		if slot.state == KeyStateVerifyGrace && !slot.graceUntil.IsZero() && !now.Before(slot.graceUntil) {
			continue
		}
		out = append(out, slot.key)
	}
	if len(out) == 0 {
		return nil, ErrKeyNotFound
	}
	return out, nil
}

// =============================================================================
// Sender-Constrained Proof-of-Possession (RFC 7800 cnf jkt / x5t#S256 & RFC 9449 DPoP)
// =============================================================================

// IssuePoPBoundToken binds claims.Confirmation to holderPublic's RFC 7638 JWK thumbprint ("jkt")
// and/or clientCert's SHA-256 thumbprint ("x5t#S256") and signs the token with issuer's active key.
func IssuePoPBoundToken(issuer *RotatingKeySet, claims Claims, holderPublic *JWK, clientCert *x509.Certificate, opts SignOptions) (string, error) {
	if issuer == nil {
		return "", wrapError(ErrInvalidKey, "nil RotatingKeySet issuer")
	}
	if holderPublic == nil && clientCert == nil {
		return "", ErrPoPBindingMissing
	}
	cnf := &Confirmation{}
	if holderPublic != nil {
		jkt, err := ComputeRFC7638Thumbprint(*holderPublic)
		if err != nil {
			return "", err
		}
		cnf.JKT = jkt
	}
	if clientCert != nil {
		x5t, err := ComputeX509CertThumbprintS256(clientCert)
		if err != nil {
			return "", err
		}
		cnf.X5TS256 = x5t
	}
	claims.Confirmation = cnf
	if opts.Typ == "" {
		opts.Typ = "at+jwt"
	}
	return issuer.Sign(claims, opts)
}

type dpopHeaderWire struct {
	Alg string `json:"alg"`
	Typ string `json:"typ"`
	JWK JWK    `json:"jwk"`
}

type dpopClaimsWire struct {
	JTI string `json:"jti"`
	HTM string `json:"htm"`
	HTU string `json:"htu"`
	IAT int64  `json:"iat"`
	ATH string `json:"ath,omitempty"`
}

// CreatePoPProof constructs a signed RFC 9449 DPoP proof JWT ("typ": "dpop+jwt")
// embedding holderSigningKey's public JWK and binding (htm, htu, sha256(accessToken), iat, fresh jti).
func CreatePoPProof(holderSigningKey *Key, httpMethod, httpURI, accessToken string, now time.Time) (string, error) {
	if holderSigningKey == nil || !holderSigningKey.CanSign() || !holderSigningKey.Alg.IsAsymmetric() {
		return "", wrapError(ErrInvalidKey, "CreatePoPProof requires an asymmetric signing key")
	}
	pubJWK, err := holderSigningKey.PublicJWK()
	if err != nil {
		return "", err
	}
	// Strip optional metadata from embedded DPoP header JWK to keep canonical public key fields clean.
	pubJWK.KID = ""
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	var jtiBuf [16]byte
	if _, err := rand.Read(jtiBuf[:]); err != nil {
		return "", err
	}
	var ath string
	if accessToken != "" {
		sum := sha256.Sum256([]byte(accessToken))
		ath = base64.RawURLEncoding.EncodeToString(sum[:])
	}

	hdrBytes, err := json.Marshal(dpopHeaderWire{
		Alg: string(holderSigningKey.Alg),
		Typ: "dpop+jwt",
		JWK: pubJWK,
	})
	if err != nil {
		return "", err
	}
	payloadBytes, err := json.Marshal(dpopClaimsWire{
		JTI: hex.EncodeToString(jtiBuf[:]),
		HTM: strings.ToUpper(strings.TrimSpace(httpMethod)),
		HTU: strings.TrimSpace(httpURI),
		IAT: now.Unix(),
		ATH: ath,
	})
	if err != nil {
		return "", err
	}

	enc := base64.RawURLEncoding
	signingInput := enc.EncodeToString(hdrBytes) + "." + enc.EncodeToString(payloadBytes)
	sig, err := signInput(holderSigningKey.Alg, []byte(signingInput), holderSigningKey)
	if err != nil {
		return "", err
	}
	return signingInput + "." + enc.EncodeToString(sig), nil
}

// PoPReplayGuard tracks consumed DPoP proof JTIs within a bounded capacity and time window.
type PoPReplayGuard struct {
	mu         sync.Mutex
	maxEntries int
	seen       map[string]time.Time
}

// NewPoPReplayGuard creates a bounded concurrency-safe replay cache for PoP proof JTIs.
func NewPoPReplayGuard(maxEntries int) *PoPReplayGuard {
	if maxEntries <= 0 {
		maxEntries = 16384
	}
	return &PoPReplayGuard{
		maxEntries: maxEntries,
		seen:       make(map[string]time.Time),
	}
}

func (g *PoPReplayGuard) checkAndRecord(jti string, expiresAt, now time.Time) error {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	if exp, exists := g.seen[jti]; exists && now.Before(exp) {
		return ErrPoPReplayDetected
	}
	if len(g.seen) >= g.maxEntries {
		for k, exp := range g.seen {
			if !now.Before(exp) {
				delete(g.seen, k)
			}
		}
		if len(g.seen) >= g.maxEntries {
			// Evict one arbitrary entry to preserve strict O(maxEntries) memory bound.
			for k := range g.seen {
				delete(g.seen, k)
				break
			}
		}
	}
	g.seen[jti] = expiresAt
	return nil
}

// PoPVerificationRequest supplies the runtime HTTP and transport context for verifying a PoP-bound token.
type PoPVerificationRequest struct {
	AccessToken string
	ProofJWT    string
	HTTPMethod  string
	HTTPURI     string
	ClientCert  *x509.Certificate
	MaxProofAge time.Duration
	ReplayGuard *PoPReplayGuard
}

// VerifyPoPBoundToken verifies an access token against source & policy AND cryptographically
// verifies its sender-constrained cnf.jkt (RFC 9449 DPoP proof) and/or cnf.x5t#S256 (RFC 8705 mTLS).
func VerifyPoPBoundToken(ctx context.Context, source KeySource, policy ValidationPolicy, req PoPVerificationRequest) (*VerifiedToken[Claims], error) {
	vt, err := VerifyContext[Claims](ctx, req.AccessToken, source, policy)
	if err != nil {
		return nil, err
	}
	cnf := vt.Claims.Confirmation
	if cnf == nil || (cnf.JKT == "" && cnf.X5TS256 == "") {
		return nil, ErrPoPBindingMissing
	}

	nowFn := policy.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn().UTC()

	// 1. Enforce mTLS certificate thumbprint binding when cnf.x5t#S256 is present.
	if cnf.X5TS256 != "" {
		certTP, err := ComputeX509CertThumbprintS256(req.ClientCert)
		if err != nil {
			return nil, fmt.Errorf("%w: missing or invalid client certificate", ErrPoPVerificationFailed)
		}
		if subtle.ConstantTimeCompare([]byte(certTP), []byte(cnf.X5TS256)) != 1 {
			return nil, fmt.Errorf("%w: x5t#S256 certificate thumbprint mismatch", ErrPoPVerificationFailed)
		}
	}

	// 2. Enforce RFC 9449 DPoP proof signature, thumbprint, HTTP method/URI, ath, freshness, and JTI replay guard when cnf.jkt is present.
	if cnf.JKT != "" {
		if strings.TrimSpace(req.ProofJWT) == "" {
			return nil, fmt.Errorf("%w: missing DPoP proof JWT", ErrPoPVerificationFailed)
		}
		parts := strings.Split(req.ProofJWT, ".")
		if len(parts) != 3 {
			return nil, fmt.Errorf("%w: malformed DPoP proof compact JWS", ErrPoPVerificationFailed)
		}
		hdrBytes, err := decodeStrictBase64URL(parts[0], 8192)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid DPoP header encoding", ErrPoPVerificationFailed)
		}
		var dpopHdr dpopHeaderWire
		if err := json.Unmarshal(hdrBytes, &dpopHdr); err != nil {
			return nil, fmt.Errorf("%w: invalid DPoP header JSON", ErrPoPVerificationFailed)
		}
		if !strings.EqualFold(dpopHdr.Typ, "dpop+jwt") {
			return nil, fmt.Errorf("%w: unexpected DPoP typ %q", ErrPoPVerificationFailed, dpopHdr.Typ)
		}
		alg := Algorithm(dpopHdr.Alg)
		if !alg.IsAsymmetric() {
			return nil, fmt.Errorf("%w: DPoP proof requires asymmetric algorithm", ErrPoPVerificationFailed)
		}
		proofKey, err := dpopHdr.JWK.ToKey()
		if err != nil {
			return nil, fmt.Errorf("%w: invalid embedded DPoP public JWK: %v", ErrPoPVerificationFailed, err)
		}
		proofJKT, err := ComputeRFC7638Thumbprint(dpopHdr.JWK)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrPoPVerificationFailed, err)
		}
		if subtle.ConstantTimeCompare([]byte(proofJKT), []byte(cnf.JKT)) != 1 {
			return nil, fmt.Errorf("%w: DPoP JWK thumbprint does not match cnf.jkt", ErrPoPVerificationFailed)
		}

		sigBytes, err := decodeStrictBase64URL(parts[2], 4096)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid DPoP signature encoding", ErrPoPVerificationFailed)
		}
		signingInput := []byte(parts[0] + "." + parts[1])
		if err := verifyInput(alg, signingInput, sigBytes, proofKey, true); err != nil {
			return nil, fmt.Errorf("%w: DPoP signature verification failed: %v", ErrPoPVerificationFailed, err)
		}

		payloadBytes, err := decodeStrictBase64URL(parts[1], 8192)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid DPoP payload encoding", ErrPoPVerificationFailed)
		}
		var pc dpopClaimsWire
		if err := json.Unmarshal(payloadBytes, &pc); err != nil {
			return nil, fmt.Errorf("%w: invalid DPoP payload JSON", ErrPoPVerificationFailed)
		}
		if pc.JTI == "" {
			return nil, fmt.Errorf("%w: DPoP proof missing jti", ErrPoPVerificationFailed)
		}
		if !strings.EqualFold(pc.HTM, strings.TrimSpace(req.HTTPMethod)) || pc.HTU != strings.TrimSpace(req.HTTPURI) {
			return nil, fmt.Errorf("%w: DPoP htm/htu mismatch", ErrPoPVerificationFailed)
		}
		atSum := sha256.Sum256([]byte(req.AccessToken))
		expectedATH := base64.RawURLEncoding.EncodeToString(atSum[:])
		if subtle.ConstantTimeCompare([]byte(pc.ATH), []byte(expectedATH)) != 1 {
			return nil, fmt.Errorf("%w: DPoP ath access token hash mismatch", ErrPoPVerificationFailed)
		}

		maxAge := req.MaxProofAge
		if maxAge <= 0 {
			maxAge = 2 * time.Minute
		}
		issued := time.Unix(pc.IAT, 0).UTC()
		if now.Sub(issued) > maxAge || issued.Sub(now) > 30*time.Second {
			return nil, fmt.Errorf("%w: DPoP proof iat outside freshness window", ErrPoPVerificationFailed)
		}
		if err := req.ReplayGuard.checkAndRecord(pc.JTI, now.Add(maxAge+30*time.Second), now); err != nil {
			return nil, err
		}
	}

	return vt, nil
}
