// Package rawmongo provides RawGo's production-grade, 100% zero-third-party-dependency
// MongoDB wire-protocol driver, BSON 1.1 & Extended JSON v2 serialization engine,
// and full-featured generic ORM and persistence system.
//
// Built on the RawGo ("Go Extended") architecture, rawmongo uses only the Go standard
// library and self-contained RawGo-owned code. It does not import go.mongodb.org/mongo-driver,
// golang.org/x/*, or any other RawGo primitive (including rawgo-bson).
//
// Key Capabilities:
//   - Native MongoDB Wire Protocol: OP_MSG (opcode 2013, Kind 0 Body & Kind 1 Document Sequence,
//     CRC-32C Castagnoli checksums), OP_COMPRESSED (opcode 2012, zlib & noop), and OP_REPLY.
//   - Connection & Discovery: Standard mongodb:// and mongodb+srv:// URI parsing with DNS SRV/TXT
//     lookup, TLS 1.2/1.3, SCRAM-SHA-256 / SCRAM-SHA-1 / MONGODB-X509 / PLAIN authentication,
//     pooled connections with generation eviction, SDAM replica-set topology tracking, and
//     primary/secondary server selection with ReadPreference, ReadConcern, and WriteConcern.
//   - Complete Self-Contained BSON 1.1 & Extended JSON v2: All 21 BSON element types, IEEE 754-2008
//     Decimal128, 12-byte ObjectID, RFC 4122 UUID, 0-alloc Raw/RawValue/RawBuilder, cached struct
//     codecs, custom Registry codecs, and Canonical/Relaxed Extended JSON v2.
//   - Full-Featured MongoDB ORM: Struct models without mandatory base inheritance, primary key &
//     ObjectID generation, automatic timestamps, soft deletes, field defaults/transforms, model
//     validation, dirty-field change tracking, lifecycle hooks & observers, fluent Filter/Update
//     builders, N+1-free batch relationship loading (HasOne, HasMany, BelongsTo, ManyToMany,
//     Embedded) and server-side $lookup joins, aggregation pipeline builder, safe index
//     reconciliation, $jsonSchema validators, checksummed migrations, multi-document ACID
//     transactions, retryable reads/writes, and resumable Change Streams.
//   - Dual Integration: Works identically in standalone Go applications and when composed by
//     RawGo MVC (github.com/ericsonweah/rawgo/mvc).
package rawmongo
