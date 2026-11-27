package stream

import (
	"fmt"
	"strconv"
	"strings"
)

// PublishCDCWireEnvelope publishes a schema-framed CDC outbox message to topic with idempotent LSN deduplication.
func (b *Broker) PublishCDCWireEnvelope(topic, key string, lsn uint64, txID string, schemaID uint32, schemaVersion int, wireFrame []byte) (PublishAck, error) {
	topic = strings.TrimSpace(topic)
	if topic == "" {
		topic = "cdc.default"
	}
	if _, err := b.CreateTopic(topic, 0); err != nil {
		return PublishAck{}, err
	}
	return b.Publish(PublishRequest{
		Topic:          topic,
		Key:            key,
		Value:          wireFrame,
		ProducerID:     "cdc-outbox:" + topic,
		ProducerEpoch:  1,
		SequenceNumber: lsn,
		Headers: map[string]string{
			"x-rawgo-schema-id":      strconv.FormatUint(uint64(schemaID), 10),
			"x-rawgo-schema-version": strconv.Itoa(schemaVersion),
			"x-rawgo-cdc-lsn":        strconv.FormatUint(lsn, 10),
			"x-rawgo-cdc-txid":       fmt.Sprintf("%s", txID),
		},
	})
}
