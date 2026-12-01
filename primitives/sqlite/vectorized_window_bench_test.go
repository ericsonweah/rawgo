package sqlite

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
)

func seedV0130VectorBenchEngine(b *testing.B, factRows, dimRows int) *Engine {
	b.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(b.TempDir(), "v0130_bench.db")
	eng, err := OpenEngine(dbPath)
	if err != nil {
		b.Fatalf("OpenEngine: %v", err)
	}
	if _, err := eng.Exec(ctx, `
		CREATE TABLE bench_dims (
			dim_id INTEGER,
			tier   TEXT NOT NULL
		);
		CREATE TABLE bench_facts (
			id         INTEGER PRIMARY KEY,
			dim_id     INTEGER NOT NULL,
			region     TEXT NOT NULL,
			cents      INTEGER NOT NULL,
			score      REAL NOT NULL,
			created_at INTEGER NOT NULL
		);
		CREATE INDEX idx_bench_facts_keyset ON bench_facts(created_at, id);
	`); err != nil {
		b.Fatalf("create schema: %v", err)
	}

	if _, err := eng.Exec(ctx, `BEGIN`); err != nil {
		b.Fatalf("BEGIN: %v", err)
	}
	tiers := []string{"free", "starter", "pro", "enterprise"}
	for d := 1; d <= dimRows; d++ {
		if _, err := eng.Exec(ctx, `INSERT INTO bench_dims (dim_id, tier) VALUES (?, ?)`, d, tiers[d%len(tiers)]); err != nil {
			b.Fatalf("insert dim: %v", err)
		}
	}
	regions := []string{"us-east", "us-west", "eu-central", "ap-south", "ap-northeast", "sa-east", "ca-central", "eu-west"}
	for i := 1; i <= factRows; i++ {
		dimID := (i % dimRows) + 1
		reg := regions[i%len(regions)]
		cents := int64((i*31)%10000 + 100)
		score := float64(i%250) * 0.5
		createdAt := int64(1700000000 + i/5)
		if _, err := eng.Exec(ctx,
			`INSERT INTO bench_facts (id, dim_id, region, cents, score, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			i, dimID, reg, cents, score, createdAt,
		); err != nil {
			b.Fatalf("insert fact: %v", err)
		}
	}
	if _, err := eng.Exec(ctx, `COMMIT`); err != nil {
		b.Fatalf("COMMIT: %v", err)
	}
	return eng
}

func BenchmarkRowAtATimeGroupBy_12000Rows(b *testing.B) {
	ctx := context.Background()
	eng := seedV0130VectorBenchEngine(b, 12000, 1000)
	defer eng.Close()
	eng.SetVectorizedExecutionEnabled(false)

	q := `SELECT region, COUNT(*), SUM(cents), MIN(cents), MAX(cents), AVG(score) FROM bench_facts GROUP BY region`
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := eng.Query(ctx, q)
		if err != nil || len(res.Rows) != 8 {
			b.Fatalf("row GroupBy failed: rows=%v err=%v", res, err)
		}
	}
}

func BenchmarkVectorizedGroupBySQL_12000Rows(b *testing.B) {
	ctx := context.Background()
	eng := seedV0130VectorBenchEngine(b, 12000, 1000)
	defer eng.Close()
	eng.SetVectorizedExecutionEnabled(true)

	q := `SELECT region, COUNT(*), SUM(cents), MIN(cents), MAX(cents), AVG(score) FROM bench_facts GROUP BY region`
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := eng.Query(ctx, q)
		if err != nil || len(res.Rows) != 8 {
			b.Fatalf("vectorized SQL GroupBy failed: rows=%v err=%v", res, err)
		}
	}
}

func BenchmarkVectorizedGroupByAPI_12000Rows(b *testing.B) {
	ctx := context.Background()
	eng := seedV0130VectorBenchEngine(b, 12000, 1000)
	defer eng.Close()

	batches, err := eng.ScanTableVectorized(ctx, "bench_facts", []string{"region", "cents", "score"}, DefaultVectorBatchSize)
	if err != nil {
		b.Fatalf("ScanTableVectorized: %v", err)
	}
	specs := []VectorAggSpec{
		{Op: VectorAggCountStar, Alias: "cnt"},
		{Op: VectorAggSum, ColIdx: 1, Alias: "sum_c"},
		{Op: VectorAggMin, ColIdx: 1, Alias: "min_c"},
		{Op: VectorAggMax, ColIdx: 1, Alias: "max_c"},
		{Op: VectorAggAvg, ColIdx: 2, Alias: "avg_s"},
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, err := ExecuteVectorizedGroupBy(batches, []int{0}, specs)
		if err != nil || out.RowCount != 8 {
			b.Fatalf("ExecuteVectorizedGroupBy failed: rows=%d err=%v", out.RowCount, err)
		}
	}
}

func BenchmarkRowAtATimeJoin_12000Rows(b *testing.B) {
	ctx := context.Background()
	eng := seedV0130VectorBenchEngine(b, 12000, 1000)
	defer eng.Close()
	eng.SetVectorizedExecutionEnabled(false)

	q := `SELECT d.tier, COUNT(*), SUM(f.cents), AVG(f.score) FROM bench_facts f JOIN bench_dims d ON f.dim_id = d.dim_id GROUP BY d.tier`
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := eng.Query(ctx, q)
		if err != nil || len(res.Rows) != 4 {
			b.Fatalf("row Join+GroupBy failed: rows=%v err=%v", res, err)
		}
	}
}

func BenchmarkVectorizedHashJoinSQL_12000Rows(b *testing.B) {
	ctx := context.Background()
	eng := seedV0130VectorBenchEngine(b, 12000, 1000)
	defer eng.Close()
	eng.SetVectorizedExecutionEnabled(true)

	q := `SELECT d.tier, COUNT(*), SUM(f.cents), AVG(f.score) FROM bench_facts f JOIN bench_dims d ON f.dim_id = d.dim_id GROUP BY d.tier`
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := eng.Query(ctx, q)
		if err != nil || len(res.Rows) != 4 {
			b.Fatalf("vectorized SQL HashJoin+GroupBy failed: rows=%v err=%v", res, err)
		}
	}
}

func BenchmarkVectorizedHashJoinAPI_12000Rows(b *testing.B) {
	ctx := context.Background()
	eng := seedV0130VectorBenchEngine(b, 12000, 1000)
	defer eng.Close()

	dimBatches, err := eng.ScanTableVectorized(ctx, "bench_dims", []string{"dim_id", "tier"}, DefaultVectorBatchSize)
	if err != nil {
		b.Fatalf("ScanTableVectorized dims: %v", err)
	}
	factBatches, err := eng.ScanTableVectorized(ctx, "bench_facts", []string{"dim_id", "cents", "score"}, DefaultVectorBatchSize)
	if err != nil {
		b.Fatalf("ScanTableVectorized facts: %v", err)
	}
	specs := []VectorAggSpec{
		{Op: VectorAggCountStar, Alias: "cnt"},
		{Op: VectorAggSum, ColIdx: 1, Alias: "sum_c"},
		{Op: VectorAggAvg, ColIdx: 2, Alias: "avg_s"},
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		joined, err := ExecuteVectorizedHashJoin(dimBatches, 0, factBatches, 0, []int{1}, []int{1, 2}, DefaultVectorBatchSize)
		if err != nil {
			b.Fatalf("ExecuteVectorizedHashJoin: %v", err)
		}
		out, err := ExecuteVectorizedGroupBy(joined, []int{0}, specs)
		if err != nil || out.RowCount != 4 {
			b.Fatalf("ExecuteVectorizedGroupBy after join: %v", fmt.Sprint(out.RowCount, err))
		}
	}
}

func BenchmarkFullScanRowValueKeyset_12000Rows(b *testing.B) {
	ctx := context.Background()
	eng := seedV0130VectorBenchEngine(b, 12000, 100)
	defer eng.Close()

	q := `SELECT id, created_at, cents FROM bench_facts NOT INDEXED WHERE (created_at, id) > (?, ?) ORDER BY created_at ASC, id ASC LIMIT 25`
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := eng.Query(ctx, q, 1700001200, 6002)
		if err != nil || len(res.Rows) != 25 {
			b.Fatalf("full scan row-value keyset failed: %v", err)
		}
	}
}

func BenchmarkCompositeIndexRowValueKeyset_12000Rows(b *testing.B) {
	ctx := context.Background()
	eng := seedV0130VectorBenchEngine(b, 12000, 100)
	defer eng.Close()

	q := `SELECT id, created_at, cents FROM bench_facts WHERE (created_at, id) > (?, ?) ORDER BY created_at ASC, id ASC LIMIT 25`
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := eng.Query(ctx, q, 1700001200, 6002)
		if err != nil || len(res.Rows) != 25 {
			b.Fatalf("composite index row-value keyset failed: %v", err)
		}
	}
}
