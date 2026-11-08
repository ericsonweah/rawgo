package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
	"sync/atomic"
	"time"
)

// ============================================================================
// PrefixDisk — Multi-Tenant Chroot / Scoped Sub-Filesystem Decorator
// ============================================================================

// PrefixDisk scopes all Disk operations under a fixed virtual directory prefix on inner,
// presenting an isolated root namespace to the caller while preventing cross-prefix traversal.
type PrefixDisk struct {
	inner  Disk
	prefix string
}

// NewPrefixDisk constructs a PrefixDisk chrooted at prefix on inner.
func NewPrefixDisk(inner Disk, prefix string) (*PrefixDisk, error) {
	if inner == nil {
		return nil, errors.New("storage: PrefixDisk requires a non-nil inner Disk")
	}
	cleanPrefix, err := NormalizeVirtualPath(prefix)
	if err != nil {
		return nil, fmt.Errorf("storage: invalid PrefixDisk prefix %q: %w", prefix, err)
	}
	return &PrefixDisk{
		inner:  inner,
		prefix: cleanPrefix,
	}, nil
}

// Prefix returns the normalized virtual prefix under which this PrefixDisk operates.
func (pd *PrefixDisk) Prefix() string { return pd.prefix }

func (pd *PrefixDisk) qualify(vpath string) (string, string, error) {
	clean, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return "", "", err
	}
	return clean, pd.prefix + "/" + clean, nil
}

func (pd *PrefixDisk) stripPrefix(info ObjectInfo) ObjectInfo {
	pfx := pd.prefix + "/"
	if strings.HasPrefix(info.Path, pfx) {
		info.Path = strings.TrimPrefix(info.Path, pfx)
		info.Name = path.Base(info.Path)
	}
	return info
}

func (pd *PrefixDisk) Put(ctx context.Context, vpath string, data []byte) (ObjectInfo, error) {
	_, full, err := pd.qualify(vpath)
	if err != nil {
		return ObjectInfo{}, err
	}
	info, err := pd.inner.Put(ctx, full, data)
	if err != nil {
		return ObjectInfo{}, err
	}
	return pd.stripPrefix(info), nil
}

func (pd *PrefixDisk) PutStream(ctx context.Context, vpath string, r io.Reader) (ObjectInfo, error) {
	_, full, err := pd.qualify(vpath)
	if err != nil {
		return ObjectInfo{}, err
	}
	info, err := pd.inner.PutStream(ctx, full, r)
	if err != nil {
		return ObjectInfo{}, err
	}
	return pd.stripPrefix(info), nil
}

func (pd *PrefixDisk) Get(ctx context.Context, vpath string) ([]byte, error) {
	_, full, err := pd.qualify(vpath)
	if err != nil {
		return nil, err
	}
	return pd.inner.Get(ctx, full)
}

func (pd *PrefixDisk) GetStream(ctx context.Context, vpath string) (io.ReadCloser, ObjectInfo, error) {
	_, full, err := pd.qualify(vpath)
	if err != nil {
		return nil, ObjectInfo{}, err
	}
	rc, info, err := pd.inner.GetStream(ctx, full)
	if err != nil {
		return nil, ObjectInfo{}, err
	}
	return rc, pd.stripPrefix(info), nil
}

func (pd *PrefixDisk) Exists(ctx context.Context, vpath string) bool {
	_, full, err := pd.qualify(vpath)
	if err != nil {
		return false
	}
	return pd.inner.Exists(ctx, full)
}

func (pd *PrefixDisk) Missing(ctx context.Context, vpath string) bool {
	return !pd.Exists(ctx, vpath)
}

func (pd *PrefixDisk) Stat(ctx context.Context, vpath string) (ObjectInfo, error) {
	_, full, err := pd.qualify(vpath)
	if err != nil {
		return ObjectInfo{}, err
	}
	info, err := pd.inner.Stat(ctx, full)
	if err != nil {
		return ObjectInfo{}, err
	}
	return pd.stripPrefix(info), nil
}

func (pd *PrefixDisk) Copy(ctx context.Context, src, dst string) (ObjectInfo, error) {
	_, fullSrc, err := pd.qualify(src)
	if err != nil {
		return ObjectInfo{}, err
	}
	_, fullDst, err := pd.qualify(dst)
	if err != nil {
		return ObjectInfo{}, err
	}
	info, err := pd.inner.Copy(ctx, fullSrc, fullDst)
	if err != nil {
		return ObjectInfo{}, err
	}
	return pd.stripPrefix(info), nil
}

func (pd *PrefixDisk) Move(ctx context.Context, src, dst string) (ObjectInfo, error) {
	_, fullSrc, err := pd.qualify(src)
	if err != nil {
		return ObjectInfo{}, err
	}
	_, fullDst, err := pd.qualify(dst)
	if err != nil {
		return ObjectInfo{}, err
	}
	info, err := pd.inner.Move(ctx, fullSrc, fullDst)
	if err != nil {
		return ObjectInfo{}, err
	}
	return pd.stripPrefix(info), nil
}

func (pd *PrefixDisk) Delete(ctx context.Context, vpath string) error {
	_, full, err := pd.qualify(vpath)
	if err != nil {
		return err
	}
	return pd.inner.Delete(ctx, full)
}

func (pd *PrefixDisk) MakeDirectory(ctx context.Context, dirPath string) error {
	_, full, err := pd.qualify(dirPath)
	if err != nil {
		return err
	}
	return pd.inner.MakeDirectory(ctx, full)
}

func (pd *PrefixDisk) DeleteDirectory(ctx context.Context, dirPath string) error {
	_, full, err := pd.qualify(dirPath)
	if err != nil {
		return err
	}
	return pd.inner.DeleteDirectory(ctx, full)
}

func (pd *PrefixDisk) ListContents(ctx context.Context, prefix string, recursive bool) ([]ObjectInfo, error) {
	cleanSub, err := normalizeVirtualPrefix(prefix)
	if err != nil {
		return nil, err
	}
	targetPrefix := pd.prefix
	if cleanSub != "" {
		targetPrefix = pd.prefix + "/" + cleanSub
	}
	items, err := pd.inner.ListContents(ctx, targetPrefix, recursive)
	if err != nil {
		return nil, err
	}
	out := make([]ObjectInfo, 0, len(items))
	for _, it := range items {
		out = append(out, pd.stripPrefix(it))
	}
	return out, nil
}

func (pd *PrefixDisk) Checksum(ctx context.Context, vpath string) (string, error) {
	_, full, err := pd.qualify(vpath)
	if err != nil {
		return "", err
	}
	return pd.inner.Checksum(ctx, full)
}

func (pd *PrefixDisk) Size(ctx context.Context, vpath string) (int64, error) {
	_, full, err := pd.qualify(vpath)
	if err != nil {
		return 0, err
	}
	return pd.inner.Size(ctx, full)
}

func (pd *PrefixDisk) LastModified(ctx context.Context, vpath string) (time.Time, error) {
	_, full, err := pd.qualify(vpath)
	if err != nil {
		return time.Time{}, err
	}
	return pd.inner.LastModified(ctx, full)
}

func (pd *PrefixDisk) GetVisibility(ctx context.Context, vpath string) (Visibility, error) {
	_, full, err := pd.qualify(vpath)
	if err != nil {
		return "", err
	}
	return pd.inner.GetVisibility(ctx, full)
}

func (pd *PrefixDisk) SetVisibility(ctx context.Context, vpath string, vis Visibility) error {
	_, full, err := pd.qualify(vpath)
	if err != nil {
		return err
	}
	return pd.inner.SetVisibility(ctx, full, vis)
}

func (pd *PrefixDisk) FS() fs.FS {
	return &diskFSAdapter{disk: pd}
}

// ============================================================================
// ReadOnlyDisk — Immutable Write-Guard Decorator
// ============================================================================

// ReadOnlyDisk wraps any Disk and rejects all mutating operations with ErrReadOnlyDisk.
type ReadOnlyDisk struct {
	inner Disk
}

// NewReadOnlyDisk constructs an immutable ReadOnlyDisk over inner.
func NewReadOnlyDisk(inner Disk) (*ReadOnlyDisk, error) {
	if inner == nil {
		return nil, errors.New("storage: ReadOnlyDisk requires a non-nil inner Disk")
	}
	return &ReadOnlyDisk{inner: inner}, nil
}

func (ro *ReadOnlyDisk) Put(_ context.Context, _ string, _ []byte) (ObjectInfo, error) {
	return ObjectInfo{}, ErrReadOnlyDisk
}
func (ro *ReadOnlyDisk) PutStream(_ context.Context, _ string, _ io.Reader) (ObjectInfo, error) {
	return ObjectInfo{}, ErrReadOnlyDisk
}
func (ro *ReadOnlyDisk) Append(_ context.Context, _ string, _ []byte) (ObjectInfo, error) {
	return ObjectInfo{}, ErrReadOnlyDisk
}
func (ro *ReadOnlyDisk) Copy(_ context.Context, _, _ string) (ObjectInfo, error) {
	return ObjectInfo{}, ErrReadOnlyDisk
}
func (ro *ReadOnlyDisk) Move(_ context.Context, _, _ string) (ObjectInfo, error) {
	return ObjectInfo{}, ErrReadOnlyDisk
}
func (ro *ReadOnlyDisk) Delete(_ context.Context, _ string) error {
	return ErrReadOnlyDisk
}
func (ro *ReadOnlyDisk) MakeDirectory(_ context.Context, _ string) error {
	return ErrReadOnlyDisk
}
func (ro *ReadOnlyDisk) DeleteDirectory(_ context.Context, _ string) error {
	return ErrReadOnlyDisk
}
func (ro *ReadOnlyDisk) SetVisibility(_ context.Context, _ string, _ Visibility) error {
	return ErrReadOnlyDisk
}

func (ro *ReadOnlyDisk) Get(ctx context.Context, vpath string) ([]byte, error) {
	return ro.inner.Get(ctx, vpath)
}
func (ro *ReadOnlyDisk) GetStream(ctx context.Context, vpath string) (io.ReadCloser, ObjectInfo, error) {
	return ro.inner.GetStream(ctx, vpath)
}
func (ro *ReadOnlyDisk) Exists(ctx context.Context, vpath string) bool  { return ro.inner.Exists(ctx, vpath) }
func (ro *ReadOnlyDisk) Missing(ctx context.Context, vpath string) bool { return ro.inner.Missing(ctx, vpath) }
func (ro *ReadOnlyDisk) Stat(ctx context.Context, vpath string) (ObjectInfo, error) {
	return ro.inner.Stat(ctx, vpath)
}
func (ro *ReadOnlyDisk) ListContents(ctx context.Context, prefix string, recursive bool) ([]ObjectInfo, error) {
	return ro.inner.ListContents(ctx, prefix, recursive)
}
func (ro *ReadOnlyDisk) Checksum(ctx context.Context, vpath string) (string, error) {
	return ro.inner.Checksum(ctx, vpath)
}
func (ro *ReadOnlyDisk) Size(ctx context.Context, vpath string) (int64, error) {
	return ro.inner.Size(ctx, vpath)
}
func (ro *ReadOnlyDisk) LastModified(ctx context.Context, vpath string) (time.Time, error) {
	return ro.inner.LastModified(ctx, vpath)
}
func (ro *ReadOnlyDisk) GetVisibility(ctx context.Context, vpath string) (Visibility, error) {
	return ro.inner.GetVisibility(ctx, vpath)
}
func (ro *ReadOnlyDisk) FS() fs.FS {
	return &diskFSAdapter{disk: ro}
}

// ============================================================================
// TieredDisk — L1 Fast Cache + L2 Authoritative Backing Store
// ============================================================================

// TieredOptions configures a TieredDisk (hot L1 cache + cold L2 authoritative store).
type TieredOptions struct {
	// ReadThroughPopulate copies objects from coldL2 into hotL1 on a cache miss when true.
	ReadThroughPopulate bool
	// WriteThrough writes to both coldL2 and hotL1 on Put/PutStream when true (when false, invalidates hotL1 on write).
	WriteThrough bool
	// MaxHotObjectBytes skips caching objects larger than this threshold in hotL1 (0 means unlimited).
	MaxHotObjectBytes int64
}

// TieredStats reports cache hit/miss and write-through telemetry for a TieredDisk.
type TieredStats struct {
	HotHits         uint64 `json:"hot_hits"`
	ColdFallbacks   uint64 `json:"cold_fallbacks"`
	PopulatedHot    uint64 `json:"populated_hot"`
	WriteThroughOps uint64 `json:"write_through_ops"`
}

// TieredDisk coordinates a fast L1 cache Disk (`hotL1`) in front of an authoritative L2 Disk (`coldL2`).
type TieredDisk struct {
	hotL1           Disk
	coldL2          Disk
	opts            TieredOptions
	hotHits         atomic.Uint64
	coldFallbacks   atomic.Uint64
	populatedHot    atomic.Uint64
	writeThroughOps atomic.Uint64
}

// NewTieredDisk constructs a TieredDisk with hotL1 as the L1 cache and coldL2 as the authoritative store.
func NewTieredDisk(hotL1, coldL2 Disk, opts TieredOptions) (*TieredDisk, error) {
	if hotL1 == nil || coldL2 == nil {
		return nil, errors.New("storage: TieredDisk requires non-nil hotL1 and coldL2 Disks")
	}
	return &TieredDisk{
		hotL1:  hotL1,
		coldL2: coldL2,
		opts:   opts,
	}, nil
}

// Stats returns a snapshot of the TieredDisk's L1/L2 counters.
func (td *TieredDisk) Stats() TieredStats {
	return TieredStats{
		HotHits:         td.hotHits.Load(),
		ColdFallbacks:   td.coldFallbacks.Load(),
		PopulatedHot:    td.populatedHot.Load(),
		WriteThroughOps: td.writeThroughOps.Load(),
	}
}

// EvictFromHot removes vpath from the L1 hot cache without deleting it from the authoritative L2 store.
func (td *TieredDisk) EvictFromHot(ctx context.Context, vpath string) error {
	err := td.hotL1.Delete(ctx, vpath)
	if errors.Is(err, ErrFileNotFound) {
		return nil
	}
	return err
}

func (td *TieredDisk) shouldCacheSize(size int64) bool {
	return td.opts.MaxHotObjectBytes <= 0 || size <= td.opts.MaxHotObjectBytes
}

func (td *TieredDisk) Put(ctx context.Context, vpath string, data []byte) (ObjectInfo, error) {
	info, err := td.coldL2.Put(ctx, vpath, data)
	if err != nil {
		return ObjectInfo{}, err
	}
	if td.opts.WriteThrough && td.shouldCacheSize(int64(len(data))) {
		if _, herr := td.hotL1.Put(ctx, vpath, data); herr == nil {
			td.writeThroughOps.Add(1)
		}
	} else {
		_ = td.hotL1.Delete(ctx, vpath)
	}
	return info, nil
}

func (td *TieredDisk) PutStream(ctx context.Context, vpath string, r io.Reader) (ObjectInfo, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return ObjectInfo{}, err
	}
	return td.Put(ctx, vpath, data)
}

func (td *TieredDisk) Get(ctx context.Context, vpath string) ([]byte, error) {
	if data, err := td.hotL1.Get(ctx, vpath); err == nil {
		td.hotHits.Add(1)
		return data, nil
	}
	td.coldFallbacks.Add(1)
	data, err := td.coldL2.Get(ctx, vpath)
	if err != nil {
		return nil, err
	}
	if td.opts.ReadThroughPopulate && td.shouldCacheSize(int64(len(data))) {
		if _, herr := td.hotL1.Put(ctx, vpath, data); herr == nil {
			td.populatedHot.Add(1)
		}
	}
	return data, nil
}

func (td *TieredDisk) GetStream(ctx context.Context, vpath string) (io.ReadCloser, ObjectInfo, error) {
	if rc, info, err := td.hotL1.GetStream(ctx, vpath); err == nil {
		td.hotHits.Add(1)
		return rc, info, nil
	}
	td.coldFallbacks.Add(1)
	if !td.opts.ReadThroughPopulate {
		return td.coldL2.GetStream(ctx, vpath)
	}
	data, err := td.coldL2.Get(ctx, vpath)
	if err != nil {
		return nil, ObjectInfo{}, err
	}
	info, err := td.coldL2.Stat(ctx, vpath)
	if err != nil {
		return nil, ObjectInfo{}, err
	}
	if td.shouldCacheSize(int64(len(data))) {
		if _, herr := td.hotL1.Put(ctx, vpath, data); herr == nil {
			td.populatedHot.Add(1)
		}
	}
	return &seekableBytesReadCloser{Reader: bytes.NewReader(data)}, info, nil
}

func (td *TieredDisk) Exists(ctx context.Context, vpath string) bool {
	return td.hotL1.Exists(ctx, vpath) || td.coldL2.Exists(ctx, vpath)
}

func (td *TieredDisk) Missing(ctx context.Context, vpath string) bool {
	return !td.Exists(ctx, vpath)
}

func (td *TieredDisk) Stat(ctx context.Context, vpath string) (ObjectInfo, error) {
	if info, err := td.hotL1.Stat(ctx, vpath); err == nil {
		return info, nil
	}
	return td.coldL2.Stat(ctx, vpath)
}

func (td *TieredDisk) Copy(ctx context.Context, src, dst string) (ObjectInfo, error) {
	info, err := td.coldL2.Copy(ctx, src, dst)
	if err != nil {
		return ObjectInfo{}, err
	}
	if td.opts.WriteThrough && td.hotL1.Exists(ctx, src) {
		_, _ = td.hotL1.Copy(ctx, src, dst)
	} else {
		_ = td.hotL1.Delete(ctx, dst)
	}
	return info, nil
}

func (td *TieredDisk) Move(ctx context.Context, src, dst string) (ObjectInfo, error) {
	info, err := td.coldL2.Move(ctx, src, dst)
	if err != nil {
		return ObjectInfo{}, err
	}
	_ = td.hotL1.Delete(ctx, src)
	_ = td.hotL1.Delete(ctx, dst)
	return info, nil
}

func (td *TieredDisk) Delete(ctx context.Context, vpath string) error {
	_ = td.hotL1.Delete(ctx, vpath)
	return td.coldL2.Delete(ctx, vpath)
}

func (td *TieredDisk) MakeDirectory(ctx context.Context, dirPath string) error {
	_ = td.hotL1.MakeDirectory(ctx, dirPath)
	return td.coldL2.MakeDirectory(ctx, dirPath)
}

func (td *TieredDisk) DeleteDirectory(ctx context.Context, dirPath string) error {
	_ = td.hotL1.DeleteDirectory(ctx, dirPath)
	return td.coldL2.DeleteDirectory(ctx, dirPath)
}

func (td *TieredDisk) ListContents(ctx context.Context, prefix string, recursive bool) ([]ObjectInfo, error) {
	return td.coldL2.ListContents(ctx, prefix, recursive)
}

func (td *TieredDisk) Checksum(ctx context.Context, vpath string) (string, error) {
	if sum, err := td.hotL1.Checksum(ctx, vpath); err == nil {
		return sum, nil
	}
	return td.coldL2.Checksum(ctx, vpath)
}

func (td *TieredDisk) Size(ctx context.Context, vpath string) (int64, error) {
	if sz, err := td.hotL1.Size(ctx, vpath); err == nil {
		return sz, nil
	}
	return td.coldL2.Size(ctx, vpath)
}

func (td *TieredDisk) LastModified(ctx context.Context, vpath string) (time.Time, error) {
	return td.coldL2.LastModified(ctx, vpath)
}

func (td *TieredDisk) GetVisibility(ctx context.Context, vpath string) (Visibility, error) {
	return td.coldL2.GetVisibility(ctx, vpath)
}

func (td *TieredDisk) SetVisibility(ctx context.Context, vpath string, vis Visibility) error {
	_ = td.hotL1.SetVisibility(ctx, vpath, vis)
	return td.coldL2.SetVisibility(ctx, vpath, vis)
}

func (td *TieredDisk) FS() fs.FS {
	return &diskFSAdapter{disk: td}
}

// ============================================================================
// ReplicatedDisk — Primary + Multi-Replica Write Fanout & Read Failover
// ============================================================================

// ReplicatedOptions configures write consistency and read failover for a ReplicatedDisk.
type ReplicatedOptions struct {
	// RequireAllReplicasOnWrite fails a write if any replica fails when true; when false, replica errors are recorded as degraded writes.
	RequireAllReplicasOnWrite bool
	// ReadFallbackToReplicas falls back to replicas in order if reading from primary fails.
	ReadFallbackToReplicas bool
}

// ReplicatedStats reports replication telemetry for a ReplicatedDisk.
type ReplicatedStats struct {
	PrimaryWrites      uint64 `json:"primary_writes"`
	ReplicaWrites      uint64 `json:"replica_writes"`
	ReplicaWriteErrors uint64 `json:"replica_write_errors"`
	ReplicaReadHits    uint64 `json:"replica_read_hits"`
}

// ReplicatedDisk replicates writes across a primary Disk and one or more replica Disks.
type ReplicatedDisk struct {
	primary            Disk
	replicas           []Disk
	opts               ReplicatedOptions
	primaryWrites      atomic.Uint64
	replicaWrites      atomic.Uint64
	replicaWriteErrors atomic.Uint64
	replicaReadHits    atomic.Uint64
}

// NewReplicatedDisk constructs a ReplicatedDisk from a primary Disk and one or more replica Disks.
func NewReplicatedDisk(primary Disk, replicas []Disk, opts ReplicatedOptions) (*ReplicatedDisk, error) {
	if primary == nil {
		return nil, errors.New("storage: ReplicatedDisk requires a non-nil primary Disk")
	}
	var cleanReplicas []Disk
	for _, r := range replicas {
		if r != nil {
			cleanReplicas = append(cleanReplicas, r)
		}
	}
	if len(cleanReplicas) == 0 {
		return nil, errors.New("storage: ReplicatedDisk requires at least one non-nil replica Disk")
	}
	return &ReplicatedDisk{
		primary:  primary,
		replicas: cleanReplicas,
		opts:     opts,
	}, nil
}

// Stats returns a snapshot of replication counters.
func (rd *ReplicatedDisk) Stats() ReplicatedStats {
	return ReplicatedStats{
		PrimaryWrites:      rd.primaryWrites.Load(),
		ReplicaWrites:      rd.replicaWrites.Load(),
		ReplicaWriteErrors: rd.replicaWriteErrors.Load(),
		ReplicaReadHits:    rd.replicaReadHits.Load(),
	}
}

// RepairReplica incrementally synchronizes replicaIndex from the primary Disk using SyncDisk.
func (rd *ReplicatedDisk) RepairReplica(ctx context.Context, replicaIndex int, deleteExtraneous bool) (SyncReport, error) {
	if replicaIndex < 0 || replicaIndex >= len(rd.replicas) {
		return SyncReport{}, fmt.Errorf("storage: replica index %d out of range [0..%d)", replicaIndex, len(rd.replicas))
	}
	return SyncDisk(ctx, rd.primary, "", rd.replicas[replicaIndex], "", SyncOptions{
		DeleteExtraneous: deleteExtraneous,
	})
}

func (rd *ReplicatedDisk) Put(ctx context.Context, vpath string, data []byte) (ObjectInfo, error) {
	info, err := rd.primary.Put(ctx, vpath, data)
	if err != nil {
		return ObjectInfo{}, err
	}
	rd.primaryWrites.Add(1)
	for _, rep := range rd.replicas {
		if _, rerr := rep.Put(ctx, vpath, data); rerr != nil {
			rd.replicaWriteErrors.Add(1)
			if rd.opts.RequireAllReplicasOnWrite {
				return ObjectInfo{}, fmt.Errorf("storage: replica Put %q failed: %w", vpath, rerr)
			}
		} else {
			rd.replicaWrites.Add(1)
		}
	}
	return info, nil
}

func (rd *ReplicatedDisk) PutStream(ctx context.Context, vpath string, r io.Reader) (ObjectInfo, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return ObjectInfo{}, err
	}
	return rd.Put(ctx, vpath, data)
}

func (rd *ReplicatedDisk) Get(ctx context.Context, vpath string) ([]byte, error) {
	data, err := rd.primary.Get(ctx, vpath)
	if err == nil {
		return data, nil
	}
	if !rd.opts.ReadFallbackToReplicas {
		return nil, err
	}
	for _, rep := range rd.replicas {
		if rdata, rerr := rep.Get(ctx, vpath); rerr == nil {
			rd.replicaReadHits.Add(1)
			return rdata, nil
		}
	}
	return nil, err
}

func (rd *ReplicatedDisk) GetStream(ctx context.Context, vpath string) (io.ReadCloser, ObjectInfo, error) {
	rc, info, err := rd.primary.GetStream(ctx, vpath)
	if err == nil {
		return rc, info, nil
	}
	if !rd.opts.ReadFallbackToReplicas {
		return nil, ObjectInfo{}, err
	}
	for _, rep := range rd.replicas {
		if rrc, rinfo, rerr := rep.GetStream(ctx, vpath); rerr == nil {
			rd.replicaReadHits.Add(1)
			return rrc, rinfo, nil
		}
	}
	return nil, ObjectInfo{}, err
}

func (rd *ReplicatedDisk) Exists(ctx context.Context, vpath string) bool {
	if rd.primary.Exists(ctx, vpath) {
		return true
	}
	if rd.opts.ReadFallbackToReplicas {
		for _, rep := range rd.replicas {
			if rep.Exists(ctx, vpath) {
				return true
			}
		}
	}
	return false
}

func (rd *ReplicatedDisk) Missing(ctx context.Context, vpath string) bool {
	return !rd.Exists(ctx, vpath)
}

func (rd *ReplicatedDisk) Stat(ctx context.Context, vpath string) (ObjectInfo, error) {
	info, err := rd.primary.Stat(ctx, vpath)
	if err == nil {
		return info, nil
	}
	if rd.opts.ReadFallbackToReplicas {
		for _, rep := range rd.replicas {
			if rinfo, rerr := rep.Stat(ctx, vpath); rerr == nil {
				return rinfo, nil
			}
		}
	}
	return ObjectInfo{}, err
}

func (rd *ReplicatedDisk) Copy(ctx context.Context, src, dst string) (ObjectInfo, error) {
	info, err := rd.primary.Copy(ctx, src, dst)
	if err != nil {
		return ObjectInfo{}, err
	}
	rd.primaryWrites.Add(1)
	for _, rep := range rd.replicas {
		if _, rerr := rep.Copy(ctx, src, dst); rerr != nil {
			rd.replicaWriteErrors.Add(1)
			if rd.opts.RequireAllReplicasOnWrite {
				return ObjectInfo{}, rerr
			}
		} else {
			rd.replicaWrites.Add(1)
		}
	}
	return info, nil
}

func (rd *ReplicatedDisk) Move(ctx context.Context, src, dst string) (ObjectInfo, error) {
	info, err := rd.primary.Move(ctx, src, dst)
	if err != nil {
		return ObjectInfo{}, err
	}
	rd.primaryWrites.Add(1)
	for _, rep := range rd.replicas {
		if _, rerr := rep.Move(ctx, src, dst); rerr != nil {
			rd.replicaWriteErrors.Add(1)
			if rd.opts.RequireAllReplicasOnWrite {
				return ObjectInfo{}, rerr
			}
		} else {
			rd.replicaWrites.Add(1)
		}
	}
	return info, nil
}

func (rd *ReplicatedDisk) Delete(ctx context.Context, vpath string) error {
	err := rd.primary.Delete(ctx, vpath)
	for _, rep := range rd.replicas {
		if rerr := rep.Delete(ctx, vpath); rerr != nil && !errors.Is(rerr, ErrFileNotFound) {
			rd.replicaWriteErrors.Add(1)
			if rd.opts.RequireAllReplicasOnWrite && err == nil {
				err = rerr
			}
		}
	}
	return err
}

func (rd *ReplicatedDisk) MakeDirectory(ctx context.Context, dirPath string) error {
	if err := rd.primary.MakeDirectory(ctx, dirPath); err != nil {
		return err
	}
	for _, rep := range rd.replicas {
		if rerr := rep.MakeDirectory(ctx, dirPath); rerr != nil {
			rd.replicaWriteErrors.Add(1)
			if rd.opts.RequireAllReplicasOnWrite {
				return rerr
			}
		}
	}
	return nil
}

func (rd *ReplicatedDisk) DeleteDirectory(ctx context.Context, dirPath string) error {
	err := rd.primary.DeleteDirectory(ctx, dirPath)
	for _, rep := range rd.replicas {
		if rerr := rep.DeleteDirectory(ctx, dirPath); rerr != nil {
			rd.replicaWriteErrors.Add(1)
			if rd.opts.RequireAllReplicasOnWrite && err == nil {
				err = rerr
			}
		}
	}
	return err
}

func (rd *ReplicatedDisk) ListContents(ctx context.Context, prefix string, recursive bool) ([]ObjectInfo, error) {
	return rd.primary.ListContents(ctx, prefix, recursive)
}

func (rd *ReplicatedDisk) Checksum(ctx context.Context, vpath string) (string, error) {
	sum, err := rd.primary.Checksum(ctx, vpath)
	if err == nil {
		return sum, nil
	}
	if rd.opts.ReadFallbackToReplicas {
		for _, rep := range rd.replicas {
			if rsum, rerr := rep.Checksum(ctx, vpath); rerr == nil {
				return rsum, nil
			}
		}
	}
	return "", err
}

func (rd *ReplicatedDisk) Size(ctx context.Context, vpath string) (int64, error) {
	info, err := rd.Stat(ctx, vpath)
	if err != nil {
		return 0, err
	}
	return info.Size, nil
}

func (rd *ReplicatedDisk) LastModified(ctx context.Context, vpath string) (time.Time, error) {
	info, err := rd.Stat(ctx, vpath)
	if err != nil {
		return time.Time{}, err
	}
	return info.ModTime, nil
}

func (rd *ReplicatedDisk) GetVisibility(ctx context.Context, vpath string) (Visibility, error) {
	return rd.primary.GetVisibility(ctx, vpath)
}

func (rd *ReplicatedDisk) SetVisibility(ctx context.Context, vpath string, vis Visibility) error {
	if err := rd.primary.SetVisibility(ctx, vpath, vis); err != nil {
		return err
	}
	for _, rep := range rd.replicas {
		_ = rep.SetVisibility(ctx, vpath, vis)
	}
	return nil
}

func (rd *ReplicatedDisk) FS() fs.FS {
	return &diskFSAdapter{disk: rd}
}
