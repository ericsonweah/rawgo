# Origin & First-Party Provenance (`primitives/store`)

In accordance with `AGENTS.md` ("RawGo-owned implementation may be incorporated from one primitive into another as native code owned and maintained by the receiving primitive"):

1. `primitives/store/crypto_columns.go` incorporates the pure-Go RFC 8439 `ChaCha20-Poly1305` / `XChaCha20-Poly1305` AEAD cipher, RFC 5869 `HKDF-SHA256` subkey derivation, versioned `StoreKeyRing`, and zero-knowledge `HMAC-SHA256` blind indexing from `primitives/crypto` (`chacha20poly1305.go` and `vault.go`).
2. `primitives/store/geo_spatial.go` incorporates the pure-Go WGS-84 Haversine & Vincenty geodesic distance formulas, Base-32 Geohash encoder, bounding-box pre-filtering, and ray-casting point-in-polygon containment helpers from `primitives/geo` (`geodesic.go`) for declarative `db:"geo"` Eloquent spatial queries (`WhereWithinRadius`, `WhereWithinVincentyRadius`, `WhereWithinBBox`, `WhereInPolygon`, `WhereGeohashPrefix`, and `OrderByDistance`).

All incorporated files are complete, first-party RawGo code owned and maintained within `primitives/store` so that `primitives/store` remains 100% self-contained with zero inter-primitive dependencies.
