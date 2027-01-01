// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

package pool

import (
	"crypto/tls"
	"net"
	"testing"
	"time"

	"github.com/hashicorp/nomad/helper/testlog"
	"github.com/hashicorp/yamux"
	"github.com/shoenig/test/must"
)

func TestConnPool_GetNewConn_SilentListenerTimeout(t *testing.T) {
	// A listener that accepts the connection but never speaks, so the TLS
	// handshake triggered by the multiplex write would block indefinitely
	// without a deadline covering it.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	must.NoError(t, err)
	defer ln.Close()

	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			accepted <- conn
		}
	}()
	defer func() {
		select {
		case conn := <-accepted:
			conn.Close()
		default:
		}
	}()

	tlsWrap := func(_ string, conn net.Conn) (net.Conn, error) {
		return tls.Client(conn, &tls.Config{InsecureSkipVerify: true}), nil //nolint:gosec // test against a silent listener
	}
	p := NewPool(testlog.HCLogger(t), time.Minute, 10, tlsWrap, yamux.DefaultConfig(), 200*time.Millisecond)
	defer p.Shutdown()

	type result struct {
		conn *Conn
		err  error
	}
	resultCh := make(chan result, 1)
	start := time.Now()
	go func() {
		conn, err := p.getNewConn("global", ln.Addr())
		resultCh <- result{conn: conn, err: err}
	}()

	select {
	case res := <-resultCh:
		must.Nil(t, res.conn)
		must.Error(t, res.err)
		must.Less(t, time.Since(start), 2*time.Second)
	case <-time.After(2 * time.Second):
		t.Fatal("getNewConn did not return within 2s against a silent listener; dial timeout does not cover the TLS handshake")
	}
}
