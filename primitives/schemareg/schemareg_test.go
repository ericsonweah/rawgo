package schemareg

import (
	"errors"
	"testing"
)

func TestSchemaRegistryCompatibilityUpcastingDowncastingAndCDCLogMiner(t *testing.T) {
	reg := NewSchemaRegistry(CompatFullTransitive)

	// 1. Register v1 of "orders.value"
	v1Def := SchemaDef{
		Name:      "OrderPlaced",
		Namespace: "rawgo.commerce",
		Format:    FormatAvro,
		Fields: []FieldDef{
			{Name: "order_id", Type: TypeString, Required: true},
			{Name: "amount_cents", Type: TypeInt64, Required: true},
		},
	}
	v1Reg, err := reg.Register("orders.value", v1Def)
	if err != nil || v1Reg.Version != 1 || v1Reg.ID != 1 {
		t.Fatalf("Register v1 failed: reg=%+v err=%v", v1Reg, err)
	}

	// 2. Attempt incompatible evolution under FULL_TRANSITIVE: adding a required field WITHOUT a default value
	badV2 := SchemaDef{
		Name:      "OrderPlaced",
		Namespace: "rawgo.commerce",
		Format:    FormatAvro,
		Fields: []FieldDef{
			{Name: "order_id", Type: TypeString, Required: true},
			{Name: "amount_cents", Type: TypeInt64, Required: true},
			{Name: "currency", Type: TypeString, Required: true, HasDefault: false},
		},
	}
	if _, err := reg.Register("orders.value", badV2); !errors.Is(err, ErrIncompatibleSchema) {
		t.Fatalf("expected ErrIncompatibleSchema when adding required field without default, got %v", err)
	}

	// 3. Register compatible v2 (currency has default "USD") and v3 (adds priority_tier with default "STANDARD")
	v2Def := SchemaDef{
		Name:      "OrderPlaced",
		Namespace: "rawgo.commerce",
		Format:    FormatAvro,
		Fields: []FieldDef{
			{Name: "order_id", Type: TypeString, Required: true},
			{Name: "amount_cents", Type: TypeInt64, Required: true},
			{Name: "currency", Type: TypeString, Required: true, HasDefault: true, DefaultValue: "USD"},
		},
	}
	v2Reg, err := reg.Register("orders.value", v2Def)
	if err != nil || v2Reg.Version != 2 {
		t.Fatalf("Register v2 failed: %v", err)
	}

	v3Def := SchemaDef{
		Name:      "OrderPlaced",
		Namespace: "rawgo.commerce",
		Format:    FormatAvro,
		Fields: []FieldDef{
			{Name: "order_id", Type: TypeString, Required: true},
			{Name: "amount_cents", Type: TypeInt64, Required: true},
			{Name: "currency", Type: TypeString, Required: true, HasDefault: true, DefaultValue: "USD"},
			{Name: "priority_tier", Type: TypeEnum, Required: true, HasDefault: true, DefaultValue: "STANDARD", EnumSymbols: []string{"STANDARD", "EXPRESS", "INSTANT"}},
		},
	}
	v3Reg, err := reg.Register("orders.value", v3Def)
	if err != nil || v3Reg.Version != 3 {
		t.Fatalf("Register v3 failed: %v", err)
	}

	// 4. Test Upcasting (v1 -> v3) and Downcasting (v3 -> v1) via SchemaMigrator
	migrator := NewSchemaMigrator(reg)
	upcasted, err := migrator.Transform("orders.value", 1, 3, map[string]any{
		"order_id":     "ord-900",
		"amount_cents": int64(25000),
	})
	if err != nil {
		t.Fatalf("Transform v1->v3 failed: %v", err)
	}
	if upcasted["currency"] != "USD" || upcasted["priority_tier"] != "STANDARD" {
		t.Fatalf("expected default injection on v1->v3 upcast, got %+v", upcasted)
	}

	downcasted, err := migrator.Transform("orders.value", 3, 1, upcasted)
	if err != nil {
		t.Fatalf("Transform v3->v1 failed: %v", err)
	}
	if _, hasCurrency := downcasted["currency"]; hasCurrency {
		t.Fatalf("expected v1 downcast to project away v2/v3 fields, got %+v", downcasted)
	}

	// 5. Test CDCLogMiner with uncommitted filtering, automatic v1->v3 upcasting, 5-byte wire framing, deduplication, and DLQ
	miner := NewCDCLogMiner(reg, migrator)
	miner.RegisterRoute(OutboxRoute{
		Subject:             "orders.value",
		Topic:               "cdc.commerce.orders.v3",
		TargetSchemaVersion: 3,
	})

	envelopes, err := miner.MineBatch([]WALChangeEvent{
		// Uncommitted transaction -> must be ignored
		{
			LSN: 10, TxID: "tx-uncommitted", Committed: false, Subject: "orders.value", SchemaVersion: 1,
			Key: "ord-0", After: map[string]any{"order_id": "ord-0", "amount_cents": 100},
		},
		// Valid v1 committed event -> must be upcasted to v3 and framed with v3 SchemaID
		{
			LSN: 11, TxID: "tx-101", Committed: true, Table: "orders", Operation: "INSERT",
			Subject: "orders.value", SchemaVersion: 1, Key: "ord-101",
			After: map[string]any{"order_id": "ord-101", "amount_cents": 49900},
		},
		// Duplicate replay of LSN 11 -> must be deduplicated
		{
			LSN: 11, TxID: "tx-101", Committed: true, Table: "orders", Operation: "INSERT",
			Subject: "orders.value", SchemaVersion: 1, Key: "ord-101",
			After: map[string]any{"order_id": "ord-101", "amount_cents": 49900},
		},
		// Invalid event missing required order_id -> must be routed to Dead-Letter Queue while advancing LSN
		{
			LSN: 12, TxID: "tx-102", Committed: true, Table: "orders", Operation: "INSERT",
			Subject: "orders.value", SchemaVersion: 1, Key: "ord-bad",
			After: map[string]any{"amount_cents": 1000},
		},
	})
	if err != nil {
		t.Fatalf("MineBatch failed: %v", err)
	}
	if len(envelopes) != 1 {
		t.Fatalf("expected exactly 1 routed envelope, got %d", len(envelopes))
	}
	env := envelopes[0]
	if env.Topic != "cdc.commerce.orders.v3" || env.SchemaID != v3Reg.ID || env.SchemaVersion != 3 {
		t.Fatalf("unexpected envelope metadata: %+v", env)
	}
	decodedID, decodedPayload, err := DecodeWirePayload(env.WireFrame)
	if err != nil || decodedID != v3Reg.ID || decodedPayload["currency"] != "USD" || decodedPayload["priority_tier"] != "STANDARD" {
		t.Fatalf("DecodeWirePayload mismatch: id=%d payload=%+v err=%v", decodedID, decodedPayload, err)
	}
	if miner.CheckpointLSN() != 12 || len(miner.DeadLetters()) != 1 {
		t.Fatalf("expected CheckpointLSN=12 and 1 DLQ entry, got lsn=%d dlq=%d", miner.CheckpointLSN(), len(miner.DeadLetters()))
	}
}
