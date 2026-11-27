package bson_test

import (
	"bytes"
	"encoding/gob"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/bson"
)

type BenchOrder struct {
	ID        bson.ObjectID   `bson:"_id" json:"_id"`
	Customer  string          `bson:"customer" json:"customer"`
	Status    string          `bson:"status" json:"status"`
	Items     int32           `bson:"items" json:"items"`
	Total     bson.Decimal128 `bson:"total" json:"total"`
	Active    bool            `bson:"active" json:"active"`
	CreatedAt time.Time       `bson:"created_at" json:"created_at"`
	Tags      []string        `bson:"tags" json:"tags"`
}

func sampleBenchOrder() BenchOrder {
	return BenchOrder{
		ID:        bson.MustObjectIDFromHex("507f1f77bcf86cd799439011"),
		Customer:  "enterprise-acct-9942",
		Status:    "settled",
		Items:     12,
		Total:     bson.MustParseDecimal128("14999.95"),
		Active:    true,
		CreatedAt: time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC),
		Tags:      []string{"priority", "verified", "us-west"},
	}
}

func BenchmarkSmallDocumentMarshal(b *testing.B) {
	doc := bson.D{
		{Key: "_id", Value: bson.MustObjectIDFromHex("507f1f77bcf86cd799439011")},
		{Key: "ok", Value: int32(1)},
		{Key: "host", Value: "node-01"},
	}
	var scratch []byte
	b.Run("Marshal", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			out, err := bson.Marshal(doc)
			if err != nil {
				b.Fatal(err)
			}
			b.SetBytes(int64(len(out)))
		}
	})
	b.Run("MarshalAppendReuse", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			var err error
			scratch, err = bson.MarshalAppend(scratch[:0], doc)
			if err != nil {
				b.Fatal(err)
			}
			b.SetBytes(int64(len(scratch)))
		}
	})
}

func BenchmarkStructVsStdlibJSONAndGob(b *testing.B) {
	order := sampleBenchOrder()
	bsonBytes, _ := bson.Marshal(order)
	jsonBytes, _ := json.Marshal(order)
	var gobBuf bytes.Buffer
	_ = gob.NewEncoder(&gobBuf).Encode(order)
	gobBytes := gobBuf.Bytes()

	b.Run("RawGoBSON_MarshalStruct", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(bsonBytes)))
		for i := 0; i < b.N; i++ {
			if _, err := bson.Marshal(order); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("RawGoBSON_MarshalAppendStruct", func(b *testing.B) {
		var dst []byte
		b.ReportAllocs()
		b.SetBytes(int64(len(bsonBytes)))
		for i := 0; i < b.N; i++ {
			var err error
			dst, err = bson.MarshalAppend(dst[:0], order)
			if err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("StdlibJSON_MarshalStruct", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(jsonBytes)))
		for i := 0; i < b.N; i++ {
			if _, err := json.Marshal(order); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("StdlibGob_MarshalStruct", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(gobBytes)))
		for i := 0; i < b.N; i++ {
			var buf bytes.Buffer
			if err := gob.NewEncoder(&buf).Encode(order); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("RawGoBSON_UnmarshalStruct", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(bsonBytes)))
		for i := 0; i < b.N; i++ {
			var dst BenchOrder
			if err := bson.Unmarshal(bsonBytes, &dst); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("StdlibJSON_UnmarshalStruct", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(jsonBytes)))
		for i := 0; i < b.N; i++ {
			var dst BenchOrder
			if err := json.Unmarshal(jsonBytes, &dst); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkWorkloadProfiles(b *testing.B) {
	// 1. Large document (~64 KiB mixed elements)
	largeD := make(bson.D, 0, 200)
	for i := 0; i < 200; i++ {
		largeD = append(largeD, bson.E{
			Key: "entry_" + strings.Repeat("x", 8),
			Value: bson.D{
				{Key: "idx", Value: int32(i)},
				{Key: "text", Value: strings.Repeat("payload-segment-", 14)},
				{Key: "score", Value: float64(i) * 1.25},
			},
		})
	}
	largeWire, _ := bson.Marshal(largeD)

	// 2. Deeply nested document (32 levels)
	deepD := bson.D{{Key: "target", Value: int64(777)}}
	for i := 0; i < 31; i++ {
		deepD = bson.D{{Key: "lvl", Value: deepD}}
	}
	deepWire, _ := bson.Marshal(deepD)

	// 3. Numeric-heavy document
	numD := make(bson.D, 64)
	for i := range numD {
		if i%3 == 0 {
			numD[i] = bson.E{Key: "d", Value: bson.Decimal128FromInt64(int64(i * 100))}
		} else if i%2 == 0 {
			numD[i] = bson.E{Key: "i", Value: int64(i * 999999)}
		} else {
			numD[i] = bson.E{Key: "f", Value: float64(i) * 0.125}
		}
	}
	numWire, _ := bson.Marshal(numD)

	// 4. String-heavy document
	strD := make(bson.D, 50)
	for i := range strD {
		strD[i] = bson.E{Key: "field", Value: "RawGo zero-dependency UTF-8 BSON benchmark payload string"}
	}
	strWire, _ := bson.Marshal(strD)

	// 5. Binary-heavy document (64 KiB binary chunk)
	binD := bson.D{
		{Key: "_id", Value: bson.NewObjectID()},
		{Key: "chunk", Value: bson.Binary{Subtype: bson.SubtypeGeneric, Data: bytes.Repeat([]byte{0x5A}, 64*1024)}},
	}
	binWire, _ := bson.Marshal(binD)

	// 6. Map-based document
	mapDoc := bson.M{
		"service": "gateway",
		"Port":    int32(8443),
		"tls":     true,
		"rate":    float64(99.95),
	}

	b.Run("LargeDoc_Validate", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(largeWire)))
		for i := 0; i < b.N; i++ {
			if err := bson.Raw(largeWire).Validate(); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("DeepNested32_LookupLeaf", func(b *testing.B) {
		path := make([]string, 32)
		for i := 0; i < 31; i++ {
			path[i] = "lvl"
		}
		path[31] = "target"
		raw := bson.Raw(deepWire)
		b.ReportAllocs()
		b.SetBytes(int64(len(deepWire)))
		for i := 0; i < b.N; i++ {
			rv, err := raw.Lookup(path...)
			if err != nil {
				b.Fatal(err)
			}
			if v, _ := rv.Int64(); v != 777 {
				b.Fatal(v)
			}
		}
	})
	b.Run("NumericHeavy_RoundTrip", func(b *testing.B) {
		var scratch []byte
		b.ReportAllocs()
		b.SetBytes(int64(len(numWire)))
		for i := 0; i < b.N; i++ {
			var err error
			scratch, err = bson.MarshalAppend(scratch[:0], numD)
			if err != nil {
				b.Fatal(err)
			}
			if err := bson.Raw(scratch).Validate(); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("StringHeavy_DecodeD", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(strWire)))
		for i := 0; i < b.N; i++ {
			var out bson.D
			if err := bson.Unmarshal(strWire, &out); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("BinaryHeavy64KiB_MarshalAppend", func(b *testing.B) {
		var scratch []byte
		b.ReportAllocs()
		b.SetBytes(int64(len(binWire)))
		for i := 0; i < b.N; i++ {
			var err error
			scratch, err = bson.MarshalAppend(scratch[:0], binD)
			if err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("MapMarshalUnmarshal", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			w, err := bson.Marshal(mapDoc)
			if err != nil {
				b.Fatal(err)
			}
			b.SetBytes(int64(len(w)))
			var m bson.M
			if err := bson.Unmarshal(w, &m); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("RawBuilder_ZeroReflect", func(b *testing.B) {
		buf := make([]byte, 0, 256)
		rb := bson.NewRawBuilder(buf[:0])
		oid := bson.MustObjectIDFromHex("507f1f77bcf86cd799439011")
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			raw, err := rb.Reset(buf[:0]).
				AppendObjectID("_id", oid).
				AppendString("customer", "enterprise-acct-9942").
				AppendInt32("items", 12).
				AppendBool("active", true).
				Finish()
			if err != nil {
				b.Fatal(err)
			}
			b.SetBytes(int64(len(raw)))
			buf = raw
		}
	})
	b.Run("ExtJSON_CanonicalEncode", func(b *testing.B) {
		order := sampleBenchOrder()
		raw, _ := bson.Marshal(order)
		b.ReportAllocs()
		b.SetBytes(int64(len(raw)))
		for i := 0; i < b.N; i++ {
			if _, err := bson.Raw(raw).ToExtJSON(true); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("ConcurrentStructRoundTrip", func(b *testing.B) {
		order := sampleBenchOrder()
		raw, _ := bson.Marshal(order)
		b.ReportAllocs()
		b.SetBytes(int64(len(raw)))
		b.RunParallel(func(pb *testing.PB) {
			var scratch []byte
			for pb.Next() {
				var err error
				scratch, err = bson.MarshalAppend(scratch[:0], order)
				if err != nil {
					b.Fatal(err)
				}
				var dst BenchOrder
				if err := bson.Unmarshal(scratch, &dst); err != nil {
					b.Fatal(err)
				}
			}
		})
	})
}
