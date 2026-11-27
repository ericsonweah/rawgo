package payment

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"
)

func FuzzParseDecimalMoney(f *testing.F) {
	f.Add("100.00", "USD")
	f.Add("0.01", "USD")
	f.Add("-42.99", "EUR")
	f.Add("5000", "JPY")
	f.Add("12.345", "KWD")
	f.Add("999999999999999999999", "USD")
	f.Add("12.3.4", "USD")
	f.Add("", "USD")

	f.Fuzz(func(t *testing.T, input string, currency string) {
		m, err := ParseDecimalMoney(input, Currency(currency))
		if err != nil {
			return
		}
		// Round-trip invariant: formatting and re-parsing must yield the exact same minor units
		formatted := m.FormatDecimal()
		reparsed, err := ParseDecimalMoney(formatted, m.Currency)
		if err != nil {
			t.Fatalf("failed to reparse formatted money %q (%s): %v", formatted, m.Currency, err)
		}
		if reparsed.Amount != m.Amount || reparsed.Currency != m.Currency {
			t.Fatalf("round-trip mismatch: %v != %v (formatted=%q)", reparsed, m, formatted)
		}
	})
}

func FuzzMoneyAllocate(f *testing.F) {
	f.Add(int64(100), int64(1), int64(1), int64(1))
	f.Add(int64(0), int64(5), int64(0), int64(5))
	f.Add(int64(-1000), int64(3), int64(7), int64(2))

	f.Fuzz(func(t *testing.T, amount int64, w1, w2, w3 int64) {
		if amount > 1_000_000_000_000 || amount < -1_000_000_000_000 {
			return
		}
		if w1 < 0 || w2 < 0 || w3 < 0 || w1 > 1_000_000 || w2 > 1_000_000 || w3 > 1_000_000 {
			return
		}
		m := Money{Amount: amount, Currency: USD}
		parts, err := m.Allocate([]int64{w1, w2, w3})
		if err != nil {
			return
		}
		var sum int64
		for _, p := range parts {
			sum += p.Amount
		}
		if sum != amount {
			t.Fatalf("penny conservation violated: sum(%v)=%d != %d", parts, sum, amount)
		}
	})
}

func FuzzValidateNoRawCardData(f *testing.F) {
	f.Add("pm_tok_safe", "order_id", "ord_12345")
	f.Add("4111111111111111", "card_number", "4242")
	f.Add("pm_tok_2", "notes", "4111111111111111")
	f.Add("pm_tok_3", "cvv", "123")

	f.Fuzz(func(t *testing.T, tokenRef, k, v string) {
		_ = ValidateNoRawCardData(tokenRef, map[string]string{k: v})
	})
}

func FuzzVerifyHMACWebhookHeader(f *testing.F) {
	f.Add("t=1730000000,v1=abcdef0123456789", []byte(`{"id":"evt_1"}`))
	f.Add("invalid_header", []byte(`{}`))
	f.Add("t=-1,v1=", []byte(`{"type":"payment.captured"}`))

	f.Fuzz(func(t *testing.T, sigHeader string, payload []byte) {
		_ = VerifyHMACWebhookHeader(
			sigHeader,
			payload,
			[][]byte{[]byte("whsec_primary_fuzz"), []byte("whsec_secondary_fuzz")},
			5*time.Minute,
			time.Unix(1730000000, 0).UTC(),
		)
	})
}

func BenchmarkMoneyArithmeticAndAllocate(b *testing.B) {
	base := Money{Amount: 19999, Currency: USD}
	weights := []int64{3, 2, 1}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		taxed, err := base.MultiplyBasisPoints(10825, RoundHalfEven)
		if err != nil {
			b.Fatal(err)
		}
		parts, err := taxed.Allocate(weights)
		if err != nil || len(parts) != 3 {
			b.Fatal(err)
		}
	}
}

func BenchmarkCreateAndCapturePayment(b *testing.B) {
	store := NewMemoryStore()
	det := NewDeterministicProvider("deterministic")
	acct := MerchantAccount{
		MerchantID:   "merch_bench",
		TenantID:     "tenant_bench",
		ProviderName: "deterministic",
		Environment:  EnvSandbox,
		SecretKey:    "det_bench_sec",
	}
	engine, err := NewEngine(EngineConfig{
		Store:     store,
		Providers: []Provider{det},
		Merchants: []MerchantAccount{acct},
	})
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p, err := engine.CreatePayment(ctx, CreatePaymentInput{
			MerchantID:         "merch_bench",
			TenantID:           "tenant_bench",
			PaymentMethodRef:   "pm_bench_ok",
			PaymentMethodType:  MethodCard,
			Amount:             Money{Amount: 5000, Currency: USD},
			CaptureManual:      true,
			ConfirmImmediately: true,
			IdempotencyKey:     fmt.Sprintf("idem_create_%d", i),
		})
		if err != nil {
			b.Fatal(err)
		}
		_, err = engine.CapturePayment(ctx, CapturePaymentInput{
			MerchantID:     "merch_bench",
			TenantID:       "tenant_bench",
			PaymentID:      p.ID,
			Amount:         Money{Amount: 5000, Currency: USD},
			IdempotencyKey: fmt.Sprintf("idem_cap_%d", i),
		})
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkIdempotencyHit(b *testing.B) {
	store := NewMemoryStore()
	det := NewDeterministicProvider("deterministic")
	acct := MerchantAccount{
		MerchantID:   "merch_bench",
		TenantID:     "tenant_bench",
		ProviderName: "deterministic",
		Environment:  EnvSandbox,
		SecretKey:    "det_bench_sec",
	}
	engine, err := NewEngine(EngineConfig{
		Store:     store,
		Providers: []Provider{det},
		Merchants: []MerchantAccount{acct},
	})
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()

	input := CreatePaymentInput{
		MerchantID:         "merch_bench",
		TenantID:           "tenant_bench",
		PaymentMethodRef:   "pm_bench_ok",
		PaymentMethodType:  MethodCard,
		Amount:             Money{Amount: 5000, Currency: USD},
		CaptureManual:      false,
		ConfirmImmediately: true,
		IdempotencyKey:     "idem_cached_key",
	}
	if _, err := engine.CreatePayment(ctx, input); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := engine.CreatePayment(ctx, input); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkWebhookVerifyAndProcess(b *testing.B) {
	store := NewMemoryStore()
	det := NewDeterministicProvider("deterministic")
	acct := MerchantAccount{
		MerchantID:     "merch_bench",
		TenantID:       "tenant_bench",
		ProviderName:   "deterministic",
		Environment:    EnvSandbox,
		SecretKey:      "det_bench_sec",
		WebhookSecrets: [][]byte{[]byte("whsec_deterministic_test_secret")},
	}
	now := time.Now().UTC().Truncate(time.Second)
	engine, err := NewEngine(EngineConfig{
		Store:     store,
		Providers: []Provider{det},
		Merchants: []MerchantAccount{acct},
		Now:       func() time.Time { return now },
	})
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()

	p, err := engine.CreatePayment(ctx, CreatePaymentInput{
		MerchantID:         "merch_bench",
		TenantID:           "tenant_bench",
		PaymentMethodRef:   "pm_bench_ok",
		PaymentMethodType:  MethodCard,
		Amount:             Money{Amount: 5000, Currency: USD},
		CaptureManual:      false,
		ConfirmImmediately: true,
		IdempotencyKey:     "idem_wh_bench",
	})
	if err != nil {
		b.Fatal(err)
	}

	payload, _ := json.Marshal(ProviderWebhookEvent{
		EventID:           "evt_bench_1",
		EventType:         "payment.captured",
		ProviderPaymentID: p.ProviderPaymentID,
		LocalPaymentID:    p.ID,
		NewStatus:         StatusCaptured,
		Amount:            Money{Amount: 5000, Currency: USD},
		OccurredAt:        now,
	})
	headers := http.Header{}
	headers.Set("X-Payment-Signature", ComputeHMACWebhookHeader([]byte("whsec_deterministic_test_secret"), now, payload))

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := engine.ProcessWebhook(ctx, "merch_bench", payload, headers); err != nil {
			b.Fatal(err)
		}
	}
}
