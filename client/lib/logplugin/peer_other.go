// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

//go:build !linux && !darwin

package logplugin

import "net"

func matchesPeer(*net.UnixConn, int) bool { return false }
