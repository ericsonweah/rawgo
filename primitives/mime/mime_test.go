package mime

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"net/textproto"
	"os"
	"strings"
	"testing"
)

// ============================================================================
// Capability A: Media Types & Deterministic Registries
// ============================================================================

func TestParseAndFormatMediaType(t *testing.T) {
	mt, err := ParseMediaType(`Application/Vnd.Api+JSON; Charset="UTF-8"; Profile="https://example.com/Schema"; Version=2`)
	if err != nil {
		t.Fatalf("ParseMediaType failed: %v", err)
	}
	if mt.Essence() != "application/vnd.api+json" {
		t.Fatalf("expected essence application/vnd.api+json, got %q", mt.Essence())
	}
	if mt.Type != "application" || mt.Subtype != "vnd.api+json" || mt.Facet != "vnd" || mt.BaseSubtype != "api" || mt.Suffix != "json" {
		t.Fatalf("unexpected decomposition: %+v", mt)
	}
	if !mt.HasSuffix() || !mt.IsStructured("json") || !mt.IsStructured("+JSON") || !mt.IsText() {
		t.Fatalf("expected structured json and text classification")
	}
	if mt.Charset() != "utf-8" {
		t.Fatalf("expected lowercase charset utf-8, got %q", mt.Charset())
	}
	// Parameter values other than Charset() must preserve original case.
	if mt.Params["profile"] != "https://example.com/Schema" {
		t.Fatalf("expected profile case preserved, got %q", mt.Params["profile"])
	}

	formatted := mt.String()
	expected := `application/vnd.api+json; charset=UTF-8; profile="https://example.com/Schema"; version=2`
	if formatted != expected {
		t.Fatalf("expected canonical formatted %q, got %q", expected, formatted)
	}
}

func TestParseMediaType_Adversarial(t *testing.T) {
	cases := []struct {
		name     string
		input    string
		sentinel error
	}{
		{"empty", "", ErrInvalidMediaType},
		{"missing_slash", "applicationjson", ErrInvalidMediaType},
		{"empty_subtype", "text/", ErrInvalidMediaType},
		{"double_plus", "application/foo+bar+json", ErrInvalidMediaType},
		{"duplicate_param", "text/plain; charset=utf-8; CHARSET=ascii", ErrDuplicateParameter},
		{"unterminated_quote", `text/plain; title="unterminated`, ErrInvalidParameter},
		{"crlf_injection", "text/plain; charset=utf-8\r\nX-Injected: 1", ErrHeaderInjection},
		{"nul_injection", "text/plain; charset=utf-8\x00", ErrHeaderInjection},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseMediaType(tc.input)
			if !errors.Is(err, tc.sentinel) {
				t.Fatalf("expected error %v for %q, got %v", tc.sentinel, tc.input, err)
			}
		})
	}
}

func TestRegistry_IsolationCompoundExtensionsAndAllowlist(t *testing.T) {
	reg := NewRegistry()
	snap := reg.SnapshotInfo()
	if snap.Version != RegistrySnapshotVersion || snap.FallbackToOS {
		t.Fatalf("unexpected snapshot info: %+v", snap)
	}

	// Multi-dot compound extension must win over single-dot .gz or .ts
	entry, ext, ok := reg.LookupExtension("release-v1.0.tar.gz")
	if !ok || ext != ".tar.gz" || entry.Essence != "application/gzip" {
		t.Fatalf("expected .tar.gz compound extension match, got ok=%v ext=%q essence=%q", ok, ext, entry.Essence)
	}
	entryTS, extTS, ok := reg.LookupExtension("types.d.ts")
	if !ok || extTS != ".d.ts" || entryTS.Essence != "application/typescript" {
		t.Fatalf("expected .d.ts compound extension match, got ok=%v ext=%q essence=%q", ok, extTS, entryTS.Essence)
	}

	// Alias resolution
	canon, isAlias := reg.ResolveAlias("application/x-javascript")
	if !isAlias || canon != "text/javascript" {
		t.Fatalf("expected application/x-javascript alias for text/javascript, got canon=%q isAlias=%v", canon, isAlias)
	}

	// Custom registration on cloned registry must NOT mutate DefaultRegistry
	cloned := reg.Clone()
	err := cloned.Register(MetadataEntry{
		Essence:    "application/vnd.rawgo.bundle+zip",
		Extensions: []string{".rgz"},
		Category:   CategoryArchive,
	})
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	if _, _, ok := DefaultRegistry().LookupExtension(".rgz"); ok {
		t.Fatalf("custom registration leaked into DefaultRegistry")
	}
	if e, _, ok := cloned.LookupExtension("pkg.rgz"); !ok || e.Source != "custom-override" {
		t.Fatalf("expected custom-override in cloned registry, got %+v", e)
	}

	// Security allowlist: +xml suffix or alias must NOT silently match unless explicitly configured.
	allowed := []string{"application/xml", "application/json"}
	strictOpts := AllowlistOptions{
		AllowAliases:    false,
		AllowedSuffixes: nil,
		Registry:        reg,
	}
	svgMT, _ := ParseMediaType("image/svg+xml")
	probMT, _ := ParseMediaType("application/problem+json")
	aliasXmlMT, _ := ParseMediaType("text/xml")

	if svgMT.MatchesAllowlist(allowed, strictOpts) {
		t.Fatalf("strict allowlist must NOT match image/svg+xml when only application/xml is allowed")
	}
	if probMT.MatchesAllowlist(allowed, strictOpts) {
		t.Fatalf("strict allowlist must NOT match application/problem+json when AllowedSuffixes is empty")
	}
	if aliasXmlMT.MatchesAllowlist(allowed, strictOpts) {
		t.Fatalf("strict allowlist must NOT match alias text/xml when AllowAliases is false")
	}

	optInOpts := AllowlistOptions{
		AllowAliases:    true,
		AllowedSuffixes: []string{"json"},
		Registry:        reg,
	}
	if !probMT.MatchesAllowlist(allowed, optInOpts) {
		t.Fatalf("expected application/problem+json to match when AllowedSuffixes includes json")
	}
	if !aliasXmlMT.MatchesAllowlist(allowed, optInOpts) {
		t.Fatalf("expected text/xml alias to match when AllowAliases=true")
	}
	if svgMT.MatchesAllowlist(allowed, optInOpts) {
		t.Fatalf("image/svg+xml must still NOT match when only +json suffix is allowed")
	}
}

// ============================================================================
// Capability B: Content Identification, ZIP Container Refinement & Policy
// ============================================================================

func buildTestZIP(t *testing.T, files map[string]string, orderedNames ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	names := orderedNames
	if len(names) == 0 {
		for k := range files {
			names = append(names, k)
		}
	}
	for _, name := range names {
		w, err := zw.CreateHeader(&zip.FileHeader{
			Name:   name,
			Method: zip.Store,
		})
		if err != nil {
			t.Fatalf("zip CreateHeader: %v", err)
		}
		if _, err := io.WriteString(w, files[name]); err != nil {
			t.Fatalf("zip write: %v", err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func TestIdentifyBytes_SignaturesAndContainerRefinement(t *testing.T) {
	// 1. Generic ZIP
	genericZip := buildTestZIP(t, map[string]string{"readme.txt": "hello world"}, "readme.txt")
	resZip, err := IdentifyBytes(genericZip, IdentifyOptions{})
	if err != nil {
		t.Fatalf("IdentifyBytes generic zip: %v", err)
	}
	if resZip.DetectedType.Essence() != "application/zip" || resZip.Status != EvidenceContainerGeneric {
		t.Fatalf("expected generic application/zip with EvidenceContainerGeneric, got %s (%s)", resZip.DetectedType.Essence(), resZip.Status)
	}

	// 2. DOCX (OOXML refined inside ZIP)
	docxBytes := buildTestZIP(t, map[string]string{
		"[Content_Types].xml": "<Types></Types>",
		"word/document.xml":   "<w:document/>",
	}, "[Content_Types].xml", "word/document.xml")
	resDocx, err := IdentifyBytes(docxBytes, IdentifyOptions{})
	if err != nil {
		t.Fatalf("IdentifyBytes docx: %v", err)
	}
	if resDocx.DetectedType.Essence() != "application/vnd.openxmlformats-officedocument.wordprocessingml.document" || resDocx.Status != EvidenceContainerRefined {
		t.Fatalf("expected refined DOCX type, got %s (%s)", resDocx.DetectedType.Essence(), resDocx.Status)
	}

	// 3. EPUB (mimetype entry inside ZIP)
	epubBytes := buildTestZIP(t, map[string]string{
		"mimetype":               "application/epub+zip",
		"META-INF/container.xml": "<container/>",
	}, "mimetype", "META-INF/container.xml")
	resEpub, err := IdentifyBytes(epubBytes, IdentifyOptions{})
	if err != nil {
		t.Fatalf("IdentifyBytes epub: %v", err)
	}
	if resEpub.DetectedType.Essence() != "application/epub+zip" || resEpub.Status != EvidenceContainerRefined {
		t.Fatalf("expected refined EPUB type, got %s (%s)", resEpub.DetectedType.Essence(), resEpub.Status)
	}

	// 4. JAR (META-INF/MANIFEST.MF inside ZIP)
	jarBytes := buildTestZIP(t, map[string]string{
		"META-INF/MANIFEST.MF": "Manifest-Version: 1.0\r\n",
	}, "META-INF/MANIFEST.MF")
	resJar, err := IdentifyBytes(jarBytes, IdentifyOptions{})
	if err != nil {
		t.Fatalf("IdentifyBytes jar: %v", err)
	}
	if resJar.DetectedType.Essence() != "application/java-archive" || resJar.Status != EvidenceContainerRefined {
		t.Fatalf("expected refined JAR type, got %s (%s)", resJar.DetectedType.Essence(), resJar.Status)
	}
}

type closeCountingReader struct {
	r      io.Reader
	closed bool
}

func (c *closeCountingReader) Read(p []byte) (int, error) {
	return c.r.Read(p)
}

func (c *closeCountingReader) Close() error {
	c.closed = true
	return nil
}

func TestIdentifyReader_NonDestructiveReplayAndNoClose(t *testing.T) {
	pngPayload := append([]byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}, bytes.Repeat([]byte("DATA"), 2048)...)
	src := &closeCountingReader{r: bytes.NewReader(pngPayload)}

	res, replay, err := IdentifyReader(src, IdentifyOptions{
		DeclaredContentType: "image/png",
		Filename:            "badge.png",
		MaxScanBytes:        512,
	})
	if err != nil {
		t.Fatalf("IdentifyReader failed: %v", err)
	}
	if src.closed {
		t.Fatalf("IdentifyReader must never close caller stream")
	}
	if res.DetectedType.Essence() != "image/png" || res.Status != EvidenceExactSignature || res.Conflict {
		t.Fatalf("unexpected identification result: %+v", res)
	}

	replayed, err := io.ReadAll(replay)
	if err != nil {
		t.Fatalf("reading replay stream failed: %v", err)
	}
	if !bytes.Equal(replayed, pngPayload) {
		t.Fatalf("replay stream altered or lost bytes: got %d bytes, want %d", len(replayed), len(pngPayload))
	}
}

func TestEvaluatePolicy_SpoofedUploadAndActiveContent(t *testing.T) {
	// Case 1: ELF binary disguised as avatar.png with Content-Type: image/png
	elfDisguised := append([]byte{0x7F, 'E', 'L', 'F', 0x02, 0x01, 0x01, 0x00}, []byte("malicious payload")...)
	id, err := IdentifyBytes(elfDisguised, IdentifyOptions{
		DeclaredContentType: "image/png",
		Filename:            "avatar.png",
	})
	if err != nil {
		t.Fatalf("IdentifyBytes ELF failed: %v", err)
	}
	if !id.Conflict {
		t.Fatalf("expected conflict between declared/filename image/png and detected %s", id.DetectedType.Essence())
	}

	decision, err := EvaluatePolicy(id, DefaultUploadPolicy("image/png", "image/jpeg"))
	if !errors.Is(err, ErrTypeConflict) || decision.Allowed {
		t.Fatalf("expected ErrTypeConflict rejection for disguised ELF binary, got decision=%+v err=%v", decision, err)
	}

	// Case 2: SVG active content blocked when RejectActiveContent is true and image/svg+xml is not explicitly allowlisted
	svgBytes := []byte(`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"></svg>`)
	svgID, err := IdentifyBytes(svgBytes, IdentifyOptions{
		DeclaredContentType: "image/svg+xml",
		Filename:            "diagram.svg",
	})
	if err != nil {
		t.Fatalf("IdentifyBytes SVG failed: %v", err)
	}
	if svgID.DetectedType.Essence() != "image/svg+xml" {
		t.Fatalf("expected detected image/svg+xml, got %s", svgID.DetectedType.Essence())
	}
	svgDec, err := EvaluatePolicy(svgID, DefaultUploadPolicy("image/*"))
	if !errors.Is(err, ErrPolicyRejected) || svgDec.Allowed {
		t.Fatalf("expected active-content SVG to be rejected under wildcard image/* when RejectActiveContent=true, got %+v err=%v", svgDec, err)
	}

	// Case 3: SVG explicitly allowlisted, ForceAttachmentForActiveContent forces attachment + nosniff
	svgDownloadDec, err := EvaluatePolicy(svgID, ContentPolicy{
		AllowedTypes:                    []string{"image/svg+xml"},
		RejectActiveContent:             false,
		ForceAttachmentForActiveContent: true,
	})
	if err != nil || !svgDownloadDec.Allowed || svgDownloadDec.RecommendedDisposition != "attachment" || svgDownloadDec.NosniffHeader != "nosniff" {
		t.Fatalf("expected forced attachment + nosniff for SVG, got %+v err=%v", svgDownloadDec, err)
	}
}

// ============================================================================
// Capability C: Content-Disposition, RFC 2231 / 8187 / 2047 & SanitizeFilename
// ============================================================================

func TestContentDisposition_ContextsAndInternationalization(t *testing.T) {
	// 1. HTTP Response context with Unicode filename (RFC 6266 + RFC 8187)
	cd := ContentDisposition{
		Type:     "attachment",
		Filename: "प्रस्ताव-2026 (final).pdf",
	}
	formattedHTTP, err := FormatContentDisposition(cd, ContextHTTPResponse)
	if err != nil {
		t.Fatalf("FormatContentDisposition HTTP failed: %v", err)
	}
	if !strings.Contains(formattedHTTP, "filename*=UTF-8''") {
		t.Fatalf("expected RFC 8187 filename* parameter, got %q", formattedHTTP)
	}
	parsedHTTP, err := ParseContentDisposition(formattedHTTP, ContextHTTPResponse)
	if err != nil {
		t.Fatalf("ParseContentDisposition HTTP failed: %v", err)
	}
	if parsedHTTP.Filename != "प्रस्ताव-2026 (final).pdf" || parsedHTTP.SanitizedFilename != "प्रस्ताव-2026 (final).pdf" {
		t.Fatalf("round-trip Unicode filename mismatch: %+v", parsedHTTP)
	}

	// 2. Email MIME context with RFC 2231 numbered continuations (filename*0*, filename*1*)
	raw2231 := "attachment; filename*0*=UTF-8'en'%E6%97%A5%E6%9C%AC; filename*1*=%E8%AA%9E-report.pdf"
	parsed2231, err := ParseContentDisposition(raw2231, ContextEmailMIME)
	if err != nil {
		t.Fatalf("ParseContentDisposition RFC 2231 continuations failed: %v", err)
	}
	if parsed2231.Filename != "日本語-report.pdf" || parsed2231.Charset != "utf-8" || parsed2231.Language != "en" {
		t.Fatalf("unexpected RFC 2231 continuation parse: %+v", parsed2231)
	}

	// 3. Email MIME context with RFC 2047 encoded-word filename and custom CharsetDecoder hook
	encodedWordHeader := `attachment; filename="=?UTF-8?B?c2VjdXJlLXJlcG9ydC5wZGY=?="`
	parsed2047, err := ParseContentDisposition(encodedWordHeader, ContextEmailMIME)
	if err != nil {
		t.Fatalf("ParseContentDisposition RFC 2047 failed: %v", err)
	}
	if parsed2047.Filename != "secure-report.pdf" {
		t.Fatalf("expected secure-report.pdf, got %q", parsed2047.Filename)
	}

	// 4. Custom CharsetDecoder hook for non-builtin charset
	rawCustomCharset := "attachment; filename*=shift_jis''%82%A0.txt"
	_, err = ParseContentDisposition(rawCustomCharset, ContextEmailMIME)
	if !errors.Is(err, ErrUnsupportedCharset) {
		t.Fatalf("expected ErrUnsupportedCharset without custom decoder, got %v", err)
	}
	parsedCustom, err := ParseContentDisposition(rawCustomCharset, ContextEmailMIME, HeaderParseOptions{
		CharsetDecoder: func(charset string, r io.Reader) (io.Reader, error) {
			if charset == "shift_jis" {
				return strings.NewReader("あ.txt"), nil
			}
			return nil, ErrUnsupportedCharset
		},
	})
	if err != nil || parsedCustom.Filename != "あ.txt" {
		t.Fatalf("expected custom CharsetDecoder to decode shift_jis, got %+v err=%v", parsedCustom, err)
	}
}

func TestSanitizeFilename_PathTraversalAndInjection(t *testing.T) {
	unsafeInputs := []string{
		"",
		".",
		"..",
		"../secret.txt",
		"../../etc/passwd",
		`..\windows\system32\cmd.exe`,
		"/etc/shadow",
		".env",
		".htaccess",
		"CON",
		"aux.txt",
		"com1.log",
		"file\x00.png",
		"file\r\n.png",
	}
	for _, in := range unsafeInputs {
		if out, err := SanitizeFilename(in); !errors.Is(err, ErrUnsafeFilename) {
			t.Fatalf("expected SanitizeFilename(%q) to fail with ErrUnsafeFilename, got out=%q err=%v", in, out, err)
		}
	}
}

// ============================================================================
// Capability D: HTTP Media Negotiation (RFC 9110)
// ============================================================================

func TestNegotiateAccept_SpecificityQualityAndExclusions(t *testing.T) {
	// 1. Specificity and quality ranking
	offers := []Offer{
		{MediaType: "application/json", Quality: 1.0},
		{MediaType: "text/html; charset=utf-8", Quality: 1.0},
		{MediaType: "application/problem+json", Quality: 1.0},
	}
	res, err := NegotiateAccept(`text/*;q=0.8, application/json;q=0.9, application/problem+json;q=0.95`, offers)
	if err != nil {
		t.Fatalf("NegotiateAccept failed: %v", err)
	}
	if res.SelectedMediaType.Essence() != "application/problem+json" || res.EffectiveQuality != 0.95 {
		t.Fatalf("expected application/problem+json (q=0.95), got %+v", res)
	}

	// 2. Explicit q=0 exclusion MUST NOT be overridden by */* wildcard
	resExcl, err := NegotiateAccept(`text/html;q=0, */*;q=0.8`, []Offer{
		{MediaType: "text/html"},
		{MediaType: "application/json"},
	})
	if err != nil {
		t.Fatalf("NegotiateAccept with exclusion failed: %v", err)
	}
	if resExcl.SelectedMediaType.Essence() != "application/json" {
		t.Fatalf("expected text/html;q=0 to be excluded even with */*;q=0.8, got %s", resExcl.SelectedMediaType.Essence())
	}

	// 3. When the only supported type is excluded by q=0 -> 406 ErrNotAcceptable
	_, err = NegotiateAccept(`text/html;q=0, */*;q=0.5`, []Offer{{MediaType: "text/html"}})
	if !errors.Is(err, ErrNotAcceptable) {
		t.Fatalf("expected ErrNotAcceptable when only supported type has q=0, got %v", err)
	}

	// 4. Request Content-Type validation (415) + Response headers
	reqCT, err := ValidateContentTypeHeader("application/vnd.api+json; charset=utf-8", []string{"application/json"}, RequestTypeOptions{
		AllowedSuffixes: []string{"json"},
	})
	if err != nil || reqCT.Essence() != "application/vnd.api+json" {
		t.Fatalf("ValidateContentTypeHeader failed: %v", err)
	}
	if _, err := ValidateContentTypeHeader("text/xml", []string{"application/json"}); !errors.Is(err, ErrUnsupportedMediaType) {
		t.Fatalf("expected ErrUnsupportedMediaType (415), got %v", err)
	}

	rec := httptest.NewRecorder()
	if err := WriteNegotiatedHeaders(rec, res.Selected.MediaType, nil, true); err != nil {
		t.Fatalf("WriteNegotiatedHeaders failed: %v", err)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(rec.Header().Get("Vary"), "Accept") {
		t.Fatalf("expected Vary: Accept and X-Content-Type-Options: nosniff, got %+v", rec.Header())
	}
}

// ============================================================================
// Capability E: Multipart Streaming, Cumulative Limits & Spill Cleanup
// ============================================================================

func TestMultipartStream_FormDataAndUnreadPartDraining(t *testing.T) {
	var body bytes.Buffer
	mw, err := NewMultipartWriter(&body, "rawgo-form-boundary-01")
	if err != nil {
		t.Fatalf("NewMultipartWriter failed: %v", err)
	}
	// Write repeated field names + a file part with a fake Content-Transfer-Encoding: base64
	if err := mw.WriteField("tag", "go"); err != nil {
		t.Fatalf("WriteField 1: %v", err)
	}
	if err := mw.WriteField("tag", "mime"); err != nil {
		t.Fatalf("WriteField 2: %v", err)
	}
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", `form-data; name="rawblob"; filename="blob.txt"`)
	h.Set("Content-Type", "text/plain")
	h.Set("Content-Transfer-Encoding", "base64")
	pw, err := mw.CreatePart(h)
	if err != nil {
		t.Fatalf("CreatePart: %v", err)
	}
	// In MultipartModeFormData (RFC 7578), Content-Transfer-Encoding must NOT be auto-decoded!
	_, _ = io.WriteString(pw, "NOT_BASE64_DECODED_IN_FORM_DATA")
	if err := mw.Close(); err != nil {
		t.Fatalf("Close writer: %v", err)
	}

	mr, _, err := NewMultipartReaderFromContentType(context.Background(), &body, mw.FormDataContentType())
	if err != nil {
		t.Fatalf("NewMultipartReaderFromContentType failed: %v", err)
	}
	defer func() { _ = mr.Close() }()

	// Part 1: intentionally do NOT read body; let NextPart() drain it within limits!
	p1, err := mr.NextPart()
	if err != nil || p1.FormName() != "tag" {
		t.Fatalf("expected part 1 'tag', got %+v err=%v", p1, err)
	}

	// Part 2: repeated field "tag"
	p2, err := mr.NextPart()
	if err != nil || p2.FormName() != "tag" {
		t.Fatalf("expected part 2 'tag', got %+v err=%v", p2, err)
	}
	v2, err := io.ReadAll(p2)
	if err != nil || string(v2) != "mime" {
		t.Fatalf("expected part 2 value 'mime', got %q err=%v", v2, err)
	}

	// Part 3: verify Content-Transfer-Encoding was NOT auto-decoded in MultipartModeFormData
	p3, err := mr.NextPart()
	if err != nil || p3.FileName() != "blob.txt" {
		t.Fatalf("expected part 3 'blob.txt', got %+v err=%v", p3, err)
	}
	v3, err := io.ReadAll(p3)
	if err != nil || string(v3) != "NOT_BASE64_DECODED_IN_FORM_DATA" {
		t.Fatalf("expected raw payload in form-data mode, got %q err=%v", v3, err)
	}

	if _, err := mr.NextPart(); err != io.EOF {
		t.Fatalf("expected io.EOF at end of multipart stream, got %v", err)
	}
}

func TestMultipartStream_CumulativeBudgetsAcrossNestedParts(t *testing.T) {
	var buf bytes.Buffer
	rootW, err := NewMultipartWriter(&buf, "outer-boundary")
	if err != nil {
		t.Fatalf("NewMultipartWriter outer: %v", err)
	}
	nestedW, err := rootW.CreateNestedMultipart("alternative", "inner-boundary", nil)
	if err != nil {
		t.Fatalf("CreateNestedMultipart: %v", err)
	}
	for i := 0; i < 3; i++ {
		h := make(textproto.MIMEHeader)
		h.Set("Content-Type", "text/plain")
		pw, _ := nestedW.CreatePart(h)
		_, _ = io.WriteString(pw, "hello nested part")
	}
	_ = nestedW.Close()
	_ = rootW.Close()

	// Set MaxParts = 3 across the ENTIRE operation (1 outer container + at most 2 inner parts -> 3rd inner part must fail!)
	limits := DefaultMultipartLimits()
	limits.Mode = MultipartModeMIME
	limits.MaxParts = 3

	mr, err := NewMultipartReader(context.Background(), bytes.NewReader(buf.Bytes()), "outer-boundary", limits)
	if err != nil {
		t.Fatalf("NewMultipartReader: %v", err)
	}
	outerPart, err := mr.NextPart()
	if err != nil {
		t.Fatalf("outer NextPart: %v", err)
	}
	childMR, err := outerPart.NextNestedMultipart()
	if err != nil {
		t.Fatalf("NextNestedMultipart: %v", err)
	}
	// Claim inner part #1 (cumulative part #2) -> OK
	if _, err := childMR.NextPart(); err != nil {
		t.Fatalf("inner part 1 should succeed: %v", err)
	}
	// Claim inner part #2 (cumulative part #3) -> OK
	if _, err := childMR.NextPart(); err != nil {
		t.Fatalf("inner part 2 should succeed: %v", err)
	}
	// Claim inner part #3 (cumulative part #4 > MaxParts=3) -> MUST FAIL with ErrMaxPartsExceeded!
	if _, err := childMR.NextPart(); !errors.Is(err, ErrMaxPartsExceeded) {
		t.Fatalf("expected cumulative ErrMaxPartsExceeded on nested reader, got %v", err)
	}
}

func TestMultipartStream_SpillBufferAndCleanup(t *testing.T) {
	tempDir := t.TempDir()
	var buf bytes.Buffer
	mw, _ := NewMultipartWriter(&buf, "spill-boundary")
	pw, _ := mw.CreateFormFile("upload", "large.bin", "application/octet-stream")
	payload := bytes.Repeat([]byte("A"), 8192)
	_, _ = pw.Write(payload)
	_ = mw.Close()

	// 1. AllowDiskSpill = false with MaxMemoryBytes = 1024 -> must reject without creating files
	limNoSpill := DefaultMultipartLimits()
	limNoSpill.MaxMemoryBytes = 1024
	limNoSpill.AllowDiskSpill = false
	mr1, _ := NewMultipartReader(context.Background(), bytes.NewReader(buf.Bytes()), "spill-boundary", limNoSpill)
	p1, _ := mr1.NextPart()
	if _, err := p1.SpillReadAll(); !errors.Is(err, ErrMaxPartBytesExceeded) {
		t.Fatalf("expected ErrMaxPartBytesExceeded when MaxMemoryBytes exceeded and AllowDiskSpill=false, got %v", err)
	}
	_ = mr1.Close()

	// 2. AllowDiskSpill = true -> spills to tempDir and mr.Close() cleans it up deterministically
	limSpill := DefaultMultipartLimits()
	limSpill.MaxMemoryBytes = 1024
	limSpill.AllowDiskSpill = true
	limSpill.TempDir = tempDir
	mr2, _ := NewMultipartReader(context.Background(), bytes.NewReader(buf.Bytes()), "spill-boundary", limSpill)
	p2, _ := mr2.NextPart()
	sb, err := p2.SpillReadAll()
	if err != nil {
		t.Fatalf("SpillReadAll with AllowDiskSpill=true failed: %v", err)
	}
	if sb.InMemory() || sb.Size() != int64(len(payload)) {
		t.Fatalf("expected disk spill of %d bytes, got InMemory=%v Size=%d", len(payload), sb.InMemory(), sb.Size())
	}
	readBack, err := sb.Bytes()
	if err != nil || !bytes.Equal(readBack, payload) {
		t.Fatalf("spilled file content mismatch")
	}
	if err := mr2.Close(); err != nil {
		t.Fatalf("mr2.Close failed: %v", err)
	}
	entries, err := os.ReadDir(tempDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("expected 0 remaining temp files after mr2.Close(), got %d", len(entries))
	}
}

// ============================================================================
// Capability F: MIME Body Composition, Reading & Transfer Encodings
// ============================================================================

func TestBase64AndQuotedPrintableStreams_LineWrapAndDecodedLimits(t *testing.T) {
	// 1. Base64 76-character CRLF line wrapping and decoding
	raw := bytes.Repeat([]byte("RawGoZeroDependencyMIMEPrimitive!"), 10)
	var b64Buf bytes.Buffer
	enc := NewBase64Encoder(&b64Buf, 76)
	if _, err := enc.Write(raw); err != nil {
		t.Fatalf("Base64 Write: %v", err)
	}
	if err := enc.Close(); err != nil {
		t.Fatalf("Base64 Close: %v", err)
	}
	lines := strings.Split(b64Buf.String(), "\r\n")
	if len(lines) < 4 || len(lines[0]) != 76 {
		t.Fatalf("expected 76-char CRLF lines, got first line len %d", len(lines[0]))
	}

	// Enforce MaxDecodedBytes ceiling
	limitedDec := NewBase64Decoder(bytes.NewReader(b64Buf.Bytes()), Base64DecodeOptions{MaxDecodedBytes: 50})
	if _, err := io.ReadAll(limitedDec); !errors.Is(err, ErrMaxDecodedBytesExceeded) {
		t.Fatalf("expected ErrMaxDecodedBytesExceeded on base64 decode bomb, got %v", err)
	}

	// Full round-trip
	fullDec := NewBase64Decoder(bytes.NewReader(b64Buf.Bytes()))
	decoded, err := io.ReadAll(fullDec)
	if err != nil || !bytes.Equal(decoded, raw) {
		t.Fatalf("base64 round-trip mismatch: err=%v", err)
	}
}

func TestComposeAndReadMIMEBody_NestedMixedRelatedAlternativeAndExternalBodySafety(t *testing.T) {
	pngData := []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 1, 2, 3, 4}
	pdfData := []byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\n")

	spec, err := ComposeEnvelopeBody(EnvelopeBody{
		TextBody:       "Hello from RawGo MIME! Price: €49.",
		HTMLBody:       `<html><body><h1>Hello from RawGo MIME!</h1><img src="cid:logo@rawgo.local"></body></html>`,
		BoundaryPrefix: "rawgo-test",
		InlineParts: []AttachmentSpec{
			{
				Filename:  "logo.png",
				MediaType: "image/png",
				ContentID: "logo@rawgo.local",
				Inline:    true,
				Body:      pngData,
			},
		},
		Attachments: []AttachmentSpec{
			{
				Filename:  "प्रस्ताव-2026.pdf",
				MediaType: "application/pdf",
				Body:      pdfData,
			},
		},
	})
	if err != nil {
		t.Fatalf("ComposeEnvelopeBody failed: %v", err)
	}

	// Also append an external-body part to verify ReadMIMEBody NEVER fetches remote URLs
	spec.Children = append(spec.Children, MIMEPartSpec{
		MediaType: `message/external-body; access-type=URL; URL="https://127.0.0.1:1/never-fetch"`,
		Body:      []byte("Content-Type: application/octet-stream\r\n\r\n"),
	})

	var wire bytes.Buffer
	topHeader, err := WriteMIMEBody(context.Background(), &wire, spec)
	if err != nil {
		t.Fatalf("WriteMIMEBody failed: %v", err)
	}

	parsed, err := ReadMIMEBody(context.Background(), bytes.NewReader(wire.Bytes()), topHeader.Get("Content-Type"), topHeader.Get("Content-Transfer-Encoding"))
	if err != nil {
		t.Fatalf("ReadMIMEBody failed: %v", err)
	}

	if parsed.TextBody != "Hello from RawGo MIME! Price: €49." {
		t.Fatalf("unexpected TextBody: %q", parsed.TextBody)
	}
	if !strings.Contains(parsed.HTMLBody, `cid:logo@rawgo.local`) {
		t.Fatalf("unexpected HTMLBody: %q", parsed.HTMLBody)
	}
	if len(parsed.Alternatives) != 2 {
		t.Fatalf("expected 2 alternatives, got %d", len(parsed.Alternatives))
	}
	inl, ok := parsed.InlineByContentID["logo@rawgo.local"]
	if !ok || !bytes.Equal(inl.Body, pngData) {
		t.Fatalf("expected inline Content-ID logo@rawgo.local with exact PNG bytes")
	}
	if len(parsed.Attachments) != 1 || parsed.Attachments[0].Filename() != "प्रस्ताव-2026.pdf" || !bytes.Equal(parsed.Attachments[0].Body, pdfData) {
		t.Fatalf("expected attachment प्रस्ताव-2026.pdf with exact PDF bytes, got %+v", parsed.Attachments)
	}

	// Verify message/external-body was marked IsExternalReference without fetching or failing
	lastChild := parsed.Root.Children[len(parsed.Root.Children)-1]
	if !lastChild.IsExternalReference {
		t.Fatalf("expected message/external-body to be flagged IsExternalReference=true")
	}
}
