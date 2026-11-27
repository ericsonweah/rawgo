package rawudp

import (
	"bytes"
	"testing"
)

func TestFountainCastLossyDatagramRecoveryInUDP(t *testing.T) {
	payload := []byte("UDP-FountainCast-ZeroDependency-Multicast-Erasure-Recovery!")
	tx, err := NewFountainCastTransceiver(payload, 12)
	if err != nil {
		t.Fatalf("NewFountainCastTransceiver failed: %v", err)
	}
	var received []FountainDatagram
	for seq := uint64(1); seq <= 25; seq++ {
		if seq == 2 || seq == 4 {
			continue // Drop two systematic datagrams
		}
		received = append(received, tx.EmitDatagram(seq))
	}
	recovered, err := DecodeFountainDatagrams(tx.K, tx.BlockSize, tx.OrigLen, received)
	if err != nil {
		t.Fatalf("DecodeFountainDatagrams failed: %v", err)
	}
	if !bytes.Equal(recovered, payload) {
		t.Fatalf("expected %q, got %q", string(payload), string(recovered))
	}
}
