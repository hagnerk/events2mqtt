package config

import (
	"bytes"
	"encoding/binary"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// mapLookup turns a map into a Lookup.
func mapLookup(env map[string]string) Lookup {
	return func(name string) (string, bool) {
		v, ok := env[name]
		return v, ok
	}
}

// noLocaltime points the system time zone file at a path that does not exist.
func noLocaltime(t *testing.T) Option {
	t.Helper()
	return WithLocaltimePath(filepath.Join(t.TempDir(), "missing"))
}

// tzif builds a minimal TZif (version 1) file with one zone type and no
// transitions.
func tzif(t *testing.T, offsetSeconds int32, abbrev string) []byte {
	t.Helper()
	var b bytes.Buffer
	b.WriteString("TZif")
	b.WriteByte(0)
	b.Write(make([]byte, 15))
	// isutcnt, isstdcnt, leapcnt, timecnt, typecnt, charcnt
	for _, n := range []uint32{0, 0, 0, 0, 1, uint32(len(abbrev) + 1)} {
		_ = binary.Write(&b, binary.BigEndian, n)
	}
	_ = binary.Write(&b, binary.BigEndian, offsetSeconds)
	b.WriteByte(0) // isdst
	b.WriteByte(0) // abbreviation index
	b.WriteString(abbrev)
	b.WriteByte(0)
	return b.Bytes()
}

func baseEnv() map[string]string {
	return map[string]string{EnvTimezone: "Europe/Paris"}
}

var runNeeds = Needs{ConfigPath: true, StateFile: true, MQTT: true}

func runEnv() map[string]string {
	env := baseEnv()
	env[EnvConfig] = "/etc/events2mqtt/conf.d"
	env[EnvStateFile] = "/var/lib/events2mqtt/state.json"
	env[EnvMQTTHost] = "broker"
	return env
}

func TestLoadDefaults(t *testing.T) {
	s, err := Load(mapLookup(runEnv()), runNeeds, noLocaltime(t))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if s.MQTTPort != 1883 {
		t.Errorf("port = %d, want 1883", s.MQTTPort)
	}
	if s.MQTTClientID != "events2mqtt" {
		t.Errorf("client id = %q, want events2mqtt", s.MQTTClientID)
	}
	if s.DryRun {
		t.Error("dry-run = true, want false")
	}
	if s.LogLevel != slog.LevelInfo {
		t.Errorf("log level = %v, want info", s.LogLevel)
	}
	if s.Coordinates != nil {
		t.Errorf("coordinates = %+v, want nil", s.Coordinates)
	}
	if s.ZoneName != "Europe/Paris" || s.Zone.String() != "Europe/Paris" {
		t.Errorf("zone = %q / %v, want Europe/Paris", s.ZoneName, s.Zone)
	}
	if s.ConfigPath != "/etc/events2mqtt/conf.d" || s.StateFile != "/var/lib/events2mqtt/state.json" || s.MQTTHost != "broker" {
		t.Errorf("unexpected paths or host: %+v", s)
	}
}

func TestLoadAllValues(t *testing.T) {
	env := runEnv()
	env[EnvMQTTPort] = "8883"
	env[EnvMQTTUsername] = "user"
	env[EnvMQTTPassword] = "secret"
	env[EnvMQTTClientID] = "events2mqtt-dry"
	env[EnvLatitude] = "48.58"
	env[EnvLongitude] = "-7.75"
	env[EnvDryRun] = "true"
	env[EnvLogLevel] = "debug"
	s, err := Load(mapLookup(env), runNeeds, noLocaltime(t))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := Coordinates{Latitude: 48.58, Longitude: -7.75}
	if s.Coordinates == nil || *s.Coordinates != want {
		t.Errorf("coordinates = %+v, want %+v", s.Coordinates, want)
	}
	if s.MQTTPort != 8883 || s.MQTTUsername != "user" || s.MQTTPassword != "secret" ||
		s.MQTTClientID != "events2mqtt-dry" || !s.DryRun || s.LogLevel != slog.LevelDebug {
		t.Errorf("unexpected settings: %+v", s)
	}
}

func TestLoadNeeds(t *testing.T) {
	tests := []struct {
		name    string
		needs   Needs
		wantErr []string
	}{
		{"nothing needed", Needs{}, nil},
		{"config path", Needs{ConfigPath: true}, []string{EnvConfig + ": required"}},
		{"state file", Needs{StateFile: true}, []string{EnvStateFile + ": required"}},
		{"mqtt", Needs{MQTT: true}, []string{EnvMQTTHost + ": required"}},
		{"run", runNeeds, []string{EnvConfig + ": required", EnvStateFile + ": required", EnvMQTTHost + ": required"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(mapLookup(baseEnv()), tt.needs, noLocaltime(t))
			assertErrorLines(t, err, tt.wantErr)
		})
	}
}

func TestLoadIgnoresUnneededInvalidValues(t *testing.T) {
	env := baseEnv()
	env[EnvMQTTPort] = "abc"
	env[EnvDryRun] = "maybe"
	if _, err := Load(mapLookup(env), Needs{ConfigPath: false}, noLocaltime(t)); err != nil {
		t.Fatalf("Load: %v", err)
	}
}

func TestLoadEmptyIsUnset(t *testing.T) {
	env := runEnv()
	env[EnvMQTTHost] = ""
	env[EnvMQTTPort] = ""
	_, err := Load(mapLookup(env), runNeeds, noLocaltime(t))
	assertErrorLines(t, err, []string{EnvMQTTHost + ": required"})
}

func TestLoadInvalidValues(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		wantErr []string
	}{
		{"port abc", map[string]string{EnvMQTTPort: "abc"}, []string{EnvMQTTPort + ": "}},
		{"port 0", map[string]string{EnvMQTTPort: "0"}, []string{EnvMQTTPort + ": "}},
		{"port 70000", map[string]string{EnvMQTTPort: "70000"}, []string{EnvMQTTPort + ": "}},
		{"latitude x", map[string]string{EnvLatitude: "x", EnvLongitude: "7"}, []string{EnvLatitude + ": "}},
		{"latitude 91", map[string]string{EnvLatitude: "91", EnvLongitude: "7"}, []string{EnvLatitude + ": "}},
		{"latitude NaN", map[string]string{EnvLatitude: "NaN", EnvLongitude: "7"}, []string{EnvLatitude + ": "}},
		{"longitude 181", map[string]string{EnvLatitude: "48", EnvLongitude: "181"}, []string{EnvLongitude + ": "}},
		{"latitude only", map[string]string{EnvLatitude: "48"}, []string{EnvLongitude + ": required when"}},
		{"longitude only", map[string]string{EnvLongitude: "7"}, []string{EnvLatitude + ": required when"}},
		{"log level verbose", map[string]string{EnvLogLevel: "verbose"}, []string{EnvLogLevel + ": "}},
		{"dry-run maybe", map[string]string{EnvDryRun: "maybe"}, []string{EnvDryRun + ": "}},
		{"zone Mars/Base", map[string]string{EnvTimezone: "Mars/Base"}, []string{EnvTimezone + ": unknown time zone"}},
		{"zone Local", map[string]string{EnvTimezone: "Local"}, []string{EnvTimezone + ": unknown time zone"}},
		{
			"all at once",
			map[string]string{
				EnvTimezone: "Mars/Base", EnvLogLevel: "verbose", EnvLatitude: "x",
				EnvMQTTPort: "abc", EnvDryRun: "maybe",
			},
			[]string{
				EnvTimezone + ": ", EnvLogLevel + ": ", EnvLatitude + ": ", EnvLongitude + ": ",
				EnvMQTTPort + ": ", EnvDryRun + ": ",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := runEnv()
			for k, v := range tt.env {
				env[k] = v
			}
			_, err := Load(mapLookup(env), runNeeds, noLocaltime(t))
			assertErrorLines(t, err, tt.wantErr)
		})
	}
}

// Coordinates are parsed for every command, not only run.
func TestLoadCoordinatesAlwaysParsed(t *testing.T) {
	env := baseEnv()
	env[EnvLatitude] = "91"
	env[EnvLongitude] = "7"
	_, err := Load(mapLookup(env), Needs{}, noLocaltime(t))
	assertErrorLines(t, err, []string{EnvLatitude + ": "})
}

func TestResolveZone(t *testing.T) {
	dir := t.TempDir()

	// A symlink into a zoneinfo tree is named after its target.
	zoneFile := filepath.Join(dir, "usr", "share", "zoneinfo", "Europe", "Paris")
	if err := os.MkdirAll(filepath.Dir(zoneFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(zoneFile, tzif(t, 3600, "CET"), 0o644); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(dir, "localtime-link")
	if err := os.Symlink(zoneFile, linked); err != nil {
		t.Fatal(err)
	}

	// A plain file is named Local.
	plain := filepath.Join(dir, "localtime-plain")
	if err := os.WriteFile(plain, tzif(t, -18000, "EST"), 0o644); err != nil {
		t.Fatal(err)
	}

	invalid := filepath.Join(dir, "localtime-invalid")
	if err := os.WriteFile(invalid, []byte("not a zone"), 0o644); err != nil {
		t.Fatal(err)
	}

	missing := filepath.Join(dir, "missing")

	tests := []struct {
		name       string
		env        map[string]string
		localtime  string
		wantName   string
		wantOffset int
		wantErr    string
	}{
		{"timezone wins over TZ", map[string]string{EnvTimezone: "Asia/Tokyo", EnvTZ: "Europe/Paris"}, linked, "Asia/Tokyo", 9 * 3600, ""},
		{"timezone UTC is explicit", map[string]string{EnvTimezone: "UTC"}, missing, "UTC", 0, ""},
		{"unknown timezone refused", map[string]string{EnvTimezone: "Mars/Base", EnvTZ: "Europe/Paris"}, linked, "", 0, EnvTimezone + ": unknown time zone"},
		{"empty timezone is unset", map[string]string{EnvTimezone: "", EnvTZ: "Asia/Tokyo"}, missing, "Asia/Tokyo", 9 * 3600, ""},
		{"TZ wins over localtime", map[string]string{EnvTZ: "Asia/Tokyo"}, linked, "Asia/Tokyo", 9 * 3600, ""},
		{"TZ leading colon stripped", map[string]string{EnvTZ: ":Asia/Tokyo"}, missing, "Asia/Tokyo", 9 * 3600, ""},
		{"unknown TZ refused", map[string]string{EnvTZ: "Mars/Base"}, linked, "", 0, EnvTZ + ": unknown time zone"},
		{"TZ colon only refused", map[string]string{EnvTZ: ":"}, linked, "", 0, EnvTZ + ": unknown time zone"},
		{"empty TZ is unset", map[string]string{EnvTZ: ""}, linked, "Europe/Paris", 3600, ""},
		{"localtime symlink", nil, linked, "Europe/Paris", 3600, ""},
		{"localtime plain file", nil, plain, "Local", -18000, ""},
		{"localtime invalid", nil, invalid, "", 0, EnvTimezone + ": not set, and " + invalid + " is not a valid time zone file"},
		{"no zone at all", map[string]string{EnvTZ: ""}, missing, "", 0, EnvTimezone + ": not set, and no system time zone is configured"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, err := Load(mapLookup(tt.env), Needs{}, WithLocaltimePath(tt.localtime))
			if tt.wantErr != "" {
				assertErrorLines(t, err, []string{tt.wantErr})
				return
			}
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if s.ZoneName != tt.wantName {
				t.Errorf("zone name = %q, want %q", s.ZoneName, tt.wantName)
			}
			_, offset := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC).In(s.Zone).Zone()
			if offset != tt.wantOffset {
				t.Errorf("offset = %d, want %d", offset, tt.wantOffset)
			}
		})
	}
}

func TestLogValueRedactsPassword(t *testing.T) {
	env := runEnv()
	env[EnvMQTTUsername] = "user"
	env[EnvMQTTPassword] = "hunter2-secret"
	s, err := Load(mapLookup(env), runNeeds, noLocaltime(t))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	var buf bytes.Buffer
	slog.New(slog.NewTextHandler(&buf, nil)).Info("settings", "settings", s)
	out := buf.String()
	if strings.Contains(out, "hunter2-secret") {
		t.Errorf("password leaked into logs: %s", out)
	}
	for _, want := range []string{"settings.mqtt_password=" + redacted, "settings.mqtt_username=user", "settings.timezone=Europe/Paris"} {
		if !strings.Contains(out, want) {
			t.Errorf("log %q does not contain %q", out, want)
		}
	}
}

// assertErrorLines checks that err has exactly one line per expected prefix,
// in order.
func assertErrorLines(t *testing.T, err error, wantPrefixes []string) {
	t.Helper()
	if len(wantPrefixes) == 0 {
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		return
	}
	if err == nil {
		t.Fatalf("expected errors %q, got none", wantPrefixes)
	}
	lines := strings.Split(err.Error(), "\n")
	if len(lines) != len(wantPrefixes) {
		t.Fatalf("got %d error lines, want %d:\n%v", len(lines), len(wantPrefixes), err)
	}
	for i, want := range wantPrefixes {
		if !strings.HasPrefix(lines[i], want) {
			t.Errorf("error line %d = %q, want prefix %q", i, lines[i], want)
		}
	}
}
