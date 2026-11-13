# `rawgo-validator` Standalone Showcase (`examples/validator-showcase`)

Demonstrates direct usage of `github.com/ericsonweah/rawgo/primitives/validation` (`v0.2.0`) in an ordinary Go `net/http` application with zero RawGo MVC or third-party dependencies:

1. **User Registration (`POST /api/register`)**:
   - Cross-field password confirmation (`eqfield=Password`) with automatic sensitive value redaction.
   - Conditional requirement (`required_if=Role admin`).
   - Context-aware unique email check (`RegisterContextRule("unique_email", ...)`).
2. **Nested Order & Collection Validation (`POST /api/orders`)**:
   - Nested struct (`ShippingAddress`), slice `dive` with indexed error paths (`items[0].sku`), map key/value validation, and `excluded_with` mutual exclusion.
3. **Partial Profile Update (`PATCH /api/profile`)**:
   - `MapSchema.ValidatePartialMap` validating only keys present in the PATCH payload.

## Run Tests

```bash
cd examples/validator-showcase
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -v -race ./...
```
