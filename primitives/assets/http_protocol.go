package assets

import (
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"time"
)

var streamCopyBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 32*1024)
		return &b
	},
}

// AddVaryHeader appends one or more header names to w.Header()["Vary"] without duplicating
// existing header tokens or overwriting a wildcard "*".
func AddVaryHeader(h http.Header, headers ...string) {
	existing := h.Values("Vary")
	for _, v := range existing {
		if strings.TrimSpace(v) == "*" {
			return
		}
	}
	seen := make(map[string]bool)
	var list []string
	for _, line := range existing {
		for _, part := range strings.Split(line, ",") {
			canon := http.CanonicalHeaderKey(strings.TrimSpace(part))
			if canon != "" {
				lower := strings.ToLower(canon)
				if !seen[lower] {
					seen[lower] = true
					list = append(list, canon)
				}
			}
		}
	}
	changed := false
	for _, hdr := range headers {
		canon := http.CanonicalHeaderKey(strings.TrimSpace(hdr))
		if canon != "" {
			lower := strings.ToLower(canon)
			if !seen[lower] {
				seen[lower] = true
				list = append(list, canon)
				changed = true
			}
		}
	}
	if changed {
		h.Set("Vary", strings.Join(list, ", "))
	}
}

type codingPreference struct {
	coding string
	q      float64
}

// NegotiateEncoding selects the best representation coding based on the request's RFC 9110
// Accept-Encoding header and the set of available codings (which always includes "identity").
// Returns ("", false) when the client explicitly rejects all available representations (406 Not Acceptable).
func NegotiateEncoding(acceptEncoding string, available map[string]bool) (string, bool) {
	if available == nil {
		available = map[string]bool{"identity": true}
	}
	trimmed := strings.TrimSpace(acceptEncoding)
	if trimmed == "" {
		if available["identity"] {
			return "identity", true
		}
		return "", false
	}

	var prefs []codingPreference
	explicit := make(map[string]float64)
	wildcardQ := -1.0

	for _, part := range strings.Split(trimmed, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		segments := strings.Split(part, ";")
		coding := strings.ToLower(strings.TrimSpace(segments[0]))
		if coding == "x-gzip" {
			coding = "gzip"
		}
		q := 1.0
		valid := true
		for _, param := range segments[1:] {
			param = strings.TrimSpace(param)
			if param == "" {
				continue
			}
			kv := strings.SplitN(param, "=", 2)
			if len(kv) != 2 || !strings.EqualFold(strings.TrimSpace(kv[0]), "q") {
				continue
			}
			qStr := strings.TrimSpace(kv[1])
			// RFC 9110 Section 12.4.2: qvalue is 0 ("." 0*3DIGIT) / 1 ("." 0*3("0"))
			val, err := strconv.ParseFloat(qStr, 64)
			if err != nil || val < 0.0 || val > 1.0 {
				valid = false
				break
			}
			q = val
		}
		if !valid {
			continue
		}
		if coding == "*" {
			wildcardQ = q
		} else {
			explicit[coding] = q
			prefs = append(prefs, codingPreference{coding: coding, q: q})
		}
	}

	// Deterministic candidate order: prefer compressed over identity when q values are equal
	candidates := []string{"gzip", "deflate", "identity"}
	bestCoding := ""
	bestQ := -1.0

	for _, cand := range candidates {
		if !available[cand] {
			continue
		}
		var q float64
		if expQ, ok := explicit[cand]; ok {
			q = expQ
		} else if wildcardQ >= 0 {
			q = wildcardQ
		} else if cand == "identity" {
			// RFC 9110 Section 12.5.3: identity is acceptable by default unless excluded by identity;q=0 or *;q=0
			q = 0.0001
		} else {
			q = 0.0
		}
		if q > 0 && q > bestQ {
			bestQ = q
			bestCoding = cand
		}
	}

	if bestCoding == "" {
		return "", false
	}
	return bestCoding, true
}

// EvaluateConditional evaluates RFC 9110 Section 13.2.2 conditional headers (If-Match,
// If-Unmodified-Since, If-None-Match, If-Modified-Since) against the selected representation's
// ETag and Last-Modified timestamp.
func EvaluateConditional(w http.ResponseWriter, r *http.Request, etag string, lastModified time.Time) (handled bool, status int) {
	if r == nil {
		return false, 0
	}

	// Step 1: If-Match (strong comparison)
	if im := strings.TrimSpace(r.Header.Get("If-Match")); im != "" {
		if !matchETagStrongList(im, etag) {
			writePreconditionFailed(w)
			return true, http.StatusPreconditionFailed
		}
	} else if ius := strings.TrimSpace(r.Header.Get("If-Unmodified-Since")); ius != "" && !lastModified.IsZero() {
		// Step 2: If-Unmodified-Since (evaluated only when If-Match is absent)
		if parsed, err := http.ParseTime(ius); err == nil {
			if lastModified.Truncate(time.Second).After(parsed.Truncate(time.Second)) {
				writePreconditionFailed(w)
				return true, http.StatusPreconditionFailed
			}
		}
	}

	// Step 3: If-None-Match (weak comparison)
	if inmValues := r.Header.Values("If-None-Match"); len(inmValues) > 0 {
		combinedINM := strings.TrimSpace(strings.Join(inmValues, ", "))
		if combinedINM != "" {
			if matchETagWeakList(combinedINM, etag) {
				if r.Method == http.MethodGet || r.Method == http.MethodHead {
					writeNotModified(w)
					return true, http.StatusNotModified
				}
				writePreconditionFailed(w)
				return true, http.StatusPreconditionFailed
			}
			// RFC 9110 Section 13.1.2: When If-None-Match is present and fails, MUST ignore If-Modified-Since
			return false, 0
		}
	}

	// Step 4: If-Modified-Since (evaluated only when If-None-Match is absent and method is GET/HEAD)
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && !lastModified.IsZero() {
		if ims := strings.TrimSpace(r.Header.Get("If-Modified-Since")); ims != "" {
			if parsed, err := http.ParseTime(ims); err == nil {
				if !lastModified.Truncate(time.Second).After(parsed.Truncate(time.Second)) {
					writeNotModified(w)
					return true, http.StatusNotModified
				}
			}
		}
	}

	return false, 0
}

func writeNotModified(w http.ResponseWriter) {
	// RFC 9110 Section 15.4.5: 304 response MUST NOT contain a message body and removes Content-Length/Content-Type
	h := w.Header()
	h.Del("Content-Type")
	h.Del("Content-Length")
	h.Del("Content-Encoding")
	h.Del("Accept-Ranges")
	w.WriteHeader(http.StatusNotModified)
}

func writePreconditionFailed(w http.ResponseWriter) {
	h := w.Header()
	h.Del("Content-Length")
	h.Del("Content-Encoding")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusPreconditionFailed)
}

// matchETagStrong compares two entity tags using RFC 9110 Section 13.1.1 strong comparison:
// neither tag may be weak ("W/"), both must be properly quoted, and they must match byte-for-byte.
func matchETagStrong(tag1, tag2 string) bool {
	t1 := strings.TrimSpace(tag1)
	t2 := strings.TrimSpace(tag2)
	if t1 == "" || t2 == "" {
		return false
	}
	if strings.HasPrefix(t1, "W/") || strings.HasPrefix(t1, "w/") ||
		strings.HasPrefix(t2, "W/") || strings.HasPrefix(t2, "w/") {
		return false
	}
	if len(t1) < 2 || t1[0] != '"' || t1[len(t1)-1] != '"' {
		return false
	}
	return t1 == t2
}

// matchETagWeak compares two entity tags using RFC 9110 Section 13.1.2 weak comparison:
// optional "W/" prefixes are stripped and the quoted opaque-tags are compared byte-for-byte.
func matchETagWeak(tag1, tag2 string) bool {
	o1, ok1 := extractETagOpaque(tag1)
	o2, ok2 := extractETagOpaque(tag2)
	if !ok1 || !ok2 {
		return false
	}
	return o1 == o2
}

func extractETagOpaque(raw string) (string, bool) {
	t := strings.TrimSpace(raw)
	if strings.HasPrefix(t, "W/") || strings.HasPrefix(t, "w/") {
		t = strings.TrimSpace(t[2:])
	}
	if len(t) < 2 || t[0] != '"' || t[len(t)-1] != '"' {
		return "", false
	}
	return t, true
}

func matchETagStrongList(headerVal, currentETag string) bool {
	if currentETag == "" {
		return false
	}
	if strings.TrimSpace(headerVal) == "*" {
		return true
	}
	for _, item := range splitETagList(headerVal) {
		if matchETagStrong(item, currentETag) {
			return true
		}
	}
	return false
}

func matchETagWeakList(headerVal, currentETag string) bool {
	if currentETag == "" {
		return false
	}
	if strings.TrimSpace(headerVal) == "*" {
		return true
	}
	for _, item := range splitETagList(headerVal) {
		if matchETagWeak(item, currentETag) {
			return true
		}
	}
	return false
}

func splitETagList(headerVal string) []string {
	var tags []string
	inQuotes := false
	start := 0
	for i := 0; i < len(headerVal); i++ {
		ch := headerVal[i]
		if ch == '\\' && inQuotes && i+1 < len(headerVal) {
			i++
			continue
		}
		if ch == '"' {
			inQuotes = !inQuotes
		} else if ch == ',' && !inQuotes {
			if tok := strings.TrimSpace(headerVal[start:i]); tok != "" {
				tags = append(tags, tok)
			}
			start = i + 1
		}
	}
	if tok := strings.TrimSpace(headerVal[start:]); tok != "" {
		tags = append(tags, tok)
	}
	return tags
}

type byteRange struct {
	start  int64
	length int64
}

func (br byteRange) contentRangeHeader(totalSize int64) string {
	return fmt.Sprintf("bytes %d-%d/%d", br.start, br.start+br.length-1, totalSize)
}

// evaluateIfRange checks RFC 9110 Section 13.1.5 If-Range.
// Returns true if the Range header should be honored, or false if the full 200 OK representation must be served.
func evaluateIfRange(r *http.Request, etag string, lastModified time.Time) bool {
	if r == nil {
		return true
	}
	ir := strings.TrimSpace(r.Header.Get("If-Range"))
	if ir == "" {
		return true
	}
	// Entity-tag in If-Range requires strong comparison
	if strings.HasPrefix(ir, `"`) || strings.HasPrefix(ir, "W/") || strings.HasPrefix(ir, "w/") {
		return matchETagStrong(ir, etag)
	}
	// HTTP-date in If-Range requires exact second match against Last-Modified
	if lastModified.IsZero() {
		return false
	}
	parsed, err := http.ParseTime(ir)
	if err != nil {
		return false
	}
	return parsed.Truncate(time.Second).Equal(lastModified.Truncate(time.Second))
}

type rangeParseOutcome int

const (
	rangeNone rangeParseOutcome = iota
	rangeSatisfiable
	rangeUnsatisfiable
)

// parseByteRanges parses an RFC 9110 Section 14.1.2 Range header against size and maxParts.
func parseByteRanges(rangeHeader string, size int64, maxParts int) ([]byteRange, rangeParseOutcome) {
	trimmed := strings.TrimSpace(rangeHeader)
	if trimmed == "" {
		return nil, rangeNone
	}
	if !strings.HasPrefix(trimmed, "bytes=") {
		// Ignore unknown range units per RFC 9110 Section 14.2
		return nil, rangeNone
	}
	specSet := strings.TrimSpace(strings.TrimPrefix(trimmed, "bytes="))
	if specSet == "" {
		return nil, rangeUnsatisfiable
	}
	parts := strings.Split(specSet, ",")
	if maxParts <= 0 {
		maxParts = DefaultMaxRangeParts
	}
	if len(parts) > maxParts {
		return nil, rangeUnsatisfiable
	}

	var ranges []byteRange
	var totalRequested int64

	for _, part := range parts {
		part = strings.TrimSpace(part)
		dash := strings.IndexByte(part, '-')
		if dash < 0 {
			return nil, rangeUnsatisfiable
		}
		startStr := strings.TrimSpace(part[:dash])
		endStr := strings.TrimSpace(part[dash+1:])

		if startStr == "" {
			// Suffix byte-range-spec: "-<suffix-length>"
			if endStr == "" || strings.HasPrefix(endStr, "-") || strings.HasPrefix(endStr, "+") {
				return nil, rangeUnsatisfiable
			}
			suffixLen, err := strconv.ParseInt(endStr, 10, 64)
			if err != nil || suffixLen <= 0 {
				return nil, rangeUnsatisfiable
			}
			if size == 0 {
				continue
			}
			if suffixLen > size {
				suffixLen = size
			}
			br := byteRange{
				start:  size - suffixLen,
				length: suffixLen,
			}
			ranges = append(ranges, br)
			totalRequested += br.length
		} else {
			if strings.HasPrefix(startStr, "-") || strings.HasPrefix(startStr, "+") {
				return nil, rangeUnsatisfiable
			}
			start, err := strconv.ParseInt(startStr, 10, 64)
			if err != nil || start < 0 {
				return nil, rangeUnsatisfiable
			}
			var end int64
			if endStr == "" {
				end = size - 1
			} else {
				if strings.HasPrefix(endStr, "-") || strings.HasPrefix(endStr, "+") {
					return nil, rangeUnsatisfiable
				}
				end, err = strconv.ParseInt(endStr, 10, 64)
				if err != nil || end < start {
					return nil, rangeUnsatisfiable
				}
			}
			if size == 0 || start >= size {
				continue
			}
			if end >= size {
				end = size - 1
			}
			br := byteRange{
				start:  start,
				length: end - start + 1,
			}
			ranges = append(ranges, br)
			totalRequested += br.length
		}
	}

	if len(ranges) == 0 {
		return nil, rangeUnsatisfiable
	}
	// Anti-amplification guard: reject overlapping/coalesced range sets whose sum exceeds the representation size
	if size > 0 && totalRequested > size {
		return nil, rangeUnsatisfiable
	}
	return ranges, rangeSatisfiable
}

func serveStreamOrRanges(
	w http.ResponseWriter,
	r *http.Request,
	contentType string,
	etag string,
	lastModified time.Time,
	size int64,
	rs io.ReadSeeker,
	maxRangeParts int,
) (status int, bytesWritten int64, isRange bool, err error) {
	w.Header().Set("Accept-Ranges", "bytes")

	rangeHdr := strings.TrimSpace(r.Header.Get("Range"))
	if rangeHdr != "" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		if evaluateIfRange(r, etag, lastModified) {
			ranges, outcome := parseByteRanges(rangeHdr, size, maxRangeParts)
			if outcome == rangeUnsatisfiable {
				h := w.Header()
				h.Del("Content-Encoding")
				h.Set("Content-Range", fmt.Sprintf("bytes */%d", size))
				h.Set("Cache-Control", "no-store")
				h.Set("Content-Type", "text/plain; charset=utf-8")
				h.Set("X-Content-Type-Options", "nosniff")
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return http.StatusRequestedRangeNotSatisfiable, 0, true, nil
			}
			if outcome == rangeSatisfiable && len(ranges) == 1 {
				br := ranges[0]
				w.Header().Set("Content-Type", contentType)
				w.Header().Set("Content-Range", br.contentRangeHeader(size))
				w.Header().Set("Content-Length", strconv.FormatInt(br.length, 10))
				w.WriteHeader(http.StatusPartialContent)
				if r.Method == http.MethodHead {
					return http.StatusPartialContent, 0, true, nil
				}
				if _, seekErr := rs.Seek(br.start, io.SeekStart); seekErr != nil {
					return http.StatusPartialContent, 0, true, seekErr
				}
				n, copyErr := copyWithContext(r, w, io.LimitReader(rs, br.length))
				return http.StatusPartialContent, n, true, copyErr
			}
			if outcome == rangeSatisfiable && len(ranges) > 1 {
				boundary := computeMultipartBoundary(etag, ranges)
				totalMultiLen := measureMultipartRangesLength(ranges, contentType, size, boundary)
				w.Header().Set("Content-Type", "multipart/byteranges; boundary="+boundary)
				w.Header().Set("Content-Length", strconv.FormatInt(totalMultiLen, 10))
				w.WriteHeader(http.StatusPartialContent)
				if r.Method == http.MethodHead {
					return http.StatusPartialContent, 0, true, nil
				}
				cw := &countingWriter{w: w}
				mw := multipart.NewWriter(cw)
				_ = mw.SetBoundary(boundary)
				for _, br := range ranges {
					if r.Context().Err() != nil {
						return http.StatusPartialContent, cw.n, true, r.Context().Err()
					}
					partHdr := make(textproto.MIMEHeader)
					partHdr.Set("Content-Type", contentType)
					partHdr.Set("Content-Range", br.contentRangeHeader(size))
					pw, partErr := mw.CreatePart(partHdr)
					if partErr != nil {
						return http.StatusPartialContent, cw.n, true, partErr
					}
					if _, seekErr := rs.Seek(br.start, io.SeekStart); seekErr != nil {
						return http.StatusPartialContent, cw.n, true, seekErr
					}
					if _, copyErr := io.Copy(pw, io.LimitReader(rs, br.length)); copyErr != nil {
						return http.StatusPartialContent, cw.n, true, copyErr
					}
				}
				_ = mw.Close()
				return http.StatusPartialContent, cw.n, true, nil
			}
		}
	}

	// Full 200 OK response
	w.Header().Set("Content-Type", contentType)
	if size >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return http.StatusOK, 0, false, nil
	}
	if _, seekErr := rs.Seek(0, io.SeekStart); seekErr != nil {
		return http.StatusOK, 0, false, seekErr
	}
	n, copyErr := copyWithContext(r, w, rs)
	return http.StatusOK, n, false, copyErr
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (cw *countingWriter) Write(p []byte) (int, error) {
	written, err := cw.w.Write(p)
	cw.n += int64(written)
	return written, err
}

func computeMultipartBoundary(etag string, ranges []byteRange) string {
	clean := strings.Trim(etag, `"W/ `)
	if len(clean) > 16 {
		clean = clean[:16]
	}
	if clean == "" {
		clean = "rawgoassets"
	}
	return fmt.Sprintf("rawgo_range_%s_%d", clean, len(ranges))
}

func measureMultipartRangesLength(ranges []byteRange, contentType string, totalSize int64, boundary string) int64 {
	var cw countingWriter
	cw.w = io.Discard
	mw := multipart.NewWriter(&cw)
	_ = mw.SetBoundary(boundary)
	for _, br := range ranges {
		partHdr := make(textproto.MIMEHeader)
		partHdr.Set("Content-Type", contentType)
		partHdr.Set("Content-Range", br.contentRangeHeader(totalSize))
		_, _ = mw.CreatePart(partHdr)
		cw.n += br.length
	}
	_ = mw.Close()
	return cw.n
}

func copyWithContext(r *http.Request, dst io.Writer, src io.Reader) (int64, error) {
	ctx := r.Context()
	bufPtr := streamCopyBufPool.Get().(*[]byte)
	buf := *bufPtr
	defer streamCopyBufPool.Put(bufPtr)
	var written int64
	for {
		if err := ctx.Err(); err != nil {
			return written, err
		}
		nr, er := src.Read(buf)
		if nr > 0 {
			nw, ew := dst.Write(buf[:nr])
			if nw < 0 || nr < nw {
				nw = 0
			}
			written += int64(nw)
			if ew != nil {
				return written, ew
			}
			if nr != nw {
				return written, io.ErrShortWrite
			}
		}
		if er != nil {
			if er == io.EOF {
				return written, nil
			}
			return written, er
		}
	}
}
