package sqlite

import (
	"context"
	"fmt"
	"testing"
)

func BenchmarkV0170ZoneMapInt64RangePruning_256KRows(b *testing.B) {
	const N = 262144
	rowIDs := make([]int64, N)
	vals := make([]int64, N)
	for i := 0; i < N; i++ {
		rowIDs[i] = int64(i + 1)
		vals[i] = int64(1_700_000_000) + int64(i)*5 + int64((i*7)%11)
	}
	col, err := BuildInt64ZoneMapColumn(rowIDs, vals, nil, ZoneMapConfig{
		BlockSize:  128,
		ColumnName: "ts",
	})
	if err != nil {
		b.Fatal(err)
	}
	lo := int64(1_700_000_000) + int64(120000)*5
	hi := int64(1_700_000_000) + int64(120512)*5
	pred := ZoneMapRangeInt64(lo, hi)

	b.Run("ZoneMapFOR_BlockPruned", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			ids, st := col.FilterRowIDs(pred)
			if len(ids) == 0 || st.SkipRatio() < 0.95 {
				b.Fatalf("unexpected result: len=%d skip=%.4f", len(ids), st.SkipRatio())
			}
		}
	})

	b.Run("BruteForce_FullScan", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			var ids []int64
			for j := 0; j < N; j++ {
				if vals[j] >= lo && vals[j] <= hi {
					ids = append(ids, rowIDs[j])
				}
			}
			if len(ids) == 0 {
				b.Fatal("expected matches")
			}
		}
	})
}

func BenchmarkV0170ZoneMapStringDictEqPruning_256KRows(b *testing.B) {
	const N = 262144
	rowIDs := make([]int64, N)
	strs := make([]string, N)
	for i := 0; i < N; i++ {
		rowIDs[i] = int64(i + 1)
		strs[i] = fmt.Sprintf("tenant-seg-%04d", i/256)
	}
	col, err := BuildStringDictZoneMapColumn(rowIDs, strs, nil, ZoneMapConfig{
		BlockSize:  128,
		ColumnName: "tenant_seg",
	})
	if err != nil {
		b.Fatal(err)
	}
	target := "tenant-seg-0512"
	pred := ZoneMapEqString(target)

	b.Run("ZoneMapDict_BlockPruned", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			ids, st := col.FilterRowIDs(pred)
			if len(ids) != 256 || st.SkipRatio() < 0.99 {
				b.Fatalf("unexpected len=%d skip=%.4f", len(ids), st.SkipRatio())
			}
		}
	})

	b.Run("BruteForce_StringScan", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			var ids []int64
			for j := 0; j < N; j++ {
				if strs[j] == target {
					ids = append(ids, rowIDs[j])
				}
			}
			if len(ids) != 256 {
				b.Fatal("expected 256")
			}
		}
	})
}

func BenchmarkV0170SQLQualifyAndLateral(b *testing.B) {
	ctx := context.Background()
	eng, err := OpenEngine(":memory:")
	if err != nil {
		b.Fatal(err)
	}
	defer eng.Close()

	if _, err := eng.Exec(ctx, `
		CREATE TABLE b_depts (id INTEGER PRIMARY KEY, name TEXT NOT NULL) STRICT;
		CREATE TABLE b_payroll (id INTEGER PRIMARY KEY, dept_id INT NOT NULL, emp TEXT NOT NULL, salary INT NOT NULL) STRICT;
		CREATE INDEX idx_b_payroll_dept_sal ON b_payroll(dept_id, salary DESC);
		BEGIN;
	`); err != nil {
		b.Fatal(err)
	}
	for d := 1; d <= 50; d++ {
		if _, err := eng.Exec(ctx, "INSERT INTO b_depts VALUES (?, ?)", d, fmt.Sprintf("D%02d", d)); err != nil {
			b.Fatal(err)
		}
	}
	for r := 1; r <= 2000; r++ {
		if _, err := eng.Exec(ctx, "INSERT INTO b_payroll VALUES (?, ?, ?, ?)", r, 1+(r%50), fmt.Sprintf("E%04d", r), 80000+(r*37)%180000); err != nil {
			b.Fatal(err)
		}
	}
	if _, err := eng.Exec(ctx, "COMMIT"); err != nil {
		b.Fatal(err)
	}

	b.Run("Qualify_Top2PerDept_2KRows", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			qr, err := eng.Query(ctx, `
				SELECT dept_id, emp, salary
				FROM b_payroll
				QUALIFY ROW_NUMBER() OVER (PARTITION BY dept_id ORDER BY salary DESC, id ASC) <= 2
			`)
			if err != nil || len(qr.Rows) != 100 {
				b.Fatalf("err=%v rows=%d", err, len(qr.Rows))
			}
		}
	})

	b.Run("LeftJoinLateral_IndexedTop2_50Depts", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			qr, err := eng.Query(ctx, `
				SELECT d.name, top2.emp, top2.salary
				FROM b_depts d
				LEFT JOIN LATERAL (
					SELECT p.emp, p.salary
					FROM b_payroll p
					WHERE p.dept_id = d.id
					ORDER BY p.salary DESC, p.id ASC
					LIMIT 2
				) AS top2 ON 1 = 1
			`)
			if err != nil || len(qr.Rows) != 100 {
				b.Fatalf("err=%v rows=%d", err, len(qr.Rows))
			}
		}
	})
}
