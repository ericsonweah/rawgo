package vault

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

const vaultStateAAD = "rawgo.vault.state/v1"

type persistedKeyVersion struct {
	Version   int       `json:"version"`
	CreatedAt time.Time `json:"created_at"`
	RawKeyHex string    `json:"raw_key_hex"`
}

type persistedKeyRing struct {
	Name          string                      `json:"name"`
	LatestVersion int                         `json:"latest_version"`
	CreatedAt     time.Time                   `json:"created_at"`
	RotatedAt     time.Time                   `json:"rotated_at"`
	Versions      map[int]persistedKeyVersion `json:"versions"`
}

type encryptedSensitivePayload struct {
	KeyRings     map[string]persistedKeyRing   `json:"key_rings"`
	Secrets      map[string]map[string]string  `json:"secrets"`
	Leases       map[string]*SecretLease       `json:"leases"`
	ScopedTokens map[string]*ScopedTokenRecord `json:"scoped_tokens"`
}

type persistedVaultEnvelope struct {
	Version          int          `json:"version"`
	Initialized      bool         `json:"initialized"`
	Threshold        int          `json:"threshold"`
	TotalShares      int          `json:"total_shares"`
	MasterHashHex    string       `json:"master_hash_hex"`
	SealedCipherHex  string       `json:"sealed_cipher_hex"`
	Audit            []AuditEntry `json:"audit"`
	UpdatedAt        time.Time    `json:"updated_at"`
}

// ScopedTokenRecord stores a tenant-scoped, least-privilege machine/operator credential with SHA-256 secret hashing.
type ScopedTokenRecord struct {
	TokenID       string    `json:"token_id"`
	TenantID      string    `json:"tenant_id"`
	SubjectID     string    `json:"subject_id"`
	Scopes        []string  `json:"scopes"`
	SecretHashHex string    `json:"secret_hash_hex"`
	IssuedAt      time.Time `json:"issued_at"`
	ExpiresAt     time.Time `json:"expires_at"`
	Revoked       bool      `json:"revoked"`
	RevokedAt     time.Time `json:"revoked_at,omitempty"`
	RotatedFromID string    `json:"rotated_from_id,omitempty"`
}

// IssuedScopedToken contains the one-time raw bearer credential alongside its ScopedTokenRecord metadata.
type IssuedScopedToken struct {
	RawToken string            `json:"-"`
	Record   ScopedTokenRecord `json:"record"`
}

// String redacts the raw credential if printed accidentally.
func (t IssuedScopedToken) String() string {
	return fmt.Sprintf("IssuedScopedToken{TokenID:%s, TenantID:%s, RawToken:[REDACTED]}", t.Record.TokenID, t.Record.TenantID)
}

// Open opens or initializes a durable encrypted-at-rest Vault backed by storageDir (`0700` directory, `0600` state file).
// An initialized durable Vault opens in the Sealed state until Shamir shares reconstruct the Root Master Key.
func Open(storageDir string) (*Vault, error) {
	cleanDir := filepath.Clean(strings.TrimSpace(storageDir))
	if cleanDir == "" {
		return New(), nil
	}
	if err := os.MkdirAll(cleanDir, 0o700); err != nil {
		return nil, err
	}
	v := New()
	v.storageDir = cleanDir

	metaPath := filepath.Join(cleanDir, "vault_state.json")
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		if os.IsNotExist(err) {
			return v, nil
		}
		return nil, err
	}
	var env persistedVaultEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("vault: corrupt vault_state.json: %w", err)
	}
	hashBytes, err := hex.DecodeString(env.MasterHashHex)
	if err != nil || (env.Initialized && len(hashBytes) != 32) {
		return nil, fmt.Errorf("vault: invalid master_hash_hex in vault_state.json")
	}
	if len(hashBytes) == 32 {
		copy(v.masterHash[:], hashBytes)
	}
	if env.SealedCipherHex != "" {
		ct, err := hex.DecodeString(env.SealedCipherHex)
		if err != nil {
			return nil, fmt.Errorf("vault: invalid sealed_cipher_hex: %w", err)
		}
		v.sealedCipher = ct
	}
	v.initialized = env.Initialized
	v.sealed = true
	v.threshold = env.Threshold
	v.totalShares = env.TotalShares
	v.audit = env.Audit
	if !v.VerifyAuditChain() {
		return nil, fmt.Errorf("vault: persisted audit log failed hash-chain verification")
	}
	return v, nil
}

func (v *Vault) wipePlaintextMapsLocked() {
	for _, kr := range v.keyRings {
		if kr == nil {
			continue
		}
		for ver, kv := range kr.versions {
			for i := range kv.rawKey {
				kv.rawKey[i] = 0
			}
			kv.rawKey = nil
			kr.versions[ver] = kv
		}
	}
	v.keyRings = make(map[string]*keyRing)
	v.secrets = make(map[string]map[string]string)
	v.leases = make(map[string]*SecretLease)
	v.scopedTokens = make(map[string]*ScopedTokenRecord)
}

func (v *Vault) encryptSensitiveStateLocked() ([]byte, error) {
	if len(v.masterKey) != 32 {
		return v.sealedCipher, nil
	}
	payload := encryptedSensitivePayload{
		KeyRings:     make(map[string]persistedKeyRing, len(v.keyRings)),
		Secrets:      v.secrets,
		Leases:       v.leases,
		ScopedTokens: v.scopedTokens,
	}
	for name, kr := range v.keyRings {
		if kr == nil {
			continue
		}
		pkr := persistedKeyRing{
			Name:          kr.name,
			LatestVersion: kr.latestVersion,
			CreatedAt:     kr.createdAt,
			RotatedAt:     kr.rotatedAt,
			Versions:      make(map[int]persistedKeyVersion, len(kr.versions)),
		}
		for ver, kv := range kr.versions {
			pkr.Versions[ver] = persistedKeyVersion{
				Version:   kv.Version,
				CreatedAt: kv.CreatedAt,
				RawKeyHex: hex.EncodeToString(kv.rawKey),
			}
		}
		payload.KeyRings[name] = pkr
	}
	plainJSON, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return aesGCMEncrypt(v.masterKey, plainJSON, []byte(vaultStateAAD))
}

func (v *Vault) restoreSensitiveStateLocked() error {
	if len(v.sealedCipher) == 0 {
		return nil
	}
	plainJSON, err := aesGCMDecrypt(v.masterKey, v.sealedCipher, []byte(vaultStateAAD))
	if err != nil {
		return fmt.Errorf("vault: decrypt persisted state: %w", err)
	}
	var payload encryptedSensitivePayload
	if err := json.Unmarshal(plainJSON, &payload); err != nil {
		return err
	}
	v.keyRings = make(map[string]*keyRing, len(payload.KeyRings))
	for name, pkr := range payload.KeyRings {
		kr := &keyRing{
			name:          pkr.Name,
			latestVersion: pkr.LatestVersion,
			createdAt:     pkr.CreatedAt,
			rotatedAt:     pkr.RotatedAt,
			versions:      make(map[int]KeyVersion, len(pkr.Versions)),
		}
		for ver, pkv := range pkr.Versions {
			raw, err := hex.DecodeString(pkv.RawKeyHex)
			if err != nil {
				return err
			}
			kr.versions[ver] = KeyVersion{
				Version:   pkv.Version,
				CreatedAt: pkv.CreatedAt,
				rawKey:    raw,
			}
		}
		v.keyRings[name] = kr
	}
	if payload.Secrets != nil {
		v.secrets = payload.Secrets
	} else {
		v.secrets = make(map[string]map[string]string)
	}
	if payload.Leases != nil {
		v.leases = payload.Leases
	} else {
		v.leases = make(map[string]*SecretLease)
	}
	if payload.ScopedTokens != nil {
		v.scopedTokens = payload.ScopedTokens
	} else {
		v.scopedTokens = make(map[string]*ScopedTokenRecord)
	}
	return nil
}

func (v *Vault) persistLocked() error {
	if !v.sealed && len(v.masterKey) == 32 {
		ct, err := v.encryptSensitiveStateLocked()
		if err != nil {
			return err
		}
		v.sealedCipher = ct
	}
	if v.storageDir == "" {
		return nil
	}
	env := persistedVaultEnvelope{
		Version:         1,
		Initialized:     v.initialized,
		Threshold:       v.threshold,
		TotalShares:     v.totalShares,
		MasterHashHex:   hex.EncodeToString(v.masterHash[:]),
		SealedCipherHex: hex.EncodeToString(v.sealedCipher),
		Audit:           v.audit,
		UpdatedAt:       time.Now().UTC(),
	}
	raw, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		return err
	}
	var suffix [6]byte
	_, _ = rand.Read(suffix[:])
	destPath := filepath.Join(v.storageDir, "vault_state.json")
	tmpPath := destPath + ".tmp." + hex.EncodeToString(suffix[:])
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, destPath)
}

func canonicalTenantSecretPath(tenantID, relPath string) (string, error) {
	tenantID = strings.TrimSpace(tenantID)
	relPath = strings.Trim(strings.TrimSpace(relPath), "/")
	if tenantID == "" || strings.ContainsAny(tenantID, "/\\:") || relPath == "" || strings.Contains(relPath, "..") {
		return "", ErrAccessDenied
	}
	return "tenants/" + tenantID + "/" + relPath, nil
}

// PutTenantSecret stores a secret strictly under tenants/<tenantID>/<relPath>, denying cross-tenant writes.
func (v *Vault) PutTenantSecret(callerTenantID, targetTenantID, relPath string, data map[string]string) error {
	callerTenantID = strings.TrimSpace(callerTenantID)
	targetTenantID = strings.TrimSpace(targetTenantID)
	if callerTenantID == "" || callerTenantID != targetTenantID {
		v.mu.Lock()
		v.appendAuditLocked("secret.access_denied", fmt.Sprintf("put:%s->%s/%s", callerTenantID, targetTenantID, relPath))
		_ = v.persistLocked()
		v.mu.Unlock()
		return ErrAccessDenied
	}
	fullPath, err := canonicalTenantSecretPath(targetTenantID, relPath)
	if err != nil {
		return err
	}
	return v.PutSecret(fullPath, data)
}

// GetTenantSecret retrieves a tenant-scoped secret, enforcing callerTenantID == targetTenantID and auditing denials.
func (v *Vault) GetTenantSecret(callerTenantID, targetTenantID, relPath string) (map[string]string, error) {
	callerTenantID = strings.TrimSpace(callerTenantID)
	targetTenantID = strings.TrimSpace(targetTenantID)
	if callerTenantID == "" || callerTenantID != targetTenantID {
		v.mu.Lock()
		v.appendAuditLocked("secret.access_denied", fmt.Sprintf("get:%s->%s/%s", callerTenantID, targetTenantID, relPath))
		_ = v.persistLocked()
		v.mu.Unlock()
		return nil, ErrAccessDenied
	}
	fullPath, err := canonicalTenantSecretPath(targetTenantID, relPath)
	if err != nil {
		return nil, err
	}
	return v.GetSecret(fullPath)
}

// DeleteTenantSecrets wipes all secrets and revokes all leases/tokens owned by tenantID upon environment teardown.
func (v *Vault) DeleteTenantSecrets(tenantID string) (int, error) {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		return 0, ErrAccessDenied
	}
	prefix := "tenants/" + tenantID + "/"
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.sealed {
		return 0, ErrVaultSealed
	}
	removed := 0
	for k := range v.secrets {
		if strings.HasPrefix(k, prefix) {
			delete(v.secrets, k)
			removed++
		}
	}
	for _, l := range v.leases {
		if l != nil && strings.HasPrefix(l.SecretPath, prefix) && !l.Revoked {
			l.Revoked = true
		}
	}
	now := time.Now().UTC()
	for _, tok := range v.scopedTokens {
		if tok != nil && tok.TenantID == tenantID && !tok.Revoked {
			tok.Revoked = true
			tok.RevokedAt = now
		}
	}
	v.appendAuditLocked("tenant.shred_secrets", fmt.Sprintf("%s:count=%d", tenantID, removed))
	if err := v.persistLocked(); err != nil {
		return removed, err
	}
	return removed, nil
}

// IssueScopedToken mints a least-privilege credential (`rxtok_<tokenID>_<secret>`) bound to tenantID and scopes.
func (v *Vault) IssueScopedToken(tenantID, subjectID string, scopes []string, ttl time.Duration) (IssuedScopedToken, error) {
	return v.issueScopedTokenInternal(tenantID, subjectID, scopes, ttl, "")
}

func (v *Vault) issueScopedTokenInternal(tenantID, subjectID string, scopes []string, ttl time.Duration, rotatedFrom string) (IssuedScopedToken, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.sealed {
		return IssuedScopedToken{}, ErrVaultSealed
	}
	tenantID = strings.TrimSpace(tenantID)
	subjectID = strings.TrimSpace(subjectID)
	if tenantID == "" || subjectID == "" || len(scopes) == 0 {
		return IssuedScopedToken{}, ErrAccessDenied
	}
	if ttl <= 0 {
		ttl = time.Hour
	}
	var idBytes [8]byte
	var secBytes [24]byte
	_, _ = rand.Read(idBytes[:])
	_, _ = rand.Read(secBytes[:])

	tokID := hex.EncodeToString(idBytes[:])
	secHex := hex.EncodeToString(secBytes[:])
	rawTok := "rxtok_" + tokID + "_" + secHex
	sum := sha256.Sum256([]byte(rawTok))

	cleanScopes := make([]string, 0, len(scopes))
	for _, sc := range scopes {
		if s := strings.TrimSpace(sc); s != "" {
			cleanScopes = append(cleanScopes, s)
		}
	}
	slices.Sort(cleanScopes)

	now := time.Now().UTC()
	rec := &ScopedTokenRecord{
		TokenID:       tokID,
		TenantID:      tenantID,
		SubjectID:     subjectID,
		Scopes:        cleanScopes,
		SecretHashHex: hex.EncodeToString(sum[:]),
		IssuedAt:      now,
		ExpiresAt:     now.Add(ttl),
		RotatedFromID: rotatedFrom,
	}
	v.scopedTokens[tokID] = rec
	v.appendAuditLocked("token.issue", fmt.Sprintf("%s:%s:%s", tenantID, subjectID, tokID))
	if err := v.persistLocked(); err != nil {
		return IssuedScopedToken{}, err
	}
	return IssuedScopedToken{RawToken: rawTok, Record: *rec}, nil
}

// AuthenticateScopedToken verifies a raw scoped token in constant time, enforcing expiration, revocation,
// tenant boundary, and requiredScope.
func (v *Vault) AuthenticateScopedToken(rawToken, requiredTenant, requiredScope string) (ScopedTokenRecord, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.sealed {
		return ScopedTokenRecord{}, ErrVaultSealed
	}
	rawToken = strings.TrimSpace(rawToken)
	if !strings.HasPrefix(rawToken, "rxtok_") {
		return ScopedTokenRecord{}, ErrTokenInvalid
	}
	rest := strings.TrimPrefix(rawToken, "rxtok_")
	sep := strings.IndexByte(rest, '_')
	if sep <= 0 {
		return ScopedTokenRecord{}, ErrTokenInvalid
	}
	tokID := rest[:sep]
	rec, ok := v.scopedTokens[tokID]
	if !ok || rec == nil || rec.Revoked || time.Now().UTC().After(rec.ExpiresAt) {
		return ScopedTokenRecord{}, ErrTokenInvalid
	}
	sum := sha256.Sum256([]byte(rawToken))
	expectedBytes, err := hex.DecodeString(rec.SecretHashHex)
	if err != nil || !hmac.Equal(sum[:], expectedBytes) {
		return ScopedTokenRecord{}, ErrTokenInvalid
	}
	if requiredTenant = strings.TrimSpace(requiredTenant); requiredTenant != "" && rec.TenantID != requiredTenant {
		v.appendAuditLocked("token.access_denied", fmt.Sprintf("%s:tenant_mismatch:%s!=%s", tokID, rec.TenantID, requiredTenant))
		_ = v.persistLocked()
		return ScopedTokenRecord{}, ErrAccessDenied
	}
	if requiredScope = strings.TrimSpace(requiredScope); requiredScope != "" {
		matched := false
		for _, sc := range rec.Scopes {
			if sc == "*" || sc == requiredScope || (strings.HasSuffix(sc, ":*") && strings.HasPrefix(requiredScope, strings.TrimSuffix(sc, "*"))) {
				matched = true
				break
			}
		}
		if !matched {
			v.appendAuditLocked("token.access_denied", fmt.Sprintf("%s:missing_scope:%s", tokID, requiredScope))
			_ = v.persistLocked()
			return ScopedTokenRecord{}, ErrAccessDenied
		}
	}
	return *rec, nil
}

// RotateScopedToken atomically revokes tokenID and issues a replacement token with the same tenant, subject, and scopes.
func (v *Vault) RotateScopedToken(tokenID string, ttl time.Duration) (IssuedScopedToken, error) {
	v.mu.Lock()
	if v.sealed {
		v.mu.Unlock()
		return IssuedScopedToken{}, ErrVaultSealed
	}
	oldRec, ok := v.scopedTokens[strings.TrimSpace(tokenID)]
	if !ok || oldRec == nil || oldRec.Revoked {
		v.mu.Unlock()
		return IssuedScopedToken{}, ErrTokenInvalid
	}
	oldRec.Revoked = true
	oldRec.RevokedAt = time.Now().UTC()
	tenantID := oldRec.TenantID
	subjectID := oldRec.SubjectID
	scopes := slices.Clone(oldRec.Scopes)
	oldID := oldRec.TokenID
	v.appendAuditLocked("token.rotate_revoke", oldID)
	v.mu.Unlock()

	return v.issueScopedTokenInternal(tenantID, subjectID, scopes, ttl, oldID)
}

// RevokeScopedToken immediately revokes tokenID.
func (v *Vault) RevokeScopedToken(tokenID string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.sealed {
		return ErrVaultSealed
	}
	rec, ok := v.scopedTokens[strings.TrimSpace(tokenID)]
	if !ok || rec == nil {
		return ErrTokenInvalid
	}
	rec.Revoked = true
	rec.RevokedAt = time.Now().UTC()
	v.appendAuditLocked("token.revoke", rec.TokenID)
	return v.persistLocked()
}

// ScrubSecretValues replaces any occurrence of known non-empty secret values in text with "[REDACTED]".
// Longer secret values are replaced first so overlapping prefixes cannot leak suffixes.
func ScrubSecretValues(text string, secretValues ...string) string {
	if text == "" || len(secretValues) == 0 {
		return text
	}
	uniq := make([]string, 0, len(secretValues))
	seen := make(map[string]struct{}, len(secretValues))
	for _, s := range secretValues {
		if len(s) < 4 {
			continue
		}
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			uniq = append(uniq, s)
		}
	}
	sort.Slice(uniq, func(i, j int) bool {
		return len(uniq[i]) > len(uniq[j])
	})
	out := text
	for _, s := range uniq {
		out = strings.ReplaceAll(out, s, "[REDACTED]")
	}
	return out
}
