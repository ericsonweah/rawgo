package phone

import (
	"context"
	"testing"
)

func FuzzParseAndValidate(f *testing.F) {
	seeds := []struct {
		raw    string
		region string
	}{
		{"+14155552671", "US"},
		{"(415) 555-2671 ext. 42", "US"},
		{"+44 (0) 20 7946 0123", "GB"},
		{"+39 06 6981 2345", "IT"},
		{"tel:+1-800-356-9377;ext=99", "US"},
		{"＋８１ ９０－１２３４－５６７８", "JP"},
		{"+٩٧١ ٥٠ ١٢٣ ٤٥٦٧", "AE"},
		{"911", "US"},
		{"112", "DE"},
		{"", ""},
		{"+++---((()))", "US"},
	}
	for _, s := range seeds {
		f.Add(s.raw, s.region)
	}

	f.Fuzz(func(t *testing.T, raw string, region string) {
		val := Validate(raw, region)
		num, err := Parse(raw, region)
		if err == nil {
			if num.E164 == "" || num.E164[0] != '+' {
				t.Fatalf("parsed number has invalid E164 %q for input (%q, %q)", num.E164, raw, region)
			}
			// Canonical E164 must re-parse identically
			reparsed, err2 := Parse(num.E164, num.RegionISO2)
			if err2 != nil {
				t.Fatalf("failed to re-parse canonical E164 %q: %v", num.E164, err2)
			}
			if reparsed.E164 != num.E164 {
				t.Fatalf("E164 drift on re-parse: %q vs %q", reparsed.E164, num.E164)
			}
			_ = Format(num, FormatInternational)
			_ = Format(num, FormatNational)
			_ = Format(num, FormatRFC3966)
			_ = Mask(num)
		}
		_ = val
	})
}

func BenchmarkParseE164(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, err := Parse("+14155552671", "US")
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkParseNationalFormatted(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, err := Parse("(415) 555-2671 ext. 123", "US")
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkValidate(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		res := Validate("+44 7911 123456", "GB")
		if !res.IsValidForRegion {
			b.Fatal("expected valid")
		}
	}
}

func BenchmarkFormatAllStyles(b *testing.B) {
	num, err := Parse("+442079460123", "GB")
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = Format(num, FormatE164)
		_ = Format(num, FormatInternational)
		_ = Format(num, FormatNational)
		_ = Format(num, FormatRFC3966)
		_ = Mask(num)
	}
}

func BenchmarkParseBatch10(b *testing.B) {
	inputs := []string{
		"+14155552671",
		"+14165552671",
		"+447911123456",
		"+33612345678",
		"+4915123456789",
		"+390669812345",
		"+819012345678",
		"+61412345678",
		"+5511987654321",
		"+919876543210",
	}
	opts := ParseOptions{DefaultRegion: "US"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res := ParseBatch(inputs, opts)
		if len(res) != 10 {
			b.Fatal("unexpected batch size")
		}
	}
}

func BenchmarkVerificationOTPFlow(b *testing.B) {
	ctx := context.Background()
	mem := NewMemoryTelephonyProvider()
	svc := NewVerificationService(VerificationConfig{
		Cooldown:           0,
		MaxStartsPerWindow: 10000000,
		SigningSecret:      []byte("bench-secret-key-32-bytes-long!!"),
		SMS:                mem,
	})
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ch, err := svc.StartVerification(ctx, StartVerificationRequest{
			RawPhone:       "+14155552671",
			DefaultRegion:  "US",
			Channel:        ChannelSMS,
			ConsentGranted: true,
		})
		if err != nil {
			b.Fatal(err)
		}
		code, _ := mem.LastOTPCodeFor("+14155552671")
		_, _, err = svc.CheckVerification(CheckVerificationRequest{
			ChallengeID: ch.ChallengeID,
			RawPhone:    "+14155552671",
			Code:        code,
		})
		if err != nil {
			b.Fatal(err)
		}
	}
}
