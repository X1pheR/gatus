package watchdog

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/TwiN/gatus/v5/config"
	"github.com/TwiN/gatus/v5/config/endpoint"
	"github.com/TwiN/gatus/v5/metrics"
	"github.com/TwiN/gatus/v5/storage/store"
	"github.com/TwiN/gatus/v5/storage/store/common"
	"github.com/TwiN/gatus/v5/storage/store/common/paging"
	"github.com/TwiN/logr"
)

const missedHeartbeatPrefix = "heartbeat: no update received within "

// A watchdog miss means the producer had already exceeded its interval.
func isWatchdogHeartbeatMiss(result *endpoint.Result) bool {
	if result.Success || len(result.Errors) != 1 {
		return false
	}
	duration, ok := strings.CutPrefix(result.Errors[0], missedHeartbeatPrefix)
	if !ok {
		return false
	}
	_, err := time.ParseDuration(duration)
	return err == nil
}

func latestHeartbeatResult(key string) (*endpoint.Result, error) {
	status, err := store.Get().GetEndpointStatusByKey(key, paging.NewEndpointStatusParams().WithResults(1, 1))
	if errors.Is(err, common.ErrEndpointNotFound) {
		return nil, nil
	}
	if err != nil || status == nil || len(status.Results) == 0 {
		return nil, err
	}
	return status.Results[len(status.Results)-1], nil
}

func monitorExternalEndpointHeartbeat(ee *endpoint.ExternalEndpoint, cfg *config.Config, extraLabels []string, ctx context.Context) {
	// Calculate how long until the heartbeat deadline based on the last push stored in the DB.
	// This ensures that a restart doesn't reset the clock — if a push was already overdue, we
	// fire immediately rather than waiting a full interval from now.
	initialDelay := ee.Heartbeat.Interval
	if last, err := latestHeartbeatResult(ee.Key()); err == nil && last != nil {
		if isWatchdogHeartbeatMiss(last) {
			initialDelay = 0
		} else {
			initialDelay = max(0, time.Until(last.Timestamp.Add(ee.Heartbeat.Interval)))
		}
	}
	// Only the first wait uses the persisted deadline. Start the regular
	// ticker before executing the first check, so slow evaluation or alert
	// delivery does not stretch every subsequent interval.
	timer := time.NewTimer(initialDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return
	case <-timer.C:
	}
	if ctx.Err() != nil {
		return
	}
	ticker := time.NewTicker(ee.Heartbeat.Interval)
	defer ticker.Stop()
	executeExternalEndpointHeartbeat(ee, cfg, extraLabels)
	for {
		select {
		case <-ctx.Done():
			logr.Warnf("[watchdog.monitorExternalEndpointHeartbeat] Canceling current execution of group=%s; endpoint=%s; key=%s", ee.Group, ee.Name, ee.Key())
			return
		case <-ticker.C:
			executeExternalEndpointHeartbeat(ee, cfg, extraLabels)
		}
	}
}

func executeExternalEndpointHeartbeat(ee *endpoint.ExternalEndpoint, cfg *config.Config, extraLabels []string) {
	// Acquire semaphore to limit concurrent external endpoint monitoring
	if err := monitoringSemaphore.Acquire(ctx, 1); err != nil {
		// Only fails if context is cancelled (during shutdown)
		logr.Debugf("[watchdog.executeExternalEndpointHeartbeat] Context cancelled, skipping execution: %s", err.Error())
		return
	}
	defer monitoringSemaphore.Release(1)
	// If there's a connectivity checker configured, check if Gatus has internet connectivity
	if cfg.Connectivity != nil && cfg.Connectivity.Checker != nil && !cfg.Connectivity.Checker.IsConnected() {
		logr.Infof("[watchdog.monitorExternalEndpointHeartbeat] No connectivity; skipping execution")
		return
	}
	logr.Debugf("[watchdog.monitorExternalEndpointHeartbeat] Checking heartbeat for group=%s; endpoint=%s; key=%s", ee.Group, ee.Name, ee.Key())
	convertedEndpoint := ee.ToEndpoint()
	last, err := latestHeartbeatResult(ee.Key())
	if err != nil {
		logr.Errorf("[watchdog.monitorExternalEndpointHeartbeat] Failed to check if endpoint has received a result within the heartbeat interval: %s", err.Error())
		return
	}
	if last != nil && !isWatchdogHeartbeatMiss(last) && last.Timestamp.After(time.Now().Add(-ee.Heartbeat.Interval)) {
		// If we received a result within the heartbeat interval, we don't want to create a successful result, so we
		// skip the rest. We don't have to worry about alerting or metrics, because if the previous heartbeat failed
		// while this one succeeds, it implies that there was a new result pushed, and that result being pushed
		// should've resolved the alert.
		logr.Infof("[watchdog.monitorExternalEndpointHeartbeat] Checked heartbeat for group=%s; endpoint=%s; key=%s; success=%v; errors=%d", ee.Group, ee.Name, ee.Key(), true, 0)
		return
	}
	// All code after this point assumes the heartbeat failed
	result := &endpoint.Result{
		Timestamp: time.Now(),
		Success:   false,
		Errors:    []string{missedHeartbeatPrefix + ee.Heartbeat.Interval.String()},
	}
	if cfg.Metrics {
		metrics.PublishMetricsForEndpoint(convertedEndpoint, result, extraLabels)
	}
	UpdateEndpointStatus(convertedEndpoint, result)
	logr.Infof("[watchdog.monitorExternalEndpointHeartbeat] Checked heartbeat for group=%s; endpoint=%s; key=%s; success=%v; errors=%d; duration=%s", ee.Group, ee.Name, ee.Key(), result.Success, len(result.Errors), result.Duration.Round(time.Millisecond))
	inEndpointMaintenanceWindow := false
	for _, maintenanceWindow := range ee.MaintenanceWindows {
		if maintenanceWindow.IsUnderMaintenance() {
			logr.Debug("[watchdog.monitorExternalEndpointHeartbeat] Under endpoint maintenance window")
			inEndpointMaintenanceWindow = true
		}
	}
	if !cfg.Maintenance.IsUnderMaintenance() && !inEndpointMaintenanceWindow {
		HandleAlerting(convertedEndpoint, result, cfg.Alerting)
		// Sync the failure/success counters and the reminder clock back to
		// the external endpoint; alert Triggered flags already stick because
		// ToEndpoint shares the Alerts slice, but LastReminderSent lives on
		// the converted copy and would otherwise reset to zero on every
		// heartbeat tick, re-sending the alert and ignoring
		// minimum-reminder-interval (#1765).
		ee.NumberOfSuccessesInARow = convertedEndpoint.NumberOfSuccessesInARow
		ee.NumberOfFailuresInARow = convertedEndpoint.NumberOfFailuresInARow
		ee.LastReminderSent = convertedEndpoint.LastReminderSent
	} else {
		logr.Debug("[watchdog.monitorExternalEndpointHeartbeat] Not handling alerting because currently in the maintenance window")
	}
	logr.Debugf("[watchdog.monitorExternalEndpointHeartbeat] Waiting for interval=%s before checking heartbeat for group=%s endpoint=%s (key=%s) again", ee.Heartbeat.Interval, ee.Group, ee.Name, ee.Key())
}
