# `rawgo-faker` (`github.com/ericsonweah/rawgo/primitives/faker`)

**`rawgo-faker`** (`v0.2.0`) is RawGo's zero-third-party-dependency, deterministic, locale-aware synthetic data, model factory, and relational dataset generation primitive.

It is 100% self-contained (`0` `require` and `0` `replace` directives in [`go.mod`](./go.mod), `0` imports of `golang.org/x/...`, CGo, or sibling RawGo modules) and operates identically in standalone Go applications ([`examples/faker-showcase`](../../examples/faker-showcase)) and inside the composed [`github.com/ericsonweah/rawgo/mvc`](../../mvc) framework.

---

## Key Capabilities

1. **Cross-Platform Deterministic PRNG Engine ([`prng.go`](./prng.go))**:
   - Portable SplitMix64-initialized `xoshiro256**` engine ([`DeterministicPRNG`](./prng.go)) with Lemire's unbiased bounded range sampling (`Uint64N`) and Box-Muller Gaussian sampling (`NormalFloat64`).
   - Full 256-bit state checkpointing and replay (`SaveState` / `RestoreState`) for reproducing failing test cases.
   - Lock-free child stream derivation (`Fork(streamIndex)`) that produces independent, reproducible pseudorandom streams without mutating the parent `Faker` sequence.
2. **Multi-Locale Catalogs with Automatic Fallback ([`locale_and_catalog.go`](./locale_and_catalog.go))**:
   - Built-in RawGo-owned catalogs for `en_US`, `en_GB`, `fr_FR`, `de_DE`, `es_ES`, and `ja_JP` with automatic fallback to `FallbackLocale` (`en_US`) and custom catalog registration via `RegisterLocale`.
3. **Internally Coherent Domain Profiles ([`generators_identity_geo_net.go`](./generators_identity_geo_net.go), [`generators_text_num_biz.go`](./generators_text_num_biz.go))**:
   - [`PersonProfile`](./generators_identity_geo_net.go): aligned `FirstName`, `LastName`, `FullName`, `Username`, safe `Email`, `BirthDate`, exact integer `Age` relative to `ReferenceTime`, `PhoneE164`, `PhoneNational`, and locale-matched `AddressProfile`.
   - [`AddressProfile`](./generators_identity_geo_net.go): aligned `City`, `Region`, `RegionCode`, `PostalCode`, `Country`, `CountryCode`, and geographic bounding-box `Latitude`/`Longitude`.
   - [`OrderRecord`](./generators_text_num_biz.go) & [`InvoiceRecord`](./generators_text_num_biz.go): line-item quantities and unit prices in integer cents sum exactly to `SubtotalCents`, `TaxCents`, and `TotalCents`.
   - Checksum-valid synthetic financial identifiers (`TestCreditCard` + `VerifyLuhn`, `TestIBAN` + `VerifyIBAN`, `TestSSN`).
   - RFC 9562 `UUIDv4`, k-sortable `UUIDv7`, and 26-char Crockford Base32 `ULID`.
4. **Generic Model Factories, Traits & Parallel Determinism ([`factory_schema_dataset.go`](./factory_schema_dataset.go))**:
   - `Factory[T]` supports `WithTrait`, `ApplyTraits`, `WithOverride`, `MakeOne`, `Make`, and multi-goroutine `MakeParallel(ctx, count, workers)`.
   - Because each record index `i` uses `f.Fork(uint64(i))`, `Make(ctx, N)` and `MakeParallel(ctx, N, workers)` produce **bit-for-bit identical output slices** regardless of worker count or goroutine scheduling.
5. **Cached Struct-Tag Reflection Population (`Populate`)**:
   - Populates structs, nested structs, pointers, and slices using cached reflection plans (`faker:"first_name"`, `faker:"safe_email"`, `faker:"uuid_v4"`, `faker:"ulid"`, `faker:"int:10,100"`, `faker:"float:1.5,99.5"`, `faker:"oneof:a,b,c"`, `faker:"pattern:SKU-???-####"`, `faker:"template:{{first_name}}.{{last_name}}"`, `faker:"slice:3"`, `faker:"-"`).
6. **Multi-Entity Relational Dataset Graph & Streaming Exporters**:
   - `BuildRelationalDataset` constructs interconnected `Companies`, `Departments`, `Employees`, `Customers`, `Products`, `Orders`, and `Invoices` with `VerifyIntegrity()`.
   - `StreamJSON`, `StreamJSONLines`, and `StreamCSV` stream directly to any `io.Writer` with `context.Context` cancellation and zero full-slice memory buffering.

---

## Quick Start (Standalone Go)

```go
package main

import (
	"context"
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/faker"
)

func main() {
	f := faker.NewSeeded(2026)

	person := f.Person()
	fmt.Println(person.FullName, person.Email, person.Address.City)

	ds, _ := faker.BuildRelationalDataset(context.Background(), f, faker.DefaultDatasetSpec())
	if err := ds.VerifyIntegrity(); err == nil {
		fmt.Printf("Generated %d companies, %d orders, %d invoices\n",
			len(ds.Companies), len(ds.Orders), len(ds.Invoices))
	}
}
```

---

## Verification

```bash
cd primitives/faker
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -v ./...
GOWORK=off GOPROXY=off GOSUMDB=off go test -race ./...
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -run=^$ -bench=. -benchmem ./...
```
