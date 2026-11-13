// Command bson-showcase demonstrates standalone usage of rawgo-bson in an ordinary
// Go application without RawGo MVC or any third-party package dependencies.
package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/ericsonweah/rawgo/primitives/bson"
)

// Settlement holds nested settlement status and clearing timestamp.
type Settlement struct {
	Status    string    `bson:"status"`
	ClearedAt time.Time `bson:"cleared_at,omitzero"`
}

// LedgerTransaction models a financial ledger document using BSON-native types.
type LedgerTransaction struct {
	ID            bson.ObjectID   `bson:"_id"`
	CorrelationID bson.UUID       `bson:"correlation_id"`
	Account       string          `bson:"account"`
	Amount        bson.Decimal128 `bson:"amount"`
	RetryCount    int64           `bson:"retry_count,minsize"`
	Settlement    Settlement      `bson:"settlement"`
	Tags          []string        `bson:"tags,omitempty"`
	Extra         map[string]any  `bson:",inline"`
}

// RunShowcase executes the end-to-end standalone BSON workflow and writes a summary to out.
func RunShowcase(out io.Writer) error {
	corrID, err := bson.ParseUUID("f81d4fae-7dec-11d0-a765-00a0c91e6bf6")
	if err != nil {
		return err
	}
	clearedTime := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)

	txs := []LedgerTransaction{
		{
			ID:            bson.NewObjectIDFromTimestamp(clearedTime),
			CorrelationID: corrID,
			Account:       "acct-institutional-01",
			Amount:        bson.MustParseDecimal128("1250000.00000000000000000000000001"),
			RetryCount:    1,
			Settlement:    Settlement{Status: "settled", ClearedAt: clearedTime},
			Tags:          []string{"wire", "usd", "audited"},
			Extra:         map[string]any{"source_region": "us-east"},
		},
		{
			ID:            bson.NewObjectIDFromTimestamp(clearedTime.Add(time.Second)),
			CorrelationID: corrID,
			Account:       "acct-pending-02",
			Amount:        bson.MustParseDecimal128("49.95"),
			RetryCount:    0,
			Settlement:    Settlement{Status: "pending"},
		},
	}

	// 1. Stream multiple BSON documents into a mongodump-compatible concatenated .bson buffer.
	var archive bytes.Buffer
	enc := bson.NewEncoder(&archive)
	for _, tx := range txs {
		if err := enc.Encode(tx); err != nil {
			return fmt.Errorf("encode transaction: %w", err)
		}
	}

	// 2. Scan the stream using Decoder.ReadRaw() and filter via zero-allocation Raw.Lookup
	// without decoding non-matching documents into Go structs.
	dec := bson.NewDecoder(bytes.NewReader(archive.Bytes()))
	var settled []LedgerTransaction
	for {
		raw, err := dec.ReadRaw()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read raw stream: %w", err)
		}
		statusVal, err := raw.Lookup("settlement", "status")
		if err != nil {
			continue
		}
		statusStr, err := statusVal.StringValue()
		if err == nil && statusStr == "settled" {
			var matched LedgerTransaction
			if err := bson.Unmarshal(raw, &matched); err != nil {
				return fmt.Errorf("unmarshal settled tx: %w", err)
			}
			settled = append(settled, matched)
		}
	}

	if len(settled) != 1 {
		return fmt.Errorf("expected 1 settled transaction, got %d", len(settled))
	}

	// 3. Emit Canonical and Relaxed Extended JSON v2 representations of the settled record.
	canonJSON, err := bson.MarshalExtJSON(settled[0], true)
	if err != nil {
		return err
	}
	relaxedJSON, err := bson.MarshalExtJSON(settled[0], false)
	if err != nil {
		return err
	}

	fmt.Fprintf(out, "Streamed %d BSON documents (%d bytes)\n", len(txs), archive.Len())
	fmt.Fprintf(out, "Matched settled ObjectID: %s (Decimal128=%s)\n", settled[0].ID.Hex(), settled[0].Amount.String())
	fmt.Fprintf(out, "Canonical ExtJSON: %s\n", canonJSON)
	fmt.Fprintf(out, "Relaxed ExtJSON:   %s\n", relaxedJSON)
	return nil
}

func main() {
	if err := RunShowcase(os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "bson-showcase error: %v\n", err)
		os.Exit(1)
	}
}
