package deploy

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// Version is the semantic version of the standalone rawgo-deploy primitive.
	Version = "0.5.0"

	MediaTypeOCILayerTarGzip = "application/vnd.oci.image.layer.v1.tar+gzip"
	MediaTypeOCIConfigJSON   = "application/vnd.oci.image.config.v1+json"
	MediaTypeOCIManifestJSON = "application/vnd.oci.image.manifest.v1+json"
)

var (
	ErrBlobNotFound               = errors.New("deploy: content-addressable blob not found")
	ErrDigestMismatch             = errors.New("deploy: OCI blob digest verification failed")
	ErrPathEscape                 = errors.New("deploy: tar entry path escapes sandbox rootfs")
	ErrRolloutNotFound            = errors.New("deploy: rollout not found")
	ErrInvalidRollout             = errors.New("deploy: invalid rollout configuration")
	ErrStorageQuotaExceeded       = errors.New("deploy: artifact store byte quota exceeded")
	ErrInvalidSignature           = errors.New("deploy: artifact cryptographic signature verification failed")
	ErrInvalidDeploymentProfile   = errors.New("deploy: invalid or unsupported deployment profile")
	ErrStaleReleaseEpoch          = errors.New("deploy: stale release fencing epoch rejected")
	ErrSchemaRollbackIncompatible = errors.New("deploy: target release requires incompatible database schema version")
	ErrReleaseNotFound            = errors.New("deploy: release not found in layout history")
)

// ============================================================================
// 1. Content-Addressable OCI Layer & Manifest Store
// ============================================================================

// OCIDescriptor describes a content-addressable OCI artifact blob.
type OCIDescriptor struct {
	MediaType string            `json:"mediaType"`
	Digest    string            `json:"digest"`
	DiffID    string            `json:"diffId,omitempty"`
	Size      int64             `json:"size"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

// OCIImageConfig describes the runtime configuration of an OCI container image.
type OCIImageConfig struct {
	Architecture string            `json:"architecture"`
	OS           string            `json:"os"`
	Env          []string          `json:"env,omitempty"`
	Entrypoint   []string          `json:"entrypoint,omitempty"`
	WorkingDir   string            `json:"workingDir,omitempty"`
	Labels       map[string]string `json:"labels,omitempty"`
	DiffIDs      []string          `json:"diff_ids,omitempty"`
	CreatedAt    time.Time         `json:"created"`
}

// OCIManifest represents an OCI Image Manifest v1 (schemaVersion 2).
type OCIManifest struct {
	SchemaVersion int               `json:"schemaVersion"`
	MediaType     string            `json:"mediaType"`
	Config        OCIDescriptor     `json:"config"`
	Layers        []OCIDescriptor   `json:"layers"`
	Annotations   map[string]string `json:"annotations,omitempty"`
}

// LayerStore is a content-addressable OCI blob, layer, and manifest store backed by a directory (or in-memory cache).
type LayerStore struct {
	mu            sync.RWMutex
	rootDir       string
	maxStoreBytes int64
	blobs         map[string][]byte
	manifests     map[string]OCIManifest
	tags          map[string]string // tag -> manifest digest
}

// NewLayerStore creates a content-addressable OCI LayerStore rooted at rootDir.
func NewLayerStore(rootDir string) (*LayerStore, error) {
	cleanRoot := strings.TrimSpace(rootDir)
	if cleanRoot != "" {
		if err := os.MkdirAll(filepath.Join(cleanRoot, "blobs", "sha256"), 0o755); err != nil {
			return nil, err
		}
	}
	ls := &LayerStore{
		rootDir:   cleanRoot,
		blobs:     make(map[string][]byte),
		manifests: make(map[string]OCIManifest),
		tags:      make(map[string]string),
	}
	if cleanRoot != "" {
		if err := ls.loadIndexLocked(); err != nil {
			return nil, err
		}
	}
	return ls, nil
}

func computeSHA256Digest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (s *LayerStore) putBlobLocked(data []byte) (string, error) {
	digest := computeSHA256Digest(data)
	if _, exists := s.blobs[digest]; !exists && s.maxStoreBytes > 0 {
		used := s.storeBytesUsedLocked()
		if used+int64(len(data)) > s.maxStoreBytes {
			return "", fmt.Errorf("%w: %d + %d > %d", ErrStorageQuotaExceeded, used, len(data), s.maxStoreBytes)
		}
	}
	copied := append([]byte(nil), data...)
	if s.rootDir != "" {
		hexPart := strings.TrimPrefix(digest, "sha256:")
		blobPath := filepath.Join(s.rootDir, "blobs", "sha256", hexPart)
		if _, err := os.Stat(blobPath); err != nil {
			if err := writeFileAtomicSync(blobPath, copied, 0o644); err != nil {
				return "", err
			}
		}
	}
	s.blobs[digest] = copied
	return digest, nil
}

// GetBlob retrieves and verifies a content-addressable blob by its sha256:... digest.
func (s *LayerStore) GetBlob(digest string) ([]byte, error) {
	digest = strings.TrimSpace(digest)
	s.mu.RLock()
	data, ok := s.blobs[digest]
	root := s.rootDir
	s.mu.RUnlock()

	if !ok && root != "" {
		hexPart := strings.TrimPrefix(digest, "sha256:")
		blobPath := filepath.Join(root, "blobs", "sha256", hexPart)
		diskBytes, err := os.ReadFile(blobPath)
		if err != nil {
			return nil, ErrBlobNotFound
		}
		data = diskBytes
	} else if !ok {
		return nil, ErrBlobNotFound
	}

	if actual := computeSHA256Digest(data); actual != digest {
		return nil, fmt.Errorf("%w: expected %s, got %s", ErrDigestMismatch, digest, actual)
	}
	return append([]byte(nil), data...), nil
}

// VerifyBlob checks that a blob exists and its SHA-256 content matches digest.
func (s *LayerStore) VerifyBlob(digest string) (bool, error) {
	_, err := s.GetBlob(digest)
	if err != nil {
		return false, err
	}
	return true, nil
}

// BuildLayerFromFiles packs a deterministic tar+gzip OCI layer from a map of relative path -> file bytes.
func (s *LayerStore) BuildLayerFromFiles(files map[string][]byte, annotations map[string]string) (OCIDescriptor, error) {
	paths := make([]string, 0, len(files))
	for p := range files {
		clean := filepath.ToSlash( filepath.Clean(strings.TrimPrefix(strings.TrimSpace(p), "/")) )
		if clean == "." || clean == "" || strings.HasPrefix(clean, "../") {
			return OCIDescriptor{}, fmt.Errorf("%w: %q", ErrPathEscape, p)
		}
		paths = append(paths, p)
	}
	sort.Strings(paths)

	var uncompressedTar bytes.Buffer
	tw := tar.NewWriter(&uncompressedTar)
	fixedTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	for _, origKey := range paths {
		content := files[origKey]
		cleanName := filepath.ToSlash(filepath.Clean(strings.TrimPrefix(strings.TrimSpace(origKey), "/")))
		hdr := &tar.Header{
			Name:     cleanName,
			Mode:     0o644,
			Size:     int64(len(content)),
			ModTime:  fixedTime,
			Typeflag: tar.TypeReg,
		}
		if strings.HasPrefix(cleanName, "bin/") || strings.HasSuffix(cleanName, ".sh") {
			hdr.Mode = 0o755
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return OCIDescriptor{}, err
		}
		if _, err := tw.Write(content); err != nil {
			return OCIDescriptor{}, err
		}
	}
	if err := tw.Close(); err != nil {
		return OCIDescriptor{}, err
	}

	diffID := computeSHA256Digest(uncompressedTar.Bytes())

	var compressedBuf bytes.Buffer
	gw, err := gzip.NewWriterLevel(&compressedBuf, gzip.BestCompression)
	if err != nil {
		return OCIDescriptor{}, err
	}
	gw.ModTime = fixedTime
	if _, err := gw.Write(uncompressedTar.Bytes()); err != nil {
		return OCIDescriptor{}, err
	}
	if err := gw.Close(); err != nil {
		return OCIDescriptor{}, err
	}

	compressedBytes := compressedBuf.Bytes()
	s.mu.Lock()
	digest, err := s.putBlobLocked(compressedBytes)
	s.mu.Unlock()
	if err != nil {
		return OCIDescriptor{}, err
	}

	return OCIDescriptor{
		MediaType:   MediaTypeOCILayerTarGzip,
		Digest:      digest,
		DiffID:      diffID,
		Size:        int64(len(compressedBytes)),
		Annotations: annotations,
	}, nil
}

// ExtractLayerToMap verifies and unpacks a tar+gzip OCI layer blob into a map of relative path -> file bytes.
func (s *LayerStore) ExtractLayerToMap(layerDigest string) (map[string][]byte, error) {
	compressed, err := s.GetBlob(layerDigest)
	if err != nil {
		return nil, err
	}
	gr, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, err
	}
	defer func() { _ = gr.Close() }()

	tr := tar.NewReader(gr)
	out := make(map[string][]byte)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		clean := filepath.ToSlash(filepath.Clean(strings.TrimPrefix(hdr.Name, "/")))
		if strings.HasPrefix(clean, "../") || clean == ".." {
			return nil, fmt.Errorf("%w: %q", ErrPathEscape, hdr.Name)
		}
		if hdr.Typeflag == tar.TypeReg || hdr.Typeflag == tar.TypeRegA {
			data, err := io.ReadAll(io.LimitReader(tr, 64*1024*1024))
			if err != nil {
				return nil, err
			}
			out[clean] = data
		}
	}
	return out, nil
}

// BuildManifest stores an OCIImageConfig and OCIManifest, tags it with tag, and returns the manifest descriptor and manifest.
func (s *LayerStore) BuildManifest(tag string, cfg OCIImageConfig, layers []OCIDescriptor, annotations map[string]string) (OCIDescriptor, OCIManifest, error) {
	if cfg.Architecture == "" {
		cfg.Architecture = "amd64"
	}
	if cfg.OS == "" {
		cfg.OS = "linux"
	}
	if cfg.CreatedAt.IsZero() {
		cfg.CreatedAt = time.Now().UTC()
	}
	cfg.DiffIDs = make([]string, len(layers))
	for i, l := range layers {
		if l.DiffID != "" {
			cfg.DiffIDs[i] = l.DiffID
		} else {
			cfg.DiffIDs[i] = l.Digest
		}
	}

	cfgBytes, err := json.Marshal(cfg)
	if err != nil {
		return OCIDescriptor{}, OCIManifest{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	cfgDigest, err := s.putBlobLocked(cfgBytes)
	if err != nil {
		return OCIDescriptor{}, OCIManifest{}, err
	}
	manifest := OCIManifest{
		SchemaVersion: 2,
		MediaType:     MediaTypeOCIManifestJSON,
		Config: OCIDescriptor{
			MediaType: MediaTypeOCIConfigJSON,
			Digest:    cfgDigest,
			Size:      int64(len(cfgBytes)),
		},
		Layers:      append([]OCIDescriptor(nil), layers...),
		Annotations: annotations,
	}
	manifestBytes, err := json.Marshal(manifest)
	if err != nil {
		return OCIDescriptor{}, OCIManifest{}, err
	}
	manifestDigest, err := s.putBlobLocked(manifestBytes)
	if err != nil {
		return OCIDescriptor{}, OCIManifest{}, err
	}
	s.manifests[manifestDigest] = manifest
	if cleanTag := strings.TrimSpace(tag); cleanTag != "" {
		s.tags[cleanTag] = manifestDigest
	}
	if err := s.saveIndexLocked(); err != nil {
		return OCIDescriptor{}, OCIManifest{}, err
	}
	return OCIDescriptor{
		MediaType: MediaTypeOCIManifestJSON,
		Digest:    manifestDigest,
		Size:      int64(len(manifestBytes)),
	}, manifest, nil
}

// ResolveTag resolves an image tag (or digest) to its stored OCIManifest.
func (s *LayerStore) ResolveTag(tagOrDigest string) (string, OCIManifest, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	key := strings.TrimSpace(tagOrDigest)
	if d, ok := s.tags[key]; ok {
		key = d
	}
	m, ok := s.manifests[key]
	return key, m, ok
}

// AssembleRootFS extracts all layers of an OCI manifest in order into targetDir, creating an isolated container rootfs.
func (s *LayerStore) AssembleRootFS(tagOrDigest, targetDir string) ([]string, error) {
	_, manifest, ok := s.ResolveTag(tagOrDigest)
	if !ok {
		return nil, ErrBlobNotFound
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return nil, err
	}
	var extractedFiles []string
	seen := make(map[string]struct{})
	for _, layer := range manifest.Layers {
		filesMap, err := s.ExtractLayerToMap(layer.Digest)
		if err != nil {
			return nil, err
		}
		for relPath, content := range filesMap {
			dest := filepath.Join(targetDir, filepath.FromSlash(relPath))
			if !strings.HasPrefix(filepath.Clean(dest), filepath.Clean(targetDir)) {
				return nil, fmt.Errorf("%w: %s", ErrPathEscape, relPath)
			}
			if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
				return nil, err
			}
			mode := os.FileMode(0o644)
			if strings.HasPrefix(relPath, "bin/") || strings.HasSuffix(relPath, ".sh") {
				mode = 0o755
			}
			if err := os.WriteFile(dest, content, mode); err != nil {
				return nil, err
			}
			if _, exists := seen[relPath]; !exists {
				seen[relPath] = struct{}{}
				extractedFiles = append(extractedFiles, relPath)
			}
		}
	}
	sort.Strings(extractedFiles)
	return extractedFiles, nil
}

// ============================================================================
// 2. Sandbox Resource Isolation & Environment Sanitization
// ============================================================================

// ResourceQuota specifies CPU, memory, and descriptor boundaries for a sandboxed service slot.
type ResourceQuota struct {
	MaxMemoryBytes   int64 `json:"max_memory_bytes"`
	MaxOpenFiles     int   `json:"max_open_files"`
	MaxGoroutines    int   `json:"max_goroutines"`
	CPUSharesPercent int   `json:"cpu_shares_percent"`
	ReadOnlyRootFS   bool  `json:"read_only_rootfs"`
}

// SandboxSpec describes an isolated runtime execution environment assembled from an OCI image.
type SandboxSpec struct {
	Name        string        `json:"name"`
	ImageRef    string        `json:"image_ref"`
	RootFSDir   string        `json:"rootfs_dir"`
	WorkDir     string        `json:"work_dir"`
	AllowedEnv  []string      `json:"allowed_env"`
	Quota       ResourceQuota `json:"quota"`
}

// FilterEnvironment filters raw "KEY=VALUE" pairs down to those explicitly permitted by AllowedEnv.
func (sp SandboxSpec) FilterEnvironment(rawEnv []string) []string {
	allow := make(map[string]struct{}, len(sp.AllowedEnv))
	for _, k := range sp.AllowedEnv {
		allow[strings.TrimSpace(k)] = struct{}{}
	}
	var out []string
	for _, kv := range rawEnv {
		eq := strings.IndexByte(kv, '=')
		if eq <= 0 {
			continue
		}
		key := strings.TrimSpace(kv[:eq])
		if _, ok := allow[key]; ok {
			out = append(out, kv)
		}
	}
	sort.Strings(out)
	return out
}

// ============================================================================
// 3. Blue-Green & Progressive Canary Rollout Controller with Auto-SLO Rollback
// ============================================================================

// RolloutPhase represents the lifecycle state of a Blue-Green or Canary deployment.
type RolloutPhase string

const (
	PhaseCanaryProgressing RolloutPhase = "CANARY_PROGRESSING"
	PhasePromoted          RolloutPhase = "PROMOTED"
	PhaseRolledBack        RolloutPhase = "ROLLED_BACK"
)

// SLOThresholds defines the health boundaries required for a canary deployment to advance.
type SLOThresholds struct {
	MaxErrorRate   float64       `json:"max_error_rate"`
	MaxP99Latency  time.Duration `json:"max_p99_latency"`
	MinSampleCount int           `json:"min_sample_count"`
}

// SLOMetricsSnapshot represents live observability metrics from app.Monitor / app.Proxy for a canary slot.
type SLOMetricsSnapshot struct {
	SampleCount int           `json:"sample_count"`
	ErrorRate   float64       `json:"error_rate"`
	P99Latency  time.Duration `json:"p99_latency"`
}

// RolloutSpec defines a Blue-Green + progressive Canary deployment between two image digests/slots.
type RolloutSpec struct {
	ServiceName      string        `json:"service_name"`
	StableSlot       string        `json:"stable_slot"` // e.g. "blue"
	CanarySlot       string        `json:"canary_slot"` // e.g. "green"
	StableImage      string        `json:"stable_image"`
	CanaryImage      string        `json:"canary_image"`
	StableBackendURL string        `json:"stable_backend_url"`
	CanaryBackendURL string        `json:"canary_backend_url"`
	CanarySteps      []int         `json:"canary_steps"` // e.g. [10, 25, 50, 100]
	SLO              SLOThresholds `json:"slo"`
}

// RolloutStatus reports the current state, traffic split, and history of a service rollout.
type RolloutStatus struct {
	ServiceName      string             `json:"service_name"`
	Phase            RolloutPhase       `json:"phase"`
	ActiveStableSlot string             `json:"active_stable_slot"`
	CandidateSlot    string             `json:"candidate_slot"`
	StableImage      string             `json:"stable_image"`
	CanaryImage      string             `json:"canary_image"`
	StableBackendURL string             `json:"stable_backend_url"`
	CanaryBackendURL string             `json:"canary_backend_url"`
	StableWeight     int                `json:"stable_weight"`
	CanaryWeight     int                `json:"canary_weight"`
	StepIndex        int                `json:"step_index"`
	CanarySteps      []int              `json:"canary_steps"`
	SLO              SLOThresholds      `json:"slo"`
	LastMetrics      SLOMetricsSnapshot `json:"last_metrics"`
	RollbackReason   string             `json:"rollback_reason,omitempty"`
	UpdatedAt        time.Time          `json:"updated_at"`
}

// TrafficShiftHook is invoked whenever a rollout changes the StableWeight / CanaryWeight split.
type TrafficShiftHook func(status RolloutStatus)

// RolloutController orchestrates zero-downtime Blue-Green and progressive Canary deployments.
type RolloutController struct {
	mu        sync.RWMutex
	statePath string
	rollouts  map[string]*RolloutStatus
	onShift   TrafficShiftHook
}

// NewRolloutController creates a Blue-Green & Canary RolloutController.
func NewRolloutController(onShift TrafficShiftHook) *RolloutController {
	return &RolloutController{
		rollouts: make(map[string]*RolloutStatus),
		onShift:  onShift,
	}
}

// StartRollout initiates a new progressive canary deployment for spec.ServiceName.
func (rc *RolloutController) StartRollout(spec RolloutSpec) (RolloutStatus, error) {
	spec.ServiceName = strings.TrimSpace(spec.ServiceName)
	if spec.ServiceName == "" || spec.CanaryImage == "" {
		return RolloutStatus{}, fmt.Errorf("%w: service_name and canary_image are required", ErrInvalidRollout)
	}
	if spec.StableSlot == "" {
		spec.StableSlot = "blue"
	}
	if spec.CanarySlot == "" {
		spec.CanarySlot = "green"
	}
	if len(spec.CanarySteps) == 0 {
		spec.CanarySteps = []int{10, 25, 50, 100}
	}
	if spec.SLO.MaxErrorRate <= 0 {
		spec.SLO.MaxErrorRate = 0.02
	}
	if spec.SLO.MaxP99Latency <= 0 {
		spec.SLO.MaxP99Latency = 250 * time.Millisecond
	}

	firstCanary := spec.CanarySteps[0]
	if firstCanary < 0 || firstCanary > 100 {
		return RolloutStatus{}, fmt.Errorf("%w: invalid initial canary weight %d", ErrInvalidRollout, firstCanary)
	}

	st := &RolloutStatus{
		ServiceName:      spec.ServiceName,
		Phase:            PhaseCanaryProgressing,
		ActiveStableSlot: spec.StableSlot,
		CandidateSlot:    spec.CanarySlot,
		StableImage:      spec.StableImage,
		CanaryImage:      spec.CanaryImage,
		StableBackendURL: spec.StableBackendURL,
		CanaryBackendURL: spec.CanaryBackendURL,
		StableWeight:     100 - firstCanary,
		CanaryWeight:     firstCanary,
		StepIndex:        0,
		CanarySteps:      append([]int(nil), spec.CanarySteps...),
		SLO:              spec.SLO,
		UpdatedAt:        time.Now().UTC(),
	}
	if firstCanary == 100 {
		st.Phase = PhasePromoted
		st.ActiveStableSlot = spec.CanarySlot
		st.StableImage = spec.CanaryImage
	}

	rc.mu.Lock()
	rc.rollouts[spec.ServiceName] = st
	_ = rc.saveStateLocked()
	snapshot := *st
	hook := rc.onShift
	rc.mu.Unlock()

	if hook != nil {
		hook(snapshot)
	}
	return snapshot, nil
}

// AdvanceCanary advances a progressing rollout to its next canary weight step or promotes the candidate slot to 100%.
func (rc *RolloutController) AdvanceCanary(serviceName string) (RolloutStatus, error) {
	rc.mu.Lock()
	st, ok := rc.rollouts[strings.TrimSpace(serviceName)]
	if !ok {
		rc.mu.Unlock()
		return RolloutStatus{}, ErrRolloutNotFound
	}
	if st.Phase != PhaseCanaryProgressing {
		snap := *st
		rc.mu.Unlock()
		return snap, nil
	}

	nextIdx := st.StepIndex + 1
	if nextIdx >= len(st.CanarySteps) || st.CanarySteps[nextIdx] >= 100 {
		st.StepIndex = len(st.CanarySteps) - 1
		st.CanaryWeight = 100
		st.StableWeight = 0
		st.Phase = PhasePromoted
		st.ActiveStableSlot = st.CandidateSlot
		st.StableImage = st.CanaryImage
	} else {
		st.StepIndex = nextIdx
		st.CanaryWeight = st.CanarySteps[nextIdx]
		st.StableWeight = 100 - st.CanaryWeight
	}
	st.UpdatedAt = time.Now().UTC()
	_ = rc.saveStateLocked()
	snapshot := *st
	hook := rc.onShift
	rc.mu.Unlock()

	if hook != nil {
		hook(snapshot)
	}
	return snapshot, nil
}

// EvaluateSLO checks live canary metrics against the rollout's SLOThresholds and triggers an automatic rollback if violated.
func (rc *RolloutController) EvaluateSLO(serviceName string, metrics SLOMetricsSnapshot) (RolloutStatus, bool, error) {
	rc.mu.Lock()
	st, ok := rc.rollouts[strings.TrimSpace(serviceName)]
	if !ok {
		rc.mu.Unlock()
		return RolloutStatus{}, false, ErrRolloutNotFound
	}
	st.LastMetrics = metrics
	st.UpdatedAt = time.Now().UTC()

	if metrics.SampleCount < st.SLO.MinSampleCount {
		snap := *st
		rc.mu.Unlock()
		return snap, false, nil
	}

	var reason string
	if st.SLO.MaxErrorRate > 0 && metrics.ErrorRate > st.SLO.MaxErrorRate {
		reason = fmt.Sprintf("error_rate %.4f exceeded threshold %.4f", metrics.ErrorRate, st.SLO.MaxErrorRate)
	} else if st.SLO.MaxP99Latency > 0 && metrics.P99Latency > st.SLO.MaxP99Latency {
		reason = fmt.Sprintf("p99_latency %s exceeded threshold %s", metrics.P99Latency, st.SLO.MaxP99Latency)
	}

	rolledBack := false
	if reason != "" && st.Phase == PhaseCanaryProgressing {
		st.Phase = PhaseRolledBack
		st.StableWeight = 100
		st.CanaryWeight = 0
		st.RollbackReason = reason
		rolledBack = true
	}
	_ = rc.saveStateLocked()
	snapshot := *st
	hook := rc.onShift
	rc.mu.Unlock()

	if rolledBack && hook != nil {
		hook(snapshot)
	}
	return snapshot, rolledBack, nil
}

// GetRollout returns the current RolloutStatus for serviceName.
func (rc *RolloutController) GetRollout(serviceName string) (RolloutStatus, bool) {
	rc.mu.RLock()
	defer rc.mu.RUnlock()
	st, ok := rc.rollouts[strings.TrimSpace(serviceName)]
	if !ok {
		return RolloutStatus{}, false
	}
	return *st, true
}
