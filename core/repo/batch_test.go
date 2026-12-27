package repo_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duxlabs-dev/dux-calendar/core/ent/account"
	"github.com/duxlabs-dev/dux-calendar/core/ent/event"
	"github.com/duxlabs-dev/dux-calendar/core/repo"
)

func newTestCalendar(t *testing.T, r *repo.Repo) string {
	t.Helper()
	_, err := r.CreateAccount(t.Context(), repo.CreateAccountInput{ID: "acc", Kind: account.KindLocal, DisplayName: "Acc"})
	require.NoError(t, err)
	cal, err := r.UpsertCalendar(t.Context(), repo.UpsertCalendarInput{AccountID: "acc", RemoteID: "cal", Name: "Cal"})
	require.NoError(t, err)
	return cal.ID
}

func fullEvent(calendarID, uid string) repo.UpsertEventInput {
	start := time.Date(2026, 5, 7, 14, 0, 0, 0, time.FixedZone("", 2*3600))
	return repo.UpsertEventInput{
		CalendarID: calendarID, UID: uid, Summary: "Meeting", Status: event.StatusConfirmed,
		Start: start, End: start.Add(time.Hour), OriginalStart: start,
		Recurrence: map[string]any{"rrule": []string{"FREQ=DAILY"}, "exdate": []string{"20260508T120000Z"}},
		Organizer:  map[string]any{"email": "ann@example.org"},
		Attendees:  []map[string]any{{"email": "bob@example.org", "status": "needsAction", "optional": true}},
		Reminders:  []map[string]any{{"method": "popup", "minutes": 15}},
		Categories: []string{"work"},
	}
}

func TestUpsertEventsWritesOnlyWhatDiffers(t *testing.T) {
	changes := map[string]func(*repo.UpsertEventInput){
		"nothing":                   func(*repo.UpsertEventInput) {},
		"same time in another zone": func(in *repo.UpsertEventInput) { in.Start = in.Start.In(time.FixedZone("", -5*3600)) },
		"summary":                   func(in *repo.UpsertEventInput) { in.Summary = "Moved" },
		"cleared text":              func(in *repo.UpsertEventInput) { in.Summary = "" },
		"start":                     func(in *repo.UpsertEventInput) { in.Start = in.Start.Add(time.Second) },
		"status":                    func(in *repo.UpsertEventInput) { in.Status = event.StatusCancelled },
		"original start":            func(in *repo.UpsertEventInput) { in.OriginalStart = in.OriginalStart.Add(time.Hour) },
		"exception dates":           func(in *repo.UpsertEventInput) { in.Recurrence = map[string]any{"rrule": []string{"FREQ=DAILY"}} },
		"attendee answer": func(in *repo.UpsertEventInput) {
			in.Attendees = []map[string]any{{"email": "bob@example.org", "status": "accepted", "optional": true}}
		},
		"reminder": func(in *repo.UpsertEventInput) { in.Reminders = []map[string]any{{"method": "popup", "minutes": 30}} },
		"category": func(in *repo.UpsertEventInput) { in.Categories = []string{"work", "home"} },
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			r, ctx := newTestRepo(t)
			cal := newTestCalendar(t, r)
			in := []repo.UpsertEventInput{fullEvent(cal, "a"), fullEvent(cal, "b"), fullEvent(cal, "c")}
			n, err := r.UpsertEvents(ctx, cal, in)
			require.NoError(t, err)
			require.Equal(t, 3, n)

			change(&in[1])
			n, err = r.UpsertEvents(ctx, cal, in)
			require.NoError(t, err)
			if name == "nothing" || name == "same time in another zone" {
				require.Zero(t, n)
				return
			}
			require.Equal(t, 1, n)

			// What was written is what a write of its own stores.
			got, err := r.FindEventByUID(ctx, cal, "b")
			require.NoError(t, err)
			want, err := r.UpsertEvent(ctx, in[1])
			require.NoError(t, err)
			got.Updated, want.Updated = time.Time{}, time.Time{}
			require.Equal(t, want.String(), got.String())
		})
	}
}
