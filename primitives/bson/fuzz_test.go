package bson_test

import (
	"bytes"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/bson"
)

func FuzzRawValidateAndDecode(f *testing.F) {
	seedDoc, _ := bson.Marshal(bson.D{
		{Key: "_id", Value: bson.NewObjectID()},
		{Key: "name", Value: "fuzz-seed"},
		{Key: "count", Value: int32(42)},
		{Key: "amount", Value: bson.MustParseDecimal128("19.99")},
		{Key: "tags", Value: bson.A{"a", "b"}},
		{Key: "bin_old", Value: bson.Binary{Subtype: bson.SubtypeBinaryOld, Data: []byte("abc")}},
	})
	f.Add(seedDoc)
	f.Add([]byte{0x05, 0x00, 0x00, 0x00, 0x00})
	f.Add([]byte{0x10, 0x00, 0x00, 0x00, 0x08, 'b', 0x00, 0x02, 0x00})

	lim := bson.Limits{
		MaxDocumentSize:    64 * 1024,
		MaxDepth:           32,
		MaxElements:        512,
		MaxAllocationBytes: 64 * 1024,
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		// ValidateWithLimits must NEVER panic on arbitrary untrusted bytes.
		err := bson.Raw(data).ValidateWithLimits(lim)
		var d bson.D
		uErr := bson.UnmarshalWithLimits(data, &d, lim)
		if (err == nil) != (uErr == nil) {
			t.Fatalf("ValidateWithLimits err=%v disagreed with UnmarshalWithLimits err=%v", err, uErr)
		}
		if err == nil {
			// Every validated document must convert to Canonical Extended JSON and re-marshal cleanly.
			ejson, err := bson.Raw(data).ToExtJSON(true)
			if err != nil {
				t.Fatalf("valid Raw failed ToExtJSON: %v", err)
			}
			rtRaw, err := bson.ParseExtJSONToRawWithLimits(ejson, true, lim)
			if err != nil {
				t.Fatalf("Canonical ExtJSON failed ParseExtJSONToRaw: %v\nejson=%s", err, ejson)
			}
			// Re-marshaling decoded D must also succeed.
			if _, err := bson.MarshalWithOptions(d, lim, nil); err != nil {
				t.Fatalf("MarshalWithOptions(decoded D) failed: %v", err)
			}
			_ = rtRaw
		}
	})
}

func FuzzDecimal128ParseAndWire(f *testing.F) {
	for _, s := range []string{"0", "-0", "123.456", "-9.999999999999999999999999999999999E+6144", "1E-6176", "NaN", "Infinity", "-Infinity"} {
		f.Add(s, make([]byte, 16))
	}

	f.Fuzz(func(t *testing.T, input string, raw16 []byte) {
		if d, err := bson.ParseDecimal128(input); err == nil {
			str := d.String()
			d2, err := bson.ParseDecimal128(str)
			if err != nil {
				t.Fatalf("Decimal128.String() %q failed re-parse: %v", str, err)
			}
			if d2.String() != str {
				t.Fatalf("Decimal128 canonical string unstable: %q vs %q", str, d2.String())
			}
		}
		if len(raw16) >= 16 {
			var wb [16]byte
			copy(wb[:], raw16[:16])
			d := bson.Decimal128FromWireBytes(wb)
			s := d.String() // Must never panic on any 128-bit pattern!
			if _, err := bson.ParseDecimal128(s); err != nil {
				t.Fatalf("arbitrary 128-bit Decimal128 formatted as %q which failed ParseDecimal128: %v", s, err)
			}
		}
	})
}

func FuzzExtJSONParse(f *testing.F) {
	f.Add([]byte(`{"_id":{"$oid":"507f1f77bcf86cd799439011"},"n":{"$numberInt":"7"},"d":{"$numberDecimal":"1.25"}}`))
	f.Add([]byte(`{"arr":[1,2.5,true,null,{"$date":"2026-11-03T00:00:00Z"}]}`))

	lim := bson.Limits{
		MaxDocumentSize:    64 * 1024,
		MaxDepth:           24,
		MaxElements:        256,
		MaxAllocationBytes: 64 * 1024,
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		raw, err := bson.ParseExtJSONToRawWithLimits(data, true, lim)
		if err != nil {
			return
		}
		if err := raw.ValidateWithLimits(lim); err != nil {
			t.Fatalf("ParseExtJSONToRaw produced invalid BSON: %v", err)
		}
		canon, err := raw.ToExtJSON(true)
		if err != nil {
			t.Fatalf("ToExtJSON failed: %v", err)
		}
		raw2, err := bson.ParseExtJSONToRawWithLimits(canon, true, lim)
		if err != nil {
			t.Fatalf("second ParseExtJSONToRaw failed: %v", err)
		}
		if !bytes.Equal(raw, raw2) {
			t.Fatalf("Canonical ExtJSON idempotence mismatch:\nraw1=%x\nraw2=%x", raw, raw2)
		}
	})
}
