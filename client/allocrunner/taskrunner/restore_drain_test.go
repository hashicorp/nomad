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

type inspectingDrainDriver struct {
	*drivers.MockDriverPlugin
	live bool
}

func (d inspectingDrainDriver) RecoverTaskWithLiveness(h *drivers.TaskHandle) (bool, error) {
	return d.live && h.Config.ID == "original", nil
}

func TestTaskRunner_RestoreInterruptedDrain(t *testing.T) {
	base := &drivers.MockDriverPlugin{RecoverTaskFn: func(*drivers.TaskHandle) error { return nil }}
	live := inspectingDrainDriver{base, true}
	for _, tc := range []struct {
		name        string
		driver      drivers.DriverPlugin
		replacement bool
		evict       bool
		want        string
	}{
		{"running", live, false, false, structs.TaskStateRunning},
		{"exited", inspectingDrainDriver{base, false}, false, false, structs.TaskStatePending},
		{"without liveness", base, false, false, structs.TaskStatePending},
		{"replacement", live, true, false, structs.TaskStatePending},
		{"evicted drain", live, false, true, structs.TaskStateRunning},
		{"evicted restart", live, true, true, structs.TaskStatePending},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logger := testlog.HCLogger(t)
			db := state.NewMemDB(logger)
			start := time.Unix(1000, 0).UTC()
			ts := &structs.TaskState{
				State: structs.TaskStatePending, StartedAt: start, Restarts: 2, LastRestart: start.Add(-time.Second),
				Events: []*structs.TaskEvent{
					structs.NewTaskEvent(structs.TaskRestartSignal),
					structs.NewTaskEvent(structs.TaskWaitingShuttingDownDelay),
					structs.NewTaskEvent(structs.TaskSignaling),
				},
			}
			if tc.replacement {
				ts.LastRestart = start.Add(time.Second)
				appendTaskEvent(ts, structs.NewTaskEvent(structs.TaskRestarting), defaultMaxEvents)
			} else if !tc.evict {
				// Old clients may have a FinishedAt from an earlier run and a
				// TaskRestarting timestamp set by the CSI supervisor before drain.
				ts.FinishedAt = start.Add(-time.Hour)
				ts.LastRestart = start.Add(time.Second)
			}
			if tc.evict {
				for range defaultMaxEvents {
					appendTaskEvent(ts, structs.NewTaskEvent(structs.TaskSignaling), defaultMaxEvents)
				}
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

func TestTaskRunner_DrainDoesNotFollowReplacement(t *testing.T) {
	tr := &TaskRunner{
		state: &structs.TaskState{
			State: structs.TaskStatePending, StartedAt: time.Now(),
			Events: []*structs.TaskEvent{structs.NewTaskEvent(structs.TaskWaitingShuttingDownDelay)},
		},
		localState: &trstate.LocalState{
			DrainingTaskID: "original",
			TaskHandle:     &drivers.TaskHandle{Config: &drivers.TaskConfig{ID: "replacement"}},
		},
	}
	must.False(t, tr.interruptedDrain())
}
