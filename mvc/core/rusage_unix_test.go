//go:build unix

package core_test

import (
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

func sampleProcessMemoryAndFDs() (currentRSSBytes uint64, peakRSSBytes uint64, openFDs int) {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err == nil && ru.Maxrss > 0 {
		if runtime.GOOS == "darwin" || runtime.GOOS == "ios" {
			// Darwin/Mach reports ru_maxrss in bytes.
			peakRSSBytes = uint64(ru.Maxrss)
		} else {
			// Linux/BSD report ru_maxrss in kilobytes.
			peakRSSBytes = uint64(ru.Maxrss) * 1024
		}
	}

	// On Linux, /proc/self/statm field 1 reports exact current resident pages.
	if runtime.GOOS == "linux" {
		if raw, err := os.ReadFile("/proc/self/statm"); err == nil {
			fields := strings.Fields(string(raw))
			if len(fields) >= 2 {
				if pages, pErr := strconv.ParseUint(fields[1], 10, 64); pErr == nil {
					currentRSSBytes = pages * uint64(os.Getpagesize())
				}
			}
		}
	}
	if currentRSSBytes == 0 {
		currentRSSBytes = peakRSSBytes
	}

	fdDir := "/dev/fd"
	if runtime.GOOS == "linux" {
		fdDir = "/proc/self/fd"
	}
	if entries, err := os.ReadDir(fdDir); err == nil {
		// Subtract 1 for the directory descriptor opened by os.ReadDir itself.
		if len(entries) > 0 {
			openFDs = len(entries) - 1
		}
	}
	return currentRSSBytes, peakRSSBytes, openFDs
}
