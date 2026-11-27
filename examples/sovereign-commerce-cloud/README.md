# RawGo Flagship Application: Global Multi-Region Omni-Commerce, GraphQL Gateway, Exact FinTech Treasury & WebPush Studio (`examples/sovereign-commerce-cloud`)

`examples/sovereign-commerce-cloud` is a 100% zero-third-party-dependency global omni-commerce storefront, GraphQL gateway, exact minor-unit treasury, and Progressive Web App platform uniting 8 RawGo primitives:

1. **`primitives/graphql`**: Full GraphQL AST parser, schema execution engine, and generic `DataLoader[K, V]` coalescing N+1 child resolver lookups into a single batch call.
2. **`primitives/payment`**: Exact integer-minor-unit `Money` arithmetic solving Foemmel's conundrum (`$1.00` split `1:1:1` -> `[34, 33, 33]` cents) and banker's `RoundHalfEven` basis-point fee calculation.
3. **`primitives/feature`**: Deterministic SHA-256 rollout bucketing, SemVer (`OpSemVerGTE`), and attribute targeting rules.
4. **`primitives/i18n`**: BCP 47 `Accept-Language` negotiation, CLDR 6-form cardinal plural evaluation (`ar-EG`), and ICU `MessageFormat` plural interpolation.
5. **`primitives/image`**: High-precision `FilterLanczos3` aspect-preserving image resampling (`Fit`).
6. **`primitives/pwa`**: Web App Manifest normalization, subpath scope enforcement, and installability auditing (`AuditInstallability`).
7. **`primitives/push`**: RFC 8292 NIST P-256 VAPID key generation (`GenerateVAPIDKey`) and JWK thumbprint derivation.
8. **`primitives/nexosjs` (v0.2.0)**: Nested layout hierarchy (`/stores/:storeId/{graphql-catalog,settlement-treasury,global-rollout}`) with partial leaf layout diffing.

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
