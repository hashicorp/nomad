// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

package logplugin

import (
	"net"
	"os"

	"golang.org/x/sys/unix"
)

func matchesPeer(c *net.UnixConn, pid int) bool {
	raw, err := c.SyscallConn()
	if err != nil {
		return false
	}
	var match bool
	err = raw.Control(func(fd uintptr) {
		cred, err := unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		match = err == nil && int(cred.Pid) == pid && int(cred.Uid) == os.Geteuid()
	})
	return err == nil && match
}
