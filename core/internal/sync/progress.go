package sync

import (
	"context"
	"errors"
	"io"
	"net"
	"time"

	"github.com/duxlabs-dev/dux-calendar/core/internal/calendar"
)

// progress is what a sync of one calendar has collected from the pages so far.
type progress struct {
	// from is the stored token the sync started with, next the page to ask for.
	from   string
	next   calendar.SyncCursor
	resets int
	// kept tells that an earlier sync got this far.
	kept bool

	changedEvents int
	changedTasks  int
	color         string
	collected
}

// collected says what belongs to the calendar, to delete the rest at the end.
type collected struct {
	began         time.Time
	snapshot      bool
	eventUIDs     []string
	taskUIDs      []string
	touchedSeries map[string]struct{}
	seriesUIDs    map[string][]string
}

func collectFrom(began time.Time) collected {
	return collected{
		began:         began,
		touchedSeries: map[string]struct{}{},
		seriesUIDs:    map[string][]string{},
	}
}

// takeProgress returns where an earlier sync was cut off, or the beginning. It
// is handed out once: if the server refuses that page, the next sync starts over.
func (e *Engine) takeProgress(calendarID, token string, resets int) *progress {
	e.mu.Lock()
	defer e.mu.Unlock()
	p := e.cutOff[calendarID]
	delete(e.cutOff, calendarID)
	if p != nil && p.from == token && p.resets == resets {
		return p
	}
	return &progress{
		from: token,
		next: calendar.SyncCursor{CalendarID: calendarID, Token: token, Stored: func(ctx context.Context) ([]calendar.StoredItem, error) {
			return e.repo.ListStoredItems(ctx, calendarID)
		}},
		resets:    resets,
		collected: collectFrom(time.Now()),
	}
}

func (e *Engine) keepProgress(calendarID string, p *progress) {
	e.mu.Lock()
	defer e.mu.Unlock()
	// Without a token the provider finds out by itself what is missing.
	if p.next.Token != "" {
		p.kept = true
		e.cutOff[calendarID] = p
	}
}

// unanswered tells whether a request failed without the server refusing it.
func unanswered(err error) bool {
	var connection net.Error
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, &connection)
}
