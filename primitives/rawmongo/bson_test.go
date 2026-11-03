package rawmongo

import (
	"bytes"
	"errors"
	"io"
	"math/big"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestBSONAllTypesRoundTrip(t *testing.T) {
	oid := NewObjectID()
	dec, err := ParseDecimal128("12345.67890123456789")
	if err != nil {
		t.Fatalf("ParseDecimal128: %v", err)
	}
	u, err := ParseUUID("550e8400-e29b-41d4-a716-446655440000")
	if err != nil {
		t.Fatalf("ParseUUID: %v", err)
	}
	now := time.Date(2026, 3, 29, 12, 34, 56, 789_000_000, time.UTC)
	dt, err := NewDateTimeFromTime(now)
	if err != nil {
		t.Fatalf("NewDateTimeFromTime: %v", err)
	}

	doc := D{
		{Key: "double", Value: float64(3.141592653589793)},
		{Key: "string", Value: "RawMongo zero-dependency BSON 1.1"},
		{Key: "subdoc", Value: D{{Key: "nested", Value: int32(42)}}},
		{Key: "array", Value: A{"alpha", int32(7), true}},
		{Key: "bin_generic", Value: Binary{Subtype: SubtypeGeneric, Data: []byte{0xde, 0xad, 0xbe, 0xef}}},
		{Key: "bin_old", Value: Binary{Subtype: SubtypeBinaryOld, Data: []byte("legacy-binary-payload")}},
		{Key: "uuid", Value: u},
		{Key: "undefined", Value: Undefined{}},
		{Key: "oid", Value: oid},
		{Key: "bool_t", Value: true},
		{Key: "bool_f", Value: false},
		{Key: "datetime", Value: dt},
		{Key: "null", Value: Null{}},
		{Key: "regex", Value: Regex{Pattern: "^rawgo.*", Options: "im"}},
		{Key: "dbptr", Value: DBPointer{DB: "app.users", Pointer: oid}},
		{Key: "js", Value: JavaScript("function() { return 1; }")},
		{Key: "symbol", Value: Symbol("sym_token")},
		{Key: "cws", Value: CodeWithScope{Code: "function(x){return x+n;}", Scope: D{{Key: "n", Value: int32(10)}}}},
		{Key: "int32", Value: int32(-123456)},
		{Key: "timestamp", Value: Timestamp{T: 1711715696, I: 9}},
		{Key: "int64", Value: int64(9007199254740993)},
		{Key: "dec128", Value: dec},
		{Key: "minkey", Value: MinKey{}},
		{Key: "maxkey", Value: MaxKey{}},
	}

	wire, err := Marshal(doc)
	if err != nil {
		t.Fatalf("Marshal all BSON types: %v", err)
	}
	raw := Raw(wire)
	if err := raw.Validate(); err != nil {
		t.Fatalf("Raw.Validate: %v", err)
	}

	// Zero-copy nested Lookup check
	nestedRV, err := raw.Lookup("subdoc", "nested")
	if err != nil {
		t.Fatalf("Raw.Lookup(subdoc, nested): %v", err)
	}
	if v, ok := nestedRV.Int32OK(); !ok || v != 42 {
		t.Fatalf("expected nested int32=42, got %v (ok=%v)", v, ok)
	}

	var decoded D
	if err := Unmarshal(wire, &decoded); err != nil {
		t.Fatalf("Unmarshal to D: %v", err)
	}
	if len(decoded) != len(doc) {
		t.Fatalf("expected %d elements, got %d", len(doc), len(decoded))
	}

	// Verify Extended JSON v2 Canonical and Relaxed round-trip
	canonBytes, err := MarshalExtJSON(doc, true)
	if err != nil {
		t.Fatalf("MarshalExtJSON canonical: %v", err)
	}
	var fromCanon D
	if err := UnmarshalExtJSON(canonBytes, true, &fromCanon); err != nil {
		t.Fatalf("UnmarshalExtJSON canonical: %v", err)
	}
	rewire, err := Marshal(fromCanon)
	if err != nil {
		t.Fatalf("re-Marshal from canonical ExtJSON: %v", err)
	}
	if !bytes.Equal(wire, rewire) {
		t.Fatalf("canonical ExtJSON round-trip altered wire bytes")
	}

	relaxedBytes, err := MarshalExtJSON(doc, false)
	if err != nil {
		t.Fatalf("MarshalExtJSON relaxed: %v", err)
	}
	if !strings.Contains(string(relaxedBytes), `"nested":42`) {
		t.Fatalf("expected relaxed ExtJSON to format int32 as native number, got %s", string(relaxedBytes))
	}
}

func TestBSONDecimal128AndObjectID(t *testing.T) {
	t.Run("ObjectID", func(t *testing.T) {
		ts := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
		id := NewObjectIDFromTimestamp(ts)
		if id.IsZero() {
			t.Fatal("expected non-zero ObjectID")
		}
		if !id.Timestamp().Equal(ts) {
			t.Fatalf("expected timestamp %v, got %v", ts, id.Timestamp())
		}
		parsed, err := ObjectIDFromHex(id.Hex())
		if err != nil || parsed != id {
			t.Fatalf("ObjectIDFromHex round-trip failed: %v", err)
		}
		if _, err := ObjectIDFromHex("invalid-hex"); err == nil {
			t.Fatal("expected error for invalid ObjectID hex")
		}
	})

	t.Run("Decimal128Vectors", func(t *testing.T) {
		vectors := []string{
			"0",
			"-0",
			"1",
			"-1",
			"0.0000001",
			"3.141592653589793238462643383279502",
			"1E+6000",
			"-9.999999999999999999999999999999999E-6143",
			"Infinity",
			"-Infinity",
			"NaN",
		}
		for _, vec := range vectors {
			d, err := ParseDecimal128(vec)
			if err != nil {
				t.Fatalf("ParseDecimal128(%q): %v", vec, err)
			}
			s := d.String()
			d2, err := ParseDecimal128(s)
			if err != nil {
				t.Fatalf("re-parse Decimal128(%q -> %q): %v", vec, s, err)
			}
			if d.WireBytes() != d2.WireBytes() {
				t.Fatalf("Decimal128 wire mismatch for %q: %x vs %x", vec, d.WireBytes(), d2.WireBytes())
			}
		}

		fromBig, err := Decimal128FromBigInt(big.NewInt(12575), -2)
		if err != nil {
			t.Fatalf("Decimal128FromBigInt: %v", err)
		}
		if fromBig.String() != "125.75" {
			t.Fatalf("expected 125.75, got %s", fromBig.String())
		}
	})
}

func TestBSONSecurityLimitsAndMalformedRejection(t *testing.T) {
	// 1. Invalid boolean value 0x02
	badBool := []byte{
		0x09, 0x00, 0x00, 0x00,
		byte(TypeBoolean), 'b', 0x00, 0x02,
		0x00,
	}
	if err := Raw(badBool).Validate(); !errors.Is(err, ErrInvalidBoolean) {
		t.Fatalf("expected ErrInvalidBoolean, got %v", err)
	}

	// 2. Duplicate key rejection when RejectDuplicateKeys is enabled
	dupDoc, err := Marshal(D{{Key: "k", Value: int32(1)}, {Key: "k", Value: int32(2)}})
	if err != nil {
		t.Fatal(err)
	}
	strictLim := DefaultLimits()
	strictLim.RejectDuplicateKeys = true
	if err := Raw(dupDoc).ValidateWithLimits(strictLim); !errors.Is(err, ErrDuplicateKey) {
		t.Fatalf("expected ErrDuplicateKey, got %v", err)
	}

	// 3. Numeric overflow rejection when unmarshaling int64 into int8
	type smallInt struct {
		V int8 `bson:"v"`
	}
	bigWire, _ := Marshal(D{{Key: "v", Value: int64(500)}})
	var target smallInt
	if err := Unmarshal(bigWire, &target); !errors.Is(err, ErrIntegerOverflow) {
		t.Fatalf("expected ErrIntegerOverflow, got %v", err)
	}

	// 4. Negative to unsigned rejection
	type unsignedHolder struct {
		U uint32 `bson:"u"`
	}
	negWire, _ := Marshal(D{{Key: "u", Value: int32(-5)}})
	var uTarget unsignedHolder
	if err := Unmarshal(negWire, &uTarget); !errors.Is(err, ErrIntegerOverflow) {
		t.Fatalf("expected ErrIntegerOverflow on negative to uint32, got %v", err)
	}
}

func TestBSONRawBuilderAndStreaming(t *testing.T) {
	rb := NewRawBuilder(nil)
	rb.AppendString("service", "billing").
		AppendInt32("attempt", 3).
		BeginDocument("meta").
		AppendBool("retryable", true).
		EndDocument().
		BeginArray("tags").
		AppendString("", "critical").
		AppendString("", "eu-west").
		EndArray()

	raw, err := rb.Finish()
	if err != nil {
		t.Fatalf("RawBuilder.Finish: %v", err)
	}
	if err := raw.Validate(); err != nil {
		t.Fatalf("Validate built raw: %v", err)
	}

	// Stream multiple documents via Encoder and read back via Decoder
	var buf bytes.Buffer
	enc := NewEncoder(&buf)
	for i := 0; i < 3; i++ {
		if err := enc.Encode(raw); err != nil {
			t.Fatalf("Encoder.Encode: %v", err)
		}
	}
	dec := NewDecoder(&buf)
	count := 0
	for {
		var m M
		err := dec.Decode(&m)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("Decoder.Decode: %v", err)
		}
		if m["service"] != "billing" {
			t.Fatalf("unexpected service=%v", m["service"])
		}
		count++
	}
	if count != 3 {
		t.Fatalf("expected 3 streamed documents, got %d", count)
	}
}

func TestBSONCustomRegistryCodec(t *testing.T) {
	type CustomMoney int64
	reg := NewRegistry()
	reg.RegisterTypeCodec(reflect.TypeOf(CustomMoney(0)), ValueCodecFuncs{
		Encode: func(_ EncodeContext, val reflect.Value) (Type, []byte, error) {
			rb := NewRawBuilder(nil)
			rb.AppendInt64("cents", val.Int())
			raw, err := rb.Finish()
			return TypeEmbeddedDoc, raw, err
		},
		Decode: func(_ DecodeContext, rv RawValue, dst reflect.Value) error {
			doc := rv.Document()
			cRV, err := doc.Lookup("cents")
			if err != nil {
				return err
			}
			v, err := cRV.AsInt64()
			if err != nil {
				return err
			}
			dst.SetInt(v)
			return nil
		},
	})

	type Invoice struct {
		Total CustomMoney `bson:"total"`
	}
	wire, err := MarshalWithOptions(Invoice{Total: 9995}, DefaultLimits(), reg)
	if err != nil {
		t.Fatalf("MarshalWithOptions custom codec: %v", err)
	}
	var decoded Invoice
	if err := UnmarshalWithOptions(wire, &decoded, DefaultLimits(), reg); err != nil {
		t.Fatalf("UnmarshalWithOptions custom codec: %v", err)
	}
	if decoded.Total != 9995 {
		t.Fatalf("expected 9995, got %d", decoded.Total)
	}
}
