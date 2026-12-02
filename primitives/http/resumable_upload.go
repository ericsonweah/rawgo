package rawhttp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// TusProtocolVersion is the canonical TUS resumable upload protocol version implemented by ResumableUploadServer.
	TusProtocolVersion = "1.0.0"

	HeaderTusResumable        = "Tus-Resumable"
	HeaderTusVersion          = "Tus-Version"
	HeaderTusExtension        = "Tus-Extension"
	HeaderTusMaxSize          = "Tus-Max-Size"
	HeaderTusChecksumAlg      = "Tus-Checksum-Algorithm"
	HeaderUploadLength        = "Upload-Length"
	HeaderUploadOffset        = "Upload-Offset"
	HeaderUploadMetadata      = "Upload-Metadata"
	HeaderUploadChecksum      = "Upload-Checksum"
	HeaderUploadExpires       = "Upload-Expires"
	MediaTypeTusOffsetStream  = "application/offset+octet-stream"
	StatusTusChecksumMismatch = 460
)

var tusChunkPool = sync.Pool{
	New: func() any {
		buf := make([]byte, 32*1024)
		return &buf
	},
}

// CompletedUpload describes a finalized TUS 1.0.0 resumable upload delivered to OnComplete.
type CompletedUpload struct {
	ID          string            `json:"id"`
	Size        int64             `json:"size"`
	FilePath    string            `json:"file_path"`
	Metadata    map[string]string `json:"metadata,omitempty"`
	CompletedAt time.Time         `json:"completed_at"`
}

// ResumableUploadConfig configures a TUS 1.0.0 streaming resumable upload server.
type ResumableUploadConfig struct {
	StorageDir     string
	BasePath       string // e.g. "/files" or "/_packs/protocol/uploads"
	MaxUploadBytes int64  // default 1 GiB
	MaxChunkBytes  int64  // default 64 MiB per PATCH request
	SessionTTL     time.Duration
	SyncChunks     bool
	OnComplete     func(ctx context.Context, upload CompletedUpload) error
}

type tusUploadMeta struct {
	ID            string            `json:"id"`
	Length        int64             `json:"length"`
	RawMetadata   string            `json:"raw_metadata,omitempty"`
	Metadata      map[string]string `json:"metadata,omitempty"`
	CreatedAt     time.Time         `json:"created_at"`
	ExpiresAt     time.Time         `json:"expires_at"`
	Completed     bool              `json:"completed"`
}

// ResumableUploadServer implements TUS 1.0.0 (creation, creation-with-upload, checksum, expiration, termination)
// with zero full-payload heap buffering and atomic file truncation rollback on SHA-256 chunk mismatch.
type ResumableUploadServer struct {
	cfg     ResumableUploadConfig
	locksMu sync.Mutex
	locks   map[string]*sync.Mutex
}

// NewResumableUploadServer constructs a TUS 1.0.0 ResumableUploadServer rooted at cfg.StorageDir.
func NewResumableUploadServer(cfg ResumableUploadConfig) (*ResumableUploadServer, error) {
	if strings.TrimSpace(cfg.StorageDir) == "" {
		return nil, errors.New("rawhttp: ResumableUploadConfig.StorageDir is required")
	}
	if err := os.MkdirAll(cfg.StorageDir, 0o755); err != nil {
		return nil, fmt.Errorf("rawhttp: mkdir StorageDir: %w", err)
	}
	if cfg.MaxUploadBytes <= 0 {
		cfg.MaxUploadBytes = 1 << 30 // 1 GiB
	}
	if cfg.MaxChunkBytes <= 0 {
		cfg.MaxChunkBytes = 64 << 20 // 64 MiB
	}
	if cfg.SessionTTL <= 0 {
		cfg.SessionTTL = 24 * time.Hour
	}
	cfg.BasePath = "/" + strings.Trim(strings.TrimSpace(cfg.BasePath), "/")
	if cfg.BasePath == "/" {
		cfg.BasePath = "/uploads"
	}

	return &ResumableUploadServer{
		cfg:   cfg,
		locks: make(map[string]*sync.Mutex),
	}, nil
}

func (s *ResumableUploadServer) uploadMutex(id string) *sync.Mutex {
	s.locksMu.Lock()
	defer s.locksMu.Unlock()
	m, ok := s.locks[id]
	if !ok {
		m = &sync.Mutex{}
		s.locks[id] = m
	}
	return m
}

func (s *ResumableUploadServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set(HeaderTusResumable, TusProtocolVersion)
	w.Header().Set("X-Content-Type-Options", "nosniff")

	if r.Method == http.MethodOptions {
		w.Header().Set(HeaderTusVersion, TusProtocolVersion)
		w.Header().Set(HeaderTusExtension, "creation,creation-with-upload,checksum,expiration,termination")
		w.Header().Set(HeaderTusChecksumAlg, "sha256")
		w.Header().Set(HeaderTusMaxSize, strconv.FormatInt(s.cfg.MaxUploadBytes, 10))
		w.WriteHeader(http.StatusNoContent)
		return
	}

	if strings.TrimSpace(r.Header.Get(HeaderTusResumable)) != TusProtocolVersion {
		w.Header().Set(HeaderTusVersion, TusProtocolVersion)
		_ = WriteProblem(w, r, ProblemDetails{
			Status: http.StatusPreconditionFailed,
			Title:  "Precondition Failed",
			Code:   "tus_version_unsupported",
			Detail: "Missing or unsupported Tus-Resumable version header (expected 1.0.0).",
		})
		return
	}

	uploadID := s.extractUploadID(r.URL.Path)
	switch r.Method {
	case http.MethodPost:
		if uploadID != "" {
			_ = WriteProblem(w, r, ProblemDetails{
				Status: http.StatusMethodNotAllowed,
				Title:  "Method Not Allowed",
				Code:   "method_not_allowed",
				Detail: "POST must target the collection base path to create an upload.",
			})
			return
		}
		s.handleCreate(w, r)

	case http.MethodHead:
		if !isSafeUploadID(uploadID) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		s.handleHead(w, r, uploadID)

	case http.MethodPatch:
		if !isSafeUploadID(uploadID) {
			_ = WriteProblem(w, r, ProblemDetails{Status: http.StatusNotFound, Title: "Not Found", Code: "upload_not_found"})
			return
		}
		s.handlePatch(w, r, uploadID)

	case http.MethodDelete:
		if !isSafeUploadID(uploadID) {
			_ = WriteProblem(w, r, ProblemDetails{Status: http.StatusNotFound, Title: "Not Found", Code: "upload_not_found"})
			return
		}
		s.handleDelete(w, r, uploadID)

	default:
		w.Header().Set("Allow", "OPTIONS, POST, HEAD, PATCH, DELETE")
		_ = WriteProblem(w, r, ProblemDetails{
			Status: http.StatusMethodNotAllowed,
			Title:  "Method Not Allowed",
			Code:   "method_not_allowed",
		})
	}
}

func (s *ResumableUploadServer) handleCreate(w http.ResponseWriter, r *http.Request) {
	lenStr := strings.TrimSpace(r.Header.Get(HeaderUploadLength))
	if lenStr == "" {
		_ = WriteProblem(w, r, ProblemDetails{
			Status: http.StatusBadRequest,
			Title:  "Bad Request",
			Code:   "upload_length_missing",
			Detail: "Upload-Length header is required.",
		})
		return
	}
	totalLen, err := strconv.ParseInt(lenStr, 10, 64)
	if err != nil || totalLen < 0 {
		_ = WriteProblem(w, r, ProblemDetails{
			Status: http.StatusBadRequest,
			Title:  "Bad Request",
			Code:   "upload_length_invalid",
			Detail: "Upload-Length must be a non-negative integer.",
		})
		return
	}
	if totalLen > s.cfg.MaxUploadBytes {
		_ = WriteProblem(w, r, ProblemDetails{
			Status: http.StatusRequestEntityTooLarge,
			Title:  "Payload Too Large",
			Code:   "upload_too_large",
			Detail: fmt.Sprintf("Upload-Length %d exceeds Tus-Max-Size %d.", totalLen, s.cfg.MaxUploadBytes),
		})
		return
	}

	rawMeta := strings.TrimSpace(r.Header.Get(HeaderUploadMetadata))
	parsedMeta, err := parseTusMetadata(rawMeta)
	if err != nil {
		_ = WriteProblem(w, r, ProblemDetails{
			Status: http.StatusBadRequest,
			Title:  "Bad Request",
			Code:   "upload_metadata_invalid",
			Detail: err.Error(),
		})
		return
	}

	var idBytes [16]byte
	_, _ = rand.Read(idBytes[:])
	id := "upl_" + hex.EncodeToString(idBytes[:])
	now := time.Now().UTC()
	meta := tusUploadMeta{
		ID:          id,
		Length:      totalLen,
		RawMetadata: rawMeta,
		Metadata:    parsedMeta,
		CreatedAt:   now,
		ExpiresAt:   now.Add(s.cfg.SessionTTL),
	}

	f, err := os.OpenFile(s.dataPath(id), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		_ = WriteError(w, r, err)
		return
	}
	_ = f.Close()

	if err := s.writeMetaAtomic(meta); err != nil {
		_ = os.Remove(s.dataPath(id))
		_ = WriteError(w, r, err)
		return
	}

	var written int64
	// Optional creation-with-upload inline initial chunk
	ct := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0]))
	if ct == MediaTypeTusOffsetStream && r.Body != nil && r.Body != http.NoBody {
		var ok bool
		written, ok = s.appendChunkLocked(w, r, &meta, 0)
		if !ok {
			return
		}
	} else if totalLen == 0 {
		_ = s.finalizeIfComplete(r.Context(), &meta, 0)
	}

	w.Header().Set("Location", s.cfg.BasePath+"/"+id)
	w.Header().Set(HeaderUploadOffset, strconv.FormatInt(written, 10))
	w.Header().Set(HeaderUploadExpires, meta.ExpiresAt.Format(http.TimeFormat))
	w.WriteHeader(http.StatusCreated)
}

func (s *ResumableUploadServer) handleHead(w http.ResponseWriter, _ *http.Request, id string) {
	mu := s.uploadMutex(id)
	mu.Lock()
	defer mu.Unlock()

	meta, stat, err := s.loadMetaAndStat(id)
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	SetNoStore(w)
	w.Header().Set(HeaderUploadOffset, strconv.FormatInt(stat.Size(), 10))
	w.Header().Set(HeaderUploadLength, strconv.FormatInt(meta.Length, 10))
	if meta.RawMetadata != "" {
		w.Header().Set(HeaderUploadMetadata, meta.RawMetadata)
	}
	w.Header().Set(HeaderUploadExpires, meta.ExpiresAt.Format(http.TimeFormat))
	w.WriteHeader(http.StatusOK)
}

func (s *ResumableUploadServer) handlePatch(w http.ResponseWriter, r *http.Request, id string) {
	ct := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0]))
	if ct != MediaTypeTusOffsetStream {
		_ = WriteProblem(w, r, ProblemDetails{
			Status: http.StatusUnsupportedMediaType,
			Title:  "Unsupported Media Type",
			Code:   "unsupported_media_type",
			Detail: "PATCH requires Content-Type: application/offset+octet-stream.",
		})
		return
	}

	offStr := strings.TrimSpace(r.Header.Get(HeaderUploadOffset))
	clientOffset, err := strconv.ParseInt(offStr, 10, 64)
	if offStr == "" || err != nil || clientOffset < 0 {
		_ = WriteProblem(w, r, ProblemDetails{
			Status: http.StatusBadRequest,
			Title:  "Bad Request",
			Code:   "upload_offset_invalid",
			Detail: "Valid non-negative Upload-Offset header is required.",
		})
		return
	}

	mu := s.uploadMutex(id)
	mu.Lock()
	defer mu.Unlock()

	meta, stat, err := s.loadMetaAndStat(id)
	if err != nil {
		_ = WriteProblem(w, r, ProblemDetails{Status: http.StatusNotFound, Title: "Not Found", Code: "upload_not_found"})
		return
	}

	diskOffset := stat.Size()
	if clientOffset != diskOffset {
		_ = WriteProblem(w, r, ProblemDetails{
			Status: http.StatusConflict,
			Title:  "Conflict",
			Code:   "upload_offset_mismatch",
			Detail: fmt.Sprintf("Client Upload-Offset %d does not match persisted offset %d.", clientOffset, diskOffset),
		})
		return
	}

	newOffset, ok := s.appendChunkLocked(w, r, meta, diskOffset)
	if !ok {
		return
	}

	w.Header().Set(HeaderUploadOffset, strconv.FormatInt(newOffset, 10))
	w.Header().Set(HeaderUploadExpires, meta.ExpiresAt.Format(http.TimeFormat))
	w.WriteHeader(http.StatusNoContent)
}

func (s *ResumableUploadServer) appendChunkLocked(w http.ResponseWriter, r *http.Request, meta *tusUploadMeta, startOffset int64) (int64, bool) {
	expectedChecksum, hasChecksum, err := parseTusChecksumHeader(r.Header.Get(HeaderUploadChecksum))
	if err != nil {
		_ = WriteProblem(w, r, ProblemDetails{
			Status: http.StatusBadRequest,
			Title:  "Bad Request",
			Code:   "upload_checksum_invalid",
			Detail: err.Error(),
		})
		return startOffset, false
	}

	remaining := meta.Length - startOffset
	maxAllowed := min(remaining, s.cfg.MaxChunkBytes)

	f, err := os.OpenFile(s.dataPath(meta.ID), os.O_WRONLY, 0o600)
	if err != nil {
		_ = WriteError(w, r, err)
		return startOffset, false
	}
	defer func() { _ = f.Close() }()

	if _, err := f.Seek(startOffset, io.SeekStart); err != nil {
		_ = WriteError(w, r, err)
		return startOffset, false
	}

	limitedBody := http.MaxBytesReader(w, r.Body, maxAllowed)
	defer func() { _ = limitedBody.Close() }()

	hasher := sha256.New()
	dst := io.MultiWriter(f, hasher)

	bufPtr := tusChunkPool.Get().(*[]byte)
	defer tusChunkPool.Put(bufPtr)

	written, copyErr := io.CopyBuffer(dst, limitedBody, *bufPtr)
	if copyErr != nil {
		// Roll back partial torn bytes to startOffset so subsequent HEAD/PATCH resumes cleanly!
		_ = f.Truncate(startOffset)
		var maxErr *http.MaxBytesError
		if errors.As(copyErr, &maxErr) {
			_ = WriteProblem(w, r, ProblemDetails{
				Status: http.StatusRequestEntityTooLarge,
				Title:  "Payload Too Large",
				Code:   "chunk_exceeds_remaining_length",
				Detail: "Chunk size exceeds remaining Upload-Length or MaxChunkBytes.",
			})
			return startOffset, false
		}
		_ = WriteError(w, r, copyErr)
		return startOffset, false
	}

	if hasChecksum {
		actualSum := hasher.Sum(nil)
		if !hmacConstantEqual(actualSum, expectedChecksum) {
			_ = f.Truncate(startOffset)
			_ = WriteProblem(w, r, ProblemDetails{
				Status: StatusTusChecksumMismatch,
				Title:  "Checksum Mismatch",
				Code:   "upload_checksum_mismatch",
				Detail: "Uploaded chunk SHA-256 digest did not match Upload-Checksum header.",
			})
			return startOffset, false
		}
	}

	if s.cfg.SyncChunks {
		if err := f.Sync(); err != nil {
			_ = WriteError(w, r, err)
			return startOffset, false
		}
	}

	newOffset := startOffset + written
	if err := s.finalizeIfComplete(r.Context(), meta, newOffset); err != nil {
		_ = WriteError(w, r, err)
		return newOffset, false
	}
	return newOffset, true
}

func hmacConstantEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	var diff byte
	for i := range a {
		diff |= a[i] ^ b[i]
	}
	return diff == 0
}

func (s *ResumableUploadServer) finalizeIfComplete(ctx context.Context, meta *tusUploadMeta, offset int64) error {
	if offset != meta.Length || meta.Completed {
		return nil
	}
	meta.Completed = true
	if err := s.writeMetaAtomic(*meta); err != nil {
		return err
	}
	if s.cfg.OnComplete != nil {
		return s.cfg.OnComplete(ctx, CompletedUpload{
			ID:          meta.ID,
			Size:        meta.Length,
			FilePath:    s.dataPath(meta.ID),
			Metadata:    meta.Metadata,
			CompletedAt: time.Now().UTC(),
		})
	}
	return nil
}

func (s *ResumableUploadServer) handleDelete(w http.ResponseWriter, _ *http.Request, id string) {
	mu := s.uploadMutex(id)
	mu.Lock()
	defer mu.Unlock()

	if _, _, err := s.loadMetaAndStat(id); err != nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	_ = os.Remove(s.dataPath(id))
	_ = os.Remove(s.metaPath(id))
	w.WriteHeader(http.StatusNoContent)
}

func (s *ResumableUploadServer) extractUploadID(reqPath string) string {
	trimmed := "/" + strings.Trim(reqPath, "/")
	if trimmed == s.cfg.BasePath {
		return ""
	}
	prefix := s.cfg.BasePath + "/"
	if strings.HasPrefix(trimmed, prefix) {
		return strings.TrimPrefix(trimmed, prefix)
	}
	// Fallback when mounted via MountStrip
	base := pathBaseSegment(trimmed)
	if strings.HasPrefix(base, "upl_") {
		return base
	}
	return ""
}

func pathBaseSegment(p string) string {
	idx := strings.LastIndexByte(p, '/')
	if idx < 0 {
		return p
	}
	return p[idx+1:]
}

func isSafeUploadID(id string) bool {
	if len(id) < 8 || len(id) > 80 || !strings.HasPrefix(id, "upl_") {
		return false
	}
	for i := 4; i < len(id); i++ {
		c := id[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func (s *ResumableUploadServer) dataPath(id string) string {
	return filepath.Join(s.cfg.StorageDir, id+".part")
}

func (s *ResumableUploadServer) metaPath(id string) string {
	return filepath.Join(s.cfg.StorageDir, id+".meta.json")
}

func (s *ResumableUploadServer) writeMetaAtomic(meta tusUploadMeta) error {
	raw, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	tmp := s.metaPath(meta.ID) + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.metaPath(meta.ID))
}

func (s *ResumableUploadServer) loadMetaAndStat(id string) (*tusUploadMeta, os.FileInfo, error) {
	metaBytes, err := os.ReadFile(s.metaPath(id))
	if err != nil {
		return nil, nil, err
	}
	var meta tusUploadMeta
	if err := json.Unmarshal(metaBytes, &meta); err != nil {
		return nil, nil, err
	}
	if !meta.ExpiresAt.IsZero() && time.Now().UTC().After(meta.ExpiresAt) {
		return nil, nil, os.ErrNotExist
	}
	stat, err := os.Stat(s.dataPath(id))
	if err != nil {
		return nil, nil, err
	}
	return &meta, stat, nil
}

func parseTusMetadata(raw string) (map[string]string, error) {
	if raw == "" {
		return nil, nil
	}
	out := make(map[string]string)
	for _, pair := range strings.Split(raw, ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		fields := strings.Fields(pair)
		if len(fields) == 0 || len(fields) > 2 {
			return nil, fmt.Errorf("malformed Upload-Metadata entry %q", pair)
		}
		key := fields[0]
		for i := 0; i < len(key); i++ {
			if key[i] <= 32 || key[i] > 126 || key[i] == ',' {
				return nil, fmt.Errorf("invalid Upload-Metadata key %q", key)
			}
		}
		if len(fields) == 1 {
			out[key] = ""
			continue
		}
		decoded, err := base64.StdEncoding.DecodeString(fields[1])
		if err != nil {
			return nil, fmt.Errorf("invalid base64 value for Upload-Metadata key %q: %w", key, err)
		}
		out[key] = string(decoded)
	}
	return out, nil
}

func parseTusChecksumHeader(raw string) ([]byte, bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, false, nil
	}
	fields := strings.Fields(raw)
	if len(fields) != 2 {
		return nil, false, errors.New("Upload-Checksum must have format '<algorithm> <base64>'")
	}
	if !strings.EqualFold(fields[0], "sha256") {
		return nil, false, fmt.Errorf("unsupported Upload-Checksum algorithm %q (supported: sha256)", fields[0])
	}
	sum, err := base64.StdEncoding.DecodeString(fields[1])
	if err != nil || len(sum) != sha256.Size {
		return nil, false, errors.New("invalid base64 SHA-256 digest in Upload-Checksum")
	}
	return sum, true, nil
}
