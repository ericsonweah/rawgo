# Security Model & Trust Boundaries — `rawgo-sql`

## 1. Zero SQL Value Interpolation

`rawgo-sql` and its RawGo-owned drivers (`rawgo-mysql` and `rawgo-pg`) **never** interpolate parameter values into SQL text strings:
- `rawgo-mysql` executes parameterized statements via binary `COM_STMT_PREPARE` (`0x16`) + `COM_STMT_EXECUTE` (`0x17`), transmitting argument values in typed binary parameter frames separate from the SQL command text.
- `rawgo-pg` executes parameterized statements via PostgreSQL v3.0 Extended Query `Parse` (`'P'`) + `Bind` (`'B'`) + `Execute` (`'E'`).
- Hostile inputs containing quotes, backslashes, SQL comments, semicolons, UTF-8 multi-byte sequences, and NUL (`\x00`) bytes are bound strictly as data values.

## 2. Identifier Validation vs. `*Raw` Escape Hatches

SQL wire protocols do not allow binding table or column identifiers as query parameters. `rawgo-sql` enforces strict separation between identifiers, values, and raw SQL fragments:

- **Validated Identifiers**: `Select`, `From`, `InnerJoin`, `LeftJoin`, `WhereEq`, `OrderBy`, `GroupBy`, `InsertInto`, `Columns`, `Update`, and `DeleteFrom` validate every identifier via `ValidateIdent` / `ValidateSimpleIdent` (`^[A-Za-z_][A-Za-z0-9_]*$`, optionally `schema.table` or `table.column`, max 64 bytes per segment, zero NUL/quote/comment characters) and quote each segment per dialect (`` `col` `` on MySQL/MariaDB, `"col"` on PostgreSQL). Invalid identifiers fail immediately with `ErrInvalidIdentifier`.
- **Whitelisted Comparison Operators**: `Where(col, op, val)` permits only `=`, `!=`, `<>`, `<`, `<=`, `>`, `>=`, `LIKE`, `NOT LIKE`, `ILIKE`, and `NOT ILIKE`. Arbitrary strings in `op` fail with `KindConfig`.
- **Visible `*Raw` Trust Boundaries**: Escape hatches are named explicitly (`Raw(...)`, `SelectRaw`, `WhereRaw`, `HavingRaw`, `OrderByRaw`, `SetRaw`, plus direct `db.Exec` / `db.Query`). **Never** concatenate untrusted user strings into `*Raw` or direct SQL strings; pass dynamic values via `?` placeholders in `args...`.

## 3. Accidental Full-Table Mutation Guard

`Update("users").Set(...)` and `DeleteFrom("users")` **refuse to compile or execute** when no `WHERE` predicate is present, returning `ErrUnsafeUnrestrictedWrite` (`KindSafetyGuard`). Intentional full-table updates or deletes must call `.AllowUnrestricted()` explicitly.

## 4. Transport Security (TLS) & Anti-Downgrade Policy

- **Default TCP TLS Verification**: When `tls=` / `sslmode=` is omitted on a TCP DSN, both `rawgo-mysql` and `rawgo-pg` default to **`verify-full`** (full X.509 certificate chain verification + SAN hostname/IP verification, minimum TLS 1.2).
- **Zero Silent Downgrade**: Modes such as `prefer` that fall back to cleartext when a MITM strips the TLS capability flag are **explicitly rejected** (`KindTLS`). If TLS is configured and the server does not advertise SSL/TLS support, connection establishment aborts immediately before sending credentials.
- **Explicit Cleartext Opt-In**: Plain TCP or Unix-socket connections require explicit `tls=disable` (MySQL/MariaDB) or `sslmode=disable` (PostgreSQL).
- **Mutual TLS (mTLS)**: Client certificate authentication (`tlsCertFile` + `tlsKeyFile`) is supported and verified against `REQUIRE X509` server accounts.

## 5. Authentication Hardening

- **Insecure Legacy Plugins Refused**: `mysql_old_password` (pre-4.1 broken hash) and `mysql_clear_password` are rejected unconditionally (`KindAuth`). On `rawgo-pg`, cleartext (`R=3`) and MD5 (`R=5`) password requests are refused unless `AllowCleartextPassword` / `AllowLegacyMD5` is explicitly enabled (`KindAuth`).
- **PostgreSQL `SCRAM-SHA-256-PLUS` Channel Binding**: Over TLS (`*tls.Conn`), `rawgo-pg` negotiates `SCRAM-SHA-256-PLUS` (`p=tls-server-end-point` per RFC 5929 §4.1 binding the server leaf X.509 certificate digest into the SASL proof) when advertised by the server, enforces `channel_binding=require` against mechanism-stripping downgrades, and validates the server's final `v=` `ServerSignature` with constant-time `hmac.Equal`.
- **`caching_sha2_password` Key Protection**: Over non-TLS TCP (`tls=disable`), if the server cache misses (`0x04`), `rawgo-mysql` **refuses** to fetch an unauthenticated RSA public key from the wire by default (preventing active MITM public-key substitution). Configure TLS (`tls=verify-full`), pin the server's RSA public key via `serverPubKeyFile=/path/to/public_key.pem`, or explicitly opt in via `allowPublicKeyRetrieval=true` on trusted loopback networks.

## 6. Secret Redaction & Bounded Wire Allocations

- **Automatic Redaction**: `RedactDSN` and `SanitizeText` scrub passwords from URL DSNs (`mysql://user:REDACTED@host/db`), Go-MySQL DSNs (`user:REDACTED@tcp(host)/db`), and `key=value` connection strings across `Error.Error()`, `OperationEvent.RedactedTarget`, and CLI stderr output.
- **Query Parameter Privacy**: `Error` values and `OperationEvent` telemetry report `ArgCount` only — never raw query parameter values (which frequently contain PII, tokens, or financial data).
- **Bounded Frame Allocation**: Untrusted wire packet headers exceeding `MaxAllowedPacket` (`16 MiB` default on `rawgo-mysql`, `64 MiB` hard cap) fail before memory allocation (`KindProtocol`).

## 7. Application-Layer Responsibilities

`rawgo-sql` enforces transport, framing, parameter-binding, and unrestricted-write safety, but **consuming applications remain responsible for**:
- Enforcing tenant/row-level authorization predicates (`WhereEq("tenant_id", principal.TenantID)`) or database-level RLS policies.
- Validating business invariants (e.g., positive transfer amounts, idempotency keys) before mutating state.
- Managing database role least-privilege separation (e.g., separating DDL migration credentials from runtime DML credentials in production).
