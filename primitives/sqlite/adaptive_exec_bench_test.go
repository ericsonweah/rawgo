package sqlite

import (
	"context"
	"fmt"
	"testing"
)

func buildAQEBenchBatches(numBuild, numProbe int, skewed bool) ([]*VectorizedBatch, []*VectorizedBatch) {
	bBatch := NewVectorizedBatch(numBuild, []string{"cid", "bonus"}, []VectorColumnKind{VectorColInt64, VectorColInt64})
	bBatch.RowCount = numBuild
	for i := 0; i < numBuild; i++ {
		bBatch.Columns[0].SetValid(i)
		bBatch.Columns[0].Int64s[i] = int64(i + 1)
		bBatch.Columns[1].SetValid(i)
		bBatch.Columns[1].Int64s[i] = int64((i + 1) * 10)
	}

	var probeBatches []*VectorizedBatch
	const morsel = 1024
	for off := 0; off < numProbe; off += morsel {
		cnt := morsel
		if off+cnt > numProbe {
			cnt = numProbe - off
		}
		pb := NewVectorizedBatch(cnt, []string{"cid", "spend"}, []VectorColumnKind{VectorColInt64, VectorColInt64})
		pb.RowCount = cnt
		for r := 0; r < cnt; r++ {
			g := off + r
			pb.Columns[0].SetValid(r)
			if skewed && (g&3) != 0 {
				pb.Columns[0].Int64s[r] = 1 // 75% hot heavy-hitter key!
			} else {
				pb.Columns[0].Int64s[r] = int64(1 + (g % max(1, numBuild)))
			}
			pb.Columns[1].SetValid(r)
			pb.Columns[1].Int64s[r] = int64(50 + (g & 31))
		}
		probeBatches = append(probeBatches, pb)
	}
	return []*VectorizedBatch{bBatch}, probeBatches
}

func BenchmarkV0160AQEBroadcastSwitch_64KProbe(b *testing.B) {
	ctx := context.Background()
	buildBatches, probeBatches := buildAQEBenchBatches(64, 65536, false)
	cfg := AdaptiveJoinConfig{
		PlannedStrategy:       AdaptiveStrategySortMerge,
		BroadcastRowThreshold: 512,
		Workers:               8,
		BuildBatches:          buildBatches,
		BuildKeyColIdx:        0,
		BuildPayloadCols:      []int{1},
		ProbeBatches:          probeBatches,
		ProbeKeyColIdx:        0,
		ProbePayloadCols:      []int{1},
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, st, err := ExecuteAdaptiveJoinPlan(ctx, nil, cfg)
		if err != nil || !st.ConvertedToBroadcast {
			b.Fatalf("err=%v st=%+v", err, st)
		}
	}
}

func BenchmarkV0160AQESkewSplitJoin_64KSkewedProbe(b *testing.B) {
	ctx := context.Background()
	buildBatches, probeBatches := buildAQEBenchBatches(2048, 65536, true)
	cfg := AdaptiveJoinConfig{
		PlannedStrategy:        AdaptiveStrategySortMerge,
		BroadcastRowThreshold:  256,
		SkewSplitFactor:        8,
		SkewRatioThreshold:     4.0,
		SkewMinHeavyHitterRows: 128,
		NumPartitions:          16,
		Workers:                8,
		BuildBatches:           buildBatches,
		BuildKeyColIdx:         0,
		BuildPayloadCols:       []int{1},
		ProbeBatches:           probeBatches,
		ProbeKeyColIdx:         0,
		ProbePayloadCols:       []int{1},
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, st, err := ExecuteAdaptiveJoinPlan(ctx, nil, cfg)
		if err != nil || !st.SkewDetected {
			b.Fatalf("err=%v st=%+v", err, st)
		}
	}
}

func BenchmarkV0160IVMApplyDeltaJoinGroupAgg_10KBaseRows(b *testing.B) {
	ctx := context.Background()
	eng, err := OpenEngine(":memory:")
	if err != nil {
		b.Fatal(err)
	}
	defer eng.Close()

	if _, err := eng.Exec(ctx, `
		CREATE TABLE bench_merchants (mid INTEGER PRIMARY KEY, region TEXT NOT NULL) STRICT;
		CREATE TABLE bench_orders (oid INTEGER PRIMARY KEY, mid INT NOT NULL, amt INT NOT NULL) STRICT;
		BEGIN;
	`); err != nil {
		b.Fatal(err)
	}
	regions := []string{"AMER", "EMEA", "APAC", "LATAM"}
	for m := 1; m <= 100; m++ {
		if _, err := eng.Exec(ctx, "INSERT INTO bench_merchants VALUES (?, ?)", m, regions[m%4]); err != nil {
			b.Fatal(err)
		}
	}
	for o := 1; o <= 10000; o++ {
		if _, err := eng.Exec(ctx, "INSERT INTO bench_orders VALUES (?, ?, ?)", o, 1+(o%100), 100+(o%900)); err != nil {
			b.Fatal(err)
		}
	}
	if _, err := eng.Exec(ctx, "COMMIT"); err != nil {
		b.Fatal(err)
	}

	if _, err := CreateIncrementalView(ctx, eng, "mv_bench_ivm", `
		SELECT m.region, COUNT(*) AS cnt, SUM(o.amt) AS total, MIN(o.amt) AS mn, MAX(o.amt) AS mx
		FROM bench_merchants m
		INNER JOIN bench_orders o ON m.mid = o.mid
		GROUP BY m.region
	`); err != nil {
		b.Fatal(err)
	}

	deltaAdd := []IVMDeltaRow{{Table: "bench_orders", Values: []Value{IntValue(999999), IntValue(1), IntValue(5000)}, Weight: 1}}
	deltaSub := []IVMDeltaRow{{Table: "bench_orders", Values: []Value{IntValue(999999), IntValue(1), IntValue(5000)}, Weight: -1}}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if i&1 == 0 {
			if _, err := ApplyIVMDelta(ctx, eng, "mv_bench_ivm", deltaAdd); err != nil {
				b.Fatal(err)
			}
		} else {
			if _, err := ApplyIVMDelta(ctx, eng, "mv_bench_ivm", deltaSub); err != nil {
				b.Fatal(err)
			}
		}
	}
}

func BenchmarkV0160SQLPivot_4KRows(b *testing.B) {
	ctx := context.Background()
	eng, err := OpenEngine(":memory:")
	if err != nil {
		b.Fatal(err)
	}
	defer eng.Close()

	if _, err := eng.Exec(ctx, `
		CREATE TABLE bench_sales (dept TEXT NOT NULL, qtr TEXT NOT NULL, rev INT NOT NULL) STRICT;
		BEGIN;
	`); err != nil {
		b.Fatal(err)
	}
	qtrs := []string{"Q1", "Q2", "Q3", "Q4"}
	for i := 0; i < 4000; i++ {
		dept := fmt.Sprintf("DEPT_%02d", i%32)
		if _, err := eng.Exec(ctx, "INSERT INTO bench_sales VALUES (?, ?, ?)", dept, qtrs[i&3], 100+(i%250)); err != nil {
			b.Fatal(err)
		}
	}
	if _, err := eng.Exec(ctx, "COMMIT"); err != nil {
		b.Fatal(err)
	}

	const q = `SELECT dept, Q1, Q2, Q3, Q4 FROM bench_sales PIVOT (SUM(rev) FOR qtr IN ('Q1', 'Q2', 'Q3', 'Q4'))`
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		qr, err := eng.Query(ctx, q)
		if err != nil || len(qr.Rows) != 32 {
			b.Fatalf("err=%v rows=%d", err, len(qr.Rows))
		}
	}
}

func BenchmarkV0160SQLUnpivot_1KWideRows(b *testing.B) {
	ctx := context.Background()
	eng, err := OpenEngine(":memory:")
	if err != nil {
		b.Fatal(err)
	}
	defer eng.Close()

	if _, err := eng.Exec(ctx, `
		CREATE TABLE bench_wide (host TEXT NOT NULL, q1 INT, q2 INT, q3 INT, q4 INT) STRICT;
		BEGIN;
	`); err != nil {
		b.Fatal(err)
	}
	for i := 0; i < 1000; i++ {
		host := fmt.Sprintf("HOST_%04d", i)
		if _, err := eng.Exec(ctx, "INSERT INTO bench_wide VALUES (?, ?, ?, ?, ?)", host, i+1, i+2, i+3, i+4); err != nil {
			b.Fatal(err)
		}
	}
	if _, err := eng.Exec(ctx, "COMMIT"); err != nil {
		b.Fatal(err)
	}

	const q = `SELECT host, qtr, val FROM bench_wide UNPIVOT (val FOR qtr IN (q1, q2, q3, q4))`
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		qr, err := eng.Query(ctx, q)
		if err != nil || len(qr.Rows) != 4000 {
			b.Fatalf("err=%v rows=%d", err, len(qr.Rows))
		}
	}
}
