package redis

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestMiniServerOnlineSnapshotAndHotCredentialRotation(t *testing.T) {
	ctx := context.Background()
	srv1, err := NewMiniServer(MiniServerOptions{
		Username: "appuser",
		Password: "initial-secret-password-1",
	})
	if err != nil {
		t.Fatalf("NewMiniServer(srv1): %v", err)
	}
	defer srv1.Close()

	cli1 := NewClient(Options{
		Addr:     srv1.Addr(),
		Username: "appuser",
		Password: "initial-secret-password-1",
	})
	defer cli1.Close()

	if err := cli1.Set(ctx, "tenant:1:plan", "growth", 30*time.Second); err != nil {
		t.Fatalf("Set string: %v", err)
	}
	if _, err := cli1.HSet(ctx, "tenant:1:meta", "region", "nyc3", "tier", "prod"); err != nil {
		t.Fatalf("HSet: %v", err)
	}
	if _, err := cli1.RPush(ctx, "tenant:1:jobs", "job-a", "job-b"); err != nil {
		t.Fatalf("RPush: %v", err)
	}
	if _, err := cli1.SAdd(ctx, "tenant:1:hosts", "srv-1", "srv-2"); err != nil {
		t.Fatalf("SAdd: %v", err)
	}

	// Rotate credentials with a 250ms overlap grace window and verify BOTH old and new passwords authenticate during grace!
	ver := srv1.RotateCredentials("appuser", "rotated-secret-password-2", "", 250*time.Millisecond)
	if ver != 1 {
		t.Fatalf("expected credential version 1, got %d", ver)
	}
	st := srv1.Stats()
	if !st.GraceActive || st.KeysTotal != 4 {
		t.Fatalf("unexpected stats after rotation: %+v", st)
	}

	cliGrace := NewClient(Options{
		Addr:     srv1.Addr(),
		Username: "appuser",
		Password: "initial-secret-password-1",
	})
	if err := cliGrace.Ping(ctx); err != nil {
		t.Fatalf("expected previous password to succeed during grace window: %v", err)
	}
	_ = cliGrace.Close()

	cliNew := NewClient(Options{
		Addr:     srv1.Addr(),
		Username: "appuser",
		Password: "rotated-secret-password-2",
	})
	defer cliNew.Close()
	if err := cliNew.Ping(ctx); err != nil {
		t.Fatalf("expected new password to succeed immediately: %v", err)
	}

	// Wait for grace window to expire -> old password must be rejected!
	time.Sleep(280 * time.Millisecond)
	cliExpired := NewClient(Options{
		Addr:     srv1.Addr(),
		Username: "appuser",
		Password: "initial-secret-password-1",
	})
	expErr := cliExpired.Ping(ctx)
	_ = cliExpired.Close()
	if expErr == nil {
		t.Fatalf("expected expired grace password to be rejected")
	}

	// Export online snapshot to disk and restore into a brand-new MiniServer instance!
	snapPath := filepath.Join(t.TempDir(), "backing.rgsnap")
	shaHex, sizeBytes, err := srv1.ExportSnapshotFile(snapPath)
	if err != nil || shaHex == "" || sizeBytes <= 0 {
		t.Fatalf("ExportSnapshotFile: err=%v sha=%q size=%d", err, shaHex, sizeBytes)
	}

	// Tampered bytes must be rejected with ErrSnapshotCorrupt
	rawSnap, _, _ := srv1.ExportSnapshot()
	tampered := append([]byte(nil), rawSnap...)
	tampered[len(tampered)-2] ^= 0xFF

	srv2, err := NewMiniServer(MiniServerOptions{
		Username: "restored",
		Password: "restored-password",
	})
	if err != nil {
		t.Fatalf("NewMiniServer(srv2): %v", err)
	}
	defer srv2.Close()

	if err := srv2.RestoreSnapshot(tampered); !errors.Is(err, ErrSnapshotCorrupt) {
		t.Fatalf("expected ErrSnapshotCorrupt on tampered snapshot, got %v", err)
	}
	if err := srv2.RestoreSnapshotFile(snapPath); err != nil {
		t.Fatalf("RestoreSnapshotFile: %v", err)
	}

	cli2 := NewClient(Options{
		Addr:     srv2.Addr(),
		Username: "restored",
		Password: "restored-password",
	})
	defer cli2.Close()

	gotPlan, ok, err := cli2.GetFound(ctx, "tenant:1:plan")
	if err != nil || !ok || gotPlan != "growth" {
		t.Fatalf("restored string mismatch: got=%q ok=%v err=%v", gotPlan, ok, err)
	}
	ttl, err := cli2.PTTL(ctx, "tenant:1:plan")
	if err != nil || ttl <= 0 {
		t.Fatalf("expected positive restored TTL, got %v (err=%v)", ttl, err)
	}
	gotRegion, err := cli2.HGet(ctx, "tenant:1:meta", "region")
	if err != nil || gotRegion != "nyc3" {
		t.Fatalf("restored hash mismatch: got=%q err=%v", gotRegion, err)
	}
	gotJobs, err := cli2.LRange(ctx, "tenant:1:jobs", 0, -1)
	if err != nil || len(gotJobs) != 2 || gotJobs[0] != "job-a" || gotJobs[1] != "job-b" {
		t.Fatalf("restored list mismatch: got=%v err=%v", gotJobs, err)
	}
}
