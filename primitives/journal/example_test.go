package journal_test

import (
	"context"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/journal"
)

func ExampleOpen() {
	dir, err := os.MkdirTemp("", "rawgo-journal-example-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)

	ctx := context.Background()
	j, err := journal.Open(dir)
	if err != nil {
		panic(err)
	}
	defer j.Close()

	res, err := j.Append(ctx, journal.Entry{
		Kind:    "invoice.issued",
		Key:     []byte("inv-2026-01"),
		Headers: map[string]string{"currency": "USD"},
		Payload: []byte(`{"invoice":"inv-2026-01","total_cents":19900}`),
	})
	if err != nil {
		panic(err)
	}

	summary, err := j.Replay(ctx, 1, func(r journal.Record) error {
		fmt.Printf("seq=%d kind=%s key=%s durable=%v\n", r.Seq, r.Kind, string(r.Key), r.Durable)
		return nil
	})
	if err != nil {
		panic(err)
	}

	fmt.Printf("appended_seq=%d replayed=%d durable_seq=%d\n", res.Seq, summary.RecordsReplayed, j.DurableSeq())
	// Output:
	// seq=1 kind=invoice.issued key=inv-2026-01 durable=true
	// appended_seq=1 replayed=1 durable_seq=1
}

func ExampleJournal_AppendBatch() {
	dir, err := os.MkdirTemp("", "rawgo-journal-batch-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)

	ctx := context.Background()
	j, err := journal.Open(dir)
	if err != nil {
		panic(err)
	}
	defer j.Close()

	batch, err := j.AppendBatch(ctx, []journal.Entry{
		{Kind: "ledger.debit", Key: []byte("acct-1"), Payload: []byte("-500")},
		{Kind: "ledger.credit", Key: []byte("acct-2"), Payload: []byte("+500")},
	})
	if err != nil {
		panic(err)
	}

	_, _ = j.SaveCheckpoint(ctx, "ledger-projector", batch.LastSeq, nil)
	cp, ok, _ := j.LoadCheckpoint(ctx, "ledger-projector")
	fmt.Printf("batch=%d..%d count=%d checkpoint_ok=%v checkpoint_seq=%d\n",
		batch.FirstSeq, batch.LastSeq, batch.Count, ok, cp.Seq)
	// Output:
	// batch=1..2 count=2 checkpoint_ok=true checkpoint_seq=2
}
