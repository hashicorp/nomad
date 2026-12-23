// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

package nomad

import (
	"fmt"
	"testing"
	"time"

	msgpackrpc "github.com/hashicorp/net-rpc-msgpackrpc/v2"
	"github.com/hashicorp/nomad/ci"
	"github.com/hashicorp/nomad/nomad/mock"
	"github.com/hashicorp/nomad/nomad/structs"
	"github.com/hashicorp/nomad/testutil"
	"github.com/shoenig/test/must"
)

// TestPlanEndpoint_Submit_UpdatedJobRemovesTaskGroup covers #28888. A job is
// updated to remove a task group while a plan that places allocations of that
// group, created for the previous job version, is on its way to the leader.
// The leader must not panic, and must not store the allocations under the new
// job version.
func TestPlanEndpoint_Submit_UpdatedJobRemovesTaskGroup(t *testing.T) {
	ci.Parallel(t)

	for _, sendVersion := range []bool{true, false} {
		t.Run(fmt.Sprintf("sendVersion=%v", sendVersion), func(t *testing.T) {
			ci.Parallel(t)

			s1, cleanup := TestServer(t, func(c *Config) {
				c.NumSchedulers = 0
			})
			defer cleanup()
			codec := rpcClient(t, s1)
			testutil.WaitForKeyring(t, s1.RPC, s1.Region())
			store := s1.fsm.State()

			node := mock.Node()
			must.NoError(t, store.UpsertNode(structs.MsgTypeTestSetup, 100, node))

			// Version 0 has the task groups "web" and "removed".
			job := mock.Job()
			job.Version = 0
			removed := job.TaskGroups[0].Copy()
			removed.Name = "removed"
			job.TaskGroups = append(job.TaskGroups, removed)
			must.NoError(t, store.UpsertJob(structs.MsgTypeTestSetup, 1000, nil, job))

			eval, token := planTestEval(t, s1, job.ID)

			// Version 1 drops the "removed" group before the plan is submitted.
			jobV1 := job.Copy()
			jobV1.Version = 1
			jobV1.TaskGroups = jobV1.TaskGroups[:1]
			must.NoError(t, store.UpsertJob(structs.MsgTypeTestSetup, 1002, nil, jobV1))

			alloc := mock.Alloc()
			alloc.JobID = job.ID
			alloc.Job = nil
			alloc.NodeID = node.ID
			alloc.TaskGroup = "removed"

			plan := mock.Plan()
			plan.EvalID = eval.ID
			plan.EvalToken = token
			plan.SnapshotIndex = 1000
			plan.JobInfo = &structs.PlanJobTuple{Namespace: job.Namespace, ID: job.ID}
			if sendVersion {
				version := uint64(0)
				plan.JobInfo.Version = &version
			}
			plan.NodeAllocation = map[string][]*structs.Allocation{node.ID: {alloc}}

			req := &structs.PlanRequest{Plan: plan, WriteRequest: structs.WriteRequest{Region: "global"}}
			var resp structs.PlanResponse
			err := msgpackrpc.CallWithCodec(codec, "Plan.Submit", req, &resp)

			out, lookupErr := store.AllocByID(nil, alloc.ID)
			must.NoError(t, lookupErr)

			if sendVersion {
				// The plan carries the version it was created for, so it is
				// applied against version 0, as it would have been before lean
				// plans were introduced.
				must.NoError(t, err)
				must.NotNil(t, out)
				must.Eq(t, uint64(0), out.Job.Version)
				must.NotNil(t, out.Job.LookupTaskGroup("removed"))
			} else {
				// Plans from older servers do not carry the version. The
				// leader rejects the outdated plan instead of panicking.
				must.ErrorContains(t, err, `no longer has task group "removed"`)
				must.Nil(t, out)
			}
		})
	}
}

// TestPlanEndpoint_Submit_UpdatedJobKeepsTaskGroup verifies that a plan created
// for version N is stored under version N even if the job has since been
// updated to version N+1 that still has the task group.
func TestPlanEndpoint_Submit_UpdatedJobKeepsTaskGroup(t *testing.T) {
	ci.Parallel(t)

	s1, cleanup := TestServer(t, func(c *Config) {
		c.NumSchedulers = 0
	})
	defer cleanup()
	codec := rpcClient(t, s1)
	testutil.WaitForKeyring(t, s1.RPC, s1.Region())
	store := s1.fsm.State()

	node := mock.Node()
	must.NoError(t, store.UpsertNode(structs.MsgTypeTestSetup, 100, node))

	job := mock.Job()
	job.Version = 0
	must.NoError(t, store.UpsertJob(structs.MsgTypeTestSetup, 1000, nil, job))

	eval, token := planTestEval(t, s1, job.ID)

	jobV1 := job.Copy()
	jobV1.Version = 1
	must.NoError(t, store.UpsertJob(structs.MsgTypeTestSetup, 1002, nil, jobV1))

	alloc := mock.Alloc()
	alloc.JobID = job.ID
	alloc.Job = nil
	alloc.NodeID = node.ID

	version := uint64(0)
	plan := mock.Plan()
	plan.EvalID = eval.ID
	plan.EvalToken = token
	plan.SnapshotIndex = 1000
	plan.JobInfo = &structs.PlanJobTuple{Namespace: job.Namespace, ID: job.ID, Version: &version}
	plan.NodeAllocation = map[string][]*structs.Allocation{node.ID: {alloc}}

	req := &structs.PlanRequest{Plan: plan, WriteRequest: structs.WriteRequest{Region: "global"}}
	var resp structs.PlanResponse
	must.NoError(t, msgpackrpc.CallWithCodec(codec, "Plan.Submit", req, &resp))

	out, err := store.AllocByID(nil, alloc.ID)
	must.NoError(t, err)
	must.NotNil(t, out)
	must.Eq(t, uint64(0), out.Job.Version)
}

// TestPlanEndpoint_Submit_MissingJobVersion verifies that a plan whose job
// version is no longer in the job history is rejected.
func TestPlanEndpoint_Submit_MissingJobVersion(t *testing.T) {
	ci.Parallel(t)

	s1, cleanup := TestServer(t, func(c *Config) {
		c.NumSchedulers = 0
	})
	defer cleanup()
	codec := rpcClient(t, s1)
	testutil.WaitForKeyring(t, s1.RPC, s1.Region())
	store := s1.fsm.State()

	job := mock.Job()
	job.Version = 3
	must.NoError(t, store.UpsertJob(structs.MsgTypeTestSetup, 1000, nil, job))

	eval, token := planTestEval(t, s1, job.ID)

	version := uint64(1)
	plan := mock.Plan()
	plan.EvalID = eval.ID
	plan.EvalToken = token
	plan.JobInfo = &structs.PlanJobTuple{Namespace: job.Namespace, ID: job.ID, Version: &version}

	req := &structs.PlanRequest{Plan: plan, WriteRequest: structs.WriteRequest{Region: "global"}}
	var resp structs.PlanResponse
	err := msgpackrpc.CallWithCodec(codec, "Plan.Submit", req, &resp)
	must.EqError(t, err, fmt.Sprintf("job %q version 1 in namespace %q not found", job.ID, job.Namespace))
}

// planTestEval registers an eval for the job and dequeues it, returning the
// eval and its token so that a plan can be submitted for it.
func planTestEval(t *testing.T, s1 *Server, jobID string) (*structs.Evaluation, string) {
	t.Helper()
	eval := mock.Eval()
	eval.JobID = jobID
	must.NoError(t, s1.fsm.State().UpsertEvals(structs.MsgTypeTestSetup, 1001, []*structs.Evaluation{eval}))
	s1.evalBroker.Enqueue(eval)
	_, token, err := s1.evalBroker.Dequeue([]string{eval.Type}, time.Second)
	must.NoError(t, err)
	return eval, token
}
