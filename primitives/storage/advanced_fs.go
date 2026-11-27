package storage

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ErrQuotaExceeded is returned when a write operation would exceed configured storage quotas.
var ErrQuotaExceeded = errors.New("storage: quota exceeded")

// ErrVersionNotFound is returned when a requested historical object version does not exist.
var ErrVersionNotFound = errors.New("storage: object version not found")

var ioBufPool = sync.Pool{
	New: func() any {
		var b [32 * 1024]byte
		return &b
	},
}

func acquireIOBuffer() *[32 * 1024]byte {
	return ioBufPool.Get().(*[32 * 1024]byte)
}

func releaseIOBuffer(b *[32 * 1024]byte) {
	if b != nil {
		ioBufPool.Put(b)
	}
}

type seekableBytesReadCloser struct {
	*bytes.Reader
}

func (s *seekableBytesReadCloser) Close() error { return nil }

// UniqueBlobCount returns the number of unique content-addressed physical blobs stored in the CASDisk.
func (cd *CASDisk) UniqueBlobCount() int {
	cd.mu.RLock()
	n := len(cd.refCounts)
	cd.mu.RUnlock()
	return n
}

// ============================================================================
// Extended Filesystem Operations: Append, Touch, Chmod, Chtimes, Equal, Temp
// ============================================================================

// AppendableDisk is an optional interface implemented by disks that support native append.
type AppendableDisk interface {
	Disk
	Append(ctx context.Context, vpath string, data []byte) (ObjectInfo, error)
}

// Append appends data to vpath on LocalDisk (creating the file if it does not exist).
func (ld *LocalDisk) Append(ctx context.Context, vpath string, data []byte) (ObjectInfo, error) {
	if err := ctx.Err(); err != nil {
		return ObjectInfo{}, err
	}
	cleanV, osPath, err := ld.resolveOSPath(vpath)
	if err != nil {
		return ObjectInfo{}, err
	}
	if err := os.MkdirAll(filepath.Dir(osPath), 0o700); err != nil {
		return ObjectInfo{}, err
	}
	f, err := os.OpenFile(osPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return ObjectInfo{}, err
	}
	if _, werr := f.Write(data); werr != nil {
		_ = f.Close()
		return ObjectInfo{}, werr
	}
	if cerr := f.Close(); cerr != nil {
		return ObjectInfo{}, cerr
	}
	// Recompute checksum via streaming read
	sumHex, size, err := ld.recomputeChecksum(osPath)
	if err != nil {
		return ObjectInfo{}, err
	}
	ld.mu.Lock()
	vis := ld.vis[cleanV]
	if vis == "" {
		vis = VisibilityPrivate
		ld.vis[cleanV] = vis
	}
	ld.sums[cleanV] = sumHex
	ld.mu.Unlock()
	return ObjectInfo{
		Path:        cleanV,
		Name:        path.Base(cleanV),
		Size:        size,
		IsDir:       false,
		ContentType: detectMIMEFromBytesAndName(data, cleanV),
		SHA256:      sumHex,
		Visibility:  vis,
		ModTime:     time.Now().UTC(),
	}, nil
}

func (ld *LocalDisk) recomputeChecksum(osPath string) (string, int64, error) {
	f, err := os.Open(osPath)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	bufPtr := acquireIOBuffer()
	defer releaseIOBuffer(bufPtr)
	n, err := io.CopyBuffer(h, f, bufPtr[:])
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// Append appends data to vpath on MemoryDisk (creating the file if it does not exist).
func (md *MemoryDisk) Append(ctx context.Context, vpath string, data []byte) (ObjectInfo, error) {
	if err := ctx.Err(); err != nil {
		return ObjectInfo{}, err
	}
	cleanV, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return ObjectInfo{}, err
	}
	now := time.Now().UTC()
	md.mu.Lock()
	existing := md.files[cleanV]
	combined := make([]byte, len(existing.data)+len(data))
	copy(combined, existing.data)
	copy(combined[len(existing.data):], data)
	sum := sha256.Sum256(combined)
	sumHex := hex.EncodeToString(sum[:])
	ct := detectMIMEFromBytesAndName(combined, cleanV)
	vis := existing.visibility
	if vis == "" {
		vis = VisibilityPrivate
	}
	md.files[cleanV] = memoryObject{
		data:        combined,
		contentType: ct,
		sha256:      sumHex,
		visibility:  vis,
		modTime:     now,
	}
	md.mu.Unlock()
	return ObjectInfo{
		Path:        cleanV,
		Name:        path.Base(cleanV),
		Size:        int64(len(combined)),
		IsDir:       false,
		ContentType: ct,
		SHA256:      sumHex,
		Visibility:  vis,
		ModTime:     now,
	}, nil
}

// Append appends data to vpath on any Disk, using native AppendableDisk support when available
// and falling back to Get + Put for immutable backends.
func Append(ctx context.Context, disk Disk, vpath string, data []byte) (ObjectInfo, error) {
	if ad, ok := disk.(AppendableDisk); ok {
		return ad.Append(ctx, vpath, data)
	}
	existing, err := disk.Get(ctx, vpath)
	if err != nil && !errors.Is(err, ErrFileNotFound) {
		return ObjectInfo{}, err
	}
	combined := make([]byte, len(existing)+len(data))
	copy(combined, existing)
	copy(combined[len(existing):], data)
	return disk.Put(ctx, vpath, combined)
}

// Touch creates an empty file at vpath if it does not exist, or updates its modification timestamp if it does.
func Touch(ctx context.Context, disk Disk, vpath string, at time.Time) (ObjectInfo, error) {
	if at.IsZero() {
		at = time.Now().UTC()
	}
	if ld, ok := disk.(*LocalDisk); ok {
		cleanV, osPath, err := ld.resolveOSPath(vpath)
		if err != nil {
			return ObjectInfo{}, err
		}
		if _, statErr := os.Stat(osPath); errors.Is(statErr, os.ErrNotExist) {
			info, putErr := ld.Put(ctx, cleanV, nil)
			if putErr != nil {
				return ObjectInfo{}, putErr
			}
			_ = os.Chtimes(osPath, at, at)
			info.ModTime = at.UTC()
			return info, nil
		}
		if err := os.Chtimes(osPath, at, at); err != nil {
			return ObjectInfo{}, err
		}
		return ld.Stat(ctx, cleanV)
	}
	if md, ok := disk.(*MemoryDisk); ok {
		cleanV, err := NormalizeVirtualPath(vpath)
		if err != nil {
			return ObjectInfo{}, err
		}
		md.mu.Lock()
		obj, exists := md.files[cleanV]
		if !exists {
			sum := sha256.Sum256(nil)
			obj = memoryObject{
				data:        nil,
				contentType: "application/octet-stream",
				sha256:      hex.EncodeToString(sum[:]),
				visibility:  VisibilityPrivate,
			}
		}
		obj.modTime = at.UTC()
		md.files[cleanV] = obj
		md.mu.Unlock()
		return md.Stat(ctx, cleanV)
	}
	if disk.Missing(ctx, vpath) {
		return disk.Put(ctx, vpath, nil)
	}
	return disk.Stat(ctx, vpath)
}

// Chmod changes the POSIX permission bits of vpath on LocalDisk while rejecting unsafe world-writable bits.
func (ld *LocalDisk) Chmod(ctx context.Context, vpath string, mode fs.FileMode) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cleanV, osPath, err := ld.resolveOSPath(vpath)
	if err != nil {
		return err
	}
	perm := mode.Perm() &^ 0o002 // Never allow world-writable bit
	if err := os.Chmod(osPath, perm); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrFileNotFound
		}
		return err
	}
	ld.mu.Lock()
	if perm&0o004 != 0 {
		ld.vis[cleanV] = VisibilityPublic
	} else {
		ld.vis[cleanV] = VisibilityPrivate
	}
	ld.mu.Unlock()
	return nil
}

// Chtimes updates the access and modification timestamps of vpath on LocalDisk.
func (ld *LocalDisk) Chtimes(ctx context.Context, vpath string, atime, mtime time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_, osPath, err := ld.resolveOSPath(vpath)
	if err != nil {
		return err
	}
	if err := os.Chtimes(osPath, atime, mtime); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrFileNotFound
		}
		return err
	}
	return nil
}

// CleanupStaleTempFiles removes abandoned `.tmp.` files inside LocalDisk older than maxAge.
func (ld *LocalDisk) CleanupStaleTempFiles(maxAge time.Duration) (int, error) {
	cutoff := time.Now().UTC().Add(-maxAge)
	removed := 0
	err := filepath.WalkDir(ld.rootDir, func(osPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return nil
		}
		if !strings.Contains(d.Name(), ".tmp.") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if maxAge <= 0 || !info.ModTime().UTC().After(cutoff) {
			if os.Remove(osPath) == nil {
				removed++
			}
		}
		return nil
	})
	return removed, err
}

// Equal compares two objects (potentially across different Disk backends) using metadata fast-paths
// and bounded 32 KiB streaming byte comparison without loading whole files into RAM.
func Equal(ctx context.Context, diskA Disk, pathA string, diskB Disk, pathB string) (bool, error) {
	infoA, err := diskA.Stat(ctx, pathA)
	if err != nil {
		return false, err
	}
	infoB, err := diskB.Stat(ctx, pathB)
	if err != nil {
		return false, err
	}
	if infoA.Size != infoB.Size {
		return false, nil
	}
	if infoA.SHA256 != "" && infoB.SHA256 != "" {
		return infoA.SHA256 == infoB.SHA256, nil
	}
	rcA, _, err := diskA.GetStream(ctx, pathA)
	if err != nil {
		return false, err
	}
	defer rcA.Close()
	rcB, _, err := diskB.GetStream(ctx, pathB)
	if err != nil {
		return false, err
	}
	defer rcB.Close()

	bufAPtr := acquireIOBuffer()
	defer releaseIOBuffer(bufAPtr)
	bufBPtr := acquireIOBuffer()
	defer releaseIOBuffer(bufBPtr)
	bufA := bufAPtr[:]
	bufB := bufBPtr[:]

	for {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		nA, errA := io.ReadFull(rcA, bufA)
		nB, errB := io.ReadFull(rcB, bufB)
		if nA != nB || !bytes.Equal(bufA[:nA], bufB[:nB]) {
			return false, nil
		}
		if errors.Is(errA, io.EOF) && errors.Is(errB, io.EOF) {
			return true, nil
		}
		if errors.Is(errA, io.ErrUnexpectedEOF) && errors.Is(errB, io.ErrUnexpectedEOF) {
			return true, nil
		}
		if errA != nil && !errors.Is(errA, io.EOF) && !errors.Is(errA, io.ErrUnexpectedEOF) {
			return false, errA
		}
		if errB != nil && !errors.Is(errB, io.EOF) && !errors.Is(errB, io.ErrUnexpectedEOF) {
			return false, errB
		}
	}
}

// ReadLines streams vpath line-by-line without loading the entire file into memory.
func ReadLines(ctx context.Context, disk Disk, vpath string, fn func(lineNum int, line string) error) error {
	rc, _, err := disk.GetStream(ctx, vpath)
	if err != nil {
		return err
	}
	defer rc.Close()

	scanner := bufio.NewScanner(rc)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	lineNum := 0
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		lineNum++
		if err := fn(lineNum, scanner.Text()); err != nil {
			return err
		}
	}
	return scanner.Err()
}

// TempFile creates a uniquely named temporary object on disk under dirPrefix and returns its virtual path,
// a deterministic cleanup closure, and its ObjectInfo.
func TempFile(ctx context.Context, disk Disk, dirPrefix, namePrefix string, data []byte) (string, func() error, ObjectInfo, error) {
	cleanDir, err := normalizeVirtualPrefix(dirPrefix)
	if err != nil {
		return "", nil, ObjectInfo{}, err
	}
	if cleanDir == "" {
		cleanDir = "tmp"
	}
	if strings.TrimSpace(namePrefix) == "" {
		namePrefix = "temp"
	}
	cleanName, err := SanitizeFilename(namePrefix)
	if err != nil {
		cleanName = "temp"
	}
	var rnd [8]byte
	_, _ = rand.Read(rnd[:])
	vpath := cleanDir + "/" + cleanName + "_" + hex.EncodeToString(rnd[:]) + ".tmp"
	info, err := disk.Put(ctx, vpath, data)
	if err != nil {
		return "", nil, ObjectInfo{}, err
	}
	cleanup := func() error {
		return disk.Delete(context.Background(), vpath)
	}
	return vpath, cleanup, info, nil
}

// ============================================================================
// Rich Traversal, Filtering, Cursor Pagination, Bulk Delete & SyncDisk
// ============================================================================

// WalkFilter specifies declarative filtering criteria for WalkFiltered and Glob.
type WalkFilter struct {
	Pattern        string // Optional path.Match glob pattern (matched against Name or relative Path)
	Extensions     []string
	MinSize        int64
	MaxSize        int64
	ModifiedAfter  time.Time
	ModifiedBefore time.Time
	Recursive      bool
}

// WalkFiltered traverses prefix on disk and invokes fn for every ObjectInfo matching filter.
func WalkFiltered(ctx context.Context, disk Disk, prefix string, filter WalkFilter, fn func(ObjectInfo) error) error {
	items, err := disk.ListContents(ctx, prefix, filter.Recursive)
	if err != nil {
		return err
	}
	extSet := make(map[string]bool, len(filter.Extensions))
	for _, ext := range filter.Extensions {
		e := strings.ToLower(strings.TrimSpace(ext))
		if e != "" && !strings.HasPrefix(e, ".") {
			e = "." + e
		}
		if e != "" {
			extSet[e] = true
		}
	}
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return err
		}
		if filter.Pattern != "" {
			matchedName, err1 := path.Match(filter.Pattern, item.Name)
			matchedPath, err2 := path.Match(filter.Pattern, item.Path)
			if err1 != nil && err2 != nil {
				return err1
			}
			if !matchedName && !matchedPath {
				continue
			}
		}
		if len(extSet) > 0 {
			ext := strings.ToLower(path.Ext(item.Name))
			if !extSet[ext] {
				continue
			}
		}
		if filter.MinSize > 0 && item.Size < filter.MinSize {
			continue
		}
		if filter.MaxSize > 0 && item.Size > filter.MaxSize {
			continue
		}
		if !filter.ModifiedAfter.IsZero() && !item.ModTime.IsZero() && item.ModTime.Before(filter.ModifiedAfter) {
			continue
		}
		if !filter.ModifiedBefore.IsZero() && !item.ModTime.IsZero() && item.ModTime.After(filter.ModifiedBefore) {
			continue
		}
		if err := fn(item); err != nil {
			return err
		}
	}
	return nil
}

// Glob returns all objects under prefix whose name or path matches pattern.
func Glob(ctx context.Context, disk Disk, prefix, pattern string) ([]ObjectInfo, error) {
	var matched []ObjectInfo
	err := WalkFiltered(ctx, disk, prefix, WalkFilter{
		Pattern:   pattern,
		Recursive: true,
	}, func(info ObjectInfo) error {
		matched = append(matched, info)
		return nil
	})
	return matched, err
}

// ListPageOptions configures cursor-based pagination over a Disk.
type ListPageOptions struct {
	Prefix    string
	Recursive bool
	Limit     int
	Cursor    string
}

// ListPageResult holds a single page of objects and the cursor for the next page.
type ListPageResult struct {
	Items      []ObjectInfo `json:"items"`
	NextCursor string       `json:"next_cursor,omitempty"`
	HasMore    bool         `json:"has_more"`
	TotalCount int          `json:"total_count"`
}

// ListPaginated lists objects under opts.Prefix in deterministic lexicographical Path order
// using cursor-based pagination.
func ListPaginated(ctx context.Context, disk Disk, opts ListPageOptions) (ListPageResult, error) {
	items, err := disk.ListContents(ctx, opts.Prefix, opts.Recursive)
	if err != nil {
		return ListPageResult{}, err
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].Path < items[j].Path
	})
	total := len(items)
	limit := opts.Limit
	if limit <= 0 {
		limit = 50
	}
	startIdx := 0
	if opts.Cursor != "" {
		startIdx = sort.Search(len(items), func(i int) bool {
			return items[i].Path > opts.Cursor
		})
	}
	if startIdx >= len(items) {
		return ListPageResult{
			Items:      nil,
			TotalCount: total,
		}, nil
	}
	endIdx := startIdx + limit
	hasMore := false
	nextCursor := ""
	if endIdx < len(items) {
		hasMore = true
		nextCursor = items[endIdx-1].Path
	} else {
		endIdx = len(items)
	}
	page := append([]ObjectInfo(nil), items[startIdx:endIdx]...)
	return ListPageResult{
		Items:      page,
		NextCursor: nextCursor,
		HasMore:    hasMore,
		TotalCount: total,
	}, nil
}

// DeleteMany deletes multiple virtual paths from disk and returns the count of deleted objects.
func DeleteMany(ctx context.Context, disk Disk, paths []string) (int, error) {
	deleted := 0
	for _, p := range paths {
		if err := ctx.Err(); err != nil {
			return deleted, err
		}
		if err := disk.Delete(ctx, p); err != nil {
			return deleted, err
		}
		deleted++
	}
	return deleted, nil
}

// DeleteByPrefix deletes all objects matching prefix and returns the number of deleted objects.
func DeleteByPrefix(ctx context.Context, disk Disk, prefix string) (int, error) {
	items, err := disk.ListContents(ctx, prefix, true)
	if err != nil {
		return 0, err
	}
	deleted := 0
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return deleted, err
		}
		if err := disk.Delete(ctx, item.Path); err != nil {
			return deleted, err
		}
		deleted++
	}
	return deleted, nil
}

// SyncOptions configures incremental synchronization between two Disk backends.
type SyncOptions struct {
	DeleteExtraneous bool
	DryRun           bool
}

// SyncReport summarizes the actions performed by SyncDisk.
type SyncReport struct {
	Copied           int   `json:"copied"`
	Updated          int   `json:"updated"`
	Skipped          int   `json:"skipped"`
	Deleted          int   `json:"deleted"`
	BytesTransferred int64 `json:"bytes_transferred"`
}

// SyncDisk incrementally synchronizes objects from srcDisk/srcPrefix to dstDisk/dstPrefix,
// transferring only missing or modified objects (compared via SHA-256 and Size) via streaming I/O.
func SyncDisk(ctx context.Context, srcDisk Disk, srcPrefix string, dstDisk Disk, dstPrefix string, opts SyncOptions) (SyncReport, error) {
	cleanSrcPrefix, err := normalizeVirtualPrefix(srcPrefix)
	if err != nil {
		return SyncReport{}, err
	}
	cleanDstPrefix, err := normalizeVirtualPrefix(dstPrefix)
	if err != nil {
		return SyncReport{}, err
	}

	srcItems, err := srcDisk.ListContents(ctx, cleanSrcPrefix, true)
	if err != nil {
		return SyncReport{}, err
	}
	dstItems, err := dstDisk.ListContents(ctx, cleanDstPrefix, true)
	if err != nil {
		return SyncReport{}, err
	}

	dstMap := make(map[string]ObjectInfo, len(dstItems))
	for _, di := range dstItems {
		rel := di.Path
		if cleanDstPrefix != "" {
			rel = strings.TrimPrefix(di.Path, cleanDstPrefix+"/")
		}
		dstMap[rel] = di
	}

	seenRel := make(map[string]bool, len(srcItems))
	var report SyncReport

	for _, si := range srcItems {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		rel := si.Path
		if cleanSrcPrefix != "" {
			rel = strings.TrimPrefix(si.Path, cleanSrcPrefix+"/")
		}
		seenRel[rel] = true
		targetPath := rel
		if cleanDstPrefix != "" {
			targetPath = cleanDstPrefix + "/" + rel
		}

		if di, exists := dstMap[rel]; exists {
			same := di.Size == si.Size && si.SHA256 != "" && di.SHA256 == si.SHA256
			if same {
				report.Skipped++
				continue
			}
			if !opts.DryRun {
				rc, _, gerr := srcDisk.GetStream(ctx, si.Path)
				if gerr != nil {
					return report, gerr
				}
				info, perr := dstDisk.PutStream(ctx, targetPath, rc)
				_ = rc.Close()
				if perr != nil {
					return report, perr
				}
				report.BytesTransferred += info.Size
			} else {
				report.BytesTransferred += si.Size
			}
			report.Updated++
			continue
		}

		if !opts.DryRun {
			rc, _, gerr := srcDisk.GetStream(ctx, si.Path)
			if gerr != nil {
				return report, gerr
			}
			info, perr := dstDisk.PutStream(ctx, targetPath, rc)
			_ = rc.Close()
			if perr != nil {
				return report, perr
			}
			report.BytesTransferred += info.Size
		} else {
			report.BytesTransferred += si.Size
		}
		report.Copied++
	}

	if opts.DeleteExtraneous {
		for rel, di := range dstMap {
			if seenRel[rel] {
				continue
			}
			if !opts.DryRun {
				if err := dstDisk.Delete(ctx, di.Path); err != nil {
					return report, err
				}
			}
			report.Deleted++
		}
	}
	return report, nil
}

// ============================================================================
// Storage Quotas & Accounting Decorator (QuotaDisk)
// ============================================================================

// QuotaLimits defines capacity constraints enforced by a QuotaDisk.
type QuotaLimits struct {
	MaxBytes           int64
	MaxObjects         int
	MaxSingleFileBytes int64
}

// DiskUsage reports current capacity consumption on a QuotaDisk.
type DiskUsage struct {
	UsedBytes        int64   `json:"used_bytes"`
	ObjectCount      int     `json:"object_count"`
	MaxBytes         int64   `json:"max_bytes"`
	MaxObjects       int     `json:"max_objects"`
	UtilizationRatio float64 `json:"utilization_ratio"`
}

// QuotaDisk wraps any Disk and strictly enforces total byte, object count, and single-file size quotas.
type QuotaDisk struct {
	mu     sync.Mutex
	inner  Disk
	limits QuotaLimits
}

// NewQuotaDisk wraps inner with quota enforcement.
func NewQuotaDisk(inner Disk, limits QuotaLimits) (*QuotaDisk, error) {
	if inner == nil {
		return nil, errors.New("storage: QuotaDisk requires non-nil inner Disk")
	}
	return &QuotaDisk{
		inner:  inner,
		limits: limits,
	}, nil
}

// Usage calculates the current storage consumption across the QuotaDisk.
func (qd *QuotaDisk) Usage(ctx context.Context) (DiskUsage, error) {
	items, err := qd.inner.ListContents(ctx, "", true)
	if err != nil {
		return DiskUsage{}, err
	}
	var used int64
	for _, it := range items {
		used += it.Size
	}
	var ratio float64
	if qd.limits.MaxBytes > 0 {
		ratio = float64(used) / float64(qd.limits.MaxBytes)
	}
	return DiskUsage{
		UsedBytes:        used,
		ObjectCount:      len(items),
		MaxBytes:         qd.limits.MaxBytes,
		MaxObjects:       qd.limits.MaxObjects,
		UtilizationRatio: ratio,
	}, nil
}

func (qd *QuotaDisk) checkAndPutLocked(ctx context.Context, cleanV string, data []byte) (ObjectInfo, error) {
	sz := int64(len(data))
	if qd.limits.MaxSingleFileBytes > 0 && sz > qd.limits.MaxSingleFileBytes {
		return ObjectInfo{}, fmt.Errorf("%w: file size %d exceeds max single file size %d", ErrQuotaExceeded, sz, qd.limits.MaxSingleFileBytes)
	}
	items, err := qd.inner.ListContents(ctx, "", true)
	if err != nil {
		return ObjectInfo{}, err
	}
	var currentBytes int64
	existsAlready := false
	var prevSize int64
	for _, it := range items {
		currentBytes += it.Size
		if it.Path == cleanV {
			existsAlready = true
			prevSize = it.Size
		}
	}
	if !existsAlready && qd.limits.MaxObjects > 0 && len(items)+1 > qd.limits.MaxObjects {
		return ObjectInfo{}, fmt.Errorf("%w: object count limit %d reached", ErrQuotaExceeded, qd.limits.MaxObjects)
	}
	projected := currentBytes - prevSize + sz
	if qd.limits.MaxBytes > 0 && projected > qd.limits.MaxBytes {
		return ObjectInfo{}, fmt.Errorf("%w: projected usage %d exceeds max bytes %d", ErrQuotaExceeded, projected, qd.limits.MaxBytes)
	}
	return qd.inner.Put(ctx, cleanV, data)
}

func (qd *QuotaDisk) Put(ctx context.Context, vpath string, data []byte) (ObjectInfo, error) {
	cleanV, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return ObjectInfo{}, err
	}
	qd.mu.Lock()
	defer qd.mu.Unlock()
	return qd.checkAndPutLocked(ctx, cleanV, data)
}

func (qd *QuotaDisk) PutStream(ctx context.Context, vpath string, r io.Reader) (ObjectInfo, error) {
	cleanV, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return ObjectInfo{}, err
	}
	maxRead := qd.limits.MaxSingleFileBytes
	if qd.limits.MaxBytes > 0 && (maxRead == 0 || qd.limits.MaxBytes < maxRead) {
		maxRead = qd.limits.MaxBytes
	}
	var data []byte
	if maxRead > 0 {
		data, err = io.ReadAll(io.LimitReader(r, maxRead+1))
		if err != nil {
			return ObjectInfo{}, err
		}
		if int64(len(data)) > maxRead {
			return ObjectInfo{}, ErrQuotaExceeded
		}
	} else {
		data, err = io.ReadAll(r)
		if err != nil {
			return ObjectInfo{}, err
		}
	}
	qd.mu.Lock()
	defer qd.mu.Unlock()
	return qd.checkAndPutLocked(ctx, cleanV, data)
}

func (qd *QuotaDisk) Get(ctx context.Context, vpath string) ([]byte, error) {
	return qd.inner.Get(ctx, vpath)
}
func (qd *QuotaDisk) GetStream(ctx context.Context, vpath string) (io.ReadCloser, ObjectInfo, error) {
	return qd.inner.GetStream(ctx, vpath)
}
func (qd *QuotaDisk) Exists(ctx context.Context, vpath string) bool {
	return qd.inner.Exists(ctx, vpath)
}
func (qd *QuotaDisk) Missing(ctx context.Context, vpath string) bool {
	return qd.inner.Missing(ctx, vpath)
}
func (qd *QuotaDisk) Stat(ctx context.Context, vpath string) (ObjectInfo, error) {
	return qd.inner.Stat(ctx, vpath)
}
func (qd *QuotaDisk) Copy(ctx context.Context, src, dst string) (ObjectInfo, error) {
	b, err := qd.inner.Get(ctx, src)
	if err != nil {
		return ObjectInfo{}, err
	}
	return qd.Put(ctx, dst, b)
}
func (qd *QuotaDisk) Move(ctx context.Context, src, dst string) (ObjectInfo, error) {
	qd.mu.Lock()
	defer qd.mu.Unlock()
	return qd.inner.Move(ctx, src, dst)
}
func (qd *QuotaDisk) Delete(ctx context.Context, vpath string) error {
	qd.mu.Lock()
	defer qd.mu.Unlock()
	return qd.inner.Delete(ctx, vpath)
}
func (qd *QuotaDisk) MakeDirectory(ctx context.Context, dirPath string) error {
	return qd.inner.MakeDirectory(ctx, dirPath)
}
func (qd *QuotaDisk) DeleteDirectory(ctx context.Context, dirPath string) error {
	qd.mu.Lock()
	defer qd.mu.Unlock()
	return qd.inner.DeleteDirectory(ctx, dirPath)
}
func (qd *QuotaDisk) ListContents(ctx context.Context, prefix string, recursive bool) ([]ObjectInfo, error) {
	return qd.inner.ListContents(ctx, prefix, recursive)
}
func (qd *QuotaDisk) Checksum(ctx context.Context, vpath string) (string, error) {
	return qd.inner.Checksum(ctx, vpath)
}
func (qd *QuotaDisk) Size(ctx context.Context, vpath string) (int64, error) {
	return qd.inner.Size(ctx, vpath)
}
func (qd *QuotaDisk) LastModified(ctx context.Context, vpath string) (time.Time, error) {
	return qd.inner.LastModified(ctx, vpath)
}
func (qd *QuotaDisk) GetVisibility(ctx context.Context, vpath string) (Visibility, error) {
	return qd.inner.GetVisibility(ctx, vpath)
}
func (qd *QuotaDisk) SetVisibility(ctx context.Context, vpath string, vis Visibility) error {
	return qd.inner.SetVisibility(ctx, vpath, vis)
}
func (qd *QuotaDisk) FS() fs.FS { return &diskFSAdapter{disk: qd} }

// ============================================================================
// Object Versioning Decorator (VersionedDisk)
// ============================================================================

// ObjectVersion describes a single point-in-time revision of a versioned object.
type ObjectVersion struct {
	VersionID   string    `json:"version_id"`
	Path        string    `json:"path"`
	Size        int64     `json:"size"`
	SHA256      string    `json:"sha256"`
	ContentType string    `json:"content_type"`
	CreatedAt   time.Time `json:"created_at"`
	IsLatest    bool      `json:"is_latest"`
}

type versionRecord struct {
	meta ObjectVersion
	data []byte
}

// VersionedDisk wraps any Disk and retains immutable historical revisions whenever an object is
// created, overwritten, or deleted, up to maxVersionsPerPath.
type VersionedDisk struct {
	mu                 sync.RWMutex
	inner              Disk
	maxVersionsPerPath int
	seq                uint64
	history            map[string][]versionRecord
}

// NewVersionedDisk wraps inner with automatic revision retention.
func NewVersionedDisk(inner Disk, maxVersionsPerPath int) (*VersionedDisk, error) {
	if inner == nil {
		return nil, errors.New("storage: VersionedDisk requires non-nil inner Disk")
	}
	if maxVersionsPerPath <= 0 {
		maxVersionsPerPath = 10
	}
	return &VersionedDisk{
		inner:              inner,
		maxVersionsPerPath: maxVersionsPerPath,
		history:            make(map[string][]versionRecord),
	}, nil
}

func (vd *VersionedDisk) Put(ctx context.Context, vpath string, data []byte) (ObjectInfo, error) {
	cleanV, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return ObjectInfo{}, err
	}
	info, err := vd.inner.Put(ctx, cleanV, data)
	if err != nil {
		return ObjectInfo{}, err
	}
	cp := make([]byte, len(data))
	copy(cp, data)

	vd.mu.Lock()
	vd.seq++
	vid := fmt.Sprintf("v%d_%s", vd.seq, info.SHA256[:12])
	list := vd.history[cleanV]
	for i := range list {
		list[i].meta.IsLatest = false
	}
	rec := versionRecord{
		meta: ObjectVersion{
			VersionID:   vid,
			Path:        cleanV,
			Size:        info.Size,
			SHA256:      info.SHA256,
			ContentType: info.ContentType,
			CreatedAt:   info.ModTime,
			IsLatest:    true,
		},
		data: cp,
	}
	list = append(list, rec)
	if len(list) > vd.maxVersionsPerPath {
		list = list[len(list)-vd.maxVersionsPerPath:]
	}
	vd.history[cleanV] = list
	vd.mu.Unlock()
	return info, nil
}

func (vd *VersionedDisk) PutStream(ctx context.Context, vpath string, r io.Reader) (ObjectInfo, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return ObjectInfo{}, err
	}
	return vd.Put(ctx, vpath, data)
}

// ListVersions returns all retained versions for vpath in chronological order (oldest to newest).
func (vd *VersionedDisk) ListVersions(ctx context.Context, vpath string) ([]ObjectVersion, error) {
	cleanV, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return nil, err
	}
	vd.mu.RLock()
	list := vd.history[cleanV]
	out := make([]ObjectVersion, len(list))
	for i, rec := range list {
		out[i] = rec.meta
	}
	vd.mu.RUnlock()
	return out, nil
}

// GetVersion retrieves the exact bytes and metadata for a specific VersionID of vpath.
func (vd *VersionedDisk) GetVersion(ctx context.Context, vpath, versionID string) ([]byte, ObjectVersion, error) {
	cleanV, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return nil, ObjectVersion{}, err
	}
	vd.mu.RLock()
	list := vd.history[cleanV]
	for _, rec := range list {
		if rec.meta.VersionID == versionID {
			cp := make([]byte, len(rec.data))
			copy(cp, rec.data)
			meta := rec.meta
			vd.mu.RUnlock()
			return cp, meta, nil
		}
	}
	vd.mu.RUnlock()
	return nil, ObjectVersion{}, ErrVersionNotFound
}

// RestoreVersion promotes a historical VersionID back to the active version on disk.
func (vd *VersionedDisk) RestoreVersion(ctx context.Context, vpath, versionID string) (ObjectInfo, error) {
	data, _, err := vd.GetVersion(ctx, vpath, versionID)
	if err != nil {
		return ObjectInfo{}, err
	}
	return vd.Put(ctx, vpath, data)
}

// PruneVersions trims the revision history of vpath to retain only the most recent keep versions.
func (vd *VersionedDisk) PruneVersions(ctx context.Context, vpath string, keep int) (int, error) {
	cleanV, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return 0, err
	}
	if keep < 0 {
		keep = 0
	}
	vd.mu.Lock()
	defer vd.mu.Unlock()
	list := vd.history[cleanV]
	if len(list) <= keep {
		return 0, nil
	}
	pruned := len(list) - keep
	vd.history[cleanV] = append([]versionRecord(nil), list[pruned:]...)
	return pruned, nil
}

func (vd *VersionedDisk) Get(ctx context.Context, vpath string) ([]byte, error) {
	return vd.inner.Get(ctx, vpath)
}
func (vd *VersionedDisk) GetStream(ctx context.Context, vpath string) (io.ReadCloser, ObjectInfo, error) {
	return vd.inner.GetStream(ctx, vpath)
}
func (vd *VersionedDisk) Exists(ctx context.Context, vpath string) bool {
	return vd.inner.Exists(ctx, vpath)
}
func (vd *VersionedDisk) Missing(ctx context.Context, vpath string) bool {
	return vd.inner.Missing(ctx, vpath)
}
func (vd *VersionedDisk) Stat(ctx context.Context, vpath string) (ObjectInfo, error) {
	return vd.inner.Stat(ctx, vpath)
}
func (vd *VersionedDisk) Copy(ctx context.Context, src, dst string) (ObjectInfo, error) {
	b, err := vd.inner.Get(ctx, src)
	if err != nil {
		return ObjectInfo{}, err
	}
	return vd.Put(ctx, dst, b)
}
func (vd *VersionedDisk) Move(ctx context.Context, src, dst string) (ObjectInfo, error) {
	info, err := vd.Copy(ctx, src, dst)
	if err != nil {
		return ObjectInfo{}, err
	}
	_ = vd.Delete(ctx, src)
	return info, nil
}
func (vd *VersionedDisk) Delete(ctx context.Context, vpath string) error {
	cleanV, err := NormalizeVirtualPath(vpath)
	if err == nil {
		vd.mu.Lock()
		list := vd.history[cleanV]
		for i := range list {
			list[i].meta.IsLatest = false
		}
		vd.mu.Unlock()
	}
	return vd.inner.Delete(ctx, vpath)
}
func (vd *VersionedDisk) MakeDirectory(ctx context.Context, dirPath string) error {
	return vd.inner.MakeDirectory(ctx, dirPath)
}
func (vd *VersionedDisk) DeleteDirectory(ctx context.Context, dirPath string) error {
	return vd.inner.DeleteDirectory(ctx, dirPath)
}
func (vd *VersionedDisk) ListContents(ctx context.Context, prefix string, recursive bool) ([]ObjectInfo, error) {
	return vd.inner.ListContents(ctx, prefix, recursive)
}
func (vd *VersionedDisk) Checksum(ctx context.Context, vpath string) (string, error) {
	return vd.inner.Checksum(ctx, vpath)
}
func (vd *VersionedDisk) Size(ctx context.Context, vpath string) (int64, error) {
	return vd.inner.Size(ctx, vpath)
}
func (vd *VersionedDisk) LastModified(ctx context.Context, vpath string) (time.Time, error) {
	return vd.inner.LastModified(ctx, vpath)
}
func (vd *VersionedDisk) GetVisibility(ctx context.Context, vpath string) (Visibility, error) {
	return vd.inner.GetVisibility(ctx, vpath)
}
func (vd *VersionedDisk) SetVisibility(ctx context.Context, vpath string, vis Visibility) error {
	return vd.inner.SetVisibility(ctx, vpath, vis)
}
func (vd *VersionedDisk) FS() fs.FS { return &diskFSAdapter{disk: vd} }

// ============================================================================
// Lifecycle, Retention & Abandoned Multipart Cleanup
// ============================================================================

// LifecyclePolicy defines automated expiration and capacity-trimming rules for a Disk.
type LifecyclePolicy struct {
	Prefix        string
	MaxAge        time.Duration
	MaxTotalBytes int64
	Now           func() time.Time
	DryRun        bool
}

// LifecycleReport summarizes objects expired or trimmed by ApplyLifecyclePolicy.
type LifecycleReport struct {
	DeletedPaths   []string `json:"deleted_paths"`
	ReclaimedBytes int64    `json:"reclaimed_bytes"`
}

// ApplyLifecyclePolicy evaluates policy against disk, expiring objects older than MaxAge
// and optionally evicting oldest objects first until total usage is within MaxTotalBytes.
func ApplyLifecyclePolicy(ctx context.Context, disk Disk, policy LifecyclePolicy) (LifecycleReport, error) {
	items, err := disk.ListContents(ctx, policy.Prefix, true)
	if err != nil {
		return LifecycleReport{}, err
	}
	nowFn := policy.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	now := nowFn().UTC()

	var report LifecycleReport
	var remaining []ObjectInfo

	if policy.MaxAge > 0 {
		cutoff := now.Add(-policy.MaxAge)
		for _, it := range items {
			if !it.ModTime.IsZero() && it.ModTime.Before(cutoff) {
				if !policy.DryRun {
					if err := disk.Delete(ctx, it.Path); err != nil {
						return report, err
					}
				}
				report.DeletedPaths = append(report.DeletedPaths, it.Path)
				report.ReclaimedBytes += it.Size
			} else {
				remaining = append(remaining, it)
			}
		}
	} else {
		remaining = items
	}

	if policy.MaxTotalBytes > 0 {
		var totalBytes int64
		for _, it := range remaining {
			totalBytes += it.Size
		}
		if totalBytes > policy.MaxTotalBytes {
			// Evict oldest objects first
			sort.Slice(remaining, func(i, j int) bool {
				if remaining[i].ModTime.Equal(remaining[j].ModTime) {
					return remaining[i].Path < remaining[j].Path
				}
				return remaining[i].ModTime.Before(remaining[j].ModTime)
			})
			for _, it := range remaining {
				if totalBytes <= policy.MaxTotalBytes {
					break
				}
				if !policy.DryRun {
					if err := disk.Delete(ctx, it.Path); err != nil {
						return report, err
					}
				}
				totalBytes -= it.Size
				report.DeletedPaths = append(report.DeletedPaths, it.Path)
				report.ReclaimedBytes += it.Size
			}
		}
	}
	return report, nil
}

// CleanupAbandonedMultipart aborts and cleans up in-progress multipart uploads older than maxAge.
func (s *Storage) CleanupAbandonedMultipart(maxAge time.Duration) (int, error) {
	cutoff := time.Now().UTC().Add(-maxAge)
	s.mu.Lock()
	var stale []*multipartState
	for id, st := range s.multiparts {
		if maxAge <= 0 || !st.session.CreatedAt.After(cutoff) {
			stale = append(stale, st)
			delete(s.multiparts, id)
		}
	}
	s.mu.Unlock()
	for _, st := range stale {
		for _, part := range st.parts {
			if part.tempPath != "" {
				_ = os.Remove(part.tempPath)
			}
		}
	}
	return len(stale), nil
}

// ============================================================================
// Progress Streaming, Observability Decorator & Health Diagnostics
// ============================================================================

// TransferProgress reports real-time progress for streaming uploads or downloads.
type TransferProgress struct {
	BytesTransferred int64
	TotalBytes       int64
	Percent          float64
	Elapsed          time.Duration
}

type progressReader struct {
	r       io.Reader
	total   int64
	read    int64
	started time.Time
	fn      func(TransferProgress)
}

// NewProgressReader wraps r and invokes fn after each chunk read with transfer progress metrics.
func NewProgressReader(r io.Reader, totalBytes int64, fn func(TransferProgress)) io.Reader {
	if fn == nil {
		return r
	}
	return &progressReader{
		r:       r,
		total:   totalBytes,
		started: time.Now(),
		fn:      fn,
	}
}

func (pr *progressReader) Read(p []byte) (int, error) {
	n, err := pr.r.Read(p)
	if n > 0 {
		pr.read += int64(n)
		var pct float64
		if pr.total > 0 {
			pct = float64(pr.read) * 100.0 / float64(pr.total)
			if pct > 100.0 {
				pct = 100.0
			}
		}
		pr.fn(TransferProgress{
			BytesTransferred: pr.read,
			TotalBytes:       pr.total,
			Percent:          pct,
			Elapsed:          time.Since(pr.started),
		})
	}
	return n, err
}

// OperationEvent represents a structured diagnostic telemetry event emitted by ObservedDisk.
type OperationEvent struct {
	DiskName  string        `json:"disk_name"`
	Operation string        `json:"operation"`
	Path      string        `json:"path"`
	Bytes     int64         `json:"bytes"`
	Duration  time.Duration `json:"duration"`
	Err       error         `json:"-"`
	Timestamp time.Time     `json:"timestamp"`
}

// ObserverFunc is a callback invoked after each storage operation on an ObservedDisk.
type ObserverFunc func(event OperationEvent)

// DiskMetricsSnapshot holds atomic counters for an ObservedDisk.
type DiskMetricsSnapshot struct {
	TotalOps     uint64        `json:"total_ops"`
	FailedOps    uint64        `json:"failed_ops"`
	BytesWritten uint64        `json:"bytes_written"`
	BytesRead    uint64        `json:"bytes_read"`
	TotalLatency time.Duration `json:"total_latency"`
}

// ObservedDisk wraps any Disk and emits structured OperationEvent telemetry and atomic metrics.
type ObservedDisk struct {
	inner        Disk
	diskName     string
	observer     ObserverFunc
	totalOps     atomic.Uint64
	failedOps    atomic.Uint64
	bytesWritten atomic.Uint64
	bytesRead    atomic.Uint64
	totalNanos   atomic.Int64
}

// NewObservedDisk wraps inner with telemetry emission and atomic operation counters.
func NewObservedDisk(inner Disk, diskName string, observer ObserverFunc) (*ObservedDisk, error) {
	if inner == nil {
		return nil, errors.New("storage: ObservedDisk requires non-nil inner Disk")
	}
	if strings.TrimSpace(diskName) == "" {
		diskName = "default"
	}
	return &ObservedDisk{
		inner:    inner,
		diskName: diskName,
		observer: observer,
	}, nil
}

func (od *ObservedDisk) record(op, vpath string, n int64, isWrite, isRead bool, started time.Time, err error) {
	dur := time.Since(started)
	od.totalOps.Add(1)
	od.totalNanos.Add(int64(dur))
	if err != nil {
		od.failedOps.Add(1)
	} else {
		if isWrite && n > 0 {
			od.bytesWritten.Add(uint64(n))
		}
		if isRead && n > 0 {
			od.bytesRead.Add(uint64(n))
		}
	}
	if od.observer != nil {
		od.observer(OperationEvent{
			DiskName:  od.diskName,
			Operation: op,
			Path:      vpath,
			Bytes:     n,
			Duration:  dur,
			Err:       err,
			Timestamp: started.UTC(),
		})
	}
}

// MetricsSnapshot returns a point-in-time snapshot of operation counters for this disk.
func (od *ObservedDisk) MetricsSnapshot() DiskMetricsSnapshot {
	return DiskMetricsSnapshot{
		TotalOps:     od.totalOps.Load(),
		FailedOps:    od.failedOps.Load(),
		BytesWritten: od.bytesWritten.Load(),
		BytesRead:    od.bytesRead.Load(),
		TotalLatency: time.Duration(od.totalNanos.Load()),
	}
}

func (od *ObservedDisk) Put(ctx context.Context, vpath string, data []byte) (ObjectInfo, error) {
	st := time.Now()
	info, err := od.inner.Put(ctx, vpath, data)
	od.record("put", vpath, int64(len(data)), true, false, st, err)
	return info, err
}

func (od *ObservedDisk) PutStream(ctx context.Context, vpath string, r io.Reader) (ObjectInfo, error) {
	st := time.Now()
	info, err := od.inner.PutStream(ctx, vpath, r)
	od.record("put_stream", vpath, info.Size, true, false, st, err)
	return info, err
}

func (od *ObservedDisk) Get(ctx context.Context, vpath string) ([]byte, error) {
	st := time.Now()
	data, err := od.inner.Get(ctx, vpath)
	od.record("get", vpath, int64(len(data)), false, true, st, err)
	return data, err
}

func (od *ObservedDisk) GetStream(ctx context.Context, vpath string) (io.ReadCloser, ObjectInfo, error) {
	st := time.Now()
	rc, info, err := od.inner.GetStream(ctx, vpath)
	od.record("get_stream", vpath, info.Size, false, true, st, err)
	return rc, info, err
}

func (od *ObservedDisk) Exists(ctx context.Context, vpath string) bool {
	return od.inner.Exists(ctx, vpath)
}
func (od *ObservedDisk) Missing(ctx context.Context, vpath string) bool {
	return od.inner.Missing(ctx, vpath)
}
func (od *ObservedDisk) Stat(ctx context.Context, vpath string) (ObjectInfo, error) {
	st := time.Now()
	info, err := od.inner.Stat(ctx, vpath)
	od.record("stat", vpath, 0, false, false, st, err)
	return info, err
}
func (od *ObservedDisk) Copy(ctx context.Context, src, dst string) (ObjectInfo, error) {
	st := time.Now()
	info, err := od.inner.Copy(ctx, src, dst)
	od.record("copy", src+"->"+dst, info.Size, true, false, st, err)
	return info, err
}
func (od *ObservedDisk) Move(ctx context.Context, src, dst string) (ObjectInfo, error) {
	st := time.Now()
	info, err := od.inner.Move(ctx, src, dst)
	od.record("move", src+"->"+dst, info.Size, false, false, st, err)
	return info, err
}
func (od *ObservedDisk) Delete(ctx context.Context, vpath string) error {
	st := time.Now()
	err := od.inner.Delete(ctx, vpath)
	od.record("delete", vpath, 0, false, false, st, err)
	return err
}
func (od *ObservedDisk) MakeDirectory(ctx context.Context, dirPath string) error {
	return od.inner.MakeDirectory(ctx, dirPath)
}
func (od *ObservedDisk) DeleteDirectory(ctx context.Context, dirPath string) error {
	st := time.Now()
	err := od.inner.DeleteDirectory(ctx, dirPath)
	od.record("delete_directory", dirPath, 0, false, false, st, err)
	return err
}
func (od *ObservedDisk) ListContents(ctx context.Context, prefix string, recursive bool) ([]ObjectInfo, error) {
	st := time.Now()
	items, err := od.inner.ListContents(ctx, prefix, recursive)
	od.record("list_contents", prefix, 0, false, false, st, err)
	return items, err
}
func (od *ObservedDisk) Checksum(ctx context.Context, vpath string) (string, error) {
	return od.inner.Checksum(ctx, vpath)
}
func (od *ObservedDisk) Size(ctx context.Context, vpath string) (int64, error) {
	return od.inner.Size(ctx, vpath)
}
func (od *ObservedDisk) LastModified(ctx context.Context, vpath string) (time.Time, error) {
	return od.inner.LastModified(ctx, vpath)
}
func (od *ObservedDisk) GetVisibility(ctx context.Context, vpath string) (Visibility, error) {
	return od.inner.GetVisibility(ctx, vpath)
}
func (od *ObservedDisk) SetVisibility(ctx context.Context, vpath string, vis Visibility) error {
	return od.inner.SetVisibility(ctx, vpath, vis)
}
func (od *ObservedDisk) FS() fs.FS { return &diskFSAdapter{disk: od} }

// HealthStatus summarizes the result of a non-destructive Disk readiness probe.
type HealthStatus struct {
	Healthy bool          `json:"healthy"`
	Latency time.Duration `json:"latency"`
	Message string        `json:"message"`
}

// HealthCheck performs a non-destructive read/list probe against disk and reports its health status.
func HealthCheck(ctx context.Context, disk Disk) HealthStatus {
	if disk == nil {
		return HealthStatus{Healthy: false, Message: "disk is nil"}
	}
	st := time.Now()
	_, err := disk.ListContents(ctx, "", false)
	lat := time.Since(st)
	if err != nil {
		return HealthStatus{
			Healthy: false,
			Latency: lat,
			Message: err.Error(),
		}
	}
	return HealthStatus{
		Healthy: true,
		Latency: lat,
		Message: "ok",
	}
}
