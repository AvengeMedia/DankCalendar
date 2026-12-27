package eventconv_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duxlabs-dev/dux-calendar/core/ent/account"
	"github.com/duxlabs-dev/dux-calendar/core/internal/calendar"
	"github.com/duxlabs-dev/dux-calendar/core/internal/eventconv"
	"github.com/duxlabs-dev/dux-calendar/core/internal/taskconv"
	"github.com/duxlabs-dev/dux-calendar/core/repo"
)

func TestRemovedDetailsGoAndUnsentOnesStay(t *testing.T) {
	ctx := context.Background()
	client, err := repo.OpenMemory(ctx)
	require.NoError(t, err)
	r := repo.New(client)
	t.Cleanup(func() { _ = r.Close() })
	_, err = r.CreateAccount(ctx, repo.CreateAccountInput{ID: "acc", Kind: account.KindLocal, DisplayName: "Acc"})
	require.NoError(t, err)
	cal, err := r.UpsertCalendar(ctx, repo.UpsertCalendarInput{AccountID: "acc", RemoteID: "cal", Name: "Cal"})
	require.NoError(t, err)

	start := time.Date(2026, 5, 7, 14, 0, 0, 0, time.UTC)
	full := calendar.Event{
		UID: "a", Start: start, End: start.Add(time.Hour),
		Recurrence: &calendar.Recurrence{RRule: []string{"FREQ=DAILY"}},
		Organizer:  &calendar.Attendee{Email: "ann@example.org"},
		Attendees:  []calendar.Attendee{{Email: "bob@example.org"}},
		Reminders:  []calendar.Reminder{{Method: "popup", Minutes: 15}},
	}
	bare := calendar.Event{UID: "a", Start: full.Start, End: full.End}
	store := func(ev calendar.Event) (calendar.Event, int) {
		n, err := r.UpsertEvents(ctx, cal.ID, []repo.UpsertEventInput{eventconv.UpsertInput(cal.ID, &ev)})
		require.NoError(t, err)
		row, err := r.FindEventByUID(ctx, cal.ID, "a")
		require.NoError(t, err)
		return eventconv.FromEnt(row), n
	}

	store(full)
	unsent := bare
	unsent.Unsent = calendar.AllDetails
	got, n := store(unsent)
	require.Zero(t, n)
	require.Equal(t, full.Recurrence, got.Recurrence)
	require.Equal(t, full.Attendees, got.Attendees)
	require.Equal(t, full.Reminders, got.Reminders)
	require.NotNil(t, got.Organizer)

	got, n = store(bare)
	require.Equal(t, 1, n)
	require.Nil(t, got.Recurrence)
	require.Nil(t, got.Attendees)
	require.Nil(t, got.Reminders)
	require.Nil(t, got.Organizer)
	_, n = store(bare)
	require.Zero(t, n, "nothing is left to remove")

	// An event that no longer repeats is listed once.
	from, to := start.AddDate(0, 0, -1), start.AddDate(0, 0, 7)
	events, _, err := r.ListEvents(ctx, repo.ListEventsParams{Filter: repo.EventFilter{From: &from, To: &to}})
	require.NoError(t, err)
	require.Len(t, events, 1)

	task := calendar.Task{UID: "t", Recurrence: full.Recurrence, Reminders: full.Reminders}
	_, err = r.UpsertTask(ctx, taskconv.UpsertInput(cal.ID, &task))
	require.NoError(t, err)
	row, err := r.UpsertTask(ctx, taskconv.UpsertInput(cal.ID, &calendar.Task{UID: "t", Unsent: calendar.AllDetails}))
	require.NoError(t, err)
	require.NotEmpty(t, row.Reminders)
	require.NotEmpty(t, row.Recurrence)
	row, err = r.UpsertTask(ctx, taskconv.UpsertInput(cal.ID, &calendar.Task{UID: "t"}))
	require.NoError(t, err)
	require.Empty(t, row.Reminders)
	require.Empty(t, row.Recurrence)
}
