// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

package nomad

import (
	"fmt"
	"time"

	"github.com/hashicorp/go-hclog"
	metrics "github.com/hashicorp/go-metrics"

	"github.com/hashicorp/nomad/nomad/structs"
)

// Plan endpoint is used for plan interactions
type Plan struct {
	srv    *Server
	ctx    *RPCContext
	logger hclog.Logger
}

func NewPlanEndpoint(srv *Server, ctx *RPCContext) *Plan {
	return &Plan{srv: srv, ctx: ctx, logger: srv.logger.Named("plan")}
}

// Submit is used to submit a plan to the leader
func (p *Plan) Submit(args *structs.PlanRequest, reply *structs.PlanResponse) error {

	aclObj, err := p.srv.AuthenticateServerOnly(p.ctx, args)
	p.srv.MeasureRPCRate("plan", structs.RateMetricWrite, args)
	if err != nil || !aclObj.AllowServerOp() {
		return structs.ErrPermissionDenied
	}

	if done, err := p.srv.forward("Plan.Submit", args, args, reply); done {
		return err
	}
	defer metrics.MeasureSince([]string{"nomad", "plan", "submit"}, time.Now())

	if args.Plan == nil {
		return fmt.Errorf("cannot submit nil plan")
	}

	plan := args.Plan
	if plan.Job == nil {
		if plan.JobInfo == nil {
			return fmt.Errorf("cannot submit plan without job info")
		}

		// we lookup the job immediately after the plan submission is requested,
		// in order to save time not having to look it up whenever needed and
		// more importantly, to avoid nil jobs in the plan in situations when
		// job gets dropped from the state store while plan is still in flight.
		job, err := p.planJob(plan)
		if err != nil {
			return err
		}
		plan.Job = job
	}

	// Pause the Nack timer for the eval as it is making progress as long as it
	// is in the plan queue. We resume immediately after we get a result to
	// handle the case that the receiving worker dies.
	id := plan.EvalID
	token := plan.EvalToken
	if err := p.srv.evalBroker.PauseNackTimeout(id, token); err != nil {
		return err
	}
	defer p.srv.evalBroker.ResumeNackTimeout(id, token)

	// Submit the plan to the queue
	future, err := p.srv.planQueue.Enqueue(plan)
	if err != nil {
		return err
	}

	// Wait for the results
	result, err := future.Wait()
	if err != nil {
		return err
	}

	// Package the result
	reply.Result = result
	reply.Index = result.AllocIndex
	return nil
}

// planJob returns the job that a lean plan was created for.
//
// Workers send only the namespace, ID and version of the job, and the job may
// be updated or deleted before the plan reaches the leader. Looking the job up
// by ID alone returns its latest version, which may differ from the version
// the scheduler used: allocations could then be stored under a job version
// they were not placed for, and if the newer version removed their task group,
// signing their identities panics. So when the plan carries a version, use
// that version of the job from the job history.
//
// Plans from older servers do not include the version. For those, fall back to
// the latest version, but reject the plan if that version no longer has a task
// group that the plan places allocations for.
func (p *Plan) planJob(plan *structs.Plan) (*structs.Job, error) {
	state := p.srv.State()
	ns, id := plan.JobInfo.Namespace, plan.JobInfo.ID

	if v := plan.JobInfo.Version; v != nil {
		job, err := state.JobByIDAndVersion(nil, ns, id, *v)
		if err != nil {
			return nil, err
		}
		if job == nil {
			return nil, fmt.Errorf("job %q version %d in namespace %q not found", id, *v, ns)
		}
		return job, nil
	}

	job, err := state.JobByID(nil, ns, id)
	if err != nil {
		return nil, err
	}
	if job == nil {
		return nil, fmt.Errorf("job %q in namespace %q not found", id, ns)
	}
	for _, allocs := range plan.NodeAllocation {
		for _, alloc := range allocs {
			if job.LookupTaskGroup(alloc.TaskGroup) == nil {
				return nil, fmt.Errorf("job %q in namespace %q no longer has task group %q", id, ns, alloc.TaskGroup)
			}
		}
	}
	return job, nil
}
