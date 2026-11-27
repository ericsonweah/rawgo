//go:build !unix

package agent

func queryDiskSpace(_ string) (freeBytes, totalBytes uint64) {
	return 0, 0
}
