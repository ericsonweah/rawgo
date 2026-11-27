//go:build !unix

package journal

import "os"

func tryLockFile(_ *os.File) error {
	return nil
}

func unlockFile(_ *os.File) error {
	return nil
}
