package repo

import (
	"context"
	"time"

	"github.com/duxlabs-dev/dux-calendar/core/ent"
	"github.com/duxlabs-dev/dux-calendar/core/ent/calendar"
	"github.com/duxlabs-dev/dux-calendar/core/ent/task"
)

type UpsertTaskInput struct {
	ID              string
	CalendarID      string
	UID             string
	RemoteID        string
	Etag            string
	Summary         string
	Description     string
	Location        string
	Status          task.Status
	Priority        int
	PercentComplete int
	Due             time.Time
	Start           time.Time
	Completed       time.Time
	AllDay          bool
	DueTZ           string
	StartTZ         string
	ParentUID       string
	Recurrence      map[string]any
	Reminders       []map[string]any
	Categories      []string
	RawICS          string
}

func (r *Repo) UpsertTask(ctx context.Context, in UpsertTaskInput) (*ent.Task, error) {
	existing, err := r.FindTaskByUID(ctx, in.CalendarID, in.UID)
	switch {
	case err == nil:
		return r.applyTaskUpdate(ctx, existing.ID, in)
	case !IsNotFound(err):
		return nil, err
	}
	return r.createTask(ctx, in)
}

// UpsertTasks writes only the tasks that differ from what is stored, and
// returns how many those were.
func (r *Repo) UpsertTasks(ctx context.Context, calendarID string, in []UpsertTaskInput) (int, error) {
	return inBatches(in, func(in UpsertTaskInput) string { return in.UID }, func(batch []UpsertTaskInput) (int, error) {
		uids := make([]string, 0, len(batch))
		for _, in := range batch {
			uids = append(uids, in.UID)
		}
		rows, err := r.client.Task.Query().
			Where(task.HasCalendarWith(calendar.IDEQ(calendarID)), task.UIDIn(uids...)).
			All(ctx)
		if err != nil {
			return 0, err
		}
		stored := make(map[string]*ent.Task, len(rows))
		for _, row := range rows {
			stored[row.UID] = row
		}

		var changed []UpsertTaskInput
		for _, in := range batch {
			if row, ok := stored[in.UID]; ok {
				differs, err := changesRow(ctx, setTask(r.client.Task.UpdateOne(row), in).Mutation())
				if err != nil {
					return 0, err
				}
				if !differs {
					continue
				}
			}
			changed = append(changed, in)
		}
		return writeAll(ctx, r, changed, func(r *Repo, in UpsertTaskInput) error {
			// Writes first, as in UpsertEvents.
			if row, ok := stored[in.UID]; ok {
				_, err := r.applyTaskUpdate(ctx, row.ID, in)
				if !IsNotFound(err) {
					return named(in.UID, err)
				}
			}
			_, err := r.createTask(ctx, in)
			return named(in.UID, err)
		})
	})
}

func (r *Repo) createTask(ctx context.Context, in UpsertTaskInput) (*ent.Task, error) {
	id := in.ID
	if id == "" {
		id = newID()
	}
	q := r.client.Task.Create().
		SetID(id).
		SetCalendarID(in.CalendarID).
		SetUID(in.UID).
		SetRemoteID(in.RemoteID).
		SetEtag(in.Etag).
		SetSummary(in.Summary).
		SetDescription(in.Description).
		SetLocation(in.Location).
		SetPriority(in.Priority).
		SetPercentComplete(in.PercentComplete).
		SetAllDay(in.AllDay).
		SetDueTz(in.DueTZ).
		SetStartTz(in.StartTZ).
		SetParentUID(in.ParentUID).
		SetRawIcs(in.RawICS)

	applyTaskOptionals(q.Mutation(), in)

	t, err := q.Save(ctx)
	if err != nil && ent.IsConstraintError(err) {
		// A concurrent sync inserted the same (calendar, uid) between our find
		// and create; fall back to updating the row that now exists.
		if existing, ferr := r.FindTaskByUID(ctx, in.CalendarID, in.UID); ferr == nil {
			return r.applyTaskUpdate(ctx, existing.ID, in)
		}
	}
	return t, err
}

func (r *Repo) applyTaskUpdate(ctx context.Context, id string, in UpsertTaskInput) (*ent.Task, error) {
	return setTask(r.client.Task.UpdateOneID(id), in).Save(ctx)
}

func setTask(q *ent.TaskUpdateOne, in UpsertTaskInput) *ent.TaskUpdateOne {
	q = q.
		SetRemoteID(in.RemoteID).
		SetEtag(in.Etag).
		SetSummary(in.Summary).
		SetDescription(in.Description).
		SetLocation(in.Location).
		SetPriority(in.Priority).
		SetPercentComplete(in.PercentComplete).
		SetAllDay(in.AllDay).
		SetDueTz(in.DueTZ).
		SetStartTz(in.StartTZ).
		SetParentUID(in.ParentUID).
		SetRawIcs(in.RawICS)

	applyTaskOptionals(q.Mutation(), in)
	return q
}

// applyTaskOptionals sets fields whose zero value carries meaning: status and
// the three nullable timestamps are set-or-cleared explicitly. A nil JSON column
// leaves the stored value untouched, an empty one clears it.
func applyTaskOptionals(m *ent.TaskMutation, in UpsertTaskInput) {
	if in.Status != "" {
		m.SetStatus(in.Status)
	}
	if in.Due.IsZero() {
		m.ClearDue()
	} else {
		m.SetDue(in.Due.UTC())
	}
	if in.Start.IsZero() {
		m.ClearStart()
	} else {
		m.SetStart(in.Start.UTC())
	}
	if in.Completed.IsZero() {
		m.ClearCompleted()
	} else {
		m.SetCompleted(in.Completed.UTC())
	}
	switch {
	case len(in.Recurrence) > 0:
		m.SetRecurrence(in.Recurrence)
	case in.Recurrence != nil:
		m.ClearRecurrence()
	}
	switch {
	case len(in.Reminders) > 0:
		m.SetReminders(in.Reminders)
	case in.Reminders != nil:
		m.ClearReminders()
	}
	if in.Categories != nil {
		m.SetCategories(in.Categories)
	}
}

func (r *Repo) DeleteTask(ctx context.Context, id string) error {
	_, err := r.client.Task.Delete().Where(task.IDEQ(id)).Exec(ctx)
	return err
}

func (r *Repo) DeleteTasksNotInUIDs(ctx context.Context, calendarID string, uids []string, began time.Time) (int, error) {
	rows, err := r.client.Task.Query().
		Where(task.HasCalendarWith(calendar.IDEQ(calendarID))).
		Select(task.FieldID, task.FieldUID, task.FieldCreated).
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
		return r.client.Task.Delete().Where(task.IDIn(ids...)).Exec(ctx)
	})
}

func (r *Repo) DeleteTaskByUID(ctx context.Context, calendarID, uid string) error {
	_, err := r.client.Task.Delete().
		Where(
			task.HasCalendarWith(calendar.IDEQ(calendarID)),
			task.UIDEQ(uid),
		).
		Exec(ctx)
	return err
}
