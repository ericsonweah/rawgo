package vault

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// KeyInfo returns non-sensitive metadata and active epoch SHA-256 fingerprint for a named KMS key ring.
func (v *Vault) KeyInfo(name string) (KeyRingInfo, string, error) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.sealed {
		return KeyRingInfo{}, "", ErrVaultSealed
	}
	kr, ok := v.keyRings[strings.TrimSpace(name)]
	if !ok {
		return KeyRingInfo{}, "", ErrKeyNotFound
	}
	kv := kr.versions[kr.latestVersion]
	fpSum := sha256.Sum256(append([]byte("rawgo-kek-fp-v1:"), kv.rawKey...))
	return KeyRingInfo{
		Name:          kr.name,
		LatestVersion: kr.latestVersion,
		CreatedAt:     kr.createdAt,
		RotatedAt:     kr.rotatedAt,
	}, hex.EncodeToString(fpSum[:]), nil
}

// MasterBarrierFingerprintSHA256 returns the public SHA-256 commitment hex of the active Root Barrier Master Key.
func (v *Vault) MasterBarrierFingerprintSHA256() string {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return hex.EncodeToString(v.masterHash[:])
}

// TrimKeyVersions zeroizes and purges all KEK versions strictly older than minAllowedVersion
// on the named KMS key ring, persisting the updated state so retired envelope ciphertexts fail closed.
func (v *Vault) TrimKeyVersions(name string, minAllowedVersion int) (int, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.sealed {
		return 0, ErrVaultSealed
	}
	kr, ok := v.keyRings[strings.TrimSpace(name)]
	if !ok {
		return 0, ErrKeyNotFound
	}
	if minAllowedVersion < 1 || minAllowedVersion > kr.latestVersion {
		return 0, ErrKeyVersionTrimmed
	}
	trimmed := 0
	for ver, kv := range kr.versions {
		if ver < minAllowedVersion {
			clear(kv.rawKey)
			delete(kr.versions, ver)
			trimmed++
		}
	}
	v.appendAuditLocked("kms.trim_key_versions", fmt.Sprintf("%s:min=v%d:trimmed=%d", kr.name, minAllowedVersion, trimmed))
	if err := v.persistLocked(); err != nil {
		return trimmed, err
	}
	return trimmed, nil
}
