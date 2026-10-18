// Package config reads and validates the EVENTS2MQTT_* settings.
//
// It is the only package that reads the environment. It does so through an
// injectable Lookup, so that tests pass plain maps and never touch the
// process environment.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	// Embed the time zone database, so that a host without tzdata works.
	_ "time/tzdata"
)

// Environment variable names.
const (
	EnvConfig       = "EVENTS2MQTT_CONFIG"
	EnvStateFile    = "EVENTS2MQTT_STATE_FILE"
	EnvMQTTHost     = "EVENTS2MQTT_MQTT_HOST"
	EnvMQTTPort     = "EVENTS2MQTT_MQTT_PORT"
	EnvMQTTUsername = "EVENTS2MQTT_MQTT_USERNAME"
	EnvMQTTPassword = "EVENTS2MQTT_MQTT_PASSWORD"
	EnvMQTTClientID = "EVENTS2MQTT_MQTT_CLIENT_ID"
	EnvTimezone     = "EVENTS2MQTT_TIMEZONE"
	EnvLatitude     = "EVENTS2MQTT_LATITUDE"
	EnvLongitude    = "EVENTS2MQTT_LONGITUDE"
	EnvDryRun       = "EVENTS2MQTT_DRY_RUN"
	EnvLogLevel     = "EVENTS2MQTT_LOG_LEVEL"

	// EnvTZ is the standard system time zone variable, used as a fallback
	// when EVENTS2MQTT_TIMEZONE is not set.
	EnvTZ = "TZ"
)

// Defaults.
const (
	DefaultMQTTPort     = 1883
	DefaultMQTTClientID = "events2mqtt"
	DefaultLogLevel     = slog.LevelInfo

	// DefaultLocaltimePath is the system time zone file.
	DefaultLocaltimePath = "/etc/localtime"
)

// redacted replaces a secret in logs.
const redacted = "[redacted]"

// Lookup returns the value of an environment variable and whether it is set.
type Lookup func(name string) (string, bool)

// OSLookup returns the Lookup that reads the process environment.
func OSLookup() Lookup {
	return os.LookupEnv
}

// Needs tells Load which settings the command requires. The time zone and
// the log level are always read; coordinates are parsed whenever set.
type Needs struct {
	// ConfigPath requires EVENTS2MQTT_CONFIG.
	ConfigPath bool
	// StateFile requires EVENTS2MQTT_STATE_FILE.
	StateFile bool
	// MQTT requires the broker settings and reads the dry-run flag.
	MQTT bool
}

// Coordinates is a location for sunrise and sunset computations.
type Coordinates struct {
	Latitude  float64
	Longitude float64
}

// Settings holds the validated settings. Fields a command does not need are
// left at their zero value.
type Settings struct {
	ConfigPath   string
	StateFile    string
	MQTTHost     string
	MQTTPort     int
	MQTTUsername string
	MQTTPassword string
	MQTTClientID string
	// Zone is the effective time zone, never nil after a successful Load.
	Zone *time.Location
	// ZoneName names Zone for display: the IANA name when known, else Local.
	ZoneName string
	// Coordinates is nil when neither coordinate is set.
	Coordinates *Coordinates
	DryRun      bool
	LogLevel    slog.Level
}

// LogValue implements slog.LogValuer. The MQTT password is never logged.
func (s Settings) LogValue() slog.Value {
	password := ""
	if s.MQTTPassword != "" {
		password = redacted
	}
	attrs := []slog.Attr{
		slog.String("config", s.ConfigPath),
		slog.String("state_file", s.StateFile),
		slog.String("mqtt_host", s.MQTTHost),
		slog.Int("mqtt_port", s.MQTTPort),
		slog.String("mqtt_username", s.MQTTUsername),
		slog.String("mqtt_password", password),
		slog.String("mqtt_client_id", s.MQTTClientID),
		slog.String("timezone", s.ZoneName),
	}
	if s.Coordinates != nil {
		attrs = append(attrs,
			slog.Float64("latitude", s.Coordinates.Latitude),
			slog.Float64("longitude", s.Coordinates.Longitude))
	}
	attrs = append(attrs,
		slog.Bool("dry_run", s.DryRun),
		slog.String("log_level", s.LogLevel.String()))
	return slog.GroupValue(attrs...)
}

// Option adjusts how Load resolves settings.
type Option func(*options)

type options struct {
	localtimePath string
}

// WithLocaltimePath replaces /etc/localtime as the system time zone file.
func WithLocaltimePath(path string) Option {
	return func(o *options) { o.localtimePath = path }
}

// Load reads and validates the settings the command needs. All errors are
// reported at once, joined, one line each, prefixed by the variable name.
// An empty variable is treated as unset.
func Load(lookup Lookup, needs Needs, opts ...Option) (Settings, error) {
	o := options{localtimePath: DefaultLocaltimePath}
	for _, opt := range opts {
		opt(&o)
	}
	get := func(name string) (string, bool) {
		v, ok := lookup(name)
		if !ok || v == "" {
			return "", false
		}
		return v, true
	}

	var s Settings
	var errs []error

	zone, zoneName, err := resolveZone(get, o.localtimePath)
	if err != nil {
		errs = append(errs, err)
	}
	s.Zone, s.ZoneName = zone, zoneName

	s.LogLevel = DefaultLogLevel
	if v, ok := get(EnvLogLevel); ok {
		level, err := parseLogLevel(v)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", EnvLogLevel, err))
		} else {
			s.LogLevel = level
		}
	}

	coordinates, coordErrs := parseCoordinates(get)
	s.Coordinates = coordinates
	errs = append(errs, coordErrs...)

	if needs.ConfigPath {
		if v, ok := get(EnvConfig); ok {
			s.ConfigPath = v
		} else {
			errs = append(errs, missing(EnvConfig))
		}
	}

	if needs.StateFile {
		if v, ok := get(EnvStateFile); ok {
			s.StateFile = v
		} else {
			errs = append(errs, missing(EnvStateFile))
		}
	}

	if needs.MQTT {
		errs = append(errs, loadMQTT(get, &s)...)
	}

	if len(errs) > 0 {
		return Settings{}, errors.Join(errs...)
	}
	return s, nil
}

func missing(name string) error {
	return fmt.Errorf("%s: required but not set", name)
}

// loadMQTT reads the broker settings and the dry-run flag.
func loadMQTT(get Lookup, s *Settings) []error {
	var errs []error

	if v, ok := get(EnvMQTTHost); ok {
		s.MQTTHost = v
	} else {
		errs = append(errs, missing(EnvMQTTHost))
	}

	s.MQTTPort = DefaultMQTTPort
	if v, ok := get(EnvMQTTPort); ok {
		port, err := strconv.Atoi(v)
		if err != nil || port < 1 || port > 65535 {
			errs = append(errs, fmt.Errorf("%s: %q is not a port number between 1 and 65535", EnvMQTTPort, v))
		} else {
			s.MQTTPort = port
		}
	}

	s.MQTTUsername, _ = get(EnvMQTTUsername)
	s.MQTTPassword, _ = get(EnvMQTTPassword)

	s.MQTTClientID = DefaultMQTTClientID
	if v, ok := get(EnvMQTTClientID); ok {
		s.MQTTClientID = v
	}

	if v, ok := get(EnvDryRun); ok {
		switch v {
		case "true":
			s.DryRun = true
		case "false":
			s.DryRun = false
		default:
			errs = append(errs, fmt.Errorf("%s: %q is neither true nor false", EnvDryRun, v))
		}
	}

	return errs
}

func parseLogLevel(v string) (slog.Level, error) {
	switch v {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	}
	return 0, fmt.Errorf("%q is not one of debug, info, warn, error", v)
}

// parseCoordinates parses the optional coordinate pair. Setting only one of
// the two is an error.
func parseCoordinates(get Lookup) (*Coordinates, []error) {
	latRaw, latSet := get(EnvLatitude)
	lonRaw, lonSet := get(EnvLongitude)
	if !latSet && !lonSet {
		return nil, nil
	}

	var errs []error
	var c Coordinates
	if latSet {
		lat, err := parseDegrees(latRaw, 90)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", EnvLatitude, err))
		}
		c.Latitude = lat
	} else {
		errs = append(errs, fmt.Errorf("%s: required when %s is set", EnvLatitude, EnvLongitude))
	}
	if lonSet {
		lon, err := parseDegrees(lonRaw, 180)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", EnvLongitude, err))
		}
		c.Longitude = lon
	} else {
		errs = append(errs, fmt.Errorf("%s: required when %s is set", EnvLongitude, EnvLatitude))
	}
	if len(errs) > 0 {
		return nil, errs
	}
	return &c, nil
}

func parseDegrees(v string, limit float64) (float64, error) {
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, fmt.Errorf("%q is not a number", v)
	}
	if f < -limit || f > limit {
		return 0, fmt.Errorf("%v is outside [-%v, %v]", f, limit, limit)
	}
	return f, nil
}

// resolveZone applies the time zone resolution order: EVENTS2MQTT_TIMEZONE,
// then a non-empty TZ, then the system time zone file. It never falls back
// to UTC on its own.
func resolveZone(get Lookup, localtimePath string) (*time.Location, string, error) {
	if name, ok := get(EnvTimezone); ok {
		loc, err := loadNamedZone(name)
		if err != nil {
			return nil, "", fmt.Errorf("%s: %w", EnvTimezone, err)
		}
		return loc, name, nil
	}

	// An empty TZ is treated as unset: Go would read it as UTC.
	if tz, ok := get(EnvTZ); ok {
		name := strings.TrimPrefix(tz, ":")
		loc, err := loadNamedZone(name)
		if err != nil {
			return nil, "", fmt.Errorf("%s: %w (set %s to override)", EnvTZ, err, EnvTimezone)
		}
		return loc, name, nil
	}

	// time.Local is not trusted: it silently becomes UTC when the zone data
	// is missing or invalid. The file is read directly instead.
	data, err := os.ReadFile(localtimePath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, "", fmt.Errorf("%s: not set, and no system time zone is configured (neither %s nor %s)",
			EnvTimezone, EnvTZ, localtimePath)
	}
	if err != nil {
		return nil, "", fmt.Errorf("%s: not set, and the system time zone cannot be read: %w", EnvTimezone, err)
	}
	name := localtimeName(localtimePath)
	loc, err := time.LoadLocationFromTZData(name, data)
	if err != nil {
		return nil, "", fmt.Errorf("%s: not set, and %s is not a valid time zone file: %w",
			EnvTimezone, localtimePath, err)
	}
	return loc, name, nil
}

// loadNamedZone loads an IANA zone by name. "Local" is refused: it would
// hide a missing zone behind a silent UTC fallback.
func loadNamedZone(name string) (*time.Location, error) {
	if name == "" || name == "Local" {
		return nil, fmt.Errorf("unknown time zone %q", name)
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("unknown time zone %q", name)
	}
	return loc, nil
}

// localtimeName names the zone of the system time zone file after the part
// of its resolved symlink target that follows "zoneinfo/", else "Local".
func localtimeName(path string) string {
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "Local"
	}
	target = filepath.ToSlash(target)
	const marker = "zoneinfo/"
	i := strings.LastIndex(target, marker)
	if i < 0 || i+len(marker) == len(target) {
		return "Local"
	}
	return target[i+len(marker):]
}
