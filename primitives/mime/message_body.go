package mime

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"mime/quotedprintable"
	"net/textproto"
	"strings"
)

// TransferEncoding identifies an RFC 2045 Content-Transfer-Encoding mechanism.
type TransferEncoding string

const (
	Encoding7Bit            TransferEncoding = "7bit"
	Encoding8Bit            TransferEncoding = "8bit"
	EncodingBinary          TransferEncoding = "binary"
	EncodingQuotedPrintable TransferEncoding = "quoted-printable"
	EncodingBase64          TransferEncoding = "base64"
)

// ParseTransferEncoding parses and validates a Content-Transfer-Encoding header value.
// An empty header defaults to Encoding7Bit per RFC 2045 §6.1.
func ParseTransferEncoding(raw string) (TransferEncoding, error) {
	if err := checkNoControlChars(raw, "ParseTransferEncoding", "Content-Transfer-Encoding"); err != nil {
		return "", err
	}
	v := strings.ToLower(strings.TrimSpace(raw))
	switch v {
	case "", "7bit":
		return Encoding7Bit, nil
	case "8bit":
		return Encoding8Bit, nil
	case "binary":
		return EncodingBinary, nil
	case "quoted-printable":
		return EncodingQuotedPrintable, nil
	case "base64":
		return EncodingBase64, nil
	default:
		return "", newError(CodeInvalidTransferEncoding, ErrInvalidTransferEncoding, "ParseTransferEncoding", "Content-Transfer-Encoding",
			fmt.Sprintf("unsupported Content-Transfer-Encoding %q", raw))
	}
}

// Base64DecodeOptions configures streaming base64 decoding.
type Base64DecodeOptions struct {
	// Strict rejects non-CRLF whitespace and non-zero padding bits.
	// When false (default), horizontal whitespace (' ' and '\t') is ignored alongside CR/LF.
	Strict bool
	// MaxDecodedBytes enforces a ceiling on the number of decoded bytes read (0 means unlimited).
	MaxDecodedBytes int64
}

// NewBase64Encoder returns a streaming base64 WriteCloser that wraps encoded output at lineLength
// characters separated by CRLF ("\r\n"). If lineLength <= 0, the RFC 2045 §6.8 default of 76 is used.
func NewBase64Encoder(w io.Writer, lineLength int) io.WriteCloser {
	if lineLength <= 0 {
		lineLength = 76
	}
	lw := &crlfLineWrapWriter{
		w:       w,
		maxLine: lineLength,
	}
	b64 := base64.NewEncoder(base64.StdEncoding, lw)
	return &wrappedBase64Encoder{
		b64: b64,
		lw:  lw,
	}
}

type wrappedBase64Encoder struct {
	b64 io.WriteCloser
	lw  *crlfLineWrapWriter
}

func (e *wrappedBase64Encoder) Write(p []byte) (int, error) {
	return e.b64.Write(p)
}

func (e *wrappedBase64Encoder) Close() error {
	return e.b64.Close()
}

type crlfLineWrapWriter struct {
	w       io.Writer
	maxLine int
	col     int
}

func (lw *crlfLineWrapWriter) Write(p []byte) (int, error) {
	total := 0
	for len(p) > 0 {
		if lw.col >= lw.maxLine {
			if _, err := lw.w.Write([]byte("\r\n")); err != nil {
				return total, err
			}
			lw.col = 0
		}
		rem := lw.maxLine - lw.col
		chunk := p
		if len(chunk) > rem {
			chunk = p[:rem]
		}
		n, err := lw.w.Write(chunk)
		total += n
		lw.col += n
		p = p[n:]
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

// NewBase64Decoder returns a streaming base64 io.Reader with configurable strictness and decoded-byte limits.
func NewBase64Decoder(r io.Reader, opts ...Base64DecodeOptions) io.Reader {
	var o Base64DecodeOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	enc := base64.StdEncoding
	if o.Strict {
		enc = enc.Strict()
	}
	filtered := &base64FilterReader{
		r:      r,
		strict: o.Strict,
	}
	dec := base64.NewDecoder(enc, filtered)
	return &transferDecodeTracker{
		r:        dec,
		maxBytes: o.MaxDecodedBytes,
		op:       "Base64Decoder.Read",
	}
}

type base64FilterReader struct {
	r      io.Reader
	strict bool
}

func (f *base64FilterReader) Read(p []byte) (int, error) {
	for {
		n, err := f.r.Read(p)
		if n > 0 {
			out := 0
			for i := 0; i < n; i++ {
				b := p[i]
				if b == '\r' || b == '\n' {
					continue
				}
				if !f.strict && (b == ' ' || b == '\t') {
					continue
				}
				p[out] = b
				out++
			}
			if out > 0 {
				return out, err
			}
			if err != nil {
				return 0, err
			}
			// All read bytes were whitespace; loop to read more.
			continue
		}
		return 0, err
	}
}

// QuotedPrintableDecodeOptions configures streaming quoted-printable decoding.
type QuotedPrintableDecodeOptions struct {
	// MaxDecodedBytes enforces a ceiling on the number of decoded bytes read (0 means unlimited).
	MaxDecodedBytes int64
}

// NewQuotedPrintableEncoder returns a streaming quoted-printable WriteCloser conforming to RFC 2045 §6.7.
func NewQuotedPrintableEncoder(w io.Writer) io.WriteCloser {
	return quotedprintable.NewWriter(w)
}

// NewQuotedPrintableDecoder returns a streaming quoted-printable io.Reader with optional decoded-byte ceiling.
func NewQuotedPrintableDecoder(r io.Reader, opts ...QuotedPrintableDecodeOptions) io.Reader {
	var o QuotedPrintableDecodeOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	return &transferDecodeTracker{
		r:        quotedprintable.NewReader(r),
		maxBytes: o.MaxDecodedBytes,
		op:       "QuotedPrintableDecoder.Read",
	}
}

type transferDecodeTracker struct {
	r        io.Reader
	maxBytes int64
	decoded  int64
	budget   *multipartBudget
	part     *StreamingPart
	op       string
}

func (t *transferDecodeTracker) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if n > 0 {
		t.decoded += int64(n)
		if t.part != nil {
			t.part.DecodedBytesRead += int64(n)
		}
		if t.maxBytes > 0 && t.decoded > t.maxBytes {
			return n, newError(CodeMaxDecodedBytesExceeded, ErrMaxDecodedBytesExceeded, t.op, "",
				fmt.Sprintf("decoded bytes %d exceeded limit %d", t.decoded, t.maxBytes))
		}
		if t.budget != nil {
			if bErr := t.budget.addDecodedBytes(int64(n)); bErr != nil {
				return n, bErr
			}
		}
	}
	if err != nil && err != io.EOF {
		if _, ok := err.(*Error); ok {
			return n, err
		}
		return n, newError(CodeTransferDecodeFailed, ErrTransferDecodeFailed, t.op, "", err.Error())
	}
	return n, err
}

func wrapTransferDecoder(r io.Reader, cte TransferEncoding, budget *multipartBudget, part *StreamingPart) (io.Reader, error) {
	switch cte {
	case "", Encoding7Bit, Encoding8Bit, EncodingBinary:
		return &transferDecodeTracker{
			r:      r,
			budget: budget,
			part:   part,
			op:     "StreamingPart.Read",
		}, nil
	case EncodingBase64:
		dec := base64.NewDecoder(base64.StdEncoding, &base64FilterReader{r: r, strict: false})
		return &transferDecodeTracker{
			r:      dec,
			budget: budget,
			part:   part,
			op:     "StreamingPart.Read(base64)",
		}, nil
	case EncodingQuotedPrintable:
		dec := quotedprintable.NewReader(r)
		return &transferDecodeTracker{
			r:      dec,
			budget: budget,
			part:   part,
			op:     "StreamingPart.Read(quoted-printable)",
		}, nil
	default:
		return nil, newError(CodeInvalidTransferEncoding, ErrInvalidTransferEncoding, "wrapTransferDecoder", string(cte),
			fmt.Sprintf("unsupported Content-Transfer-Encoding %q", cte))
	}
}

// MIMEPartSpec describes a leaf MIME part or a composite multipart/* container for streaming composition.
type MIMEPartSpec struct {
	// MediaType is the part's Content-Type (e.g. "text/plain; charset=utf-8", "multipart/mixed", "image/png").
	MediaType string
	// Disposition is the optional Content-Disposition (e.g. Type: "inline" or "attachment", Filename: "...").
	Disposition *ContentDisposition
	// ContentID is the optional RFC 2392 Content-ID for inline related assets (e.g. "logo@rawgo.local").
	ContentID string
	// TransferEncoding is the Content-Transfer-Encoding for leaf parts.
	// If empty on a leaf part, text/* defaults to EncodingQuotedPrintable and binary types default to EncodingBase64.
	TransferEncoding TransferEncoding
	// ExtraHeaders holds additional MIME headers for this part (validated against CR/LF injection).
	ExtraHeaders map[string]string
	// Body provides the leaf payload bytes when Reader is nil.
	Body []byte
	// Reader provides a streaming leaf payload when non-nil.
	Reader io.Reader
	// Boundary is the optional explicit multipart boundary when MediaType is multipart/*.
	Boundary string
	// Children holds the child parts when MediaType is multipart/*.
	Children []MIMEPartSpec
}

// AttachmentSpec describes an inline asset or file attachment for EnvelopeBody composition.
type AttachmentSpec struct {
	Filename    string
	MediaType   string
	ContentID   string
	Inline      bool
	Body        []byte
	Reader      io.Reader
	Headers     map[string]string
}

// EnvelopeBody provides a high-level specification for composing rich MIME message bodies
// supporting text/plain, text/html, inline Content-ID assets (multipart/related), and file attachments (multipart/mixed).
type EnvelopeBody struct {
	TextBody    string
	HTMLBody    string
	InlineParts []AttachmentSpec
	Attachments []AttachmentSpec
	// BoundaryPrefix is an optional prefix used to build deterministic boundaries in tests.
	BoundaryPrefix string
}

// ComposeEnvelopeBody builds a canonical MIMEPartSpec tree from an EnvelopeBody:
//   - Only TextBody -> text/plain; charset=utf-8
//   - Only HTMLBody -> text/html; charset=utf-8
//   - Both TextBody and HTMLBody -> multipart/alternative
//   - With InlineParts -> wraps the body/alternative in multipart/related; type="text/html" (or "multipart/alternative")
//   - With Attachments -> wraps the entire content in multipart/mixed
func ComposeEnvelopeBody(eb EnvelopeBody) (MIMEPartSpec, error) {
	if eb.TextBody == "" && eb.HTMLBody == "" && len(eb.InlineParts) == 0 && len(eb.Attachments) == 0 {
		return MIMEPartSpec{}, newError(CodeInvalidMediaType, ErrInvalidMediaType, "ComposeEnvelopeBody", "",
			"envelope body requires at least one text, html, inline, or attachment part")
	}

	bPrefix := eb.BoundaryPrefix
	makeBoundary := func(suffix string) string {
		if bPrefix == "" {
			return ""
		}
		return bPrefix + "-" + suffix
	}

	var corePart MIMEPartSpec
	switch {
	case eb.TextBody != "" && eb.HTMLBody != "":
		corePart = MIMEPartSpec{
			MediaType: "multipart/alternative",
			Boundary:  makeBoundary("alt"),
			Children: []MIMEPartSpec{
				{
					MediaType:        "text/plain; charset=utf-8",
					TransferEncoding: EncodingQuotedPrintable,
					Body:             []byte(eb.TextBody),
				},
				{
					MediaType:        "text/html; charset=utf-8",
					TransferEncoding: EncodingQuotedPrintable,
					Body:             []byte(eb.HTMLBody),
				},
			},
		}
	case eb.HTMLBody != "":
		corePart = MIMEPartSpec{
			MediaType:        "text/html; charset=utf-8",
			TransferEncoding: EncodingQuotedPrintable,
			Body:             []byte(eb.HTMLBody),
		}
	case eb.TextBody != "":
		corePart = MIMEPartSpec{
			MediaType:        "text/plain; charset=utf-8",
			TransferEncoding: EncodingQuotedPrintable,
			Body:             []byte(eb.TextBody),
		}
	}

	if len(eb.InlineParts) > 0 {
		children := make([]MIMEPartSpec, 0, 1+len(eb.InlineParts))
		if corePart.MediaType != "" {
			children = append(children, corePart)
		}
		for _, inl := range eb.InlineParts {
			spec, err := attachmentToPartSpec(inl, true)
			if err != nil {
				return MIMEPartSpec{}, err
			}
			children = append(children, spec)
		}
		corePart = MIMEPartSpec{
			MediaType: "multipart/related",
			Boundary:  makeBoundary("rel"),
			Children:  children,
		}
	}

	if len(eb.Attachments) > 0 {
		children := make([]MIMEPartSpec, 0, 1+len(eb.Attachments))
		if corePart.MediaType != "" {
			children = append(children, corePart)
		}
		for _, att := range eb.Attachments {
			spec, err := attachmentToPartSpec(att, false)
			if err != nil {
				return MIMEPartSpec{}, err
			}
			children = append(children, spec)
		}
		corePart = MIMEPartSpec{
			MediaType: "multipart/mixed",
			Boundary:  makeBoundary("mix"),
			Children:  children,
		}
	}

	return corePart, nil
}

func attachmentToPartSpec(a AttachmentSpec, forceInline bool) (MIMEPartSpec, error) {
	mt := strings.TrimSpace(a.MediaType)
	if mt == "" {
		if a.Filename != "" {
			if info, _, ok := DefaultRegistry().LookupExtension(a.Filename); ok {
				mt = info.Essence
			}
		}
		if mt == "" {
			mt = "application/octet-stream"
		}
	}
	parsedMT, err := ParseMediaType(mt)
	if err != nil {
		return MIMEPartSpec{}, err
	}

	dispType := "attachment"
	if forceInline || a.Inline {
		dispType = "inline"
	}
	var disp *ContentDisposition
	if a.Filename != "" || dispType != "" {
		disp = &ContentDisposition{
			Type:     dispType,
			Filename: a.Filename,
		}
	}

	return MIMEPartSpec{
		MediaType:        parsedMT.String(),
		Disposition:      disp,
		ContentID:        a.ContentID,
		TransferEncoding: EncodingBase64,
		ExtraHeaders:     a.Headers,
		Body:             a.Body,
		Reader:           a.Reader,
	}, nil
}

// WriteMIMEBody streams a composed MIMEPartSpec tree to w and returns the top-level headers
// (including Content-Type, MIME-Version, and Content-Transfer-Encoding for single-part bodies).
func WriteMIMEBody(ctx context.Context, w io.Writer, root MIMEPartSpec) (textproto.MIMEHeader, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	topHeader, bodyWriterFn, err := prepareMIMEPartWrite(ctx, root, 1)
	if err != nil {
		return nil, err
	}
	topHeader.Set("MIME-Version", "1.0")
	if err := bodyWriterFn(w); err != nil {
		return nil, err
	}
	return topHeader, nil
}

func prepareMIMEPartWrite(ctx context.Context, spec MIMEPartSpec, depth int) (textproto.MIMEHeader, func(io.Writer) error, error) {
	if depth > 8 {
		return nil, nil, newError(CodeMaxDepthExceeded, ErrMaxDepthExceeded, "WriteMIMEBody", "", "composition nesting depth exceeded 8")
	}
	mtStr := strings.TrimSpace(spec.MediaType)
	if mtStr == "" {
		if len(spec.Children) > 0 {
			mtStr = "multipart/mixed"
		} else {
			mtStr = "text/plain; charset=utf-8"
		}
	}
	mt, err := ParseMediaType(mtStr)
	if err != nil {
		return nil, nil, err
	}

	h := make(textproto.MIMEHeader)
	for k, v := range spec.ExtraHeaders {
		if err := checkNoControlChars(k, "WriteMIMEBody", k); err != nil {
			return nil, nil, err
		}
		if err := checkNoControlChars(v, "WriteMIMEBody", k); err != nil {
			return nil, nil, err
		}
		h.Set(k, v)
	}

	if spec.Disposition != nil {
		cdStr, err := FormatContentDisposition(*spec.Disposition, ContextEmailMIME)
		if err != nil {
			return nil, nil, err
		}
		h.Set("Content-Disposition", cdStr)
	}

	if spec.ContentID != "" {
		cid := strings.TrimPrefix(strings.TrimSuffix(strings.TrimSpace(spec.ContentID), ">"), "<")
		if err := checkNoControlChars(cid, "WriteMIMEBody", "Content-ID"); err != nil {
			return nil, nil, err
		}
		h.Set("Content-Id", "<"+cid+">")
	}

	if mt.IsMultipart() {
		if len(spec.Children) == 0 {
			return nil, nil, newError(CodeMultipartMalformed, ErrMultipartMalformed, "WriteMIMEBody", mt.Essence(),
				"multipart container must have at least one child part")
		}
		var dummy bytes.Buffer
		mwTemp, err := NewMultipartWriter(&dummy, spec.Boundary)
		if err != nil {
			return nil, nil, err
		}
		boundary := mwTemp.Boundary()
		if mt.Params == nil {
			mt.Params = make(map[string]string)
		}
		mt.Params["boundary"] = boundary
		h.Set("Content-Type", mt.String())

		// Pre-validate all children before writing.
		type preparedChild struct {
			header  textproto.MIMEHeader
			writeFn func(io.Writer) error
		}
		children := make([]preparedChild, 0, len(spec.Children))
		for _, child := range spec.Children {
			chHeader, chWrite, err := prepareMIMEPartWrite(ctx, child, depth+1)
			if err != nil {
				return nil, nil, err
			}
			children = append(children, preparedChild{header: chHeader, writeFn: chWrite})
		}

		writeFn := func(out io.Writer) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			mw, err := NewMultipartWriter(out, boundary)
			if err != nil {
				return err
			}
			for _, ch := range children {
				if err := ctx.Err(); err != nil {
					return err
				}
				pw, err := mw.CreatePart(ch.header)
				if err != nil {
					return err
				}
				if err := ch.writeFn(pw); err != nil {
					return err
				}
			}
			return mw.Close()
		}
		return h, writeFn, nil
	}

	// Leaf part
	h.Set("Content-Type", mt.String())
	cte := spec.TransferEncoding
	if cte == "" {
		if mt.IsText() {
			cte = EncodingQuotedPrintable
		} else {
			cte = EncodingBase64
		}
	}
	parsedCTE, err := ParseTransferEncoding(string(cte))
	if err != nil {
		return nil, nil, err
	}
	h.Set("Content-Transfer-Encoding", string(parsedCTE))

	writeFn := func(out io.Writer) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		var src io.Reader
		if spec.Reader != nil {
			src = spec.Reader
		} else {
			src = bytes.NewReader(spec.Body)
		}
		switch parsedCTE {
		case EncodingBase64:
			enc := NewBase64Encoder(out, 76)
			if _, err := io.Copy(enc, src); err != nil {
				_ = enc.Close()
				return err
			}
			return enc.Close()
		case EncodingQuotedPrintable:
			enc := NewQuotedPrintableEncoder(out)
			if _, err := io.Copy(enc, src); err != nil {
				_ = enc.Close()
				return err
			}
			return enc.Close()
		default:
			_, err := io.Copy(out, src)
			return err
		}
	}
	return h, writeFn, nil
}

// ParsedMIMEPart represents a parsed node in a MIME message hierarchy.
type ParsedMIMEPart struct {
	MediaType           MediaType
	Disposition         ContentDisposition
	ContentID           string
	TransferEncoding    TransferEncoding
	Header              textproto.MIMEHeader
	Body                []byte
	Children            []*ParsedMIMEPart
	IsExternalReference bool
}

// ParsedMIMEBody holds the structured result of reading a single-part or nested multipart MIME body.
type ParsedMIMEBody struct {
	Root              *ParsedMIMEPart
	TextBody          string
	HTMLBody          string
	Alternatives      []*ParsedMIMEPart
	InlineByContentID map[string]*ParsedMIMEPart
	Attachments       []*ParsedMIMEPart
}

// ReadMIMEBody parses a single-part or nested multipart/* MIME body (multipart/mixed, multipart/alternative,
// multipart/related) under cumulative MultipartLimits.
// It never fetches external resources referenced by headers or message/external-body parts.
func ReadMIMEBody(ctx context.Context, r io.Reader, contentTypeHeader string, contentTransferEncoding string, limits ...MultipartLimits) (*ParsedMIMEBody, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var lim MultipartLimits
	if len(limits) > 0 {
		lim = limits[0]
	} else {
		lim = DefaultMultipartLimits()
	}
	lim.Mode = MultipartModeMIME
	lim = normalizeMultipartLimits(lim)

	mt, err := ParseMediaType(contentTypeHeader)
	if err != nil {
		return nil, err
	}

	result := &ParsedMIMEBody{
		InlineByContentID: make(map[string]*ParsedMIMEPart),
	}

	if !mt.IsMultipart() {
		cte, err := ParseTransferEncoding(contentTransferEncoding)
		if err != nil {
			return nil, err
		}
		budget := &multipartBudget{limits: lim}
		if _, err := budget.claimPart(); err != nil {
			return nil, err
		}
		track := &rootBudgetReader{ctx: ctx, r: r, budget: budget}
		decReader, err := wrapTransferDecoder(track, cte, budget, nil)
		if err != nil {
			return nil, err
		}
		bodyBytes, err := readBoundedSlice(ctx, decReader, lim.MaxPartBytes)
		if err != nil {
			if track.stickyErr != nil {
				return nil, track.stickyErr
			}
			return nil, err
		}
		rootPart := &ParsedMIMEPart{
			MediaType:           mt,
			TransferEncoding:    cte,
			Body:                bodyBytes,
			IsExternalReference: mt.Essence() == "message/external-body",
		}
		result.Root = rootPart
		classifyParsedLeaf(result, rootPart, "")
		return result, nil
	}

	mr, _, err := NewMultipartReaderFromContentType(ctx, r, contentTypeHeader, lim)
	if err != nil {
		return nil, err
	}
	defer func() { _ = mr.Close() }()

	rootPart, err := readMultipartTree(ctx, mr, mt)
	if err != nil {
		return nil, err
	}
	result.Root = rootPart
	collectMIMEBodyViews(result, rootPart, "")
	return result, nil
}

func readMultipartTree(ctx context.Context, mr *MultipartReader, containerMT MediaType) (*ParsedMIMEPart, error) {
	node := &ParsedMIMEPart{
		MediaType: containerMT,
	}
	for {
		sp, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}

		if sp.MediaType.IsMultipart() {
			childMR, err := sp.NextNestedMultipart()
			if err != nil {
				_ = sp.Close()
				return nil, err
			}
			childNode, err := readMultipartTree(ctx, childMR, sp.MediaType)
			_ = sp.Close()
			if err != nil {
				return nil, err
			}
			childNode.Header = sp.Header
			childNode.Disposition = sp.Disposition
			childNode.ContentID = sp.ContentID
			node.Children = append(node.Children, childNode)
			continue
		}

		isExternal := sp.MediaType.Essence() == "message/external-body"
		var bodyBytes []byte
		if !isExternal {
			// Enforce cumulative MaxMemoryBytes across all parsed parts in ReadMIMEBody.
			sb, sErr := sp.SpillReadAll()
			if sErr != nil {
				_ = sp.Close()
				return nil, sErr
			}
			b, bErr := sb.Bytes()
			_ = sb.Cleanup()
			if bErr != nil {
				_ = sp.Close()
				return nil, bErr
			}
			bodyBytes = b
		}
		if cErr := sp.Close(); cErr != nil {
			return nil, cErr
		}

		leaf := &ParsedMIMEPart{
			MediaType:           sp.MediaType,
			Disposition:         sp.Disposition,
			ContentID:           sp.ContentID,
			TransferEncoding:    sp.TransferEncoding,
			Header:              sp.Header,
			Body:                bodyBytes,
			IsExternalReference: isExternal,
		}
		node.Children = append(node.Children, leaf)
	}
	return node, nil
}

func collectMIMEBodyViews(out *ParsedMIMEBody, node *ParsedMIMEPart, parentEssence string) {
	if node == nil {
		return
	}
	if len(node.Children) > 0 {
		for _, ch := range node.Children {
			collectMIMEBodyViews(out, ch, node.MediaType.Essence())
		}
		return
	}
	classifyParsedLeaf(out, node, parentEssence)
}

func classifyParsedLeaf(out *ParsedMIMEBody, leaf *ParsedMIMEPart, parentEssence string) {
	if leaf.ContentID != "" {
		out.InlineByContentID[leaf.ContentID] = leaf
	}
	if leaf.Disposition.Type == "attachment" {
		out.Attachments = append(out.Attachments, leaf)
		return
	}
	if parentEssence == "multipart/alternative" {
		out.Alternatives = append(out.Alternatives, leaf)
	}
	switch leaf.MediaType.Essence() {
	case "text/plain":
		if out.TextBody == "" && leaf.Disposition.Type != "attachment" {
			out.TextBody = string(leaf.Body)
		}
	case "text/html":
		if out.HTMLBody == "" && leaf.Disposition.Type != "attachment" {
			out.HTMLBody = string(leaf.Body)
		}
	default:
		if leaf.Disposition.Type == "inline" && leaf.ContentID != "" {
			return
		}
		if leaf.Filename() != "" {
			out.Attachments = append(out.Attachments, leaf)
		}
	}
}

// Filename returns the sanitized filename of a ParsedMIMEPart if present.
func (p *ParsedMIMEPart) Filename() string {
	return p.Disposition.SanitizedFilename
}

func readBoundedSlice(ctx context.Context, r io.Reader, maxBytes int64) ([]byte, error) {
	var buf bytes.Buffer
	var scratch [4096]byte
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n, err := r.Read(scratch[:])
		if n > 0 {
			total += int64(n)
			if total > maxBytes {
				return nil, newError(CodeMaxPartBytesExceeded, ErrMaxPartBytesExceeded, "ReadMIMEBody", "",
					fmt.Sprintf("part bytes %d exceeded limit %d", total, maxBytes))
			}
			buf.Write(scratch[:n])
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}
