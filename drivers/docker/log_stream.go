// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

package docker

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"runtime"
	"time"

	"github.com/containerd/errdefs"
	"github.com/hashicorp/nomad/client/logmon/logging"
	"github.com/hashicorp/nomad/nomad/structs"
	"github.com/hashicorp/nomad/plugins/drivers"
	"github.com/moby/moby/client"
)

// Docker's TTY stream is unframed. Keep the existing logger for it because
// timestamps cannot be reliably separated from arbitrary terminal output.
func (d *Driver) UseInProcessLogs(task *structs.Task) bool {
	if runtime.GOOS != "linux" || !d.config.InProcessLogCollection || d.config.DisableLogCollection {
		return false
	}
	tty, set := task.Config["tty"]
	return !set || tty == false
}

func (d *Driver) inProcessLogs(task *drivers.TaskConfig) bool {
	return d.config.InProcessLogCollection && task.LogConfig != nil &&
		!task.LogConfig.Disabled && loggingIsEnabled(d.config, task)
}

type logStream struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// Shutdown flushes all in-process writers in parallel within the plugin
// manager's deadline. ContainerWait and the containers themselves outlive us.
func (d *Driver) Shutdown(ctx context.Context) error {
	var streams []*logStream
	d.tasks.lock.RLock()
	for _, task := range d.tasks.store {
		if stream := task.logStream; stream != nil {
			stream.cancel()
			streams = append(streams, stream)
		}
	}
	d.tasks.lock.RUnlock()
	for _, stream := range streams {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-stream.done:
		}
	}
	return nil
}

// Keep the Docker stream and the two rotators on one goroutine. Backpressure
// goes to the Docker API rather than an unbounded queue in the client.
func (h *taskHandle) startLogStream(parent context.Context, since time.Time) {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	h.logStream = &logStream{cancel: cancel, done: done}
	go func() {
		defer close(done)
		defer cancel()
		h.followLogs(ctx, h.infinityClient, since)
	}()
}

type logClient interface {
	ContainerLogs(context.Context, string, client.ContainerLogsOptions) (client.ContainerLogsResult, error)
}

func (h *taskHandle) followLogs(ctx context.Context, docker logClient, since time.Time) {
	delay := time.Second
	for ctx.Err() == nil {
		err := h.streamLogs(ctx, docker, true, since)
		if ctx.Err() != nil || errdefs.IsNotFound(err) || errdefs.IsNotImplemented(err) {
			return
		}
		if err != nil {
			h.logger.Warn("failed to stream Docker logs", "error", err, "retry_in", delay)
		}
		select {
		case <-ctx.Done():
			return
		case <-h.doneCh:
			// The task may have exited during reconnect backoff.
			if err := h.streamLogs(ctx, docker, false, since); err != nil {
				h.logger.Warn("failed to drain Docker logs", "error", err)
			}
			return
		case <-time.After(delay):
			delay = min(2*delay, 30*time.Second)
		}
	}
}

func (h *taskHandle) streamLogs(ctx context.Context, docker logClient, follow bool, since time.Time) (result error) {
	cfg := h.task.LogConfig
	if cfg.MaxFiles <= 0 || cfg.MaxFileSizeMB <= 0 {
		return errors.New("invalid log rotation limits")
	}
	open := func(stream string) (*logging.FileRotator, error) {
		return logging.NewFileRotator(h.task.TaskDir().LogDir, h.task.Name+"."+stream,
			cfg.MaxFiles, int64(cfg.MaxFileSizeMB)<<20, h.logger, h.task.AllocDir)
	}
	stdout, err := open("stdout")
	if err != nil {
		return err
	}
	defer stdout.Close()
	stderr, err := open("stderr")
	if err != nil {
		return err
	}
	defer stderr.Close()

	cursor, err := openLogCursor(h.task, h.containerID, since)
	if err != nil {
		return err
	}
	flush := func() error { return errors.Join(stdout.Flush(), stderr.Flush()) }
	defer func() { result = errors.Join(result, cursor.close(flush)) }()
	opts := client.ContainerLogsOptions{
		ShowStdout: true, ShowStderr: true, Follow: follow,
		Timestamps: true, Since: cursor.since(),
	}
	body, err := docker.ContainerLogs(ctx, h.containerID, opts)
	if err != nil {
		return err
	}
	defer body.Close()
	// Unlike StdCopy, bound allocations even for a corrupt frame header.
	var header [8]byte
	var frame []byte
	for {
		if _, err := io.ReadFull(body, header[:]); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		size := binary.BigEndian.Uint32(header[4:])
		if size > 1<<20 || (header[0] != 1 && header[0] != 2) {
			return errors.New("invalid Docker log frame")
		}
		if size > uint32(cap(frame)) {
			frame = make([]byte, max(size, 16*1024+64))
		}
		frame = frame[:size]
		if _, err := io.ReadFull(body, frame); err != nil {
			return err
		}
		dst := stdout
		if header[0] == 2 {
			dst = stderr
		}
		if err := cursor.writeFrame(header[0], dst, frame, flush); err != nil {
			return err
		}
	}
}
