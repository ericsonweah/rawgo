package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	// ErrWebDAVLocked is returned when an operation targets a WebDAV-locked resource without the matching lock token (HTTP 423).
	ErrWebDAVLocked = errors.New("storage: webdav resource is locked")
	// ErrWebDAVPreconditionFailed is returned when Overwrite: F or an If header precondition fails (HTTP 412).
	ErrWebDAVPreconditionFailed = errors.New("storage: webdav precondition failed")
	// ErrReadOnlyDisk is returned when a mutating operation is attempted on a ReadOnlyDisk or read-only WebDAVServer.
	ErrReadOnlyDisk = errors.New("storage: disk is read-only")
)

// WebDAVLock represents an active RFC 4918 Class 2 write lock on a WebDAVServer.
type WebDAVLock struct {
	Token     string    `json:"token"`
	Path      string    `json:"path"`
	Owner     string    `json:"owner"`
	Depth     string    `json:"depth"`
	Exclusive bool      `json:"exclusive"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// WebDAVServerOptions configures an RFC 4918 WebDAVServer backed by any storage.Disk.
type WebDAVServerOptions struct {
	// Prefix is the optional URL mount prefix stripped from incoming paths (e.g. "/dav").
	Prefix string
	// ReadOnly rejects all mutating WebDAV methods (PUT, DELETE, MKCOL, COPY, MOVE, PROPPATCH, LOCK, UNLOCK) with 403 Forbidden.
	ReadOnly bool
	// MaxPutBytes limits the maximum request body size accepted by PUT (defaults to 64 MiB when <= 0).
	MaxPutBytes int64
	// DefaultLockTTL is the default lease duration for LOCK requests without an explicit Timeout header (defaults to 15m).
	DefaultLockTTL time.Duration
	// DisallowInfinityDepth rejects PROPFIND with Depth: infinity with 403 Forbidden when true.
	DisallowInfinityDepth bool
	// Authenticator optionally authenticates incoming WebDAV requests; if it returns ok=false, 401 Unauthorized is returned.
	Authenticator func(r *http.Request) (principal string, ok bool)
}

// WebDAVServer exposes any storage.Disk over HTTP as an RFC 4918 Class 1 & Class 2 WebDAV server.
type WebDAVServer struct {
	disk      Disk
	opts      WebDAVServerOptions
	mu        sync.RWMutex
	locks     map[string]WebDAVLock            // token -> lock
	pathLocks map[string]string                // normalized vpath ("" for root) -> token
	deadProps map[string]map[string]string     // normalized vpath -> propName -> value
}

// NewWebDAVServer constructs an RFC 4918 WebDAVServer backed by disk.
func NewWebDAVServer(disk Disk, opts ...WebDAVServerOptions) (*WebDAVServer, error) {
	if disk == nil {
		return nil, errors.New("storage: WebDAVServer requires a non-nil Disk")
	}
	var cfg WebDAVServerOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	cfg.Prefix = strings.TrimRight(strings.TrimSpace(cfg.Prefix), "/")
	if cfg.MaxPutBytes <= 0 {
		cfg.MaxPutBytes = 64 << 20 // 64 MiB default
	}
	if cfg.DefaultLockTTL <= 0 {
		cfg.DefaultLockTTL = 15 * time.Minute
	}
	return &WebDAVServer{
		disk:      disk,
		opts:      cfg,
		locks:     make(map[string]WebDAVLock),
		pathLocks: make(map[string]string),
		deadProps: make(map[string]map[string]string),
	}, nil
}

// ActiveLocks returns a snapshot of all non-expired RFC 4918 locks currently held on the server.
func (s *WebDAVServer) ActiveLocks() []WebDAVLock {
	now := time.Now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.SweepExpiredLocksLocked(now)
	out := make([]WebDAVLock, 0, len(s.locks))
	for _, lk := range s.locks {
		out = append(out, lk)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// DeadProperties returns a copy of custom WebDAV dead properties stored via PROPPATCH for vpath.
func (s *WebDAVServer) DeadProperties(vpath string) map[string]string {
	clean, err := s.normalizeWebDAVTarget(vpath)
	if err != nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	props := s.deadProps[clean]
	if len(props) == 0 {
		return nil
	}
	cp := make(map[string]string, len(props))
	for k, v := range props {
		cp[k] = v
	}
	return cp
}

// SweepExpiredLocksLocked removes expired locks while s.mu is held.
func (s *WebDAVServer) SweepExpiredLocksLocked(now time.Time) {
	for tok, lk := range s.locks {
		if !lk.ExpiresAt.IsZero() && !now.Before(lk.ExpiresAt) {
			delete(s.locks, tok)
			if s.pathLocks[lk.Path] == tok {
				delete(s.pathLocks, lk.Path)
			}
		}
	}
}

// ServeHTTP dispatches standard HTTP and RFC 4918 WebDAV methods.
func (s *WebDAVServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("DAV", "1, 2")
	w.Header().Set("MS-Author-Via", "DAV")
	w.Header().Set("X-Content-Type-Options", "nosniff")

	if s.opts.Authenticator != nil {
		if _, ok := s.opts.Authenticator(r); !ok {
			w.Header().Set("WWW-Authenticate", `Basic realm="RawGo WebDAV"`)
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
	}

	method := strings.ToUpper(strings.TrimSpace(r.Method))
	if method == http.MethodOptions {
		w.Header().Set("Allow", "OPTIONS, GET, HEAD, PUT, DELETE, MKCOL, COPY, MOVE, PROPFIND, PROPPATCH, LOCK, UNLOCK")
		w.WriteHeader(http.StatusOK)
		return
	}

	vpath, err := s.extractRequestVirtualPath(r.URL.Path)
	if err != nil {
		http.Error(w, "Invalid WebDAV path", http.StatusBadRequest)
		return
	}

	if s.opts.ReadOnly {
		switch method {
		case http.MethodPut, http.MethodDelete, "MKCOL", "COPY", "MOVE", "PROPPATCH", "LOCK", "UNLOCK":
			http.Error(w, "WebDAV server is read-only", http.StatusForbidden)
			return
		}
	}

	switch method {
	case http.MethodGet, http.MethodHead:
		s.handleGetOrHead(w, r, vpath)
	case http.MethodPut:
		s.handlePut(w, r, vpath)
	case http.MethodDelete:
		s.handleDelete(w, r, vpath)
	case "MKCOL":
		s.handleMkcol(w, r, vpath)
	case "PROPFIND":
		s.handlePropfind(w, r, vpath)
	case "PROPPATCH":
		s.handleProppatch(w, r, vpath)
	case "COPY":
		s.handleCopyOrMove(w, r, vpath, false)
	case "MOVE":
		s.handleCopyOrMove(w, r, vpath, true)
	case "LOCK":
		s.handleLock(w, r, vpath)
	case "UNLOCK":
		s.handleUnlock(w, r, vpath)
	default:
		w.Header().Set("Allow", "OPTIONS, GET, HEAD, PUT, DELETE, MKCOL, COPY, MOVE, PROPFIND, PROPPATCH, LOCK, UNLOCK")
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *WebDAVServer) extractRequestVirtualPath(rawURLPath string) (string, error) {
	p := rawURLPath
	if s.opts.Prefix != "" {
		if p == s.opts.Prefix {
			p = "/"
		} else if strings.HasPrefix(p, s.opts.Prefix+"/") {
			p = strings.TrimPrefix(p, s.opts.Prefix)
		} else {
			return "", ErrPathTraversal
		}
	}
	return s.normalizeWebDAVTarget(p)
}

func (s *WebDAVServer) normalizeWebDAVTarget(p string) (string, error) {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" || trimmed == "/" || trimmed == "." {
		return "", nil
	}
	trimmed = strings.Trim(trimmed, "/")
	return NormalizeVirtualPath(trimmed)
}

func (s *WebDAVServer) checkLockPermission(r *http.Request, vpaths ...string) bool {
	now := time.Now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.SweepExpiredLocksLocked(now)

	providedTokens := extractProvidedLockTokens(r)
	for _, vp := range vpaths {
		for lockedPath, tok := range s.pathLocks {
			if lockedPath == vp || lockedPath == "" || (lockedPath != "" && strings.HasPrefix(vp, lockedPath+"/")) {
				if !providedTokens[tok] {
					return false
				}
			}
		}
	}
	return true
}

func extractProvidedLockTokens(r *http.Request) map[string]bool {
	out := make(map[string]bool)
	if r == nil {
		return out
	}
	for _, hdr := range []string{r.Header.Get("Lock-Token"), r.Header.Get("If")} {
		if hdr == "" {
			continue
		}
		rem := hdr
		for {
			start := strings.IndexByte(rem, '<')
			if start < 0 {
				break
			}
			end := strings.IndexByte(rem[start+1:], '>')
			if end < 0 {
				break
			}
			tok := strings.TrimSpace(rem[start+1 : start+1+end])
			if tok != "" {
				out[tok] = true
			}
			rem = rem[start+1+end+1:]
		}
	}
	return out
}

func (s *WebDAVServer) handleGetOrHead(w http.ResponseWriter, r *http.Request, vpath string) {
	ctx := r.Context()
	if vpath == "" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte("RawGo WebDAV Root Collection\n"))
		}
		return
	}
	info, err := s.disk.Stat(ctx, vpath)
	if err != nil {
		if errors.Is(err, ErrFileNotFound) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, "WebDAV stat failed", http.StatusInternalServerError)
		return
	}
	if info.IsDir {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprintf(w, "RawGo WebDAV Collection: /%s/\n", info.Path)
		}
		return
	}
	if err := ServeDiskRange(w, r, s.disk, vpath); err != nil {
		switch {
		case errors.Is(err, ErrFileNotFound):
			http.NotFound(w, r)
		case errors.Is(err, ErrInvalidRange):
			return
		default:
			http.Error(w, "WebDAV read error", http.StatusInternalServerError)
		}
	}
}

func (s *WebDAVServer) handlePut(w http.ResponseWriter, r *http.Request, vpath string) {
	if vpath == "" {
		http.Error(w, "Cannot PUT to root collection", http.StatusMethodNotAllowed)
		return
	}
	if !s.checkLockPermission(r, vpath) {
		http.Error(w, ErrWebDAVLocked.Error(), http.StatusLocked)
		return
	}
	ctx := r.Context()
	existed := s.disk.Exists(ctx, vpath)
	limitReader := io.LimitReader(r.Body, s.opts.MaxPutBytes+1)
	data, err := io.ReadAll(limitReader)
	if err != nil {
		http.Error(w, "Failed to read request body", http.StatusBadRequest)
		return
	}
	if int64(len(data)) > s.opts.MaxPutBytes {
		http.Error(w, ErrFileTooLarge.Error(), http.StatusRequestEntityTooLarge)
		return
	}
	info, err := s.disk.Put(ctx, vpath, data)
	if err != nil {
		if errors.Is(err, ErrQuotaExceeded) {
			http.Error(w, err.Error(), http.StatusInsufficientStorage)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if info.SHA256 != "" {
		w.Header().Set("ETag", fmt.Sprintf("%q", info.SHA256))
	}
	if existed {
		w.WriteHeader(http.StatusNoContent)
	} else {
		w.WriteHeader(http.StatusCreated)
	}
}

func (s *WebDAVServer) handleDelete(w http.ResponseWriter, r *http.Request, vpath string) {
	if vpath == "" {
		http.Error(w, "Cannot DELETE root collection", http.StatusForbidden)
		return
	}
	if !s.checkLockPermission(r, vpath) {
		http.Error(w, ErrWebDAVLocked.Error(), http.StatusLocked)
		return
	}
	ctx := r.Context()
	info, err := s.disk.Stat(ctx, vpath)
	if err != nil {
		if errors.Is(err, ErrFileNotFound) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if info.IsDir {
		if err := s.disk.DeleteDirectory(ctx, vpath); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	} else {
		if err := s.disk.Delete(ctx, vpath); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	s.mu.Lock()
	delete(s.deadProps, vpath)
	for k := range s.deadProps {
		if strings.HasPrefix(k, vpath+"/") {
			delete(s.deadProps, k)
		}
	}
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (s *WebDAVServer) handleMkcol(w http.ResponseWriter, r *http.Request, vpath string) {
	if vpath == "" {
		http.Error(w, "Root collection already exists", http.StatusMethodNotAllowed)
		return
	}
	if !s.checkLockPermission(r, vpath) {
		http.Error(w, ErrWebDAVLocked.Error(), http.StatusLocked)
		return
	}
	// RFC 4918 §9.3: MKCOL with non-empty body is 415 Unsupported Media Type
	if r.Body != nil {
		var probe [1]byte
		if n, _ := r.Body.Read(probe[:]); n > 0 {
			http.Error(w, "MKCOL body not supported", http.StatusUnsupportedMediaType)
			return
		}
	}
	ctx := r.Context()
	if s.disk.Exists(ctx, vpath) {
		http.Error(w, "Resource already exists", http.StatusMethodNotAllowed)
		return
	}
	if err := s.disk.MakeDirectory(ctx, vpath); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusCreated)
}

func (s *WebDAVServer) handleCopyOrMove(w http.ResponseWriter, r *http.Request, srcPath string, isMove bool) {
	if srcPath == "" {
		http.Error(w, "Cannot COPY/MOVE root collection", http.StatusForbidden)
		return
	}
	destHdr := strings.TrimSpace(r.Header.Get("Destination"))
	if destHdr == "" {
		http.Error(w, "Missing Destination header", http.StatusBadRequest)
		return
	}
	destURLPath := destHdr
	if strings.Contains(destHdr, "://") {
		parsed, err := url.Parse(destHdr)
		if err != nil {
			http.Error(w, "Invalid Destination URL", http.StatusBadRequest)
			return
		}
		if r.Host != "" && parsed.Host != "" && !strings.EqualFold(parsed.Host, r.Host) {
			http.Error(w, "Cross-host WebDAV COPY/MOVE not supported", http.StatusBadGateway)
			return
		}
		destURLPath = parsed.Path
	}
	dstPath, err := s.extractRequestVirtualPath(destURLPath)
	if err != nil || dstPath == "" {
		http.Error(w, "Invalid Destination path", http.StatusBadRequest)
		return
	}
	if srcPath == dstPath {
		http.Error(w, "Source and Destination are identical", http.StatusForbidden)
		return
	}
	if isMove {
		if !s.checkLockPermission(r, srcPath, dstPath) {
			http.Error(w, ErrWebDAVLocked.Error(), http.StatusLocked)
			return
		}
	} else {
		if !s.checkLockPermission(r, dstPath) {
			http.Error(w, ErrWebDAVLocked.Error(), http.StatusLocked)
			return
		}
	}

	ctx := r.Context()
	srcInfo, err := s.disk.Stat(ctx, srcPath)
	if err != nil {
		if errors.Is(err, ErrFileNotFound) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	overwrite := strings.ToUpper(strings.TrimSpace(r.Header.Get("Overwrite")))
	if overwrite == "" {
		overwrite = "T"
	}
	dstExisted := s.disk.Exists(ctx, dstPath)
	if dstExisted && overwrite == "F" {
		http.Error(w, ErrWebDAVPreconditionFailed.Error(), http.StatusPreconditionFailed)
		return
	}

	if srcInfo.IsDir {
		if err := s.copyOrMoveDirectory(ctx, srcPath, dstPath, isMove); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	} else {
		if isMove {
			if _, err := s.disk.Move(ctx, srcPath, dstPath); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		} else {
			if _, err := s.disk.Copy(ctx, srcPath, dstPath); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
	}

	s.mu.Lock()
	if props, ok := s.deadProps[srcPath]; ok {
		cp := make(map[string]string, len(props))
		for k, v := range props {
			cp[k] = v
		}
		s.deadProps[dstPath] = cp
		if isMove {
			delete(s.deadProps, srcPath)
		}
	}
	s.mu.Unlock()

	if dstExisted {
		w.WriteHeader(http.StatusNoContent)
	} else {
		w.WriteHeader(http.StatusCreated)
	}
}

func (s *WebDAVServer) copyOrMoveDirectory(ctx context.Context, srcDir, dstDir string, isMove bool) error {
	if err := s.disk.MakeDirectory(ctx, dstDir); err != nil {
		return err
	}
	entries, err := s.disk.ListContents(ctx, srcDir, true)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		rel := strings.TrimPrefix(entry.Path, srcDir+"/")
		if rel == "" || rel == entry.Path {
			continue
		}
		target := dstDir + "/" + rel
		if entry.IsDir {
			if err := s.disk.MakeDirectory(ctx, target); err != nil {
				return err
			}
			continue
		}
		if _, err := s.disk.Copy(ctx, entry.Path, target); err != nil {
			return err
		}
	}
	if isMove {
		return s.disk.DeleteDirectory(ctx, srcDir)
	}
	return nil
}

func (s *WebDAVServer) handlePropfind(w http.ResponseWriter, r *http.Request, vpath string) {
	depth := strings.ToLower(strings.TrimSpace(r.Header.Get("Depth")))
	if depth == "" {
		depth = "1"
	}
	if depth != "0" && depth != "1" && depth != "infinity" {
		http.Error(w, "Invalid Depth header", http.StatusBadRequest)
		return
	}
	if depth == "infinity" && s.opts.DisallowInfinityDepth {
		http.Error(w, "Depth: infinity is disabled", http.StatusForbidden)
		return
	}

	ctx := r.Context()
	var items []ObjectInfo

	if vpath == "" {
		items = append(items, ObjectInfo{
			Path:    "",
			Name:    "/",
			IsDir:   true,
			ModTime: time.Now().UTC(),
		})
		if depth != "0" {
			children, err := s.disk.ListContents(ctx, "", depth == "infinity")
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			items = append(items, children...)
		}
	} else {
		rootInfo, err := s.disk.Stat(ctx, vpath)
		if err != nil {
			if errors.Is(err, ErrFileNotFound) {
				http.NotFound(w, r)
				return
			}
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		items = append(items, rootInfo)
		if rootInfo.IsDir && depth != "0" {
			children, err := s.disk.ListContents(ctx, vpath, depth == "infinity")
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			items = append(items, children...)
		}
	}

	var buf bytes.Buffer
	buf.WriteString(`<?xml version="1.0" encoding="utf-8"?>` + "\n")
	buf.WriteString(`<D:multistatus xmlns:D="DAV:" xmlns:R="urn:rawgo:webdav:custom">` + "\n")
	for _, item := range items {
		href := s.formatHref(item.Path, item.IsDir)
		buf.WriteString("  <D:response>\n")
		buf.WriteString("    <D:href>" + escapeXMLText(href) + "</D:href>\n")
		buf.WriteString("    <D:propstat>\n")
		buf.WriteString("      <D:prop>\n")
		buf.WriteString("        <D:displayname>" + escapeXMLText(item.Name) + "</D:displayname>\n")
		if item.IsDir {
			buf.WriteString("        <D:resourcetype><D:collection/></D:resourcetype>\n")
		} else {
			buf.WriteString("        <D:resourcetype/>\n")
			buf.WriteString("        <D:getcontentlength>" + strconv.FormatInt(item.Size, 10) + "</D:getcontentlength>\n")
			ct := item.ContentType
			if ct == "" {
				ct = "application/octet-stream"
			}
			buf.WriteString("        <D:getcontenttype>" + escapeXMLText(ct) + "</D:getcontenttype>\n")
			if item.SHA256 != "" {
				buf.WriteString("        <D:getetag>" + escapeXMLText(fmt.Sprintf("%q", item.SHA256)) + "</D:getetag>\n")
			}
		}
		mod := item.ModTime
		if mod.IsZero() {
			mod = time.Now().UTC()
		}
		buf.WriteString("        <D:getlastmodified>" + mod.UTC().Format(http.TimeFormat) + "</D:getlastmodified>\n")

		// Include custom dead properties if any
		s.mu.RLock()
		dead := s.deadProps[item.Path]
		if len(dead) > 0 {
			keys := make([]string, 0, len(dead))
			for k := range dead {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				safeTag := sanitizeXMLPropName(k)
				buf.WriteString(fmt.Sprintf("        <R:%s>%s</R:%s>\n", safeTag, escapeXMLText(dead[k]), safeTag))
			}
		}
		s.mu.RUnlock()

		buf.WriteString("      </D:prop>\n")
		buf.WriteString("      <D:status>HTTP/1.1 200 OK</D:status>\n")
		buf.WriteString("    </D:propstat>\n")
		buf.WriteString("  </D:response>\n")
	}
	buf.WriteString("</D:multistatus>\n")

	w.Header().Set("Content-Type", `application/xml; charset="utf-8"`)
	w.WriteHeader(http.StatusMultiStatus)
	_, _ = w.Write(buf.Bytes())
}

func (s *WebDAVServer) handleProppatch(w http.ResponseWriter, r *http.Request, vpath string) {
	if !s.checkLockPermission(r, vpath) {
		http.Error(w, ErrWebDAVLocked.Error(), http.StatusLocked)
		return
	}
	ctx := r.Context()
	if vpath != "" && !s.disk.Exists(ctx, vpath) {
		http.NotFound(w, r)
		return
	}
	rawBody, err := io.ReadAll(io.LimitReader(r.Body, 256*1024))
	if err != nil {
		http.Error(w, "Invalid PROPPATCH body", http.StatusBadRequest)
		return
	}
	setProps, removeNames, err := parseProppatchXML(rawBody)
	if err != nil {
		http.Error(w, "Malformed PROPPATCH XML: "+err.Error(), http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	if s.deadProps[vpath] == nil {
		s.deadProps[vpath] = make(map[string]string)
	}
	for k, v := range setProps {
		s.deadProps[vpath][sanitizeXMLPropName(k)] = v
	}
	for _, k := range removeNames {
		delete(s.deadProps[vpath], sanitizeXMLPropName(k))
	}
	s.mu.Unlock()

	href := s.formatHref(vpath, false)
	var buf bytes.Buffer
	buf.WriteString(`<?xml version="1.0" encoding="utf-8"?>` + "\n")
	buf.WriteString(`<D:multistatus xmlns:D="DAV:" xmlns:R="urn:rawgo:webdav:custom">` + "\n")
	buf.WriteString("  <D:response>\n")
	buf.WriteString("    <D:href>" + escapeXMLText(href) + "</D:href>\n")
	buf.WriteString("    <D:propstat>\n")
	buf.WriteString("      <D:prop/>\n")
	buf.WriteString("      <D:status>HTTP/1.1 200 OK</D:status>\n")
	buf.WriteString("    </D:propstat>\n")
	buf.WriteString("  </D:response>\n")
	buf.WriteString("</D:multistatus>\n")

	w.Header().Set("Content-Type", `application/xml; charset="utf-8"`)
	w.WriteHeader(http.StatusMultiStatus)
	_, _ = w.Write(buf.Bytes())
}

func (s *WebDAVServer) handleLock(w http.ResponseWriter, r *http.Request, vpath string) {
	now := time.Now().UTC()
	ttl := s.parseTimeoutHeader(r.Header.Get("Timeout"))
	depth := strings.ToLower(strings.TrimSpace(r.Header.Get("Depth")))
	if depth == "" {
		depth = "infinity"
	}

	rawBody, _ := io.ReadAll(io.LimitReader(r.Body, 64*1024))
	owner := extractLockOwnerXML(rawBody)
	if owner == "" {
		owner = "rawgo-webdav-client"
	}

	s.mu.Lock()
	s.SweepExpiredLocksLocked(now)

	providedTokens := extractProvidedLockTokens(r)
	if existingTok, ok := s.pathLocks[vpath]; ok {
		if !providedTokens[existingTok] {
			s.mu.Unlock()
			http.Error(w, ErrWebDAVLocked.Error(), http.StatusLocked)
			return
		}
		// Refresh existing lock
		lk := s.locks[existingTok]
		lk.ExpiresAt = now.Add(ttl)
		s.locks[existingTok] = lk
		s.mu.Unlock()
		s.writeLockDiscoveryResponse(w, lk, http.StatusOK)
		return
	}

	// Check parent locks
	for lockedPath, tok := range s.pathLocks {
		if lockedPath == "" || strings.HasPrefix(vpath, lockedPath+"/") || (vpath != "" && strings.HasPrefix(lockedPath, vpath+"/")) {
			if !providedTokens[tok] {
				s.mu.Unlock()
				http.Error(w, ErrWebDAVLocked.Error(), http.StatusLocked)
				return
			}
		}
	}

	var randBytes [16]byte
	_, _ = rand.Read(randBytes[:])
	token := "opaquelocktoken:" + hex.EncodeToString(randBytes[:])
	lk := WebDAVLock{
		Token:     token,
		Path:      vpath,
		Owner:     owner,
		Depth:     depth,
		Exclusive: true,
		CreatedAt: now,
		ExpiresAt: now.Add(ttl),
	}
	s.locks[token] = lk
	s.pathLocks[vpath] = token
	s.mu.Unlock()

	w.Header().Set("Lock-Token", "<"+token+">")
	s.writeLockDiscoveryResponse(w, lk, http.StatusOK)
}

func (s *WebDAVServer) handleUnlock(w http.ResponseWriter, r *http.Request, vpath string) {
	tokens := extractProvidedLockTokens(r)
	if len(tokens) == 0 {
		http.Error(w, "Missing Lock-Token header", http.StatusBadRequest)
		return
	}
	now := time.Now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.SweepExpiredLocksLocked(now)

	for tok := range tokens {
		lk, ok := s.locks[tok]
		if !ok {
			continue
		}
		if lk.Path != vpath {
			http.Error(w, "Lock token does not match request URI", http.StatusConflict)
			return
		}
		delete(s.locks, tok)
		delete(s.pathLocks, vpath)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Error(w, "Lock token not found", http.StatusConflict)
}

func (s *WebDAVServer) parseTimeoutHeader(raw string) time.Duration {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return s.opts.DefaultLockTTL
	}
	for _, part := range strings.Split(trimmed, ",") {
		part = strings.TrimSpace(part)
		if strings.HasPrefix(strings.ToLower(part), "second-") {
			secStr := strings.TrimPrefix(strings.ToLower(part), "second-")
			if secs, err := strconv.ParseInt(secStr, 10, 64); err == nil && secs > 0 {
				if secs > 86400 {
					secs = 86400
				}
				return time.Duration(secs) * time.Second
			}
		}
	}
	return s.opts.DefaultLockTTL
}

func (s *WebDAVServer) writeLockDiscoveryResponse(w http.ResponseWriter, lk WebDAVLock, status int) {
	secs := int64(time.Until(lk.ExpiresAt).Seconds())
	if secs < 1 {
		secs = 1
	}
	href := s.formatHref(lk.Path, false)
	var buf bytes.Buffer
	buf.WriteString(`<?xml version="1.0" encoding="utf-8"?>` + "\n")
	buf.WriteString(`<D:prop xmlns:D="DAV:">` + "\n")
	buf.WriteString("  <D:lockdiscovery>\n")
	buf.WriteString("    <D:activelock>\n")
	buf.WriteString("      <D:locktype><D:write/></D:locktype>\n")
	buf.WriteString("      <D:lockscope><D:exclusive/></D:lockscope>\n")
	buf.WriteString("      <D:depth>" + escapeXMLText(lk.Depth) + "</D:depth>\n")
	buf.WriteString("      <D:owner>" + escapeXMLText(lk.Owner) + "</D:owner>\n")
	buf.WriteString(fmt.Sprintf("      <D:timeout>Second-%d</D:timeout>\n", secs))
	buf.WriteString("      <D:locktoken><D:href>" + escapeXMLText(lk.Token) + "</D:href></D:locktoken>\n")
	buf.WriteString("      <D:lockroot><D:href>" + escapeXMLText(href) + "</D:href></D:lockroot>\n")
	buf.WriteString("    </D:activelock>\n")
	buf.WriteString("  </D:lockdiscovery>\n")
	buf.WriteString("</D:prop>\n")

	w.Header().Set("Content-Type", `application/xml; charset="utf-8"`)
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

func (s *WebDAVServer) formatHref(vpath string, isDir bool) string {
	base := s.opts.Prefix
	if vpath == "" {
		if base == "" {
			return "/"
		}
		return base + "/"
	}
	href := base + "/" + vpath
	if isDir && !strings.HasSuffix(href, "/") {
		href += "/"
	}
	return href
}

func escapeXMLText(v string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(v))
	return buf.String()
}

func sanitizeXMLPropName(raw string) string {
	var sb strings.Builder
	for i, r := range strings.TrimSpace(raw) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_' || (i > 0 && ((r >= '0' && r <= '9') || r == '-' || r == '.')) {
			sb.WriteRune(r)
		}
	}
	if sb.Len() == 0 {
		return "prop"
	}
	return sb.String()
}

func extractLockOwnerXML(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	dec := xml.NewDecoder(bytes.NewReader(raw))
	inOwner := false
	var sb strings.Builder
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if strings.EqualFold(t.Name.Local, "owner") {
				inOwner = true
			}
		case xml.EndElement:
			if strings.EqualFold(t.Name.Local, "owner") {
				return strings.TrimSpace(sb.String())
			}
		case xml.CharData:
			if inOwner {
				sb.Write(t)
			}
		}
	}
	return strings.TrimSpace(sb.String())
}

func parseProppatchXML(raw []byte) (map[string]string, []string, error) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	setProps := make(map[string]string)
	var removeNames []string
	var mode string // "set" or "remove"
	inProp := false
	var currentProp string
	var valBuf strings.Builder

	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			local := strings.ToLower(t.Name.Local)
			switch {
			case local == "set":
				mode = "set"
			case local == "remove":
				mode = "remove"
			case local == "prop" && (mode == "set" || mode == "remove"):
				inProp = true
			case inProp && currentProp == "":
				currentProp = t.Name.Local
				valBuf.Reset()
			}
		case xml.EndElement:
			local := strings.ToLower(t.Name.Local)
			switch {
			case inProp && currentProp != "" && strings.EqualFold(t.Name.Local, currentProp):
				if mode == "set" {
					setProps[currentProp] = strings.TrimSpace(valBuf.String())
				} else if mode == "remove" {
					removeNames = append(removeNames, currentProp)
				}
				currentProp = ""
			case local == "prop":
				inProp = false
			case local == "set" || local == "remove":
				mode = ""
			}
		case xml.CharData:
			if inProp && currentProp != "" {
				valBuf.Write(t)
			}
		}
	}
	return setProps, removeNames, nil
}

// ============================================================================
// RFC 4918 WebDAVDisk Client (Implements storage.Disk + fs.FS)
// ============================================================================

// WebDAVConfig configures a remote RFC 4918 WebDAVDisk client.
type WebDAVConfig struct {
	// Endpoint is the base WebDAV collection URL (e.g. "https://files.example.com/dav").
	Endpoint string
	// Username for HTTP Basic Authentication (optional).
	Username string
	// Password for HTTP Basic Authentication (optional).
	Password string
	// BearerToken for HTTP Bearer Authentication (optional).
	BearerToken string
	// CustomHeaders are optional additional headers included on every WebDAV request.
	CustomHeaders map[string]string
	// HTTPClient is the optional *http.Client (defaults to a 30s timeout client).
	HTTPClient *http.Client
	// AutoMkcol automatically creates missing parent directories via MKCOL before PUT/COPY/MOVE when true (default true).
	AutoMkcol bool
}

// WebDAVDisk implements storage.Disk over HTTP/HTTPS using RFC 4918 WebDAV methods.
type WebDAVDisk struct {
	cfg      WebDAVConfig
	baseURL  *url.URL
	basePath string
	client   *http.Client
	mu       sync.RWMutex
	vis      map[string]Visibility
}

// NewWebDAVDisk constructs a validated *WebDAVDisk client.
func NewWebDAVDisk(cfg WebDAVConfig) (*WebDAVDisk, error) {
	ep := strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")
	if ep == "" {
		return nil, errors.New("storage: WebDAVConfig.Endpoint is required")
	}
	parsed, err := url.Parse(ep)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("storage: invalid WebDAVConfig.Endpoint %q", cfg.Endpoint)
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	return &WebDAVDisk{
		cfg:      cfg,
		baseURL:  parsed,
		basePath: strings.TrimRight(parsed.Path, "/"),
		client:   hc,
		vis:      make(map[string]Visibility),
	}, nil
}

func (wd *WebDAVDisk) targetURL(vpath string) string {
	if vpath == "" {
		return strings.TrimRight(wd.cfg.Endpoint, "/") + "/"
	}
	segments := strings.Split(vpath, "/")
	for i, seg := range segments {
		segments[i] = url.PathEscape(seg)
	}
	return strings.TrimRight(wd.cfg.Endpoint, "/") + "/" + strings.Join(segments, "/")
}

func (wd *WebDAVDisk) newRequest(ctx context.Context, method, target string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-RawGo-WebDAV", "1")
	if wd.cfg.Username != "" || wd.cfg.Password != "" {
		req.SetBasicAuth(wd.cfg.Username, wd.cfg.Password)
	} else if wd.cfg.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+wd.cfg.BearerToken)
	}
	for k, v := range wd.cfg.CustomHeaders {
		req.Header.Set(k, v)
	}
	return req, nil
}

func (wd *WebDAVDisk) ensureParentCollections(ctx context.Context, cleanV string) error {
	dir := path.Dir(cleanV)
	if dir == "." || dir == "" || dir == "/" {
		return nil
	}
	parts := strings.Split(dir, "/")
	cur := ""
	for _, p := range parts {
		if cur == "" {
			cur = p
		} else {
			cur = cur + "/" + p
		}
		_ = wd.MakeDirectory(ctx, cur)
	}
	return nil
}

// Put uploads data to vpath on the WebDAV server using HTTP PUT.
func (wd *WebDAVDisk) Put(ctx context.Context, vpath string, data []byte) (ObjectInfo, error) {
	return wd.PutLocked(ctx, vpath, data, "")
}

// PutLocked uploads data to vpath while presenting an optional RFC 4918 lock token.
func (wd *WebDAVDisk) PutLocked(ctx context.Context, vpath string, data []byte, lockToken string) (ObjectInfo, error) {
	cleanV, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return ObjectInfo{}, err
	}
	if err := wd.ensureParentCollections(ctx, cleanV); err != nil {
		return ObjectInfo{}, err
	}
	req, err := wd.newRequest(ctx, http.MethodPut, wd.targetURL(cleanV), bytes.NewReader(data))
	if err != nil {
		return ObjectInfo{}, err
	}
	ct := detectMIMEFromBytesAndName(data, cleanV)
	req.Header.Set("Content-Type", ct)
	if lockToken != "" {
		req.Header.Set("If", "(<"+lockToken+">)")
	}
	resp, err := wd.client.Do(req)
	if err != nil {
		return ObjectInfo{}, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)

	switch resp.StatusCode {
	case http.StatusCreated, http.StatusNoContent, http.StatusOK:
		sum := sha256.Sum256(data)
		return ObjectInfo{
			Path:        cleanV,
			Name:        path.Base(cleanV),
			Size:        int64(len(data)),
			IsDir:       false,
			ContentType: ct,
			SHA256:      hex.EncodeToString(sum[:]),
			Visibility:  wd.getVis(cleanV),
			ModTime:     time.Now().UTC(),
		}, nil
	case http.StatusLocked:
		return ObjectInfo{}, ErrWebDAVLocked
	case http.StatusForbidden:
		return ObjectInfo{}, ErrAccessDenied
	case http.StatusInsufficientStorage:
		return ObjectInfo{}, ErrQuotaExceeded
	default:
		return ObjectInfo{}, fmt.Errorf("storage: webdav PUT %q failed with status %d", cleanV, resp.StatusCode)
	}
}

// PutStream uploads r to vpath on the WebDAV server.
func (wd *WebDAVDisk) PutStream(ctx context.Context, vpath string, r io.Reader) (ObjectInfo, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return ObjectInfo{}, err
	}
	return wd.Put(ctx, vpath, data)
}

// Get downloads the object at vpath via HTTP GET.
func (wd *WebDAVDisk) Get(ctx context.Context, vpath string) ([]byte, error) {
	cleanV, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return nil, err
	}
	req, err := wd.newRequest(ctx, http.MethodGet, wd.targetURL(cleanV), nil)
	if err != nil {
		return nil, err
	}
	resp, err := wd.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrFileNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("storage: webdav GET %q returned status %d", cleanV, resp.StatusCode)
	}
	return io.ReadAll(resp.Body)
}

// GetStream returns a seekable stream and ObjectInfo for vpath.
func (wd *WebDAVDisk) GetStream(ctx context.Context, vpath string) (io.ReadCloser, ObjectInfo, error) {
	data, err := wd.Get(ctx, vpath)
	if err != nil {
		return nil, ObjectInfo{}, err
	}
	cleanV, _ := NormalizeVirtualPath(vpath)
	sum := sha256.Sum256(data)
	info := ObjectInfo{
		Path:        cleanV,
		Name:        path.Base(cleanV),
		Size:        int64(len(data)),
		IsDir:       false,
		ContentType: detectMIMEFromBytesAndName(data, cleanV),
		SHA256:      hex.EncodeToString(sum[:]),
		Visibility:  wd.getVis(cleanV),
		ModTime:     time.Now().UTC(),
	}
	return &seekableBytesReadCloser{Reader: bytes.NewReader(data)}, info, nil
}

// Exists reports whether vpath exists on the WebDAV server.
func (wd *WebDAVDisk) Exists(ctx context.Context, vpath string) bool {
	_, err := wd.Stat(ctx, vpath)
	return err == nil
}

// Missing reports whether vpath does not exist on the WebDAV server.
func (wd *WebDAVDisk) Missing(ctx context.Context, vpath string) bool {
	return !wd.Exists(ctx, vpath)
}

// Stat executes a PROPFIND Depth: 0 request to retrieve metadata for vpath.
func (wd *WebDAVDisk) Stat(ctx context.Context, vpath string) (ObjectInfo, error) {
	cleanV, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return ObjectInfo{}, err
	}
	entries, err := wd.propfind(ctx, cleanV, "0")
	if err != nil {
		return ObjectInfo{}, err
	}
	if len(entries) == 0 {
		return ObjectInfo{}, ErrFileNotFound
	}
	info := entries[0]
	info.Path = cleanV
	info.Name = path.Base(cleanV)
	info.Visibility = wd.getVis(cleanV)
	return info, nil
}

// Copy executes a server-side WebDAV COPY from src to dst.
func (wd *WebDAVDisk) Copy(ctx context.Context, src, dst string) (ObjectInfo, error) {
	cleanSrc, err := NormalizeVirtualPath(src)
	if err != nil {
		return ObjectInfo{}, err
	}
	cleanDst, err := NormalizeVirtualPath(dst)
	if err != nil {
		return ObjectInfo{}, err
	}
	_ = wd.ensureParentCollections(ctx, cleanDst)
	req, err := wd.newRequest(ctx, "COPY", wd.targetURL(cleanSrc), nil)
	if err != nil {
		return ObjectInfo{}, err
	}
	req.Header.Set("Destination", wd.targetURL(cleanDst))
	req.Header.Set("Overwrite", "T")
	resp, err := wd.client.Do(req)
	if err != nil {
		return ObjectInfo{}, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode == http.StatusNotFound {
		return ObjectInfo{}, ErrFileNotFound
	}
	if resp.StatusCode == http.StatusLocked {
		return ObjectInfo{}, ErrWebDAVLocked
	}
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		return ObjectInfo{}, fmt.Errorf("storage: webdav COPY failed with status %d", resp.StatusCode)
	}
	return wd.Stat(ctx, cleanDst)
}

// Move executes a server-side WebDAV MOVE from src to dst.
func (wd *WebDAVDisk) Move(ctx context.Context, src, dst string) (ObjectInfo, error) {
	cleanSrc, err := NormalizeVirtualPath(src)
	if err != nil {
		return ObjectInfo{}, err
	}
	cleanDst, err := NormalizeVirtualPath(dst)
	if err != nil {
		return ObjectInfo{}, err
	}
	_ = wd.ensureParentCollections(ctx, cleanDst)
	req, err := wd.newRequest(ctx, "MOVE", wd.targetURL(cleanSrc), nil)
	if err != nil {
		return ObjectInfo{}, err
	}
	req.Header.Set("Destination", wd.targetURL(cleanDst))
	req.Header.Set("Overwrite", "T")
	resp, err := wd.client.Do(req)
	if err != nil {
		return ObjectInfo{}, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode == http.StatusNotFound {
		return ObjectInfo{}, ErrFileNotFound
	}
	if resp.StatusCode == http.StatusLocked {
		return ObjectInfo{}, ErrWebDAVLocked
	}
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		return ObjectInfo{}, fmt.Errorf("storage: webdav MOVE failed with status %d", resp.StatusCode)
	}
	return wd.Stat(ctx, cleanDst)
}

// Delete removes vpath via HTTP DELETE.
func (wd *WebDAVDisk) Delete(ctx context.Context, vpath string) error {
	cleanV, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return err
	}
	req, err := wd.newRequest(ctx, http.MethodDelete, wd.targetURL(cleanV), nil)
	if err != nil {
		return err
	}
	resp, err := wd.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode == http.StatusNotFound {
		return ErrFileNotFound
	}
	if resp.StatusCode == http.StatusLocked {
		return ErrWebDAVLocked
	}
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		return fmt.Errorf("storage: webdav DELETE %q failed with status %d", cleanV, resp.StatusCode)
	}
	return nil
}

// MakeDirectory creates a collection via WebDAV MKCOL.
func (wd *WebDAVDisk) MakeDirectory(ctx context.Context, dirPath string) error {
	cleanDir, err := NormalizeVirtualPath(dirPath)
	if err != nil {
		return err
	}
	req, err := wd.newRequest(ctx, "MKCOL", wd.targetURL(cleanDir), nil)
	if err != nil {
		return err
	}
	resp, err := wd.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusOK {
		return nil
	}
	return fmt.Errorf("storage: webdav MKCOL %q failed with status %d", cleanDir, resp.StatusCode)
}

// DeleteDirectory removes a collection and its contents via WebDAV DELETE.
func (wd *WebDAVDisk) DeleteDirectory(ctx context.Context, dirPath string) error {
	err := wd.Delete(ctx, dirPath)
	if errors.Is(err, ErrFileNotFound) {
		return nil
	}
	return err
}

// ListContents lists objects under prefix using WebDAV PROPFIND.
func (wd *WebDAVDisk) ListContents(ctx context.Context, prefix string, recursive bool) ([]ObjectInfo, error) {
	cleanPrefix, err := normalizeVirtualPrefix(prefix)
	if err != nil {
		return nil, err
	}
	depth := "1"
	if recursive {
		depth = "infinity"
	}
	entries, err := wd.propfind(ctx, cleanPrefix, depth)
	if err != nil {
		if errors.Is(err, ErrFileNotFound) {
			return nil, nil
		}
		return nil, err
	}
	var out []ObjectInfo
	for _, item := range entries {
		if item.Path == "" || item.Path == cleanPrefix {
			continue
		}
		if !recursive && cleanPrefix != "" {
			rel := strings.TrimPrefix(item.Path, cleanPrefix+"/")
			if strings.Contains(rel, "/") {
				continue
			}
		} else if !recursive && cleanPrefix == "" && strings.Contains(item.Path, "/") {
			continue
		}
		item.Visibility = wd.getVis(item.Path)
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// Checksum returns the SHA-256 hex digest of vpath.
func (wd *WebDAVDisk) Checksum(ctx context.Context, vpath string) (string, error) {
	info, err := wd.Stat(ctx, vpath)
	if err == nil && len(info.SHA256) == 64 {
		return info.SHA256, nil
	}
	data, err := wd.Get(ctx, vpath)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// Size returns the byte length of vpath.
func (wd *WebDAVDisk) Size(ctx context.Context, vpath string) (int64, error) {
	info, err := wd.Stat(ctx, vpath)
	if err != nil {
		return 0, err
	}
	return info.Size, nil
}

// LastModified returns the last modification timestamp of vpath.
func (wd *WebDAVDisk) LastModified(ctx context.Context, vpath string) (time.Time, error) {
	info, err := wd.Stat(ctx, vpath)
	if err != nil {
		return time.Time{}, err
	}
	return info.ModTime, nil
}

// GetVisibility returns the visibility setting of vpath.
func (wd *WebDAVDisk) GetVisibility(ctx context.Context, vpath string) (Visibility, error) {
	if !wd.Exists(ctx, vpath) {
		return "", ErrFileNotFound
	}
	cleanV, _ := NormalizeVirtualPath(vpath)
	return wd.getVis(cleanV), nil
}

// SetVisibility records the visibility of vpath.
func (wd *WebDAVDisk) SetVisibility(ctx context.Context, vpath string, vis Visibility) error {
	if vis != VisibilityPrivate && vis != VisibilityPublic {
		return fmt.Errorf("storage: invalid visibility %q", vis)
	}
	if !wd.Exists(ctx, vpath) {
		return ErrFileNotFound
	}
	cleanV, _ := NormalizeVirtualPath(vpath)
	wd.mu.Lock()
	wd.vis[cleanV] = vis
	wd.mu.Unlock()
	return nil
}

// FS returns a standard library io/fs.FS view over the WebDAVDisk.
func (wd *WebDAVDisk) FS() fs.FS {
	return &diskFSAdapter{disk: wd}
}

// Lock acquires an RFC 4918 exclusive write lock on vpath and returns the lock token.
func (wd *WebDAVDisk) Lock(ctx context.Context, vpath, owner string, ttl time.Duration) (string, error) {
	cleanV, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return "", err
	}
	if owner == "" {
		owner = "rawgo-webdav-client"
	}
	body := fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?><D:lockinfo xmlns:D="DAV:"><D:lockscope><D:exclusive/></D:lockscope><D:locktype><D:write/></D:locktype><D:owner>%s</D:owner></D:lockinfo>`, escapeXMLText(owner))
	req, err := wd.newRequest(ctx, "LOCK", wd.targetURL(cleanV), strings.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", `application/xml; charset="utf-8"`)
	req.Header.Set("Depth", "0")
	if ttl > 0 {
		req.Header.Set("Timeout", fmt.Sprintf("Second-%d", int64(ttl.Seconds())))
	}
	resp, err := wd.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode == http.StatusLocked {
		return "", ErrWebDAVLocked
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return "", fmt.Errorf("storage: webdav LOCK %q failed with status %d", cleanV, resp.StatusCode)
	}
	tokHdr := strings.TrimSpace(resp.Header.Get("Lock-Token"))
	tokHdr = strings.TrimPrefix(strings.TrimSuffix(tokHdr, ">"), "<")
	return tokHdr, nil
}

// Unlock releases an RFC 4918 write lock on vpath using lockToken.
func (wd *WebDAVDisk) Unlock(ctx context.Context, vpath, lockToken string) error {
	cleanV, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return err
	}
	req, err := wd.newRequest(ctx, "UNLOCK", wd.targetURL(cleanV), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Lock-Token", "<"+strings.TrimPrefix(strings.TrimSuffix(lockToken, ">"), "<")+">")
	resp, err := wd.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		return fmt.Errorf("storage: webdav UNLOCK %q failed with status %d", cleanV, resp.StatusCode)
	}
	return nil
}

// PropPatch sets or removes custom dead properties on vpath via RFC 4918 PROPPATCH.
func (wd *WebDAVDisk) PropPatch(ctx context.Context, vpath string, setProps map[string]string, removeNames []string) error {
	cleanV, err := NormalizeVirtualPath(vpath)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	buf.WriteString(`<?xml version="1.0" encoding="utf-8"?>` + "\n")
	buf.WriteString(`<D:propertyupdate xmlns:D="DAV:" xmlns:R="urn:rawgo:webdav:custom">`)
	if len(setProps) > 0 {
		buf.WriteString("<D:set><D:prop>")
		for k, v := range setProps {
			tag := sanitizeXMLPropName(k)
			buf.WriteString(fmt.Sprintf("<R:%s>%s</R:%s>", tag, escapeXMLText(v), tag))
		}
		buf.WriteString("</D:prop></D:set>")
	}
	if len(removeNames) > 0 {
		buf.WriteString("<D:remove><D:prop>")
		for _, k := range removeNames {
			tag := sanitizeXMLPropName(k)
			buf.WriteString(fmt.Sprintf("<R:%s/>", tag))
		}
		buf.WriteString("</D:prop></D:remove>")
	}
	buf.WriteString(`</D:propertyupdate>`)

	req, err := wd.newRequest(ctx, "PROPPATCH", wd.targetURL(cleanV), &buf)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", `application/xml; charset="utf-8"`)
	resp, err := wd.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusMultiStatus && resp.StatusCode != http.StatusOK {
		return fmt.Errorf("storage: webdav PROPPATCH %q failed with status %d", cleanV, resp.StatusCode)
	}
	return nil
}

func (wd *WebDAVDisk) getVis(cleanV string) Visibility {
	wd.mu.RLock()
	v := wd.vis[cleanV]
	wd.mu.RUnlock()
	if v == "" {
		return VisibilityPrivate
	}
	return v
}

func (wd *WebDAVDisk) propfind(ctx context.Context, cleanV, depth string) ([]ObjectInfo, error) {
	req, err := wd.newRequest(ctx, "PROPFIND", wd.targetURL(cleanV), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Depth", depth)
	resp, err := wd.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrFileNotFound
	}
	if resp.StatusCode != http.StatusMultiStatus && resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("storage: webdav PROPFIND %q failed with status %d", cleanV, resp.StatusCode)
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	return wd.parseMultistatusXML(raw)
}

func (wd *WebDAVDisk) parseMultistatusXML(raw []byte) ([]ObjectInfo, error) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	var out []ObjectInfo

	var cur ObjectInfo
	inResponse := false
	inResType := false
	var curElem string
	var textBuf strings.Builder

	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			local := strings.ToLower(t.Name.Local)
			switch local {
			case "response":
				inResponse = true
				cur = ObjectInfo{Visibility: VisibilityPrivate}
			case "resourcetype":
				if inResponse {
					inResType = true
				}
			case "collection":
				if inResponse && inResType {
					cur.IsDir = true
				}
			case "href", "displayname", "getcontentlength", "getcontenttype", "getetag", "getlastmodified":
				if inResponse {
					curElem = local
					textBuf.Reset()
				}
			}
		case xml.EndElement:
			local := strings.ToLower(t.Name.Local)
			switch local {
			case "resourcetype":
				inResType = false
			case "href", "displayname", "getcontentlength", "getcontenttype", "getetag", "getlastmodified":
				if inResponse && curElem == local {
					val := strings.TrimSpace(textBuf.String())
					switch local {
					case "href":
						uPath := val
						if u, err := url.Parse(val); err == nil && u.Path != "" {
							uPath = u.Path
						}
						if unescaped, err := url.PathUnescape(uPath); err == nil {
							uPath = unescaped
						}
						if wd.basePath != "" && strings.HasPrefix(uPath, wd.basePath) {
							uPath = strings.TrimPrefix(uPath, wd.basePath)
						}
						rel := strings.Trim(uPath, "/")
						cur.Path = rel
						if cur.Name == "" {
							cur.Name = path.Base(rel)
						}
					case "displayname":
						if val != "" {
							cur.Name = val
						}
					case "getcontentlength":
						if n, err := strconv.ParseInt(val, 10, 64); err == nil {
							cur.Size = n
						}
					case "getcontenttype":
						cur.ContentType = val
					case "getetag":
						cur.SHA256 = strings.Trim(val, `"`)
					case "getlastmodified":
						if tm, err := http.ParseTime(val); err == nil {
							cur.ModTime = tm.UTC()
						}
					}
					curElem = ""
				}
			case "response":
				if inResponse {
					out = append(out, cur)
					inResponse = false
				}
			}
		case xml.CharData:
			if inResponse && curElem != "" {
				textBuf.Write(t)
			}
		}
	}
	return out, nil
}
