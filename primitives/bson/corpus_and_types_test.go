package bson_test

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"math"
	"math/big"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/bson"
)

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatalf("invalid fixture hex %q: %v", s, err)
	}
	return b
}

func TestAll21BSONWireTypesRoundTripAndCorpusVectors(t *testing.T) {
	oid := bson.MustObjectIDFromHex("507f1f77bcf86cd799439011")
	u := [16]byte{0x00, 0x11, 0x22, 0x33, 0x44, 0x55, 0x46, 0x77, 0x88, 0x99, 0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff}
	dec := bson.MustParseDecimal128("123456789012345678901234567890.1234")

	allTypesDoc := bson.D{
		{Key: "f_double", Value: float64(3.141592653589793)},
		{Key: "f_neg_zero", Value: math.Copysign(0, -1)},
		{Key: "f_string", Value: "hello RawGo BSON 🚀"},
		{Key: "f_doc", Value: bson.D{{Key: "nested", Value: int32(7)}}},
		{Key: "f_arr", Value: bson.A{"alpha", int32(2), true}},
		{Key: "f_bin_generic", Value: bson.Binary{Subtype: bson.SubtypeGeneric, Data: []byte{1, 2, 3, 4}}},
		{Key: "f_bin_func", Value: bson.Binary{Subtype: bson.SubtypeFunction, Data: []byte{0xCA, 0xFE}}},
		{Key: "f_bin_old", Value: bson.Binary{Subtype: bson.SubtypeBinaryOld, Data: []byte("legacy-binary")}},
		{Key: "f_bin_uuid_old", Value: bson.Binary{Subtype: bson.SubtypeUUIDOld, Data: u[:]}},
		{Key: "f_bin_uuid", Value: bson.UUID(u).Binary()},
		{Key: "f_bin_md5", Value: bson.Binary{Subtype: bson.SubtypeMD5, Data: bytes.Repeat([]byte{0xAB}, 16)}},
		{Key: "f_bin_encrypted", Value: bson.Binary{Subtype: bson.SubtypeEncrypted, Data: []byte{0x01, 0x99, 0x88, 0x77}}},
		{Key: "f_bin_column", Value: bson.Binary{Subtype: bson.SubtypeColumn, Data: []byte{0x10, 0x20, 0x30}}},
		{Key: "f_bin_sensitive", Value: bson.Binary{Subtype: bson.SubtypeSensitive, Data: []byte{0xDE, 0xAD, 0xBE, 0xEF}}},
		{Key: "f_bin_vector", Value: bson.Binary{Subtype: bson.SubtypeVector, Data: []byte{0x03, 0x00, 0x01, 0x02}}},
		{Key: "f_bin_user", Value: bson.Binary{Subtype: 0x80, Data: []byte("custom-subtype")}},
		{Key: "f_undef", Value: bson.Undefined{}},
		{Key: "f_oid", Value: oid},
		{Key: "f_bool_t", Value: true},
		{Key: "f_bool_f", Value: false},
		{Key: "f_date_epoch", Value: bson.DateTime(0)},
		{Key: "f_date_pre70", Value: bson.DateTime(-86400001)},
		{Key: "f_null", Value: bson.Null{}},
		{Key: "f_regex", Value: bson.Regex{Pattern: "^rawgo-[0-9]+$", Options: "mi"}}, // Options canonically sorted to "im"
		{Key: "f_dbptr", Value: bson.DBPointer{DB: "app.users", Pointer: oid}},
		{Key: "f_js", Value: bson.JavaScript("function(x) { return x + 1; }")},
		{Key: "f_sym", Value: bson.Symbol(" atom_sym ")},
		{Key: "f_cws", Value: bson.CodeWithScope{Code: "function() { return factor; }", Scope: bson.D{{Key: "factor", Value: int32(42)}}}},
		{Key: "f_i32", Value: int32(-2147483648)},
		{Key: "f_ts", Value: bson.Timestamp{T: 1700000000, I: 99}},
		{Key: "f_i64", Value: int64(9223372036854775807)},
		{Key: "f_dec128", Value: dec},
		{Key: "f_min", Value: bson.MinKey{}},
		{Key: "f_max", Value: bson.MaxKey{}},
	}

	wire, err := bson.Marshal(allTypesDoc)
	if err != nil {
		t.Fatalf("Marshal allTypesDoc failed: %v", err)
	}
	if err := bson.Raw(wire).Validate(); err != nil {
		t.Fatalf("Raw.Validate failed: %v", err)
	}

	var decoded bson.D
	if err := bson.Unmarshal(wire, &decoded); err != nil {
		t.Fatalf("Unmarshal into bson.D failed: %v", err)
	}
	if len(decoded) != len(allTypesDoc) {
		t.Fatalf("decoded element count = %d, want %d", len(decoded), len(allTypesDoc))
	}

	// Verify exact SubtypeBinaryOld (0x02) wire framing: outer_len = len("legacy-binary") + 4 = 17.
	rvOld, err := bson.Raw(wire).Lookup("f_bin_old")
	if err != nil {
		t.Fatalf("Lookup f_bin_old failed: %v", err)
	}
	outerLen := binary.LittleEndian.Uint32(rvOld.Value[0:4])
	innerLen := binary.LittleEndian.Uint32(rvOld.Value[5:9])
	if outerLen != 17 || rvOld.Value[4] != bson.SubtypeBinaryOld || innerLen != 13 {
		t.Fatalf("SubtypeBinaryOld wire framing mismatch: outer=%d sub=0x%02x inner=%d", outerLen, rvOld.Value[4], innerLen)
	}
	binOld, err := rvOld.Binary()
	if err != nil || string(binOld.Data) != "legacy-binary" {
		t.Fatalf("Binary() unwrap failed: %+v, err=%v", binOld, err)
	}

	// Verify Timestamp wire order: first 4 bytes = I (99), second 4 bytes = T (1700000000).
	rvTS, err := bson.Raw(wire).Lookup("f_ts")
	if err != nil {
		t.Fatalf("Lookup f_ts failed: %v", err)
	}
	if binary.LittleEndian.Uint32(rvTS.Value[0:4]) != 99 || binary.LittleEndian.Uint32(rvTS.Value[4:8]) != 1700000000 {
		t.Fatalf("Timestamp wire byte order violated: %x", rvTS.Value)
	}

	// Verify Regex options were stored sorted ("im").
	rvRx, err := bson.Raw(wire).Lookup("f_regex")
	if err != nil {
		t.Fatalf("Lookup f_regex failed: %v", err)
	}
	rx, err := rvRx.Regex()
	if err != nil || rx.Options != "im" {
		t.Fatalf("Regex options = %q, want %q (err=%v)", rx.Options, "im", err)
	}

	// Verify opaque binary subtypes (0x06, 0x07, 0x08, 0x09, 0x80) preserved bit-for-bit.
	for _, key := range []string{"f_bin_encrypted", "f_bin_column", "f_bin_sensitive", "f_bin_vector", "f_bin_user"} {
		origVal, _ := allTypesDoc.Lookup(key)
		gotVal, ok := decoded.Lookup(key)
		if !ok || !origVal.(bson.Binary).Equal(gotVal.(bson.Binary)) {
			t.Fatalf("opaque binary subtype %s mismatch: got %+v, want %+v", key, gotVal, origVal)
		}
	}

	// Re-marshal decoded D and verify 100% byte-for-byte wire identity!
	rewire, err := bson.Marshal(decoded)
	if err != nil {
		t.Fatalf("Re-marshal failed: %v", err)
	}
	if !bytes.Equal(wire, rewire) {
		t.Fatalf("BSON round-trip wire mismatch:\norig=%x\nnew =%x", wire, rewire)
	}
}

func TestOfficialBSONCorpusWireVectors(t *testing.T) {
	// Official BSON specification binary vectors:
	// 1. Empty document: 05 00 00 00 00
	emptyWire := mustHex(t, "0500000000")
	if err := bson.Raw(emptyWire).Validate(); err != nil {
		t.Fatalf("empty document failed validate: %v", err)
	}
	outEmpty, err := bson.Marshal(bson.D{})
	if err != nil || !bytes.Equal(outEmpty, emptyWire) {
		t.Fatalf("empty document wire = %x, want %x", outEmpty, emptyWire)
	}

	// 2. {"hello": "world"} from bsonspec.org:
	// 16000000 02 68656c6c6f00 06000000 776f726c6400 00
	helloWire := mustHex(t, "160000000268656c6c6f0006000000776f726c640000")
	gotHello, err := bson.Marshal(bson.D{{Key: "hello", Value: "world"}})
	if err != nil || !bytes.Equal(gotHello, helloWire) {
		t.Fatalf("hello world wire = %x, want %x", gotHello, helloWire)
	}

	// 3. {"BSON": ["awesome", 5.05, 1986]} from bsonspec.org:
	// 31000000 04 42534f4e00 26000000
	//   02 3000 08000000 617765736f6d6500
	//   01 3100 3333333333331440
	//   10 3200 c2070000
	// 00 00
	specArrayWire := mustHex(t, "310000000442534f4e002600000002300008000000617765736f6d65000131003333333333331440103200c20700000000")
	gotArray, err := bson.Marshal(bson.D{
		{Key: "BSON", Value: bson.A{"awesome", float64(5.05), int32(1986)}},
	})
	if err != nil || !bytes.Equal(gotArray, specArrayWire) {
		t.Fatalf("bsonspec array example wire:\ngot =%x\nwant=%x", gotArray, specArrayWire)
	}
}

func TestDecimal128SpecificationAndCorpusVectors(t *testing.T) {
	corpus := []struct {
		name      string
		wireHex   string // 16-byte little-endian Decimal128 payload
		canonical string
	}{
		{
			name:      "Zero canonical",
			wireHex:   "00000000000000000000000000004030",
			canonical: "0",
		},
		{
			name:      "Negative zero",
			wireHex:   "000000000000000000000000000040b0",
			canonical: "-0",
		},
		{
			name:      "Zero with negative exponent -6",
			wireHex:   "00000000000000000000000000003430",
			canonical: "0.000000",
		},
		{
			name:      "Zero with tiny exponent -6176",
			wireHex:   "00000000000000000000000000000000",
			canonical: "0E-6176",
		},
		{
			name:      "Positive Infinity",
			wireHex:   "00000000000000000000000000000078",
			canonical: "Infinity",
		},
		{
			name:      "Negative Infinity",
			wireHex:   "000000000000000000000000000000f8",
			canonical: "-Infinity",
		},
		{
			name:      "Quiet NaN",
			wireHex:   "0000000000000000000000000000007c",
			canonical: "NaN",
		},
		{
			name:      "Max finite positive 9.999...E+6144",
			wireHex:   "ffffffff638e8d37c087adbe09edff5f",
			canonical: "9.999999999999999999999999999999999E+6144",
		},
		{
			name:      "Smallest subnormal 1E-6176",
			wireHex:   "01000000000000000000000000000000",
			canonical: "1E-6176",
		},
	}

	for _, tc := range corpus {
		t.Run(tc.name, func(t *testing.T) {
			rawBytes := mustHex(t, tc.wireHex)
			var arr [16]byte
			copy(arr[:], rawBytes)
			d := bson.Decimal128FromWireBytes(arr)
			if got := d.String(); got != tc.canonical {
				t.Fatalf("Decimal128FromWireBytes(%s).String() = %q, want %q", tc.wireHex, got, tc.canonical)
			}
			parsed, err := bson.ParseDecimal128(tc.canonical)
			if err != nil {
				t.Fatalf("ParseDecimal128(%q) failed: %v", tc.canonical, err)
			}
			wb := parsed.WireBytes()
			if hex.EncodeToString(wb[:]) != tc.wireHex {
				t.Fatalf("ParseDecimal128(%q).WireBytes() = %x, want %s", tc.canonical, wb, tc.wireHex)
			}
		})
	}

	// Signaling NaN and negative NaN with payload must format as "NaN".
	sNaN := bson.NewDecimal128(0xfe00_0000_0000_0123, 0x4567)
	if !sNaN.IsNaN() || !sNaN.IsSignalingNaN() || sNaN.String() != "NaN" {
		t.Fatalf("sNaN handling failed: IsNaN=%v IsSignaling=%v String=%q", sNaN.IsNaN(), sNaN.IsSignalingNaN(), sNaN.String())
	}

	// Non-canonical BID significands (> 10^34 - 1 and Case 2 11xx) must evaluate to 0 with preserved sign & exponent!
	nonCanonicalCase1 := bson.NewDecimal128((uint64(6176)<<49)|0x0001_FFFF_FFFF_FFFF, 0xFFFF_FFFF_FFFF_FFFF)
	if !nonCanonicalCase1.IsZero() || nonCanonicalCase1.String() != "0" {
		t.Fatalf("nonCanonicalCase1 = %q, want 0", nonCanonicalCase1.String())
	}
	nonCanonicalCase2Neg := bson.NewDecimal128((1<<63)|(0x3<<61)|(uint64(6176-2)<<47)|0x1234, 0x9999)
	if !nonCanonicalCase2Neg.IsZero() || nonCanonicalCase2Neg.String() != "-0.00" {
		t.Fatalf("nonCanonicalCase2Neg = %q, want -0.00", nonCanonicalCase2Neg.String())
	}

	// High-exponent clamping ("1E+6144" -> 10^33 * 10^6111) and subnormal exact clamping ("100E-6178" -> "1E-6176").
	clampedHigh, err := bson.ParseDecimal128("1E+6144")
	if err != nil || clampedHigh.String() != "1.000000000000000000000000000000000E+6144" {
		t.Fatalf("high clamping got %q, err=%v", clampedHigh.String(), err)
	}
	clampedSub, err := bson.ParseDecimal128("100E-6178")
	if err != nil || clampedSub.String() != "1E-6176" {
		t.Fatalf("subnormal clamping got %q, err=%v", clampedSub.String(), err)
	}

	// Inexact >34 digits rejected by ParseDecimal128, rounded half-even by ParseDecimal128Rounded.
	inexactStr := "1.2345678901234567890123456789012345" // 35 significant digits
	if _, err := bson.ParseDecimal128(inexactStr); !errors.Is(err, bson.ErrDecimal128Inexact) {
		t.Fatalf("expected ErrDecimal128Inexact, got %v", err)
	}
	rounded, err := bson.ParseDecimal128Rounded(inexactStr)
	if err != nil || rounded.String() != "1.234567890123456789012345678901234" {
		t.Fatalf("half-even round down to even 4 failed: got %q, err=%v", rounded.String(), err)
	}
	roundedOdd, err := bson.ParseDecimal128Rounded("1.2345678901234567890123456789012335")
	if err != nil || roundedOdd.String() != "1.234567890123456789012345678901234" {
		t.Fatalf("half-even round up from odd 3 failed: got %q, err=%v", roundedOdd.String(), err)
	}

	// Overflow / underflow / syntax errors.
	for _, bad := range []string{"", ".", "+.", "-.", "1.2.3", "1e", "1e+", "NaNa", "Infinity!", " 1.0"} {
		if _, err := bson.ParseDecimal128(bad); !errors.Is(err, bson.ErrDecimal128Syntax) {
			t.Fatalf("ParseDecimal128(%q) err=%v, want ErrDecimal128Syntax", bad, err)
		}
	}
	for _, outOfRange := range []string{"1E+6145", "1E-6177"} {
		if _, err := bson.ParseDecimal128(outOfRange); !errors.Is(err, bson.ErrDecimal128Range) {
			t.Fatalf("ParseDecimal128(%q) err=%v, want ErrDecimal128Range", outOfRange, err)
		}
	}

	// BigInt & numerical Cmp across different exponent quantums ("1.5" == "1.500", "-0" == "0").
	dA := bson.MustParseDecimal128("125.50")
	dB := bson.MustParseDecimal128("125.5")
	if cmp, err := dA.Cmp(dB); err != nil || cmp != 0 {
		t.Fatalf("Cmp(125.50, 125.5) = %d, err=%v; want 0", cmp, err)
	}
	bi, exp, err := dA.BigInt()
	if err != nil || bi.Cmp(big.NewInt(12550)) != 0 || exp != -2 {
		t.Fatalf("BigInt(125.50) = (%v, %d, %v), want (12550, -2, nil)", bi, exp, err)
	}
	rebuilt, err := bson.Decimal128FromBigInt(bi, exp)
	if err != nil || rebuilt.String() != "125.50" {
		t.Fatalf("Decimal128FromBigInt got %q, err=%v", rebuilt.String(), err)
	}
}

func TestObjectIDAndDateTimeEdgeCases(t *testing.T) {
	ts := time.Date(2026, 11, 3, 12, 30, 45, 0, time.UTC)
	id1 := bson.NewObjectIDFromTimestamp(ts)
	id2 := bson.NewObjectIDFromTimestamp(ts)
	if id1 == id2 {
		t.Fatal("consecutive ObjectIDs collided")
	}
	if !id1.Timestamp().Equal(ts) {
		t.Fatalf("ObjectID.Timestamp() = %v, want %v", id1.Timestamp(), ts)
	}
	if id1.ProcessUnique() != id2.ProcessUnique() {
		t.Fatal("process-unique 5-byte field changed within same process")
	}
	if (id1.Counter()+1)&0xFFFFFF != id2.Counter() {
		t.Fatalf("ObjectID 24-bit counter did not increment monotonically: %d -> %d", id1.Counter(), id2.Counter())
	}

	parsed, err := bson.ObjectIDFromHex(id1.Hex())
	if err != nil || parsed != id1 {
		t.Fatalf("ObjectIDFromHex round-trip failed: %v", err)
	}
	for _, badHex := range []string{"", "507f1f77bcf86cd79943901", "507f1f77bcf86cd7994390111", "507f1f77bcf86cd79943901z"} {
		if _, err := bson.ObjectIDFromHex(badHex); !errors.Is(err, bson.ErrInvalidHexObjectID) {
			t.Fatalf("ObjectIDFromHex(%q) err=%v, want ErrInvalidHexObjectID", badHex, err)
		}
	}

	// DateTime boundaries: pre-1970 negative ms, 0001-01-01, 9999-12-31, and Year 25000.
	edgeTimes := []time.Time{
		time.Date(1969, 12, 31, 23, 59, 59, 999_000_000, time.UTC),
		time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(9999, 12, 31, 23, 59, 59, 999_000_000, time.UTC),
		time.Date(25000, 6, 15, 8, 0, 0, 123_000_000, time.UTC),
	}
	for _, tm := range edgeTimes {
		dt, err := bson.NewDateTimeFromTime(tm)
		if err != nil {
			t.Fatalf("NewDateTimeFromTime(%v) failed: %v", tm, err)
		}
		if !dt.Time().Equal(tm) {
			t.Fatalf("DateTime round-trip = %v, want %v", dt.Time(), tm)
		}
	}
}
