# `rawgo-rawmongo` Architecture

## 1. Design Principles

1. **Zero Third-Party & Zero Sibling Dependencies**: `github.com/ericsonweah/rawgo/primitives/rawmongo` is a self-contained Go module using only the Go standard library. It has zero `require` and zero `replace` directives in `go.mod`.
2. **Explicit Resource Lifecycle**: Neither importing `rawmongo` nor calling `NewClient` opens TCP sockets or starts background goroutines. Network dialing happens only when `Connect(ctx)` or a database command is executed, and `Close(ctx)` deterministically drains logical sessions (`endSessions`) and closes all pooled connections.
3. **Full Native Escape Hatch**: Every high-level ORM abstraction (`Model[T]`, `Repository[T]`, `ModelQuery[T]`, `PipelineBuilder`) exposes the underlying `*Database`, `*Collection`, `*Cursor`, and raw BSON `D`/`Raw` wire representations so developers never lose access to native MongoDB capabilities.

---

## 2. Subsystem Architecture

```mermaid
flowchart TD
    ORM["Generic ORM Layer (Model[T], Repository[T], ModelQuery[T], Relations, ChangeTracker[T])"]
    Schema["Indexing, $jsonSchema & Lock-Protected Migrator"]
    CRUD["Collection CRUD, BulkWrite, Aggregation PipelineBuilder & ChangeStream"]
    Session["Logical Session Pool, Causal Consistency & Multi-Document ACID Transactions"]
    Client["Client Command Executor & Retryable Reads/Writes Engine"]
    Topology["SDAM Topology Monitor, ReadPreference Router & SRV DNS Discovery"]
    Pool["Per-Server Connection Pool, Handshake, SCRAM-SHA-256 / X.509 Auth & Observability"]
    Wire["MongoDB Wire Protocol (OP_MSG 2013, OP_COMPRESSED 2012, OP_QUERY 2004)"]
    BSON["Native BSON 1.1 & Extended JSON v2 Codec Engine"]

    ORM --> CRUD
    Schema --> CRUD
    CRUD --> Client
    Session --> Client
    Client --> Topology
    Topology --> Pool
    Pool --> Wire
    Wire --> BSON
    CRUD --> BSON
    ORM --> BSON
```

### Layer 1: Native BSON 1.1 & Extended JSON v2 (`bson_*.go`)
- Supports all 21 BSON 1.1 specification types (`Double` through `MaxKey`), IEEE 754-2008 `Decimal128` BID encoding, 12-byte `ObjectID`, `UUID` (`0x04`), and `Raw` zero-copy document traversal.
- Configurable security & resource `Limits` (`MaxDocumentSize: 16 MiB`, `MaxNestingDepth: 100`, strict CString interior NUL checks, UTF-8 validation, duplicate-key detection).
- Cached reflection struct codec (`sync.Map` keyed by `reflect.Type`) for fast struct marshaling/unmarshaling without repeated tag parsing.

### Layer 2: Wire Protocol, URI, Auth, Pooling & SDAM (`wire.go`, `uri.go`, `auth.go`, `pool.go`, `topology.go`)
- **Wire Protocol (`wire.go`)**: Frames and parses 16-byte `MsgHeader`, `OP_MSG` (`2013`) with Section Kind 0 (single BSON body), Section Kind 1 (document sequence payload for `insert`/`update`/`delete` batches), optional CRC-32C Castagnoli checksums, and `OP_COMPRESSED` (`2012`) using standard-library `compress/zlib`.
- **URI & SRV (`uri.go`)**: Parses `mongodb://` and `mongodb+srv://` URIs, validates option combinations (e.g., `directConnection=true` with multiple hosts, `w=0` with `j=true`, `tls=false` with `MONGODB-X509`), resolves DNS SRV/TXT records via `SRVResolver`, and redacts passwords in `RedactedURI()` / `String()`.
- **Authentication (`auth.go`)**: Implements full SCRAM-SHA-256 and SCRAM-SHA-1 SASL conversations (`saslStart` / `saslContinue`) with PBKDF2 key derivation, constant-time HMAC comparisons, and server signature verification, plus speculative authentication inside the initial `hello` handshake.
- **Connection Pool (`pool.go`)**: Manages per-server idle/in-use connections with `MaxPoolSize`, `MinPoolSize`, `MaxConnecting` dial concurrency semaphore, `MaxIdleTime` pruning, `WaitQueueTimeout`, and generation numbers so `clearPool()` immediately invalidates stale connections on network errors or primary stepdown.
- **Topology & Server Selection (`topology.go`)**: Maintains `TopologyDescription` and `ServerDescription` states (`Standalone`, `RSPrimary`, `RSSecondary`, `Mongos`, `LoadBalancer`), routes writable commands to primary/writable nodes, and routes read commands according to `ReadPreference` (`Primary`, `PrimaryPreferred`, `Secondary`, `SecondaryPreferred`, `Nearest`), tag sets, and `MaxStaleness`.

### Layer 3: Sessions, Retryable Operations & Transactions (`session.go`, `client.go`)
- Pools server sessions (`lsid` UUID v4) LIFO and sends `endSessions` on `Client.Close(ctx)`.
- Advances `$clusterTime` across every server response and attaches `afterClusterTime` on causally consistent session reads.
- Assigns monotonically increasing `txnNumber` for retryable writes and multi-document ACID transactions (`startTransaction`, `commitTransaction`, `abortTransaction`).
- `WithTransaction` automatically retries the user callback on `TransientTransactionError` and retries `commitTransaction` on `UnknownTransactionCommitResult` within a 120-second timeout budget.

### Layer 4: CRUD, Aggregation, Indexing, Migrations & Change Streams (`collection.go`, `cursor.go`, `aggregation.go`, `index_migration.go`, `changestream.go`)
- Full CRUD, atomic `FindOneAnd*`, and ordered/unordered `BulkWrite` returning aggregated `BulkWriteResult` and per-index `BulkWriteError` details.
- Batch-streaming `Cursor` and generic `TypedCursor[T]` with automatic `getMore` and `killCursors` cleanup.
- `IndexView.Reconcile` compares desired `IndexModel` definitions against existing server indexes and safely creates missing indexes or recreates conflicting specifications when `DropConflicting` is enabled.
- `Migrator` acquires a distributed TTL lock in `_rawmongo_migration_locks`, verifies SHA-256 checksums of previously applied migrations in `_rawmongo_migrations`, and executes `Up`/`Down`/`Status`.

### Layer 5: Generic ORM & Relationship Engine (`orm_model.go`, `orm_query.go`, `orm_relations.go`)
- Inspects struct metadata from `bson:"..."` and `mongo:"..."` / `rawmongo:"..."` / `model:"..."` tags (cached per `reflect.Type`).
- Supports primary key auto-generation (`ObjectID`, `UUID`, or prefixed string ID), `auto_now_add`/`auto_now` UTC millisecond timestamps, `soft_delete` (`deleted_at` filtering, `WithTrashed`, `OnlyTrashed`, `Restore`, `ForceDelete`), field defaults, string transforms (`trim`, `lowercase`, `uppercase`), and field validation (`required`, `min`, `max`, `in`, `regex`, custom `ModelValidator`).
- `TrackModel[T]` captures a BSON baseline snapshot and computes minimal `$set` / `$unset` diffs for `UpdateChanges`.
- Supports `HasOne`, `HasMany`, `BelongsTo`, and `ManyToMany` (array-of-references) relationships via both batch `$in` eager loading (`With(...)`, avoiding N+1 queries) and server-side `$lookup` aggregation joins (`WithLookup(...)`).
