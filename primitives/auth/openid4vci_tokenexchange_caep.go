package auth

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// ============================================================================
// 1. OpenID for Verifiable Credential Issuance 1.0 (OpenID4VCI)
// ============================================================================

// OpenID4VCI 1.0 grant type, proof JWT type, and credential format constants.
const (
	GrantTypePreAuthorizedCode = "urn:ietf:params:oauth:grant-type:pre-authorized_code"
	OpenID4VCIProofJWTType     = "openid4vci-proof+jwt"
	CredentialFormatSDJWTVC    = "dc+sd-jwt"
	CredentialFormatMSOMDOC    = "mso_mdoc"

	openIDCredentialOfferScheme = "openid-credential-offer://"
	maxTxCodeDescriptionLen     = 300
	maxPreAuthFailedAttempts    = 3
	maxBatchCredentialRequests  = 32
)

// CredentialIssuerMetadata aliases OpenID4VCIIssuerMetadata (`/.well-known/openid-credential-issuer`).
type CredentialIssuerMetadata = OpenID4VCIIssuerMetadata

// TxCodeSpec describes the OpenID4VCI 1.0 §4.1.1 transaction code (PIN / out-of-band code) metadata
// included in a `urn:ietf:params:oauth:grant-type:pre-authorized_code` grant offer.
type TxCodeSpec struct {
	InputMode   string `json:"input_mode,omitempty"`
	Length      int    `json:"length,omitempty"`
	Description string `json:"description,omitempty"`
}

// CredentialOfferPreAuthGrant describes the `urn:ietf:params:oauth:grant-type:pre-authorized_code` grant object.
type CredentialOfferPreAuthGrant struct {
	PreAuthorizedCode   string      `json:"pre-authorized_code"`
	TxCode              *TxCodeSpec `json:"tx_code,omitempty"`
	AuthorizationServer string      `json:"authorization_server,omitempty"`
	Interval            int64       `json:"interval,omitempty"`
}

// CredentialOfferAuthCodeGrant describes the `authorization_code` grant object in a CredentialOffer.
type CredentialOfferAuthCodeGrant struct {
	IssuerState         string `json:"issuer_state,omitempty"`
	AuthorizationServer string `json:"authorization_server,omitempty"`
}

// CredentialOfferGrants contains the grant options offered by a Credential Issuer.
type CredentialOfferGrants struct {
	AuthorizationCode *CredentialOfferAuthCodeGrant `json:"authorization_code,omitempty"`
	PreAuthorizedCode *CredentialOfferPreAuthGrant  `json:"urn:ietf:params:oauth:grant-type:pre-authorized_code,omitempty"`
}

// CredentialOffer represents an OpenID4VCI 1.0 §4.1 Credential Offer JSON structure.
type CredentialOffer struct {
	CredentialIssuer           string                 `json:"credential_issuer"`
	CredentialConfigurationIDs []string               `json:"credential_configuration_ids"`
	Grants                     *CredentialOfferGrants `json:"grants,omitempty"`
}

// CredentialOfferOptions configures CreateCredentialOffer.
type CredentialOfferOptions struct {
	CredentialIssuer           string
	CredentialConfigurationIDs []string
	IncludePreAuthorizedCode   bool
	PreAuthorizedCode          string
	TxCode                     *TxCodeSpec
	TxCodeValue                string
	IncludeAuthorizationCode   bool
	IssuerState                string
	AuthorizationServer        string
	Subject                    string
	AccountID                  string
	TenantID                   string
	ClientID                   string
	Claims                     map[string]any
	MDOCNameSpaces             map[string]map[string]any
	Status                     *StatusListReference
	Deferred                   bool
	TTL                        time.Duration
}

type preAuthOfferRecord struct {
	CodeHash                   string
	CredentialConfigurationIDs []string
	RequireTxCode              bool
	TxCodeHash                 [32]byte
	TxCodeInputMode            string
	TxCodeLength               int
	Subject                    string
	AccountID                  string
	TenantID                   string
	ClientID                   string
	Claims                     map[string]any
	MDOCNameSpaces             map[string]map[string]any
	Status                     *StatusListReference
	Deferred                   bool
	FailedAttempts             int
	Consumed                   bool
	IssuedAt                   time.Time
	ExpiresAt                  time.Time
}

type vciTokenGrantRecord struct {
	JTI                        string
	CredentialConfigurationIDs []string
	Claims                     map[string]any
	MDOCNameSpaces             map[string]map[string]any
	Status                     *StatusListReference
	Deferred                   bool
	ExpiresAt                  time.Time
}

type deferredCredentialRecord struct {
	TransactionID             string
	TokenJTI                  string
	ClientID                  string
	Subject                   string
	AccountID                 string
	TenantID                  string
	CredentialConfigurationID string
	Format                    string
	VCT                       string
	DocType                   string
	HolderPublicJWK           map[string]any
	HolderPublicKey           crypto.PublicKey
	Resolved                  *ResolvedCredentialClaims
	Ready                     bool
	ReadyAt                   time.Time
	ExpiresAt                 time.Time
	Consumed                  bool
}

// VerifiedVCIProof contains the verified holder key material and claims from an `openid4vci-proof+jwt`.
type VerifiedVCIProof struct {
	Alg             string           `json:"alg"`
	HolderPublicJWK map[string]any   `json:"jwk"`
	HolderPublicKey crypto.PublicKey `json:"-"`
	DID             string           `json:"did,omitempty"`
	KID             string           `json:"kid,omitempty"`
	Issuer          string           `json:"iss,omitempty"`
	Audience        string           `json:"aud"`
	IssuedAt        time.Time        `json:"iat"`
	Nonce           string           `json:"nonce"`
}

// BatchCredentialRequest represents a JSON request body for `POST /oauth/vci/batch_credential`.
type BatchCredentialRequest struct {
	CredentialRequests []CredentialRequest `json:"credential_requests"`
}

// BatchCredentialResponse represents a JSON response body from `POST /oauth/vci/batch_credential`.
type BatchCredentialResponse struct {
	CredentialResponses []CredentialResponse `json:"credential_responses"`
	CNonce              string               `json:"c_nonce,omitempty"`
	CNonceExpiresIn     int64                `json:"c_nonce_expires_in,omitempty"`
}

// DeferredCredentialRequest represents a JSON request body for `POST /oauth/vci/deferred_credential`.
type DeferredCredentialRequest struct {
	TransactionID string `json:"transaction_id"`
}

func (s *OAuth2Server) initOpenID4VCIAndCAEP() {
	if s.cfg.CAEPStateCache != nil {
		s.caepCache = s.cfg.CAEPStateCache
	} else {
		s.caepCache = NewCAEPStateCache()
	}
	if s.cfg.CAEPStreamHub != nil {
		s.caepHub = s.cfg.CAEPStreamHub
		if s.caepHub.enforcer == nil {
			s.caepHub.AttachStateCache(s.caepCache)
		}
	} else {
		s.caepHub = NewCAEPStreamHub(CAEPStreamHubConfig{
			Issuer:          s.cfg.Issuer,
			Signer:          s.credentialSigner,
			KID:             s.cfg.CredentialSigningKID,
			Alg:             s.credentialAlg,
			VerificationKey: s.credentialPubJWK,
			HTTPClient:      s.cfg.HTTPClient,
			Enforcer:        s.caepCache,
			Now:             s.cfg.Clock,
		})
	}
}

// CAEPStreamHub returns the server's OpenID Shared Signals / CAEP stream hub.
func (s *OAuth2Server) CAEPStreamHub() *CAEPStreamHub {
	return s.caepHub
}

// CAEPStateCache returns the server's real-time CAEP Continuous Access Evaluation state cache.
func (s *OAuth2Server) CAEPStateCache() *CAEPStateCache {
	return s.caepCache
}

// CreateCredentialOffer constructs a validated OpenID4VCI 1.0 CredentialOffer and its
// `openid-credential-offer://?credential_offer=...` deep-link URI.
// Secret `TxCodeValue` PINs are validated against `TxCode` constraints and are NEVER serialized into the offer.
func CreateCredentialOffer(opts CredentialOfferOptions) (*CredentialOffer, string, error) {
	issuer := strings.TrimSpace(opts.CredentialIssuer)
	if issuer == "" {
		return nil, "", fmt.Errorf("%w: credential_issuer is required", ErrInvalidCredentialOffer)
	}
	parsedIss, err := url.Parse(issuer)
	if err != nil || (parsedIss.Scheme != "https" && parsedIss.Scheme != "http") || parsedIss.Host == "" {
		return nil, "", fmt.Errorf("%w: credential_issuer must be a valid HTTP(S) URL", ErrInvalidCredentialOffer)
	}

	var configIDs []string
	for _, rawID := range opts.CredentialConfigurationIDs {
		trimmed := strings.TrimSpace(rawID)
		if trimmed == "" {
			return nil, "", fmt.Errorf("%w: empty credential_configuration_id", ErrInvalidCredentialOffer)
		}
		if !slices.Contains(configIDs, trimmed) {
			configIDs = append(configIDs, trimmed)
		}
	}
	if len(configIDs) == 0 {
		return nil, "", fmt.Errorf("%w: at least one credential_configuration_id is required", ErrInvalidCredentialOffer)
	}

	usePreAuth := opts.IncludePreAuthorizedCode ||
		strings.TrimSpace(opts.PreAuthorizedCode) != "" ||
		opts.TxCode != nil ||
		opts.TxCodeValue != "" ||
		(!opts.IncludeAuthorizationCode && strings.TrimSpace(opts.IssuerState) == "")
	useAuthCode := opts.IncludeAuthorizationCode || strings.TrimSpace(opts.IssuerState) != ""

	grants := &CredentialOfferGrants{}
	authServer := strings.TrimSpace(opts.AuthorizationServer)

	if usePreAuth {
		pac := strings.TrimSpace(opts.PreAuthorizedCode)
		if pac == "" {
			rnd, err := randomBase64URL(32)
			if err != nil {
				return nil, "", err
			}
			pac = "vci_pac_" + rnd
		}
		var txSpec *TxCodeSpec
		if opts.TxCode != nil || opts.TxCodeValue != "" {
			spec := TxCodeSpec{}
			if opts.TxCode != nil {
				spec = *opts.TxCode
			}
			mode := strings.ToLower(strings.TrimSpace(spec.InputMode))
			if mode == "" {
				mode = "numeric"
			}
			if mode != "numeric" && mode != "text" {
				return nil, "", fmt.Errorf("%w: tx_code.input_mode must be numeric or text", ErrInvalidCredentialOffer)
			}
			spec.InputMode = mode
			if len(spec.Description) > maxTxCodeDescriptionLen {
				return nil, "", fmt.Errorf("%w: tx_code.description exceeds 300 characters", ErrInvalidCredentialOffer)
			}
			if spec.Length < 0 || spec.Length > 64 {
				return nil, "", fmt.Errorf("%w: invalid tx_code.length", ErrInvalidCredentialOffer)
			}
			if opts.TxCodeValue != "" {
				if spec.Length == 0 {
					spec.Length = len(opts.TxCodeValue)
				} else if len(opts.TxCodeValue) != spec.Length {
					return nil, "", fmt.Errorf("%w: TxCodeValue length does not match tx_code.length", ErrInvalidCredentialOffer)
				}
				if mode == "numeric" && !isAllASCIIDigits(opts.TxCodeValue) {
					return nil, "", fmt.Errorf("%w: numeric tx_code must contain only ASCII digits", ErrInvalidCredentialOffer)
				}
			}
			txSpec = &spec
		}
		grants.PreAuthorizedCode = &CredentialOfferPreAuthGrant{
			PreAuthorizedCode:   pac,
			TxCode:              txSpec,
			AuthorizationServer: authServer,
		}
	}

	if useAuthCode {
		issState := strings.TrimSpace(opts.IssuerState)
		if issState == "" {
			rnd, err := randomBase64URL(24)
			if err != nil {
				return nil, "", err
			}
			issState = "vci_state_" + rnd
		}
		grants.AuthorizationCode = &CredentialOfferAuthCodeGrant{
			IssuerState:         issState,
			AuthorizationServer: authServer,
		}
	}

	offer := &CredentialOffer{
		CredentialIssuer:           issuer,
		CredentialConfigurationIDs: configIDs,
		Grants:                     grants,
	}
	encodedJSON, err := json.Marshal(offer)
	if err != nil {
		return nil, "", err
	}
	offerURI := openIDCredentialOfferScheme + "?credential_offer=" + url.QueryEscape(string(encodedJSON))
	return offer, offerURI, nil
}

// ParseCredentialOffer parses either an `openid-credential-offer://?credential_offer=...` URI,
// an HTTPS universal-link credential offer URL, or a raw CredentialOffer JSON document.
func ParseCredentialOffer(raw string) (*CredentialOffer, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 32768 {
		return nil, ErrInvalidCredentialOffer
	}
	jsonPayload := trimmed
	if !strings.HasPrefix(trimmed, "{") {
		u, err := url.Parse(trimmed)
		if err != nil {
			return nil, ErrInvalidCredentialOffer
		}
		qOffer := strings.TrimSpace(u.Query().Get("credential_offer"))
		if qOffer == "" {
			return nil, fmt.Errorf("%w: credential_offer parameter is missing", ErrInvalidCredentialOffer)
		}
		jsonPayload = qOffer
	}
	var offer CredentialOffer
	if err := json.Unmarshal([]byte(jsonPayload), &offer); err != nil {
		return nil, fmt.Errorf("%w: malformed credential_offer JSON", ErrInvalidCredentialOffer)
	}
	if strings.TrimSpace(offer.CredentialIssuer) == "" || len(offer.CredentialConfigurationIDs) == 0 {
		return nil, ErrInvalidCredentialOffer
	}
	return &offer, nil
}

// CreateCredentialOffer creates an OpenID4VCI 1.0 CredentialOffer on s and registers its single-use
// `pre-authorized_code` (and optional hashed `tx_code` PIN) for redemption at `POST /oauth/token`.
func (s *OAuth2Server) CreateCredentialOffer(opts CredentialOfferOptions) (*CredentialOffer, string, error) {
	if strings.TrimSpace(opts.CredentialIssuer) == "" {
		opts.CredentialIssuer = s.cfg.Issuer
	}
	meta := s.CredentialIssuerMetadata()
	for _, id := range opts.CredentialConfigurationIDs {
		if _, ok := meta.CredentialConfigurationsSupported[strings.TrimSpace(id)]; !ok {
			return nil, "", fmt.Errorf("%w: unsupported credential_configuration_id %q", ErrInvalidCredentialOffer, id)
		}
	}
	offer, offerURI, err := CreateCredentialOffer(opts)
	if err != nil {
		return nil, "", err
	}

	if offer.Grants != nil && offer.Grants.PreAuthorizedCode != nil {
		pac := offer.Grants.PreAuthorizedCode.PreAuthorizedCode
		codeHash := sha256Hex("openid4vci-pac:" + pac)
		now := s.now()
		ttl := opts.TTL
		if ttl <= 0 {
			ttl = 5 * time.Minute
		}
		rec := &preAuthOfferRecord{
			CodeHash:                   codeHash,
			CredentialConfigurationIDs: slices.Clone(offer.CredentialConfigurationIDs),
			Subject:                    strings.TrimSpace(opts.Subject),
			AccountID:                  strings.TrimSpace(opts.AccountID),
			TenantID:                   strings.TrimSpace(opts.TenantID),
			ClientID:                   strings.TrimSpace(opts.ClientID),
			Claims:                     cloneNestedMapAny(opts.Claims),
			MDOCNameSpaces:             cloneMDOCNameSpaces(opts.MDOCNameSpaces),
			Deferred:                   opts.Deferred,
			IssuedAt:                   now,
			ExpiresAt:                  now.Add(ttl),
		}
		if opts.Status != nil {
			stCopy := *opts.Status
			rec.Status = &stCopy
		}
		if offer.Grants.PreAuthorizedCode.TxCode != nil {
			if opts.TxCodeValue == "" {
				return nil, "", fmt.Errorf("%w: TxCodeValue is required when tx_code is configured on server offer", ErrInvalidCredentialOffer)
			}
			rec.RequireTxCode = true
			rec.TxCodeHash = sha256.Sum256([]byte("openid4vci-txcode:" + opts.TxCodeValue))
			rec.TxCodeInputMode = offer.Grants.PreAuthorizedCode.TxCode.InputMode
			rec.TxCodeLength = offer.Grants.PreAuthorizedCode.TxCode.Length
		}

		s.mu.Lock()
		s.evictPreAuthOffersLocked(now)
		s.preAuthOffers[codeHash] = rec
		s.preAuthOrder = append(s.preAuthOrder, codeHash)
		s.mu.Unlock()
	}

	return offer, offerURI, nil
}

func (s *OAuth2Server) evictPreAuthOffersLocked(now time.Time) {
	const maxOffers = 8192
	if len(s.preAuthOffers) < maxOffers {
		return
	}
	compacted := s.preAuthOrder[:0]
	for _, h := range s.preAuthOrder {
		rec, ok := s.preAuthOffers[h]
		if !ok {
			continue
		}
		if rec.Consumed || !now.Before(rec.ExpiresAt) {
			delete(s.preAuthOffers, h)
			continue
		}
		compacted = append(compacted, h)
	}
	s.preAuthOrder = compacted
	for len(s.preAuthOffers) >= maxOffers && len(s.preAuthOrder) > 0 {
		oldest := s.preAuthOrder[0]
		s.preAuthOrder = s.preAuthOrder[1:]
		delete(s.preAuthOffers, oldest)
	}
}

func (s *OAuth2Server) exchangePreAuthorizedCode(ctx context.Context, req TokenExchangeRequest) (*TokenResponse, error) {
	now := s.now()
	rawPAC := strings.TrimSpace(req.PreAuthorizedCode)
	if rawPAC == "" {
		return nil, ErrInvalidGrant
	}
	codeHash := sha256Hex("openid4vci-pac:" + rawPAC)

	var clientID string
	var effectiveCertThumb string
	var requireDPoP bool
	if trimmedCID := strings.TrimSpace(req.ClientID); trimmedCID != "" {
		if _, exists := s.GetClient(trimmedCID); exists {
			cl, err := s.authenticateClient(ctx, trimmedCID, req.ClientSecret, req.ClientCertificate, GrantTypePreAuthorizedCode, false)
			if err != nil {
				// Allow registered wallet clients that did not explicitly enumerate pre-authorized_code if credentials are valid.
				if errors.Is(err, ErrUnauthorizedClient) {
					cl, err = s.authenticateClient(ctx, trimmedCID, req.ClientSecret, req.ClientCertificate, "", false)
				}
				if err != nil {
					return nil, err
				}
			}
			var certErr error
			effectiveCertThumb, certErr = s.resolveTokenCertThumbprint(ctx, cl, req.ClientCertificate, req.CertThumbprint)
			if certErr != nil {
				return nil, certErr
			}
			clientID = cl.ClientID
			requireDPoP = cl.RequireDPoP
		} else {
			clientID = trimmedCID
		}
	}
	if requireDPoP && strings.TrimSpace(req.DPoPJKT) == "" {
		return nil, ErrDPoPRequired
	}

	s.mu.Lock()
	rec, exists := s.preAuthOffers[codeHash]
	if !exists || rec.Consumed || !now.Before(rec.ExpiresAt) {
		if exists && !now.Before(rec.ExpiresAt) {
			delete(s.preAuthOffers, codeHash)
		}
		s.mu.Unlock()
		return nil, ErrInvalidGrant
	}

	if rec.ClientID != "" && subtle.ConstantTimeCompare([]byte(rec.ClientID), []byte(clientID)) != 1 {
		s.mu.Unlock()
		return nil, ErrInvalidGrant
	}

	suppliedTx := req.TxCode
	if rec.RequireTxCode {
		suppliedHash := sha256.Sum256([]byte("openid4vci-txcode:" + suppliedTx))
		txMatch := subtle.ConstantTimeCompare(suppliedHash[:], rec.TxCodeHash[:]) == 1 && suppliedTx != ""
		if !txMatch {
			rec.FailedAttempts++
			if rec.FailedAttempts >= maxPreAuthFailedAttempts {
				rec.Consumed = true
			}
			s.mu.Unlock()
			return nil, ErrInvalidGrant
		}
	} else if suppliedTx != "" {
		s.mu.Unlock()
		return nil, ErrInvalidGrant
	}

	// Single-use pre-authorized_code: atomically mark consumed before minting tokens.
	rec.Consumed = true

	effectiveClientID := clientID
	if effectiveClientID == "" {
		effectiveClientID = "openid4vci-wallet"
	}
	sub := rec.Subject
	if sub == "" {
		sub = rec.AccountID
	}
	if sub == "" {
		sub = "holder:" + codeHash[:16]
	}

	var liveEpoch int64
	var liveUsername string
	if s.cfg.Store != nil && rec.AccountID != "" {
		s.mu.Unlock()
		acct, err := s.cfg.Store.GetAccountByID(ctx, rec.AccountID)
		if err != nil {
			return nil, ErrInvalidGrant
		}
		if err := checkAccountEligibility(acct, now, s.cfg.RequireEmailVerified); err != nil {
			return nil, ErrInvalidGrant
		}
		liveEpoch = acct.SecurityEpoch
		liveUsername = acct.Username
		if liveUsername == "" {
			liveUsername = acct.Email
		}
		s.mu.Lock()
	}

	meta := s.CredentialIssuerMetadata()
	rarDetails := make([]AuthorizationDetail, 0, len(rec.CredentialConfigurationIDs))
	scopes := make([]string, 0, 2)
	scopes = append(scopes, "openid")
	for _, cfgID := range rec.CredentialConfigurationIDs {
		cfg := meta.CredentialConfigurationsSupported[cfgID]
		fields := map[string]any{
			"credential_configuration_id": cfgID,
			"format":                      cfg.Format,
		}
		if cfg.VCT != "" {
			fields["vct"] = cfg.VCT
		}
		if cfg.DocType != "" {
			fields["doctype"] = cfg.DocType
		}
		rarDetails = append(rarDetails, AuthorizationDetail{
			Type:   "openid_credential",
			Fields: fields,
		})
		if cfg.Scope != "" && !slices.Contains(scopes, cfg.Scope) {
			scopes = append(scopes, cfg.Scope)
		}
	}
	if len(req.Scopes) > 0 {
		for _, sc := range req.Scopes {
			if !slices.Contains(scopes, sc) {
				s.mu.Unlock()
				return nil, ErrInvalidScope
			}
		}
		scopes = slices.Clone(req.Scopes)
	}

	famHex, err := randomHexID(12)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	familyID := "fam_vci_" + famHex
	audiences := []string{s.cfg.Issuer}
	if s.cfg.DefaultAudience != "" && !slices.Contains(audiences, s.cfg.DefaultAudience) {
		audiences = append(audiences, s.cfg.DefaultAudience)
	}

	accountForToken := rec.AccountID
	if accountForToken == "" {
		accountForToken = sub
	}
	rawAT, jti, err := s.mintVCIAccessTokenLocked(
		GrantTypePreAuthorizedCode,
		familyID,
		effectiveClientID,
		rec.AccountID,
		sub,
		liveUsername,
		rec.TenantID,
		audiences,
		scopes,
		rarDetails,
		liveEpoch,
		req.DPoPJKT,
		effectiveCertThumb,
		now,
	)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}

	grantRec := &vciTokenGrantRecord{
		JTI:                        jti,
		CredentialConfigurationIDs: slices.Clone(rec.CredentialConfigurationIDs),
		Claims:                     cloneNestedMapAny(rec.Claims),
		MDOCNameSpaces:             cloneMDOCNameSpaces(rec.MDOCNameSpaces),
		Deferred:                   rec.Deferred,
		ExpiresAt:                  now.Add(s.cfg.AccessTokenTTL),
	}
	if rec.Status != nil {
		stCopy := *rec.Status
		grantRec.Status = &stCopy
	}
	s.vciTokenGrants[jti] = grantRec
	s.mu.Unlock()

	cNonce, cNonceExp, err := s.IssueCredentialNonce()
	if err != nil {
		return nil, err
	}

	tokType := "Bearer"
	if strings.TrimSpace(req.DPoPJKT) != "" {
		tokType = "DPoP"
	}
	return &TokenResponse{
		AccessToken:          rawAT,
		TokenType:            tokType,
		ExpiresIn:            int64(s.cfg.AccessTokenTTL.Seconds()),
		Scope:                strings.Join(scopes, " "),
		CNonce:               cNonce,
		CNonceExpiresIn:      cNonceExp,
		AuthorizationDetails: rarDetails,
	}, nil
}

func (s *OAuth2Server) mintVCIAccessTokenLocked(
	grantType, familyID, clientID, accountID, subject, username, tenantID string,
	audiences, scopes []string,
	authDetails []AuthorizationDetail,
	epoch int64,
	dpopJKT string,
	certThumbprint string,
	now time.Time,
) (string, string, error) {
	jtiHex, err := randomHexID(16)
	if err != nil {
		return "", "", err
	}
	jti := "at_" + jtiHex
	sub := strings.TrimSpace(subject)
	if sub == "" {
		sub = accountID
	}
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
		Confirmation:         cnf,
		IssuedAt:             now.Unix(),
		NotBefore:            now.Unix(),
		ExpiresAt:            exp.Unix(),
	}
	rawJWT, err := s.signAccessTokenJWT(claims)
	if err != nil {
		return "", "", err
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
		SecurityEpoch:        epoch,
		IssuedAt:             now,
		ExpiresAt:            exp,
	}
	s.accessByJTI[jti] = rec
	s.accessByHash[tokHash] = jti
	if familyID != "" {
		s.familyAccess[familyID] = append(s.familyAccess[familyID], jti)
	}
	return rawJWT, jti, nil
}

// VerifyOpenID4VCIKeyProof verifies an OpenID4VCI 1.0 §7.2.1.1 JWT key proof (`typ == "openid4vci-proof+jwt"`):
//   - Asymmetric signature ONLY (`ES256` P-256 or `EdDSA` Ed25519 — strictly rejecting `"none"` and symmetric `HS*`)
//   - Holder public key embedded in header `jwk` OR `kid` (`did:jwk:<base64url-jwk>[#fragment]`), rejecting private `"d"`
//   - `aud == expectedAudience`, fresh `iat`, and single-use `nonce == c_nonce`
//   - Returns an `invalid_proof` error wrapping `ErrInvalidCredentialProof` on failure or replay per OpenID4VCI §7.2.2.1.
func VerifyOpenID4VCIKeyProof(proofJWT string, expectedAudience string, consumeNonce func(string) bool) (*VerifiedVCIProof, error) {
	return verifyOpenID4VCIKeyProofAt(proofJWT, expectedAudience, "", consumeNonce, time.Now().UTC(), 60*time.Second)
}

func verifyOpenID4VCIKeyProofAt(
	proofJWT string,
	expectedAudience string,
	expectedClientID string,
	consumeNonce func(string) bool,
	now time.Time,
	maxSkew time.Duration,
) (*VerifiedVCIProof, error) {
	trimmed := strings.TrimSpace(proofJWT)
	wantAud := strings.TrimSpace(expectedAudience)
	if trimmed == "" || len(trimmed) > 16384 || strings.ContainsAny(trimmed, " \t\r\n") || wantAud == "" {
		return nil, invalidVCIProofErr("malformed proof JWT or missing expected audience", nil)
	}
	parts := strings.Split(trimmed, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return nil, invalidVCIProofErr("proof JWT must contain 3 non-empty compact JWS segments", nil)
	}

	hdrBytes, err := decodeStrictBase64URL(parts[0])
	if err != nil {
		return nil, invalidVCIProofErr("invalid proof JWS header base64url", nil)
	}
	var hdr struct {
		Typ  string         `json:"typ"`
		Alg  string         `json:"alg"`
		KID  string         `json:"kid"`
		JWK  map[string]any `json:"jwk"`
		Crit []string       `json:"crit"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil || len(hdr.Crit) > 0 {
		return nil, invalidVCIProofErr("invalid or unsupported proof JWS header", nil)
	}

	typ := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(hdr.Typ)), "application/")
	if typ != OpenID4VCIProofJWTType {
		return nil, invalidVCIProofErr("proof header typ must be openid4vci-proof+jwt", nil)
	}

	alg := strings.TrimSpace(hdr.Alg)
	if alg != "ES256" && alg != "EdDSA" {
		return nil, invalidVCIProofErr("proof header alg must be ES256 or EdDSA", nil)
	}

	holderJWK, didStr, err := extractVCIHolderJWK(hdr.JWK, hdr.KID)
	if err != nil {
		return nil, err
	}
	holderPubKey, err := parseJWKToPublicKey(holderJWK)
	if err != nil {
		return nil, invalidVCIProofErr("invalid holder public JWK", nil)
	}
	switch alg {
	case "ES256":
		ecPub, ok := holderPubKey.(*ecdsa.PublicKey)
		if !ok || ecPub.Curve != elliptic.P256() {
			return nil, invalidVCIProofErr("ES256 proof requires EC P-256 holder key", nil)
		}
	case "EdDSA":
		if _, ok := holderPubKey.(ed25519.PublicKey); !ok {
			return nil, invalidVCIProofErr("EdDSA proof requires Ed25519 OKP holder key", nil)
		}
	}

	sigBytes, err := decodeStrictBase64URL(parts[2])
	if err != nil || len(sigBytes) == 0 {
		return nil, invalidVCIProofErr("invalid proof signature encoding", nil)
	}
	if err := verifyDPoPSignature(alg, holderJWK, []byte(parts[0]+"."+parts[1]), sigBytes); err != nil {
		return nil, invalidVCIProofErr("proof asymmetric signature verification failed", nil)
	}

	payloadBytes, err := decodeStrictBase64URL(parts[1])
	if err != nil {
		return nil, invalidVCIProofErr("invalid proof payload encoding", nil)
	}
	dec := json.NewDecoder(bytes.NewReader(payloadBytes))
	dec.UseNumber()
	claims, err := decodeStrictRARObject(dec, 1)
	if err != nil {
		return nil, invalidVCIProofErr("invalid proof payload JSON object", nil)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, invalidVCIProofErr("trailing data in proof payload", nil)
	}

	audList, okAud := parseJARStringOrArrayClaim(claims["aud"])
	if !okAud || len(audList) == 0 {
		return nil, invalidVCIProofErr("missing proof aud claim", nil)
	}
	audMatched := false
	for _, cand := range audList {
		if len(cand) == len(wantAud) && subtle.ConstantTimeCompare([]byte(cand), []byte(wantAud)) == 1 {
			audMatched = true
			break
		}
	}
	if !audMatched {
		return nil, invalidVCIProofErr("proof aud does not match credential_issuer", nil)
	}

	var issStr string
	if rawIss, hasIss := claims["iss"]; hasIss && rawIss != nil {
		var ok bool
		issStr, ok = rawIss.(string)
		issStr = strings.TrimSpace(issStr)
		if !ok || issStr == "" {
			return nil, invalidVCIProofErr("invalid proof iss claim", nil)
		}
		if wantCID := strings.TrimSpace(expectedClientID); wantCID != "" && wantCID != "openid4vci-wallet" &&
			subtle.ConstantTimeCompare([]byte(issStr), []byte(wantCID)) != 1 {
			return nil, invalidVCIProofErr("proof iss does not match authenticated client_id", nil)
		}
	}

	if maxSkew <= 0 {
		maxSkew = 60 * time.Second
	}
	iatVal, okIat := jsonInt64(claims["iat"])
	if !okIat || iatVal <= 0 {
		return nil, invalidVCIProofErr("missing or invalid proof iat claim", nil)
	}
	iatTime := time.Unix(iatVal, 0).UTC()
	if iatTime.Sub(now) > maxSkew || now.Sub(iatTime) > 5*time.Minute+maxSkew {
		return nil, invalidVCIProofErr("proof iat outside acceptable freshness window", nil)
	}
	if rawExp, hasExp := claims["exp"]; hasExp && rawExp != nil {
		expVal, okExp := jsonInt64(rawExp)
		if !okExp || now.Unix() >= expVal+int64(maxSkew.Seconds()) {
			return nil, invalidVCIProofErr("proof JWT has expired", nil)
		}
	}

	cNonce, okNonce := claims["nonce"].(string)
	cNonce = strings.TrimSpace(cNonce)
	if !okNonce || cNonce == "" {
		return nil, invalidVCIProofErr("missing proof c_nonce", ErrInvalidCredentialNonce)
	}
	if consumeNonce != nil && !consumeNonce(cNonce) {
		return nil, invalidVCIProofErr("c_nonce is invalid, expired, or replayed", ErrInvalidCredentialNonce)
	}

	return &VerifiedVCIProof{
		Alg:             alg,
		HolderPublicJWK: holderJWK,
		HolderPublicKey: holderPubKey,
		DID:             didStr,
		KID:             strings.TrimSpace(hdr.KID),
		Issuer:          issStr,
		Audience:        wantAud,
		IssuedAt:        iatTime,
		Nonce:           cNonce,
	}, nil
}

func extractVCIHolderJWK(headerJWK map[string]any, headerKID string) (map[string]any, string, error) {
	kid := strings.TrimSpace(headerKID)
	var didJWKMap map[string]any
	var didStr string

	if strings.HasPrefix(kid, "did:jwk:") {
		encodedPart := strings.TrimPrefix(kid, "did:jwk:")
		if hashIdx := strings.IndexByte(encodedPart, '#'); hashIdx >= 0 {
			didStr = "did:jwk:" + encodedPart[:hashIdx]
			encodedPart = encodedPart[:hashIdx]
		} else {
			didStr = kid
		}
		jwkBytes, err := decodeStrictBase64URL(encodedPart)
		if err != nil {
			return nil, "", invalidVCIProofErr("invalid did:jwk base64url encoding", nil)
		}
		if err := json.Unmarshal(jwkBytes, &didJWKMap); err != nil {
			return nil, "", invalidVCIProofErr("invalid did:jwk JSON key", nil)
		}
		if _, hasPrivate := didJWKMap["d"]; hasPrivate {
			return nil, "", invalidVCIProofErr("did:jwk must not contain private key material", nil)
		}
	}

	if len(headerJWK) > 0 {
		if _, hasPrivate := headerJWK["d"]; hasPrivate {
			return nil, "", invalidVCIProofErr("header jwk must not contain private key material", nil)
		}
		sanitized, err := sanitizeConfirmationPublicJWK(headerJWK)
		if err != nil {
			return nil, "", invalidVCIProofErr("invalid header jwk", nil)
		}
		if len(didJWKMap) > 0 {
			t1, err1 := ComputeJWKThumbprintSHA256(sanitized)
			t2, err2 := ComputeJWKThumbprintSHA256(didJWKMap)
			if err1 != nil || err2 != nil || subtle.ConstantTimeCompare([]byte(t1), []byte(t2)) != 1 {
				return nil, "", invalidVCIProofErr("header jwk and did:jwk thumbprint mismatch", nil)
			}
		}
		return sanitized, didStr, nil
	}

	if len(didJWKMap) > 0 {
		sanitized, err := sanitizeConfirmationPublicJWK(didJWKMap)
		if err != nil {
			return nil, "", invalidVCIProofErr("invalid did:jwk public key", nil)
		}
		return sanitized, didStr, nil
	}

	return nil, "", invalidVCIProofErr("proof header requires jwk or did:jwk kid", nil)
}

type vciInvalidProofError struct {
	msg   string
	extra error
}

func invalidVCIProofErr(detail string, extra error) error {
	return &vciInvalidProofError{
		msg:   "auth: invalid_proof: " + detail,
		extra: extra,
	}
}

func (e *vciInvalidProofError) Error() string { return e.msg }

func (e *vciInvalidProofError) Is(target error) bool {
	if target == ErrInvalidCredentialProof {
		return true
	}
	if e.extra != nil && errors.Is(e.extra, target) {
		return true
	}
	return false
}

func (e *vciInvalidProofError) Unwrap() error {
	return ErrInvalidCredentialProof
}

// VCICredentialHandler serves OpenID4VCI 1.0 `POST /oauth/vci/credential`, enforcing OpenID4VCI §7.2.2.1
// `invalid_proof` error responses, holder key binding (`dc+sd-jwt` and `mso_mdoc`), and `202 Accepted` deferred issuance.
func (s *OAuth2Server) VCICredentialHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}

		ctx, tokenClaims, ok := s.authenticateResourceRequestForRAR(w, r)
		if !ok {
			return
		}
		principal, _ := PrincipalFromContext(ctx)

		r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
		rawBody, err := io.ReadAll(r.Body)
		if err != nil || len(bytes.TrimSpace(rawBody)) == 0 {
			writeOpenID4VCI10Error(s, w, ErrInvalidCredentialRequest)
			return
		}
		var req CredentialRequest
		if err := json.Unmarshal(rawBody, &req); err != nil {
			writeOpenID4VCI10Error(s, w, ErrInvalidCredentialRequest)
			return
		}

		resp, err := s.issueVerifiableCredentialInternal(ctx, principal, tokenClaims, req, true)
		if err != nil {
			writeOpenID4VCI10Error(s, w, err)
			return
		}
		if resp.TransactionID != "" && resp.Credential == "" && len(resp.Credentials) == 0 {
			writeOAuthJSON(w, http.StatusAccepted, resp)
			return
		}
		writeOAuthJSON(w, http.StatusOK, resp)
	})
}

// BatchCredentialHandler serves OpenID4VCI 1.0 `POST /oauth/vci/batch_credential`, validating
// Bearer/DPoP access tokens and binding each issued credential (`dc+sd-jwt` or `mso_mdoc`) to its
// distinct holder public key proof.
func (s *OAuth2Server) BatchCredentialHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}

		ctx, tokenClaims, ok := s.authenticateResourceRequestForRAR(w, r)
		if !ok {
			return
		}
		principal, _ := PrincipalFromContext(ctx)

		r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
		rawBody, err := io.ReadAll(r.Body)
		if err != nil || len(bytes.TrimSpace(rawBody)) == 0 {
			writeOpenID4VCI10Error(s, w, ErrInvalidCredentialRequest)
			return
		}
		var batchReq BatchCredentialRequest
		if err := json.Unmarshal(rawBody, &batchReq); err != nil {
			writeOpenID4VCI10Error(s, w, ErrInvalidCredentialRequest)
			return
		}
		if len(batchReq.CredentialRequests) == 0 || len(batchReq.CredentialRequests) > maxBatchCredentialRequests {
			writeOpenID4VCI10Error(s, w, ErrInvalidCredentialRequest)
			return
		}

		resp, err := s.IssueBatchVerifiableCredentials(ctx, principal, tokenClaims, batchReq)
		if err != nil {
			writeOpenID4VCI10Error(s, w, err)
			return
		}
		writeOAuthJSON(w, http.StatusOK, resp)
	})
}

// IssueBatchVerifiableCredentials validates and issues a batch of OpenID4VCI 1.0 credentials,
// verifying every proof JWT and binding each credential in the batch to its holder key.
func (s *OAuth2Server) IssueBatchVerifiableCredentials(
	ctx context.Context,
	principal *Principal,
	tokenClaims *AccessTokenClaims,
	batchReq BatchCredentialRequest,
) (*BatchCredentialResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if tokenClaims == nil {
		return nil, ErrInvalidToken
	}
	if len(batchReq.CredentialRequests) == 0 || len(batchReq.CredentialRequests) > maxBatchCredentialRequests {
		return nil, ErrInvalidCredentialRequest
	}

	// Allow a single freshly consumed c_nonce to authorize distinct holder key proofs within this atomic batch,
	// while rejecting any duplicate proof JWTs or already-burned/expired nonces.
	batchApprovedNonces := make(map[string]bool, len(batchReq.CredentialRequests))
	seenProofJWTs := make(map[string]bool, len(batchReq.CredentialRequests))
	consumeBatchNonce := func(nonce string) bool {
		if batchApprovedNonces[nonce] {
			return true
		}
		if s.ConsumeCredentialNonce(nonce) {
			batchApprovedNonces[nonce] = true
			return true
		}
		return false
	}

	responses := make([]CredentialResponse, 0, len(batchReq.CredentialRequests))
	for _, itemReq := range batchReq.CredentialRequests {
		rawJWTs, err := extractRequestProofJWTs(itemReq)
		if err != nil {
			return nil, err
		}
		for _, pJWT := range rawJWTs {
			if seenProofJWTs[pJWT] {
				return nil, invalidVCIProofErr("duplicate proof JWT inside batch_credential request", nil)
			}
			seenProofJWTs[pJWT] = true
		}
		res, err := s.issueCredentialWithNonceConsumer(ctx, principal, tokenClaims, itemReq, true, consumeBatchNonce, false)
		if err != nil {
			return nil, err
		}
		responses = append(responses, *res)
	}

	nextNonce, nextExp, _ := s.IssueCredentialNonce()
	return &BatchCredentialResponse{
		CredentialResponses: responses,
		CNonce:              nextNonce,
		CNonceExpiresIn:     nextExp,
	}, nil
}

// DeferredCredentialHandler serves OpenID4VCI 1.0 `POST /oauth/vci/deferred_credential`.
func (s *OAuth2Server) DeferredCredentialHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		ctx, tokenClaims, ok := s.authenticateResourceRequestForRAR(w, r)
		if !ok {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
		rawBody, err := io.ReadAll(r.Body)
		if err != nil || len(bytes.TrimSpace(rawBody)) == 0 {
			writeOpenID4VCI10Error(s, w, ErrInvalidCredentialRequest)
			return
		}
		var defReq DeferredCredentialRequest
		if err := json.Unmarshal(rawBody, &defReq); err != nil || strings.TrimSpace(defReq.TransactionID) == "" {
			writeOpenID4VCI10Error(s, w, ErrInvalidTransactionID)
			return
		}
		resp, err := s.RedeemDeferredCredential(ctx, tokenClaims, defReq.TransactionID)
		if err != nil {
			writeOpenID4VCI10Error(s, w, err)
			return
		}
		writeOAuthJSON(w, http.StatusOK, resp)
	})
}

// CompleteDeferredCredential marks a pending deferred OpenID4VCI transaction ready for redemption,
// optionally supplying updated ResolvedCredentialClaims.
func (s *OAuth2Server) CompleteDeferredCredential(transactionID string, override *ResolvedCredentialClaims) error {
	txHash := sha256Hex("openid4vci-tx:" + strings.TrimSpace(transactionID))
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.deferredCreds[txHash]
	if !ok || rec.Consumed || !now.Before(rec.ExpiresAt) {
		return ErrInvalidTransactionID
	}
	if override != nil {
		rec.Resolved = override
	}
	rec.Ready = true
	rec.ReadyAt = now
	return nil
}

// RedeemDeferredCredential redeems a ready OpenID4VCI `transaction_id` or returns `ErrIssuancePending`.
func (s *OAuth2Server) RedeemDeferredCredential(
	ctx context.Context,
	tokenClaims *AccessTokenClaims,
	transactionID string,
) (*CredentialResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if tokenClaims == nil {
		return nil, ErrInvalidToken
	}
	txID := strings.TrimSpace(transactionID)
	if txID == "" {
		return nil, ErrInvalidTransactionID
	}
	txHash := sha256Hex("openid4vci-tx:" + txID)
	now := s.now()

	s.mu.Lock()
	rec, exists := s.deferredCreds[txHash]
	if !exists || rec.Consumed || !now.Before(rec.ExpiresAt) {
		if exists && !now.Before(rec.ExpiresAt) {
			delete(s.deferredCreds, txHash)
		}
		s.mu.Unlock()
		return nil, ErrInvalidTransactionID
	}
	if subtle.ConstantTimeCompare([]byte(rec.Subject), []byte(tokenClaims.Subject)) != 1 ||
		subtle.ConstantTimeCompare([]byte(rec.ClientID), []byte(tokenClaims.ClientID)) != 1 {
		s.mu.Unlock()
		return nil, ErrInvalidTransactionID
	}
	isReady := rec.Ready || (!rec.ReadyAt.IsZero() && !now.Before(rec.ReadyAt))
	if !isReady {
		s.mu.Unlock()
		return nil, ErrIssuancePending
	}
	rec.Consumed = true
	recCopy := *rec
	s.mu.Unlock()

	credStr, err := s.mintBoundVerifiableCredential(
		recCopy.Format,
		recCopy.VCT,
		recCopy.DocType,
		recCopy.Subject,
		recCopy.TenantID,
		recCopy.HolderPublicJWK,
		recCopy.HolderPublicKey,
		recCopy.Resolved,
		now,
	)
	if err != nil {
		return nil, err
	}
	nextNonce, nextExp, _ := s.IssueCredentialNonce()
	return &CredentialResponse{
		Format:          recCopy.Format,
		Credential:      credStr,
		CNonce:          nextNonce,
		CNonceExpiresIn: nextExp,
	}, nil
}

func extractRequestProofJWTs(req CredentialRequest) ([]string, error) {
	if req.Proofs != nil && len(req.Proofs.JWT) > 0 {
		if req.Proof != nil {
			return nil, ErrInvalidCredentialRequest
		}
		if len(req.Proofs.JWT) > maxBatchCredentialRequests {
			return nil, ErrInvalidCredentialRequest
		}
		out := make([]string, 0, len(req.Proofs.JWT))
		for _, j := range req.Proofs.JWT {
			trimmed := strings.TrimSpace(j)
			if trimmed == "" {
				return nil, ErrInvalidCredentialProof
			}
			out = append(out, trimmed)
		}
		return out, nil
	}
	if req.Proof != nil {
		if strings.ToLower(strings.TrimSpace(req.Proof.ProofType)) != "jwt" || strings.TrimSpace(req.Proof.JWT) == "" {
			return nil, ErrInvalidCredentialProof
		}
		return []string{strings.TrimSpace(req.Proof.JWT)}, nil
	}
	return nil, ErrInvalidCredentialProof
}

func (s *OAuth2Server) issueVerifiableCredentialInternal(
	ctx context.Context,
	principal *Principal,
	tokenClaims *AccessTokenClaims,
	req CredentialRequest,
	strictVCI10 bool,
) (*CredentialResponse, error) {
	return s.issueCredentialWithNonceConsumer(ctx, principal, tokenClaims, req, strictVCI10, s.ConsumeCredentialNonce, true)
}

func (s *OAuth2Server) issueCredentialWithNonceConsumer(
	ctx context.Context,
	principal *Principal,
	tokenClaims *AccessTokenClaims,
	req CredentialRequest,
	strictVCI10 bool,
	consumeNonce func(string) bool,
	emitFreshNonce bool,
) (*CredentialResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if tokenClaims == nil {
		return nil, ErrInvalidToken
	}

	meta := s.CredentialIssuerMetadata()
	configID := strings.TrimSpace(req.CredentialConfigurationID)
	reqFormat := strings.TrimSpace(req.Format)
	reqVCT := strings.TrimSpace(req.VCT)
	reqDocType := strings.TrimSpace(req.DocType)

	var matchedCfg OpenID4VCICredentialConfiguration
	var foundCfg bool
	if configID != "" {
		cfg, exists := meta.CredentialConfigurationsSupported[configID]
		if !exists {
			return nil, ErrInvalidCredentialRequest
		}
		matchedCfg = cfg
		foundCfg = true
	} else {
		for id, cfg := range meta.CredentialConfigurationsSupported {
			formatOK := reqFormat == "" || cfg.Format == reqFormat
			vctOK := reqVCT == "" || cfg.VCT == reqVCT
			docOK := reqDocType == "" || cfg.DocType == reqDocType
			if formatOK && vctOK && docOK {
				configID = id
				matchedCfg = cfg
				foundCfg = true
				break
			}
		}
	}
	if !foundCfg {
		return nil, ErrInvalidCredentialRequest
	}

	effFormat := matchedCfg.Format
	if effFormat == "" {
		effFormat = CredentialFormatSDJWTVC
	}
	if reqFormat != "" && reqFormat != effFormat && !(effFormat == CredentialFormatSDJWTVC && reqFormat == SDJWTTypVC) {
		return nil, ErrInvalidCredentialRequest
	}
	if effFormat != CredentialFormatSDJWTVC && effFormat != SDJWTTypVC && effFormat != CredentialFormatMSOMDOC {
		return nil, ErrInvalidCredentialRequest
	}

	effectiveVCT := reqVCT
	if effectiveVCT == "" {
		effectiveVCT = matchedCfg.VCT
	}
	if matchedCfg.VCT != "" && effectiveVCT != matchedCfg.VCT {
		return nil, ErrInvalidCredentialRequest
	}

	effectiveDocType := reqDocType
	if effectiveDocType == "" {
		effectiveDocType = matchedCfg.DocType
	}
	if matchedCfg.DocType != "" && effectiveDocType != matchedCfg.DocType {
		return nil, ErrInvalidCredentialRequest
	}
	if effFormat == CredentialFormatMSOMDOC && effectiveDocType == "" {
		effectiveDocType = MDOCDefaultDocTypeMDL
	}

	// Check pre-authorized token configuration binding if present.
	s.mu.RLock()
	vciGrant := s.vciTokenGrants[tokenClaims.JWTID]
	s.mu.RUnlock()
	if vciGrant != nil && len(vciGrant.CredentialConfigurationIDs) > 0 {
		if !slices.Contains(vciGrant.CredentialConfigurationIDs, configID) {
			return nil, ErrInsufficientScope
		}
	}

	// Enforce optional RFC 9396 `openid_credential` RAR detail if present on token (or required by server).
	var matchedRAR *AuthorizationDetail
	hasAnyCredRAR := false
	for _, d := range tokenClaims.AuthorizationDetails {
		if d.Type != "openid_credential" {
			continue
		}
		hasAnyCredRAR = true
		if allowedCfgID, ok := d.Fields["credential_configuration_id"].(string); ok && allowedCfgID != "" && allowedCfgID != configID {
			continue
		}
		if allowedVCT, ok := d.Fields["vct"].(string); ok && allowedVCT != "" && effectiveVCT != "" && allowedVCT != effectiveVCT {
			continue
		}
		if allowedDocType, ok := d.Fields["doctype"].(string); ok && allowedDocType != "" && effectiveDocType != "" && allowedDocType != effectiveDocType {
			continue
		}
		cp := d.Clone()
		matchedRAR = &cp
		break
	}
	if s.cfg.RequireCredentialRAR && matchedRAR == nil {
		return nil, ErrInsufficientScope
	}
	if hasAnyCredRAR && matchedRAR == nil {
		return nil, ErrInsufficientScope
	}

	proofJWTs, err := extractRequestProofJWTs(req)
	if err != nil {
		return nil, err
	}

	now := s.now()
	maxSkew := s.cfg.DPoPMaxClockSkew
	if maxSkew <= 0 {
		maxSkew = 60 * time.Second
	}

	verifiedProofs := make([]*VerifiedVCIProof, 0, len(proofJWTs))
	if strictVCI10 || len(proofJWTs) > 1 || effFormat == CredentialFormatMSOMDOC {
		// Allow multiple distinct holder proofs inside a single `proofs.jwt` array to share one freshly burned c_nonce.
		localApprovedNonces := make(map[string]bool, len(proofJWTs))
		seenLocalJWTs := make(map[string]bool, len(proofJWTs))
		localConsume := func(nonce string) bool {
			if localApprovedNonces[nonce] {
				return true
			}
			if consumeNonce(nonce) {
				localApprovedNonces[nonce] = true
				return true
			}
			return false
		}
		for _, rawProof := range proofJWTs {
			if seenLocalJWTs[rawProof] {
				return nil, invalidVCIProofErr("duplicate proof JWT in proofs.jwt", nil)
			}
			seenLocalJWTs[rawProof] = true
			vp, pErr := verifyOpenID4VCIKeyProofAt(rawProof, s.cfg.Issuer, tokenClaims.ClientID, localConsume, now, maxSkew)
			if pErr != nil {
				return nil, pErr
			}
			verifiedProofs = append(verifiedProofs, vp)
		}
	} else {
		// Legacy /oauth/credential path: also support did:jwk if header.jwk is omitted, while preserving RS256 + ErrInvalidCredentialNonce compatibility.
		vp, pErr := verifyOpenID4VCIKeyProofAt(proofJWTs[0], s.cfg.Issuer, tokenClaims.ClientID, consumeNonce, now, maxSkew)
		if pErr != nil {
			if errors.Is(pErr, ErrInvalidCredentialNonce) {
				return nil, ErrInvalidCredentialNonce
			}
			holderJWK, legErr := s.VerifyOpenID4VCIProofJWT(proofJWTs[0], tokenClaims.ClientID)
			if legErr != nil {
				return nil, legErr
			}
			pubKey, _ := parseJWKToPublicKey(holderJWK)
			vp = &VerifiedVCIProof{
				HolderPublicJWK: holderJWK,
				HolderPublicKey: pubKey,
				Audience:        s.cfg.Issuer,
				IssuedAt:        now,
			}
		}
		verifiedProofs = append(verifiedProofs, vp)
	}

	resolved, err := s.resolveCredentialClaims(ctx, CredentialClaimsContext{
		Principal:                 principal,
		TokenClaims:               tokenClaims,
		CredentialConfigurationID: configID,
		Format:                    effFormat,
		VCT:                       effectiveVCT,
		DocType:                   effectiveDocType,
		AuthorizationDetail:       matchedRAR,
	})
	if err != nil {
		return nil, err
	}
	s.mergeOfferGrantIntoResolved(resolved, vciGrant, matchedCfg)

	isDeferred := req.Deferred || matchedCfg.Deferred || resolved.Deferred || (vciGrant != nil && vciGrant.Deferred)
	if isDeferred {
		txRand, err := randomBase64URL(24)
		if err != nil {
			return nil, err
		}
		txID := "tx_" + txRand
		txHash := sha256Hex("openid4vci-tx:" + txID)
		defTTL := s.cfg.DeferredCredentialTTL
		if defTTL <= 0 {
			defTTL = 15 * time.Minute
		}
		vp0 := verifiedProofs[0]
		defRec := &deferredCredentialRecord{
			TransactionID:             txID,
			TokenJTI:                  tokenClaims.JWTID,
			ClientID:                  tokenClaims.ClientID,
			Subject:                   tokenClaims.Subject,
			AccountID:                 tokenClaims.AccountID,
			TenantID:                  tokenClaims.TenantID,
			CredentialConfigurationID: configID,
			Format:                    effFormat,
			VCT:                       effectiveVCT,
			DocType:                   effectiveDocType,
			HolderPublicJWK:           maps.Clone(vp0.HolderPublicJWK),
			HolderPublicKey:           vp0.HolderPublicKey,
			Resolved:                  resolved,
			Ready:                     false,
			ReadyAt:                   resolved.DeferredReadyAt,
			ExpiresAt:                 now.Add(defTTL),
		}
		s.mu.Lock()
		s.deferredCreds[txHash] = defRec
		s.deferredOrder = append(s.deferredOrder, txHash)
		s.mu.Unlock()

		var nextNonce string
		var nextExp int64
		if emitFreshNonce {
			nextNonce, nextExp, _ = s.IssueCredentialNonce()
		}
		return &CredentialResponse{
			TransactionID:   txID,
			Interval:        5,
			CNonce:          nextNonce,
			CNonceExpiresIn: nextExp,
		}, nil
	}

	mintedCreds := make([]string, 0, len(verifiedProofs))
	for _, vp := range verifiedProofs {
		credStr, mErr := s.mintBoundVerifiableCredential(
			effFormat,
			effectiveVCT,
			effectiveDocType,
			tokenClaims.Subject,
			tokenClaims.TenantID,
			vp.HolderPublicJWK,
			vp.HolderPublicKey,
			resolved,
			now,
		)
		if mErr != nil {
			return nil, mErr
		}
		mintedCreds = append(mintedCreds, credStr)
	}

	var nextNonce string
	var nextExp int64
	if emitFreshNonce {
		nextNonce, nextExp, _ = s.IssueCredentialNonce()
	}

	resp := &CredentialResponse{
		Format:          effFormat,
		Credential:      mintedCreds[0],
		CNonce:          nextNonce,
		CNonceExpiresIn: nextExp,
	}
	if len(mintedCreds) > 1 {
		entries := make([]IssuedCredentialEntry, len(mintedCreds))
		for i, c := range mintedCreds {
			entries[i] = IssuedCredentialEntry{Credential: c}
		}
		resp.Credentials = entries
	}
	return resp, nil
}

func (s *OAuth2Server) mergeOfferGrantIntoResolved(
	resolved *ResolvedCredentialClaims,
	vciGrant *vciTokenGrantRecord,
	cfg OpenID4VCICredentialConfiguration,
) {
	if resolved == nil {
		return
	}
	if vciGrant != nil {
		if len(vciGrant.Claims) > 0 {
			if resolved.SelectiveClaims == nil {
				resolved.SelectiveClaims = make(map[string]any, len(vciGrant.Claims))
			}
			for k, v := range vciGrant.Claims {
				if _, exists := resolved.SelectiveClaims[k]; !exists {
					resolved.SelectiveClaims[k] = v
				}
			}
		}
		if len(vciGrant.MDOCNameSpaces) > 0 && len(resolved.MDOCNameSpaces) == 0 {
			resolved.MDOCNameSpaces = cloneMDOCNameSpaces(vciGrant.MDOCNameSpaces)
		}
		if vciGrant.Status != nil && resolved.Status == nil {
			stCopy := *vciGrant.Status
			resolved.Status = &stCopy
		}
	}
	if resolved.Status == nil && cfg.StatusListID != "" {
		base := strings.TrimRight(s.cfg.Issuer, "/")
		resolved.Status = &StatusListReference{
			URI: base + "/oauth/statuslist/" + cfg.StatusListID,
			Idx: cfg.StatusListIdx,
		}
	}
}

func (s *OAuth2Server) mintBoundVerifiableCredential(
	format string,
	effectiveVCT string,
	effectiveDocType string,
	subject string,
	tenantID string,
	holderJWK map[string]any,
	holderPubKey crypto.PublicKey,
	resolved *ResolvedCredentialClaims,
	now time.Time,
) (string, error) {
	ttl := s.cfg.CredentialTTL
	if resolved != nil && resolved.TTL > 0 {
		ttl = resolved.TTL
	}
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	credKID, _ := s.credentialPubJWK["kid"].(string)

	switch format {
	case CredentialFormatSDJWTVC, SDJWTTypVC:
		vctOut := effectiveVCT
		if resolved != nil && strings.TrimSpace(resolved.VCT) != "" {
			vctOut = strings.TrimSpace(resolved.VCT)
		}
		if vctOut == "" {
			vctOut = defaultCredentialVCT
		}
		var always map[string]any
		var selective map[string]any
		var decoy int
		var statusRef *StatusListReference
		if resolved != nil {
			always = resolved.AlwaysDisclosedClaims
			selective = resolved.SelectiveClaims
			decoy = resolved.DecoyCount
			statusRef = resolved.Status
		}
		return IssueSDJWT(s.credentialSigner, SDJWTIssueOptions{
			Issuer:                   s.cfg.Issuer,
			Subject:                  subject,
			VerifiableCredentialType: vctOut,
			IssuedAt:                 now,
			ExpiresAt:                now.Add(ttl),
			KID:                      credKID,
			Typ:                      format,
			Alg:                      s.credentialAlg,
			AlwaysDisclosedClaims:    always,
			SelectiveClaims:          selective,
			DecoyCount:               decoy,
			HolderPublicJWK:          holderJWK,
			Status:                   statusRef,
		})

	case CredentialFormatMSOMDOC:
		cryptoSigner, ok := s.credentialSigner.(crypto.Signer)
		if !ok || cryptoSigner == nil {
			return "", ErrInvalidMDOC
		}
		docType := effectiveDocType
		if resolved != nil && strings.TrimSpace(resolved.DocType) != "" {
			docType = strings.TrimSpace(resolved.DocType)
		}
		if docType == "" {
			docType = MDOCDefaultDocTypeMDL
		}
		var nsMap map[string]map[string]any
		var statusRef *StatusListReference
		if resolved != nil {
			nsMap = cloneMDOCNameSpaces(resolved.MDOCNameSpaces)
			statusRef = resolved.Status
		}
		if len(nsMap) == 0 {
			elems := make(map[string]any)
			if resolved != nil {
				for k, v := range resolved.AlwaysDisclosedClaims {
					elems[k] = v
				}
				for k, v := range resolved.SelectiveClaims {
					elems[k] = v
				}
			}
			if subject != "" {
				if _, exists := elems["document_number"]; !exists {
					elems["document_number"] = subject
				}
			}
			if tenantID != "" {
				if _, exists := elems["issuing_authority"]; !exists {
					elems["issuing_authority"] = tenantID
				}
			}
			if len(elems) == 0 {
				elems["resident"] = true
			}
			ns := MDOCDefaultNamespaceMDL
			if strings.HasSuffix(docType, ".mDL") {
				ns = strings.TrimSuffix(docType, ".mDL")
			}
			nsMap = map[string]map[string]any{ns: elems}
		}
		devKey := any(holderPubKey)
		if devKey == nil {
			devKey = holderJWK
		}
		_, encodedMDOC, err := IssueMDOC(MDOCIssueOptions{
			DocType:         docType,
			NameSpaces:      nsMap,
			IssuerSigner:    cryptoSigner,
			KeyID:           credKID,
			DevicePublicKey: devKey,
			SignedAt:        now,
			ValidFrom:       now,
			ValidUntil:      now.Add(ttl),
			Status:          statusRef,
		})
		return encodedMDOC, err

	default:
		return "", ErrInvalidCredentialRequest
	}
}

func writeOpenID4VCI10Error(s *OAuth2Server, w http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	body := map[string]any{
		"error":             "invalid_credential_request",
		"error_description": err.Error(),
	}
	switch {
	case errors.Is(err, ErrInvalidCredentialProof), errors.Is(err, ErrInvalidCredentialNonce):
		// OpenID4VCI 1.0 §7.2.2.1: invalid, expired, or replayed key proof / c_nonce returns "invalid_proof".
		body["error"] = "invalid_proof"
		if freshNonce, expIn, nErr := s.IssueCredentialNonce(); nErr == nil {
			body["c_nonce"] = freshNonce
			body["c_nonce_expires_in"] = expIn
		}
	case errors.Is(err, ErrIssuancePending):
		body["error"] = "issuance_pending"
		body["interval"] = int64(5)
	case errors.Is(err, ErrInvalidTransactionID):
		body["error"] = "invalid_transaction_id"
	case errors.Is(err, ErrInsufficientScope):
		status = http.StatusForbidden
		body["error"] = "insufficient_scope"
	case errors.Is(err, ErrInvalidToken), errors.Is(err, ErrUnauthenticated):
		status = http.StatusUnauthorized
		body["error"] = "invalid_token"
	}
	writeOAuthJSON(w, status, body)
}

// ============================================================================
// 2. RFC 8693 OAuth 2.0 Token Exchange (`urn:ietf:params:oauth:grant-type:token-exchange`)
// ============================================================================

// RFC 8693 grant type and token type URI constants.
const (
	GrantTypeTokenExchange = "urn:ietf:params:oauth:grant-type:token-exchange"
	TokenTypeAccessToken   = "urn:ietf:params:oauth:token-type:access_token"
	TokenTypeIDToken       = "urn:ietf:params:oauth:token-type:id_token"
	TokenTypeJWT           = "urn:ietf:params:oauth:token-type:jwt"
)

// DelegationActor represents one hop in an unrolled RFC 8693 §4.1 `act` delegation chain.
type DelegationActor struct {
	Subject  string `json:"sub"`
	ClientID string `json:"client_id,omitempty"`
}

// TokenExchangePolicy configures standalone RFC 8693 ExchangeToken and OAuth2Server token exchange behavior.
type TokenExchangePolicy struct {
	Issuer                string
	SigningKey            []byte
	AsymmetricSigner      any
	AsymmetricKID         string
	SubjectVerifyKey      any
	ActorVerifyKey        any
	ExpectedSubjectIssuer string
	ExpectedActorIssuer   string
	AllowImpersonation    bool
	RequireActorToken     bool
	AllowedAudiences      []string
	AllowedResources      []string
	AllowedTargetScopes   []string
	DefaultAudience       string
	IssuedTokenTTL        time.Duration
	CAEPStateCache        *CAEPStateCache
	RevocationChecker     func(jti, familyID, sub string) bool
	Now                   func() time.Time
}

// TokenExchangeResult represents the output of a standalone RFC 8693 ExchangeToken operation.
type TokenExchangeResult struct {
	AccessToken     string         `json:"access_token"`
	IssuedTokenType string         `json:"issued_token_type"`
	TokenType       string         `json:"token_type"`
	ExpiresIn       int64          `json:"expires_in"`
	Scope           string         `json:"scope,omitempty"`
	Audience        []string       `json:"-"`
	Claims          map[string]any `json:"-"`
}

type parsedExchangeToken struct {
	Typ           string
	Issuer        string
	Subject       string
	ClientID      string
	AccountID     string
	TenantID      string
	JWTID         string
	FamilyID      string
	SecurityEpoch int64
	ACR           string
	AuthTime      int64
	IssuedAt      int64
	ExpiresAt     int64
	Scopes        []string
	Audience      []string
	Act           map[string]any
	MayAct        map[string]any
	HasMayAct     bool
}

// ExtractDelegationChain unrolls nested RFC 8693 §4.1 `act` claims from outermost (current actor)
// to innermost (original delegate) into an ordered slice of DelegationActor entries.
func ExtractDelegationChain(actOrClaims map[string]any) []DelegationActor {
	if len(actOrClaims) == 0 {
		return nil
	}
	cur, ok := actOrClaims["act"].(map[string]any)
	if !ok {
		if _, hasSub := actOrClaims["sub"].(string); hasSub {
			cur = actOrClaims
		}
	}
	var chain []DelegationActor
	for depth := 0; cur != nil && depth < 32; depth++ {
		sub, _ := cur["sub"].(string)
		cid, _ := cur["client_id"].(string)
		sub = strings.TrimSpace(sub)
		cid = strings.TrimSpace(cid)
		if sub == "" && cid == "" {
			break
		}
		chain = append(chain, DelegationActor{
			Subject:  sub,
			ClientID: cid,
		})
		next, ok := cur["act"].(map[string]any)
		if !ok {
			break
		}
		cur = next
	}
	return chain
}

// IssueDelegatableSubjectToken is a helper for minting an HS256 or asymmetric JWT carrying an optional
// RFC 8693 §4.4 `may_act` authorization constraint (`{"sub": ..., "client_id": ...}`) for tests and standalone gateways.
func (s *OAuth2Server) MintSubjectTokenWithMayAct(
	subject, clientID, scope string,
	mayAct map[string]any,
	ttl time.Duration,
) (string, error) {
	now := s.now()
	if ttl <= 0 {
		ttl = s.cfg.AccessTokenTTL
	}
	jtiHex, err := randomHexID(16)
	if err != nil {
		return "", err
	}
	jti := "at_" + jtiHex
	scopes := strings.Fields(scope)
	claims := AccessTokenClaims{
		Issuer:    s.cfg.Issuer,
		Subject:   strings.TrimSpace(subject),
		Audience:  []string{s.cfg.DefaultAudience},
		ClientID:  strings.TrimSpace(clientID),
		AccountID: strings.TrimSpace(subject),
		GrantType: GrantTypeAuthorizationCode,
		Scope:     strings.Join(scopes, " "),
		Scopes:    scopes,
		JWTID:     jti,
		MayAct:    cloneNestedMapAny(mayAct),
		IssuedAt:  now.Unix(),
		NotBefore: now.Unix(),
		ExpiresAt: now.Add(ttl).Unix(),
	}
	rawJWT, err := s.signAccessTokenJWT(claims)
	if err != nil {
		return "", err
	}
	tokHash := sha256Hex("oauth2-at:" + rawJWT)
	s.mu.Lock()
	s.accessByJTI[jti] = &accessTokenRecord{
		JTI:       jti,
		TokenHash: tokHash,
		GrantType: claims.GrantType,
		ClientID:  claims.ClientID,
		AccountID: claims.AccountID,
		Issuer:    claims.Issuer,
		Audience:  slices.Clone(claims.Audience),
		Scopes:    slices.Clone(scopes),
		IssuedAt:  now,
		ExpiresAt: now.Add(ttl),
	}
	s.accessByHash[tokHash] = jti
	s.mu.Unlock()
	return rawJWT, nil
}

// ExchangeToken executes standalone RFC 8693 OAuth 2.0 Token Exchange, validating `subject_token`
// (and optional `actor_token`), enforcing `may_act`, nested `act` delegation provenance, and
// zero-privilege-escalation scope/audience downscoping.
func ExchangeToken(req TokenExchangeRequest, policy TokenExchangePolicy) (*TokenExchangeResult, error) {
	if gt := strings.TrimSpace(req.GrantType); gt != "" && gt != GrantTypeTokenExchange {
		return nil, ErrUnsupportedGrantType
	}
	now := time.Now().UTC()
	if policy.Now != nil {
		now = policy.Now().UTC()
	}

	issuer := strings.TrimSpace(policy.Issuer)
	if issuer == "" {
		issuer = "https://auth.rawgo.local"
	}
	if len(policy.SigningKey) == 0 && policy.AsymmetricSigner == nil {
		return nil, errors.New("auth: TokenExchangePolicy requires SigningKey (>=32 bytes) or AsymmetricSigner")
	}
	if len(policy.SigningKey) > 0 && len(policy.SigningKey) < 32 && policy.AsymmetricSigner == nil {
		return nil, errors.New("auth: TokenExchangePolicy SigningKey must be at least 32 bytes")
	}

	reqTokType := strings.TrimSpace(req.RequestedTokenType)
	if reqTokType != "" && reqTokType != TokenTypeAccessToken && reqTokType != TokenTypeJWT {
		return nil, ErrInvalidGrant
	}

	subjVerifyKey := policy.SubjectVerifyKey
	if subjVerifyKey == nil {
		subjVerifyKey = policy.SigningKey
	}
	expSubjIss := strings.TrimSpace(policy.ExpectedSubjectIssuer)
	if expSubjIss == "" {
		expSubjIss = issuer
	}

	subjParsed, err := verifyExchangeInputToken(
		req.SubjectToken,
		req.SubjectTokenType,
		subjVerifyKey,
		expSubjIss,
		policy.RevocationChecker,
		policy.CAEPStateCache,
		now,
	)
	if err != nil {
		return nil, err
	}

	var newAct map[string]any
	rawActorToken := strings.TrimSpace(req.ActorToken)
	callerClientID := strings.TrimSpace(req.ClientID)

	if rawActorToken != "" {
		actorVerifyKey := policy.ActorVerifyKey
		if actorVerifyKey == nil {
			actorVerifyKey = subjVerifyKey
		}
		expActorIss := strings.TrimSpace(policy.ExpectedActorIssuer)
		if expActorIss == "" {
			expActorIss = expSubjIss
		}
		actorParsed, err := verifyExchangeInputToken(
			rawActorToken,
			req.ActorTokenType,
			actorVerifyKey,
			expActorIss,
			policy.RevocationChecker,
			policy.CAEPStateCache,
			now,
		)
		if err != nil {
			return nil, err
		}

		actorSub := actorParsed.Subject
		actorClientID := actorParsed.ClientID
		if callerClientID != "" {
			if actorClientID != "" && actorClientID != callerClientID && actorSub != callerClientID {
				return nil, ErrAccessDenied
			}
			actorClientID = callerClientID
		}
		if actorSub == "" {
			actorSub = actorClientID
		}
		if actorSub == "" {
			return nil, ErrInvalidGrant
		}

		if subjParsed.HasMayAct {
			if err := verifyMayActConstraint(subjParsed.MayAct, actorSub, actorClientID); err != nil {
				return nil, err
			}
		}

		newAct = map[string]any{
			"sub": actorSub,
		}
		if actorClientID != "" {
			newAct["client_id"] = actorClientID
		}
		if len(subjParsed.Act) > 0 {
			newAct["act"] = cloneNestedMapAny(subjParsed.Act)
		}
	} else {
		if policy.RequireActorToken || !policy.AllowImpersonation {
			return nil, ErrAccessDenied
		}
		if subjParsed.HasMayAct {
			if err := verifyMayActConstraint(subjParsed.MayAct, callerClientID, callerClientID); err != nil {
				return nil, err
			}
		}
		if len(subjParsed.Act) > 0 {
			newAct = cloneNestedMapAny(subjParsed.Act)
		}
	}

	// Zero-Privilege-Escalation Downscoping: requested scopes MUST be a subset of subject_token scopes
	// (and, when policy.AllowedTargetScopes is configured, also within AllowedTargetScopes).
	var issuedScopes []string
	if len(req.Scopes) == 0 {
		if len(policy.AllowedTargetScopes) > 0 {
			for _, sc := range subjParsed.Scopes {
				if slices.Contains(policy.AllowedTargetScopes, sc) {
					issuedScopes = append(issuedScopes, sc)
				}
			}
		} else {
			issuedScopes = slices.Clone(subjParsed.Scopes)
		}
	} else {
		for _, rawSc := range req.Scopes {
			sc := strings.TrimSpace(rawSc)
			if sc == "" {
				continue
			}
			if !slices.Contains(subjParsed.Scopes, sc) {
				return nil, ErrInvalidScope
			}
			if len(policy.AllowedTargetScopes) > 0 && !slices.Contains(policy.AllowedTargetScopes, sc) {
				return nil, ErrInvalidScope
			}
			if !slices.Contains(issuedScopes, sc) {
				issuedScopes = append(issuedScopes, sc)
			}
		}
	}

	// Target Audience / Resource binding (RFC 8693 §2.1 / RFC 8707).
	var targetAudiences []string
	if rawRes := strings.TrimSpace(req.Resource); rawRes != "" {
		resURL, uErr := url.Parse(rawRes)
		if uErr != nil || resURL.Scheme == "" || resURL.Host == "" || resURL.Fragment != "" {
			return nil, ErrInvalidTarget
		}
		if len(policy.AllowedResources) > 0 && !slices.Contains(policy.AllowedResources, rawRes) {
			return nil, ErrInvalidTarget
		}
		if len(policy.AllowedAudiences) > 0 && len(policy.AllowedResources) == 0 && !slices.Contains(policy.AllowedAudiences, rawRes) {
			return nil, ErrInvalidTarget
		}
		targetAudiences = append(targetAudiences, rawRes)
	}
	if rawAud := strings.TrimSpace(req.Audience); rawAud != "" {
		if len(policy.AllowedAudiences) > 0 && !slices.Contains(policy.AllowedAudiences, rawAud) {
			return nil, ErrInvalidTarget
		}
		if !slices.Contains(targetAudiences, rawAud) {
			targetAudiences = append(targetAudiences, rawAud)
		}
	}
	if len(targetAudiences) == 0 {
		defAud := strings.TrimSpace(policy.DefaultAudience)
		if defAud == "" {
			defAud = issuer
		}
		if len(policy.AllowedAudiences) > 0 && !slices.Contains(policy.AllowedAudiences, defAud) {
			return nil, ErrInvalidTarget
		}
		targetAudiences = []string{defAud}
	}

	ttl := policy.IssuedTokenTTL
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	exp := now.Add(ttl)
	// Never outlive the underlying subject_token expiration!
	if subjParsed.ExpiresAt > 0 && exp.Unix() > subjParsed.ExpiresAt {
		if subjParsed.ExpiresAt <= now.Unix() {
			return nil, ErrInvalidGrant
		}
		exp = time.Unix(subjParsed.ExpiresAt, 0).UTC()
	}
	expiresIn := exp.Unix() - now.Unix()
	if expiresIn <= 0 {
		return nil, ErrInvalidGrant
	}

	jtiHex, err := randomHexID(16)
	if err != nil {
		return nil, err
	}
	jti := "at_tx_" + jtiHex
	effClientID := callerClientID
	if effClientID == "" {
		effClientID = subjParsed.ClientID
	}
	var cnf *AccessTokenConfirmation
	if strings.TrimSpace(req.DPoPJKT) != "" || strings.TrimSpace(req.CertThumbprint) != "" {
		cnf = &AccessTokenConfirmation{
			JKT:     strings.TrimSpace(req.DPoPJKT),
			X5TS256: strings.TrimSpace(req.CertThumbprint),
		}
	}

	atClaims := AccessTokenClaims{
		Issuer:        issuer,
		Subject:       subjParsed.Subject,
		Audience:      slices.Clone(targetAudiences),
		ClientID:      effClientID,
		AccountID:     subjParsed.AccountID,
		TenantID:      subjParsed.TenantID,
		GrantType:     GrantTypeTokenExchange,
		Scope:         strings.Join(issuedScopes, " "),
		Scopes:        slices.Clone(issuedScopes),
		JWTID:         jti,
		FamilyID:      subjParsed.FamilyID,
		SecurityEpoch: subjParsed.SecurityEpoch,
		ACR:           subjParsed.ACR,
		AuthTime:      subjParsed.AuthTime,
		Act:           newAct,
		Confirmation:  cnf,
		IssuedAt:      now.Unix(),
		NotBefore:     now.Unix(),
		ExpiresAt:     exp.Unix(),
	}

	var mintedJWT string
	if policy.AsymmetricSigner != nil {
		alg, err := resolveAsymmetricSigningAlg(policy.AsymmetricSigner, "")
		if err != nil {
			return nil, err
		}
		hdr := map[string]any{
			"alg": alg,
			"typ": "at+jwt",
		}
		if strings.TrimSpace(policy.AsymmetricKID) != "" {
			hdr["kid"] = strings.TrimSpace(policy.AsymmetricKID)
		}
		rawBytes, _ := json.Marshal(atClaims)
		var payMap map[string]any
		_ = json.Unmarshal(rawBytes, &payMap)
		mintedJWT, err = signCompactAsymmetricJWS(hdr, payMap, alg, policy.AsymmetricSigner)
		if err != nil {
			return nil, err
		}
	} else {
		hdrJSON := []byte(`{"alg":"HS256","typ":"at+jwt"}`)
		payJSON, err := json.Marshal(atClaims)
		if err != nil {
			return nil, err
		}
		signingInput := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(payJSON)
		mac := hmac.New(sha256.New, policy.SigningKey)
		_, _ = mac.Write([]byte(signingInput))
		mintedJWT = signingInput + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	}

	var claimMap map[string]any
	rawClaimsBytes, _ := json.Marshal(atClaims)
	_ = json.Unmarshal(rawClaimsBytes, &claimMap)

	tokType := "Bearer"
	if strings.TrimSpace(req.DPoPJKT) != "" {
		tokType = "DPoP"
	}
	return &TokenExchangeResult{
		AccessToken:     mintedJWT,
		IssuedTokenType: TokenTypeAccessToken,
		TokenType:       tokType,
		ExpiresIn:       expiresIn,
		Scope:           strings.Join(issuedScopes, " "),
		Audience:        targetAudiences,
		Claims:          claimMap,
	}, nil
}

func (s *OAuth2Server) exchangeTokenRFC8693(ctx context.Context, req TokenExchangeRequest) (*TokenResponse, error) {
	cl, err := s.authenticateClient(ctx, req.ClientID, req.ClientSecret, req.ClientCertificate, GrantTypeTokenExchange, false)
	if err != nil {
		return nil, err
	}
	effectiveCertThumb, err := s.resolveTokenCertThumbprint(ctx, cl, req.ClientCertificate, req.CertThumbprint)
	if err != nil {
		return nil, err
	}
	if cl.RequireDPoP && strings.TrimSpace(req.DPoPJKT) == "" {
		return nil, ErrDPoPRequired
	}

	var pol TokenExchangePolicy
	if s.cfg.TokenExchangePolicy != nil {
		pol = *s.cfg.TokenExchangePolicy
	}
	pol.Issuer = s.cfg.Issuer
	pol.SigningKey = s.signingKey
	pol.AsymmetricSigner = nil // OAuth2Server access tokens use s.signingKey ("at+jwt") for VerifyAccessToken/IntrospectToken interoperability
	if pol.SubjectVerifyKey == nil {
		pol.SubjectVerifyKey = s.signingKey
	}
	if pol.DefaultAudience == "" {
		pol.DefaultAudience = s.cfg.DefaultAudience
	}
	if len(pol.AllowedAudiences) == 0 && len(cl.Audiences) > 0 {
		pol.AllowedAudiences = slices.Clone(cl.Audiences)
	}
	if pol.IssuedTokenTTL <= 0 {
		if s.cfg.AccessTokenTTL > 0 && s.cfg.AccessTokenTTL < 5*time.Minute {
			pol.IssuedTokenTTL = s.cfg.AccessTokenTTL
		} else {
			pol.IssuedTokenTTL = 5 * time.Minute
		}
	}
	if pol.CAEPStateCache == nil {
		pol.CAEPStateCache = s.caepCache
	}
	pol.Now = s.cfg.Clock
	pol.RevocationChecker = func(jti, familyID, _ string) bool {
		if jti == "" {
			return false
		}
		s.mu.RLock()
		rec, exists := s.accessByJTI[jti]
		rev := (exists && rec.Revoked) || (familyID != "" && !s.revokedFamilies[familyID].IsZero())
		s.mu.RUnlock()
		return rev
	}

	req.ClientID = cl.ClientID
	req.CertThumbprint = effectiveCertThumb

	res, err := ExchangeToken(req, pol)
	if err != nil {
		return nil, err
	}

	// Register minted exchanged access token in OAuth2Server state so VerifyAccessToken & IntrospectToken validate it!
	parsedAT, err := s.parseAndVerifyAccessTokenJWT(res.AccessToken)
	if err != nil {
		return nil, err
	}
	now := s.now()
	tokHash := sha256Hex("oauth2-at:" + res.AccessToken)
	s.mu.Lock()
	s.accessByJTI[parsedAT.JWTID] = &accessTokenRecord{
		JTI:            parsedAT.JWTID,
		TokenHash:      tokHash,
		FamilyID:       parsedAT.FamilyID,
		GrantType:      GrantTypeTokenExchange,
		ClientID:       parsedAT.ClientID,
		AccountID:      parsedAT.AccountID,
		TenantID:       parsedAT.TenantID,
		Issuer:         parsedAT.Issuer,
		Audience:       slices.Clone(parsedAT.Audience),
		Scopes:         slices.Clone(parsedAT.Scopes),
		DPoPJKT:        req.DPoPJKT,
		CertThumbprint: effectiveCertThumb,
		ACR:            parsedAT.ACR,
		AuthTime:       parsedAT.AuthTime,
		SecurityEpoch:  parsedAT.SecurityEpoch,
		IssuedAt:       now,
		ExpiresAt:      time.Unix(parsedAT.ExpiresAt, 0).UTC(),
	}
	s.accessByHash[tokHash] = parsedAT.JWTID
	if parsedAT.FamilyID != "" {
		s.familyAccess[parsedAT.FamilyID] = append(s.familyAccess[parsedAT.FamilyID], parsedAT.JWTID)
	}
	s.mu.Unlock()

	return &TokenResponse{
		AccessToken:     res.AccessToken,
		IssuedTokenType: res.IssuedTokenType,
		TokenType:       res.TokenType,
		ExpiresIn:       res.ExpiresIn,
		Scope:           res.Scope,
	}, nil
}

func verifyExchangeInputToken(
	rawToken string,
	rawTokenType string,
	verifyKey any,
	expectedIssuer string,
	revocationChecker func(jti, familyID, sub string) bool,
	caepCache *CAEPStateCache,
	now time.Time,
) (*parsedExchangeToken, error) {
	trimmed := strings.TrimSpace(rawToken)
	tokType := strings.TrimSpace(rawTokenType)
	if trimmed == "" || len(trimmed) > 16384 {
		return nil, ErrInvalidGrant
	}
	if tokType != TokenTypeAccessToken && tokType != TokenTypeIDToken && tokType != TokenTypeJWT {
		return nil, ErrInvalidGrant
	}
	parts := strings.Split(trimmed, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return nil, ErrInvalidGrant
	}

	hdrBytes, err := decodeStrictBase64URL(parts[0])
	if err != nil {
		return nil, ErrInvalidGrant
	}
	var hdr struct {
		Alg  string   `json:"alg"`
		Typ  string   `json:"typ"`
		KID  string   `json:"kid"`
		Crit []string `json:"crit"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil || len(hdr.Crit) > 0 {
		return nil, ErrInvalidGrant
	}

	normTyp := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(hdr.Typ)), "application/")
	// Never accept SETs, DPoP proofs, Key-Binding JWTs, or VCI proofs as RFC 8693 subject/actor tokens!
	switch normTyp {
	case SecurityEventTokenTyp, "dpop+jwt", SDJWTKeyBindTyp, OpenID4VCIProofJWTType, StatusListJWTTyp:
		return nil, ErrInvalidGrant
	}
	if tokType == TokenTypeIDToken && normTyp == "at+jwt" {
		return nil, ErrInvalidGrant
	}
	if tokType == TokenTypeAccessToken && normTyp != "at+jwt" && normTyp != "jwt" && normTyp != "" {
		return nil, ErrInvalidGrant
	}

	sigBytes, err := decodeStrictBase64URL(parts[2])
	if err != nil || len(sigBytes) == 0 {
		return nil, ErrInvalidGrant
	}
	signingInput := []byte(parts[0] + "." + parts[1])

	switch hdr.Alg {
	case "HS256":
		secret, ok := verifyKey.([]byte)
		if !ok || len(secret) < 32 {
			return nil, ErrInvalidGrant
		}
		mac := hmac.New(sha256.New, secret)
		_, _ = mac.Write(signingInput)
		if subtle.ConstantTimeCompare(sigBytes, mac.Sum(nil)) != 1 {
			return nil, ErrInvalidGrant
		}
	case "ES256", "EdDSA", "RS256":
		if !verifyWithIssuerKeyMaterial(verifyKey, hdr.Alg, hdr.KID, signingInput, sigBytes) {
			return nil, ErrInvalidGrant
		}
	default:
		return nil, ErrInvalidGrant
	}

	payBytes, err := decodeStrictBase64URL(parts[1])
	if err != nil {
		return nil, ErrInvalidGrant
	}
	dec := json.NewDecoder(bytes.NewReader(payBytes))
	dec.UseNumber()
	claims, err := decodeStrictRARObject(dec, 1)
	if err != nil {
		return nil, ErrInvalidGrant
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, ErrInvalidGrant
	}

	iss, _ := claims["iss"].(string)
	iss = strings.TrimSpace(iss)
	if iss == "" {
		return nil, ErrInvalidGrant
	}
	if expectedIssuer != "" && subtle.ConstantTimeCompare([]byte(iss), []byte(expectedIssuer)) != 1 {
		return nil, ErrInvalidGrant
	}

	sub, _ := claims["sub"].(string)
	sub = strings.TrimSpace(sub)
	if sub == "" {
		return nil, ErrInvalidGrant
	}

	expVal, okExp := jsonInt64(claims["exp"])
	if !okExp || now.Unix() >= expVal {
		return nil, ErrInvalidGrant
	}
	if rawNbf, hasNbf := claims["nbf"]; hasNbf && rawNbf != nil {
		nbfVal, okNbf := jsonInt64(rawNbf)
		if !okNbf || now.Unix() < nbfVal {
			return nil, ErrInvalidGrant
		}
	}
	iatVal, _ := jsonInt64(claims["iat"])
	authTimeVal, _ := jsonInt64(claims["auth_time"])
	epochVal, _ := jsonInt64(claims["epoch"])
	jti, _ := claims["jti"].(string)
	fid, _ := claims["fid"].(string)
	cid, _ := claims["client_id"].(string)
	acctID, _ := claims["account_id"].(string)
	tenantID, _ := claims["tenant_id"].(string)
	acr, _ := claims["acr"].(string)
	audList, _ := parseJARStringOrArrayClaim(claims["aud"])
	if cid == "" && tokType == TokenTypeIDToken && len(audList) == 1 {
		cid = audList[0]
	}

	var scopes []string
	if rawScope, ok := claims["scope"].(string); ok && strings.TrimSpace(rawScope) != "" {
		scopes = strings.Fields(rawScope)
	} else if rawScp, ok := claims["scp"].([]any); ok {
		for _, item := range rawScp {
			if sStr, ok := item.(string); ok && strings.TrimSpace(sStr) != "" {
				scopes = append(scopes, strings.TrimSpace(sStr))
			}
		}
	}

	var priorAct map[string]any
	if rawAct, hasAct := claims["act"]; hasAct && rawAct != nil {
		actObj, ok := rawAct.(map[string]any)
		if !ok {
			return nil, ErrInvalidGrant
		}
		priorAct = cloneNestedMapAny(actObj)
	}

	var mayAct map[string]any
	hasMayAct := false
	if rawMayAct, exists := claims["may_act"]; exists && rawMayAct != nil {
		hasMayAct = true
		maObj, ok := rawMayAct.(map[string]any)
		if !ok {
			return nil, ErrAccessDenied
		}
		mayAct = cloneNestedMapAny(maObj)
	}

	if revocationChecker != nil && revocationChecker(jti, fid, sub) {
		return nil, ErrInvalidGrant
	}
	if caepCache != nil {
		if err := caepCache.CheckAccessTokenClaims(&AccessTokenClaims{
			Issuer:    iss,
			Subject:   sub,
			ClientID:  cid,
			AccountID: acctID,
			JWTID:     jti,
			FamilyID:  fid,
			ACR:       acr,
			AuthTime:  authTimeVal,
			IssuedAt:  iatVal,
			ExpiresAt: expVal,
		}); err != nil {
			return nil, ErrInvalidGrant
		}
	}

	return &parsedExchangeToken{
		Typ:           normTyp,
		Issuer:        iss,
		Subject:       sub,
		ClientID:      strings.TrimSpace(cid),
		AccountID:     strings.TrimSpace(acctID),
		TenantID:      strings.TrimSpace(tenantID),
		JWTID:         strings.TrimSpace(jti),
		FamilyID:      strings.TrimSpace(fid),
		SecurityEpoch: epochVal,
		ACR:           strings.TrimSpace(acr),
		AuthTime:      authTimeVal,
		IssuedAt:      iatVal,
		ExpiresAt:     expVal,
		Scopes:        scopes,
		Audience:      audList,
		Act:           priorAct,
		MayAct:        mayAct,
		HasMayAct:     hasMayAct,
	}, nil
}

func verifyMayActConstraint(mayAct map[string]any, actorSub, actorClientID string) error {
	if len(mayAct) == 0 {
		return ErrAccessDenied
	}
	reqSub, hasSub := mayAct["sub"].(string)
	reqCID, hasCID := mayAct["client_id"].(string)
	reqSub = strings.TrimSpace(reqSub)
	reqCID = strings.TrimSpace(reqCID)
	if !hasSub && !hasCID {
		return ErrAccessDenied
	}
	if reqSub == "" && reqCID == "" {
		return ErrAccessDenied
	}
	if reqSub != "" {
		if len(actorSub) != len(reqSub) || subtle.ConstantTimeCompare([]byte(actorSub), []byte(reqSub)) != 1 {
			return ErrAccessDenied
		}
	}
	if reqCID != "" {
		if len(actorClientID) != len(reqCID) || subtle.ConstantTimeCompare([]byte(actorClientID), []byte(reqCID)) != 1 {
			return ErrAccessDenied
		}
	}
	return nil
}

// ============================================================================
// 3. OpenID Shared Signals Framework (SSF) & CAEP 1.0 (`secevent+jwt` RFC 8417)
// ============================================================================

// RFC 8417 Security Event Token and OpenID CAEP 1.0 event URI constants.
const (
	SecurityEventTokenTyp       = "secevent+jwt"
	SecurityEventTokenMediaType = "application/secevent+jwt"

	CAEPEventSessionRevoked         = "https://schemas.openid.net/secevent/caep/event-type/session-revoked"
	CAEPEventTokenClaimsChange      = "https://schemas.openid.net/secevent/caep/event-type/token-claims-change"
	CAEPEventCredentialChange       = "https://schemas.openid.net/secevent/caep/event-type/credential-change"
	CAEPEventAssuranceLevelChange   = "https://schemas.openid.net/secevent/caep/event-type/assurance-level-change"
	CAEPEventDeviceComplianceChange = "https://schemas.openid.net/secevent/caep/event-type/device-compliance-change"

	RISCEventAccountDisabled      = "https://schemas.openid.net/secevent/risc/event-type/account-disabled"
	RISCEventAccountEnabled       = "https://schemas.openid.net/secevent/risc/event-type/account-enabled"
	RISCEventAccountPurged        = "https://schemas.openid.net/secevent/risc/event-type/account-purged"
	RISCEventCredentialCompromise = "https://schemas.openid.net/secevent/risc/event-type/credential-compromise"
	RISCEventSessionsRevoked      = "https://schemas.openid.net/secevent/risc/event-type/sessions-revoked"

	SSFDeliveryMethodPush = "https://schemas.openid.net/secevent/risc/delivery-method/push"
	SSFDeliveryMethodPoll = "https://schemas.openid.net/secevent/risc/delivery-method/poll"
)

// SETSubjectID represents an RFC 9493 / OpenID SSF `sub_id` Subject Identifier claim.
// Supported `Format` values: `"iss_sub"`, `"opaque"`, `"email"`, `"session_id"`, `"scim"`, `"uri"`.
type SETSubjectID struct {
	Format    string `json:"format"`
	Iss       string `json:"iss,omitempty"`
	Sub       string `json:"sub,omitempty"`
	ID        string `json:"id,omitempty"`
	Email     string `json:"email,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	URI       string `json:"uri,omitempty"`
}

// SETIssueOptions configures IssueSecurityEventToken (RFC 8417 `secevent+jwt`).
type SETIssueOptions struct {
	Signer         any
	KID            string
	Alg            string
	Issuer         string
	Audience       []string
	TargetAudience string
	JWTID          string
	IssuedAt       time.Time
	TimeOfEvent    *int64
	TransactionID  string
	SubjectID      SETSubjectID
	Subject        string
	Events         map[string]map[string]any
	ExpiresAt      *time.Time // Omitted by default per RFC 8417 §2.2
}

// SETVerifyOptions configures VerifySecurityEventToken.
type SETVerifyOptions struct {
	VerificationKey  any
	ExpectedIssuer   string
	ExpectedAudience string
	AllowExpClaim    bool
	ReplayCache      *DPoPReplayCache
	ClockSkew        time.Duration
	Now              func() time.Time
}

// VerifiedSecurityEventToken contains the verified claims of an RFC 8417 `secevent+jwt`.
type VerifiedSecurityEventToken struct {
	JWTID         string                    `json:"jti"`
	Issuer        string                    `json:"iss"`
	Audience      []string                  `json:"aud"`
	IssuedAt      time.Time                 `json:"iat"`
	TimeOfEvent   *int64                    `json:"toe,omitempty"`
	TransactionID string                    `json:"txn,omitempty"`
	SubjectID     SETSubjectID              `json:"sub_id"`
	Subject       string                    `json:"sub,omitempty"`
	Events        map[string]map[string]any `json:"events"`
	RawClaims     map[string]any            `json:"-"`
}

// IssueSecurityEventToken signs an RFC 8417 compliant `secevent+jwt` Security Event Token,
// omitting `exp` by default per RFC 8417 §2.2 so SETs can never be replayed as access or ID tokens.
func IssueSecurityEventToken(opts SETIssueOptions) (string, error) {
	if opts.Signer == nil {
		return "", ErrInvalidSecurityEventToken
	}
	alg, err := resolveAsymmetricSigningAlg(opts.Signer, opts.Alg)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidSecurityEventToken, err)
	}
	iss := strings.TrimSpace(opts.Issuer)
	if iss == "" {
		return "", fmt.Errorf("%w: iss is required", ErrInvalidSecurityEventToken)
	}

	aud := slices.Clone(opts.Audience)
	if len(aud) == 0 && strings.TrimSpace(opts.TargetAudience) != "" {
		aud = []string{strings.TrimSpace(opts.TargetAudience)}
	}
	cleanAud := make([]string, 0, len(aud))
	for _, a := range aud {
		if t := strings.TrimSpace(a); t != "" && !slices.Contains(cleanAud, t) {
			cleanAud = append(cleanAud, t)
		}
	}
	if len(cleanAud) == 0 {
		return "", fmt.Errorf("%w: aud is required", ErrInvalidSecurityEventToken)
	}

	subIDMap, err := normalizeAndValidateSETSubjectID(opts.SubjectID)
	if err != nil && strings.TrimSpace(opts.Subject) == "" {
		return "", err
	}
	if len(opts.Events) == 0 {
		return "", fmt.Errorf("%w: events map must not be empty", ErrInvalidSecurityEventToken)
	}
	eventsPayload := make(map[string]any, len(opts.Events))
	for evtURI, evtBody := range opts.Events {
		trimmedURI := strings.TrimSpace(evtURI)
		if trimmedURI == "" {
			return "", fmt.Errorf("%w: empty event URI", ErrInvalidSecurityEventToken)
		}
		if evtBody == nil {
			eventsPayload[trimmedURI] = map[string]any{}
		} else {
			eventsPayload[trimmedURI] = cloneNestedMapAny(evtBody)
		}
	}

	jti := strings.TrimSpace(opts.JWTID)
	if jti == "" {
		rnd, err := randomHexID(16)
		if err != nil {
			return "", err
		}
		jti = "set_" + rnd
	}
	iat := opts.IssuedAt
	if iat.IsZero() {
		iat = time.Now().UTC()
	} else {
		iat = iat.UTC()
	}

	payload := map[string]any{
		"iss":    iss,
		"jti":    jti,
		"iat":    iat.Unix(),
		"events": eventsPayload,
	}
	if len(cleanAud) == 1 {
		payload["aud"] = cleanAud[0]
	} else {
		payload["aud"] = cleanAud
	}
	if txn := strings.TrimSpace(opts.TransactionID); txn != "" {
		payload["txn"] = txn
	}
	if opts.TimeOfEvent != nil {
		payload["toe"] = *opts.TimeOfEvent
	}
	if len(subIDMap) > 0 {
		payload["sub_id"] = subIDMap
	}
	if sub := strings.TrimSpace(opts.Subject); sub != "" {
		payload["sub"] = sub
	}
	if opts.ExpiresAt != nil {
		payload["exp"] = opts.ExpiresAt.UTC().Unix()
	}

	kid := strings.TrimSpace(opts.KID)
	if kid == "" {
		if pubJWK, _, kErr := publicJWKFromSignerOrVerifier(opts.Signer, ""); kErr == nil {
			kid, _ = pubJWK["kid"].(string)
		}
	}
	header := map[string]any{
		"alg": alg,
		"typ": SecurityEventTokenTyp,
	}
	if kid != "" {
		header["kid"] = kid
	}
	return signCompactAsymmetricJWS(header, payload, alg, opts.Signer)
}

// VerifySecurityEventToken validates an RFC 8417 `secevent+jwt` token, strictly rejecting
// regular OAuth access tokens (`at+jwt`) and OIDC ID tokens (`JWT`), `"none"`/`HS*` algorithms,
// unexpected `exp` claims (unless `AllowExpClaim` is set), and replayed `jti` identifiers.
func VerifySecurityEventToken(tokenStr string, opts SETVerifyOptions) (*VerifiedSecurityEventToken, error) {
	trimmed := strings.TrimSpace(tokenStr)
	if trimmed == "" || len(trimmed) > 32768 || strings.ContainsAny(trimmed, " \t\r\n") {
		return nil, ErrInvalidSecurityEventToken
	}
	parts := strings.Split(trimmed, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return nil, ErrInvalidSecurityEventToken
	}

	hdrBytes, err := decodeStrictBase64URL(parts[0])
	if err != nil {
		return nil, ErrInvalidSecurityEventToken
	}
	var hdr struct {
		Alg  string   `json:"alg"`
		Typ  string   `json:"typ"`
		KID  string   `json:"kid"`
		Crit []string `json:"crit"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil || len(hdr.Crit) > 0 {
		return nil, ErrInvalidSecurityEventToken
	}

	typ := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(hdr.Typ)), "application/")
	if typ != SecurityEventTokenTyp {
		return nil, fmt.Errorf("%w: typ must be secevent+jwt", ErrInvalidSecurityEventToken)
	}
	if hdr.Alg != "ES256" && hdr.Alg != "EdDSA" && hdr.Alg != "RS256" {
		return nil, fmt.Errorf("%w: unsupported SET signing alg", ErrInvalidSecurityEventToken)
	}

	sigBytes, err := decodeStrictBase64URL(parts[2])
	if err != nil || len(sigBytes) == 0 {
		return nil, ErrInvalidSecurityEventToken
	}
	if !verifyWithIssuerKeyMaterial(opts.VerificationKey, hdr.Alg, hdr.KID, []byte(parts[0]+"."+parts[1]), sigBytes) {
		return nil, fmt.Errorf("%w: signature verification failed", ErrInvalidSecurityEventToken)
	}

	payBytes, err := decodeStrictBase64URL(parts[1])
	if err != nil {
		return nil, ErrInvalidSecurityEventToken
	}
	dec := json.NewDecoder(bytes.NewReader(payBytes))
	dec.UseNumber()
	claims, err := decodeStrictRARObject(dec, 1)
	if err != nil {
		return nil, ErrInvalidSecurityEventToken
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, ErrInvalidSecurityEventToken
	}

	// Reject regular OAuth/OIDC token claims even if someone forged typ: secevent+jwt.
	if _, hasNonce := claims["nonce"]; hasNonce {
		return nil, fmt.Errorf("%w: OIDC nonce claim forbidden in SET", ErrInvalidSecurityEventToken)
	}
	if _, hasAtHash := claims["at_hash"]; hasAtHash {
		return nil, fmt.Errorf("%w: OIDC at_hash claim forbidden in SET", ErrInvalidSecurityEventToken)
	}
	if _, hasScope := claims["scope"]; hasScope {
		return nil, fmt.Errorf("%w: OAuth scope claim forbidden in SET", ErrInvalidSecurityEventToken)
	}

	now := time.Now().UTC()
	if opts.Now != nil {
		now = opts.Now().UTC()
	}
	skew := opts.ClockSkew
	if skew <= 0 {
		skew = 60 * time.Second
	}

	if rawExp, hasExp := claims["exp"]; hasExp && rawExp != nil {
		if !opts.AllowExpClaim {
			return nil, fmt.Errorf("%w: exp claim must be omitted per RFC 8417 §2.2", ErrInvalidSecurityEventToken)
		}
		expVal, okExp := jsonInt64(rawExp)
		if !okExp || now.Unix() >= expVal+int64(skew.Seconds()) {
			return nil, ErrInvalidSecurityEventToken
		}
	}

	jti, _ := claims["jti"].(string)
	jti = strings.TrimSpace(jti)
	if jti == "" {
		return nil, fmt.Errorf("%w: missing jti", ErrInvalidSecurityEventToken)
	}

	iss, _ := claims["iss"].(string)
	iss = strings.TrimSpace(iss)
	if iss == "" {
		return nil, fmt.Errorf("%w: missing iss", ErrInvalidSecurityEventToken)
	}
	if wantIss := strings.TrimSpace(opts.ExpectedIssuer); wantIss != "" {
		if len(iss) != len(wantIss) || subtle.ConstantTimeCompare([]byte(iss), []byte(wantIss)) != 1 {
			return nil, fmt.Errorf("%w: iss mismatch", ErrInvalidSecurityEventToken)
		}
	}

	audList, okAud := parseJARStringOrArrayClaim(claims["aud"])
	if !okAud || len(audList) == 0 {
		return nil, fmt.Errorf("%w: missing aud", ErrInvalidSecurityEventToken)
	}
	if wantAud := strings.TrimSpace(opts.ExpectedAudience); wantAud != "" {
		matched := false
		for _, cand := range audList {
			if len(cand) == len(wantAud) && subtle.ConstantTimeCompare([]byte(cand), []byte(wantAud)) == 1 {
				matched = true
				break
			}
		}
		if !matched {
			return nil, fmt.Errorf("%w: aud mismatch", ErrInvalidSecurityEventToken)
		}
	}

	iatVal, okIat := jsonInt64(claims["iat"])
	if !okIat || iatVal <= 0 {
		return nil, fmt.Errorf("%w: missing or invalid iat", ErrInvalidSecurityEventToken)
	}
	iatTime := time.Unix(iatVal, 0).UTC()
	if iatTime.Sub(now) > skew {
		return nil, fmt.Errorf("%w: iat is in the future", ErrInvalidSecurityEventToken)
	}

	var toePtr *int64
	if rawToe, hasToe := claims["toe"]; hasToe && rawToe != nil {
		toeVal, okToe := jsonInt64(rawToe)
		if !okToe {
			return nil, ErrInvalidSecurityEventToken
		}
		toePtr = &toeVal
	}
	txn, _ := claims["txn"].(string)
	topSub, _ := claims["sub"].(string)
	topSub = strings.TrimSpace(topSub)

	var parsedSubID SETSubjectID
	if rawSubID, hasSubID := claims["sub_id"]; hasSubID && rawSubID != nil {
		subObj, ok := rawSubID.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%w: invalid sub_id object", ErrInvalidSecurityEventToken)
		}
		var sErr error
		parsedSubID, sErr = parseSETSubjectIDMap(subObj)
		if sErr != nil {
			return nil, sErr
		}
	} else if topSub == "" {
		return nil, fmt.Errorf("%w: sub_id or sub is required", ErrInvalidSecurityEventToken)
	}

	rawEvents, okEvents := claims["events"].(map[string]any)
	if !okEvents || len(rawEvents) == 0 {
		return nil, fmt.Errorf("%w: non-empty events object is required", ErrInvalidSecurityEventToken)
	}
	events := make(map[string]map[string]any, len(rawEvents))
	for k, v := range rawEvents {
		trimmedK := strings.TrimSpace(k)
		if trimmedK == "" {
			return nil, ErrInvalidSecurityEventToken
		}
		evtMap, ok := v.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%w: event payload for %q must be a JSON object", ErrInvalidSecurityEventToken, trimmedK)
		}
		events[trimmedK] = cloneNestedMapAny(evtMap)
	}

	if opts.ReplayCache != nil {
		if !opts.ReplayCache.CheckAndRecord(iss+"|"+jti, now, now.Add(24*time.Hour)) {
			return nil, fmt.Errorf("%w: replayed SET jti", ErrInvalidSecurityEventToken)
		}
	}

	return &VerifiedSecurityEventToken{
		JWTID:         jti,
		Issuer:        iss,
		Audience:      audList,
		IssuedAt:      iatTime,
		TimeOfEvent:   toePtr,
		TransactionID: strings.TrimSpace(txn),
		SubjectID:     parsedSubID,
		Subject:       topSub,
		Events:        events,
		RawClaims:     claims,
	}, nil
}

func normalizeAndValidateSETSubjectID(s SETSubjectID) (map[string]any, error) {
	format := strings.TrimSpace(s.Format)
	if format == "" {
		return nil, fmt.Errorf("%w: sub_id.format is required", ErrInvalidSecurityEventToken)
	}
	switch format {
	case "iss_sub":
		iss := strings.TrimSpace(s.Iss)
		sub := strings.TrimSpace(s.Sub)
		if iss == "" || sub == "" {
			return nil, fmt.Errorf("%w: sub_id iss_sub requires iss and sub", ErrInvalidSecurityEventToken)
		}
		return map[string]any{"format": "iss_sub", "iss": iss, "sub": sub}, nil
	case "opaque":
		id := strings.TrimSpace(s.ID)
		if id == "" {
			return nil, fmt.Errorf("%w: sub_id opaque requires id", ErrInvalidSecurityEventToken)
		}
		return map[string]any{"format": "opaque", "id": id}, nil
	case "email":
		em := strings.TrimSpace(s.Email)
		if em == "" || !strings.Contains(em, "@") {
			return nil, fmt.Errorf("%w: sub_id email requires valid email", ErrInvalidSecurityEventToken)
		}
		return map[string]any{"format": "email", "email": em}, nil
	case "session_id":
		sid := strings.TrimSpace(s.SessionID)
		if sid == "" {
			sid = strings.TrimSpace(s.ID)
		}
		if sid == "" {
			return nil, fmt.Errorf("%w: sub_id session_id requires session_id or id", ErrInvalidSecurityEventToken)
		}
		out := map[string]any{"format": "session_id", "session_id": sid, "id": sid}
		if iss := strings.TrimSpace(s.Iss); iss != "" {
			out["iss"] = iss
		}
		if sub := strings.TrimSpace(s.Sub); sub != "" {
			out["sub"] = sub
		}
		return out, nil
	case "scim":
		uriVal := strings.TrimSpace(s.URI)
		idVal := strings.TrimSpace(s.ID)
		if uriVal == "" && idVal != "" {
			if strings.HasPrefix(idVal, "/") || strings.Contains(idVal, "://") {
				uriVal = idVal
			} else {
				uriVal = "/scim/v2/Users/" + idVal
			}
		}
		if uriVal == "" {
			return nil, fmt.Errorf("%w: sub_id scim requires uri or id", ErrInvalidSecurityEventToken)
		}
		out := map[string]any{"format": "scim", "uri": uriVal}
		if idVal != "" {
			out["id"] = idVal
		}
		return out, nil
	case "uri":
		uriVal := strings.TrimSpace(s.URI)
		if uriVal == "" {
			uriVal = strings.TrimSpace(s.ID)
		}
		if uriVal == "" {
			return nil, fmt.Errorf("%w: sub_id uri requires uri", ErrInvalidSecurityEventToken)
		}
		return map[string]any{"format": "uri", "uri": uriVal}, nil
	default:
		return nil, fmt.Errorf("%w: unsupported sub_id.format %q", ErrInvalidSecurityEventToken, format)
	}
}

func parseSETSubjectIDMap(m map[string]any) (SETSubjectID, error) {
	format, _ := m["format"].(string)
	iss, _ := m["iss"].(string)
	sub, _ := m["sub"].(string)
	id, _ := m["id"].(string)
	email, _ := m["email"].(string)
	sessionID, _ := m["session_id"].(string)
	uriVal, _ := m["uri"].(string)
	if sessionID == "" && format == "session_id" {
		sessionID = id
	}
	res := SETSubjectID{
		Format:    strings.TrimSpace(format),
		Iss:       strings.TrimSpace(iss),
		Sub:       strings.TrimSpace(sub),
		ID:        strings.TrimSpace(id),
		Email:     strings.TrimSpace(email),
		SessionID: strings.TrimSpace(sessionID),
		URI:       strings.TrimSpace(uriVal),
	}
	if _, err := normalizeAndValidateSETSubjectID(res); err != nil {
		return SETSubjectID{}, err
	}
	return res, nil
}

// ============================================================================
// OpenID SSF Stream Hub (RFC 8935 Push Delivery & RFC 8936 Poll Delivery)
// ============================================================================

// SSFDeliveryConfig describes the delivery configuration of an OpenID Shared Signals stream.
type SSFDeliveryConfig struct {
	Method              string `json:"method"`
	EndpointURL         string `json:"endpoint_url,omitempty"`
	AuthorizationHeader string `json:"-"`
}

// CAEPStreamConfig represents an OpenID Shared Signals Framework stream configuration.
type CAEPStreamConfig struct {
	StreamID            string             `json:"stream_id"`
	Issuer              string             `json:"iss"`
	Audience            []string           `json:"aud"`
	DeliveryMethod      string             `json:"delivery_method,omitempty"`
	EndpointURL         string             `json:"endpoint_url,omitempty"`
	Delivery            *SSFDeliveryConfig `json:"delivery,omitempty"`
	EventsSupported     []string           `json:"events_supported"`
	EventsRequested     []string           `json:"events_requested,omitempty"`
	EventsDelivered     []string           `json:"events_delivered"`
	Status              string             `json:"status"`
	AuthorizationHeader string             `json:"-"`
}

// CAEPStreamHubConfig configures NewCAEPStreamHub.
type CAEPStreamHubConfig struct {
	Issuer                   string
	Signer                   any
	KID                      string
	Alg                      string
	VerificationKey          any
	HTTPClient               *http.Client
	Enforcer                 *CAEPStateCache
	MaxQueuedEventsPerStream int
	Now                      func() time.Time
}

// PublishCAEPEventRequest configures publishing a CAEP event across matching SSF streams.
type PublishCAEPEventRequest struct {
	StreamID      string         `json:"stream_id,omitempty"`
	EventType     string         `json:"event_type"`
	SubjectID     SETSubjectID   `json:"subject_id"`
	Subject       string         `json:"sub,omitempty"`
	EventPayload  map[string]any `json:"event_payload,omitempty"`
	TransactionID string         `json:"txn,omitempty"`
	TimeOfEvent   *int64         `json:"toe,omitempty"`
	Audience      []string       `json:"aud,omitempty"`
}

// PublishedCAEPEvent describes the signed SET and delivery summary produced by PublishCAEPEvent.
type PublishedCAEPEvent struct {
	JWTID         string   `json:"jti"`
	Token         string   `json:"token"`
	QueuedStreams []string `json:"queued_streams,omitempty"`
	PushedStreams []string `json:"pushed_streams,omitempty"`
}

// SSFSetError represents an error entry inside an RFC 8936 `setErrs` poll acknowledgement request.
type SSFSetError struct {
	Err         string `json:"err"`
	Description string `json:"description,omitempty"`
}

// SSFPollRequest represents an RFC 8936 §2.2 `POST /oauth/ssf/poll` JSON request body.
type SSFPollRequest struct {
	StreamID          string                 `json:"stream_id,omitempty"`
	Ack               []string               `json:"ack,omitempty"`
	SetErrs           map[string]SSFSetError `json:"setErrs,omitempty"`
	MaxEvents         int                    `json:"maxEvents,omitempty"`
	ReturnImmediately *bool                  `json:"returnImmediately,omitempty"`
}

// SSFPollResponse represents an RFC 8936 §2.3 `POST /oauth/ssf/poll` JSON response body.
type SSFPollResponse struct {
	Sets          map[string]string `json:"sets"`
	MoreAvailable bool              `json:"moreAvailable"`
}

type queuedSETEntry struct {
	JTI   string
	Token string
}

type caepStreamRecord struct {
	cfg     CAEPStreamConfig
	pending []queuedSETEntry
}

// CAEPStreamHub manages OpenID SSF streams, publishes CAEP 1.0 `secevent+jwt` tokens,
// delivers outbound RFC 8935 HTTP Push events, serves RFC 8936 Poll streams, and receives inbound RFC 8935 Push SETs.
type CAEPStreamHub struct {
	issuer          string
	signer          any
	kid             string
	alg             string
	verificationKey any
	httpClient      *http.Client
	maxQueued       int
	clock           func() time.Time
	replayCache     *DPoPReplayCache

	mu       sync.RWMutex
	enforcer *CAEPStateCache
	streams  map[string]*caepStreamRecord
	order    []string
}

var defaultSupportedCAEPEvents = []string{
	CAEPEventSessionRevoked,
	CAEPEventTokenClaimsChange,
	CAEPEventCredentialChange,
	CAEPEventAssuranceLevelChange,
	CAEPEventDeviceComplianceChange,
	RISCEventAccountDisabled,
	RISCEventAccountEnabled,
	RISCEventAccountPurged,
	RISCEventCredentialCompromise,
	RISCEventSessionsRevoked,
}

// NewCAEPStreamHub constructs a ready-to-use OpenID SSF / CAEP 1.0 stream hub.
func NewCAEPStreamHub(cfg CAEPStreamHubConfig) *CAEPStreamHub {
	iss := strings.TrimSpace(cfg.Issuer)
	if iss == "" {
		iss = "https://auth.rawgo.local"
	}
	signer := cfg.Signer
	alg := strings.TrimSpace(cfg.Alg)
	kid := strings.TrimSpace(cfg.KID)
	verKey := cfg.VerificationKey

	if signer == nil {
		genKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err == nil {
			signer = genKey
			alg = "ES256"
			if pubJWK, _, jErr := publicJWKFromSignerOrVerifier(genKey, kid); jErr == nil {
				if verKey == nil {
					verKey = pubJWK
				}
				if kid == "" {
					kid, _ = pubJWK["kid"].(string)
				}
			}
		}
	} else {
		if resolvedAlg, err := resolveAsymmetricSigningAlg(signer, alg); err == nil {
			alg = resolvedAlg
		}
		if verKey == nil {
			if pubJWK, _, jErr := publicJWKFromSignerOrVerifier(signer, kid); jErr == nil {
				verKey = pubJWK
				if kid == "" {
					kid, _ = pubJWK["kid"].(string)
				}
			}
		}
	}

	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 5 * time.Second}
	}
	maxQ := cfg.MaxQueuedEventsPerStream
	if maxQ <= 0 {
		maxQ = 4096
	}
	clk := cfg.Now
	if clk == nil {
		clk = func() time.Time { return time.Now().UTC() }
	}

	return &CAEPStreamHub{
		issuer:          iss,
		signer:          signer,
		kid:             kid,
		alg:             alg,
		verificationKey: verKey,
		httpClient:      hc,
		maxQueued:       maxQ,
		clock:           clk,
		replayCache:     NewDPoPReplayCache(16384),
		enforcer:        cfg.Enforcer,
		streams:         make(map[string]*caepStreamRecord),
	}
}

// PublicVerificationKey returns the hub's verification key material for SET consumers.
func (h *CAEPStreamHub) PublicVerificationKey() any {
	return h.verificationKey
}

// AttachStateCache attaches a live CAEPStateCache enforcer that automatically ingests published and pushed SETs.
func (h *CAEPStreamHub) AttachStateCache(cache *CAEPStateCache) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.enforcer = cache
	h.mu.Unlock()
}

// CreateStream registers a new OpenID SSF Push or Poll stream on the hub.
func (h *CAEPStreamHub) CreateStream(req CAEPStreamConfig) (CAEPStreamConfig, error) {
	method := strings.TrimSpace(req.DeliveryMethod)
	endpointURL := strings.TrimSpace(req.EndpointURL)
	authHdr := req.AuthorizationHeader
	if req.Delivery != nil {
		if strings.TrimSpace(req.Delivery.Method) != "" {
			method = strings.TrimSpace(req.Delivery.Method)
		}
		if strings.TrimSpace(req.Delivery.EndpointURL) != "" {
			endpointURL = strings.TrimSpace(req.Delivery.EndpointURL)
		}
		if req.Delivery.AuthorizationHeader != "" {
			authHdr = req.Delivery.AuthorizationHeader
		}
	}
	if method == "" {
		method = SSFDeliveryMethodPoll
	}
	if method != SSFDeliveryMethodPoll && method != SSFDeliveryMethodPush {
		return CAEPStreamConfig{}, fmt.Errorf("auth: unsupported SSF delivery method %q", method)
	}
	if method == SSFDeliveryMethodPush {
		u, err := url.Parse(endpointURL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return CAEPStreamConfig{}, errors.New("auth: SSF push stream requires valid HTTP(S) endpoint_url")
		}
	}

	aud := make([]string, 0, len(req.Audience))
	for _, a := range req.Audience {
		if trimmed := strings.TrimSpace(a); trimmed != "" && !slices.Contains(aud, trimmed) {
			aud = append(aud, trimmed)
		}
	}
	if len(aud) == 0 {
		aud = []string{h.issuer}
	}

	var delivered []string
	if len(req.EventsRequested) == 0 {
		delivered = slices.Clone(defaultSupportedCAEPEvents)
	} else {
		for _, ev := range req.EventsRequested {
			trimmed := strings.TrimSpace(ev)
			if slices.Contains(defaultSupportedCAEPEvents, trimmed) && !slices.Contains(delivered, trimmed) {
				delivered = append(delivered, trimmed)
			}
		}
	}

	streamID := strings.TrimSpace(req.StreamID)
	if streamID == "" {
		rnd, err := randomHexID(12)
		if err != nil {
			return CAEPStreamConfig{}, err
		}
		streamID = "ssf_" + rnd
	}
	status := strings.TrimSpace(req.Status)
	if status == "" {
		status = "enabled"
	}

	cfg := CAEPStreamConfig{
		StreamID:        streamID,
		Issuer:          h.issuer,
		Audience:        aud,
		DeliveryMethod:  method,
		EndpointURL:     endpointURL,
		Delivery:        &SSFDeliveryConfig{Method: method, EndpointURL: endpointURL, AuthorizationHeader: authHdr},
		EventsSupported: slices.Clone(defaultSupportedCAEPEvents),
		EventsRequested: slices.Clone(req.EventsRequested),
		EventsDelivered: delivered,
		Status:          status,
	}
	cfg.AuthorizationHeader = authHdr

	h.mu.Lock()
	if _, exists := h.streams[streamID]; !exists {
		h.order = append(h.order, streamID)
	}
	h.streams[streamID] = &caepStreamRecord{cfg: cfg}
	h.mu.Unlock()

	return cloneStreamConfig(cfg), nil
}

// ListStreams returns all registered SSF stream configurations in deterministic creation order.
func (h *CAEPStreamHub) ListStreams() []CAEPStreamConfig {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]CAEPStreamConfig, 0, len(h.order))
	for _, id := range h.order {
		if rec, ok := h.streams[id]; ok {
			out = append(out, cloneStreamConfig(rec.cfg))
		}
	}
	return out
}

// PublishCAEPEvent signs a CAEP 1.0 `secevent+jwt`, updates any attached CAEPStateCache in real time,
// queues the SET for matching RFC 8936 Poll streams, and dispatches RFC 8935 HTTP Push deliveries.
func (h *CAEPStreamHub) PublishCAEPEvent(ctx context.Context, req PublishCAEPEventRequest) (*PublishedCAEPEvent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	evtType := strings.TrimSpace(req.EventType)
	if evtType == "" {
		return nil, fmt.Errorf("%w: event type URI is required", ErrInvalidSecurityEventToken)
	}
	now := h.clock().UTC()

	payload := cloneNestedMapAny(req.EventPayload)
	if payload == nil {
		payload = make(map[string]any)
	}
	if _, hasTS := payload["event_timestamp"]; !hasTS {
		payload["event_timestamp"] = now.Unix()
	}

	h.mu.RLock()
	enforcer := h.enforcer
	var targets []*caepStreamRecord
	for _, id := range h.order {
		rec := h.streams[id]
		if rec == nil || rec.cfg.Status != "enabled" {
			continue
		}
		if req.StreamID != "" && rec.cfg.StreamID != req.StreamID {
			continue
		}
		if len(rec.cfg.EventsDelivered) > 0 && !slices.Contains(rec.cfg.EventsDelivered, evtType) {
			continue
		}
		targets = append(targets, rec)
	}
	aud := slices.Clone(req.Audience)
	if len(aud) == 0 {
		for _, t := range targets {
			for _, a := range t.cfg.Audience {
				if !slices.Contains(aud, a) {
					aud = append(aud, a)
				}
			}
		}
	}
	if len(aud) == 0 {
		aud = []string{h.issuer}
	}
	h.mu.RUnlock()

	jtiRand, err := randomHexID(16)
	if err != nil {
		return nil, err
	}
	jti := "set_" + jtiRand

	rawSET, err := IssueSecurityEventToken(SETIssueOptions{
		Signer:        h.signer,
		KID:           h.kid,
		Alg:           h.alg,
		Issuer:        h.issuer,
		Audience:      aud,
		JWTID:         jti,
		IssuedAt:      now,
		TimeOfEvent:   req.TimeOfEvent,
		TransactionID: req.TransactionID,
		SubjectID:     req.SubjectID,
		Subject:       req.Subject,
		Events: map[string]map[string]any{
			evtType: payload,
		},
	})
	if err != nil {
		return nil, err
	}

	if enforcer != nil {
		verified, vErr := VerifySecurityEventToken(rawSET, SETVerifyOptions{
			VerificationKey: h.verificationKey,
			ExpectedIssuer:  h.issuer,
			Now:             h.clock,
		})
		if vErr == nil {
			enforcer.IngestVerifiedSET(verified)
		}
	}

	var queuedIDs []string
	type pushTarget struct {
		streamID string
		url      string
		authHdr  string
	}
	var pushTargets []pushTarget

	h.mu.Lock()
	for _, t := range targets {
		if t.cfg.DeliveryMethod == SSFDeliveryMethodPush {
			pushTargets = append(pushTargets, pushTarget{
				streamID: t.cfg.StreamID,
				url:      t.cfg.EndpointURL,
				authHdr:  t.cfg.AuthorizationHeader,
			})
		} else {
			if len(t.pending) >= h.maxQueued {
				t.pending = t.pending[1:]
			}
			t.pending = append(t.pending, queuedSETEntry{JTI: jti, Token: rawSET})
			queuedIDs = append(queuedIDs, t.cfg.StreamID)
		}
	}
	h.mu.Unlock()

	var pushedIDs []string
	for _, pt := range pushTargets {
		if err := h.deliverPushSET(ctx, pt.url, pt.authHdr, rawSET); err != nil {
			return nil, err
		}
		pushedIDs = append(pushedIDs, pt.streamID)
	}

	return &PublishedCAEPEvent{
		JWTID:         jti,
		Token:         rawSET,
		QueuedStreams: queuedIDs,
		PushedStreams: pushedIDs,
	}, nil
}

func (h *CAEPStreamHub) deliverPushSET(ctx context.Context, endpointURL, authHdr, rawSET string) error {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpointURL, strings.NewReader(rawSET))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", SecurityEventTokenMediaType)
	httpReq.Header.Set("Accept", "application/json")
	if strings.TrimSpace(authHdr) != "" {
		httpReq.Header.Set("Authorization", authHdr)
	}
	resp, err := h.httpClient.Do(httpReq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 8192))
	if resp.StatusCode != http.StatusAccepted && resp.StatusCode != http.StatusOK {
		return fmt.Errorf("auth: SSF push delivery failed with HTTP status %d", resp.StatusCode)
	}
	return nil
}

// PollStream processes an RFC 8936 Poll-Based SET Delivery request (`ack`, `setErrs`, `maxEvents`, `returnImmediately`).
func (h *CAEPStreamHub) PollStream(req SSFPollRequest) (*SSFPollResponse, error) {
	ackSet := make(map[string]bool, len(req.Ack)+len(req.SetErrs))
	for _, id := range req.Ack {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			ackSet[trimmed] = true
		}
	}
	for id := range req.SetErrs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			ackSet[trimmed] = true
		}
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	var targetStreams []*caepStreamRecord
	wantID := strings.TrimSpace(req.StreamID)
	if wantID != "" {
		rec, exists := h.streams[wantID]
		if !exists {
			return nil, errors.New("auth: unknown SSF stream_id")
		}
		targetStreams = []*caepStreamRecord{rec}
	} else {
		for _, id := range h.order {
			rec := h.streams[id]
			if rec != nil && rec.cfg.DeliveryMethod == SSFDeliveryMethodPoll && rec.cfg.Status == "enabled" {
				targetStreams = append(targetStreams, rec)
			}
		}
	}

	if len(ackSet) > 0 {
		for _, rec := range targetStreams {
			filtered := rec.pending[:0]
			for _, entry := range rec.pending {
				if !ackSet[entry.JTI] {
					filtered = append(filtered, entry)
				}
			}
			rec.pending = filtered
		}
	}

	maxEvents := req.MaxEvents
	sets := make(map[string]string)
	moreAvailable := false

	for _, rec := range targetStreams {
		for _, entry := range rec.pending {
			if maxEvents > 0 && len(sets) >= maxEvents {
				moreAvailable = true
				break
			}
			sets[entry.JTI] = entry.Token
		}
		if moreAvailable {
			break
		}
	}

	return &SSFPollResponse{
		Sets:          sets,
		MoreAvailable: moreAvailable,
	}, nil
}

// StreamsHandler serves `GET /oauth/ssf/streams` and `POST /oauth/ssf/streams`.
func (h *CAEPStreamHub) StreamsHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			if id := strings.TrimSpace(r.URL.Query().Get("stream_id")); id != "" {
				h.mu.RLock()
				rec, ok := h.streams[id]
				var cfg CAEPStreamConfig
				if ok {
					cfg = cloneStreamConfig(rec.cfg)
				}
				h.mu.RUnlock()
				if !ok {
					writeOAuthJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
					return
				}
				writeOAuthJSON(w, http.StatusOK, cfg)
				return
			}
			writeOAuthJSON(w, http.StatusOK, h.ListStreams())

		case http.MethodPost:
			r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
			var req CAEPStreamConfig
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeOAuthJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request", "error_description": err.Error()})
				return
			}
			created, err := h.CreateStream(req)
			if err != nil {
				writeOAuthJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request", "error_description": err.Error()})
				return
			}
			writeOAuthJSON(w, http.StatusCreated, created)

		default:
			w.Header().Set("Allow", "GET, POST")
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
}

// PollHandler serves RFC 8936 `POST /oauth/ssf/poll`.
func (h *CAEPStreamHub) PollHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		rawBody, err := io.ReadAll(r.Body)
		if err != nil {
			writeOAuthJSON(w, http.StatusBadRequest, map[string]string{"err": "invalid_request", "description": "failed to read body"})
			return
		}
		var pollReq SSFPollRequest
		if len(bytes.TrimSpace(rawBody)) > 0 {
			if err := json.Unmarshal(rawBody, &pollReq); err != nil {
				writeOAuthJSON(w, http.StatusBadRequest, map[string]string{"err": "invalid_request", "description": "malformed poll JSON"})
				return
			}
		}
		if pollReq.StreamID == "" {
			pollReq.StreamID = strings.TrimSpace(r.URL.Query().Get("stream_id"))
		}
		resp, err := h.PollStream(pollReq)
		if err != nil {
			writeOAuthJSON(w, http.StatusNotFound, map[string]string{"err": "not_found", "description": err.Error()})
			return
		}
		writeOAuthJSON(w, http.StatusOK, resp)
	})
}

// PushReceiverHandler serves RFC 8935 Push-Based SET Delivery (`POST` with `Content-Type: application/secevent+jwt` -> `202 Accepted`),
// verifying incoming SETs and updating the hub's attached CAEPStateCache.
func (h *CAEPStreamHub) PushReceiverHandler(verifyOpts ...SETVerifyOptions) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		ct := strings.TrimSpace(r.Header.Get("Content-Type"))
		mediaType, _, err := mime.ParseMediaType(ct)
		if err != nil || !strings.EqualFold(mediaType, SecurityEventTokenMediaType) {
			writeOAuthJSON(w, http.StatusBadRequest, map[string]string{
				"err":         "invalid_request",
				"description": "Content-Type must be application/secevent+jwt",
			})
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		rawBytes, err := io.ReadAll(r.Body)
		if err != nil || len(bytes.TrimSpace(rawBytes)) == 0 {
			writeOAuthJSON(w, http.StatusBadRequest, map[string]string{
				"err":         "invalid_request",
				"description": "empty secevent+jwt body",
			})
			return
		}

		var opts SETVerifyOptions
		if len(verifyOpts) > 0 {
			opts = verifyOpts[0]
		}
		if opts.VerificationKey == nil {
			opts.VerificationKey = h.verificationKey
		}
		if opts.ReplayCache == nil {
			opts.ReplayCache = h.replayCache
		}
		if opts.Now == nil {
			opts.Now = h.clock
		}

		verified, err := VerifySecurityEventToken(string(rawBytes), opts)
		if err != nil {
			errCode := "invalid_request"
			if strings.Contains(err.Error(), "signature") {
				errCode = "authentication_failed"
			}
			writeOAuthJSON(w, http.StatusBadRequest, map[string]string{
				"err":         errCode,
				"description": err.Error(),
			})
			return
		}

		h.mu.RLock()
		enforcer := h.enforcer
		h.mu.RUnlock()
		if enforcer != nil {
			enforcer.IngestVerifiedSET(verified)
		}

		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusAccepted)
	})
}

// SSFStreamsHandler exposes the server's CAEPStreamHub stream configuration endpoint (`GET/POST /oauth/ssf/streams`).
func (s *OAuth2Server) SSFStreamsHandler() http.Handler {
	return s.caepHub.StreamsHandler()
}

// SSFPollHandler exposes the server's RFC 8936 poll endpoint (`POST /oauth/ssf/poll`).
func (s *OAuth2Server) SSFPollHandler() http.Handler {
	return s.caepHub.PollHandler()
}

// SSFPushHandler exposes the server's RFC 8935 push receiver endpoint (`POST /oauth/ssf/push`).
func (s *OAuth2Server) SSFPushHandler() http.Handler {
	return s.caepHub.PushReceiverHandler()
}

func cloneStreamConfig(c CAEPStreamConfig) CAEPStreamConfig {
	cp := c
	cp.Audience = slices.Clone(c.Audience)
	cp.EventsSupported = slices.Clone(c.EventsSupported)
	cp.EventsRequested = slices.Clone(c.EventsRequested)
	cp.EventsDelivered = slices.Clone(c.EventsDelivered)
	if c.Delivery != nil {
		dCopy := *c.Delivery
		cp.Delivery = &dCopy
	}
	return cp
}

// ============================================================================
// Real-Time Continuous Access Evaluation Enforcer (`CAEPStateCache` + `CAEPMiddleware`)
// ============================================================================

// SubjectCAEPState tracks real-time OpenID CAEP 1.0 & RISC 1.0 session, account, credential, device, and assurance state.
type SubjectCAEPState struct {
	RevokedSince           int64          `json:"revoked_since,omitempty"`
	AccountDisabled        bool           `json:"account_disabled,omitempty"`
	AccountDisabledSince   int64          `json:"account_disabled_since,omitempty"`
	AccountPurged          bool           `json:"account_purged,omitempty"`
	CompromisedCredential  bool           `json:"compromised_credential,omitempty"`
	CredentialRevokedSince int64          `json:"credential_revoked_since,omitempty"`
	CurrentACR             string         `json:"current_acr,omitempty"`
	AssuranceUpdatedAt     int64          `json:"assurance_updated_at,omitempty"`
	DeviceCompliant        *bool          `json:"device_compliant,omitempty"`
	DeviceStatusSince      int64          `json:"device_status_since,omitempty"`
	TokenClaims            map[string]any `json:"token_claims,omitempty"`
	UpdatedAt              time.Time      `json:"updated_at"`
}

// CAEPStateCache maintains thread-safe real-time CAEP security event state indexed by subject and session.
type CAEPStateCache struct {
	mu      sync.RWMutex
	byKey   map[string]*SubjectCAEPState
	maxKeys int
	order   []string
}

// NewCAEPStateCache constructs a bounded CAEPStateCache.
func NewCAEPStateCache(maxKeys ...int) *CAEPStateCache {
	limit := 32768
	if len(maxKeys) > 0 && maxKeys[0] > 0 {
		limit = maxKeys[0]
	}
	return &CAEPStateCache{
		byKey:   make(map[string]*SubjectCAEPState),
		maxKeys: limit,
	}
}

// IngestSignedSET verifies tokenStr via VerifySecurityEventToken and ingests it into c.
func (c *CAEPStateCache) IngestSignedSET(tokenStr string, opts SETVerifyOptions) (*VerifiedSecurityEventToken, error) {
	verified, err := VerifySecurityEventToken(tokenStr, opts)
	if err != nil {
		return nil, err
	}
	c.IngestVerifiedSET(verified)
	return verified, nil
}

// IngestVerifiedSET applies all CAEP 1.0 events inside set to the real-time subject/session state cache.
func (c *CAEPStateCache) IngestVerifiedSET(set *VerifiedSecurityEventToken) {
	if c == nil || set == nil {
		return
	}
	keys := deriveCAEPIndexKeys(set.SubjectID, set.Subject)
	if len(keys) == 0 {
		return
	}

	defaultTS := set.IssuedAt.Unix()
	if set.TimeOfEvent != nil && *set.TimeOfEvent > 0 {
		defaultTS = *set.TimeOfEvent
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	for _, key := range keys {
		st := c.ensureStateLocked(key)
		st.UpdatedAt = set.IssuedAt

		for evtType, payload := range set.Events {
			evtTS := defaultTS
			if rawTS, ok := jsonInt64(payload["event_timestamp"]); ok && rawTS > 0 {
				evtTS = rawTS
			}
			switch evtType {
			case CAEPEventSessionRevoked, RISCEventSessionsRevoked:
				if evtTS > st.RevokedSince {
					st.RevokedSince = evtTS
				}

			case RISCEventAccountDisabled:
				if evtTS >= st.AccountDisabledSince {
					st.AccountDisabled = true
					st.AccountDisabledSince = evtTS
				}
				if evtTS > st.RevokedSince {
					st.RevokedSince = evtTS
				}

			case RISCEventAccountEnabled:
				if evtTS >= st.AccountDisabledSince && !st.AccountPurged {
					st.AccountDisabled = false
					st.AccountDisabledSince = evtTS
				}

			case RISCEventAccountPurged:
				st.AccountPurged = true
				st.AccountDisabled = true
				if evtTS > st.AccountDisabledSince {
					st.AccountDisabledSince = evtTS
				}
				if evtTS > st.RevokedSince {
					st.RevokedSince = evtTS
				}

			case RISCEventCredentialCompromise:
				st.CompromisedCredential = true
				if evtTS > st.CredentialRevokedSince {
					st.CredentialRevokedSince = evtTS
				}
				if evtTS > st.RevokedSince {
					st.RevokedSince = evtTS
				}

			case CAEPEventCredentialChange:
				changeType, _ := payload["change_type"].(string)
				changeType = strings.ToLower(strings.TrimSpace(changeType))
				if changeType == "" || changeType == "revoke" || changeType == "compromise" || changeType == "delete" {
					st.CompromisedCredential = true
					if evtTS > st.CredentialRevokedSince {
						st.CredentialRevokedSince = evtTS
					}
				}

			case CAEPEventDeviceComplianceChange:
				curStatus, _ := payload["current_status"].(string)
				curStatus = strings.ToLower(strings.TrimSpace(curStatus))
				compliant := curStatus == "compliant"
				if evtTS >= st.DeviceStatusSince {
					st.DeviceCompliant = &compliant
					st.DeviceStatusSince = evtTS
				}

			case CAEPEventAssuranceLevelChange:
				curLevel, _ := payload["current_level"].(string)
				curLevel = strings.TrimSpace(curLevel)
				if evtTS >= st.AssuranceUpdatedAt {
					st.CurrentACR = curLevel
					st.AssuranceUpdatedAt = evtTS
				}

			case CAEPEventTokenClaimsChange:
				if rawClaims, ok := payload["claims"].(map[string]any); ok {
					if st.TokenClaims == nil {
						st.TokenClaims = make(map[string]any, len(rawClaims))
					}
					for ck, cv := range rawClaims {
						st.TokenClaims[ck] = cv
					}
					if acrStr, ok := rawClaims["acr"].(string); ok && evtTS >= st.AssuranceUpdatedAt {
						st.CurrentACR = strings.TrimSpace(acrStr)
						st.AssuranceUpdatedAt = evtTS
					}
				}
			}
		}
	}
}

// SubjectState returns a snapshot of the combined SubjectCAEPState for subject (and optional issuer/session).
func (c *CAEPStateCache) SubjectState(issuer, subject, sessionID string) (SubjectCAEPState, bool) {
	if c == nil {
		return SubjectCAEPState{}, false
	}
	lookupKeys := buildCAEPLookupKeys(issuer, subject, "", sessionID, "")
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.mergeLookupStatesLocked(lookupKeys)
}

func (c *CAEPStateCache) ensureStateLocked(key string) *SubjectCAEPState {
	if st, ok := c.byKey[key]; ok {
		return st
	}
	for len(c.byKey) >= c.maxKeys && len(c.order) > 0 {
		oldest := c.order[0]
		c.order = c.order[1:]
		delete(c.byKey, oldest)
	}
	st := &SubjectCAEPState{}
	c.byKey[key] = st
	c.order = append(c.order, key)
	return st
}

func deriveCAEPIndexKeys(subID SETSubjectID, topSub string) []string {
	var keys []string
	add := func(k string) {
		if k != "" && !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	switch subID.Format {
	case "iss_sub":
		if subID.Iss != "" && subID.Sub != "" {
			add("iss_sub:" + subID.Iss + "|" + subID.Sub)
		}
		if subID.Sub != "" {
			add("sub:" + subID.Sub)
		}
	case "opaque":
		if subID.ID != "" {
			add("sub:" + subID.ID)
		}
	case "email":
		if subID.Email != "" {
			norm := strings.ToLower(strings.TrimSpace(subID.Email))
			add("email:" + norm)
			add("sub:" + norm)
		}
	case "session_id":
		sid := subID.SessionID
		if sid == "" {
			sid = subID.ID
		}
		if sid != "" {
			add("session:" + sid)
		}
		if subID.Sub != "" {
			add("sub:" + subID.Sub)
		}
	case "scim", "uri":
		if subID.URI != "" {
			add("uri:" + subID.URI)
			add("sub:" + subID.URI)
			if idx := strings.LastIndex(strings.TrimRight(subID.URI, "/"), "/"); idx >= 0 {
				tail := strings.TrimSpace(strings.TrimRight(subID.URI, "/")[idx+1:])
				if tail != "" {
					add("sub:" + tail)
				}
			}
		}
		if subID.ID != "" {
			add("sub:" + subID.ID)
		}
	}
	if topSub != "" {
		add("sub:" + topSub)
	}
	return keys
}

func buildCAEPLookupKeys(issuer, subject, accountID, sessionID, email string) []string {
	var keys []string
	add := func(k string) {
		if k != "" && !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	iss := strings.TrimSpace(issuer)
	sub := strings.TrimSpace(subject)
	acct := strings.TrimSpace(accountID)
	sid := strings.TrimSpace(sessionID)
	em := strings.ToLower(strings.TrimSpace(email))

	if iss != "" && sub != "" {
		add("iss_sub:" + iss + "|" + sub)
	}
	if sub != "" {
		add("sub:" + sub)
		if strings.Contains(sub, "@") {
			add("email:" + strings.ToLower(sub))
		}
	}
	if acct != "" && acct != sub {
		if iss != "" {
			add("iss_sub:" + iss + "|" + acct)
		}
		add("sub:" + acct)
	}
	if sid != "" {
		add("session:" + sid)
	}
	if em != "" {
		add("email:" + em)
	}
	return keys
}

func (c *CAEPStateCache) mergeLookupStatesLocked(keys []string) (SubjectCAEPState, bool) {
	var merged SubjectCAEPState
	found := false
	for _, k := range keys {
		st, ok := c.byKey[k]
		if !ok || st == nil {
			continue
		}
		found = true
		if st.RevokedSince > merged.RevokedSince {
			merged.RevokedSince = st.RevokedSince
		}
		if st.AccountPurged {
			merged.AccountPurged = true
			merged.AccountDisabled = true
		}
		if st.AccountDisabledSince >= merged.AccountDisabledSince && !merged.AccountPurged {
			merged.AccountDisabled = st.AccountDisabled
			merged.AccountDisabledSince = st.AccountDisabledSince
		}
		if st.CompromisedCredential && st.CredentialRevokedSince >= merged.CredentialRevokedSince {
			merged.CompromisedCredential = true
			merged.CredentialRevokedSince = st.CredentialRevokedSince
		}
		if st.DeviceCompliant != nil && st.DeviceStatusSince >= merged.DeviceStatusSince {
			val := *st.DeviceCompliant
			merged.DeviceCompliant = &val
			merged.DeviceStatusSince = st.DeviceStatusSince
		}
		if st.AssuranceUpdatedAt > merged.AssuranceUpdatedAt || (st.AssuranceUpdatedAt == merged.AssuranceUpdatedAt && st.CurrentACR != "") {
			merged.CurrentACR = st.CurrentACR
			merged.AssuranceUpdatedAt = st.AssuranceUpdatedAt
		}
		if len(st.TokenClaims) > 0 {
			if merged.TokenClaims == nil {
				merged.TokenClaims = make(map[string]any, len(st.TokenClaims))
			}
			for ck, cv := range st.TokenClaims {
				merged.TokenClaims[ck] = cv
			}
		}
		if st.UpdatedAt.After(merged.UpdatedAt) {
			merged.UpdatedAt = st.UpdatedAt
		}
	}
	return merged, found
}

// CheckAccessTokenClaims evaluates real-time CAEP revocation, credential compromise, and device compliance
// against claims, returning ErrCAEPSessionRevoked if an invalidating SET occurred at or after iat/auth_time.
func (c *CAEPStateCache) CheckAccessTokenClaims(claims *AccessTokenClaims) error {
	if c == nil || claims == nil {
		return nil
	}
	anchorTS := caepTokenAnchorTimestamp(claims.IssuedAt, claims.AuthTime)
	keys := buildCAEPLookupKeys(claims.Issuer, claims.Subject, claims.AccountID, claims.FamilyID, "")
	if claims.JWTID != "" {
		keys = append(keys, "session:"+claims.JWTID)
	}

	c.mu.RLock()
	st, found := c.mergeLookupStatesLocked(keys)
	c.mu.RUnlock()
	if !found {
		return nil
	}

	if st.AccountDisabled || st.AccountPurged {
		return ErrCAEPSessionRevoked
	}
	if st.RevokedSince > 0 && st.RevokedSince >= anchorTS {
		return ErrCAEPSessionRevoked
	}
	if st.CompromisedCredential && st.CredentialRevokedSince >= anchorTS {
		return ErrCAEPSessionRevoked
	}
	if st.DeviceCompliant != nil && !*st.DeviceCompliant && st.DeviceStatusSince >= anchorTS {
		return ErrCAEPSessionRevoked
	}
	return nil
}

func caepTokenAnchorTimestamp(iat, authTime int64) int64 {
	if authTime > 0 && (iat <= 0 || authTime < iat) {
		return authTime
	}
	return iat
}

// CAEPMiddleware enforces real-time OpenID CAEP 1.0 Continuous Access Evaluation + RFC 9470 Step-Up Authentication:
//   - Immediately rejects unexpired tokens with `401 Unauthorized` (`WWW-Authenticate: Bearer error="invalid_token", error_description="caep_session_revoked"`)
//     when a `session-revoked`, `credential-change` (`revoke`/`compromise`), or non-compliant `device-compliance-change` SET occurred at or after `iat`/`auth_time`.
//   - Immediately challenges with `401 Unauthorized` RFC 9470 Step-Up (`WWW-Authenticate: Bearer error="insufficient_user_authentication", acr_values="..."`)
//     when an `assurance-level-change` SET downgraded the session's `current_level` below `minPolicy.RequiredACRs` / `minPolicy.RequiredACRValues`.
func CAEPMiddleware(
	enforcer *CAEPStateCache,
	verifier StepUpTokenInspector,
	minPolicy StepUpPolicy,
	next http.Handler,
) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if verifier == nil {
			writeStepUpInvalidToken(w, minPolicy.Realm)
			return
		}

		info, err := verifier.InspectStepUpToken(r)
		if err != nil {
			if errors.Is(err, ErrCAEPSessionRevoked) {
				writeCAEPSessionRevoked(w, minPolicy.Realm)
				return
			}
			if errors.Is(err, ErrStoreUnavailable) {
				writeOAuthJSON(w, http.StatusServiceUnavailable, map[string]string{
					"error":             "temporarily_unavailable",
					"error_description": err.Error(),
				})
				return
			}
			writeStepUpInvalidToken(w, minPolicy.Realm)
			return
		}
		if info == nil {
			writeStepUpInvalidToken(w, minPolicy.Realm)
			return
		}

		var iatUnix int64
		var authTimeUnix int64
		var iss, acctID, fid, jti string
		if info.Claims != nil {
			iatUnix = info.Claims.IssuedAt
			authTimeUnix = info.Claims.AuthTime
			iss = info.Claims.Issuer
			acctID = info.Claims.AccountID
			fid = info.Claims.FamilyID
			jti = info.Claims.JWTID
		}
		if authTimeUnix == 0 && !info.AuthTime.IsZero() {
			authTimeUnix = info.AuthTime.Unix()
		}
		anchorTS := caepTokenAnchorTimestamp(iatUnix, authTimeUnix)

		effectiveACR := info.ACR
		var dynamicClaims map[string]any

		if enforcer != nil {
			keys := buildCAEPLookupKeys(iss, info.Subject, acctID, fid, "")
			if jti != "" {
				keys = append(keys, "session:"+jti)
			}
			enforcer.mu.RLock()
			st, found := enforcer.mergeLookupStatesLocked(keys)
			enforcer.mu.RUnlock()

			if found {
				if st.AccountDisabled || st.AccountPurged ||
					(st.RevokedSince > 0 && st.RevokedSince >= anchorTS) ||
					(st.CompromisedCredential && st.CredentialRevokedSince >= anchorTS) ||
					(st.DeviceCompliant != nil && !*st.DeviceCompliant && st.DeviceStatusSince >= anchorTS) {
					writeCAEPSessionRevoked(w, minPolicy.Realm)
					return
				}
				if st.AssuranceUpdatedAt > 0 && st.AssuranceUpdatedAt >= anchorTS {
					effectiveACR = st.CurrentACR
				}
				if len(st.TokenClaims) > 0 {
					dynamicClaims = cloneNestedMapAny(st.TokenClaims)
				}
			}
		}

		now := time.Now().UTC()
		if minPolicy.Now != nil {
			now = minPolicy.Now().UTC()
		} else if srv, ok := verifier.(*OAuth2Server); ok && srv != nil {
			now = srv.now()
		}

		requiredACRs := minPolicy.effectiveRequiredACRs()
		var failureReason string
		if len(requiredACRs) > 0 && !slices.Contains(requiredACRs, effectiveACR) {
			failureReason = "higher authentication context class (acr) required"
		}
		if failureReason == "" && minPolicy.MaxAge > 0 {
			if info.AuthTime.IsZero() || now.Sub(info.AuthTime) > minPolicy.MaxAge {
				failureReason = "recent user re-authentication required (max_age exceeded)"
			}
		}
		if failureReason != "" {
			w.Header().Set("WWW-Authenticate", FormatWWWAuthenticateStepUp(minPolicy, failureReason))
			body := map[string]any{
				"error":             ErrCodeInsufficientUserAuthentication,
				"error_description": failureReason,
			}
			if len(requiredACRs) > 0 {
				body["acr_values"] = strings.Join(requiredACRs, " ")
			}
			if minPolicy.MaxAge > 0 {
				body["max_age"] = int64(minPolicy.MaxAge / time.Second)
			}
			writeOAuthJSON(w, http.StatusUnauthorized, body)
			return
		}

		if reqScopes := strings.Fields(minPolicy.Scope); len(reqScopes) > 0 {
			for _, sc := range reqScopes {
				if !slices.Contains(info.Scopes, sc) {
					var parts []string
					if realm := sanitizeAuthHeaderParam(minPolicy.Realm); realm != "" {
						parts = append(parts, fmt.Sprintf(`realm="%s"`, realm))
					}
					parts = append(parts, `error="insufficient_scope"`, fmt.Sprintf(`scope="%s"`, sanitizeAuthHeaderParam(strings.Join(reqScopes, " "))))
					w.Header().Set("WWW-Authenticate", "Bearer "+strings.Join(parts, ", "))
					writeOAuthJSON(w, http.StatusForbidden, map[string]string{
						"error":             "insufficient_scope",
						"error_description": "access token lacks required scope",
					})
					return
				}
			}
		}

		updatedInfo := *info
		updatedInfo.ACR = effectiveACR
		ctx := WithStepUpToken(r.Context(), &updatedInfo)
		if updatedInfo.Claims != nil {
			claimsCopy := *updatedInfo.Claims
			claimsCopy.ACR = effectiveACR
			if len(dynamicClaims) > 0 {
				if scopeOverride, ok := dynamicClaims["scope"].(string); ok {
					claimsCopy.Scope = scopeOverride
					claimsCopy.Scopes = strings.Fields(scopeOverride)
				}
			}
			ctx = WithAccessTokenClaims(ctx, &claimsCopy)
		}
		if next != nil {
			next.ServeHTTP(w, r.WithContext(ctx))
		}
	})
}

func writeCAEPSessionRevoked(w http.ResponseWriter, realm string) {
	var parts []string
	if cleanRealm := sanitizeAuthHeaderParam(realm); cleanRealm != "" {
		parts = append(parts, fmt.Sprintf(`realm="%s"`, cleanRealm))
	}
	parts = append(parts, `error="invalid_token"`, `error_description="caep_session_revoked"`)
	w.Header().Set("WWW-Authenticate", "Bearer "+strings.Join(parts, ", "))
	writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
		"error":             "invalid_token",
		"error_description": "caep_session_revoked",
	})
}

// ============================================================================
// Internal Deep-Clone & Validation Helpers
// ============================================================================

func isAllASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func cloneNestedMapAny(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = cloneNestedValue(v)
	}
	return out
}

func cloneNestedValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		return cloneNestedMapAny(x)
	case []any:
		cp := make([]any, len(x))
		for i, item := range x {
			cp[i] = cloneNestedValue(item)
		}
		return cp
	case []string:
		return slices.Clone(x)
	default:
		return v
	}
}

func cloneMDOCNameSpaces(in map[string]map[string]any) map[string]map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]map[string]any, len(in))
	for ns, elems := range in {
		out[ns] = cloneNestedMapAny(elems)
	}
	return out
}
