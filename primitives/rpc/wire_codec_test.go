package rpc

import "testing"

func TestZeroCopyRPCEnvelope(t *testing.T) {
	frame := EncodeZeroCopyEnvelope(77, 3, "Orders.Create", []byte{1, 2, 3, 4})
	callID, ver, method, payload, err := PeekZeroCopyEnvelope(frame)
	if err != nil || callID != 77 || ver != 3 || method != "Orders.Create" || len(payload) != 4 {
		t.Fatalf("unexpected zero-copy RPC envelope: id=%d ver=%d method=%q payload=%v err=%v", callID, ver, method, payload, err)
	}
}
