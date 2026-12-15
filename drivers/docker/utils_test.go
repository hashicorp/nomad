// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

package docker

import (
	"testing"

	"github.com/hashicorp/nomad/ci"
	"github.com/shoenig/test/must"
	"github.com/stretchr/testify/require"
)

func TestParseVolumeSpec_Linux(t *testing.T) {
	ci.Parallel(t)
	validCases := []struct {
		name          string
		bindSpec      string
		hostPath      string
		containerPath string
		mode          string
	}{
		{
			"absolute paths with mode",
			"/etc/host-path:/etc/container-path:rw",
			"/etc/host-path",
			"/etc/container-path",
			"rw",
		},
		{
			"absolute paths without mode",
			"/etc/host-path:/etc/container-path",
			"/etc/host-path",
			"/etc/container-path",
			"",
		},
		{
			"relative paths with mode",
			"etc/host-path:/etc/container-path:rw",
			"etc/host-path",
			"/etc/container-path",
			"rw",
		},
		{
			"relative paths without mode",
			"etc/host-path:/etc/container-path",
			"etc/host-path",
			"/etc/container-path",
			"",
		},
	}

	for _, c := range validCases {
		t.Run("valid:"+c.name, func(t *testing.T) {
			hp, cp, m, err := parseVolumeSpec(c.bindSpec, "linux")
			require.NoError(t, err)
			require.Equal(t, c.hostPath, hp)
			require.Equal(t, c.containerPath, cp)
			require.Equal(t, c.mode, m)
		})
	}

	invalidCases := []string{
		"/single-path",
	}

	for _, c := range invalidCases {
		t.Run("invalid:"+c, func(t *testing.T) {
			hp, cp, m, err := parseVolumeSpec(c, "linux")
			require.Errorf(t, err, "expected error but parsed as %s:%s:%s", hp, cp, m)
		})
	}
}

func TestRegistryDialError_DockerHub(t *testing.T) {
	ci.Parallel(t)

	const ping = `Get "https://registry-1.docker.io/v2/": dial tcp 192.0.2.1:443: connect: connection refused`
	const resolve = `failed to resolve reference "docker.io/library/redis:latest": failed to do request: Head "https://registry-1.docker.io/v2/library/redis/manifests/latest": dial tcp 192.0.2.1:443: i/o timeout`
	for _, image := range []string{"redis:latest", "library/redis:latest", "docker.io/library/redis:latest"} {
		must.True(t, isRegistryDialError(image, ping))
		must.True(t, isRegistryDialError(image, resolve))
	}
	must.False(t, isRegistryDialError("other.example/redis:latest", ping))
	must.False(t, isRegistryDialError("example/redis:latest", resolve))
}

func TestParseDockerImage(t *testing.T) {
	ci.Parallel(t)

	tests := []struct {
		Image  string
		Repo   string
		Tag    string
		ExpErr error
	}{
		{"host:5000/library/hello-world", "host:5000/library/hello-world", "latest", nil},
		{"host:5000/library/hello-world:1.0", "host:5000/library/hello-world", "1.0", nil},
		{"library/hello-world:1.0", "library/hello-world", "1.0", nil},
		{"library/hello-world", "library/hello-world", "latest", nil},
		{"library/hello-world:latest", "library/hello-world", "latest", nil},
		{"library/hello-world@sha256:f5233545e43561214ca4891fd1157e1c3c563316ed8e237750d59bde73361e77", "library/hello-world@sha256:f5233545e43561214ca4891fd1157e1c3c563316ed8e237750d59bde73361e77", "", nil},
		{"my-registry:9090/hello-world@sha256:c7e3309ebb8805855bc1ccc24d24588748710e43925b39e563bd5541cbcbad91", "my-registry:9090/hello-world@sha256:c7e3309ebb8805855bc1ccc24d24588748710e43925b39e563bd5541cbcbad91", "", nil},
		{"my-registry:9090/hello-world:my-tag@sha256:c7e3309ebb8805855bc1ccc24d24588748710e43925b39e563bd5541cbcbad91", "my-registry:9090/hello-world@sha256:c7e3309ebb8805855bc1ccc24d24588748710e43925b39e563bd5541cbcbad91", "", nil},
		{"wrong-docker-image:", "", "", NoPathInImageErr},
		{"", "", "", NoPathInImageErr},
	}
	for _, test := range tests {
		t.Run(test.Image, func(t *testing.T) {
			repo, tag, err := parseDockerImage(test.Image)
			print("repo", repo)
			must.Eq(t, test.Repo, repo)
			must.Eq(t, test.Tag, tag)
			must.Eq(t, test.ExpErr, err)
		})
	}
}

func TestGetValue(t *testing.T) {
	ci.Parallel(t)

	tests := []struct {
		value        string
		defaultValue string
		expected     string
	}{
		{value: "value", defaultValue: "default", expected: "value"},
		{value: "", defaultValue: "default", expected: "default"},
		{value: "value", defaultValue: "", expected: "value"},
		{value: "", defaultValue: "", expected: ""},
	}

	for _, test := range tests {
		t.Run(test.expected, func(t *testing.T) {
			must.Eq(t, test.expected, getValue(test.value, test.defaultValue))
		})
	}
}
