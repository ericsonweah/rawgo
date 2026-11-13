package mail_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/mail"
)

func TestSMTPWireDeliveryMIMEAttachmentsHeaderInjectionAndFailure(t *testing.T) {
	srv, err := mail.NewTestSMTPServer()
	if err != nil {
		t.Fatalf("NewTestSMTPServer: %v", err)
	}
	defer srv.Close()

	client := mail.NewSMTPClient(mail.SMTPOptions{
		Addr:     srv.Addr(),
		Username: "ops-mailer",
		Password: "secret-smtp-password",
	})

	ctx := context.Background()

	// 1. Valid multipart message with HTML, Text, and Attachment over real TCP SMTP wire
	msg := mail.Message{
		From:     "OpsBoard Alerts <alerts@rawgo.local>",
		To:       []string{"alice@example.org", "bob@example.org"},
		Subject:  "[CRITICAL] Incident #42: Database Failover",
		TextBody: "Incident #42 requires immediate attention.\n.Dot-stuffed line test.",
		HTMLBody: "<p>Incident <strong>#42</strong> requires immediate attention.</p>",
		Attachments: []mail.Attachment{
			{
				Filename:    "diagnostics.txt",
				ContentType: "text/plain",
				Data:        []byte("cpu=98%\nmem=91%\n"),
			},
		},
	}
	if err := client.Send(ctx, msg); err != nil {
		t.Fatalf("Send failed: %v", err)
	}

	received := srv.Messages()
	if len(received) != 1 {
		t.Fatalf("len(received) = %d, want 1", len(received))
	}
	rm := received[0]
	if rm.From != "alerts@rawgo.local" || len(rm.Recipients) != 2 {
		t.Errorf("envelope = from=%q rcpts=%v", rm.From, rm.Recipients)
	}
	if !strings.Contains(rm.RawData, "multipart/mixed") || !strings.Contains(rm.RawData, "diagnostics.txt") {
		t.Errorf("raw MIME data missing attachment or multipart headers:\n%s", rm.RawData)
	}
	if !strings.Contains(rm.RawData, "\r\n.Dot-stuffed line test.\r\n") {
		t.Errorf("dot-stuffing was not preserved across SMTP wire:\n%s", rm.RawData)
	}

	// 2. CRLF header injection attempt must be rejected with ErrHeaderInjection
	injected := msg
	injected.Subject = "Innocent\r\nBcc: attacker@evil.example"
	if err := client.Send(ctx, injected); !errors.Is(err, mail.ErrHeaderInjection) {
		t.Errorf("expected ErrHeaderInjection, got %v", err)
	}

	// 3. Simulated SMTP 554 server rejection returns ErrSMTPDeliveryFailed
	srv.SetFailNext(true)
	if err := client.Send(ctx, msg); !errors.Is(err, mail.ErrSMTPDeliveryFailed) {
		t.Errorf("expected ErrSMTPDeliveryFailed, got %v", err)
	}
}
