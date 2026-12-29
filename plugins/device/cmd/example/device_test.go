//Copyright IBM Corp. 2015, 2026
//SPDX-License-Identifier: BUSL-1.1

package example

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	log "github.com/hashicorp/go-hclog"
	"github.com/shoenig/test/must"
)

func TestSanitizeDir(t *testing.T) {
	cases := []struct {
		name        string
		path        string
		expectedErr string
	}{
		{
			name:        "relative segment",
			path:        "../home/fine",
			expectedErr: ".. is not allowed in dir when running in dynamic mode",
		},
		{
			name:        "disallowed segment",
			path:        "C:\\WINDOWS\\Teams",
			expectedErr: "WINDOWS is not allowed in dir when running in dynamic mode",
		},
		{
			name:        "disallowed segment",
			path:        "./home",
			expectedErr: ". is not allowed in dir when running in dynamic mode",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := sanitizeDir(tc.path)
			if tc.expectedErr != "" {
				must.NotNil(t, err)
				must.Eq(t, tc.expectedErr, err.Error())
			}
		})
	}
}

func TestCollectDynamicStatsDeletesMultipleExpiredFiles(t *testing.T) {
	deviceDir := t.TempDir()
	created := time.Now().Add(-time.Duration(dynamicFileTTL+1) * time.Second)
	deviceFiles := map[string]time.Time{
		"device-1": created,
		"device-2": created,
	}
	for name := range deviceFiles {
		must.NoError(t, os.WriteFile(filepath.Join(deviceDir, name), []byte("device"), 0o600))
	}

	d := &FsDevice{
		logger:    log.NewNullLogger(),
		deviceDir: deviceDir,
		dynamicFileInfo: FileInfo{
			DeviceFiles: deviceFiles,
		},
	}

	stats, err := d.collectDynamicStats()
	must.NoError(t, err)
	must.Eq(t, 2, len(stats.InstanceStats))
	must.Eq(t, 0, len(d.dynamicFileInfo.DeviceFiles))
	for name := range deviceFiles {
		_, err := os.Stat(filepath.Join(deviceDir, name))
		must.ErrorIs(t, err, os.ErrNotExist)
	}
}
