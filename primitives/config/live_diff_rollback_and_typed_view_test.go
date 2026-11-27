package config

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type samplePoolSettings struct {
	MaxConns int    `config:"max_conns"`
	Region   string `config:"region"`
}

func TestDiffSnapshotsSecretRedactionGuardedRollbackAndLiveStruct(t *testing.T) {
	ctx := context.Background()
	cfg, err := LoadSources(ctx, LoadOptions{}, MapSource(map[string]any{
		"database": map[string]any{
			"max_conns": 25,
			"region":    "us-east-1",
			"password":  "super-secret-v1",
		},
		"feature": map[string]any{
			"canary": false,
		},
	}))
	if err != nil {
		t.Fatalf("LoadSources: %v", err)
	}

	ls, err := NewLiveStruct[samplePoolSettings](cfg, "database")
	if err != nil {
		t.Fatalf("NewLiveStruct: %v", err)
	}
	if got := ls.Load(); got.MaxConns != 25 || got.Region != "us-east-1" {
		t.Fatalf("unexpected initial LiveStruct: %+v", got)
	}

	gr := NewGuardedReloader(cfg, 8)
	gr.RegisterAdmissionHook(func(_ context.Context, _, candidate *Snapshot, _ SnapshotDiff) error {
		mc, _ := candidate.Int("database.max_conns", 0)
		if mc <= 0 || mc > 500 {
			return errors.New("database.max_conns out of safe [1,500] bounds")
		}
		return nil
	})

	dbNotifs := 0
	mailNotifs := 0
	unsubDB := gr.SubscribePrefix("database", func(_ SnapshotDiff) { dbNotifs++ })
	defer unsubDB()
	unsubMail := gr.SubscribePrefix("smtp", func(_ SnapshotDiff) { mailNotifs++ })
	defer unsubMail()

	// 1. Valid reload -> secret redacted in diff, LiveStruct auto-updates, only "database" subscriber fires
	diff, err := gr.ReloadOrReplace(ctx, MapSource(map[string]any{
		"database": map[string]any{
			"max_conns": 64,
			"region":    "eu-west-1",
			"password":  "super-secret-v2",
		},
		"feature": map[string]any{
			"canary": false,
		},
	}))
	if err != nil {
		t.Fatalf("ReloadOrReplace v2: %v", err)
	}
	for _, ch := range diff.Changes {
		if strings.Contains(ch.OldRedacted, "super-secret") || strings.Contains(ch.NewRedacted, "super-secret") {
			t.Fatalf("secret leaked in SnapshotDiff: %+v", ch)
		}
		if ch.Key == "DATABASE_PASSWORD" && (!ch.Sensitive || ch.NewRedacted != RedactedMask) {
			t.Fatalf("expected DATABASE_PASSWORD redacted as %q, got %+v", RedactedMask, ch)
		}
	}
	if dbNotifs != 1 || mailNotifs != 0 {
		t.Fatalf("expected dbNotifs=1 mailNotifs=0, got db=%d mail=%d", dbNotifs, mailNotifs)
	}
	if got := ls.Load(); got.MaxConns != 64 || got.Region != "eu-west-1" {
		t.Fatalf("LiveStruct did not refresh on v2: %+v", got)
	}

	// 2. Rejected candidate (max_conns=9999) -> admission hook aborts BEFORE swapping active snapshot!
	if _, err := gr.ReloadOrReplace(ctx, MapSource(map[string]any{
		"database": map[string]any{
			"max_conns": 9999,
			"region":    "ap-south-1",
			"password":  "super-secret-v3",
		},
	})); err == nil {
		t.Fatalf("expected admission hook rejection for max_conns=9999")
	}
	if got := ls.Load(); got.MaxConns != 64 || got.Region != "eu-west-1" {
		t.Fatalf("active LiveStruct corrupted by rejected candidate: %+v", got)
	}

	// 3. Atomic Rollback -> restores v1 values with monotonically higher Snapshot.Version
	restored, err := gr.Rollback(ctx)
	if err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if restored.Version() <= 2 {
		t.Fatalf("expected monotonic rollback version > 2, got %d", restored.Version())
	}
	if got := ls.Load(); got.MaxConns != 25 || got.Region != "us-east-1" {
		t.Fatalf("LiveStruct did not observe Rollback: %+v", got)
	}
}

func BenchmarkLiveStructHotPathLoad(b *testing.B) {
	cfg, _ := LoadSources(context.Background(), LoadOptions{}, MapSource(map[string]any{
		"database": map[string]any{
			"max_conns": 128,
			"region":    "us-east-1",
		},
	}))
	ls, err := NewLiveStruct[samplePoolSettings](cfg, "database")
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		v := ls.Load()
		if v.MaxConns != 128 {
			b.Fatal(v.MaxConns)
		}
	}
}
