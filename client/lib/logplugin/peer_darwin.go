// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

package logplugin

import (
	"net"

	"golang.org/x/sys/unix"
)

func matchesPeer(c *net.UnixConn, pid int) bool {
	raw, err := c.SyscallConn()
	if err != nil {
		return false
	}
	var match bool
	err = raw.Control(func(fd uintptr) {
		peer, err := unix.GetsockoptInt(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERPID)
		match = err == nil && peer == pid
	})
	return err == nil && match
}
