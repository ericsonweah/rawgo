package assets

import (
	"bytes"
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ReleaseSnapshot is an immutable point-in-time pairing of a validated Manifest and asset Sources.
// In-flight HTTP requests capture the active *ReleaseSnapshot pointer atomically at request start.
type ReleaseSnapshot struct {
	ReleaseID string
	Manifest  *Manifest
	Sources   []*Source
	CreatedAt time.Time
}

// Server is a concurrency-safe http.Handler that serves static and fingerprinted assets
// with RFC 9110 conditional requests, byte ranges, content negotiation, and atomic release swaps.
type Server struct {
	cfg            ServerConfig
	urlPrefix      string
	activeSnapshot atomic.Pointer[ReleaseSnapshot]
	snapMu         sync.Mutex
	history        []*ReleaseSnapshot
	metaCache      *metadataCache
	compressSem    chan struct{}
	closed         atomic.Bool

	// Atomic operational counters
	requestsTotal         atomic.Int64
	hits200               atomic.Int64
	hits206               atomic.Int64
	hits304               atomic.Int64
	preconditionFailed412 atomic.Int64
	rangeUnsatisfiable416 atomic.Int64
	notFound404           atomic.Int64
	methodNotAllowed405   atomic.Int64
	notAcceptable406      atomic.Int64
	forbidden403          atomic.Int64
	bytesServed           atomic.Int64
	identityResponses     atomic.Int64
	gzipResponses         atomic.Int64
	deflateResponses      atomic.Int64
	runtimeCompressed     atomic.Int64
	snapshotActivations   atomic.Int64
	rollbacksTotal        atomic.Int64
}

// NewServer validates cfg and constructs a ready-to-mount asset Server without starting background goroutines.
func NewServer(cfg ServerConfig) (*Server, error) {
	if err := validateURLPrefixConfig(cfg.URLPrefix); err != nil {
		return nil, err
	}
	cfg.URLPrefix = NormalizeURLPrefix(cfg.URLPrefix)
	if cfg.Mode == "" {
		cfg.Mode = ModeProduction
	}
	if cfg.Mode != ModeProduction && cfg.Mode != ModeDevelopment {
		return nil, fmt.Errorf("%w: unsupported Mode %q", ErrInvalidConfig, cfg.Mode)
	}
	if len(cfg.Sources) == 0 && len(cfg.PinnedSources) == 0 {
		return nil, fmt.Errorf("%w: Server requires at least one Source", ErrInvalidConfig)
	}
	for i, src := range cfg.PinnedSources {
		if src == nil || src.fsys == nil {
			return nil, fmt.Errorf("%w: nil PinnedSource at index %d", ErrInvalidConfig, i)
		}
	}
	for i, src := range cfg.Sources {
		if src == nil || src.fsys == nil {
			return nil, fmt.Errorf("%w: nil Source at index %d", ErrInvalidConfig, i)
		}
	}
	if err := validateCrossOriginConfig(cfg.CrossOrigin); err != nil {
		return nil, err
	}
	if cfg.Mode == ModeProduction && cfg.RequireManifest && cfg.Manifest == nil {
		return nil, ErrManifestRequired
	}
	if cfg.Manifest != nil {
		if err := cfg.Manifest.Validate(); err != nil {
			return nil, err
		}
	}
	if len(cfg.Sources) > 1 && cfg.CollisionPolicy == CollisionReject {
		if err := checkSourceCollisions(cfg.Sources); err != nil {
			return nil, err
		}
	}

	if cfg.ImmutableCacheControl == "" {
		cfg.ImmutableCacheControl = "public, max-age=31536000, immutable"
	}
	if cfg.MutableCacheControl == "" {
		cfg.MutableCacheControl = "public, max-age=300, must-revalidate"
	}
	if cfg.DevelopmentCacheControl == "" {
		cfg.DevelopmentCacheControl = "no-cache, max-age=0, must-revalidate"
	}
	if cfg.MaxMetadataCacheEntries <= 0 {
		cfg.MaxMetadataCacheEntries = DefaultMaxMetadataCacheEntries
	}
	if cfg.MaxNonSeekableBufferBytes <= 0 {
		cfg.MaxNonSeekableBufferBytes = DefaultMaxNonSeekableBufferBytes
	}
	if cfg.MaxRangeParts <= 0 {
		cfg.MaxRangeParts = DefaultMaxRangeParts
	}
	if cfg.MaxRuntimeCompressionBytes <= 0 {
		cfg.MaxRuntimeCompressionBytes = 2 << 20
	}
	if cfg.MaxConcurrentCompressions <= 0 {
		cfg.MaxConcurrentCompressions = 16
	}
	if cfg.MaxRetainedSnapshots <= 0 {
		cfg.MaxRetainedSnapshots = 5
	}

	relID := "unversioned"
	if cfg.Manifest != nil && cfg.Manifest.ReleaseID != "" {
		relID = cfg.Manifest.ReleaseID
	}
	srcCopy := mergePinnedSources(cfg.PinnedSources, cfg.Sources)

	initialSnap := &ReleaseSnapshot{
		ReleaseID: relID,
		Manifest:  cfg.Manifest,
		Sources:   srcCopy,
		CreatedAt: time.Now().UTC(),
	}

	s := &Server{
		cfg:         cfg,
		urlPrefix:   cfg.URLPrefix,
		metaCache:   newMetadataCache(cfg.MaxMetadataCacheEntries),
		compressSem: make(chan struct{}, cfg.MaxConcurrentCompressions),
	}
	s.activeSnapshot.Store(initialSnap)
	s.snapshotActivations.Store(1)
	return s, nil
}

func mergePinnedSources(pinned, base []*Source) []*Source {
	out := make([]*Source, 0, len(pinned)+len(base))
	seen := make(map[*Source]bool, len(pinned)+len(base))
	for _, src := range pinned {
		if src == nil || seen[src] {
			continue
		}
		seen[src] = true
		out = append(out, src)
	}
	for _, src := range base {
		if src == nil || seen[src] {
			continue
		}
		seen[src] = true
		out = append(out, src)
	}
	return out
}

func (s *Server) isAllowedUnlistedPath(relPath string) bool {
	if len(s.cfg.AllowedUnlistedPrefixes) == 0 {
		return false
	}
	cleanRel := strings.TrimPrefix(relPath, "/")
	for _, rawPrefix := range s.cfg.AllowedUnlistedPrefixes {
		p := strings.TrimPrefix(strings.TrimSpace(rawPrefix), "/")
		if p == "" {
			continue
		}
		if strings.HasSuffix(p, "/") {
			if strings.HasPrefix(cleanRel, p) {
				return true
			}
			continue
		}
		if cleanRel == p || strings.HasPrefix(cleanRel, p+"/") {
			return true
		}
	}
	return false
}

func validateURLPrefixConfig(prefix string) error {
	trimmed := strings.TrimSpace(prefix)
	if trimmed == "" {
		return nil
	}
	if !strings.HasPrefix(trimmed, "/") {
		return fmt.Errorf("%w: URLPrefix %q must start with '/'", ErrInvalidConfig, prefix)
	}
	if strings.ContainsAny(trimmed, "?#\\ \t\r\n\x00") || strings.Contains(trimmed, "//") || strings.Contains(trimmed, "..") {
		return fmt.Errorf("%w: ambiguous or invalid URLPrefix %q", ErrInvalidConfig, prefix)
	}
	return nil
}

func validateCrossOriginConfig(co CrossOriginPolicy) error {
	switch co.ResourcePolicy {
	case "", "same-origin", "same-site", "cross-origin":
	default:
		return fmt.Errorf("%w: invalid CrossOrigin.ResourcePolicy %q", ErrInvalidConfig, co.ResourcePolicy)
	}
	for _, orig := range co.AllowedOrigins {
		if orig == "*" {
			if !co.AllowWildcardOrigin {
				return fmt.Errorf("%w: wildcard '*' in AllowedOrigins requires AllowWildcardOrigin=true", ErrInvalidConfig)
			}
			continue
		}
		if err := validateCleanOrigin(orig); err != nil {
			return err
		}
	}
	return nil
}

func validateCleanOrigin(rawOrigin string) error {
	trimmed := strings.TrimSpace(rawOrigin)
	if trimmed == "" {
		return fmt.Errorf("%w: empty origin", ErrInvalidOrigin)
	}
	if strings.ContainsAny(trimmed, "\r\n\x00 \t") {
		return fmt.Errorf("%w: control characters in origin %q", ErrInvalidOrigin, rawOrigin)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidOrigin, err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("%w: origin %q must be scheme://host[:port] without path, credentials, query, or fragment", ErrInvalidOrigin, rawOrigin)
	}
	return nil
}

func checkSourceCollisions(sources []*Source) error {
	seen := make(map[string]string)
	for _, src := range sources {
		if !src.Capabilities().SupportsReadDir {
			continue
		}
		err := fs.WalkDir(src.fsys, ".", func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if p == "." {
				return nil
			}
			if d.IsDir() {
				if strings.HasPrefix(path.Base(p), ".") || path.Base(p) == "manifests" {
					return fs.SkipDir
				}
				return nil
			}
			if IsBlockedAssetPath(p, false, true) {
				return nil
			}
			if prevSource, exists := seen[p]; exists {
				return fmt.Errorf("%w: %q present in both %q and %q", ErrSourceCollision, p, prevSource, src.Name())
			}
			seen[p] = src.Name()
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// ActiveSnapshot returns the currently active immutable ReleaseSnapshot.
func (s *Server) ActiveSnapshot() *ReleaseSnapshot {
	return s.activeSnapshot.Load()
}

// ActivateSnapshot validates manifest, verifies that all referenced artifacts exist in the
// snapshot's sources, and atomically switches the active ReleaseSnapshot without interrupting
// in-flight HTTP requests. The previous snapshot is retained in bounded history for Rollback().
func (s *Server) ActivateSnapshot(manifest *Manifest, sources ...*Source) error {
	if s.closed.Load() {
		return ErrServerClosed
	}
	if manifest == nil {
		return ErrManifestRequired
	}
	if err := manifest.Validate(); err != nil {
		return err
	}

	s.snapMu.Lock()
	defer s.snapMu.Unlock()

	cur := s.activeSnapshot.Load()
	nextSources := cur.Sources
	if len(sources) > 0 {
		nextSources = mergePinnedSources(s.cfg.PinnedSources, sources)
	}
	// Verify every asset in the manifest is readable from at least one source before activating
	if err := verifyManifestAcrossSources(nextSources, manifest); err != nil {
		return err
	}

	nextSnap := &ReleaseSnapshot{
		ReleaseID: manifest.ReleaseID,
		Manifest:  manifest,
		Sources:   nextSources,
		CreatedAt: time.Now().UTC(),
	}

	if cur != nil {
		s.history = append(s.history, cur)
		if len(s.history) > s.cfg.MaxRetainedSnapshots {
			s.history = s.history[len(s.history)-s.cfg.MaxRetainedSnapshots:]
		}
	}
	s.activeSnapshot.Store(nextSnap)
	s.snapshotActivations.Add(1)
	return nil
}

func verifyManifestAcrossSources(sources []*Source, m *Manifest) error {
	for logicalKey, asset := range m.Assets {
		found := false
		for _, src := range sources {
			if err := verifySingleArtifact(src, asset.FingerprintedPath, asset.Size, asset.ContentHash); err == nil {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("%w: asset %q (%s) missing or corrupted in all sources", ErrReleaseVerificationFailed, logicalKey, asset.FingerprintedPath)
		}
	}
	return nil
}

// Rollback atomically restores the most recent historical ReleaseSnapshot after verifying its assets.
func (s *Server) Rollback() (*Manifest, error) {
	if s.closed.Load() {
		return nil, ErrServerClosed
	}
	s.snapMu.Lock()
	defer s.snapMu.Unlock()

	if len(s.history) == 0 {
		return nil, ErrNoPreviousRelease
	}
	prev := s.history[len(s.history)-1]
	if prev.Manifest != nil {
		if err := verifyManifestAcrossSources(prev.Sources, prev.Manifest); err != nil {
			return nil, err
		}
	}
	s.history = s.history[:len(s.history)-1]
	s.activeSnapshot.Store(prev)
	s.rollbacksTotal.Add(1)
	return prev.Manifest, nil
}

// Close marks the Server closed and clears its bounded metadata cache.
func (s *Server) Close() error {
	s.closed.Store(true)
	if s.metaCache != nil {
		s.metaCache.mu.Lock()
		s.metaCache.ll.Init()
		s.metaCache.items = make(map[string]*list.Element)
		s.metaCache.mu.Unlock()
	}
	return nil
}

// Stats returns a point-in-time snapshot of server counters and cache metrics.
func (s *Server) Stats() Stats {
	snap := s.activeSnapshot.Load()
	relID := ""
	if snap != nil {
		relID = snap.ReleaseID
	}
	entries, hits, misses, evictions := s.metaCache.stats()
	return Stats{
		RequestsTotal:          s.requestsTotal.Load(),
		Hits200:                s.hits200.Load(),
		Hits206:                s.hits206.Load(),
		Hits304:                s.hits304.Load(),
		PreconditionFailed412:  s.preconditionFailed412.Load(),
		RangeUnsatisfiable416:  s.rangeUnsatisfiable416.Load(),
		NotFound404:            s.notFound404.Load(),
		MethodNotAllowed405:    s.methodNotAllowed405.Load(),
		NotAcceptable406:       s.notAcceptable406.Load(),
		Forbidden403:           s.forbidden403.Load(),
		BytesServed:            s.bytesServed.Load(),
		IdentityResponses:      s.identityResponses.Load(),
		GzipResponses:          s.gzipResponses.Load(),
		DeflateResponses:       s.deflateResponses.Load(),
		RuntimeCompressed:      s.runtimeCompressed.Load(),
		SnapshotActivations:    s.snapshotActivations.Load(),
		RollbacksTotal:         s.rollbacksTotal.Load(),
		MetadataCacheEntries:   entries,
		MetadataCacheHits:      hits,
		MetadataCacheMisses:    misses,
		MetadataCacheEvictions: evictions,
		ActiveReleaseID:        relID,
	}
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	s.requestsTotal.Add(1)

	snap := s.activeSnapshot.Load()
	relID := ""
	if snap != nil {
		relID = snap.ReleaseID
	}

	if s.closed.Load() || snap == nil {
		s.writeError(w, r, http.StatusServiceUnavailable, "Service Unavailable", relID, start, ErrServerClosed)
		return
	}

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		s.methodNotAllowed405.Add(1)
		w.Header().Set("Allow", "GET, HEAD")
		s.writeError(w, r, http.StatusMethodNotAllowed, "Method Not Allowed", relID, start, nil)
		return
	}

	relPath, err := ValidateHTTPRequestPath(r.URL.Path, r.URL.EscapedPath(), s.urlPrefix, s.cfg.AllowStrippedPrefix)
	if err != nil {
		if errors.Is(err, ErrPathTraversal) {
			s.forbidden403.Add(1)
			s.writeError(w, r, http.StatusForbidden, "Forbidden", relID, start, err)
			return
		}
		s.serveNotFound(w, r, relID, start)
		return
	}

	if relPath == "." {
		if s.cfg.IndexFile == "" {
			s.serveNotFound(w, r, relID, start)
			return
		}
		relPath = s.cfg.IndexFile
	}

	allowMaps := s.cfg.AllowSourceMaps || s.cfg.Mode == ModeDevelopment
	if IsBlockedAssetPath(relPath, s.cfg.AllowHiddenFiles, allowMaps) {
		s.serveNotFound(w, r, relID, start)
		return
	}

	// Resolve against Manifest if present
	var (
		manifestAsset   ManifestAsset
		inManifest      bool
		isFingerprinted bool
		openPath        = relPath
	)

	if snap.Manifest != nil {
		if ma, ok := snap.Manifest.LookupFingerprinted(relPath); ok {
			manifestAsset = ma
			inManifest = true
			isFingerprinted = true
			openPath = ma.FingerprintedPath
		} else if s.cfg.AllowLogicalURLs || s.cfg.Mode == ModeDevelopment {
			if ma, ok := snap.Manifest.LookupLogical(relPath); ok {
				manifestAsset = ma
				inManifest = true
				isFingerprinted = false
				openPath = ma.FingerprintedPath
			}
		}
		if !inManifest && s.cfg.RequireManifest && !s.cfg.AllowUnlistedAssets && s.cfg.Mode == ModeProduction && !s.isAllowedUnlistedPath(relPath) {
			s.serveNotFound(w, r, relID, start)
			return
		}
	}

	// Open primary (identity) file across Sources
	src, idFile, idInfo, openErr := s.openFromSources(snap.Sources, openPath, relPath)
	if openErr != nil {
		if errors.Is(openErr, ErrSymlinkDenied) || errors.Is(openErr, ErrPathTraversal) {
			s.forbidden403.Add(1)
			s.writeError(w, r, http.StatusForbidden, "Forbidden", relID, start, openErr)
			return
		}
		s.serveNotFound(w, r, relID, start)
		return
	}
	defer func() {
		if idFile != nil {
			_ = idFile.Close()
		}
	}()

	contentType := manifestAsset.ContentType
	if contentType == "" {
		contentType = ResolveContentType(relPath, s.cfg.CustomMIMETypes)
	}

	// Determine available encodings for Accept-Encoding negotiation
	available := map[string]bool{"identity": true}
	var (
		gzSidecarPath string
		gzSidecarMeta EncodedRepresentation
		hasGzSidecar  bool
		zzSidecarPath string
		zzSidecarMeta EncodedRepresentation
		hasZzSidecar  bool
	)

	acceptEncodingHdr := strings.TrimSpace(r.Header.Get("Accept-Encoding"))
	if s.cfg.EnablePrecompressed && acceptEncodingHdr != "" {
		if inManifest && len(manifestAsset.Encodings) > 0 {
			if enc, ok := manifestAsset.Encodings["gzip"]; ok {
				available["gzip"] = true
				gzSidecarPath = enc.SidecarPath
				gzSidecarMeta = enc
				hasGzSidecar = true
			}
			if enc, ok := manifestAsset.Encodings["deflate"]; ok {
				available["deflate"] = true
				zzSidecarPath = enc.SidecarPath
				zzSidecarMeta = enc
				hasZzSidecar = true
			}
		} else {
			if s.sidecarExists(src, openPath+".gz") {
				available["gzip"] = true
				gzSidecarPath = openPath + ".gz"
				hasGzSidecar = true
			}
			if s.sidecarExists(src, openPath+".zz") {
				available["deflate"] = true
				zzSidecarPath = openPath + ".zz"
				hasZzSidecar = true
			}
		}
	}

	canRuntimeCompress := s.cfg.EnableRuntimeCompression &&
		idInfo.Size() >= 256 &&
		idInfo.Size() <= s.cfg.MaxRuntimeCompressionBytes &&
		IsCompressibleContentType(relPath, contentType)

	if canRuntimeCompress {
		available["gzip"] = true
		available["deflate"] = true
	}

	if s.cfg.EnablePrecompressed || canRuntimeCompress || len(available) > 1 {
		AddVaryHeader(w.Header(), "Accept-Encoding")
	}

	selectedEncoding, acceptable := NegotiateEncoding(r.Header.Get("Accept-Encoding"), available)
	if !acceptable {
		s.notAcceptable406.Add(1)
		s.writeError(w, r, http.StatusNotAcceptable, "Not Acceptable", relID, start, nil)
		return
	}

	// Prepare the selected representation (file/reader, size, ETag, Last-Modified)
	var (
		repFile      fs.File
		repReader    io.ReadSeeker
		repSize      int64
		repETag      string
		lastModified time.Time
	)

	if !idInfo.ModTime().IsZero() && idInfo.ModTime().Unix() > 1 {
		lastModified = idInfo.ModTime().UTC()
	}

	switch selectedEncoding {
	case "gzip":
		if hasGzSidecar {
			sf, sinfo, sErr := src.OpenAsset(gzSidecarPath, false)
			if sErr == nil {
				defer sf.Close()
				repFile = sf
				repSize = sinfo.Size()
				repETag = gzSidecarMeta.ETag
				if repETag == "" {
					repETag, _, _ = s.resolveNonManifestMeta(src, gzSidecarPath, sf, sinfo, contentType, "-gzip")
				}
				w.Header().Set("Content-Encoding", "gzip")
				s.gzipResponses.Add(1)
			}
		}
		if repFile == nil && canRuntimeCompress {
			compressed, cETag, cErr := s.runtimeCompressAsset(r, idFile, idInfo.Size(), "gzip")
			if cErr == nil {
				repReader = bytes.NewReader(compressed)
				repSize = int64(len(compressed))
				repETag = cETag
				w.Header().Set("Content-Encoding", "gzip")
				s.gzipResponses.Add(1)
				s.runtimeCompressed.Add(1)
			}
		}
		if repFile == nil && repReader == nil {
			selectedEncoding = "identity"
		}

	case "deflate":
		if hasZzSidecar {
			sf, sinfo, sErr := src.OpenAsset(zzSidecarPath, false)
			if sErr == nil {
				defer sf.Close()
				repFile = sf
				repSize = sinfo.Size()
				repETag = zzSidecarMeta.ETag
				if repETag == "" {
					repETag, _, _ = s.resolveNonManifestMeta(src, zzSidecarPath, sf, sinfo, contentType, "-deflate")
				}
				w.Header().Set("Content-Encoding", "deflate")
				s.deflateResponses.Add(1)
			}
		}
		if repFile == nil && canRuntimeCompress {
			compressed, cETag, cErr := s.runtimeCompressAsset(r, idFile, idInfo.Size(), "deflate")
			if cErr == nil {
				repReader = bytes.NewReader(compressed)
				repSize = int64(len(compressed))
				repETag = cETag
				w.Header().Set("Content-Encoding", "deflate")
				s.deflateResponses.Add(1)
				s.runtimeCompressed.Add(1)
			}
		}
		if repFile == nil && repReader == nil {
			selectedEncoding = "identity"
		}
	}

	if selectedEncoding == "identity" {
		s.identityResponses.Add(1)
		repFile = idFile
		repSize = idInfo.Size()
		if inManifest && manifestAsset.ETag != "" {
			repETag = manifestAsset.ETag
		} else {
			var preRead []byte
			repETag, preRead, err = s.resolveNonManifestMeta(src, openPath, idFile, idInfo, contentType, "")
			if err != nil {
				s.serveNotFound(w, r, relID, start)
				return
			}
			if preRead != nil {
				repReader = bytes.NewReader(preRead)
			}
		}
	}

	// Set Security, Cross-Origin, Cache-Control, and Validator headers BEFORE evaluating conditionals
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	if !s.cfg.DisableSVGCSP && strings.HasPrefix(strings.ToLower(contentType), "image/svg+xml") {
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	}
	s.applyCrossOriginHeaders(w, r, contentType, relPath)
	h.Set("Cache-Control", s.selectCacheControl(r, isFingerprinted))
	if repETag != "" {
		h.Set("ETag", repETag)
	}
	if !lastModified.IsZero() {
		h.Set("Last-Modified", lastModified.Format(http.TimeFormat))
	}

	// Evaluate RFC 9110 Conditionals
	isCond := r.Header.Get("If-Match") != "" ||
		r.Header.Get("If-Unmodified-Since") != "" ||
		r.Header.Get("If-None-Match") != "" ||
		r.Header.Get("If-Modified-Since") != ""

	if handled, condStatus := EvaluateConditional(w, r, repETag, lastModified); handled {
		if condStatus == http.StatusNotModified {
			s.hits304.Add(1)
		} else if condStatus == http.StatusPreconditionFailed {
			s.preconditionFailed412.Add(1)
		}
		s.emitEvent(r.Context(), RequestEvent{
			Method:          r.Method,
			Status:          condStatus,
			Encoding:        selectedEncoding,
			ContentType:     contentType,
			BytesServed:     0,
			IsFingerprinted: isFingerprinted,
			IsConditional:   true,
			ReleaseID:       relID,
			Duration:        time.Since(start),
		})
		return
	}

	// Stream response (or byte ranges)
	if repReader == nil {
		// If no Range header is present and repFile does not implement io.Seeker, stream directly without buffering!
		if strings.TrimSpace(r.Header.Get("Range")) == "" {
			if rs, ok := repFile.(io.ReadSeeker); ok {
				repReader = rs
			} else {
				h.Set("Accept-Ranges", "bytes")
				h.Set("Content-Type", contentType)
				if repSize >= 0 {
					h.Set("Content-Length", strconv.FormatInt(repSize, 10))
				}
				w.WriteHeader(http.StatusOK)
				var written int64
				var streamErr error
				if r.Method == http.MethodGet {
					written, streamErr = copyWithContext(r, w, repFile)
				}
				s.hits200.Add(1)
				s.bytesServed.Add(written)
				s.emitEvent(r.Context(), RequestEvent{
					Method:          r.Method,
					Status:          http.StatusOK,
					Encoding:        selectedEncoding,
					ContentType:     contentType,
					BytesServed:     written,
					IsFingerprinted: isFingerprinted,
					IsConditional:   isCond,
					ReleaseID:       relID,
					Duration:        time.Since(start),
					Err:             streamErr,
				})
				return
			}
		} else {
			var seekErr error
			repReader, seekErr = EnsureReadSeeker(repFile, repSize, s.cfg.MaxNonSeekableBufferBytes)
			if seekErr != nil {
				s.rangeUnsatisfiable416.Add(1)
				h.Del("Content-Encoding")
				h.Set("Content-Range", fmt.Sprintf("bytes */%d", repSize))
				s.writeError(w, r, http.StatusRequestedRangeNotSatisfiable, "Range Not Satisfiable", relID, start, seekErr)
				return
			}
		}
	}

	status, written, isRange, serveErr := serveStreamOrRanges(
		w, r, contentType, repETag, lastModified, repSize, repReader, s.cfg.MaxRangeParts,
	)
	switch status {
	case http.StatusOK:
		s.hits200.Add(1)
	case http.StatusPartialContent:
		s.hits206.Add(1)
	case http.StatusRequestedRangeNotSatisfiable:
		s.rangeUnsatisfiable416.Add(1)
	}
	s.bytesServed.Add(written)
	s.emitEvent(r.Context(), RequestEvent{
		Method:          r.Method,
		Status:          status,
		Encoding:        selectedEncoding,
		ContentType:     contentType,
		BytesServed:     written,
		IsFingerprinted: isFingerprinted,
		IsRange:         isRange,
		IsConditional:   isCond,
		ReleaseID:       relID,
		Duration:        time.Since(start),
		Err:             serveErr,
	})
}

func (s *Server) openFromSources(sources []*Source, primaryPath, fallbackPath string) (*Source, fs.File, fs.FileInfo, error) {
	var lastErr error = fs.ErrNotExist
	for _, src := range sources {
		f, info, err := src.OpenAsset(primaryPath, s.cfg.IndexFile != "")
		if err == nil && info.IsDir() && s.cfg.IndexFile != "" {
			_ = f.Close()
			idxPath := path.Join(primaryPath, s.cfg.IndexFile)
			f, info, err = src.OpenAsset(idxPath, false)
		}
		if err == nil {
			return src, f, info, nil
		}
		if errors.Is(err, ErrSymlinkDenied) || errors.Is(err, ErrPathTraversal) {
			return src, nil, nil, err
		}
		if fallbackPath != primaryPath {
			f2, info2, err2 := src.OpenAsset(fallbackPath, false)
			if err2 == nil {
				return src, f2, info2, nil
			}
			if errors.Is(err2, ErrSymlinkDenied) || errors.Is(err2, ErrPathTraversal) {
				return src, nil, nil, err2
			}
		}
		lastErr = err
	}
	return nil, nil, nil, lastErr
}

func (s *Server) sidecarExists(src *Source, sidecarPath string) bool {
	if src == nil || sidecarPath == "" {
		return false
	}
	f, info, err := src.OpenAsset(sidecarPath, false)
	if err != nil {
		return false
	}
	_ = f.Close()
	return !info.IsDir()
}

func (s *Server) resolveNonManifestMeta(
	src *Source,
	relPath string,
	f fs.File,
	info fs.FileInfo,
	contentType string,
	suffix string,
) (etag string, preRead []byte, err error) {
	cacheKey := src.Name() + ":" + relPath + suffix
	if cached, ok := s.metaCache.get(cacheKey, info.Size(), info); ok {
		return cached.etag, nil, nil
	}

	h := sha256.New()
	if rs, ok := f.(io.ReadSeeker); ok {
		if _, err := io.Copy(h, rs); err != nil {
			return "", nil, err
		}
		if _, err := rs.Seek(0, io.SeekStart); err != nil {
			return "", nil, err
		}
	} else {
		// If the non-seekable stream exceeds MaxNonSeekableBufferBytes, do not buffer or advance the stream;
		// allow the caller to stream directly from offset 0 without loading the file into memory.
		if info.Size() > s.cfg.MaxNonSeekableBufferBytes {
			if !info.ModTime().IsZero() && info.ModTime().Unix() > 1 {
				return fmt.Sprintf(`W/"%x-%x%s"`, info.ModTime().UTC().UnixNano(), info.Size(), suffix), nil, nil
			}
			return "", nil, nil
		}
		data, readErr := io.ReadAll(io.LimitReader(f, s.cfg.MaxNonSeekableBufferBytes+1))
		if readErr != nil {
			return "", nil, readErr
		}
		h.Write(data)
		preRead = data
	}

	sum := h.Sum(nil)
	etag = fmt.Sprintf(`"sha256-%s%s"`, hex.EncodeToString(sum[:12]), suffix)
	var modNano int64
	if !info.ModTime().IsZero() {
		modNano = info.ModTime().UTC().UnixNano()
	}
	s.metaCache.put(cachedFileMeta{
		key:         cacheKey,
		size:        info.Size(),
		modTimeNano: modNano,
		etag:        etag,
		contentType: contentType,
	})
	return etag, preRead, nil
}

func (s *Server) runtimeCompressAsset(r *http.Request, f fs.File, size int64, coding string) ([]byte, string, error) {
	select {
	case s.compressSem <- struct{}{}:
		defer func() { <-s.compressSem }()
	case <-r.Context().Done():
		return nil, "", r.Context().Err()
	}

	raw, err := io.ReadAll(io.LimitReader(f, size+1))
	if err != nil {
		return nil, "", err
	}
	if rs, ok := f.(io.ReadSeeker); ok {
		_, _ = rs.Seek(0, io.SeekStart)
	}
	if err := r.Context().Err(); err != nil {
		return nil, "", err
	}

	var compressed []byte
	switch coding {
	case "gzip":
		compressed, err = compressDeterministicGzip(raw)
	case "deflate":
		compressed, err = compressDeterministicDeflate(raw)
	default:
		return nil, "", errors.New("unsupported runtime coding")
	}
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(compressed)
	etag := fmt.Sprintf(`"sha256-%s-%s"`, hex.EncodeToString(sum[:12]), coding)
	return compressed, etag, nil
}

func (s *Server) selectCacheControl(r *http.Request, isFingerprinted bool) string {
	if s.cfg.ProtectedAssets || (!s.cfg.DisablePrivateOnAuthHeader && strings.TrimSpace(r.Header.Get("Authorization")) != "") {
		return "private, no-cache, must-revalidate"
	}
	if s.cfg.Mode == ModeDevelopment {
		return sanitizeHeaderValue(s.cfg.DevelopmentCacheControl)
	}
	if isFingerprinted {
		return sanitizeHeaderValue(s.cfg.ImmutableCacheControl)
	}
	return sanitizeHeaderValue(s.cfg.MutableCacheControl)
}

func (s *Server) applyCrossOriginHeaders(w http.ResponseWriter, r *http.Request, contentType, relPath string) {
	co := s.cfg.CrossOrigin
	h := w.Header()
	if co.ResourcePolicy != "" {
		h.Set("Cross-Origin-Resource-Policy", sanitizeHeaderValue(co.ResourcePolicy))
	}
	if co.TimingAllowOrigin != "" {
		h.Set("Timing-Allow-Origin", sanitizeHeaderValue(co.TimingAllowOrigin))
	}
	if len(co.AllowedOrigins) == 0 {
		return
	}
	if co.FontsAndModulesOnly {
		ext := strings.ToLower(path.Ext(relPath))
		switch ext {
		case ".woff2", ".woff", ".ttf", ".otf", ".eot", ".js", ".mjs", ".css":
		default:
			return
		}
	}
	reqOrigin := strings.TrimSpace(r.Header.Get("Origin"))
	for _, allowed := range co.AllowedOrigins {
		if allowed == "*" && co.AllowWildcardOrigin {
			h.Set("Access-Control-Allow-Origin", "*")
			return
		}
		if reqOrigin != "" && strings.EqualFold(reqOrigin, allowed) {
			h.Set("Access-Control-Allow-Origin", sanitizeHeaderValue(allowed))
			AddVaryHeader(h, "Origin")
			return
		}
	}
}

func (s *Server) serveNotFound(w http.ResponseWriter, r *http.Request, relID string, start time.Time) {
	s.notFound404.Add(1)
	if s.cfg.NotFoundHandler != nil {
		s.cfg.NotFoundHandler.ServeHTTP(w, r)
		s.emitEvent(r.Context(), RequestEvent{
			Method:    r.Method,
			Status:    http.StatusNotFound,
			ReleaseID: relID,
			Duration:  time.Since(start),
		})
		return
	}
	s.writeError(w, r, http.StatusNotFound, "Not Found", relID, start, nil)
}

func (s *Server) writeError(w http.ResponseWriter, r *http.Request, status int, msg, relID string, start time.Time, err error) {
	h := w.Header()
	h.Del("Content-Encoding")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = io.WriteString(w, msg+"\n")
	}
	s.emitEvent(r.Context(), RequestEvent{
		Method:    r.Method,
		Status:    status,
		ReleaseID: relID,
		Duration:  time.Since(start),
		Err:       err,
	})
}

func (s *Server) emitEvent(ctx interface{ Done() <-chan struct{} }, ev RequestEvent) {
	if s.cfg.Observer != nil {
		if c, ok := ctx.(interface {
			Deadline() (time.Time, bool)
			Done() <-chan struct{}
			Err() error
			Value(any) any
		}); ok {
			s.cfg.Observer(c, ev)
		}
	}
}

// Resolver resolves logical asset names into deployment-correct URLs, Subresource Integrity
// digests, and context-escaped HTML tags for standard html/template or view engines.
type Resolver struct {
	mu                     sync.RWMutex
	mode                   OperatingMode
	urlPrefix              string
	basePath               string
	assetOrigin            string
	manifest               *Manifest
	source                 *Source
	allowDevFallbackInProd bool
}

// NewResolver validates cfg and creates an asset URL and HTML tag Resolver.
func NewResolver(cfg ResolverConfig) (*Resolver, error) {
	if cfg.Mode == "" {
		cfg.Mode = ModeProduction
	}
	if cfg.Mode != ModeProduction && cfg.Mode != ModeDevelopment {
		return nil, fmt.Errorf("%w: unsupported Mode %q", ErrInvalidConfig, cfg.Mode)
	}
	if err := validateURLPrefixConfig(cfg.URLPrefix); err != nil {
		return nil, err
	}
	if cfg.BasePath != "" {
		if err := validateURLPrefixConfig(cfg.BasePath); err != nil {
			return nil, fmt.Errorf("%w: invalid BasePath %q", ErrInvalidConfig, cfg.BasePath)
		}
	}
	origin := strings.TrimSpace(cfg.AssetOrigin)
	if origin != "" {
		origin = strings.TrimRight(origin, "/")
		if err := validateCleanOrigin(origin); err != nil {
			return nil, err
		}
	}
	if cfg.Manifest != nil {
		if err := cfg.Manifest.Validate(); err != nil {
			return nil, err
		}
	}
	if cfg.Mode == ModeProduction && !cfg.AllowDevFallbackInProd && cfg.Manifest == nil {
		return nil, ErrManifestRequired
	}

	basePath := ""
	if strings.TrimSpace(cfg.BasePath) != "" && strings.TrimSpace(cfg.BasePath) != "/" {
		basePath = NormalizeURLPrefix(cfg.BasePath)
	}

	return &Resolver{
		mode:                   cfg.Mode,
		urlPrefix:              NormalizeURLPrefix(cfg.URLPrefix),
		basePath:               basePath,
		assetOrigin:            origin,
		manifest:               cfg.Manifest,
		source:                 cfg.Source,
		allowDevFallbackInProd: cfg.AllowDevFallbackInProd,
	}, nil
}

// SetManifest atomically updates the Resolver's active Manifest after validating it.
func (r *Resolver) SetManifest(m *Manifest) error {
	if m == nil {
		if r.mode == ModeProduction && !r.allowDevFallbackInProd {
			return ErrManifestRequired
		}
		r.mu.Lock()
		r.manifest = nil
		r.mu.Unlock()
		return nil
	}
	if err := m.Validate(); err != nil {
		return err
	}
	r.mu.Lock()
	r.manifest = m
	r.mu.Unlock()
	return nil
}

// URL resolves a logical asset path (e.g. "js/app.js") to its deployable URL
// under the configured AssetOrigin, BasePath, and URLPrefix.
func (r *Resolver) URL(logicalName string) (string, error) {
	clean, err := CleanLogicalPath(logicalName)
	if err != nil {
		return "", err
	}

	r.mu.RLock()
	m := r.manifest
	mode := r.mode
	allowFallback := r.allowDevFallbackInProd
	src := r.source
	r.mu.RUnlock()

	if m != nil {
		if asset, ok := m.LookupLogical(clean); ok {
			return r.formatFullURL(asset.FingerprintedPath), nil
		}
		if mode == ModeProduction && !allowFallback {
			return "", fmt.Errorf("%w: %q", ErrAssetNotInManifest, clean)
		}
	} else if mode == ModeProduction && !allowFallback {
		return "", ErrManifestRequired
	}

	if src != nil {
		f, _, err := src.OpenAsset(clean, false)
		if err != nil {
			return "", fmt.Errorf("%w: %q (%v)", ErrAssetNotInManifest, clean, err)
		}
		_ = f.Close()
	}
	return r.formatFullURL(clean), nil
}

// Integrity returns the W3C Subresource Integrity string (e.g. "sha256-...") for logicalName.
func (r *Resolver) Integrity(logicalName string) (string, error) {
	clean, err := CleanLogicalPath(logicalName)
	if err != nil {
		return "", err
	}
	r.mu.RLock()
	m := r.manifest
	mode := r.mode
	r.mu.RUnlock()

	if m != nil {
		if asset, ok := m.LookupLogical(clean); ok {
			return asset.Integrity, nil
		}
		if mode == ModeProduction {
			return "", fmt.Errorf("%w: %q", ErrAssetNotInManifest, clean)
		}
	} else if mode == ModeProduction {
		return "", ErrManifestRequired
	}
	return "", nil
}

// Asset returns the full ManifestAsset metadata for logicalName.
func (r *Resolver) Asset(logicalName string) (ManifestAsset, error) {
	clean, err := CleanLogicalPath(logicalName)
	if err != nil {
		return ManifestAsset{}, err
	}
	r.mu.RLock()
	m := r.manifest
	r.mu.RUnlock()
	if m == nil {
		return ManifestAsset{}, ErrManifestRequired
	}
	a, ok := m.LookupLogical(clean)
	if !ok {
		return ManifestAsset{}, fmt.Errorf("%w: %q", ErrAssetNotInManifest, clean)
	}
	return a, nil
}

func (r *Resolver) formatFullURL(relAssetPath string) string {
	escapedRel := escapeAssetURLPath(relAssetPath)
	var prefixPart string
	if r.urlPrefix == "/" {
		prefixPart = "/" + escapedRel
	} else {
		prefixPart = r.urlPrefix + "/" + escapedRel
	}
	return r.assetOrigin + r.basePath + prefixPart
}

func escapeAssetURLPath(relPath string) string {
	segs := strings.Split(relPath, "/")
	for i, seg := range segs {
		segs[i] = url.PathEscape(seg)
	}
	return strings.Join(segs, "/")
}

// ScriptTag builds a context-escaped <script type="module" src="..." integrity="..."> tag.
// Optional key=value or boolean attributes ("defer", "async", "nonce=...") are strictly validated.
func (r *Resolver) ScriptTag(logicalName string, extraAttrs ...string) (template.HTML, error) {
	u, err := r.URL(logicalName)
	if err != nil {
		return "", err
	}
	sri, _ := r.Integrity(logicalName)
	extra, err := formatValidatedHTMLAttrs(extraAttrs)
	if err != nil {
		return "", err
	}

	var b strings.Builder
	b.WriteString(`<script type="module" src="`)
	b.WriteString(template.HTMLEscapeString(u))
	b.WriteByte('"')
	if sri != "" {
		b.WriteString(` integrity="`)
		b.WriteString(template.HTMLEscapeString(sri))
		b.WriteString(`" crossorigin="anonymous"`)
	}
	b.WriteString(extra)
	b.WriteString(`></script>`)
	return template.HTML(b.String()), nil
}

// StyleTag builds a context-escaped <link rel="stylesheet" href="..." integrity="..."> tag.
func (r *Resolver) StyleTag(logicalName string, extraAttrs ...string) (template.HTML, error) {
	u, err := r.URL(logicalName)
	if err != nil {
		return "", err
	}
	sri, _ := r.Integrity(logicalName)
	extra, err := formatValidatedHTMLAttrs(extraAttrs)
	if err != nil {
		return "", err
	}

	var b strings.Builder
	b.WriteString(`<link rel="stylesheet" href="`)
	b.WriteString(template.HTMLEscapeString(u))
	b.WriteByte('"')
	if sri != "" {
		b.WriteString(` integrity="`)
		b.WriteString(template.HTMLEscapeString(sri))
		b.WriteString(`" crossorigin="anonymous"`)
	}
	b.WriteString(extra)
	b.WriteByte('>')
	return template.HTML(b.String()), nil
}

// PreloadTag builds a <link rel="modulepreload"> (for .js/.mjs) or <link rel="preload" as="..."> tag.
func (r *Resolver) PreloadTag(logicalName string, extraAttrs ...string) (template.HTML, error) {
	u, err := r.URL(logicalName)
	if err != nil {
		return "", err
	}
	sri, _ := r.Integrity(logicalName)
	extra, err := formatValidatedHTMLAttrs(extraAttrs)
	if err != nil {
		return "", err
	}

	ext := strings.ToLower(path.Ext(logicalName))
	rel := "preload"
	asType := ""
	needCORS := false
	switch ext {
	case ".js", ".mjs":
		rel = "modulepreload"
		needCORS = true
	case ".css":
		asType = "style"
	case ".woff2", ".woff", ".ttf", ".otf":
		asType = "font"
		needCORS = true
	case ".svg", ".png", ".jpg", ".jpeg", ".gif", ".webp", ".avif":
		asType = "image"
	default:
		asType = "fetch"
		needCORS = true
	}

	var b strings.Builder
	b.WriteString(`<link rel="`)
	b.WriteString(rel)
	b.WriteString(`" href="`)
	b.WriteString(template.HTMLEscapeString(u))
	b.WriteByte('"')
	if asType != "" {
		b.WriteString(` as="`)
		b.WriteString(asType)
		b.WriteByte('"')
	}
	if sri != "" {
		b.WriteString(` integrity="`)
		b.WriteString(template.HTMLEscapeString(sri))
		b.WriteByte('"')
		needCORS = true
	}
	if needCORS {
		b.WriteString(` crossorigin="anonymous"`)
	}
	b.WriteString(extra)
	b.WriteByte('>')
	return template.HTML(b.String()), nil
}

// ImportMapTag builds a deterministic <script type="importmap"> tag resolving logical asset paths
// through the Resolver while leaving bare/external URLs intact.
func (r *Resolver) ImportMapTag(specifiers map[string]string, nonce ...string) (template.HTML, error) {
	resolved := make(map[string]string, len(specifiers))
	keys := make([]string, 0, len(specifiers))
	for k := range specifiers {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, k := range keys {
		if strings.TrimSpace(k) == "" {
			return "", fmt.Errorf("%w: empty importmap specifier key", ErrInvalidConfig)
		}
		target := specifiers[k]
		if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") || strings.HasPrefix(target, "/") {
			resolved[k] = target
			continue
		}
		u, err := r.URL(target)
		if err != nil {
			return "", err
		}
		resolved[k] = u
	}

	payload := map[string]map[string]string{
		"imports": resolved,
	}
	rawJSON, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	safeJSON := strings.ReplaceAll(string(rawJSON), "<", `\u003c`)

	nonceAttr := ""
	if len(nonce) > 0 && strings.TrimSpace(nonce[0]) != "" {
		extra, err := formatValidatedHTMLAttrs([]string{"nonce=" + strings.TrimSpace(nonce[0])})
		if err != nil {
			return "", err
		}
		nonceAttr = extra
	}
	return template.HTML(`<script type="importmap"` + nonceAttr + `>` + safeJSON + `</script>`), nil
}

var allowedExtraAttributes = map[string]bool{
	"nonce":          true,
	"defer":          true,
	"async":          true,
	"media":          true,
	"fetchpriority":  true,
	"referrerpolicy": true,
	"id":             true,
	"title":          true,
}

func formatValidatedHTMLAttrs(attrs []string) (string, error) {
	if len(attrs) == 0 {
		return "", nil
	}
	var b strings.Builder
	for _, raw := range attrs {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if strings.ContainsAny(trimmed, "<>\"'`\r\n\x00") {
			return "", fmt.Errorf("%w: unsafe characters in %q", ErrInvalidAttribute, raw)
		}
		eq := strings.IndexByte(trimmed, '=')
		var name, val string
		hasVal := false
		if eq < 0 {
			name = strings.ToLower(trimmed)
		} else {
			name = strings.ToLower(strings.TrimSpace(trimmed[:eq]))
			val = strings.TrimSpace(trimmed[eq+1:])
			hasVal = true
		}
		if strings.HasPrefix(name, "on") {
			return "", fmt.Errorf("%w: event handler attribute %q is forbidden", ErrInvalidAttribute, name)
		}
		if !allowedExtraAttributes[name] && !strings.HasPrefix(name, "data-") {
			return "", fmt.Errorf("%w: attribute %q is not in allowlist", ErrInvalidAttribute, name)
		}
		for i := 0; i < len(name); i++ {
			ch := name[i]
			if !((ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '-') {
				return "", fmt.Errorf("%w: invalid attribute name %q", ErrInvalidAttribute, name)
			}
		}
		b.WriteByte(' ')
		b.WriteString(name)
		if hasVal {
			b.WriteString(`="`)
			b.WriteString(template.HTMLEscapeString(val))
			b.WriteByte('"')
		}
	}
	return b.String(), nil
}

// FuncMap returns an html/template.FuncMap for resolving asset URLs, SRI digests, and HTML tags
// in standard Go templates without requiring rawgo-view.
func (r *Resolver) FuncMap() template.FuncMap {
	return template.FuncMap{
		"asset":          r.URL,
		"assetIntegrity": r.Integrity,
		"scriptTag":      r.ScriptTag,
		"styleTag":       r.StyleTag,
		"preloadTag":     r.PreloadTag,
		"importMapTag":   r.ImportMapTag,
	}
}
