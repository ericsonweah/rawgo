package mime

import (
	"bytes"
	"context"
	"fmt"
	"io"
	stdmultipart "mime/multipart"
	"net/textproto"
	"os"
	"strings"
	"sync"
)

// MultipartMode controls how MultipartReader interprets part headers and transfer encodings.
type MultipartMode string

const (
	// MultipartModeFormData follows RFC 7578 rules for browser multipart/form-data uploads.
	// It requires "form-data" Content-Disposition and does NOT automatically decode Content-Transfer-Encoding.
	MultipartModeFormData MultipartMode = "form_data"
	// MultipartModeMIME follows RFC 2045/2046 rules for general multipart/* bodies.
	// It automatically decodes Content-Transfer-Encoding (base64, quoted-printable, 7bit, 8bit, binary)
	// unless DisableAutoDecode is set.
	MultipartModeMIME MultipartMode = "mime"
)

// MultipartLimits defines explicit cumulative and per-part resource budgets for multipart streaming.
// All limits are enforced across the entire root operation, including nested multipart parts.
type MultipartLimits struct {
	// MaxTotalBytes is the maximum cumulative raw input bytes across the entire multipart stream.
	// Default: 32 MiB.
	MaxTotalBytes int64
	// MaxPartBytes is the maximum raw bytes allowed for any single part body.
	// Default: 10 MiB.
	MaxPartBytes int64
	// MaxDecodedBytes is the maximum cumulative decoded bytes across all parts when transfer-encoding decoding is active.
	// Default: 32 MiB.
	MaxDecodedBytes int64
	// MaxParts is the maximum total number of parts across the root and all nested multipart readers.
	// Default: 64.
	MaxParts int
	// MaxNestedDepth is the maximum allowed multipart nesting depth (root = 1).
	// Default: 3.
	MaxNestedDepth int
	// MaxHeaderBytes is the maximum byte size of headers for a single part.
	// Default: 16 KiB.
	MaxHeaderBytes int
	// MaxHeadersPerPart is the maximum number of header fields/values per part.
	// Default: 32.
	MaxHeadersPerPart int
	// MaxMemoryBytes is the maximum cumulative in-memory bytes when buffering parts via SpillPart / ReadAllParts.
	// Default: 4 MiB.
	MaxMemoryBytes int64
	// AllowDiskSpill permits SpillPart / ReadAllParts to spill beyond MaxMemoryBytes to temporary files (up to MaxPartBytes/MaxTotalBytes).
	// Default: false (in-memory only unless explicitly opted in).
	AllowDiskSpill bool
	// TempDir is the directory for temporary spill files when AllowDiskSpill is true. Empty uses os.TempDir().
	TempDir string
	// Mode selects RFC 7578 form-data semantics vs RFC 2046 MIME semantics.
	// Default: MultipartModeFormData.
	Mode MultipartMode
	// DisableAutoDecode disables automatic Content-Transfer-Encoding decoding even in MultipartModeMIME.
	DisableAutoDecode bool
	// CharsetDecoder is an optional decoder for non-UTF-8 header parameters.
	CharsetDecoder CharsetDecoder
}

// DefaultMultipartLimits returns conservative, production-safe multipart streaming limits.
func DefaultMultipartLimits() MultipartLimits {
	return MultipartLimits{
		MaxTotalBytes:     32 << 20, // 32 MiB
		MaxPartBytes:      10 << 20, // 10 MiB
		MaxDecodedBytes:   32 << 20, // 32 MiB
		MaxParts:          64,
		MaxNestedDepth:    3,
		MaxHeaderBytes:    16 << 10, // 16 KiB
		MaxHeadersPerPart: 32,
		MaxMemoryBytes:    4 << 20, // 4 MiB
		AllowDiskSpill:    false,
		Mode:              MultipartModeFormData,
	}
}

func normalizeMultipartLimits(l MultipartLimits) MultipartLimits {
	def := DefaultMultipartLimits()
	if l.MaxTotalBytes <= 0 {
		l.MaxTotalBytes = def.MaxTotalBytes
	}
	if l.MaxPartBytes <= 0 {
		l.MaxPartBytes = def.MaxPartBytes
	}
	if l.MaxDecodedBytes <= 0 {
		l.MaxDecodedBytes = def.MaxDecodedBytes
	}
	if l.MaxParts <= 0 {
		l.MaxParts = def.MaxParts
	}
	if l.MaxNestedDepth <= 0 {
		l.MaxNestedDepth = def.MaxNestedDepth
	}
	if l.MaxHeaderBytes <= 0 {
		l.MaxHeaderBytes = def.MaxHeaderBytes
	}
	if l.MaxHeadersPerPart <= 0 {
		l.MaxHeadersPerPart = def.MaxHeadersPerPart
	}
	if l.MaxMemoryBytes <= 0 {
		l.MaxMemoryBytes = def.MaxMemoryBytes
	}
	if l.Mode == "" {
		l.Mode = MultipartModeFormData
	}
	return l
}

// ValidateBoundary validates a multipart boundary string according to RFC 2046 §5.1.1.
// A valid boundary is 1..70 characters drawn from the RFC 2046 bchars set, cannot end with a space,
// and cannot contain CR, LF, NUL, or control characters.
func ValidateBoundary(boundary string) error {
	if boundary == "" {
		return newError(CodeInvalidBoundary, ErrInvalidBoundary, "ValidateBoundary", "boundary", "boundary cannot be empty")
	}
	if len(boundary) > 70 {
		return newError(CodeInvalidBoundary, ErrInvalidBoundary, "ValidateBoundary", boundary,
			fmt.Sprintf("boundary length %d exceeds RFC 2046 maximum of 70", len(boundary)))
	}
	if boundary[len(boundary)-1] == ' ' {
		return newError(CodeInvalidBoundary, ErrInvalidBoundary, "ValidateBoundary", boundary, "boundary cannot end with a space")
	}
	for i := 0; i < len(boundary); i++ {
		c := boundary[i]
		if c == '\r' || c == '\n' || c == 0 {
			return newError(CodeHeaderInjection, ErrHeaderInjection, "ValidateBoundary", boundary, "boundary contains CR, LF, or NUL")
		}
		if !isBoundaryChar(c) {
			return newError(CodeInvalidBoundary, ErrInvalidBoundary, "ValidateBoundary", boundary,
				fmt.Sprintf("invalid character %q at index %d in boundary", c, i))
		}
	}
	return nil
}

func isBoundaryChar(c byte) bool {
	if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
		return true
	}
	switch c {
	case '\'', '(', ')', '+', '_', ',', '-', '.', '/', ':', '=', '?', ' ':
		return true
	}
	return false
}

// multipartBudget tracks cumulative consumption across a root MultipartReader and all nested readers.
type multipartBudget struct {
	mu               sync.Mutex
	limits           MultipartLimits
	totalRawBytes    int64
	totalDecoded     int64
	totalParts       int
	totalMemoryBytes int64
	inHeaderPhase    bool
	headerPhaseBytes int64
	spilledFiles     []string
}

func (b *multipartBudget) addRawBytes(n int64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.totalRawBytes += n
	if b.totalRawBytes > b.limits.MaxTotalBytes {
		return newError(CodeMaxTotalBytesExceeded, ErrMaxTotalBytesExceeded, "MultipartReader", "",
			fmt.Sprintf("total input bytes %d exceeded limit %d", b.totalRawBytes, b.limits.MaxTotalBytes))
	}
	if b.inHeaderPhase {
		b.headerPhaseBytes += n
		// Allow boundary + preamble slack of 4 KiB plus MaxHeaderBytes during NextRawPart transition.
		maxPhase := int64(b.limits.MaxHeaderBytes) + 4096
		if b.headerPhaseBytes > maxPhase {
			return newError(CodeMaxHeaderBytesExceeded, ErrMaxHeaderBytesExceeded, "MultipartReader.NextPart", "",
				fmt.Sprintf("header/preamble scan bytes %d exceeded limit %d", b.headerPhaseBytes, b.limits.MaxHeaderBytes))
		}
	}
	return nil
}

func (b *multipartBudget) beginHeaderPhase() {
	b.mu.Lock()
	b.inHeaderPhase = true
	b.headerPhaseBytes = 0
	b.mu.Unlock()
}

func (b *multipartBudget) endHeaderPhase() {
	b.mu.Lock()
	b.inHeaderPhase = false
	b.headerPhaseBytes = 0
	b.mu.Unlock()
}

func (b *multipartBudget) addDecodedBytes(n int64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.totalDecoded += n
	if b.totalDecoded > b.limits.MaxDecodedBytes {
		return newError(CodeMaxDecodedBytesExceeded, ErrMaxDecodedBytesExceeded, "MultipartReader", "",
			fmt.Sprintf("cumulative decoded bytes %d exceeded limit %d", b.totalDecoded, b.limits.MaxDecodedBytes))
	}
	return nil
}

func (b *multipartBudget) claimPart() (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.totalParts++
	if b.totalParts > b.limits.MaxParts {
		return b.totalParts, newError(CodeMaxPartsExceeded, ErrMaxPartsExceeded, "MultipartReader.NextPart", "",
			fmt.Sprintf("part count %d exceeded limit %d", b.totalParts, b.limits.MaxParts))
	}
	return b.totalParts, nil
}

func (b *multipartBudget) registerSpillFile(path string) {
	b.mu.Lock()
	b.spilledFiles = append(b.spilledFiles, path)
	b.mu.Unlock()
}

func (b *multipartBudget) cleanupSpillFiles() error {
	b.mu.Lock()
	files := b.spilledFiles
	b.spilledFiles = nil
	b.totalMemoryBytes = 0
	b.mu.Unlock()

	var firstErr error
	for _, f := range files {
		if err := os.Remove(f); err != nil && !os.IsNotExist(err) && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

type rootBudgetReader struct {
	ctx        context.Context
	r          io.Reader
	budget     *multipartBudget
	stickyErr  error
	sawRealEOF bool
}

func (r *rootBudgetReader) Read(p []byte) (int, error) {
	if r.stickyErr != nil {
		return 0, r.stickyErr
	}
	if err := r.ctx.Err(); err != nil {
		r.stickyErr = err
		return 0, err
	}
	n, err := r.r.Read(p)
	if n > 0 {
		if bErr := r.budget.addRawBytes(int64(n)); bErr != nil {
			r.stickyErr = bErr
			return n, bErr
		}
	}
	if err == io.EOF {
		r.sawRealEOF = true
	}
	return n, err
}

// MultipartReader streams multipart/form-data and general multipart/* bodies under strict cumulative limits.
type MultipartReader struct {
	ctx        context.Context
	rawReader  *stdmultipart.Reader
	rootTrack  *rootBudgetReader
	budget     *multipartBudget
	depth      int
	boundary   string
	activePart *StreamingPart
	closed     bool
}

// NewMultipartReader creates a bounded streaming MultipartReader for the given boundary.
func NewMultipartReader(ctx context.Context, r io.Reader, boundary string, limits ...MultipartLimits) (*MultipartReader, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if r == nil {
		return nil, newError(CodeMultipartMalformed, ErrMultipartMalformed, "NewMultipartReader", "", "nil reader")
	}
	if err := ValidateBoundary(boundary); err != nil {
		return nil, err
	}
	var lim MultipartLimits
	if len(limits) > 0 {
		lim = limits[0]
	}
	lim = normalizeMultipartLimits(lim)

	budget := &multipartBudget{limits: lim}
	track := &rootBudgetReader{
		ctx:    ctx,
		r:      r,
		budget: budget,
	}
	return &MultipartReader{
		ctx:       ctx,
		rawReader: stdmultipart.NewReader(track, boundary),
		rootTrack: track,
		budget:    budget,
		depth:     1,
		boundary:  boundary,
	}, nil
}

// NewMultipartReaderFromContentType parses a Content-Type header (e.g. "multipart/form-data; boundary=...")
// and returns a configured MultipartReader.
func NewMultipartReaderFromContentType(ctx context.Context, r io.Reader, contentType string, limits ...MultipartLimits) (*MultipartReader, MediaType, error) {
	mt, err := ParseMediaType(contentType)
	if err != nil {
		return nil, MediaType{}, err
	}
	if !mt.IsMultipart() {
		return nil, mt, newError(CodeInvalidMediaType, ErrInvalidMediaType, "NewMultipartReaderFromContentType", contentType,
			fmt.Sprintf("media type %q is not multipart/*", mt.Essence()))
	}
	boundary := mt.Params["boundary"]
	if boundary == "" {
		return nil, mt, newError(CodeInvalidBoundary, ErrInvalidBoundary, "NewMultipartReaderFromContentType", contentType,
			"multipart Content-Type is missing boundary parameter")
	}
	var lim MultipartLimits
	if len(limits) > 0 {
		lim = limits[0]
	} else {
		lim = DefaultMultipartLimits()
		if mt.Essence() != "multipart/form-data" {
			lim.Mode = MultipartModeMIME
		}
	}
	mr, err := NewMultipartReader(ctx, r, boundary, lim)
	if err != nil {
		return nil, mt, err
	}
	return mr, mt, nil
}

// NextPart advances to the next part in the multipart stream.
// If the previous part was not fully read, NextPart drains its remaining bytes within the configured
// MaxPartBytes and MaxTotalBytes limits before advancing.
// At the end of the multipart stream, NextPart returns (nil, io.EOF).
func (mr *MultipartReader) NextPart() (*StreamingPart, error) {
	if mr.closed {
		return nil, io.EOF
	}
	if err := mr.ctx.Err(); err != nil {
		return nil, err
	}
	if mr.activePart != nil {
		if err := mr.activePart.Close(); err != nil {
			return nil, err
		}
		mr.activePart = nil
	}

	mr.budget.beginHeaderPhase()
	rawPart, err := mr.rawReader.NextRawPart()
	mr.budget.endHeaderPhase()

	if err != nil {
		if mr.rootTrack != nil && mr.rootTrack.stickyErr != nil {
			return nil, mr.rootTrack.stickyErr
		}
		if err == io.EOF {
			return nil, io.EOF
		}
		if err == io.ErrUnexpectedEOF || strings.Contains(strings.ToLower(err.Error()), "eof") {
			return nil, newError(CodeMultipartTruncated, ErrMultipartTruncated, "MultipartReader.NextPart", mr.boundary, err.Error())
		}
		return nil, newError(CodeMultipartMalformed, ErrMultipartMalformed, "MultipartReader.NextPart", mr.boundary, err.Error())
	}

	partIndex, err := mr.budget.claimPart()
	if err != nil {
		_ = rawPart.Close()
		return nil, err
	}

	// Enforce MaxHeaderBytes and MaxHeadersPerPart on the parsed MIMEHeader.
	headerBytes, headerCount := measureMIMEHeader(rawPart.Header)
	if headerCount > mr.budget.limits.MaxHeadersPerPart {
		_ = rawPart.Close()
		return nil, newError(CodeMaxHeaderBytesExceeded, ErrMaxHeaderBytesExceeded, "MultipartReader.NextPart", "",
			fmt.Sprintf("part %d header count %d exceeded limit %d", partIndex, headerCount, mr.budget.limits.MaxHeadersPerPart))
	}
	if headerBytes > mr.budget.limits.MaxHeaderBytes {
		_ = rawPart.Close()
		return nil, newError(CodeMaxHeaderBytesExceeded, ErrMaxHeaderBytesExceeded, "MultipartReader.NextPart", "",
			fmt.Sprintf("part %d header bytes %d exceeded limit %d", partIndex, headerBytes, mr.budget.limits.MaxHeaderBytes))
	}

	sp, err := newStreamingPart(mr, rawPart, partIndex)
	if err != nil {
		_ = rawPart.Close()
		return nil, err
	}
	mr.activePart = sp
	return sp, nil
}

// Close closes the active part (if any) and removes any temporary files spilled during the operation.
func (mr *MultipartReader) Close() error {
	mr.closed = true
	var firstErr error
	if mr.activePart != nil {
		if err := mr.activePart.Close(); err != nil {
			firstErr = err
		}
		mr.activePart = nil
	}
	if err := mr.budget.cleanupSpillFiles(); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

// Cleanup removes any temporary files spilled to disk during this multipart operation.
func (mr *MultipartReader) Cleanup() error {
	return mr.budget.cleanupSpillFiles()
}

func measureMIMEHeader(h textproto.MIMEHeader) (totalBytes int, totalFields int) {
	for k, vals := range h {
		for _, v := range vals {
			totalFields++
			totalBytes += len(k) + 2 + len(v) + 2
		}
	}
	return totalBytes, totalFields
}

// StreamingPart represents a single streamed part in a multipart message or form-data payload.
type StreamingPart struct {
	parent            *MultipartReader
	rawPart           *stdmultipart.Part
	bodyReader        io.Reader
	Index             int
	Depth             int
	Header            textproto.MIMEHeader
	MediaType         MediaType
	Disposition       ContentDisposition
	ContentID         string
	TransferEncoding  TransferEncoding
	RawBytesRead      int64
	DecodedBytesRead  int64
	closed            bool
	nestedCreated     bool
}

func newStreamingPart(parent *MultipartReader, rawPart *stdmultipart.Part, index int) (*StreamingPart, error) {
	sp := &StreamingPart{
		parent:  parent,
		rawPart: rawPart,
		Index:   index,
		Depth:   parent.depth,
		Header:  rawPart.Header,
	}

	// Parse Content-Type if present; default depends on mode.
	rawCT := strings.TrimSpace(rawPart.Header.Get("Content-Type"))
	if rawCT != "" {
		mt, err := ParseMediaType(rawCT)
		if err != nil {
			return nil, err
		}
		sp.MediaType = mt
	} else {
		sp.MediaType = MediaType{Type: "text", Subtype: "plain", BaseSubtype: "plain"}
	}

	// Parse Content-Disposition if present (required in MultipartModeFormData).
	rawCD := strings.TrimSpace(rawPart.Header.Get("Content-Disposition"))
	if rawCD != "" {
		dispCtx := ContextEmailMIME
		if parent.budget.limits.Mode == MultipartModeFormData {
			dispCtx = ContextMultipartFormData
		}
		cd, err := ParseContentDisposition(rawCD, dispCtx, HeaderParseOptions{
			CharsetDecoder:      parent.budget.limits.CharsetDecoder,
			AllowUnsafeFilename: false,
		})
		if err != nil {
			return nil, err
		}
		sp.Disposition = cd
	} else if parent.budget.limits.Mode == MultipartModeFormData {
		return nil, newError(CodeInvalidDisposition, ErrInvalidDisposition, "MultipartReader.NextPart", "Content-Disposition",
			"missing required Content-Disposition header in multipart/form-data part")
	}

	// Parse Content-ID if present (strip optional angle brackets <...>).
	rawCID := strings.TrimSpace(rawPart.Header.Get("Content-Id"))
	if rawCID != "" {
		if err := checkNoControlChars(rawCID, "MultipartReader.NextPart", "Content-Id"); err != nil {
			return nil, err
		}
		sp.ContentID = strings.TrimPrefix(strings.TrimSuffix(rawCID, ">"), "<")
	}

	// Parse Content-Transfer-Encoding.
	rawCTE := strings.TrimSpace(rawPart.Header.Get("Content-Transfer-Encoding"))
	cte, err := ParseTransferEncoding(rawCTE)
	if err != nil {
		if parent.budget.limits.Mode == MultipartModeMIME {
			return nil, err
		}
		// In MultipartModeFormData, record raw transfer encoding without failing unless control chars exist.
		if cErr := checkNoControlChars(rawCTE, "MultipartReader.NextPart", "Content-Transfer-Encoding"); cErr != nil {
			return nil, cErr
		}
		cte = EncodingBinary
	}
	sp.TransferEncoding = cte

	// Wrap rawPart with per-part byte limit tracker.
	partRawReader := &partRawLimitReader{
		part: sp,
		r:    rawPart,
	}

	// In MultipartModeMIME (when DisableAutoDecode is false), wrap with transfer-encoding decoder.
	if parent.budget.limits.Mode == MultipartModeMIME && !parent.budget.limits.DisableAutoDecode {
		decodedReader, err := wrapTransferDecoder(partRawReader, cte, parent.budget, sp)
		if err != nil {
			return nil, err
		}
		sp.bodyReader = decodedReader
	} else {
		sp.bodyReader = partRawReader
	}

	return sp, nil
}

// FormName returns the form-data field name if present.
func (p *StreamingPart) FormName() string {
	return p.Disposition.Name
}

// FileName returns the sanitized traversal-safe filename if present.
func (p *StreamingPart) FileName() string {
	return p.Disposition.SanitizedFilename
}

// Read reads from the part payload (decoded when in MultipartModeMIME, raw when in MultipartModeFormData),
// enforcing context cancellation, MaxPartBytes, MaxTotalBytes, and MaxDecodedBytes.
func (p *StreamingPart) Read(b []byte) (int, error) {
	if p.closed {
		return 0, io.EOF
	}
	if err := p.parent.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := p.bodyReader.Read(b)
	if p.parent.rootTrack != nil && p.parent.rootTrack.stickyErr != nil {
		return n, p.parent.rootTrack.stickyErr
	}
	if err == io.ErrUnexpectedEOF {
		return n, newError(CodeMultipartTruncated, ErrMultipartTruncated, "StreamingPart.Read", "", err.Error())
	}
	return n, err
}

// Close drains any unread bytes of the part within the remaining MaxPartBytes / MaxTotalBytes limits
// so that the parent MultipartReader can safely advance to the next part.
func (p *StreamingPart) Close() error {
	if p.closed {
		return nil
	}
	p.closed = true
	if p.nestedCreated {
		return p.rawPart.Close()
	}

	// Drain remaining unread bytes through partRawLimitReader so budgets remain strictly enforced.
	var scratch [2048]byte
	rawLimiter := &partRawLimitReader{part: p, r: p.rawPart}
	for {
		if err := p.parent.ctx.Err(); err != nil {
			_ = p.rawPart.Close()
			return err
		}
		_, err := rawLimiter.Read(scratch[:])
		if err == io.EOF {
			break
		}
		if err != nil {
			_ = p.rawPart.Close()
			if p.parent.rootTrack != nil && p.parent.rootTrack.stickyErr != nil {
				return p.parent.rootTrack.stickyErr
			}
			if _, ok := err.(*Error); ok {
				return err
			}
			return newError(CodeMultipartTruncated, ErrMultipartTruncated, "StreamingPart.Close", "", err.Error())
		}
	}
	return p.rawPart.Close()
}

// NextNestedMultipart returns a child MultipartReader when this part's Content-Type is multipart/*.
// The child reader shares the root cumulative budget (MaxTotalBytes, MaxParts, MaxDecodedBytes, MaxMemoryBytes)
// and enforces MaxNestedDepth.
func (p *StreamingPart) NextNestedMultipart() (*MultipartReader, error) {
	if !p.MediaType.IsMultipart() {
		return nil, newError(CodeInvalidMediaType, ErrInvalidMediaType, "StreamingPart.NextNestedMultipart", p.MediaType.Essence(),
			"part is not multipart/*")
	}
	boundary := p.MediaType.Params["boundary"]
	if err := ValidateBoundary(boundary); err != nil {
		return nil, err
	}
	nextDepth := p.Depth + 1
	if nextDepth > p.parent.budget.limits.MaxNestedDepth {
		return nil, newError(CodeMaxDepthExceeded, ErrMaxDepthExceeded, "StreamingPart.NextNestedMultipart", boundary,
			fmt.Sprintf("multipart nesting depth %d exceeds limit %d", nextDepth, p.parent.budget.limits.MaxNestedDepth))
	}
	p.nestedCreated = true
	rawLimiter := &partRawLimitReader{part: p, r: p.rawPart}
	return &MultipartReader{
		ctx:       p.parent.ctx,
		rawReader: stdmultipart.NewReader(rawLimiter, boundary),
		rootTrack: p.parent.rootTrack,
		budget:    p.parent.budget,
		depth:     nextDepth,
		boundary:  boundary,
	}, nil
}

type partRawLimitReader struct {
	part *StreamingPart
	r    io.Reader
}

func (pr *partRawLimitReader) Read(b []byte) (int, error) {
	if err := pr.part.parent.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := pr.r.Read(b)
	if n > 0 {
		pr.part.RawBytesRead += int64(n)
		if pr.part.RawBytesRead > pr.part.parent.budget.limits.MaxPartBytes {
			return n, newError(CodeMaxPartBytesExceeded, ErrMaxPartBytesExceeded, "StreamingPart.Read", pr.part.FormName(),
				fmt.Sprintf("part %d raw bytes %d exceeded limit %d", pr.part.Index, pr.part.RawBytesRead, pr.part.parent.budget.limits.MaxPartBytes))
		}
	}
	return n, err
}

// SpillBuffer holds a part's payload either in memory (within MaxMemoryBytes) or in a temporary file on disk
// (when AllowDiskSpill is enabled). Call Cleanup() when finished.
type SpillBuffer struct {
	mem      []byte
	filePath string
	size     int64
}

// InMemory reports whether the buffered data was kept entirely in memory.
func (s *SpillBuffer) InMemory() bool {
	return s.filePath == ""
}

// Size returns the buffered payload size in bytes.
func (s *SpillBuffer) Size() int64 {
	return s.size
}

// Bytes returns the in-memory bytes if InMemory() is true, or reads the spilled file otherwise.
func (s *SpillBuffer) Bytes() ([]byte, error) {
	if s.filePath == "" {
		return s.mem, nil
	}
	return os.ReadFile(s.filePath)
}

// Open returns an io.ReadCloser for reading the buffered content from the beginning.
func (s *SpillBuffer) Open() (io.ReadCloser, error) {
	if s.filePath == "" {
		return io.NopCloser(bytes.NewReader(s.mem)), nil
	}
	return os.Open(s.filePath)
}

// Cleanup removes the temporary file if the buffer spilled to disk.
func (s *SpillBuffer) Cleanup() error {
	if s.filePath == "" {
		return nil
	}
	path := s.filePath
	s.filePath = ""
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// SpillReadAll reads the entire part into a SpillBuffer, respecting the cumulative MaxMemoryBytes budget
// across the MultipartReader and spilling to TempDir only if AllowDiskSpill is true.
func (p *StreamingPart) SpillReadAll() (*SpillBuffer, error) {
	budget := p.parent.budget
	var memBuf bytes.Buffer
	var tempFile *os.File
	var totalSize int64

	cleanupOnErr := func() {
		if tempFile != nil {
			name := tempFile.Name()
			_ = tempFile.Close()
			_ = os.Remove(name)
		}
	}

	var buf [4096]byte
	for {
		n, err := p.Read(buf[:])
		if n > 0 {
			chunk := buf[:n]
			totalSize += int64(n)

			if tempFile == nil {
				budget.mu.Lock()
				canKeepInMem := budget.totalMemoryBytes+int64(n) <= budget.limits.MaxMemoryBytes
				if canKeepInMem {
					budget.totalMemoryBytes += int64(n)
				}
				budget.mu.Unlock()

				if canKeepInMem {
					memBuf.Write(chunk)
				} else {
					if !budget.limits.AllowDiskSpill {
						cleanupOnErr()
						return nil, newError(CodeMaxPartBytesExceeded, ErrMaxPartBytesExceeded, "StreamingPart.SpillReadAll", p.FormName(),
							fmt.Sprintf("in-memory budget %d bytes exceeded and AllowDiskSpill is false", budget.limits.MaxMemoryBytes))
					}
					f, fErr := os.CreateTemp(budget.limits.TempDir, "rawgo-mime-spill-*")
					if fErr != nil {
						cleanupOnErr()
						return nil, fErr
					}
					_ = f.Chmod(0600)
					budget.registerSpillFile(f.Name())
					tempFile = f

					// Flush existing memBuf to disk and return its memory to budget.
					if memBuf.Len() > 0 {
						flushed := int64(memBuf.Len())
						if _, wErr := tempFile.Write(memBuf.Bytes()); wErr != nil {
							cleanupOnErr()
							return nil, wErr
						}
						memBuf.Reset()
						budget.mu.Lock()
						budget.totalMemoryBytes -= flushed
						if budget.totalMemoryBytes < 0 {
							budget.totalMemoryBytes = 0
						}
						budget.mu.Unlock()
					}
					if _, wErr := tempFile.Write(chunk); wErr != nil {
						cleanupOnErr()
						return nil, wErr
					}
				}
			} else {
				if _, wErr := tempFile.Write(chunk); wErr != nil {
					cleanupOnErr()
					return nil, wErr
				}
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			cleanupOnErr()
			return nil, err
		}
	}

	if tempFile != nil {
		name := tempFile.Name()
		if err := tempFile.Close(); err != nil {
			_ = os.Remove(name)
			return nil, err
		}
		return &SpillBuffer{
			filePath: name,
			size:     totalSize,
		}, nil
	}
	return &SpillBuffer{
		mem:  memBuf.Bytes(),
		size: totalSize,
	}, nil
}

// MultipartWriter writes streaming multipart/form-data and general multipart/* payloads
// with boundary validation and CR/LF header injection checks.
type MultipartWriter struct {
	w        *stdmultipart.Writer
	out      io.Writer
	boundary string
}

// NewMultipartWriter creates a new MultipartWriter writing to w.
// If boundary is empty, a random cryptographic boundary is generated by the standard library.
func NewMultipartWriter(w io.Writer, boundary string) (*MultipartWriter, error) {
	mw := stdmultipart.NewWriter(w)
	if boundary != "" {
		if err := ValidateBoundary(boundary); err != nil {
			return nil, err
		}
		if err := mw.SetBoundary(boundary); err != nil {
			return nil, newError(CodeInvalidBoundary, ErrInvalidBoundary, "NewMultipartWriter", boundary, err.Error())
		}
	}
	return &MultipartWriter{
		w:        mw,
		out:      w,
		boundary: mw.Boundary(),
	}, nil
}

// Boundary returns the writer's multipart boundary string.
func (mw *MultipartWriter) Boundary() string {
	return mw.boundary
}

// FormDataContentType returns the Content-Type header value for a multipart/form-data payload.
func (mw *MultipartWriter) FormDataContentType() string {
	return mw.w.FormDataContentType()
}

// ContentType returns the formatted Content-Type header value for the given multipart subtype (e.g. "mixed", "alternative", "related").
func (mw *MultipartWriter) ContentType(subtype string, extraParams map[string]string) (string, error) {
	params := make(map[string]string, len(extraParams)+1)
	for k, v := range extraParams {
		params[k] = v
	}
	params["boundary"] = mw.boundary
	return FormatMediaType("multipart/"+strings.ToLower(strings.TrimSpace(subtype)), params)
}

// CreatePart creates a new multipart section with validated headers.
func (mw *MultipartWriter) CreatePart(header textproto.MIMEHeader) (io.Writer, error) {
	for k, vals := range header {
		if err := checkNoControlChars(k, "MultipartWriter.CreatePart", k); err != nil {
			return nil, err
		}
		for _, v := range vals {
			if err := checkNoControlChars(v, "MultipartWriter.CreatePart", k); err != nil {
				return nil, err
			}
		}
	}
	return mw.w.CreatePart(header)
}

// WriteField writes a form-data text field part, preserving repeated field names and insertion order.
func (mw *MultipartWriter) WriteField(fieldName, value string) error {
	cd, err := FormatContentDisposition(ContentDisposition{
		Type: "form-data",
		Name: fieldName,
	}, ContextMultipartFormData)
	if err != nil {
		return err
	}
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", cd)
	pw, err := mw.CreatePart(h)
	if err != nil {
		return err
	}
	_, err = io.WriteString(pw, value)
	return err
}

// CreateFormFile creates a form-data file upload part with a sanitized filename and validated Content-Type.
func (mw *MultipartWriter) CreateFormFile(fieldName, filename, contentType string) (io.Writer, error) {
	cd, err := FormatContentDisposition(ContentDisposition{
		Type:     "form-data",
		Name:     fieldName,
		Filename: filename,
	}, ContextMultipartFormData)
	if err != nil {
		return nil, err
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	} else {
		mt, err := ParseMediaType(contentType)
		if err != nil {
			return nil, err
		}
		contentType = mt.String()
	}
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", cd)
	h.Set("Content-Type", contentType)
	return mw.CreatePart(h)
}

// CreateNestedMultipart starts a nested multipart/* part and returns its child MultipartWriter.
// Call Close() on the child MultipartWriter before creating subsequent parts on the parent.
func (mw *MultipartWriter) CreateNestedMultipart(subtype, boundary string, extraHeaders textproto.MIMEHeader) (*MultipartWriter, error) {
	if boundary != "" {
		if err := ValidateBoundary(boundary); err != nil {
			return nil, err
		}
	}
	// Create a temporary writer to obtain/validate the child boundary before writing parent headers.
	var dummy bytes.Buffer
	tempChild, err := NewMultipartWriter(&dummy, boundary)
	if err != nil {
		return nil, err
	}
	childCT, err := tempChild.ContentType(subtype, nil)
	if err != nil {
		return nil, err
	}
	h := make(textproto.MIMEHeader)
	for k, vals := range extraHeaders {
		for _, v := range vals {
			h.Add(k, v)
		}
	}
	h.Set("Content-Type", childCT)
	partWriter, err := mw.CreatePart(h)
	if err != nil {
		return nil, err
	}
	return NewMultipartWriter(partWriter, tempChild.Boundary())
}

// Close writes the terminating boundary line for the multipart stream.
func (mw *MultipartWriter) Close() error {
	return mw.w.Close()
}
