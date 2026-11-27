package hash

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// SymlinkPolicy controls how directory traversal and manifest generation handle symbolic links.
type SymlinkPolicy int

const (
	// SymlinkReject fails with ErrSymlinkDisallowed whenever a symbolic link is encountered (default).
	SymlinkReject SymlinkPolicy = iota
	// SymlinkIgnore silently skips symbolic links during directory walks.
	SymlinkIgnore
	// SymlinkFollowFiles follows symbolic links to regular files only if the resolved target
	// stays within the root directory boundary. Directory symlinks are still rejected to prevent cycles.
	SymlinkFollowFiles
)

// WalkOptions configures deterministic directory hashing and manifest generation.
type WalkOptions struct {
	// Algorithm is the cryptographic digest algorithm (defaults to SHA256).
	Algorithm Algorithm

	// SymlinkPolicy governs symbolic link handling (defaults to SymlinkReject).
	SymlinkPolicy SymlinkPolicy

	// ExcludeGlobs is a list of slash-normalized glob patterns (matched against both
	// the relative path and the base name via path.Match) to exclude from the walk.
	ExcludeGlobs []string

	// SkipHidden skips files and directories whose names begin with '.' (e.g. ".git").
	SkipHidden bool

	// MaxFileSize bounds the maximum byte size of any single file (0 means unlimited).
	MaxFileSize int64

	// MaxTotalBytes bounds the cumulative bytes hashed across all files (0 means unlimited).
	MaxTotalBytes int64

	// MaxFiles bounds the maximum number of files hashed (0 means unlimited).
	MaxFiles int

	// AllowLegacy permits SHA-1 or MD5 when explicitly set.
	AllowLegacy bool
}

// HashFile computes the cryptographic digest and byte count of a file on disk.
func HashFile(ctx context.Context, alg Algorithm, filePath string, opts ...Options) (Digest, int64, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return Digest{}, 0, err
	}
	defer f.Close()
	return HashReader(ctx, alg, f, opts...)
}

// VerifyFile computes the cryptographic digest of filePath and compares it in constant time against expected.
func VerifyFile(ctx context.Context, filePath string, expected Digest, opts ...Options) error {
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	if expected.alg.IsLegacy() {
		o.AllowLegacy = true
	}
	actual, _, err := HashFile(ctx, expected.alg, filePath, o)
	if err != nil {
		return err
	}
	if !actual.Equal(expected) {
		return &VerificationError{
			Algorithm: string(expected.alg),
			Reason:    fmt.Sprintf("file %q digest mismatch", filePath),
			Err:       ErrDigestMismatch,
		}
	}
	return nil
}

// MultiHashFile computes multiple cryptographic digests of filePath in a single streaming pass.
func MultiHashFile(ctx context.Context, filePath string, opts Options, algs ...Algorithm) (map[Algorithm]Digest, int64, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	return MultiHashReader(ctx, f, opts, algs...)
}

// ManifestEntry represents a single file record in a deterministic integrity Manifest.
type ManifestEntry struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	Mode   uint32 `json:"mode"`
	Digest Digest `json:"digest"`
}

// Manifest represents a deterministic, sorted file integrity manifest and its aggregate tree digest.
type Manifest struct {
	Algorithm  Algorithm       `json:"algorithm"`
	Entries    []ManifestEntry `json:"entries"`
	TreeDigest Digest          `json:"tree_digest"`
}

// ManifestVerificationReport summarizes the results of verifying a directory or fs.FS against a Manifest.
type ManifestVerificationReport struct {
	Verified   []string `json:"verified"`
	Modified   []string `json:"modified"`
	Missing    []string `json:"missing"`
	Unexpected []string `json:"unexpected"`
}

// Clean reports whether all expected files matched and no missing, modified, or unexpected files were found.
func (r *ManifestVerificationReport) Clean() bool {
	return len(r.Modified) == 0 && len(r.Missing) == 0 && len(r.Unexpected) == 0
}

func validateRelativeManifestPath(rel string) (string, error) {
	if rel == "" {
		return "", fmt.Errorf("%w: empty manifest path", ErrPathTraversal)
	}
	if strings.ContainsRune(rel, '\x00') {
		return "", fmt.Errorf("%w: NUL byte in path", ErrPathTraversal)
	}
	slashRel := strings.ReplaceAll(rel, "\\", "/")
	if strings.HasPrefix(slashRel, "/") {
		return "", fmt.Errorf("%w: absolute path %q not allowed in manifest", ErrPathTraversal, rel)
	}
	segments := strings.Split(slashRel, "/")
	for _, seg := range segments {
		if seg == ".." || seg == "." || seg == "" {
			return "", fmt.Errorf("%w: non-canonical or traversal segment in %q", ErrPathTraversal, rel)
		}
	}
	cleaned := path.Clean(slashRel)
	if cleaned != slashRel || strings.HasPrefix(cleaned, "../") || cleaned == ".." {
		return "", fmt.Errorf("%w: invalid relative path %q", ErrPathTraversal, rel)
	}
	return cleaned, nil
}

func shouldExclude(relPath string, opts WalkOptions) bool {
	segments := strings.Split(relPath, "/")
	if opts.SkipHidden {
		for _, seg := range segments {
			if strings.HasPrefix(seg, ".") && seg != "." {
				return true
			}
		}
	}
	base := path.Base(relPath)
	for _, pattern := range opts.ExcludeGlobs {
		if matched, _ := path.Match(pattern, relPath); matched {
			return true
		}
		if matched, _ := path.Match(pattern, base); matched {
			return true
		}
	}
	return false
}

func normalizeFileMode(m fs.FileMode) uint32 {
	if m&0111 != 0 {
		return 0755
	}
	return 0644
}

func computeTreeDigest(alg Algorithm, entries []ManifestEntry, allowLegacy bool) (Digest, error) {
	h, err := NewHasher(alg, Options{AllowLegacy: allowLegacy})
	if err != nil {
		return Digest{}, err
	}
	// Canonical framing: "rawgo-manifest-v1\x00<alg>\n" followed by
	// "<path>\x00<mode_octal>\x00<size>\x00<hex_digest>\n" for each lexicographically sorted entry.
	h.WriteString("rawgo-manifest-v1\x00" + string(alg) + "\n")
	for _, e := range entries {
		h.WriteString(e.Path)
		h.WriteBytes([]byte{0})
		h.WriteString(strconv.FormatUint(uint64(e.Mode), 8))
		h.WriteBytes([]byte{0})
		h.WriteString(strconv.FormatInt(e.Size, 10))
		h.WriteBytes([]byte{0})
		h.WriteString(e.Digest.Hex())
		h.WriteString("\n")
	}
	return h.SumDigest(), nil
}

// GenerateManifest walks rootDir deterministically in lexicographical path order,
// hashes all matching files, and computes an aggregate TreeDigest.
func GenerateManifest(ctx context.Context, rootDir string, opts ...WalkOptions) (*Manifest, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var w WalkOptions
	if len(opts) > 0 {
		w = opts[0]
	}
	if w.Algorithm == "" {
		w.Algorithm = DefaultAlgorithm
	}
	if _, err := New(w.Algorithm, Options{AllowLegacy: w.AllowLegacy}); err != nil {
		return nil, err
	}

	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, err
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		realRoot = absRoot
	}

	var entries []ManifestEntry
	var totalBytes int64

	err = filepath.WalkDir(absRoot, func(currPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if currPath == absRoot {
			return nil
		}

		relOS, err := filepath.Rel(absRoot, currPath)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(relOS)
		if shouldExclude(relSlash, w) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		cleanRel, err := validateRelativeManifestPath(relSlash)
		if err != nil {
			return err
		}

		typ := d.Type()
		if typ&fs.ModeSymlink != 0 {
			switch w.SymlinkPolicy {
			case SymlinkReject:
				return fmt.Errorf("%w: %q", ErrSymlinkDisallowed, cleanRel)
			case SymlinkIgnore:
				return nil
			case SymlinkFollowFiles:
				targetPath, err := filepath.EvalSymlinks(currPath)
				if err != nil {
					return fmt.Errorf("%w: broken symlink %q: %v", ErrSymlinkDisallowed, cleanRel, err)
				}
				relToRoot, err := filepath.Rel(realRoot, targetPath)
				if err != nil || strings.HasPrefix(filepath.ToSlash(relToRoot), "../") || filepath.ToSlash(relToRoot) == ".." {
					return fmt.Errorf("%w: symlink %q escapes root directory", ErrPathTraversal, cleanRel)
				}
				stat, err := os.Stat(targetPath)
				if err != nil {
					return err
				}
				if stat.IsDir() {
					return fmt.Errorf("%w: directory symlink %q disallowed to prevent cycles", ErrSymlinkDisallowed, cleanRel)
				}
				return addFileEntry(ctx, targetPath, cleanRel, stat.Mode(), stat.Size(), w, &entries, &totalBytes)
			}
		}

		if d.IsDir() {
			return nil
		}
		if !typ.IsRegular() {
			return nil
		}

		info, err := d.Info()
		if err != nil {
			return err
		}
		return addFileEntry(ctx, currPath, cleanRel, info.Mode(), info.Size(), w, &entries, &totalBytes)
	})
	if err != nil {
		return nil, err
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Path < entries[j].Path
	})

	treeDigest, err := computeTreeDigest(w.Algorithm, entries, w.AllowLegacy)
	if err != nil {
		return nil, err
	}
	return &Manifest{
		Algorithm:  w.Algorithm,
		Entries:    entries,
		TreeDigest: treeDigest,
	}, nil
}

func addFileEntry(
	ctx context.Context,
	diskPath string,
	cleanRel string,
	mode fs.FileMode,
	size int64,
	w WalkOptions,
	entries *[]ManifestEntry,
	totalBytes *int64,
) error {
	if w.MaxFiles > 0 && len(*entries)+1 > w.MaxFiles {
		return fmt.Errorf("%w: file count exceeded maximum %d", ErrLimitExceeded, w.MaxFiles)
	}
	if w.MaxFileSize > 0 && size > w.MaxFileSize {
		return fmt.Errorf("%w: file %q size %d exceeds maximum %d", ErrLimitExceeded, cleanRel, size, w.MaxFileSize)
	}
	if w.MaxTotalBytes > 0 && *totalBytes+size > w.MaxTotalBytes {
		return fmt.Errorf("%w: total bytes exceeded maximum %d", ErrLimitExceeded, w.MaxTotalBytes)
	}

	d, n, err := HashFile(ctx, w.Algorithm, diskPath, Options{
		AllowLegacy: w.AllowLegacy,
		MaxBytes:    w.MaxFileSize,
	})
	if err != nil {
		return err
	}
	*totalBytes += n
	if w.MaxTotalBytes > 0 && *totalBytes > w.MaxTotalBytes {
		return fmt.Errorf("%w: total bytes exceeded maximum %d", ErrLimitExceeded, w.MaxTotalBytes)
	}
	*entries = append(*entries, ManifestEntry{
		Path:   cleanRel,
		Size:   n,
		Mode:   normalizeFileMode(mode),
		Digest: d,
	})
	return nil
}

// GenerateManifestFS walks an abstract fs.FS in deterministic lexicographical order
// and computes a Manifest and TreeDigest.
func GenerateManifestFS(ctx context.Context, fsys fs.FS, opts ...WalkOptions) (*Manifest, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var w WalkOptions
	if len(opts) > 0 {
		w = opts[0]
	}
	if w.Algorithm == "" {
		w.Algorithm = DefaultAlgorithm
	}
	if _, err := New(w.Algorithm, Options{AllowLegacy: w.AllowLegacy}); err != nil {
		return nil, err
	}

	var entries []ManifestEntry
	var totalBytes int64

	err := fs.WalkDir(fsys, ".", func(currPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if currPath == "." {
			return nil
		}
		if shouldExclude(currPath, w) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		cleanRel, err := validateRelativeManifestPath(currPath)
		if err != nil {
			return err
		}
		typ := d.Type()
		if typ&fs.ModeSymlink != 0 {
			if w.SymlinkPolicy == SymlinkIgnore {
				return nil
			}
			return fmt.Errorf("%w: %q", ErrSymlinkDisallowed, cleanRel)
		}
		if d.IsDir() || !typ.IsRegular() {
			return nil
		}
		if w.MaxFiles > 0 && len(entries)+1 > w.MaxFiles {
			return fmt.Errorf("%w: file count exceeded maximum %d", ErrLimitExceeded, w.MaxFiles)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if w.MaxFileSize > 0 && info.Size() > w.MaxFileSize {
			return fmt.Errorf("%w: file %q size %d exceeds maximum %d", ErrLimitExceeded, cleanRel, info.Size(), w.MaxFileSize)
		}
		f, err := fsys.Open(currPath)
		if err != nil {
			return err
		}
		dg, n, err := HashReader(ctx, w.Algorithm, f, Options{
			AllowLegacy: w.AllowLegacy,
			MaxBytes:    w.MaxFileSize,
		})
		_ = f.Close()
		if err != nil {
			return err
		}
		totalBytes += n
		if w.MaxTotalBytes > 0 && totalBytes > w.MaxTotalBytes {
			return fmt.Errorf("%w: total bytes exceeded maximum %d", ErrLimitExceeded, w.MaxTotalBytes)
		}
		entries = append(entries, ManifestEntry{
			Path:   cleanRel,
			Size:   n,
			Mode:   normalizeFileMode(info.Mode()),
			Digest: dg,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Path < entries[j].Path
	})

	treeDigest, err := computeTreeDigest(w.Algorithm, entries, w.AllowLegacy)
	if err != nil {
		return nil, err
	}
	return &Manifest{
		Algorithm:  w.Algorithm,
		Entries:    entries,
		TreeDigest: treeDigest,
	}, nil
}

// HashDir computes the deterministic Merkle/tree digest of a directory using GenerateManifest.
func HashDir(ctx context.Context, alg Algorithm, rootDir string, opts ...WalkOptions) (Digest, error) {
	var w WalkOptions
	if len(opts) > 0 {
		w = opts[0]
	}
	w.Algorithm = alg
	m, err := GenerateManifest(ctx, rootDir, w)
	if err != nil {
		return Digest{}, err
	}
	return m.TreeDigest, nil
}

// FormatChecksums formats the Manifest in standard GNU coreutils / shasum format:
// "<hex_digest>  <relative_path>\n"
func (m *Manifest) FormatChecksums() string {
	var b strings.Builder
	for _, e := range m.Entries {
		b.WriteString(e.Digest.Hex())
		b.WriteString("  ")
		b.WriteString(e.Path)
		b.WriteByte('\n')
	}
	return b.String()
}

// FormatPrefixed formats the Manifest with explicit algorithm prefixes:
// "<algorithm>:<hex_digest>  <relative_path>\n"
func (m *Manifest) FormatPrefixed() string {
	var b strings.Builder
	for _, e := range m.Entries {
		b.WriteString(e.Digest.Prefixed())
		b.WriteString("  ")
		b.WriteString(e.Path)
		b.WriteByte('\n')
	}
	return b.String()
}

// MarshalJSON serializes the Manifest into a canonical JSON structure.
func (m *Manifest) MarshalJSON() ([]byte, error) {
	type jsonEntry struct {
		Path   string `json:"path"`
		Size   int64  `json:"size"`
		Mode   uint32 `json:"mode"`
		Digest string `json:"digest"`
	}
	type jsonManifest struct {
		Algorithm  Algorithm   `json:"algorithm"`
		TreeDigest string      `json:"tree_digest"`
		Entries    []jsonEntry `json:"entries"`
	}
	out := jsonManifest{
		Algorithm:  m.Algorithm,
		TreeDigest: m.TreeDigest.Prefixed(),
		Entries:    make([]jsonEntry, len(m.Entries)),
	}
	for i, e := range m.Entries {
		out.Entries[i] = jsonEntry{
			Path:   e.Path,
			Size:   e.Size,
			Mode:   e.Mode,
			Digest: e.Digest.Prefixed(),
		}
	}
	return json.Marshal(out)
}

// ParseChecksumManifest parses a checksum manifest in "<hex>  <path>", "<hex> *<path>",
// or "<alg>:<hex>  <path>" format. Blank lines and lines starting with '#' are ignored.
// All file paths are strictly validated against directory traversal ("..") and absolute paths.
func ParseChecksumManifest(defaultAlg Algorithm, content string, opts ...Options) (*Manifest, error) {
	if defaultAlg == "" {
		defaultAlg = DefaultAlgorithm
	}
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}

	var entries []ManifestEntry
	seen := make(map[string]struct{})
	scanner := bufio.NewScanner(strings.NewReader(content))
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := strings.TrimRight(scanner.Text(), "\r\n")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}

		// Split on two spaces "  ", or space+asterisk " *", or fallback to first whitespace.
		var sumField, relPath string
		if idx := strings.Index(line, "  "); idx > 0 {
			sumField = strings.TrimSpace(line[:idx])
			relPath = line[idx+2:]
		} else if idx := strings.Index(line, " *"); idx > 0 {
			sumField = strings.TrimSpace(line[:idx])
			relPath = line[idx+2:]
		} else {
			fields := strings.Fields(trimmed)
			if len(fields) != 2 {
				return nil, fmt.Errorf("%w: malformed manifest line %d", ErrInvalidDigestFormat, lineNum)
			}
			sumField = fields[0]
			relPath = fields[1]
		}

		cleanPath, err := validateRelativeManifestPath(relPath)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", lineNum, err)
		}
		if _, dup := seen[cleanPath]; dup {
			return nil, fmt.Errorf("%w: duplicate path %q on line %d", ErrInvalidDigestFormat, cleanPath, lineNum)
		}
		seen[cleanPath] = struct{}{}

		d, err := ParseDigestWithDefault(sumField, defaultAlg, o)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", lineNum, err)
		}
		entries = append(entries, ManifestEntry{
			Path:   cleanPath,
			Mode:   0644,
			Digest: d,
		})
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Path < entries[j].Path
	})

	alg := defaultAlg
	if len(entries) > 0 {
		alg = entries[0].Digest.Algorithm()
	}
	treeDigest, err := computeTreeDigest(alg, entries, o.AllowLegacy)
	if err != nil {
		return nil, err
	}
	return &Manifest{
		Algorithm:  alg,
		Entries:    entries,
		TreeDigest: treeDigest,
	}, nil
}

// VerifyDir verifies all entries in m against files under rootDir.
// If strictExtraFiles is true, any regular file present under rootDir that is not listed in m
// is recorded in report.Unexpected and causes VerifyDir to return an error wrapping ErrDigestMismatch.
func (m *Manifest) VerifyDir(ctx context.Context, rootDir string, strictExtraFiles bool, opts ...WalkOptions) (*ManifestVerificationReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, err
	}

	report := &ManifestVerificationReport{}
	expectedMap := make(map[string]ManifestEntry, len(m.Entries))
	for _, entry := range m.Entries {
		cleanRel, err := validateRelativeManifestPath(entry.Path)
		if err != nil {
			return nil, err
		}
		expectedMap[cleanRel] = entry
		fullPath := filepath.Join(absRoot, filepath.FromSlash(cleanRel))

		lstat, err := os.Lstat(fullPath)
		if err != nil {
			if os.IsNotExist(err) {
				report.Missing = append(report.Missing, cleanRel)
				continue
			}
			return nil, err
		}
		if lstat.Mode()&fs.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: %q is a symlink during verification", ErrSymlinkDisallowed, cleanRel)
		}
		if !lstat.Mode().IsRegular() {
			report.Modified = append(report.Modified, cleanRel)
			continue
		}
		if entry.Size > 0 && lstat.Size() != entry.Size {
			report.Modified = append(report.Modified, cleanRel)
			continue
		}
		if err := VerifyFile(ctx, fullPath, entry.Digest); err != nil {
			report.Modified = append(report.Modified, cleanRel)
			continue
		}
		report.Verified = append(report.Verified, cleanRel)
	}

	if strictExtraFiles {
		var w WalkOptions
		if len(opts) > 0 {
			w = opts[0]
		}
		err := filepath.WalkDir(absRoot, func(currPath string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if currPath == absRoot {
				return nil
			}
			relOS, err := filepath.Rel(absRoot, currPath)
			if err != nil {
				return err
			}
			relSlash := filepath.ToSlash(relOS)
			if shouldExclude(relSlash, w) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				return nil
			}
			if _, ok := expectedMap[relSlash]; !ok {
				report.Unexpected = append(report.Unexpected, relSlash)
			}
			return nil
		})
		if err != nil {
			return report, err
		}
	}

	if !report.Clean() {
		return report, &VerificationError{
			Algorithm: string(m.Algorithm),
			Reason: fmt.Sprintf(
				"manifest verification failed (modified=%d, missing=%d, unexpected=%d)",
				len(report.Modified), len(report.Missing), len(report.Unexpected),
			),
			Err: ErrDigestMismatch,
		}
	}
	return report, nil
}

// VerifyFS verifies all entries in m against an abstract fs.FS.
func (m *Manifest) VerifyFS(ctx context.Context, fsys fs.FS, strictExtraFiles bool, opts ...WalkOptions) (*ManifestVerificationReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	report := &ManifestVerificationReport{}
	expectedMap := make(map[string]ManifestEntry, len(m.Entries))

	for _, entry := range m.Entries {
		cleanRel, err := validateRelativeManifestPath(entry.Path)
		if err != nil {
			return nil, err
		}
		expectedMap[cleanRel] = entry

		f, err := fsys.Open(cleanRel)
		if err != nil {
			report.Missing = append(report.Missing, cleanRel)
			continue
		}
		info, statErr := f.Stat()
		if statErr != nil || !info.Mode().IsRegular() {
			_ = f.Close()
			report.Modified = append(report.Modified, cleanRel)
			continue
		}
		dg, n, hashErr := HashReader(ctx, entry.Digest.Algorithm(), f, Options{
			AllowLegacy: entry.Digest.Algorithm().IsLegacy(),
		})
		_ = f.Close()
		if hashErr != nil || (entry.Size > 0 && n != entry.Size) || !dg.Equal(entry.Digest) {
			report.Modified = append(report.Modified, cleanRel)
			continue
		}
		report.Verified = append(report.Verified, cleanRel)
	}

	if strictExtraFiles {
		var w WalkOptions
		if len(opts) > 0 {
			w = opts[0]
		}
		err := fs.WalkDir(fsys, ".", func(currPath string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if currPath == "." {
				return nil
			}
			if shouldExclude(currPath, w) {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				return nil
			}
			if _, ok := expectedMap[currPath]; !ok {
				report.Unexpected = append(report.Unexpected, currPath)
			}
			return nil
		})
		if err != nil {
			return report, err
		}
	}

	if !report.Clean() {
		return report, &VerificationError{
			Algorithm: string(m.Algorithm),
			Reason: fmt.Sprintf(
				"manifest FS verification failed (modified=%d, missing=%d, unexpected=%d)",
				len(report.Modified), len(report.Missing), len(report.Unexpected),
			),
			Err: ErrDigestMismatch,
		}
	}
	return report, nil
}
