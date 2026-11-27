package mime

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

// DefaultMaxScanBytes is the default byte budget inspected by IdentifyBytes and IdentifyReader.
const DefaultMaxScanBytes = 4096

// DefaultMaxZIPHeaderEntries is the default maximum number of uncompressed ZIP local file headers
// inspected inside a PK\x03\x04 container before falling back to generic application/zip.
const DefaultMaxZIPHeaderEntries = 16

// EvidenceStatus describes the nature of the content-identification signal without invented confidence percentages.
type EvidenceStatus string

const (
	// EvidenceExactSignature indicates an unambiguous magic-byte header match (e.g. PNG, PDF, WASM, GZIP).
	EvidenceExactSignature EvidenceStatus = "exact_signature"
	// EvidenceContainerRefined indicates a container signature (such as ZIP PK\x03\x04 or RIFF/EBML/ISOBMFF)
	// whose internal header metadata within the scan budget proved a specific subtype (e.g. DOCX, XLSX, EPUB, WebP, AVIF, WebM).
	EvidenceContainerRefined EvidenceStatus = "container_refined"
	// EvidenceContainerGeneric indicates a container signature (such as ZIP PK\x03\x04) where no specific
	// sub-format header matched within the bounded inspection window (reported as application/zip).
	EvidenceContainerGeneric EvidenceStatus = "container_generic"
	// EvidenceTextHeuristic indicates valid UTF-8/BOM text classified via lexical prefix inspection (e.g. text/html, image/svg+xml, application/json, text/plain).
	EvidenceTextHeuristic EvidenceStatus = "text_heuristic"
	// EvidenceBinaryUnknown indicates non-text binary bytes with no recognized magic signature (reported as application/octet-stream).
	EvidenceBinaryUnknown EvidenceStatus = "binary_unknown"
	// EvidenceInsufficientData indicates empty input or fewer bytes than needed to classify content.
	EvidenceInsufficientData EvidenceStatus = "insufficient_data"
	// EvidenceAmbiguous indicates conflicting or inconclusive evidence across hints and content.
	EvidenceAmbiguous EvidenceStatus = "ambiguous"
)

// PrecedenceMode controls how IdentifyBytes and IdentifyReader resolve declared Content-Type,
// filename extension, and content-derived evidence into ResolvedType.
type PrecedenceMode string

const (
	// PrecedenceContentFirst (default) prioritizes content-derived magic-byte evidence, refining generic
	// text/plain or application/zip with compatible filename/declared types only when content is non-contradictory.
	PrecedenceContentFirst PrecedenceMode = "content_first"
	// PrecedenceStrictAgreement requires non-empty declared, filename, and content evidence to agree
	// (or be a compatible refinement of text/plain), returning ErrTypeConflict when they disagree.
	PrecedenceStrictAgreement PrecedenceMode = "strict_agreement"
	// PrecedenceDeclaredIfCompatible uses DeclaredContentType when it is compatible with content evidence,
	// but still flags mismatches if content proves an incompatible binary or active-content format.
	PrecedenceDeclaredIfCompatible PrecedenceMode = "declared_if_compatible"
)

// IdentifyOptions configures bounded content identification.
type IdentifyOptions struct {
	// MaxScanBytes bounds how many bytes are inspected from a slice or read ahead from an io.Reader (0 = DefaultMaxScanBytes 4096).
	MaxScanBytes int
	// InspectZIPContainer enables bounded inspection of ZIP local file headers to distinguish EPUB, DOCX, XLSX, PPTX, ODT, and JAR from generic application/zip.
	// Note: Because Go's zero-value bool is false, set DisableZIPInspection: true to turn off ZIP local header inspection.
	DisableZIPInspection bool
	// MaxZIPHeaderEntries bounds how many ZIP local file headers are examined (0 = DefaultMaxZIPHeaderEntries 16).
	MaxZIPHeaderEntries int
	// DeclaredContentType is the optional client- or caller-declared Content-Type header.
	DeclaredContentType string
	// Filename is the optional filename used for extension lookup.
	Filename string
	// Precedence controls how conflicts between DeclaredContentType, Filename, and content are resolved.
	Precedence PrecedenceMode
	// Registry is the media-type registry used for extension and alias resolution (defaults to DefaultRegistry()).
	Registry *Registry
}

// IdentificationResult is an explainable, structured content-identification report.
// Detection is a classification signal, not proof of full-file validity or malware safety.
type IdentificationResult struct {
	// ResolvedType is the final selected MediaType according to IdentifyOptions.Precedence.
	ResolvedType MediaType
	// DetectedType is the MediaType derived purely from inspecting the byte stream.
	DetectedType MediaType
	// DeclaredType is the parsed DeclaredContentType if supplied and syntactically valid.
	DeclaredType *MediaType
	// FilenameType is the MediaType derived from Filename's extension if recognized.
	FilenameType *MediaType
	// MatchedExtension is the extension (including compound extension like ".tar.gz") matched from Filename.
	MatchedExtension string
	// Status describes the strength and category of the content evidence.
	Status EvidenceStatus
	// SignatureID names the matched signature rule (e.g. "png", "pdf", "zip:docx", "text:html").
	SignatureID string
	// InspectedBytes is the exact number of bytes examined.
	InspectedBytes int
	// StreamTruncatedToWindow is true when the input exceeded MaxScanBytes so only the prefix window was inspected.
	StreamTruncatedToWindow bool
	// Conflict is true when DeclaredType, FilenameType, and DetectedType disagree materially.
	Conflict bool
	// ConflictReason explains any detected mismatch (e.g. spoofed extension or mismatched declared Content-Type).
	ConflictReason string
	// ActiveContentRisk is true if ResolvedType or DetectedType can execute active content in a browser (HTML, SVG, JS, XML, WASM).
	ActiveContentRisk bool
	// Explanation provides a human-readable summary of how ResolvedType was determined.
	Explanation string
}

// IdentifyBytes inspects up to opts.MaxScanBytes of sample and reconciles content evidence
// with opts.DeclaredContentType and opts.Filename.
func IdentifyBytes(sample []byte, opts IdentifyOptions) (IdentificationResult, error) {
	reg := opts.Registry
	if reg == nil {
		reg = DefaultRegistry()
	}
	maxScan := opts.MaxScanBytes
	if maxScan <= 0 {
		maxScan = DefaultMaxScanBytes
	}
	maxZIP := opts.MaxZIPHeaderEntries
	if maxZIP <= 0 {
		maxZIP = DefaultMaxZIPHeaderEntries
	}
	prec := opts.Precedence
	if prec == "" {
		prec = PrecedenceContentFirst
	}

	window := sample
	truncated := false
	if len(window) > maxScan {
		window = window[:maxScan]
		truncated = true
	}

	var res IdentificationResult
	res.InspectedBytes = len(window)
	res.StreamTruncatedToWindow = truncated

	// 1. Parse DeclaredContentType if provided
	if strings.TrimSpace(opts.DeclaredContentType) != "" {
		declMT, err := ParseMediaType(opts.DeclaredContentType)
		if err != nil {
			return res, err
		}
		res.DeclaredType = &declMT
	}

	// 2. Lookup Filename extension if provided
	if strings.TrimSpace(opts.Filename) != "" {
		if ess, ext, ok := reg.lookupExtensionEssenceFast(opts.Filename); ok {
			extMT := parseCanonicalEssenceFast(ess)
			res.FilenameType = &extMT
			res.MatchedExtension = ext
		} else if entry, ext, ok := reg.LookupExtension(opts.Filename); ok {
			extMT := parseCanonicalEssenceFast(entry.Essence)
			res.FilenameType = &extMT
			res.MatchedExtension = ext
		}
	}

	// 3. Content signature & heuristic inspection
	detectedEssence, status, sigID := sniffBytesWindow(window, !opts.DisableZIPInspection, maxZIP)
	detMT := parseCanonicalEssenceFast(detectedEssence)
	res.DetectedType = detMT
	res.Status = status
	res.SignatureID = sigID

	// 4. Reconcile DeclaredType, FilenameType, and DetectedType
	reconcileIdentification(&res, reg, prec)

	if prec == PrecedenceStrictAgreement && res.Conflict {
		return res, newError(CodeTypeConflict, ErrTypeConflict, "IdentifyBytes", "Content-Type", res.ConflictReason)
	}
	return res, nil
}

// peekedReader replays the inspected prefix bytes before reading from the underlying io.Reader.
// It never closes the underlying reader.
type peekedReader struct {
	prefix []byte
	offset int
	rest   io.Reader
}

func (p *peekedReader) Read(dst []byte) (int, error) {
	if p.offset < len(p.prefix) {
		n := copy(dst, p.prefix[p.offset:])
		p.offset += n
		if p.offset >= len(p.prefix) {
			p.prefix = nil // release prefix buffer once drained
		}
		return n, nil
	}
	if p.rest == nil {
		return 0, io.EOF
	}
	return p.rest.Read(dst)
}

// IdentifyReader reads up to opts.MaxScanBytes from r, performs bounded content identification,
// and returns both the IdentificationResult and a non-destructive replay io.Reader that yields
// all inspected bytes followed by the remainder of r.
// Ownership of r remains with the caller; IdentifyReader never closes r.
func IdentifyReader(r io.Reader, opts IdentifyOptions) (IdentificationResult, io.Reader, error) {
	if r == nil {
		return IdentificationResult{}, nil, newError(CodeInvalidMediaType, io.ErrUnexpectedEOF, "IdentifyReader", "", "io.Reader cannot be nil")
	}
	maxScan := opts.MaxScanBytes
	if maxScan <= 0 {
		maxScan = DefaultMaxScanBytes
	}

	// Read up to maxScan+1 bytes to know whether the stream continues beyond maxScan.
	buf := make([]byte, maxScan+1)
	n, readErr := io.ReadFull(r, buf)
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		replay := &peekedReader{prefix: buf[:n], rest: r}
		return IdentificationResult{InspectedBytes: n}, replay, readErr
	}

	replay := &peekedReader{prefix: buf[:n], rest: r}
	idRes, err := IdentifyBytes(buf[:n], opts)
	return idRes, replay, err
}

func reconcileIdentification(res *IdentificationResult, reg *Registry, prec PrecedenceMode) {
	detEss := res.DetectedType.Essence()
	var conflicts []string

	// Check if DetectedType is generic text/plain while Filename or DeclaredType is a specific text/data format (e.g. text/css, text/csv, text/javascript, text/markdown)
	isGenericText := detEss == "text/plain" && res.Status == EvidenceTextHeuristic
	isGenericBinary := detEss == "application/octet-stream" && (res.Status == EvidenceBinaryUnknown || res.Status == EvidenceInsufficientData)
	isGenericZIP := detEss == "application/zip" && res.Status == EvidenceContainerGeneric

	if res.DeclaredType != nil {
		declEss := res.DeclaredType.Essence()
		if c, ok := reg.resolveAliasFast(declEss); ok {
			declEss = c
		}
		if declEss != "application/octet-stream" && declEss != detEss {
			if !(isGenericText && isCompatibleTextFormat(declEss, reg)) &&
				!(isGenericBinary && res.Status == EvidenceInsufficientData) {
				conflicts = append(conflicts, fmt.Sprintf("declared %q conflicts with content-detected %q (%s)", res.DeclaredType.Essence(), detEss, res.SignatureID))
			}
		}
	}

	if res.FilenameType != nil {
		extEss := res.FilenameType.Essence()
		if c, ok := reg.resolveAliasFast(extEss); ok {
			extEss = c
		}
		if extEss != "application/octet-stream" && extEss != detEss {
			if !(isGenericText && isCompatibleTextFormat(extEss, reg)) &&
				!(isGenericBinary && res.Status == EvidenceInsufficientData) {
				conflicts = append(conflicts, fmt.Sprintf("filename extension %q (%s) conflicts with content-detected %q (%s)", res.MatchedExtension, extEss, detEss, res.SignatureID))
			}
		}
	}

	if len(conflicts) > 0 {
		res.Conflict = true
		res.ConflictReason = strings.Join(conflicts, "; ")
	}

	// Resolve final MediaType according to PrecedenceMode and compatibility
	resolved := res.DetectedType
	explanation := "determined " + detEss + " from content (" + string(res.Status) + ", signature=" + res.SignatureID + ")"

	if isGenericText {
		if res.FilenameType != nil && isCompatibleTextFormat(res.FilenameType.Essence(), reg) && !isActiveContentEssence(res.FilenameType.Essence(), reg) {
			resolved = *res.FilenameType
			explanation = fmt.Sprintf("refined generic text/plain to %s via filename extension %s", resolved.Essence(), res.MatchedExtension)
		} else if res.DeclaredType != nil && isCompatibleTextFormat(res.DeclaredType.Essence(), reg) && !isActiveContentEssence(res.DeclaredType.Essence(), reg) {
			resolved = *res.DeclaredType
			explanation = fmt.Sprintf("refined generic text/plain to %s via compatible declared Content-Type", resolved.Essence())
		}
	} else if res.Status == EvidenceInsufficientData {
		if prec == PrecedenceDeclaredIfCompatible && res.DeclaredType != nil {
			resolved = *res.DeclaredType
			explanation = fmt.Sprintf("insufficient content bytes (%d); used declared %s", res.InspectedBytes, resolved.Essence())
		} else if res.FilenameType != nil {
			resolved = *res.FilenameType
			explanation = fmt.Sprintf("insufficient content bytes (%d); used filename extension %s (%s)", res.InspectedBytes, res.MatchedExtension, resolved.Essence())
		}
	} else if isGenericZIP && res.FilenameType != nil {
		// Never upgrade a generic PK\x03\x04 ZIP to DOCX/XLSX/EPUB solely from its extension!
		// Keep ResolvedType as application/zip and explain why.
		explanation = fmt.Sprintf("detected generic ZIP container (PK\\x03\\x04) without verified internal %s structure; keeping application/zip", res.FilenameType.Essence())
	}

	res.ResolvedType = resolved
	res.Explanation = explanation
	res.ActiveContentRisk = isActiveContentEssence(res.DetectedType.Essence(), reg) ||
		isActiveContentEssence(res.ResolvedType.Essence(), reg) ||
		(res.DeclaredType != nil && isActiveContentEssence(res.DeclaredType.Essence(), reg)) ||
		(res.FilenameType != nil && isActiveContentEssence(res.FilenameType.Essence(), reg))
}

func isCompatibleTextFormat(essence string, reg *Registry) bool {
	if strings.HasPrefix(essence, "text/") {
		return true
	}
	if entry, ok := reg.LookupMediaType(essence); ok {
		return entry.Category == CategoryText || entry.Category == CategoryData
	}
	mt, err := ParseMediaType(essence)
	return err == nil && mt.IsText()
}

func isActiveContentEssence(essence string, reg *Registry) bool {
	if active, ok := reg.isActiveContentFast(essence); ok && active {
		return true
	}
	switch essence {
	case "text/html", "application/xhtml+xml", "image/svg+xml", "text/javascript", "application/javascript", "application/x-javascript", "text/xml", "application/xml", "application/wasm", "application/java-archive", "application/x-elf", "application/x-msdownload":
		return true
	}
	return false
}

// ============================================================================
// Upload & Delivery Security Policy Evaluation
// ============================================================================

// ContentPolicy defines caller authorization rules for accepting or serving identified content.
// Detection is kept separate from policy enforcement.
type ContentPolicy struct {
	// AllowedTypes lists permitted media-type essences or "type/*" patterns.
	AllowedTypes []string
	// AllowedSuffixes lists permitted structured suffixes (e.g. "json") if Allowlist matching should accept them.
	AllowedSuffixes []string
	// AllowAliases permits registered aliases to match AllowedTypes.
	AllowAliases bool
	// RejectActiveContent blocks HTML, SVG, JS, XML, WASM, and JAR payloads unless explicitly listed in AllowedTypes.
	RejectActiveContent bool
	// RejectTypeConflict blocks content when DeclaredContentType or Filename extension contradicts DetectedType.
	RejectTypeConflict bool
	// RejectUnknown blocks application/octet-stream or insufficient data.
	RejectUnknown bool
	// ForceAttachmentForActiveContent requires Content-Disposition: attachment when serving active content types.
	ForceAttachmentForActiveContent bool
	// Registry is the registry used for policy checks (defaults to DefaultRegistry()).
	Registry *Registry
}

// DefaultUploadPolicy returns a strict upload security policy for the given allowed media types.
func DefaultUploadPolicy(allowedTypes ...string) ContentPolicy {
	return ContentPolicy{
		AllowedTypes:                    allowedTypes,
		RejectActiveContent:             true,
		RejectTypeConflict:              true,
		RejectUnknown:                   true,
		ForceAttachmentForActiveContent: true,
	}
}

// PolicyDecision records the result of evaluating an IdentificationResult against a ContentPolicy.
type PolicyDecision struct {
	Allowed                  bool
	EffectiveContentType     string
	RecommendedDisposition   string // "attachment" or "inline"
	NosniffHeader            string // "nosniff"
	Reason                   string
}

// EvaluatePolicy evaluates id against policy and returns a PolicyDecision or an error wrapping ErrPolicyRejected / ErrTypeConflict.
func EvaluatePolicy(id IdentificationResult, policy ContentPolicy) (PolicyDecision, error) {
	reg := policy.Registry
	if reg == nil {
		reg = DefaultRegistry()
	}
	dec := PolicyDecision{
		EffectiveContentType:   id.ResolvedType.Essence(),
		RecommendedDisposition: "inline",
		NosniffHeader:          "nosniff",
	}
	if id.ActiveContentRisk && policy.ForceAttachmentForActiveContent {
		dec.RecommendedDisposition = "attachment"
	}

	if policy.RejectTypeConflict && id.Conflict {
		dec.Reason = id.ConflictReason
		return dec, newError(CodeTypeConflict, fmt.Errorf("%w: %w", ErrPolicyRejected, ErrTypeConflict), "EvaluatePolicy", "Content-Type", id.ConflictReason)
	}

	if policy.RejectUnknown && (id.Status == EvidenceBinaryUnknown || id.Status == EvidenceInsufficientData || id.DetectedType.Essence() == "application/octet-stream") {
		dec.Reason = "unknown or insufficient binary content is disallowed by policy"
		return dec, newError(CodePolicyRejected, ErrPolicyRejected, "EvaluatePolicy", "Content-Type", dec.Reason)
	}

	allowOpts := AllowlistOptions{
		AllowAliases:    policy.AllowAliases,
		AllowedSuffixes: policy.AllowedSuffixes,
		Registry:        reg,
	}

	if policy.RejectActiveContent && id.ActiveContentRisk {
		// Only allow if the exact active type was explicitly allowlisted by the caller
		explicitlyAllowed := false
		for _, a := range policy.AllowedTypes {
			if strings.EqualFold(strings.TrimSpace(a), id.DetectedType.Essence()) ||
				strings.EqualFold(strings.TrimSpace(a), id.ResolvedType.Essence()) {
				explicitlyAllowed = true
				break
			}
		}
		if !explicitlyAllowed {
			dec.Reason = fmt.Sprintf("active content type %q is blocked by policy", id.DetectedType.Essence())
			return dec, newError(CodePolicyRejected, ErrPolicyRejected, "EvaluatePolicy", "Content-Type", dec.Reason)
		}
	}

	if len(policy.AllowedTypes) > 0 {
		if !id.DetectedType.MatchesAllowlist(policy.AllowedTypes, allowOpts) &&
			!id.ResolvedType.MatchesAllowlist(policy.AllowedTypes, allowOpts) {
			dec.Reason = fmt.Sprintf("media type %q (detected %q) is not in AllowedTypes", id.ResolvedType.Essence(), id.DetectedType.Essence())
			return dec, newError(CodePolicyRejected, ErrPolicyRejected, "EvaluatePolicy", "Content-Type", dec.Reason)
		}
	}

	dec.Allowed = true
	dec.Reason = "content satisfies policy"
	return dec, nil
}

// ============================================================================
// Bounded Signature & Container Sniffing Engine
// ============================================================================

func sniffBytesWindow(b []byte, inspectZIP bool, maxZIPEntries int) (essence string, status EvidenceStatus, sigID string) {
	if len(b) == 0 {
		return "application/octet-stream", EvidenceInsufficientData, "empty"
	}

	// 1. Exact binary magic-byte signatures
	if len(b) >= 8 && bytes.Equal(b[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		return "image/png", EvidenceExactSignature, "png"
	}
	if len(b) >= 3 && b[0] == 0xff && b[1] == 0xd8 && b[2] == 0xff {
		return "image/jpeg", EvidenceExactSignature, "jpeg"
	}
	if len(b) >= 6 && (bytes.Equal(b[:6], []byte("GIF87a")) || bytes.Equal(b[:6], []byte("GIF89a"))) {
		return "image/gif", EvidenceExactSignature, "gif"
	}
	if len(b) >= 12 && bytes.Equal(b[:4], []byte("RIFF")) {
		fourCC := string(b[8:12])
		switch fourCC {
		case "WEBP":
			return "image/webp", EvidenceContainerRefined, "riff:webp"
		case "WAVE":
			return "audio/wav", EvidenceContainerRefined, "riff:wav"
		case "AVI ":
			return "video/x-msvideo", EvidenceContainerRefined, "riff:avi"
		}
	}
	if len(b) >= 12 && bytes.Equal(b[4:8], []byte("ftyp")) {
		brand := string(b[8:12])
		switch brand {
		case "avif", "avis":
			return "image/avif", EvidenceContainerRefined, "bmff:avif"
		case "heic", "heix", "heim", "heis":
			return "image/heic", EvidenceContainerRefined, "bmff:heic"
		case "mif1", "msf1":
			return "image/heif", EvidenceContainerRefined, "bmff:heif"
		case "M4A ", "M4B ":
			return "audio/mp4", EvidenceContainerRefined, "bmff:m4a"
		case "qt  ":
			return "video/quicktime", EvidenceContainerRefined, "bmff:mov"
		default:
			return "video/mp4", EvidenceContainerRefined, "bmff:mp4"
		}
	}
	if len(b) >= 5 && bytes.Equal(b[:5], []byte("%PDF-")) {
		return "application/pdf", EvidenceExactSignature, "pdf"
	}
	if len(b) >= 8 && bytes.Equal(b[:8], []byte{0x00, 'a', 's', 'm', 0x01, 0x00, 0x00, 0x00}) {
		return "application/wasm", EvidenceExactSignature, "wasm"
	}
	if len(b) >= 4 && bytes.Equal(b[:4], []byte{0x7f, 'E', 'L', 'F'}) {
		return "application/x-elf", EvidenceExactSignature, "elf"
	}
	if len(b) >= 2 && b[0] == 'M' && b[1] == 'Z' {
		return "application/x-msdownload", EvidenceExactSignature, "pe:mz"
	}
	if len(b) >= 4 && bytes.Equal(b[:4], []byte{'P', 'K', 0x03, 0x04}) {
		if inspectZIP {
			if zipType, zipSig, ok := inspectZIPContainerHeaders(b, maxZIPEntries); ok {
				return zipType, EvidenceContainerRefined, zipSig
			}
		}
		return "application/zip", EvidenceContainerGeneric, "zip:generic"
	}
	if len(b) >= 3 && b[0] == 0x1f && b[1] == 0x8b && b[2] == 0x08 {
		return "application/gzip", EvidenceExactSignature, "gzip"
	}
	if len(b) >= 3 && bytes.Equal(b[:3], []byte("BZh")) {
		return "application/x-bzip2", EvidenceExactSignature, "bzip2"
	}
	if len(b) >= 6 && bytes.Equal(b[:6], []byte{0xfd, '7', 'z', 'X', 'Z', 0x00}) {
		return "application/x-xz", EvidenceExactSignature, "xz"
	}
	if len(b) >= 4 && bytes.Equal(b[:4], []byte{0x28, 0xb5, 0x2f, 0xfd}) {
		return "application/zstd", EvidenceExactSignature, "zstd"
	}
	if len(b) >= 6 && bytes.Equal(b[:6], []byte{'7', 'z', 0xbc, 0xaf, 0x27, 0x1c}) {
		return "application/x-7z-compressed", EvidenceExactSignature, "7z"
	}
	if len(b) >= 6 && bytes.Equal(b[:6], []byte{'R', 'a', 'r', '!', 0x1a, 0x07}) {
		return "application/vnd.rar", EvidenceExactSignature, "rar"
	}
	if len(b) >= 262 && bytes.Equal(b[257:262], []byte("ustar")) {
		return "application/x-tar", EvidenceExactSignature, "tar:ustar"
	}
	if len(b) >= 4 && bytes.Equal(b[:4], []byte("OggS")) {
		return "audio/ogg", EvidenceExactSignature, "ogg"
	}
	if len(b) >= 4 && bytes.Equal(b[:4], []byte("fLaC")) {
		return "audio/flac", EvidenceExactSignature, "flac"
	}
	if len(b) >= 3 && bytes.Equal(b[:3], []byte("ID3")) {
		return "audio/mpeg", EvidenceExactSignature, "mp3:id3"
	}
	if len(b) >= 2 && b[0] == 0xff && (b[1]&0xe0 == 0xe0) && (b[1]&0x18 != 0x08) && (b[1]&0x06 != 0x00) {
		return "audio/mpeg", EvidenceExactSignature, "mp3:frame"
	}
	if len(b) >= 4 && bytes.Equal(b[:4], []byte{0x1a, 0x45, 0xdf, 0xa3}) {
		lowerWindow := strings.ToLower(string(b[:minInt(len(b), 128)]))
		if strings.Contains(lowerWindow, "webm") {
			return "video/webm", EvidenceContainerRefined, "ebml:webm"
		}
		return "video/x-matroska", EvidenceContainerRefined, "ebml:matroska"
	}
	if len(b) >= 4 && bytes.Equal(b[:4], []byte("wOFF")) {
		return "font/woff", EvidenceExactSignature, "woff"
	}
	if len(b) >= 4 && bytes.Equal(b[:4], []byte("wOF2")) {
		return "font/woff2", EvidenceExactSignature, "woff2"
	}
	if len(b) >= 4 && bytes.Equal(b[:4], []byte{0x00, 0x01, 0x00, 0x00}) {
		return "font/ttf", EvidenceExactSignature, "ttf"
	}
	if len(b) >= 4 && bytes.Equal(b[:4], []byte("OTTO")) {
		return "font/otf", EvidenceExactSignature, "otf"
	}
	if len(b) >= 4 && (bytes.Equal(b[:4], []byte{'I', 'I', 0x2a, 0x00}) || bytes.Equal(b[:4], []byte{'M', 'M', 0x00, 0x2a})) {
		return "image/tiff", EvidenceExactSignature, "tiff"
	}
	if len(b) >= 4 && bytes.Equal(b[:4], []byte{0x00, 0x00, 0x01, 0x00}) {
		return "image/vnd.microsoft.icon", EvidenceExactSignature, "ico"
	}
	if len(b) >= 2 && b[0] == 'B' && b[1] == 'M' && len(b) >= 14 {
		return "image/bmp", EvidenceExactSignature, "bmp"
	}
	if len(b) >= 16 && bytes.Equal(b[:16], []byte("SQLite format 3\x00")) {
		return "application/vnd.sqlite3", EvidenceExactSignature, "sqlite3"
	}

	// 2. Check UTF-8 / UTF-16 BOM and text heuristics
	textSlice := b
	if len(textSlice) >= 3 && textSlice[0] == 0xef && textSlice[1] == 0xbb && textSlice[2] == 0xbf {
		textSlice = textSlice[3:]
	}
	if isLikelyUTF8Text(textSlice) {
		trimmed := bytes.TrimLeft(textSlice, " \t\r\n")
		lowerPrefix := strings.ToLower(string(trimmed[:minInt(len(trimmed), 512)]))

		if strings.HasPrefix(lowerPrefix, "<!doctype html") ||
			strings.HasPrefix(lowerPrefix, "<html") ||
			strings.HasPrefix(lowerPrefix, "<head") ||
			strings.HasPrefix(lowerPrefix, "<body") ||
			strings.HasPrefix(lowerPrefix, "<script") ||
			strings.HasPrefix(lowerPrefix, "<iframe") ||
			strings.HasPrefix(lowerPrefix, "<!--") && strings.Contains(lowerPrefix, "<html") {
			return "text/html", EvidenceTextHeuristic, "text:html"
		}
		if strings.HasPrefix(lowerPrefix, "<svg") || (strings.HasPrefix(lowerPrefix, "<?xml") && strings.Contains(lowerPrefix, "<svg")) {
			return "image/svg+xml", EvidenceTextHeuristic, "text:svg"
		}
		if strings.HasPrefix(lowerPrefix, "<?xml") {
			if strings.Contains(lowerPrefix, "<html") || strings.Contains(lowerPrefix, "xhtml") {
				return "application/xhtml+xml", EvidenceTextHeuristic, "text:xhtml"
			}
			return "application/xml", EvidenceTextHeuristic, "text:xml"
		}
		if strings.HasPrefix(lowerPrefix, "webvtt") {
			return "text/vtt", EvidenceTextHeuristic, "text:vtt"
		}
		if strings.HasPrefix(lowerPrefix, "begin:vcalendar") {
			return "text/calendar", EvidenceTextHeuristic, "text:icalendar"
		}
		if strings.HasPrefix(lowerPrefix, "begin:vcard") {
			return "text/vcard", EvidenceTextHeuristic, "text:vcard"
		}
		if looksLikeJSONPrefix(trimmed) {
			return "application/json", EvidenceTextHeuristic, "text:json"
		}
		return "text/plain", EvidenceTextHeuristic, "text:plain"
	}

	return "application/octet-stream", EvidenceBinaryUnknown, "binary:unknown"
}

// inspectZIPContainerHeaders walks uncompressed ZIP local file headers (PK\x03\x04) within the
// bounded sample window without decompressing any payload bytes.
func inspectZIPContainerHeaders(b []byte, maxEntries int) (string, string, bool) {
	offset := 0
	hasContentTypesXML := false
	hasWordPrefix := false
	hasXLPrefix := false
	hasPPTPrefix := false
	hasManifestMF := false

	for entryIdx := 0; entryIdx < maxEntries && offset+30 <= len(b); entryIdx++ {
		if !bytes.Equal(b[offset:offset+4], []byte{'P', 'K', 0x03, 0x04}) {
			break
		}
		flags := binary.LittleEndian.Uint16(b[offset+6 : offset+8])
		method := binary.LittleEndian.Uint16(b[offset+8 : offset+10])
		compSize := int(binary.LittleEndian.Uint32(b[offset+18 : offset+22]))
		nameLen := int(binary.LittleEndian.Uint16(b[offset+26 : offset+28]))
		extraLen := int(binary.LittleEndian.Uint16(b[offset+28 : offset+30]))

		nameStart := offset + 30
		nameEnd := nameStart + nameLen
		if nameEnd > len(b) || nameLen <= 0 || nameLen > 512 {
			break
		}
		entryName := string(b[nameStart:nameEnd])
		dataStart := nameEnd + extraLen

		// Check OCF / OpenDocument uncompressed "mimetype" first entry
		if entryIdx == 0 && entryName == "mimetype" && method == 0 && dataStart < len(b) {
			end := dataStart + compSize
			if compSize == 0 && (flags&0x08 != 0) {
				// Streaming ZIP writer with trailing data descriptor: scan up to next PK marker or 64 bytes.
				end = minInt(len(b), dataStart+64)
				if pkRel := bytes.Index(b[dataStart:end], []byte("PK")); pkRel >= 0 {
					end = dataStart + pkRel
				}
			}
			if end > dataStart && end <= len(b) && (end-dataStart) <= 128 {
				mimeVal := strings.TrimSpace(string(b[dataStart:end]))
				switch mimeVal {
				case "application/epub+zip":
					return "application/epub+zip", "zip:epub", true
				case "application/vnd.oasis.opendocument.text":
					return "application/vnd.oasis.opendocument.text", "zip:odt", true
				case "application/vnd.oasis.opendocument.spreadsheet":
					return "application/vnd.oasis.opendocument.spreadsheet", "zip:ods", true
				case "application/vnd.oasis.opendocument.presentation":
					return "application/vnd.oasis.opendocument.presentation", "zip:odp", true
				}
			}
		}

		if entryName == "[Content_Types].xml" {
			hasContentTypesXML = true
		} else if strings.HasPrefix(entryName, "word/") {
			hasWordPrefix = true
		} else if strings.HasPrefix(entryName, "xl/") {
			hasXLPrefix = true
		} else if strings.HasPrefix(entryName, "ppt/") {
			hasPPTPrefix = true
		} else if entryName == "META-INF/MANIFEST.MF" {
			hasManifestMF = true
		}

		if hasContentTypesXML {
			if hasWordPrefix {
				return "application/vnd.openxmlformats-officedocument.wordprocessingml.document", "zip:docx", true
			}
			if hasXLPrefix {
				return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", "zip:xlsx", true
			}
			if hasPPTPrefix {
				return "application/vnd.openxmlformats-officedocument.presentationml.presentation", "zip:pptx", true
			}
		}
		if hasManifestMF {
			return "application/java-archive", "zip:jar", true
		}

		// If bit 3 (data descriptor) is set and compSize == 0, we cannot jump by compSize;
		// scan forward within the window for the next PK\x03\x04 signature.
		if (flags&0x08 != 0 && compSize == 0) || dataStart+compSize <= offset {
			nextRel := bytes.Index(b[dataStart:], []byte{'P', 'K', 0x03, 0x04})
			if nextRel < 0 {
				break
			}
			offset = dataStart + nextRel
		} else {
			offset = dataStart + compSize
		}
	}

	if hasContentTypesXML {
		if hasWordPrefix {
			return "application/vnd.openxmlformats-officedocument.wordprocessingml.document", "zip:docx", true
		}
		if hasXLPrefix {
			return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", "zip:xlsx", true
		}
		if hasPPTPrefix {
			return "application/vnd.openxmlformats-officedocument.presentationml.presentation", "zip:pptx", true
		}
	}
	if hasManifestMF {
		return "application/java-archive", "zip:jar", true
	}
	return "", "", false
}

func isLikelyUTF8Text(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	check := b
	// Avoid failing on a multi-byte UTF-8 rune split right at the end of the scan window
	for trim := 0; trim < 3 && len(check) > 0; trim++ {
		if utf8.Valid(check) {
			break
		}
		check = check[:len(check)-1]
	}
	if !utf8.Valid(check) {
		return false
	}
	for _, c := range check {
		if c == 0 {
			return false
		}
		if c < 0x20 && c != '\t' && c != '\n' && c != '\r' && c != '\f' {
			return false
		}
	}
	return true
}

func looksLikeJSONPrefix(trimmed []byte) bool {
	if len(trimmed) < 2 {
		return false
	}
	if trimmed[0] == '{' {
		rest := bytes.TrimLeft(trimmed[1:], " \t\r\n")
		return len(rest) > 0 && (rest[0] == '"' || rest[0] == '}')
	}
	if trimmed[0] == '[' {
		rest := bytes.TrimLeft(trimmed[1:], " \t\r\n")
		if len(rest) == 0 {
			return false
		}
		switch rest[0] {
		case ']', '{', '[', '"', 't', 'f', 'n', '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
			return true
		}
	}
	return false
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
