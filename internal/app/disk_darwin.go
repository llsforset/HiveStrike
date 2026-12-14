//go:build darwin

package app

import "syscall"

// freeOnDisk is how many bytes a process that is not root may still write
// under dir. On macOS the size of a block is Bsize.
func freeOnDisk(dir string) (int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return int64(st.Bsize) * int64(st.Bavail), nil
}
