package google

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/api/calendar/v3"
	"google.golang.org/api/option"

	cal "github.com/duxlabs-dev/dux-calendar/core/internal/calendar"
)

// Google may send only a part of a long guest list, here of the event "a".
func TestPartOfAGuestListIsNeitherStoredNorSentBack(t *testing.T) {
	var method string
	var sent map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, sent = r.Method, nil
		_ = json.NewDecoder(r.Body).Decode(&sent)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id": "a", "etag": "e", "attendeesOmitted": true, "attendees": [{"email": "me@example.com"}], "reminders": {}}`))
	}))
	defer server.Close()
	svc, err := calendar.NewService(t.Context(), option.WithHTTPClient(server.Client()), option.WithEndpoint(server.URL+"/"))
	require.NoError(t, err)
	p := &Provider{account: cal.Account{ID: "me@example.com", Kind: cal.AccountGoogle}, svc: svc}
	start := time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)

	ev, err := p.UpdateEvent(context.Background(), cal.Calendar{RemoteID: "c"}, &cal.Event{RemoteID: "a", Start: start, End: start})
	require.NoError(t, err)
	require.Empty(t, ev.Attendees)
	require.Equal(t, cal.DetailAttendees, ev.Unsent)

	stored := *ev
	stored.Start, stored.End, stored.Unsent = start, start.Add(time.Hour), cal.DetailReminders
	stored.Attendees = []cal.Attendee{{Email: "me@example.com"}, {Email: "bob@example.com"}}
	_, err = p.UpdateEvent(context.Background(), cal.Calendar{RemoteID: "c"}, &stored)
	require.NoError(t, err)
	require.Equal(t, http.MethodPatch, method)
	require.Equal(t, map[string]any{
		"summary": "", "description": "", "location": "", "recurrence": []any{}, "status": "confirmed",
		"start": map[string]any{"dateTime": "2026-09-10T12:00:00Z", "date": nil},
		"end":   map[string]any{"dateTime": "2026-09-10T13:00:00Z", "date": nil},
	}, sent)

	_, err = p.RespondToEvent(context.Background(), cal.Calendar{RemoteID: "c"}, &stored, cal.ResponseAccepted)
	require.NoError(t, err)
	require.Equal(t, map[string]any{
		"attendeesOmitted": true, "attendees": []any{map[string]any{"email": "me@example.com", "responseStatus": "accepted"}},
	}, sent)
}
