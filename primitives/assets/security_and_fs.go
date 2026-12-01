package assets

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// DirSourceOptions configures a local OS directory Source.
type DirSourceOptions struct {
	// Name is an optional human-readable identifier for diagnostics.
	Name string
	// AllowInTreeSymlinks allows symlinks whose resolved targets remain strictly inside the canonical root directory.
	// By default (false), all symlinks are rejected via segment-by-segment Lstat + open-file SameFile checks.
	AllowInTreeSymlinks bool
	// AllowOutsideSymlinks allows symlinks pointing outside the root directory (not recommended; false by default).
	AllowOutsideSymlinks bool
}

// FSSourceOptions configures an io/fs.FS Source (such as embed.FS).
type FSSourceOptions struct {
	// Name is an optional identifier for diagnostics.
	Name string
	// Subdir scopes the Source to a subdirectory within fsys using fs.Sub.
	Subdir string
}

// SourceCapabilities describes the runtime capabilities detected on a Source.
type SourceCapabilities struct {
	IsOSDir          bool
	SupportsReadDir  bool
	SupportsFileSeek bool
}

// Source represents an isolated, validated asset filesystem root (either an OS directory or an io/fs.FS).
type Source struct {
	name                 string
	fsys                 fs.FS
	osRoot               string
	allowInTreeSymlinks  bool
	allowOutsideSymlinks bool
}

// NewDirSource creates a Source backed by a local OS directory.
// It resolves the canonical root path at construction time and verifies it is an existing directory.
func NewDirSource(rootDir string, opts ...DirSourceOptions) (*Source, error) {
	if strings.TrimSpace(rootDir) == "" {
		return nil, fmt.Errorf("%w: empty rootDir", ErrInvalidConfig)
	}
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, fmt.Errorf("%w: resolve rootDir %q: %v", ErrInvalidConfig, rootDir, err)
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return nil, fmt.Errorf("%w: evaluate rootDir symlinks %q: %v", ErrInvalidConfig, rootDir, err)
	}
	info, err := os.Stat(realRoot)
	if err != nil {
		return nil, fmt.Errorf("%w: stat rootDir %q: %v", ErrInvalidConfig, rootDir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%w: rootDir %q is not a directory", ErrInvalidConfig, rootDir)
	}
	var o DirSourceOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	name := strings.TrimSpace(o.Name)
	if name == "" {
		name = "dir:" + filepath.Base(realRoot)
	}
	return &Source{
		name:                 name,
		fsys:                 os.DirFS(realRoot),
		osRoot:               realRoot,
		allowInTreeSymlinks:  o.AllowInTreeSymlinks,
		allowOutsideSymlinks: o.AllowOutsideSymlinks,
	}, nil
}

// NewFSSource creates a Source backed by any standard library io/fs.FS (including embed.FS).
func NewFSSource(fsys fs.FS, opts ...FSSourceOptions) (*Source, error) {
	if fsys == nil {
		return nil, fmt.Errorf("%w: nil fs.FS", ErrInvalidConfig)
	}
	var o FSSourceOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	targetFS := fsys
	if sub := strings.TrimSpace(o.Subdir); sub != "" && sub != "." {
		cleanSub, err := CleanLogicalPath(sub)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid Subdir %q: %v", ErrInvalidConfig, sub, err)
		}
		subFS, err := fs.Sub(fsys, cleanSub)
		if err != nil {
			return nil, fmt.Errorf("%w: sub fs %q: %v", ErrInvalidConfig, cleanSub, err)
		}
		targetFS = subFS
	}
	name := strings.TrimSpace(o.Name)
	if name == "" {
		name = "fs"
	}
	return &Source{
		name: name,
		fsys: targetFS,
	}, nil
}

// Name returns the diagnostic name of the Source.
func (s *Source) Name() string {
	if s == nil {
		return ""
	}
	return s.name
}

// OSRoot returns the canonical OS root directory if this Source was created with NewDirSource, or "" otherwise.
func (s *Source) OSRoot() string {
	if s == nil {
		return ""
	}
	return s.osRoot
}

// FS returns the underlying io/fs.FS.
func (s *Source) FS() fs.FS {
	if s == nil {
		return nil
	}
	return s.fsys
}

// Capabilities probes whether the Source supports directory enumeration.
func (s *Source) Capabilities() SourceCapabilities {
	if s == nil || s.fsys == nil {
		return SourceCapabilities{}
	}
	caps := SourceCapabilities{
		IsOSDir:          s.osRoot != "",
		SupportsFileSeek: s.osRoot != "",
	}
	if sf, ok := s.fsys.(interface{ SupportsFileSeek() bool }); ok && sf.SupportsFileSeek() {
		caps.SupportsFileSeek = true
	}
	if _, ok := s.fsys.(fs.ReadDirFS); ok {
		caps.SupportsReadDir = true
	} else if f, err := s.fsys.Open("."); err == nil {
		_, ok := f.(fs.ReadDirFile)
		_ = f.Close()
		caps.SupportsReadDir = ok
	}
	return caps
}

// CleanLogicalPath validates and normalizes a relative logical asset path (e.g. "js/app.js").
// It rejects empty paths, leading/trailing slashes after normalization, dot segments ("." or ".."),
// backslashes, null bytes, control characters, Windows drive prefixes, and invalid fs.ValidPath names.
func CleanLogicalPath(raw string) (string, error) {
	if raw == "" {
		return "", ErrPathTraversal
	}
	if strings.IndexByte(raw, 0) >= 0 || strings.IndexByte(raw, '\\') >= 0 {
		return "", ErrPathTraversal
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < 0x20 || raw[i] == 0x7f {
			return "", ErrPathTraversal
		}
	}
	trimmed := strings.TrimPrefix(raw, "/")
	if trimmed == "" || strings.HasPrefix(trimmed, "/") || strings.HasSuffix(trimmed, "/") || strings.Contains(trimmed, "..") {
		return "", ErrPathTraversal
	}
	// Reject Windows drive letters or colon-separated volume/stream specifiers (e.g. C:foo or file.txt:$DATA)
	if strings.IndexByte(trimmed, ':') >= 0 {
		return "", ErrPathTraversal
	}
	segments := strings.Split(trimmed, "/")
	for _, seg := range segments {
		if seg == "" || seg == "." || seg == ".." {
			return "", ErrPathTraversal
		}
	}
	cleaned := path.Clean(trimmed)
	if cleaned != trimmed || !fs.ValidPath(cleaned) {
		return "", ErrPathTraversal
	}
	return cleaned, nil
}

// ValidateHTTPRequestPath inspects both r.URL.Path and r.URL.EscapedPath() against URLPrefix,
// rejecting encoded separators (%2f, %5c), encoded null bytes (%00), encoded dot segments,
// backslashes, double slashes, and prefix confusion (e.g. "/assets-other/file.js" when prefix is "/assets").
func ValidateHTTPRequestPath(rawPath, escapedPath, urlPrefix string, allowStripped bool) (string, error) {
	if rawPath == "" || rawPath[0] != '/' {
		return "", ErrPathTraversal
	}
	if strings.IndexByte(rawPath, 0) >= 0 || strings.IndexByte(rawPath, '\\') >= 0 {
		return "", ErrPathTraversal
	}
	for i := 0; i < len(rawPath); i++ {
		if rawPath[i] < 0x20 || rawPath[i] == 0x7f {
			return "", ErrPathTraversal
		}
	}
	if escapedPath != "" {
		lowerEsc := strings.ToLower(escapedPath)
		if strings.Contains(lowerEsc, "%2f") ||
			strings.Contains(lowerEsc, "%5c") ||
			strings.Contains(lowerEsc, "%00") ||
			strings.Contains(lowerEsc, "%252e") ||
			strings.Contains(lowerEsc, "%252f") ||
			strings.Contains(lowerEsc, "%255c") ||
			strings.IndexByte(escapedPath, '\\') >= 0 {
			return "", ErrPathTraversal
		}
		// Reject any raw or percent-encoded dot-segments in the escaped path before URL normalization
		for _, seg := range strings.Split(lowerEsc, "/") {
			decodedSeg := strings.ReplaceAll(seg, "%2e", ".")
			if decodedSeg == "." || decodedSeg == ".." {
				return "", ErrPathTraversal
			}
		}
	}
	for _, seg := range strings.Split(rawPath, "/") {
		if seg == "." || seg == ".." {
			return "", ErrPathTraversal
		}
	}

	normPrefix := NormalizeURLPrefix(urlPrefix)
	var rel string
	if normPrefix == "/" {
		rel = strings.TrimPrefix(rawPath, "/")
	} else {
		if rawPath == normPrefix || rawPath == normPrefix+"/" {
			return ".", nil
		}
		if strings.HasPrefix(rawPath, normPrefix+"/") {
			rel = strings.TrimPrefix(rawPath, normPrefix+"/")
		} else if allowStripped && strings.HasPrefix(rawPath, "/") {
			rel = strings.TrimPrefix(rawPath, "/")
		} else {
			return "", fs.ErrNotExist
		}
	}
	// Reject empty interior segments ("//") while allowing a single trailing slash for directory requests
	trimmedRel := strings.TrimSuffix(rel, "/")
	if trimmedRel == "" {
		return ".", nil
	}
	if strings.Contains(rel, "//") {
		return "", ErrPathTraversal
	}
	return CleanLogicalPath(trimmedRel)
}

// NormalizeURLPrefix normalizes a mount prefix to "/..." without a trailing slash (or "/" for root).
func NormalizeURLPrefix(prefix string) string {
	trimmed := strings.TrimSpace(prefix)
	if trimmed == "" {
		return DefaultURLPrefix
	}
	if trimmed == "/" {
		return "/"
	}
	return "/" + strings.Trim(trimmed, "/")
}

// IsBlockedAssetPath enforces safe exposure defaults for dotfiles, build metadata, manifests,
// precompressed sidecars, backups, secrets, and Go source files.
func IsBlockedAssetPath(relPath string, allowHidden, allowSourceMaps bool) bool {
	if relPath == "" || relPath == "." {
		return true
	}
	segments := strings.Split(relPath, "/")
	for _, seg := range segments {
		if seg == "" || seg == "." || seg == ".." {
			return true
		}
		lowerSeg := strings.ToLower(seg)
		if lowerSeg == strings.ToLower(ManagedMarkerFilename) ||
			strings.HasPrefix(lowerSeg, ".staging-") ||
			lowerSeg == ".git" ||
			lowerSeg == ".svn" ||
			lowerSeg == ".hg" ||
			lowerSeg == ".env" ||
			strings.HasPrefix(lowerSeg, ".env.") ||
			lowerSeg == "node_modules" {
			return true
		}
		if !allowHidden && strings.HasPrefix(seg, ".") {
			return true
		}
	}

	base := strings.ToLower(path.Base(relPath))
	// Never expose internal manifests, Go source/module files, keys, or editor backup files directly
	if base == "manifest.json" ||
		strings.HasPrefix(relPath, "manifests/") ||
		base == "go.mod" ||
		base == "go.sum" ||
		base == "go.work" ||
		strings.HasSuffix(base, ".go") ||
		strings.HasSuffix(base, ".key") ||
		strings.HasSuffix(base, ".pem") ||
		strings.HasSuffix(base, ".p12") ||
		strings.HasSuffix(base, ".pfx") ||
		strings.HasSuffix(base, ".bak") ||
		strings.HasSuffix(base, ".swp") ||
		strings.HasSuffix(base, ".orig") ||
		strings.HasSuffix(base, "~") ||
		strings.HasPrefix(base, "id_rsa") ||
		strings.HasPrefix(base, "id_ed25519") {
		return true
	}

	// Never expose precompressed sidecars as direct addressable assets; they are served via Accept-Encoding negotiation
	if strings.HasSuffix(base, ".gz") ||
		strings.HasSuffix(base, ".zz") ||
		strings.HasSuffix(base, ".deflate") ||
		strings.HasSuffix(base, ".br") {
		return true
	}

	if !allowSourceMaps && strings.HasSuffix(base, ".map") {
		return true
	}

	return false
}

// OpenAsset opens a validated relative path from the Source, enforcing symlink and regular-file security checks.
func (s *Source) OpenAsset(relPath string, allowDir bool) (fs.File, fs.FileInfo, error) {
	if s == nil || s.fsys == nil {
		return nil, nil, fs.ErrNotExist
	}
	if relPath != "." {
		clean, err := CleanLogicalPath(relPath)
		if err != nil {
			return nil, nil, err
		}
		relPath = clean
	}

	if s.osRoot != "" {
		return s.openOSAsset(relPath, allowDir)
	}

	f, err := s.fsys.Open(relPath)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	if info.IsDir() {
		if !allowDir {
			_ = f.Close()
			return nil, nil, ErrNotRegularFile
		}
		return f, info, nil
	}
	// Reject non-regular files (e.g. symlinks, sockets, devices) if Mode() reports them
	if mode := info.Mode(); mode&fs.ModeType != 0 {
		_ = f.Close()
		if mode&fs.ModeSymlink != 0 {
			return nil, nil, ErrSymlinkDenied
		}
		return nil, nil, ErrNotRegularFile
	}
	return f, info, nil
}

func (s *Source) openOSAsset(relPath string, allowDir bool) (fs.File, fs.FileInfo, error) {
	if relPath == "." {
		if !allowDir {
			return nil, nil, ErrNotRegularFile
		}
		f, err := os.Open(s.osRoot)
		if err != nil {
			return nil, nil, err
		}
		st, err := f.Stat()
		if err != nil {
			_ = f.Close()
			return nil, nil, err
		}
		return f, st, nil
	}

	segments := strings.Split(relPath, "/")
	curPath := s.osRoot

	if !s.allowInTreeSymlinks && !s.allowOutsideSymlinks {
		// Strict segment-by-segment Lstat check: reject any symlink along the path
		var lastLstat fs.FileInfo
		for i, seg := range segments {
			curPath = filepath.Join(curPath, seg)
			linfo, err := os.Lstat(curPath)
			if err != nil {
				return nil, nil, err
			}
			if linfo.Mode()&os.ModeSymlink != 0 {
				return nil, nil, ErrSymlinkDenied
			}
			if i < len(segments)-1 && !linfo.IsDir() {
				return nil, nil, fs.ErrNotExist
			}
			lastLstat = linfo
		}

		f, err := os.Open(curPath)
		if err != nil {
			return nil, nil, err
		}
		finfo, err := f.Stat()
		if err != nil {
			_ = f.Close()
			return nil, nil, err
		}
		// Defeat TOCTOU symlink or file swap between Lstat and Open
		if !os.SameFile(lastLstat, finfo) {
			_ = f.Close()
			return nil, nil, ErrSymlinkDenied
		}
		if finfo.IsDir() {
			if !allowDir {
				_ = f.Close()
				return nil, nil, ErrNotRegularFile
			}
			return f, finfo, nil
		}
		if !finfo.Mode().IsRegular() {
			_ = f.Close()
			return nil, nil, ErrNotRegularFile
		}
		return f, finfo, nil
	}

	// Symlinks permitted (either in-tree or outside): resolve and verify boundary
	targetPath := filepath.Join(s.osRoot, filepath.FromSlash(relPath))
	resolvedPath, err := filepath.EvalSymlinks(targetPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, fs.ErrNotExist
		}
		return nil, nil, ErrSymlinkDenied
	}
	if !s.allowOutsideSymlinks {
		relToRoot, err := filepath.Rel(s.osRoot, resolvedPath)
		if err != nil || relToRoot == ".." || strings.HasPrefix(relToRoot, ".."+string(filepath.Separator)) {
			return nil, nil, ErrSymlinkDenied
		}
	}
	resolvedStat, err := os.Lstat(resolvedPath)
	if err != nil {
		return nil, nil, err
	}
	f, err := os.Open(resolvedPath)
	if err != nil {
		return nil, nil, err
	}
	finfo, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	if !os.SameFile(resolvedStat, finfo) {
		_ = f.Close()
		return nil, nil, ErrSymlinkDenied
	}
	if finfo.IsDir() {
		if !allowDir {
			_ = f.Close()
			return nil, nil, ErrNotRegularFile
		}
		return f, finfo, nil
	}
	if !finfo.Mode().IsRegular() {
		_ = f.Close()
		return nil, nil, ErrNotRegularFile
	}
	return f, finfo, nil
}

// EnsureReadSeeker returns an io.ReadSeeker for f. If f already implements io.ReadSeeker, it is
// returned directly with zero buffering. Otherwise, up to maxBufferBytes are read into a *bytes.Reader.
func EnsureReadSeeker(f fs.File, size int64, maxBufferBytes int64) (io.ReadSeeker, error) {
	if rs, ok := f.(io.ReadSeeker); ok {
		return rs, nil
	}
	if maxBufferBytes <= 0 {
		maxBufferBytes = DefaultMaxNonSeekableBufferBytes
	}
	if size > maxBufferBytes {
		return nil, fmt.Errorf("%w: file size %d exceeds non-seekable buffer limit %d", ErrSeekUnavailable, size, maxBufferBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBufferBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBufferBytes {
		return nil, fmt.Errorf("%w: stream exceeds non-seekable buffer limit %d", ErrSeekUnavailable, maxBufferBytes)
	}
	return bytes.NewReader(data), nil
}
