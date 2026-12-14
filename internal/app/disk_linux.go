//go:build linux

package app

import "syscall"

// freeOnDisk is how many bytes a process that is not root may still write
// under dir. On Linux the size of a block is Frsize. Bavail leaves out the
// share of the disk only root may use, which is what this engine writes as.
func freeOnDisk(dir string) (int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return int64(st.Frsize) * int64(st.Bavail), nil
}
