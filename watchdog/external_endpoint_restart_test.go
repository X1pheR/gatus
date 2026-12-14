package watchdog

import (
	"context"
	"github.com/TwiN/gatus/v5/config"
	"github.com/TwiN/gatus/v5/config/endpoint"
	"github.com/TwiN/gatus/v5/config/endpoint/heartbeat"
	"github.com/TwiN/gatus/v5/config/maintenance"
	"github.com/TwiN/gatus/v5/storage"
	"github.com/TwiN/gatus/v5/storage/store"
	"github.com/TwiN/gatus/v5/storage/store/common/paging"
	"golang.org/x/sync/semaphore"
	"path/filepath"
	"testing"
	"time"
)

func TestHeartbeatWithoutProducerHistoryRecordsFirstMiss(t *testing.T) {
	testPersistedHeartbeatDeadline(t, 100*time.Millisecond, 0, 2*time.Second)
}

func TestPersistedWatchdogMissDoesNotPostponeProducerDeadline(t *testing.T) {
	testPersistedHeartbeatDeadline(t, time.Hour, 3*time.Hour, 2*time.Second)
}

func TestPersistedOverdueHeartbeatAfterRestart(t *testing.T) {
	testPersistedHeartbeatDeadline(t, time.Hour, 2*time.Hour, 2*time.Second)
}

func TestPersistedHeartbeatRetainsRemainingDeadlineAfterRestart(t *testing.T) {
	// The full interval is much longer than the remaining deadline. The old
	// implementation waits a fresh interval after every restart.
	testPersistedHeartbeatDeadline(t, 10*time.Second, 9*time.Second, 4*time.Second)
}

func testPersistedHeartbeatDeadline(t *testing.T, interval, receiptAge, wait time.Duration) {
	t.Helper()
	ctx = context.Background()
	sc := &storage.Config{Type: storage.TypeSQLite, Path: filepath.Join(t.TempDir(), "proof.db")}
	if err := sc.ValidateAndSetDefaults(); err != nil {
		t.Fatal(err)
	}
	if err := store.Initialize(sc); err != nil {
		t.Fatal(err)
	}
	e := &endpoint.ExternalEndpoint{Name: "synthetic", Group: "test", Heartbeat: heartbeat.Config{Interval: interval}}
	receiptAt := time.Now().Add(-receiptAge)
	if receiptAge != 0 {
		if err := store.Get().InsertEndpointResult(e.ToEndpoint(), &endpoint.Result{Success: true, Timestamp: receiptAt}); err != nil {
			t.Fatal(err)
		}
	}
	var missedAt time.Time
	if receiptAge == 3*time.Hour {
		monitoringSemaphore = semaphore.NewWeighted(1)
		executeExternalEndpointHeartbeat(e, &config.Config{Maintenance: maintenance.GetDefaultConfig()}, nil)
		st, err := store.Get().GetEndpointStatusByKey(e.Key(), paging.NewEndpointStatusParams().WithResults(1, 1))
		if err != nil || st == nil || len(st.Results) != 1 || st.Results[0].Success {
			t.Fatalf("watchdog did not generate missed result: %v", err)
		}
		missedAt = st.Results[0].Timestamp
	}
	store.Get().Close()
	if err := store.Initialize(sc); err != nil {
		t.Fatal(err)
	}
	defer store.Get().Close()
	var cancel context.CancelFunc
	ctx, cancel = context.WithCancel(context.Background())
	monitoringSemaphore = semaphore.NewWeighted(1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		monitorExternalEndpointHeartbeat(e, &config.Config{Maintenance: maintenance.GetDefaultConfig()}, nil, ctx)
	}()
	defer func() { cancel(); <-done }()
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		st, err := store.Get().GetEndpointStatusByKey(e.Key(), paging.NewEndpointStatusParams().WithResults(1, 1))
		if err == nil && st != nil && len(st.Results) == 1 && !st.Results[0].Success {
			if !missedAt.IsZero() && !st.Results[0].Timestamp.After(missedAt) {
				time.Sleep(25 * time.Millisecond)
				continue
			}
			if st.Results[0].Timestamp.Before(receiptAt.Add(interval)) {
				t.Fatal("heartbeat failed before its persisted deadline")
			}
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("persisted overdue heartbeat was not evaluated promptly after restart")
}
