package wasi

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestWASIDirectoryMetadataAndRenameConfinement(t *testing.T) {
	sb := NewSandbox(Config{
		InitialTimeNano: 5_000_000_000,
		ClockStepNano:   100,
		Mounts: []PreopenMount{
			{
				GuestPath: "/work",
				Rights:    RightAll,
				InitialFiles: map[string][]byte{
					"zeta.txt":       []byte("zeta-body"),
					"alpha/seed.txt": []byte("seed"),
				},
			},
			{
				GuestPath: "/staging",
				Rights:    RightAll,
			},
			{
				GuestPath: "/ro",
				Rights:    RightReadOnly,
				InitialFiles: map[string][]byte{
					"locked.txt": []byte("immutable"),
				},
			},
		},
	})

	const (
		workFD    uint32 = 3
		stagingFD uint32 = 4
		roFD      uint32 = 5
	)

	// 1. Create directory hierarchy and verify EEXIST / traversal confinement
	if errno := sb.PathCreateDirectory(workFD, "beta/nested"); errno != ErrnoSuccess {
		t.Fatalf("PathCreateDirectory(beta/nested) = %v, want 0", errno)
	}
	if errno := sb.PathCreateDirectory(workFD, "beta/nested"); errno != ErrnoExist {
		t.Fatalf("duplicate PathCreateDirectory = %v, want ErrnoExist (%v)", errno, ErrnoExist)
	}
	if errno := sb.PathCreateDirectory(workFD, "../escape"); errno != ErrnoNotcapable {
		t.Fatalf("traversal PathCreateDirectory = %v, want ErrnoNotcapable", errno)
	}
	if errno := sb.PathCreateDirectory(roFD, "forbidden"); errno != ErrnoNotcapable {
		t.Fatalf("read-only PathCreateDirectory = %v, want ErrnoNotcapable", errno)
	}

	// 2. Deterministic lexicographical FDReaddir with resume cookie pagination
	page1, errno := sb.FDReaddir(workFD, 0, 2)
	if errno != ErrnoSuccess {
		t.Fatalf("FDReaddir page1 errno = %v", errno)
	}
	if len(page1) != 2 || page1[0].Name != "alpha" || page1[0].Filetype != FiletypeDirectory || page1[1].Name != "beta" || page1[1].Filetype != FiletypeDirectory {
		t.Fatalf("unexpected FDReaddir page1: %+v", page1)
	}

	page2, errno := sb.FDReaddir(workFD, page1[len(page1)-1].Cookie, 2)
	if errno != ErrnoSuccess {
		t.Fatalf("FDReaddir page2 errno = %v", errno)
	}
	if len(page2) != 1 || page2[0].Name != "zeta.txt" || page2[0].Filetype != FiletypeRegularFile || page2[0].Size != 9 {
		t.Fatalf("unexpected FDReaddir page2: %+v", page2)
	}

	eofPage, errno := sb.FDReaddir(workFD, page2[0].Cookie, 2)
	if errno != ErrnoSuccess || len(eofPage) != 0 {
		t.Fatalf("expected empty FDReaddir at end cookie, got %+v (errno=%v)", eofPage, errno)
	}

	// 3. FDFilestatGet and PathFilestatGet on regular files, directories, and read-only mount
	dirStat, errno := sb.FDFilestatGet(workFD)
	if errno != ErrnoSuccess || dirStat.Filetype != FiletypeDirectory || dirStat.MtimeNano != 5_000_000_000 {
		t.Fatalf("FDFilestatGet(workFD) = %+v, errno=%v", dirStat, errno)
	}
	fileStat, errno := sb.PathFilestatGet(workFD, "zeta.txt")
	if errno != ErrnoSuccess || fileStat.Filetype != FiletypeRegularFile || fileStat.Size != 9 || fileStat.MtimeNano != 5_000_000_000 {
		t.Fatalf("PathFilestatGet(zeta.txt) = %+v, errno=%v", fileStat, errno)
	}
	roStat, errno := sb.PathFilestatGet(roFD, "locked.txt")
	if errno != ErrnoSuccess || roStat.Filetype != FiletypeRegularFile || roStat.Size != 9 {
		t.Fatalf("PathFilestatGet(ro/locked.txt) = %+v, errno=%v", roStat, errno)
	}

	// Advance clock and rename across mounts (/work/alpha -> /staging/moved_alpha)
	_ = sb.ClockTimeGet() // advances internal clock to 5_000_000_100
	if errno := sb.PathRename(workFD, "alpha", stagingFD, "moved_alpha"); errno != ErrnoSuccess {
		t.Fatalf("cross-mount PathRename(alpha -> staging/moved_alpha) = %v", errno)
	}
	movedStat, errno := sb.PathFilestatGet(stagingFD, "moved_alpha/seed.txt")
	if errno != ErrnoSuccess || movedStat.Size != 4 || movedStat.MtimeNano != 5_000_000_100 {
		t.Fatalf("moved file stat = %+v, errno=%v", movedStat, errno)
	}
	if _, errno := sb.PathFilestatGet(workFD, "alpha/seed.txt"); errno != ErrnoNoent {
		t.Fatalf("old path after rename = %v, want ErrnoNoent", errno)
	}

	// 4. Enforce cross-mount capability & path-traversal boundaries on PathRename and PathUnlinkFile
	if errno := sb.PathRename(roFD, "locked.txt", workFD, "stolen.txt"); errno != ErrnoNotcapable {
		t.Fatalf("rename out of read-only mount = %v, want ErrnoNotcapable", errno)
	}
	if errno := sb.PathRename(workFD, "zeta.txt", roFD, "injected.txt"); errno != ErrnoNotcapable {
		t.Fatalf("rename into read-only mount = %v, want ErrnoNotcapable", errno)
	}
	if errno := sb.PathRename(workFD, "zeta.txt", workFD, "../escape.txt"); errno != ErrnoNotcapable {
		t.Fatalf("rename path traversal = %v, want ErrnoNotcapable", errno)
	}
	if errno := sb.PathUnlinkFile(roFD, "locked.txt"); errno != ErrnoNotcapable {
		t.Fatalf("unlink on read-only mount = %v, want ErrnoNotcapable", errno)
	}
	if errno := sb.PathUnlinkFile(workFD, "beta"); errno != ErrnoIsdir {
		t.Fatalf("unlink directory = %v, want ErrnoIsdir (%v)", errno, ErrnoIsdir)
	}
	if errno := sb.PathUnlinkFile(workFD, "zeta.txt"); errno != ErrnoSuccess {
		t.Fatalf("PathUnlinkFile(zeta.txt) = %v, want 0", errno)
	}
	if _, errno := sb.PathFilestatGet(workFD, "zeta.txt"); errno != ErrnoNoent {
		t.Fatalf("expected ErrnoNoent after unlink, got %v", errno)
	}
}

func TestWASIPositionalPreadPwritePreservesSeekCursor(t *testing.T) {
	sb := NewSandbox(Config{
		Mounts: []PreopenMount{
			{
				GuestPath: "/data",
				Rights:    RightAll,
				InitialFiles: map[string][]byte{
					"record.bin": []byte("0123456789abcdef"),
				},
			},
		},
	})

	fd, errno := sb.PathOpen(3, "record.bin", RightFDRead|RightFDWrite|RightFDSeek|RightFDFilestatGet, false)
	if errno != ErrnoSuccess {
		t.Fatalf("PathOpen(record.bin) = %v", errno)
	}

	// Read first 4 bytes sequentially -> seek cursor moves to 4.
	head, errno := sb.FDRead(fd, 4)
	if errno != ErrnoSuccess || string(head) != "0123" {
		t.Fatalf("initial FDRead = %q (errno=%v), want 0123", string(head), errno)
	}

	// Positional FDPwrite at offset 10 ("ABCDEF") MUST NOT alter seek cursor (still 4).
	n, errno := sb.FDPwrite(fd, []byte("ABCDEF"), 10)
	if errno != ErrnoSuccess || n != 6 {
		t.Fatalf("FDPwrite = (%d, %v), want (6, 0)", n, errno)
	}

	// Positional FDPread at offset 8 (8 bytes -> "89ABCDEF") MUST NOT alter seek cursor (still 4).
	pbuf, errno := sb.FDPread(fd, 8, 8)
	if errno != ErrnoSuccess || string(pbuf) != "89ABCDEF" {
		t.Fatalf("FDPread = %q (errno=%v), want 89ABCDEF", string(pbuf), errno)
	}

	// Linear-memory scatter/gather FDPwriteIovs & FDPreadIovs at offset 16 ("!XYZ")
	mem := make([]byte, 256)
	copy(mem[64:], []byte("!X"))
	copy(mem[80:], []byte("YZ"))
	// Write iovecs at mem[0..16]
	binary.LittleEndian.PutUint32(mem[0:4], 64)
	binary.LittleEndian.PutUint32(mem[4:8], 2)
	binary.LittleEndian.PutUint32(mem[8:12], 80)
	binary.LittleEndian.PutUint32(mem[12:16], 2)
	if errno := sb.FDPwriteIovs(mem, fd, 0, 2, 16, 32); errno != ErrnoSuccess {
		t.Fatalf("FDPwriteIovs = %v", errno)
	}
	if nw := binary.LittleEndian.Uint32(mem[32:36]); nw != 4 {
		t.Fatalf("FDPwriteIovs nwritten = %d, want 4", nw)
	}

	// Read back 6 bytes from offset 14 ("EF!XYZ") into two scatter buffers at mem[120..123] and mem[140..143]
	binary.LittleEndian.PutUint32(mem[16:20], 120)
	binary.LittleEndian.PutUint32(mem[20:24], 3)
	binary.LittleEndian.PutUint32(mem[24:28], 140)
	binary.LittleEndian.PutUint32(mem[28:32], 3)
	if errno := sb.FDPreadIovs(mem, fd, 16, 2, 14, 36); errno != ErrnoSuccess {
		t.Fatalf("FDPreadIovs = %v", errno)
	}
	if nr := binary.LittleEndian.Uint32(mem[36:40]); nr != 6 {
		t.Fatalf("FDPreadIovs nread = %d, want 6", nr)
	}
	gotScatter := string(mem[120:123]) + string(mem[140:143])
	if gotScatter != "EF!XYZ" {
		t.Fatalf("FDPreadIovs scatter = %q, want EF!XYZ", gotScatter)
	}

	// Out-of-bounds linear memory iovecs must trap cleanly with ErrnoFault
	binary.LittleEndian.PutUint32(mem[16:20], 250)
	binary.LittleEndian.PutUint32(mem[20:24], 16)
	if errno := sb.FDPreadIovs(mem, fd, 16, 1, 0, 36); errno != ErrnoFault {
		t.Fatalf("OOB FDPreadIovs = %v, want ErrnoFault", errno)
	}

	// Verify the FD seek cursor remained strictly at 4 across all pread/pwrite calls!
	nextSeq, errno := sb.FDRead(fd, 6)
	if errno != ErrnoSuccess || string(nextSeq) != "456789" {
		t.Fatalf("subsequent sequential FDRead = %q (errno=%v), want 456789 (cursor preserved at 4)", string(nextSeq), errno)
	}
}

func TestWASIResourceQuotasAndDeterministicStateDigest(t *testing.T) {
	newConfiguredSandbox := func() *Sandbox {
		// Initial open FDs = 4 (stdin=0, stdout=1, stderr=2, /app=3).
		// MaxOpenFDs = 5 allows exactly 1 guest file open at a time.
		return NewSandbox(Config{
			InitialTimeNano: 1_700_000_000_000_000_000,
			ClockStepNano:   1_000,
			MaxVFSBytes:     16,
			MaxOpenFDs:      5,
			MaxStdoutBytes:  10,
			MaxStderrBytes:  8,
			Mounts: []PreopenMount{
				{
					GuestPath: "/app",
					Rights:    RightAll,
					InitialFiles: map[string][]byte{
						"init.txt": []byte("abcd"), // 4 bytes used initially
					},
				},
			},
		})
	}

	runTrace := func(sb *Sandbox) [32]byte {
		// 1. Open file #1 (reaches MaxOpenFDs = 5)
		fd1, errno := sb.PathOpen(3, "out.bin", RightFDWrite|RightFDRead, true)
		if errno != ErrnoSuccess {
			t.Fatalf("PathOpen(out.bin) = %v", errno)
		}
		// Opening a second FD while fd1 is open must fail with ErrnoMfile before allocation!
		if _, errno := sb.PathOpen(3, "init.txt", RightFDRead, false); errno != ErrnoMfile {
			t.Fatalf("PathOpen exceeding MaxOpenFDs = %v, want ErrnoMfile (%v)", errno, ErrnoMfile)
		}

		// 2. VFS byte quota: 4 bytes used; writing 13 bytes (4 + 13 = 17 > 16) must fail with ErrnoNospec!
		if _, errno := sb.FDWrite(fd1, []byte("0123456789abc")); errno != ErrnoNospec {
			t.Fatalf("FDWrite exceeding MaxVFSBytes = %v, want ErrnoNospec (%v)", errno, ErrnoNospec)
		}
		if _, errno := sb.FDPwrite(fd1, []byte("overflow"), 9); errno != ErrnoNospec {
			t.Fatalf("FDPwrite exceeding MaxVFSBytes = %v, want ErrnoNospec (%v)", errno, ErrnoNospec)
		}

		// Writing 12 bytes fits exactly (4 + 12 = 16 == MaxVFSBytes).
		if n, errno := sb.FDWrite(fd1, []byte("0123456789ab")); errno != ErrnoSuccess || n != 12 {
			t.Fatalf("FDWrite within MaxVFSBytes = (%d, %v), want (12, 0)", n, errno)
		}
		// Reclaim 4 bytes by unlinking init.txt, then append 4 more bytes via FDPwrite!
		if errno := sb.PathUnlinkFile(3, "init.txt"); errno != ErrnoSuccess {
			t.Fatalf("PathUnlinkFile(init.txt) = %v", errno)
		}
		if n, errno := sb.FDPwrite(fd1, []byte("CDEF"), 12); errno != ErrnoSuccess || n != 4 {
			t.Fatalf("FDPwrite after quota reclamation = (%d, %v), want (4, 0)", n, errno)
		}

		// Close fd1 and verify FD slot is reclaimed so creating/opening another path succeeds
		if errno := sb.FDClose(fd1); errno != ErrnoSuccess {
			t.Fatalf("FDClose(fd1) = %v", errno)
		}
		if errno := sb.PathCreateDirectory(3, "logs"); errno != ErrnoSuccess {
			t.Fatalf("PathCreateDirectory(logs) = %v", errno)
		}
		dirFD, errno := sb.PathOpen(3, "logs", RightFDReaddir|RightFDFilestatGet, false)
		if errno != ErrnoSuccess {
			t.Fatalf("PathOpen(logs) after FDClose = %v", errno)
		}
		_ = sb.FDClose(dirFD)

		// 3. Stdout & Stderr hard byte quotas
		if _, errno := sb.FDWrite(1, []byte("hello-ok")); errno != ErrnoSuccess {
			t.Fatalf("stdout FDWrite = %v", errno)
		}
		if _, errno := sb.FDWrite(1, []byte("overflow")); errno != ErrnoNospec {
			t.Fatalf("stdout exceeding MaxStdoutBytes = %v, want ErrnoNospec", errno)
		}
		if _, errno := sb.FDWrite(2, []byte("warn")); errno != ErrnoSuccess {
			t.Fatalf("stderr FDWrite = %v", errno)
		}
		if _, errno := sb.FDWrite(2, []byte("too-long")); errno != ErrnoNospec {
			t.Fatalf("stderr exceeding MaxStderrBytes = %v, want ErrnoNospec", errno)
		}

		return sb.StateDigest()
	}

	sbA := newConfiguredSandbox()
	sbB := newConfiguredSandbox()
	digestA := runTrace(sbA)
	digestB := runTrace(sbB)
	if digestA != digestB {
		t.Fatalf("non-deterministic StateDigest across identical traces: %x != %x", digestA, digestB)
	}

	// Mutate 1 byte of VFS content in sbB (overwrite in-place without increasing quota) -> digest MUST change!
	fdMut, errno := sbB.PathOpen(3, "out.bin", RightFDWrite, false)
	if errno != ErrnoSuccess {
		t.Fatalf("PathOpen for mutation = %v", errno)
	}
	if _, errno := sbB.FDPwrite(fdMut, []byte("X"), 0); errno != ErrnoSuccess {
		t.Fatalf("FDPwrite 1-byte mutation = %v", errno)
	}
	_ = sbB.FDClose(fdMut)
	digestMutFile := sbB.StateDigest()
	if bytes.Equal(digestA[:], digestMutFile[:]) {
		t.Fatalf("StateDigest failed to detect 1-byte VFS file mutation")
	}

	// Mutate stdout by 1 byte -> digest MUST change again!
	if _, errno := sbB.FDWrite(1, []byte("!")); errno != ErrnoSuccess {
		t.Fatalf("stdout 1-byte append = %v", errno)
	}
	digestMutStdout := sbB.StateDigest()
	if bytes.Equal(digestMutFile[:], digestMutStdout[:]) {
		t.Fatalf("StateDigest failed to detect stdout mutation")
	}
}

func BenchmarkWASIVFSQuotasAndStateDigest(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		sb := NewSandbox(Config{
			MaxVFSBytes:    4096,
			MaxOpenFDs:     16,
			MaxStdoutBytes: 1024,
			MaxStderrBytes: 1024,
			Mounts: []PreopenMount{
				{
					GuestPath: "/bench",
					Rights:    RightAll,
					InitialFiles: map[string][]byte{
						"seed.dat": []byte("0123456789abcdef"),
					},
				},
			},
		})
		_ = sb.PathCreateDirectory(3, "out")
		fd, _ := sb.PathOpen(3, "out/state.bin", RightFDRead|RightFDWrite|RightFDFilestatGet, true)
		_, _ = sb.FDWrite(fd, []byte("deterministic-payload-v0.2.0"))
		_, _ = sb.FDPwrite(fd, []byte("PATCH"), 0)
		_, _ = sb.FDPread(fd, 8, 0)
		_, _ = sb.FDReaddir(3, 0, 8)
		_ = sb.FDClose(fd)
		_, _ = sb.FDWrite(1, []byte("ok\n"))
		_ = sb.StateDigest()
	}
}
