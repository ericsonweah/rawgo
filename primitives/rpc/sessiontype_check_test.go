package rpc

import "testing"

func TestVerifyRPCSessionDualityInRPC(t *testing.T) {
	rep := VerifyRPCSessionDuality(
		[]RPCSessionStep{
			{Direction: "!", MethodLabel: "OpenStream", PayloadType: "StreamInit"},
			{Direction: "?", MethodLabel: "StreamAck", PayloadType: "StreamReady"},
		},
		[]RPCSessionStep{
			{Direction: "?", MethodLabel: "OpenStream", PayloadType: "StreamInit"},
			{Direction: "!", MethodLabel: "StreamAck", PayloadType: "StreamReady"},
		},
	)
	if !rep.IsDual || rep.StepsVerified != 2 {
		t.Fatalf("expected dual RPC session protocol, got %+v", rep)
	}
}
