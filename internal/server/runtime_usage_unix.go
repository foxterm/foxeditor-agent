//go:build darwin || linux

package server

import (
	"runtime"
	"syscall"
)

// readProcessUsage returns getrusage data for the Agent process. ru_maxrss is bytes on macOS and
// kilobytes on Linux, so Linux is normalized to bytes. CPU time is cumulative for the process.
func readProcessUsage() processUsage {
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
		return processUsage{}
	}
	peakRSS := usage.Maxrss
	if peakRSS < 0 {
		peakRSS = 0
	}
	peakRSSBytes := peakRSS
	if runtime.GOOS == "linux" {
		peakRSSBytes *= 1024
	}
	return processUsage{
		PeakRSSBytes:     peakRSSBytes,
		UserCPUSeconds:   timevalSeconds(usage.Utime),
		SystemCPUSeconds: timevalSeconds(usage.Stime),
	}
}

func timevalSeconds(value syscall.Timeval) float64 {
	return float64(value.Sec) + float64(value.Usec)/1e6
}
