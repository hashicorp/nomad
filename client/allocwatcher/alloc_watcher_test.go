// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

package allocwatcher

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	hclog "github.com/hashicorp/go-hclog"
	"github.com/hashicorp/nomad/ci"
	"github.com/hashicorp/nomad/client/allocdir"
	"github.com/hashicorp/nomad/client/config"
	cstructs "github.com/hashicorp/nomad/client/structs"
	"github.com/hashicorp/nomad/helper/testlog"
	"github.com/hashicorp/nomad/nomad/mock"
	"github.com/hashicorp/nomad/nomad/structs"
	"github.com/hashicorp/nomad/testutil"
	"github.com/shoenig/test/must"
	"github.com/stretchr/testify/require"
)

// fakeAllocRunner implements AllocRunnerMeta
type fakeAllocRunner struct {
	alloc       *structs.Allocation
	AllocDir    allocdir.Interface
	Broadcaster *cstructs.AllocBroadcaster
}

// newFakeAllocRunner creates a new AllocRunnerMeta. Callers must call
// AllocDir.Destroy() when finished.
func newFakeAllocRunner(t *testing.T, logger hclog.Logger) *fakeAllocRunner {
	alloc := mock.Alloc()
	alloc.Job.TaskGroups[0].EphemeralDisk.Sticky = true
	alloc.Job.TaskGroups[0].EphemeralDisk.Migrate = true

	path := t.TempDir()

	return &fakeAllocRunner{
		alloc:       alloc,
		AllocDir:    allocdir.NewAllocDir(logger, path, path, alloc.ID),
		Broadcaster: cstructs.NewAllocBroadcaster(logger),
	}
}

func (f *fakeAllocRunner) GetAllocDir() allocdir.Interface {
	return f.AllocDir
}

func (f *fakeAllocRunner) Listener() *cstructs.AllocListener {
	return f.Broadcaster.Listen()
}

func (f *fakeAllocRunner) Alloc() *structs.Allocation {
	return f.alloc
}

// countingRPCer implements RPCer, recording the number of calls and returning
// a fixed error.
type countingRPCer struct {
	err   error
	calls int
}

func (c *countingRPCer) RPC(method string, args any, reply any) error {
	c.calls++
	return c.err
}

// newConfig returns a new Config and cleanup func
func newConfig(t *testing.T) (Config, func()) {
	logger := testlog.HCLogger(t)

	prevAR := newFakeAllocRunner(t, logger)

	alloc := mock.Alloc()
	alloc.PreviousAllocation = prevAR.Alloc().ID
	alloc.Job.TaskGroups[0].EphemeralDisk.Sticky = true
	alloc.Job.TaskGroups[0].EphemeralDisk.Migrate = true
	alloc.Job.TaskGroups[0].Tasks[0].Driver = "mock_driver"

	config := Config{
		Alloc:          alloc,
		PreviousRunner: prevAR,
		RPC:            nil,
		Config:         nil,
		MigrateToken:   "fake_token",
		Logger:         logger,
	}

	cleanup := func() {
		prevAR.AllocDir.Destroy()
	}

	return config, cleanup
}

// TestPrevAlloc_Noop asserts that when no previous allocation is set the noop
// implementation is returned that does not block or perform migrations.
func TestPrevAlloc_Noop(t *testing.T) {
	ci.Parallel(t)

	conf, cleanup := newConfig(t)
	defer cleanup()

	conf.Alloc.PreviousAllocation = ""

	watcher, migrator := NewAllocWatcher(conf)
	require.NotNil(t, watcher)
	_, ok := migrator.(NoopPrevAlloc)
	require.True(t, ok, "expected migrator to be NoopPrevAlloc")

	done := make(chan int, 2)
	go func() {
		watcher.Wait(context.Background())
		done <- 1
		migrator.Migrate(context.Background(), nil)
		done <- 1
	}()
	require.False(t, watcher.IsWaiting())
	require.False(t, migrator.IsMigrating())
	<-done
	<-done
}

// TestPrevAlloc_LocalPrevAlloc_Block asserts that when a previous alloc runner
// is set a localPrevAlloc will block on it.
func TestPrevAlloc_LocalPrevAlloc_Block(t *testing.T) {
	ci.Parallel(t)

	conf, cleanup := newConfig(t)

	defer cleanup()

	conf.Alloc.Job.TaskGroups[0].Tasks[0].Config = map[string]any{
		"run_for": "500ms",
	}

	_, waiter := NewAllocWatcher(conf)

	// Wait in a goroutine with a context to make sure it exits at the right time
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		defer cancel()
		waiter.Wait(ctx)
	}()

	// Assert watcher is waiting
	testutil.WaitForResult(func() (bool, error) {
		return waiter.IsWaiting(), fmt.Errorf("expected watcher to be waiting")
	}, func(err error) {
		t.Fatalf("error: %v", err)
	})

	// Broadcast a non-terminal alloc update to assert only terminal
	// updates break out of waiting.
	update := conf.PreviousRunner.Alloc().Copy()
	update.DesiredStatus = structs.AllocDesiredStatusStop
	update.ModifyIndex++
	update.AllocModifyIndex++

	broadcaster := conf.PreviousRunner.(*fakeAllocRunner).Broadcaster
	err := broadcaster.Send(update)
	require.NoError(t, err)

	// Assert watcher is still waiting because alloc isn't terminal
	testutil.WaitForResult(func() (bool, error) {
		return waiter.IsWaiting(), fmt.Errorf("expected watcher to be waiting")
	}, func(err error) {
		t.Fatalf("error: %v", err)
	})

	// Stop the previous alloc and assert watcher stops blocking
	update = update.Copy()
	update.DesiredStatus = structs.AllocDesiredStatusStop
	update.ClientStatus = structs.AllocClientStatusComplete
	update.ModifyIndex++
	update.AllocModifyIndex++

	err = broadcaster.Send(update)
	require.NoError(t, err)

	testutil.WaitForResult(func() (bool, error) {
		if waiter.IsWaiting() {
			return false, fmt.Errorf("did not expect watcher to be waiting")
		}
		return !waiter.IsMigrating(), fmt.Errorf("did not expect watcher to be migrating")
	}, func(err error) {
		t.Fatalf("error: %v", err)
	})
}

// TestPrevAlloc_LocalPrevAlloc_Terminated asserts that when a previous alloc
// runner has already terminated the watcher does not block on the broadcaster.
func TestPrevAlloc_LocalPrevAlloc_Terminated(t *testing.T) {
	ci.Parallel(t)

	conf, cleanup := newConfig(t)
	defer cleanup()

	conf.PreviousRunner.Alloc().ClientStatus = structs.AllocClientStatusComplete

	waiter, _ := NewAllocWatcher(conf)

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	// Since prev alloc is terminal, Wait should exit immediately with no
	// context error
	require.NoError(t, waiter.Wait(ctx))
}

// TestPrevAlloc_LocalPrevAlloc_LostAllocStillRunning asserts that when the
// server's copy of the previous alloc is terminal (lost) but the local runner
// last broadcast a non-terminal state, the watcher blocks until the runner
// reports the alloc terminated.
func TestPrevAlloc_LocalPrevAlloc_LostAllocStillRunning(t *testing.T) {
	ci.Parallel(t)

	conf, cleanup := newConfig(t)
	defer cleanup()

	// Server marked the alloc lost, e.g. after a disconnect longer than
	// lost_after, while its tasks are still stopping locally.
	prevAlloc := conf.PreviousRunner.Alloc()
	prevAlloc.ClientStatus = structs.AllocClientStatusLost

	// Prime the broadcaster with the runner's non-terminal view so the
	// watcher's listener observes the alloc as still running.
	broadcaster := conf.PreviousRunner.(*fakeAllocRunner).Broadcaster
	running := prevAlloc.Copy()
	running.ClientStatus = structs.AllocClientStatusRunning
	require.NoError(t, broadcaster.Send(running))

	_, waiter := NewAllocWatcher(conf)

	done := make(chan struct{})
	go func() {
		defer close(done)
		waiter.Wait(context.Background())
	}()

	// The watcher must not return while the local broadcast state is
	// non-terminal, even though the server's copy says lost.
	select {
	case <-done:
		t.Fatal("watcher returned while previous alloc still running locally")
	case <-time.After(500 * time.Millisecond):
	}

	// The runner's terminal broadcast unblocks the watcher.
	terminal := running.Copy()
	terminal.ClientStatus = structs.AllocClientStatusComplete
	require.NoError(t, broadcaster.Send(terminal))

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("watcher did not return after previous alloc terminated")
	}
}

// TestPrevAlloc_LocalPrevAlloc_LostAllocTerminated asserts that when both the
// server's copy and the runner's last broadcast report the previous alloc as
// terminated, the watcher does not block.
func TestPrevAlloc_LocalPrevAlloc_LostAllocTerminated(t *testing.T) {
	ci.Parallel(t)

	conf, cleanup := newConfig(t)
	defer cleanup()

	prevAlloc := conf.PreviousRunner.Alloc()
	prevAlloc.ClientStatus = structs.AllocClientStatusLost

	broadcaster := conf.PreviousRunner.(*fakeAllocRunner).Broadcaster
	terminal := prevAlloc.Copy()
	terminal.ClientStatus = structs.AllocClientStatusComplete
	require.NoError(t, broadcaster.Send(terminal))

	_, waiter := NewAllocWatcher(conf)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	require.NoError(t, waiter.Wait(ctx))
}

// TestPrevAlloc_LocalPrevAlloc_LostAllocNoBroadcast asserts that when the
// server's copy of the previous alloc is terminal (lost) and the local runner
// has not broadcast any state, the watcher keeps the previous behavior and
// does not block.
func TestPrevAlloc_LocalPrevAlloc_LostAllocNoBroadcast(t *testing.T) {
	ci.Parallel(t)

	conf, cleanup := newConfig(t)
	defer cleanup()

	conf.PreviousRunner.Alloc().ClientStatus = structs.AllocClientStatusLost

	_, waiter := NewAllocWatcher(conf)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	require.NoError(t, waiter.Wait(ctx))
}

// TestPrevAlloc_StreamAllocDir_Error asserts that errors encountered while
// streaming a tar cause the migration to be cancelled and no files are written
// (migrations are atomic).
func TestPrevAlloc_StreamAllocDir_Error(t *testing.T) {
	ci.Parallel(t)

	dest := t.TempDir()

	// This test only unit tests streamAllocDir so we only need a partially
	// complete remotePrevAlloc
	prevAlloc := &remotePrevAlloc{
		logger:      testlog.HCLogger(t),
		allocID:     "123",
		prevAllocID: "abc",
		migrate:     true,
	}

	tarBuf := bytes.NewBuffer(nil)
	tw := tar.NewWriter(tarBuf)
	fooHdr := tar.Header{
		Name:     "foo.txt",
		Mode:     0666,
		Size:     1,
		ModTime:  time.Now(),
		Typeflag: tar.TypeReg,
	}
	err := tw.WriteHeader(&fooHdr)
	if err != nil {
		t.Fatalf("error writing file header: %v", err)
	}
	if _, err := tw.Write([]byte{'a'}); err != nil {
		t.Fatalf("error writing file: %v", err)
	}

	// Now write the error file
	contents := []byte("SENTINEL ERROR")
	err = tw.WriteHeader(&tar.Header{
		Name:       allocdir.SnapshotErrorFilename(prevAlloc.prevAllocID),
		Mode:       0666,
		Size:       int64(len(contents)),
		AccessTime: allocdir.SnapshotErrorTime,
		ChangeTime: allocdir.SnapshotErrorTime,
		ModTime:    allocdir.SnapshotErrorTime,
		Typeflag:   tar.TypeReg,
	})
	if err != nil {
		t.Fatalf("error writing sentinel file header: %v", err)
	}
	if _, err := tw.Write(contents); err != nil {
		t.Fatalf("error writing sentinel file: %v", err)
	}

	// Assert streamAllocDir fails
	err = prevAlloc.streamAllocDir(context.Background(), io.NopCloser(tarBuf), dest)
	if err == nil {
		t.Fatalf("expected an error from streamAllocDir")
	}
	if !strings.HasSuffix(err.Error(), string(contents)) {
		t.Fatalf("expected error to end with %q but found: %v", string(contents), err)
	}

	// streamAllocDir leaves cleanup to the caller on error, so assert
	// "foo.txt" was written
	fi, err := os.Stat(filepath.Join(dest, "foo.txt"))
	if err != nil {
		t.Fatalf("error reading foo.txt: %v", err)
	}
	if fi.Size() != fooHdr.Size {
		t.Fatalf("expected foo.txt to be size 1 but found %d", fi.Size())
	}
}

// TestPrevAlloc_StreamAllocDir_FileEscape asserts that an error is returned
// when the tar archive contains a file that escapes the allocation directory.
func TestPrevAlloc_StreamAllocDir_FileEscape(t *testing.T) {
	ci.Parallel(t)

	// This test only unit tests streamAllocDir so we only need a partially
	// complete remotePrevAlloc
	prevAlloc := &remotePrevAlloc{
		logger:      testlog.HCLogger(t),
		allocID:     "123",
		prevAllocID: "abc",
		migrate:     true,
	}

	// Create a tar archive with a file that escapes the allocation directory
	tarBuf := bytes.NewBuffer(nil)
	tw := tar.NewWriter(tarBuf)
	err := tw.WriteHeader(&tar.Header{
		Name:     "../escape.txt",
		Mode:     0666,
		Size:     1,
		ModTime:  time.Now(),
		Typeflag: tar.TypeReg,
	})
	must.NoError(t, err)
	_, err = tw.Write([]byte{'a'})
	t.Cleanup(func() { tw.Close() })
	must.NoError(t, err)

	// Attempt to stream the allocation directory
	dest := t.TempDir()
	err = prevAlloc.streamAllocDir(context.Background(), io.NopCloser(tarBuf), dest)
	must.EqError(t, err, "archive contains object that escapes alloc dir")
}

// TestPrevAlloc_Remote_Wait_TerminalError asserts that Wait stops watching
// rather than retrying forever when the server returns a terminal error.
func TestPrevAlloc_Remote_Wait_TerminalError(t *testing.T) {
	ci.Parallel(t)

	testCases := []struct {
		name string
		err  error
	}{
		{name: "permission denied", err: structs.ErrPermissionDenied},
		{name: "unknown allocation", err: structs.NewErrUnknownAllocation("abc")},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			rpc := &countingRPCer{err: tc.err}
			prevAlloc := &remotePrevAlloc{
				logger:      testlog.HCLogger(t),
				allocID:     "123",
				prevAllocID: "abc",
				migrate:     true,
				rpc:         rpc,
				config:      &config.Config{Region: "global", Node: &structs.Node{}},
			}

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			// Wait must return nil promptly without looping on the RPC.
			must.NoError(t, prevAlloc.Wait(ctx))
			must.Eq(t, 1, rpc.calls)
		})
	}
}
