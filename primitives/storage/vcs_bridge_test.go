package storage

import (
	"bytes"
	"context"
	"testing"
)

func TestSnapshotAndRestoreVersionedTree(t *testing.T) {
	ctx := context.Background()
	st, err := New(Options{
		RootDir:          t.TempDir(),
		MaxFileSize:      1024 * 1024,
		AllowedMIMETypes: []string{"text/plain"},
		Deduplicate:      true,
	})
	if err != nil {
		t.Fatalf("New storage failed: %v", err)
	}

	if _, err := st.Put(ctx, "usr_cms", "article.md", bytes.NewReader([]byte("# Draft 1\n")), nil); err != nil {
		t.Fatalf("Put 1 failed: %v", err)
	}
	snap1, err := st.SnapshotFilesForOwner(ctx, "usr_cms")
	if err != nil {
		t.Fatalf("SnapshotFilesForOwner failed: %v", err)
	}
	if len(snap1.Entries) != 1 || string(snap1.Blobs["article.md"]) != "# Draft 1\n" {
		t.Fatalf("unexpected snap1: %+v", snap1)
	}

	st2, err := New(Options{
		RootDir:          t.TempDir(),
		MaxFileSize:      1024 * 1024,
		AllowedMIMETypes: []string{"text/plain"},
		Deduplicate:      true,
	})
	if err != nil {
		t.Fatalf("New storage 2 failed: %v", err)
	}
	restored, err := st2.RestoreVersionedSnapshot(ctx, "usr_cms", snap1.Blobs)
	if err != nil || len(restored) != 1 {
		t.Fatalf("RestoreVersionedSnapshot failed: %v (len=%d)", err, len(restored))
	}
}
