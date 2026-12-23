// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

package structs

import (
	"bytes"
	"testing"

	"github.com/hashicorp/go-msgpack/v2/codec"
	"github.com/hashicorp/nomad/ci"
	"github.com/shoenig/test/must"
)

// TestPlanJobTuple_Msgpack_Version checks that the job version of a lean plan
// survives msgpack encoding, as used by the Plan.Submit RPC, and that version 0
// stays distinct from a missing version sent by older servers.
func TestPlanJobTuple_Msgpack_Version(t *testing.T) {
	ci.Parallel(t)

	roundTrip := func(t *testing.T, tuple *PlanJobTuple) *PlanJobTuple {
		t.Helper()
		var buf bytes.Buffer
		req := &PlanRequest{Plan: &Plan{JobInfo: tuple}}
		must.NoError(t, codec.NewEncoder(&buf, MsgpackHandle).Encode(req))
		var out PlanRequest
		must.NoError(t, codec.NewDecoder(&buf, MsgpackHandle).Decode(&out))
		must.NotNil(t, out.Plan)
		must.NotNil(t, out.Plan.JobInfo)
		return out.Plan.JobInfo
	}

	t.Run("missing version stays nil", func(t *testing.T) {
		got := roundTrip(t, &PlanJobTuple{Namespace: "default", ID: "job"})
		must.Nil(t, got.Version)
	})

	t.Run("version 0 stays 0", func(t *testing.T) {
		version := uint64(0)
		got := roundTrip(t, &PlanJobTuple{Namespace: "default", ID: "job", Version: &version})
		must.NotNil(t, got.Version)
		must.Eq(t, uint64(0), *got.Version)
	})

	t.Run("non-zero version", func(t *testing.T) {
		version := uint64(7)
		got := roundTrip(t, &PlanJobTuple{Namespace: "default", ID: "job", Version: &version})
		must.NotNil(t, got.Version)
		must.Eq(t, uint64(7), *got.Version)
	})

	// A tuple encoded by an older server, which only knows Namespace and ID.
	t.Run("older encoding decodes with nil version", func(t *testing.T) {
		type oldPlanJobTuple struct {
			Namespace string
			ID        string
		}
		var buf bytes.Buffer
		must.NoError(t, codec.NewEncoder(&buf, MsgpackHandle).Encode(&oldPlanJobTuple{Namespace: "default", ID: "job"}))
		var got PlanJobTuple
		must.NoError(t, codec.NewDecoder(bytes.NewReader(buf.Bytes()), MsgpackHandle).Decode(&got))
		must.Eq(t, "job", got.ID)
		must.Nil(t, got.Version)

		// And a new tuple with a version decodes into the old shape.
		version := uint64(0)
		buf.Reset()
		must.NoError(t, codec.NewEncoder(&buf, MsgpackHandle).Encode(&PlanJobTuple{Namespace: "default", ID: "job", Version: &version}))
		var old oldPlanJobTuple
		must.NoError(t, codec.NewDecoder(bytes.NewReader(buf.Bytes()), MsgpackHandle).Decode(&old))
		must.Eq(t, "job", old.ID)
	})
}
