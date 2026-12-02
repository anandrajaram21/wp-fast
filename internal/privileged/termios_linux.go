//go:build linux

package privileged

import "golang.org/x/sys/unix"

const ioctlReadTermios = unix.TCGETS
