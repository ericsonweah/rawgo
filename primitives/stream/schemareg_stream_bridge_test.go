package stream

import (
	"testing"
)

func TestPublishCDCWireEnvelopeIdempotentLSNDeduplication(t *testing.T) {
	b := NewBroker()

	wireFrame := []byte{0x00, 0x00, 0x00, 0x00, 0x03, '{', '"', 'i', 'd', '"', ':', '1', '}'}
	ack1, err := b.PublishCDCWireEnvelope("cdc.orders.v3", "ord-1", 42, "tx-1", 3, 3, wireFrame)
	if err != nil {
		t.Fatalf("PublishCDCWireEnvelope first call: %v", err)
	}
	if ack1.Deduplicated {
		t.Fatalf("expected Deduplicated=false on first publish")
	}

	// Replaying the same LSN 42 must be deduplicated by the Broker
	ack2, err := b.PublishCDCWireEnvelope("cdc.orders.v3", "ord-1", 42, "tx-1", 3, 3, wireFrame)
	if err != nil {
		t.Fatalf("PublishCDCWireEnvelope replay call: %v", err)
	}
	if !ack2.Deduplicated || ack2.Offset != ack1.Offset {
		t.Fatalf("expected Deduplicated=true with identical offset %d, got %+v", ack1.Offset, ack2)
	}
}
