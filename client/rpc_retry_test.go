// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

package client

import (
	"testing"
	"time"

	"github.com/hashicorp/nomad/nomad/structs"
	"github.com/shoenig/test/must"
)

func TestAdjustBlockTimeForRetry_DoesNotExtendDeadline(t *testing.T) {
	args := &structs.NodeSpecificRequest{}
	args.MinQueryIndex = 10
	args.MaxQueryTime = 5 * time.Second

	// The deadline is the original start plus hold timeout plus block time.
	// Halfway through the block time, a retry must be given only the
	// remaining block time, not the time until the deadline (which would
	// re-add the hold timeout on every retry).
	deadline := time.Now().Add(time.Second + 2500*time.Millisecond)
	adjustBlockTimeForRetry(args, args, deadline, time.Second)

	must.Less(t, args.MaxQueryTime, 2600*time.Millisecond)
	must.Greater(t, args.MaxQueryTime, 2*time.Second)
	must.Eq(t, uint64(10), args.MinQueryIndex)
}

func TestAdjustBlockTimeForRetry_ExpiredIsNonBlocking(t *testing.T) {
	args := &structs.NodeSpecificRequest{}
	args.MinQueryIndex = 10
	args.MaxQueryTime = 5 * time.Second

	// Once the deadline (including hold timeout) has passed, the retry must
	// be non-blocking rather than resetting to the default block time.
	adjustBlockTimeForRetry(args, args, time.Now().Add(-time.Second), time.Second)

	must.Eq(t, time.Duration(0), args.MaxQueryTime)
	must.Eq(t, uint64(0), args.MinQueryIndex)
	must.Eq(t, time.Duration(0), args.TimeToBlock())
}

func TestMakeNonBlocking(t *testing.T) {
	args := &structs.NodeSpecificRequest{}
	args.MinQueryIndex = 10
	args.MaxQueryTime = 5 * time.Second

	makeNonBlocking(args, args)

	must.Eq(t, time.Duration(0), args.TimeToBlock())
	must.Eq(t, uint64(0), minQueryIndex(args))

	restoreMinQueryIndex(args, 10)
	must.Eq(t, uint64(10), minQueryIndex(args))
}
