package mail

import (
	"bufio"
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"io"
	"math/big"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	// ErrHeaderInjection indicates a header, subject, or address contained CR, LF, or NUL characters.
	ErrHeaderInjection = errors.New("mail: disallowed CR/LF/NUL characters in header")
	// ErrInvalidMessage indicates missing sender, recipient, or body content, or an invalid structure.
	ErrInvalidMessage = errors.New("mail: invalid message structure")
	// ErrSMTPDeliveryFailed indicates the SMTP server rejected or failed message delivery.
	ErrSMTPDeliveryFailed = errors.New("mail: SMTP delivery failed")
	// ErrMessageTooLarge indicates a message or attachment exceeded configured byte limits.
	ErrMessageTooLarge = errors.New("mail: message or attachment exceeds size limit")
	// ErrTLSRequired indicates STARTTLS was required by policy but not offered by the server.
	ErrTLSRequired = errors.New("mail: STARTTLS required by policy but not supported by server")
	// ErrInsecureAuth indicates plaintext SMTP authentication was attempted over an unencrypted non-loopback connection.
	ErrInsecureAuth = errors.New("mail: refusing plaintext authentication over unencrypted connection")
	// ErrQueueFull indicates the background mail queue has reached its maximum pending capacity.
	ErrQueueFull = errors.New("mail: background queue capacity exceeded")
	// ErrDuplicateMessage indicates an identical IdempotencyKey was already accepted or queued.
	ErrDuplicateMessage = errors.New("mail: duplicate idempotency key")
	// ErrDKIMVerificationFailed indicates a DKIM signature failed cryptographic or body-hash verification.
	ErrDKIMVerificationFailed = errors.New("mail: DKIM signature verification failed")
)

// Priority represents the relative urgency of an email message.
type Priority string

const (
	PriorityHigh   Priority = "high"
	PriorityNormal Priority = "normal"
	PriorityLow    Priority = "low"
)

// DeliveryStatus uses precise terminology to distinguish queued work, active transmission,
// relay acceptance, partial acceptance, ambiguous post-DATA outcomes, and permanent failure.
type DeliveryStatus string

const (
	// StatusQueued indicates the message is durably stored in the local queue awaiting a worker.
	StatusQueued DeliveryStatus = "queued"
	// StatusScheduled indicates the message is waiting until its scheduled SendAt timestamp.
	StatusScheduled DeliveryStatus = "scheduled"
	// StatusAttempting indicates a worker is actively transmitting the message to the relay.
	StatusAttempting DeliveryStatus = "attempting"
	// StatusRelayAccepted proves the upstream SMTP relay or transport returned 250 OK after DATA
	// for all envelope recipients (note: relay acceptance does not prove final inbox placement).
	StatusRelayAccepted DeliveryStatus = "relay_accepted"
	// StatusPartiallyAccepted indicates the relay accepted at least one recipient and accepted DATA,
	// while rejecting or deferring one or more other recipients.
	StatusPartiallyAccepted DeliveryStatus = "partially_accepted"
	// StatusRejected indicates the SMTP server or transport rejected the message before or at DATA.
	StatusRejected DeliveryStatus = "rejected"
	// StatusDeferredRetry indicates a transient 4xx or network failure occurred; the message is scheduled for backoff retry.
	StatusDeferredRetry DeliveryStatus = "deferred_retry"
	// StatusFailedPermanent indicates a permanent 5xx rejection or exhausted retries; no further retries will occur.
	StatusFailedPermanent DeliveryStatus = "failed_permanent"
	// StatusAmbiguousPostData indicates the connection dropped after sending end-of-DATA (.\r\n)
	// before receiving the server's final 250/4xx/5xx reply. Retrying automatically risks duplicate delivery.
	StatusAmbiguousPostData DeliveryStatus = "ambiguous_post_data"
	// StatusCancelled indicates the queued message was explicitly cancelled before transmission.
	StatusCancelled DeliveryStatus = "cancelled"
	// StatusBounced indicates an asynchronous RFC 3464 DSN or MTA bounce was reconciled after relay acceptance.
	StatusBounced DeliveryStatus = "bounced"
	// StatusComplained indicates an asynchronous ARF feedback-loop or abuse complaint was reconciled after relay acceptance.
	StatusComplained DeliveryStatus = "complained"
)

// Direction specifies the text layout direction of an email ("ltr" or "rtl").
type Direction string

const (
	DirectionLTR Direction = "ltr"
	DirectionRTL Direction = "rtl"
)

// FailureClassification categorizes SMTP and transport errors for retry decisions.
type FailureClassification string

const (
	FailureNone         FailureClassification = "none"
	FailureTransient4xx FailureClassification = "transient_4xx"
	FailurePermanent5xx FailureClassification = "permanent_5xx"
	FailureNetwork      FailureClassification = "network"
	FailureAmbiguous    FailureClassification = "ambiguous_post_data"
)

// Attachment represents a file attached to an email Message.
// Callers may supply either in-memory Data or a streaming Reader.
type Attachment struct {
	Filename    string
	ContentType string
	Data        []byte
	Reader      io.Reader
}

// InlineResource represents an inline MIME part (e.g., an embedded image referenced via `<img src="cid:...">`).
type InlineResource struct {
	ContentID   string // e.g., "logo@rawgo.local"
	Filename    string
	ContentType string
	Data        []byte
	Reader      io.Reader
}

// Message represents an outbound email message with explicit separation between
// visible RFC 5322 headers (`From`, `To`, `Cc`) and RFC 5321 SMTP envelope parameters
// (`EnvelopeFrom`, `EnvelopeTo`, and `Bcc`).
type Message struct {
	From                string
	EnvelopeFrom        string   // Optional SMTP MAIL FROM override (Return-Path / bounce address)
	To                  []string // Visible To header recipients
	Cc                  []string // Visible Cc header recipients
	Bcc                 []string // Blind carbon-copy recipients (included in envelope, never in headers)
	EnvelopeTo          []string // Optional explicit SMTP RCPT TO override (used for partial retries)
	ReplyTo             string
	Subject             string
	MessageID           string
	InReplyTo           string
	References          []string
	Date                time.Time
	Priority            Priority
	Locale              string    // Optional BCP 47 locale tag (e.g., "en", "ar"); emitted as Content-Language header
	Direction           Direction // Optional text direction ("ltr" or "rtl")
	TextBody            string
	HTMLBody            string
	AutoGenerateText    bool // Automatically synthesize TextBody from HTMLBody if TextBody is empty
	Attachments         []Attachment
	InlineResources     []InlineResource
	Headers             map[string]string
	UnsubscribeURL      string
	UnsubscribeEmail    string
	OneClickUnsubscribe bool
	IdempotencyKey      string
	Metadata            map[string]string
	MaxAttachmentBytes  int64
}

func rejectCRLF(vals ...string) error {
	for _, v := range vals {
		if strings.ContainsAny(v, "\r\n\x00") {
			return ErrHeaderInjection
		}
	}
	return nil
}

func parseAddressFull(raw string) (*mail.Address, error) {
	if err := rejectCRLF(raw); err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: empty address", ErrInvalidMessage)
	}
	addr, err := mail.ParseAddress(trimmed)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid address %q", ErrInvalidMessage, raw)
	}
	if err := rejectCRLF(addr.Address, addr.Name); err != nil {
		return nil, err
	}
	if !strings.Contains(addr.Address, "@") {
		return nil, fmt.Errorf("%w: address missing domain %q", ErrInvalidMessage, raw)
	}
	return addr, nil
}

func parseCleanAddr(raw string) (string, error) {
	addr, err := parseAddressFull(raw)
	if err != nil {
		return "", err
	}
	return addr.Address, nil
}

func formatAddressHeader(raw string) (string, error) {
	addr, err := parseAddressFull(raw)
	if err != nil {
		return "", err
	}
	if addr.Name == "" {
		return addr.Address, nil
	}
	return addr.String(), nil
}

func formatAddressListHeader(list []string) (string, error) {
	out := make([]string, 0, len(list))
	for _, r := range list {
		f, err := formatAddressHeader(r)
		if err != nil {
			return "", err
		}
		out = append(out, f)
	}
	return strings.Join(out, ", "), nil
}

func sanitizeAttachmentName(name string) (string, error) {
	if err := rejectCRLF(name); err != nil {
		return "", err
	}
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "attachment.bin", nil
	}
	if strings.Contains(trimmed, "..") || strings.ContainsAny(trimmed, `/\`) {
		return "", fmt.Errorf("%w: unsafe attachment filename %q", ErrInvalidMessage, name)
	}
	base := filepath.Base(trimmed)
	if base == "." || base == ".." {
		return "", fmt.Errorf("%w: unsafe attachment filename %q", ErrInvalidMessage, name)
	}
	return base, nil
}

// Validate checks Message fields for completeness, address syntax, and CRLF/NUL header injection,
// returning the resolved SMTP envelope sender (`MAIL FROM`) and deduplicated envelope recipients (`RCPT TO`).
func (m *Message) Validate() (string, []string, error) {
	if m == nil {
		return "", nil, ErrInvalidMessage
	}
	fromAddr, err := parseCleanAddr(m.From)
	if err != nil {
		return "", nil, err
	}
	envFrom := fromAddr
	if strings.TrimSpace(m.EnvelopeFrom) != "" {
		envFrom, err = parseCleanAddr(m.EnvelopeFrom)
		if err != nil {
			return "", nil, err
		}
	}
	if err := rejectCRLF(m.Subject, m.ReplyTo, m.MessageID, m.InReplyTo, m.UnsubscribeURL, m.UnsubscribeEmail, m.Locale); err != nil {
		return "", nil, err
	}
	if trimmedLocale := strings.TrimSpace(m.Locale); trimmedLocale != "" {
		if strings.ContainsAny(trimmedLocale, ":\t") {
			return "", nil, fmt.Errorf("%w: invalid locale %q", ErrInvalidMessage, m.Locale)
		}
	}
	if m.ReplyTo != "" {
		if _, err := parseCleanAddr(m.ReplyTo); err != nil {
			return "", nil, err
		}
	}
	for _, ref := range m.References {
		if err := rejectCRLF(ref); err != nil {
			return "", nil, err
		}
	}
	for k, v := range m.Headers {
		trimmedK := strings.TrimSpace(k)
		if trimmedK == "" || strings.ContainsAny(trimmedK, " :\t") {
			return "", nil, fmt.Errorf("%w: invalid header name %q", ErrInvalidMessage, k)
		}
		if err := rejectCRLF(trimmedK, v); err != nil {
			return "", nil, err
		}
	}

	var rcpts []string
	seen := make(map[string]bool)
	addRcpt := func(raw string) error {
		clean, err := parseCleanAddr(raw)
		if err != nil {
			return err
		}
		lower := strings.ToLower(clean)
		if !seen[lower] {
			seen[lower] = true
			rcpts = append(rcpts, clean)
		}
		return nil
	}

	if len(m.EnvelopeTo) > 0 {
		for _, r := range m.EnvelopeTo {
			if err := addRcpt(r); err != nil {
				return "", nil, err
			}
		}
		// Still validate visible To/Cc/Bcc addresses
		for _, list := range [][]string{m.To, m.Cc, m.Bcc} {
			for _, r := range list {
				if _, err := parseCleanAddr(r); err != nil {
					return "", nil, err
				}
			}
		}
	} else {
		for _, list := range [][]string{m.To, m.Cc, m.Bcc} {
			for _, r := range list {
				if err := addRcpt(r); err != nil {
					return "", nil, err
				}
			}
		}
	}

	if len(rcpts) == 0 {
		return "", nil, fmt.Errorf("%w: at least one recipient is required", ErrInvalidMessage)
	}
	if strings.TrimSpace(m.TextBody) == "" && strings.TrimSpace(m.HTMLBody) == "" && len(m.Attachments) == 0 && len(m.InlineResources) == 0 {
		return "", nil, fmt.Errorf("%w: message body cannot be empty", ErrInvalidMessage)
	}
	for _, att := range m.Attachments {
		if _, err := sanitizeAttachmentName(att.Filename); err != nil {
			return "", nil, err
		}
		if err := rejectCRLF(att.ContentType); err != nil {
			return "", nil, err
		}
	}
	for _, inl := range m.InlineResources {
		if _, err := sanitizeAttachmentName(inl.Filename); err != nil {
			return "", nil, err
		}
		if err := rejectCRLF(inl.ContentID, inl.ContentType); err != nil {
			return "", nil, err
		}
	}
	return envFrom, rcpts, nil
}

func randomBoundary(prefix string) string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("_%s_%s", prefix, hex.EncodeToString(b[:]))
}

func generateMessageID(fromAddr string) string {
	domain := "rawgo.local"
	if at := strings.LastIndexByte(fromAddr, '@'); at >= 0 && at+1 < len(fromAddr) {
		domain = fromAddr[at+1:]
	}
	var rnd [12]byte
	_, _ = rand.Read(rnd[:])
	return fmt.Sprintf("<%d.%s@%s>", time.Now().UTC().UnixNano(), hex.EncodeToString(rnd[:]), domain)
}

// GeneratePlainTextFromHTML produces a clean plain-text fallback from an HTML email body.
func GeneratePlainTextFromHTML(htmlBody string) string {
	s := htmlBody
	// Remove <style>...</style> and <script>...</script> blocks
	for _, tag := range []string{"style", "script", "head"} {
		for {
			lower := strings.ToLower(s)
			openIdx := strings.Index(lower, "<"+tag)
			if openIdx < 0 {
				break
			}
			closeTag := "</" + tag + ">"
			closeIdx := strings.Index(lower[openIdx:], closeTag)
			if closeIdx < 0 {
				break
			}
			s = s[:openIdx] + s[openIdx+closeIdx+len(closeTag):]
		}
	}
	replacer := strings.NewReplacer(
		"<br>", "\n",
		"<br/>", "\n",
		"<br />", "\n",
		"</p>", "\n\n",
		"</div>", "\n",
		"</h1>", "\n\n",
		"</h2>", "\n\n",
		"</h3>", "\n\n",
		"</li>", "\n",
		"<li>", "  * ",
		"</tr>", "\n",
	)
	s = replacer.Replace(s)

	var out strings.Builder
	inTag := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch == '<' {
			inTag = true
			continue
		}
		if ch == '>' {
			inTag = false
			continue
		}
		if !inTag {
			out.WriteByte(ch)
		}
	}
	unescaped := html.UnescapeString(out.String())
	lines := strings.Split(unescaped, "\n")
	var cleaned []string
	blankCount := 0
	for _, l := range lines {
		trimmed := strings.TrimSpace(l)
		if trimmed == "" {
			blankCount++
			if blankCount <= 1 && len(cleaned) > 0 {
				cleaned = append(cleaned, "")
			}
			continue
		}
		blankCount = 0
		cleaned = append(cleaned, trimmed)
	}
	return strings.TrimSpace(strings.Join(cleaned, "\r\n"))
}

func needsQuotedPrintable(s string) bool {
	lineLen := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 127 || (c < 32 && c != '\r' && c != '\n' && c != '\t') {
			return true
		}
		if c == '\n' {
			lineLen = 0
		} else {
			lineLen++
			if lineLen > 76 {
				return true
			}
		}
	}
	return false
}

func writeTextPart(w io.Writer, contentType, body string) error {
	if needsQuotedPrintable(body) {
		if _, err := fmt.Fprintf(w, "Content-Type: %s; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n", contentType); err != nil {
			return err
		}
		qp := quotedprintable.NewWriter(w)
		if _, err := qp.Write([]byte(body)); err != nil {
			_ = qp.Close()
			return err
		}
		if err := qp.Close(); err != nil {
			return err
		}
		_, err := io.WriteString(w, "\r\n")
		return err
	}
	if _, err := fmt.Fprintf(w, "Content-Type: %s; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n", contentType); err != nil {
		return err
	}
	normalized := strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\n", "\r\n")
	if _, err := io.WriteString(w, normalized); err != nil {
		return err
	}
	_, err := io.WriteString(w, "\r\n")
	return err
}

func writeBase64Stream(w io.Writer, r io.Reader, maxBytes int64) error {
	if maxBytes <= 0 {
		maxBytes = 25 << 20 // 25 MiB default attachment safety limit
	}
	// 57 raw bytes encode to exactly 76 base64 characters (1 RFC 2045 line)
	var chunk [57 * 512]byte
	var lineBuf [78]byte
	var totalRead int64
	carryLen := 0
	var carry [57]byte

	for {
		n, err := r.Read(chunk[:])
		if n > 0 {
			totalRead += int64(n)
			if totalRead > maxBytes {
				return ErrMessageTooLarge
			}
			data := chunk[:n]
			if carryLen > 0 {
				need := 57 - carryLen
				if len(data) >= need {
					copy(carry[carryLen:], data[:need])
					base64.StdEncoding.Encode(lineBuf[:76], carry[:57])
					lineBuf[76] = '\r'
					lineBuf[77] = '\n'
					if _, werr := w.Write(lineBuf[:78]); werr != nil {
						return werr
					}
					data = data[need:]
					carryLen = 0
				} else {
					copy(carry[carryLen:], data)
					carryLen += len(data)
					data = nil
				}
			}
			for len(data) >= 57 {
				base64.StdEncoding.Encode(lineBuf[:76], data[:57])
				lineBuf[76] = '\r'
				lineBuf[77] = '\n'
				if _, werr := w.Write(lineBuf[:78]); werr != nil {
					return werr
				}
				data = data[57:]
			}
			if len(data) > 0 {
				copy(carry[:], data)
				carryLen = len(data)
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
	}
	if carryLen > 0 {
		encLen := base64.StdEncoding.EncodedLen(carryLen)
		base64.StdEncoding.Encode(lineBuf[:encLen], carry[:carryLen])
		lineBuf[encLen] = '\r'
		lineBuf[encLen+1] = '\n'
		if _, werr := w.Write(lineBuf[:encLen+2]); werr != nil {
			return werr
		}
	}
	return nil
}

// WriteTo streams the RFC 5322 + MIME representation of m to w without requiring Bcc headers to appear.
func (m *Message) WriteTo(w io.Writer) (int64, error) {
	fromClean, _, err := m.Validate()
	if err != nil {
		return 0, err
	}
	cw := &countingWriter{w: w}
	writeHeader := func(k, v string) error {
		_, err := fmt.Fprintf(cw, "%s: %s\r\n", k, v)
		return err
	}

	fromFormatted, err := formatAddressHeader(m.From)
	if err != nil {
		return cw.n, err
	}
	if err := writeHeader("From", fromFormatted); err != nil {
		return cw.n, err
	}
	if len(m.To) > 0 {
		toHdr, err := formatAddressListHeader(m.To)
		if err != nil {
			return cw.n, err
		}
		if err := writeHeader("To", toHdr); err != nil {
			return cw.n, err
		}
	}
	if len(m.Cc) > 0 {
		ccHdr, err := formatAddressListHeader(m.Cc)
		if err != nil {
			return cw.n, err
		}
		if err := writeHeader("Cc", ccHdr); err != nil {
			return cw.n, err
		}
	}
	// Note: Bcc is intentionally NEVER written to headers to preserve Bcc privacy.
	if m.ReplyTo != "" {
		rtHdr, err := formatAddressHeader(m.ReplyTo)
		if err != nil {
			return cw.n, err
		}
		if err := writeHeader("Reply-To", rtHdr); err != nil {
			return cw.n, err
		}
	}
	msgID := strings.TrimSpace(m.MessageID)
	if msgID == "" {
		msgID = generateMessageID(fromClean)
	} else if !strings.HasPrefix(msgID, "<") {
		msgID = "<" + msgID + ">"
	}
	if err := writeHeader("Message-ID", msgID); err != nil {
		return cw.n, err
	}
	if m.InReplyTo != "" {
		if err := writeHeader("In-Reply-To", m.InReplyTo); err != nil {
			return cw.n, err
		}
	}
	if len(m.References) > 0 {
		if err := writeHeader("References", strings.Join(m.References, " ")); err != nil {
			return cw.n, err
		}
	}
	if err := writeHeader("Subject", mime.QEncoding.Encode("utf-8", m.Subject)); err != nil {
		return cw.n, err
	}
	msgDate := m.Date
	if msgDate.IsZero() {
		msgDate = time.Now().UTC()
	}
	if err := writeHeader("Date", msgDate.UTC().Format(time.RFC1123Z)); err != nil {
		return cw.n, err
	}
	if err := writeHeader("MIME-Version", "1.0"); err != nil {
		return cw.n, err
	}
	switch m.Priority {
	case PriorityHigh:
		if err := writeHeader("X-Priority", "1 (Highest)"); err != nil {
			return cw.n, err
		}
		if err := writeHeader("Importance", "High"); err != nil {
			return cw.n, err
		}
	case PriorityLow:
		if err := writeHeader("X-Priority", "5 (Lowest)"); err != nil {
			return cw.n, err
		}
		if err := writeHeader("Importance", "Low"); err != nil {
			return cw.n, err
		}
	}
	if trimmedLocale := strings.TrimSpace(m.Locale); trimmedLocale != "" {
		hasContentLang := false
		for k := range m.Headers {
			if strings.EqualFold(strings.TrimSpace(k), "Content-Language") {
				hasContentLang = true
				break
			}
		}
		if !hasContentLang {
			if err := writeHeader("Content-Language", trimmedLocale); err != nil {
				return cw.n, err
			}
		}
	}
	if m.UnsubscribeURL != "" || m.UnsubscribeEmail != "" {
		var parts []string
		if m.UnsubscribeEmail != "" {
			parts = append(parts, "<mailto:"+m.UnsubscribeEmail+">")
		}
		if m.UnsubscribeURL != "" {
			parts = append(parts, "<"+m.UnsubscribeURL+">")
		}
		if err := writeHeader("List-Unsubscribe", strings.Join(parts, ", ")); err != nil {
			return cw.n, err
		}
		if m.OneClickUnsubscribe && m.UnsubscribeURL != "" {
			if err := writeHeader("List-Unsubscribe-Post", "List-Unsubscribe=One-Click"); err != nil {
				return cw.n, err
			}
		}
	}

	if len(m.Headers) > 0 {
		keys := make([]string, 0, len(m.Headers))
		for k := range m.Headers {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if err := writeHeader(k, m.Headers[k]); err != nil {
				return cw.n, err
			}
		}
	}

	textBody := m.TextBody
	if textBody == "" && m.AutoGenerateText && m.HTMLBody != "" {
		textBody = GeneratePlainTextFromHTML(m.HTMLBody)
	}

	hasAttachments := len(m.Attachments) > 0
	hasInline := len(m.InlineResources) > 0
	mixedBoundary := randomBoundary("RawGoMixed")
	relBoundary := randomBoundary("RawGoRelated")
	altBoundary := randomBoundary("RawGoAlt")

	if hasAttachments {
		if err := writeHeader("Content-Type", fmt.Sprintf("multipart/mixed; boundary=%q", mixedBoundary)); err != nil {
			return cw.n, err
		}
		if _, err := fmt.Fprintf(cw, "\r\n--%s\r\n", mixedBoundary); err != nil {
			return cw.n, err
		}
	}

	if hasInline {
		if err := writeHeader("Content-Type", fmt.Sprintf("multipart/related; boundary=%q", relBoundary)); err != nil {
			return cw.n, err
		}
		if _, err := fmt.Fprintf(cw, "\r\n--%s\r\n", relBoundary); err != nil {
			return cw.n, err
		}
	}

	if textBody != "" && m.HTMLBody != "" {
		if err := writeHeader("Content-Type", fmt.Sprintf("multipart/alternative; boundary=%q", altBoundary)); err != nil {
			return cw.n, err
		}
		if _, err := fmt.Fprintf(cw, "\r\n--%s\r\n", altBoundary); err != nil {
			return cw.n, err
		}
		if err := writeTextPart(cw, "text/plain", textBody); err != nil {
			return cw.n, err
		}

		if _, err := fmt.Fprintf(cw, "--%s\r\n", altBoundary); err != nil {
			return cw.n, err
		}
		if err := writeTextPart(cw, "text/html", m.HTMLBody); err != nil {
			return cw.n, err
		}

		if _, err := fmt.Fprintf(cw, "--%s--\r\n", altBoundary); err != nil {
			return cw.n, err
		}
	} else if m.HTMLBody != "" {
		if err := writeTextPart(cw, "text/html", m.HTMLBody); err != nil {
			return cw.n, err
		}
	} else {
		if err := writeTextPart(cw, "text/plain", textBody); err != nil {
			return cw.n, err
		}
	}

	if hasInline {
		for _, inl := range m.InlineResources {
			cleanName, err := sanitizeAttachmentName(inl.Filename)
			if err != nil {
				return cw.n, err
			}
			ct := inl.ContentType
			if ct == "" {
				ct = "application/octet-stream"
			}
			cid := strings.Trim(strings.TrimSpace(inl.ContentID), "<>")
			if cid == "" {
				cid = cleanName + "@rawgo.local"
			}
			if _, err := fmt.Fprintf(
				cw,
				"--%s\r\nContent-Type: %s; name=%q\r\nContent-Disposition: inline; filename=%q\r\nContent-ID: <%s>\r\nContent-Transfer-Encoding: base64\r\n\r\n",
				relBoundary, ct, cleanName, cleanName, cid,
			); err != nil {
				return cw.n, err
			}
			src := inl.Reader
			if src == nil {
				src = bytes.NewReader(inl.Data)
			}
			if err := writeBase64Stream(cw, src, m.MaxAttachmentBytes); err != nil {
				return cw.n, err
			}
		}
		if _, err := fmt.Fprintf(cw, "--%s--\r\n", relBoundary); err != nil {
			return cw.n, err
		}
	}

	if hasAttachments {
		for _, att := range m.Attachments {
			cleanName, err := sanitizeAttachmentName(att.Filename)
			if err != nil {
				return cw.n, err
			}
			ct := att.ContentType
			if ct == "" {
				ct = "application/octet-stream"
			}
			if _, err := fmt.Fprintf(
				cw,
				"--%s\r\nContent-Type: %s; name=%q\r\nContent-Disposition: attachment; filename=%q\r\nContent-Transfer-Encoding: base64\r\n\r\n",
				mixedBoundary, ct, cleanName, cleanName,
			); err != nil {
				return cw.n, err
			}
			src := att.Reader
			if src == nil {
				src = bytes.NewReader(att.Data)
			}
			if err := writeBase64Stream(cw, src, m.MaxAttachmentBytes); err != nil {
				return cw.n, err
			}
		}
		if _, err := fmt.Fprintf(cw, "--%s--\r\n", mixedBoundary); err != nil {
			return cw.n, err
		}
	}

	return cw.n, nil
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (cw *countingWriter) Write(p []byte) (int, error) {
	n, err := cw.w.Write(p)
	cw.n += int64(n)
	return n, err
}

type maxBytesWriter struct {
	w        io.Writer
	n        int64
	limit    int64
	exceeded bool
}

func (mw *maxBytesWriter) Write(p []byte) (int, error) {
	if mw.exceeded {
		return 0, ErrMessageTooLarge
	}
	if mw.limit > 0 && mw.n+int64(len(p)) > mw.limit {
		allowed := mw.limit - mw.n
		written := 0
		if allowed > 0 {
			n, err := mw.w.Write(p[:allowed])
			mw.n += int64(n)
			written = n
			if err != nil {
				return written, err
			}
		}
		mw.exceeded = true
		return written, ErrMessageTooLarge
	}
	n, err := mw.w.Write(p)
	mw.n += int64(n)
	return n, err
}

// WriteMIMETo streams the RFC 5322 + MIME representation of m to w while strictly enforcing maxBytes
// (when maxBytes > 0), aborting immediately with ErrMessageTooLarge if exceeded.
func (m *Message) WriteMIMETo(w io.Writer, maxBytes int64) (int64, error) {
	if maxBytes <= 0 {
		return m.WriteTo(w)
	}
	mw := &maxBytesWriter{w: w, limit: maxBytes}
	_, err := m.WriteTo(mw)
	return mw.n, err
}

// Bytes renders the Message into an RFC 5322 + MIME compliant byte slice.
func (m *Message) Bytes() ([]byte, error) {
	var buf bytes.Buffer
	if _, err := m.WriteTo(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ============================================================================
// RFC 6376 DomainKeys Identified Mail (DKIM) Signing
// ============================================================================

// DKIMConfig configures RFC 6376 DKIM signing for outbound messages.
// Supports both Ed25519 (`ed25519.PrivateKey`, `ed25519-sha256`) and RSA (`*rsa.PrivateKey`, `rsa-sha256`).
type DKIMConfig struct {
	Domain     string
	Selector   string
	PrivateKey crypto.Signer // ed25519.PrivateKey or *rsa.PrivateKey
	Headers    []string      // Defaults to ["from", "to", "subject", "date", "message-id", "mime-version", "content-type"]
	Now        func() time.Time
}

// SignDKIM computes an RFC 6376 `DKIM-Signature` (`c=relaxed/relaxed`) and prepends it to rawMessage.
func SignDKIM(rawMessage []byte, cfg DKIMConfig) ([]byte, error) {
	domain := strings.TrimSpace(cfg.Domain)
	selector := strings.TrimSpace(cfg.Selector)
	if domain == "" || selector == "" || cfg.PrivateKey == nil {
		return nil, errors.New("mail: DKIMConfig requires Domain, Selector, and PrivateKey")
	}
	if err := rejectCRLF(domain, selector); err != nil {
		return nil, err
	}

	alg := ""
	switch pk := cfg.PrivateKey.(type) {
	case ed25519.PrivateKey:
		alg = "ed25519-sha256"
	case *rsa.PrivateKey:
		if pk.N.BitLen() < 1024 {
			return nil, errors.New("mail: RSA DKIM key must be at least 1024 bits")
		}
		alg = "rsa-sha256"
	default:
		return nil, fmt.Errorf("mail: unsupported DKIM private key type %T", cfg.PrivateKey)
	}

	hdrBlock, bodyBlock := splitRawHeadersAndBody(rawMessage)
	canonBody := dkimRelaxedBody(bodyBlock)
	bodySum := sha256.Sum256(canonBody)
	bhBase64 := base64.StdEncoding.EncodeToString(bodySum[:])

	parsedHdrs := parseRawHeaderLines(hdrBlock)
	wantHeaders := cfg.Headers
	if len(wantHeaders) == 0 {
		wantHeaders = []string{"from", "to", "subject", "date", "message-id", "mime-version", "content-type"}
	}

	var signedNames []string
	var canonHeaderBuf bytes.Buffer
	for _, want := range wantHeaders {
		lowerWant := strings.ToLower(strings.TrimSpace(want))
		for _, h := range parsedHdrs {
			if strings.ToLower(h.name) == lowerWant {
				signedNames = append(signedNames, lowerWant)
				canonHeaderBuf.WriteString(dkimRelaxedHeaderLine(h.name, h.value))
				canonHeaderBuf.WriteString("\r\n")
				break
			}
		}
	}
	if len(signedNames) == 0 {
		return nil, errors.New("mail: no matching headers found for DKIM signing")
	}

	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	ts := nowFn().UTC().Unix()

	dkimValueWithoutSig := fmt.Sprintf(
		"v=1; a=%s; c=relaxed/relaxed; d=%s; s=%s; t=%d; h=%s; bh=%s; b=",
		alg, domain, selector, ts, strings.Join(signedNames, ":"), bhBase64,
	)
	canonHeaderBuf.WriteString(dkimRelaxedHeaderLine("DKIM-Signature", dkimValueWithoutSig))

	var sigBytes []byte
	var err error
	switch pk := cfg.PrivateKey.(type) {
	case ed25519.PrivateKey:
		digest := sha256.Sum256(canonHeaderBuf.Bytes())
		sigBytes = ed25519.Sign(pk, digest[:])
	case *rsa.PrivateKey:
		digest := sha256.Sum256(canonHeaderBuf.Bytes())
		sigBytes, err = rsa.SignPKCS1v15(rand.Reader, pk, crypto.SHA256, digest[:])
		if err != nil {
			return nil, err
		}
	}

	sigBase64 := base64.StdEncoding.EncodeToString(sigBytes)
	var out bytes.Buffer
	out.WriteString("DKIM-Signature: ")
	out.WriteString(dkimValueWithoutSig)
	out.WriteString(sigBase64)
	out.WriteString("\r\n")
	out.Write(rawMessage)
	return out.Bytes(), nil
}

type rawHeaderPair struct {
	name  string
	value string
}

func splitRawHeadersAndBody(raw []byte) ([]byte, []byte) {
	idx := bytes.Index(raw, []byte("\r\n\r\n"))
	if idx >= 0 {
		return raw[:idx], raw[idx+4:]
	}
	idxLF := bytes.Index(raw, []byte("\n\n"))
	if idxLF >= 0 {
		return raw[:idxLF], raw[idxLF+2:]
	}
	return raw, nil
}

func parseRawHeaderLines(hdrBlock []byte) []rawHeaderPair {
	lines := strings.Split(strings.ReplaceAll(string(hdrBlock), "\r\n", "\n"), "\n")
	var unfolded []string
	for _, l := range lines {
		if len(l) > 0 && (l[0] == ' ' || l[0] == '\t') && len(unfolded) > 0 {
			unfolded[len(unfolded)-1] += " " + strings.TrimSpace(l)
			continue
		}
		if strings.TrimSpace(l) != "" {
			unfolded = append(unfolded, l)
		}
	}
	var pairs []rawHeaderPair
	for _, u := range unfolded {
		colon := strings.IndexByte(u, ':')
		if colon <= 0 {
			continue
		}
		pairs = append(pairs, rawHeaderPair{
			name:  strings.TrimSpace(u[:colon]),
			value: strings.TrimSpace(u[colon+1:]),
		})
	}
	return pairs
}

func dkimRelaxedHeaderLine(name, val string) string {
	cleanName := strings.ToLower(strings.TrimSpace(name))
	fields := strings.Fields(val)
	return cleanName + ":" + strings.Join(fields, " ")
}

func dkimRelaxedBody(body []byte) []byte {
	normalized := strings.ReplaceAll(string(body), "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	// Remove trailing empty lines
	for len(lines) > 0 && strings.TrimRight(lines[len(lines)-1], " \t") == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return []byte("\r\n")
	}
	var buf bytes.Buffer
	for _, l := range lines {
		trimmed := strings.TrimRight(l, " \t")
		// Compress internal WSP runs into a single SP
		var lineOut strings.Builder
		inWSP := false
		for i := 0; i < len(trimmed); i++ {
			c := trimmed[i]
			if c == ' ' || c == '\t' {
				if !inWSP {
					lineOut.WriteByte(' ')
					inWSP = true
				}
			} else {
				lineOut.WriteByte(c)
				inWSP = false
			}
		}
		buf.WriteString(lineOut.String())
		buf.WriteString("\r\n")
	}
	return buf.Bytes()
}

// ============================================================================
// ESMTP Transport, TLS Modes, Auth, Connection Pool & Recipient Outcomes
// ============================================================================

// TLSMode controls TLS negotiation on SMTPClient connections.
type TLSMode int

const (
	// TLSModeOpportunistic upgrades via STARTTLS whenever the server advertises STARTTLS (default).
	TLSModeOpportunistic TLSMode = iota
	// TLSModeStartTLSRequired requires the server to advertise and complete STARTTLS, failing with ErrTLSRequired otherwise.
	TLSModeStartTLSRequired
	// TLSModeImplicit establishes TLS immediately upon TCP connection (SMTPS port 465).
	TLSModeImplicit
	// TLSModeNone disables STARTTLS upgrades (intended only for controlled local test fixtures).
	TLSModeNone
)

// AuthMechanism specifies the SMTP authentication mechanism.
type AuthMechanism string

const (
	AuthAuto    AuthMechanism = ""
	AuthPlain   AuthMechanism = "PLAIN"
	AuthLogin   AuthMechanism = "LOGIN"
	AuthCRAMMD5 AuthMechanism = "CRAM-MD5"
)

// RecipientOutcome records the per-recipient result of an SMTP `RCPT TO` command.
type RecipientOutcome struct {
	Address        string                `json:"address"`
	Accepted       bool                  `json:"accepted"`
	SMTPCode       int                   `json:"smtp_code"`
	EnhancedCode   string                `json:"enhanced_code,omitempty"`
	Response       string                `json:"response"`
	Classification FailureClassification `json:"classification"`
}

// SendReceipt provides a structured record of an outbound email transmission attempt.
type SendReceipt struct {
	MessageID          string                `json:"message_id"`
	EnvelopeFrom       string                `json:"envelope_from"`
	AcceptedRecipients []string              `json:"accepted_recipients"`
	RejectedRecipients []RecipientOutcome    `json:"rejected_recipients,omitempty"`
	RecipientOutcomes  []RecipientOutcome    `json:"recipient_outcomes"`
	Status             DeliveryStatus        `json:"status"`
	Classification     FailureClassification `json:"classification"`
	SMTPCode           int                   `json:"smtp_code"`
	ServerResponse     string                `json:"server_response"`
	TLSActive          bool                  `json:"tls_active"`
	ReusedConnection   bool                  `json:"reused_connection"`
	AmbiguousPostData  bool                  `json:"ambiguous_post_data"`
	Duration           time.Duration         `json:"duration"`
	Timestamp          time.Time             `json:"timestamp"`
}

// SMTPOptions configures a native ESMTP client.
type SMTPOptions struct {
	Addr              string
	HeloHost          string
	Username          string
	Password          string
	AuthMechanism     AuthMechanism
	TLSMode           TLSMode
	TLSConfig         *tls.Config
	AllowInsecureAuth bool
	Timeout           time.Duration
	MaxMessageBytes   int64
	MaxIdleConns      int
	MaxIdleTime       time.Duration
	DKIM              *DKIMConfig
	Observer          ObserverFunc
}

// Redacted returns a copy of SMTPOptions with Password masked for safe logging.
func (o SMTPOptions) Redacted() SMTPOptions {
	cp := o
	if cp.Password != "" {
		cp.Password = "[REDACTED]"
	}
	return cp
}

type pooledSMTPConn struct {
	conn      net.Conn
	reader    *bufio.Reader
	tlsActive bool
	exts      map[string]string
	idleSince time.Time
}

// SMTPClient delivers email messages over TCP/TLS using the native ESMTP wire protocol,
// supporting capability negotiation, STARTTLS/Implicit TLS, AUTH PLAIN/LOGIN/CRAM-MD5,
// connection reuse, streaming dot-stuffing, and recipient-level outcome reporting.
type SMTPClient struct {
	opts   SMTPOptions
	mu     sync.Mutex
	idle   []*pooledSMTPConn
	closed bool
}

// NewSMTPClient creates a native SMTPClient.
func NewSMTPClient(opts SMTPOptions) *SMTPClient {
	if opts.HeloHost == "" {
		opts.HeloHost = "localhost"
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 10 * time.Second
	}
	if opts.MaxIdleTime <= 0 {
		opts.MaxIdleTime = 60 * time.Second
	}
	return &SMTPClient{opts: opts}
}

// Close closes any pooled idle SMTP connections.
func (c *SMTPClient) Close() error {
	c.mu.Lock()
	c.closed = true
	idleList := c.idle
	c.idle = nil
	c.mu.Unlock()
	for _, pc := range idleList {
		_ = pc.conn.SetDeadline(time.Now().Add(500 * time.Millisecond))
		_, _ = fmt.Fprint(pc.conn, "QUIT\r\n")
		_ = pc.conn.Close()
	}
	return nil
}

// Send delivers msg over SMTP to the configured server, honoring ctx cancellation and deadlines.
func (c *SMTPClient) Send(ctx context.Context, msg Message) error {
	_, err := c.SendMessage(ctx, &msg)
	return err
}

func messageHasStreamReader(m *Message) bool {
	for _, att := range m.Attachments {
		if att.Reader != nil {
			return true
		}
	}
	for _, inl := range m.InlineResources {
		if inl.Reader != nil {
			return true
		}
	}
	return false
}

func estimateMinMIMESize(m *Message) int64 {
	total := int64(len(m.TextBody) + len(m.HTMLBody))
	for _, att := range m.Attachments {
		total += int64(base64.StdEncoding.EncodedLen(len(att.Data)))
	}
	for _, inl := range m.InlineResources {
		total += int64(base64.StdEncoding.EncodedLen(len(inl.Data)))
	}
	return total
}

func minPositiveInt64(a, b int64) int64 {
	if a <= 0 {
		return b
	}
	if b <= 0 {
		return a
	}
	if a < b {
		return a
	}
	return b
}

// SendMessage delivers msg and returns a detailed SendReceipt including per-recipient outcomes.
// When DKIM is not enabled, SendMessage streams MIME generation directly into the ESMTP DATA
// dot-stuffing writer while enforcing MaxMessageBytes both before and during transmission.
func (c *SMTPClient) SendMessage(ctx context.Context, msg *Message) (*SendReceipt, error) {
	started := time.Now()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	fromAddr, rcpts, err := msg.Validate()
	if err != nil {
		return nil, err
	}

	msgToSend := *msg
	msgID := strings.TrimSpace(msgToSend.MessageID)
	if msgID == "" {
		msgID = generateMessageID(fromAddr)
	} else if !strings.HasPrefix(msgID, "<") {
		msgID = "<" + msgID + ">"
	}
	msgToSend.MessageID = msgID

	clientMax := c.opts.MaxMessageBytes
	hasStream := messageHasStreamReader(&msgToSend)
	var prebuiltBytes []byte

	if c.opts.DKIM != nil {
		var rawBuf bytes.Buffer
		if _, err := msgToSend.WriteMIMETo(&rawBuf, clientMax); err != nil {
			return nil, err
		}
		prebuiltBytes, err = SignDKIM(rawBuf.Bytes(), *c.opts.DKIM)
		if err != nil {
			return nil, err
		}
		if clientMax > 0 && int64(len(prebuiltBytes)) > clientMax {
			return nil, ErrMessageTooLarge
		}
	} else if clientMax > 0 {
		if !hasStream {
			if _, err := msgToSend.WriteMIMETo(io.Discard, clientMax); err != nil {
				return nil, err
			}
		} else if estimateMinMIMESize(&msgToSend) > clientMax {
			return nil, ErrMessageTooLarge
		}
	}

	pc, reused, err := c.acquireConn(ctx)
	if err != nil {
		c.emitEvent(EventSendFailed, msgID, "", len(rcpts), 0, len(rcpts), time.Since(started), StatusDeferredRetry, err)
		return nil, err
	}
	keepConn := false
	defer func() {
		if keepConn {
			c.releaseConn(pc)
		} else {
			_ = pc.conn.Close()
		}
	}()

	deadline := time.Now().Add(c.opts.Timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = pc.conn.SetDeadline(deadline)

	// Enforce ESMTP SIZE capability if advertised by server, combined with client MaxMessageBytes
	var maxSrvSize int64
	if sizeStr, ok := pc.exts["SIZE"]; ok && sizeStr != "" {
		if parsedSrv, parseErr := strconv.ParseInt(strings.Fields(sizeStr)[0], 10, 64); parseErr == nil && parsedSrv > 0 {
			maxSrvSize = parsedSrv
		}
	}
	effectiveMax := minPositiveInt64(clientMax, maxSrvSize)

	if prebuiltBytes != nil {
		if effectiveMax > 0 && int64(len(prebuiltBytes)) > effectiveMax {
			keepConn = c.opts.MaxIdleConns > 0
			return nil, fmt.Errorf("%w: message size %d exceeds limit %d", ErrMessageTooLarge, len(prebuiltBytes), effectiveMax)
		}
	} else if effectiveMax > 0 && effectiveMax != clientMax {
		if !hasStream {
			if _, err := msgToSend.WriteMIMETo(io.Discard, effectiveMax); err != nil {
				keepConn = c.opts.MaxIdleConns > 0
				return nil, fmt.Errorf("%w: message exceeds server ESMTP SIZE %d", ErrMessageTooLarge, maxSrvSize)
			}
		} else if estimateMinMIMESize(&msgToSend) > effectiveMax {
			keepConn = c.opts.MaxIdleConns > 0
			return nil, fmt.Errorf("%w: message exceeds server ESMTP SIZE %d", ErrMessageTooLarge, maxSrvSize)
		}
	}

	mailCmd := fmt.Sprintf("MAIL FROM:<%s>", fromAddr)
	if _, ok := pc.exts["8BITMIME"]; ok {
		mailCmd += " BODY=8BITMIME"
	}
	if code, resp, err := sendSMTPCmdCode(pc.conn, pc.reader, 250, "%s", mailCmd); err != nil {
		receipt := &SendReceipt{
			MessageID:        msgID,
			EnvelopeFrom:     fromAddr,
			Status:           StatusRejected,
			Classification:   classifySMTPCode(code),
			SMTPCode:         code,
			ServerResponse:   resp,
			TLSActive:        pc.tlsActive,
			ReusedConnection: reused,
			Duration:         time.Since(started),
			Timestamp:        started.UTC(),
		}
		c.emitEvent(EventSendFailed, msgID, "", len(rcpts), 0, len(rcpts), receipt.Duration, receipt.Status, err)
		return receipt, err
	}

	var accepted []string
	var rejected []RecipientOutcome
	var outcomes []RecipientOutcome

	for _, rcpt := range rcpts {
		code, resp, rerr := sendSMTPCmdCode(pc.conn, pc.reader, 250, "RCPT TO:<%s>", rcpt)
		enh := extractEnhancedCode(resp)
		if rerr != nil {
			ro := RecipientOutcome{
				Address:        rcpt,
				Accepted:       false,
				SMTPCode:       code,
				EnhancedCode:   enh,
				Response:       resp,
				Classification: classifySMTPCode(code),
			}
			rejected = append(rejected, ro)
			outcomes = append(outcomes, ro)
			continue
		}
		ro := RecipientOutcome{
			Address:        rcpt,
			Accepted:       true,
			SMTPCode:       code,
			EnhancedCode:   enh,
			Response:       resp,
			Classification: FailureNone,
		}
		accepted = append(accepted, rcpt)
		outcomes = append(outcomes, ro)
	}

	if len(accepted) == 0 {
		_, _, _ = sendSMTPCmdCode(pc.conn, pc.reader, 250, "RSET")
		firstRej := rejected[0]
		err := fmt.Errorf("%w: all %d recipients rejected (first: %d %s)", ErrSMTPDeliveryFailed, len(rejected), firstRej.SMTPCode, firstRej.Response)
		receipt := &SendReceipt{
			MessageID:          msgID,
			EnvelopeFrom:       fromAddr,
			RejectedRecipients: rejected,
			RecipientOutcomes:  outcomes,
			Status:             StatusRejected,
			Classification:     firstRej.Classification,
			SMTPCode:           firstRej.SMTPCode,
			ServerResponse:     firstRej.Response,
			TLSActive:          pc.tlsActive,
			ReusedConnection:   reused,
			Duration:           time.Since(started),
			Timestamp:          started.UTC(),
		}
		c.emitEvent(EventSendFailed, msgID, "", len(rcpts), 0, len(rejected), receipt.Duration, receipt.Status, err)
		return receipt, err
	}

	if code, resp, err := sendSMTPCmdCode(pc.conn, pc.reader, 354, "DATA"); err != nil {
		receipt := &SendReceipt{
			MessageID:          msgID,
			EnvelopeFrom:       fromAddr,
			AcceptedRecipients: accepted,
			RejectedRecipients: rejected,
			RecipientOutcomes:  outcomes,
			Status:             StatusRejected,
			Classification:     classifySMTPCode(code),
			SMTPCode:           code,
			ServerResponse:     resp,
			TLSActive:          pc.tlsActive,
			ReusedConnection:   reused,
			Duration:           time.Since(started),
			Timestamp:          started.UTC(),
		}
		c.emitEvent(EventSendFailed, msgID, "", len(rcpts), 0, len(rcpts), receipt.Duration, receipt.Status, err)
		return receipt, err
	}

	// Stream DATA payload using buffered dotStuffingWriter + maxBytesWriter enforcement
	bw := bufio.NewWriterSize(pc.conn, 32*1024)
	dsw := newDotStuffingWriter(bw)
	var streamErr error
	if prebuiltBytes != nil {
		var dst io.Writer = dsw
		if effectiveMax > 0 {
			dst = &maxBytesWriter{w: dsw, limit: effectiveMax}
		}
		_, streamErr = dst.Write(prebuiltBytes)
	} else {
		_, streamErr = msgToSend.WriteMIMETo(dsw, effectiveMax)
	}
	if streamErr != nil {
		// Abort SMTP DATA stream before sending ".\r\n" so the server discards the incomplete transaction
		keepConn = false
		_ = pc.conn.Close()
		receipt := &SendReceipt{
			MessageID:          msgID,
			EnvelopeFrom:       fromAddr,
			AcceptedRecipients: accepted,
			RejectedRecipients: rejected,
			RecipientOutcomes:  outcomes,
			Status:             StatusRejected,
			Classification:     FailurePermanent5xx,
			TLSActive:          pc.tlsActive,
			ReusedConnection:   reused,
			Duration:           time.Since(started),
			Timestamp:          started.UTC(),
		}
		if errors.Is(streamErr, ErrMessageTooLarge) {
			c.emitEvent(EventSendFailed, msgID, "", len(rcpts), 0, len(rcpts), receipt.Duration, receipt.Status, streamErr)
			return receipt, streamErr
		}
		wrapped := fmt.Errorf("%w: write data: %v", ErrSMTPDeliveryFailed, streamErr)
		c.emitEvent(EventSendFailed, msgID, "", len(rcpts), 0, len(rcpts), receipt.Duration, receipt.Status, wrapped)
		return receipt, wrapped
	}
	if err := dsw.Close(); err != nil {
		return nil, fmt.Errorf("%w: close dot-stuffed data: %v", ErrSMTPDeliveryFailed, err)
	}
	if err := bw.Flush(); err != nil {
		return nil, fmt.Errorf("%w: flush data: %v", ErrSMTPDeliveryFailed, err)
	}

	code, resp, dataErr := expectSMTPCodeDetailed(pc.reader, 250)
	if dataErr != nil {
		ambiguous := code == 0 // Connection dropped or timed out after sending .\r\n before receiving status code!
		status := StatusRejected
		cls := classifySMTPCode(code)
		if ambiguous {
			status = StatusAmbiguousPostData
			cls = FailureAmbiguous
		}
		receipt := &SendReceipt{
			MessageID:          msgID,
			EnvelopeFrom:       fromAddr,
			AcceptedRecipients: accepted,
			RejectedRecipients: rejected,
			RecipientOutcomes:  outcomes,
			Status:             status,
			Classification:     cls,
			SMTPCode:           code,
			ServerResponse:     resp,
			TLSActive:          pc.tlsActive,
			ReusedConnection:   reused,
			AmbiguousPostData:  ambiguous,
			Duration:           time.Since(started),
			Timestamp:          started.UTC(),
		}
		c.emitEvent(EventSendFailed, msgID, "", len(rcpts), 0, len(rcpts), receipt.Duration, receipt.Status, dataErr)
		return receipt, dataErr
	}

	keepConn = c.opts.MaxIdleConns > 0
	if !keepConn {
		_, _, _ = sendSMTPCmdCode(pc.conn, pc.reader, 221, "QUIT")
	}

	status := StatusRelayAccepted
	cls := FailureNone
	var retErr error
	if len(rejected) > 0 {
		status = StatusPartiallyAccepted
		cls = rejected[0].Classification
		retErr = fmt.Errorf("%w: partial delivery (%d accepted, %d rejected)", ErrSMTPDeliveryFailed, len(accepted), len(rejected))
	}

	receipt := &SendReceipt{
		MessageID:          msgID,
		EnvelopeFrom:       fromAddr,
		AcceptedRecipients: accepted,
		RejectedRecipients: rejected,
		RecipientOutcomes:  outcomes,
		Status:             status,
		Classification:     cls,
		SMTPCode:           code,
		ServerResponse:     resp,
		TLSActive:          pc.tlsActive,
		ReusedConnection:   reused,
		Duration:           time.Since(started),
		Timestamp:          started.UTC(),
	}
	c.emitEvent(EventSent, msgID, "", len(rcpts), len(accepted), len(rejected), receipt.Duration, receipt.Status, retErr)
	return receipt, retErr
}

func (c *SMTPClient) acquireConn(ctx context.Context) (*pooledSMTPConn, bool, error) {
	if c.opts.MaxIdleConns > 0 {
		c.mu.Lock()
		now := time.Now()
		for len(c.idle) > 0 {
			last := len(c.idle) - 1
			pc := c.idle[last]
			c.idle = c.idle[:last]
			if now.Sub(pc.idleSince) > c.opts.MaxIdleTime {
				_ = pc.conn.Close()
				continue
			}
			c.mu.Unlock()
			_ = pc.conn.SetDeadline(time.Now().Add(2 * time.Second))
			if _, _, err := sendSMTPCmdCode(pc.conn, pc.reader, 250, "RSET"); err == nil {
				return pc, true, nil
			}
			_ = pc.conn.Close()
			c.mu.Lock()
		}
		c.mu.Unlock()
	}
	pc, err := c.dialAndNegotiate(ctx)
	if err != nil {
		return nil, false, err
	}
	return pc, false, nil
}

func (c *SMTPClient) releaseConn(pc *pooledSMTPConn) {
	if pc == nil {
		return
	}
	c.mu.Lock()
	if c.closed || c.opts.MaxIdleConns <= 0 || len(c.idle) >= c.opts.MaxIdleConns {
		c.mu.Unlock()
		_ = pc.conn.SetDeadline(time.Now().Add(500 * time.Millisecond))
		_, _ = fmt.Fprint(pc.conn, "QUIT\r\n")
		_ = pc.conn.Close()
		return
	}
	pc.idleSince = time.Now()
	c.idle = append(c.idle, pc)
	c.mu.Unlock()
}

func (c *SMTPClient) tlsConfigForHost(host string) *tls.Config {
	var cfg *tls.Config
	if c.opts.TLSConfig != nil {
		cfg = c.opts.TLSConfig.Clone()
	} else {
		cfg = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	if cfg.ServerName == "" && host != "" {
		cfg.ServerName = host
	}
	return cfg
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") || host == "127.0.0.1" || host == "::1" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (c *SMTPClient) dialAndNegotiate(ctx context.Context) (*pooledSMTPConn, error) {
	host, _, _ := net.SplitHostPort(c.opts.Addr)
	dialer := net.Dialer{Timeout: c.opts.Timeout}
	rawConn, err := dialer.DialContext(ctx, "tcp", c.opts.Addr)
	if err != nil {
		return nil, fmt.Errorf("%w: dial %s: %v", ErrSMTPDeliveryFailed, c.opts.Addr, err)
	}

	deadline := time.Now().Add(c.opts.Timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = rawConn.SetDeadline(deadline)

	conn := rawConn
	tlsActive := false
	if c.opts.TLSMode == TLSModeImplicit {
		tlsConn := tls.Client(rawConn, c.tlsConfigForHost(host))
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = rawConn.Close()
			return nil, fmt.Errorf("%w: implicit TLS handshake failed: %v", ErrSMTPDeliveryFailed, err)
		}
		conn = tlsConn
		tlsActive = true
	}

	reader := bufio.NewReader(conn)
	if _, _, err := expectSMTPCodeDetailed(reader, 220); err != nil {
		_ = conn.Close()
		return nil, err
	}

	exts, err := sendEHLO(conn, reader, c.opts.HeloHost)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}

	if !tlsActive && c.opts.TLSMode != TLSModeNone {
		_, hasStartTLS := exts["STARTTLS"]
		if c.opts.TLSMode == TLSModeStartTLSRequired && !hasStartTLS {
			_ = conn.Close()
			return nil, ErrTLSRequired
		}
		if hasStartTLS && (c.opts.TLSMode == TLSModeStartTLSRequired || c.opts.TLSMode == TLSModeOpportunistic && (c.opts.TLSConfig != nil || !isLoopbackHost(host))) {
			if _, _, err := sendSMTPCmdCode(conn, reader, 220, "STARTTLS"); err != nil {
				_ = conn.Close()
				return nil, err
			}
			tlsConn := tls.Client(conn, c.tlsConfigForHost(host))
			if err := tlsConn.HandshakeContext(ctx); err != nil {
				_ = conn.Close()
				return nil, fmt.Errorf("%w: STARTTLS handshake failed: %v", ErrSMTPDeliveryFailed, err)
			}
			conn = tlsConn
			reader = bufio.NewReader(conn)
			tlsActive = true
			exts, err = sendEHLO(conn, reader, c.opts.HeloHost)
			if err != nil {
				_ = conn.Close()
				return nil, err
			}
		}
	}

	if c.opts.Username != "" {
		if err := c.authenticate(conn, reader, host, tlsActive, exts); err != nil {
			_ = conn.Close()
			return nil, err
		}
	}

	return &pooledSMTPConn{
		conn:      conn,
		reader:    reader,
		tlsActive: tlsActive,
		exts:      exts,
		idleSince: time.Now(),
	}, nil
}

func (c *SMTPClient) authenticate(conn net.Conn, reader *bufio.Reader, host string, tlsActive bool, exts map[string]string) error {
	mech := c.opts.AuthMechanism
	if mech == AuthAuto {
		adv := strings.ToUpper(exts["AUTH"])
		switch {
		case strings.Contains(adv, "CRAM-MD5") && !tlsActive && !isLoopbackHost(host):
			mech = AuthCRAMMD5
		case strings.Contains(adv, "PLAIN") || adv == "":
			mech = AuthPlain
		case strings.Contains(adv, "LOGIN"):
			mech = AuthLogin
		case strings.Contains(adv, "CRAM-MD5"):
			mech = AuthCRAMMD5
		default:
			mech = AuthPlain
		}
	}

	if (mech == AuthPlain || mech == AuthLogin) && !tlsActive && !isLoopbackHost(host) && !c.opts.AllowInsecureAuth {
		return ErrInsecureAuth
	}

	switch mech {
	case AuthPlain:
		authPlain := base64.StdEncoding.EncodeToString([]byte("\x00" + c.opts.Username + "\x00" + c.opts.Password))
		_, _, err := sendSMTPCmdCode(conn, reader, 235, "AUTH PLAIN %s", authPlain)
		return err
	case AuthLogin:
		if _, _, err := sendSMTPCmdCode(conn, reader, 334, "AUTH LOGIN"); err != nil {
			return err
		}
		u64 := base64.StdEncoding.EncodeToString([]byte(c.opts.Username))
		if _, _, err := sendSMTPCmdCode(conn, reader, 334, "%s", u64); err != nil {
			return err
		}
		p64 := base64.StdEncoding.EncodeToString([]byte(c.opts.Password))
		_, _, err := sendSMTPCmdCode(conn, reader, 235, "%s", p64)
		return err
	case AuthCRAMMD5:
		_, resp, err := sendSMTPCmdCode(conn, reader, 334, "AUTH CRAM-MD5")
		if err != nil {
			return err
		}
		chalB64 := strings.TrimSpace(strings.TrimPrefix(resp, "334"))
		chalBytes, decErr := base64.StdEncoding.DecodeString(chalB64)
		if decErr != nil {
			return fmt.Errorf("%w: invalid CRAM-MD5 challenge: %v", ErrSMTPDeliveryFailed, decErr)
		}
		mac := hmac.New(md5.New, []byte(c.opts.Password))
		_, _ = mac.Write(chalBytes)
		digestHex := hex.EncodeToString(mac.Sum(nil))
		token := base64.StdEncoding.EncodeToString([]byte(c.opts.Username + " " + digestHex))
		_, _, err = sendSMTPCmdCode(conn, reader, 235, "%s", token)
		return err
	default:
		return fmt.Errorf("%w: unsupported auth mechanism %q", ErrSMTPDeliveryFailed, mech)
	}
}

func sendEHLO(conn net.Conn, r *bufio.Reader, heloHost string) (map[string]string, error) {
	if _, err := fmt.Fprintf(conn, "EHLO %s\r\n", heloHost); err != nil {
		return nil, fmt.Errorf("%w: send EHLO: %v", ErrSMTPDeliveryFailed, err)
	}
	exts := make(map[string]string)
	var fullResp strings.Builder
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, fmt.Errorf("%w: read EHLO response: %v", ErrSMTPDeliveryFailed, err)
		}
		trimmed := strings.TrimSpace(line)
		fullResp.WriteString(trimmed)
		if len(trimmed) >= 4 {
			rest := strings.TrimSpace(trimmed[4:])
			parts := strings.SplitN(rest, " ", 2)
			key := strings.ToUpper(parts[0])
			val := ""
			if len(parts) > 1 {
				val = parts[1]
			}
			exts[key] = val
		}
		if len(line) >= 4 && line[3] == '-' {
			fullResp.WriteString("; ")
			continue
		}
		break
	}
	respStr := fullResp.String()
	if !strings.HasPrefix(respStr, "250") {
		return nil, fmt.Errorf("%w: expected 250 from EHLO, got %q", ErrSMTPDeliveryFailed, respStr)
	}
	return exts, nil
}

var singleDotByte = [1]byte{'.'}

type dotStuffingWriter struct {
	w         io.Writer
	atLineBeg bool
	lastCR    bool
	lastLF    bool
}

// NewDotStuffingWriter returns an RFC 5321 dot-stuffing io.WriteCloser that escapes leading '.'
// bytes at the start of any line and writes the terminating ".\r\n" sequence on Close.
func NewDotStuffingWriter(w io.Writer) io.WriteCloser {
	return newDotStuffingWriter(w)
}

func newDotStuffingWriter(w io.Writer) *dotStuffingWriter {
	return &dotStuffingWriter{w: w, atLineBeg: true, lastLF: true}
}

func (d *dotStuffingWriter) Write(p []byte) (int, error) {
	total := 0
	start := 0
	for i := 0; i < len(p); i++ {
		b := p[i]
		if d.atLineBeg && b == '.' {
			if i > start {
				n, err := d.w.Write(p[start:i])
				total += n
				if err != nil {
					return total, err
				}
			}
			if _, err := d.w.Write(singleDotByte[:]); err != nil {
				return total, err
			}
			start = i
		}
		if b == '\n' {
			d.atLineBeg = true
			d.lastLF = true
			d.lastCR = false
		} else if b == '\r' {
			d.lastCR = true
			d.atLineBeg = false
			d.lastLF = false
		} else {
			d.atLineBeg = false
			d.lastCR = false
			d.lastLF = false
		}
	}
	if start < len(p) {
		n, err := d.w.Write(p[start:])
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

func (d *dotStuffingWriter) Close() error {
	if !d.lastLF {
		if _, err := d.w.Write([]byte("\r\n")); err != nil {
			return err
		}
	}
	_, err := d.w.Write([]byte(".\r\n"))
	return err
}

func sendSMTPCmdCode(conn net.Conn, r *bufio.Reader, wantCode int, format string, args ...any) (int, string, error) {
	cmd := fmt.Sprintf(format, args...)
	if _, err := fmt.Fprintf(conn, "%s\r\n", cmd); err != nil {
		return 0, "", fmt.Errorf("%w: send %s: %v", ErrSMTPDeliveryFailed, strings.Split(cmd, " ")[0], err)
	}
	return expectSMTPCodeDetailed(r, wantCode)
}

func expectSMTPCodeDetailed(r *bufio.Reader, wantCode int) (int, string, error) {
	var fullResp strings.Builder
	var code int
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return 0, fullResp.String(), fmt.Errorf("%w: read response: %v", ErrSMTPDeliveryFailed, err)
		}
		trimmed := strings.TrimSpace(line)
		if len(trimmed) >= 3 && code == 0 {
			if parsed, perr := strconv.Atoi(trimmed[:3]); perr == nil {
				code = parsed
			}
		}
		fullResp.WriteString(trimmed)
		if len(line) >= 4 && line[3] == '-' {
			fullResp.WriteString("; ")
			continue
		}
		break
	}
	respStr := fullResp.String()
	if code != wantCode {
		return code, respStr, fmt.Errorf("%w: expected %03d, got %q", ErrSMTPDeliveryFailed, wantCode, respStr)
	}
	return code, respStr, nil
}

func classifySMTPCode(code int) FailureClassification {
	switch {
	case code >= 200 && code < 400:
		return FailureNone
	case code >= 400 && code < 500:
		return FailureTransient4xx
	case code >= 500 && code < 600:
		return FailurePermanent5xx
	default:
		return FailureNetwork
	}
}

func extractEnhancedCode(resp string) string {
	fields := strings.Fields(resp)
	for _, f := range fields {
		if len(f) >= 5 && (f[0] == '2' || f[0] == '4' || f[0] == '5') && f[1] == '.' {
			parts := strings.Split(f, ".")
			if len(parts) == 3 {
				return f
			}
		}
	}
	return ""
}

// ============================================================================
// Controlled Local ESMTP Protocol Server Fixture (TestSMTPServer)
// ============================================================================

// ReceivedMail represents a complete email message captured by TestSMTPServer.
type ReceivedMail struct {
	From       string
	Recipients []string
	RawData    string
	TLSActive  bool
	AuthUser   string
	ReceivedAt time.Time
}

type recipientRule struct {
	code int
	msg  string
}

// TestSMTPServer is a real local TCP/TLS ESMTP protocol server fixture for deterministic testing
// and local development without external mail provider dependencies.
type TestSMTPServer struct {
	listener       net.Listener
	tlsConfig      *tls.Config
	clientCertPool *x509.CertPool
	mu             sync.Mutex
	messages       []ReceivedMail
	rcptRules      map[string]recipientRule
	failNext       bool
	failNextCode   int
	dropAfterData  bool
	maxSizeBytes   int64
	closed         bool
	wg             sync.WaitGroup
}

// NewTestSMTPServer starts a local TCP ESMTP listener on 127.0.0.1:0 with ephemeral self-signed STARTTLS support.
func NewTestSMTPServer() (*TestSMTPServer, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	tlsCfg, pool, _ := generateSelfSignedLocalTLS()
	s := &TestSMTPServer{
		listener:       ln,
		tlsConfig:      tlsCfg,
		clientCertPool: pool,
		rcptRules:      make(map[string]recipientRule),
	}
	s.wg.Add(1)
	go s.acceptLoop()
	return s, nil
}

func generateSelfSignedLocalTLS() (*tls.Config, *x509.CertPool, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost", "rawgo.local"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		return nil, nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, err
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	tlsCert := tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  priv,
	}
	return &tls.Config{
		Certificates: []tls.Certificate{tlsCert},
		MinVersion:   tls.VersionTLS12,
	}, pool, nil
}

// ClientTLSConfig returns a *tls.Config trusting this TestSMTPServer's ephemeral certificate.
func (s *TestSMTPServer) ClientTLSConfig() *tls.Config {
	return &tls.Config{
		RootCAs:    s.clientCertPool,
		ServerName: "127.0.0.1",
		MinVersion: tls.VersionTLS12,
	}
}

// Addr returns the host:port address of the listening SMTP server.
func (s *TestSMTPServer) Addr() string {
	return s.listener.Addr().String()
}

// SetFailNext configures the server to reject the next DATA command with a 554 error.
func (s *TestSMTPServer) SetFailNext(fail bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failNext = fail
	s.failNextCode = 554
}

// SetFailNextWithCode configures the server to reject the next DATA command with a specific SMTP code (e.g., 451 or 554).
func (s *TestSMTPServer) SetFailNextWithCode(code int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failNext = true
	s.failNextCode = code
}

// SetDropAfterDataNext simulates an abrupt TCP disconnect immediately after receiving `.\r\n` (testing ambiguous post-DATA outcomes).
func (s *TestSMTPServer) SetDropAfterDataNext(drop bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropAfterData = drop
}

// SetMaxSizeBytes configures the ESMTP SIZE limit advertised and enforced by TestSMTPServer.
func (s *TestSMTPServer) SetMaxSizeBytes(maxBytes int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.maxSizeBytes = maxBytes
}

// SetRecipientStatus configures a custom SMTP status code and message for a specific recipient address on `RCPT TO`.
func (s *TestSMTPServer) SetRecipientStatus(address string, code int, message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rcptRules[strings.ToLower(strings.TrimSpace(address))] = recipientRule{code: code, msg: message}
}

// Messages returns a copy of all delivered emails.
func (s *TestSMTPServer) Messages() []ReceivedMail {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ReceivedMail, len(s.messages))
	copy(out, s.messages)
	return out
}

// Close stops accepting connections and waits for active sessions to finish.
func (s *TestSMTPServer) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	err := s.listener.Close()
	s.wg.Wait()
	return err
}

func (s *TestSMTPServer) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		s.wg.Add(1)
		go func(c net.Conn) {
			defer s.wg.Done()
			s.handleSession(c)
		}(conn)
	}
}

func (s *TestSMTPServer) handleSession(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = fmt.Fprint(conn, "220 rawgo.local ESMTP TestSMTPServer\r\n")

	reader := bufio.NewReader(conn)
	var from string
	var rcpts []string
	var authUser string
	tlsActive := false
	inData := false
	authLoginStep := 0
	authCramStep := false
	var dataBuf strings.Builder

	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		if inData {
			if line == "." {
				inData = false
				s.mu.Lock()
				drop := s.dropAfterData
				s.dropAfterData = false
				shouldFail := s.failNext
				failCode := s.failNextCode
				s.failNext = false
				if drop {
					s.mu.Unlock()
					_ = conn.Close()
					return
				}
				if !shouldFail {
					s.messages = append(s.messages, ReceivedMail{
						From:       from,
						Recipients: append([]string(nil), rcpts...),
						RawData:    dataBuf.String(),
						TLSActive:  tlsActive,
						AuthUser:   authUser,
						ReceivedAt: time.Now().UTC(),
					})
				}
				s.mu.Unlock()
				if shouldFail {
					if failCode == 0 {
						failCode = 554
					}
					_, _ = fmt.Fprintf(conn, "%d Transaction failed (injected failure)\r\n", failCode)
				} else {
					_, _ = fmt.Fprint(conn, "250 2.0.0 OK: queued\r\n")
				}
				dataBuf.Reset()
				continue
			}
			if strings.HasPrefix(line, "..") {
				line = line[1:]
			}
			dataBuf.WriteString(line)
			dataBuf.WriteString("\r\n")
			continue
		}

		if authLoginStep == 1 {
			decoded, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(line))
			authUser = string(decoded)
			authLoginStep = 2
			_, _ = fmt.Fprint(conn, "334 UGFzc3dvcmQ6\r\n")
			continue
		}
		if authLoginStep == 2 {
			authLoginStep = 0
			_, _ = fmt.Fprint(conn, "235 2.7.0 Authentication successful\r\n")
			continue
		}
		if authCramStep {
			authCramStep = false
			decoded, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(line))
			parts := strings.SplitN(string(decoded), " ", 2)
			authUser = parts[0]
			_, _ = fmt.Fprint(conn, "235 2.7.0 Authentication successful\r\n")
			continue
		}

		upper := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(upper, "EHLO ") || strings.HasPrefix(upper, "HELO "):
			s.mu.Lock()
			advSize := s.maxSizeBytes
			s.mu.Unlock()
			if advSize <= 0 {
				advSize = 26214400
			}
			if !tlsActive && s.tlsConfig != nil {
				_, _ = fmt.Fprintf(conn, "250-rawgo.local\r\n250-STARTTLS\r\n250-8BITMIME\r\n250-SIZE %d\r\n250 AUTH PLAIN LOGIN CRAM-MD5\r\n", advSize)
			} else {
				_, _ = fmt.Fprintf(conn, "250-rawgo.local\r\n250-8BITMIME\r\n250-SIZE %d\r\n250 AUTH PLAIN LOGIN CRAM-MD5\r\n", advSize)
			}
		case upper == "STARTTLS":
			if s.tlsConfig == nil || tlsActive {
				_, _ = fmt.Fprint(conn, "454 TLS not available\r\n")
				continue
			}
			_, _ = fmt.Fprint(conn, "220 2.0.0 Ready to start TLS\r\n")
			tlsConn := tls.Server(conn, s.tlsConfig)
			if err := tlsConn.Handshake(); err != nil {
				return
			}
			conn = tlsConn
			reader = bufio.NewReader(conn)
			tlsActive = true
		case strings.HasPrefix(upper, "AUTH PLAIN"):
			b64 := strings.TrimSpace(line[10:])
			if decoded, err := base64.StdEncoding.DecodeString(b64); err == nil {
				parts := bytes.Split(decoded, []byte{0})
				if len(parts) >= 2 {
					authUser = string(parts[1])
				}
			}
			_, _ = fmt.Fprint(conn, "235 2.7.0 Authentication successful\r\n")
		case upper == "AUTH LOGIN":
			authLoginStep = 1
			_, _ = fmt.Fprint(conn, "334 VXNlcm5hbWU6\r\n")
		case upper == "AUTH CRAM-MD5":
			authCramStep = true
			chal := base64.StdEncoding.EncodeToString([]byte("<12345.67890@rawgo.local>"))
			_, _ = fmt.Fprintf(conn, "334 %s\r\n", chal)
		case strings.HasPrefix(upper, "MAIL FROM:"):
			rest := line[10:]
			if sp := strings.IndexByte(rest, '>'); sp >= 0 {
				rest = rest[:sp+1]
			}
			from = extractAngleAddr(rest)
			rcpts = nil
			_, _ = fmt.Fprint(conn, "250 2.1.0 OK\r\n")
		case strings.HasPrefix(upper, "RCPT TO:"):
			rcptAddr := extractAngleAddr(line[8:])
			s.mu.Lock()
			rule, hasRule := s.rcptRules[strings.ToLower(rcptAddr)]
			s.mu.Unlock()
			if hasRule && rule.code >= 400 {
				_, _ = fmt.Fprintf(conn, "%d %s\r\n", rule.code, rule.msg)
				continue
			}
			rcpts = append(rcpts, rcptAddr)
			_, _ = fmt.Fprint(conn, "250 2.1.5 OK\r\n")
		case upper == "DATA":
			if len(rcpts) == 0 {
				_, _ = fmt.Fprint(conn, "503 5.5.1 Error: need RCPT command\r\n")
				continue
			}
			inData = true
			_, _ = fmt.Fprint(conn, "354 End data with <CR><LF>.<CR><LF>\r\n")
		case upper == "RSET":
			from = ""
			rcpts = nil
			dataBuf.Reset()
			_, _ = fmt.Fprint(conn, "250 2.0.0 Reset OK\r\n")
		case upper == "NOOP":
			_, _ = fmt.Fprint(conn, "250 2.0.0 OK\r\n")
		case upper == "QUIT":
			_, _ = fmt.Fprint(conn, "221 2.0.0 Bye\r\n")
			return
		default:
			_, _ = fmt.Fprint(conn, "500 Unrecognized command\r\n")
		}
	}
}

func extractAngleAddr(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "<")
	s = strings.TrimSuffix(s, ">")
	return s
}
