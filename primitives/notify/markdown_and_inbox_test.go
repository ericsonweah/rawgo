package notify

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestFormatMarkdownForChannelAllTargetsAndXSSDefense(t *testing.T) {
	md := strings.Join([]string{
		"## Deployment Summary",
		"",
		"Build **#42** deployed with *zero* downtime and `v2.4.0`.",
		"- Verified [Release Notes](https://example.com/releases/42)",
		"- Blocked [Evil Link](javascript:alert(1)) and [Data Link](data:text/html;base64,PHNjcmlwdD4=)",
		"",
		"<script>alert('xss')</script><img src=x onerror=alert(1)>",
	}, "\n")

	t.Run("mail produces safe HTML and plain text multipart/alternative", func(t *testing.T) {
		out := FormatMarkdownForChannel(ChannelMail, "Prod Alert <admin>", md, "https://example.com/deployments/42")
		if !out.MultipartAlternative {
			t.Fatalf("expected MultipartAlternative=true for mail channel")
		}
		if out.ContentType != "multipart/alternative" {
			t.Fatalf("expected multipart/alternative content type, got %q", out.ContentType)
		}
		if !strings.Contains(out.HTMLBody, "<strong>#42</strong>") || !strings.Contains(out.HTMLBody, "<em>zero</em>") || !strings.Contains(out.HTMLBody, "<code>v2.4.0</code>") {
			t.Fatalf("expected inline markdown HTML tags in mail HTMLBody, got: %s", out.HTMLBody)
		}
		if !strings.Contains(out.HTMLBody, `href="https://example.com/releases/42"`) {
			t.Fatalf("expected safe https link in mail HTMLBody, got: %s", out.HTMLBody)
		}
		if strings.Contains(strings.ToLower(out.HTMLBody), "javascript:") || strings.Contains(strings.ToLower(out.HTMLBody), "data:text/html") {
			t.Fatalf("expected unsafe schemes stripped from mail HTMLBody, got: %s", out.HTMLBody)
		}
		if strings.Contains(out.HTMLBody, "<script>") || strings.Contains(out.HTMLBody, "<img ") {
			t.Fatalf("expected raw HTML tags escaped in mail HTMLBody, got: %s", out.HTMLBody)
		}
		if !strings.Contains(out.TextBody, "Release Notes (https://example.com/releases/42)") {
			t.Fatalf("expected label (url) in mail TextBody, got: %s", out.TextBody)
		}
		if !strings.Contains(out.TextBody, "https://example.com/deployments/42") {
			t.Fatalf("expected action URL in mail TextBody, got: %s", out.TextBody)
		}
	})

	t.Run("in_app produces safe HTML fragment plus sanitized Markdown", func(t *testing.T) {
		out := FormatMarkdownForChannel(ChannelInApp, "Security Notice", md, "javascript:evil()")
		if out.ActionURL != "" {
			t.Fatalf("expected javascript: ActionURL sanitized to empty string, got %q", out.ActionURL)
		}
		if out.HTMLBody == "" || out.MarkdownBody == "" {
			t.Fatalf("expected non-empty HTMLBody and MarkdownBody for in_app")
		}
		if strings.Contains(out.HTMLBody, "<script>") || strings.Contains(strings.ToLower(out.HTMLBody), "javascript:") {
			t.Fatalf("expected XSS and javascript: blocked in in_app HTMLBody: %s", out.HTMLBody)
		}
		if strings.Contains(strings.ToLower(out.MarkdownBody), "javascript:") || strings.Contains(out.MarkdownBody, "<script>") {
			t.Fatalf("expected XSS and javascript: blocked in in_app MarkdownBody: %s", out.MarkdownBody)
		}
	})

	t.Run("sms and push produce compact Title: body — url plain text", func(t *testing.T) {
		for _, ch := range []string{ChannelSMS, ChannelPush} {
			out := FormatMarkdownForChannel(ch, "Invoice Ready", "Pay **now** for `INV-9`", "https://pay.example.com/inv/9")
			want := "Invoice Ready: Pay now for INV-9 — https://pay.example.com/inv/9"
			if out.TextBody != want {
				t.Fatalf("channel %s TextBody mismatch:\ngot:  %q\nwant: %q", ch, out.TextBody, want)
			}
			if out.HTMLBody != "" || out.MultipartAlternative {
				t.Fatalf("expected no HTMLBody or MultipartAlternative on %s", ch)
			}
		}
	})

	t.Run("webhook and chat produce structured Markdown", func(t *testing.T) {
		for _, ch := range []string{ChannelWebhook, ChannelChat} {
			out := FormatMarkdownForChannel(ch, "Incident Resolved", "Service **api-gw** is healthy.", "https://status.example.com/inc/1")
			if out.ContentType != "text/markdown" {
				t.Fatalf("expected text/markdown for %s, got %q", ch, out.ContentType)
			}
			if !strings.Contains(out.MarkdownBody, "### **Incident Resolved**") ||
				!strings.Contains(out.MarkdownBody, "**api-gw**") ||
				!strings.Contains(out.MarkdownBody, "[Open Link](https://status.example.com/inc/1)") {
				t.Fatalf("unexpected structured Markdown for %s: %s", ch, out.MarkdownBody)
			}
		}
	})

	t.Run("SanitizeNotificationURL blocks dangerous schemes", func(t *testing.T) {
		blocked := []string{
			"javascript:alert(1)",
			"JAVASCRIPT:alert(1)",
			"vbscript:msgbox(1)",
			"data:text/html,<script>alert(1)</script>",
			"file:///etc/passwd",
			"http://",
			"mailto:not-an-email",
			"https://example.com/\r\nInjected: header",
			"https://example.com/\"onclick=\"alert(1)",
		}
		for _, raw := range blocked {
			if got := SanitizeNotificationURL(raw); got != "" {
				t.Fatalf("expected URL %q to be blocked, got %q", raw, got)
			}
		}
		allowed := []string{
			"https://example.com/path?x=1&y=2",
			"http://localhost:8080/callback",
			"mailto:security@example.com",
		}
		for _, raw := range allowed {
			if got := SanitizeNotificationURL(raw); got != raw {
				t.Fatalf("expected URL %q to be allowed, got %q", raw, got)
			}
		}
	})
}

func TestDispatcherPerChannelMarkdownEnvelopesAndTemplateRenderer(t *testing.T) {
	ctx := context.Background()
	tr := NewTemplateRenderer()
	if err := tr.Register(Template{
		ID:           "deploy.notice",
		Locale:       "en",
		Title:        "Deploy {{version}}",
		MarkdownBody: "Hello **{{user}}**, check [Logs](https://logs.example.com/{{version}})!",
		ActionURL:    "https://app.example.com/deploys/{{version}}",
	}); err != nil {
		t.Fatalf("Register template failed: %v", err)
	}

	cfg := DefaultConfig()
	cfg.ContentRenderer = tr
	cfg.StoreInInboxByDefault = true
	d, err := New(cfg)
	if err != nil {
		t.Fatalf("New dispatcher failed: %v", err)
	}

	var mu sync.Mutex
	captured := make(map[string]DeliveryEnvelope)
	recordHandler := func(name string) ChannelConfig {
		return ChannelConfig{
			Name:    name,
			Enabled: true,
			Handler: HandlerFunc{
				ChannelName: name,
				Fn: func(_ context.Context, env DeliveryEnvelope) (HandlerResult, error) {
					mu.Lock()
					captured[name] = env
					mu.Unlock()
					return HandlerResult{Confirmed: true}, nil
				},
			},
		}
	}
	for _, ch := range []string{ChannelMail, ChannelSMS, ChannelChat} {
		if err := d.RegisterHandler(recordHandler(ch)); err != nil {
			t.Fatalf("RegisterHandler(%s): %v", ch, err)
		}
	}

	rep, err := d.Send(ctx, Request{
		TenantID:    "t1",
		RecipientID: "u1",
		Locale:      "en",
		TemplateID:  "deploy.notice",
		Payload: map[string]any{
			"version": "v9.1",
			"user":    "Ada",
		},
		Channels: []string{ChannelMail, ChannelInApp, ChannelSMS, ChannelChat},
	})
	if err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	if rep.ConfirmedCount != 4 {
		t.Fatalf("expected 4 confirmed channel deliveries, got %d", rep.ConfirmedCount)
	}

	if mailEnv := captured[ChannelMail]; !mailEnv.MultipartAlternative || !strings.Contains(mailEnv.HTMLBody, "<strong>Ada</strong>") || !strings.Contains(mailEnv.Body, "Logs (https://logs.example.com/v9.1)") {
		t.Fatalf("unexpected mail envelope: %+v", mailEnv)
	}
	if smsEnv := captured[ChannelSMS]; smsEnv.Body != "Deploy v9.1: Hello Ada, check Logs! — https://app.example.com/deploys/v9.1" {
		t.Fatalf("unexpected sms envelope body: %q", smsEnv.Body)
	}
	if chatEnv := captured[ChannelChat]; !strings.Contains(chatEnv.MarkdownBody, "### **Deploy v9.1**") {
		t.Fatalf("unexpected chat envelope markdown: %q", chatEnv.MarkdownBody)
	}

	inbox := d.ListForTenantRecipient("t1", "u1", false)
	if len(inbox) != 1 {
		t.Fatalf("expected 1 stored in_app notification, got %d", len(inbox))
	}
	if !strings.Contains(inbox[0].HTMLBody, "<strong>Ada</strong>") || !strings.Contains(inbox[0].MarkdownBody, "**Ada**") {
		t.Fatalf("expected sanitized HTMLBody and MarkdownBody persisted in inbox item: %+v", inbox[0])
	}
}

func TestOptOutAndExpirationNeverStoreInInbox(t *testing.T) {
	ctx := context.Background()
	prefs := NewMemoryPreferenceStore()
	const tenant = "acme"

	// Global opt-out user
	prefs.Set(RecipientPreferences{
		TenantID:     tenant,
		RecipientID:  "user-global-optout",
		GlobalOptOut: true,
	})
	// Category opt-out user
	prefs.Set(RecipientPreferences{
		TenantID:       tenant,
		RecipientID:    "user-cat-optout",
		CategoryOptOut: map[string]bool{"marketing": true},
	})
	// In-app channel opt-out user
	prefs.Set(RecipientPreferences{
		TenantID:      tenant,
		RecipientID:   "user-inapp-optout",
		ChannelOptOut: map[string]bool{"in_app": true},
	})
	// Missing explicit consent user
	prefs.Set(RecipientPreferences{
		TenantID:    tenant,
		RecipientID: "user-no-consent",
	})

	cfg := DefaultConfig()
	cfg.PreferenceProvider = prefs
	cfg.StoreInInboxByDefault = true
	d, err := New(cfg)
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	if err := d.RegisterCategoryPolicy(CategoryPolicy{
		Category:             "promos",
		RequireExplicitOptIn: true,
	}); err != nil {
		t.Fatalf("RegisterCategoryPolicy failed: %v", err)
	}

	now := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	past := now.Add(-5 * time.Minute)
	storeTrue := true

	cases := []struct {
		name string
		req  Request
	}{
		{
			name: "GlobalOptOut suppresses inbox storage",
			req: Request{
				TenantID:     tenant,
				RecipientID:  "user-global-optout",
				Title:        "Sale",
				Body:         "50% off",
				Category:     "general",
				Channels:     []string{"in_app"},
				StoreInInbox: &storeTrue,
				Now:          now,
			},
		},
		{
			name: "CategoryOptOut suppresses inbox storage",
			req: Request{
				TenantID:     tenant,
				RecipientID:  "user-cat-optout",
				Title:        "Newsletter",
				Body:         "Weekly digest",
				Category:     "marketing",
				Channels:     []string{"in_app"},
				StoreInInbox: &storeTrue,
				Now:          now,
			},
		},
		{
			name: "InApp ChannelOptOut suppresses inbox storage",
			req: Request{
				TenantID:     tenant,
				RecipientID:  "user-inapp-optout",
				Title:        "Ping",
				Body:         "Check dashboard",
				Category:     "general",
				Channels:     []string{"in_app"},
				StoreInInbox: &storeTrue,
				Now:          now,
			},
		},
		{
			name: "MissingExplicitConsent suppresses inbox storage",
			req: Request{
				TenantID:     tenant,
				RecipientID:  "user-no-consent",
				Title:        "Promo",
				Body:         "Opt-in required",
				Category:     "promos",
				Channels:     []string{"in_app"},
				StoreInInbox: &storeTrue,
				Now:          now,
			},
		},
		{
			name: "Expired request rejected before inbox storage",
			req: Request{
				TenantID:     tenant,
				RecipientID:  "user-expired",
				Title:        "OTP",
				Body:         "Expired code",
				Channels:     []string{"in_app"},
				StoreInInbox: &storeTrue,
				Now:          now,
				ExpiresAt:    &past,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _ = d.Send(ctx, tc.req)
			if got := d.ListForTenantRecipient(tc.req.TenantID, tc.req.RecipientID, false); len(got) != 0 {
				t.Fatalf("%s: expected 0 inbox notifications, got %d (%+v)", tc.name, len(got), got)
			}
			if unread := d.UnreadCount(tc.req.TenantID, tc.req.RecipientID); unread != 0 {
				t.Fatalf("%s: expected UnreadCount=0, got %d", tc.name, unread)
			}
		})
	}
	if total := d.InboxStore().Count(); total != 0 {
		t.Fatalf("expected 0 total stored notifications across all suppressed/expired sends, got %d", total)
	}
}

func TestInboxStoreLifecyclePaginationFileReloadAndPruning(t *testing.T) {
	ctx := context.Background()
	inboxPath := filepath.Join(t.TempDir(), "inbox.json")

	fileStore, err := NewFileInboxStore(inboxPath, 100)
	if err != nil {
		t.Fatalf("NewFileInboxStore failed: %v", err)
	}

	cfg := DefaultConfig()
	cfg.InboxStore = fileStore
	d, err := New(cfg)
	if err != nil {
		t.Fatalf("New dispatcher failed: %v", err)
	}

	baseTime := time.Now().UTC().Add(-1 * time.Minute)
	expSoon := baseTime.Add(10 * time.Minute)
	expLater := baseTime.Add(2 * time.Hour)

	var ids []string
	for i := 1; i <= 5; i++ {
		exp := &expLater
		if i == 1 {
			exp = &expSoon
		}
		rep, err := d.Send(ctx, Request{
			TenantID:     "tenant-a",
			RecipientID:  "alice",
			Title:        "Msg " + string(rune('0'+i)),
			MarkdownBody: "Body **#" + string(rune('0'+i)) + "**",
			Channels:     []string{"in_app"},
			Now:          baseTime.Add(time.Duration(i) * time.Second),
			ExpiresAt:    exp,
		})
		if err != nil {
			t.Fatalf("Send %d failed: %v", i, err)
		}
		ids = append(ids, rep.Recipients[0].NotificationID)
	}

	// Cross-tenant & cross-recipient noise
	_, _ = d.Send(ctx, Request{
		TenantID:    "tenant-b",
		RecipientID: "alice",
		Title:       "Other Tenant",
		Body:        "Hidden",
		Channels:    []string{"in_app"},
		Now:         baseTime.Add(10 * time.Second),
	})
	_, _ = d.Send(ctx, Request{
		TenantID:    "tenant-a",
		RecipientID: "bob",
		Title:       "Other User",
		Body:        "Hidden",
		Channels:    []string{"in_app"},
		Now:         baseTime.Add(11 * time.Second),
	})

	if got := d.UnreadCount("tenant-a", "alice"); got != 5 {
		t.Fatalf("expected UnreadCount=5, got %d", got)
	}

	// Cursor pagination (2 items per page, newest first: Msg 5, Msg 4 -> Msg 3, Msg 2 -> Msg 1)
	p1, err := d.ListInboxPage("tenant-a", "alice", InboxPageOptions{Limit: 2, Now: baseTime.Add(1 * time.Minute)})
	if err != nil {
		t.Fatalf("ListInboxPage p1 failed: %v", err)
	}
	if len(p1.Items) != 2 || !p1.HasMore || p1.NextCursor == "" || p1.Items[0].Title != "Msg 5" || p1.Items[1].Title != "Msg 4" {
		t.Fatalf("unexpected page 1: %+v", p1)
	}

	p2, err := d.ListInboxPage("tenant-a", "alice", InboxPageOptions{Limit: 2, Cursor: p1.NextCursor, Now: baseTime.Add(1 * time.Minute)})
	if err != nil {
		t.Fatalf("ListInboxPage p2 failed: %v", err)
	}
	if len(p2.Items) != 2 || !p2.HasMore || p2.Items[0].Title != "Msg 3" || p2.Items[1].Title != "Msg 2" {
		t.Fatalf("unexpected page 2: %+v", p2)
	}

	p3, err := d.ListInboxPage("tenant-a", "alice", InboxPageOptions{Limit: 2, Cursor: p2.NextCursor, Now: baseTime.Add(1 * time.Minute)})
	if err != nil {
		t.Fatalf("ListInboxPage p3 failed: %v", err)
	}
	if len(p3.Items) != 1 || p3.HasMore || p3.Items[0].Title != "Msg 1" {
		t.Fatalf("unexpected page 3: %+v", p3)
	}

	// Offset pagination check
	pOffset, err := d.ListInboxPage("tenant-a", "alice", InboxPageOptions{Limit: 2, Offset: 1, Now: baseTime.Add(1 * time.Minute)})
	if err != nil || len(pOffset.Items) != 2 || pOffset.Items[0].Title != "Msg 4" || pOffset.Items[1].Title != "Msg 3" {
		t.Fatalf("unexpected offset page: %+v (err=%v)", pOffset, err)
	}

	// MarkRead -> MarkUnread -> MarkAllRead -> Dismiss
	if _, err := d.MarkReadForTenantRecipient("tenant-a", "alice", ids[4]); err != nil {
		t.Fatalf("MarkReadForTenantRecipient failed: %v", err)
	}
	if got := d.UnreadCount("tenant-a", "alice"); got != 4 {
		t.Fatalf("expected UnreadCount=4 after MarkRead, got %d", got)
	}
	if !d.MarkUnread("tenant-a", "alice", ids[4]) {
		t.Fatalf("expected MarkUnread to return true")
	}
	if got := d.UnreadCount("tenant-a", "alice"); got != 5 {
		t.Fatalf("expected UnreadCount=5 after MarkUnread, got %d", got)
	}
	if updated := d.MarkAllRead("tenant-a", "alice"); updated != 5 {
		t.Fatalf("expected MarkAllRead to update 5 items, got %d", updated)
	}
	if got := d.UnreadCount("tenant-a", "alice"); got != 0 {
		t.Fatalf("expected UnreadCount=0 after MarkAllRead, got %d", got)
	}

	// Mark 1 unread again, then dismiss another
	_ = d.MarkUnread("tenant-a", "alice", ids[3])
	if !d.Dismiss("tenant-a", "alice", ids[2]) {
		t.Fatalf("expected Dismiss to succeed")
	}
	// Cross-tenant dismiss must fail
	if d.Dismiss("tenant-b", "alice", ids[4]) {
		t.Fatalf("expected cross-tenant Dismiss to return false")
	}
	if _, err := d.GetForTenantRecipient("tenant-b", "alice", ids[4]); !errors.Is(err, ErrCrossTenantAccess) {
		t.Fatalf("expected ErrCrossTenantAccess, got %v", err)
	}

	unreadPage, err := d.ListInboxPage("tenant-a", "alice", InboxPageOptions{UnreadOnly: true, Now: baseTime.Add(1 * time.Minute)})
	if err != nil || len(unreadPage.Items) != 1 || unreadPage.Items[0].ID != ids[3] {
		t.Fatalf("expected only ids[3] in UnreadOnly page, got %+v (err=%v)", unreadPage, err)
	}

	// Reload FileInboxStore from disk and verify full durability of Read, Unread, Dismissed, and PruneExpired
	reloadedStore, err := NewFileInboxStore(inboxPath, 100)
	if err != nil {
		t.Fatalf("reload NewFileInboxStore failed: %v", err)
	}
	reloadedCfg := DefaultConfig()
	reloadedCfg.InboxStore = reloadedStore
	d2, err := New(reloadedCfg)
	if err != nil {
		t.Fatalf("New d2 failed: %v", err)
	}
	if got := d2.UnreadCount("tenant-a", "alice"); got != 1 {
		t.Fatalf("expected reloaded UnreadCount=1, got %d", got)
	}
	activeBeforePrune := d2.ListForTenantRecipient("tenant-a", "alice", false)
	if len(activeBeforePrune) != 4 { // 5 minus 1 dismissed
		t.Fatalf("expected 4 non-dismissed items after reload, got %d", len(activeBeforePrune))
	}

	// PruneExpiredInbox past expSoon (removes Msg 1)
	if pruned := d2.PruneExpiredInbox(baseTime.Add(15 * time.Minute)); pruned != 1 {
		t.Fatalf("expected PruneExpiredInbox to remove 1 item, got %d", pruned)
	}
	afterPrune, err := d2.ListInboxPage("tenant-a", "alice", InboxPageOptions{Now: baseTime.Add(15 * time.Minute)})
	if err != nil || afterPrune.TotalCount != 3 {
		t.Fatalf("expected 3 remaining active items after prune, got %+v (err=%v)", afterPrune, err)
	}
}

func TestChannelRateLimiterTokenBucketAndConcurrency(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 11, 13, 18, 0, 0, 0, time.UTC)

	rl := NewChannelRateLimiter(map[string]ChannelRateLimit{
		ChannelSMS: {RatePerSecond: 2.0, Burst: 2}, // 1 token every 500ms, burst 2
	})

	if !rl.Allow(ChannelSMS, t0) || !rl.Allow(ChannelSMS, t0) {
		t.Fatalf("expected initial burst of 2 SMS tokens to succeed")
	}
	allowed, retryAfter := rl.Reserve(ChannelSMS, t0)
	if allowed || retryAfter < 450*time.Millisecond || retryAfter > 550*time.Millisecond {
		t.Fatalf("expected 3rd SMS to throttle with ~500ms retryAfter, got allowed=%v retryAfter=%v", allowed, retryAfter)
	}
	// Unconfigured channels remain unlimited
	for i := 0; i < 10; i++ {
		if !rl.Allow(ChannelMail, t0) {
			t.Fatalf("expected unconfigured mail channel to remain unlimited")
		}
	}
	// Advance 500ms -> 1 token refilled
	if !rl.Allow(ChannelSMS, t0.Add(500*time.Millisecond)) {
		t.Fatalf("expected 1 SMS token refilled after 500ms")
	}

	// End-to-end Dispatcher integration: SMS throttles to OutcomeDeferred while in_app still delivers!
	var smsSent atomic.Int32
	cfg := DefaultConfig()
	cfg.ChannelRateLimits = map[string]ChannelRateLimit{
		ChannelSMS: {RatePerSecond: 1.0, Burst: 1},
	}
	d, err := New(cfg)
	if err != nil {
		t.Fatalf("New dispatcher failed: %v", err)
	}
	if err := d.RegisterHandler(ChannelConfig{
		Name:    ChannelSMS,
		Enabled: true,
		Handler: HandlerFunc{
			ChannelName: ChannelSMS,
			Fn: func(_ context.Context, _ DeliveryEnvelope) (HandlerResult, error) {
				smsSent.Add(1)
				return HandlerResult{Confirmed: true}, nil
			},
		},
	}); err != nil {
		t.Fatalf("RegisterHandler(sms): %v", err)
	}

	// First send at t0: both sms and in_app succeed
	rep1, err := d.Send(ctx, Request{
		RecipientID: "u1",
		Title:       "Alert 1",
		Body:        "First",
		Channels:    []string{ChannelSMS, ChannelInApp},
		Now:         t0,
	})
	if err != nil || rep1.ConfirmedCount != 2 {
		t.Fatalf("expected first send confirmed on both channels, got rep=%+v err=%v", rep1, err)
	}

	// Second send at t0: sms is deferred by ChannelRateLimiter, while in_app still confirms!
	rep2, err := d.Send(ctx, Request{
		RecipientID: "u1",
		Title:       "Alert 2",
		Body:        "Second",
		Channels:    []string{ChannelSMS, ChannelInApp},
		Now:         t0,
	})
	if err != nil {
		t.Fatalf("expected deferred outcome not to return hard error, got %v", err)
	}
	if rep2.DeferredCount != 1 || rep2.ConfirmedCount != 1 {
		t.Fatalf("expected 1 deferred (sms) and 1 confirmed (in_app), got %+v", rep2)
	}
	if smsSent.Load() != 1 {
		t.Fatalf("expected SMS handler invoked only once, got %d", smsSent.Load())
	}

	// Concurrent race stress test on ChannelRateLimiter + Wait
	concRL := NewChannelRateLimiter(map[string]ChannelRateLimit{
		"webhook": {RatePerSecond: 500.0, Burst: 10},
	})
	var wg sync.WaitGroup
	var permitted atomic.Int32
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			wCtx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
			defer cancel()
			if err := concRL.Wait(wCtx, "webhook"); err == nil {
				permitted.Add(1)
			}
		}()
	}
	wg.Wait()
	if permitted.Load() != 16 {
		t.Fatalf("expected all 16 concurrent Wait callers to acquire tokens cleanly, got %d", permitted.Load())
	}
}

func TestSetChannelRateLimiterConcurrentWithSend(t *testing.T) {
	ctx := context.Background()
	d, err := New(DefaultConfig())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	var smsDeliveries atomic.Int64
	if err := d.RegisterHandler(ChannelConfig{
		Name:    ChannelSMS,
		Enabled: true,
		Handler: HandlerFunc{
			ChannelName: ChannelSMS,
			Fn: func(_ context.Context, _ DeliveryEnvelope) (HandlerResult, error) {
				smsDeliveries.Add(1)
				return HandlerResult{Confirmed: true}, nil
			},
		},
	}); err != nil {
		t.Fatalf("RegisterHandler: %v", err)
	}

	rlTight := NewChannelRateLimiter(map[string]ChannelRateLimit{
		ChannelSMS: {RatePerSecond: 10.0, Burst: 2},
	})
	rlGenerous := NewChannelRateLimiter(map[string]ChannelRateLimit{
		ChannelSMS: {RatePerSecond: 1000.0, Burst: 50},
	})

	var wg sync.WaitGroup

	// Writers swapping SetChannelRateLimiter (between tight, generous, and nil) + readers calling ChannelRateLimiter()
	for w := 0; w < 4; w++ {
		w := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				switch (w + i) % 3 {
				case 0:
					d.SetChannelRateLimiter(rlTight)
				case 1:
					d.SetChannelRateLimiter(rlGenerous)
				default:
					d.SetChannelRateLimiter(nil)
				}
				_ = d.ChannelRateLimiter()
			}
		}()
	}

	// Concurrent senders evaluating d.rateLimiter inside evaluateAndExecuteRecipient
	for s := 0; s < 8; s++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 25; i++ {
				rep, sErr := d.Send(ctx, Request{
					RecipientID: "u-race",
					Title:       "Rate Limit Race Check",
					Body:        "Concurrent send payload",
					Channels:    []string{ChannelSMS, ChannelInApp},
				})
				if sErr != nil {
					t.Errorf("Send failed: %v", sErr)
					return
				}
				if rep.ConfirmedCount < 1 {
					t.Errorf("expected in_app channel to always confirm, got %+v", rep)
					return
				}
			}
		}()
	}

	wg.Wait()
}
