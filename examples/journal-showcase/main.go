package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"

	"github.com/ericsonweah/rawgo/primitives/journal"
)

// LedgerEventPayload represents a domain event in an event-sourced financial ledger.
type LedgerEventPayload struct {
	EventID   string `json:"event_id"`
	AccountID string `json:"account_id"`
	DeltaCents int64  `json:"delta_cents"`
	Note      string `json:"note"`
}

// LedgerProjection holds the materialized balance view and processed idempotency keys
// rebuilt and resumed from the durable journal.
type LedgerProjection struct {
	ConsumerID    string           `json:"consumer_id"`
	LastSeq       uint64           `json:"last_seq"`
	Balances      map[string]int64 `json:"balances"`
	AppliedEvents map[string]bool  `json:"applied_events"`
	EventsApplied int              `json:"events_applied"`
}

func NewLedgerProjection(consumerID string) *LedgerProjection {
	return &LedgerProjection{
		ConsumerID:    consumerID,
		Balances:      make(map[string]int64),
		AppliedEvents: make(map[string]bool),
	}
}

// CatchUp replays committed journal records starting after the consumer's last saved checkpoint.
// If stopAfter > 0, CatchUp simulates an interrupted worker after processing stopAfter records.
func (p *LedgerProjection) CatchUp(ctx context.Context, j *journal.Journal, stopAfter int) (journal.ReplaySummary, error) {
	cp, ok, err := j.LoadCheckpoint(ctx, p.ConsumerID)
	if err != nil {
		return journal.ReplaySummary{}, err
	}
	fromSeq := uint64(1)
	if ok {
		p.LastSeq = cp.Seq
		fromSeq = cp.Seq + 1
	}

	processedThisRun := 0
	errSimulatedStop := errors.New("simulated worker interruption")

	summary, err := j.Replay(ctx, fromSeq, func(rec journal.Record) error {
		var evt LedgerEventPayload
		if err := json.Unmarshal(rec.Payload, &evt); err != nil {
			return fmt.Errorf("decode seq %d: %w", rec.Seq, err)
		}

		// Idempotency guard protects projections when retrying after an UncertainCommitError
		// or when resuming before a checkpoint flush completed.
		idempKey := string(rec.Key)
		if idempKey == "" {
			idempKey = evt.EventID
		}
		if !p.AppliedEvents[idempKey] {
			p.Balances[evt.AccountID] += evt.DeltaCents
			p.AppliedEvents[idempKey] = true
			p.EventsApplied++
		}
		p.LastSeq = rec.Seq

		if _, err := j.SaveCheckpoint(ctx, p.ConsumerID, rec.Seq, map[string]string{
			"last_event_id": evt.EventID,
			"kind":          rec.Kind,
		}); err != nil {
			return err
		}

		processedThisRun++
		if stopAfter > 0 && processedThisRun >= stopAfter {
			return errSimulatedStop
		}
		return nil
	})
	if errors.Is(err, errSimulatedStop) {
		return summary, nil
	}
	return summary, err
}

// ShowcaseSummary captures the end-to-end results of the non-queue journal workflows.
type ShowcaseSummary struct {
	Balances               map[string]int64             `json:"balances"`
	ProjectorCheckpointSeq uint64                       `json:"projector_checkpoint_seq"`
	AuditStreamedBytes     int64                        `json:"audit_streamed_bytes"`
	AuditRecordsStreamed   int                          `json:"audit_records_streamed"`
	LiveFollowedSeq        uint64                       `json:"live_followed_seq"`
	SegmentsReclaimed      int                          `json:"segments_reclaimed"`
	LaggingConsumerGapFrom uint64                       `json:"lagging_consumer_gap_from"`
	LaggingConsumerGapTo   uint64                       `json:"lagging_consumer_gap_to"`
	Verification           journal.VerificationReport   `json:"verification"`
}

func runShowcase(ctx context.Context, dir string) (ShowcaseSummary, error) {
	j, err := journal.Open(dir, journal.Options{
		DurabilityPolicy:  journal.DurabilitySyncEveryAppend,
		MaxSegmentRecords: 3,
	})
	if err != nil {
		return ShowcaseSummary{}, fmt.Errorf("open journal: %w", err)
	}
	defer j.Close()

	mustMarshal := func(evt LedgerEventPayload) []byte {
		raw, _ := json.Marshal(evt)
		return raw
	}

	// 1. Append initial account opening events.
	if _, err := j.Append(ctx, journal.Entry{
		Kind:    "account.credited",
		Key:     []byte("evt-open-alice"),
		Headers: map[string]string{"tenant": "acme", "source": "treasury"},
		Payload: mustMarshal(LedgerEventPayload{EventID: "evt-open-alice", AccountID: "acct:alice", DeltaCents: 100_00, Note: "initial deposit"}),
	}); err != nil {
		return ShowcaseSummary{}, err
	}
	if _, err := j.Append(ctx, journal.Entry{
		Kind:    "account.credited",
		Key:     []byte("evt-open-bob"),
		Headers: map[string]string{"tenant": "acme", "source": "treasury"},
		Payload: mustMarshal(LedgerEventPayload{EventID: "evt-open-bob", AccountID: "acct:bob", DeltaCents: 50_00, Note: "initial deposit"}),
	}); err != nil {
		return ShowcaseSummary{}, err
	}

	// 2. Append an atomic 2-legged transfer batch (debit Alice, credit Bob).
	// Either both legs commit contiguously or neither is visible after recovery.
	if _, err := j.AppendBatch(ctx, []journal.Entry{
		{
			Kind:    "transfer.debit",
			Key:     []byte("evt-xfer-1-debit"),
			Headers: map[string]string{"transfer_id": "xfer-1"},
			Payload: mustMarshal(LedgerEventPayload{EventID: "evt-xfer-1-debit", AccountID: "acct:alice", DeltaCents: -25_00, Note: "transfer to bob"}),
		},
		{
			Kind:    "transfer.credit",
			Key:     []byte("evt-xfer-1-credit"),
			Headers: map[string]string{"transfer_id": "xfer-1"},
			Payload: mustMarshal(LedgerEventPayload{EventID: "evt-xfer-1-credit", AccountID: "acct:bob", DeltaCents: +25_00, Note: "transfer from alice"}),
		},
	}); err != nil {
		return ShowcaseSummary{}, err
	}

	// 3. Append a settlement fee on Alice.
	if _, err := j.Append(ctx, journal.Entry{
		Kind:    "account.fee",
		Key:     []byte("evt-fee-alice"),
		Headers: map[string]string{"tenant": "acme"},
		Payload: mustMarshal(LedgerEventPayload{EventID: "evt-fee-alice", AccountID: "acct:alice", DeltaCents: -2_00, Note: "wire fee"}),
	}); err != nil {
		return ShowcaseSummary{}, err
	}

	// 4. Projection consumer processes first 2 records, checkpoints at seq 2, and stops mid-stream.
	projector := NewLedgerProjection("ledger-balance-projector")
	if _, err := projector.CatchUp(ctx, j, 2); err != nil {
		return ShowcaseSummary{}, fmt.Errorf("projector partial catchup: %w", err)
	}
	if projector.LastSeq != 2 {
		return ShowcaseSummary{}, fmt.Errorf("expected partial checkpoint at seq 2, got %d", projector.LastSeq)
	}

	// 5. Close and reopen the journal (simulating full service restart), then resume projector from seq 3..5.
	if err := j.Close(); err != nil {
		return ShowcaseSummary{}, err
	}
	j, err = journal.Open(dir, journal.Options{
		DurabilityPolicy:  journal.DurabilitySyncEveryAppend,
		MaxSegmentRecords: 3,
	})
	if err != nil {
		return ShowcaseSummary{}, err
	}
	defer j.Close()

	if _, err := projector.CatchUp(ctx, j, 0); err != nil {
		return ShowcaseSummary{}, fmt.Errorf("projector full catchup: %w", err)
	}

	// 6. Second independent consumer ("compliance-archiver") streams payloads via io.ReadCloser.
	reader, err := j.OpenReader(1)
	if err != nil {
		return ShowcaseSummary{}, err
	}
	var auditBytes int64
	var auditCount int
	for {
		meta, rc, err := reader.OpenPayloadReader(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			reader.Close()
			return ShowcaseSummary{}, err
		}
		n, copyErr := io.Copy(io.Discard, rc)
		_ = rc.Close()
		if copyErr != nil {
			reader.Close()
			return ShowcaseSummary{}, copyErr
		}
		auditBytes += n
		auditCount++
		_, _ = j.SaveCheckpoint(ctx, "compliance-archiver", meta.Seq, nil)
	}
	_ = reader.Close()

	// 7. Third consumer ("realtime-notifier") follows live tail for a new event (seq 6).
	follower, err := j.Follow(ctx, j.VisibleSeq()+1)
	if err != nil {
		return ShowcaseSummary{}, err
	}
	if _, err := j.Append(ctx, journal.Entry{
		Kind:    "account.credited",
		Key:     []byte("evt-bonus-bob"),
		Payload: mustMarshal(LedgerEventPayload{EventID: "evt-bonus-bob", AccountID: "acct:bob", DeltaCents: 10_00, Note: "loyalty bonus"}),
	}); err != nil {
		follower.Close()
		return ShowcaseSummary{}, err
	}
	liveRec, err := follower.Next(ctx)
	_ = follower.Close()
	if err != nil {
		return ShowcaseSummary{}, err
	}
	if _, err := projector.CatchUp(ctx, j, 0); err != nil {
		return ShowcaseSummary{}, err
	}

	// 8. Reclaim earliest sealed segment (records 1..3) and observe retention gap on a lagging cursor.
	retRes, err := j.CompactBefore(ctx, 4)
	if err != nil {
		return ShowcaseSummary{}, err
	}
	lagWindow, err := j.ReadRange(ctx, 1, 10)
	if err != nil {
		return ShowcaseSummary{}, err
	}

	if err := j.Close(); err != nil {
		return ShowcaseSummary{}, err
	}

	vReport, err := journal.Verify(dir)
	if err != nil {
		return ShowcaseSummary{}, fmt.Errorf("verify journal: %w", err)
	}

	return ShowcaseSummary{
		Balances:               projector.Balances,
		ProjectorCheckpointSeq: projector.LastSeq,
		AuditStreamedBytes:     auditBytes,
		AuditRecordsStreamed:   auditCount,
		LiveFollowedSeq:        liveRec.Seq,
		SegmentsReclaimed:      retRes.SegmentsRemoved,
		LaggingConsumerGapFrom: lagWindow.GapFromSeq,
		LaggingConsumerGapTo:   lagWindow.GapToSeq,
		Verification:           vReport,
	}, nil
}

func main() {
	dir, err := os.MkdirTemp("", "rawgo-journal-showcase-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "create temp dir: %v\n", err)
		os.Exit(1)
	}
	defer os.RemoveAll(dir)

	summary, err := runShowcase(context.Background(), dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "journal showcase failed: %v\n", err)
		os.Exit(1)
	}

	accts := make([]string, 0, len(summary.Balances))
	for k := range summary.Balances {
		accts = append(accts, k)
	}
	sort.Strings(accts)

	fmt.Println("=== RawGo Standalone Journal Showcase (Event Sourcing & Resumable Projections) ===")
	for _, a := range accts {
		fmt.Printf("Account %s balance: %d cents\n", a, summary.Balances[a])
	}
	fmt.Printf("Projector checkpoint seq: %d\n", summary.ProjectorCheckpointSeq)
	fmt.Printf("Compliance archiver streamed: %d records (%d payload bytes)\n",
		summary.AuditRecordsStreamed, summary.AuditStreamedBytes)
	fmt.Printf("Live follower received seq: %d\n", summary.LiveFollowedSeq)
	fmt.Printf("Retention reclaimed %d segment(s); lagging cursor gap: %d..%d\n",
		summary.SegmentsReclaimed, summary.LaggingConsumerGapFrom, summary.LaggingConsumerGapTo)
	fmt.Printf("Offline Verify valid=%v segments=%d records=%d first_seq=%d last_seq=%d\n",
		summary.Verification.Valid, summary.Verification.SegmentsVerified,
		summary.Verification.RecordsVerified, summary.Verification.FirstSeq, summary.Verification.LastSeq)
}
