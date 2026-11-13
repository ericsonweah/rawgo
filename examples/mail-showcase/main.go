package main

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/mail"
)

// ShowcaseReport summarizes the standalone rawgo-mail execution.
type ShowcaseReport struct {
	TemplateRendered    bool            `json:"template_rendered"`
	DKIMVerified        bool            `json:"dkim_verified"`
	TLSActive           bool            `json:"tls_active"`
	ConnectionReused    bool            `json:"connection_reused"`
	QueueDeliveredCount uint64          `json:"queue_delivered_count"`
	InboundParsed       bool            `json:"inbound_parsed"`
	BounceDetected      mail.BounceKind `json:"bounce_detected"`
	Stats               mail.QueueStats `json:"stats"`
}

func runShowcase(workDir string) (ShowcaseReport, error) {
	ctx := context.Background()

	// 1. Start local ESMTP test server with STARTTLS & CRAM-MD5 auth
	srv, err := mail.NewTestSMTPServer()
	if err != nil {
		return ShowcaseReport{}, err
	}
	defer srv.Close()

	// 2. Generate Ed25519 DKIM signing keypair
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return ShowcaseReport{}, err
	}
	dkimCfg := &mail.DKIMConfig{
		Domain:     "rawgo.local",
		Selector:   "ed2026",
		PrivateKey: edPriv,
	}

	// 3. Configure pooled ESMTP client with STARTTLS + CRAM-MD5 + DKIM signing
	smtpClient := mail.NewSMTPClient(mail.SMTPOptions{
		Addr:          srv.Addr(),
		Username:      "showcase-mailer",
		Password:      "showcase-secret",
		AuthMechanism: mail.AuthCRAMMD5,
		TLSMode:       mail.TLSModeStartTLSRequired,
		TLSConfig:     srv.ClientTLSConfig(),
		MaxIdleConns:  2,
		DKIM:          dkimCfg,
	})
	defer smtpClient.Close()

	// 4. Register a reusable template and render a verification email + receipt
	reg := mail.NewTemplateRegistry()
	if err := reg.Register(mail.TemplateSpec{
		Name:            "security_notice",
		SubjectTemplate: "[{{.App}}] Security alert for {{.User}}",
		HTMLTemplate:    "<h2>Security Alert</h2><p>Hello {{.User}}, new login from {{.Location}}.</p>",
	}); err != nil {
		return ShowcaseReport{}, err
	}
	renderedMsg, err := reg.Render("security_notice", mail.Message{
		From:                "RawGo Security <security@rawgo.local>",
		EnvelopeFrom:        "bounces@rawgo.local",
		To:                  []string{"Alice <alice@example.org>"},
		Bcc:                 []string{"soc-audit@rawgo.local"},
		UnsubscribeURL:      "https://rawgo.local/settings/notifications",
		OneClickUnsubscribe: true,
	}, map[string]string{
		"App":      "RawGo Cloud",
		"User":     "Alice",
		"Location": "San Francisco, CA",
	})
	if err != nil {
		return ShowcaseReport{}, err
	}

	// Send first message directly to warm up TLS connection pool
	r1, err := smtpClient.SendMessage(ctx, &renderedMsg)
	if err != nil {
		return ShowcaseReport{}, err
	}
	// Send a verification email reusing the pooled TLS connection
	verMsg, err := mail.ComposeVerificationEmail(mail.VerificationEmailParams{
		AppName:         "RawGo Cloud",
		From:            "auth@rawgo.local",
		To:              "alice@example.org",
		RecipientName:   "Alice",
		VerificationURL: "https://rawgo.local/verify?token=v_12345",
		VerificationPin: "839201",
		ExpiresIn:       15 * time.Minute,
	})
	if err != nil {
		return ShowcaseReport{}, err
	}
	r2, err := smtpClient.SendMessage(ctx, &verMsg)
	if err != nil {
		return ShowcaseReport{}, err
	}

	// 5. Enqueue a transactional receipt into the durable background MailQueue
	q, err := mail.NewMailQueue(mail.QueueConfig{
		Transport: smtpClient,
		SpoolDir:  filepath.Join(workDir, "spool"),
	})
	if err != nil {
		return ShowcaseReport{}, err
	}
	receiptMsg, err := mail.ComposeTransactionalReceipt(mail.TransactionalReceiptParams{
		AppName:        "RawGo Cloud",
		From:           "billing@rawgo.local",
		To:             "alice@example.org",
		CustomerName:   "Alice",
		InvoiceNumber:  "INV-2026-042",
		TotalAmount:    "49.00",
		Currency:       "USD",
		Items:          []mail.ReceiptItem{{Description: "RawGo Team Seat", Quantity: 1, Amount: "$49.00"}},
		PDFInvoice:     []byte("%PDF-1.4 sample invoice"),
		IdempotencyKey: "inv-2026-042",
	})
	if err != nil {
		return ShowcaseReport{}, err
	}
	if _, err := q.Enqueue(ctx, receiptMsg); err != nil {
		return ShowcaseReport{}, err
	}
	q.ProcessOne(ctx)

	// 6. Verify DKIM signature and parse inbound MIME from the captured SMTP wire message
	captured := srv.Messages()
	if len(captured) < 3 {
		return ShowcaseReport{}, fmt.Errorf("expected 3 captured SMTP messages, got %d", len(captured))
	}
	dkimRes, err := mail.VerifyDKIM([]byte(captured[0].RawData), func(domain, selector string) (crypto.PublicKey, error) {
		return edPub, nil
	})
	if err != nil {
		return ShowcaseReport{}, err
	}
	parsedIn, err := mail.ParseMessage(bytes.NewReader([]byte(captured[2].RawData)), mail.ParseOptions{})
	if err != nil {
		return ShowcaseReport{}, err
	}

	// 7. Parse an RFC 3464 DSN bounce report
	dsnRaw := "From: MAILER-DAEMON@rawgo.local\r\n" +
		"To: bounces@rawgo.local\r\n" +
		"Subject: Undelivered Mail\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: multipart/report; report-type=delivery-status; boundary=\"b\"\r\n\r\n" +
		"--b\r\nContent-Type: text/plain\r\n\r\nBounce notice.\r\n" +
		"--b\r\nContent-Type: message/delivery-status\r\n\r\n" +
		"Final-Recipient: rfc822; missing@example.org\r\nAction: failed\r\nStatus: 5.1.1\r\n--b--\r\n"
	parsedDSN, err := mail.ParseMessage(strings.NewReader(dsnRaw), mail.ParseOptions{})
	if err != nil {
		return ShowcaseReport{}, err
	}
	bounce, _ := mail.ParseBounce(parsedDSN)

	st := q.Stats()
	return ShowcaseReport{
		TemplateRendered:    renderedMsg.TextBody != "" && renderedMsg.HTMLBody != "",
		DKIMVerified:        dkimRes.Verified,
		TLSActive:           r1.TLSActive && r2.TLSActive,
		ConnectionReused:    r2.ReusedConnection,
		QueueDeliveredCount: st.RelayAcceptedCount,
		InboundParsed:       len(parsedIn.Attachments) == 1,
		BounceDetected:      bounce.Kind,
		Stats:               st,
	}, nil
}

func main() {
	dirFlag := flag.String("dir", "", "optional directory for durable mail queue spool")
	flag.Parse()

	workDir := *dirFlag
	if workDir == "" {
		tmp, err := os.MkdirTemp("", "rawgo-mail-showcase-*")
		if err != nil {
			fmt.Fprintf(os.Stderr, "failed to create temp dir: %v\n", err)
			os.Exit(1)
		}
		defer os.RemoveAll(tmp)
		workDir = tmp
	}

	report, err := runShowcase(workDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(report)
}
