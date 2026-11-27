package auth

import (
	"bytes"
	"context"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/mlkem"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// ============================================================================
// 1. RFC 9635 Grant Negotiation and Authorization Protocol (GNAP)
// ============================================================================

const (
	// GNAPProofHTTPSig identifies RFC 9421 HTTP Message Signatures client instance key proofing (RFC 9635 §7.3.1).
	GNAPProofHTTPSig = "httpsig"
	// GNAPProofDetachedJWS identifies detached HTTP header JWS key proofing (`Detached-JWS`, RFC 9635 §7.3.3).
	GNAPProofDetachedJWS = "jwsd"
	// GNAPProofJWS is an alias accepted for JWS key proofing (RFC 9635 §7.3.4).
	GNAPProofJWS = "jws"

	// GNAPInteractStartRedirect requests an interactive browser redirect flow (RFC 9635 §2.5.1.1).
	GNAPInteractStartRedirect = "redirect"
	// GNAPInteractStartUserCode requests a short human-typable user_code flow (RFC 9635 §2.5.1.2).
	GNAPInteractStartUserCode = "user_code"

	// GNAPInteractFinishRedirect delivers the interaction completion reference via HTTP redirect (RFC 9635 §2.5.2.1).
	GNAPInteractFinishRedirect = "redirect"
	// GNAPInteractFinishPush delivers the interaction completion reference via HTTP push callback (RFC 9635 §2.5.2.2).
	GNAPInteractFinishPush = "push"

	// GNAPHashMethodSHA256 is the default RFC 9635 §4.2.3 interaction hash algorithm ("sha-256").
	GNAPHashMethodSHA256 = "sha-256"
	// GNAPHashMethodSHA512 is the SHA-512 RFC 9635 §4.2.3 interaction hash algorithm ("sha-512").
	GNAPHashMethodSHA512 = "sha-512"

	// GNAPBindingJWSType is the JOSE `typ` header required on detached JWS key proofs (RFC 9635 §7.3.3).
	GNAPBindingJWSType = "gnap-binding+jws"
	// GNAPBindingRotationJWSType is the JOSE `typ` header accepted on token rotation proofs.
	GNAPBindingRotationJWSType = "gnap-binding-rotation+jws"

	defaultGNAPContinueTTL   = 10 * time.Minute
	defaultGNAPInteractTTL   = 10 * time.Minute
	defaultGNAPAccessTokenTTL = 15 * time.Minute
	defaultGNAPProofMaxAge   = 5 * time.Minute
	defaultGNAPClockSkew     = 60 * time.Second
	defaultGNAPWaitSeconds   = 5
	defaultGNAPMaxBodyBytes  = 1 << 20 // 1 MiB
)

// AccessRight represents a fine-grained RFC 9635 §8 resource access right negotiated in a GNAP grant.
type AccessRight struct {
	Type       string   `json:"type"`
	Actions    []string `json:"actions,omitempty"`
	Locations  []string `json:"locations,omitempty"`
	DataTypes  []string `json:"datatypes,omitempty"`
	Identifier string   `json:"identifier,omitempty"`
	Privileges []string `json:"privileges,omitempty"`
}

// Validate checks that r has a non-empty Type and well-formed string slices.
func (r AccessRight) Validate() error {
	if strings.TrimSpace(r.Type) == "" {
		return fmt.Errorf("%w: access right type is required", ErrInvalidGNAPRequest)
	}
	for _, loc := range r.Locations {
		if strings.TrimSpace(loc) == "" {
			return fmt.Errorf("%w: access right location cannot be empty", ErrInvalidGNAPRequest)
		}
	}
	return nil
}

// Clone returns a deep copy of AccessRight with normalized non-empty entries.
func (r AccessRight) Clone() AccessRight {
	return AccessRight{
		Type:       strings.TrimSpace(r.Type),
		Actions:    gnapCleanSlice(r.Actions),
		Locations:  gnapCleanSlice(r.Locations),
		DataTypes:  gnapCleanSlice(r.DataTypes),
		Identifier: strings.TrimSpace(r.Identifier),
		Privileges: gnapCleanSlice(r.Privileges),
	}
}

// Permits checks whether this AccessRight authorizes requiredType, requiredAction (if non-empty),
// and targetLocation (exact or URI prefix match if Locations is non-empty).
func (r AccessRight) Permits(requiredType, requiredAction, targetLocation string) bool {
	if r.Type != strings.TrimSpace(requiredType) {
		return false
	}
	if act := strings.TrimSpace(requiredAction); act != "" && len(r.Actions) > 0 {
		if !slices.Contains(r.Actions, act) {
			return false
		}
	}
	if loc := strings.TrimSpace(targetLocation); loc != "" && len(r.Locations) > 0 {
		matched := false
		for _, allowed := range r.Locations {
			if loc == allowed || (strings.HasSuffix(allowed, "/") && strings.HasPrefix(loc, allowed)) ||
				strings.HasPrefix(loc, allowed+"/") || strings.HasPrefix(loc, allowed+"?") {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func gnapCleanSlice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, raw := range in {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if _, dup := seen[s]; !dup {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// GNAPProofSpec describes the client key proofing method negotiated on a GNAP client key (`"httpsig"` or `"jwsd"`).
type GNAPProofSpec struct {
	Method string
}

// MarshalJSON serializes GNAPProofSpec as a compact RFC 9635 proof string (`"httpsig"` or `"jwsd"`).
func (p GNAPProofSpec) MarshalJSON() ([]byte, error) {
	return json.Marshal(strings.ToLower(strings.TrimSpace(p.Method)))
}

// UnmarshalJSON accepts either a string (`"httpsig"`, `"jwsd"`) or an object (`{"method":"httpsig"}`) per RFC 9635 §7.1.
func (p *GNAPProofSpec) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		p.Method = ""
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		p.Method = strings.ToLower(strings.TrimSpace(s))
		return nil
	}
	var obj struct {
		Method string `json:"method"`
	}
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return err
	}
	p.Method = strings.ToLower(strings.TrimSpace(obj.Method))
	return nil
}

// GNAPClientKey binds a GNAP client instance to a proofing method and asymmetric public JWK.
type GNAPClientKey struct {
	Proof GNAPProofSpec  `json:"proof"`
	JWK   map[string]any `json:"jwk,omitempty"`
}

// GNAPClientDisplay carries optional client display metadata (RFC 9635 §2.3.1).
type GNAPClientDisplay struct {
	Name string `json:"name,omitempty"`
	URI  string `json:"uri,omitempty"`
}

// GNAPClientInstance represents either an inline `client` object or an `instance_id` reference in a GNAP request.
type GNAPClientInstance struct {
	InstanceID string             `json:"instance_id,omitempty"`
	Key        *GNAPClientKey     `json:"key,omitempty"`
	ClassID    string             `json:"class_id,omitempty"`
	Display    *GNAPClientDisplay `json:"display,omitempty"`
}

// UnmarshalJSON supports both `client: "<instance_id>"` and `client: {"key": ...}` per RFC 9635 §2.3.
func (c *GNAPClientInstance) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if trimmed[0] == '"' {
		var id string
		if err := json.Unmarshal(trimmed, &id); err != nil {
			return err
		}
		c.InstanceID = strings.TrimSpace(id)
		return nil
	}
	type plainClient GNAPClientInstance
	var pc plainClient
	if err := json.Unmarshal(trimmed, &pc); err != nil {
		return err
	}
	*c = GNAPClientInstance(pc)
	return nil
}

// GNAPAccessTokenRequest requests a key-bound GNAP access token with fine-grained AccessRight items.
type GNAPAccessTokenRequest struct {
	Access []AccessRight `json:"access"`
	Label  string        `json:"label,omitempty"`
	Flags  []string      `json:"flags,omitempty"`
}

// GNAPInteractFinishRequest specifies how the AS returns control after user interaction (RFC 9635 §2.5.2).
type GNAPInteractFinishRequest struct {
	Method     string `json:"method"`                // "redirect" or "push"
	URI        string `json:"uri"`                   // client callback URI
	Nonce      string `json:"nonce"`                 // client-generated fresh nonce
	HashMethod string `json:"hash_method,omitempty"` // defaults to "sha-256"
}

// GNAPInteractRequest specifies interactive start and finish capabilities in a GNAP grant request (RFC 9635 §2.5).
type GNAPInteractRequest struct {
	Start  []string                   `json:"start"`
	Finish *GNAPInteractFinishRequest `json:"finish,omitempty"`
}

// GNAPSubjectRequest optionally requests subject assertions/identifiers (RFC 9635 §2.2).
type GNAPSubjectRequest struct {
	SubIDFormats []string `json:"sub_id_formats,omitempty"`
	AssertionFormats []string `json:"assertion_formats,omitempty"`
}

// GNAPTxRequest represents a `POST /gnap/tx` grant negotiation request (RFC 9635 §2).
type GNAPTxRequest struct {
	AccessToken *GNAPAccessTokenRequest  `json:"access_token,omitempty"`
	AccessTokens []GNAPAccessTokenRequest `json:"-"`
	Client      GNAPClientInstance       `json:"client"`
	Interact    *GNAPInteractRequest     `json:"interact,omitempty"`
	Subject     *GNAPSubjectRequest      `json:"subject,omitempty"`
	User        map[string]any           `json:"user,omitempty"`
}

// UnmarshalJSON parses a GNAPTxRequest supporting both single-object and array `access_token` forms.
func (r *GNAPTxRequest) UnmarshalJSON(data []byte) error {
	var raw struct {
		AccessToken json.RawMessage      `json:"access_token"`
		Client      GNAPClientInstance   `json:"client"`
		Interact    *GNAPInteractRequest `json:"interact,omitempty"`
		Subject     *GNAPSubjectRequest  `json:"subject,omitempty"`
		User        map[string]any       `json:"user,omitempty"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	r.Client = raw.Client
	r.Interact = raw.Interact
	r.Subject = raw.Subject
	r.User = raw.User

	atTrim := bytes.TrimSpace(raw.AccessToken)
	if len(atTrim) > 0 && !bytes.Equal(atTrim, []byte("null")) {
		if atTrim[0] == '[' {
			var list []GNAPAccessTokenRequest
			if err := json.Unmarshal(atTrim, &list); err != nil {
				return err
			}
			r.AccessTokens = list
			if len(list) > 0 {
				first := list[0]
				r.AccessToken = &first
			}
		} else {
			var single GNAPAccessTokenRequest
			if err := json.Unmarshal(atTrim, &single); err != nil {
				return err
			}
			r.AccessToken = &single
			r.AccessTokens = []GNAPAccessTokenRequest{single}
		}
	}
	return nil
}

// GNAPContinueToken represents the single-use bound continuation token inside `continue` (RFC 9635 §3.1).
type GNAPContinueToken struct {
	Value string `json:"value"`
	Bound bool   `json:"bound,omitempty"`
}

// GNAPContinueHandle gives the client the URI and single-use continuation access token to advance a grant.
type GNAPContinueHandle struct {
	URI         string            `json:"uri"`
	Wait        int               `json:"wait,omitempty"`
	AccessToken GNAPContinueToken `json:"access_token"`
}

// GNAPUserCodeURI carries both a human-typable user_code and verification URI (RFC 9635 §3.3.3).
type GNAPUserCodeURI struct {
	Code string `json:"code"`
	URI  string `json:"uri"`
}

// GNAPInteractResponse contains AS interaction start channels and AS finish nonce (RFC 9635 §3.3).
type GNAPInteractResponse struct {
	Redirect    string           `json:"redirect,omitempty"`
	UserCode    string           `json:"user_code,omitempty"`
	UserCodeURI *GNAPUserCodeURI `json:"user_code_uri,omitempty"`
	Finish      string           `json:"finish,omitempty"`
	ExpiresIn   int64            `json:"expires_in,omitempty"`
}

// GNAPTokenManageInfo advertises rotation/revocation management URI for a GNAP access token.
type GNAPTokenManageInfo struct {
	URI    string `json:"uri"`
	Revoke string `json:"revoke,omitempty"`
}

// GNAPIssuedAccessToken represents a key-bound GNAP access token returned by the AS (RFC 9635 §3.2.1).
type GNAPIssuedAccessToken struct {
	Value     string               `json:"value"`
	Label     string               `json:"label,omitempty"`
	Manage    *GNAPTokenManageInfo `json:"manage,omitempty"`
	Access    []AccessRight        `json:"access"`
	ExpiresIn int64                `json:"expires_in"`
	Key       *GNAPClientKey       `json:"key,omitempty"`
	Flags     []string             `json:"flags,omitempty"`
}

// GNAPSubjectResponse returns subject assertions/identifiers for an approved GNAP grant.
type GNAPSubjectResponse struct {
	SubIDs    []map[string]any `json:"sub_ids,omitempty"`
	UpdatedAt int64            `json:"updated_at,omitempty"`
}

// GNAPTxResponse represents the AS response from `/gnap/tx` or `/gnap/continue/{id}` (RFC 9635 §3).
type GNAPTxResponse struct {
	TxID        string                 `json:"tx_id,omitempty"`
	InstanceID  string                 `json:"instance_id,omitempty"`
	Continue    *GNAPContinueHandle    `json:"continue,omitempty"`
	Interact    *GNAPInteractResponse  `json:"interact,omitempty"`
	AccessToken *GNAPIssuedAccessToken `json:"access_token,omitempty"`
	Subject     *GNAPSubjectResponse   `json:"subject,omitempty"`
}

// GNAPContinueRequest represents the JSON body posted to `/gnap/continue/{id}` (RFC 9635 §5.1).
type GNAPContinueRequest struct {
	InteractRef string `json:"interact_ref,omitempty"`
	// Hash optionally allows the client or test harness to pass the callback hash for server cross-verification.
	Hash string `json:"hash,omitempty"`
}

// GNAPIntrospectRequest represents a `POST /gnap/introspect` payload.
type GNAPIntrospectRequest struct {
	AccessToken  string        `json:"access_token,omitempty"`
	Token        string        `json:"token,omitempty"`
	Proof        string        `json:"proof,omitempty"`
	ResourceURI  string        `json:"resource_uri,omitempty"`
	AccessFilter []AccessRight `json:"access,omitempty"`
}

// GNAPIntrospectResponse reports key-bound GNAP access token state and fine-grained AccessRight grants.
type GNAPIntrospectResponse struct {
	Active     bool           `json:"active"`
	Access     []AccessRight  `json:"access,omitempty"`
	Key        *GNAPClientKey `json:"key,omitempty"`
	KeyJKT     string         `json:"jkt,omitempty"`
	Subject    string         `json:"sub,omitempty"`
	Issuer     string         `json:"iss,omitempty"`
	InstanceID string         `json:"instance_id,omitempty"`
	IssuedAt   int64          `json:"iat,omitempty"`
	ExpiresAt  int64          `json:"exp,omitempty"`
	Flags      []string       `json:"flags,omitempty"`
}

// GNAPInteractionApproval summarizes the single-use `interact_ref` and RFC 9635 §4.2.3 callback hash
// produced when an end-user approves an interactive GNAP transaction.
type GNAPInteractionApproval struct {
	TxID                string        `json:"tx_id"`
	Subject             string        `json:"subject"`
	InteractRef         string        `json:"interact_ref"`
	Hash                string        `json:"hash,omitempty"`
	HashMethod          string        `json:"hash_method,omitempty"`
	RedirectCallbackURI string        `json:"redirect_callback_uri,omitempty"`
	ApprovedAccess      []AccessRight `json:"approved_access"`
}

// ComputeGNAPInteractHash computes the RFC 9635 §4.2.3 SHA-256 interaction hash:
//
//	BASE64URL_NOPAD(SHA256(ASCII(clientNonce + "\n" + asNonce + "\n" + interactRef + "\n" + grantEndpointURI)))
func ComputeGNAPInteractHash(clientNonce, asNonce, interactRef, grantEndpointURI string) (string, error) {
	return ComputeGNAPInteractHashWithMethod(clientNonce, asNonce, interactRef, grantEndpointURI, GNAPHashMethodSHA256)
}

// ComputeGNAPInteractHashWithMethod computes the RFC 9635 §4.2.3 interaction hash using "sha-256" or "sha-512".
func ComputeGNAPInteractHashWithMethod(clientNonce, asNonce, interactRef, grantEndpointURI, hashMethod string) (string, error) {
	cNonce := strings.TrimSpace(clientNonce)
	sNonce := strings.TrimSpace(asNonce)
	iRef := strings.TrimSpace(interactRef)
	gURI := gnapNormalizeTargetURI(grantEndpointURI)
	if cNonce == "" || sNonce == "" || iRef == "" || gURI == "" {
		return "", fmt.Errorf("%w: clientNonce, asNonce, interactRef, and grantEndpointURI must all be non-empty", ErrInvalidGNAPRequest)
	}

	alg := strings.ToLower(strings.TrimSpace(hashMethod))
	if alg == "" {
		alg = GNAPHashMethodSHA256
	}

	hashInput := cNonce + "\n" + sNonce + "\n" + iRef + "\n" + gURI
	switch alg {
	case "sha-256", "sha256":
		sum := sha256.Sum256([]byte(hashInput))
		return base64.RawURLEncoding.EncodeToString(sum[:]), nil
	case "sha-512", "sha512":
		sum := sha512.Sum512([]byte(hashInput))
		return base64.RawURLEncoding.EncodeToString(sum[:]), nil
	default:
		return "", fmt.Errorf("%w: unsupported GNAP hash_method %q", ErrInvalidGNAPRequest, hashMethod)
	}
}

// VerifyGNAPInteractHash verifies callbackHash in constant time against RFC 9635 §4.2.3.
func VerifyGNAPInteractHash(callbackHash, clientNonce, asNonce, interactRef, grantEndpointURI, hashMethod string) error {
	expected, err := ComputeGNAPInteractHashWithMethod(clientNonce, asNonce, interactRef, grantEndpointURI, hashMethod)
	if err != nil {
		return err
	}
	cand := strings.TrimSpace(callbackHash)
	if subtle.ConstantTimeCompare([]byte(expected), []byte(cand)) != 1 {
		return ErrGNAPInteractHashMismatch
	}
	return nil
}

// GNAPServerConfig configures a standalone RFC 9635 GNAP Authorization Server.
type GNAPServerConfig struct {
	// Issuer / BaseURL is the canonical public base URL of this GNAP AS (e.g. "https://auth.example.com").
	BaseURL string
	// ContinueTTL bounds how long a single-use continuation token remains valid (default 10m).
	ContinueTTL time.Duration
	// InteractTTL bounds how long an interactive redirect/user_code challenge remains valid (default 10m).
	InteractTTL time.Duration
	// AccessTokenTTL bounds how long an issued GNAP access token remains valid (default 15m).
	AccessTokenTTL time.Duration
	// ProofMaxAge bounds the maximum age of client key proof signatures (default 5m).
	ProofMaxAge time.Duration
	// ClockSkew bounds allowed clock skew on proof timestamps (default 60s).
	ClockSkew time.Duration
	// MaxBodyBytes bounds request JSON body size (default 1 MiB).
	MaxBodyBytes int64
	// AllowAutonomousGrants permits issuing immediate key-bound tokens on `/gnap/tx` when `interact` is omitted
	// and AutonomousGrantPolicy approves the client instance.
	AllowAutonomousGrants bool
	// AutonomousGrantPolicy optionally decides whether a non-interactive `/gnap/tx` request is pre-authorized,
	// returning the subject identifier and approved AccessRight slice.
	AutonomousGrantPolicy func(ctx context.Context, instanceID string, key GNAPClientKey, requested []AccessRight) (subject string, approved []AccessRight, ok bool)
	// RegisteredAccessTypes maps symbolic string access right aliases to concrete AccessRight definitions.
	RegisteredAccessTypes map[string]AccessRight
	// NonceCache overrides the default bounded anti-replay cache for httpsig and detached JWS nonces.
	NonceCache *HTTPSignatureNonceCache
	// Now overrides time.Now for deterministic testing.
	Now func() time.Time
}

type gnapTxState uint8

const (
	gnapTxPendingInteract gnapTxState = iota + 1
	gnapTxApproved
	gnapTxFinalized
	gnapTxDenied
	gnapTxRevoked
)

type gnapResolvedKey struct {
	spec      GNAPClientKey
	proof     string // "httpsig" or "jwsd"
	pubKey    crypto.PublicKey
	jwk       map[string]any
	jkt       string
	keyID     string
}

type gnapTransaction struct {
	id                 string
	instanceID         string
	grantEndpointURI   string
	clientKey          gnapResolvedKey
	requestedAccess    []AccessRight
	approvedAccess     []AccessRight
	label              string
	subject            string
	state              gnapTxState
	hasInteract        bool
	clientFinishMethod string
	clientFinishURI    string
	clientFinishNonce  string
	hashMethod         string
	asFinishNonce      string
	userCode           string
	interactID         string
	interactRef        string
	interactRefUsed    bool
	expectedHash       string
	interactExpiresAt  time.Time
	activeContinueHash string
	continueExpiresAt  time.Time
	issuedTokenHashes  []string
	createdAt          time.Time
}

type gnapIssuedTokenRecord struct {
	tokenHash  string
	txID       string
	instanceID string
	subject    string
	label      string
	access     []AccessRight
	clientKey  gnapResolvedKey
	issuedAt   time.Time
	expiresAt  time.Time
	revoked    bool
}

// GNAPServer implements a zero-dependency RFC 9635 Grant Negotiation and Authorization Protocol server.
// Zero background goroutines are spawned at construction time.
type GNAPServer struct {
	mu                     sync.RWMutex
	cfg                    GNAPServerConfig
	nonceCache             *HTTPSignatureNonceCache
	clientsByInstanceID    map[string]gnapResolvedKey
	txByID                 map[string]*gnapTransaction
	txIDByUserCode         map[string]string
	consumedContinueTokens map[string]string // sha256Hex(continueToken) -> txID
	tokensByHash           map[string]*gnapIssuedTokenRecord
	consumedAccessTokens   map[string]string // sha256Hex(rotatedAccessToken) -> txID
}

// NewGNAPServer validates cfg and constructs a thread-safe RFC 9635 GNAPServer.
func NewGNAPServer(cfg GNAPServerConfig) (*GNAPServer, error) {
	if cfg.ContinueTTL <= 0 {
		cfg.ContinueTTL = defaultGNAPContinueTTL
	}
	if cfg.InteractTTL <= 0 {
		cfg.InteractTTL = defaultGNAPInteractTTL
	}
	if cfg.AccessTokenTTL <= 0 {
		cfg.AccessTokenTTL = defaultGNAPAccessTokenTTL
	}
	if cfg.ProofMaxAge <= 0 {
		cfg.ProofMaxAge = defaultGNAPProofMaxAge
	}
	if cfg.ClockSkew <= 0 {
		cfg.ClockSkew = defaultGNAPClockSkew
	}
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = defaultGNAPMaxBodyBytes
	}
	cfg.BaseURL = strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")

	nc := cfg.NonceCache
	if nc == nil {
		nc = NewHTTPSignatureNonceCache(16384, cfg.ProofMaxAge+cfg.ClockSkew)
	}

	return &GNAPServer{
		cfg:                    cfg,
		nonceCache:             nc,
		clientsByInstanceID:    make(map[string]gnapResolvedKey),
		txByID:                 make(map[string]*gnapTransaction),
		txIDByUserCode:         make(map[string]string),
		consumedContinueTokens: make(map[string]string),
		tokensByHash:           make(map[string]*gnapIssuedTokenRecord),
		consumedAccessTokens:   make(map[string]string),
	}, nil
}

func (s *GNAPServer) now() time.Time {
	if s.cfg.Now != nil {
		return s.cfg.Now().UTC()
	}
	return time.Now().UTC()
}

// RegisterClientInstance pre-registers a client `instance_id` with its bound key & proofing method.
func (s *GNAPServer) RegisterClientInstance(instanceID string, key GNAPClientKey) error {
	id := strings.TrimSpace(instanceID)
	if id == "" {
		return fmt.Errorf("%w: instance_id cannot be empty", ErrInvalidGNAPRequest)
	}
	rk, err := gnapParseAndResolveClientKey(key)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.clientsByInstanceID[id] = rk
	s.mu.Unlock()
	return nil
}

// Handler returns an http.Handler serving the RFC 9635 GNAP endpoints:
//   - POST /gnap/tx
//   - POST /gnap/continue/{id}
//   - POST /gnap/token/rotate
//   - POST /gnap/token/revoke
//   - POST /gnap/introspect
func (s *GNAPServer) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /gnap/tx", s.handleTx)
	mux.HandleFunc("POST /gnap/continue/{id}", s.handleContinue)
	mux.HandleFunc("POST /gnap/token/rotate", s.handleTokenRotate)
	mux.HandleFunc("POST /gnap/token/revoke", s.handleTokenRevoke)
	mux.HandleFunc("POST /gnap/introspect", s.handleIntrospect)
	return mux
}

// ServeHTTP dispatches directly to Handler() so *GNAPServer satisfies http.Handler.
func (s *GNAPServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.Handler().ServeHTTP(w, r)
}

func (s *GNAPServer) effectiveBaseURL(r *http.Request) string {
	if s.cfg.BaseURL != "" {
		return s.cfg.BaseURL
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	host := r.Host
	if host == "" && r.URL != nil {
		host = r.URL.Host
	}
	if host == "" {
		host = "localhost"
	}
	return scheme + "://" + host
}

func gnapFullRequestURI(r *http.Request, baseURL string) string {
	if r.URL != nil && r.URL.Scheme != "" && r.URL.Host != "" {
		return gnapNormalizeTargetURI(r.URL.String())
	}
	reqURI := "/"
	if r.URL != nil {
		reqURI = r.URL.RequestURI()
	}
	return gnapNormalizeTargetURI(strings.TrimRight(baseURL, "/") + reqURI)
}

func gnapNormalizeTargetURI(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	u.Fragment = ""
	if (u.Scheme == "https" && strings.HasSuffix(u.Host, ":443")) ||
		(u.Scheme == "http" && strings.HasSuffix(u.Host, ":80")) {
		if idx := strings.LastIndexByte(u.Host, ':'); idx > 0 {
			u.Host = u.Host[:idx]
		}
	}
	return u.String()
}

func (s *GNAPServer) handleTx(w http.ResponseWriter, r *http.Request) {
	bodyBytes, err := gnapReadBoundedBody(r, s.cfg.MaxBodyBytes)
	if err != nil {
		gnapWriteJSONError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if len(bytes.TrimSpace(bodyBytes)) == 0 {
		gnapWriteJSONError(w, http.StatusBadRequest, "invalid_request", "empty GNAP grant request body")
		return
	}

	var txReq GNAPTxRequest
	if err := json.Unmarshal(bodyBytes, &txReq); err != nil {
		gnapWriteJSONError(w, http.StatusBadRequest, "invalid_request", "malformed GNAP JSON payload")
		return
	}
	if txReq.AccessToken == nil || len(txReq.AccessToken.Access) == 0 {
		gnapWriteJSONError(w, http.StatusBadRequest, "invalid_request", "access_token.access must contain at least one AccessRight")
		return
	}

	requestedRights := make([]AccessRight, 0, len(txReq.AccessToken.Access))
	for _, ar := range txReq.AccessToken.Access {
		cleanAR := ar.Clone()
		if err := cleanAR.Validate(); err != nil {
			gnapWriteJSONError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		requestedRights = append(requestedRights, cleanAR)
	}

	// Resolve client key (inline or pre-registered instance_id)
	resolvedKey, instanceID, err := s.resolveTxClientKey(txReq.Client)
	if err != nil {
		gnapWriteJSONError(w, http.StatusBadRequest, "invalid_client", err.Error())
		return
	}

	// Verify cryptographic key proof on /gnap/tx (no bound access token yet)
	now := s.now()
	baseURL := s.effectiveBaseURL(r)
	grantURI := gnapFullRequestURI(r, baseURL)
	if err := s.verifyClientProof(r, bodyBytes, resolvedKey, "", false, now, baseURL); err != nil {
		gnapWriteJSONError(w, http.StatusUnauthorized, "invalid_proof", err.Error())
		return
	}

	txID, err := randomBase64URL(18)
	if err != nil {
		gnapWriteJSONError(w, http.StatusInternalServerError, "server_error", "entropy failure")
		return
	}

	// Check if interactive negotiation is requested
	if txReq.Interact != nil && len(txReq.Interact.Start) > 0 {
		wantRedirect := slices.Contains(txReq.Interact.Start, GNAPInteractStartRedirect)
		wantUserCode := slices.Contains(txReq.Interact.Start, GNAPInteractStartUserCode) ||
			slices.Contains(txReq.Interact.Start, "user_code_uri")
		if !wantRedirect && !wantUserCode {
			gnapWriteJSONError(w, http.StatusBadRequest, "invalid_interaction", "unsupported interact.start modes")
			return
		}

		var finishMethod, finishURI, clientNonce, hashMethod string
		var asFinishNonce string
		if txReq.Interact.Finish != nil {
			finishMethod = strings.ToLower(strings.TrimSpace(txReq.Interact.Finish.Method))
			if finishMethod != GNAPInteractFinishRedirect && finishMethod != GNAPInteractFinishPush {
				gnapWriteJSONError(w, http.StatusBadRequest, "invalid_interaction", "interact.finish.method must be redirect or push")
				return
			}
			finishURI = strings.TrimSpace(txReq.Interact.Finish.URI)
			clientNonce = strings.TrimSpace(txReq.Interact.Finish.Nonce)
			if finishURI == "" || len(clientNonce) < 8 {
				gnapWriteJSONError(w, http.StatusBadRequest, "invalid_interaction", "interact.finish requires uri and nonce (>= 8 chars)")
				return
			}
			if u, uErr := url.Parse(finishURI); uErr != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
				gnapWriteJSONError(w, http.StatusBadRequest, "invalid_interaction", "interact.finish.uri must be a valid HTTP(S) URI")
				return
			}
			hashMethod = strings.ToLower(strings.TrimSpace(txReq.Interact.Finish.HashMethod))
			if hashMethod == "" {
				hashMethod = GNAPHashMethodSHA256
			}
			if hashMethod != GNAPHashMethodSHA256 && hashMethod != GNAPHashMethodSHA512 {
				gnapWriteJSONError(w, http.StatusBadRequest, "invalid_interaction", "unsupported interact.finish.hash_method")
				return
			}
			asFinishNonce, err = randomBase64URL(24)
			if err != nil {
				gnapWriteJSONError(w, http.StatusInternalServerError, "server_error", "entropy failure")
				return
			}
		}

		interactID, err := randomBase64URL(18)
		if err != nil {
			gnapWriteJSONError(w, http.StatusInternalServerError, "server_error", "entropy failure")
			return
		}
		var userCode string
		if wantUserCode {
			userCode, err = gnapGenerateUserCode()
			if err != nil {
				gnapWriteJSONError(w, http.StatusInternalServerError, "server_error", "entropy failure")
				return
			}
		}
		contToken, err := randomBase64URL(32)
		if err != nil {
			gnapWriteJSONError(w, http.StatusInternalServerError, "server_error", "entropy failure")
			return
		}

		tx := &gnapTransaction{
			id:                 txID,
			instanceID:         instanceID,
			grantEndpointURI:   grantURI,
			clientKey:          resolvedKey,
			requestedAccess:    requestedRights,
			label:              strings.TrimSpace(txReq.AccessToken.Label),
			state:              gnapTxPendingInteract,
			hasInteract:        true,
			clientFinishMethod: finishMethod,
			clientFinishURI:    finishURI,
			clientFinishNonce:  clientNonce,
			hashMethod:         hashMethod,
			asFinishNonce:      asFinishNonce,
			userCode:           userCode,
			interactID:         interactID,
			interactExpiresAt:  now.Add(s.cfg.InteractTTL),
			activeContinueHash: sha256Hex("gnap-cont:" + contToken),
			continueExpiresAt:  now.Add(s.cfg.ContinueTTL),
			createdAt:          now,
		}

		s.mu.Lock()
		s.txByID[txID] = tx
		if userCode != "" {
			s.txIDByUserCode[userCode] = txID
		}
		s.mu.Unlock()

		interactResp := &GNAPInteractResponse{
			Finish:    asFinishNonce,
			ExpiresIn: int64(s.cfg.InteractTTL.Seconds()),
		}
		if wantRedirect {
			interactResp.Redirect = baseURL + "/gnap/interact/" + interactID
		}
		if wantUserCode {
			interactResp.UserCode = userCode
			interactResp.UserCodeURI = &GNAPUserCodeURI{
				Code: userCode,
				URI:  baseURL + "/gnap/device",
			}
		}

		resp := GNAPTxResponse{
			TxID:       txID,
			InstanceID: instanceID,
			Interact:   interactResp,
			Continue: &GNAPContinueHandle{
				URI:  baseURL + "/gnap/continue/" + txID,
				Wait: defaultGNAPWaitSeconds,
				AccessToken: GNAPContinueToken{
					Value: contToken,
					Bound: true,
				},
			},
		}
		gnapWriteJSON(w, http.StatusOK, resp)
		return
	}

	// Autonomous (non-interactive) grant path if configured
	if !s.cfg.AllowAutonomousGrants {
		gnapWriteJSONError(w, http.StatusBadRequest, "user_interaction_required", "interactive grant negotiation required")
		return
	}
	sub := "client:" + instanceID
	approved := requestedRights
	if s.cfg.AutonomousGrantPolicy != nil {
		polSub, polRights, ok := s.cfg.AutonomousGrantPolicy(r.Context(), instanceID, resolvedKey.spec, requestedRights)
		if !ok || len(polRights) == 0 {
			gnapWriteJSONError(w, http.StatusForbidden, "request_denied", "autonomous GNAP grant denied by policy")
			return
		}
		sub = polSub
		approved = polRights
	}

	contToken, err := randomBase64URL(32)
	if err != nil {
		gnapWriteJSONError(w, http.StatusInternalServerError, "server_error", "entropy failure")
		return
	}

	tx := &gnapTransaction{
		id:                 txID,
		instanceID:         instanceID,
		grantEndpointURI:   grantURI,
		clientKey:          resolvedKey,
		requestedAccess:    requestedRights,
		approvedAccess:     approved,
		label:              strings.TrimSpace(txReq.AccessToken.Label),
		subject:            sub,
		state:              gnapTxFinalized,
		activeContinueHash: sha256Hex("gnap-cont:" + contToken),
		continueExpiresAt:  now.Add(s.cfg.ContinueTTL),
		createdAt:          now,
	}

	s.mu.Lock()
	s.txByID[txID] = tx
	issuedAT, err := s.mintBoundAccessTokenLocked(tx, baseURL, now)
	s.mu.Unlock()
	if err != nil {
		gnapWriteJSONError(w, http.StatusInternalServerError, "server_error", err.Error())
		return
	}

	gnapWriteJSON(w, http.StatusOK, GNAPTxResponse{
		TxID:        txID,
		InstanceID:  instanceID,
		AccessToken: issuedAT,
		Continue: &GNAPContinueHandle{
			URI:  baseURL + "/gnap/continue/" + txID,
			Wait: defaultGNAPWaitSeconds,
			AccessToken: GNAPContinueToken{
				Value: contToken,
				Bound: true,
			},
		},
	})
}

// ApproveInteraction marks a pending interactive GNAP transaction as approved by subject,
// minting a single-use `interact_ref` and computing the RFC 9635 §4.2.3 callback hash.
// If approvedAccess is nil/empty, the transaction's originally requested AccessRight slice is approved.
func (s *GNAPServer) ApproveInteraction(txID, subject string, approvedAccess []AccessRight) (*GNAPInteractionApproval, error) {
	id := strings.TrimSpace(txID)
	sub := strings.TrimSpace(subject)
	if id == "" || sub == "" {
		return nil, fmt.Errorf("%w: txID and subject are required", ErrInvalidGNAPRequest)
	}

	interactRef, err := randomBase64URL(24)
	if err != nil {
		return nil, err
	}

	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, exists := s.txByID[id]
	if !exists {
		return nil, fmt.Errorf("%w: unknown GNAP transaction %q", ErrInvalidGNAPRequest, id)
	}
	if tx.state != gnapTxPendingInteract {
		return nil, fmt.Errorf("%w: transaction %q cannot be approved in state %d", ErrGNAPTransactionDenied, id, tx.state)
	}
	if !tx.interactExpiresAt.IsZero() && now.After(tx.interactExpiresAt) {
		tx.state = gnapTxDenied
		return nil, fmt.Errorf("%w: interaction window expired for transaction %q", ErrGNAPTransactionDenied, id)
	}

	var rights []AccessRight
	if len(approvedAccess) > 0 {
		rights = make([]AccessRight, 0, len(approvedAccess))
		for _, ar := range approvedAccess {
			cleanAR := ar.Clone()
			if err := cleanAR.Validate(); err != nil {
				return nil, err
			}
			rights = append(rights, cleanAR)
		}
	} else {
		rights = make([]AccessRight, len(tx.requestedAccess))
		for i, ar := range tx.requestedAccess {
			rights[i] = ar.Clone()
		}
	}

	var finishHash, redirectCB string
	if tx.clientFinishNonce != "" && tx.asFinishNonce != "" {
		finishHash, err = ComputeGNAPInteractHashWithMethod(
			tx.clientFinishNonce,
			tx.asFinishNonce,
			interactRef,
			tx.grantEndpointURI,
			tx.hashMethod,
		)
		if err != nil {
			return nil, err
		}
		if tx.clientFinishMethod == GNAPInteractFinishRedirect && tx.clientFinishURI != "" {
			if u, uErr := url.Parse(tx.clientFinishURI); uErr == nil {
				q := u.Query()
				q.Set("interact_ref", interactRef)
				q.Set("hash", finishHash)
				u.RawQuery = q.Encode()
				redirectCB = u.String()
			}
		}
	}

	tx.subject = sub
	tx.approvedAccess = rights
	tx.interactRef = interactRef
	tx.interactRefUsed = false
	tx.expectedHash = finishHash
	tx.state = gnapTxApproved

	return &GNAPInteractionApproval{
		TxID:                tx.id,
		Subject:             sub,
		InteractRef:         interactRef,
		Hash:                finishHash,
		HashMethod:          tx.hashMethod,
		RedirectCallbackURI: redirectCB,
		ApprovedAccess:      rights,
	}, nil
}

// ApproveByUserCode resolves a pending GNAP interaction via its human-typable `user_code` and approves it.
func (s *GNAPServer) ApproveByUserCode(userCode, subject string, approvedAccess []AccessRight) (*GNAPInteractionApproval, error) {
	code := strings.ToUpper(strings.TrimSpace(userCode))
	s.mu.RLock()
	txID, ok := s.txIDByUserCode[code]
	s.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: unknown user_code %q", ErrInvalidGNAPRequest, userCode)
	}
	return s.ApproveInteraction(txID, subject, approvedAccess)
}

// DenyInteraction denies a pending interactive GNAP transaction and revokes its continuation handle.
func (s *GNAPServer) DenyInteraction(txID string) error {
	id := strings.TrimSpace(txID)
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, ok := s.txByID[id]
	if !ok {
		return fmt.Errorf("%w: unknown GNAP transaction %q", ErrInvalidGNAPRequest, id)
	}
	tx.state = gnapTxDenied
	s.revokeTransactionLocked(tx)
	return nil
}

func (s *GNAPServer) revokeTransactionLocked(tx *gnapTransaction) {
	if tx == nil {
		return
	}
	if tx.activeContinueHash != "" {
		s.consumedContinueTokens[tx.activeContinueHash] = tx.id
		tx.activeContinueHash = ""
	}
	for _, tokHash := range tx.issuedTokenHashes {
		if rec, ok := s.tokensByHash[tokHash]; ok {
			rec.revoked = true
		}
	}
	if tx.state != gnapTxDenied {
		tx.state = gnapTxRevoked
	}
}

func (s *GNAPServer) handleContinue(w http.ResponseWriter, r *http.Request) {
	txID := strings.TrimSpace(r.PathValue("id"))
	if txID == "" {
		gnapWriteJSONError(w, http.StatusBadRequest, "invalid_request", "missing continuation transaction id")
		return
	}

	contToken, err := gnapExtractAuthToken(r)
	if err != nil {
		gnapWriteJSONError(w, http.StatusUnauthorized, "invalid_continuation", err.Error())
		return
	}
	contHash := sha256Hex("gnap-cont:" + contToken)

	bodyBytes, err := gnapReadBoundedBody(r, s.cfg.MaxBodyBytes)
	if err != nil {
		gnapWriteJSONError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	var contReq GNAPContinueRequest
	if len(bytes.TrimSpace(bodyBytes)) > 0 {
		if err := json.Unmarshal(bodyBytes, &contReq); err != nil {
			gnapWriteJSONError(w, http.StatusBadRequest, "invalid_request", "malformed GNAP continuation JSON")
			return
		}
	}

	now := s.now()
	baseURL := s.effectiveBaseURL(r)

	// Step 1: Check continuation token replay BEFORE anything else!
	// Presenting an already-consumed single-use continuation token immediately revokes the grant & all its tokens!
	s.mu.Lock()
	if consumedTxID, wasConsumed := s.consumedContinueTokens[contHash]; wasConsumed {
		if victimTx, ok := s.txByID[consumedTxID]; ok {
			s.revokeTransactionLocked(victimTx)
		}
		if pathTx, ok := s.txByID[txID]; ok && pathTx != nil {
			s.revokeTransactionLocked(pathTx)
		}
		s.mu.Unlock()
		gnapWriteJSONError(w, http.StatusUnauthorized, "invalid_continuation", ErrGNAPContinuationConsumed.Error())
		return
	}

	tx, exists := s.txByID[txID]
	if !exists {
		s.mu.Unlock()
		gnapWriteJSONError(w, http.StatusNotFound, "unknown_request", "unknown GNAP continuation handle")
		return
	}
	if tx.state == gnapTxRevoked || tx.state == gnapTxDenied {
		s.mu.Unlock()
		gnapWriteJSONError(w, http.StatusForbidden, "request_denied", ErrGNAPTransactionDenied.Error())
		return
	}
	if tx.activeContinueHash == "" || subtle.ConstantTimeCompare([]byte(tx.activeContinueHash), []byte(contHash)) != 1 {
		s.mu.Unlock()
		gnapWriteJSONError(w, http.StatusUnauthorized, "invalid_continuation", "unrecognized continuation access token")
		return
	}
	if !tx.continueExpiresAt.IsZero() && now.After(tx.continueExpiresAt) {
		s.revokeTransactionLocked(tx)
		s.mu.Unlock()
		gnapWriteJSONError(w, http.StatusUnauthorized, "invalid_continuation", "continuation access token expired")
		return
	}
	clientKey := tx.clientKey
	s.mu.Unlock()

	// Step 2: Verify client instance key proof bound to `Authorization: GNAP <contToken>`.
	if err := s.verifyClientProof(r, bodyBytes, clientKey, contToken, false, now, baseURL); err != nil {
		gnapWriteJSONError(w, http.StatusUnauthorized, "invalid_proof", err.Error())
		return
	}

	nextContToken, err := randomBase64URL(32)
	if err != nil {
		gnapWriteJSONError(w, http.StatusInternalServerError, "server_error", "entropy failure")
		return
	}
	nextContHash := sha256Hex("gnap-cont:" + nextContToken)

	// Step 3: Atomically consume the presented continuation token and advance grant state.
	s.mu.Lock()
	if _, wasConsumed := s.consumedContinueTokens[contHash]; wasConsumed || tx.activeContinueHash != contHash {
		s.revokeTransactionLocked(tx)
		s.mu.Unlock()
		gnapWriteJSONError(w, http.StatusUnauthorized, "invalid_continuation", ErrGNAPContinuationConsumed.Error())
		return
	}
	// Consume single-use continuation token immediately!
	s.consumedContinueTokens[contHash] = tx.id
	tx.activeContinueHash = ""

	switch tx.state {
	case gnapTxPendingInteract:
		if strings.TrimSpace(contReq.InteractRef) != "" {
			s.revokeTransactionLocked(tx)
			s.mu.Unlock()
			gnapWriteJSONError(w, http.StatusBadRequest, "invalid_interaction", "unexpected interact_ref before interaction approval")
			return
		}
		// Polling while user interaction is still pending: rotate single-use continuation token!
		tx.activeContinueHash = nextContHash
		tx.continueExpiresAt = now.Add(s.cfg.ContinueTTL)
		s.mu.Unlock()

		gnapWriteJSON(w, http.StatusOK, GNAPTxResponse{
			TxID:       tx.id,
			InstanceID: tx.instanceID,
			Continue: &GNAPContinueHandle{
				URI:  baseURL + "/gnap/continue/" + tx.id,
				Wait: defaultGNAPWaitSeconds,
				AccessToken: GNAPContinueToken{
					Value: nextContToken,
					Bound: true,
				},
			},
		})
		return

	case gnapTxApproved:
		if tx.hasInteract {
			if tx.interactRefUsed {
				s.revokeTransactionLocked(tx)
				s.mu.Unlock()
				gnapWriteJSONError(w, http.StatusBadRequest, "invalid_interaction", "interact_ref already consumed")
				return
			}
			iRef := strings.TrimSpace(contReq.InteractRef)
			if iRef == "" || subtle.ConstantTimeCompare([]byte(tx.interactRef), []byte(iRef)) != 1 {
				s.revokeTransactionLocked(tx)
				s.mu.Unlock()
				gnapWriteJSONError(w, http.StatusBadRequest, "invalid_interaction", ErrGNAPInteractHashMismatch.Error())
				return
			}
			if strings.TrimSpace(contReq.Hash) != "" && tx.expectedHash != "" {
				if subtle.ConstantTimeCompare([]byte(tx.expectedHash), []byte(strings.TrimSpace(contReq.Hash))) != 1 {
					s.revokeTransactionLocked(tx)
					s.mu.Unlock()
					gnapWriteJSONError(w, http.StatusBadRequest, "invalid_interaction", ErrGNAPInteractHashMismatch.Error())
					return
				}
			}
			tx.interactRefUsed = true
		}

		tx.state = gnapTxFinalized
		tx.activeContinueHash = nextContHash
		tx.continueExpiresAt = now.Add(s.cfg.ContinueTTL)

		issuedAT, mintErr := s.mintBoundAccessTokenLocked(tx, baseURL, now)
		subjectID := tx.subject
		s.mu.Unlock()
		if mintErr != nil {
			gnapWriteJSONError(w, http.StatusInternalServerError, "server_error", mintErr.Error())
			return
		}

		var subResp *GNAPSubjectResponse
		if subjectID != "" {
			subResp = &GNAPSubjectResponse{
				SubIDs: []map[string]any{
					{"format": "opaque", "id": subjectID},
				},
				UpdatedAt: now.Unix(),
			}
		}

		gnapWriteJSON(w, http.StatusOK, GNAPTxResponse{
			TxID:        tx.id,
			InstanceID:  tx.instanceID,
			AccessToken: issuedAT,
			Subject:     subResp,
			Continue: &GNAPContinueHandle{
				URI: baseURL + "/gnap/continue/" + tx.id,
				AccessToken: GNAPContinueToken{
					Value: nextContToken,
					Bound: true,
				},
			},
		})
		return

	case gnapTxFinalized:
		// Subsequent continuation step on finalized grant: rotate single-use continuation token and refresh access token!
		if strings.TrimSpace(contReq.InteractRef) != "" {
			s.revokeTransactionLocked(tx)
			s.mu.Unlock()
			gnapWriteJSONError(w, http.StatusBadRequest, "invalid_interaction", "interact_ref cannot be replayed on finalized grant")
			return
		}
		tx.activeContinueHash = nextContHash
		tx.continueExpiresAt = now.Add(s.cfg.ContinueTTL)
		issuedAT, mintErr := s.mintBoundAccessTokenLocked(tx, baseURL, now)
		s.mu.Unlock()
		if mintErr != nil {
			gnapWriteJSONError(w, http.StatusInternalServerError, "server_error", mintErr.Error())
			return
		}
		gnapWriteJSON(w, http.StatusOK, GNAPTxResponse{
			TxID:        tx.id,
			InstanceID:  tx.instanceID,
			AccessToken: issuedAT,
			Continue: &GNAPContinueHandle{
				URI: baseURL + "/gnap/continue/" + tx.id,
				AccessToken: GNAPContinueToken{
					Value: nextContToken,
					Bound: true,
				},
			},
		})
		return

	default:
		s.revokeTransactionLocked(tx)
		s.mu.Unlock()
		gnapWriteJSONError(w, http.StatusForbidden, "request_denied", ErrGNAPTransactionDenied.Error())
	}
}

func (s *GNAPServer) mintBoundAccessTokenLocked(tx *gnapTransaction, baseURL string, now time.Time) (*GNAPIssuedAccessToken, error) {
	rawVal, err := randomBase64URL(32)
	if err != nil {
		return nil, err
	}
	tokVal := "gnap_at_" + rawVal
	tokHash := sha256Hex("gnap-at:" + tokVal)

	rights := make([]AccessRight, len(tx.approvedAccess))
	for i, ar := range tx.approvedAccess {
		rights[i] = ar.Clone()
	}

	rec := &gnapIssuedTokenRecord{
		tokenHash:  tokHash,
		txID:       tx.id,
		instanceID: tx.instanceID,
		subject:    tx.subject,
		label:      tx.label,
		access:     rights,
		clientKey:  tx.clientKey,
		issuedAt:   now,
		expiresAt:  now.Add(s.cfg.AccessTokenTTL),
	}
	s.tokensByHash[tokHash] = rec
	tx.issuedTokenHashes = append(tx.issuedTokenHashes, tokHash)

	keyCopy := GNAPClientKey{
		Proof: GNAPProofSpec{Method: tx.clientKey.proof},
		JWK:   gnapCloneMap(tx.clientKey.jwk),
	}
	return &GNAPIssuedAccessToken{
		Value:     tokVal,
		Label:     tx.label,
		Access:    rights,
		ExpiresIn: int64(s.cfg.AccessTokenTTL.Seconds()),
		Key:       &keyCopy,
		Flags:     []string{"key-bound"},
		Manage: &GNAPTokenManageInfo{
			URI:    baseURL + "/gnap/token/rotate",
			Revoke: baseURL + "/gnap/token/revoke",
		},
	}, nil
}

func (s *GNAPServer) handleTokenRotate(w http.ResponseWriter, r *http.Request) {
	rawToken, err := gnapExtractAuthToken(r)
	if err != nil {
		gnapWriteJSONError(w, http.StatusUnauthorized, "invalid_token", err.Error())
		return
	}
	bodyBytes, err := gnapReadBoundedBody(r, s.cfg.MaxBodyBytes)
	if err != nil {
		gnapWriteJSONError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	tokHash := sha256Hex("gnap-at:" + rawToken)
	now := s.now()
	baseURL := s.effectiveBaseURL(r)

	s.mu.Lock()
	// Replaying an already-rotated access token revokes the entire grant token family!
	if rotatedTxID, wasRotated := s.consumedAccessTokens[tokHash]; wasRotated {
		if victimTx, ok := s.txByID[rotatedTxID]; ok {
			s.revokeTransactionLocked(victimTx)
		}
		s.mu.Unlock()
		gnapWriteJSONError(w, http.StatusUnauthorized, "invalid_token", "GNAP access token already rotated; grant revoked")
		return
	}

	rec, exists := s.tokensByHash[tokHash]
	if !exists || rec.revoked || now.After(rec.expiresAt) {
		s.mu.Unlock()
		gnapWriteJSONError(w, http.StatusUnauthorized, "invalid_token", "unknown, revoked, or expired GNAP access token")
		return
	}
	clientKey := rec.clientKey
	tx := s.txByID[rec.txID]
	if tx == nil || tx.state == gnapTxRevoked || tx.state == gnapTxDenied {
		s.mu.Unlock()
		gnapWriteJSONError(w, http.StatusUnauthorized, "invalid_token", "associated GNAP grant has been revoked")
		return
	}
	s.mu.Unlock()

	// Verify key proof from the exact bound key!
	if err := s.verifyClientProof(r, bodyBytes, clientKey, rawToken, true, now, baseURL); err != nil {
		gnapWriteJSONError(w, http.StatusUnauthorized, "invalid_proof", err.Error())
		return
	}

	s.mu.Lock()
	if rec.revoked {
		s.mu.Unlock()
		gnapWriteJSONError(w, http.StatusUnauthorized, "invalid_token", "GNAP access token concurrently revoked")
		return
	}
	rec.revoked = true
	s.consumedAccessTokens[tokHash] = rec.txID

	newAT, mintErr := s.mintBoundAccessTokenLocked(tx, baseURL, now)
	s.mu.Unlock()
	if mintErr != nil {
		gnapWriteJSONError(w, http.StatusInternalServerError, "server_error", mintErr.Error())
		return
	}

	gnapWriteJSON(w, http.StatusOK, map[string]any{
		"access_token": newAT,
	})
}

func (s *GNAPServer) handleTokenRevoke(w http.ResponseWriter, r *http.Request) {
	rawToken, err := gnapExtractAuthToken(r)
	if err != nil {
		gnapWriteJSONError(w, http.StatusUnauthorized, "invalid_token", err.Error())
		return
	}
	bodyBytes, err := gnapReadBoundedBody(r, s.cfg.MaxBodyBytes)
	if err != nil {
		gnapWriteJSONError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	tokHash := sha256Hex("gnap-at:" + rawToken)
	now := s.now()
	baseURL := s.effectiveBaseURL(r)

	s.mu.RLock()
	rec, exists := s.tokensByHash[tokHash]
	var clientKey gnapResolvedKey
	if exists {
		clientKey = rec.clientKey
	}
	s.mu.RUnlock()

	if !exists {
		gnapWriteJSONError(w, http.StatusUnauthorized, "invalid_token", "unknown GNAP access token")
		return
	}

	if err := s.verifyClientProof(r, bodyBytes, clientKey, rawToken, false, now, baseURL); err != nil {
		gnapWriteJSONError(w, http.StatusUnauthorized, "invalid_proof", err.Error())
		return
	}

	s.mu.Lock()
	rec.revoked = true
	s.mu.Unlock()

	gnapWriteJSON(w, http.StatusOK, map[string]any{
		"revoked": true,
	})
}

func (s *GNAPServer) handleIntrospect(w http.ResponseWriter, r *http.Request) {
	bodyBytes, err := gnapReadBoundedBody(r, s.cfg.MaxBodyBytes)
	if err != nil {
		gnapWriteJSONError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	var req GNAPIntrospectRequest
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/x-www-form-urlencoded") {
		vals, err := url.ParseQuery(string(bodyBytes))
		if err != nil {
			gnapWriteJSONError(w, http.StatusBadRequest, "invalid_request", "malformed form body")
			return
		}
		req.Token = vals.Get("token")
		if req.Token == "" {
			req.Token = vals.Get("access_token")
		}
		req.ResourceURI = vals.Get("resource_uri")
	} else if len(bytes.TrimSpace(bodyBytes)) > 0 {
		if err := json.Unmarshal(bodyBytes, &req); err != nil {
			gnapWriteJSONError(w, http.StatusBadRequest, "invalid_request", "malformed introspection JSON")
			return
		}
	}

	rawTok := strings.TrimSpace(req.AccessToken)
	if rawTok == "" {
		rawTok = strings.TrimSpace(req.Token)
	}
	if rawTok == "" {
		gnapWriteJSONError(w, http.StatusBadRequest, "invalid_request", "missing token parameter")
		return
	}

	resp := s.IntrospectAccessToken(rawTok)
	gnapWriteJSON(w, http.StatusOK, resp)
}

// IntrospectAccessToken evaluates a GNAP key-bound access token in-process and returns its active state,
// negotiated AccessRight array, and bound client key JWK/thumbprint.
func (s *GNAPServer) IntrospectAccessToken(rawToken string) GNAPIntrospectResponse {
	tok := strings.TrimSpace(rawToken)
	if tok == "" {
		return GNAPIntrospectResponse{Active: false}
	}
	tokHash := sha256Hex("gnap-at:" + tok)
	now := s.now()

	s.mu.RLock()
	defer s.mu.RUnlock()

	rec, exists := s.tokensByHash[tokHash]
	if !exists || rec.revoked || now.After(rec.expiresAt) {
		return GNAPIntrospectResponse{Active: false}
	}
	if tx := s.txByID[rec.txID]; tx != nil && (tx.state == gnapTxRevoked || tx.state == gnapTxDenied) {
		return GNAPIntrospectResponse{Active: false}
	}

	rights := make([]AccessRight, len(rec.access))
	for i, ar := range rec.access {
		rights[i] = ar.Clone()
	}
	keyCopy := GNAPClientKey{
		Proof: GNAPProofSpec{Method: rec.clientKey.proof},
		JWK:   gnapCloneMap(rec.clientKey.jwk),
	}

	return GNAPIntrospectResponse{
		Active:     true,
		Access:     rights,
		Key:        &keyCopy,
		KeyJKT:     rec.clientKey.jkt,
		Subject:    rec.subject,
		Issuer:     s.cfg.BaseURL,
		InstanceID: rec.instanceID,
		IssuedAt:   rec.issuedAt.Unix(),
		ExpiresAt:  rec.expiresAt.Unix(),
		Flags:      []string{"key-bound"},
	}
}

// VerifyGNAPBoundResourceRequest validates an incoming HTTP request carrying `Authorization: GNAP <token>`
// along with its bound cryptographic proof (`httpsig` or `Detached-JWS`), and checks that at least one
// negotiated AccessRight permits `(requiredType, requiredAction, targetLocation)`.
func (s *GNAPServer) VerifyGNAPBoundResourceRequest(
	r *http.Request,
	requiredType string,
	requiredAction string,
	targetLocation string,
) (*GNAPIntrospectResponse, error) {
	if r == nil {
		return nil, ErrInvalidGNAPRequest
	}
	rawToken, err := gnapExtractAuthToken(r)
	if err != nil {
		return nil, err
	}
	bodyBytes, err := gnapReadBoundedBody(r, s.cfg.MaxBodyBytes)
	if err != nil {
		return nil, err
	}

	tokHash := sha256Hex("gnap-at:" + rawToken)
	now := s.now()
	baseURL := s.effectiveBaseURL(r)

	s.mu.RLock()
	rec, exists := s.tokensByHash[tokHash]
	var clientKey gnapResolvedKey
	var grantRevoked bool
	if exists {
		clientKey = rec.clientKey
		if tx := s.txByID[rec.txID]; tx != nil && (tx.state == gnapTxRevoked || tx.state == gnapTxDenied) {
			grantRevoked = true
		}
	}
	s.mu.RUnlock()

	if !exists || rec.revoked || grantRevoked || now.After(rec.expiresAt) {
		return nil, fmt.Errorf("%w: inactive, expired, or revoked GNAP access token", ErrInvalidToken)
	}

	if err := s.verifyClientProof(r, bodyBytes, clientKey, rawToken, false, now, baseURL); err != nil {
		return nil, err
	}

	info := s.IntrospectAccessToken(rawToken)
	if !info.Active {
		return nil, ErrInvalidToken
	}

	if strings.TrimSpace(requiredType) != "" {
		loc := strings.TrimSpace(targetLocation)
		if loc == "" {
			loc = gnapFullRequestURI(r, baseURL)
		}
		permitted := false
		for _, ar := range info.Access {
			if ar.Permits(requiredType, requiredAction, loc) {
				permitted = true
				break
			}
		}
		if !permitted {
			return nil, fmt.Errorf("%w: GNAP token lacks access right type=%q action=%q location=%q",
				ErrForbidden, requiredType, requiredAction, loc)
		}
	}

	return &info, nil
}

type gnapContextKey struct{}

// GNAPTokenFromContext retrieves the verified GNAPIntrospectResponse attached by GNAPResourceMiddleware.
func GNAPTokenFromContext(ctx context.Context) (*GNAPIntrospectResponse, bool) {
	if ctx == nil {
		return nil, false
	}
	v, ok := ctx.Value(gnapContextKey{}).(*GNAPIntrospectResponse)
	return v, ok && v != nil
}

// GNAPResourceMiddleware enforces key-bound GNAP token verification and AccessRight authorization on HTTP routes.
func (s *GNAPServer) GNAPResourceMiddleware(requiredType, requiredAction string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			info, err := s.VerifyGNAPBoundResourceRequest(r, requiredType, requiredAction, "")
			if err != nil {
				status := http.StatusUnauthorized
				code := "invalid_token"
				if errors.Is(err, ErrForbidden) {
					status = http.StatusForbidden
					code = "insufficient_access"
				}
				gnapWriteJSONError(w, status, code, err.Error())
				return
			}
			ctx := context.WithValue(r.Context(), gnapContextKey{}, info)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func (s *GNAPServer) resolveTxClientKey(client GNAPClientInstance) (gnapResolvedKey, string, error) {
	if strings.TrimSpace(client.InstanceID) != "" && client.Key == nil {
		s.mu.RLock()
		rk, ok := s.clientsByInstanceID[strings.TrimSpace(client.InstanceID)]
		s.mu.RUnlock()
		if !ok {
			return gnapResolvedKey{}, "", fmt.Errorf("%w: unregistered client instance_id %q", ErrInvalidGNAPRequest, client.InstanceID)
		}
		return rk, strings.TrimSpace(client.InstanceID), nil
	}
	if client.Key == nil {
		return gnapResolvedKey{}, "", fmt.Errorf("%w: client.key or registered client.instance_id is required", ErrInvalidGNAPRequest)
	}
	rk, err := gnapParseAndResolveClientKey(*client.Key)
	if err != nil {
		return gnapResolvedKey{}, "", err
	}
	instID := strings.TrimSpace(client.InstanceID)
	if instID == "" {
		instID = "inst_" + rk.jkt[:16]
	}
	s.mu.Lock()
	if existing, exists := s.clientsByInstanceID[instID]; exists {
		if existing.jkt != rk.jkt || existing.proof != rk.proof {
			s.mu.Unlock()
			return gnapResolvedKey{}, "", fmt.Errorf("%w: client instance_id %q already bound to a different key", ErrInvalidGNAPRequest, instID)
		}
	} else {
		s.clientsByInstanceID[instID] = rk
	}
	s.mu.Unlock()
	return rk, instID, nil
}

func gnapParseAndResolveClientKey(ck GNAPClientKey) (gnapResolvedKey, error) {
	proof := strings.ToLower(strings.TrimSpace(ck.Proof.Method))
	switch proof {
	case GNAPProofHTTPSig:
		// canonical
	case GNAPProofDetachedJWS, GNAPProofJWS:
		proof = GNAPProofDetachedJWS
	default:
		return gnapResolvedKey{}, fmt.Errorf("%w: unsupported GNAP client key proof %q (expected httpsig or jwsd)", ErrGNAPKeyProofInvalid, ck.Proof.Method)
	}
	if len(ck.JWK) == 0 {
		return gnapResolvedKey{}, fmt.Errorf("%w: client key jwk is required", ErrGNAPKeyProofInvalid)
	}

	pubKey, canonicalJWK, jkt, keyID, err := gnapParsePublicJWK(ck.JWK)
	if err != nil {
		return gnapResolvedKey{}, err
	}

	return gnapResolvedKey{
		spec: GNAPClientKey{
			Proof: GNAPProofSpec{Method: proof},
			JWK:   canonicalJWK,
		},
		proof:  proof,
		pubKey: pubKey,
		jwk:    canonicalJWK,
		jkt:    jkt,
		keyID:  keyID,
	}, nil
}

func gnapParsePublicJWK(jwk map[string]any) (crypto.PublicKey, map[string]any, string, string, error) {
	// Reject private key material in client public JWK!
	if _, hasD := jwk["d"]; hasD {
		return nil, nil, "", "", fmt.Errorf("%w: client JWK must not contain private parameter 'd'", ErrGNAPKeyProofInvalid)
	}

	kty, _ := jwk["kty"].(string)
	crv, _ := jwk["crv"].(string)
	kid, _ := jwk["kid"].(string)

	switch kty {
	case "EC":
		if crv != "P-256" {
			return nil, nil, "", "", fmt.Errorf("%w: unsupported EC curve %q (expected P-256)", ErrGNAPKeyProofInvalid, crv)
		}
		xStr, _ := jwk["x"].(string)
		yStr, _ := jwk["y"].(string)
		xBytes, err := gnapDecodeStrictB64URL(xStr)
		if err != nil || len(xBytes) != 32 {
			return nil, nil, "", "", fmt.Errorf("%w: invalid EC P-256 'x' coordinate", ErrGNAPKeyProofInvalid)
		}
		yBytes, err := gnapDecodeStrictB64URL(yStr)
		if err != nil || len(yBytes) != 32 {
			return nil, nil, "", "", fmt.Errorf("%w: invalid EC P-256 'y' coordinate", ErrGNAPKeyProofInvalid)
		}
		uncompressed := make([]byte, 65)
		uncompressed[0] = 0x04
		copy(uncompressed[1:33], xBytes)
		copy(uncompressed[33:65], yBytes)
		if _, err := ecdh.P256().NewPublicKey(uncompressed); err != nil {
			return nil, nil, "", "", fmt.Errorf("%w: point not on P-256 curve: %v", ErrGNAPKeyProofInvalid, err)
		}
		pub := &ecdsa.PublicKey{
			Curve: elliptic.P256(),
			X:     new(big.Int).SetBytes(xBytes),
			Y:     new(big.Int).SetBytes(yBytes),
		}
		// RFC 7638 canonical thumbprint for EC: {"crv":"P-256","kty":"EC","x":"...","y":"..."}
		xNorm := base64.RawURLEncoding.EncodeToString(xBytes)
		yNorm := base64.RawURLEncoding.EncodeToString(yBytes)
		thumbJSON := fmt.Sprintf(`{"crv":"P-256","kty":"EC","x":%q,"y":%q}`, xNorm, yNorm)
		sum := sha256.Sum256([]byte(thumbJSON))
		jkt := base64.RawURLEncoding.EncodeToString(sum[:])

		normMap := map[string]any{
			"kty": "EC",
			"crv": "P-256",
			"x":   xNorm,
			"y":   yNorm,
		}
		if strings.TrimSpace(kid) != "" {
			normMap["kid"] = strings.TrimSpace(kid)
		} else {
			kid = jkt
		}
		return pub, normMap, jkt, kid, nil

	case "OKP":
		if crv != "Ed25519" {
			return nil, nil, "", "", fmt.Errorf("%w: unsupported OKP curve %q (expected Ed25519)", ErrGNAPKeyProofInvalid, crv)
		}
		xStr, _ := jwk["x"].(string)
		xBytes, err := gnapDecodeStrictB64URL(xStr)
		if err != nil || len(xBytes) != ed25519.PublicKeySize {
			return nil, nil, "", "", fmt.Errorf("%w: invalid Ed25519 'x' key bytes", ErrGNAPKeyProofInvalid)
		}
		pub := ed25519.PublicKey(bytes.Clone(xBytes))
		// RFC 8037 §A.3 canonical thumbprint for OKP: {"crv":"Ed25519","kty":"OKP","x":"..."}
		xNorm := base64.RawURLEncoding.EncodeToString(xBytes)
		thumbJSON := fmt.Sprintf(`{"crv":"Ed25519","kty":"OKP","x":%q}`, xNorm)
		sum := sha256.Sum256([]byte(thumbJSON))
		jkt := base64.RawURLEncoding.EncodeToString(sum[:])

		normMap := map[string]any{
			"kty": "OKP",
			"crv": "Ed25519",
			"x":   xNorm,
		}
		if strings.TrimSpace(kid) != "" {
			normMap["kid"] = strings.TrimSpace(kid)
		} else {
			kid = jkt
		}
		return pub, normMap, jkt, kid, nil

	default:
		return nil, nil, "", "", fmt.Errorf("%w: unsupported JWK kty %q (expected EC or OKP)", ErrGNAPKeyProofInvalid, kty)
	}
}

func (s *GNAPServer) verifyClientProof(
	r *http.Request,
	bodyBytes []byte,
	clientKey gnapResolvedKey,
	boundToken string,
	allowRotationTyp bool,
	now time.Time,
	baseURL string,
) error {
	switch clientKey.proof {
	case GNAPProofHTTPSig:
		return s.verifyHTTPSigProof(r, bodyBytes, clientKey, boundToken, now, baseURL)
	case GNAPProofDetachedJWS:
		return s.verifyDetachedJWSProof(r, bodyBytes, clientKey, boundToken, allowRotationTyp, now, baseURL)
	default:
		return fmt.Errorf("%w: unsupported proof method %q", ErrGNAPKeyProofInvalid, clientKey.proof)
	}
}

func (s *GNAPServer) verifyHTTPSigProof(
	r *http.Request,
	bodyBytes []byte,
	clientKey gnapResolvedKey,
	boundToken string,
	now time.Time,
	baseURL string,
) error {
	reqCopy := r.Clone(r.Context())
	reqCopy.Body = io.NopCloser(bytes.NewReader(bodyBytes))
	if reqCopy.Host == "" {
		if u, err := url.Parse(baseURL); err == nil && u.Host != "" {
			reqCopy.Host = u.Host
		}
	}

	reqComps := []string{"@method", "@target-uri"}
	if len(bodyBytes) > 0 {
		reqComps = append(reqComps, "content-digest")
	}
	if boundToken != "" {
		reqComps = append(reqComps, "authorization")
	}

	verified, err := VerifyHTTPRequestSignature(reqCopy, HTTPSignatureVerifyOptions{
		PublicKey:            clientKey.pubKey,
		AllowedAlgorithms:    []string{HTTPSigAlgECDSAP256SHA256, HTTPSigAlgEd25519},
		RequiredComponents:   reqComps,
		RequireContentDigest: len(bodyBytes) > 0,
		RequireNonce:         true,
		MaxBodyBytes:         s.cfg.MaxBodyBytes,
		MaxAge:               s.cfg.ProofMaxAge,
		ClockSkew:            s.cfg.ClockSkew,
		NonceCache:           s.nonceCache,
		Now:                  func() time.Time { return now },
	})
	if err != nil {
		return fmt.Errorf("%w: httpsig verification failed: %w", ErrGNAPKeyProofInvalid, err)
	}
	if strings.TrimSpace(verified.KeyID) != "" && clientKey.keyID != "" &&
		verified.KeyID != clientKey.keyID && verified.KeyID != clientKey.jkt {
		return fmt.Errorf("%w: httpsig keyid %q does not match bound client key", ErrGNAPKeyProofInvalid, verified.KeyID)
	}
	// Restore body on original request so callers remain unaffected
	r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
	return nil
}

type gnapDetachedJWSHeader struct {
	Typ     string         `json:"typ"`
	Alg     string         `json:"alg"`
	KID     string         `json:"kid,omitempty"`
	JWK     map[string]any `json:"jwk,omitempty"`
	HTM     string         `json:"htm"`
	URI     string         `json:"uri"`
	Created int64          `json:"created"`
	Nonce   string         `json:"nonce,omitempty"`
	JTI     string         `json:"jti,omitempty"`
	ATH     string         `json:"ath,omitempty"`
}

func (s *GNAPServer) verifyDetachedJWSProof(
	r *http.Request,
	bodyBytes []byte,
	clientKey gnapResolvedKey,
	boundToken string,
	allowRotationTyp bool,
	now time.Time,
	baseURL string,
) error {
	rawHdr := strings.TrimSpace(r.Header.Get("Detached-JWS"))
	if rawHdr == "" {
		return fmt.Errorf("%w: missing Detached-JWS header", ErrGNAPKeyProofInvalid)
	}
	parts := strings.Split(rawHdr, ".")
	if len(parts) != 3 {
		return fmt.Errorf("%w: Detached-JWS must contain 3 dot-separated segments", ErrGNAPKeyProofInvalid)
	}
	b64Protected := parts[0]
	b64Payload := parts[1]
	b64Sig := parts[2]
	if b64Protected == "" || b64Sig == "" {
		return fmt.Errorf("%w: empty protected header or signature in Detached-JWS", ErrGNAPKeyProofInvalid)
	}

	hdrBytes, err := gnapDecodeStrictB64URL(b64Protected)
	if err != nil {
		return fmt.Errorf("%w: invalid base64url in Detached-JWS header", ErrGNAPKeyProofInvalid)
	}
	sigBytes, err := gnapDecodeStrictB64URL(b64Sig)
	if err != nil {
		return fmt.Errorf("%w: invalid base64url in Detached-JWS signature", ErrGNAPKeyProofInvalid)
	}

	var hdr gnapDetachedJWSHeader
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return fmt.Errorf("%w: malformed JSON in Detached-JWS header", ErrGNAPKeyProofInvalid)
	}

	validTyp := hdr.Typ == GNAPBindingJWSType || (allowRotationTyp && hdr.Typ == GNAPBindingRotationJWSType)
	if !validTyp {
		return fmt.Errorf("%w: invalid Detached-JWS typ %q", ErrGNAPKeyProofInvalid, hdr.Typ)
	}

	// Enforce embedded JWK/kid consistency against the negotiated client key!
	if len(hdr.JWK) > 0 {
		_, _, embJKT, _, err := gnapParsePublicJWK(hdr.JWK)
		if err != nil || embJKT != clientKey.jkt {
			return fmt.Errorf("%w: Detached-JWS header JWK does not match bound client key", ErrGNAPKeyProofInvalid)
		}
	}
	if strings.TrimSpace(hdr.KID) != "" && clientKey.keyID != "" &&
		hdr.KID != clientKey.keyID && hdr.KID != clientKey.jkt {
		return fmt.Errorf("%w: Detached-JWS kid %q does not match bound client key", ErrGNAPKeyProofInvalid, hdr.KID)
	}

	// Verify HTTP method and target URI binding
	if !strings.EqualFold(strings.TrimSpace(hdr.HTM), r.Method) {
		return fmt.Errorf("%w: Detached-JWS htm %q != request method %q", ErrGNAPKeyProofInvalid, hdr.HTM, r.Method)
	}
	expectedURI := gnapFullRequestURI(r, baseURL)
	actualURI := gnapNormalizeTargetURI(hdr.URI)
	if actualURI != expectedURI {
		return fmt.Errorf("%w: Detached-JWS uri %q != target URI %q", ErrGNAPKeyProofInvalid, actualURI, expectedURI)
	}

	// Verify timestamp freshness (`created`)
	if hdr.Created <= 0 {
		return fmt.Errorf("%w: Detached-JWS missing positive 'created' timestamp", ErrGNAPKeyProofInvalid)
	}
	createdAt := time.Unix(hdr.Created, 0).UTC()
	if createdAt.After(now.Add(s.cfg.ClockSkew)) {
		return fmt.Errorf("%w: Detached-JWS created timestamp is in the future", ErrGNAPKeyProofInvalid)
	}
	if now.Sub(createdAt) > s.cfg.ProofMaxAge+s.cfg.ClockSkew {
		return fmt.Errorf("%w: Detached-JWS proof expired", ErrGNAPKeyProofInvalid)
	}

	// Verify nonce anti-replay
	nonceVal := strings.TrimSpace(hdr.Nonce)
	if nonceVal == "" {
		nonceVal = strings.TrimSpace(hdr.JTI)
	}
	if len(nonceVal) < 8 {
		return fmt.Errorf("%w: Detached-JWS requires nonce >= 8 chars", ErrGNAPKeyProofInvalid)
	}

	// Verify `ath` token binding when `Authorization: GNAP <token>` is present
	if boundToken != "" {
		expectedATH := ComputeGNAPAccessTokenHash(boundToken)
		if subtle.ConstantTimeCompare([]byte(expectedATH), []byte(strings.TrimSpace(hdr.ATH))) != 1 {
			return fmt.Errorf("%w: Detached-JWS ath mismatch for bound GNAP token", ErrGNAPKeyProofInvalid)
		}
	} else if strings.TrimSpace(hdr.ATH) != "" {
		return fmt.Errorf("%w: unexpected ath in unbound GNAP request", ErrGNAPKeyProofInvalid)
	}

	// Reconstruct detached JWS payload per RFC 9635 §7.3.3:
	// base64url(sha256(HTTP body)) when body is non-empty, or "" when body is empty.
	var expectedPayloadB64 string
	if len(bodyBytes) > 0 {
		bodyHash := sha256.Sum256(bodyBytes)
		expectedPayloadB64 = base64.RawURLEncoding.EncodeToString(bodyHash[:])
	}
	if b64Payload != "" && b64Payload != expectedPayloadB64 {
		return fmt.Errorf("%w: Detached-JWS payload digest mismatch", ErrGNAPKeyProofInvalid)
	}

	signingInput := b64Protected + "." + expectedPayloadB64
	if err := gnapVerifyJWSSignature(hdr.Alg, clientKey.pubKey, []byte(signingInput), sigBytes); err != nil {
		return err
	}

	// Record nonce only AFTER cryptographic verification succeeds (prevents unauthenticated cache pollution)
	if err := s.nonceCache.CheckAndRecord("jwsd:"+clientKey.jkt, nonceVal, now.Add(s.cfg.ProofMaxAge+s.cfg.ClockSkew), now); err != nil {
		return fmt.Errorf("%w: Detached-JWS replay detected: %w", ErrGNAPKeyProofInvalid, err)
	}
	return nil
}

func gnapVerifyJWSSignature(alg string, pub crypto.PublicKey, signingInput, sigBytes []byte) error {
	switch alg {
	case "ES256":
		ecPub, ok := pub.(*ecdsa.PublicKey)
		if !ok || ecPub.Curve != elliptic.P256() {
			return fmt.Errorf("%w: ES256 requires P-256 public key", ErrGNAPKeyProofInvalid)
		}
		if len(sigBytes) != 64 {
			return fmt.Errorf("%w: ES256 signature must be 64-byte IEEE P1363 (r||s)", ErrGNAPKeyProofInvalid)
		}
		rInt := new(big.Int).SetBytes(sigBytes[:32])
		sInt := new(big.Int).SetBytes(sigBytes[32:64])
		digest := sha256.Sum256(signingInput)
		if !ecdsa.Verify(ecPub, digest[:], rInt, sInt) {
			return fmt.Errorf("%w: ES256 signature verification failed", ErrGNAPKeyProofInvalid)
		}
		return nil

	case "EdDSA":
		edPub, ok := pub.(ed25519.PublicKey)
		if !ok || len(edPub) != ed25519.PublicKeySize {
			return fmt.Errorf("%w: EdDSA requires Ed25519 public key", ErrGNAPKeyProofInvalid)
		}
		if len(sigBytes) != ed25519.SignatureSize || !ed25519.Verify(edPub, signingInput, sigBytes) {
			return fmt.Errorf("%w: EdDSA signature verification failed", ErrGNAPKeyProofInvalid)
		}
		return nil

	default:
		return fmt.Errorf("%w: unsupported JWS algorithm %q (expected ES256 or EdDSA)", ErrGNAPKeyProofInvalid, alg)
	}
}

// ComputeGNAPAccessTokenHash computes the RFC 9635 `ath` SHA-256 base64url digest of an access/continue token.
func ComputeGNAPAccessTokenHash(tokenValue string) string {
	sum := sha256.Sum256([]byte(tokenValue))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// GNAPDetachedJWSOptions configures CreateGNAPDetachedJWS for Go GNAP clients.
type GNAPDetachedJWSOptions struct {
	PrivateKey  crypto.Signer // *ecdsa.PrivateKey (P-256) or ed25519.PrivateKey
	KID         string
	JWK         map[string]any
	Typ         string // defaults to "gnap-binding+jws"
	Method      string
	URI         string
	Body        []byte
	AccessToken string
	Nonce       string
	Created     time.Time
}

// CreateGNAPDetachedJWS builds an RFC 9635 §7.3.3 `Detached-JWS` (`<b64Header>..<b64Signature>`)
// over `ES256` (`*ecdsa.PrivateKey` P-256) or `EdDSA` (`ed25519.PrivateKey`).
func CreateGNAPDetachedJWS(opts GNAPDetachedJWSOptions) (string, error) {
	if opts.PrivateKey == nil {
		return "", fmt.Errorf("%w: nil signing key", ErrGNAPKeyProofInvalid)
	}
	var alg string
	switch k := opts.PrivateKey.(type) {
	case *ecdsa.PrivateKey:
		if k.Curve != elliptic.P256() {
			return "", fmt.Errorf("%w: ECDSA key must use P-256", ErrGNAPKeyProofInvalid)
		}
		alg = "ES256"
	case ed25519.PrivateKey:
		if len(k) != ed25519.PrivateKeySize {
			return "", fmt.Errorf("%w: invalid Ed25519 private key length", ErrGNAPKeyProofInvalid)
		}
		alg = "EdDSA"
	default:
		return "", fmt.Errorf("%w: unsupported signer %T", ErrGNAPKeyProofInvalid, opts.PrivateKey)
	}

	typ := strings.TrimSpace(opts.Typ)
	if typ == "" {
		typ = GNAPBindingJWSType
	}
	nonce := strings.TrimSpace(opts.Nonce)
	if nonce == "" {
		var err error
		nonce, err = randomBase64URL(16)
		if err != nil {
			return "", err
		}
	}
	created := opts.Created
	if created.IsZero() {
		created = time.Now().UTC()
	}

	hdr := gnapDetachedJWSHeader{
		Typ:     typ,
		Alg:     alg,
		KID:     strings.TrimSpace(opts.KID),
		JWK:     opts.JWK,
		HTM:     strings.ToUpper(strings.TrimSpace(opts.Method)),
		URI:     gnapNormalizeTargetURI(opts.URI),
		Created: created.UTC().Unix(),
		Nonce:   nonce,
	}
	if strings.TrimSpace(opts.AccessToken) != "" {
		hdr.ATH = ComputeGNAPAccessTokenHash(strings.TrimSpace(opts.AccessToken))
	}

	hdrJSON, err := json.Marshal(hdr)
	if err != nil {
		return "", err
	}
	b64Protected := base64.RawURLEncoding.EncodeToString(hdrJSON)

	var b64Payload string
	if len(opts.Body) > 0 {
		bodySum := sha256.Sum256(opts.Body)
		b64Payload = base64.RawURLEncoding.EncodeToString(bodySum[:])
	}

	signingInput := []byte(b64Protected + "." + b64Payload)
	sigBytes, err := gnapSignJWSInput(opts.PrivateKey, alg, signingInput)
	if err != nil {
		return "", err
	}
	return b64Protected + ".." + base64.RawURLEncoding.EncodeToString(sigBytes), nil
}

// SignGNAPRequestHTTPSig attaches an RFC 9635 §7.3.1 / RFC 9421 HTTP Message Signature (plus `Authorization: GNAP <token>`
// when accessToken is non-empty and `Content-Digest` when body is non-empty) to r.
func SignGNAPRequestHTTPSig(r *http.Request, privKey any, keyID string, accessToken string, now time.Time) error {
	if r == nil {
		return ErrInvalidGNAPRequest
	}
	comps := []string{"@method", "@target-uri"}
	if strings.TrimSpace(accessToken) != "" {
		r.Header.Set("Authorization", "GNAP "+strings.TrimSpace(accessToken))
		comps = append(comps, "authorization")
	}
	hasBody := r.Body != nil && r.Body != http.NoBody
	if hasBody {
		comps = append(comps, "content-digest")
	}
	var nowFn func() time.Time
	if !now.IsZero() {
		nowFn = func() time.Time { return now.UTC() }
	}
	return SignHTTPRequest(r, HTTPSignatureSignOptions{
		PrivateKey:           privKey,
		KeyID:                keyID,
		Components:           comps,
		IncludeContentDigest: hasBody,
		GenerateNonce:        true,
		Now:                  nowFn,
	})
}

// PublicJWKFromPublicKey exports an `*ecdsa.PublicKey` (P-256) or `ed25519.PublicKey` as a public JWK map and RFC 7638 `jkt`.
func PublicJWKFromPublicKey(pub crypto.PublicKey, kid string) (map[string]any, string, error) {
	switch k := pub.(type) {
	case *ecdsa.PublicKey:
		if k.Curve != elliptic.P256() {
			return nil, "", fmt.Errorf("%w: unsupported EC curve", ErrGNAPKeyProofInvalid)
		}
		xBytes := make([]byte, 32)
		yBytes := make([]byte, 32)
		k.X.FillBytes(xBytes)
		k.Y.FillBytes(yBytes)
		m := map[string]any{
			"kty": "EC",
			"crv": "P-256",
			"x":   base64.RawURLEncoding.EncodeToString(xBytes),
			"y":   base64.RawURLEncoding.EncodeToString(yBytes),
		}
		if strings.TrimSpace(kid) != "" {
			m["kid"] = strings.TrimSpace(kid)
		}
		_, norm, jkt, _, err := gnapParsePublicJWK(m)
		return norm, jkt, err
	case ed25519.PublicKey:
		if len(k) != ed25519.PublicKeySize {
			return nil, "", fmt.Errorf("%w: invalid Ed25519 public key length", ErrGNAPKeyProofInvalid)
		}
		m := map[string]any{
			"kty": "OKP",
			"crv": "Ed25519",
			"x":   base64.RawURLEncoding.EncodeToString(k),
		}
		if strings.TrimSpace(kid) != "" {
			m["kid"] = strings.TrimSpace(kid)
		}
		_, norm, jkt, _, err := gnapParsePublicJWK(m)
		return norm, jkt, err
	default:
		return nil, "", fmt.Errorf("%w: unsupported public key %T", ErrGNAPKeyProofInvalid, pub)
	}
}

func gnapSignJWSInput(signer crypto.Signer, alg string, signingInput []byte) ([]byte, error) {
	switch alg {
	case "ES256":
		ecPriv, ok := signer.(*ecdsa.PrivateKey)
		if !ok {
			return nil, ErrGNAPKeyProofInvalid
		}
		digest := sha256.Sum256(signingInput)
		rInt, sInt, err := ecdsa.Sign(rand.Reader, ecPriv, digest[:])
		if err != nil {
			return nil, err
		}
		sig := make([]byte, 64)
		rInt.FillBytes(sig[:32])
		sInt.FillBytes(sig[32:64])
		return sig, nil
	case "EdDSA":
		edPriv, ok := signer.(ed25519.PrivateKey)
		if !ok {
			return nil, ErrGNAPKeyProofInvalid
		}
		return ed25519.Sign(edPriv, signingInput), nil
	default:
		return nil, ErrGNAPKeyProofInvalid
	}
}

func gnapExtractAuthToken(r *http.Request) (string, error) {
	raw := strings.TrimSpace(r.Header.Get("Authorization"))
	if raw == "" {
		return "", fmt.Errorf("%w: missing Authorization: GNAP <token> header", ErrInvalidToken)
	}
	const prefix = "GNAP "
	if len(raw) <= len(prefix) || !strings.EqualFold(raw[:len(prefix)], prefix) {
		return "", fmt.Errorf("%w: Authorization header must use GNAP scheme", ErrInvalidToken)
	}
	tok := strings.TrimSpace(raw[len(prefix):])
	if tok == "" || strings.ContainsAny(tok, " \t\r\n") {
		return "", fmt.Errorf("%w: malformed GNAP token value", ErrInvalidToken)
	}
	return tok, nil
}

func gnapReadBoundedBody(r *http.Request, maxBytes int64) ([]byte, error) {
	if r == nil || r.Body == nil || r.Body == http.NoBody {
		return nil, nil
	}
	orig := r.Body
	limited := io.LimitReader(orig, maxBytes+1)
	raw, err := io.ReadAll(limited)
	_ = orig.Close()
	r.Body = io.NopCloser(bytes.NewReader(raw))
	r.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(raw)), nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w: failed reading body: %v", ErrInvalidGNAPRequest, err)
	}
	if int64(len(raw)) > maxBytes {
		return nil, fmt.Errorf("%w: request body exceeds %d bytes", ErrInvalidGNAPRequest, maxBytes)
	}
	return raw, nil
}

func gnapGenerateUserCode() (string, error) {
	const alphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ" // unambiguous 32-char Crockford-like alphabet
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	var out [9]byte
	for i := 0; i < 4; i++ {
		out[i] = alphabet[raw[i]&31]
	}
	out[4] = '-'
	for i := 0; i < 4; i++ {
		out[5+i] = alphabet[raw[4+i]&31]
	}
	return string(out[:]), nil
}

func gnapDecodeStrictB64URL(s string) ([]byte, error) {
	if s == "" || strings.ContainsAny(s, "=+ \t\r\n") {
		return nil, errors.New("invalid base64url")
	}
	return base64.RawURLEncoding.DecodeString(s)
}

func gnapCloneMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return nil
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

func gnapWriteJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func gnapWriteJSONError(w http.ResponseWriter, status int, code, description string) {
	gnapWriteJSON(w, status, map[string]any{
		"error":             code,
		"error_description": description,
	})
}

// ============================================================================
// 2. NIST FIPS 203 Post-Quantum Hybrid Key Encapsulation (X25519MLKEM768)
//    Envelopes & Quantum-Resistant Confidential Tokens
// ============================================================================

const (
	// PQHybridSuiteX25519MLKEM768 identifies the NIST FIPS 203 ML-KEM-768 + X25519 + HKDF-SHA256 + AES-256-GCM suite.
	PQHybridSuiteX25519MLKEM768 = "X25519MLKEM768-AES256GCM-v1"
	// PQHybridHKDFDomainInfo is the domain-separation string passed to HKDF-SHA256.
	PQHybridHKDFDomainInfo = "RawGo-X25519MLKEM768-AES256GCM-v1"

	pqHybridCompactPrefix       = "pqh1"
	pqHybridX25519KeySize       = 32
	pqHybridMLKEM768SeedSize    = 64
	pqHybridMLKEM768EncapSize   = 1184 // mlkem.EncapsulationKeySize768
	pqHybridMLKEM768CipherSize  = 1088 // mlkem.CiphertextSize768
	pqHybridAESGCMKeySize       = 32
	pqHybridAESGCMNonceSize     = 12
	pqHybridAESGCMTagSize       = 16
	pqHybridInnerJWSTyp         = "pq-gnap-at+jwt"
)

// X25519MLKEM768PublicKey holds a recipient's NIST FIPS 203 ML-KEM-768 encapsulation key (1184 bytes)
// and classical X25519 public key (32 bytes).
type X25519MLKEM768PublicKey struct {
	KID                   string `json:"kid"`
	MLKEMEncapsulationKey []byte `json:"mlkem768_ek"`
	X25519PublicKey       []byte `json:"x25519_pk"`
}

// Clone returns a deep copy of the hybrid public key.
func (pk *X25519MLKEM768PublicKey) Clone() *X25519MLKEM768PublicKey {
	if pk == nil {
		return nil
	}
	return &X25519MLKEM768PublicKey{
		KID:                   pk.KID,
		MLKEMEncapsulationKey: bytes.Clone(pk.MLKEMEncapsulationKey),
		X25519PublicKey:       bytes.Clone(pk.X25519PublicKey),
	}
}

// Bytes returns the 1216-byte raw concatenation `mlkem768_ek (1184B) || x25519_pk (32B)`.
func (pk *X25519MLKEM768PublicKey) Bytes() ([]byte, error) {
	if pk == nil || len(pk.MLKEMEncapsulationKey) != pqHybridMLKEM768EncapSize || len(pk.X25519PublicKey) != pqHybridX25519KeySize {
		return nil, ErrInvalidPQHybridKey
	}
	out := make([]byte, pqHybridMLKEM768EncapSize+pqHybridX25519KeySize)
	copy(out[:pqHybridMLKEM768EncapSize], pk.MLKEMEncapsulationKey)
	copy(out[pqHybridMLKEM768EncapSize:], pk.X25519PublicKey)
	return out, nil
}

// ParseX25519MLKEM768PublicKey parses and validates a 1216-byte `mlkem768_ek || x25519_pk` hybrid public key.
func ParseX25519MLKEM768PublicKey(raw []byte, kid string) (*X25519MLKEM768PublicKey, error) {
	if len(raw) != pqHybridMLKEM768EncapSize+pqHybridX25519KeySize {
		return nil, fmt.Errorf("%w: expected %d public key bytes, got %d",
			ErrInvalidPQHybridKey, pqHybridMLKEM768EncapSize+pqHybridX25519KeySize, len(raw))
	}
	ekBytes := bytes.Clone(raw[:pqHybridMLKEM768EncapSize])
	xPubBytes := bytes.Clone(raw[pqHybridMLKEM768EncapSize:])
	if _, err := mlkem.NewEncapsulationKey768(ekBytes); err != nil {
		return nil, fmt.Errorf("%w: invalid ML-KEM-768 encapsulation key: %v", ErrInvalidPQHybridKey, err)
	}
	if _, err := ecdh.X25519().NewPublicKey(xPubBytes); err != nil {
		return nil, fmt.Errorf("%w: invalid X25519 public key: %v", ErrInvalidPQHybridKey, err)
	}
	resolvedKID := strings.TrimSpace(kid)
	if resolvedKID == "" {
		resolvedKID = pqHybridComputeKID(ekBytes, xPubBytes)
	}
	return &X25519MLKEM768PublicKey{
		KID:                   resolvedKID,
		MLKEMEncapsulationKey: ekBytes,
		X25519PublicKey:       xPubBytes,
	}, nil
}

// X25519MLKEM768PrivateKey holds a recipient's NIST FIPS 203 ML-KEM-768 decapsulation key and X25519 private key.
// String() and GoString() are redacted to prevent accidental key leakage in logs.
type X25519MLKEM768PrivateKey struct {
	kid        string
	mlkemDK    *mlkem.DecapsulationKey768
	x25519Priv *ecdh.PrivateKey
	pub        *X25519MLKEM768PublicKey
}

// String redacts secret key material.
func (sk *X25519MLKEM768PrivateKey) String() string {
	if sk == nil {
		return "<nil>"
	}
	return fmt.Sprintf("X25519MLKEM768PrivateKey{KID:%q, [REDACTED]}", sk.kid)
}

// GoString redacts secret key material.
func (sk *X25519MLKEM768PrivateKey) GoString() string { return sk.String() }

// KID returns the key identifier associated with this hybrid key pair.
func (sk *X25519MLKEM768PrivateKey) KID() string {
	if sk == nil {
		return ""
	}
	return sk.kid
}

// PublicKey returns a cloned copy of the corresponding X25519MLKEM768PublicKey.
func (sk *X25519MLKEM768PrivateKey) PublicKey() *X25519MLKEM768PublicKey {
	if sk == nil || sk.pub == nil {
		return nil
	}
	return sk.pub.Clone()
}

// Bytes exports the 96-byte private seed `mlkem768_seed (64B) || x25519_priv (32B)`.
func (sk *X25519MLKEM768PrivateKey) Bytes() ([]byte, error) {
	if sk == nil || sk.mlkemDK == nil || sk.x25519Priv == nil {
		return nil, ErrInvalidPQHybridKey
	}
	out := make([]byte, pqHybridMLKEM768SeedSize+pqHybridX25519KeySize)
	copy(out[:pqHybridMLKEM768SeedSize], sk.mlkemDK.Bytes())
	copy(out[pqHybridMLKEM768SeedSize:], sk.x25519Priv.Bytes())
	return out, nil
}

// ParseX25519MLKEM768PrivateKey reconstructs an X25519MLKEM768PrivateKey from its 96-byte seed (`d||z || x25519_priv`).
func ParseX25519MLKEM768PrivateKey(seed []byte, kid string) (*X25519MLKEM768PrivateKey, error) {
	if len(seed) != pqHybridMLKEM768SeedSize+pqHybridX25519KeySize {
		return nil, fmt.Errorf("%w: expected %d private seed bytes, got %d",
			ErrInvalidPQHybridKey, pqHybridMLKEM768SeedSize+pqHybridX25519KeySize, len(seed))
	}
	dk, err := mlkem.NewDecapsulationKey768(seed[:pqHybridMLKEM768SeedSize])
	if err != nil {
		return nil, fmt.Errorf("%w: invalid ML-KEM-768 seed: %v", ErrInvalidPQHybridKey, err)
	}
	xPriv, err := ecdh.X25519().NewPrivateKey(seed[pqHybridMLKEM768SeedSize:])
	if err != nil {
		return nil, fmt.Errorf("%w: invalid X25519 private key: %v", ErrInvalidPQHybridKey, err)
	}
	ekBytes := dk.EncapsulationKey().Bytes()
	xPubBytes := xPriv.PublicKey().Bytes()
	resolvedKID := strings.TrimSpace(kid)
	if resolvedKID == "" {
		resolvedKID = pqHybridComputeKID(ekBytes, xPubBytes)
	}
	pub := &X25519MLKEM768PublicKey{
		KID:                   resolvedKID,
		MLKEMEncapsulationKey: ekBytes,
		X25519PublicKey:       xPubBytes,
	}
	return &X25519MLKEM768PrivateKey{
		kid:        resolvedKID,
		mlkemDK:    dk,
		x25519Priv: xPriv,
		pub:        pub,
	}, nil
}

func pqHybridComputeKID(ekMLKEM, pkX25519 []byte) string {
	h := sha256.New()
	h.Write([]byte("rawgo-pqhybrid-kid-v1:"))
	h.Write(ekMLKEM)
	h.Write(pkX25519)
	sum := h.Sum(nil)
	return "pqk_" + base64.RawURLEncoding.EncodeToString(sum[:12])
}

// GenerateX25519MLKEM768KeyPair generates a fresh NIST FIPS 203 ML-KEM-768 + X25519 hybrid key pair
// using Go 1.27 stdlib `crypto/mlkem` and `crypto/ecdh`.
func GenerateX25519MLKEM768KeyPair() (*X25519MLKEM768PublicKey, *X25519MLKEM768PrivateKey, error) {
	dk, err := mlkem.GenerateKey768()
	if err != nil {
		return nil, nil, fmt.Errorf("auth: mlkem.GenerateKey768 failed: %w", err)
	}
	xPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, fmt.Errorf("auth: X25519 key generation failed: %w", err)
	}
	ekBytes := dk.EncapsulationKey().Bytes()
	xPubBytes := xPriv.PublicKey().Bytes()
	kid := pqHybridComputeKID(ekBytes, xPubBytes)

	pub := &X25519MLKEM768PublicKey{
		KID:                   kid,
		MLKEMEncapsulationKey: ekBytes,
		X25519PublicKey:       xPubBytes,
	}
	priv := &X25519MLKEM768PrivateKey{
		kid:        kid,
		mlkemDK:    dk,
		x25519Priv: xPriv,
		pub:        pub,
	}
	return pub.Clone(), priv, nil
}

// HybridPQEnvelope contains the encapsulated ML-KEM-768 ciphertext (1088 bytes), ephemeral X25519 share (32 bytes),
// 96-bit AES-256-GCM nonce, and authenticated ciphertext + 128-bit GCM tag.
type HybridPQEnvelope struct {
	Suite              string `json:"suite"`
	KID                string `json:"kid,omitempty"`
	MLKEMCiphertext    []byte `json:"mlkem768_ct"`
	X25519EphemeralPub []byte `json:"x25519_ek"`
	Nonce              []byte `json:"nonce"`
	Ciphertext         []byte `json:"ciphertext"`
}

// Clone returns a deep copy of env so test mutation of slices never aliases internal buffers.
func (e *HybridPQEnvelope) Clone() *HybridPQEnvelope {
	if e == nil {
		return nil
	}
	return &HybridPQEnvelope{
		Suite:              e.Suite,
		KID:                e.KID,
		MLKEMCiphertext:    bytes.Clone(e.MLKEMCiphertext),
		X25519EphemeralPub: bytes.Clone(e.X25519EphemeralPub),
		Nonce:              bytes.Clone(e.Nonce),
		Ciphertext:         bytes.Clone(e.Ciphertext),
	}
}

// EncodeCompact serializes a HybridPQEnvelope into compact URL-safe token notation:
// `pqh1.<b64(kid)>.<b64(x25519_ek)>.<b64(mlkem768_ct)>.<b64(nonce)>.<b64(ciphertext)>`.
func (e *HybridPQEnvelope) EncodeCompact() (string, error) {
	if e == nil || e.Suite != PQHybridSuiteX25519MLKEM768 ||
		len(e.MLKEMCiphertext) != pqHybridMLKEM768CipherSize ||
		len(e.X25519EphemeralPub) != pqHybridX25519KeySize ||
		len(e.Nonce) != pqHybridAESGCMNonceSize ||
		len(e.Ciphertext) < pqHybridAESGCMTagSize {
		return "", ErrInvalidPQHybridEnvelope
	}
	return strings.Join([]string{
		pqHybridCompactPrefix,
		base64.RawURLEncoding.EncodeToString([]byte(e.KID)),
		base64.RawURLEncoding.EncodeToString(e.X25519EphemeralPub),
		base64.RawURLEncoding.EncodeToString(e.MLKEMCiphertext),
		base64.RawURLEncoding.EncodeToString(e.Nonce),
		base64.RawURLEncoding.EncodeToString(e.Ciphertext),
	}, "."), nil
}

// DecodeHybridPQEnvelopeCompact parses a compact `pqh1...` string into a validated HybridPQEnvelope structure.
func DecodeHybridPQEnvelopeCompact(compact string) (*HybridPQEnvelope, error) {
	parts := strings.Split(strings.TrimSpace(compact), ".")
	if len(parts) != 6 || parts[0] != pqHybridCompactPrefix {
		return nil, fmt.Errorf("%w: malformed pqh1 compact envelope format", ErrInvalidPQHybridEnvelope)
	}
	var kidBytes []byte
	if parts[1] != "" {
		var err error
		kidBytes, err = gnapDecodeStrictB64URL(parts[1])
		if err != nil {
			return nil, fmt.Errorf("%w: invalid kid encoding", ErrInvalidPQHybridEnvelope)
		}
	}
	ekX25519, err := gnapDecodeStrictB64URL(parts[2])
	if err != nil || len(ekX25519) != pqHybridX25519KeySize {
		return nil, fmt.Errorf("%w: invalid X25519 ephemeral share", ErrInvalidPQHybridEnvelope)
	}
	ctMLKEM, err := gnapDecodeStrictB64URL(parts[3])
	if err != nil || len(ctMLKEM) != pqHybridMLKEM768CipherSize {
		return nil, fmt.Errorf("%w: invalid ML-KEM-768 ciphertext size", ErrInvalidPQHybridEnvelope)
	}
	nonce, err := gnapDecodeStrictB64URL(parts[4])
	if err != nil || len(nonce) != pqHybridAESGCMNonceSize {
		return nil, fmt.Errorf("%w: invalid AES-256-GCM nonce", ErrInvalidPQHybridEnvelope)
	}
	ct, err := gnapDecodeStrictB64URL(parts[5])
	if err != nil || len(ct) < pqHybridAESGCMTagSize {
		return nil, fmt.Errorf("%w: invalid AES-256-GCM ciphertext", ErrInvalidPQHybridEnvelope)
	}
	return &HybridPQEnvelope{
		Suite:              PQHybridSuiteX25519MLKEM768,
		KID:                string(kidBytes),
		MLKEMCiphertext:    ctMLKEM,
		X25519EphemeralPub: ekX25519,
		Nonce:              nonce,
		Ciphertext:         ct,
	}, nil
}

func deriveX25519MLKEM768Key(ssMLKEM, ssX25519, ekX25519, pkX25519, ekMLKEM []byte) ([]byte, error) {
	if len(ssMLKEM) != mlkem.SharedKeySize ||
		len(ssX25519) != pqHybridX25519KeySize ||
		len(ekX25519) != pqHybridX25519KeySize ||
		len(pkX25519) != pqHybridX25519KeySize ||
		len(ekMLKEM) != pqHybridMLKEM768EncapSize {
		return nil, ErrInvalidPQHybridKey
	}
	if isAllZeroBytes(ssX25519) {
		return nil, ErrInvalidPQHybridEnvelope
	}

	ekMLKEMHash := sha256.Sum256(ekMLKEM)
	// Exact hybrid combiner input: ss_mlkem || ss_x25519 || ek_x25519 || pk_x25519 || sha256(ek_mlkem)
	ikm := make([]byte, 0, mlkem.SharedKeySize+pqHybridX25519KeySize*3+sha256.Size)
	ikm = append(ikm, ssMLKEM...)
	ikm = append(ikm, ssX25519...)
	ikm = append(ikm, ekX25519...)
	ikm = append(ikm, pkX25519...)
	ikm = append(ikm, ekMLKEMHash[:]...)
	defer clear(ikm)

	return hkdf.Key(sha256.New, ikm, nil, PQHybridHKDFDomainInfo, pqHybridAESGCMKeySize)
}

func buildPQHybridGCMAAD(kid string, ekX25519, ctMLKEM, callerAAD []byte) []byte {
	// Bind suite, kid, ephemeral X25519 public share, ML-KEM-768 ciphertext, and caller AAD into AES-256-GCM AAD.
	buf := make([]byte, 0, len(PQHybridHKDFDomainInfo)+2+len(kid)+len(ekX25519)+len(ctMLKEM)+8+len(callerAAD))
	buf = append(buf, PQHybridHKDFDomainInfo...)
	var kidLen [2]byte
	binary.BigEndian.PutUint16(kidLen[:], uint16(len(kid)))
	buf = append(buf, kidLen[:]...)
	buf = append(buf, kid...)
	buf = append(buf, ekX25519...)
	buf = append(buf, ctMLKEM...)
	var aadLen [8]byte
	binary.BigEndian.PutUint64(aadLen[:], uint64(len(callerAAD)))
	buf = append(buf, aadLen[:]...)
	buf = append(buf, callerAAD...)
	return buf
}

// SealHybridPQEnvelope encapsulates a hybrid post-quantum + classical secret to recipientPub using
// NIST FIPS 203 ML-KEM-768 (`crypto/mlkem`), ephemeral X25519 (`crypto/ecdh`), HKDF-SHA256
// (`ss_mlkem || ss_x25519 || ek_x25519 || pk_x25519 || sha256(ek_mlkem)` domain-separated by
// `"RawGo-X25519MLKEM768-AES256GCM-v1"`), and encrypts plaintext under AES-256-GCM.
func SealHybridPQEnvelope(recipientPub *X25519MLKEM768PublicKey, plaintext, aad []byte) (*HybridPQEnvelope, error) {
	if recipientPub == nil ||
		len(recipientPub.MLKEMEncapsulationKey) != pqHybridMLKEM768EncapSize ||
		len(recipientPub.X25519PublicKey) != pqHybridX25519KeySize {
		return nil, ErrInvalidPQHybridKey
	}

	mlkemEK, err := mlkem.NewEncapsulationKey768(recipientPub.MLKEMEncapsulationKey)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidPQHybridKey, err)
	}
	xRecipientPub, err := ecdh.X25519().NewPublicKey(recipientPub.X25519PublicKey)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidPQHybridKey, err)
	}

	ssMLKEM, ctMLKEM := mlkemEK.Encapsulate()
	defer clear(ssMLKEM)

	ephXPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("auth: ephemeral X25519 keygen failed: %w", err)
	}
	ekX25519 := ephXPriv.PublicKey().Bytes()
	ssX25519, err := ephXPriv.ECDH(xRecipientPub)
	if err != nil {
		return nil, fmt.Errorf("%w: X25519 ECDH failed: %v", ErrInvalidPQHybridKey, err)
	}
	defer clear(ssX25519)

	aesKey, err := deriveX25519MLKEM768Key(ssMLKEM, ssX25519, ekX25519, recipientPub.X25519PublicKey, recipientPub.MLKEMEncapsulationKey)
	if err != nil {
		return nil, err
	}
	defer clear(aesKey)

	block, err := aes.NewCipher(aesKey)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	nonce := make([]byte, pqHybridAESGCMNonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}

	gcmAAD := buildPQHybridGCMAAD(recipientPub.KID, ekX25519, ctMLKEM, aad)
	ciphertext := gcm.Seal(nil, nonce, plaintext, gcmAAD)

	return &HybridPQEnvelope{
		Suite:              PQHybridSuiteX25519MLKEM768,
		KID:                recipientPub.KID,
		MLKEMCiphertext:    ctMLKEM,
		X25519EphemeralPub: ekX25519,
		Nonce:              nonce,
		Ciphertext:         ciphertext,
	}, nil
}

// OpenHybridPQEnvelope decapsulates env using recipientPriv and authenticates/decrypts the payload under AES-256-GCM.
// Any bit-flip in the ML-KEM-768 ciphertext, ephemeral X25519 public share, KID, AAD, nonce, ciphertext, or GCM tag
// deterministically fails with ErrInvalidPQHybridEnvelope.
func OpenHybridPQEnvelope(recipientPriv *X25519MLKEM768PrivateKey, env *HybridPQEnvelope, aad []byte) ([]byte, error) {
	if recipientPriv == nil || recipientPriv.mlkemDK == nil || recipientPriv.x25519Priv == nil || recipientPriv.pub == nil {
		return nil, ErrInvalidPQHybridKey
	}
	if env == nil ||
		env.Suite != PQHybridSuiteX25519MLKEM768 ||
		len(env.MLKEMCiphertext) != pqHybridMLKEM768CipherSize ||
		len(env.X25519EphemeralPub) != pqHybridX25519KeySize ||
		len(env.Nonce) != pqHybridAESGCMNonceSize ||
		len(env.Ciphertext) < pqHybridAESGCMTagSize {
		return nil, ErrInvalidPQHybridEnvelope
	}
	if env.KID != "" && recipientPriv.kid != "" && env.KID != recipientPriv.kid {
		return nil, fmt.Errorf("%w: envelope kid %q != recipient key kid %q", ErrInvalidPQHybridEnvelope, env.KID, recipientPriv.kid)
	}

	ssMLKEM, err := recipientPriv.mlkemDK.Decapsulate(env.MLKEMCiphertext)
	if err != nil {
		return nil, fmt.Errorf("%w: ML-KEM-768 decapsulation failed: %v", ErrInvalidPQHybridEnvelope, err)
	}
	defer clear(ssMLKEM)

	ephPub, err := ecdh.X25519().NewPublicKey(env.X25519EphemeralPub)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid X25519 ephemeral share: %v", ErrInvalidPQHybridEnvelope, err)
	}
	ssX25519, err := recipientPriv.x25519Priv.ECDH(ephPub)
	if err != nil {
		return nil, fmt.Errorf("%w: X25519 ECDH failed: %v", ErrInvalidPQHybridEnvelope, err)
	}
	defer clear(ssX25519)

	aesKey, err := deriveX25519MLKEM768Key(
		ssMLKEM,
		ssX25519,
		env.X25519EphemeralPub,
		recipientPriv.pub.X25519PublicKey,
		recipientPriv.pub.MLKEMEncapsulationKey,
	)
	if err != nil {
		return nil, err
	}
	defer clear(aesKey)

	block, err := aes.NewCipher(aesKey)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	gcmAAD := buildPQHybridGCMAAD(env.KID, env.X25519EphemeralPub, env.MLKEMCiphertext, aad)
	plaintext, err := gcm.Open(nil, env.Nonce, env.Ciphertext, gcmAAD)
	if err != nil {
		return nil, fmt.Errorf("%w: AES-256-GCM authentication failed", ErrInvalidPQHybridEnvelope)
	}
	return plaintext, nil
}

// PQHybridTokenIssueOptions configures IssuePQHybridConfidentialToken, signing JWT/GNAP claims
// with ES256 or EdDSA and sealing the signed JWS inside an X25519MLKEM768 post-quantum hybrid envelope.
type PQHybridTokenIssueOptions struct {
	Issuer        string
	Subject       string
	Audience      string
	TokenID       string
	IssuedAt      time.Time
	NotBefore     time.Time
	ExpiresAt     time.Time
	TTL           time.Duration
	Access        []AccessRight
	ClientKeyJKT  string
	ExtraClaims   map[string]any
	Signer        crypto.Signer // *ecdsa.PrivateKey (P-256) or ed25519.PrivateKey
	SigningKeyID  string
	RecipientPub  *X25519MLKEM768PublicKey
	AdditionalAAD []byte
}

// PQHybridTokenVerifyOptions configures VerifyPQHybridConfidentialToken.
type PQHybridTokenVerifyOptions struct {
	ExpectedIssuer   string
	ExpectedAudience string
	VerifyKey        crypto.PublicKey // *ecdsa.PublicKey (P-256) or ed25519.PublicKey
	RecipientPriv    *X25519MLKEM768PrivateKey
	AdditionalAAD    []byte
	ClockSkew        time.Duration
	Now              func() time.Time
}

// VerifiedPQHybridToken represents the decrypted and signature-verified JWT/GNAP claims extracted
// from a confidential X25519MLKEM768 token.
type VerifiedPQHybridToken struct {
	Issuer       string         `json:"iss"`
	Subject      string         `json:"sub"`
	Audience     string         `json:"aud"`
	TokenID      string         `json:"jti"`
	IssuedAt     time.Time      `json:"iat"`
	NotBefore    time.Time      `json:"nbf,omitempty"`
	ExpiresAt    time.Time      `json:"exp"`
	Access       []AccessRight  `json:"access,omitempty"`
	ClientKeyJKT string         `json:"cnf_jkt,omitempty"`
	SigningAlg   string         `json:"alg"`
	SigningKeyID string         `json:"signing_kid,omitempty"`
	EnvelopeKID  string         `json:"envelope_kid"`
	Claims       map[string]any `json:"claims"`
}

func pqHybridBuildTokenContextAAD(issuer, audience string, extra []byte) []byte {
	var b bytes.Buffer
	b.WriteString("rawgo-pq-confidential-token-v1|iss=")
	b.WriteString(strings.TrimSpace(issuer))
	b.WriteString("|aud=")
	b.WriteString(strings.TrimSpace(audience))
	b.WriteString("|")
	b.Write(extra)
	return b.Bytes()
}

// IssuePQHybridConfidentialToken signs JWT/GNAP claims (`iss`, `sub`, `aud`, `jti`, `iat`, `exp`, `access`, `cnf.jkt`)
// using asymmetric `ES256` or `EdDSA` and seals the compact JWS inside an `X25519MLKEM768` post-quantum hybrid envelope.
func IssuePQHybridConfidentialToken(opts PQHybridTokenIssueOptions) (string, error) {
	if opts.Signer == nil {
		return "", fmt.Errorf("%w: Signer is required", ErrInvalidToken)
	}
	if opts.RecipientPub == nil {
		return "", ErrInvalidPQHybridKey
	}
	iss := strings.TrimSpace(opts.Issuer)
	sub := strings.TrimSpace(opts.Subject)
	aud := strings.TrimSpace(opts.Audience)
	if iss == "" || sub == "" || aud == "" {
		return "", fmt.Errorf("%w: Issuer, Subject, and Audience are required", ErrInvalidToken)
	}

	var alg string
	switch k := opts.Signer.(type) {
	case *ecdsa.PrivateKey:
		if k.Curve != elliptic.P256() {
			return "", fmt.Errorf("%w: ES256 requires P-256 private key", ErrInvalidToken)
		}
		alg = "ES256"
	case ed25519.PrivateKey:
		if len(k) != ed25519.PrivateKeySize {
			return "", fmt.Errorf("%w: invalid Ed25519 private key", ErrInvalidToken)
		}
		alg = "EdDSA"
	default:
		return "", fmt.Errorf("%w: unsupported confidential token signer %T", ErrInvalidToken, opts.Signer)
	}

	iat := opts.IssuedAt
	if iat.IsZero() {
		iat = time.Now().UTC()
	} else {
		iat = iat.UTC()
	}
	exp := opts.ExpiresAt
	if exp.IsZero() {
		ttl := opts.TTL
		if ttl <= 0 {
			ttl = defaultGNAPAccessTokenTTL
		}
		exp = iat.Add(ttl)
	} else {
		exp = exp.UTC()
	}
	if !exp.After(iat) {
		return "", fmt.Errorf("%w: ExpiresAt must be after IssuedAt", ErrInvalidToken)
	}

	jti := strings.TrimSpace(opts.TokenID)
	if jti == "" {
		var err error
		jti, err = randomBase64URL(16)
		if err != nil {
			return "", err
		}
	}

	claims := make(map[string]any, len(opts.ExtraClaims)+8)
	for k, v := range opts.ExtraClaims {
		claims[k] = v
	}
	claims["iss"] = iss
	claims["sub"] = sub
	claims["aud"] = aud
	claims["jti"] = jti
	claims["iat"] = iat.Unix()
	claims["exp"] = exp.Unix()
	if !opts.NotBefore.IsZero() {
		claims["nbf"] = opts.NotBefore.UTC().Unix()
	}
	if len(opts.Access) > 0 {
		copied := make([]AccessRight, len(opts.Access))
		for i, ar := range opts.Access {
			copied[i] = ar.Clone()
		}
		claims["access"] = copied
	}
	if strings.TrimSpace(opts.ClientKeyJKT) != "" {
		claims["cnf"] = map[string]any{
			"jkt": strings.TrimSpace(opts.ClientKeyJKT),
		}
	}

	hdr := map[string]any{
		"typ": pqHybridInnerJWSTyp,
		"alg": alg,
	}
	if strings.TrimSpace(opts.SigningKeyID) != "" {
		hdr["kid"] = strings.TrimSpace(opts.SigningKeyID)
	}

	hdrJSON, err := json.Marshal(hdr)
	if err != nil {
		return "", err
	}
	claimsJSON, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}

	b64Hdr := base64.RawURLEncoding.EncodeToString(hdrJSON)
	b64Claims := base64.RawURLEncoding.EncodeToString(claimsJSON)
	signingInput := []byte(b64Hdr + "." + b64Claims)
	sigBytes, err := gnapSignJWSInput(opts.Signer, alg, signingInput)
	if err != nil {
		return "", err
	}
	innerJWS := b64Hdr + "." + b64Claims + "." + base64.RawURLEncoding.EncodeToString(sigBytes)

	ctxAAD := pqHybridBuildTokenContextAAD(iss, aud, opts.AdditionalAAD)
	env, err := SealHybridPQEnvelope(opts.RecipientPub, []byte(innerJWS), ctxAAD)
	if err != nil {
		return "", err
	}
	return env.EncodeCompact()
}

// VerifyPQHybridConfidentialToken decapsulates a compact `pqh1...` confidential token using opts.RecipientPriv,
// verifies the inner ES256/EdDSA JWS signature against opts.VerifyKey, and validates `iss`, `aud`, `exp`, `nbf`, and `iat`.
func VerifyPQHybridConfidentialToken(compactToken string, opts PQHybridTokenVerifyOptions) (*VerifiedPQHybridToken, error) {
	if opts.RecipientPriv == nil {
		return nil, ErrInvalidPQHybridKey
	}
	if opts.VerifyKey == nil {
		return nil, fmt.Errorf("%w: VerifyKey is required", ErrInvalidToken)
	}
	expIss := strings.TrimSpace(opts.ExpectedIssuer)
	expAud := strings.TrimSpace(opts.ExpectedAudience)
	if expIss == "" || expAud == "" {
		return nil, fmt.Errorf("%w: ExpectedIssuer and ExpectedAudience are required", ErrInvalidToken)
	}

	env, err := DecodeHybridPQEnvelopeCompact(compactToken)
	if err != nil {
		return nil, err
	}

	ctxAAD := pqHybridBuildTokenContextAAD(expIss, expAud, opts.AdditionalAAD)
	innerPlaintext, err := OpenHybridPQEnvelope(opts.RecipientPriv, env, ctxAAD)
	if err != nil {
		return nil, err
	}

	parts := strings.Split(string(innerPlaintext), ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return nil, fmt.Errorf("%w: malformed inner signed JWS", ErrInvalidToken)
	}
	hdrBytes, err := gnapDecodeStrictB64URL(parts[0])
	if err != nil {
		return nil, fmt.Errorf("%w: invalid inner JWS header", ErrInvalidToken)
	}
	claimsBytes, err := gnapDecodeStrictB64URL(parts[1])
	if err != nil {
		return nil, fmt.Errorf("%w: invalid inner JWS payload", ErrInvalidToken)
	}
	sigBytes, err := gnapDecodeStrictB64URL(parts[2])
	if err != nil {
		return nil, fmt.Errorf("%w: invalid inner JWS signature", ErrInvalidToken)
	}

	var hdr struct {
		Typ string `json:"typ"`
		Alg string `json:"alg"`
		KID string `json:"kid"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil || hdr.Typ != pqHybridInnerJWSTyp {
		return nil, fmt.Errorf("%w: unexpected inner JWS typ %q", ErrInvalidToken, hdr.Typ)
	}

	signingInput := []byte(parts[0] + "." + parts[1])
	if err := gnapVerifyJWSSignature(hdr.Alg, opts.VerifyKey, signingInput, sigBytes); err != nil {
		return nil, fmt.Errorf("%w: inner token signature invalid: %w", ErrInvalidToken, err)
	}

	var rawClaims map[string]any
	if err := json.Unmarshal(claimsBytes, &rawClaims); err != nil {
		return nil, fmt.Errorf("%w: malformed inner claims JSON", ErrInvalidToken)
	}

	iss, _ := rawClaims["iss"].(string)
	sub, _ := rawClaims["sub"].(string)
	aud, _ := rawClaims["aud"].(string)
	jti, _ := rawClaims["jti"].(string)
	if iss != expIss || aud != expAud || sub == "" {
		return nil, fmt.Errorf("%w: issuer/audience/subject claim mismatch", ErrInvalidToken)
	}

	iatSec, okIat := pqHybridJSONInt64(rawClaims["iat"])
	expSec, okExp := pqHybridJSONInt64(rawClaims["exp"])
	if !okIat || !okExp {
		return nil, fmt.Errorf("%w: missing iat or exp claim", ErrInvalidToken)
	}

	now := time.Now().UTC()
	if opts.Now != nil {
		now = opts.Now().UTC()
	}
	skew := opts.ClockSkew
	if skew <= 0 {
		skew = defaultGNAPClockSkew
	}

	iatTime := time.Unix(iatSec, 0).UTC()
	expTime := time.Unix(expSec, 0).UTC()
	if now.After(expTime.Add(skew)) {
		return nil, fmt.Errorf("%w: confidential token expired", ErrTokenExpired)
	}
	if iatTime.After(now.Add(skew)) {
		return nil, fmt.Errorf("%w: confidential token iat is in the future", ErrInvalidToken)
	}

	var nbfTime time.Time
	if nbfSec, okNbf := pqHybridJSONInt64(rawClaims["nbf"]); okNbf {
		nbfTime = time.Unix(nbfSec, 0).UTC()
		if now.Add(skew).Before(nbfTime) {
			return nil, fmt.Errorf("%w: confidential token not yet valid (nbf)", ErrInvalidToken)
		}
	}

	var accessRights []AccessRight
	if rawAccess, hasAccess := rawClaims["access"]; hasAccess && rawAccess != nil {
		accBytes, err := json.Marshal(rawAccess)
		if err == nil {
			_ = json.Unmarshal(accBytes, &accessRights)
		}
	}

	var cnfJKT string
	if cnfMap, ok := rawClaims["cnf"].(map[string]any); ok {
		cnfJKT, _ = cnfMap["jkt"].(string)
	}

	return &VerifiedPQHybridToken{
		Issuer:       iss,
		Subject:      sub,
		Audience:     aud,
		TokenID:      jti,
		IssuedAt:     iatTime,
		NotBefore:    nbfTime,
		ExpiresAt:    expTime,
		Access:       accessRights,
		ClientKeyJKT: cnfJKT,
		SigningAlg:   hdr.Alg,
		SigningKeyID: hdr.KID,
		EnvelopeKID:  env.KID,
		Claims:       rawClaims,
	}, nil
}

func pqHybridJSONInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case float64:
		return int64(n), true
	case int64:
		return n, true
	case json.Number:
		parsed, err := n.Int64()
		return parsed, err == nil
	default:
		return 0, false
	}
}
