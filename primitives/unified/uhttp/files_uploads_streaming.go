package uhttp

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// StaticFileOptions configures static and embedded asset serving.
type StaticFileOptions struct {
	IndexFile             string
	CacheControl          string
	AllowHiddenFiles      bool
	AllowDirectoryListing bool
	FollowOutsideSymlinks bool
	NotFoundHandler       http.Handler
}

type staticServer struct {
	fsys    fs.FS
	osRoot  string
	opts    StaticFileOptions
}

// NewStaticServer creates an http.Handler that serves static files from any fs.FS
// (including embed.FS) with path-traversal protection, hidden-file blocking,
// ETag generation, conditional request evaluation, and byte-range support.
func NewStaticServer(fsys fs.FS, opts ...StaticFileOptions) http.Handler {
	var o StaticFileOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	if o.IndexFile == "" {
		o.IndexFile = "index.html"
	}
	if o.CacheControl == "" {
		o.CacheControl = "public, max-age=3600"
	}
	return &staticServer{
		fsys: fsys,
		opts: o,
	}
}

// NewOSStaticServer creates an http.Handler that serves static files from an OS directory
// using os.Root to confine file opens, including concurrent symlink changes.
// Absolute symlinks are rejected unless FollowOutsideSymlinks is explicitly true.
func NewOSStaticServer(rootDir string, opts ...StaticFileOptions) (http.Handler, error) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, fmt.Errorf("rawhttp: resolve static root %q: %w", rootDir, err)
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return nil, fmt.Errorf("rawhttp: eval symlinks for static root %q: %w", rootDir, err)
	}
	info, err := os.Stat(realRoot)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("rawhttp: static root %q is not a valid directory", rootDir)
	}
	var o StaticFileOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	if o.IndexFile == "" {
		o.IndexFile = "index.html"
	}
	if o.CacheControl == "" {
		o.CacheControl = "public, max-age=3600"
	}
	return &staticServer{
		fsys:   os.DirFS(realRoot),
		osRoot: realRoot,
		opts:   o,
	}, nil
}

func (s *staticServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		_ = WriteProblem(w, r, ProblemDetails{
			Status: http.StatusMethodNotAllowed,
			Title:  "Method Not Allowed",
		})
		return
	}

	rawPath := r.URL.Path
	escaped := r.URL.EscapedPath()
	if strings.IndexByte(rawPath, 0) >= 0 ||
		strings.IndexByte(rawPath, '\\') >= 0 ||
		strings.Contains(strings.ToLower(escaped), "%00") ||
		containsEncodedSlash(escaped) ||
		hasPathTraversalSegment(rawPath) {
		s.serveNotFound(w, r)
		return
	}

	// If routed via wildcard param "*filepath", prefer the wildcard suffix if present.
	relPath := strings.TrimPrefix(path.Clean("/"+rawPath), "/")
	if wc := Param(r, "filepath"); wc != "" {
		if hasPathTraversalSegment(wc) || strings.IndexByte(wc, '\\') >= 0 {
			s.serveNotFound(w, r)
			return
		}
		relPath = strings.TrimPrefix(path.Clean("/"+wc), "/")
	}
	if relPath == "" {
		relPath = "."
	}

	if !s.opts.AllowHiddenFiles && hasHiddenSegment(relPath) {
		s.serveNotFound(w, r)
		return
	}

	if !fs.ValidPath(relPath) {
		s.serveNotFound(w, r)
		return
	}

	fsys := s.fsys
	if s.osRoot != "" && !s.opts.FollowOutsideSymlinks {
		root, err := os.OpenRoot(s.osRoot)
		if err != nil {
			s.serveNotFound(w, r)
			return
		}
		defer root.Close()
		fsys = root.FS()
	}

	f, err := fsys.Open(relPath)
	if err != nil {
		s.serveNotFound(w, r)
		return
	}
	defer f.Close()

	stat, err := f.Stat()
	if err != nil {
		s.serveNotFound(w, r)
		return
	}

	if stat.IsDir() {
		indexRel := path.Join(relPath, s.opts.IndexFile)
		if relPath == "." {
			indexRel = s.opts.IndexFile
		}
		idxFile, idxErr := fsys.Open(indexRel)
		if idxErr != nil {
			if s.opts.AllowDirectoryListing {
				s.serveDirectoryListing(w, r, f, relPath)
				return
			}
			s.serveNotFound(w, r)
			return
		}
		defer idxFile.Close()
		idxStat, statErr := idxFile.Stat()
		if statErr != nil || idxStat.IsDir() {
			s.serveNotFound(w, r)
			return
		}
		f = idxFile
		stat = idxStat
	}

	rs, ok := f.(io.ReadSeeker)
	if !ok {
		data, err := io.ReadAll(f)
		if err != nil {
			s.serveNotFound(w, r)
			return
		}
		rs = strings.NewReader(string(data))
	}

	etag := fmt.Sprintf(`"%x-%x"`, stat.ModTime().UTC().UnixNano(), stat.Size())
	w.Header().Set("ETag", etag)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if s.opts.CacheControl != "" {
		w.Header().Set("Cache-Control", s.opts.CacheControl)
	}
	if CheckConditional(w, r, etag, stat.ModTime()) {
		return
	}

	http.ServeContent(w, r, stat.Name(), stat.ModTime(), rs)
}

func (s *staticServer) serveDirectoryListing(w http.ResponseWriter, r *http.Request, dirFile fs.File, relPath string) {
	rd, ok := dirFile.(fs.ReadDirFile)
	if !ok {
		s.serveNotFound(w, r)
		return
	}
	entries, err := rd.ReadDir(-1)
	if err != nil {
		s.serveNotFound(w, r)
		return
	}
	var names []string
	for _, e := range entries {
		name := e.Name()
		if !s.opts.AllowHiddenFiles && strings.HasPrefix(name, ".") {
			continue
		}
		if e.IsDir() {
			name += "/"
		}
		names = append(names, name)
	}
	_ = JSON(w, http.StatusOK, map[string]any{
		"directory": "/" + strings.TrimPrefix(relPath, "."),
		"entries":   names,
	})
}

func (s *staticServer) serveNotFound(w http.ResponseWriter, r *http.Request) {
	if s.opts.NotFoundHandler != nil {
		s.opts.NotFoundHandler.ServeHTTP(w, r)
		return
	}
	_ = WriteProblem(w, r, ProblemDetails{
		Status: http.StatusNotFound,
		Title:  "Not Found",
		Detail: "Static asset not found.",
	})
}

func hasHiddenSegment(relPath string) bool {
	if relPath == "." || relPath == "" {
		return false
	}
	for _, seg := range strings.Split(relPath, "/") {
		if len(seg) > 1 && strings.HasPrefix(seg, ".") {
			return true
		}
	}
	return false
}

// SanitizeFilename strips directory paths, null bytes, control characters, quotes,
// and leading dots from an untrusted filename, returning a safe basename.
func SanitizeFilename(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = path.Base(name)
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range name {
		if r < 0x20 || r == 0x7F || r == '"' || r == '\'' || r == '/' || r == '\\' || r == ';' || r == ':' {
			b.WriteByte('_')
		} else {
			b.WriteRune(r)
		}
	}
	clean := strings.Trim(b.String(), " .")
	if clean == "" || clean == "." || clean == ".." {
		return "download.bin"
	}
	if len(clean) > 200 {
		clean = clean[:200]
	}
	return clean
}

// ServeDownload streams content as a downloadable attachment with RFC 6266 / RFC 8187
// Content-Disposition headers, conditional ETag/Last-Modified support, and byte-range support.
func ServeDownload(w http.ResponseWriter, r *http.Request, filename, contentType string, modTime time.Time, content io.ReadSeeker) {
	safeName := SanitizeFilename(filename)
	escapedUTF8 := url.PathEscape(safeName)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename=%q; filename*=UTF-8''%s`, safeName, escapedUTF8))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if contentType != "" {
		w.Header().Set("Content-Type", SanitizeHeaderValue(contentType))
	}
	var chunkTimeout time.Duration
	if r != nil {
		if srv, ok := ServerFromContext(r.Context()); ok {
			if srv.cfg.ReleaseSlotOnStream {
				ReleaseUnarySlot(w)
			}
			chunkTimeout = srv.cfg.StreamChunkWriteTimeout
			if chunkTimeout <= 0 {
				chunkTimeout = srv.cfg.WriteTimeout
			}
		}
	}
	if chunkTimeout > 0 {
		dw := &deadlineExtendingResponseWriter{
			ResponseWriter: w,
			rc:             http.NewResponseController(w),
			chunkTimeout:   chunkTimeout,
		}
		http.ServeContent(dw, r, safeName, modTime, content)
		return
	}
	http.ServeContent(w, r, safeName, modTime, content)
}

type deadlineExtendingResponseWriter struct {
	http.ResponseWriter
	rc           *http.ResponseController
	chunkTimeout time.Duration
}

func (d *deadlineExtendingResponseWriter) Unwrap() http.ResponseWriter {
	return d.ResponseWriter
}

func (d *deadlineExtendingResponseWriter) Write(p []byte) (int, error) {
	if d.chunkTimeout > 0 {
		_ = d.rc.SetWriteDeadline(time.Now().Add(d.chunkTimeout))
	}
	return d.ResponseWriter.Write(p)
}

// UploadConfig defines security and resource limits for multipart file uploads.
type UploadConfig struct {
	MaxTotalBytes    int64
	MaxMemoryBytes   int64
	MaxFileBytes     int64
	MaxFiles         int
	MaxFields        int
	AllowedMIMETypes []string // Checked against detected content, never trusted client metadata.
}

// DefaultUploadConfig returns conservative production defaults for multipart uploads.
func DefaultUploadConfig() UploadConfig {
	return UploadConfig{
		MaxTotalBytes:  10 << 20, // 10 MiB total request ceiling
		MaxMemoryBytes: 2 << 20,  // 2 MiB in-memory buffer before temp file spill
		MaxFileBytes:   5 << 20,  // 5 MiB per individual file
		MaxFiles:       10,
		MaxFields:      64,
	}
}

// UploadedFile holds metadata and content access for a validated multipart file part.
type UploadedFile struct {
	FieldName    string
	OriginalName string
	SafeFilename string
	Size         int64
	HeaderMIME   string
	SniffedMIME  string
	header       *multipart.FileHeader
}

// Open opens a reader for the uploaded file part.
func (uf *UploadedFile) Open() (multipart.File, error) {
	if uf == nil || uf.header == nil {
		return nil, errors.New("rawhttp: nil UploadedFile")
	}
	return uf.header.Open()
}

// ReadAll reads the entire uploaded file into memory (bounded by the validated Size).
func (uf *UploadedFile) ReadAll() ([]byte, error) {
	f, err := uf.Open()
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, uf.Size+1))
}

// SaveTo publishes a complete upload in destDir using a sanitized filename.
// It syncs and closes a private temporary file before renaming it over the destination;
// existing symlinks and hardlinks are replaced, never written through. Failed copies
// leave the destination intact. The caller owns destDir and its parent directories.
// Atomic replacement follows os.Rename's platform guarantees; directory-entry
// durability across power loss is not promised.
func (uf *UploadedFile) SaveTo(destDir, customName string) (string, error) {
	if uf == nil || uf.header == nil {
		return "", errors.New("rawhttp: nil UploadedFile")
	}
	if uf.Size < 0 {
		return "", ErrUploadLimitReached
	}
	absDir, err := filepath.Abs(destDir)
	if err != nil {
		return "", err
	}
	name := uf.SafeFilename
	if strings.TrimSpace(customName) != "" {
		name = SanitizeFilename(customName)
	}
	if name != SanitizeFilename(name) {
		return "", ErrPathTraversal
	}
	target := filepath.Join(absDir, name)
	rel, err := filepath.Rel(absDir, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", ErrPathTraversal
	}

	src, err := uf.Open()
	if err != nil {
		return "", err
	}
	defer src.Close()

	root, err := os.OpenRoot(absDir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	tempName := ".rawgo-upload-" + rand.Text()
	dst, err := root.OpenFile(tempName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	defer func() {
		_ = dst.Close()
		_ = root.Remove(tempName)
	}()

	if _, err := io.CopyN(dst, src, uf.Size); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return "", err
	}
	if err := dst.Sync(); err != nil {
		return "", err
	}
	if err := dst.Close(); err != nil {
		return "", err
	}
	if err := root.Rename(tempName, name); err != nil {
		return "", err
	}
	return target, nil
}

// MultipartUpload holds parsed form values and validated files from a multipart/form-data request.
type MultipartUpload struct {
	Values      url.Values
	Files       map[string][]*UploadedFile
	form        *multipart.Form
	cleanupOnce sync.Once
	cleanupErr  error
}

// Cleanup removes any temporary files created on disk during multipart parsing.
// It is idempotent and also automatically registered with RegisterRequestCleanup when parsed inside Server.
func (m *MultipartUpload) Cleanup() error {
	if m == nil || m.form == nil {
		return nil
	}
	m.cleanupOnce.Do(func() {
		m.cleanupErr = m.form.RemoveAll()
	})
	return m.cleanupErr
}

// ParseMultipartUpload parses and validates a multipart/form-data request under UploadConfig limits,
// automatically registering temporary-file cleanup on request completion (and cleaning up immediately on error).
func ParseMultipartUpload(w http.ResponseWriter, r *http.Request, cfg ...UploadConfig) (*MultipartUpload, error) {
	c := DefaultUploadConfig()
	if len(cfg) > 0 {
		c = cfg[0]
		if c.MaxTotalBytes <= 0 {
			c.MaxTotalBytes = 10 << 20
		}
		if c.MaxMemoryBytes <= 0 {
			c.MaxMemoryBytes = 2 << 20
		}
	}

	if r == nil || r.Body == nil {
		return nil, ErrEmptyBody
	}
	if c.MaxTotalBytes > 0 && r.ContentLength > c.MaxTotalBytes {
		return nil, fmt.Errorf("%w: Content-Length %d exceeds %d bytes", ErrBodyTooLarge, r.ContentLength, c.MaxTotalBytes)
	}

	r.Body = http.MaxBytesReader(w, r.Body, c.MaxTotalBytes)
	if err := r.ParseMultipartForm(c.MaxMemoryBytes); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return nil, fmt.Errorf("%w: %v", ErrBodyTooLarge, err)
		}
		return nil, fmt.Errorf("rawhttp: parse multipart form: %w", err)
	}

	upload := &MultipartUpload{
		Values: make(url.Values),
		Files:  make(map[string][]*UploadedFile),
		form:   r.MultipartForm,
	}
	RegisterRequestCleanup(r, upload.Cleanup)

	if r.MultipartForm == nil {
		return upload, nil
	}

	totalFields := 0
	for k, vals := range r.MultipartForm.Value {
		totalFields += len(vals)
		if c.MaxFields > 0 && totalFields > c.MaxFields {
			_ = upload.Cleanup()
			return nil, fmt.Errorf("%w: form field count %d exceeds limit %d", ErrUploadLimitReached, totalFields, c.MaxFields)
		}
		cp := make([]string, len(vals))
		copy(cp, vals)
		upload.Values[k] = cp
	}

	allowedMIME := make(map[string]bool, len(c.AllowedMIMETypes))
	for _, mt := range c.AllowedMIMETypes {
		if clean := strings.ToLower(strings.TrimSpace(strings.Split(mt, ";")[0])); clean != "" {
			allowedMIME[clean] = true
		}
	}

	totalFiles := 0
	for field, headers := range r.MultipartForm.File {
		for _, fh := range headers {
			totalFiles++
			if c.MaxFiles > 0 && totalFiles > c.MaxFiles {
				_ = upload.Cleanup()
				return nil, fmt.Errorf("%w: file count %d exceeds limit %d", ErrUploadLimitReached, totalFiles, c.MaxFiles)
			}
			if c.MaxFileBytes > 0 && fh.Size > c.MaxFileBytes {
				_ = upload.Cleanup()
				return nil, fmt.Errorf("%w: file %q (%d bytes) exceeds per-file limit %d bytes",
					ErrUploadLimitReached, SanitizeFilename(fh.Filename), fh.Size, c.MaxFileBytes)
			}

			partFile, err := fh.Open()
			if err != nil {
				_ = upload.Cleanup()
				return nil, err
			}
			var sniffBuf [512]byte
			n, _ := io.ReadFull(partFile, sniffBuf[:])
			_ = partFile.Close()

			sniffed := strings.ToLower(strings.TrimSpace(strings.Split(http.DetectContentType(sniffBuf[:n]), ";")[0]))
			hdrMIME := strings.ToLower(strings.TrimSpace(strings.Split(fh.Header.Get("Content-Type"), ";")[0]))
			if hdrMIME == "" {
				hdrMIME = sniffed
			}

			if len(allowedMIME) > 0 {
				if !allowedMIME[sniffed] {
					_ = upload.Cleanup()
					return nil, fmt.Errorf("%w: disallowed file MIME type (header=%q, sniffed=%q)",
						ErrUnsupportedMedia, hdrMIME, sniffed)
				}
			}

			uf := &UploadedFile{
				FieldName:    field,
				OriginalName: fh.Filename,
				SafeFilename: SanitizeFilename(fh.Filename),
				Size:         fh.Size,
				HeaderMIME:   hdrMIME,
				SniffedMIME:  sniffed,
				header:       fh,
			}
			upload.Files[field] = append(upload.Files[field], uf)
		}
	}

	return upload, nil
}

// SSEEvent represents a Server-Sent Event frame.
type SSEEvent struct {
	ID    string
	Event string
	Data  string
	Retry time.Duration
}

// SSEConfig configures Server-Sent Events streaming behavior.
type SSEConfig struct {
	WriteTimeout      time.Duration
	HeartbeatInterval time.Duration
	// ReleaseUnarySlot releases the Server's unary HTTP admission slot once SSE headers
	// are flushed so long-lived event streams do not starve ordinary HTTP requests.
	ReleaseUnarySlot bool
}

// SSEStream manages an active Server-Sent Events response stream with per-write deadlines
// (preventing slow-client goroutine leaks) and cooperative server shutdown awareness.
type SSEStream struct {
	w            http.ResponseWriter
	rc           *http.ResponseController
	ctx          context.Context
	cancel       context.CancelFunc
	writeTimeout time.Duration
	mu           sync.Mutex
}

// ServeSSE initializes an SSE response stream and invokes fn(stream).
// The stream's Context() is automatically cancelled when either the client disconnects
// OR the owning rawhttp.Server begins graceful shutdown.
func ServeSSE(w http.ResponseWriter, r *http.Request, fn func(stream *SSEStream) error, cfg ...SSEConfig) error {
	if IsCommitted(w) {
		return ErrResponseCommitted
	}
	var c SSEConfig
	if len(cfg) > 0 {
		c = cfg[0]
	}
	if c.WriteTimeout <= 0 {
		c.WriteTimeout = 5 * time.Second
	}

	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Now().Add(c.WriteTimeout))

	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-store, no-cache, must-revalidate")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)

	_ = rc.Flush()
	_ = rc.SetWriteDeadline(time.Time{})

	streamCtx, cancel := context.WithCancel(r.Context())
	defer cancel()

	if srv, ok := ServerFromContext(r.Context()); ok {
		if c.ReleaseUnarySlot || srv.cfg.ReleaseSlotOnStream {
			ReleaseUnarySlot(w)
		}
		go func() {
			select {
			case <-srv.ShutdownChan():
				cancel()
			case <-streamCtx.Done():
			}
		}()
	} else if c.ReleaseUnarySlot {
		ReleaseUnarySlot(w)
	}

	stream := &SSEStream{
		w:            w,
		rc:           rc,
		ctx:          streamCtx,
		cancel:       cancel,
		writeTimeout: c.WriteTimeout,
	}

	if c.HeartbeatInterval > 0 {
		go func() {
			ticker := time.NewTicker(c.HeartbeatInterval)
			defer ticker.Stop()
			for {
				select {
				case <-streamCtx.Done():
					return
				case <-ticker.C:
					if err := stream.Comment("heartbeat"); err != nil {
						cancel()
						return
					}
				}
			}
		}()
	}

	return fn(stream)
}

// Context returns the SSEStream's cooperative context (cancelled on client disconnect or server shutdown).
func (s *SSEStream) Context() context.Context {
	return s.ctx
}

// Send writes and flushes a structured SSEEvent with a per-write deadline so slow clients
// cannot block server workers indefinitely.
func (s *SSEStream) Send(ev SSEEvent) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	var b strings.Builder
	if ev.ID != "" {
		b.WriteString("id: ")
		b.WriteString(SanitizeHeaderValue(ev.ID))
		b.WriteByte('\n')
	}
	if ev.Event != "" {
		b.WriteString("event: ")
		b.WriteString(SanitizeHeaderValue(ev.Event))
		b.WriteByte('\n')
	}
	if ev.Retry > 0 {
		b.WriteString("retry: ")
		b.WriteString(strconv.FormatInt(ev.Retry.Milliseconds(), 10))
		b.WriteByte('\n')
	}
	lines := strings.Split(strings.ReplaceAll(ev.Data, "\r\n", "\n"), "\n")
	for _, line := range lines {
		b.WriteString("data: ")
		b.WriteString(line)
		b.WriteByte('\n')
	}
	b.WriteByte('\n')

	return s.writeRaw(b.String())
}

// SendJSON marshals v as JSON and sends it as an SSEEvent.
func (s *SSEStream) SendJSON(id, event string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.Send(SSEEvent{
		ID:    id,
		Event: event,
		Data:  string(data),
	})
}

// Comment writes an SSE comment frame (": <comment>\n\n") useful for keepalive heartbeats.
func (s *SSEStream) Comment(text string) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	return s.writeRaw(": " + SanitizeHeaderValue(text) + "\n\n")
}

func (s *SSEStream) writeRaw(frame string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.writeTimeout > 0 {
		_ = s.rc.SetWriteDeadline(time.Now().Add(s.writeTimeout))
	}
	if _, err := io.WriteString(s.w, frame); err != nil {
		s.cancel()
		return err
	}
	if err := s.rc.Flush(); err != nil {
		s.cancel()
		return err
	}
	if s.writeTimeout > 0 {
		_ = s.rc.SetWriteDeadline(time.Time{})
	}
	return nil
}

// CompressionConfig configures gzip response compression.
type CompressionConfig struct {
	Level        int
	MinBytes     int
	ExcludedMIME []string
}

var gzipWriterPool = sync.Pool{
	New: func() any {
		w, _ := gzip.NewWriterLevel(io.Discard, gzip.DefaultCompression)
		return w
	},
}

// CompressionMiddleware compresses HTTP responses using gzip when negotiated by Accept-Encoding.
// It properly sets Vary: Accept-Encoding, skips HEAD / 204 / 304 / 206 / Range requests and
// binary media types, converts strong ETags to weak ETags when compressing, and preserves Flush().
func CompressionMiddleware(cfg ...CompressionConfig) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			AddVary(w.Header(), "Accept-Encoding")

			if r.Method == http.MethodHead ||
				r.Header.Get("Range") != "" ||
				r.Header.Get("Upgrade") != "" ||
				!acceptsGzipEncoding(r.Header.Get("Accept-Encoding")) {
				next.ServeHTTP(w, r)
				return
			}

			cw := &compressResponseWriter{
				ResponseWriter: w,
				status:         http.StatusOK,
			}
			defer cw.Close()

			next.ServeHTTP(cw, r)
		})
	}
}

func acceptsGzipEncoding(hdr string) bool {
	if strings.TrimSpace(hdr) == "" {
		return false
	}
	for _, part := range strings.Split(hdr, ",") {
		segments := strings.Split(strings.TrimSpace(part), ";")
		enc := strings.ToLower(strings.TrimSpace(segments[0]))
		if enc != "gzip" && enc != "*" {
			continue
		}
		q := 1.0
		for _, param := range segments[1:] {
			kv := strings.SplitN(strings.TrimSpace(param), "=", 2)
			if len(kv) == 2 && strings.EqualFold(strings.TrimSpace(kv[0]), "q") {
				if val, err := strconv.ParseFloat(strings.TrimSpace(kv[1]), 64); err == nil {
					q = val
				}
			}
		}
		if q > 0 {
			return true
		}
	}
	return false
}

type compressResponseWriter struct {
	http.ResponseWriter
	gz          *gzip.Writer
	status      int
	headerSent  bool
	passthrough bool
}

func (c *compressResponseWriter) Unwrap() http.ResponseWriter {
	return c.ResponseWriter
}

func (c *compressResponseWriter) WriteHeader(code int) {
	if c.headerSent {
		return
	}
	c.status = code
	c.decideCompression()
	c.headerSent = true
	c.ResponseWriter.WriteHeader(code)
}

func (c *compressResponseWriter) decideCompression() {
	h := c.ResponseWriter.Header()
	if c.status == http.StatusNoContent ||
		c.status == http.StatusNotModified ||
		c.status == http.StatusPartialContent ||
		c.status < 200 ||
		h.Get("Content-Encoding") != "" {
		c.passthrough = true
		return
	}
	ct := strings.ToLower(strings.TrimSpace(strings.Split(h.Get("Content-Type"), ";")[0]))
	if isAlreadyCompressedMIME(ct) {
		c.passthrough = true
		return
	}

	h.Del("Content-Length")
	h.Set("Content-Encoding", "gzip")
	if etag := h.Get("ETag"); etag != "" && !strings.HasPrefix(etag, "W/") {
		h.Set("ETag", "W/"+etag)
	}

	gz := gzipWriterPool.Get().(*gzip.Writer)
	gz.Reset(c.ResponseWriter)
	c.gz = gz
}

func isAlreadyCompressedMIME(ct string) bool {
	if strings.HasPrefix(ct, "image/") && ct != "image/svg+xml" {
		return true
	}
	if strings.HasPrefix(ct, "video/") || strings.HasPrefix(ct, "audio/") {
		return true
	}
	switch ct {
	case "application/zip", "application/gzip", "application/x-gzip", "application/x-tar",
		"application/pdf", "application/wasm", "text/event-stream":
		return true
	default:
		return false
	}
}

func (c *compressResponseWriter) Write(p []byte) (int, error) {
	if !c.headerSent {
		if c.ResponseWriter.Header().Get("Content-Type") == "" {
			c.ResponseWriter.Header().Set("Content-Type", http.DetectContentType(p))
		}
		c.WriteHeader(http.StatusOK)
	}
	if c.passthrough || c.gz == nil {
		return c.ResponseWriter.Write(p)
	}
	return c.gz.Write(p)
}

func (c *compressResponseWriter) Flush() {
	if !c.headerSent {
		c.WriteHeader(http.StatusOK)
	}
	if c.gz != nil {
		_ = c.gz.Flush()
	}
	if fl, ok := c.ResponseWriter.(http.Flusher); ok {
		fl.Flush()
	} else {
		_ = http.NewResponseController(c.ResponseWriter).Flush()
	}
}

func (c *compressResponseWriter) Close() {
	if c.gz != nil {
		_ = c.gz.Close()
		gzipWriterPool.Put(c.gz)
		c.gz = nil
	}
}

// UpgradeConnection performs an HTTP/1.1 101 Switching Protocols upgrade for custom
// real-time or binary transports (such as WebSocket or custom framed protocols),
// passing the hijacked net.Conn and *bufio.ReadWriter to handlerFn.
func UpgradeConnection(w http.ResponseWriter, r *http.Request, protocol string, responseHeaders http.Header, handlerFn func(conn net.Conn, rw *bufio.ReadWriter) error) error {
	if r == nil || r.ProtoMajor != 1 {
		return errors.New("rawhttp: connection upgrade requires HTTP/1.1")
	}
	if !strings.Contains(strings.ToLower(r.Header.Get("Connection")), "upgrade") ||
		!strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), protocol) {
		return fmt.Errorf("rawhttp: missing Upgrade: %s header", protocol)
	}

	conn, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return fmt.Errorf("rawhttp: hijack connection: %w", err)
	}
	defer conn.Close()

	var b strings.Builder
	b.WriteString("HTTP/1.1 101 Switching Protocols\r\n")
	b.WriteString("Upgrade: " + SanitizeHeaderValue(protocol) + "\r\n")
	b.WriteString("Connection: Upgrade\r\n")
	for k, vals := range responseHeaders {
		for _, v := range vals {
			b.WriteString(http.CanonicalHeaderKey(k) + ": " + SanitizeHeaderValue(v) + "\r\n")
		}
	}
	b.WriteString("\r\n")

	if _, err := rw.WriteString(b.String()); err != nil {
		return err
	}
	if err := rw.Flush(); err != nil {
		return err
	}
	return handlerFn(conn, rw)
}

// ReverseProxyConfig configures a secure reverse proxy handler.
type ReverseProxyConfig struct {
	Target        *url.URL
	PreserveHost  bool
	FlushInterval time.Duration
	Transport     http.RoundTripper
	ErrorHandler  func(w http.ResponseWriter, r *http.Request, err error)
}

// NewReverseProxy constructs a production-hardened reverse proxy using net/http/httputil.ReverseProxy
// with destination validation, hop-by-hop header hygiene, and streaming support.
func NewReverseProxy(cfg ReverseProxyConfig) (http.Handler, error) {
	if cfg.Target == nil || (cfg.Target.Scheme != "http" && cfg.Target.Scheme != "https") || cfg.Target.Host == "" {
		return nil, fmt.Errorf("%w: ReverseProxyConfig.Target must have http/https scheme and non-empty host", ErrInvalidConfig)
	}
	target := *cfg.Target
	errH := cfg.ErrorHandler
	if errH == nil {
		errH = func(w http.ResponseWriter, r *http.Request, _ error) {
			_ = WriteProblem(w, r, ProblemDetails{
				Status: http.StatusBadGateway,
				Title:  "Bad Gateway",
				Code:   "upstream_unavailable",
				Detail: "The upstream service failed to respond.",
			})
		}
	}

	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(&target)
			pr.SetXForwarded()
			if cfg.PreserveHost {
				pr.Out.Host = pr.In.Host
			}
			if reqID := RequestIDFromContext(pr.In.Context()); reqID != "" {
				pr.Out.Header.Set("X-Request-ID", reqID)
			}
		},
		FlushInterval: cfg.FlushInterval,
		Transport:     cfg.Transport,
		ErrorHandler:  errH,
	}
	return rp, nil
}
