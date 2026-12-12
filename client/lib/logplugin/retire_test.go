// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

//go:build linux || darwin

package logplugin

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	plugin "github.com/hashicorp/go-plugin"
	"github.com/hashicorp/nomad/client/logmon/proto"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestRetire_Unresponsive(t *testing.T) {
	dir, err := os.MkdirTemp("", "log")
	require.NoError(t, err)
	defer os.RemoveAll(dir)
	l, err := net.Listen("unix", filepath.Join(dir, "sock"))
	require.NoError(t, err)
	defer l.Close()

	rc := &plugin.ReattachConfig{Pid: os.Getpid(), Addr: l.Addr(), Protocol: plugin.ProtocolGRPC}
	ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
	defer cancel()
	err = Retire(ctx, rc, proto.LogMon_Stop_FullMethodName)
	require.Equal(t, codes.DeadlineExceeded, status.Code(err))
}
