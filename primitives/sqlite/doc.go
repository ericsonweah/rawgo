// Package sqlite implements RawGo's 100% pure-Go (CGO_ENABLED=0), zero-third-party-dependency
// SQLite3 File Format v3 database engine and standard database/sql driver ("rawgo-sqlite").
//
// Features include B+Tree table and WITHOUT ROWID storage, WAL mode with concurrent lock-free
// snapshot readers and group-commit fsync batching, AES-256-GCM page/WAL encryption, FTS5,
// R*Tree spatial indexing, JSON/JSONB, CTEs, window functions, triggers, foreign keys,
// session changesets, and vectorized/adaptive query execution.
package sqlite
