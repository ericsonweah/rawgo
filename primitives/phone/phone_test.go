package phone

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestAllRegisteredRegionsRoundTripExamples(t *testing.T) {
	reg := DefaultRegistry()
	regions := reg.AllRegions()
	if len(regions) < 50 {
		t.Fatalf("expected at least 50 regions in DefaultRegistry, got %d", len(regions))
	}

	for _, plan := range regions {
		for _, ex := range []struct {
			label string
			e164  string
		}{
			{"mobile", plan.ExampleMobileE164},
			{"fixed", plan.ExampleFixedE164},
		} {
			if ex.e164 == "" {
				t.Fatalf("region %s missing %s example", plan.ISO2, ex.label)
			}
			parsed, err := Parse(ex.e164, "")
			if err != nil {
				t.Fatalf("region %s (%s) failed to parse %s example %q: %v", plan.ISO2, plan.CountryName, ex.label, ex.e164, err)
			}
			if parsed.E164 != ex.e164 {
				t.Fatalf("region %s %s example E164 mismatch: got %q, want %q", plan.ISO2, ex.label, parsed.E164, ex.e164)
			}
			if parsed.RegionISO2 != plan.ISO2 {
				t.Fatalf("region %s %s example resolved to wrong ISO2: got %q, want %q", plan.ISO2, ex.label, parsed.RegionISO2, plan.ISO2)
			}

			// Verify formatting round-trip from National format with DefaultRegion = plan.ISO2
			nat := Format(parsed, FormatNational)
			reParsedNat, err := Parse(nat, plan.ISO2)
			if err != nil {
				t.Fatalf("region %s failed to re-parse national format %q: %v", plan.ISO2, nat, err)
			}
			if reParsedNat.E164 != ex.e164 {
				t.Fatalf("region %s national round-trip mismatch: got %q from %q, want %q", plan.ISO2, reParsedNat.E164, nat, ex.e164)
			}

			// Verify RFC3966 round-trip
			rfc := Format(parsed, FormatRFC3966)
			reParsedRFC, err := Parse(rfc, "")
			if err != nil {
				t.Fatalf("region %s failed to re-parse RFC3966 %q: %v", plan.ISO2, rfc, err)
			}
			if reParsedRFC.E164 != ex.e164 {
				t.Fatalf("region %s RFC3966 round-trip mismatch: got %q, want %q", plan.ISO2, reParsedRFC.E164, ex.e164)
			}
		}
	}
}

func TestSharedCallingCodeDisambiguation(t *testing.T) {
	cases := []struct {
		input    string
		wantISO2 string
		wantCC   string
	}{
		{"+14155552671", "US", "1"},
		{"+14165552671", "CA", "1"},
		{"+16045552671", "CA", "1"},
		{"+17875552671", "PR", "1"},
		{"+18095552671", "DO", "1"},
		{"+18763552671", "JM", "1"},
		{"+18683552671", "TT", "1"},
		{"+12462552671", "BB", "1"},
		{"+12424552671", "BS", "1"},
		{"+79161234567", "RU", "7"},
		{"+77011234567", "KZ", "7"},
		{"+77271234567", "KZ", "7"},
		{"+447400123456", "GB", "44"},
		{"+447797123456", "JE", "44"},
		{"+441534123456", "JE", "44"},
		{"+447781123456", "GG", "44"},
		{"+447911123456", "GG", "44"},
		{"+441624123456", "IM", "44"},
	}

	for _, tc := range cases {
		num, err := Parse(tc.input, "")
		if err != nil {
			t.Fatalf("Parse(%q) failed: %v", tc.input, err)
		}
		if num.RegionISO2 != tc.wantISO2 || num.CallingCode != tc.wantCC {
			t.Fatalf("Parse(%q) = (ISO2=%s, CC=%s), want (ISO2=%s, CC=%s)",
				tc.input, num.RegionISO2, num.CallingCode, tc.wantISO2, tc.wantCC)
		}
	}
}

func TestItalianSignificantLeadingZeroPreservation(t *testing.T) {
	// Rome geographic fixed-line number: leading '0' is part of the E.164 NSN (+390669812345)
	intl, err := Parse("+39 06 6981 2345", "")
	if err != nil {
		t.Fatalf("Parse Italian international failed: %v", err)
	}
	if intl.NationalSignificantNumber != "0669812345" || intl.LeadingZeroCount != 1 || intl.E164 != "+390669812345" {
		t.Fatalf("unexpected Italian fixed line parse result: %+v", intl)
	}
	if intl.Type != TypeFixedLine {
		t.Fatalf("expected TypeFixedLine for Rome 06 number, got %s", intl.Type)
	}

	nat, err := Parse("06 6981 2345", "IT")
	if err != nil {
		t.Fatalf("Parse Italian national failed: %v", err)
	}
	if !Equal(intl, nat) {
		t.Fatalf("expected Italian international and national forms to be Equal: %+v vs %+v", intl, nat)
	}
}

func TestInternationalExitPrefixesExtensionsAndRFC3966(t *testing.T) {
	// Dialing UK from US using 011 exit prefix and parenthesized trunk (0)
	ukFromUS, err := Parse("011 44 20 7946 0123 ext. 88", "US")
	if err != nil {
		t.Fatalf("Parse 011 exit prefix failed: %v", err)
	}
	if ukFromUS.E164 != "+442079460123" || ukFromUS.RegionISO2 != "GB" || ukFromUS.Extension != "88" {
		t.Fatalf("unexpected ukFromUS: %+v", ukFromUS)
	}

	// Parenthesized trunk (0) in international string
	ukParens, err := Parse("+44 (0) 20 7946 0123 #88", "")
	if err != nil {
		t.Fatalf("Parse +44 (0) failed: %v", err)
	}
	if !Equal(ukFromUS, ukParens) {
		t.Fatalf("expected Equal for ukFromUS and ukParens: %+v vs %+v", ukFromUS, ukParens)
	}

	// RFC 3966 with phone-context and ext
	uriNum, err := Parse("tel:20-7946-0123;ext=88;phone-context=+44", "")
	if err != nil {
		t.Fatalf("Parse RFC 3966 URI failed: %v", err)
	}
	if !Equal(ukFromUS, uriNum) {
		t.Fatalf("expected Equal for ukFromUS and uriNum: %+v vs %+v", ukFromUS, uriNum)
	}
	if got := Format(uriNum, FormatRFC3966); got != "tel:+44-2079-460123;ext=88" {
		t.Fatalf("FormatRFC3966 = %q, want %q", got, "tel:+44-2079-460123;ext=88")
	}
}

func TestUnicodeDigitsAndVanityAlphaKeypad(t *testing.T) {
	// Full-width ASCII digits and punctuation
	fw, err := Parse("＋１（４１５）５５５－２６７１", "")
	if err != nil {
		t.Fatalf("Parse full-width failed: %v", err)
	}
	if fw.E164 != "+14155552671" {
		t.Fatalf("full-width E164 = %q, want +14155552671", fw.E164)
	}

	// Arabic-Indic digits for UAE (+971 50 123 4567)
	arabic, err := Parse("+٩٧١ ٥٠ ١٢٣ ٤٥٦٧", "")
	if err != nil {
		t.Fatalf("Parse Arabic-Indic digits failed: %v", err)
	}
	if arabic.E164 != "+971501234567" || arabic.RegionISO2 != "AE" {
		t.Fatalf("unexpected Arabic-Indic result: %+v", arabic)
	}

	// Vanity keypad rejected by default
	if _, err := Parse("1-800-FLOWERS", "US"); !errors.Is(err, ErrInvalidSyntax) {
		t.Fatalf("expected ErrInvalidSyntax when AllowAlphaKeypad=false, got %v", err)
	}

	// Vanity keypad accepted when AllowAlphaKeypad=true
	vanity, err := ParseWithOptions("1-800-FLOWERS", ParseOptions{
		DefaultRegion:    "US",
		AllowAlphaKeypad: true,
	})
	if err != nil {
		t.Fatalf("ParseWithOptions AllowAlphaKeypad failed: %v", err)
	}
	if vanity.E164 != "+18003569377" || vanity.Type != TypeTollFree {
		t.Fatalf("unexpected vanity number result: %+v", vanity)
	}
}

func TestMultiTierValidationReservedTestAndEmergencyNumbers(t *testing.T) {
	// 1. NANP fictional/reserved test range 555-01XX
	resTest := Validate("(415) 555-0199", "US")
	if !resTest.SyntacticallyParseable || !resTest.IsPossibleLength || !resTest.IsReservedTestNumber {
		t.Fatalf("expected 555-0199 to be flagged as IsReservedTestNumber: %+v", resTest)
	}
	if resTest.OwnershipVerified {
		t.Fatalf("OwnershipVerified must be false without OTP verification")
	}

	// RejectReservedTest option
	if _, err := ParseWithOptions("(415) 555-0199", ParseOptions{
		DefaultRegion:      "US",
		RejectReservedTest: true,
	}); !errors.Is(err, ErrReservedTestNumber) {
		t.Fatalf("expected ErrReservedTestNumber when RejectReservedTest=true, got %v", err)
	}

	// 2. Emergency numbers (911 in US, 112 in DE, 999 in GB, 000 in AU)
	for _, tc := range []struct {
		raw    string
		region string
	}{
		{"911", "US"},
		{"112", "DE"},
		{"999", "GB"},
		{"000", "AU"},
	} {
		v := Validate(tc.raw, tc.region)
		if !v.IsEmergencyNumber || v.IsValidForRegion {
			t.Fatalf("Validate(%q, %q) emergency mismatch: %+v", tc.raw, tc.region, v)
		}
		spec, ok := ValidateSpecialService(tc.raw, tc.region)
		if !ok || !spec.IsEmergency || spec.Type != TypeEmergency {
			t.Fatalf("ValidateSpecialService(%q, %q) failed: %+v, ok=%v", tc.raw, tc.region, spec, ok)
		}
	}

	// 3. Ambiguous regionless national input must fail with ErrAmbiguousRegion
	if _, err := Parse("415-555-2671", ""); !errors.Is(err, ErrAmbiguousRegion) {
		t.Fatalf("expected ErrAmbiguousRegion for national number without DefaultRegion, got %v", err)
	}

	// 4. Overlong input must fail with ErrInputTooLong
	tooLong := "+" + strings.Repeat("1", 200)
	if _, err := Parse(tooLong, "US"); !errors.Is(err, ErrInputTooLong) {
		t.Fatalf("expected ErrInputTooLong, got %v", err)
	}
}

func TestFormatDialFromMaskAndBatch(t *testing.T) {
	uk, err := Parse("+442079460123", "")
	if err != nil {
		t.Fatal(err)
	}

	fromUS, err := FormatDialFrom(uk, "US")
	if err != nil || fromUS != "011 44 2079 460123" {
		t.Fatalf("FormatDialFrom(UK, US) = %q, err=%v", fromUS, err)
	}
	fromJP, err := FormatDialFrom(uk, "JP")
	if err != nil || fromJP != "010 44 2079 460123" {
		t.Fatalf("FormatDialFrom(UK, JP) = %q, err=%v", fromJP, err)
	}
	fromGB, err := FormatDialFrom(uk, "GB")
	if err != nil || fromGB != "02079 460123" {
		t.Fatalf("FormatDialFrom(UK, GB) = %q, err=%v", fromGB, err)
	}

	masked := Mask(uk)
	if masked != "+4420****0123" {
		t.Fatalf("Mask(UK) = %q, want +4420****0123", masked)
	}

	batch := ParseBatch([]string{"+14155552671", "invalid-phone", "06 12 34 56 78"}, ParseOptions{DefaultRegion: "FR"})
	if len(batch) != 3 || batch[0].Err != nil || batch[1].Err == nil || batch[2].Err != nil {
		t.Fatalf("unexpected ParseBatch outcome: %+v", batch)
	}
	if batch[2].Number.E164 != "+33612345678" {
		t.Fatalf("expected French mobile +33612345678 in batch[2], got %q", batch[2].Number.E164)
	}
}

func TestVerificationServiceLifecycleAndSecurityControls(t *testing.T) {
	ctx := context.Background()
	memProvider := NewMemoryTelephonyProvider()

	now := time.Date(2026, 11, 3, 18, 0, 0, 0, time.UTC)
	svc := NewVerificationService(VerificationConfig{
		CodeLength:         6,
		TTL:                5 * time.Minute,
		Cooldown:           30 * time.Second,
		MaxAttempts:        3,
		MaxStartsPerWindow: 2,
		RateLimitWindow:    15 * time.Minute,
		AttestationTTL:     2 * time.Hour,
		SigningSecret:      []byte("test-verification-secret-key-32b"),
		AppName:            "RawGoTest",
		SMS:                memProvider,
		Voice:              memProvider,
		Now:                func() time.Time { return now },
	})

	// 1. Missing user consent must be rejected
	if _, err := svc.StartVerification(ctx, StartVerificationRequest{
		RawPhone:       "+14155552671",
		ConsentGranted: false,
	}); !errors.Is(err, ErrConsentRequired) {
		t.Fatalf("expected ErrConsentRequired, got %v", err)
	}

	// 2. Reserved test number (555-0199) must be blocked by default
	if _, err := svc.StartVerification(ctx, StartVerificationRequest{
		RawPhone:       "+14155550199",
		ConsentGranted: true,
	}); !errors.Is(err, ErrReservedTestNumber) {
		t.Fatalf("expected ErrReservedTestNumber for 555-0199, got %v", err)
	}

	// 3. Start valid SMS verification
	ch, err := svc.StartVerification(ctx, StartVerificationRequest{
		RawPhone:       "(415) 555-2671",
		DefaultRegion:  "US",
		Channel:        ChannelSMS,
		ClientIP:       "203.0.113.10",
		Purpose:        "mfa_enroll",
		ConsentGranted: true,
	})
	if err != nil {
		t.Fatalf("StartVerification failed: %v", err)
	}
	if ch.Phone.E164 != "+14155552671" || ch.MaskedDestination != "+141****2671" {
		t.Fatalf("unexpected challenge metadata: %+v", ch)
	}

	// 4. Immediate resend before Cooldown must fail with ErrCooldownActive
	if _, err := svc.StartVerification(ctx, StartVerificationRequest{
		RawPhone:       "+14155552671",
		ConsentGranted: true,
	}); !errors.Is(err, ErrCooldownActive) {
		t.Fatalf("expected ErrCooldownActive, got %v", err)
	}

	// Retrieve dispatched OTP from memory provider
	otpCode, ok := memProvider.LastOTPCodeFor("+14155552671")
	if !ok || len(otpCode) != 6 {
		t.Fatalf("expected 6-digit OTP in memory provider, got %q (ok=%v)", otpCode, ok)
	}

	// 5. Wrong code increments attempt counter
	if _, _, err := svc.CheckVerification(CheckVerificationRequest{
		ChallengeID: ch.ChallengeID,
		RawPhone:    "+14155552671",
		Code:        "000000",
	}); !errors.Is(err, ErrInvalidVerification) {
		t.Fatalf("expected ErrInvalidVerification on wrong code, got %v", err)
	}

	// 6. Correct code succeeds and produces a signed OwnershipAttestation
	att, valRes, err := svc.CheckVerification(CheckVerificationRequest{
		ChallengeID:   ch.ChallengeID,
		RawPhone:      "415-555-2671",
		DefaultRegion: "US",
		Code:          otpCode,
	})
	if err != nil {
		t.Fatalf("CheckVerification with valid OTP failed: %v", err)
	}
	if !valRes.OwnershipVerified || att.E164 != "+14155552671" || att.Purpose != "mfa_enroll" {
		t.Fatalf("unexpected attestation or validation result: att=%+v val=%+v", att, valRes)
	}
	if err := svc.VerifyAttestation(att); err != nil {
		t.Fatalf("VerifyAttestation failed on valid attestation: %v", err)
	}

	// 7. Replaying a consumed challenge must fail with ErrChallengeConsumed
	if _, _, err := svc.CheckVerification(CheckVerificationRequest{
		ChallengeID: ch.ChallengeID,
		RawPhone:    "+14155552671",
		Code:        otpCode,
	}); !errors.Is(err, ErrChallengeConsumed) {
		t.Fatalf("expected ErrChallengeConsumed on replay, got %v", err)
	}

	// 8. Tampering with attestation E164 must fail VerifyAttestation
	tampered := att
	tampered.E164 = "+14155559999"
	if err := svc.VerifyAttestation(tampered); !errors.Is(err, ErrInvalidAttestation) {
		t.Fatalf("expected ErrInvalidAttestation for tampered E164, got %v", err)
	}

	// 9. Advance clock past cooldown and start a Voice verification challenge, then test rate limit
	now = now.Add(45 * time.Second)
	chVoice, err := svc.StartVerification(ctx, StartVerificationRequest{
		RawPhone:       "+14155552671",
		Channel:        ChannelVoice,
		ClientIP:       "203.0.113.10",
		ConsentGranted: true,
	})
	if err != nil {
		t.Fatalf("Voice StartVerification failed: %v", err)
	}
	if len(memProvider.InitiatedCalls()) != 1 {
		t.Fatalf("expected 1 initiated voice call, got %d", len(memProvider.InitiatedCalls()))
	}

	// 3rd start within 15-minute window must hit MaxStartsPerWindow=2 rate limit
	now = now.Add(45 * time.Second)
	if _, err := svc.StartVerification(ctx, StartVerificationRequest{
		RawPhone:       "+14155552671",
		ConsentGranted: true,
	}); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited on 3rd start within window, got %v", err)
	}

	// Exhaust 3 failed attempts on chVoice -> ErrMaxAttemptsExceeded
	for i := 0; i < 2; i++ {
		_, _, err = svc.CheckVerification(CheckVerificationRequest{
			ChallengeID: chVoice.ChallengeID,
			RawPhone:    "+14155552671",
			Code:        "999999",
		})
		if !errors.Is(err, ErrInvalidVerification) {
			t.Fatalf("attempt %d: expected ErrInvalidVerification, got %v", i+1, err)
		}
	}
	_, _, err = svc.CheckVerification(CheckVerificationRequest{
		ChallengeID: chVoice.ChallengeID,
		RawPhone:    "+14155552671",
		Code:        "999999",
	})
	if !errors.Is(err, ErrMaxAttemptsExceeded) {
		t.Fatalf("attempt 3: expected ErrMaxAttemptsExceeded, got %v", err)
	}
}

func TestWebhookSMSProviderAndWebFormHelpers(t *testing.T) {
	secret := []byte("webhook-hmac-secret")
	var gotSig string
	var gotBody []byte

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSig = r.Header.Get("X-RawGo-Signature-256")
		gotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	provider := &WebhookSMSProvider{
		EndpointURL:   srv.URL,
		SigningSecret: secret,
		Client:        srv.Client(),
	}
	num, err := Parse("+14155552671", "US")
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := provider.SendSMS(context.Background(), SMSMessage{
		ID:             "msg_1",
		To:             num,
		Body:           "Hello from RawGo Phone!",
		ConsentGranted: true,
		IdempotencyKey: "idem_1",
	})
	if err != nil {
		t.Fatalf("WebhookSMSProvider.SendSMS failed: %v", err)
	}
	if receipt.Segments != 1 || receipt.Encoding != "GSM-7" {
		t.Fatalf("unexpected SMS receipt: %+v", receipt)
	}

	mac := hmac.New(sha256.New, secret)
	mac.Write(gotBody)
	expectedSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if gotSig != expectedSig {
		t.Fatalf("webhook signature mismatch: got %q, want %q", gotSig, expectedSig)
	}

	// Test progressive-enhancement HTML and HTTP form parser
	htmlWidget := RenderPhoneInputHTML(PhoneInputConfig{
		IDPrefix:       "signup-phone",
		FieldName:      "mobile",
		DefaultRegion:  "GB",
		Required:       true,
		AllowedRegions: []string{"US", "GB", "FR"},
	})
	if !strings.Contains(htmlWidget, `name="mobile"`) || !strings.Contains(htmlWidget, `name="mobile_region"`) || !strings.Contains(htmlWidget, `value="GB"`) {
		t.Fatalf("unexpected RenderPhoneInputHTML output: %s", htmlWidget)
	}
	if !strings.Contains(PhoneInputEnhancerJS(), "data-rawgo-phone-widget") {
		t.Fatalf("expected PhoneInputEnhancerJS to target data-rawgo-phone-widget")
	}

	formVals := url.Values{
		"mobile":        {"07911 123456"},
		"mobile_region": {"GB"},
	}
	req := httptest.NewRequest(http.MethodPost, "/signup", strings.NewReader(formVals.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	parsedFormNum, valRes, err := ParseHTTPFormPhone(req, "mobile", "mobile_region", "US")
	if err != nil || !valRes.IsValidForRegion || parsedFormNum.E164 != "+447911123456" {
		t.Fatalf("ParseHTTPFormPhone failed: num=%+v val=%+v err=%v", parsedFormNum, valRes, err)
	}
}
