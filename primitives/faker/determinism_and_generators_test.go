package faker

import (
	"errors"
	"net"
	"strings"
	"testing"
	"time"
)

func TestDeterminismStateAndFork(t *testing.T) {
	f1 := NewSeeded(987654321)
	f2 := NewSeeded(987654321)

	for i := 0; i < 100; i++ {
		p1 := f1.Person()
		p2 := f2.Person()
		if p1 != p2 {
			t.Fatalf("iteration %d: Person mismatch between identical seeds: %+v vs %+v", i, p1, p2)
		}
		a1 := f1.Address()
		a2 := f2.Address()
		if a1 != a2 {
			t.Fatalf("iteration %d: Address mismatch between identical seeds: %+v vs %+v", i, a1, a2)
		}
	}

	// SaveState & RestoreState must replay identical sequences
	checkpoint := f1.SaveState()
	expectedUUIDs := make([]string, 25)
	for i := range expectedUUIDs {
		expectedUUIDs[i] = f1.UUIDv4()
	}

	f1.RestoreState(checkpoint)
	for i, want := range expectedUUIDs {
		if got := f1.UUIDv4(); got != want {
			t.Fatalf("RestoreState index %d: got %s, want %s", i, got, want)
		}
	}

	// Fork must not perturb parent sequence and must be reproducible for each streamIndex
	parentA := NewSeeded(424242)
	parentB := NewSeeded(424242)

	childA0 := parentA.Fork(0)
	childA1 := parentA.Fork(1)
	for i := 0; i < 50; i++ {
		_ = childA0.Person()
		_ = childA1.Address()
	}

	// ParentA and ParentB should still produce identical sequences even after ParentA forked children
	for i := 0; i < 20; i++ {
		if parentA.SafeEmail() != parentB.SafeEmail() {
			t.Fatalf("Fork mutated parent PRNG state at step %d", i)
		}
	}

	childB0 := parentB.Fork(0)
	childA0Reset := NewSeeded(424242).Fork(0)
	for i := 0; i < 20; i++ {
		if childB0.ULID(time.Time{}) != childA0Reset.ULID(time.Time{}) {
			t.Fatalf("Fork(0) not deterministic at step %d", i)
		}
	}
}

func TestLocalesFallbackAndCustomProviders(t *testing.T) {
	locales := SupportedLocales()
	if len(locales) < 6 {
		t.Fatalf("expected at least 6 built-in locales, got %v", locales)
	}

	expectedCurrencies := map[string]string{
		LocaleEnUS: "USD",
		LocaleEnGB: "GBP",
		LocaleFrFR: "EUR",
		LocaleDeDE: "EUR",
		LocaleEsES: "EUR",
		LocaleJaJP: "JPY",
	}

	base := NewSeeded(777)
	for loc, wantCurr := range expectedCurrencies {
		lf := base.WithLocale(loc)
		if lf.Locale() != loc {
			t.Fatalf("WithLocale(%s): got Locale()=%s", loc, lf.Locale())
		}
		if got := lf.CurrencyCode(); got != wantCurr {
			t.Fatalf("locale %s: got currency %s, want %s", loc, got, wantCurr)
		}
		person := lf.Person()
		addr := lf.Address()
		if person.FullName == "" || person.Email == "" || addr.City == "" || addr.PostalCode == "" {
			t.Fatalf("locale %s produced empty fields: person=%+v addr=%+v", loc, person, addr)
		}
	}

	// Unknown locale falls back gracefully to en_US
	unknown := base.WithLocale("pt-BR")
	if unknown.CurrencyCode() != "USD" {
		t.Fatalf("expected unknown locale to fall back to USD, got %s", unknown.CurrencyCode())
	}

	// Register sparse custom locale and verify fallback for omitted slices
	err := base.RegisterLocale(LocaleCatalog{
		Code:          "nl_NL",
		CountryName:   "Netherlands",
		CountryAlpha2: "NL",
		CurrencyCode:  "EUR",
		FirstNames:    []string{"Daan", "Sanne"},
	})
	if err != nil {
		t.Fatalf("RegisterLocale failed: %v", err)
	}
	nlFaker := base.WithLocale("nl-nl")
	if nlFaker.Country() != "Netherlands" || nlFaker.CurrencyCode() != "EUR" {
		t.Fatalf("custom locale metadata not applied: country=%s currency=%s", nlFaker.Country(), nlFaker.CurrencyCode())
	}
	// LastName was omitted in custom catalog, so it must fall back to en_US without panicking
	if nlFaker.LastName() == "" {
		t.Fatal("expected fallback LastName for sparse custom locale")
	}

	if err := base.RegisterLocale(LocaleCatalog{Code: ""}); !errors.Is(err, ErrInvalidLocale) {
		t.Fatalf("expected ErrInvalidLocale for empty code, got %v", err)
	}

	// Custom provider registration & Template integration
	if err := base.RegisterProvider("employee_badge", func(f *Faker) (any, error) {
		return f.Bothify("BADGE-??-####"), nil
	}); err != nil {
		t.Fatalf("RegisterProvider failed: %v", err)
	}
	val, err := base.GenerateCustom("employee_badge")
	if err != nil || !strings.HasPrefix(val.(string), "BADGE-") {
		t.Fatalf("GenerateCustom failed: val=%v err=%v", val, err)
	}
	rendered := base.Template("Holder: {{first_name}} ({{employee_badge}})")
	if !strings.Contains(rendered, "BADGE-") {
		t.Fatalf("Template did not expand custom provider: %s", rendered)
	}
	if _, err := base.GenerateCustom("missing_provider"); !errors.Is(err, ErrUnknownProvider) {
		t.Fatalf("expected ErrUnknownProvider, got %v", err)
	}
}

func TestSafeByDefaultIdentityNetworkAndGeo(t *testing.T) {
	f := NewSeeded(20260115)

	for i := 0; i < 100; i++ {
		p := f.Person()
		if !strings.HasSuffix(p.Email, "example.com") &&
			!strings.HasSuffix(p.Email, "example.org") &&
			!strings.HasSuffix(p.Email, "example.net") &&
			!strings.HasSuffix(p.Email, ".test") {
			t.Fatalf("unsafe email domain generated: %s", p.Email)
		}
		if p.Age < 21 || p.Age > 68 {
			t.Fatalf("unexpected default adult age: %d", p.Age)
		}
		if !strings.HasPrefix(p.PhoneE164, "+155501") {
			t.Fatalf("expected reserved US +155501XX phone range, got %s", p.PhoneE164)
		}

		addr := f.Address()
		if addr.Latitude < -90 || addr.Latitude > 90 || addr.Longitude < -180 || addr.Longitude > 180 {
			t.Fatalf("invalid coordinates: %+v", addr)
		}
		if addr.City == "" || addr.Region == "" || addr.PostalCode == "" || addr.CountryCode == "" {
			t.Fatalf("incomplete AddressProfile: %+v", addr)
		}

		ip4 := net.ParseIP(f.SafeIPv4())
		if ip4 == nil {
			t.Fatal("invalid SafeIPv4")
		}
		// Verify RFC 5737 membership (192.0.2.0/24, 198.51.100.0/24, 203.0.113.0/24)
		b := ip4.To4()
		isDoc := (b[0] == 192 && b[1] == 0 && b[2] == 2) ||
			(b[0] == 198 && b[1] == 51 && b[2] == 100) ||
			(b[0] == 203 && b[1] == 0 && b[2] == 113)
		if !isDoc {
			t.Fatalf("SafeIPv4 %s is outside RFC 5737 documentation blocks", ip4.String())
		}

		ip6 := f.IPv6()
		if !strings.HasPrefix(ip6, "2001:db8:") {
			t.Fatalf("IPv6 %s is outside RFC 3849 2001:db8::/32 block", ip6)
		}

		mac := f.MACAddress()
		if len(mac) != 17 || (mac[1] != '2' && mac[1] != '6' && mac[1] != 'a' && mac[1] != 'e') {
			t.Fatalf("MACAddress %s does not have locally-administered unicast bit set", mac)
		}
	}

	if _, err := f.PersonAged(30, 20); !errors.Is(err, ErrInvalidRange) {
		t.Fatalf("expected ErrInvalidRange for inverted age range, got %v", err)
	}
}

func TestCommerceFinanceAndChecksums(t *testing.T) {
	f := NewSeeded(314159)

	for _, brand := range []string{"visa", "mastercard", "amex"} {
		card := f.TestCreditCard(brand)
		if !card.IsSyntheticTestNumber {
			t.Fatalf("expected IsSyntheticTestNumber=true for %s", brand)
		}
		if !VerifyLuhn(card.Number) {
			t.Fatalf("generated %s card %s failed Luhn verification", brand, card.Number)
		}
		// Corrupt final check digit and verify Luhn fails
		corrupted := card.Number[:len(card.Number)-1] + string( byte('0'+((card.Number[len(card.Number)-1]-'0'+1)%10)) )
		if VerifyLuhn(corrupted) {
			t.Fatalf("corrupted card %s unexpectedly passed Luhn", corrupted)
		}
	}

	for _, cc := range []string{"DE", "GB", "FR", "ES", "NL"} {
		iban := f.TestIBAN(cc)
		if !strings.Contains(iban, "TEST") {
			t.Fatalf("expected TEST bank identifier in IBAN %s", iban)
		}
		if !VerifyIBAN(iban) {
			t.Fatalf("generated IBAN %s failed ISO 13616 mod-97 check", iban)
		}
		if VerifyIBAN(iban[:len(iban)-1] + "X") {
			t.Fatalf("corrupted IBAN unexpectedly passed VerifyIBAN")
		}
	}

	ssn := f.TestSSN()
	if !strings.HasPrefix(ssn, "900-") {
		t.Fatalf("expected non-SSA 900-XX-XXXX test SSN, got %s", ssn)
	}

	comp := f.B2BCompany()
	if !strings.HasPrefix(comp.TestTaxID, "TEST-EIN-") || !strings.HasSuffix(comp.Domain, ".example.com") {
		t.Fatalf("unexpected B2BCompany: %+v", comp)
	}

	ord := f.Order("cust-123", 5)
	var sum int64
	for _, item := range ord.Items {
		if item.LineTotalCents != int64(item.Quantity)*item.UnitPriceCents {
			t.Fatalf("line item math mismatch: %+v", item)
		}
		sum += item.LineTotalCents
	}
	if sum != ord.SubtotalCents || ord.SubtotalCents+ord.TaxCents != ord.TotalCents {
		t.Fatalf("order total math mismatch: %+v", ord)
	}

	inv := f.Invoice(ord)
	if inv.OrderID != ord.ID || inv.AmountDueCents != ord.TotalCents || !inv.DueAt.After(inv.IssuedAt) {
		t.Fatalf("invoice mismatch with order: %+v vs %+v", inv, ord)
	}
}

func TestIdentifiersTemporalAndNegativeRanges(t *testing.T) {
	f := NewSeeded(8888)

	// UUIDv7 and ULID k-sortability across increasing timestamps
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var prevUUIDv7, prevULID string
	for i := 0; i < 20; i++ {
		ts := t0.Add(time.Duration(i) * time.Minute)
		u7 := f.UUIDv7(ts)
		ulid := f.ULID(ts)
		if len(u7) != 36 || u7[14] != '7' {
			t.Fatalf("invalid UUIDv7 format: %s", u7)
		}
		if len(ulid) != 26 {
			t.Fatalf("invalid ULID length: %s", ulid)
		}
		if i > 0 {
			if u7 <= prevUUIDv7 {
				t.Fatalf("UUIDv7 not monotonic: %s <= %s", u7, prevUUIDv7)
			}
			if ulid <= prevULID {
				t.Fatalf("ULID not monotonic: %s <= %s", ulid, prevULID)
			}
		}
		prevUUIDv7 = u7
		prevULID = ulid
	}

	// Negative range and slice checks
	if _, err := f.IntRange(10, 5); !errors.Is(err, ErrInvalidRange) {
		t.Fatalf("expected ErrInvalidRange, got %v", err)
	}
	if _, err := f.Float64Range(5.0, 1.0); !errors.Is(err, ErrInvalidRange) {
		t.Fatalf("expected ErrInvalidRange, got %v", err)
	}
	if _, err := f.BoolWithProbability(1.5); !errors.Is(err, ErrInvalidProbability) {
		t.Fatalf("expected ErrInvalidProbability, got %v", err)
	}
	if _, err := Pick[string](f, nil); !errors.Is(err, ErrEmptySlice) {
		t.Fatalf("expected ErrEmptySlice, got %v", err)
	}
	if _, err := PickWeighted(f, []WeightedChoice[string]{{Value: "a", Weight: 0}}); !errors.Is(err, ErrInvalidWeight) {
		t.Fatalf("expected ErrInvalidWeight, got %v", err)
	}
	if _, err := Sample(f, []int{1, 2}, 5); !errors.Is(err, ErrInvalidRange) {
		t.Fatalf("expected ErrInvalidRange when k > len(items), got %v", err)
	}
	if _, err := f.TimeBetween(t0.Add(time.Hour), t0); !errors.Is(err, ErrInvalidRange) {
		t.Fatalf("expected ErrInvalidRange for inverted TimeBetween, got %v", err)
	}

	art := f.Article(3)
	if art.Title == "" || len(art.Paragraphs) != 3 || art.Slug == "" {
		t.Fatalf("unexpected Article output: %+v", art)
	}
	md := f.MarkdownDocument(2)
	if !strings.HasPrefix(md, "# ") || !strings.Contains(md, "\n## ") {
		t.Fatalf("unexpected MarkdownDocument output: %s", md)
	}
}
