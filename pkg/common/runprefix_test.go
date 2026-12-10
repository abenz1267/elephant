package common

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInitRunPrefix(t *testing.T) {
	writeStub := func(dir, name, body string) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatalf("write stub %s: %v", name, err)
		}
	}

	tests := []struct {
		name              string
		launchPrefix      string
		autoDetect        bool
		xdgCurrentDesktop string
		systemdExecPID    string
		stubs             map[string]string
		want              string
	}{
		{
			name:         "explicit LaunchPrefix preserved verbatim",
			launchPrefix: "custom-wrapper --flag",
			autoDetect:   true,
			stubs: map[string]string{
				"app2unit":          "#!/bin/sh\nexit 0\n",
				"xdg-terminal-exec": "#!/bin/sh\nexit 0\n",
			},
			want: "custom-wrapper --flag",
		},
		{
			name:       "AutoDetectLaunchPrefix disabled leaves prefix empty",
			autoDetect: false,
			stubs: map[string]string{
				"app2unit":          "#!/bin/sh\nexit 0\n",
				"xdg-terminal-exec": "#!/bin/sh\nexit 0\n",
			},
			want: "",
		},
		{
			name:       "app2unit and xdg-terminal-exec detected",
			autoDetect: true,
			stubs: map[string]string{
				"app2unit":          "#!/bin/sh\nexit 0\n",
				"xdg-terminal-exec": "#!/bin/sh\nexit 0\n",
			},
			want: "app2unit --",
		},
		{
			name:       "app2unit without xdg-terminal-exec falls through",
			autoDetect: true,
			stubs: map[string]string{
				"app2unit": "#!/bin/sh\nexit 0\n",
			},
			want: "",
		},
		{
			name:       "uwsm active detected",
			autoDetect: true,
			stubs: map[string]string{
				"uwsm": "#!/bin/sh\nexit 0\n",
			},
			want: "uwsm-app --",
		},
		{
			name:       "uwsm inactive falls through",
			autoDetect: true,
			stubs: map[string]string{
				"uwsm": "#!/bin/sh\nexit 1\n",
			},
			want: "",
		},
		{
			name:              "niri detected when XDG_CURRENT_DESKTOP is niri",
			autoDetect:        true,
			xdgCurrentDesktop: "niri",
			stubs: map[string]string{
				"niri": "#!/bin/sh\nexit 0\n",
			},
			want: "niri msg action spawn --",
		},
		{
			name:           "systemd-run detected when SYSTEMD_EXEC_PID is set",
			autoDetect:     true,
			systemdExecPID: "1234",
			stubs: map[string]string{
				"systemd-run": "#!/bin/sh\nexit 0\n",
			},
			want: "systemd-run --user --scope --",
		},
		{
			name:       "fallback empty when no launcher is present",
			autoDetect: true,
			want:       "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			origConfig := elephantConfig
			origPrefix := runPrefix
			t.Cleanup(func() {
				elephantConfig = origConfig
				runPrefix = origPrefix
			})

			binDir := t.TempDir()
			for name, body := range tc.stubs {
				writeStub(binDir, name, body)
			}

			t.Setenv("PATH", binDir)
			t.Setenv("XDG_CURRENT_DESKTOP", tc.xdgCurrentDesktop)
			t.Setenv("SYSTEMD_EXEC_PID", tc.systemdExecPID)

			elephantConfig = &ElephantConfig{
				LaunchPrefix:           tc.launchPrefix,
				AutoDetectLaunchPrefix: tc.autoDetect,
			}
			runPrefix = ""

			InitRunPrefix()

			if got := LaunchPrefix(); got != tc.want {
				t.Fatalf("LaunchPrefix() = %q, want %q", got, tc.want)
			}
		})
	}
}
