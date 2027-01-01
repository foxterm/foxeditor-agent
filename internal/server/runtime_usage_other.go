//go:build !darwin && !linux

package server

// readProcessUsage reports no OS process data on platforms the Agent does not ship.
func readProcessUsage() processUsage {
	return processUsage{}
}
