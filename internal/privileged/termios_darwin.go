//go:build darwin

package privileged

import "golang.org/x/sys/unix"

const ioctlReadTermios = unix.TIOCGETA
