// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

package client

import (
	"time"

	"github.com/hashicorp/nomad/nomad/structs"
)

// minQueryIndex returns the request's minimum query index, if it exposes one.
func minQueryIndex(args any) uint64 {
	if q, ok := args.(interface{ GetMinQueryIndex() uint64 }); ok {
		return q.GetMinQueryIndex()
	}
	return 0
}

// restoreMinQueryIndex restores a minimum query index saved by minQueryIndex.
func restoreMinQueryIndex(args any, index uint64) {
	if q, ok := args.(interface{ SetMinQueryIndex(uint64) }); ok {
		q.SetMinQueryIndex(index)
	}
}

// makeNonBlocking turns a blocking query into a non-blocking one. Clearing
// only the block time is not enough: with a non-zero minimum query index,
// TimeToBlock falls back to the default block time, so the index must be
// cleared as well.
func makeNonBlocking(args any, info structs.RPCInfo) {
	info.SetTimeToBlock(0)
	restoreMinQueryIndex(args, 0)
}

// adjustBlockTimeForRetry sets the block time for a retry so that it finishes
// by the original deadline, which already includes the RPC hold timeout. If
// no block time remains, the retry is made non-blocking instead of resetting
// to the default block time.
func adjustBlockTimeForRetry(args any, info structs.RPCInfo, deadline time.Time, holdTimeout time.Duration) {
	remaining := time.Until(deadline) - holdTimeout
	if remaining <= 0 {
		makeNonBlocking(args, info)
		return
	}
	info.SetTimeToBlock(remaining)
}
