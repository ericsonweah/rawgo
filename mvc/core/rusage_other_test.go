//go:build !unix

package core_test

func sampleProcessMemoryAndFDs() (currentRSSBytes uint64, peakRSSBytes uint64, openFDs int) {
	return 0, 0, -1
}
