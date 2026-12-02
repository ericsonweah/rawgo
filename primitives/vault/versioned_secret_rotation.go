package vault

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// SecretRotationSpec configures versioned tenant secret rotation with an optional dual-secret overlap window.
type SecretRotationSpec struct {
	LengthBytes      int           `json:"length_bytes"`
	Prefix           string        `json:"prefix,omitempty"`
	Encoding         string        `json:"encoding,omitempty"` // "hex" (default) or "base64url"
	GraceTTL         time.Duration `json:"grace_ttl,omitempty"`
	ExplicitNewValue string        `json:"-"`
}

// RotatedSecretVersion reports non-sensitive version and fingerprint metadata after rotation.
type RotatedSecretVersion struct {
	Version             int        `json:"version"`
	CurrentFingerprint  string     `json:"current_fingerprint"`
	PreviousFingerprint string     `json:"previous_fingerprint,omitempty"`
	PreviousExpiresAt   *time.Time `json:"previous_expires_at,omitempty"`
	DualActive          bool       `json:"dual_active"`
	RotatedAt           time.Time  `json:"rotated_at"`
}

func secretValueFingerprint(val string) string {
	if val == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("rawgo-vault-fp-v1:" + val))
	return "sha256:" + hex.EncodeToString(sum[:8])
}

func generateHighEntropySecret(spec SecretRotationSpec) (string, error) {
	if strings.TrimSpace(spec.ExplicitNewValue) != "" {
		return spec.ExplicitNewValue, nil
	}
	n := spec.LengthBytes
	if n <= 0 {
		n = 24
	}
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	var body string
	if strings.EqualFold(strings.TrimSpace(spec.Encoding), "base64url") {
		body = base64.RawURLEncoding.EncodeToString(buf)
	} else {
		body = hex.EncodeToString(buf)
	}
	return spec.Prefix + body, nil
}

// RotateTenantSecretWithGrace atomically rotates keyField inside tenants/<targetTenantID>/<relPath>,
// preserving the outgoing secret value during spec.GraceTTL so active services can accept both
// current and previous values across zero-downtime rolling reloads.
func (v *Vault) RotateTenantSecretWithGrace(
	callerTenantID, targetTenantID, relPath, keyField string,
	spec SecretRotationSpec,
	now time.Time,
) (RotatedSecretVersion, string, error) {
	callerTenantID = strings.TrimSpace(callerTenantID)
	targetTenantID = strings.TrimSpace(targetTenantID)
	keyField = strings.TrimSpace(keyField)
	if keyField == "" {
		keyField = "value"
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	if callerTenantID == "" || callerTenantID != targetTenantID {
		v.mu.Lock()
		v.appendAuditLocked("secret.access_denied", fmt.Sprintf("rotate:%s->%s/%s", callerTenantID, targetTenantID, relPath))
		_ = v.persistLocked()
		v.mu.Unlock()
		return RotatedSecretVersion{}, "", ErrAccessDenied
	}
	fullPath, err := canonicalTenantSecretPath(targetTenantID, relPath)
	if err != nil {
		return RotatedSecretVersion{}, "", err
	}

	newVal, err := generateHighEntropySecret(spec)
	if err != nil {
		return RotatedSecretVersion{}, "", err
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	if v.sealed {
		return RotatedSecretVersion{}, "", ErrVaultSealed
	}
	existing := v.secrets[fullPath]
	nextMap := make(map[string]string, len(existing)+6)
	for k, val := range existing {
		nextMap[k] = val
	}

	prevVal := existing[keyField]
	ver := 1
	if rawVer := existing[keyField+"__ver"]; rawVer != "" {
		if parsed, pErr := strconv.Atoi(rawVer); pErr == nil && parsed >= 1 {
			ver = parsed + 1
		}
	} else if prevVal != "" {
		ver = 2
	}

	nextMap[keyField] = newVal
	nextMap[keyField+"__ver"] = strconv.Itoa(ver)
	nextMap[keyField+"__rotated_at"] = now.Format(time.RFC3339Nano)

	var prevExpPtr *time.Time
	dualActive := false
	prevFP := ""
	if prevVal != "" && spec.GraceTTL > 0 {
		exp := now.Add(spec.GraceTTL).UTC()
		prevExpPtr = &exp
		dualActive = true
		prevFP = secretValueFingerprint(prevVal)
		nextMap[keyField+"__prev"] = prevVal
		nextMap[keyField+"__prev_exp"] = exp.Format(time.RFC3339Nano)
	} else {
		delete(nextMap, keyField+"__prev")
		delete(nextMap, keyField+"__prev_exp")
	}

	v.secrets[fullPath] = nextMap
	v.appendAuditLocked("secret.rotate", fmt.Sprintf("%s#%s:v%d", fullPath, keyField, ver))
	if err := v.persistLocked(); err != nil {
		return RotatedSecretVersion{}, "", err
	}

	return RotatedSecretVersion{
		Version:             ver,
		CurrentFingerprint:  secretValueFingerprint(newVal),
		PreviousFingerprint: prevFP,
		PreviousExpiresAt:   prevExpPtr,
		DualActive:          dualActive,
		RotatedAt:           now,
	}, newVal, nil
}

// ResolveActiveTenantSecretVersions returns the current secret value and, if still within its GraceTTL
// at time now, the outgoing previous secret value for dual-version zero-downtime acceptance.
func (v *Vault) ResolveActiveTenantSecretVersions(
	callerTenantID, targetTenantID, relPath, keyField string,
	now time.Time,
) (current string, previous string, version int, dualActive bool, err error) {
	keyField = strings.TrimSpace(keyField)
	if keyField == "" {
		keyField = "value"
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	data, gErr := v.GetTenantSecret(callerTenantID, targetTenantID, relPath)
	if gErr != nil {
		return "", "", 0, false, gErr
	}
	current = data[keyField]
	version = 1
	if parsed, pErr := strconv.Atoi(data[keyField+"__ver"]); pErr == nil && parsed >= 1 {
		version = parsed
	}
	prevCandidate := data[keyField+"__prev"]
	prevExpRaw := data[keyField+"__prev_exp"]
	if prevCandidate != "" && prevExpRaw != "" {
		if exp, tErr := time.Parse(time.RFC3339Nano, prevExpRaw); tErr == nil && now.Before(exp) {
			previous = prevCandidate
			dualActive = true
		}
	}
	return current, previous, version, dualActive, nil
}
