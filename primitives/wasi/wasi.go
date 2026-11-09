// Package wasi provides a zero-dependency WebAssembly System Interface (wasi_snapshot_preview1)
// capability-based virtual filesystem, linear-memory iovec syscall ABI, path-traversal
// sandbox guard, and deterministic virtual clock and PRNG engine.
package wasi

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"
)

// Errno represents a standard WASI preview1 error code.
type Errno uint16

const (
	ErrnoSuccess    Errno = 0  // No error occurred
	ErrnoBadf       Errno = 8  // Bad file descriptor (EBADF)
	ErrnoFault      Errno = 21 // Bad memory address (EFAULT)
	ErrnoInval      Errno = 28 // Invalid argument (EINVAL)
	ErrnoNoent      Errno = 44 // No such file or directory (ENOENT)
	ErrnoPerm       Errno = 63 // Operation not permitted (EPERM)
	ErrnoNotcapable Errno = 76 // Capabilities insufficient (ENOTCAPABLE)
)

// Right represents a WASI 64-bit capability right bitmask on a file descriptor.
type Right uint64

const (
	RightFDRead         Right = 1 << 1
	RightFDSeek         Right = 1 << 2
	RightFDWrite        Right = 1 << 6
	RightPathCreateFile Right = 1 << 10
	RightPathOpen       Right = 1 << 13
	RightAll            Right = RightFDRead | RightFDSeek | RightFDWrite | RightPathCreateFile | RightPathOpen
	RightReadOnly       Right = RightFDRead | RightFDSeek | RightPathOpen
)

// PreopenMount defines a preopened virtual directory mounted into the WASI sandbox.
type PreopenMount struct {
	GuestPath    string            `json:"guest_path"`
	Rights       Right             `json:"rights"`
	InitialFiles map[string][]byte `json:"initial_files,omitempty"`
}

// Config configures a deterministic WASI capability sandbox.
type Config struct {
	Args            []string          `json:"args,omitempty"`
	Env             map[string]string `json:"env,omitempty"`
	Mounts          []PreopenMount    `json:"mounts,omitempty"`
	Stdin           []byte            `json:"stdin,omitempty"`
	InitialTimeNano uint64            `json:"initial_time_nano,omitempty"`
	ClockStepNano   uint64            `json:"clock_step_nano,omitempty"`
	RandomSeed      uint64            `json:"random_seed,omitempty"`
}

type vfsFile struct {
	data []byte
}

type fdEntry struct {
	fd        uint32
	isDir     bool
	guestPath string
	mountIdx  int
	relPath   string
	rights    Right
	offset    int
}

// ExitError is returned by ProcExit when a WASI guest terminates with an exit status code.
type ExitError struct {
	Code int32 `json:"code"`
}

func (e *ExitError) Error() string {
	return fmt.Sprintf("wasi: proc_exit(%d)", e.Code)
}

// Sandbox implements a capability-isolated WASI preview1 host environment.
type Sandbox struct {
	mu          sync.Mutex
	args        []string
	env         []string
	stdin       *bytes.Reader
	stdout      bytes.Buffer
	stderr      bytes.Buffer
	mounts      []PreopenMount
	mountFiles  []map[string]*vfsFile
	fds         map[uint32]*fdEntry
	nextFD      uint32
	clockNano   uint64
	clockStep   uint64
	rngState    uint64
	exited      bool
	exitCode    int32
}

// NewSandbox initializes a WASI preview1 sandbox with FDs 0 (stdin), 1 (stdout), 2 (stderr),
// and FDs 3..N for each configured PreopenMount.
func NewSandbox(cfg Config) *Sandbox {
	var envList []string
	for k, v := range cfg.Env {
		envList = append(envList, k+"="+v)
	}
	sort.Strings(envList)

	clockInit := cfg.InitialTimeNano
	if clockInit == 0 {
		clockInit = 1700000000_000000000
	}
	clockStep := cfg.ClockStepNano
	if clockStep == 0 {
		clockStep = 1_000_000 // 1ms per clock_time_get call
	}
	seed := cfg.RandomSeed
	if seed == 0 {
		seed = 0x9E3779B97F4A7C15
	}

	sb := &Sandbox{
		args:       append([]string(nil), cfg.Args...),
		env:        envList,
		stdin:      bytes.NewReader(cfg.Stdin),
		mounts:     make([]PreopenMount, len(cfg.Mounts)),
		mountFiles: make([]map[string]*vfsFile, len(cfg.Mounts)),
		fds:        make(map[uint32]*fdEntry),
		nextFD:     3,
		clockNano:  clockInit,
		clockStep:  clockStep,
		rngState:   seed,
	}

	// Standard streams: 0=stdin, 1=stdout, 2=stderr
	sb.fds[0] = &fdEntry{fd: 0, guestPath: "<stdin>", rights: RightFDRead}
	sb.fds[1] = &fdEntry{fd: 1, guestPath: "<stdout>", rights: RightFDWrite}
	sb.fds[2] = &fdEntry{fd: 2, guestPath: "<stderr>", rights: RightFDWrite}

	for i, m := range cfg.Mounts {
		sb.mounts[i] = m
		files := make(map[string]*vfsFile)
		for rel, content := range m.InitialFiles {
			if clean, ok := sanitizeRelativePath(rel); ok {
				cp := make([]byte, len(content))
				copy(cp, content)
				files[clean] = &vfsFile{data: cp}
			}
		}
		sb.mountFiles[i] = files
		fd := sb.nextFD
		sb.nextFD++
		sb.fds[fd] = &fdEntry{
			fd:        fd,
			isDir:     true,
			guestPath: m.GuestPath,
			mountIdx:  i,
			rights:    m.Rights,
		}
	}
	return sb
}

func sanitizeRelativePath(raw string) (string, bool) {
	if raw == "" || strings.ContainsRune(raw, 0) {
		return "", false
	}
	trimmed := strings.ReplaceAll(raw, "\\", "/")
	if strings.HasPrefix(trimmed, "/") {
		return "", false
	}
	for _, seg := range strings.Split(trimmed, "/") {
		if seg == ".." {
			return "", false
		}
	}
	cleaned := path.Clean(trimmed)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", false
	}
	return cleaned, true
}

// PathOpen implements WASI path_open: opens or creates a file relative to a preopened directory FD,
// enforcing capability rights and blocking any '..' or absolute path sandbox escape with ErrnoNotcapable.
func (s *Sandbox) PathOpen(dirFD uint32, relPath string, requestedRights Right, create bool) (uint32, Errno) {
	s.mu.Lock()
	defer s.mu.Unlock()

	dir, ok := s.fds[dirFD]
	if !ok || !dir.isDir {
		return 0, ErrnoBadf
	}
	if (dir.rights & RightPathOpen) == 0 {
		return 0, ErrnoNotcapable
	}
	cleanRel, valid := sanitizeRelativePath(relPath)
	if !valid {
		return 0, ErrnoNotcapable
	}
	if (dir.rights & requestedRights) != requestedRights {
		return 0, ErrnoNotcapable
	}

	files := s.mountFiles[dir.mountIdx]
	f, exists := files[cleanRel]
	if !exists {
		if !create {
			return 0, ErrnoNoent
		}
		if (dir.rights & RightPathCreateFile) == 0 {
			return 0, ErrnoNotcapable
		}
		f = &vfsFile{data: nil}
		files[cleanRel] = f
	}

	newFD := s.nextFD
	s.nextFD++
	s.fds[newFD] = &fdEntry{
		fd:        newFD,
		isDir:     false,
		guestPath: dir.guestPath + "/" + cleanRel,
		mountIdx:  dir.mountIdx,
		relPath:   cleanRel,
		rights:    requestedRights,
		offset:    0,
	}
	return newFD, ErrnoSuccess
}

// FDWrite writes bytes to an open file descriptor (stdout, stderr, or a writable virtual file).
func (s *Sandbox) FDWrite(fd uint32, data []byte) (int, Errno) {
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.fds[fd]
	if !ok || entry.isDir {
		return 0, ErrnoBadf
	}
	if (entry.rights & RightFDWrite) == 0 {
		return 0, ErrnoNotcapable
	}
	switch fd {
	case 1:
		n, _ := s.stdout.Write(data)
		return n, ErrnoSuccess
	case 2:
		n, _ := s.stderr.Write(data)
		return n, ErrnoSuccess
	default:
		f := s.mountFiles[entry.mountIdx][entry.relPath]
		end := entry.offset + len(data)
		if end > len(f.data) {
			grown := make([]byte, end)
			copy(grown, f.data)
			f.data = grown
		}
		copy(f.data[entry.offset:end], data)
		entry.offset = end
		return len(data), ErrnoSuccess
	}
}

// FDRead reads up to maxBytes from an open file descriptor (stdin or a readable virtual file).
func (s *Sandbox) FDRead(fd uint32, maxBytes int) ([]byte, Errno) {
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.fds[fd]
	if !ok || entry.isDir {
		return nil, ErrnoBadf
	}
	if (entry.rights & RightFDRead) == 0 {
		return nil, ErrnoNotcapable
	}
	if maxBytes <= 0 {
		return nil, ErrnoSuccess
	}
	if fd == 0 {
		buf := make([]byte, maxBytes)
		n, _ := s.stdin.Read(buf)
		return buf[:n], ErrnoSuccess
	}
	f := s.mountFiles[entry.mountIdx][entry.relPath]
	if entry.offset >= len(f.data) {
		return nil, ErrnoSuccess
	}
	rem := len(f.data) - entry.offset
	if rem > maxBytes {
		rem = maxBytes
	}
	out := make([]byte, rem)
	copy(out, f.data[entry.offset:entry.offset+rem])
	entry.offset += rem
	return out, ErrnoSuccess
}

// FDSeek resets or moves the read/write offset of an open virtual file descriptor.
func (s *Sandbox) FDSeek(fd uint32, offset int) Errno {
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.fds[fd]
	if !ok || entry.isDir || fd <= 2 {
		return ErrnoBadf
	}
	if offset < 0 {
		return ErrnoInval
	}
	entry.offset = offset
	return ErrnoSuccess
}

// FDClose closes an open file descriptor.
func (s *Sandbox) FDClose(fd uint32) Errno {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.fds[fd]; !ok {
		return ErrnoBadf
	}
	delete(s.fds, fd)
	return ErrnoSuccess
}

// FDWriteIovs implements the raw Wasm linear-memory `fd_write(fd, iovs_ptr, iovs_len, nwritten_ptr)`
// ABI where each iovec is an 8-byte little-endian `(buf_ptr uint32, buf_len uint32)` pair.
func (s *Sandbox) FDWriteIovs(mem []byte, fd, iovsPtr, iovsLen, nwrittenPtr uint32) Errno {
	if uint64(nwrittenPtr)+4 > uint64(len(mem)) || uint64(iovsPtr)+uint64(iovsLen)*8 > uint64(len(mem)) {
		return ErrnoFault
	}
	var combined bytes.Buffer
	for i := uint32(0); i < iovsLen; i++ {
		off := iovsPtr + i*8
		bufPtr := binary.LittleEndian.Uint32(mem[off : off+4])
		bufLen := binary.LittleEndian.Uint32(mem[off+4 : off+8])
		if uint64(bufPtr)+uint64(bufLen) > uint64(len(mem)) {
			return ErrnoFault
		}
		combined.Write(mem[bufPtr : bufPtr+bufLen])
	}
	n, errno := s.FDWrite(fd, combined.Bytes())
	if errno != ErrnoSuccess {
		return errno
	}
	binary.LittleEndian.PutUint32(mem[nwrittenPtr:nwrittenPtr+4], uint32(n))
	return ErrnoSuccess
}

// ClockTimeGet returns a deterministic virtual nanosecond timestamp and advances the virtual clock.
func (s *Sandbox) ClockTimeGet() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clockNano
	s.clockNano += s.clockStep
	return now
}

// RandomGet fills a byte slice of length n using the deterministic SplitMix64 sandbox PRNG.
func (s *Sandbox) RandomGet(n int) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]byte, n)
	for i := 0; i < n; i++ {
		s.rngState += 0x9E3779B97F4A7C15
		z := s.rngState
		z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9
		z = (z ^ (z >> 27)) * 0x94D049BB133111EB
		z ^= z >> 31
		out[i] = byte(z)
	}
	return out
}

// EnvironGet returns the deterministic sorted KEY=VALUE environment strings.
func (s *Sandbox) EnvironGet() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := make([]string, len(s.env))
	copy(cp, s.env)
	return cp
}

// ArgsGet returns the guest command-line arguments.
func (s *Sandbox) ArgsGet() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := make([]string, len(s.args))
	copy(cp, s.args)
	return cp
}

// ProcExit records guest process termination with the specified exit code.
func (s *Sandbox) ProcExit(code int32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.exited = true
	s.exitCode = code
	return &ExitError{Code: code}
}

// StdoutBytes returns all bytes written to FD 1 (stdout).
func (s *Sandbox) StdoutBytes() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]byte(nil), s.stdout.Bytes()...)
}

// StderrBytes returns all bytes written to FD 2 (stderr).
func (s *Sandbox) StderrBytes() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]byte(nil), s.stderr.Bytes()...)
}
