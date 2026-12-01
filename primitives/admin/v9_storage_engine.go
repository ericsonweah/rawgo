// Package admin — V9 Enterprise Storage Offload, Virtual Folders/Versioning & Document Library engine.
//
// Provenance & isolation note (AGENTS.md Independent Primitive Architecture):
// primitives/admin implements its storage drivers natively with the Go standard library only
// (crypto/aes, crypto/cipher, crypto/hkdf, crypto/hmac, crypto/sha256, net/http, archive/zip, ...).
// It does NOT import primitives/storage or any other sibling RawGo module. Consuming applications
// (for example RawGo MVC's admin pack) can plug their own storage stack in through the StorageBridge
// interface; the native drivers below keep the primitive fully usable standalone.
//
// Supported native drivers: local (root-contained atomic files under Config.DataDir, or process
// memory when no DataDir is configured), memory, cas (SHA-256 content-addressed, deduplicating),
// and s3 (AWS Signature Version 4, path-style and virtual-hosted style, presigned GET/PUT).
// Drivers "webdav" and "bridge" are delegated to the configured StorageBridge.
//
// Consistency & delivery guarantees (stated explicitly):
//   - Object writes are synchronous. A put returns only after the primary driver acknowledged it.
//   - dual_write: the replica write must also succeed, otherwise the primary write is rolled back
//     (best effort) and an error is returned.
//   - replicated_failover: the replica write is best effort; reads fall back to the replica when the
//     primary read fails.
//   - tiered_offload: the primary (usually remote) driver is authoritative; a bounded in-process LRU
//     hot cache serves repeated reads. The cache is not persisted and is safe to evict at any time.
//   - Quotas are enforced against RawGo's own persisted object index (logical bytes and object
//     counts). Objects written to a bucket by other systems are not counted.
//   - Encryption: AES-256-GCM envelope encryption with a random per-object data key wrapped by a
//     key-encryption key derived through HKDF-SHA256; the normalized storage key is bound as AEAD
//     additional data, so ciphertexts cannot be swapped between keys undetected.
package admin

import (
	"bytes"
	"container/list"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// StorageDriverKind names a storage backend implementation.
type StorageDriverKind string

const (
	StorageDriverLocal  StorageDriverKind = "local"
	StorageDriverMemory StorageDriverKind = "memory"
	StorageDriverS3     StorageDriverKind = "s3"
	StorageDriverCAS    StorageDriverKind = "cas"
	StorageDriverWebDAV StorageDriverKind = "webdav"
	StorageDriverBridge StorageDriverKind = "bridge"
)

// StorageTopologyMode describes how a profile fans out writes and serves reads.
type StorageTopologyMode string

const (
	StorageTopologyLocal              StorageTopologyMode = "local"
	StorageTopologyDualWrite          StorageTopologyMode = "dual_write"
	StorageTopologyTieredOffload      StorageTopologyMode = "tiered_offload"
	StorageTopologyReplicatedFailover StorageTopologyMode = "replicated_failover"
)

// BuiltinStorageProfileID identifies the implicit built-in local profile used when no default profile is configured.
const BuiltinStorageProfileID = "builtin-local"

const (
	v9EnvelopeMagic        = "RGE1"
	v9DefaultHotCacheBytes = 32 << 20
	v9MaxHotCacheBytes     = 1 << 30
	v9MaxObjectBytes       = 512 << 20
	v9MaxDownloadLogs      = 5000
	v9MaxPendingUploads    = 128
	v9PresignedUploadTTL   = 15 * time.Minute
	// LargeMediaThresholdBytes is the size at which the "large" smart folder includes a media item.
	LargeMediaThresholdBytes = 1 << 20
)

var (
	ErrStorageQuotaExceeded = errors.New("admin: storage quota exceeded")
	ErrStorageIntegrity     = errors.New("admin: storage object integrity verification failed")
	ErrStorageUnavailable   = errors.New("admin: storage driver unavailable")
	ErrInvalidStorageKey    = errors.New("admin: invalid storage object key")
	ErrSignedLinkInvalid    = errors.New("admin: signed download link invalid, expired, or exhausted")
	ErrDownloadDenied       = errors.New("admin: download not permitted")
)

// StorageObjectInfo describes a stored object as reported by a driver or the V9 pipeline.
type StorageObjectInfo struct {
	Key         string            `json:"key"`
	SizeBytes   int64             `json:"size_bytes"`
	SHA256      string            `json:"sha256,omitempty"`
	ContentType string            `json:"content_type,omitempty"`
	ETag        string            `json:"etag,omitempty"`
	Encrypted   bool              `json:"encrypted,omitempty"`
	Metadata    map[string]string `json:"metadata,omitempty"`
	UpdatedAt   time.Time         `json:"updated_at"`
}

// StorageBridge lets consuming applications plug an external storage stack (for example RawGo MVC's
// rawgo-fs mount manager, a KMS-backed vault, or a WebDAV drive) into the Admin panel.
// Keys passed to a bridge are logical keys already normalized by NormalizeStorageKey; the bridge is
// responsible for applying profile.PathPrefix (if it wants one). Payloads passed to PutObject may be
// AES-256-GCM envelopes when profile.Encrypted is true; bridges must store bytes verbatim.
type StorageBridge interface {
	PutObject(ctx context.Context, profile StorageProfile, key string, r io.Reader, size int64, contentType string, meta map[string]string) (StorageObjectInfo, error)
	OpenObject(ctx context.Context, profile StorageProfile, key string) (io.ReadCloser, StorageObjectInfo, error)
	DeleteObject(ctx context.Context, profile StorageProfile, key string) error
	PresignPut(ctx context.Context, profile StorageProfile, key, contentType string, expires time.Duration) (string, map[string]string, error)
	PresignGet(ctx context.Context, profile StorageProfile, key string, expires time.Duration) (string, error)
	VerifyProfile(ctx context.Context, profile StorageProfile) error
}

// StorageProfile configures one storage destination (disk, bucket, bridge mount) and its topology.
type StorageProfile struct {
	ID                   string              `json:"id"`
	TenantID             string              `json:"tenant_id,omitempty"`
	Name                 string              `json:"name"`
	Driver               StorageDriverKind   `json:"driver"`
	Topology             StorageTopologyMode `json:"topology"`
	Endpoint             string              `json:"endpoint,omitempty"`
	Region               string              `json:"region,omitempty"`
	Bucket               string              `json:"bucket,omitempty"`
	AccessKey            string              `json:"access_key,omitempty"`
	SecretKey            string              `json:"secret_key,omitempty"`
	UseVirtualHost       bool                `json:"use_virtual_host,omitempty"`
	PathPrefix           string              `json:"path_prefix,omitempty"`
	CDNBaseURL           string              `json:"cdn_base_url,omitempty"`
	CacheControl         string              `json:"cache_control,omitempty"`
	ReplicaProfileID     string              `json:"replica_profile_id,omitempty"`
	Encrypted            bool                `json:"encrypted,omitempty"`
	EncryptionKeyHex     string              `json:"encryption_key_hex,omitempty"`
	KeyID                string              `json:"key_id,omitempty"`
	MaxBytesQuota        int64               `json:"max_bytes_quota,omitempty"`
	MaxFilesQuota        int                 `json:"max_files_quota,omitempty"`
	RemoveLocalOnOffload bool                `json:"remove_local_on_offload,omitempty"`
	HotCacheMaxBytes     int64               `json:"hot_cache_max_bytes,omitempty"`
	IsDefault            bool                `json:"is_default,omitempty"`
	LastVerifiedAt       time.Time           `json:"last_verified_at,omitempty"`
	LastVerifyStatus     string              `json:"last_verify_status,omitempty"`
	CreatedAt            time.Time           `json:"created_at,omitempty"`
	UpdatedAt            time.Time           `json:"updated_at,omitempty"`
}

// Redacted returns a copy safe to render or serialize to clients (credentials and key material removed).
func (sp StorageProfile) Redacted() StorageProfile {
	sp.SecretKey = ""
	sp.EncryptionKeyHex = ""
	return sp
}

// IsRemote reports whether objects on this profile live outside the local host (offloaded).
func (sp StorageProfile) IsRemote() bool {
	switch sp.Driver {
	case StorageDriverS3, StorageDriverWebDAV, StorageDriverBridge:
		return true
	}
	return false
}

// StorageProbeResult reports a live connectivity/integrity probe against a profile.
type StorageProbeResult struct {
	ProfileID      string    `json:"profile_id"`
	OK             bool      `json:"ok"`
	LatencyMs      int64     `json:"latency_ms"`
	VerifiedSHA256 string    `json:"verified_sha256,omitempty"`
	Message        string    `json:"message"`
	CheckedAt      time.Time `json:"checked_at"`
}

// StorageRoutingRule routes new uploads/replacements to a target profile. Lower Priority values are evaluated first; first match wins.
type StorageRoutingRule struct {
	ID              string    `json:"id"`
	TenantID        string    `json:"tenant_id,omitempty"`
	Name            string    `json:"name"`
	Priority        int       `json:"priority"`
	MIMEGroup       string    `json:"mime_group,omitempty"` // "" | image | video | audio | document | archive
	MinSizeBytes    int64     `json:"min_size_bytes,omitempty"`
	Visibility      string    `json:"visibility,omitempty"`
	ContentType     string    `json:"content_type,omitempty"` // exact ("application/pdf") or wildcard ("image/*")
	FolderID        string    `json:"folder_id,omitempty"`    // matches the folder and its descendants
	TargetProfileID string    `json:"target_profile_id"`
	ForceEncrypted  bool      `json:"force_encrypted,omitempty"`
	CreatedAt       time.Time `json:"created_at,omitempty"`
	UpdatedAt       time.Time `json:"updated_at,omitempty"`
}

// StorageRouteInput describes an object being routed.
type StorageRouteInput struct {
	MIMEType   string `json:"mime_type"`
	SizeBytes  int64  `json:"size_bytes"`
	Visibility string `json:"visibility,omitempty"`
	FolderID   string `json:"folder_id,omitempty"`
}

// StorageRouteDecision is the outcome of EvaluateStorageRoute.
type StorageRouteDecision struct {
	Profile        StorageProfile `json:"profile"`
	Matched        bool           `json:"matched"`
	RuleID         string         `json:"rule_id,omitempty"`
	RuleName       string         `json:"rule_name,omitempty"`
	ForceEncrypted bool           `json:"force_encrypted,omitempty"`
}

// StorageMaintenanceRequest describes a maintenance job.
type StorageMaintenanceRequest struct {
	Action          string   `json:"action"` // offload | recall_to_local | migrate_profile | scrub_sha256 | evict_hot_cache
	SourceProfileID string   `json:"source_profile_id,omitempty"`
	TargetProfileID string   `json:"target_profile_id,omitempty"`
	MediaIDs        []string `json:"media_ids,omitempty"`
	Concurrency     int      `json:"concurrency,omitempty"`
}

// StorageMaintenanceReport summarizes a completed maintenance job.
type StorageMaintenanceReport struct {
	Action           string    `json:"action"`
	Processed        int       `json:"processed"`
	Succeeded        int       `json:"succeeded"`
	Failed           int       `json:"failed"`
	BytesTransferred int64     `json:"bytes_transferred"`
	CorruptedIDs     []string  `json:"corrupted_ids"`
	Errors           []string  `json:"errors,omitempty"`
	StartedAt        time.Time `json:"started_at"`
	CompletedAt      time.Time `json:"completed_at"`
}

// StorageObjectRecord is RawGo's persisted index entry for an object written through the V9 pipeline.
type StorageObjectRecord struct {
	ProfileID    string    `json:"profile_id"`
	TenantID     string    `json:"tenant_id,omitempty"`
	Key          string    `json:"key"`
	SizeBytes    int64     `json:"size_bytes"`
	StoredBytes  int64     `json:"stored_bytes"`
	SHA256       string    `json:"sha256"`
	ContentType  string    `json:"content_type,omitempty"`
	ETag         string    `json:"etag,omitempty"`
	Encrypted    bool      `json:"encrypted,omitempty"`
	Deduplicated bool      `json:"deduplicated,omitempty"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// StorageProfileUsage reports usage of one profile.
type StorageProfileUsage struct {
	ProfileID       string              `json:"profile_id"`
	Name            string              `json:"name"`
	Driver          StorageDriverKind   `json:"driver"`
	Topology        StorageTopologyMode `json:"topology"`
	Objects         int                 `json:"objects"`
	Bytes           int64               `json:"bytes"`
	MaxBytesQuota   int64               `json:"max_bytes_quota,omitempty"`
	MaxFilesQuota   int                 `json:"max_files_quota,omitempty"`
	PercentBytes    float64             `json:"percent_bytes"`
	PercentFiles    float64             `json:"percent_files"`
	HotCacheBytes   int64               `json:"hot_cache_bytes,omitempty"`
	HotCacheEntries int                 `json:"hot_cache_entries,omitempty"`
	HotCacheHits    uint64              `json:"hot_cache_hits,omitempty"`
	HotCacheMisses  uint64              `json:"hot_cache_misses,omitempty"`
}

// StorageUsageSummary aggregates storage usage for a tenant.
type StorageUsageSummary struct {
	TenantID          string                `json:"tenant_id,omitempty"`
	Profiles          []StorageProfileUsage `json:"profiles"`
	TotalObjects      int                   `json:"total_objects"`
	TotalBytes        int64                 `json:"total_bytes"`
	MediaCount        int                   `json:"media_count"`
	OffloadedMedia    int                   `json:"offloaded_media"`
	EncryptedMedia    int                   `json:"encrypted_media"`
	DeduplicatedMedia int                   `json:"deduplicated_media"`
	VersionedMedia    int                   `json:"versioned_media"`
	FolderCount       int                   `json:"folder_count"`
	LibraryCount      int                   `json:"library_count"`
	GeneratedAt       time.Time             `json:"generated_at"`
}

// MediaExtendedMeta is the persisted V9 overlay for a MediaItem, keyed by media ID in CMSState.MediaMeta.
// Keeping V9 fields in an overlay lets custom MediaStore implementations preserve them unchanged.
type MediaExtendedMeta struct {
	MediaID          string            `json:"media_id"`
	TenantID         string            `json:"tenant_id,omitempty"`
	FolderID         string            `json:"folder_id,omitempty"`
	StorageProfileID string            `json:"storage_profile_id,omitempty"`
	StorageKey       string            `json:"storage_key,omitempty"`
	Visibility       string            `json:"visibility,omitempty"`
	Offloaded        bool              `json:"offloaded,omitempty"`
	Encrypted        bool              `json:"encrypted,omitempty"`
	Deduplicated     bool              `json:"deduplicated,omitempty"`
	Version          int               `json:"version,omitempty"`
	FocalX           float64           `json:"focal_x,omitempty"`
	FocalY           float64           `json:"focal_y,omitempty"`
	HasFocal         bool              `json:"has_focal,omitempty"`
	PerceptualHash   string            `json:"perceptual_hash,omitempty"`
	Variants         map[string]string `json:"variants,omitempty"`
	Tags             []string          `json:"tags,omitempty"`
	DownloadCount    int64             `json:"download_count,omitempty"`
	Filename         string            `json:"filename,omitempty"`
	MIMEType         string            `json:"mime_type,omitempty"`
	SizeBytes        int64             `json:"size_bytes,omitempty"`
	SHA256           string            `json:"sha256,omitempty"`
	Width            int               `json:"width,omitempty"`
	Height           int               `json:"height,omitempty"`
	CustomFields     Record            `json:"custom_fields,omitempty"`
	TermIDs          []string          `json:"term_ids,omitempty"`
	UpdatedAt        time.Time         `json:"updated_at"`
}

// MediaFolder is a virtual (metadata-only) folder in the Media Library. SmartFilter folders are dynamic views.
type MediaFolder struct {
	ID          string    `json:"id"`
	TenantID    string    `json:"tenant_id,omitempty"`
	ParentID    string    `json:"parent_id,omitempty"`
	Name        string    `json:"name"`
	Slug        string    `json:"slug"`
	Color       string    `json:"color,omitempty"`
	Description string    `json:"description,omitempty"`
	SmartFilter string    `json:"smart_filter,omitempty"` // "" | unattached | offloaded | encrypted | large | deduplicated
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// MediaVersion is an immutable file revision of a MediaItem. Restores append a new version referencing older bytes.
type MediaVersion struct {
	Version          int       `json:"version"`
	MediaID          string    `json:"media_id"`
	Filename         string    `json:"filename"`
	MIMEType         string    `json:"mime_type"`
	SizeBytes        int64     `json:"size_bytes"`
	SHA256           string    `json:"sha256"`
	Width            int       `json:"width,omitempty"`
	Height           int       `json:"height,omitempty"`
	StorageProfileID string    `json:"storage_profile_id,omitempty"`
	StorageKey       string    `json:"storage_key,omitempty"` // "" means the original MediaStore blob
	Encrypted        bool      `json:"encrypted,omitempty"`
	Note             string    `json:"note,omitempty"`
	UploadedBy       string    `json:"uploaded_by,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
}

// PresignedUploadRequest describes an upload a client wants to perform with a short-lived grant.
type PresignedUploadRequest struct {
	Filename         string `json:"filename"`
	ContentType      string `json:"content_type"`
	SizeBytes        int64  `json:"size_bytes"`
	FolderID         string `json:"folder_id,omitempty"`
	StorageProfileID string `json:"storage_profile_id,omitempty"`
	Visibility       string `json:"visibility,omitempty"`
}

// PresignedUploadGrant is a short-lived, single-use upload capability.
type PresignedUploadGrant struct {
	Token            string            `json:"token"`
	UploadURL        string            `json:"upload_url"`
	Method           string            `json:"method"`
	Headers          map[string]string `json:"headers,omitempty"`
	ExpiresAt        time.Time         `json:"expires_at"`
	MaxBytes         int64             `json:"max_bytes"`
	FolderID         string            `json:"folder_id,omitempty"`
	StorageProfileID string            `json:"storage_profile_id,omitempty"`
}

// MediaUploadDetails carries descriptive attachment fields for CompletePresignedUpload.
type MediaUploadDetails struct {
	Title       string `json:"title,omitempty"`
	AltText     string `json:"alt_text,omitempty"`
	Caption     string `json:"caption,omitempty"`
	Description string `json:"description,omitempty"`
}

// MediaExtendedPatch updates V9 media fields. Nil pointers leave a field unchanged.
type MediaExtendedPatch struct {
	FolderID       *string           `json:"folder_id,omitempty"`
	Visibility     *string           `json:"visibility,omitempty"`
	FocalX         *float64          `json:"focal_x,omitempty"`
	FocalY         *float64          `json:"focal_y,omitempty"`
	Tags           *[]string         `json:"tags,omitempty"`
	PerceptualHash *string           `json:"perceptual_hash,omitempty"`
	Variants       map[string]string `json:"variants,omitempty"`
}

// DocumentLibrary is a curated, optionally gated, public listing of media documents.
type DocumentLibrary struct {
	ID                string    `json:"id"`
	TenantID          string    `json:"tenant_id,omitempty"`
	Slug              string    `json:"slug"`
	Title             string    `json:"title"`
	Description       string    `json:"description,omitempty"`
	FolderID          string    `json:"folder_id,omitempty"`
	IncludeSubfolders bool      `json:"include_subfolders,omitempty"`
	Layout            string    `json:"layout"`     // table | cards
	Visibility        string    `json:"visibility"` // public | authenticated | roles | password | signed_only
	AllowedRoles      []string  `json:"allowed_roles,omitempty"`
	PasswordHash      string    `json:"password_hash,omitempty"`
	Password          string    `json:"password,omitempty"` // write-only input; never persisted
	AllowBulkZip      bool      `json:"allow_bulk_zip,omitempty"`
	ShowVersionBadge  bool      `json:"show_version_badge,omitempty"`
	ShowDownloadCount bool      `json:"show_download_count,omitempty"`
	SortBy            string    `json:"sort_by,omitempty"`
	MediaIDs          []string  `json:"media_ids,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

// Redacted returns a copy without password material.
func (d DocumentLibrary) Redacted() DocumentLibrary {
	d.PasswordHash = ""
	d.Password = ""
	return d
}

// SignedDownloadLink is an expiring, optionally count-limited HMAC download capability for one media item.
type SignedDownloadLink struct {
	ID           string    `json:"id"`
	Token        string    `json:"token"`
	TenantID     string    `json:"tenant_id,omitempty"`
	MediaID      string    `json:"media_id"`
	LibraryID    string    `json:"library_id,omitempty"`
	ExpiresAt    time.Time `json:"expires_at"`
	MaxDownloads int       `json:"max_downloads,omitempty"` // 0 = unlimited until expiry
	Downloads    int       `json:"downloads"`
	CreatedBy    string    `json:"created_by,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	URL          string    `json:"url,omitempty"`
}

// MediaDownloadLog records one counted delivery of a media file.
type MediaDownloadLog struct {
	ID           string    `json:"id"`
	TenantID     string    `json:"tenant_id,omitempty"`
	MediaID      string    `json:"media_id"`
	LibraryID    string    `json:"library_id,omitempty"`
	Version      int       `json:"version"`
	ActorID      string    `json:"actor_id,omitempty"`
	IP           string    `json:"ip,omitempty"`
	DeliveryMode string    `json:"delivery_mode"` // stream | presigned_redirect | zip
	CreatedAt    time.Time `json:"created_at"`
}

// DocumentLibraryQuery filters and sorts library items.
type DocumentLibraryQuery struct {
	Search string `json:"q,omitempty"`
	SortBy string `json:"sort,omitempty"` // title | size_bytes | created_at | download_count
	Desc   bool   `json:"desc,omitempty"`
}

// DocumentLibraryItem is one entry of a resolved library listing.
type DocumentLibraryItem struct {
	Media         MediaItem `json:"media"`
	DownloadURL   string    `json:"download_url"`
	Version       int       `json:"version"`
	DownloadCount int64     `json:"download_count"`
}

// DocumentLibraryResult is the resolved listing of a DocumentLibrary.
type DocumentLibraryResult struct {
	Library DocumentLibrary       `json:"library"`
	Items   []DocumentLibraryItem `json:"items"`
	Total   int                   `json:"total"`
	Query   DocumentLibraryQuery  `json:"query"`
}

// MediaBlobReleaser is optionally implemented by MediaStores that can drop local blob bytes while keeping metadata
// (used by offload jobs on profiles with RemoveLocalOnOffload).
type MediaBlobReleaser interface {
	ReleaseMediaBlob(ctx context.Context, tenantID, id string) error
}

// ReleaseMediaBlob drops local blob bytes for id while keeping its metadata row (implements MediaBlobReleaser).
func (m *MemoryMediaStore) ReleaseMediaBlob(_ context.Context, tenantID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	item, ok := m.items[id]
	if !ok || (tenantID != "" && item.TenantID != "" && item.TenantID != tenantID) {
		return ErrNotFound
	}
	if m.dir != "" {
		return writeFileAtomic(filepath.Join(m.dir, "blobs", id+".bin"), nil, 0o600)
	}
	m.blobs[id] = nil
	return nil
}

// ---------------------------------------------------------------------------
// Runtime state (explicitly owned by *Panel; no goroutines are started)
// ---------------------------------------------------------------------------

type v9StorageRuntime struct {
	mu         sync.Mutex
	quotaMu    sync.Mutex
	casMu      sync.Mutex
	dataDir    string
	bridge     StorageBridge
	httpClient *http.Client
	memFS      map[string]*v9MemFS
	hot        map[string]*v9HotCache
	uploads    map[string]*v9PendingUpload
	signBase   []byte
}

type v9PendingUpload struct {
	token     string
	actorID   string
	tenantID  string
	filename  string
	ctype     string
	maxBytes  int64
	folderID  string
	profileID string
	vis       string
	expiresAt time.Time
	data      []byte
	received  bool
}

func newV9StorageRuntime(dataDir string, bridge StorageBridge) *v9StorageRuntime {
	return &v9StorageRuntime{
		dataDir:    strings.TrimSpace(dataDir),
		bridge:     bridge,
		httpClient: &http.Client{Timeout: 60 * time.Second},
		memFS:      make(map[string]*v9MemFS),
		hot:        make(map[string]*v9HotCache),
		uploads:    make(map[string]*v9PendingUpload),
	}
}

func (rt *v9StorageRuntime) getBridge() StorageBridge {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.bridge
}

func (rt *v9StorageRuntime) client() *http.Client {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.httpClient
}

func (rt *v9StorageRuntime) memFor(ns string) *v9MemFS {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	m, ok := rt.memFS[ns]
	if !ok {
		m = &v9MemFS{files: make(map[string][]byte)}
		rt.memFS[ns] = m
	}
	return m
}

func (rt *v9StorageRuntime) fsFor(prof StorageProfile, kind string) v9BlobFS {
	if rt.dataDir == "" {
		return rt.memFor(kind + ":" + prof.ID)
	}
	return v9DiskFS{root: filepath.Join(rt.dataDir, "storage", v9SafeSegment(prof.ID))}
}

func (rt *v9StorageRuntime) hotCache(prof StorageProfile) *v9HotCache {
	max := prof.HotCacheMaxBytes
	if max <= 0 {
		max = v9DefaultHotCacheBytes
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	hc, ok := rt.hot[prof.ID]
	if !ok {
		hc = newV9HotCache(max)
		rt.hot[prof.ID] = hc
	} else {
		hc.resize(max)
	}
	return hc
}

func (rt *v9StorageRuntime) existingHotCache(profileID string) *v9HotCache {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.hot[profileID]
}

// SetStorageBridge installs (or clears with nil) the external StorageBridge used by "bridge"/"webdav" profiles.
func (p *Panel) SetStorageBridge(b StorageBridge) {
	if p == nil || p.v9 == nil {
		return
	}
	p.v9.mu.Lock()
	p.v9.bridge = b
	p.v9.mu.Unlock()
}

// StorageBridgeConfigured reports whether an external StorageBridge is installed.
func (p *Panel) StorageBridgeConfigured() bool {
	return p != nil && p.v9 != nil && p.v9.getBridge() != nil
}

// SetStorageHTTPClient overrides the HTTP client used by the native S3 driver (timeouts, proxies, custom dialers).
func (p *Panel) SetStorageHTTPClient(c *http.Client) {
	if p == nil || p.v9 == nil || c == nil {
		return
	}
	p.v9.mu.Lock()
	p.v9.httpClient = c
	p.v9.mu.Unlock()
}

// v9Secret derives a purpose-bound 32-byte key from the panel's stable secret material.
func (p *Panel) v9Secret(purpose string) []byte {
	p.v9.mu.Lock()
	base := p.v9.signBase
	p.v9.mu.Unlock()
	if len(base) == 0 {
		if len(p.cfg.CSRFSecret) >= 16 {
			base = slices.Clone(p.cfg.CSRFSecret)
		} else {
			p.cms.mu.Lock()
			if raw, err := hex.DecodeString(p.cms.V9SigningKey); err == nil && len(raw) >= 32 {
				base = raw
			} else {
				base = make([]byte, 32)
				_, _ = rand.Read(base)
				p.cms.V9SigningKey = hex.EncodeToString(base)
				_ = p.cms.persistLocked()
			}
			p.cms.mu.Unlock()
		}
		p.v9.mu.Lock()
		if len(p.v9.signBase) == 0 {
			p.v9.signBase = base
		} else {
			base = p.v9.signBase
		}
		p.v9.mu.Unlock()
	}
	out, err := hkdf.Key(sha256.New, base, []byte("rawgo-admin-v9"), purpose, 32)
	if err != nil {
		sum := sha256.Sum256(append(slices.Clone(base), purpose...))
		return sum[:]
	}
	return out
}

func (s *CMSState) ensureV9MapsLocked() {
	if s.StorageProfiles == nil {
		s.StorageProfiles = make(map[string]StorageProfile)
	}
	if s.StorageRoutingRules == nil {
		s.StorageRoutingRules = make(map[string]StorageRoutingRule)
	}
	if s.StorageObjects == nil {
		s.StorageObjects = make(map[string]StorageObjectRecord)
	}
	if s.MediaFolders == nil {
		s.MediaFolders = make(map[string]MediaFolder)
	}
	if s.MediaMeta == nil {
		s.MediaMeta = make(map[string]MediaExtendedMeta)
	}
	if s.MediaVersions == nil {
		s.MediaVersions = make(map[string][]MediaVersion)
	}
	if s.DocumentLibraries == nil {
		s.DocumentLibraries = make(map[string]DocumentLibrary)
	}
	if s.SignedDownloadLinks == nil {
		s.SignedDownloadLinks = make(map[string]SignedDownloadLink)
	}
}

func v9TenantVisible(objTenant, tenantID string) bool {
	return tenantID == "" || objTenant == "" || objTenant == tenantID
}

func v9SafeSegment(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), ".")
	if out == "" {
		out = "_"
	}
	if len(out) > 120 {
		out = out[:120]
	}
	return out
}

// NormalizeStorageKey cleans a logical object key (forward slashes, no empty/dot segments) and rejects traversal.
func NormalizeStorageKey(key string) (string, error) {
	k := strings.TrimSpace(strings.ReplaceAll(key, "\\", "/"))
	if k == "" || len(k) > 1024 {
		return "", ErrInvalidStorageKey
	}
	for _, r := range k {
		if r < 0x20 || r == 0x7f {
			return "", ErrInvalidStorageKey
		}
	}
	var out []string
	for _, part := range strings.Split(k, "/") {
		switch part {
		case "", ".":
			continue
		case "..":
			return "", ErrInvalidStorageKey
		}
		out = append(out, part)
	}
	if len(out) == 0 {
		return "", ErrInvalidStorageKey
	}
	return strings.Join(out, "/"), nil
}

func v9JoinPrefix(prefix, key string) string {
	pfx, err := NormalizeStorageKey(prefix)
	if err != nil || pfx == "" {
		return key
	}
	return pfx + "/" + key
}

func v9CloneMeta(in map[string]string) map[string]string {
	out := make(map[string]string, len(in)+4)
	for k, v := range in {
		out[k] = v
	}
	return out
}

func v9SHA256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ---------------------------------------------------------------------------
// Blob filesystems used by native local/memory/cas drivers
// ---------------------------------------------------------------------------

type v9BlobFS interface {
	Write(rel string, data []byte) error
	Read(rel string) ([]byte, error)
	Remove(rel string) error
	Exists(rel string) bool
	List(prefix string) ([]string, error)
}

type v9MemFS struct {
	mu    sync.RWMutex
	files map[string][]byte
}

func (m *v9MemFS) Write(rel string, data []byte) error {
	m.mu.Lock()
	m.files[rel] = bytes.Clone(data)
	m.mu.Unlock()
	return nil
}

func (m *v9MemFS) Read(rel string) ([]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	b, ok := m.files[rel]
	if !ok {
		return nil, ErrNotFound
	}
	return bytes.Clone(b), nil
}

func (m *v9MemFS) Remove(rel string) error {
	m.mu.Lock()
	delete(m.files, rel)
	m.mu.Unlock()
	return nil
}

func (m *v9MemFS) Exists(rel string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, ok := m.files[rel]
	return ok
}

func (m *v9MemFS) List(prefix string) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []string
	for k := range m.files {
		if strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out, nil
}

type v9DiskFS struct{ root string }

func (d v9DiskFS) abs(rel string) (string, error) {
	clean, err := NormalizeStorageKey(rel)
	if err != nil {
		return "", err
	}
	root := filepath.Clean(d.root)
	full := filepath.Join(root, filepath.FromSlash(clean))
	if !strings.HasPrefix(full, root+string(os.PathSeparator)) {
		return "", ErrInvalidStorageKey
	}
	return full, nil
}

func (d v9DiskFS) Write(rel string, data []byte) error {
	full, err := d.abs(rel)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		return err
	}
	return writeFileAtomic(full, data, 0o600)
}

func (d v9DiskFS) Read(rel string) ([]byte, error) {
	full, err := d.abs(rel)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(full)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return raw, nil
}

func (d v9DiskFS) Remove(rel string) error {
	full, err := d.abs(rel)
	if err != nil {
		return err
	}
	if err := os.Remove(full); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (d v9DiskFS) Exists(rel string) bool {
	full, err := d.abs(rel)
	if err != nil {
		return false
	}
	st, err := os.Stat(full)
	return err == nil && st.Mode().IsRegular()
}

func (d v9DiskFS) List(prefix string) ([]string, error) {
	root := filepath.Clean(d.root)
	start := root
	if strings.TrimSpace(prefix) != "" {
		p, err := d.abs(strings.TrimSuffix(prefix, "/"))
		if err != nil {
			return nil, err
		}
		start = p
	}
	var out []string
	err := filepath.WalkDir(start, func(p string, de fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return filepath.SkipDir
			}
			return err
		}
		if de.Type().IsRegular() && !strings.Contains(de.Name(), ".tmp.") {
			if rel, rErr := filepath.Rel(root, p); rErr == nil {
				out = append(out, filepath.ToSlash(rel))
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	sort.Strings(out)
	return out, nil
}

// ---------------------------------------------------------------------------
// Native local / memory driver (objects/<key> + meta/<key>.json)
// ---------------------------------------------------------------------------

type v9FSMeta struct {
	ContentType string            `json:"content_type,omitempty"`
	Metadata    map[string]string `json:"metadata,omitempty"`
	ETag        string            `json:"etag"`
	Size        int64             `json:"size"`
	UpdatedAt   time.Time         `json:"updated_at"`
}

type v9FSDriver struct{ fs v9BlobFS }

func v9ReadPayload(r io.Reader, size int64) ([]byte, error) {
	if r == nil {
		return nil, errors.New("admin: nil storage payload reader")
	}
	limit := int64(v9MaxObjectBytes)
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, ErrPayloadTooLarge
	}
	if size >= 0 && int64(len(data)) != size {
		return nil, fmt.Errorf("admin: storage payload length mismatch (declared %d, read %d)", size, len(data))
	}
	return data, nil
}

func v9MD5Hex(b []byte) string {
	sum := md5.Sum(b)
	return hex.EncodeToString(sum[:])
}

func (d *v9FSDriver) PutObject(_ context.Context, prof StorageProfile, key string, r io.Reader, size int64, contentType string, meta map[string]string) (StorageObjectInfo, error) {
	full := v9JoinPrefix(prof.PathPrefix, key)
	data, err := v9ReadPayload(r, size)
	if err != nil {
		return StorageObjectInfo{}, err
	}
	now := time.Now().UTC()
	m := v9FSMeta{ContentType: contentType, Metadata: v9CloneMeta(meta), ETag: v9MD5Hex(data), Size: int64(len(data)), UpdatedAt: now}
	rawMeta, _ := json.Marshal(m)
	if err := d.fs.Write("objects/"+full, data); err != nil {
		return StorageObjectInfo{}, err
	}
	if err := d.fs.Write("meta/"+full+".json", rawMeta); err != nil {
		_ = d.fs.Remove("objects/" + full)
		return StorageObjectInfo{}, err
	}
	return StorageObjectInfo{Key: key, SizeBytes: int64(len(data)), ContentType: contentType, ETag: m.ETag, Metadata: m.Metadata, UpdatedAt: now}, nil
}

func (d *v9FSDriver) OpenObject(_ context.Context, prof StorageProfile, key string) (io.ReadCloser, StorageObjectInfo, error) {
	full := v9JoinPrefix(prof.PathPrefix, key)
	data, err := d.fs.Read("objects/" + full)
	if err != nil {
		return nil, StorageObjectInfo{}, err
	}
	info := StorageObjectInfo{Key: key, SizeBytes: int64(len(data))}
	if rawMeta, mErr := d.fs.Read("meta/" + full + ".json"); mErr == nil {
		var m v9FSMeta
		if json.Unmarshal(rawMeta, &m) == nil {
			info.ContentType = m.ContentType
			info.ETag = m.ETag
			info.Metadata = m.Metadata
			info.UpdatedAt = m.UpdatedAt
		}
	}
	return io.NopCloser(bytes.NewReader(data)), info, nil
}

func (d *v9FSDriver) DeleteObject(_ context.Context, prof StorageProfile, key string) error {
	full := v9JoinPrefix(prof.PathPrefix, key)
	if err := d.fs.Remove("objects/" + full); err != nil {
		return err
	}
	return d.fs.Remove("meta/" + full + ".json")
}

func (d *v9FSDriver) PresignPut(context.Context, StorageProfile, string, string, time.Duration) (string, map[string]string, error) {
	return "", nil, fmt.Errorf("%w: presigned URLs require an s3 or bridge profile", ErrStorageUnavailable)
}

func (d *v9FSDriver) PresignGet(context.Context, StorageProfile, string, time.Duration) (string, error) {
	return "", fmt.Errorf("%w: presigned URLs require an s3 or bridge profile", ErrStorageUnavailable)
}

func (d *v9FSDriver) VerifyProfile(ctx context.Context, prof StorageProfile) error {
	return v9RoundTripProbe(ctx, d, prof)
}

// ---------------------------------------------------------------------------
// Native CAS driver (SHA-256 content addressed, deduplicating, ref-counted)
// ---------------------------------------------------------------------------

type v9CASRef struct {
	Key         string            `json:"key"`
	Digest      string            `json:"digest"`
	ContentType string            `json:"content_type,omitempty"`
	Metadata    map[string]string `json:"metadata,omitempty"`
	Size        int64             `json:"size"`
	UpdatedAt   time.Time         `json:"updated_at"`
}

type v9CASDriver struct {
	fs v9BlobFS
	mu *sync.Mutex
}

func v9CASObjectRel(digest string) string { return "cas/objects/" + digest[:2] + "/" + digest }
func v9CASRefRel(fullKey string) string   { return "cas/refs/" + v9SHA256Hex([]byte(fullKey)) + ".json" }

func (d *v9CASDriver) readRef(fullKey string) (v9CASRef, error) {
	raw, err := d.fs.Read(v9CASRefRel(fullKey))
	if err != nil {
		return v9CASRef{}, err
	}
	var ref v9CASRef
	if err := json.Unmarshal(raw, &ref); err != nil {
		return v9CASRef{}, err
	}
	return ref, nil
}

func (d *v9CASDriver) digestReferenced(digest string) bool {
	refs, _ := d.fs.List("cas/refs/")
	for _, rel := range refs {
		raw, err := d.fs.Read(rel)
		if err != nil {
			continue
		}
		var ref v9CASRef
		if json.Unmarshal(raw, &ref) == nil && ref.Digest == digest {
			return true
		}
	}
	return false
}

func (d *v9CASDriver) PutObject(_ context.Context, prof StorageProfile, key string, r io.Reader, size int64, contentType string, meta map[string]string) (StorageObjectInfo, error) {
	full := v9JoinPrefix(prof.PathPrefix, key)
	data, err := v9ReadPayload(r, size)
	if err != nil {
		return StorageObjectInfo{}, err
	}
	digest := v9SHA256Hex(data)
	d.mu.Lock()
	defer d.mu.Unlock()
	objRel := v9CASObjectRel(digest)
	existed := d.fs.Exists(objRel)
	if !existed {
		if err := d.fs.Write(objRel, data); err != nil {
			return StorageObjectInfo{}, err
		}
	}
	prev, prevErr := d.readRef(full)
	now := time.Now().UTC()
	ref := v9CASRef{Key: full, Digest: digest, ContentType: contentType, Metadata: v9CloneMeta(meta), Size: int64(len(data)), UpdatedAt: now}
	rawRef, _ := json.Marshal(ref)
	if err := d.fs.Write(v9CASRefRel(full), rawRef); err != nil {
		return StorageObjectInfo{}, err
	}
	if prevErr == nil && prev.Digest != digest && !d.digestReferenced(prev.Digest) {
		_ = d.fs.Remove(v9CASObjectRel(prev.Digest))
	}
	md := v9CloneMeta(meta)
	md["cas-digest"] = digest
	if existed {
		md["deduplicated"] = "true"
	}
	return StorageObjectInfo{Key: key, SizeBytes: int64(len(data)), ContentType: contentType, ETag: digest, Metadata: md, UpdatedAt: now}, nil
}

func (d *v9CASDriver) OpenObject(_ context.Context, prof StorageProfile, key string) (io.ReadCloser, StorageObjectInfo, error) {
	full := v9JoinPrefix(prof.PathPrefix, key)
	ref, err := d.readRef(full)
	if err != nil {
		return nil, StorageObjectInfo{}, err
	}
	data, err := d.fs.Read(v9CASObjectRel(ref.Digest))
	if err != nil {
		return nil, StorageObjectInfo{}, err
	}
	if v9SHA256Hex(data) != ref.Digest {
		return nil, StorageObjectInfo{}, fmt.Errorf("%w: CAS digest mismatch for %s", ErrStorageIntegrity, key)
	}
	return io.NopCloser(bytes.NewReader(data)), StorageObjectInfo{Key: key, SizeBytes: int64(len(data)), ContentType: ref.ContentType, ETag: ref.Digest, Metadata: ref.Metadata, UpdatedAt: ref.UpdatedAt}, nil
}

func (d *v9CASDriver) DeleteObject(_ context.Context, prof StorageProfile, key string) error {
	full := v9JoinPrefix(prof.PathPrefix, key)
	d.mu.Lock()
	defer d.mu.Unlock()
	ref, err := d.readRef(full)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		return err
	}
	if err := d.fs.Remove(v9CASRefRel(full)); err != nil {
		return err
	}
	if !d.digestReferenced(ref.Digest) {
		return d.fs.Remove(v9CASObjectRel(ref.Digest))
	}
	return nil
}

func (d *v9CASDriver) PresignPut(context.Context, StorageProfile, string, string, time.Duration) (string, map[string]string, error) {
	return "", nil, fmt.Errorf("%w: presigned URLs require an s3 or bridge profile", ErrStorageUnavailable)
}

func (d *v9CASDriver) PresignGet(context.Context, StorageProfile, string, time.Duration) (string, error) {
	return "", fmt.Errorf("%w: presigned URLs require an s3 or bridge profile", ErrStorageUnavailable)
}

func (d *v9CASDriver) VerifyProfile(ctx context.Context, prof StorageProfile) error {
	return v9RoundTripProbe(ctx, d, prof)
}

// v9RoundTripProbe writes, reads back (SHA-256 verified), and deletes a random probe object.
func v9RoundTripProbe(ctx context.Context, drv StorageBridge, prof StorageProfile) error {
	_, err := v9ProbeDriver(ctx, drv, prof)
	return err
}

func v9ProbeDriver(ctx context.Context, drv StorageBridge, prof StorageProfile) (string, error) {
	nonce := make([]byte, 24)
	_, _ = rand.Read(nonce)
	payload := []byte("rawgo-admin-v9-probe:" + hex.EncodeToString(nonce))
	digest := v9SHA256Hex(payload)
	key := ".rawgo-probe/" + newRandomID("probe") + ".txt"
	if _, err := drv.PutObject(ctx, prof, key, bytes.NewReader(payload), int64(len(payload)), "text/plain", map[string]string{"rg-probe": "1"}); err != nil {
		return "", fmt.Errorf("probe write failed: %w", err)
	}
	defer func() { _ = drv.DeleteObject(context.WithoutCancel(ctx), prof, key) }()
	rc, _, err := drv.OpenObject(ctx, prof, key)
	if err != nil {
		return "", fmt.Errorf("probe read failed: %w", err)
	}
	got, err := io.ReadAll(io.LimitReader(rc, 1<<20))
	_ = rc.Close()
	if err != nil {
		return "", fmt.Errorf("probe read failed: %w", err)
	}
	if v9SHA256Hex(got) != digest {
		return "", fmt.Errorf("%w: probe SHA-256 mismatch", ErrStorageIntegrity)
	}
	return digest, nil
}

// ---------------------------------------------------------------------------
// Native S3 driver — AWS Signature Version 4 (header signing + presigned query strings)
// ---------------------------------------------------------------------------

const (
	v9AmzDateFormat   = "20060102T150405Z"
	v9UnsignedPayload = "UNSIGNED-PAYLOAD"
	v9SigV4Algorithm  = "AWS4-HMAC-SHA256"
)

type v9S3Driver struct{ client *http.Client }

func v9S3Region(prof StorageProfile) string {
	if r := strings.TrimSpace(prof.Region); r != "" {
		return r
	}
	return "us-east-1"
}

func v9S3Endpoint(prof StorageProfile) (*url.URL, error) {
	ep := strings.TrimSpace(prof.Endpoint)
	if ep == "" {
		ep = "https://s3." + v9S3Region(prof) + ".amazonaws.com"
	}
	u, err := url.Parse(ep)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("admin: invalid S3 endpoint %q", ep)
	}
	return u, nil
}

// v9S3ObjectURL builds the object URL (path-style or virtual-hosted style) for a full (prefixed) key.
func v9S3ObjectURL(prof StorageProfile, fullKey string) (*url.URL, error) {
	ep, err := v9S3Endpoint(prof)
	if err != nil {
		return nil, err
	}
	bucket := strings.TrimSpace(prof.Bucket)
	if bucket == "" {
		return nil, errors.New("admin: S3 bucket is required")
	}
	u := &url.URL{Scheme: ep.Scheme, Host: ep.Host}
	base := strings.TrimRight(ep.Path, "/")
	if prof.UseVirtualHost {
		u.Host = bucket + "." + ep.Host
		u.Path = base + "/" + fullKey
	} else {
		u.Path = base + "/" + bucket + "/" + fullKey
	}
	u.RawPath = v9S3Escape(u.Path, false)
	return u, nil
}

func v9S3Escape(s string, encodeSlash bool) string {
	var b strings.Builder
	b.Grow(len(s) + 8)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' || c == '~' || (c == '/' && !encodeSlash) {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func v9CanonicalQuery(q url.Values, skip string) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		if k != skip {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		vals := slices.Clone(q[k])
		sort.Strings(vals)
		for _, v := range vals {
			parts = append(parts, v9S3Escape(k, true)+"="+v9S3Escape(v, true))
		}
	}
	return strings.Join(parts, "&")
}

func v9HMAC(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}

func v9SigV4Key(secret, date, region, service string) []byte {
	k := v9HMAC([]byte("AWS4"+secret), date)
	k = v9HMAC(k, region)
	k = v9HMAC(k, service)
	return v9HMAC(k, "aws4_request")
}

func v9CanonicalHeaderBlock(h http.Header, host string, signed []string) string {
	var b strings.Builder
	for _, name := range signed {
		val := ""
		if name == "host" {
			val = host
		} else {
			val = strings.Join(h.Values(http.CanonicalHeaderKey(name)), ",")
		}
		b.WriteString(name)
		b.WriteByte(':')
		b.WriteString(strings.Join(strings.Fields(val), " "))
		b.WriteByte('\n')
	}
	return b.String()
}

func v9StringToSign(amzDate, scope, canonicalRequest string) string {
	sum := sha256.Sum256([]byte(canonicalRequest))
	return v9SigV4Algorithm + "\n" + amzDate + "\n" + scope + "\n" + hex.EncodeToString(sum[:])
}

// v9SignS3Header signs req with SigV4 Authorization header semantics.
func v9SignS3Header(req *http.Request, accessKey, secretKey, region, payloadHash string, now time.Time) {
	amzDate := now.UTC().Format(v9AmzDateFormat)
	date := amzDate[:8]
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	host := req.URL.Host
	req.Host = host
	signed := []string{"host"}
	for name := range req.Header {
		ln := strings.ToLower(name)
		if strings.HasPrefix(ln, "x-amz-") || ln == "content-type" || ln == "content-md5" || ln == "cache-control" {
			signed = append(signed, ln)
		}
	}
	sort.Strings(signed)
	signedHeaders := strings.Join(signed, ";")
	canonical := req.Method + "\n" + v9S3Escape(req.URL.Path, false) + "\n" + v9CanonicalQuery(req.URL.Query(), "") + "\n" +
		v9CanonicalHeaderBlock(req.Header, host, signed) + "\n" + signedHeaders + "\n" + payloadHash
	scope := date + "/" + region + "/s3/aws4_request"
	sig := hex.EncodeToString(v9HMAC(v9SigV4Key(secretKey, date, region, "s3"), v9StringToSign(amzDate, scope, canonical)))
	req.Header.Set("Authorization", fmt.Sprintf("%s Credential=%s/%s, SignedHeaders=%s, Signature=%s", v9SigV4Algorithm, accessKey, scope, signedHeaders, sig))
}

// v9PresignS3URL returns a SigV4 presigned query-string URL.
func v9PresignS3URL(method string, u *url.URL, accessKey, secretKey, region string, expires time.Duration, extraSigned map[string]string, now time.Time) string {
	secs := int64(expires / time.Second)
	if secs < 1 {
		secs = 1
	}
	if secs > 604800 {
		secs = 604800
	}
	amzDate := now.UTC().Format(v9AmzDateFormat)
	date := amzDate[:8]
	scope := date + "/" + region + "/s3/aws4_request"
	signed := []string{"host"}
	h := http.Header{}
	for k, v := range extraSigned {
		ln := strings.ToLower(k)
		signed = append(signed, ln)
		h.Set(k, v)
	}
	sort.Strings(signed)
	q := u.Query()
	q.Set("X-Amz-Algorithm", v9SigV4Algorithm)
	q.Set("X-Amz-Credential", accessKey+"/"+scope)
	q.Set("X-Amz-Date", amzDate)
	q.Set("X-Amz-Expires", strconv.FormatInt(secs, 10))
	q.Set("X-Amz-SignedHeaders", strings.Join(signed, ";"))
	canonical := method + "\n" + v9S3Escape(u.Path, false) + "\n" + v9CanonicalQuery(q, "") + "\n" +
		v9CanonicalHeaderBlock(h, u.Host, signed) + "\n" + strings.Join(signed, ";") + "\n" + v9UnsignedPayload
	sig := hex.EncodeToString(v9HMAC(v9SigV4Key(secretKey, date, region, "s3"), v9StringToSign(amzDate, scope, canonical)))
	out := *u
	out.RawQuery = v9CanonicalQuery(q, "") + "&X-Amz-Signature=" + sig
	return out.String()
}

func v9S3MetaHeaderName(k string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(k) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return "X-Amz-Meta-" + b.String()
}

func v9ASCII(v string) string {
	var b strings.Builder
	for _, r := range v {
		if r >= 0x20 && r < 0x7f {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func (d *v9S3Driver) do(ctx context.Context, prof StorageProfile, method, fullKey string, body []byte, headers map[string]string) (*http.Response, error) {
	u, err := v9S3ObjectURL(prof, fullKey)
	if err != nil {
		return nil, err
	}
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rdr)
	if err != nil {
		return nil, err
	}
	req.URL = u
	if body != nil {
		req.ContentLength = int64(len(body))
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	payloadHash := v9SHA256Hex(body)
	v9SignS3Header(req, prof.AccessKey, prof.SecretKey, v9S3Region(prof), payloadHash, time.Now())
	client := d.client
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: S3 %s %s: %v", ErrStorageUnavailable, method, u.Redacted(), err)
	}
	return resp, nil
}

func v9S3Failure(resp *http.Response, op string) error {
	snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	return fmt.Errorf("%w: S3 %s returned HTTP %d: %s", ErrStorageUnavailable, op, resp.StatusCode, strings.TrimSpace(string(snippet)))
}

func (d *v9S3Driver) PutObject(ctx context.Context, prof StorageProfile, key string, r io.Reader, size int64, contentType string, meta map[string]string) (StorageObjectInfo, error) {
	full := v9JoinPrefix(prof.PathPrefix, key)
	data, err := v9ReadPayload(r, size)
	if err != nil {
		return StorageObjectInfo{}, err
	}
	hdr := map[string]string{}
	if contentType != "" {
		hdr["Content-Type"] = v9ASCII(contentType)
	}
	if cc := strings.TrimSpace(prof.CacheControl); cc != "" {
		hdr["Cache-Control"] = v9ASCII(cc)
	}
	for k, v := range meta {
		hdr[v9S3MetaHeaderName(k)] = v9ASCII(v)
	}
	resp, err := d.do(ctx, prof, http.MethodPut, full, data, hdr)
	if err != nil {
		return StorageObjectInfo{}, err
	}
	if resp.StatusCode/100 != 2 {
		return StorageObjectInfo{}, v9S3Failure(resp, "PUT")
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	_ = resp.Body.Close()
	return StorageObjectInfo{Key: key, SizeBytes: int64(len(data)), ContentType: contentType, ETag: strings.Trim(resp.Header.Get("ETag"), `"`), Metadata: v9CloneMeta(meta), UpdatedAt: time.Now().UTC()}, nil
}

func (d *v9S3Driver) OpenObject(ctx context.Context, prof StorageProfile, key string) (io.ReadCloser, StorageObjectInfo, error) {
	full := v9JoinPrefix(prof.PathPrefix, key)
	resp, err := d.do(ctx, prof, http.MethodGet, full, nil, nil)
	if err != nil {
		return nil, StorageObjectInfo{}, err
	}
	if resp.StatusCode/100 != 2 {
		return nil, StorageObjectInfo{}, v9S3Failure(resp, "GET")
	}
	info := StorageObjectInfo{Key: key, SizeBytes: resp.ContentLength, ContentType: resp.Header.Get("Content-Type"), ETag: strings.Trim(resp.Header.Get("ETag"), `"`), Metadata: map[string]string{}}
	for name, vals := range resp.Header {
		ln := strings.ToLower(name)
		if strings.HasPrefix(ln, "x-amz-meta-") && len(vals) > 0 {
			info.Metadata[strings.TrimPrefix(ln, "x-amz-meta-")] = vals[0]
		}
	}
	if lm, perr := http.ParseTime(resp.Header.Get("Last-Modified")); perr == nil {
		info.UpdatedAt = lm
	}
	return resp.Body, info, nil
}

func (d *v9S3Driver) DeleteObject(ctx context.Context, prof StorageProfile, key string) error {
	full := v9JoinPrefix(prof.PathPrefix, key)
	resp, err := d.do(ctx, prof, http.MethodDelete, full, nil, nil)
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 && resp.StatusCode != http.StatusNotFound {
		return v9S3Failure(resp, "DELETE")
	}
	_ = resp.Body.Close()
	return nil
}

func (d *v9S3Driver) PresignPut(_ context.Context, prof StorageProfile, key, contentType string, expires time.Duration) (string, map[string]string, error) {
	u, err := v9S3ObjectURL(prof, v9JoinPrefix(prof.PathPrefix, key))
	if err != nil {
		return "", nil, err
	}
	extra := map[string]string{}
	if contentType != "" {
		extra["Content-Type"] = v9ASCII(contentType)
	}
	return v9PresignS3URL(http.MethodPut, u, prof.AccessKey, prof.SecretKey, v9S3Region(prof), expires, extra, time.Now()), extra, nil
}

func (d *v9S3Driver) PresignGet(_ context.Context, prof StorageProfile, key string, expires time.Duration) (string, error) {
	u, err := v9S3ObjectURL(prof, v9JoinPrefix(prof.PathPrefix, key))
	if err != nil {
		return "", err
	}
	return v9PresignS3URL(http.MethodGet, u, prof.AccessKey, prof.SecretKey, v9S3Region(prof), expires, nil, time.Now()), nil
}

func (d *v9S3Driver) VerifyProfile(ctx context.Context, prof StorageProfile) error {
	return v9RoundTripProbe(ctx, d, prof)
}

// ---------------------------------------------------------------------------
// Offline SigV4-validating S3 mock (stdlib net/http + httptest) for tests and showcases
// ---------------------------------------------------------------------------

// Default credentials accepted by NewS3MockHandler / NewTestS3ObjectServer.
const (
	TestS3AccessKey = "RAWGOTESTACCESSKEY01"
	TestS3SecretKey = "rawgo-test-secret-key-0123456789abcdef"
	TestS3Region    = "us-east-1"
	TestS3Bucket    = "rawgo-media"
	// TestS3VirtualHostDomain is the base domain the mock treats as virtual-hosted style ("<bucket>.<domain>").
	TestS3VirtualHostDomain = "s3.rawgo.test"
)

type s3MockObject struct {
	data        []byte
	contentType string
	meta        map[string]string
	etag        string
	modified    time.Time
}

// S3MockHandler is an in-memory S3-compatible object endpoint that validates SigV4 header signatures and
// presigned query strings (path-style and virtual-hosted style). It implements http.Handler.
type S3MockHandler struct {
	AccessKey         string
	SecretKey         string
	Region            string
	VirtualHostDomain string
	MaxObjectBytes    int64
	ClockSkew         time.Duration

	mu        sync.RWMutex
	objects   map[string]s3MockObject
	requests  atomic.Uint64
	authFails atomic.Uint64
}

// NewS3MockHandler returns a mock using TestS3AccessKey/TestS3SecretKey/TestS3Region.
func NewS3MockHandler() *S3MockHandler {
	return NewS3MockHandlerWithCredentials(TestS3AccessKey, TestS3SecretKey, TestS3Region)
}

// NewS3MockHandlerWithCredentials returns a mock accepting exactly the given credentials.
func NewS3MockHandlerWithCredentials(accessKey, secretKey, region string) *S3MockHandler {
	return &S3MockHandler{
		AccessKey:         accessKey,
		SecretKey:         secretKey,
		Region:            region,
		VirtualHostDomain: TestS3VirtualHostDomain,
		MaxObjectBytes:    64 << 20,
		ClockSkew:         15 * time.Minute,
		objects:           make(map[string]s3MockObject),
	}
}

// RequestCount reports how many requests the mock has received.
func (h *S3MockHandler) RequestCount() uint64 { return h.requests.Load() }

// AuthFailures reports how many requests failed SigV4 validation.
func (h *S3MockHandler) AuthFailures() uint64 { return h.authFails.Load() }

// ObjectCount reports how many objects are stored.
func (h *S3MockHandler) ObjectCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.objects)
}

// Object returns a stored object's raw bytes.
func (h *S3MockHandler) Object(bucket, key string) ([]byte, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	o, ok := h.objects[bucket+"/"+key]
	if !ok {
		return nil, false
	}
	return bytes.Clone(o.data), true
}

// Keys lists stored "bucket/key" names.
func (h *S3MockHandler) Keys() []string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]string, 0, len(h.objects))
	for k := range h.objects {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func s3MockError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>%s</Code><Message>%s</Message></Error>`, code, v9XMLEscape(msg))
}

func v9XMLEscape(s string) string {
	var b bytes.Buffer
	for _, r := range s {
		switch r {
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '&':
			b.WriteString("&amp;")
		case '"':
			b.WriteString("&quot;")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func (h *S3MockHandler) bucketAndKey(r *http.Request) (string, string) {
	hostname := r.Host
	if i := strings.LastIndexByte(hostname, ':'); i >= 0 && !strings.Contains(hostname[i:], "]") {
		hostname = hostname[:i]
	}
	p := strings.TrimPrefix(r.URL.Path, "/")
	if dom := strings.TrimSpace(h.VirtualHostDomain); dom != "" && strings.HasSuffix(hostname, "."+dom) {
		return strings.TrimSuffix(hostname, "."+dom), p
	}
	bucket, key, _ := strings.Cut(p, "/")
	return bucket, key
}

func (h *S3MockHandler) verify(r *http.Request, body []byte) error {
	now := time.Now().UTC()
	q := r.URL.Query()
	if q.Get("X-Amz-Algorithm") != "" {
		if q.Get("X-Amz-Algorithm") != v9SigV4Algorithm {
			return errors.New("unsupported algorithm")
		}
		cred := strings.Split(q.Get("X-Amz-Credential"), "/")
		if len(cred) != 5 || cred[0] != h.AccessKey || cred[2] != h.Region || cred[3] != "s3" || cred[4] != "aws4_request" {
			return errors.New("invalid credential scope")
		}
		amzDate := q.Get("X-Amz-Date")
		ts, err := time.Parse(v9AmzDateFormat, amzDate)
		if err != nil || amzDate[:8] != cred[1] {
			return errors.New("invalid X-Amz-Date")
		}
		exp, err := strconv.ParseInt(q.Get("X-Amz-Expires"), 10, 64)
		if err != nil || exp < 1 || exp > 604800 {
			return errors.New("invalid X-Amz-Expires")
		}
		if now.After(ts.Add(time.Duration(exp)*time.Second)) || ts.After(now.Add(h.ClockSkew)) {
			return errors.New("request has expired")
		}
		signed := strings.Split(q.Get("X-Amz-SignedHeaders"), ";")
		canonical := r.Method + "\n" + v9S3Escape(r.URL.Path, false) + "\n" + v9CanonicalQuery(q, "X-Amz-Signature") + "\n" +
			v9CanonicalHeaderBlock(r.Header, r.Host, signed) + "\n" + strings.Join(signed, ";") + "\n" + v9UnsignedPayload
		scope := cred[1] + "/" + cred[2] + "/s3/aws4_request"
		want := hex.EncodeToString(v9HMAC(v9SigV4Key(h.SecretKey, cred[1], h.Region, "s3"), v9StringToSign(amzDate, scope, canonical)))
		if subtle.ConstantTimeCompare([]byte(want), []byte(q.Get("X-Amz-Signature"))) != 1 {
			return errors.New("signature does not match (presigned)")
		}
		return nil
	}
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, v9SigV4Algorithm+" ") {
		return errors.New("missing AWS4-HMAC-SHA256 authorization")
	}
	fields := map[string]string{}
	for _, part := range strings.Split(strings.TrimPrefix(auth, v9SigV4Algorithm+" "), ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if ok {
			fields[k] = v
		}
	}
	cred := strings.Split(fields["Credential"], "/")
	if len(cred) != 5 || cred[0] != h.AccessKey || cred[2] != h.Region || cred[3] != "s3" || cred[4] != "aws4_request" {
		return errors.New("invalid credential scope")
	}
	amzDate := r.Header.Get("X-Amz-Date")
	ts, err := time.Parse(v9AmzDateFormat, amzDate)
	if err != nil || amzDate[:8] != cred[1] {
		return errors.New("invalid X-Amz-Date")
	}
	if ts.Before(now.Add(-h.ClockSkew)) || ts.After(now.Add(h.ClockSkew)) {
		return errors.New("request time too skewed")
	}
	payloadHash := r.Header.Get("X-Amz-Content-Sha256")
	if payloadHash == "" {
		return errors.New("missing x-amz-content-sha256")
	}
	if payloadHash != v9UnsignedPayload && payloadHash != v9SHA256Hex(body) {
		return errors.New("x-amz-content-sha256 does not match payload")
	}
	signed := strings.Split(fields["SignedHeaders"], ";")
	if !slices.Contains(signed, "host") || !slices.Contains(signed, "x-amz-date") {
		return errors.New("host and x-amz-date must be signed")
	}
	canonical := r.Method + "\n" + v9S3Escape(r.URL.Path, false) + "\n" + v9CanonicalQuery(q, "") + "\n" +
		v9CanonicalHeaderBlock(r.Header, r.Host, signed) + "\n" + strings.Join(signed, ";") + "\n" + payloadHash
	scope := cred[1] + "/" + cred[2] + "/s3/aws4_request"
	want := hex.EncodeToString(v9HMAC(v9SigV4Key(h.SecretKey, cred[1], h.Region, "s3"), v9StringToSign(amzDate, scope, canonical)))
	if subtle.ConstantTimeCompare([]byte(want), []byte(fields["Signature"])) != 1 {
		return errors.New("signature does not match")
	}
	return nil
}

// ServeHTTP implements a minimal S3 object API: PUT, GET (with Range), HEAD, DELETE.
func (h *S3MockHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.requests.Add(1)
	limit := h.MaxObjectBytes
	if limit <= 0 {
		limit = 64 << 20
	}
	var body []byte
	if r.Body != nil {
		var err error
		body, err = io.ReadAll(io.LimitReader(r.Body, limit+1))
		if err != nil {
			s3MockError(w, http.StatusBadRequest, "IncompleteBody", err.Error())
			return
		}
		if int64(len(body)) > limit {
			s3MockError(w, http.StatusRequestEntityTooLarge, "EntityTooLarge", "object exceeds mock limit")
			return
		}
	}
	if err := h.verify(r, body); err != nil {
		h.authFails.Add(1)
		s3MockError(w, http.StatusForbidden, "SignatureDoesNotMatch", err.Error())
		return
	}
	bucket, key := h.bucketAndKey(r)
	if bucket == "" || key == "" {
		s3MockError(w, http.StatusBadRequest, "InvalidRequest", "bucket and key are required")
		return
	}
	id := bucket + "/" + key
	switch r.Method {
	case http.MethodPut:
		meta := map[string]string{}
		for name, vals := range r.Header {
			ln := strings.ToLower(name)
			if strings.HasPrefix(ln, "x-amz-meta-") && len(vals) > 0 {
				meta[strings.TrimPrefix(ln, "x-amz-meta-")] = vals[0]
			}
		}
		obj := s3MockObject{data: bytes.Clone(body), contentType: r.Header.Get("Content-Type"), meta: meta, etag: v9MD5Hex(body), modified: time.Now().UTC()}
		h.mu.Lock()
		h.objects[id] = obj
		h.mu.Unlock()
		w.Header().Set("ETag", `"`+obj.etag+`"`)
		w.WriteHeader(http.StatusOK)
	case http.MethodGet, http.MethodHead:
		h.mu.RLock()
		obj, ok := h.objects[id]
		h.mu.RUnlock()
		if !ok {
			s3MockError(w, http.StatusNotFound, "NoSuchKey", "the specified key does not exist")
			return
		}
		ct := obj.contentType
		if ct == "" {
			ct = "application/octet-stream"
		}
		if rc := r.URL.Query().Get("response-content-disposition"); rc != "" {
			w.Header().Set("Content-Disposition", rc)
		}
		w.Header().Set("Content-Type", ct)
		w.Header().Set("ETag", `"`+obj.etag+`"`)
		for k, v := range obj.meta {
			w.Header().Set(v9S3MetaHeaderName(k), v)
		}
		http.ServeContent(w, r, path.Base(key), obj.modified, bytes.NewReader(obj.data))
	case http.MethodDelete:
		h.mu.Lock()
		delete(h.objects, id)
		h.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	default:
		s3MockError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", r.Method)
	}
}

// TestS3ObjectServer runs an S3MockHandler on a loopback httptest server so tests and showcases can exercise
// real SigV4 offload, presigned URLs, and live probes offline with zero cloud accounts.
type TestS3ObjectServer struct {
	*httptest.Server
	Handler   *S3MockHandler
	Bucket    string
	Region    string
	AccessKey string
	SecretKey string
}

// NewTestS3ObjectServer starts a loopback SigV4-validating S3 mock. Call Close when done.
func NewTestS3ObjectServer() *TestS3ObjectServer {
	h := NewS3MockHandler()
	return &TestS3ObjectServer{
		Server:    httptest.NewServer(h),
		Handler:   h,
		Bucket:    TestS3Bucket,
		Region:    TestS3Region,
		AccessKey: TestS3AccessKey,
		SecretKey: TestS3SecretKey,
	}
}

// Profile returns a path-style S3 StorageProfile wired to this server.
func (s *TestS3ObjectServer) Profile(id, name string) StorageProfile {
	return StorageProfile{
		ID:        id,
		Name:      name,
		Driver:    StorageDriverS3,
		Topology:  StorageTopologyLocal,
		Endpoint:  s.URL,
		Region:    s.Region,
		Bucket:    s.Bucket,
		AccessKey: s.AccessKey,
		SecretKey: s.SecretKey,
	}
}

// ---------------------------------------------------------------------------
// AES-256-GCM envelope encryption with HKDF-SHA256 key wrapping
// ---------------------------------------------------------------------------

func v9AEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// v9SealEnvelope layout: "RGE1" | len(keyID) | keyID | salt(16) | wrapNonce(12) | wrappedDEK(48) | dataNonce(12) | ciphertext.
func v9SealEnvelope(master []byte, keyID, aadKey string, plain []byte) ([]byte, error) {
	if len(master) != 32 {
		return nil, errors.New("admin: AES-256 master key must be 32 bytes")
	}
	if len(keyID) > 64 {
		keyID = keyID[:64]
	}
	salt := make([]byte, 16)
	dek := make([]byte, 32)
	wrapNonce := make([]byte, 12)
	dataNonce := make([]byte, 12)
	for _, b := range [][]byte{salt, dek, wrapNonce, dataNonce} {
		if _, err := rand.Read(b); err != nil {
			return nil, err
		}
	}
	kek, err := hkdf.Key(sha256.New, master, salt, "rawgo-admin-v9/kek/"+keyID, 32)
	if err != nil {
		return nil, err
	}
	wrapAEAD, err := v9AEAD(kek)
	if err != nil {
		return nil, err
	}
	wrapped := wrapAEAD.Seal(nil, wrapNonce, dek, []byte("dek:"+keyID+":"+aadKey))
	dataAEAD, err := v9AEAD(dek)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	out.Grow(len(plain) + 128)
	out.WriteString(v9EnvelopeMagic)
	out.WriteByte(byte(len(keyID)))
	out.WriteString(keyID)
	out.Write(salt)
	out.Write(wrapNonce)
	out.Write(wrapped)
	out.Write(dataNonce)
	out.Write(dataAEAD.Seal(nil, dataNonce, plain, []byte("obj:"+aadKey)))
	return out.Bytes(), nil
}

func v9OpenEnvelope(master []byte, aadKey string, blob []byte) ([]byte, error) {
	if len(blob) < 5 || string(blob[:4]) != v9EnvelopeMagic {
		return nil, fmt.Errorf("%w: missing envelope header", ErrStorageIntegrity)
	}
	kl := int(blob[4])
	off := 5
	need := off + kl + 16 + 12 + 48 + 12 + 16
	if len(blob) < need {
		return nil, fmt.Errorf("%w: truncated envelope", ErrStorageIntegrity)
	}
	keyID := string(blob[off : off+kl])
	off += kl
	salt := blob[off : off+16]
	off += 16
	wrapNonce := blob[off : off+12]
	off += 12
	wrapped := blob[off : off+48]
	off += 48
	dataNonce := blob[off : off+12]
	off += 12
	kek, err := hkdf.Key(sha256.New, master, salt, "rawgo-admin-v9/kek/"+keyID, 32)
	if err != nil {
		return nil, err
	}
	wrapAEAD, err := v9AEAD(kek)
	if err != nil {
		return nil, err
	}
	dek, err := wrapAEAD.Open(nil, wrapNonce, wrapped, []byte("dek:"+keyID+":"+aadKey))
	if err != nil {
		return nil, fmt.Errorf("%w: data key unwrap failed (wrong key or key/AAD mismatch)", ErrStorageIntegrity)
	}
	dataAEAD, err := v9AEAD(dek)
	if err != nil {
		return nil, err
	}
	plain, err := dataAEAD.Open(nil, dataNonce, blob[off:], []byte("obj:"+aadKey))
	if err != nil {
		return nil, fmt.Errorf("%w: ciphertext authentication failed", ErrStorageIntegrity)
	}
	return plain, nil
}

func (p *Panel) v9MasterKey(prof StorageProfile) ([]byte, error) {
	if raw := strings.TrimSpace(prof.EncryptionKeyHex); raw != "" {
		k, err := hex.DecodeString(raw)
		if err != nil || len(k) != 32 {
			return nil, errors.New("admin: storage profile encryption key must be 64 hex characters (AES-256)")
		}
		return k, nil
	}
	return p.v9Secret("profile-kek/" + prof.ID), nil
}

// ---------------------------------------------------------------------------
// Bounded LRU hot cache (tiered_offload)
// ---------------------------------------------------------------------------

type v9HotEntry struct {
	key  string
	data []byte
}

type v9HotCache struct {
	mu     sync.Mutex
	max    int64
	size   int64
	ll     *list.List
	items  map[string]*list.Element
	hits   atomic.Uint64
	misses atomic.Uint64
}

func newV9HotCache(max int64) *v9HotCache {
	if max > v9MaxHotCacheBytes {
		max = v9MaxHotCacheBytes
	}
	return &v9HotCache{max: max, ll: list.New(), items: make(map[string]*list.Element)}
}

func (c *v9HotCache) resize(max int64) {
	if max > v9MaxHotCacheBytes {
		max = v9MaxHotCacheBytes
	}
	c.mu.Lock()
	c.max = max
	c.trimLocked()
	c.mu.Unlock()
}

func (c *v9HotCache) trimLocked() {
	for c.size > c.max && c.ll.Len() > 0 {
		el := c.ll.Back()
		ent := el.Value.(*v9HotEntry)
		c.ll.Remove(el)
		delete(c.items, ent.key)
		c.size -= int64(len(ent.data))
	}
}

func (c *v9HotCache) get(key string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.ll.MoveToFront(el)
		c.hits.Add(1)
		return bytes.Clone(el.Value.(*v9HotEntry).data), true
	}
	c.misses.Add(1)
	return nil, false
}

func (c *v9HotCache) put(key string, data []byte) {
	if int64(len(data)) > c.max {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		ent := el.Value.(*v9HotEntry)
		c.size -= int64(len(ent.data))
		ent.data = bytes.Clone(data)
		c.size += int64(len(data))
		c.ll.MoveToFront(el)
	} else {
		c.items[key] = c.ll.PushFront(&v9HotEntry{key: key, data: bytes.Clone(data)})
		c.size += int64(len(data))
	}
	c.trimLocked()
}

func (c *v9HotCache) evict(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.size -= int64(len(el.Value.(*v9HotEntry).data))
		c.ll.Remove(el)
		delete(c.items, key)
	}
}

func (c *v9HotCache) clear() (int, int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n, sz := c.ll.Len(), c.size
	c.ll.Init()
	c.items = make(map[string]*list.Element)
	c.size = 0
	return n, sz
}

func (c *v9HotCache) stats() (int, int64, uint64, uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ll.Len(), c.size, c.hits.Load(), c.misses.Load()
}

// ---------------------------------------------------------------------------
// Driver resolution & storage pipeline (encryption, topology, quota, index)
// ---------------------------------------------------------------------------

func (p *Panel) v9DriverFor(prof StorageProfile) (StorageBridge, error) {
	switch prof.Driver {
	case StorageDriverBridge, StorageDriverWebDAV:
		b := p.v9.getBridge()
		if b == nil {
			return nil, fmt.Errorf("%w: profile %q (driver %s) requires Config.StorageBridge / SetStorageBridge", ErrStorageUnavailable, prof.Name, prof.Driver)
		}
		return b, nil
	case StorageDriverS3:
		return &v9S3Driver{client: p.v9.client()}, nil
	case StorageDriverCAS:
		return &v9CASDriver{fs: p.v9.fsFor(prof, "cas"), mu: &p.v9.casMu}, nil
	case StorageDriverMemory:
		return &v9FSDriver{fs: p.v9.memFor("memory:" + prof.ID)}, nil
	case StorageDriverLocal, "":
		return &v9FSDriver{fs: p.v9.fsFor(prof, "local")}, nil
	}
	return nil, fmt.Errorf("%w: unsupported storage driver %q", ErrStorageUnavailable, prof.Driver)
}

func (p *Panel) v9BuiltinProfile() StorageProfile {
	drv := StorageDriverLocal
	if p.v9.dataDir == "" {
		drv = StorageDriverMemory
	}
	return StorageProfile{
		ID:               BuiltinStorageProfileID,
		Name:             "Built-in Local Storage",
		Driver:           drv,
		Topology:         StorageTopologyLocal,
		EncryptionKeyHex: hex.EncodeToString(p.v9Secret("builtin-profile-kek")),
		KeyID:            "builtin",
	}
}

func (p *Panel) v9ProfileByID(tenantID, id string) (StorageProfile, bool) {
	id = strings.TrimSpace(id)
	if id == "" || id == BuiltinStorageProfileID {
		return p.v9BuiltinProfile(), true
	}
	p.cms.mu.RLock()
	prof, ok := p.cms.StorageProfiles[id]
	p.cms.mu.RUnlock()
	if !ok || !v9TenantVisible(prof.TenantID, tenantID) {
		return StorageProfile{}, false
	}
	return prof, true
}

func (p *Panel) v9DefaultProfile(tenantID string) (StorageProfile, bool) {
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	var global *StorageProfile
	for _, sp := range p.cms.StorageProfiles {
		if !sp.IsDefault || !v9TenantVisible(sp.TenantID, tenantID) {
			continue
		}
		if sp.TenantID != "" && sp.TenantID == tenantID {
			return sp, true
		}
		cp := sp
		global = &cp
	}
	if global != nil {
		return *global, true
	}
	return StorageProfile{}, false
}

func (p *Panel) v9ReplicaProfile(prof StorageProfile) (StorageProfile, bool) {
	if strings.TrimSpace(prof.ReplicaProfileID) == "" || prof.ReplicaProfileID == prof.ID {
		return StorageProfile{}, false
	}
	rep, ok := p.v9ProfileByID(prof.TenantID, prof.ReplicaProfileID)
	if !ok {
		return StorageProfile{}, false
	}
	rep.Topology = StorageTopologyLocal
	return rep, true
}

func v9ObjectIndexKey(profileID, key string) string { return profileID + "|" + key }

func (p *Panel) v9ObjectRecord(profileID, key string) (StorageObjectRecord, bool) {
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	rec, ok := p.cms.StorageObjects[v9ObjectIndexKey(profileID, key)]
	return rec, ok
}

func (p *Panel) v9CheckQuotaLocked(prof StorageProfile, nkey string, size int64) error {
	if prof.MaxBytesQuota <= 0 && prof.MaxFilesQuota <= 0 {
		return nil
	}
	self := v9ObjectIndexKey(prof.ID, nkey)
	var used int64
	files := 0
	p.cms.mu.RLock()
	for k, rec := range p.cms.StorageObjects {
		if rec.ProfileID != prof.ID || k == self {
			continue
		}
		used += rec.SizeBytes
		files++
	}
	p.cms.mu.RUnlock()
	if prof.MaxFilesQuota > 0 && files+1 > prof.MaxFilesQuota {
		return fmt.Errorf("%w: profile %q allows at most %d objects (%d stored)", ErrStorageQuotaExceeded, prof.Name, prof.MaxFilesQuota, files)
	}
	if prof.MaxBytesQuota > 0 && used+size > prof.MaxBytesQuota {
		return fmt.Errorf("%w: profile %q allows %d bytes (%d used, %d requested)", ErrStorageQuotaExceeded, prof.Name, prof.MaxBytesQuota, used, size)
	}
	return nil
}

// v9Put writes plain bytes through the full pipeline (quota → SHA-256 → optional envelope encryption → driver → topology fan-out → index).
func (p *Panel) v9Put(ctx context.Context, prof StorageProfile, key string, plain []byte, contentType string, meta map[string]string, forceEncrypt bool) (StorageObjectInfo, error) {
	nkey, err := NormalizeStorageKey(key)
	if err != nil {
		return StorageObjectInfo{}, err
	}
	if prof.MaxBytesQuota > 0 || prof.MaxFilesQuota > 0 {
		p.v9.quotaMu.Lock()
		defer p.v9.quotaMu.Unlock()
		if err := p.v9CheckQuotaLocked(prof, nkey, int64(len(plain))); err != nil {
			return StorageObjectInfo{}, err
		}
	}
	digest := v9SHA256Hex(plain)
	encrypted := prof.Encrypted || forceEncrypt
	payload := plain
	keyID := strings.TrimSpace(prof.KeyID)
	if keyID == "" {
		keyID = "k1"
	}
	if encrypted {
		master, mErr := p.v9MasterKey(prof)
		if mErr != nil {
			return StorageObjectInfo{}, mErr
		}
		if payload, err = v9SealEnvelope(master, keyID, nkey, plain); err != nil {
			return StorageObjectInfo{}, err
		}
	}
	md := v9CloneMeta(meta)
	md["rg-sha256"] = digest
	md["rg-size"] = strconv.Itoa(len(plain))
	if encrypted {
		md["rg-enc"] = "1"
		md["rg-key-id"] = keyID
	} else {
		md["rg-enc"] = "0"
	}
	drv, err := p.v9DriverFor(prof)
	if err != nil {
		return StorageObjectInfo{}, err
	}
	info, err := drv.PutObject(ctx, prof, nkey, bytes.NewReader(payload), int64(len(payload)), contentType, md)
	if err != nil {
		return StorageObjectInfo{}, err
	}
	switch prof.Topology {
	case StorageTopologyDualWrite, StorageTopologyReplicatedFailover:
		rep, ok := p.v9ReplicaProfile(prof)
		var repErr error
		if !ok {
			repErr = errors.New("replica profile not configured")
		} else if rdrv, dErr := p.v9DriverFor(rep); dErr != nil {
			repErr = dErr
		} else if _, pErr := rdrv.PutObject(ctx, rep, nkey, bytes.NewReader(payload), int64(len(payload)), contentType, md); pErr != nil {
			repErr = pErr
		}
		if repErr != nil {
			if prof.Topology == StorageTopologyDualWrite {
				_ = drv.DeleteObject(context.WithoutCancel(ctx), prof, nkey)
				return StorageObjectInfo{}, fmt.Errorf("%w: dual-write replica for %q failed: %v", ErrStorageUnavailable, prof.Name, repErr)
			}
			md["rg-replica-error"] = repErr.Error()
		}
	case StorageTopologyTieredOffload:
		p.v9.hotCache(prof).put(nkey, payload)
	}
	dedup := info.Metadata["deduplicated"] == "true"
	if dedup {
		md["deduplicated"] = "true"
	}
	now := time.Now().UTC()
	rec := StorageObjectRecord{
		ProfileID: prof.ID, TenantID: prof.TenantID, Key: nkey, SizeBytes: int64(len(plain)), StoredBytes: int64(len(payload)),
		SHA256: digest, ContentType: contentType, ETag: info.ETag, Encrypted: encrypted, Deduplicated: dedup, UpdatedAt: now,
	}
	idxKey := v9ObjectIndexKey(prof.ID, nkey)
	p.cms.mu.Lock()
	p.cms.ensureV9MapsLocked()
	p.cms.StorageObjects[idxKey] = rec
	_ = p.cms.persistStorageObjectLocked(idxKey, &rec)
	p.cms.mu.Unlock()
	return StorageObjectInfo{Key: nkey, SizeBytes: int64(len(plain)), SHA256: digest, ContentType: contentType, ETag: info.ETag, Encrypted: encrypted, Metadata: md, UpdatedAt: now}, nil
}

func (p *Panel) v9ReadRaw(ctx context.Context, prof StorageProfile, nkey string) ([]byte, StorageObjectInfo, error) {
	drv, err := p.v9DriverFor(prof)
	if err != nil {
		return nil, StorageObjectInfo{}, err
	}
	rc, info, err := drv.OpenObject(ctx, prof, nkey)
	if err != nil {
		return nil, StorageObjectInfo{}, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, int64(v9MaxObjectBytes)+1))
	if err != nil {
		return nil, StorageObjectInfo{}, err
	}
	if len(data) > v9MaxObjectBytes {
		return nil, StorageObjectInfo{}, ErrPayloadTooLarge
	}
	return data, info, nil
}

// v9Read returns verified plaintext for key (hot cache → primary → replica fallback → decrypt → SHA-256 check).
func (p *Panel) v9Read(ctx context.Context, prof StorageProfile, key string) ([]byte, StorageObjectInfo, error) {
	nkey, err := NormalizeStorageKey(key)
	if err != nil {
		return nil, StorageObjectInfo{}, err
	}
	var stored []byte
	var info StorageObjectInfo
	cached := false
	if prof.Topology == StorageTopologyTieredOffload {
		stored, cached = p.v9.hotCache(prof).get(nkey)
	}
	if !cached {
		stored, info, err = p.v9ReadRaw(ctx, prof, nkey)
		if err != nil && (prof.Topology == StorageTopologyReplicatedFailover || prof.Topology == StorageTopologyDualWrite) {
			if rep, ok := p.v9ReplicaProfile(prof); ok {
				var repErr error
				stored, info, repErr = p.v9ReadRaw(ctx, rep, nkey)
				if repErr == nil {
					err = nil
				}
			}
		}
		if err != nil {
			return nil, StorageObjectInfo{}, err
		}
		if prof.Topology == StorageTopologyTieredOffload {
			p.v9.hotCache(prof).put(nkey, stored)
		}
	}
	rec, hasRec := p.v9ObjectRecord(prof.ID, nkey)
	encrypted := false
	switch {
	case hasRec:
		encrypted = rec.Encrypted
	case info.Metadata["rg-enc"] == "1":
		encrypted = true
	case prof.Encrypted && bytes.HasPrefix(stored, []byte(v9EnvelopeMagic)):
		encrypted = true
	}
	plain := stored
	if encrypted {
		master, mErr := p.v9MasterKey(prof)
		if mErr != nil {
			return nil, StorageObjectInfo{}, mErr
		}
		if plain, err = v9OpenEnvelope(master, nkey, stored); err != nil {
			return nil, StorageObjectInfo{}, err
		}
	}
	digest := v9SHA256Hex(plain)
	expected := rec.SHA256
	if expected == "" && info.Metadata != nil {
		expected = info.Metadata["rg-sha256"]
	}
	if expected != "" && expected != digest {
		return nil, StorageObjectInfo{}, fmt.Errorf("%w: %s (expected %s, got %s)", ErrStorageIntegrity, nkey, expected, digest)
	}
	ct := info.ContentType
	if ct == "" {
		ct = rec.ContentType
	}
	return plain, StorageObjectInfo{Key: nkey, SizeBytes: int64(len(plain)), SHA256: digest, ContentType: ct, ETag: info.ETag, Encrypted: encrypted, Metadata: info.Metadata, UpdatedAt: info.UpdatedAt}, nil
}

func (p *Panel) v9Delete(ctx context.Context, prof StorageProfile, key string) error {
	nkey, err := NormalizeStorageKey(key)
	if err != nil {
		return err
	}
	drv, err := p.v9DriverFor(prof)
	if err != nil {
		return err
	}
	if err := drv.DeleteObject(ctx, prof, nkey); err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	if prof.Topology == StorageTopologyDualWrite || prof.Topology == StorageTopologyReplicatedFailover {
		if rep, ok := p.v9ReplicaProfile(prof); ok {
			if rdrv, dErr := p.v9DriverFor(rep); dErr == nil {
				_ = rdrv.DeleteObject(ctx, rep, nkey)
			}
		}
	}
	if hc := p.v9.existingHotCache(prof.ID); hc != nil {
		hc.evict(nkey)
	}
	idxKey := v9ObjectIndexKey(prof.ID, nkey)
	p.cms.mu.Lock()
	p.cms.ensureV9MapsLocked()
	delete(p.cms.StorageObjects, idxKey)
	_ = p.cms.persistStorageObjectLocked(idxKey, nil)
	p.cms.mu.Unlock()
	return nil
}

// PutStorageObject writes an arbitrary object through the V9 pipeline (encryption, topology, quota, index).
func (p *Panel) PutStorageObject(ctx context.Context, pr *Principal, profileID, key string, r io.Reader, size int64, contentType string, meta map[string]string) (StorageObjectInfo, error) {
	if err := p.checkCapability(ctx, pr, "storage.object.put", "storage", "upload_files"); err != nil {
		return StorageObjectInfo{}, err
	}
	prof, ok := p.v9ProfileByID(effectiveTenantID(pr, true), profileID)
	if !ok {
		return StorageObjectInfo{}, ErrNotFound
	}
	limit := max(p.maxUpBytes, 1)
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return StorageObjectInfo{}, err
	}
	if int64(len(data)) > limit {
		return StorageObjectInfo{}, ErrPayloadTooLarge
	}
	if size >= 0 && int64(len(data)) != size {
		return StorageObjectInfo{}, fmt.Errorf("admin: declared size %d does not match %d bytes read", size, len(data))
	}
	return p.v9Put(ctx, prof, key, data, contentType, meta, false)
}

// OpenStorageObject reads and verifies (decrypts, SHA-256 checks) an object through the V9 pipeline.
func (p *Panel) OpenStorageObject(ctx context.Context, pr *Principal, profileID, key string) (io.ReadCloser, StorageObjectInfo, error) {
	if err := p.checkCapability(ctx, pr, "storage.object.read", "storage", "upload_files"); err != nil {
		return nil, StorageObjectInfo{}, err
	}
	prof, ok := p.v9ProfileByID(effectiveTenantID(pr, true), profileID)
	if !ok {
		return nil, StorageObjectInfo{}, ErrNotFound
	}
	data, info, err := p.v9Read(ctx, prof, key)
	if err != nil {
		return nil, StorageObjectInfo{}, err
	}
	return io.NopCloser(bytes.NewReader(data)), info, nil
}

// DeleteStorageObject removes an object (and replica/hot-cache copies) through the V9 pipeline.
func (p *Panel) DeleteStorageObject(ctx context.Context, pr *Principal, profileID, key string) error {
	if err := p.checkCapability(ctx, pr, "storage.object.delete", "storage", "delete_files"); err != nil {
		return err
	}
	prof, ok := p.v9ProfileByID(effectiveTenantID(pr, true), profileID)
	if !ok {
		return ErrNotFound
	}
	return p.v9Delete(ctx, prof, key)
}

// PresignStorageGet returns a short-lived direct download URL for an unencrypted object on an s3/bridge profile.
func (p *Panel) PresignStorageGet(ctx context.Context, tenantID, profileID, key string, expires time.Duration) (string, error) {
	prof, ok := p.v9ProfileByID(tenantID, profileID)
	if !ok {
		return "", ErrNotFound
	}
	nkey, err := NormalizeStorageKey(key)
	if err != nil {
		return "", err
	}
	drv, err := p.v9DriverFor(prof)
	if err != nil {
		return "", err
	}
	return drv.PresignGet(ctx, prof, nkey, expires)
}

// ---------------------------------------------------------------------------
// Storage profiles
// ---------------------------------------------------------------------------

func v9ValidDriver(d StorageDriverKind) bool {
	switch d {
	case StorageDriverLocal, StorageDriverMemory, StorageDriverS3, StorageDriverCAS, StorageDriverWebDAV, StorageDriverBridge:
		return true
	}
	return false
}

func v9ValidTopology(t StorageTopologyMode) bool {
	switch t {
	case StorageTopologyLocal, StorageTopologyDualWrite, StorageTopologyTieredOffload, StorageTopologyReplicatedFailover:
		return true
	}
	return false
}

func v9ValidBucket(b string) bool {
	if len(b) < 3 || len(b) > 63 {
		return false
	}
	for _, r := range b {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '.') {
			return false
		}
	}
	return true
}

// SaveStorageProfile creates or updates a storage profile (manage_options). Empty SecretKey/EncryptionKeyHex keep stored values.
func (p *Panel) SaveStorageProfile(ctx context.Context, pr *Principal, prof StorageProfile) (StorageProfile, error) {
	if err := p.checkCapability(ctx, pr, "storage.profile.save", "storage", "manage_options"); err != nil {
		return StorageProfile{}, err
	}
	verr := &ValidationError{}
	prof.ID = strings.TrimSpace(prof.ID)
	if prof.ID == BuiltinStorageProfileID {
		verr.Add("id", "The built-in profile cannot be modified")
		return StorageProfile{}, verr
	}
	if tid := effectiveTenantID(pr, true); tid != "" {
		prof.TenantID = tid
	}
	prof.Name = strings.TrimSpace(prof.Name)
	if prof.Name == "" {
		verr.Add("name", "Profile name is required")
	}
	if prof.Driver == "" {
		prof.Driver = StorageDriverLocal
	}
	if !v9ValidDriver(prof.Driver) {
		verr.Add("driver", "Unsupported driver")
	}
	if prof.Topology == "" {
		prof.Topology = StorageTopologyLocal
	}
	if !v9ValidTopology(prof.Topology) {
		verr.Add("topology", "Unsupported topology")
	}
	var existing StorageProfile
	hasExisting := false
	if prof.ID != "" {
		p.cms.mu.RLock()
		existing, hasExisting = p.cms.StorageProfiles[prof.ID]
		p.cms.mu.RUnlock()
		if hasExisting && !v9TenantVisible(existing.TenantID, prof.TenantID) {
			return StorageProfile{}, ErrNotFound
		}
	}
	if prof.SecretKey == "" && hasExisting {
		prof.SecretKey = existing.SecretKey
	}
	if strings.TrimSpace(prof.EncryptionKeyHex) == "" && hasExisting {
		prof.EncryptionKeyHex = existing.EncryptionKeyHex
	}
	if prof.Driver == StorageDriverS3 {
		prof.Bucket = strings.TrimSpace(prof.Bucket)
		if !v9ValidBucket(prof.Bucket) {
			verr.Add("bucket", "A valid S3 bucket name (3-63 lowercase letters, digits, dots, hyphens) is required")
		}
		if strings.TrimSpace(prof.AccessKey) == "" || strings.TrimSpace(prof.SecretKey) == "" {
			verr.Add("access_key", "Access key and secret key are required for S3 profiles")
		}
		if strings.TrimSpace(prof.Endpoint) != "" {
			if _, err := v9S3Endpoint(prof); err != nil {
				verr.Add("endpoint", err.Error())
			}
		}
		if strings.TrimSpace(prof.Region) == "" {
			prof.Region = "us-east-1"
		}
	}
	prof.Endpoint = strings.TrimRight(strings.TrimSpace(prof.Endpoint), "/")
	if strings.TrimSpace(prof.PathPrefix) != "" {
		pfx, err := NormalizeStorageKey(prof.PathPrefix)
		if err != nil {
			verr.Add("path_prefix", "Path prefix contains invalid segments")
		}
		prof.PathPrefix = pfx
	}
	if cdn := strings.TrimSpace(prof.CDNBaseURL); cdn != "" {
		u, err := url.Parse(cdn)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			verr.Add("cdn_base_url", "CDN base URL must be an absolute http(s) URL")
		}
		prof.CDNBaseURL = strings.TrimRight(cdn, "/")
	}
	prof.CacheControl = v9ASCII(strings.TrimSpace(prof.CacheControl))
	if prof.MaxBytesQuota < 0 || prof.MaxFilesQuota < 0 {
		verr.Add("quota", "Quotas cannot be negative")
	}
	if prof.Topology == StorageTopologyTieredOffload {
		if prof.HotCacheMaxBytes <= 0 {
			prof.HotCacheMaxBytes = v9DefaultHotCacheBytes
		}
		if prof.HotCacheMaxBytes > v9MaxHotCacheBytes {
			verr.Add("hot_cache_max_bytes", "Hot cache is limited to 1 GiB")
		}
	}
	if prof.Topology == StorageTopologyDualWrite || prof.Topology == StorageTopologyReplicatedFailover {
		repID := strings.TrimSpace(prof.ReplicaProfileID)
		if repID == "" || repID == prof.ID {
			verr.Add("replica_profile_id", "This topology requires a different replica profile")
		} else if rep, ok := p.v9ProfileByID(prof.TenantID, repID); !ok {
			verr.Add("replica_profile_id", "Replica profile not found")
		} else if rep.Topology != StorageTopologyLocal && rep.Topology != "" {
			verr.Add("replica_profile_id", "Replica profiles must use the local (single-target) topology")
		}
	}
	if raw := strings.TrimSpace(prof.EncryptionKeyHex); raw != "" {
		if k, err := hex.DecodeString(raw); err != nil || len(k) != 32 {
			verr.Add("encryption_key_hex", "Encryption key must be 64 hex characters (AES-256)")
		}
	} else {
		k := make([]byte, 32)
		if _, err := rand.Read(k); err != nil {
			return StorageProfile{}, err
		}
		prof.EncryptionKeyHex = hex.EncodeToString(k)
	}
	if strings.TrimSpace(prof.KeyID) == "" {
		prof.KeyID = "k1"
	}
	prof.KeyID = v9SafeSegment(prof.KeyID)
	if verr.HasAny() {
		return StorageProfile{}, verr
	}
	now := time.Now().UTC()
	if prof.ID == "" {
		prof.ID = newRandomID("sp")
	}
	if hasExisting {
		prof.CreatedAt = existing.CreatedAt
		if prof.LastVerifiedAt.IsZero() {
			prof.LastVerifiedAt = existing.LastVerifiedAt
			prof.LastVerifyStatus = existing.LastVerifyStatus
		}
	} else {
		prof.CreatedAt = now
	}
	prof.UpdatedAt = now
	p.cms.mu.Lock()
	p.cms.ensureV9MapsLocked()
	if prof.IsDefault {
		for id, other := range p.cms.StorageProfiles {
			if id != prof.ID && other.IsDefault && other.TenantID == prof.TenantID {
				other.IsDefault = false
				p.cms.StorageProfiles[id] = other
			}
		}
	}
	p.cms.StorageProfiles[prof.ID] = prof
	err := p.cms.persistLocked()
	p.cms.mu.Unlock()
	if err != nil {
		return StorageProfile{}, err
	}
	if err := p.recordAudit(ctx, pr, "storage.profile.saved", "storage", prof.ID,
		fmt.Sprintf("Saved storage profile %q (%s/%s)", prof.Name, prof.Driver, prof.Topology),
		map[string]any{"driver": string(prof.Driver), "topology": string(prof.Topology), "encrypted": prof.Encrypted}); err != nil {
		return StorageProfile{}, err
	}
	return prof, nil
}

// ListStorageProfiles lists persisted profiles visible to tenantID, sorted by name (the built-in profile is not included).
func (p *Panel) ListStorageProfiles(tenantID string) []StorageProfile {
	p.cms.mu.RLock()
	out := make([]StorageProfile, 0, len(p.cms.StorageProfiles))
	for _, sp := range p.cms.StorageProfiles {
		if v9TenantVisible(sp.TenantID, tenantID) {
			out = append(out, sp)
		}
	}
	p.cms.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDefault != out[j].IsDefault {
			return out[i].IsDefault
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

// GetStorageProfile returns a profile by ID (BuiltinStorageProfileID resolves to the built-in profile).
func (p *Panel) GetStorageProfile(tenantID, id string) (StorageProfile, error) {
	if strings.TrimSpace(id) == "" {
		return StorageProfile{}, ErrNotFound
	}
	prof, ok := p.v9ProfileByID(tenantID, id)
	if !ok {
		return StorageProfile{}, ErrNotFound
	}
	return prof, nil
}

// DeleteStorageProfile deletes an unused profile. Profiles still referenced by media, versions, rules, replicas, or indexed objects are refused with ErrConflict.
func (p *Panel) DeleteStorageProfile(ctx context.Context, pr *Principal, id string) error {
	if err := p.checkCapability(ctx, pr, "storage.profile.delete", "storage", "manage_options"); err != nil {
		return err
	}
	tid := effectiveTenantID(pr, true)
	p.cms.mu.Lock()
	p.cms.ensureV9MapsLocked()
	prof, ok := p.cms.StorageProfiles[id]
	if !ok || !v9TenantVisible(prof.TenantID, tid) {
		p.cms.mu.Unlock()
		return ErrNotFound
	}
	var reasons []string
	for _, m := range p.cms.MediaMeta {
		if m.StorageProfileID == id {
			reasons = append(reasons, "media items")
			break
		}
	}
	for _, rule := range p.cms.StorageRoutingRules {
		if rule.TargetProfileID == id {
			reasons = append(reasons, "routing rule "+rule.Name)
		}
	}
	for _, other := range p.cms.StorageProfiles {
		if other.ID != id && other.ReplicaProfileID == id {
			reasons = append(reasons, "replica of "+other.Name)
		}
	}
	for _, rec := range p.cms.StorageObjects {
		if rec.ProfileID == id {
			reasons = append(reasons, "stored objects")
			break
		}
	}
	if len(reasons) > 0 {
		p.cms.mu.Unlock()
		return fmt.Errorf("%w: storage profile %q is still in use (%s); migrate or remove references first", ErrConflict, prof.Name, strings.Join(reasons, ", "))
	}
	delete(p.cms.StorageProfiles, id)
	err := p.cms.persistLocked()
	p.cms.mu.Unlock()
	if err != nil {
		return err
	}
	if hc := p.v9.existingHotCache(id); hc != nil {
		hc.clear()
	}
	return p.recordAudit(ctx, pr, "storage.profile.deleted", "storage", id, fmt.Sprintf("Deleted storage profile %q", prof.Name), nil)
}

// VerifyStorageProfile runs a live write/read/SHA-256/delete probe (SigV4 for s3) and records the outcome on the profile.
// A failed probe is reported in the result (OK=false) rather than as an error.
func (p *Panel) VerifyStorageProfile(ctx context.Context, pr *Principal, id string) (StorageProbeResult, error) {
	if err := p.checkCapability(ctx, pr, "storage.profile.verify", "storage", "manage_options"); err != nil {
		return StorageProbeResult{}, err
	}
	tid := effectiveTenantID(pr, true)
	prof, ok := p.v9ProfileByID(tid, id)
	if !ok {
		return StorageProbeResult{}, ErrNotFound
	}
	res := StorageProbeResult{ProfileID: prof.ID}
	start := time.Now()
	probeCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var probeErr error
	drv, err := p.v9DriverFor(prof)
	if err != nil {
		probeErr = err
	} else {
		if prof.Driver == StorageDriverBridge || prof.Driver == StorageDriverWebDAV {
			probeErr = drv.VerifyProfile(probeCtx, prof)
		}
		if probeErr == nil {
			res.VerifiedSHA256, probeErr = v9ProbeDriver(probeCtx, drv, prof)
		}
	}
	notes := []string{}
	if probeErr == nil && (prof.Encrypted || prof.EncryptionKeyHex != "") {
		master, mErr := p.v9MasterKey(prof)
		if mErr == nil {
			sealed, sErr := v9SealEnvelope(master, prof.KeyID, ".rawgo-probe/envelope", []byte(res.VerifiedSHA256))
			if sErr == nil {
				_, sErr = v9OpenEnvelope(master, ".rawgo-probe/envelope", sealed)
			}
			mErr = sErr
		}
		if mErr != nil {
			probeErr = fmt.Errorf("envelope self-test failed: %w", mErr)
		} else if prof.Encrypted {
			notes = append(notes, "AES-256-GCM envelope verified")
		}
	}
	if prof.Topology == StorageTopologyDualWrite || prof.Topology == StorageTopologyReplicatedFailover {
		if rep, ok := p.v9ReplicaProfile(prof); ok {
			if rdrv, dErr := p.v9DriverFor(rep); dErr == nil {
				if _, rErr := v9ProbeDriver(probeCtx, rdrv, rep); rErr != nil {
					if prof.Topology == StorageTopologyDualWrite && probeErr == nil {
						probeErr = fmt.Errorf("replica %q probe failed: %w", rep.Name, rErr)
					} else {
						notes = append(notes, "replica probe failed: "+rErr.Error())
					}
				} else {
					notes = append(notes, "replica "+rep.Name+" verified")
				}
			}
		}
	}
	res.LatencyMs = time.Since(start).Milliseconds()
	res.CheckedAt = time.Now().UTC()
	res.OK = probeErr == nil
	if res.OK {
		label := "Write/read/delete round-trip verified"
		if prof.Driver == StorageDriverS3 {
			label = "SigV4 (AWS4-HMAC-SHA256) write/read/delete round-trip verified"
		}
		res.Message = strings.Join(append([]string{label}, notes...), "; ")
	} else {
		res.Message = probeErr.Error()
		res.VerifiedSHA256 = ""
	}
	if prof.ID != BuiltinStorageProfileID {
		p.cms.mu.Lock()
		p.cms.ensureV9MapsLocked()
		if cur, exists := p.cms.StorageProfiles[prof.ID]; exists {
			cur.LastVerifiedAt = res.CheckedAt
			if res.OK {
				cur.LastVerifyStatus = "ok"
			} else {
				cur.LastVerifyStatus = "error: " + truncateRunes(res.Message, 180)
			}
			p.cms.StorageProfiles[prof.ID] = cur
			_ = p.cms.persistLocked()
		}
		p.cms.mu.Unlock()
	}
	if err := p.recordAudit(ctx, pr, "storage.profile.verified", "storage", prof.ID,
		fmt.Sprintf("Probed storage profile %q: ok=%v (%d ms)", prof.Name, res.OK, res.LatencyMs), nil); err != nil {
		return res, err
	}
	return res, nil
}

// ---------------------------------------------------------------------------
// Routing rules
// ---------------------------------------------------------------------------

// MediaMIMEGroup classifies a MIME type into image | video | audio | archive | document.
func MediaMIMEGroup(mimeType string) string {
	m := strings.ToLower(strings.TrimSpace(mimeType))
	switch {
	case strings.HasPrefix(m, "image/"):
		return "image"
	case strings.HasPrefix(m, "video/"):
		return "video"
	case strings.HasPrefix(m, "audio/"):
		return "audio"
	case m == "application/zip" || m == "application/x-gzip" || m == "application/gzip" || m == "application/x-tar" ||
		m == "application/x-7z-compressed" || m == "application/vnd.rar" || m == "application/x-rar-compressed":
		return "archive"
	}
	return "document"
}

func v9ValidVisibility(v string) bool {
	switch v {
	case "", "public", "private", "authenticated":
		return true
	}
	return false
}

// SaveStorageRoutingRule creates or updates a routing rule (manage_options).
func (p *Panel) SaveStorageRoutingRule(ctx context.Context, pr *Principal, rule StorageRoutingRule) (StorageRoutingRule, error) {
	if err := p.checkCapability(ctx, pr, "storage.rule.save", "storage", "manage_options"); err != nil {
		return StorageRoutingRule{}, err
	}
	verr := &ValidationError{}
	tid := effectiveTenantID(pr, true)
	if tid != "" {
		rule.TenantID = tid
	}
	rule.Name = strings.TrimSpace(rule.Name)
	rule.MIMEGroup = strings.ToLower(strings.TrimSpace(rule.MIMEGroup))
	switch rule.MIMEGroup {
	case "", "image", "video", "audio", "document", "archive":
	default:
		verr.Add("mime_group", "MIME group must be image, video, audio, document, archive, or empty")
	}
	rule.Visibility = strings.ToLower(strings.TrimSpace(rule.Visibility))
	if !v9ValidVisibility(rule.Visibility) {
		verr.Add("visibility", "Visibility must be public, private, authenticated, or empty")
	}
	rule.ContentType = strings.ToLower(v9ASCII(strings.TrimSpace(rule.ContentType)))
	if rule.MinSizeBytes < 0 {
		verr.Add("min_size_bytes", "Minimum size cannot be negative")
	}
	if strings.TrimSpace(rule.TargetProfileID) == "" {
		verr.Add("target_profile_id", "Target profile is required")
	} else if _, ok := p.v9ProfileByID(rule.TenantID, rule.TargetProfileID); !ok {
		verr.Add("target_profile_id", "Target profile not found")
	}
	if rule.FolderID != "" {
		if _, ok := p.v9Folder(rule.TenantID, rule.FolderID); !ok {
			verr.Add("folder_id", "Folder not found")
		}
	}
	if verr.HasAny() {
		return StorageRoutingRule{}, verr
	}
	if rule.Name == "" {
		parts := []string{}
		if rule.MIMEGroup != "" {
			parts = append(parts, rule.MIMEGroup)
		}
		if rule.MinSizeBytes > 0 {
			parts = append(parts, fmt.Sprintf("≥ %s", FormatStorageBytes(rule.MinSizeBytes)))
		}
		if len(parts) == 0 {
			parts = append(parts, "all uploads")
		}
		rule.Name = "Route " + strings.Join(parts, " ")
	}
	now := time.Now().UTC()
	p.cms.mu.Lock()
	p.cms.ensureV9MapsLocked()
	if rule.ID == "" {
		rule.ID = newRandomID("sr")
		rule.CreatedAt = now
	} else if prev, ok := p.cms.StorageRoutingRules[rule.ID]; ok {
		if !v9TenantVisible(prev.TenantID, rule.TenantID) {
			p.cms.mu.Unlock()
			return StorageRoutingRule{}, ErrNotFound
		}
		rule.CreatedAt = prev.CreatedAt
	} else {
		rule.CreatedAt = now
	}
	if rule.Priority == 0 {
		rule.Priority = 10
	}
	rule.UpdatedAt = now
	p.cms.StorageRoutingRules[rule.ID] = rule
	err := p.cms.persistLocked()
	p.cms.mu.Unlock()
	if err != nil {
		return StorageRoutingRule{}, err
	}
	if err := p.recordAudit(ctx, pr, "storage.rule.saved", "storage", rule.ID, fmt.Sprintf("Saved storage routing rule %q", rule.Name), nil); err != nil {
		return StorageRoutingRule{}, err
	}
	return rule, nil
}

// ListStorageRoutingRules returns rules visible to tenantID in evaluation order.
func (p *Panel) ListStorageRoutingRules(tenantID string) []StorageRoutingRule {
	p.cms.mu.RLock()
	out := make([]StorageRoutingRule, 0, len(p.cms.StorageRoutingRules))
	for _, r := range p.cms.StorageRoutingRules {
		if v9TenantVisible(r.TenantID, tenantID) {
			out = append(out, r)
		}
	}
	p.cms.mu.RUnlock()
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Priority != out[j].Priority {
			return out[i].Priority < out[j].Priority
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// DeleteStorageRoutingRule deletes a routing rule (manage_options).
func (p *Panel) DeleteStorageRoutingRule(ctx context.Context, pr *Principal, id string) error {
	if err := p.checkCapability(ctx, pr, "storage.rule.delete", "storage", "manage_options"); err != nil {
		return err
	}
	tid := effectiveTenantID(pr, true)
	p.cms.mu.Lock()
	p.cms.ensureV9MapsLocked()
	rule, ok := p.cms.StorageRoutingRules[id]
	if !ok || !v9TenantVisible(rule.TenantID, tid) {
		p.cms.mu.Unlock()
		return ErrNotFound
	}
	delete(p.cms.StorageRoutingRules, id)
	err := p.cms.persistLocked()
	p.cms.mu.Unlock()
	if err != nil {
		return err
	}
	return p.recordAudit(ctx, pr, "storage.rule.deleted", "storage", id, fmt.Sprintf("Deleted storage routing rule %q", rule.Name), nil)
}

func v9ContentTypeMatches(pattern, mimeType string) bool {
	pattern = strings.ToLower(strings.TrimSpace(pattern))
	m := strings.ToLower(strings.TrimSpace(mimeType))
	if pattern == "" || pattern == "*" || pattern == "*/*" {
		return true
	}
	if strings.HasSuffix(pattern, "/*") {
		return strings.HasPrefix(m, strings.TrimSuffix(pattern, "*"))
	}
	return pattern == m
}

// EvaluateStorageRoute returns the profile a new object should be written to (first matching rule, else the default profile, else the built-in profile).
func (p *Panel) EvaluateStorageRoute(tenantID string, in StorageRouteInput) StorageRouteDecision {
	group := MediaMIMEGroup(in.MIMEType)
	vis := strings.ToLower(strings.TrimSpace(in.Visibility))
	if vis == "" {
		vis = "public"
	}
	folders := p.v9FolderMap(tenantID)
	for _, rule := range p.ListStorageRoutingRules(tenantID) {
		if rule.MIMEGroup != "" && rule.MIMEGroup != group {
			continue
		}
		if rule.MinSizeBytes > 0 && in.SizeBytes < rule.MinSizeBytes {
			continue
		}
		if rule.Visibility != "" && rule.Visibility != vis {
			continue
		}
		if rule.ContentType != "" && !v9ContentTypeMatches(rule.ContentType, in.MIMEType) {
			continue
		}
		if rule.FolderID != "" && !v9FolderWithin(folders, in.FolderID, rule.FolderID) {
			continue
		}
		prof, ok := p.v9ProfileByID(tenantID, rule.TargetProfileID)
		if !ok {
			continue
		}
		return StorageRouteDecision{Profile: prof, Matched: true, RuleID: rule.ID, RuleName: rule.Name, ForceEncrypted: rule.ForceEncrypted}
	}
	if def, ok := p.v9DefaultProfile(tenantID); ok {
		return StorageRouteDecision{Profile: def}
	}
	return StorageRouteDecision{Profile: p.v9BuiltinProfile()}
}

// ---------------------------------------------------------------------------
// Media overlay, CDN resolution & storage-aware blob access
// ---------------------------------------------------------------------------

func v9MergeMediaOverlay(item MediaItem, m MediaExtendedMeta, ok bool) MediaItem {
	if item.Version == 0 {
		item.Version = 1
	}
	if item.Visibility == "" {
		item.Visibility = "public"
	}
	if !ok {
		return item
	}
	item.FolderID = m.FolderID
	item.StorageProfileID = m.StorageProfileID
	item.StorageKey = m.StorageKey
	if m.Visibility != "" {
		item.Visibility = m.Visibility
	}
	item.Offloaded = m.Offloaded
	item.Encrypted = m.Encrypted
	item.Deduplicated = m.Deduplicated
	if m.Version > 0 {
		item.Version = m.Version
	}
	if m.HasFocal || m.FocalX != 0 || m.FocalY != 0 {
		item.FocalX, item.FocalY = m.FocalX, m.FocalY
	}
	if m.PerceptualHash != "" {
		item.PerceptualHash = m.PerceptualHash
	}
	if len(m.Variants) > 0 {
		item.Variants = make(map[string]string, len(m.Variants))
		for k, v := range m.Variants {
			item.Variants[k] = v
		}
		if item.ThumbURL == "" {
			if t := m.Variants["thumb"]; t != "" {
				item.ThumbURL = t
			}
		}
	}
	if len(m.Tags) > 0 {
		item.Tags = slices.Clone(m.Tags)
	}
	if len(m.CustomFields) > 0 {
		item.CustomFields = cloneRecord(m.CustomFields)
		if ub, ok := m.CustomFields["uploaded_by"].(string); ok && strings.TrimSpace(ub) != "" {
			item.UploadedBy = strings.TrimSpace(ub)
		}
	}
	if len(m.TermIDs) > 0 {
		item.TermIDs = slices.Clone(m.TermIDs)
	}
	item.DownloadCount = m.DownloadCount
	if m.Filename != "" {
		item.Filename = m.Filename
	}
	if m.MIMEType != "" {
		item.MIMEType = m.MIMEType
	}
	if m.SizeBytes > 0 {
		item.SizeBytes = m.SizeBytes
	}
	if m.SHA256 != "" {
		item.SHA256 = m.SHA256
	}
	if m.Width > 0 && m.Height > 0 {
		item.Width, item.Height = m.Width, m.Height
	}
	return item
}

// ApplyMediaOverlay merges persisted V9 metadata (folder, storage, version, focal point, tags, ...) into item.
func (p *Panel) ApplyMediaOverlay(item MediaItem) MediaItem {
	if p == nil || p.cms == nil {
		return item
	}
	p.cms.mu.RLock()
	m, ok := p.cms.MediaMeta[item.ID]
	p.cms.mu.RUnlock()
	return v9MergeMediaOverlay(item, m, ok)
}

func (p *Panel) v9ApplyOverlays(items []MediaItem) []MediaItem {
	if p.cms == nil || len(items) == 0 {
		return items
	}
	out := make([]MediaItem, len(items))
	p.cms.mu.RLock()
	for i, it := range items {
		m, ok := p.cms.MediaMeta[it.ID]
		out[i] = v9MergeMediaOverlay(it, m, ok)
	}
	p.cms.mu.RUnlock()
	return out
}

func (p *Panel) v9Meta(id string) (MediaExtendedMeta, bool) {
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	m, ok := p.cms.MediaMeta[id]
	return m, ok
}

func (p *Panel) v9MutateMeta(item MediaItem, fn func(m *MediaExtendedMeta)) error {
	p.cms.mu.Lock()
	defer p.cms.mu.Unlock()
	p.cms.ensureV9MapsLocked()
	m, ok := p.cms.MediaMeta[item.ID]
	if !ok {
		m = MediaExtendedMeta{MediaID: item.ID, TenantID: item.TenantID, Version: 1}
	}
	fn(&m)
	m.UpdatedAt = time.Now().UTC()
	p.cms.MediaMeta[item.ID] = m
	return p.cms.persistLocked()
}

// GetMediaItem returns a media item with its V9 overlay applied.
func (p *Panel) GetMediaItem(ctx context.Context, tenantID, id string) (MediaItem, error) {
	item, _, err := p.media.Get(ctx, tenantID, id)
	if err != nil {
		return MediaItem{}, err
	}
	return p.ApplyMediaOverlay(item), nil
}

// ReadMediaBytes returns the current (possibly replaced, offloaded, encrypted) bytes for a media item, verified by SHA-256.
func (p *Panel) ReadMediaBytes(ctx context.Context, tenantID, id string) (MediaItem, []byte, error) {
	item, blob, err := p.media.Get(ctx, tenantID, id)
	if err != nil {
		return MediaItem{}, nil, err
	}
	m, ok := p.v9Meta(id)
	item = v9MergeMediaOverlay(item, m, ok)
	if ok && m.StorageKey != "" {
		owner := item.TenantID
		if owner == "" {
			owner = tenantID
		}
		prof, found := p.v9ProfileByID(owner, m.StorageProfileID)
		if !found {
			return item, nil, fmt.Errorf("%w: storage profile %q for media %s not found", ErrStorageUnavailable, m.StorageProfileID, id)
		}
		data, _, rErr := p.v9Read(ctx, prof, m.StorageKey)
		if rErr != nil {
			return item, nil, rErr
		}
		return item, data, nil
	}
	return item, blob, nil
}

// ResolveMediaPublicURL returns the delivery URL for a media item without rewriting stored content:
// a CDN URL when the item is public, unencrypted and stored on a profile with CDNBaseURL; otherwise <prefix>/dl/file/<id>.
func (p *Panel) ResolveMediaPublicURL(tenantID, mediaID string) string {
	item, _, err := p.media.Get(context.Background(), tenantID, mediaID)
	if err != nil {
		return ""
	}
	m, ok := p.v9Meta(mediaID)
	item = v9MergeMediaOverlay(item, m, ok)
	gated := p.prefix + "/dl/file/" + url.PathEscape(item.ID)
	if item.Visibility != "public" || item.Encrypted || !ok || m.StorageKey == "" {
		return gated
	}
	owner := item.TenantID
	if owner == "" {
		owner = tenantID
	}
	prof, found := p.v9ProfileByID(owner, m.StorageProfileID)
	if !found || strings.TrimSpace(prof.CDNBaseURL) == "" {
		return gated
	}
	return strings.TrimRight(prof.CDNBaseURL, "/") + "/" + v9S3Escape(v9JoinPrefix(prof.PathPrefix, m.StorageKey), false)
}

func v9MediaObjectKey(tenantID, mediaID string, version int, filename string) string {
	tseg := "_global"
	if strings.TrimSpace(tenantID) != "" {
		tseg = v9SafeSegment(tenantID)
	}
	name := v9SafeSegment(filepath.Base(filename))
	if name == "_" {
		name = "file.bin"
	}
	return fmt.Sprintf("media/%s/%s/v%d/%s", tseg, v9SafeSegment(mediaID), version, name)
}

// v9UploadOptions carries V9 placement hints for a freshly uploaded media item.
type v9UploadOptions struct {
	FolderID   string
	ProfileID  string
	Visibility string
}

// v9AfterMediaUpload persists V9 overlay fields for a new media item and routes its bytes to the selected storage profile.
func (p *Panel) v9AfterMediaUpload(ctx context.Context, item *MediaItem, raw []byte, opts v9UploadOptions) error {
	if p.cms == nil || item == nil {
		return nil
	}
	tid := item.TenantID
	folderID := strings.TrimSpace(opts.FolderID)
	if folderID == "" {
		folderID = strings.TrimSpace(item.FolderID)
	}
	if folderID != "" {
		f, ok := p.v9Folder(tid, folderID)
		if !ok || f.SmartFilter != "" {
			return fmt.Errorf("%w: media folder %q not found or not a static folder", ErrNotFound, folderID)
		}
	}
	vis := strings.ToLower(strings.TrimSpace(opts.Visibility))
	if vis == "" {
		vis = strings.ToLower(strings.TrimSpace(item.Visibility))
	}
	if !v9ValidVisibility(vis) {
		return &ValidationError{Errors: map[string][]string{"visibility": {"Visibility must be public, private, or authenticated"}}}
	}
	if vis == "" {
		vis = "public"
	}
	var target StorageProfile
	route := false
	forceEnc := false
	if pid := strings.TrimSpace(opts.ProfileID); pid != "" {
		prof, ok := p.v9ProfileByID(tid, pid)
		if !ok {
			return fmt.Errorf("%w: storage profile %q not found", ErrNotFound, pid)
		}
		target, route = prof, true
	} else {
		dec := p.EvaluateStorageRoute(tid, StorageRouteInput{MIMEType: item.MIMEType, SizeBytes: item.SizeBytes, Visibility: vis, FolderID: folderID})
		if dec.Matched || dec.Profile.ID != BuiltinStorageProfileID {
			target, route, forceEnc = dec.Profile, true, dec.ForceEncrypted
		}
	}
	var info StorageObjectInfo
	if route {
		var err error
		info, err = p.v9Put(ctx, target, v9MediaObjectKey(tid, item.ID, 1, item.Filename), raw, item.MIMEType,
			map[string]string{"rg-media-id": item.ID, "rg-version": "1"}, forceEnc)
		if err != nil {
			return err
		}
	}
	err := p.v9MutateMeta(*item, func(m *MediaExtendedMeta) {
		m.FolderID = folderID
		m.Visibility = vis
		if item.PerceptualHash != "" {
			m.PerceptualHash = item.PerceptualHash
		}
		if len(item.Variants) > 0 {
			m.Variants = item.Variants
		}
		if len(item.Tags) > 0 {
			m.Tags = v9CleanTags(item.Tags)
		}
		if item.FocalX != 0 || item.FocalY != 0 {
			m.FocalX, m.FocalY, m.HasFocal = v9ClampFocal(item.FocalX), v9ClampFocal(item.FocalY), true
		}
		if m.Version == 0 {
			m.Version = 1
		}
		if route {
			m.StorageProfileID = target.ID
			m.StorageKey = info.Key
			m.Encrypted = info.Encrypted
			m.Offloaded = target.IsRemote()
			m.Deduplicated = info.Metadata["deduplicated"] == "true"
		}
	})
	if err != nil {
		return err
	}
	if route && target.IsRemote() && target.RemoveLocalOnOffload {
		if rel, ok := p.media.(MediaBlobReleaser); ok {
			_ = rel.ReleaseMediaBlob(ctx, tid, item.ID)
		}
	}
	*item = p.ApplyMediaOverlay(*item)
	return nil
}

// v9PurgeMediaArtifacts removes the V9 overlay, versions, signed links and unreferenced objects of a deleted media item.
func (p *Panel) v9PurgeMediaArtifacts(ctx context.Context, mediaID string) {
	if p.cms == nil {
		return
	}
	type loc struct{ profileID, tenantID, key string }
	var locs []loc
	p.cms.mu.Lock()
	p.cms.ensureV9MapsLocked()
	if m, ok := p.cms.MediaMeta[mediaID]; ok && m.StorageKey != "" {
		locs = append(locs, loc{m.StorageProfileID, m.TenantID, m.StorageKey})
	}
	for _, v := range p.cms.MediaVersions[mediaID] {
		if v.StorageKey != "" {
			locs = append(locs, loc{v.StorageProfileID, "", v.StorageKey})
		}
	}
	delete(p.cms.MediaMeta, mediaID)
	delete(p.cms.MediaVersions, mediaID)
	for id, l := range p.cms.SignedDownloadLinks {
		if l.MediaID == mediaID {
			delete(p.cms.SignedDownloadLinks, id)
		}
	}
	for id, lib := range p.cms.DocumentLibraries {
		if idx := slices.Index(lib.MediaIDs, mediaID); idx >= 0 {
			lib.MediaIDs = slices.Delete(slices.Clone(lib.MediaIDs), idx, idx+1)
			p.cms.DocumentLibraries[id] = lib
		}
	}
	_ = p.cms.persistLocked()
	p.cms.mu.Unlock()
	seen := map[string]bool{}
	for _, l := range locs {
		k := l.profileID + "|" + l.key
		if seen[k] || p.v9LocationReferenced(l.profileID, l.key) {
			continue
		}
		seen[k] = true
		if prof, ok := p.v9ProfileByID(l.tenantID, l.profileID); ok {
			_ = p.v9Delete(ctx, prof, l.key)
		}
	}
}

func (p *Panel) v9LocationReferenced(profileID, key string) bool {
	if key == "" {
		return true
	}
	norm := func(id string) string {
		if id == "" {
			return BuiltinStorageProfileID
		}
		return id
	}
	pid := norm(profileID)
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	for _, m := range p.cms.MediaMeta {
		if m.StorageKey == key && norm(m.StorageProfileID) == pid {
			return true
		}
	}
	for _, vs := range p.cms.MediaVersions {
		for _, v := range vs {
			if v.StorageKey == key && norm(v.StorageProfileID) == pid {
				return true
			}
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Virtual folders & smart views
// ---------------------------------------------------------------------------

func v9ValidSmartFilter(s string) bool {
	switch s {
	case "", "unattached", "offloaded", "encrypted", "large", "deduplicated":
		return true
	}
	return false
}

func (p *Panel) v9Folder(tenantID, id string) (MediaFolder, bool) {
	if strings.TrimSpace(id) == "" {
		return MediaFolder{}, false
	}
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	f, ok := p.cms.MediaFolders[id]
	if !ok || !v9TenantVisible(f.TenantID, tenantID) {
		return MediaFolder{}, false
	}
	return f, true
}

func (p *Panel) v9FolderMap(tenantID string) map[string]MediaFolder {
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	out := make(map[string]MediaFolder, len(p.cms.MediaFolders))
	for id, f := range p.cms.MediaFolders {
		if v9TenantVisible(f.TenantID, tenantID) {
			out[id] = f
		}
	}
	return out
}

// v9FolderWithin reports whether folderID equals ancestorID or descends from it.
func v9FolderWithin(folders map[string]MediaFolder, folderID, ancestorID string) bool {
	cur := folderID
	for i := 0; cur != "" && i < 64; i++ {
		if cur == ancestorID {
			return true
		}
		cur = folders[cur].ParentID
	}
	return false
}

// v9FolderDescendants returns id plus all descendant folder IDs.
func v9FolderDescendants(folders map[string]MediaFolder, id string) map[string]bool {
	out := map[string]bool{id: true}
	for changed := true; changed; {
		changed = false
		for fid, f := range folders {
			if !out[fid] && out[f.ParentID] && f.ParentID != "" {
				out[fid] = true
				changed = true
			}
		}
	}
	return out
}

// FolderPath returns the breadcrumb (root → folder) for folderID.
func (p *Panel) FolderPath(tenantID, folderID string) []MediaFolder {
	folders := p.v9FolderMap(tenantID)
	var chain []MediaFolder
	cur := folderID
	for i := 0; cur != "" && i < 64; i++ {
		f, ok := folders[cur]
		if !ok {
			break
		}
		chain = append([]MediaFolder{f}, chain...)
		cur = f.ParentID
	}
	return chain
}

// SaveMediaFolder creates or updates a virtual folder (upload_files). Parent cycles are rejected.
func (p *Panel) SaveMediaFolder(ctx context.Context, pr *Principal, f MediaFolder) (MediaFolder, error) {
	if err := p.checkCapability(ctx, pr, "media.folder.save", "media", "upload_files"); err != nil {
		return MediaFolder{}, err
	}
	verr := &ValidationError{}
	tid := effectiveTenantID(pr, true)
	if tid != "" {
		f.TenantID = tid
	}
	f.Name = strings.TrimSpace(f.Name)
	if f.Name == "" || len([]rune(f.Name)) > 120 {
		verr.Add("name", "Folder name is required (max 120 characters)")
	}
	f.Description = truncateRunes(strings.TrimSpace(f.Description), 500)
	f.SmartFilter = strings.ToLower(strings.TrimSpace(f.SmartFilter))
	if !v9ValidSmartFilter(f.SmartFilter) {
		verr.Add("smart_filter", "Unsupported smart filter")
	}
	f.Color = strings.ToLower(strings.TrimSpace(f.Color))
	if f.Color != "" && !v9ValidHexColor(f.Color) {
		verr.Add("color", "Color must be a #rrggbb hex value")
	}
	f.ParentID = strings.TrimSpace(f.ParentID)
	folders := p.v9FolderMap(f.TenantID)
	if f.ID != "" {
		if prev, ok := folders[f.ID]; ok {
			f.CreatedAt = prev.CreatedAt
		} else if _, exists := p.v9FolderAny(f.ID); exists {
			return MediaFolder{}, ErrNotFound
		}
	}
	if f.ParentID != "" {
		parent, ok := folders[f.ParentID]
		if !ok {
			verr.Add("parent_id", "Parent folder not found")
		} else if parent.SmartFilter != "" {
			verr.Add("parent_id", "Smart views cannot contain folders")
		} else if f.ID != "" && (f.ParentID == f.ID || v9FolderWithin(folders, f.ParentID, f.ID)) {
			verr.Add("parent_id", "A folder cannot be moved inside itself or one of its descendants (cycle)")
		}
		depth := 1
		for cur := f.ParentID; cur != "" && depth < 64; cur = folders[cur].ParentID {
			depth++
		}
		if depth > 12 {
			verr.Add("parent_id", "Folder nesting is limited to 12 levels")
		}
	}
	if verr.HasAny() {
		return MediaFolder{}, verr
	}
	base := Slugify(f.Slug)
	if base == "" {
		base = Slugify(f.Name)
	}
	if base == "" {
		base = "folder"
	}
	slug := base
	for n := 2; ; n++ {
		clash := false
		for id, other := range folders {
			if id != f.ID && other.ParentID == f.ParentID && other.Slug == slug {
				clash = true
				break
			}
		}
		if !clash {
			break
		}
		slug = fmt.Sprintf("%s-%d", base, n)
	}
	f.Slug = slug
	now := time.Now().UTC()
	if f.ID == "" {
		f.ID = newRandomID("fld")
	}
	if f.CreatedAt.IsZero() {
		f.CreatedAt = now
	}
	f.UpdatedAt = now
	p.cms.mu.Lock()
	p.cms.ensureV9MapsLocked()
	p.cms.MediaFolders[f.ID] = f
	err := p.cms.persistLocked()
	p.cms.mu.Unlock()
	if err != nil {
		return MediaFolder{}, err
	}
	if err := p.recordAudit(ctx, pr, "media.folder.saved", "media", f.ID, fmt.Sprintf("Saved media folder %q", f.Name), nil); err != nil {
		return MediaFolder{}, err
	}
	p.v9Invalidate(f.TenantID, "/media-folders")
	return f, nil
}

func (p *Panel) v9FolderAny(id string) (MediaFolder, bool) {
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	f, ok := p.cms.MediaFolders[id]
	return f, ok
}

func v9ValidHexColor(c string) bool {
	if len(c) != 7 || c[0] != '#' {
		return false
	}
	_, err := hex.DecodeString(c[1:])
	return err == nil
}

// ListMediaFolders returns folders visible to tenantID in depth-first tree order.
func (p *Panel) ListMediaFolders(tenantID string) []MediaFolder {
	folders := p.v9FolderMap(tenantID)
	children := map[string][]MediaFolder{}
	for _, f := range folders {
		parent := f.ParentID
		if _, ok := folders[parent]; !ok {
			parent = ""
		}
		children[parent] = append(children[parent], f)
	}
	for k := range children {
		sort.Slice(children[k], func(i, j int) bool {
			if (children[k][i].SmartFilter == "") != (children[k][j].SmartFilter == "") {
				return children[k][i].SmartFilter == ""
			}
			return strings.ToLower(children[k][i].Name) < strings.ToLower(children[k][j].Name)
		})
	}
	out := make([]MediaFolder, 0, len(folders))
	var walk func(parent string, depth int)
	walk = func(parent string, depth int) {
		if depth > 64 {
			return
		}
		for _, f := range children[parent] {
			out = append(out, f)
			walk(f.ID, depth+1)
		}
	}
	walk("", 0)
	return out
}

// DeleteMediaFolder deletes a folder, re-parenting its child folders, media, libraries and rules to the folder's parent.
func (p *Panel) DeleteMediaFolder(ctx context.Context, pr *Principal, id string) error {
	if err := p.checkCapability(ctx, pr, "media.folder.delete", "media", "upload_files"); err != nil {
		return err
	}
	tid := effectiveTenantID(pr, true)
	p.cms.mu.Lock()
	p.cms.ensureV9MapsLocked()
	f, ok := p.cms.MediaFolders[id]
	if !ok || !v9TenantVisible(f.TenantID, tid) {
		p.cms.mu.Unlock()
		return ErrNotFound
	}
	moved := 0
	for cid, child := range p.cms.MediaFolders {
		if child.ParentID == id {
			child.ParentID = f.ParentID
			p.cms.MediaFolders[cid] = child
		}
	}
	for mid, m := range p.cms.MediaMeta {
		if m.FolderID == id {
			m.FolderID = f.ParentID
			p.cms.MediaMeta[mid] = m
			moved++
		}
	}
	for lid, lib := range p.cms.DocumentLibraries {
		if lib.FolderID == id {
			lib.FolderID = f.ParentID
			p.cms.DocumentLibraries[lid] = lib
		}
	}
	for rid, rule := range p.cms.StorageRoutingRules {
		if rule.FolderID == id {
			rule.FolderID = f.ParentID
			p.cms.StorageRoutingRules[rid] = rule
		}
	}
	delete(p.cms.MediaFolders, id)
	err := p.cms.persistLocked()
	p.cms.mu.Unlock()
	if err != nil {
		return err
	}
	p.v9Invalidate(f.TenantID, "/media-folders")
	return p.recordAudit(ctx, pr, "media.folder.deleted", "media", id, fmt.Sprintf("Deleted media folder %q (%d media re-parented)", f.Name, moved), nil)
}

// MoveMediaToFolder assigns media items to a static folder ("" = unfiled). Returns the number of moved items.
func (p *Panel) MoveMediaToFolder(ctx context.Context, pr *Principal, mediaIDs []string, folderID string) (int, error) {
	if err := p.checkCapability(ctx, pr, "media.folder.move", "media", "upload_files"); err != nil {
		return 0, err
	}
	tid := effectiveTenantID(pr, true)
	folderID = strings.TrimSpace(folderID)
	if folderID != "" {
		f, ok := p.v9Folder(tid, folderID)
		if !ok {
			return 0, ErrNotFound
		}
		if f.SmartFilter != "" {
			return 0, fmt.Errorf("%w: smart views are dynamic and cannot receive media", ErrConflict)
		}
	}
	moved := 0
	seen := map[string]bool{}
	for _, raw := range mediaIDs {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		item, _, err := p.media.Get(ctx, tid, id)
		if err != nil {
			return moved, err
		}
		if err := p.v9MutateMeta(item, func(m *MediaExtendedMeta) { m.FolderID = folderID }); err != nil {
			return moved, err
		}
		moved++
	}
	if moved > 0 {
		if err := p.recordAudit(ctx, pr, "media.moved", "media", folderID, fmt.Sprintf("Moved %d media item(s) to folder %q", moved, folderID), nil); err != nil {
			return moved, err
		}
		p.v9Invalidate(tid, "/media-folders")
	}
	return moved, nil
}

// v9MatchesSmartFilter evaluates a smart view against an overlay-applied item.
func v9MatchesSmartFilter(filter string, item MediaItem, usage int) bool {
	switch filter {
	case "unattached":
		return usage == 0
	case "offloaded":
		return item.Offloaded
	case "encrypted":
		return item.Encrypted
	case "large":
		return item.SizeBytes >= LargeMediaThresholdBytes
	case "deduplicated":
		return item.Deduplicated
	}
	return true
}

func (p *Panel) v9Invalidate(tenantID, rel string) {
	p.PublishRealtimeEvent(AdminRealtimeEvent{TenantID: tenantID, Topic: "admin", Type: "invalidate", URL: p.prefix + rel, Revalidate: true})
}

// ---------------------------------------------------------------------------
// Extended details (focal point, visibility, tags, perceptual hash, variants)
// ---------------------------------------------------------------------------

func v9ClampFocal(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 50
	}
	return math.Round(math.Max(0, math.Min(100, v))*10) / 10
}

func v9CleanTags(in []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, raw := range in {
		for _, part := range strings.Split(raw, ",") {
			t := truncateRunes(strings.TrimSpace(part), 48)
			k := strings.ToLower(t)
			if t == "" || seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, t)
			if len(out) >= 32 {
				return out
			}
		}
	}
	return out
}

func (p *Panel) v9CanEditMedia(pr *Principal, item MediaItem) error {
	if pr != nil && item.UploadedBy != "" && item.UploadedBy != pr.ID && !p.PrincipalHasCapability(pr, "delete_files") && !p.PrincipalHasCapability(pr, "edit_others_posts") {
		return fmt.Errorf("%w: cannot modify another user's uploaded media attachment", ErrForbidden)
	}
	return nil
}

// UpdateMediaExtendedDetails patches V9 media fields (focal point, folder, visibility, tags, perceptual hash, variants).
func (p *Panel) UpdateMediaExtendedDetails(ctx context.Context, pr *Principal, mediaID string, patch MediaExtendedPatch) (MediaItem, error) {
	if err := p.checkCapability(ctx, pr, "media.update", "media", "upload_files"); err != nil {
		return MediaItem{}, err
	}
	tid := effectiveTenantID(pr, true)
	item, _, err := p.media.Get(ctx, tid, mediaID)
	if err != nil {
		return MediaItem{}, err
	}
	if err := p.v9CanEditMedia(pr, item); err != nil {
		return MediaItem{}, err
	}
	verr := &ValidationError{}
	var folderID, vis, phash string
	if patch.FolderID != nil {
		folderID = strings.TrimSpace(*patch.FolderID)
		if folderID != "" {
			if f, ok := p.v9Folder(tid, folderID); !ok || f.SmartFilter != "" {
				verr.Add("folder_id", "Folder not found or not a static folder")
			}
		}
	}
	if patch.Visibility != nil {
		vis = strings.ToLower(strings.TrimSpace(*patch.Visibility))
		if vis == "" || !v9ValidVisibility(vis) {
			verr.Add("visibility", "Visibility must be public, private, or authenticated")
		}
	}
	if patch.PerceptualHash != nil {
		phash = strings.TrimSpace(*patch.PerceptualHash)
		if len(phash) > 128 || strings.ContainsFunc(phash, func(r rune) bool {
			return !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == ':' || r == '-' || r == '_')
		}) {
			verr.Add("perceptual_hash", "Perceptual hash must be ≤128 alphanumeric characters")
		}
	}
	var variants map[string]string
	if patch.Variants != nil {
		variants = map[string]string{}
		for k, v := range patch.Variants {
			key := Slugify(k)
			v = strings.TrimSpace(v)
			if key == "" || len(key) > 32 || v == "" || !IsSafeHrefOrSrc(v) {
				verr.Add("variants", fmt.Sprintf("Variant %q must have a slug name and a safe http(s) or relative URL", k))
				continue
			}
			variants[key] = v
		}
		if len(variants) > 16 {
			verr.Add("variants", "At most 16 variants are supported")
		}
	}
	if (patch.FocalX != nil) != (patch.FocalY != nil) {
		verr.Add("focal_x", "Both focal_x and focal_y are required")
	}
	if verr.HasAny() {
		return MediaItem{}, verr
	}
	if err := p.v9MutateMeta(item, func(m *MediaExtendedMeta) {
		if patch.FolderID != nil {
			m.FolderID = folderID
		}
		if patch.Visibility != nil {
			m.Visibility = vis
		}
		if patch.FocalX != nil && patch.FocalY != nil {
			m.FocalX, m.FocalY, m.HasFocal = v9ClampFocal(*patch.FocalX), v9ClampFocal(*patch.FocalY), true
		}
		if patch.Tags != nil {
			m.Tags = v9CleanTags(*patch.Tags)
		}
		if patch.PerceptualHash != nil {
			m.PerceptualHash = phash
		}
		if variants != nil {
			m.Variants = variants
		}
	}); err != nil {
		return MediaItem{}, err
	}
	updated := p.ApplyMediaOverlay(item)
	if err := p.recordAudit(ctx, pr, "media.updated", "media", mediaID, fmt.Sprintf("Updated extended details for %q", updated.Filename), nil); err != nil {
		return MediaItem{}, err
	}
	p.v9Invalidate(tid, "/media-folders")
	return updated, nil
}

// ---------------------------------------------------------------------------
// File versioning (replace & restore keep MediaID and every content reference intact)
// ---------------------------------------------------------------------------

func (p *Panel) v9EnsureHistoryLocked(item MediaItem, m MediaExtendedMeta, hasMeta bool) {
	if len(p.cms.MediaVersions[item.ID]) > 0 {
		return
	}
	v1 := MediaVersion{
		Version: 1, MediaID: item.ID, Filename: item.Filename, MIMEType: item.MIMEType, SizeBytes: item.SizeBytes, SHA256: item.SHA256,
		Width: item.Width, Height: item.Height, Note: "Original upload", UploadedBy: item.UploadedBy, CreatedAt: item.CreatedAt,
	}
	if hasMeta {
		v1.StorageProfileID, v1.StorageKey, v1.Encrypted = m.StorageProfileID, m.StorageKey, m.Encrypted
		if m.Version > 1 {
			v1.Version = m.Version
		}
	}
	p.cms.MediaVersions[item.ID] = []MediaVersion{v1}
}

// ListMediaVersions returns the version history (oldest first). Items never replaced report a synthesized v1.
func (p *Panel) ListMediaVersions(ctx context.Context, tenantID, mediaID string) ([]MediaVersion, error) {
	item, _, err := p.media.Get(ctx, tenantID, mediaID)
	if err != nil {
		return nil, err
	}
	p.cms.mu.RLock()
	vs := slices.Clone(p.cms.MediaVersions[mediaID])
	m, ok := p.cms.MediaMeta[mediaID]
	p.cms.mu.RUnlock()
	if len(vs) > 0 {
		return vs, nil
	}
	item = v9MergeMediaOverlay(item, m, ok)
	v1 := MediaVersion{Version: item.Version, MediaID: item.ID, Filename: item.Filename, MIMEType: item.MIMEType, SizeBytes: item.SizeBytes, SHA256: item.SHA256,
		Width: item.Width, Height: item.Height, StorageProfileID: item.StorageProfileID, StorageKey: item.StorageKey, Encrypted: item.Encrypted,
		Note: "Original upload", UploadedBy: item.UploadedBy, CreatedAt: item.CreatedAt}
	return []MediaVersion{v1}, nil
}

// ReplaceMediaFile uploads new bytes as the next version of mediaID. The MediaID, URL and every content reference stay intact.
func (p *Panel) ReplaceMediaFile(ctx context.Context, pr *Principal, mediaID, filename string, data []byte, note string) (MediaItem, error) {
	if err := p.checkCapability(ctx, pr, "media.replace", "media", "upload_files"); err != nil {
		return MediaItem{}, err
	}
	tid := effectiveTenantID(pr, true)
	base, _, err := p.media.Get(ctx, tid, mediaID)
	if err != nil {
		return MediaItem{}, err
	}
	if err := p.v9CanEditMedia(pr, base); err != nil {
		return MediaItem{}, err
	}
	if int64(len(data)) > p.maxUpBytes {
		return MediaItem{}, ErrPayloadTooLarge
	}
	mimeType, w, h, err := DetectAndValidateMediaMIME(filename, data, p.cfg.AllowedMediaMIMEs)
	if err != nil {
		return MediaItem{}, err
	}
	m, hasMeta := p.v9Meta(mediaID)
	current := v9MergeMediaOverlay(base, m, hasMeta)
	safeName := filepath.Base(strings.TrimSpace(filename))
	if safeName == "" || safeName == "." || safeName == "/" {
		safeName = current.Filename
	}
	p.cms.mu.RLock()
	next := max(len(p.cms.MediaVersions[mediaID]), current.Version) + 1
	if hist := p.cms.MediaVersions[mediaID]; len(hist) > 0 {
		next = max(next, hist[len(hist)-1].Version+1)
	}
	p.cms.mu.RUnlock()
	owner := base.TenantID
	dec := p.EvaluateStorageRoute(owner, StorageRouteInput{MIMEType: mimeType, SizeBytes: int64(len(data)), Visibility: current.Visibility, FolderID: current.FolderID})
	prof := dec.Profile
	info, err := p.v9Put(ctx, prof, v9MediaObjectKey(owner, mediaID, next, safeName), data, mimeType,
		map[string]string{"rg-media-id": mediaID, "rg-version": strconv.Itoa(next)}, dec.ForceEncrypted)
	if err != nil {
		return MediaItem{}, err
	}
	candidate := current
	candidate.Filename, candidate.MIMEType, candidate.SizeBytes, candidate.SHA256 = safeName, mimeType, int64(len(data)), info.SHA256
	candidate.Width, candidate.Height = w, h
	p.mu.RLock()
	hooks := slices.Clone(p.mediaHooks)
	p.mu.RUnlock()
	for _, fn := range hooks {
		if hErr := fn(ctx, &candidate, data); hErr != nil {
			if !p.v9LocationReferenced(prof.ID, info.Key) {
				_ = p.v9Delete(context.WithoutCancel(ctx), prof, info.Key)
			}
			return MediaItem{}, hErr
		}
	}
	actor := ""
	if pr != nil {
		actor = pr.ID
	}
	now := time.Now().UTC()
	p.cms.mu.Lock()
	p.cms.ensureV9MapsLocked()
	p.v9EnsureHistoryLocked(current, m, hasMeta)
	p.cms.MediaVersions[mediaID] = append(p.cms.MediaVersions[mediaID], MediaVersion{
		Version: next, MediaID: mediaID, Filename: safeName, MIMEType: mimeType, SizeBytes: int64(len(data)), SHA256: info.SHA256,
		Width: w, Height: h, StorageProfileID: prof.ID, StorageKey: info.Key, Encrypted: info.Encrypted,
		Note: truncateRunes(strings.TrimSpace(note), 280), UploadedBy: actor, CreatedAt: now,
	})
	cur, ok := p.cms.MediaMeta[mediaID]
	if !ok {
		cur = MediaExtendedMeta{MediaID: mediaID, TenantID: base.TenantID}
	}
	cur.Version, cur.Filename, cur.MIMEType, cur.SizeBytes, cur.SHA256 = next, safeName, mimeType, int64(len(data)), info.SHA256
	cur.Width, cur.Height = w, h
	cur.StorageProfileID, cur.StorageKey, cur.Encrypted = prof.ID, info.Key, info.Encrypted
	cur.Offloaded = prof.IsRemote()
	cur.Deduplicated = info.Metadata["deduplicated"] == "true"
	if candidate.PerceptualHash != "" {
		cur.PerceptualHash = candidate.PerceptualHash
	}
	if len(candidate.Variants) > 0 {
		cur.Variants = candidate.Variants
	}
	cur.UpdatedAt = now
	p.cms.MediaMeta[mediaID] = cur
	err = p.cms.persistLocked()
	p.cms.mu.Unlock()
	if err != nil {
		return MediaItem{}, err
	}
	updated := p.ApplyMediaOverlay(base)
	if err := p.recordAudit(ctx, pr, "media.replaced", "media", mediaID,
		fmt.Sprintf("Replaced %q with version v%d (%s, %d bytes)", updated.Filename, next, mimeType, len(data)),
		map[string]any{"sha256": info.SHA256, "version": next, "storage_profile_id": prof.ID}); err != nil {
		return MediaItem{}, err
	}
	p.v9Invalidate(base.TenantID, "/media-folders")
	return updated, nil
}

// RestoreMediaVersion rolls the media item back to an earlier version by appending a new version that references the
// older bytes (history stays immutable; MediaID and references are unchanged).
func (p *Panel) RestoreMediaVersion(ctx context.Context, pr *Principal, mediaID string, version int, note string) (MediaItem, error) {
	if err := p.checkCapability(ctx, pr, "media.restore_version", "media", "upload_files"); err != nil {
		return MediaItem{}, err
	}
	tid := effectiveTenantID(pr, true)
	base, _, err := p.media.Get(ctx, tid, mediaID)
	if err != nil {
		return MediaItem{}, err
	}
	if err := p.v9CanEditMedia(pr, base); err != nil {
		return MediaItem{}, err
	}
	actor := ""
	if pr != nil {
		actor = pr.ID
	}
	now := time.Now().UTC()
	p.cms.mu.Lock()
	p.cms.ensureV9MapsLocked()
	hist := p.cms.MediaVersions[mediaID]
	idx := slices.IndexFunc(hist, func(v MediaVersion) bool { return v.Version == version })
	if idx < 0 {
		p.cms.mu.Unlock()
		return MediaItem{}, fmt.Errorf("%w: version v%d of media %s", ErrNotFound, version, mediaID)
	}
	src := hist[idx]
	next := hist[len(hist)-1].Version + 1
	restored := src
	restored.Version = next
	restored.UploadedBy = actor
	restored.CreatedAt = now
	restored.Note = truncateRunes(strings.TrimSpace(note), 280)
	if restored.Note == "" {
		restored.Note = fmt.Sprintf("Restored from v%d", version)
	}
	p.cms.MediaVersions[mediaID] = append(hist, restored)
	cur, ok := p.cms.MediaMeta[mediaID]
	if !ok {
		cur = MediaExtendedMeta{MediaID: mediaID, TenantID: base.TenantID}
	}
	cur.Version, cur.Filename, cur.MIMEType, cur.SizeBytes, cur.SHA256 = next, src.Filename, src.MIMEType, src.SizeBytes, src.SHA256
	cur.Width, cur.Height = src.Width, src.Height
	cur.StorageProfileID, cur.StorageKey, cur.Encrypted = src.StorageProfileID, src.StorageKey, src.Encrypted
	cur.Offloaded = false
	if src.StorageKey != "" {
		if prof, found := p.cms.StorageProfiles[src.StorageProfileID]; found {
			cur.Offloaded = prof.IsRemote()
		}
	}
	cur.UpdatedAt = now
	p.cms.MediaMeta[mediaID] = cur
	err = p.cms.persistLocked()
	p.cms.mu.Unlock()
	if err != nil {
		return MediaItem{}, err
	}
	updated := p.ApplyMediaOverlay(base)
	if err := p.recordAudit(ctx, pr, "media.version_restored", "media", mediaID,
		fmt.Sprintf("Restored %q from v%d as v%d", updated.Filename, version, next), map[string]any{"from_version": version, "version": next}); err != nil {
		return MediaItem{}, err
	}
	p.v9Invalidate(base.TenantID, "/media-folders")
	return updated, nil
}

// ---------------------------------------------------------------------------
// Presigned (token-scoped) uploads
// ---------------------------------------------------------------------------

func (rt *v9StorageRuntime) sweepUploadsLocked(now time.Time) {
	for tok, u := range rt.uploads {
		if now.After(u.expiresAt) {
			u.data = nil
			delete(rt.uploads, tok)
		}
	}
}

func v9ContentTypeAllowed(ct string, allowed []string) bool {
	if len(allowed) == 0 {
		allowed = defaultAllowedMediaMIMEs
	}
	base := strings.ToLower(strings.TrimSpace(ct))
	if i := strings.IndexByte(base, ';'); i >= 0 {
		base = strings.TrimSpace(base[:i])
	}
	return slices.Contains(allowed, base)
}

// InitPresignedUpload issues a short-lived, single-use upload grant (PUT <prefix>/api/storage/presigned-upload/<token>).
// The grant URL targets the panel itself so strict CSP (connect-src 'self') browsers can use it; bytes are MIME-sniffed
// and size-bounded on receipt and committed by CompletePresignedUpload.
func (p *Panel) InitPresignedUpload(ctx context.Context, pr *Principal, req PresignedUploadRequest) (PresignedUploadGrant, error) {
	if err := p.checkCapability(ctx, pr, "media.upload", "media", "upload_files"); err != nil {
		return PresignedUploadGrant{}, err
	}
	tid := effectiveTenantID(pr, true)
	verr := &ValidationError{}
	name := filepath.Base(strings.TrimSpace(req.Filename))
	if name == "" || name == "." || name == "/" {
		verr.Add("filename", "Filename is required")
	}
	if req.SizeBytes <= 0 || req.SizeBytes > p.maxUpBytes {
		verr.Add("size_bytes", fmt.Sprintf("Size must be between 1 and %d bytes", p.maxUpBytes))
	}
	if !v9ContentTypeAllowed(req.ContentType, p.cfg.AllowedMediaMIMEs) {
		verr.Add("content_type", "Content type is not permitted")
	}
	if req.FolderID != "" {
		if f, ok := p.v9Folder(tid, req.FolderID); !ok || f.SmartFilter != "" {
			verr.Add("folder_id", "Folder not found or not a static folder")
		}
	}
	if req.StorageProfileID != "" {
		if _, ok := p.v9ProfileByID(tid, req.StorageProfileID); !ok {
			verr.Add("storage_profile_id", "Storage profile not found")
		}
	}
	vis := strings.ToLower(strings.TrimSpace(req.Visibility))
	if !v9ValidVisibility(vis) {
		verr.Add("visibility", "Visibility must be public, private, or authenticated")
	}
	if verr.HasAny() {
		return PresignedUploadGrant{}, verr
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return PresignedUploadGrant{}, err
	}
	token := "pup_" + hex.EncodeToString(raw)
	actor := ""
	if pr != nil {
		actor = pr.ID
	}
	now := time.Now().UTC()
	pend := &v9PendingUpload{token: token, actorID: actor, tenantID: tid, filename: name, ctype: req.ContentType, maxBytes: req.SizeBytes,
		folderID: req.FolderID, profileID: req.StorageProfileID, vis: vis, expiresAt: now.Add(v9PresignedUploadTTL)}
	p.v9.mu.Lock()
	p.v9.sweepUploadsLocked(now)
	if len(p.v9.uploads) >= v9MaxPendingUploads {
		p.v9.mu.Unlock()
		return PresignedUploadGrant{}, ErrOverloaded
	}
	p.v9.uploads[token] = pend
	p.v9.mu.Unlock()
	return PresignedUploadGrant{
		Token: token, UploadURL: p.prefix + "/api/storage/presigned-upload/" + token, Method: http.MethodPut,
		Headers: map[string]string{"Content-Type": req.ContentType}, ExpiresAt: pend.expiresAt, MaxBytes: req.SizeBytes,
		FolderID: req.FolderID, StorageProfileID: req.StorageProfileID,
	}, nil
}

// AcceptPresignedUpload stores the bytes of a PUT against a valid grant token (the token is the capability).
func (p *Panel) AcceptPresignedUpload(token string, body io.Reader) (int64, string, error) {
	now := time.Now().UTC()
	p.v9.mu.Lock()
	p.v9.sweepUploadsLocked(now)
	pend, ok := p.v9.uploads[strings.TrimSpace(token)]
	var limit int64
	if ok {
		limit = pend.maxBytes
	}
	p.v9.mu.Unlock()
	if !ok {
		return 0, "", ErrNotFound
	}
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return 0, "", err
	}
	if int64(len(data)) > limit {
		return 0, "", ErrPayloadTooLarge
	}
	if _, _, _, err := DetectAndValidateMediaMIME(pend.filename, data, p.cfg.AllowedMediaMIMEs); err != nil {
		return 0, "", err
	}
	p.v9.mu.Lock()
	if cur, still := p.v9.uploads[token]; still {
		cur.data = data
		cur.received = true
	} else {
		p.v9.mu.Unlock()
		return 0, "", ErrNotFound
	}
	p.v9.mu.Unlock()
	return int64(len(data)), v9SHA256Hex(data), nil
}

// CompletePresignedUpload commits uploaded bytes as a new MediaItem (MIME-validated, hooks, routing, folder, audit).
func (p *Panel) CompletePresignedUpload(ctx context.Context, pr *Principal, token string, details MediaUploadDetails) (MediaItem, error) {
	if err := p.checkCapability(ctx, pr, "media.upload", "media", "upload_files"); err != nil {
		return MediaItem{}, err
	}
	p.v9.mu.Lock()
	pend, ok := p.v9.uploads[strings.TrimSpace(token)]
	if ok && pr != nil && pend.actorID != "" && pend.actorID != pr.ID && !pr.IsSuperAdmin {
		ok = false
	}
	if ok && !pend.received {
		p.v9.mu.Unlock()
		return MediaItem{}, fmt.Errorf("%w: no bytes received for this upload grant yet", ErrConflict)
	}
	if ok {
		delete(p.v9.uploads, token)
	}
	p.v9.mu.Unlock()
	if !ok || time.Now().After(pend.expiresAt) {
		return MediaItem{}, ErrNotFound
	}
	item, err := p.media.Put(ctx, pend.tenantID, pend.filename, details.AltText, details.Caption, pend.actorID, pend.data)
	if err != nil {
		return MediaItem{}, err
	}
	if details.Title != "" || details.Description != "" {
		if ds, isDS := p.media.(DetailedMediaStore); isDS {
			if det, uErr := ds.UpdateDetails(ctx, pend.tenantID, item.ID, details.Title, details.AltText, details.Caption, details.Description); uErr == nil {
				item = det
			}
		}
	}
	p.mu.RLock()
	hooks := slices.Clone(p.mediaHooks)
	p.mu.RUnlock()
	for _, fn := range hooks {
		if hErr := fn(ctx, &item, pend.data); hErr != nil {
			_ = p.media.Delete(ctx, pend.tenantID, item.ID)
			return MediaItem{}, hErr
		}
	}
	if err := p.v9AfterMediaUpload(ctx, &item, pend.data, v9UploadOptions{FolderID: pend.folderID, ProfileID: pend.profileID, Visibility: pend.vis}); err != nil {
		_ = p.media.Delete(ctx, pend.tenantID, item.ID)
		p.v9PurgeMediaArtifacts(ctx, item.ID)
		return MediaItem{}, err
	}
	if err := p.recordAudit(ctx, pr, "media.uploaded", "media", item.ID,
		fmt.Sprintf("Completed presigned upload %s (%s, %d bytes)", item.Filename, item.MIMEType, item.SizeBytes),
		map[string]any{"sha256": item.SHA256, "mime_type": item.MIMEType}); err != nil {
		_ = p.media.Delete(ctx, pend.tenantID, item.ID)
		p.v9PurgeMediaArtifacts(ctx, item.ID)
		return MediaItem{}, err
	}
	return item, nil
}

// ---------------------------------------------------------------------------
// Maintenance jobs (bounded worker pool, cancellation, realtime progress)
// ---------------------------------------------------------------------------

func v9ValidMaintenanceAction(a string) bool {
	switch a {
	case "offload", "recall_to_local", "migrate_profile", "scrub_sha256", "evict_hot_cache":
		return true
	}
	return false
}

func (p *Panel) v9EmitStorageJob(tenantID, phase string, rep StorageMaintenanceReport, msg string) {
	state := "is-running"
	if phase == "complete" {
		state = "is-complete"
		if rep.Failed > 0 || len(rep.CorruptedIDs) > 0 {
			state = "is-warning"
		}
	}
	frag := fmt.Sprintf(`<span class="rg-storage-job-state %s" data-storage-job-phase="%s">%s</span>`, state, phase, htmlEscape(msg))
	p.PublishRealtimeEvent(AdminRealtimeEvent{
		TenantID: tenantID, Topic: "admin", Type: "storage_job", Target: "[data-storage-job-status]", Swap: phase,
		HTML: frag, URL: p.prefix + "/settings-storage", Revalidate: phase == "complete",
		ContentType: "storage_job", ContentID: rep.Action, Message: msg,
	})
}

func v9JobSummary(rep StorageMaintenanceReport) string {
	label := strings.ReplaceAll(rep.Action, "_", " ")
	s := fmt.Sprintf("%s: %d processed · %d succeeded · %d failed · %s transferred", label, rep.Processed, rep.Succeeded, rep.Failed, FormatStorageBytes(rep.BytesTransferred))
	if len(rep.CorruptedIDs) > 0 {
		s += fmt.Sprintf(" · %d corrupted", len(rep.CorruptedIDs))
	}
	return s
}

// v9RelocateMedia copies the current (and optionally historical) objects of a media item to target and repoints references.
func (p *Panel) v9RelocateMedia(ctx context.Context, item MediaItem, target StorageProfile, includeHistory bool, onlyFromProfile string, deleteSource bool) (int64, bool, error) {
	m, hasMeta := p.v9Meta(item.ID)
	cur := v9MergeMediaOverlay(item, m, hasMeta)
	type location struct{ profileID, key string }
	norm := func(id string) string {
		if id == "" {
			return BuiltinStorageProfileID
		}
		return id
	}
	srcCurrent := location{norm(m.StorageProfileID), m.StorageKey}
	if !hasMeta || m.StorageKey == "" {
		srcCurrent = location{"", ""}
	}
	locs := []location{srcCurrent}
	if includeHistory {
		p.cms.mu.RLock()
		for _, v := range p.cms.MediaVersions[item.ID] {
			l := location{norm(v.StorageProfileID), v.StorageKey}
			if v.StorageKey == "" {
				l = location{"", ""}
			}
			if !slices.Contains(locs, l) {
				locs = append(locs, l)
			}
		}
		p.cms.mu.RUnlock()
	}
	var moved int64
	changed := false
	remap := map[location]StorageObjectInfo{}
	for _, l := range locs {
		if onlyFromProfile != "" && l.profileID != onlyFromProfile {
			continue
		}
		if l.key != "" && l.profileID == target.ID {
			continue
		}
		var data []byte
		var err error
		version := cur.Version
		filename := cur.Filename
		mimeType := cur.MIMEType
		encrypted := false
		if l.key == "" {
			var blob []byte
			_, blob, err = p.media.Get(ctx, item.TenantID, item.ID)
			data = blob
			p.cms.mu.RLock()
			for _, v := range p.cms.MediaVersions[item.ID] {
				if v.StorageKey == "" {
					version, filename, mimeType = v.Version, v.Filename, v.MIMEType
					break
				}
			}
			p.cms.mu.RUnlock()
			if err == nil && len(data) == 0 {
				err = fmt.Errorf("%w: local blob for %s is empty (already released)", ErrStorageIntegrity, item.ID)
			}
		} else {
			src, ok := p.v9ProfileByID(item.TenantID, l.profileID)
			if !ok {
				return moved, changed, fmt.Errorf("%w: source profile %q", ErrNotFound, l.profileID)
			}
			var info StorageObjectInfo
			data, info, err = p.v9Read(ctx, src, l.key)
			encrypted = info.Encrypted
			p.cms.mu.RLock()
			for _, v := range p.cms.MediaVersions[item.ID] {
				if v.StorageKey == l.key {
					version, filename, mimeType = v.Version, v.Filename, v.MIMEType
					break
				}
			}
			p.cms.mu.RUnlock()
		}
		if err != nil {
			return moved, changed, err
		}
		info, err := p.v9Put(ctx, target, v9MediaObjectKey(item.TenantID, item.ID, version, filename), data, mimeType,
			map[string]string{"rg-media-id": item.ID, "rg-version": strconv.Itoa(version)}, encrypted && !target.Encrypted)
		if err != nil {
			return moved, changed, err
		}
		remap[l] = info
		moved += int64(len(data))
		changed = true
	}
	if !changed {
		return 0, false, nil
	}
	p.cms.mu.Lock()
	p.cms.ensureV9MapsLocked()
	meta, ok := p.cms.MediaMeta[item.ID]
	if !ok {
		meta = MediaExtendedMeta{MediaID: item.ID, TenantID: item.TenantID, Version: cur.Version}
	}
	curLoc := location{norm(meta.StorageProfileID), meta.StorageKey}
	if meta.StorageKey == "" {
		curLoc = location{"", ""}
	}
	if info, hit := remap[curLoc]; hit {
		meta.StorageProfileID, meta.StorageKey, meta.Encrypted = target.ID, info.Key, info.Encrypted
		meta.Offloaded = target.IsRemote()
		meta.Deduplicated = info.Metadata["deduplicated"] == "true"
		meta.UpdatedAt = time.Now().UTC()
		if meta.Filename == "" {
			meta.Filename, meta.MIMEType, meta.SizeBytes, meta.SHA256 = cur.Filename, cur.MIMEType, cur.SizeBytes, cur.SHA256
		}
	}
	p.cms.MediaMeta[item.ID] = meta
	hist := p.cms.MediaVersions[item.ID]
	if len(hist) == 0 {
		p.v9EnsureHistoryLocked(cur, m, hasMeta)
		hist = p.cms.MediaVersions[item.ID]
	}
	for i, v := range hist {
		l := location{norm(v.StorageProfileID), v.StorageKey}
		if v.StorageKey == "" {
			l = location{"", ""}
		}
		if info, hit := remap[l]; hit {
			hist[i].StorageProfileID, hist[i].StorageKey, hist[i].Encrypted = target.ID, info.Key, info.Encrypted
		}
	}
	p.cms.MediaVersions[item.ID] = hist
	_ = p.cms.persistLocked()
	p.cms.mu.Unlock()
	if deleteSource {
		for l := range remap {
			if l.key == "" {
				if rel, ok := p.media.(MediaBlobReleaser); ok {
					_ = rel.ReleaseMediaBlob(ctx, item.TenantID, item.ID)
				}
				continue
			}
			if !p.v9LocationReferenced(l.profileID, l.key) {
				if src, ok := p.v9ProfileByID(item.TenantID, l.profileID); ok {
					_ = p.v9Delete(ctx, src, l.key)
				}
			}
		}
	}
	return moved, true, nil
}

func (p *Panel) v9FirstRemoteProfile(tenantID string) (StorageProfile, bool) {
	for _, sp := range p.ListStorageProfiles(tenantID) {
		if sp.IsRemote() {
			return sp, true
		}
	}
	return StorageProfile{}, false
}

func (p *Panel) v9LocalTarget(tenantID string) StorageProfile {
	if def, ok := p.v9DefaultProfile(tenantID); ok && !def.IsRemote() {
		return def
	}
	return p.v9BuiltinProfile()
}

// RunStorageMaintenance runs a maintenance job synchronously with a bounded worker pool, honoring ctx cancellation, and
// publishes "storage_job" realtime events (start, progress, complete).
func (p *Panel) RunStorageMaintenance(ctx context.Context, pr *Principal, req StorageMaintenanceRequest) (StorageMaintenanceReport, error) {
	if err := p.checkCapability(ctx, pr, "storage.maintenance", "storage", "manage_options"); err != nil {
		return StorageMaintenanceReport{}, err
	}
	req.Action = strings.ToLower(strings.TrimSpace(req.Action))
	if !v9ValidMaintenanceAction(req.Action) {
		return StorageMaintenanceReport{}, &ValidationError{Errors: map[string][]string{"action": {"Unsupported maintenance action"}}}
	}
	tid := effectiveTenantID(pr, true)
	rep := StorageMaintenanceReport{Action: req.Action, StartedAt: time.Now().UTC(), CorruptedIDs: []string{}}
	p.v9EmitStorageJob(tid, "start", rep, "Started "+strings.ReplaceAll(req.Action, "_", " "))

	if req.Action == "evict_hot_cache" {
		var ids []string
		if req.SourceProfileID != "" {
			ids = []string{req.SourceProfileID}
		} else {
			for _, sp := range p.ListStorageProfiles(tid) {
				ids = append(ids, sp.ID)
			}
		}
		for _, id := range ids {
			if hc := p.v9.existingHotCache(id); hc != nil {
				n, sz := hc.clear()
				rep.Processed += n
				rep.Succeeded += n
				rep.BytesTransferred += sz
			}
		}
		rep.CompletedAt = time.Now().UTC()
		p.v9EmitStorageJob(tid, "complete", rep, v9JobSummary(rep))
		return rep, p.recordAudit(ctx, pr, "storage.maintenance", "storage", req.Action, v9JobSummary(rep), nil)
	}

	var target StorageProfile
	switch req.Action {
	case "offload":
		if req.TargetProfileID != "" {
			prof, ok := p.v9ProfileByID(tid, req.TargetProfileID)
			if !ok {
				return rep, fmt.Errorf("%w: target profile", ErrNotFound)
			}
			target = prof
		} else if prof, ok := p.v9FirstRemoteProfile(tid); ok {
			target = prof
		} else {
			return rep, &ValidationError{Errors: map[string][]string{"target_profile_id": {"No remote (s3/bridge/webdav) profile is configured to offload to"}}}
		}
	case "recall_to_local":
		if req.TargetProfileID != "" {
			prof, ok := p.v9ProfileByID(tid, req.TargetProfileID)
			if !ok || prof.IsRemote() {
				return rep, &ValidationError{Errors: map[string][]string{"target_profile_id": {"Recall target must be a local profile"}}}
			}
			target = prof
		} else {
			target = p.v9LocalTarget(tid)
		}
	case "migrate_profile":
		src, ok1 := p.v9ProfileByID(tid, req.SourceProfileID)
		dst, ok2 := p.v9ProfileByID(tid, req.TargetProfileID)
		if !ok1 || !ok2 || strings.TrimSpace(req.SourceProfileID) == "" || src.ID == dst.ID {
			return rep, &ValidationError{Errors: map[string][]string{"target_profile_id": {"Migration requires distinct, existing source and target profiles"}}}
		}
		target = dst
	}

	items, err := p.media.List(ctx, tid, "")
	if err != nil {
		return rep, err
	}
	if len(req.MediaIDs) > 0 {
		want := map[string]bool{}
		for _, id := range req.MediaIDs {
			want[strings.TrimSpace(id)] = true
		}
		items = slices.DeleteFunc(items, func(it MediaItem) bool { return !want[it.ID] })
	}
	conc := req.Concurrency
	if conc <= 0 {
		conc = 4
	}
	conc = min(conc, 16)

	var mu sync.Mutex
	work := make(chan MediaItem)
	var wg sync.WaitGroup
	total := len(items)
	for range conc {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for it := range work {
				var n int64
				var opErr error
				corrupted := false
				switch req.Action {
				case "offload":
					n, _, opErr = p.v9RelocateMedia(ctx, it, target, false, "", target.RemoveLocalOnOffload)
				case "recall_to_local":
					cur := p.ApplyMediaOverlay(it)
					if cur.Offloaded || (cur.StorageKey != "" && cur.StorageProfileID != target.ID && cur.StorageProfileID != "") {
						n, _, opErr = p.v9RelocateMedia(ctx, it, target, false, "", false)
					}
				case "migrate_profile":
					n, _, opErr = p.v9RelocateMedia(ctx, it, target, true, req.SourceProfileID, true)
				case "scrub_sha256":
					cur, data, rErr := p.ReadMediaBytes(ctx, it.TenantID, it.ID)
					if rErr != nil {
						if errors.Is(rErr, ErrStorageIntegrity) {
							corrupted = true
						} else {
							opErr = rErr
						}
					} else {
						n = int64(len(data))
						if cur.SHA256 != "" && v9SHA256Hex(data) != cur.SHA256 {
							corrupted = true
						}
					}
				}
				mu.Lock()
				rep.Processed++
				rep.BytesTransferred += n
				switch {
				case corrupted:
					rep.Failed++
					rep.CorruptedIDs = append(rep.CorruptedIDs, it.ID)
				case opErr != nil:
					rep.Failed++
					if len(rep.Errors) < 20 {
						rep.Errors = append(rep.Errors, it.ID+": "+opErr.Error())
					}
				default:
					rep.Succeeded++
				}
				snapshot := rep
				processed := rep.Processed
				mu.Unlock()
				if processed%10 == 0 && processed < total {
					p.v9EmitStorageJob(tid, "progress", snapshot, fmt.Sprintf("%s: %d / %d", strings.ReplaceAll(req.Action, "_", " "), processed, total))
				}
			}
		}()
	}
feed:
	for _, it := range items {
		select {
		case <-ctx.Done():
			break feed
		case work <- it:
		}
	}
	close(work)
	wg.Wait()
	sort.Strings(rep.CorruptedIDs)
	rep.CompletedAt = time.Now().UTC()
	summary := v9JobSummary(rep)
	if ctx.Err() != nil {
		summary += " (cancelled)"
	}
	p.v9EmitStorageJob(tid, "complete", rep, summary)
	if err := p.recordAudit(context.WithoutCancel(ctx), pr, "storage.maintenance", "storage", req.Action, summary,
		map[string]any{"processed": rep.Processed, "failed": rep.Failed, "bytes": rep.BytesTransferred}); err != nil {
		return rep, err
	}
	if ctx.Err() != nil {
		return rep, ctx.Err()
	}
	return rep, nil
}

// GetStorageUsageSummary aggregates object/byte usage per profile plus media storage statistics for tenantID.
func (p *Panel) GetStorageUsageSummary(ctx context.Context, tenantID string) StorageUsageSummary {
	sum := StorageUsageSummary{TenantID: tenantID, GeneratedAt: time.Now().UTC()}
	profiles := append([]StorageProfile{p.v9BuiltinProfile()}, p.ListStorageProfiles(tenantID)...)
	p.cms.mu.RLock()
	for _, sp := range profiles {
		u := StorageProfileUsage{ProfileID: sp.ID, Name: sp.Name, Driver: sp.Driver, Topology: sp.Topology, MaxBytesQuota: sp.MaxBytesQuota, MaxFilesQuota: sp.MaxFilesQuota}
		for _, rec := range p.cms.StorageObjects {
			if rec.ProfileID == sp.ID {
				u.Objects++
				u.Bytes += rec.SizeBytes
			}
		}
		if sp.MaxBytesQuota > 0 {
			u.PercentBytes = math.Round(float64(u.Bytes)/float64(sp.MaxBytesQuota)*1000) / 10
		}
		if sp.MaxFilesQuota > 0 {
			u.PercentFiles = math.Round(float64(u.Objects)/float64(sp.MaxFilesQuota)*1000) / 10
		}
		sum.Profiles = append(sum.Profiles, u)
		sum.TotalObjects += u.Objects
		sum.TotalBytes += u.Bytes
	}
	for _, m := range p.cms.MediaMeta {
		if !v9TenantVisible(m.TenantID, tenantID) {
			continue
		}
		if m.Offloaded {
			sum.OffloadedMedia++
		}
		if m.Encrypted {
			sum.EncryptedMedia++
		}
		if m.Deduplicated {
			sum.DeduplicatedMedia++
		}
		if m.Version > 1 {
			sum.VersionedMedia++
		}
	}
	for _, f := range p.cms.MediaFolders {
		if v9TenantVisible(f.TenantID, tenantID) {
			sum.FolderCount++
		}
	}
	for _, l := range p.cms.DocumentLibraries {
		if v9TenantVisible(l.TenantID, tenantID) {
			sum.LibraryCount++
		}
	}
	p.cms.mu.RUnlock()
	for i := range sum.Profiles {
		if hc := p.v9.existingHotCache(sum.Profiles[i].ProfileID); hc != nil {
			n, sz, hits, misses := hc.stats()
			sum.Profiles[i].HotCacheEntries, sum.Profiles[i].HotCacheBytes, sum.Profiles[i].HotCacheHits, sum.Profiles[i].HotCacheMisses = n, sz, hits, misses
		}
	}
	if items, err := p.media.List(ctx, tenantID, ""); err == nil {
		sum.MediaCount = len(items)
	}
	return sum
}

// FormatStorageBytes renders a byte count with binary units (B, KiB, MiB, GiB, TiB).
func FormatStorageBytes(n int64) string {
	if n < 1024 {
		return strconv.FormatInt(n, 10) + " B"
	}
	units := []string{"KiB", "MiB", "GiB", "TiB"}
	v := float64(n)
	i := -1
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	return strconv.FormatFloat(v, 'f', 1, 64) + " " + units[i]
}

// ---------------------------------------------------------------------------
// Document libraries, signed links & download logs
// ---------------------------------------------------------------------------

func v9ValidLibraryVisibility(v string) bool {
	switch v {
	case "public", "authenticated", "roles", "password", "signed_only":
		return true
	}
	return false
}

func (p *Panel) v9RequireAny(ctx context.Context, pr *Principal, action string, caps ...string) error {
	var last error
	for _, c := range caps {
		if err := p.checkCapability(ctx, pr, action, "document-libraries", c); err == nil {
			return nil
		} else {
			last = err
		}
	}
	return last
}

// SaveDocumentLibrary creates or updates a document library (manage_options or edit_others_posts).
// Set Password (write-only) to (re)hash the library password for Visibility "password".
func (p *Panel) SaveDocumentLibrary(ctx context.Context, pr *Principal, lib DocumentLibrary) (DocumentLibrary, error) {
	if err := p.v9RequireAny(ctx, pr, "doclib.save", "manage_options", "edit_others_posts"); err != nil {
		return DocumentLibrary{}, err
	}
	verr := &ValidationError{}
	tid := effectiveTenantID(pr, true)
	if tid != "" {
		lib.TenantID = tid
	}
	lib.Title = strings.TrimSpace(lib.Title)
	if lib.Title == "" || len([]rune(lib.Title)) > 160 {
		verr.Add("title", "Title is required (max 160 characters)")
	}
	lib.Description = truncateRunes(strings.TrimSpace(lib.Description), 2000)
	lib.Slug = Slugify(lib.Slug)
	if lib.Slug == "" {
		lib.Slug = Slugify(lib.Title)
	}
	if lib.Slug == "" || lib.Slug == "file" {
		verr.Add("slug", "A valid slug is required (\"file\" is reserved)")
	}
	lib.Layout = strings.ToLower(strings.TrimSpace(lib.Layout))
	if lib.Layout == "" {
		lib.Layout = "table"
	}
	if lib.Layout != "table" && lib.Layout != "cards" {
		verr.Add("layout", "Layout must be table or cards")
	}
	lib.Visibility = strings.ToLower(strings.TrimSpace(lib.Visibility))
	if lib.Visibility == "" {
		lib.Visibility = "public"
	}
	if !v9ValidLibraryVisibility(lib.Visibility) {
		verr.Add("visibility", "Visibility must be public, authenticated, roles, password, or signed_only")
	}
	var roles []string
	for _, r := range lib.AllowedRoles {
		for _, part := range strings.Split(r, ",") {
			if s := Slugify(part); s != "" && !slices.Contains(roles, s) {
				roles = append(roles, s)
			}
		}
	}
	lib.AllowedRoles = roles
	if lib.Visibility == "roles" && len(roles) == 0 {
		verr.Add("allowed_roles", "Select at least one role")
	}
	switch lib.SortBy {
	case "", "title", "size_bytes", "created_at", "download_count":
	default:
		verr.Add("sort_by", "Sort must be title, size_bytes, created_at, or download_count")
	}
	if lib.SortBy == "" {
		lib.SortBy = "title"
	}
	if lib.FolderID != "" {
		if f, ok := p.v9Folder(lib.TenantID, lib.FolderID); !ok || f.SmartFilter != "" {
			verr.Add("folder_id", "Folder not found or not a static folder")
		}
	}
	var mediaIDs []string
	for _, id := range lib.MediaIDs {
		id = strings.TrimSpace(id)
		if id == "" || slices.Contains(mediaIDs, id) {
			continue
		}
		if _, _, err := p.media.Get(ctx, lib.TenantID, id); err != nil {
			verr.Add("media_ids", fmt.Sprintf("Media %s not found", id))
			continue
		}
		mediaIDs = append(mediaIDs, id)
	}
	lib.MediaIDs = mediaIDs
	var existing DocumentLibrary
	hasExisting := false
	p.cms.mu.RLock()
	for id, other := range p.cms.DocumentLibraries {
		if id == lib.ID {
			existing, hasExisting = other, true
			continue
		}
		if other.Slug == lib.Slug && other.TenantID == lib.TenantID {
			verr.Add("slug", "Another library already uses this slug")
		}
	}
	p.cms.mu.RUnlock()
	if hasExisting && !v9TenantVisible(existing.TenantID, lib.TenantID) {
		return DocumentLibrary{}, ErrNotFound
	}
	if pw := lib.Password; pw != "" {
		h, err := HashAdminPassword(pw)
		if err != nil {
			verr.Add("password", err.Error())
		}
		lib.PasswordHash = h
	} else if hasExisting && lib.PasswordHash == "" {
		lib.PasswordHash = existing.PasswordHash
	}
	lib.Password = ""
	if lib.Visibility == "password" && lib.PasswordHash == "" {
		verr.Add("password", "Password-protected libraries need a password (min 8 characters)")
	}
	if verr.HasAny() {
		return DocumentLibrary{}, verr
	}
	now := time.Now().UTC()
	if lib.ID == "" || !hasExisting {
		if lib.ID == "" {
			lib.ID = newRandomID("dlib")
		}
		lib.CreatedAt = now
	} else {
		lib.CreatedAt = existing.CreatedAt
	}
	lib.UpdatedAt = now
	p.cms.mu.Lock()
	p.cms.ensureV9MapsLocked()
	p.cms.DocumentLibraries[lib.ID] = lib
	err := p.cms.persistLocked()
	p.cms.mu.Unlock()
	if err != nil {
		return DocumentLibrary{}, err
	}
	if err := p.recordAudit(ctx, pr, "doclib.saved", "document-libraries", lib.ID, fmt.Sprintf("Saved document library %q (%s)", lib.Title, lib.Visibility), nil); err != nil {
		return DocumentLibrary{}, err
	}
	p.v9Invalidate(lib.TenantID, "/document-libraries")
	return lib, nil
}

// ListDocumentLibraries lists libraries visible to tenantID sorted by title.
func (p *Panel) ListDocumentLibraries(tenantID string) []DocumentLibrary {
	p.cms.mu.RLock()
	out := make([]DocumentLibrary, 0, len(p.cms.DocumentLibraries))
	for _, l := range p.cms.DocumentLibraries {
		if v9TenantVisible(l.TenantID, tenantID) {
			out = append(out, l)
		}
	}
	p.cms.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Title) < strings.ToLower(out[j].Title) })
	return out
}

// GetDocumentLibrary returns a library by ID or slug.
func (p *Panel) GetDocumentLibrary(tenantID, idOrSlug string) (DocumentLibrary, error) {
	key := strings.TrimSpace(idOrSlug)
	if key == "" {
		return DocumentLibrary{}, ErrNotFound
	}
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	if l, ok := p.cms.DocumentLibraries[key]; ok && v9TenantVisible(l.TenantID, tenantID) {
		return l, nil
	}
	slug := Slugify(key)
	var fallback *DocumentLibrary
	for _, l := range p.cms.DocumentLibraries {
		if l.Slug != slug || !v9TenantVisible(l.TenantID, tenantID) {
			continue
		}
		if tenantID != "" && l.TenantID == tenantID {
			return l, nil
		}
		cp := l
		if fallback == nil || cp.CreatedAt.Before(fallback.CreatedAt) {
			fallback = &cp
		}
	}
	if fallback != nil {
		return *fallback, nil
	}
	return DocumentLibrary{}, ErrNotFound
}

// DeleteDocumentLibrary deletes a library (media files are not affected).
func (p *Panel) DeleteDocumentLibrary(ctx context.Context, pr *Principal, id string) error {
	if err := p.v9RequireAny(ctx, pr, "doclib.delete", "manage_options", "edit_others_posts"); err != nil {
		return err
	}
	tid := effectiveTenantID(pr, true)
	p.cms.mu.Lock()
	p.cms.ensureV9MapsLocked()
	lib, ok := p.cms.DocumentLibraries[id]
	if !ok || !v9TenantVisible(lib.TenantID, tid) {
		p.cms.mu.Unlock()
		return ErrNotFound
	}
	delete(p.cms.DocumentLibraries, id)
	err := p.cms.persistLocked()
	p.cms.mu.Unlock()
	if err != nil {
		return err
	}
	p.v9Invalidate(lib.TenantID, "/document-libraries")
	return p.recordAudit(ctx, pr, "doclib.deleted", "document-libraries", id, fmt.Sprintf("Deleted document library %q", lib.Title), nil)
}

func (p *Panel) v9LibraryContains(lib DocumentLibrary, item MediaItem, folders map[string]MediaFolder) bool {
	if slices.Contains(lib.MediaIDs, item.ID) {
		return true
	}
	if lib.FolderID == "" || item.FolderID == "" {
		return false
	}
	if item.FolderID == lib.FolderID {
		return true
	}
	return lib.IncludeSubfolders && v9FolderWithin(folders, item.FolderID, lib.FolderID)
}

// QueryDocumentLibraryItems resolves the files of a library (explicit MediaIDs ∪ folder contents), filtered and sorted.
// It performs no access control; HTTP delivery enforces library visibility before calling it.
func (p *Panel) QueryDocumentLibraryItems(ctx context.Context, tenantID, idOrSlug string, q DocumentLibraryQuery) (DocumentLibraryResult, error) {
	lib, err := p.GetDocumentLibrary(tenantID, idOrSlug)
	if err != nil {
		return DocumentLibraryResult{}, err
	}
	owner := lib.TenantID
	if owner == "" {
		owner = tenantID
	}
	all, err := p.media.List(ctx, owner, "")
	if err != nil {
		return DocumentLibraryResult{}, err
	}
	all = p.v9ApplyOverlays(all)
	folders := p.v9FolderMap(owner)
	needle := strings.ToLower(strings.TrimSpace(q.Search))
	sortBy := q.SortBy
	if sortBy == "" {
		sortBy = lib.SortBy
	}
	res := DocumentLibraryResult{Library: lib.Redacted(), Items: []DocumentLibraryItem{}, Query: DocumentLibraryQuery{Search: q.Search, SortBy: sortBy, Desc: q.Desc}}
	for _, it := range all {
		if !p.v9LibraryContains(lib, it, folders) {
			continue
		}
		if needle != "" {
			hay := strings.ToLower(strings.Join([]string{it.Title, it.Filename, it.Description, it.Caption, strings.Join(it.Tags, " ")}, " "))
			if !strings.Contains(hay, needle) {
				continue
			}
		}
		res.Items = append(res.Items, DocumentLibraryItem{
			Media: it, Version: it.Version, DownloadCount: it.DownloadCount,
			DownloadURL: p.prefix + "/dl/file/" + url.PathEscape(it.ID) + "?lib=" + url.QueryEscape(lib.Slug),
		})
	}
	title := func(it MediaItem) string {
		if it.Title != "" {
			return strings.ToLower(it.Title)
		}
		return strings.ToLower(it.Filename)
	}
	lessFn := func(a, b MediaItem) bool {
		switch sortBy {
		case "size_bytes":
			if a.SizeBytes != b.SizeBytes {
				return a.SizeBytes < b.SizeBytes
			}
		case "created_at":
			if !a.CreatedAt.Equal(b.CreatedAt) {
				return a.CreatedAt.Before(b.CreatedAt)
			}
		case "download_count":
			if a.DownloadCount != b.DownloadCount {
				return a.DownloadCount < b.DownloadCount
			}
		}
		return title(a) < title(b)
	}
	sort.SliceStable(res.Items, func(i, j int) bool {
		if q.Desc {
			return lessFn(res.Items[j].Media, res.Items[i].Media)
		}
		return lessFn(res.Items[i].Media, res.Items[j].Media)
	})
	res.Total = len(res.Items)
	return res, nil
}

func (p *Panel) v9SignLink(l SignedDownloadLink) string {
	mac := hmac.New(sha256.New, p.v9Secret("signed-download-links"))
	fmt.Fprintf(mac, "%s|%s|%s|%d", l.ID, l.MediaID, l.TenantID, l.ExpiresAt.Unix())
	return l.ID + "." + strconv.FormatInt(l.ExpiresAt.Unix(), 10) + "." + hex.EncodeToString(mac.Sum(nil))
}

// CreateSignedDownloadLink issues an expiring HMAC download link for mediaID (upload_files). maxDownloads 0 = unlimited.
func (p *Panel) CreateSignedDownloadLink(ctx context.Context, pr *Principal, mediaID, libraryID string, ttl time.Duration, maxDownloads int) (SignedDownloadLink, error) {
	if err := p.checkCapability(ctx, pr, "media.signed_link", "media", "upload_files"); err != nil {
		return SignedDownloadLink{}, err
	}
	tid := effectiveTenantID(pr, true)
	item, _, err := p.media.Get(ctx, tid, mediaID)
	if err != nil {
		return SignedDownloadLink{}, err
	}
	if libraryID != "" {
		lib, lErr := p.GetDocumentLibrary(tid, libraryID)
		if lErr != nil {
			return SignedDownloadLink{}, lErr
		}
		libraryID = lib.ID
	}
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	ttl = min(max(ttl, time.Minute), 30*24*time.Hour)
	if maxDownloads < 0 || maxDownloads > 10000 {
		return SignedDownloadLink{}, &ValidationError{Errors: map[string][]string{"max_downloads": {"Max downloads must be between 0 (unlimited) and 10000"}}}
	}
	actor := ""
	if pr != nil {
		actor = pr.ID
	}
	now := time.Now().UTC()
	link := SignedDownloadLink{ID: newRandomID("sdl"), TenantID: item.TenantID, MediaID: item.ID, LibraryID: libraryID,
		ExpiresAt: now.Add(ttl).Truncate(time.Second), MaxDownloads: maxDownloads, CreatedBy: actor, CreatedAt: now}
	link.Token = p.v9SignLink(link)
	link.URL = p.prefix + "/dl/file/" + url.PathEscape(item.ID) + "?token=" + url.QueryEscape(link.Token)
	p.cms.mu.Lock()
	p.cms.ensureV9MapsLocked()
	for id, old := range p.cms.SignedDownloadLinks {
		if now.After(old.ExpiresAt.Add(24 * time.Hour)) {
			delete(p.cms.SignedDownloadLinks, id)
		}
	}
	p.cms.SignedDownloadLinks[link.ID] = link
	err = p.cms.persistLocked()
	p.cms.mu.Unlock()
	if err != nil {
		return SignedDownloadLink{}, err
	}
	if err := p.recordAudit(ctx, pr, "media.signed_link.created", "media", item.ID,
		fmt.Sprintf("Created signed download link for %q (expires %s, max %d)", item.Filename, link.ExpiresAt.Format(time.RFC3339), maxDownloads), nil); err != nil {
		return SignedDownloadLink{}, err
	}
	return link, nil
}

// VerifySignedDownloadToken validates a signed link token (HMAC, expiry, media binding, remaining downloads).
func (p *Panel) VerifySignedDownloadToken(token, mediaID string) (SignedDownloadLink, error) {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 {
		return SignedDownloadLink{}, ErrSignedLinkInvalid
	}
	p.cms.mu.RLock()
	link, ok := p.cms.SignedDownloadLinks[parts[0]]
	p.cms.mu.RUnlock()
	if !ok {
		return SignedDownloadLink{}, ErrSignedLinkInvalid
	}
	if subtle.ConstantTimeCompare([]byte(p.v9SignLink(link)), []byte(strings.TrimSpace(token))) != 1 {
		return SignedDownloadLink{}, ErrSignedLinkInvalid
	}
	if mediaID != "" && link.MediaID != mediaID {
		return SignedDownloadLink{}, ErrSignedLinkInvalid
	}
	if time.Now().After(link.ExpiresAt) {
		return SignedDownloadLink{}, fmt.Errorf("%w: link expired at %s", ErrSignedLinkInvalid, link.ExpiresAt.Format(time.RFC3339))
	}
	if link.MaxDownloads > 0 && link.Downloads >= link.MaxDownloads {
		return SignedDownloadLink{}, fmt.Errorf("%w: download limit (%d) reached", ErrSignedLinkInvalid, link.MaxDownloads)
	}
	return link, nil
}

func (p *Panel) v9ConsumeSignedLink(id string) error {
	p.cms.mu.Lock()
	defer p.cms.mu.Unlock()
	p.cms.ensureV9MapsLocked()
	link, ok := p.cms.SignedDownloadLinks[id]
	if !ok || time.Now().After(link.ExpiresAt) || (link.MaxDownloads > 0 && link.Downloads >= link.MaxDownloads) {
		return ErrSignedLinkInvalid
	}
	link.Downloads++
	p.cms.SignedDownloadLinks[id] = link
	return p.cms.persistLocked()
}

// ListSignedDownloadLinks lists signed links for mediaID ("" = all) visible to tenantID, newest first.
func (p *Panel) ListSignedDownloadLinks(tenantID, mediaID string) []SignedDownloadLink {
	p.cms.mu.RLock()
	var out []SignedDownloadLink
	for _, l := range p.cms.SignedDownloadLinks {
		if v9TenantVisible(l.TenantID, tenantID) && (mediaID == "" || l.MediaID == mediaID) {
			out = append(out, l)
		}
	}
	p.cms.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

// RevokeSignedDownloadLink deletes a signed link so its token stops working immediately.
func (p *Panel) RevokeSignedDownloadLink(ctx context.Context, pr *Principal, id string) error {
	if err := p.checkCapability(ctx, pr, "media.signed_link", "media", "upload_files"); err != nil {
		return err
	}
	tid := effectiveTenantID(pr, true)
	p.cms.mu.Lock()
	p.cms.ensureV9MapsLocked()
	link, ok := p.cms.SignedDownloadLinks[id]
	if !ok || !v9TenantVisible(link.TenantID, tid) {
		p.cms.mu.Unlock()
		return ErrNotFound
	}
	delete(p.cms.SignedDownloadLinks, id)
	err := p.cms.persistLocked()
	p.cms.mu.Unlock()
	if err != nil {
		return err
	}
	return p.recordAudit(ctx, pr, "media.signed_link.revoked", "media", link.MediaID, "Revoked signed download link "+id, nil)
}

// v9RecordDownload appends a download log entry, increments DownloadCount, and records an audit frame.
func (p *Panel) v9RecordDownload(ctx context.Context, pr *Principal, item MediaItem, libraryID, mode, ip string) error {
	actor := ""
	if pr != nil {
		actor = pr.ID
	}
	entry := MediaDownloadLog{ID: newRandomID("dlg"), TenantID: item.TenantID, MediaID: item.ID, LibraryID: libraryID, Version: item.Version,
		ActorID: actor, IP: ip, DeliveryMode: mode, CreatedAt: time.Now().UTC()}
	p.cms.mu.Lock()
	p.cms.ensureV9MapsLocked()
	p.cms.MediaDownloadLogs = append(p.cms.MediaDownloadLogs, entry)
	if over := len(p.cms.MediaDownloadLogs) - v9MaxDownloadLogs; over > 0 {
		p.cms.MediaDownloadLogs = slices.Clone(p.cms.MediaDownloadLogs[over:])
	}
	m, ok := p.cms.MediaMeta[item.ID]
	if !ok {
		m = MediaExtendedMeta{MediaID: item.ID, TenantID: item.TenantID, Version: max(item.Version, 1)}
	}
	m.DownloadCount++
	m.UpdatedAt = entry.CreatedAt
	p.cms.MediaMeta[item.ID] = m
	err := p.cms.persistLocked()
	p.cms.mu.Unlock()
	if err != nil {
		return err
	}
	auditPr := pr
	if auditPr == nil && item.TenantID != "" {
		auditPr = &Principal{ID: "anonymous", TenantID: item.TenantID}
	}
	return p.recordAudit(ctx, auditPr, "media.downloaded", "media", item.ID,
		fmt.Sprintf("Delivered %q v%d via %s", item.Filename, item.Version, mode), map[string]any{"library_id": libraryID, "ip": ip})
}

// ListMediaDownloadLogs returns download logs (newest first) for mediaID ("" = all) in the caller's tenant.
func (p *Panel) ListMediaDownloadLogs(ctx context.Context, pr *Principal, mediaID string, limit int) ([]MediaDownloadLog, error) {
	if err := p.checkCapability(ctx, pr, "media.download_logs", "media", "upload_files"); err != nil {
		return nil, err
	}
	tid := effectiveTenantID(pr, true)
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	out := make([]MediaDownloadLog, 0, min(limit, len(p.cms.MediaDownloadLogs)))
	for i := len(p.cms.MediaDownloadLogs) - 1; i >= 0 && len(out) < limit; i-- {
		l := p.cms.MediaDownloadLogs[i]
		if v9TenantVisible(l.TenantID, tid) && (mediaID == "" || l.MediaID == mediaID) {
			out = append(out, l)
		}
	}
	return out, nil
}

// registerV9DocumentLibraryBlock registers the built-in "document_library" content block (attrs.library_slug).
func (p *Panel) registerV9DocumentLibraryBlock() {
	_ = p.RegisterCustomBlock(CustomBlockSpec{
		Type:  "document_library",
		Label: "Document Library",
		Render: func(ctx context.Context, blk ContentBlock) (string, error) {
			slug := ""
			if blk.Attrs != nil {
				slug = blk.Attrs["library_slug"]
			}
			if slug == "" {
				slug = blk.Text
			}
			return p.renderDocumentLibraryBlockHTML(ctx, slug), nil
		},
	})
}

func htmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&#34;", "'", "&#39;")
	return r.Replace(s)
}
