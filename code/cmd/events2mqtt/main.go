// Command events2mqtt is a declarative MQTT rule engine. This file holds the
// CLI dispatch and the wiring only.
package main

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/hagnerk/events2mqtt/code/internal/clock"
	"github.com/hagnerk/events2mqtt/code/internal/config"
	"github.com/hagnerk/events2mqtt/code/internal/engine"
	"github.com/hagnerk/events2mqtt/code/internal/logger"
	"github.com/hagnerk/events2mqtt/code/internal/rules"
	"github.com/hagnerk/events2mqtt/code/internal/store"
)

// Version is set at build time with -ldflags "-X main.Version=...".
var Version = "dev"

// Exit codes.
const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

// command describes one CLI command.
type command struct {
	// parse validates the arguments and returns the settings the command
	// needs, plus the config path given on the command line, if any.
	parse func(args []string) (needs config.Needs, configPath string, err error)
	// exec runs the command with validated settings.
	exec func(inv invocation) int
}

// invocation is what a command runs with.
type invocation struct {
	name     string
	args     []string
	settings config.Settings
	stdout   io.Writer
	stderr   io.Writer
	log      *slog.Logger
	clock    clock.Clock
}

var commands = map[string]command{
	"run": {
		parse: func(args []string) (config.Needs, string, error) {
			return config.Needs{ConfigPath: true, StateFile: true, MQTT: true}, "", arity(args, 0, 0)
		},
		exec: notImplemented,
	},
	"check": {
		parse: func(args []string) (config.Needs, string, error) {
			if err := arity(args, 0, 1); err != nil {
				return config.Needs{}, "", err
			}
			if len(args) == 1 {
				return config.Needs{}, args[0], nil
			}
			return config.Needs{ConfigPath: true}, "", nil
		},
		exec: execCheck,
	},
	"status": {
		parse: func(args []string) (config.Needs, string, error) {
			return config.Needs{ConfigPath: true, StateFile: true}, "", arity(args, 0, 0)
		},
		exec: execStatus,
	},
	"explain": {
		parse: func(args []string) (config.Needs, string, error) {
			return config.Needs{ConfigPath: true, StateFile: true}, "", arity(args, 1, 1)
		},
		exec: execExplain,
	},
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, config.OSLookup()))
}

// run executes the command line args with the real clock.
func run(args []string, stdout, stderr io.Writer, lookup config.Lookup, opts ...config.Option) int {
	return runWith(clock.Real(), args, stdout, stderr, lookup, opts...)
}

// runWith executes the command line args (without the program name) and returns
// the exit code. Logs and errors go to stderr, command output to stdout.
func runWith(clk clock.Clock, args []string, stdout, stderr io.Writer, lookup config.Lookup, opts ...config.Option) int {
	if len(args) == 0 {
		printUsage(stdout)
		return exitOK
	}
	name, rest := args[0], args[1:]
	switch name {
	case "help", "-h", "--help":
		if len(rest) > 0 {
			return usageError(stderr, fmt.Errorf("%s takes no arguments", name))
		}
		printUsage(stdout)
		return exitOK
	}

	cmd, ok := commands[name]
	if !ok {
		return usageError(stderr, fmt.Errorf("unknown command %q", name))
	}
	needs, configPath, err := cmd.parse(rest)
	if err != nil {
		return usageError(stderr, fmt.Errorf("%s: %w", name, err))
	}

	settings, err := config.Load(lookup, needs, opts...)
	if err != nil {
		fmt.Fprintf(stderr, "events2mqtt %s: invalid settings:\n%v\n", name, err)
		return exitError
	}
	if configPath != "" {
		settings.ConfigPath = configPath
	}

	log := logger.Component(logger.New(stderr, settings.LogLevel), "main")
	log.Debug("settings loaded", "command", name, "settings", settings)

	return cmd.exec(invocation{
		name:     name,
		args:     rest,
		settings: settings,
		stdout:   stdout,
		stderr:   stderr,
		log:      log,
		clock:    clk,
	})
}

// arity checks the argument count and refuses flags and empty arguments.
func arity(args []string, lowest, highest int) error {
	for _, a := range args {
		if a == "" {
			return fmt.Errorf("empty argument")
		}
		if strings.HasPrefix(a, "-") {
			return fmt.Errorf("unknown flag %q", a)
		}
	}
	if len(args) >= lowest && len(args) <= highest {
		return nil
	}
	if lowest == highest {
		return fmt.Errorf("expected %d argument(s), got %d", lowest, len(args))
	}
	return fmt.Errorf("expected %d to %d argument(s), got %d", lowest, highest, len(args))
}

// notImplemented stands in for a command until its story lands.
func notImplemented(inv invocation) int {
	inv.log.Error("not implemented yet", "command", inv.name)
	return exitError
}

func usageError(stderr io.Writer, err error) int {
	fmt.Fprintf(stderr, "events2mqtt: %v\n\n", err)
	printUsage(stderr)
	return exitUsage
}

func printUsage(w io.Writer) {
	fmt.Fprintf(w, `events2mqtt %s - declarative MQTT rule engine

Usage:
  events2mqtt <command> [argument]

Commands:
  run               Start the service.
  check [path]      Validate the rule configuration. The path overrides
                    EVENTS2MQTT_CONFIG.
  status            Show every input, latch, output and derived state.
  explain <output>  Show how each policy of an output evaluates.
  help              Show this help.

Settings come from EVENTS2MQTT_* environment variables (see README.md).

Exit codes: 0 success, 1 validation or runtime error, 2 usage error.
`, Version)
}

// execCheck validates the rule configuration. A valid one prints a summary on
// stdout; every problem of an invalid one goes to stderr, one per line.
func execCheck(inv invocation) int {
	compiled, err := loadRules(inv)
	if err != nil {
		fmt.Fprintln(inv.stderr, err)
		return exitError
	}
	fmt.Fprintf(inv.stdout, "configuration OK: %d inputs, %d derived states, %d latches, %d outputs\n",
		len(compiled.Inputs()), len(compiled.Derived()), len(compiled.Latches()), len(compiled.Outputs()))
	return exitOK
}

// loadRules compiles the rule configuration with the effective settings.
func loadRules(inv invocation) (*engine.Compiled, error) {
	var coordinates *engine.Coordinates
	if c := inv.settings.Coordinates; c != nil {
		coordinates = &engine.Coordinates{Latitude: c.Latitude, Longitude: c.Longitude}
	}
	return rules.Load(inv.settings.ConfigPath, inv.settings.Zone, coordinates)
}

// newView prepares status and explain: it loads the rules and opens the state
// file read-only. On failure it prints the error and returns false.
func newView(inv invocation) (view, bool) {
	compiled, err := loadRules(inv)
	if err != nil {
		fmt.Fprintln(inv.stderr, err)
		return view{}, false
	}
	return view{
		compiled: compiled,
		store:    store.New(inv.settings.StateFile, inv.settings.Zone),
		clock:    inv.clock,
		zone:     inv.settings.Zone,
		zoneName: inv.settings.ZoneName,
	}, true
}

// logWarnings reports the warnings of a restore on stderr.
func logWarnings(inv invocation, warns []engine.Warning) {
	for _, w := range warns {
		inv.log.Warn(w.Message, "item", w.Item)
	}
}

// execStatus shows the whole network from the state file (CAP-14).
func execStatus(inv invocation) int {
	v, ok := newView(inv)
	if !ok {
		return exitError
	}
	logWarnings(inv, v.status(inv.stdout))
	return exitOK
}

// execExplain shows how each policy of one output evaluates (CAP-8).
func execExplain(inv invocation) int {
	v, ok := newView(inv)
	if !ok {
		return exitError
	}
	warns, err := v.explain(inv.stdout, inv.args[0])
	if err != nil {
		fmt.Fprintf(inv.stderr, "events2mqtt explain: %v\n", err)
		return exitError
	}
	logWarnings(inv, warns)
	return exitOK
}
