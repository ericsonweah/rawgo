package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Standard OAuth 2.0 / OpenID Connect grant type identifiers supported by OAuth2Server.
const (
	GrantTypeAuthorizationCode = "authorization_code"
	GrantTypeRefreshToken      = "refresh_token"
	GrantTypeClientCredentials = "client_credentials"
	GrantTypeDeviceCode        = "urn:ietf:params:oauth:grant-type:device_code"
	GrantTypeCIBA              = "urn:openid:params:oauth:grant-type:ciba"
)

// Standard OAuth 2.0 client authentication method identifiers (RFC 6749, RFC 7523, RFC 8705).
const (
	ClientAuthTLSClientAuth = "tls_client_auth"
	ClientAuthSelfSignedTLS = "self_signed_tls_client_auth"
	ClientAuthPrivateKeyJWT = "private_key_jwt"
)

// OpenID Connect CIBA Core 1.0 backchannel token delivery modes.
const (
	CIBADeliveryPoll = "poll"
	CIBADeliveryPing = "ping"
	CIBADeliveryPush = "push"
)

// OAuthClientConfig defines a registered OAuth 2.0 client in OAuth2Server.
// Confidential clients authenticate using a hashed secret (SHA-256 or Argon2id),
// RFC 8705 mTLS (tls_client_auth / self_signed_tls_client_auth), or RFC 7523 private_key_jwt;
// public clients set Public: true and rely on mandatory S256 PKCE + exact redirect_uri matching.
type OAuthClientConfig struct {
	ClientID                              string
	ClientName                            string
	TenantID                              string
	Public                                bool
	ClientSecretHash                      string
	TokenEndpointAuthMethod               string
	RedirectURIs                          []string
	AllowedGrantTypes                     []string
	AllowedScopes                         []string
	Audiences                             []string
	RequireDPoP                           bool
	RequirePAR                            bool
	TLSClientAuthSubjectDN                string
	TLSClientAuthSANDNS                   string
	TLSClientAuthSANURI                   string
	TLSClientAuthSANIP                    string
	TLSClientAuthSANEmail                 string
	ClientCertThumbprintSHA256            string
	ClientCertPEM                         string
	JWKS                                  []map[string]any
	TLSClientCertificateBoundAccessTokens bool
	BackchannelTokenDeliveryMode          string
	BackchannelClientNotificationEndpoint string
	BackchannelUserCodeParameter          bool
	RequireSignedRequestObject            bool
	RequestObjectSigningAlg               string
	AuthorizationDetailsTypes             []string
}

// String redacts ClientSecretHash when formatting OAuthClientConfig.
func (c OAuthClientConfig) String() string {
	return fmt.Sprintf("OAuthClientConfig{ClientID:%q, Public:%t, ClientSecretHash:\"[REDACTED]\"}", c.ClientID, c.Public)
}

// GoString redacts ClientSecretHash when formatting with %#v.
func (c OAuthClientConfig) GoString() string {
	return c.String()
}

// Clone returns a deep copy of OAuthClientConfig.
func (c OAuthClientConfig) Clone() OAuthClientConfig {
	cp := c
	cp.RedirectURIs = slices.Clone(c.RedirectURIs)
	cp.AllowedGrantTypes = slices.Clone(c.AllowedGrantTypes)
	cp.AllowedScopes = slices.Clone(c.AllowedScopes)
	cp.Audiences = slices.Clone(c.Audiences)
	cp.AuthorizationDetailsTypes = slices.Clone(c.AuthorizationDetailsTypes)
	if len(c.JWKS) > 0 {
		cp.JWKS = make([]map[string]any, len(c.JWKS))
		for i, k := range c.JWKS {
			if k != nil {
				cp.JWKS[i] = maps.Clone(k)
			}
		}
	}
	return cp
}

// HashClientSecretSHA256 hashes a high-entropy OAuth 2.0 client secret with domain-separated SHA-256.
func HashClientSecretSHA256(rawSecret string) string {
	sum := sha256.Sum256([]byte("oauth2-client-secret:" + rawSecret))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// HashClientSecretArgon2 hashes an OAuth 2.0 client secret using Argon2id.
func HashClientSecretArgon2(ctx context.Context, hasher *PasswordHasher, rawSecret string) (string, error) {
	if hasher == nil {
		hasher = DefaultPasswordHasher()
	}
	return hasher.HashContext(ctx, rawSecret)
}

// ValidateOAuthRedirectURI enforces RFC 9700 §2.1 & §4.1 redirect URI security rules:
//   - Rejects wildcards ('*'), URI fragments ('#'), userinfo, backslashes, control chars, and path traversal ('..')
//   - Rejects relative URIs or missing hosts
//   - Rejects unencrypted http:// URIs unless targeting a loopback interface (127.0.0.1, ::1, or localhost)
//   - Allows https:// URIs with an explicit host
func ValidateOAuthRedirectURI(raw string) error {
	if raw == "" || strings.TrimSpace(raw) != raw {
		return ErrInvalidRedirectURI
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] <= 0x20 || raw[i] == 0x7f {
			return ErrInvalidRedirectURI
		}
	}
	if strings.ContainsAny(raw, "*#\\") {
		return ErrInvalidRedirectURI
	}

	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return ErrInvalidRedirectURI
	}

	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return ErrInvalidRedirectURI
	}

	// Reject open-redirect path traversal segments in both raw and unescaped path.
	if hasDotDotSegment(u.Path) || hasDotDotSegment(u.RawPath) || strings.Contains(raw, "..") {
		return ErrInvalidRedirectURI
	}

	switch scheme {
	case "https":
		return nil
	case "http":
		if !isLoopbackRedirectHost(host) {
			return ErrInvalidRedirectURI
		}
		return nil
	default:
		return ErrInvalidRedirectURI
	}
}

func hasDotDotSegment(p string) bool {
	if p == "" {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." || seg == "." {
			return true
		}
	}
	return false
}

func isLoopbackRedirectHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	// Strictly 127.0.0.0/8 (IPv4 loopback) or ::1 (IPv6 loopback) per RFC 8252 §7.3.
	return ip.IsLoopback()
}

func matchesExactRedirectURI(candidate string, allowed []string) bool {
	if candidate == "" || len(allowed) == 0 {
		return false
	}
	candBytes := []byte(candidate)
	matched := 0
	for _, reg := range allowed {
		if len(candBytes) == len(reg) && subtle.ConstantTimeCompare(candBytes, []byte(reg)) == 1 {
			matched = 1
		}
	}
	return matched == 1
}

// ComputePKCES256Challenge computes BASE64URL-NOPAD(SHA256(codeVerifier)) per RFC 7636 §4.2.
func ComputePKCES256Challenge(codeVerifier string) string {
	sum := sha256.Sum256([]byte(codeVerifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func isValidPKCEVerifier(v string) bool {
	// RFC 7636 §4.1: 43..128 characters from ALPHA / DIGIT / "-" / "." / "_" / "~"
	if len(v) < 43 || len(v) > 128 {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		isAlphaNum := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '-' && c != '.' && c != '_' && c != '~' {
			return false
		}
	}
	return true
}

func isValidPKCES256Challenge(ch string) bool {
	// SHA-256 base64url (unpadded) is 43 chars; accept valid unpadded base64url 43..128 chars.
	if len(ch) < 43 || len(ch) > 128 {
		return false
	}
	for i := 0; i < len(ch); i++ {
		c := ch[i]
		isB64URL := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_'
		if !isB64URL {
			return false
		}
	}
	return true
}

// OAuth2ServerConfig configures an RFC 9700 / FAPI 2.0-capable OAuth 2.0 & OpenID Connect Authorization Server.
type OAuth2ServerConfig struct {
	Issuer                                string
	DefaultAudience                       string
	SigningKey                            []byte
	Store                                 Store
	Hasher                                *PasswordHasher
	RequireEmailVerified                  bool
	AuthCodeTTL                           time.Duration
	AccessTokenTTL                        time.Duration
	RefreshTokenTTL                       time.Duration
	PARTicketTTL                          time.Duration
	PARMaxTickets                         int
	DeviceCodeTTL                         time.Duration
	DevicePollInterval                    time.Duration
	DeviceVerificationURI                 string
	DeviceMaxPending                      int
	RequireDPoPNonce                      bool
	DPoPNonceTTL                          time.Duration
	DPoPMaxClockSkew                      time.Duration
	DPoPReplayCacheSize                   int
	TrustedClientCAs                      *x509.CertPool
	TLSClientCertificateBoundAccessTokens bool
	MTLSExtractOptions                    MTLSExtractOptions
	AllowLoopbackRedirect                 bool
	HTTPClient                            *http.Client
	CIBAAuthReqTTL                        time.Duration
	CIBAMaxExpiry                         time.Duration
	CIBAPollInterval                      time.Duration
	CIBAMaxPending                        int
	CIBACallbackTimeout                   time.Duration
	EnableDynamicClientRegistration       bool
	InitialRegistrationToken              string
	DynamicClientMaxCount                 int
	RequireSignedRequestObject            bool
	RequireEncryptedRequestObject         bool
	RequestObjectEncryptionKeys           []JWEKeyMaterial
	DisableRequestObject                  bool
	AuthorizationDetailsTypesSupported    []string
	AuthorizationDetailValidator          func(AuthorizationDetail) error
	CredentialSigningKey                  any
	CredentialSigningKID                  string
	CredentialSigningAlg                  string
	CredentialNonceTTL                    time.Duration
	CredentialTTL                         time.Duration
	CredentialConfigurations              map[string]OpenID4VCICredentialConfiguration
	CredentialClaimsResolver              CredentialClaimsResolver
	RequireCredentialRAR                  bool
	UseVCISubpathEndpoints                bool
	DeferredCredentialTTL                 time.Duration
	TokenExchangePolicy                   *TokenExchangePolicy
	CAEPStreamHub                         *CAEPStreamHub
	CAEPStateCache                        *CAEPStateCache
	VPSessionTTL                          time.Duration
	VPMaxSessions                         int
	VPTrustedIssuerKeys                   any
	VPTrustedIssuers                      map[string]any
	VPResponseEncryptionKeys              []JWEKeyMaterial
	VPSigningKey                          any
	VPSigningKID                          string
	VPSigningAlg                          string
	StatusListTTL                         time.Duration
	StatusListResolver                    StatusListResolver
	ACRValuesSupported                    []string
	AllowBestEffortACR                    bool
	Clients                               []OAuthClientConfig
	Clock                                 func() time.Time
}

type authCodeRecord struct {
	CodeHash             string
	FamilyID             string
	ClientID             string
	AccountID            string
	TenantID             string
	RedirectURI          string
	Scopes               []string
	Audience             []string
	AuthorizationDetails []AuthorizationDetail
	CodeChallenge        string
	CodeChallengeMethod  string
	Nonce                string
	DPoPJKT              string
	ACR                  string
	AuthTime             int64
	SecurityEpoch        int64
	IssuedAt             time.Time
	ExpiresAt            time.Time
	Consumed             bool
	ConsumedAt           time.Time
}

type accessTokenRecord struct {
	JTI                  string
	TokenHash            string
	FamilyID             string
	GrantType            string
	ClientID             string
	AccountID            string
	Username             string
	TenantID             string
	Issuer               string
	Audience             []string
	Scopes               []string
	AuthorizationDetails []AuthorizationDetail
	DPoPJKT              string
	CertThumbprint       string
	ACR                  string
	AuthTime             int64
	SecurityEpoch        int64
	IssuedAt             time.Time
	ExpiresAt            time.Time
	Revoked              bool
	RevokedAt            time.Time
}

type refreshTokenRecord struct {
	ID                   string
	TokenHash            string
	FamilyID             string
	ClientID             string
	AccountID            string
	TenantID             string
	Scopes               []string
	Audience             []string
	AuthorizationDetails []AuthorizationDetail
	DPoPJKT              string
	CertThumbprint       string
	ACR                  string
	AuthTime             int64
	SecurityEpoch        int64
	IssuedAt             time.Time
	ExpiresAt            time.Time
	Rotated              bool
	RotatedAt            time.Time
	Revoked              bool
	RevokedAt            time.Time
}

// AuthorizeCodeRequest contains the parameters for issuing a single-use OAuth 2.0 authorization code.
type AuthorizeCodeRequest struct {
	ClientID             string
	AccountID            string
	TenantID             string
	RedirectURI          string
	ResponseType         string
	Scopes               []string
	Audience             string
	State                string
	Nonce                string
	CodeChallenge        string
	CodeChallengeMethod  string
	RequestURI           string
	RequestObject        string
	AuthorizationDetails []AuthorizationDetail
	DPoPJKT              string
	ACRValues            string
	MaxAge               *int64
	ACR                  string
	AuthTime             time.Time
}

// AuthorizeCodeResponse holds the issued single-use authorization code and safe redirect target.
type AuthorizeCodeResponse struct {
	Code        string
	State       string
	RedirectURL string
	ExpiresAt   time.Time
}

// String redacts Code when logging AuthorizeCodeResponse.
func (r AuthorizeCodeResponse) String() string {
	return fmt.Sprintf("AuthorizeCodeResponse{State:%q, ExpiresAt:%q, Code:\"[REDACTED]\"}", r.State, r.ExpiresAt.Format(time.RFC3339))
}

// GoString redacts Code when formatting with %#v.
func (r AuthorizeCodeResponse) GoString() string {
	return r.String()
}

// TokenExchangeRequest holds parameters for POST /oauth/token or programmatic ExchangeToken calls.
type TokenExchangeRequest struct {
	GrantType            string
	ClientID             string
	ClientSecret         string
	ClientCertificate    *x509.Certificate
	Code                 string
	RedirectURI          string
	CodeVerifier         string
	RefreshToken         string
	DeviceCode           string
	AuthReqID            string
	PreAuthorizedCode    string
	TxCode               string
	SubjectToken         string
	SubjectTokenType     string
	ActorToken           string
	ActorTokenType       string
	RequestedTokenType   string
	Resource             string
	DPoPJKT              string
	CertThumbprint       string
	Scopes               []string
	Audience             string
	AuthorizationDetails []AuthorizationDetail
}

// TokenResponse represents an RFC 6749 §5.1 / OpenID Connect Core §3.1.3.3 / RFC 8693 / OpenID4VCI token response.
type TokenResponse struct {
	AccessToken          string                `json:"access_token"`
	IssuedTokenType      string                `json:"issued_token_type,omitempty"`
	TokenType            string                `json:"token_type"`
	ExpiresIn            int64                 `json:"expires_in"`
	RefreshToken         string                `json:"refresh_token,omitempty"`
	IDToken              string                `json:"id_token,omitempty"`
	Scope                string                `json:"scope,omitempty"`
	CNonce               string                `json:"c_nonce,omitempty"`
	CNonceExpiresIn      int64                 `json:"c_nonce_expires_in,omitempty"`
	AuthorizationDetails []AuthorizationDetail `json:"authorization_details,omitempty"`
}

// String redacts AccessToken and RefreshToken when logging TokenResponse.
func (r TokenResponse) String() string {
	return fmt.Sprintf("TokenResponse{TokenType:%q, ExpiresIn:%d, Scope:%q, AccessToken:\"[REDACTED]\"}", r.TokenType, r.ExpiresIn, r.Scope)
}

// GoString redacts tokens when formatting with %#v.
func (r TokenResponse) GoString() string {
	return r.String()
}

// AccessTokenConfirmation represents the RFC 7800 / RFC 8705 §3.1 / RFC 9449 §6.1 cnf (confirmation) claim.
type AccessTokenConfirmation struct {
	JKT     string `json:"jkt,omitempty"`
	X5TS256 string `json:"x5t#S256,omitempty"`
}

// TokenConfirmation aliases AccessTokenConfirmation for JWT and Token Introspection cnf claims.
type TokenConfirmation = AccessTokenConfirmation

// AccessTokenClaims represents the verified claims of an OAuth 2.0 access token (RFC 9068 / RFC 9449 / RFC 9396 profile).
type AccessTokenClaims struct {
	Issuer               string                   `json:"iss"`
	Subject              string                   `json:"sub"`
	Audience             []string                 `json:"aud"`
	ClientID             string                   `json:"client_id"`
	AccountID            string                   `json:"account_id,omitempty"`
	TenantID             string                   `json:"tenant_id,omitempty"`
	GrantType            string                   `json:"gty,omitempty"`
	Scope                string                   `json:"scope,omitempty"`
	Scopes               []string                 `json:"-"`
	AuthorizationDetails []AuthorizationDetail    `json:"authorization_details,omitempty"`
	JWTID                string                   `json:"jti"`
	FamilyID             string                   `json:"fid,omitempty"`
	SecurityEpoch        int64                    `json:"epoch,omitempty"`
	ACR                  string                   `json:"acr,omitempty"`
	AuthTime             int64                    `json:"auth_time,omitempty"`
	Act                  map[string]any           `json:"act,omitempty"`
	MayAct               map[string]any           `json:"may_act,omitempty"`
	Confirmation         *AccessTokenConfirmation `json:"cnf,omitempty"`
	IssuedAt             int64                    `json:"iat"`
	NotBefore            int64                    `json:"nbf"`
	ExpiresAt            int64                    `json:"exp"`
}

// IntrospectionResponse represents an RFC 7662 §2.2 / RFC 9449 §6.2 / RFC 9396 §9.2 / RFC 9470 OAuth 2.0 Token Introspection response.
type IntrospectionResponse struct {
	Active               bool                     `json:"active"`
	Scope                string                   `json:"scope,omitempty"`
	ClientID             string                   `json:"client_id,omitempty"`
	Username             string                   `json:"username,omitempty"`
	TokenType            string                   `json:"token_type,omitempty"`
	Exp                  int64                    `json:"exp,omitempty"`
	Iat                  int64                    `json:"iat,omitempty"`
	Nbf                  int64                    `json:"nbf,omitempty"`
	Sub                  string                   `json:"sub,omitempty"`
	Aud                  []string                 `json:"aud,omitempty"`
	Iss                  string                   `json:"iss,omitempty"`
	Jti                  string                   `json:"jti,omitempty"`
	TenantID             string                   `json:"tenant_id,omitempty"`
	SecurityEpoch        int64                    `json:"security_epoch,omitempty"`
	ACR                  string                   `json:"acr,omitempty"`
	AuthTime             int64                    `json:"auth_time,omitempty"`
	Act                  map[string]any           `json:"act,omitempty"`
	MayAct               map[string]any           `json:"may_act,omitempty"`
	Confirmation         *AccessTokenConfirmation `json:"cnf,omitempty"`
	AuthorizationDetails []AuthorizationDetail    `json:"authorization_details,omitempty"`
}

// TokenIntrospectionResponse aliases IntrospectionResponse for RFC 7662 / RFC 9396 callers.
type TokenIntrospectionResponse = IntrospectionResponse

// OAuth2Server is a standalone RFC 9700 / FAPI 2.0-capable OAuth 2.0 Authorization Server supporting
// authorization_code (mandatory S256 PKCE + consumed-code replay family revocation), RFC 9449 DPoP,
// RFC 9126 PAR, RFC 9101 JAR, RFC 9396 RAR, RFC 8628 Device Authorization Grant, RFC 7591 Dynamic Client Registration,
// refresh_token (rotation + reuse family revocation), client_credentials, RFC 7009 revocation,
// RFC 7662 introspection, and strict issuer/audience/scope/epoch access token verification.
type OAuth2Server struct {
	cfg                   OAuth2ServerConfig
	signingKey            []byte
	hasher                *PasswordHasher
	dpopReplayCache       *DPoPReplayCache
	clientAssertionReplay *DPoPReplayCache
	jarReplayCache        *DPoPReplayCache
	credentialSigner      any
	credentialAlg         string
	credentialPubJWK      map[string]any
	vpEncryptionKeys      []JWEKeyMaterial
	vpSigner              any
	vpSigningAlg          string
	vpSigningKID          string
	caepHub               *CAEPStreamHub
	caepCache             *CAEPStateCache

	mu                   sync.RWMutex
	clients              map[string]OAuthClientConfig
	dynamicClientCount   int
	authCodes            map[string]*authCodeRecord
	parTickets           map[string]*parTicketRecord
	parOrder             []string
	deviceByHash         map[string]*deviceCodeRecord
	deviceHashByUserCode map[string]string
	deviceOrder          []string
	cibaByHash           map[string]*cibaAuthRecord
	cibaOrder            []string
	cNonces              map[string]time.Time
	cNonceOrder          []string
	preAuthOffers        map[string]*preAuthOfferRecord
	preAuthOrder         []string
	vciTokenGrants       map[string]*vciTokenGrantRecord
	deferredCreds        map[string]*deferredCredentialRecord
	deferredOrder        []string
	vpByID               map[string]*vpSessionRecord
	vpIDByStateHash      map[string]string
	vpOrder              []string
	statusLists          map[string]*registeredStatusList
	accessByJTI          map[string]*accessTokenRecord
	accessByHash         map[string]string // sha256(rawToken) -> JTI
	refreshByHash        map[string]*refreshTokenRecord
	familyAccess         map[string][]string // familyID -> []JTI
	familyRefresh        map[string][]string // familyID -> []refreshTokenHash
	revokedFamilies      map[string]time.Time
}

// NewOAuth2Server validates cfg and constructs a ready-to-use OAuth2Server.
func NewOAuth2Server(cfg OAuth2ServerConfig) (*OAuth2Server, error) {
	issuer := strings.TrimSpace(cfg.Issuer)
	if issuer == "" {
		issuer = "https://auth.rawgo.local"
	}
	cfg.Issuer = issuer

	if strings.TrimSpace(cfg.DefaultAudience) == "" {
		cfg.DefaultAudience = issuer
	}
	if cfg.AuthCodeTTL <= 0 {
		cfg.AuthCodeTTL = 90 * time.Second
	}
	if cfg.AccessTokenTTL <= 0 {
		cfg.AccessTokenTTL = 15 * time.Minute
	}
	if cfg.RefreshTokenTTL <= 0 {
		cfg.RefreshTokenTTL = 14 * 24 * time.Hour
	}
	if cfg.PARTicketTTL <= 0 {
		cfg.PARTicketTTL = 60 * time.Second
	}
	if cfg.PARMaxTickets <= 0 {
		cfg.PARMaxTickets = 4096
	}
	if cfg.DeviceCodeTTL <= 0 {
		cfg.DeviceCodeTTL = 600 * time.Second
	}
	if cfg.DevicePollInterval <= 0 {
		cfg.DevicePollInterval = 5 * time.Second
	}
	if strings.TrimSpace(cfg.DeviceVerificationURI) == "" {
		cfg.DeviceVerificationURI = strings.TrimRight(issuer, "/") + "/oauth/device"
	}
	if cfg.DeviceMaxPending <= 0 {
		cfg.DeviceMaxPending = 4096
	}
	if cfg.DPoPNonceTTL <= 0 {
		cfg.DPoPNonceTTL = 5 * time.Minute
	}
	if cfg.DPoPMaxClockSkew <= 0 {
		cfg.DPoPMaxClockSkew = 60 * time.Second
	}
	if cfg.DPoPReplayCacheSize <= 0 {
		cfg.DPoPReplayCacheSize = 16384
	}
	if cfg.CIBAAuthReqTTL <= 0 {
		cfg.CIBAAuthReqTTL = 300 * time.Second
	}
	if cfg.CIBAMaxExpiry <= 0 {
		cfg.CIBAMaxExpiry = cfg.CIBAAuthReqTTL
	}
	if cfg.CIBAPollInterval <= 0 {
		cfg.CIBAPollInterval = 5 * time.Second
	}
	if cfg.CIBAMaxPending <= 0 {
		cfg.CIBAMaxPending = 4096
	}
	if cfg.CIBACallbackTimeout <= 0 {
		cfg.CIBACallbackTimeout = 5 * time.Second
	}
	if cfg.DynamicClientMaxCount <= 0 {
		cfg.DynamicClientMaxCount = 4096
	}
	if cfg.CredentialNonceTTL <= 0 {
		cfg.CredentialNonceTTL = 5 * time.Minute
	}
	if cfg.CredentialTTL <= 0 {
		cfg.CredentialTTL = 24 * time.Hour
	}
	if cfg.Clock == nil {
		cfg.Clock = func() time.Time { return time.Now().UTC() }
	}
	hasher := cfg.Hasher
	if hasher == nil {
		hasher = DefaultPasswordHasher()
	}

	if cfg.RequireEncryptedRequestObject && len(cfg.RequestObjectEncryptionKeys) == 0 {
		return nil, errors.New("auth: OAuth2Server RequireEncryptedRequestObject requires at least one RequestObjectEncryptionKey")
	}
	if len(cfg.RequestObjectEncryptionKeys) > 0 {
		clonedEncKeys := make([]JWEKeyMaterial, len(cfg.RequestObjectEncryptionKeys))
		for i, k := range cfg.RequestObjectEncryptionKeys {
			cp := k.Clone()
			if strings.TrimSpace(cp.Alg) == "dir" {
				if len(cp.AllowDirectCEK) != 32 {
					return nil, ErrInvalidJWE
				}
			} else {
				if cp.RSAPrivateKey == nil && cp.ECDHPrivateKey == nil {
					return nil, ErrInvalidJWE
				}
				if _, err := cp.PublicJWK(); err != nil {
					return nil, err
				}
			}
			clonedEncKeys[i] = cp
		}
		cfg.RequestObjectEncryptionKeys = clonedEncKeys
	}

	var credSigner any
	var credAlg string
	var credPubJWK map[string]any
	if cfg.CredentialSigningKey != nil {
		resolvedAlg, err := resolveAsymmetricSigningAlg(cfg.CredentialSigningKey, cfg.CredentialSigningAlg)
		if err != nil {
			return nil, err
		}
		pubJWK, _, err := publicJWKFromSignerOrVerifier(cfg.CredentialSigningKey, cfg.CredentialSigningKID)
		if err != nil {
			return nil, err
		}
		credSigner = cfg.CredentialSigningKey
		credAlg = resolvedAlg
		credPubJWK = pubJWK
	} else {
		genKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, err
		}
		pubJWK, resolvedAlg, err := publicJWKFromSignerOrVerifier(genKey, cfg.CredentialSigningKID)
		if err != nil {
			return nil, err
		}
		credSigner = genKey
		credAlg = resolvedAlg
		credPubJWK = pubJWK
	}

	var key []byte
	if len(cfg.SigningKey) == 0 {
		key = make([]byte, 32)
		if _, err := io.ReadFull(rand.Reader, key); err != nil {
			return nil, err
		}
	} else {
		if len(cfg.SigningKey) < 32 {
			return nil, errors.New("auth: OAuth2Server SigningKey must be at least 32 bytes")
		}
		key = slices.Clone(cfg.SigningKey)
	}

	if len(cfg.AuthorizationDetailsTypesSupported) > 0 {
		dedup := make([]string, 0, len(cfg.AuthorizationDetailsTypesSupported))
		for _, t := range cfg.AuthorizationDetailsTypesSupported {
			trimmed := strings.TrimSpace(t)
			if trimmed == "" {
				return nil, ErrInvalidAuthorizationDetails
			}
			if !slices.Contains(dedup, trimmed) {
				dedup = append(dedup, trimmed)
			}
		}
		cfg.AuthorizationDetailsTypesSupported = dedup
	}

	srv := &OAuth2Server{
		cfg:                   cfg,
		signingKey:            key,
		hasher:                hasher,
		dpopReplayCache:       NewDPoPReplayCache(cfg.DPoPReplayCacheSize),
		clientAssertionReplay: NewDPoPReplayCache(cfg.DPoPReplayCacheSize),
		jarReplayCache:        NewDPoPReplayCache(cfg.DPoPReplayCacheSize),
		credentialSigner:      credSigner,
		credentialAlg:         credAlg,
		credentialPubJWK:      credPubJWK,
		clients:               make(map[string]OAuthClientConfig, len(cfg.Clients)),
		authCodes:             make(map[string]*authCodeRecord),
		parTickets:            make(map[string]*parTicketRecord),
		deviceByHash:          make(map[string]*deviceCodeRecord),
		deviceHashByUserCode:  make(map[string]string),
		cibaByHash:            make(map[string]*cibaAuthRecord),
		cNonces:               make(map[string]time.Time),
		preAuthOffers:         make(map[string]*preAuthOfferRecord),
		vciTokenGrants:        make(map[string]*vciTokenGrantRecord),
		deferredCreds:         make(map[string]*deferredCredentialRecord),
		vpByID:                make(map[string]*vpSessionRecord),
		vpIDByStateHash:       make(map[string]string),
		statusLists:           make(map[string]*registeredStatusList),
		accessByJTI:           make(map[string]*accessTokenRecord),
		accessByHash:          make(map[string]string),
		refreshByHash:         make(map[string]*refreshTokenRecord),
		familyAccess:          make(map[string][]string),
		familyRefresh:         make(map[string][]string),
		revokedFamilies:       make(map[string]time.Time),
	}
	if err := srv.initOpenID4VP(); err != nil {
		return nil, err
	}
	srv.initOpenID4VCIAndCAEP()

	for _, cl := range cfg.Clients {
		if err := srv.RegisterClient(cl); err != nil {
			return nil, err
		}
	}
	return srv, nil
}

func (s *OAuth2Server) now() time.Time {
	return s.cfg.Clock().UTC()
}

func (s *OAuth2Server) supportedACRValues() []string {
	if len(s.cfg.ACRValuesSupported) > 0 {
		return slices.Clone(s.cfg.ACRValuesSupported)
	}
	return []string{ACRPhishingResistantHardware, ACRMultiFactor, ACRPassword}
}

// Issuer returns the server's configured issuer identifier.
func (s *OAuth2Server) Issuer() string {
	return s.cfg.Issuer
}

// RegisterClient validates and registers (or updates) an OAuthClientConfig in the server registry.
func (s *OAuth2Server) RegisterClient(cl OAuthClientConfig) error {
	if err := s.validateAndNormalizeClientConfig(&cl); err != nil {
		return err
	}
	s.mu.Lock()
	s.clients[cl.ClientID] = cl.Clone()
	s.mu.Unlock()
	return nil
}

// GetClient looks up a registered OAuthClientConfig by clientID.
func (s *OAuth2Server) GetClient(clientID string) (OAuthClientConfig, bool) {
	s.mu.RLock()
	cl, ok := s.clients[strings.TrimSpace(clientID)]
	s.mu.RUnlock()
	if !ok {
		return OAuthClientConfig{}, false
	}
	return cl.Clone(), true
}

func (s *OAuth2Server) verifyClientSecret(ctx context.Context, cl OAuthClientConfig, rawSecret string) bool {
	if cl.Public {
		return rawSecret == ""
	}
	if rawSecret == "" || cl.ClientSecretHash == "" {
		return false
	}
	stored := cl.ClientSecretHash
	if strings.HasPrefix(stored, "$argon2id$") {
		ok, _, err := s.hasher.VerifyContext(ctx, rawSecret, stored)
		return err == nil && ok
	}
	if strings.HasPrefix(stored, "sha256:") {
		expected := HashClientSecretSHA256(rawSecret)
		if len(expected) == len(stored) && subtle.ConstantTimeCompare([]byte(expected), []byte(stored)) == 1 {
			return true
		}
		// Also accept raw sha256 hex after "sha256:" prefix in case caller hashed rawSecret directly with SHA-256.
		rawSum := sha256.Sum256([]byte(rawSecret))
		rawHex := "sha256:" + hex.EncodeToString(rawSum[:])
		return len(rawHex) == len(stored) && subtle.ConstantTimeCompare([]byte(rawHex), []byte(stored)) == 1
	}
	if len(stored) == 64 {
		rawSum := sha256.Sum256([]byte(rawSecret))
		rawHex := hex.EncodeToString(rawSum[:])
		return subtle.ConstantTimeCompare([]byte(rawHex), []byte(strings.ToLower(stored))) == 1
	}
	return false
}

func normalizeScopeList(scopes []string) ([]string, error) {
	if len(scopes) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(scopes))
	for _, raw := range scopes {
		for _, tok := range strings.Fields(raw) {
			for i := 0; i < len(tok); i++ {
				// RFC 6749 §3.3: NQCHAR = %x21 / %x23-5B / %x5D-7E
				b := tok[i]
				if b < 0x21 || b > 0x7e || b == '"' || b == '\\' {
					return nil, ErrInvalidScope
				}
			}
			if !slices.Contains(out, tok) {
				out = append(out, tok)
			}
		}
	}
	return out, nil
}

func validateRequestedScopes(requested, allowed []string) ([]string, error) {
	normReq, err := normalizeScopeList(requested)
	if err != nil {
		return nil, err
	}
	if len(normReq) == 0 {
		return nil, nil
	}
	for _, sc := range normReq {
		if !slices.Contains(allowed, sc) {
			return nil, ErrInvalidScope
		}
	}
	return normReq, nil
}

func (s *OAuth2Server) resolveAudiences(requested string, cl OAuthClientConfig) ([]string, error) {
	reqAud := strings.TrimSpace(requested)
	if reqAud != "" {
		if len(cl.Audiences) > 0 && !slices.Contains(cl.Audiences, reqAud) {
			return nil, ErrInvalidAudience
		}
		return []string{reqAud}, nil
	}
	if len(cl.Audiences) > 0 {
		return slices.Clone(cl.Audiences), nil
	}
	return []string{s.cfg.DefaultAudience}, nil
}

// Authorize validates an OAuth 2.0 Authorization Code request with mandatory S256 PKCE (RFC 9700 §2.1.1),
// optional RFC 9101 JAR signed `request` object verification, optional RFC 9126 PAR request_uri consumption,
// optional RFC 9396 Rich Authorization Requests (`authorization_details`), optional RFC 9449 dpop_jkt binding,
// and exact byte-for-byte redirect_uri matching, returning a short-lived single-use authorization code.
func (s *OAuth2Server) Authorize(ctx context.Context, req AuthorizeCodeRequest) (*AuthorizeCodeResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	accountID := strings.TrimSpace(req.AccountID)
	if accountID == "" {
		return nil, ErrUnauthenticated
	}

	rawRequestObj := strings.TrimSpace(req.RequestObject)
	rawRequestURI := strings.TrimSpace(req.RequestURI)
	if rawRequestObj != "" && rawRequestURI != "" {
		return nil, ErrInvalidRequestObject
	}

	var jarClaims *AuthorizationRequestClaims
	if rawRequestObj != "" {
		var err error
		jarClaims, err = s.VerifyAuthorizationRequestObject(rawRequestObj, req.ClientID)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(req.ClientID) == "" {
			req.ClientID = jarClaims.ClientID
		}
	}

	cl, ok := s.GetClient(req.ClientID)
	if !ok {
		return nil, ErrInvalidClient
	}
	if !slices.Contains(cl.AllowedGrantTypes, GrantTypeAuthorizationCode) {
		return nil, ErrUnauthorizedClient
	}

	requireSigned := s.cfg.RequireSignedRequestObject || s.cfg.RequireEncryptedRequestObject || cl.RequireSignedRequestObject

	now := s.now()
	var (
		redirectURI   string
		scopes        []string
		audiences     []string
		authDetails   []AuthorizationDetail
		challenge     string
		state         string
		nonce         string
		dpopJKT       string
		effACRValues  string
		effMaxAge     *int64
	)

	if rawRequestURI != "" {
		parTicket, err := s.consumePARTicket(rawRequestURI, cl.ClientID, now)
		if err != nil {
			return nil, err
		}
		if requireSigned && !parTicket.FromSignedRequest {
			return nil, ErrInvalidRequestObject
		}
		if req.RedirectURI != "" && req.RedirectURI != parTicket.RedirectURI {
			return nil, ErrInvalidRedirectURI
		}
		if req.ResponseType != "" && req.ResponseType != "code" {
			return nil, ErrUnsupportedGrantType
		}
		if req.CodeChallenge != "" && req.CodeChallenge != parTicket.CodeChallenge {
			return nil, ErrInvalidRequestURI
		}
		narrowedConsent, err := s.ValidateAndNarrowAuthorizationDetails(req.AuthorizationDetails, parTicket.AuthorizationDetails, cl)
		if err != nil {
			return nil, err
		}
		redirectURI = parTicket.RedirectURI
		scopes = slices.Clone(parTicket.Scopes)
		audiences = slices.Clone(parTicket.Audience)
		authDetails = narrowedConsent
		challenge = parTicket.CodeChallenge
		state = parTicket.State
		if state == "" && !requireSigned {
			state = req.State
		}
		nonce = parTicket.Nonce
		if nonce == "" && !requireSigned {
			nonce = req.Nonce
		}
		dpopJKT = parTicket.DPoPJKT
		if dpopJKT == "" && !requireSigned && strings.TrimSpace(req.DPoPJKT) != "" {
			if !isValidJWKThumbprint(strings.TrimSpace(req.DPoPJKT)) {
				return nil, ErrInvalidDPoPProof
			}
			dpopJKT = strings.TrimSpace(req.DPoPJKT)
		}
		effACRValues = parTicket.ACRValues
		if effACRValues == "" && !requireSigned {
			effACRValues = req.ACRValues
		}
		if parTicket.MaxAge != nil {
			v := *parTicket.MaxAge
			effMaxAge = &v
		} else if req.MaxAge != nil && !requireSigned {
			v := *req.MaxAge
			effMaxAge = &v
		}
	} else {
		if cl.RequirePAR {
			return nil, ErrPARRequired
		}
		if jarClaims == nil && requireSigned {
			return nil, ErrInvalidRequestObject
		}

		effRedirectURI := req.RedirectURI
		effResponseType := req.ResponseType
		effScopes := req.Scopes
		effAudience := req.Audience
		effState := req.State
		effNonce := req.Nonce
		effChallenge := req.CodeChallenge
		effChallengeMethod := req.CodeChallengeMethod
		effDPoPJKT := req.DPoPJKT
		effAuthDetails := req.AuthorizationDetails
		effACRValues = req.ACRValues
		if req.MaxAge != nil {
			v := *req.MaxAge
			effMaxAge = &v
		}

		if jarClaims != nil {
			if requireSigned {
				effRedirectURI = jarClaims.RedirectURI
				effResponseType = jarClaims.ResponseType
				effScopes = nil
				if strings.TrimSpace(jarClaims.Scope) != "" {
					effScopes = strings.Fields(jarClaims.Scope)
				}
				effAudience = jarClaims.resourceAudience
				effState = jarClaims.State
				effNonce = jarClaims.Nonce
				effChallenge = jarClaims.CodeChallenge
				effChallengeMethod = jarClaims.CodeChallengeMethod
				effDPoPJKT = jarClaims.DPoPJKT
				effAuthDetails = jarClaims.AuthorizationDetails
				effACRValues = jarClaims.ACRValues
				if jarClaims.hasMaxAge {
					v := jarClaims.MaxAge
					effMaxAge = &v
				} else {
					effMaxAge = nil
				}
			} else {
				if jarClaims.RedirectURI != "" {
					effRedirectURI = jarClaims.RedirectURI
				}
				if jarClaims.ResponseType != "" {
					effResponseType = jarClaims.ResponseType
				}
				if strings.TrimSpace(jarClaims.Scope) != "" {
					effScopes = strings.Fields(jarClaims.Scope)
				}
				if jarClaims.resourceAudience != "" {
					effAudience = jarClaims.resourceAudience
				}
				if jarClaims.State != "" {
					effState = jarClaims.State
				}
				if jarClaims.Nonce != "" {
					effNonce = jarClaims.Nonce
				}
				if jarClaims.CodeChallenge != "" {
					effChallenge = jarClaims.CodeChallenge
				}
				if jarClaims.CodeChallengeMethod != "" {
					effChallengeMethod = jarClaims.CodeChallengeMethod
				}
				if jarClaims.DPoPJKT != "" {
					effDPoPJKT = jarClaims.DPoPJKT
				}
				if len(jarClaims.AuthorizationDetails) > 0 {
					effAuthDetails = jarClaims.AuthorizationDetails
				}
				if jarClaims.ACRValues != "" {
					effACRValues = jarClaims.ACRValues
				}
				if jarClaims.hasMaxAge {
					v := jarClaims.MaxAge
					effMaxAge = &v
				}
			}
		}

		if effResponseType != "" && effResponseType != "code" {
			return nil, ErrUnsupportedGrantType
		}

		// Exact byte-for-byte RedirectURI validation against client allowlist.
		if err := ValidateOAuthRedirectURI(effRedirectURI); err != nil {
			return nil, err
		}
		if !matchesExactRedirectURI(effRedirectURI, cl.RedirectURIs) {
			return nil, ErrInvalidRedirectURI
		}

		// RFC 9700 §2.1.1: PKCE with S256 is MANDATORY for all authorization code requests!
		challenge = strings.TrimSpace(effChallenge)
		if challenge == "" {
			return nil, ErrPKCERequired
		}
		if effChallengeMethod != "S256" {
			return nil, ErrPKCEPlainForbidden
		}
		if !isValidPKCES256Challenge(challenge) {
			return nil, ErrPKCERequired
		}

		var err error
		scopes, err = validateRequestedScopes(effScopes, cl.AllowedScopes)
		if err != nil {
			return nil, err
		}
		audiences, err = s.resolveAudiences(effAudience, cl)
		if err != nil {
			return nil, err
		}
		authDetails, err = s.validateAuthorizationDetailsForClient(effAuthDetails, cl)
		if err != nil {
			return nil, err
		}
		if trimmedJKT := strings.TrimSpace(effDPoPJKT); trimmedJKT != "" {
			if !isValidJWKThumbprint(trimmedJKT) {
				return nil, ErrInvalidDPoPProof
			}
			dpopJKT = trimmedJKT
		}
		redirectURI = effRedirectURI
		state = effState
		nonce = effNonce
	}

	// RFC 9470 §4-5 / OpenID Connect Core §3.1.2.1: Enforce max_age and acr_values step-up requirements.
	if effMaxAge != nil && *effMaxAge < 0 {
		return nil, ErrInvalidBackchannelRequest
	}
	sessionACR := strings.TrimSpace(req.ACR)
	sessionAuthTime := now
	if !req.AuthTime.IsZero() {
		sessionAuthTime = req.AuthTime.UTC()
	} else if effMaxAge != nil {
		return nil, ErrUnmetAuthenticationRequirements
	}
	if effMaxAge != nil {
		maxAgeDur := time.Duration(*effMaxAge) * time.Second
		if now.Sub(sessionAuthTime) > maxAgeDur {
			return nil, ErrUnmetAuthenticationRequirements
		}
	}
	if requestedACRs := strings.Fields(effACRValues); len(requestedACRs) > 0 {
		if sessionACR == "" || !slices.Contains(requestedACRs, sessionACR) {
			if !s.cfg.AllowBestEffortACR {
				return nil, ErrUnmetAuthenticationRequirements
			}
		}
	}

	tenantID := NormalizeTenant(req.TenantID)
	var epoch int64 = 1
	if s.cfg.Store != nil {
		acct, err := s.cfg.Store.GetAccountByID(ctx, accountID)
		if err != nil {
			if errors.Is(err, ErrAccountNotFound) {
				return nil, err
			}
			return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		if err := checkAccountEligibility(acct, now, s.cfg.RequireEmailVerified); err != nil {
			return nil, err
		}
		epoch = acct.SecurityEpoch
		if req.TenantID == "" && acct.TenantID != "" {
			tenantID = NormalizeTenant(acct.TenantID)
		}
	}

	rawRand, err := randomBase64URL(32)
	if err != nil {
		return nil, err
	}
	rawCode := "rgo_ac_" + rawRand
	codeHash := sha256Hex("oauth2-code:" + rawCode)
	familyID, err := randomHexID(16)
	if err != nil {
		return nil, err
	}

	exp := now.Add(s.cfg.AuthCodeTTL)
	rec := &authCodeRecord{
		CodeHash:             codeHash,
		FamilyID:             "fam_" + familyID,
		ClientID:             cl.ClientID,
		AccountID:            accountID,
		TenantID:             tenantID,
		RedirectURI:          redirectURI,
		Scopes:               scopes,
		Audience:             audiences,
		AuthorizationDetails: authDetails,
		CodeChallenge:        challenge,
		CodeChallengeMethod:  "S256",
		Nonce:                nonce,
		DPoPJKT:              dpopJKT,
		ACR:                  sessionACR,
		AuthTime:             sessionAuthTime.Unix(),
		SecurityEpoch:        epoch,
		IssuedAt:             now,
		ExpiresAt:            exp,
	}

	s.mu.Lock()
	s.authCodes[codeHash] = rec
	s.mu.Unlock()

	u, err := url.Parse(redirectURI)
	if err != nil {
		return nil, ErrInvalidRedirectURI
	}
	q := u.Query()
	q.Set("code", rawCode)
	if state != "" {
		q.Set("state", state)
	}
	u.RawQuery = q.Encode()

	return &AuthorizeCodeResponse{
		Code:        rawCode,
		State:       state,
		RedirectURL: u.String(),
		ExpiresAt:   exp,
	}, nil
}

// CreateAuthorizationCode is an alias for Authorize.
func (s *OAuth2Server) CreateAuthorizationCode(ctx context.Context, req AuthorizeCodeRequest) (*AuthorizeCodeResponse, error) {
	return s.Authorize(ctx, req)
}

// AuthorizeCode is an alias for Authorize.
func (s *OAuth2Server) AuthorizeCode(ctx context.Context, req AuthorizeCodeRequest) (*AuthorizeCodeResponse, error) {
	return s.Authorize(ctx, req)
}

// ExchangeToken executes an RFC 9700 / RFC 8628 / RFC 8705 / OpenID CIBA OAuth 2.0 token grant
// (authorization_code, refresh_token, client_credentials, device_code, or ciba).
func (s *OAuth2Server) ExchangeToken(ctx context.Context, req TokenExchangeRequest) (*TokenResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch strings.TrimSpace(req.GrantType) {
	case GrantTypeAuthorizationCode:
		return s.exchangeAuthorizationCode(ctx, req)
	case GrantTypeRefreshToken:
		return s.exchangeRefreshToken(ctx, req)
	case GrantTypeClientCredentials:
		return s.exchangeClientCredentials(ctx, req)
	case GrantTypeDeviceCode:
		return s.exchangeDeviceCode(ctx, req)
	case GrantTypeCIBA:
		return s.exchangeCIBA(ctx, req)
	case GrantTypePreAuthorizedCode:
		return s.exchangePreAuthorizedCode(ctx, req)
	case GrantTypeTokenExchange:
		return s.exchangeTokenRFC8693(ctx, req)
	default:
		return nil, ErrUnsupportedGrantType
	}
}

func (s *OAuth2Server) authenticateClientForGrant(ctx context.Context, clientID, clientSecret, requiredGrant string) (OAuthClientConfig, error) {
	return s.authenticateClient(ctx, clientID, clientSecret, nil, requiredGrant, false)
}

func (s *OAuth2Server) exchangeAuthorizationCode(ctx context.Context, req TokenExchangeRequest) (*TokenResponse, error) {
	now := s.now()
	rawCode := strings.TrimSpace(req.Code)
	if rawCode == "" {
		return nil, ErrInvalidGrant
	}
	codeHash := sha256Hex("oauth2-code:" + rawCode)

	// RFC 9700 §4.1.3: Check for consumed authorization code replay FIRST so that ANY second presentation
	// of an already-used code immediately revokes the entire token family issued from that code!
	s.mu.Lock()
	existingCode, codeExists := s.authCodes[codeHash]
	if codeExists && existingCode.Consumed {
		s.revokeFamilyLocked(existingCode.FamilyID, now)
		s.mu.Unlock()
		return nil, ErrAuthorizationCodeReplay
	}
	s.mu.Unlock()

	cl, err := s.authenticateClient(ctx, req.ClientID, req.ClientSecret, req.ClientCertificate, GrantTypeAuthorizationCode, false)
	if err != nil {
		return nil, err
	}
	effectiveCertThumb, err := s.resolveTokenCertThumbprint(ctx, cl, req.ClientCertificate, req.CertThumbprint)
	if err != nil {
		return nil, err
	}

	// Pre-fetch live account state outside s.mu lock if Store is configured.
	var liveEpoch int64
	var liveUsername string
	var liveAcct *Account
	if codeExists && s.cfg.Store != nil && existingCode.AccountID != "" {
		acct, err := s.cfg.Store.GetAccountByID(ctx, existingCode.AccountID)
		if err != nil {
			return nil, ErrInvalidGrant
		}
		if err := checkAccountEligibility(acct, now, s.cfg.RequireEmailVerified); err != nil {
			return nil, ErrInvalidGrant
		}
		liveAcct = acct
		liveEpoch = acct.SecurityEpoch
		liveUsername = acct.Username
		if liveUsername == "" {
			liveUsername = acct.Email
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok := s.authCodes[codeHash]
	if !ok {
		return nil, ErrInvalidGrant
	}
	if rec.Consumed {
		s.revokeFamilyLocked(rec.FamilyID, now)
		return nil, ErrAuthorizationCodeReplay
	}

	// Burn single-use code on presentation so an attacker cannot brute-force redirect_uri or code_verifier!
	rec.Consumed = true
	rec.ConsumedAt = now

	if subtle.ConstantTimeCompare([]byte(rec.ClientID), []byte(cl.ClientID)) != 1 {
		return nil, ErrInvalidGrant
	}
	if !now.Before(rec.ExpiresAt) {
		return nil, ErrInvalidGrant
	}
	if len(req.RedirectURI) != len(rec.RedirectURI) || subtle.ConstantTimeCompare([]byte(req.RedirectURI), []byte(rec.RedirectURI)) != 1 {
		return nil, fmt.Errorf("%w: %w", ErrInvalidGrant, ErrInvalidRedirectURI)
	}
	if !isValidPKCEVerifier(req.CodeVerifier) {
		return nil, fmt.Errorf("%w: %w", ErrInvalidGrant, ErrPKCEVerificationFailed)
	}
	computedChallenge := ComputePKCES256Challenge(req.CodeVerifier)
	if len(computedChallenge) != len(rec.CodeChallenge) || subtle.ConstantTimeCompare([]byte(computedChallenge), []byte(rec.CodeChallenge)) != 1 {
		return nil, fmt.Errorf("%w: %w", ErrInvalidGrant, ErrPKCEVerificationFailed)
	}
	if s.cfg.Store != nil && rec.AccountID != "" && liveEpoch != rec.SecurityEpoch {
		return nil, ErrInvalidGrant
	}

	reqJKT := strings.TrimSpace(req.DPoPJKT)
	if reqJKT != "" && !isValidJWKThumbprint(reqJKT) {
		return nil, ErrInvalidDPoPProof
	}
	if cl.RequireDPoP && reqJKT == "" {
		return nil, ErrDPoPRequired
	}
	if rec.DPoPJKT != "" {
		if reqJKT == "" || subtle.ConstantTimeCompare([]byte(reqJKT), []byte(rec.DPoPJKT)) != 1 {
			return nil, ErrInvalidDPoPProof
		}
	}
	effectiveJKT := reqJKT
	if effectiveJKT == "" {
		effectiveJKT = rec.DPoPJKT
	}

	scopes := slices.Clone(rec.Scopes)
	if len(req.Scopes) > 0 {
		downscoped, err := validateRequestedScopes(req.Scopes, rec.Scopes)
		if err != nil {
			return nil, err
		}
		scopes = downscoped
	}

	audiences := slices.Clone(rec.Audience)
	if strings.TrimSpace(req.Audience) != "" {
		if !slices.Contains(rec.Audience, strings.TrimSpace(req.Audience)) {
			return nil, ErrInvalidAudience
		}
		audiences = []string{strings.TrimSpace(req.Audience)}
	}

	authDetails, err := s.ValidateAndNarrowAuthorizationDetails(req.AuthorizationDetails, rec.AuthorizationDetails, cl)
	if err != nil {
		return nil, err
	}

	epoch := rec.SecurityEpoch
	if liveEpoch > 0 {
		epoch = liveEpoch
	}

	rawAccess, err := s.mintAccessTokenWithAuthContextLocked(
		GrantTypeAuthorizationCode,
		rec.FamilyID,
		cl.ClientID,
		rec.AccountID,
		liveUsername,
		rec.TenantID,
		audiences,
		scopes,
		authDetails,
		epoch,
		effectiveJKT,
		effectiveCertThumb,
		rec.ACR,
		rec.AuthTime,
		now,
	)
	if err != nil {
		return nil, err
	}

	var rawRefresh string
	if slices.Contains(cl.AllowedGrantTypes, GrantTypeRefreshToken) {
		rawRefresh, err = s.mintRefreshTokenWithAuthContextLocked(
			rec.FamilyID,
			cl.ClientID,
			rec.AccountID,
			rec.TenantID,
			audiences,
			scopes,
			authDetails,
			epoch,
			effectiveJKT,
			effectiveCertThumb,
			rec.ACR,
			rec.AuthTime,
			now,
		)
		if err != nil {
			return nil, err
		}
	}

	var rawIDToken string
	if slices.Contains(scopes, "openid") && rec.AccountID != "" {
		rawIDToken, err = s.signOIDCIDTokenExt(
			cl.ClientID,
			rec.AccountID,
			rec.TenantID,
			rec.Nonce,
			scopes,
			rawAccess,
			liveAcct,
			now,
			oidcIDTokenOptions{
				CertThumbprint: effectiveCertThumb,
				DPoPJKT:        effectiveJKT,
				ACR:            rec.ACR,
				AuthTime:       rec.AuthTime,
			},
		)
		if err != nil {
			return nil, err
		}
	}

	tokType := "Bearer"
	if effectiveJKT != "" {
		tokType = "DPoP"
	}
	return &TokenResponse{
		AccessToken:          rawAccess,
		TokenType:            tokType,
		ExpiresIn:            int64(s.cfg.AccessTokenTTL.Seconds()),
		RefreshToken:         rawRefresh,
		IDToken:              rawIDToken,
		Scope:                strings.Join(scopes, " "),
		AuthorizationDetails: cloneAuthorizationDetails(authDetails),
	}, nil
}

func (s *OAuth2Server) exchangeRefreshToken(ctx context.Context, req TokenExchangeRequest) (*TokenResponse, error) {
	now := s.now()
	rawRT := strings.TrimSpace(req.RefreshToken)
	if rawRT == "" {
		return nil, ErrInvalidGrant
	}
	rtHash := sha256Hex("oauth2-rt:" + rawRT)

	cl, err := s.authenticateClient(ctx, req.ClientID, req.ClientSecret, req.ClientCertificate, GrantTypeRefreshToken, false)
	if err != nil {
		return nil, err
	}
	presentedCertThumb, err := s.extractPresentedCertThumbprint(ctx, req.ClientCertificate, req.CertThumbprint)
	if err != nil {
		return nil, err
	}
	requiredCertThumb, err := s.resolveTokenCertThumbprint(ctx, cl, req.ClientCertificate, req.CertThumbprint)
	if err != nil {
		return nil, err
	}

	s.mu.RLock()
	peekRT, rtExists := s.refreshByHash[rtHash]
	var peekAcctID string
	if rtExists {
		peekAcctID = peekRT.AccountID
	}
	s.mu.RUnlock()

	var liveEpoch int64
	var liveUsername string
	if rtExists && s.cfg.Store != nil && peekAcctID != "" {
		acct, err := s.cfg.Store.GetAccountByID(ctx, peekAcctID)
		if err != nil {
			s.mu.Lock()
			if r, ok := s.refreshByHash[rtHash]; ok {
				s.revokeFamilyLocked(r.FamilyID, now)
			}
			s.mu.Unlock()
			return nil, ErrInvalidGrant
		}
		if err := checkAccountEligibility(acct, now, s.cfg.RequireEmailVerified); err != nil {
			s.mu.Lock()
			if r, ok := s.refreshByHash[rtHash]; ok {
				s.revokeFamilyLocked(r.FamilyID, now)
			}
			s.mu.Unlock()
			return nil, ErrInvalidGrant
		}
		liveEpoch = acct.SecurityEpoch
		liveUsername = acct.Username
		if liveUsername == "" {
			liveUsername = acct.Email
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	rtRec, ok := s.refreshByHash[rtHash]
	if !ok {
		return nil, ErrInvalidGrant
	}
	// Client-binding check: client A must never consume or probe client B's refresh token.
	if subtle.ConstantTimeCompare([]byte(rtRec.ClientID), []byte(cl.ClientID)) != 1 {
		return nil, ErrInvalidGrant
	}

	// RFC 9700 §4.14.2: Replaying a rotated refresh token compromises the family — revoke ALL tokens in family!
	if rtRec.Rotated {
		s.revokeFamilyLocked(rtRec.FamilyID, now)
		return nil, ErrRefreshTokenReplay
	}
	if rtRec.Revoked || !s.revokedFamilies[rtRec.FamilyID].IsZero() {
		s.revokeFamilyLocked(rtRec.FamilyID, now)
		return nil, ErrInvalidGrant
	}
	if !now.Before(rtRec.ExpiresAt) {
		return nil, ErrInvalidGrant
	}
	if s.cfg.Store != nil && rtRec.AccountID != "" && liveEpoch != rtRec.SecurityEpoch {
		s.revokeFamilyLocked(rtRec.FamilyID, now)
		return nil, ErrInvalidGrant
	}

	// RFC 8705 §4: If the refresh token is bound to a client certificate thumbprint,
	// require the exact same leaf certificate thumbprint on refresh!
	if rtRec.CertThumbprint != "" {
		if len(presentedCertThumb) != len(rtRec.CertThumbprint) ||
			subtle.ConstantTimeCompare([]byte(presentedCertThumb), []byte(rtRec.CertThumbprint)) != 1 {
			return nil, ErrInvalidGrant
		}
	}
	effectiveCertThumb := rtRec.CertThumbprint
	if effectiveCertThumb == "" {
		effectiveCertThumb = requiredCertThumb
	}

	reqJKT := strings.TrimSpace(req.DPoPJKT)
	if reqJKT != "" && !isValidJWKThumbprint(reqJKT) {
		return nil, ErrInvalidDPoPProof
	}
	if cl.RequireDPoP && reqJKT == "" {
		return nil, ErrDPoPRequired
	}
	if rtRec.DPoPJKT != "" {
		if reqJKT == "" || subtle.ConstantTimeCompare([]byte(reqJKT), []byte(rtRec.DPoPJKT)) != 1 {
			return nil, ErrInvalidDPoPProof
		}
	}
	effectiveJKT := rtRec.DPoPJKT
	if effectiveJKT == "" {
		effectiveJKT = reqJKT
	}

	scopes := slices.Clone(rtRec.Scopes)
	if len(req.Scopes) > 0 {
		downscoped, err := validateRequestedScopes(req.Scopes, rtRec.Scopes)
		if err != nil {
			return nil, err
		}
		scopes = downscoped
	}

	audiences := slices.Clone(rtRec.Audience)
	if strings.TrimSpace(req.Audience) != "" {
		if !slices.Contains(rtRec.Audience, strings.TrimSpace(req.Audience)) {
			return nil, ErrInvalidAudience
		}
		audiences = []string{strings.TrimSpace(req.Audience)}
	}

	authDetails, err := s.ValidateAndNarrowAuthorizationDetails(req.AuthorizationDetails, rtRec.AuthorizationDetails, cl)
	if err != nil {
		return nil, err
	}

	// Rotate refresh token: mark previous refresh token as rotated.
	rtRec.Rotated = true
	rtRec.RotatedAt = now

	rawAccess, err := s.mintAccessTokenWithAuthContextLocked(
		GrantTypeRefreshToken,
		rtRec.FamilyID,
		cl.ClientID,
		rtRec.AccountID,
		liveUsername,
		rtRec.TenantID,
		audiences,
		scopes,
		authDetails,
		rtRec.SecurityEpoch,
		effectiveJKT,
		effectiveCertThumb,
		rtRec.ACR,
		rtRec.AuthTime,
		now,
	)
	if err != nil {
		return nil, err
	}

	newRefresh, err := s.mintRefreshTokenWithAuthContextLocked(
		rtRec.FamilyID,
		cl.ClientID,
		rtRec.AccountID,
		rtRec.TenantID,
		audiences,
		scopes,
		authDetails,
		rtRec.SecurityEpoch,
		effectiveJKT,
		effectiveCertThumb,
		rtRec.ACR,
		rtRec.AuthTime,
		now,
	)
	if err != nil {
		return nil, err
	}

	tokType := "Bearer"
	if effectiveJKT != "" {
		tokType = "DPoP"
	}
	return &TokenResponse{
		AccessToken:          rawAccess,
		TokenType:            tokType,
		ExpiresIn:            int64(s.cfg.AccessTokenTTL.Seconds()),
		RefreshToken:         newRefresh,
		Scope:                strings.Join(scopes, " "),
		AuthorizationDetails: cloneAuthorizationDetails(authDetails),
	}, nil
}

func (s *OAuth2Server) exchangeClientCredentials(ctx context.Context, req TokenExchangeRequest) (*TokenResponse, error) {
	now := s.now()
	cl, err := s.authenticateClient(ctx, req.ClientID, req.ClientSecret, req.ClientCertificate, GrantTypeClientCredentials, true)
	if err != nil {
		return nil, err
	}
	effectiveCertThumb, err := s.resolveTokenCertThumbprint(ctx, cl, req.ClientCertificate, req.CertThumbprint)
	if err != nil {
		return nil, err
	}
	reqJKT := strings.TrimSpace(req.DPoPJKT)
	if reqJKT != "" && !isValidJWKThumbprint(reqJKT) {
		return nil, ErrInvalidDPoPProof
	}
	if cl.RequireDPoP && reqJKT == "" {
		return nil, ErrDPoPRequired
	}

	scopes, err := validateRequestedScopes(req.Scopes, cl.AllowedScopes)
	if err != nil {
		return nil, err
	}
	if len(req.Scopes) == 0 && len(cl.AllowedScopes) > 0 {
		scopes = slices.Clone(cl.AllowedScopes)
	}
	audiences, err := s.resolveAudiences(req.Audience, cl)
	if err != nil {
		return nil, err
	}
	authDetails, err := s.validateAuthorizationDetailsForClient(req.AuthorizationDetails, cl)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	rawAccess, err := s.mintAccessTokenWithConfirmationsAndRARLocked(
		GrantTypeClientCredentials,
		"",
		cl.ClientID,
		"",
		cl.ClientID,
		cl.TenantID,
		audiences,
		scopes,
		authDetails,
		0,
		reqJKT,
		effectiveCertThumb,
		now,
	)
	if err != nil {
		return nil, err
	}

	tokType := "Bearer"
	if reqJKT != "" {
		tokType = "DPoP"
	}
	return &TokenResponse{
		AccessToken:          rawAccess,
		TokenType:            tokType,
		ExpiresIn:            int64(s.cfg.AccessTokenTTL.Seconds()),
		Scope:                strings.Join(scopes, " "),
		AuthorizationDetails: cloneAuthorizationDetails(authDetails),
	}, nil
}

func (s *OAuth2Server) revokeFamilyLocked(familyID string, now time.Time) {
	if familyID == "" {
		return
	}
	s.revokedFamilies[familyID] = now
	for _, jti := range s.familyAccess[familyID] {
		if at, ok := s.accessByJTI[jti]; ok && !at.Revoked {
			at.Revoked = true
			at.RevokedAt = now
		}
	}
	for _, rtHash := range s.familyRefresh[familyID] {
		if rt, ok := s.refreshByHash[rtHash]; ok && !rt.Revoked {
			rt.Revoked = true
			rt.RevokedAt = now
		}
	}
}

func (s *OAuth2Server) mintAccessTokenLocked(
	grantType, familyID, clientID, accountID, username, tenantID string,
	audiences, scopes []string,
	epoch int64,
	now time.Time,
) (string, error) {
	return s.mintAccessTokenWithConfirmationsLocked(grantType, familyID, clientID, accountID, username, tenantID, audiences, scopes, epoch, "", "", now)
}

func (s *OAuth2Server) mintAccessTokenWithDPoPLocked(
	grantType, familyID, clientID, accountID, username, tenantID string,
	audiences, scopes []string,
	epoch int64,
	dpopJKT string,
	now time.Time,
) (string, error) {
	return s.mintAccessTokenWithConfirmationsLocked(grantType, familyID, clientID, accountID, username, tenantID, audiences, scopes, epoch, dpopJKT, "", now)
}

func (s *OAuth2Server) mintAccessTokenWithConfirmationsLocked(
	grantType, familyID, clientID, accountID, username, tenantID string,
	audiences, scopes []string,
	epoch int64,
	dpopJKT string,
	certThumbprint string,
	now time.Time,
) (string, error) {
	return s.mintAccessTokenWithConfirmationsAndRARLocked(
		grantType, familyID, clientID, accountID, username, tenantID,
		audiences, scopes, nil, epoch, dpopJKT, certThumbprint, now,
	)
}

func (s *OAuth2Server) mintAccessTokenWithConfirmationsAndRARLocked(
	grantType, familyID, clientID, accountID, username, tenantID string,
	audiences, scopes []string,
	authDetails []AuthorizationDetail,
	epoch int64,
	dpopJKT string,
	certThumbprint string,
	now time.Time,
) (string, error) {
	return s.mintAccessTokenWithAuthContextLocked(
		grantType, familyID, clientID, accountID, username, tenantID,
		audiences, scopes, authDetails, epoch, dpopJKT, certThumbprint, "", 0, now,
	)
}

func (s *OAuth2Server) mintAccessTokenWithAuthContextLocked(
	grantType, familyID, clientID, accountID, username, tenantID string,
	audiences, scopes []string,
	authDetails []AuthorizationDetail,
	epoch int64,
	dpopJKT string,
	certThumbprint string,
	acr string,
	authTime int64,
	now time.Time,
) (string, error) {
	jtiHex, err := randomHexID(16)
	if err != nil {
		return "", err
	}
	jti := "at_" + jtiHex
	sub := accountID
	if sub == "" {
		sub = clientID
	}
	exp := now.Add(s.cfg.AccessTokenTTL)

	var cnf *AccessTokenConfirmation
	if dpopJKT != "" || certThumbprint != "" {
		cnf = &AccessTokenConfirmation{
			JKT:     dpopJKT,
			X5TS256: certThumbprint,
		}
	}

	clonedAD := cloneAuthorizationDetails(authDetails)
	claims := AccessTokenClaims{
		Issuer:               s.cfg.Issuer,
		Subject:              sub,
		Audience:             slices.Clone(audiences),
		ClientID:             clientID,
		AccountID:            accountID,
		TenantID:             tenantID,
		GrantType:            grantType,
		Scope:                strings.Join(scopes, " "),
		Scopes:               slices.Clone(scopes),
		AuthorizationDetails: clonedAD,
		JWTID:                jti,
		FamilyID:             familyID,
		SecurityEpoch:        epoch,
		ACR:                  acr,
		AuthTime:             authTime,
		Confirmation:         cnf,
		IssuedAt:             now.Unix(),
		NotBefore:            now.Unix(),
		ExpiresAt:            exp.Unix(),
	}

	rawJWT, err := s.signAccessTokenJWT(claims)
	if err != nil {
		return "", err
	}
	tokHash := sha256Hex("oauth2-at:" + rawJWT)

	rec := &accessTokenRecord{
		JTI:                  jti,
		TokenHash:            tokHash,
		FamilyID:             familyID,
		GrantType:            grantType,
		ClientID:             clientID,
		AccountID:            accountID,
		Username:             username,
		TenantID:             tenantID,
		Issuer:               s.cfg.Issuer,
		Audience:             slices.Clone(audiences),
		Scopes:               slices.Clone(scopes),
		AuthorizationDetails: cloneAuthorizationDetails(clonedAD),
		DPoPJKT:              dpopJKT,
		CertThumbprint:       certThumbprint,
		ACR:                  acr,
		AuthTime:             authTime,
		SecurityEpoch:        epoch,
		IssuedAt:             now,
		ExpiresAt:            exp,
	}
	s.accessByJTI[jti] = rec
	s.accessByHash[tokHash] = jti
	if familyID != "" {
		s.familyAccess[familyID] = append(s.familyAccess[familyID], jti)
	}
	return rawJWT, nil
}

func (s *OAuth2Server) mintRefreshTokenLocked(
	familyID, clientID, accountID, tenantID string,
	audiences, scopes []string,
	epoch int64,
	now time.Time,
) (string, error) {
	return s.mintRefreshTokenWithConfirmationsLocked(familyID, clientID, accountID, tenantID, audiences, scopes, epoch, "", "", now)
}

func (s *OAuth2Server) mintRefreshTokenWithDPoPLocked(
	familyID, clientID, accountID, tenantID string,
	audiences, scopes []string,
	epoch int64,
	dpopJKT string,
	now time.Time,
) (string, error) {
	return s.mintRefreshTokenWithConfirmationsLocked(familyID, clientID, accountID, tenantID, audiences, scopes, epoch, dpopJKT, "", now)
}

func (s *OAuth2Server) mintRefreshTokenWithConfirmationsLocked(
	familyID, clientID, accountID, tenantID string,
	audiences, scopes []string,
	epoch int64,
	dpopJKT string,
	certThumbprint string,
	now time.Time,
) (string, error) {
	return s.mintRefreshTokenWithConfirmationsAndRARLocked(
		familyID, clientID, accountID, tenantID,
		audiences, scopes, nil, epoch, dpopJKT, certThumbprint, now,
	)
}

func (s *OAuth2Server) mintRefreshTokenWithConfirmationsAndRARLocked(
	familyID, clientID, accountID, tenantID string,
	audiences, scopes []string,
	authDetails []AuthorizationDetail,
	epoch int64,
	dpopJKT string,
	certThumbprint string,
	now time.Time,
) (string, error) {
	return s.mintRefreshTokenWithAuthContextLocked(
		familyID, clientID, accountID, tenantID,
		audiences, scopes, authDetails, epoch, dpopJKT, certThumbprint, "", 0, now,
	)
}

func (s *OAuth2Server) mintRefreshTokenWithAuthContextLocked(
	familyID, clientID, accountID, tenantID string,
	audiences, scopes []string,
	authDetails []AuthorizationDetail,
	epoch int64,
	dpopJKT string,
	certThumbprint string,
	acr string,
	authTime int64,
	now time.Time,
) (string, error) {
	rawRand, err := randomBase64URL(32)
	if err != nil {
		return "", err
	}
	rawRT := "rgo_rt_" + rawRand
	rtHash := sha256Hex("oauth2-rt:" + rawRT)
	idHex, err := randomHexID(12)
	if err != nil {
		return "", err
	}

	rec := &refreshTokenRecord{
		ID:                   "rt_" + idHex,
		TokenHash:            rtHash,
		FamilyID:             familyID,
		ClientID:             clientID,
		AccountID:            accountID,
		TenantID:             tenantID,
		Scopes:               slices.Clone(scopes),
		Audience:             slices.Clone(audiences),
		AuthorizationDetails: cloneAuthorizationDetails(authDetails),
		DPoPJKT:              dpopJKT,
		CertThumbprint:       certThumbprint,
		ACR:                  acr,
		AuthTime:             authTime,
		SecurityEpoch:        epoch,
		IssuedAt:             now,
		ExpiresAt:            now.Add(s.cfg.RefreshTokenTTL),
	}
	s.refreshByHash[rtHash] = rec
	if familyID != "" {
		s.familyRefresh[familyID] = append(s.familyRefresh[familyID], rtHash)
	}
	return rawRT, nil
}

func (s *OAuth2Server) signAccessTokenJWT(claims AccessTokenClaims) (string, error) {
	headerJSON := []byte(`{"alg":"HS256","typ":"at+jwt"}`)
	payloadJSON, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	hEnc := base64.RawURLEncoding.EncodeToString(headerJSON)
	pEnc := base64.RawURLEncoding.EncodeToString(payloadJSON)
	signingInput := hEnc + "." + pEnc
	mac := hmac.New(sha256.New, s.signingKey)
	_, _ = mac.Write([]byte(signingInput))
	sigEnc := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return signingInput + "." + sigEnc, nil
}

type oidcIDTokenOptions struct {
	CertThumbprint  string
	DPoPJKT         string
	AuthReqID       string
	RawRefreshToken string
	ACR             string
	AuthTime        int64
}

func (s *OAuth2Server) signOIDCIDToken(
	clientID, accountID, tenantID, nonce string,
	scopes []string,
	rawAccessToken string,
	acct *Account,
	now time.Time,
) (string, error) {
	return s.signOIDCIDTokenExt(clientID, accountID, tenantID, nonce, scopes, rawAccessToken, acct, now, oidcIDTokenOptions{})
}

func (s *OAuth2Server) signOIDCIDTokenExt(
	clientID, accountID, tenantID, nonce string,
	scopes []string,
	rawAccessToken string,
	acct *Account,
	now time.Time,
	opts oidcIDTokenOptions,
) (string, error) {
	// OpenID Connect Core 1.0 §3.1.3.6: at_hash = base64url(left-half of SHA-256(access_token)).
	// Header typ is explicitly "JWT" (distinct from RFC 9068 "at+jwt") so an id_token can never be replayed as an access_token.
	headerJSON := []byte(`{"alg":"HS256","typ":"JWT"}`)
	atSum := sha256.Sum256([]byte(rawAccessToken))
	atHash := base64.RawURLEncoding.EncodeToString(atSum[:16])

	claims := map[string]any{
		"iss":     s.cfg.Issuer,
		"sub":     accountID,
		"aud":     clientID,
		"iat":     now.Unix(),
		"exp":     now.Add(s.cfg.AccessTokenTTL).Unix(),
		"at_hash": atHash,
	}
	if opts.RawRefreshToken != "" {
		rtSum := sha256.Sum256([]byte(opts.RawRefreshToken))
		claims["rt_hash"] = base64.RawURLEncoding.EncodeToString(rtSum[:16])
	}
	if opts.AuthReqID != "" {
		claims["auth_req_id"] = opts.AuthReqID
		claims["urn:openid:params:jwt:claim:auth_req_id"] = opts.AuthReqID
	}
	if opts.CertThumbprint != "" {
		cnf := &AccessTokenConfirmation{X5TS256: opts.CertThumbprint}
		if opts.DPoPJKT != "" {
			cnf.JKT = opts.DPoPJKT
		}
		claims["cnf"] = cnf
	}
	if tenantID != "" {
		claims["tenant_id"] = tenantID
	}
	if nonce != "" {
		claims["nonce"] = nonce
	}
	if opts.ACR != "" {
		claims["acr"] = opts.ACR
	}
	if opts.AuthTime > 0 {
		claims["auth_time"] = opts.AuthTime
	}
	if acct != nil {
		if slices.Contains(scopes, "email") && acct.Email != "" {
			claims["email"] = acct.Email
			claims["email_verified"] = acct.EmailVerified
		}
		if slices.Contains(scopes, "profile") {
			if acct.DisplayName != "" {
				claims["name"] = acct.DisplayName
			}
			if acct.Username != "" {
				claims["preferred_username"] = acct.Username
			}
		}
	}
	payloadJSON, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	hEnc := base64.RawURLEncoding.EncodeToString(headerJSON)
	pEnc := base64.RawURLEncoding.EncodeToString(payloadJSON)
	signingInput := hEnc + "." + pEnc
	mac := hmac.New(sha256.New, s.signingKey)
	_, _ = mac.Write([]byte(signingInput))
	sigEnc := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return signingInput + "." + sigEnc, nil
}

func (s *OAuth2Server) parseAndVerifyAccessTokenJWT(rawToken string) (*AccessTokenClaims, error) {
	parts := strings.Split(strings.TrimSpace(rawToken), ".")
	if len(parts) != 3 {
		return nil, ErrInvalidToken
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, ErrInvalidToken
	}
	var hdr struct {
		Alg string `json:"alg"`
		Typ string `json:"typ"`
	}
	if err := json.Unmarshal(headerBytes, &hdr); err != nil || hdr.Alg != "HS256" || hdr.Typ != "at+jwt" {
		return nil, ErrInvalidToken
	}

	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, ErrInvalidToken
	}
	mac := hmac.New(sha256.New, s.signingKey)
	_, _ = mac.Write([]byte(parts[0] + "." + parts[1]))
	if subtle.ConstantTimeCompare(sigBytes, mac.Sum(nil)) != 1 {
		return nil, ErrInvalidToken
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, ErrInvalidToken
	}
	var claims AccessTokenClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return nil, ErrInvalidToken
	}
	if claims.Scope != "" {
		claims.Scopes = strings.Fields(claims.Scope)
	}
	return &claims, nil
}

// VerifyAccessToken cryptographically and statefully validates an OAuth 2.0 access token,
// strictly enforcing Issuer, Audience, expiration, server-side/family revocation, live Account
// SecurityEpoch, and all requiredScopes.
func (s *OAuth2Server) VerifyAccessToken(
	ctx context.Context,
	rawToken string,
	requiredIssuer string,
	requiredAudience string,
	requiredScopes []string,
) (*AccessTokenClaims, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	claims, err := s.parseAndVerifyAccessTokenJWT(rawToken)
	if err != nil {
		return nil, err
	}

	now := s.now()
	if now.Unix() >= claims.ExpiresAt {
		return nil, fmt.Errorf("%w: %w", ErrInvalidToken, ErrTokenExpired)
	}
	if claims.NotBefore > 0 && now.Unix() < claims.NotBefore {
		return nil, ErrInvalidToken
	}

	expIss := strings.TrimSpace(requiredIssuer)
	if expIss == "" {
		expIss = s.cfg.Issuer
	}
	if subtle.ConstantTimeCompare([]byte(claims.Issuer), []byte(expIss)) != 1 {
		return nil, fmt.Errorf("%w: %w", ErrInvalidToken, ErrInvalidIssuer)
	}

	expAud := strings.TrimSpace(requiredAudience)
	if expAud != "" && !slices.Contains(claims.Audience, expAud) {
		return nil, fmt.Errorf("%w: %w", ErrInvalidToken, ErrInvalidAudience)
	}

	s.mu.RLock()
	rec, ok := s.accessByJTI[claims.JWTID]
	revoked := !ok || rec.Revoked || (claims.FamilyID != "" && !s.revokedFamilies[claims.FamilyID].IsZero())
	s.mu.RUnlock()
	if revoked {
		return nil, fmt.Errorf("%w: %w", ErrInvalidToken, ErrTokenRevoked)
	}
	if s.caepCache != nil {
		if err := s.caepCache.CheckAccessTokenClaims(claims); err != nil {
			return nil, err
		}
	}

	if s.cfg.Store != nil && claims.AccountID != "" {
		acct, err := s.cfg.Store.GetAccountByID(ctx, claims.AccountID)
		if err != nil {
			if errors.Is(err, ErrAccountNotFound) {
				return nil, ErrInvalidToken
			}
			return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		if err := checkAccountEligibility(acct, now, s.cfg.RequireEmailVerified); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidToken, err)
		}
		if acct.SecurityEpoch != claims.SecurityEpoch {
			return nil, fmt.Errorf("%w: %w", ErrInvalidToken, ErrTokenRevoked)
		}
	}

	for _, reqScope := range requiredScopes {
		trimmed := strings.TrimSpace(reqScope)
		if trimmed == "" {
			continue
		}
		if !slices.Contains(claims.Scopes, trimmed) {
			return nil, ErrInsufficientScope
		}
	}
	return claims, nil
}

// VerifyAccessTokenPrincipal validates rawToken via VerifyAccessToken and constructs a scope-confined
// Principal with MethodBearer (where empty Scopes confer 0 permissions).
func (s *OAuth2Server) VerifyAccessTokenPrincipal(
	ctx context.Context,
	rawToken string,
	requiredIssuer string,
	requiredAudience string,
	requiredScopes []string,
) (*Principal, *AccessTokenClaims, error) {
	claims, err := s.VerifyAccessToken(ctx, rawToken, requiredIssuer, requiredAudience, requiredScopes)
	if err != nil {
		return nil, nil, err
	}

	var p *Principal
	if claims.AccountID != "" && s.cfg.Store != nil {
		acct, err := s.cfg.Store.GetAccountByID(ctx, claims.AccountID)
		if err != nil {
			return nil, nil, ErrInvalidToken
		}
		p = &Principal{
			AccountID:       acct.ID,
			TenantID:        acct.TenantID,
			Email:           acct.Email,
			Username:        acct.Username,
			DisplayName:     acct.DisplayName,
			Scopes:          slices.Clone(claims.Scopes),
			Assurance:       AssuranceAAL1,
			Method:          MethodBearer,
			AuthenticatedAt: time.Unix(claims.IssuedAt, 0).UTC(),
			SecurityEpoch:   acct.SecurityEpoch,
		}
		// Strictly intersect Account permissions with granted token scopes so empty scopes = 0 permissions!
		if len(claims.Scopes) > 0 {
			for _, perm := range acct.Permissions {
				if slices.Contains(claims.Scopes, perm) {
					p.Permissions = append(p.Permissions, perm)
				}
			}
			// Also carry scopes directly as permitted token abilities when explicitly granted.
			for _, sc := range claims.Scopes {
				if !slices.Contains(p.Permissions, sc) {
					p.Permissions = append(p.Permissions, sc)
				}
			}
		}
	} else {
		p = &Principal{
			AccountID:       claims.Subject,
			TenantID:        NormalizeTenant(claims.TenantID),
			Username:        claims.ClientID,
			DisplayName:     claims.ClientID,
			Permissions:     slices.Clone(claims.Scopes),
			Scopes:          slices.Clone(claims.Scopes),
			Assurance:       AssuranceAAL1,
			Method:          MethodBearer,
			AuthenticatedAt: time.Unix(claims.IssuedAt, 0).UTC(),
			SecurityEpoch:   claims.SecurityEpoch,
		}
	}
	return p, claims, nil
}

// RevokeToken implements RFC 7009 OAuth 2.0 Token Revocation for access and refresh tokens.
// Unknown tokens succeed without error per RFC 7009 §2.2; tokens owned by a different client are untouched.
func (s *OAuth2Server) RevokeToken(ctx context.Context, clientID, clientSecret, rawToken, tokenTypeHint string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cl, err := s.authenticateClient(ctx, clientID, clientSecret, nil, "", false)
	if err != nil {
		return err
	}

	trimmed := strings.TrimSpace(rawToken)
	if trimmed == "" {
		return nil
	}
	now := s.now()
	rtHash := sha256Hex("oauth2-rt:" + trimmed)
	atHash := sha256Hex("oauth2-at:" + trimmed)

	s.mu.Lock()
	defer s.mu.Unlock()

	revokeRT := func() bool {
		if rt, exists := s.refreshByHash[rtHash]; exists {
			if subtle.ConstantTimeCompare([]byte(rt.ClientID), []byte(cl.ClientID)) == 1 {
				rt.Revoked = true
				rt.RevokedAt = now
				s.revokeFamilyLocked(rt.FamilyID, now)
			}
			return true
		}
		return false
	}

	revokeAT := func() bool {
		if jti, exists := s.accessByHash[atHash]; exists {
			if at, ok := s.accessByJTI[jti]; ok {
				if subtle.ConstantTimeCompare([]byte(at.ClientID), []byte(cl.ClientID)) == 1 {
					at.Revoked = true
					at.RevokedAt = now
				}
			}
			return true
		}
		return false
	}

	if tokenTypeHint == "refresh_token" {
		if !revokeRT() {
			revokeAT()
		}
		return nil
	}
	if !revokeAT() {
		revokeRT()
	}
	return nil
}

// IntrospectToken implements RFC 7662 OAuth 2.0 Token Introspection for access and refresh tokens.
func (s *OAuth2Server) IntrospectToken(ctx context.Context, rawToken string) (*IntrospectionResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(rawToken)
	if trimmed == "" {
		return &IntrospectionResponse{Active: false}, nil
	}
	now := s.now()

	// 1. Check Access Token (signed JWT + server-side state)
	if strings.Count(trimmed, ".") == 2 {
		claims, err := s.parseAndVerifyAccessTokenJWT(trimmed)
		if err != nil || now.Unix() >= claims.ExpiresAt {
			return &IntrospectionResponse{Active: false}, nil
		}
		s.mu.RLock()
		rec, exists := s.accessByJTI[claims.JWTID]
		revoked := !exists || rec.Revoked || (claims.FamilyID != "" && !s.revokedFamilies[claims.FamilyID].IsZero())
		username := ""
		if exists {
			username = rec.Username
		}
		s.mu.RUnlock()
		if revoked {
			return &IntrospectionResponse{Active: false}, nil
		}
		if s.caepCache != nil {
			if err := s.caepCache.CheckAccessTokenClaims(claims); err != nil {
				return &IntrospectionResponse{Active: false}, nil
			}
		}

		if s.cfg.Store != nil && claims.AccountID != "" {
			acct, err := s.cfg.Store.GetAccountByID(ctx, claims.AccountID)
			if err != nil {
				if errors.Is(err, ErrAccountNotFound) {
					return &IntrospectionResponse{Active: false}, nil
				}
				return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
			}
			if checkAccountEligibility(acct, now, s.cfg.RequireEmailVerified) != nil || acct.SecurityEpoch != claims.SecurityEpoch {
				return &IntrospectionResponse{Active: false}, nil
			}
			if username == "" {
				username = acct.Username
				if username == "" {
					username = acct.Email
				}
			}
		}

		tokType := "Bearer"
		var cnf *AccessTokenConfirmation
		if claims.Confirmation != nil && (claims.Confirmation.JKT != "" || claims.Confirmation.X5TS256 != "") {
			if claims.Confirmation.JKT != "" {
				tokType = "DPoP"
			}
			cnf = &AccessTokenConfirmation{
				JKT:     claims.Confirmation.JKT,
				X5TS256: claims.Confirmation.X5TS256,
			}
		}

		return &IntrospectionResponse{
			Active:               true,
			Scope:                claims.Scope,
			ClientID:             claims.ClientID,
			Username:             username,
			TokenType:            tokType,
			Exp:                  claims.ExpiresAt,
			Iat:                  claims.IssuedAt,
			Nbf:                  claims.NotBefore,
			Sub:                  claims.Subject,
			Aud:                  slices.Clone(claims.Audience),
			Iss:                  claims.Issuer,
			Jti:                  claims.JWTID,
			TenantID:             claims.TenantID,
			SecurityEpoch:        claims.SecurityEpoch,
			ACR:                  claims.ACR,
			AuthTime:             claims.AuthTime,
			Act:                  cloneNestedMapAny(claims.Act),
			MayAct:               cloneNestedMapAny(claims.MayAct),
			Confirmation:         cnf,
			AuthorizationDetails: cloneAuthorizationDetails(claims.AuthorizationDetails),
		}, nil
	}

	// 2. Check Refresh Token
	rtHash := sha256Hex("oauth2-rt:" + trimmed)
	s.mu.RLock()
	rt, ok := s.refreshByHash[rtHash]
	var rtCopy refreshTokenRecord
	var familyRevoked bool
	if ok {
		rtCopy = *rt
		rtCopy.Scopes = slices.Clone(rt.Scopes)
		rtCopy.Audience = slices.Clone(rt.Audience)
		rtCopy.AuthorizationDetails = cloneAuthorizationDetails(rt.AuthorizationDetails)
		familyRevoked = rt.FamilyID != "" && !s.revokedFamilies[rt.FamilyID].IsZero()
	}
	s.mu.RUnlock()
	if !ok || rtCopy.Revoked || rtCopy.Rotated || familyRevoked || !now.Before(rtCopy.ExpiresAt) {
		return &IntrospectionResponse{Active: false}, nil
	}

	var username string
	if s.cfg.Store != nil && rtCopy.AccountID != "" {
		acct, err := s.cfg.Store.GetAccountByID(ctx, rtCopy.AccountID)
		if err != nil {
			if errors.Is(err, ErrAccountNotFound) {
				return &IntrospectionResponse{Active: false}, nil
			}
			return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		if checkAccountEligibility(acct, now, s.cfg.RequireEmailVerified) != nil || acct.SecurityEpoch != rtCopy.SecurityEpoch {
			return &IntrospectionResponse{Active: false}, nil
		}
		username = acct.Username
		if username == "" {
			username = acct.Email
		}
	}

	sub := rtCopy.AccountID
	if sub == "" {
		sub = rtCopy.ClientID
	}
	var rtCnf *AccessTokenConfirmation
	if rtCopy.DPoPJKT != "" || rtCopy.CertThumbprint != "" {
		rtCnf = &AccessTokenConfirmation{
			JKT:     rtCopy.DPoPJKT,
			X5TS256: rtCopy.CertThumbprint,
		}
	}
	return &IntrospectionResponse{
		Active:               true,
		Scope:                strings.Join(rtCopy.Scopes, " "),
		ClientID:             rtCopy.ClientID,
		Username:             username,
		TokenType:            "refresh_token",
		Exp:                  rtCopy.ExpiresAt.Unix(),
		Iat:                  rtCopy.IssuedAt.Unix(),
		Nbf:                  rtCopy.IssuedAt.Unix(),
		Sub:                  sub,
		Aud:                  rtCopy.Audience,
		Iss:                  s.cfg.Issuer,
		Jti:                  rtCopy.ID,
		TenantID:             rtCopy.TenantID,
		SecurityEpoch:        rtCopy.SecurityEpoch,
		ACR:                  rtCopy.ACR,
		AuthTime:             rtCopy.AuthTime,
		Confirmation:         rtCnf,
		AuthorizationDetails: rtCopy.AuthorizationDetails,
	}, nil
}

// extractOAuthClientCredentials parses RFC 6749 §2.3.1 HTTP Basic or form-body client credentials,
// rejecting requests that attempt multiple conflicting authentication mechanisms.
func extractOAuthClientCredentials(r *http.Request) (clientID, clientSecret string, err error) {
	formID := strings.TrimSpace(r.PostForm.Get("client_id"))
	formSecret := r.PostForm.Get("client_secret")

	authHdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(authHdr) >= 6 && strings.EqualFold(authHdr[:6], "Basic ") {
		if formSecret != "" {
			// RFC 6749 §2.3: MUST NOT use more than one authentication mechanism.
			return "", "", ErrInvalidClient
		}
		rawB64 := strings.TrimSpace(authHdr[6:])
		decoded, decErr := base64.StdEncoding.DecodeString(rawB64)
		if decErr != nil {
			return "", "", ErrInvalidClient
		}
		rawID, rawSec, ok := strings.Cut(string(decoded), ":")
		if !ok {
			return "", "", ErrInvalidClient
		}
		decID, err1 := url.QueryUnescape(rawID)
		decSec, err2 := url.QueryUnescape(rawSec)
		if err1 != nil || err2 != nil {
			return "", "", ErrInvalidClient
		}
		if formID != "" && formID != decID {
			return "", "", ErrInvalidClient
		}
		return decID, decSec, nil
	}

	return formID, formSecret, nil
}

func writeOAuthJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeOAuthTokenError(w http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	code := "invalid_request"
	switch {
	case errors.Is(err, ErrInvalidClient):
		status = http.StatusUnauthorized
		w.Header().Set("WWW-Authenticate", `Basic realm="oauth2"`)
		code = "invalid_client"
	case errors.Is(err, ErrUnauthorizedClient):
		code = "unauthorized_client"
	case errors.Is(err, ErrUnsupportedGrantType):
		code = "unsupported_grant_type"
	case errors.Is(err, ErrInvalidScope):
		code = "invalid_scope"
	case errors.Is(err, ErrInvalidTarget):
		code = "invalid_target"
	case errors.Is(err, ErrDPoPNonceRequired):
		code = "use_dpop_nonce"
	case errors.Is(err, ErrInvalidDPoPProof):
		code = "invalid_dpop_proof"
	case errors.Is(err, ErrInvalidRequestURI):
		code = "invalid_request_uri"
	case errors.Is(err, ErrInvalidRequestObject):
		code = "invalid_request_object"
	case errors.Is(err, ErrRequestNotSupported):
		code = "request_not_supported"
	case errors.Is(err, ErrInvalidAuthorizationDetails):
		code = "invalid_authorization_details"
	case errors.Is(err, ErrUnmetAuthenticationRequirements):
		code = "unmet_authentication_requirements"
	case errors.Is(err, ErrAuthorizationPending):
		code = "authorization_pending"
	case errors.Is(err, ErrSlowDown):
		code = "slow_down"
	case errors.Is(err, ErrAccessDenied):
		code = "access_denied"
	case errors.Is(err, ErrDeviceCodeExpired), errors.Is(err, ErrBackchannelAuthExpired):
		code = "expired_token"
	case errors.Is(err, ErrUnknownUserID):
		code = "unknown_user_id"
	case errors.Is(err, ErrExpiredLoginHintToken):
		code = "expired_login_hint_token"
	case errors.Is(err, ErrMissingUserCode):
		code = "missing_user_code"
	case errors.Is(err, ErrInvalidUserCode):
		code = "invalid_user_code"
	case errors.Is(err, ErrInvalidBindingMessage):
		code = "invalid_binding_message"
	case errors.Is(err, ErrInvalidBackchannelRequest):
		code = "invalid_request"
	case errors.Is(err, ErrInvalidClientMetadata):
		code = "invalid_client_metadata"
	case errors.Is(err, ErrInvalidGrant):
		code = "invalid_grant"
	case errors.Is(err, ErrStoreUnavailable):
		status = http.StatusServiceUnavailable
		code = "temporarily_unavailable"
	}
	writeOAuthJSON(w, status, map[string]string{
		"error":             code,
		"error_description": err.Error(),
	})
}

// AuthorizeHandler handles GET/POST /oauth/authorize for an already-authenticated Principal in r.Context().
// It enforces exact redirect_uri validation BEFORE constructing any error redirect, preventing open redirects,
// and supports RFC 9126 PAR request_uri resolution + OAuthClientConfig.RequirePAR.
func (s *OAuth2Server) AuthorizeHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		p, ok := PrincipalFromContext(r.Context())
		if !ok || p == nil || p.AccountID == "" {
			writeAuthError(w, r, http.StatusUnauthorized, ErrUnauthenticated)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
		_ = r.ParseForm()

		if len(r.Form["request"]) > 1 {
			writeOAuthTokenError(w, ErrInvalidRequestObject)
			return
		}
		if len(r.Form["authorization_details"]) > 1 {
			writeOAuthTokenError(w, ErrInvalidAuthorizationDetails)
			return
		}
		rawClientID := r.Form.Get("client_id")
		rawRequest := r.Form.Get("request")
		if strings.TrimSpace(rawRequest) != "" && strings.TrimSpace(rawClientID) == "" {
			// RFC 9101 §5: top-level client_id query/form parameter is REQUIRED alongside request.
			writeOAuthTokenError(w, ErrInvalidRequestObject)
			return
		}

		var authDetails []AuthorizationDetail
		if rawAD, hasAD := r.Form["authorization_details"]; hasAD {
			parsedAD, adErr := ParseAuthorizationDetailsJSON(rawAD[0])
			if adErr != nil {
				writeOAuthTokenError(w, adErr)
				return
			}
			authDetails = parsedAD
		}

		var scopes []string
		if rawScope := strings.TrimSpace(r.Form.Get("scope")); rawScope != "" {
			scopes = strings.Fields(rawScope)
		}

		var maxAgePtr *int64
		if rawMaxAgeVals, hasMaxAge := r.Form["max_age"]; hasMaxAge {
			if len(rawMaxAgeVals) > 1 {
				writeOAuthTokenError(w, ErrInvalidBackchannelRequest)
				return
			}
			if trimmedMaxAge := strings.TrimSpace(rawMaxAgeVals[0]); trimmedMaxAge != "" {
				parsedMaxAge, maErr := strconv.ParseInt(trimmedMaxAge, 10, 64)
				if maErr != nil || parsedMaxAge < 0 {
					writeOAuthTokenError(w, ErrInvalidBackchannelRequest)
					return
				}
				maxAgePtr = &parsedMaxAge
			}
		}

		resp, err := s.Authorize(r.Context(), AuthorizeCodeRequest{
			ClientID:             rawClientID,
			AccountID:            p.AccountID,
			TenantID:             p.TenantID,
			RedirectURI:          r.Form.Get("redirect_uri"),
			ResponseType:         r.Form.Get("response_type"),
			Scopes:               scopes,
			Audience:             r.Form.Get("audience"),
			State:                r.Form.Get("state"),
			Nonce:                r.Form.Get("nonce"),
			CodeChallenge:        r.Form.Get("code_challenge"),
			CodeChallengeMethod:  r.Form.Get("code_challenge_method"),
			RequestURI:           r.Form.Get("request_uri"),
			RequestObject:        rawRequest,
			AuthorizationDetails: authDetails,
			DPoPJKT:              r.Form.Get("dpop_jkt"),
			ACRValues:            r.Form.Get("acr_values"),
			MaxAge:               maxAgePtr,
			ACR:                  principalSessionACR(p),
			AuthTime:             principalSessionAuthTime(p, s.now()),
		})
		if err != nil {
			// RFC 9700 §4.1.2: NEVER redirect to an unvalidated or unregistered redirect_uri!
			writeOAuthTokenError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, resp.RedirectURL, http.StatusFound)
	})
}

// HandleAuthorize is a convenience method invoking AuthorizeHandler().ServeHTTP(w, r).
func (s *OAuth2Server) HandleAuthorize(w http.ResponseWriter, r *http.Request) {
	s.AuthorizeHandler().ServeHTTP(w, r)
}

// TokenHandler returns an http.Handler for POST /oauth/token implementing RFC 6749, RFC 9700, RFC 9449 DPoP, RFC 8705 mTLS, RFC 8628 Device Flow, and OpenID CIBA.
func (s *OAuth2Server) TokenHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		if err := r.ParseForm(); err != nil {
			writeOAuthTokenError(w, ErrInvalidGrant)
			return
		}
		ctx, clientID, clientSecret, clientCert, certThumbprint, err := s.prepareHTTPClientAuth(r)
		if err != nil {
			writeOAuthTokenError(w, err)
			return
		}

		var dpopJKT string
		if len(r.Header.Values("DPoP")) > 0 {
			proofClaims, dpopErr := s.VerifyRequestDPoP(r, DPoPVerifyOptions{
				RequireNonce: s.cfg.RequireDPoPNonce,
			})
			if dpopErr != nil {
				if errors.Is(dpopErr, ErrDPoPNonceRequired) {
					w.Header().Set("DPoP-Nonce", s.NextDPoPNonce())
				}
				writeOAuthTokenError(w, dpopErr)
				return
			}
			dpopJKT = proofClaims.JKT
			if s.cfg.RequireDPoPNonce {
				w.Header().Set("DPoP-Nonce", s.NextDPoPNonce())
			}
		}

		if len(r.PostForm["authorization_details"]) > 1 {
			writeOAuthTokenError(w, ErrInvalidAuthorizationDetails)
			return
		}
		var authDetails []AuthorizationDetail
		if rawAD, hasAD := r.PostForm["authorization_details"]; hasAD {
			parsedAD, adErr := ParseAuthorizationDetailsJSON(rawAD[0])
			if adErr != nil {
				writeOAuthTokenError(w, adErr)
				return
			}
			authDetails = parsedAD
		}

		var scopes []string
		if rawScope := strings.TrimSpace(r.PostForm.Get("scope")); rawScope != "" {
			scopes = strings.Fields(rawScope)
		}

		tokResp, err := s.ExchangeToken(ctx, TokenExchangeRequest{
			GrantType:            r.PostForm.Get("grant_type"),
			ClientID:             clientID,
			ClientSecret:         clientSecret,
			ClientCertificate:    clientCert,
			Code:                 r.PostForm.Get("code"),
			RedirectURI:          r.PostForm.Get("redirect_uri"),
			CodeVerifier:         r.PostForm.Get("code_verifier"),
			RefreshToken:         r.PostForm.Get("refresh_token"),
			DeviceCode:           r.PostForm.Get("device_code"),
			AuthReqID:            r.PostForm.Get("auth_req_id"),
			PreAuthorizedCode:    r.PostForm.Get("pre-authorized_code"),
			TxCode:               r.PostForm.Get("tx_code"),
			SubjectToken:         r.PostForm.Get("subject_token"),
			SubjectTokenType:     r.PostForm.Get("subject_token_type"),
			ActorToken:           r.PostForm.Get("actor_token"),
			ActorTokenType:       r.PostForm.Get("actor_token_type"),
			RequestedTokenType:   r.PostForm.Get("requested_token_type"),
			Resource:             r.PostForm.Get("resource"),
			DPoPJKT:              dpopJKT,
			CertThumbprint:       certThumbprint,
			Scopes:               scopes,
			Audience:             r.PostForm.Get("audience"),
			AuthorizationDetails: authDetails,
		})
		if err != nil {
			writeOAuthTokenError(w, err)
			return
		}
		writeOAuthJSON(w, http.StatusOK, tokResp)
	})
}

// RevokeHandler returns an http.Handler for POST /oauth/revoke implementing RFC 7009.
func (s *OAuth2Server) RevokeHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		if err := r.ParseForm(); err != nil {
			writeOAuthTokenError(w, ErrInvalidGrant)
			return
		}
		ctx, clientID, clientSecret, _, _, err := s.prepareHTTPClientAuth(r)
		if err != nil {
			writeOAuthTokenError(w, err)
			return
		}
		if err := s.RevokeToken(
			ctx,
			clientID,
			clientSecret,
			r.PostForm.Get("token"),
			r.PostForm.Get("token_type_hint"),
		); err != nil {
			writeOAuthTokenError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Pragma", "no-cache")
		w.WriteHeader(http.StatusOK)
	})
}

// IntrospectHandler returns an http.Handler for POST /oauth/introspect implementing RFC 7662.
// Only authenticated confidential clients may introspect tokens.
func (s *OAuth2Server) IntrospectHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		if err := r.ParseForm(); err != nil {
			writeOAuthTokenError(w, ErrInvalidClient)
			return
		}
		ctx, clientID, clientSecret, clientCert, _, err := s.prepareHTTPClientAuth(r)
		if err != nil {
			writeOAuthTokenError(w, err)
			return
		}
		if _, err := s.authenticateClient(ctx, clientID, clientSecret, clientCert, "", true); err != nil {
			writeOAuthTokenError(w, err)
			return
		}

		res, err := s.IntrospectToken(ctx, r.PostForm.Get("token"))
		if err != nil {
			writeOAuthTokenError(w, err)
			return
		}
		writeOAuthJSON(w, http.StatusOK, res)
	})
}

// Handler returns a composite http.Handler routing OIDC/RFC 8414 discovery, JWKS, OpenID4VCI metadata/nonce/credential,
// OpenID4VP verifier endpoints (/oauth/vp/request, /oauth/vp/response, /oauth/vp/result),
// /oauth/authorize, /oauth/token, /oauth/revoke, /oauth/introspect, /oauth/par, /oauth/device_authorization,
// /oauth/device/verify, /oauth/bc-authorize, /oauth/ciba/verify, /oauth/register, and /oauth/userinfo.
func (s *OAuth2Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/.well-known/openid-configuration", s.DiscoveryHandler())
	mux.Handle("/.well-known/oauth-authorization-server", s.DiscoveryHandler())
	mux.Handle("/.well-known/jwks.json", s.JWKSHandler())
	mux.Handle("/.well-known/openid-credential-issuer", s.CredentialIssuerMetadataHandler())
	mux.Handle("/oauth/authorize", s.AuthorizeHandler())
	mux.Handle("/oauth/token", s.TokenHandler())
	mux.Handle("/oauth/revoke", s.RevokeHandler())
	mux.Handle("/oauth/introspect", s.IntrospectHandler())
	mux.Handle("/oauth/par", s.PARHandler())
	mux.Handle("/oauth/device_authorization", s.DeviceAuthorizationHandler())
	mux.Handle("/oauth/device/verify", s.DeviceVerificationHandler())
	mux.Handle("/oauth/bc-authorize", s.BackchannelAuthorizeHandler())
	mux.Handle("/oauth/ciba/verify", s.BackchannelVerificationHandler())
	mux.Handle("/oauth/register", s.DynamicClientRegistrationHandler())
	mux.Handle("/oauth/userinfo", s.UserInfoHandler())
	mux.Handle("/oauth/nonce", s.CredentialNonceHandler())
	mux.Handle("/oauth/vci/nonce", s.CredentialNonceHandler())
	mux.Handle("/oauth/credential", s.CredentialHandler())
	mux.Handle("/oauth/vci/credential", s.VCICredentialHandler())
	mux.Handle("/oauth/vci/batch_credential", s.BatchCredentialHandler())
	mux.Handle("/oauth/batch_credential", s.BatchCredentialHandler())
	mux.Handle("/oauth/vci/deferred_credential", s.DeferredCredentialHandler())
	mux.Handle("/oauth/deferred_credential", s.DeferredCredentialHandler())
	mux.Handle("/oauth/ssf/streams", s.SSFStreamsHandler())
	mux.Handle("/oauth/ssf/poll", s.SSFPollHandler())
	mux.Handle("/oauth/ssf/push", s.SSFPushHandler())
	mux.Handle("/oauth/vp/request", s.vpRequestDispatchHandler())
	mux.Handle("/oauth/vp/response", s.VPResponseHandler())
	mux.Handle("/oauth/vp/result", s.VPResultHandler())
	mux.Handle("/oauth/statuslist/", s.StatusListHandler())
	return mux
}

func principalSessionACR(p *Principal) string {
	if p == nil {
		return ""
	}
	if p.Attributes != nil {
		if acr := strings.TrimSpace(p.Attributes["acr"]); acr != "" {
			return acr
		}
	}
	switch p.Method {
	case MethodPasskey:
		return ACRPhishingResistantHardware
	case MethodMFA:
		return ACRMultiFactor
	}
	if strings.EqualFold(string(p.Assurance), "aal3") {
		return ACRPhishingResistantHardware
	}
	if p.Assurance == AssuranceAAL2 {
		return ACRMultiFactor
	}
	return ACRPassword
}

func principalSessionAuthTime(p *Principal, fallback time.Time) time.Time {
	if p != nil {
		if !p.StepUpAt.IsZero() {
			return p.StepUpAt.UTC()
		}
		if !p.AuthenticatedAt.IsZero() {
			return p.AuthenticatedAt.UTC()
		}
	}
	return fallback.UTC()
}

// CSRFVerifier validates that a stateful cookie-authenticated HTTP request carries a valid anti-CSRF token.
type CSRFVerifier func(r *http.Request) error

// SanctumGuardOptions configures SanctumGuardMiddleware for hybrid SPA stateful-cookie + stateless-Bearer APIs.
type SanctumGuardOptions struct {
	Authenticator      *Authenticator
	OAuth2Server       *OAuth2Server
	BearerVerifier     func(ctx context.Context, rawToken string) (*Principal, error)
	SessionBridge      SessionBridge
	RememberCookieName string
	VerifyAccountEpoch bool

	// StatefulOrigins / StatefulDomains define the trusted first-party origins (e.g., "https://app.example.com")
	// or host[:port] domains (e.g., "app.example.com", "localhost:3000") allowed to authenticate via cookies.
	// If both are empty, same-host requests matching r.Host are treated as first-party.
	StatefulOrigins []string
	StatefulDomains []string

	// CSRFVerifier is REQUIRED for unsafe HTTP methods (POST, PUT, PATCH, DELETE) whenever
	// authentication resolves via stateful session cookie or remember-me cookie.
	CSRFVerifier CSRFVerifier

	// Strict bearer token validation parameters.
	RequiredIssuer   string
	RequiredAudience string
	RequiredScopes   []string
}

func isSafeHTTPMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace:
		return true
	default:
		return false
	}
}

func extractRequestOriginAndHost(r *http.Request) (originSchemeHost, originHost string, present bool, invalid bool) {
	if rawOrigin := strings.TrimSpace(r.Header.Get("Origin")); rawOrigin != "" {
		if strings.EqualFold(rawOrigin, "null") {
			return "", "", true, true
		}
		u, err := url.Parse(rawOrigin)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return "", "", true, true
		}
		normSchemeHost := strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
		return normSchemeHost, strings.ToLower(u.Host), true, false
	}
	if rawRef := strings.TrimSpace(r.Header.Get("Referer")); rawRef != "" {
		u, err := url.Parse(rawRef)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return "", "", true, true
		}
		normSchemeHost := strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
		return normSchemeHost, strings.ToLower(u.Host), true, false
	}
	return "", "", false, false
}

func matchesStatefulFirstParty(r *http.Request, opts SanctumGuardOptions) error {
	schemeHost, hostOnly, present, invalid := extractRequestOriginAndHost(r)
	if invalid {
		return ErrCrossOriginStatefulRequest
	}
	if !present {
		if isSafeHTTPMethod(r.Method) {
			return nil
		}
		// Unsafe stateful requests MUST prove first-party Origin or Referer.
		return ErrCrossOriginStatefulRequest
	}

	if len(opts.StatefulOrigins) == 0 && len(opts.StatefulDomains) == 0 {
		reqHost := strings.ToLower(strings.TrimSpace(r.Host))
		if reqHost != "" && subtle.ConstantTimeCompare([]byte(hostOnly), []byte(reqHost)) == 1 {
			return nil
		}
		return ErrCrossOriginStatefulRequest
	}

	for _, orig := range opts.StatefulOrigins {
		norm := strings.TrimRight(strings.ToLower(strings.TrimSpace(orig)), "/")
		if norm != "" && subtle.ConstantTimeCompare([]byte(schemeHost), []byte(norm)) == 1 {
			return nil
		}
	}
	for _, dom := range opts.StatefulDomains {
		norm := strings.ToLower(strings.TrimSpace(dom))
		if norm != "" && subtle.ConstantTimeCompare([]byte(hostOnly), []byte(norm)) == 1 {
			return nil
		}
	}
	return ErrCrossOriginStatefulRequest
}

func enforceStrictBearerConfinement(p *Principal, requiredScopes []string) (*Principal, error) {
	if p == nil || p.AccountID == "" {
		return nil, ErrInvalidToken
	}
	cp := p.Clone()
	cp.Method = MethodBearer

	// Strict scope confinement: a stateless Bearer token with empty Scopes gets ZERO permissions!
	if len(cp.Scopes) == 0 {
		cp.Scopes = []string{}
		cp.Roles = nil
		cp.Permissions = nil
	} else {
		// Confine effective permissions to granted token scopes.
		confined := make([]string, 0, len(cp.Scopes))
		for _, perm := range cp.Permissions {
			if slices.Contains(cp.Scopes, perm) && !slices.Contains(confined, perm) {
				confined = append(confined, perm)
			}
		}
		for _, sc := range cp.Scopes {
			if !slices.Contains(confined, sc) {
				confined = append(confined, sc)
			}
		}
		cp.Permissions = confined
		cp.Roles = nil
	}

	for _, reqScope := range requiredScopes {
		trimmed := strings.TrimSpace(reqScope)
		if trimmed == "" {
			continue
		}
		if !cp.HasScope(trimmed) {
			return nil, ErrInsufficientScope
		}
	}
	return cp, nil
}

// SanctumGuardMiddleware implements hybrid stateful first-party SPA + stateless Bearer token protection:
//   - Stateless "Authorization: Bearer <token>" requests authenticate via OAuth2Server, Authenticator API keys,
//     or BearerVerifier without Origin/CSRF checks, enforcing strict scope confinement (empty scopes = 0 permissions!).
//   - Stateful cookie/session/remember-me requests strictly enforce first-party Origin/Referer validation AND
//     CSRFVerifier on all state-changing HTTP methods.
func SanctumGuardMiddleware(opts SanctumGuardOptions) func(http.Handler) http.Handler {
	rememberCookie := opts.RememberCookieName
	if rememberCookie == "" {
		rememberCookie = "rawgo_remember"
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()

			// 0. Stateless Authorization: DPoP <token> path when OAuth2Server is configured.
			if authz := strings.TrimSpace(r.Header.Get("Authorization")); len(authz) >= 5 && strings.EqualFold(authz[:5], "DPoP ") && opts.OAuth2Server != nil {
				opts.OAuth2Server.DPoPResourceMiddleware(DPoPResourceOptions{
					RequiredIssuer:   opts.RequiredIssuer,
					RequiredAudience: opts.RequiredAudience,
					RequiredScopes:   opts.RequiredScopes,
				})(next).ServeHTTP(w, r)
				return
			}

			// 1. Stateless Authorization: Bearer <token> path (no cookie state, no CSRF required, strict scope confinement).
			if authz := strings.TrimSpace(r.Header.Get("Authorization")); len(authz) >= 7 && strings.EqualFold(authz[:7], "Bearer ") {
				rawToken := strings.TrimSpace(authz[7:])
				if rawToken == "" {
					writeAuthError(w, r, http.StatusUnauthorized, ErrInvalidToken)
					return
				}

				var p *Principal
				var tokenClaims *AccessTokenClaims
				var verifyErr error
				var isMTLSPoP bool
				switch {
				case strings.HasPrefix(rawToken, "rgo_live_") && opts.Authenticator != nil:
					p, _, verifyErr = opts.Authenticator.VerifyAPIKey(ctx, rawToken)
				case opts.OAuth2Server != nil:
					p, tokenClaims, verifyErr = opts.OAuth2Server.VerifyAccessTokenPrincipal(
						ctx,
						rawToken,
						opts.RequiredIssuer,
						opts.RequiredAudience,
						opts.RequiredScopes,
					)
					// RFC 9449 §7.1: A DPoP-bound token (cnf.jkt) MUST NEVER be accepted via Authorization: Bearer!
					if verifyErr == nil && tokenClaims != nil && tokenClaims.Confirmation != nil && tokenClaims.Confirmation.JKT != "" {
						verifyErr = ErrInvalidToken
					}
					// RFC 8705 §3: Enforce client certificate thumbprint proof-of-possession whenever cnf["x5t#S256"] is present!
					if verifyErr == nil && tokenClaims != nil && tokenClaims.Confirmation != nil && tokenClaims.Confirmation.X5TS256 != "" {
						cert, certErr := ExtractClientCertificate(r, opts.OAuth2Server.cfg.MTLSExtractOptions)
						if certErr != nil || cert == nil {
							verifyErr = ErrCertificateThumbprintMismatch
						} else {
							thumb, thumbErr := ComputeCertThumbprintSHA256(cert)
							if thumbErr != nil || len(thumb) != len(tokenClaims.Confirmation.X5TS256) ||
								subtle.ConstantTimeCompare([]byte(thumb), []byte(tokenClaims.Confirmation.X5TS256)) != 1 {
								verifyErr = ErrCertificateThumbprintMismatch
							} else {
								isMTLSPoP = true
							}
						}
					}
				case opts.BearerVerifier != nil:
					p, verifyErr = opts.BearerVerifier(ctx, rawToken)
				case opts.Authenticator != nil:
					p, _, verifyErr = opts.Authenticator.VerifyAPIKey(ctx, rawToken)
				default:
					verifyErr = ErrInvalidToken
				}

				if verifyErr != nil {
					status := http.StatusUnauthorized
					if errors.Is(verifyErr, ErrInsufficientScope) || errors.Is(verifyErr, ErrAccountDisabled) || errors.Is(verifyErr, ErrAccountLocked) {
						status = http.StatusForbidden
					} else if errors.Is(verifyErr, ErrStoreUnavailable) {
						status = http.StatusServiceUnavailable
					}
					writeAuthError(w, r, status, verifyErr)
					return
				}

				confined, scErr := enforceStrictBearerConfinement(p, opts.RequiredScopes)
				if scErr != nil {
					writeAuthError(w, r, http.StatusForbidden, scErr)
					return
				}
				if isMTLSPoP {
					confined.Method = MethodMTLS
				}
				ctx = WithPrincipal(ctx, confined)
				if tokenClaims != nil {
					ctx = WithAccessTokenClaims(ctx, tokenClaims)
				}
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}

			// 2. Stateful Session / Remember-Me Cookie path.
			var sessionPrincipal *Principal
			var fromRemember *IssuedRememberToken

			if opts.SessionBridge != nil {
				if p, err := opts.SessionBridge.LoadPrincipal(r); err == nil && p != nil {
					if (opts.VerifyAccountEpoch || opts.Authenticator != nil) && opts.Authenticator != nil {
						acct, err := opts.Authenticator.Store().GetAccountByID(ctx, p.AccountID)
						if err != nil {
							_ = opts.SessionBridge.DestroySession(w, r)
							if !errors.Is(err, ErrAccountNotFound) {
								writeAuthError(w, r, http.StatusServiceUnavailable, ErrStoreUnavailable)
								return
							}
						} else if checkAccountEligibility(acct, opts.Authenticator.now(), opts.Authenticator.cfg.RequireEmailVerification) != nil ||
							acct.SecurityEpoch != p.SecurityEpoch {
							_ = opts.SessionBridge.DestroySession(w, r)
						} else {
							p.Roles = slices.Clone(acct.Roles)
							p.Permissions = slices.Clone(acct.Permissions)
							sessionPrincipal = p
						}
					} else {
						sessionPrincipal = p
					}
				}
			}

			if sessionPrincipal == nil && opts.Authenticator != nil && opts.SessionBridge != nil {
				if rc, err := r.Cookie(rememberCookie); err == nil && rc.Value != "" {
					// Validate first-party origin + CSRF BEFORE rotating/establishing stateful session from remember cookie!
					if err := matchesStatefulFirstParty(r, opts); err != nil {
						writeAuthError(w, r, http.StatusForbidden, err)
						return
					}
					if !isSafeHTTPMethod(r.Method) {
						if opts.CSRFVerifier == nil {
							writeAuthError(w, r, http.StatusForbidden, ErrCSRFInvalid)
							return
						}
						if err := opts.CSRFVerifier(r); err != nil {
							writeAuthError(w, r, http.StatusForbidden, fmt.Errorf("%w: %v", ErrCSRFInvalid, err))
							return
						}
					}

					p, rotated, err := opts.Authenticator.AuthenticateRememberToken(ctx, rc.Value, r.UserAgent())
					if err == nil && p != nil {
						sessionPrincipal = p
						fromRemember = rotated
					} else {
						http.SetCookie(w, &http.Cookie{
							Name:     rememberCookie,
							Value:    "",
							Path:     "/",
							HttpOnly: true,
							MaxAge:   -1,
						})
					}
				}
			}

			if sessionPrincipal != nil {
				// Enforce stateful first-party Origin/Referer + CSRFVerifier whenever cookie/session resolved!
				if err := matchesStatefulFirstParty(r, opts); err != nil {
					writeAuthError(w, r, http.StatusForbidden, err)
					return
				}
				if !isSafeHTTPMethod(r.Method) {
					if opts.CSRFVerifier == nil {
						writeAuthError(w, r, http.StatusForbidden, ErrCSRFInvalid)
						return
					}
					if err := opts.CSRFVerifier(r); err != nil {
						writeAuthError(w, r, http.StatusForbidden, fmt.Errorf("%w: %v", ErrCSRFInvalid, err))
						return
					}
				}

				if fromRemember != nil {
					_ = opts.SessionBridge.EstablishSession(w, r, sessionPrincipal)
					http.SetCookie(w, &http.Cookie{
						Name:     rememberCookie,
						Value:    fromRemember.RawToken,
						Path:     "/",
						HttpOnly: true,
						Secure:   r.TLS != nil,
						SameSite: http.SameSiteLaxMode,
						Expires:  fromRemember.ExpiresAt,
					})
				}

				next.ServeHTTP(w, r.WithContext(WithPrincipal(ctx, sessionPrincipal)))
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// RequireScopesMiddleware requires an authenticated Principal holding all specified scopes.
// For stateless Bearer tokens with empty Scopes, this always denies with 403 ErrInsufficientScope.
func RequireScopesMiddleware(scopes ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok := PrincipalFromContext(r.Context())
			if !ok || p == nil {
				writeAuthError(w, r, http.StatusUnauthorized, ErrUnauthenticated)
				return
			}
			if (p.Method == MethodBearer || p.Method == MethodDPoP || p.Method == MethodMTLS) && len(p.Scopes) == 0 {
				writeAuthError(w, r, http.StatusForbidden, ErrInsufficientScope)
				return
			}
			for _, sc := range scopes {
				trimmed := strings.TrimSpace(sc)
				if trimmed != "" && !p.HasScope(trimmed) {
					writeAuthError(w, r, http.StatusForbidden, ErrInsufficientScope)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}
