// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

package taskrunner

import (
	"testing"
	"time"

	trstate "github.com/hashicorp/nomad/client/allocrunner/taskrunner/state"
	"github.com/hashicorp/nomad/client/config"
	"github.com/hashicorp/nomad/client/state"
	"github.com/hashicorp/nomad/client/taskenv"
	"github.com/hashicorp/nomad/helper/testlog"
	"github.com/hashicorp/nomad/nomad/structs"
	"github.com/hashicorp/nomad/plugins/drivers"
	"github.com/shoenig/test/must"
)

type drainDriver struct{ drivers.DriverPlugin }

func (drainDriver) RecoverTask(*drivers.TaskHandle) error { return nil }

type inspectingDrainDriver struct {
	drainDriver
	live bool
}

func (d inspectingDrainDriver) RecoverTaskWithLiveness(h *drivers.TaskHandle) (bool, error) {
	return d.live && h.Config.ID == "original", nil
}

func TestTaskRunner_RestoreInterruptedDrain(t *testing.T) {
	live := inspectingDrainDriver{live: true}
	for _, tc := range []struct {
		name   string
		driver drivers.DriverPlugin
		event  string
		want   string
	}{
		{"running", live, structs.TaskSignaling, structs.TaskStateRunning},
		{"exited", inspectingDrainDriver{}, structs.TaskSignaling, structs.TaskStatePending},
		{"without liveness", drainDriver{}, structs.TaskSignaling, structs.TaskStatePending},
		{"replacement", live, structs.TaskRestarting, structs.TaskStatePending},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logger := testlog.HCLogger(t)
			db := state.NewMemDB(logger)
			start := time.Unix(1000, 0).UTC()
			ts := &structs.TaskState{
				State: structs.TaskStatePending, StartedAt: start, Restarts: 2,
				Events: []*structs.TaskEvent{
					structs.NewTaskEvent(structs.TaskRestartSignal),
					structs.NewTaskEvent(structs.TaskWaitingShuttingDownDelay),
					structs.NewTaskEvent(tc.event),
				},
			}
			ls := &trstate.LocalState{TaskHandle: &drivers.TaskHandle{
				Config: &drivers.TaskConfig{ID: "original"}, State: drivers.TaskStateRunning,
			}}
			must.NoError(t, db.PutTaskState("alloc", "task", ts))
			must.NoError(t, db.PutTaskRunnerLocalState("alloc", "task", ls))
			tr := &TaskRunner{
				allocID: "alloc", taskName: "task", logger: logger, stateDB: db,
				logmonHookConfig: &logmonHookConfig{},
				task:             &structs.Task{Name: "task"}, alloc: &structs.Allocation{},
				driver: tc.driver, clientConfig: &config.Config{}, envBuilder: taskenv.NewEmptyBuilder(),
			}
			must.NoError(t, tr.Restore())
			got := tr.TaskState()
			must.Eq(t, tc.want, got.State)
			must.Eq(t, start, got.StartedAt)
			must.Eq(t, ts.Restarts, got.Restarts)
			must.Eq(t, ts.Events, got.Events)
			must.Eq(t, "original", tr.getDriverHandle().ID())
		})
	}
}
