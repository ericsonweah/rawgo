//go:build !windows

package colors

import (
	"errors"
	"os"
)

// ErrInvalidTerminalHandle is returned when EnableVirtualTerminal is called with a
// nil file or a closed handle.
var ErrInvalidTerminalHandle = errors.New("colors: invalid or non-console terminal handle")

// EnableVirtualTerminal validates the caller-supplied handle f and returns an
// idempotent no-op restore callback on POSIX platforms (Linux, macOS, BSD), where
// ECMA-48 SGR sequences are interpreted directly by the terminal emulator without
// kernel line-discipline mode changes.
//
// On Windows, EnableVirtualTerminal explicitly enables ENABLE_VIRTUAL_TERMINAL_PROCESSING
// (0x0004) on f and restores the prior console mode when restore() is called.
func EnableVirtualTerminal(f *os.File) (restore func() error, err error) {
	if f == nil {
		return nil, ErrInvalidTerminalHandle
	}
	if _, statErr := f.Stat(); statErr != nil {
		return nil, ErrInvalidTerminalHandle
	}
	return func() error { return nil }, nil
}
