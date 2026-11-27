package analytics

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestVectorizedColumnarStorageZoneMapPruningAndCompaction(t *testing.T) {
	eng := NewEngine()

	// Insert 2,500 rows across 3 segments (SegmentSize = 1024).
	rows := make([]map[string]any, 0, 2500)
	baseTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	regions := []string{"us-east", "us-west", "eu-central", "ap-south"}
	for i := 0; i < 2500; i++ {
		var discount any
		if i%10 != 0 {
			discount = float64(i % 5)
		}
		rows = append(rows, map[string]any{
			"id":         fmt.Sprintf("ord-%04d", i),
			"tenant_id":  regions[i%2],
			"region":     regions[i%len(regions)],
			"amount":     float64(i + 1), // Segment 0: 1..1024, Segment 1: 1025..2048, Segment 2: 2049..2500
			"quantity":   int64((i % 10) + 1),
			"discount":   discount,
			"is_vip":     i%3 == 0,
			"created_at": baseTime.Add(time.Duration(i) * time.Minute),
		})
	}
	inserted, err := eng.InsertBatch("orders", rows)
	if err != nil {
		t.Fatalf("InsertBatch failed: %v", err)
	}
	if inserted != 2500 {
		t.Fatalf("expected 2500 inserted rows, got %d", inserted)
	}

	// Verify dictionary encoding compressed the 4 distinct regions into <= 5 dictionary entries (including empty string at code 0).
	tbl, ok := eng.Table("orders")
	if !ok {
		t.Fatalf("expected orders table to exist")
	}
	stats := tbl.Stats()
	if stats.Columns["region"] != string(TypeString) {
		t.Fatalf("expected region column to be TypeString, got %s", stats.Columns["region"])
	}
	if stats.DictSizes["region"] > 5 {
		t.Fatalf("expected dictionary size <= 5 for 4 distinct regions, got %d", stats.DictSizes["region"])
	}
	if stats.Segments != 3 {
		t.Fatalf("expected 3 segments for 2500 rows, got %d", stats.Segments)
	}

	// Query with predicate amount > 2100 -> segments 0 (max 1024) and 1 (max 2048) MUST be pruned via ZoneMap!
	res, err := eng.Query(QueryRequest{
		Table: "orders",
		Where: []Filter{
			{Column: "amount", Operator: ">", Value: 2100.0},
		},
		Aggregates: []AggSpec{
			{Function: AggCount, Alias: "cnt"},
			{Function: AggMin, Column: "amount", Alias: "min_amt"},
			{Function: AggMax, Column: "amount", Alias: "max_amt"},
		},
	})
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if res.PrunedSegments < 2 {
		t.Fatalf("expected at least 2 segments pruned by zone maps, got %d (scannedRows=%d)", res.PrunedSegments, res.ScannedRows)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("expected 1 aggregate row, got %d", len(res.Rows))
	}
	if got := res.Rows[0]["cnt"]; got != int64(400) {
		t.Fatalf("expected count=400 for amount > 2100..2500, got %v", got)
	}
	if got := res.Rows[0]["min_amt"]; got != 2101.0 {
		t.Fatalf("expected min_amt=2101, got %v", got)
	}
	if got := res.Rows[0]["max_amt"]; got != 2500.0 {
		t.Fatalf("expected max_amt=2500, got %v", got)
	}

	// Upsert an existing row and delete 1 row, then verify MVCC deletion bitmaps and Compact().
	if err := eng.Upsert("orders", map[string]any{
		"id":         "ord-2499",
		"tenant_id":  "us-east",
		"region":     "ap-south",
		"amount":     9999.0,
		"quantity":   int64(50),
		"is_vip":     true,
		"created_at": baseTime.Add(2499 * time.Minute),
	}); err != nil {
		t.Fatalf("Upsert failed: %v", err)
	}
	if err := eng.Delete("orders", "ord-2498"); err != nil {
		t.Fatalf("Delete(ord-2498) failed: %v", err)
	}

	statsBefore := tbl.Stats()
	if statsBefore.ActiveRows != 2499 || statsBefore.DeletedRows != 2 {
		t.Fatalf("expected ActiveRows=2499 and DeletedRows=2 before compaction, got active=%d deleted=%d", statsBefore.ActiveRows, statsBefore.DeletedRows)
	}

	reclaimed := tbl.Compact()
	if reclaimed != 2 {
		t.Fatalf("expected Compact() to reclaim 2 tombstone slots, got %d", reclaimed)
	}
	statsAfter := tbl.Stats()
	if statsAfter.ActiveRows != 2499 || statsAfter.DeletedRows != 0 || statsAfter.TotalRows != 2499 {
		t.Fatalf("expected clean table after compaction, got %+v", statsAfter)
	}
}

func TestVectorizedGroupByRollupQuantilesAndHaving(t *testing.T) {
	eng := NewEngine()
	rows := []map[string]any{
		{"id": "1", "region": "us", "tier": "pro", "user_id": "u1", "latency_ms": 10.0, "revenue": 100.0},
		{"id": "2", "region": "us", "tier": "pro", "user_id": "u2", "latency_ms": 20.0, "revenue": 200.0},
		{"id": "3", "region": "us", "tier": "free", "user_id": "u1", "latency_ms": 30.0, "revenue": 50.0},
		{"id": "4", "region": "eu", "tier": "pro", "user_id": "u3", "latency_ms": 40.0, "revenue": 300.0},
		{"id": "5", "region": "eu", "tier": "pro", "user_id": "u4", "latency_ms": 100.0, "revenue": 400.0},
	}
	if _, err := eng.InsertBatch("events", rows); err != nil {
		t.Fatalf("InsertBatch failed: %v", err)
	}

	// 1. Hierarchical GROUP BY ROLLUP(region, tier)
	rollupRes, err := eng.Query(QueryRequest{
		Table:   "events",
		GroupBy: []string{"region", "tier"},
		Rollup:  true,
		Aggregates: []AggSpec{
			{Function: AggCount, Alias: "events"},
			{Function: AggCountDistinct, Column: "user_id", Alias: "unique_users"},
			{Function: AggSum, Column: "revenue", Alias: "total_rev"},
			{Function: AggAvg, Column: "revenue", Alias: "avg_rev"},
			{Function: AggP50, Column: "latency_ms", Alias: "p50_lat"},
			{Function: AggP95, Column: "latency_ms", Alias: "p95_lat"},
		},
	})
	if err != nil {
		t.Fatalf("Rollup query failed: %v", err)
	}
	// Expect:
	// Level 0 (region, tier): (eu, pro), (us, free), (us, pro) -> 3 rows
	// Level 1 (region, ALL): (eu, ALL), (us, ALL) -> 2 rows
	// Level 2 (ALL, ALL): grand total -> 1 row
	// Total = 6 rows
	if len(rollupRes.Rows) != 6 {
		t.Fatalf("expected 6 rollup rows (3 leaf + 2 subtotal + 1 grand total), got %d: %+v", len(rollupRes.Rows), rollupRes.Rows)
	}
	grandTotal := rollupRes.Rows[len(rollupRes.Rows)-1]
	if grandTotal["_rollup_level"] != 2 {
		t.Fatalf("expected grand total _rollup_level=2, got %v", grandTotal["_rollup_level"])
	}
	if grandTotal["total_rev"] != 1050.0 {
		t.Fatalf("expected grand total revenue 1050.0, got %v", grandTotal["total_rev"])
	}
	if grandTotal["unique_users"] != int64(4) {
		t.Fatalf("expected 4 unique users in grand total, got %v", grandTotal["unique_users"])
	}
	if grandTotal["p50_lat"] != 30.0 {
		t.Fatalf("expected p50_lat=30.0, got %v", grandTotal["p50_lat"])
	}

	// 2. GroupBy with Having filter
	havingRes, err := eng.Query(QueryRequest{
		Table:   "events",
		GroupBy: []string{"region"},
		Aggregates: []AggSpec{
			{Function: AggSum, Column: "revenue", Alias: "total_rev"},
		},
		Having: []Filter{
			{Column: "total_rev", Operator: ">", Value: 500.0},
		},
	})
	if err != nil {
		t.Fatalf("Having query failed: %v", err)
	}
	if len(havingRes.Rows) != 1 || havingRes.Rows[0]["region"] != "eu" {
		t.Fatalf("expected only 'eu' region (total_rev=700) to pass HAVING > 500, got %+v", havingRes.Rows)
	}
}

func TestTimeSeriesBucketingWithGapFillingAndWindowFunctions(t *testing.T) {
	eng := NewEngine()
	t0 := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)

	// Insert rows at 10:00, 10:05, and 10:15 (skipping 10:10 to verify FillEmptyBuckets).
	rows := []map[string]any{
		{"id": "m1", "host": "web-1", "ts": t0.Add(1 * time.Minute), "cpu": 20.0},
		{"id": "m2", "host": "web-1", "ts": t0.Add(3 * time.Minute), "cpu": 40.0},
		{"id": "m3", "host": "web-1", "ts": t0.Add(6 * time.Minute), "cpu": 60.0},
		// 10:10..10:14 intentionally empty!
		{"id": "m4", "host": "web-1", "ts": t0.Add(16 * time.Minute), "cpu": 80.0},
	}
	if _, err := eng.InsertBatch("metrics", rows); err != nil {
		t.Fatalf("InsertBatch failed: %v", err)
	}

	res, err := eng.Query(QueryRequest{
		Table: "metrics",
		TimeBucket: &TimeBucketSpec{
			Column:           "ts",
			Interval:         "5m",
			Alias:            "bucket",
			FillEmptyBuckets: true,
			FillValue:        0,
		},
		GroupBy: []string{"host"},
		Aggregates: []AggSpec{
			{Function: AggAvg, Column: "cpu", Alias: "avg_cpu"},
			{Function: AggSum, Column: "cpu", Alias: "sum_cpu"},
		},
		Windows: []WindowSpec{
			{
				Function:    WinRowNumber,
				Alias:       "seq",
				PartitionBy: []string{"host"},
				OrderBy:     []OrderSpec{{Column: "bucket", Desc: false}},
			},
			{
				Function:    WinRunningSum,
				Column:      "sum_cpu",
				Alias:       "cum_cpu",
				PartitionBy: []string{"host"},
				OrderBy:     []OrderSpec{{Column: "bucket", Desc: false}},
			},
			{
				Function:    WinMovingAvg,
				Column:      "avg_cpu",
				Alias:       "ma2_cpu",
				FrameSize:   2,
				PartitionBy: []string{"host"},
				OrderBy:     []OrderSpec{{Column: "bucket", Desc: false}},
			},
			{
				Function:    WinLag,
				Column:      "avg_cpu",
				Alias:       "prev_cpu",
				Offset:      1,
				Default:     0.0,
				PartitionBy: []string{"host"},
				OrderBy:     []OrderSpec{{Column: "bucket", Desc: false}},
			},
			{
				Function:    WinDelta,
				Column:      "avg_cpu",
				Alias:       "delta_cpu",
				PartitionBy: []string{"host"},
				OrderBy:     []OrderSpec{{Column: "bucket", Desc: false}},
			},
			{
				Function:    WinPercentOfTotal,
				Column:      "sum_cpu",
				Alias:       "share_pct",
				PartitionBy: []string{"host"},
			},
		},
		OrderBy: []OrderSpec{{Column: "bucket", Desc: false}},
	})
	if err != nil {
		t.Fatalf("TimeSeries + Window query failed: %v", err)
	}

	// Buckets: 10:00 (avg=30, sum=60), 10:05 (avg=60, sum=60), 10:10 (filled: avg=0, sum=0), 10:15 (avg=80, sum=80)
	if len(res.Rows) != 4 {
		t.Fatalf("expected 4 5-minute buckets (including gap-filled 10:10), got %d: %+v", len(res.Rows), res.Rows)
	}
	if res.Rows[2]["bucket"] != "2026-05-01T10:10:00Z" || res.Rows[2]["avg_cpu"] != 0.0 {
		t.Fatalf("expected gap-filled 10:10 bucket with avg_cpu=0.0, got %+v", res.Rows[2])
	}
	// Check cumulative sum across the 4 buckets: 60 -> 120 -> 120 -> 200
	if res.Rows[3]["cum_cpu"] != 200.0 {
		t.Fatalf("expected cum_cpu=200.0 at bucket 4, got %v", res.Rows[3]["cum_cpu"])
	}
	// Check moving avg (frame=2) on bucket 2 (30 and 60 -> 45)
	if res.Rows[1]["ma2_cpu"] != 45.0 {
		t.Fatalf("expected ma2_cpu=45.0 at bucket 2, got %v", res.Rows[1]["ma2_cpu"])
	}
	// Check lag & delta on bucket 2 (60 - 30 = +30)
	if res.Rows[1]["prev_cpu"] != 30.0 || res.Rows[1]["delta_cpu"] != 30.0 {
		t.Fatalf("expected prev_cpu=30.0 and delta_cpu=30.0 at bucket 2, got %+v", res.Rows[1])
	}
	// Check pct_of_total on bucket 4 (80 / 200 = 40%)
	if math.Abs(toFloat64Value(t, res.Rows[3]["share_pct"])-40.0) > 1e-6 {
		t.Fatalf("expected share_pct=40.0 at bucket 4, got %v", res.Rows[3]["share_pct"])
	}
}

func TestRealTimeCDCMaterializationAndIncrementalRollupRetraction(t *testing.T) {
	eng := NewEngine()

	// Define an incremental materialized rollup cube BEFORE and DURING data mutations.
	if _, err := eng.DefineRollup(RollupDefinition{
		Name:    "sales_by_region_hour",
		Table:   "sales",
		GroupBy: []string{"tenant_id", "region"},
		TimeBucket: &TimeBucketSpec{
			Column:   "occurred_at",
			Interval: "hour",
			Alias:    "hour_bucket",
		},
		Aggregates: []AggSpec{
			{Function: AggCount, Alias: "order_count"},
			{Function: AggSum, Column: "amount", Alias: "gross_sales"},
			{Function: AggAvg, Column: "amount", Alias: "avg_order"},
			{Function: AggMin, Column: "amount", Alias: "min_order"},
			{Function: AggMax, Column: "amount", Alias: "max_order"},
			{Function: AggCountDistinct, Column: "customer_id", Alias: "unique_customers"},
		},
	}); err != nil {
		t.Fatalf("DefineRollup failed: %v", err)
	}

	ts := "2026-06-15T14:22:00Z"
	// 1. Apply CDC inserts
	cdcEvents := []CDCEvent{
		{
			Table:      "sales",
			Operation:  "insert",
			PrimaryKey: "s1",
			Row: map[string]any{
				"id":          "s1",
				"tenant_id":   "t-alpha",
				"region":      "us-east",
				"customer_id": "cust-1",
				"amount":      100.0,
				"occurred_at": ts,
			},
		},
		{
			Table:      "sales",
			Operation:  "insert",
			PrimaryKey: "s2",
			Row: map[string]any{
				"id":          "s2",
				"tenant_id":   "t-alpha",
				"region":      "us-east",
				"customer_id": "cust-2",
				"amount":      300.0,
				"occurred_at": ts,
			},
		},
	}
	for _, ev := range cdcEvents {
		if err := eng.ApplyCDC(ev); err != nil {
			t.Fatalf("ApplyCDC insert failed: %v", err)
		}
	}

	// Verify initial materialized rollup state
	res1, err := eng.QueryRollup("sales_by_region_hour", QueryRequest{})
	if err != nil {
		t.Fatalf("QueryRollup 1 failed: %v", err)
	}
	if !res1.FromRollup || len(res1.Rows) != 1 {
		t.Fatalf("expected 1 row from materialized rollup, got %+v", res1)
	}
	if res1.Rows[0]["gross_sales"] != 400.0 || res1.Rows[0]["max_order"] != 300.0 || res1.Rows[0]["unique_customers"] != int64(2) {
		t.Fatalf("unexpected initial rollup metrics: %+v", res1.Rows[0])
	}

	// 2. Apply CDC update on s2: change amount from 300 -> 150 and customer_id from cust-2 -> cust-1
	// This MUST retract the old 300.0 (reducing max_order from 300 -> 150) and retract cust-2 (reducing unique_customers from 2 -> 1)!
	if err := eng.ApplyCDC(CDCEvent{
		Table:      "sales",
		Operation:  "update",
		PrimaryKey: "s2",
		Row: map[string]any{
			"id":          "s2",
			"tenant_id":   "t-alpha",
			"region":      "us-east",
			"customer_id": "cust-1",
			"amount":      150.0,
			"occurred_at": ts,
		},
	}); err != nil {
		t.Fatalf("ApplyCDC update failed: %v", err)
	}

	res2, err := eng.QueryRollup("sales_by_region_hour", QueryRequest{})
	if err != nil {
		t.Fatalf("QueryRollup 2 failed: %v", err)
	}
	row2 := res2.Rows[0]
	if row2["gross_sales"] != 250.0 || row2["avg_order"] != 125.0 || row2["max_order"] != 150.0 || row2["min_order"] != 100.0 || row2["unique_customers"] != int64(1) {
		t.Fatalf("expected exact retraction after CDC update (gross=250, avg=125, max=150, min=100, unique=1), got %+v", row2)
	}

	// 3. Apply CDC delete on s1 -> only s2 (amount=150) remains
	if err := eng.ApplyCDC(CDCEvent{
		Table:      "sales",
		Operation:  "delete",
		PrimaryKey: "s1",
	}); err != nil {
		t.Fatalf("ApplyCDC delete failed: %v", err)
	}
	res3, err := eng.QueryRollup("sales_by_region_hour", QueryRequest{})
	if err != nil {
		t.Fatalf("QueryRollup 3 failed: %v", err)
	}
	row3 := res3.Rows[0]
	if row3["order_count"] != int64(1) || row3["gross_sales"] != 150.0 || row3["min_order"] != 150.0 {
		t.Fatalf("expected 1 order (150.0) remaining after CDC delete, got %+v", row3)
	}
}

func TestOnDiskSnapshotPersistenceAndTamperDetection(t *testing.T) {
	dir := t.TempDir()
	eng, err := Open(dir)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	if _, err := eng.InsertBatch("invoices", []map[string]any{
		{"id": "inv-1", "tenant_id": "t1", "total": 250.5},
		{"id": "inv-2", "tenant_id": "t1", "total": 749.5},
	}); err != nil {
		t.Fatalf("InsertBatch failed: %v", err)
	}
	if err := eng.Flush(); err != nil {
		t.Fatalf("Flush failed: %v", err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	// Reopen from disk and verify rows survived
	eng2, err := Open(dir)
	if err != nil {
		t.Fatalf("Reopen failed: %v", err)
	}
	defer eng2.Close()

	res, err := eng2.Query(QueryRequest{
		Table: "invoices",
		Aggregates: []AggSpec{
			{Function: AggSum, Column: "total", Alias: "sum_total"},
		},
	})
	if err != nil {
		t.Fatalf("Query after reopen failed: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["sum_total"] != 1000.0 {
		t.Fatalf("expected sum_total=1000.0 after reopen, got %+v", res.Rows)
	}

	// Tamper with the snapshot file on disk and verify Reload returns ErrChecksumMismatch
	snapPath := filepath.Join(dir, "columnar_engine.colsnap")
	raw, err := os.ReadFile(snapPath)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	tampered := append([]byte(nil), raw...)
	for i := 0; i < len(tampered)-4; i++ {
		if string(tampered[i:i+4]) == "250." {
			copy(tampered[i:i+4], []byte("950."))
			break
		}
	}
	if err := os.WriteFile(snapPath, tampered, 0o600); err != nil {
		t.Fatalf("WriteFile tampered failed: %v", err)
	}
	if err := eng2.Reload(); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("expected ErrChecksumMismatch on tampered snapshot, got %v", err)
	}
}

func TestDistributedScatterGatherMergeQueryResults(t *testing.T) {
	shard1 := NewEngine()
	shard2 := NewEngine()

	_, _ = shard1.InsertBatch("orders", []map[string]any{
		{"id": "1", "region": "us", "amount": 100.0},
		{"id": "2", "region": "eu", "amount": 200.0},
	})
	_, _ = shard2.InsertBatch("orders", []map[string]any{
		{"id": "3", "region": "us", "amount": 300.0},
		{"id": "4", "region": "eu", "amount": 600.0},
	})

	req := QueryRequest{
		Table:           "orders",
		GroupBy:         []string{"region"},
		IncludePartials: true,
		Aggregates: []AggSpec{
			{Function: AggCount, Alias: "cnt"},
			{Function: AggSum, Column: "amount", Alias: "total"},
			{Function: AggAvg, Column: "amount", Alias: "avg_amt"},
			{Function: AggMin, Column: "amount", Alias: "min_amt"},
			{Function: AggMax, Column: "amount", Alias: "max_amt"},
		},
		OrderBy: []OrderSpec{{Column: "total", Desc: true}},
	}
	r1, err := shard1.Query(req)
	if err != nil {
		t.Fatalf("shard1 query failed: %v", err)
	}
	r2, err := shard2.Query(req)
	if err != nil {
		t.Fatalf("shard2 query failed: %v", err)
	}

	merged := MergeQueryResults(req, []QueryResult{r1, r2})
	if len(merged.Rows) != 2 {
		t.Fatalf("expected 2 merged region rows, got %d", len(merged.Rows))
	}
	// First row should be 'eu' (total 800, avg 400, min 200, max 600)
	eu := merged.Rows[0]
	if eu["region"] != "eu" || eu["total"] != 800.0 || eu["avg_amt"] != 400.0 || eu["min_amt"] != 200.0 || eu["max_amt"] != 600.0 {
		t.Fatalf("unexpected merged eu row: %+v", eu)
	}
	// Second row should be 'us' (total 400, avg 200, min 100, max 300)
	us := merged.Rows[1]
	if us["region"] != "us" || us["total"] != 400.0 || us["avg_amt"] != 200.0 || us["min_amt"] != 100.0 || us["max_amt"] != 300.0 {
		t.Fatalf("unexpected merged us row: %+v", us)
	}
}

func toFloat64Value(t *testing.T, v any) float64 {
	t.Helper()
	f, ok := coerceToFloat64(v)
	if !ok {
		t.Fatalf("expected float64-convertible value, got %T (%v)", v, v)
	}
	return f
}

func TestCEPStreamWindowPatternAndJoinMaterializationWithLateRefinementRollupRetraction(t *testing.T) {
	eng := NewEngine()
	base := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)

	// Define an OLAP MaterializedRollup over _cep_window_rollups
	if _, err := eng.DefineRollup(RollupDefinition{
		Name:    "cep_pipeline_revenue_rollup",
		Table:   DefaultCEPWindowTable,
		GroupBy: []string{"pipeline_name", "key"},
		Aggregates: []AggSpec{
			{Function: AggSum, Column: "revenue_sum", Alias: "total_revenue"},
			{Function: AggSum, Column: "event_count", Alias: "total_events"},
		},
	}); err != nil {
		t.Fatalf("DefineRollup failed: %v", err)
	}

	// 1. Materialize initial Revision=1 window emission
	winID := "orders_tumbling_10s|acme|us-east|1000"
	if err := eng.MaterializeStreamWindow(StreamWindowRecord{
		ID:               winID,
		PipelineName:     "orders_tumbling_10s",
		WindowType:       "tumbling",
		Key:              "us-east",
		TenantID:         "acme",
		WindowStart:      base,
		WindowEnd:        base.Add(10 * time.Second),
		Watermark:        base.Add(11 * time.Second),
		EventCount:       2,
		Revision:         1,
		IsLateRefinement: false,
		Aggregates: map[string]any{
			"revenue_sum": 300.0,
		},
		EmittedAt: base.Add(11 * time.Second),
	}); err != nil {
		t.Fatalf("MaterializeStreamWindow rev 1 failed: %v", err)
	}

	// 2. Materialize out-of-order late arrival refinement (Revision=2, IsLateRefinement=true) for the SAME window ID!
	// The rollup MUST retract 300.0 and accumulate 450.0 (resulting in total_revenue=450.0, NOT 750.0)!
	if err := eng.MaterializeStreamWindow(StreamWindowRecord{
		ID:               winID,
		PipelineName:     "orders_tumbling_10s",
		WindowType:       "tumbling",
		Key:              "us-east",
		TenantID:         "acme",
		WindowStart:      base,
		WindowEnd:        base.Add(10 * time.Second),
		Watermark:        base.Add(12 * time.Second),
		EventCount:       3,
		Revision:         2,
		IsLateRefinement: true,
		Aggregates: map[string]any{
			"revenue_sum": 450.0,
		},
		EmittedAt: base.Add(12 * time.Second),
	}); err != nil {
		t.Fatalf("MaterializeStreamWindow rev 2 failed: %v", err)
	}

	ruRes, err := eng.QueryRollup("cep_pipeline_revenue_rollup", QueryRequest{})
	if err != nil || len(ruRes.Rows) != 1 {
		t.Fatalf("QueryRollup failed: rows=%+v err=%v", ruRes.Rows, err)
	}
	if ruRes.Rows[0]["total_revenue"] != 450.0 || ruRes.Rows[0]["total_events"] != 3.0 {
		t.Fatalf("expected late refinement retraction to yield total_revenue=450.0 total_events=3.0, got %+v", ruRes.Rows[0])
	}

	winRes, err := eng.QueryStreamWindows("orders_tumbling_10s", "acme", "us-east", 10)
	if err != nil || len(winRes.Rows) != 1 || winRes.Rows[0]["revision"] != int64(2) || winRes.Rows[0]["is_late_refinement"] != true {
		t.Fatalf("unexpected QueryStreamWindows result: %+v (err=%v)", winRes.Rows, err)
	}

	// 3. Materialize CEP Pattern Match & Stream Join
	if err := eng.MaterializeCEPPattern(CEPPatternRecord{
		ID:             "pat-1",
		PatternName:    "account_takeover_wire",
		Key:            "victim-1",
		TenantID:       "acme",
		EventCount:     4,
		FirstEventTime: base,
		LastEventTime:  base.Add(50 * time.Second),
		SpanMs:         50000,
		StageSummary:   "auth.login_failed->auth.login_succeeded->payment.wire_transfer",
		Attributes:     map[string]any{"amount": 8500.0},
	}); err != nil {
		t.Fatalf("MaterializeCEPPattern failed: %v", err)
	}
	patRes, err := eng.QueryCEPPatterns("account_takeover_wire", "acme", "victim-1", 10)
	if err != nil || len(patRes.Rows) != 1 || patRes.Rows[0]["amount"] != 8500.0 {
		t.Fatalf("unexpected QueryCEPPatterns result: %+v (err=%v)", patRes.Rows, err)
	}

	if err := eng.MaterializeStreamJoin(StreamJoinRecord{
		ID:            "join-1",
		JoinName:      "order_shipment_left_join",
		JoinType:      "left",
		Key:           "ord-unshipped",
		TenantID:      "acme",
		LeftEventID:   "left-2",
		UnmatchedLeft: true,
		EventTime:     base.Add(12 * time.Second),
		Projected:     map[string]any{"total": 340.0},
	}); err != nil {
		t.Fatalf("MaterializeStreamJoin failed: %v", err)
	}
	joinRes, err := eng.QueryStreamJoins("order_shipment_left_join", "acme", "ord-unshipped", 10)
	if err != nil || len(joinRes.Rows) != 1 || joinRes.Rows[0]["unmatched_left"] != true {
		t.Fatalf("unexpected QueryStreamJoins result: %+v (err=%v)", joinRes.Rows, err)
	}
}

func TestRGColBinaryColumnarFormatPredicatePushdownSchemaEvolutionAndIPCStream(t *testing.T) {
	eng := NewEngine()
	base := time.Date(2026, 11, 9, 10, 0, 0, 0, time.UTC)

	rows := make([]map[string]any, 0, 120)
	for i := 0; i < 120; i++ {
		region := "us-east"
		if i >= 60 {
			region = "eu-central"
		}
		var discount any
		if i%5 == 0 {
			discount = float64(10.5)
		}
		rows = append(rows, map[string]any{
			"order_id":    fmt.Sprintf("ord-%03d", i),
			"region":      region,
			"seq_num":     int64(i + 1),
			"amount":      float64((i + 1) * 10),
			"is_priority": i%2 == 0,
			"discount":    discount,
			"created_at":  base.Add(time.Duration(i) * time.Minute),
		})
	}
	if _, err := eng.InsertBatch("orders_col", rows); err != nil {
		t.Fatalf("InsertBatch orders_col: %v", err)
	}

	// 1. Export .rgcol binary format (RowGroupSize=50 -> 3 row groups: [0..49], [50..99], [100..119])
	var rgcolBuf bytes.Buffer
	exportStats, err := eng.ExportRGCol("orders_col", &rgcolBuf, RGColWriteOptions{
		RowGroupSize: 50,
	})
	if err != nil {
		t.Fatalf("ExportRGCol failed: %v", err)
	}
	if exportStats.TotalRows != 120 || exportStats.RowGroupsTotal != 3 {
		t.Fatalf("expected TotalRows=120 RowGroupsTotal=3, got %+v", exportStats)
	}
	rawRGCol := rgcolBuf.Bytes()

	// 2. QueryRGCol directly on binary .rgcol with RowGroup Zone-Map Predicate Pushdown + Schema Evolution!
	// Filter: seq_num > 105 (should prune RowGroup 0 [1..50] and RowGroup 1 [51..100], scanning only RowGroup 2 [101..120]!)
	// Plus Schema Evolution: rename 'region' -> 'geo_region' via Aliases, add 'currency' with DefaultValue='USD', and widen 'seq_num' -> TypeFloat64!
	qRes, qStats, err := QueryRGCol(bytes.NewReader(rawRGCol), RGColReadOptions{
		Columns: []string{"order_id", "geo_region", "seq_num", "currency", "is_priority"},
		Where: []Filter{
			{Column: "seq_num", Operator: ">", Value: int64(105)},
		},
		EvolveSchema: []RGColColumnSchema{
			{Name: "order_id", Type: TypeString},
			{Name: "geo_region", Type: TypeString, Aliases: []string{"region"}},
			{Name: "seq_num", Type: TypeFloat64}, // widened from int64 to float64
			{Name: "currency", Type: TypeString, DefaultValue: "USD"},
			{Name: "is_priority", Type: TypeBool},
		},
	})
	if err != nil {
		t.Fatalf("QueryRGCol failed: %v", err)
	}
	if qStats.RowGroupsTotal != 3 || qStats.RowGroupsPruned != 2 || qStats.RowGroupsScanned != 1 {
		t.Fatalf("expected RowGroupsTotal=3 Pruned=2 Scanned=1, got %+v", qStats)
	}
	if len(qRes.Rows) != 15 {
		t.Fatalf("expected 15 rows for seq_num > 105, got %d", len(qRes.Rows))
	}
	firstRow := qRes.Rows[0]
	if firstRow["geo_region"] != "eu-central" || firstRow["currency"] != "USD" || firstRow["seq_num"] != float64(106) {
		t.Fatalf("schema evolution mismatch on first row: %+v", firstRow)
	}

	// 3. ImportRGCol into a fresh Engine with schema evolution
	eng2 := NewEngine()
	impStats, err := eng2.ImportRGCol("orders_imported", bytes.NewReader(rawRGCol), RGColReadOptions{
		EvolveSchema: []RGColColumnSchema{
			{Name: "order_id", Type: TypeString},
			{Name: "geo_region", Type: TypeString, Aliases: []string{"region"}},
			{Name: "amount", Type: TypeFloat64},
			{Name: "tenant_id", Type: TypeString, DefaultValue: "acme-global"},
		},
	})
	if err != nil {
		t.Fatalf("ImportRGCol failed: %v", err)
	}
	if impStats.RowsReturned != 120 || impStats.RowGroupsScanned != 3 {
		t.Fatalf("unexpected ImportRGCol stats: %+v", impStats)
	}

	// 4. Streaming Arrow-style Binary IPC Frames (RGIPC) over io.Reader / io.Writer
	var ipcBuf bytes.Buffer
	ipcExportStats, err := eng.ExportIPCStream("orders_col", &ipcBuf, 45)
	if err != nil {
		t.Fatalf("ExportIPCStream failed: %v", err)
	}
	if ipcExportStats.RowGroupsTotal != 3 || ipcExportStats.TotalRows != 120 {
		t.Fatalf("unexpected ExportIPCStream stats: %+v", ipcExportStats)
	}

	ipcImportStats, err := eng2.ImportIPCStream("orders_ipc", bytes.NewReader(ipcBuf.Bytes()))
	if err != nil {
		t.Fatalf("ImportIPCStream failed: %v", err)
	}
	if ipcImportStats.RowGroupsScanned != 3 || ipcImportStats.RowsReturned != 120 {
		t.Fatalf("unexpected ImportIPCStream stats: %+v", ipcImportStats)
	}
}

