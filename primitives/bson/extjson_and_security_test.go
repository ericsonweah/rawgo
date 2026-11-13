package bson_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"strings"
	"sync"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/bson"
)

func TestExtendedJSONCanonicalAndRelaxedFullFidelity(t *testing.T) {
	oid := bson.MustObjectIDFromHex("507f1f77bcf86cd799439011")
	u, err := bson.ParseUUID("f81d4fae-7dec-11d0-a765-00a0c91e6bf6")
	if err != nil {
		t.Fatalf("ParseUUID failed: %v", err)
	}

	doc := bson.D{
		{Key: "z_first", Value: int32(42)},
		{Key: "a_second", Value: int64(9007199254740993)},
		{Key: "dup", Value: "one"},
		{Key: "dup", Value: "two"}, // Duplicate key must survive ExtJSON <-> BSON!
		{Key: "dbl_whole", Value: float64(10.0)},
		{Key: "dbl_neg_zero", Value: math.Copysign(0, -1)},
		{Key: "dbl_inf", Value: math.Inf(1)},
		{Key: "dbl_ninf", Value: math.Inf(-1)},
		{Key: "dbl_nan", Value: math.NaN()},
		{Key: "dec", Value: bson.MustParseDecimal128("340282366920938463463374607431768.2")},
		{Key: "oid", Value: oid},
		{Key: "uuid", Value: u.Binary()},
		{Key: "bin_old", Value: bson.Binary{Subtype: bson.SubtypeBinaryOld, Data: []byte("old-payload")}},
		{Key: "date_modern", Value: bson.DateTime(1700000000123)}, // 2023-11-14T22:13:20.123Z
		{Key: "date_pre70", Value: bson.DateTime(-1000)},          // 1969 -> {$numberLong:"-1000"} even in Relaxed!
		{Key: "date_y10k", Value: bson.DateTime(253402300800000)}, // 10000-01-01 -> {$numberLong} even in Relaxed!
		{Key: "ts", Value: bson.Timestamp{T: 1700000000, I: 5}},
		{Key: "rx", Value: bson.Regex{Pattern: "a+b*", Options: "xi"}},
		{Key: "js", Value: bson.JavaScript("return 1;")},
		{Key: "cws", Value: bson.CodeWithScope{Code: "return x;", Scope: bson.D{{Key: "x", Value: int32(9)}}}},
		{Key: "sym", Value: bson.Symbol("sym_val")},
		{Key: "dbp", Value: bson.DBPointer{DB: "ns.col", Pointer: oid}},
		{Key: "undef", Value: bson.Undefined{}},
		{Key: "null_v", Value: bson.Null{}},
		{Key: "min", Value: bson.MinKey{}},
		{Key: "max", Value: bson.MaxKey{}},
		// Query operator document must pass through untouched, not be confused with an ExtJSON wrapper!
		{Key: "query", Value: bson.D{{Key: "$match", Value: bson.D{{Key: "qty", Value: bson.D{{Key: "$gt", Value: int32(5)}}}}}}},
	}

	origWire, err := bson.Marshal(doc)
	if err != nil {
		t.Fatalf("Marshal failed: %v", err)
	}

	// 1. Canonical Extended JSON MUST round-trip back to the EXACT same BSON wire bytes (including NaN/±Inf/dup keys/order)!
	canonJSON, err := bson.MarshalExtJSON(doc, true)
	if err != nil {
		t.Fatalf("MarshalExtJSON(canonical=true) failed: %v", err)
	}
	canonStr := string(canonJSON)
	for _, wantSub := range []string{
		`{"z_first":{"$numberInt":"42"},"a_second":{"$numberLong":"9007199254740993"},"dup":"one","dup":"two"`,
		`"dbl_whole":{"$numberDouble":"10.0"}`,
		`"dbl_neg_zero":{"$numberDouble":"-0.0"}`,
		`"dbl_inf":{"$numberDouble":"Infinity"}`,
		`"dbl_nan":{"$numberDouble":"NaN"}`,
		`"date_modern":{"$date":{"$numberLong":"1700000000123"}}`,
	} {
		if !strings.Contains(canonStr, wantSub) {
			t.Fatalf("Canonical ExtJSON missing %s\ngot: %s", wantSub, canonStr)
		}
	}

	roundTripRaw, err := bson.ParseExtJSONToRaw(canonJSON, true)
	if err != nil {
		t.Fatalf("ParseExtJSONToRaw(canonical) failed: %v", err)
	}
	if !bytes.Equal(origWire, roundTripRaw) {
		t.Fatalf("Canonical ExtJSON -> Raw BSON was not byte-identical!\norig=%x\ngot =%x", origWire, roundTripRaw)
	}

	// 2. Relaxed Extended JSON check: modern DateTime uses ISO-8601, pre-1970 & year-10000 use $numberLong, finite numbers bare!
	relaxedJSON, err := bson.MarshalExtJSON(doc, false)
	if err != nil {
		t.Fatalf("MarshalExtJSON(canonical=false) failed: %v", err)
	}
	relaxedStr := string(relaxedJSON)
	for _, wantSub := range []string{
		`"z_first":42`,
		`"dbl_whole":10.0`,
		`"dbl_inf":{"$numberDouble":"Infinity"}`,
		`"date_modern":{"$date":"2023-11-14T22:13:20.123Z"}`,
		`"date_pre70":{"$date":{"$numberLong":"-1000"}}`,
		`"date_y10k":{"$date":{"$numberLong":"253402300800000"}}`,
	} {
		if !strings.Contains(relaxedStr, wantSub) {
			t.Fatalf("Relaxed ExtJSON missing %s\ngot: %s", wantSub, relaxedStr)
		}
	}
	var relaxedDecoded bson.D
	if err := bson.UnmarshalExtJSON(relaxedJSON, false, &relaxedDecoded); err != nil {
		t.Fatalf("UnmarshalExtJSON(relaxed) failed: %v", err)
	}

	// 3. $uuid input shorthand support.
	uuidEJSON := []byte(`{"id":{"$uuid":"f81d4fae-7dec-11d0-a765-00a0c91e6bf6"}}`)
	uuidRaw, err := bson.ParseExtJSONToRaw(uuidEJSON, false)
	if err != nil {
		t.Fatalf("ParseExtJSONToRaw($uuid) failed: %v", err)
	}
	rvUUID, _ := uuidRaw.Lookup("id")
	bvUUID, _ := rvUUID.Binary()
	if gotU, err := bvUUID.ToUUID(); err != nil || gotU != u {
		t.Fatalf("$uuid parsed = %v, want %v (err=%v)", gotU, u, err)
	}

	// 4. Reject malformed Extended JSON wrappers strictly.
	badEJSONs := []string{
		`{"$oid":"507f1f77bcf86cd799439011"}`,                       // scalar wrapper at top level
		`{"a":{"$minKey":0}}`,                                       // $minKey must be 1
		`{"a":{"$maxKey":"1"}}`,                                     // $maxKey must be number 1
		`{"a":{"$undefined":false}}`,                                // $undefined must be true
		`{"a":{"$oid":"507f1f77bcf86cd799439011","extra":1}}`,       // extra key on wrapper
		`{"a":{"$numberInt":"999999999999"}}`,                       // int32 overflow
		`{"a":{"$numberDouble":"inf"}}`,                             // lowercase inf forbidden by spec
		`{"a":{"$binary":{"base64":"AQID"}}}`,                       // missing subType
		`{"a":{"$regularExpression":{"pattern":"a\u0000b","options":""}}}`, // NUL injection in regex!
		`{"a":1}{"b":2}`,                                            // trailing JSON object
	}
	for _, bad := range badEJSONs {
		if _, err := bson.ParseExtJSONToRaw([]byte(bad), true); err == nil {
			t.Fatalf("expected error on invalid ExtJSON %s, got nil", bad)
		}
	}
}

func TestUntrustedInputSecurityAndBoundaryHardening(t *testing.T) {
	// 1. Truncated headers & lengths
	for _, bad := range [][]byte{
		{},
		{0x05, 0x00},
		{0x04, 0x00, 0x00, 0x00, 0x00},             // length 4 < 5
		{0xFF, 0xFF, 0xFF, 0xFF, 0x00},             // negative int32 length (-1)
		{0x10, 0x00, 0x00, 0x00, 0x00},             // declared 16 bytes, actual 5 bytes
		{0x05, 0x00, 0x00, 0x00, 0x01},             // missing trailing 0x00 terminator
		{0x05, 0x00, 0x00, 0x00, 0x00, 0x99},       // trailing byte after root document
		{0x09, 0x00, 0x00, 0x00, 0x08, 'b', 0x00, 0x02, 0x00}, // invalid boolean 0x02!
		{0x08, 0x00, 0x00, 0x00, 0x33, 'x', 0x00, 0x00},       // unknown BSON type 0x33!
	} {
		if err := bson.Raw(bad).Validate(); err == nil {
			t.Fatalf("expected validation failure on adversarial bytes %x", bad)
		}
		var d bson.D
		if err := bson.Unmarshal(bad, &d); err == nil {
			t.Fatalf("expected Unmarshal failure on adversarial bytes %x", bad)
		}
	}

	// 2. Invalid UTF-8 in key and string payload
	invalidUTF8Key := []byte{
		0x09, 0x00, 0x00, 0x00,
		byte(bson.TypeNull), 0xff, 0xfe, 0x00,
		0x00,
	}
	if err := bson.Raw(invalidUTF8Key).Validate(); !errors.Is(err, bson.ErrInvalidUTF8) {
		t.Fatalf("expected ErrInvalidUTF8 on invalid key, got %v", err)
	}

	invalidUTF8Str := []byte{
		0x0f, 0x00, 0x00, 0x00,
		byte(bson.TypeString), 's', 0x00,
		0x03, 0x00, 0x00, 0x00, 0xff, 0xfe, 0x00,
		0x00,
	}
	if err := bson.Raw(invalidUTF8Str).Validate(); !errors.Is(err, bson.ErrInvalidUTF8) {
		t.Fatalf("expected ErrInvalidUTF8 on invalid string value, got %v", err)
	}

	// 3. Embedded NUL in key or Regex rejected during encoding
	if _, err := bson.Marshal(bson.D{{Key: "bad\x00key", Value: 1}}); !errors.Is(err, bson.ErrEmbeddedNull) {
		t.Fatalf("expected ErrEmbeddedNull on key with NUL, got %v", err)
	}
	if _, err := bson.Marshal(bson.D{{Key: "rx", Value: bson.Regex{Pattern: "a\x00b"}}}); !errors.Is(err, bson.ErrEmbeddedNull) {
		t.Fatalf("expected ErrEmbeddedNull on Regex with NUL, got %v", err)
	}

	// 4. Oversized streaming header (e.g., 512 MiB declared header) rejected BEFORE allocating buffer!
	var maliciousStream [8]byte
	binary.LittleEndian.PutUint32(maliciousStream[0:4], 512*1024*1024)
	sdec := bson.NewDecoder(bytes.NewReader(maliciousStream[:]))
	if _, err := sdec.ReadRaw(); !errors.Is(err, bson.ErrDocumentTooLarge) {
		t.Fatalf("expected ErrDocumentTooLarge on 512 MiB stream header, got %v", err)
	}

	// 5. Subtype 0x02 mismatched inner length & StrictLimits UUID length check
	badSub02 := []byte{
		0x12, 0x00, 0x00, 0x00,
		byte(bson.TypeBinary), 'b', 0x00,
		0x05, 0x00, 0x00, 0x00, // outer = 5
		bson.SubtypeBinaryOld,
		0x99, 0x00, 0x00, 0x00, // inner = 0x99 != 5-4!
		'X',
		0x00,
	}
	if err := bson.Raw(badSub02).Validate(); !errors.Is(err, bson.ErrInvalidBinarySubtype) {
		t.Fatalf("expected ErrInvalidBinarySubtype on malformed 0x02, got %v", err)
	}

	badUUIDDoc, _ := bson.Marshal(bson.D{{Key: "u", Value: bson.Binary{Subtype: bson.SubtypeUUID, Data: []byte{1, 2, 3}}}})
	if err := bson.Raw(badUUIDDoc).ValidateWithLimits(bson.StrictLimits()); !errors.Is(err, bson.ErrInvalidUUID) {
		t.Fatalf("StrictLimits expected ErrInvalidUUID on 3-byte subtype 0x04, got %v", err)
	}

	// 6. Duplicate key rejection under StrictLimits
	dupDoc, _ := bson.Marshal(bson.D{{Key: "k", Value: 1}, {Key: "k", Value: 2}})
	if err := bson.Raw(dupDoc).ValidateWithLimits(bson.StrictLimits()); !errors.Is(err, bson.ErrDuplicateKey) {
		t.Fatalf("StrictLimits expected ErrDuplicateKey, got %v", err)
	}

	// 7. Excessive nesting depth rejected cleanly without stack overflow
	deep := bson.D{{Key: "leaf", Value: int32(1)}}
	for i := 0; i < 40; i++ {
		deep = bson.D{{Key: "n", Value: deep}}
	}
	deepWire, err := bson.Marshal(deep)
	if err != nil {
		t.Fatalf("Marshal 40-deep failed: %v", err)
	}
	if err := bson.Raw(deepWire).ValidateWithLimits(bson.StrictLimits()); !errors.Is(err, bson.ErrMaxDepthExceeded) {
		t.Fatalf("StrictLimits (MaxDepth=32) expected ErrMaxDepthExceeded on 40-deep doc, got %v", err)
	}

	// 8. Self-referential Go pointer & map cycles rejected with ErrCycleDetected!
	type Node struct {
		Name string `bson:"name"`
		Next *Node  `bson:"next"`
	}
	cyclic := &Node{Name: "loop"}
	cyclic.Next = cyclic
	if _, err := bson.Marshal(cyclic); !errors.Is(err, bson.ErrCycleDetected) {
		t.Fatalf("expected ErrCycleDetected on cyclic struct pointer, got %v", err)
	}
	cyclicMap := bson.M{}
	cyclicMap["self"] = cyclicMap
	if _, err := bson.Marshal(cyclicMap); !errors.Is(err, bson.ErrCycleDetected) {
		t.Fatalf("expected ErrCycleDetected on cyclic map, got %v", err)
	}
}

func TestHighConcurrencyRaceSafetyAndObjectIDUniqueness(t *testing.T) {
	const workers = 16
	const perWorker = 250

	type ConcurrentRecord struct {
		ID      bson.ObjectID   `bson:"_id"`
		Worker  int             `bson:"worker"`
		Seq     int             `bson:"seq"`
		Balance bson.Decimal128 `bson:"balance"`
	}

	oidCh := make(chan bson.ObjectID, workers*perWorker)
	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func(workerID int) {
			defer wg.Done()
			var buf bytes.Buffer
			enc := bson.NewEncoder(&buf)
			dec := bson.NewDecoder(&buf)
			for i := 0; i < perWorker; i++ {
				id := bson.NewObjectID()
				oidCh <- id
				rec := ConcurrentRecord{
					ID:      id,
					Worker:  workerID,
					Seq:     i,
					Balance: bson.Decimal128FromInt64(int64(workerID*1000 + i)),
				}
				buf.Reset()
				enc.Reset(&buf)
				if err := enc.Encode(rec); err != nil {
					t.Errorf("Encode error: %v", err)
					return
				}
				dec.Reset(&buf)
				var out ConcurrentRecord
				if err := dec.Decode(&out); err != nil {
					t.Errorf("Decode error: %v", err)
					return
				}
				if out.ID != rec.ID || out.Seq != rec.Seq {
					t.Errorf("concurrent round-trip mismatch: %+v vs %+v", out, rec)
					return
				}
			}
		}(w)
	}
	wg.Wait()
	close(oidCh)

	seen := make(map[bson.ObjectID]struct{}, workers*perWorker)
	for id := range oidCh {
		if _, dup := seen[id]; dup {
			t.Fatalf("duplicate ObjectID generated concurrently: %s", id.Hex())
		}
		seen[id] = struct{}{}
	}
}
