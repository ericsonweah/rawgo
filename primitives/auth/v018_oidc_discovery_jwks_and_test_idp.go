package auth

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

var (
	ErrOIDCDiscoveryFailed     = errors.New("auth: OIDC discovery failed")
	ErrOIDCJWKSFetchFailed     = errors.New("auth: OIDC JWKS fetch or parse failed")
	ErrOIDCSignatureInvalid    = errors.New("auth: OIDC ID token signature invalid")
	ErrOIDCEmailDomainRejected = errors.New("auth: OIDC email domain not in organization allowlist")
	ErrOIDCEmailUnverified     = errors.New("auth: OIDC email address is not verified by identity provider")
)

// DiscoverOIDCConfiguration fetches and validates {issuer}/.well-known/openid-configuration.
func DiscoverOIDCConfiguration(ctx context.Context, issuerURL string, httpClient *http.Client) (*OIDCDiscoveryDocument, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(issuerURL), "/")
	if trimmed == "" {
		return nil, ErrOIDCDiscoveryFailed
	}
	parsedIssuer, err := url.Parse(trimmed)
	if err != nil || (parsedIssuer.Scheme != "https" && parsedIssuer.Scheme != "http") || parsedIssuer.Host == "" {
		return nil, fmt.Errorf("%w: invalid issuer URL %q", ErrOIDCDiscoveryFailed, issuerURL)
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	wellKnownURL := trimmed + "/.well-known/openid-configuration"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, wellKnownURL, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrOIDCDiscoveryFailed, err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrOIDCDiscoveryFailed, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: HTTP %d", ErrOIDCDiscoveryFailed, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrOIDCDiscoveryFailed, err)
	}
	var doc OIDCDiscoveryDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrOIDCDiscoveryFailed, err)
	}
	docIssuer := strings.TrimRight(strings.TrimSpace(doc.Issuer), "/")
	if docIssuer != trimmed || strings.TrimSpace(doc.AuthorizationEndpoint) == "" || strings.TrimSpace(doc.TokenEndpoint) == "" || strings.TrimSpace(doc.JWKSURI) == "" {
		return nil, fmt.Errorf("%w: incomplete or mismatched discovery document for %q", ErrOIDCDiscoveryFailed, trimmed)
	}
	return &doc, nil
}

// JSONWebKey represents an RFC 7517 public signing key (RSA, EC P-256, or OKP Ed25519).
type JSONWebKey struct {
	Kty string `json:"kty"`
	Use string `json:"use,omitempty"`
	Alg string `json:"alg,omitempty"`
	Kid string `json:"kid,omitempty"`
	Crv string `json:"crv,omitempty"`
	N   string `json:"n,omitempty"`
	E   string `json:"e,omitempty"`
	X   string `json:"x,omitempty"`
	Y   string `json:"y,omitempty"`
}

// OIDCJWKSet represents a typed RFC 7517 JSON Web Key Set for OIDC ID token verification.
type OIDCJWKSet struct {
	Keys []JSONWebKey `json:"keys"`
}

// ParseOIDCJWKSet decodes a raw JWKS JSON payload.
func ParseOIDCJWKSet(raw []byte) (*OIDCJWKSet, error) {
	var set OIDCJWKSet
	if err := json.Unmarshal(raw, &set); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrOIDCJWKSFetchFailed, err)
	}
	if len(set.Keys) == 0 {
		return nil, fmt.Errorf("%w: empty key set", ErrOIDCJWKSFetchFailed)
	}
	return &set, nil
}

// FetchOIDCJWKS retrieves and parses a remote JWKS document.
func FetchOIDCJWKS(ctx context.Context, jwksURI string, httpClient *http.Client) (*OIDCJWKSet, error) {
	if strings.TrimSpace(jwksURI) == "" {
		return nil, ErrOIDCJWKSFetchFailed
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, jwksURI, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrOIDCJWKSFetchFailed, err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrOIDCJWKSFetchFailed, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: HTTP %d", ErrOIDCJWKSFetchFailed, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrOIDCJWKSFetchFailed, err)
	}
	return ParseOIDCJWKSet(body)
}

func (k JSONWebKey) rsaPublicKey() (*rsa.PublicKey, error) {
	if k.Kty != "RSA" {
		return nil, ErrOIDCSignatureInvalid
	}
	nb, err := base64.RawURLEncoding.DecodeString(k.N)
	if err != nil || len(nb) == 0 {
		return nil, ErrOIDCSignatureInvalid
	}
	eb, err := base64.RawURLEncoding.DecodeString(k.E)
	if err != nil || len(eb) == 0 {
		return nil, ErrOIDCSignatureInvalid
	}
	eBig := new(big.Int).SetBytes(eb)
	if !eBig.IsInt64() || eBig.Int64() < 3 {
		return nil, ErrOIDCSignatureInvalid
	}
	return &rsa.PublicKey{
		N: new(big.Int).SetBytes(nb),
		E: int(eBig.Int64()),
	}, nil
}

func (k JSONWebKey) ecdsaP256PublicKey() (*ecdsa.PublicKey, error) {
	if k.Kty != "EC" || k.Crv != "P-256" {
		return nil, ErrOIDCSignatureInvalid
	}
	xb, err := base64.RawURLEncoding.DecodeString(k.X)
	if err != nil || len(xb) == 0 || len(xb) > 32 {
		return nil, ErrOIDCSignatureInvalid
	}
	yb, err := base64.RawURLEncoding.DecodeString(k.Y)
	if err != nil || len(yb) == 0 || len(yb) > 32 {
		return nil, ErrOIDCSignatureInvalid
	}
	curve := elliptic.P256()
	x := new(big.Int).SetBytes(xb)
	y := new(big.Int).SetBytes(yb)
	if !curve.IsOnCurve(x, y) {
		return nil, ErrOIDCSignatureInvalid
	}
	return &ecdsa.PublicKey{Curve: curve, X: x, Y: y}, nil
}

func (k JSONWebKey) ed25519PublicKey() (ed25519.PublicKey, error) {
	if k.Kty != "OKP" || k.Crv != "Ed25519" {
		return nil, ErrOIDCSignatureInvalid
	}
	xb, err := base64.RawURLEncoding.DecodeString(k.X)
	if err != nil || len(xb) != ed25519.PublicKeySize {
		return nil, ErrOIDCSignatureInvalid
	}
	return ed25519.PublicKey(xb), nil
}

// OIDCEnterpriseClaims represents verified OpenID Connect identity and group/domain claims.
type OIDCEnterpriseClaims struct {
	Issuer            string   `json:"iss"`
	Subject           string   `json:"sub"`
	Audience          any      `json:"aud"`
	ExpiresAt         int64    `json:"exp"`
	IssuedAt          int64    `json:"iat"`
	NotBefore         int64    `json:"nbf,omitempty"`
	Nonce             string   `json:"nonce,omitempty"`
	Email             string   `json:"email"`
	EmailVerified     bool     `json:"email_verified"`
	Name              string   `json:"name,omitempty"`
	PreferredUsername string   `json:"preferred_username,omitempty"`
	HostedDomain      string   `json:"hd,omitempty"`
	Groups            []string `json:"groups,omitempty"`
	Roles             []string `json:"roles,omitempty"`
}

// VerifyOIDCIDTokenWithJWKS validates an RS256, ES256, or EdDSA signed OIDC ID Token against a JWKS
// and enforces iss, aud, exp, nbf, and constant-time nonce checks.
func VerifyOIDCIDTokenWithJWKS(rawJWT, expectedIssuer, expectedClientID, expectedNonce string, jwks *OIDCJWKSet, now time.Time) (*OIDCEnterpriseClaims, error) {
	if jwks == nil || len(jwks.Keys) == 0 {
		return nil, ErrOIDCSignatureInvalid
	}
	parts := strings.Split(strings.TrimSpace(rawJWT), ".")
	if len(parts) != 3 {
		return nil, ErrOIDCSignatureInvalid
	}
	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, ErrOIDCSignatureInvalid
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return nil, ErrOIDCSignatureInvalid
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, ErrOIDCSignatureInvalid
	}
	signingInput := []byte(parts[0] + "." + parts[1])

	verifiedSig := false
	for _, key := range jwks.Keys {
		if key.Use != "" && key.Use != "sig" {
			continue
		}
		if hdr.Kid != "" && key.Kid != "" && hdr.Kid != key.Kid {
			continue
		}
		switch hdr.Alg {
		case "RS256":
			pub, kErr := key.rsaPublicKey()
			if kErr != nil {
				continue
			}
			digest := sha256.Sum256(signingInput)
			if rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sigBytes) == nil {
				verifiedSig = true
			}
		case "ES256":
			if len(sigBytes) != 64 {
				continue
			}
			pub, kErr := key.ecdsaP256PublicKey()
			if kErr != nil {
				continue
			}
			digest := sha256.Sum256(signingInput)
			rInt := new(big.Int).SetBytes(sigBytes[:32])
			sInt := new(big.Int).SetBytes(sigBytes[32:])
			if ecdsa.Verify(pub, digest[:], rInt, sInt) {
				verifiedSig = true
			}
		case "EdDSA":
			pub, kErr := key.ed25519PublicKey()
			if kErr != nil {
				continue
			}
			if ed25519.Verify(pub, signingInput, sigBytes) {
				verifiedSig = true
			}
		}
		if verifiedSig {
			break
		}
	}
	if !verifiedSig {
		return nil, ErrOIDCSignatureInvalid
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, ErrOIDCSignatureInvalid
	}
	var claims OIDCEnterpriseClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return nil, ErrOIDCSignatureInvalid
	}
	normGotIss := strings.TrimRight(strings.TrimSpace(claims.Issuer), "/")
	normWantIss := strings.TrimRight(strings.TrimSpace(expectedIssuer), "/")
	if normGotIss == "" || normGotIss != normWantIss || strings.TrimSpace(claims.Subject) == "" {
		return nil, ErrOIDCNonceMismatch
	}
	if !audienceMatches(claims.Audience, expectedClientID) {
		return nil, ErrOIDCNonceMismatch
	}
	// Allow 60s clock skew for nbf/exp safety.
	if claims.ExpiresAt <= now.Add(-60*time.Second).Unix() {
		return nil, ErrOIDCNonceMismatch
	}
	if claims.NotBefore > 0 && claims.NotBefore > now.Add(60*time.Second).Unix() {
		return nil, ErrOIDCNonceMismatch
	}
	if expectedNonce != "" && subtle.ConstantTimeCompare([]byte(claims.Nonce), []byte(expectedNonce)) != 1 {
		return nil, ErrOIDCNonceMismatch
	}
	claims.Email = NormalizeEmail(claims.Email)
	return &claims, nil
}

// DiscoveredOIDCFlowConfig configures an OpenID Connect RP flow backed by live discovery & JWKS.
type DiscoveredOIDCFlowConfig struct {
	ProviderName               string
	IssuerURL                  string
	ClientID                   string
	ClientSecret               string
	RedirectURL                string
	Scopes                     []string
	AllowVerifiedEmailAutoLink bool
	HTTPClient                 *http.Client
}

// DiscoveredOIDCCallbackResult contains the authenticated session principal and verified enterprise OIDC claims.
type DiscoveredOIDCCallbackResult struct {
	LoginResult *LoginResult
	Claims      *OIDCEnterpriseClaims
	ReturnURL   string
}

// BeginDiscoveredOIDCFlow discovers the provider's AuthorizationEndpoint and initiates a PKCE S256 + nonce OIDC flow.
func (a *Authenticator) BeginDiscoveredOIDCFlow(ctx context.Context, cfg DiscoveredOIDCFlowConfig, tenantID, returnURL string) (*OIDCAuthRequest, *OIDCDiscoveryDocument, error) {
	doc, err := DiscoverOIDCConfiguration(ctx, cfg.IssuerURL, cfg.HTTPClient)
	if err != nil {
		return nil, nil, err
	}
	scopes := cfg.Scopes
	if len(scopes) == 0 {
		scopes = []string{"openid", "profile", "email", "groups"}
	}
	req, err := a.BeginOIDCFlow(ctx, OIDCProviderConfig{
		ProviderName:               cfg.ProviderName,
		Issuer:                     doc.Issuer,
		ClientID:                   cfg.ClientID,
		ClientSecret:               cfg.ClientSecret,
		AuthURL:                    doc.AuthorizationEndpoint,
		TokenURL:                   doc.TokenEndpoint,
		RedirectURL:                cfg.RedirectURL,
		Scopes:                     scopes,
		AllowVerifiedEmailAutoLink: cfg.AllowVerifiedEmailAutoLink,
		HTTPClient:                 cfg.HTTPClient,
	}, tenantID, returnURL)
	if err != nil {
		return nil, nil, err
	}
	return req, doc, nil
}

// CompleteDiscoveredOIDCFlow consumes the single-use PKCE S256 state challenge, exchanges the authorization code,
// verifies the ID token against the provider's JWKS, supplements missing profile/group claims from UserInfo if needed,
// and provisions or links the local Account.
func (a *Authenticator) CompleteDiscoveredOIDCFlow(ctx context.Context, cfg DiscoveredOIDCFlowConfig, stateParam, codeParam string) (*DiscoveredOIDCCallbackResult, error) {
	if strings.TrimSpace(codeParam) == "" {
		return nil, ErrInvalidCredentials
	}
	now := a.now()
	stateHash := sha256Hex("challenge:" + strings.TrimSpace(stateParam))
	rec, err := a.cfg.Store.ConsumeChallenge(ctx, PurposeOIDCState, stateHash, now)
	if err != nil {
		return nil, ErrOIDCStateMismatch
	}
	if cfg.ProviderName != "" && rec.Metadata["provider"] != "" && rec.Metadata["provider"] != cfg.ProviderName {
		return nil, ErrOIDCStateMismatch
	}

	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	doc, err := DiscoverOIDCConfiguration(ctx, cfg.IssuerURL, httpClient)
	if err != nil {
		return nil, err
	}
	jwks, err := FetchOIDCJWKS(ctx, doc.JWKSURI, httpClient)
	if err != nil {
		return nil, err
	}

	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", strings.TrimSpace(codeParam))
	form.Set("client_id", cfg.ClientID)
	if cfg.ClientSecret != "" {
		form.Set("client_secret", cfg.ClientSecret)
	}
	form.Set("redirect_uri", rec.Metadata["redirect_uri"])
	form.Set("code_verifier", rec.Metadata["code_verifier"])

	tReq, err := http.NewRequestWithContext(ctx, http.MethodPost, doc.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	tReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tReq.Header.Set("Accept", "application/json")
	tResp, err := httpClient.Do(tReq)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrOAuthExchangeFailed, err)
	}
	defer tResp.Body.Close()
	tBody, err := io.ReadAll(io.LimitReader(tResp.Body, 1<<20))
	if err != nil || tResp.StatusCode != http.StatusOK {
		return nil, ErrOAuthExchangeFailed
	}

	var tokenPayload struct {
		IDToken     string `json:"id_token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(tBody, &tokenPayload); err != nil || strings.TrimSpace(tokenPayload.IDToken) == "" {
		return nil, ErrOAuthExchangeFailed
	}

	claims, err := VerifyOIDCIDTokenWithJWKS(tokenPayload.IDToken, doc.Issuer, cfg.ClientID, rec.Metadata["nonce"], jwks, now)
	if err != nil {
		return nil, err
	}

	// Supplement claims from UserInfo endpoint when email or groups are omitted from the compact ID token.
	if (claims.Email == "" || len(claims.Groups) == 0) && doc.UserInfoEndpoint != "" && tokenPayload.AccessToken != "" {
		uReq, uErr := http.NewRequestWithContext(ctx, http.MethodGet, doc.UserInfoEndpoint, nil)
		if uErr == nil {
			uReq.Header.Set("Authorization", "Bearer "+tokenPayload.AccessToken)
			uReq.Header.Set("Accept", "application/json")
			if uResp, dErr := httpClient.Do(uReq); dErr == nil {
				uRaw, _ := io.ReadAll(io.LimitReader(uResp.Body, 1<<20))
				_ = uResp.Body.Close()
				if uResp.StatusCode == http.StatusOK {
					var extra OIDCEnterpriseClaims
					if json.Unmarshal(uRaw, &extra) == nil && (extra.Subject == "" || extra.Subject == claims.Subject) {
						if claims.Email == "" && extra.Email != "" {
							claims.Email = NormalizeEmail(extra.Email)
							claims.EmailVerified = extra.EmailVerified
						}
						if claims.Name == "" && extra.Name != "" {
							claims.Name = extra.Name
						}
						if len(claims.Groups) == 0 && len(extra.Groups) > 0 {
							claims.Groups = extra.Groups
						}
						if len(claims.Roles) == 0 && len(extra.Roles) > 0 {
							claims.Roles = extra.Roles
						}
					}
				}
			}
		}
	}

	legacyClaims := &OIDCClaims{
		Issuer:        doc.Issuer,
		Subject:       claims.Subject,
		Audience:      claims.Audience,
		ExpiresAt:     claims.ExpiresAt,
		IssuedAt:      claims.IssuedAt,
		Nonce:         claims.Nonce,
		Email:         claims.Email,
		EmailVerified: claims.EmailVerified,
		Name:          claims.Name,
	}
	acct, err := a.resolveOrLinkOIDCAccount(ctx, OIDCProviderConfig{
		ProviderName:               cfg.ProviderName,
		Issuer:                     doc.Issuer,
		ClientID:                   cfg.ClientID,
		AllowVerifiedEmailAutoLink: cfg.AllowVerifiedEmailAutoLink,
	}, rec.TenantID, legacyClaims, now)
	if err != nil {
		return nil, err
	}
	if err := checkAccountEligibility(acct, now, false); err != nil {
		return nil, err
	}
	p := PrincipalFromAccount(acct, MethodOIDC, AssuranceAAL1, now)
	return &DiscoveredOIDCCallbackResult{
		LoginResult: &LoginResult{
			Stage:     StageAuthenticated,
			Principal: p,
			Account:   acct.Clone(),
		},
		Claims:    claims,
		ReturnURL: rec.Metadata["return_url"],
	}, nil
}

// OIDCJITRolePolicy governs enterprise email-domain verification and IdP group-to-role JIT mapping.
type OIDCJITRolePolicy struct {
	RequireVerifiedEmail bool              `json:"require_verified_email"`
	AllowedEmailDomains  []string          `json:"allowed_email_domains,omitempty"`
	GroupRoleMap         map[string]string `json:"group_role_map,omitempty"`
	RolePrecedence       []string          `json:"role_precedence,omitempty"` // Highest privilege first, e.g. ["owner", "admin", "operator", "viewer"]
	DefaultRole          string            `json:"default_role,omitempty"`
}

// OIDCJITDecision captures the evaluated role and matched IdP group for an enterprise SSO login.
type OIDCJITDecision struct {
	Allowed      bool   `json:"allowed"`
	AssignedRole string `json:"assigned_role"`
	MatchedGroup string `json:"matched_group,omitempty"`
	EmailDomain  string `json:"email_domain"`
}

// EvaluateOIDCJITRoleMapping enforces verified-email and allowed-domain rules and maps IdP groups/roles
// deterministically using RolePrecedence (falling back to DefaultRole).
func EvaluateOIDCJITRoleMapping(claims *OIDCEnterpriseClaims, policy OIDCJITRolePolicy) (OIDCJITDecision, error) {
	if claims == nil || strings.TrimSpace(claims.Email) == "" {
		return OIDCJITDecision{}, ErrInvalidCredentials
	}
	if policy.RequireVerifiedEmail && !claims.EmailVerified {
		return OIDCJITDecision{}, ErrOIDCEmailUnverified
	}
	email := NormalizeEmail(claims.Email)
	_, domainPart, ok := strings.Cut(email, "@")
	domainPart = strings.ToLower(strings.TrimSpace(domainPart))
	if !ok || domainPart == "" {
		return OIDCJITDecision{}, ErrOIDCEmailDomainRejected
	}

	if len(policy.AllowedEmailDomains) > 0 {
		domainAllowed := false
		for _, d := range policy.AllowedEmailDomains {
			nd := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(d)), "@")
			if nd != "" && nd == domainPart {
				domainAllowed = true
				break
			}
		}
		if !domainAllowed {
			return OIDCJITDecision{}, fmt.Errorf("%w: %q", ErrOIDCEmailDomainRejected, domainPart)
		}
	}

	precedence := policy.RolePrecedence
	if len(precedence) == 0 {
		precedence = []string{"owner", "admin", "operator", "developer", "billing", "viewer", "member"}
	}
	rankOf := func(role string) int {
		idx := slices.Index(precedence, strings.ToLower(strings.TrimSpace(role)))
		if idx < 0 {
			return len(precedence) + 100
		}
		return idx
	}

	normGroupMap := make(map[string]string, len(policy.GroupRoleMap))
	for g, r := range policy.GroupRoleMap {
		ng := strings.ToLower(strings.TrimSpace(g))
		nr := strings.ToLower(strings.TrimSpace(r))
		if ng != "" && nr != "" {
			normGroupMap[ng] = nr
		}
	}

	bestRole := ""
	bestGroup := ""
	bestRank := len(precedence) + 1000
	candidates := make([]string, 0, len(claims.Groups)+len(claims.Roles))
	candidates = append(candidates, claims.Groups...)
	candidates = append(candidates, claims.Roles...)

	for _, grp := range candidates {
		ng := strings.ToLower(strings.TrimSpace(grp))
		mapped, exists := normGroupMap[ng]
		if !exists {
			continue
		}
		rk := rankOf(mapped)
		if bestRole == "" || rk < bestRank {
			bestRole = mapped
			bestGroup = grp
			bestRank = rk
		}
	}

	if bestRole == "" {
		bestRole = strings.ToLower(strings.TrimSpace(policy.DefaultRole))
	}
	if bestRole == "" {
		return OIDCJITDecision{}, ErrInvalidCredentials
	}
	return OIDCJITDecision{
		Allowed:      true,
		AssignedRole: bestRole,
		MatchedGroup: bestGroup,
		EmailDomain:  domainPart,
	}, nil
}

// TestOIDCUserIdentity describes a synthetic enterprise user issued by TestOIDCProvider.
type TestOIDCUserIdentity struct {
	Subject       string
	Email         string
	EmailVerified bool
	Name          string
	HostedDomain  string
	Groups        []string
	Roles         []string
	SigningAlg    string // "ES256" (default), "RS256", or "EdDSA"
}

type pendingTestOIDCCode struct {
	clientID      string
	redirectURI   string
	nonce         string
	codeChallenge string
	codeMethod    string
	user          TestOIDCUserIdentity
	expiresAt     time.Time
}

// TestOIDCProvider is a pure-Go, zero-dependency, cryptographically real OpenID Connect 1.0 Identity Provider
// supporting Discovery, JWKS (ES256, RS256, EdDSA), PKCE S256 authorization code exchange, and UserInfo.
type TestOIDCProvider struct {
	mu           sync.Mutex
	issuerURL    string
	clientID     string
	clientSecret string
	ecPriv       *ecdsa.PrivateKey
	rsaPriv      *rsa.PrivateKey
	edPub        ed25519.PublicKey
	edPriv       ed25519.PrivateKey
	nextUser     TestOIDCUserIdentity
	codes        map[string]pendingTestOIDCCode
	tokens       map[string]TestOIDCUserIdentity
	listener     net.Listener
	server       *http.Server
}

// StartTestOIDCProvider starts an ephemeral local HTTP OIDC IdP on 127.0.0.1:0 with fresh ES256, RS256, and EdDSA keys.
func StartTestOIDCProvider(clientID, clientSecret string, defaultUser TestOIDCUserIdentity) (*TestOIDCProvider, error) {
	ecPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	rsaPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	if defaultUser.SigningAlg == "" {
		defaultUser.SigningAlg = "ES256"
	}
	p := &TestOIDCProvider{
		issuerURL:    "http://" + ln.Addr().String(),
		clientID:     clientID,
		clientSecret: clientSecret,
		ecPriv:       ecPriv,
		rsaPriv:      rsaPriv,
		edPub:        edPub,
		edPriv:       edPriv,
		nextUser:     defaultUser,
		codes:        make(map[string]pendingTestOIDCCode),
		tokens:       make(map[string]TestOIDCUserIdentity),
		listener:     ln,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", p.handleDiscovery)
	mux.HandleFunc("GET /jwks.json", p.handleJWKS)
	mux.HandleFunc("GET /authorize", p.handleAuthorize)
	mux.HandleFunc("POST /token", p.handleToken)
	mux.HandleFunc("GET /userinfo", p.handleUserInfo)
	p.server = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() { _ = p.server.Serve(ln) }()
	return p, nil
}

// IssuerURL returns the base issuer URL of the test OIDC provider.
func (p *TestOIDCProvider) IssuerURL() string { return p.issuerURL }

// SetNextUser updates the identity that will be bound to the next /authorize request.
func (p *TestOIDCProvider) SetNextUser(u TestOIDCUserIdentity) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if u.SigningAlg == "" {
		u.SigningAlg = "ES256"
	}
	p.nextUser = u
}

// Close shuts down the ephemeral HTTP OIDC server.
func (p *TestOIDCProvider) Close() error {
	if p == nil || p.server == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return p.server.Shutdown(ctx)
}

func (p *TestOIDCProvider) handleDiscovery(w http.ResponseWriter, _ *http.Request) {
	doc := OIDCDiscoveryDocument{
		Issuer:                           p.issuerURL,
		AuthorizationEndpoint:            p.issuerURL + "/authorize",
		TokenEndpoint:                    p.issuerURL + "/token",
		UserInfoEndpoint:                 p.issuerURL + "/userinfo",
		JWKSURI:                          p.issuerURL + "/jwks.json",
		ScopesSupported:                  []string{"openid", "profile", "email", "groups"},
		ResponseTypesSupported:           []string{"code"},
		IDTokenSigningAlgValuesSupported: []string{"ES256", "RS256", "EdDSA"},
		CodeChallengeMethodsSupported:    []string{"S256"},
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(doc)
}

func pad32(b []byte) []byte {
	if len(b) >= 32 {
		return b[len(b)-32:]
	}
	out := make([]byte, 32)
	copy(out[32-len(b):], b)
	return out
}

func (p *TestOIDCProvider) handleJWKS(w http.ResponseWriter, _ *http.Request) {
	eBytes := big.NewInt(int64(p.rsaPriv.PublicKey.E)).Bytes()
	set := OIDCJWKSet{
		Keys: []JSONWebKey{
			{
				Kty: "EC",
				Use: "sig",
				Alg: "ES256",
				Kid: "test-es256-1",
				Crv: "P-256",
				X:   base64.RawURLEncoding.EncodeToString(pad32(p.ecPriv.PublicKey.X.Bytes())),
				Y:   base64.RawURLEncoding.EncodeToString(pad32(p.ecPriv.PublicKey.Y.Bytes())),
			},
			{
				Kty: "RSA",
				Use: "sig",
				Alg: "RS256",
				Kid: "test-rs256-1",
				N:   base64.RawURLEncoding.EncodeToString(p.rsaPriv.PublicKey.N.Bytes()),
				E:   base64.RawURLEncoding.EncodeToString(eBytes),
			},
			{
				Kty: "OKP",
				Use: "sig",
				Alg: "EdDSA",
				Kid: "test-eddsa-1",
				Crv: "Ed25519",
				X:   base64.RawURLEncoding.EncodeToString(p.edPub),
			},
		},
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(set)
}

func (p *TestOIDCProvider) handleAuthorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("response_type") != "code" || q.Get("client_id") != p.clientID {
		http.Error(w, "invalid client_id or response_type", http.StatusBadRequest)
		return
	}
	if q.Get("code_challenge_method") != "S256" || strings.TrimSpace(q.Get("code_challenge")) == "" {
		http.Error(w, "PKCE S256 required", http.StatusBadRequest)
		return
	}
	code, err := randomBase64URL(24)
	if err != nil {
		http.Error(w, "rng error", http.StatusInternalServerError)
		return
	}
	p.mu.Lock()
	user := p.nextUser
	p.codes[code] = pendingTestOIDCCode{
		clientID:      q.Get("client_id"),
		redirectURI:   q.Get("redirect_uri"),
		nonce:         q.Get("nonce"),
		codeChallenge: q.Get("code_challenge"),
		codeMethod:    "S256",
		user:          user,
		expiresAt:     time.Now().Add(5 * time.Minute),
	}
	p.mu.Unlock()

	ru, err := url.Parse(q.Get("redirect_uri"))
	if err != nil {
		http.Error(w, "invalid redirect_uri", http.StatusBadRequest)
		return
	}
	rq := ru.Query()
	rq.Set("code", code)
	rq.Set("state", q.Get("state"))
	ru.RawQuery = rq.Encode()
	http.Redirect(w, r, ru.String(), http.StatusFound)
}

func (p *TestOIDCProvider) signIDToken(u TestOIDCUserIdentity, nonce string) (string, error) {
	alg := u.SigningAlg
	if alg == "" {
		alg = "ES256"
	}
	kid := "test-es256-1"
	switch alg {
	case "RS256":
		kid = "test-rs256-1"
	case "EdDSA":
		kid = "test-eddsa-1"
	}
	hdrJSON, _ := json.Marshal(map[string]string{
		"typ": "JWT",
		"alg": alg,
		"kid": kid,
	})
	now := time.Now().UTC()
	claims := OIDCEnterpriseClaims{
		Issuer:        p.issuerURL,
		Subject:       u.Subject,
		Audience:      p.clientID,
		IssuedAt:      now.Unix(),
		ExpiresAt:     now.Add(15 * time.Minute).Unix(),
		Nonce:         nonce,
		Email:         u.Email,
		EmailVerified: u.EmailVerified,
		Name:          u.Name,
		HostedDomain:  u.HostedDomain,
		Groups:        u.Groups,
		Roles:         u.Roles,
	}
	payloadJSON, _ := json.Marshal(claims)
	signingInput := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(payloadJSON)

	var sig []byte
	switch alg {
	case "ES256":
		digest := sha256.Sum256([]byte(signingInput))
		rInt, sInt, err := ecdsa.Sign(rand.Reader, p.ecPriv, digest[:])
		if err != nil {
			return "", err
		}
		sig = make([]byte, 64)
		copy(sig[:32], pad32(rInt.Bytes()))
		copy(sig[32:], pad32(sInt.Bytes()))
	case "RS256":
		digest := sha256.Sum256([]byte(signingInput))
		var err error
		sig, err = rsa.SignPKCS1v15(rand.Reader, p.rsaPriv, crypto.SHA256, digest[:])
		if err != nil {
			return "", err
		}
	case "EdDSA":
		sig = ed25519.Sign(p.edPriv, []byte(signingInput))
	default:
		return "", fmt.Errorf("unsupported signing alg %q", alg)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func (p *TestOIDCProvider) handleToken(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	if r.Form.Get("grant_type") != "authorization_code" || r.Form.Get("client_id") != p.clientID {
		http.Error(w, "unauthorized client", http.StatusUnauthorized)
		return
	}
	if p.clientSecret != "" && subtle.ConstantTimeCompare([]byte(r.Form.Get("client_secret")), []byte(p.clientSecret)) != 1 {
		http.Error(w, "invalid client_secret", http.StatusUnauthorized)
		return
	}
	code := r.Form.Get("code")
	p.mu.Lock()
	rec, ok := p.codes[code]
	delete(p.codes, code)
	p.mu.Unlock()
	if !ok || time.Now().After(rec.expiresAt) {
		http.Error(w, "invalid or expired code", http.StatusBadRequest)
		return
	}
	if r.Form.Get("redirect_uri") != rec.redirectURI {
		http.Error(w, "redirect_uri mismatch", http.StatusBadRequest)
		return
	}
	verifier := r.Form.Get("code_verifier")
	sum := sha256.Sum256([]byte(verifier))
	gotChallenge := base64.RawURLEncoding.EncodeToString(sum[:])
	if subtle.ConstantTimeCompare([]byte(gotChallenge), []byte(rec.codeChallenge)) != 1 {
		http.Error(w, "PKCE code_verifier mismatch", http.StatusBadRequest)
		return
	}

	idToken, err := p.signIDToken(rec.user, rec.nonce)
	if err != nil {
		http.Error(w, "signing error", http.StatusInternalServerError)
		return
	}
	accessTok, _ := randomBase64URL(24)
	p.mu.Lock()
	p.tokens[accessTok] = rec.user
	p.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token": accessTok,
		"token_type":   "Bearer",
		"expires_in":   900,
		"id_token":     idToken,
	})
}

func (p *TestOIDCProvider) handleUserInfo(w http.ResponseWriter, r *http.Request) {
	rawAuth := strings.TrimSpace(r.Header.Get("Authorization"))
	tok, ok := strings.CutPrefix(rawAuth, "Bearer ")
	if !ok {
		http.Error(w, "missing bearer token", http.StatusUnauthorized)
		return
	}
	p.mu.Lock()
	user, found := p.tokens[strings.TrimSpace(tok)]
	p.mu.Unlock()
	if !found {
		http.Error(w, "invalid token", http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"sub":            user.Subject,
		"email":          user.Email,
		"email_verified": user.EmailVerified,
		"name":           user.Name,
		"hd":             user.HostedDomain,
		"groups":         user.Groups,
		"roles":          user.Roles,
	})
}
