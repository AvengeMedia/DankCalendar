package repo

import (
	"context"
	"errors"
	"sync"

	"github.com/duxlabs-dev/dux-calendar/core/ent"
)

// ErrCalendarReset ends a sync whose calendar was switched off, or off and on
// again, while it ran.
var ErrCalendarReset = errors.New("calendar was reset")

// resets counts how often each calendar was emptied to start afresh. What a
// sync from before that still brings, and its token, belong to the rows that
// are gone. The count is in memory: it doesn't reach a second process.
type resets struct {
	mu    sync.RWMutex
	count map[string]int
}

// during runs reset while no sync is storing anything.
func (s *resets) during(id string, reset func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.count == nil {
		s.count = map[string]int{}
	}
	s.count[id]++
	return reset()
}

// CalendarForSync returns the calendar and the number of its resets so far, for
// UnlessReset.
func (r *Repo) CalendarForSync(ctx context.Context, id string) (*ent.Calendar, int, error) {
	r.resets.mu.RLock()
	defer r.resets.mu.RUnlock()
	cal, err := r.GetCalendar(ctx, id)
	return cal, r.resets.count[id], err
}

// UnlessReset runs store if the calendar was not reset since. A reset waits
// until store is done, so nothing gets in between the check and the writes.
func (r *Repo) UnlessReset(id string, since int, store func() error) error {
	r.resets.mu.RLock()
	defer r.resets.mu.RUnlock()
	if r.resets.count[id] != since {
		return ErrCalendarReset
	}
	return store()
}
