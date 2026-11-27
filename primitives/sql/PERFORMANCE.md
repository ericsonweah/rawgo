# Performance & Resource Bounds — `rawgo-sql`

## 1. Benchmark Environment

All live-server benchmarks in [`bench_realdb_test.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/sql/bench_realdb_test.go) were executed on local loopback TCP (`127.0.0.1`, `tls=disable`, warm connection pool `MaxOpenConns=16`, `MaxIdleConns=16`, `StatementCacheCapacity=64`, `-benchtime=300ms`):

- **Host OS / Arch**: `darwin/amd64` (macOS)
- **CPU**: `Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz` (12 logical threads)
- **Go Toolchain**: `go1.27.3` (`CGO_ENABLED=0`)
- **Database Servers**:
  - Oracle MySQL `8.4.13` (`/usr/local/opt/mysql@8.4/bin/mysqld`, disposable `/tmp/rgsql-my84-*` datadir)
  - MariaDB `12.3.3-MariaDB` (`/usr/local/opt/mariadb/bin/mariadbd`, disposable `/tmp/rgsql-ma12-*` datadir)
- **Reproducible Command**:
  ```bash
  cd primitives/sql
  GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -run=^$ -bench="Benchmark(MySQL84|MariaDB12)Layers" -benchmem -benchtime=300ms .
  ```

## 2. Measured Layer-by-Layer Results

### Oracle MySQL 8.4.13 (`BenchmarkMySQL84Layers`)

| Benchmark Layer | Latency (`ns/op`) | Bytes (`B/op`) | Allocs (`allocs/op`) | What Is Measured |
| :--- | ---: | ---: | ---: | :--- |
| `DirectStdlibSQL_PreparedSingleRow-12` | `544,784` | `2,024` | `79` | Baseline `database/sql` `*sql.Stmt.QueryRowContext` + manual field `Scan` over `rawgo-mysql` |
| `RawSQL_SelectOne_CachedStmtAndMapper-12` | `607,473` | `2,632` | `88` | `rawsql.SelectOne[benchItem]` using reference-counted `boundedStmtCache` + cached struct reflection plan + exact `Decimal` scan |
| `RawSQL_BuilderAndMapper_SingleRow-12` | `642,721` | `3,976` | `114` | `rawsql.Select(...).WhereEq(...).Build` + `rawsql.One[benchItem]` |
| `DirectStdlibSQL_Prepared50Rows-12` | `1,332,169` | `18,488` | `859` | Baseline `database/sql` 50-row `Rows.Next` + manual `Scan` |
| `RawSQL_BuilderAndMapper_50Rows-12` | `1,446,444` | `32,752` | `1,050` | `Select` builder + `rawsql.All[benchItem]` 50-row slice mapping + exact `Decimal` parsing |
| `RawSQL_Concurrent8_CachedSelectOne-12` | `69,539` | `2,781` | `91` | 8-way parallel `b.SetParallelism` `SelectOne` throughput across pooled `rawgo-mysql` connections |

### MariaDB 12.3.3 (`BenchmarkMariaDB12Layers`)

| Benchmark Layer | Latency (`ns/op`) | Bytes (`B/op`) | Allocs (`allocs/op`) | What Is Measured |
| :--- | ---: | ---: | ---: | :--- |
| `DirectStdlibSQL_PreparedSingleRow-12` | `394,468` | `2,024` | `79` | Baseline `database/sql` `*sql.Stmt.QueryRowContext` + manual field `Scan` over `rawgo-mysql` |
| `RawSQL_SelectOne_CachedStmtAndMapper-12` | `412,144` | `2,632` | `88` | `rawsql.SelectOne[benchItem]` using `boundedStmtCache` + struct mapper |
| `RawSQL_BuilderAndMapper_SingleRow-12` | `476,640` | `3,976` | `114` | `Select` builder compilation + `rawsql.One[benchItem]` |
| `DirectStdlibSQL_Prepared50Rows-12` | `937,867` | `18,488` | `859` | Baseline `database/sql` 50-row `Rows.Next` + manual `Scan` |
| `RawSQL_BuilderAndMapper_50Rows-12` | `1,161,971` | `32,752` | `1,050` | `Select` builder + `rawsql.All[benchItem]` 50-row slice mapping |
| `RawSQL_Concurrent8_CachedSelectOne-12` | `52,729` | `2,779` | `91` | 8-way parallel `SelectOne` throughput across pooled connections |

### Relational ORM Benchmarks (`BenchmarkORMMySQL84` & `BenchmarkORMMariaDB12` in [`orm_realdb_test.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/sql/orm_realdb_test.go))

Reproducible command (`unix` domain socket, warm pool, `-benchtime=200ms`):
```bash
cd primitives/sql
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 GOTOOLCHAIN=local go test -run=^$ -bench="BenchmarkORMMySQL84|BenchmarkORMMariaDB12" -benchmem -benchtime=200ms .
```

| Server | Benchmark Case | Latency (`ns/op`) | Bytes (`B/op`) | Allocs (`allocs/op`) | Comparison & Analysis |
| :--- | :--- | ---: | ---: | ---: | :--- |
| **Oracle MySQL 8.4.13** | `SingleRow_HandwrittenStdlibSQL-12` | `178,214` | `2,392` | `85` | Handwritten `database/sql` prepared `QueryRowContext` + manual 5-column `Scan` |
| **Oracle MySQL 8.4.13** | `SingleRow_ORM_DynamicModelQuery-12` | `189,723` | `13,176` | `184` | Dynamic `Model[liveOrder](rDB).ForTenant(1).Select(...).WhereEq("id", id)` + `FirstInto` |
| **Oracle MySQL 8.4.13** | `SingleRow_ORM_CompiledSelectPlan-12` | `182,698` | `3,338` | `93` | **Beyond-baseline optimization**: cuts allocations by **91 allocs/op (`-49.5%`)** and bytes by **`-74.7%`**, within **8 allocs/op (`+2.5%` latency)** of handwritten `database/sql` |
| **Oracle MySQL 8.4.13** | `Page20_ORM_DynamicModelQuery-12` | `370,943` | `22,848` | `540` | Dynamic 20-row `ModelQuery` + `SelectInto` DTO slice projection |
| **Oracle MySQL 8.4.13** | `Page20_ORM_CompiledSelectPlan-12` | `313,768` | `13,424` | `437` | **15.4% faster**, **41.2% fewer bytes**, **103 fewer allocs/op** than dynamic `ModelQuery` |
| **Oracle MySQL 8.4.13** | `Page20WithRelations_ORM_BatchPreload_4Queries-12` | `2,088,727` | `191,576` | `2,666` | 20 orders + `Customer` (`belongs_to`) + 40 `Items` (`has_many`) + 40 `Tags` (`many_to_many`) in **4 constant SQL queries** (vs. 61 queries under N+1 lazy loading) |
| **MariaDB 12.3.3** | `SingleRow_HandwrittenStdlibSQL-12` | `177,538` | `2,392` | `85` | Handwritten `database/sql` prepared `QueryRowContext` + manual 5-column `Scan` |
| **MariaDB 12.3.3** | `SingleRow_ORM_DynamicModelQuery-12` | `253,780` | `13,176` | `184` | Dynamic `ModelQuery` + `FirstInto` |
| **MariaDB 12.3.3** | `SingleRow_ORM_CompiledSelectPlan-12` | `353,743` | `3,338` | `93` | Pre-compiled `CompiledSelectPlan` (`3,338 B/op`, `93 allocs/op`) |
| **MariaDB 12.3.3** | `Page20_ORM_DynamicModelQuery-12` | `463,333` | `22,848` | `540` | Dynamic 20-row `ModelQuery` + `SelectInto` |
| **MariaDB 12.3.3** | `Page20_ORM_CompiledSelectPlan-12` | `465,916` | `13,426` | `437` | Pre-compiled 20-row `CompiledSelectPlan` (`-41.2%` bytes, `-103` allocs/op) |
| **MariaDB 12.3.3** | `Page20WithRelations_ORM_BatchPreload_4Queries-12` | `2,286,740` | `191,880` | `2,666` | 20 orders + 3 relationships in **4 constant SQL queries** |

## 3. Cost Breakdown Analysis

1. **Database & Kernel Socket Round-Trip Dominates (~85–90% of single-row latency)**:
   - Direct `database/sql` over loopback TCP takes `~394 µs` (MariaDB) to `~545 µs` (MySQL 8.4).
2. **Cached Statement + Struct Mapper Overhead (`+608 B/op`, `+9 allocs/op`)**:
   - Comparing `DirectStdlibSQL_PreparedSingleRow` (`2,024 B`, `79 allocs`) against `RawSQL_SelectOne_CachedStmtAndMapper` (`2,632 B`, `88 allocs`), `rawgo-sql`'s reference-counted LRU statement lease, column-to-field plan lookup, and `Decimal` conversion add only `608 B` and `9` small heap allocations (`~4.5%` wall-time delta on MariaDB 12.3).
3. **Composable Query Builder Compilation (`+1,344 B/op`, `+26 allocs/op`)**:
   - Building an immutable `SelectQuery` with identifier validation/quoting and lexical placeholder scanning adds `1,344 B` per query over raw static SQL strings. Hot loops that execute identical query shapes millions of times can either execute static SQL with `SelectOne`/`SelectAll` (hitting `boundedStmtCache` directly) or reuse an immutable `SelectQuery` template.

## 4. Explicit Resource & Memory Bounds

| Resource | Default Bound | Hard Ceiling / Policy |
| :--- | :--- | :--- |
| `Config.MaxOpenConns` | `25` (`DefaultMaxOpenConns`) | Prevents unbounded server connection storms unless `DisableDefaultPoolBounds: true` |
| `Config.MaxIdleConns` | `5` (`DefaultMaxIdleConns`) | Capped at `MaxOpenConns` |
| `Config.ConnMaxLifetime` / `ConnMaxIdleTime` | `30m` / `5m` | Prevents stale firewall/NAT half-open TCP sockets |
| `Config.AcquireTimeout` | `5s` (`DefaultAcquireTimeout`) | Fails fast with `KindPoolTimeout` instead of stalling callers indefinitely |
| `Config.StatementCacheCapacity` | `0` (opt-in; `128` in MVC) | `MaxStatementCacheCapacity = 1024`; reference-counted LRU closes evicted `*sql.Stmt` handles only after active `*Rows` close |
| `MaxStructMetaCacheEntries` | `1024` | Bounded LRU cache for struct reflection plans; manual `PurgeMapperCache()` supported |
| `Config.MaxBatchRows` | `500` (`DefaultMaxBatchRows`) | Chunks `ExecBatch` multi-row inserts so parameter counts never exceed MySQL's `65,535` placeholder ceiling |
| Driver Wire Frame Allocation | `16 MiB` (`mysql`), `64 MiB` (`postgres`) | Rejects oversized untrusted frame lengths with `KindProtocol` before `make([]byte, n)` |
