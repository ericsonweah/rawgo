package crypto

import (
	"bytes"
	"crypto/ed25519"
	"encoding/binary"
	"errors"
	"testing"
)

func TestStreamAEADAESAndChaChaTamperReorderAndTruncationDetection(t *testing.T) {
	master := []byte("0123456789abcdef0123456789abcdef")
	kh, err := NewKeyHierarchy(master, []byte("rawgo-salt-v1"))
	if err != nil {
		t.Fatalf("NewKeyHierarchy: %v", err)
	}
	streamKey, err := kh.DerivePurposeKey("tenant-alpha", "blob-archive", 1, KeySize)
	if err != nil {
		t.Fatalf("DerivePurposeKey: %v", err)
	}

	payload := bytes.Repeat([]byte("RawGo-StreamAEAD-Payload-Block!"), 350) // ~10.8 KiB
	aad := []byte("bucket=backups;object=wal-0001.seg")

	for _, suite := range []StreamCipherSuite{StreamAES256GCM, StreamChaCha20Poly1305} {
		var cipherBuf bytes.Buffer
		written, err := EncryptStreamAEAD(&cipherBuf, bytes.NewReader(payload), streamKey, aad, StreamAEADConfig{
			Suite:     suite,
			ChunkSize: 1024, // Force ~11 chunks
		})
		if err != nil || written != int64(len(payload)) {
			t.Fatalf("suite %d EncryptStreamAEAD: written=%d err=%v", suite, written, err)
		}

		// 1. Clean roundtrip
		var plainOut bytes.Buffer
		readN, err := DecryptStreamAEAD(&plainOut, bytes.NewReader(cipherBuf.Bytes()), streamKey, aad)
		if err != nil || readN != int64(len(payload)) || !bytes.Equal(plainOut.Bytes(), payload) {
			t.Fatalf("suite %d clean DecryptStreamAEAD failed: n=%d err=%v", suite, readN, err)
		}

		// 2. Wrong stream AAD -> ErrStreamAuthFailed
		var badAADOut bytes.Buffer
		if _, err := DecryptStreamAEAD(&badAADOut, bytes.NewReader(cipherBuf.Bytes()), streamKey, []byte("wrong-aad")); !errors.Is(err, ErrStreamAuthFailed) {
			t.Fatalf("suite %d expected ErrStreamAuthFailed on AAD mismatch, got %v", suite, err)
		}

		// 3. Bit-flip inside chunk 2 ciphertext -> ErrStreamAuthFailed
		flipped := append([]byte(nil), cipherBuf.Bytes()...)
		flipped[streamHeaderSize+1500] ^= 0x40
		var flipOut bytes.Buffer
		if _, err := DecryptStreamAEAD(&flipOut, bytes.NewReader(flipped), streamKey, aad); !errors.Is(err, ErrStreamAuthFailed) {
			t.Fatalf("suite %d expected ErrStreamAuthFailed on bit-flip, got %v", suite, err)
		}

		// 4. Swap chunk 0 and chunk 1 -> ErrStreamAuthFailed (chunkIndex nonce/AAD binding)
		firstFrameLen := streamChunkHdrSize + 1024 + TagSize
		reordered := append([]byte(nil), cipherBuf.Bytes()...)
		c0Start := streamHeaderSize
		c1Start := streamHeaderSize + firstFrameLen
		tmp := append([]byte(nil), reordered[c0Start:c1Start]...)
		copy(reordered[c0Start:c1Start], reordered[c1Start:c1Start+firstFrameLen])
		copy(reordered[c1Start:c1Start+firstFrameLen], tmp)
		var reorderOut bytes.Buffer
		if _, err := DecryptStreamAEAD(&reorderOut, bytes.NewReader(reordered), streamKey, aad); !errors.Is(err, ErrStreamAuthFailed) {
			t.Fatalf("suite %d expected ErrStreamAuthFailed on chunk swap, got %v", suite, err)
		}

		// 5. Truncate final chunk cleanly at chunk boundary -> ErrStreamTruncated!
		truncated := cipherBuf.Bytes()[:streamHeaderSize+2*firstFrameLen]
		var truncOut bytes.Buffer
		if _, err := DecryptStreamAEAD(&truncOut, bytes.NewReader(truncated), streamKey, aad); !errors.Is(err, ErrStreamTruncated) {
			t.Fatalf("suite %d expected ErrStreamTruncated on dropped tail chunks, got %v", suite, err)
		}

		// 6. Flip chunk 0's finalByte header from 0x00 to 0x01 and truncate after chunk 0 -> ErrStreamAuthFailed!
		forgedFinal := append([]byte(nil), cipherBuf.Bytes()[:streamHeaderSize+firstFrameLen]...)
		forgedFinal[streamHeaderSize+4] = 0x01
		var forgedOut bytes.Buffer
		if _, err := DecryptStreamAEAD(&forgedOut, bytes.NewReader(forgedFinal), streamKey, aad); !errors.Is(err, ErrStreamAuthFailed) {
			t.Fatalf("suite %d expected ErrStreamAuthFailed on forged final flag, got %v", suite, err)
		}
	}

	// Empty stream roundtrip must also authenticate cleanly via 0-byte final chunk
	var emptyCipher, emptyPlain bytes.Buffer
	if _, err := EncryptStreamAEAD(&emptyCipher, bytes.NewReader(nil), streamKey, aad, StreamAEADConfig{}); err != nil {
		t.Fatalf("empty EncryptStreamAEAD: %v", err)
	}
	if n, err := DecryptStreamAEAD(&emptyPlain, bytes.NewReader(emptyCipher.Bytes()), streamKey, aad); err != nil || n != 0 {
		t.Fatalf("empty DecryptStreamAEAD: n=%d err=%v", n, err)
	}
	_ = binary.BigEndian
}

func TestKeyHierarchyDomainSeparationEd25519AndZeroize(t *testing.T) {
	kh, err := NewKeyHierarchy([]byte("master-key-material-32-bytes-ok!"), []byte("cluster-salt"))
	if err != nil {
		t.Fatalf("NewKeyHierarchy: %v", err)
	}

	kA1, err := kh.DerivePurposeKey("t1", "jwt", 1, 32)
	if err != nil {
		t.Fatalf("DerivePurposeKey A1: %v", err)
	}
	kA1Repeat, _ := kh.DerivePurposeKey("t1", "jwt", 1, 32)
	if !bytes.Equal(kA1, kA1Repeat) {
		t.Fatalf("expected deterministic derivation")
	}

	kOtherTenant, _ := kh.DerivePurposeKey("t2", "jwt", 1, 32)
	kOtherPurpose, _ := kh.DerivePurposeKey("t1", "cookie", 1, 32)
	kOtherEpoch, _ := kh.DerivePurposeKey("t1", "jwt", 2, 32)
	if bytes.Equal(kA1, kOtherTenant) || bytes.Equal(kA1, kOtherPurpose) || bytes.Equal(kA1, kOtherEpoch) {
		t.Fatalf("expected strict domain separation across tenant/purpose/epoch")
	}

	// Ambiguous delimiter resistance: ("a|p=1", "x") != ("a", "p=1|x")
	kAmb1, _ := kh.DerivePurposeKey("a:b", "c", 1, 32)
	kAmb2, _ := kh.DerivePurposeKey("a", "b:c", 1, 32)
	if bytes.Equal(kAmb1, kAmb2) {
		t.Fatalf("expected length-prefixed canonical info to prevent delimiter collision")
	}

	pub, priv, err := kh.DeriveEd25519KeyPair("t1", "audit-log", 7)
	if err != nil {
		t.Fatalf("DeriveEd25519KeyPair: %v", err)
	}
	sig := ed25519.Sign(priv, []byte("checkpoint-root"))
	if !ed25519.Verify(pub, []byte("checkpoint-root"), sig) {
		t.Fatalf("derived Ed25519 signature verification failed")
	}

	kh.Zeroize()
	if _, err := kh.DerivePurposeKey("t1", "jwt", 1, 32); !errors.Is(err, ErrKeyHierarchyZeroed) {
		t.Fatalf("expected ErrKeyHierarchyZeroed after Zeroize, got %v", err)
	}
}

func BenchmarkEncryptStreamAEAD64KiB(b *testing.B) {
	key := bytes.Repeat([]byte{0x42}, KeySize)
	plain := bytes.Repeat([]byte{0xAB}, 64*1024)
	aad := []byte("bench-aad")
	var sink bytes.Buffer
	sink.Grow(len(plain) + 256)
	b.SetBytes(int64(len(plain)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sink.Reset()
		if _, err := EncryptStreamAEAD(&sink, bytes.NewReader(plain), key, aad, StreamAEADConfig{
			Suite:     StreamAES256GCM,
			ChunkSize: 64 * 1024,
		}); err != nil {
			b.Fatal(err)
		}
	}
}
