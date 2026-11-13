package mail_test

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/mail"
)

func TestCompositionEnvelopeSeparationBccPrivacyInlineCIDAndTemplates(t *testing.T) {
	reg := mail.NewTemplateRegistry()
	if err := reg.Register(mail.TemplateSpec{
		Name:            "welcome",
		SubjectTemplate: "Welcome to {{.App}}, {{.User}}!",
		HTMLTemplate:    "<h1>Hello {{.User}}</h1><p>Welcome to <strong>{{.App}}</strong>.</p><img src=\"cid:logo@rawgo.local\">",
	}); err != nil {
		t.Fatalf("Register template: %v", err)
	}

	base := mail.Message{
		From:                "RawGo Team <noreply@rawgo.local>",
		EnvelopeFrom:        "bounces+welcome@rawgo.local",
		To:                  []string{"Alice Smith <alice@example.org>"},
		Cc:                  []string{"team@example.org"},
		Bcc:                 []string{"audit-vault@example.org"},
		UnsubscribeURL:      "https://rawgo.local/unsubscribe?u=123",
		OneClickUnsubscribe: true,
		InlineResources: []mail.InlineResource{
			{
				ContentID:   "logo@rawgo.local",
				Filename:    "logo.png",
				ContentType: "image/png",
				Data:        []byte("\x89PNG\r\n\x1a\nfake-png"),
			},
		},
		Attachments: []mail.Attachment{
			{
				Filename:    "guide.txt",
				ContentType: "text/plain",
				Reader:      strings.NewReader("RawGo Quickstart Guide\nLine 2"),
			},
		},
	}

	msg, err := reg.Render("welcome", base, map[string]string{
		"App":  "RawGo Cloud",
		"User": "Alice <script>",
	})
	if err != nil {
		t.Fatalf("Render template: %v", err)
	}
	// Verify contextual HTML escaping and auto-generated plain text fallback
	if strings.Contains(msg.HTMLBody, "<script>") {
		t.Fatalf("expected HTML template to escape <script>, got %s", msg.HTMLBody)
	}
	if !strings.Contains(msg.TextBody, "Welcome to RawGo Cloud.") {
		t.Fatalf("expected auto-generated plain text fallback, got %q", msg.TextBody)
	}

	envFrom, rcpts, err := msg.Validate()
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if envFrom != "bounces+welcome@rawgo.local" {
		t.Fatalf("expected EnvelopeFrom override, got %q", envFrom)
	}
	if len(rcpts) != 3 {
		t.Fatalf("expected 3 envelope recipients (To + Cc + Bcc), got %v", rcpts)
	}

	rawBytes, err := msg.Bytes()
	if err != nil {
		t.Fatalf("Bytes: %v", err)
	}
	rawStr := string(rawBytes)
	// Bcc must NEVER appear in rendered RFC 5322 headers
	if strings.Contains(rawStr, "audit-vault@example.org") || strings.Contains(strings.ToLower(rawStr), "\nbcc:") {
		t.Fatalf("Bcc address leaked into rendered headers:\n%s", rawStr)
	}
	if !strings.Contains(rawStr, "List-Unsubscribe-Post: List-Unsubscribe=One-Click") {
		t.Fatalf("missing RFC 8058 List-Unsubscribe-Post header")
	}
	if !strings.Contains(rawStr, "Content-ID: <logo@rawgo.local>") {
		t.Fatalf("missing inline Content-ID header")
	}

	// Verify Preview HTML & Workflow Builders
	preview, err := mail.RenderPreviewHTML(msg)
	if err != nil || !strings.Contains(preview, "bounces+welcome@rawgo.local") {
		t.Fatalf("RenderPreviewHTML failed: err=%v", err)
	}
	if _, err := mail.ComposeVerificationEmail(mail.VerificationEmailParams{
		AppName:         "RawGo",
		From:            "auth@rawgo.local",
		To:              "alice@example.org",
		RecipientName:   "Alice",
		VerificationURL: "https://rawgo.local/verify?t=abc",
		VerificationPin: "482910",
	}); err != nil {
		t.Fatalf("ComposeVerificationEmail: %v", err)
	}
	if _, err := mail.ComposePasswordResetEmail(mail.PasswordResetEmailParams{
		AppName:  "RawGo",
		From:     "auth@rawgo.local",
		To:       "alice@example.org",
		ResetURL: "https://rawgo.local/reset?t=xyz",
	}); err != nil {
		t.Fatalf("ComposePasswordResetEmail: %v", err)
	}
	if _, err := mail.ComposeTransactionalReceipt(mail.TransactionalReceiptParams{
		AppName:       "RawGo",
		From:          "billing@rawgo.local",
		To:            "alice@example.org",
		CustomerName:  "Alice",
		InvoiceNumber: "INV-2026-001",
		TotalAmount:   "99.00",
		Currency:      "USD",
		Items:         []mail.ReceiptItem{{Description: "Pro Plan", Quantity: 1, Amount: "$99.00"}},
		PDFInvoice:    []byte("%PDF-1.4 mock"),
	}); err != nil {
		t.Fatalf("ComposeTransactionalReceipt: %v", err)
	}
}

func TestDKIMSigningAndVerificationEd25519AndRSA(t *testing.T) {
	msg := mail.Message{
		From:     "RawGo Mailer <mailer@rawgo.local>",
		To:       []string{"alice@example.org"},
		Subject:  "DKIM Cryptographic Authenticity Check",
		TextBody: "Signed body payload with trailing spaces.   \r\n\r\n",
	}
	raw, err := msg.Bytes()
	if err != nil {
		t.Fatalf("msg.Bytes: %v", err)
	}

	// 1. Ed25519-SHA256 DKIM Sign & Verify
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	signedEd, err := mail.SignDKIM(raw, mail.DKIMConfig{
		Domain:     "rawgo.local",
		Selector:   "ed2026",
		PrivateKey: edPriv,
	})
	if err != nil {
		t.Fatalf("SignDKIM ed25519: %v", err)
	}
	resEd, err := mail.VerifyDKIM(signedEd, func(domain, selector string) (crypto.PublicKey, error) {
		if domain == "rawgo.local" && selector == "ed2026" {
			return edPub, nil
		}
		return nil, errors.New("unknown key")
	})
	if err != nil || !resEd.Verified || resEd.Algorithm != "ed25519-sha256" {
		t.Fatalf("VerifyDKIM ed25519 failed: %+v err=%v", resEd, err)
	}

	// 2. RSA-SHA256 DKIM Sign & Verify
	rsaPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	signedRSA, err := mail.SignDKIM(raw, mail.DKIMConfig{
		Domain:     "rawgo.local",
		Selector:   "rsa2026",
		PrivateKey: rsaPriv,
	})
	if err != nil {
		t.Fatalf("SignDKIM rsa: %v", err)
	}
	resRSA, err := mail.VerifyDKIM(signedRSA, func(domain, selector string) (crypto.PublicKey, error) {
		return &rsaPriv.PublicKey, nil
	})
	if err != nil || !resRSA.Verified || resRSA.Algorithm != "rsa-sha256" {
		t.Fatalf("VerifyDKIM rsa failed: %+v err=%v", resRSA, err)
	}

	// 3. Tampered body must fail DKIM verification
	tampered := bytes.Replace(signedEd, []byte("Signed body"), []byte("Forged body"), 1)
	if _, err := mail.VerifyDKIM(tampered, func(domain, selector string) (crypto.PublicKey, error) {
		return edPub, nil
	}); !errors.Is(err, mail.ErrDKIMVerificationFailed) {
		t.Fatalf("expected ErrDKIMVerificationFailed on tampered body, got %v", err)
	}
}

func TestESMTPStartTLSAuthMechanismsConnectionPoolAndPartialRecipients(t *testing.T) {
	ctx := context.Background()
	srv, err := mail.NewTestSMTPServer()
	if err != nil {
		t.Fatalf("NewTestSMTPServer: %v", err)
	}
	defer srv.Close()

	client := mail.NewSMTPClient(mail.SMTPOptions{
		Addr:          srv.Addr(),
		Username:      "cram-user",
		Password:      "super-secret",
		AuthMechanism: mail.AuthCRAMMD5,
		TLSMode:       mail.TLSModeStartTLSRequired,
		TLSConfig:     srv.ClientTLSConfig(),
		MaxIdleConns:  2,
	})
	defer client.Close()

	// 1. First send upgrades via STARTTLS, authenticates via CRAM-MD5, and pools the connection
	msg1 := mail.Message{
		From:     "alerts@rawgo.local",
		To:       []string{"alice@example.org"},
		Subject:  "First Message Over STARTTLS",
		TextBody: "Hello over TLS",
	}
	r1, err := client.SendMessage(ctx, &msg1)
	if err != nil {
		t.Fatalf("SendMessage 1: %v", err)
	}
	if !r1.TLSActive || r1.ReusedConnection || r1.Status != mail.StatusRelayAccepted {
		t.Fatalf("unexpected receipt 1: %+v", r1)
	}

	// 2. Second send reuses the pooled TLS connection via RSET
	r2, err := client.SendMessage(ctx, &msg1)
	if err != nil {
		t.Fatalf("SendMessage 2: %v", err)
	}
	if !r2.TLSActive || !r2.ReusedConnection {
		t.Fatalf("expected ReusedConnection=true on second send, got %+v", r2)
	}

	// 3. Partial recipient outcomes: 1 accepted (250), 1 transient (452), 1 permanent (550)
	srv.SetRecipientStatus("overquota@example.org", 452, "4.2.2 Mailbox full")
	srv.SetRecipientStatus("unknown@example.org", 550, "5.1.1 User unknown")
	msgPartial := mail.Message{
		From:     "alerts@rawgo.local",
		To:       []string{"alice@example.org", "overquota@example.org", "unknown@example.org"},
		Subject:  "Partial Recipient Test",
		TextBody: "Testing per-recipient outcomes.",
	}
	rPartial, err := client.SendMessage(ctx, &msgPartial)
	if !errors.Is(err, mail.ErrSMTPDeliveryFailed) || rPartial == nil {
		t.Fatalf("expected partial ErrSMTPDeliveryFailed with receipt, got receipt=%+v err=%v", rPartial, err)
	}
	if rPartial.Status != mail.StatusPartiallyAccepted || len(rPartial.AcceptedRecipients) != 1 || len(rPartial.RejectedRecipients) != 2 {
		t.Fatalf("unexpected partial receipt: %+v", rPartial)
	}

	// 4. Ambiguous post-DATA disconnect
	srv.SetDropAfterDataNext(true)
	rAmb, err := client.SendMessage(ctx, &msg1)
	if err == nil || rAmb == nil || !rAmb.AmbiguousPostData || rAmb.Status != mail.StatusAmbiguousPostData {
		t.Fatalf("expected StatusAmbiguousPostData, got receipt=%+v err=%v", rAmb, err)
	}
}

func TestMailQueuePersistenceRecoveryAndRecipientSubsetRetry(t *testing.T) {
	ctx := context.Background()
	srv, err := mail.NewTestSMTPServer()
	if err != nil {
		t.Fatalf("NewTestSMTPServer: %v", err)
	}
	defer srv.Close()

	// Initially make bob@example.org return transient 450 while alice@example.org succeeds
	srv.SetRecipientStatus("bob@example.org", 450, "4.2.0 Temporarily deferred")

	spoolDir := t.TempDir()
	smtpClient := mail.NewSMTPClient(mail.SMTPOptions{
		Addr:    srv.Addr(),
		TLSMode: mail.TLSModeNone,
	})

	q1, err := mail.NewMailQueue(mail.QueueConfig{
		Transport:      smtpClient,
		SpoolDir:       spoolDir,
		MaxPending:     10,
		MaxAttempts:    3,
		BaseRetryDelay: 1 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewMailQueue: %v", err)
	}

	msg := mail.Message{
		From:           "billing@rawgo.local",
		To:             []string{"alice@example.org", "bob@example.org"},
		Subject:        "Invoice #100",
		TextBody:       "Attached is your invoice.",
		IdempotencyKey: "inv-100",
	}
	jobID, err := q1.Enqueue(ctx, msg)
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	// Duplicate IdempotencyKey must be rejected with ErrDuplicateMessage
	if _, err := q1.Enqueue(ctx, msg); !errors.Is(err, mail.ErrDuplicateMessage) {
		t.Fatalf("expected ErrDuplicateMessage, got %v", err)
	}

	// First attempt: alice@example.org accepted, bob@example.org transiently deferred (450)
	if !q1.ProcessOne(ctx) {
		t.Fatalf("expected ProcessOne to process job")
	}
	jobState, ok := q1.Inspect(jobID)
	if !ok || jobState.Status != mail.StatusDeferredRetry {
		t.Fatalf("expected StatusDeferredRetry after partial transient failure, got %+v", jobState)
	}
	if len(jobState.AcceptedRecipients) != 1 || jobState.AcceptedRecipients[0] != "alice@example.org" {
		t.Fatalf("expected alice@example.org in AcceptedRecipients, got %v", jobState.AcceptedRecipients)
	}
	if len(jobState.RemainingRecipients) != 1 || jobState.RemainingRecipients[0] != "bob@example.org" {
		t.Fatalf("expected ONLY bob@example.org in RemainingRecipients, got %v", jobState.RemainingRecipients)
	}

	// Simulate process restart by opening a fresh MailQueue over the same SpoolDir
	srv.SetRecipientStatus("bob@example.org", 250, "2.1.5 OK")
	time.Sleep(5 * time.Millisecond)

	q2, err := mail.NewMailQueue(mail.QueueConfig{
		Transport:      smtpClient,
		SpoolDir:       spoolDir,
		MaxAttempts:    3,
		BaseRetryDelay: 1 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewMailQueue recovery: %v", err)
	}
	if !q2.ProcessOne(ctx) {
		t.Fatalf("expected recovered queue to process deferred job")
	}
	finalJob, ok := q2.Inspect(jobID)
	if !ok || finalJob.Status != mail.StatusRelayAccepted || len(finalJob.RemainingRecipients) != 0 {
		t.Fatalf("expected StatusRelayAccepted after retry, got %+v", finalJob)
	}

	// Verify on the SMTP server that attempt 2 ONLY delivered to bob@example.org (no duplicate to alice!)
	delivered := srv.Messages()
	if len(delivered) != 2 {
		t.Fatalf("expected 2 SMTP transactions total, got %d", len(delivered))
	}
	if len(delivered[1].Recipients) != 1 || delivered[1].Recipients[0] != "bob@example.org" {
		t.Fatalf("expected retry transaction to target ONLY bob@example.org, got %v", delivered[1].Recipients)
	}
}

func TestInboundMIMEParserAndRFC3464BounceAndARFDetection(t *testing.T) {
	// 1. Compose a full message with UTF-8 subject, HTML, Text, Inline CID, and Attachment, then parse it back
	orig := mail.Message{
		From:      "Ümlaut Sender <sender@rawgo.local>",
		To:        []string{"recipient@example.org"},
		Subject:   "Grüße — UTF-8 & MIME Round-Trip",
		TextBody:  "Plain text with UTF-8: café.",
		HTMLBody:  "<p>HTML with UTF-8: <strong>café</strong>.</p>",
		MessageID: "<roundtrip-123@rawgo.local>",
		InlineResources: []mail.InlineResource{
			{ContentID: "banner@rawgo.local", Filename: "banner.gif", ContentType: "image/gif", Data: []byte("GIF89a")},
		},
		Attachments: []mail.Attachment{
			{Filename: "report.csv", ContentType: "text/csv", Data: []byte("id,score\n1,100\n")},
		},
	}
	raw, err := orig.Bytes()
	if err != nil {
		t.Fatalf("orig.Bytes: %v", err)
	}
	parsed, err := mail.ParseMessage(bytes.NewReader(raw), mail.ParseOptions{})
	if err != nil {
		t.Fatalf("ParseMessage: %v", err)
	}
	if parsed.Subject != orig.Subject || !strings.Contains(parsed.TextBody, "café") || !strings.Contains(parsed.HTMLBody, "café") {
		t.Fatalf("unexpected parsed content: subj=%q text=%q html=%q", parsed.Subject, parsed.TextBody, parsed.HTMLBody)
	}
	if len(parsed.InlineResources) != 1 || len(parsed.Attachments) != 1 || parsed.Attachments[0].Filename != "report.csv" {
		t.Fatalf("unexpected attachments/inline: inl=%d att=%+v", len(parsed.InlineResources), parsed.Attachments)
	}

	// 2. Parse an RFC 3464 Delivery Status Notification (DSN) Hard Bounce
	dsnRaw := "From: MAILER-DAEMON@rawgo.local\r\n" +
		"To: sender@rawgo.local\r\n" +
		"Subject: Undelivered Mail Returned to Sender\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: multipart/report; report-type=delivery-status; boundary=\"dsnbound\"\r\n\r\n" +
		"--dsnbound\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n\r\n" +
		"Your message could not be delivered.\r\n" +
		"--dsnbound\r\n" +
		"Content-Type: message/delivery-status\r\n\r\n" +
		"Reporting-MTA: dns; mx.rawgo.local\r\n\r\n" +
		"Final-Recipient: rfc822; hardbounce@example.org\r\n" +
		"Action: failed\r\n" +
		"Status: 5.1.1\r\n" +
		"Diagnostic-Code: smtp; 550 5.1.1 <hardbounce@example.org>: Recipient address rejected\r\n" +
		"--dsnbound--\r\n"

	parsedDSN, err := mail.ParseMessage(strings.NewReader(dsnRaw), mail.ParseOptions{})
	if err != nil {
		t.Fatalf("ParseMessage DSN: %v", err)
	}
	bounce, isBounce := mail.ParseBounce(parsedDSN)
	if !isBounce || bounce.Kind != mail.BounceHard || bounce.FinalRecipient != "hardbounce@example.org" || bounce.Status != "5.1.1" {
		t.Fatalf("unexpected BounceReport: isBounce=%v %+v", isBounce, bounce)
	}
}

func TestMemoryFileAndFailoverTransportsAndRedaction(t *testing.T) {
	ctx := context.Background()
	primary := mail.NewMemoryTransport()
	primary.SetFailError(errors.New("primary relay unreachable"))
	secondary := mail.NewMemoryTransport()

	failover, err := mail.NewFailoverTransport(primary, secondary)
	if err != nil {
		t.Fatalf("NewFailoverTransport: %v", err)
	}
	msg := mail.Message{
		From:     "noreply@rawgo.local",
		To:       []string{"alice@example.org"},
		Subject:  "Failover Test",
		TextBody: "Delivered via secondary transport.",
	}
	receipt, err := failover.SendMessage(ctx, &msg)
	if err != nil || receipt.Status != mail.StatusRelayAccepted || len(secondary.SentMessages()) != 1 {
		t.Fatalf("FailoverTransport failed: receipt=%+v err=%v", receipt, err)
	}

	ft, err := mail.NewFileTransport(t.TempDir())
	if err != nil {
		t.Fatalf("NewFileTransport: %v", err)
	}
	if _, err := ft.SendMessage(ctx, &msg); err != nil {
		t.Fatalf("FileTransport.SendMessage: %v", err)
	}

	opts := mail.SMTPOptions{Username: "u", Password: "secret-password"}
	if opts.Redacted().Password != "[REDACTED]" {
		t.Fatalf("expected redacted password")
	}
	if masked := mail.MaskEmailAddress("alice@example.org"); masked != "a***e@example.org" {
		t.Fatalf("unexpected masked email: %q", masked)
	}
}
