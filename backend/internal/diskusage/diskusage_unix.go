//go:build !windows

package diskusage

import (
	"io/fs"
	"syscall"
)

func freed(info fs.FileInfo) int64 {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return info.Size()
	}
	if stat.Nlink > 1 && !info.IsDir() {
		return 0
	}
	return stat.Blocks * 512
}

// Volume returns the free and total space of the disk that holds path.
func Volume(path string) (free, total int64, err error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return 0, 0, err
	}
	block := int64(stat.Bsize)                                         //nolint:unconvert // its type differs between systems
	return int64(stat.Bavail) * block, int64(stat.Blocks) * block, nil //nolint:gosec // block counts are far below the limit
}
