//go:build !unix

package store

import "os"

func acquireStoreFlock(_ *os.File) error {
	return nil
}

func releaseStoreFlock(_ *os.File) {}
