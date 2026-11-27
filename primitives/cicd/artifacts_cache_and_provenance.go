package cicd

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

var (
	// ErrArtifactNotFound is returned when a requested artifact name or digest is not in the store.
	ErrArtifactNotFound = errors.New("cicd: artifact not found")
	// ErrArtifactCorrupted is returned when an artifact's stored bytes do not match its SHA-256 digest.
	ErrArtifactCorrupted = errors.New("cicd: artifact integrity check failed (SHA-256 mismatch)")
	// ErrArtifactQuotaExceeded is returned when storing an artifact would exceed MaxTotalBytes.
	ErrArtifactQuotaExceeded = errors.New("cicd: artifact storage quota exceeded")
	// ErrInvalidProvenanceSignature is returned when provenance verification fails.
	ErrInvalidProvenanceSignature = errors.New("cicd: invalid provenance signature")
)

// ArtifactMetadata describes a build artifact stored in the content-addressable ArtifactStore.
type ArtifactMetadata struct {
	RunID       string    `json:"run_id"`
	Name        string    `json:"name"`
	Digest      string    `json:"digest"`
	SizeBytes   int64     `json:"size_bytes"`
	CreatedAt   time.Time `json:"created_at"`
	ExpiresAt   time.Time `json:"expires_at,omitempty"`
	Deduplicated bool     `json:"deduplicated"`
}

// ArtifactStore is a thread-safe, content-addressable (SHA-256) build artifact store
// supporting deduplication, integrity verification, storage quotas, and TTL pruning.
type ArtifactStore struct {
	mu            sync.RWMutex
	maxTotalBytes int64
	usedBytes     int64
	blobs         map[string][]byte
	refs          map[string]ArtifactMetadata
}

// NewArtifactStore creates a content-addressable ArtifactStore with an optional maxTotalBytes quota (0 = unlimited).
func NewArtifactStore(maxTotalBytes int64) *ArtifactStore {
	return &ArtifactStore{
		maxTotalBytes: maxTotalBytes,
		blobs:         make(map[string][]byte),
		refs:          make(map[string]ArtifactMetadata),
	}
}

// Put stores an artifact for runID+name, deduplicating by SHA-256 content digest.
func (as *ArtifactStore) Put(runID, name string, content []byte, ttl time.Duration) (ArtifactMetadata, error) {
	sum := sha256.Sum256(content)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	size := int64(len(content))

	as.mu.Lock()
	defer as.mu.Unlock()

	_, exists := as.blobs[digest]
	if !exists {
		if as.maxTotalBytes > 0 && as.usedBytes+size > as.maxTotalBytes {
			return ArtifactMetadata{}, ErrArtifactQuotaExceeded
		}
		cp := make([]byte, len(content))
		copy(cp, content)
		as.blobs[digest] = cp
		as.usedBytes += size
	}

	now := time.Now().UTC()
	var exp time.Time
	if ttl > 0 {
		exp = now.Add(ttl)
	}
	meta := ArtifactMetadata{
		RunID:        runID,
		Name:         name,
		Digest:       digest,
		SizeBytes:    size,
		CreatedAt:    now,
		ExpiresAt:    exp,
		Deduplicated: exists,
	}
	as.refs[runID+"::"+name] = meta
	return meta, nil
}

// Get retrieves and verifies the SHA-256 integrity of an artifact by runID and name.
func (as *ArtifactStore) Get(runID, name string) ([]byte, ArtifactMetadata, error) {
	as.mu.RLock()
	meta, ok := as.refs[runID+"::"+name]
	if !ok {
		as.mu.RUnlock()
		return nil, ArtifactMetadata{}, ErrArtifactNotFound
	}
	blob, ok := as.blobs[meta.Digest]
	as.mu.RUnlock()
	if !ok {
		return nil, ArtifactMetadata{}, ErrArtifactNotFound
	}

	sum := sha256.Sum256(blob)
	actualDigest := "sha256:" + hex.EncodeToString(sum[:])
	if actualDigest != meta.Digest {
		return nil, ArtifactMetadata{}, ErrArtifactCorrupted
	}
	out := make([]byte, len(blob))
	copy(out, blob)
	return out, meta, nil
}

// CorruptBlobForTest mutates a stored blob in-place to test SHA-256 integrity verification on Get.
func (as *ArtifactStore) CorruptBlobForTest(digest string) {
	as.mu.Lock()
	defer as.mu.Unlock()
	if b, ok := as.blobs[digest]; ok && len(b) > 0 {
		b[0] ^= 0xff
	}
}

// CacheStats reports hit/miss and byte efficiency metrics for BuildCache.
type CacheStats struct {
	Entries    int   `json:"entries"`
	Hits       int64 `json:"hits"`
	Misses     int64 `json:"misses"`
	BytesSaved int64 `json:"bytes_saved"`
}

// BuildCache provides concurrency-safe keyed caching for CI tasks.
type BuildCache struct {
	mu         sync.RWMutex
	entries    map[string][]byte
	hits       int64
	misses     int64
	bytesSaved int64
}

// NewBuildCache creates an in-memory BuildCache.
func NewBuildCache() *BuildCache {
	return &BuildCache{
		entries: make(map[string][]byte),
	}
}

// SaveCache stores data under key.
func (bc *BuildCache) SaveCache(key string, data []byte) {
	bc.mu.Lock()
	defer bc.mu.Unlock()
	cp := make([]byte, len(data))
	copy(cp, data)
	bc.entries[key] = cp
}

// RestoreCache retrieves cached bytes by key and updates hit/miss statistics.
func (bc *BuildCache) RestoreCache(key string) ([]byte, bool) {
	bc.mu.Lock()
	defer bc.mu.Unlock()
	data, ok := bc.entries[key]
	if !ok {
		bc.misses++
		return nil, false
	}
	bc.hits++
	bc.bytesSaved += int64(len(data))
	cp := make([]byte, len(data))
	copy(cp, data)
	return cp, true
}

// InvalidatePrefix removes all cache keys starting with prefix.
func (bc *BuildCache) InvalidatePrefix(prefix string) int {
	bc.mu.Lock()
	defer bc.mu.Unlock()
	removed := 0
	for k := range bc.entries {
		if strings.HasPrefix(k, prefix) {
			delete(bc.entries, k)
			removed++
		}
	}
	return removed
}

// Stats returns a snapshot of BuildCache efficiency metrics.
func (bc *BuildCache) Stats() CacheStats {
	bc.mu.RLock()
	defer bc.mu.RUnlock()
	return CacheStats{
		Entries:    len(bc.entries),
		Hits:       bc.hits,
		Misses:     bc.misses,
		BytesSaved: bc.bytesSaved,
	}
}

// ProvenanceSubject identifies an artifact name and its cryptographic digest.
type ProvenanceSubject struct {
	Name   string `json:"name"`
	Digest string `json:"digest"`
}

// ProvenanceStatement represents a SLSA-aligned build provenance attestation.
type ProvenanceStatement struct {
	PredicateType string              `json:"predicate_type"`
	RunID         string              `json:"run_id"`
	PipelineID    string              `json:"pipeline_id"`
	CommitSHA     string              `json:"commit_sha"`
	BuilderID     string              `json:"builder_id"`
	Subjects      []ProvenanceSubject `json:"subjects"`
	GeneratedAt   time.Time           `json:"generated_at"`
}

// SignedProvenanceEnvelope wraps a canonical JSON ProvenanceStatement and its signature.
type SignedProvenanceEnvelope struct {
	Algorithm string `json:"algorithm"`
	Payload   []byte `json:"payload"`
	Signature string `json:"signature"`
}

// SignProvenanceHMAC signs a ProvenanceStatement using HMAC-SHA256.
func SignProvenanceHMAC(stmt ProvenanceStatement, secret []byte) (*SignedProvenanceEnvelope, error) {
	if len(secret) == 0 {
		return nil, errors.New("cicd: HMAC secret is required for provenance signing")
	}
	stmt.Subjects = slices.Clone(stmt.Subjects)
	slices.SortFunc(stmt.Subjects, func(a, b ProvenanceSubject) int {
		return strings.Compare(a.Name, b.Name)
	})
	payload, err := json.Marshal(stmt)
	if err != nil {
		return nil, err
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(payload)
	sig := hex.EncodeToString(mac.Sum(nil))
	return &SignedProvenanceEnvelope{
		Algorithm: "hmac-sha256",
		Payload:   payload,
		Signature: sig,
	}, nil
}

// VerifyProvenanceHMAC verifies a SignedProvenanceEnvelope signed with HMAC-SHA256 in constant time.
func VerifyProvenanceHMAC(env *SignedProvenanceEnvelope, secret []byte) (*ProvenanceStatement, error) {
	if env == nil || env.Algorithm != "hmac-sha256" {
		return nil, ErrInvalidProvenanceSignature
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(env.Payload)
	expected := hex.EncodeToString(mac.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(expected), []byte(env.Signature)) != 1 {
		return nil, ErrInvalidProvenanceSignature
	}
	var stmt ProvenanceStatement
	if err := json.Unmarshal(env.Payload, &stmt); err != nil {
		return nil, fmt.Errorf("cicd: invalid provenance payload: %w", err)
	}
	return &stmt, nil
}

// SignProvenanceEd25519 signs a ProvenanceStatement using an Ed25519 private key.
func SignProvenanceEd25519(stmt ProvenanceStatement, priv ed25519.PrivateKey) (*SignedProvenanceEnvelope, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return nil, errors.New("cicd: invalid Ed25519 private key")
	}
	payload, err := json.Marshal(stmt)
	if err != nil {
		return nil, err
	}
	sig := ed25519.Sign(priv, payload)
	return &SignedProvenanceEnvelope{
		Algorithm: "ed25519",
		Payload:   payload,
		Signature: hex.EncodeToString(sig),
	}, nil
}

// VerifyProvenanceEd25519 verifies an Ed25519-signed ProvenanceStatement.
func VerifyProvenanceEd25519(env *SignedProvenanceEnvelope, pub ed25519.PublicKey) (*ProvenanceStatement, error) {
	if env == nil || env.Algorithm != "ed25519" || len(pub) != ed25519.PublicKeySize {
		return nil, ErrInvalidProvenanceSignature
	}
	sigBytes, err := hex.DecodeString(env.Signature)
	if err != nil || !ed25519.Verify(pub, env.Payload, sigBytes) {
		return nil, ErrInvalidProvenanceSignature
	}
	var stmt ProvenanceStatement
	if err := json.Unmarshal(env.Payload, &stmt); err != nil {
		return nil, err
	}
	return &stmt, nil
}
