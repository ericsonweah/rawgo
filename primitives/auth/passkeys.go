package auth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"
)

// WebAuthnConfig configures Relying Party (RP) settings for FIDO2 / WebAuthn Passkeys.
type WebAuthnConfig struct {
	// RPID is the effective domain of the Relying Party (e.g. "example.com" or "localhost").
	RPID string
	// RPDisplayName is the human-readable application name shown in passkey prompts.
	RPDisplayName string
	// AllowedOrigins lists exact origins permitted in clientDataJSON.origin (e.g. "https://app.example.com").
	AllowedOrigins []string
	// ChallengeTTL bounds how long a registration or authentication challenge remains valid (default 5m).
	ChallengeTTL time.Duration
	// DefaultUserVerification sets the default UV policy ("preferred" or "required", default "preferred").
	DefaultUserVerification string
	// AttestationConveyance sets W3C WebAuthn attestation conveyance preference ("none", "indirect", "direct", "enterprise"; default "none").
	AttestationConveyance string
	// RequireAttestation rejects fmt="none" when true.
	RequireAttestation bool
	// AllowedAttestationFormats optionally restricts accepted attestation formats (e.g. "none", "packed", "fido-u2f").
	AllowedAttestationFormats []string
	// TrustedAttestationRoots optionally verifies attestation X.509 certificate chains up to enterprise/FIDO roots.
	TrustedAttestationRoots *x509.CertPool
	// AllowedAAGUIDs optionally restricts registration to specific authenticator AAGUIDs (canonical UUID or 32-hex).
	AllowedAAGUIDs []string
}

// PasskeyRecord represents a registered FIDO2 / WebAuthn passkey bound to an Account.
type PasskeyRecord struct {
	CredentialID            string    `json:"credential_id"`
	AccountID               string    `json:"account_id"`
	TenantID                string    `json:"tenant_id"`
	PublicKeyCOSE           []byte    `json:"-"`
	COSEAlg                 int64     `json:"cose_alg"`
	SignCount               uint32    `json:"sign_count"`
	AAGUID                  string    `json:"aaguid"`
	AttestationFormat       string    `json:"attestation_format,omitempty"`
	AttestationType         string    `json:"attestation_type,omitempty"`
	ProviderDisplayName     string    `json:"provider_display_name"`
	Label                   string    `json:"label"`
	Transports              []string  `json:"transports,omitempty"`
	AuthenticatorAttachment string    `json:"authenticator_attachment,omitempty"`
	BackupEligible          bool      `json:"backup_eligible"`
	BackupState             bool      `json:"backup_state"`
	UserVerifiedOnCreate    bool      `json:"user_verified_on_create"`
	PRFEnabled              bool      `json:"prf_enabled,omitempty"`
	CreatedAt               time.Time `json:"created_at"`
	LastUsedAt              time.Time `json:"last_used_at,omitempty"`
}

// PasskeyCredential aliases PasskeyRecord for FIDO2 / WebAuthn credential callers.
type PasskeyCredential = PasskeyRecord

// Clone returns a deep copy of PasskeyRecord.
func (p *PasskeyRecord) Clone() *PasskeyRecord {
	if p == nil {
		return nil
	}
	cp := *p
	cp.PublicKeyCOSE = bytes.Clone(p.PublicKeyCOSE)
	cp.Transports = slices.Clone(p.Transports)
	return &cp
}

// PasskeyStore is an optional capability interface implemented by Store backends (including MemoryStore)
// that persist FIDO2 / WebAuthn passkey credentials.
type PasskeyStore interface {
	SavePasskey(ctx context.Context, rec *PasskeyRecord) error
	GetPasskeyByCredentialID(ctx context.Context, credentialID string) (*PasskeyRecord, error)
	ListAccountPasskeys(ctx context.Context, accountID string) ([]*PasskeyRecord, error)
	UpdatePasskeyUsage(ctx context.Context, credentialID string, newSignCount uint32, usedAt time.Time, backupState bool) (*PasskeyRecord, error)
	RenamePasskey(ctx context.Context, accountID, credentialID, newLabel string) (*PasskeyRecord, error)
	DeletePasskey(ctx context.Context, accountID, credentialID string) error
}

// SavePasskey persists a new PasskeyRecord in MemoryStore, rejecting duplicate CredentialIDs.
func (s *MemoryStore) SavePasskey(ctx context.Context, rec *PasskeyRecord) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if rec == nil || strings.TrimSpace(rec.CredentialID) == "" || strings.TrimSpace(rec.AccountID) == "" {
		return ErrPasskeyInvalidAttestation
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.passkeys == nil {
		s.passkeys = make(map[string]*PasskeyRecord)
	}
	if _, exists := s.passkeys[rec.CredentialID]; exists {
		return ErrAccountAlreadyExists
	}
	s.passkeys[rec.CredentialID] = rec.Clone()
	return nil
}

// GetPasskeyByCredentialID looks up a passkey by its Base64URL credential ID.
func (s *MemoryStore) GetPasskeyByCredentialID(ctx context.Context, credentialID string) (*PasskeyRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	norm := normalizeBase64URLID(credentialID)
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.passkeys[norm]
	if !ok {
		return nil, ErrPasskeyUnknownCredential
	}
	return rec.Clone(), nil
}

// ListAccountPasskeys returns all passkeys registered for accountID ordered deterministically by CreatedAt.
func (s *MemoryStore) ListAccountPasskeys(ctx context.Context, accountID string) ([]*PasskeyRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*PasskeyRecord, 0, 4)
	for _, rec := range s.passkeys {
		if rec.AccountID == accountID {
			out = append(out, rec.Clone())
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CredentialID < out[j].CredentialID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out, nil
}

// UpdatePasskeyUsage atomically verifies monotonic signature counter progression (when non-zero)
// and updates SignCount, BackupState, and LastUsedAt.
func (s *MemoryStore) UpdatePasskeyUsage(ctx context.Context, credentialID string, newSignCount uint32, usedAt time.Time, backupState bool) (*PasskeyRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	norm := normalizeBase64URLID(credentialID)
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.passkeys[norm]
	if !ok {
		return nil, ErrPasskeyUnknownCredential
	}
	// WebAuthn L3 §7.2 Step 21: if either stored SignCount > 0 or newSignCount > 0,
	// newSignCount MUST be strictly greater than stored SignCount. Synced passkeys that
	// always report 0/0 are valid and permitted.
	if (rec.SignCount > 0 || newSignCount > 0) && newSignCount <= rec.SignCount {
		return nil, ErrPasskeyClonedOrReplayed
	}
	rec.SignCount = newSignCount
	rec.LastUsedAt = usedAt
	rec.BackupState = backupState
	return rec.Clone(), nil
}

// RenamePasskey updates the user-visible Label of a passkey owned by accountID.
func (s *MemoryStore) RenamePasskey(ctx context.Context, accountID, credentialID, newLabel string) (*PasskeyRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	norm := normalizeBase64URLID(credentialID)
	cleanLabel := strings.TrimSpace(newLabel)
	if cleanLabel == "" {
		cleanLabel = "Passkey"
	}
	if len(cleanLabel) > 120 {
		cleanLabel = cleanLabel[:120]
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.passkeys[norm]
	if !ok || rec.AccountID != accountID {
		return nil, ErrPasskeyUnknownCredential
	}
	rec.Label = cleanLabel
	return rec.Clone(), nil
}

// DeletePasskey deletes a passkey owned by accountID.
func (s *MemoryStore) DeletePasskey(ctx context.Context, accountID, credentialID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	norm := normalizeBase64URLID(credentialID)
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.passkeys[norm]
	if !ok || rec.AccountID != accountID {
		return ErrPasskeyUnknownCredential
	}
	delete(s.passkeys, norm)
	return nil
}

// RelyingPartyEntityJSON is the W3C WebAuthn PublicKeyCredentialRpEntity JSON representation.
type RelyingPartyEntityJSON struct {
	Name string `json:"name"`
	ID   string `json:"id"`
}

// PublicKeyCredentialUserEntityJSON is the W3C WebAuthn PublicKeyCredentialUserEntity JSON representation.
type PublicKeyCredentialUserEntityJSON struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
}

// PubKeyCredParamJSON specifies an accepted COSE algorithm in WebAuthn registration options.
type PubKeyCredParamJSON struct {
	Type string `json:"type"`
	Alg  int64  `json:"alg"`
}

// PublicKeyCredentialDescriptorJSON identifies an existing credential in excludeCredentials or allowCredentials.
type PublicKeyCredentialDescriptorJSON struct {
	Type       string   `json:"type"`
	ID         string   `json:"id"`
	Transports []string `json:"transports,omitempty"`
}

// AuthenticatorSelectionJSON configures authenticator attachment, discoverability, and UV preferences.
type AuthenticatorSelectionJSON struct {
	AuthenticatorAttachment string `json:"authenticatorAttachment,omitempty"`
	ResidentKey             string `json:"residentKey"`
	RequireResidentKey      bool   `json:"requireResidentKey"`
	UserVerification        string `json:"userVerification"`
}

// PublicKeyCredentialCreationOptionsJSON matches W3C WebAuthn L3 PublicKeyCredential.parseCreationOptionsFromJSON().
type PublicKeyCredentialCreationOptionsJSON struct {
	RP                     RelyingPartyEntityJSON                    `json:"rp"`
	User                   PublicKeyCredentialUserEntityJSON         `json:"user"`
	Challenge              string                                    `json:"challenge"`
	PubKeyCredParams       []PubKeyCredParamJSON                     `json:"pubKeyCredParams"`
	Timeout                int                                       `json:"timeout"`
	ExcludeCredentials     []PublicKeyCredentialDescriptorJSON       `json:"excludeCredentials,omitempty"`
	AuthenticatorSelection AuthenticatorSelectionJSON                `json:"authenticatorSelection"`
	Attestation            string                                    `json:"attestation"`
	Extensions             *AuthenticationExtensionsClientInputsJSON `json:"extensions,omitempty"`
}

// PublicKeyCredentialRequestOptionsJSON matches W3C WebAuthn L3 PublicKeyCredential.parseRequestOptionsFromJSON().
type PublicKeyCredentialRequestOptionsJSON struct {
	Challenge        string                                    `json:"challenge"`
	Timeout          int                                       `json:"timeout"`
	RPID             string                                    `json:"rpId"`
	AllowCredentials []PublicKeyCredentialDescriptorJSON       `json:"allowCredentials,omitempty"`
	UserVerification string                                    `json:"userVerification"`
	Mediation        string                                    `json:"mediation,omitempty"`
	Extensions       *AuthenticationExtensionsClientInputsJSON `json:"extensions,omitempty"`
}

// PasskeyRegistrationOptions customizes a BeginPasskeyRegistration ceremony.
type PasskeyRegistrationOptions struct {
	// Promotion sets authenticatorAttachment="platform" for post-sign-in passkey upsell prompts.
	// Leave false on account settings/management screens so cross-platform security keys also work.
	Promotion        bool
	UserVerification string
	RPID             string
	Label            string
	EnablePRF        bool
	PRFEvalFirst     []byte
	PRFEvalSecond    []byte
}

// PasskeyLoginOptions customizes a BeginPasskeyLogin ceremony.
type PasskeyLoginOptions struct {
	TenantID             string
	AccountID            string // Optional: if set (e.g. step-up) and ConditionalMediation is false, populates allowCredentials for that account.
	UserVerification     string
	RPID                 string
	ConditionalMediation bool
	EnablePRF            bool
	PRFEvalFirst         []byte
	PRFEvalSecond        []byte
	PRFEvalByCredential  map[string]WebAuthnPRFValues
}

func (a *Authenticator) passkeyStore() (PasskeyStore, error) {
	ps, ok := a.cfg.Store.(PasskeyStore)
	if !ok {
		return nil, ErrPasskeyNotSupported
	}
	return ps, nil
}

func (a *Authenticator) effectiveRPID(override string) (string, error) {
	rpID := strings.ToLower(strings.TrimSpace(override))
	if rpID == "" {
		rpID = strings.ToLower(strings.TrimSpace(a.cfg.WebAuthn.RPID))
	}
	if rpID == "" {
		rpID = "localhost"
	}
	return rpID, nil
}

func (a *Authenticator) effectiveUV(override string) string {
	uv := strings.ToLower(strings.TrimSpace(override))
	if uv == "" {
		uv = strings.ToLower(strings.TrimSpace(a.cfg.WebAuthn.DefaultUserVerification))
	}
	switch uv {
	case "required", "preferred", "discouraged":
		return uv
	default:
		return "preferred"
	}
}

func (a *Authenticator) effectiveAttestationConveyance() string {
	conv := strings.ToLower(strings.TrimSpace(a.cfg.WebAuthn.AttestationConveyance))
	switch conv {
	case AttestationConveyanceNone, AttestationConveyanceIndirect, AttestationConveyanceDirect, AttestationConveyanceEnterprise:
		return conv
	default:
		return AttestationConveyanceNone
	}
}

func (a *Authenticator) webAuthnAttestationPolicy(now time.Time) WebAuthnAttestationPolicy {
	return WebAuthnAttestationPolicy{
		RequireAttestation:        a.cfg.WebAuthn.RequireAttestation,
		AllowedAttestationFormats: slices.Clone(a.cfg.WebAuthn.AllowedAttestationFormats),
		TrustedAttestationRoots:   a.cfg.WebAuthn.TrustedAttestationRoots,
		AllowedAAGUIDs:            slices.Clone(a.cfg.WebAuthn.AllowedAAGUIDs),
		Now:                       now,
	}
}

func normalizeBase64URLID(raw string) string {
	return strings.TrimRight(strings.TrimSpace(raw), "=")
}

func decodeBase64URLBytes(raw string) ([]byte, error) {
	clean := normalizeBase64URLID(raw)
	if clean == "" {
		return nil, ErrPasskeyInvalidAttestation
	}
	return base64.RawURLEncoding.DecodeString(clean)
}

func (a *Authenticator) verifyWebAuthnOrigin(origin string, rpID string) error {
	normOrigin, err := canonicalizeOrigin(origin)
	if err != nil {
		return ErrPasskeyOriginMismatch
	}
	if len(a.cfg.WebAuthn.AllowedOrigins) > 0 {
		for _, allowed := range a.cfg.WebAuthn.AllowedOrigins {
			if ca, err := canonicalizeOrigin(allowed); err == nil && ca == normOrigin {
				return nil
			}
		}
		return ErrPasskeyOriginMismatch
	}
	u, err := url.Parse(normOrigin)
	if err != nil {
		return ErrPasskeyOriginMismatch
	}
	host := strings.ToLower(u.Hostname())
	if rpID == "localhost" || rpID == "127.0.0.1" {
		if (u.Scheme == "http" || u.Scheme == "https") && host == rpID {
			return nil
		}
		return ErrPasskeyOriginMismatch
	}
	if u.Scheme == "https" && (host == rpID || strings.HasSuffix(host, "."+rpID)) {
		return nil
	}
	return ErrPasskeyOriginMismatch
}

func canonicalizeOrigin(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.Path != "" && u.Path != "/" {
		return "", ErrPasskeyOriginMismatch
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if port != "" {
		return scheme + "://" + host + ":" + port, nil
	}
	return scheme + "://" + host, nil
}

// BeginPasskeyRegistration creates W3C WebAuthn PublicKeyCredentialCreationOptionsJSON for an
// authenticated Account and persists a single-use PurposeWebAuthnRegister challenge on the server.
func (a *Authenticator) BeginPasskeyRegistration(ctx context.Context, accountID string, opts PasskeyRegistrationOptions) (*PublicKeyCredentialCreationOptionsJSON, error) {
	ps, err := a.passkeyStore()
	if err != nil {
		return nil, err
	}
	acct, err := a.cfg.Store.GetAccountByID(ctx, strings.TrimSpace(accountID))
	if err != nil {
		return nil, err
	}
	now := a.now()
	if err := checkAccountEligibility(acct, now, a.cfg.RequireEmailVerification); err != nil {
		return nil, err
	}

	rpID, err := a.effectiveRPID(opts.RPID)
	if err != nil {
		return nil, err
	}
	uv := a.effectiveUV(opts.UserVerification)
	extensions, err := buildRegistrationExtensionsJSON(opts)
	if err != nil {
		return nil, err
	}

	existing, err := ps.ListAccountPasskeys(ctx, acct.ID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	exclude := make([]PublicKeyCredentialDescriptorJSON, 0, len(existing))
	for _, pk := range existing {
		exclude = append(exclude, PublicKeyCredentialDescriptorJSON{
			Type:       "public-key",
			ID:         pk.CredentialID,
			Transports: slices.Clone(pk.Transports),
		})
	}

	meta := map[string]string{
		"rp_id": rpID,
		"uv":    uv,
		"label": strings.TrimSpace(opts.Label),
	}
	challenge, err := a.issueChallenge(ctx, PurposeWebAuthnRegister, acct.ID, acct.TenantID, rpID, a.cfg.WebAuthn.ChallengeTTL, meta)
	if err != nil {
		return nil, err
	}

	userName := acct.Email
	if userName == "" {
		userName = acct.Username
	}
	if userName == "" {
		userName = acct.ID
	}
	displayName := strings.TrimSpace(acct.DisplayName)
	if displayName == "" {
		displayName = userName
	}

	selection := AuthenticatorSelectionJSON{
		ResidentKey:        "required",
		RequireResidentKey: true,
		UserVerification:   uv,
	}
	if opts.Promotion {
		selection.AuthenticatorAttachment = "platform"
	}

	timeoutMS := int(a.cfg.WebAuthn.ChallengeTTL.Milliseconds())
	if timeoutMS <= 0 || timeoutMS > 300000 {
		timeoutMS = 60000
	}

	return &PublicKeyCredentialCreationOptionsJSON{
		RP: RelyingPartyEntityJSON{
			Name: a.cfg.WebAuthn.RPDisplayName,
			ID:   rpID,
		},
		User: PublicKeyCredentialUserEntityJSON{
			ID:          base64.RawURLEncoding.EncodeToString([]byte(acct.ID)),
			Name:        userName,
			DisplayName: displayName,
		},
		Challenge: challenge,
		PubKeyCredParams: []PubKeyCredParamJSON{
			{Type: "public-key", Alg: COSEAlgES256},
			{Type: "public-key", Alg: COSEAlgEdDSA},
			{Type: "public-key", Alg: COSEAlgRS256},
		},
		Timeout:                timeoutMS,
		ExcludeCredentials:     exclude,
		AuthenticatorSelection: selection,
		Attestation:            a.effectiveAttestationConveyance(),
		Extensions:             extensions,
	}, nil
}

type webAuthnClientDataJSON struct {
	Type        string `json:"type"`
	Challenge   string `json:"challenge"`
	Origin      string `json:"origin"`
	CrossOrigin bool   `json:"crossOrigin,omitempty"`
}

type webAuthnRegistrationCredentialJSON struct {
	ID                      string `json:"id"`
	RawID                   string `json:"rawId"`
	Type                    string `json:"type"`
	AuthenticatorAttachment string `json:"authenticatorAttachment,omitempty"`
	Label                   string `json:"label,omitempty"`
	Response                struct {
		ClientDataJSON    string   `json:"clientDataJSON"`
		AttestationObject string   `json:"attestationObject"`
		Transports        []string `json:"transports,omitempty"`
	} `json:"response"`
}

// FinishPasskeyRegistration verifies a WebAuthn registration response (credential.toJSON()) against
// the server-persisted challenge, origin, RP ID hash, and COSE public key, then stores the PasskeyRecord.
func (a *Authenticator) FinishPasskeyRegistration(ctx context.Context, accountID string, credentialJSON []byte, optionalLabel string) (*PasskeyRecord, error) {
	rec, _, err := a.finishPasskeyRegistrationCore(ctx, accountID, credentialJSON, optionalLabel)
	return rec, err
}

func (a *Authenticator) finishPasskeyRegistrationCore(ctx context.Context, accountID string, credentialJSON []byte, optionalLabel string) (*PasskeyRecord, *WebAuthnPRFResult, error) {
	ps, err := a.passkeyStore()
	if err != nil {
		return nil, nil, err
	}
	if len(credentialJSON) == 0 || len(credentialJSON) > MaxCBORBytes*2 {
		return nil, nil, ErrPasskeyInvalidAttestation
	}

	var cred webAuthnRegistrationCredentialJSON
	if err := json.Unmarshal(credentialJSON, &cred); err != nil {
		return nil, nil, ErrPasskeyInvalidAttestation
	}
	if cred.Type != "public-key" {
		return nil, nil, ErrPasskeyInvalidAttestation
	}
	prfOut, err := parseWebAuthnClientPRFOutput(credentialJSON)
	if err != nil {
		return nil, nil, err
	}

	clientDataRaw, err := decodeBase64URLBytes(cred.Response.ClientDataJSON)
	if err != nil {
		return nil, nil, ErrPasskeyInvalidAttestation
	}
	var clientData webAuthnClientDataJSON
	if err := json.Unmarshal(clientDataRaw, &clientData); err != nil {
		return nil, nil, ErrPasskeyInvalidAttestation
	}
	if clientData.Type != "webauthn.create" || clientData.CrossOrigin {
		return nil, nil, ErrPasskeyOriginMismatch
	}

	now := a.now()
	challengeToken := normalizeBase64URLID(clientData.Challenge)
	challengeHash := sha256Hex("challenge:" + challengeToken)
	rec, err := a.cfg.Store.ConsumeChallenge(ctx, PurposeWebAuthnRegister, challengeHash, now)
	if err != nil {
		return nil, nil, err
	}
	if rec.AccountID != strings.TrimSpace(accountID) {
		return nil, nil, ErrChallengeInvalid
	}

	expectedRPID := rec.Metadata["rp_id"]
	if expectedRPID == "" {
		expectedRPID, _ = a.effectiveRPID("")
	}
	if err := a.verifyWebAuthnOrigin(clientData.Origin, expectedRPID); err != nil {
		return nil, nil, err
	}

	acct, err := a.cfg.Store.GetAccountByID(ctx, rec.AccountID)
	if err != nil {
		return nil, nil, err
	}
	if err := checkAccountEligibility(acct, now, a.cfg.RequireEmailVerification); err != nil {
		return nil, nil, err
	}

	attObjRaw, err := decodeBase64URLBytes(cred.Response.AttestationObject)
	if err != nil {
		return nil, nil, ErrPasskeyInvalidAttestation
	}
	verifiedAtt, err := VerifyWebAuthnAttestationObject(attObjRaw, clientDataRaw, a.webAuthnAttestationPolicy(now))
	if err != nil {
		return nil, nil, err
	}
	authData := verifiedAtt.AuthData

	expectedRPHash := sha256.Sum256([]byte(expectedRPID))
	if subtle.ConstantTimeCompare(authData.RPIDHash[:], expectedRPHash[:]) != 1 {
		return nil, nil, ErrPasskeyOriginMismatch
	}
	if !authData.UserPresent {
		return nil, nil, ErrPasskeyInvalidAttestation
	}
	// Enforce UV strictly according to the server-persisted challenge policy, never client input.
	if rec.Metadata["uv"] == "required" && !authData.UserVerified {
		return nil, nil, ErrPasskeyUserVerificationRequired
	}

	canonicalCredID := base64.RawURLEncoding.EncodeToString(authData.CredentialID)
	if cred.ID != "" && normalizeBase64URLID(cred.ID) != canonicalCredID {
		return nil, nil, ErrPasskeyInvalidAttestation
	}
	if cred.RawID != "" && normalizeBase64URLID(cred.RawID) != canonicalCredID {
		return nil, nil, ErrPasskeyInvalidAttestation
	}

	providerName := KnownAuthenticatorName(verifiedAtt.AAGUID)
	label := strings.TrimSpace(optionalLabel)
	if label == "" {
		label = strings.TrimSpace(cred.Label)
	}
	if label == "" {
		label = strings.TrimSpace(rec.Metadata["label"])
	}
	if label == "" {
		label = providerName
	}
	if len(label) > 120 {
		label = label[:120]
	}

	passkey := &PasskeyRecord{
		CredentialID:            canonicalCredID,
		AccountID:               acct.ID,
		TenantID:                acct.TenantID,
		PublicKeyCOSE:           authData.CredentialPublicKey,
		COSEAlg:                 authData.ParsedCOSEPublicKey.Alg,
		SignCount:               authData.SignCount,
		AAGUID:                  verifiedAtt.AAGUID,
		AttestationFormat:       verifiedAtt.Format,
		AttestationType:         verifiedAtt.AttestationType,
		ProviderDisplayName:     providerName,
		Label:                   label,
		Transports:              sanitizeTransports(cred.Response.Transports),
		AuthenticatorAttachment: sanitizeAttachment(cred.AuthenticatorAttachment),
		BackupEligible:          authData.BackupEligible,
		BackupState:             authData.BackupState,
		UserVerifiedOnCreate:    authData.UserVerified,
		PRFEnabled:              prfOut != nil && prfOut.Enabled,
		CreatedAt:               now,
	}
	if err := ps.SavePasskey(ctx, passkey); err != nil {
		return nil, nil, err
	}
	return passkey.Clone(), prfOut, nil
}

// BeginPasskeyLogin generates discoverable-credential WebAuthn request options and stores a
// single-use PurposeWebAuthnLogin challenge with server-persisted UV and RP ID policy.
func (a *Authenticator) BeginPasskeyLogin(ctx context.Context, opts PasskeyLoginOptions) (*PublicKeyCredentialRequestOptionsJSON, error) {
	ps, err := a.passkeyStore()
	if err != nil {
		return nil, err
	}
	rpID, err := a.effectiveRPID(opts.RPID)
	if err != nil {
		return nil, err
	}
	uv := a.effectiveUV(opts.UserVerification)

	var allow []PublicKeyCredentialDescriptorJSON
	challengeAccountID := strings.TrimSpace(opts.AccountID)
	if opts.ConditionalMediation {
		// Conditional UI requires discoverable resident passkeys with allowCredentials omitted.
		challengeAccountID = ""
	} else if challengeAccountID != "" {
		pks, err := ps.ListAccountPasskeys(ctx, challengeAccountID)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		for _, pk := range pks {
			allow = append(allow, PublicKeyCredentialDescriptorJSON{
				Type:       "public-key",
				ID:         pk.CredentialID,
				Transports: slices.Clone(pk.Transports),
			})
		}
	}

	extensions, err := buildLoginExtensionsJSON(opts, len(allow) > 0)
	if err != nil {
		return nil, err
	}

	meta := map[string]string{
		"rp_id": rpID,
		"uv":    uv,
	}
	if opts.ConditionalMediation {
		meta["mediation"] = "conditional"
	}
	challenge, err := a.issueChallenge(ctx, PurposeWebAuthnLogin, challengeAccountID, NormalizeTenant(opts.TenantID), rpID, a.cfg.WebAuthn.ChallengeTTL, meta)
	if err != nil {
		return nil, err
	}

	timeoutMS := int(a.cfg.WebAuthn.ChallengeTTL.Milliseconds())
	if timeoutMS <= 0 || timeoutMS > 300000 {
		timeoutMS = 60000
	}

	mediation := ""
	if opts.ConditionalMediation {
		mediation = "conditional"
	}

	return &PublicKeyCredentialRequestOptionsJSON{
		Challenge:        challenge,
		Timeout:          timeoutMS,
		RPID:             rpID,
		AllowCredentials: allow,
		UserVerification: uv,
		Mediation:        mediation,
		Extensions:       extensions,
	}, nil
}

type webAuthnAssertionCredentialJSON struct {
	ID                      string `json:"id"`
	RawID                   string `json:"rawId"`
	Type                    string `json:"type"`
	AuthenticatorAttachment string `json:"authenticatorAttachment,omitempty"`
	Response                struct {
		ClientDataJSON    string `json:"clientDataJSON"`
		AuthenticatorData string `json:"authenticatorData"`
		Signature         string `json:"signature"`
		UserHandle        string `json:"userHandle,omitempty"`
	} `json:"response"`
}

// FinishPasskeyLogin verifies a WebAuthn assertion response, enforces server-persisted UV policy
// and monotonic signCount anti-cloning, and returns an authenticated LoginResult.
func (a *Authenticator) FinishPasskeyLogin(ctx context.Context, credentialJSON []byte, clientIP, userAgent string, rememberMe bool) (*LoginResult, error) {
	ps, err := a.passkeyStore()
	if err != nil {
		return nil, err
	}
	if len(credentialJSON) == 0 || len(credentialJSON) > MaxCBORBytes*2 {
		return nil, ErrPasskeyInvalidAttestation
	}

	var cred webAuthnAssertionCredentialJSON
	if err := json.Unmarshal(credentialJSON, &cred); err != nil {
		return nil, ErrPasskeyInvalidAttestation
	}
	if cred.Type != "public-key" {
		return nil, ErrPasskeyInvalidAttestation
	}
	prfOut, err := parseWebAuthnClientPRFOutput(credentialJSON)
	if err != nil {
		return nil, err
	}
	credID := normalizeBase64URLID(cred.ID)
	if credID == "" {
		credID = normalizeBase64URLID(cred.RawID)
	}
	if credID == "" {
		return nil, ErrPasskeyInvalidAttestation
	}
	if cred.RawID != "" && normalizeBase64URLID(cred.RawID) != credID {
		return nil, ErrPasskeyInvalidAttestation
	}

	clientDataRaw, err := decodeBase64URLBytes(cred.Response.ClientDataJSON)
	if err != nil {
		return nil, ErrPasskeyInvalidAttestation
	}
	var clientData webAuthnClientDataJSON
	if err := json.Unmarshal(clientDataRaw, &clientData); err != nil {
		return nil, ErrPasskeyInvalidAttestation
	}
	if clientData.Type != "webauthn.get" || clientData.CrossOrigin {
		return nil, ErrPasskeyOriginMismatch
	}

	now := a.now()
	challengeToken := normalizeBase64URLID(clientData.Challenge)
	challengeHash := sha256Hex("challenge:" + challengeToken)
	rec, err := a.cfg.Store.ConsumeChallenge(ctx, PurposeWebAuthnLogin, challengeHash, now)
	if err != nil {
		return nil, err
	}

	expectedRPID := rec.Metadata["rp_id"]
	if expectedRPID == "" {
		expectedRPID, _ = a.effectiveRPID("")
	}
	if err := a.verifyWebAuthnOrigin(clientData.Origin, expectedRPID); err != nil {
		return nil, err
	}

	passkey, err := ps.GetPasskeyByCredentialID(ctx, credID)
	if err != nil {
		return nil, err // Preserves ErrPasskeyUnknownCredential for HTTP 404 + signalUnknownCredential
	}
	if rec.AccountID != "" && rec.AccountID != passkey.AccountID {
		return nil, ErrInvalidCredentials
	}

	if strings.TrimSpace(cred.Response.UserHandle) != "" {
		uhBytes, err := decodeBase64URLBytes(cred.Response.UserHandle)
		if err != nil || string(uhBytes) != passkey.AccountID {
			return nil, ErrInvalidCredentials
		}
	}

	authDataRaw, err := decodeBase64URLBytes(cred.Response.AuthenticatorData)
	if err != nil {
		return nil, ErrPasskeyInvalidAttestation
	}
	authData, err := ParseAuthenticatorData(authDataRaw)
	if err != nil {
		return nil, err
	}

	expectedRPHash := sha256.Sum256([]byte(expectedRPID))
	if subtle.ConstantTimeCompare(authData.RPIDHash[:], expectedRPHash[:]) != 1 {
		return nil, ErrPasskeyOriginMismatch
	}
	if !authData.UserPresent {
		return nil, ErrPasskeyInvalidAttestation
	}
	// If the server challenge requested UV="preferred", do NOT reject UV=false authenticators;
	// only reject UV=false when the server challenge explicitly persisted UV="required".
	if rec.Metadata["uv"] == "required" && !authData.UserVerified {
		return nil, ErrPasskeyUserVerificationRequired
	}

	coseKey, err := ParseCOSEPublicKey(passkey.PublicKeyCOSE)
	if err != nil {
		return nil, err
	}
	sigRaw, err := decodeBase64URLBytes(cred.Response.Signature)
	if err != nil {
		return nil, ErrPasskeySignatureInvalid
	}
	clientDataHash := sha256.Sum256(clientDataRaw)
	signedPayload := make([]byte, len(authDataRaw)+len(clientDataHash))
	copy(signedPayload, authDataRaw)
	copy(signedPayload[len(authDataRaw):], clientDataHash[:])

	if err := coseKey.Verify(signedPayload, sigRaw); err != nil {
		return nil, err
	}

	acct, err := a.cfg.Store.GetAccountByID(ctx, passkey.AccountID)
	if err != nil {
		return nil, ErrPasskeyUnknownCredential
	}
	if err := checkAccountEligibility(acct, now, a.cfg.RequireEmailVerification); err != nil {
		return nil, err
	}

	if _, err := ps.UpdatePasskeyUsage(ctx, passkey.CredentialID, authData.SignCount, now, authData.BackupState); err != nil {
		return nil, err
	}

	acct.LastLoginAt = now
	acct.UpdatedAt = now
	_ = a.cfg.Store.UpdateAccount(ctx, acct)

	assurance := AssuranceAAL1
	if authData.UserVerified {
		assurance = AssuranceAAL2
	}
	p := PrincipalFromAccount(acct, MethodPasskey, assurance, now)
	res := &LoginResult{
		Stage:      StageAuthenticated,
		Principal:  p,
		Account:    acct.Clone(),
		PasskeyPRF: prfOut,
	}
	if rememberMe {
		rm, err := a.IssueRememberToken(ctx, acct, userAgent)
		if err != nil {
			return nil, err
		}
		res.RememberToken = rm
	}
	return res, nil
}

// ListPasskeys returns all passkeys registered for accountID.
func (a *Authenticator) ListPasskeys(ctx context.Context, accountID string) ([]*PasskeyRecord, error) {
	ps, err := a.passkeyStore()
	if err != nil {
		return nil, err
	}
	return ps.ListAccountPasskeys(ctx, strings.TrimSpace(accountID))
}

// AcceptedPasskeyCredentialIDs returns the Base64URL credential IDs currently registered for accountID,
// ready to pass directly to PublicKeyCredential.signalAllAcceptedCredentials on the client.
func (a *Authenticator) AcceptedPasskeyCredentialIDs(ctx context.Context, accountID string) ([]string, error) {
	list, err := a.ListPasskeys(ctx, accountID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(list))
	for _, pk := range list {
		ids = append(ids, pk.CredentialID)
	}
	return ids, nil
}

// RenamePasskey updates the user-defined label of a passkey owned by accountID.
func (a *Authenticator) RenamePasskey(ctx context.Context, accountID, credentialID, newLabel string) (*PasskeyRecord, error) {
	ps, err := a.passkeyStore()
	if err != nil {
		return nil, err
	}
	return ps.RenamePasskey(ctx, strings.TrimSpace(accountID), credentialID, newLabel)
}

// DeletePasskey removes a passkey owned by accountID after verifying the account retains at least
// one other login factor (password, another passkey, or a linked OAuth2/OIDC provider), and returns
// the remaining Base64URL credential IDs for PublicKeyCredential.signalAllAcceptedCredentials.
func (a *Authenticator) DeletePasskey(ctx context.Context, accountID, credentialID string) ([]string, error) {
	ps, err := a.passkeyStore()
	if err != nil {
		return nil, err
	}
	acctID := strings.TrimSpace(accountID)
	acct, err := a.cfg.Store.GetAccountByID(ctx, acctID)
	if err != nil {
		return nil, err
	}
	if err := a.ensureCanRemoveFactor(ctx, acct, -1, 0); err != nil {
		return nil, err
	}
	if err := ps.DeletePasskey(ctx, acctID, credentialID); err != nil {
		return nil, err
	}
	return a.AcceptedPasskeyCredentialIDs(ctx, acctID)
}

func (a *Authenticator) ensureCanRemoveFactor(ctx context.Context, acct *Account, deltaPasskeys int, deltaOAuth int) error {
	factors := 0
	if strings.TrimSpace(acct.PasswordHash) != "" {
		factors++
	}
	if ps, ok := a.cfg.Store.(PasskeyStore); ok {
		if pks, err := ps.ListAccountPasskeys(ctx, acct.ID); err == nil {
			factors += len(pks) + deltaPasskeys
		}
	}
	oauthCount := len(acct.ExternalIdentities)
	if ls, ok := a.cfg.Store.(OAuthLinkStore); ok {
		if links, err := ls.ListOAuthLinks(ctx, acct.ID); err == nil && len(links) > oauthCount {
			oauthCount = len(links)
		}
	}
	factors += oauthCount + deltaOAuth
	if factors <= 0 {
		return ErrCannotRemoveLastAuthFactor
	}
	return nil
}

func sanitizeTransports(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	allowed := map[string]bool{
		"internal":    true,
		"hybrid":      true,
		"usb":         true,
		"nfc":         true,
		"ble":         true,
		"smart-card":  true,
		"cable":       true,
	}
	out := make([]string, 0, len(in))
	for _, t := range in {
		norm := strings.ToLower(strings.TrimSpace(t))
		if allowed[norm] && !slices.Contains(out, norm) {
			out = append(out, norm)
		}
	}
	return out
}

func sanitizeAttachment(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "platform":
		return "platform"
	case "cross-platform":
		return "cross-platform"
	default:
		return ""
	}
}

// HTTPAuthHandlerOptions configures turnkey net/http JSON routes for WebAuthn Passkeys and OAuth2 SSO.
type HTTPAuthHandlerOptions struct {
	SessionBridge SessionBridge
	TrustProxy    bool
}

// MountPasskeyAndOAuthRoutes registers turnkey WebAuthn Passkey and OAuth 2.0 + PKCE SSO endpoints on mux
// under prefix (default "/auth"):
//   - POST   <prefix>/passkeys/register/options
//   - POST   <prefix>/passkeys/register/verify
//   - POST   <prefix>/passkeys/login/options
//   - POST   <prefix>/passkeys/login/verify
//   - GET    <prefix>/passkeys
//   - PATCH  <prefix>/passkeys/{credentialID}
//   - DELETE <prefix>/passkeys/{credentialID}
//   - GET    <prefix>/oauth/providers
//   - GET    <prefix>/oauth/{provider}/start
//   - GET    <prefix>/oauth/{provider}/callback
//   - GET    <prefix>/oauth/links
//   - DELETE <prefix>/oauth/links/{provider}
func (a *Authenticator) MountPasskeyAndOAuthRoutes(mux *http.ServeMux, prefix string, opts HTTPAuthHandlerOptions) {
	base := "/" + strings.Trim(prefix, "/")
	if base == "/" {
		base = "/auth"
	}

	mux.HandleFunc("POST "+base+"/passkeys/register/options", func(w http.ResponseWriter, r *http.Request) {
		p, ok := PrincipalFromContext(r.Context())
		if !ok || p == nil {
			writePasskeyJSON(w, http.StatusUnauthorized, map[string]any{"error": ErrUnauthenticated.Error()})
			return
		}
		var req struct {
			Promotion        bool   `json:"promotion"`
			UserVerification string `json:"user_verification"`
			Label            string `json:"label"`
			EnablePRF        bool   `json:"enable_prf"`
			PRFEvalFirst     string `json:"prf_eval_first"`
			PRFEvalSecond    string `json:"prf_eval_second"`
		}
		if r.ContentLength > 0 {
			_ = json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req)
		}
		if r.URL.Query().Get("promotion") == "true" {
			req.Promotion = true
		}
		if r.URL.Query().Get("enable_prf") == "true" {
			req.EnablePRF = true
		}
		var prfFirst, prfSecond []byte
		if strings.TrimSpace(req.PRFEvalFirst) != "" {
			var decErr error
			prfFirst, decErr = decodeBase64URLBytes(req.PRFEvalFirst)
			if decErr != nil {
				writePasskeyJSON(w, http.StatusBadRequest, map[string]any{"error": ErrWebAuthnPRFInvalid.Error()})
				return
			}
		}
		if strings.TrimSpace(req.PRFEvalSecond) != "" {
			var decErr error
			prfSecond, decErr = decodeBase64URLBytes(req.PRFEvalSecond)
			if decErr != nil {
				writePasskeyJSON(w, http.StatusBadRequest, map[string]any{"error": ErrWebAuthnPRFInvalid.Error()})
				return
			}
		}
		options, err := a.BeginPasskeyRegistration(r.Context(), p.AccountID, PasskeyRegistrationOptions{
			Promotion:        req.Promotion,
			UserVerification: req.UserVerification,
			Label:            req.Label,
			EnablePRF:        req.EnablePRF,
			PRFEvalFirst:     prfFirst,
			PRFEvalSecond:    prfSecond,
		})
		if err != nil {
			writePasskeyJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		writePasskeyJSON(w, http.StatusOK, options)
	})

	mux.HandleFunc("POST "+base+"/passkeys/register/verify", func(w http.ResponseWriter, r *http.Request) {
		p, ok := PrincipalFromContext(r.Context())
		if !ok || p == nil {
			writePasskeyJSON(w, http.StatusUnauthorized, map[string]any{"error": ErrUnauthenticated.Error()})
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, MaxCBORBytes*2))
		if err != nil {
			writePasskeyJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid body"})
			return
		}
		rec, err := a.FinishPasskeyRegistration(r.Context(), p.AccountID, raw, r.URL.Query().Get("label"))
		if err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, ErrAccountAlreadyExists) {
				status = http.StatusConflict
			}
			writePasskeyJSON(w, status, map[string]any{"error": err.Error()})
			return
		}
		acceptedIDs, _ := a.AcceptedPasskeyCredentialIDs(r.Context(), p.AccountID)
		rpID, _ := a.effectiveRPID("")
		writePasskeyJSON(w, http.StatusCreated, map[string]any{
			"passkey":                 rec,
			"accepted_credential_ids": acceptedIDs,
			"rp_id":                   rpID,
			"user_id":                 base64.RawURLEncoding.EncodeToString([]byte(p.AccountID)),
		})
	})

	mux.HandleFunc("POST "+base+"/passkeys/login/options", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			TenantID             string `json:"tenant_id"`
			UserVerification     string `json:"user_verification"`
			ConditionalMediation bool   `json:"conditional_mediation"`
			EnablePRF            bool   `json:"enable_prf"`
			PRFEvalFirst         string `json:"prf_eval_first"`
			PRFEvalSecond        string `json:"prf_eval_second"`
		}
		if r.ContentLength > 0 {
			_ = json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req)
		}
		if r.URL.Query().Get("conditional") == "true" || r.URL.Query().Get("conditional_mediation") == "true" {
			req.ConditionalMediation = true
		}
		if r.URL.Query().Get("enable_prf") == "true" {
			req.EnablePRF = true
		}
		var prfFirst, prfSecond []byte
		if strings.TrimSpace(req.PRFEvalFirst) != "" {
			var decErr error
			prfFirst, decErr = decodeBase64URLBytes(req.PRFEvalFirst)
			if decErr != nil {
				writePasskeyJSON(w, http.StatusBadRequest, map[string]any{"error": ErrWebAuthnPRFInvalid.Error()})
				return
			}
		}
		if strings.TrimSpace(req.PRFEvalSecond) != "" {
			var decErr error
			prfSecond, decErr = decodeBase64URLBytes(req.PRFEvalSecond)
			if decErr != nil {
				writePasskeyJSON(w, http.StatusBadRequest, map[string]any{"error": ErrWebAuthnPRFInvalid.Error()})
				return
			}
		}
		options, err := a.BeginPasskeyLogin(r.Context(), PasskeyLoginOptions{
			TenantID:             req.TenantID,
			UserVerification:     req.UserVerification,
			ConditionalMediation: req.ConditionalMediation,
			EnablePRF:            req.EnablePRF,
			PRFEvalFirst:         prfFirst,
			PRFEvalSecond:        prfSecond,
		})
		if err != nil {
			writePasskeyJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		writePasskeyJSON(w, http.StatusOK, options)
	})

	mux.HandleFunc("POST "+base+"/passkeys/login/verify", func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(io.LimitReader(r.Body, MaxCBORBytes*2))
		if err != nil {
			writePasskeyJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid body"})
			return
		}
		res, err := a.FinishPasskeyLogin(r.Context(), raw, ExtractClientIP(r, opts.TrustProxy), r.UserAgent(), r.URL.Query().Get("remember_me") == "true")
		if err != nil {
			if errors.Is(err, ErrPasskeyUnknownCredential) {
				var probe struct {
					ID string `json:"id"`
				}
				_ = json.Unmarshal(raw, &probe)
				rpID, _ := a.effectiveRPID("")
				// HTTP 404 instructs @rawgo/frontend/auth to invoke PublicKeyCredential.signalUnknownCredential.
				writePasskeyJSON(w, http.StatusNotFound, map[string]any{
					"error":                 err.Error(),
					"unknown_credential_id": normalizeBase64URLID(probe.ID),
					"rp_id":                 rpID,
				})
				return
			}
			status := http.StatusUnauthorized
			if errors.Is(err, ErrPasskeyClonedOrReplayed) || errors.Is(err, ErrAccountDisabled) || errors.Is(err, ErrAccountLocked) {
				status = http.StatusForbidden
			}
			writePasskeyJSON(w, status, map[string]any{"error": err.Error()})
			return
		}
		if opts.SessionBridge != nil && res.Principal != nil {
			if err := opts.SessionBridge.EstablishSession(w, r, res.Principal); err != nil {
				writePasskeyJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
		}
		writePasskeyJSON(w, http.StatusOK, map[string]any{
			"stage":     res.Stage,
			"principal": res.Principal,
		})
	})

	mux.HandleFunc("GET "+base+"/passkeys", func(w http.ResponseWriter, r *http.Request) {
		p, ok := PrincipalFromContext(r.Context())
		if !ok || p == nil {
			writePasskeyJSON(w, http.StatusUnauthorized, map[string]any{"error": ErrUnauthenticated.Error()})
			return
		}
		list, err := a.ListPasskeys(r.Context(), p.AccountID)
		if err != nil {
			writePasskeyJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		ids := make([]string, 0, len(list))
		for _, pk := range list {
			ids = append(ids, pk.CredentialID)
		}
		rpID, _ := a.effectiveRPID("")
		writePasskeyJSON(w, http.StatusOK, map[string]any{
			"passkeys":                list,
			"accepted_credential_ids": ids,
			"rp_id":                   rpID,
			"user_id":                 base64.RawURLEncoding.EncodeToString([]byte(p.AccountID)),
		})
	})

	mux.HandleFunc("PATCH "+base+"/passkeys/{credentialID}", func(w http.ResponseWriter, r *http.Request) {
		p, ok := PrincipalFromContext(r.Context())
		if !ok || p == nil {
			writePasskeyJSON(w, http.StatusUnauthorized, map[string]any{"error": ErrUnauthenticated.Error()})
			return
		}
		var req struct {
			Label string `json:"label"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
			writePasskeyJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
			return
		}
		updated, err := a.RenamePasskey(r.Context(), p.AccountID, r.PathValue("credentialID"), req.Label)
		if err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, ErrPasskeyUnknownCredential) {
				status = http.StatusNotFound
			}
			writePasskeyJSON(w, status, map[string]any{"error": err.Error()})
			return
		}
		writePasskeyJSON(w, http.StatusOK, map[string]any{"passkey": updated})
	})

	mux.HandleFunc("DELETE "+base+"/passkeys/{credentialID}", func(w http.ResponseWriter, r *http.Request) {
		p, ok := PrincipalFromContext(r.Context())
		if !ok || p == nil {
			writePasskeyJSON(w, http.StatusUnauthorized, map[string]any{"error": ErrUnauthenticated.Error()})
			return
		}
		remainingIDs, err := a.DeletePasskey(r.Context(), p.AccountID, r.PathValue("credentialID"))
		if err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, ErrPasskeyUnknownCredential) {
				status = http.StatusNotFound
			} else if errors.Is(err, ErrCannotRemoveLastAuthFactor) {
				status = http.StatusConflict
			}
			writePasskeyJSON(w, status, map[string]any{"error": err.Error()})
			return
		}
		rpID, _ := a.effectiveRPID("")
		writePasskeyJSON(w, http.StatusOK, map[string]any{
			"deleted":                 true,
			"accepted_credential_ids": remainingIDs,
			"rp_id":                   rpID,
			"user_id":                 base64.RawURLEncoding.EncodeToString([]byte(p.AccountID)),
		})
	})

	a.mountOAuthRoutes(mux, base, opts)
}

func writePasskeyJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
