package admin

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing/fstest"
	"time"

	rawadmin "github.com/ericsonweah/rawgo/primitives/admin"
	rawassets "github.com/ericsonweah/rawgo/primitives/assets"
	"github.com/ericsonweah/rawgo/primitives/cache"
	"github.com/ericsonweah/rawgo/primitives/security"
)

// Compile-time check that *PackContinuityEdgeBridge satisfies rawadmin.ContinuityEdgeBridge.
var _ rawadmin.ContinuityEdgeBridge = (*PackContinuityEdgeBridge)(nil)

// ErrSnapshotAttestationFailed indicates that a backup snapshot's Ed25519 Signed Tree Head (STH),
// asset SRI release binding, or SQLite snapshot digest failed cryptographic verification.
var ErrSnapshotAttestationFailed = errors.New("mvc/packs/admin: backup snapshot attestation verification failed")

// PackContinuityEdgeBridgeOptions configures PackContinuityEdgeBridge.
type PackContinuityEdgeBridgeOptions struct {
	EdgeCacheDir    string
	SQLiteBackupDir string
	SQLiteDB        *sql.DB
	AppCache        *cache.Cache
	AssetsSource    *rawassets.Source
	PanelLookup     func() *rawadmin.Panel
	SigningSecret   []byte
	Origin          string
	MaxCapacity     int
	MaxBytes        int64
	DefaultTTL      time.Duration
	LineDiffer      func(before, after string) []rawadmin.TextDiffHunk
	ExtraAttest     func(ctx context.Context, snap rawadmin.BackupSnapshotManifest) (map[string]string, error)
	ExtraVerify     func(ctx context.Context, snap rawadmin.BackupSnapshotManifest) error
}

type persistedEdgeCacheRecord struct {
	Key           string    `json:"key"`
	URL           string    `json:"url"`
	StatusCode    int       `json:"status_code"`
	ContentType   string    `json:"content_type"`
	Bytes         int64     `json:"bytes"`
	ETag          string    `json:"etag"`
	SurrogateKeys []string  `json:"surrogate_keys,omitempty"`
	RenderMicros  int64     `json:"render_micros"`
	ExpiresAt     time.Time `json:"expires_at"`
	StaleUntil    time.Time `json:"stale_until"`
	Body          []byte    `json:"body,omitempty"`
}

// PackContinuityEdgeBridge composes primitives/cache (PolicyWTinyLFU, 32-shard O(K) surrogate-key
// tag invalidation, and crash-safe FileBackend L2 persistence), primitives/assets (reproducible
// ReleaseID + sha256 SRI attestation), Ed25519 RFC 9162 Signed Tree Head (STH) snapshot signatures,
// Myers O(ND) linear-space middle-snake line diffing, and primitives/sqlite hot snapshot backups
// (VACUUM INTO) into rawadmin.ContinuityEdgeBridge.
type PackContinuityEdgeBridge struct {
	edgeCache       *cache.Cache
	fileBackend     *cache.FileBackend
	appCache        *cache.Cache
	sqliteDB        *sql.DB
	sqliteBackupDir string
	assetsSource    *rawassets.Source
	panelLookup     func() *rawadmin.Panel
	origin          string
	pubKey          ed25519.PublicKey
	privKey         ed25519.PrivateKey
	defaultTTL      time.Duration
	lineDiffer      func(before, after string) []rawadmin.TextDiffHunk
	extraAttest     func(ctx context.Context, snap rawadmin.BackupSnapshotManifest) (map[string]string, error)
	extraVerify     func(ctx context.Context, snap rawadmin.BackupSnapshotManifest) error

	closeOnce sync.Once
	closeErr  error
}

// NewPackContinuityEdgeBridge constructs a PackContinuityEdgeBridge.
func NewPackContinuityEdgeBridge(opts PackContinuityEdgeBridgeOptions) (*PackContinuityEdgeBridge, error) {
	maxCap := opts.MaxCapacity
	if maxCap <= 0 {
		maxCap = 4096
	}
	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = 64 << 20
	}
	defTTL := opts.DefaultTTL
	if defTTL <= 0 {
		defTTL = 5 * time.Minute
	}
	origin := strings.TrimSpace(opts.Origin)
	if origin == "" {
		origin = "rawgo.admin.continuity/v1"
	}

	var pub ed25519.PublicKey
	var priv ed25519.PrivateKey
	if len(opts.SigningSecret) > 0 {
		seed, err := security.DeriveKey(opts.SigningSecret, "rawgo-admin-v10-sth-ed25519", ed25519.SeedSize)
		if err != nil {
			sum := sha256.Sum256(append([]byte("rawgo-admin-v10-sth-ed25519:"), opts.SigningSecret...))
			seed = sum[:]
		}
		priv = ed25519.NewKeyFromSeed(seed)
		pub = priv.Public().(ed25519.PublicKey)
	} else {
		var err error
		pub, priv, err = ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
	}

	edgeCache, err := cache.NewChecked(cache.Options{
		MaxCapacity:            maxCap,
		MaxBytes:               maxBytes,
		DefaultTTL:             defTTL,
		Policy:                 cache.PolicyWTinyLFU,
		CompressThresholdBytes: 1024,
		FailOpenL2:             true,
	})
	if err != nil {
		return nil, err
	}

	var fb *cache.FileBackend
	if edgeDir := strings.TrimSpace(opts.EdgeCacheDir); edgeDir != "" {
		if err := os.MkdirAll(edgeDir, 0o700); err != nil {
			_ = edgeCache.Close()
			return nil, err
		}
		fb, err = cache.NewFileBackend(cache.FileBackendOptions{
			Path:           filepath.Join(edgeDir, "edge_l2.rgcache"),
			AutoCompactOps: 2048,
		})
		if err != nil {
			_ = edgeCache.Close()
			return nil, err
		}
		edgeCache.WithDistributedBackend(fb)
	}

	sqlBackupDir := strings.TrimSpace(opts.SQLiteBackupDir)
	if sqlBackupDir != "" {
		if err := os.MkdirAll(sqlBackupDir, 0o700); err != nil {
			_ = edgeCache.Close()
			if fb != nil {
				_ = fb.Close()
			}
			return nil, err
		}
	}

	return &PackContinuityEdgeBridge{
		edgeCache:       edgeCache,
		fileBackend:     fb,
		appCache:        opts.AppCache,
		sqliteDB:        opts.SQLiteDB,
		sqliteBackupDir: sqlBackupDir,
		assetsSource:    opts.AssetsSource,
		panelLookup:     opts.PanelLookup,
		origin:          origin,
		pubKey:          pub,
		privKey:         priv,
		defaultTTL:      defTTL,
		lineDiffer:      opts.LineDiffer,
		extraAttest:     opts.ExtraAttest,
		extraVerify:     opts.ExtraVerify,
	}, nil
}

// EdgeCache returns the dedicated W-TinyLFU L1 + FileBackend L2 *cache.Cache instance.
func (b *PackContinuityEdgeBridge) EdgeCache() *cache.Cache {
	if b == nil {
		return nil
	}
	return b.edgeCache
}

// FileBackend returns the crash-safe CRC32 persistent L2 FileBackend when EdgeCacheDir was configured.
func (b *PackContinuityEdgeBridge) FileBackend() *cache.FileBackend {
	if b == nil {
		return nil
	}
	return b.fileBackend
}

// PublicKeyHex returns the hex-encoded Ed25519 Signed Tree Head public key.
func (b *PackContinuityEdgeBridge) PublicKeyHex() string {
	if b == nil {
		return ""
	}
	return hex.EncodeToString(b.pubKey)
}

// Close flushes and closes the W-TinyLFU edge cache and durable FileBackend.
func (b *PackContinuityEdgeBridge) Close() error {
	if b == nil {
		return nil
	}
	b.closeOnce.Do(func() {
		var errs []error
		if b.edgeCache != nil {
			if err := b.edgeCache.Close(); err != nil {
				errs = append(errs, err)
			}
		}
		if b.fileBackend != nil {
			if err := b.fileBackend.Close(); err != nil {
				errs = append(errs, err)
			}
		}
		b.closeErr = errors.Join(errs...)
	})
	return b.closeErr
}

func sthCanonicalSigningMessage(origin string, treeSize int, rootHashHex string, issuedAtUnix int64) []byte {
	return []byte(fmt.Sprintf("rawgo.rfc9162.sth.v1\n%s\n%d\n%s\n%d\n",
		strings.TrimSpace(origin),
		treeSize,
		strings.ToLower(strings.TrimSpace(rootHashHex)),
		issuedAtUnix,
	))
}

func safeSnapshotFilenameSegment(id string) string {
	var out strings.Builder
	for _, r := range strings.TrimSpace(id) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			out.WriteRune(r)
		} else {
			out.WriteByte('_')
		}
	}
	if out.Len() == 0 {
		return "snapshot"
	}
	return out.String()
}

// OnSnapshotCreated attaches Ed25519 Signed Tree Head (STH) cryptographic attestation,
// primitives/assets ReleaseID + sha256 SRI release manifest metadata, and an online consistent
// primitives/sqlite hot snapshot backup (when SQLiteDB is configured).
func (b *PackContinuityEdgeBridge) OnSnapshotCreated(ctx context.Context, snap rawadmin.BackupSnapshotManifest) (map[string]string, error) {
	if b == nil {
		return nil, nil
	}
	issuedAtUnix := snap.CreatedAt.UTC().Unix()
	if issuedAtUnix <= 0 {
		issuedAtUnix = time.Now().UTC().Unix()
	}
	rootHex := strings.ToLower(strings.TrimSpace(snap.MerkleRoot))
	if len(rootHex) != 64 {
		return nil, fmt.Errorf("%w: invalid snapshot MerkleRoot %q", ErrSnapshotAttestationFailed, snap.MerkleRoot)
	}

	msg := sthCanonicalSigningMessage(b.origin, snap.TotalLeaves, rootHex, issuedAtUnix)
	sig := ed25519.Sign(b.privKey, msg)

	att := map[string]string{
		"sth_scheme":         "rfc9162-ed25519-v1",
		"sth_origin":         b.origin,
		"sth_tree_size":      strconv.Itoa(snap.TotalLeaves),
		"sth_root_hash":      rootHex,
		"sth_issued_at_unix": strconv.FormatInt(issuedAtUnix, 10),
		"sth_public_key_hex": hex.EncodeToString(b.pubKey),
		"sth_signature_hex":  hex.EncodeToString(sig),
	}

	// Attest active theme & snapshot bundle assets via primitives/assets Prepare (ReleaseID + sha256 SRI).
	src := b.assetsSource
	if src == nil {
		themeCSS := ":root { --rg-admin-surface: #f0f0f1; --rg-admin-accent: #2271b1; }\n"
		if b.panelLookup != nil {
			if p := b.panelLookup(); p != nil {
				activeTheme := p.ActiveTheme()
				gs := p.GetThemeGlobalStyles(snap.TenantID, activeTheme.ID)
				if compiled := rawadmin.CompileThemeGlobalStylesCSS(gs); strings.TrimSpace(compiled) != "" {
					themeCSS = compiled + "\n"
				}
			}
		}
		metaJS := fmt.Sprintf("export const SNAPSHOT_ID = %q;\nexport const MERKLE_ROOT = %q;\n", snap.ID, rootHex)
		mfs := fstest.MapFS{
			"admin-theme.css":  &fstest.MapFile{Data: []byte(themeCSS)},
			"snapshot-meta.js": &fstest.MapFile{Data: []byte(metaJS)},
		}
		var sErr error
		src, sErr = rawassets.NewFSSource(mfs)
		if sErr != nil {
			return nil, sErr
		}
	}
	prepRes, err := rawassets.Prepare(ctx, rawassets.PrepareConfig{
		Source:                 src,
		URLPrefix:              "/assets",
		SRIAlgorithm:           rawassets.SRISHA256,
		MissingReferencePolicy: rawassets.MissingReferenceLeaveIntact,
	})
	if err != nil {
		return nil, err
	}
	if prepRes != nil && prepRes.Manifest != nil {
		att["asset_release_id"] = prepRes.Manifest.ReleaseID
		att["asset_manifest_hash"] = prepRes.Manifest.ContentHash
		for logical, ma := range prepRes.Manifest.Assets {
			if ma.Integrity != "" && att["asset_sri"] == "" {
				att["asset_sri"] = ma.Integrity
			}
			if logical == "admin-theme.css" && ma.Integrity != "" {
				att["asset_sri"] = ma.Integrity
			}
		}
	}

	// Consistent online SQLite snapshot backup alongside CMS snapshots via VACUUM INTO.
	if b.sqliteDB != nil && b.sqliteBackupDir != "" {
		sqlFilename := safeSnapshotFilenameSegment(snap.ID) + ".sqlite"
		dstPath := filepath.Join(b.sqliteBackupDir, sqlFilename)
		_ = os.Remove(dstPath)
		escapedDst := strings.ReplaceAll(dstPath, "'", "''")
		if _, err := b.sqliteDB.ExecContext(ctx, "VACUUM INTO '"+escapedDst+"'"); err != nil {
			return nil, fmt.Errorf("mvc/packs/admin: sqlite snapshot backup failed: %w", err)
		}
		sqlBytes, err := os.ReadFile(dstPath)
		if err != nil {
			return nil, fmt.Errorf("mvc/packs/admin: read sqlite snapshot backup: %w", err)
		}
		sqlSum := sha256.Sum256(sqlBytes)
		att["sqlite_snapshot_file"] = sqlFilename
		att["sqlite_snapshot_sha256"] = hex.EncodeToString(sqlSum[:])
		att["sqlite_snapshot_bytes"] = strconv.FormatInt(int64(len(sqlBytes)), 10)
	}

	if b.extraAttest != nil {
		extra, err := b.extraAttest(ctx, snap)
		if err != nil {
			return nil, err
		}
		for k, v := range extra {
			att[k] = v
		}
	}

	return att, nil
}

// VerifySnapshotAttestation verifies the Ed25519 Signed Tree Head signature, Merkle root & leaf-count
// binding, trusted signer key, asset SRI release attestation, and SQLite snapshot SHA-256 integrity.
func (b *PackContinuityEdgeBridge) VerifySnapshotAttestation(ctx context.Context, snap rawadmin.BackupSnapshotManifest) error {
	if b == nil {
		return nil
	}
	att := snap.Attestation
	if len(att) == 0 {
		return fmt.Errorf("%w: missing attestation metadata", ErrSnapshotAttestationFailed)
	}
	wantRoot := strings.ToLower(strings.TrimSpace(snap.MerkleRoot))
	if !strings.EqualFold(strings.TrimSpace(att["sth_root_hash"]), wantRoot) {
		return fmt.Errorf("%w: STH root hash %q does not match snapshot MerkleRoot %q", ErrSnapshotAttestationFailed, att["sth_root_hash"], wantRoot)
	}
	treeSize, err := strconv.Atoi(strings.TrimSpace(att["sth_tree_size"]))
	if err != nil || treeSize != snap.TotalLeaves {
		return fmt.Errorf("%w: STH tree size %q does not match TotalLeaves %d", ErrSnapshotAttestationFailed, att["sth_tree_size"], snap.TotalLeaves)
	}
	issuedAtUnix, err := strconv.ParseInt(strings.TrimSpace(att["sth_issued_at_unix"]), 10, 64)
	if err != nil || issuedAtUnix <= 0 {
		return fmt.Errorf("%w: invalid STH issued_at_unix", ErrSnapshotAttestationFailed)
	}
	origin := strings.TrimSpace(att["sth_origin"])
	if origin != b.origin {
		return fmt.Errorf("%w: unexpected STH origin %q (want %q)", ErrSnapshotAttestationFailed, origin, b.origin)
	}
	pubHex := strings.TrimSpace(att["sth_public_key_hex"])
	if !strings.EqualFold(pubHex, hex.EncodeToString(b.pubKey)) {
		return fmt.Errorf("%w: untrusted STH public key %q", ErrSnapshotAttestationFailed, pubHex)
	}
	sigBytes, err := hex.DecodeString(strings.TrimSpace(att["sth_signature_hex"]))
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return fmt.Errorf("%w: malformed Ed25519 STH signature", ErrSnapshotAttestationFailed)
	}
	msg := sthCanonicalSigningMessage(origin, treeSize, wantRoot, issuedAtUnix)
	if !ed25519.Verify(b.pubKey, msg, sigBytes) {
		return fmt.Errorf("%w: Ed25519 STH signature verification failed", ErrSnapshotAttestationFailed)
	}

	if strings.TrimSpace(att["asset_release_id"]) == "" || !strings.HasPrefix(strings.TrimSpace(att["asset_sri"]), "sha256-") {
		return fmt.Errorf("%w: missing or invalid asset release SRI attestation", ErrSnapshotAttestationFailed)
	}

	if sqlFile := strings.TrimSpace(att["sqlite_snapshot_file"]); sqlFile != "" && b.sqliteBackupDir != "" {
		cleanBase := filepath.Base(sqlFile)
		if cleanBase != sqlFile || strings.Contains(cleanBase, "..") {
			return fmt.Errorf("%w: invalid sqlite snapshot filename %q", ErrSnapshotAttestationFailed, sqlFile)
		}
		rawSQL, rErr := os.ReadFile(filepath.Join(b.sqliteBackupDir, cleanBase))
		if rErr != nil {
			return fmt.Errorf("%w: missing sqlite snapshot file %q: %v", ErrSnapshotAttestationFailed, cleanBase, rErr)
		}
		sum := sha256.Sum256(rawSQL)
		if !strings.EqualFold(hex.EncodeToString(sum[:]), strings.TrimSpace(att["sqlite_snapshot_sha256"])) {
			return fmt.Errorf("%w: sqlite snapshot SHA-256 mismatch for %q", ErrSnapshotAttestationFailed, cleanBase)
		}
	}

	if b.extraVerify != nil {
		if err := b.extraVerify(ctx, snap); err != nil {
			return fmt.Errorf("%w: %v", ErrSnapshotAttestationFailed, err)
		}
	}
	return nil
}

// OnEdgeCacheStore mirrors cached public responses into the W-TinyLFU + FileBackend L2 cache
// (and optional AppCache) indexed by all surrogate keys via c.Tags(...).
func (b *PackContinuityEdgeBridge) OnEdgeCacheStore(ctx context.Context, key string, entry rawadmin.EdgeCacheEntry) error {
	if b == nil || b.edgeCache == nil || strings.TrimSpace(key) == "" {
		return nil
	}
	ttl := time.Until(entry.ExpiresAt)
	if ttl <= 0 {
		ttl = b.defaultTTL
	}
	rec := persistedEdgeCacheRecord{
		Key:           entry.Key,
		URL:           entry.URL,
		StatusCode:    entry.StatusCode,
		ContentType:   entry.ContentType,
		Bytes:         entry.Bytes,
		ETag:          entry.ETag,
		SurrogateKeys: slices.Clone(entry.SurrogateKeys),
		RenderMicros:  entry.RenderMicros,
		ExpiresAt:     entry.ExpiresAt,
		StaleUntil:    entry.StaleUntil,
		Body:          slices.Clone(entry.Body),
	}
	cacheKey := "edge:" + key
	if err := b.edgeCache.Tags(entry.SurrogateKeys...).Set(ctx, cacheKey, rec, ttl); err != nil {
		return err
	}
	if b.appCache != nil && b.appCache != b.edgeCache {
		_ = b.appCache.Tags(entry.SurrogateKeys...).Set(ctx, "admin_edge:"+key, entry.ETag, ttl)
	}
	return nil
}

// OnEdgeCacheInvalidateTags surgically invalidates all entries matching any of tags in O(K)
// across the 32-shard inverted tag index of the W-TinyLFU L1/L2 cache and optional AppCache.
func (b *PackContinuityEdgeBridge) OnEdgeCacheInvalidateTags(ctx context.Context, tags []string) (int, error) {
	if b == nil || b.edgeCache == nil || len(tags) == 0 {
		return 0, nil
	}
	removed := 0
	seen := make(map[string]bool, len(tags))
	for _, rawTag := range tags {
		tag := strings.TrimSpace(rawTag)
		if tag == "" || seen[tag] {
			continue
		}
		seen[tag] = true
		n, err := b.edgeCache.InvalidateTag(ctx, tag)
		if err != nil {
			return removed, err
		}
		removed += n
		if b.appCache != nil && b.appCache != b.edgeCache {
			_, _ = b.appCache.InvalidateTag(ctx, tag)
		}
	}
	return removed, nil
}

// OnEdgeCachePurgeAll flushes the dedicated W-TinyLFU + FileBackend L2 edge cache and
// clears the "admin_edge:" namespace in AppCache without disturbing unrelated application keys.
func (b *PackContinuityEdgeBridge) OnEdgeCachePurgeAll(ctx context.Context) error {
	if b == nil || b.edgeCache == nil {
		return nil
	}
	if err := b.edgeCache.Flush(ctx); err != nil {
		return err
	}
	if b.appCache != nil && b.appCache != b.edgeCache {
		_, _ = b.appCache.Namespace("admin_edge").Flush(ctx)
	}
	return nil
}

// LookupEdgeCacheEntry retrieves a stored edge entry from the W-TinyLFU L1 / FileBackend L2 cache.
func (b *PackContinuityEdgeBridge) LookupEdgeCacheEntry(ctx context.Context, key string) (rawadmin.EdgeCacheEntry, bool, error) {
	if b == nil || b.edgeCache == nil || strings.TrimSpace(key) == "" {
		return rawadmin.EdgeCacheEntry{}, false, nil
	}
	rec, ok, err := cache.GetTyped[persistedEdgeCacheRecord](ctx, b.edgeCache, "edge:"+key)
	if err != nil || !ok {
		return rawadmin.EdgeCacheEntry{}, false, err
	}
	return rawadmin.EdgeCacheEntry{
		Key:           rec.Key,
		URL:           rec.URL,
		StatusCode:    rec.StatusCode,
		ContentType:   rec.ContentType,
		Bytes:         rec.Bytes,
		ETag:          rec.ETag,
		SurrogateKeys: rec.SurrogateKeys,
		RenderMicros:  rec.RenderMicros,
		ExpiresAt:     rec.ExpiresAt,
		StaleUntil:    rec.StaleUntil,
		Body:          rec.Body,
	}, true, nil
}

// DiffTextLines computes a Minimal Shortest Edit Script (SES) line diff using the configured
// LineDiffer (e.g. primitives/myersdiff in root mvc) or Eugene W. Myers' (1986) O(ND)
// linear-space bidirectional middle-snake algorithm.
func (b *PackContinuityEdgeBridge) DiffTextLines(before, after string) []rawadmin.TextDiffHunk {
	if b != nil && b.lineDiffer != nil {
		if out := b.lineDiffer(before, after); out != nil {
			return out
		}
	}
	return DiffMyersLinearSpaceHunks(before, after)
}

func splitNormalizedDiffLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return []string{""}
	}
	return strings.Split(s, "\n")
}

// DiffMyersLinearSpaceHunks computes an exact Shortest Edit Script (SES) in O(N+M) working space
// and O((N+M)D) time via Myers' (1986) middle-snake divide-and-conquer algorithm.
func DiffMyersLinearSpaceHunks(before, after string) []rawadmin.TextDiffHunk {
	a := splitNormalizedDiffLines(before)
	b := splitNormalizedDiffLines(after)
	if len(a) == 0 && len(b) == 0 {
		return []rawadmin.TextDiffHunk{}
	}
	return myersLinearRecursive(a, b)
}

func myersLinearRecursive(a, b []string) []rawadmin.TextDiffHunk {
	n, m := len(a), len(b)
	p := 0
	for p < n && p < m && a[p] == b[p] {
		p++
	}
	var prefix []rawadmin.TextDiffHunk
	for i := 0; i < p; i++ {
		prefix = append(prefix, rawadmin.TextDiffHunk{Op: "equal", Line: a[i]})
	}

	s := 0
	for n-s > p && m-s > p && a[n-1-s] == b[m-1-s] {
		s++
	}
	var suffix []rawadmin.TextDiffHunk
	for i := s - 1; i >= 0; i-- {
		suffix = append(suffix, rawadmin.TextDiffHunk{Op: "equal", Line: a[n-1-i]})
	}

	midA := a[p : n-s]
	midB := b[p : m-s]
	mn, mm := len(midA), len(midB)

	var mid []rawadmin.TextDiffHunk
	switch {
	case mn == 0 && mm == 0:
	case mn == 0:
		for j := 0; j < mm; j++ {
			mid = append(mid, rawadmin.TextDiffHunk{Op: "insert", Line: midB[j]})
		}
	case mm == 0:
		for i := 0; i < mn; i++ {
			mid = append(mid, rawadmin.TextDiffHunk{Op: "delete", Line: midA[i]})
		}
	case mn == 1:
		matchJ := -1
		for j := 0; j < mm; j++ {
			if midB[j] == midA[0] {
				matchJ = j
				break
			}
		}
		if matchJ >= 0 {
			for j := 0; j < matchJ; j++ {
				mid = append(mid, rawadmin.TextDiffHunk{Op: "insert", Line: midB[j]})
			}
			mid = append(mid, rawadmin.TextDiffHunk{Op: "equal", Line: midA[0]})
			for j := matchJ + 1; j < mm; j++ {
				mid = append(mid, rawadmin.TextDiffHunk{Op: "insert", Line: midB[j]})
			}
		} else {
			mid = append(mid, rawadmin.TextDiffHunk{Op: "delete", Line: midA[0]})
			for j := 0; j < mm; j++ {
				mid = append(mid, rawadmin.TextDiffHunk{Op: "insert", Line: midB[j]})
			}
		}
	case mm == 1:
		matchI := -1
		for i := 0; i < mn; i++ {
			if midA[i] == midB[0] {
				matchI = i
				break
			}
		}
		if matchI >= 0 {
			for i := 0; i < matchI; i++ {
				mid = append(mid, rawadmin.TextDiffHunk{Op: "delete", Line: midA[i]})
			}
			mid = append(mid, rawadmin.TextDiffHunk{Op: "equal", Line: midB[0]})
			for i := matchI + 1; i < mn; i++ {
				mid = append(mid, rawadmin.TextDiffHunk{Op: "delete", Line: midA[i]})
			}
		} else {
			for i := 0; i < mn; i++ {
				mid = append(mid, rawadmin.TextDiffHunk{Op: "delete", Line: midA[i]})
			}
			mid = append(mid, rawadmin.TextDiffHunk{Op: "insert", Line: midB[0]})
		}
	default:
		x0, y0, x1, y1, ok := myersFindMiddleSnake(midA, midB)
		if !ok || (x0 == 0 && y0 == 0) || (x1 == mn && y1 == mm) {
			mid = myersForwardHunks(midA, midB)
		} else {
			mid = append(mid, myersLinearRecursive(midA[:x0], midB[:y0])...)
			for k := 0; k < x1-x0; k++ {
				mid = append(mid, rawadmin.TextDiffHunk{Op: "equal", Line: midA[x0+k]})
			}
			mid = append(mid, myersLinearRecursive(midA[x1:], midB[y1:])...)
		}
	}

	out := make([]rawadmin.TextDiffHunk, 0, len(prefix)+len(mid)+len(suffix))
	out = append(out, prefix...)
	out = append(out, mid...)
	out = append(out, suffix...)
	return out
}

func myersFindMiddleSnake(a, b []string) (xStart, yStart, xEnd, yEnd int, ok bool) {
	n, m := len(a), len(b)
	maxD := (n + m + 1) / 2
	delta := n - m
	odd := (delta & 1) != 0
	size := 2*(n+m) + 5
	off := n + m + 2
	vf := make([]int, size)
	vb := make([]int, size)
	for i := range vf {
		vf[i] = -1
		vb[i] = -1
	}
	vf[off+1] = 0
	vb[off+1] = 0

	for d := 0; d <= maxD; d++ {
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && vf[off+k-1] < vf[off+k+1]) {
				x = vf[off+k+1]
			} else {
				x = vf[off+k-1] + 1
			}
			y := x - k
			if x < 0 || y < 0 || x > n || y > m {
				vf[off+k] = x
				continue
			}
			x0, y0 := x, y
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			vf[off+k] = x
			if odd && k >= delta-(d-1) && k <= delta+(d-1) {
				kr := delta - k
				if vb[off+kr] >= 0 && x+vb[off+kr] >= n {
					return x0, y0, x, y, true
				}
			}
		}
		for kr := -d; kr <= d; kr += 2 {
			var u int
			if kr == -d || (kr != d && vb[off+kr-1] < vb[off+kr+1]) {
				u = vb[off+kr+1]
			} else {
				u = vb[off+kr-1] + 1
			}
			v := u - kr
			if u < 0 || v < 0 || u > n || v > m {
				vb[off+kr] = u
				continue
			}
			u0, v0 := u, v
			for u < n && v < m && a[n-1-u] == b[m-1-v] {
				u++
				v++
			}
			vb[off+kr] = u
			if !odd {
				k := delta - kr
				if k >= -d && k <= d && vf[off+k] >= 0 && vf[off+k]+u >= n {
					return n - u, m - v, n - u0, m - v0, true
				}
			}
		}
	}
	return 0, 0, 0, 0, false
}

func myersForwardHunks(a, b []string) []rawadmin.TextDiffHunk {
	n, m := len(a), len(b)
	if n == 0 && m == 0 {
		return nil
	}
	maxD := n + m
	off := maxD + 1
	v := make([]int, 2*maxD+3)
	var trace [][]int
	foundD := 0

	for d := 0; d <= maxD; d++ {
		snap := make([]int, len(v))
		copy(snap, v)
		trace = append(trace, snap)
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[off+k-1] < v[off+k+1]) {
				x = v[off+k+1]
			} else {
				x = v[off+k-1] + 1
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[off+k] = x
			if x >= n && y >= m {
				foundD = d
				goto backtrack
			}
		}
	}

backtrack:
	var rev []rawadmin.TextDiffHunk
	x, y := n, m
	for d := foundD; d > 0; d-- {
		vPrev := trace[d]
		k := x - y
		var prevK int
		if k == -d || (k != d && vPrev[off+k-1] < vPrev[off+k+1]) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := vPrev[off+prevK]
		prevY := prevX - prevK
		for x > prevX && y > prevY {
			x--
			y--
			rev = append(rev, rawadmin.TextDiffHunk{Op: "equal", Line: a[x]})
		}
		if x == prevX {
			y--
			rev = append(rev, rawadmin.TextDiffHunk{Op: "insert", Line: b[y]})
		} else {
			x--
			rev = append(rev, rawadmin.TextDiffHunk{Op: "delete", Line: a[x]})
		}
	}
	for x > 0 && y > 0 {
		x--
		y--
		rev = append(rev, rawadmin.TextDiffHunk{Op: "equal", Line: a[x]})
	}
	slices.Reverse(rev)
	return rev
}

// ParseStringSliceArg extracts a string slice from map[string]any operation inputs ([]string, []any, or comma/space string).
func ParseStringSliceArg(v any) []string {
	switch typed := v.(type) {
	case []string:
		out := make([]string, 0, len(typed))
		for _, s := range typed {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(typed))
		for _, elem := range typed {
			if s, ok := elem.(string); ok {
				if s = strings.TrimSpace(s); s != "" {
					out = append(out, s)
				}
			}
		}
		return out
	case string:
		var out []string
		for _, part := range strings.FieldsFunc(typed, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' }) {
			if part = strings.TrimSpace(part); part != "" {
				out = append(out, part)
			}
		}
		return out
	default:
		return nil
	}
}
