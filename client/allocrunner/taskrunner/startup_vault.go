// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

package taskrunner

import (
	"encoding/json"
	"maps"
	"strings"
	"time"

	trstate "github.com/hashicorp/nomad/client/allocrunner/taskrunner/state"
	"github.com/hashicorp/nomad/client/taskenv"
	"github.com/hashicorp/nomad/helper/args"
	"github.com/hashicorp/nomad/nomad/structs"
	"github.com/hashicorp/nomad/plugins/drivers"
)

const startupVaultStateVersion = 2
const startupVaultPolicyVersion = 1

// startupVaultPrestart keeps a compatible placement's no-file policy across
// process replacement. Only currently eligible starts can prove launch ENV.
func startupVaultPrestart(task *structs.Task, alloc *structs.Allocation, saved *trstate.StartupVaultPolicy) (*trstate.StartupVaultPolicy, bool) {
	eligible := startupOnlyVaultEnv(task, alloc)
	if saved != nil {
		if saved.Version != startupVaultPolicyVersion || saved.Vault == nil || !startupVaultConfig(task) || !saved.Vault.Equal(task.Vault) {
			return nil, false
		}
		return saved, eligible
	}
	if !eligible {
		return nil, false
	}
	return &trstate.StartupVaultPolicy{Version: startupVaultPolicyVersion, Vault: task.Vault.Copy()}, true
}

// startupVaultLaunchState records the no-file prestart even when the
// driver cannot verify the launch environment.
func startupVaultLaunchState(h *drivers.TaskHandle, id string, keys []string, rendered map[string]string, verifyENV bool) *trstate.StartupVaultState {
	if keys == nil || h == nil || h.Config == nil || h.Config.ID == "" {
		return nil
	}
	saved := &trstate.StartupVaultState{Version: startupVaultStateVersion, TaskID: h.Config.ID}
	if !verifyENV || !h.LaunchEnvConfirmed || h.Config.ID != id {
		return saved
	}
	for _, key := range keys {
		if value, ok := h.Config.Env[key]; !ok || value != rendered[key] {
			return saved
		}
	}
	saved.EnvVerified = true
	saved.EnvKeys = keys
	return saved
}

// restoredStartupVault separates the no-file decision from ENV verification.
// A verified render that supplied no keys returns a non-nil empty map.
func restoredStartupVault(h *drivers.TaskHandle, saved *trstate.StartupVaultState) (env map[string]string, noTokenFiles bool) {
	if saved == nil || saved.Version != startupVaultStateVersion || saved.TaskID == "" ||
		h == nil || h.Config == nil || h.Config.ID != saved.TaskID {
		return nil, false
	}
	if !saved.EnvVerified || !h.LaunchEnvConfirmed {
		return nil, true
	}
	values := make(map[string]string, len(saved.EnvKeys))
	for _, key := range saved.EnvKeys {
		value, ok := h.Config.Env[key]
		if _, duplicate := values[key]; !ok || key == "" || duplicate {
			return nil, true
		}
		values[key] = value
	}
	return values, true
}

func (tr *TaskRunner) taskHookEnv() *taskenv.TaskEnv {
	env := tr.envBuilder.Build()
	if h := tr.getDriverHandle(); h != nil {
		maps.Copy(env.EnvMap, h.startupVaultEnv)
	}
	return env
}

// InspectTask does not take a caller context. Keep exit and shutdown handling
// independent of driver inspection.
func inspectStartupHandle(h *DriverHandle) <-chan bool {
	ready := make(chan bool, 1)
	go func() {
		s, err := h.driver.InspectTask(h.ID())
		ready <- err == nil && s != nil && s.ID == h.ID() && s.State == drivers.TaskStateRunning
	}()
	return ready
}

func (tr *TaskRunner) waitTaskResult(h *DriverHandle, exited <-chan *drivers.ExitResult) (*drivers.ExitResult, bool) {
	var recheck <-chan time.Time
	var inspected <-chan bool
	pending := func() bool { return tr.getDriverHandle() == h && tr.TaskState().State == structs.TaskStatePending }
	if h.startupVaultEnv != nil && pending() {
		// The agent can stop after persisting the handle but before persisting
		// Running. A single failed inspection must not leave a live task pending.
		inspected = inspectStartupHandle(h)
	}
	for {
		select {
		case <-tr.killCtx.Done():
			return tr.handleKill(exited), false
		case <-tr.shutdownCtx.Done():
			return nil, true
		case result := <-exited:
			return result, false
		case running := <-inspected:
			inspected = nil
			if pending() {
				if running {
					tr.UpdateState(structs.TaskStateRunning, nil)
				} else {
					recheck = time.After(2 * time.Second)
				}
			}
		case <-recheck:
			recheck = nil
			if pending() {
				inspected = inspectStartupHandle(h)
			}
		}
	}
}

// Check the whole registration, including nested checks and map keys,
// rather than duplicating taskenv.InterpolateService's list of fields.
func staticNomadServices(services []*structs.Service) bool {
	for _, service := range services {
		if service == nil || service.Provider != structs.ServiceProviderNomad || service.Connect != nil {
			return false
		}
		data, err := json.Marshal(service)
		if err != nil || args.ContainsEnv(string(data)) {
			return false
		}
	}
	return true
}

// Static registrations do not consume the one-shot task environment.
func startupOnlyVaultEnv(t *structs.Task, a *structs.Allocation) bool {
	if !startupVaultConfig(t) || a == nil || a.Job == nil || (t.Driver != "docker" && t.Driver != "raw_exec") {
		return false
	}
	g := a.Job.LookupTaskGroup(a.TaskGroup)
	if g == nil || len(t.Secrets) != 0 || len(t.Artifacts) != 0 ||
		!staticNomadServices(g.Services) || !staticNomadServices(t.Services) {
		return false
	}
	hasEnv := false
	for _, tmpl := range t.Templates {
		if tmpl == nil || !tmpl.Once || tmpl.ChangeMode != structs.TemplateChangeModeNoop || tmpl.SourcePath != "" {
			return false
		}
		if tmpl.Envvars {
			hasEnv = true
		} else {
			left := tmpl.LeftDelim
			if left == "" {
				left = "{{"
			}
			if strings.Contains(tmpl.EmbeddedTmpl, left) {
				return false
			}
		}
	}
	return hasEnv
}

func startupVaultConfig(task *structs.Task) bool {
	if task == nil || task.Vault == nil {
		return false
	}
	v := task.Vault
	return v.AllowTokenExpiration && !v.Env && v.DisableFile && v.ChangeMode == structs.VaultChangeModeNoop
}
