# `rawgo-rawmongo` (`github.com/ericsonweah/rawgo/primitives/rawmongo`)

**`rawgo-rawmongo`** is a production-grade, 100% zero-third-party-dependency MongoDB wire-protocol driver, BSON 1.1 & Extended JSON v2 engine, and generic ORM & persistence system for Go (`go 1.27+`).

It is engineered as a completely self-contained standalone RawGo primitive:
- **Zero third-party dependencies**: Uses only the Go standard library (`net`, `crypto/tls`, `crypto/hmac`, `crypto/sha256`, `crypto/x509`, `compress/zlib`, `reflect`, `encoding/binary`, `encoding/json`, `context`, `sync`).
- **Zero inter-primitive dependencies**: `primitives/rawmongo/go.mod` contains **zero** `require` and **zero** `replace` directives. It does not import `github.com/ericsonweah/rawgo/primitives/bson` or `github.com/ericsonweah/rawgo/mvc`; it owns and maintains its complete BSON 1.1 and Extended JSON v2 engine internally (see [`ORIGIN_AND_PROVENANCE.md`](./ORIGIN_AND_PROVENANCE.md)).
- **Explicit resource ownership**: Importing `rawmongo` or calling `rawmongo.NewClient(...)` opens **zero** network sockets and starts **zero** background goroutines. Connections are established explicitly on `client.Connect(ctx)` or command execution and released cleanly on `client.Close(ctx)`.

---

## Supported MongoDB Server Versions, Topologies & Protocol Capabilities

Verified against both the in-process `MiniMongoServer` protocol fixture and a live **`mongod v7.0.34`** replica-set instance (`--replSet rs0`):

| Capability Area | Supported & Verified Specification |
| :--- | :--- |
| **MongoDB Server Versions** | MongoDB **4.2, 4.4, 5.0, 6.0, 7.0, and 8.0** (`minWireVersion >= 6`, `maxWireVersion >= 8`; tested live against `mongod v7.0.34` `maxWireVersion=21`) |
| **Wire Protocol** | `OP_MSG` (`opCode = 2013`, section kind `0` body & kind `1` document sequences, optional CRC-32C checksum validation), `OP_COMPRESSED` (`opCode = 2012` with standard-library `zlib`), legacy handshake fallback `OP_QUERY` (`opCode = 2004`) |
| **Connection Strings & Discovery** | `mongodb://` (single host, replica-set seedlists, IPv6 `[::1]:27017`) and `mongodb+srv://` (`_mongodb._tcp.<host>` DNS SRV + TXT lookup with parent-domain validation and pluggable `SRVResolver`) |
| **Topologies** | Standalone (`directConnection=true`), Replica Set (`Primary`, `PrimaryPreferred`, `Secondary`, `SecondaryPreferred`, `Nearest`, tag sets, max staleness), Sharded (`mongos`), and Load-Balanced (`loadBalanced=true`) |
| **Authentication & TLS** | **SCRAM-SHA-256** (RFC 5802 / RFC 7677 with SASLprep normalization, server signature verification, and speculative handshake authentication), **SCRAM-SHA-1**, **MONGODB-X509** (mTLS client certificate), **PLAIN** (LDAP SASL), TLS 1.2+ (`tls=true`, `tlsCAFile`, `tlsCertificateKeyFile`, `tlsInsecure`) |
| **Connection Pooling** | Per-server concurrency-safe pool (`MaxPoolSize`, `MinPoolSize`, `MaxConnecting` dial semaphore, `MaxIdleTime`, `WaitQueueTimeout`, generation-based `ClearPool` on network/SDAM state transitions, `PoolMonitor` & `PoolStats`) |
| **Sessions & ACID Transactions** | Logical client session pool (`lsid` UUID v4 subtype `0x04`, `endSessions` on close), cluster time `$clusterTime` & causal consistency `afterClusterTime`, retryable reads & writes (`txnNumber`), and multi-document ACID transactions (`StartTransaction`, `CommitTransaction`, `AbortTransaction`, `WithTransaction` with `TransientTransactionError` and `UnknownTransactionCommitResult` retry loops) |
| **BSON 1.1 & Extended JSON v2** | All 21 BSON 1.1 element types (`Double`, `String`, `Document`, `Array`, `Binary`, `Undefined`, `ObjectID`, `Boolean`, `DateTime`, `Null`, `Regex`, `DBPointer`, `JavaScript`, `Symbol`, `CodeWithScope`, `Int32`, `Timestamp`, `Int64`, `Decimal128`, `MinKey`, `MaxKey`), zero-copy `Raw` & `RawValue` lookup, reflection struct codec with `sync.Map` metadata cache, Canonical & Relaxed Extended JSON v2, and streaming `.bson` `Encoder`/`Decoder` |
| **CRUD, Bulk, Aggregation & Change Streams** | `InsertOne`, `InsertMany`, `FindOne`, `Find`, `UpdateOne`, `UpdateMany`, `ReplaceOne`, `DeleteOne`, `DeleteMany`, `FindOneAndUpdate`, `FindOneAndReplace`, `FindOneAndDelete`, `BulkWrite` (ordered & unordered), `CountDocuments`, `EstimatedDocumentCount`, `Distinct`, fluent `PipelineBuilder` (`$match`, `$project`, `$group`, `$sort`, `$limit`, `$skip`, `$lookup`, `$unwind`, `$facet`, `$addFields`, `$bucket`, `$out`, `$merge`), and `Watch` (`ChangeStream` with automatic resume on resumable errors) |
| **Generic ORM & Migrations** | `Model[T]`, `Repository[T]`, `ModelQuery[T]`, `FilterBuilder` (with `WhereSafeEq` NoSQL operator-injection defense), `UpdateBuilder`, `Scope[T]`, offset `Paginate` & keyset `CursorPaginate`, `Chunk`, lifecycle hooks & `ModelObserver[T]`, `TrackModel` dirty-field `$set`/`$unset` diffing, relationships (`HasOne`, `HasMany`, `BelongsTo`, `ManyToMany`, batch `With` preloading & server-side `WithLookup`), `AutoMigrate[T]`, `$jsonSchema` validators, and lock-protected checksum-verified `Migrator` |

---

## Quick Start (Standalone Go Application)

```go
package main

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/ericsonweah/rawgo/primitives/rawmongo"
)

type Product struct {
	ID        rawmongo.ObjectID   `bson:"_id,omitempty" mongo:"primary"`
	SKU       string              `bson:"sku" mongo:"required,unique,trim,uppercase"`
	Title     string              `bson:"title" mongo:"required,trim"`
	Price     rawmongo.Decimal128 `bson:"price" mongo:"required"`
	Stock     int                 `bson:"stock" mongo:"default=0,min=0"`
	Status    string              `bson:"status" mongo:"default=active,in=draft|active|archived"`
	CreatedAt time.Time           `bson:"created_at" mongo:"auto_now_add,index"`
	UpdatedAt time.Time           `bson:"updated_at" mongo:"auto_now"`
	DeletedAt *time.Time          `bson:"deleted_at,omitempty" mongo:"soft_delete"`
}

func (Product) CollectionName() string { return "products" }

func main() {
	ctx := context.Background()

	client, err := rawmongo.Connect(ctx, "mongodb://127.0.0.1:27017/catalog_db")
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close(ctx)

	db := client.DefaultDatabase()

	// 1. Reconcile collection, $jsonSchema validator, and model indexes safely
	if _, err := rawmongo.AutoMigrate[Product](ctx, db, rawmongo.AutoMigrateOptions{
		ApplyValidator: true,
	}); err != nil {
		log.Fatal(err)
	}

	// 2. Create a typed Product model via generic Repository[Product]
	repo := rawmongo.NewRepository[Product](db)
	prod := &Product{
		SKU:   "   server-blade-x1  ",
		Title: "RawGo Blade Server X1",
		Price: rawmongo.MustParseDecimal128("2499.95"),
		Stock: 15,
	}
	if err := repo.Create(ctx, prod); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("Created ID=%s SKU=%s Price=%s\n", prod.ID.Hex(), prod.SKU, prod.Price.String())

	// 3. Query with safe scalar binding (blocks NoSQL $-operator injection)
	found, err := repo.Query().WhereSafeEq("sku", "SERVER-BLADE-X1").First(ctx)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("Found: %s (Stock=%d)\n", found.Title, found.Stock)
}
```

---

## Quick Start (RawGo MVC Integration)

When `MONGO_URI` or `mvc.Options.MongoOptions` is configured on an `mvc.App`:
- `app.MongoClient`, `app.MongoDB`, and `app.MongoMigrator` are automatically wired.
- `app.Start(ctx)` connects the client, runs registered `app.RegisterMongoMigrations(...)`, and registers the `"mongo"` health check on `/healthz`.
- Command and connection-pool telemetry are automatically bridged into `app.Metrics` (`rawgo_mongo_commands_*`, `rawgo_mongo_pool_events_total`) and `app.Events` (`mongo.command.*`, `mongo.pool.*`), with sensitive commands (`saslStart`, `saslContinue`, `authenticate`, `createUser`) automatically redacted.
- Use `mvc.MongoModel[T](app)`, `mvc.MongoRepository[T](app)`, `mvc.AutoMigrateMongo[T](ctx, app)`, `mvc.WithMongoTransaction(ctx, app, ...)`, and `mvc.WithMongoTransactionEvents(ctx, app, ...)` across HTTP controllers, CLI commands, and background queue workers.
- **Typed Changesets, Patch Semantics & Query Diagnostics (`orm_changeset.go`, `orm_diagnostics.go`)**:
  - `Changeset[T]` distinguishes omitted fields (`$set` patch), explicit `null` / `$unset`, zero values, and full document replacement, while `Query` branching clones filter slices cleanly so sibling branches never leak predicates.
  - `Explain(ctx)` / query-count budget hooks (`WithQueryBudget`) surface collection scans, index usage, and N+1 relation loads explicitly.
  - For hybrid SQL + `rawmongo` architectures, `mvc` provides `app.HybridOutbox` (`HybridOutboxManager` in `mvc/hybrid_data_outbox_mvc.go`) keeping SQL authoritative via transactional outbox persistence, idempotent `rawmongo` read-projection updates, and explicit drift `Reconcile`—never claiming unverified cross-engine ACID 2PC across independent SQL and MongoDB servers.

---

## Verification & Benchmarks

Run the complete isolated test suite (including live `mongod` integration if `mongod` is available on the host):

```sh
GOWORK=off GOPROXY=off GOSUMDB=off go test -v -race ./...
```

Run the benchmark suite:

```sh
GOWORK=off GOPROXY=off GOSUMDB=off go test -run=^$ -bench=. -benchmem ./...
```
