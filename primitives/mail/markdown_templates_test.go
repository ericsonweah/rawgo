package mail_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/mail"
)

func TestMarkdownRendererXSSEscapingAndStrictURLSanitization(t *testing.T) {
	// 1. Direct SanitizeMailURL positive & negative matrix
	allowedURLs := []struct {
		raw  string
		want string
	}{
		{"https://rawgo.dev/verify?token=abc&u=42", "https://rawgo.dev/verify?token=abc&u=42"},
		{"  HTTP://example.org/docs#intro  ", "http://example.org/docs#intro"},
		{"mailto:support@rawgo.local", "mailto:support@rawgo.local"},
		{"MAILTO:ops@rawgo.local?subject=Alert", "mailto:ops@rawgo.local?subject=Alert"},
	}
	for _, tc := range allowedURLs {
		got, ok := mail.SanitizeMailURL(tc.raw)
		if !ok || got != tc.want {
			t.Fatalf("SanitizeMailURL(%q) = (%q, %v), want (%q, true)", tc.raw, got, ok, tc.want)
		}
	}

	blockedURLs := []string{
		"",
		"javascript:alert(1)",
		"JaVaScRiPt:alert('xss')",
		"\t\r\n javascript:alert(1)",
		"java\tscript:alert(1)",
		"java\x00script:alert(1)",
		"\u200bjavascript:alert(1)",
		"vbscript:msgbox(1)",
		"VBSCRIPT:exec()",
		"data:text/html,<script>alert(1)</script>",
		"data:text/html;base64,PHNjcmlwdD5hbGVydCgxKTwvc2NyaXB0Pg==",
		"file:///etc/passwd",
		"//evil.example.com/phish",
		"/relative/path",
		"custom-scheme://payload",
		"https://",
		"mailto:",
		"mailto:not-an-email",
	}
	for _, bad := range blockedURLs {
		if got, ok := mail.SanitizeMailURL(bad); ok || got != "" {
			t.Fatalf("SanitizeMailURL(%q) = (%q, %v), expected blocked (\"\", false)", bad, got, ok)
		}
	}

	// 2. Full Markdown grammar + XSS payload neutralizing in HTML & PlainText
	md := strings.Join([]string{
		"# Welcome **Alice** & *Team* <script>alert('h1')</script>",
		"",
		"Paragraph with `inline <script>` and <img src=x onerror=alert(1)> and snake_case_ident.",
		"",
		"> Quoted **important** note with <svg onload=alert(2)>",
		"",
		"- Unordered one",
		"- Unordered two",
		"",
		"1. Ordered first",
		"2. Ordered second",
		"",
		"---",
		"",
		"| Plan | Status | Amount |",
		"| :--- | :---: | ---: |",
		"| Pro <script> | **Active** | $99.00 |",
		"",
		"```go",
		"fmt.Println(\"<script>not-html</script>\")",
		"```",
		"",
		"Links: [Safe Docs](https://rawgo.dev/docs), [https://rawgo.dev/plain](https://rawgo.dev/plain), [Mail Us](mailto:help@rawgo.dev), [Evil1](\tJaVaScRiPt:alert(1)), [Evil2](vbscript:boom), [Evil3](data:text/html,xss), [ProtoRel](//evil.org/x).",
	}, "\n")

	htmlFrag, textFrag := mail.RenderMarkdownFragment(md)

	for _, forbidden := range []string{
		"<script>",
		"<img ",
		"<svg",
		"javascript:",
		"JaVaScRiPt:",
		"vbscript:",
		"data:text/html",
		"//evil.org",
	} {
		if strings.Contains(strings.ToLower(htmlFrag), strings.ToLower(forbidden)) {
			t.Fatalf("HTML output contained unsafe substring %q:\n%s", forbidden, htmlFrag)
		}
		if !strings.HasPrefix(forbidden, "<") && strings.Contains(strings.ToLower(textFrag), strings.ToLower(forbidden)) {
			t.Fatalf("PlainText output leaked blocked URL scheme %q:\n%s", forbidden, textFrag)
		}
	}

	// Verify expected HTML structure & escaped entities
	for _, mustHaveHTML := range []string{
		"<h1",
		"<strong>Alice</strong>",
		"<em>Team</em>",
		"&lt;script&gt;alert(&#39;h1&#39;)&lt;/script&gt;",
		"&lt;img src=x onerror=alert(1)&gt;",
		"snake_case_ident",
		"<blockquote",
		"<ul",
		"<ol",
		"<hr",
		"<table",
		"Pro &lt;script&gt;",
		"<pre",
		`href="https://rawgo.dev/docs"`,
		`href="mailto:help@rawgo.dev"`,
		"Evil1",
		"Evil2",
		"Evil3",
	} {
		if !strings.Contains(htmlFrag, mustHaveHTML) {
			t.Fatalf("expected HTML output to contain %q, got:\n%s", mustHaveHTML, htmlFrag)
		}
	}

	// Verify PlainText link rules: `label (url)` vs deduplicated `url` when label == url, and omitted blocked URLs
	if !strings.Contains(textFrag, "Safe Docs (https://rawgo.dev/docs)") {
		t.Fatalf("expected 'Safe Docs (https://rawgo.dev/docs)' in TextBody, got:\n%s", textFrag)
	}
	if strings.Contains(textFrag, "https://rawgo.dev/plain (https://rawgo.dev/plain)") {
		t.Fatalf("expected label==url link not to duplicate URL in TextBody:\n%s", textFrag)
	}
	if !strings.Contains(textFrag, "https://rawgo.dev/plain") {
		t.Fatalf("expected 'https://rawgo.dev/plain' in TextBody:\n%s", textFrag)
	}
	if strings.Contains(strings.ToLower(textFrag), "javascript:") || strings.Contains(strings.ToLower(textFrag), "vbscript:") || strings.Contains(strings.ToLower(textFrag), "data:text/html") {
		t.Fatalf("expected blocked URLs to be omitted from TextBody:\n%s", textFrag)
	}
}

func TestLayoutsComponentsSubcopyAndMultipartAlternativeMIME(t *testing.T) {
	btn := mail.RenderButton("Verify Account", "https://rawgo.dev/verify?code=991&t=1")
	evilBtn := mail.RenderButton("Malicious CTA", "  \tJaVaScRiPt:alert(9)")
	panel := mail.RenderPanel("Security Notice: **Never** share your one-time recovery code.")
	tbl := mail.RenderTable(
		[]string{"Device", "Location", "IP Address"},
		[][]string{
			{"MacBook Pro <script>", "New York", "192.0.2.10"},
			{"iPhone", "London", "198.51.100.8"},
		},
		"left", "center", "right",
	)
	codeBox := mail.RenderCodeBox("OTP-482-910")

	// Verify standalone component HTML & Text outputs directly
	if !strings.Contains(btn.HTML(), `href="https://rawgo.dev/verify?code=991&amp;t=1"`) || !strings.Contains(btn.Text(), "Verify Account (https://rawgo.dev/verify?code=991&t=1)") {
		t.Fatalf("unexpected RenderButton output: html=%s text=%s", btn.HTML(), btn.Text())
	}
	if strings.Contains(strings.ToLower(evilBtn.HTML()), "href") || strings.Contains(strings.ToLower(evilBtn.HTML()), "javascript") || strings.Contains(strings.ToLower(evilBtn.Text()), "javascript") {
		t.Fatalf("expected blocked RenderButton to strip href and unsafe URL: html=%s text=%s", evilBtn.HTML(), evilBtn.Text())
	}
	if !strings.Contains(panel.HTML(), "<strong>Never</strong>") || !strings.Contains(panel.Text(), "| Security Notice: Never share your one-time recovery code.") {
		t.Fatalf("unexpected RenderPanel output: html=%s text=%s", panel.HTML(), panel.Text())
	}
	if strings.Contains(tbl.HTML(), "<script>") || !strings.Contains(tbl.HTML(), "MacBook Pro &lt;script&gt;") || !strings.Contains(tbl.Text(), "192.0.2.10") {
		t.Fatalf("unexpected RenderTable output: html=%s text=%s", tbl.HTML(), tbl.Text())
	}
	if !strings.Contains(codeBox.HTML(), "OTP-482-910") || !strings.Contains(codeBox.Text(), "OTP-482-910") {
		t.Fatalf("unexpected RenderCodeBox output: html=%s text=%s", codeBox.HTML(), codeBox.Text())
	}

	// Embed all 4 components in a branded MailLayout and build full multipart/alternative MIME
	layout := mail.MailLayout{
		AppName:         "RawGo Security",
		LogoURL:         "https://rawgo.dev/assets/logo.png",
		BrandURL:        "https://rawgo.dev",
		AccentColor:     "#1d4ed8",
		FooterText:      "© 2026 RawGo Inc.",
		CompanyAddress:  "100 Systems Way, Suite 400",
		UnsubscribeURL:  "https://rawgo.dev/preferences/unsubscribe",
		UnsubscribeText: "Manage Preferences",
		Locale:          "en",
	}

	markdownDoc := strings.Join([]string{
		"# Confirm Your Sign-In",
		"",
		"We detected a new sign-in to your account.",
		"",
		panel.String(),
		tbl.String(),
		codeBox.String(),
		btn.String(),
		evilBtn.String(),
	}, "\n\n")

	msg, err := mail.ComposeMarkdownMessage(mail.Message{
		From:    "RawGo Security <security@rawgo.local>",
		To:      []string{"alice@example.org"},
		Subject: "Confirm your sign-in",
	}, markdownDoc, &layout)
	if err != nil {
		t.Fatalf("ComposeMarkdownMessage: %v", err)
	}

	if !strings.Contains(msg.HTMLBody, `<html lang="en" dir="ltr">`) || !strings.Contains(msg.HTMLBody, `<body dir="ltr"`) {
		t.Fatalf("expected LTR html/body attributes in HTMLBody:\n%s", msg.HTMLBody)
	}
	if !strings.Contains(msg.HTMLBody, "If you're having trouble clicking the \"Verify Account\" button, copy and paste the URL below into your web browser:") {
		t.Fatalf("missing CTA subcopy fallback in HTMLBody:\n%s", msg.HTMLBody)
	}
	if !strings.Contains(msg.TextBody, "If you're having trouble clicking the \"Verify Account\" button, copy and paste the URL below into your web browser: https://rawgo.dev/verify?code=991&t=1") {
		t.Fatalf("missing CTA subcopy fallback in TextBody:\n%s", msg.TextBody)
	}
	if !strings.Contains(msg.HTMLBody, "100 Systems Way, Suite 400") || !strings.Contains(msg.TextBody, "100 Systems Way, Suite 400") {
		t.Fatalf("missing footer company address in rendered output")
	}

	rawMIME, err := msg.Bytes()
	if err != nil {
		t.Fatalf("msg.Bytes: %v", err)
	}
	rawStr := string(rawMIME)
	if !strings.Contains(rawStr, "Content-Type: multipart/alternative;") {
		t.Fatalf("expected multipart/alternative MIME output, got:\n%s", rawStr)
	}
	if !strings.Contains(rawStr, "Content-Type: text/plain; charset=utf-8") || !strings.Contains(rawStr, "Content-Type: text/html; charset=utf-8") {
		t.Fatalf("expected both text/plain and text/html parts in MIME output:\n%s", rawStr)
	}
	if !strings.Contains(rawStr, "Content-Language: en\r\n") {
		t.Fatalf("expected Content-Language: en header in MIME output:\n%s", rawStr)
	}

	parsed, err := mail.ParseMessage(bytes.NewReader(rawMIME), mail.ParseOptions{})
	if err != nil {
		t.Fatalf("ParseMessage roundtrip: %v", err)
	}
	if !strings.Contains(parsed.TextBody, "Verify Account (https://rawgo.dev/verify?code=991&t=1)") {
		t.Fatalf("parsed TextBody missing formatted CTA link:\n%s", parsed.TextBody)
	}
	if !strings.Contains(parsed.HTMLBody, "OTP-482-910") {
		t.Fatalf("parsed HTMLBody missing codebox content")
	}
}

func TestLocalizedMarkdownTemplatesCatalogAndRTLDirection(t *testing.T) {
	// Verify RTL direction auto-inference for ar, he, fa, ur and LTR for en, fr
	for _, rtlLoc := range []string{"ar", "ar-SA", "ar_EG", "he", "he-IL", "fa", "fa-IR", "ur", "ur-PK"} {
		if got := mail.InferDirection(rtlLoc); got != mail.DirectionRTL {
			t.Fatalf("InferDirection(%q) = %q, want %q", rtlLoc, got, mail.DirectionRTL)
		}
	}
	for _, ltrLoc := range []string{"", "en", "en-US", "fr-FR", "de", "ja"} {
		if got := mail.InferDirection(ltrLoc); got != mail.DirectionLTR {
			t.Fatalf("InferDirection(%q) = %q, want %q", ltrLoc, got, mail.DirectionLTR)
		}
	}

	catalog := mail.NewMailCatalogFromMap("en", map[string]map[string]string{
		"en": {
			"layout.app_name": "RawGo Cloud",
			"layout.footer":   "© 2026 RawGo Cloud",
			"verify.subject":  "Verify your account, {{.Name}}",
			"verify.heading":  "Welcome to RawGo",
			"verify.intro":    "Please confirm your email address to activate your workspace.",
			"verify.cta":      "Verify Email",
		},
		"ar": {
			"layout.app_name": "سحابة راوغو",
			"layout.footer":   "© 2026 سحابة راوغو",
			"verify.subject":  "تأكيد حسابك يا {{.Name}}",
			"verify.heading":  "مرحباً بك في راوغو",
			"verify.intro":    "يرجى تأكيد بريدك الإلكتروني لتفعيل مساحة العمل الخاصة بك.",
			"verify.cta":      "تأكيد البريد الإلكتروني",
		},
	})

	reg := mail.NewTemplateRegistry()
	reg.SetCatalog(catalog)
	if err := reg.RegisterMarkdown(mail.MarkdownTemplateSpec{
		Name:            "verify_account",
		SubjectTemplate: `{{t "verify.subject"}}`,
		MarkdownTemplate: strings.Join([]string{
			`# {{t "verify.heading"}}`,
			"",
			`Hello {{.Name}},`,
			"",
			`{{t "verify.intro"}}`,
			"",
			`{{panel .SecurityNote}}`,
			"",
			`{{codebox .Pin}}`,
			"",
			`{{button (t "verify.cta") .VerifyURL}}`,
		}, "\n"),
	}); err != nil {
		t.Fatalf("RegisterMarkdown: %v", err)
	}

	// 1. Render English ("en" -> LTR) with XSS attempt in interpolated variable
	enMsg, err := reg.RenderLocalizedMarkdown("en", "verify_account", map[string]any{
		"Name":         "Alice <script>alert(1)</script>",
		"SecurityNote": "Request IP: **203.0.113.5**",
		"Pin":          "739201",
		"VerifyURL":    "https://rawgo.dev/verify?u=alice",
	})
	if err != nil {
		t.Fatalf("RenderLocalizedMarkdown en: %v", err)
	}
	enMsg.From = "noreply@rawgo.local"
	enMsg.To = []string{"alice@example.org"}

	if enMsg.Locale != "en" || enMsg.Direction != mail.DirectionLTR || enMsg.Headers["Content-Language"] != "en" {
		t.Fatalf("unexpected en metadata: locale=%q dir=%q hdr=%v", enMsg.Locale, enMsg.Direction, enMsg.Headers)
	}
	if !strings.Contains(enMsg.HTMLBody, `<html lang="en" dir="ltr">`) || strings.Contains(enMsg.HTMLBody, "<script>") {
		t.Fatalf("unexpected en HTMLBody:\n%s", enMsg.HTMLBody)
	}
	if !strings.Contains(enMsg.TextBody, "Verify Email (https://rawgo.dev/verify?u=alice)") {
		t.Fatalf("unexpected en TextBody:\n%s", enMsg.TextBody)
	}

	// 2. Render Arabic ("ar-SA" -> falls back to "ar" catalog + infers RTL!)
	arMsg, err := reg.RenderLocalizedMarkdown("ar-SA", "verify_account", map[string]any{
		"Name":         "سارة",
		"SecurityNote": "رمز التحقق صالح لمدة **15 دقيقة**",
		"Pin":          "739201",
		"VerifyURL":    "https://rawgo.dev/verify?u=sara",
	})
	if err != nil {
		t.Fatalf("RenderLocalizedMarkdown ar-SA: %v", err)
	}
	arMsg.From = "noreply@rawgo.local"
	arMsg.To = []string{"sara@example.org"}

	if arMsg.Direction != mail.DirectionRTL || arMsg.Locale != "ar-SA" {
		t.Fatalf("expected RTL direction for ar-SA, got dir=%q locale=%q", arMsg.Direction, arMsg.Locale)
	}
	if !strings.Contains(arMsg.HTMLBody, `<html lang="ar-SA" dir="rtl">`) || !strings.Contains(arMsg.HTMLBody, `<body dir="rtl"`) || !strings.Contains(arMsg.HTMLBody, "text-align:right;direction:rtl;") {
		t.Fatalf("expected RTL attributes and directional alignment in Arabic HTMLBody:\n%s", arMsg.HTMLBody)
	}
	if !strings.Contains(arMsg.Subject, "تأكيد حسابك يا سارة") || !strings.Contains(arMsg.HTMLBody, "مرحباً بك في راوغو") {
		t.Fatalf("expected Arabic catalog translations in Subject and HTMLBody: subj=%q", arMsg.Subject)
	}

	arRaw, err := arMsg.Bytes()
	if err != nil {
		t.Fatalf("arMsg.Bytes: %v", err)
	}
	if !strings.Contains(string(arRaw), "Content-Language: ar-SA\r\n") {
		t.Fatalf("expected Content-Language: ar-SA header in serialized MIME:\n%s", string(arRaw))
	}

	// 3. CRLF header injection in interpolated Subject must fail with ErrHeaderInjection
	if _, err := reg.RenderLocalizedMarkdown("en", "verify_account", map[string]any{
		"Name":         "Evil\r\nBcc: spy@attacker.org",
		"SecurityNote": "note",
		"Pin":          "111111",
		"VerifyURL":    "https://rawgo.dev/verify",
	}); !errors.Is(err, mail.ErrHeaderInjection) {
		t.Fatalf("expected ErrHeaderInjection on subject CRLF injection, got %v", err)
	}
}

func TestMailQueueInlineResourceMaterializationAcrossRetryRecoveryAndMaxMessageBytes(t *testing.T) {
	ctx := context.Background()
	srv, err := mail.NewTestSMTPServer()
	if err != nil {
		t.Fatalf("NewTestSMTPServer: %v", err)
	}
	defer srv.Close()

	// Force transient 451 failure on first delivery so we prove InlineResources[i].Reader
	// survives BOTH initial queueing, disk spool persistence, AND retry execution!
	srv.SetFailNextWithCode(451)

	spoolDir := t.TempDir()
	smtpClient := mail.NewSMTPClient(mail.SMTPOptions{
		Addr:    srv.Addr(),
		TLSMode: mail.TLSModeNone,
	})
	defer smtpClient.Close()

	q, err := mail.NewMailQueue(mail.QueueConfig{
		Transport:       smtpClient,
		SpoolDir:        spoolDir,
		MaxAttempts:     3,
		MaxMessageBytes: 8 * 1024, // 8 KiB strict limit
		BaseRetryDelay:  1 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewMailQueue: %v", err)
	}

	inlinePNG := []byte("\x89PNG\r\n\x1a\nrawgo-inline-badge-binary-payload-0123456789")
	msg := mail.Message{
		From:     "brand@rawgo.local",
		To:       []string{"alice@example.org"},
		Subject:  "Inline CID Persistence & Retry Check",
		TextBody: "Welcome with inline badge.",
		HTMLBody: `<p>Welcome!</p><img src="cid:badge@rawgo.local" alt="Badge">`,
		InlineResources: []mail.InlineResource{
			{
				ContentID:   "badge@rawgo.local",
				Filename:    "badge.png",
				ContentType: "image/png",
				Reader:      bytes.NewReader(inlinePNG), // Streaming io.Reader (no Data slice set by caller)
			},
		},
	}

	jobID, err := q.EnqueueAt(ctx, msg, time.Now().UTC().Add(-time.Millisecond))
	if err != nil {
		t.Fatalf("EnqueueAt valid inline reader message: %v", err)
	}

	// Attempt 1 fails with transient 451 (which consumes the attempt's Reader)
	if !q.ProcessOne(ctx) {
		t.Fatalf("expected ProcessOne attempt 1 to execute")
	}
	st1, ok := q.Inspect(jobID)
	if !ok || st1.Status != mail.StatusDeferredRetry {
		t.Fatalf("expected StatusDeferredRetry after 451, got %+v", st1)
	}

	// Re-open MailQueue from SpoolDir (simulating crash recovery) and run Attempt 2
	time.Sleep(5 * time.Millisecond)
	qRecovered, err := mail.NewMailQueue(mail.QueueConfig{
		Transport:       smtpClient,
		SpoolDir:        spoolDir,
		MaxAttempts:     3,
		MaxMessageBytes: 8 * 1024,
		BaseRetryDelay:  1 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewMailQueue recovery: %v", err)
	}
	if !qRecovered.ProcessOne(ctx) {
		t.Fatalf("expected recovered queue ProcessOne attempt 2 to execute")
	}
	st2, ok := qRecovered.Inspect(jobID)
	if !ok || st2.Status != mail.StatusRelayAccepted {
		t.Fatalf("expected StatusRelayAccepted on attempt 2, got %+v", st2)
	}

	delivered := srv.Messages()
	if len(delivered) != 1 {
		t.Fatalf("expected 1 delivered message on server, got %d", len(delivered))
	}
	parsed, err := mail.ParseMessage(strings.NewReader(delivered[0].RawData), mail.ParseOptions{})
	if err != nil {
		t.Fatalf("ParseMessage delivered MIME: %v", err)
	}
	if len(parsed.InlineResources) != 1 {
		t.Fatalf("expected 1 InlineResource in delivered MIME, got %d:\n%s", len(parsed.InlineResources), delivered[0].RawData)
	}
	if parsed.InlineResources[0].ContentID != "badge@rawgo.local" || !bytes.Equal(parsed.InlineResources[0].Data, inlinePNG) {
		t.Fatalf("inline resource corrupted across queue/retry: cid=%q got=%x want=%x", parsed.InlineResources[0].ContentID, parsed.InlineResources[0].Data, inlinePNG)
	}

	// Enforce MaxMessageBytes in EnqueueAt: oversized bounded Reader must fail with ErrMessageTooLarge without reading entire stream
	var bytesRead atomic.Int64
	hugeReader := &BoundedTrackingReader{total: 10 << 20, readCount: &bytesRead} // 10 MiB source stream
	oversizedInlineMsg := mail.Message{
		From:     "brand@rawgo.local",
		To:       []string{"alice@example.org"},
		Subject:  "Oversized Inline Stream",
		HTMLBody: `<img src="cid:huge@rawgo.local">`,
		InlineResources: []mail.InlineResource{
			{
				ContentID:   "huge@rawgo.local",
				Filename:    "huge.bin",
				ContentType: "application/octet-stream",
				Reader:      hugeReader,
			},
		},
	}
	if _, err := qRecovered.EnqueueAt(ctx, oversizedInlineMsg, time.Now().UTC()); !errors.Is(err, mail.ErrMessageTooLarge) {
		t.Fatalf("expected ErrMessageTooLarge from EnqueueAt on oversized InlineResource.Reader, got %v", err)
	}
	if gotRead := bytesRead.Load(); gotRead > 64*1024 {
		t.Fatalf("expected bounded io.LimitReader to stop reading near 8 KiB, but read %d bytes", gotRead)
	}
}

type BoundedTrackingReader struct {
	total     int64
	emitted   int64
	readCount *atomic.Int64
}

func (r *BoundedTrackingReader) Read(p []byte) (int, error) {
	if r.emitted >= r.total {
		return 0, io.EOF
	}
	rem := r.total - r.emitted
	n := int64(len(p))
	if n > rem {
		n = rem
	}
	for i := int64(0); i < n; i++ {
		p[i] = byte('A' + (i % 26))
	}
	r.emitted += n
	if r.readCount != nil {
		r.readCount.Add(n)
	}
	return int(n), nil
}

func TestSMTPClientStreamingDataMaxMessageBytesAndDotStuffing(t *testing.T) {
	ctx := context.Background()
	srv, err := mail.NewTestSMTPServer()
	if err != nil {
		t.Fatalf("NewTestSMTPServer: %v", err)
	}
	defer srv.Close()

	client := mail.NewSMTPClient(mail.SMTPOptions{
		Addr:            srv.Addr(),
		TLSMode:         mail.TLSModeNone,
		MaxMessageBytes: 6 * 1024, // 6 KiB max MIME size
		MaxIdleConns:    2,
	})
	defer client.Close()

	// 1. Valid streaming message with tricky dot-stuffing patterns (solo ".", "..", ".leading")
	dotBody := strings.Join([]string{
		"Line 1",
		".leading single dot",
		"..",
		".",
		"...triple dots",
		"Final line",
	}, "\r\n")
	validMsg := mail.Message{
		From:     "stream@rawgo.local",
		To:       []string{"alice@example.org"},
		Subject:  "Streaming Dot-Stuffing Check",
		TextBody: dotBody,
		Attachments: []mail.Attachment{
			{
				Filename:    "small.txt",
				ContentType: "text/plain",
				Reader:      strings.NewReader("streamed attachment content\n.dot-in-attachment\n"),
			},
		},
	}
	receipt, err := client.SendMessage(ctx, &validMsg)
	if err != nil || receipt == nil || receipt.Status != mail.StatusRelayAccepted {
		t.Fatalf("expected valid streaming SendMessage to succeed, got receipt=%+v err=%v", receipt, err)
	}

	msgs := srv.Messages()
	if len(msgs) != 1 {
		t.Fatalf("expected 1 received message, got %d", len(msgs))
	}
	parsed, err := mail.ParseMessage(strings.NewReader(msgs[0].RawData), mail.ParseOptions{})
	if err != nil {
		t.Fatalf("ParseMessage after SMTP dot-stuffing: %v", err)
	}
	for _, wantLine := range []string{".leading single dot", "..", "\n.\n", "...triple dots"} {
		normalizedText := "\n" + strings.ReplaceAll(parsed.TextBody, "\r\n", "\n") + "\n"
		if !strings.Contains(normalizedText, wantLine) {
			t.Fatalf("dot-stuffed line %q was corrupted across SMTP DATA wire; got TextBody:\n%q", wantLine, parsed.TextBody)
		}
	}

	// 2. Oversized in-memory message rejected before DATA with ErrMessageTooLarge
	bigInMem := mail.Message{
		From:     "stream@rawgo.local",
		To:       []string{"alice@example.org"},
		Subject:  "Oversized Body",
		TextBody: strings.Repeat("X", 8*1024),
	}
	if _, err := client.SendMessage(ctx, &bigInMem); !errors.Is(err, mail.ErrMessageTooLarge) {
		t.Fatalf("expected ErrMessageTooLarge on oversized in-memory message, got %v", err)
	}

	// 3. Oversized streaming Attachment.Reader aborted mid-DATA BEFORE ".\r\n" with ErrMessageTooLarge!
	var streamedRead atomic.Int64
	streamingOversized := mail.Message{
		From:     "stream@rawgo.local",
		To:       []string{"alice@example.org"},
		Subject:  "Oversized Streaming Reader",
		TextBody: "Small text header, huge attachment stream.",
		Attachments: []mail.Attachment{
			{
				Filename:    "stream.bin",
				ContentType: "application/octet-stream",
				Reader:      &BoundedTrackingReader{total: 5 << 20, readCount: &streamedRead},
			},
		},
	}
	if _, err := client.SendMessage(ctx, &streamingOversized); !errors.Is(err, mail.ErrMessageTooLarge) {
		t.Fatalf("expected ErrMessageTooLarge during streaming DATA write, got %v", err)
	}
	if got := streamedRead.Load(); got > 128*1024 {
		t.Fatalf("expected streaming DATA abort well before reading 5 MiB, read %d bytes", got)
	}
	// Ensure aborted DATA never committed a message on TestSMTPServer
	if len(srv.Messages()) != 1 {
		t.Fatalf("expected aborted oversized DATA stream NOT to be accepted by server, got %d messages", len(srv.Messages()))
	}

	// 4. Subsequent valid message still succeeds cleanly on a new connection
	followUp := mail.Message{
		From:     "stream@rawgo.local",
		To:       []string{"alice@example.org"},
		Subject:  "Healthy Follow-up After Abort",
		TextBody: "Connection pool recovered cleanly.",
	}
	if err := client.Send(ctx, followUp); err != nil {
		t.Fatalf("expected follow-up Send after DATA abort to succeed, got %v", err)
	}
	if len(srv.Messages()) != 2 {
		t.Fatalf("expected 2 total valid messages on server, got %d", len(srv.Messages()))
	}
}

func TestMailQueueReconcileBounceAndComplaintWithPersistenceAndSuppression(t *testing.T) {
	ctx := context.Background()
	mem := mail.NewMemoryTransport()
	spoolDir := t.TempDir()
	supp := mail.NewSuppressionList()

	var observedEvents []mail.MailEvent
	q, err := mail.NewMailQueue(mail.QueueConfig{
		Transport:       mem,
		SpoolDir:        spoolDir,
		SuppressionList: supp,
		Observer: func(ev mail.MailEvent) {
			observedEvents = append(observedEvents, ev)
		},
	})
	if err != nil {
		t.Fatalf("NewMailQueue: %v", err)
	}

	// Enqueue & deliver Job 1 (explicit angle-bracketed MessageID)
	job1ID, err := q.Enqueue(ctx, mail.Message{
		From:      "notifications@rawgo.local",
		To:        []string{"hardbounce@example.org"},
		Subject:   "Welcome Notice",
		MessageID: "<msg-bounce-001@rawgo.local>",
		TextBody:  "Hello!",
	})
	if err != nil {
		t.Fatalf("Enqueue job1: %v", err)
	}

	// Enqueue & deliver Job 2 (auto-generated MessageID captured on receipt)
	job2ID, err := q.Enqueue(ctx, mail.Message{
		From:     "newsletter@rawgo.local",
		To:       []string{"complainer@example.org"},
		Subject:  "Product Update",
		TextBody: "Monthly digest.",
	})
	if err != nil {
		t.Fatalf("Enqueue job2: %v", err)
	}

	for q.ProcessOne(ctx) {
	}

	j1Before, _ := q.Inspect(job1ID)
	j2Before, _ := q.Inspect(job2ID)
	if j1Before.Status != mail.StatusRelayAccepted || j2Before.Status != mail.StatusRelayAccepted {
		t.Fatalf("expected both jobs in StatusRelayAccepted, got j1=%s j2=%s", j1Before.Status, j2Before.Status)
	}
	if j2Before.MessageID == "" {
		t.Fatalf("expected auto-generated outbound MessageID to be stored on QueuedMailJob")
	}

	// 1. Reconcile Hard Bounce against Job 1 using unbracketed OriginalMessageID (testing <id> vs id normalization!)
	matched1, err := q.ReconcileBounce(mail.BounceReport{
		Kind:              mail.BounceHard,
		FinalRecipient:    "hardbounce@example.org",
		Action:            "failed",
		Status:            "5.1.1",
		DiagnosticCode:    "smtp; 550 5.1.1 User unknown",
		OriginalMessageID: "msg-bounce-001@rawgo.local", // without < >
	})
	if err != nil || !matched1 {
		t.Fatalf("ReconcileBounce job1 = (%v, %v), want (true, nil)", matched1, err)
	}

	j1After, _ := q.Inspect(job1ID)
	if j1After.Status != mail.StatusBounced || j1After.Bounce == nil || j1After.BouncedAt == nil {
		t.Fatalf("expected job1 transitioned to StatusBounced with metadata, got %+v", j1After)
	}
	if !supp.IsSuppressed("hardbounce@example.org") {
		t.Fatalf("expected hardbounce@example.org to be added to SuppressionList")
	}

	// 2. Parse an ARF Abuse Complaint MIME message referencing Job 2's MessageID with <...> and reconcile
	arfRaw := strings.Join([]string{
		"From: abuse-desk@isp.example",
		"To: fbl@rawgo.local",
		"Subject: FW: Product Update",
		"MIME-Version: 1.0",
		`Content-Type: multipart/report; report-type=feedback-report; boundary="arfbound"`,
		"",
		"--arfbound",
		"Content-Type: text/plain; charset=utf-8",
		"",
		"Abuse feedback report.",
		"--arfbound",
		"Content-Type: message/feedback-report",
		"",
		"Feedback-Type: abuse",
		"Original-Rcpt-To: complainer@example.org",
		"Original-Message-ID: <" + j2Before.MessageID + ">",
		"--arfbound--",
		"",
	}, "\r\n")

	parsedARF, err := mail.ParseMessage(strings.NewReader(arfRaw), mail.ParseOptions{})
	if err != nil {
		t.Fatalf("ParseMessage ARF: %v", err)
	}
	complaintReport, isBounce := mail.ParseBounce(parsedARF)
	if !isBounce || complaintReport.Kind != mail.BounceComplaint {
		t.Fatalf("expected BounceComplaint from ParseBounce, got isBounce=%v %+v", isBounce, complaintReport)
	}

	matched2, err := q.ReconcileBounce(*complaintReport)
	if err != nil || !matched2 {
		t.Fatalf("ReconcileBounce job2 = (%v, %v), want (true, nil)", matched2, err)
	}

	j2After, _ := q.Inspect(job2ID)
	if j2After.Status != mail.StatusComplained || j2After.Bounce == nil || j2After.Bounce.FeedbackType != "abuse" {
		t.Fatalf("expected job2 transitioned to StatusComplained, got %+v", j2After)
	}
	if !supp.IsSuppressed("complainer@example.org") {
		t.Fatalf("expected complainer@example.org to be added to SuppressionList")
	}

	// 3. Unknown OriginalMessageID returns (false, nil)
	matchedUnknown, err := q.ReconcileBounce(mail.BounceReport{
		Kind:              mail.BounceSoft,
		OriginalMessageID: "<non-existent-id@rawgo.local>",
	})
	if err != nil || matchedUnknown {
		t.Fatalf("expected (false, nil) for unknown OriginalMessageID, got (%v, %v)", matchedUnknown, err)
	}

	// 4. Verify durable SpoolDir persistence across MailQueue restart
	qReloaded, err := mail.NewMailQueue(mail.QueueConfig{
		Transport: mem,
		SpoolDir:  spoolDir,
	})
	if err != nil {
		t.Fatalf("NewMailQueue reload: %v", err)
	}
	j1Reloaded, ok1 := qReloaded.Inspect(job1ID)
	j2Reloaded, ok2 := qReloaded.Inspect(job2ID)
	if !ok1 || j1Reloaded.Status != mail.StatusBounced || !ok2 || j2Reloaded.Status != mail.StatusComplained {
		t.Fatalf("expected StatusBounced and StatusComplained persisted across reload, got j1=%+v j2=%+v", j1Reloaded, j2Reloaded)
	}
	st := qReloaded.Stats()
	if st.BouncedCount != 1 || st.ComplainedCount != 1 {
		t.Fatalf("expected Stats BouncedCount=1 ComplainedCount=1, got %+v", st)
	}
	if len(observedEvents) == 0 {
		t.Fatalf("expected lifecycle observer events")
	}
}

func TestMailQueueConcurrentProcessOneReconcileBounceAndObserver(t *testing.T) {
	ctx := context.Background()
	mem := mail.NewMemoryTransport()
	spoolDir := t.TempDir()
	supp := mail.NewSuppressionList()

	var (
		qPtr          atomic.Pointer[mail.MailQueue]
		observedCount atomic.Int64
		bouncedEvents atomic.Int64
	)

	q, err := mail.NewMailQueue(mail.QueueConfig{
		Transport:       mem,
		SpoolDir:        spoolDir,
		SuppressionList: supp,
		Observer: func(ev mail.MailEvent) {
			observedCount.Add(1)
			if ev.Kind == mail.EventBounced || ev.Kind == mail.EventComplained {
				bouncedEvents.Add(1)
			}
			// Exercise every MailEvent field and re-entrantly query queue state under -race
			_ = string(ev.Kind) + ev.MessageID + ev.JobID + string(ev.Status) + ev.Error
			_ = ev.RecipientCount + ev.AcceptedCount + ev.RejectedCount
			_ = ev.Duration
			_ = ev.Timestamp
			if mq := qPtr.Load(); mq != nil && ev.JobID != "" {
				if jobSnap, ok := mq.Inspect(ev.JobID); ok {
					_ = jobSnap.Status
					_ = len(jobSnap.AcceptedRecipients) + len(jobSnap.RemainingRecipients)
					if jobSnap.Bounce != nil {
						_ = jobSnap.Bounce.OriginalMessageID + jobSnap.Bounce.FinalRecipient
					}
				}
				_ = mq.Stats()
			}
		},
	})
	if err != nil {
		t.Fatalf("NewMailQueue: %v", err)
	}
	qPtr.Store(q)

	const numJobs = 48
	msgIDs := make([]string, numJobs)
	for i := 0; i < numJobs; i++ {
		msgIDs[i] = fmt.Sprintf("msg-conc-%03d@rawgo.local", i)
		_, err := q.Enqueue(ctx, mail.Message{
			From:      "ops@rawgo.local",
			To:        []string{fmt.Sprintf("user-%03d@example.org", i)},
			Subject:   fmt.Sprintf("Notice %d", i),
			MessageID: "<" + msgIDs[i] + ">",
			TextBody:  "Concurrent queue stress payload.",
		})
		if err != nil {
			t.Fatalf("Enqueue %d: %v", i, err)
		}
	}

	var wg sync.WaitGroup
	// Concurrent workers draining queue via ProcessOne
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for q.ProcessOne(ctx) {
			}
		}()
	}

	// Concurrent bounce/complaint reconcilers racing directly with ProcessOne & Observer
	deadline := time.Now().Add(10 * time.Second)
	for r := 0; r < 4; r++ {
		r := r
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := r; i < numJobs; i += 4 {
				kind := mail.BounceHard
				if i%3 == 0 {
					kind = mail.BounceComplaint
				} else if i%5 == 0 {
					kind = mail.BounceSoft
				}
				origID := msgIDs[i]
				if i%2 == 0 {
					origID = "<" + origID + ">"
				}
				// Poll while ProcessOne is concurrently accepting jobs so ProcessOne's emitEvent
				// and ReconcileBounce's mutation + emitEvent overlap directly under -race.
				var matched bool
				for time.Now().Before(deadline) {
					var rErr error
					matched, rErr = q.ReconcileBounce(mail.BounceReport{
						Kind:              kind,
						FinalRecipient:    fmt.Sprintf("user-%03d@example.org", i),
						Action:            "failed",
						Status:            "5.1.1",
						DiagnosticCode:    "smtp; 550 5.1.1 concurrent test",
						OriginalMessageID: origID,
					})
					if rErr != nil {
						t.Errorf("ReconcileBounce(%d): %v", i, rErr)
						return
					}
					if matched {
						break
					}
					runtime.Gosched()
				}
				if !matched {
					t.Errorf("timed out waiting for ReconcileBounce(%d) to match %q", i, origID)
					return
				}
				// For non-complaint bounces, immediately race a follow-up BounceComplaint upgrade
				// against the in-flight EventBounced observer emission!
				if kind != mail.BounceComplaint {
					_, cErr := q.ReconcileBounce(mail.BounceReport{
						Kind:              mail.BounceComplaint,
						FinalRecipient:    fmt.Sprintf("user-%03d@example.org", i),
						FeedbackType:      "abuse",
						OriginalMessageID: origID,
					})
					if cErr != nil {
						t.Errorf("ReconcileBounce complaint upgrade(%d): %v", i, cErr)
						return
					}
				}
			}
		}()
	}

	wg.Wait()

	// Drain any remaining scheduled items
	for q.ProcessOne(ctx) {
	}

	if observedCount.Load() == 0 || bouncedEvents.Load() == 0 {
		t.Fatalf("expected concurrent observer events (observed=%d, bounced=%d)", observedCount.Load(), bouncedEvents.Load())
	}
}
