package stream

import (
	"errors"
	"testing"
)

func TestStreamBrokerPartitionsIdempotentTransactionalProducersCooperativeStickyGroupsAndDLQ(t *testing.T) {
	broker := NewBroker(BrokerOptions{
		DefaultPartitions:   4,
		MaxDeliveryAttempts: 2,
	})

	if _, err := broker.CreateTopic("payments.events", 4); err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}

	// 1. Idempotent Producer deduplication & epoch fencing
	if err := broker.RegisterProducerEpoch("prod-1", 1); err != nil {
		t.Fatalf("RegisterProducerEpoch: %v", err)
	}
	p0 := 0
	ack1, err := broker.Publish(PublishRequest{
		Topic:          "payments.events",
		Partition:      &p0,
		Key:            "ord-100",
		Value:          []byte(`{"order":"ord-100","amount":250}`),
		ProducerID:     "prod-1",
		ProducerEpoch:  1,
		SequenceNumber: 1,
	})
	if err != nil || ack1.Deduplicated || ack1.Offset != 0 {
		t.Fatalf("unexpected first publish ack: %+v err=%v", ack1, err)
	}
	// Retry exact same sequence number -> deduplicated with same offset!
	ackDup, err := broker.Publish(PublishRequest{
		Topic:          "payments.events",
		Partition:      &p0,
		Key:            "ord-100",
		Value:          []byte(`{"order":"ord-100","amount":250}`),
		ProducerID:     "prod-1",
		ProducerEpoch:  1,
		SequenceNumber: 1,
	})
	if err != nil || !ackDup.Deduplicated || ackDup.Offset != ack1.Offset {
		t.Fatalf("expected deduplicated publish at offset 0, got %+v err=%v", ackDup, err)
	}
	// Bump epoch to 2 and verify epoch 1 is fenced
	if err := broker.RegisterProducerEpoch("prod-1", 2); err != nil {
		t.Fatalf("RegisterProducerEpoch 2: %v", err)
	}
	_, err = broker.Publish(PublishRequest{
		Topic:          "payments.events",
		Partition:      &p0,
		Value:          []byte(`stale`),
		ProducerID:     "prod-1",
		ProducerEpoch:  1,
		SequenceNumber: 2,
	})
	if !errors.Is(err, ErrFencedProducerEpoch) {
		t.Fatalf("expected ErrFencedProducerEpoch, got %v", err)
	}

	// 2. Cooperative Sticky Consumer Group rebalancing
	st1, err := broker.JoinGroup("cg-billing", "payments.events", "worker-a")
	if err != nil || len(st1.Assignments["worker-a"]) != 4 {
		t.Fatalf("expected worker-a to own all 4 partitions initially, got %+v err=%v", st1, err)
	}
	st2, err := broker.JoinGroup("cg-billing", "payments.events", "worker-b")
	if err != nil || len(st2.Assignments["worker-a"]) != 2 || len(st2.Assignments["worker-b"]) != 2 {
		t.Fatalf("expected 2/2 sticky split across worker-a and worker-b, got %+v err=%v", st2, err)
	}

	// 3. Transactional Producer with ReadCommitted isolation & Abort/Commit
	if err := broker.BeginTransaction("tx-abort-1", "prod-tx", 1); err != nil {
		t.Fatalf("BeginTransaction abort: %v", err)
	}
	_, err = broker.Publish(PublishRequest{
		Topic:         "payments.events",
		Partition:     &p0,
		Value:         []byte(`{"aborted":true}`),
		ProducerID:    "prod-tx",
		ProducerEpoch: 1,
		TransactionID: "tx-abort-1",
	})
	if err != nil {
		t.Fatalf("Publish in tx-abort-1: %v", err)
	}
	if err := broker.AbortTransaction("tx-abort-1"); err != nil {
		t.Fatalf("AbortTransaction: %v", err)
	}

	if err := broker.BeginTransaction("tx-commit-2", "prod-tx", 1); err != nil {
		t.Fatalf("BeginTransaction commit: %v", err)
	}
	_, err = broker.Publish(PublishRequest{
		Topic:         "payments.events",
		Partition:     &p0,
		Value:         []byte(`{"committed":true}`),
		ProducerID:    "prod-tx",
		ProducerEpoch: 1,
		TransactionID: "tx-commit-2",
	})
	if err != nil {
		t.Fatalf("Publish in tx-commit-2: %v", err)
	}
	// Before commit, ReadCommitted poll should only see offset 0 (not the aborted or in-flight records)
	ownerP0 := st2.PartitionOwners[0]
	recsBefore, err := broker.Poll("cg-billing", ownerP0, 10, IsolationReadCommitted)
	if err != nil || len(recsBefore) != 1 {
		t.Fatalf("expected 1 ReadCommitted record before tx commit, got %d (err=%v)", len(recsBefore), err)
	}

	// Commit transaction atomically with offset advance for offset 0 -> 1
	if err := broker.CommitTransactionWithOffsets("tx-commit-2", "cg-billing", st2.GenerationID, map[int]int64{0: 1}); err != nil {
		t.Fatalf("CommitTransactionWithOffsets: %v", err)
	}

	// Now polling with ReadCommitted skips offset 0 (committed offset=1) and offset 1 (aborted) and returns offset 2 (committed)!
	recsAfter, err := broker.Poll("cg-billing", ownerP0, 10, IsolationReadCommitted)
	if err != nil || len(recsAfter) != 1 || recsAfter[0].Offset != 2 {
		t.Fatalf("expected ReadCommitted record at offset 2, got %+v err=%v", recsAfter, err)
	}

	// 4. Dead-Letter Queue (DLQ) routing after MaxDeliveryAttempts=2 NACKs and ReplayDeadLetter
	routed1, _, err := broker.NackRecord("cg-billing", ownerP0, 0, 2, "downstream timeout")
	if err != nil || routed1 {
		t.Fatalf("expected first NACK not yet routed to DLQ, got routed=%v err=%v", routed1, err)
	}
	routed2, dlqRec, err := broker.NackRecord("cg-billing", ownerP0, 0, 2, "downstream timeout")
	if err != nil || !routed2 || dlqRec == nil || dlqRec.Topic != "payments.events.dlq" {
		t.Fatalf("expected second NACK to route to payments.events.dlq, got routed=%v rec=%+v err=%v", routed2, dlqRec, err)
	}

	replayedAck, err := broker.ReplayDeadLetter("payments.events", 0)
	if err != nil || replayedAck.Topic != "payments.events" {
		t.Fatalf("ReplayDeadLetter failed: ack=%+v err=%v", replayedAck, err)
	}
}
