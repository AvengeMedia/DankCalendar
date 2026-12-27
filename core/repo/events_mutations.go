package repo

import (
	"context"
	"time"

	"github.com/duxlabs-dev/dux-calendar/core/ent"
	"github.com/duxlabs-dev/dux-calendar/core/ent/calendar"
	"github.com/duxlabs-dev/dux-calendar/core/ent/event"
)

// UpsertEventInput is an event to store. For Recurrence, Organizer, Attendees
// and Reminders, nil leaves an existing row as it is and empty clears it.
type UpsertEventInput struct {
	ID            string
	CalendarID    string
	UID           string
	RemoteID      string
	Etag          string
	Summary       string
	Description   string
	Location      string
	URL           string
	MeetingURL    string
	Status        event.Status
	Start         time.Time
	End           time.Time
	AllDay        bool
	StartTZ       string
	EndTZ         string
	Recurrence    map[string]any
	RecurringID   string
	OriginalStart time.Time
	Organizer     map[string]any
	Attendees     []map[string]any
	Reminders     []map[string]any
	Categories    []string
	Transparency  string
	Visibility    string
	RawICS        string
}

func (r *Repo) UpsertEvent(ctx context.Context, in UpsertEventInput) (*ent.Event, error) {
	in = in.inUTC()

	existing, err := r.FindEventByUID(ctx, in.CalendarID, in.UID)
	switch {
	case err == nil:
		return r.applyEventUpdate(ctx, existing.ID, in)
	case !IsNotFound(err):
		return nil, err
	}
	return r.createEvent(ctx, in)
}

// Times are persisted as text; a single zone keeps range comparisons sane.
func (in UpsertEventInput) inUTC() UpsertEventInput {
	in.Start = in.Start.UTC()
	in.End = in.End.UTC()
	in.OriginalStart = in.OriginalStart.UTC()
	return in
}

// UpsertEvents writes only the events that differ from what is stored, and
// returns how many those were.
func (r *Repo) UpsertEvents(ctx context.Context, calendarID string, in []UpsertEventInput) (int, error) {
	return inBatches(in, func(in UpsertEventInput) string { return in.UID }, func(batch []UpsertEventInput) (int, error) {
		uids := make([]string, 0, len(batch))
		for _, in := range batch {
			uids = append(uids, in.UID)
		}
		rows, err := r.client.Event.Query().
			Where(event.HasCalendarWith(calendar.IDEQ(calendarID)), event.UIDIn(uids...)).
			All(ctx)
		if err != nil {
			return 0, err
		}
		stored := make(map[string]*ent.Event, len(rows))
		for _, row := range rows {
			stored[row.UID] = row
		}

		var changed []UpsertEventInput
		for _, in := range batch {
			in = in.inUTC()
			if row, ok := stored[in.UID]; ok {
				differs, err := changesRow(ctx, setEvent(r.client.Event.UpdateOne(row), in).Mutation())
				if err != nil {
					return 0, err
				}
				if !differs {
					continue
				}
			}
			changed = append(changed, in)
		}
		return writeAll(ctx, r, changed, func(r *Repo, in UpsertEventInput) error {
			// Writes first: a transaction that starts by reading can't wait for
			// another process that is writing.
			if row, ok := stored[in.UID]; ok {
				_, err := r.applyEventUpdate(ctx, row.ID, in)
				if !IsNotFound(err) {
					return named(in.UID, err)
				}
			}
			_, err := r.createEvent(ctx, in)
			return named(in.UID, err)
		})
	})
}

func (r *Repo) createEvent(ctx context.Context, in UpsertEventInput) (*ent.Event, error) {
	id := in.ID
	if id == "" {
		id = newID()
	}
	q := r.client.Event.Create().
		SetID(id).
		SetCalendarID(in.CalendarID).
		SetUID(in.UID).
		SetRemoteID(in.RemoteID).
		SetEtag(in.Etag).
		SetSummary(in.Summary).
		SetDescription(in.Description).
		SetLocation(in.Location).
		SetURL(in.URL).
		SetMeetingURL(in.MeetingURL).
		SetStart(in.Start).
		SetEnd(in.End).
		SetAllDay(in.AllDay).
		SetStartTz(in.StartTZ).
		SetEndTz(in.EndTZ).
		SetRecurringID(in.RecurringID).
		SetTransparency(in.Transparency).
		SetVisibility(in.Visibility).
		SetRawIcs(in.RawICS)

	if in.Status != "" {
		q = q.SetStatus(in.Status)
	}
	if len(in.Recurrence) > 0 {
		q = q.SetRecurrence(in.Recurrence)
	}
	if !in.OriginalStart.IsZero() {
		q = q.SetOriginalStart(in.OriginalStart)
	}
	if len(in.Organizer) > 0 {
		q = q.SetOrganizer(in.Organizer)
	}
	if len(in.Attendees) > 0 {
		q = q.SetAttendees(in.Attendees)
	}
	if len(in.Reminders) > 0 {
		q = q.SetReminders(in.Reminders)
	}
	if in.Categories != nil {
		q = q.SetCategories(in.Categories)
	}

	ev, err := q.Save(ctx)
	if err != nil && ent.IsConstraintError(err) {
		// A concurrent sync (e.g. the daemon and a manual `dcal sync`) inserted
		// the same (calendar, uid) between our find and create; fall back to
		// updating the row that now exists instead of failing the sync.
		if existing, ferr := r.FindEventByUID(ctx, in.CalendarID, in.UID); ferr == nil {
			return r.applyEventUpdate(ctx, existing.ID, in)
		}
	}
	return ev, err
}

func (r *Repo) applyEventUpdate(ctx context.Context, id string, in UpsertEventInput) (*ent.Event, error) {
	return setEvent(r.client.Event.UpdateOneID(id), in).Save(ctx)
}

func setEvent(q *ent.EventUpdateOne, in UpsertEventInput) *ent.EventUpdateOne {
	q = q.
		SetRemoteID(in.RemoteID).
		SetEtag(in.Etag).
		SetSummary(in.Summary).
		SetDescription(in.Description).
		SetLocation(in.Location).
		SetURL(in.URL).
		SetMeetingURL(in.MeetingURL).
		SetStart(in.Start).
		SetEnd(in.End).
		SetAllDay(in.AllDay).
		SetStartTz(in.StartTZ).
		SetEndTz(in.EndTZ).
		SetRecurringID(in.RecurringID).
		SetTransparency(in.Transparency).
		SetVisibility(in.Visibility).
		SetRawIcs(in.RawICS)

	if in.Status != "" {
		q = q.SetStatus(in.Status)
	}
	switch {
	case len(in.Recurrence) > 0:
		q = q.SetRecurrence(in.Recurrence)
	case in.Recurrence != nil:
		q = q.ClearRecurrence()
	}
	if !in.OriginalStart.IsZero() {
		q = q.SetOriginalStart(in.OriginalStart)
	}
	switch {
	case len(in.Organizer) > 0:
		q = q.SetOrganizer(in.Organizer)
	case in.Organizer != nil:
		q = q.ClearOrganizer()
	}
	switch {
	case len(in.Attendees) > 0:
		q = q.SetAttendees(in.Attendees)
	case in.Attendees != nil:
		q = q.ClearAttendees()
	}
	switch {
	case len(in.Reminders) > 0:
		q = q.SetReminders(in.Reminders)
	case in.Reminders != nil:
		q = q.ClearReminders()
	}
	if in.Categories != nil {
		q = q.SetCategories(in.Categories)
	}
	return q
}

func (r *Repo) DeleteEvent(ctx context.Context, id string) error {
	_, err := r.client.Event.Delete().Where(event.IDEQ(id)).Exec(ctx)
	return err
}

func (r *Repo) DeleteEventsNotInUIDs(ctx context.Context, calendarID string, uids []string, began time.Time) (int, error) {
	rows, err := r.client.Event.Query().
		Where(event.HasCalendarWith(calendar.IDEQ(calendarID))).
		Select(event.FieldID, event.FieldUID, event.FieldCreated).
		All(ctx)
	if err != nil {
		return 0, err
	}
	stored := make(map[string]string, len(rows))
	for _, row := range rows {
		if !madeSince(began, row.Created) {
			stored[row.UID] = row.ID
		}
	}
	return deleteGone(stored, uids, func(ids []string) (int, error) {
		return r.client.Event.Delete().Where(event.IDIn(ids...)).Exec(ctx)
	})
}

func (r *Repo) DeleteEventsInSeriesNotInUIDs(ctx context.Context, calendarID, recurringID string, uids []string) (int, error) {
	q := r.client.Event.Delete().
		Where(
			event.HasCalendarWith(calendar.IDEQ(calendarID)),
			event.RecurringIDEQ(recurringID),
		)
	if len(uids) > 0 {
		q = q.Where(event.UIDNotIn(uids...))
	}
	return q.Exec(ctx)
}

func (r *Repo) DeleteEventByUID(ctx context.Context, calendarID, uid string) error {
	_, err := r.client.Event.Delete().
		Where(
			event.HasCalendarWith(calendar.IDEQ(calendarID)),
			event.UIDEQ(uid),
		).
		Exec(ctx)
	return err
}
