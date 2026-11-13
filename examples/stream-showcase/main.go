package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/stream"
)

func runStreamShowcase() (int, uint64, error) {
	b := stream.NewBroker(stream.BrokerOptions{DefaultPartitions: 2, MaxDeliveryAttempts: 2})
	if _, err := b.CreateTopic("orders.stream", 2); err != nil {
		return 0, 0, err
	}
	st, err := b.JoinGroup("cg-orders", "orders.stream", "consumer-1")
	if err != nil {
		return 0, 0, err
	}
	for i := 0; i < 6; i++ {
		if _, err := b.Publish(stream.PublishRequest{
			Topic:          "orders.stream",
			Key:            fmt.Sprintf("k-%d", i),
			Value:          []byte(fmt.Sprintf(`{"seq":%d}`, i)),
			ProducerID:     "p-1",
			ProducerEpoch:  1,
			SequenceNumber: uint64(i + 1),
		}); err != nil {
			return 0, 0, err
		}
	}
	recs, err := b.Poll("cg-orders", "consumer-1", 10, stream.IsolationReadCommitted)
	if err != nil {
		return 0, 0, err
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
