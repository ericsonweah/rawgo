// Package admin — V10 Enterprise Continuity, Staging & Edge Performance engine.
//
// Pillar 1: Merkle-verified (RFC 9162 domain-separated SHA-256) incremental backups shipped to any V9
// StorageProfile as content-addressed chunks, GFS retention, integrity probes, and an off-lock staged,
// atomically swapped restore with automatic safety checkpoints and one-step undo.
//
// Pillar 2: Copy-on-write staging sandboxes (cloned CMSState sharing V9 media/storage), a true 3-way
// structural diff (Base, Staging, Live) with conflict detection, selective promotion that never touches live
// operational data, live→staging rebase, and portable zip clone bundles with site-URL rewriting.
//
// Pillar 3: A 32-shard surrogate-key edge cache middleware with singleflight stampede protection,
// stale-while-revalidate, strong ETag/304, gzip negotiation, web-cache-deception guards, safe Core Web
// Vitals HTML hints, and automatic surgical tag invalidation driven by audited CMS mutations.
//
// Everything here uses only the Go standard library. An optional ContinuityEdgeBridge lets a composing
// application (e.g. RawGo MVC) attach attestation, an external cache tier, and an alternative line differ.
package admin

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ---------------------------------------------------------------------------
// Public contracts
// ---------------------------------------------------------------------------

// TextDiffHunk is one line of a line-oriented diff.
type TextDiffHunk struct {
	Op   string `json:"op"` // "equal" | "insert" | "delete"
	Line string `json:"line"`
}

// ContinuityEdgeBridge plugs optional external capabilities into V10. Every method is optional in spirit:
// return (nil, nil) / nil / 0 to defer to the built-in behaviour. DiffTextLines returning nil selects the
// built-in LCS line differ.
type ContinuityEdgeBridge interface {
	OnSnapshotCreated(ctx context.Context, snap BackupSnapshotManifest) (map[string]string, error)
	VerifySnapshotAttestation(ctx context.Context, snap BackupSnapshotManifest) error
	OnEdgeCacheStore(ctx context.Context, key string, entry EdgeCacheEntry) error
	OnEdgeCacheInvalidateTags(ctx context.Context, tags []string) (int, error)
	OnEdgeCachePurgeAll(ctx context.Context) error
	DiffTextLines(before, after string) []TextDiffHunk
}

// BackupSnapshotKind classifies why a snapshot was taken.
type BackupSnapshotKind string

const (
	BackupKindManual           BackupSnapshotKind = "manual"
	BackupKindScheduled        BackupSnapshotKind = "scheduled"
	BackupKindPreRestoreSafety BackupSnapshotKind = "pre_restore_safety"
	BackupKindPreMergeSafety   BackupSnapshotKind = "pre_merge_safety"
)

// BackupLeafDigest is one content-addressed leaf of a snapshot Merkle tree.
type BackupLeafDigest struct {
	Key              string `json:"key"`
	SHA256           string `json:"sha256"`
	SizeBytes        int64  `json:"size_bytes"`
	ReusedFromParent bool   `json:"reused_from_parent,omitempty"`
}

// BackupSnapshotManifest describes one incremental, Merkle-verified snapshot.
type BackupSnapshotManifest struct {
	ID                string             `json:"id"`
	TenantID          string             `json:"tenant_id,omitempty"`
	Label             string             `json:"label"`
	Note              string             `json:"note,omitempty"`
	Kind              BackupSnapshotKind `json:"kind"`
	ParentSnapshotID  string             `json:"parent_snapshot_id,omitempty"`
	StorageProfileID  string             `json:"storage_profile_id"`
	StoragePrefix     string             `json:"storage_prefix"`
	MerkleRoot        string             `json:"merkle_root"`
	TotalLeaves       int                `json:"total_leaves"`
	NewLeaves         int                `json:"new_leaves"`
	ReusedLeaves      int                `json:"reused_leaves"`
	LogicalBytes      int64              `json:"logical_bytes"`
	TransferredBytes  int64              `json:"transferred_bytes"`
	IncludeMediaBlobs bool               `json:"include_media_blobs,omitempty"`
	IncludeResources  bool               `json:"include_resources,omitempty"`
	Attestation       map[string]string  `json:"attestation,omitempty"`
	CreatedBy         string             `json:"created_by,omitempty"`
	CreatedAt         time.Time          `json:"created_at"`
	LastVerifiedAt    time.Time          `json:"last_verified_at,omitempty"`
	LastVerifyOK      bool               `json:"last_verify_ok,omitempty"`
	Leaves            []BackupLeafDigest `json:"leaves,omitempty"`
}

// BackupVerificationReport is the result of a full Merkle integrity probe against the storage profile.
type BackupVerificationReport struct {
	SnapshotID           string    `json:"snapshot_id"`
	OK                   bool      `json:"ok"`
	ComputedMerkleRoot   string    `json:"computed_merkle_root"`
	ExpectedMerkleRoot   string    `json:"expected_merkle_root"`
	VerifiedLeaves       int       `json:"verified_leaves"`
	MissingOrCorruptKeys []string  `json:"missing_or_corrupt_keys,omitempty"`
	AttestationOK        bool      `json:"attestation_ok"`
	Message              string    `json:"message"`
	CheckedAt            time.Time `json:"checked_at"`
}

// BackupCreateRequest configures CreateBackupSnapshot.
type BackupCreateRequest struct {
	Label             string             `json:"label"`
	Note              string             `json:"note,omitempty"`
	Kind              BackupSnapshotKind `json:"kind,omitempty"`
	StorageProfileID  string             `json:"storage_profile_id,omitempty"`
	ParentSnapshotID  string             `json:"parent_snapshot_id,omitempty"`
	IncludeMediaBlobs bool               `json:"include_media_blobs,omitempty"`
	IncludeResources  bool               `json:"include_resources,omitempty"`
}

// BackupRestoreOptions configures RestoreBackupSnapshot. When every Restore* flag is false, a full restore
// (all domains) is performed.
type BackupRestoreOptions struct {
	SnapshotID              string `json:"snapshot_id"`
	DryRun                  bool   `json:"dry_run,omitempty"`
	SkipSafetyCheckpoint    bool   `json:"skip_safety_checkpoint,omitempty"`
	RestoreContent          bool   `json:"restore_content,omitempty"`
	RestoreSchemasAndThemes bool   `json:"restore_schemas_and_themes,omitempty"`
	RestoreSettingsAndMenus bool   `json:"restore_settings_and_menus,omitempty"`
	RestoreMedia            bool   `json:"restore_media,omitempty"`
	RestoreResources        bool   `json:"restore_resources,omitempty"`
}

// BackupRestoreReport summarises a (dry-run or applied) restore, undo, or clone import.
type BackupRestoreReport struct {
	SnapshotID         string    `json:"snapshot_id"`
	SafetyCheckpointID string    `json:"safety_checkpoint_id,omitempty"`
	DryRun             bool      `json:"dry_run"`
	RestoredContent    int       `json:"restored_content"`
	RestoredMedia      int       `json:"restored_media"`
	RestoredResources  int       `json:"restored_resources"`
	SwapDurationMicros int64     `json:"swap_duration_micros"`
	CompletedAt        time.Time `json:"completed_at"`
}

// BackupRetentionPolicy is a grandfather-father-son retention policy. Zero values disable a tier; all zero
// disables retention entirely.
type BackupRetentionPolicy struct {
	KeepHourly        int    `json:"keep_hourly"`
	KeepDaily         int    `json:"keep_daily"`
	KeepWeekly        int    `json:"keep_weekly"`
	MaxTotalSnapshots int    `json:"max_total_snapshots"`
	TargetProfileID   string `json:"target_profile_id,omitempty"`
}

// StagingEnvironment is a copy-on-write sandbox of the live CMS state.
type StagingEnvironment struct {
	ID             string    `json:"id"`
	TenantID       string    `json:"tenant_id,omitempty"`
	Slug           string    `json:"slug"`
	Name           string    `json:"name"`
	Description    string    `json:"description,omitempty"`
	Status         string    `json:"status"` // active | promoted | archived
	BaseSnapshotID string    `json:"base_snapshot_id,omitempty"`
	CreatedBy      string    `json:"created_by,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
	PromotedAt     time.Time `json:"promoted_at,omitempty"`
}

// StagingEntityChange is one entity that differs between staging and its base.
type StagingEntityChange struct {
	EntityKey      string         `json:"entity_key"`
	Domain         string         `json:"domain"` // content | cpt_acf | theme | menu | settings
	Title          string         `json:"title"`
	ChangeType     string         `json:"change_type"` // added | modified | deleted
	Conflict       bool           `json:"conflict"`
	ConflictReason string         `json:"conflict_reason,omitempty"`
	Summary        string         `json:"summary,omitempty"`
	Hunks          []TextDiffHunk `json:"hunks,omitempty"`
}

// StagingDiffReport is the 3-way structural diff of a staging environment.
type StagingDiffReport struct {
	EnvID               string                `json:"env_id"`
	EnvName             string                `json:"env_name"`
	EnvSlug             string                `json:"env_slug"`
	BaseSnapshotID      string                `json:"base_snapshot_id,omitempty"`
	Changes             []StagingEntityChange `json:"changes"`
	AddedCount          int                   `json:"added_count"`
	ModifiedCount       int                   `json:"modified_count"`
	DeletedCount        int                   `json:"deleted_count"`
	ConflictCount       int                   `json:"conflict_count"`
	PreservedLiveCounts map[string]int        `json:"preserved_live_counts"`
}

// StagingPromoteRequest selects which staged entities to promote into production.
type StagingPromoteRequest struct {
	EnvID                       string   `json:"env_id"`
	EntityKeys                  []string `json:"entity_keys,omitempty"`
	AllowOverwriteConflicts     bool     `json:"allow_overwrite_conflicts,omitempty"`
	PreserveLiveOperationalData bool     `json:"preserve_live_operational_data"`
}

// StagingPromoteReport summarises a promotion.
type StagingPromoteReport struct {
	EnvID                    string    `json:"env_id"`
	SafetyCheckpointID       string    `json:"safety_checkpoint_id,omitempty"`
	AppliedCount             int       `json:"applied_count"`
	AppliedKeys              []string  `json:"applied_keys,omitempty"`
	SkippedConflicts         []string  `json:"skipped_conflicts,omitempty"`
	PreservedLiveComments    int       `json:"preserved_live_comments"`
	PreservedLiveUsers       int       `json:"preserved_live_users"`
	PreservedLiveSubmissions int       `json:"preserved_live_submissions"`
	PreservedLiveBookings    int       `json:"preserved_live_bookings"`
	CompletedAt              time.Time `json:"completed_at"`
}

// EdgePerformanceConfig configures the public edge cache middleware.
type EdgePerformanceConfig struct {
	Enabled                     bool     `json:"enabled"`
	DefaultTTLSeconds           int      `json:"default_ttl_seconds"`
	StaleWhileRevalidateSeconds int      `json:"stale_while_revalidate_seconds"`
	MaxEntries                  int      `json:"max_entries"`
	MaxBytes                    int64    `json:"max_bytes"`
	EnableGzip                  bool     `json:"enable_gzip"`
	EnableETag304               bool     `json:"enable_etag_304"`
	EnableCWVImageHints         bool     `json:"enable_cwv_image_hints"`
	EnableSpeculationPrefetch   bool     `json:"enable_speculation_prefetch"`
	BypassQueryParams           []string `json:"bypass_query_params,omitempty"`
}

// DefaultEdgePerformanceConfig returns the documented V10 defaults.
func DefaultEdgePerformanceConfig() EdgePerformanceConfig {
	return EdgePerformanceConfig{
		Enabled:                     true,
		DefaultTTLSeconds:           300,
		StaleWhileRevalidateSeconds: 60,
		MaxEntries:                  2048,
		MaxBytes:                    64 << 20,
		EnableGzip:                  true,
		EnableETag304:               true,
		EnableCWVImageHints:         true,
		EnableSpeculationPrefetch:   true,
	}
}

// EdgeCacheEntry is a stored edge cache response (passed to ContinuityEdgeBridge.OnEdgeCacheStore).
type EdgeCacheEntry struct {
	Key           string      `json:"key"`
	URL           string      `json:"url"`
	StatusCode    int         `json:"status_code"`
	ContentType   string      `json:"content_type"`
	Bytes         int64       `json:"bytes"`
	ETag          string      `json:"etag"`
	SurrogateKeys []string    `json:"surrogate_keys,omitempty"`
	Hits          int64       `json:"hits"`
	RenderMicros  int64       `json:"render_micros"`
	ExpiresAt     time.Time   `json:"expires_at"`
	StaleUntil    time.Time   `json:"stale_until"`
	Header        http.Header `json:"header,omitempty"`
	Body          []byte      `json:"-"`
}

// EdgeCacheEntrySummary is the telemetry view of an entry.
type EdgeCacheEntrySummary struct {
	Key           string    `json:"key"`
	URL           string    `json:"url"`
	StatusCode    int       `json:"status_code"`
	ContentType   string    `json:"content_type"`
	Bytes         int64     `json:"bytes"`
	ETag          string    `json:"etag"`
	SurrogateKeys []string  `json:"surrogate_keys,omitempty"`
	Hits          int64     `json:"hits"`
	RenderMicros  int64     `json:"render_micros"`
	ExpiresAt     time.Time `json:"expires_at"`
	StaleUntil    time.Time `json:"stale_until"`
}

// EdgeCacheStats is the operational telemetry of the edge cache.
type EdgeCacheStats struct {
	Enabled          bool                    `json:"enabled"`
	Entries          int                     `json:"entries"`
	BytesUsed        int64                   `json:"bytes_used"`
	MaxBytes         int64                   `json:"max_bytes"`
	Hits             int64                   `json:"hits"`
	Misses           int64                   `json:"misses"`
	StaleHits        int64                   `json:"stale_hits"`
	CoalescedWaiters int64                   `json:"coalesced_waiters"`
	BypassedUnsafe   int64                   `json:"bypassed_unsafe"`
	Invalidations    int64                   `json:"invalidations"`
	HitRatio         float64                 `json:"hit_ratio"`
	P50LatencyMicros int64                   `json:"p50_latency_micros"`
	P95LatencyMicros int64                   `json:"p95_latency_micros"`
	P99LatencyMicros int64                   `json:"p99_latency_micros"`
	TopEntries       []EdgeCacheEntrySummary `json:"top_entries"`
	TagCounts        map[string]int          `json:"tag_counts"`
}

// CacheWarmReport summarises a cache warming crawl.
type CacheWarmReport struct {
	URLsCrawled int   `json:"urls_crawled"`
	Warmed      int   `json:"warmed"`
	Skipped     int   `json:"skipped"`
	DurationMs  int64 `json:"duration_ms"`
}

// ErrBackupIntegrity reports a snapshot whose leaves or Merkle root failed verification.
var ErrBackupIntegrity = errors.New("admin: backup snapshot failed Merkle integrity verification")

// ---------------------------------------------------------------------------
// Runtime state (explicitly owned by *Panel; no goroutines are started on construction)
// ---------------------------------------------------------------------------

const (
	v10EnvCookieName  = "rawgo_admin_env"
	v10Workers        = 8
	v10MaxBundleBytes = 1 << 30
	v10MaxHunkLines   = 400
	v10LCSCellBudget  = 4_000_000
)

type v10UndoRecord struct {
	SnapshotID         string               `json:"snapshot_id"`
	SafetyCheckpointID string               `json:"safety_checkpoint_id"`
	Options            BackupRestoreOptions `json:"options"`
	At                 time.Time            `json:"at"`
}

type v10PersistedState struct {
	Snapshots   map[string]BackupSnapshotManifest `json:"snapshots"`
	Retention   map[string]BackupRetentionPolicy  `json:"retention"`
	Staging     map[string]StagingEnvironment     `json:"staging"`
	EdgeConfig  map[string]EdgePerformanceConfig  `json:"edge_config"`
	LastRestore map[string]v10UndoRecord          `json:"last_restore"`
}

type v10Runtime struct {
	mu        sync.RWMutex
	dataDir   string
	bridge    ContinuityEdgeBridge
	st        v10PersistedState
	bases     map[string]map[string][]byte // envID -> leaf key -> base value
	children  map[string]*Panel
	restoreMu sync.Mutex // serializes restore / promote / import / sync swaps
	edge      *edgeCache
	warm      http.Handler
	jobMu     sync.Mutex
	jobs      map[string]v10JobStatus // job kind -> last status message
	jobSeq    uint64
}

type v10JobStatus struct {
	msg string
	seq uint64
}

func newV10Runtime(dataDir string, bridge ContinuityEdgeBridge) *v10Runtime {
	rt := &v10Runtime{
		dataDir:  strings.TrimSpace(dataDir),
		bridge:   bridge,
		bases:    make(map[string]map[string][]byte),
		children: make(map[string]*Panel),
		edge:     newEdgeCache(),
		jobs:     make(map[string]v10JobStatus),
	}
	rt.st = v10PersistedState{
		Snapshots:   make(map[string]BackupSnapshotManifest),
		Retention:   make(map[string]BackupRetentionPolicy),
		Staging:     make(map[string]StagingEnvironment),
		EdgeConfig:  make(map[string]EdgePerformanceConfig),
		LastRestore: make(map[string]v10UndoRecord),
	}
	if rt.dataDir != "" {
		if raw, err := os.ReadFile(rt.statePath()); err == nil && len(bytes.TrimSpace(raw)) > 0 {
			var st v10PersistedState
			if json.Unmarshal(raw, &st) == nil {
				if st.Snapshots != nil {
					rt.st.Snapshots = st.Snapshots
				}
				if st.Retention != nil {
					rt.st.Retention = st.Retention
				}
				if st.Staging != nil {
					rt.st.Staging = st.Staging
				}
				if st.EdgeConfig != nil {
					rt.st.EdgeConfig = st.EdgeConfig
				}
				if st.LastRestore != nil {
					rt.st.LastRestore = st.LastRestore
				}
			}
		}
		for id := range rt.st.Staging {
			if raw, err := os.ReadFile(rt.basePath(id)); err == nil {
				var base map[string][]byte
				if json.Unmarshal(raw, &base) == nil {
					rt.bases[id] = base
				}
			}
		}
	}
	return rt
}

func (rt *v10Runtime) statePath() string { return filepath.Join(rt.dataDir, "v10_continuity.json") }
func (rt *v10Runtime) envDir(id string) string {
	return filepath.Join(rt.dataDir, "staging", v9SafeSegment(id))
}
func (rt *v10Runtime) basePath(id string) string { return filepath.Join(rt.envDir(id), "base.json") }

// persistLocked writes the registry atomically. Caller holds rt.mu (read or write).
func (rt *v10Runtime) persistLocked() error {
	if rt.dataDir == "" {
		return nil
	}
	raw, err := json.MarshalIndent(rt.st, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(rt.statePath(), raw, 0o600)
}

func (rt *v10Runtime) persistBase(id string, base map[string][]byte) error {
	if rt.dataDir == "" {
		return nil
	}
	if err := os.MkdirAll(rt.envDir(id), 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(base)
	if err != nil {
		return err
	}
	return writeFileAtomic(rt.basePath(id), raw, 0o600)
}

func (rt *v10Runtime) getBridge() ContinuityEdgeBridge {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	return rt.bridge
}

// v10root returns the live production panel (a staging child delegates to its parent).
func (p *Panel) v10root() *Panel {
	if p != nil && p.v10parent != nil {
		return p.v10parent
	}
	return p
}

// SetContinuityEdgeBridge installs (or clears with nil) the optional ContinuityEdgeBridge.
func (p *Panel) SetContinuityEdgeBridge(b ContinuityEdgeBridge) {
	if p == nil || p.v10 == nil {
		return
	}
	p.v10.mu.Lock()
	p.v10.bridge = b
	p.v10.mu.Unlock()
}

// ContinuityEdgeBridgeConfigured reports whether an external ContinuityEdgeBridge is installed.
func (p *Panel) ContinuityEdgeBridgeConfigured() bool {
	return p != nil && p.v10 != nil && p.v10.getBridge() != nil
}

// IsStagingPanel reports whether p is a staging sandbox view (returned by StagingPanel) and its slug.
func (p *Panel) IsStagingPanel() (string, bool) {
	if p == nil || p.v10parent == nil {
		return "", false
	}
	return p.v10envSlug, true
}

func (p *Panel) v10SetJob(kind, msg string) {
	p.v10.jobMu.Lock()
	p.v10.jobSeq++
	p.v10.jobs[kind] = v10JobStatus{msg: msg, seq: p.v10.jobSeq}
	p.v10.jobMu.Unlock()
}

// v10LastJob returns the most recent continuity job among kinds (any kind when none match or none given).
func (p *Panel) v10LastJob(kinds ...string) (string, string) {
	p.v10.jobMu.Lock()
	defer p.v10.jobMu.Unlock()
	pick := func(filter []string) (string, string) {
		var bestKind string
		var best v10JobStatus
		for k, j := range p.v10.jobs {
			if len(filter) > 0 && !slices.Contains(filter, k) {
				continue
			}
			if j.seq > best.seq {
				bestKind, best = k, j
			}
		}
		return bestKind, best.msg
	}
	if len(kinds) > 0 {
		if k, m := pick(kinds); k != "" {
			return k, m
		}
	}
	return pick(nil)
}

// v10EmitJob publishes a continuity_job realtime event (SSE) and remembers the status line.
func (p *Panel) v10EmitJob(pr *Principal, kind, msg string) {
	root := p.v10root()
	root.v10SetJob(kind, msg)
	ev := AdminRealtimeEvent{Topic: "admin", Type: "continuity_job", ContentID: kind, Target: "[data-continuity-job-status]", Message: msg}
	if pr != nil {
		ev.TenantID, ev.ActorID, ev.ActorName = pr.TenantID, pr.ID, pr.Name
	}
	root.PublishRealtimeEvent(ev)
}

func v10Actor(pr *Principal) string {
	if pr == nil || pr.ID == "" {
		return "system"
	}
	return pr.ID
}

// ---------------------------------------------------------------------------
// RFC 9162 Merkle tree (0x00 leaf / 0x01 interior domain separation)
// ---------------------------------------------------------------------------

func v10LeafHash(d BackupLeafDigest) [32]byte {
	h := sha256.New()
	h.Write([]byte{0x00})
	h.Write([]byte(d.Key))
	h.Write([]byte{0x00})
	h.Write([]byte(d.SHA256))
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

func v10MTH(hs [][32]byte) [32]byte {
	switch len(hs) {
	case 0:
		return sha256.Sum256(nil)
	case 1:
		return hs[0]
	}
	k := 1
	for k<<1 < len(hs) {
		k <<= 1
	}
	l, r := v10MTH(hs[:k]), v10MTH(hs[k:])
	buf := make([]byte, 0, 65)
	buf = append(buf, 0x01)
	buf = append(buf, l[:]...)
	buf = append(buf, r[:]...)
	return sha256.Sum256(buf)
}

// ComputeBackupMerkleRoot returns the RFC 9162 Merkle Tree Hash (hex) over leaves sorted by Key, where each
// leaf hash is SHA-256(0x00 || key || 0x00 || sha256hex) and interior nodes SHA-256(0x01 || left || right).
func ComputeBackupMerkleRoot(leaves []BackupLeafDigest) string {
	sorted := slices.Clone(leaves)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Key < sorted[j].Key })
	hs := make([][32]byte, len(sorted))
	for i, d := range sorted {
		hs[i] = v10LeafHash(d)
	}
	root := v10MTH(hs)
	return hex.EncodeToString(root[:])
}

// ---------------------------------------------------------------------------
// Leaf extraction: CMSState (+ theme, resources, media) <-> content-addressed leaves
// ---------------------------------------------------------------------------

// Fields that are infrastructure/operational indexes and never travel in snapshots, clones, or staging diffs.
var v10ExcludedStateFields = map[string]bool{
	"storage_objects":       true, // V9 object index (includes the backup chunks themselves)
	"storage_profiles":      true, // credentials never leave the live deployment
	"storage_routing_rules": true,
	"v9_signing_key":        true,
}

const (
	v10ThemeLeafKey   = "theme_active/id"
	v10ResourcePrefix = "resource/"
	v10MediaItemPref  = "media_item/"
	v10MediaBlobPref  = "media_blob/"
)

func v10StateLeaves(s *CMSState) (map[string][]byte, error) {
	s.mu.RLock()
	raw, err := json.Marshal(s)
	s.mu.RUnlock()
	if err != nil {
		return nil, err
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, err
	}
	out := make(map[string][]byte, 256)
	for field, val := range top {
		if v10ExcludedStateFields[field] {
			continue
		}
		trim := bytes.TrimSpace(val)
		if len(trim) == 0 || bytes.Equal(trim, []byte("null")) {
			continue
		}
		if trim[0] == '{' {
			var m map[string]json.RawMessage
			if err := json.Unmarshal(trim, &m); err != nil {
				return nil, err
			}
			for id, v := range m {
				out[field+"/"+id] = bytes.Clone(v)
			}
			continue
		}
		out[field] = bytes.Clone(trim)
	}
	return out, nil
}

func v10SplitKey(key string) (string, string) {
	if i := strings.IndexByte(key, '/'); i >= 0 {
		return key[:i], key[i+1:]
	}
	return key, ""
}

func v10IsStateLeaf(key string) bool {
	return !strings.HasPrefix(key, v10ResourcePrefix) && !strings.HasPrefix(key, v10MediaItemPref) &&
		!strings.HasPrefix(key, v10MediaBlobPref) && key != v10ThemeLeafKey
}

// v10StateFromLeaves rebuilds a detached CMSState from state leaves.
func v10StateFromLeaves(leaves map[string][]byte) (*CMSState, error) {
	maps := make(map[string]map[string]json.RawMessage)
	scalars := make(map[string]json.RawMessage)
	for key, val := range leaves {
		if !v10IsStateLeaf(key) {
			continue
		}
		field, id := v10SplitKey(key)
		if v10ExcludedStateFields[field] {
			continue
		}
		if id == "" && !strings.Contains(key, "/") {
			scalars[field] = val
			continue
		}
		if maps[field] == nil {
			maps[field] = make(map[string]json.RawMessage)
		}
		maps[field][id] = val
	}
	top := make(map[string]any, len(maps)+len(scalars))
	for f, m := range maps {
		top[f] = m
	}
	for f, v := range scalars {
		top[f] = v
	}
	raw, err := json.Marshal(top)
	if err != nil {
		return nil, err
	}
	st, _ := NewCMSState("")
	if err := json.Unmarshal(raw, st); err != nil {
		return nil, fmt.Errorf("admin: rebuild CMS state from snapshot: %w", err)
	}
	st.ensureV9MapsLocked()
	st.ensureV11MapsLocked()
	st.ensureV12MapsLocked()
	st.ensureV13MapsLocked()
	st.ensureV16MapsLocked()
	return st, nil
}

// v10StateFieldIndex maps json tag -> struct field index for CMSState.
var v10StateFieldIndex = func() map[string]int {
	out := make(map[string]int)
	t := reflect.TypeOf(CMSState{})
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		tag := strings.Split(f.Tag.Get("json"), ",")[0]
		if tag == "" || tag == "-" {
			continue
		}
		out[tag] = i
	}
	return out
}()

// v10AssignFields swaps whole domain maps from src into dst (caller holds dst.mu). O(fields), not O(entries).
func v10AssignFields(dst, src *CMSState, fields map[string]bool) {
	dv := reflect.ValueOf(dst).Elem()
	sv := reflect.ValueOf(src).Elem()
	for tag, idx := range v10StateFieldIndex {
		if !fields[tag] || v10ExcludedStateFields[tag] {
			continue
		}
		dv.Field(idx).Set(sv.Field(idx))
	}
}

// v10BookingLeavesUnlocked extracts only "booking_*" map entries from src without acquiring src.mu
// (used inside SQLCMSBackend.PersistCMSState where src.mu.Lock() is already held by persistLocked).
func v10BookingLeavesUnlocked(src *CMSState) (map[string]map[string][]byte, error) {
	if src == nil {
		return nil, nil
	}
	sv := reflect.ValueOf(src).Elem()
	out := make(map[string]map[string][]byte)
	for tag, idx := range v10StateFieldIndex {
		if !strings.HasPrefix(tag, "booking_") || v10ExcludedStateFields[tag] {
			continue
		}
		fv := sv.Field(idx)
		if fv.Kind() != reflect.Map || fv.IsNil() || fv.Len() == 0 {
			continue
		}
		bucket := make(map[string][]byte, fv.Len())
		iter := fv.MapRange()
		for iter.Next() {
			kStr := iter.Key().String()
			if kStr == "" {
				continue
			}
			raw, err := json.Marshal(iter.Value().Interface())
			if err != nil {
				return nil, err
			}
			bucket[kStr] = raw
		}
		if len(bucket) > 0 {
			out[tag] = bucket
		}
	}
	return out, nil
}

// v10SetEntity sets (raw != nil) or deletes (raw == nil) one map entry of dst by leaf key. Caller holds dst.mu.
func v10SetEntity(dst *CMSState, key string, raw []byte) error {
	field, id := v10SplitKey(key)
	idx, ok := v10StateFieldIndex[field]
	if !ok || v10ExcludedStateFields[field] {
		return fmt.Errorf("admin: unknown state field %q", field)
	}
	fv := reflect.ValueOf(dst).Elem().Field(idx)
	if fv.Kind() != reflect.Map {
		if raw == nil {
			fv.Set(reflect.Zero(fv.Type()))
			return nil
		}
		nv := reflect.New(fv.Type())
		if err := json.Unmarshal(raw, nv.Interface()); err != nil {
			return err
		}
		fv.Set(nv.Elem())
		return nil
	}
	if fv.IsNil() {
		fv.Set(reflect.MakeMap(fv.Type()))
	}
	kv := reflect.ValueOf(id).Convert(fv.Type().Key())
	if raw == nil {
		fv.SetMapIndex(kv, reflect.Value{})
		return nil
	}
	nv := reflect.New(fv.Type().Elem())
	if err := json.Unmarshal(raw, nv.Interface()); err != nil {
		return err
	}
	fv.SetMapIndex(kv, nv.Elem())
	return nil
}

// Restore domain groups.
var (
	v10ContentFields = []string{"content", "revisions", "autosaves", "terms", "comments", "forms", "form_submissions", "analytics", "relationship_edges", "object_meta"}
	v10SchemaFields  = []string{
		"dynamic_content_types", "dynamic_taxonomies", "field_groups", "field_group_revisions", "options_pages", "public_forms",
		"global_styles", "appearance_themes", "appearance_customizer", "appearance_widgets", "appearance_menu_locations",
		"appearance_patterns", "appearance_templates", "appearance_revisions", "admin_white_label", "plugins_state",
	}
	v10MediaFields   = []string{"media_folders", "media_meta", "media_versions", "document_libraries", "signed_download_links", "media_download_logs"}
	v10GroupedFields = func() map[string]bool {
		m := make(map[string]bool)
		for _, f := range slices.Concat(v10ContentFields, v10SchemaFields, v10MediaFields) {
			m[f] = true
		}
		return m
	}()
)

func v10RestoreFieldSet(opts BackupRestoreOptions) map[string]bool {
	out := make(map[string]bool)
	add := func(fs []string) {
		for _, f := range fs {
			out[f] = true
		}
	}
	if opts.RestoreContent {
		add(v10ContentFields)
	}
	if opts.RestoreSchemasAndThemes {
		add(v10SchemaFields)
	}
	if opts.RestoreMedia {
		add(v10MediaFields)
	}
	if opts.RestoreSettingsAndMenus {
		for tag := range v10StateFieldIndex {
			if !v10GroupedFields[tag] && !v10ExcludedStateFields[tag] {
				out[tag] = true // settings, menus, options_values, users, roles, user_prefs, webhooks, future fields
			}
		}
	}
	return out
}

func v10NormalizeRestoreOptions(o BackupRestoreOptions) BackupRestoreOptions {
	if !o.RestoreContent && !o.RestoreSchemasAndThemes && !o.RestoreSettingsAndMenus && !o.RestoreMedia && !o.RestoreResources {
		o.RestoreContent, o.RestoreSchemasAndThemes, o.RestoreSettingsAndMenus, o.RestoreMedia, o.RestoreResources = true, true, true, true, true
	}
	return o
}

func (p *Panel) v10ActiveThemeID() string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.activeThemeID
}

// v10CollectLeaves gathers state (+theme), optional resource records, and optional media leaves.
func (p *Panel) v10CollectLeaves(ctx context.Context, tid string, includeResources, includeMedia bool) (map[string][]byte, error) {
	leaves, err := v10StateLeaves(p.cms)
	if err != nil {
		return nil, err
	}
	if th := p.v10ActiveThemeID(); th != "" {
		leaves[v10ThemeLeafKey], _ = json.Marshal(th)
	}
	if includeResources {
		for _, spec := range p.Resources() {
			recs, err := p.v10ListAllRecords(ctx, spec.Table, tid)
			if err != nil {
				return nil, err
			}
			for _, rec := range recs {
				id := strings.TrimSpace(fmt.Sprint(rec["id"]))
				if id == "" {
					continue
				}
				raw, err := json.Marshal(rec)
				if err != nil {
					return nil, err
				}
				leaves[v10ResourcePrefix+spec.Table+"/"+id] = raw
			}
		}
	}
	if includeMedia && p.media != nil {
		items, err := p.media.List(ctx, tid, "")
		if err != nil {
			return nil, err
		}
		for _, it := range items {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			_, blob, err := p.ReadMediaBytes(ctx, tid, it.ID)
			if err != nil {
				continue // offloaded/unavailable blobs are reported by metadata leaves only
			}
			meta, _ := json.Marshal(it)
			leaves[v10MediaItemPref+it.ID] = meta
			leaves[v10MediaBlobPref+it.ID] = blob
		}
	}
	return leaves, nil
}

func (p *Panel) v10ListAllRecords(ctx context.Context, table, tid string) ([]Record, error) {
	var out []Record
	for page := 1; page <= 10_000; page++ {
		res, err := p.store.List(ctx, table, ListQuery{TenantID: tid, Page: page, PerPage: 500})
		if err != nil {
			return nil, err
		}
		out = append(out, res.Items...)
		if page >= res.TotalPages || len(res.Items) == 0 {
			break
		}
	}
	return out, nil
}

func v10Digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// v10Parallel runs fn over items with bounded concurrency, stopping at the first error.
func v10Parallel[T any](ctx context.Context, items []T, workers int, fn func(context.Context, T) error) error {
	if len(items) == 0 {
		return nil
	}
	parent := ctx
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	workers = max(1, min(workers, len(items)))
	ch := make(chan T)
	var wg sync.WaitGroup
	var once sync.Once
	var firstErr error
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for it := range ch {
				if ctx.Err() != nil {
					continue
				}
				if err := fn(ctx, it); err != nil {
					once.Do(func() { firstErr = err; cancel() })
				}
			}
		}()
	}
feed:
	for _, it := range items {
		select {
		case ch <- it:
		case <-ctx.Done():
			break feed
		}
	}
	close(ch)
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	return parent.Err()
}

// ---------------------------------------------------------------------------
// Pillar 1 — Merkle-verified incremental backups
// ---------------------------------------------------------------------------

func v10StoragePrefix(tid string) string {
	if strings.TrimSpace(tid) == "" {
		return "backups"
	}
	return "backups/tenants/" + v9SafeSegment(tid)
}

func v10ChunkKey(prefix, digest string) string { return prefix + "/chunks/" + digest + ".bin" }
func v10ManifestKey(prefix, id string) string  { return prefix + "/manifests/" + id + ".json" }

func (p *Panel) v10ResolveProfile(tid, requested string) (StorageProfile, error) {
	id := strings.TrimSpace(requested)
	if id == "" {
		p.v10.mu.RLock()
		id = p.v10.st.Retention[tid].TargetProfileID
		p.v10.mu.RUnlock()
	}
	if id == "" {
		if def, ok := p.v9DefaultProfile(tid); ok {
			return def, nil
		}
		return p.v9BuiltinProfile(), nil
	}
	prof, ok := p.v9ProfileByID(tid, id)
	if !ok {
		return StorageProfile{}, fmt.Errorf("%w: storage profile %q", ErrNotFound, id)
	}
	return prof, nil
}

func v10ValidKind(k BackupSnapshotKind) bool {
	switch k {
	case BackupKindManual, BackupKindScheduled, BackupKindPreRestoreSafety, BackupKindPreMergeSafety:
		return true
	}
	return false
}

// CreateBackupSnapshot captures an incremental, Merkle-rooted snapshot and ships only new content-addressed
// leaves (backups/chunks/<sha256>.bin) to the target V9 storage profile. Unchanged leaves transfer 0 bytes.
func (p *Panel) CreateBackupSnapshot(ctx context.Context, pr *Principal, req BackupCreateRequest) (BackupSnapshotManifest, error) {
	if err := p.checkCapability(ctx, pr, "backup.create", "backups", "manage_options"); err != nil {
		return BackupSnapshotManifest{}, err
	}
	return p.v10CreateSnapshot(ctx, pr, req)
}

func (p *Panel) v10CreateSnapshot(ctx context.Context, pr *Principal, req BackupCreateRequest) (BackupSnapshotManifest, error) {
	tid := effectiveTenantID(pr, true)
	if req.Kind == "" {
		req.Kind = BackupKindManual
	}
	if !v10ValidKind(req.Kind) {
		verr := &ValidationError{}
		verr.Add("kind", "Unknown snapshot kind")
		return BackupSnapshotManifest{}, verr
	}
	label := strings.TrimSpace(req.Label)
	if label == "" {
		label = "Snapshot " + time.Now().UTC().Format("2006-01-02 15:04:05 UTC")
	}
	if len(label) > 160 {
		label = label[:160]
	}
	prof, err := p.v10ResolveProfile(tid, req.StorageProfileID)
	if err != nil {
		return BackupSnapshotManifest{}, err
	}
	prefix := v10StoragePrefix(tid)
	p.v10EmitJob(pr, "backup", fmt.Sprintf("Collecting leaves for %q…", label))

	leaves, err := p.v10CollectLeaves(ctx, tid, req.IncludeResources, req.IncludeMediaBlobs)
	if err != nil {
		return BackupSnapshotManifest{}, err
	}

	// Known chunks in this profile/prefix (dedup across every retained snapshot) and the parent snapshot.
	known := make(map[string]bool)
	parentID := strings.TrimSpace(req.ParentSnapshotID)
	var latest time.Time
	p.v10.mu.RLock()
	for _, s := range p.v10.st.Snapshots {
		if s.StorageProfileID != prof.ID || s.StoragePrefix != prefix {
			continue
		}
		for _, l := range s.Leaves {
			known[l.SHA256] = true
		}
		if req.ParentSnapshotID == "" && s.TenantID == tid && s.CreatedAt.After(latest) {
			latest, parentID = s.CreatedAt, s.ID
		}
	}
	p.v10.mu.RUnlock()

	keys := make([]string, 0, len(leaves))
	for k := range leaves {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	digests := make([]BackupLeafDigest, 0, len(keys))
	toShip := make(map[string][]byte)
	var logical, transferred int64
	newLeaves, reused := 0, 0
	for _, k := range keys {
		data := leaves[k]
		d := BackupLeafDigest{Key: k, SHA256: v10Digest(data), SizeBytes: int64(len(data))}
		logical += d.SizeBytes
		if known[d.SHA256] {
			d.ReusedFromParent = true
			reused++
		} else {
			newLeaves++
			if _, dup := toShip[d.SHA256]; !dup {
				toShip[d.SHA256] = data
				transferred += d.SizeBytes
			}
		}
		digests = append(digests, d)
	}

	shas := make([]string, 0, len(toShip))
	for s := range toShip {
		shas = append(shas, s)
	}
	sort.Strings(shas)
	p.v10EmitJob(pr, "backup", fmt.Sprintf("Shipping %d new chunks (%d reused) to %s…", len(shas), reused, prof.Name))
	if err := v10Parallel(ctx, shas, v10Workers, func(ctx context.Context, sha string) error {
		_, err := p.v9Put(ctx, prof, v10ChunkKey(prefix, sha), toShip[sha], "application/octet-stream", map[string]string{"rawgo-backup": "chunk"}, false)
		return err
	}); err != nil {
		p.v10EmitJob(pr, "backup", "Snapshot failed: "+err.Error())
		return BackupSnapshotManifest{}, fmt.Errorf("admin: ship backup chunks: %w", err)
	}

	snap := BackupSnapshotManifest{
		ID: newRandomID("snap"), TenantID: tid, Label: label, Note: strings.TrimSpace(req.Note), Kind: req.Kind,
		ParentSnapshotID: parentID, StorageProfileID: prof.ID, StoragePrefix: prefix,
		MerkleRoot: ComputeBackupMerkleRoot(digests), TotalLeaves: len(digests), NewLeaves: newLeaves, ReusedLeaves: reused,
		LogicalBytes: logical, TransferredBytes: transferred, IncludeMediaBlobs: req.IncludeMediaBlobs,
		IncludeResources: req.IncludeResources, CreatedBy: v10Actor(pr), CreatedAt: time.Now().UTC(), Leaves: digests,
	}
	if b := p.v10.getBridge(); b != nil {
		att, err := b.OnSnapshotCreated(ctx, snap)
		if err != nil {
			return BackupSnapshotManifest{}, fmt.Errorf("admin: snapshot attestation: %w", err)
		}
		if len(att) > 0 {
			snap.Attestation = v9CloneMeta(att)
		}
	}
	manifestRaw, err := json.Marshal(snap)
	if err != nil {
		return BackupSnapshotManifest{}, err
	}
	if _, err := p.v9Put(ctx, prof, v10ManifestKey(prefix, snap.ID), manifestRaw, "application/json", map[string]string{"rawgo-backup": "manifest"}, false); err != nil {
		return BackupSnapshotManifest{}, fmt.Errorf("admin: write backup manifest: %w", err)
	}

	p.v10.mu.Lock()
	p.v10.st.Snapshots[snap.ID] = snap
	perr := p.v10.persistLocked()
	p.v10.mu.Unlock()
	if perr != nil {
		return BackupSnapshotManifest{}, perr
	}
	if err := p.recordAudit(ctx, pr, "backup.created", "backups", snap.ID,
		fmt.Sprintf("Created %s snapshot %q (%d leaves, %d new, %d reused)", snap.Kind, snap.Label, snap.TotalLeaves, snap.NewLeaves, snap.ReusedLeaves), nil); err != nil {
		return BackupSnapshotManifest{}, err
	}
	p.v10EmitJob(pr, "backup", fmt.Sprintf("Snapshot %q stored: %d leaves (%d new, %d reused), %s transferred, Merkle root %s…",
		snap.Label, snap.TotalLeaves, snap.NewLeaves, snap.ReusedLeaves, v10HumanBytes(snap.TransferredBytes), snap.MerkleRoot[:12]))
	if req.Kind == BackupKindManual || req.Kind == BackupKindScheduled {
		if pol := p.GetBackupRetentionPolicy(tid); pol.KeepHourly+pol.KeepDaily+pol.KeepWeekly+pol.MaxTotalSnapshots > 0 {
			_, _ = p.v10EnforceRetention(ctx, pr, tid)
		}
	}
	return snap, nil
}

func v10HumanBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.2f GiB", float64(n)/float64(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.2f MiB", float64(n)/float64(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/float64(1<<10))
	}
	return strconv.FormatInt(n, 10) + " B"
}

func v10SummaryOnly(s BackupSnapshotManifest) BackupSnapshotManifest {
	s.Leaves = nil
	s.Attestation = v9CloneMeta(s.Attestation)
	return s
}

// ListBackupSnapshots lists snapshots visible to tenant tid, newest first (leaf lists omitted).
func (p *Panel) ListBackupSnapshots(tid string) []BackupSnapshotManifest {
	root := p.v10root()
	root.v10.mu.RLock()
	out := make([]BackupSnapshotManifest, 0, len(root.v10.st.Snapshots))
	for _, s := range root.v10.st.Snapshots {
		if v9TenantVisible(s.TenantID, tid) {
			out = append(out, v10SummaryOnly(s))
		}
	}
	root.v10.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID > out[j].ID
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out
}

// GetBackupSnapshot returns one snapshot manifest including its leaf digests.
func (p *Panel) GetBackupSnapshot(tid, id string) (BackupSnapshotManifest, bool) {
	root := p.v10root()
	root.v10.mu.RLock()
	defer root.v10.mu.RUnlock()
	s, ok := root.v10.st.Snapshots[strings.TrimSpace(id)]
	if !ok || !v9TenantVisible(s.TenantID, tid) {
		return BackupSnapshotManifest{}, false
	}
	s.Leaves = slices.Clone(s.Leaves)
	s.Attestation = v9CloneMeta(s.Attestation)
	return s, true
}

// v10FetchLeaves downloads and SHA-256 verifies every unique chunk of snap. Missing/corrupt leaf keys are
// returned; data maps leaf key -> bytes for verified leaves.
func (p *Panel) v10FetchLeaves(ctx context.Context, snap BackupSnapshotManifest) (map[string][]byte, []string, error) {
	tid := snap.TenantID
	prof, ok := p.v9ProfileByID(tid, snap.StorageProfileID)
	if !ok {
		return nil, nil, fmt.Errorf("%w: storage profile %q for snapshot", ErrNotFound, snap.StorageProfileID)
	}
	bySHA := make(map[string][]string)
	for _, l := range snap.Leaves {
		bySHA[l.SHA256] = append(bySHA[l.SHA256], l.Key)
	}
	shas := make([]string, 0, len(bySHA))
	for s := range bySHA {
		shas = append(shas, s)
	}
	sort.Strings(shas)
	var mu sync.Mutex
	got := make(map[string][]byte, len(shas))
	var bad []string
	err := v10Parallel(ctx, shas, v10Workers, func(ctx context.Context, sha string) error {
		data, _, err := p.v9Read(ctx, prof, v10ChunkKey(snap.StoragePrefix, sha))
		mu.Lock()
		defer mu.Unlock()
		if err != nil || v10Digest(data) != sha {
			bad = append(bad, bySHA[sha]...)
			return nil
		}
		got[sha] = data
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	out := make(map[string][]byte, len(snap.Leaves))
	for _, l := range snap.Leaves {
		if d, ok := got[l.SHA256]; ok {
			out[l.Key] = d
		}
	}
	sort.Strings(bad)
	return out, bad, nil
}

// VerifyBackupSnapshot re-reads every chunk from storage, re-hashes it, recomputes the Merkle root, checks
// the stored manifest object, and verifies bridge attestation when configured.
func (p *Panel) VerifyBackupSnapshot(ctx context.Context, pr *Principal, id string) (BackupVerificationReport, error) {
	if err := p.checkCapability(ctx, pr, "backup.verify", "backups", "manage_options"); err != nil {
		return BackupVerificationReport{}, err
	}
	root := p.v10root()
	tid := effectiveTenantID(pr, true)
	snap, ok := root.GetBackupSnapshot(tid, id)
	if !ok {
		return BackupVerificationReport{}, ErrNotFound
	}
	rep := BackupVerificationReport{SnapshotID: snap.ID, ExpectedMerkleRoot: snap.MerkleRoot, CheckedAt: time.Now().UTC()}
	data, bad, err := root.v10FetchLeaves(ctx, snap)
	if err != nil {
		return BackupVerificationReport{}, err
	}
	computed := make([]BackupLeafDigest, 0, len(snap.Leaves))
	for _, l := range snap.Leaves {
		d := BackupLeafDigest{Key: l.Key, SizeBytes: l.SizeBytes}
		if b, ok := data[l.Key]; ok {
			d.SHA256 = v10Digest(b)
			rep.VerifiedLeaves++
		} else {
			d.SHA256 = strings.Repeat("0", 64)
		}
		computed = append(computed, d)
	}
	rep.ComputedMerkleRoot = ComputeBackupMerkleRoot(computed)
	rep.MissingOrCorruptKeys = bad

	manifestOK := true
	if prof, ok := root.v9ProfileByID(snap.TenantID, snap.StorageProfileID); ok {
		raw, _, err := root.v9Read(ctx, prof, v10ManifestKey(snap.StoragePrefix, snap.ID))
		var stored BackupSnapshotManifest
		if err != nil || json.Unmarshal(raw, &stored) != nil || stored.MerkleRoot != snap.MerkleRoot || len(stored.Leaves) != len(snap.Leaves) {
			manifestOK = false
		}
	}
	rep.AttestationOK = true
	if b := root.v10.getBridge(); b != nil && len(snap.Attestation) > 0 {
		if err := b.VerifySnapshotAttestation(ctx, snap); err != nil {
			rep.AttestationOK = false
		}
	}
	rep.OK = len(bad) == 0 && rep.ComputedMerkleRoot == rep.ExpectedMerkleRoot && rep.AttestationOK && manifestOK
	switch {
	case rep.OK:
		rep.Message = fmt.Sprintf("Verified %d leaves; Merkle root %s matches.", rep.VerifiedLeaves, rep.ComputedMerkleRoot[:16])
	case len(bad) > 0:
		rep.Message = fmt.Sprintf("Integrity failure: %d leaves missing or corrupt.", len(bad))
	case !manifestOK:
		rep.Message = "Integrity failure: stored manifest object is missing or was altered."
	case !rep.AttestationOK:
		rep.Message = "Integrity failure: attestation signature rejected."
	default:
		rep.Message = "Integrity failure: recomputed Merkle root does not match the manifest."
	}
	root.v10.mu.Lock()
	if s, ok := root.v10.st.Snapshots[snap.ID]; ok {
		s.LastVerifiedAt, s.LastVerifyOK = rep.CheckedAt, rep.OK
		root.v10.st.Snapshots[snap.ID] = s
		_ = root.v10.persistLocked()
	}
	root.v10.mu.Unlock()
	_ = root.recordAudit(ctx, pr, "backup.verified", "backups", snap.ID, rep.Message, nil)
	root.v10EmitJob(pr, "backup", "Integrity probe: "+rep.Message)
	return rep, nil
}

// RestoreBackupSnapshot verifies and stages the snapshot off-lock, takes a pre_restore_safety checkpoint,
// atomically swaps the selected live domains (map-pointer swap under one lock), and purges the edge cache.
func (p *Panel) RestoreBackupSnapshot(ctx context.Context, pr *Principal, opts BackupRestoreOptions) (BackupRestoreReport, error) {
	if err := p.checkCapability(ctx, pr, "backup.restore", "backups", "manage_options"); err != nil {
		return BackupRestoreReport{}, err
	}
	root := p.v10root()
	tid := effectiveTenantID(pr, true)
	snap, ok := root.GetBackupSnapshot(tid, opts.SnapshotID)
	if !ok {
		return BackupRestoreReport{}, ErrNotFound
	}
	root.v10.restoreMu.Lock()
	defer root.v10.restoreMu.Unlock()
	root.v10EmitJob(pr, "restore", fmt.Sprintf("Staging snapshot %q off-lock…", snap.Label))
	leaves, bad, err := root.v10FetchLeaves(ctx, snap)
	if err != nil {
		return BackupRestoreReport{}, err
	}
	if len(bad) > 0 || len(leaves) != len(snap.Leaves) {
		root.v10EmitJob(pr, "restore", "Restore refused: snapshot failed integrity verification.")
		return BackupRestoreReport{}, fmt.Errorf("%w: %d leaves missing or corrupt", ErrBackupIntegrity, len(bad))
	}
	digests := make([]BackupLeafDigest, 0, len(leaves))
	for k, v := range leaves {
		digests = append(digests, BackupLeafDigest{Key: k, SHA256: v10Digest(v)})
	}
	if ComputeBackupMerkleRoot(digests) != snap.MerkleRoot {
		return BackupRestoreReport{}, fmt.Errorf("%w: Merkle root mismatch", ErrBackupIntegrity)
	}
	return root.v10ApplyLeaves(ctx, pr, tid, snap.ID, leaves, opts, true)
}

// v10ApplyLeaves is the shared atomic apply path for restore, undo, and clone import. Caller holds restoreMu.
func (p *Panel) v10ApplyLeaves(ctx context.Context, pr *Principal, tid, sourceID string, leaves map[string][]byte, opts BackupRestoreOptions, recordUndo bool) (BackupRestoreReport, error) {
	opts = v10NormalizeRestoreOptions(opts)
	rep := BackupRestoreReport{SnapshotID: sourceID, DryRun: opts.DryRun}
	staged, err := v10StateFromLeaves(leaves)
	if err != nil {
		return BackupRestoreReport{}, err
	}
	type mediaPair struct {
		item MediaItem
		blob []byte
	}
	var media []mediaPair
	resources := make(map[string]map[string]Record)
	for k, v := range leaves {
		switch {
		case strings.HasPrefix(k, v10MediaItemPref):
			var it MediaItem
			if json.Unmarshal(v, &it) == nil && it.ID != "" {
				media = append(media, mediaPair{item: it, blob: leaves[v10MediaBlobPref+it.ID]})
			}
		case strings.HasPrefix(k, v10ResourcePrefix):
			table, id := v10SplitKey(strings.TrimPrefix(k, v10ResourcePrefix))
			var rec Record
			if json.Unmarshal(v, &rec) == nil {
				if resources[table] == nil {
					resources[table] = make(map[string]Record)
				}
				resources[table][id] = rec
			}
		}
	}
	if opts.RestoreContent {
		rep.RestoredContent = len(staged.Content)
	}
	if opts.RestoreMedia {
		rep.RestoredMedia = len(media)
	}
	if opts.RestoreResources {
		for _, m := range resources {
			rep.RestoredResources += len(m)
		}
	}
	if opts.DryRun {
		rep.CompletedAt = time.Now().UTC()
		p.v10EmitJob(pr, "restore", fmt.Sprintf("Dry run: would restore %d content items, %d media, %d resource records.", rep.RestoredContent, rep.RestoredMedia, rep.RestoredResources))
		return rep, nil
	}
	if !opts.SkipSafetyCheckpoint {
		safety, err := p.v10CreateSnapshot(ctx, pr, BackupCreateRequest{
			Label: "Pre-restore safety checkpoint", Note: "Automatic checkpoint before restoring " + sourceID,
			Kind: BackupKindPreRestoreSafety, IncludeMediaBlobs: opts.RestoreMedia, IncludeResources: opts.RestoreResources,
		})
		if err != nil {
			return BackupRestoreReport{}, fmt.Errorf("admin: safety checkpoint: %w", err)
		}
		rep.SafetyCheckpointID = safety.ID
	}
	fields := v10RestoreFieldSet(opts)

	// Atomic swap: whole-domain map pointer assignment under a single write lock.
	p.cms.mu.Lock()
	start := time.Now()
	v10AssignFields(p.cms, staged, fields)
	p.cms.ensureV9MapsLocked()
	p.cms.ensureV11MapsLocked()
	p.cms.ensureV12MapsLocked()
	p.cms.ensureV13MapsLocked()
	p.cms.ensureV16MapsLocked()
	rep.SwapDurationMicros = max(time.Since(start).Microseconds(), 0)
	perr := p.cms.persistLocked()
	p.cms.mu.Unlock()
	if perr != nil {
		return BackupRestoreReport{}, perr
	}
	p.invalidateTenantThemeSnapshots("", "")
	p.invalidateAdminBackofficeSnapshot("")
	if opts.RestoreSchemasAndThemes {
		if raw, ok := leaves[v10ThemeLeafKey]; ok {
			var th string
			if json.Unmarshal(raw, &th) == nil {
				p.mu.Lock()
				if _, ok := p.themes[th]; ok {
					p.activeThemeID = th
				}
				p.mu.Unlock()
			}
		}
		p.hydratePersistedV7Schemas()
	}
	if opts.RestoreMedia {
		if ms, ok := p.media.(*MemoryMediaStore); ok {
			for _, mp := range media {
				if _, _, err := p.media.Get(ctx, "", mp.item.ID); err == nil || mp.blob == nil {
					continue
				}
				_ = ms.v10RestoreItem(mp.item, mp.blob)
			}
		}
	}
	if opts.RestoreResources {
		if err := p.v10RestoreResources(ctx, tid, resources); err != nil {
			return BackupRestoreReport{}, err
		}
	}
	rep.CompletedAt = time.Now().UTC()
	if recordUndo {
		p.v10.mu.Lock()
		if rep.SafetyCheckpointID != "" {
			p.v10.st.LastRestore[tid] = v10UndoRecord{SnapshotID: sourceID, SafetyCheckpointID: rep.SafetyCheckpointID, Options: opts, At: rep.CompletedAt}
		}
		_ = p.v10.persistLocked()
		p.v10.mu.Unlock()
	}
	purged, _ := p.v10PurgeAll(ctx)
	if err := p.recordAudit(ctx, pr, "backup.restored", "backups", sourceID,
		fmt.Sprintf("Restored %s (%d content, %d media, %d resources) in %dµs swap; purged %d edge entries", sourceID, rep.RestoredContent, rep.RestoredMedia, rep.RestoredResources, rep.SwapDurationMicros, purged), nil); err != nil {
		return BackupRestoreReport{}, err
	}
	p.v10EmitJob(pr, "restore", fmt.Sprintf("Restored %s atomically (%dµs swap). Safety checkpoint %s.", sourceID, rep.SwapDurationMicros, rep.SafetyCheckpointID))
	return rep, nil
}

// v10RestoreItem re-materialises a media item + blob under its original ID (restore/clone import only).
func (m *MemoryMediaStore) v10RestoreItem(item MediaItem, blob []byte) error {
	if item.ID == "" || strings.ContainsAny(item.ID, `/\`) || v10Digest(blob) != item.SHA256 {
		return ErrStorageIntegrity
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.items[item.ID]; exists {
		return nil
	}
	if m.dir != "" {
		if err := writeFileAtomic(filepath.Join(m.dir, "blobs", item.ID+".bin"), blob, 0o600); err != nil {
			return err
		}
		m.items[item.ID] = item
		return m.persistIndexLocked()
	}
	m.items[item.ID] = item
	m.blobs[item.ID] = bytes.Clone(blob)
	return nil
}

func v10StripRecordMeta(rec Record) Record {
	out := make(Record, len(rec))
	for k, v := range rec {
		if k == "id" || k == "_version" || k == "_created_at" || k == "_updated_at" {
			continue
		}
		out[k] = v
	}
	return out
}

func (p *Panel) v10RestoreResources(ctx context.Context, tid string, snap map[string]map[string]Record) error {
	for _, spec := range p.Resources() {
		want := snap[spec.Table]
		live, err := p.v10ListAllRecords(ctx, spec.Table, tid)
		if err != nil {
			return err
		}
		liveIDs := make(map[string]bool, len(live))
		for _, rec := range live {
			id := fmt.Sprint(rec["id"])
			liveIDs[id] = true
			if _, keep := want[id]; !keep {
				_ = p.store.Delete(ctx, spec.Table, tid, id)
			}
		}
		for id, rec := range want {
			recTenant := strings.TrimSpace(fmt.Sprint(rec["_tenant_id"]))
			if recTenant == "<nil>" {
				recTenant = ""
			}
			if liveIDs[id] {
				if _, err := p.store.Update(ctx, spec.Table, recTenant, id, v10StripRecordMeta(rec)); err != nil {
					return err
				}
				continue
			}
			data := v10StripRecordMeta(rec)
			data["id"] = id
			if _, err := p.store.Create(ctx, spec.Table, recTenant, data); err != nil && !errors.Is(err, ErrConflict) {
				return err
			}
		}
	}
	return nil
}

// UndoLastRestore rolls back the most recent restore/import by restoring its safety checkpoint.
func (p *Panel) UndoLastRestore(ctx context.Context, pr *Principal) (BackupRestoreReport, error) {
	if err := p.checkCapability(ctx, pr, "backup.restore", "backups", "manage_options"); err != nil {
		return BackupRestoreReport{}, err
	}
	root := p.v10root()
	tid := effectiveTenantID(pr, true)
	root.v10.mu.RLock()
	undo, ok := root.v10.st.LastRestore[tid]
	root.v10.mu.RUnlock()
	if !ok || undo.SafetyCheckpointID == "" {
		return BackupRestoreReport{}, fmt.Errorf("%w: no restore to undo", ErrNotFound)
	}
	snap, ok := root.GetBackupSnapshot(tid, undo.SafetyCheckpointID)
	if !ok {
		return BackupRestoreReport{}, fmt.Errorf("%w: safety checkpoint %s", ErrNotFound, undo.SafetyCheckpointID)
	}
	root.v10.restoreMu.Lock()
	defer root.v10.restoreMu.Unlock()
	leaves, bad, err := root.v10FetchLeaves(ctx, snap)
	if err != nil {
		return BackupRestoreReport{}, err
	}
	if len(bad) > 0 {
		return BackupRestoreReport{}, fmt.Errorf("%w: safety checkpoint corrupt", ErrBackupIntegrity)
	}
	opts := undo.Options
	opts.SnapshotID, opts.SkipSafetyCheckpoint, opts.DryRun = snap.ID, true, false
	rep, err := root.v10ApplyLeaves(ctx, pr, tid, snap.ID, leaves, opts, false)
	if err != nil {
		return BackupRestoreReport{}, err
	}
	root.v10.mu.Lock()
	delete(root.v10.st.LastRestore, tid)
	_ = root.v10.persistLocked()
	root.v10.mu.Unlock()
	root.v10EmitJob(pr, "restore", "Undo complete: restored safety checkpoint "+snap.ID+".")
	return rep, nil
}

// LastRestoreUndoAvailable reports the safety checkpoint an UndoLastRestore would apply for tenant tid.
func (p *Panel) LastRestoreUndoAvailable(tid string) (string, bool) {
	root := p.v10root()
	root.v10.mu.RLock()
	defer root.v10.mu.RUnlock()
	u, ok := root.v10.st.LastRestore[tid]
	return u.SafetyCheckpointID, ok && u.SafetyCheckpointID != ""
}

// DeleteBackupSnapshot removes a snapshot and garbage-collects chunks no other snapshot references.
func (p *Panel) DeleteBackupSnapshot(ctx context.Context, pr *Principal, id string) error {
	if err := p.checkCapability(ctx, pr, "backup.delete", "backups", "manage_options"); err != nil {
		return err
	}
	root := p.v10root()
	tid := effectiveTenantID(pr, true)
	if err := root.v10DeleteSnapshot(ctx, tid, id); err != nil {
		return err
	}
	return root.recordAudit(ctx, pr, "backup.deleted", "backups", id, "Deleted backup snapshot "+id, nil)
}

func (p *Panel) v10DeleteSnapshot(ctx context.Context, tid, id string) error {
	p.v10.mu.Lock()
	snap, ok := p.v10.st.Snapshots[strings.TrimSpace(id)]
	if !ok || !v9TenantVisible(snap.TenantID, tid) {
		p.v10.mu.Unlock()
		return ErrNotFound
	}
	delete(p.v10.st.Snapshots, snap.ID)
	still := make(map[string]bool)
	for _, s := range p.v10.st.Snapshots {
		if s.StorageProfileID == snap.StorageProfileID && s.StoragePrefix == snap.StoragePrefix {
			for _, l := range s.Leaves {
				still[l.SHA256] = true
			}
		}
	}
	for t, u := range p.v10.st.LastRestore {
		if u.SafetyCheckpointID == snap.ID {
			delete(p.v10.st.LastRestore, t)
		}
	}
	perr := p.v10.persistLocked()
	p.v10.mu.Unlock()
	if perr != nil {
		return perr
	}
	prof, ok := p.v9ProfileByID(snap.TenantID, snap.StorageProfileID)
	if !ok {
		return nil
	}
	orphan := make(map[string]bool)
	for _, l := range snap.Leaves {
		if !still[l.SHA256] {
			orphan[l.SHA256] = true
		}
	}
	shas := make([]string, 0, len(orphan))
	for s := range orphan {
		shas = append(shas, s)
	}
	_ = v10Parallel(ctx, shas, v10Workers, func(ctx context.Context, sha string) error {
		_ = p.v9Delete(ctx, prof, v10ChunkKey(snap.StoragePrefix, sha))
		return nil
	})
	_ = p.v9Delete(ctx, prof, v10ManifestKey(snap.StoragePrefix, snap.ID))
	return nil
}

// SaveBackupRetentionPolicy stores the GFS retention policy for the principal's tenant.
func (p *Panel) SaveBackupRetentionPolicy(ctx context.Context, pr *Principal, pol BackupRetentionPolicy) (BackupRetentionPolicy, error) {
	if err := p.checkCapability(ctx, pr, "backup.retention", "backups", "manage_options"); err != nil {
		return BackupRetentionPolicy{}, err
	}
	root := p.v10root()
	verr := &ValidationError{}
	for name, v := range map[string]int{"keep_hourly": pol.KeepHourly, "keep_daily": pol.KeepDaily, "keep_weekly": pol.KeepWeekly, "max_total_snapshots": pol.MaxTotalSnapshots} {
		if v < 0 || v > 10_000 {
			verr.Add(name, "Must be between 0 and 10000")
		}
	}
	pol.TargetProfileID = strings.TrimSpace(pol.TargetProfileID)
	tid := effectiveTenantID(pr, true)
	if pol.TargetProfileID != "" {
		if _, ok := root.v9ProfileByID(tid, pol.TargetProfileID); !ok {
			verr.Add("target_profile_id", "Unknown storage profile")
		}
	}
	if len(verr.Errors) > 0 {
		return BackupRetentionPolicy{}, verr
	}
	root.v10.mu.Lock()
	root.v10.st.Retention[tid] = pol
	perr := root.v10.persistLocked()
	root.v10.mu.Unlock()
	if perr != nil {
		return BackupRetentionPolicy{}, perr
	}
	_ = root.recordAudit(ctx, pr, "backup.retention.saved", "backups", tid,
		fmt.Sprintf("Retention: %d hourly, %d daily, %d weekly, max %d", pol.KeepHourly, pol.KeepDaily, pol.KeepWeekly, pol.MaxTotalSnapshots), nil)
	return pol, nil
}

// GetBackupRetentionPolicy returns the tenant's retention policy (zero value = keep everything).
func (p *Panel) GetBackupRetentionPolicy(tid string) BackupRetentionPolicy {
	root := p.v10root()
	root.v10.mu.RLock()
	defer root.v10.mu.RUnlock()
	return root.v10.st.Retention[tid]
}

// EnforceBackupRetention deletes snapshots outside the GFS policy, returning how many were removed.
func (p *Panel) EnforceBackupRetention(ctx context.Context, pr *Principal) (int, error) {
	if err := p.checkCapability(ctx, pr, "backup.retention", "backups", "manage_options"); err != nil {
		return 0, err
	}
	return p.v10root().v10EnforceRetention(ctx, pr, effectiveTenantID(pr, true))
}

func (p *Panel) v10EnforceRetention(ctx context.Context, pr *Principal, tid string) (int, error) {
	pol := p.GetBackupRetentionPolicy(tid)
	if pol.KeepHourly+pol.KeepDaily+pol.KeepWeekly+pol.MaxTotalSnapshots == 0 {
		return 0, nil
	}
	snaps := make([]BackupSnapshotManifest, 0)
	for _, s := range p.ListBackupSnapshots(tid) {
		if s.TenantID == tid {
			snaps = append(snaps, s)
		}
	}
	if len(snaps) == 0 {
		return 0, nil
	}
	protected, _ := p.LastRestoreUndoAvailable(tid)
	keep := make(map[string]bool)
	if pol.KeepHourly+pol.KeepDaily+pol.KeepWeekly == 0 {
		for _, s := range snaps {
			keep[s.ID] = true
		}
	} else {
		tier := func(n int, bucket func(time.Time) string) {
			seen := make(map[string]bool)
			for _, s := range snaps { // newest first
				if len(seen) >= n {
					return
				}
				b := bucket(s.CreatedAt.UTC())
				if !seen[b] {
					seen[b] = true
					keep[s.ID] = true
				}
			}
		}
		tier(pol.KeepHourly, func(t time.Time) string { return t.Format("2006-01-02T15") })
		tier(pol.KeepDaily, func(t time.Time) string { return t.Format("2006-01-02") })
		tier(pol.KeepWeekly, func(t time.Time) string { y, w := t.ISOWeek(); return fmt.Sprintf("%d-W%02d", y, w) })
	}
	if pol.MaxTotalSnapshots > 0 {
		kept := 0
		for _, s := range snaps {
			if keep[s.ID] {
				kept++
				if kept > pol.MaxTotalSnapshots {
					delete(keep, s.ID)
				}
			}
		}
	}
	keep[snaps[0].ID] = true // never delete the newest snapshot
	if protected != "" {
		keep[protected] = true
	}
	removed := 0
	for _, s := range snaps {
		if keep[s.ID] {
			continue
		}
		if err := p.v10DeleteSnapshot(ctx, tid, s.ID); err == nil {
			removed++
		}
	}
	if removed > 0 {
		_ = p.recordAudit(ctx, pr, "backup.retention.enforced", "backups", tid, fmt.Sprintf("Retention removed %d snapshots", removed), nil)
		p.v10EmitJob(pr, "backup", fmt.Sprintf("Retention policy removed %d snapshots.", removed))
	}
	return removed, nil
}

// ---------------------------------------------------------------------------
// Pillar 2 — Copy-on-write staging, 3-way diff, selective promotion, clone bundles
// ---------------------------------------------------------------------------

// Domains that participate in staging diffs/promotion. Everything else (comments, users, submissions,
// analytics, revisions, autosaves, media indexes, V9 infra) is operational and stays live-owned.
var v10DiffDomains = map[string]string{
	"content":               "content",
	"terms":                 "content",
	"relationship_edges":    "content",
	"object_meta":           "content",
	"dynamic_content_types": "cpt_acf",
	"dynamic_taxonomies":    "cpt_acf",
	"field_groups":          "cpt_acf",
	"options_pages":         "cpt_acf",
	"options_values":        "cpt_acf",
	"public_forms":          "cpt_acf",
	"global_styles":             "theme",
	"theme_active":              "theme",
	"appearance_themes":         "theme",
	"appearance_customizer":     "theme",
	"appearance_widgets":        "theme",
	"appearance_menu_locations": "theme",
	"appearance_patterns":       "theme",
	"appearance_templates":      "theme",
	"appearance_revisions":      "theme",
	"admin_white_label":         "theme",
	"plugins_state":             "settings",
	"menus":                 "menu",
	"settings":              "settings",
	"forms":                 "settings",
	"booking_services":      "booking",
	"booking_providers":     "booking",
	"booking_resources":     "booking",
	"booking_locations":     "booking",
	"booking_links":         "booking",
	"booking_routing_forms": "booking",
	"booking_packages":      "booking",
	"booking_venues":        "booking",
	"booking_events":        "booking",
	"booking_promos":        "booking",
}

var v10OperationalFields = []string{
	"comments", "users", "form_submissions", "analytics",
	"booking_holds", "booking_appointments", "booking_passes", "booking_polls",
	"booking_orders", "booking_tickets", "booking_rsvps", "booking_waitlist",
}

func v10DiffDomain(key string) (string, bool) {
	field, _ := v10SplitKey(key)
	d, ok := v10DiffDomains[field]
	return d, ok
}

func v10CloneState(src *CMSState, path string) (*CMSState, error) {
	src.mu.RLock()
	raw, err := json.Marshal(src)
	src.mu.RUnlock()
	if err != nil {
		return nil, err
	}
	dst, err := NewCMSState(path)
	if err != nil {
		return nil, err
	}
	dst.mu.Lock()
	defer dst.mu.Unlock()
	fresh, _ := NewCMSState("")
	if err := json.Unmarshal(raw, fresh); err != nil {
		return nil, err
	}
	v10AssignFields(dst, fresh, func() map[string]bool {
		m := make(map[string]bool, len(v10StateFieldIndex))
		for tag := range v10StateFieldIndex {
			m[tag] = true
		}
		return m
	}())
	// Infrastructure fields are excluded from v10AssignFields; copy them explicitly so staging can read media.
	dst.StorageProfiles, dst.StorageRoutingRules, dst.StorageObjects = fresh.StorageProfiles, fresh.StorageRoutingRules, fresh.StorageObjects
	dst.V9SigningKey = fresh.V9SigningKey
	dst.ensureV9MapsLocked()
	dst.ensureV11MapsLocked()
	dst.ensureV12MapsLocked()
	return dst, dst.persistLocked()
}

func v10LiveBookingsCountLocked(s *CMSState) int {
	if s == nil {
		return 0
	}
	return len(s.BookingHolds) + len(s.BookingAppointments) + len(s.BookingPasses) + len(s.BookingPolls) +
		len(s.BookingOrders) + len(s.BookingTickets) + len(s.BookingRSVPs) + len(s.BookingWaitlist)
}

// v10ComparableLeaf strips embedded live operational counters/state from configuration entities so
// live ticket sales, promo redemptions, or round-robin/CalDAV busy updates do not trigger false conflicts.
func v10ComparableLeaf(key string, raw []byte) []byte {
	if len(raw) == 0 {
		return raw
	}
	field, _ := v10SplitKey(key)
	switch field {
	case "booking_events":
		var ev BookingEventSeries
		if json.Unmarshal(raw, &ev) == nil {
			ev.TicketTiers = slices.Clone(ev.TicketTiers)
			for i := range ev.TicketTiers {
				ev.TicketTiers[i].SoldCount = 0
			}
			if norm, err := json.Marshal(ev); err == nil {
				return norm
			}
		}
	case "booking_promos":
		var pc BookingPromoCode
		if json.Unmarshal(raw, &pc) == nil {
			pc.UsedCount = 0
			if norm, err := json.Marshal(pc); err == nil {
				return norm
			}
		}
	case "booking_providers":
		var pv BookingProvider
		if json.Unmarshal(raw, &pv) == nil {
			pv.LastAssignedAt = time.Time{}
			pv.FeedSecretNonce = ""
			pv.PortalToken = ""
			pv.ExternalBusy = nil
			if norm, err := json.Marshal(pv); err == nil {
				return norm
			}
		}
	}
	return raw
}

// v10MergeLiveBookingOperationalFieldsLocked preserves live operational counters and tokens on
// promoted booking configuration entities when PreserveLiveOperationalData is true.
func v10MergeLiveBookingOperationalFieldsLocked(dst *CMSState, key string, raw []byte) []byte {
	if dst == nil || len(raw) == 0 {
		return raw
	}
	field, id := v10SplitKey(key)
	switch field {
	case "booking_events":
		var ev BookingEventSeries
		if json.Unmarshal(raw, &ev) != nil {
			return raw
		}
		liveEv, hadLive := dst.BookingEvents[id]
		liveSold := make(map[string]int, len(liveEv.TicketTiers))
		if hadLive {
			for _, t := range liveEv.TicketTiers {
				liveSold[t.ID] = t.SoldCount
			}
		}
		ev.TicketTiers = slices.Clone(ev.TicketTiers)
		for i := range ev.TicketTiers {
			if sold, ok := liveSold[ev.TicketTiers[i].ID]; ok {
				ev.TicketTiers[i].SoldCount = sold
			} else {
				ev.TicketTiers[i].SoldCount = 0
			}
		}
		if merged, err := json.Marshal(ev); err == nil {
			return merged
		}
	case "booking_promos":
		var pc BookingPromoCode
		if json.Unmarshal(raw, &pc) != nil {
			return raw
		}
		if livePC, ok := dst.BookingPromos[id]; ok {
			pc.UsedCount = livePC.UsedCount
		} else {
			pc.UsedCount = 0
		}
		if merged, err := json.Marshal(pc); err == nil {
			return merged
		}
	case "booking_providers":
		var pv BookingProvider
		if json.Unmarshal(raw, &pv) != nil {
			return raw
		}
		if livePV, ok := dst.BookingProviders[id]; ok {
			pv.LastAssignedAt = livePV.LastAssignedAt
			if livePV.FeedSecretNonce != "" {
				pv.FeedSecretNonce = livePV.FeedSecretNonce
			}
			if livePV.PortalToken != "" {
				pv.PortalToken = livePV.PortalToken
			}
			pv.ExternalBusy = slices.Clone(livePV.ExternalBusy)
		} else {
			pv.LastAssignedAt = time.Time{}
			pv.ExternalBusy = nil
		}
		if merged, err := json.Marshal(pv); err == nil {
			return merged
		}
	}
	return raw
}

// v10DiffLeaves extracts diffable leaves (domain state + active theme) of a panel.
func (p *Panel) v10DiffLeaves() (map[string][]byte, error) {
	all, err := v10StateLeaves(p.cms)
	if err != nil {
		return nil, err
	}
	out := make(map[string][]byte, len(all))
	for k, v := range all {
		if _, ok := v10DiffDomain(k); ok {
			out[k] = v
		}
	}
	if th := p.v10ActiveThemeID(); th != "" {
		out[v10ThemeLeafKey], _ = json.Marshal(th)
	}
	return out, nil
}

// v10NewStagingChild builds a lightweight *Panel view bound to a staging CMSState. It shares media, storage,
// CSRF, audit, realtime, and V10 runtimes with the live panel; registries are cloned so they never race.
func (p *Panel) v10NewStagingChild(env StagingEnvironment, st *CMSState, themeID string) *Panel {
	cfg := p.cfg
	cfg.CMS, cfg.CMSBackend, cfg.ClusterReplicator = st, nil, nil
	cfg.DataDir, cfg.ACFJSONDir = "", ""
	p.mu.RLock()
	child := &Panel{
		cfg: cfg, prefix: p.prefix, store: p.store, audit: p.audit, media: p.media, cms: st, collab: p.collab,
		assistant: p.assistant, csrf: p.csrf, formLimiter: p.formLimiter, uploads: p.uploads, inFlightSem: p.inFlightSem,
		maxReqBytes: p.maxReqBytes, maxUpBytes: p.maxUpBytes, seenVisitors: make(map[string]string),
		resources: maps2(p.resources), contentTypes: maps2(p.contentTypes), taxonomies: maps2(p.taxonomies),
		fieldGroups: maps2(p.fieldGroups), optionsPages: maps2(p.optionsPages), metaBoxes: maps2(p.metaBoxes),
		publicForms: maps2(p.publicForms), customBlocks: maps2(p.customBlocks),
		patterns: maps2(p.patterns), themes: maps2(p.themes), plugins: maps2(p.plugins), pluginOrder: slices.Clone(p.pluginOrder),
		locales: maps2(p.locales), activeThemeID: p.activeThemeID,
		widgets: slices.Clone(p.widgets), settings: maps2(p.settings), searchHooks: slices.Clone(p.searchHooks),
		mediaHooks: slices.Clone(p.mediaHooks), rtHub: p.rtHub, v9: p.v9, v10: p.v10,
		v10parent: p, v10envID: env.ID, v10envSlug: env.Slug, v10envName: env.Name,
	}
	p.mu.RUnlock()
	if themeID != "" {
		if _, ok := child.themes[themeID]; ok {
			child.activeThemeID = themeID
		}
	}
	child.hydratePersistedV7Schemas()
	return child
}

func maps2[K comparable, V any](m map[K]V) map[K]V {
	out := make(map[K]V, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func v10ThemeFromLeaves(leaves map[string][]byte) string {
	var th string
	if raw, ok := leaves[v10ThemeLeafKey]; ok {
		_ = json.Unmarshal(raw, &th)
	}
	return th
}

// CreateStagingEnvironment clones live state into an instant copy-on-write sandbox (media blobs are shared,
// never duplicated) and captures the 3-way diff Base.
func (p *Panel) CreateStagingEnvironment(ctx context.Context, pr *Principal, name, slug, description string) (StagingEnvironment, error) {
	if err := p.checkCapability(ctx, pr, "staging.create", "staging", "manage_options"); err != nil {
		return StagingEnvironment{}, err
	}
	root := p.v10root()
	tid := effectiveTenantID(pr, true)
	verr := &ValidationError{}
	name = strings.TrimSpace(name)
	if name == "" {
		verr.Add("name", "Name is required")
	}
	if len(name) > 120 {
		verr.Add("name", "Name is too long")
	}
	slug = Slugify(strings.TrimSpace(slug))
	if slug == "" {
		slug = Slugify(name)
	}
	if slug == "" || len(slug) > 64 {
		verr.Add("slug", "A valid slug is required")
	}
	root.v10.mu.RLock()
	for _, e := range root.v10.st.Staging {
		if e.Slug == slug && e.TenantID == tid {
			verr.Add("slug", "A staging environment with this slug already exists")
		}
	}
	root.v10.mu.RUnlock()
	if len(verr.Errors) > 0 {
		return StagingEnvironment{}, verr
	}
	now := time.Now().UTC()
	env := StagingEnvironment{ID: newRandomID("stg"), TenantID: tid, Slug: slug, Name: name, Description: strings.TrimSpace(description),
		Status: "active", CreatedBy: v10Actor(pr), CreatedAt: now, UpdatedAt: now}
	base, err := root.v10DiffLeaves()
	if err != nil {
		return StagingEnvironment{}, err
	}
	env.BaseSnapshotID = root.v10BaseID(base)
	statePath := ""
	if root.v10.dataDir != "" {
		statePath = filepath.Join(root.v10.envDir(env.ID), "cms.json")
	}
	st, err := v10CloneState(root.cms, statePath)
	if err != nil {
		return StagingEnvironment{}, err
	}
	child := root.v10NewStagingChild(env, st, v10ThemeFromLeaves(base))
	if err := root.v10.persistBase(env.ID, base); err != nil {
		return StagingEnvironment{}, err
	}
	root.v10.mu.Lock()
	root.v10.st.Staging[env.ID] = env
	root.v10.bases[env.ID] = base
	root.v10.children[env.ID] = child
	perr := root.v10.persistLocked()
	root.v10.mu.Unlock()
	if perr != nil {
		return StagingEnvironment{}, perr
	}
	if err := root.recordAudit(ctx, pr, "staging.created", "staging", env.ID, fmt.Sprintf("Created staging environment %q (%s)", env.Name, env.Slug), nil); err != nil {
		return StagingEnvironment{}, err
	}
	root.v10EmitJob(pr, "staging_promote", fmt.Sprintf("Staging environment %q is ready (copy-on-write, shared media).", env.Name))
	return env, nil
}

func (p *Panel) v10BaseID(base map[string][]byte) string {
	digests := make([]BackupLeafDigest, 0, len(base))
	for k, v := range base {
		digests = append(digests, BackupLeafDigest{Key: k, SHA256: v10Digest(v)})
	}
	return "base-" + ComputeBackupMerkleRoot(digests)[:16]
}

// ListStagingEnvironments lists environments visible to tid (newest first).
func (p *Panel) ListStagingEnvironments(tid string) []StagingEnvironment {
	root := p.v10root()
	root.v10.mu.RLock()
	out := make([]StagingEnvironment, 0, len(root.v10.st.Staging))
	for _, e := range root.v10.st.Staging {
		if v9TenantVisible(e.TenantID, tid) {
			out = append(out, e)
		}
	}
	root.v10.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

// GetStagingEnvironment resolves an environment by ID or slug.
func (p *Panel) GetStagingEnvironment(tid, idOrSlug string) (StagingEnvironment, bool) {
	root := p.v10root()
	key := strings.TrimSpace(idOrSlug)
	if key == "" {
		return StagingEnvironment{}, false
	}
	root.v10.mu.RLock()
	defer root.v10.mu.RUnlock()
	if e, ok := root.v10.st.Staging[key]; ok && v9TenantVisible(e.TenantID, tid) {
		return e, true
	}
	var found *StagingEnvironment
	for _, e := range root.v10.st.Staging {
		if e.Slug == key && v9TenantVisible(e.TenantID, tid) {
			if e.TenantID == tid {
				return e, true
			}
			cp := e
			found = &cp
		}
	}
	if found != nil {
		return *found, true
	}
	return StagingEnvironment{}, false
}

// StagingPanel returns a lightweight *Panel bound to the staging environment's CMSState (sharing V9 media,
// storage, CSRF, audit, and realtime with the live panel). Archived environments are not returned.
func (p *Panel) StagingPanel(tid, idOrSlug string) (*Panel, bool) {
	root := p.v10root()
	env, ok := root.GetStagingEnvironment(tid, idOrSlug)
	if !ok || env.Status == "archived" {
		return nil, false
	}
	root.v10.mu.RLock()
	child := root.v10.children[env.ID]
	base := root.v10.bases[env.ID]
	root.v10.mu.RUnlock()
	if child != nil {
		return child, true
	}
	statePath := ""
	if root.v10.dataDir != "" {
		statePath = filepath.Join(root.v10.envDir(env.ID), "cms.json")
	}
	var st *CMSState
	var err error
	if statePath != "" {
		if _, statErr := os.Stat(statePath); statErr == nil {
			st, err = NewCMSState(statePath)
		}
	}
	if st == nil || err != nil {
		if st, err = v10CloneState(root.cms, statePath); err != nil {
			return nil, false
		}
	}
	child = root.v10NewStagingChild(env, st, v10ThemeFromLeaves(base))
	root.v10.mu.Lock()
	if existing := root.v10.children[env.ID]; existing != nil {
		child = existing
	} else {
		root.v10.children[env.ID] = child
	}
	root.v10.mu.Unlock()
	return child, true
}

func (p *Panel) v10EnvAndChild(tid, idOrSlug string) (StagingEnvironment, *Panel, map[string][]byte, error) {
	env, ok := p.GetStagingEnvironment(tid, idOrSlug)
	if !ok {
		return StagingEnvironment{}, nil, nil, ErrNotFound
	}
	child, ok := p.StagingPanel(tid, env.ID)
	if !ok {
		return StagingEnvironment{}, nil, nil, fmt.Errorf("%w: staging environment %q is archived", ErrConflict, env.Slug)
	}
	p.v10.mu.RLock()
	base := p.v10.bases[env.ID]
	p.v10.mu.RUnlock()
	if base == nil {
		base = map[string][]byte{}
	}
	return env, child, base, nil
}

// DiffStagingEnvironment computes the 3-way structural diff (Base, Staging, Live). An entity is a conflict
// only when Staging != Base AND Live != Base AND Staging != Live.
func (p *Panel) DiffStagingEnvironment(ctx context.Context, pr *Principal, idOrSlug string) (StagingDiffReport, error) {
	if err := p.checkCapability(ctx, pr, "staging.diff", "staging", "manage_options"); err != nil {
		return StagingDiffReport{}, err
	}
	root := p.v10root()
	env, child, base, err := root.v10EnvAndChild(effectiveTenantID(pr, true), idOrSlug)
	if err != nil {
		return StagingDiffReport{}, err
	}
	rep, _, _, err := root.v10Diff(env, child, base)
	return rep, err
}

func (p *Panel) v10Diff(env StagingEnvironment, child *Panel, base map[string][]byte) (StagingDiffReport, map[string][]byte, map[string][]byte, error) {
	stg, err := child.v10DiffLeaves()
	if err != nil {
		return StagingDiffReport{}, nil, nil, err
	}
	live, err := p.v10DiffLeaves()
	if err != nil {
		return StagingDiffReport{}, nil, nil, err
	}
	rep := StagingDiffReport{EnvID: env.ID, EnvName: env.Name, EnvSlug: env.Slug, BaseSnapshotID: env.BaseSnapshotID, Changes: []StagingEntityChange{}}
	keys := make(map[string]bool)
	for k := range base {
		keys[k] = true
	}
	for k := range stg {
		keys[k] = true
	}
	for k := range live {
		keys[k] = true
	}
	bridge := p.v10.getBridge()
	for k := range keys {
		domain, ok := v10DiffDomain(k)
		if !ok {
			continue
		}
		b, hasB := base[k]
		s, hasS := stg[k]
		l, hasL := live[k]
		bc := v10ComparableLeaf(k, b)
		sc := v10ComparableLeaf(k, s)
		lc := v10ComparableLeaf(k, l)
		stagingChanged := hasB != hasS || !bytes.Equal(bc, sc)
		if !stagingChanged {
			continue
		}
		if hasS == hasL && bytes.Equal(sc, lc) {
			continue // staging and live already agree; nothing to promote
		}
		liveChanged := hasB != hasL || !bytes.Equal(bc, lc)
		ch := StagingEntityChange{EntityKey: k, Domain: domain}
		switch {
		case !hasB && hasS:
			ch.ChangeType = "added"
		case hasB && !hasS:
			ch.ChangeType = "deleted"
		default:
			ch.ChangeType = "modified"
		}
		if liveChanged {
			ch.Conflict = true
			ch.ConflictReason = "Production changed this entity after the sandbox was created (Live ≠ Base ≠ Staging)."
		}
		titleSrc := s
		if !hasS {
			titleSrc = b
			if titleSrc == nil {
				titleSrc = l
			}
		}
		ch.Title = v10EntityTitle(k, titleSrc)
		before, after := "", ""
		if hasL {
			before = v10EntityText(k, lc)
		}
		if hasS {
			after = v10EntityText(k, sc)
		}
		var hunks []TextDiffHunk
		if bridge != nil {
			hunks = bridge.DiffTextLines(before, after)
		}
		if hunks == nil {
			hunks = DiffTextLinesLCS(before, after)
		}
		ins, del := 0, 0
		for _, h := range hunks {
			switch h.Op {
			case "insert":
				ins++
			case "delete":
				del++
			}
		}
		if len(hunks) > v10MaxHunkLines {
			hunks = append(hunks[:v10MaxHunkLines], TextDiffHunk{Op: "equal", Line: fmt.Sprintf("… %d more lines", len(hunks)-v10MaxHunkLines)})
		}
		ch.Hunks = hunks
		ch.Summary = fmt.Sprintf("%s %s: +%d / −%d lines versus production", strings.ToUpper(ch.ChangeType[:1])+ch.ChangeType[1:], domain, ins, del)
		rep.Changes = append(rep.Changes, ch)
		switch ch.ChangeType {
		case "added":
			rep.AddedCount++
		case "deleted":
			rep.DeletedCount++
		default:
			rep.ModifiedCount++
		}
		if ch.Conflict {
			rep.ConflictCount++
		}
	}
	order := map[string]int{"content": 0, "cpt_acf": 1, "theme": 2, "menu": 3, "settings": 4, "booking": 5}
	sort.Slice(rep.Changes, func(i, j int) bool {
		a, b := rep.Changes[i], rep.Changes[j]
		if a.Conflict != b.Conflict {
			return a.Conflict
		}
		if order[a.Domain] != order[b.Domain] {
			return order[a.Domain] < order[b.Domain]
		}
		if a.Title != b.Title {
			return a.Title < b.Title
		}
		return a.EntityKey < b.EntityKey
	})
	p.cms.mu.RLock()
	rep.PreservedLiveCounts = map[string]int{
		"comments": len(p.cms.Comments), "users": len(p.cms.Users),
		"form_submissions": len(p.cms.FormSubmissions), "analytics": len(p.cms.Analytics),
		"bookings": v10LiveBookingsCountLocked(p.cms),
	}
	p.cms.mu.RUnlock()
	return rep, stg, live, nil
}

func v10EntityTitle(key string, raw []byte) string {
	field, id := v10SplitKey(key)
	if key == v10ThemeLeafKey {
		var th string
		_ = json.Unmarshal(raw, &th)
		return "Active theme: " + th
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) == nil {
		for _, k := range []string{"title", "name", "label", "menu_title", "slug", "location"} {
			if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
				return s
			}
		}
	}
	switch field {
	case "settings":
		return "Settings: " + id
	case "options_values":
		return "Options: " + id
	case "global_styles":
		return "Global styles: " + id
	}
	if id == "" {
		return field
	}
	return field + " " + id
}

// v10EntityText renders a readable, line-oriented representation used for hunks.
func v10EntityText(key string, raw []byte) string {
	field, _ := v10SplitKey(key)
	if field == "content" {
		var it ContentItem
		if json.Unmarshal(raw, &it) == nil {
			var b strings.Builder
			fmt.Fprintf(&b, "Title: %s\nSlug: %s\nStatus: %s\n", it.Title, it.Slug, it.Status)
			if it.Excerpt != "" {
				fmt.Fprintf(&b, "Excerpt: %s\n", it.Excerpt)
			}
			if len(it.TermIDs) > 0 {
				fmt.Fprintf(&b, "Terms: %s\n", strings.Join(it.TermIDs, ", "))
			}
			for _, blk := range it.Blocks {
				switch {
				case blk.Text != "":
					for _, ln := range strings.Split(blk.Text, "\n") {
						fmt.Fprintf(&b, "[%s] %s\n", blk.Type, ln)
					}
				case len(blk.Items) > 0:
					for _, ln := range blk.Items {
						fmt.Fprintf(&b, "[%s] • %s\n", blk.Type, ln)
					}
				case blk.URL != "":
					fmt.Fprintf(&b, "[%s] %s\n", blk.Type, blk.URL)
				default:
					fmt.Fprintf(&b, "[%s]\n", blk.Type)
				}
			}
			if len(it.Fields) > 0 {
				for _, line := range formatFlattenedRecordLines(it.Fields, "Field ") {
					b.WriteString(line)
					b.WriteByte('\n')
				}
			}
			return b.String()
		}
	}
	var v any
	if json.Unmarshal(raw, &v) == nil {
		if pretty, err := json.MarshalIndent(v, "", "  "); err == nil {
			return string(pretty)
		}
	}
	return string(raw)
}

func v10SplitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimRight(s, "\n"), "\n")
}

// DiffTextLinesLCS is the built-in stdlib line differ (common prefix/suffix trimming + LCS dynamic
// programming within a bounded cell budget; beyond it, a whole-block replace is emitted).
func DiffTextLinesLCS(before, after string) []TextDiffHunk {
	a, b := v10SplitLines(before), v10SplitLines(after)
	out := make([]TextDiffHunk, 0, len(a)+len(b))
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		out = append(out, TextDiffHunk{Op: "equal", Line: a[pre]})
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	ma, mb := a[pre:len(a)-suf], b[pre:len(b)-suf]
	if len(ma)*len(mb) > v10LCSCellBudget {
		for _, l := range ma {
			out = append(out, TextDiffHunk{Op: "delete", Line: l})
		}
		for _, l := range mb {
			out = append(out, TextDiffHunk{Op: "insert", Line: l})
		}
	} else {
		n, m := len(ma), len(mb)
		dp := make([][]int32, n+1)
		for i := range dp {
			dp[i] = make([]int32, m+1)
		}
		for i := n - 1; i >= 0; i-- {
			for j := m - 1; j >= 0; j-- {
				if ma[i] == mb[j] {
					dp[i][j] = dp[i+1][j+1] + 1
				} else {
					dp[i][j] = max(dp[i+1][j], dp[i][j+1])
				}
			}
		}
		i, j := 0, 0
		for i < n && j < m {
			switch {
			case ma[i] == mb[j]:
				out = append(out, TextDiffHunk{Op: "equal", Line: ma[i]})
				i++
				j++
			case dp[i+1][j] >= dp[i][j+1]:
				out = append(out, TextDiffHunk{Op: "delete", Line: ma[i]})
				i++
			default:
				out = append(out, TextDiffHunk{Op: "insert", Line: mb[j]})
				j++
			}
		}
		for ; i < n; i++ {
			out = append(out, TextDiffHunk{Op: "delete", Line: ma[i]})
		}
		for ; j < m; j++ {
			out = append(out, TextDiffHunk{Op: "insert", Line: mb[j]})
		}
	}
	for k := len(a) - suf; k < len(a); k++ {
		out = append(out, TextDiffHunk{Op: "equal", Line: a[k]})
	}
	return out
}

// v10TagsForKey maps a promoted/restored entity to its surrogate keys.
func (p *Panel) v10TagsForKey(key string, raw []byte) []string {
	field, id := v10SplitKey(key)
	if field != "content" && field != "terms" {
		if i := strings.LastIndexByte(id, ':'); i >= 0 {
			id = id[i+1:] // tenant-scoped map keys ("<tenant>:<slug>")
		}
	}
	switch field {
	case "content":
		tags := []string{"post:" + id, "archive:home"}
		var it ContentItem
		if json.Unmarshal(raw, &it) == nil && it.Type != "" {
			tags = append(tags, "archive:"+it.Type)
		}
		return tags
	case "terms":
		return []string{"term:" + id, "archive:home"}
	case "menus":
		return []string{"menu:" + id}
	case "global_styles", "theme_active":
		return []string{"theme:active"}
	case "settings", "options_values":
		return []string{"options:" + id}
	case "dynamic_content_types":
		return []string{"type:" + id}
	case "booking_services":
		return []string{"service:" + id, "calendar:public"}
	case "booking_events":
		return []string{"event:" + id, "calendar:public"}
	case "booking_providers", "booking_resources", "booking_locations", "booking_links", "booking_routing_forms", "booking_packages", "booking_venues", "booking_promos":
		return []string{"calendar:public"}
	}
	return []string{"site"}
}

// PromoteStagingEnvironment applies selected staged entities (or every non-conflicting change when EntityKeys
// is empty) into production after a pre_merge_safety snapshot. Live comments, users, form submissions, and
// analytics are never overwritten when PreserveLiveOperationalData is true.
func (p *Panel) PromoteStagingEnvironment(ctx context.Context, pr *Principal, req StagingPromoteRequest) (StagingPromoteReport, error) {
	if err := p.checkCapability(ctx, pr, "staging.promote", "staging", "manage_options"); err != nil {
		return StagingPromoteReport{}, err
	}
	root := p.v10root()
	tid := effectiveTenantID(pr, true)
	env, child, base, err := root.v10EnvAndChild(tid, req.EnvID)
	if err != nil {
		return StagingPromoteReport{}, err
	}
	root.v10.restoreMu.Lock()
	defer root.v10.restoreMu.Unlock()
	diff, stg, _, err := root.v10Diff(env, child, base)
	if err != nil {
		return StagingPromoteReport{}, err
	}
	byKey := make(map[string]StagingEntityChange, len(diff.Changes))
	for _, ch := range diff.Changes {
		byKey[ch.EntityKey] = ch
	}
	var selected []string
	rep := StagingPromoteReport{EnvID: env.ID}
	if len(req.EntityKeys) == 0 {
		for _, ch := range diff.Changes {
			if ch.Conflict && !req.AllowOverwriteConflicts {
				rep.SkippedConflicts = append(rep.SkippedConflicts, ch.EntityKey)
				continue
			}
			selected = append(selected, ch.EntityKey)
		}
	} else {
		seen := make(map[string]bool)
		for _, k := range req.EntityKeys {
			k = strings.TrimSpace(k)
			ch, ok := byKey[k]
			if !ok || seen[k] {
				continue
			}
			seen[k] = true
			if ch.Conflict && !req.AllowOverwriteConflicts {
				rep.SkippedConflicts = append(rep.SkippedConflicts, k)
				continue
			}
			selected = append(selected, k)
		}
	}
	sort.Strings(selected)
	if len(selected) == 0 && req.PreserveLiveOperationalData {
		root.cms.mu.RLock()
		rep.PreservedLiveComments, rep.PreservedLiveUsers, rep.PreservedLiveSubmissions = len(root.cms.Comments), len(root.cms.Users), len(root.cms.FormSubmissions)
		rep.PreservedLiveBookings = v10LiveBookingsCountLocked(root.cms)
		root.cms.mu.RUnlock()
		rep.CompletedAt = time.Now().UTC()
		return rep, nil
	}
	safety, err := root.v10CreateSnapshot(ctx, pr, BackupCreateRequest{
		Label: "Pre-merge safety checkpoint", Note: fmt.Sprintf("Automatic checkpoint before promoting staging %q", env.Slug), Kind: BackupKindPreMergeSafety,
	})
	if err != nil {
		return StagingPromoteReport{}, fmt.Errorf("admin: pre-merge safety checkpoint: %w", err)
	}
	rep.SafetyCheckpointID = safety.ID

	// Staging revisions accompany promoted content so history stays coherent.
	child.cms.mu.RLock()
	stagingRevs := make(map[string][]ContentRevision)
	for _, k := range selected {
		if f, id := v10SplitKey(k); f == "content" {
			if revs, ok := child.cms.Revisions[id]; ok {
				stagingRevs[id] = slices.Clone(revs)
			}
		}
	}
	var opRaw []byte
	if !req.PreserveLiveOperationalData {
		opRaw, _ = json.Marshal(map[string]any{
			"comments":             child.cms.Comments,
			"users":                child.cms.Users,
			"form_submissions":     child.cms.FormSubmissions,
			"analytics":            child.cms.Analytics,
			"booking_holds":        child.cms.BookingHolds,
			"booking_appointments": child.cms.BookingAppointments,
			"booking_passes":       child.cms.BookingPasses,
			"booking_polls":        child.cms.BookingPolls,
			"booking_orders":       child.cms.BookingOrders,
			"booking_tickets":      child.cms.BookingTickets,
			"booking_rsvps":        child.cms.BookingRSVPs,
			"booking_waitlist":     child.cms.BookingWaitlist,
			"booking_events":       child.cms.BookingEvents,
			"booking_promos":       child.cms.BookingPromos,
			"booking_providers":    child.cms.BookingProviders,
		})
	}
	child.cms.mu.RUnlock()

	var themeID string
	var tags []string
	root.cms.mu.Lock()
	for _, k := range selected {
		raw, present := stg[k]
		if k == v10ThemeLeafKey {
			if present {
				_ = json.Unmarshal(raw, &themeID)
			}
			tags = append(tags, "theme:active")
			continue
		}
		if !present {
			raw = nil
		} else if req.PreserveLiveOperationalData {
			raw = v10MergeLiveBookingOperationalFieldsLocked(root.cms, k, raw)
		}
		if err := v10SetEntity(root.cms, k, raw); err != nil {
			root.cms.mu.Unlock()
			return StagingPromoteReport{}, err
		}
		if f, id := v10SplitKey(k); f == "content" {
			if raw == nil {
				delete(root.cms.Revisions, id)
			} else if revs, ok := stagingRevs[id]; ok {
				root.cms.Revisions[id] = revs
			}
		}
		tagSrc := raw
		if tagSrc == nil {
			tagSrc = base[k]
		}
		tags = append(tags, root.v10TagsForKey(k, tagSrc)...)
	}
	if opRaw != nil {
		var ops struct {
			Comments            map[string]Comment                `json:"comments"`
			Users               map[string]UserAccount            `json:"users"`
			FormSubmissions     map[string]FormSubmission         `json:"form_submissions"`
			Analytics           map[string]ContentAnalyticsMetric `json:"analytics"`
			BookingHolds        map[string]BookingCheckoutHold    `json:"booking_holds"`
			BookingAppointments map[string]BookingAppointment     `json:"booking_appointments"`
			BookingPasses       map[string]BookingCustomerPass    `json:"booking_passes"`
			BookingPolls        map[string]BookingMeetingPoll     `json:"booking_polls"`
			BookingOrders       map[string]BookingTicketOrder     `json:"booking_orders"`
			BookingTickets      map[string]BookingIssuedTicket    `json:"booking_tickets"`
			BookingRSVPs        map[string]BookingRSVPEntry       `json:"booking_rsvps"`
			BookingWaitlist     map[string]BookingWaitlistEntry   `json:"booking_waitlist"`
			BookingEvents       map[string]BookingEventSeries     `json:"booking_events"`
			BookingPromos       map[string]BookingPromoCode       `json:"booking_promos"`
			BookingProviders    map[string]BookingProvider        `json:"booking_providers"`
		}
		if json.Unmarshal(opRaw, &ops) == nil {
			root.cms.Comments, root.cms.Users, root.cms.FormSubmissions, root.cms.Analytics = ops.Comments, ops.Users, ops.FormSubmissions, ops.Analytics
			root.cms.BookingHolds, root.cms.BookingAppointments = ops.BookingHolds, ops.BookingAppointments
			root.cms.BookingPasses, root.cms.BookingPolls = ops.BookingPasses, ops.BookingPolls
			root.cms.BookingOrders, root.cms.BookingTickets = ops.BookingOrders, ops.BookingTickets
			root.cms.BookingRSVPs, root.cms.BookingWaitlist = ops.BookingRSVPs, ops.BookingWaitlist
			root.cms.ensureV9MapsLocked()
			root.cms.ensureV11MapsLocked()
			root.cms.ensureV12MapsLocked()
			for id, ev := range root.cms.BookingEvents {
				stgSold := make(map[string]int)
				if stgEv, ok := ops.BookingEvents[id]; ok {
					for _, t := range stgEv.TicketTiers {
						stgSold[t.ID] = t.SoldCount
					}
				}
				ev.TicketTiers = slices.Clone(ev.TicketTiers)
				for i := range ev.TicketTiers {
					ev.TicketTiers[i].SoldCount = stgSold[ev.TicketTiers[i].ID]
				}
				root.cms.BookingEvents[id] = ev
			}
			for id, pc := range root.cms.BookingPromos {
				if stgPC, ok := ops.BookingPromos[id]; ok {
					pc.UsedCount = stgPC.UsedCount
				} else {
					pc.UsedCount = 0
				}
				root.cms.BookingPromos[id] = pc
			}
			for id, pv := range root.cms.BookingProviders {
				if stgPV, ok := ops.BookingProviders[id]; ok {
					pv.LastAssignedAt = stgPV.LastAssignedAt
					pv.ExternalBusy = slices.Clone(stgPV.ExternalBusy)
					if stgPV.FeedSecretNonce != "" {
						pv.FeedSecretNonce = stgPV.FeedSecretNonce
					}
					if stgPV.PortalToken != "" {
						pv.PortalToken = stgPV.PortalToken
					}
				} else {
					pv.LastAssignedAt = time.Time{}
					pv.ExternalBusy = nil
				}
				root.cms.BookingProviders[id] = pv
			}
		}
	}
	if req.PreserveLiveOperationalData {
		rep.PreservedLiveComments, rep.PreservedLiveUsers, rep.PreservedLiveSubmissions = len(root.cms.Comments), len(root.cms.Users), len(root.cms.FormSubmissions)
		rep.PreservedLiveBookings = v10LiveBookingsCountLocked(root.cms)
	}
	perr := root.cms.persistLocked()
	root.cms.mu.Unlock()
	if perr != nil {
		return StagingPromoteReport{}, perr
	}
	if themeID != "" {
		root.mu.Lock()
		if _, ok := root.themes[themeID]; ok {
			root.activeThemeID = themeID
		}
		root.mu.Unlock()
	}
	root.hydratePersistedV7Schemas()
	root.invalidateTenantThemeSnapshots("", "")
	root.invalidateAdminBackofficeSnapshot("")

	// Rebase: promoted entities now match production, so they leave the pending diff.
	newBase := maps2(base)
	for _, k := range selected {
		if raw, ok := stg[k]; ok {
			newBase[k] = raw
		} else {
			delete(newBase, k)
		}
	}
	if err := root.v10.persistBase(env.ID, newBase); err != nil {
		return StagingPromoteReport{}, err
	}
	rep.AppliedCount, rep.AppliedKeys = len(selected), selected
	rep.CompletedAt = time.Now().UTC()
	root.v10.mu.Lock()
	root.v10.bases[env.ID] = newBase
	e := root.v10.st.Staging[env.ID]
	e.UpdatedAt, e.PromotedAt = rep.CompletedAt, rep.CompletedAt
	if len(rep.SkippedConflicts) == 0 && len(selected) == len(diff.Changes) {
		e.Status = "promoted"
	}
	root.v10.st.Staging[env.ID] = e
	_ = root.v10.persistLocked()
	root.v10.mu.Unlock()

	purged, _ := root.v10InvalidateTags(ctx, v10UniqueTags(tags))
	if err := root.recordAudit(ctx, pr, "staging.promoted", "staging", env.ID,
		fmt.Sprintf("Promoted %d entities from %q (%d conflicts skipped); purged %d edge entries", rep.AppliedCount, env.Slug, len(rep.SkippedConflicts), purged), nil); err != nil {
		return StagingPromoteReport{}, err
	}
	root.v10EmitJob(pr, "staging_promote", fmt.Sprintf("Promoted %d staged changes from %q to production; %d conflicts skipped; live comments/users preserved.", rep.AppliedCount, env.Name, len(rep.SkippedConflicts)))
	return rep, nil
}

func v10UniqueTags(tags []string) []string {
	seen := make(map[string]bool, len(tags))
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		t = strings.TrimSpace(t)
		if t != "" && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	sort.Strings(out)
	return out
}

// SyncLiveIntoStaging rebases the sandbox on current production: entities untouched in staging take the
// live value, staged edits are kept, and Base becomes the current live state.
func (p *Panel) SyncLiveIntoStaging(ctx context.Context, pr *Principal, idOrSlug string) (StagingDiffReport, error) {
	if err := p.checkCapability(ctx, pr, "staging.sync", "staging", "manage_options"); err != nil {
		return StagingDiffReport{}, err
	}
	root := p.v10root()
	env, child, base, err := root.v10EnvAndChild(effectiveTenantID(pr, true), idOrSlug)
	if err != nil {
		return StagingDiffReport{}, err
	}
	root.v10.restoreMu.Lock()
	stg, err := child.v10DiffLeaves()
	if err != nil {
		root.v10.restoreMu.Unlock()
		return StagingDiffReport{}, err
	}
	live, err := root.v10DiffLeaves()
	if err != nil {
		root.v10.restoreMu.Unlock()
		return StagingDiffReport{}, err
	}
	keys := make(map[string]bool)
	for k := range base {
		keys[k] = true
	}
	for k := range stg {
		keys[k] = true
	}
	for k := range live {
		keys[k] = true
	}
	var themeID string
	child.cms.mu.Lock()
	for k := range keys {
		b, hasB := base[k]
		s, hasS := stg[k]
		l, hasL := live[k]
		bc := v10ComparableLeaf(k, b)
		sc := v10ComparableLeaf(k, s)
		lc := v10ComparableLeaf(k, l)
		if hasB != hasS || !bytes.Equal(bc, sc) {
			continue // staged edit wins
		}
		if hasS == hasL && bytes.Equal(sc, lc) {
			continue
		}
		if k == v10ThemeLeafKey {
			_ = json.Unmarshal(l, &themeID)
			continue
		}
		var raw []byte
		if hasL {
			raw = l
		}
		_ = v10SetEntity(child.cms, k, raw)
	}
	_ = child.cms.persistLocked()
	child.cms.mu.Unlock()
	if themeID != "" {
		child.mu.Lock()
		if _, ok := child.themes[themeID]; ok {
			child.activeThemeID = themeID
		}
		child.mu.Unlock()
	}
	child.hydratePersistedV7Schemas()
	newBase := maps2(live)
	_ = root.v10.persistBase(env.ID, newBase)
	root.v10.mu.Lock()
	root.v10.bases[env.ID] = newBase
	e := root.v10.st.Staging[env.ID]
	e.BaseSnapshotID, e.UpdatedAt = root.v10BaseID(newBase), time.Now().UTC()
	if e.Status == "promoted" {
		e.Status = "active"
	}
	root.v10.st.Staging[env.ID] = e
	env = e
	_ = root.v10.persistLocked()
	root.v10.mu.Unlock()
	root.v10.restoreMu.Unlock()
	_ = root.recordAudit(ctx, pr, "staging.synced", "staging", env.ID, fmt.Sprintf("Rebased staging %q on production", env.Slug), nil)
	rep, _, _, err := root.v10Diff(env, child, newBase)
	return rep, err
}

// DeleteStagingEnvironment removes the sandbox, its cloned state, and its base.
func (p *Panel) DeleteStagingEnvironment(ctx context.Context, pr *Principal, idOrSlug string) error {
	if err := p.checkCapability(ctx, pr, "staging.delete", "staging", "manage_options"); err != nil {
		return err
	}
	root := p.v10root()
	env, ok := root.GetStagingEnvironment(effectiveTenantID(pr, true), idOrSlug)
	if !ok {
		return ErrNotFound
	}
	root.v10.mu.Lock()
	delete(root.v10.st.Staging, env.ID)
	delete(root.v10.bases, env.ID)
	delete(root.v10.children, env.ID)
	perr := root.v10.persistLocked()
	root.v10.mu.Unlock()
	if perr != nil {
		return perr
	}
	if root.v10.dataDir != "" {
		_ = os.RemoveAll(root.v10.envDir(env.ID))
	}
	return root.recordAudit(ctx, pr, "staging.deleted", "staging", env.ID, fmt.Sprintf("Deleted staging environment %q", env.Slug), nil)
}

// --- Portable clone bundles -------------------------------------------------

type v10CloneManifest struct {
	Format     string             `json:"format"`
	Version    int                `json:"version"`
	SiteURL    string             `json:"site_url,omitempty"`
	TenantID   string             `json:"tenant_id,omitempty"`
	CreatedAt  time.Time          `json:"created_at"`
	MerkleRoot string             `json:"merkle_root"`
	Leaves     []BackupLeafDigest `json:"leaves"`
}

const v10CloneFormat = "rawgo-clone-bundle"

// ExportPortableCloneBundle streams a zip bundle (rawgo-clone.json + leaves/<sha256>.bin) of the full site
// state (+ resources, + media blobs when includeMedia) and returns its Merkle root.
func (p *Panel) ExportPortableCloneBundle(ctx context.Context, pr *Principal, w io.Writer, includeMedia bool) (string, error) {
	if err := p.checkCapability(ctx, pr, "staging.clone.export", "staging", "export"); err != nil {
		return "", err
	}
	tid := effectiveTenantID(pr, true)
	leaves, err := p.v10CollectLeaves(ctx, tid, true, includeMedia)
	if err != nil {
		return "", err
	}
	keys := make([]string, 0, len(leaves))
	for k := range leaves {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	man := v10CloneManifest{Format: v10CloneFormat, Version: 1, SiteURL: strings.TrimRight(p.cfg.SiteURL, "/"), TenantID: tid, CreatedAt: time.Now().UTC()}
	for _, k := range keys {
		man.Leaves = append(man.Leaves, BackupLeafDigest{Key: k, SHA256: v10Digest(leaves[k]), SizeBytes: int64(len(leaves[k]))})
	}
	man.MerkleRoot = ComputeBackupMerkleRoot(man.Leaves)
	zw := zip.NewWriter(w)
	raw, _ := json.MarshalIndent(man, "", "  ")
	fw, err := zw.Create("rawgo-clone.json")
	if err != nil {
		return "", err
	}
	if _, err := fw.Write(raw); err != nil {
		return "", err
	}
	written := make(map[string]bool)
	for _, d := range man.Leaves {
		if written[d.SHA256] {
			continue
		}
		written[d.SHA256] = true
		fw, err := zw.Create("leaves/" + d.SHA256 + ".bin")
		if err != nil {
			return "", err
		}
		if _, err := fw.Write(leaves[d.Key]); err != nil {
			return "", err
		}
	}
	if err := zw.Close(); err != nil {
		return "", err
	}
	_ = p.recordAudit(ctx, pr, "staging.clone.exported", "staging", man.MerkleRoot[:16], fmt.Sprintf("Exported portable clone bundle (%d leaves)", len(man.Leaves)), nil)
	return man.MerkleRoot, nil
}

// ImportPortableCloneBundle verifies a clone bundle (per-leaf SHA-256 + Merkle root), rewrites the source
// site URL to targetSiteURL, and (unless dryRun) atomically replaces live state after a safety checkpoint.
func (p *Panel) ImportPortableCloneBundle(ctx context.Context, pr *Principal, r io.Reader, size int64, targetSiteURL string, dryRun bool) (BackupRestoreReport, error) {
	if err := p.checkCapability(ctx, pr, "staging.clone.import", "staging", "import"); err != nil {
		return BackupRestoreReport{}, err
	}
	if err := p.checkCapability(ctx, pr, "staging.clone.import", "staging", "manage_options"); err != nil {
		return BackupRestoreReport{}, err
	}
	root := p.v10root()
	limit := int64(v10MaxBundleBytes)
	if size > limit {
		return BackupRestoreReport{}, ErrPayloadTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return BackupRestoreReport{}, err
	}
	if int64(len(data)) > limit {
		return BackupRestoreReport{}, ErrPayloadTooLarge
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return BackupRestoreReport{}, fmt.Errorf("%w: not a zip clone bundle", ErrBackupIntegrity)
	}
	files := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		files[f.Name] = f
	}
	readFile := func(name string, max int64) ([]byte, error) {
		f, ok := files[name]
		if !ok {
			return nil, fmt.Errorf("%w: bundle entry %s missing", ErrBackupIntegrity, name)
		}
		if f.UncompressedSize64 > uint64(max) {
			return nil, ErrPayloadTooLarge
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		return io.ReadAll(io.LimitReader(rc, max+1))
	}
	rawMan, err := readFile("rawgo-clone.json", 256<<20)
	if err != nil {
		return BackupRestoreReport{}, err
	}
	var man v10CloneManifest
	if err := json.Unmarshal(rawMan, &man); err != nil || man.Format != v10CloneFormat {
		return BackupRestoreReport{}, fmt.Errorf("%w: invalid clone manifest", ErrBackupIntegrity)
	}
	if ComputeBackupMerkleRoot(man.Leaves) != man.MerkleRoot {
		return BackupRestoreReport{}, fmt.Errorf("%w: clone manifest Merkle root mismatch", ErrBackupIntegrity)
	}
	leaves := make(map[string][]byte, len(man.Leaves))
	cache := make(map[string][]byte)
	var total int64
	for _, d := range man.Leaves {
		b, ok := cache[d.SHA256]
		if !ok {
			if len(d.SHA256) != 64 || strings.Trim(d.SHA256, "0123456789abcdef") != "" {
				return BackupRestoreReport{}, fmt.Errorf("%w: invalid leaf digest", ErrBackupIntegrity)
			}
			b, err = readFile("leaves/"+d.SHA256+".bin", limit)
			if err != nil {
				return BackupRestoreReport{}, err
			}
			if v10Digest(b) != d.SHA256 {
				return BackupRestoreReport{}, fmt.Errorf("%w: leaf %s corrupt", ErrBackupIntegrity, d.Key)
			}
			total += int64(len(b))
			if total > limit {
				return BackupRestoreReport{}, ErrPayloadTooLarge
			}
			cache[d.SHA256] = b
		}
		leaves[d.Key] = b
	}
	target := strings.TrimRight(strings.TrimSpace(targetSiteURL), "/")
	if target != "" {
		if u, err := url.Parse(target); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			verr := &ValidationError{}
			verr.Add("target_site_url", "Must be an absolute http(s) URL")
			return BackupRestoreReport{}, verr
		}
	}
	if src := strings.TrimRight(man.SiteURL, "/"); src != "" && target != "" && src != target {
		for k, v := range leaves {
			if v10IsStateLeaf(k) || strings.HasPrefix(k, v10ResourcePrefix) {
				leaves[k] = bytes.ReplaceAll(v, []byte(src), []byte(target))
			}
		}
	}
	root.v10.restoreMu.Lock()
	defer root.v10.restoreMu.Unlock()
	rep, err := root.v10ApplyLeaves(ctx, pr, effectiveTenantID(pr, true), "clone:"+man.MerkleRoot[:16], leaves, BackupRestoreOptions{DryRun: dryRun}, true)
	if err != nil {
		return BackupRestoreReport{}, err
	}
	return rep, nil
}

// ---------------------------------------------------------------------------
// Pillar 3 — Surrogate-key edge cache, singleflight, SWR, CWV optimizer
// ---------------------------------------------------------------------------

const (
	v10EdgeShardCount = 32
	v10LatencyRing    = 4096
	v10EdgeMaxBody    = 32 << 20
)

type edgeEntry struct {
	key, host, pathQuery string
	status               int
	header               http.Header
	body, gz             []byte
	etag                 string
	tags                 []string
	hits                 atomic.Int64
	renderMicros         int64
	storedAt             time.Time
	expiresAt            time.Time
	staleUntil           time.Time
	size                 int64
	elem                 *list.Element
}

type edgeShard struct {
	mu      sync.Mutex
	entries map[string]*edgeEntry
	lru     *list.List
	tags    map[string]map[string]struct{}
	bytes   int64
}

type edgeResult struct {
	entry     *edgeEntry // non-nil when stored (shareable)
	status    int
	header    http.Header
	body      []byte
	shareable bool
}

type edgeFlight struct {
	done chan struct{}
	res  *edgeResult
}

type edgeCache struct {
	shards        [v10EdgeShardCount]edgeShard
	flightMu      sync.Mutex
	flights       map[string]*edgeFlight
	revalWG       sync.WaitGroup
	hits          atomic.Int64
	misses        atomic.Int64
	staleHits     atomic.Int64
	coalesced     atomic.Int64
	bypassed      atomic.Int64
	invalidations atomic.Int64
	latMu         sync.Mutex
	lat           []int64
	latPos        int
	latN          int
}

func newEdgeCache() *edgeCache {
	ec := &edgeCache{flights: make(map[string]*edgeFlight), lat: make([]int64, v10LatencyRing)}
	for i := range ec.shards {
		ec.shards[i].entries = make(map[string]*edgeEntry)
		ec.shards[i].lru = list.New()
		ec.shards[i].tags = make(map[string]map[string]struct{})
	}
	return ec
}

func (ec *edgeCache) shard(key string) *edgeShard {
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	return &ec.shards[h.Sum32()%v10EdgeShardCount]
}

func (ec *edgeCache) recordLatency(d time.Duration) {
	ec.latMu.Lock()
	ec.lat[ec.latPos] = d.Microseconds()
	ec.latPos = (ec.latPos + 1) % len(ec.lat)
	if ec.latN < len(ec.lat) {
		ec.latN++
	}
	ec.latMu.Unlock()
}

func (ec *edgeCache) percentiles() (p50, p95, p99 int64) {
	ec.latMu.Lock()
	vals := slices.Clone(ec.lat[:ec.latN])
	ec.latMu.Unlock()
	if len(vals) == 0 {
		return 0, 0, 0
	}
	slices.Sort(vals)
	at := func(q float64) int64 {
		idx := int(q*float64(len(vals)-1) + 0.5)
		return vals[min(max(idx, 0), len(vals)-1)]
	}
	return at(0.50), at(0.95), at(0.99)
}

type edgeLookupState int

const (
	edgeMiss edgeLookupState = iota
	edgeFresh
	edgeStale
)

func (ec *edgeCache) lookup(key string, now time.Time) (*edgeEntry, edgeLookupState) {
	sh := ec.shard(key)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	e, ok := sh.entries[key]
	if !ok {
		return nil, edgeMiss
	}
	switch {
	case now.Before(e.expiresAt):
		sh.lru.MoveToFront(e.elem)
		return e, edgeFresh
	case now.Before(e.staleUntil):
		sh.lru.MoveToFront(e.elem)
		return e, edgeStale
	}
	sh.removeLocked(e)
	return nil, edgeMiss
}

func (sh *edgeShard) removeLocked(e *edgeEntry) {
	if cur, ok := sh.entries[e.key]; !ok || cur != e {
		return
	}
	delete(sh.entries, e.key)
	if e.elem != nil {
		sh.lru.Remove(e.elem)
	}
	sh.bytes -= e.size
	for _, t := range e.tags {
		if set := sh.tags[t]; set != nil {
			delete(set, e.key)
			if len(set) == 0 {
				delete(sh.tags, t)
			}
		}
	}
}

func (ec *edgeCache) store(e *edgeEntry, cfg EdgePerformanceConfig) bool {
	perEntries := max(cfg.MaxEntries/v10EdgeShardCount, 1)
	perBytes := max(cfg.MaxBytes/v10EdgeShardCount, 64<<10)
	if e.size > perBytes {
		return false
	}
	sh := ec.shard(e.key)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if old, ok := sh.entries[e.key]; ok {
		sh.removeLocked(old)
	}
	e.elem = sh.lru.PushFront(e)
	sh.entries[e.key] = e
	sh.bytes += e.size
	for _, t := range e.tags {
		set := sh.tags[t]
		if set == nil {
			set = make(map[string]struct{})
			sh.tags[t] = set
		}
		set[e.key] = struct{}{}
	}
	for (len(sh.entries) > perEntries || sh.bytes > perBytes) && sh.lru.Len() > 1 {
		victim := sh.lru.Back().Value.(*edgeEntry)
		if victim == e {
			break
		}
		sh.removeLocked(victim)
	}
	return true
}

func (ec *edgeCache) invalidateTags(tags []string) int {
	n := 0
	for i := range ec.shards {
		sh := &ec.shards[i]
		sh.mu.Lock()
		for _, t := range tags {
			for k := range sh.tags[t] {
				if e, ok := sh.entries[k]; ok {
					sh.removeLocked(e)
					n++
				}
			}
		}
		sh.mu.Unlock()
	}
	ec.invalidations.Add(int64(n))
	return n
}

func (ec *edgeCache) invalidateWhere(match func(*edgeEntry) bool) int {
	n := 0
	for i := range ec.shards {
		sh := &ec.shards[i]
		sh.mu.Lock()
		for _, e := range sh.entries {
			if match(e) {
				sh.removeLocked(e)
				n++
			}
		}
		sh.mu.Unlock()
	}
	ec.invalidations.Add(int64(n))
	return n
}

func (ec *edgeCache) len() int {
	n := 0
	for i := range ec.shards {
		ec.shards[i].mu.Lock()
		n += len(ec.shards[i].entries)
		ec.shards[i].mu.Unlock()
	}
	return n
}

func (ec *edgeCache) hasFlight(key string) bool {
	ec.flightMu.Lock()
	defer ec.flightMu.Unlock()
	_, ok := ec.flights[key]
	return ok
}

// do coalesces concurrent fills for one key into a single upstream call. ok=false means the caller's
// context ended while waiting.
func (ec *edgeCache) do(ctx context.Context, key string, fn func() *edgeResult) (res *edgeResult, leader bool, ok bool) {
	ec.flightMu.Lock()
	if f, exists := ec.flights[key]; exists {
		ec.flightMu.Unlock()
		ec.coalesced.Add(1)
		select {
		case <-f.done:
			return f.res, false, true
		case <-ctx.Done():
			return nil, false, false
		}
	}
	f := &edgeFlight{done: make(chan struct{})}
	ec.flights[key] = f
	ec.flightMu.Unlock()
	defer func() {
		ec.flightMu.Lock()
		delete(ec.flights, key)
		ec.flightMu.Unlock()
		close(f.done)
	}()
	f.res = fn()
	return f.res, true, true
}

// edgeRecorder buffers the upstream response for the singleflight leader.
type edgeRecorder struct {
	hdr         http.Header
	status      int
	buf         bytes.Buffer
	wroteHeader bool
	overflow    bool
	tags        []string
}

func newEdgeRecorder() *edgeRecorder { return &edgeRecorder{hdr: make(http.Header)} }

func (r *edgeRecorder) Header() http.Header { return r.hdr }
func (r *edgeRecorder) WriteHeader(code int) {
	if !r.wroteHeader {
		r.status, r.wroteHeader = code, true
	}
}
func (r *edgeRecorder) Write(b []byte) (int, error) {
	if !r.wroteHeader {
		r.WriteHeader(http.StatusOK)
	}
	if r.buf.Len()+len(b) > v10EdgeMaxBody {
		r.overflow = true
	}
	return r.buf.Write(b)
}
func (r *edgeRecorder) Flush()                               {}
func (r *edgeRecorder) rawgoAddSurrogateKeys(keys ...string) { r.tags = append(r.tags, keys...) }

type edgeSurrogateRecorder interface{ rawgoAddSurrogateKeys(keys ...string) }

// RecordEdgeSurrogateKeys tags the current response with surrogate keys (e.g. "post:42", "type:post",
// "archive:home", "theme:active"). Inside WrapPublicEdgeCache the keys index the cached entry; elsewhere they
// are emitted as Cache-Tag / Surrogate-Key headers for downstream CDNs.
func RecordEdgeSurrogateKeys(w http.ResponseWriter, keys ...string) {
	clean := make([]string, 0, len(keys))
	for _, k := range keys {
		k = strings.TrimSpace(k)
		if k != "" && !strings.ContainsAny(k, ", \r\n\t") && len(k) <= 128 {
			clean = append(clean, k)
		}
	}
	if len(clean) == 0 || w == nil {
		return
	}
	for cur := w; cur != nil; {
		if rec, ok := cur.(edgeSurrogateRecorder); ok {
			rec.rawgoAddSurrogateKeys(clean...)
			return
		}
		u, ok := cur.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			break
		}
		cur = u.Unwrap()
	}
	existing := v10ParseTagHeader(w.Header().Get("Cache-Tag"))
	all := v10UniqueTags(append(existing, clean...))
	w.Header().Set("Cache-Tag", strings.Join(all, ","))
	w.Header().Set("Surrogate-Key", strings.Join(all, " "))
}

func v10ParseTagHeader(v string) []string {
	return strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' })
}

type edgeCacheHandler struct {
	p    *Panel
	next http.Handler
}

// WrapPublicEdgeCache wraps a public (anonymous) handler with the V10 surrogate-key edge cache. Requests that
// could be personalised are strictly BYPASSed (web cache deception guard).
func (p *Panel) WrapPublicEdgeCache(next http.Handler) http.Handler {
	root := p.v10root()
	if h, ok := next.(*edgeCacheHandler); ok && h.p == root {
		return h
	}
	h := &edgeCacheHandler{p: root, next: next}
	root.v10.mu.Lock()
	root.v10.warm = h
	root.v10.mu.Unlock()
	return h
}

var v10SessionCookiePrefixes = []string{"rawgo_", "rg_", "session", "sess", "auth", "wordpress_", "wp-", "wp_", "remember", "logged", "csrf", "xsrf", "phpsessid", "jsessionid", "connect.sid", "token", "jwt", "member"}
var v10PersonalizedPaths = []string{"/login", "/logout", "/register", "/account", "/my-account", "/cart", "/checkout", "/profile", "/members", "/dashboard", "/wp-login", "/wp-admin", "/portal", "/provider", "/booking/hold", "/booking/checkout", "/polls", "/checkin", "/caldav", "/cal"}

func (p *Panel) edgeBypassReason(r *http.Request, cfg EdgePerformanceConfig) string {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return "method"
	}
	if r.Header.Get("Authorization") != "" {
		return "authorization"
	}
	if strings.Contains(r.Header.Get("Accept"), "text/event-stream") || r.Header.Get("Upgrade") != "" || r.Header.Get("Range") != "" {
		return "stream"
	}
	path := r.URL.Path
	lp := strings.ToLower(path)
	if lp == p.prefix || strings.HasPrefix(lp, strings.ToLower(p.prefix)+"/") || strings.HasPrefix(lp, "/admin") || strings.Contains(lp, "/dl/file/") || strings.HasPrefix(lp, "/dl/") {
		return "admin_or_download"
	}
	personalized := false
	for _, pp := range v10PersonalizedPaths {
		if lp == pp || strings.HasPrefix(lp, pp+"/") {
			personalized = true
			break
		}
	}
	if personalized {
		return "personalized_route"
	}
	q := r.URL.Query()
	for _, k := range append([]string{"preview", "rg_env", "token", "theme_preview", "nocache", "preview_id"}, cfg.BypassQueryParams...) {
		if k = strings.TrimSpace(k); k != "" && q.Has(k) {
			return "query_" + k
		}
	}
	for _, c := range r.Cookies() {
		name := strings.ToLower(c.Name)
		for _, pre := range v10SessionCookiePrefixes {
			if strings.HasPrefix(name, pre) || strings.Contains(name, "session") {
				return "session_cookie"
			}
		}
	}
	return ""
}

var v10TrackingParams = map[string]bool{"fbclid": true, "gclid": true, "msclkid": true, "mc_cid": true, "mc_eid": true, "_ga": true}

func edgeCacheKey(r *http.Request) (key, host, pathQuery string) {
	host = strings.ToLower(r.Host)
	q := r.URL.Query()
	for k := range q {
		if v10TrackingParams[strings.ToLower(k)] || strings.HasPrefix(strings.ToLower(k), "utm_") {
			q.Del(k)
		}
	}
	pathQuery = r.URL.EscapedPath()
	if pathQuery == "" {
		pathQuery = "/"
	}
	if enc := q.Encode(); enc != "" {
		pathQuery += "?" + enc
	}
	return host + pathQuery, host, pathQuery
}

func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		f := strings.Split(strings.TrimSpace(part), ";")
		if strings.EqualFold(strings.TrimSpace(f[0]), "gzip") {
			if len(f) > 1 && strings.ReplaceAll(strings.TrimSpace(f[1]), " ", "") == "q=0" {
				return false
			}
			return true
		}
	}
	return false
}

func edgeCompressible(ct string) bool {
	ct = strings.ToLower(ct)
	return strings.HasPrefix(ct, "text/") || strings.Contains(ct, "json") || strings.Contains(ct, "javascript") ||
		strings.Contains(ct, "xml") || strings.Contains(ct, "svg")
}

func edgeETagMatch(inm string, etags ...string) bool {
	inm = strings.TrimSpace(inm)
	if inm == "" {
		return false
	}
	if inm == "*" {
		return true
	}
	for _, cand := range strings.Split(inm, ",") {
		cand = strings.TrimPrefix(strings.TrimSpace(cand), "W/")
		for _, e := range etags {
			if e != "" && cand == e {
				return true
			}
		}
	}
	return false
}

func edgeGzETag(etag string) string {
	if strings.HasSuffix(etag, `"`) && len(etag) > 1 {
		return etag[:len(etag)-1] + `-gz"`
	}
	return etag
}

var v10HopHeaders = map[string]bool{"Connection": true, "Keep-Alive": true, "Transfer-Encoding": true, "Te": true, "Trailer": true,
	"Upgrade": true, "Content-Length": true, "Date": true, "Set-Cookie": true, "X-Rawgo-Edge-Cache": true, "Etag": true,
	"Cache-Tag": true, "Surrogate-Key": true, "Age": true, "Content-Encoding": true, "Vary": true, "X-Rawgo-Edge-Cache-Control": true}

func (h *edgeCacheHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := h.p
	ec := p.v10.edge
	cfg := p.GetEdgePerformanceConfig("")
	start := time.Now()
	if !cfg.Enabled || p.edgeBypassReason(r, cfg) != "" {
		ec.bypassed.Add(1)
		w.Header().Set("X-RawGo-Edge-Cache", "BYPASS")
		h.next.ServeHTTP(w, r)
		return
	}
	key, host, pq := edgeCacheKey(r)
	if e, state := ec.lookup(key, start); e != nil {
		label := "HIT"
		if state == edgeStale {
			label = "STALE"
			ec.staleHits.Add(1)
			h.revalidate(r, key, host, pq, cfg)
		} else {
			ec.hits.Add(1)
		}
		e.hits.Add(1)
		edgeServeEntry(w, r, e, label, cfg)
		ec.recordLatency(time.Since(start))
		return
	}
	res, leader, ok := ec.do(r.Context(), key, func() *edgeResult { return h.fill(r, key, host, pq, cfg) })
	if !ok {
		return // client went away while coalesced
	}
	if res != nil && res.entry != nil {
		if leader {
			ec.misses.Add(1)
		} else {
			ec.hits.Add(1)
			res.entry.hits.Add(1)
		}
		label := "MISS"
		if !leader {
			label = "HIT"
		}
		edgeServeEntry(w, r, res.entry, label, cfg)
		ec.recordLatency(time.Since(start))
		return
	}
	ec.bypassed.Add(1)
	if leader && res != nil {
		hdr := w.Header()
		for k, vs := range res.header {
			if k == "Content-Length" {
				continue
			}
			hdr[k] = slices.Clone(vs)
		}
		hdr.Set("X-RawGo-Edge-Cache", "BYPASS")
		hdr.Set("Content-Length", strconv.Itoa(len(res.body)))
		w.WriteHeader(res.status)
		if r.Method != http.MethodHead {
			_, _ = w.Write(res.body)
		}
		return
	}
	// Coalesced waiter on an unshareable (personalised / non-200) result: never share it — render our own.
	w.Header().Set("X-RawGo-Edge-Cache", "BYPASS")
	h.next.ServeHTTP(w, r)
}

func (h *edgeCacheHandler) revalidate(r *http.Request, key, host, pq string, cfg EdgePerformanceConfig) {
	ec := h.p.v10.edge
	if ec.hasFlight(key) {
		return
	}
	req := r.Clone(context.WithoutCancel(r.Context()))
	ec.revalWG.Add(1)
	go func() {
		defer ec.revalWG.Done()
		_, _, _ = ec.do(context.Background(), key, func() *edgeResult { return h.fill(req, key, host, pq, cfg) })
	}()
}

// fill renders upstream once (leader), applies CWV/ETag/gzip processing, and stores the entry when safe.
func (h *edgeCacheHandler) fill(r *http.Request, key, host, pq string, cfg EdgePerformanceConfig) (res *edgeResult) {
	p := h.p
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 30*time.Second)
	defer cancel()
	req := r.Clone(ctx)
	req.Method = http.MethodGet
	for _, hk := range []string{"If-None-Match", "If-Modified-Since", "If-Match", "If-Range", "Accept-Encoding", "Range"} {
		req.Header.Del(hk)
	}
	rec := newEdgeRecorder()
	t0 := time.Now()
	func() {
		defer func() {
			if rv := recover(); rv != nil {
				rec = newEdgeRecorder()
				rec.status = http.StatusInternalServerError
				rec.wroteHeader = true
				_, _ = rec.buf.WriteString("internal server error")
			}
		}()
		h.next.ServeHTTP(rec, req)
	}()
	render := time.Since(t0)
	status := rec.status
	if status == 0 {
		status = http.StatusOK
	}
	body := rec.buf.Bytes()
	hdr := rec.hdr
	res = &edgeResult{status: status, header: hdr, body: body}
	cc := strings.ToLower(hdr.Get("Cache-Control"))
	vary := strings.ToLower(hdr.Get("Vary"))
	ct := hdr.Get("Content-Type")
	if ct == "" && len(body) > 0 {
		ct = http.DetectContentType(body)
		hdr.Set("Content-Type", ct)
	}
	cacheable := status == http.StatusOK && len(hdr.Values("Set-Cookie")) == 0 && !strings.Contains(cc, "private") &&
		!strings.Contains(vary, "cookie") && !strings.Contains(vary, "authorization") && !strings.Contains(vary, "*") &&
		!rec.overflow && hdr.Get("Content-Encoding") == "" && !strings.Contains(strings.ToLower(ct), "event-stream") &&
		!strings.EqualFold(hdr.Get("X-RawGo-Edge-Cache-Control"), "bypass")
	if !cacheable {
		return res
	}
	tags := v10UniqueTags(append(rec.tags, append(v10ParseTagHeader(hdr.Get("Cache-Tag")), v10ParseTagHeader(hdr.Get("Surrogate-Key"))...)...))
	if strings.HasPrefix(strings.ToLower(ct), "text/html") && (cfg.EnableCWVImageHints || cfg.EnableSpeculationPrefetch) {
		out, preload, injected := edgeOptimizeHTML(body, p.prefix, cfg.EnableCWVImageHints, cfg.EnableSpeculationPrefetch)
		body = out
		if preload != "" {
			hdr.Add("Link", "<"+preload+">; rel=preload; as=image; fetchpriority=high")
		}
		if injected {
			if csp := hdr.Get("Content-Security-Policy"); csp != "" {
				hdr.Set("Content-Security-Policy", edgeAllowInlineSpeculationRules(csp))
			}
		}
	}
	stored := make(http.Header, len(hdr))
	for k, vs := range hdr {
		if !v10HopHeaders[http.CanonicalHeaderKey(k)] {
			stored[k] = slices.Clone(vs)
		}
	}
	if c := strings.ToLower(stored.Get("Cache-Control")); c == "" || strings.Contains(c, "no-store") {
		stored.Set("Cache-Control", fmt.Sprintf("public, max-age=0, must-revalidate, s-maxage=%d, stale-while-revalidate=%d", cfg.DefaultTTLSeconds, cfg.StaleWhileRevalidateSeconds))
	}
	now := time.Now()
	ttl := time.Duration(max(cfg.DefaultTTLSeconds, 1)) * time.Second
	e := &edgeEntry{key: key, host: host, pathQuery: pq, status: status, header: stored, body: bytes.Clone(body),
		etag: `"` + v10Digest(body)[:32] + `"`, tags: tags, renderMicros: render.Microseconds(), storedAt: now,
		expiresAt: now.Add(ttl), staleUntil: now.Add(ttl + time.Duration(max(cfg.StaleWhileRevalidateSeconds, 0))*time.Second)}
	if cfg.EnableGzip && edgeCompressible(ct) && len(body) >= 512 {
		var gzbuf bytes.Buffer
		zw, _ := gzip.NewWriterLevel(&gzbuf, gzip.BestSpeed)
		_, _ = zw.Write(body)
		if zw.Close() == nil && gzbuf.Len() < len(body) {
			e.gz = gzbuf.Bytes()
		}
	}
	e.size = int64(len(e.body)+len(e.gz)) + 512
	if !p.v10.edge.store(e, cfg) {
		res.header, res.body = hdr, body
		return res
	}
	if b := p.v10.getBridge(); b != nil {
		_ = b.OnEdgeCacheStore(ctx, key, EdgeCacheEntry{Key: key, URL: host + pq, StatusCode: status, ContentType: ct, Bytes: int64(len(e.body)),
			ETag: e.etag, SurrogateKeys: slices.Clone(tags), RenderMicros: e.renderMicros, ExpiresAt: e.expiresAt, StaleUntil: e.staleUntil,
			Header: stored.Clone(), Body: e.body})
	}
	res.entry, res.shareable = e, true
	return res
}

func edgeServeEntry(w http.ResponseWriter, r *http.Request, e *edgeEntry, label string, cfg EdgePerformanceConfig) {
	h := w.Header()
	for k, vs := range e.header {
		h[k] = slices.Clone(vs)
	}
	h.Set("X-RawGo-Edge-Cache", label)
	if len(e.tags) > 0 {
		h.Set("Cache-Tag", strings.Join(e.tags, ","))
		h.Set("Surrogate-Key", strings.Join(e.tags, " "))
	}
	h.Set("Age", strconv.FormatInt(int64(max(time.Since(e.storedAt).Seconds(), 0)), 10))
	body, etag := e.body, e.etag
	if e.gz != nil {
		h.Set("Vary", "Accept-Encoding")
		if acceptsGzip(r) {
			body, etag = e.gz, edgeGzETag(e.etag)
			h.Set("Content-Encoding", "gzip")
		}
	}
	if cfg.EnableETag304 {
		h.Set("ETag", etag)
		if edgeETagMatch(r.Header.Get("If-None-Match"), e.etag, edgeGzETag(e.etag)) {
			h.Del("Content-Length")
			h.Del("Content-Type")
			h.Del("Content-Encoding")
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(e.status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

// edgeAllowInlineSpeculationRules adds the CSP 'inline-speculation-rules' keyword (which only authorises
// <script type="speculationrules"> JSON, never executable script) to script-src.
func edgeAllowInlineSpeculationRules(csp string) string {
	parts := strings.Split(csp, ";")
	var defaultSrc string
	found := false
	for i, part := range parts {
		f := strings.Fields(part)
		if len(f) == 0 {
			continue
		}
		switch strings.ToLower(f[0]) {
		case "script-src":
			found = true
			if !strings.Contains(part, "'inline-speculation-rules'") && !strings.Contains(part, "'unsafe-inline'") {
				parts[i] = strings.TrimRight(part, " ") + " 'inline-speculation-rules'"
			}
		case "default-src":
			defaultSrc = strings.Join(f[1:], " ")
		}
	}
	if !found && defaultSrc != "" {
		parts = append(parts, " script-src "+defaultSrc+" 'inline-speculation-rules'")
	}
	return strings.Join(parts, ";")
}

func v10ASCIILower(b []byte) []byte {
	out := make([]byte, len(b))
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		out[i] = c
	}
	return out
}

func v10TagEnd(b []byte, from int) int {
	var quote byte
	for i := from; i < len(b); i++ {
		c := b[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '>':
			return i
		}
	}
	return -1
}

func v10HasAttr(lowerTag []byte, name string) bool {
	for _, sep := range []string{" ", "\n", "\t", "\r", "/"} {
		if bytes.Contains(lowerTag, []byte(sep+name+"=")) {
			return true
		}
	}
	return false
}

func v10AttrValue(tag []byte, lowerTag []byte, name string) string {
	for _, sep := range []string{" ", "\n", "\t", "\r"} {
		idx := bytes.Index(lowerTag, []byte(sep+name+"="))
		if idx < 0 {
			continue
		}
		i := idx + len(sep) + len(name) + 1
		if i >= len(tag) {
			return ""
		}
		if q := tag[i]; q == '"' || q == '\'' {
			end := bytes.IndexByte(tag[i+1:], q)
			if end < 0 {
				return ""
			}
			return string(tag[i+1 : i+1+end])
		}
		end := i
		for end < len(tag) && tag[end] != ' ' && tag[end] != '>' && tag[end] != '/' {
			end++
		}
		return string(tag[i:end])
	}
	return ""
}

func v10SafePreloadURL(raw string) string {
	u := html.UnescapeString(strings.TrimSpace(raw))
	if u == "" || len(u) > 2048 || strings.ContainsAny(u, "<>\"' \t\r\n,;\\") {
		return ""
	}
	if strings.HasPrefix(u, "/") && !strings.HasPrefix(u, "//") {
		return u
	}
	if pu, err := url.Parse(u); err == nil && (pu.Scheme == "https" || pu.Scheme == "http") && pu.Host != "" {
		return u
	}
	return ""
}

// edgeOptimizeHTML applies safe Core Web Vitals hints: the first <img> lacking loading= becomes the LCP
// candidate (fetchpriority="high" decoding="async"), later ones get loading="lazy" decoding="async";
// <script>, <pre>, <code>, <textarea>, <noscript>, <template> and comments are never touched. Conservative
// same-origin speculation rules are injected before </body>.
func edgeOptimizeHTML(body []byte, adminPrefix string, imgHints, specRules bool) ([]byte, string, bool) {
	lower := v10ASCIILower(body)
	var out bytes.Buffer
	out.Grow(len(body) + 512)
	preload := ""
	promoted := false
	skipPairs := [][2]string{{"<script", "</script"}, {"<pre", "</pre"}, {"<code", "</code"}, {"<textarea", "</textarea"},
		{"<noscript", "</noscript"}, {"<template", "</template"}, {"<style", "</style"}, {"<!--", "-->"}}
	i := 0
	for imgHints && i < len(body) {
		lt := bytes.IndexByte(lower[i:], '<')
		if lt < 0 {
			break
		}
		lt += i
		out.Write(body[i:lt])
		skipped := false
		for _, sp := range skipPairs {
			if bytes.HasPrefix(lower[lt:], []byte(sp[0])) {
				next := lt + len(sp[0])
				if sp[0] != "<!--" && next < len(lower) && !(lower[next] == '>' || lower[next] == ' ' || lower[next] == '\n' || lower[next] == '\t' || lower[next] == '\r' || lower[next] == '/') {
					continue
				}
				end := bytes.Index(lower[next:], []byte(sp[1]))
				if end < 0 {
					out.Write(body[lt:])
					i = len(body)
				} else {
					stop := next + end + len(sp[1])
					out.Write(body[lt:stop])
					i = stop
				}
				skipped = true
				break
			}
		}
		if skipped {
			continue
		}
		if bytes.HasPrefix(lower[lt:], []byte("<img")) && lt+4 < len(lower) && (lower[lt+4] == ' ' || lower[lt+4] == '\n' || lower[lt+4] == '\t' || lower[lt+4] == '\r' || lower[lt+4] == '/') {
			end := v10TagEnd(body, lt)
			if end < 0 {
				out.Write(body[lt:])
				i = len(body)
				break
			}
			tag, ltag := body[lt:end+1], lower[lt:end+1]
			insertAt := len(tag) - 1
			if insertAt > 0 && tag[insertAt-1] == '/' {
				insertAt--
			}
			var add strings.Builder
			if !v10HasAttr(ltag, "loading") {
				if !promoted {
					promoted = true
					if !v10HasAttr(ltag, "fetchpriority") {
						add.WriteString(` fetchpriority="high"`)
					}
					if !v10HasAttr(ltag, "srcset") {
						preload = v10SafePreloadURL(v10AttrValue(tag, ltag, "src"))
					}
				} else {
					add.WriteString(` loading="lazy"`)
				}
				if !v10HasAttr(ltag, "decoding") {
					add.WriteString(` decoding="async"`)
				}
			}
			if add.Len() > 0 {
				head := bytes.TrimRight(tag[:insertAt], " ")
				out.Write(head)
				out.WriteString(add.String())
				out.Write(tag[insertAt:])
			} else {
				out.Write(tag)
			}
			i = end + 1
			continue
		}
		out.WriteByte(body[lt])
		i = lt + 1
	}
	if i < len(body) {
		out.Write(body[i:])
	}
	result := out.Bytes()
	injected := false
	if specRules {
		lres := v10ASCIILower(result)
		if !bytes.Contains(lres, []byte(`type="speculationrules"`)) {
			if idx := bytes.LastIndex(lres, []byte("</body>")); idx >= 0 {
				ap := strings.TrimRight(adminPrefix, "/")
				if ap == "" {
					ap = "/admin"
				}
				rules := `<script type="speculationrules">{"prefetch":[{"source":"document","where":{"and":[{"href_matches":"/*"},{"not":{"href_matches":["` +
					ap + `/*","/dl/*","/login*","/logout*","/*\\?*"]}},{"not":{"selector_matches":"[rel~=nofollow]"}}]},"eagerness":"conservative"}]}</script>`
				var b bytes.Buffer
				b.Grow(len(result) + len(rules))
				b.Write(result[:idx])
				b.WriteString(rules)
				b.Write(result[idx:])
				result = b.Bytes()
				injected = true
			}
		}
	}
	return result, preload, injected
}

// --- Edge configuration, invalidation, warming, stats -----------------------

func v10NormalizeEdgeConfig(cfg EdgePerformanceConfig) EdgePerformanceConfig {
	def := DefaultEdgePerformanceConfig()
	if cfg.DefaultTTLSeconds <= 0 {
		cfg.DefaultTTLSeconds = def.DefaultTTLSeconds
	}
	cfg.DefaultTTLSeconds = min(cfg.DefaultTTLSeconds, 7*24*3600)
	cfg.StaleWhileRevalidateSeconds = min(max(cfg.StaleWhileRevalidateSeconds, 0), 24*3600)
	if cfg.MaxEntries <= 0 {
		cfg.MaxEntries = def.MaxEntries
	}
	cfg.MaxEntries = min(cfg.MaxEntries, 1_000_000)
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = def.MaxBytes
	}
	cfg.MaxBytes = min(max(cfg.MaxBytes, 1<<20), 16<<30)
	var params []string
	for _, q := range cfg.BypassQueryParams {
		if q = strings.TrimSpace(q); q != "" && len(q) <= 64 && !slices.Contains(params, q) {
			params = append(params, q)
		}
	}
	cfg.BypassQueryParams = params
	return cfg
}

// GetEdgePerformanceConfig returns the tenant's edge configuration (falling back to the global one, then defaults).
func (p *Panel) GetEdgePerformanceConfig(tid string) EdgePerformanceConfig {
	root := p.v10root()
	root.v10.mu.RLock()
	defer root.v10.mu.RUnlock()
	if c, ok := root.v10.st.EdgeConfig[tid]; ok {
		c.BypassQueryParams = slices.Clone(c.BypassQueryParams)
		return c
	}
	if c, ok := root.v10.st.EdgeConfig[""]; ok {
		c.BypassQueryParams = slices.Clone(c.BypassQueryParams)
		return c
	}
	return DefaultEdgePerformanceConfig()
}

// SaveEdgePerformanceConfig validates and stores the edge configuration. Disabling purges the cache.
func (p *Panel) SaveEdgePerformanceConfig(ctx context.Context, pr *Principal, cfg EdgePerformanceConfig) (EdgePerformanceConfig, error) {
	if err := p.checkCapability(ctx, pr, "edge.config", "performance", "manage_options"); err != nil {
		return EdgePerformanceConfig{}, err
	}
	root := p.v10root()
	cfg = v10NormalizeEdgeConfig(cfg)
	tid := effectiveTenantID(pr, true)
	root.v10.mu.Lock()
	root.v10.st.EdgeConfig[tid] = cfg
	if tid != "" {
		if _, ok := root.v10.st.EdgeConfig[""]; !ok {
			root.v10.st.EdgeConfig[""] = cfg
		}
	}
	perr := root.v10.persistLocked()
	root.v10.mu.Unlock()
	if perr != nil {
		return EdgePerformanceConfig{}, perr
	}
	if !cfg.Enabled {
		_, _ = root.v10PurgeAll(ctx)
	}
	_ = root.recordAudit(ctx, pr, "edge.config.saved", "performance", tid, fmt.Sprintf("Edge cache %s, TTL %ds, SWR %ds", map[bool]string{true: "enabled", false: "disabled"}[cfg.Enabled], cfg.DefaultTTLSeconds, cfg.StaleWhileRevalidateSeconds), nil)
	return cfg, nil
}

func (p *Panel) v10InvalidateTags(ctx context.Context, tags []string) (int, error) {
	tags = v10UniqueTags(tags)
	if len(tags) == 0 {
		return 0, nil
	}
	n := p.v10.edge.invalidateTags(tags)
	if b := p.v10.getBridge(); b != nil {
		m, err := b.OnEdgeCacheInvalidateTags(ctx, tags)
		if err != nil {
			return n, err
		}
		n += m
	}
	return n, nil
}

func (p *Panel) v10PurgeAll(ctx context.Context) (int, error) {
	n := p.v10.edge.invalidateWhere(func(*edgeEntry) bool { return true })
	if b := p.v10.getBridge(); b != nil {
		if err := b.OnEdgeCachePurgeAll(ctx); err != nil {
			return n, err
		}
	}
	return n, nil
}

// InvalidateEdgeCacheByTags surgically purges every entry tagged with any of tags (O(K) per shard).
func (p *Panel) InvalidateEdgeCacheByTags(ctx context.Context, pr *Principal, tags ...string) (int, error) {
	if err := p.checkCapability(ctx, pr, "edge.purge", "performance", "manage_options"); err != nil {
		return 0, err
	}
	root := p.v10root()
	n, err := root.v10InvalidateTags(ctx, tags)
	if err != nil {
		return n, err
	}
	_ = root.recordAudit(ctx, pr, "edge.purged.tags", "performance", strings.Join(v10UniqueTags(tags), ","), fmt.Sprintf("Purged %d edge entries by surrogate keys", n), nil)
	return n, nil
}

// InvalidateEdgeCacheURL purges one URL (absolute, or a path matched on every host).
func (p *Panel) InvalidateEdgeCacheURL(ctx context.Context, pr *Principal, rawURL string) (bool, error) {
	if err := p.checkCapability(ctx, pr, "edge.purge", "performance", "manage_options"); err != nil {
		return false, err
	}
	root := p.v10root()
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Path == "" && u.Host == "") {
		verr := &ValidationError{}
		verr.Add("url", "A valid URL or path is required")
		return false, verr
	}
	req := &http.Request{Host: u.Host, URL: &url.URL{Path: u.Path, RawPath: u.RawPath, RawQuery: u.RawQuery}}
	if req.URL.Path == "" {
		req.URL.Path = "/"
	}
	_, host, pq := edgeCacheKey(req)
	n := root.v10.edge.invalidateWhere(func(e *edgeEntry) bool { return e.pathQuery == pq && (host == "" || e.host == host) })
	_ = root.recordAudit(ctx, pr, "edge.purged.url", "performance", pq, fmt.Sprintf("Purged %d edge entries for %s", n, pq), nil)
	return n > 0, nil
}

// PurgeAllEdgeCache drops every cached entry (and the bridge tier when configured).
func (p *Panel) PurgeAllEdgeCache(ctx context.Context, pr *Principal) (int, error) {
	if err := p.checkCapability(ctx, pr, "edge.purge", "performance", "manage_options"); err != nil {
		return 0, err
	}
	root := p.v10root()
	n, err := root.v10PurgeAll(ctx)
	_ = root.recordAudit(ctx, pr, "edge.purged.all", "performance", "*", fmt.Sprintf("Purged all %d edge entries", n), nil)
	return n, err
}

type v10DiscardWriter struct {
	hdr    http.Header
	status int
}

func (d *v10DiscardWriter) Header() http.Header         { return d.hdr }
func (d *v10DiscardWriter) WriteHeader(code int)        { d.status = code }
func (d *v10DiscardWriter) Write(b []byte) (int, error) { return len(b), nil }

// WarmEdgeCache crawls "/" plus every published permalink (and extraPaths) through the edge cache so cold
// routes are rendered once ahead of traffic. handler may be nil to use the most recently wrapped handler.
func (p *Panel) WarmEdgeCache(ctx context.Context, pr *Principal, handler http.Handler, extraPaths ...string) (CacheWarmReport, error) {
	if err := p.checkCapability(ctx, pr, "edge.warm", "performance", "manage_options"); err != nil {
		return CacheWarmReport{}, err
	}
	root := p.v10root()
	start := time.Now()
	var target http.Handler
	switch h := handler.(type) {
	case nil:
		root.v10.mu.RLock()
		target = root.v10.warm
		root.v10.mu.RUnlock()
		if target == nil {
			target = &edgeCacheHandler{p: root, next: root.PublicSiteHandler(PublicSiteOptions{})}
		}
	case *edgeCacheHandler:
		target = h
	default:
		target = &edgeCacheHandler{p: root, next: handler}
	}
	tid := effectiveTenantID(pr, true)
	paths := []string{"/"}
	for _, ct := range []string{"post", "page"} {
		for _, it := range root.ListContent(tid, ct, string(StatusPublished), "") {
			if it.Visibility == "" || it.Visibility == "public" {
				paths = append(paths, root.publicRelativePermalink(it))
			}
		}
	}
	for _, ct := range root.ContentTypes() {
		if ct.Slug == "post" || ct.Slug == "page" || !boolPtrOrTrue(ct.Public) {
			continue
		}
		for _, it := range root.ListContent(tid, ct.Slug, string(StatusPublished), "") {
			if it.Visibility == "" || it.Visibility == "public" {
				paths = append(paths, root.publicRelativePermalink(it))
			}
		}
	}
	for _, x := range extraPaths {
		if x = strings.TrimSpace(x); strings.HasPrefix(x, "/") && !strings.HasPrefix(x, "//") {
			paths = append(paths, x)
		}
	}
	paths = v10UniqueTags(paths)
	if len(paths) > 2000 {
		paths = paths[:2000]
	}
	host := "localhost"
	if su, err := url.Parse(root.cfg.SiteURL); err == nil && su.Host != "" {
		host = su.Host
	}
	root.v10EmitJob(pr, "cache_warm", fmt.Sprintf("Warming %d routes…", len(paths)))
	var warmed, skipped atomic.Int64
	err := v10Parallel(ctx, paths, 4, func(ctx context.Context, path string) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+host+path, nil)
		if err != nil {
			skipped.Add(1)
			return nil
		}
		req.Header.Set("Accept-Encoding", "gzip")
		req.Header.Set("User-Agent", "RawGo-Edge-Warmer/1.0")
		dw := &v10DiscardWriter{hdr: make(http.Header)}
		target.ServeHTTP(dw, req)
		if dw.hdr.Get("X-RawGo-Edge-Cache") == "MISS" {
			warmed.Add(1)
		} else {
			skipped.Add(1)
		}
		return nil
	})
	rep := CacheWarmReport{URLsCrawled: len(paths), Warmed: int(warmed.Load()), Skipped: int(skipped.Load()), DurationMs: time.Since(start).Milliseconds()}
	if err != nil {
		return rep, err
	}
	_ = root.recordAudit(ctx, pr, "edge.warmed", "performance", strconv.Itoa(rep.URLsCrawled), fmt.Sprintf("Warmed %d of %d routes in %dms", rep.Warmed, rep.URLsCrawled, rep.DurationMs), nil)
	root.v10EmitJob(pr, "cache_warm", fmt.Sprintf("Edge cache warmed: %d routes rendered, %d already cached or skipped (%dms).", rep.Warmed, rep.Skipped, rep.DurationMs))
	return rep, nil
}

// GetEdgeCacheStats returns live edge cache telemetry.
func (p *Panel) GetEdgeCacheStats(tid string) EdgeCacheStats {
	root := p.v10root()
	ec := root.v10.edge
	cfg := root.GetEdgePerformanceConfig(tid)
	st := EdgeCacheStats{Enabled: cfg.Enabled, MaxBytes: cfg.MaxBytes, Hits: ec.hits.Load(), Misses: ec.misses.Load(),
		StaleHits: ec.staleHits.Load(), CoalescedWaiters: ec.coalesced.Load(), BypassedUnsafe: ec.bypassed.Load(),
		Invalidations: ec.invalidations.Load(), TagCounts: map[string]int{}}
	if total := st.Hits + st.StaleHits + st.Misses; total > 0 {
		st.HitRatio = float64(st.Hits+st.StaleHits) / float64(total)
	}
	st.P50LatencyMicros, st.P95LatencyMicros, st.P99LatencyMicros = ec.percentiles()
	var all []EdgeCacheEntrySummary
	for i := range ec.shards {
		sh := &ec.shards[i]
		sh.mu.Lock()
		st.Entries += len(sh.entries)
		st.BytesUsed += sh.bytes
		for t, set := range sh.tags {
			st.TagCounts[t] += len(set)
		}
		for _, e := range sh.entries {
			all = append(all, EdgeCacheEntrySummary{Key: e.key, URL: e.pathQuery, StatusCode: e.status, ContentType: e.header.Get("Content-Type"),
				Bytes: int64(len(e.body)), ETag: e.etag, SurrogateKeys: slices.Clone(e.tags), Hits: e.hits.Load(), RenderMicros: e.renderMicros,
				ExpiresAt: e.expiresAt, StaleUntil: e.staleUntil})
		}
		sh.mu.Unlock()
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].Hits != all[j].Hits {
			return all[i].Hits > all[j].Hits
		}
		return all[i].URL < all[j].URL
	})
	if len(all) > 50 {
		all = all[:50]
	}
	st.TopEntries = all
	if st.TopEntries == nil {
		st.TopEntries = []EdgeCacheEntrySummary{}
	}
	return st
}

// v10AutoInvalidateForAudit maps audited CMS mutations to surrogate keys (called from recordAudit).
func (p *Panel) v10AutoInvalidateForAudit(event, resource, recordID string) {
	if p == nil || p.v10 == nil || p.v10parent != nil || p.v10.edge.len() == 0 {
		return
	}
	var tags []string
	purgeAll := false
	switch {
	case strings.HasPrefix(resource, "cms:"):
		// Surgical: the item page, the home/blog listing, and its post-type archive — never every page of the type.
		tags = []string{"archive:home", "archive:" + strings.TrimPrefix(resource, "cms:")}
		for _, id := range strings.Split(recordID, ",") {
			if id = strings.TrimSpace(id); id != "" {
				tags = append(tags, "post:"+id)
			}
		}
	case strings.HasPrefix(resource, "taxonomy:"):
		tags = []string{"term:" + recordID, "archive:home"}
	case resource == "menu":
		tags = []string{"menu:" + recordID}
	case resource == "themes":
		tags = []string{"theme:active"}
	case strings.HasPrefix(resource, "settings:"):
		tags = []string{"options:" + strings.TrimPrefix(resource, "settings:")}
	case strings.HasPrefix(resource, "options:"):
		tags = []string{"options:" + strings.TrimPrefix(resource, "options:")}
	case resource == "media" && (event == "media.replaced" || event == "media.version_restored" || event == "media.deleted" || event == "media.updated" || event == "object_meta.saved"):
		tags = []string{"media:" + recordID}
	case resource == "nav_menu_item":
		tags = []string{"menu:primary", "archive:home"}
	case resource == "comments":
		p.cms.mu.RLock()
		if c, ok := p.cms.Comments[recordID]; ok && c.ContentID != "" {
			tags = []string{"post:" + c.ContentID}
		}
		p.cms.mu.RUnlock()
	case resource == "users" || resource == "profile":
		tags = []string{"user:" + recordID, "archive:home"}
	case strings.HasPrefix(resource, "object_meta:"):
		tags = []string{strings.TrimPrefix(resource, "object_meta:"), "archive:home"}
	case resource == "cpt":
		tags = []string{"type:" + recordID, "archive:home"}
	case strings.HasPrefix(resource, "acf:") || resource == "taxonomies":
		purgeAll = true
	}
	if purgeAll {
		_, _ = p.v10PurgeAll(context.Background())
		return
	}
	if len(tags) > 0 {
		_, _ = p.v10InvalidateTags(context.Background(), tags)
	}
}
