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

func TestTaskRunner_DrainPersistence(t *testing.T) {
	for _, tc := range []struct {
		name                string
		revived, csi, evict bool
		replacement         bool
	}{
		{name: "revived", revived: true},
		{name: "CSI restart", csi: true},
		{name: "CSI restart after event eviction", csi: true, evict: true},
		{name: "crash before replacement TaskStarted", replacement: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			logger := testlog.HCLogger(t)
			db, err := state.NewBoltStateDB(logger, dir)
			must.NoError(t, err)
			defer func() { must.NoError(t, db.Close()) }()
			runner := func() *TaskRunner {
				return &TaskRunner{
					allocID: "alloc", taskName: "task", logger: logger, stateDB: db,
					task: &structs.Task{Name: "task", Driver: "docker"}, alloc: &structs.Allocation{},
					clientConfig: &config.Config{}, envBuilder: taskenv.NewEmptyBuilder(),
					driver: inspectingDrainDriver{live: true}, logmonHookConfig: &logmonHookConfig{},
					maxEvents: defaultMaxEvents, stateUpdater: NewMockTaskStateUpdater(),
				}
			}
			tr := runner()
			start := time.Unix(1000, 0).UTC()
			tr.state = &structs.TaskState{State: structs.TaskStateRunning, StartedAt: start}
			if tc.revived {
				tr.state.FinishedAt = start.Add(-time.Minute)
			}
			tr.localState = trstate.NewLocalState()
			tr.localState.TaskHandle = &drivers.TaskHandle{Config: &drivers.TaskConfig{ID: "original"}}
			must.NoError(t, tr.persistLocalState())
			if tc.csi {
				tr.EmitEvent(structs.NewTaskEvent(structs.TaskRestarting))
			}
			tr.UpdateState(structs.TaskStatePending, structs.NewTaskEvent(structs.TaskWaitingShuttingDownDelay))
			if tc.evict {
				for range defaultMaxEvents {
					tr.EmitEvent(structs.NewTaskEvent(structs.TaskSignaling))
				}
			}
			ls, _, err := db.GetTaskRunnerState("alloc", "task")
			must.NoError(t, err)
			must.Eq(t, new("original"), ls.Copy().DrainingTaskID)
			if tc.replacement {
				tr.persistStartedHandle(&drivers.TaskHandle{Config: &drivers.TaskConfig{ID: "replacement"}}, nil)
			}
			restored := runner()
			must.NoError(t, restored.Restore())
			got := restored.TaskState()
			if tc.replacement {
				must.Eq(t, "replacement", restored.getDriverHandle().ID())
				must.Eq(t, new(""), restored.localState.DrainingTaskID)
				must.False(t, restored.interruptedDrain())
				must.Eq(t, structs.TaskStatePending, got.State)
				return
			}
			must.Eq(t, structs.TaskStateRunning, got.State)
			must.Eq(t, start, got.StartedAt)
			must.Eq(t, tr.TaskState().Restarts, got.Restarts)
			_, persisted, err := db.GetTaskRunnerState("alloc", "task")
			must.NoError(t, err)
			must.Eq(t, structs.TaskStateRunning, persisted.State)
		})
	}
}
