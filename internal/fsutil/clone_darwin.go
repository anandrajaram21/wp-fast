//go:build darwin

package fsutil

import "golang.org/x/sys/unix"

func cloneTree(src, dst string) error {
	return unix.Clonefile(src, dst, unix.CLONE_NOFOLLOW)
}
