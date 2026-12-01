package admin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	rawadmin "github.com/ericsonweah/rawgo/primitives/admin"
	rawimage "github.com/ericsonweah/rawgo/primitives/image"
	"github.com/ericsonweah/rawgo/primitives/storage"
)

// Compile-time check that *PackStorageBridge satisfies rawadmin.StorageBridge.
var _ rawadmin.StorageBridge = (*PackStorageBridge)(nil)

const adminRGE1EnvelopeMagic = "RGE1"

// ComputeImageWaveletPHash computes a 64-bit perceptual hash ("wph:<16-hex>") for src
// by resampling to an 8x8 ITU-R BT.709 luminance patch via primitives/image and running
// ComputeLuminancePHash64 from primitives/image/wavelet_phash.go.
func ComputeImageWaveletPHash(src image.Image) (string, uint64, error) {
	if src == nil {
		return "", 0, rawimage.ErrInvalidImage
	}
	resized, err := rawimage.Resize(src, 8, 8, rawimage.FilterBilinear)
	if err != nil {
		return "", 0, err
	}
	gray := rawimage.Grayscale(resized)
	var patch [8][8]float64
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			patch[y][x] = float64(gray.NRGBAAt(x, y).R)
		}
	}
	h := rawimage.ComputeLuminancePHash64(patch)
	return fmt.Sprintf("wph:%016x", h), h, nil
}

// PackStorageBridgeOptions configures a PackStorageBridge backed by primitives/storage (rawgo-fs).
type PackStorageBridgeOptions struct {
	Storage       *storage.Storage
	Mounts        *storage.MountManager
	RootDir       string
	HTTPClient    *http.Client
	ProfileLookup func(tenantID, profileID string) (rawadmin.StorageProfile, bool)
	Observer      storage.ObserverFunc
}

type cachedProfileBackend struct {
	fingerprint string
	disk        storage.Disk
	s3Disk      *storage.S3Disk
	casDisk     *storage.CASDisk
	tieredDisk  *storage.TieredDisk
	repDisk     *storage.ReplicatedDisk
	verDisk     *storage.VersionedDisk
	quotaDisk   *storage.QuotaDisk
	encDisk     *storage.EncryptedDisk
}

// PackStorageBridge adapts primitives/storage (MountManager, LocalDisk, MemoryDisk, CASDisk,
// S3Disk with PutVerified/GetVerified/VerifyBucketAccess/PresignPutURL/PresignGetURL,
// WebDAVDisk, EncryptedDisk, TieredDisk, ReplicatedDisk, VersionedDisk, and QuotaDisk)
// to rawadmin.StorageBridge.
type PackStorageBridge struct {
	mu            sync.Mutex
	storageSvc    *storage.Storage
	mounts        *storage.MountManager
	rootDir       string
	httpClient    *http.Client
	profileLookup func(tenantID, profileID string) (rawadmin.StorageProfile, bool)
	observer      storage.ObserverFunc
	webdavDisk    storage.Disk
	profiles      map[string]*cachedProfileBackend
}

// NewPackStorageBridge constructs a PackStorageBridge backed by primitives/storage.
func NewPackStorageBridge(opts PackStorageBridgeOptions) (*PackStorageBridge, error) {
	mounts := opts.Mounts
	if mounts == nil && opts.Storage != nil {
		mounts = opts.Storage.Mounts()
	}
	if mounts == nil {
		mounts = storage.NewMountManager("local")
	}
	rootDir := strings.TrimSpace(opts.RootDir)

	var driveDisk storage.Disk
	if d, err := mounts.Disk("admin_webdav"); err == nil && d != nil {
		driveDisk = d
	} else if rootDir != "" {
		ld, err := storage.NewLocalDisk(filepath.Join(rootDir, "webdav"))
		if err != nil {
			return nil, err
		}
		vd, err := storage.NewVersionedDisk(ld, 10)
		if err != nil {
			return nil, err
		}
		driveDisk = vd
		mounts.Mount("admin_webdav", driveDisk)
	} else if d, err := mounts.Disk("local"); err == nil && d != nil {
		driveDisk = d
		mounts.Mount("admin_webdav", driveDisk)
	} else {
		md := storage.NewMemoryDisk()
		vd, _ := storage.NewVersionedDisk(md, 10)
		driveDisk = vd
		mounts.Mount("local", md)
		mounts.Mount("admin_webdav", driveDisk)
	}

	if opts.Observer != nil {
		if obs, err := storage.NewObservedDisk(driveDisk, "admin_webdav", opts.Observer); err == nil {
			driveDisk = obs
			mounts.Mount("admin_webdav", driveDisk)
		}
	}

	return &PackStorageBridge{
		storageSvc:    opts.Storage,
		mounts:        mounts,
		rootDir:       rootDir,
		httpClient:    opts.HTTPClient,
		profileLookup: opts.ProfileLookup,
		observer:      opts.Observer,
		webdavDisk:    driveDisk,
		profiles:      make(map[string]*cachedProfileBackend),
	}, nil
}

// SetProfileLookup binds a lookup callback used to resolve ReplicaProfileID for ReplicatedDisk topologies.
func (b *PackStorageBridge) SetProfileLookup(fn func(tenantID, profileID string) (rawadmin.StorageProfile, bool)) {
	b.mu.Lock()
	b.profileLookup = fn
	b.mu.Unlock()
}

// Mounts returns the underlying rawgo-fs MountManager.
func (b *PackStorageBridge) Mounts() *storage.MountManager {
	return b.mounts
}

// WebDAVDisk returns the active storage.Disk exposed on the Admin WebDAV drive endpoint.
func (b *PackStorageBridge) WebDAVDisk() storage.Disk {
	return b.webdavDisk
}

// VersionedDiskForProfile returns the VersionedDisk decorator for a cached profile when available.
func (b *PackStorageBridge) VersionedDiskForProfile(profileID string) *storage.VersionedDisk {
	b.mu.Lock()
	defer b.mu.Unlock()
	if entry := b.profiles[strings.TrimSpace(profileID)]; entry != nil {
		return entry.verDisk
	}
	return nil
}

// TieredDiskForProfile returns the TieredDisk decorator for a cached profile when available.
func (b *PackStorageBridge) TieredDiskForProfile(profileID string) *storage.TieredDisk {
	b.mu.Lock()
	defer b.mu.Unlock()
	if entry := b.profiles[strings.TrimSpace(profileID)]; entry != nil {
		return entry.tieredDisk
	}
	return nil
}

func profileFingerprint(p rawadmin.StorageProfile) string {
	return fmt.Sprintf("%s|%s|%s|%s|%s|%s|%t|%s|%s|%t|%s|%d|%d|%d",
		p.ID, p.Driver, p.Topology, p.Endpoint, p.Region, p.Bucket, p.UseVirtualHost,
		p.PathPrefix, p.ReplicaProfileID, p.Encrypted, p.EncryptionKeyHex,
		p.MaxBytesQuota, p.MaxFilesQuota, p.HotCacheMaxBytes)
}

func sanitizeBridgeSegment(seg string) (string, error) {
	seg = strings.TrimSpace(seg)
	if seg == "" || seg == "." {
		return "", nil
	}
	if seg == ".." || strings.Contains(seg, "..") || strings.ContainsAny(seg, `/\`) {
		return "", rawadmin.ErrInvalidStorageKey
	}
	for _, r := range seg {
		if r < 32 || r == 127 {
			return "", rawadmin.ErrInvalidStorageKey
		}
	}
	// Map leading-dot segments (such as ".rawgo-probe" from VerifyStorageProfile) to a safe
	// segment prefix accepted by storage.NormalizeVirtualPath while keeping traversal impossible.
	if strings.HasPrefix(seg, ".") {
		seg = "_dot_" + strings.TrimLeft(seg, ".")
	}
	return seg, nil
}

func normalizeBridgeVirtualPath(prefix, key string) (string, error) {
	if strings.Contains(key, "\\") || strings.Contains(key, "..") {
		return "", rawadmin.ErrInvalidStorageKey
	}
	var parts []string
	for _, rawPart := range strings.Split(strings.TrimSpace(prefix), "/") {
		clean, err := sanitizeBridgeSegment(rawPart)
		if err != nil {
			return "", err
		}
		if clean != "" {
			parts = append(parts, clean)
		}
	}
	var keyParts int
	for _, rawPart := range strings.Split(strings.TrimSpace(key), "/") {
		clean, err := sanitizeBridgeSegment(rawPart)
		if err != nil {
			return "", err
		}
		if clean != "" {
			parts = append(parts, clean)
			keyParts++
		}
	}
	if keyParts == 0 {
		return "", rawadmin.ErrInvalidStorageKey
	}
	joined := strings.Join(parts, "/")
	vpath, err := storage.NormalizeVirtualPath(joined)
	if err != nil {
		return "", fmt.Errorf("%w: %v", rawadmin.ErrInvalidStorageKey, err)
	}
	return vpath, nil
}

func mapBridgeError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, storage.ErrFileNotFound):
		return rawadmin.ErrNotFound
	case errors.Is(err, storage.ErrQuotaExceeded):
		return fmt.Errorf("%w: %v", rawadmin.ErrStorageQuotaExceeded, err)
	case errors.Is(err, storage.ErrChecksumMismatch), errors.Is(err, storage.ErrAccessDenied):
		return fmt.Errorf("%w: %v", rawadmin.ErrStorageIntegrity, err)
	case errors.Is(err, storage.ErrPathTraversal):
		return fmt.Errorf("%w: %v", rawadmin.ErrInvalidStorageKey, err)
	default:
		return err
	}
}

func safeDiskMountID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return "default"
	}
	var out strings.Builder
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			out.WriteRune(r)
		} else {
			out.WriteByte('_')
		}
	}
	return out.String()
}

func (b *PackStorageBridge) buildBaseDiskLocked(profile rawadmin.StorageProfile, visited map[string]bool) (*cachedProfileBackend, error) {
	pid := strings.TrimSpace(profile.ID)
	if pid == "" {
		pid = "ephemeral"
	}
	if visited[pid] {
		return nil, errors.New("mvc/packs/admin: cyclic replica storage profile reference")
	}
	visited[pid] = true

	ep := strings.TrimSpace(profile.Endpoint)
	out := &cachedProfileBackend{fingerprint: profileFingerprint(profile)}

	var base storage.Disk

	// 1. Explicit MountManager disk URI ("disk://<name>") or pre-mounted disk matching profile.ID.
	if strings.HasPrefix(ep, "disk://") {
		diskName := strings.TrimSpace(strings.TrimPrefix(ep, "disk://"))
		d, err := b.mounts.Disk(diskName)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", rawadmin.ErrStorageUnavailable, err)
		}
		base = d
		if sd, ok := d.(*storage.S3Disk); ok {
			out.s3Disk = sd
		}
		if cd, ok := d.(*storage.CASDisk); ok {
			out.casDisk = cd
		}
		if td, ok := d.(*storage.TieredDisk); ok {
			out.tieredDisk = td
		}
		if vd, ok := d.(*storage.VersionedDisk); ok {
			out.verDisk = vd
		}
	} else if existing, err := b.mounts.Disk(pid); err == nil && existing != nil && profile.Driver == rawadmin.StorageDriverBridge && ep == "" && strings.TrimSpace(profile.Bucket) == "" {
		base = existing
	}

	// 2. Construct native rawgo-fs driver when not already bound to an explicit MountManager disk.
	if base == nil {
		switch {
		case profile.Driver == rawadmin.StorageDriverWebDAV && (strings.HasPrefix(ep, "http://") || strings.HasPrefix(ep, "https://")):
			wCfg := storage.WebDAVConfig{
				Endpoint:   ep,
				HTTPClient: b.httpClient,
				AutoMkcol:  true,
			}
			if strings.TrimSpace(profile.AccessKey) == "" && strings.TrimSpace(profile.SecretKey) != "" {
				wCfg.BearerToken = strings.TrimSpace(profile.SecretKey)
			} else {
				wCfg.Username = profile.AccessKey
				wCfg.Password = profile.SecretKey
			}
			wd, err := storage.NewWebDAVDisk(wCfg)
			if err != nil {
				return nil, fmt.Errorf("%w: %v", rawadmin.ErrStorageUnavailable, err)
			}
			base = wd

		case profile.Driver == rawadmin.StorageDriverS3 || (profile.Driver == rawadmin.StorageDriverBridge && strings.TrimSpace(profile.Bucket) != "" && (strings.HasPrefix(ep, "http://") || strings.HasPrefix(ep, "https://"))):
			s3d, err := storage.NewS3Disk(storage.S3Config{
				Endpoint:              ep,
				Region:                profile.Region,
				Bucket:                profile.Bucket,
				AccessKeyID:           profile.AccessKey,
				SecretAccessKey:       profile.SecretKey,
				UseVirtualHostedStyle: profile.UseVirtualHost,
				HTTPClient:            b.httpClient,
				MaxRetries:            1,
			})
			if err != nil {
				return nil, fmt.Errorf("%w: %v", rawadmin.ErrStorageUnavailable, err)
			}
			out.s3Disk = s3d
			base = s3d

		case profile.Driver == rawadmin.StorageDriverCAS || strings.EqualFold(ep, "cas://") || strings.EqualFold(profile.KeyID, "cas"):
			var casBack storage.Disk
			if b.rootDir != "" {
				ld, err := storage.NewLocalDisk(filepath.Join(b.rootDir, "cas", safeDiskMountID(pid)))
				if err != nil {
					return nil, err
				}
				casBack = ld
			} else {
				casBack = storage.NewMemoryDisk()
			}
			cd := storage.NewCASDisk(casBack)
			out.casDisk = cd
			base = cd

		case profile.Driver == rawadmin.StorageDriverMemory || strings.EqualFold(ep, "memory://"):
			base = storage.NewMemoryDisk()

		default:
			if b.rootDir != "" {
				ld, err := storage.NewLocalDisk(filepath.Join(b.rootDir, "profiles", safeDiskMountID(pid)))
				if err != nil {
					return nil, err
				}
				base = ld
			} else if ld, err := b.mounts.Disk("local"); err == nil && ld != nil {
				pd, pErr := storage.NewPrefixDisk(ld, "admin_profiles/"+safeDiskMountID(pid))
				if pErr == nil {
					base = pd
				} else {
					base = ld
				}
			} else {
				base = storage.NewMemoryDisk()
			}
		}
	}

	disk := base

	// 3. VersionedDisk layer (retains historical object revisions in rawgo-fs).
	if out.verDisk == nil {
		if vd, err := storage.NewVersionedDisk(disk, 10); err == nil {
			out.verDisk = vd
			disk = vd
		}
	}

	// 4. Topology decorators (TieredDisk hot L1 + cold L2, ReplicatedDisk primary + replica).
	switch profile.Topology {
	case rawadmin.StorageTopologyTieredOffload:
		if out.tieredDisk == nil {
			var hotL1 storage.Disk = storage.NewMemoryDisk()
			if profile.HotCacheMaxBytes > 0 {
				if qHot, err := storage.NewQuotaDisk(hotL1, storage.QuotaLimits{MaxBytes: profile.HotCacheMaxBytes}); err == nil {
					hotL1 = qHot
				}
			}
			td, err := storage.NewTieredDisk(hotL1, disk, storage.TieredOptions{
				ReadThroughPopulate: true,
				WriteThrough:        true,
				MaxHotObjectBytes:   profile.HotCacheMaxBytes,
			})
			if err != nil {
				return nil, err
			}
			out.tieredDisk = td
			disk = td
		}

	case rawadmin.StorageTopologyDualWrite, rawadmin.StorageTopologyReplicatedFailover:
		var repDisk storage.Disk
		if repID := strings.TrimSpace(profile.ReplicaProfileID); repID != "" && b.profileLookup != nil {
			if repProf, ok := b.profileLookup(profile.TenantID, repID); ok {
				repProf.Topology = rawadmin.StorageTopologyLocal
				if repBackend, err := b.buildBaseDiskLocked(repProf, visited); err == nil {
					repDisk = repBackend.disk
				}
			}
		}
		if repDisk == nil {
			repDisk = storage.NewMemoryDisk()
		}
		rd, err := storage.NewReplicatedDisk(disk, []storage.Disk{repDisk}, storage.ReplicatedOptions{
			RequireAllReplicasOnWrite: profile.Topology == rawadmin.StorageTopologyDualWrite,
			ReadFallbackToReplicas:    true,
		})
		if err != nil {
			return nil, err
		}
		out.repDisk = rd
		disk = rd
	}

	// 5. QuotaDisk decorator when quotas are configured on the profile.
	if profile.MaxBytesQuota > 0 || profile.MaxFilesQuota > 0 {
		qd, err := storage.NewQuotaDisk(disk, storage.QuotaLimits{
			MaxBytes:   profile.MaxBytesQuota,
			MaxObjects: profile.MaxFilesQuota,
		})
		if err != nil {
			return nil, err
		}
		out.quotaDisk = qd
		disk = qd
	}

	// 6. Optional EncryptedDisk instance for direct PackStorageBridge callers whose payloads
	// are not already wrapped in primitives/admin's RGE1 envelope.
	if profile.Encrypted {
		secret := deriveBridgeEncryptionSecret(profile)
		if ed, err := storage.NewEncryptedDisk(disk, secret); err == nil {
			out.encDisk = ed
		}
	}

	// 7. Observability decorator & MountManager registration.
	if b.observer != nil {
		if obs, err := storage.NewObservedDisk(disk, "admin_profile_"+safeDiskMountID(pid), b.observer); err == nil {
			disk = obs
		}
	}
	out.disk = disk
	b.mounts.Mount("admin_profile_"+safeDiskMountID(pid), disk)
	return out, nil
}

func deriveBridgeEncryptionSecret(profile rawadmin.StorageProfile) []byte {
	if rawHex := strings.TrimSpace(profile.EncryptionKeyHex); rawHex != "" {
		if decoded, err := hex.DecodeString(rawHex); err == nil && len(decoded) >= 16 {
			return decoded
		}
	}
	sum := sha256.Sum256([]byte("rawgo-pack-storage-bridge-kek:" + profile.ID + ":" + profile.KeyID))
	return sum[:]
}

func (b *PackStorageBridge) resolveBackend(profile rawadmin.StorageProfile) (*cachedProfileBackend, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	fp := profileFingerprint(profile)
	cacheKey := strings.TrimSpace(profile.ID)
	if cacheKey != "" {
		if cur, ok := b.profiles[cacheKey]; ok && cur.fingerprint == fp {
			return cur, nil
		}
	}
	built, err := b.buildBaseDiskLocked(profile, make(map[string]bool))
	if err != nil {
		return nil, err
	}
	if cacheKey != "" {
		b.profiles[cacheKey] = built
	}
	return built, nil
}

// PutObject stores r at key on the rawgo-fs Disk configured for profile.
func (b *PackStorageBridge) PutObject(ctx context.Context, profile rawadmin.StorageProfile, key string, r io.Reader, size int64, contentType string, meta map[string]string) (rawadmin.StorageObjectInfo, error) {
	if r == nil {
		return rawadmin.StorageObjectInfo{}, errors.New("mvc/packs/admin: nil storage object reader")
	}
	vpath, err := normalizeBridgeVirtualPath(profile.PathPrefix, key)
	if err != nil {
		return rawadmin.StorageObjectInfo{}, err
	}
	backend, err := b.resolveBackend(profile)
	if err != nil {
		return rawadmin.StorageObjectInfo{}, err
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return rawadmin.StorageObjectInfo{}, err
	}
	if size >= 0 && int64(len(data)) != size {
		return rawadmin.StorageObjectInfo{}, fmt.Errorf("mvc/packs/admin: storage size mismatch (declared %d, got %d)", size, len(data))
	}

	alreadyEnvelope := bytes.HasPrefix(data, []byte(adminRGE1EnvelopeMagic))
	useEncDisk := profile.Encrypted && !alreadyEnvelope && backend.encDisk != nil

	var prevUnique int
	if backend.casDisk != nil {
		prevUnique = backend.casDisk.UniqueBlobCount()
	}

	var objInfo storage.ObjectInfo
	if useEncDisk {
		objInfo, err = backend.encDisk.Put(ctx, vpath, data)
	} else if backend.s3Disk != nil && backend.tieredDisk == nil && backend.repDisk == nil && backend.quotaDisk == nil {
		sum := sha256.Sum256(data)
		objInfo, err = backend.s3Disk.PutVerified(ctx, vpath, data, hex.EncodeToString(sum[:]))
		if err == nil && backend.verDisk != nil {
			_, _ = backend.verDisk.Put(ctx, vpath, data)
		}
	} else {
		objInfo, err = backend.disk.Put(ctx, vpath, data)
	}
	if err != nil {
		return rawadmin.StorageObjectInfo{}, mapBridgeError(err)
	}

	outMeta := make(map[string]string, len(meta)+2)
	for k, v := range meta {
		outMeta[k] = v
	}
	if useEncDisk {
		outMeta["rg-bridge-enc"] = "1"
	}
	if backend.casDisk != nil && len(data) > 0 && backend.casDisk.UniqueBlobCount() == prevUnique {
		outMeta["deduplicated"] = "true"
	}

	ct := strings.TrimSpace(contentType)
	if ct == "" {
		ct = objInfo.ContentType
	}
	sumHex := objInfo.SHA256
	if sumHex == "" {
		sum := sha256.Sum256(data)
		sumHex = hex.EncodeToString(sum[:])
	}
	modTime := objInfo.ModTime
	if modTime.IsZero() {
		modTime = time.Now().UTC()
	}
	return rawadmin.StorageObjectInfo{
		Key:         key,
		SizeBytes:   int64(len(data)),
		SHA256:      sumHex,
		ContentType: ct,
		ETag:        sumHex,
		Encrypted:   profile.Encrypted || alreadyEnvelope,
		Metadata:    outMeta,
		UpdatedAt:   modTime,
	}, nil
}

// OpenObject opens key from the rawgo-fs Disk configured for profile.
func (b *PackStorageBridge) OpenObject(ctx context.Context, profile rawadmin.StorageProfile, key string) (io.ReadCloser, rawadmin.StorageObjectInfo, error) {
	vpath, err := normalizeBridgeVirtualPath(profile.PathPrefix, key)
	if err != nil {
		return nil, rawadmin.StorageObjectInfo{}, err
	}
	backend, err := b.resolveBackend(profile)
	if err != nil {
		return nil, rawadmin.StorageObjectInfo{}, err
	}

	var data []byte
	var objInfo storage.ObjectInfo

	if backend.s3Disk != nil && backend.tieredDisk == nil && backend.repDisk == nil && !profile.Encrypted {
		data, objInfo, err = backend.s3Disk.GetVerified(ctx, vpath, "")
		if err != nil {
			return nil, rawadmin.StorageObjectInfo{}, mapBridgeError(err)
		}
	} else {
		rc, info, sErr := backend.disk.GetStream(ctx, vpath)
		if sErr != nil {
			return nil, rawadmin.StorageObjectInfo{}, mapBridgeError(sErr)
		}
		rawBytes, rErr := io.ReadAll(rc)
		_ = rc.Close()
		if rErr != nil {
			return nil, rawadmin.StorageObjectInfo{}, mapBridgeError(rErr)
		}
		objInfo = info
		if profile.Encrypted && backend.encDisk != nil && !bytes.HasPrefix(rawBytes, []byte(adminRGE1EnvelopeMagic)) {
			dec, dErr := backend.encDisk.Get(ctx, vpath)
			if dErr != nil {
				return nil, rawadmin.StorageObjectInfo{}, mapBridgeError(dErr)
			}
			data = dec
		} else {
			data = rawBytes
		}
	}

	sum := sha256.Sum256(data)
	sumHex := hex.EncodeToString(sum[:])
	modTime := objInfo.ModTime
	if modTime.IsZero() {
		modTime = time.Now().UTC()
	}
	return io.NopCloser(bytes.NewReader(data)), rawadmin.StorageObjectInfo{
		Key:         key,
		SizeBytes:   int64(len(data)),
		SHA256:      sumHex,
		ContentType: objInfo.ContentType,
		ETag:        sumHex,
		Encrypted:   profile.Encrypted || bytes.HasPrefix(data, []byte(adminRGE1EnvelopeMagic)),
		UpdatedAt:   modTime,
	}, nil
}

// DeleteObject removes key from the rawgo-fs Disk configured for profile.
func (b *PackStorageBridge) DeleteObject(ctx context.Context, profile rawadmin.StorageProfile, key string) error {
	vpath, err := normalizeBridgeVirtualPath(profile.PathPrefix, key)
	if err != nil {
		return err
	}
	backend, err := b.resolveBackend(profile)
	if err != nil {
		return err
	}
	return mapBridgeError(backend.disk.Delete(ctx, vpath))
}

// PresignPut generates an expiring SigV4 PUT URL when backed by S3Disk.
func (b *PackStorageBridge) PresignPut(_ context.Context, profile rawadmin.StorageProfile, key, contentType string, expires time.Duration) (string, map[string]string, error) {
	vpath, err := normalizeBridgeVirtualPath(profile.PathPrefix, key)
	if err != nil {
		return "", nil, err
	}
	backend, err := b.resolveBackend(profile)
	if err != nil {
		return "", nil, err
	}
	if backend.s3Disk == nil {
		return "", nil, fmt.Errorf("%w: profile %q does not have an S3Disk backing presigned PUT", rawadmin.ErrStorageUnavailable, profile.Name)
	}
	u, err := backend.s3Disk.PresignPutURL(vpath, expires)
	if err != nil {
		return "", nil, mapBridgeError(err)
	}
	headers := map[string]string{}
	if strings.TrimSpace(contentType) != "" {
		headers["Content-Type"] = strings.TrimSpace(contentType)
	}
	return u, headers, nil
}

// PresignGet generates an expiring SigV4 GET URL when backed by S3Disk.
func (b *PackStorageBridge) PresignGet(_ context.Context, profile rawadmin.StorageProfile, key string, expires time.Duration) (string, error) {
	vpath, err := normalizeBridgeVirtualPath(profile.PathPrefix, key)
	if err != nil {
		return "", err
	}
	backend, err := b.resolveBackend(profile)
	if err != nil {
		return "", err
	}
	if backend.s3Disk == nil {
		return "", fmt.Errorf("%w: profile %q does not have an S3Disk backing presigned GET", rawadmin.ErrStorageUnavailable, profile.Name)
	}
	u, err := backend.s3Disk.PresignGetURL(vpath, expires)
	if err != nil {
		return "", mapBridgeError(err)
	}
	return u, nil
}

// VerifyProfile executes S3Disk.VerifyBucketAccess for S3-backed profiles and a SHA-256 verified
// PutObject -> OpenObject -> DeleteObject round-trip across all rawgo-fs Disk topologies.
func (b *PackStorageBridge) VerifyProfile(ctx context.Context, profile rawadmin.StorageProfile) error {
	backend, err := b.resolveBackend(profile)
	if err != nil {
		return err
	}
	if backend.s3Disk != nil {
		probePrefix := strings.Trim(strings.TrimSpace(profile.PathPrefix), "/")
		if probePrefix == "" {
			probePrefix = "rawgo-probe"
		} else {
			probePrefix += "/rawgo-probe"
		}
		if err := backend.s3Disk.VerifyBucketAccess(ctx, probePrefix); err != nil {
			return mapBridgeError(err)
		}
	}
	probeKey := fmt.Sprintf("_rawgo_bridge_probe/probe_%d.txt", time.Now().UTC().UnixNano())
	payload := []byte("rawgo-pack-storage-bridge-probe")
	if _, err := b.PutObject(ctx, profile, probeKey, bytes.NewReader(payload), int64(len(payload)), "text/plain", map[string]string{"probe": "1"}); err != nil {
		return err
	}
	defer func() { _ = b.DeleteObject(context.WithoutCancel(ctx), profile, probeKey) }()
	rc, _, err := b.OpenObject(ctx, profile, probeKey)
	if err != nil {
		return err
	}
	got, rErr := io.ReadAll(rc)
	_ = rc.Close()
	if rErr != nil {
		return rErr
	}
	if !bytes.Equal(got, payload) {
		return fmt.Errorf("%w: bridge probe payload mismatch", rawadmin.ErrStorageIntegrity)
	}
	return nil
}

// NewAuthenticatedWebDAVHandler wraps a storage.WebDAVServer with Admin Principal authentication
// and "upload_files" capability enforcement, plus browser session CSRF protection on mutating WebDAV methods.
func NewAuthenticatedWebDAVHandler(
	disk storage.Disk,
	prefix string,
	maxPutBytes int64,
	resolvePrincipal func(r *http.Request) (*rawadmin.Principal, error),
	panel *rawadmin.Panel,
	verifyBrowserCSRF func(r *http.Request, pr *rawadmin.Principal) bool,
) (http.Handler, *storage.WebDAVServer, error) {
	srv, err := storage.NewWebDAVServer(disk, storage.WebDAVServerOptions{
		Prefix:      prefix,
		MaxPutBytes: maxPutBytes,
	})
	if err != nil {
		return nil, nil, err
	}

	isMutating := func(method string) bool {
		switch strings.ToUpper(strings.TrimSpace(method)) {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			return false
		default:
			return true
		}
	}

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pr, err := resolvePrincipal(r)
		if err != nil || pr == nil {
			w.Header().Set("WWW-Authenticate", `Basic realm="RawGo Admin WebDAV"`)
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		if panel != nil && !panel.PrincipalHasCapability(pr, "upload_files") {
			http.Error(w, "Forbidden: upload_files capability required", http.StatusForbidden)
			return
		}
		if verifyBrowserCSRF != nil && isMutating(r.Method) {
			if sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); sfs == "cross-site" {
				http.Error(w, "Cross-site WebDAV request forbidden", http.StatusForbidden)
				return
			}
			if !verifyBrowserCSRF(r, pr) {
				http.Error(w, "CSRF token required for session-authenticated WebDAV mutation", http.StatusForbidden)
				return
			}
		}
		srv.ServeHTTP(w, r)
	})
	return handler, srv, nil
}
