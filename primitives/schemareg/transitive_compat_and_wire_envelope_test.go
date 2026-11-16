package schemareg

import (
	"bytes"
	"errors"
	"testing"
)

func TestTransitiveCompatibilityLatticeAndStructuredViolations(t *testing.T) {
	// 1. Prove BACKWARD vs BACKWARD_TRANSITIVE difference across v1 -> v2 -> v3:
	// v1: {id(tag=1, req), legacy_code(tag=2, req, no default)}
	// v2: {id(tag=1, req), legacy_code(tag=2, optional/has_default="N/A")} (compatible with v1!)
	// v3: drops legacy_code, then v4 re-adds legacy_code as int OR test FORWARD vs FORWARD_TRANSITIVE:
	// Even clearer classic BACKWARD vs BACKWARD_TRANSITIVE example:
	// v1 has {id: string, tier: enum[FREE, PRO, ENTERPRISE]}
	// Under CompatNone or separate history `[v1, v2]` where v2 narrowed writers to `[FREE, PRO]`,
	// candidate v3 supporting `[FREE, PRO]` is BACKWARD-compatible with v2 (latest),
	// yet FAILS BACKWARD_TRANSITIVE against v1 because v1 writers emitted "ENTERPRISE"!
	v1 := SchemaDef{
		Name:   "Subscription",
		Format: FormatAvro,
		Fields: []FieldDef{
			{Name: "sub_id", Tag: 1, Type: TypeString, Required: true},
			{Name: "tier", Tag: 2, Type: TypeEnum, Required: true, EnumSymbols: []string{"FREE", "PRO", "ENTERPRISE"}},
			{Name: "quota", Tag: 3, Type: TypeInt64, Required: true},
			{Name: "notes", Tag: 4, Type: TypeString, Nullable: true},
			{Name: "payload_ref", Tag: 5, Type: TypeUnion, UnionTypes: []FieldType{TypeString, TypeBytes}},
		},
	}
	v2 := SchemaDef{
		Name:   "Subscription",
		Format: FormatAvro,
		Fields: []FieldDef{
			{Name: "sub_id", Tag: 1, Type: TypeString, Required: true},
			{Name: "tier", Tag: 2, Type: TypeEnum, Required: true, EnumSymbols: []string{"FREE", "PRO"}},
			{Name: "quota", Tag: 3, Type: TypeInt64, Required: true},
		},
	}
	candidateV3 := SchemaDef{
		Name:   "Subscription",
		Format: FormatAvro,
		Fields: []FieldDef{
			{Name: "sub_id", Tag: 1, Type: TypeString, Required: true},
			{Name: "tier", Tag: 2, Type: TypeEnum, Required: true, EnumSymbols: []string{"FREE", "PRO"}},
			{Name: "quota", Tag: 3, Type: TypeInt64, Required: true},
		},
	}

	// Non-transitive BACKWARD checks only against v2 -> compatible!
	if rep, err := EvaluateCompatibility(CompatBackward, []SchemaDef{v1, v2}, candidateV3); err != nil || !rep.Compatible {
		t.Fatalf("expected CompatBackward against latest v2 to pass, got err=%v", err)
	}
	// Transitive BACKWARD_TRANSITIVE checks against v1 AND v2 -> catches missing "ENTERPRISE" enum symbol from v1!
	rep, err := EvaluateCompatibility(CompatBackwardTransitive, []SchemaDef{v1, v2}, candidateV3)
	if !errors.Is(err, ErrIncompatibleSchema) || rep.Compatible || len(rep.Violations) == 0 {
		t.Fatalf("expected CompatBackwardTransitive to fail against v1, got rep=%+v err=%v", rep, err)
	}
	if rep.Violations[0].Code != ViolationEnumNarrowing || rep.Violations[0].SubjectVersion != 1 {
		t.Fatalf("expected ViolationEnumNarrowing at v1, got %+v", rep.Violations[0])
	}

	// 2. Test all remaining structured violation codes against v1:
	badCandidate := SchemaDef{
		Name:   "Subscription",
		Format: FormatAvro,
		Fields: []FieldDef{
			{Name: "sub_id", Tag: 1, Type: TypeString, Required: true},
			{Name: "tier", Tag: 2, Type: TypeEnum, Required: true, EnumSymbols: []string{"FREE", "PRO", "ENTERPRISE"}},
			// Narrowing numeric long -> int!
			{Name: "quota", Tag: 3, Type: TypeInt32, Required: true},
			// Making nullable field non-nullable without default AND reusing tag 4 for unrelated field in another test:
			{Name: "notes", Tag: 4, Type: TypeString, Nullable: false, Required: true},
			// Removing "bytes" branch from union!
			{Name: "payload_ref", Tag: 5, Type: TypeUnion, UnionTypes: []FieldType{TypeString}},
			// Adding required field without default!
			{Name: "region", Tag: 6, Type: TypeString, Required: true, HasDefault: false},
		},
	}

	fullRep, err := EvaluateCompatibility(CompatBackward, []SchemaDef{v1}, badCandidate)
	if !errors.Is(err, ErrIncompatibleSchema) {
		t.Fatalf("expected ErrIncompatibleSchema, got %v", err)
	}
	seenCodes := make(map[ViolationCode]bool)
	for _, v := range fullRep.Violations {
		seenCodes[v.Code] = true
	}
	for _, wantCode := range []ViolationCode{
		ViolationTypeNarrowing,
		ViolationNullabilityIncompatible,
		ViolationUnionIncompatible,
		ViolationMissingRequiredDefault,
	} {
		if !seenCodes[wantCode] {
			t.Fatalf("expected violation code %s in %+v", wantCode, fullRep.Violations)
		}
	}

	// 3. Test Field Tag Reuse across multi-version history (tag=4 used by "notes" in v1, dropped in v2, reused by "coupon_id" in v3):
	tagReuseV3 := SchemaDef{
		Name:   "Subscription",
		Format: FormatAvro,
		Fields: []FieldDef{
			{Name: "sub_id", Tag: 1, Type: TypeString, Required: true},
			{Name: "tier", Tag: 2, Type: TypeEnum, Required: true, EnumSymbols: []string{"FREE", "PRO", "ENTERPRISE"}},
			{Name: "quota", Tag: 3, Type: TypeInt64, Required: true},
			{Name: "coupon_id", Tag: 4, Type: TypeString, Required: false}, // Reuses v1's tag 4!
		},
	}
	tagRep, err := EvaluateCompatibility(CompatBackwardTransitive, []SchemaDef{v1, v2}, tagReuseV3)
	if !errors.Is(err, ErrIncompatibleSchema) || len(tagRep.Violations) == 0 || tagRep.Violations[0].Code != ViolationFieldTagReuse {
		t.Fatalf("expected ViolationFieldTagReuse against v1 tag 4, got rep=%+v err=%v", tagRep, err)
	}

	// 4. Test FORWARD and FORWARD_TRANSITIVE (widening int -> long fails FORWARD because old int reader cannot read new long writer).
	vInt := SchemaDef{
		Name: "Metric", Fields: []FieldDef{{Name: "val", Tag: 1, Type: TypeInt32, Required: true}},
	}
	vLong := SchemaDef{
		Name: "Metric", Fields: []FieldDef{{Name: "val", Tag: 1, Type: TypeInt64, Required: true}},
	}
	if _, err := EvaluateCompatibility(CompatBackward, []SchemaDef{vInt}, vLong); err != nil {
		t.Fatalf("widening int->long must pass CompatBackward: %v", err)
	}
	if _, err := EvaluateCompatibility(CompatForward, []SchemaDef{vInt}, vLong); !errors.Is(err, ErrIncompatibleSchema) {
		t.Fatalf("widening int->long must fail CompatForward, got %v", err)
	}
	if _, err := EvaluateCompatibility(CompatNone, []SchemaDef{vInt}, vLong); err != nil {
		t.Fatalf("CompatNone must permit arbitrary schema changes: %v", err)
	}
}

func TestCanonicalSchemaFingerprintAndSchemaIDDeduplication(t *testing.T) {
	schemaWithCommentsAndFormatting := `
	// Account event schema with single-line & block comments
	{
		"doc": "Top-level documentation ignored by canonical fingerprint",
		"namespace": "rawgo.ledger",
		"type": "record",
		"name": "LedgerPosted",
		/* Fields in reverse alphabetical order with primitive object wrapper */
		"fields": [
			{
				"default": "https://ledger.rawgo.dev // preserve URL inside quotes!",
				"name": "source_uri",
				"doc": "URI comment",
				"type": { "type": "string" },
				"aliases": ["uri_v0", "origin_uri"]
			},
			{
				"type": "long",
				"name": "amount_minor"
			}
		]
	}`

	schemaCompactReordered := `{"fields":[{"name":"amount_minor","type":"long"},{"aliases":["origin_uri","uri_v0"],"default":"https://ledger.rawgo.dev // preserve URL inside quotes!","name":"source_uri","type":"string"}],"name":"LedgerPosted","namespace":"rawgo.ledger","type":"record"}`

	fp1, err := CanonicalSchemaFingerprint(schemaWithCommentsAndFormatting)
	if err != nil {
		t.Fatalf("CanonicalSchemaFingerprint(1) failed: %v", err)
	}
	fp2, err := CanonicalSchemaFingerprint(schemaCompactReordered)
	if err != nil {
		t.Fatalf("CanonicalSchemaFingerprint(2) failed: %v", err)
	}
	if fp1 != fp2 {
		t.Fatalf("equivalent schemas produced different fingerprints:\nfp1=%s\nfp2=%s", fp1, fp2)
	}

	reg := NewSchemaRegistry(CompatFullTransitive)
	r1, err := reg.RegisterRawSchema("ledger.events", schemaWithCommentsAndFormatting)
	if err != nil {
		t.Fatalf("RegisterRawSchema(1) failed: %v", err)
	}
	r2, err := reg.RegisterRawSchema("ledger.events", schemaCompactReordered)
	if err != nil {
		t.Fatalf("RegisterRawSchema(2) failed: %v", err)
	}
	if r1.ID != r2.ID || r1.Version != 1 || r2.Version != 1 {
		t.Fatalf("expected equivalent schemas to deduplicate to identical SchemaID & Version, got r1=%+v r2=%+v", r1, r2)
	}
}

func TestConfluentWireFramingAndBidirectionalMultiHopSchemaLens(t *testing.T) {
	// 1. 5-byte binary wire framing (0x00 + big-endian uint32 SchemaID + binary payload)
	rawBinary := []byte{0xa2, 0x01, 0x64, 0x6f, 0x72, 0x64, 0x31, 0x02, 0x19, 0x03, 0xe8}
	framed, err := EncodeSchemaFramedPayload(42, rawBinary)
	if err != nil {
		t.Fatalf("EncodeSchemaFramedPayload failed: %v", err)
	}
	if len(framed) != 5+len(rawBinary) || framed[0] != 0x00 || framed[4] != 42 {
		t.Fatalf("unexpected 5-byte wire header: %x", framed[:5])
	}
	gotID, gotPayload, err := DecodeSchemaFramedPayload(framed)
	if err != nil || gotID != 42 || !bytes.Equal(gotPayload, rawBinary) {
		t.Fatalf("DecodeSchemaFramedPayload mismatch: id=%d payload=%x err=%v", gotID, gotPayload, err)
	}
	if _, err := EncodeSchemaFramedPayload(0, rawBinary); !errors.Is(err, ErrInvalidWireFrame) {
		t.Fatalf("expected ErrInvalidWireFrame for schemaID=0, got %v", err)
	}
	if _, _, err := DecodeSchemaFramedPayload([]byte{0x01, 0, 0, 0, 1}); !errors.Is(err, ErrInvalidWireFrame) {
		t.Fatalf("expected ErrInvalidWireFrame for wrong magic byte, got %v", err)
	}

	// 2. Multi-hop Bidirectional Schema Lens / Projection across v1 <-> v2 <-> v3 <-> v4!
	reg := NewSchemaRegistry(CompatNone)

	// v1: {cust_id: string, total_cents: int, legacy_flag: boolean, status: enum[NEW, DONE]}
	_, _ = reg.Register("invoices", SchemaDef{
		Name: "Invoice",
		Fields: []FieldDef{
			{Name: "cust_id", Tag: 1, Type: TypeString, Required: true},
			{Name: "total_cents", Tag: 2, Type: TypeInt32, Required: true},
			{Name: "legacy_flag", Tag: 3, Type: TypeBool, Required: true},
			{Name: "status", Tag: 4, Type: TypeEnum, Required: true, EnumSymbols: []string{"NEW", "DONE"}},
		},
	})
	// v2: renames cust_id -> customer_id (via Aliases), widens total_cents int -> long, drops legacy_flag
	_, _ = reg.Register("invoices", SchemaDef{
		Name: "Invoice",
		Fields: []FieldDef{
			{Name: "customer_id", Tag: 1, Type: TypeString, Required: true, Aliases: []string{"cust_id"}},
			{Name: "total_cents", Tag: 2, Type: TypeInt64, Required: true},
			{Name: "status", Tag: 4, Type: TypeEnum, Required: true, EnumSymbols: []string{"NEW", "DONE"}},
		},
	})
	// v3: adds currency with default "USD", maps status enum NEW->OPEN, DONE->SETTLED
	_, _ = reg.Register("invoices", SchemaDef{
		Name: "Invoice",
		Fields: []FieldDef{
			{Name: "customer_id", Tag: 1, Type: TypeString, Required: true},
			{Name: "total_cents", Tag: 2, Type: TypeInt64, Required: true},
			{Name: "currency", Tag: 5, Type: TypeString, Required: true, HasDefault: true, DefaultValue: "USD"},
			{Name: "status", Tag: 4, Type: TypeEnum, Required: true, EnumSymbols: []string{"OPEN", "SETTLED"}},
		},
	})
	// v4: renames total_cents -> amount_minor via declarative lens, adds tax_bps with default int32(0)
	_, _ = reg.Register("invoices", SchemaDef{
		Name: "Invoice",
		Fields: []FieldDef{
			{Name: "customer_id", Tag: 1, Type: TypeString, Required: true},
			{Name: "amount_minor", Tag: 2, Type: TypeInt64, Required: true},
			{Name: "currency", Tag: 5, Type: TypeString, Required: true, HasDefault: true, DefaultValue: "USD"},
			{Name: "tax_bps", Tag: 6, Type: TypeInt32, Required: true, HasDefault: true, DefaultValue: int32(0)},
			{Name: "status", Tag: 4, Type: TypeEnum, Required: true, EnumSymbols: []string{"OPEN", "SETTLED"}},
		},
	})

	lenses := []SchemaLens{
		{
			FromVersion: 1,
			ToVersion:   2,
			Rules: []FieldLensRule{
				{Op: LensDrop, Field: "legacy_flag", BackwardDefault: false},
			},
		},
		{
			FromVersion: 2,
			ToVersion:   3,
			Rules: []FieldLensRule{
				{Op: LensDefault, Field: "currency", ForwardDefault: "USD"},
				{Op: LensMapEnum, Field: "status", ForwardValueMap: map[string]string{"NEW": "OPEN", "DONE": "SETTLED"}},
			},
		},
		{
			FromVersion: 3,
			ToVersion:   4,
			Rules: []FieldLensRule{
				{Op: LensRename, Field: "total_cents", TargetField: "amount_minor"},
				{Op: LensDefault, Field: "tax_bps", ForwardDefault: int32(0)},
			},
		},
	}

	v1Record := map[string]any{
		"cust_id":     "cust-884",
		"total_cents": int32(19900),
		"legacy_flag": true,
		"status":      "DONE",
	}

	// Forward multi-hop projection v1 -> v4
	v4Projected, err := ProjectRecordBetweenVersions(reg, "invoices", 1, 4, v1Record, lenses...)
	if err != nil {
		t.Fatalf("ProjectRecordBetweenVersions(1 -> 4) failed: %v", err)
	}
	if v4Projected["customer_id"] != "cust-884" ||
		v4Projected["amount_minor"] != int64(19900) ||
		v4Projected["currency"] != "USD" ||
		v4Projected["tax_bps"] != int32(0) ||
		v4Projected["status"] != "SETTLED" {
		t.Fatalf("unexpected v4 projected record: %+v", v4Projected)
	}
	if _, hasLegacy := v4Projected["legacy_flag"]; hasLegacy {
		t.Fatalf("expected legacy_flag to be dropped in v4, got %+v", v4Projected)
	}

	// Backward multi-hop projection v4 -> v1 (reversing renames, enum mappings, type coercions, drops, and restoring fallback!)
	v1RoundTrip, err := ProjectRecordBetweenVersions(reg, "invoices", 4, 1, v4Projected, lenses...)
	if err != nil {
		t.Fatalf("ProjectRecordBetweenVersions(4 -> 1) failed: %v", err)
	}
	if v1RoundTrip["cust_id"] != "cust-884" ||
		v1RoundTrip["total_cents"] != int32(19900) ||
		v1RoundTrip["legacy_flag"] != false ||
		v1RoundTrip["status"] != "DONE" {
		t.Fatalf("unexpected v1 downcast projected record: %+v", v1RoundTrip)
	}
	if _, hasV4Field := v1RoundTrip["currency"]; hasV4Field {
		t.Fatalf("expected v3/v4 currency field to be dropped on downcast to v1: %+v", v1RoundTrip)
	}
}

func BenchmarkSchemaRegV02(b *testing.B) {
	rawSchema := `{"type":"record","name":"Order","namespace":"rawgo","fields":[{"name":"id","type":"string"},{"name":"amt","type":"long","default":0}]}`
	b.Run("CanonicalSchemaFingerprint", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := CanonicalSchemaFingerprint(rawSchema); err != nil {
				b.Fatal(err)
			}
		}
	})

	payload := []byte(`{"id":"ord-1","amt":500}`)
	b.Run("EncodeDecodeWireFrame", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			f, err := EncodeSchemaFramedPayload(7, payload)
			if err != nil {
				b.Fatal(err)
			}
			if _, _, err := DecodeSchemaFramedPayload(f); err != nil {
				b.Fatal(err)
			}
		}
	})
}
