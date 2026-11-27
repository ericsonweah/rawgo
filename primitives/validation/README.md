# `rawgo-validator` (`github.com/ericsonweah/rawgo/primitives/validation` `v0.2.0`)

**Production-Grade, High-Performance Validation Engine for Go**

`rawgo-validator` (`github.com/ericsonweah/rawgo/primitives/validation` `v0.2.0`) is RawGo's standalone, zero-third-party-dependency validation primitive. It provides four complementary validation styles in one cohesive package:

1. **Fluent Value & Form Validation (`*Validator`)**: Chainable field checks (`Required`, `MinLen`, `MaxLen`, `ExactLen`, `ByteLen`, `Email`, `In`, `NotIn`, `IntRange`, `FloatRange`, `Pattern`, `HTTPURL`, `UUID`, `IP`, `Hostname`, `Slug`, `EqualsField`, `DateTime`, `NoControlChars`, `Check`) and `SanitizeOldInput`.
2. **Declarative Struct Tag Validation (`*Engine`)**: Pre-compiled, reflection-cached struct validation (`validate:"..."`, `label:"..."`, `json:"..."`, `sensitive:"true"`) with nested structs, `dive` slice/map traversal, cross-field comparisons (`eqfield`, `nefield`, `gtfield`, `gtefield`, `ltfield`, `ltefield`), conditional presence (`required_if`, `required_unless`, `required_with`, `required_without`, `excluded_with`), cycle detection, and `MaxDepth` enforcement.
3. **Immutable Compiled Schemas (`*StructSchema[T]` and `*MapSchema`)**: Tag-free or pre-compiled reusable schemas supporting partial PATCH validation (`ValidatePartial`, `ValidatePartialMap`), group constraints (`RequireAtLeastOne`, `RequireExactlyOne`, `MutuallyExclusive`), and conditional `When(predicate, ...)` rules.
4. **Context-Aware & Domain Extension Rules**: Custom deterministic rules (`RegisterRule`) and external state-dependent rules (`RegisterContextRule`, `Validatable`, `ContextValidatable`). External context rules execute **only after** all deterministic local rules on the field pass.

---

## Quick Start (Standalone Go)

### 1. Declarative Struct & Pre-Compiled Schema Validation

```go
package main

import (
	"context"
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/validation"
)

type SignupRequest struct {
	Username        string   `json:"username" label:"Username" validate:"required,slug,min=3,max=32"`
	Email           string   `json:"email" label:"Email" validate:"required,email"`
	Password        string   `json:"password" label:"Password" validate:"required,password_strength"`
	PasswordConfirm string   `json:"password_confirm" label:"Confirm Password" validate:"required,eqfield=Password"`
	Role            string   `json:"role" label:"Role" validate:"required,oneof=member admin"`
	AdminCode       string   `json:"admin_code" label:"Admin Code" validate:"required_if=Role admin,alphanum"`
	Tags            []string `json:"tags" validate:"max=5,unique_items,dive,required,slug"`
}

func main() {
	schema, _ := validation.CompileStructSchema[SignupRequest](nil)

	res, _ := schema.Validate(context.Background(), SignupRequest{
		Username:        "ada-lovelace",
		Email:           "ada@analytical.org",
		Password:        "AdaLovelace!1843",
		PasswordConfirm: "AdaLovelace!1843",
		Role:            "admin",
		AdminCode:       "BABBAGE1",
		Tags:            []string{"math", "engine"},
	})
	fmt.Println("valid:", res.Valid())
}
```

### 2. Dynamic Map & Partial PATCH Schema (`MapSchema`)

```go
ms := validation.NewMapSchema().
	MustField("email", "Email", "email").
	MustField("phone", "Phone", "e164").
	MustField("promo_code", "Promo Code", "alphanum").
	MustField("gift_card", "Gift Card", "alphanum").
	RequireAtLeastOne("email", "phone").
	MutuallyExclusive("promo_code", "gift_card")

res, err := ms.ValidateMap(ctx, payloadMap)
patchRes, err := ms.ValidatePartialMap(ctx, patchMap)
```

---

## Rule Reference & Zero-Value Semantics

- **Optional-by-Default**: Non-presence rules (`email`, `min`, `max`, `uuid`, `oneof`, etc.) pass when a value is empty/zero or a `nil` pointer. Combine with `required` or conditional rules (`required_if`, `required_without`) when presence is mandatory.
- **Pointer Semantics**:
  - `required`: rejects `nil` pointers AND dereferenced zero values (`""`, `0`, `false`).
  - `nonnil`: rejects `nil` pointers while allowing dereferenced zero values (`0`, `false`, `""`).
- **Built-in Rules**:
  - Presence: `required`, `nonnil`, `optional`, `omitempty`, `nullable`, `bail`
  - Size / Numeric: `min=N`, `max=N`, `len=N`, `between=A..B`, `gt=N`, `gte=N`, `lt=N`, `lte=N`, `eq=V`, `ne=V`, `unique_items`
  - Membership / String: `oneof=a b c`, `not_in=a b c`, `startswith=S`, `endswith=S`, `contains=S`, `excludes=S`, `lowercase`, `uppercase`
  - Structured Formats: `email`, `url`, `http_url`, `https_url`, `uuid`, `ulid`, `ip`, `ipv4`, `ipv6`, `cidr`, `hostname`, `alpha`, `alphanum`, `ascii`, `slug`, `numeric`, `hex`, `base64`, `semver`, `json`, `luhn`, `e164`, `iso3166_alpha2`, `iso4217`, `utf8`, `no_control_chars`, `password_strength`, `datetime=LAYOUT`, `pattern=REGEX`
  - Cross-Field & Conditional: `eqfield=F`, `nefield=F`, `gtfield=F`, `gtefield=F`, `ltfield=F`, `ltefield=F`, `required_if=F V`, `required_unless=F V`, `required_with=F`, `required_without=F`, `excluded_with=F`
  - Collections: `dive` (slices/arrays/maps), `keys`, `endkeys`

---

## Verification Commands

```bash
cd primitives/validation
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -v -race ./...
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -bench=. -benchmem -run=^$ ./...
```
