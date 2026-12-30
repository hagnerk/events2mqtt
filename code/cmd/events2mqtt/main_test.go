package main

import (
	"bytes"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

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

func TestCheckValid(t *testing.T) {
	path := writeConfig(t, validConfig)
	r := invoke(t, map[string]string{config.EnvTimezone: "Europe/Paris"}, "check", path)
	want := "configuration OK: 1 inputs, 1 derived states, 0 latches, 1 outputs\n"
	if r.code != exitOK || r.stdout != want || r.stderr != "" {
		t.Errorf("code=%d stdout=%q stderr=%q, want 0, %q and nothing", r.code, r.stdout, r.stderr, want)
	}
}

func TestCheckInvalid(t *testing.T) {
	path := writeConfig(t, invalidConfig)
	r := invoke(t, map[string]string{config.EnvTimezone: "Europe/Paris", config.EnvConfig: path}, "check")
	if r.code != exitError || r.stdout != "" {
		t.Fatalf("code=%d stdout=%q, want 1 and nothing", r.code, r.stdout)
	}
	lines := strings.Split(strings.TrimSpace(r.stderr), "\n")
	want := []string{
		path + `:6: input "x": unknown key "tpe"`,
		path + `:8: derived "y": unknown name zz (expression 1:1)`,
	}
	if !slices.Equal(lines, want) {
		t.Errorf("stderr lines:\n%s\nwant:\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
}

func TestCheckUnreadablePath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.yaml")
	r := invoke(t, map[string]string{config.EnvTimezone: "Europe/Paris"}, "check", path)
	if r.code != exitError || r.stderr != path+": no such file or directory\n" {
		t.Errorf("code=%d stderr=%q", r.code, r.stderr)
	}
}

func TestCheckPathOverridesConfig(t *testing.T) {
	good := writeConfig(t, validConfig)
	bad := writeConfig(t, invalidConfig)
	for _, configEnv := range []string{bad, ""} {
		t.Run("EVENTS2MQTT_CONFIG="+configEnv, func(t *testing.T) {
			env := map[string]string{config.EnvTimezone: "Europe/Paris"}
			if configEnv != "" {
				env[config.EnvConfig] = configEnv
			}
			r := invoke(t, env, "check", good)
			if r.code != exitOK {
				t.Errorf("code=%d stderr=%q, want the argument to be used", r.code, r.stderr)
			}
		})
	}
}

func TestCheckUsesCoordinates(t *testing.T) {
	path := writeConfig(t, "derived:\n  night: sun_below_horizon()\n")
	env := map[string]string{config.EnvTimezone: "Europe/Paris"}
	r := invoke(t, env, "check", path)
	if r.code != exitError || !strings.Contains(r.stderr, "EVENTS2MQTT_LATITUDE and EVENTS2MQTT_LONGITUDE") {
		t.Errorf("code=%d stderr=%q", r.code, r.stderr)
	}
	env[config.EnvLatitude], env[config.EnvLongitude] = "48.5", "7.7"
	if r := invoke(t, env, "check", path); r.code != exitOK {
		t.Errorf("code=%d stderr=%q", r.code, r.stderr)
	}
}

const validConfig = `inputs:
  temp:
    topic: t/1
    field: temp
    type: number
derived:
  cold: temp < 7
outputs:
  heater:
    topic: t/2/set
    states:
      ON: {state: ON}
      OFF: {state: OFF}
    default: OFF
    policies:
      - name: cold
        when: cold
        state: ON
`

const invalidConfig = `inputs:
  x:
    topic: a
    field: b
    type: bool
    tpe: bool
derived:
  y: zz
`

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "rules.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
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

func TestRunInvalidRulesExitsOne(t *testing.T) {
	env := fullEnv()
	env[config.EnvConfig] = writeConfig(t, invalidConfig)
	env[config.EnvStateFile] = filepath.Join(t.TempDir(), "state.json")
	r := invoke(t, env, "run")
	if r.code != exitError || r.stdout != "" {
		t.Fatalf("code=%d stdout=%q, want 1 and nothing", r.code, r.stdout)
	}
	if !strings.Contains(r.stderr, `input "x": unknown key "tpe"`) {
		t.Errorf("stderr = %q", r.stderr)
	}
}

func TestRunMissingSettingsExitsOne(t *testing.T) {
	r := invoke(t, map[string]string{config.EnvTimezone: "Europe/Paris"}, "run")
	if r.code != exitError || !strings.Contains(r.stderr, config.EnvMQTTHost+": required but not set") {
		t.Errorf("code=%d stderr=%q", r.code, r.stderr)
	}
}

// closedPort returns a local port where nothing listens.
func closedPort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
}

func TestRunRefusedBrokerExitsOneAfterStartupSteps(t *testing.T) {
	old := brokerConnectTimeout
	brokerConnectTimeout = 300 * time.Millisecond
	t.Cleanup(func() { brokerConnectTimeout = old })

	dir := t.TempDir()
	state := filepath.Join(dir, "state.json")
	stale := state + ".tmp-12345"
	if err := os.WriteFile(stale, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := fullEnv()
	env[config.EnvConfig] = writeConfig(t, validConfig)
	env[config.EnvStateFile] = state
	env[config.EnvMQTTHost] = "127.0.0.1"
	env[config.EnvMQTTPort] = closedPort(t)
	env[config.EnvMQTTPassword] = "hunter2"
	r := invoke(t, env, "run")
	if r.code != exitError || r.stdout != "" {
		t.Fatalf("code=%d stdout=%q, want 1 and nothing", r.code, r.stdout)
	}
	for _, want := range []string{"time zone", "Europe/Paris", "removed a stale temporary state file", "connect to 127.0.0.1"} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, r.stderr)
		}
	}
	if strings.Contains(r.stderr, "hunter2") {
		t.Error("the password was logged")
	}
	if _, err := os.Stat(stale); err == nil {
		t.Error("the stale temporary file is still there")
	}
	if _, err := os.Stat(state); err == nil {
		t.Error("a failed start wrote the state file")
	}
}

func TestStatusKeepsStaleTemporaryFiles(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "state.json")
	stale := state + ".tmp-1"
	if err := os.WriteFile(stale, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := fullEnv()
	env[config.EnvConfig] = writeConfig(t, validConfig)
	env[config.EnvStateFile] = state
	if r := invoke(t, env, "status"); r.code != exitOK {
		t.Fatalf("status: %d %s", r.code, r.stderr)
	}
	if _, err := os.Stat(stale); err != nil {
		t.Error("status removed a temporary file")
	}
}

func TestDryRunWarnsAboutTheDefaultClientID(t *testing.T) {
	old := brokerConnectTimeout
	brokerConnectTimeout = 100 * time.Millisecond
	t.Cleanup(func() { brokerConnectTimeout = old })

	env := fullEnv()
	env[config.EnvConfig] = writeConfig(t, validConfig)
	env[config.EnvStateFile] = filepath.Join(t.TempDir(), "state.json")
	env[config.EnvMQTTHost] = "127.0.0.1"
	env[config.EnvMQTTPort] = closedPort(t)
	env[config.EnvDryRun] = "true"
	if r := invoke(t, env, "run"); !strings.Contains(r.stderr, "default MQTT client id") {
		t.Errorf("no warning with the default client id:\n%s", r.stderr)
	}
	env[config.EnvMQTTClientID] = "events2mqtt-dry"
	if r := invoke(t, env, "run"); strings.Contains(r.stderr, "default MQTT client id") {
		t.Errorf("warning with a custom client id:\n%s", r.stderr)
	}
}

func TestShutdownSignals(t *testing.T) {
	for _, want := range []os.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP} {
		if !slices.Contains(shutdownSignals, want) {
			t.Errorf("shutdownSignals lacks %v", want)
		}
	}
}

func TestRunRewritesTheStateFileWhenAnEntryWasDropped(t *testing.T) {
	old := brokerConnectTimeout
	brokerConnectTimeout = 300 * time.Millisecond
	t.Cleanup(func() { brokerConnectTimeout = old })

	state := filepath.Join(t.TempDir(), "state.json")
	bad := `{"version":1,"inputs":{},"latches":{},"outputs":{},"since":[5]}`
	if err := os.WriteFile(state, []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}
	env := fullEnv()
	env[config.EnvConfig] = writeConfig(t, validConfig)
	env[config.EnvStateFile] = state
	env[config.EnvMQTTHost] = "127.0.0.1"
	env[config.EnvMQTTPort] = closedPort(t)
	r := invoke(t, env, "run")
	if r.code != exitError {
		t.Fatalf("code=%d, want 1:\n%s", r.code, r.stderr)
	}
	data, err := os.ReadFile(state)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"since": []`) {
		t.Errorf("the rewritten file still has a since entry:\n%s", data)
	}
}
