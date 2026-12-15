// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

package docker

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/nomad/helper/pluginutils/hclutils"
	"github.com/hashicorp/nomad/helper/testlog"
	"github.com/hashicorp/nomad/nomad/structs"
	"github.com/hashicorp/nomad/plugins/drivers"
	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"
)

func TestInProcessLogsConfig(t *testing.T) {
	var cfg DriverConfig
	hclutils.NewConfigParser(configSpec).ParseHCL(t, `config { in_process_log_collection = true }`, &cfg)
	d := &Driver{config: &cfg}
	caps, err := d.Capabilities()
	require.NoError(t, err)
	require.False(t, caps.DisableLogCollection)
	require.Equal(t, runtime.GOOS == "linux", d.UseInProcessLogs(&structs.Task{}))
	require.False(t, d.UseInProcessLogs(&structs.Task{Config: map[string]any{"tty": true}}))
	task := &drivers.TaskConfig{}
	require.False(t, d.inProcessLogs(task)) // existing FIFO pair or external driver
	task.LogConfig = structs.DefaultLogConfig()
	require.True(t, d.inProcessLogs(task))
	task.LogConfig.Disabled = true
	require.False(t, d.inProcessLogs(task))
	task.LogConfig.Disabled = false
	cfg.DisableLogCollection = true
	require.False(t, d.inProcessLogs(task))
	disabled, err := d.Capabilities()
	require.NoError(t, err)
	require.True(t, disabled.DisableLogCollection)
	require.False(t, caps.DisableLogCollection)
	require.False(t, d.UseInProcessLogs(&structs.Task{}))
}

type testLogClient func(context.Context, string, client.ContainerLogsOptions) (client.ContainerLogsResult, error)

func (f testLogClient) ContainerLogs(ctx context.Context, id string, opts client.ContainerLogsOptions) (client.ContainerLogsResult, error) {
	return f(ctx, id, opts)
}

func logHandle(t *testing.T) *taskHandle {
	task := &drivers.TaskConfig{AllocDir: t.TempDir(), Name: "writer", LogConfig: structs.DefaultLogConfig()}
	require.NoError(t, os.MkdirAll(task.TaskDir().LogDir, 0700))
	return &taskHandle{logger: testlog.HCLogger(t), task: task, containerID: strings.Repeat("a", 64), doneCh: make(chan bool)}
}

func logFrame(stream byte, payload string) []byte {
	b := make([]byte, 8)
	b[0] = stream
	binary.BigEndian.PutUint32(b[4:], uint32(len(payload)))
	return append(b, payload...)
}

func TestInProcessLogsReconnect(t *testing.T) {
	h := logHandle(t)
	const stamp = "2026-01-01T10:00:00.123456789Z"
	first := logFrame(1, stamp+" out\n")
	second := logFrame(2, "2026-01-01T10:00:01.123456789Z err\n")
	api := testLogClient(func(ctx context.Context, id string, opts client.ContainerLogsOptions) (client.ContainerLogsResult, error) {
		require.Equal(t, h.containerID, id)
		require.True(t, opts.ShowStdout && opts.ShowStderr && opts.Timestamps)
		if opts.Follow {
			return io.NopCloser(bytes.NewReader(append(first, second[:12]...))), nil
		}
		require.Equal(t, stamp, opts.Since)
		return io.NopCloser(bytes.NewReader(append(first, second...))), nil
	})
	require.ErrorIs(t, h.streamLogs(t.Context(), api, true, time.Time{}), io.ErrUnexpectedEOF)
	close(h.doneCh)
	h.followLogs(t.Context(), testLogClient(func(ctx context.Context, id string, opts client.ContainerLogsOptions) (client.ContainerLogsResult, error) {
		if opts.Follow {
			return nil, errors.New("unavailable")
		}
		return api(ctx, id, opts)
	}), time.Now())
	for stream, expected := range map[string]string{"stdout": "out\n", "stderr": "err\n"} {
		got, err := os.ReadFile(filepath.Join(h.task.TaskDir().LogDir, "writer."+stream+".0"))
		require.NoError(t, err)
		require.Equal(t, expected, string(got))
	}
}

func TestInProcessLogsCancelRetry(t *testing.T) {
	h := logHandle(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	called := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.followLogs(ctx, testLogClient(func(context.Context, string, client.ContainerLogsOptions) (client.ContainerLogsResult, error) {
			close(called)
			return nil, errors.New("unavailable")
		}), time.Time{})
	}()
	select {
	case <-called:
	case <-time.After(3 * time.Second):
		t.Fatal("no request")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("stream did not stop")
	}
}

func TestInProcessLogsRejectOversizedFrame(t *testing.T) {
	h := logHandle(t)
	api := testLogClient(func(context.Context, string, client.ContainerLogsOptions) (client.ContainerLogsResult, error) {
		return io.NopCloser(strings.NewReader("\x01\x00\x00\x00\xff\xff\xff\xff")), nil
	})
	require.ErrorContains(t, h.streamLogs(t.Context(), api, true, time.Time{}), "invalid Docker log frame")
}

func TestInProcessLogsShutdown(t *testing.T) {
	d := &Driver{tasks: newTaskStore()}
	d.tasks.Set("legacy", &taskHandle{})
	for _, name := range []string{"a", "b"} {
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		d.tasks.Set(name, &taskHandle{logStream: &logStream{cancel: cancel, done: done}})
		go func() {
			<-ctx.Done()
			close(done)
		}()
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	require.NoError(t, d.Shutdown(ctx))
	require.NoError(t, d.Shutdown(ctx))
}
