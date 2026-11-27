package feature

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

var (
	// ErrInvalidFlagBundleSignature is returned when a FlagBundle fails Ed25519 or payload digest verification.
	ErrInvalidFlagBundleSignature = errors.New("feature: invalid or tampered Ed25519 flag bundle")
	// ErrStaleFlagBundleRevision is returned when applying a bundle whose revision is older than already applied.
	ErrStaleFlagBundleRevision = errors.New("feature: stale flag bundle revision")
)

// FlagBundle packages an ordered, Ed25519-signed snapshot of feature flags for zero-trust edge/agent distribution.
type FlagBundle struct {
	SchemaVersion string    `json:"schema_version"`
	ScopeID       string    `json:"scope_id"`
	Revision      uint64    `json:"revision"`
	GeneratedAt   time.Time `json:"generated_at"`
	Flags         []Flag    `json:"flags"`
	PayloadSHA256 string    `json:"payload_sha256"`
	PublicKeyHex  string    `json:"public_key_hex"`
	SignatureHex  string    `json:"signature_hex"`
}

func canonicalFlagBundleDigest(b FlagBundle) (string, error) {
	cp := b
	cp.PayloadSHA256 = ""
	cp.SignatureHex = ""
	sorted := make([]Flag, len(cp.Flags))
	copy(sorted, cp.Flags)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Key < sorted[j].Key })
	cp.Flags = sorted
	raw, err := json.Marshal(cp)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// SignFlagBundleEd25519 validates flags, canonicalizes ordering by Key, and signs the bundle with priv.
func SignFlagBundleEd25519(
	scopeID string,
	revision uint64,
	flags []Flag,
	priv ed25519.PrivateKey,
	now time.Time,
) (FlagBundle, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return FlagBundle{}, ErrInvalidFlagBundleSignature
	}
	sorted := make([]Flag, len(flags))
	copy(sorted, flags)
	for i := range sorted {
		if err := sorted[i].Validate(); err != nil {
			return FlagBundle{}, err
		}
		if sorted[i].UpdatedAt.IsZero() {
			if now.IsZero() {
				sorted[i].UpdatedAt = time.Now().UTC()
			} else {
				sorted[i].UpdatedAt = now.UTC()
			}
		} else {
			sorted[i].UpdatedAt = sorted[i].UpdatedAt.UTC()
		}
	}
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Key < sorted[j].Key })

	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	pub := priv.Public().(ed25519.PublicKey)
	bundle := FlagBundle{
		SchemaVersion: "rawgo.feature.bundle.v1",
		ScopeID:       strings.TrimSpace(scopeID),
		Revision:      revision,
		GeneratedAt:   now,
		Flags:         sorted,
		PublicKeyHex:  hex.EncodeToString(pub),
	}
	digest, err := canonicalFlagBundleDigest(bundle)
	if err != nil {
		return FlagBundle{}, err
	}
	bundle.PayloadSHA256 = digest
	sig := ed25519.Sign(priv, []byte("rawgo.feature.bundle.v1|"+digest))
	bundle.SignatureHex = hex.EncodeToString(sig)
	return bundle, nil
}

// VerifyFlagBundleEd25519 verifies schema version, flag validity, canonical SHA-256 digest, and Ed25519 signature.
func VerifyFlagBundleEd25519(bundle FlagBundle, pub ed25519.PublicKey) error {
	if bundle.SchemaVersion != "rawgo.feature.bundle.v1" {
		return fmt.Errorf("%w: unsupported schema_version %q", ErrInvalidFlagBundleSignature, bundle.SchemaVersion)
	}
	if len(pub) != ed25519.PublicKeySize {
		return ErrInvalidFlagBundleSignature
	}
	for _, fl := range bundle.Flags {
		if err := fl.Validate(); err != nil {
			return err
		}
	}
	wantDigest, err := canonicalFlagBundleDigest(bundle)
	if err != nil {
		return err
	}
	if bundle.PayloadSHA256 != wantDigest {
		return fmt.Errorf("%w: payload_sha256 mismatch", ErrInvalidFlagBundleSignature)
	}
	sigBytes, err := hex.DecodeString(strings.TrimSpace(bundle.SignatureHex))
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return ErrInvalidFlagBundleSignature
	}
	if !ed25519.Verify(pub, []byte("rawgo.feature.bundle.v1|"+bundle.PayloadSHA256), sigBytes) {
		return fmt.Errorf("%w: Ed25519 verification failed", ErrInvalidFlagBundleSignature)
	}
	return nil
}

// ListFlags returns a sorted snapshot of all Flag definitions currently registered in Engine.
func (e *Engine) ListFlags() []Flag {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]Flag, 0, len(e.flags))
	for _, fl := range e.flags {
		out = append(out, fl)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// ApplySignedBundle verifies bundle against pub and atomically reconciles Engine's flag set
// (upserting present flags and removing deleted flags) when Revision >= minAcceptedRevision.
func (e *Engine) ApplySignedBundle(bundle FlagBundle, pub ed25519.PublicKey, minAcceptedRevision uint64) error {
	if err := VerifyFlagBundleEd25519(bundle, pub); err != nil {
		return err
	}
	if bundle.Revision < minAcceptedRevision {
		return fmt.Errorf("%w: got %d < min %d", ErrStaleFlagBundleRevision, bundle.Revision, minAcceptedRevision)
	}

	next := make(map[string]Flag, len(bundle.Flags))
	for _, fl := range bundle.Flags {
		next[fl.Key] = fl
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return ErrEngineClosed
	}
	for k := range e.flags {
		if _, keep := next[k]; !keep {
			if err := e.appendWAL(walRecord{Op: "delete", Key: k}); err != nil {
				return err
			}
			delete(e.flags, k)
		}
	}
	for _, fl := range bundle.Flags {
		if err := e.appendWAL(walRecord{Op: "upsert", Key: fl.Key, Flag: &fl}); err != nil {
			return err
		}
		e.flags[fl.Key] = fl
	}
	return nil
}

// EvaluateBatch evaluates the requested flag keys (or all registered keys when keys is empty) in sorted order.
func (e *Engine) EvaluateBatch(keys []string, ctx EvalContext) []EvaluationResult {
	targetKeys := keys
	if len(targetKeys) == 0 {
		targetKeys = e.ListKeys()
	} else {
		clean := make([]string, 0, len(keys))
		for _, k := range keys {
			if trimmed := strings.TrimSpace(k); trimmed != "" {
				clean = append(clean, trimmed)
			}
		}
		sort.Strings(clean)
		targetKeys = clean
	}
	out := make([]EvaluationResult, len(targetKeys))
	for i, k := range targetKeys {
		out[i] = e.Evaluate(k, ctx)
	}
	return out
}
