package bson_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net/url"
	"reflect"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/bson"
)

type AuditMeta struct {
	CreatedBy string    `bson:"created_by"`
	UpdatedAt time.Time `bson:"updated_at,omitzero"`
}

type LedgerEntry struct {
	ID          bson.ObjectID   `bson:"_id,omitempty"`
	Account     string          `bson:"account"`
	Amount      bson.Decimal128 `bson:"amount"`
	SmallCount  int64           `bson:"small_count,minsize"`
	LargeCount  int64           `bson:"large_count"`
	TruncScore  int32           `bson:"trunc_score,truncate"`
	EmptyNotes  string          `bson:"empty_notes,omitempty"`
	Tags        []string        `bson:"tags,omitempty"`
	Endpoint    url.URL         `bson:"endpoint"`
	IgnoredSecret string        `bson:"-"`
	AuditMeta                   `bson:",inline"`
	Extra       map[string]any  `bson:",inline"`
}

// Custom MoneyCents type tested via Registry ValueCodec.
type MoneyCents int64

type moneyCentsCodec struct{}

func (moneyCentsCodec) EncodeValue(_ bson.EncodeContext, val reflect.Value) (bson.Type, []byte, error) {
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], uint64(val.Int()))
	return bson.TypeInt64, buf[:], nil
}

func (moneyCentsCodec) DecodeValue(_ bson.DecodeContext, rv bson.RawValue, dst reflect.Value) error {
	v, err := rv.AsInt64()
	if err != nil {
		return err
	}
	dst.SetInt(v)
	return nil
}

// Custom ValueMarshaler / ValueUnmarshaler type.
type UpperSlug string

func (u UpperSlug) MarshalBSONValue() (bson.Type, []byte, error) {
	return bson.MarshalValue(string(u))
}

func (u *UpperSlug) UnmarshalBSONValue(t bson.Type, data []byte) error {
	var s string
	if err := bson.UnmarshalValue(t, data, &s); err != nil {
		return err
	}
	*u = UpperSlug(s)
	return nil
}

func TestStructTagsInlineMinSizeTruncateAndCustomCodecs(t *testing.T) {
	u, _ := url.Parse("https://api.rawgo.dev/v1/ledger")
	oid := bson.NewObjectID()
	now := time.Now().UTC().Truncate(time.Millisecond)

	orig := LedgerEntry{
		ID:            oid,
		Account:       "acct-primary",
		Amount:        bson.MustParseDecimal128("9876543210.99"),
		SmallCount:    42, // minsize -> encoded as TypeInt32!
		LargeCount:    1 << 40,
		TruncScore:    19,
		EmptyNotes:    "", // omitempty -> omitted!
		Tags:          []string{"settled", "priority"},
		Endpoint:      *u,
		IgnoredSecret: "never-serialize-me",
		AuditMeta: AuditMeta{
			CreatedBy: "system",
			UpdatedAt: now,
		},
		Extra: map[string]any{
			"region": "us-east",
		},
	}

	wire, err := bson.Marshal(orig)
	if err != nil {
		t.Fatalf("Marshal LedgerEntry failed: %v", err)
	}

	raw := bson.Raw(wire)
	// Verify minsize encoded SmallCount as TypeInt32 while LargeCount is TypeInt64.
	rvSmall, err := raw.Lookup("small_count")
	if err != nil || rvSmall.Type != bson.TypeInt32 {
		t.Fatalf("small_count wire type = %v, want TypeInt32 (err=%v)", rvSmall.Type, err)
	}
	rvLarge, err := raw.Lookup("large_count")
	if err != nil || rvLarge.Type != bson.TypeInt64 {
		t.Fatalf("large_count wire type = %v, want TypeInt64 (err=%v)", rvLarge.Type, err)
	}
	// Verify omitempty and "-" fields were omitted.
	if _, err := raw.Lookup("empty_notes"); !errors.Is(err, bson.ErrKeyNotFound) {
		t.Fatal("empty_notes should have been omitted")
	}
	if _, err := raw.Lookup("IgnoredSecret"); !errors.Is(err, bson.ErrKeyNotFound) {
		t.Fatal("IgnoredSecret should have been skipped")
	}
	// Verify inlined struct & map fields sit at top level.
	rvCreatedBy, err := raw.Lookup("created_by")
	if err != nil {
		t.Fatalf("inlined created_by missing: %v", err)
	}
	if s, _ := rvCreatedBy.StringValue(); s != "system" {
		t.Fatalf("created_by = %q, want system", s)
	}

	// Test `,truncate` tag decoding a fractional Double (99.87) into TruncScore!
	docWithDouble := bson.D{
		{Key: "_id", Value: oid},
		{Key: "account", Value: "acct-primary"},
		{Key: "amount", Value: orig.Amount},
		{Key: "small_count", Value: int32(42)},
		{Key: "large_count", Value: int64(1 << 40)},
		{Key: "trunc_score", Value: float64(99.87)},
		{Key: "endpoint", Value: u.String()},
		{Key: "created_by", Value: "system"},
		{Key: "updated_at", Value: now},
		{Key: "region", Value: "us-east"},
	}
	wireDouble, err := bson.Marshal(docWithDouble)
	if err != nil {
		t.Fatalf("Marshal docWithDouble failed: %v", err)
	}

	var decoded LedgerEntry
	if err := bson.Unmarshal(wireDouble, &decoded); err != nil {
		t.Fatalf("Unmarshal LedgerEntry failed: %v", err)
	}
	if decoded.TruncScore != 99 {
		t.Fatalf("TruncScore = %d, want 99", decoded.TruncScore)
	}
	if decoded.ID != oid || decoded.Amount.String() != "9876543210.99" || decoded.Extra["region"] != "us-east" || !decoded.UpdatedAt.Equal(now) {
		t.Fatalf("Decoded LedgerEntry mismatch: %+v", decoded)
	}

	// Without `,truncate`, fractional double into int64 must fail with ErrIntegerOverflow!
	badFracWire, _ := bson.Marshal(bson.D{{Key: "large_count", Value: float64(12.34)}})
	var failEntry LedgerEntry
	if err := bson.Unmarshal(badFracWire, &failEntry); !errors.Is(err, bson.ErrIntegerOverflow) {
		t.Fatalf("expected ErrIntegerOverflow on non-truncate fractional double, got %v", err)
	}

	// Test custom Registry codec & ValueMarshaler/ValueUnmarshaler.
	reg := bson.NewRegistry()
	reg.RegisterTypeCodec(reflect.TypeFor[MoneyCents](), moneyCentsCodec{})

	type Invoice struct {
		Slug  UpperSlug  `bson:"slug"`
		Total MoneyCents `bson:"total"`
	}
	invWire, err := bson.MarshalWithOptions(Invoice{Slug: "INV-2026", Total: 159900}, bson.DefaultLimits(), reg)
	if err != nil {
		t.Fatalf("MarshalWithOptions custom codec failed: %v", err)
	}
	var gotInv Invoice
	if err := bson.UnmarshalWithOptions(invWire, &gotInv, bson.DefaultLimits(), reg); err != nil {
		t.Fatalf("UnmarshalWithOptions custom codec failed: %v", err)
	}
	if gotInv.Slug != "INV-2026" || gotInv.Total != 159900 {
		t.Fatalf("custom codec round-trip got %+v", gotInv)
	}
}

func TestDocumentVsValueLevelDistinction(t *testing.T) {
	// Scalars and slices must fail document-level Marshal with ErrNonDocumentValue.
	for _, nonDoc := range []any{"scalar", 42, []string{"a", "b"}, bson.NewObjectID(), time.Now()} {
		if _, err := bson.Marshal(nonDoc); !errors.Is(err, bson.ErrNonDocumentValue) {
			t.Fatalf("Marshal(%T) err=%v, want ErrNonDocumentValue", nonDoc, err)
		}
	}

	// Value-level MarshalValue & UnmarshalValue round-trip scalars & slices cleanly.
	tp, payload, err := bson.MarshalValue([]string{"go", "extended", "bson"})
	if err != nil || tp != bson.TypeArray {
		t.Fatalf("MarshalValue slice got (%v, %v)", tp, err)
	}
	var out []string
	if err := bson.UnmarshalValue(tp, payload, &out); err != nil {
		t.Fatalf("UnmarshalValue slice failed: %v", err)
	}
	if len(out) != 3 || out[1] != "extended" {
		t.Fatalf("UnmarshalValue slice = %v", out)
	}
}

func TestRawZeroAllocationLookupIteratorAndBuilder(t *testing.T) {
	rb := bson.NewRawBuilder(make([]byte, 0, 256))
	raw, err := rb.
		AppendObjectID("_id", bson.MustObjectIDFromHex("507f1f77bcf86cd799439011")).
		AppendString("service", "billing-engine").
		BeginDocument("metrics").
		AppendInt64("requests", 987654).
		BeginArray("latencies_ms").
		AppendDouble("", 1.25).
		AppendDouble("", 2.50).
		AppendDouble("", 4.75).
		EndArray().
		EndDocument().
		AppendBool("healthy", true).
		Finish()
	if err != nil {
		t.Fatalf("RawBuilder failed: %v", err)
	}
	if err := raw.Validate(); err != nil {
		t.Fatalf("RawBuilder output failed Validate: %v", err)
	}

	// Verify nested Lookup into embedded document and array index "2" (4.75).
	rv, err := raw.Lookup("metrics", "latencies_ms", "2")
	if err != nil {
		t.Fatalf("Raw.Lookup nested failed: %v", err)
	}
	lat, err := rv.Double()
	if err != nil || lat != 4.75 {
		t.Fatalf("Lookup latency[2] = %v, err=%v; want 4.75", lat, err)
	}

	// Measure heap allocations on Raw.Lookup and Raw.Iter: must be strictly 0 allocs/op!
	lookupAllocs := testing.AllocsPerRun(100, func() {
		v, err := raw.Lookup("metrics", "latencies_ms", "2")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = v.Double()
	})
	if lookupAllocs != 0 {
		t.Fatalf("Raw.Lookup allocated %.1f objects/op, want 0", lookupAllocs)
	}

	iterAllocs := testing.AllocsPerRun(100, func() {
		it := raw.Iter()
		count := 0
		for it.Next() {
			_ = it.Element().KeyBytes()
			count++
		}
		if it.Err() != nil || count != 4 {
			t.Fatalf("iter count=%d err=%v", count, it.Err())
		}
	})
	if iterAllocs != 0 {
		t.Fatalf("Raw.Iter allocated %.1f objects/op, want 0", iterAllocs)
	}

	// Verify Raw.Clone detaches borrowed slice from mutation of original buffer.
	cloned := raw.Clone()
	raw[0] = 0xFF // corrupt original buffer
	if err := cloned.Validate(); err != nil {
		t.Fatalf("cloned Raw affected by mutation of source buffer: %v", err)
	}
}

type oneByteReader struct {
	r io.Reader
}

func (o oneByteReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	return o.r.Read(p[:1])
}

func TestStreamingEncoderAndDecoderMultiDocAndLargePayload(t *testing.T) {
	var stream bytes.Buffer
	enc := bson.NewEncoder(&stream)

	bigPayload := bytes.Repeat([]byte("R"), 90*1024) // > 64 KiB chunk threshold
	docs := []bson.D{
		{{Key: "seq", Value: int32(1)}, {Key: "msg", Value: "first"}},
		{{Key: "seq", Value: int32(2)}, {Key: "blob", Value: bson.Binary{Subtype: bson.SubtypeGeneric, Data: bigPayload}}},
		{{Key: "seq", Value: int32(3)}, {Key: "msg", Value: "third"}},
	}
	for _, d := range docs {
		if err := enc.Encode(d); err != nil {
			t.Fatalf("Encoder.Encode failed: %v", err)
		}
	}

	// Read first and third via chunked 1-byte reader to exercise partial io.ReadFull framing!
	dec := bson.NewDecoder(oneByteReader{r: bytes.NewReader(stream.Bytes())})
	var got []bson.D
	for {
		var d bson.D
		err := dec.Decode(&d)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("Decoder.Decode failed: %v", err)
		}
		got = append(got, d)
	}
	if len(got) != 3 {
		t.Fatalf("decoded %d stream docs, want 3", len(got))
	}
	blobVal, _ := got[1].Lookup("blob")
	if !bytes.Equal(blobVal.(bson.Binary).Data, bigPayload) {
		t.Fatal("90 KiB streamed binary payload corrupted")
	}
}
