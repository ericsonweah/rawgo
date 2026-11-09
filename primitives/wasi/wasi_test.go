package wasi

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestWASICapabilityConfinementPathTraversalAndLinearMemoryIovecs(t *testing.T) {
	sb := NewSandbox(Config{
		Args: []string{"plugin.wasm", "--strict"},
		Env:  map[string]string{"MODE": "sandbox"},
		Mounts: []PreopenMount{
			{
				GuestPath: "/work",
				Rights:    RightAll,
				InitialFiles: map[string][]byte{
					"config.json": []byte(`{"env":"prod"}`),
				},
			},
			{
				GuestPath: "/readonly",
				Rights:    RightReadOnly,
				InitialFiles: map[string][]byte{
					"policy.txt": []byte("immutable-policy"),
				},
			},
		},
		InitialTimeNano: 1000,
		ClockStepNano:   50,
		RandomSeed:      42,
	})

	// 1. Path traversal escape (`../../etc/passwd` or `/etc/passwd`) must return ErrnoNotcapable (76)
	if _, errno := sb.PathOpen(3, "../../etc/passwd", RightFDRead, false); errno != ErrnoNotcapable {
		t.Fatalf("expected ErrnoNotcapable on .. traversal, got %d", errno)
	}
	if _, errno := sb.PathOpen(3, "/etc/passwd", RightFDRead, false); errno != ErrnoNotcapable {
		t.Fatalf("expected ErrnoNotcapable on absolute path, got %d", errno)
	}

	// 2. Opening a read-only mount (FD 4) with RightFDWrite must fail capability attenuation
	if _, errno := sb.PathOpen(4, "policy.txt", RightFDRead|RightFDWrite, false); errno != ErrnoNotcapable {
		t.Fatalf("expected ErrnoNotcapable when requesting write right on read-only mount, got %d", errno)
	}

	// 3. Create, write, seek, and read a file inside `/work` (FD 3)
	fileFD, errno := sb.PathOpen(3, "logs/audit.log", RightFDRead|RightFDWrite|RightFDSeek, true)
	if errno != ErrnoSuccess {
		t.Fatalf("PathOpen create failed with errno=%d", errno)
	}
	if _, errno := sb.FDWrite(fileFD, []byte("audit-entry-001")); errno != ErrnoSuccess {
		t.Fatalf("FDWrite failed with errno=%d", errno)
	}
	if errno := sb.FDSeek(fileFD, 0); errno != ErrnoSuccess {
		t.Fatalf("FDSeek failed with errno=%d", errno)
	}
	readBack, errno := sb.FDRead(fileFD, 64)
	if errno != ErrnoSuccess || string(readBack) != "audit-entry-001" {
		t.Fatalf("expected 'audit-entry-001', got %q (errno=%d)", string(readBack), errno)
	}

	// 4. Test raw Wasm linear-memory scatter/gather `FDWriteIovs` on stdout (FD 1)
	mem := make([]byte, 256)
	copy(mem[64:], []byte("Hello "))
	copy(mem[96:], []byte("WASI Preview1!"))
	// iovec[0] at offset 16: (ptr=64, len=6); iovec[1] at offset 24: (ptr=96, len=14)
	binary.LittleEndian.PutUint32(mem[16:20], 64)
	binary.LittleEndian.PutUint32(mem[20:24], 6)
	binary.LittleEndian.PutUint32(mem[24:28], 96)
	binary.LittleEndian.PutUint32(mem[28:32], 14)

	if errno := sb.FDWriteIovs(mem, 1, 16, 2, 128); errno != ErrnoSuccess {
		t.Fatalf("FDWriteIovs failed with errno=%d", errno)
	}
	nwritten := binary.LittleEndian.Uint32(mem[128:132])
	if nwritten != 20 || string(sb.StdoutBytes()) != "Hello WASI Preview1!" {
		t.Fatalf("unexpected FDWriteIovs output: nwritten=%d stdout=%q", nwritten, string(sb.StdoutBytes()))
	}

	// 5. Verify deterministic virtual clock and PRNG
	t0 := sb.ClockTimeGet()
	t1 := sb.ClockTimeGet()
	if t0 != 1000 || t1 != 1050 {
		t.Fatalf("expected deterministic clock (1000, 1050), got (%d, %d)", t0, t1)
	}
	sb2 := NewSandbox(Config{RandomSeed: 42})
	if !bytes.Equal(sb.RandomGet(16), sb2.RandomGet(16)) {
		t.Fatalf("expected identical deterministic RandomGet streams for seed=42")
	}
}
