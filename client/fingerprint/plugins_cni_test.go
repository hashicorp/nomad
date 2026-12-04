// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

package fingerprint

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/hashicorp/go-hclog"
	"github.com/hashicorp/nomad/ci"
	"github.com/hashicorp/nomad/client/config"
	"github.com/hashicorp/nomad/helper/testlog"
	"github.com/shoenig/test/must"
)

func TestPluginsCNIFingerprint_Fingerprint_present(t *testing.T) {
	ci.Parallel(t)

	f := NewPluginsCNIFingerprint(testlog.HCLogger(t))
	request := &FingerprintRequest{
		Config: &config.Config{
			CNIPath: "./test_fixtures/cni:/does/not/exist",
		},
	}
	response := new(FingerprintResponse)

	err := f.Fingerprint(request, response)
	must.NoError(t, err)
	must.True(t, response.Detected)
	attrCustom := f.(*PluginsCNIFingerprint).attribute("custom")
	attrBridge := f.(*PluginsCNIFingerprint).attribute("bridge")
	attrVlan := f.(*PluginsCNIFingerprint).attribute("vlan")
	must.Eq(t, "v1.2.3", response.Attributes[attrCustom])
	must.Eq(t, "v1.0.2", response.Attributes[attrBridge])
	must.Eq(t, "v1.2.0", response.Attributes[attrVlan])
}

func TestPluginsCNIFingerprint_Fingerprint_multi(t *testing.T) {
	ci.Parallel(t)

	f := NewPluginsCNIFingerprint(testlog.HCLogger(t))
	request := &FingerprintRequest{
		Config: &config.Config{
			CNIPath: "./test_fixtures/cni:./test_fixtures/cni2",
		},
	}
	response := new(FingerprintResponse)

	err := f.Fingerprint(request, response)
	must.NoError(t, err)
	must.True(t, response.Detected)
	attrCustom := f.(*PluginsCNIFingerprint).attribute("custom")
	attrBridge := f.(*PluginsCNIFingerprint).attribute("bridge")
	attrVlan := f.(*PluginsCNIFingerprint).attribute("vlan")
	attrCustom2 := f.(*PluginsCNIFingerprint).attribute("custom2")
	must.Eq(t, "v1.2.3", response.Attributes[attrCustom])
	must.Eq(t, "v1.0.2", response.Attributes[attrBridge])
	must.Eq(t, "v9.9.9", response.Attributes[attrCustom2])
	must.Eq(t, "v1.2.0", response.Attributes[attrVlan])
}

func TestPluginsCNIFingerprint_Fingerprint_absent(t *testing.T) {
	ci.Parallel(t)

	f := NewPluginsCNIFingerprint(testlog.HCLogger(t))
	request := &FingerprintRequest{
		Config: &config.Config{
			CNIPath: "/does/not/exist",
		},
	}
	response := new(FingerprintResponse)

	err := f.Fingerprint(request, response)
	must.NoError(t, err)

	// Detected should be true as long as the fingerprinter could run at all
	must.True(t, response.Detected)

	attrCustom := f.(*PluginsCNIFingerprint).attribute("custom")
	attrBridge := f.(*PluginsCNIFingerprint).attribute("bridge")
	must.MapNotContainsKeys(t, response.Attributes, []string{attrCustom, attrBridge})
}

func TestPluginsCNIFingerprint_Fingerprint_empty(t *testing.T) {
	ci.Parallel(t)

	lister := func(string) ([]os.DirEntry, error) {
		// return an empty slice of directory entries
		// i.e. no plugins present
		return nil, nil
	}

	f := NewPluginsCNIFingerprint(testlog.HCLogger(t))
	f.(*PluginsCNIFingerprint).lister = lister
	request := &FingerprintRequest{
		Config: &config.Config{
			CNIPath: "/does/not/exist:./test_fixtures/cni",
		},
	}
	response := new(FingerprintResponse)

	err := f.Fingerprint(request, response)
	must.NoError(t, err)
	must.True(t, response.Detected)
	must.MapLen(t, 0, response.Attributes)
}

func TestPluginsCNIFingerprint_Fingerprint_unset(t *testing.T) {
	ci.Parallel(t)

	f := NewPluginsCNIFingerprint(testlog.HCLogger(t))
	request := &FingerprintRequest{
		Config: new(config.Config),
	}
	response := new(FingerprintResponse)

	err := f.Fingerprint(request, response)
	must.NoError(t, err)
	must.False(t, response.Detected)
}

// cniTestPlugin writes an executable shell plugin named name into dir and runs
// it once with a "warmup" argument, which makes the script exit before body.
// On macOS the first exec of a brand new file is slow (hundreds of ms, and
// serialized system-wide across concurrent execs), so paying it up front keeps
// it out of the probe and out of the way of other tests exec'ing new files.
// Plugins are probed without arguments, so the warmup run is otherwise inert;
// call it before ci.Parallel.
func cniTestPlugin(t *testing.T, dir, name, body string) {
	t.Helper()
	path := filepath.Join(dir, name)
	script := "#!/bin/sh\nif [ \"$1\" = \"warmup\" ]; then exit 0; fi\n" + body
	must.NoError(t, os.WriteFile(path, []byte(script), 0o755))
	must.NoError(t, exec.Command(path, "warmup").Run())
}

// testCNIProbe returns a CNI fingerprinter with a probe backoff short enough for
// tests, together with the buffer its logs are written to. It keeps the
// production probe timeout so that a merely slow exec is never mistaken for a
// probe timeout; tests whose fake plugin sleeps anyway shorten it.
func testCNIProbe(t *testing.T) (*PluginsCNIFingerprint, *bytes.Buffer) {
	t.Helper()
	buf := &bytes.Buffer{}
	logger := hclog.New(&hclog.LoggerOptions{Output: buf, Level: hclog.Debug, DisableTime: true})
	f := NewPluginsCNIFingerprint(logger).(*PluginsCNIFingerprint)
	f.probeBackoff = 10 * time.Millisecond
	return f, buf
}

// A plugin whose first exec is slow (e.g. on a cold snapshot-backed volume)
// must be retried rather than dropped from the fingerprint. The fake plugin
// uses `exec sleep` so the process killed by the probe timeout is the sleeping
// process itself and no orphan keeps the output pipe open.
func TestPluginsCNIFingerprint_Fingerprint_probeTimeoutRetried(t *testing.T) {
	dir := t.TempDir()
	cniTestPlugin(t, dir, "slow", `
if [ ! -e "`+dir+`/warmed" ]; then
	touch "`+dir+`/warmed"
	exec sleep 30
fi
echo "CNI slow plugin v1.2.3" >&2
`)
	ci.Parallel(t)

	f, _ := testCNIProbe(t)
	f.probeTimeout = time.Second // well below the plugin's sleep
	response := new(FingerprintResponse)

	must.NoError(t, f.Fingerprint(&FingerprintRequest{Config: &config.Config{CNIPath: dir}}, response))
	must.Eq(t, "v1.2.3", response.Attributes[f.attribute("slow")])
}

// A plugin that never answers within the probe timeout must be reported at
// WARN, naming the plugin, as its missing attribute keeps workloads that need
// it off the node.
func TestPluginsCNIFingerprint_Fingerprint_probeTimeoutLogged(t *testing.T) {
	dir := t.TempDir()
	cniTestPlugin(t, dir, "hang", "exec sleep 30\n")
	ci.Parallel(t)

	f, logs := testCNIProbe(t)
	f.probeTimeout = time.Second // well below the plugin's sleep
	response := new(FingerprintResponse)

	must.NoError(t, f.Fingerprint(&FingerprintRequest{Config: &config.Config{CNIPath: dir}}, response))
	must.MapNotContainsKeys(t, response.Attributes, []string{f.attribute("hang")})
	must.StrContains(t, logs.String(), "[WARN]")
	must.StrContains(t, logs.String(), "name=hang attempts=3 timeout=1s")
}

// A plugin that fails for a reason other than the timeout keeps the existing
// behavior: no retry and no warning.
func TestPluginsCNIFingerprint_Fingerprint_probeFailureNotRetried(t *testing.T) {
	dir := t.TempDir()
	cniTestPlugin(t, dir, "broken", "exit 1\n")
	ci.Parallel(t)

	f, logs := testCNIProbe(t)
	response := new(FingerprintResponse)

	must.NoError(t, f.Fingerprint(&FingerprintRequest{Config: &config.Config{CNIPath: dir}}, response))
	must.MapNotContainsKeys(t, response.Attributes, []string{f.attribute("broken")})
	must.StrNotContains(t, logs.String(), "[WARN]")
	must.StrNotContains(t, logs.String(), "retrying")
}
