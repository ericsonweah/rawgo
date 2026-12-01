package auth

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
)

// IsValidUnpaddedBase64URL reports whether s is a non-empty, unpadded Base64URL string
// matching W3C WebAuthn Signal API native validation rules ([A-Za-z0-9_-]+, no '=', len % 4 != 1).
func IsValidUnpaddedBase64URL(s string) bool {
	if len(s) == 0 || len(s)%4 == 1 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'A' && c <= 'Z') ||
			(c >= 'a' && c <= 'z') ||
			(c >= '0' && c <= '9') ||
			c == '-' || c == '_'
		if !ok {
			return false
		}
	}
	return true
}

// PasskeySummaryJSON is the W3C WebAuthn Management & Signal API representation of a stored passkey.
type PasskeySummaryJSON struct {
	ID                   string   `json:"id"`
	PasskeyUserID        string   `json:"passkeyUserId"`
	CredentialType       string   `json:"credentialType"`
	CredentialDeviceType string   `json:"credentialDeviceType"`
	CredentialBackedUp   bool     `json:"credentialBackedUp"`
	AAGUID               string   `json:"aaguid"`
	ProviderName         string   `json:"providerName"`
	Name                 string   `json:"name"`
	Transports           []string `json:"transports,omitempty"`
	RegisteredAt         int64    `json:"registeredAt"`
	LastUsedAt           int64    `json:"lastUsedAt,omitempty"`
	Counter              uint32   `json:"counter"`
}

// PasskeyManagementPayloadJSON bundles the server's configured RP ID, unpadded Base64URL user ID,
// accepted credential IDs, and credential rows so clients never guess rpId from window.location.hostname.
type PasskeyManagementPayloadJSON struct {
	RPID                     string               `json:"rpId"`
	UserID                   string               `json:"userId"`
	AllAcceptedCredentialIDs []string             `json:"allAcceptedCredentialIds"`
	Credentials              []PasskeySummaryJSON `json:"credentials"`
}

// FormatPasskeyManagementList converts PasskeyRecord items into a W3C Signal API-ready management payload.
func FormatPasskeyManagementList(rpID, accountID string, records []*PasskeyRecord) PasskeyManagementPayloadJSON {
	cleanRP := strings.ToLower(strings.TrimSpace(rpID))
	if cleanRP == "" {
		cleanRP = "localhost"
	}
	encodedUserID := base64.RawURLEncoding.EncodeToString([]byte(strings.TrimSpace(accountID)))
	accepted := make([]string, 0, len(records))
	items := make([]PasskeySummaryJSON, 0, len(records))

	for _, rec := range records {
		if rec == nil {
			continue
		}
		credID := normalizeBase64URLID(rec.CredentialID)
		if !IsValidUnpaddedBase64URL(credID) {
			credID = base64.RawURLEncoding.EncodeToString([]byte(rec.CredentialID))
		}
		accepted = append(accepted, credID)

		aaguid := strings.ToLower(strings.TrimSpace(rec.AAGUID))
		if aaguid == "" {
			aaguid = "00000000-0000-0000-0000-000000000000"
		}
		provName := strings.TrimSpace(rec.ProviderDisplayName)
		if aaguid == "00000000-0000-0000-0000-000000000000" {
			if provName == "" || provName == "Passkey" {
				provName = "Device Passkey"
			}
		} else if provName == "" {
			provName = KnownAuthenticatorName(aaguid)
		}

		label := strings.TrimSpace(rec.Label)
		if label == "" {
			label = provName
		}
		devType := "singleDevice"
		if rec.BackupEligible {
			devType = "multiDevice"
		}
		var lastUsed int64
		if !rec.LastUsedAt.IsZero() {
			lastUsed = rec.LastUsedAt.UnixMilli()
		}

		items = append(items, PasskeySummaryJSON{
			ID:                   credID,
			PasskeyUserID:        encodedUserID,
			CredentialType:       "public-key",
			CredentialDeviceType: devType,
			CredentialBackedUp:   rec.BackupState,
			AAGUID:               aaguid,
			ProviderName:         provName,
			Name:                 label,
			Transports:           slices.Clone(rec.Transports),
			RegisteredAt:         rec.CreatedAt.UnixMilli(),
			LastUsedAt:           lastUsed,
			Counter:              rec.SignCount,
		})
	}

	return PasskeyManagementPayloadJSON{
		RPID:                     cleanRP,
		UserID:                   encodedUserID,
		AllAcceptedCredentialIDs: accepted,
		Credentials:              items,
	}
}

type virtualCredEntry struct {
	credIDBytes []byte
	credIDB64   string
	rpID        string
	userHandle  string
	alg         int64
	ecdsaPriv   *ecdsa.PrivateKey
	edPriv      ed25519.PrivateKey
	signCount   uint32
	transports  []string
	attachment  string
}

// VirtualPasskeyAuthenticatorOptions configures a pure-Go W3C WebAuthn Level 3 software authenticator
// for deterministic integration and end-to-end testing without external browser drivers.
type VirtualPasskeyAuthenticatorOptions struct {
	AAGUID             string // Canonical 36-char UUID; defaults to iCloud Keychain ("fbfc3007-154e-4ecc-8c0b-6e020557d7bd")
	PreferredAlg       int64  // COSEAlgES256 (-7) or COSEAlgEdDSA (-8); defaults to COSEAlgES256
	UserVerified       bool
	BackupEligible     bool
	BackupState        bool
	IncrementSignCount bool
	Attachment         string   // e.g. "platform" or "cross-platform"
	Transports         []string // e.g. []string{"internal", "hybrid"}
}

// VirtualPasskeyAuthenticator simulates a standards-compliant FIDO2 / WebAuthn authenticator in memory.
type VirtualPasskeyAuthenticator struct {
	mu   sync.Mutex
	opts VirtualPasskeyAuthenticatorOptions
	keys map[string]*virtualCredEntry
}

// NewVirtualPasskeyAuthenticator creates a new VirtualPasskeyAuthenticator.
func NewVirtualPasskeyAuthenticator(opts VirtualPasskeyAuthenticatorOptions) *VirtualPasskeyAuthenticator {
	if strings.TrimSpace(opts.AAGUID) == "" {
		opts.AAGUID = "fbfc3007-154e-4ecc-8c0b-6e020557d7bd"
	}
	if opts.PreferredAlg == 0 {
		opts.PreferredAlg = COSEAlgES256
	}
	if opts.Attachment == "" {
		opts.Attachment = "platform"
	}
	if len(opts.Transports) == 0 {
		opts.Transports = []string{"internal", "hybrid"}
	}
	return &VirtualPasskeyAuthenticator{
		opts: opts,
		keys: make(map[string]*virtualCredEntry),
	}
}

// CreateCredential executes navigator.credentials.create({ publicKey }) against creationOptionsJSON
// and returns the JSON-encoded PublicKeyCredential (matching credential.toJSON()).
func (v *VirtualPasskeyAuthenticator) CreateCredential(creationOptionsJSON []byte, origin string) ([]byte, error) {
	var opts PublicKeyCredentialCreationOptionsJSON
	if err := json.Unmarshal(creationOptionsJSON, &opts); err != nil {
		return nil, fmt.Errorf("virtual passkey: decode creation options: %w", err)
	}
	if strings.TrimSpace(opts.Challenge) == "" || strings.TrimSpace(opts.RP.ID) == "" {
		return nil, errors.New("virtual passkey: challenge and rp.id are required")
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	for _, ex := range opts.ExcludeCredentials {
		if existing, ok := v.keys[normalizeBase64URLID(ex.ID)]; ok && existing.rpID == opts.RP.ID {
			return nil, errors.New("InvalidStateError: credential already registered on virtual authenticator")
		}
	}

	alg := v.opts.PreferredAlg
	algSupported := false
	for _, p := range opts.PubKeyCredParams {
		if p.Alg == alg {
			algSupported = true
			break
		}
	}
	if !algSupported && len(opts.PubKeyCredParams) > 0 {
		alg = opts.PubKeyCredParams[0].Alg
	}

	credIDBytes := make([]byte, 24)
	if _, err := rand.Read(credIDBytes); err != nil {
		return nil, err
	}
	credIDB64 := base64.RawURLEncoding.EncodeToString(credIDBytes)

	entry := &virtualCredEntry{
		credIDBytes: credIDBytes,
		credIDB64:   credIDB64,
		rpID:        opts.RP.ID,
		userHandle:  opts.User.ID,
		alg:         alg,
		transports:  slices.Clone(v.opts.Transports),
		attachment:  v.opts.Attachment,
	}

	var coseKeyBytes []byte
	switch alg {
	case COSEAlgES256:
		priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, err
		}
		entry.ecdsaPriv = priv
		xBytes := priv.PublicKey.X.FillBytes(make([]byte, 32))
		yBytes := priv.PublicKey.Y.FillBytes(make([]byte, 32))
		coseKeyBytes, err = EncodeCBOR(map[int64]any{
			1:  int64(2), // kty: EC2
			3:  COSEAlgES256,
			-1: int64(1), // crv: P-256
			-2: xBytes,
			-3: yBytes,
		})
		if err != nil {
			return nil, err
		}
	case COSEAlgEdDSA:
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		entry.edPriv = priv
		coseKeyBytes, err = EncodeCBOR(map[int64]any{
			1:  int64(1), // kty: OKP
			3:  COSEAlgEdDSA,
			-1: int64(6), // crv: Ed25519
			-2: []byte(pub),
		})
		if err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("virtual passkey: unsupported COSE alg %d", alg)
	}

	aaguidBytes, err := parseAAGUIDBytes(v.opts.AAGUID)
	if err != nil {
		return nil, err
	}

	rpHash := sha256.Sum256([]byte(opts.RP.ID))
	flags := AuthDataFlagUP | AuthDataFlagAT
	if v.opts.UserVerified || opts.AuthenticatorSelection.UserVerification == "required" {
		flags |= AuthDataFlagUV
	}
	if v.opts.BackupEligible {
		flags |= AuthDataFlagBE
		if v.opts.BackupState {
			flags |= AuthDataFlagBS
		}
	}

	if v.opts.IncrementSignCount {
		entry.signCount = 1
	}

	var authData bytes.Buffer
	authData.Write(rpHash[:])
	authData.WriteByte(flags)
	var cntBuf [4]byte
	binary.BigEndian.PutUint32(cntBuf[:], entry.signCount)
	authData.Write(cntBuf[:])
	authData.Write(aaguidBytes)
	var lenBuf [2]byte
	binary.BigEndian.PutUint16(lenBuf[:], uint16(len(credIDBytes)))
	authData.Write(lenBuf[:])
	authData.Write(credIDBytes)
	authData.Write(coseKeyBytes)

	clientDataRaw, err := json.Marshal(map[string]any{
		"type":        "webauthn.create",
		"challenge":   opts.Challenge,
		"origin":      origin,
		"crossOrigin": false,
	})
	if err != nil {
		return nil, err
	}

	attObjRaw, err := EncodeCBOR(map[string]any{
		"fmt":      "none",
		"attStmt":  map[string]any{},
		"authData": authData.Bytes(),
	})
	if err != nil {
		return nil, err
	}

	v.keys[credIDB64] = entry

	return json.Marshal(map[string]any{
		"id":                      credIDB64,
		"rawId":                   credIDB64,
		"type":                    "public-key",
		"authenticatorAttachment": entry.attachment,
		"response": map[string]any{
			"clientDataJSON":    base64.RawURLEncoding.EncodeToString(clientDataRaw),
			"attestationObject": base64.RawURLEncoding.EncodeToString(attObjRaw),
			"transports":        entry.transports,
		},
	})
}

// GetAssertion executes navigator.credentials.get({ publicKey }) against requestOptionsJSON
// and returns the JSON-encoded PublicKeyCredential assertion (matching credential.toJSON()).
func (v *VirtualPasskeyAuthenticator) GetAssertion(requestOptionsJSON []byte, origin string) ([]byte, error) {
	var opts PublicKeyCredentialRequestOptionsJSON
	if err := json.Unmarshal(requestOptionsJSON, &opts); err != nil {
		return nil, fmt.Errorf("virtual passkey: decode request options: %w", err)
	}
	if strings.TrimSpace(opts.Challenge) == "" || strings.TrimSpace(opts.RPID) == "" {
		return nil, errors.New("virtual passkey: challenge and rpId are required")
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	var chosen *virtualCredEntry
	if len(opts.AllowCredentials) > 0 {
		for _, allow := range opts.AllowCredentials {
			if c, ok := v.keys[normalizeBase64URLID(allow.ID)]; ok && c.rpID == opts.RPID {
				chosen = c
				break
			}
		}
	} else {
		for _, c := range v.keys {
			if c.rpID == opts.RPID {
				chosen = c
				break
			}
		}
	}
	if chosen == nil {
		return nil, ErrPasskeyUnknownCredential
	}

	if v.opts.IncrementSignCount {
		chosen.signCount++
	}

	rpHash := sha256.Sum256([]byte(opts.RPID))
	flags := AuthDataFlagUP
	if v.opts.UserVerified || opts.UserVerification == "required" {
		flags |= AuthDataFlagUV
	}
	if v.opts.BackupEligible {
		flags |= AuthDataFlagBE
		if v.opts.BackupState {
			flags |= AuthDataFlagBS
		}
	}

	var authData [37]byte
	copy(authData[:32], rpHash[:])
	authData[32] = flags
	binary.BigEndian.PutUint32(authData[33:37], chosen.signCount)

	clientDataRaw, err := json.Marshal(map[string]any{
		"type":        "webauthn.get",
		"challenge":   opts.Challenge,
		"origin":      origin,
		"crossOrigin": false,
	})
	if err != nil {
		return nil, err
	}
	clientHash := sha256.Sum256(clientDataRaw)

	signed := make([]byte, 37+32)
	copy(signed[:37], authData[:])
	copy(signed[37:], clientHash[:])

	var sig []byte
	switch chosen.alg {
	case COSEAlgES256:
		digest := sha256.Sum256(signed)
		sig, err = ecdsa.SignASN1(rand.Reader, chosen.ecdsaPriv, digest[:])
		if err != nil {
			return nil, err
		}
	case COSEAlgEdDSA:
		sig = ed25519.Sign(chosen.edPriv, signed)
	default:
		return nil, fmt.Errorf("virtual passkey: unsupported COSE alg %d", chosen.alg)
	}

	return json.Marshal(map[string]any{
		"id":                      chosen.credIDB64,
		"rawId":                   chosen.credIDB64,
		"type":                    "public-key",
		"authenticatorAttachment": chosen.attachment,
		"response": map[string]any{
			"clientDataJSON":    base64.RawURLEncoding.EncodeToString(clientDataRaw),
			"authenticatorData": base64.RawURLEncoding.EncodeToString(authData[:]),
			"signature":         base64.RawURLEncoding.EncodeToString(sig),
			"userHandle":        chosen.userHandle,
		},
	})
}

func parseAAGUIDBytes(raw string) ([]byte, error) {
	norm, err := NormalizeAAGUID(raw)
	if err != nil {
		return nil, err
	}
	b, err := hex.DecodeString(strings.ReplaceAll(norm, "-", ""))
	if err != nil || len(b) != 16 {
		return nil, ErrWebAuthnAttestationInvalid
	}
	return b, nil
}
