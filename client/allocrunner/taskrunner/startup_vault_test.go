// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

package taskrunner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hashicorp/nomad/ci"
	"github.com/hashicorp/nomad/client/allocdir"
	"github.com/hashicorp/nomad/client/allocrunner/hookstats"
	"github.com/hashicorp/nomad/client/allocrunner/interfaces"
	trstate "github.com/hashicorp/nomad/client/allocrunner/taskrunner/state"
	trtesting "github.com/hashicorp/nomad/client/allocrunner/taskrunner/testing"
	"github.com/hashicorp/nomad/client/config"
	"github.com/hashicorp/nomad/client/state"
	"github.com/hashicorp/nomad/client/taskenv"
	"github.com/hashicorp/nomad/client/vaultclient"
	"github.com/hashicorp/nomad/client/widmgr"
	"github.com/hashicorp/nomad/helper/testlog"
	"github.com/hashicorp/nomad/nomad/mock"
	"github.com/hashicorp/nomad/nomad/structs"
	sconfig "github.com/hashicorp/nomad/nomad/structs/config"
	"github.com/hashicorp/nomad/plugins/drivers"
	"github.com/shoenig/test/must"
	testmock "github.com/stretchr/testify/mock"
)

func startupVaultFixture() (*structs.Allocation, *structs.Task) {
	a := mock.MinAlloc()
	task := a.Job.TaskGroups[0].Tasks[0]
	task.Driver = "docker"
	task.Vault = &structs.Vault{Cluster: structs.VaultDefaultCluster, DisableFile: true, AllowTokenExpiration: true, ChangeMode: structs.VaultChangeModeNoop}
	task.Templates = []*structs.Template{
		{Once: true, ChangeMode: structs.TemplateChangeModeNoop, DestPath: "local/settings.conf", EmbeddedTmpl: "enabled=true"},
		{Once: true, ChangeMode: structs.TemplateChangeModeNoop, Envvars: true, DestPath: "secrets/settings.env", EmbeddedTmpl: "SETTING=rendered\n"},
	}
	return a, task
}

func TestStartupVaultBounds(t *testing.T) {
	ci.Parallel(t)

	a, task := startupVaultFixture()
	must.True(t, startupOnlyVaultEnv(task, a))
	task.Driver = "raw_exec"
	must.True(t, startupOnlyVaultEnv(task, a))
	must.False(t, startupOnlyVaultEnv(nil, a))
	must.False(t, startupOnlyVaultEnv(task, nil))
	for name, edit := range map[string]func(*structs.Task, *structs.TaskGroup){
		"no vault":     func(t *structs.Task, _ *structs.TaskGroup) { t.Vault = nil },
		"renew":        func(t *structs.Task, _ *structs.TaskGroup) { t.Vault.AllowTokenExpiration = false },
		"expose env":   func(t *structs.Task, _ *structs.TaskGroup) { t.Vault.Env = true },
		"expose file":  func(t *structs.Task, _ *structs.TaskGroup) { t.Vault.DisableFile = false },
		"rotate token": func(t *structs.Task, _ *structs.TaskGroup) { t.Vault.ChangeMode = structs.VaultChangeModeRestart },
		"watched file": func(t *structs.Task, _ *structs.TaskGroup) {
			t.Templates[0].Once = false
			t.Templates[0].ChangeMode = structs.TemplateChangeModeSignal
		},
		"watched noop":   func(t *structs.Task, _ *structs.TaskGroup) { t.Templates[1].Once = false },
		"file templated": func(t *structs.Task, _ *structs.TaskGroup) { t.Templates[0].EmbeddedTmpl = `{{secret "x"}}` },
		"other delimiter": func(t *structs.Task, _ *structs.TaskGroup) {
			t.Templates[0].LeftDelim = "[["
			t.Templates[0].EmbeddedTmpl = `[[ key "x" ]]`
		},
		"source on disk":   func(t *structs.Task, _ *structs.TaskGroup) { t.Templates[1].SourcePath = "local/source" },
		"files only":       func(t *structs.Task, _ *structs.TaskGroup) { t.Templates = t.Templates[:1] },
		"missing template": func(t *structs.Task, _ *structs.TaskGroup) { t.Templates[0] = nil },
		"task service":     func(t *structs.Task, _ *structs.TaskGroup) { t.Services = []*structs.Service{{}} },
		"group service":    func(_ *structs.Task, g *structs.TaskGroup) { g.Services = []*structs.Service{{}} },
		"artifact":         func(t *structs.Task, _ *structs.TaskGroup) { t.Artifacts = []*structs.TaskArtifact{{}} },
		"secret provider":  func(t *structs.Task, _ *structs.TaskGroup) { t.Secrets = []*structs.Secret{{}} },
		"other driver":     func(t *structs.Task, _ *structs.TaskGroup) { t.Driver = "java" },
	} {
		t.Run(name, func(t *testing.T) {
			a, task := startupVaultFixture()
			edit(task, a.Job.TaskGroups[0])
			must.False(t, startupOnlyVaultEnv(task, a))
		})
	}
}

func TestStartupVaultPrestart(t *testing.T) {
	ci.Parallel(t)

	for _, tc := range []struct {
		name      string
		recovered bool
		eligible  bool
		proven    bool
		stale     bool
	}{
		{name: "reattach without login or rendering", recovered: true, eligible: true, proven: true},
		{name: "legacy reattach retains restore hooks", recovered: true, eligible: true},
		{name: "mismatched reattach retains restore hooks", recovered: true, eligible: true, stale: true},
		{name: "ineligible legacy reattach retains restore hooks", recovered: true},
		{name: "each process start logs in and renders", eligible: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()

			alloc, task := startupVaultFixture()
			task.RestartPolicy = &structs.RestartPolicy{RenderTemplates: false}
			task.Identities = []*structs.WorkloadIdentity{{Name: task.Vault.IdentityName()}}
			if !tc.eligible {
				task.Vault.DisableFile = false
			}
			cfg := config.DefaultConfig()
			cfg.TemplateConfig.DisableSandbox = true
			cfg.VaultConfigs = map[string]*sconfig.VaultConfig{
				structs.VaultDefaultCluster: {Name: structs.VaultDefaultCluster, Enabled: new(true)},
			}
			dir := &allocdir.TaskDir{Dir: t.TempDir(), PrivateDir: t.TempDir()}
			dir.SecretsDir = filepath.Join(dir.Dir, "secrets")
			must.NoError(t, os.Mkdir(dir.SecretsDir, 0700))
			old := filepath.Join(dir.PrivateDir, vaultTokenFile)
			const oldValue = "previous-login"
			must.NoError(t, os.WriteFile(old, []byte(oldValue), 0600))

			logger := testlog.HCLogger(t)
			tr := &TaskRunner{
				alloc: alloc, allocID: alloc.ID, task: task, taskName: task.Name,
				taskDir: dir, logger: logger, clientConfig: cfg, killCtx: t.Context(), shutdownCtx: ctx,
				state: &structs.TaskState{State: structs.TaskStatePending}, stateDB: state.NewMemDB(logger),
				localState: trstate.NewLocalState(), hookStatsHandler: hookstats.NewNoOpHandler(),
				envBuilder: taskenv.NewEmptyBuilder().SetClientTaskRoot(dir.Dir),
			}

			if tc.recovered {
				const id = "recovered-task"
				handle := &drivers.TaskHandle{Config: &drivers.TaskConfig{ID: id}, LaunchEnvConfirmed: true}
				tr.driver = &drivers.MockDriverPlugin{
					RecoverTaskFn: func(got *drivers.TaskHandle) error {
						must.Eq(t, id, got.Config.ID)
						return nil
					},
					DestroyTaskFn: func(got string, force bool) error {
						must.Eq(t, id, got)
						must.True(t, force)
						return nil
					},
				}
				tr.localState.TaskHandle = handle
				if tc.proven {
					tr.localState.StartupVault = &trstate.StartupVaultState{Version: startupVaultStateVersion, TaskID: id, EnvVerified: true}
				} else if tc.stale {
					tr.localState.StartupVault = &trstate.StartupVaultState{Version: startupVaultStateVersion, TaskID: "old-task"}
				}
				must.NoError(t, tr.stateDB.PutTaskRunnerLocalState(alloc.ID, task.Name, tr.localState))
				must.NoError(t, tr.Restore())
				must.Eq(t, id, tr.getDriverHandle().ID())
			}

			widm := widmgr.NewMockIdentityManager()
			widm.SetIdentity(structs.WIHandle{IdentityName: task.Vault.IdentityName(), WorkloadIdentifier: task.Name}, &structs.SignedWorkloadIdentity{})
			vault := vaultclient.NewMockVaultClient()
			vault.Test(t)
			vaultHook := setupTestVaultHook(t, &vaultHookConfig{alloc: alloc, task: task, widmgr: widm, updater: tr}, vault)
			renderer := newTemplateHook(&templateHookConfig{
				alloc: alloc, logger: logger, clientConfig: cfg, envBuilder: tr.envBuilder,
				lifecycle: trtesting.NewMockTaskHooks(), events: &trtesting.MockEmitter{}, templates: task.Templates,
				renderOnTaskRestart: task.RestartPolicy.RenderTemplates,
			})
			t.Cleanup(func() {
				_ = renderer.Stop(t.Context(), nil, nil)
			})
			tr.runnerHooks = []interfaces.TaskHook{vaultHook, renderer}

			envFile := filepath.Join(dir.Dir, task.Templates[1].DestPath)
			if tc.recovered {
				must.NoError(t, os.WriteFile(envFile, []byte("SETTING=existing\n"), 0600))
				must.NoError(t, tr.prestart())
				must.NoError(t, ctx.Err())
				vault.AssertNotCalled(t, "DeriveTokenWithJWT", testmock.Anything, testmock.Anything)
				if tc.eligible && tc.proven {
					must.Eq(t, "", tr.getVaultToken(templateHookName), must.Sprint("a recovered process must not recover a Vault token"))
					must.FileContains(t, envFile, "SETTING=existing")
				} else {
					must.True(t, oldValue == tr.getVaultToken(templateHookName), must.Sprint("legacy restore must use the existing token"))
					must.Eq(t, "rendered", tr.envBuilder.Build().Map()["SETTING"])
					if !tc.eligible {
						tr.clearDriverHandle(true)
						must.NoError(t, os.WriteFile(envFile, []byte("SETTING=existing\n"), 0600))
						must.NoError(t, tr.prestart())
						must.NoError(t, ctx.Err())
						must.FileContains(t, envFile, "SETTING=existing")
					}
				}
				return
			}

			for _, want := range []string{"first-login", "second-login"} {
				vault.On("DeriveTokenWithJWT", testmock.Anything, vaultclient.JWTLoginRequest{}).Return(want, true, 30, nil).Once()
				must.NoError(t, os.WriteFile(envFile, []byte("SETTING=existing\n"), 0600))
				must.NoError(t, tr.prestart())
				must.NoError(t, ctx.Err())
				must.Eq(t, want, renderer.vaultToken, must.Sprint("the renderer must receive a fresh Vault login"))
				must.FileContains(t, envFile, "SETTING=rendered")
				must.Eq(t, "rendered", tr.envBuilder.Build().Map()["SETTING"])
				oldContents, err := os.ReadFile(old)
				must.NoError(t, err)
				must.Eq(t, oldValue, string(oldContents))
				must.FileNotExists(t, filepath.Join(dir.SecretsDir, vaultTokenFile))
				_, injected := tr.envBuilder.Build().Map()[taskenv.VaultToken]
				must.False(t, injected)
			}
			vault.AssertExpectations(t)
		})
	}
}

func TestStartupVaultRecoveredDriver(t *testing.T) {
	ci.Parallel(t)

	for _, tc := range []struct {
		name   string
		status *drivers.TaskStatus
		err    error
		want   string
	}{
		{"running", &drivers.TaskStatus{ID: "old", State: drivers.TaskStateRunning}, nil, structs.TaskStateRunning},
		{"exited", &drivers.TaskStatus{ID: "old", State: drivers.TaskStateExited}, nil, structs.TaskStatePending},
		{"other ID", &drivers.TaskStatus{ID: "another", State: drivers.TaskStateRunning}, nil, structs.TaskStatePending},
		{"absent", nil, drivers.ErrTaskNotFound, structs.TaskStatePending},
		{"inspection failed", nil, errors.New("inspect"), structs.TaskStatePending},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, task := startupVaultFixture()
			var inspectedID string
			d := &drivers.MockDriverPlugin{InspectTaskFn: func(id string) (*drivers.TaskStatus, error) {
				inspectedID = id
				return tc.status, tc.err
			}}
			l := testlog.HCLogger(t)
			tr := &TaskRunner{alloc: a, allocID: a.ID, task: task, taskName: task.Name, logger: l,
				state: &structs.TaskState{State: structs.TaskStatePending}, stateDB: state.NewMemDB(l), stateUpdater: NewMockTaskStateUpdater(),
				handle: &DriverHandle{driver: d, taskID: "old", startupVaultEnv: map[string]string{}}}
			must.NoError(t, tr.runDriver())
			must.Eq(t, "", inspectedID)
			must.Eq(t, tc.want == structs.TaskStateRunning, <-inspectStartupHandle(tr.handle))
			must.Eq(t, "old", inspectedID)
		})
	}
}

func TestStartupVaultRetryPendingHandle(t *testing.T) {
	ci.Parallel(t)

	a, task := startupVaultFixture()
	l := testlog.HCLogger(t)
	u := NewMockTaskStateUpdater()
	calls := 0
	d := &drivers.MockDriverPlugin{InspectTaskFn: func(id string) (*drivers.TaskStatus, error) {
		calls++
		if calls == 1 {
			return nil, errors.New("driver temporarily unavailable")
		}
		return &drivers.TaskStatus{ID: id, State: drivers.TaskStateRunning}, nil
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	tr := &TaskRunner{alloc: a, allocID: a.ID, task: task, taskName: task.Name, logger: l,
		state: &structs.TaskState{State: structs.TaskStatePending}, stateDB: state.NewMemDB(l), stateUpdater: u,
		handle: &DriverHandle{driver: d, taskID: "old", startupVaultEnv: map[string]string{}}, killCtx: t.Context(), shutdownCtx: ctx}
	must.NoError(t, tr.runDriver())
	must.Eq(t, structs.TaskStatePending, tr.TaskState().State)
	exited := make(chan *drivers.ExitResult, 1)
	done := make(chan bool, 1)
	result := &drivers.ExitResult{ExitCode: 42}
	go func() {
		got, stopped := tr.waitTaskResult(tr.handle, exited)
		done <- !stopped && got == result
	}()
	select {
	case <-u.ch:
		must.Eq(t, structs.TaskStateRunning, tr.TaskState().State)
	case <-ctx.Done():
		t.Fatal("no retry while original process remained alive")
	}
	exited <- result
	select {
	case ok := <-done:
		must.True(t, ok, must.Sprint("did not collect the original handle's exit"))
		must.Eq(t, 2, calls)
	case <-ctx.Done():
		t.Fatal("no exit result from the original handle")
	}
}

func TestStartupVaultHungInspection(t *testing.T) {
	ci.Parallel(t)

	for _, tc := range []struct {
		name     string
		shutdown bool
	}{
		{name: "exit"},
		{name: "shutdown", shutdown: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, task := startupVaultFixture()
			entered, release := make(chan struct{}), make(chan struct{})
			defer close(release)
			d := &drivers.MockDriverPlugin{InspectTaskFn: func(id string) (*drivers.TaskStatus, error) {
				close(entered)
				<-release
				return &drivers.TaskStatus{ID: id, State: drivers.TaskStateRunning}, nil
			}}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			l := testlog.HCLogger(t)
			tr := &TaskRunner{alloc: a, task: task, logger: l, state: &structs.TaskState{State: structs.TaskStatePending},
				handle: &DriverHandle{driver: d, taskID: "old", startupVaultEnv: map[string]string{}}, killCtx: t.Context(), shutdownCtx: ctx}
			exited := make(chan *drivers.ExitResult, 1)
			done := make(chan bool, 1)
			want := &drivers.ExitResult{ExitCode: 7}
			go func() {
				r, stopped := tr.waitTaskResult(tr.handle, exited)
				done <- (tc.shutdown && stopped && r == nil) || (!tc.shutdown && !stopped && r == want)
			}()
			timeout := time.NewTimer(5 * time.Second)
			defer timeout.Stop()
			select {
			case <-entered:
			case <-timeout.C:
				t.Fatal("recovered handle inspection did not start")
			}
			if tc.shutdown {
				cancel()
			} else {
				exited <- want
			}
			select {
			case ok := <-done:
				must.True(t, ok)
				must.Eq(t, structs.TaskStatePending, tr.TaskState().State)
			case <-timeout.C:
				t.Fatal("inspection blocked exit or shutdown")
			}
		})
	}
}
