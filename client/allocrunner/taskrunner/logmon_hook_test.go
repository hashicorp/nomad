// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

package taskrunner

import (
	"context"
	"encoding/json"
	"maps"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	plugin "github.com/hashicorp/go-plugin"
	"github.com/hashicorp/nomad/ci"
	"github.com/hashicorp/nomad/client/allocdir"
	"github.com/hashicorp/nomad/client/allocrunner/interfaces"
	"github.com/hashicorp/nomad/helper/testlog"
	"github.com/hashicorp/nomad/nomad/mock"
	"github.com/hashicorp/nomad/plugins/drivers"
	pstructs "github.com/hashicorp/nomad/plugins/shared/structs"
	"github.com/shoenig/test/must"
	"github.com/stretchr/testify/require"
)

// Statically assert the logmon hook implements the expected interfaces
var _ interfaces.TaskPrestartHook = (*logmonHook)(nil)
var _ interfaces.TaskStopHook = (*logmonHook)(nil)

// TestTaskRunner_LogmonHook_LoadReattach unit tests loading logmon reattach
// config from persisted hook state.
func TestTaskRunner_LogmonHook_LoadReattach(t *testing.T) {
	ci.Parallel(t)

	// No hook data should return nothing
	cfg, err := reattachConfigFromHookData(nil)
	require.Nil(t, cfg)
	require.NoError(t, err)

	// Hook data without the appropriate key should return nothing
	cfg, err = reattachConfigFromHookData(map[string]string{"foo": "bar"})
	require.Nil(t, cfg)
	require.NoError(t, err)

	// Create a realistic reattach config and roundtrip it
	addr, err := net.ResolveTCPAddr("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	orig := &plugin.ReattachConfig{
		Protocol: plugin.ProtocolGRPC,
		Addr:     addr,
		Pid:      4,
	}
	origJSON, err := json.Marshal(pstructs.ReattachConfigFromGoPlugin(orig))
	require.NoError(t, err)

	cfg, err = reattachConfigFromHookData(map[string]string{
		logmonReattachKey: string(origJSON),
	})
	require.NoError(t, err)

	require.Equal(t, orig, cfg)
}

// TestTaskRunner_LogmonHook_StartStop asserts that a new logmon is created the
// first time Prestart is called, reattached to on subsequent restarts, and
// killed on Stop.
func TestTaskRunner_LogmonHook_StartStop(t *testing.T) {
	ci.Parallel(t)

	alloc := mock.BatchAlloc()
	task := alloc.Job.TaskGroups[0].Tasks[0]

	allocDir := t.TempDir()
	logDir := filepath.Join(allocDir, "logs")
	must.NoError(t, os.Mkdir(logDir, 0755))

	hookConf := newLogMonHookConfig(task.Name, task.LogConfig, logDir)
	runner := &TaskRunner{
		logmonHookConfig: hookConf,
		taskDir:          &allocdir.TaskDir{AllocDir: allocDir}}
	hook := newLogMonHook(runner, testlog.HCLogger(t))

	req := interfaces.TaskPrestartRequest{
		Task: task,
	}
	resp := interfaces.TaskPrestartResponse{}

	// First prestart should set reattach key but never be Done as it needs
	// to rerun on agent restarts to reattach.
	require.NoError(t, hook.Prestart(context.Background(), &req, &resp))
	defer hook.Stop(context.Background(), nil, nil)

	require.False(t, resp.Done)
	origHookData := resp.State[logmonReattachKey]
	require.NotEmpty(t, origHookData)

	// Running prestart again should effectively noop as it reattaches to
	// the running logmon.
	req.PreviousState = map[string]string{
		logmonReattachKey: origHookData,
	}
	require.NoError(t, hook.Prestart(context.Background(), &req, &resp))
	require.False(t, resp.Done)
	origHookData = resp.State[logmonReattachKey]
	require.Equal(t, origHookData, req.PreviousState[logmonReattachKey])

	// Running stop should shutdown logmon
	stopReq := interfaces.TaskStopRequest{
		ExistingState: maps.Clone(resp.State),
	}
	require.NoError(t, hook.Stop(context.Background(), &stopReq, nil))
}

func TestTaskRunner_LogmonHook_DisabledOnRecovery(t *testing.T) {
	ci.Parallel(t)
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("requires Unix peer PID verification")
	}

	for _, step := range []string{"prestart", "stop"} {
		t.Run(step, func(t *testing.T) {
			task := mock.BatchAlloc().Job.TaskGroups[0].Tasks[0]
			cfg := newLogMonHookConfig(task.Name, task.LogConfig, t.TempDir())
			logger := testlog.HCLogger(t)
			old := newLogMonHook(&TaskRunner{logmonHookConfig: cfg}, logger)
			require.NoError(t, old.launchLogMon(nil))
			t.Cleanup(old.logmonPluginClient.Kill)
			rc := pstructs.ReattachConfigFromGoPlugin(old.logmonPluginClient.ReattachConfig())
			data, err := json.Marshal(rc)
			require.NoError(t, err)
			state := map[string]string{logmonReattachKey: string(data)}

			hook := newLogMonHook(&TaskRunner{
				logmonHookConfig:   cfg,
				driverCapabilities: &drivers.Capabilities{DisableLogCollection: true},
			}, logger)
			if step == "prestart" {
				resp := &interfaces.TaskPrestartResponse{}
				req := &interfaces.TaskPrestartRequest{PreviousState: state, Task: task}
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				require.NoError(t, hook.Prestart(ctx, req, resp))
				require.Equal(t, state, resp.State)
				require.False(t, old.logmonPluginClient.Exited())
				resp = &interfaces.TaskPrestartResponse{}
				require.NoError(t, hook.Prestart(t.Context(), req, resp))
				require.Empty(t, resp.State)
			} else {
				req := &interfaces.TaskStopRequest{ExistingState: state}
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				require.NoError(t, hook.Stop(ctx, req, nil))
			}
			require.Eventually(t, old.logmonPluginClient.Exited, 3*time.Second, 10*time.Millisecond)
		})
	}
}

// TestTaskRunner_LogmonHook_Disabled asserts that no logmon running or expected
// by any of the lifecycle hooks.
func TestTaskRunner_LogmonHook_Disabled(t *testing.T) {
	ci.Parallel(t)

	alloc := mock.BatchAlloc()
	task := alloc.Job.TaskGroups[0].Tasks[0]
	task.LogConfig.Disabled = true

	allocDir := t.TempDir()
	logDir := filepath.Join(allocDir, "logs")
	must.NoError(t, os.Mkdir(logDir, 0755))

	hookConf := newLogMonHookConfig(task.Name, task.LogConfig, logDir)
	runner := &TaskRunner{
		logmonHookConfig: hookConf,
		taskDir:          &allocdir.TaskDir{AllocDir: allocDir}}
	hook := newLogMonHook(runner, testlog.HCLogger(t))

	req := interfaces.TaskPrestartRequest{Task: task}
	resp := interfaces.TaskPrestartResponse{}

	// First prestart should not set reattach key and never be Done.
	must.NoError(t, hook.Prestart(context.Background(), &req, &resp))
	t.Cleanup(func() { hook.Stop(context.Background(), nil, nil) })

	must.False(t, resp.Done)
	hookData, ok := resp.State[logmonReattachKey]
	must.False(t, ok)
	must.Eq(t, "", hookData)

	// Running prestart again should still be a noop
	req.PreviousState = map[string]string{}
	must.NoError(t, hook.Prestart(context.Background(), &req, &resp))

	must.False(t, resp.Done)
	hookData, ok = resp.State[logmonReattachKey]
	must.False(t, ok)
	must.Eq(t, "", hookData)

	// PreviousState should always be initialized by the caller, but just
	// belt-and-suspenders for this test to ensure we can't panic on this code
	// path
	req.PreviousState = nil
	must.NoError(t, hook.Prestart(context.Background(), &req, &resp))

	// Running stop should not error even with no running logmon
	stopReq := interfaces.TaskStopRequest{
		ExistingState: maps.Clone(resp.State),
	}
	must.NoError(t, hook.Stop(context.Background(), &stopReq, nil))
}
