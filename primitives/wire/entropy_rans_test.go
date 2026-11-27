package wire

import (
	"strings"
	"testing"
)

func TestEncodeCompressedRecordRANSInWire(t *testing.T) {
	fields := []FieldValue{
		{Tag: 1, Type: TypeUint64, Uint64: 9001},
		{Tag: 2, Type: TypeString, String: strings.Repeat("rawgo-rans-compressed-wire-field-", 16)},
	}
	comp := EncodeCompressedRecord(1, fields)
	view, err := OpenCompressedZeroCopyView(comp)
	if err != nil {
		t.Fatalf("OpenCompressedZeroCopyView failed: %v", err)
	}
	v1, err := view.GetUint64(1)
	if err != nil || v1 != 9001 {
		t.Fatalf("expected tag 1 = 9001, got %d (%v)", v1, err)
	}
}
