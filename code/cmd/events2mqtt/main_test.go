package main

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hagnerk/events2mqtt/code/internal/config"
)

type result struct {
	code   int
	stdout string
	stderr string
}

// invoke runs the CLI with env as the environment and no system time zone
// file.
func invoke(t *testing.T, env map[string]string, args ...string) result {
	t.Helper()
	var stdout, stderr bytes.Buffer
	lookup := func(name string) (string, bool) {
		v, ok := env[name]
		return v, ok
	}
	code := run(args, &stdout, &stderr, lookup,
		config.WithLocaltimePath(filepath.Join(t.TempDir(), "missing")))
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func fullEnv() map[string]string {
	return map[string]string{
		config.EnvTimezone:  "Europe/Paris",
		config.EnvConfig:    "/etc/events2mqtt/conf.d",
		config.EnvStateFile: "/var/lib/events2mqtt/state.json",
		config.EnvMQTTHost:  "broker",
	}
}

const usageMarker = "Usage:\n  events2mqtt <command>"

func TestHelp(t *testing.T) {
	for _, args := range [][]string{nil, {"help"}, {"-h"}, {"--help"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			// No settings at all: help never reads them.
			r := invoke(t, nil, args...)
			if r.code != exitOK {
				t.Errorf("exit code = %d, want 0", r.code)
			}
			if !strings.Contains(r.stdout, usageMarker) {
				t.Errorf("stdout has no usage: %q", r.stdout)
			}
			if r.stderr != "" {
				t.Errorf("stderr = %q, want empty", r.stderr)
			}
		})
	}
}

func TestUsageErrors(t *testing.T) {
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"foo"}, `unknown command "foo"`},
		{[]string{"run", "x"}, "run: expected 0 argument(s), got 1"},
		{[]string{"status", "x"}, "status: expected 0 argument(s), got 1"},
		{[]string{"explain"}, "explain: expected 1 argument(s), got 0"},
		{[]string{"explain", "a", "b"}, "explain: expected 1 argument(s), got 2"},
		{[]string{"check", "a", "b"}, "check: expected 0 to 1 argument(s), got 2"},
		{[]string{"run", "--dry-run"}, `run: unknown flag "--dry-run"`},
		{[]string{"help", "run"}, "help takes no arguments"},
		{[]string{"check", ""}, "check: empty argument"},
		{[]string{"explain", ""}, "explain: empty argument"},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			r := invoke(t, fullEnv(), tt.args...)
			if r.code != exitUsage {
				t.Errorf("exit code = %d, want 2", r.code)
			}
			if !strings.Contains(r.stderr, tt.want) || !strings.Contains(r.stderr, usageMarker) {
				t.Errorf("stderr = %q, want %q and the usage", r.stderr, tt.want)
			}
			if r.stdout != "" {
				t.Errorf("stdout = %q, want empty", r.stdout)
			}
		})
	}
}

func TestSettingsErrors(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		args []string
		want []string
	}{
		{
			"run without broker host",
			map[string]string{config.EnvTimezone: "Europe/Paris", config.EnvConfig: "c", config.EnvStateFile: "s"},
			[]string{"run"},
			[]string{config.EnvMQTTHost + ": required"},
		},
		{
			"run with nothing set",
			map[string]string{config.EnvTimezone: "Europe/Paris"},
			[]string{"run"},
			[]string{config.EnvConfig + ": required", config.EnvStateFile + ": required", config.EnvMQTTHost + ": required"},
		},
		{
			"invalid values all at once",
			map[string]string{
				config.EnvTimezone: "Mars/Base", config.EnvConfig: "c", config.EnvStateFile: "s", config.EnvMQTTHost: "h",
				config.EnvMQTTPort: "70000", config.EnvLatitude: "91", config.EnvLogLevel: "verbose", config.EnvDryRun: "maybe",
			},
			[]string{"run"},
			[]string{
				config.EnvTimezone + ": ", config.EnvLogLevel + ": ", config.EnvLatitude + ": ",
				config.EnvLongitude + ": ", config.EnvMQTTPort + ": ", config.EnvDryRun + ": ",
			},
		},
		{
			"no zone at all",
			map[string]string{config.EnvConfig: "c", config.EnvTZ: ""},
			[]string{"check"},
			[]string{config.EnvTimezone + ": not set"},
		},
		{
			"check without config",
			map[string]string{config.EnvTimezone: "Europe/Paris"},
			[]string{"check"},
			[]string{config.EnvConfig + ": required"},
		},
		{
			"explain without state file",
			map[string]string{config.EnvTimezone: "Europe/Paris", config.EnvConfig: "c"},
			[]string{"explain", "boiler"},
			[]string{config.EnvStateFile + ": required"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := invoke(t, tt.env, tt.args...)
			if r.code != exitError {
				t.Errorf("exit code = %d, want 1", r.code)
			}
			if r.stdout != "" {
				t.Errorf("stdout = %q, want empty", r.stdout)
			}
			lines := strings.Split(strings.TrimSpace(r.stderr), "\n")
			if len(lines) != len(tt.want)+1 {
				t.Fatalf("stderr has %d lines, want a header and %d errors:\n%s", len(lines), len(tt.want), r.stderr)
			}
			for i, want := range tt.want {
				if !strings.HasPrefix(lines[i+1], want) {
					t.Errorf("error line %d = %q, want prefix %q", i, lines[i+1], want)
				}
			}
		})
	}
}

func TestNotImplemented(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		args []string
	}{
		{"run", fullEnv(), []string{"run"}},
		{"check", fullEnv(), []string{"check"}},
		{"check path without config", map[string]string{config.EnvTimezone: "Europe/Paris"}, []string{"check", "rules.yaml"}},
		{"status", fullEnv(), []string{"status"}},
		{"explain", fullEnv(), []string{"explain", "boiler"}},
		// MQTT settings are read by run only.
		{"status ignores broker settings", map[string]string{
			config.EnvTimezone: "Europe/Paris", config.EnvConfig: "c", config.EnvStateFile: "s",
			config.EnvMQTTPort: "abc", config.EnvDryRun: "maybe",
		}, []string{"status"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := invoke(t, tt.env, tt.args...)
			if r.code != exitError {
				t.Errorf("exit code = %d, want 1", r.code)
			}
			if !strings.Contains(r.stderr, "not implemented yet") || !strings.Contains(r.stderr, "component=main") {
				t.Errorf("stderr = %q", r.stderr)
			}
			if r.stdout != "" {
				t.Errorf("stdout = %q, want empty", r.stdout)
			}
		})
	}
}

func TestCheckPathOverridesConfig(t *testing.T) {
	for _, configEnv := range []string{"other.yaml", ""} {
		t.Run("EVENTS2MQTT_CONFIG="+configEnv, func(t *testing.T) {
			env := map[string]string{
				config.EnvTimezone: "Europe/Paris",
				config.EnvLogLevel: "debug",
			}
			if configEnv != "" {
				env[config.EnvConfig] = configEnv
			}
			r := invoke(t, env, "check", "rules.yaml")
			if !strings.Contains(r.stderr, "settings.config=rules.yaml") {
				t.Errorf("stderr = %q, want settings.config=rules.yaml", r.stderr)
			}
		})
	}
}

// The binary must embed the time zone database: tests resolve zones from the
// host's zoneinfo and would not notice its absence.
func TestBinaryEmbedsTZData(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go not on PATH")
	}
	out, err := exec.Command(goBin, "list", "-deps", ".").Output()
	if err != nil {
		t.Fatalf("go list -deps: %v", err)
	}
	if !slices.Contains(strings.Fields(string(out)), "time/tzdata") {
		t.Error("time/tzdata is not a dependency of the binary")
	}
}

func TestPasswordNeverLogged(t *testing.T) {
	env := fullEnv()
	env[config.EnvMQTTPassword] = "hunter2-secret"
	env[config.EnvLogLevel] = "debug"
	r := invoke(t, env, "run")
	if !strings.Contains(r.stderr, "settings loaded") {
		t.Fatalf("settings not logged at debug level: %q", r.stderr)
	}
	if strings.Contains(r.stderr, "hunter2-secret") {
		t.Errorf("password leaked: %q", r.stderr)
	}
}
