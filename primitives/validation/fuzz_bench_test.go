package validation_test

import (
	"context"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/validation"
)

func FuzzFormatValidators(f *testing.F) {
	f.Add("alice@example.com")
	f.Add("https://example.org/path?q=1")
	f.Add("550e8400-e29b-41d4-a716-446655440000")
	f.Add("01ARZ3NDEKTSV4RRFFQ69G5FAV")
	f.Add("192.168.1.1")
	f.Add("2001:db8::1/64")
	f.Add("v1.2.3-rc.1+build.9")
	f.Add("+14155552671")
	f.Add("79927398713")

	f.Fuzz(func(t *testing.T, input string) {
		_ = validation.IsEmail(input)
		_ = validation.IsURL(input)
		_ = validation.IsHTTPURL(input)
		_ = validation.IsHTTPSURL(input)
		_ = validation.IsUUID(input)
		_ = validation.IsULID(input)
		_ = validation.IsIP(input)
		_ = validation.IsIPv4(input)
		_ = validation.IsIPv6(input)
		_ = validation.IsCIDR(input)
		_ = validation.IsHostname(input)
		_ = validation.IsSlug(input)
		_ = validation.IsSemVer(input)
		_ = validation.IsLuhn(input)
		_ = validation.IsE164(input)
	})
}

func FuzzEngineValueValidation(f *testing.F) {
	f.Add("ada@example.org", "required,email,max=64")
	f.Add("clean-slug-123", "required,slug,min=3,max=32")
	f.Add("admin", "required,oneof=member admin billing")

	eng := validation.NewEngine()
	f.Fuzz(func(t *testing.T, val, rules string) {
		_, _ = eng.ValidateValue(val, rules)
	})
}

type BenchPayload struct {
	Username string   `json:"username" validate:"required,slug,min=3,max=32"`
	Email    string   `json:"email" validate:"required,email"`
	Role     string   `json:"role" validate:"required,oneof=member admin viewer"`
	Age      int      `json:"age" validate:"required,between=18..120"`
	Website  string   `json:"website" validate:"https_url"`
	Tags     []string `json:"tags" validate:"required,min=1,max=5"`
}

var validBenchPayload = BenchPayload{
	Username: "ada-lovelace",
	Email:    "ada@analytical.org",
	Role:     "admin",
	Age:      36,
	Website:  "https://analytical.org/engine",
	Tags:     []string{"math", "computing"},
}

func BenchmarkHandwrittenStructValidation(b *testing.B) {
	p := validBenchPayload
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if strings.TrimSpace(p.Username) == "" || !validation.IsSlug(p.Username) || len(p.Username) < 3 || len(p.Username) > 32 {
			b.Fatal("invalid username")
		}
		if !validation.IsEmail(p.Email) {
			b.Fatal("invalid email")
		}
		if p.Role != "member" && p.Role != "admin" && p.Role != "viewer" {
			b.Fatal("invalid role")
		}
		if p.Age < 18 || p.Age > 120 {
			b.Fatal("invalid age")
		}
		if p.Website != "" && !validation.IsHTTPSURL(p.Website) {
			b.Fatal("invalid website")
		}
		if len(p.Tags) < 1 || len(p.Tags) > 5 {
			b.Fatal("invalid tags")
		}
	}
}

func BenchmarkEngineValidateStructCached(b *testing.B) {
	eng := validation.NewEngine()
	p := validBenchPayload
	_, _ = eng.ValidateStruct(&p)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := eng.ValidateStruct(&p)
		if err != nil || !res.Valid() {
			b.Fatalf("unexpected failure: %v %v", err, res)
		}
	}
}

func BenchmarkCompiledStructSchemaValidate(b *testing.B) {
	eng := validation.NewEngine()
	schema, err := validation.CompileStructSchema[BenchPayload](eng)
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	p := validBenchPayload
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := schema.Validate(ctx, p)
		if err != nil || !res.Valid() {
			b.Fatalf("unexpected failure: %v %v", err, res)
		}
	}
}

func BenchmarkCompiledStructSchemaParallel(b *testing.B) {
	eng := validation.NewEngine()
	schema, err := validation.CompileStructSchema[BenchPayload](eng)
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	p := validBenchPayload
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			res, err := schema.Validate(ctx, p)
			if err != nil || !res.Valid() {
				b.Fatalf("unexpected failure: %v %v", err, res)
			}
		}
	})
}

func BenchmarkIsUUIDZeroAlloc(b *testing.B) {
	id := "550e8400-e29b-41d4-a716-446655440000"
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if !validation.IsUUID(id) {
			b.Fatal("expected valid UUID")
		}
	}
}
