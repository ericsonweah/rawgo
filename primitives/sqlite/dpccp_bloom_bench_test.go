package sqlite

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
)

func BenchmarkV0140PlanJoinOrderDP_10RelationsSnowflake(b *testing.B) {
	rels := []JoinRelationStats{
		{Name: "fact_orders", RowCount: 2_000_000},
		{Name: "dim_line", RowCount: 500_000, HasPrimaryKey: true},
		{Name: "dim_customer", RowCount: 250_000, HasPrimaryKey: true},
		{Name: "dim_nation", RowCount: 25, HasPrimaryKey: true},
		{Name: "dim_region", RowCount: 5, FilterSelectivity: 0.2, HasPrimaryKey: true},
		{Name: "dim_part", RowCount: 100_000, HasPrimaryKey: true},
		{Name: "dim_supplier", RowCount: 10_000, HasPrimaryKey: true},
		{Name: "dim_carrier", RowCount: 50, HasPrimaryKey: true},
		{Name: "dim_warehouse", RowCount: 200, HasPrimaryKey: true},
		{Name: "dim_campaign", RowCount: 400, FilterSelectivity: 0.005, HasPrimaryKey: true},
	}
	edges := []JoinEdgeSpec{
		{LeftRel: 0, RightRel: 1, LeftIndexed: true, RightIndexed: true, LeftAvgEqRows: 4, RightAvgEqRows: 1},
		{LeftRel: 0, RightRel: 2, LeftIndexed: true, RightIndexed: true, LeftAvgEqRows: 8, RightAvgEqRows: 1},
		{LeftRel: 2, RightRel: 3, LeftIndexed: true, RightIndexed: true, LeftAvgEqRows: 10000, RightAvgEqRows: 1},
		{LeftRel: 3, RightRel: 4, LeftIndexed: true, RightIndexed: true, LeftAvgEqRows: 5, RightAvgEqRows: 1},
		{LeftRel: 1, RightRel: 5, LeftIndexed: true, RightIndexed: true, LeftAvgEqRows: 5, RightAvgEqRows: 1},
		{LeftRel: 1, RightRel: 6, LeftIndexed: true, RightIndexed: true, LeftAvgEqRows: 50, RightAvgEqRows: 1},
		{LeftRel: 0, RightRel: 7, LeftIndexed: true, RightIndexed: true, LeftAvgEqRows: 40000, RightAvgEqRows: 1},
		{LeftRel: 6, RightRel: 8, LeftIndexed: true, RightIndexed: true, LeftAvgEqRows: 50, RightAvgEqRows: 1},
		{LeftRel: 0, RightRel: 9, LeftIndexed: true, RightIndexed: true, LeftAvgEqRows: 5000, RightAvgEqRows: 1},
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		plan, err := PlanJoinOrderDP(rels, edges)
		if err != nil || len(plan.LeafOrder) != 10 {
			b.Fatalf("PlanJoinOrderDP failed: %v", err)
		}
	}
}

func seedV0140SelectiveBloomBenchBatches() (build []*VectorizedBatch, probe []*VectorizedBatch) {
	// 16,384 build keys -> 32,768 hash slots (~1.3 MB, exceeding 256 KB L2 cache),
	// whereas the Split-Block RuntimeBloomFilter is only 32 KB (512 x 64-byte cache lines)!
	for b := 0; b < 16; b++ {
		bb := NewVectorizedBatch(1024, []string{"key", "mult"}, []VectorColumnKind{VectorColInt64, VectorColInt64})
		for i := 0; i < 1024; i++ {
			id := b*1024 + i
			bb.Columns[0].Int64s[i] = int64((id + 1) * 1000)
			bb.Columns[0].SetValid(i)
			bb.Columns[1].Int64s[i] = int64(id + 1)
			bb.Columns[1].SetValid(i)
		}
		bb.RowCount = 1024
		build = append(build, bb)
	}

	for p := 0; p < 64; p++ {
		pb := NewVectorizedBatch(1024, []string{"pkey", "cents"}, []VectorColumnKind{VectorColInt64, VectorColInt64})
		for r := 0; r < 1024; r++ {
			idx := p*1024 + r
			if idx%100 == 0 {
				pb.Columns[0].Int64s[r] = int64(((idx / 100) % 16384 + 1) * 1000)
			} else {
				pb.Columns[0].Int64s[r] = int64(idx*2 + 7)
			}
			pb.Columns[0].SetValid(r)
			pb.Columns[1].Int64s[r] = int64(r + 1)
			pb.Columns[1].SetValid(r)
		}
		pb.RowCount = 1024
		probe = append(probe, pb)
	}
	return build, probe
}

func BenchmarkV0140VectorizedHashJoinNoBloom_16Kx64K(b *testing.B) {
	build, probe := seedV0140SelectiveBloomBenchBatches()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, err := ExecuteVectorizedHashJoin(build, 0, probe, 0, []int{1}, []int{1}, 1024)
		if err != nil || len(out) == 0 {
			b.Fatalf("ExecuteVectorizedHashJoin: %v", err)
		}
	}
}

func BenchmarkV0140VectorizedBloomHashJoin_16Kx64K(b *testing.B) {
	build, probe := seedV0140SelectiveBloomBenchBatches()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, st, err := ExecuteVectorizedBloomHashJoin(build, 0, probe, 0, []int{1}, []int{1}, 1024)
		if err != nil || len(out) == 0 || st.BloomFilteredRows == 0 {
			b.Fatalf("ExecuteVectorizedBloomHashJoin: %v", err)
		}
	}
}

func seedV0140AsofBenchEngine(b *testing.B) (*Engine, []*VectorizedBatch, []*VectorizedBatch) {
	b.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(b.TempDir(), "v0140_asof_bench.db")
	eng, err := OpenEngine(dbPath)
	if err != nil {
		b.Fatalf("OpenEngine: %v", err)
	}
	if _, err := eng.Exec(ctx, `
		CREATE TABLE quotes (id INTEGER PRIMARY KEY, sym INTEGER NOT NULL, ts INTEGER NOT NULL, bid REAL NOT NULL);
		CREATE TABLE trades (id INTEGER PRIMARY KEY, sym INTEGER NOT NULL, ts INTEGER NOT NULL, qty INTEGER NOT NULL);
	`); err != nil {
		b.Fatalf("schema: %v", err)
	}
	if _, err := eng.Exec(ctx, `BEGIN`); err != nil {
		b.Fatalf("BEGIN: %v", err)
	}
	for i := 1; i <= 4000; i++ {
		sym := (i % 32) + 1
		ts := int64(1_700_000_000_000 + i*10)
		if _, err := eng.Exec(ctx, `INSERT INTO quotes VALUES (?, ?, ?, ?)`, i, sym, ts, float64(100+sym)+float64(i%50)*0.01); err != nil {
			b.Fatalf("insert quote: %v", err)
		}
	}
	for i := 1; i <= 4000; i++ {
		sym := (i % 32) + 1
		ts := int64(1_700_000_000_005 + i*10)
		if _, err := eng.Exec(ctx, `INSERT INTO trades VALUES (?, ?, ?, ?)`, i, sym, ts, (i%10+1)*10); err != nil {
			b.Fatalf("insert trade: %v", err)
		}
	}
	if _, err := eng.Exec(ctx, `COMMIT`); err != nil {
		b.Fatalf("COMMIT: %v", err)
	}
	lBatches, err := eng.ScanTableVectorized(ctx, "trades", []string{"id", "sym", "ts", "qty"}, 1024)
	if err != nil {
		b.Fatalf("scan trades: %v", err)
	}
	rBatches, err := eng.ScanTableVectorized(ctx, "quotes", []string{"id", "sym", "ts", "bid"}, 1024)
	if err != nil {
		b.Fatalf("scan quotes: %v", err)
	}
	_ = fmt.Sprint
	return eng, lBatches, rBatches
}

func BenchmarkV0140SQLAsofJoin_4Kx4KTicksQuotes(b *testing.B) {
	ctx := context.Background()
	eng, _, _ := seedV0140AsofBenchEngine(b)
	defer eng.Close()

	q := `SELECT t.id, q.bid FROM trades t ASOF JOIN quotes q ON t.sym = q.sym AND t.ts >= q.ts`
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := eng.Query(ctx, q)
		if err != nil || len(res.Rows) == 0 {
			b.Fatalf("SQL ASOF JOIN: %v", err)
		}
	}
}

func BenchmarkV0140VectorizedAsofJoin_4Kx4KTicksQuotes(b *testing.B) {
	eng, lBatches, rBatches := seedV0140AsofBenchEngine(b)
	defer eng.Close()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, err := ExecuteVectorizedAsofJoin(lBatches, rBatches, 1, 2, 1, 2, false)
		if err != nil || out.RowCount == 0 {
			b.Fatalf("ExecuteVectorizedAsofJoin: %v", err)
		}
	}
}
