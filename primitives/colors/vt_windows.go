//go:build windows

package colors

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"syscall"
	"unsafe"
)

const enableVirtualTerminalProcessing uint32 = 0x0004

var (
	kernel32           = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleMode = kernel32.NewProc("GetConsoleMode")
	procSetConsoleMode = kernel32.NewProc("SetConsoleMode")
)

// ErrInvalidTerminalHandle is returned when EnableVirtualTerminal is called with a
// nil file or a handle that does not support console mode operations.
var ErrInvalidTerminalHandle = errors.New("colors: invalid or non-console terminal handle")

// EnableVirtualTerminal explicitly enables Windows ENABLE_VIRTUAL_TERMINAL_PROCESSING
// (0x0004) on the caller-owned console file handle f and returns an idempotent restore
// function that restores the original console mode.
//
// Importing rawgo-colors never changes terminal modes automatically; callers on
// Windows may invoke EnableVirtualTerminal explicitly on an owned console handle
// and defer the returned restore callback.
func EnableVirtualTerminal(f *os.File) (restore func() error, err error) {
	if f == nil {
		return nil, ErrInvalidTerminalHandle
	}
	handle := syscall.Handle(f.Fd())
	if handle == syscall.InvalidHandle || handle == 0 {
		return nil, ErrInvalidTerminalHandle
	}
	var originalMode uint32
	r1, _, callErr := procGetConsoleMode.Call(uintptr(handle), uintptr(unsafe.Pointer(&originalMode)))
	if r1 == 0 {
		return nil, fmt.Errorf("%w: GetConsoleMode: %v", ErrInvalidTerminalHandle, callErr)
	}
	newMode := originalMode | enableVirtualTerminalProcessing
	if newMode != originalMode {
		r2, _, setErr := procSetConsoleMode.Call(uintptr(handle), uintptr(newMode))
		if r2 == 0 {
			return nil, fmt.Errorf("%w: SetConsoleMode: %v", ErrInvalidTerminalHandle, setErr)
		}
	}
	var once sync.Once
	var restoreErr error
	restore = func() error {
		once.Do(func() {
			if newMode != originalMode {
				r, _, e := procSetConsoleMode.Call(uintptr(handle), uintptr(originalMode))
				if r == 0 {
					restoreErr = fmt.Errorf("colors: restore SetConsoleMode failed: %v", e)
				}
			}
		})
		return restoreErr
	}
	return restore, nil
}
