// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

package taskrunner

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hashicorp/hcl/v2/hcldec"
	"github.com/hashicorp/nomad/ci"
	"github.com/hashicorp/nomad/client/allocdir"
	"github.com/hashicorp/nomad/client/allocrunner/hookstats"
	"github.com/hashicorp/nomad/client/allocrunner/interfaces"
	trstate "github.com/hashicorp/nomad/client/allocrunner/taskrunner/state"
	trtesting "github.com/hashicorp/nomad/client/allocrunner/taskrunner/testing"
	"github.com/hashicorp/nomad/client/config"
	"github.com/hashicorp/nomad/client/serviceregistration"
	regmock "github.com/hashicorp/nomad/client/serviceregistration/mock"
	"github.com/hashicorp/nomad/client/serviceregistration/wrapper"
	"github.com/hashicorp/nomad/client/state"
	cstructs "github.com/hashicorp/nomad/client/structs"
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

type startupVaultServiceCapture struct {
	*regmock.ServiceRegistrationHandler
	registrations chan *serviceregistration.WorkloadServices
}

func (c *startupVaultServiceCapture) RegisterWorkload(ws *serviceregistration.WorkloadServices) error {
	c.registrations <- ws
	return nil
}

func TestStartupVaultRecoveredServiceUpdate(t *testing.T) {
	ci.Parallel(t)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	logger := testlog.HCLogger(t)
	alloc, task := startupVaultFixture()
	task.Config = map[string]any{}
	task.Identities = []*structs.WorkloadIdentity{{Name: task.Vault.IdentityName()}}
	envTemplate := task.Templates[1]
	envTemplate.EmbeddedTmpl = "APP_TIER=blue\nAPP_OVERRIDE=rendered\n"

	cfg := config.DefaultConfig()
	cfg.Node = mock.Node()
	cfg.TemplateConfig.DisableSandbox = true
	cfg.VaultConfigs = map[string]*sconfig.VaultConfig{
		structs.VaultDefaultCluster: {Name: structs.VaultDefaultCluster, Enabled: new(true)},
	}
	dir := &allocdir.TaskDir{Dir: t.TempDir(), PrivateDir: t.TempDir()}
	dir.SecretsDir = filepath.Join(dir.Dir, "secrets")
	must.NoError(t, os.Mkdir(dir.SecretsDir, 0700))

	db, err := state.NewBoltStateDB(logger, t.TempDir())
	must.NoError(t, err)
	t.Cleanup(func() { must.NoError(t, db.Close()) })
	provider := &startupVaultServiceCapture{
		ServiceRegistrationHandler: regmock.NewServiceRegistrationHandler(logger),
		registrations:              make(chan *serviceregistration.WorkloadServices, 1),
	}
	vault := vaultclient.NewMockVaultClient()
	vault.Test(t)
	widm := widmgr.NewMockIdentityManager()
	widm.SetIdentity(structs.WIHandle{IdentityName: task.Vault.IdentityName(), WorkloadIdentifier: task.Name}, &structs.SignedWorkloadIdentity{})

	var launches []*drivers.TaskConfig
	confirmLaunch := true
	driver := &drivers.MockDriverPlugin{
		StartTaskFn: func(c *drivers.TaskConfig) (*drivers.TaskHandle, *drivers.DriverNetwork, error) {
			launches = append(launches, c)
			return &drivers.TaskHandle{Config: c, LaunchEnvConfirmed: confirmLaunch}, nil, nil
		},
		RecoverTaskFn: func(h *drivers.TaskHandle) error {
			must.Eq(t, launches[len(launches)-1].ID, h.Config.ID)
			return nil
		},
		DestroyTaskFn: func(id string, force bool) error {
			must.Eq(t, launches[len(launches)-1].ID, id)
			return nil
		},
	}

	newRunner := func(alloc *structs.Allocation) *TaskRunner {
		task := alloc.LookupTask(task.Name)
		tr := &TaskRunner{
			alloc: alloc, allocID: alloc.ID, task: task, taskName: task.Name, logger: logger,
			clientConfig: cfg, envBuilder: taskenv.NewBuilder(cfg.Node, alloc, task, cfg.Region).SetClientTaskRoot(dir.Dir),
			taskDir: dir, killCtx: t.Context(), shutdownCtx: ctx, stateDB: db,
			localState: trstate.NewLocalState(), state: &structs.TaskState{State: structs.TaskStatePending},
			stateUpdater: NewMockTaskStateUpdater(), hookStatsHandler: hookstats.NewNoOpHandler(),
			taskResources: alloc.AllocatedResources.Tasks[task.Name], taskSchema: hcldec.ObjectSpec{}, driver: driver,
			allocHookResources: cstructs.NewAllocHookResources(), hookResources: &hookResources{},
			logmonHookConfig: &logmonHookConfig{}, triggerUpdateCh: make(chan struct{}, 1),
			maxEvents: defaultMaxEvents,
		}
		vaultHook := setupTestVaultHook(t, &vaultHookConfig{alloc: alloc, task: task, widmgr: widm, updater: tr}, vault)
		renderer := newTemplateHook(&templateHookConfig{
			alloc: alloc, logger: logger, clientConfig: cfg, envBuilder: tr.envBuilder,
			lifecycle: trtesting.NewMockTaskHooks(), events: &trtesting.MockEmitter{}, templates: task.Templates,
			renderOnTaskRestart: false,
		})
		t.Cleanup(func() { _ = renderer.Stop(t.Context(), nil, nil) })
		services := newServiceHook(serviceHookConfig{
			alloc: alloc, task: task, logger: logger, hookResources: tr.allocHookResources,
			serviceRegWrapper: wrapper.NewHandlerWrapper(logger, nil, provider),
		})
		tr.runnerHooks = []interfaces.TaskHook{vaultHook, renderer, services}
		return tr
	}

	first := newRunner(alloc)
	first.envBuilder.SetHookEnv("fixture", map[string]string{"OLD_ONLY": "old", "NOMAD_META_STAGE": "old", "APP_OVERRIDE": "base"})
	vault.On("DeriveTokenWithJWT", testmock.Anything, vaultclient.JWTLoginRequest{}).Return("first-login", true, 30, nil).Once()
	must.NoError(t, first.prestart())
	must.NoError(t, first.runDriver())
	must.Len(t, 1, launches)
	ls, _, err := db.GetTaskRunnerState(alloc.ID, task.Name)
	must.NoError(t, err)
	must.Eq(t, &trstate.StartupVaultState{
		Version: startupVaultStateVersion, TaskID: launches[0].ID, EnvVerified: true, EnvKeys: []string{"APP_OVERRIDE", "APP_TIER"},
	}, ls.StartupVault)

	envPath := filepath.Join(dir.Dir, envTemplate.DestPath)
	must.NoError(t, os.WriteFile(envPath, []byte("not a valid environment assignment\n"), 0600))
	tr := newRunner(alloc)
	tr.envBuilder.SetHookEnv("fixture", map[string]string{"NOMAD_META_STAGE": "current", "APP_OVERRIDE": "base"})
	must.NoError(t, tr.Restore())
	must.NoError(t, tr.prestart())
	must.NoError(t, tr.runDriver())
	must.NoError(t, tr.poststart())
	must.Len(t, 1, launches)
	vault.AssertNumberOfCalls(t, "DeriveTokenWithJWT", 1)
	must.FileContains(t, envPath, "not a valid environment assignment")

	update := alloc.Copy()
	update.LookupTask(task.Name).Services = []*structs.Service{{
		Name: "example", Provider: structs.ServiceProviderNomad,
		Tags: []string{"tier=${APP_TIER}", "stage=${NOMAD_META_STAGE}", "old=${OLD_ONLY}", "override=${APP_OVERRIDE}"},
	}}
	tr.Update(update)
	select {
	case <-tr.triggerUpdateCh:
	default:
		t.Fatal("allocation update did not schedule hooks")
	}
	tr.updateHooks()
	select {
	case ws := <-provider.registrations:
		must.Len(t, 1, ws.Services)
		must.Eq(t, []string{"tier=blue", "stage=current", "old=${OLD_ONLY}", "override=rendered"}, ws.Services[0].Tags)
	default:
		t.Fatal("updated service did not reach the Nomad provider")
	}

	privateToken := filepath.Join(dir.PrivateDir, vaultTokenFile)
	must.NoError(t, os.WriteFile(privateToken, []byte("previous-login"), 0600))
	tr = newRunner(update)
	tr.envBuilder.SetHookEnv("fixture", map[string]string{"NOMAD_META_STAGE": "second-restore", "APP_OVERRIDE": "base"})
	must.NoError(t, tr.Restore())
	must.NoError(t, tr.prestart())
	must.True(t, tr.getVaultToken(templateHookName) == "", must.Sprint("verified reattach must not recover a Vault token"))
	must.NoError(t, tr.runDriver())
	must.NoError(t, tr.poststart())
	must.Len(t, 1, launches)
	vault.AssertNumberOfCalls(t, "DeriveTokenWithJWT", 1)
	must.FileContains(t, envPath, "not a valid environment assignment")
	select {
	case ws := <-provider.registrations:
		must.Len(t, 1, ws.Services)
		must.Eq(t, []string{"tier=blue", "stage=second-restore", "old=${OLD_ONLY}", "override=rendered"}, ws.Services[0].Tags)
	default:
		t.Fatal("restored service did not reach the Nomad provider")
	}

	// The live runner receives the same in-place update, then its process
	// exits. Use that runner, whose Vault hook has already run.
	tr = first
	tr.Update(update)
	tr.envBuilder.SetHookEnv("fixture", map[string]string{"NOMAD_META_STAGE": "current", "APP_OVERRIDE": "base"})
	tr.clearDriverHandle(true)
	ls, _, err = db.GetTaskRunnerState(alloc.ID, task.Name)
	must.NoError(t, err)
	must.Nil(t, ls.StartupVault)
	must.Nil(t, ls.TaskHandle)
	must.Eq(t, &trstate.StartupVaultPolicy{Version: startupVaultPolicyVersion, Vault: task.Vault}, ls.StartupVaultPolicy)
	tr.runnerHooks[1].(*templateHook).config.templates[1].EmbeddedTmpl = "APP_TIER=green\n"
	const replacementLogin = "second-login"
	vault.On("DeriveTokenWithJWT", testmock.Anything, vaultclient.JWTLoginRequest{}).Return(replacementLogin, true, 30, nil).Once()
	// Neither path can be opened as a token directory during replacement
	// or the following reattach.
	noTokenDirs := *dir
	noTokenDirs.PrivateDir = filepath.Join(t.TempDir(), "unavailable-private")
	noTokenDirs.SecretsDir = filepath.Join(t.TempDir(), "unavailable-secrets")
	must.NoError(t, os.WriteFile(noTokenDirs.PrivateDir, nil, 0600))
	must.NoError(t, os.WriteFile(noTokenDirs.SecretsDir, nil, 0600))
	tr.taskDir = &noTokenDirs
	must.NoError(t, tr.prestart())
	must.True(t, tr.runnerHooks[1].(*templateHook).vaultToken == replacementLogin, must.Sprint("replacement must get a fresh renderer-only login"))
	must.NoError(t, tr.runDriver())
	must.Len(t, 2, launches)
	must.NotEq(t, launches[0].ID, launches[1].ID)
	must.Eq(t, "green", launches[1].Env["APP_TIER"])
	must.Eq(t, "base", launches[1].Env["APP_OVERRIDE"])
	_, exposed := launches[1].Env[taskenv.VaultToken]
	must.False(t, exposed)
	must.FileContains(t, envPath, "APP_TIER=green")

	tr = newRunner(update)
	tr.taskDir = &noTokenDirs
	const recoveredLogin = "recovered-login"
	vault.On("DeriveTokenWithJWT", testmock.Anything, vaultclient.JWTLoginRequest{}).Return(recoveredLogin, true, 30, nil).Once()
	must.NoError(t, tr.Restore())
	must.NoError(t, tr.prestart(), must.Sprint("unconfirmed reattach must not open token directories"))
	must.True(t, tr.runnerHooks[1].(*templateHook).vaultToken == recoveredLogin, must.Sprint("renderer must receive the new ephemeral login"))
	must.True(t, tr.getVaultToken("other-hook") == "", must.Sprint("non-render hooks must not receive the ephemeral login"))
	_, exposed = tr.envBuilder.Build().Map()[taskenv.VaultToken]
	must.False(t, exposed)
	_, exposed = tr.envBuilder.Build().Map()[taskenv.VaultNamespace]
	must.False(t, exposed)
	must.NoError(t, tr.runDriver())
	must.Len(t, 2, launches)
	ls, _, err = db.GetTaskRunnerState(alloc.ID, task.Name)
	must.NoError(t, err)
	must.Eq(t, &trstate.StartupVaultState{Version: startupVaultStateVersion, TaskID: launches[1].ID}, ls.StartupVault)
	vault.AssertExpectations(t)
	tr.clearDriverHandle(true)
	ls, _, err = db.GetTaskRunnerState(alloc.ID, task.Name)
	must.NoError(t, err)
	must.Nil(t, ls.StartupVault)
}

func TestStartupVaultUnconfirmedLaunchHasNoEnvProof(t *testing.T) {
	ci.Parallel(t)

	// An adopted Docker task can return the requested TaskConfig unchanged.
	const id = "requested-task"
	env := map[string]string{"APP_TIER": "blue"}
	h := &drivers.TaskHandle{Config: &drivers.TaskConfig{ID: id, Env: env}}
	must.Eq(t, &trstate.StartupVaultState{Version: startupVaultStateVersion, TaskID: id},
		startupVaultLaunchState(h, id, []string{"APP_TIER"}, env, true))
}

func TestStartupVaultReplacementPolicy(t *testing.T) {
	ci.Parallel(t)

	alloc, task := startupVaultFixture()
	policy, verify := startupVaultPrestart(task, alloc, nil)
	must.NotNil(t, policy)
	must.True(t, verify)
	task.Services = []*structs.Service{{Name: "example", Provider: structs.ServiceProviderNomad}}
	static, verify := startupVaultPrestart(task, alloc, nil)
	must.NotNil(t, static)
	must.True(t, verify)
	task.Services[0].Tags = []string{"tier=${APP_TIER}"}
	carried, verify := startupVaultPrestart(task, alloc, policy)
	must.Eq(t, policy, carried)
	must.False(t, verify)
	policyForNewPlacement, _ := startupVaultPrestart(task, alloc, nil)
	must.Nil(t, policyForNewPlacement)
	unknown := policy.Copy()
	unknown.Version++
	invalid, _ := startupVaultPrestart(task, alloc, unknown)
	must.Nil(t, invalid)
	invalid, _ = startupVaultPrestart(task, alloc, &trstate.StartupVaultPolicy{Version: startupVaultPolicyVersion})
	must.Nil(t, invalid)
	task.Vault.Role = "different-role"
	invalid, _ = startupVaultPrestart(task, alloc, policy)
	must.Nil(t, invalid)
}

func TestStartupVaultLostHandleRequiresNewPrestart(t *testing.T) {
	ci.Parallel(t)

	handle := &DriverHandle{taskID: "old", startupVaultEnv: map[string]string{}}
	tr := &TaskRunner{startupVaultPrestartHandle: handle}
	must.EqError(t, tr.runDriver(), "startup Vault handle changed after prestart")
}

func TestStartupVaultStateEncoding(t *testing.T) {
	ci.Parallel(t)

	db, err := state.NewBoltStateDB(testlog.HCLogger(t), t.TempDir())
	must.NoError(t, err)
	t.Cleanup(func() { must.NoError(t, db.Close()) })
	const id = "recovered-task"
	ls := trstate.NewLocalState()
	ls.TaskHandle = &drivers.TaskHandle{Config: &drivers.TaskConfig{ID: id, Env: map[string]string{"APP_TIER": "blue"}}}
	for _, tc := range []struct {
		name        string
		save        *trstate.StartupVaultState
		want        map[string]string
		noFiles     bool
		unconfirmed bool
	}{
		{name: "legacy"},
		{name: "proven empty", noFiles: true, save: &trstate.StartupVaultState{Version: startupVaultStateVersion, TaskID: id, EnvVerified: true, EnvKeys: []string{}}, want: map[string]string{}},
		{name: "proven key", noFiles: true, save: &trstate.StartupVaultState{Version: startupVaultStateVersion, TaskID: id, EnvVerified: true, EnvKeys: []string{"APP_TIER"}}, want: map[string]string{"APP_TIER": "blue"}},
		{name: "no-file launch without ENV proof", noFiles: true, unconfirmed: true, save: &trstate.StartupVaultState{Version: startupVaultStateVersion, TaskID: id}},
		{name: "record without driver confirmation", noFiles: true, unconfirmed: true, save: &trstate.StartupVaultState{Version: startupVaultStateVersion, TaskID: id, EnvVerified: true, EnvKeys: []string{"APP_TIER"}}},
		{name: "stale handle", save: &trstate.StartupVaultState{Version: startupVaultStateVersion, TaskID: "old-task"}},
		{name: "unknown version", save: &trstate.StartupVaultState{Version: startupVaultStateVersion + 1, TaskID: id}},
		{name: "missing promised key", noFiles: true, save: &trstate.StartupVaultState{Version: startupVaultStateVersion, TaskID: id, EnvVerified: true, EnvKeys: []string{"APP_TIER", "MISSING"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ls.StartupVault = tc.save
			ls.TaskHandle.LaunchEnvConfirmed = !tc.unconfirmed
			must.NoError(t, db.PutTaskRunnerLocalState("alloc", "task", ls))
			decoded, _, err := db.GetTaskRunnerState("alloc", "task")
			must.NoError(t, err)
			must.Eq(t, !tc.unconfirmed, decoded.TaskHandle.LaunchEnvConfirmed)
			env, noFiles := restoredStartupVault(decoded.TaskHandle, decoded.StartupVault)
			must.Eq(t, tc.noFiles, noFiles)
			must.Eq(t, tc.want == nil, env == nil)
			must.Eq(t, tc.want, env)
		})
	}
}
