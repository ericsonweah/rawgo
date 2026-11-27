package sqlite

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// BenchmarkWALStreamVsFullBackup compares streaming + applying an incremental 20-row physical
// RGW1 WAL frame batch against copying a full hot snapshot via BackupTo on a 2,000-row database.
func BenchmarkWALStreamVsFullBackup(b *testing.B) {
	ctx := context.Background()
	const baseRows = 2000
	const deltaRows = 20

	dir := b.TempDir()
	primaryPath := filepath.Join(dir, "primary_bench.db")
	replicaPath := filepath.Join(dir, "replica_bench.db")

	primary, err := OpenEngine(primaryPath)
	if err != nil {
		b.Fatalf("OpenEngine(primary): %v", err)
	}
	defer primary.Close()

	if _, err := primary.Exec(ctx, `
		PRAGMA journal_mode = WAL;
		CREATE TABLE items (
			id INTEGER PRIMARY KEY,
			sku TEXT NOT NULL,
			qty INTEGER NOT NULL,
			payload TEXT NOT NULL
		);
		BEGIN;
	`); err != nil {
		b.Fatalf("DDL: %v", err)
	}
	pad := strings.Repeat("inventory-record-payload-", 8)
	for i := 1; i <= baseRows; i++ {
		if _, err := primary.Exec(ctx, `INSERT INTO items VALUES (?, ?, ?, ?)`,
			i, fmt.Sprintf("SKU-%05d", i), i*10, pad); err != nil {
			b.Fatalf("seed %d: %v", i, err)
		}
	}
	if _, err := primary.Exec(ctx, `COMMIT;`); err != nil {
		b.Fatalf("commit seed: %v", err)
	}

	snapPos, err := primary.SnapshotWithPosition(ctx, replicaPath)
	if err != nil {
		b.Fatalf("SnapshotWithPosition: %v", err)
	}
	replica, err := OpenEngine(replicaPath)
	if err != nil {
		b.Fatalf("OpenEngine(replica): %v", err)
	}
	defer replica.Close()
	_, _ = replica.Exec(ctx, `PRAGMA journal_mode = WAL;`)

	b.Run("IncrementalWALStream_20RowDelta_2000RowDB", func(b *testing.B) {
		lastSeq := snapPos.CommitSeq
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			baseID := ((i * deltaRows) % (baseRows - deltaRows)) + 1
			_, _ = primary.Exec(ctx, `BEGIN;`)
			for j := 0; j < deltaRows; j++ {
				id := baseID + j
				_, _ = primary.Exec(ctx, `UPDATE items SET qty = ? WHERE id = ?`, i*100+j, id)
			}
			_, _ = primary.Exec(ctx, `COMMIT;`)
			b.StartTimer()

			rawBatch, newPos, err := primary.ExportWALFramesSince(lastSeq)
			if err != nil {
				b.Fatalf("ExportWALFramesSince: %v", err)
			}
			if _, err := replica.ApplyWALStreamBatch(ctx, rawBatch); err != nil {
				b.Fatalf("ApplyWALStreamBatch: %v", err)
			}
			lastSeq = newPos.CommitSeq
		}
	})

	b.Run("FullBackupTo_2000RowDB", func(b *testing.B) {
		backupDir := b.TempDir()
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			dst := filepath.Join(backupDir, fmt.Sprintf("full_backup_%d.db", i%4))
			if err := primary.BackupTo(ctx, dst); err != nil {
				b.Fatalf("BackupTo: %v", err)
			}
		}
	})
}

// BenchmarkRTreeKNNVsBruteForce compares priority-queue best-first QueryRTreeKNN (k=10)
// against a full SQL table scan sorting by Euclidean rtree_distance across 5,000 2D boxes.
func BenchmarkRTreeKNNVsBruteForce(b *testing.B) {
	ctx := context.Background()
	const numBoxes = 5000

	eng, err := OpenEngine(":memory:")
	if err != nil {
		b.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	if _, err := eng.Exec(ctx, `
		CREATE VIRTUAL TABLE places_5k USING rtree(id, minX, maxX, minY, maxY, +name, +category);
		BEGIN;
	`); err != nil {
		b.Fatalf("DDL: %v", err)
	}
	for i := 1; i <= numBoxes; i++ {
		cx := float64((i % 50) * 40)
		cy := float64(((i / 50) % 50) * 40)
		ox := float64((i*29)%100) * 0.15
		oy := float64((i*47)%100) * 0.15
		if _, err := eng.Exec(ctx, `INSERT INTO places_5k VALUES (?, ?, ?, ?, ?, ?, ?)`,
			i, cx+ox, cx+ox+1.5, cy+oy, cy+oy+1.5, fmt.Sprintf("Place-%d", i), "retail"); err != nil {
			b.Fatalf("seed %d: %v", i, err)
		}
	}
	if _, err := eng.Exec(ctx, `COMMIT;`); err != nil {
		b.Fatalf("COMMIT: %v", err)
	}

	b.Run("QueryRTreeKNN_k10_5000Boxes", func(b *testing.B) {
		pt := []float64{612.5, 845.2}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			hits, err := eng.QueryRTreeKNN(ctx, "places_5k", pt, 10)
			if err != nil || len(hits) != 10 {
				b.Fatalf("QueryRTreeKNN: (%d, %v)", len(hits), err)
			}
		}
	})

	b.Run("SQLTVF_rtree_knn_k10_5000Boxes", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			res, err := eng.Query(ctx, `SELECT rowid, distance, name FROM rtree_knn('places_5k', 612.5, 845.2, 10)`)
			if err != nil || len(res.Rows) != 10 {
				b.Fatalf("rtree_knn TVF: (%v, %v)", res, err)
			}
		}
	})

	b.Run("BruteForceSQLScanSort_k10_5000Boxes", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			res, err := eng.Query(ctx, `
				SELECT id, rtree_distance(minX, maxX, minY, maxY, 612.5, 845.2) AS d, name
				FROM places_5k
				ORDER BY d ASC, id ASC
				LIMIT 10
			`)
			if err != nil || len(res.Rows) != 10 {
				b.Fatalf("brute force SQL sort: (%v, %v)", res, err)
			}
		}
	})
}

// BenchmarkGroupingSetsCubeVsUnionAll compares single-scan GROUP BY CUBE(region, channel, quarter)
// (8 grouping sets over 4,000 rows) against an equivalent 8-branch UNION ALL GROUP BY query.
func BenchmarkGroupingSetsCubeVsUnionAll(b *testing.B) {
	ctx := context.Background()
	const numRows = 4000

	eng, err := OpenEngine(":memory:")
	if err != nil {
		b.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	if _, err := eng.Exec(ctx, `
		CREATE TABLE fact_sales (
			id INTEGER PRIMARY KEY,
			region TEXT NOT NULL,
			channel TEXT NOT NULL,
			quarter TEXT NOT NULL,
			revenue INTEGER NOT NULL
		);
		BEGIN;
	`); err != nil {
		b.Fatalf("DDL: %v", err)
	}

	regions := []string{"NA", "EMEA", "APAC", "LATAM"}
	channels := []string{"web", "mobile", "retail"}
	quarters := []string{"Q1", "Q2", "Q3", "Q4"}
	for i := 1; i <= numRows; i++ {
		if _, err := eng.Exec(ctx, `INSERT INTO fact_sales VALUES (?, ?, ?, ?, ?)`,
			i,
			regions[i%len(regions)],
			channels[(i/4)%len(channels)],
			quarters[(i/12)%len(quarters)],
			(i%97)*10+25,
		); err != nil {
			b.Fatalf("seed %d: %v", i, err)
		}
	}
	if _, err := eng.Exec(ctx, `COMMIT;`); err != nil {
		b.Fatalf("COMMIT: %v", err)
	}

	cubeSQL := `
		SELECT
			region,
			channel,
			quarter,
			GROUPING(region, channel, quarter) AS gmask,
			COUNT(*),
			SUM(revenue)
		FROM fact_sales
		GROUP BY CUBE(region, channel, quarter)
	`

	unionAllSQL := `
		SELECT region, channel, quarter, 0 AS gmask, COUNT(*), SUM(revenue) FROM fact_sales GROUP BY region, channel, quarter
		UNION ALL
		SELECT region, channel, NULL,    1 AS gmask, COUNT(*), SUM(revenue) FROM fact_sales GROUP BY region, channel
		UNION ALL
		SELECT region, NULL,    quarter, 2 AS gmask, COUNT(*), SUM(revenue) FROM fact_sales GROUP BY region, quarter
		UNION ALL
		SELECT region, NULL,    NULL,    3 AS gmask, COUNT(*), SUM(revenue) FROM fact_sales GROUP BY region
		UNION ALL
		SELECT NULL,   channel, quarter, 4 AS gmask, COUNT(*), SUM(revenue) FROM fact_sales GROUP BY channel, quarter
		UNION ALL
		SELECT NULL,   channel, NULL,    5 AS gmask, COUNT(*), SUM(revenue) FROM fact_sales GROUP BY channel
		UNION ALL
		SELECT NULL,   NULL,    quarter, 6 AS gmask, COUNT(*), SUM(revenue) FROM fact_sales GROUP BY quarter
		UNION ALL
		SELECT NULL,   NULL,    NULL,    7 AS gmask, COUNT(*), SUM(revenue) FROM fact_sales
	`

	b.Run("SingleScan_CUBE_8Sets_4000Rows", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			res, err := eng.Query(ctx, cubeSQL)
			if err != nil || len(res.Rows) != 100 {
				b.Fatalf("CUBE: (len=%d, err=%v)", len(res.Rows), err)
			}
		}
	})

	b.Run("EightScan_UnionAll_8Sets_4000Rows", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			res, err := eng.Query(ctx, unionAllSQL)
			if err != nil || len(res.Rows) != 100 {
				b.Fatalf("UNION ALL: (len=%d, err=%v)", len(res.Rows), err)
			}
		}
	})
}
