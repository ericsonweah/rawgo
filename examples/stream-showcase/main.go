package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/primitives/stream"
)

func runStreamShowcase() (int, uint64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	dir, err := os.MkdirTemp("", "rawgo-stream-showcase-*")
	if err != nil {
		return 0, 0, err
	}
	defer os.RemoveAll(dir)

	b1, err := stream.OpenBroker(stream.BrokerOptions{
		DataDir:             dir,
		SyncPolicy:          stream.SyncGroupCommit,
		DefaultPartitions:   2,
		MaxDeliveryAttempts: 2,
	})
	if err != nil {
		return 0, 0, err
	}
	if _, err := b1.CreateTopic("orders.stream", 2); err != nil {
		_ = b1.Close()
		return 0, 0, err
	}
	st, err := b1.JoinGroup("cg-orders", "orders.stream", "consumer-1")
	if err != nil {
		_ = b1.Close()
		return 0, 0, err
	}

	// Publish 2 records atomically via PublishBatchContext + 4 concurrent records via group-commit PublishContext
	if _, err := b1.PublishBatchContext(ctx, []stream.PublishRequest{
		{Topic: "orders.stream", Key: "k-0", Value: []byte(`{"seq":0}`), ProducerID: "p-1", ProducerEpoch: 1, SequenceNumber: 1},
		{Topic: "orders.stream", Key: "k-1", Value: []byte(`{"seq":1}`), ProducerID: "p-1", ProducerEpoch: 1, SequenceNumber: 2},
	}); err != nil {
		_ = b1.Close()
		return 0, 0, err
	}

	var wg sync.WaitGroup
	errCh := make(chan error, 4)
	for i := 2; i < 6; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, pErr := b1.PublishContext(ctx, stream.PublishRequest{
				Topic:          "orders.stream",
				Key:            fmt.Sprintf("k-%d", i),
				Value:          []byte(fmt.Sprintf(`{"seq":%d}`, i)),
				ProducerID:     fmt.Sprintf("p-conc-%d", i),
				ProducerEpoch:  1,
				SequenceNumber: 1,
			})
			errCh <- pErr
		}()
	}
	wg.Wait()
	close(errCh)
	for pErr := range errCh {
		if pErr != nil {
			_ = b1.Close()
			return 0, 0, pErr
		}
	}

	// Stage an uncommitted transaction before closing to prove crash recovery rolls it back on reopen.
	_ = b1.BeginTransaction("tx-uncommitted-crash", "p-tx", 1)
	_, _ = b1.PublishContext(ctx, stream.PublishRequest{
		Topic:         "orders.stream",
		Key:           "k-uncommitted",
		Value:         []byte(`{"uncommitted":true}`),
		ProducerID:    "p-tx",
		ProducerEpoch: 1,
		TransactionID: "tx-uncommitted-crash",
	})
	if err := b1.Close(); err != nil {
		return 0, 0, err
	}

	var cliOut, cliErr bytes.Buffer
	if code := stream.RunCLI(ctx, []string{"inspect", "--dir", dir, "--json"}, &cliOut, &cliErr); code != 0 || !strings.Contains(cliOut.String(), `"orders.stream"`) {
		return 0, 0, fmt.Errorf("stream.RunCLI inspect failed: code=%d err=%s", code, cliErr.String())
	}

	b2, err := stream.OpenBroker(stream.BrokerOptions{
		DataDir:             dir,
		SyncPolicy:          stream.SyncGroupCommit,
		DefaultPartitions:   2,
		MaxDeliveryAttempts: 2,
	})
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = b2.Close() }()

	recs, err := b2.PollContext(ctx, "cg-orders", "consumer-1", 10, 100*time.Millisecond, stream.IsolationReadCommitted)
	if err != nil {
		return 0, 0, err
	}
	if b2.Stats().WAL.RecoveredAbortedTransactions != 1 {
		return 0, 0, fmt.Errorf("expected 1 uncommitted transaction rolled back on reopen, got %d", b2.Stats().WAL.RecoveredAbortedTransactions)
	}
	return len(recs), st.GenerationID, nil
}

func main() {
	n, gen, err := runStreamShowcase()
	if err != nil {
		panic(err)
	}
	fmt.Printf("Stream showcase ok: polled=%d generation=%d\n", n, gen)
}
