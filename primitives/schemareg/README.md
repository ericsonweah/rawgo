# `primitives/schemareg` — Transitive Schema Compatibility Lattice, Canonical Fingerprinting, Wire Framing & Bidirectional Schema Lenses (`v0.2.0`)

`github.com/ericsonweah/rawgo/primitives/schemareg` (`v0.2.0`) is a 100% zero-third-party-dependency Versioned Schema Registry (`AVRO`/`JSON`/`WIRE`), Transitive Compatibility Evaluator, Bidirectional Schema Lens Projector, Confluent-Compatible Binary Wire Framer, and Transactional CDC Log Miner & Outbox Router for RawGo.

## Capabilities

- **Transitive Compatibility Lattice & Structured Violations (`registry_and_compat.go`, `transitive_compat_and_wire_envelope.go`)**:
  - Enforces all 7 compatibility modes (`NONE`, `BACKWARD`, `FORWARD`, `FULL`, `BACKWARD_TRANSITIVE`, `FORWARD_TRANSITIVE`, `FULL_TRANSITIVE`) via `EvaluateCompatibility` and `CheckCompatibility`.
  - Produces structured `CompatibilityViolation` diagnostics inside `CompatibilityReport` (unwrapping to `ErrIncompatibleSchema`) for missing required fields without defaults (`MISSING_REQUIRED_DEFAULT`), numeric/enum narrowing (`TYPE_NARROWING_OR_MISMATCH`, `ENUM_SYMBOL_NARROWING`), union/nullable incompatibilities (`UNION_BRANCH_INCOMPATIBLE`, `NULLABILITY_INCOMPATIBLE`), and retired/duplicate wire field tag reuse (`FIELD_TAG_REUSE`).
- **Canonical Normalized Schema SHA-256 Fingerprinting (`CanonicalSchemaFingerprint`, `RegisterRawSchema`)**:
  - Strips `//` and `/* ... */` comments (while preserving string literals), removes non-semantic documentation fields (`doc`, `comment`, `$comment`), collapses Avro primitive type wrappers (`{"type":"string"}` -> `"string"`), sorts keys and order-independent sets canonically, and hashes compact canonical JSON so equivalent schemas deduplicate to the exact same `SchemaID`.
- **Confluent-Style 5-Byte Binary Wire Framing (`EncodeSchemaFramedPayload`, `DecodeSchemaFramedPayload`, `EncodeWirePayload`, `DecodeWirePayload`)**:
  - `0x00` magic byte + 4-byte big-endian `uint32` `SchemaID` framing for arbitrary binary and JSON payloads.
- **Declarative Bidirectional Schema Lens & Multi-Hop Projection (`ProjectRecordBetweenVersions`)**:
  - Projects records forward (`v1 -> v2 -> ... -> vN`) and backward (`vN -> ... -> v1`) across multi-hop version chains, automatically inverting `SchemaLens` rules (`LensRename`, `LensDefault`, `LensDrop`, `LensMapEnum`), resolving forward and reverse `FieldDef.Aliases`, injecting defaults, dropping obsolete fields, and coercing types.
- **Transactional CDC Log Miner & Outbox Router (`CDCLogMiner`)**:
  - LSN watermark checkpointing, uncommitted transaction filtering, automatic version migration, and dead-letter routing.
