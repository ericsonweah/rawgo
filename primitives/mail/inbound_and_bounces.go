package mail

import (
	"bytes"
	"crypto"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"time"
)

// ParseOptions configures safety limits when parsing untrusted inbound RFC 5322 / MIME messages.
type ParseOptions struct {
	MaxMessageBytes int64
	MaxAttachments  int
	MaxMIMEDepth    int
}

// ParsedMessage represents a decoded inbound RFC 5322 / MIME email message.
type ParsedMessage struct {
	From            *mail.Address       `json:"from,omitempty"`
	To              []*mail.Address     `json:"to,omitempty"`
	Cc              []*mail.Address     `json:"cc,omitempty"`
	ReplyTo         []*mail.Address     `json:"reply_to,omitempty"`
	Subject         string              `json:"subject"`
	MessageID       string              `json:"message_id"`
	InReplyTo       string              `json:"in_reply_to,omitempty"`
	References      []string            `json:"references,omitempty"`
	Date            time.Time           `json:"date"`
	TextBody        string              `json:"text_body"`
	HTMLBody        string              `json:"html_body"`
	Attachments     []Attachment        `json:"attachments,omitempty"`
	InlineResources []InlineResource    `json:"inline_resources,omitempty"`
	Headers         map[string][]string `json:"headers"`
	DeliveryReports []string            `json:"delivery_reports,omitempty"`
	FeedbackReports []string            `json:"feedback_reports,omitempty"`
}

// ParseMessage parses an inbound RFC 5322 / MIME email stream while enforcing resource limits
// against hostile inputs, oversized parts, deeply nested multipart bombs, and unsafe filenames.
func ParseMessage(r io.Reader, opts ParseOptions) (*ParsedMessage, error) {
	if opts.MaxMessageBytes <= 0 {
		opts.MaxMessageBytes = 25 << 20 // 25 MiB default
	}
	if opts.MaxAttachments <= 0 {
		opts.MaxAttachments = 50
	}
	if opts.MaxMIMEDepth <= 0 {
		opts.MaxMIMEDepth = 8
	}

	raw, err := io.ReadAll(io.LimitReader(r, opts.MaxMessageBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > opts.MaxMessageBytes {
		return nil, ErrMessageTooLarge
	}

	stdMsg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidMessage, err)
	}

	wordDec := new(mime.WordDecoder)
	decodeHdr := func(val string) string {
		if dec, derr := wordDec.DecodeHeader(val); derr == nil {
			return dec
		}
		return val
	}

	parsed := &ParsedMessage{
		Subject:   decodeHdr(stdMsg.Header.Get("Subject")),
		MessageID: strings.TrimSpace(stdMsg.Header.Get("Message-ID")),
		InReplyTo: strings.TrimSpace(stdMsg.Header.Get("In-Reply-To")),
		Headers:   make(map[string][]string, len(stdMsg.Header)),
	}
	for k, vals := range stdMsg.Header {
		parsed.Headers[k] = append([]string(nil), vals...)
	}
	if refs := strings.TrimSpace(stdMsg.Header.Get("References")); refs != "" {
		parsed.References = strings.Fields(refs)
	}
	if dt, derr := stdMsg.Header.Date(); derr == nil {
		parsed.Date = dt.UTC()
	}
	if fromRaw := stdMsg.Header.Get("From"); fromRaw != "" {
		if addr, aerr := mail.ParseAddress(decodeHdr(fromRaw)); aerr == nil {
			parsed.From = addr
		}
	}
	if toRaw := stdMsg.Header.Get("To"); toRaw != "" {
		if list, lerr := mail.ParseAddressList(decodeHdr(toRaw)); lerr == nil {
			parsed.To = list
		}
	}
	if ccRaw := stdMsg.Header.Get("Cc"); ccRaw != "" {
		if list, lerr := mail.ParseAddressList(decodeHdr(ccRaw)); lerr == nil {
			parsed.Cc = list
		}
	}
	if rtRaw := stdMsg.Header.Get("Reply-To"); rtRaw != "" {
		if list, lerr := mail.ParseAddressList(decodeHdr(rtRaw)); lerr == nil {
			parsed.ReplyTo = list
		}
	}

	ctHdr := stdMsg.Header.Get("Content-Type")
	cteHdr := stdMsg.Header.Get("Content-Transfer-Encoding")
	cdHdr := stdMsg.Header.Get("Content-Disposition")
	cidHdr := stdMsg.Header.Get("Content-ID")

	if err := walkMIMEPart(parsed, ctHdr, cteHdr, cdHdr, cidHdr, stdMsg.Body, opts, 1); err != nil {
		return nil, err
	}
	return parsed, nil
}

func walkMIMEPart(dst *ParsedMessage, ctHdr, cteHdr, cdHdr, cidHdr string, body io.Reader, opts ParseOptions, depth int) error {
	if depth > opts.MaxMIMEDepth {
		return fmt.Errorf("%w: MIME nesting depth exceeds %d", ErrInvalidMessage, opts.MaxMIMEDepth)
	}
	mediaType := "text/plain"
	var params map[string]string
	if strings.TrimSpace(ctHdr) != "" {
		mt, p, err := mime.ParseMediaType(ctHdr)
		if err == nil {
			mediaType = strings.ToLower(mt)
			params = p
		}
	}

	if strings.HasPrefix(mediaType, "multipart/") {
		boundary := params["boundary"]
		if boundary == "" {
			return fmt.Errorf("%w: multipart missing boundary", ErrInvalidMessage)
		}
		mr := multipart.NewReader(body, boundary)
		for {
			part, err := mr.NextPart()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return fmt.Errorf("%w: read multipart: %v", ErrInvalidMessage, err)
			}
			pCT := part.Header.Get("Content-Type")
			pCTE := part.Header.Get("Content-Transfer-Encoding")
			pCD := part.Header.Get("Content-Disposition")
			pCID := part.Header.Get("Content-ID")
			walkErr := walkMIMEPart(dst, pCT, pCTE, pCD, pCID, part, opts, depth+1)
			_ = part.Close()
			if walkErr != nil {
				return walkErr
			}
		}
		return nil
	}

	decodedReader := decodeTransferEncoding(body, cteHdr)
	partBytes, err := io.ReadAll(io.LimitReader(decodedReader, opts.MaxMessageBytes+1))
	if err != nil {
		return err
	}
	if int64(len(partBytes)) > opts.MaxMessageBytes {
		return ErrMessageTooLarge
	}

	if mediaType == "message/delivery-status" {
		dst.DeliveryReports = append(dst.DeliveryReports, string(partBytes))
		return nil
	}
	if mediaType == "message/feedback-report" {
		dst.FeedbackReports = append(dst.FeedbackReports, string(partBytes))
		return nil
	}
	if mediaType == "message/rfc822" || mediaType == "text/rfc822-headers" {
		hdrBlock, _ := splitRawHeadersAndBody(partBytes)
		for _, p := range parseRawHeaderLines(hdrBlock) {
			if strings.EqualFold(p.name, "Message-ID") && dst.InReplyTo == "" {
				dst.InReplyTo = p.value
				break
			}
		}
		return nil
	}

	dispType := ""
	var dispParams map[string]string
	if strings.TrimSpace(cdHdr) != "" {
		if dt, dp, derr := mime.ParseMediaType(cdHdr); derr == nil {
			dispType = strings.ToLower(dt)
			dispParams = dp
		}
	}

	filename := ""
	if dispParams != nil && dispParams["filename"] != "" {
		filename = dispParams["filename"]
	} else if params != nil && params["name"] != "" {
		filename = params["name"]
	}

	cleanCID := strings.Trim(strings.TrimSpace(cidHdr), "<>")
	if dispType == "attachment" || (filename != "" && dispType != "inline" && cleanCID == "") {
		if len(dst.Attachments) >= opts.MaxAttachments {
			return fmt.Errorf("%w: attachment count exceeds %d", ErrInvalidMessage, opts.MaxAttachments)
		}
		safeName, serr := sanitizeAttachmentName(filename)
		if serr != nil {
			safeName = "attachment.bin"
		}
		dst.Attachments = append(dst.Attachments, Attachment{
			Filename:    safeName,
			ContentType: mediaType,
			Data:        partBytes,
		})
		return nil
	}

	if cleanCID != "" || (dispType == "inline" && filename != "") {
		if len(dst.InlineResources)+len(dst.Attachments) >= opts.MaxAttachments {
			return fmt.Errorf("%w: attachment count exceeds %d", ErrInvalidMessage, opts.MaxAttachments)
		}
		safeName, serr := sanitizeAttachmentName(filename)
		if serr != nil {
			safeName = "inline.bin"
		}
		dst.InlineResources = append(dst.InlineResources, InlineResource{
			ContentID:   cleanCID,
			Filename:    safeName,
			ContentType: mediaType,
			Data:        partBytes,
		})
		return nil
	}

	switch mediaType {
	case "text/html":
		if dst.HTMLBody == "" {
			dst.HTMLBody = string(partBytes)
		}
	default:
		if dst.TextBody == "" {
			dst.TextBody = string(partBytes)
		}
	}
	return nil
}

func decodeTransferEncoding(r io.Reader, cte string) io.Reader {
	switch strings.ToLower(strings.TrimSpace(cte)) {
	case "quoted-printable":
		return quotedprintable.NewReader(r)
	case "base64":
		return base64.NewDecoder(base64.StdEncoding, &whitespaceStrippingReader{r: r})
	default:
		return r
	}
}

type whitespaceStrippingReader struct {
	r io.Reader
}

func (w *whitespaceStrippingReader) Read(p []byte) (int, error) {
	n, err := w.r.Read(p)
	outIdx := 0
	for i := 0; i < n; i++ {
		c := p[i]
		if c != '\r' && c != '\n' && c != ' ' && c != '\t' {
			p[outIdx] = c
			outIdx++
		}
	}
	return outIdx, err
}

// ============================================================================
// RFC 6376 DKIM Signature Verification
// ============================================================================

// DKIMKeyLookupFunc resolves the public key for a given DKIM domain (`d=`) and selector (`s=`).
type DKIMKeyLookupFunc func(domain, selector string) (crypto.PublicKey, error)

// DKIMVerificationResult summarizes the outcome of VerifyDKIM.
type DKIMVerificationResult struct {
	Verified  bool     `json:"verified"`
	Domain    string   `json:"domain"`
	Selector  string   `json:"selector"`
	Algorithm string   `json:"algorithm"`
	Headers   []string `json:"headers"`
}

// VerifyDKIM verifies the `DKIM-Signature` header on rawMessage against lookupKey.
func VerifyDKIM(rawMessage []byte, lookupKey DKIMKeyLookupFunc) (*DKIMVerificationResult, error) {
	if lookupKey == nil {
		return nil, errors.New("mail: VerifyDKIM requires lookupKey callback")
	}
	hdrBlock, bodyBlock := splitRawHeadersAndBody(rawMessage)
	pairs := parseRawHeaderLines(hdrBlock)

	var dkimVal string
	for _, p := range pairs {
		if strings.EqualFold(p.name, "DKIM-Signature") {
			dkimVal = p.value
			break
		}
	}
	if dkimVal == "" {
		return nil, fmt.Errorf("%w: missing DKIM-Signature header", ErrDKIMVerificationFailed)
	}

	tags := parseDKIMTags(dkimVal)
	if tags["v"] != "1" {
		return nil, fmt.Errorf("%w: unsupported DKIM version %q", ErrDKIMVerificationFailed, tags["v"])
	}
	alg := tags["a"]
	domain := tags["d"]
	selector := tags["s"]
	bhExpected := strings.ReplaceAll(tags["bh"], " ", "")
	bSigB64 := strings.ReplaceAll(tags["b"], " ", "")
	hListRaw := tags["h"]
	if alg == "" || domain == "" || selector == "" || bhExpected == "" || bSigB64 == "" || hListRaw == "" {
		return nil, fmt.Errorf("%w: incomplete DKIM-Signature tags", ErrDKIMVerificationFailed)
	}

	canonBody := dkimRelaxedBody(bodyBlock)
	bodySum := sha256.Sum256(canonBody)
	bhActual := base64.StdEncoding.EncodeToString(bodySum[:])
	if bhActual != bhExpected {
		return nil, fmt.Errorf("%w: body hash mismatch", ErrDKIMVerificationFailed)
	}

	pubKey, err := lookupKey(domain, selector)
	if err != nil {
		return nil, fmt.Errorf("%w: key lookup failed: %v", ErrDKIMVerificationFailed, err)
	}

	signedNames := strings.Split(hListRaw, ":")
	var canonHeaderBuf bytes.Buffer
	for _, name := range signedNames {
		lowerWant := strings.ToLower(strings.TrimSpace(name))
		for _, p := range pairs {
			if strings.ToLower(p.name) == lowerWant {
				canonHeaderBuf.WriteString(dkimRelaxedHeaderLine(p.name, p.value))
				canonHeaderBuf.WriteString("\r\n")
				break
			}
		}
	}

	// Strip value of b=... from dkimVal for signature verification
	bIdx := strings.LastIndex(dkimVal, "b=")
	if bIdx < 0 {
		return nil, ErrDKIMVerificationFailed
	}
	dkimWithoutB := dkimVal[:bIdx+2]
	canonHeaderBuf.WriteString(dkimRelaxedHeaderLine("DKIM-Signature", dkimWithoutB))

	sigBytes, err := base64.StdEncoding.DecodeString(bSigB64)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid base64 signature: %v", ErrDKIMVerificationFailed, err)
	}

	digest := sha256.Sum256(canonHeaderBuf.Bytes())
	switch alg {
	case "ed25519-sha256":
		edPub, ok := pubKey.(ed25519.PublicKey)
		if !ok {
			return nil, fmt.Errorf("%w: expected ed25519.PublicKey", ErrDKIMVerificationFailed)
		}
		if !ed25519.Verify(edPub, digest[:], sigBytes) {
			return nil, fmt.Errorf("%w: ed25519 signature invalid", ErrDKIMVerificationFailed)
		}
	case "rsa-sha256":
		rsaPub, ok := pubKey.(*rsa.PublicKey)
		if !ok {
			return nil, fmt.Errorf("%w: expected *rsa.PublicKey", ErrDKIMVerificationFailed)
		}
		if err := rsa.VerifyPKCS1v15(rsaPub, crypto.SHA256, digest[:], sigBytes); err != nil {
			return nil, fmt.Errorf("%w: rsa signature invalid: %v", ErrDKIMVerificationFailed, err)
		}
	default:
		return nil, fmt.Errorf("%w: unsupported algorithm %q", ErrDKIMVerificationFailed, alg)
	}

	return &DKIMVerificationResult{
		Verified:  true,
		Domain:    domain,
		Selector:  selector,
		Algorithm: alg,
		Headers:   signedNames,
	}, nil
}

func parseDKIMTags(val string) map[string]string {
	out := make(map[string]string)
	parts := strings.Split(val, ";")
	for _, p := range parts {
		eq := strings.IndexByte(p, '=')
		if eq <= 0 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(p[:eq]))
		v := strings.TrimSpace(p[eq+1:])
		out[k] = v
	}
	return out
}

// ============================================================================
// RFC 3464 Delivery Status Notification (DSN) & ARF Bounce Analyzer
// ============================================================================

// BounceKind categorizes an inbound bounce or complaint report.
type BounceKind string

const (
	BounceHard      BounceKind = "hard_bounce"
	BounceSoft      BounceKind = "soft_bounce"
	BounceComplaint BounceKind = "complaint"
)

// BounceReport contains structured fields extracted from an RFC 3464 DSN or ARF complaint.
type BounceReport struct {
	Kind              BounceKind `json:"kind"`
	FinalRecipient    string     `json:"final_recipient"`
	Action            string     `json:"action"`
	Status            string     `json:"status"`
	DiagnosticCode    string     `json:"diagnostic_code,omitempty"`
	ReportingMTA      string     `json:"reporting_mta,omitempty"`
	OriginalMessageID string     `json:"original_message_id,omitempty"`
	FeedbackType      string     `json:"feedback_type,omitempty"`
}

// ParseBounce inspects a ParsedMessage for RFC 3464 (`message/delivery-status`), ARF
// (`message/feedback-report`), or standard MTA bounce patterns and returns a BounceReport if detected.
func ParseBounce(msg *ParsedMessage) (*BounceReport, bool) {
	if msg == nil {
		return nil, false
	}

	// 1. Check ARF Feedback Reports (`message/feedback-report`)
	if len(msg.FeedbackReports) > 0 {
		fields := parseHeaderKeyValues(msg.FeedbackReports[0])
		fbType := strings.ToLower(fields["feedback-type"])
		if fbType == "" {
			fbType = "abuse"
		}
		rcpt := cleanDSNRecipient(fields["original-rcpt-to"])
		if rcpt == "" && msg.From != nil {
			rcpt = msg.From.Address
		}
		origID := firstNonEmptyString(
			fields["original-message-id"],
			fields["original-envelope-id"],
			msg.InReplyTo,
			fields["original-mail-from"],
		)
		return &BounceReport{
			Kind:              BounceComplaint,
			FinalRecipient:    rcpt,
			Action:            "complaint",
			Status:            "5.7.1",
			FeedbackType:      fbType,
			OriginalMessageID: origID,
		}, true
	}

	// 2. Check RFC 3464 Delivery Status Notifications (`message/delivery-status`)
	if len(msg.DeliveryReports) > 0 {
		fields := parseHeaderKeyValues(msg.DeliveryReports[0])
		action := strings.ToLower(fields["action"])
		status := fields["status"]
		finalRcpt := cleanDSNRecipient(fields["final-recipient"])
		if finalRcpt == "" {
			finalRcpt = cleanDSNRecipient(fields["original-recipient"])
		}
		kind := BounceSoft
		if strings.HasPrefix(status, "5.") || action == "failed" && !strings.HasPrefix(status, "4.") {
			kind = BounceHard
		}
		origID := firstNonEmptyString(
			fields["original-message-id"],
			fields["original-envelope-id"],
			msg.InReplyTo,
		)
		return &BounceReport{
			Kind:              kind,
			FinalRecipient:    finalRcpt,
			Action:            action,
			Status:            status,
			DiagnosticCode:    fields["diagnostic-code"],
			ReportingMTA:      fields["reporting-mta"],
			OriginalMessageID: origID,
		}, true
	}

	// 3. Heuristic fallback for standard MTA bounce notices from mailer-daemon / postmaster
	if msg.From != nil {
		lowerFrom := strings.ToLower(msg.From.Address)
		lowerSubj := strings.ToLower(msg.Subject)
		if strings.HasPrefix(lowerFrom, "mailer-daemon@") || strings.HasPrefix(lowerFrom, "postmaster@") ||
			strings.Contains(lowerSubj, "undelivered mail") || strings.Contains(lowerSubj, "delivery status notification") {
			enh := extractEnhancedCode(msg.TextBody)
			kind := BounceHard
			if strings.HasPrefix(enh, "4.") {
				kind = BounceSoft
			}
			if enh == "" {
				enh = "5.0.0"
			}
			return &BounceReport{
				Kind:              kind,
				Action:            "failed",
				Status:            enh,
				DiagnosticCode:    strings.TrimSpace(msg.Subject),
				OriginalMessageID: msg.InReplyTo,
			}, true
		}
	}

	return nil, false
}

func parseHeaderKeyValues(raw string) map[string]string {
	out := make(map[string]string)
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	for _, l := range lines {
		colon := strings.IndexByte(l, ':')
		if colon <= 0 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(l[:colon]))
		v := strings.TrimSpace(l[colon+1:])
		if k != "" && v != "" {
			out[k] = v
		}
	}
	return out
}

func cleanDSNRecipient(val string) string {
	// e.g. "rfc822; bounced@example.org"
	if semi := strings.IndexByte(val, ';'); semi >= 0 {
		val = val[semi+1:]
	}
	return extractAngleAddr(val)
}

func firstNonEmptyString(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}
