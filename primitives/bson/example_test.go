package bson_test

import (
	"bytes"
	"fmt"
	"reflect"

	"github.com/ericsonweah/rawgo/primitives/bson"
)

func ExampleMarshal() {
	type Invoice struct {
		ID       bson.ObjectID   `bson:"_id"`
		Number   string          `bson:"number"`
		Amount   bson.Decimal128 `bson:"amount"`
		LineTags []string        `bson:"line_tags,omitempty"`
	}

	oid, _ := bson.ObjectIDFromHex("507f1f77bcf86cd799439011")
	in := Invoice{
		ID:       oid,
		Number:   "INV-2026-0042",
		Amount:   bson.MustParseDecimal128("1499.95"),
		LineTags: []string{"priority", "enterprise"},
	}

	wire, err := bson.Marshal(in)
	if err != nil {
		panic(err)
	}

	var out Invoice
	if err := bson.Unmarshal(wire, &out); err != nil {
		panic(err)
	}
	fmt.Println(out.ID.Hex(), out.Number, out.Amount.String(), len(out.LineTags))
	// Output:
	// 507f1f77bcf86cd799439011 INV-2026-0042 1499.95 2
}

func ExampleRaw_Lookup() {
	b := bson.NewRawBuilder(make([]byte, 0, 128))
	b.AppendString("service", "billing")
	b.BeginDocument("metrics")
	b.AppendInt64("p99_micros", 840)
	b.EndDocument()
	raw, err := b.Finish()
	if err != nil {
		panic(err)
	}
	if err := raw.Validate(); err != nil {
		panic(err)
	}
	v, err := raw.Lookup("metrics", "p99_micros")
	if err == nil {
		n, _ := v.Int64()
		fmt.Println(n)
	}
	// Output:
	// 840
}

func ExampleMarshalExtJSON() {
	doc := bson.D{
		{Key: "count", Value: int32(7)},
		{Key: "price", Value: bson.MustParseDecimal128("19.99")},
	}
	canonical, _ := bson.MarshalExtJSON(doc, true)
	relaxed, _ := bson.MarshalExtJSON(doc, false)
	fmt.Println(string(canonical))
	fmt.Println(string(relaxed))
	// Output:
	// {"count":{"$numberInt":"7"},"price":{"$numberDecimal":"19.99"}}
	// {"count":7,"price":{"$numberDecimal":"19.99"}}
}

func ExampleParseDecimal128() {
	a, _ := bson.ParseDecimal128("0.10")
	b, _ := bson.ParseDecimal128("0.20")
	c, _ := bson.ParseDecimal128("0.30")
	cmp, _ := a.Cmp(c)
	fmt.Println(a.String(), b.String(), cmp < 0)
	// Output:
	// 0.10 0.20 true
}

func ExampleNewEncoder() {
	var stream bytes.Buffer
	enc := bson.NewEncoder(&stream)
	_ = enc.Encode(bson.D{{Key: "seq", Value: int32(1)}})
	_ = enc.Encode(bson.D{{Key: "seq", Value: int32(2)}})

	dec := bson.NewDecoder(&stream)
	for {
		raw, err := dec.ReadRaw()
		if err != nil {
			break
		}
		v, err := raw.Lookup("seq")
		if err == nil {
			n, _ := v.Int32()
			fmt.Println("seq:", n)
		}
	}
	// Output:
	// seq: 1
	// seq: 2
}

func ExampleNewRegistry() {
	type MoneyCents int64
	reg := bson.NewRegistry()
	reg.RegisterTypeCodec(reflect.TypeFor[MoneyCents](), bson.ValueCodecFuncs{
		Encode: func(_ bson.EncodeContext, v reflect.Value) (bson.Type, []byte, error) {
			return bson.MarshalValue(v.Int())
		},
		Decode: func(_ bson.DecodeContext, rv bson.RawValue, dst reflect.Value) error {
			n, err := rv.AsInt64()
			if err != nil {
				return err
			}
			dst.SetInt(n)
			return nil
		},
	})

	type Receipt struct {
		Total MoneyCents `bson:"total"`
	}
	wire, _ := bson.MarshalWithOptions(Receipt{Total: 2599}, bson.DefaultLimits(), reg)
	var got Receipt
	_ = bson.UnmarshalWithOptions(wire, &got, bson.DefaultLimits(), reg)
	fmt.Println(got.Total)
	// Output:
	// 2599
}
