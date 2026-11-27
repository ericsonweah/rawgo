//go:build !unix

package stream

// Provenance: Non-Unix fallback for single-writer directory locking; paired with
// in-process path registry in storage.go. Cross-process OS advisory locking requires unix.

import "os"

func tryLockFile(_ *os.File) error {
	return nil
}

func unlockFile(_ *os.File) error {
	return nil
}
