package faker

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestUniqueAndOptionalConstraints(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Seed = 999
	cfg.MaxUniqueAttempts = 64
	f := NewWithConfig(cfg)

	seen := make(map[int]bool)
	for i := 0; i < 5; i++ {
		val, err := Unique(f, "small_domain", func(fk *Faker) int {
			v, _ := fk.IntRange(1, 5)
			return v
		})
		if err != nil {
			t.Fatalf("unexpected Unique error on step %d: %v", i, err)
		}
		if seen[val] {
			t.Fatalf("duplicate value %d returned by Unique", val)
		}
		seen[val] = true
	}

	// 6th draw from a 5-element domain must fail with ErrUniquenessExhausted
	if _, err := Unique(f, "small_domain", func(fk *Faker) int {
		v, _ := fk.IntRange(1, 5)
		return v
	}); !errors.Is(err, ErrUniquenessExhausted) {
		t.Fatalf("expected ErrUniquenessExhausted, got %v", err)
	}

	// Resetting scope allows reuse
	f.ResetUnique("small_domain")
	if _, err := Unique(f, "small_domain", func(fk *Faker) int {
		v, _ := fk.IntRange(1, 5)
		return v
	}); err != nil {
		t.Fatalf("expected Unique to succeed after ResetUnique, got %v", err)
	}

	// Optional probability 0.0 -> always nil; 1.0 -> always non-nil
	vNil, err := Optional(f, 0.0, func(fk *Faker) string { return fk.Word() })
	if err != nil || vNil != nil {
		t.Fatalf("expected nil from Optional(0.0), got %v (err=%v)", vNil, err)
	}
	vPresent, err := Optional(f, 1.0, func(fk *Faker) string { return fk.Word() })
	if err != nil || vPresent == nil || *vPresent == "" {
		t.Fatalf("expected non-nil from Optional(1.0), got %v (err=%v)", vPresent, err)
	}
}

type sampleAccountFixture struct {
	Seq       int
	ID        string
	FullName  string
	Email     string
	Role      string
	Suspended bool
	Tag       string
}

func TestFactoryTraitsOverridesAndParallelDeterminism(t *testing.T) {
	buildFactory := func(seed uint64) *Factory[sampleAccountFixture] {
		f := NewSeeded(seed)
		fac, err := NewFactory(f, func(rf *Faker, seq int) (sampleAccountFixture, error) {
			p := rf.Person()
			return sampleAccountFixture{
				Seq:      seq,
				ID:       rf.UUIDv4(),
				FullName: p.FullName,
				Email:    p.Email,
				Role:     "member",
			}, nil
		})
		if err != nil {
			t.Fatalf("NewFactory failed: %v", err)
		}
		fac.WithTrait("admin", func(rf *Faker, seq int, item *sampleAccountFixture) error {
			item.Role = "admin"
			return nil
		}).WithTrait("suspended", func(rf *Faker, seq int, item *sampleAccountFixture) error {
			item.Suspended = true
			return nil
		})
		return fac
	}

	facSeq, err := buildFactory(2026).ApplyTraits("admin", "suspended")
	if err != nil {
		t.Fatalf("ApplyTraits failed: %v", err)
	}
	facSeq = facSeq.WithOverride(func(rf *Faker, seq int, item *sampleAccountFixture) error {
		item.Tag = rf.Bothify("TAG-??-###")
		return nil
	})

	facPar4, _ := buildFactory(2026).ApplyTraits("admin", "suspended")
	facPar4 = facPar4.WithOverride(func(rf *Faker, seq int, item *sampleAccountFixture) error {
		item.Tag = rf.Bothify("TAG-??-###")
		return nil
	})

	facPar16, _ := buildFactory(2026).ApplyTraits("admin", "suspended")
	facPar16 = facPar16.WithOverride(func(rf *Faker, seq int, item *sampleAccountFixture) error {
		item.Tag = rf.Bothify("TAG-??-###")
		return nil
	})

	ctx := context.Background()
	seqItems, err := facSeq.Make(ctx, 250)
	if err != nil {
		t.Fatalf("Make failed: %v", err)
	}
	par4Items, err := facPar4.MakeParallel(ctx, 250, 4)
	if err != nil {
		t.Fatalf("MakeParallel(4) failed: %v", err)
	}
	par16Items, err := facPar16.MakeParallel(ctx, 250, 16)
	if err != nil {
		t.Fatalf("MakeParallel(16) failed: %v", err)
	}

	for i := 0; i < 250; i++ {
		if seqItems[i] != par4Items[i] || seqItems[i] != par16Items[i] {
			t.Fatalf("record %d mismatch between Make and MakeParallel:\nseq=%+v\npar4=%+v\npar16=%+v",
				i, seqItems[i], par4Items[i], par16Items[i])
		}
		if seqItems[i].Role != "admin" || !seqItems[i].Suspended || !strings.HasPrefix(seqItems[i].Tag, "TAG-") {
			t.Fatalf("record %d traits/override not applied: %+v", i, seqItems[i])
		}
	}

	// Unknown trait error
	if _, err := buildFactory(1).ApplyTraits("nonexistent"); !errors.Is(err, ErrUnknownTrait) {
		t.Fatalf("expected ErrUnknownTrait, got %v", err)
	}
	// Batch limit exceeded
	if _, err := facSeq.Make(ctx, DefaultMaxBatchSize+1); !errors.Is(err, ErrBatchLimitExceeded) {
		t.Fatalf("expected ErrBatchLimitExceeded, got %v", err)
	}
}

type nestedAddressStruct struct {
	City       string `faker:"city"`
	Country    string `faker:"country"`
	PostalCode string `faker:"postal_code"`
}

type taggedUserFixture struct {
	ID          string              `faker:"uuid_v4"`
	ULID        string              `faker:"ulid"`
	FirstName   string              `faker:"first_name"`
	LastName    string              `faker:"last_name"`
	Email       string              `faker:"safe_email"`
	Phone       string              `faker:"phone_e164"`
	Role        string              `faker:"oneof:owner,admin,auditor"`
	SeatCount   int                 `faker:"int:5,50"`
	QuotaGB     float64             `faker:"float:10.5,99.5"`
	LicenseCode string              `faker:"pattern:LIC-???-####"`
	Handle      string              `faker:"template:{{first_name}}.{{last_name}}"`
	Bio         string              `faker:"sentence:6"`
	CustomBadge string              `faker:"custom_badge"`
	Tags        []string            `faker:"slice:3"`
	Address     nestedAddressStruct
	Manager     *nestedAddressStruct
	CreatedAt   time.Time           `faker:"past_time"`
	Ignored     string              `faker:"-"`
}

func TestStructPopulateAndValidation(t *testing.T) {
	f := NewSeeded(5150)
	_ = f.RegisterProvider("custom_badge", func(fk *Faker) (any, error) {
		return fk.Numerify("CB-####"), nil
	})

	var u taggedUserFixture
	u.Ignored = "keep-me"
	if err := f.Populate(&u); err != nil {
		t.Fatalf("Populate failed: %v", err)
	}

	if u.ID == "" || len(u.ULID) != 26 || u.FirstName == "" || u.LastName == "" {
		t.Fatalf("identity fields not populated: %+v", u)
	}
	if !strings.HasSuffix(u.Email, "example.com") &&
		!strings.HasSuffix(u.Email, "example.org") &&
		!strings.HasSuffix(u.Email, "example.net") &&
		!strings.HasSuffix(u.Email, ".test") {
		t.Fatalf("expected safe email, got %s", u.Email)
	}
	if u.Role != "owner" && u.Role != "admin" && u.Role != "auditor" {
		t.Fatalf("unexpected oneof Role: %s", u.Role)
	}
	if u.SeatCount < 5 || u.SeatCount > 50 {
		t.Fatalf("SeatCount out of range [5,50]: %d", u.SeatCount)
	}
	if u.QuotaGB < 10.5 || u.QuotaGB > 99.5 {
		t.Fatalf("QuotaGB out of range [10.5,99.5]: %f", u.QuotaGB)
	}
	if !strings.HasPrefix(u.LicenseCode, "LIC-") || !strings.HasPrefix(u.CustomBadge, "CB-") {
		t.Fatalf("pattern or custom provider failed: license=%s badge=%s", u.LicenseCode, u.CustomBadge)
	}
	if len(u.Tags) != 3 || u.Address.City == "" || u.Manager == nil || u.Manager.Country == "" {
		t.Fatalf("nested struct, pointer, or slice not populated: %+v", u)
	}
	if u.Ignored != "keep-me" {
		t.Fatalf("expected faker:\"-\" field to remain untouched, got %s", u.Ignored)
	}

	// Negative target checks
	if err := f.Populate(nil); !errors.Is(err, ErrInvalidTarget) {
		t.Fatalf("expected ErrInvalidTarget for nil, got %v", err)
	}
	notStruct := 42
	if err := f.Populate(&notStruct); !errors.Is(err, ErrInvalidTarget) {
		t.Fatalf("expected ErrInvalidTarget for non-struct pointer, got %v", err)
	}

	type badTagStruct struct {
		Field string `faker:"unknown_rule_xyz"`
	}
	var bad badTagStruct
	if err := f.Populate(&bad); !errors.Is(err, ErrUnsupportedTag) {
		t.Fatalf("expected ErrUnsupportedTag for unknown tag, got %v", err)
	}
}

func TestRelationalDatasetAndIntegrity(t *testing.T) {
	f := NewSeeded(20260202)
	spec := DefaultDatasetSpec()

	ds, err := BuildRelationalDataset(context.Background(), f, spec)
	if err != nil {
		t.Fatalf("BuildRelationalDataset failed: %v", err)
	}
	if len(ds.Companies) != spec.Companies ||
		len(ds.Products) != spec.Products ||
		len(ds.Orders) != spec.Companies*spec.CustomersPerCompany*spec.OrdersPerCustomer ||
		len(ds.Invoices) != len(ds.Orders) {
		t.Fatalf("unexpected entity counts in RelationalDataset")
	}

	if err := ds.VerifyIntegrity(); err != nil {
		t.Fatalf("VerifyIntegrity failed on valid dataset: %v", err)
	}

	// Corrupt a foreign key and ensure VerifyIntegrity detects it
	savedCustomerID := ds.Orders[0].CustomerID
	ds.Orders[0].CustomerID = "non-existent-customer"
	if err := ds.VerifyIntegrity(); !errors.Is(err, ErrDatasetIntegrity) {
		t.Fatalf("expected ErrDatasetIntegrity when Order.CustomerID is corrupted, got %v", err)
	}
	ds.Orders[0].CustomerID = savedCustomerID

	// Corrupt line-item math and ensure VerifyIntegrity detects it
	ds.Orders[0].TotalCents += 100
	if err := ds.VerifyIntegrity(); !errors.Is(err, ErrDatasetIntegrity) {
		t.Fatalf("expected ErrDatasetIntegrity when Order.TotalCents is corrupted, got %v", err)
	}
}

func TestEdgeCasesAndStreamingExporters(t *testing.T) {
	f := NewSeeded(7070)
	ec := f.EdgeCases()
	if len(ec.BoundaryStrings) == 0 || len(ec.UnicodeStrings) == 0 || len(ec.InjectionStrings) == 0 || len(ec.SpecialTimestamps) == 0 {
		t.Fatalf("expected populated EdgeCaseCatalog, got %+v", ec)
	}

	ctx := context.Background()
	var jsonBuf bytes.Buffer
	err := StreamJSON(ctx, &jsonBuf, 5, func(seq int) (PersonProfile, error) {
		return f.Fork(uint64(seq)).Person(), nil
	})
	if err != nil {
		t.Fatalf("StreamJSON failed: %v", err)
	}
	var decoded []PersonProfile
	if err := json.Unmarshal(jsonBuf.Bytes(), &decoded); err != nil || len(decoded) != 5 {
		t.Fatalf("StreamJSON produced invalid JSON array: len=%d err=%v", len(decoded), err)
	}

	var jsonlBuf bytes.Buffer
	err = StreamJSONLines(ctx, &jsonlBuf, 4, func(seq int) (ProductRecord, error) {
		return f.Fork(uint64(seq)).Product(), nil
	})
	if err != nil {
		t.Fatalf("StreamJSONLines failed: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(jsonlBuf.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 JSONL lines, got %d", len(lines))
	}

	var csvBuf bytes.Buffer
	err = StreamCSV(ctx, &csvBuf, []string{"seq", "email", "country"}, 4, func(seq int) ([]string, error) {
		rf := f.Fork(uint64(seq))
		return []string{rf.Numerify("#"), rf.SafeEmail(), rf.CountryCode()}, nil
	})
	if err != nil {
		t.Fatalf("StreamCSV failed: %v", err)
	}
	records, err := csv.NewReader(&csvBuf).ReadAll()
	if err != nil || len(records) != 5 { // 1 header + 4 rows
		t.Fatalf("StreamCSV read failed: len=%d err=%v", len(records), err)
	}

	// Canceled context must abort streaming
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := StreamJSONLines(cancelCtx, &jsonlBuf, 10, func(seq int) (string, error) {
		return "x", nil
	}); err == nil {
		t.Fatal("expected canceled context error from StreamJSONLines")
	}
}

func TestConcurrentSharedFakerRaceSafety(t *testing.T) {
	f := NewSeeded(1234567)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				_ = f.Person()
				_ = f.Address()
				_ = f.Order("", 3)
				_ = f.UUIDv4()
				_ = f.ULID(time.Time{})
				_ = f.NextSequence("shared")
			}
		}()
	}
	wg.Wait()
	if got := f.NextSequence("shared"); got != 8*50+1 {
		t.Fatalf("expected sequence 401 after 400 concurrent increments, got %d", got)
	}
}
