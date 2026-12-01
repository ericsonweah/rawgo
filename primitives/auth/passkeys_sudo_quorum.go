package auth

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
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

var (
	// ErrSudoNoRegisteredPasskeys is returned when passkey reauthentication is requested for a user with zero credentials,
	// preventing regression to empty allowCredentials / discoverable credentials.
	ErrSudoNoRegisteredPasskeys = errors.New("auth: signed-in user has no registered passkeys for constrained reauthentication")
	// ErrSudoUnknownCredential is returned when the presented credential ID is not registered on the server (HTTP 404).
	ErrSudoUnknownCredential = errors.New("auth: unknown passkey credential id")
	// ErrSudoCredentialOwnerMismatch is returned when a valid passkey belonging to a different user is presented (HTTP 403).
	ErrSudoCredentialOwnerMismatch = errors.New("auth: passkey credential owner does not match active signed-in user")
	// ErrSudoTicketInvalid is returned when a sudo elevation receipt is missing, expired, or tampered.
	ErrSudoTicketInvalid = errors.New("auth: fido2 sudo elevation receipt invalid or expired")
	// ErrDualControlDistinctApproverRequired is returned when the same operator attempts to satisfy multiple quorum slots.
	ErrDualControlDistinctApproverRequired = errors.New("auth: dual-control quorum requires distinct sudo-verified operators")
	// ErrDualControlNotFound is returned when looking up an unknown quorum approval ceremony.
	ErrDualControlNotFound = errors.New("auth: dual-control quorum request not found")
)

// ConstrainedSudoCredentialDescriptor maps a single pre-registered passkey into allowCredentials.
type ConstrainedSudoCredentialDescriptor struct {
	Type       string   `json:"type"`
	ID         string   `json:"id"`
	Transports []string `json:"transports,omitempty"`
}

// ConstrainedSudoReauthOptions is the W3C PublicKeyCredentialRequestOptions JSON delta for passkey reauthentication.
type ConstrainedSudoReauthOptions struct {
	CeremonyID       string                                `json:"ceremonyId"`
	Challenge        string                                `json:"challenge"`
	RPID             string                                `json:"rpId"`
	Timeout          int                                   `json:"timeout"`
	UserVerification string                                `json:"userVerification"`
	ActionScope      string                                `json:"actionScope"`
	AllowCredentials []ConstrainedSudoCredentialDescriptor `json:"allowCredentials"`
}

// SudoElevationTicket proves recent phishing-resistant hardware reauthentication (`urn:rawgo:acr:fido2-hardware`).
type SudoElevationTicket struct {
	TicketID     string    `json:"ticket_id"`
	UserID       string    `json:"user_id"`
	OrgID        string    `json:"org_id"`
	CredentialID string    `json:"credential_id"`
	ActionScope  string    `json:"action_scope"`
	ACR          string    `json:"acr"`
	SignCount    uint32    `json:"sign_count"`
	IssuedAt     time.Time `json:"issued_at"`
	ExpiresAt    time.Time `json:"expires_at"`
	ReceiptHMAC  string    `json:"receipt_hmac"`
}

// DualControlSignatureItem records one distinct operator's hardware-attested approval on a sensitive action.
type DualControlSignatureItem struct {
	ApproverUserID string    `json:"approver_user_id"`
	ApproverEmail  string    `json:"approver_email,omitempty"`
	CredentialID   string    `json:"credential_id"`
	ACR            string    `json:"acr"`
	SudoTicketID   string    `json:"sudo_ticket_id"`
	SignatureHex   string    `json:"signature_hex"`
	SignedAt       time.Time `json:"signed_at"`
}

// DualControlApprovalCeremony tracks an M-of-N hardware-attested dual-control quorum gate for destructive operations.
type DualControlApprovalCeremony struct {
	RequestID         string                     `json:"request_id"`
	OrgID             string                     `json:"org_id"`
	Action            string                     `json:"action"`
	TargetResource    string                     `json:"target_resource"`
	Reason            string                     `json:"reason"`
	RequiredApprovals int                        `json:"required_approvals"`
	CurrentApprovals  int                        `json:"current_approvals"`
	ProgressPct       int                        `json:"progress_pct"`
	Status            string                     `json:"status"` // "pending_quorum", "quorum_sealed", "rejected"
	PermitTokenHex    string                     `json:"permit_token_hex,omitempty"`
	PermitEd25519Pub  string                     `json:"permit_ed25519_pub,omitempty"`
	Approvals         []DualControlSignatureItem `json:"approvals"`
	RequestedByUserID string                     `json:"requested_by_user_id"`
	RequestedByEmail  string                     `json:"requested_by_email,omitempty"`
	CreatedAt         time.Time                  `json:"created_at"`
	UpdatedAt         time.Time                  `json:"updated_at"`
}

type pendingSudoChallenge struct {
	ceremonyID  string
	userID      string
	orgID       string
	actionScope string
	challenge   string
	rpID        string
	allowedIDs  map[string]bool
	expiresAt   time.Time
}

// FIDO2SudoQuorumEngine enforces constrained passkey reauthentication (`allowCredentials` + strict owner match)
// and M-of-N dual-control quorum approvals sealed by an Ed25519 execution permit.
type FIDO2SudoQuorumEngine struct {
	mu         sync.Mutex
	rpID       string
	origin     string
	hmacSecret []byte
	edPub      ed25519.PublicKey
	edPriv     ed25519.PrivateKey
	store      PasskeyStore
	challenges map[string]pendingSudoChallenge
	tickets    map[string]SudoElevationTicket
	requests   map[string]*DualControlApprovalCeremony
}

// NewFIDO2SudoQuorumEngine creates a hardware-backed sudo reauthentication and M-of-N dual-control quorum engine.
func NewFIDO2SudoQuorumEngine(rpID, origin string, store PasskeyStore) *FIDO2SudoQuorumEngine {
	cleanRP := strings.ToLower(strings.TrimSpace(rpID))
	if cleanRP == "" {
		cleanRP = "localhost"
	}
	cleanOrigin := strings.TrimSpace(origin)
	if cleanOrigin == "" {
		cleanOrigin = "http://" + cleanRP
	}
	if store == nil {
		store = NewMemoryStore()
	}
	sec := make([]byte, 32)
	_, _ = rand.Read(sec)
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	return &FIDO2SudoQuorumEngine{
		rpID:       cleanRP,
		origin:     cleanOrigin,
		hmacSecret: sec,
		edPub:      pub,
		edPriv:     priv,
		store:      store,
		challenges: make(map[string]pendingSudoChallenge),
		tickets:    make(map[string]SudoElevationTicket),
		requests:   make(map[string]*DualControlApprovalCeremony),
	}
}

// Store returns the underlying PasskeyStore.
func (e *FIDO2SudoQuorumEngine) Store() PasskeyStore {
	return e.store
}

// ProvisionHardwareSecurityKey registers a deterministic P-256 hardware security key via VirtualPasskeyAuthenticator
// for CLI, automated runbooks, or test ceremonies, returning the VirtualPasskeyAuthenticator and credential ID.
func (e *FIDO2SudoQuorumEngine) ProvisionHardwareSecurityKey(userID, userEmail, label string) (*VirtualPasskeyAuthenticator, string, error) {
	return e.ProvisionHardwareSecurityKeyForRPID(userID, userEmail, label, e.rpID, e.origin)
}

// ProvisionHardwareSecurityKeyForRPID registers a hardware security key bound to an explicit rpID and origin.
func (e *FIDO2SudoQuorumEngine) ProvisionHardwareSecurityKeyForRPID(userID, userEmail, label, rpID, origin string) (*VirtualPasskeyAuthenticator, string, error) {
	ctx := context.Background()
	effRP := strings.ToLower(strings.TrimSpace(rpID))
	if effRP == "" {
		effRP = e.rpID
	}
	effOrigin := strings.TrimSpace(origin)
	if effOrigin == "" {
		effOrigin = "http://" + effRP
	}
	vAuth := NewVirtualPasskeyAuthenticator(VirtualPasskeyAuthenticatorOptions{
		PreferredAlg:       COSEAlgES256,
		UserVerified:       true,
		IncrementSignCount: true,
		Attachment:         "cross-platform",
		Transports:         []string{"usb", "nfc", "internal"},
	})

	chalRaw := make([]byte, 32)
	_, _ = rand.Read(chalRaw)
	chalB64 := base64.RawURLEncoding.EncodeToString(chalRaw)
	uIDB64 := base64.RawURLEncoding.EncodeToString([]byte(strings.TrimSpace(userID)))

	createOptsJSON, err := json.Marshal(map[string]any{
		"challenge": chalB64,
		"rp": map[string]any{
			"id":   effRP,
			"name": "RawGo FIDO2 Sudo Engine",
		},
		"user": map[string]any{
			"id":          uIDB64,
			"name":        strings.TrimSpace(userEmail),
			"displayName": strings.TrimSpace(label),
		},
		"pubKeyCredParams": []map[string]any{
			{"type": "public-key", "alg": COSEAlgES256},
			{"type": "public-key", "alg": COSEAlgEdDSA},
		},
		"authenticatorSelection": map[string]any{
			"userVerification": "required",
		},
	})
	if err != nil {
		return nil, "", err
	}

	credJSON, err := vAuth.CreateCredential(createOptsJSON, effOrigin)
	if err != nil {
		return nil, "", err
	}

	var parsed webAuthnRegistrationCredentialJSON
	if err := json.Unmarshal(credJSON, &parsed); err != nil {
		return nil, "", err
	}
	clientRaw, err := decodeBase64URLBytes(parsed.Response.ClientDataJSON)
	if err != nil {
		return nil, "", err
	}
	attRaw, err := decodeBase64URLBytes(parsed.Response.AttestationObject)
	if err != nil {
		return nil, "", err
	}
	verified, err := VerifyWebAuthnAttestationObject(attRaw, clientRaw, WebAuthnAttestationPolicy{})
	if err != nil {
		return nil, "", err
	}
	ad := verified.AuthData
	credID := base64.RawURLEncoding.EncodeToString(ad.CredentialID)
	coseKey, err := ParseCOSEPublicKey(ad.CredentialPublicKey)
	if err != nil {
		return nil, "", err
	}
	rec := &PasskeyRecord{
		CredentialID:            credID,
		AccountID:               strings.TrimSpace(userID),
		PublicKeyCOSE:           ad.CredentialPublicKey,
		COSEAlg:                 coseKey.Alg,
		SignCount:               ad.SignCount,
		AAGUID:                  ad.AAGUID,
		AttestationFormat:       verified.Format,
		ProviderDisplayName:     "FIDO2 Hardware Key",
		Label:                   strings.TrimSpace(label),
		Transports:              []string{"usb", "internal"},
		AuthenticatorAttachment: "cross-platform",
		UserVerifiedOnCreate:    ad.UserVerified,
		CreatedAt:               time.Now().UTC(),
	}
	if err := e.store.SavePasskey(ctx, rec); err != nil {
		return nil, "", err
	}
	return vAuth, credID, nil
}

// BeginSudoReauth generates constrained passkey reauthentication options strictly scoped to userID's credentials.
// It NEVER returns an empty allowCredentials array, preventing regression to discoverable account-switching prompts.
func (e *FIDO2SudoQuorumEngine) BeginSudoReauth(userID, orgID, actionScope string) (ConstrainedSudoReauthOptions, error) {
	return e.BeginSudoReauthForRPID(userID, orgID, actionScope, e.rpID)
}

// BeginSudoReauthForRPID generates constrained passkey reauthentication options for an explicit relying-party ID.
func (e *FIDO2SudoQuorumEngine) BeginSudoReauthForRPID(userID, orgID, actionScope, rpID string) (ConstrainedSudoReauthOptions, error) {
	effRP := strings.ToLower(strings.TrimSpace(rpID))
	if effRP == "" {
		effRP = e.rpID
	}
	uID := strings.TrimSpace(userID)
	creds, err := e.store.ListAccountPasskeys(context.Background(), uID)
	if err != nil || len(creds) == 0 {
		return ConstrainedSudoReauthOptions{}, ErrSudoNoRegisteredPasskeys
	}

	chalRaw := make([]byte, 32)
	_, _ = rand.Read(chalRaw)
	chalB64 := base64.RawURLEncoding.EncodeToString(chalRaw)

	idRaw := make([]byte, 12)
	_, _ = rand.Read(idRaw)
	cerID := "sudo_" + hex.EncodeToString(idRaw)

	scope := strings.TrimSpace(actionScope)
	if scope == "" {
		scope = "production.sudo"
	}

	allow := make([]ConstrainedSudoCredentialDescriptor, 0, len(creds))
	allowedMap := make(map[string]bool, len(creds))
	for _, rec := range creds {
		if rec == nil {
			continue
		}
		cid := normalizeBase64URLID(rec.CredentialID)
		allow = append(allow, ConstrainedSudoCredentialDescriptor{
			Type:       "public-key",
			ID:         cid,
			Transports: rec.Transports,
		})
		allowedMap[cid] = true
		allowedMap[rec.CredentialID] = true
	}
	if len(allow) == 0 {
		return ConstrainedSudoReauthOptions{}, ErrSudoNoRegisteredPasskeys
	}

	e.mu.Lock()
	e.challenges[cerID] = pendingSudoChallenge{
		ceremonyID:  cerID,
		userID:      uID,
		orgID:       strings.TrimSpace(orgID),
		actionScope: scope,
		challenge:   chalB64,
		rpID:        effRP,
		allowedIDs:  allowedMap,
		expiresAt:   time.Now().UTC().Add(5 * time.Minute),
	}
	e.mu.Unlock()

	return ConstrainedSudoReauthOptions{
		CeremonyID:       cerID,
		Challenge:        chalB64,
		RPID:             effRP,
		Timeout:          60000,
		UserVerification: "required",
		ActionScope:      scope,
		AllowCredentials: allow,
	}, nil
}

// VerifySudoReauth verifies a W3C PublicKeyCredential assertion JSON, strictly enforcing that the credential exists
// AND belongs to activeUserID (`stored.AccountID == activeUserID`), returning an HMAC-sealed SudoElevationTicket.
func (e *FIDO2SudoQuorumEngine) VerifySudoReauth(ceremonyID, activeUserID, expectedOrigin string, assertionJSON []byte) (SudoElevationTicket, error) {
	ctx := context.Background()
	e.mu.Lock()
	pending, ok := e.challenges[strings.TrimSpace(ceremonyID)]
	if ok {
		delete(e.challenges, strings.TrimSpace(ceremonyID))
	}
	e.mu.Unlock()

	if !ok || time.Now().UTC().After(pending.expiresAt) {
		return SudoElevationTicket{}, ErrSudoTicketInvalid
	}
	if strings.TrimSpace(activeUserID) != pending.userID {
		return SudoElevationTicket{}, ErrSudoCredentialOwnerMismatch
	}

	var envelope webAuthnAssertionCredentialJSON
	if err := json.Unmarshal(assertionJSON, &envelope); err != nil {
		return SudoElevationTicket{}, fmt.Errorf("%w: %v", ErrSudoTicketInvalid, err)
	}
	credID := normalizeBase64URLID(envelope.ID)
	if credID == "" {
		credID = normalizeBase64URLID(envelope.RawID)
	}

	stored, gErr := e.store.GetPasskeyByCredentialID(ctx, credID)
	if gErr != nil || stored == nil {
		return SudoElevationTicket{}, ErrSudoUnknownCredential
	}
	// MANDATORY Account Ownership Check: reject valid passkeys belonging to a different user!
	if stored.AccountID != pending.userID || !pending.allowedIDs[credID] {
		return SudoElevationTicket{}, ErrSudoCredentialOwnerMismatch
	}

	clientDataRaw, err := decodeBase64URLBytes(envelope.Response.ClientDataJSON)
	if err != nil {
		return SudoElevationTicket{}, ErrSudoTicketInvalid
	}
	var cd webAuthnClientDataJSON
	if err := json.Unmarshal(clientDataRaw, &cd); err != nil {
		return SudoElevationTicket{}, ErrSudoTicketInvalid
	}
	if cd.Type != "webauthn.get" || cd.CrossOrigin || normalizeBase64URLID(cd.Challenge) != normalizeBase64URLID(pending.challenge) {
		return SudoElevationTicket{}, ErrSudoTicketInvalid
	}

	origin := strings.TrimSpace(expectedOrigin)
	if origin == "" {
		origin = e.origin
	}
	allowedOrigins := []string{origin, e.origin, "https://" + pending.rpID, "http://" + pending.rpID}
	originOK := false
	for _, ao := range allowedOrigins {
		if ao != "" && strings.EqualFold(ao, strings.TrimSpace(cd.Origin)) {
			originOK = true
			break
		}
	}
	if !originOK {
		return SudoElevationTicket{}, ErrSudoTicketInvalid
	}

	authDataRaw, err := decodeBase64URLBytes(envelope.Response.AuthenticatorData)
	if err != nil {
		return SudoElevationTicket{}, ErrSudoTicketInvalid
	}
	authData, err := ParseAuthenticatorData(authDataRaw)
	if err != nil {
		return SudoElevationTicket{}, err
	}
	expectedRPHash := sha256.Sum256([]byte(pending.rpID))
	if subtle.ConstantTimeCompare(authData.RPIDHash[:], expectedRPHash[:]) != 1 {
		return SudoElevationTicket{}, ErrSudoTicketInvalid
	}
	if !authData.UserPresent || !authData.UserVerified {
		return SudoElevationTicket{}, ErrSudoTicketInvalid
	}

	coseKey, err := ParseCOSEPublicKey(stored.PublicKeyCOSE)
	if err != nil {
		return SudoElevationTicket{}, err
	}
	sigRaw, err := decodeBase64URLBytes(envelope.Response.Signature)
	if err != nil {
		return SudoElevationTicket{}, ErrSudoTicketInvalid
	}
	clientDataHash := sha256.Sum256(clientDataRaw)
	signedPayload := make([]byte, len(authDataRaw)+len(clientDataHash))
	copy(signedPayload, authDataRaw)
	copy(signedPayload[len(authDataRaw):], clientDataHash[:])
	if err := coseKey.Verify(signedPayload, sigRaw); err != nil {
		return SudoElevationTicket{}, err
	}

	nextCount := max(stored.SignCount+1, authData.SignCount)
	_, _ = e.store.UpdatePasskeyUsage(ctx, credID, nextCount, time.Now().UTC(), authData.BackupState)

	return e.mintTicket(pending.userID, pending.orgID, credID, pending.actionScope, nextCount), nil
}

func (e *FIDO2SudoQuorumEngine) mintTicket(userID, orgID, credID, scope string, signCnt uint32) SudoElevationTicket {
	now := time.Now().UTC()
	exp := now.Add(15 * time.Minute)
	idRaw := make([]byte, 10)
	_, _ = rand.Read(idRaw)
	tID := "sudotk_" + hex.EncodeToString(idRaw)

	mac := hmac.New(sha256.New, e.hmacSecret)
	fmt.Fprintf(mac, "%s|%s|%s|%s|%s|%d", tID, userID, orgID, credID, scope, exp.Unix())
	tag := hex.EncodeToString(mac.Sum(nil))

	tk := SudoElevationTicket{
		TicketID:     tID,
		UserID:       userID,
		OrgID:        orgID,
		CredentialID: credID,
		ActionScope:  scope,
		ACR:          ACRPhishingResistantHardware,
		SignCount:    signCnt,
		IssuedAt:     now,
		ExpiresAt:    exp,
		ReceiptHMAC:  tag,
	}
	e.mu.Lock()
	e.tickets[tID] = tk
	e.mu.Unlock()
	return tk
}

// ValidateSudoTicket verifies that ticketID is live, unexpired, and owned by userID.
func (e *FIDO2SudoQuorumEngine) ValidateSudoTicket(ticketID, userID string) (SudoElevationTicket, error) {
	e.mu.Lock()
	tk, ok := e.tickets[strings.TrimSpace(ticketID)]
	e.mu.Unlock()
	if !ok || time.Now().UTC().After(tk.ExpiresAt) {
		return SudoElevationTicket{}, ErrSudoTicketInvalid
	}
	if tk.UserID != strings.TrimSpace(userID) {
		return SudoElevationTicket{}, ErrSudoCredentialOwnerMismatch
	}
	return tk, nil
}

// CreateDualControlRequest opens an M-of-N hardware-attested approval ceremony and optionally attaches the requester's sudo signature.
func (e *FIDO2SudoQuorumEngine) CreateDualControlRequest(
	orgID, action, targetResource, reason, requesterUserID, requesterEmail string,
	requiredApprovals int,
	initialTicket *SudoElevationTicket,
) (DualControlApprovalCeremony, error) {
	if requiredApprovals < 2 {
		requiredApprovals = 2
	}
	idRaw := make([]byte, 10)
	_, _ = rand.Read(idRaw)
	reqID := "dcr_" + hex.EncodeToString(idRaw)
	now := time.Now().UTC()

	cer := &DualControlApprovalCeremony{
		RequestID:         reqID,
		OrgID:             strings.TrimSpace(orgID),
		Action:            strings.TrimSpace(action),
		TargetResource:    strings.TrimSpace(targetResource),
		Reason:            strings.TrimSpace(reason),
		RequiredApprovals: requiredApprovals,
		Status:            "pending_quorum",
		PermitEd25519Pub:  hex.EncodeToString(e.edPub),
		RequestedByUserID: strings.TrimSpace(requesterUserID),
		RequestedByEmail:  strings.TrimSpace(requesterEmail),
		CreatedAt:         now,
		UpdatedAt:         now,
	}

	e.mu.Lock()
	e.requests[reqID] = cer
	e.mu.Unlock()

	if initialTicket != nil {
		return e.ApproveDualControlRequest(reqID, requesterUserID, requesterEmail, *initialTicket)
	}
	return *cer, nil
}

// ApproveDualControlRequest records a sudo-verified operator's signature and seals the Ed25519 QuorumExecutionPermit at M-of-N.
func (e *FIDO2SudoQuorumEngine) ApproveDualControlRequest(
	requestID, approverUserID, approverEmail string,
	ticket SudoElevationTicket,
) (DualControlApprovalCeremony, error) {
	if _, err := e.ValidateSudoTicket(ticket.TicketID, approverUserID); err != nil {
		return DualControlApprovalCeremony{}, err
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	cer, ok := e.requests[strings.TrimSpace(requestID)]
	if !ok {
		return DualControlApprovalCeremony{}, ErrDualControlNotFound
	}
	for _, existing := range cer.Approvals {
		if existing.ApproverUserID == strings.TrimSpace(approverUserID) {
			return *cer, ErrDualControlDistinctApproverRequired
		}
	}

	msg := fmt.Sprintf("rawgo-dual-control-v1|%s|%s|%s|%s|%s",
		cer.RequestID, cer.OrgID, cer.Action, cer.TargetResource, ticket.TicketID)
	sig := ed25519.Sign(e.edPriv, []byte(msg))

	cer.Approvals = append(cer.Approvals, DualControlSignatureItem{
		ApproverUserID: strings.TrimSpace(approverUserID),
		ApproverEmail:  strings.TrimSpace(approverEmail),
		CredentialID:   ticket.CredentialID,
		ACR:            ticket.ACR,
		SudoTicketID:   ticket.TicketID,
		SignatureHex:   hex.EncodeToString(sig),
		SignedAt:       time.Now().UTC(),
	})
	cer.CurrentApprovals = len(cer.Approvals)
	cer.ProgressPct = min(100, (cer.CurrentApprovals*100)/max(1, cer.RequiredApprovals))
	cer.UpdatedAt = time.Now().UTC()

	if cer.CurrentApprovals >= cer.RequiredApprovals {
		cer.Status = "quorum_sealed"
		signers := make([]string, len(cer.Approvals))
		for i, a := range cer.Approvals {
			signers[i] = a.ApproverUserID + ":" + a.CredentialID
		}
		sort.Strings(signers)
		permitPayload := fmt.Sprintf("rawgo-quorum-permit-v1|%s|%s|%s|%s",
			cer.RequestID, cer.Action, cer.TargetResource, strings.Join(signers, ","))
		permitSig := ed25519.Sign(e.edPriv, []byte(permitPayload))
		cer.PermitTokenHex = hex.EncodeToString(permitSig)
	}
	cp := *cer
	cp.Approvals = append([]DualControlSignatureItem(nil), cer.Approvals...)
	return cp, nil
}
