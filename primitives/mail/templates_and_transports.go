package mail

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	htmltemplate "html/template"
	"os"
	"path/filepath"
	"strings"
	"sync"
	texttemplate "text/template"
	"time"
)

// ============================================================================
// Pluggable Transport Contract & Memory / File / Failover Transports
// ============================================================================

// Transport defines the standard delivery contract for outbound email messages.
type Transport interface {
	SendMessage(ctx context.Context, msg *Message) (*SendReceipt, error)
}

// CapturedMessage stores a message and its delivery receipt inside a MemoryTransport.
type CapturedMessage struct {
	Message Message     `json:"message"`
	RawMIME string      `json:"raw_mime"`
	Receipt SendReceipt `json:"receipt"`
}

// MemoryTransport captures outbound emails in memory for deterministic testing,
// staging environments, and local previewing without opening network connections.
type MemoryTransport struct {
	mu       sync.RWMutex
	messages []CapturedMessage
	failErr  error
}

// NewMemoryTransport creates an in-memory capture Transport.
func NewMemoryTransport() *MemoryTransport {
	return &MemoryTransport{}
}

// SetFailError configures MemoryTransport to return err on subsequent sends (or nil to succeed).
func (mt *MemoryTransport) SetFailError(err error) {
	mt.mu.Lock()
	mt.failErr = err
	mt.mu.Unlock()
}

// SendMessage validates, renders, and captures msg in memory.
func (mt *MemoryTransport) SendMessage(ctx context.Context, msg *Message) (*SendReceipt, error) {
	started := time.Now()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	envFrom, rcpts, err := msg.Validate()
	if err != nil {
		return nil, err
	}
	raw, err := msg.Bytes()
	if err != nil {
		return nil, err
	}
	mt.mu.Lock()
	defer mt.mu.Unlock()
	if mt.failErr != nil {
		return nil, mt.failErr
	}
	msgID := msg.MessageID
	if msgID == "" {
		for _, p := range parseRawHeaderLines(raw) {
			if strings.EqualFold(p.name, "Message-ID") {
				msgID = p.value
				break
			}
		}
	}
	outcomes := make([]RecipientOutcome, len(rcpts))
	for i, r := range rcpts {
		outcomes[i] = RecipientOutcome{
			Address:        r,
			Accepted:       true,
			SMTPCode:       250,
			EnhancedCode:   "2.1.5",
			Response:       "250 2.1.5 OK (MemoryTransport)",
			Classification: FailureNone,
		}
	}
	receipt := SendReceipt{
		MessageID:          msgID,
		EnvelopeFrom:       envFrom,
		AcceptedRecipients: append([]string(nil), rcpts...),
		RecipientOutcomes:  outcomes,
		Status:             StatusRelayAccepted,
		Classification:     FailureNone,
		SMTPCode:           250,
		ServerResponse:     "250 2.0.0 OK: captured in memory",
		Duration:           time.Since(started),
		Timestamp:          started.UTC(),
	}
	mt.messages = append(mt.messages, CapturedMessage{
		Message: *msg,
		RawMIME: string(raw),
		Receipt: receipt,
	})
	return &receipt, nil
}

// SentMessages returns a copy of all captured messages.
func (mt *MemoryTransport) SentMessages() []CapturedMessage {
	mt.mu.RLock()
	defer mt.mu.RUnlock()
	out := make([]CapturedMessage, len(mt.messages))
	copy(out, mt.messages)
	return out
}

// Clear removes all captured messages from the MemoryTransport.
func (mt *MemoryTransport) Clear() {
	mt.mu.Lock()
	mt.messages = nil
	mt.mu.Unlock()
}

// FileTransport writes outbound messages to a local directory as `.eml` (RFC 5322)
// and `.json` (envelope receipt) files for local development inspection.
type FileTransport struct {
	mu  sync.Mutex
	dir string
}

// NewFileTransport initializes a FileTransport rooted at dir.
func NewFileTransport(dir string) (*FileTransport, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("mail: FileTransport directory is required")
	}
	absDir, err := filepath.Abs(filepath.Clean(dir))
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(absDir, 0o700); err != nil {
		return nil, err
	}
	return &FileTransport{dir: absDir}, nil
}

// SendMessage validates and writes msg as `<timestamp>_<rand>.eml` and `<timestamp>_<rand>.json`.
func (ft *FileTransport) SendMessage(ctx context.Context, msg *Message) (*SendReceipt, error) {
	started := time.Now()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	envFrom, rcpts, err := msg.Validate()
	if err != nil {
		return nil, err
	}
	raw, err := msg.Bytes()
	if err != nil {
		return nil, err
	}

	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	baseName := fmt.Sprintf("%d_%s", started.UTC().UnixNano(), hex.EncodeToString(rnd[:]))
	emlPath := filepath.Join(ft.dir, baseName+".eml")
	jsonPath := filepath.Join(ft.dir, baseName+".json")

	ft.mu.Lock()
	defer ft.mu.Unlock()

	if err := writeFileAtomic(emlPath, raw); err != nil {
		return nil, err
	}
	msgID := msg.MessageID
	if msgID == "" {
		for _, p := range parseRawHeaderLines(raw) {
			if strings.EqualFold(p.name, "Message-ID") {
				msgID = p.value
				break
			}
		}
	}
	receipt := SendReceipt{
		MessageID:          msgID,
		EnvelopeFrom:       envFrom,
		AcceptedRecipients: append([]string(nil), rcpts...),
		Status:             StatusRelayAccepted,
		Classification:     FailureNone,
		SMTPCode:           250,
		ServerResponse:     "250 2.0.0 OK: written to " + baseName + ".eml",
		Duration:           time.Since(started),
		Timestamp:          started.UTC(),
	}
	metaBytes, err := json.MarshalIndent(receipt, "", "  ")
	if err == nil {
		_ = writeFileAtomic(jsonPath, metaBytes)
	}
	return &receipt, nil
}

func writeFileAtomic(targetPath string, data []byte) error {
	tmp := targetPath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, targetPath)
}

// FailoverTransport wraps a primary Transport and one or more fallback Transports.
// If a transport fails with a transient 4xx or network error, FailoverTransport automatically
// attempts the next transport in the chain. Validation errors and permanent 5xx errors are
// returned immediately without failing over.
type FailoverTransport struct {
	transports []Transport
}

// NewFailoverTransport constructs a FailoverTransport from primary and fallbacks.
func NewFailoverTransport(primary Transport, fallbacks ...Transport) (*FailoverTransport, error) {
	var all []Transport
	if primary != nil {
		all = append(all, primary)
	}
	for _, fb := range fallbacks {
		if fb != nil {
			all = append(all, fb)
		}
	}
	if len(all) == 0 {
		return nil, errors.New("mail: FailoverTransport requires at least one transport")
	}
	return &FailoverTransport{transports: all}, nil
}

// SendMessage attempts delivery across the transport chain.
func (ft *FailoverTransport) SendMessage(ctx context.Context, msg *Message) (*SendReceipt, error) {
	var lastReceipt *SendReceipt
	var lastErr error
	for i, tr := range ft.transports {
		if err := ctx.Err(); err != nil {
			return lastReceipt, err
		}
		receipt, err := tr.SendMessage(ctx, msg)
		if err == nil {
			return receipt, nil
		}
		lastReceipt = receipt
		lastErr = err
		// Do not failover on message validation, header injection, or ambiguous post-DATA state
		if errors.Is(err, ErrHeaderInjection) || errors.Is(err, ErrInvalidMessage) || errors.Is(err, ErrMessageTooLarge) {
			return receipt, err
		}
		if receipt != nil && (receipt.AmbiguousPostData || receipt.Classification == FailurePermanent5xx || receipt.Status == StatusPartiallyAccepted) {
			return receipt, err
		}
		_ = i
	}
	return lastReceipt, lastErr
}

// ============================================================================
// Reusable Template Engine & Browser Preview Renderer
// ============================================================================

// TemplateSpec defines a named email template with Subject, Text, and HTML templates.
type TemplateSpec struct {
	Name            string
	SubjectTemplate string
	TextTemplate    string
	HTMLTemplate    string
}

type compiledTemplate struct {
	name    string
	subject *texttemplate.Template
	text    *texttemplate.Template
	html    *htmltemplate.Template
}

// TemplateRegistry manages pre-compiled, reusable email templates with contextual HTML auto-escaping
// as well as localized Markdown templates and translation catalogs.
type TemplateRegistry struct {
	mu                sync.RWMutex
	templates         map[string]*compiledTemplate
	markdownTemplates map[string]map[string]*compiledMarkdownTemplate
	catalog           *MailCatalog
}

// NewTemplateRegistry creates a thread-safe TemplateRegistry.
func NewTemplateRegistry() *TemplateRegistry {
	return &TemplateRegistry{
		templates:         make(map[string]*compiledTemplate),
		markdownTemplates: make(map[string]map[string]*compiledMarkdownTemplate),
	}
}

// Register compiles and stores spec in the registry.
func (tr *TemplateRegistry) Register(spec TemplateSpec) error {
	name := strings.TrimSpace(spec.Name)
	if name == "" {
		return errors.New("mail: TemplateSpec.Name is required")
	}
	if strings.TrimSpace(spec.SubjectTemplate) == "" {
		return errors.New("mail: TemplateSpec.SubjectTemplate is required")
	}
	if strings.TrimSpace(spec.TextTemplate) == "" && strings.TrimSpace(spec.HTMLTemplate) == "" {
		return errors.New("mail: TemplateSpec requires TextTemplate or HTMLTemplate")
	}

	subjTmpl, err := texttemplate.New(name + "_subject").Parse(spec.SubjectTemplate)
	if err != nil {
		return fmt.Errorf("mail: parse subject template %q: %w", name, err)
	}
	ct := &compiledTemplate{
		name:    name,
		subject: subjTmpl,
	}
	if strings.TrimSpace(spec.TextTemplate) != "" {
		txtTmpl, err := texttemplate.New(name + "_text").Parse(spec.TextTemplate)
		if err != nil {
			return fmt.Errorf("mail: parse text template %q: %w", name, err)
		}
		ct.text = txtTmpl
	}
	if strings.TrimSpace(spec.HTMLTemplate) != "" {
		hTmpl, err := htmltemplate.New(name + "_html").Parse(spec.HTMLTemplate)
		if err != nil {
			return fmt.Errorf("mail: parse html template %q: %w", name, err)
		}
		ct.html = hTmpl
	}

	tr.mu.Lock()
	tr.templates[name] = ct
	tr.mu.Unlock()
	return nil
}

// Render populates base with the rendered Subject, TextBody, and HTMLBody from templateName using data.
// If the template only defines an HTMLTemplate, TextBody is automatically synthesized from the rendered HTML.
func (tr *TemplateRegistry) Render(templateName string, base Message, data any) (Message, error) {
	tr.mu.RLock()
	ct, ok := tr.templates[strings.TrimSpace(templateName)]
	tr.mu.RUnlock()
	if !ok {
		return Message{}, fmt.Errorf("mail: unknown template %q", templateName)
	}

	var subjBuf bytes.Buffer
	if err := ct.subject.Execute(&subjBuf, data); err != nil {
		return Message{}, fmt.Errorf("mail: execute subject template %q: %w", templateName, err)
	}
	out := base
	out.Subject = strings.TrimSpace(subjBuf.String())

	if ct.html != nil {
		var htmlBuf bytes.Buffer
		if err := ct.html.Execute(&htmlBuf, data); err != nil {
			return Message{}, fmt.Errorf("mail: execute html template %q: %w", templateName, err)
		}
		out.HTMLBody = htmlBuf.String()
	}
	if ct.text != nil {
		var txtBuf bytes.Buffer
		if err := ct.text.Execute(&txtBuf, data); err != nil {
			return Message{}, fmt.Errorf("mail: execute text template %q: %w", templateName, err)
		}
		out.TextBody = txtBuf.String()
	} else if out.TextBody == "" && out.HTMLBody != "" {
		out.TextBody = GeneratePlainTextFromHTML(out.HTMLBody)
	}
	return out, nil
}

// RenderPreviewHTML renders a self-contained developer preview HTML document showing the message's
// SMTP envelope, RFC 5322 headers, plain-text body, HTML body, and attachment metadata.
func RenderPreviewHTML(msg Message) (string, error) {
	envFrom, rcpts, err := msg.Validate()
	if err != nil {
		return "", err
	}
	textBody := msg.TextBody
	if textBody == "" && msg.HTMLBody != "" {
		textBody = GeneratePlainTextFromHTML(msg.HTMLBody)
	}
	var b strings.Builder
	b.WriteString("<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\">")
	b.WriteString("<title>Mail Preview: " + html.EscapeString(msg.Subject) + "</title>")
	b.WriteString("<style>body{font-family:system-ui,sans-serif;margin:24px;color:#111}table{border-collapse:collapse;width:100%;margin-bottom:16px}th,td{text-align:left;padding:6px 10px;border-bottom:1px solid #ddd}pre{background:#f6f8fa;padding:12px;border-radius:6px;white-space:pre-wrap}.frame{border:1px solid #ccc;border-radius:6px;padding:16px;margin-top:8px}</style>")
	b.WriteString("</head><body>")
	b.WriteString("<h1>" + html.EscapeString(msg.Subject) + "</h1>")
	b.WriteString("<table>")
	fmt.Fprintf(&b, "<tr><th>Envelope MAIL FROM</th><td>%s</td></tr>", html.EscapeString(envFrom))
	fmt.Fprintf(&b, "<tr><th>Envelope RCPT TO</th><td>%s</td></tr>", html.EscapeString(strings.Join(rcpts, ", ")))
	fmt.Fprintf(&b, "<tr><th>From Header</th><td>%s</td></tr>", html.EscapeString(msg.From))
	fmt.Fprintf(&b, "<tr><th>To Header</th><td>%s</td></tr>", html.EscapeString(strings.Join(msg.To, ", ")))
	if len(msg.Cc) > 0 {
		fmt.Fprintf(&b, "<tr><th>Cc Header</th><td>%s</td></tr>", html.EscapeString(strings.Join(msg.Cc, ", ")))
	}
	if len(msg.Attachments) > 0 {
		var names []string
		for _, a := range msg.Attachments {
			names = append(names, fmt.Sprintf("%s (%d bytes)", a.Filename, len(a.Data)))
		}
		fmt.Fprintf(&b, "<tr><th>Attachments</th><td>%s</td></tr>", html.EscapeString(strings.Join(names, ", ")))
	}
	b.WriteString("</table>")
	if msg.HTMLBody != "" {
		b.WriteString("<h2>HTML Body</h2><div class=\"frame\">" + msg.HTMLBody + "</div>")
	}
	if textBody != "" {
		b.WriteString("<h2>Plain Text Body</h2><pre>" + html.EscapeString(textBody) + "</pre>")
	}
	b.WriteString("</body></html>")
	return b.String(), nil
}

// ============================================================================
// Practical Transactional Email Workflow Builders
// ============================================================================

// VerificationEmailParams holds inputs for a transactional email verification workflow.
// Authentication token generation and expiration ownership remain in the application or auth primitive.
type VerificationEmailParams struct {
	AppName         string
	From            string
	To              string
	RecipientName   string
	VerificationURL string
	VerificationPin string
	ExpiresIn       time.Duration
	IdempotencyKey  string
}

// ComposeVerificationEmail constructs a multipart (HTML + Text) verification email message.
func ComposeVerificationEmail(p VerificationEmailParams) (Message, error) {
	appName := strings.TrimSpace(p.AppName)
	if appName == "" {
		appName = "RawGo"
	}
	name := strings.TrimSpace(p.RecipientName)
	if name == "" {
		name = "there"
	}
	expStr := "15 minutes"
	if p.ExpiresIn > 0 {
		expStr = p.ExpiresIn.Round(time.Minute).String()
	}

	escApp := html.EscapeString(appName)
	escName := html.EscapeString(name)
	escURL := html.EscapeString(p.VerificationURL)
	escPin := html.EscapeString(p.VerificationPin)

	var htmlBuf strings.Builder
	fmt.Fprintf(&htmlBuf, "<!DOCTYPE html><html><body><h2>Verify your %s email address</h2>", escApp)
	fmt.Fprintf(&htmlBuf, "<p>Hello %s,</p><p>Please confirm your email address within %s.</p>", escName, html.EscapeString(expStr))
	if escURL != "" {
		fmt.Fprintf(&htmlBuf, "<p><a href=%q>Verify Email Address</a></p>", escURL)
	}
	if escPin != "" {
		fmt.Fprintf(&htmlBuf, "<p>Verification code: <strong>%s</strong></p>", escPin)
	}
	htmlBuf.WriteString("</body></html>")

	var txtBuf strings.Builder
	fmt.Fprintf(&txtBuf, "Verify your %s email address\n\nHello %s,\n\nPlease confirm your email address within %s.\n", appName, name, expStr)
	if p.VerificationURL != "" {
		fmt.Fprintf(&txtBuf, "Verification Link: %s\n", p.VerificationURL)
	}
	if p.VerificationPin != "" {
		fmt.Fprintf(&txtBuf, "Verification Code: %s\n", p.VerificationPin)
	}

	msg := Message{
		From:           p.From,
		To:             []string{p.To},
		Subject:        fmt.Sprintf("[%s] Verify your email address", appName),
		TextBody:       txtBuf.String(),
		HTMLBody:       htmlBuf.String(),
		Priority:       PriorityHigh,
		IdempotencyKey: p.IdempotencyKey,
	}
	if _, _, err := msg.Validate(); err != nil {
		return Message{}, err
	}
	return msg, nil
}

// PasswordResetEmailParams holds inputs for a password-reset email workflow.
type PasswordResetEmailParams struct {
	AppName        string
	From           string
	To             string
	RecipientName  string
	ResetURL       string
	ExpiresIn      time.Duration
	RequestIP      string
	IdempotencyKey string
}

// ComposePasswordResetEmail constructs a multipart (HTML + Text) password-reset email message.
func ComposePasswordResetEmail(p PasswordResetEmailParams) (Message, error) {
	appName := strings.TrimSpace(p.AppName)
	if appName == "" {
		appName = "RawGo"
	}
	name := strings.TrimSpace(p.RecipientName)
	if name == "" {
		name = "there"
	}
	expStr := "30 minutes"
	if p.ExpiresIn > 0 {
		expStr = p.ExpiresIn.Round(time.Minute).String()
	}

	htmlBody := fmt.Sprintf(
		"<!DOCTYPE html><html><body><h2>Reset your %s password</h2><p>Hello %s,</p><p>A password reset was requested (IP: %s). This link expires in %s:</p><p><a href=%q>Reset Password</a></p><p>If you did not request this, you can safely ignore this email.</p></body></html>",
		html.EscapeString(appName),
		html.EscapeString(name),
		html.EscapeString(p.RequestIP),
		html.EscapeString(expStr),
		html.EscapeString(p.ResetURL),
	)
	textBody := fmt.Sprintf(
		"Reset your %s password\n\nHello %s,\n\nA password reset was requested (IP: %s). This link expires in %s:\n%s\n\nIf you did not request this, you can safely ignore this email.\n",
		appName, name, p.RequestIP, expStr, p.ResetURL,
	)

	msg := Message{
		From:           p.From,
		To:             []string{p.To},
		Subject:        fmt.Sprintf("[%s] Password reset instructions", appName),
		TextBody:       textBody,
		HTMLBody:       htmlBody,
		Priority:       PriorityHigh,
		IdempotencyKey: p.IdempotencyKey,
	}
	if _, _, err := msg.Validate(); err != nil {
		return Message{}, err
	}
	return msg, nil
}

// ReceiptItem represents a single line item on a transactional receipt email.
type ReceiptItem struct {
	Description string
	Quantity    int
	Amount      string
}

// TransactionalReceiptParams holds inputs for an order/invoice receipt email.
type TransactionalReceiptParams struct {
	AppName        string
	From           string
	To             string
	CustomerName   string
	InvoiceNumber  string
	TotalAmount    string
	Currency       string
	Items          []ReceiptItem
	PDFInvoice     []byte
	IdempotencyKey string
}

// ComposeTransactionalReceipt constructs a multipart receipt email with an optional PDF attachment.
func ComposeTransactionalReceipt(p TransactionalReceiptParams) (Message, error) {
	appName := strings.TrimSpace(p.AppName)
	if appName == "" {
		appName = "RawGo"
	}
	var htmlRows strings.Builder
	var txtRows strings.Builder
	for _, it := range p.Items {
		fmt.Fprintf(&htmlRows, "<tr><td>%s</td><td>%d</td><td>%s</td></tr>",
			html.EscapeString(it.Description), it.Quantity, html.EscapeString(it.Amount))
		fmt.Fprintf(&txtRows, "- %s (x%d): %s\n", it.Description, it.Quantity, it.Amount)
	}
	htmlBody := fmt.Sprintf(
		"<!DOCTYPE html><html><body><h2>Receipt %s from %s</h2><p>Customer: %s</p><table><thead><tr><th>Item</th><th>Qty</th><th>Amount</th></tr></thead><tbody>%s</tbody></table><p><strong>Total: %s %s</strong></p></body></html>",
		html.EscapeString(p.InvoiceNumber),
		html.EscapeString(appName),
		html.EscapeString(p.CustomerName),
		htmlRows.String(),
		html.EscapeString(p.TotalAmount),
		html.EscapeString(p.Currency),
	)
	textBody := fmt.Sprintf(
		"Receipt %s from %s\nCustomer: %s\n\nItems:\n%s\nTotal: %s %s\n",
		p.InvoiceNumber, appName, p.CustomerName, txtRows.String(), p.TotalAmount, p.Currency,
	)

	msg := Message{
		From:           p.From,
		To:             []string{p.To},
		Subject:        fmt.Sprintf("[%s] Receipt for Invoice %s", appName, p.InvoiceNumber),
		TextBody:       textBody,
		HTMLBody:       htmlBody,
		IdempotencyKey: p.IdempotencyKey,
	}
	if len(p.PDFInvoice) > 0 {
		msg.Attachments = []Attachment{
			{
				Filename:    "invoice-" + sanitizeTokenForFilename(p.InvoiceNumber) + ".pdf",
				ContentType: "application/pdf",
				Data:        p.PDFInvoice,
			},
		}
	}
	if _, _, err := msg.Validate(); err != nil {
		return Message{}, err
	}
	return msg, nil
}

func sanitizeTokenForFilename(s string) string {
	var out strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			out.WriteRune(r)
		}
	}
	if out.Len() == 0 {
		return "receipt"
	}
	return out.String()
}
