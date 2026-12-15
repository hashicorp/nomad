// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

package taskrunner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/hashicorp/consul-template/signals"
	"github.com/hashicorp/go-hclog"
	log "github.com/hashicorp/go-hclog"
	metrics "github.com/hashicorp/go-metrics"

	"github.com/hashicorp/nomad/client/allocrunner/interfaces"
	ti "github.com/hashicorp/nomad/client/allocrunner/taskrunner/interfaces"
	"github.com/hashicorp/nomad/client/vaultclient"
	"github.com/hashicorp/nomad/client/widmgr"
	"github.com/hashicorp/nomad/helper"
	"github.com/hashicorp/nomad/nomad/structs"
	sconfig "github.com/hashicorp/nomad/nomad/structs/config"
)

const (
	// vaultBackoffBaseline is the baseline time for exponential backoff when
	// attempting to retrieve a Vault token
	vaultBackoffBaseline = 5 * time.Second

	// vaultBackoffLimit is the limit of the exponential backoff when attempting
	// to retrieve a Vault token
	vaultBackoffLimit = 3 * time.Minute

	// vaultTokenFile is the name of the file holding the Vault token inside the
	// task's secret directory
	vaultTokenFile = "vault_token"
)

type vaultTokenUpdateHandler interface {
	updatedVaultToken(token string, templateOnly bool)
}

func (tr *TaskRunner) updatedVaultToken(token string, templateOnly bool) {
	// Update the task runner and environment
	tr.setVaultToken(token, templateOnly)

	// Trigger update hooks with the new Vault token
	tr.triggerUpdateHooks()
}

type vaultHookConfig struct {
	vaultBlock       *structs.Vault
	vaultConfigsFunc func(hclog.Logger) map[string]*sconfig.VaultConfig
	clientFunc       vaultclient.VaultClientFunc
	events           ti.EventEmitter
	lifecycle        ti.TaskLifecycle
	updater          vaultTokenUpdateHandler
	logger           log.Logger
	alloc            *structs.Allocation
	task             *structs.Task
	taskCtx          context.Context
	widmgr           widmgr.IdentityManager
}

type vaultHook struct {
	// vaultBlock is the vault block for the task
	vaultBlock *structs.Vault

	// vaultConfig is the Nomad client configuration for Vault.
	vaultConfig      *sconfig.VaultConfig
	vaultConfigsFunc func(hclog.Logger) map[string]*sconfig.VaultConfig

	// eventEmitter is used to emit events to the task
	eventEmitter ti.EventEmitter

	// lifecycle is used to signal, restart and kill a task
	lifecycle ti.TaskLifecycle

	// updater is used to update the Vault token
	updater vaultTokenUpdateHandler

	// client is the Vault client to retrieve and renew the Vault token, and
	// clientFunc is the injected function that retrieves it
	client     vaultclient.VaultClient
	clientFunc vaultclient.VaultClientFunc

	// logger is used to log
	logger log.Logger

	// The hook's context, derived from the taskrunner's killCtx. This is stored
	// on the vaulHook because it is not injected via Prestart.
	taskCtx context.Context

	// The hooks cancel func to exit the token renewal loop.
	taskCancel context.CancelFunc

	// privateDirPath is the path to the task's private directory where the
	// Vault token is read and written.
	privateDirPath string

	// secretsDirPath is the path to the task's secret directory where the Vault
	// token is written unless disabled by the task.
	secretsDirPath string

	// task is the task to run.
	task *structs.Task

	// firstRun stores whether it is the first run for the hook
	firstRun              bool
	usedTemplateOnlyToken bool

	// widmgr is used to access signed tokens for workload identities.
	widmgr widmgr.IdentityManager

	// widName is the workload identity name to use to retrieve signed JWTs.
	widName string

	// allowTokenExpiration determines if a renew loop should be run
	allowTokenExpiration bool
}

func newVaultHook(config *vaultHookConfig) *vaultHook {
	hookCtx, hookCancel := context.WithCancel(config.taskCtx)
	h := &vaultHook{
		vaultBlock:           config.vaultBlock,
		vaultConfigsFunc:     config.vaultConfigsFunc,
		clientFunc:           config.clientFunc,
		eventEmitter:         config.events,
		lifecycle:            config.lifecycle,
		updater:              config.updater,
		task:                 config.task,
		taskCtx:              hookCtx,
		taskCancel:           hookCancel,
		firstRun:             true,
		widmgr:               config.widmgr,
		widName:              config.task.Vault.IdentityName(),
		allowTokenExpiration: config.vaultBlock.AllowTokenExpiration,
	}
	h.logger = config.logger.Named(h.Name())
	return h
}

func (*vaultHook) Name() string {
	return "vault"
}

func (h *vaultHook) Prestart(ctx context.Context, req *interfaces.TaskPrestartRequest, resp *interfaces.TaskPrestartResponse) error {
	// If we have already run prestart before exit early. We do not use the
	// PrestartDone value because we want to recover the token on restoration.
	noTokenFiles := req.FreshStartupVault || req.RestoreStartupVaultNoTokenFiles
	if !h.firstRun && !req.FreshStartupVault && (noTokenFiles || !h.usedTemplateOnlyToken) {
		return nil
	}
	if !req.RestoreStartupVaultNoTokenFiles {
		h.firstRun = false
	}

	cluster := h.task.GetVaultClusterName()
	vclient, err := h.clientFunc(cluster)
	if err != nil {
		return err
	}
	h.client = vclient

	h.vaultConfig = h.vaultConfigsFunc(h.logger)[cluster]
	if h.vaultConfig == nil {
		return fmt.Errorf("No client configuration found for Vault cluster %s", cluster)
	}

	if noTokenFiles {
		// The renderer gets an ephemeral credential. This path must not
		// read or write either token file, even on an unverified reattach.
		token, _, err := h.deriveVaultToken(ctx)
		if err != nil {
			return err
		}
		h.updater.updatedVaultToken(token, true)
		h.firstRun = false
		h.usedTemplateOnlyToken = true
		return nil
	}
	h.usedTemplateOnlyToken = false

	h.privateDirPath = req.TaskDir.PrivateDir
	h.secretsDirPath = req.TaskDir.SecretsDir

	// Try to recover a token from a previous run on client restart
	token, err := h.recoverToken()
	if err != nil {
		return fmt.Errorf("failed to recover vault token: %w", err)
	}

	duration := 30
	if token == "" {
		var err error
		token, duration, err = h.deriveVaultToken(ctx)
		if err != nil {
			return err
		}

		// Write the token to disk
		if err := h.writeToken(token); err != nil {
			errorString := "failed to write Vault token to disk"
			h.logger.Error(errorString, "error", err)
			h.lifecycle.Kill(ctx,
				structs.NewTaskEvent(structs.TaskKilling).
					SetFailsTask().
					SetDisplayMessage(fmt.Sprintf("Vault %v", errorString)))
			return err
		}
	}

	if !h.allowTokenExpiration {
		go h.run(h.taskCtx, token, time.Duration(duration*int(time.Second)))
	}

	h.updater.updatedVaultToken(token, false)
	return nil
}

func (h *vaultHook) Stop(ctx context.Context, req *interfaces.TaskStopRequest, resp *interfaces.TaskStopResponse) error {
	h.taskCancel()
	return nil
}

func (h *vaultHook) Shutdown() {
	h.taskCancel()
}

func (h *vaultHook) run(ctx context.Context, token string, lease time.Duration) {
	var err error

	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(withJitter(lease)):
			lease, err = h.renewWithBackoff(ctx, token)
			if err != nil {
				token, lease, err = h.handleRenewalFailure(ctx)
				if err != nil {
					h.logger.Error(err.Error())
					h.lifecycle.Kill(ctx,
						structs.NewTaskEvent(structs.TaskKilling).
							SetFailsTask().
							SetDisplayMessage(fmt.Sprintf("Vault: %v", err)))

					return
				}
			}
		}
	}
}

// handleRenewalFailure attempts to get a new Vault token and triggers any change_mode
func (h *vaultHook) handleRenewalFailure(ctx context.Context) (string, time.Duration, error) {
	token, duration, err := h.deriveVaultToken(ctx)
	if err != nil {
		return "", 0, err
	}

	if err := h.writeToken(token); err != nil {
		return "", 0, fmt.Errorf("failed to write Vault token to disk: %w", err)
	}

	var event *structs.TaskEvent
	switch h.vaultBlock.ChangeMode {
	case structs.VaultChangeModeSignal:
		s, err := signals.Parse(h.vaultBlock.ChangeSignal)
		if err != nil {
			return "", 0, fmt.Errorf("failed to parse signal: %w", err)
		}

		event := structs.NewTaskEvent(structs.TaskSignaling).
			SetTaskSignal(s).SetDisplayMessage("Vault: new Vault token acquired")
		if err := h.lifecycle.Signal(event, h.vaultBlock.ChangeSignal); err != nil {
			return "", 0, fmt.Errorf("failed to send signal: %w", err)
		}
	case structs.VaultChangeModeRestart:
		event = structs.NewTaskEvent(structs.TaskRestartSignal).
			SetDisplayMessage("Vault: new Vault token acquired")
		h.lifecycle.Restart(ctx, event, false)
	case structs.VaultChangeModeNoop:
		// True to its name, this is a noop!
	default:
		h.logger.Error("invalid Vault change mode", "mode", h.vaultBlock.ChangeMode)
	}

	h.updater.updatedVaultToken(token, false)
	return token, time.Second * time.Duration(duration), nil
}

func (h *vaultHook) renewWithBackoff(ctx context.Context, token string) (time.Duration, error) {
	var attempts uint64

	for {
		// Renewing with a duration of 0 renews with the default TTL configured
		duration, err := h.client.Renew(ctx, token, 0)
		if err == nil {
			return duration, nil
		}

		metrics.IncrCounter([]string{"client", "vault", "renew_token_error"}, 1)

		if !structs.IsRecoverable(err) {
			metrics.IncrCounter([]string{"client", "vault", "renew_token_failure"}, 1)
			h.logger.Error("failed to renew Vault token", "error", err, "recoverable", false)
			h.lifecycle.Kill(ctx,
				structs.NewTaskEvent(structs.TaskKilling).
					SetFailsTask().
					SetDisplayMessage(fmt.Sprintf("Vault: failed to renew vault token: %v", err)))
			return 0, err
		}

		backoff := helper.Backoff(vaultBackoffBaseline, vaultBackoffLimit, attempts)
		attempts++

		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(backoff):
		}
	}
}

// deriveVaultToken derives the Vault token using exponential backoffs. It
// returns the Vault token and whether the manager should exit.
func (h *vaultHook) deriveVaultToken(ctx context.Context) (string, int, error) {
	var attempts uint64
	var backoff time.Duration

	timer, stopTimer := helper.NewSafeTimer(0)
	defer stopTimer()

	for {
		token, lease, err := h.deriveVaultTokenJWT(ctx)
		if err == nil {
			return token, lease, nil
		}

		// Check if we can't recover from the error
		if !structs.IsRecoverable(err) {
			h.logger.Error("failed to derive Vault token", "error", err, "recoverable", false)
			h.lifecycle.Kill(ctx,
				structs.NewTaskEvent(structs.TaskKilling).
					SetFailsTask().
					SetDisplayMessage(fmt.Sprintf("Vault: failed to derive vault token: %v", err)))
			return "", 0, err
		}

		// Handle the retry case
		backoff = helper.Backoff(vaultBackoffBaseline, vaultBackoffLimit, attempts)
		timer.Reset(backoff)
		attempts++

		h.logger.Error("failed to derive Vault token", "error", err, "recoverable", true, "backoff", backoff)

		// Wait till retrying
		select {
		case <-ctx.Done():
			return "", 0, ctx.Err()
		case <-timer.C:
		}
	}
}

// deriveVaultTokenJWT returns a Vault ACL token using JWT auth login.
func (h *vaultHook) deriveVaultTokenJWT(ctx context.Context) (string, int, error) {
	// Retrieve signed identity.
	signed, err := h.widmgr.Get(structs.WIHandle{
		IdentityName:       h.widName,
		WorkloadIdentifier: h.task.Name,
		WorkloadType:       structs.WorkloadTypeTask,
	})
	if err != nil {
		return "", 0, structs.NewRecoverableError(
			fmt.Errorf("failed to retrieve signed workload identity: %w", err),
			true,
		)
	}
	if signed == nil {
		return "", 0, structs.NewRecoverableError(
			errors.New("no signed workload identity available"),
			false,
		)
	}

	role := h.vaultConfig.Role
	if h.vaultBlock.Role != "" {
		role = h.vaultBlock.Role
	}

	// Derive Vault token with signed identity.
	token, renewable, leaseDuration, err := h.client.DeriveTokenWithJWT(ctx, vaultclient.JWTLoginRequest{
		JWT:       signed.JWT,
		Role:      role,
		Namespace: h.vaultBlock.Namespace,
	})
	if err != nil {
		return "", 0, structs.WrapRecoverable(
			fmt.Sprintf("failed to derive Vault token for identity %s: %v", h.widName, err),
			err,
		)
	}

	// If the token cannot be renewed, it doesn't matter if the user set
	// allow_token_expiration or not, so override the requested behavior
	if !renewable {
		h.allowTokenExpiration = true
	}

	return token, leaseDuration, nil
}

// recoverToken tries to recover a previously-written token, first from the
// private dir if it exists and then from the secrets dir
func (h *vaultHook) recoverToken() (string, error) {
	var token string

	// Handle upgrade path by searching for the previous token in all possible
	// paths where the token may be.
	for _, rootPath := range []string{h.privateDirPath, h.secretsDirPath} {
		root, err := os.OpenRoot(rootPath)
		if err != nil {
			if os.IsNotExist(err) {
				continue // try next path
			} else {
				return "", fmt.Errorf(
					"failed to recover vault token from %q: %w", rootPath, err)
			}
		}
		defer func() { root.Close() }()

		data, err := root.ReadFile(vaultTokenFile)
		if err != nil {
			if !os.IsNotExist(err) {
				return "", fmt.Errorf("failed to recover vault token: %w", err)
			}
			continue // try next path
		}
		token = string(data)
		break
	}

	return token, nil
}

// writeToken writes the given token to disk
func (h *vaultHook) writeToken(token string) error {

	// Handle upgrade path by first checking if the tasks private directory
	// exists. If it doesn't, this allocation probably existed before the
	// private directory was introduced, so keep using the secret directory to
	// prevent unnecessary errors during task recovery.
	privateRoot, err := os.OpenRoot(h.privateDirPath)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf(
			"could not open private dir %q: %w", h.privateDirPath, err)
	}
	if privateRoot != nil {
		defer func() { _ = privateRoot.Close() }()
		err := writeTokenViaRoot(privateRoot, vaultTokenFile, []byte(token), 0600)
		if err != nil {
			return fmt.Errorf("failed to write vault token to private dir: %w", err)
		}
	}
	if privateRoot == nil || !h.vaultBlock.DisableFile {
		secretsRoot, err := os.OpenRoot(h.secretsDirPath)
		if err != nil {
			return fmt.Errorf(
				"could not open secrets dir %q: %w", h.secretsDirPath, err)
		}
		defer func() { _ = secretsRoot.Close() }()
		err = writeTokenViaRoot(secretsRoot, vaultTokenFile, []byte(token), 0666)
		if err != nil {
			return fmt.Errorf("failed to write vault token to secrets dir: %w", err)
		}
	}
	return nil
}

// writeTokenViaRoot writes data to name inside an already-open os.Root sandbox.
func writeTokenViaRoot(root *os.Root, name string, data []byte, perm os.FileMode) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(f, bytes.NewReader(data))
	return err
}

// withJitter returns when a token should be renewed given its leaseDuration
// and a randomizer to provide jitter.
//
// Leases < 1m will not use jitter.
func withJitter(leaseDuration time.Duration) time.Duration {
	// Start trying to renew at half the lease duration to allow ample time
	// for latency and retries.
	renew := leaseDuration / 2

	// Don't bother about introducing randomness if the
	// leaseDuration is too small.
	const cutoff = 30 * time.Second
	if renew < cutoff {
		return renew
	}

	return renew + helper.RandomStagger(20*time.Second) - (10 - time.Second)
}
