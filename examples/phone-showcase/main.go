package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/ericsonweah/rawgo/primitives/phone"
)

// ShowcaseReport summarizes the standalone phone primitive capabilities demonstrated by this showcase.
type ShowcaseReport struct {
	MetadataVersion    string                   `json:"metadata_version"`
	RegisteredRegions  int                      `json:"registered_regions"`
	ParsedExamples     []map[string]any         `json:"parsed_examples"`
	EmergencyDetected  phone.SpecialServiceResult `json:"emergency_detected"`
	ReservedTestStatus phone.ValidationResult   `json:"reserved_test_status"`
	OTPVerifiedE164    string                   `json:"otp_verified_e164"`
	AttestationValid   bool                     `json:"attestation_valid"`
	HTMLFormRendered   bool                     `json:"html_form_rendered"`
}

func runShowcase() (ShowcaseReport, error) {
	ctx := context.Background()
	reg := phone.DefaultRegistry()

	samples := []struct {
		raw    string
		region string
	}{
		{"(415) 555-2671 ext. 42", "US"},
		{"+1 416-555-2671", ""},
		{"+44 (0) 20 7946 0123", ""},
		{"+44 7797 123456", ""},
		{"06 6981 2345", "IT"},
		{"＋８１ ９０－１２３４－５６７８", "JP"},
		{"+٩٧١ ٥٠ ١٢٣ ٤٥٦٧", "AE"},
	}

	var parsedList []map[string]any
	for _, s := range samples {
		num, err := phone.Parse(s.raw, s.region)
		if err != nil {
			return ShowcaseReport{}, fmt.Errorf("parse %q (%s): %w", s.raw, s.region, err)
		}
		dialFromUS, err := phone.FormatDialFrom(num, "US")
		if err != nil {
			return ShowcaseReport{}, err
		}
		parsedList = append(parsedList, map[string]any{
			"raw":           s.raw,
			"e164":          num.E164,
			"region_iso2":   num.RegionISO2,
			"country":       num.CountryName,
			"type":          num.Type,
			"international": phone.Format(num, phone.FormatInternational),
			"national":      phone.Format(num, phone.FormatNational),
			"rfc3966":       phone.Format(num, phone.FormatRFC3966),
			"dial_from_us":  dialFromUS,
			"masked":        phone.Mask(num),
		})
	}

	em, ok := phone.ValidateSpecialService("112", "DE")
	if !ok || !em.IsEmergency {
		return ShowcaseReport{}, fmt.Errorf("expected 112 in DE to be recognized as emergency")
	}

	reservedVal := phone.Validate("(415) 555-0199", "US")
	if !reservedVal.IsReservedTestNumber {
		return ShowcaseReport{}, fmt.Errorf("expected 555-0199 to be flagged as reserved test range")
	}

	// Demonstrate OTP ownership verification over SMS
	mem := phone.NewMemoryTelephonyProvider()
	verifier := phone.NewVerificationService(phone.VerificationConfig{
		CodeLength:    6,
		TTL:           5 * time.Minute,
		Cooldown:      30 * time.Second,
		SigningSecret: []byte("standalone-showcase-signing-key!"),
		AppName:       "RawGoShowcase",
		SMS:           mem,
		Voice:         mem,
	})

	challenge, err := verifier.StartVerification(ctx, phone.StartVerificationRequest{
		RawPhone:       "07400 123456",
		DefaultRegion:  "GB",
		Channel:        phone.ChannelSMS,
		ClientIP:       "198.51.100.25",
		Purpose:        "account_signup",
		ConsentGranted: true,
	})
	if err != nil {
		return ShowcaseReport{}, err
	}

	code, ok := mem.LastOTPCodeFor(challenge.Phone.E164)
	if !ok {
		return ShowcaseReport{}, fmt.Errorf("missing OTP code in memory provider")
	}

	att, valRes, err := verifier.CheckVerification(phone.CheckVerificationRequest{
		ChallengeID:   challenge.ChallengeID,
		RawPhone:      "+44 7400 123456",
		DefaultRegion: "GB",
		Code:          code,
	})
	if err != nil {
		return ShowcaseReport{}, err
	}
	if !valRes.OwnershipVerified {
		return ShowcaseReport{}, fmt.Errorf("expected OwnershipVerified=true after CheckVerification")
	}
	if err := verifier.VerifyAttestation(att); err != nil {
		return ShowcaseReport{}, err
	}

	widgetHTML := phone.RenderPhoneInputHTML(phone.PhoneInputConfig{
		IDPrefix:       "contact-phone",
		FieldName:      "phone",
		DefaultRegion:  "US",
		Required:       true,
		AllowedRegions: []string{"US", "CA", "GB", "FR", "DE", "IT", "JP"},
	})

	return ShowcaseReport{
		MetadataVersion:    reg.Version(),
		RegisteredRegions:  len(reg.AllRegions()),
		ParsedExamples:     parsedList,
		EmergencyDetected:  em,
		ReservedTestStatus: reservedVal,
		OTPVerifiedE164:    att.E164,
		AttestationValid:   true,
		HTMLFormRendered:   len(widgetHTML) > 100,
	}, nil
}

func main() {
	report, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "phone-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(report)
}
