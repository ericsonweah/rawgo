package hash

import (
	"bytes"
	"context"
	"testing"
	"time"
)

func FuzzParseDigest(f *testing.F) {
	f.Add("sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855")
	f.Add("sha384-oqVuAfXRKap7fdgcCY5uykM6+R9GqQ8K/uxy9rx7HNQlGYl1kPzQho1wx4JwY8wC")
	f.Add("blake2b-256:0e5751c026e543b2e8ab2eb06099daa1d1e5df47778f7787faab45cdf12fe3a8")
	f.Add("invalid:1234")
	f.Add("")

	f.Fuzz(func(t *testing.T, input string) {
		d, err := ParseDigest(input)
		if err == nil {
			roundTrip, err2 := ParseDigest(d.Prefixed())
			if err2 != nil || !roundTrip.Equal(d) {
				t.Fatalf("ParseDigest round-trip failed for %q", input)
			}
		}
	})
}

func FuzzInspectPasswordHash(f *testing.F) {
	f.Add("$argon2id$v=19$m=19456,t=2,p=1$MDEyMzQ1Njc4OWFiY2RlZg$MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY")
	f.Add("$pbkdf2-sha256$v=1$i=600000$MDEyMzQ1Njc4OWFiY2RlZg$MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY")
	f.Add("$pbkdf2-sha256$i=210000$MDEyMzQ1Njc4OWFiY2RlZg$MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY")
	f.Add("$$$bad$$$")

	f.Fuzz(func(t *testing.T, encoded string) {
		_, _ = InspectPasswordHash(encoded)
	})
}

func FuzzParseChecksumManifest(f *testing.F) {
	f.Add("e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855  README.md\n")
	f.Add("sha256:ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad  src/main.go\n")
	f.Add("e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855  ../escape.txt\n")

	f.Fuzz(func(t *testing.T, content string) {
		_, _ = ParseChecksumManifest(SHA256, content)
	})
}

func FuzzBLAKE2bIncrementalEquivalence(f *testing.F) {
	f.Add([]byte("abc"), uint8(7))
	f.Add(bytes.Repeat([]byte("A"), 300), uint8(64))

	f.Fuzz(func(t *testing.T, data []byte, chunkSize uint8) {
		if len(data) > 65536 {
			return
		}
		step := int(chunkSize)
		if step <= 0 {
			step = 1
		}
		want := SumBLAKE2b512(data)
		h := NewBLAKE2b512()
		for i := 0; i < len(data); i += step {
			end := i + step
			if end > len(data) {
				end = len(data)
			}
			_, _ = h.Write(data[i:end])
		}
		got := h.Sum(nil)
		if !bytes.Equal(got, want[:]) {
			t.Fatalf("incremental BLAKE2b512 mismatch for len=%d, step=%d", len(data), step)
		}
	})
}

func FuzzWebhookVerify(f *testing.F) {
	f.Add([]byte(`{"id":1}`), "t=1700000000,v1=deadbeef")
	f.Add([]byte(`{}`), "malformed")

	signer, _ := NewWebhookSigner(SHA256, 5*time.Minute, []byte("fuzz-secret-key-0123456789abcdef"))
	now := time.Unix(1700000000, 0).UTC()

	f.Fuzz(func(t *testing.T, payload []byte, header string) {
		_ = signer.Verify(payload, header, now)
	})
}

// Benchmarks

var (
	bench1KiB = bytes.Repeat([]byte("RawGoHashBenchData"), 57)[:1024]
	bench1MiB = bytes.Repeat(bench1KiB, 1024)
	benchKey  = []byte("0123456789abcdef0123456789abcdef")
	benchSalt = []byte("0123456789abcdef")
)

func BenchmarkSHA256_1KiB(b *testing.B) {
	b.SetBytes(int64(len(bench1KiB)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = SHA256Bytes(bench1KiB)
	}
}

func BenchmarkSHA256_1MiB(b *testing.B) {
	b.SetBytes(int64(len(bench1MiB)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = SHA256Bytes(bench1MiB)
	}
}

func BenchmarkSHA512_1MiB(b *testing.B) {
	b.SetBytes(int64(len(bench1MiB)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = SHA512Bytes(bench1MiB)
	}
}

func BenchmarkSHA3_256_1MiB(b *testing.B) {
	b.SetBytes(int64(len(bench1MiB)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = SHA3_256Bytes(bench1MiB)
	}
}

func BenchmarkBLAKE2b256_1KiB(b *testing.B) {
	b.SetBytes(int64(len(bench1KiB)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = SumBLAKE2b256(bench1KiB)
	}
}

func BenchmarkBLAKE2b512_1MiB(b *testing.B) {
	b.SetBytes(int64(len(bench1MiB)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = SumBLAKE2b512(bench1MiB)
	}
}

func BenchmarkCRC32C_1MiB(b *testing.B) {
	b.SetBytes(int64(len(bench1MiB)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _ = ChecksumBytes(CRC32Castagnoli, bench1MiB)
	}
}

func BenchmarkMapHasher_64B(b *testing.B) {
	mh := NewMapHasher()
	slice := bench1KiB[:64]
	b.SetBytes(64)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = mh.Sum64(slice)
	}
}

func BenchmarkHMACSHA256_1KiB(b *testing.B) {
	b.SetBytes(int64(len(bench1KiB)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _ = ComputeHMAC(SHA256, benchKey, bench1KiB)
	}
}

func BenchmarkBLAKE2bMAC_1KiB(b *testing.B) {
	b.SetBytes(int64(len(bench1KiB)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _ = ComputeBLAKE2bMAC(32, benchKey, bench1KiB)
	}
}

func BenchmarkHKDFSHA256_32B(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _ = HKDFKey(SHA256, benchKey, benchSalt, "session-encryption-subkey", 32)
	}
}

func BenchmarkArgon2id_Interactive19MiB(b *testing.B) {
	params := DefaultArgon2Params() // 19 MiB, t=2, p=2
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _ = Argon2idKey([]byte("correct-horse-battery-staple"), benchSalt, params)
	}
}

func BenchmarkPBKDF2SHA256_600k(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _ = PBKDF2Key(SHA256, []byte("correct-horse-battery-staple"), benchSalt, DefaultPBKDF2SHA256Iterations, 32)
	}
}

func BenchmarkMultiHashReader_1MiB(b *testing.B) {
	ctx := context.Background()
	b.SetBytes(int64(len(bench1MiB)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _, _ = MultiHashReader(ctx, bytes.NewReader(bench1MiB), Options{}, SHA256, SHA512, BLAKE2b_256)
	}
}
