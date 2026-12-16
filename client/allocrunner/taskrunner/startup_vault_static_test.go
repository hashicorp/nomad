// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

package taskrunner

import (
	"testing"

	"github.com/hashicorp/nomad/nomad/structs"
	"github.com/shoenig/test/must"
)

func TestStartupVaultStaticServices(t *testing.T) {
	for _, scope := range []string{"task", "group"} {
		t.Run(scope, func(t *testing.T) {
			alloc, task := startupVaultFixture()
			service := &structs.Service{
				Name: "database", Provider: structs.ServiceProviderNomad, PortLabel: "db",
				Checks: []*structs.ServiceCheck{{Type: "tcp", PortLabel: "db"}},
			}
			services := &task.Services
			if scope == "group" {
				services = &alloc.Job.TaskGroups[0].Services
			}
			*services = []*structs.Service{service}
			must.True(t, startupOnlyVaultEnv(task, alloc))
			service.Checks[0].Header = map[string][]string{"X-Test": {"${SETTING}"}}
			must.False(t, startupOnlyVaultEnv(task, alloc))
			service.Checks[0].Header = nil
			service.Tags = []string{"tier=${SETTING}"}
			must.False(t, startupOnlyVaultEnv(task, alloc))
			service.Tags = nil
			service.Meta = map[string]string{"${SETTING}": "value"}
			must.False(t, startupOnlyVaultEnv(task, alloc))
			service.Meta = nil
			service.Provider = structs.ServiceProviderConsul
			must.False(t, startupOnlyVaultEnv(task, alloc))
			service.Provider = structs.ServiceProviderNomad
			task.Templates[1].Once = false
			must.False(t, startupOnlyVaultEnv(task, alloc))
		})
	}
}
