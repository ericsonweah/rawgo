//go:build !unix

package queue

import "os"

func tryLockStorageFile(_ *os.File) error {
	return nil
}

func unlockStorageFile(_ *os.File) error {
	return nil
}
