package standalone

import (
	"syscall"

	"github.com/prometheus/procfs"
)

type diskUsage struct {
	Total     uint64 `json:"total_bytes"`
	Used      uint64 `json:"used_bytes"`
	Available uint64 `json:"available_bytes"`
}

// Measure the filesystem containing the data directory, not the root mount.
// Space reserved for the OS is free but may not be writable by leap.
func dataVolume(dir string) *diskUsage {
	var fs syscall.Statfs_t
	if syscall.Statfs(dir, &fs) != nil || fs.Blocks == 0 || fs.Bsize <= 0 || fs.Bfree > fs.Blocks || fs.Bavail > fs.Bfree {
		return nil
	}
	size := uint64(fs.Bsize)
	return &diskUsage{Total: fs.Blocks * size, Used: (fs.Blocks - fs.Bfree) * size, Available: fs.Bavail * size}
}

type networkUsage struct {
	Sent     uint64 `json:"sent_bytes"`
	Received uint64 `json:"received_bytes"`
}

func readInterfaces() procfs.NetDev {
	fs, err := procfs.NewDefaultFS()
	if err != nil {
		return nil
	}
	dev, err := fs.NetDev()
	if err != nil {
		return nil
	}
	delete(dev, "lo")
	return dev
}

// Network counters belong to the current network namespace. Compare each
// interface separately so adding, removing or resetting one cannot cause a spike.
func networkDelta(previous, current procfs.NetDev) (networkUsage, bool) {
	var diff networkUsage
	valid := false
	for name, row := range current {
		before, ok := previous[name]
		if !ok || row.TxBytes < before.TxBytes || row.RxBytes < before.RxBytes {
			continue
		}
		diff.Sent += row.TxBytes - before.TxBytes
		diff.Received += row.RxBytes - before.RxBytes
		valid = true
	}
	return diff, valid
}
