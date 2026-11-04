// Package storage provides root-contained local file storage and multipart upload
// handling with path-traversal protection, size limits, MIME sniffing, SHA-256
// digests, atomic writes, cleanup on interrupted transfers, and owner-authorized
// retrieval using only the Go standard library.
package storage

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	// ErrPathTraversal indicates a filename or storage key attempted to escape the root directory.
	ErrPathTraversal = errors.New("storage: path traversal or invalid filename rejected")
	// ErrFileTooLarge indicates an upload exceeded MaxFileSize.
	ErrFileTooLarge = errors.New("storage: file exceeds maximum allowed size")
	// ErrDisallowedMIMEType indicates the detected or declared content type is not allowed.
	ErrDisallowedMIMEType = errors.New("storage: file MIME content type is not allowed")
	// ErrAccessDenied indicates the requesting user is not authorized to access the file.
	ErrAccessDenied = errors.New("storage: file access denied")
	// ErrFileNotFound indicates the requested file does not exist.
	ErrFileNotFound = errors.New("storage: file not found")
	// ErrEmptyFile indicates an empty (0-byte) upload was rejected.
	ErrEmptyFile = errors.New("storage: empty file uploads are not permitted")
)

// FileMeta describes a stored file and its ownership metadata.
type FileMeta struct {
	ID           string            `json:"id"`
	OwnerID      string            `json:"owner_id"`
	ProjectID    string            `json:"project_id,omitempty"`
	OriginalName string            `json:"original_name"`
	StoredName   string            `json:"stored_name"`
	ContentType  string            `json:"content_type"`
	Size         int64             `json:"size"`
	SHA256       string            `json:"sha256"`
	CreatedAt    time.Time         `json:"created_at"`
	Attributes   map[string]string `json:"attributes,omitempty"`
}

// Options configures a Storage instance.
type Options struct {
	RootDir          string
	MaxFileSize      int64
	AllowedMIMETypes []string
	Deduplicate      bool // If true, deduplicates identical blobs on disk by SHA-256 content address
}

// MultipartSession describes an in-progress chunked multipart upload.
type MultipartSession struct {
	UploadID     string            `json:"upload_id"`
	OwnerID      string            `json:"owner_id"`
	OriginalName string            `json:"original_name"`
	ContentType  string            `json:"content_type,omitempty"`
	Attributes   map[string]string `json:"attributes,omitempty"`
	CreatedAt    time.Time         `json:"created_at"`
}

// MultipartPart describes a single uploaded chunk of a MultipartSession.
type MultipartPart struct {
	PartNumber int    `json:"part_number"`
	Size       int64  `json:"size"`
	SHA256     string `json:"sha256"`
	tempPath   string
}

type multipartState struct {
	session MultipartSession
	parts   map[int]MultipartPart
}

// SignedUploadGrant holds the verified parameters of a pre-signed client upload URL.
type SignedUploadGrant struct {
	OwnerID     string
	Filename    string
	ContentType string
	MaxBytes    int64
	ExpiresUnix int64
}

// Storage manages root-contained file uploads, metadata persistence, chunked multipart uploads,
// pre-signed upload/download URLs, and multi-disk virtual filesystems (`rawgo-fs`).
type Storage struct {
	mu          sync.RWMutex
	rootDir     string
	blobsDir    string
	tmpDir      string
	catalogPath string
	maxFileSize int64
	deduplicate bool
	allowedMIME map[string]bool
	files       map[string]FileMeta
	multiparts  map[string]*multipartState
	mounts      *MountManager
}

// New initializes a durable Storage rooted at opts.RootDir.
func New(opts Options) (*Storage, error) {
	if strings.TrimSpace(opts.RootDir) == "" {
		return nil, errors.New("storage: RootDir is required")
	}
	absRoot, err := filepath.Abs(filepath.Clean(opts.RootDir))
	if err != nil {
		return nil, err
	}
	blobsDir := filepath.Join(absRoot, "blobs")
	tmpDir := filepath.Join(absRoot, "tmp")
	for _, d := range []string{absRoot, blobsDir, tmpDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, fmt.Errorf("storage: mkdir %q: %w", d, err)
		}
	}
	maxSize := opts.MaxFileSize
	if maxSize <= 0 {
		maxSize = 10 << 20 // 10 MiB default
	}
	allowed := make(map[string]bool)
	if len(opts.AllowedMIMETypes) == 0 {
		for _, m := range []string{
			"text/plain",
			"text/csv",
			"text/markdown",
			"application/json",
			"application/pdf",
			"image/png",
			"image/jpeg",
			"image/gif",
			"image/svg+xml",
		} {
			allowed[m] = true
		}
	} else {
		for _, m := range opts.AllowedMIMETypes {
			allowed[normalizeMIME(m)] = true
		}
	}

	mounts := NewMountManager("local")
	if localDisk, err := NewLocalDisk(filepath.Join(absRoot, "disks", "local")); err == nil {
		mounts.Mount("local", localDisk)
	}
	if publicDisk, err := NewLocalDisk(filepath.Join(absRoot, "disks", "public")); err == nil {
		mounts.Mount("public", publicDisk)
	}
	memDisk := NewMemoryDisk()
	mounts.Mount("memory", memDisk)
	if casBacking, err := NewLocalDisk(filepath.Join(absRoot, "disks", "cas")); err == nil {
		mounts.Mount("cas", NewCASDisk(casBacking))
	}

	s := &Storage{
		rootDir:     absRoot,
		blobsDir:    blobsDir,
		tmpDir:      tmpDir,
		catalogPath: filepath.Join(absRoot, "catalog.json"),
		maxFileSize: maxSize,
		deduplicate: opts.Deduplicate,
		allowedMIME: allowed,
		files:       make(map[string]FileMeta),
		multiparts:  make(map[string]*multipartState),
		mounts:      mounts,
	}
	if err := s.loadCatalogLocked(); err != nil {
		return nil, err
	}
	return s, nil
}

// Mounts returns the Storage instance's multi-disk MountManager.
func (s *Storage) Mounts() *MountManager {
	return s.mounts
}

// Disk returns a named virtual Disk ("local", "public", "memory", "cas", or custom mounted disks).
func (s *Storage) Disk(name ...string) (Disk, error) {
	return s.mounts.Disk(name...)
}

func normalizeMIME(m string) string {
	mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(m))
	if err != nil || mediaType == "" {
		parts := strings.Split(m, ";")
		return strings.ToLower(strings.TrimSpace(parts[0]))
	}
	return strings.ToLower(mediaType)
}

// ExtractMultipartFilename inspects both the raw Content-Disposition header and
// FileHeader.Filename so traversal sequences ("../", "/", "\") stripped by Go's
// mime/multipart parser are explicitly detected and rejected with ErrPathTraversal.
func ExtractMultipartFilename(fh *multipart.FileHeader) (string, error) {
	if fh == nil {
		return "", ErrPathTraversal
	}
	if cd := fh.Header.Get("Content-Disposition"); cd != "" {
		if strings.Contains(cd, "..") || strings.Contains(cd, `filename="/`) || strings.Contains(cd, `filename="\`) {
			return "", ErrPathTraversal
		}
		_, params, err := mime.ParseMediaType(cd)
		if err == nil {
			if rawName, ok := params["filename"]; ok && rawName != "" {
				return SanitizeFilename(rawName)
			}
		}
	}
	return SanitizeFilename(fh.Filename)
}

// SanitizeFilename validates an uploaded filename and rejects traversal attempts,
// directory separators, control characters, and hidden dot-files.
func SanitizeFilename(name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || strings.ContainsRune(trimmed, '\x00') {
		return "", ErrPathTraversal
	}
	if strings.Contains(trimmed, "..") || strings.ContainsAny(trimmed, `/\`) {
		return "", ErrPathTraversal
	}
	base := filepath.Base(trimmed)
	if base == "." || base == ".." || base != trimmed || strings.HasPrefix(base, ".") {
		return "", ErrPathTraversal
	}
	for _, r := range base {
		if r < 32 || r == 127 {
			return "", ErrPathTraversal
		}
	}
	if len(base) > 180 {
		return "", ErrPathTraversal
	}
	return base, nil
}

func (s *Storage) safeBlobPath(storedName string) (string, error) {
	if storedName == "" || strings.Contains(storedName, "..") || strings.ContainsAny(storedName, `/\`) {
		return "", ErrPathTraversal
	}
	full := filepath.Join(s.blobsDir, storedName)
	rel, err := filepath.Rel(s.blobsDir, full)
	if err != nil || strings.HasPrefix(rel, "..") || rel == "." {
		return "", ErrPathTraversal
	}
	return full, nil
}

func (s *Storage) loadCatalogLocked() error {
	raw, err := os.ReadFile(s.catalogPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var list []FileMeta
	if err := json.Unmarshal(raw, &list); err != nil {
		return err
	}
	for _, fm := range list {
		s.files[fm.ID] = fm
	}
	return nil
}

func (s *Storage) persistCatalogLocked() error {
	list := make([]FileMeta, 0, len(s.files))
	for _, fm := range s.files {
		list = append(list, fm)
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].CreatedAt.Before(list[j].CreatedAt)
	})
	encoded, err := json.Marshal(list)
	if err != nil {
		return err
	}
	tmp := s.catalogPath + ".tmp"
	if err := os.WriteFile(tmp, encoded, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.catalogPath)
}

func newFileID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "fil_" + hex.EncodeToString(b[:])
}

// Put streams content from r into a temporary file, enforces MaxFileSize and MIME
// allowlist checks, computes the SHA-256 digest, atomically moves the blob into
// place, and records durable metadata. If any error or interruption occurs, the
// temporary file is immediately cleaned up.
func (s *Storage) Put(ctx context.Context, ownerID, originalFilename string, r io.Reader, attrs map[string]string) (FileMeta, error) {
	if err := ctx.Err(); err != nil {
		return FileMeta{}, err
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return FileMeta{}, ErrAccessDenied
	}
	cleanName, err := SanitizeFilename(originalFilename)
	if err != nil {
		return FileMeta{}, err
	}

	fileID := newFileID()
	tmpPath := filepath.Join(s.tmpDir, fileID+".upload.tmp")
	tmpFile, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return FileMeta{}, err
	}
	cleanupTmp := func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
	}

	// Read up to first 512 bytes for content-type sniffing
	var head [512]byte
	headN, readErr := io.ReadFull(r, head[:])
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		cleanupTmp()
		return FileMeta{}, readErr
	}
	if headN == 0 {
		cleanupTmp()
		return FileMeta{}, ErrEmptyFile
	}

	detectedMIME := normalizeMIME(http.DetectContentType(head[:headN]))
	if !s.allowedMIME[detectedMIME] {
		cleanupTmp()
		return FileMeta{}, fmt.Errorf("%w: %s", ErrDisallowedMIMEType, detectedMIME)
	}

	hasher := sha256.New()
	if _, err := tmpFile.Write(head[:headN]); err != nil {
		cleanupTmp()
		return FileMeta{}, err
	}
	_, _ = hasher.Write(head[:headN])
	totalWritten := int64(headN)

	if totalWritten > s.maxFileSize {
		cleanupTmp()
		return FileMeta{}, ErrFileTooLarge
	}

	bufPtr := acquireIOBuffer()
	buf := bufPtr[:]
	defer releaseIOBuffer(bufPtr)
	for {
		if err := ctx.Err(); err != nil {
			cleanupTmp()
			return FileMeta{}, err
		}
		n, err := r.Read(buf)
		if n > 0 {
			totalWritten += int64(n)
			if totalWritten > s.maxFileSize {
				cleanupTmp()
				return FileMeta{}, ErrFileTooLarge
			}
			if _, werr := tmpFile.Write(buf[:n]); werr != nil {
				cleanupTmp()
				return FileMeta{}, werr
			}
			_, _ = hasher.Write(buf[:n])
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			cleanupTmp()
			return FileMeta{}, err
		}
	}

	if err := tmpFile.Sync(); err != nil {
		cleanupTmp()
		return FileMeta{}, err
	}
	if err := tmpFile.Close(); err != nil {
		cleanupTmp()
		return FileMeta{}, err
	}

	shaHex := hex.EncodeToString(hasher.Sum(nil))
	storedName := fileID + ".blob"
	if s.deduplicate {
		storedName = "cas_" + shaHex + ".blob"
	}
	finalPath, err := s.safeBlobPath(storedName)
	if err != nil {
		cleanupTmp()
		return FileMeta{}, err
	}

	var copiedAttrs map[string]string
	if len(attrs) > 0 {
		copiedAttrs = make(map[string]string, len(attrs))
		for k, v := range attrs {
			copiedAttrs[k] = v
		}
	}

	meta := FileMeta{
		ID:           fileID,
		OwnerID:      ownerID,
		OriginalName: cleanName,
		StoredName:   storedName,
		ContentType:  detectedMIME,
		Size:         totalWritten,
		SHA256:       shaHex,
		CreatedAt:    time.Now().UTC(),
		Attributes:   copiedAttrs,
	}
	if copiedAttrs != nil {
		meta.ProjectID = copiedAttrs["project_id"]
	}

	s.mu.Lock()
	var movedTmp bool
	if s.deduplicate {
		if _, statErr := os.Stat(finalPath); statErr == nil {
			// Content-addressed blob already exists on disk; discard duplicate temp file!
			cleanupTmp()
		} else {
			if err := os.Rename(tmpPath, finalPath); err != nil {
				s.mu.Unlock()
				cleanupTmp()
				return FileMeta{}, err
			}
			movedTmp = true
		}
	} else {
		if err := os.Rename(tmpPath, finalPath); err != nil {
			s.mu.Unlock()
			cleanupTmp()
			return FileMeta{}, err
		}
		movedTmp = true
	}

	s.files[meta.ID] = meta
	if err := s.persistCatalogLocked(); err != nil {
		delete(s.files, meta.ID)
		s.mu.Unlock()
		if movedTmp {
			_ = os.Remove(finalPath)
		}
		return FileMeta{}, err
	}
	s.mu.Unlock()

	return meta, nil
}

// OpenForUser verifies that requesterID owns fileID (or isAdmin is true) and opens the blob for reading.
func (s *Storage) OpenForUser(ctx context.Context, fileID, requesterID string, isAdmin bool) (io.ReadCloser, FileMeta, error) {
	if err := ctx.Err(); err != nil {
		return nil, FileMeta{}, err
	}
	s.mu.RLock()
	meta, ok := s.files[fileID]
	s.mu.RUnlock()
	if !ok {
		return nil, FileMeta{}, ErrFileNotFound
	}
	if requesterID == "" || (!isAdmin && meta.OwnerID != requesterID) {
		return nil, FileMeta{}, ErrAccessDenied
	}
	blobPath, err := s.safeBlobPath(meta.StoredName)
	if err != nil {
		return nil, FileMeta{}, err
	}
	f, err := os.Open(blobPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, FileMeta{}, ErrFileNotFound
		}
		return nil, FileMeta{}, err
	}
	return f, meta, nil
}

// DeleteForUser deletes a stored file and its metadata if requesterID is the owner or isAdmin is true.
func (s *Storage) DeleteForUser(ctx context.Context, fileID, requesterID string, isAdmin bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	meta, ok := s.files[fileID]
	if !ok {
		return ErrFileNotFound
	}
	if requesterID == "" || (!isAdmin && meta.OwnerID != requesterID) {
		return ErrAccessDenied
	}
	blobPath, err := s.safeBlobPath(meta.StoredName)
	if err != nil {
		return err
	}

	stillReferenced := false
	for id, other := range s.files {
		if id != fileID && other.StoredName == meta.StoredName {
			stillReferenced = true
			break
		}
	}
	if !stillReferenced {
		if err := os.Remove(blobPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	delete(s.files, fileID)
	return s.persistCatalogLocked()
}

// List returns stored FileMeta entries matching an optional filter, newest first.
func (s *Storage) List(filter func(FileMeta) bool) []FileMeta {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]FileMeta, 0, len(s.files))
	for _, fm := range s.files {
		if filter == nil || filter(fm) {
			out = append(out, fm)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out
}

// OpenByID opens a stored file by ID after external authorization (such as VerifySignedDownload) has succeeded.
func (s *Storage) OpenByID(ctx context.Context, fileID string) (io.ReadCloser, FileMeta, error) {
	if err := ctx.Err(); err != nil {
		return nil, FileMeta{}, err
	}
	s.mu.RLock()
	meta, ok := s.files[fileID]
	s.mu.RUnlock()
	if !ok {
		return nil, FileMeta{}, ErrFileNotFound
	}
	blobPath, err := s.safeBlobPath(meta.StoredName)
	if err != nil {
		return nil, FileMeta{}, err
	}
	f, err := os.Open(blobPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, FileMeta{}, ErrFileNotFound
		}
		return nil, FileMeta{}, err
	}
	return f, meta, nil
}

// SignDownloadURL generates an expiring, HMAC-SHA256 pre-signed URL for downloading fileID.
func (s *Storage) SignDownloadURL(basePath, fileID, recipientID string, ttl time.Duration, secret []byte) (string, error) {
	if len(secret) < 16 {
		return "", errors.New("storage: pre-signed URL secret must be at least 16 bytes")
	}
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	s.mu.RLock()
	_, ok := s.files[fileID]
	s.mu.RUnlock()
	if !ok {
		return "", ErrFileNotFound
	}
	expires := time.Now().UTC().Add(ttl).Unix()
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(fmt.Sprintf("rawgo-presign-v1|%s|%s|%d", fileID, recipientID, expires)))
	sig := hex.EncodeToString(mac.Sum(nil))
	sep := "?"
	if strings.Contains(basePath, "?") {
		sep = "&"
	}
	return fmt.Sprintf("%s%suid=%s&expires=%d&sig=%s", basePath, sep, url.QueryEscape(recipientID), expires, sig), nil
}

// VerifySignedDownload validates an incoming request's pre-signed download query parameters (`uid`, `expires`, `sig`)
// in constant time and verifies that fileID still exists in the catalog.
func (s *Storage) VerifySignedDownload(r *http.Request, fileID string, secret []byte) (string, bool) {
	if r == nil || len(secret) < 16 || fileID == "" {
		return "", false
	}
	s.mu.RLock()
	_, ok := s.files[fileID]
	s.mu.RUnlock()
	if !ok {
		return "", false
	}
	q := r.URL.Query()
	uid := q.Get("uid")
	expStr := q.Get("expires")
	sigHex := q.Get("sig")
	if uid == "" || expStr == "" || sigHex == "" {
		return "", false
	}
	expires, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || time.Now().UTC().Unix() > expires {
		return "", false
	}
	gotSig, err := hex.DecodeString(sigHex)
	if err != nil {
		return "", false
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(fmt.Sprintf("rawgo-presign-v1|%s|%s|%d", fileID, uid, expires)))
	expectedSig := mac.Sum(nil)
	if !hmac.Equal(gotSig, expectedSig) {
		return "", false
	}
	return uid, true
}

// ServeDownload streams a stored file to w with safe Content-Disposition, ETag, and X-Content-Type-Options headers.
func ServeDownload(w http.ResponseWriter, rc io.ReadCloser, meta FileMeta) error {
	defer rc.Close()
	w.Header().Set("Content-Type", meta.ContentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", meta.OriginalName))
	if meta.SHA256 != "" {
		w.Header().Set("ETag", fmt.Sprintf("%q", meta.SHA256))
	}
	w.WriteHeader(http.StatusOK)
	_, err := io.Copy(w, rc)
	return err
}

// ServeDownloadConditional honours If-None-Match ETag caching (`304 Not Modified`) before streaming a stored file.
func ServeDownloadConditional(w http.ResponseWriter, r *http.Request, rc io.ReadCloser, meta FileMeta) error {
	if meta.SHA256 != "" && r != nil {
		etag := fmt.Sprintf("%q", meta.SHA256)
		if strings.TrimSpace(r.Header.Get("If-None-Match")) == etag {
			_ = rc.Close()
			w.Header().Set("ETag", etag)
			w.WriteHeader(http.StatusNotModified)
			return nil
		}
	}
	return ServeDownload(w, rc, meta)
}

// InitiateMultipartUpload begins a resumable, chunked multipart upload session.
func (s *Storage) InitiateMultipartUpload(ctx context.Context, ownerID, originalFilename, declaredContentType string, attrs map[string]string) (MultipartSession, error) {
	if err := ctx.Err(); err != nil {
		return MultipartSession{}, err
	}
	if strings.TrimSpace(ownerID) == "" {
		return MultipartSession{}, ErrAccessDenied
	}
	cleanName, err := SanitizeFilename(originalFilename)
	if err != nil {
		return MultipartSession{}, err
	}
	rawID := make([]byte, 16)
	if _, err := rand.Read(rawID); err != nil {
		return MultipartSession{}, fmt.Errorf("storage: generate upload id: %w", err)
	}
	uploadID := "mpu_" + hex.EncodeToString(rawID)

	var copiedAttrs map[string]string
	if len(attrs) > 0 {
		copiedAttrs = make(map[string]string, len(attrs))
		for k, v := range attrs {
			copiedAttrs[k] = v
		}
	}
	sess := MultipartSession{
		UploadID:     uploadID,
		OwnerID:      ownerID,
		OriginalName: cleanName,
		ContentType:  declaredContentType,
		Attributes:   copiedAttrs,
		CreatedAt:    time.Now().UTC(),
	}
	s.mu.Lock()
	s.multiparts[uploadID] = &multipartState{
		session: sess,
		parts:   make(map[int]MultipartPart),
	}
	s.mu.Unlock()
	return sess, nil
}

// UploadPart uploads or replaces a numbered part (1..10000) of an active multipart upload session.
func (s *Storage) UploadPart(ctx context.Context, uploadID string, partNumber int, body io.Reader) (MultipartPart, error) {
	if err := ctx.Err(); err != nil {
		return MultipartPart{}, err
	}
	if partNumber < 1 || partNumber > 10000 {
		return MultipartPart{}, errors.New("storage: partNumber must be between 1 and 10000")
	}
	if body == nil {
		return MultipartPart{}, ErrEmptyFile
	}
	s.mu.RLock()
	_, ok := s.multiparts[uploadID]
	s.mu.RUnlock()
	if !ok {
		return MultipartPart{}, ErrFileNotFound
	}

	partName := fmt.Sprintf("part_%s_%05d.tmp", uploadID, partNumber)
	if strings.Contains(partName, "..") || strings.ContainsAny(partName, `/\`) {
		return MultipartPart{}, ErrPathTraversal
	}
	partPath := filepath.Join(s.tmpDir, partName)
	f, err := os.OpenFile(partPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return MultipartPart{}, err
	}
	hasher := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, hasher), io.LimitReader(body, s.maxFileSize+1))
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(partPath)
		return MultipartPart{}, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(partPath)
		return MultipartPart{}, closeErr
	}
	if n == 0 {
		_ = os.Remove(partPath)
		return MultipartPart{}, ErrEmptyFile
	}
	if n > s.maxFileSize {
		_ = os.Remove(partPath)
		return MultipartPart{}, ErrFileTooLarge
	}

	part := MultipartPart{
		PartNumber: partNumber,
		Size:       n,
		SHA256:     hex.EncodeToString(hasher.Sum(nil)),
		tempPath:   partPath,
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.multiparts[uploadID]
	if !ok {
		_ = os.Remove(partPath)
		return MultipartPart{}, ErrFileNotFound
	}
	st.parts[partNumber] = part
	return part, nil
}

// CompleteMultipartUpload assembles all uploaded parts in ascending PartNumber order, verifies MIME type and total size,
// and commits the final file into the Storage catalog (honoring Options.Deduplicate when enabled).
func (s *Storage) CompleteMultipartUpload(ctx context.Context, uploadID string) (FileMeta, error) {
	if err := ctx.Err(); err != nil {
		return FileMeta{}, err
	}
	s.mu.Lock()
	st, ok := s.multiparts[uploadID]
	if !ok {
		s.mu.Unlock()
		return FileMeta{}, ErrFileNotFound
	}
	if len(st.parts) == 0 {
		s.mu.Unlock()
		return FileMeta{}, ErrEmptyFile
	}
	partNums := make([]int, 0, len(st.parts))
	for pn := range st.parts {
		partNums = append(partNums, pn)
	}
	sort.Ints(partNums)
	parts := make([]MultipartPart, 0, len(partNums))
	for _, pn := range partNums {
		parts = append(parts, st.parts[pn])
	}
	sess := st.session
	delete(s.multiparts, uploadID)
	s.mu.Unlock()

	defer func() {
		for _, p := range parts {
			_ = os.Remove(p.tempPath)
		}
	}()

	readers := make([]io.Reader, 0, len(parts))
	closers := make([]io.Closer, 0, len(parts))
	defer func() {
		for _, c := range closers {
			_ = c.Close()
		}
	}()
	for _, p := range parts {
		f, err := os.Open(p.tempPath)
		if err != nil {
			return FileMeta{}, err
		}
		readers = append(readers, f)
		closers = append(closers, f)
	}

	return s.Put(ctx, sess.OwnerID, sess.OriginalName, io.MultiReader(readers...), sess.Attributes)
}

// AbortMultipartUpload cancels an active multipart session and deletes all uploaded part temp files.
func (s *Storage) AbortMultipartUpload(ctx context.Context, uploadID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	st, ok := s.multiparts[uploadID]
	if !ok {
		s.mu.Unlock()
		return ErrFileNotFound
	}
	parts := make([]MultipartPart, 0, len(st.parts))
	for _, p := range st.parts {
		parts = append(parts, p)
	}
	delete(s.multiparts, uploadID)
	s.mu.Unlock()

	for _, p := range parts {
		_ = os.Remove(p.tempPath)
	}
	return nil
}

// SignUploadURL generates an expiring, HMAC-SHA256 pre-signed URL for direct HTTP PUT uploads.
func (s *Storage) SignUploadURL(basePath, ownerID, filename, contentType string, maxBytes int64, ttl time.Duration, secret []byte) (string, error) {
	if len(secret) < 16 {
		return "", errors.New("storage: pre-signed URL secret must be at least 16 bytes")
	}
	if strings.TrimSpace(ownerID) == "" {
		return "", ErrAccessDenied
	}
	cleanName, err := SanitizeFilename(filename)
	if err != nil {
		return "", err
	}
	if maxBytes <= 0 || maxBytes > s.maxFileSize {
		maxBytes = s.maxFileSize
	}
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	expires := time.Now().UTC().Add(ttl).Unix()
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(fmt.Sprintf("rawgo-presign-put-v1|%s|%s|%s|%d|%d", ownerID, cleanName, contentType, maxBytes, expires)))
	sig := hex.EncodeToString(mac.Sum(nil))
	sep := "?"
	if strings.Contains(basePath, "?") {
		sep = "&"
	}
	return fmt.Sprintf("%s%suid=%s&name=%s&ct=%s&max=%d&expires=%d&sig=%s",
		basePath,
		sep,
		url.QueryEscape(ownerID),
		url.QueryEscape(cleanName),
		url.QueryEscape(contentType),
		maxBytes,
		expires,
		sig,
	), nil
}

// VerifySignedUpload validates an incoming pre-signed HTTP PUT request in constant time.
func (s *Storage) VerifySignedUpload(r *http.Request, secret []byte) (SignedUploadGrant, bool) {
	if r == nil || len(secret) < 16 {
		return SignedUploadGrant{}, false
	}
	q := r.URL.Query()
	uid := q.Get("uid")
	name := q.Get("name")
	ct := q.Get("ct")
	maxStr := q.Get("max")
	expStr := q.Get("expires")
	sigHex := q.Get("sig")
	if uid == "" || name == "" || maxStr == "" || expStr == "" || sigHex == "" {
		return SignedUploadGrant{}, false
	}
	maxBytes, err := strconv.ParseInt(maxStr, 10, 64)
	if err != nil || maxBytes <= 0 {
		return SignedUploadGrant{}, false
	}
	expires, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || time.Now().UTC().Unix() > expires {
		return SignedUploadGrant{}, false
	}
	gotSig, err := hex.DecodeString(sigHex)
	if err != nil {
		return SignedUploadGrant{}, false
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(fmt.Sprintf("rawgo-presign-put-v1|%s|%s|%s|%d|%d", uid, name, ct, maxBytes, expires)))
	if !hmac.Equal(gotSig, mac.Sum(nil)) {
		return SignedUploadGrant{}, false
	}
	return SignedUploadGrant{
		OwnerID:     uid,
		Filename:    name,
		ContentType: ct,
		MaxBytes:    maxBytes,
		ExpiresUnix: expires,
	}, true
}

type signedMaxBytesReader struct {
	r         io.Reader
	remaining int64
}

func (sr *signedMaxBytesReader) Read(p []byte) (int, error) {
	if sr.remaining <= 0 {
		var probe [1]byte
		n, err := sr.r.Read(probe[:])
		if n > 0 {
			return 0, ErrFileTooLarge
		}
		return 0, err
	}
	if int64(len(p)) > sr.remaining {
		p = p[:sr.remaining]
	}
	n, err := sr.r.Read(p)
	sr.remaining -= int64(n)
	return n, err
}

// SignedUploadHandler returns an http.HandlerFunc that verifies pre-signed HTTP PUT upload URLs, enforces
// the signed MaxBytes and ContentType constraints, streams the uploaded file into Storage without full-file
// RAM buffering, and responds with 201 Created JSON.
func (s *Storage) SignedUploadHandler(secret []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut && r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		grant, ok := s.VerifySignedUpload(r, secret)
		if !ok {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.ContentLength > grant.MaxBytes {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		streamReader := &signedMaxBytesReader{
			r:         r.Body,
			remaining: grant.MaxBytes,
		}
		meta, err := s.Put(r.Context(), grant.OwnerID, grant.Filename, streamReader, nil)
		if err != nil {
			switch {
			case errors.Is(err, ErrFileTooLarge):
				w.WriteHeader(http.StatusRequestEntityTooLarge)
			case errors.Is(err, ErrDisallowedMIMEType), errors.Is(err, ErrEmptyFile), errors.Is(err, ErrPathTraversal):
				w.WriteHeader(http.StatusBadRequest)
			default:
				w.WriteHeader(http.StatusInternalServerError)
			}
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(meta)
	}
}
