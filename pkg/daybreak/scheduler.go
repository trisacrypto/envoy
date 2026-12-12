package daybreak

import (
	"context"
	"errors"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
	"github.com/trisacrypto/envoy/pkg/config"
	"github.com/trisacrypto/envoy/pkg/store"
	"github.com/trisacrypto/envoy/pkg/store/models"
)

// Scheduler runs the Daybreak sync in the background at the configured interval,
// randomized by the jitter so that Envoy nodes do not all sync at the same time. Only
// one sync runs at a time, whether it is scheduled or requested with Sync.
//
// If Daybreak rejects the license (see LicenseError) the scheduled syncs stop, since
// they will keep failing until the license is fixed; the result of the failed sync is
// recorded in the sync state. Syncs requested with Sync still run, and the scheduled
// syncs start again when the node restarts.
type Scheduler struct {
	interval time.Duration
	jitter   time.Duration
	sync     func(context.Context) (*models.DaybreakSync, error)
	syncing  sync.Mutex // held while a sync is running

	mu     sync.Mutex
	cancel context.CancelFunc // stops the scheduled syncs, nil if not started
	done   chan struct{}      // closed when the scheduled syncs have stopped
}

// NewScheduler creates a scheduler that syncs Daybreak into the store but does not
// start it. If Daybreak is not enabled, the scheduler does nothing when started and
// Sync returns ErrNotEnabled.
func NewScheduler(conf config.DaybreakConfig, db store.Store) (_ *Scheduler, err error) {
	if !conf.Enabled {
		return &Scheduler{}, nil
	}

	var client Client
	if client, err = NewClient(conf); err != nil {
		return nil, err
	}

	task := NewSyncTask(client, db)
	return &Scheduler{interval: conf.SyncInterval, jitter: conf.SyncJitter, sync: task.Run}, nil
}

// Start the scheduled syncs in a background routine. The first sync runs after a
// random delay of up to the jitter, so that a node syncs soon after it starts.
func (s *Scheduler) Start() error {
	if s.sync == nil {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.cancel != nil {
		return ErrSchedulerRunning
	}

	var ctx context.Context
	ctx, s.cancel = context.WithCancel(context.Background())
	s.done = make(chan struct{})

	go s.run(ctx, s.done)
	log.Info().Dur("interval", s.interval).Dur("jitter", s.jitter).Msg("daybreak sync scheduler started")
	return nil
}

// Stop the scheduled syncs, canceling a sync that is running, and block until the
// background routine has stopped. A canceled sync is rolled back. Stop does nothing
// if the scheduler is not running.
func (s *Scheduler) Stop() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.cancel == nil {
		return nil
	}

	s.cancel()
	<-s.done

	s.cancel, s.done = nil, nil
	log.Info().Msg("daybreak sync scheduler stopped")
	return nil
}

// Sync runs a single sync and returns the sync state that was recorded. It returns
// ErrSyncInProgress without waiting if a sync is already running.
func (s *Scheduler) Sync(ctx context.Context) (*models.DaybreakSync, error) {
	if s.sync == nil {
		return nil, ErrNotEnabled
	}

	if !s.syncing.TryLock() {
		return nil, ErrSyncInProgress
	}
	defer s.syncing.Unlock()
	return s.sync(ctx)
}

func (s *Scheduler) run(ctx context.Context, done chan<- struct{}) {
	defer close(done)

	timer := time.NewTimer(randomDuration(0, s.jitter))
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}

		// Failed syncs are logged and recorded by the sync task.
		if _, err := s.Sync(ctx); err != nil {
			switch {
			case ctx.Err() != nil:
				return
			case LicenseError(err):
				log.Error().Err(err).Msg("daybreak rejected the license: scheduled syncs are stopped until the license is fixed and envoy is restarted")
				return
			case errors.Is(err, ErrSyncInProgress):
				log.Debug().Msg("skipping scheduled daybreak sync: a sync is already running")
			}
		}

		timer.Reset(s.next())
	}
}

// The delay until the next scheduled sync: the interval plus or minus the jitter.
func (s *Scheduler) next() time.Duration {
	if delay := randomDuration(s.interval-s.jitter, s.interval+s.jitter); delay > 0 {
		return delay
	}
	return s.interval
}

// A random duration in the range [lo, hi].
func randomDuration(lo, hi time.Duration) time.Duration {
	if hi <= lo {
		return lo
	}
	return lo + rand.N(hi-lo+1)
}
