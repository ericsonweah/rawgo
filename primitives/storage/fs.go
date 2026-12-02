package storage

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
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
	"time"
)

// Visibility controls whether a stored object is private or publicly readable.
type Visibility string

const (
	VisibilityPrivate Visibility = "private"
	VisibilityPublic  Visibility = "public"
)

var (
	// ErrDiskNotFound indicates a named disk is not registered in MountManager.
	ErrDiskNotFound = errors.New("storage: disk not found")
	// ErrInvalidRange indicates an HTTP Range header is syntactically invalid or out of bounds (RFC 9110 416).
	ErrInvalidRange = errors.New("storage: requested byte range not satisfiable")
	// ErrMultipartNotFound indicates a chunked multipart upload session ID does not exist.
	ErrMultipartNotFound = errors.New("storage: multipart upload session not found")
)

// ObjectInfo describes a file or directory entry inside a virtual Disk.
type ObjectInfo struct {
	Path        string     `json:"path"`
	Name        string     `json:"name"`
	Size        int64      `json:"size"`
	IsDir       bool       `json:"is_dir"`
	ContentType string     `json:"content_type,omitempty"`
	SHA256      string     `json:"sha256,omitempty"`
	Visibility  Visibility `json:"visibility,omitempty"`
	ModTime     time.Time  `json:"mod_time"`
}

// Disk is the unified RawGo virtual filesystem (`rawgo-fs`) contract implemented by
// LocalDisk, MemoryDisk, CASDisk, EncryptedDisk, CompressedDisk, and S3Disk.
type Disk interface {
	Put(ctx context.Context, vpath string, data []byte) (ObjectInfo, error)
	PutStream(ctx context.Context, vpath string, r io.Reader) (ObjectInfo, error)
	Get(ctx context.Context, vpath string) ([]byte, error)
	GetStream(ctx context.Context, vpath string) (io.ReadCloser, ObjectInfo, error)
	Exists(ctx context.Context, vpath string) bool
	Missing(ctx context.Context, vpath string) bool
	Stat(ctx context.Context, vpath string) (ObjectInfo, error)
	Copy(ctx context.Context, src, dst string) (ObjectInfo, error)
	Move(ctx context.Context, src, dst string) (ObjectInfo, error)
	Delete(ctx context.Context, vpath string) error
	MakeDirectory(ctx context.Context, dirPath string) error
	DeleteDirectory(ctx context.Context, dirPath string) error
	ListContents(ctx context.Context, prefix string, recursive bool) ([]ObjectInfo, error)
	Checksum(ctx context.Context, vpath string) (string, error)
	Size(ctx context.Context, vpath string) (int64, error)
	LastModified(ctx context.Context, vpath string) (time.Time, error)
	GetVisibility(ctx context.Context, vpath string) (Visibility, error)
	SetVisibility(ctx context.Context, vpath string, vis Visibility) error
	FS() fs.FS
}

// NormalizeVirtualPath validates and normalizes a forward-slash hierarchical virtual path
// (e.g., "reports/2026/11/summary.pdf") and rejects traversal attempts, backslashes,
// null bytes, control characters, or hidden dot-segments.
func NormalizeVirtualPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.Contains(trimmed, "..") || strings.ContainsRune(trimmed, '\x00') || strings.ContainsRune(trimmed, '\\') {
		return "", ErrPathTraversal
	}
	for _, r := range trimmed {
		if r < 32 || r == 127 {
			return "", ErrPathTraversal
		}
	}
	if strings.HasPrefix(trimmed, "/") || strings.HasSuffix(trimmed, "/") {
		return "", ErrPathTraversal
	}
	segments := strings.Split(trimmed, "/")
	for _, seg := range segments {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
			return "", ErrPathTraversal
		}
	}
	cleaned := path.Clean(trimmed)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || cleaned != trimmed {
		return "", ErrPathTraversal
	}
	return cleaned, nil
}

func normalizeVirtualPrefix(raw string) (string, error) {
	trimmed := strings.Trim(strings.TrimSpace(raw), "/")
	if trimmed == "" || trimmed == "." {
		return "", nil
	}
	return NormalizeVirtualPath(trimmed)
}

func detectMIMEFromBytesAndName(data []byte, vpath string) string {
	ext := strings.ToLower(path.Ext(vpath))
	switch ext {
	case ".txt", ".log":
		return "text/plain"
	case ".html", ".htm":
		return "text/html"
	case ".json":
		return "application/json"
	case ".csv":
		return "text/csv"
	case ".md":
		return "text/markdown"
	case ".css":
		return "text/css"
	case ".js", ".mjs":
		return "text/javascript"
	case ".svg":
		return "image/svg+xml"
	case ".pdf":
		return "application/pdf"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	}
	if len(data) == 0 {
		return "application/octet-stream"
	}
	sample := data
	if len(sample) > 512 {
		sample = sample[:512]
	}
	return normalizeMIME(http.DetectContentType(sample))
}

// ============================================================================
// Pillar 1: MountManager, LocalDisk, MemoryDisk & io/fs.FS Compatibility
// ============================================================================

// MountManager manages named virtual filesystem disks (`local`, `public`, `memory`, `s3`, etc.).
type MountManager struct {
	mu          sync.RWMutex
	defaultDisk string
	disks       map[string]Disk
}

// NewMountManager creates a MountManager with defaultDisk as the default disk name.
func NewMountManager(defaultDisk string) *MountManager {
	if strings.TrimSpace(defaultDisk) == "" {
		defaultDisk = "local"
	}
	return &MountManager{
		defaultDisk: defaultDisk,
		disks:       make(map[string]Disk),
	}
}

// Mount registers a Disk under name.
func (mm *MountManager) Mount(name string, disk Disk) {
	name = strings.TrimSpace(name)
	if name == "" || disk == nil {
		return
	}
	mm.mu.Lock()
	mm.disks[name] = disk
	mm.mu.Unlock()
}

// Disk returns the named Disk (or the default disk if name is omitted).
func (mm *MountManager) Disk(name ...string) (Disk, error) {
	target := mm.defaultDisk
	if len(name) > 0 && strings.TrimSpace(name[0]) != "" {
		target = strings.TrimSpace(name[0])
	}
	mm.mu.RLock()
	d, ok := mm.disks[target]
	mm.mu.RUnlock()
	if !ok || d == nil {
		return nil, fmt.Errorf("%w: %s", ErrDiskNotFound, target)
	}
	return d, nil
}

// CopyAcross streams a file from srcDisk:srcPath to dstDisk:dstPath.
func (mm *MountManager) CopyAcross(ctx context.Context, srcDisk, srcPath, dstDisk, dstPath string) (ObjectInfo, error) {
	sd, err := mm.Disk(srcDisk)
	if err != nil {
		return ObjectInfo{}, err
	}
	dd, err := mm.Disk(dstDisk)
	if err != nil {
		return ObjectInfo{}, err
	}
	rc, _, err := sd.GetStream(ctx, srcPath)
	if err != nil {
		return ObjectInfo{}, err
	}
	defer rc.Close()
	return dd.PutStream(ctx, dstPath, rc)
}

// MoveAcross copies a file from srcDisk:srcPath to dstDisk:dstPath and deletes the source.
func (mm *MountManager) MoveAcross(ctx context.Context, srcDisk, srcPath, dstDisk, dstPath string) (ObjectInfo, error) {
	info, err := mm.CopyAcross(ctx, srcDisk, srcPath, dstDisk, dstPath)
	if err != nil {
		return ObjectInfo{}, err
	}
	sd, err := mm.Disk(srcDisk)
	if err == nil {
		_ = sd.Delete(ctx, srcPath)
	}
	return info, nil
}

// SymlinkPolicy controls how LocalDisk handles symbolic links encountered inside its root directory.
type SymlinkPolicy int

const (
	// SymlinkDeny rejects any symbolic link encountered along a resolved path (default).
	SymlinkDeny SymlinkPolicy = iota
	// SymlinkAllowContained permits symbolic links only if their fully resolved target remains inside rootDir.
	SymlinkAllowContained
)

// ErrSymlinkEscape is returned when a symbolic link is denied by SymlinkPolicy or resolves outside LocalDisk.rootDir.
var ErrSymlinkEscape = fmt.Errorf("%w: symbolic link rejected by LocalDisk policy", ErrPathTraversal)

// LocalDisk implements Disk over a root-contained local filesystem directory.
type LocalDisk struct {
	mu            sync.RWMutex
	rootDir       string
	realRootDir   string
	symlinkPolicy SymlinkPolicy
	vis           map[string]Visibility
	sums          map[string]string
}

// NewLocalDisk initializes a hierarchical LocalDisk rooted at rootDir.
func NewLocalDisk(rootDir string) (*LocalDisk, error) {
	if strings.TrimSpace(rootDir) == "" {
		return nil, errors.New("storage: LocalDisk rootDir is required")
	}
	absRoot, err := filepath.Abs(filepath.Clean(rootDir))
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(absRoot, 0o700); err != nil {
		return nil, err
	}
	realRoot := absRoot
	if eval, evalErr := filepath.EvalSymlinks(absRoot); evalErr == nil {
		realRoot = eval
	}
	return &LocalDisk{
		rootDir:       absRoot,
		realRootDir:   realRoot,
		symlinkPolicy: SymlinkDeny,
		vis:           make(map[string]Visibility),
		sums:          make(map[string]string),
	}, nil
}

// SetSymlinkPolicy configures how LocalDisk treats symbolic links inside rootDir.
func (ld *LocalDisk) SetSymlinkPolicy(policy SymlinkPolicy) {
	ld.mu.Lock()
	ld.symlinkPolicy = policy
	ld.mu.Unlock()
}

// RootDir returns the canonical root directory path of the LocalDisk.
func (ld *LocalDisk) RootDir() string {
	return ld.rootDir
}

func (ld *LocalDisk) resolveOSPath(vpath string) (string, string, error) {
	cleanV, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return "", "", err
	}
	osPath := filepath.Join(ld.rootDir, filepath.FromSlash(cleanV))
	rel, err := filepath.Rel(ld.rootDir, osPath)
	if err != nil || strings.HasPrefix(rel, "..") || rel == "." {
		return "", "", ErrPathTraversal
	}
	ld.mu.RLock()
	policy := ld.symlinkPolicy
	ld.mu.RUnlock()
	if err := ld.verifySymlinkSafety(cleanV, policy); err != nil {
		return "", "", err
	}
	return cleanV, osPath, nil
}

func (ld *LocalDisk) verifySymlinkSafety(cleanV string, policy SymlinkPolicy) error {
	parts := strings.Split(cleanV, "/")
	cur := ld.rootDir
	for _, seg := range parts {
		cur = filepath.Join(cur, seg)
		fi, err := os.Lstat(cur)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				break
			}
			return err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			if policy == SymlinkDeny {
				return ErrSymlinkEscape
			}
			resolved, evalErr := filepath.EvalSymlinks(cur)
			if evalErr != nil {
				return ErrSymlinkEscape
			}
			rel, relErr := filepath.Rel(ld.realRootDir, resolved)
			if relErr != nil || strings.HasPrefix(rel, "..") || rel == "." && resolved != ld.realRootDir {
				return ErrSymlinkEscape
			}
		}
	}
	return nil
}

// Put writes data atomically to vpath on disk.
func (ld *LocalDisk) Put(ctx context.Context, vpath string, data []byte) (ObjectInfo, error) {
	return ld.PutStream(ctx, vpath, bytes.NewReader(data))
}

// PutStream streams r to a temporary file and atomically renames it to vpath.
func (ld *LocalDisk) PutStream(ctx context.Context, vpath string, r io.Reader) (ObjectInfo, error) {
	if err := ctx.Err(); err != nil {
		return ObjectInfo{}, err
	}
	cleanV, osPath, err := ld.resolveOSPath(vpath)
	if err != nil {
		return ObjectInfo{}, err
	}
	parentDir := filepath.Dir(osPath)
	if err := os.MkdirAll(parentDir, 0o700); err != nil {
		return ObjectInfo{}, err
	}

	var rnd [8]byte
	_, _ = rand.Read(rnd[:])
	tmpPath := osPath + ".tmp." + hex.EncodeToString(rnd[:])
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return ObjectInfo{}, err
	}

	hasher := sha256.New()
	var head [512]byte
	headN := 0
	bufPtr := acquireIOBuffer()
	buf := bufPtr[:]
	defer releaseIOBuffer(bufPtr)
	var total int64

	for {
		if err := ctx.Err(); err != nil {
			_ = f.Close()
			_ = os.Remove(tmpPath)
			return ObjectInfo{}, err
		}
		n, rerr := r.Read(buf)
		if n > 0 {
			if headN < len(head) {
				copied := copy(head[headN:], buf[:n])
				headN += copied
			}
			if _, werr := f.Write(buf[:n]); werr != nil {
				_ = f.Close()
				_ = os.Remove(tmpPath)
				return ObjectInfo{}, werr
			}
			_, _ = hasher.Write(buf[:n])
			total += int64(n)
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			_ = f.Close()
			_ = os.Remove(tmpPath)
			return ObjectInfo{}, rerr
		}
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return ObjectInfo{}, err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return ObjectInfo{}, err
	}
	if err := os.Rename(tmpPath, osPath); err != nil {
		_ = os.Remove(tmpPath)
		return ObjectInfo{}, err
	}

	now := time.Now().UTC()
	sumHex := hex.EncodeToString(hasher.Sum(nil))
	ct := detectMIMEFromBytesAndName(head[:headN], cleanV)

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
		Size:        total,
		IsDir:       false,
		ContentType: ct,
		SHA256:      sumHex,
		Visibility:  vis,
		ModTime:     now,
	}, nil
}

// Get reads the full contents of vpath.
func (ld *LocalDisk) Get(ctx context.Context, vpath string) ([]byte, error) {
	rc, _, err := ld.GetStream(ctx, vpath)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}

// GetStream opens vpath for reading and returns its ObjectInfo.
func (ld *LocalDisk) GetStream(ctx context.Context, vpath string) (io.ReadCloser, ObjectInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, ObjectInfo{}, err
	}
	cleanV, osPath, err := ld.resolveOSPath(vpath)
	if err != nil {
		return nil, ObjectInfo{}, err
	}
	f, err := os.Open(osPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ObjectInfo{}, ErrFileNotFound
		}
		return nil, ObjectInfo{}, err
	}
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		_ = f.Close()
		return nil, ObjectInfo{}, ErrFileNotFound
	}
	ld.mu.RLock()
	vis := ld.vis[cleanV]
	sumHex := ld.sums[cleanV]
	ld.mu.RUnlock()
	if vis == "" {
		if st.Mode().Perm()&0o004 != 0 {
			vis = VisibilityPublic
		} else {
			vis = VisibilityPrivate
		}
	}
	info := ObjectInfo{
		Path:        cleanV,
		Name:        path.Base(cleanV),
		Size:        st.Size(),
		IsDir:       false,
		ContentType: detectMIMEFromBytesAndName(nil, cleanV),
		SHA256:      sumHex,
		Visibility:  vis,
		ModTime:     st.ModTime().UTC(),
	}
	return f, info, nil
}

// Exists reports whether vpath exists on the disk.
func (ld *LocalDisk) Exists(ctx context.Context, vpath string) bool {
	_, err := ld.Stat(ctx, vpath)
	return err == nil
}

// Missing reports whether vpath does not exist on the disk.
func (ld *LocalDisk) Missing(ctx context.Context, vpath string) bool {
	return !ld.Exists(ctx, vpath)
}

// Stat returns metadata for vpath.
func (ld *LocalDisk) Stat(ctx context.Context, vpath string) (ObjectInfo, error) {
	cleanV, osPath, err := ld.resolveOSPath(vpath)
	if err != nil {
		return ObjectInfo{}, err
	}
	st, err := os.Stat(osPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ObjectInfo{}, ErrFileNotFound
		}
		return ObjectInfo{}, err
	}
	ld.mu.RLock()
	vis := ld.vis[cleanV]
	sumHex := ld.sums[cleanV]
	ld.mu.RUnlock()
	if vis == "" {
		vis = VisibilityPrivate
	}
	return ObjectInfo{
		Path:        cleanV,
		Name:        path.Base(cleanV),
		Size:        st.Size(),
		IsDir:       st.IsDir(),
		ContentType: detectMIMEFromBytesAndName(nil, cleanV),
		SHA256:      sumHex,
		Visibility:  vis,
		ModTime:     st.ModTime().UTC(),
	}, nil
}

// Copy copies src to dst within the LocalDisk.
func (ld *LocalDisk) Copy(ctx context.Context, src, dst string) (ObjectInfo, error) {
	rc, _, err := ld.GetStream(ctx, src)
	if err != nil {
		return ObjectInfo{}, err
	}
	defer rc.Close()
	return ld.PutStream(ctx, dst, rc)
}

// Move moves/renames src to dst within the LocalDisk using an atomic os.Rename when possible,
// falling back to streaming Copy + Delete only if rename across boundaries fails.
func (ld *LocalDisk) Move(ctx context.Context, src, dst string) (ObjectInfo, error) {
	if err := ctx.Err(); err != nil {
		return ObjectInfo{}, err
	}
	cleanSrc, srcOS, err := ld.resolveOSPath(src)
	if err != nil {
		return ObjectInfo{}, err
	}
	cleanDst, dstOS, err := ld.resolveOSPath(dst)
	if err != nil {
		return ObjectInfo{}, err
	}
	srcInfo, err := ld.Stat(ctx, cleanSrc)
	if err != nil {
		return ObjectInfo{}, err
	}
	if cleanSrc == cleanDst {
		return srcInfo, nil
	}
	if err := os.MkdirAll(filepath.Dir(dstOS), 0o700); err != nil {
		return ObjectInfo{}, err
	}
	if err := os.Rename(srcOS, dstOS); err == nil {
		ld.mu.Lock()
		vis := ld.vis[cleanSrc]
		if vis == "" {
			vis = VisibilityPrivate
		}
		sum := ld.sums[cleanSrc]
		delete(ld.vis, cleanSrc)
		delete(ld.sums, cleanSrc)
		ld.vis[cleanDst] = vis
		if sum != "" {
			ld.sums[cleanDst] = sum
		}
		ld.mu.Unlock()
		return ObjectInfo{
			Path:        cleanDst,
			Name:        path.Base(cleanDst),
			Size:        srcInfo.Size,
			IsDir:       false,
			ContentType: detectMIMEFromBytesAndName(nil, cleanDst),
			SHA256:      sum,
			Visibility:  vis,
			ModTime:     time.Now().UTC(),
		}, nil
	}
	info, err := ld.Copy(ctx, src, dst)
	if err != nil {
		return ObjectInfo{}, err
	}
	_ = ld.Delete(ctx, src)
	return info, nil
}

// Delete removes vpath from the LocalDisk.
func (ld *LocalDisk) Delete(ctx context.Context, vpath string) error {
	cleanV, osPath, err := ld.resolveOSPath(vpath)
	if err != nil {
		return err
	}
	ld.mu.Lock()
	delete(ld.vis, cleanV)
	delete(ld.sums, cleanV)
	ld.mu.Unlock()
	if err := os.Remove(osPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// MakeDirectory creates a directory hierarchy inside the LocalDisk.
func (ld *LocalDisk) MakeDirectory(ctx context.Context, dirPath string) error {
	_, osPath, err := ld.resolveOSPath(dirPath)
	if err != nil {
		return err
	}
	return os.MkdirAll(osPath, 0o700)
}

// DeleteDirectory recursively removes dirPath inside the LocalDisk.
func (ld *LocalDisk) DeleteDirectory(ctx context.Context, dirPath string) error {
	_, osPath, err := ld.resolveOSPath(dirPath)
	if err != nil {
		return err
	}
	return os.RemoveAll(osPath)
}

// ListContents lists files (and directories) under prefix.
func (ld *LocalDisk) ListContents(ctx context.Context, prefix string, recursive bool) ([]ObjectInfo, error) {
	cleanPrefix, err := normalizeVirtualPrefix(prefix)
	if err != nil {
		return nil, err
	}
	ld.mu.RLock()
	policy := ld.symlinkPolicy
	ld.mu.RUnlock()

	targetDir := ld.rootDir
	if cleanPrefix != "" {
		if err := ld.verifySymlinkSafety(cleanPrefix, policy); err != nil {
			return nil, err
		}
		targetDir = filepath.Join(ld.rootDir, filepath.FromSlash(cleanPrefix))
	}
	var out []ObjectInfo
	if !recursive {
		entries, err := os.ReadDir(targetDir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, nil
			}
			return nil, err
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") || strings.Contains(e.Name(), ".tmp.") {
				continue
			}
			vp := e.Name()
			if cleanPrefix != "" {
				vp = cleanPrefix + "/" + e.Name()
			}
			var st fs.FileInfo
			isDir := e.IsDir()
			if e.Type()&fs.ModeSymlink != 0 {
				if err := ld.verifySymlinkSafety(vp, policy); err != nil {
					continue
				}
				st, err = os.Stat(filepath.Join(targetDir, e.Name()))
				if err != nil {
					continue
				}
				isDir = st.IsDir()
			} else {
				st, err = e.Info()
				if err != nil {
					continue
				}
			}
			ld.mu.RLock()
			sumHex := ld.sums[vp]
			vis := ld.vis[vp]
			ld.mu.RUnlock()
			if vis == "" {
				vis = VisibilityPrivate
			}
			out = append(out, ObjectInfo{
				Path:        vp,
				Name:        e.Name(),
				Size:        st.Size(),
				IsDir:       isDir,
				ContentType: detectMIMEFromBytesAndName(nil, vp),
				SHA256:      sumHex,
				Visibility:  vis,
				ModTime:     st.ModTime().UTC(),
			})
		}
		return out, nil
	}

	err = filepath.WalkDir(targetDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, os.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		if p == targetDir {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") || strings.Contains(d.Name(), ".tmp.") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(ld.rootDir, p)
		if err != nil {
			return nil
		}
		vp := filepath.ToSlash(rel)
		var st fs.FileInfo
		if d.Type()&fs.ModeSymlink != 0 {
			if err := ld.verifySymlinkSafety(vp, policy); err != nil {
				return nil
			}
			st, err = os.Stat(p)
			if err != nil || st.IsDir() {
				return nil
			}
		} else {
			if d.IsDir() {
				return nil
			}
			st, err = d.Info()
			if err != nil {
				return nil
			}
		}
		ld.mu.RLock()
		sumHex := ld.sums[vp]
		vis := ld.vis[vp]
		ld.mu.RUnlock()
		if vis == "" {
			vis = VisibilityPrivate
		}
		out = append(out, ObjectInfo{
			Path:        vp,
			Name:        d.Name(),
			Size:        st.Size(),
			IsDir:       false,
			ContentType: detectMIMEFromBytesAndName(nil, vp),
			SHA256:      sumHex,
			Visibility:  vis,
			ModTime:     st.ModTime().UTC(),
		})
		return nil
	})
	return out, err
}

// Checksum computes the hex-encoded SHA-256 digest of vpath.
func (ld *LocalDisk) Checksum(ctx context.Context, vpath string) (string, error) {
	rc, _, err := ld.GetStream(ctx, vpath)
	if err != nil {
		return "", err
	}
	defer rc.Close()
	h := sha256.New()
	bufPtr := acquireIOBuffer()
	defer releaseIOBuffer(bufPtr)
	if _, err := io.CopyBuffer(h, rc, bufPtr[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Size returns the byte size of vpath.
func (ld *LocalDisk) Size(ctx context.Context, vpath string) (int64, error) {
	info, err := ld.Stat(ctx, vpath)
	if err != nil {
		return 0, err
	}
	return info.Size, nil
}

// LastModified returns the UTC modification time of vpath.
func (ld *LocalDisk) LastModified(ctx context.Context, vpath string) (time.Time, error) {
	info, err := ld.Stat(ctx, vpath)
	if err != nil {
		return time.Time{}, err
	}
	return info.ModTime, nil
}

// GetVisibility returns VisibilityPrivate or VisibilityPublic for vpath.
func (ld *LocalDisk) GetVisibility(ctx context.Context, vpath string) (Visibility, error) {
	info, err := ld.Stat(ctx, vpath)
	if err != nil {
		return "", err
	}
	return info.Visibility, nil
}

// SetVisibility updates the visibility and POSIX file mode (`0600` vs `0644`) of vpath.
func (ld *LocalDisk) SetVisibility(ctx context.Context, vpath string, vis Visibility) error {
	cleanV, osPath, err := ld.resolveOSPath(vpath)
	if err != nil {
		return err
	}
	mode := os.FileMode(0o600)
	if vis == VisibilityPublic {
		mode = 0o644
	}
	if err := os.Chmod(osPath, mode); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrFileNotFound
		}
		return err
	}
	ld.mu.Lock()
	ld.vis[cleanV] = vis
	ld.mu.Unlock()
	return nil
}

// FS returns a standard-library io/fs.FS rooted at the LocalDisk directory that strictly enforces SymlinkPolicy.
func (ld *LocalDisk) FS() fs.FS {
	return &localDiskFS{ld: ld}
}

type localDiskFS struct {
	ld *LocalDisk
}

func (f *localDiskFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	if name == "." {
		entries, err := f.ReadDir(".")
		if err != nil {
			return nil, err
		}
		return &diskFSDir{name: ".", entries: entries}, nil
	}
	_, osPath, err := f.ld.resolveOSPath(name)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	file, err := os.Open(osPath)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	st, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	if st.IsDir() {
		_ = file.Close()
		entries, derr := f.ReadDir(name)
		if derr != nil {
			return nil, derr
		}
		return &diskFSDir{name: path.Base(name), entries: entries}, nil
	}
	return file, nil
}

func (f *localDiskFS) Stat(name string) (fs.FileInfo, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrInvalid}
	}
	if name == "." {
		return os.Stat(f.ld.rootDir)
	}
	_, osPath, err := f.ld.resolveOSPath(name)
	if err != nil {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: err}
	}
	st, err := os.Stat(osPath)
	if err != nil {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: err}
	}
	return st, nil
}

func (f *localDiskFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrInvalid}
	}
	dirOS := f.ld.rootDir
	cleanPrefix := ""
	if name != "." {
		var err error
		cleanPrefix, dirOS, err = f.ld.resolveOSPath(name)
		if err != nil {
			return nil, &fs.PathError{Op: "readdir", Path: name, Err: err}
		}
	}
	f.ld.mu.RLock()
	policy := f.ld.symlinkPolicy
	f.ld.mu.RUnlock()

	rawEntries, err := os.ReadDir(dirOS)
	if err != nil {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: err}
	}
	out := make([]fs.DirEntry, 0, len(rawEntries))
	for _, e := range rawEntries {
		if strings.HasPrefix(e.Name(), ".") || strings.Contains(e.Name(), ".tmp.") {
			continue
		}
		vp := e.Name()
		if cleanPrefix != "" {
			vp = cleanPrefix + "/" + e.Name()
		}
		if e.Type()&fs.ModeSymlink != 0 {
			if err := f.ld.verifySymlinkSafety(vp, policy); err != nil {
				continue
			}
			st, serr := os.Stat(filepath.Join(dirOS, e.Name()))
			if serr != nil {
				continue
			}
			out = append(out, fs.FileInfoToDirEntry(st))
			continue
		}
		out = append(out, e)
	}
	return out, nil
}

type memoryObject struct {
	data        []byte
	contentType string
	sha256      string
	visibility  Visibility
	modTime     time.Time
}

// MemoryDisk is an in-memory hierarchical virtual Disk.
type MemoryDisk struct {
	mu    sync.RWMutex
	files map[string]memoryObject
	dirs  map[string]time.Time
}

// NewMemoryDisk creates an empty MemoryDisk.
func NewMemoryDisk() *MemoryDisk {
	return &MemoryDisk{
		files: make(map[string]memoryObject),
		dirs:  make(map[string]time.Time),
	}
}

func (md *MemoryDisk) ensureParentDirsLocked(vpath string, now time.Time) {
	dir := path.Dir(vpath)
	for dir != "." && dir != "/" && dir != "" {
		if _, exists := md.dirs[dir]; !exists {
			md.dirs[dir] = now
		}
		dir = path.Dir(dir)
	}
}

// Put stores data at vpath in memory.
func (md *MemoryDisk) Put(ctx context.Context, vpath string, data []byte) (ObjectInfo, error) {
	if err := ctx.Err(); err != nil {
		return ObjectInfo{}, err
	}
	cleanV, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return ObjectInfo{}, err
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	sum := sha256.Sum256(cp)
	sumHex := hex.EncodeToString(sum[:])
	now := time.Now().UTC()
	ct := detectMIMEFromBytesAndName(cp, cleanV)

	md.mu.Lock()
	md.ensureParentDirsLocked(cleanV, now)
	vis := VisibilityPrivate
	if prev, ok := md.files[cleanV]; ok && prev.visibility != "" {
		vis = prev.visibility
	}
	md.files[cleanV] = memoryObject{
		data:        cp,
		contentType: ct,
		sha256:      sumHex,
		visibility:  vis,
		modTime:     now,
	}
	md.mu.Unlock()

	return ObjectInfo{
		Path:        cleanV,
		Name:        path.Base(cleanV),
		Size:        int64(len(cp)),
		IsDir:       false,
		ContentType: ct,
		SHA256:      sumHex,
		Visibility:  vis,
		ModTime:     now,
	}, nil
}

// PutStream reads r into memory and stores it at vpath.
func (md *MemoryDisk) PutStream(ctx context.Context, vpath string, r io.Reader) (ObjectInfo, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return ObjectInfo{}, err
	}
	return md.Put(ctx, vpath, data)
}

// Get retrieves the bytes stored at vpath.
func (md *MemoryDisk) Get(ctx context.Context, vpath string) ([]byte, error) {
	cleanV, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return nil, err
	}
	md.mu.RLock()
	obj, ok := md.files[cleanV]
	md.mu.RUnlock()
	if !ok {
		return nil, ErrFileNotFound
	}
	out := make([]byte, len(obj.data))
	copy(out, obj.data)
	return out, nil
}

// GetStream returns a ReadCloser and ObjectInfo for vpath.
func (md *MemoryDisk) GetStream(ctx context.Context, vpath string) (io.ReadCloser, ObjectInfo, error) {
	cleanV, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return nil, ObjectInfo{}, err
	}
	md.mu.RLock()
	obj, ok := md.files[cleanV]
	md.mu.RUnlock()
	if !ok {
		return nil, ObjectInfo{}, ErrFileNotFound
	}
	cp := make([]byte, len(obj.data))
	copy(cp, obj.data)
	info := ObjectInfo{
		Path:        cleanV,
		Name:        path.Base(cleanV),
		Size:        int64(len(cp)),
		IsDir:       false,
		ContentType: obj.contentType,
		SHA256:      obj.sha256,
		Visibility:  obj.visibility,
		ModTime:     obj.modTime,
	}
	return &seekableBytesReadCloser{Reader: bytes.NewReader(cp)}, info, nil
}

// Exists reports whether vpath exists in the MemoryDisk.
func (md *MemoryDisk) Exists(ctx context.Context, vpath string) bool {
	_, err := md.Stat(ctx, vpath)
	return err == nil
}

// Missing reports whether vpath does not exist in the MemoryDisk.
func (md *MemoryDisk) Missing(ctx context.Context, vpath string) bool {
	return !md.Exists(ctx, vpath)
}

// Stat returns ObjectInfo for vpath.
func (md *MemoryDisk) Stat(ctx context.Context, vpath string) (ObjectInfo, error) {
	cleanV, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return ObjectInfo{}, err
	}
	md.mu.RLock()
	defer md.mu.RUnlock()
	if obj, ok := md.files[cleanV]; ok {
		return ObjectInfo{
			Path:        cleanV,
			Name:        path.Base(cleanV),
			Size:        int64(len(obj.data)),
			IsDir:       false,
			ContentType: obj.contentType,
			SHA256:      obj.sha256,
			Visibility:  obj.visibility,
			ModTime:     obj.modTime,
		}, nil
	}
	if modTime, ok := md.dirs[cleanV]; ok {
		return ObjectInfo{
			Path:    cleanV,
			Name:    path.Base(cleanV),
			IsDir:   true,
			ModTime: modTime,
		}, nil
	}
	return ObjectInfo{}, ErrFileNotFound
}

// Copy copies src to dst inside the MemoryDisk.
func (md *MemoryDisk) Copy(ctx context.Context, src, dst string) (ObjectInfo, error) {
	b, err := md.Get(ctx, src)
	if err != nil {
		return ObjectInfo{}, err
	}
	return md.Put(ctx, dst, b)
}

// Move moves src to dst inside the MemoryDisk.
func (md *MemoryDisk) Move(ctx context.Context, src, dst string) (ObjectInfo, error) {
	info, err := md.Copy(ctx, src, dst)
	if err != nil {
		return ObjectInfo{}, err
	}
	_ = md.Delete(ctx, src)
	return info, nil
}

// Delete removes vpath from the MemoryDisk.
func (md *MemoryDisk) Delete(ctx context.Context, vpath string) error {
	cleanV, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return err
	}
	md.mu.Lock()
	delete(md.files, cleanV)
	md.mu.Unlock()
	return nil
}

// MakeDirectory creates a virtual directory entry at dirPath.
func (md *MemoryDisk) MakeDirectory(ctx context.Context, dirPath string) error {
	cleanV, err := NormalizeVirtualPath(dirPath)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	md.mu.Lock()
	md.dirs[cleanV] = now
	md.ensureParentDirsLocked(cleanV, now)
	md.mu.Unlock()
	return nil
}

// DeleteDirectory removes dirPath and all files nested beneath it.
func (md *MemoryDisk) DeleteDirectory(ctx context.Context, dirPath string) error {
	cleanV, err := NormalizeVirtualPath(dirPath)
	if err != nil {
		return err
	}
	prefix := cleanV + "/"
	md.mu.Lock()
	delete(md.dirs, cleanV)
	for d := range md.dirs {
		if strings.HasPrefix(d, prefix) {
			delete(md.dirs, d)
		}
	}
	for k := range md.files {
		if strings.HasPrefix(k, prefix) {
			delete(md.files, k)
		}
	}
	md.mu.Unlock()
	return nil
}

// ListContents lists entries under prefix in the MemoryDisk.
func (md *MemoryDisk) ListContents(ctx context.Context, prefix string, recursive bool) ([]ObjectInfo, error) {
	cleanPrefix, err := normalizeVirtualPrefix(prefix)
	if err != nil {
		return nil, err
	}
	md.mu.RLock()
	defer md.mu.RUnlock()

	var out []ObjectInfo
	for k, obj := range md.files {
		if cleanPrefix != "" && !strings.HasPrefix(k, cleanPrefix+"/") {
			continue
		}
		if !recursive {
			rel := k
			if cleanPrefix != "" {
				rel = strings.TrimPrefix(k, cleanPrefix+"/")
			}
			if strings.Contains(rel, "/") {
				continue
			}
		}
		out = append(out, ObjectInfo{
			Path:        k,
			Name:        path.Base(k),
			Size:        int64(len(obj.data)),
			IsDir:       false,
			ContentType: obj.contentType,
			SHA256:      obj.sha256,
			Visibility:  obj.visibility,
			ModTime:     obj.modTime,
		})
	}
	slices.SortFunc(out, func(a, b ObjectInfo) int {
		return strings.Compare(a.Path, b.Path)
	})
	return out, nil
}

// Checksum returns the SHA-256 hex digest of vpath.
func (md *MemoryDisk) Checksum(ctx context.Context, vpath string) (string, error) {
	info, err := md.Stat(ctx, vpath)
	if err != nil {
		return "", err
	}
	return info.SHA256, nil
}

// Size returns the byte size of vpath.
func (md *MemoryDisk) Size(ctx context.Context, vpath string) (int64, error) {
	info, err := md.Stat(ctx, vpath)
	if err != nil {
		return 0, err
	}
	return info.Size, nil
}

// LastModified returns the modification time of vpath.
func (md *MemoryDisk) LastModified(ctx context.Context, vpath string) (time.Time, error) {
	info, err := md.Stat(ctx, vpath)
	if err != nil {
		return time.Time{}, err
	}
	return info.ModTime, nil
}

// GetVisibility returns the visibility of vpath.
func (md *MemoryDisk) GetVisibility(ctx context.Context, vpath string) (Visibility, error) {
	info, err := md.Stat(ctx, vpath)
	if err != nil {
		return "", err
	}
	return info.Visibility, nil
}

// SetVisibility sets the visibility of vpath.
func (md *MemoryDisk) SetVisibility(ctx context.Context, vpath string, vis Visibility) error {
	cleanV, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return err
	}
	md.mu.Lock()
	defer md.mu.Unlock()
	obj, ok := md.files[cleanV]
	if !ok {
		return ErrFileNotFound
	}
	obj.visibility = vis
	md.files[cleanV] = obj
	return nil
}

// FS returns an io/fs.FS adapter over the Disk.
func (md *MemoryDisk) FS() fs.FS {
	return &diskFSAdapter{disk: md}
}

type diskFSAdapter struct {
	disk Disk
}

func (a *diskFSAdapter) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	if name == "." {
		entries, err := a.ReadDir(".")
		if err != nil {
			return nil, err
		}
		return &diskFSDir{name: ".", entries: entries}, nil
	}
	rc, info, err := a.disk.GetStream(context.Background(), name)
	if err == nil {
		return &diskFSFile{rc: rc, info: info}, nil
	}
	entries, dirErr := a.ReadDir(name)
	if dirErr == nil && len(entries) > 0 {
		return &diskFSDir{name: path.Base(name), entries: entries}, nil
	}
	return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
}

func (a *diskFSAdapter) ReadDir(name string) ([]fs.DirEntry, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrInvalid}
	}
	prefix := ""
	if name != "." {
		prefix = name
	}
	all, err := a.disk.ListContents(context.Background(), prefix, true)
	if err != nil {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: err}
	}
	seenDirs := make(map[string]bool)
	var out []fs.DirEntry
	for _, item := range all {
		rel := item.Path
		if prefix != "" {
			rel = strings.TrimPrefix(item.Path, prefix+"/")
		}
		if slash := strings.IndexByte(rel, '/'); slash >= 0 {
			dirName := rel[:slash]
			if !seenDirs[dirName] {
				seenDirs[dirName] = true
				out = append(out, fs.FileInfoToDirEntry(diskFileInfo{
					info: ObjectInfo{
						Path:    dirName,
						Name:    dirName,
						IsDir:   true,
						ModTime: item.ModTime,
					},
				}))
			}
			continue
		}
		out = append(out, fs.FileInfoToDirEntry(diskFileInfo{info: item}))
	}
	slices.SortFunc(out, func(x, y fs.DirEntry) int {
		return strings.Compare(x.Name(), y.Name())
	})
	return out, nil
}

type diskFSDir struct {
	name    string
	entries []fs.DirEntry
	offset  int
}

func (d *diskFSDir) Stat() (fs.FileInfo, error) {
	return diskFileInfo{info: ObjectInfo{Name: d.name, IsDir: true, ModTime: time.Now().UTC()}}, nil
}

func (d *diskFSDir) Read([]byte) (int, error) {
	return 0, &fs.PathError{Op: "read", Path: d.name, Err: fs.ErrInvalid}
}

func (d *diskFSDir) Close() error { return nil }

func (d *diskFSDir) ReadDir(n int) ([]fs.DirEntry, error) {
	if d.offset >= len(d.entries) {
		if n <= 0 {
			return nil, nil
		}
		return nil, io.EOF
	}
	if n <= 0 || d.offset+n > len(d.entries) {
		rest := d.entries[d.offset:]
		d.offset = len(d.entries)
		return rest, nil
	}
	slice := d.entries[d.offset : d.offset+n]
	d.offset += n
	return slice, nil
}

type diskFSFile struct {
	rc   io.ReadCloser
	info ObjectInfo
}

func (f *diskFSFile) Stat() (fs.FileInfo, error) {
	return diskFileInfo{info: f.info}, nil
}

func (f *diskFSFile) Read(p []byte) (int, error) {
	return f.rc.Read(p)
}

func (f *diskFSFile) Close() error {
	return f.rc.Close()
}

type diskFileInfo struct {
	info ObjectInfo
}

func (fi diskFileInfo) Name() string      { return fi.info.Name }
func (fi diskFileInfo) Size() int64       { return fi.info.Size }
func (fi diskFileInfo) Mode() fs.FileMode {
	if fi.info.IsDir {
		return fs.ModeDir | 0o555
	}
	return 0o444
}
func (fi diskFileInfo) ModTime() time.Time { return fi.info.ModTime }
func (fi diskFileInfo) IsDir() bool        { return fi.info.IsDir }
func (fi diskFileInfo) Sys() any           { return nil }

// ============================================================================
// Pillar 2: Content-Addressable Storage (CASDisk), EncryptedDisk & CompressedDisk
// ============================================================================

// CASStats reports physical deduplication savings in a CASDisk.
type CASStats struct {
	LogicalFiles  int
	UniqueBlobs   int
	LogicalBytes  int64
	PhysicalBytes int64
	SavedBytes    int64
}

// CASDisk wraps an underlying Disk and deduplicates identical payloads by SHA-256 content address
// (`cas/<h0>/<sha256>.blob`) with reference counting.
type CASDisk struct {
	mu        sync.RWMutex
	backing   Disk
	logical   map[string]ObjectInfo
	refCounts map[string]int
	blobSizes map[string]int64
}

// NewCASDisk creates a Content-Addressable Storage disk backed by backing.
func NewCASDisk(backing Disk) *CASDisk {
	return &CASDisk{
		backing:   backing,
		logical:   make(map[string]ObjectInfo),
		refCounts: make(map[string]int),
		blobSizes: make(map[string]int64),
	}
}

func casBlobKey(sumHex string) string {
	if len(sumHex) < 4 {
		return "cas/00/" + sumHex + ".blob"
	}
	return "cas/" + sumHex[:2] + "/" + sumHex + ".blob"
}

// Put stores data in the CAS backing store (writing the physical blob only if not already present)
// and binds logical vpath to the content address.
func (cd *CASDisk) Put(ctx context.Context, vpath string, data []byte) (ObjectInfo, error) {
	cleanV, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return ObjectInfo{}, err
	}
	sum := sha256.Sum256(data)
	sumHex := hex.EncodeToString(sum[:])
	blobKey := casBlobKey(sumHex)
	now := time.Now().UTC()

	cd.mu.Lock()
	_, blobExists := cd.refCounts[sumHex]
	cd.mu.Unlock()

	if !blobExists {
		if _, err := cd.backing.Put(ctx, blobKey, data); err != nil {
			return ObjectInfo{}, err
		}
	}

	cd.mu.Lock()
	if prev, hadPrev := cd.logical[cleanV]; hadPrev && prev.SHA256 != "" {
		cd.decrementRefLocked(ctx, prev.SHA256)
	}
	cd.refCounts[sumHex]++
	cd.blobSizes[sumHex] = int64(len(data))
	info := ObjectInfo{
		Path:        cleanV,
		Name:        path.Base(cleanV),
		Size:        int64(len(data)),
		ContentType: detectMIMEFromBytesAndName(data, cleanV),
		SHA256:      sumHex,
		Visibility:  VisibilityPrivate,
		ModTime:     now,
	}
	cd.logical[cleanV] = info
	cd.mu.Unlock()
	return info, nil
}

func (cd *CASDisk) decrementRefLocked(ctx context.Context, sumHex string) {
	cnt := cd.refCounts[sumHex]
	if cnt <= 1 {
		delete(cd.refCounts, sumHex)
		delete(cd.blobSizes, sumHex)
		_ = cd.backing.Delete(ctx, casBlobKey(sumHex))
	} else {
		cd.refCounts[sumHex] = cnt - 1
	}
}

// PutStream reads r and stores it in the CASDisk.
func (cd *CASDisk) PutStream(ctx context.Context, vpath string, r io.Reader) (ObjectInfo, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return ObjectInfo{}, err
	}
	return cd.Put(ctx, vpath, data)
}

// Get reads the logical file at vpath from its content-addressed blob.
func (cd *CASDisk) Get(ctx context.Context, vpath string) ([]byte, error) {
	cleanV, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return nil, err
	}
	cd.mu.RLock()
	info, ok := cd.logical[cleanV]
	cd.mu.RUnlock()
	if !ok {
		return nil, ErrFileNotFound
	}
	return cd.backing.Get(ctx, casBlobKey(info.SHA256))
}

// GetStream opens a stream to the content-addressed blob for vpath.
func (cd *CASDisk) GetStream(ctx context.Context, vpath string) (io.ReadCloser, ObjectInfo, error) {
	cleanV, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return nil, ObjectInfo{}, err
	}
	cd.mu.RLock()
	info, ok := cd.logical[cleanV]
	cd.mu.RUnlock()
	if !ok {
		return nil, ObjectInfo{}, ErrFileNotFound
	}
	rc, _, err := cd.backing.GetStream(ctx, casBlobKey(info.SHA256))
	if err != nil {
		return nil, ObjectInfo{}, err
	}
	return rc, info, nil
}

// Exists reports whether vpath exists in the CASDisk.
func (cd *CASDisk) Exists(ctx context.Context, vpath string) bool {
	_, err := cd.Stat(ctx, vpath)
	return err == nil
}

// Missing reports whether vpath is absent from the CASDisk.
func (cd *CASDisk) Missing(ctx context.Context, vpath string) bool {
	return !cd.Exists(ctx, vpath)
}

// Stat returns ObjectInfo for vpath.
func (cd *CASDisk) Stat(ctx context.Context, vpath string) (ObjectInfo, error) {
	cleanV, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return ObjectInfo{}, err
	}
	cd.mu.RLock()
	info, ok := cd.logical[cleanV]
	cd.mu.RUnlock()
	if !ok {
		return ObjectInfo{}, ErrFileNotFound
	}
	return info, nil
}

// Copy creates a zero-copy O(1) reference-counted clone of src at dst without duplicating the physical blob!
func (cd *CASDisk) Copy(ctx context.Context, src, dst string) (ObjectInfo, error) {
	cleanSrc, err := NormalizeVirtualPath(src)
	if err != nil {
		return ObjectInfo{}, err
	}
	cleanDst, err := NormalizeVirtualPath(dst)
	if err != nil {
		return ObjectInfo{}, err
	}
	cd.mu.Lock()
	defer cd.mu.Unlock()
	srcInfo, ok := cd.logical[cleanSrc]
	if !ok {
		return ObjectInfo{}, ErrFileNotFound
	}
	if prev, hadPrev := cd.logical[cleanDst]; hadPrev && prev.SHA256 != "" {
		cd.decrementRefLocked(ctx, prev.SHA256)
	}
	cd.refCounts[srcInfo.SHA256]++
	dstInfo := srcInfo
	dstInfo.Path = cleanDst
	dstInfo.Name = path.Base(cleanDst)
	dstInfo.ModTime = time.Now().UTC()
	cd.logical[cleanDst] = dstInfo
	return dstInfo, nil
}

// Move moves src to dst in O(1) metadata time.
func (cd *CASDisk) Move(ctx context.Context, src, dst string) (ObjectInfo, error) {
	info, err := cd.Copy(ctx, src, dst)
	if err != nil {
		return ObjectInfo{}, err
	}
	_ = cd.Delete(ctx, src)
	return info, nil
}

// Delete removes logical vpath and deletes the underlying physical blob only if its reference count reaches 0.
func (cd *CASDisk) Delete(ctx context.Context, vpath string) error {
	cleanV, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return err
	}
	cd.mu.Lock()
	defer cd.mu.Unlock()
	info, ok := cd.logical[cleanV]
	if !ok {
		return nil
	}
	delete(cd.logical, cleanV)
	cd.decrementRefLocked(ctx, info.SHA256)
	return nil
}

func (cd *CASDisk) MakeDirectory(ctx context.Context, dirPath string) error { return nil }

func (cd *CASDisk) DeleteDirectory(ctx context.Context, dirPath string) error {
	cleanV, err := NormalizeVirtualPath(dirPath)
	if err != nil {
		return err
	}
	prefix := cleanV + "/"
	cd.mu.Lock()
	defer cd.mu.Unlock()
	for k, info := range cd.logical {
		if strings.HasPrefix(k, prefix) {
			delete(cd.logical, k)
			cd.decrementRefLocked(ctx, info.SHA256)
		}
	}
	return nil
}

func (cd *CASDisk) ListContents(ctx context.Context, prefix string, recursive bool) ([]ObjectInfo, error) {
	cleanPrefix, err := normalizeVirtualPrefix(prefix)
	if err != nil {
		return nil, err
	}
	cd.mu.RLock()
	defer cd.mu.RUnlock()
	var out []ObjectInfo
	for k, info := range cd.logical {
		if cleanPrefix != "" && !strings.HasPrefix(k, cleanPrefix+"/") {
			continue
		}
		if !recursive {
			rel := k
			if cleanPrefix != "" {
				rel = strings.TrimPrefix(k, cleanPrefix+"/")
			}
			if strings.Contains(rel, "/") {
				continue
			}
		}
		out = append(out, info)
	}
	slices.SortFunc(out, func(a, b ObjectInfo) int {
		return strings.Compare(a.Path, b.Path)
	})
	return out, nil
}

func (cd *CASDisk) Checksum(ctx context.Context, vpath string) (string, error) {
	info, err := cd.Stat(ctx, vpath)
	if err != nil {
		return "", err
	}
	return info.SHA256, nil
}

func (cd *CASDisk) Size(ctx context.Context, vpath string) (int64, error) {
	info, err := cd.Stat(ctx, vpath)
	if err != nil {
		return 0, err
	}
	return info.Size, nil
}

func (cd *CASDisk) LastModified(ctx context.Context, vpath string) (time.Time, error) {
	info, err := cd.Stat(ctx, vpath)
	if err != nil {
		return time.Time{}, err
	}
	return info.ModTime, nil
}

func (cd *CASDisk) GetVisibility(ctx context.Context, vpath string) (Visibility, error) {
	info, err := cd.Stat(ctx, vpath)
	if err != nil {
		return "", err
	}
	return info.Visibility, nil
}

func (cd *CASDisk) SetVisibility(ctx context.Context, vpath string, vis Visibility) error {
	cleanV, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return err
	}
	cd.mu.Lock()
	defer cd.mu.Unlock()
	info, ok := cd.logical[cleanV]
	if !ok {
		return ErrFileNotFound
	}
	info.Visibility = vis
	cd.logical[cleanV] = info
	return nil
}

func (cd *CASDisk) FS() fs.FS {
	return &diskFSAdapter{disk: cd}
}

// Stats returns physical vs logical storage statistics for the CASDisk.
func (cd *CASDisk) Stats() CASStats {
	cd.mu.RLock()
	defer cd.mu.RUnlock()
	var logicalBytes int64
	for _, info := range cd.logical {
		logicalBytes += info.Size
	}
	var physicalBytes int64
	for _, sz := range cd.blobSizes {
		physicalBytes += sz
	}
	saved := logicalBytes - physicalBytes
	if saved < 0 {
		saved = 0
	}
	return CASStats{
		LogicalFiles:  len(cd.logical),
		UniqueBlobs:   len(cd.refCounts),
		LogicalBytes:  logicalBytes,
		PhysicalBytes: physicalBytes,
		SavedBytes:    saved,
	}
}

// EncryptedDisk wraps any Disk with transparent AES-256-GCM at-rest encryption
// using HKDF-SHA256 key derivation and binding the normalized file path as AAD.
type EncryptedDisk struct {
	inner Disk
	aead  cipher.AEAD
}

// NewEncryptedDisk creates an EncryptedDisk wrapping inner with AES-256-GCM encryption.
func NewEncryptedDisk(inner Disk, masterSecret []byte) (*EncryptedDisk, error) {
	if inner == nil {
		return nil, errors.New("storage: EncryptedDisk requires a non-nil inner Disk")
	}
	if len(masterSecret) < 16 {
		return nil, errors.New("storage: masterSecret must be at least 16 bytes")
	}
	derivedKey, err := hkdf.Key(sha256.New, masterSecret, nil, "rawgo-fs-aes-256-gcm", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(derivedKey)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &EncryptedDisk{inner: inner, aead: aead}, nil
}

func (ed *EncryptedDisk) Put(ctx context.Context, vpath string, data []byte) (ObjectInfo, error) {
	cleanV, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return ObjectInfo{}, err
	}
	nonce := make([]byte, ed.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return ObjectInfo{}, err
	}
	sealed := ed.aead.Seal(nonce, nonce, data, []byte(cleanV))
	info, err := ed.inner.Put(ctx, cleanV, sealed)
	if err != nil {
		return ObjectInfo{}, err
	}
	sum := sha256.Sum256(data)
	info.Size = int64(len(data))
	info.SHA256 = hex.EncodeToString(sum[:])
	info.ContentType = detectMIMEFromBytesAndName(data, cleanV)
	return info, nil
}

func (ed *EncryptedDisk) PutStream(ctx context.Context, vpath string, r io.Reader) (ObjectInfo, error) {
	plain, err := io.ReadAll(r)
	if err != nil {
		return ObjectInfo{}, err
	}
	return ed.Put(ctx, vpath, plain)
}

func (ed *EncryptedDisk) Get(ctx context.Context, vpath string) ([]byte, error) {
	cleanV, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return nil, err
	}
	sealed, err := ed.inner.Get(ctx, cleanV)
	if err != nil {
		return nil, err
	}
	ns := ed.aead.NonceSize()
	if len(sealed) < ns+ed.aead.Overhead() {
		return nil, ErrAccessDenied
	}
	plain, err := ed.aead.Open(nil, sealed[:ns], sealed[ns:], []byte(cleanV))
	if err != nil {
		return nil, ErrAccessDenied
	}
	return plain, nil
}

func (ed *EncryptedDisk) GetStream(ctx context.Context, vpath string) (io.ReadCloser, ObjectInfo, error) {
	plain, err := ed.Get(ctx, vpath)
	if err != nil {
		return nil, ObjectInfo{}, err
	}
	info, err := ed.inner.Stat(ctx, vpath)
	if err != nil {
		return nil, ObjectInfo{}, err
	}
	sum := sha256.Sum256(plain)
	info.Size = int64(len(plain))
	info.SHA256 = hex.EncodeToString(sum[:])
	info.ContentType = detectMIMEFromBytesAndName(plain, vpath)
	return io.NopCloser(bytes.NewReader(plain)), info, nil
}

func (ed *EncryptedDisk) Exists(ctx context.Context, vpath string) bool  { return ed.inner.Exists(ctx, vpath) }
func (ed *EncryptedDisk) Missing(ctx context.Context, vpath string) bool { return ed.inner.Missing(ctx, vpath) }
func (ed *EncryptedDisk) Stat(ctx context.Context, vpath string) (ObjectInfo, error) {
	return ed.inner.Stat(ctx, vpath)
}
func (ed *EncryptedDisk) Copy(ctx context.Context, src, dst string) (ObjectInfo, error) {
	plain, err := ed.Get(ctx, src)
	if err != nil {
		return ObjectInfo{}, err
	}
	return ed.Put(ctx, dst, plain)
}
func (ed *EncryptedDisk) Move(ctx context.Context, src, dst string) (ObjectInfo, error) {
	info, err := ed.Copy(ctx, src, dst)
	if err != nil {
		return ObjectInfo{}, err
	}
	_ = ed.Delete(ctx, src)
	return info, nil
}
func (ed *EncryptedDisk) Delete(ctx context.Context, vpath string) error {
	return ed.inner.Delete(ctx, vpath)
}
func (ed *EncryptedDisk) MakeDirectory(ctx context.Context, dirPath string) error {
	return ed.inner.MakeDirectory(ctx, dirPath)
}
func (ed *EncryptedDisk) DeleteDirectory(ctx context.Context, dirPath string) error {
	return ed.inner.DeleteDirectory(ctx, dirPath)
}
func (ed *EncryptedDisk) ListContents(ctx context.Context, prefix string, recursive bool) ([]ObjectInfo, error) {
	return ed.inner.ListContents(ctx, prefix, recursive)
}
func (ed *EncryptedDisk) Checksum(ctx context.Context, vpath string) (string, error) {
	plain, err := ed.Get(ctx, vpath)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(plain)
	return hex.EncodeToString(sum[:]), nil
}
func (ed *EncryptedDisk) Size(ctx context.Context, vpath string) (int64, error) {
	plain, err := ed.Get(ctx, vpath)
	if err != nil {
		return 0, err
	}
	return int64(len(plain)), nil
}
func (ed *EncryptedDisk) LastModified(ctx context.Context, vpath string) (time.Time, error) {
	return ed.inner.LastModified(ctx, vpath)
}
func (ed *EncryptedDisk) GetVisibility(ctx context.Context, vpath string) (Visibility, error) {
	return ed.inner.GetVisibility(ctx, vpath)
}
func (ed *EncryptedDisk) SetVisibility(ctx context.Context, vpath string, vis Visibility) error {
	return ed.inner.SetVisibility(ctx, vpath, vis)
}
func (ed *EncryptedDisk) FS() fs.FS { return &diskFSAdapter{disk: ed} }

// CompressedDisk wraps any Disk with transparent gzip compression on write and decompression on read.
type CompressedDisk struct {
	inner  Disk
	metaMu sync.RWMutex
	meta   map[string]ObjectInfo
}

type gzipStreamReadCloser struct {
	gr  *gzip.Reader
	raw io.Closer
}

func (g *gzipStreamReadCloser) Read(p []byte) (int, error) {
	return g.gr.Read(p)
}

func (g *gzipStreamReadCloser) Close() error {
	err1 := g.gr.Close()
	err2 := g.raw.Close()
	if err1 != nil {
		return err1
	}
	return err2
}

// NewCompressedDisk creates a CompressedDisk wrapping inner.
func NewCompressedDisk(inner Disk) *CompressedDisk {
	return &CompressedDisk{
		inner: inner,
		meta:  make(map[string]ObjectInfo),
	}
}

func (cd *CompressedDisk) Put(ctx context.Context, vpath string, data []byte) (ObjectInfo, error) {
	cleanV, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return ObjectInfo{}, err
	}
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write(data); err != nil {
		return ObjectInfo{}, err
	}
	if err := gw.Close(); err != nil {
		return ObjectInfo{}, err
	}
	info, err := cd.inner.Put(ctx, cleanV, buf.Bytes())
	if err != nil {
		return ObjectInfo{}, err
	}
	sum := sha256.Sum256(data)
	info.Size = int64(len(data))
	info.SHA256 = hex.EncodeToString(sum[:])
	info.ContentType = detectMIMEFromBytesAndName(data, cleanV)
	cd.metaMu.Lock()
	if cd.meta == nil {
		cd.meta = make(map[string]ObjectInfo)
	}
	cd.meta[cleanV] = info
	cd.metaMu.Unlock()
	return info, nil
}

func (cd *CompressedDisk) PutStream(ctx context.Context, vpath string, r io.Reader) (ObjectInfo, error) {
	raw, err := io.ReadAll(r)
	if err != nil {
		return ObjectInfo{}, err
	}
	return cd.Put(ctx, vpath, raw)
}

func (cd *CompressedDisk) Get(ctx context.Context, vpath string) ([]byte, error) {
	rc, _, err := cd.GetStream(ctx, vpath)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}

func (cd *CompressedDisk) GetStream(ctx context.Context, vpath string) (io.ReadCloser, ObjectInfo, error) {
	cleanV, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return nil, ObjectInfo{}, err
	}
	rawRC, info, err := cd.inner.GetStream(ctx, cleanV)
	if err != nil {
		return nil, ObjectInfo{}, err
	}
	gr, err := gzip.NewReader(rawRC)
	if err != nil {
		_ = rawRC.Close()
		return nil, ObjectInfo{}, err
	}
	cd.metaMu.RLock()
	if cached, ok := cd.meta[cleanV]; ok {
		info.Size = cached.Size
		info.SHA256 = cached.SHA256
		if cached.ContentType != "" {
			info.ContentType = cached.ContentType
		}
	}
	cd.metaMu.RUnlock()
	return &gzipStreamReadCloser{gr: gr, raw: rawRC}, info, nil
}

func (cd *CompressedDisk) Exists(ctx context.Context, vpath string) bool  { return cd.inner.Exists(ctx, vpath) }
func (cd *CompressedDisk) Missing(ctx context.Context, vpath string) bool { return cd.inner.Missing(ctx, vpath) }
func (cd *CompressedDisk) Stat(ctx context.Context, vpath string) (ObjectInfo, error) {
	return cd.inner.Stat(ctx, vpath)
}
func (cd *CompressedDisk) Copy(ctx context.Context, src, dst string) (ObjectInfo, error) {
	return cd.inner.Copy(ctx, src, dst)
}
func (cd *CompressedDisk) Move(ctx context.Context, src, dst string) (ObjectInfo, error) {
	return cd.inner.Move(ctx, src, dst)
}
func (cd *CompressedDisk) Delete(ctx context.Context, vpath string) error {
	return cd.inner.Delete(ctx, vpath)
}
func (cd *CompressedDisk) MakeDirectory(ctx context.Context, dirPath string) error {
	return cd.inner.MakeDirectory(ctx, dirPath)
}
func (cd *CompressedDisk) DeleteDirectory(ctx context.Context, dirPath string) error {
	return cd.inner.DeleteDirectory(ctx, dirPath)
}
func (cd *CompressedDisk) ListContents(ctx context.Context, prefix string, recursive bool) ([]ObjectInfo, error) {
	return cd.inner.ListContents(ctx, prefix, recursive)
}
func (cd *CompressedDisk) Checksum(ctx context.Context, vpath string) (string, error) {
	plain, err := cd.Get(ctx, vpath)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(plain)
	return hex.EncodeToString(sum[:]), nil
}
func (cd *CompressedDisk) Size(ctx context.Context, vpath string) (int64, error) {
	plain, err := cd.Get(ctx, vpath)
	if err != nil {
		return 0, err
	}
	return int64(len(plain)), nil
}
func (cd *CompressedDisk) LastModified(ctx context.Context, vpath string) (time.Time, error) {
	return cd.inner.LastModified(ctx, vpath)
}
func (cd *CompressedDisk) GetVisibility(ctx context.Context, vpath string) (Visibility, error) {
	return cd.inner.GetVisibility(ctx, vpath)
}
func (cd *CompressedDisk) SetVisibility(ctx context.Context, vpath string, vis Visibility) error {
	return cd.inner.SetVisibility(ctx, vpath, vis)
}
func (cd *CompressedDisk) FS() fs.FS { return &diskFSAdapter{disk: cd} }

// ============================================================================
// Pillar 3: HTTP 206 Partial Content Byte-Range Streaming
// ============================================================================

// ServeDiskRange streams vpath from disk to w with full RFC 9110 Range (`206 Partial Content`),
// `Accept-Ranges: bytes`, `ETag`, and `If-None-Match` (`304 Not Modified`) support.
// When the disk's GetStream returns an io.ReadSeeker (such as LocalDisk's *os.File or MemoryDisk),
// ServeDiskRange seeks and streams only the requested byte range using a bounded 32 KiB buffer
// without loading the entire object into memory.
func ServeDiskRange(w http.ResponseWriter, r *http.Request, disk Disk, vpath string) error {
	ctx := context.Background()
	if r != nil {
		ctx = r.Context()
	}
	rc, info, err := disk.GetStream(ctx, vpath)
	if err != nil {
		return err
	}
	defer rc.Close()

	seeker, ok := rc.(io.ReadSeeker)
	if !ok {
		data, readErr := io.ReadAll(rc)
		if readErr != nil {
			return readErr
		}
		meta := FileMeta{
			OriginalName: info.Name,
			ContentType:  info.ContentType,
			Size:         int64(len(data)),
			SHA256:       info.SHA256,
			CreatedAt:    info.ModTime,
		}
		return ServeRange(w, r, data, meta)
	}

	total := info.Size
	ct := info.ContentType
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Accept-Ranges", "bytes")
	if info.Name != "" {
		w.Header().Set("Content-Disposition", fmt.Sprintf("inline; filename=%q", info.Name))
	}
	if info.SHA256 != "" {
		etag := fmt.Sprintf("%q", info.SHA256)
		w.Header().Set("ETag", etag)
		if r != nil && strings.TrimSpace(r.Header.Get("If-None-Match")) == etag {
			w.WriteHeader(http.StatusNotModified)
			return nil
		}
	}

	rangeHdr := ""
	if r != nil {
		rangeHdr = strings.TrimSpace(r.Header.Get("Range"))
	}
	bufPtr := acquireIOBuffer()
	defer releaseIOBuffer(bufPtr)

	if rangeHdr == "" {
		w.Header().Set("Content-Length", strconv.FormatInt(total, 10))
		w.WriteHeader(http.StatusOK)
		if r == nil || r.Method != http.MethodHead {
			_, copyErr := io.CopyBuffer(w, seeker, bufPtr[:])
			return copyErr
		}
		return nil
	}

	start, end, err := parseByteRange(rangeHdr, total)
	if err != nil {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", total))
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return err
	}
	if _, seekErr := seeker.Seek(start, io.SeekStart); seekErr != nil {
		return seekErr
	}
	chunkLen := end - start + 1
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, total))
	w.Header().Set("Content-Length", strconv.FormatInt(chunkLen, 10))
	w.WriteHeader(http.StatusPartialContent)
	if r == nil || r.Method != http.MethodHead {
		_, copyErr := io.CopyBuffer(w, io.LimitReader(seeker, chunkLen), bufPtr[:])
		return copyErr
	}
	return nil
}

// ServeRange serves data with RFC 9110 single-range (`Range: bytes=start-end`) support,
// returning `206 Partial Content`, `416 Range Not Satisfiable`, `304 Not Modified`, or `200 OK`.
func ServeRange(w http.ResponseWriter, r *http.Request, data []byte, meta FileMeta) error {
	total := int64(len(data))
	ct := meta.ContentType
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Accept-Ranges", "bytes")
	if meta.OriginalName != "" {
		w.Header().Set("Content-Disposition", fmt.Sprintf("inline; filename=%q", meta.OriginalName))
	}
	if meta.SHA256 != "" {
		etag := fmt.Sprintf("%q", meta.SHA256)
		w.Header().Set("ETag", etag)
		if r != nil && strings.TrimSpace(r.Header.Get("If-None-Match")) == etag {
			w.WriteHeader(http.StatusNotModified)
			return nil
		}
	}

	rangeHdr := ""
	if r != nil {
		rangeHdr = strings.TrimSpace(r.Header.Get("Range"))
	}
	if rangeHdr == "" {
		w.Header().Set("Content-Length", strconv.FormatInt(total, 10))
		w.WriteHeader(http.StatusOK)
		if r == nil || r.Method != http.MethodHead {
			_, err := w.Write(data)
			return err
		}
		return nil
	}

	start, end, err := parseByteRange(rangeHdr, total)
	if err != nil {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", total))
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return err
	}

	chunk := data[start : end+1]
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, total))
	w.Header().Set("Content-Length", strconv.Itoa(len(chunk)))
	w.WriteHeader(http.StatusPartialContent)
	if r == nil || r.Method != http.MethodHead {
		_, err := w.Write(chunk)
		return err
	}
	return nil
}

func parseByteRange(rangeHdr string, size int64) (int64, int64, error) {
	if size <= 0 || !strings.HasPrefix(rangeHdr, "bytes=") {
		return 0, 0, ErrInvalidRange
	}
	spec := strings.TrimSpace(strings.TrimPrefix(rangeHdr, "bytes="))
	if strings.Contains(spec, ",") {
		spec = strings.TrimSpace(strings.Split(spec, ",")[0])
	}
	dash := strings.IndexByte(spec, '-')
	if dash < 0 {
		return 0, 0, ErrInvalidRange
	}
	startStr := strings.TrimSpace(spec[:dash])
	endStr := strings.TrimSpace(spec[dash+1:])

	if startStr == "" {
		// suffix range: bytes=-N
		suffixLen, err := strconv.ParseInt(endStr, 10, 64)
		if err != nil || suffixLen <= 0 {
			return 0, 0, ErrInvalidRange
		}
		if suffixLen > size {
			suffixLen = size
		}
		return size - suffixLen, size - 1, nil
	}

	start, err := strconv.ParseInt(startStr, 10, 64)
	if err != nil || start < 0 || start >= size {
		return 0, 0, ErrInvalidRange
	}
	var end int64
	if endStr == "" {
		end = size - 1
	} else {
		end, err = strconv.ParseInt(endStr, 10, 64)
		if err != nil || end < start {
			return 0, 0, ErrInvalidRange
		}
		if end >= size {
			end = size - 1
		}
	}
	return start, end, nil
}

// ============================================================================
// Pillar 4: Native AWS Signature V4 (SigV4) S3Disk, TestS3Server & ZIP Archives
// ============================================================================

// S3Config configures a zero-dependency S3-compatible object storage Disk (AWS S3, R2, MinIO, Spaces).
type S3Config struct {
	Endpoint              string
	Region                string
	Bucket                string
	AccessKeyID           string
	SecretAccessKey       string
	Prefix                string
	UseVirtualHostedStyle bool // When true, formats requests as <scheme>://<bucket>.<host>/<key>
	HTTPClient            *http.Client
	Now                   func() time.Time
	MaxRetries            int
	RetryBaseDelay        time.Duration
}

// S3Disk implements Disk against any S3-compatible HTTP object store using AWS Signature Version 4 (`AWS4-HMAC-SHA256`).
type S3Disk struct {
	endpoint              string
	region                string
	bucket                string
	accessKey             string
	secretKey             string
	prefix                string
	useVirtualHostedStyle bool
	client                *http.Client
	nowFn                 func() time.Time
	maxRetries            int
	retryBaseDelay        time.Duration
}

// NewS3Disk initializes an S3Disk from cfg.
func NewS3Disk(cfg S3Config) (*S3Disk, error) {
	if strings.TrimSpace(cfg.Endpoint) == "" || strings.TrimSpace(cfg.Bucket) == "" {
		return nil, errors.New("storage: S3Disk requires Endpoint and Bucket")
	}
	if strings.TrimSpace(cfg.AccessKeyID) == "" || strings.TrimSpace(cfg.SecretAccessKey) == "" {
		return nil, errors.New("storage: S3Disk requires AccessKeyID and SecretAccessKey")
	}
	region := strings.TrimSpace(cfg.Region)
	if region == "" {
		region = "us-east-1"
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	maxRetries := cfg.MaxRetries
	if maxRetries < 0 {
		maxRetries = 0
	}
	baseDelay := cfg.RetryBaseDelay
	if baseDelay <= 0 {
		baseDelay = 15 * time.Millisecond
	}
	return &S3Disk{
		endpoint:              strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/"),
		region:                region,
		bucket:                strings.Trim(strings.TrimSpace(cfg.Bucket), "/"),
		accessKey:             strings.TrimSpace(cfg.AccessKeyID),
		secretKey:             strings.TrimSpace(cfg.SecretAccessKey),
		prefix:                strings.Trim(strings.TrimSpace(cfg.Prefix), "/"),
		useVirtualHostedStyle: cfg.UseVirtualHostedStyle,
		client:                client,
		nowFn:                 nowFn,
		maxRetries:            maxRetries,
		retryBaseDelay:        baseDelay,
	}, nil
}

func (s3 *S3Disk) objectKey(vpath string) (string, string, error) {
	cleanV, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return "", "", err
	}
	if s3.prefix != "" {
		return cleanV, s3.prefix + "/" + cleanV, nil
	}
	return cleanV, cleanV, nil
}

func hmacSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(data))
	return mac.Sum(nil)
}

func deriveSigV4SigningKey(secretKey, dateStamp, region, service string) []byte {
	kDate := hmacSHA256([]byte("AWS4"+secretKey), dateStamp)
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, service)
	return hmacSHA256(kService, "aws4_request")
}

// SignS3Request signs req in-place using AWS Signature Version 4 (`AWS4-HMAC-SHA256`).
func SignS3Request(req *http.Request, payload []byte, accessKey, secretKey, region string, at time.Time) {
	utc := at.UTC()
	amzDate := utc.Format("20060102T150405Z")
	dateStamp := utc.Format("20060102")

	payloadSum := sha256.Sum256(payload)
	payloadHash := hex.EncodeToString(payloadSum[:])

	host := strings.TrimSpace(req.Host)
	if host == "" {
		host = req.URL.Host
	}
	req.Host = host
	req.Header.Set("Host", host)
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)

	canonicalURI := req.URL.EscapedPath()
	if canonicalURI == "" {
		canonicalURI = "/"
	}
	canonicalQuery := canonicalizeQuery(req.URL.Query())
	canonicalHeaders := fmt.Sprintf("host:%s\nx-amz-content-sha256:%s\nx-amz-date:%s\n",
		strings.ToLower(strings.TrimSpace(host)),
		payloadHash,
		amzDate,
	)
	signedHeaders := "host;x-amz-content-sha256;x-amz-date"

	canonicalReq := strings.Join([]string{
		req.Method,
		canonicalURI,
		canonicalQuery,
		canonicalHeaders,
		signedHeaders,
		payloadHash,
	}, "\n")

	canonReqSum := sha256.Sum256([]byte(canonicalReq))
	credentialScope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, region)
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		credentialScope,
		hex.EncodeToString(canonReqSum[:]),
	}, "\n")

	signingKey := deriveSigV4SigningKey(secretKey, dateStamp, region, "s3")
	signature := hex.EncodeToString(hmacSHA256(signingKey, stringToSign))

	authHeader := fmt.Sprintf(
		"AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		accessKey, credentialScope, signedHeaders, signature,
	)
	req.Header.Set("Authorization", authHeader)
}

func canonicalizeQuery(q url.Values) string {
	if len(q) == 0 {
		return ""
	}
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		vals := append([]string(nil), q[k]...)
		sort.Strings(vals)
		ek := awsQueryEscape(k)
		for _, v := range vals {
			parts = append(parts, ek+"="+awsQueryEscape(v))
		}
	}
	return strings.Join(parts, "&")
}

func awsQueryEscape(s string) string {
	escaped := url.QueryEscape(s)
	return strings.ReplaceAll(escaped, "+", "%20")
}

// PresignGetURL generates an expiring AWS SigV4 pre-signed GET URL for vpath.
func (s3 *S3Disk) PresignGetURL(vpath string, ttl time.Duration) (string, error) {
	return s3.presignURL(http.MethodGet, vpath, ttl)
}

// PresignPutURL generates an expiring AWS SigV4 pre-signed PUT URL for uploading directly to vpath.
func (s3 *S3Disk) PresignPutURL(vpath string, ttl time.Duration) (string, error) {
	return s3.presignURL(http.MethodPut, vpath, ttl)
}

func (s3 *S3Disk) presignURL(method, vpath string, ttl time.Duration) (string, error) {
	_, key, err := s3.objectKey(vpath)
	if err != nil {
		return "", err
	}
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	now := s3.nowFn().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	credentialScope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, s3.region)

	u, signedHost, err := s3.buildTargetURL(key, nil)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("X-Amz-Algorithm", "AWS4-HMAC-SHA256")
	q.Set("X-Amz-Credential", s3.accessKey+"/"+credentialScope)
	q.Set("X-Amz-Date", amzDate)
	q.Set("X-Amz-Expires", strconv.FormatInt(int64(ttl/time.Second), 10))
	q.Set("X-Amz-SignedHeaders", "host")

	canonicalQuery := canonicalizeQuery(q)
	canonicalHeaders := fmt.Sprintf("host:%s\n", strings.ToLower(signedHost))
	canonicalReq := strings.Join([]string{
		method,
		u.EscapedPath(),
		canonicalQuery,
		canonicalHeaders,
		"host",
		"UNSIGNED-PAYLOAD",
	}, "\n")

	canonSum := sha256.Sum256([]byte(canonicalReq))
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		credentialScope,
		hex.EncodeToString(canonSum[:]),
	}, "\n")
	signingKey := deriveSigV4SigningKey(s3.secretKey, dateStamp, s3.region, "s3")
	sig := hex.EncodeToString(hmacSHA256(signingKey, stringToSign))
	q.Set("X-Amz-Signature", sig)
	u.RawQuery = canonicalizeQuery(q)
	return u.String(), nil
}

func (s3 *S3Disk) doSigned(ctx context.Context, method, keyPath string, query url.Values, body []byte, contentType string) (*http.Response, error) {
	u, signedHost, err := s3.buildTargetURL(keyPath, query)
	if err != nil {
		return nil, err
	}
	targetURL := u.String()

	var lastResp *http.Response
	var lastErr error
	for attempt := 0; attempt <= s3.maxRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if attempt > 0 {
			delay := s3.retryBaseDelay * time.Duration(1<<(attempt-1))
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
		}
		req, reqErr := http.NewRequestWithContext(ctx, method, targetURL, bytes.NewReader(body))
		if reqErr != nil {
			return nil, reqErr
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		req.Host = signedHost
		SignS3Request(req, body, s3.accessKey, s3.secretKey, s3.region, s3.nowFn())
		resp, doErr := s3.client.Do(req)
		if doErr != nil {
			lastErr = doErr
			continue
		}
		if resp.StatusCode == http.StatusTooManyRequests ||
			resp.StatusCode == http.StatusInternalServerError ||
			resp.StatusCode == http.StatusBadGateway ||
			resp.StatusCode == http.StatusServiceUnavailable ||
			resp.StatusCode == http.StatusGatewayTimeout {
			if attempt < s3.maxRetries {
				_ = resp.Body.Close()
				lastResp = resp
				continue
			}
		}
		return resp, nil
	}
	if lastResp != nil {
		return lastResp, nil
	}
	return nil, lastErr
}

// Put uploads data to S3 using an AWS SigV4 signed PUT request.
func (s3 *S3Disk) Put(ctx context.Context, vpath string, data []byte) (ObjectInfo, error) {
	cleanV, key, err := s3.objectKey(vpath)
	if err != nil {
		return ObjectInfo{}, err
	}
	ct := detectMIMEFromBytesAndName(data, cleanV)
	resp, err := s3.doSigned(ctx, http.MethodPut, key, nil, data, ct)
	if err != nil {
		return ObjectInfo{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return ObjectInfo{}, fmt.Errorf("storage: S3 PUT failed with status %d", resp.StatusCode)
	}
	sum := sha256.Sum256(data)
	return ObjectInfo{
		Path:        cleanV,
		Name:        path.Base(cleanV),
		Size:        int64(len(data)),
		ContentType: ct,
		SHA256:      hex.EncodeToString(sum[:]),
		Visibility:  VisibilityPrivate,
		ModTime:     s3.nowFn().UTC(),
	}, nil
}

func (s3 *S3Disk) PutStream(ctx context.Context, vpath string, r io.Reader) (ObjectInfo, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return ObjectInfo{}, err
	}
	return s3.Put(ctx, vpath, data)
}

func (s3 *S3Disk) Get(ctx context.Context, vpath string) ([]byte, error) {
	rc, _, err := s3.GetStream(ctx, vpath)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}

func (s3 *S3Disk) GetStream(ctx context.Context, vpath string) (io.ReadCloser, ObjectInfo, error) {
	cleanV, key, err := s3.objectKey(vpath)
	if err != nil {
		return nil, ObjectInfo{}, err
	}
	resp, err := s3.doSigned(ctx, http.MethodGet, key, nil, nil, "")
	if err != nil {
		return nil, ObjectInfo{}, err
	}
	if resp.StatusCode == http.StatusNotFound {
		_ = resp.Body.Close()
		return nil, ObjectInfo{}, ErrFileNotFound
	}
	if resp.StatusCode >= 300 {
		_ = resp.Body.Close()
		return nil, ObjectInfo{}, fmt.Errorf("storage: S3 GET failed with status %d", resp.StatusCode)
	}
	sz := resp.ContentLength
	if sz < 0 {
		if parsed, perr := strconv.ParseInt(resp.Header.Get("Content-Length"), 10, 64); perr == nil {
			sz = parsed
		} else {
			sz = 0
		}
	}
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = detectMIMEFromBytesAndName(nil, cleanV)
	}
	shaHex := strings.TrimSpace(resp.Header.Get("X-Amz-Content-Sha256"))
	if len(shaHex) != 64 {
		shaHex = strings.Trim(resp.Header.Get("ETag"), `"`)
	}
	info := ObjectInfo{
		Path:        cleanV,
		Name:        path.Base(cleanV),
		Size:        sz,
		ContentType: ct,
		SHA256:      shaHex,
		Visibility:  VisibilityPrivate,
		ModTime:     s3.nowFn().UTC(),
	}
	return resp.Body, info, nil
}

func (s3 *S3Disk) Exists(ctx context.Context, vpath string) bool {
	_, err := s3.Stat(ctx, vpath)
	return err == nil
}

func (s3 *S3Disk) Missing(ctx context.Context, vpath string) bool {
	return !s3.Exists(ctx, vpath)
}

func (s3 *S3Disk) Stat(ctx context.Context, vpath string) (ObjectInfo, error) {
	cleanV, key, err := s3.objectKey(vpath)
	if err != nil {
		return ObjectInfo{}, err
	}
	resp, err := s3.doSigned(ctx, http.MethodHead, key, nil, nil, "")
	if err != nil {
		return ObjectInfo{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return ObjectInfo{}, ErrFileNotFound
	}
	if resp.StatusCode >= 300 {
		return ObjectInfo{}, fmt.Errorf("storage: S3 HEAD failed with status %d", resp.StatusCode)
	}
	sz, _ := strconv.ParseInt(resp.Header.Get("Content-Length"), 10, 64)
	etag := strings.Trim(resp.Header.Get("ETag"), `"`)
	return ObjectInfo{
		Path:        cleanV,
		Name:        path.Base(cleanV),
		Size:        sz,
		ContentType: resp.Header.Get("Content-Type"),
		SHA256:      etag,
		Visibility:  VisibilityPrivate,
		ModTime:     s3.nowFn().UTC(),
	}, nil
}

func (s3 *S3Disk) Copy(ctx context.Context, src, dst string) (ObjectInfo, error) {
	b, err := s3.Get(ctx, src)
	if err != nil {
		return ObjectInfo{}, err
	}
	return s3.Put(ctx, dst, b)
}

func (s3 *S3Disk) Move(ctx context.Context, src, dst string) (ObjectInfo, error) {
	info, err := s3.Copy(ctx, src, dst)
	if err != nil {
		return ObjectInfo{}, err
	}
	_ = s3.Delete(ctx, src)
	return info, nil
}

func (s3 *S3Disk) Delete(ctx context.Context, vpath string) error {
	_, key, err := s3.objectKey(vpath)
	if err != nil {
		return err
	}
	resp, err := s3.doSigned(ctx, http.MethodDelete, key, nil, nil, "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotFound {
		return fmt.Errorf("storage: S3 DELETE failed with status %d", resp.StatusCode)
	}
	return nil
}

func (s3 *S3Disk) MakeDirectory(ctx context.Context, dirPath string) error { return nil }

func (s3 *S3Disk) DeleteDirectory(ctx context.Context, dirPath string) error {
	items, err := s3.ListContents(ctx, dirPath, true)
	if err != nil {
		return err
	}
	for _, item := range items {
		_ = s3.Delete(ctx, item.Path)
	}
	return nil
}

type s3ListBucketResult struct {
	XMLName  xml.Name         `xml:"ListBucketResult"`
	Contents []s3ListObject   `xml:"Contents"`
}

type s3ListObject struct {
	Key  string `xml:"Key"`
	Size int64  `xml:"Size"`
	ETag string `xml:"ETag"`
}

func (s3 *S3Disk) ListContents(ctx context.Context, prefix string, recursive bool) ([]ObjectInfo, error) {
	cleanPrefix, err := normalizeVirtualPrefix(prefix)
	if err != nil {
		return nil, err
	}
	fullPrefix := cleanPrefix
	if s3.prefix != "" {
		if fullPrefix != "" {
			fullPrefix = s3.prefix + "/" + fullPrefix
		} else {
			fullPrefix = s3.prefix
		}
	}
	q := url.Values{}
	q.Set("list-type", "2")
	if fullPrefix != "" {
		q.Set("prefix", fullPrefix)
	}
	resp, err := s3.doSigned(ctx, http.MethodGet, "", q, nil, "")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("storage: S3 ListObjectsV2 failed with status %d", resp.StatusCode)
	}
	var parsed s3ListBucketResult
	if err := xml.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, err
	}
	var out []ObjectInfo
	for _, item := range parsed.Contents {
		vp := item.Key
		if s3.prefix != "" {
			vp = strings.TrimPrefix(vp, s3.prefix+"/")
		}
		if !recursive {
			rel := vp
			if cleanPrefix != "" {
				rel = strings.TrimPrefix(vp, cleanPrefix+"/")
			}
			if strings.Contains(rel, "/") {
				continue
			}
		}
		out = append(out, ObjectInfo{
			Path:   vp,
			Name:   path.Base(vp),
			Size:   item.Size,
			SHA256: strings.Trim(item.ETag, `"`),
		})
	}
	return out, nil
}

func (s3 *S3Disk) Checksum(ctx context.Context, vpath string) (string, error) {
	info, err := s3.Stat(ctx, vpath)
	if err != nil {
		return "", err
	}
	return info.SHA256, nil
}

func (s3 *S3Disk) Size(ctx context.Context, vpath string) (int64, error) {
	info, err := s3.Stat(ctx, vpath)
	if err != nil {
		return 0, err
	}
	return info.Size, nil
}

func (s3 *S3Disk) LastModified(ctx context.Context, vpath string) (time.Time, error) {
	info, err := s3.Stat(ctx, vpath)
	if err != nil {
		return time.Time{}, err
	}
	return info.ModTime, nil
}

func (s3 *S3Disk) GetVisibility(ctx context.Context, vpath string) (Visibility, error) {
	return VisibilityPrivate, nil
}

func (s3 *S3Disk) SetVisibility(ctx context.Context, vpath string, vis Visibility) error {
	return nil
}

func (s3 *S3Disk) FS() fs.FS { return &diskFSAdapter{disk: s3} }

// TestS3Server is an in-process S3-compatible protocol server that cryptographically
// verifies AWS Signature Version 4 (`AWS4-HMAC-SHA256`) headers and presigned URLs.
type TestS3Server struct {
	Server    *httptest.Server
	accessKey string
	secretKey string
	region    string
	mu        sync.RWMutex
	buckets   map[string]map[string]memoryObject
}

// NewTestS3Server starts a local HTTP S3 protocol fixture verifying AWS SigV4 signatures.
func NewTestS3Server(accessKey, secretKey, region string) *TestS3Server {
	ts := &TestS3Server{
		accessKey: accessKey,
		secretKey: secretKey,
		region:    region,
		buckets:   make(map[string]map[string]memoryObject),
	}
	ts.Server = httptest.NewServer(http.HandlerFunc(ts.handleHTTP))
	return ts
}

// Close shuts down the TestS3Server.
func (ts *TestS3Server) Close() {
	if ts.Server != nil {
		ts.Server.Close()
	}
}

func (ts *TestS3Server) verifySigV4(r *http.Request, body []byte) bool {
	if alg := r.URL.Query().Get("X-Amz-Algorithm"); alg == "AWS4-HMAC-SHA256" {
		amzDate := r.URL.Query().Get("X-Amz-Date")
		gotSig := r.URL.Query().Get("X-Amz-Signature")
		if len(amzDate) < 8 || gotSig == "" {
			return false
		}
		dateStamp := amzDate[:8]
		qCopy := make(url.Values, len(r.URL.Query()))
		for k, v := range r.URL.Query() {
			if k != "X-Amz-Signature" {
				qCopy[k] = v
			}
		}
		canonicalQuery := canonicalizeQuery(qCopy)
		canonicalHeaders := fmt.Sprintf("host:%s\n", strings.ToLower(r.Host))
		canonicalReq := strings.Join([]string{
			r.Method,
			r.URL.EscapedPath(),
			canonicalQuery,
			canonicalHeaders,
			"host",
			"UNSIGNED-PAYLOAD",
		}, "\n")
		canonSum := sha256.Sum256([]byte(canonicalReq))
		credScope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, ts.region)
		sts := strings.Join([]string{"AWS4-HMAC-SHA256", amzDate, credScope, hex.EncodeToString(canonSum[:])}, "\n")
		signingKey := deriveSigV4SigningKey(ts.secretKey, dateStamp, ts.region, "s3")
		expectedSig := hex.EncodeToString(hmacSHA256(signingKey, sts))
		return hmac.Equal([]byte(gotSig), []byte(expectedSig))
	}

	auth := r.Header.Get("Authorization")
	amzDate := r.Header.Get("X-Amz-Date")
	contentHash := r.Header.Get("X-Amz-Content-Sha256")
	if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 ") || len(amzDate) < 8 || contentHash == "" {
		return false
	}
	actualSum := sha256.Sum256(body)
	if contentHash != hex.EncodeToString(actualSum[:]) {
		return false
	}
	dateStamp := amzDate[:8]
	canonicalURI := r.URL.EscapedPath()
	if canonicalURI == "" {
		canonicalURI = "/"
	}
	canonicalQuery := canonicalizeQuery(r.URL.Query())
	canonicalHeaders := fmt.Sprintf("host:%s\nx-amz-content-sha256:%s\nx-amz-date:%s\n",
		strings.ToLower(strings.TrimSpace(r.Host)),
		contentHash,
		amzDate,
	)
	canonicalReq := strings.Join([]string{
		r.Method,
		canonicalURI,
		canonicalQuery,
		canonicalHeaders,
		"host;x-amz-content-sha256;x-amz-date",
		contentHash,
	}, "\n")
	canonSum := sha256.Sum256([]byte(canonicalReq))
	credScope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, ts.region)
	sts := strings.Join([]string{"AWS4-HMAC-SHA256", amzDate, credScope, hex.EncodeToString(canonSum[:])}, "\n")
	signingKey := deriveSigV4SigningKey(ts.secretKey, dateStamp, ts.region, "s3")
	expectedSig := hex.EncodeToString(hmacSHA256(signingKey, sts))
	return strings.HasSuffix(auth, "Signature="+expectedSig)
}

func (ts *TestS3Server) handleHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if !ts.verifySigV4(r, body) {
		http.Error(w, "SignatureDoesNotMatch", http.StatusForbidden)
		return
	}
	bucket, key := ts.resolveBucketAndKey(r)

	ts.mu.Lock()
	if ts.buckets[bucket] == nil {
		ts.buckets[bucket] = make(map[string]memoryObject)
	}
	bMap := ts.buckets[bucket]

	if key == "" && r.Method == http.MethodGet && r.URL.Query().Get("list-type") == "2" {
		prefix := r.URL.Query().Get("prefix")
		var res s3ListBucketResult
		for k, obj := range bMap {
			if prefix == "" || strings.HasPrefix(k, prefix) {
				res.Contents = append(res.Contents, s3ListObject{
					Key:  k,
					Size: int64(len(obj.data)),
					ETag: `"` + obj.sha256 + `"`,
				})
			}
		}
		ts.mu.Unlock()
		w.Header().Set("Content-Type", "application/xml")
		_ = xml.NewEncoder(w).Encode(res)
		return
	}

	switch r.Method {
	case http.MethodPut:
		sum := sha256.Sum256(body)
		sumHex := hex.EncodeToString(sum[:])
		bMap[key] = memoryObject{
			data:        body,
			contentType: r.Header.Get("Content-Type"),
			sha256:      sumHex,
			modTime:     time.Now().UTC(),
		}
		ts.mu.Unlock()
		w.Header().Set("ETag", `"`+sumHex+`"`)
		w.WriteHeader(http.StatusOK)
	case http.MethodGet, http.MethodHead:
		obj, ok := bMap[key]
		ts.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", obj.contentType)
		w.Header().Set("Content-Length", strconv.Itoa(len(obj.data)))
		w.Header().Set("ETag", `"`+obj.sha256+`"`)
		w.Header().Set("X-Amz-Content-Sha256", obj.sha256)
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write(obj.data)
		}
	case http.MethodDelete:
		delete(bMap, key)
		ts.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	default:
		ts.mu.Unlock()
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
	}
}

// WriteZipArchive bundles the specified virtual paths from disk into a streaming ZIP archive written to w.
func WriteZipArchive(ctx context.Context, disk Disk, vpaths []string, w io.Writer) error {
	zw := zip.NewWriter(w)
	for _, vp := range vpaths {
		if err := ctx.Err(); err != nil {
			_ = zw.Close()
			return err
		}
		cleanV, err := NormalizeVirtualPath(vp)
		if err != nil {
			_ = zw.Close()
			return err
		}
		rc, info, err := disk.GetStream(ctx, cleanV)
		if err != nil {
			_ = zw.Close()
			return err
		}
		hdr := &zip.FileHeader{
			Name:     cleanV,
			Method:   zip.Deflate,
			Modified: info.ModTime,
		}
		fw, err := zw.CreateHeader(hdr)
		if err != nil {
			_ = rc.Close()
			_ = zw.Close()
			return err
		}
		_, err = io.Copy(fw, rc)
		_ = rc.Close()
		if err != nil {
			_ = zw.Close()
			return err
		}
	}
	return zw.Close()
}

// ExtractZipArchive extracts a ZIP archive into disk under destPrefix while enforcing
// Zip-Slip path traversal rejection and a maximum total decompressed byte budget (`maxTotalBytes`).
func ExtractZipArchive(ctx context.Context, disk Disk, r io.ReaderAt, size int64, destPrefix string, maxTotalBytes int64) ([]ObjectInfo, error) {
	if maxTotalBytes <= 0 {
		maxTotalBytes = 50 << 20 // 50 MiB default decompression bomb guard
	}
	cleanDest, err := normalizeVirtualPrefix(destPrefix)
	if err != nil {
		return nil, err
	}
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return nil, err
	}
	var totalExtracted int64
	var out []ObjectInfo

	for _, zf := range zr.File {
		if zf.FileInfo().IsDir() {
			continue
		}
		cleanEntry, err := NormalizeVirtualPath(zf.Name)
		if err != nil {
			return nil, ErrPathTraversal
		}
		targetPath := cleanEntry
		if cleanDest != "" {
			targetPath = cleanDest + "/" + cleanEntry
		}
		rc, err := zf.Open()
		if err != nil {
			return nil, err
		}
		limited := io.LimitReader(rc, maxTotalBytes-totalExtracted+1)
		data, err := io.ReadAll(limited)
		_ = rc.Close()
		if err != nil {
			return nil, err
		}
		totalExtracted += int64(len(data))
		if totalExtracted > maxTotalBytes {
			return nil, ErrFileTooLarge
		}
		info, err := disk.Put(ctx, targetPath, data)
		if err != nil {
			return nil, err
		}
		out = append(out, info)
	}
	return out, nil
}
