package mime

import (
	"bytes"
	"fmt"
	"io"
	stdmime "mime"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// HeaderContext identifies the protocol context for Content-Disposition and MIME header handling.
// HTTP responses, browser multipart/form-data, and email MIME headers have distinct RFC rules.
type HeaderContext string

const (
	// ContextHTTPResponse applies RFC 6266 + RFC 8187 rules for HTTP response Content-Disposition headers.
	ContextHTTPResponse HeaderContext = "http_response"
	// ContextMultipartFormData applies RFC 7578 rules for browser multipart/form-data part headers.
	ContextMultipartFormData HeaderContext = "multipart_form_data"
	// ContextEmailMIME applies RFC 2183 + RFC 2231 / RFC 2047 rules for email MIME message headers.
	ContextEmailMIME HeaderContext = "email_mime"
)

// CharsetDecoder converts bytes from a named non-UTF-8 character set into UTF-8.
// rawgo-mime natively supports "utf-8", "us-ascii", and "iso-8859-1" ("latin1").
// Callers may supply a CharsetDecoder to support legacy charsets without adding dependencies to rawgo-mime.
type CharsetDecoder func(charset string, r io.Reader) (io.Reader, error)

// HeaderParseOptions configures Content-Disposition and encoded-word parsing.
type HeaderParseOptions struct {
	// CharsetDecoder is an optional callback for decoding charsets beyond utf-8, us-ascii, and iso-8859-1.
	CharsetDecoder CharsetDecoder
	// AllowUnsafeFilename permits ParseContentDisposition to succeed even if SanitizeFilename rejects the filename
	// (SanitizedFilename will be empty and FilenameUnsafeReason will be populated).
	AllowUnsafeFilename bool
}

// ContentDisposition represents a parsed or constructible Content-Disposition header.
type ContentDisposition struct {
	// Type is the disposition token ("inline", "attachment", or "form-data").
	Type string
	// Name is the form field name for "form-data" parts.
	Name string
	// Filename is the decoded filename (preferring filename* over filename per RFC 6266 §4.3).
	Filename string
	// SanitizedFilename is the traversal-safe, control-character-free basename derived from Filename.
	SanitizedFilename string
	// FilenameUnsafeReason records why Filename failed SanitizeFilename when AllowUnsafeFilename is used.
	FilenameUnsafeReason string
	// RawFilename preserves the raw un-sanitized "filename" parameter value if present.
	RawFilename string
	// RawFilenameStar preserves the raw "filename*" extended parameter value if present.
	RawFilenameStar string
	// Charset records the charset declared in filename* or RFC 2047 encoded-words (lowercase).
	Charset string
	// Language records the optional language tag from filename* (e.g. "en" in UTF-8'en'...).
	Language string
	// Params holds any additional lowercase disposition parameters.
	Params map[string]string
}

// ParseContentDisposition parses a Content-Disposition header value according to ctx.
// It rejects CR/LF/NUL bytes, duplicate parameters, conflicting values, and path-traversal filenames
// (unless AllowUnsafeFilename is true, in which case SanitizedFilename is left empty).
func ParseContentDisposition(raw string, ctx HeaderContext, opts ...HeaderParseOptions) (ContentDisposition, error) {
	var o HeaderParseOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	if err := checkNoControlChars(raw, "ParseContentDisposition", "Content-Disposition"); err != nil {
		return ContentDisposition{}, err
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ContentDisposition{}, newError(CodeInvalidDisposition, ErrInvalidDisposition, "ParseContentDisposition", "Content-Disposition", "empty Content-Disposition")
	}

	semi := strings.IndexByte(trimmed, ';')
	dispType := trimmed
	paramPart := ""
	if semi >= 0 {
		dispType = strings.TrimSpace(trimmed[:semi])
		paramPart = strings.TrimSpace(trimmed[semi+1:])
	}
	dispType = strings.ToLower(dispType)
	if !isValidRFC6838Token(dispType) {
		return ContentDisposition{}, newError(CodeInvalidDisposition, ErrInvalidDisposition, "ParseContentDisposition", "Content-Disposition",
			fmt.Sprintf("invalid disposition type %q", dispType))
	}
	if ctx == ContextMultipartFormData && dispType != "form-data" {
		return ContentDisposition{}, newError(CodeInvalidDisposition, ErrInvalidDisposition, "ParseContentDisposition", "Content-Disposition",
			fmt.Sprintf("multipart/form-data requires disposition \"form-data\", got %q", dispType))
	}

	var params map[string]string
	if paramPart != "" {
		var err error
		params, err = parseMIMEParameters(paramPart, "ParseContentDisposition", "Content-Disposition")
		if err != nil {
			return ContentDisposition{}, err
		}
	}

	cd := ContentDisposition{
		Type:   dispType,
		Params: make(map[string]string),
	}

	// Collect RFC 2231 numbered continuations for filename (e.g. filename*0*, filename*1*)
	type contPiece struct {
		index    int
		extended bool
		val      string
	}
	var filenameConts []contPiece

	for k, v := range params {
		switch {
		case k == "name":
			cd.Name = v
		case k == "filename":
			cd.RawFilename = v
		case k == "filename*":
			cd.RawFilenameStar = v
		case strings.HasPrefix(k, "filename*"):
			suffix := strings.TrimPrefix(k, "filename*")
			ext := strings.HasSuffix(suffix, "*")
			if ext {
				suffix = strings.TrimSuffix(suffix, "*")
			}
			idx, err := strconv.Atoi(suffix)
			if err != nil || idx < 0 {
				return cd, newError(CodeInvalidParameter, ErrInvalidParameter, "ParseContentDisposition", "Content-Disposition",
					fmt.Sprintf("invalid RFC 2231 continuation parameter %q", k))
			}
			filenameConts = append(filenameConts, contPiece{index: idx, extended: ext, val: v})
		default:
			cd.Params[k] = v
		}
	}

	if ctx == ContextMultipartFormData && cd.Name == "" {
		return cd, newError(CodeInvalidDisposition, ErrInvalidDisposition, "ParseContentDisposition", "Content-Disposition",
			"multipart/form-data Content-Disposition requires a non-empty \"name\" parameter")
	}

	// Reassemble RFC 2231 continuations if present and filename* was not set directly
	if len(filenameConts) > 0 && cd.RawFilenameStar == "" {
		sort.Slice(filenameConts, func(i, j int) bool {
			return filenameConts[i].index < filenameConts[j].index
		})
		for i, cp := range filenameConts {
			if cp.index != i {
				return cd, newError(CodeInvalidParameter, ErrInvalidParameter, "ParseContentDisposition", "Content-Disposition",
					"non-contiguous RFC 2231 continuation indices for filename")
			}
		}
		var sb strings.Builder
		for _, cp := range filenameConts {
			sb.WriteString(cp.val)
		}
		if filenameConts[0].extended {
			cd.RawFilenameStar = sb.String()
		} else if cd.RawFilename == "" {
			cd.RawFilename = sb.String()
		}
	}

	var charsetErr error
	// Prefer filename* per RFC 6266 §4.3 when present
	if cd.RawFilenameStar != "" {
		decoded, cs, lang, err := decodeExtendedParameterValue(cd.RawFilenameStar, o.CharsetDecoder)
		cd.Charset = cs
		cd.Language = lang
		if err != nil {
			if isCharsetErr(err) {
				charsetErr = err
			} else {
				return cd, err
			}
		} else {
			cd.Filename = decoded
		}
	}

	if cd.Filename == "" && cd.RawFilename != "" {
		rawVal := cd.RawFilename
		if strings.Contains(rawVal, "=?") {
			decoded, err := DecodeWordsRFC2047(rawVal, o.CharsetDecoder)
			if err != nil {
				if isCharsetErr(err) {
					charsetErr = err
				} else {
					return cd, err
				}
			} else {
				cd.Filename = decoded
			}
		} else {
			cd.Filename = rawVal
		}
	}

	if cd.Filename != "" {
		safe, err := SanitizeFilename(cd.Filename)
		if err != nil {
			cd.FilenameUnsafeReason = err.Error()
			if !o.AllowUnsafeFilename {
				return cd, err
			}
		} else {
			cd.SanitizedFilename = safe
		}
	}

	if charsetErr != nil {
		return cd, charsetErr
	}
	return cd, nil
}

// FormatContentDisposition formats cd into a header value appropriate for ctx,
// protecting against CR/LF/NUL injection and applying context-specific filename encoding rules.
func FormatContentDisposition(cd ContentDisposition, ctx HeaderContext) (string, error) {
	dispType := strings.ToLower(strings.TrimSpace(cd.Type))
	if dispType == "" {
		if ctx == ContextMultipartFormData {
			dispType = "form-data"
		} else {
			dispType = "attachment"
		}
	}
	if !isValidRFC6838Token(dispType) {
		return "", newError(CodeInvalidDisposition, ErrInvalidDisposition, "FormatContentDisposition", "Content-Disposition",
			fmt.Sprintf("invalid disposition type %q", cd.Type))
	}
	if err := checkNoControlChars(cd.Name, "FormatContentDisposition", "Content-Disposition"); err != nil {
		return "", err
	}
	if err := checkNoControlChars(cd.Filename, "FormatContentDisposition", "Content-Disposition"); err != nil {
		return "", err
	}

	var b strings.Builder
	b.WriteString(dispType)

	if ctx == ContextMultipartFormData {
		if dispType != "form-data" || strings.TrimSpace(cd.Name) == "" {
			return "", newError(CodeInvalidDisposition, ErrInvalidDisposition, "FormatContentDisposition", "Content-Disposition",
				"ContextMultipartFormData requires type \"form-data\" and non-empty Name")
		}
		b.WriteString("; name=")
		writeQuotedMIMEValue(&b, cd.Name)
		if cd.Filename != "" {
			safe, err := SanitizeFilename(cd.Filename)
			if err != nil {
				return "", err
			}
			b.WriteString("; filename=")
			writeQuotedMIMEValue(&b, safe)
		}
		return appendSortedExtraParams(&b, cd.Params)
	}

	// ContextHTTPResponse or ContextEmailMIME
	if cd.Name != "" {
		b.WriteString("; name=")
		writeQuotedMIMEValue(&b, cd.Name)
	}

	if cd.Filename != "" {
		safe, err := SanitizeFilename(cd.Filename)
		if err != nil {
			return "", err
		}
		asciiFallback := toASCIIFilenameFallback(safe)
		isASCII := isPureASCII(safe)

		switch ctx {
		case ContextEmailMIME:
			b.WriteString("; filename=")
			writeQuotedMIMEValue(&b, asciiFallback)
			if !isASCII || len(safe) > 60 {
				encoded := rfc8187PercentEncode(safe)
				lang := strings.TrimSpace(cd.Language)
				fullExt := "utf-8'" + lang + "'" + encoded
				if len(fullExt) <= 60 {
					b.WriteString("; filename*=")
					b.WriteString(fullExt)
				} else {
					// Emit RFC 2231 numbered continuations (filename*0*=utf-8'lang'..., filename*1*=...)
					chunks := splitRFC2231Chunks(encoded, 48)
					for idx, ch := range chunks {
						b.WriteString(fmt.Sprintf("; filename*%d*=", idx))
						if idx == 0 {
							b.WriteString("utf-8'" + lang + "'" + ch)
						} else {
							b.WriteString(ch)
						}
					}
				}
			}
		default: // ContextHTTPResponse (RFC 6266 + RFC 8187)
			b.WriteString("; filename=")
			writeQuotedMIMEValue(&b, asciiFallback)
			if !isASCII {
				lang := strings.TrimSpace(cd.Language)
				b.WriteString("; filename*=UTF-8'")
				b.WriteString(lang)
				b.WriteByte('\'')
				b.WriteString(rfc8187PercentEncode(safe))
			}
		}
	}

	return appendSortedExtraParams(&b, cd.Params)
}

func appendSortedExtraParams(b *strings.Builder, params map[string]string) (string, error) {
	if len(params) == 0 {
		return b.String(), nil
	}
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		lk := strings.ToLower(strings.TrimSpace(k))
		if lk == "name" || lk == "filename" || lk == "filename*" {
			continue
		}
		v := params[k]
		if err := checkNoControlChars(lk, "FormatContentDisposition", "Content-Disposition"); err != nil {
			return "", err
		}
		if err := checkNoControlChars(v, "FormatContentDisposition", "Content-Disposition"); err != nil {
			return "", err
		}
		if !isValidHTTPParameterToken(lk) {
			return "", newError(CodeInvalidParameter, ErrInvalidParameter, "FormatContentDisposition", "Content-Disposition",
				fmt.Sprintf("invalid parameter name %q", k))
		}
		b.WriteString("; ")
		b.WriteString(lk)
		b.WriteByte('=')
		if isValidHTTPParameterToken(v) {
			b.WriteString(v)
		} else {
			writeQuotedMIMEValue(b, v)
		}
	}
	return b.String(), nil
}

// SanitizeFilename validates a candidate filename and rejects path traversal (".."),
// directory separators ('/', '\'), NUL/control characters, leading dots (".env"),
// and Windows reserved device names (CON, PRN, AUX, NUL, COM1..COM9, LPT1..LPT9).
func SanitizeFilename(raw string) (string, error) {
	if err := checkNoControlChars(raw, "SanitizeFilename", "filename"); err != nil {
		return "", newError(CodeUnsafeFilename, ErrUnsafeFilename, "SanitizeFilename", "filename", err.Error())
	}
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.TrimRight(trimmed, ". ")
	if trimmed == "" || !utf8.ValidString(trimmed) {
		return "", newError(CodeUnsafeFilename, ErrUnsafeFilename, "SanitizeFilename", "filename", "filename is empty or invalid UTF-8")
	}
	if strings.Contains(trimmed, "..") || strings.ContainsAny(trimmed, `/\:`) {
		return "", newError(CodeUnsafeFilename, ErrUnsafeFilename, "SanitizeFilename", "filename",
			fmt.Sprintf("filename %q contains path traversal or separator characters", raw))
	}
	if strings.HasPrefix(trimmed, ".") {
		return "", newError(CodeUnsafeFilename, ErrUnsafeFilename, "SanitizeFilename", "filename",
			fmt.Sprintf("filename %q cannot start with a leading dot", raw))
	}
	for _, r := range trimmed {
		if unicode.IsControl(r) {
			return "", newError(CodeUnsafeFilename, ErrUnsafeFilename, "SanitizeFilename", "filename", "filename contains Unicode control character")
		}
	}

	stem := trimmed
	if dot := strings.IndexByte(stem, '.'); dot >= 0 {
		stem = stem[:dot]
	}
	switch strings.ToUpper(stem) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return "", newError(CodeUnsafeFilename, ErrUnsafeFilename, "SanitizeFilename", "filename",
			fmt.Sprintf("filename %q uses reserved device name %q", raw, stem))
	}
	if len(trimmed) > 255 {
		return "", newError(CodeUnsafeFilename, ErrUnsafeFilename, "SanitizeFilename", "filename", "filename exceeds 255 bytes")
	}
	return trimmed, nil
}

// EncodeWordRFC2047 encodes text using RFC 2047 encoded-word syntax ("B" for base64 or "Q" for quoted-printable).
func EncodeWordRFC2047(text string, encoding string) (string, error) {
	if err := checkNoControlChars(text, "EncodeWordRFC2047", ""); err != nil {
		return "", err
	}
	switch strings.ToUpper(strings.TrimSpace(encoding)) {
	case "Q":
		return stdmime.QEncoding.Encode("utf-8", text), nil
	case "B", "":
		return stdmime.BEncoding.Encode("utf-8", text), nil
	default:
		return "", newError(CodeInvalidEncodedWord, ErrInvalidEncodedWord, "EncodeWordRFC2047", "",
			fmt.Sprintf("unsupported RFC 2047 encoding %q (expected \"B\" or \"Q\")", encoding))
	}
}

// DecodeWordsRFC2047 decodes RFC 2047 encoded-words (=?charset?encoding?text?=) in raw.
// Built-in charsets are UTF-8, US-ASCII, and ISO-8859-1. Additional charsets use customCharset if provided,
// or return ErrUnsupportedCharset.
func DecodeWordsRFC2047(raw string, customCharset CharsetDecoder) (string, error) {
	if err := checkNoControlChars(raw, "DecodeWordsRFC2047", ""); err != nil {
		return "", err
	}
	var unsupportedCharset string
	dec := &stdmime.WordDecoder{
		CharsetReader: func(charset string, input io.Reader) (io.Reader, error) {
			cs := strings.ToLower(strings.TrimSpace(charset))
			switch cs {
			case "utf-8", "utf8", "us-ascii", "ascii":
				return input, nil
			case "iso-8859-1", "latin1", "iso_8859-1":
				return newISO88591Reader(input), nil
			}
			if customCharset != nil {
				return customCharset(cs, input)
			}
			unsupportedCharset = cs
			return nil, fmt.Errorf("%w: %s", ErrUnsupportedCharset, cs)
		},
	}
	out, err := dec.DecodeHeader(raw)
	if err != nil {
		if unsupportedCharset != "" {
			return "", newError(CodeUnsupportedCharset, ErrUnsupportedCharset, "DecodeWordsRFC2047", "",
				fmt.Sprintf("unsupported charset %q in RFC 2047 encoded-word", unsupportedCharset))
		}
		return "", newError(CodeInvalidEncodedWord, ErrInvalidEncodedWord, "DecodeWordsRFC2047", "", err.Error())
	}
	if err := checkNoControlChars(out, "DecodeWordsRFC2047", ""); err != nil {
		return "", err
	}
	return out, nil
}

func decodeExtendedParameterValue(raw string, customCharset CharsetDecoder) (decoded, charset, lang string, err error) {
	firstTick := strings.IndexByte(raw, '\'')
	if firstTick < 0 {
		return "", "", "", newError(CodeInvalidParameter, ErrInvalidParameter, "ParseContentDisposition", "filename*",
			"missing charset delimiter ''' in extended parameter")
	}
	rest := raw[firstTick+1:]
	secondTick := strings.IndexByte(rest, '\'')
	if secondTick < 0 {
		return "", "", "", newError(CodeInvalidParameter, ErrInvalidParameter, "ParseContentDisposition", "filename*",
			"missing language delimiter ''' in extended parameter")
	}
	charset = strings.ToLower(strings.TrimSpace(raw[:firstTick]))
	lang = strings.TrimSpace(rest[:secondTick])
	encoded := rest[secondTick+1:]

	rawBytes, err := percentDecodeBytes(encoded)
	if err != nil {
		return "", charset, lang, newError(CodeInvalidParameter, ErrInvalidParameter, "ParseContentDisposition", "filename*", err.Error())
	}

	switch charset {
	case "utf-8", "utf8":
		if !utf8.Valid(rawBytes) {
			return "", charset, lang, newError(CodeInvalidParameter, ErrInvalidParameter, "ParseContentDisposition", "filename*", "invalid UTF-8 sequence in filename*")
		}
		return string(rawBytes), "utf-8", lang, nil
	case "us-ascii", "ascii":
		for _, b := range rawBytes {
			if b >= 0x80 {
				return "", charset, lang, newError(CodeInvalidParameter, ErrInvalidParameter, "ParseContentDisposition", "filename*", "non-ASCII byte in us-ascii filename*")
			}
		}
		return string(rawBytes), "us-ascii", lang, nil
	case "iso-8859-1", "latin1", "iso_8859-1":
		out, _ := io.ReadAll(newISO88591Reader(bytes.NewReader(rawBytes)))
		return string(out), "iso-8859-1", lang, nil
	default:
		if customCharset != nil {
			r, cerr := customCharset(charset, bytes.NewReader(rawBytes))
			if cerr == nil && r != nil {
				out, rerr := io.ReadAll(r)
				if rerr == nil {
					return string(out), charset, lang, nil
				}
			}
		}
		return "", charset, lang, newError(CodeUnsupportedCharset, ErrUnsupportedCharset, "ParseContentDisposition", "filename*",
			fmt.Sprintf("unsupported charset %q in extended parameter", charset))
	}
}

func percentDecodeBytes(s string) ([]byte, error) {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '%' {
			if i+2 >= len(s) {
				return nil, fmt.Errorf("incomplete percent-encoding in %q", s)
			}
			hi, ok1 := fromHexChar(s[i+1])
			lo, ok2 := fromHexChar(s[i+2])
			if !ok1 || !ok2 {
				return nil, fmt.Errorf("invalid hex digits in percent-encoding %q", s[i:i+3])
			}
			out = append(out, (hi<<4)|lo)
			i += 2
			continue
		}
		out = append(out, s[i])
	}
	return out, nil
}

func fromHexChar(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	default:
		return 0, false
	}
}

func rfc8187PercentEncode(s string) string {
	const hexUpper = "0123456789ABCDEF"
	var b strings.Builder
	b.Grow(len(s) * 2)
	for i := 0; i < len(s); i++ {
		c := s[i]
		// RFC 8187 attr-char: ALPHA / DIGIT / "!" / "#" / "$" / "&" / "+" / "-" / "." / "^" / "_" / "`" / "|" / "~"
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '!' || c == '#' || c == '$' || c == '&' || c == '+' || c == '-' || c == '.' ||
			c == '^' || c == '_' || c == '`' || c == '|' || c == '~' {
			b.WriteByte(c)
		} else {
			b.WriteByte('%')
			b.WriteByte(hexUpper[c>>4])
			b.WriteByte(hexUpper[c&0x0f])
		}
	}
	return b.String()
}

func splitRFC2231Chunks(encoded string, maxChunk int) []string {
	if maxChunk < 12 {
		maxChunk = 12
	}
	var chunks []string
	rem := encoded
	for len(rem) > maxChunk {
		cut := maxChunk
		// Never split in the middle of a 3-char %XX sequence
		if rem[cut-1] == '%' {
			cut--
		} else if cut >= 2 && rem[cut-2] == '%' {
			cut -= 2
		}
		chunks = append(chunks, rem[:cut])
		rem = rem[cut:]
	}
	if len(rem) > 0 {
		chunks = append(chunks, rem)
	}
	return chunks
}

func isPureASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func toASCIIFilenameFallback(s string) string {
	if isPureASCII(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r >= 0x20 && r < 0x7f && r != '"' && r != '\\' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	res := strings.TrimLeft(b.String(), ".")
	if res == "" {
		return "download"
	}
	return res
}

type iso88591Reader struct {
	r   io.Reader
	buf [256]byte
	out bytes.Buffer
}

func newISO88591Reader(r io.Reader) io.Reader {
	return &iso88591Reader{r: r}
}

func (l *iso88591Reader) Read(p []byte) (int, error) {
	if l.out.Len() > 0 {
		return l.out.Read(p)
	}
	n, err := l.r.Read(l.buf[:])
	for i := 0; i < n; i++ {
		l.out.WriteRune(rune(l.buf[i]))
	}
	if l.out.Len() > 0 {
		rn, _ := l.out.Read(p)
		return rn, nil
	}
	return 0, err
}

func isCharsetErr(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), ErrUnsupportedCharset.Error())
}
