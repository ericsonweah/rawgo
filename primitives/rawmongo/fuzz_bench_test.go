package rawmongo

import (
	"context"
	"testing"
	"time"
)

func FuzzBSONValidateAndDecode(f *testing.F) {
	seed1, _ := Marshal(D{
		{Key: "_id", Value: NewObjectID()},
		{Key: "name", Value: "RawMongo Fuzz"},
		{Key: "count", Value: int64(42)},
		{Key: "tags", Value: A{"go", "bson"}},
	})
	f.Add(seed1)
	f.Add([]byte{0x05, 0x00, 0x00, 0x00, 0x00})
	f.Add([]byte{0x09, 0x00, 0x00, 0x00, 0x08, 'b', 0x00, 0x02, 0x00})

	f.Fuzz(func(_ *testing.T, data []byte) {
		raw := Raw(data)
		if err := raw.Validate(); err != nil {
			return
		}
		var d D
		_ = Unmarshal(data, &d)
		var m M
		_ = Unmarshal(data, &m)
	})
}

func FuzzWireDecodeFrame(f *testing.F) {
	body, _ := Marshal(D{{Key: "ping", Value: int32(1)}, {Key: "$db", Value: "admin"}})
	pkt := &OpMsgPacket{Body: Raw(body), HasChecksum: true}
	frame, _ := pkt.Encode(1, 0)
	zFrame, _ := pkt.EncodeCompressed(2, 1, CompressorZlib, 6)
	f.Add(frame)
	f.Add(zFrame)

	f.Fuzz(func(_ *testing.T, data []byte) {
		_, decoded, err := DecodeWireFrame(data, 64*1024)
		if err != nil || decoded == nil {
			return
		}
		_, _ = decoded.AllSectionDocuments()
	})
}

func FuzzParseURI(f *testing.F) {
	f.Add("mongodb://localhost:27017/test")
	f.Add("mongodb://user:pass@n1.example.com:27017,n2.example.com:27018/app?replicaSet=rs0&readPreference=secondaryPreferred&w=majority")
	f.Add("mongodb+srv://cluster0.mongodb.example.com/prod?retryWrites=true")

	f.Fuzz(func(_ *testing.T, rawURI string) {
		opts, err := ParseURI(rawURI)
		if err != nil || opts == nil {
			return
		}
		_ = opts.RedactedURI()
	})
}

func FuzzExtJSONDecode(f *testing.F) {
	f.Add([]byte(`{"_id":{"$oid":"507f1f77bcf86cd799439011"},"n":{"$numberInt":"42"},"d":{"$numberDecimal":"19.99"}}`))
	f.Add([]byte(`{"name":"test","active":true,"items":[1,2,3]}`))

	f.Fuzz(func(_ *testing.T, data []byte) {
		var d D
		_ = UnmarshalExtJSON(data, true, &d)
	})
}

type benchOrderModel struct {
	ID        ObjectID   `bson:"_id" mongo:"primary"`
	Customer  string     `bson:"customer" mongo:"required"`
	Total     Decimal128 `bson:"total"`
	Items     int32      `bson:"items"`
	Active    bool       `bson:"active"`
	Tags      []string   `bson:"tags"`
	CreatedAt time.Time  `bson:"created_at"`
}

func BenchmarkBSONMarshalStruct(b *testing.B) {
	dec, _ := ParseDecimal128("249.95")
	m := benchOrderModel{
		ID:        NewObjectID(),
		Customer:  "enterprise-customer-01",
		Total:     dec,
		Items:     4,
		Active:    true,
		Tags:      []string{"priority", "insured", "international"},
		CreatedAt: time.Now().UTC().Truncate(time.Millisecond),
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Marshal(&m); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkBSONUnmarshalStruct(b *testing.B) {
	dec, _ := ParseDecimal128("249.95")
	m := benchOrderModel{
		ID:        NewObjectID(),
		Customer:  "enterprise-customer-01",
		Total:     dec,
		Items:     4,
		Active:    true,
		Tags:      []string{"priority", "insured", "international"},
		CreatedAt: time.Now().UTC().Truncate(time.Millisecond),
	}
	wire, err := Marshal(&m)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var out benchOrderModel
		if err := Unmarshal(wire, &out); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkBSONRawLookup(b *testing.B) {
	wire, _ := Marshal(D{
		{Key: "a", Value: "alpha"},
		{Key: "b", Value: int32(10)},
		{Key: "nested", Value: D{{Key: "target", Value: int64(999)}}},
	})
	raw := Raw(wire)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rv, err := raw.Lookup("nested", "target")
		if err != nil || rv.Type != TypeInt64 {
			b.Fatal(err)
		}
	}
}

func BenchmarkWireOpMsgRoundTrip(b *testing.B) {
	body, _ := Marshal(D{
		{Key: "find", Value: "orders"},
		{Key: "filter", Value: D{{Key: "active", Value: true}}},
		{Key: "$db", Value: "shop"},
	})
	pkt := &OpMsgPacket{Body: Raw(body), HasChecksum: true}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		frame, err := pkt.Encode(int32(i+1), 0)
		if err != nil {
			b.Fatal(err)
		}
		if _, _, err := DecodeWireFrame(frame, DefaultMaxMessageSizeBytes); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkORMCreateAndFind(b *testing.B) {
	srv, err := StartMiniMongo()
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = srv.Close() }()

	ctx := context.Background()
	client, err := Connect(ctx, srv.URI())
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = client.Close(ctx) }()

	db := client.Database("bench_db")
	repo := NewRepository[AccountUser](db)
	u := &AccountUser{Email: "bench@example.com", Handle: "bench_user", Role: "admin"}
	if err := repo.Create(ctx, u); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		got, err := repo.FindByID(ctx, u.ID)
		if err != nil || got.ID != u.ID {
			b.Fatalf("FindByID failed: %v", err)
		}
	}
}

func BenchmarkConcurrentPoolCommands(b *testing.B) {
	srv, err := StartMiniMongo()
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = srv.Close() }()

	ctx := context.Background()
	client, err := Connect(ctx, srv.URI())
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = client.Close(ctx) }()

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if err := client.Ping(ctx); err != nil {
				b.Error(err)
			}
		}
	})
}
