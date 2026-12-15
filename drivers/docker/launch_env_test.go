// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

package docker

import (
	"testing"

	"github.com/hashicorp/nomad/ci"
	containerapi "github.com/moby/moby/api/types/container"
	"github.com/shoenig/test/must"
)

func TestDockerDriver_LaunchEnvMatches(t *testing.T) {
	ci.Parallel(t)

	const id = "launched-container"
	for _, tc := range []struct {
		name      string
		startedID string
		config    *containerapi.Config
		want      bool
	}{
		{name: "new launch with image defaults", startedID: id, config: &containerapi.Config{Env: []string{"APP_TIER=blue", "PATH=/bin"}}, want: true},
		{name: "previously running", config: &containerapi.Config{Env: []string{"APP_TIER=blue"}}},
		{name: "different container", startedID: "another-container", config: &containerapi.Config{Env: []string{"APP_TIER=blue"}}},
		{name: "missing inspect config", startedID: id},
		{name: "missing requested assignment", startedID: id, config: &containerapi.Config{Env: []string{"PATH=/bin"}}},
		{name: "different inspected value", startedID: id, config: &containerapi.Config{Env: []string{"APP_TIER=old"}}},
		{name: "duplicate assignment", startedID: id, config: &containerapi.Config{Env: []string{"APP_TIER=blue", "APP_TIER=blue"}}},
		{name: "unassigned", startedID: id, config: &containerapi.Config{Env: []string{"APP_TIER"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inspected := containerapi.InspectResponse{ID: id, Config: tc.config}
			must.Eq(t, tc.want, launchEnvMatches(tc.startedID, inspected, map[string]string{"APP_TIER": "blue"}))
		})
	}
}
