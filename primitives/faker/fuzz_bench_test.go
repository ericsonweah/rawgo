package faker

import (
	"context"
	"io"
	"testing"
	"time"
)

func FuzzBothifyAndTemplate(f *testing.F) {
	f.Add(uint64(42), "SKU-???-####-***")
	f.Add(uint64(99), "Hello {{first_name}} {{last_name}} <{{safe_email}}> from {{city}}")
	f.Add(uint64(1), "Unclosed {{token and nested {{uuid_v4}}")
	f.Add(uint64(0), "")

	f.Fuzz(func(t *testing.T, seed uint64, pattern string) {
		if len(pattern) > 2048 {
			return
		}
		fk := NewSeeded(seed)
		b := fk.Bothify(pattern)
		if len(b) != len(pattern) {
			t.Fatalf("Bothify changed byte length: got %d, want %d", len(b), len(pattern))
		}
		_ = fk.Template(pattern)
	})
}

func FuzzVerifyLuhnAndIBAN(f *testing.F) {
	f.Add(uint64(101), "visa", "DE")
	f.Add(uint64(202), "mastercard", "GB")
	f.Add(uint64(303), "amex", "FR")

	f.Fuzz(func(t *testing.T, seed uint64, brand string, cc string) {
		fk := NewSeeded(seed)
		card := fk.TestCreditCard(brand)
		if !VerifyLuhn(card.Number) {
			t.Fatalf("generated card %s failed VerifyLuhn", card.Number)
		}
		iban := fk.TestIBAN(cc)
		if !VerifyIBAN(iban) {
			t.Fatalf("generated IBAN %s failed VerifyIBAN", iban)
		}
	})
}

func FuzzNumericAndTimeRanges(f *testing.F) {
	f.Add(uint64(7), int64(-500), int64(500))
	f.Add(uint64(13), int64(100), int64(100))
	f.Add(uint64(29), int64(50), int64(-10))

	f.Fuzz(func(t *testing.T, seed uint64, lo, hi int64) {
		fk := NewSeeded(seed)
		v, err := fk.Int64Range(lo, hi)
		if lo > hi {
			if err == nil {
				t.Fatalf("expected error when lo (%d) > hi (%d)", lo, hi)
			}
			return
		}
		if err != nil {
			t.Fatalf("unexpected error for [%d, %d]: %v", lo, hi, err)
		}
		if v < lo || v > hi {
			t.Fatalf("Int64Range(%d, %d) returned out-of-bounds %d", lo, hi, v)
		}
	})
}

func BenchmarkPRNGUint64(b *testing.B) {
	prng := NewDeterministicPRNG(DefaultSeed)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = prng.Uint64()
	}
}

func BenchmarkUUIDv4(b *testing.B) {
	f := NewSeeded(DefaultSeed)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = f.UUIDv4()
	}
}

func BenchmarkULID(b *testing.B) {
	f := NewSeeded(DefaultSeed)
	ts := DefaultReferenceTime()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = f.ULID(ts)
	}
}

func BenchmarkPersonProfile(b *testing.B) {
	f := NewSeeded(DefaultSeed)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = f.Person()
	}
}

func BenchmarkAddressProfile(b *testing.B) {
	f := NewSeeded(DefaultSeed)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = f.Address()
	}
}

func BenchmarkOrderAndInvoice(b *testing.B) {
	f := NewSeeded(DefaultSeed)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ord := f.Order("cust-bench", 3)
		_ = f.Invoice(ord)
	}
}

func BenchmarkPopulateStruct(b *testing.B) {
	f := NewSeeded(DefaultSeed)
	_ = f.RegisterProvider("custom_badge", func(fk *Faker) (any, error) {
		return fk.Numerify("CB-####"), nil
	})
	var target taggedUserFixture
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := f.Populate(&target); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkFactoryMake1000(b *testing.B) {
	f := NewSeeded(DefaultSeed)
	fac, _ := NewFactory(f, func(rf *Faker, seq int) (PersonProfile, error) {
		return rf.Person(), nil
	})
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := fac.Make(ctx, 1000); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkFactoryMakeParallel1000(b *testing.B) {
	f := NewSeeded(DefaultSeed)
	fac, _ := NewFactory(f, func(rf *Faker, seq int) (PersonProfile, error) {
		return rf.Person(), nil
	})
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := fac.MakeParallel(ctx, 1000, 8); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkStreamJSONLines1000(b *testing.B) {
	f := NewSeeded(DefaultSeed)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		err := StreamJSONLines(ctx, io.Discard, 1000, func(seq int) (ProductRecord, error) {
			return f.Product(), nil
		})
		if err != nil {
			b.Fatal(err)
		}
	}
}

var _ = time.UTC
