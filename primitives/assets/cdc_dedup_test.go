package assets

import (
	"bytes"
	"testing"
)

func TestCDCDedupAssetBundleStore(t *testing.T) {
	store, err := NewAssetCDCStore(128, 512, 2048)
	if err != nil {
		t.Fatalf("NewAssetCDCStore failed: %v", err)
	}

	bundleV1 := make([]byte, 24*1024)
	seed := uint64(0xABCDEF0123456789)
	for i := range bundleV1 {
		seed = seed*6364136223846793005 + 1
		bundleV1[i] = byte(seed >> 32)
	}

	var bundleV2Buf bytes.Buffer
	bundleV2Buf.Write([]byte("/* RawGo v2 Banner Header Shifting Byte Offsets */\n"))
	bundleV2Buf.Write(bundleV1)
	bundleV2 := bundleV2Buf.Bytes()

	_ = store.PutBundle("js/app.v1.js", bundleV1)
	m2 := store.PutBundle("js/app.v2.js", bundleV2)

	if m2.ReusedChunks < 10 {
		t.Fatalf("expected >= 10 reused chunks on shifted asset bundle, got %d", m2.ReusedChunks)
	}

	got1, err := store.GetBundle("js/app.v1.js")
	if err != nil || !bytes.Equal(got1, bundleV1) {
		t.Fatalf("GetBundle(v1) failed: %v", err)
	}
	got2, err := store.GetBundle("js/app.v2.js")
	if err != nil || !bytes.Equal(got2, bundleV2) {
		t.Fatalf("GetBundle(v2) failed: %v", err)
	}
}
