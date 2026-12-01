package sqlite

import (
	"context"
	"fmt"
	"testing"
)

func BenchmarkV0150MergeInto_500RowsUpsertAndDelete(b *testing.B) {
	eng, err := OpenEngine(":memory:")
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	ctx := context.Background()
	if _, err := eng.Exec(ctx, `
		CREATE TABLE positions (
			sym TEXT PRIMARY KEY,
			qty INTEGER NOT NULL,
			mark REAL NOT NULL
		);
		CREATE TABLE fills (
			sym TEXT NOT NULL,
			delta_qty INTEGER NOT NULL,
			mark REAL NOT NULL,
			liquidate INTEGER NOT NULL
		);
	`); err != nil {
		b.Fatalf("setup: %v", err)
	}

	if _, err := eng.Exec(ctx, `BEGIN IMMEDIATE`); err != nil {
		b.Fatalf("begin: %v", err)
	}
	for i := 0; i < 1000; i++ {
		if _, err := eng.Exec(ctx, `INSERT INTO positions(sym, qty, mark) VALUES (?, ?, ?)`,
			fmt.Sprintf("SYM-%04d", i), 1000+i, 50.25); err != nil {
			b.Fatalf("seed pos: %v", err)
		}
	}
	for i := 0; i < 500; i++ {
		// Update existing 400 symbols + insert 100 new symbols (no destructive delete so benchmark is repeatable).
		sym := fmt.Sprintf("SYM-%04d", i*2)
		if i >= 400 {
			sym = fmt.Sprintf("NEW-%04d", i)
		}
		if _, err := eng.Exec(ctx, `INSERT INTO fills(sym, delta_qty, mark, liquidate) VALUES (?, 10, 51.75, 0)`, sym); err != nil {
			b.Fatalf("seed fill: %v", err)
		}
	}
	if _, err := eng.Exec(ctx, `COMMIT`); err != nil {
		b.Fatalf("commit: %v", err)
	}

	mergeSQL := `
		MERGE INTO positions AS p
		USING fills AS f
		ON p.sym = f.sym
		WHEN MATCHED THEN UPDATE SET qty = p.qty + f.delta_qty, mark = f.mark
		WHEN NOT MATCHED THEN INSERT (sym, qty, mark) VALUES (f.sym, f.delta_qty, f.mark)
	`

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		qr, err := eng.Exec(ctx, mergeSQL)
		if err != nil {
			b.Fatalf("MERGE failed: %v", err)
		}
		if qr.RowsAffected == 0 {
			b.Fatal("expected non-zero RowsAffected")
		}
	}
}

func makeBenchmarkMorsels(totalRows, morselSize int) []*VectorizedBatch {
	var batches []*VectorizedBatch
	names := []string{"tenant", "amount", "fee"}
	kinds := []VectorColumnKind{VectorColString, VectorColInt64, VectorColFloat64}
	tenants := []string{"T00", "T01", "T02", "T03", "T04", "T05", "T06", "T07", "T08", "T09", "T10", "T11", "T12", "T13", "T14", "T15"}

	for off := 0; off < totalRows; off += morselSize {
		n := morselSize
		if off+n > totalRows {
			n = totalRows - off
		}
		vb := NewVectorizedBatch(n, names, kinds)
		vb.RowCount = n
		for r := 0; r < n; r++ {
			rowID := off + r
			vb.Columns[0].Strings[r] = tenants[rowID&15]
			vb.Columns[0].SetValid(r)
			vb.Columns[1].Int64s[r] = int64((rowID * 31) & 4095)
			vb.Columns[1].SetValid(r)
			vb.Columns[2].Float64s[r] = float64(rowID&255) * 0.125
			vb.Columns[2].SetValid(r)
		}
		batches = append(batches, vb)
	}
	return batches
}

func BenchmarkV0150MorselParallelBatchesAgg_1Worker_64KRows(b *testing.B) {
	morsels := makeBenchmarkMorsels(65536, 1024)
	aggs := []MorselAggSpec{
		{Op: "COUNT", Column: "*"},
		{Op: "SUM", Column: "amount"},
		{Op: "MIN", Column: "amount"},
		{Op: "MAX", Column: "amount"},
		{Op: "SUM", Column: "fee"},
	}
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := ExecuteMorselParallelBatchesAgg(ctx, morsels, []string{"tenant"}, aggs, 1)
		if err != nil || res.GroupCount != 16 {
			b.Fatalf("unexpected result: err=%v groups=%v", err, res)
		}
	}
}

func BenchmarkV0150MorselParallelBatchesAgg_8Workers_64KRows(b *testing.B) {
	morsels := makeBenchmarkMorsels(65536, 1024)
	aggs := []MorselAggSpec{
		{Op: "COUNT", Column: "*"},
		{Op: "SUM", Column: "amount"},
		{Op: "MIN", Column: "amount"},
		{Op: "MAX", Column: "amount"},
		{Op: "SUM", Column: "fee"},
	}
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := ExecuteMorselParallelBatchesAgg(ctx, morsels, []string{"tenant"}, aggs, 8)
		if err != nil || res.GroupCount != 16 {
			b.Fatalf("unexpected result: err=%v groups=%v", err, res)
		}
	}
}

func BenchmarkV0150GraphPathMatch_Settlement4Hops(b *testing.B) {
	eng, err := OpenEngine(":memory:")
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	ctx := context.Background()
	if _, err := eng.Exec(ctx, `
		CREATE TABLE obligations (
			id INTEGER PRIMARY KEY,
			src_account TEXT NOT NULL,
			dst_account TEXT NOT NULL,
			amount_minor INTEGER NOT NULL,
			fee_bps INTEGER NOT NULL
		);
	`); err != nil {
		b.Fatalf("create: %v", err)
	}
	// Build a 24-bank settlement mesh (~72 directed edges).
	id := 1
	for u := 0; u < 24; u++ {
		for step := 1; step <= 3; step++ {
			v := (u + step*3) % 24
			if _, err := eng.Exec(ctx,
				`INSERT INTO obligations(id, src_account, dst_account, amount_minor, fee_bps) VALUES (?, ?, ?, ?, ?)`,
				id, fmt.Sprintf("BK-%02d", u), fmt.Sprintf("BK-%02d", v), int64(250000+(id%7)*100000), int64(5+(id%15)),
			); err != nil {
				b.Fatalf("seed edge: %v", err)
			}
			id++
		}
	}

	spec := GraphEdgeSpec{
		EdgeTable:    "obligations",
		EdgeIDColumn: "id",
		SrcColumn:    "src_account",
		DstColumn:    "dst_account",
		AmountColumn: "amount_minor",
		FeeBpsColumn: "fee_bps",
	}
	q := GraphPathQuery{
		SrcVertex: "BK-00",
		DstVertex: "BK-18",
		MinHops:   1,
		MaxHops:   4,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rep, err := ExecuteGraphPathMatch(ctx, eng, spec, q)
		if err != nil || len(rep.Matches) == 0 {
			b.Fatalf("ExecuteGraphPathMatch failed: err=%v matches=%v", err, rep)
		}
	}
}
