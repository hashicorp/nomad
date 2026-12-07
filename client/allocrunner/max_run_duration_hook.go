// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

package allocrunner

import (
	"sync"
	"time"

	"github.com/hashicorp/go-hclog"
	metrics "github.com/hashicorp/go-metrics"
	"github.com/hashicorp/nomad/client/allocrunner/interfaces"
	"github.com/hashicorp/nomad/client/taskenv"
	"github.com/hashicorp/nomad/nomad/structs"
)

var (
	_ interfaces.RunnerPrerunHook  = (*maxRunDurationHook)(nil)
	_ interfaces.RunnerPostrunHook = (*maxRunDurationHook)(nil)
	_ interfaces.RunnerUpdateHook  = (*maxRunDurationHook)(nil)
	_ interfaces.ShutdownHook      = (*maxRunDurationHook)(nil)
)

type maxRunState int

const (
	maxRunUnarmed maxRunState = iota // Max run timer unset
	maxRunArmed                      // Max run timer ticking
	maxRunFired                      // Max run timer has fired [terminal]
	maxRunClosed                     // Alloc is terminal [terminal]
)

type maxRunDurationHook struct {
	mu sync.Mutex

	alloc *structs.Allocation

	state             maxRunState
	timerStop         func() bool
	deadline          time.Time
	maxRunDuration    time.Duration
	hasMaxRunDuration bool

	onTimeout func(time.Time)
	logger    hclog.Logger

	baseLabels []metrics.Label
}

func newMaxRunDurationHook(
	logger hclog.Logger,
	alloc *structs.Allocation,
	baseLabels []metrics.Label,
	onTimeout func(time.Time),
) interfaces.RunnerHook {
	return &maxRunDurationHook{
		alloc:      alloc,
		state:      maxRunUnarmed,
		onTimeout:  onTimeout,
		logger:     logger.Named("max_run_duration"),
		baseLabels: baseLabels,
	}
}

func (h *maxRunDurationHook) Name() string {
	return "max_run_duration"
}

func (h *maxRunDurationHook) Prerun(*taskenv.TaskEnv) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.resetTimer()
	return nil
}

func (h *maxRunDurationHook) Update(req *interfaces.RunnerUpdateRequest) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.alloc = req.Alloc
	h.resetTimer()
	return nil
}

func (h *maxRunDurationHook) Postrun() error {
	h.Shutdown()
	return nil
}

func (h *maxRunDurationHook) Shutdown() {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.stop()
	h.state = maxRunClosed
}

func (h *maxRunDurationHook) stop() {
	switch h.state {
	case maxRunUnarmed:
		// Nothing armed, so nothing to stop
	case maxRunArmed:
		// Update state based on whether timer fired or was still pending
		if pending := h.timerStop(); pending {
			h.state = maxRunUnarmed
		} else {
			h.state = maxRunFired
		}

		// Allow timer to be gc'd
		h.timerStop = nil
	case maxRunFired:
		// Already fired, so nothing to stop
	case maxRunClosed:
		// Already shutdown, so nothing to stop
	}
}

func (h *maxRunDurationHook) resetTimer() {
	deadline, maxRunDuration, ok := h.currentDeadline()
	if !ok {
		h.stop()
		h.deadline = time.Time{}
		h.maxRunDuration = 0
		h.hasMaxRunDuration = false
		return
	}

	// if the duration hasn't changed the timer is already correctly armed —
	// skip it. The deadline is deterministically CreateTime + duration, so it
	// cannot change as long as the configured duration hasn't changed.
	if h.hasMaxRunDuration && h.maxRunDuration == maxRunDuration {
		return
	}

	// Stop existing timer and don't re-arm if it has already fired.
	h.stop()

	if h.state != maxRunUnarmed {
		return
	}

	prevMaxRunDuration := h.maxRunDuration
	prevDeadline := h.deadline
	hadMaxRunDuration := h.hasMaxRunDuration

	h.maxRunDuration = maxRunDuration
	h.hasMaxRunDuration = true
	h.deadline = deadline
	h.emitMetrics(maxRunDuration, deadline)

	remaining := time.Until(deadline)

	if hadMaxRunDuration {
		h.logger.Debug("updated max_run_duration",
			"task_group", h.alloc.TaskGroup,
			"old_configured", prevMaxRunDuration,
			"new_configured", maxRunDuration,
			"old_deadline", prevDeadline,
			"new_deadline", deadline,
			"remaining", remaining,
		)
	}

	if remaining <= 0 {
		h.logger.Debug("allocation exceeded max_run_duration, enforcing immediately",
			"task_group", h.alloc.TaskGroup,
			"configured", maxRunDuration,
			"remaining", remaining,
			"deadline", deadline,
		)
		h.state = maxRunFired
		go h.onTimeout(deadline)
		return
	}

	h.logger.Trace("armed max_run_duration timer",
		"task_group", h.alloc.TaskGroup,
		"configured", maxRunDuration,
		"remaining", remaining,
		"deadline", deadline,
	)

	timer := time.AfterFunc(remaining, func() {
		h.mu.Lock()
		if h.state == maxRunClosed {
			// Already terminal, exit
			h.mu.Unlock()
			return
		}
		h.state = maxRunFired
		h.timerStop = nil
		h.mu.Unlock()

		h.onTimeout(deadline)
	})
	h.timerStop = timer.Stop
	h.state = maxRunArmed
}

func (h *maxRunDurationHook) emitMetrics(maxRunDuration time.Duration, deadline time.Time) {
	labels := h.baseLabels
	labels = append(labels, metrics.Label{Name: "task_group", Value: h.alloc.TaskGroup})

	metrics.SetGaugeWithLabels(
		[]string{"client", "allocs", "max_run_duration", "configured_seconds"},
		float32(maxRunDuration.Seconds()),
		labels,
	)
	metrics.SetGaugeWithLabels(
		[]string{"client", "allocs", "max_run_duration", "remaining_seconds"},
		float32(time.Until(deadline).Seconds()),
		labels,
	)
}

func (h *maxRunDurationHook) currentDeadline() (time.Time, time.Duration, bool) {
	if h.alloc.TerminalStatus() {
		return time.Time{}, 0, false
	}

	if h.alloc.DesiredStatus != "" && h.alloc.DesiredStatus != structs.AllocDesiredStatusRun {
		return time.Time{}, 0, false
	}

	maxRunDuration, ok := h.alloc.MaxRunDuration()
	if !ok {
		return time.Time{}, 0, false
	}

	// The deadline is always anchored to the allocation's CreateTime. This is
	// stable across client restarts, task retries, and any other events that
	// would change individual task-level timestamps such as StartedAt.
	if h.alloc.CreateTime == 0 {
		return time.Time{}, 0, false
	}

	return time.Unix(0, h.alloc.CreateTime).Add(maxRunDuration), maxRunDuration, true
}
