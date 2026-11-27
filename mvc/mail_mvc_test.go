package mvc_test

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/mail"
)

func TestMVCMailTemplatesQueueTransactionalAndInboundBounce(t *testing.T) {
	ctx := context.Background()

	smtpSrv, err := mail.NewTestSMTPServer()
	if err != nil {
		t.Fatalf("NewTestSMTPServer: %v", err)
	}
	defer smtpSrv.Close()

	cfg := config.New()
	cfg.Set("APP_SECRET", "test-secret-for-mvc-mail-integration-2026")
	cfg.Set("SMTP_ADDR", smtpSrv.Addr())
	cfg.Set("SMTP_FROM", "noreply@mvc.rawgo.local")

	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer app.Shutdown(ctx)

	// Verify IntegratedPrimitives reports mail v0.3.0
	foundMailV03 := false
	for _, p := range mvc.IntegratedPrimitives() {
		if p.Name == "mail" && p.Version == "v0.3.0" {
			foundMailV03 = true
			break
		}
	}
	if !foundMailV03 {
		t.Fatalf("expected IntegratedPrimitives to report mail v0.3.0")
	}

	// Subscribe to mail events on app.Events
	var bounceDetected bool
	app.Events.Subscribe("mail.bounce.detected", func(_ context.Context, ev event.Event) error {
		bounceDetected = true
		return nil
	})

	// 1. Register template and enqueue via RenderAndEnqueueMail
	err = app.MailTemplates.Register(mail.TemplateSpec{
		Name:            "alert",
		SubjectTemplate: "[Alert] {{.Service}} is {{.Status}}",
		HTMLTemplate:    `<p>Service <strong>{{.Service}}</strong> reported status: {{.Status}}.</p>`,
	})
	if err != nil {
		t.Fatalf("MailTemplates.Register: %v", err)
	}

	if _, err := app.RenderAndEnqueueMail(ctx, "alert", map[string]string{
		"Service": "api-gateway",
		"Status":  "degraded",
	}, mail.Message{
		To:             []string{"ops@mvc.rawgo.local"},
		IdempotencyKey: "mvc-alert-1",
	}); err != nil {
		t.Fatalf("RenderAndEnqueueMail: %v", err)
	}

	// 2. Transactional verification, password reset, and receipt workflows
	if _, err := app.SendVerificationEmail(ctx, mail.VerificationEmailParams{
		To:              "alice@mvc.rawgo.local",
		RecipientName:   "Alice Rivera",
		VerificationURL: "https://mvc.rawgo.local/verify?token=tok1",
		VerificationPin: "123456",
		ExpiresIn:       15 * time.Minute,
		IdempotencyKey:  "mvc-verify-1",
	}); err != nil {
		t.Fatalf("SendVerificationEmail: %v", err)
	}

	if _, err := app.SendPasswordResetEmail(ctx, mail.PasswordResetEmailParams{
		To:             "alice@mvc.rawgo.local",
		RecipientName:  "Alice Rivera",
		ResetURL:       "https://mvc.rawgo.local/reset?token=rst1",
		ExpiresIn:      30 * time.Minute,
		IdempotencyKey: "mvc-reset-1",
	}); err != nil {
		t.Fatalf("SendPasswordResetEmail: %v", err)
	}

	if _, err := app.SendTransactionalReceipt(ctx, mail.TransactionalReceiptParams{
		To:             "alice@mvc.rawgo.local",
		CustomerName:   "Alice Rivera",
		InvoiceNumber:  "RCPT-900",
		TotalAmount:    "99.00",
		Currency:       "USD",
		IdempotencyKey: "mvc-receipt-1",
		Items: []mail.ReceiptItem{
			{Description: "RawGo Enterprise Plan", Quantity: 1, Amount: "$99.00"},
		},
	}); err != nil {
		t.Fatalf("SendTransactionalReceipt: %v", err)
	}

	// Wait for all 4 queued messages to be delivered to TestSMTPServer
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(smtpSrv.Messages()) >= 4 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got := len(smtpSrv.Messages()); got != 4 {
		t.Fatalf("smtpSrv.Messages() len=%d, want 4", got)
	}
	if got := len(app.MailCapture.SentMessages()); got != 4 {
		t.Fatalf("app.MailCapture.SentMessages() len=%d, want 4", got)
	}

	// 3. ProcessInboundMail with DKIM verification and DSN bounce analysis
	pubKey, privKey, _ := ed25519.GenerateKey(rand.Reader)
	dsnMsg := mail.Message{
		From:      "mailer-daemon@mvc.rawgo.local",
		To:        []string{"noreply@mvc.rawgo.local"},
		Subject:   "Undelivered Mail Returned to Sender",
		MessageID: "<dsn-mvc-1@mvc.rawgo.local>",
		TextBody:  "Delivery failed permanently.\nStatus: 5.1.1\nFinal-Recipient: rfc822; invalid@mvc.rawgo.local",
	}
	rawDSN, err := dsnMsg.Bytes()
	if err != nil {
		t.Fatalf("dsnMsg.Bytes: %v", err)
	}
	signedDSN, err := mail.SignDKIM(rawDSN, mail.DKIMConfig{
		Domain:     "mvc.rawgo.local",
		Selector:   "ed1",
		PrivateKey: privKey,
	})
	if err != nil {
		t.Fatalf("SignDKIM: %v", err)
	}

	parsed, bounce, err := app.ProcessInboundMail(ctx, bytes.NewReader(signedDSN), func(domain, selector string) (crypto.PublicKey, error) {
		return pubKey, nil
	})
	if err != nil {
		t.Fatalf("ProcessInboundMail: %v", err)
	}
	if !strings.Contains(parsed.MessageID, "dsn-mvc-1@mvc.rawgo.local") {
		t.Errorf("parsed.MessageID = %q", parsed.MessageID)
	}
	if bounce == nil || bounce.Kind != mail.BounceHard {
		t.Fatalf("expected BounceHard, got %+v", bounce)
	}
	if !bounceDetected {
		t.Errorf("expected mail.bounce.detected event to be published")
	}
	if app.Metrics.Counter("rawgo_mail_sent_total").Value() < 4 {
		t.Errorf("expected rawgo_mail_sent_total >= 4, got %d", app.Metrics.Counter("rawgo_mail_sent_total").Value())
	}
	if app.Metrics.Counter("rawgo_mail_bounces_total").Value() != 1 {
		t.Errorf("expected rawgo_mail_bounces_total == 1, got %d", app.Metrics.Counter("rawgo_mail_bounces_total").Value())
	}
}
