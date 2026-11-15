package nexosjs

import (
	"strings"
	"testing"
	"time"
)

func TestResumableSnapshotCodecSealRotateExpireRouteAndRedaction(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("Version = %q, want v0.2.0", Version)
	}

	now := time.Date(2026, 11, 15, 20, 30, 0, 0, time.UTC)
	currentNow := now

	codec, err := NewResumableSnapshotCodec(ResumableSnapshotCodecOptions{
		ActiveKID: "k2026_01",
		Keys: map[string][]byte{
			"k2026_01": []byte("0123456789abcdef_key_v1_secret!!"),
		},
		DefaultTTL: 15 * time.Minute,
		Now:        func() time.Time { return currentNow },
	})
	if err != nil {
		t.Fatalf("NewResumableSnapshotCodec failed: %v", err)
	}

	in := ResumableSnapshotInput{
		IslandID:   "cart-counter-1",
		ModuleURL:  "/assets/islands/cart_counter.js",
		ExportName: "resumeCart",
		RoutePath:  "/checkout/review/",
		Strategy:   HydrationStrategyInteraction,
		Events:     []string{"click", "input", "click"},
		Scope: map[string]any{
			"count":       3,
			"currency":    "USD",
			"api_key":     "sk_live_MUST_BE_REDACTED",
			"userPasswd":  "hunter2",
			"nestedState": map[string]any{"client_secret": "shh_secret", "safeLabel": "Pro Plan"},
			"xssAttempt":  "</script><script>alert(1)</script>",
		},
	}

	sealedV1, payload, err := MarshalResumableSnapshot(codec, in)
	if err != nil {
		t.Fatalf("MarshalResumableSnapshot failed: %v", err)
	}
	if payload.RoutePath != "/checkout/review" || payload.KID != "k2026_01" {
		t.Fatalf("unexpected payload metadata: %+v", payload)
	}
	if payload.Scope["api_key"] != "[REDACTED]" || payload.Scope["userPasswd"] != "[REDACTED]" {
		t.Fatalf("sensitive top-level fields were not redacted: %#v", payload.Scope)
	}
	nestedMap := payload.Scope["nestedState"].(map[string]any)
	if nestedMap["client_secret"] != "[REDACTED]" || nestedMap["safeLabel"] != "Pro Plan" {
		t.Fatalf("nested sensitive field redaction failed: %#v", nestedMap)
	}
	if len(payload.RedactedFields) != 3 {
		t.Fatalf("expected 3 redacted field paths, got %v", payload.RedactedFields)
	}

	// Render script tag and ensure XSS / </script> breakout is escaped.
	scriptHTML, err := RenderResumableScriptTag(codec, in, "csp-nonce-99")
	if err != nil {
		t.Fatalf("RenderResumableScriptTag failed: %v", err)
	}
	if strings.Contains(scriptHTML, "</script><script>") || strings.Contains(scriptHTML, "sk_live_MUST_BE_REDACTED") {
		t.Fatalf("RenderResumableScriptTag leaked unescaped script tag or secret: %s", scriptHTML)
	}
	if !strings.Contains(scriptHTML, `data-nexos-resumable="cart-counter-1"`) ||
		!strings.Contains(scriptHTML, `data-nexos-events="click,input"`) ||
		!strings.Contains(scriptHTML, `nonce="csp-nonce-99"`) {
		t.Fatalf("RenderResumableScriptTag missing expected attributes: %s", scriptHTML)
	}

	// Verify round-trip on matching route.
	verified, err := VerifyAndUnmarshalResumableSnapshot(codec, sealedV1, "/checkout/review")
	if err != nil {
		t.Fatalf("VerifyAndUnmarshalResumableSnapshot failed: %v", err)
	}
	if verified.IslandID != "cart-counter-1" || verified.Scope["currency"] != "USD" {
		t.Fatalf("unexpected verified snapshot: %+v", verified)
	}

	// Route-path mismatch MUST fail closed!
	if _, err := VerifyAndUnmarshalResumableSnapshot(codec, sealedV1, "/account/settings"); ErrorCode(err, "") != "NEXOS_RESUMABLE_ROUTE_MISMATCH" {
		t.Fatalf("expected NEXOS_RESUMABLE_ROUTE_MISMATCH, got %v", err)
	}

	// Key-ID rotation: rotate to k2026_02; BOTH k2026_01 and k2026_02 verify until k2026_01 is revoked!
	if err := codec.RotateKey("k2026_02", []byte("fedcba9876543210_key_v2_secret!!")); err != nil {
		t.Fatalf("RotateKey failed: %v", err)
	}
	if codec.ActiveKID() != "k2026_02" {
		t.Fatalf("ActiveKID = %q, want k2026_02", codec.ActiveKID())
	}
	sealedV2, _, err := codec.MarshalResumableSnapshot(in)
	if err != nil {
		t.Fatalf("MarshalResumableSnapshot under k2026_02 failed: %v", err)
	}
	if _, err := codec.VerifyAndUnmarshalResumableSnapshot(sealedV1, "/checkout/review"); err != nil {
		t.Fatalf("old key k2026_01 should still verify during rotation grace window: %v", err)
	}
	if _, err := codec.VerifyAndUnmarshalResumableSnapshot(sealedV2, "/checkout/review"); err != nil {
		t.Fatalf("new key k2026_02 verification failed: %v", err)
	}

	// Revoking retired key k2026_01 must immediately invalidate sealedV1 while keeping sealedV2 valid.
	if err := codec.RevokeKey("k2026_01"); err != nil {
		t.Fatalf("RevokeKey failed: %v", err)
	}
	if _, err := codec.VerifyAndUnmarshalResumableSnapshot(sealedV1, "/checkout/review"); ErrorCode(err, "") != "NEXOS_RESUMABLE_UNKNOWN_KID" {
		t.Fatalf("expected NEXOS_RESUMABLE_UNKNOWN_KID after revocation, got %v", err)
	}

	// Tampering with payload or MAC must fail HMAC verification.
	parts := strings.Split(sealedV2, ".")
	tampered := parts[0] + "." + parts[1] + "." + parts[2] + ".AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	if _, err := codec.VerifyAndUnmarshalResumableSnapshot(tampered, "/checkout/review"); ErrorCode(err, "") != "NEXOS_RESUMABLE_SIGNATURE_INVALID" {
		t.Fatalf("expected NEXOS_RESUMABLE_SIGNATURE_INVALID on tampered MAC, got %v", err)
	}

	// Expiration TTL enforcement.
	currentNow = now.Add(20 * time.Minute)
	if _, err := codec.VerifyAndUnmarshalResumableSnapshot(sealedV2, "/checkout/review"); ErrorCode(err, "") != "NEXOS_RESUMABLE_SNAPSHOT_EXPIRED" {
		t.Fatalf("expected NEXOS_RESUMABLE_SNAPSHOT_EXPIRED, got %v", err)
	}

	// Fail-closed RejectSensitiveFields option check.
	strictCodec, err := NewResumableSnapshotCodec(ResumableSnapshotCodecOptions{
		ActiveKID:             "strict_1",
		Keys:                  map[string][]byte{"strict_1": []byte("0123456789abcdef_strict_secret!!")} ,
		RejectSensitiveFields: true,
	})
	if err != nil {
		t.Fatalf("NewResumableSnapshotCodec strict failed: %v", err)
	}
	if _, _, err := strictCodec.MarshalResumableSnapshot(in); ErrorCode(err, "") != "NEXOS_RESUMABLE_SENSITIVE_FIELD" {
		t.Fatalf("expected NEXOS_RESUMABLE_SENSITIVE_FIELD in strict mode, got %v", err)
	}
}

func TestPlanSelectiveHydrationDeterministicPriorityAndByteBudget(t *testing.T) {
	islands := []HydrationIslandInput{
		{ID: "footer-newsletter", ModuleURL: "/js/newsletter.js", Strategy: HydrationStrategyIdle, JSBytes: 6000, Priority: 1},
		{ID: "like-btn-1", ModuleURL: "/js/like.js", Strategy: HydrationStrategyInteraction, JSBytes: 2500, Events: []string{"click"}},
		{ID: "like-btn-2", ModuleURL: "/js/like.js", Strategy: HydrationStrategyInteraction, JSBytes: 2500, Events: []string{"click"}}, // deduplicated module!
		{ID: "chart-below-fold", ModuleURL: "/js/chart.js", Strategy: HydrationStrategyVisible, JSBytes: 18000, Priority: 5},
		{ID: "noncritical-banner", ModuleURL: "/js/banner.js", Strategy: HydrationStrategyEager, JSBytes: 9000, Priority: 2, Events: []string{"click"}},
		{ID: "auth-nav", ModuleURL: "/js/nav.js", Strategy: HydrationStrategyEager, JSBytes: 8000, Priority: 10, Critical: true},
		{ID: "desktop-sidebar", ModuleURL: "/js/sidebar.js", Strategy: HydrationStrategyMedia, JSBytes: 5000, MediaQuery: "(min-width: 1024px)"},
	}

	// Budget = 10,000 bytes: `auth-nav` (8,000B, critical) stays eager; `noncritical-banner` (8,000 + 9,000 > 10,000) is demoted!
	plan1 := PlanSelectiveHydration(islands, 10000)
	// Reverse input slice to prove 100% deterministic schedule regardless of input order!
	reversed := make([]HydrationIslandInput, len(islands))
	for i := range islands {
		reversed[i] = islands[len(islands)-1-i]
	}
	plan2 := PlanSelectiveHydration(reversed, 10000)

	if len(plan1.Schedule) != len(islands) || len(plan2.Schedule) != len(islands) {
		t.Fatalf("unexpected schedule lengths: %d vs %d", len(plan1.Schedule), len(plan2.Schedule))
	}
	for i := range plan1.Schedule {
		if plan1.Schedule[i].ID != plan2.Schedule[i].ID || plan1.Schedule[i].EffectiveStrategy != plan2.Schedule[i].EffectiveStrategy {
			t.Fatalf("non-deterministic hydration schedule at index %d: %+v vs %+v", i, plan1.Schedule[i], plan2.Schedule[i])
		}
	}

	// Total deduplicated bytes: 6000 + 2500 (deduped /js/like.js!) + 18000 + 9000 + 8000 + 5000 = 48500
	if plan1.TotalJSBytes != 48500 {
		t.Fatalf("TotalJSBytes = %d, want 48500", plan1.TotalJSBytes)
	}
	if plan1.EagerJSBytes != 8000 || plan1.DeferredJSBytes != 40500 || plan1.DemotedCount != 1 {
		t.Fatalf("unexpected byte budget stats: eager=%d deferred=%d demoted=%d",
			plan1.EagerJSBytes, plan1.DeferredJSBytes, plan1.DemotedCount)
	}
	if plan1.Schedule[0].ID != "auth-nav" || plan1.Schedule[0].EffectiveStrategy != HydrationStrategyEager {
		t.Fatalf("expected critical eager auth-nav first, got %+v", plan1.Schedule[0])
	}
	if plan1.Schedule[1].ID != "chart-below-fold" || plan1.Schedule[1].EffectiveStrategy != HydrationStrategyVisible {
		t.Fatalf("expected visible chart-below-fold second, got %+v", plan1.Schedule[1])
	}
}

func TestBuildViewTransitionManifestSanitizationAndPatchGuard(t *testing.T) {
	shared := []SharedTransitionElement{
		{
			Name:         "Hero Card:Project/42!; color:red}",
			FromSelector: `[data-card="42"]`,
			ToSelector:   `#project-hero`,
			DurationMs:   260,
			Easing:       "ease-out",
			Classes:      []string{"cardMorph", "none"},
		},
		{
			Name:         "none", // reserved keyword must be rewritten!
			FromSelector: `.thumb-a`,
			ToSelector:   `.thumb-b`,
		},
		{
			Name:         "none", // duplicate must be deduplicated (`nx-vt-none-2`)!
			FromSelector: `.thumb-c`,
			ToSelector:   `.thumb-d`,
		},
	}
	patches := []DOMPatchOp{
		{Op: "replace", TargetSelector: "#main-outlet", HTML: "<article>Project 42</article>"},
		{Op: "update-text", TargetSelector: "#page-title", Text: "Project 42"},
		{Op: "set-attr", TargetSelector: "#canonical-link", AttrName: "href", AttrValue: "/projects/42"},
	}

	manifest, err := BuildViewTransitionManifest("/projects", "/projects/42", shared, patches)
	if err != nil {
		t.Fatalf("BuildViewTransitionManifest failed: %v", err)
	}
	if manifest.Direction != "forward" || !manifest.ReducedMotionFallback.BypassStartViewTransition {
		t.Fatalf("unexpected manifest direction or reduced-motion policy: %+v", manifest)
	}
	if manifest.SharedElements[0].TransitionName != "hero-card-project-42-color-red" {
		t.Fatalf("unexpected sanitized transition name[0]: %q", manifest.SharedElements[0].TransitionName)
	}
	if manifest.SharedElements[1].TransitionName != "nx-vt-none" || manifest.SharedElements[2].TransitionName != "nx-vt-none-2" {
		t.Fatalf("reserved/duplicate view-transition-name sanitization failed: %+v", manifest.SharedElements)
	}
	if strings.Contains(manifest.CSSRules, "color:red}") || !strings.Contains(manifest.CSSRules, "@media (prefers-reduced-motion: reduce)") {
		t.Fatalf("unexpected CSSRules output: %s", manifest.CSSRules)
	}

	// Reject inline `onclick` attribute in DOMPatchOp.
	if _, err := BuildViewTransitionManifest("/a", "/b", nil, []DOMPatchOp{
		{Op: "set-attr", TargetSelector: "#btn", AttrName: "onclick", AttrValue: "alert(1)"},
	}); ErrorCode(err, "") != "NEXOS_VIEW_TRANSITION_UNSAFE_ATTR" {
		t.Fatalf("expected NEXOS_VIEW_TRANSITION_UNSAFE_ATTR, got %v", err)
	}

	// Reject `javascript:` URL in DOMPatchOp.
	if _, err := BuildViewTransitionManifest("/a", "/b", nil, []DOMPatchOp{
		{Op: "set-attr", TargetSelector: "#lnk", AttrName: "href", AttrValue: "javascript:alert(1)"},
	}); ErrorCode(err, "") != "NEXOS_VIEW_TRANSITION_UNSAFE_URL" {
		t.Fatalf("expected NEXOS_VIEW_TRANSITION_UNSAFE_URL, got %v", err)
	}
}
