package sqlite

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// BenchmarkChangesetVsSQLReplay compares applying a 500-row binary patchset/changeset
// directly at the B-Tree layer versus lexing, parsing, and executing 500 SQL statements.
func BenchmarkChangesetVsSQLReplay(b *testing.B) {
	ctx := context.Background()
	const numRows = 500

	// Build baseline snapshot + pre-encoded 500-row changeset, patchset, and equivalent 500 SQL statements.
	src, err := OpenEngine(":memory:")
	if err != nil {
		b.Fatalf("OpenEngine: %v", err)
	}
	defer src.Close()

	if _, err := src.Exec(ctx, `
		CREATE TABLE bench_items (
			id INTEGER PRIMARY KEY,
			sku TEXT NOT NULL,
			qty INTEGER NOT NULL,
			note TEXT NOT NULL
		);
	`); err != nil {
		b.Fatalf("create: %v", err)
	}
	if _, err := src.Exec(ctx, `BEGIN;`); err != nil {
		b.Fatalf("begin: %v", err)
	}
	for i := 1; i <= numRows; i++ {
		if _, err := src.Exec(ctx, `INSERT INTO bench_items VALUES (?, ?, ?, ?)`,
			i, fmt.Sprintf("SKU-%04d", i), i*10, "baseline-inventory-record-note"); err != nil {
			b.Fatalf("seed %d: %v", i, err)
		}
	}
	if _, err := src.Exec(ctx, `COMMIT;`); err != nil {
		b.Fatalf("commit: %v", err)
	}

	sess, err := src.StartSession("bench_items")
	if err != nil {
		b.Fatalf("StartSession: %v", err)
	}
	var sqlBuilder strings.Builder
	sqlBuilder.WriteString("BEGIN;\n")
	if _, err := src.Exec(ctx, `BEGIN;`); err != nil {
		b.Fatalf("begin mut: %v", err)
	}
	for i := 1; i <= numRows; i++ {
		newQty := i*10 + 7
		if _, err := src.Exec(ctx, `UPDATE bench_items SET qty = ? WHERE id = ?`, newQty, i); err != nil {
			b.Fatalf("update %d: %v", i, err)
		}
		fmt.Fprintf(&sqlBuilder, "UPDATE bench_items SET qty = %d WHERE id = %d;\n", newQty, i)
	}
	if _, err := src.Exec(ctx, `COMMIT;`); err != nil {
		b.Fatalf("commit mut: %v", err)
	}
	sqlBuilder.WriteString("COMMIT;\n")
	replaySQL := sqlBuilder.String()

	csBytes, err := sess.Changeset()
	if err != nil {
		b.Fatalf("Changeset: %v", err)
	}
	psBytes, err := sess.Patchset()
	if err != nil {
		b.Fatalf("Patchset: %v", err)
	}
	invCS, err := InvertChangeset(csBytes)
	if err != nil {
		b.Fatalf("InvertChangeset: %v", err)
	}
	_ = sess.Close()

	newSeededTarget := func(tb testing.TB) *Engine {
		eng, err := OpenEngine(":memory:")
		if err != nil {
			tb.Fatalf("OpenEngine target: %v", err)
		}
		_, _ = eng.Exec(ctx, `CREATE TABLE bench_items (id INTEGER PRIMARY KEY, sku TEXT NOT NULL, qty INTEGER NOT NULL, note TEXT NOT NULL); BEGIN;`)
		for i := 1; i <= numRows; i++ {
			_, _ = eng.Exec(ctx, `INSERT INTO bench_items VALUES (?, ?, ?, ?)`,
				i, fmt.Sprintf("SKU-%04d", i), i*10, "baseline-inventory-record-note")
		}
		_, _ = eng.Exec(ctx, `COMMIT;`)
		return eng
	}

	b.Run("ApplyPatchset_500Rows", func(b *testing.B) {
		target := newSeededTarget(b)
		defer target.Close()
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := target.ApplyChangeset(ctx, psBytes, nil); err != nil {
				b.Fatalf("ApplyChangeset(ps): %v", err)
			}
			b.StopTimer()
			_, _ = target.ApplyChangeset(ctx, invCS, nil)
			b.StartTimer()
		}
	})

	b.Run("ApplyChangeset_500Rows", func(b *testing.B) {
		target := newSeededTarget(b)
		defer target.Close()
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := target.ApplyChangeset(ctx, csBytes, nil); err != nil {
				b.Fatalf("ApplyChangeset(cs): %v", err)
			}
			b.StopTimer()
			_, _ = target.ApplyChangeset(ctx, invCS, nil)
			b.StartTimer()
		}
	})

	b.Run("SQLReplay_500Stmts", func(b *testing.B) {
		target := newSeededTarget(b)
		defer target.Close()
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := target.Exec(ctx, replaySQL); err != nil {
				b.Fatalf("Exec SQL replay: %v", err)
			}
			b.StopTimer()
			_, _ = target.ApplyChangeset(ctx, invCS, nil)
			b.StartTimer()
		}
	})
}

// BenchmarkEncryptedVsPlaintextPager compares authenticated AES-256-GCM + HKDF-SHA-256
// page encryption/decryption against plaintext page reads and writes.
func BenchmarkEncryptedVsPlaintextPager(b *testing.B) {
	ctx := context.Background()
	key := make([]byte, CipherKeySize)
	for i := range key {
		key[i] = byte(0x42 + i)
	}

	setup := func(tb testing.TB, encrypted bool) *Engine {
		path := filepath.Join(tb.TempDir(), fmt.Sprintf("pager_bench_%v.db", encrypted))
		var (
			eng *Engine
			err error
		)
		if encrypted {
			eng, err = OpenEncrypted(path, key)
		} else {
			eng, err = OpenEngine(path)
		}
		if err != nil {
			tb.Fatalf("open: %v", err)
		}
		_, err = eng.Exec(ctx, `
			PRAGMA journal_mode = WAL;
			CREATE TABLE pages_bench (id INTEGER PRIMARY KEY, payload TEXT NOT NULL);
			BEGIN;
		`)
		if err != nil {
			tb.Fatalf("init: %v", err)
		}
		blobText := strings.Repeat("P", 512)
		for i := 1; i <= 64; i++ {
			if _, err := eng.Exec(ctx, `INSERT INTO pages_bench VALUES (?, ?)`, i, blobText); err != nil {
				tb.Fatalf("seed: %v", err)
			}
		}
		_, _ = eng.Exec(ctx, `COMMIT;`)
		return eng
	}

	b.Run("Plaintext_WALReadWrite", func(b *testing.B) {
		eng := setup(b, false)
		defer eng.Close()
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			id := (i % 64) + 1
			if _, err := eng.Exec(ctx, `UPDATE pages_bench SET payload = payload WHERE id = ?`, id); err != nil {
				b.Fatalf("update: %v", err)
			}
			if _, err := eng.Query(ctx, `SELECT payload FROM pages_bench WHERE id = ?`, id); err != nil {
				b.Fatalf("select: %v", err)
			}
		}
	})

	b.Run("AES256GCM_WALReadWrite", func(b *testing.B) {
		eng := setup(b, true)
		defer eng.Close()
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			id := (i % 64) + 1
			if _, err := eng.Exec(ctx, `UPDATE pages_bench SET payload = payload WHERE id = ?`, id); err != nil {
				b.Fatalf("update: %v", err)
			}
			if _, err := eng.Query(ctx, `SELECT payload FROM pages_bench WHERE id = ?`, id); err != nil {
				b.Fatalf("select: %v", err)
			}
		}
	})
}

// BenchmarkUpdateFromVsCorrelatedSubquery compares a single-pass UPDATE ... FROM join
// against a correlated SET balance = balance + (SELECT ...) + WHERE EXISTS (...) across 1,000 rows.
func BenchmarkUpdateFromVsCorrelatedSubquery(b *testing.B) {
	ctx := context.Background()
	const nRows = 1000

	setup := func(tb testing.TB) *Engine {
		eng, err := OpenEngine(":memory:")
		if err != nil {
			tb.Fatalf("OpenEngine: %v", err)
		}
		_, err = eng.Exec(ctx, `
			CREATE TABLE target_accts (id INTEGER PRIMARY KEY, balance INTEGER NOT NULL);
			CREATE TABLE staging_deltas (acct_id INTEGER PRIMARY KEY, delta INTEGER NOT NULL);
			BEGIN;
		`)
		if err != nil {
			tb.Fatalf("ddl: %v", err)
		}
		for i := 1; i <= nRows; i++ {
			_, _ = eng.Exec(ctx, `INSERT INTO target_accts VALUES (?, ?)`, i, 1000)
			_, _ = eng.Exec(ctx, `INSERT INTO staging_deltas VALUES (?, ?)`, i, 5)
		}
		_, _ = eng.Exec(ctx, `COMMIT;`)
		return eng
	}

	b.Run("UpdateFrom_Join_1000Rows", func(b *testing.B) {
		eng := setup(b)
		defer eng.Close()
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := eng.Exec(ctx, `
				UPDATE target_accts AS t
				SET balance = t.balance + s.delta
				FROM staging_deltas AS s
				WHERE t.id = s.acct_id;
			`); err != nil {
				b.Fatalf("UPDATE ... FROM: %v", err)
			}
		}
	})

	b.Run("CorrelatedSubquery_1000Rows", func(b *testing.B) {
		eng := setup(b)
		defer eng.Close()
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := eng.Exec(ctx, `
				UPDATE target_accts
				SET balance = balance + (SELECT s.delta FROM staging_deltas s WHERE s.acct_id = target_accts.id)
				WHERE EXISTS (SELECT 1 FROM staging_deltas s WHERE s.acct_id = target_accts.id);
			`); err != nil {
				b.Fatalf("Correlated UPDATE: %v", err)
			}
		}
	})
}
