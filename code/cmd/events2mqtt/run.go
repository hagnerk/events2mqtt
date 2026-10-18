package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/hagnerk/events2mqtt/code/internal/config"
	"github.com/hagnerk/events2mqtt/code/internal/engine"
	"github.com/hagnerk/events2mqtt/code/internal/logger"
	"github.com/hagnerk/events2mqtt/code/internal/mqtt"
	"github.com/hagnerk/events2mqtt/code/internal/service"
	"github.com/hagnerk/events2mqtt/code/internal/store"
)

// brokerConnectTimeout bounds the wait for the first connection to the broker.
// It is a variable so that a test need not wait for the real value.
var brokerConnectTimeout = mqtt.DefaultConnectTimeout

// shutdownSignals end the service cleanly (AD-10).
var shutdownSignals = []os.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP}

// execRun starts the service (AD-10). Startup order: settings (done by the
// caller), rules, restore, connect, subscribe, then a Reconnect Step, which
// the service takes care of.
func execRun(inv invocation) int {
	ctx, stop := signal.NotifyContext(context.Background(), shutdownSignals...)
	defer stop()
	// Once a signal arrives, give the signals back their default action, so
	// that a second one ends a shutdown that hangs.
	go func() {
		<-ctx.Done()
		stop()
	}()
	return serve(ctx, inv)
}

func serve(ctx context.Context, inv invocation) int {
	s := inv.settings
	base := logger.New(inv.stderr, s.LogLevel)

	inv.log.Info("starting", "version", Version, "dry_run", s.DryRun)
	inv.log.Info("time zone", "zone", s.ZoneName)
	if s.DryRun && s.MQTTClientID == config.DefaultMQTTClientID {
		inv.log.Warn("dry run uses the default MQTT client id, which would disconnect a production instance on the same broker; set EVENTS2MQTT_MQTT_CLIENT_ID",
			"client_id", s.MQTTClientID)
	}

	compiled, err := loadRules(inv)
	if err != nil {
		fmt.Fprintln(inv.stderr, err)
		return exitError
	}

	file := store.New(s.StateFile, s.Zone).WithLogger(logger.Component(base, "store"))
	if !s.DryRun {
		removed, err := file.RemoveStale()
		for _, p := range removed {
			inv.log.Info("removed a stale temporary state file", "path", p)
		}
		if err != nil {
			inv.log.Warn("cannot remove a stale temporary state file", "error", err)
		}
	}
	snap, loadWarns := file.Load()
	state, restoreWarns := engine.Restore(compiled, snap)
	logWarnings(inv, loadWarns)
	logWarnings(inv, restoreWarns)
	if bak := file.BackupPath(); bak != "" && !s.DryRun {
		inv.log.Warn("the state file has an unknown version; it is copied aside before the first save", "backup", bak)
	}
	// An entry dropped by the restore is gone from the next save only if the
	// file is rewritten now.
	dropped := len(restoreWarns) > 0
	for _, w := range loadWarns {
		dropped = dropped || w.Item != store.ItemFile
	}

	client := mqtt.New(mqtt.Config{
		Host:           s.MQTTHost,
		Port:           s.MQTTPort,
		Username:       s.MQTTUsername,
		Password:       s.MQTTPassword,
		ClientID:       s.MQTTClientID,
		DryRun:         s.DryRun,
		ConnectTimeout: brokerConnectTimeout,
		Log:            logger.Component(base, "mqtt"),
	})
	svc := service.New(service.Config{
		Compiled:    compiled,
		State:       state,
		Store:       file,
		Client:      client,
		Clock:       inv.clock,
		Log:         logger.Component(base, "service"),
		DryRun:      s.DryRun,
		SaveAtStart: dropped,
	})
	if err := svc.Run(ctx); err != nil {
		inv.log.Error("the service stopped", "error", err)
		return exitError
	}
	return exitOK
}
