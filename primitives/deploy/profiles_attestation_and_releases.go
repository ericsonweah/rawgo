package deploy

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// ProfileSchemaV1 is the canonical schema version for RawX deployment profiles.
const ProfileSchemaV1 = "rawx.profile/v1"

type layerStoreIndex struct {
	Version   int                    `json:"version"`
	Manifests map[string]OCIManifest `json:"manifests"`
	Tags      map[string]string      `json:"tags"`
	UpdatedAt time.Time              `json:"updated_at"`
}

func writeFileAtomicSync(destPath string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return err
	}
	var suffix [6]byte
	_, _ = rand.Read(suffix[:])
	tmpPath := destPath + ".tmp." + hex.EncodeToString(suffix[:])
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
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

// SetMaxStoreBytes configures an upper bound on total blob storage bytes in this LayerStore (0 disables limit).
func (s *LayerStore) SetMaxStoreBytes(maxBytes int64) {
	s.mu.Lock()
	s.maxStoreBytes = maxBytes
	s.mu.Unlock()
}

// StoreBytesUsed returns the total byte size of unique blobs stored in memory or on disk.
func (s *LayerStore) StoreBytesUsed() int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.storeBytesUsedLocked()
}

func (s *LayerStore) storeBytesUsedLocked() int64 {
	if s.rootDir != "" {
		var total int64
		blobsDir := filepath.Join(s.rootDir, "blobs", "sha256")
		_ = filepath.WalkDir(blobsDir, func(_ string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() && !strings.Contains(d.Name(), ".tmp.") {
				if info, iErr := d.Info(); iErr == nil {
					total += info.Size()
				}
			}
			return nil
		})
		return total
	}
	var total int64
	for _, b := range s.blobs {
		total += int64(len(b))
	}
	return total
}

func (s *LayerStore) saveIndexLocked() error {
	if s.rootDir == "" {
		return nil
	}
	idx := layerStoreIndex{
		Version:   1,
		Manifests: s.manifests,
		Tags:      s.tags,
		UpdatedAt: time.Now().UTC(),
	}
	raw, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomicSync(filepath.Join(s.rootDir, "index.json"), raw, 0o600)
}

func (s *LayerStore) loadIndexLocked() error {
	if s.rootDir == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(s.rootDir, "index.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var idx layerStoreIndex
	if err := json.Unmarshal(raw, &idx); err != nil {
		return fmt.Errorf("deploy: corrupt LayerStore index.json: %w", err)
	}
	for digest, m := range idx.Manifests {
		hexPart := strings.TrimPrefix(digest, "sha256:")
		blobPath := filepath.Join(s.rootDir, "blobs", "sha256", hexPart)
		diskBytes, err := os.ReadFile(blobPath)
		if err != nil {
			return fmt.Errorf("%w: manifest %s missing from disk", ErrBlobNotFound, digest)
		}
		if actual := computeSHA256Digest(diskBytes); actual != digest {
			return fmt.Errorf("%w: manifest %s failed SHA-256 verification", ErrDigestMismatch, digest)
		}
		s.manifests[digest] = m
	}
	for tag, digest := range idx.Tags {
		s.tags[tag] = digest
	}
	return nil
}

// NewDurableRolloutController opens or initializes a RolloutController that persists rollout state atomically to statePath.
func NewDurableRolloutController(statePath string, onShift TrafficShiftHook) (*RolloutController, error) {
	rc := &RolloutController{
		statePath: strings.TrimSpace(statePath),
		rollouts:  make(map[string]*RolloutStatus),
		onShift:   onShift,
	}
	if rc.statePath != "" {
		if raw, err := os.ReadFile(rc.statePath); err == nil {
			var persisted map[string]*RolloutStatus
			if err := json.Unmarshal(raw, &persisted); err != nil {
				return nil, fmt.Errorf("deploy: corrupt rollout state %q: %w", rc.statePath, err)
			}
			for k, v := range persisted {
				if v != nil {
					rc.rollouts[k] = v
				}
			}
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	}
	rc.publishSnapshotLocked()
	return rc, nil
}

func (rc *RolloutController) saveStateLocked() error {
	if rc.statePath == "" {
		return nil
	}
	raw, err := json.MarshalIndent(rc.rollouts, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomicSync(rc.statePath, raw, 0o600)
}

// ============================================================================
// 4. Versioned Deployment Profiles & Cryptographic Artifact Attestation
// ============================================================================

// DeploymentProfile defines a versioned, ecosystem-aware execution contract (e.g. "rawgo-service/v1", "php-web/v1").
type DeploymentProfile struct {
	SchemaVersion    string            `json:"schema_version"`
	Name             string            `json:"name"`
	Ecosystem        string            `json:"ecosystem"` // "rawgo", "php-fpm", "static", "exec"
	BuildCommand     []string          `json:"build_command,omitempty"`
	Entrypoint       string            `json:"entrypoint"`
	Args             []string          `json:"args,omitempty"`
	HealthPath       string            `json:"health_path,omitempty"`
	HealthTimeout    time.Duration     `json:"health_timeout,omitempty"`
	PersistentDirs   []string          `json:"persistent_dirs,omitempty"`
	NetworkProtocols []string          `json:"network_protocols,omitempty"` // e.g. ["http", "ws", "tcp", "udp"]
	MinSchemaVersion int               `json:"min_schema_version,omitempty"`
	AppSchemaVersion int               `json:"app_schema_version,omitempty"`
	AllowedEnvKeys   []string          `json:"allowed_env_keys,omitempty"`
	RequiredHostOS   []string          `json:"required_host_os,omitempty"`
	Metadata         map[string]string `json:"metadata,omitempty"`
}

// Validate checks that the DeploymentProfile conforms to ProfileSchemaV1 and safe relative path rules.
func (p DeploymentProfile) Validate() error {
	if strings.TrimSpace(p.SchemaVersion) != ProfileSchemaV1 {
		return fmt.Errorf("%w: unsupported schema_version %q (expected %q)", ErrInvalidDeploymentProfile, p.SchemaVersion, ProfileSchemaV1)
	}
	if strings.TrimSpace(p.Name) == "" || strings.TrimSpace(p.Ecosystem) == "" || strings.TrimSpace(p.Entrypoint) == "" {
		return fmt.Errorf("%w: name, ecosystem, and entrypoint are required", ErrInvalidDeploymentProfile)
	}
	cleanEntry := filepath.ToSlash(filepath.Clean(strings.TrimPrefix(strings.TrimSpace(p.Entrypoint), "/")))
	if strings.HasPrefix(cleanEntry, "../") || cleanEntry == ".." {
		return fmt.Errorf("%w: entrypoint escapes release root: %q", ErrPathEscape, p.Entrypoint)
	}
	for _, dir := range p.PersistentDirs {
		clean := filepath.ToSlash(filepath.Clean(strings.TrimPrefix(strings.TrimSpace(dir), "/")))
		if clean == "" || clean == "." || strings.HasPrefix(clean, "../") {
			return fmt.Errorf("%w: persistent_dir %q is invalid", ErrPathEscape, dir)
		}
	}
	if p.MinSchemaVersion < 0 || (p.AppSchemaVersion > 0 && p.AppSchemaVersion < p.MinSchemaVersion) {
		return fmt.Errorf("%w: app_schema_version (%d) < min_schema_version (%d)", ErrInvalidDeploymentProfile, p.AppSchemaVersion, p.MinSchemaVersion)
	}
	return nil
}

// ArtifactAttestation binds an immutable OCI manifest digest to its build inputs, profile, and cryptographic signature.
type ArtifactAttestation struct {
	ManifestDigest string            `json:"manifest_digest"`
	ProfileName    string            `json:"profile_name"`
	ProfileSchema  string            `json:"profile_schema"`
	SourceRevision string            `json:"source_revision"`
	BuilderID      string            `json:"builder_id"`
	BuildInputs    map[string]string `json:"build_inputs,omitempty"`
	Algorithm      string            `json:"algorithm"` // "ed25519" or "hmac-sha256"
	KeyID          string            `json:"key_id"`
	SignedAt       time.Time         `json:"signed_at"`
	SignatureHex   string            `json:"signature_hex"`
}

func canonicalAttestationPayload(att ArtifactAttestation) []byte {
	keys := make([]string, 0, len(att.BuildInputs))
	for k := range att.BuildInputs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("rawx.attestation/v1|")
	b.WriteString(strings.TrimSpace(att.ManifestDigest))
	b.WriteByte('|')
	b.WriteString(strings.TrimSpace(att.ProfileName))
	b.WriteByte('|')
	b.WriteString(strings.TrimSpace(att.ProfileSchema))
	b.WriteByte('|')
	b.WriteString(strings.TrimSpace(att.SourceRevision))
	b.WriteByte('|')
	b.WriteString(strings.TrimSpace(att.BuilderID))
	b.WriteByte('|')
	b.WriteString(strings.TrimSpace(att.Algorithm))
	b.WriteByte('|')
	b.WriteString(strings.TrimSpace(att.KeyID))
	b.WriteByte('|')
	b.WriteString(att.SignedAt.UTC().Format(time.RFC3339Nano))
	for _, k := range keys {
		b.WriteByte('|')
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(att.BuildInputs[k])
	}
	return []byte(b.String())
}

// SignArtifactEd25519 signs att using an Ed25519 private key and populates Algorithm, SignedAt, and SignatureHex.
func SignArtifactEd25519(att ArtifactAttestation, keyID string, priv ed25519.PrivateKey) (ArtifactAttestation, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return ArtifactAttestation{}, fmt.Errorf("%w: invalid ed25519 private key length", ErrInvalidSignature)
	}
	if strings.TrimSpace(att.ManifestDigest) == "" {
		return ArtifactAttestation{}, fmt.Errorf("%w: manifest_digest is required", ErrInvalidSignature)
	}
	att.Algorithm = "ed25519"
	att.KeyID = strings.TrimSpace(keyID)
	if att.SignedAt.IsZero() {
		att.SignedAt = time.Now().UTC()
	} else {
		att.SignedAt = att.SignedAt.UTC()
	}
	sig := ed25519.Sign(priv, canonicalAttestationPayload(att))
	att.SignatureHex = hex.EncodeToString(sig)
	return att, nil
}

// VerifyArtifactEd25519 verifies an Ed25519-signed ArtifactAttestation against expectedDigest and pub.
func VerifyArtifactEd25519(att ArtifactAttestation, expectedDigest string, pub ed25519.PublicKey) error {
	if len(pub) != ed25519.PublicKeySize || att.Algorithm != "ed25519" {
		return ErrInvalidSignature
	}
	if expectedDigest != "" && strings.TrimSpace(att.ManifestDigest) != strings.TrimSpace(expectedDigest) {
		return fmt.Errorf("%w: attestation digest %q != %q", ErrInvalidSignature, att.ManifestDigest, expectedDigest)
	}
	sigBytes, err := hex.DecodeString(att.SignatureHex)
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return ErrInvalidSignature
	}
	if !ed25519.Verify(pub, canonicalAttestationPayload(att), sigBytes) {
		return ErrInvalidSignature
	}
	return nil
}

// SignArtifactHMAC signs att using HMAC-SHA256.
func SignArtifactHMAC(att ArtifactAttestation, keyID string, secret []byte) (ArtifactAttestation, error) {
	if len(secret) == 0 || strings.TrimSpace(att.ManifestDigest) == "" {
		return ArtifactAttestation{}, ErrInvalidSignature
	}
	att.Algorithm = "hmac-sha256"
	att.KeyID = strings.TrimSpace(keyID)
	if att.SignedAt.IsZero() {
		att.SignedAt = time.Now().UTC()
	} else {
		att.SignedAt = att.SignedAt.UTC()
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(canonicalAttestationPayload(att))
	att.SignatureHex = hex.EncodeToString(mac.Sum(nil))
	return att, nil
}

// VerifyArtifactHMAC verifies an HMAC-SHA256-signed ArtifactAttestation.
func VerifyArtifactHMAC(att ArtifactAttestation, expectedDigest string, secret []byte) error {
	if len(secret) == 0 || att.Algorithm != "hmac-sha256" {
		return ErrInvalidSignature
	}
	if expectedDigest != "" && strings.TrimSpace(att.ManifestDigest) != strings.TrimSpace(expectedDigest) {
		return ErrInvalidSignature
	}
	sigBytes, err := hex.DecodeString(att.SignatureHex)
	if err != nil {
		return ErrInvalidSignature
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(canonicalAttestationPayload(att))
	if !hmac.Equal(sigBytes, mac.Sum(nil)) {
		return ErrInvalidSignature
	}
	return nil
}

// ============================================================================
// 5. Immutable Release Layout, Shared Persistent Paths & Fenced Cutover/Rollback
// ============================================================================

// ReleaseRecord captures immutable metadata for a staged or promoted release on a host.
type ReleaseRecord struct {
	ReleaseID        string              `json:"release_id"`
	ManifestDigest   string              `json:"manifest_digest"`
	Profile          DeploymentProfile   `json:"profile"`
	Attestation      ArtifactAttestation `json:"attestation"`
	ReleaseDir       string              `json:"release_dir"`
	AppSchemaVersion int                 `json:"app_schema_version"`
	MinSchemaVersion int                 `json:"min_schema_version"`
	StagedAt         time.Time           `json:"staged_at"`
	ActivatedAt      time.Time           `json:"activated_at,omitempty"`
}

// ReleaseLayoutState represents the durable host state of an environment's release layout.
type ReleaseLayoutState struct {
	ActiveReleaseID   string                   `json:"active_release_id"`
	PreviousReleaseID string                   `json:"previous_release_id,omitempty"`
	CurrentSchemaVer  int                      `json:"current_schema_version"`
	FencingEpoch      uint64                   `json:"fencing_epoch"`
	History           []string                 `json:"history,omitempty"`
	Releases          map[string]ReleaseRecord `json:"releases"`
	UpdatedAt         time.Time                `json:"updated_at"`
}

// ReleaseLayout manages immutable releases/<id> directories, persistent shared/ paths,
// schema compatibility checks, fenced epochs, and atomic symlink cutovers (`current`).
type ReleaseLayout struct {
	mu      sync.RWMutex
	baseDir string
	state   ReleaseLayoutState
}

// OpenReleaseLayout initializes or loads a durable ReleaseLayout rooted at baseDir.
func OpenReleaseLayout(baseDir string) (*ReleaseLayout, error) {
	baseDir = filepath.Clean(strings.TrimSpace(baseDir))
	if baseDir == "" {
		return nil, fmt.Errorf("deploy: baseDir is required")
	}
	for _, sub := range []string{"releases", "shared"} {
		if err := os.MkdirAll(filepath.Join(baseDir, sub), 0o755); err != nil {
			return nil, err
		}
	}
	rl := &ReleaseLayout{
		baseDir: baseDir,
		state: ReleaseLayoutState{
			Releases: make(map[string]ReleaseRecord),
		},
	}
	statePath := filepath.Join(baseDir, "release_state.json")
	if raw, err := os.ReadFile(statePath); err == nil {
		if err := json.Unmarshal(raw, &rl.state); err != nil {
			return nil, fmt.Errorf("deploy: corrupt release_state.json: %w", err)
		}
		if rl.state.Releases == nil {
			rl.state.Releases = make(map[string]ReleaseRecord)
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	return rl, nil
}

func (rl *ReleaseLayout) saveLocked() error {
	rl.state.UpdatedAt = time.Now().UTC()
	raw, err := json.MarshalIndent(rl.state, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomicSync(filepath.Join(rl.baseDir, "release_state.json"), raw, 0o600)
}

// SharedDir returns the persistent data directory shared across immutable releases.
func (rl *ReleaseLayout) SharedDir() string {
	return filepath.Join(rl.baseDir, "shared")
}

// CurrentSymlink returns the path to the atomic `current` release symlink.
func (rl *ReleaseLayout) CurrentSymlink() string {
	return filepath.Join(rl.baseDir, "current")
}

// State returns a snapshot of the durable ReleaseLayoutState.
func (rl *ReleaseLayout) State() ReleaseLayoutState {
	rl.mu.RLock()
	defer rl.mu.RUnlock()
	cp := rl.state
	cp.History = append([]string(nil), rl.state.History...)
	cp.Releases = make(map[string]ReleaseRecord, len(rl.state.Releases))
	for k, v := range rl.state.Releases {
		cp.Releases[k] = v
	}
	return cp
}

// StageRelease extracts manifestDigest from store into releases/<releaseID>, links persistent shared directories,
// validates the DeploymentProfile, and persists the staged ReleaseRecord without switching live traffic.
func (rl *ReleaseLayout) StageRelease(
	store *LayerStore,
	releaseID string,
	manifestDigest string,
	profile DeploymentProfile,
	att ArtifactAttestation,
	epoch uint64,
) (ReleaseRecord, error) {
	releaseID = strings.TrimSpace(releaseID)
	if releaseID == "" || strings.ContainsAny(releaseID, "/\\..") {
		return ReleaseRecord{}, fmt.Errorf("%w: invalid releaseID %q", ErrPathEscape, releaseID)
	}
	if err := profile.Validate(); err != nil {
		return ReleaseRecord{}, err
	}

	rl.mu.Lock()
	defer rl.mu.Unlock()

	if epoch > 0 && epoch < rl.state.FencingEpoch {
		return ReleaseRecord{}, fmt.Errorf("%w: incoming epoch %d < active epoch %d", ErrStaleReleaseEpoch, epoch, rl.state.FencingEpoch)
	}
	if epoch > rl.state.FencingEpoch {
		rl.state.FencingEpoch = epoch
	}

	relDir := filepath.Join(rl.baseDir, "releases", releaseID)
	if _, err := store.AssembleRootFS(manifestDigest, relDir); err != nil {
		return ReleaseRecord{}, err
	}

	// Ensure persistent directories exist under shared/ and are symlinked into the release tree
	for _, pDir := range profile.PersistentDirs {
		cleanRel := filepath.FromSlash(filepath.Clean(strings.TrimPrefix(strings.TrimSpace(pDir), "/")))
		sharedTarget := filepath.Join(rl.baseDir, "shared", cleanRel)
		if err := os.MkdirAll(sharedTarget, 0o755); err != nil {
			return ReleaseRecord{}, err
		}
		linkInRel := filepath.Join(relDir, cleanRel)
		if err := os.MkdirAll(filepath.Dir(linkInRel), 0o755); err != nil {
			return ReleaseRecord{}, err
		}
		_ = os.RemoveAll(linkInRel)
		if err := os.Symlink(sharedTarget, linkInRel); err != nil {
			return ReleaseRecord{}, err
		}
	}

	rec := ReleaseRecord{
		ReleaseID:        releaseID,
		ManifestDigest:   manifestDigest,
		Profile:          profile,
		Attestation:      att,
		ReleaseDir:       relDir,
		AppSchemaVersion: profile.AppSchemaVersion,
		MinSchemaVersion: profile.MinSchemaVersion,
		StagedAt:         time.Now().UTC(),
	}
	rl.state.Releases[releaseID] = rec
	if err := rl.saveLocked(); err != nil {
		return ReleaseRecord{}, err
	}
	return rec, nil
}

// ActivateRelease atomically switches the `current` symlink to releaseID after verifying fencing epoch
// and advancing CurrentSchemaVer if the release migrated forward.
func (rl *ReleaseLayout) ActivateRelease(releaseID string, epoch uint64) (ReleaseRecord, error) {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	if epoch > 0 && epoch < rl.state.FencingEpoch {
		return ReleaseRecord{}, fmt.Errorf("%w: incoming epoch %d < active epoch %d", ErrStaleReleaseEpoch, epoch, rl.state.FencingEpoch)
	}
	rec, ok := rl.state.Releases[strings.TrimSpace(releaseID)]
	if !ok {
		return ReleaseRecord{}, fmt.Errorf("%w: %q", ErrReleaseNotFound, releaseID)
	}
	if epoch > rl.state.FencingEpoch {
		rl.state.FencingEpoch = epoch
	}

	if err := rl.atomicSymlinkLocked(rec.ReleaseDir); err != nil {
		return ReleaseRecord{}, err
	}

	if rl.state.ActiveReleaseID != "" && rl.state.ActiveReleaseID != rec.ReleaseID {
		rl.state.PreviousReleaseID = rl.state.ActiveReleaseID
	}
	rl.state.ActiveReleaseID = rec.ReleaseID
	if rec.AppSchemaVersion > rl.state.CurrentSchemaVer {
		rl.state.CurrentSchemaVer = rec.AppSchemaVersion
	}
	rec.ActivatedAt = time.Now().UTC()
	rl.state.Releases[rec.ReleaseID] = rec
	rl.state.History = append(rl.state.History, rec.ReleaseID)
	if err := rl.saveLocked(); err != nil {
		return ReleaseRecord{}, err
	}
	return rec, nil
}

// RollbackToRelease atomically rolls `current` back to targetReleaseID (or PreviousReleaseID if targetReleaseID == "")
// while checking that CurrentSchemaVer remains compatible with the target release's schema bounds.
// Set allowIncompatibleSchema=true only after persistent data / schema has been restored separately.
func (rl *ReleaseLayout) RollbackToRelease(targetReleaseID string, epoch uint64, allowIncompatibleSchema bool) (ReleaseRecord, error) {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	if epoch > 0 && epoch < rl.state.FencingEpoch {
		return ReleaseRecord{}, fmt.Errorf("%w: incoming epoch %d < active epoch %d", ErrStaleReleaseEpoch, epoch, rl.state.FencingEpoch)
	}
	targetReleaseID = strings.TrimSpace(targetReleaseID)
	if targetReleaseID == "" {
		targetReleaseID = rl.state.PreviousReleaseID
	}
	rec, ok := rl.state.Releases[targetReleaseID]
	if !ok {
		return ReleaseRecord{}, fmt.Errorf("%w: %q", ErrReleaseNotFound, targetReleaseID)
	}

	// Schema compatibility guard: if live DB migrated to version V_curr and target release cannot run against V_curr
	// (e.g. V_curr > rec.AppSchemaVersion when rec.AppSchemaVersion > 0 and !allowIncompatibleSchema), block unsafe code-only rollback!
	if !allowIncompatibleSchema && rec.AppSchemaVersion > 0 && rl.state.CurrentSchemaVer > rec.AppSchemaVersion {
		return ReleaseRecord{}, fmt.Errorf(
			"%w: live schema is at v%d while release %q expects schema <= v%d; restore persistent data or run down-migration first",
			ErrSchemaRollbackIncompatible, rl.state.CurrentSchemaVer, rec.ReleaseID, rec.AppSchemaVersion,
		)
	}

	if epoch > rl.state.FencingEpoch {
		rl.state.FencingEpoch = epoch
	}
	if err := rl.atomicSymlinkLocked(rec.ReleaseDir); err != nil {
		return ReleaseRecord{}, err
	}
	if rl.state.ActiveReleaseID != "" && rl.state.ActiveReleaseID != rec.ReleaseID {
		rl.state.PreviousReleaseID = rl.state.ActiveReleaseID
	}
	rl.state.ActiveReleaseID = rec.ReleaseID
	rec.ActivatedAt = time.Now().UTC()
	rl.state.Releases[rec.ReleaseID] = rec
	rl.state.History = append(rl.state.History, rec.ReleaseID)
	if err := rl.saveLocked(); err != nil {
		return ReleaseRecord{}, err
	}
	return rec, nil
}

// RecordRestoredSchemaVersion updates CurrentSchemaVer after an operator restores a persistent database backup.
func (rl *ReleaseLayout) RecordRestoredSchemaVersion(schemaVer int) error {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	rl.state.CurrentSchemaVer = schemaVer
	return rl.saveLocked()
}

func (rl *ReleaseLayout) atomicSymlinkLocked(targetDir string) error {
	var suffix [4]byte
	_, _ = rand.Read(suffix[:])
	tmpLink := filepath.Join(rl.baseDir, ".current.tmp."+hex.EncodeToString(suffix[:]))
	currentLink := filepath.Join(rl.baseDir, "current")
	_ = os.Remove(tmpLink)
	if err := os.Symlink(targetDir, tmpLink); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		// Windows MoveFileExW rejects replacing an existing directory symlink reparse point.
		_ = os.Remove(currentLink)
	}
	if err := os.Rename(tmpLink, currentLink); err != nil {
		_ = os.Remove(tmpLink)
		return err
	}
	return nil
}
