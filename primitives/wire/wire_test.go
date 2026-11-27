package wire

import "testing"

func TestZeroCopyWireCodecAndSchemaCompatibility(t *testing.T) {
	// 1. Zero-Copy RGWR Binary Record Encoding & O(log F) Field Lookup
	frame := EncodeRecord(2, []FieldValue{
		{Tag: 30, Type: TypeString, String: "rawgo-zero-copy-payload"},
		{Tag: 10, Type: TypeUint64, Uint64: 987654321},
		{Tag: 20, Type: TypeFloat64, Float64: 3.14159265},
		{Tag: 40, Type: TypeBytes, Bytes: []byte{0xDE, 0xAD, 0xBE, 0xEF}},
	})

	view, err := OpenZeroCopyView(frame)
	if err != nil {
		t.Fatalf("OpenZeroCopyView failed: %v", err)
	}
	if view.SchemaVersion() != 2 {
		t.Fatalf("expected schema version 2, got %d", view.SchemaVersion())
	}
	u, err := view.GetUint64(10)
	if err != nil || u != 987654321 {
		t.Fatalf("GetUint64(10) mismatch: %d, %v", u, err)
	}
	s, err := view.GetString(30)
	if err != nil || s != "rawgo-zero-copy-payload" {
		t.Fatalf("GetString(30) mismatch: %q, %v", s, err)
	}
	b, err := view.GetBytes(40)
	if err != nil || len(b) != 4 || b[0] != 0xDE {
		t.Fatalf("GetBytes(40) mismatch: %x, %v", b, err)
	}

	// 2. Schema Evolution Compatibility Verifier
	v1 := Schema{
		Name:    "OrderPlaced",
		Version: 1,
		Fields: []FieldSpec{
			{Tag: 1, Name: "order_id", Type: TypeUint64, Required: true},
			{Tag: 2, Name: "customer", Type: TypeString, Required: false},
		},
		ReservedTags: []uint16{99},
	}
	v2Valid := Schema{
		Name:    "OrderPlaced",
		Version: 2,
		Fields: []FieldSpec{
			{Tag: 1, Name: "order_id", Type: TypeUint64, Required: true},
			{Tag: 2, Name: "customer", Type: TypeString, Required: false},
			{Tag: 3, Name: "region", Type: TypeString, Required: false},
		},
		ReservedTags: []uint16{99},
	}
	if issues := CheckCompatibility(v1, v2Valid); len(issues) != 0 {
		t.Fatalf("expected v2Valid to be compatible, got issues: %v", issues)
	}

	v2Broken := Schema{
		Name:    "OrderPlaced",
		Version: 2,
		Fields: []FieldSpec{
			{Tag: 1, Name: "order_id", Type: TypeString, Required: true}, // changed wire type!
			{Tag: 99, Name: "legacy", Type: TypeUint64},                  // reused reserved tag!
		},
	}
	if issues := CheckCompatibility(v1, v2Broken); len(issues) < 2 {
		t.Fatalf("expected >= 2 compatibility violations on v2Broken, got %v", issues)
	}
}
