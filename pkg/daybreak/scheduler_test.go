package daybreak_test

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/trisacrypto/envoy/pkg/config"
	"github.com/trisacrypto/envoy/pkg/daybreak"
	"github.com/trisacrypto/envoy/pkg/store/models"
)

func TestNewScheduler(t *testing.T) {
	t.Run("Disabled", func(t *testing.T) {
		scheduler, err := daybreak.NewScheduler(config.DaybreakConfig{Enabled: false}, nil)
		require.NoError(t, err, "a disabled scheduler should be created without a valid config")
		require.NoError(t, scheduler.Start(), "starting a disabled scheduler should do nothing")
		require.NoError(t, scheduler.Stop(), "stopping a disabled scheduler should do nothing")

		_, err = scheduler.Sync(context.Background())
		require.ErrorIs(t, err, daybreak.ErrNotEnabled, "a disabled scheduler should not sync")
	})

	t.Run("Invalid", func(t *testing.T) {
		_, err := daybreak.NewScheduler(config.DaybreakConfig{Enabled: true}, nil)
		require.Error(t, err, "an enabled scheduler requires a valid config")
	})

	t.Run("Enabled", func(t *testing.T) {
		conf := config.DaybreakConfig{
			Enabled:      true,
			Endpoint:     "https://daybreaks.directory",
			ClientID:     "01JFB2Y5Z8M3Q4R6S7T9V0W1XA",
			ClientSecret: "EXKlPTX0N6jYr+yNX7IbACxKNuBFhDexo0YkK5NU+Z0",
			SyncInterval: time.Hour,
			SyncJitter:   time.Minute,
			Timeout:      time.Minute,
		}

		scheduler, err := daybreak.NewScheduler(conf, nil)
		require.NoError(t, err, "an enabled scheduler should be created with a valid config")
		require.NotNil(t, scheduler, "the scheduler should be returned")
	})
}

func TestSchedulerStartStop(t *testing.T) {
	syncs := &fakeSyncs{}
	scheduler := daybreak.NewTestScheduler(time.Hour, time.Second, syncs.run)

	require.NoError(t, scheduler.Stop(), "stopping a scheduler that is not started should do nothing")
	require.NoError(t, scheduler.Start(), "the scheduler should start")
	require.ErrorIs(t, scheduler.Start(), daybreak.ErrSchedulerRunning, "the scheduler should not start twice")
	require.NoError(t, scheduler.Stop(), "the scheduler should stop")
	require.NoError(t, scheduler.Stop(), "stopping a stopped scheduler should do nothing")

	// The scheduler can be restarted after it is stopped.
	require.NoError(t, scheduler.Start(), "the scheduler should restart after it is stopped")
	require.NoError(t, scheduler.Stop(), "the restarted scheduler should stop")
}

func TestSchedulerRuns(t *testing.T) {
	t.Run("Interval", func(t *testing.T) {
		syncs := &fakeSyncs{}
		scheduler := daybreak.NewTestScheduler(4*time.Millisecond, time.Millisecond, syncs.run)

		require.NoError(t, scheduler.Start(), "the scheduler should start")
		defer scheduler.Stop()

		require.Eventually(t, func() bool { return syncs.count() >= 4 }, time.Second, time.Millisecond, "the scheduler should sync at every interval")
		require.NoError(t, scheduler.Stop(), "the scheduler should stop")

		// No syncs run after the scheduler is stopped.
		count := syncs.count()
		time.Sleep(16 * time.Millisecond)
		require.Equal(t, count, syncs.count(), "no syncs should run after the scheduler is stopped")
	})

	t.Run("Failures", func(t *testing.T) {
		syncs := &fakeSyncs{err: errors.New("daybreak is unavailable")}
		scheduler := daybreak.NewTestScheduler(4*time.Millisecond, time.Millisecond, syncs.run)

		require.NoError(t, scheduler.Start(), "the scheduler should start")
		defer scheduler.Stop()

		require.Eventually(t, func() bool { return syncs.count() >= 4 }, time.Second, time.Millisecond, "the scheduler should keep syncing after a sync fails")
	})

	licenseErrors := map[string]error{
		"Unauthorized": &daybreak.StatusError{StatusCode: http.StatusUnauthorized, Message: "invalid signature"},
		"Forbidden":    &daybreak.StatusError{StatusCode: http.StatusForbidden, Message: "license expired"},
	}

	for name, err := range licenseErrors {
		t.Run(name, func(t *testing.T) {
			syncs := &fakeSyncs{err: err}
			scheduler := daybreak.NewTestScheduler(4*time.Millisecond, time.Millisecond, syncs.run)

			require.NoError(t, scheduler.Start(), "the scheduler should start")
			require.Eventually(t, func() bool { return syncs.count() == 1 }, time.Second, time.Millisecond, "the scheduler should run the first sync")

			time.Sleep(32 * time.Millisecond)
			require.Equal(t, int64(1), syncs.count(), "the scheduled syncs should stop when the license is rejected")

			// A sync can still be requested, e.g. after the license is fixed.
			syncs.setErr(nil)
			_, err := scheduler.Sync(context.Background())
			require.NoError(t, err, "a requested sync should run after the scheduled syncs stop")
			require.Equal(t, int64(2), syncs.count(), "the requested sync should have run")

			require.NoError(t, scheduler.Stop(), "a scheduler that stopped syncing should still stop")
		})
	}
}

func TestSchedulerOneSync(t *testing.T) {
	release := make(chan struct{})
	syncs := &fakeSyncs{block: release}
	scheduler := daybreak.NewTestScheduler(time.Hour, time.Second, syncs.run)

	errc := make(chan error, 1)
	go func() {
		_, err := scheduler.Sync(context.Background())
		errc <- err
	}()

	require.Eventually(t, func() bool { return syncs.count() == 1 }, time.Second, time.Millisecond, "the first sync should be running")

	_, err := scheduler.Sync(context.Background())
	require.ErrorIs(t, err, daybreak.ErrSyncInProgress, "a second sync should not run while the first is running")

	close(release)
	require.NoError(t, <-errc, "the first sync should complete")

	_, err = scheduler.Sync(context.Background())
	require.NoError(t, err, "a sync should run once the first sync is complete")
	require.Equal(t, int64(2), syncs.count(), "only the first and last syncs should have run")
}

func TestSchedulerStopCancels(t *testing.T) {
	// The sync blocks until its context is canceled.
	syncs := &fakeSyncs{block: make(chan struct{})}
	scheduler := daybreak.NewTestScheduler(time.Hour, time.Millisecond, syncs.run)

	require.NoError(t, scheduler.Start(), "the scheduler should start")
	require.Eventually(t, func() bool { return syncs.count() == 1 }, time.Second, time.Millisecond, "the first sync should be running")

	stopped := make(chan error, 1)
	go func() { stopped <- scheduler.Stop() }()

	select {
	case err := <-stopped:
		require.NoError(t, err, "the scheduler should stop")
	case <-time.After(time.Second):
		require.Fail(t, "stopping the scheduler should cancel the running sync")
	}
}

func TestNextSync(t *testing.T) {
	t.Run("Jitter", func(t *testing.T) {
		scheduler := daybreak.NewTestScheduler(time.Hour, time.Minute, nil)
		for range 1024 {
			delay := daybreak.NextSync(scheduler)
			require.GreaterOrEqual(t, delay, time.Hour-time.Minute, "the next sync should be no earlier than the interval minus the jitter")
			require.LessOrEqual(t, delay, time.Hour+time.Minute, "the next sync should be no later than the interval plus the jitter")
		}
	})

	t.Run("LargeJitter", func(t *testing.T) {
		// The config allows a jitter larger than the interval.
		scheduler := daybreak.NewTestScheduler(2*time.Minute, time.Hour, nil)
		for range 1024 {
			require.Positive(t, daybreak.NextSync(scheduler), "the next sync should never be immediate")
		}
	})
}

// fakeSyncs counts the syncs run by a scheduler and returns err from each sync. If block
// is not nil, each sync waits until block is closed or its context is canceled.
type fakeSyncs struct {
	syncs atomic.Int64
	mu    sync.Mutex
	err   error
	block chan struct{}
}

func (f *fakeSyncs) run(ctx context.Context) (*models.DaybreakSync, error) {
	f.syncs.Add(1)
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	return &models.DaybreakSync{}, f.err
}

func (f *fakeSyncs) setErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

func (f *fakeSyncs) count() int64 {
	return f.syncs.Load()
}
