// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

// Package logplugin retires saved logging plugins without starting replacements.
package logplugin

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"

	plugin "github.com/hashicorp/go-plugin"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/emptypb"
)

// Retire sends the plugin-specific Stop and go-plugin's controller shutdown
// on one verified connection. Client.Kill can signal a recycled PID and its
// controller RPC has no deadline. Never signal a process from saved state.
func Retire(ctx context.Context, rc *plugin.ReattachConfig, stopMethod string) error {
	if rc == nil {
		return nil
	}
	addr, ok := rc.Addr.(*net.UnixAddr)
	if !ok || addr == nil || !filepath.IsAbs(addr.Name) || rc.Pid <= 1 || rc.Protocol != plugin.ProtocolGRPC {
		return errors.New("invalid or unsupported log plugin endpoint")
	}
	if gone(rc.Pid) {
		return nil
	}
	var dialed atomic.Bool
	dial := func(ctx context.Context, _ string) (net.Conn, error) {
		if !dialed.CompareAndSwap(false, true) {
			return nil, net.ErrClosed
		}
		c, err := (&net.Dialer{}).DialContext(ctx, "unix", addr.Name)
		if err != nil {
			return nil, err
		}
		if !matchesPeer(c.(*net.UnixConn), rc.Pid) {
			c.Close()
			return nil, errors.New("unexpected log plugin peer")
		}
		return c, nil
	}
	conn, err := grpc.NewClient("passthrough:///log-plugin", grpc.WithContextDialer(dial),
		grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithDisableRetry())
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.Invoke(ctx, stopMethod, &emptypb.Empty{}, &emptypb.Empty{}); err != nil {
		return err
	}
	// go-plugin stops the server before replying. Verify exit rather than
	// interpreting the resulting closed transport as a successful shutdown.
	_ = conn.Invoke(ctx, "/plugin.GRPCController/Shutdown", &emptypb.Empty{}, &emptypb.Empty{})
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for !gone(rc.Pid) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
	return nil
}

func gone(pid int) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return errors.Is(err, os.ErrProcessDone)
	}
	defer p.Release()
	err = p.Signal(syscall.Signal(0))
	return errors.Is(err, os.ErrProcessDone) || errors.Is(err, syscall.ESRCH)
}
