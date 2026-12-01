package assets

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"
)

const (
	// Version is the semantic version of the rawgo-assets module.
	Version = "0.1.0"

	// ManifestSchemaV1 is the canonical schema identifier for v1 asset manifests.
	ManifestSchemaV1 = "rawgo-assets.v1"

	// ManagedMarkerFilename marks an output directory as explicitly managed by rawgo-assets.
	ManagedMarkerFilename = ".rawgo-assets-managed.json"

	// DefaultURLPrefix is the default URL mount prefix when none is specified.
	DefaultURLPrefix = "/assets"

	// DefaultFingerprintHexLen is the default hex length (64 bits / 16 hex chars) for URL fingerprints.
	DefaultFingerprintHexLen = 16

	// DefaultMaxManifestBytes bounds manifest JSON parsing (8 MiB).
	DefaultMaxManifestBytes = 8 << 20

	// DefaultMaxTransformAssetBytes bounds JS/CSS reference parsing per file (16 MiB).
	DefaultMaxTransformAssetBytes = 16 << 20

	// DefaultMaxFilesPerPrepare bounds total file count during a single Prepare run.
	DefaultMaxFilesPerPrepare = 50000

	// DefaultMaxMetadataCacheEntries bounds the in-memory validator cache for non-manifest files.
	DefaultMaxMetadataCacheEntries = 1024

	// DefaultMaxNonSeekableBufferBytes bounds in-memory buffering when a custom fs.File lacks io.Seeker.
	DefaultMaxNonSeekableBufferBytes = 4 << 20

	// DefaultMaxRangeParts bounds the number of byte-range specifiers accepted in a single Range header.
	DefaultMaxRangeParts = 8
)

var (
	ErrInvalidConfig              = errors.New("assets: invalid configuration")
	ErrPathTraversal              = errors.New("assets: path traversal or malformed asset path")
	ErrSymlinkDenied              = errors.New("assets: symlink traversal denied by security policy")
	ErrHiddenOrBlockedFile        = errors.New("assets: hidden, sensitive, or sidecar file blocked")
	ErrNotRegularFile             = errors.New("assets: target is not a regular file")
	ErrSeekUnavailable            = errors.New("assets: underlying fs.File does not support seeking beyond buffer limit")
	ErrEnumerationUnsupported     = errors.New("assets: source fs.FS does not support directory enumeration")
	ErrSourceCollision            = errors.New("assets: ambiguous duplicate asset across sources")
	ErrManifestRequired           = errors.New("assets: valid manifest is required in production mode")
	ErrUnsupportedManifestSchema  = errors.New("assets: unsupported or missing manifest schema_version")
	ErrInvalidManifest            = errors.New("assets: invalid or corrupted manifest")
	ErrManifestCollision          = errors.New("assets: duplicate or colliding entry in manifest")
	ErrAssetNotInManifest         = errors.New("assets: logical asset not found in manifest")
	ErrSourceMutatedDuringPrepare = errors.New("assets: source file mutated during preparation")
	ErrUnsafeOutputDir            = errors.New("assets: unsafe or overlapping output directory")
	ErrUnmanagedOutputDir         = errors.New("assets: output directory is not managed by rawgo-assets")
	ErrMissingReferencedAsset     = errors.New("assets: referenced dependency asset does not exist")
	ErrUnsupportedDynamicImport   = errors.New("assets: non-literal dynamic import rejected by policy")
	ErrReferenceCycle             = errors.New("assets: circular asset reference rejected by policy")
	ErrReleaseVerificationFailed  = errors.New("assets: release snapshot verification failed")
	ErrNoPreviousRelease          = errors.New("assets: no previous release snapshot available for rollback")
	ErrServerClosed               = errors.New("assets: server is closed")
	ErrInvalidOrigin              = errors.New("assets: invalid or untrusted asset origin")
	ErrInvalidAttribute           = errors.New("assets: invalid or unsafe HTML attribute")
	ErrInputTooLarge              = errors.New("assets: input exceeds configured size limit")
)

// OperatingMode controls development vs production resolution and caching behavior.
type OperatingMode string

const (
	ModeProduction  OperatingMode = "production"
	ModeDevelopment OperatingMode = "development"
)

// CollisionPolicy determines how duplicate assets across multiple sources are handled.
type CollisionPolicy int

const (
	// CollisionReject rejects ambiguous duplicate assets across sources during validation/preparation.
	CollisionReject CollisionPolicy = iota
	// CollisionFirstWins resolves the asset from the highest-precedence source that contains it.
	CollisionFirstWins
)

// MissingReferencePolicy governs how missing relative targets in CSS/ESM are handled during Prepare.
type MissingReferencePolicy int

const (
	// MissingReferenceReject fails Prepare before publishing if any referenced relative asset is missing.
	MissingReferenceReject MissingReferencePolicy = iota
	// MissingReferenceLeaveIntact leaves the unresolvable reference untouched and records a warning.
	MissingReferenceLeaveIntact
)

// DynamicImportPolicy governs non-literal dynamic import(...) expressions in JavaScript modules.
type DynamicImportPolicy int

const (
	// DynamicImportLeaveIntact preserves non-literal dynamic import expressions and records a warning.
	DynamicImportLeaveIntact DynamicImportPolicy = iota
	// DynamicImportReject fails Prepare when a non-literal dynamic import(...) expression is encountered.
	DynamicImportReject
)

// CyclePolicy governs cyclic references between ES modules or CSS stylesheets.
type CyclePolicy int

const (
	// CycleDeterministicHash resolves cycles deterministically using strongly-connected-component hashing.
	CycleDeterministicHash CyclePolicy = iota
	// CycleReject fails Prepare if a cycle is detected in the asset reference graph.
	CycleReject
)

// SRIAlgorithm selects the W3C Subresource Integrity hash algorithm(s) recorded in manifests.
type SRIAlgorithm string

const (
	SRISHA256       SRIAlgorithm = "sha256"
	SRISHA384       SRIAlgorithm = "sha384"
	SRISHA256And384 SRIAlgorithm = "sha256+sha384"
)

// ReferenceError reports a broken, cyclic, or unsupported reference discovered in a source asset.
type ReferenceError struct {
	SourcePath string
	TargetSpec string
	Reason     string
	Err        error
}

func (e *ReferenceError) Error() string {
	if e.TargetSpec != "" {
		return fmt.Sprintf("assets: reference error in %q -> %q: %s (%v)", e.SourcePath, e.TargetSpec, e.Reason, e.Err)
	}
	return fmt.Sprintf("assets: reference error in %q: %s (%v)", e.SourcePath, e.Reason, e.Err)
}

func (e *ReferenceError) Unwrap() error {
	return e.Err
}

// ReferenceWarning describes a non-fatal diagnostic emitted during reference analysis.
type ReferenceWarning struct {
	SourcePath string `json:"source_path"`
	Specifier  string `json:"specifier"`
	Kind       string `json:"kind"`
	Message    string `json:"message"`
}

// EncodedRepresentation describes a precompressed sidecar representation (e.g. gzip or deflate)
// of a finalized asset. Its ETag and Size apply strictly to the encoded bytes.
type EncodedRepresentation struct {
	Encoding    string `json:"encoding"`
	SidecarPath string `json:"sidecar_path"`
	Size        int64  `json:"size"`
	ContentHash string `json:"content_hash"`
	ETag        string `json:"etag"`
}

// ManifestAsset describes a single prepared logical asset and its immutable fingerprinted artifact.
type ManifestAsset struct {
	LogicalPath       string                           `json:"logical_path"`
	FingerprintedPath string                           `json:"fingerprinted_path"`
	ContentType       string                           `json:"content_type"`
	Size              int64                            `json:"size"`
	ContentHash       string                           `json:"content_hash"`
	Integrity         string                           `json:"integrity"`
	ETag              string                           `json:"etag"`
	Dependencies      []string                         `json:"dependencies,omitempty"`
	Encodings         map[string]EncodedRepresentation `json:"encodings,omitempty"`
}

// Manifest is the reproducible, versioned mapping from logical asset names to deployable artifacts.
type Manifest struct {
	SchemaVersion string                   `json:"schema_version"`
	ReleaseID     string                   `json:"release_id"`
	URLPrefix     string                   `json:"url_prefix"`
	ContentHash   string                   `json:"content_hash"`
	Assets        map[string]ManifestAsset `json:"assets"`

	// Reverse index populated on Validate/Load for O(1) lookup by fingerprinted path.
	byFingerprinted map[string]string
}

// PrepareConfig configures the reproducible Go-native asset preparation pipeline.
type PrepareConfig struct {
	// Source may be constructed via NewDirSource or NewFSSource. If nil, SourceDir is used.
	Source *Source
	// SourceDir is the local directory containing raw source assets (used when Source is nil).
	SourceDir string
	// ExtraSources are optional additional sources merged according to CollisionPolicy.
	ExtraSources []*Source
	// OutputDir is the destination directory where fingerprinted assets, sidecars, and manifests are staged.
	// If empty, Prepare runs in memory and returns the Manifest and prepared file map in PrepareResult.
	OutputDir string
	// URLPrefix is the public URL path prefix (default "/assets").
	URLPrefix string
	// FingerprintHexLen is the number of hex characters from the SHA-256 digest used in filenames (12..64, default 16).
	FingerprintHexLen int
	// SRIAlgorithm selects sha256 (default), sha384, or sha256+sha384.
	SRIAlgorithm SRIAlgorithm
	// EnableGzip precompresses compressible assets deterministically using gzip BestCompression.
	EnableGzip bool
	// EnableDeflate precompresses compressible assets deterministically using raw deflate BestCompression.
	EnableDeflate bool
	// MinCompressBytes is the minimum byte size to consider for precompression (default 256).
	MinCompressBytes int64
	// AlsoWriteLogicalCopies writes un-fingerprinted copies alongside fingerprinted files when true.
	AlsoWriteLogicalCopies bool
	// CollisionPolicy controls duplicate logical names across multiple sources (default CollisionReject).
	CollisionPolicy CollisionPolicy
	// MissingReferencePolicy controls missing relative targets in JS/CSS (default MissingReferenceReject).
	MissingReferencePolicy MissingReferencePolicy
	// DynamicImportPolicy controls non-literal dynamic import(...) expressions (default DynamicImportLeaveIntact).
	DynamicImportPolicy DynamicImportPolicy
	// CyclePolicy controls circular references in JS/CSS (default CycleDeterministicHash).
	CyclePolicy CyclePolicy
	// CustomMIMETypes overrides or extends the built-in deterministic extension-to-Content-Type table.
	CustomMIMETypes map[string]string
	// MaxFileBytes bounds individual asset size transformed in memory (default 16 MiB).
	MaxFileBytes int64
	// MaxFiles bounds the total number of source files processed (default 50,000).
	MaxFiles int
	// Observer receives optional preparation telemetry events.
	Observer func(ctx context.Context, ev PrepareEvent)
}

// PreparedFile holds an in-memory artifact generated by Prepare.
type PreparedFile struct {
	RelativePath string
	Content      []byte
	ContentType  string
	ETag         string
	IsSidecar    bool
}

// PrepareResult contains the reproducible manifest, generated artifacts, and any warnings.
type PrepareResult struct {
	Manifest     *Manifest
	ManifestJSON []byte
	ManifestPath string
	ArchivePath  string
	Files        map[string]PreparedFile
	Warnings     []ReferenceWarning
	TotalSource  int
	TotalWritten int
	TotalBytes   int64
}

// PruneOptions configures retention-based cleanup of historical releases in a managed OutputDir.
type PruneOptions struct {
	OutputDir        string
	KeepReleases     int
	RetentionWindow  time.Duration
	PinnedReleaseIDs []string
	Now              func() time.Time
}

// PruneResult reports which historical releases and orphaned asset files were removed or retained.
type PruneResult struct {
	ActiveReleaseID   string
	RetainedReleases  []string
	RemovedReleases   []string
	RemovedAssetFiles []string
	ReclaimedBytes    int64
}

// CrossOriginPolicy configures explicit CORS, CORP, and Timing-Allow-Origin headers.
type CrossOriginPolicy struct {
	// AllowedOrigins lists exact origins (e.g. "https://app.example.com") allowed for cross-origin asset fetches.
	// Wildcard "*" is only emitted if AllowWildcardOrigin is explicitly set to true.
	AllowedOrigins      []string
	AllowWildcardOrigin bool
	// FontsAndModulesOnly restricts CORS headers to font (.woff2, .woff, .ttf, .otf) and ES module (.js, .mjs) assets.
	FontsAndModulesOnly bool
	// ResourcePolicy sets Cross-Origin-Resource-Policy ("same-origin", "same-site", or "cross-origin").
	ResourcePolicy string
	// TimingAllowOrigin sets Timing-Allow-Origin when non-empty.
	TimingAllowOrigin string
}

// ServerConfig configures an HTTP asset Server.
type ServerConfig struct {
	// URLPrefix is the mount path prefix (e.g. "/assets" or "/subpath/assets"). Defaults to "/assets".
	URLPrefix string
	// AllowStrippedPrefix allows requests whose URLPrefix was already stripped by http.StripPrefix.
	AllowStrippedPrefix bool
	// Mode selects ModeProduction (default) or ModeDevelopment.
	Mode OperatingMode
	// Sources provides the ordered list of asset sources. At least one Source is required.
	Sources []*Source
	// PinnedSources lists dynamic/virtual sources (such as DynamicSource) that remain prepended
	// across ActivateSnapshot swaps so runtime theme/virtual assets are never detached.
	PinnedSources []*Source
	// CollisionPolicy governs duplicate logical assets across multiple sources (default CollisionReject).
	CollisionPolicy CollisionPolicy
	// Manifest provides the active release manifest. Required when RequireManifest is true.
	Manifest *Manifest
	// RequireManifest enforces that a valid Manifest is present in ModeProduction and only manifest-listed
	// assets are served unless AllowUnlistedAssets is true.
	RequireManifest bool
	// AllowLogicalURLs allows requests to logical (un-fingerprinted) asset paths alongside fingerprinted paths.
	// Fingerprinted paths receive immutable caching; logical paths receive bounded revalidation caching.
	AllowLogicalURLs bool
	// AllowUnlistedAssets allows serving files present in Sources even when a Manifest is loaded.
	AllowUnlistedAssets bool
	// AllowedUnlistedPrefixes permits specific logical path prefixes (such as "_themes/" or "theme.css")
	// to resolve from Sources in ModeProduction even when RequireManifest is true and AllowUnlistedAssets is false.
	AllowedUnlistedPrefixes []string
	// ImmutableCacheControl overrides the default "public, max-age=31536000, immutable" for fingerprinted URLs.
	ImmutableCacheControl string
	// MutableCacheControl overrides the default "public, max-age=300, must-revalidate" for logical/mutable URLs.
	MutableCacheControl string
	// DevelopmentCacheControl overrides the default "no-cache, max-age=0, must-revalidate" in ModeDevelopment.
	DevelopmentCacheControl string
	// ProtectedAssets marks all served assets as authorization-sensitive ("private, no-cache, must-revalidate").
	ProtectedAssets bool
	// DisablePrivateOnAuthHeader disables the automatic switch from public/immutable to private caching when
	// the request contains an Authorization header. By default (false), requests with Authorization are never
	// marked public or immutable.
	DisablePrivateOnAuthHeader bool
	// EnablePrecompressed enables serving precompressed .gz and .zz/.deflate sidecars negotiated via Accept-Encoding.
	EnablePrecompressed bool
	// EnableRuntimeCompression enables bounded on-the-fly gzip/deflate compression for compressible identity assets
	// when no precompressed sidecar exists.
	EnableRuntimeCompression bool
	// MaxRuntimeCompressionBytes bounds the maximum asset size eligible for runtime compression (default 2 MiB).
	MaxRuntimeCompressionBytes int64
	// MaxConcurrentCompressions bounds concurrent runtime compression workers (default 16).
	MaxConcurrentCompressions int
	// AllowSourceMaps allows serving .map files (blocked by default in ModeProduction).
	AllowSourceMaps bool
	// AllowHiddenFiles allows serving dotfiles (blocked by default).
	AllowHiddenFiles bool
	// HardenSVG sets a restrictive sandbox Content-Security-Policy on image/svg+xml responses (default true unless DisableSVGHCSP is set).
	DisableSVGCSP bool
	// IndexFile serves an explicit index file for directory requests only when non-empty. Directory listing is never enabled.
	IndexFile string
	// CustomMIMETypes overrides or adds file extension to Content-Type mappings.
	CustomMIMETypes map[string]string
	// CrossOrigin configures explicit CORS and Cross-Origin-Resource-Policy headers.
	CrossOrigin CrossOriginPolicy
	// NotFoundHandler is invoked on 404 Not Found when non-nil; must NOT return 200 OK text/html for missing assets.
	NotFoundHandler http.Handler
	// MaxMetadataCacheEntries bounds the in-memory ETag/stat LRU cache for non-manifest files (default 1024).
	MaxMetadataCacheEntries int
	// MaxNonSeekableBufferBytes bounds in-memory buffering for custom fs.FS files that do not implement io.Seeker (default 4 MiB).
	MaxNonSeekableBufferBytes int64
	// MaxRangeParts bounds the number of byte ranges accepted in a single Range header (default 8).
	MaxRangeParts int
	// MaxRetainedSnapshots bounds the number of historical in-memory ReleaseSnapshots kept for instant Rollback() (default 5).
	MaxRetainedSnapshots int
	// Observer receives structured telemetry for each served asset request.
	Observer ObserverFunc
}

// ResolverConfig configures URL resolution and HTML template helpers.
type ResolverConfig struct {
	Mode        OperatingMode
	URLPrefix   string
	BasePath    string
	AssetOrigin string
	Manifest    *Manifest
	Source      *Source
	// AllowDevFallbackInProd is false by default; in ModeProduction a missing manifest or missing entry returns an error.
	AllowDevFallbackInProd bool
}

// RequestEvent carries bounded, low-cardinality telemetry for an HTTP asset request.
type RequestEvent struct {
	Method          string
	Status          int
	Encoding        string
	ContentType     string
	BytesServed     int64
	IsFingerprinted bool
	IsRange         bool
	IsConditional   bool
	ReleaseID       string
	Duration        time.Duration
	Err             error
}

// PrepareEvent carries telemetry for a preparation run.
type PrepareEvent struct {
	ReleaseID   string
	TotalAssets int
	TotalBytes  int64
	Warnings    int
	Duration    time.Duration
	Err         error
}

// ObserverFunc receives request telemetry events without requiring a logger or metrics primitive.
type ObserverFunc func(ctx context.Context, event RequestEvent)

// Stats reports cumulative atomic server counters and bounded cache metrics.
type Stats struct {
	RequestsTotal          int64
	Hits200                int64
	Hits206                int64
	Hits304                int64
	PreconditionFailed412  int64
	RangeUnsatisfiable416  int64
	NotFound404            int64
	MethodNotAllowed405    int64
	NotAcceptable406       int64
	Forbidden403           int64
	BytesServed            int64
	IdentityResponses      int64
	GzipResponses          int64
	DeflateResponses       int64
	RuntimeCompressed      int64
	SnapshotActivations    int64
	RollbacksTotal         int64
	MetadataCacheEntries   int
	MetadataCacheHits      int64
	MetadataCacheMisses    int64
	MetadataCacheEvictions int64
	ActiveReleaseID        string
}

var builtinMIMETypes = map[string]string{
	".js":          "text/javascript; charset=utf-8",
	".mjs":         "text/javascript; charset=utf-8",
	".cjs":         "text/javascript; charset=utf-8",
	".css":         "text/css; charset=utf-8",
	".html":        "text/html; charset=utf-8",
	".htm":         "text/html; charset=utf-8",
	".json":        "application/json; charset=utf-8",
	".map":         "application/json; charset=utf-8",
	".webmanifest": "application/manifest+json; charset=utf-8",
	".svg":         "image/svg+xml",
	".png":         "image/png",
	".jpg":         "image/jpeg",
	".jpeg":        "image/jpeg",
	".gif":         "image/gif",
	".webp":        "image/webp",
	".avif":        "image/avif",
	".ico":         "image/x-icon",
	".bmp":         "image/bmp",
	".woff2":       "font/woff2",
	".woff":        "font/woff",
	".ttf":         "font/ttf",
	".otf":         "font/otf",
	".eot":         "application/vnd.ms-fontobject",
	".wasm":        "application/wasm",
	".xml":         "application/xml; charset=utf-8",
	".txt":         "text/plain; charset=utf-8",
	".csv":         "text/csv; charset=utf-8",
	".pdf":         "application/pdf",
	".mp4":         "video/mp4",
	".webm":        "video/webm",
	".ogg":         "audio/ogg",
	".mp3":         "audio/mpeg",
	".wav":         "audio/wav",
	".aac":         "audio/aac",
}

// ResolveContentType returns a deterministic MIME Content-Type for the given filename or path.
func ResolveContentType(name string, custom map[string]string) string {
	ext := strings.ToLower(path.Ext(name))
	if ext == "" {
		return "application/octet-stream"
	}
	if len(custom) > 0 {
		if ct, ok := custom[ext]; ok && strings.TrimSpace(ct) != "" {
			return sanitizeHeaderValue(ct)
		}
		if ct, ok := custom[strings.TrimPrefix(ext, ".")]; ok && strings.TrimSpace(ct) != "" {
			return sanitizeHeaderValue(ct)
		}
	}
	if ct, ok := builtinMIMETypes[ext]; ok {
		return ct
	}
	if ct := mime.TypeByExtension(ext); ct != "" {
		return sanitizeHeaderValue(ct)
	}
	return "application/octet-stream"
}

// IsCompressibleContentType reports whether a file extension and content type benefit from
// deflate/gzip compression (skipping already-compressed images, fonts, video, audio, and archives).
func IsCompressibleContentType(name, contentType string) bool {
	ext := strings.ToLower(path.Ext(name))
	switch ext {
	case ".gz", ".zz", ".deflate", ".br", ".zst", ".zip", ".tgz", ".bz2", ".xz",
		".png", ".jpg", ".jpeg", ".gif", ".webp", ".avif",
		".woff2", ".woff", ".mp4", ".webm", ".mp3", ".ogg", ".aac", ".pdf":
		return false
	}
	ct := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	if strings.HasPrefix(ct, "text/") {
		return true
	}
	switch ct {
	case "application/javascript", "application/x-javascript",
		"application/json", "application/manifest+json",
		"application/xml", "image/svg+xml", "application/wasm",
		"font/ttf", "font/otf", "application/vnd.ms-fontobject":
		return true
	}
	return false
}

func sanitizeHeaderValue(v string) string {
	if strings.IndexByte(v, '\r') < 0 && strings.IndexByte(v, '\n') < 0 && strings.IndexByte(v, 0) < 0 {
		return v
	}
	var b strings.Builder
	b.Grow(len(v))
	for i := 0; i < len(v); i++ {
		if v[i] != '\r' && v[i] != '\n' && v[i] != 0 {
			b.WriteByte(v[i])
		}
	}
	return b.String()
}

type cachedFileMeta struct {
	key         string
	size        int64
	modTimeNano int64
	etag        string
	contentType string
}

type metadataCache struct {
	mu        sync.Mutex
	max       int
	ll        *list.List
	items     map[string]*list.Element
	hits      int64
	misses    int64
	evictions int64
}

func newMetadataCache(maxEntries int) *metadataCache {
	if maxEntries <= 0 {
		maxEntries = DefaultMaxMetadataCacheEntries
	}
	return &metadataCache{
		max:   maxEntries,
		ll:    list.New(),
		items: make(map[string]*list.Element, 64),
	}
}

func (c *metadataCache) get(key string, size int64, modTime fs.FileInfo) (cachedFileMeta, bool) {
	var modNano int64
	if modTime != nil && !modTime.ModTime().IsZero() {
		modNano = modTime.ModTime().UTC().UnixNano()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		entry := el.Value.(cachedFileMeta)
		if entry.size == size && entry.modTimeNano == modNano {
			c.ll.MoveToFront(el)
			c.hits++
			return entry, true
		}
		c.ll.Remove(el)
		delete(c.items, key)
	}
	c.misses++
	return cachedFileMeta{}, false
}

func (c *metadataCache) put(meta cachedFileMeta) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[meta.key]; ok {
		c.ll.MoveToFront(el)
		el.Value = meta
		return
	}
	el := c.ll.PushFront(meta)
	c.items[meta.key] = el
	for c.ll.Len() > c.max {
		back := c.ll.Back()
		if back == nil {
			break
		}
		old := back.Value.(cachedFileMeta)
		delete(c.items, old.key)
		c.ll.Remove(back)
		c.evictions++
	}
}

func (c *metadataCache) stats() (entries int, hits, misses, evictions int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ll.Len(), c.hits, c.misses, c.evictions
}
