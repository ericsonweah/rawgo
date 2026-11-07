package i18n

import (
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBCP47TagParsingDirectionAndAcceptLanguageNegotiation(t *testing.T) {
	tag, err := ParseTag("zh_hant_hk")
	if err != nil {
		t.Fatalf("ParseTag failed: %v", err)
	}
	if tag.Canonical != "zh-Hant-HK" || tag.Language != "zh" || tag.Script != "Hant" || tag.Region != "HK" {
		t.Fatalf("unexpected canonical tag: %+v", tag)
	}
	if tag.Direction() != DirectionLTR {
		t.Fatalf("expected LTR for zh-Hant-HK, got %s", tag.Direction())
	}

	arTag, err := ParseTag("ar-EG")
	if err != nil || arTag.Direction() != DirectionRTL {
		t.Fatalf("expected RTL for ar-EG, got %+v err=%v", arTag, err)
	}

	heTag, err := ParseTag("iw-IL")
	if err != nil || heTag.Language != "he" || heTag.Direction() != DirectionRTL {
		t.Fatalf("expected legacy iw-IL normalized to he-IL RTL, got %+v", heTag)
	}

	if _, err := ParseTag("invalid_tag_$$$"); err == nil {
		t.Fatal("expected error on invalid language tag")
	}

	supported := []string{"en-US", "fr-FR", "fr-CA", "ar-EG", "ja-JP"}
	if got := NegotiateAcceptLanguage("de-DE, fr-CA;q=0.9, en;q=0.8", supported, "en-US"); got != "fr-CA" {
		t.Fatalf("expected fr-CA, got %s", got)
	}
	if got := NegotiateAcceptLanguage("fr-CH;q=0.9, en;q=0.8", supported, "en-US"); got != "fr-FR" {
		t.Fatalf("expected base language match fr-FR for fr-CH, got %s", got)
	}
	if got := NegotiateAcceptLanguage("es-ES;q=0, *;q=0.5", supported, "en-US"); got != "en-US" {
		t.Fatalf("expected wildcard match en-US, got %s", got)
	}
}

func TestCLDRPluralsAndICUMessageFormatting(t *testing.T) {
	// Russian 4-form cardinal plural verification
	if got := SelectCardinalPlural("ru-RU", 1); got != CategoryOne {
		t.Fatalf("ru 1: expected one, got %s", got)
	}
	if got := SelectCardinalPlural("ru-RU", 3); got != CategoryFew {
		t.Fatalf("ru 3: expected few, got %s", got)
	}
	if got := SelectCardinalPlural("ru-RU", 11); got != CategoryMany {
		t.Fatalf("ru 11: expected many, got %s", got)
	}
	if got := SelectCardinalPlural("ru-RU", 21); got != CategoryOne {
		t.Fatalf("ru 21: expected one, got %s", got)
	}

	// Arabic 6-form cardinal plural verification
	for n, want := range map[float64]PluralCategory{
		0:   CategoryZero,
		1:   CategoryOne,
		2:   CategoryTwo,
		5:   CategoryFew,
		25:  CategoryMany,
		100: CategoryOther,
	} {
		if got := SelectCardinalPlural("ar-EG", n); got != want {
			t.Fatalf("ar %v: expected %s, got %s", n, want, got)
		}
	}

	cat := NewCatalog("en-US")
	_ = cat.SetMessages("en-US", map[string]string{
		"cart.items": "{count, plural, =0 {Your cart is empty} one {You have # item} other {You have # items}}",
		"user.role":  "{role, select, admin {Admin ({name})} other {Member ({name})}}",
		"rank.badge": "{rank, selectordinal, one {#st place} two {#nd place} few {#rd place} other {#th place}}",
	})
	_ = cat.SetMessages("fr", map[string]string{
		"cart.items": "{count, plural, =0 {Votre panier est vide} one {Vous avez # article} other {Vous avez # articles}}",
	})

	msg0, err := cat.Format("en-US", "cart.items", map[string]any{"count": 0})
	if err != nil || msg0 != "Your cart is empty" {
		t.Fatalf("unexpected msg0: %q err=%v", msg0, err)
	}
	msg1250, err := cat.Format("en-US", "cart.items", map[string]any{"count": 1250})
	if err != nil || msg1250 != "You have 1,250 items" {
		t.Fatalf("unexpected msg1250: %q err=%v", msg1250, err)
	}
	// Fallback from fr-CA -> fr
	msgFr, err := cat.Format("fr-CA", "cart.items", map[string]any{"count": 2})
	if err != nil || msgFr != "Vous avez 2 articles" {
		t.Fatalf("unexpected msgFr: %q err=%v", msgFr, err)
	}
	// Fallback from fr-CA -> en-US when key is only in en-US
	ordMsg, err := cat.Format("fr-CA", "rank.badge", map[string]any{"rank": 3})
	if err != nil || ordMsg != "3rd place" {
		t.Fatalf("unexpected ordMsg: %q err=%v", ordMsg, err)
	}

	// XSS HTML-escaping verification
	safeHTML, err := cat.FormatHTML("en-US", "user.role", map[string]any{
		"role": "admin",
		"name": `<script>alert("xss")</script>`,
	})
	if err != nil || strings.Contains(safeHTML, "<script>") || !strings.Contains(safeHTML, "&lt;script&gt;") {
		t.Fatalf("expected HTML-escaped interpolation, got %q err=%v", safeHTML, err)
	}
}

func TestNumberCurrencyDateRelativeTimeAndBrowserBundleConcurrency(t *testing.T) {
	if got := FormatCurrency("en-US", 12345.67, "USD"); got != "$12,345.67" {
		t.Fatalf("expected $12,345.67, got %q", got)
	}
	if got := FormatCurrency("de-DE", 12345.67, "EUR"); got != "12.345,67\u00a0€" {
		t.Fatalf("expected 12.345,67 €, got %q", got)
	}
	if got := FormatCurrency("ja-JP", 9800, "JPY"); got != "¥9,800" {
		t.Fatalf("expected ¥9,800, got %q", got)
	}

	anchor := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	if got := FormatDate("ja-JP", anchor); got != "2026年11月07日" {
		t.Fatalf("unexpected ja-JP date: %q", got)
	}
	if got := FormatRelativeTime("fr-FR", anchor.Add(3*time.Hour), anchor); got != "dans 3 heures" {
		t.Fatalf("unexpected fr-FR relative time: %q", got)
	}

	cat := NewCatalog("en-US")
	_ = cat.Set("en-US", "greeting", "Hello {name}")
	_ = cat.Set("ar-EG", "greeting", "مرحبا {name}")

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b := cat.ExportBrowserBundle("ar-EG")
			if b.Direction != DirectionRTL || len(b.SHA256) != 64 || b.Messages["greeting"] == "" {
				t.Errorf("invalid exported bundle: %+v", b)
			}
		}()
	}
	wg.Wait()
}
