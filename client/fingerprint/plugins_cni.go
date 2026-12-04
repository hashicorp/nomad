// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

package fingerprint

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/hashicorp/go-hclog"
	"github.com/hashicorp/go-version"
)

const (
	cniPluginAttribute = "plugins.cni.version"

	// Each plugin is exec'd once to read its version banner. A probe that hits
	// cniPluginProbeTimeout is retried up to cniPluginProbeAttempts times, with
	// cniPluginProbeBackoff in between, so that a slow first exec (e.g. a plugin
	// on a cold snapshot-backed volume) does not hide an otherwise healthy plugin
	// from the scheduler. The worst case per unresponsive plugin is therefore
	// attempts*timeout + (attempts-1)*backoff.
	cniPluginProbeTimeout  = 3 * time.Second
	cniPluginProbeAttempts = 3
	cniPluginProbeBackoff  = time.Second
)

// PluginsCNIFingerprint creates a fingerprint of the CNI plugins present on the
// CNI plugin path specified for the Nomad client.
type PluginsCNIFingerprint struct {
	StaticFingerprinter
	logger hclog.Logger
	lister func(string) ([]os.DirEntry, error)

	// probe knobs; set from the cniPluginProbe* constants, overridden by tests
	probeTimeout  time.Duration
	probeAttempts int
	probeBackoff  time.Duration
}

func NewPluginsCNIFingerprint(logger hclog.Logger) Fingerprint {
	return &PluginsCNIFingerprint{
		logger:        logger.Named("cni_plugins"),
		lister:        os.ReadDir,
		probeTimeout:  cniPluginProbeTimeout,
		probeAttempts: cniPluginProbeAttempts,
		probeBackoff:  cniPluginProbeBackoff,
	}
}

func (f *PluginsCNIFingerprint) Fingerprint(req *FingerprintRequest, resp *FingerprintResponse) error {
	cniPath := req.Config.CNIPath
	if cniPath == "" {
		// short-circuit when no cni paths are configured
		return nil
	}

	// Detected indicates the fingerprinter was detected, not that the
	// fingerprinter detected anything.
	resp.Detected = true

	// if this was a reload, wipe what was there before
	if req.Node != nil {
		for k := range req.Node.Attributes {
			if strings.HasPrefix(k, cniPluginAttribute) {
				resp.RemoveAttribute(k)
			}
		}
	}

	// cniPath could be a multi-path, e.g. /opt/cni/bin:/custom/cni/bin
	cniPathList := filepath.SplitList(cniPath)

	// iterate paths and validate plugins
	for _, cniPath = range cniPathList {
		// list the cni_path directory
		entries, err := f.lister(cniPath)
		switch {
		case err != nil:
			f.logger.Warn("failed to read CNI plugins directory", "cni_path", cniPath, "error", err)
		case len(entries) == 0:
			f.logger.Debug("no CNI plugins found", "cni_path", cniPath)
		}

		// for each file in cni_path, detect executables and try to get their version
		for _, entry := range entries {
			v, ok := f.detectOnePlugin(cniPath, entry)
			if ok {
				resp.AddAttribute(f.attribute(entry.Name()), v)
			}
		}
	}

	return nil
}

func (f *PluginsCNIFingerprint) attribute(filename string) string {
	return fmt.Sprintf("%s.%s", cniPluginAttribute, filename)
}

func (f *PluginsCNIFingerprint) detectOnePlugin(pluginPath string, entry os.DirEntry) (string, bool) {
	fi, err := entry.Info()
	if err != nil {
		f.logger.Debug("failed to read cni directory entry", "error", err)
		return "", false
	}

	if fi.Mode()&0o111 == 0 {
		f.logger.Debug("unexpected non-executable in cni plugin directory", "name", fi.Name())
		return "", false // not executable
	}

	exePath := filepath.Join(pluginPath, fi.Name())
	output, err := f.probePlugin(exePath)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			// The plugin is installed and executable but never answered in time.
			// Say so loudly: omitting its attribute keeps every task group that
			// needs the plugin off this node.
			f.logger.Warn("CNI plugin version probe timed out; plugin attribute omitted",
				"name", fi.Name(), "attempts", f.probeAttempts, "timeout", f.probeTimeout)
		} else {
			f.logger.Debug("failed to detect CNI plugin version", "name", fi.Name(), "error", err)
		}
		return "unknown", false
	}

	// try to find semantic versioning string
	// e.g.
	//  /opt/cni/bin/bridge <no args>
	//  CNI bridge plugin v1.0.0
	//  (and optionally another line that contains the supported CNI protocol versions)
	tokens := strings.FieldsSeq(string(output))
	for token := range tokens {
		if _, parseErr := version.NewSemver(token); parseErr == nil {
			return token, true
		}
	}

	f.logger.Debug("failed to parse CNI plugin version", "name", fi.Name())
	return "unknown", false
}

// probePlugin executes the plugin and returns its output. It is a best effort
// attempt to get a version from the executable; the plugin is executed with no
// args because at least container-networking plugins respond with a version
// string in this case, which makes Windows support simpler.
//
// A probe killed by probeTimeout is retried. If every attempt times out,
// context.DeadlineExceeded is returned; any other failure is returned as is.
func (f *PluginsCNIFingerprint) probePlugin(exePath string) ([]byte, error) {
	for attempt := 1; ; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), f.probeTimeout)
		output, err := exec.CommandContext(ctx, exePath).CombinedOutput()
		timedOut := errors.Is(ctx.Err(), context.DeadlineExceeded)
		cancel()
		switch {
		case err == nil:
			return output, nil
		case timedOut && attempt < f.probeAttempts:
			f.logger.Debug("CNI plugin version probe timed out; retrying",
				"path", exePath, "attempt", attempt, "timeout", f.probeTimeout)
			time.Sleep(f.probeBackoff)
		case timedOut:
			return nil, context.DeadlineExceeded
		default:
			return nil, err
		}
	}
}

// Reload is a no-op but implements ReloadableFingerprint
func (f *PluginsCNIFingerprint) Reload() {}
