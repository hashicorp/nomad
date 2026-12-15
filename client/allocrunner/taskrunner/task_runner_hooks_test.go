// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

package taskrunner

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hashicorp/nomad/client/allocrunner/hookstats"
	"github.com/hashicorp/nomad/client/allocrunner/interfaces"
	trstate "github.com/hashicorp/nomad/client/allocrunner/taskrunner/state"
	"github.com/hashicorp/nomad/client/config"
	"github.com/hashicorp/nomad/client/taskenv"
	"github.com/hashicorp/nomad/helper/testlog"
	"github.com/hashicorp/nomad/nomad/structs"
	"github.com/hashicorp/nomad/plugins/drivers"
	"github.com/shoenig/test/must"
)

type blockedTemplate struct {
	t      *testing.T
	exit   chan *drivers.ExitResult
	result *drivers.ExitResult
	live   bool
}

func (*blockedTemplate) Name() string { return templateHookName }

func (h *blockedTemplate) Prestart(ctx context.Context, _ *interfaces.TaskPrestartRequest, _ *interfaces.TaskPrestartResponse) error {
	h.exit <- h.result
	if h.live {
		synctest.Wait()
		return ctx.Err()
	}
	select {
	case <-ctx.Done():
	case <-time.After(time.Minute):
		h.t.Fatal("still rendering after Docker exited")
	}
	return nil
}

func TestTaskRunner_RecoveredDockerExitDuringTemplate(t *testing.T) {
	for name, result := range map[string]*drivers.ExitResult{
		"success":      {},
		"nonzero":      {ExitCode: 1, Err: errors.New("non-zero exit")},
		"wait failure": {Err: errors.New("RPC unavailable")},
		"stopped":      {Err: errors.New("Docker wait failed")},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				exit := make(chan *drivers.ExitResult, 1)
				driver := &drivers.MockDriverPlugin{WaitTaskFn: func(context.Context, string) (<-chan *drivers.ExitResult, error) {
					return exit, nil
				}}
				driver.InspectTaskFn = func(string) (*drivers.TaskStatus, error) {
					if name == "stopped" {
						return &drivers.TaskStatus{State: drivers.TaskStateUnknown, ExitResult: result}, nil
					}
					return &drivers.TaskStatus{State: drivers.TaskStateRunning}, nil
				}
				tr := &TaskRunner{
					alloc:            &structs.Allocation{},
					killCtx:          t.Context(),
					shutdownCtx:      t.Context(),
					task:             &structs.Task{Driver: "docker"},
					handle:           &DriverHandle{driver: driver, taskID: "existing"},
					runnerHooks:      []interfaces.TaskHook{&blockedTemplate{t: t, exit: exit, result: result, live: name == "wait failure"}},
					clientConfig:     &config.Config{},
					envBuilder:       taskenv.NewEmptyBuilder(),
					logger:           testlog.HCLogger(t),
					localState:       trstate.NewLocalState(),
					hookStatsHandler: hookstats.NewNoOpHandler(),
				}
				if name == "wait failure" {
					tr.localState.Hooks[templateHookName] = &trstate.HookState{}
					must.NoError(t, tr.prestart())
				} else {
					must.ErrorIs(t, tr.prestart(), errWaitRecoveredTask)
					must.Nil(t, tr.localState.Hooks[templateHookName])
				}
				must.Eq(t, "existing", tr.getDriverHandle().ID())
			})
		})
	}
}
