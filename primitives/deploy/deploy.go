package deploy

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// Version is the semantic version of the standalone rawgo-deploy primitive.
	Version = "0.7.0"

	MediaTypeOCILayerTarGzip = "application/vnd.oci.image.layer.v1.tar+gzip"
	MediaTypeOCIConfigJSON   = "application/vnd.oci.image.config.v1+json"
	MediaTypeOCIManifestJSON = "application/vnd.oci.image.manifest.v1+json"

	// DefaultMaxLayerFileBytes bounds any single unpacked file inside an OCI layer (64 MiB).
	DefaultMaxLayerFileBytes int64 = 64 << 20
	// DefaultMaxLayerTotalBytes bounds cumulative unpacked bytes across an OCI extraction (256 MiB).
	DefaultMaxLayerTotalBytes int64 = 256 << 20
	// DefaultMaxLayerEntries bounds total tar header entries inspected during extraction.
	DefaultMaxLayerEntries int = 8192

	ociWhiteoutPrefix = ".wh."
	ociWhiteoutOpaque = ".wh..wh..opq"
)

var (
	ErrBlobNotFound               = errors.New("deploy: content-addressable blob not found")
	ErrDigestMismatch             = errors.New("deploy: OCI blob digest verification failed")
	ErrPathEscape                 = errors.New("deploy: tar entry path escapes sandbox rootfs")
	ErrUnsafeTarEntry             = errors.New("deploy: unsafe tar entry type or symlink rejected")
	ErrLayerQuotaExceeded         = errors.New("deploy: OCI layer unpacked byte or entry quota exceeded")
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
	mu                 sync.RWMutex
	rootDir            string
	maxStoreBytes      int64
	maxLayerFileBytes  int64
	maxLayerTotalBytes int64
	maxLayerEntries    int
	blobs              map[string][]byte
	manifests          map[string]OCIManifest
	tags               map[string]string // tag -> manifest digest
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
		rootDir:            cleanRoot,
		maxLayerFileBytes:  DefaultMaxLayerFileBytes,
		maxLayerTotalBytes: DefaultMaxLayerTotalBytes,
		maxLayerEntries:    DefaultMaxLayerEntries,
		blobs:              make(map[string][]byte),
		manifests:          make(map[string]OCIManifest),
		tags:               make(map[string]string),
	}
	if cleanRoot != "" {
		if err := ls.loadIndexLocked(); err != nil {
			return nil, err
		}
	}
	return ls, nil
}

// SetExtractionQuotas configures unpacked per-file byte, cumulative byte, and entry-count limits
// enforced by ExtractLayerToMap and AssembleRootFS. Values <= 0 fall back to safe defaults.
func (s *LayerStore) SetExtractionQuotas(maxFileBytes, maxTotalBytes int64, maxEntries int) {
	s.mu.Lock()
	s.maxLayerFileBytes = maxFileBytes
	s.maxLayerTotalBytes = maxTotalBytes
	s.maxLayerEntries = maxEntries
	s.mu.Unlock()
}

// ExtractionQuotas returns the effective unpacked per-file byte, cumulative byte, and entry-count limits.
func (s *LayerStore) ExtractionQuotas() (maxFileBytes, maxTotalBytes int64, maxEntries int) {
	s.mu.RLock()
	maxFileBytes = s.maxLayerFileBytes
	maxTotalBytes = s.maxLayerTotalBytes
	maxEntries = s.maxLayerEntries
	s.mu.RUnlock()
	if maxFileBytes <= 0 {
		maxFileBytes = DefaultMaxLayerFileBytes
	}
	if maxTotalBytes <= 0 {
		maxTotalBytes = DefaultMaxLayerTotalBytes
	}
	if maxEntries <= 0 {
		maxEntries = DefaultMaxLayerEntries
	}
	return maxFileBytes, maxTotalBytes, maxEntries
}

func computeSHA256Digest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func parseSHA256HexDigest(digest string) (string, bool) {
	if !strings.HasPrefix(digest, "sha256:") {
		return "", false
	}
	hexPart := strings.TrimPrefix(digest, "sha256:")
	if len(hexPart) != 64 {
		return "", false
	}
	for i := 0; i < len(hexPart); i++ {
		c := hexPart[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return "", false
		}
	}
	return strings.ToLower(hexPart), true
}

func (s *LayerStore) putBlobLocked(data []byte) (string, error) {
	digest := computeSHA256Digest(data)
	if s.rootDir != "" {
		hexPart := strings.TrimPrefix(digest, "sha256:")
		blobPath := filepath.Join(s.rootDir, "blobs", "sha256", hexPart)
		if _, err := os.Stat(blobPath); err == nil {
			return digest, nil
		}
		if s.maxStoreBytes > 0 {
			used := s.storeBytesUsedLocked()
			if used+int64(len(data)) > s.maxStoreBytes {
				return "", fmt.Errorf("%w: %d + %d > %d", ErrStorageQuotaExceeded, used, len(data), s.maxStoreBytes)
			}
		}
		if err := writeFileAtomicSync(blobPath, data, 0o644); err != nil {
			return "", err
		}
		return digest, nil
	}
	if _, exists := s.blobs[digest]; !exists && s.maxStoreBytes > 0 {
		used := s.storeBytesUsedLocked()
		if used+int64(len(data)) > s.maxStoreBytes {
			return "", fmt.Errorf("%w: %d + %d > %d", ErrStorageQuotaExceeded, used, len(data), s.maxStoreBytes)
		}
	}
	s.blobs[digest] = append([]byte(nil), data...)
	return digest, nil
}

// PutBlob stores raw content-addressable bytes and returns their verified sha256:... digest.
func (s *LayerStore) PutBlob(data []byte) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.putBlobLocked(data)
}

// GetBlob retrieves and verifies a content-addressable blob by its sha256:... digest.
func (s *LayerStore) GetBlob(digest string) ([]byte, error) {
	digest = strings.ToLower(strings.TrimSpace(digest))
	hexPart, valid := parseSHA256HexDigest(digest)
	if !valid {
		return nil, ErrBlobNotFound
	}
	s.mu.RLock()
	data, ok := s.blobs[digest]
	root := s.rootDir
	s.mu.RUnlock()

	if !ok && root != "" {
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

func (s *LayerStore) openVerifiedBlobReader(digest string, copyBuf []byte) (io.ReadCloser, error) {
	digest = strings.ToLower(strings.TrimSpace(digest))
	hexPart, valid := parseSHA256HexDigest(digest)
	if !valid {
		return nil, ErrBlobNotFound
	}
	s.mu.RLock()
	data, ok := s.blobs[digest]
	root := s.rootDir
	s.mu.RUnlock()

	if root != "" {
		blobPath := filepath.Join(root, "blobs", "sha256", hexPart)
		f, err := os.Open(blobPath)
		if err == nil {
			h := sha256.New()
			if _, cErr := io.CopyBuffer(h, f, copyBuf); cErr != nil {
				_ = f.Close()
				return nil, cErr
			}
			actual := "sha256:" + hex.EncodeToString(h.Sum(nil))
			if actual != digest {
				_ = f.Close()
				return nil, fmt.Errorf("%w: expected %s, got %s", ErrDigestMismatch, digest, actual)
			}
			if _, sErr := f.Seek(0, io.SeekStart); sErr != nil {
				_ = f.Close()
				return nil, sErr
			}
			return f, nil
		}
		if !ok {
			return nil, ErrBlobNotFound
		}
	}
	if !ok {
		return nil, ErrBlobNotFound
	}
	if actual := computeSHA256Digest(data); actual != digest {
		return nil, fmt.Errorf("%w: expected %s, got %s", ErrDigestMismatch, digest, actual)
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

// VerifyBlob checks that a blob exists and its SHA-256 content matches digest.
func (s *LayerStore) VerifyBlob(digest string) (bool, error) {
	buf := make([]byte, 32*1024)
	rc, err := s.openVerifiedBlobReader(digest, buf)
	if err != nil {
		return false, err
	}
	_ = rc.Close()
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

func sanitizeOCITarPath(rawName string) (cleanSlash string, isRoot bool, err error) {
	if strings.IndexByte(rawName, 0) >= 0 || strings.ContainsRune(rawName, '\\') {
		return "", false, fmt.Errorf("%w: %q", ErrPathEscape, rawName)
	}
	trimmed := strings.TrimLeft(rawName, "/")
	if trimmed == "" || trimmed == "." {
		return "", true, nil
	}
	segments := strings.Split(trimmed, "/")
	for i, seg := range segments {
		if seg == ".." {
			return "", false, fmt.Errorf("%w: %q", ErrPathEscape, rawName)
		}
		if i == 0 && strings.ContainsRune(seg, ':') {
			return "", false, fmt.Errorf("%w: %q", ErrPathEscape, rawName)
		}
	}
	cleanSlash = path.Clean(trimmed)
	if cleanSlash == "." || cleanSlash == "" {
		return "", true, nil
	}
	if cleanSlash == ".." || strings.HasPrefix(cleanSlash, "../") {
		return "", false, fmt.Errorf("%w: %q", ErrPathEscape, rawName)
	}
	return cleanSlash, false, nil
}

func validateTarHeaderType(hdr *tar.Header, isRoot bool) (skip bool, err error) {
	switch hdr.Typeflag {
	case tar.TypeXHeader, tar.TypeXGlobalHeader:
		return true, nil
	case tar.TypeDir:
		return isRoot, nil
	case tar.TypeReg, tar.TypeRegA:
		if isRoot {
			return false, fmt.Errorf("%w: regular file targeting root %q", ErrPathEscape, hdr.Name)
		}
		return false, nil
	default:
		return false, fmt.Errorf("%w: entry %q typeflag %q", ErrUnsafeTarEntry, hdr.Name, hdr.Typeflag)
	}
}

// ExtractLayerToMap verifies and unpacks a tar+gzip OCI layer blob into a map of relative path -> file bytes,
// enforcing path containment, safe tar entry types, and non-truncating unpacked byte/entry quotas.
func (s *LayerStore) ExtractLayerToMap(layerDigest string) (map[string][]byte, error) {
	copyBuf := make([]byte, 32*1024)
	rc, err := s.openVerifiedBlobReader(layerDigest, copyBuf)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()

	gr, err := gzip.NewReader(rc)
	if err != nil {
		return nil, err
	}
	defer func() { _ = gr.Close() }()

	maxFile, maxTotal, maxEntries := s.ExtractionQuotas()
	tr := tar.NewReader(gr)
	out := make(map[string][]byte)
	var totalBytes int64
	entries := 0

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		entries++
		if entries > maxEntries {
			return nil, fmt.Errorf("%w: entries %d > %d", ErrLayerQuotaExceeded, entries, maxEntries)
		}
		clean, isRoot, err := sanitizeOCITarPath(hdr.Name)
		if err != nil {
			return nil, err
		}
		skip, err := validateTarHeaderType(hdr, isRoot)
		if err != nil {
			return nil, err
		}
		if skip || hdr.Typeflag == tar.TypeDir {
			continue
		}
		if hdr.Size < 0 || hdr.Size > maxFile {
			return nil, fmt.Errorf("%w: entry %q size %d > %d", ErrLayerQuotaExceeded, clean, hdr.Size, maxFile)
		}
		remaining := maxTotal - totalBytes
		if hdr.Size > remaining {
			return nil, fmt.Errorf("%w: total unpacked bytes %d + %d > %d", ErrLayerQuotaExceeded, totalBytes, hdr.Size, maxTotal)
		}
		limit := maxFile
		if remaining < limit {
			limit = remaining
		}
		data, err := io.ReadAll(io.LimitReader(tr, limit+1))
		if err != nil {
			return nil, err
		}
		if int64(len(data)) > limit {
			return nil, fmt.Errorf("%w: entry %q exceeded unpacked byte quota (%d)", ErrLayerQuotaExceeded, clean, limit)
		}
		totalBytes += int64(len(data))
		out[clean] = data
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

func verifyContainedNoSymlinkPath(realTarget, relSlash string) (string, error) {
	if relSlash == "" || relSlash == "." {
		return realTarget, nil
	}
	dest := filepath.Join(realTarget, filepath.FromSlash(relSlash))
	relCheck, err := filepath.Rel(realTarget, dest)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) || filepath.IsAbs(relCheck) {
		return "", fmt.Errorf("%w: %s", ErrPathEscape, relSlash)
	}
	cur := realTarget
	for _, seg := range strings.Split(relCheck, string(filepath.Separator)) {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return "", fmt.Errorf("%w: %s", ErrPathEscape, relSlash)
		}
		cur = filepath.Join(cur, seg)
		if fi, lerr := os.Lstat(cur); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("%w: symlink component %q inside rootfs", ErrUnsafeTarEntry, relSlash)
		}
	}
	return dest, nil
}

func applyOCIWhiteout(realTarget, dirSlash, base string, activeFiles map[string]struct{}) (bool, error) {
	if base == ociWhiteoutOpaque {
		dirDest, err := verifyContainedNoSymlinkPath(realTarget, dirSlash)
		if err != nil {
			return false, err
		}
		if entries, rErr := os.ReadDir(dirDest); rErr == nil {
			for _, ent := range entries {
				childPath := filepath.Join(dirDest, ent.Name())
				if fi, lerr := os.Lstat(childPath); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
					return false, fmt.Errorf("%w: symlink %q encountered during opaque whiteout", ErrUnsafeTarEntry, ent.Name())
				}
				if err := os.RemoveAll(childPath); err != nil {
					return false, err
				}
			}
		}
		prefix := dirSlash + "/"
		for k := range activeFiles {
			if dirSlash == "." || dirSlash == "" || k == dirSlash || strings.HasPrefix(k, prefix) {
				delete(activeFiles, k)
			}
		}
		return true, nil
	}
	if !strings.HasPrefix(base, ociWhiteoutPrefix) {
		return false, nil
	}
	targetName := strings.TrimPrefix(base, ociWhiteoutPrefix)
	if targetName == "" || targetName == "." || targetName == ".." || strings.ContainsRune(targetName, '/') {
		return false, fmt.Errorf("%w: invalid OCI whiteout %q", ErrPathEscape, base)
	}
	victimSlash := targetName
	if dirSlash != "." && dirSlash != "" {
		victimSlash = dirSlash + "/" + targetName
	}
	victimDest, err := verifyContainedNoSymlinkPath(realTarget, victimSlash)
	if err != nil {
		return false, err
	}
	if err := os.RemoveAll(victimDest); err != nil {
		return false, err
	}
	victimPrefix := victimSlash + "/"
	for k := range activeFiles {
		if k == victimSlash || strings.HasPrefix(k, victimPrefix) {
			delete(activeFiles, k)
		}
	}
	return true, nil
}

func writeStreamedLayerFile(tr io.Reader, dest string, mode os.FileMode, limit int64, copyBuf []byte) (int64, error) {
	parentDir := filepath.Dir(dest)
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return 0, err
	}
	var suffix [6]byte
	_, _ = rand.Read(suffix[:])
	tmpPath := filepath.Join(parentDir, ".rawgo-layer-"+hex.EncodeToString(suffix[:]))
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, mode)
	if err != nil {
		return 0, err
	}
	written, copyErr := io.CopyBuffer(f, io.LimitReader(tr, limit+1), copyBuf)
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(tmpPath)
		return 0, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return 0, closeErr
	}
	if written > limit {
		_ = os.Remove(tmpPath)
		return 0, fmt.Errorf("%w: unpacked file exceeded byte quota (%d)", ErrLayerQuotaExceeded, limit)
	}
	if err := os.Chmod(tmpPath, mode); err != nil {
		_ = os.Remove(tmpPath)
		return 0, err
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		_ = os.Remove(tmpPath)
		return 0, err
	}
	return written, nil
}

// AssembleRootFS streams all layers of an OCI manifest in order directly into targetDir with O(1) heap buffering,
// enforcing strict filepath.Rel containment, symlink-free ancestors, unpacked byte/entry quotas, and OCI whiteouts.
func (s *LayerStore) AssembleRootFS(tagOrDigest, targetDir string) ([]string, error) {
	_, manifest, ok := s.ResolveTag(tagOrDigest)
	if !ok {
		return nil, ErrBlobNotFound
	}
	absTarget, err := filepath.Abs(filepath.Clean(targetDir))
	if err != nil {
		return nil, err
	}
	if fi, lerr := os.Lstat(absTarget); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: targetDir %q is a symlink", ErrUnsafeTarEntry, targetDir)
	}
	if err := os.MkdirAll(absTarget, 0o755); err != nil {
		return nil, err
	}
	realTarget, err := filepath.EvalSymlinks(absTarget)
	if err != nil {
		return nil, err
	}

	maxFile, maxTotal, maxEntries := s.ExtractionQuotas()
	copyBuf := make([]byte, 32*1024)
	activeFiles := make(map[string]struct{})
	var totalBytes int64
	totalEntries := 0

	for _, layer := range manifest.Layers {
		if err := s.streamLayerIntoRootFS(layer.Digest, realTarget, maxFile, maxTotal, maxEntries, &totalBytes, &totalEntries, copyBuf, activeFiles); err != nil {
			return nil, err
		}
	}

	extractedFiles := make([]string, 0, len(activeFiles))
	for relPath := range activeFiles {
		extractedFiles = append(extractedFiles, relPath)
	}
	sort.Strings(extractedFiles)
	return extractedFiles, nil
}

func (s *LayerStore) streamLayerIntoRootFS(
	layerDigest, realTarget string,
	maxFile, maxTotal int64,
	maxEntries int,
	totalBytes *int64,
	totalEntries *int,
	copyBuf []byte,
	activeFiles map[string]struct{},
) error {
	rc, err := s.openVerifiedBlobReader(layerDigest, copyBuf)
	if err != nil {
		return err
	}
	defer func() { _ = rc.Close() }()

	gr, err := gzip.NewReader(rc)
	if err != nil {
		return err
	}
	defer func() { _ = gr.Close() }()

	tr := tar.NewReader(gr)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		*totalEntries++
		if *totalEntries > maxEntries {
			return fmt.Errorf("%w: entries %d > %d", ErrLayerQuotaExceeded, *totalEntries, maxEntries)
		}
		cleanSlash, isRoot, err := sanitizeOCITarPath(hdr.Name)
		if err != nil {
			return err
		}
		skip, err := validateTarHeaderType(hdr, isRoot)
		if err != nil {
			return err
		}
		if skip {
			continue
		}

		base := path.Base(cleanSlash)
		dirSlash := path.Dir(cleanSlash)
		if dirSlash == "." {
			dirSlash = ""
		}
		handledWhiteout, err := applyOCIWhiteout(realTarget, dirSlash, base, activeFiles)
		if err != nil {
			return err
		}
		if handledWhiteout {
			continue
		}

		dest, err := verifyContainedNoSymlinkPath(realTarget, cleanSlash)
		if err != nil {
			return err
		}
		if hdr.Typeflag == tar.TypeDir {
			if err := os.MkdirAll(dest, 0o755); err != nil {
				return err
			}
			continue
		}

		if hdr.Size < 0 || hdr.Size > maxFile {
			return fmt.Errorf("%w: entry %q size %d > %d", ErrLayerQuotaExceeded, cleanSlash, hdr.Size, maxFile)
		}
		remaining := maxTotal - *totalBytes
		if hdr.Size > remaining {
			return fmt.Errorf("%w: cumulative unpacked bytes %d + %d > %d", ErrLayerQuotaExceeded, *totalBytes, hdr.Size, maxTotal)
		}
		limit := maxFile
		if remaining < limit {
			limit = remaining
		}

		// Verify parent directory ancestors created so far are symlink-free before creating parent dirs.
		if dirSlash != "" {
			if _, err := verifyContainedNoSymlinkPath(realTarget, dirSlash); err != nil {
				return err
			}
		}
		mode := os.FileMode(0o644)
		if strings.HasPrefix(cleanSlash, "bin/") || strings.HasSuffix(cleanSlash, ".sh") || hdr.Mode&0o111 != 0 {
			mode = 0o755
		}
		written, err := writeStreamedLayerFile(tr, dest, mode, limit, copyBuf)
		if err != nil {
			return err
		}
		*totalBytes += written
		activeFiles[cleanSlash] = struct{}{}
	}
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
	snap      atomic.Pointer[map[string]RolloutStatus]
	onShift   TrafficShiftHook
}

func cloneRolloutStatus(st *RolloutStatus) RolloutStatus {
	cp := *st
	if len(st.CanarySteps) > 0 {
		cp.CanarySteps = append([]int(nil), st.CanarySteps...)
	}
	return cp
}

func (rc *RolloutController) publishSnapshotLocked() {
	m := make(map[string]RolloutStatus, len(rc.rollouts))
	for k, v := range rc.rollouts {
		if v != nil {
			m[k] = cloneRolloutStatus(v)
		}
	}
	rc.snap.Store(&m)
}

// NewRolloutController creates a Blue-Green & Canary RolloutController.
func NewRolloutController(onShift TrafficShiftHook) *RolloutController {
	rc := &RolloutController{
		rollouts: make(map[string]*RolloutStatus),
		onShift:  onShift,
	}
	empty := make(map[string]RolloutStatus)
	rc.snap.Store(&empty)
	return rc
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
	rc.publishSnapshotLocked()
	snapshot := cloneRolloutStatus(st)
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
		snap := cloneRolloutStatus(st)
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
	rc.publishSnapshotLocked()
	snapshot := cloneRolloutStatus(st)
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
		rc.publishSnapshotLocked()
		snap := cloneRolloutStatus(st)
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
	rc.publishSnapshotLocked()
	snapshot := cloneRolloutStatus(st)
	hook := rc.onShift
	rc.mu.Unlock()

	if rolledBack && hook != nil {
		hook(snapshot)
	}
	return snapshot, rolledBack, nil
}

// GetRollout returns a cloned RolloutStatus for serviceName via a lock-free atomic snapshot.
func (rc *RolloutController) GetRollout(serviceName string) (RolloutStatus, bool) {
	if m := rc.snap.Load(); m != nil {
		st, ok := (*m)[strings.TrimSpace(serviceName)]
		if !ok {
			return RolloutStatus{}, false
		}
		if len(st.CanarySteps) > 0 {
			st.CanarySteps = append([]int(nil), st.CanarySteps...)
		}
		return st, true
	}
	rc.mu.RLock()
	defer rc.mu.RUnlock()
	st, ok := rc.rollouts[strings.TrimSpace(serviceName)]
	if !ok {
		return RolloutStatus{}, false
	}
	return cloneRolloutStatus(st), true
}
