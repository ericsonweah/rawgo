package data

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/cdc"
	"github.com/ericsonweah/rawgo/primitives/crdt"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
)

// SQLiteV013CDCAndPeritextReport summarizes end-to-end verification of SQLite v0.13.0
// (columnar vectorized group-by & hash-join, SQL:2011 window EXCLUDE, and composite row-value
// index seek), CDC v0.2.0 (DBLog watermark snapshot -> log-tail catch-up + TransactionalOutboxRouter),
// and CRDT v0.3.0 (Peritext rich-text inline spans + Kleppmann cycle-free MoveTree).
type SQLiteV013CDCAndPeritextReport struct {
	SQLiteVersion                 string `json:"sqlite_version"`
	CDCVersion                    string `json:"cdc_version"`
	CRDTVersion                   string `json:"crdt_version"`
	VectorizedGroupByBatches      int64  `json:"vectorized_group_by_batches"`
	VectorizedGroupByGroups       int    `json:"vectorized_group_by_groups"`
	VectorizedHashJoinMatchedRows int    `json:"vectorized_hash_join_matched_rows"`
	WindowExcludeVerified         bool   `json:"window_exclude_verified"`
	RowValueSeekPlan              string `json:"row_value_seek_plan"`
	RowValueSeekIndexed           bool   `json:"row_value_seek_indexed"`
	RowValueSeekRows              int    `json:"row_value_seek_rows"`
	CDCChunksScanned              int    `json:"cdc_chunks_scanned"`
	CDCWindowCollisionsStripped   int    `json:"cdc_window_collisions_stripped"`
	CDCTailEventsPolled           int    `json:"cdc_tail_events_polled"`
	CDCSinkDigestMatch            bool   `json:"cdc_sink_digest_match"`
	CDCDuplicateAnomalies         int    `json:"cdc_duplicate_anomalies"`
	OutboxDedupIgnored            bool   `json:"outbox_dedup_ignored"`
	OutboxDLQRequeued             bool   `json:"outbox_dlq_requeued"`
	PeritextConvergedText         string `json:"peritext_converged_text"`
	PeritextSpanCount             int    `json:"peritext_span_count"`
	PeritextConverged             bool   `json:"peritext_converged"`
	MoveTreeCycleRejected         int    `json:"move_tree_cycle_rejected"`
	MoveTreeCycleFreeConverged    bool   `json:"move_tree_cycle_free_converged"`
	AllVerified                   bool   `json:"all_verified"`
}

// ProbeSQLiteV013VectorizedCDCAndPeritext exercises SQLite v0.13.0 vectorized group-by & hash-join,
// SQL:2011 window EXCLUDE, composite row-value (a, b) > (x, y) index seek, CDC v0.2.0 watermark
// snapshot -> log-tail catch-up + TransactionalOutboxRouter, and CRDT v0.3.0 PeritextRichText + MoveTree.
// If eng is nil, an isolated in-memory sqlite.Engine is opened and closed automatically.
func ProbeSQLiteV013VectorizedCDCAndPeritext(ctx context.Context, eng *sqlite.Engine) (*SQLiteV013CDCAndPeritextReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if eng == nil {
		tmpEng, err := sqlite.OpenEngine(":memory:")
		if err != nil {
			return nil, fmt.Errorf("data: open in-memory sqlite engine: %w", err)
		}
		defer func() { _ = tmpEng.Close() }()
		eng = tmpEng
	}
	eng.SetVectorizedExecutionEnabled(true)

	// -------------------------------------------------------------------------
	// 1. SQLite v0.13.0: Vectorized Group-By & Vectorized Hash-Join
	// -------------------------------------------------------------------------
	setupSQL := `
		DROP TABLE IF EXISTS _rawgo_v0130_fact;
		DROP TABLE IF EXISTS _rawgo_v0130_dim;
		CREATE TABLE _rawgo_v0130_dim (
			acct_id INTEGER PRIMARY KEY,
			tier TEXT NOT NULL
		) STRICT;
		CREATE TABLE _rawgo_v0130_fact (
			id INTEGER PRIMARY KEY,
			acct_id INTEGER NOT NULL,
			region TEXT NOT NULL,
			amount INTEGER NOT NULL
		) STRICT;
	`
	if _, err := eng.Exec(ctx, setupSQL); err != nil {
		return nil, fmt.Errorf("data: vectorized DDL failed: %w", err)
	}

	var dimValues strings.Builder
	tiers := []string{"institutional", "prime", "sovereign"}
	for i := 1; i <= 24; i++ {
		if i > 1 {
			dimValues.WriteString(",")
		}
		fmt.Fprintf(&dimValues, "(%d, '%s')", i, tiers[(i-1)%len(tiers)])
	}
	if _, err := eng.Exec(ctx, "INSERT INTO _rawgo_v0130_dim (acct_id, tier) VALUES "+dimValues.String()); err != nil {
		return nil, fmt.Errorf("data: seed dim failed: %w", err)
	}

	regions := []string{"amer", "apac", "emea", "latam"}
	var factValues strings.Builder
	expectedRegionSum := make(map[string]int64, len(regions))
	var expectedTotalJoinSum int64
	const totalFactRows = 600
	for i := 1; i <= totalFactRows; i++ {
		if i > 1 {
			factValues.WriteString(",")
		}
		acctID := ((i - 1) % 24) + 1
		reg := regions[(i-1)%len(regions)]
		amt := int64((i%17)+1) * 10
		expectedRegionSum[reg] += amt
		expectedTotalJoinSum += amt
		fmt.Fprintf(&factValues, "(%d, %d, '%s', %d)", i, acctID, reg, amt)
	}
	if _, err := eng.Exec(ctx, "INSERT INTO _rawgo_v0130_fact (id, acct_id, region, amount) VALUES "+factValues.String()); err != nil {
		return nil, fmt.Errorf("data: seed fact failed: %w", err)
	}

	sqlGrpRes, err := eng.Query(ctx, `
		SELECT region, COUNT(*), SUM(amount)
		FROM _rawgo_v0130_fact
		GROUP BY region
		ORDER BY region ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("data: SQL vectorized GROUP BY failed: %w", err)
	}
	vecBatches := eng.VectorizedBatchesLastQuery()
	if vecBatches <= 0 {
		return nil, fmt.Errorf("data: expected VectorizedBatchesLastQuery > 0 for SQL GROUP BY, got %d", vecBatches)
	}
	if len(sqlGrpRes.Rows) != len(regions) {
		return nil, fmt.Errorf("data: expected %d grouped regions, got %d", len(regions), len(sqlGrpRes.Rows))
	}
	for _, r := range sqlGrpRes.Rows {
		reg := r[0].Text()
		if gotSum := r[2].Int64(); gotSum != expectedRegionSum[reg] {
			return nil, fmt.Errorf("data: SQL GROUP BY sum mismatch for %s: got %d, want %d", reg, gotSum, expectedRegionSum[reg])
		}
	}

	// Direct columnar ScanTableVectorized + ExecuteVectorizedGroupBy + ExecuteVectorizedHashJoin parity check.
	factBatches, err := eng.ScanTableVectorized(ctx, "_rawgo_v0130_fact", []string{"acct_id", "region", "amount"}, 256)
	if err != nil {
		return nil, fmt.Errorf("data: ScanTableVectorized fact failed: %w", err)
	}
	dimBatches, err := eng.ScanTableVectorized(ctx, "_rawgo_v0130_dim", []string{"acct_id", "tier"}, 256)
	if err != nil {
		return nil, fmt.Errorf("data: ScanTableVectorized dim failed: %w", err)
	}
	grpBatch, err := sqlite.ExecuteVectorizedGroupBy(
		factBatches,
		[]int{1}, // region
		[]sqlite.VectorAggSpec{
			{Op: sqlite.VectorAggCountStar, Alias: "cnt"},
			{Op: sqlite.VectorAggSum, ColIdx: 2, Alias: "sum_amt"},
		},
	)
	if err != nil {
		return nil, fmt.Errorf("data: ExecuteVectorizedGroupBy failed: %w", err)
	}
	if grpBatch.RowCount != len(regions) {
		return nil, fmt.Errorf("data: ExecuteVectorizedGroupBy RowCount=%d, want %d", grpBatch.RowCount, len(regions))
	}

	joinedBatches, err := sqlite.ExecuteVectorizedHashJoin(
		dimBatches,
		0, // dim.acct_id
		factBatches,
		0, // fact.acct_id
		[]int{1}, // project dim.tier
		[]int{2}, // project fact.amount
		256,
	)
	if err != nil {
		return nil, fmt.Errorf("data: ExecuteVectorizedHashJoin failed: %w", err)
	}
	joinedRows := 0
	var joinedSum int64
	for _, jb := range joinedBatches {
		joinedRows += jb.RowCount
		for r := 0; r < jb.RowCount; r++ {
			joinedSum += jb.Columns[1].Int64s[r]
		}
	}
	if joinedRows != totalFactRows || joinedSum != expectedTotalJoinSum {
		return nil, fmt.Errorf("data: hash-join mismatch rows=%d/%d sum=%d/%d", joinedRows, totalFactRows, joinedSum, expectedTotalJoinSum)
	}

	// -------------------------------------------------------------------------
	// 2. SQLite v0.13.0: SQL:2011 Window EXCLUDE (CURRENT ROW, GROUP, TIES)
	// -------------------------------------------------------------------------
	winDDL := `
		DROP TABLE IF EXISTS _rawgo_v0130_win;
		CREATE TABLE _rawgo_v0130_win (
			id INTEGER PRIMARY KEY,
			grp INTEGER NOT NULL,
			v INTEGER NOT NULL
		) STRICT;
		INSERT INTO _rawgo_v0130_win (id, grp, v) VALUES
			(1, 10, 100),
			(2, 10, 200),
			(3, 20, 300),
			(4, 20, 400);
	`
	if _, err := eng.Exec(ctx, winDDL); err != nil {
		return nil, fmt.Errorf("data: window DDL failed: %w", err)
	}
	winRes, err := eng.Query(ctx, `
		SELECT
			id,
			COALESCE(SUM(v) OVER (ORDER BY id ROWS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE CURRENT ROW), 0),
			COALESCE(SUM(v) OVER (ORDER BY grp GROUPS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE GROUP), 0),
			COALESCE(SUM(v) OVER (ORDER BY grp RANGE BETWEEN CURRENT ROW AND CURRENT ROW EXCLUDE TIES), 0)
		FROM _rawgo_v0130_win
		ORDER BY id ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("data: window EXCLUDE query failed: %w", err)
	}
	if len(winRes.Rows) != 4 {
		return nil, fmt.Errorf("data: expected 4 window rows, got %d", len(winRes.Rows))
	}
	// Row 0 (id=1, grp=10, v=100):
	// - ROWS 1 PRECEDING..1 FOLLOWING EXCLUDE CURRENT ROW => row 2 only => 200
	// - GROUPS 1 PRECEDING..1 FOLLOWING EXCLUDE GROUP => group 20 (300+400) => 700
	// - RANGE CURRENT ROW..CURRENT ROW EXCLUDE TIES => current row 100 only => 100
	r0 := winRes.Rows[0]
	winOK := r0[1].Int64() == 200 && r0[2].Int64() == 700 && r0[3].Int64() == 100
	if !winOK {
		return nil, fmt.Errorf("data: unexpected window EXCLUDE row[0]: %v", r0)
	}

	// -------------------------------------------------------------------------
	// 3. SQLite v0.13.0: Composite Row-Value (a, b) > (x, y) Index Seek
	// -------------------------------------------------------------------------
	rvDDL := `
		DROP TABLE IF EXISTS _rawgo_v0130_rv;
		CREATE TABLE _rawgo_v0130_rv (
			a INTEGER NOT NULL,
			b INTEGER NOT NULL,
			tag TEXT NOT NULL
		) STRICT;
		CREATE INDEX idx_rawgo_v0130_rv_ab ON _rawgo_v0130_rv(a, b);
		INSERT INTO _rawgo_v0130_rv (a, b, tag) VALUES
			(1, 10, 'r1'),
			(1, 30, 'r2'),
			(2, 10, 'r3'),
			(2, 20, 'r4'),
			(2, 30, 'r5'),
			(3,  5, 'r6');
	`
	if _, err := eng.Exec(ctx, rvDDL); err != nil {
		return nil, fmt.Errorf("data: row-value DDL failed: %w", err)
	}
	eqpRes, err := eng.Query(ctx, `EXPLAIN QUERY PLAN SELECT a, b FROM _rawgo_v0130_rv WHERE (a, b) > (2, 20) ORDER BY a, b`)
	if err != nil {
		return nil, fmt.Errorf("data: EXPLAIN QUERY PLAN row-value failed: %w", err)
	}
	var planBuilder strings.Builder
	for _, pr := range eqpRes.Rows {
		for _, c := range pr {
			if txt := c.Text(); txt != "" {
				if planBuilder.Len() > 0 {
					planBuilder.WriteString(" | ")
				}
				planBuilder.WriteString(txt)
			}
		}
	}
	planText := planBuilder.String()
	rvIndexed := strings.Contains(strings.ToUpper(planText), "SEARCH") && strings.Contains(planText, "idx_rawgo_v0130_rv_ab")
	if !rvIndexed {
		return nil, fmt.Errorf("data: expected composite index seek on idx_rawgo_v0130_rv_ab, got plan %q", planText)
	}

	rvRes, err := eng.Query(ctx, `SELECT a, b, tag FROM _rawgo_v0130_rv WHERE (a, b) > (2, 20) ORDER BY a, b`)
	if err != nil {
		return nil, fmt.Errorf("data: row-value query failed: %w", err)
	}
	if len(rvRes.Rows) != 2 ||
		rvRes.Rows[0][0].Int64() != 2 || rvRes.Rows[0][1].Int64() != 30 || rvRes.Rows[0][2].Text() != "r5" ||
		rvRes.Rows[1][0].Int64() != 3 || rvRes.Rows[1][1].Int64() != 5 || rvRes.Rows[1][2].Text() != "r6" {
		return nil, fmt.Errorf("data: unexpected row-value results: %v", rvRes.Rows)
	}

	// -------------------------------------------------------------------------
	// 4. CDC v0.2.0: Watermark Snapshot -> Log-Tail Catch-Up + Outbox Router
	// -------------------------------------------------------------------------
	liveTbl := cdc.NewLiveMemoryTable("orders", 1)
	for i := 1; i <= 4; i++ {
		pk := fmt.Sprintf("ord-%02d", i)
		if _, err := liveTbl.Insert(pk, map[string]any{"amount": int64(i * 100), "status": "open"}); err != nil {
			return nil, fmt.Errorf("data: cdc seed insert: %w", err)
		}
	}
	// Inject concurrent mutation inside active chunk scan (betweenLowAndHigh watermark window) to exercise DBLog window collision stripping!
	mutatedDuringChunk := false
	liveTbl.SetScanRowHook(func(pk string) {
		if pk == "ord-01" && !mutatedDuringChunk {
			mutatedDuringChunk = true
			liveTbl.Upsert("ord-02", map[string]any{"amount": int64(250), "status": "settled"})
			_, _ = liveTbl.Insert("ord-05", map[string]any{"amount": int64(500), "status": "open"})
		}
	})

	sink := cdc.NewMaterializedSink()
	cdcPipe, err := cdc.NewIncrementalCDCPipeline(liveTbl, sink, 2, nil)
	if err != nil {
		return nil, fmt.Errorf("data: NewIncrementalCDCPipeline: %w", err)
	}
	catchupStats, err := cdcPipe.RunCatchup(ctx)
	if err != nil {
		return nil, fmt.Errorf("data: RunCatchup: %w", err)
	}
	liveTbl.SetScanRowHook(nil)

	// Steady-state log-tail mutation after snapshot catch-up completes.
	if _, err := liveTbl.Insert("ord-06", map[string]any{"amount": int64(600), "status": "open"}); err != nil {
		return nil, fmt.Errorf("data: post-catchup insert: %w", err)
	}
	tailPolled, err := cdcPipe.PollLogTail(ctx)
	if err != nil {
		return nil, fmt.Errorf("data: PollLogTail: %w", err)
	}
	_, srcDigest, _ := liveTbl.SnapshotClone()
	_, sinkDigest, _ := sink.SnapshotClone()
	dupAnomalies := sink.DuplicateCreationAnomalies() + catchupStats.DuplicateAnomalies
	if srcDigest != sinkDigest || dupAnomalies != 0 || tailPolled < 1 {
		return nil, fmt.Errorf("data: CDC mismatch srcDigest=%s sinkDigest=%s dup=%d tailPolled=%d", srcDigest, sinkDigest, dupAnomalies, tailPolled)
	}

	outbox := cdc.NewTransactionalOutboxRouter(cdc.OutboxRouterConfig{
		MaxDedupWindow:      256,
		MaxDeliveryAttempts: 2,
	})
	delivered := 0
	pub1, err := outbox.Publish(ctx, cdc.OutboxEvent{
		EventID:       "evt-order-1",
		ProducerID:    "checkout-svc",
		SequenceLSN:   1,
		AggregateType: "order",
		AggregateID:   "ord-01",
		EventType:     "order.created",
		Payload:       map[string]any{"amount": int64(100)},
	}, func(_ context.Context, _ cdc.OutboxEvent) error {
		delivered++
		return nil
	})
	if err != nil || pub1.DuplicateIgnored || pub1.Quarantined || delivered != 1 {
		return nil, fmt.Errorf("data: outbox initial publish failed: res=%+v err=%v", pub1, err)
	}
	pubDup, err := outbox.Publish(ctx, cdc.OutboxEvent{
		EventID:     "evt-order-1",
		ProducerID:  "checkout-svc",
		SequenceLSN: 1,
	}, func(_ context.Context, _ cdc.OutboxEvent) error {
		delivered++
		return nil
	})
	if err != nil || !pubDup.DuplicateIgnored || delivered != 1 {
		return nil, fmt.Errorf("data: outbox duplicate was not ignored: res=%+v delivered=%d err=%v", pubDup, delivered, err)
	}
	pubDLQ, err := outbox.Publish(ctx, cdc.OutboxEvent{
		EventID:       "evt-order-transient",
		ProducerID:    "checkout-svc",
		SequenceLSN:   2,
		AggregateType: "order",
		AggregateID:   "ord-02",
		EventType:     "order.settled",
	}, func(_ context.Context, _ cdc.OutboxEvent) error {
		return errors.New("transient broker timeout")
	})
	if err != nil || !pubDLQ.Quarantined || len(outbox.DeadLetters()) != 1 {
		return nil, fmt.Errorf("data: expected DLQ quarantine after retry exhaustion, got res=%+v dlq=%d err=%v", pubDLQ, len(outbox.DeadLetters()), err)
	}
	requeued := false
	if err := outbox.RequeueDeadLetter(ctx, "evt-order-transient", func(_ context.Context, _ cdc.OutboxEvent) error {
		requeued = true
		return nil
	}); err != nil || !requeued || len(outbox.DeadLetters()) != 0 {
		return nil, fmt.Errorf("data: RequeueDeadLetter failed: err=%v requeued=%v dlq=%d", err, requeued, len(outbox.DeadLetters()))
	}

	// -------------------------------------------------------------------------
	// 5. CRDT v0.3.0: PeritextRichText + Kleppmann Cycle-Free MoveTree
	// -------------------------------------------------------------------------
	docA := crdt.NewPeritextRichText("editor-a")
	docB := crdt.NewPeritextRichText("editor-b")
	if _, err := docA.InsertText(0, "Hello World"); err != nil {
		return nil, fmt.Errorf("data: Peritext InsertText base: %w", err)
	}
	if err := docB.Merge(docA); err != nil {
		return nil, fmt.Errorf("data: Peritext initial sync: %w", err)
	}
	// Concurrent inline mark + concurrent insertion on divergent replicas.
	if _, err := docA.AddMark(0, 5, crdt.MarkBold, nil, crdt.MarkExpandOptions{ExpandAfter: true}); err != nil {
		return nil, fmt.Errorf("data: Peritext AddMark bold: %w", err)
	}
	if _, err := docB.InsertText(6, "RawGo "); err != nil {
		return nil, fmt.Errorf("data: Peritext InsertText concurrent: %w", err)
	}
	if _, err := docB.AddMark(6, 11, crdt.MarkItalic, nil, crdt.MarkExpandOptions{}); err != nil {
		return nil, fmt.Errorf("data: Peritext AddMark italic: %w", err)
	}
	if err := docA.Merge(docB); err != nil {
		return nil, fmt.Errorf("data: Peritext merge B->A: %w", err)
	}
	if err := docB.Merge(docA); err != nil {
		return nil, fmt.Errorf("data: Peritext merge A->B: %w", err)
	}
	spansA := docA.FormattedSpans()
	spansB := docB.FormattedSpans()
	peritextOK := docA.PlainText() == "Hello RawGo World" &&
		docB.PlainText() == docA.PlainText() &&
		len(spansA) == len(spansB) && len(spansA) >= 3
	if !peritextOK {
		return nil, fmt.Errorf("data: Peritext failed to converge: textA=%q textB=%q spansA=%+v spansB=%+v", docA.PlainText(), docB.PlainText(), spansA, spansB)
	}

	treeA := crdt.NewMoveTree("tree-a")
	treeB := crdt.NewMoveTree("tree-b")
	if _, err := treeA.MoveNode("folder-alpha", crdt.TreeRootID, map[string]string{"name": "Alpha"}); err != nil {
		return nil, fmt.Errorf("data: MoveTree init alpha: %w", err)
	}
	if _, err := treeA.MoveNode("folder-beta", crdt.TreeRootID, map[string]string{"name": "Beta"}); err != nil {
		return nil, fmt.Errorf("data: MoveTree init beta: %w", err)
	}
	treeB.Merge(treeA)

	// Concurrent cycle-forming moves: A moves alpha under beta while B moves beta under alpha!
	if _, err := treeA.MoveNode("folder-alpha", "folder-beta", nil); err != nil {
		return nil, fmt.Errorf("data: MoveTree concurrent A: %w", err)
	}
	if _, err := treeB.MoveNode("folder-beta", "folder-alpha", nil); err != nil {
		return nil, fmt.Errorf("data: MoveTree concurrent B: %w", err)
	}
	treeA.Merge(treeB)
	treeB.Merge(treeA)

	if err := treeA.CheckInvariants(); err != nil {
		return nil, fmt.Errorf("data: MoveTree A invariant violation: %w", err)
	}
	if err := treeB.CheckInvariants(); err != nil {
		return nil, fmt.Errorf("data: MoveTree B invariant violation: %w", err)
	}
	subA := treeA.Subtree(crdt.TreeRootID)
	subB := treeB.Subtree(crdt.TreeRootID)
	statsA := treeA.Stats()
	treeConverged := len(subA) == len(subB) && statsA.RejectedCycleOps >= 1
	for i := range subA {
		if i >= len(subB) || subA[i].ID != subB[i].ID || subA[i].ParentID != subB[i].ParentID {
			treeConverged = false
			break
		}
	}
	if !treeConverged {
		return nil, fmt.Errorf("data: MoveTree failed cycle-free convergence: subA=%+v subB=%+v statsA=%+v", subA, subB, statsA)
	}

	return &SQLiteV013CDCAndPeritextReport{
		SQLiteVersion:                 sqlite.Version,
		CDCVersion:                    cdc.Version,
		CRDTVersion:                   "v" + strings.TrimPrefix(crdt.Version, "v"),
		VectorizedGroupByBatches:      vecBatches,
		VectorizedGroupByGroups:       grpBatch.RowCount,
		VectorizedHashJoinMatchedRows: joinedRows,
		WindowExcludeVerified:         winOK,
		RowValueSeekPlan:              planText,
		RowValueSeekIndexed:           rvIndexed,
		RowValueSeekRows:              len(rvRes.Rows),
		CDCChunksScanned:              catchupStats.ChunksScanned,
		CDCWindowCollisionsStripped:   catchupStats.WindowCollisionsStripped,
		CDCTailEventsPolled:           tailPolled,
		CDCSinkDigestMatch:            srcDigest == sinkDigest,
		CDCDuplicateAnomalies:         dupAnomalies,
		OutboxDedupIgnored:            pubDup.DuplicateIgnored,
		OutboxDLQRequeued:             requeued,
		PeritextConvergedText:         docA.PlainText(),
		PeritextSpanCount:             len(spansA),
		PeritextConverged:             peritextOK,
		MoveTreeCycleRejected:         statsA.RejectedCycleOps,
		MoveTreeCycleFreeConverged:    treeConverged,
		AllVerified:                   true,
	}, nil
}
