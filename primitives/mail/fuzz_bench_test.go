package mail_test

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/mail"
)

func FuzzMessageValidationAndHeaderInjection(f *testing.F) {
	f.Add("Sender <sender@rawgo.local>", "alice@example.org", "Normal Subject", "X-Custom", "value")
	f.Add("evil\r\nBcc: victim@example.org", "alice@example.org", "Subj", "X-Key", "val")
	f.Add("sender@rawgo.local", "alice@example.org", "Subj\nInjected: 1", "X-Key", "val")
	f.Add("sender@rawgo.local", "alice@example.org", "Subj\x00Null", "X-Key", "val")

	f.Fuzz(func(t *testing.T, from, to, subject, hdrKey, hdrVal string) {
		msg := mail.Message{
			From:     from,
			To:       []string{to},
			Subject:  subject,
			TextBody: "body",
			Headers:  map[string]string{hdrKey: hdrVal},
		}
		_, _, err := msg.Validate()
		if err == nil {
			if strings.ContainsAny(from+to+subject+hdrKey+hdrVal, "\r\n\x00") {
				t.Fatalf("Validate accepted input containing CR/LF/NUL")
			}
			raw, berr := msg.Bytes()
			if berr != nil {
				t.Fatalf("Bytes failed after Validate succeeded: %v", berr)
			}
			if len(raw) == 0 {
				t.Fatalf("empty Bytes output")
			}
		}
	})
}

func FuzzParseInboundMIME(f *testing.F) {
	f.Add("From: a@b.com\r\nTo: c@d.com\r\nSubject: Hi\r\n\r\nHello world\r\n")
	f.Add("From: =?utf-8?q?Gr=C3=BC=C3=9Fe?= <a@b.com>\r\nContent-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\nContent-Type: text/plain\r\n\r\nHi\r\n--b--\r\n")

	f.Fuzz(func(t *testing.T, raw string) {
		parsed, err := mail.ParseMessage(strings.NewReader(raw), mail.ParseOptions{
			MaxMessageBytes: 64 * 1024,
			MaxAttachments:  5,
			MaxMIMEDepth:    4,
		})
		if err == nil && parsed != nil {
			for _, att := range parsed.Attachments {
				if strings.Contains(att.Filename, "..") || strings.ContainsAny(att.Filename, `/\`) {
					t.Fatalf("unsafe attachment filename survived ParseMessage: %q", att.Filename)
				}
			}
		}
	})
}

// ============================================================================
// Benchmarks: Composition, DKIM Signing, MIME Parsing, Queue & Pooled ESMTP
// ============================================================================

func BenchmarkComposeMultipartMessage(b *testing.B) {
	msg := mail.Message{
		From:     "RawGo Notifications <noreply@rawgo.local>",
		To:       []string{"alice@example.org", "bob@example.org"},
		Subject:  "Order Confirmation #98765",
		TextBody: "Thank you for your order #98765.",
		HTMLBody: "<h1>Thank you</h1><p>Your order <strong>#98765</strong> is confirmed.</p>",
		Attachments: []mail.Attachment{
			{Filename: "receipt.txt", ContentType: "text/plain", Data: bytes.Repeat([]byte("item=1\n"), 64)},
		},
	}
	var buf bytes.Buffer
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		buf.Reset()
		if _, err := msg.WriteTo(&buf); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSignAndVerifyDKIMEd25519(b *testing.B) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	msg := mail.Message{
		From:     "noreply@rawgo.local",
		To:       []string{"alice@example.org"},
		Subject:  "Benchmark DKIM",
		TextBody: "Deterministic payload for DKIM benchmark.",
	}
	raw, _ := msg.Bytes()
	cfg := mail.DKIMConfig{Domain: "rawgo.local", Selector: "s1", PrivateKey: priv}
	lookup := func(domain, selector string) (crypto.PublicKey, error) { return pub, nil }

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		signed, err := mail.SignDKIM(raw, cfg)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := mail.VerifyDKIM(signed, lookup); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkParseInboundMIME(b *testing.B) {
	msg := mail.Message{
		From:     "RawGo <noreply@rawgo.local>",
		To:       []string{"alice@example.org"},
		Subject:  "Inbound Parse Benchmark",
		TextBody: "Plain text representation.",
		HTMLBody: "<p>HTML representation.</p>",
		Attachments: []mail.Attachment{
			{Filename: "note.txt", ContentType: "text/plain", Data: []byte("hello attachment")},
		},
	}
	raw, _ := msg.Bytes()
	b.ReportAllocs()
	b.SetBytes(int64(len(raw)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := mail.ParseMessage(bytes.NewReader(raw), mail.ParseOptions{}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPooledSMTPSend(b *testing.B) {
	ctx := context.Background()
	srv, err := mail.NewTestSMTPServer()
	if err != nil {
		b.Fatal(err)
	}
	defer srv.Close()

	client := mail.NewSMTPClient(mail.SMTPOptions{
		Addr:         srv.Addr(),
		TLSMode:      mail.TLSModeNone,
		MaxIdleConns: 4,
	})
	defer client.Close()

	msg := mail.Message{
		From:     "bench@rawgo.local",
		To:       []string{"alice@example.org"},
		Subject:  "Pooled SMTP Benchmark",
		TextBody: "Benchmark payload over pooled TCP ESMTP connection.",
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := client.SendMessage(ctx, &msg); err != nil {
			b.Fatal(err)
		}
	}
}
