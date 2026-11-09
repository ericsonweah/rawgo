package wasm

import (
	"bytes"
	"path"
	"strings"
	"sync"
)

// WASICapabilityTable provides a capability-based virtual descriptor table for
// wasi_snapshot_preview1 host execution inside primitives/wasm.
type WASICapabilityTable struct {
	mu          sync.Mutex
	preopens    map[uint32]string
	readOnlyFDs map[uint32]bool
	files       map[string][]byte
	stdout      bytes.Buffer
	clockNano   uint64
}

// NewWASICapabilityTable creates a WASI preview1 capability descriptor table with
// preopened directory FD 3 mapped to guestRoot.
func NewWASICapabilityTable(guestRoot string, readOnly bool) *WASICapabilityTable {
	return &WASICapabilityTable{
		preopens:    map[uint32]string{3: guestRoot},
		readOnlyFDs: map[uint32]bool{3: readOnly},
		files:       make(map[string][]byte),
		clockNano:   1700000000_000000000,
	}
}

// ValidateSandboxPath verifies relPath stays strictly inside the preopened directory FD
// and returns (fullVirtualPath, 0) on success or ("", 76 ENOTCAPABLE) on escape attempt.
func (t *WASICapabilityTable) ValidateSandboxPath(dirFD uint32, relPath string, wantWrite bool) (string, uint16) {
	t.mu.Lock()
	defer t.mu.Unlock()

	root, ok := t.preopens[dirFD]
	if !ok {
		return "", 8 // EBADF
	}
	if wantWrite && t.readOnlyFDs[dirFD] {
		return "", 76 // ENOTCAPABLE
	}
	if relPath == "" || strings.HasPrefix(relPath, "/") || strings.ContainsRune(relPath, 0) {
		return "", 76
	}
	for _, seg := range strings.Split(strings.ReplaceAll(relPath, "\\", "/"), "/") {
		if seg == ".." {
			return "", 76
		}
	}
	clean := path.Clean(relPath)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", 76
	}
	return root + "/" + clean, 0
}

// WriteVirtualFile writes data to a validated sandbox path.
func (t *WASICapabilityTable) WriteVirtualFile(dirFD uint32, relPath string, data []byte) uint16 {
	full, errno := t.ValidateSandboxPath(dirFD, relPath, true)
	if errno != 0 {
		return errno
	}
	t.mu.Lock()
	cp := make([]byte, len(data))
	copy(cp, data)
	t.files[full] = cp
	t.mu.Unlock()
	return 0
}

// ReadVirtualFile reads data from a validated sandbox path.
func (t *WASICapabilityTable) ReadVirtualFile(dirFD uint32, relPath string) ([]byte, uint16) {
	full, errno := t.ValidateSandboxPath(dirFD, relPath, false)
	if errno != 0 {
		return nil, errno
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	data, ok := t.files[full]
	if !ok {
		return nil, 44 // ENOENT
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	return cp, 0
}
