package admin

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"html"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ============================================================================
// V33 Suite 1: WordPress WebAuthn / Passkey Primary & Passwordless Sign-In
// (Pure-Go RFC 8949 CBOR + RFC 9052 COSE ES256/RS256 Verifier, Zero Deps)
// ============================================================================

var (
	// ErrPasskeyCloneDetected indicates an authenticator's signature counter regressed or failed to advance.
	ErrPasskeyCloneDetected = errors.New("admin: passkey signature counter regression detected (possible cloned authenticator)")
	// ErrWebAuthnVerification indicates a WebAuthn ceremony failed cryptographic or origin/RP verification.
	ErrWebAuthnVerification = errors.New("admin: webauthn ceremony verification failed")
)

const zeroAAGUID = "00000000-0000-0000-0000-000000000000"

// StoredPasskeyCredential models a registered WebAuthn / Passkey credential for a UserAccount.
// All `ID` and `PasskeyUserID` values are guaranteed valid unpadded Base64URL strings (`[A-Za-z0-9_-]`, `len % 4 != 1`).
type StoredPasskeyCredential struct {
	ID                   string    `json:"id"`                     // Unpadded Base64URL credential ID
	PasskeyUserID        string    `json:"passkeyUserId"`          // Unpadded Base64URL WebAuthn user handle
	UserID               string    `json:"user_id"`                // Internal UserAccount.ID
	TenantID             string    `json:"tenant_id,omitempty"`    // Tenant scope
	Name                 string    `json:"name"`                   // User nickname or AAGUID provider hint
	ProviderName         string    `json:"providerName,omitempty"` // UX-only AAGUID provider name
	AAGUID               string    `json:"aaguid"`                 // 128-bit UUID string
	CredentialType       string    `json:"credentialType"`         // "public-key"
	CredentialPublicKey  string    `json:"credentialPublicKey"`    // Unpadded Base64URL CBOR COSE_Key
	COSEAlgorithm        int64     `json:"coseAlgorithm"`          // -7 (ES256) | -257 (RS256)
	CredentialDeviceType string    `json:"credentialDeviceType"`   // "singleDevice" | "multiDevice"
	CredentialBackedUp   bool      `json:"credentialBackedUp"`     // BS flag
	Transports           []string  `json:"transports,omitempty"`   // e.g. ["internal", "hybrid"]
	SignCount            uint32    `json:"counter"`                // Monotonic signature counter
	CloneWarning         bool      `json:"cloneWarning,omitempty"` // Flagged if counter regresses
	RegisteredAt         int64     `json:"registeredAt"`           // Unix epoch seconds
	LastUsedAt           int64     `json:"lastUsedAt,omitempty"`   // Unix epoch seconds
	CreatedAt            time.Time `json:"created_at"`
}

type webauthnCeremonyClaims struct {
	NonceID        string `json:"nid"`
	ChallengeB64   string `json:"chl"`
	Purpose        string `json:"pur"` // "register" | "login"
	UserID         string `json:"uid,omitempty"`
	TenantID       string `json:"tid,omitempty"`
	RPID           string `json:"rpid"`
	ExpectedOrigin string `json:"org"`
	ExpectedUV     string `json:"uv"` // "preferred" | "required"
	ExpiresUnix    int64  `json:"exp"`
}

// PasskeyUserIDForAccount encodes `userID` as a deterministic, valid unpadded Base64URL WebAuthn `user.id`.
func PasskeyUserIDForAccount(userID string) string {
	return base64.RawURLEncoding.EncodeToString([]byte("rawgo-passkey-u1:" + strings.TrimSpace(userID)))
}

// IsValidUnpaddedBase64URL checks the WebAuthn Signal API requirement (`[A-Za-z0-9_-]+`, no `=`, `len % 4 != 1`).
func IsValidUnpaddedBase64URL(s string) bool {
	if len(s) == 0 || len(s)%4 == 1 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_'
		if !ok {
			return false
		}
	}
	return true
}

// LookupPasskeyProviderByAAGUID returns a UX-only provider display label for well-known authenticator AAGUIDs.
// Per WebAuthn guidance, AAGUID is NEVER used for security or access decisions, and zeroed AAGUIDs skip lookup.
func LookupPasskeyProviderByAAGUID(aaguid string) string {
	norm := strings.ToLower(strings.TrimSpace(aaguid))
	if norm == "" || norm == zeroAAGUID {
		return "Passkey"
	}
	switch norm {
	case "ea9b8d66-4d01-1d21-3ce4-b6b48cb575d4":
		return "Google Password Manager"
	case "fbfc3007-154e-4ecc-8c0b-6e020557d7bd", "dd4ec289-e01d-41c9-bb89-70fa845d4bf2":
		return "iCloud Keychain"
	case "bada5566-a7aa-401f-bd96-45619a55120d":
		return "1Password"
	case "08987058-cadc-4b81-b6e1-30de50dcbe96", "9ddd1817-af5a-4672-a2b9-3e3dd95000a9":
		return "Windows Hello"
	case "adce0002-35bc-c60a-648b-0b25f1f05503":
		return "Apple Touch ID"
	case "d548826e-79b4-db40-a3d8-11116f7e8349":
		return "Bitwarden"
	default:
		return "Hardware / Platform Passkey"
	}
}

// ResolveWebAuthnRPConfig resolves the server's canonical Relying Party ID (`rpId`) and expected WebAuthn origin.
func (p *Panel) ResolveWebAuthnRPConfig(r *http.Request) (rpID, rpName, expectedOrigin string) {
	rpName = "RawGo Control Plane"
	if p != nil && strings.TrimSpace(p.cfg.BrandTitle) != "" {
		rpName = strings.TrimSpace(p.cfg.BrandTitle)
	}
	siteRaw := ""
	if p != nil {
		siteRaw = strings.TrimSpace(p.cfg.SiteURL)
	}
	if siteRaw != "" {
		if u, err := url.Parse(siteRaw); err == nil && u.Host != "" {
			host := u.Hostname()
			scheme := firstNonEmpty(u.Scheme, "https")
			return strings.ToLower(host), rpName, scheme + "://" + u.Host
		}
	}
	if r != nil && strings.TrimSpace(r.Host) != "" {
		host := r.Host
		if h, _, err := net.SplitHostPort(r.Host); err == nil && h != "" {
			host = h
		}
		scheme := "http"
		if isHTTPSRequest(r) {
			scheme = "https"
		}
		return strings.ToLower(host), rpName, scheme + "://" + r.Host
	}
	return "localhost", rpName, "http://localhost"
}

func (p *Panel) signWebAuthnCeremonyTicket(claims webauthnCeremonyClaims) (string, error) {
	raw, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, p.csrf.secret)
	mac.Write([]byte("rawgo-webauthn-v1|" + payload))
	return payload + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func (p *Panel) verifyAndConsumeWebAuthnCeremonyTicket(ticket, expectedPurpose string, now time.Time) (webauthnCeremonyClaims, error) {
	parts := strings.Split(strings.TrimSpace(ticket), ".")
	if len(parts) != 2 {
		return webauthnCeremonyClaims{}, fmt.Errorf("%w: malformed ceremony ticket", ErrWebAuthnVerification)
	}
	mac := hmac.New(sha256.New, p.csrf.secret)
	mac.Write([]byte("rawgo-webauthn-v1|" + parts[0]))
	wantSig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(parts[1]), []byte(wantSig)) {
		return webauthnCeremonyClaims{}, fmt.Errorf("%w: invalid ceremony ticket signature", ErrWebAuthnVerification)
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return webauthnCeremonyClaims{}, fmt.Errorf("%w: invalid ceremony ticket encoding", ErrWebAuthnVerification)
	}
	var claims webauthnCeremonyClaims
	if err := json.Unmarshal(raw, &claims); err != nil {
		return webauthnCeremonyClaims{}, fmt.Errorf("%w: corrupt ceremony claims", ErrWebAuthnVerification)
	}
	if claims.Purpose != expectedPurpose || claims.NonceID == "" || now.Unix() > claims.ExpiresUnix {
		return webauthnCeremonyClaims{}, fmt.Errorf("%w: expired or mismatched ceremony ticket", ErrWebAuthnVerification)
	}

	p.v33PasskeyReplayMu.Lock()
	defer p.v33PasskeyReplayMu.Unlock()
	if p.v33PasskeyUsedNonces == nil {
		p.v33PasskeyUsedNonces = make(map[string]int64)
	}
	for k, exp := range p.v33PasskeyUsedNonces {
		if now.Unix() > exp {
			delete(p.v33PasskeyUsedNonces, k)
		}
	}
	if _, replay := p.v33PasskeyUsedNonces[claims.NonceID]; replay {
		return webauthnCeremonyClaims{}, fmt.Errorf("%w: ceremony challenge already consumed", ErrWebAuthnVerification)
	}
	p.v33PasskeyUsedNonces[claims.NonceID] = claims.ExpiresUnix + 60
	return claims, nil
}

func v33PasskeysSettingsKey(tenantID, userID string) string {
	return "__wp_passkeys__:" + strings.TrimSpace(tenantID) + ":" + strings.TrimSpace(userID)
}

func (p *Panel) loadUserPasskeys(tenantID, userID string) []StoredPasskeyCredential {
	if p == nil || p.cms == nil || strings.TrimSpace(userID) == "" {
		return nil
	}
	key := v33PasskeysSettingsKey(tenantID, userID)
	p.cms.mu.RLock()
	rec := p.cms.Settings[key]
	var raw string
	if rec != nil {
		raw, _ = rec["credentials_json"].(string)
	}
	p.cms.mu.RUnlock()
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []StoredPasskeyCredential
	_ = json.Unmarshal([]byte(raw), &out)
	return out
}

func (p *Panel) saveUserPasskeys(tenantID, userID string, creds []StoredPasskeyCredential) error {
	if p == nil || p.cms == nil || strings.TrimSpace(userID) == "" {
		return nil
	}
	raw, err := json.Marshal(creds)
	if err != nil {
		return err
	}
	key := v33PasskeysSettingsKey(tenantID, userID)
	p.cms.mu.Lock()
	if p.cms.Settings == nil {
		p.cms.Settings = make(map[string]Record)
	}
	p.cms.Settings[key] = Record{"credentials_json": string(raw)}
	err = p.cms.persistLocked()
	p.cms.mu.Unlock()
	return err
}

func (p *Panel) lookupPasskeyAcrossTenant(tenantID, credID string) (UserAccount, StoredPasskeyCredential, int, bool) {
	if p == nil || p.cms == nil || !IsValidUnpaddedBase64URL(credID) {
		return UserAccount{}, StoredPasskeyCredential{}, -1, false
	}
	p.cms.mu.RLock()
	users := make([]UserAccount, 0, len(p.cms.Users))
	for _, u := range p.cms.Users {
		if tenantID != "" && u.TenantID != "" && u.TenantID != tenantID {
			continue
		}
		users = append(users, u)
	}
	p.cms.mu.RUnlock()

	for _, u := range users {
		creds := p.loadUserPasskeys(u.TenantID, u.ID)
		for idx, c := range creds {
			if c.ID == credID {
				return u, c, idx, true
			}
		}
	}
	return UserAccount{}, StoredPasskeyCredential{}, -1, false
}

// ListUserPasskeys returns all registered WebAuthn passkeys for `targetUserID` (`"me"` for caller) alongside `rpId` & `passkeyUserId`.
func (p *Panel) ListUserPasskeys(ctx context.Context, actor *Principal, r *http.Request, targetUserID string) (rpID string, passkeyUserID string, creds []StoredPasskeyCredential, err error) {
	if actor == nil || strings.TrimSpace(actor.ID) == "" {
		return "", "", nil, ErrUnauthenticated
	}
	uid := strings.TrimSpace(targetUserID)
	if uid == "" || uid == "me" {
		uid = actor.ID
	}
	if uid != actor.ID {
		if err := p.checkCapability(ctx, actor, "users.edit", "users", "edit_users"); err != nil {
			return "", "", nil, err
		}
	}
	acct := p.EnsurePrincipalUserAccount(actor)
	if uid != actor.ID {
		p.cms.mu.RLock()
		u, ok := p.cms.Users[uid]
		p.cms.mu.RUnlock()
		if !ok {
			return "", "", nil, ErrNotFound
		}
		acct = u
	}
	rpID, _, _ = p.ResolveWebAuthnRPConfig(r)
	passkeyUserID = PasskeyUserIDForAccount(acct.ID)
	creds = p.loadUserPasskeys(acct.TenantID, acct.ID)
	if creds == nil {
		creds = []StoredPasskeyCredential{}
	}
	sort.Slice(creds, func(i, j int) bool { return creds[i].RegisteredAt > creds[j].RegisteredAt })
	return rpID, passkeyUserID, creds, nil
}

// RenameUserPasskey updates the custom nickname on a registered passkey.
func (p *Panel) RenameUserPasskey(ctx context.Context, actor *Principal, targetUserID, credID, newName string) (StoredPasskeyCredential, error) {
	if actor == nil || strings.TrimSpace(actor.ID) == "" {
		return StoredPasskeyCredential{}, ErrUnauthenticated
	}
	uid := firstNonEmpty(strings.TrimSpace(targetUserID), actor.ID)
	if uid == "me" {
		uid = actor.ID
	}
	if uid != actor.ID {
		if err := p.checkCapability(ctx, actor, "users.edit", "users", "edit_users"); err != nil {
			return StoredPasskeyCredential{}, err
		}
	}
	name := truncateRunes(strings.TrimSpace(newName), 80)
	if name == "" {
		return StoredPasskeyCredential{}, errors.New("admin: passkey name cannot be empty")
	}
	tid := effectiveTenantID(actor, true)
	creds := p.loadUserPasskeys(tid, uid)
	idx := slices.IndexFunc(creds, func(c StoredPasskeyCredential) bool { return c.ID == strings.TrimSpace(credID) })
	if idx < 0 {
		return StoredPasskeyCredential{}, ErrNotFound
	}
	creds[idx].Name = name
	if err := p.saveUserPasskeys(tid, uid, creds); err != nil {
		return StoredPasskeyCredential{}, err
	}
	_ = p.recordAudit(ctx, actor, "profile.passkey_renamed", "profile", credID, "Renamed passkey to "+name, nil)
	return creds[idx], nil
}

// DeleteUserPasskey deletes a registered passkey from the user's account.
func (p *Panel) DeleteUserPasskey(ctx context.Context, actor *Principal, targetUserID, credID string) error {
	if actor == nil || strings.TrimSpace(actor.ID) == "" {
		return ErrUnauthenticated
	}
	uid := firstNonEmpty(strings.TrimSpace(targetUserID), actor.ID)
	if uid == "me" {
		uid = actor.ID
	}
	if uid != actor.ID {
		if err := p.checkCapability(ctx, actor, "users.edit", "users", "edit_users"); err != nil {
			return err
		}
	}
	tid := effectiveTenantID(actor, true)
	creds := p.loadUserPasskeys(tid, uid)
	kept := make([]StoredPasskeyCredential, 0, len(creds))
	found := false
	for _, c := range creds {
		if c.ID == strings.TrimSpace(credID) {
			found = true
			continue
		}
		kept = append(kept, c)
	}
	if !found {
		return ErrNotFound
	}
	if err := p.saveUserPasskeys(tid, uid, kept); err != nil {
		return err
	}
	return p.recordAudit(ctx, actor, "profile.passkey_deleted", "profile", credID, "Deleted passkey", nil)
}

// BeginPasskeyRegistration generates W3C WebAuthn `PublicKeyCredentialCreationOptions` JSON + a signed ceremony ticket.
func (p *Panel) BeginPasskeyRegistration(ctx context.Context, pr *Principal, r *http.Request, isPromotion bool) (options map[string]any, ceremonyTicket string, err error) {
	if pr == nil || strings.TrimSpace(pr.ID) == "" {
		return nil, "", ErrUnauthenticated
	}
	acct := p.EnsurePrincipalUserAccount(pr)
	now := time.Now().UTC()
	if p.cms != nil {
		p.cms.mu.Lock()
		if _, exists := p.cms.Users[acct.ID]; !exists {
			acct.CreatedAt = now
			acct.UpdatedAt = now
			if acct.SessionEpoch <= 0 {
				acct.SessionEpoch = 1
			}
			p.cms.Users[acct.ID] = acct
			_ = p.cms.persistLocked()
		}
		p.cms.mu.Unlock()
	}

	var chal [32]byte
	if _, err := rand.Read(chal[:]); err != nil {
		return nil, "", err
	}
	chalB64 := base64.RawURLEncoding.EncodeToString(chal[:])
	rpID, rpName, expectedOrigin := p.ResolveWebAuthnRPConfig(r)

	existing := p.loadUserPasskeys(acct.TenantID, acct.ID)
	exclude := make([]map[string]any, 0, len(existing))
	for _, c := range existing {
		entry := map[string]any{
			"type": "public-key",
			"id":   c.ID,
		}
		if len(c.Transports) > 0 {
			entry["transports"] = c.Transports
		}
		exclude = append(exclude, entry)
	}

	authSel := map[string]any{
		"residentKey":        "required",
		"requireResidentKey": true,
		"userVerification":   "preferred",
	}
	if isPromotion {
		authSel["authenticatorAttachment"] = "platform"
	}

	ticket, err := p.signWebAuthnCeremonyTicket(webauthnCeremonyClaims{
		NonceID:        newRandomID("wan"),
		ChallengeB64:   chalB64,
		Purpose:        "register",
		UserID:         acct.ID,
		TenantID:       acct.TenantID,
		RPID:           rpID,
		ExpectedOrigin: expectedOrigin,
		ExpectedUV:     "preferred",
		ExpiresUnix:    now.Add(5 * time.Minute).Unix(),
	})
	if err != nil {
		return nil, "", err
	}

	opts := map[string]any{
		"challenge": chalB64,
		"rp": map[string]any{
			"id":   rpID,
			"name": rpName,
		},
		"user": map[string]any{
			"id":          PasskeyUserIDForAccount(acct.ID),
			"name":        firstNonEmpty(acct.Username, acct.Email, acct.ID),
			"displayName": firstNonEmpty(acct.DisplayName, acct.Username, acct.ID),
		},
		"pubKeyCredParams": []map[string]any{
			{"type": "public-key", "alg": -7},   // ES256 (ECDSA P-256 + SHA-256)
			{"type": "public-key", "alg": -257}, // RS256 (RSASSA-PKCS1-v1_5 + SHA-256)
		},
		"timeout":                60000,
		"attestation":            "none",
		"excludeCredentials":     exclude,
		"authenticatorSelection": authSel,
	}
	return opts, ticket, nil
}

// PasskeyRegistrationSubmission models the client `credential.toJSON()` payload submitted after `navigator.credentials.create()`.
type PasskeyRegistrationSubmission struct {
	Ticket   string `json:"ceremony_ticket"`
	Nickname string `json:"nickname,omitempty"`
	ID       string `json:"id"`
	RawID    string `json:"rawId,omitempty"`
	Type     string `json:"type"`
	Response struct {
		ClientDataJSON    string   `json:"clientDataJSON"`
		AttestationObject string   `json:"attestationObject"`
		Transports        []string `json:"transports,omitempty"`
	} `json:"response"`
}

// FinishPasskeyRegistration verifies a WebAuthn `navigator.credentials.create()` attestation response and stores the passkey.
func (p *Panel) FinishPasskeyRegistration(ctx context.Context, pr *Principal, sub PasskeyRegistrationSubmission) (StoredPasskeyCredential, error) {
	if pr == nil || strings.TrimSpace(pr.ID) == "" {
		return StoredPasskeyCredential{}, ErrUnauthenticated
	}
	now := time.Now().UTC()
	claims, err := p.verifyAndConsumeWebAuthnCeremonyTicket(sub.Ticket, "register", now)
	if err != nil {
		return StoredPasskeyCredential{}, err
	}
	if claims.UserID != pr.ID {
		return StoredPasskeyCredential{}, fmt.Errorf("%w: ceremony user mismatch", ErrWebAuthnVerification)
	}
	if sub.Type != "" && sub.Type != "public-key" {
		return StoredPasskeyCredential{}, fmt.Errorf("%w: unsupported credential type %q", ErrWebAuthnVerification, sub.Type)
	}

	clientDataBytes, err := decodeBase64URLFlexible(sub.Response.ClientDataJSON)
	if err != nil {
		return StoredPasskeyCredential{}, fmt.Errorf("%w: invalid clientDataJSON base64url", ErrWebAuthnVerification)
	}
	if err := verifyWebAuthnClientData(clientDataBytes, "webauthn.create", claims.ChallengeB64, claims.ExpectedOrigin); err != nil {
		return StoredPasskeyCredential{}, err
	}

	attObjBytes, err := decodeBase64URLFlexible(sub.Response.AttestationObject)
	if err != nil {
		return StoredPasskeyCredential{}, fmt.Errorf("%w: invalid attestationObject base64url", ErrWebAuthnVerification)
	}
	authDataBytes, err := extractAuthDataFromAttestationCBOR(attObjBytes)
	if err != nil {
		return StoredPasskeyCredential{}, err
	}
	parsedAuth, err := parseWebAuthnAuthenticatorData(authDataBytes, true)
	if err != nil {
		return StoredPasskeyCredential{}, err
	}

	wantRPHash := sha256.Sum256([]byte(claims.RPID))
	if !hmac.Equal(parsedAuth.RPIDHash[:], wantRPHash[:]) {
		return StoredPasskeyCredential{}, fmt.Errorf("%w: rpIdHash mismatch", ErrWebAuthnVerification)
	}
	if !parsedAuth.UserPresent {
		return StoredPasskeyCredential{}, fmt.Errorf("%w: User Present (UP) flag is false", ErrWebAuthnVerification)
	}
	if claims.ExpectedUV == "required" && !parsedAuth.UserVerified {
		return StoredPasskeyCredential{}, fmt.Errorf("%w: User Verified (UV) flag is required", ErrWebAuthnVerification)
	}

	// Validate COSE public key (`ES256` alg -7 or `RS256` alg -257) before persisting
	_, coseAlg, err := parseCOSEPublicKey(parsedAuth.COSEPublicKeyBytes)
	if err != nil {
		return StoredPasskeyCredential{}, err
	}

	credIDB64 := base64.RawURLEncoding.EncodeToString(parsedAuth.CredentialID)
	if sub.ID != "" && sub.ID != credIDB64 {
		return StoredPasskeyCredential{}, fmt.Errorf("%w: credential ID mismatch between envelope and authenticatorData", ErrWebAuthnVerification)
	}

	// Prevent duplicate credential ID across the tenant
	if _, _, _, exists := p.lookupPasskeyAcrossTenant(claims.TenantID, credIDB64); exists {
		return StoredPasskeyCredential{}, fmt.Errorf("%w: credential already registered", ErrConflict)
	}

	devType := "singleDevice"
	if parsedAuth.BackupEligible {
		devType = "multiDevice"
	}
	providerLabel := LookupPasskeyProviderByAAGUID(parsedAuth.AAGUID)
	displayName := truncateRunes(strings.TrimSpace(sub.Nickname), 80)
	if displayName == "" {
		displayName = providerLabel
	}

	var cleanTransports []string
	for _, tr := range sub.Response.Transports {
		t := strings.ToLower(strings.TrimSpace(tr))
		if slices.Contains([]string{"internal", "hybrid", "usb", "nfc", "ble"}, t) && !slices.Contains(cleanTransports, t) {
			cleanTransports = append(cleanTransports, t)
		}
	}

	stored := StoredPasskeyCredential{
		ID:                   credIDB64,
		PasskeyUserID:        PasskeyUserIDForAccount(pr.ID),
		UserID:               pr.ID,
		TenantID:             claims.TenantID,
		Name:                 displayName,
		ProviderName:         providerLabel,
		AAGUID:               parsedAuth.AAGUID,
		CredentialType:       "public-key",
		CredentialPublicKey:  base64.RawURLEncoding.EncodeToString(parsedAuth.COSEPublicKeyBytes),
		COSEAlgorithm:        coseAlg,
		CredentialDeviceType: devType,
		CredentialBackedUp:   parsedAuth.BackedUp,
		Transports:           cleanTransports,
		SignCount:            parsedAuth.SignCount,
		RegisteredAt:         now.Unix(),
		CreatedAt:            now,
	}

	cur := p.loadUserPasskeys(claims.TenantID, pr.ID)
	cur = append(cur, stored)
	if err := p.saveUserPasskeys(claims.TenantID, pr.ID, cur); err != nil {
		return StoredPasskeyCredential{}, err
	}
	_ = p.recordAudit(ctx, pr, "profile.passkey_registered", "profile", stored.ID,
		fmt.Sprintf("Registered passkey %q (%s, alg=%d)", stored.Name, stored.CredentialDeviceType, stored.COSEAlgorithm), nil)
	return stored, nil
}

// BeginPasskeyLogin generates discoverable WebAuthn `PublicKeyCredentialRequestOptions` (`allowCredentials: []` by default) + ceremony ticket.
func (p *Panel) BeginPasskeyLogin(r *http.Request, tenantID, optionalUsernameHint string) (options map[string]any, ceremonyTicket string, err error) {
	now := time.Now().UTC()
	var chal [32]byte
	if _, err := rand.Read(chal[:]); err != nil {
		return nil, "", err
	}
	chalB64 := base64.RawURLEncoding.EncodeToString(chal[:])
	rpID, _, expectedOrigin := p.ResolveWebAuthnRPConfig(r)

	allowCreds := []map[string]any{}
	hint := strings.TrimSpace(optionalUsernameHint)
	if hint != "" && p != nil && p.cms != nil {
		p.cms.mu.RLock()
		var matched *UserAccount
		for _, u := range p.cms.Users {
			if tenantID != "" && u.TenantID != "" && u.TenantID != tenantID {
				continue
			}
			if strings.EqualFold(u.Username, hint) || strings.EqualFold(u.Email, hint) || Slugify(hint) == u.Username {
				cp := u
				matched = &cp
				break
			}
		}
		p.cms.mu.RUnlock()
		if matched != nil {
			for _, c := range p.loadUserPasskeys(matched.TenantID, matched.ID) {
				item := map[string]any{"type": "public-key", "id": c.ID}
				if len(c.Transports) > 0 {
					item["transports"] = c.Transports
				}
				allowCreds = append(allowCreds, item)
			}
		}
	}

	ticket, err := p.signWebAuthnCeremonyTicket(webauthnCeremonyClaims{
		NonceID:        newRandomID("wan"),
		ChallengeB64:   chalB64,
		Purpose:        "login",
		TenantID:       strings.TrimSpace(tenantID),
		RPID:           rpID,
		ExpectedOrigin: expectedOrigin,
		ExpectedUV:     "preferred",
		ExpiresUnix:    now.Add(5 * time.Minute).Unix(),
	})
	if err != nil {
		return nil, "", err
	}

	opts := map[string]any{
		"challenge":        chalB64,
		"rpId":             rpID,
		"allowCredentials": allowCreds,
		"userVerification": "preferred",
		"timeout":          60000,
	}
	return opts, ticket, nil
}

// PasskeyAssertionSubmission models the client `credential.toJSON()` payload submitted after `navigator.credentials.get()`.
type PasskeyAssertionSubmission struct {
	Ticket   string `json:"ceremony_ticket"`
	ID       string `json:"id"`
	RawID    string `json:"rawId,omitempty"`
	Type     string `json:"type"`
	Response struct {
		ClientDataJSON    string `json:"clientDataJSON"`
		AuthenticatorData string `json:"authenticatorData"`
		Signature         string `json:"signature"`
		UserHandle        string `json:"userHandle,omitempty"`
	} `json:"response"`
}

// FinishPasskeyLogin verifies a WebAuthn assertion (`navigator.credentials.get()`), enforces monotonic `signCount` clone detection,
// and returns the authenticated `UserAccount` (`ErrNotFound` when credential ID is unknown so HTTP 404 triggers `signalUnknownCredential`).
func (p *Panel) FinishPasskeyLogin(ctx context.Context, sub PasskeyAssertionSubmission) (UserAccount, StoredPasskeyCredential, error) {
	now := time.Now().UTC()
	claims, err := p.verifyAndConsumeWebAuthnCeremonyTicket(sub.Ticket, "login", now)
	if err != nil {
		return UserAccount{}, StoredPasskeyCredential{}, err
	}
	credID := strings.TrimSpace(firstNonEmpty(sub.ID, sub.RawID))
	if !IsValidUnpaddedBase64URL(credID) {
		return UserAccount{}, StoredPasskeyCredential{}, ErrNotFound
	}

	acct, stored, idx, found := p.lookupPasskeyAcrossTenant(claims.TenantID, credID)
	if !found {
		return UserAccount{}, StoredPasskeyCredential{}, ErrNotFound
	}
	if acct.Status == "suspended" || acct.Status == "disabled" {
		return UserAccount{}, StoredPasskeyCredential{}, ErrForbidden
	}
	if strings.TrimSpace(sub.Response.UserHandle) != "" && sub.Response.UserHandle != stored.PasskeyUserID {
		return UserAccount{}, StoredPasskeyCredential{}, fmt.Errorf("%w: userHandle mismatch", ErrWebAuthnVerification)
	}

	clientDataBytes, err := decodeBase64URLFlexible(sub.Response.ClientDataJSON)
	if err != nil {
		return UserAccount{}, StoredPasskeyCredential{}, fmt.Errorf("%w: invalid clientDataJSON", ErrWebAuthnVerification)
	}
	if err := verifyWebAuthnClientData(clientDataBytes, "webauthn.get", claims.ChallengeB64, claims.ExpectedOrigin); err != nil {
		return UserAccount{}, StoredPasskeyCredential{}, err
	}

	authDataBytes, err := decodeBase64URLFlexible(sub.Response.AuthenticatorData)
	if err != nil {
		return UserAccount{}, StoredPasskeyCredential{}, fmt.Errorf("%w: invalid authenticatorData", ErrWebAuthnVerification)
	}
	parsedAuth, err := parseWebAuthnAuthenticatorData(authDataBytes, false)
	if err != nil {
		return UserAccount{}, StoredPasskeyCredential{}, err
	}
	wantRPHash := sha256.Sum256([]byte(claims.RPID))
	if !hmac.Equal(parsedAuth.RPIDHash[:], wantRPHash[:]) {
		return UserAccount{}, StoredPasskeyCredential{}, fmt.Errorf("%w: rpIdHash mismatch", ErrWebAuthnVerification)
	}
	if !parsedAuth.UserPresent {
		return UserAccount{}, StoredPasskeyCredential{}, fmt.Errorf("%w: User Present (UP) flag is false", ErrWebAuthnVerification)
	}
	if claims.ExpectedUV == "required" && !parsedAuth.UserVerified {
		return UserAccount{}, StoredPasskeyCredential{}, fmt.Errorf("%w: User Verified (UV) flag is required", ErrWebAuthnVerification)
	}

	sigBytes, err := decodeBase64URLFlexible(sub.Response.Signature)
	if err != nil || len(sigBytes) == 0 {
		return UserAccount{}, StoredPasskeyCredential{}, fmt.Errorf("%w: invalid assertion signature", ErrWebAuthnVerification)
	}
	cosePubBytes, err := base64.RawURLEncoding.DecodeString(stored.CredentialPublicKey)
	if err != nil {
		return UserAccount{}, StoredPasskeyCredential{}, fmt.Errorf("%w: corrupt stored COSE key", ErrWebAuthnVerification)
	}
	pubKey, coseAlg, err := parseCOSEPublicKey(cosePubBytes)
	if err != nil {
		return UserAccount{}, StoredPasskeyCredential{}, err
	}

	clientDataHash := sha256.Sum256(clientDataBytes)
	signedPayload := make([]byte, 0, len(authDataBytes)+len(clientDataHash))
	signedPayload = append(signedPayload, authDataBytes...)
	signedPayload = append(signedPayload, clientDataHash[:]...)
	digest := sha256.Sum256(signedPayload)

	if err := verifyWebAuthnSignature(pubKey, coseAlg, digest[:], sigBytes); err != nil {
		return UserAccount{}, StoredPasskeyCredential{}, err
	}

	// Monotonic signature counter clone detection (WebAuthn §7.2 Step 21)
	allCreds := p.loadUserPasskeys(acct.TenantID, acct.ID)
	if (stored.SignCount > 0 || parsedAuth.SignCount > 0) && parsedAuth.SignCount <= stored.SignCount {
		if idx >= 0 && idx < len(allCreds) {
			allCreds[idx].CloneWarning = true
			_ = p.saveUserPasskeys(acct.TenantID, acct.ID, allCreds)
		}
		_ = p.recordAudit(ctx, &Principal{ID: acct.ID, TenantID: acct.TenantID}, "auth.passkey.clone_detected", "auth", stored.ID,
			fmt.Sprintf("Passkey counter regression (%d <= %d) on %q", parsedAuth.SignCount, stored.SignCount, stored.Name), nil)
		return UserAccount{}, StoredPasskeyCredential{}, ErrPasskeyCloneDetected
	}

	if idx >= 0 && idx < len(allCreds) {
		allCreds[idx].SignCount = parsedAuth.SignCount
		allCreds[idx].LastUsedAt = now.Unix()
		allCreds[idx].CredentialBackedUp = parsedAuth.BackedUp
		stored = allCreds[idx]
		_ = p.saveUserPasskeys(acct.TenantID, acct.ID, allCreds)
	}

	p.cms.mu.Lock()
	if live, ok := p.cms.Users[acct.ID]; ok {
		live.LastLoginAt = &now
		if live.SessionEpoch <= 0 {
			live.SessionEpoch = 1
		}
		p.cms.Users[acct.ID] = live
		_ = p.cms.persistLocked()
		acct = live
	}
	p.cms.mu.Unlock()

	_ = p.recordAudit(ctx, &Principal{ID: acct.ID, Name: acct.DisplayName, TenantID: acct.TenantID}, "auth.passkey.succeeded", "auth", stored.ID,
		fmt.Sprintf("User %q signed in via passkey %q", acct.Username, stored.Name), nil)
	return acct.PublicView(), stored, nil
}

func decodeBase64URLFlexible(s string) ([]byte, error) {
	clean := strings.TrimRight(strings.TrimSpace(s), "=")
	clean = strings.ReplaceAll(strings.ReplaceAll(clean, "+", "-"), "/", "_")
	return base64.RawURLEncoding.DecodeString(clean)
}

func verifyWebAuthnClientData(raw []byte, wantType, wantChallengeB64, wantOrigin string) error {
	var cd struct {
		Type        string `json:"type"`
		Challenge   string `json:"challenge"`
		Origin      string `json:"origin"`
		CrossOrigin bool   `json:"crossOrigin"`
	}
	if err := json.Unmarshal(raw, &cd); err != nil {
		return fmt.Errorf("%w: invalid clientDataJSON: %v", ErrWebAuthnVerification, err)
	}
	if cd.Type != wantType {
		return fmt.Errorf("%w: expected clientData.type %q, got %q", ErrWebAuthnVerification, wantType, cd.Type)
	}
	gotChal, err := decodeBase64URLFlexible(cd.Challenge)
	if err != nil {
		return fmt.Errorf("%w: invalid challenge in clientDataJSON", ErrWebAuthnVerification)
	}
	wantChal, err := decodeBase64URLFlexible(wantChallengeB64)
	if err != nil || !hmac.Equal(gotChal, wantChal) {
		return fmt.Errorf("%w: challenge mismatch", ErrWebAuthnVerification)
	}
	if cd.CrossOrigin {
		return fmt.Errorf("%w: crossOrigin assertions are disallowed", ErrWebAuthnVerification)
	}
	if !strings.EqualFold(strings.TrimRight(cd.Origin, "/"), strings.TrimRight(wantOrigin, "/")) {
		return fmt.Errorf("%w: origin mismatch (got %q, expected %q)", ErrWebAuthnVerification, cd.Origin, wantOrigin)
	}
	return nil
}

type parsedAuthenticatorData struct {
	RPIDHash           [32]byte
	UserPresent        bool
	UserVerified       bool
	BackupEligible     bool
	BackedUp           bool
	SignCount          uint32
	AAGUID             string
	CredentialID       []byte
	COSEPublicKeyBytes []byte
}

func parseWebAuthnAuthenticatorData(raw []byte, requireAttestedCred bool) (parsedAuthenticatorData, error) {
	var out parsedAuthenticatorData
	if len(raw) < 37 {
		return out, fmt.Errorf("%w: authenticatorData shorter than 37 bytes", ErrWebAuthnVerification)
	}
	copy(out.RPIDHash[:], raw[0:32])
	flags := raw[32]
	out.UserPresent = (flags & 0x01) != 0
	out.UserVerified = (flags & 0x04) != 0
	out.BackupEligible = (flags & 0x08) != 0
	out.BackedUp = (flags & 0x10) != 0
	out.SignCount = binary.BigEndian.Uint32(raw[33:37])

	hasAttested := (flags & 0x40) != 0
	if requireAttestedCred && !hasAttested {
		return out, fmt.Errorf("%w: missing AT (attested credential data) flag", ErrWebAuthnVerification)
	}
	if !hasAttested {
		return out, nil
	}
	if len(raw) < 55 {
		return out, fmt.Errorf("%w: truncated attested credential header", ErrWebAuthnVerification)
	}
	aaguidBytes := raw[37:53]
	out.AAGUID = fmt.Sprintf("%s-%s-%s-%s-%s",
		hex.EncodeToString(aaguidBytes[0:4]),
		hex.EncodeToString(aaguidBytes[4:6]),
		hex.EncodeToString(aaguidBytes[6:8]),
		hex.EncodeToString(aaguidBytes[8:10]),
		hex.EncodeToString(aaguidBytes[10:16]),
	)
	credLen := int(binary.BigEndian.Uint16(raw[53:55]))
	if credLen < 1 || credLen > 1023 || len(raw) < 55+credLen+1 {
		return out, fmt.Errorf("%w: invalid credential ID length %d", ErrWebAuthnVerification, credLen)
	}
	out.CredentialID = bytes.Clone(raw[55 : 55+credLen])
	coseTail := raw[55+credLen:]
	_, nextIdx, err := decodeWebAuthnCBORItem(coseTail, 0, 0)
	if err != nil || nextIdx <= 0 {
		return out, fmt.Errorf("%w: invalid COSE public key CBOR: %v", ErrWebAuthnVerification, err)
	}
	out.COSEPublicKeyBytes = bytes.Clone(coseTail[:nextIdx])
	return out, nil
}

type cborMapPair struct {
	Key   any
	Value any
}

func decodeWebAuthnCBORItem(data []byte, pos, depth int) (any, int, error) {
	if depth > 8 {
		return nil, pos, errors.New("cbor: max recursion depth exceeded")
	}
	if pos >= len(data) {
		return nil, pos, errors.New("cbor: unexpected EOF")
	}
	ib := data[pos]
	pos++
	major := ib >> 5
	addInfo := ib & 0x1f

	readUintArg := func() (uint64, error) {
		switch {
		case addInfo < 24:
			return uint64(addInfo), nil
		case addInfo == 24:
			if pos+1 > len(data) {
				return 0, errors.New("cbor: truncated uint8")
			}
			v := uint64(data[pos])
			pos++
			return v, nil
		case addInfo == 25:
			if pos+2 > len(data) {
				return 0, errors.New("cbor: truncated uint16")
			}
			v := uint64(binary.BigEndian.Uint16(data[pos : pos+2]))
			pos += 2
			return v, nil
		case addInfo == 26:
			if pos+4 > len(data) {
				return 0, errors.New("cbor: truncated uint32")
			}
			v := uint64(binary.BigEndian.Uint32(data[pos : pos+4]))
			pos += 4
			return v, nil
		case addInfo == 27:
			if pos+8 > len(data) {
				return 0, errors.New("cbor: truncated uint64")
			}
			v := binary.BigEndian.Uint64(data[pos : pos+8])
			pos += 8
			return v, nil
		default:
			return 0, fmt.Errorf("cbor: unsupported indefinite/reserved additional info %d", addInfo)
		}
	}

	arg, err := readUintArg()
	if err != nil {
		return nil, pos, err
	}

	switch major {
	case 0: // Unsigned int
		return int64(arg), pos, nil
	case 1: // Negative int (-1 - arg)
		return -1 - int64(arg), pos, nil
	case 2: // Byte string
		if arg > 65536 || pos+int(arg) > len(data) {
			return nil, pos, errors.New("cbor: byte string exceeds bounds")
		}
		b := bytes.Clone(data[pos : pos+int(arg)])
		return b, pos + int(arg), nil
	case 3: // Text string
		if arg > 16384 || pos+int(arg) > len(data) {
			return nil, pos, errors.New("cbor: text string exceeds bounds")
		}
		s := string(data[pos : pos+int(arg)])
		return s, pos + int(arg), nil
	case 4: // Array
		if arg > 256 {
			return nil, pos, errors.New("cbor: array too large")
		}
		arr := make([]any, 0, int(arg))
		for i := 0; i < int(arg); i++ {
			elem, nextPos, eErr := decodeWebAuthnCBORItem(data, pos, depth+1)
			if eErr != nil {
				return nil, pos, eErr
			}
			arr = append(arr, elem)
			pos = nextPos
		}
		return arr, pos, nil
	case 5: // Map
		if arg > 256 {
			return nil, pos, errors.New("cbor: map too large")
		}
		pairs := make([]cborMapPair, 0, int(arg))
		for i := 0; i < int(arg); i++ {
			k, kPos, kErr := decodeWebAuthnCBORItem(data, pos, depth+1)
			if kErr != nil {
				return nil, pos, kErr
			}
			v, vPos, vErr := decodeWebAuthnCBORItem(data, kPos, depth+1)
			if vErr != nil {
				return nil, pos, vErr
			}
			pairs = append(pairs, cborMapPair{Key: k, Value: v})
			pos = vPos
		}
		return pairs, pos, nil
	case 7: // Simple / Booleans
		switch addInfo {
		case 20:
			return false, pos, nil
		case 21:
			return true, pos, nil
		case 22, 23:
			return nil, pos, nil
		}
	}
	return nil, pos, fmt.Errorf("cbor: unsupported major type %d", major)
}

func extractAuthDataFromAttestationCBOR(attObj []byte) ([]byte, error) {
	val, _, err := decodeWebAuthnCBORItem(attObj, 0, 0)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid attestationObject CBOR: %v", ErrWebAuthnVerification, err)
	}
	pairs, ok := val.([]cborMapPair)
	if !ok {
		return nil, fmt.Errorf("%w: attestationObject is not a CBOR map", ErrWebAuthnVerification)
	}
	for _, kv := range pairs {
		if ks, ok := kv.Key.(string); ok && ks == "authData" {
			if b, okB := kv.Value.([]byte); okB && len(b) >= 37 {
				return b, nil
			}
		}
	}
	return nil, fmt.Errorf("%w: authData missing from attestationObject", ErrWebAuthnVerification)
}

func parseCOSEPublicKey(coseBytes []byte) (crypto.PublicKey, int64, error) {
	val, _, err := decodeWebAuthnCBORItem(coseBytes, 0, 0)
	if err != nil {
		return nil, 0, fmt.Errorf("%w: invalid COSE_Key CBOR: %v", ErrWebAuthnVerification, err)
	}
	pairs, ok := val.([]cborMapPair)
	if !ok {
		return nil, 0, fmt.Errorf("%w: COSE_Key is not a CBOR map", ErrWebAuthnVerification)
	}
	intMap := make(map[int64]any, len(pairs))
	for _, kv := range pairs {
		if ik, okI := kv.Key.(int64); okI {
			intMap[ik] = kv.Value
		}
	}
	kty, _ := intMap[1].(int64)
	alg, _ := intMap[3].(int64)

	switch {
	case kty == 2 && alg == -7: // EC2 ES256 (P-256)
		crv, _ := intMap[-1].(int64)
		xBytes, _ := intMap[-2].([]byte)
		yBytes, _ := intMap[-3].([]byte)
		if crv != 1 || len(xBytes) != 32 || len(yBytes) != 32 {
			return nil, 0, fmt.Errorf("%w: invalid ES256 P-256 COSE coordinates", ErrWebAuthnVerification)
		}
		uncompressed := make([]byte, 65)
		uncompressed[0] = 0x04
		copy(uncompressed[1:33], xBytes)
		copy(uncompressed[33:65], yBytes)
		if _, cErr := ecdh.P256().NewPublicKey(uncompressed); cErr != nil {
			return nil, 0, fmt.Errorf("%w: EC point not on P-256 curve", ErrWebAuthnVerification)
		}
		return &ecdsa.PublicKey{
			Curve: elliptic.P256(),
			X:     new(big.Int).SetBytes(xBytes),
			Y:     new(big.Int).SetBytes(yBytes),
		}, -7, nil

	case kty == 3 && alg == -257: // RSA RS256
		nBytes, _ := intMap[-1].([]byte)
		eBytes, _ := intMap[-2].([]byte)
		if len(nBytes) < 256 || len(eBytes) == 0 || len(eBytes) > 8 {
			return nil, 0, fmt.Errorf("%w: invalid RS256 modulus or exponent", ErrWebAuthnVerification)
		}
		eInt := int(new(big.Int).SetBytes(eBytes).Int64())
		if eInt < 3 || eInt%2 == 0 {
			return nil, 0, fmt.Errorf("%w: invalid RSA public exponent", ErrWebAuthnVerification)
		}
		return &rsa.PublicKey{
			N: new(big.Int).SetBytes(nBytes),
			E: eInt,
		}, -257, nil
	}
	return nil, 0, fmt.Errorf("%w: unsupported COSE key type %d / alg %d", ErrWebAuthnVerification, kty, alg)
}

func verifyWebAuthnSignature(pub crypto.PublicKey, alg int64, sha256Digest, sig []byte) error {
	switch alg {
	case -7:
		ecPub, ok := pub.(*ecdsa.PublicKey)
		if !ok || !ecdsa.VerifyASN1(ecPub, sha256Digest, sig) {
			return fmt.Errorf("%w: ES256 signature verification failed", ErrWebAuthnVerification)
		}
		return nil
	case -257:
		rsaPub, ok := pub.(*rsa.PublicKey)
		if !ok || rsa.VerifyPKCS1v15(rsaPub, crypto.SHA256, sha256Digest, sig) != nil {
			return fmt.Errorf("%w: RS256 signature verification failed", ErrWebAuthnVerification)
		}
		return nil
	default:
		return fmt.Errorf("%w: unsupported signature algorithm %d", ErrWebAuthnVerification, alg)
	}
}

// BuildWebAuthnES256AttestationObject encodes a spec-compliant CBOR `attestationObject` (`fmt: "none"`)
// from `rpID`, `flags`, `signCount`, `aaguid`, `credentialID`, and an `*ecdsa.PublicKey` (P-256).
// Useful for deterministic full-ceremony integration tests without requiring external WebAuthn libraries.
func BuildWebAuthnES256AttestationObject(rpID string, flags byte, signCount uint32, aaguid [16]byte, credID []byte, pub *ecdsa.PublicKey) ([]byte, error) {
	if pub == nil || pub.X == nil || pub.Y == nil || len(credID) == 0 {
		return nil, errors.New("admin: invalid P-256 public key or credential ID")
	}
	xBytes := pub.X.FillBytes(make([]byte, 32))
	yBytes := pub.Y.FillBytes(make([]byte, 32))

	// Encode COSE_Key map with 5 entries: {1: 2, 3: -7, -1: 1, -2: x(32B), -3: y(32B)}
	var cose bytes.Buffer
	cose.WriteByte(0xa5)                 // map(5)
	cose.Write([]byte{0x01, 0x02})       // 1 (kty): 2 (EC2)
	cose.Write([]byte{0x03, 0x26})       // 3 (alg): -7 (ES256 -> -1 - 6 = 0x26)
	cose.Write([]byte{0x20, 0x01})       // -1 (crv): 1 (P-256)
	cose.Write([]byte{0x21, 0x58, 0x20}) // -2 (x): bstr(32)
	cose.Write(xBytes)
	cose.Write([]byte{0x22, 0x58, 0x20}) // -3 (y): bstr(32)
	cose.Write(yBytes)

	rpHash := sha256.Sum256([]byte(rpID))
	var authData bytes.Buffer
	authData.Write(rpHash[:])
	authData.WriteByte(flags | 0x40) // Ensure AT flag set
	var scBuf [4]byte
	binary.BigEndian.PutUint32(scBuf[:], signCount)
	authData.Write(scBuf[:])
	authData.Write(aaguid[:])
	var lenBuf [2]byte
	binary.BigEndian.PutUint16(lenBuf[:], uint16(len(credID)))
	authData.Write(lenBuf[:])
	authData.Write(credID)
	authData.Write(cose.Bytes())

	adBytes := authData.Bytes()
	var att bytes.Buffer
	att.WriteByte(0xa3) // map(3): "fmt", "attStmt", "authData"
	att.Write([]byte{0x63, 'f', 'm', 't', 0x64, 'n', 'o', 'n', 'e'})
	att.Write([]byte{0x67, 'a', 't', 't', 'S', 't', 'm', 't', 0xa0}) // empty map
	att.Write([]byte{0x68, 'a', 'u', 't', 'h', 'D', 'a', 't', 'a'})
	if len(adBytes) < 256 {
		att.Write([]byte{0x58, byte(len(adBytes))})
	} else {
		att.WriteByte(0x59)
		_ = binary.Write(&att, binary.BigEndian, uint16(len(adBytes)))
	}
	att.Write(adBytes)
	return att.Bytes(), nil
}

// ============================================================================
// V33 Suite 2: WordPress Block Pattern Directory, Curated Pattern Packs &
// REST `/wp-json/wp/v2/block-patterns/patterns` + `/categories`
// ============================================================================

// BlockPatternCategorySpec models a WordPress `WP_Block_Pattern_Categories_Registry` entry.
type BlockPatternCategorySpec struct {
	Name        string `json:"name"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// CuratedPatternPack bundles zero-network, one-click installable Gutenberg/Studio patterns.
type CuratedPatternPack struct {
	Slug        string                `json:"slug"`
	Title       string                `json:"title"`
	Description string                `json:"description"`
	Category    string                `json:"category"`
	Version     string                `json:"version"`
	Patterns    []CustomPatternRecord `json:"patterns"`
}

// DefaultBlockPatternCategories returns canonical WordPress 6.x block pattern categories.
func DefaultBlockPatternCategories() []BlockPatternCategorySpec {
	return []BlockPatternCategorySpec{
		{Name: "featured", Label: "Featured", Description: "Curated hero, callout, and editorial highlights."},
		{Name: "banners", Label: "Banners", Description: "Full-width announcements and hero headers."},
		{Name: "call-to-action", Label: "Call to Action", Description: "Conversion prompts and action buttons."},
		{Name: "columns", Label: "Columns", Description: "Multi-column comparison and feature layouts."},
		{Name: "text", Label: "Text", Description: "Structured prose, pull-quotes, and footnotes."},
		{Name: "query", Label: "Posts & Query Loop", Description: "Dynamic post grids and archive feeds."},
		{Name: "header", Label: "Headers", Description: "Site header navigation compositions."},
		{Name: "footer", Label: "Footers", Description: "Colophon and multi-column footer layouts."},
		{Name: "reusable", Label: "Synced Patterns", Description: "Reusable wp_block patterns."},
	}
}

// RegisterBlockPatternCategory registers or updates a custom Block Pattern Category on `p`.
func (p *Panel) RegisterBlockPatternCategory(spec BlockPatternCategorySpec) error {
	slug := Slugify(spec.Name)
	if slug == "" {
		return errors.New("admin: pattern category name is required")
	}
	spec.Name = slug
	if strings.TrimSpace(spec.Label) == "" {
		spec.Label = slug
	}
	p.mu.Lock()
	if p.patternCategories == nil {
		p.patternCategories = make(map[string]BlockPatternCategorySpec)
	}
	p.patternCategories[slug] = spec
	p.mu.Unlock()
	return nil
}

// ListBlockPatternCategories returns all built-in, custom-registered, and pattern-inferred categories sorted by name.
func (p *Panel) ListBlockPatternCategories(tenantID string) []BlockPatternCategorySpec {
	byName := make(map[string]BlockPatternCategorySpec)
	for _, c := range DefaultBlockPatternCategories() {
		byName[c.Name] = c
	}
	p.mu.RLock()
	for k, v := range p.patternCategories {
		byName[k] = v
	}
	p.mu.RUnlock()

	for _, pat := range p.ListAllPatterns(tenantID, "") {
		for _, rawCat := range pat.Categories {
			cs := Slugify(rawCat)
			if cs != "" {
				if _, exists := byName[cs]; !exists {
					byName[cs] = BlockPatternCategorySpec{Name: cs, Label: rawCat}
				}
			}
		}
	}
	out := make([]BlockPatternCategorySpec, 0, len(byName))
	for _, v := range byName {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// BuiltInCuratedPatternPacks returns remote-free curated pattern packs for `Appearance -> Pattern Directory`.
func BuiltInCuratedPatternPacks() []CuratedPatternPack {
	return []CuratedPatternPack{
		{
			Slug:        "editorial-magazine",
			Title:       "Editorial Magazine & Dispatches",
			Description: "Lead feature masthead, pull-quote interlude, and subscriber callout patterns.",
			Category:    "featured",
			Version:     "1.0.0",
			Patterns: []CustomPatternRecord{
				{
					Slug:        "mag-lead-dispatch",
					Title:       "Magazine Lead Dispatch",
					Description: "High-contrast lead story opener with deck and reading callout.",
					Categories:  []string{"featured", "banners"},
					Blocks: []ContentBlock{
						{Type: "heading", Level: 1, Text: "Long-Form Systems Journalism"},
						{Type: "paragraph", Text: "Investigating distributed infrastructure, mechanical sympathy, and durable software."},
						{Type: "quote", Text: "Simplicity is prerequisite for reliability.", Caption: "Edsger W. Dijkstra"},
					},
				},
				{
					Slug:        "mag-newsletter-cta",
					Title:       "Dispatch Reader Callout",
					Description: "Compact RSS & syndication subscription banner.",
					Categories:  []string{"call-to-action"},
					Blocks: []ContentBlock{
						{Type: "callout", Tone: "info", Text: "Follow every issue via Atom, RSS 2.0, or JSON Feed with zero tracking beacons."},
						{Type: "button", Text: "Subscribe via RSS", URL: "/feed.xml"},
					},
				},
			},
		},
		{
			Slug:        "research-symposium",
			Title:       "Academic Symposium & Proceedings",
			Description: "Call-for-papers schedule table, keynote abstract card, and proceedings query loop.",
			Category:    "columns",
			Version:     "1.0.0",
			Patterns: []CustomPatternRecord{
				{
					Slug:        "symposium-cfp-banner",
					Title:       "Symposium Call for Papers",
					Description: "Submission dates and camera-ready guidelines.",
					Categories:  []string{"banners", "call-to-action"},
					Blocks: []ContentBlock{
						{Type: "heading", Level: 2, Text: "Call for Papers — Systems & Consensus"},
						{Type: "paragraph", Text: "Submit 12-page double-blind manuscripts in PDF format."},
						{Type: "button", Text: "View Author Guidelines", URL: "/guidelines"},
					},
				},
			},
		},
		{
			Slug:        "docs-knowledge-base",
			Title:       "Technical Documentation & Runbooks",
			Description: "CLI runbook walkthroughs, warning callouts, and architecture overview blocks.",
			Category:    "text",
			Version:     "1.0.0",
			Patterns: []CustomPatternRecord{
				{
					Slug:        "runbook-incident-header",
					Title:       "Operational Runbook Header",
					Description: "Pre-flight verification steps and CLI snippet.",
					Categories:  []string{"text", "featured"},
					Blocks: []ContentBlock{
						{Type: "heading", Level: 2, Text: "Zero-Downtime Rollout Checklist"},
						{Type: "callout", Tone: "warn", Text: "Verify quorum health and checksum baselines before draining edge listeners."},
						{Type: "code", Text: "rawgo verify-deps && rawgo audit"},
					},
				},
			},
		},
	}
}

// InstallCuratedPatternPack installs all patterns from a built-in `CuratedPatternPack` into the tenant's pattern library.
func (p *Panel) InstallCuratedPatternPack(ctx context.Context, pr *Principal, packSlug string) (int, error) {
	if err := p.checkCapability(ctx, pr, "pattern.save", "patterns", "edit_theme_options"); err != nil {
		return 0, err
	}
	want := Slugify(packSlug)
	var found *CuratedPatternPack
	for _, pk := range BuiltInCuratedPatternPacks() {
		if pk.Slug == want {
			cp := pk
			found = &cp
			break
		}
	}
	if found == nil {
		return 0, ErrNotFound
	}
	installed := 0
	for _, pat := range found.Patterns {
		pat.Synced = false
		if _, err := p.SaveCustomPattern(ctx, pr, pat); err != nil {
			return installed, err
		}
		installed++
	}
	_ = p.recordAudit(ctx, pr, "patterns.pack_installed", "patterns", found.Slug,
		fmt.Sprintf("Installed curated pattern pack %q (%d patterns)", found.Title, installed), nil)
	return installed, nil
}

// ExportPatternsBundleJSON exports tenant custom patterns as a portable JSON bundle (`rawgo.patterns.v1`).
func (p *Panel) ExportPatternsBundleJSON(tenantID string) ([]byte, error) {
	all := p.ListAllPatterns(tenantID, "my-patterns")
	payload := map[string]any{
		"schema":      "rawgo.patterns.v1",
		"exported_at": time.Now().UTC().Format(time.RFC3339),
		"count":       len(all),
		"patterns":    all,
	}
	return json.MarshalIndent(payload, "", "  ")
}

// ImportPatternsBundleJSON validates and imports a `rawgo.patterns.v1` JSON pattern bundle.
func (p *Panel) ImportPatternsBundleJSON(ctx context.Context, pr *Principal, rawJSON []byte) (int, error) {
	if err := p.checkCapability(ctx, pr, "pattern.save", "patterns", "edit_theme_options"); err != nil {
		return 0, err
	}
	if len(bytes.TrimSpace(rawJSON)) == 0 || len(rawJSON) > 2<<20 {
		return 0, errors.New("admin: pattern bundle JSON must be non-empty and <= 2 MiB")
	}
	var env struct {
		Patterns []CustomPatternRecord `json:"patterns"`
	}
	if err := json.Unmarshal(rawJSON, &env); err != nil {
		return 0, fmt.Errorf("admin: invalid pattern bundle JSON: %w", err)
	}
	if len(env.Patterns) == 0 || len(env.Patterns) > 100 {
		return 0, errors.New("admin: pattern bundle must contain between 1 and 100 patterns")
	}
	imported := 0
	for _, pat := range env.Patterns {
		pat.IsBuiltIn = false
		if _, err := p.SaveCustomPattern(ctx, pr, pat); err != nil {
			return imported, err
		}
		imported++
	}
	return imported, nil
}

func serializeBlocksToGutenbergCommentMarkup(blocks []ContentBlock) string {
	var b strings.Builder
	for _, blk := range blocks {
		switch blk.Type {
		case "heading":
			lvl := blk.Level
			if lvl < 1 || lvl > 6 {
				lvl = 2
			}
			fmt.Fprintf(&b, "<!-- wp:heading {\"level\":%d} -->\n<h%d class=\"wp-block-heading\">%s</h%d>\n<!-- /wp:heading -->\n",
				lvl, lvl, html.EscapeString(blk.Text), lvl)
		case "quote":
			fmt.Fprintf(&b, "<!-- wp:quote -->\n<blockquote class=\"wp-block-quote\"><p>%s</p></blockquote>\n<!-- /wp:quote -->\n",
				html.EscapeString(blk.Text))
		case "button":
			fmt.Fprintf(&b, "<!-- wp:button -->\n<div class=\"wp-block-button\"><a class=\"wp-block-button__link\" href=%q>%s</a></div>\n<!-- /wp:button -->\n",
				html.EscapeString(blk.URL), html.EscapeString(blk.Text))
		case "code":
			fmt.Fprintf(&b, "<!-- wp:code -->\n<pre class=\"wp-block-code\"><code>%s</code></pre>\n<!-- /wp:code -->\n",
				html.EscapeString(blk.Text))
		default:
			fmt.Fprintf(&b, "<!-- wp:paragraph -->\n<p>%s</p>\n<!-- /wp:paragraph -->\n", html.EscapeString(blk.Text))
		}
	}
	return strings.TrimSpace(b.String())
}

// FormatPatternForWPREST formats a `CustomPatternRecord` for `/wp-json/wp/v2/block-patterns/patterns`.
func FormatPatternForWPREST(pat CustomPatternRecord) map[string]any {
	ns := "rawgo"
	source := "user"
	if pat.IsBuiltIn {
		ns = "core"
		source = "core"
	} else if pat.PluginSlug != "" {
		ns = pat.PluginSlug
		source = "plugin"
	}
	cats := pat.Categories
	if cats == nil {
		cats = []string{}
	}
	return map[string]any{
		"name":          ns + "/" + pat.Slug,
		"title":         pat.Title,
		"description":   pat.Description,
		"content":       serializeBlocksToGutenbergCommentMarkup(pat.Blocks),
		"blocks":        pat.Blocks,
		"categories":    cats,
		"keywords":      []string{pat.Slug},
		"viewportWidth": 1200,
		"inserter":      true,
		"source":        source,
	}
}

// ============================================================================
// V33 Suite 3: WordPress Sharded Object Cache (`wp_cache_*` + O(1) Group Flush)
// & Persistent Transients API (`set_transient` / `get_transient` / CLI)
// ============================================================================

const (
	v33ObjectCacheShardCount       = 16
	v33MaxObjectCacheItemsPerShard = 512
)

type v33CacheEntry struct {
	Value      any
	Group      string
	GroupEpoch uint64
	CreatedAt  time.Time
	ExpiresAt  time.Time // Zero means no TTL expiration
}

type v33CacheShard struct {
	mu    sync.RWMutex
	items map[string]v33CacheEntry
}

type v33ShardedObjectCache struct {
	shards       [v33ObjectCacheShardCount]v33CacheShard
	epochMu      sync.RWMutex
	tenantEpoch  map[string]uint64
	groupEpochs  map[string]uint64
	hits         atomic.Uint64
	misses       atomic.Uint64
	sets         atomic.Uint64
	deletes      atomic.Uint64
	evictions    atomic.Uint64
	groupFlushes atomic.Uint64
	fullFlushes  atomic.Uint64
}

// WPObjectCacheStats reports live runtime telemetry for `Tools -> Object Cache & Transients` and `wp cache stats`.
type WPObjectCacheStats struct {
	ActiveEntries int     `json:"active_entries"`
	Shards        int     `json:"shards"`
	Hits          uint64  `json:"hits"`
	Misses        uint64  `json:"misses"`
	HitRatioPct   float64 `json:"hit_ratio_pct"`
	Sets          uint64  `json:"sets"`
	Deletes       uint64  `json:"deletes"`
	Evictions     uint64  `json:"evictions"`
	GroupFlushes  uint64  `json:"group_flushes"`
	FullFlushes   uint64  `json:"full_flushes"`
}

// WPTransientView describes a persisted WordPress transient (`_transient_*`).
type WPTransientView struct {
	Name         string     `json:"name"`
	ValuePreview string     `json:"value_preview"`
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`
	Expired      bool       `json:"expired"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

func (p *Panel) ensureV33ObjectCache() *v33ShardedObjectCache {
	p.v33ObjCacheOnce.Do(func() {
		c := &v33ShardedObjectCache{
			tenantEpoch: make(map[string]uint64),
			groupEpochs: make(map[string]uint64),
		}
		for i := range c.shards {
			c.shards[i].items = make(map[string]v33CacheEntry)
		}
		p.v33ObjCache = c
	})
	return p.v33ObjCache
}

func v33CacheCompositeKey(tenantID, group, key string) (string, string, uint32) {
	tid := strings.TrimSpace(tenantID)
	grp := firstNonEmpty(strings.TrimSpace(group), "default")
	grpScope := tid + "|" + grp
	fullKey := grpScope + "|" + key
	h := fnv.New32a()
	_, _ = h.Write([]byte(fullKey))
	return grpScope, fullKey, h.Sum32() % v33ObjectCacheShardCount
}

func (c *v33ShardedObjectCache) currentEpochs(tid, grpScope string) uint64 {
	c.epochMu.RLock()
	ep := (c.tenantEpoch[tid] << 32) ^ c.groupEpochs[grpScope]
	c.epochMu.RUnlock()
	return ep
}

// CacheGet retrieves a value from the sharded WordPress Object Cache (`wp_cache_get`).
func (p *Panel) CacheGet(tenantID, group, key string) (any, bool) {
	c := p.ensureV33ObjectCache()
	tid := strings.TrimSpace(tenantID)
	grpScope, fullKey, shardIdx := v33CacheCompositeKey(tid, group, key)
	wantEpoch := c.currentEpochs(tid, grpScope)
	now := time.Now().UTC()

	sh := &c.shards[shardIdx]
	sh.mu.RLock()
	ent, ok := sh.items[fullKey]
	sh.mu.RUnlock()
	if !ok || ent.GroupEpoch != wantEpoch || (!ent.ExpiresAt.IsZero() && !now.Before(ent.ExpiresAt)) {
		c.misses.Add(1)
		return nil, false
	}
	c.hits.Add(1)
	return ent.Value, true
}

// CacheSet stores a value in the sharded WordPress Object Cache (`wp_cache_set`) with bounded per-shard eviction.
func (p *Panel) CacheSet(tenantID, group, key string, val any, ttl time.Duration) {
	c := p.ensureV33ObjectCache()
	tid := strings.TrimSpace(tenantID)
	grp := firstNonEmpty(strings.TrimSpace(group), "default")
	grpScope, fullKey, shardIdx := v33CacheCompositeKey(tid, grp, key)
	ep := c.currentEpochs(tid, grpScope)
	now := time.Now().UTC()
	var exp time.Time
	if ttl > 0 {
		exp = now.Add(ttl)
	}

	sh := &c.shards[shardIdx]
	sh.mu.Lock()
	if _, exists := sh.items[fullKey]; !exists && len(sh.items) >= v33MaxObjectCacheItemsPerShard {
		var oldestKey string
		var oldestTime time.Time
		evictedExpired := false
		for k, v := range sh.items {
			if !v.ExpiresAt.IsZero() && !now.Before(v.ExpiresAt) {
				delete(sh.items, k)
				c.evictions.Add(1)
				evictedExpired = true
				break
			}
			if oldestKey == "" || v.CreatedAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.CreatedAt
			}
		}
		if !evictedExpired && oldestKey != "" {
			delete(sh.items, oldestKey)
			c.evictions.Add(1)
		}
	}
	sh.items[fullKey] = v33CacheEntry{
		Value:      val,
		Group:      grp,
		GroupEpoch: ep,
		CreatedAt:  now,
		ExpiresAt:  exp,
	}
	sh.mu.Unlock()
	c.sets.Add(1)
}

// CacheAdd atomically stores `val` ONLY if `key` does not currently exist or has expired (`wp_cache_add`).
func (p *Panel) CacheAdd(tenantID, group, key string, val any, ttl time.Duration) bool {
	c := p.ensureV33ObjectCache()
	tid := strings.TrimSpace(tenantID)
	grp := firstNonEmpty(strings.TrimSpace(group), "default")
	grpScope, fullKey, shardIdx := v33CacheCompositeKey(tid, grp, key)
	ep := c.currentEpochs(tid, grpScope)
	now := time.Now().UTC()
	var exp time.Time
	if ttl > 0 {
		exp = now.Add(ttl)
	}

	sh := &c.shards[shardIdx]
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if cur, ok := sh.items[fullKey]; ok && cur.GroupEpoch == ep && (cur.ExpiresAt.IsZero() || now.Before(cur.ExpiresAt)) {
		return false
	}
	sh.items[fullKey] = v33CacheEntry{
		Value:      val,
		Group:      grp,
		GroupEpoch: ep,
		CreatedAt:  now,
		ExpiresAt:  exp,
	}
	c.sets.Add(1)
	return true
}

// CacheIncr atomically increments a numeric cache entry (`wp_cache_incr`).
func (p *Panel) CacheIncr(tenantID, group, key string, offset int64) (int64, bool) {
	c := p.ensureV33ObjectCache()
	tid := strings.TrimSpace(tenantID)
	grpScope, fullKey, shardIdx := v33CacheCompositeKey(tid, group, key)
	ep := c.currentEpochs(tid, grpScope)
	now := time.Now().UTC()

	sh := &c.shards[shardIdx]
	sh.mu.Lock()
	defer sh.mu.Unlock()
	cur, ok := sh.items[fullKey]
	if !ok || cur.GroupEpoch != ep || (!cur.ExpiresAt.IsZero() && !now.Before(cur.ExpiresAt)) {
		return 0, false
	}
	n, err := strconv.ParseInt(fmt.Sprint(cur.Value), 10, 64)
	if err != nil {
		return 0, false
	}
	next := max(int64(0), n+offset)
	cur.Value = next
	sh.items[fullKey] = cur
	return next, true
}

// CacheDelete removes a single key from the Object Cache (`wp_cache_delete`).
func (p *Panel) CacheDelete(tenantID, group, key string) bool {
	c := p.ensureV33ObjectCache()
	_, fullKey, shardIdx := v33CacheCompositeKey(strings.TrimSpace(tenantID), group, key)
	sh := &c.shards[shardIdx]
	sh.mu.Lock()
	_, existed := sh.items[fullKey]
	delete(sh.items, fullKey)
	sh.mu.Unlock()
	if existed {
		c.deletes.Add(1)
	}
	return existed
}

// CacheFlushGroup invalidates an entire WordPress cache group in O(1) (`wp_cache_flush_group`).
func (p *Panel) CacheFlushGroup(tenantID, group string) uint64 {
	c := p.ensureV33ObjectCache()
	tid := strings.TrimSpace(tenantID)
	grp := firstNonEmpty(strings.TrimSpace(group), "default")
	grpScope := tid + "|" + grp
	c.epochMu.Lock()
	c.groupEpochs[grpScope]++
	next := c.groupEpochs[grpScope]
	c.epochMu.Unlock()
	c.groupFlushes.Add(1)
	return next
}

// CacheFlushAll invalidates every cached entry for `tenantID` (`wp_cache_flush`).
func (p *Panel) CacheFlushAll(tenantID string) {
	c := p.ensureV33ObjectCache()
	tid := strings.TrimSpace(tenantID)
	c.epochMu.Lock()
	c.tenantEpoch[tid]++
	c.epochMu.Unlock()
	prefix := tid + "|"
	for i := range c.shards {
		sh := &c.shards[i]
		sh.mu.Lock()
		for k := range sh.items {
			if strings.HasPrefix(k, prefix) {
				delete(sh.items, k)
			}
		}
		sh.mu.Unlock()
	}
	c.fullFlushes.Add(1)
}

// ObjectCacheStats returns live hit/miss/eviction metrics and active item count.
func (p *Panel) ObjectCacheStats(tenantID string) WPObjectCacheStats {
	c := p.ensureV33ObjectCache()
	tid := strings.TrimSpace(tenantID)
	prefix := tid + "|"
	now := time.Now().UTC()
	active := 0
	for i := range c.shards {
		sh := &c.shards[i]
		sh.mu.RLock()
		for k, v := range sh.items {
			if !strings.HasPrefix(k, prefix) {
				continue
			}
			grpScope := tid + "|" + v.Group
			if v.GroupEpoch == c.currentEpochs(tid, grpScope) && (v.ExpiresAt.IsZero() || now.Before(v.ExpiresAt)) {
				active++
			}
		}
		sh.mu.RUnlock()
	}
	hits := c.hits.Load()
	misses := c.misses.Load()
	var ratio float64
	if hits+misses > 0 {
		ratio = float64(hits) * 100.0 / float64(hits+misses)
	}
	return WPObjectCacheStats{
		ActiveEntries: active,
		Shards:        v33ObjectCacheShardCount,
		Hits:          hits,
		Misses:        misses,
		HitRatioPct:   ratio,
		Sets:          c.sets.Load(),
		Deletes:       c.deletes.Load(),
		Evictions:     c.evictions.Load(),
		GroupFlushes:  c.groupFlushes.Load(),
		FullFlushes:   c.fullFlushes.Load(),
	}
}

type storedTransientRecord struct {
	Name      string     `json:"name"`
	Value     any        `json:"value"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	UpdatedAt time.Time  `json:"updated_at"`
}

func v33TransientsSettingsKey(tenantID string) string {
	return "__wp_transients__:" + strings.TrimSpace(tenantID)
}

func (p *Panel) loadTransientsMap(tenantID string) map[string]storedTransientRecord {
	out := make(map[string]storedTransientRecord)
	if p == nil || p.cms == nil {
		return out
	}
	key := v33TransientsSettingsKey(tenantID)
	p.cms.mu.RLock()
	rec := p.cms.Settings[key]
	var raw string
	if rec != nil {
		raw, _ = rec["transients_json"].(string)
	}
	p.cms.mu.RUnlock()
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

func (p *Panel) saveTransientsMap(tenantID string, m map[string]storedTransientRecord) error {
	if p == nil || p.cms == nil {
		return nil
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	key := v33TransientsSettingsKey(tenantID)
	p.cms.mu.Lock()
	if p.cms.Settings == nil {
		p.cms.Settings = make(map[string]Record)
	}
	p.cms.Settings[key] = Record{"transients_json": string(raw)}
	err = p.cms.persistLocked()
	p.cms.mu.Unlock()
	return err
}

// SetTransient stores a WordPress transient (`set_transient`), persisting to `CMSState` and mirroring into the `"transient"` Object Cache group.
func (p *Panel) SetTransient(_ context.Context, tenantID, name string, value any, ttl time.Duration) error {
	cleanName := strings.TrimSpace(name)
	if cleanName == "" || len(cleanName) > 172 {
		return errors.New("admin: transient name must be 1..172 characters")
	}
	now := time.Now().UTC()
	var exp *time.Time
	if ttl > 0 {
		t := now.Add(ttl)
		exp = &t
	}
	m := p.loadTransientsMap(tenantID)
	m[cleanName] = storedTransientRecord{
		Name:      cleanName,
		Value:     value,
		ExpiresAt: exp,
		UpdatedAt: now,
	}
	if err := p.saveTransientsMap(tenantID, m); err != nil {
		return err
	}
	p.CacheSet(tenantID, "transient", cleanName, value, ttl)
	return nil
}

// GetTransient retrieves a WordPress transient (`get_transient`), checking the `"transient"` Object Cache first and lazy-pruning expired entries.
func (p *Panel) GetTransient(tenantID, name string) (any, bool) {
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		return nil, false
	}
	if fastVal, ok := p.CacheGet(tenantID, "transient", cleanName); ok {
		return fastVal, true
	}
	m := p.loadTransientsMap(tenantID)
	rec, exists := m[cleanName]
	if !exists {
		return nil, false
	}
	now := time.Now().UTC()
	if rec.ExpiresAt != nil && !now.Before(*rec.ExpiresAt) {
		delete(m, cleanName)
		_ = p.saveTransientsMap(tenantID, m)
		return nil, false
	}
	var remTTL time.Duration
	if rec.ExpiresAt != nil {
		remTTL = time.Until(*rec.ExpiresAt)
	}
	p.CacheSet(tenantID, "transient", cleanName, rec.Value, remTTL)
	return rec.Value, true
}

// DeleteTransient deletes a WordPress transient (`delete_transient`) from both persistent storage and the `"transient"` cache group.
func (p *Panel) DeleteTransient(_ context.Context, tenantID, name string) bool {
	cleanName := strings.TrimSpace(name)
	p.CacheDelete(tenantID, "transient", cleanName)
	m := p.loadTransientsMap(tenantID)
	if _, exists := m[cleanName]; !exists {
		return false
	}
	delete(m, cleanName)
	_ = p.saveTransientsMap(tenantID, m)
	return true
}

// ListTransients returns all stored transients (including expired status) sorted by name.
func (p *Panel) ListTransients(tenantID string) []WPTransientView {
	m := p.loadTransientsMap(tenantID)
	now := time.Now().UTC()
	out := make([]WPTransientView, 0, len(m))
	for _, rec := range m {
		preview := truncateRunes(fmt.Sprint(rec.Value), 100)
		expired := rec.ExpiresAt != nil && !now.Before(*rec.ExpiresAt)
		out = append(out, WPTransientView{
			Name:         rec.Name,
			ValuePreview: preview,
			ExpiresAt:    rec.ExpiresAt,
			Expired:      expired,
			UpdatedAt:    rec.UpdatedAt,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// PurgeExpiredTransients removes all expired transients for `tenantID` (`delete_expired_transients`).
func (p *Panel) PurgeExpiredTransients(_ context.Context, tenantID string) int {
	m := p.loadTransientsMap(tenantID)
	now := time.Now().UTC()
	purged := 0
	for k, rec := range m {
		if rec.ExpiresAt != nil && !now.Before(*rec.ExpiresAt) {
			delete(m, k)
			p.CacheDelete(tenantID, "transient", k)
			purged++
		}
	}
	if purged > 0 {
		_ = p.saveTransientsMap(tenantID, m)
	}
	return purged
}
