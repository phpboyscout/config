package config

import (
	"context"
	"sync"
	"time"

	"gitlab.com/phpboyscout/go/errors"
)

const (
	firstReloadRetry   = time.Second
	slowestReloadRetry = time.Minute
)

// watchReloader reloads a Store when a watch reports a change, and keeps trying
// if the load fails. The backend has already moved past that change and won't
// report it again, so giving up would leave the old values until the next one.
type watchReloader struct {
	store *store
	//nolint:containedctx // The watch's own context, which its reloads run under.
	ctx context.Context

	mu       sync.Mutex
	timer    *time.Timer
	wait     time.Duration
	reported string
	stopped  bool
}

// changed reloads now, and always reports a failure. It does neither once the
// watch's context has ended: a shutdown would look like a rejected reload.
func (r *watchReloader) changed() {
	if r.ctx.Err() != nil {
		return
	}

	r.mu.Lock()
	r.wait = firstReloadRetry
	r.reported = ""

	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
	r.mu.Unlock()

	r.reload()
}

func (r *watchReloader) reload() {
	err := r.store.tryReload(r.ctx)
	if err == nil {
		return
	}

	if r.failed(err) {
		r.store.reportReload(err)
	}
}

func (r *watchReloader) retry() {
	r.mu.Lock()
	r.timer = nil
	ended := r.stopped || r.ctx.Err() != nil
	r.mu.Unlock()

	if !ended {
		r.reload()
	}
}

// failed arranges the next attempt, and says whether err is news.
func (r *watchReloader) failed(err error) bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.timer == nil && !r.stopped && r.ctx.Err() == nil && worthRetrying(err) {
		r.timer = time.AfterFunc(r.wait, r.retry)
		r.wait = min(r.wait*2, slowestReloadRetry) //nolint:mnd // doubling
	}

	news := err.Error() != r.reported
	r.reported = err.Error()

	return news
}

func (r *watchReloader) stop() {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.stopped = true
}

// worthRetrying is false when the same content would be refused again. Mending
// it is a change, which the watch reports.
func worthRetrying(err error) bool {
	for _, settled := range []error{ErrBackendParse, ErrBackendUnsafe, ErrInvalidConfig, ErrKeyCollision, ErrStoreClosed} {
		if errors.Is(err, settled) {
			return false
		}
	}

	return true
}
