//go:build !unix

package logger

// First-party RawGo incorporation provenance:
// Adapted from github.com/ericsonweah/rawgo/primitives/queue/flock_other.go (v0.2.0) and maintained
// independently by github.com/ericsonweah/rawgo/primitives/logger. On non-Unix platforms, single-writer
// lock enforcement relies on the in-process path registry.

func tryFlockExclusive(_ uintptr) error {
	return nil
}

func unlockFlock(_ uintptr) error {
	return nil
}
