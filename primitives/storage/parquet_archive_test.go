package storage

import (
	"context"
	"encoding/binary"
	"hash/crc32"
	"testing"
)

func TestStoreColumnarArchive(t *testing.T) {
	st, err := New(Options{
		RootDir:          t.TempDir(),
		MaxFileSize:      1024 * 1024,
		AllowedMIMETypes: []string{"application/octet-stream", "text/plain"},
	})
	if err != nil {
		t.Fatalf("New storage failed: %v", err)
	}
	footer := []byte(`{"schema":[],"row_groups":[]}`)
	var raw []byte
	raw = append(raw, []byte("RGPQ")...)
	raw = append(raw, footer...)
	var tail [12]byte
	binary.LittleEndian.PutUint32(tail[0:4], uint32(len(footer)))
	binary.LittleEndian.PutUint32(tail[4:8], crc32.ChecksumIEEE(footer))
	copy(tail[8:12], "RGPQ")
	raw = append(raw, tail[:]...)

	fm, err := st.StoreColumnarArchive(context.Background(), "analytics", "events.rgpq", raw)
	if err != nil || fm.Attributes["format"] != "rgpq-columnar" {
		t.Fatalf("StoreColumnarArchive failed: fm=%+v err=%v", fm, err)
	}
}
