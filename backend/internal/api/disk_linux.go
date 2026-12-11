//go:build linux

package api

import "syscall"

// diskStats reports total and available bytes for the filesystem that holds path.
// Bavail (not Bfree) is used so the UI shows space actually writable by the
// service account, which matters on ext4 filesystems with reserved blocks.
func diskStats(path string) (total, free int64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, err
	}
	total = int64(st.Blocks) * int64(st.Bsize)
	free = int64(st.Bavail) * int64(st.Bsize)
	if total < 0 {
		total = 0
	}
	if free < 0 {
		free = 0
	}
	return total, free, nil
}
